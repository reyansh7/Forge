# Progress (resume here)

Updated: 2026-12-12. Branches `fix/health-baseline` (from `main` at `fdde528`) and `feat/7.17-usage-telemetry`. Nothing pushed.

## Done
- Setup: `.claude/` (agents, commands, skills, hooks, settings). Untracked.
- Stage A: `docs/audit/ANALYSIS.md` (with a Stage B update section at the end).
- Stage B: `docs/audit/HEALTH_REPORT.md` has every result. Ten fix commits on the branch, each with a regression test
  seen failing first: test guard, GitHub token host, symlink escape, session cookie to apps, cross-origin writes,
  Docker inspect error, dependency-failure lease, rollback port, env value length, never-heartbeated node.
  Plus a docs commit ticking the integration-test roadmap item.
- Test run on the head: 500 passed, 0 failed, 10 skipped (9 Windows symlink, 1 opt-in acceptance).

## State (2026-12-12, end of session)
- `fix/health-baseline`: lockfile fix, Go 1.25 bump (`fb69502`), docs. Nothing pushed.
- `feat/7.17-usage-telemetry` (from that head): increment 7.17 built and verified. Report:
  `docs/audit/CHECKPOINT_7.17.md`. 7.18 NOT started.
- Go 1.25 applied; `govulncheck` 17 to 14 (all stdlib, need a local Go 1.26.12 install, not done).
- `next`/`postcss` 2 advisories accepted pending upstream.
- `deploy/oci/install-forge.sh` not edited: apt `golang-go` is likely too old, and the script builds for
  linux/arm64. Needs a pinned go.dev tarball with checksum, or a deliberate `GOTOOLCHAIN`. Owner decides when.

## Waiting on the owner
1. Accept or change ADR 0003 and the 7.17 checkpoint.
2. Merge order for the two branches.
3. Authorize 7.18.
4. Install Go 1.26.12 locally (or say so) to clear the last 14 govulncheck findings.
5. Oracle installer review when you choose.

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
