# Plan: Phase 7 increment 7.17, container usage telemetry

Status: **approved by the owner 2026-12-12 with the decisions in "Owner decisions" below.** Written on `fix/health-baseline`, implemented on `feat/7.17-usage-telemetry`.
Source for every claim below is the code at head plus `ANALYSIS.md` section 6. Items I could not confirm are
marked **(I)** (inferred) or **NOT VERIFIED**.

The ROADMAP 7.17 entry was added as the first commit of the branch.

## Owner decisions (2026-12-12)

Containers are identified by **Docker labels**, not names. Sample every **30 s**, keep **7 days**. Branch
`feat/7.17-usage-telemetry` from the head of `fix/health-baseline`. First commit is the ROADMAP entry. Tests are
written first and seen failing. Add wrong-owner 404 tests for the new usage route. Stop at the checkpoint; do not
start 7.18.

## Verification results (run 2026-12-12 before any code)

Docker 29.6.1, host with 16 logical CPUs. Test containers used `golang:1.25` with `--entrypoint sh` busy loops and
were removed by ID afterwards.

| Question | Observed | Consequence |
|---|---|---|
| Does `docker stats` report CPU per core? | `--cpus 0.5`, one busy loop: **50.14%**. `--cpus 2`, two busy loops: **198.41%** (above 100%, so 100% is **one core**, not the whole host) | `CPUMillis = round(percent * 10)`; 500 means half a core, same unit as `applications.cpu_millis`. The (I) is now verified. |
| Missing name in a batch? | `docker stats --no-stream a nonexistent` and `nonexistent a`: **exit 1**, `Error response from daemon: No such container: nonexistent`, **no output for `a`** in either order | One vanished container fails the whole batch. The plan's fallback is therefore required, not optional (below). This matches the plan's stated fallback, so it is not a contradiction. |
| Does `docker stats` have a `--filter`? | No. Flags are `--all`, `--format`, `--no-stream` | Selection by label must be done with `docker ps`. |
| `docker ps --filter label=forge.verify=1 --format '{{.ID}} {{.Label "forge.verify"}}'` | Lists both test containers with the label value | Usable for the label lookup. |
| Memory text | `436KiB / 7.401GiB`, `576KiB / 7.401GiB` (IEC units, up to 3 decimals). With no `--memory` the limit is host RAM | Parser must handle B, KiB, MiB, GiB (and tolerate kB/MB/GB). Forge always passes a memory cap, so the limit is the cap. |
| Other fields | JSON keys `CPUPerc`, `MemUsage`, `MemPerc`, `PIDs`, `ID`, `Name`, `Container` | `--format '{{json .}}'` is stable to parse. |

## Revised design: labels and a two-call sampler

1. `docker run` gets `--label forge.managed=1 --label forge.deployment=<deployment id> --label forge.node=<node id>`,
   set by Forge in `dockerRunArgs`. This **does change container creation** (the first draft of this plan said it
   would not); it is the owner's decision. Labels carry identifiers only, never env values or secrets.
2. Each tick: `docker ps --filter label=forge.managed=1 --format '{{.ID}} {{.Label "forge.deployment"}}'`, then
   `docker stats --no-stream --format '{{json .}}' <ids>`. Two calls per tick for the whole node.
