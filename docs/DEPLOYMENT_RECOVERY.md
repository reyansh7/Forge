# Deployment recovery

This is how a Forge attempt fails closed. It is not high availability and it is not an AWS deploy.

## State machine

```text
queued → detecting → building → provisioning → deploying → health_check → live
                  ↘ failed (failed_stage names the step)
                  ↘ stopped (operator Stop, or replaced after a healthy cutover)
```

Invariants:

- One application has at most one `live` row per environment (`production` or `preview`).
- A second Deploy is rejected while a row for that environment is still in progress.
- `active_job_id` is the only Redis message allowed to start that row. A re-queue replaces it. An older message returns without building.
- `lease_until` is worker ownership after the message is popped. The worker renews it about every 30 seconds for 90 seconds. State writes from that pipeline include the job id, the node id, and an unexpired lease.
- Cutover to `live` is one database transaction: the previous live row becomes `stopped`, then the new row becomes `live`. If the new row no longer owns the lease, the transaction rolls back and the previous live row stays live.
- The sweeper never updates a row it did not name. Stopping a container uses that attempt's container name, not the previous live container.

## Crash windows

| Window | What remains | Recovery |
|---|---|---|
| Row inserted, process dies before RPUSH | `queued`, no lease | Sweeper waits out the grace period, assigns a new job id, pushes again. Manual **Re-queue** does the same immediately. |
| Message sitting in Redis, worker dies before pop | `queued`, no lease | The message is still valid if `active_job_id` matches. If Redis was flushed, the grace path above applies. |
| Two workers pop the same message | both see `queued` | `AcquireLease` is one UPDATE. One row changes. The other gets lease lost and does not build. |
| Worker dies during detect or build | expired lease, no cutover | Sweeper re-queues the same row up to 2 times, or marks it `failed` when the count is exhausted. |
| Worker dies after `docker run`, before health passes | expired lease, this attempt's container may be running | Sweeper marks **this** row `failed` and stops **this** container. The previous live release is not updated. |
| Health fails | previous live still serving | Existing rolling deploy. The new container is removed. Caddy is not switched. |
| Worker dies after cutover commits | new row is `live` | The new release is the current one. Stopping the previous container is best-effort after commit. A leftover previous container is not routed once Caddy has switched. |

Automatic re-queue does not cover `provisioning`, `deploying`, or `health_check`. Those stages may already have a container. Running them again could start a second one. They become `failed` with the previous live release left in place. The operator Deploys again for a new attempt.

`recovery_count` stops at 2 automatic re-queues. The next expiry is `failed`, not a loop.

## Multi-service GitHub scheduling

Migration `0025_webhook_project_outbox.sql` adds durable **initial scheduling**
for multi-service webhooks. The old fan-out could enqueue service A, fail at B,
return 202 anyway, and permanently mark the delivery queued. It also attached
each child to the project release only after Redis publication.

The webhook now prepares the service applications, then commits the release,
all child deployments, their exact push SHA and binding environment, stable job
IDs, outbox entries, and the delivery's release ID in one PostgreSQL transaction.
No job is published before that transaction commits. Discovery reads the pushed
SHA; recovery reads the saved plan rather than the current branch.

The handler attempts publication immediately. A Redis or placement failure
returns 503 and leaves scheduling pending. A fresh pending delivery remains busy
for its existing 20-second lease; after expiry, redelivery resumes the recorded
release before discovery or quota checks. Both API and worker recovery sweeps
also publish pending intent without needing GitHub to redeliver.

Publication is at least once: a crash after Redis accepts a job but before
PostgreSQL records acceptance can produce another message with the **same job
ID**. Worker lease acquisition admits one copy. Expired leases require recovery
to rotate the job ID before a new worker is admitted. A worker restart also
expires a lease acquired while the row was still `queued`.

The publisher uses a transaction-scoped advisory lock and a five-second timeout
per job, processes at most 100 jobs per pass, and delays failed background
attempts by 20 seconds. Initial scheduling retries do not consume the bounded
execution-recovery budget. Queued siblings are excluded from ordinary recovery
while any release outbox entry remains pending. The delivery becomes `queued`
only after every entry is published or its child has already been acquired or
closed. Deployment success still requires all required services to become live.

Application/settings preparation precedes the intent transaction and can be
repeated after a crash; it does not enqueue work. The outbox applies to
multi-service GitHub webhooks. Manual Deploy All and image rollback retain their
existing scheduling paths; single-application webhook retry retains its existing
deployment identity. After initial publication, ordinary queue-loss and execution
recovery still have their existing bounded retry policy.

### Verification recorded for this fix

- `go test ./... -count=1`, `go vet ./...`, and `go build ./...` passed.
- Offline regressions inject second/third enqueue failures and ambiguous Redis
  acceptance, verify one release and stable jobs, reject cross-project recovery,
  and exercise fresh-sweeper recovery without redelivery.
- PostgreSQL tests were added for atomic rollback, partial publication,
  concurrent retries/publishers, duplicate leases, and worker restart. They were
  **skipped** because `127.0.0.1:15432` refused connections. Redis integration was
  **skipped** because `127.0.0.1:6379` refused connections. Docker Desktop was
  unavailable. No live deployment or public GitHub delivery was tested.
- Race checks could not compile: the installed GCC reports
  `64-bit mode not compiled in`. This is not a race-test pass.

After the existing local test services are available, run:

```text
go test ./internal/store -run "TestWebhookProject.*AgainstPostgres" -v -count=1
go test ./internal/queue -run TestRedisEnqueueDequeueAgainstDocker -v -count=1
go test -race ./internal/httpapi ./internal/store ./internal/deploy ./internal/worker ./internal/queue ./internal/schedule -count=1
```

Inspect the verbose output for skips. Migration and actual PostgreSQL locking
behavior remain unverified until these integration tests run against PostgreSQL.

## What this does not do

- It does not move a running container to another machine.
- It does not make Redis durable. Postgres records the attempt; Redis only wakes a worker.
- It does not add a second control plane. One API and one Postgres remain a single failure domain.
- Docker resource limits (`--memory 256m`, `--cpus 0.5`, `--pids-limit 256`, `--cap-drop ALL`, no socket, no host bind) already apply at `docker run`. They are not a VM boundary. The build itself is `docker build` under the worker context, so a cancelled lease stops the build process. A container that shares the host kernel is not a separate virtual machine.
