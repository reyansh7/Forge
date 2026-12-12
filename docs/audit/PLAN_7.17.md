# Plan: Phase 7 increment 7.17, container usage telemetry

Status: **proposed, not approved, nothing implemented.** Written 2026-12-12 on `fix/health-baseline`.
Source for every claim below is the code at head plus `ANALYSIS.md` section 6. Items I could not confirm are
marked **(I)** (inferred) or **NOT VERIFIED**.

`ROADMAP.md` has no 7.17 entry yet (it stops at 7.16). On approval, the first commit adds one.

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

- **Labels vs names.** ANALYSIS lists "no Docker labels" as a blocker for 7.17. I propose **not** adding labels:
  join by `container_name` (unique per node, already stored, already validated). Adding labels changes
  `docker run` for every deploy, which is a larger blast radius than telemetry deserves. Say if you want labels.
- **Interval and retention.** 30s and 7 days is about 20k rows per container for a week. Fine for a lab, and
  stated as an assumption, not measured. Alternative: 60s, 3 days.
- **CPU unit.** ANALYSIS marks "docker stats 100% means one core" as **(I)**. First task of the increment, before
  any code, is to run a real container under load and compare `docker stats` with the container's `--cpus`
  limit, then fix the `CPUMillis` formula. The column stores millicores of one core (500 = half a core), which
  matches `cpu_millis` on the application, so 7.18 can compare like with like.
- **Resource snapshot.** The deployment row does not record the limits it ran with (ANALYSIS blocker for 7.18, 7.19).
  7.17 stores `mem_limit_bytes` per sample, which is the limit Docker actually enforced, so a window that spans a
  limit change is still interpretable. It does not add columns to `deployments`.

## Failure behaviour (must hold, each has a test)

- Telemetry **never** changes deployment state. A `docker stats` error, a missing container, or a failed insert
  is logged at warn and the tick ends. It does not call `Running`, `Stop`, or `UpdateDeployment`
  (H8 "Running treats errors as stopped" does not apply because the sampler never asks that question).
- A name that vanished between listing and `docker stats` must not poison the batch. **NOT VERIFIED:** whether
  `docker stats --no-stream a missing` prints the others or fails whole. First step is to check with the real
  CLI; the fallback is to filter names through one `docker ps --format '{{.Names}}'` call first.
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
| runtime unit | `Stats` rejects an invalid container name before running anything | injection guard |
| store integration (`forge_test`) | insert then list; duplicate `(deployment_id, sampled_at)` ignored; prune keeps recent; project delete cascades; out-of-range value refused by `CHECK` | schema and invariants |
| store integration | `ListUsage` for the wrong owner returns nothing | owner scoping at the query |
| worker unit with a fake Docker and fake store | only this node's live rows are sampled; a missing name is skipped; `Stats` error does not stop the loop and writes nothing; no deployment write ever happens | failure rules |
| httpapi | no session gives 401; wrong owner gives 404 (identical to unknown id); owner gets 200; bad `window` gives 400 | authz negatives |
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
(7.23), audit chain (7.24). No change to deploy, rollback, Caddy, or container creation. No new dependency.

## Branch and commits

New branch `feat/7.17-usage-telemetry` from the tip of `fix/health-baseline` (or from `main` once that branch is
merged; your call). Roughly six commits, tests in the same commit as the code: migration and store; runtime
`Stats`; sampler and worker wiring; API route; web panel; docs and ADR.

## Open questions

1. Approve the plan as written, or change the interval, retention, or label decision above?
2. Branch from `fix/health-baseline` or wait until it is merged?
3. Should 7.17 include the wrong-owner 404 tests for the other routes? I say no: that is the prerequisite for
   7.22 and would widen this increment.
