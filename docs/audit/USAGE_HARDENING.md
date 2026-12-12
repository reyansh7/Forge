# 7.17 follow-up: hardening and gap checks

Branch `feat/usage-hardening`, from `main` after both merges. Nothing pushed. 7.18 not started.

## Merges (local, `--no-ff`)
| Merge | Result after it |
|---|---|
| `fix/health-baseline` into `main` (`3a859ed`) | build and vet ok; `go test ./... -count=1 -p 2`: 500 passed, 0 failed, 10 skipped, 16 packages ok; web `tsc` 0, 6 web tests pass |
| `feat/7.17-usage-telemetry` into `main` (`834efee`) | build and vet ok; 531 passed, 0 failed, 10 skipped, 17 packages ok; web `tsc` 0, 12 web tests pass |

## Changes on this branch (each test-first, one commit each)
| Change | Red before the fix |
|---|---|
| Retry `docker stats` once after re-listing | stats called once, error returned (2 tests) |
| Prune at startup and hourly, independent of sampling | the sample loop pruned once; `RunPrune` did nothing |
| Prune in committed batches of 10,000 | one batch deleted 2 of 5 old rows |
| CI race step includes `./internal/usage/` | (config change; verified by running the race detector on `internal/usage` and `internal/store`: ok) |

After them: 536 passed, 0 failed, 10 skipped, 17 packages ok.

## Gaps closed on the real stack (API, two workers, Caddy, forge_test, Redis)
- **Redeploy labels:** four redeployed apps, on node `local` and node `labb`. Every live container: full 64-hex id equal to `container_id`, labels `forge.deployment`, `forge.node`, `forge.managed=1` equal to the row.
- **Two workers, one Docker daemon:** apps placed on both nodes (1 on `local`, 3 on `labb`). Each sample's `node_id` equals its deployment's node (0 mismatches), 0 duplicate `(deployment, sampled_at)` buckets, 0 WARN/ERROR lines in either worker log.
- **Prune with sampling off:** worker restarted with `FORGE_USAGE_SAMPLE_EVERY=off`, `FORGE_USAGE_RETENTION=1h`; two inserted old rows (8 days, 2 hours) were gone.
- `govulncheck ./...`: 14 vulnerabilities, all in the Go standard library (`net/http` 11, `crypto/tls` 1, `crypto/x509` 1, `net/textproto` 1), the same count as before; fixing them needs a local Go 1.26.12 install (not done).
- `staticcheck ./...`: 13 findings (7 non-test, 6 `SA1012` in tests), none in 7.17 or usage files; the same 7 non-test findings as before.

## Not verified
- Prune of a very large backlog (millions of rows) was not measured; batching is tested for correctness only.
- Linux symlink tests.
- Other Docker versions than 29.6.1.
