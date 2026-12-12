# Checkpoint: increment 7.17, container usage telemetry

Branch `feat/7.17-usage-telemetry`, from the head of `fix/health-baseline` (`fb69502`+docs). Nothing pushed.
2026-12-12. 7.18 is **not** started.

## What was built

| Layer | Files | What it does |
|---|---|---|
| Store | `migrations/0026_container_usage.sql`, `store/usage.go` | `container_usage_samples`; batch insert (duplicate bucket ignored); owner-scoped `ListUsage`; `PruneUsage`; cascade with the deployment |
| Runtime | `runtime/usage.go`, `runtime/docker.go`, `runtime/limits.go` | `--label forge.managed/deployment/node` from a validated `Identity`; `ListLabelled`; `Stats`; row parser |
| Deploy | `deploy/saga.go` | passes the deployment and node ids to the runner |
| Sampler | `internal/usage/sampler.go` | 30 s loop, label cross-check against LIVE rows on this node, hourly prune |
| Config / worker | `config/config.go`, `cmd/worker/main.go` | `FORGE_USAGE_SAMPLE_EVERY`, `FORGE_USAGE_RETENTION` |
| API | `httpapi/usage.go`, `cmd/api/main.go` | `GET /applications/{id}/usage?window=1h\|24h\|7d` |
| Web | `usage-panel.tsx`, `usage-state.ts`, `api.ts`, application page | read-only card, no new dependency, no npm script |
| Docs | ROADMAP, ARCHITECTURE, UPGRADES, ADR 0003, plan | |

## Verified before any code (recorded in `PLAN_7.17.md`)

- `docker stats` reports 100% for **one core**: `--cpus 0.5` read 50.14%, `--cpus 2` with two busy loops read 198.41%.
- A missing name makes `docker stats` exit 1 with no output for the others, in either order. The plan's
  fallback (skip the tick) applies. This did not contradict the plan.
- `docker stats` has no `--filter`, so the sampler makes two calls.

## Verification (what ran, on this head)

| Command | Result |
|---|---|
| `go build ./...`, `go vet ./...` | pass |
| `go test ./... -count=1 -p 2 -v`, Compose Postgres `forge_test` + Redis | **529 passed, 0 failed, 10 skipped**, 17 packages ok. Before 7.17: 500 / 0 / 10. The 10 skips are the same ones (9 Windows symlink, 1 opt-in acceptance) |
| `go test -race -p 2 -count=1` in `golang:1.25`, four package groups, Postgres and Redis reachable | all packages ok, no `DATA RACE` |
| `govulncheck ./...` (local go1.26.7) | 14 reachable, all standard library, unchanged by 7.17 |
| `tsc --noEmit` (real compiler), `node --test --experimental-strip-types app/*.test.ts`, `npm run build` | pass; 11 web tests pass |
| End to end, throwaway test (not committed): real Postgres row, real container started through `HostDocker.RunLimited` with labels, second container with the **same labels** | 1 sample stored (cap 268435456 bytes), the look-alike rejected with a count-only warning, a different owner read 0 rows |

### Tests seen failing first

| Test | How it failed first |
|---|---|
| store usage tests | compile error (no symbols); then with the owner clause and with `ON CONFLICT` removed: `a different owner read 2 samples`, `duplicate key value violates unique constraint` |
| runtime label/parse tests | compile error (`Identity` undefined) |
| `TestStartContainerPassesDeploymentIdentity` | ran and failed: `runner got identity {DeploymentID: NodeID:}` |
| `TestSpoofedLabelProducesNoSample` | passes now; with the container-id half removed it failed (`stored 1 ... spoofed label was believed`), same for the node half |
| `TestUsageRejectsUnknownWindow` | ran and failed: `window "1h;drop": status = 200` (real bug, fixed: malformed query is a 400) |
| `TestOtherNodesContainersAreSkippedQuietly` | ran and failed: warned on a legitimate other-node container (real bug found in review, fixed) |
| config usage tests | compile error (fields undefined) |

Wrong-owner tests for the new route (owner request): 401 without a session; wrong owner and unknown id return
the **same 404 body**; the store is never queried for a stranger; owner gets 200.

## Inline security review

`/security-review` could not run: the repository has no `origin` remote. This is my own review of the diff.

