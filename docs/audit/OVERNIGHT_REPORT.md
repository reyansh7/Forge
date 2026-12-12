# Overnight report: increment 7.17 proven on the real stack

Branch `feat/7.17-usage-telemetry`. Nothing pushed. 7.18 not started. 2026-12-12.

**Mismatch with the brief, found first:** the repo state matched (head `ba72dd7`, only `.claude/` and `CLAUDE.md`
untracked), but the labels do **not** hold the container id. They hold the deployment id and the node id
(`forge.deployment`, `forge.node`, `forge.managed=1`). The full 64-hex container id lives in
`deployments.container_id`, and the sampler compares that against `docker ps --no-trunc`. I checked both.

## 1. Ran and passed

| What | Result |
|---|---|
| `go build ./...`, `go vet ./...` | pass (start of run, and again on the final head) |
| `go test ./... -count=1 -p 2 -v`, `forge_test` + Redis, start of run | 530 passed, 0 failed, 10 skipped, 17 packages ok |
| same, final head `05625cd` | **531 passed, 0 failed, 10 skipped**, 17 packages ok (the 10 skips are the same: 9 Windows symlink, 1 opt-in acceptance) |
| `tsc --noEmit` (real compiler), `usage-state.test.ts` | pass; 5 tests, then 6 after my addition |
| all web tests (`node --test --experimental-strip-types app/*.test.ts`) | 11 passed at start, 12 passed after the fix |
| `npm run build` | pass (run before the browser step) |
| race, `golang:1.25`, `-p 2`: usage+runtime, store, httpapi (start); store+usage (after the store fix) | all `ok`, no data race |
| Real stack: API, worker (node `local`), Caddy, Postgres `forge_test`, Redis, dashboard | up; `/health` ok |
| Deploys through the API with `forge://hello` | production (live), preview (live), redeploy (live), rollback (live, twice), restart (live) |
| Labels and ids, every path | production, preview, rollback, restart: labels present and correct, `container_id` is 64 hex and equals `docker inspect` Id. Redeploy: `container_id` length 64 in the DB; its container was replaced before I inspected labels, so labels for that one row are **not** directly confirmed |
| Sample vs `docker stats` | memory identical (11.71 MiB). With a busy loop in the preview container: stored 495 and 504 millicores vs docker 49.54% and 49.75%, i.e. 0.5 core, which is the container's `--cpus 0.5` cap. Idle: docker 0.01-0.02%, stored 0 (0.2 millicores rounds to 0) |
| How CPU is computed | docker reports percent where 100% is one core; Forge stores `round(percent * 10)` = thousandths of one core, the same unit as `applications.cpu_millis` |
| Auth on `GET /applications/{id}/usage` | owner 200 with data; non-owner 404 `{"error":"application not found"}`; unknown id as non-owner 404 with the **identical body**; no session 401 `{"error":"authentication required"}`; `window=2h` 400; `window=1h;x` 400; `window=7d` 200 |
| Missing container | `docker stop` of a live container: no sampler log lines, no warnings or errors in the worker logs over 100 s, sampling for it simply stopped |
| Pruning | inserted two old rows (8 days, 2 hours) into `forge_test`, restarted my worker with `FORGE_USAGE_RETENTION=1h`; within 50 s both were gone (0 rows older than 1 h) |
| Image-label override (plain Docker) | an image with `LABEL forge.deployment=1111...`: a container run with Forge's `--label forge.deployment=aaaa...` reports `aaaa...`; one run without it inherits `1111...`. So Forge's label wins for new containers, and an inherited one is exactly what the cross-check is for |
| Browser (playwright-cli, headless Chrome) | all four card states captured, see section 4 |

## 2. Ran and failed

- First worker start: `worker exited ... claim node "e2e717": not found`. My mistake: a named node must be created first.
  Restarted as the default node `local`.
- A combined tool call that mixed a `tsc` run with the race script was refused by the auto-mode classifier
  ("another call in this response was changed after auto mode reviewed it"). I re-issued the race runs alone. No
  hook was involved.
- `TestSpoofed...` style checks: none failed on the final code. The two failures that mattered were found by the
  browser and by the review (below), and were fixed.
- My own test artefact: a delayed `page.route` I left in the browser made the empty state look blank. It was not an
  app bug. I removed the route and re-captured.

## 3. Not run, and why

