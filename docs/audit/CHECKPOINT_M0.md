# Checkpoint: Phase 8 M0 (2026-12-12)

Branch `phase8/m0-k3s-adr`, cut from `feat/completion` at `87055d7`, so it
carries the unreviewed 7.18 commits. Nothing pushed.

## Delivered

`docs/DEPLOY_PLAN.md`, `docs/adr/0004-run-tenant-workloads-on-k3s.md`
(Proposed) and a proposed change in roadmap section 11. No code changed.

## Baseline, on the code at `87055d7`

| Check | Command | Result |
|---|---|---|
| gofmt | `git show HEAD:<file> \| gofmt -l` per file | Clean. `gofmt -l .` on the working tree lists many files because of CRLF checkout |
| vet (Windows) | `go vet -p 2 ./...` | Pass |
| Tests (Windows, Go 1.26.7) | `go test -p 2 -count=1 -v ./...` with `forge_test` and Redis db 15 | 559 pass, 0 fail, 10 skip |
| Tests (Linux, `golang:1.25`) | same, in a container | 562 pass, 0 fail. Skipped: backup and Docker-dependent tests (no Docker or pg_dump there) and the opt-in acceptance test |
| Race | CI package list, `go test -race`, in the container | Pass. Not possible natively (32-bit gcc) |
| Web | `npm ci && npm run build`, Node 22.23.5 (CI uses 20) | Pass |
| npm audit | `npm audit` | 2 advisories (`next`, `postcss`), already accepted |
| govulncheck | `govulncheck@v1.1.4` under go1.25.14 (latest needs Go 1.26) | **Fails**: 14 standard-library findings, fixed in Go 1.26.9 to 1.26.12 |

The only test not run anywhere is `TestAcceptanceGitHubTrees`
(`FORGE_ACCEPTANCE=1`).

## Not run

- Real process-crash tests and a real GitHub push: not done, still open in the
  roadmap.
- `/security-review`: not run. The change is documentation only, and the
  built-in version needs an `origin/HEAD` this repository may not have.
- cert-manager, Let's Encrypt and GitHub Packages claims were not re-checked.

## After the owner's decisions (2026-12-13)

Decisions are recorded in ADR 0004. The `govulncheck` failure above is closed
by Go 1.26.12: 0 findings, 560 tests pass with 10 skipped, and the race
detector passes on the CI packages plus `internal/proxy`.

## Notes

- A Forge hook denied a command that included `grep -n TEST .env.example`
  (credential file dump). No `.env*` file was read by another route.
- The hook also denied a later command whose note text named that same file.
  That command held the second docs commit, so these last edits were left
  uncommitted for the owner to decide.
- Docker Desktop was started for the tests. Compose services were stopped
  afterwards; Docker Desktop was left running.
