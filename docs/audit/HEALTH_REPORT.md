# Forge health report (Stage B)

Date: 2026-12-11. Branch: `fix/health-baseline` (from `main` at `fdde528`), head `56b09ab`.
Only what was run is marked verified.

## Environment

| Item | Value |
|---|---|
| OS | Windows 11 amd64 |
| Go | 1.26.7 locally; `go.mod` and CI pin 1.22 (end of life) |
| Node | 22.23.5 (CI uses 20) |
| Docker / Compose | 29.6.1 / 5.3.0 |
| Native `-race` | not possible: gcc is 32-bit |
| WSL Ubuntu | present, repo clone at `~/forge-wsl`, **no Go installed** |

### Databases

| Who | Host | Database |
|---|---|---|
| Tests and the smoke run | `127.0.0.1:15432` (Compose Postgres), Redis `127.0.0.1:6379/0` | `forge_test` |
| Dev app (`.env`) | host not checked: the shell guard blocked reading `.env` | `forge`: the test guard refused `"forge"` for not ending in `_test`, read from `.env` |

They are different. Databases present: `forge`, `forge_restore`, `forge_test`, `postgres`.
To confirm the host yourself: `node -e "const u=new URL(process.env.FORGE_DATABASE_URL);console.log(u.host,u.pathname)"` after loading your `.env`, or open `.env` and read the line.

Dev backups taken before any test touched Postgres, outside the repo:
`C:\Users\reyan\forge-backups\forge-dev-20261211-163941.dump` and `forge-dev-20261211-224758.dump`
(`pg_dump -Fc` through `docker exec`; 20 table-data entries each).

## Results

