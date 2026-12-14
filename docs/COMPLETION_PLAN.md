# Completion plan: single-user Forge on one arm64 VM

Written 2026-12-12 on branch `feat/completion` (from `feat/usage-hardening`). Local commits only. Nothing is pushed, no cloud resource is created, no Oracle credential is touched.

The goal has seven items. Each row says what exists today (from reading the repo, not from memory), the work, the test that proves it, and what this machine cannot prove. The final status of every item is recorded in `docs/audit/COMPLETION_REPORT.md` when the run ends. Anything marked **LOCAL LIMIT** will be reported as *not passed* unless the stated substitute is accepted by the owner.

## What the audit found

- `docs/COMPLETION_AUDIT.md` (earlier checkpoint) lists what was never run on a real VM, DNS name or Ampere CPU. Still true.
- Signup is already closed after the first user (`FORGE_ALLOW_SIGNUP` reopens it). There is **no table-driven test** that every non-public route refuses an unauthenticated request.
- The only bundled sample is `forge://hello`. There is no static-site, API or Postgres sample.
- Fetching is HTTPS-only and rejects loopback and private addresses. Forge has **no git server of its own**: "git push" means a push to GitHub, a signed webhook to Forge, then a deploy. A real GitHub delivery needs a public URL.
- Forge cannot run a database for an application. A prebuilt image such as `postgres:16-alpine` is not a manifest field and is never pulled (`docs/ARCHITECTURE.md`, detect section).
- Limits that exist: container memory, CPU, pids, capability drop, loopback publish, workspace byte cap. Limits that were **not found**: a wall-clock limit on `docker build`, and CPU/memory limits on the build itself.
- Deployments do not record the resource limits they started with, and usage samples record only the memory cap (not CPU), so a window can mix limits.
- Backup and restore: `internal/backup/restore_drill_test.go` restores a dump into `forge_restore_drill`; `deploy/oci/backup-forge.sh` exists. Not yet run on a schedule.
- Secrets: env values and GitHub tokens are sealed with AES-256-GCM when a data key is present. A written list of outbound connections does not exist.
- `govulncheck`: 14 findings, all Go standard library, fixed only by a newer Go toolchain.
- `docs/ORACLE_DEPLOYMENT.md` and `docs/OCI_ACCEPTANCE.md` exist. `docs/DEPLOY_ORACLE.md` and a one-page first-app guide do not.

## Item map

| # | Item | Work | Test / proof | Cannot prove here |
|---|---|---|---|---|
| 1 | Three sample apps from a git push to HTTPS in under 10 min | Add bundled samples `forge://static`, `forge://api` (Node), and a Postgres sample; a first-app guide; time each deploy on the local stack | Deploy each sample on the real local stack (API, worker, Caddy, `tls internal`), record wall-clock time and the HTTPS response | **LOCAL LIMIT:** a real `git push` to GitHub and the webhook need a public URL and a GitHub account; substitute is a locally signed webhook POST. **Postgres sample:** needs a database for the app, which Forge cannot provide; see decision D1. A "fresh install on the VM" needs the VM |
| 2 | Failures explained, previous release stays live, dashboard actions work | Map the failure stages to plain-language reasons with a next step; test that a failed deploy keeps the live row; exercise rollback, restart, redeploy, logs, env through the API the dashboard calls and in the browser | Go tests for the reason mapping; real-stack run with a broken build and a crashing app; browser check of the buttons | None expected |
| 3 | Only the owner can reach anything | Table-driven test over every registered route: unauthenticated gets 401 (or is on a reviewed public list); sign-up closed test; published-ports check of Compose and `deploy/oci` | Go test over the route table; `docker port` / `docker compose config` evidence | A real VM security list (Terraform unapplied); `git push` access control is GitHub's plus the HMAC |
| 4 | Limits and a capacity statement | Add a wall-clock limit on build and cap build CPU/memory if the Docker CLI allows it; test it with a build that never ends; measure per-app cost with a load test | Go test for the timeout; a local load run of N sample apps recording memory and CPU; capacity computed from the measured cost against 2 OCPU / 12 GB | **LOCAL LIMIT:** the capacity number is measured on this x86 Windows host and converted by arithmetic. It is not measured on the Ampere VM. Disk exhaustion is tested only at the workspace cap |
| 5 | Secrets at rest, outbound list, backup + restore | Check encryption in the database by reading raw rows; write `docs/OUTBOUND.md` from the code and test that no telemetry host appears; run the restore drill and a backup-script dry run | Go test reading sealed values from Postgres; grep-based test for outbound hosts; `TestRestoreIntoSeparateDatabase` | The backup timer on a VM; off-host backup copy |
| 6 | Right-sizing, read-only | Migration to snapshot limits on each deployment and on each sample; `internal/rightsize`; `GET /applications/{id}/recommendation`; dashboard card | Table tests with seeded data: peak x 1.30, p95 x 1.50, 24 h and 2,000 samples, 20% change floor, mixed limits excluded; owner 404; API test on seeded Postgres rows | None expected. Applying a limit stays out of scope (7.19) |
| 7 | Tests, arm64, vulncheck, docs | Run everything; cross-compile and build the images for `linux/arm64`; try a newer Go toolchain for `govulncheck`; write `docs/DEPLOY_ORACLE.md` and `docs/FIRST_APP.md` | Full `go test`, web tests, `docker buildx build --platform linux/arm64`, `govulncheck` output | **LOCAL LIMIT:** building arm64 images is possible here; *running* them on arm64 needs emulation (tried) or the VM |

## Decisions I am making without waiting (recorded so they can be reversed)

- **D1: Postgres sample.** Recommended: do not build a managed database in this run. It adds a long-lived stateful container and its credentials, which is a security-sensitive feature, and the owner asked for no multi-tenant extras. The "app with Postgres" sample will connect to a Postgres the operator provides through `DATABASE_URL` (documented, tested with the Compose Postgres on the host). If the owner wants Forge to create the database per app, that is a separate increment. Item 1 will therefore be reported as **partially passed** on that sample.
- **D2: Migration approved by the goal text.** One new migration adds `memory_mb`, `cpu_millis` and `pids_limit` snapshot columns to `deployments`, and `cpu_limit_millis` to `container_usage_samples`. Old rows stay NULL ("unknown"), and recommendations ignore unknown-limit samples, never guess.
- **D3: Order of work.** 6, 3, 5, 4, 2, 1, 7 (the items that can be fully proven here first).

## Rules for this run

Test first, seen failing for the right reason. One logical change per commit, local only. Never weaken or skip a test. Heavy commands one at a time with `-p 2`. Databases: only names ending `_test`, plus `forge_restore_drill`. Stop Compose services I started. If an item needs the owner, it is written up and reported as not passed.
