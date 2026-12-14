# Progress (resume here)

Updated: 2026-12-13. Branches `fix/health-baseline` (from `main` at `fdde528`) and `feat/7.17-usage-telemetry`. Nothing pushed.

## Phase 8 M0 (2026-12-12, newest)
- Branch `phase8/m0-k3s-adr` from `feat/completion` (`87055d7`); plan and ADR commit `e22b0a3`. Nothing pushed.
- Report: `docs/audit/CHECKPOINT_M0.md`. ADR 0004 is **Proposed**.
- Owner decided (2026-12-13): `deploy/oci/` first, k3s after; M1 branches from `main` after 7.18 is merged;
  table, PID ceiling and `client-go` accepted; try a per-pod AppArmor profile for BuildKit. No `START M1` yet.
- Same day on this branch: Go 1.26.12 (`govulncheck` 0 findings), Caddy certificate fix, Oracle installer
  fixes and memory budget. Nothing applied to any tenancy.
- Apply steps are in `docs/ORACLE_DEPLOYMENT.md` (owner approved after a Forge hook denied the first attempt).
- Waiting on the owner: review and merge; domain and Oracle account.
- Open: `http://console.<zone>` serves the dashboard without redirecting to HTTPS; shown app URLs ignore the
  apps zone; installer installs Ubuntu's Node 18.

## Oracle readiness (2026-12-14, branch `release/oracle`)
- Single-VM limits, recovery and Node 24: see `docs/ORACLE_DEPLOYMENT.md`, ADR 0005.
- Tested on Windows, Linux with `-race`, and in an x86 Ubuntu 24.04 systemd container. Nothing ran on an ARM VM.
- `terraform apply` needs the owner's approval of a fresh plan.
- The sections below describe the earlier 7.17 work and are older.

## Done
- Setup: `.claude/` (agents, commands, skills, hooks, settings). Untracked.
- Stage A: `docs/audit/ANALYSIS.md` (with a Stage B update section at the end).
- Stage B: `docs/audit/HEALTH_REPORT.md` has every result. Ten fix commits on the branch, each with a regression test
  seen failing first: test guard, GitHub token host, symlink escape, session cookie to apps, cross-origin writes,
  Docker inspect error, dependency-failure lease, rollback port, env value length, never-heartbeated node.
  Plus a docs commit ticking the integration-test roadmap item.
- Test run on the head: 500 passed, 0 failed, 10 skipped (9 Windows symlink, 1 opt-in acceptance).

## State (2026-12-12, after the overnight run)
- `fix/health-baseline`: lockfile fix, Go 1.25 bump (`fb69502`), docs. Nothing pushed.
- `feat/7.17-usage-telemetry`: increment 7.17 built, verified on the real stack, two follow-up fixes
  (`7acae32`, `05625cd`). Reports: `docs/audit/CHECKPOINT_7.17.md`, `docs/audit/OVERNIGHT_REPORT.md`. 7.18 NOT started.
- Go 1.25 applied; `govulncheck` 14 reachable, all stdlib, need a local Go 1.26.12 install (not done).
- `next`/`postcss` 2 advisories accepted pending upstream.
- `deploy/oci/install-forge.sh` not edited (apt `golang-go` likely too old; builds for linux/arm64).
- Compose postgres, redis and caddy are stopped. Docker Desktop is running.

## Waiting on the owner
1. Decisions in `OVERNIGHT_REPORT.md` section 9 (merge order, prune design, 7.18 go-ahead).
2. Accept or change ADR 0003.
3. Go 1.26.12 local install; Oracle installer review, when you choose.

## Owner rules
- Phase 7 increments 7.17 to 7.24, one at a time, checkpoint after each.
- Do not edit `CLAUDE.md`. Do not weaken the hooks; report blocked commands.
- No `npm test` script or new dependency without asking.
- Databases: tests only on a name ending `_test`. `forge_restore_drill` is the only database I may create and drop.
  No other destructive SQL. Dev backups go outside the repo.
- Final Oracle step is "review and complete what exists in `deploy/oci/`", not "create", and only when the owner says so.
- Before 7.22 (RBAC): add wrong-owner 404 tests (3 of 66 routes have one).

## Hazards
- `go test -race` cannot run natively (32-bit gcc). A `golang:1.25` container works (the 1.22 image refuses a `go 1.25.0` module); WSL has no Go.
- Symlink tests skip on Windows; run them in Linux (command in the health report).
- Windows host memory is tight (about 1 GB free during compiles): a full `go test ./...` once died with
  `cannot allocate memory`. Re-run, or use `-p 2`.
- `rtk tsc` is not the project's TypeScript; use `npx tsc --noEmit`.
- Next dev leaves a child process listening on :3000 when killed by pid; stop it by the port's owner.

## Blocked commands so far
- Forge hook denied a hook-test command containing a literal `cat .env` (accepted false positive).
- Forge hook denied a command that read `.env` to print the database host and name (correct; reported, not worked around).
- Built-in `/security-review` could not run: the repo has no `origin` remote, which the skill needs. Used the read-only
  `security-engineer` agent on the branch files instead.
- Auto mode refused calls the user-level `rtk` hook rewrites after review. That is `rtk`, not a Forge hook.