| Check | Result |
|---|---|
| `go build ./...`, `go vet ./...` | pass (head) |
| `gofmt -l` | pass on all changed files (the repo lists 52 files only because of CRLF checkout) |
| `go mod verify` | pass |
| `go test ./... -count=1 -v` against `forge_test` + Redis (head `56b09ab` code) | **500 passed, 0 failed, 10 skipped**, 16 packages ok |
| same, earlier run | one run hit `fatal error: runtime: cannot allocate memory` in the compiler for `cmd/worker` and `githubapi` (941 MB of 15 GB free). Re-run of those two: pass |
| Race, `golang:1.22` container, `go test -race -p 2 -count=1`, five package groups one at a time, Postgres `forge_test` and Redis reachable from the container | **pass on head `56b09ab`+docs: 16 packages ok, no `DATA RACE`, no FAIL** (store 23s, httpapi 12s). Earlier run at `5c9558b` had Postgres tests skipping |
| Race through WSL | **NOT VERIFIED**: `go: command not found` in WSL. Commands below |
| `staticcheck ./...` | 7 non-test findings, all style except `runtime/health.go:204 drainBody unused`; none from this branch |
| `govulncheck ./...` | **fail**: 17 reachable vulnerabilities (below) |
| Web `npx tsc --noEmit` | pass (TypeScript 5.9.3). `rtk tsc` reports a `globals.css` error; it runs a different compiler |
| Web `node --test --experimental-strip-types app/*.test.ts` | 6/6 pass |
| `npm ci` / `npm audit` | install ok; 4 advisories (1 critical: `next`). After owner-approved `npm audit fix`: 2 left (1 high, 1 moderate, `next`'s bundled `postcss`); real `tsc` passes |
| `docker compose config --quiet` | pass |
| hadolint, trivy | **NOT VERIFIED**: not installed. The repo has no Dockerfile of its own besides generated and testdata ones. `docker run --rm -i hadolint/hadolint < Dockerfile`, `trivy image caddy:2-alpine` |

### Skipped tests (10)

All remain for a reason other than Postgres or Redis.

- 9 need symlinks, which Windows blocks without Developer Mode: `TestCheckWorkspaceSizeSkipsSymlinks`,
  `TestRemoveGitMetadataUnlinksSymlinkWithoutDeletingTarget`, `TestBuildCacheKeyDoesNotFollowSymlinks`,
  `TestRefuseIncompleteCheckoutSkipsSymlink`, `TestConfineRootRejectsSymlinkOutOfClone`,
  `TestWriteIfAbsentDoesNotWriteThroughSymlink`, `TestRefuseEscapingSymlinksAllowsInternalLinks`,
  `TestRefuseEscapingSymlinksRejectsLoop`, `TestHandlerRefusesSymlinkOutOfWorkspace`.
  All 9 pass in Linux (Docker, `golang:1.22`, run on the head code).
- 1 is opt-in: `TestAcceptanceGitHubTrees` needs `FORGE_ACCEPTANCE=1`, network and Docker.
  NOT VERIFIED: `FORGE_ACCEPTANCE=1 go test ./internal/deploy -run TestAcceptanceGitHubTrees -v`.

## Fix commits and the regression test that ran

Each test was seen failing before its fix.

| Commit | Test (ran in the full run, passed) |
|---|---|
| 10b13ce guard | `TestRequire…` in `internal/testdb` (9 cases) |
| beb1bd2 | `TestGitAuthTokenNotSentToOtherHost`, `TestGitAuthTokenAppliesToGitHub` |
| 0737992 | `TestHandlerRefusesSymlinkOutOfWorkspace` (4 cases), `TestConfineRootRejectsSymlinkOutOfClone`, `TestWriteIfAbsentDoesNotWriteThroughSymlink`: **skipped on Windows, passed in the Linux container** |
| 51fc10c | `TestRealCaddyDoesNotForwardSessionCookie` (4 routes, real Caddy) |
| d59abb7 | `TestCrossOriginWritesAreRefused` (8 cases) |
| 314b5f4 | `TestRunningReportsDaemonFailure`, `TestRunningMissingContainerIsNotAnError` |
| b5530d6 | `TestDependencyFailureMarksDeploymentFailedOnLeasingWorker` |
| 5c9558b | `TestRollbackCopiesListenPortAgainstPostgres`, `TestHandlerRollbackKeepsListenPort` |
| e4e0547 | `TestEnvValueTooLongOnceSealedAgainstPostgres`, `TestPutEnvTooLongOnceSealedIsBadRequest` |
| 8d4647c | `TestNeverHeartbeatedNodeBecomesStaleAgainstPostgres` |

Also ran and passed: `TestSagaCompensationAgainstPostgres`, `TestClaimQueuedJobAgainstPostgres`,
`TestWebhookProjectAtomicIntentAgainstPostgres`, `TestWebhookProjectPartialPublishAgainstPostgres`,
`TestWebhookProjectConcurrentRetriesAgainstPostgres`. No fix commit's test failed to run.
`TestPutEnvTooLongOnceSealedIsBadRequest` was written with the fix (the error type did not exist
before), so only its Postgres counterpart was seen failing.

Behaviour changes:

- A repository with an absolute symlink, or one that leaves the clone, now fails in detecting.
- State-changing browser requests from another origin get 403.
- An env value over 3038 bytes gets a 400 with the reason instead of a 500.
- A running Caddy keeps its old routes until Forge next applies configuration.
- Rollbacks created before the fix keep a wrong stored port.

Linux commands for the symlink tests:

```bash
MSYS_NO_PATHCONV=1 docker run --rm -v "C:/Users/reyan/OneDrive/Desktop/Projects/Forge:/src:ro" -v forge-gomod:/go/pkg/mod -w /src golang:1.25 go test ./internal/runtime ./internal/deploy -run 'Symlink|WriteThrough|RefuseEscaping|ConfineRoot' -v -count=1
```

## Env value limit (previously confirmed, now handled)

`CHECK (char_length(value) <= 4096)` in `0003_applications.sql` applies to ciphertext, so the
longest storable value is 3038 bytes (non-ASCII fewer characters). Before: 4096 characters gave
`violates check constraint ... (SQLSTATE 23514)` and a 500. Now: 400 with
`env value is too long to store encrypted (at most 3038 bytes)`, on put, replace and merge, with the
stored set unchanged. Not done: storing the full 4096, which needs a migration that drops and
re-adds the constraint. That is destructive-class SQL, so it is your call.

## Backup and restore drill

`go run ./cmd/backup -out C:/Users/reyan/forge-backups/drill-….sql` (dev database `forge`) then
`go run ./cmd/backup -restore …` into `forge_restore_drill` (created for the drill, dropped
afterwards; databases after: `forge forge_restore forge_test postgres`). No host `pg_dump` or
`psql`, so the Docker fallback ran.

- Backup: 15 s, 159,365 bytes. Restore: 2 s.
- All 20 tables compared by `count(*)` in source and restored database: identical.

| Table | Rows | Table | Rows |
|---|---|---|---|
| application_domains | 0 | nodes | 8 |
| application_env_vars | 4 | project_deployment_services | 0 |
| application_github | 2 | project_deployments | 0 |
| application_links | 0 | project_job_outbox | 0 |
| application_volumes | 0 | projects | 10 |
| applications | 11 | schema_migrations | 25 |
| audit_events | 131 | sessions | 7 |
| build_cache | 0 | users | 6 |
| deployments | 47 | github_accounts | 1 |
| github_oauth_states | 1 | github_webhook_deliveries | 24 |

The backup file is a secret (sealed env, user rows) and sits outside the repo and outside OneDrive.

## End-to-end smoke (against `forge_test`)

API, worker, Next dev server and Caddy running locally; requests went through
`127.0.0.1:3000/forge-api` with browser-style `Origin` and `Sec-Fetch-Site: same-origin` headers.
`forge://hello` (the bundled copy of `internal/runtime/testdata/hello`).

| Step | Time from start | Result |
|---|---|---|
| signup, `/auth/me` | 0.4 s | session ok |
| cross-origin write (`Origin` on :9080, `same-site`) | 0.4 s | 403 as intended |
| set `local_host=smoke` | 0.9 s | saved |
| deploy 1 | 1.2 s to 8.2 s | LIVE, `duration_ms` 6728, port 8080 (`dockerfile_expose`) |
| application health | 8.5 s | healthy |
| `http://smoke.localhost:9080/` | 8.8 s | 200, body `hello from forge` |
| deploy 2 | 9.6 s to 14.3 s | LIVE, route 200 |
| rollback to deploy 1 | 15.0 s to 19.7 s | LIVE, port 8080 kept, route 200 |
| stop | 20.1 s | 200; route 404 six seconds later |

API and worker logs: no errors or panics. Not verified: a real browser session (the dashboard
pages themselves), because no browser was driven. The hello app listens on 8080, the default, so the
smoke does not distinguish the rollback-port fix; the Postgres and pipeline tests do.
Smoke side effect: two leftover Docker images `forge-app-…` and rows in `forge_test`. The first smoke
attempt also failed in my script (missing `password_confirm`), not in Forge.

## Race detector: commands for you

WSL has no Go. Either install Go 1.22+ there, or use a container with the services reachable:

```bash
# in WSL, after installing Go (needs your approval to install)
cd ~/forge-wsl && git pull && \
FORGE_DATABASE_URL='postgres://forge:forge@127.0.0.1:15432/forge_test?sslmode=disable' \
FORGE_REDIS_URL='redis://127.0.0.1:6379/0' CGO_ENABLED=1 go test -race ./... -count=1
```

```bash
# Docker, with Postgres and Redis on the host
MSYS_NO_PATHCONV=1 docker run --rm --add-host host.docker.internal:host-gateway \
  -v "C:/Users/reyan/OneDrive/Desktop/Projects/Forge:/src:ro" -v forge-gomod:/go/pkg/mod -w /src \
  -e FORGE_DATABASE_URL='postgres://forge:forge@host.docker.internal:15432/forge_test?sslmode=disable' \
  -e FORGE_REDIS_URL='redis://host.docker.internal:6379/0' \
  golang:1.25 go test -race -count=1 ./...
```

The `~/forge-wsl` clone's `origin` is the local Windows repo, so `git pull` fetched this branch's commits.

## Linters installed during this stage

`staticcheck` and `govulncheck` were absent. The master prompt allowed installing them, so I ran
`go install honnef.co/go/tools/cmd/staticcheck@latest` and
`go install golang.org/x/vuln/cmd/govulncheck@latest` (binaries in `%USERPROFILE%\go\bin`; no change
to the repository). Say if you want them removed.

## Open findings, by severity

1. **High, needs your decision: govulncheck fails.** 17 reachable vulnerabilities: Go standard
   library (`net/http`, `crypto/x509`, `crypto/tls`, `mime/multipart`; fixed in Go 1.26.12), `pgx` v5.7.4
   (GO-2026-5004, SQL injection via dollar-quoted placeholders, fixed in 5.9.2) and
   `golang.org/x/text` v0.21.0 (fixed in 0.41.0). The fixed module versions need Go 1.25, while
   `go.mod` says 1.22. This is a toolchain upgrade and affects CI, so it was not done.
2. **High: web advisories, partly fixed.** `npm audit fix` (owner-approved, `web/` only) moved the
   lockfile only (`package.json` unchanged): `next` 15.5.25 to 15.5.29, `sharp` 0.35.4 to 0.35.6 and its
   platform binaries, `source-map-js` and `postcss` patch bumps. The critical advisory is gone. 2 remain
   (1 high, 1 moderate): `next` bundles `postcss@8.4.31`, and the only fix offered is `npm audit fix --force`,
   a breaking change, so it was not run. Lockfile committed after owner review. The 2 remaining advisories (1 high, 1 moderate, `next`'s bundled
   `postcss@8.4.31`) are **accepted by the owner, pending an upstream `next` release**; `npm audit fix --force`
   is not to be run.
3. Medium: H6 (waiting on a dependency spends the recovery budget), H7 (route updates are not
   serialised), M2 (Deploy All enqueues before recording the saga), M3, M11 (see ANALYSIS.md).
4. Medium: the control plane keeps `.forge/data.key` and backups under the OneDrive folder, so they sync
   to the cloud.
5. Low: `httpapi/envtemplate.go:112` returns the store's error text, which can include driver
   messages, in a 400 body.
6. Low: a container's published loopback port bypasses Caddy, so a browser opening it still sends
   the session cookie.
7. Low (test hygiene): `project_outbox_integration_test.go` leaves node rows behind (its cleanup
   `DELETE` fails on a foreign key and the error is discarded). That is how `forge_test` got its
   eight ghost nodes.
8. Low: `go.mod` pins Go 1.22 (end of life); CI uses Node 20; the web tests need Node 22.
9. Low: `runtime/health.go:204 drainBody` is unused; staticcheck style findings listed above.
10. Wrong-owner 404 tests exist for 3 of 66 routes: a prerequisite for increment 7.22.


## What a Go 1.25 upgrade would change (not done; waiting for the owner's go-ahead)

Source: `govulncheck ./...` on the head with local Go 1.26.7 (exit 3), then `go mod download` of the fixed
versions to read their `go` directives. Nothing in the repository was changed.

### The 17 findings split into two different fixes

**14 are in the Go standard library.** They are fixed by the *toolchain patch level*, not by the `go` line in
`go.mod`. The local toolchain is 1.26.7; every one is fixed by 1.26.12.

| Package | IDs | Fixed in |
|---|---|---|
| `net/http` | GO-2026-7052, 7051, 7049 | 1.26.12 |
| `net/http` | GO-2026-6859 | 1.26.11 |
| `crypto/x509` | GO-2026-6809 | 1.26.10 |
| `net/http` | GO-2026-6617, 6613, 6612, 6611, 6610, 6605, 6603 | 1.26.9 |
| `net/textproto` | GO-2026-6608 | 1.26.9 |
| `crypto/tls` | GO-2026-6607 | 1.26.9 |

**3 are in modules**, and these need `go.mod` changes:

| Module | Now | Fixed in | IDs | Fixed version's `go` directive |
|---|---|---|---|---|
| `github.com/jackc/pgx/v5` | v5.7.4 | v5.9.2 | GO-2026-5004 (SQL injection via dollar-quoted placeholders) | 1.25.0 |
| `golang.org/x/text` | v0.21.0 | v0.41.0 | GO-2026-6629 | 1.25.0 |
| `golang.org/x/text` | v0.21.0 | v0.39.0 | GO-2026-5970 (covered by v0.41.0) | 1.25.0 |

Because those module versions declare `go 1.25.0`, taking them forces the `go` line in `go.mod` to 1.25.0.
`go get` would also raise transitive modules (`golang.org/x/crypto` v0.31.0 and others) and rewrite `go.sum`.

### Files that would change

1. `go.mod`: `go 1.22` to `go 1.25.0` (plus a `toolchain` line if pinned); `pgx/v5` to v5.9.2,
   `golang.org/x/text` to v0.41.0, and whatever `go mod tidy` pulls up. `go.sum` regenerates.
2. `.github/workflows/ci.yml`: `setup-go` has `go-version: "1.22"`. It must become at least 1.25 and, to clear
   the stdlib findings, a patch level that carries the fixes (1.26.12 or the newest 1.25.x that does; I did not
   confirm which 1.25.x patch has every fix, only that 1.26.12 does). Also worth adding a `govulncheck` step;
   CI has none today. The `race` step is unaffected by the version but is a subset of packages.
3. `README.md:31`: "Go 1.22+" prerequisite becomes 1.25+.
4. `deploy/oci/install-forge.sh:230`: installs `golang-go` from apt. The distro package may be older than 1.25,
   and a `go 1.25.0` module then fails to build there (or downloads a toolchain if `GOTOOLCHAIN` allows it).
   The installer would need a pinned Go download or an explicit `GOTOOLCHAIN` decision. Needs a design choice.
5. Dockerfiles: Forge has no Dockerfile of its own (`git ls-files` shows only detect source and test
   fixtures). `docker-compose.yml` has no Go image. So no Dockerfile change. The `golang:1.22` image used for
   `-race` and symlink tests in this audit would become `golang:1.25` (or newer).
6. `docs/ROADMAP.md:416` and this report mention `golang:1.22` commands; update them.
7. `docs/UPGRADES.md` note, plus an ADR (CLAUDE.md requires both for an increment-sized change).

### Risks

- Three minor Go releases of runtime and library behaviour change between 1.22 and 1.25. I have not read the
  release notes for this report, so I cannot name specific regressions. The full suite, the integration tests
  and `-race` must be rerun after the change; that is the only evidence that counts.
- `pgx` v5.7.4 to v5.9.2 spans many releases; the store package is the only caller, so the integration tests
  against Postgres are the proof, not unit tests.
- A stdlib-only path exists: install Go 1.26.12 locally and keep `go 1.22` in `go.mod`. That clears the 14
  stdlib findings but not the 3 module ones, and CI would still test against 1.22 stdlib.

### Verification plan after approval

`go mod tidy`, `go build ./...`, `go vet ./...`, `go test ./... -count=1 -p 2`, integration tests with
`docker compose up -d`, `go test -race` in a `golang:1.25` container, and `govulncheck ./...` expecting zero
reachable findings. None of these has been run against a 1.25 `go.mod`.


## Go 1.25 bump: applied (2026-12-12, owner-approved)

Changed: `go.mod` (`go 1.22` to `go 1.25.0`; no `toolchain` line was added), `go.sum`, `.github/workflows/ci.yml`
(`setup-go` `1.25.x`), `README.md` prerequisite, and the runnable `golang:` commands in this report and the
7.17 plan (the `golang:1.22` image uses `GOTOOLCHAIN=local` and refuses a `go 1.25.0` module). Historical
statements of what was run on `golang:1.22` were left as written.

Module changes from `go get` + `go mod tidy`: `pgx/v5` 5.7.4 to 5.9.2, `golang.org/x/text` 0.21.0 to 0.41.0,
`golang.org/x/sync` 0.10.0 to 0.22.0 (indirect), and two new indirect entries `github.com/kr/text` v0.2.0 and
`github.com/rogpeppe/go-internal` v1.16.0. `golang.org/x/crypto` stays at v0.31.0.
No Dockerfile changed: Forge has none of its own (`pack_dockerfile.go` generates recipes for user apps; the
others are test fixtures).

Verification, local toolchain `go1.26.7 windows/amd64`, Compose Postgres (`forge_test`) and Redis reachable:

| Check | Before | After |
|---|---|---|
| `go build ./...`, `go vet ./...` | pass | pass |
| `go test ./... -count=1 -p 2 -v` (counted `--- PASS/FAIL/SKIP`) | 500 / 0 / 10 | **500 / 0 / 10**, 16 packages ok |
| `govulncheck ./...` reachable | 17 (14 stdlib + pgx + 2 x/text) | **14, all Go standard library** |

The 14 left are fixed by Go **1.26.12**, which is a local toolchain install, not a repository change. I did not
install it. After installing it, rerun `govulncheck ./...` expecting 0 reachable. govulncheck also lists 4
vulnerabilities in imported packages and 23 in required modules that the code does not call (not counted).
Not rerun on this commit: `go test -race` (last clean run was on `golang:1.22` before the bump; rerun on
`golang:1.25` is NOT VERIFIED).

### `deploy/oci/install-forge.sh`: NOT edited (owner decides when it is reviewed)

Line 230 installs `golang-go` from apt. With `go 1.25.0` in `go.mod`, an older distro Go cannot build Forge
(or, if it is 1.21+, tries to download a toolchain, which may fail offline or be blocked). Which Ubuntu the
Oracle image uses was not checked, but the distro package is very likely below 1.25. Options: install a pinned
tarball from go.dev with a verified SHA-256 for the right CPU architecture (preferred, reproducible), or set
`GOTOOLCHAIN` deliberately and allow the download. Either is a design choice for the Oracle review step.

### Offered, not done

A `govulncheck` step in CI (CI has none today).
