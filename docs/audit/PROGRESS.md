# Progress (resume here)

Updated: 2026-12-12. Branch `fix/health-baseline` (from `main` at `fdde528`), head `56b09ab`. Nothing pushed.

## Done
- Setup: `.claude/` (agents, commands, skills, hooks, settings). Untracked.
- Stage A: `docs/audit/ANALYSIS.md` (with a Stage B update section at the end).
- Stage B: `docs/audit/HEALTH_REPORT.md` has every result. Ten fix commits on the branch, each with a regression test
  seen failing first: test guard, GitHub token host, symlink escape, session cookie to apps, cross-origin writes,
  Docker inspect error, dependency-failure lease, rollback port, env value length, never-heartbeated node.
  Plus a docs commit ticking the integration-test roadmap item.
- Test run on the head: 500 passed, 0 failed, 10 skipped (9 Windows symlink, 1 opt-in acceptance).

## Decisions taken (2026-12-12)
1. Env value limit stays 3038 bytes, no migration. Error text and `docs/ARCHITECTURE.md` state it (commit d3a7c47).
2. `npm audit fix` run in `web/` only: `package-lock.json` changed, `package.json` did not. 2 advisories remain
   (`next`'s bundled `postcss`; needs `--force`). Lockfile diff NOT committed: owner reviews first.
3. Go toolchain: not upgraded. Write-up is the last section of `HEALTH_REPORT.md`. Waiting for go-ahead.
4. Race, `golang:1.22` container, `-p 2`, five groups: all pass. Nothing to fix.
5. `web/tsconfig.tsbuildinfo` restored. Audit and ADR docs committed separately. `CLAUDE.md`, `.claude/` untracked.

## Waiting on the owner
1. Review `git diff web/package-lock.json`, then say commit or not.
2. Go 1.25 go-ahead (write-up in the health report).
3. Approve the increment 7.17 plan (`docs/audit/PLAN_7.17.md`). No increment started.
4. Docker Desktop, Compose postgres and redis were started by me this session and are still running.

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