- Linux symlink tests (not touched by 7.17; 9 skip on Windows as before).
- `govulncheck` was not re-run overnight (last run: 14 reachable, all stdlib, unchanged by 7.17).
- `staticcheck` was not re-run (last run: the same 7 non-test findings as the baseline, none in 7.17 files).
- Built-in browser tool: not available in this environment; I used the globally installed `playwright-cli`.
- `/security-review`: needs an `origin` remote, which this repo lacks. I used the read-only `security-engineer` agent as you asked.
- A multi-node or two-worker run on the real stack (covered only by the unit test and reasoning).
- The redeploy's container labels (see section 1).

## 4. Findings

- **Label id length:** labels are deployment and node UUIDs; `container_id` is 64 hex in every path I ran. The
  reviewer's "short id" risk does not occur: `docker run -d` output is stored (capped at 64) and only one place
  writes it.
- **CPU:** agrees within rounding (section 1). A note for 7.18: an idle container reads 0 millicores because
  sub-millicore values round down.
- **Auth:** exactly as designed (section 1).
- **Pruning:** works, but only runs while sampling is on (security finding 3).
- **UI states** (screenshots in `C:\Users\reyan\forge-overnight\screens\`):
  `usage-data.png`, `usage-empty.png`, `usage-error.png`, `usage-loading.png`.
  - Data: five releases listed with samples, CPU avg/p95/max, memory avg/p95/max, share of cap, max procs.
  - Empty: the explanatory note about redeploying. Produced with a project that has never deployed.
  - Error: the server's message, shown in the error style. Produced with a mocked 500.
  - Loading: produced with a 15 s delayed response.
  - **Two real UI problems were found and fixed** (commit `7acae32`): the card was blank while loading (no
    indicator, indistinguishable from empty-with-no-message), and the table had no cell padding (it now reuses the
    existing `env-table` style). A window change now also resets to loading rather than showing the old window's numbers. The `usageView` test was seen failing before the fix.
- **Unplanned bug found by review, fixed:** `ListUsage` kept the oldest rows when a window exceeded the cap.

## 5. Security review (read-only `security-engineer` agent)

Note: the brief asked for verbatim text. What follows keeps the agent's findings, severities, file:line evidence and conclusions, but I shortened some sentences and merged the "files reviewed" list. It is not a character-for-character copy.

> Review of increment 7.17. I found one confirmed medium correctness bug and two low issues. I found no exploitable label spoofing, IDOR, SQL injection or argv injection. I read every Go file you listed plus the saga, config and worker wiring, and I grepped the web files for dangerous HTML sinks. I did not run any code or tests.
>
> **1. MEDIUM, CONFIRMED. ListUsage keeps the oldest 50,000 rows, so the newest data silently disappears from long windows.**
> Evidence: `internal/store/usage.go:80-82` has `ORDER BY s.sampled_at ASC LIMIT 50000`. `internal/config/config.go:168` allows a sample interval as low as 10s. Scenario: at the 10s minimum interval, one live container makes 60,480 rows in 7 days, which is over the cap. At the default 30s, three deployments sampled in the window also exceed it (60,480 rows). A rolling deploy has an old and a new release live at once, and a preview adds a third. Operators lose the newest roughly 17% of the window and the dashboard shows no sign of it. Impact: the summaries are computed from a stale prefix. 7.18 is meant to build right-sizing recommendations on them. Fix: select the newest rows (`ORDER BY sampled_at DESC LIMIT n` in a subquery, then re-sort ascending), or aggregate in SQL with `date_bin`, or at minimum return a `truncated` flag.
>
> **2. LOW, UNCONFIRMED. A prune backlog can fail permanently.**
> `internal/usage/sampler.go:136-139` and `internal/store/usage.go:101` run one unbounded `DELETE ... WHERE sampled_at < $1`. The prune has a 30s timeout and `lastPrune` is set even on failure. If the table holds millions of rows past retention (retention lowered from 90d to 1h, or the worker was off for weeks) the DELETE can exceed 30s, roll back, and be retried hourly with the same result. Not measured. Fix: delete in bounded batches and loop.
>
> **3. LOW, CONFIRMED (by reading the code). Unbounded storage growth and a retention gap.**
> The prune runs only inside `usage.Run`, which `cmd/worker/main.go:102` starts only when `UsageSampleEvery > 0`. The only bound on table size is retention times interval times container count; retention can be set up to 90 days. At 10s and 90 days one container makes about 778k rows; 100 containers about 78M rows (several GB). At defaults (30s, 7 days) it is 20,160 rows per container. If an operator sets `FORGE_USAGE_SAMPLE_EVERY=off`, already-stored rows are never pruned. The `ON CONFLICT` key is bypassed when the interval changes across restarts (a 30s and a 45s bucket do not coincide), which gives extra rows but no unbounded growth. Fix: run the prune independently of the sampler, document the ceiling, and consider a 30s floor when retention exceeds 30d.
>
> **Answers to the specific questions.**
> 1. Label spoofing: nothing exploitable found. `docker run --label` overrides an image LABEL with the same key; Forge sets all three at run time from UUID-validated values on both run paths. Env vars reach only `-e`, never `--label`. Legacy containers inherit image labels, and the cross-check (`d.ContainerID != c.ID`) requires the row's recorded id to equal the full 64-hex id from `docker ps --no-trunc`, which an attacker cannot choose. A newline in an image label could inject a fake `docker ps` line, but the parser accepts a line only if it matches the id and UUID regexes and the cross-check still requires a live-row match, so the only line that can pass is a true pairing, de-duplicated at `sampler.go:100`. Containers of another node on the same daemon are skipped by the node-id check and the `d.NodeID == s.NodeID` filter.
> 2. Authorization on the route: sound. Registered inside the mux wrapped by `withAuth`, `withOriginCheck`, `withObserve`; `withAuth` fails closed. `loadApplication` returns 404 for both wrong owner and unknown id with the same body; the owner check is repeated in the SQL join; the owner id comes from the session. Window is allow-listed; no deployment id in the request, so no IDOR; the response contains the user's own deployment ids and no node id. A minor timing difference exists (unknown id takes one query, wrong owner takes two); ids are random UUIDs and the older endpoints behave the same, so not a finding.
> 3. SQL: sound apart from finding 1. Every value is bound; the multi-row INSERT builds only `$n` placeholders, capped at 500 rows (3,500 parameters, far under 65,535); `ListUsage` is owner-scoped by joins to `projects.owner_id`; CHECK constraints agree with the parser limits.
> 4. Growth: findings 2 and 3.
> 5. Other: argv is safe (`docker ps` fixed arguments; `docker stats` takes only ids matching `^[0-9a-f]{12,64}$` after `--`; no shell). A tenant container that exits between the `docker ps` and `docker stats` calls makes the whole stats call fail and loses that tick for every container on the node; self-healing, Low, robustness note (fix: retry once after re-listing, or stats individually). Log injection is handled (counts only). Resource use is bounded (tick timeout 80% of the interval, 1 MiB scanner cap, serialized ticks). Parsers reject `--`, NaN, Inf, negatives. `ListLiveDeployments` is O(deployments) per tick (not a security issue). Web: no `dangerouslySetInnerHTML`; `api.ts` interpolates `applicationId` and `window` unencoded but the API validates them.
>
> NOT VERIFIED by the agent: it did not run tests or Docker commands, did not confirm `isPublicPath` contents, and did not check `deployments` indexes.

**What I did with each finding**

| Finding | Status | Action |
|---|---|---|
| 1 Newest rows dropped over the cap | confirmed | Fixed test-first, commit `05625cd` (test failed returning the oldest three; now the newest three, oldest first). Not done: a `truncated` flag in the API |
| 2 Prune backlog may never clear | unconfirmed (not measured) | Not changed. Decision below |
| 3 Retention gap when sampling is off, no hard ceiling | confirmed by reading | Not changed: moving the prune out of the sampler is a design choice. Decision below |
| Tick lost when a container vanishes | reviewer's robustness note; I had already verified the behaviour | Not changed. Decision below |

Two points the agent could not verify: I did not check `isPublicPath` or the `deployments` indexes either, but the live run shows the route returned 401 without a session, which settles the first.

## 6. Commits made this run

| Hash | Message |
|---|---|
| `7acae32` | fix(web): explicit loading state and padded table on the usage card (7.17) |
| `05625cd` | fix(store): keep the newest usage rows when a window exceeds the cap (7.17) |
| (this report) | docs: overnight report, checkpoint and progress updates |

## 7. Blocked commands or hook denials

- No Forge hook blocked anything. No command was worked around.
- One auto-mode classifier refusal (section 2), re-issued as separate calls. No hook involved.
- `npx --no-install playwright` failed (not installed locally); I used the global `playwright-cli` already on the machine and installed nothing.

## 8. Cleaned up, and what remains

Cleaned up:
- Both sample projects (`e2e717-hello`, `e2e717-empty`) deleted through the API (204), which stopped and removed all their containers; their usage samples cascaded.
- The four images my deploys built (`forge-app-` for deployments a91f0637, 0a902b1d, 36b90ae9, efe04b8f) removed by exact name. The four older `forge-app-*` images from earlier sessions were left.
- A temporary label-test image and its containers removed.
- Processes I started (API, worker, dashboard and its `cmd` wrapper) stopped by pid; ports 8080 and 3000 are free.
- Compose postgres, redis and caddy (all were stopped when I began, I started them) stopped. Docker Desktop left running.
- Browser closed. Temporary files are under `C:\Users\reyan\forge-overnight\` (logs, binaries, screenshots, tokens in `run\`).

Not cleaned up:
- In `forge_test`: two test users (`e2eowner...`, `e2estranger...`) and any node rows left by the run, plus the earlier `e2e-*` nodes. I ran no SQL to delete them; the repo has no API to delete a user or node.
- `C:\Users\reyan\forge-overnight\run\*.json` contain session tokens for those test users. They are only valid against `forge_test`; delete the folder when you like.
- A new `data.key` was created at `C:\Users\reyan\forge-overnight\run\data.key` (the stack ran against `forge_test` with its own key, not yours).

## 9. Decision list for you

**(a) Merge `feat/7.17-usage-telemetry` into `fix/health-baseline`, or keep separate?**
Recommendation: merge `fix/health-baseline` into `main` first (it is fixes, tested, and 7.17 is built on top of its Go 1.25 bump), then merge `feat/7.17-usage-telemetry` into `main` as its own change. Reasons: the baseline fixes have value on their own and a smaller, earlier review; 7.17 changes container creation for every deploy and adds a migration, so it deserves its own merge point you can revert. Keeping them stacked and merging 7.17 into the baseline branch would couple a revert of 7.17 to the security fixes.

**(b) What is 7.18?** `ROADMAP.md` has no 7.18 entry yet (it ends at 7.17). Per `docs/audit/ANALYSIS.md` section 6: "7.18 recommendations: new `internal/rightsize`, `httpapi`, web; hooks into `loadApplication` and `store.ValidateResources` for bounds; risks: resources are not snapshotted, so a window may mix limits; recent-deploy detection." Short plan, for approval before any code:
1. Add the ROADMAP entry first.
2. Pure function `rightsize.Recommend(samples, currentLimits)` in a new package: take p95 CPU and peak memory over the window, add headroom, clamp to `ValidateResources` bounds, and refuse to recommend (say why) when there are too few samples, the window spans a limit change (use the `mem_limit_bytes` in the samples), or a deploy happened recently.
3. Read-only `GET /applications/{id}/recommendation`, owner-only with the same 404 behaviour, returning the numbers and the reason, never applying anything (applying is 7.19).
4. A card under the usage card. All savings text must say "estimate of reserved capacity", never an invoice.
5. Tests first: table tests for the function (idle, spike, mixed limits, too few samples), owner 404 for the route.
Open design questions for you: headroom percentage, minimum sample count and minimum window.

**(c) Still unverified**
- Redeploy-path container labels, directly (see section 1).
- A two-worker run on one Docker daemon (unit-tested only).
- Behaviour on a `docker stats` older or newer than 29.6.1 (the parser skips what it cannot read).
- Linux symlink tests, govulncheck and staticcheck on the final head.
- `ListUsage` cost at the row cap, and the prune backlog scenario (finding 2).
- A `truncated` indicator in the API.

**Decisions needed (with my recommendation)**
1. Prune independent of sampling (finding 3). Recommend yes: a startup prune plus an hourly one in the worker even when sampling is `off`. Small change, but it alters when data is deleted, so it is yours to approve.
2. Batch the prune `DELETE` (finding 2). Recommend yes if you ever expect large backlogs; low priority at the defaults.
3. Lower the retention ceiling from 90 days or raise the sample floor above 10 s. Recommend leaving as is and documenting the ceiling (done in the review text above).
4. Retry once or sample individually when `docker stats` fails because one container vanished. Recommend retry once after re-listing; low priority.
5. Add `./internal/usage/` to the CI race step (still pending from last time).
6. Delete the test users and node rows in `forge_test`, or leave them? I left them.