3. **A label is never trusted alone.** An image `LABEL` is inherited by every container created from it, so a
   tenant's Dockerfile can claim `forge.deployment=<someone else's id>`. Forge's run-time `--label` overrides the
   image label for containers started after this change, but containers started before it carry only image
   labels (or none). Rule: a sample is stored only when the labelled deployment id is a **LIVE row on this node**
   whose stored `container_id` (or `container_name`) matches the container Docker reported. Otherwise it is dropped
   and counted in a warn log (no label value is logged). Test with a spoofed label.
4. If `docker stats` still fails (a container vanished between the two calls), the tick is skipped and logged.
   The next tick is 30 s later. No retry loop, no per-container fallback.
5. **Containers started before this change have no Forge labels, so they get no samples until their application is
   redeployed.** Stated here, in the ADR and in UPGRADES. No backfill and no relabelling of running containers.
6. To keep the change small, the identity is carried on the existing `runtime.Resources` value that the
   `RunLimited` / `RunJoinedLimited` paths already pass (new field `Identity`, zero value means no labels). The
   alternative, new parameters, would silently stop matching the type assertions in `saga.go` for any fake with the
   old signature. The cost is that `Resources` now holds one non-limit field; documented at the field.

## Goal

Measure what each live container actually uses (CPU, memory, processes) on the node that runs it, store it as a
bounded time series, and show it to the owner. This is the data the Autopilot needs. 7.17 **only measures**.
Recommendations are 7.18, applying them is 7.19. Nothing here changes a limit, a container, or a route.

## Where it plugs in (existing seams)

| Need | Existing seam | Evidence |
|---|---|---|
| Which containers to sample | `ListLiveDeployments` (all nodes), then filter `NodeID == this node` and `ContainerName != ""` | `store/deployment.go:295`, `Deployment.NodeID`, `ContainerName` |
| A periodic loop in the worker | `heartbeatNode` ticker in `cmd/worker/main.go:207` and `deploy.RunSweep` | same file, `deploy/sweep.go:176` |
| Calling Docker | `HostDocker` methods with argv only and `validateContainerName` | `runtime/docker.go:72`, `runtime/inspect.go:29` |
| Owner-checked read API | the `GET /applications/{id}/health` pattern; wrong owner is 404 | `httpapi/health.go:205` |
| Migrations | next number is **0026** (last is `0025_webhook_project_outbox.sql`) | `store/migrations` |

No parallel mechanism is added: a new ticker beside the existing ones, a new `HostDocker` method, one table,
one read route.

## What changes

1. **`internal/runtime/stats.go` (new).** `HostDocker.Stats(ctx, names []string) ([]ContainerUsage, error)`.
   One `docker stats --no-stream --format '{{json .}}' -- name1 name2 ...` call for the whole node, not one per
   container. Every name goes through `validateContainerName`; argv only, no shell. A pure
   `parseStats([]byte)` does the work so it is testable without Docker. `ContainerUsage` holds
   `Name`, `CPUMillis` (int), `MemUsedBytes`, `MemLimitBytes`, `Pids`.
2. **`internal/store/migrations/0026_container_usage.sql` + `internal/store/usage.go` (new).** Table
   `container_usage_samples(application_id, deployment_id, node_id, sampled_at, cpu_millis, mem_used_bytes,
   mem_limit_bytes, pids)`, `deployment_id` and `application_id` `ON DELETE CASCADE` (project delete must not
   leave samples), `CHECK` bounds on every number, unique `(deployment_id, sampled_at)` so a second worker
   with the same node name cannot double-count (the "duplicate-named workers" risk in ANALYSIS), index on
   `(application_id, sampled_at)`. Store methods: `InsertUsageSamples` (one multi-row insert per tick, so one
   pool connection of 5), `ListUsage(ctx, ownerID, applicationID, since)` (joins to the project owner),
   `PruneUsage(ctx, before)`.
3. **`internal/worker/sampler.go` (new; or `internal/deploy` if that matches nearby code better, decided on
   reading).** `RunSampler(ctx, Sampler{...}, every)`. Per tick: list live rows for this node, call `Stats`,
   drop names Docker did not return, insert. Prune once an hour with the same loop, not at boot only. Bounded:
   a per-tick context timeout shorter than the interval, one tick at a time (no overlap).
4. **`cmd/worker/main.go`.** Start the sampler beside `heartbeatNode`. Config: `FORGE_USAGE_SAMPLE_EVERY`
   (default 30s, minimum 10s) and `FORGE_USAGE_RETENTION` (default 7 days) in `internal/config`; `off` for the
   sample interval disables it, like `FORGE_BUILD_CACHE=off`.
5. **`internal/httpapi/usage.go` (new) and one route** `GET /applications/{id}/usage?window=1h|24h|7d`.
   Session required, owner required, wrong owner and unknown id are both 404. Returns the series plus
   `avg`, `p95`, `max` per metric and the sample count. Server-side window cap; no free-form timestamps.
6. **`web/app/applications/...`** a read-only "Usage" panel (table or simple sparkline, no chart dependency).
   No new npm dependency.
7. **Docs.** ROADMAP 7.17 entry, ARCHITECTURE (schema and the worker loop), UPGRADES (new migration, new env
   vars), ADR for "usage is sampled by the worker from `docker stats`, retained N days".

## Design decisions I need you to confirm

- **Labels vs names.** DECIDED by the owner: labels (see "Revised design"). My earlier proposal to use
  `container_name` was overruled.
- **Interval and retention.** DECIDED: 30 s and 7 days, about 20k rows per container for a week. An estimate, not measured.
- **CPU unit.** VERIFIED (see results above): 100% is one core. `CPUMillis = round(percent * 10)`. The column stores millicores of one core (500 = half a core), which
  matches `cpu_millis` on the application, so 7.18 can compare like with like.
- **Resource snapshot.** The deployment row does not record the limits it ran with (ANALYSIS blocker for 7.18, 7.19).
  7.17 stores `mem_limit_bytes` per sample, which is the limit Docker actually enforced, so a window that spans a
  limit change is still interpretable. It does not add columns to `deployments`.

## Failure behaviour (must hold, each has a test)

(Superseded where it conflicts with "Revised design" above, which is based on the verified behaviour.)

- Telemetry **never** changes deployment state. A `docker stats` error, a missing container, or a failed insert
  is logged at warn and the tick ends. It does not call `Running`, `Stop`, or `UpdateDeployment`
  (H8 "Running treats errors as stopped" does not apply because the sampler never asks that question).
- A container that vanishes between the two calls fails the whole `docker stats` batch (VERIFIED, exit 1, no
  output). The tick is skipped; the label lookup keeps that window to a fraction of a second.
- Worker restart: the loop starts clean; no state to recover. Samples older than retention are pruned.
- Postgres down: the insert fails, the tick is skipped, the next tick tries again; the loop never blocks the
  heartbeat or the job consumer (separate goroutine, own timeout).

## Security review points

- No secrets: stats output has names and numbers only. Env values never pass through this path.
- Names come from our own DB, not the client, and are still validated before they reach argv.
- API: session required (401), owner required (wrong owner is 404, same body as unknown id), window parameter
  allow-listed, row count bounded by window and interval.
- Resource use: one `docker stats` process per tick for the whole node, timeout enforced, pool use is one
  connection per tick.
- Cascade: deleting a project removes its samples (test).

## Tests (written first and seen failing, per the project rule)

| Layer | Test | Proves |
|---|---|---|
| runtime unit | `parseStats` table: `0.00%`, `12.5%`, `MiB`/`GiB`/`kB` units, `--` placeholders, empty output, malformed line | parsing and units |
| runtime unit | `dockerRunArgs` emits the three labels from `Identity`, none when it is zero; `Stats` rejects an id that is not hex before running anything | labels and injection guard |
| worker unit | a container whose image label claims another deployment's id, or whose id does not match the LIVE row's container, produces no sample | spoofed-label defence |
| store integration (`forge_test`) | insert then list; duplicate `(deployment_id, sampled_at)` ignored; prune keeps recent; project delete cascades; out-of-range value refused by `CHECK` | schema and invariants |
| store integration | `ListUsage` for the wrong owner returns nothing | owner scoping at the query |
| worker unit with a fake Docker and fake store | only this node's live rows are sampled; a missing name is skipped; `Stats` error does not stop the loop and writes nothing; no deployment write ever happens | failure rules |
| httpapi | no session gives 401; wrong owner gives 404 (identical to unknown id and equal body); owner gets 200; bad `window` gives 400 | authz negatives (owner-requested) |
| web | the project has no `npm test` script, so a `node --test --experimental-strip-types` file for any pure formatting helper, run the way the health report documents. No script is added | UI logic |

## How you verify it (after implementation)

```bash
go build ./... && go vet ./... && go test ./... -count=1 -p 2
go test -race -p 2 -count=1 ./internal/store/... ./internal/worker/... ./internal/runtime/... ./internal/httpapi/...   # in the golang:1.25 container, see HEALTH_REPORT
govulncheck ./...            # expect the same 17 until the Go decision is made; no new ones
cd web && npx tsc --noEmit
docker compose up -d postgres redis
# manual: deploy the hello sample, wait two intervals, then
#   curl -b <cookie> http://127.0.0.1:8080/applications/<id>/usage?window=1h
# and as a second user: expect 404.
```

Definition of done also requires `/security-review` (note: it needs an `origin` remote, which this repo does not
have; the fallback used so far is the read-only `security-engineer` agent), the docs, the ADR and the UPGRADES note.

## Out of scope for 7.17

Recommendations (7.18), applying limits (7.19), idle sleep (7.20), savings numbers (7.21), RBAC (7.22), policy
(7.23), audit chain (7.24). No change to deploy ordering, rollback, or Caddy. Container creation changes only by the three `--label` flags. No new dependency.

## Branch and commits

New branch `feat/7.17-usage-telemetry` from the tip of `fix/health-baseline` (or from `main` once that branch is
merged; your call). Roughly six commits, tests in the same commit as the code: migration and store; runtime
`Stats`; sampler and worker wiring; API route; web panel; docs and ADR.

## Open questions

1. Approve the plan as written, or change the interval, retention, or label decision above?
2. Branch from `fix/health-baseline` or wait until it is merged?
3. Should 7.17 include the wrong-owner 404 tests for the other routes? I say no: that is the prerequisite for
   7.22 and would widen this increment.

## Deviations from this plan found while building

- `container_usage_samples` has no `application_id` column. The application is reached through
  `deployments`, which removes a denormalised value that could disagree with its deployment.
- The sampler lives in a new package `internal/usage`, not `internal/worker`.
- Container ids are compared, not names (stronger: only Forge ever records the id).
- A container labelled with another node's id is skipped silently, because two workers can share one Docker
  daemon. Only a container that claims this node and fails the check raises a warning (count only).
- The API sends at most 288 points per release and summarises all raw samples.
- A malformed query string is a 400 (`window=1h;x` would otherwise fall back to the default window).