- **Command injection:** `Stats` ids must match `^[0-9a-f]{12,64}$` and come after `--`; label values are UUIDs validated before argv; `ListLabelled` argv is fixed. Tested.
- **Spoofed labels:** image labels are inherited, so a label never authorises. A sample needs a LIVE row on this node with the same container id. Tested with fakes and on real Docker.
- **Authorisation:** session required; `loadApplication` returns the same 404 for missing and foreign; the SQL joins to `projects.owner_id`, so a future caller cannot forget the check.
- **Secrets:** labels and samples hold ids and numbers only; the warning logs counts, never label text.
- **Resource use:** two Docker processes per 30 s per node, 24 s timeout, one insert per tick, one pooled connection of five. API: window allow-list, 288 points, query capped at 50 000 rows.
- **Write isolation:** the sampler's `Store` interface has no deployment write.
- **Not covered / residual:** a container can still read its own labels (ids only, no secrets); `docker stats` output is trusted as numbers after parsing; I did not fuzz the parser.

## Known limits and not verified

- Containers started before this change carry no Forge labels and are not sampled until redeployed (stated in the plan, ADR 0003 and UPGRADES).
- One vanished container fails the whole `docker stats` call, so that tick (30 s) is lost.
- `ListUsage` caps at 50 000 rows, oldest first. Two concurrent containers for 7 days is 40 320, so this holds, but three or more concurrent live releases for 7 days would drop the newest. Not hit in practice.
- A full deploy through the real API, worker and Caddy, and the card in a browser, were run overnight: see `docs/audit/OVERNIGHT_REPORT.md` (superseding the earlier NOT VERIFIED line).
- **NOT VERIFIED:** Linux symlink tests were not rerun after these changes (they do not touch that code).
- `docker stats` was only exercised on Docker 29.6.1 Desktop (Linux engine). Other versions may format memory text differently; the parser skips what it cannot read.
- Ghost data: my end-to-end runs left `nodes` rows named `e2e-*` in `forge_test` (the repo has no node delete; I did not run SQL for it). A throwaway fault, same as the existing `ghost-*` rows.
- The Docker engine restarted once during the session and stopped the Compose containers; I restarted Postgres and Redis.

## How you verify it

```bash
go build ./... && go vet ./... && go test ./... -count=1 -p 2
FORGE_DATABASE_URL='postgres://forge:forge@127.0.0.1:15432/forge_test?sslmode=disable' \
FORGE_REDIS_URL='redis://127.0.0.1:6379/0' go test ./internal/store ./internal/usage ./internal/httpapi -run 'Usage|Sampler|Spoof' -v -count=1
cd web && node node_modules/typescript/bin/tsc --noEmit && node --test --experimental-strip-types app/*.test.ts
```

## Waiting on you

1. Review and accept (or change) ADR 0003 and the checkpoint.
2. Say whether to merge `fix/health-baseline` first, and the order for `feat/7.17-usage-telemetry`.
3. Authorize 7.18. Not started.

## Added after an independent review

- `container_id` is written in one place (`deploy.go:283`, from `Instance.ContainerID`), and both
  `RunLimited` and `RunJoinedLimited` return the full 64-hex id from `docker run -d`, which is what the
  sampler compares against `docker ps --no-trunc`. `startContainer` is the only caller that creates a
  container; restart goes through the normal deploy pipeline. So every Forge-started container is labelled.
- `staticcheck ./...`: the same 7 non-test findings as the baseline, none in 7.17 files.
- `gofmt` on the committed (LF) blobs of every Go file changed on this branch: no differences. The working
  copies are CRLF on this machine, so a local `gofmt -l` is not a valid check here.
- Offered, not done: add `./internal/usage/` to the race step in `.github/workflows/ci.yml`, which lists packages explicitly.
- Leftovers in `forge_test` from the end-to-end runs: 3 `e2e-*` node rows and 3 test users, no SQL run to remove them.
- Session housekeeping: Docker engine restarted once and exited the Compose containers with 255; `golang:1.25`
  was pulled; a temporary `forge-app-...717` image was built and removed; one `git stash`/`pop` round trip
  (checked intact); `forge-caddy-1` untouched; Docker Desktop left running; Compose postgres and redis stopped.

## Overnight verification (2026-12-12): see `docs/audit/OVERNIGHT_REPORT.md`
- Real stack run (API, worker, Caddy, Postgres `forge_test`, Redis): production, preview, redeploy, rollback and
  restart all produce containers with Forge labels; `container_id` is the full 64-hex id in every case.
- Samples match `docker stats` (memory exactly, CPU 495-504 millicores vs 49.5-49.75%).
- Owner 200; non-owner and unknown id 404 with the same body; no session 401.
- Fixes from that run, each test-first: usage card loading state and table padding (`7acae32`), newest rows kept
  when a window exceeds the row cap (`05625cd`, found by the security-engineer agent).
- Open, decisions for the owner: prune only runs while sampling is on, and a very large backlog could outlast
  the 30 s prune timeout (both in the report).
