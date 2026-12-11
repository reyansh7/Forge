# Forge analysis (Stage A)

Date: 2026-12-11. Commit: `fdde528` on `main`. Read-only: no tracked file was changed.

## How to read the evidence tags

| Tag | Meaning |
|---|---|
| **C** | Confirmed: the lead agent read the file and lines. |
| **R** | Reported by a read-only explorer; not re-read by the lead. |
| **I** | Inferred from code plus assumed external behaviour (Docker, Caddy, browser). |

**Nothing here has been reproduced at runtime.** Postgres, Redis and Docker were not running.

---

## 1. Architecture as the code has it

### Processes and request path

- `cmd/api` serves 66 routes (`internal/httpapi/health.go`). Chain: `stripDashboardPrefix` → `withObserve` → `withAuth` → `ServeMux`.
- The browser calls `/forge-api/*`; Next.js rewrites it to `127.0.0.1:8080`.
- `cmd/worker` connects **directly** to Postgres and Redis, runs migrations and loads the data key. It does not go through the API, so a node join token is not a security boundary. **R**
- The API also runs Docker commands (inspect, logs, stop, volume removal), always against its **local** daemon.

Manual deploy: `applications.go` → `createQueuedDeployment` → `CreateDeploymentIn` → `enqueueDeploymentJob` → `ClaimQueuedJob` (stamps `active_job_id`) → placement → `RPUSH forge:jobs:{node_id}` → worker `BLPOP` → `deploy.Handler.Handle`. **R**

### Deploy state machine

`queued → detecting → building → provisioning → deploying → health_check → live`, plus `failed` and `stopped` (`internal/store/deployment.go:19-27`).

| Step | Actor | Failure behaviour |
|---|---|---|
| detecting, building | worker (`runBuild`) | `failed` with `failed_stage` |
| provisioning, deploying | worker | new container stopped; old LIVE row untouched |
| health_check | worker, HTTP probe on loopback | same |
| route then `CutoverLive` | worker; one transaction stops the old row and sets the new one live | new container stopped, routes restored |
| old container stop | `finishSaga`, after cutover | errors only logged |

- Rollback reuses `deployments.image_name` and skips fetch and build. **C**
- Env, limits, volumes and health settings are read at run time. **None is snapshotted on the deployment row.** **R**

### Queue, lease, recovery

- Redis lists only: no ack, no processing list. A popped job survives only through the Postgres sweeper. **R**
- Lease is columns on `deployments`: TTL 90 s, renew 30 s, grace 45 s, 2 recoveries. Sweep every 20 s in the API **and** each worker. **R**
- Expired `detecting`/`building` rows are re-queued; `provisioning` and later are failed. **R**
- Fencing covers status writes and cutover only. `docker run`, Caddy updates and saga writes are not fenced. **R**

### Nodes and scheduling

- Identity: `FORGE_NODE_NAME` (default `local`, no token) plus `FORGE_NODE_TOKEN`. Heartbeat 15 s, stale 45 s. **R**
- Placement: least-loaded ready node under the inflight cap (default 4). Counts deployments, not CPU or memory. **R**

### Containers, resources, proxy, audit

| Object | Name |
|---|---|
| Container | `<app-slug>-<4 hex of deployment id>`; legacy `forge-run-<32 hex>` |
| Image | `forge-app-<32 hex>` |
| Volume | `forgevol_<app 32 hex>_[preview_]<label>` |
| Network (project sagas) | `forgep-<12 hex>` |

- **No Docker labels anywhere.** Workload containers are identifiable only through `deployments.container_name`. **R**
- Resources are applied by `resourceFlags` (`internal/runtime/limits.go`): defaults 256 MiB / 500 mCPU / 256 PIDs; ceilings 2048 / 2000 / 1024. **R**
- Run flags: `no-new-privileges`, `--cap-drop ALL`, tmpfs `/tmp`, `--pull never`, loopback publish. Absent: `--user`, `--read-only`, `--restart`, `--log-opt`, `--label`, disk limits. **R**
- Caddy: the whole config is generated and POSTed to `/load` (`internal/proxy/caddy.go`). **R**
- Audit: one writer, `RecordAudit` (`internal/store/identity.go:378`), called through `Server.audit`: detached 2 s context, failures logged and dropped, outside the mutation's transaction. Worker, sweeper and saga outcomes are never audited. **R**

---

## 2. Doc-versus-code drift

| # | Doc says | Reality | Tag |
|---|---|---|---|
| D1 | `COMPLETION_AUDIT.md`: Postgres, Redis and Docker ran, service tests did not skip, a restore drill into `forge_restore_drill` was done | `ROADMAP.md` and `DEPLOYMENT_RECOVERY.md` say these never ran. **The docs contradict each other**; Stage B must settle it | C |
| D2 | Race detector never run | CI runs `go test -race` on seven packages and passed on `c03e899`. No CI run found for `fdde528`. Still cannot run on this Windows host | C |
| D3 | CI covers tests | CI has no Postgres or Redis, so those integration tests skip there; no web tests, no type check beyond `next build`, no govulncheck | C (workflow read) |
| D4 | README: "7.1–7.7" | Roadmap says 7.1–7.16 | C |
| D5 | `ROADMAP.md` §15: a third discovery level is not walked | 7.15 walks eight segments | C |
| D6 | Final step: "create `deploy/oci/`" | It already exists (unapplied); roadmap marks Phase 8 in progress | C |
| D7 | `UPGRADES.md` documents migrations | No notes for 0018–0023; 0017 breaks the idempotency rule; the migrator takes no lock | R |
| D8 | Custom domains get ACME certificates | Generated Caddyfile has global `auto_https off` with per-site `issuer acme`. This may disable issuance. **Unverified either way**; check with `caddy adapt` | C (config) / I (effect) |
| D9 | `COMPLETION_AUDIT.md`: the webhook route does not reveal which ids exist | Unknown id returns 200, a known id with a bad signature returns 401 | R |
| D10 | `COMPLETION_AUDIT.md`: fan-out can still return 202 on partial enqueue | Migration 0025 changed this | C (docs) |
| D11 | `docker.go` comment: workloads cannot reach control-plane services | On Docker Desktop, `host.docker.internal` likely reaches loopback Postgres, Redis and Caddy admin | I |
| D12 | `DISASTER_RECOVERY.md`: ACME waits for Phase 7 | Shipped in 7.6 | C |

---

## 3. Risk register

### High

| ID | Finding | Where | Tag |
|---|---|---|---|
| H1 | **Repository symlinks escape the workspace, on the host, before isolation.** `ConfineRoot` checks the path as text, then `os.Stat` follows links, so a symlinked `root_directory` can leave the clone. `writeIfAbsent`, `writeExtraFiles`, `.dockerignore` and `.forge-build-package` writes follow links, including a dangling `Dockerfile` link. Preflight reads are uncapped (`Dockerfile -> /dev/zero`) | `runtime/root.go:38-56`, `runtime/docker.go:611-630`, `runtime/context.go`, `deploy/deploy.go:474-483`, `detect/preflight.go`, `detect/arch.go` | C (confine, writes) / R (rest) |
| H2 | **Deployed apps likely receive the operator's session cookie.** Apps at `127.0.0.1:9080/d/{id}/` share host `127.0.0.1` with the dashboard; cookies ignore ports; Caddy does not strip `Cookie`. `{slug}.localhost` and public domains do not get it | `httpapi/auth.go:522-530`, `proxy/caddy.go` | C (no stripping) / I (browser) |
| H3 | **CSRF from tenant apps.** No CSRF token or Origin check, and `decodeJSON` ignores `Content-Type`. `SameSite=Lax` does not separate sibling subdomains such as `console.<zone>` and `app.<zone>` | `httpapi/json.go:36-44` | C (code) / I (browser) |
| H4 | **GitHub token can be sent to any host.** With a repo binding, the token is returned whatever `repository_url` is, and `http.extraHeader` is not limited to a host. Needs an authenticated PATCH of the URL (a stolen session, H2/H3 plus an application id, or a future RBAC member). Token scope includes `repo` | `store/github.go:646-675`, `runtime/github_fetch.go:127-145` | C |
| H5 | **Dependency failure never marks the dependent row failed.** `fail` runs before the lease, the owned write returns lease-lost, and the sweeper later reports "queue delivery failed" | `deploy/deploy.go:144-154,1150-1175`, `store/deployment.go:457` | C |
| H6 | **Waiting on a dependency spends the recovery budget.** `ErrDefer` writes nothing, so after 45 s the queued row looks lost; after 2 re-queues it fails. By the timings, a build over about 2–3.5 minutes fails the frontend | `deploy/deploy.go:152-154`, `store/deployment.go:712-728` | C (mechanism) / I (timing) |
| H7 | **Concurrent route updates can drop a live app.** Each update renders from a database snapshot and replaces the whole config, with no lock | `deploy/deploy.go:614-639`, `proxy/caddy.go` | C |
| H8 | **Any inspect error stops a healthy release.** `Running` returns `false, nil` on every error; deploy and rollback then call `haltLive`. A Docker outage or a container on another node triggers it | `runtime/docker.go:69-79`, `httpapi/deployments.go:211-218` | C |

### Medium

| ID | Finding | Tag |
|---|---|---|
| M1 | A node that never heartbeats stays `ready` and the scheduler can place jobs on it. Any signed-in user can create one (`store/node.go:243-297`) | C |
| M2 | Deploy All enqueues each service before recording saga membership, so a fast worker can skip ordering and the project network (`orchestrate.go:249-271`) | C |
| M3 | Redeploying or rolling back one service of a project drops its private network and can publish a `private` service | R |
| M4 | Preview and production share a bridge alias on one project network | R |
| M5 | Rollback does not copy `listen_port`, `port_source`, `runtime_type`, so it falls back to 8080 (`store/deployment.go:216-222`, `deploy.go:222-246`) | C |
| M6 | Env values are limited to 4096 in the database, but the stored value is ciphertext; values above about 3 KB fail to save (`0003_applications.sql:38`, `store/env.go:27`) | C (constraint) / I (size) |
| M7 | No deadline on fetch or build; the lease renews forever | R |
| M8 | Operator Stop is unfenced and can be overwritten by an in-flight cutover; reading a project deployment writes its status | R |
| M9 | Quota, in-progress and rate checks are check-then-act; rollback skips them | R |
| M10 | A push during an in-progress deploy is acknowledged and dropped | R |
| M11 | First-owner takeover if `ControlHost` is public while `PublicBase` is left on loopback (`auth.go:227-236`). Misconfiguration only | C (function) |
| M12 | Login rate limit is shared by all clients behind the Next.js rewrite; limiter maps never evict and lazy-init without a lock | R |
| M13 | OCI package: only the worker joins the `docker` group, so the API would see every app as down (then H8) | R |
| M14 | Restore through host `psql` has no `ON_ERROR_STOP`; the Docker fallback hardcodes `-U forge` and may target a different database | R |
| M15 | Workloads have no `--restart`; after a reboot the database says LIVE while containers are stopped | R |
| M16 | `docker build` runs with open network and no CPU, memory, time or disk limit | R |
| M17 | SSRF check on clone resolves once (rebinding, redirects); CGNAT not blocked | I |
| M18 | Single-service webhook recovery does not check that the delivery's deployment belongs to the binding's application | R |
| M19 | Saga failure paths in sweeper and operator cancel skip compensation | R |

### Low / hygiene

- Sessions, OAuth states, webhook deliveries and audit rows are never pruned; build logs are pruned only at API start. **R**
- No `recover()` anywhere; background goroutines are not awaited at shutdown; the API sets only `ReadHeaderTimeout`. **R**
- Images and project networks are never removed; anonymous volumes leak. **R**
- Env ciphertext has no row binding (AAD) and there is no key rotation path. **R**
- Connection pool is 5, shared by deploys, heartbeat, sweeper and outbox. **R**
- The Next.js SSE route handler is likely shadowed by the rewrite. **I**
- Dashboard also keeps the session token in `sessionStorage`. **R**

### Markers, dead code, last commits

- No TODO, FIXME, WIP, HACK or XXX in Go, SQL, TypeScript or deploy files. **R**
- Unused: `ListInterruptedDeployments`, several `web/app/api.ts` exports, an orphan comment at `deploy/saga.go:332`. **R**
- `c03e899` ("handle containers automatically") added the transactional outbox for **webhook** releases only; manual Deploy All still uses the non-durable path (M2). `fdde528` added the unapplied Oracle installer. Neither leaves visible half-written code. **R**

---

## 4. HTTP routes (66)

Count confirmed. Rows are explorer-reported. Public: 9. Session required: 57.

Ownership: **P** project, **A** application→project, **D** deployment→project, **PD** project plus rollout match, **self** keyed by actor, **G** none. P, A, D, PD return **404** for the wrong owner. Test columns: ✔ a test exists, ✘ none found, – not applicable.

| Method and path | Auth | Own | 401 test | 404 test |
|---|---|---|---|---|
| GET /health | public | – | – | – |
| GET /auth/status | public | – | – | – |
| POST /auth/bootstrap, /auth/signup | public, setup token / first user | – | ✔ | – |
| POST /auth/login | public | – | ✔ | – |
| GET /auth/github | public | – | ✘ | – |
| POST /auth/logout | public | own token | ✘ | – |
| GET /integrations/github/callback | public, state | state = session | ✘ session mismatch | – |
| POST /webhooks/github/{id} | public, HMAC | binding | ✔ | partial |
| GET /auth/me | session | self | ✔ | – |
| POST /projects | session | self | ✔ | – |
| GET /projects | session | self | ✘ | ✔ |
| GET /projects/{id} | session | P | ✘ | ✔ |
| DELETE /projects/{id} | session | P + SQL | ✘ | ✔ |
| GET /projects/{id}/plan; POST /deploy | session | P | ✘ | ✘ |
| GET /projects/{id}/deploys | session | P | ✘ | ✘ |
| GET /projects/{id}/deploys/{deployId}; POST …/cancel, …/rollback | session | PD | ✘ | ✘ |
| GET, POST /projects/{id}/applications | session | P | ✘ | ✘ |
| POST /projects/{id}/env | session | P | ✘ | ✘ |
| GET, POST /projects/{id}/deployments | session | P | ✘ | ✘ |
| GET, PATCH, DELETE /applications/{id} | session | A | ✘ | ✘ |
| GET, POST /applications/{id}/deployments | session | A | ✘ | ✘ |
| GET /applications/{id}/logs, /health | session | A | ✘ | ✘ |
| GET /applications/{id}/logs/stream | session | A | ✔ | ✔ |
| POST /applications/{id}/stop, /restart | session | A | ✘ | ✘ |
| GET, PUT /applications/{id}/env; PUT …/env/bulk; DELETE …/env/{key} | session | A | ✘ | ✘ |
| GET, POST /applications/{id}/links; DELETE …/{linkId} | session | A | ✔ GET only | ✘ |
| GET, POST /applications/{id}/volumes; DELETE …/{volumeId} | session | A | ✔ GET only | ✘ |
| GET, POST /applications/{id}/domains; POST …/verify; DELETE | session | A | ✔ GET only | ✘ |
| GET, POST /applications/{id}/env-templates | session | A | ✘ | ✘ |
| GET, PUT, DELETE /applications/{id}/github | session | A | ✘ | ✘ |
| GET /deployments/{id}; POST …/rollback, …/retry | session | D | ✘ | ✘ |
| GET /metrics | session | self (node counts global) | ✔ | ✘ |
| GET /operator/status | session | G | ✔ | – |
| GET /nodes | session | G | ✔ | – |
| POST /nodes, POST /jobs | session | G | ✘ | – |
| GET /integrations/github/status, /start, /repos; POST /disconnect | session | self | ✘ | – |

**Gap:** 401 negatives exist for about 9 of 57 protected routes and wrong-owner 404 tests for about 3. No ownership bug was reported, but the coverage would not catch one.

---

## 5. Test inventory

`go test ./... -count=1 -cover` on 2026-12-11 (Windows, no services): **442 passed, 27 skipped, 0 failed** (includes subtests).

| Package | Cover | Notes |
|---|---|---|
| schedule | 95.8% | |
| observe | 86.7% | |
| detect | 80.6% | no symlinked-parent cases |
| proxy | 74.6% | rendering only; `Apply` untested |
| config | 74.3% | |
| deploy | 72.3% | in-memory store; symlink cases skip here |
| secrets | 69.0% | |
| worker | 67.4% | |
| httpapi | 52.6% | see route gaps |
| queue | 51.7% | Redis integration skipped |
| githubapi | 51.5% | |
| runtime | 45.6% | Docker and acceptance tests skipped; no real `docker run` |
| tlscert | 42.9% | |
| backup | 35.6% | dump and restore tests skipped |
| store | 20.9% | all Postgres integration tests skipped |
| cmd/* (4) | 0% | no tests |

Skips: Postgres and Redis refused connections; Docker not running; symlinks not permitted on this host; acceptance tests need `FORGE_ACCEPTANCE=1`.

Web: two test files, six tests, pass with `node --test app/*.test.ts` on Node 22.23.5; `tsc --noEmit` passes (it excludes test files). **R**
Smallest option for a script: `"test": "node --test --experimental-strip-types \"app/**/*.test.ts\""`. No new dependency. CI uses Node 20, which lacks that flag, so running it in CI also needs Node 22. **Not added; needs approval.**

---

## 6. Increments 7.17–7.24

No increment is yet defined in `ROADMAP.md`; Stage C adds them. Next migration number: **0026**.

| Inc. | Touches | Hooks into | Specific risks |
|---|---|---|---|
| 7.17 telemetry | new `runtime/stats.go`, new store file + migration, `cmd/worker`, `httpapi`, web tab | ticker beside `heartbeatNode`; prune with a periodic pass like `deploy.RunSweep` (not the boot-only log prune) | no labels; one missing name can fail a batch; duplicate-named workers double-sample; pool of 5; usage must be sampled in the worker |
| 7.18 recommendations | new `internal/rightsize`, `httpapi`, web | `loadApplication`; `store.ValidateResources` for bounds | resources not snapshotted, so a window may mix limits; recent-deploy detection |
| 7.19 safe apply | store, `httpapi`, `deploy`, new durable watch loop | image-reuse path (`CreateRollbackDeployment`, `runRollback`), `startContainer`, `enqueueDeploymentJob` | M5, M9, H7, H8; `Application` update is full-replace; old container is already removed, so revert is a new rolling deploy; two containers share volumes and double memory |
| 7.20 idle sleep | `proxy`, `runtime`, worker loop, wake handler | `RenderCaddyfile`, `route`, `AssessService` | no per-host traffic signal today (no Caddy logs or metrics); `Stop` removes the container; host port may be taken on restart; wake path is unauthenticated; bridge calls bypass Caddy |
| 7.21 savings | store, `httpapi`, web page | the transaction that causes each change | append-only needs a trigger; cascades would erase history; retries need an idempotency key |
| 7.22 RBAC | `httpapi/authz.go`, `applications.go`, route registration, store owner queries | one policy per registered route | two separate owner checks; `ServeMux` cannot list routes; quotas, metrics, GitHub token and webhooks assume owner = actor; nodes are global |
| 7.23 policy | new `internal/policy`, `deploy`, `httpapi`, `detect` | static: `createQueuedDeployment`, `CreateWebhookProject`, `enqueueRollback`, project rollback, retry; runtime: just before `startContainer` (every path converges there) | rollback and cache hits skip build-time checks; compensation restores without checks; H1 must be fixed before parsing repo files; H5 hits pre-lease failures |
| 7.24 audit chain | store, `httpapi`, new `cmd/forge-audit` | `RecordAudit`, `Server.audit` | best-effort writes leave silent gaps; no sequence; `actor_id ON DELETE SET NULL` breaks hashes; no project column; hash canonical bytes, not JSONB read-back |

### Fix before building

| Blocker | Affects |
|---|---|
| H8: `Running` treats errors as "stopped" | 7.19, 7.20 |
| M5: rollback drops port and runtime type | 7.19 |
| No resource snapshot on the deployment row | 7.18, 7.19 |
| H7: unlocked route updates | 7.19, 7.20 |
| No Docker labels (add in 7.17 or use `container_name` per node) | 7.17 |
| `Stop` removes the container | 7.20 |
| Generated recipes set no `USER`: enforcing `no_root_user` would block nearly every generated deploy | 7.23 default mode |
| Best-effort, unordered audit writes | 7.24 |
| Raw `HandleFunc` registrations and two owner checks | 7.22 |

### Open design point

The prompt defines CPU percent as "relative to host cores". `docker stats` is believed to report 100% as **one** core, not the whole host (**I**). Verify against the Docker CLI source and a real sample before fixing the formula.

---

## 7. Suggested order for Stage B fixes

1. H1 (host file access), with tests.
2. H2, H3, H4 (session and token exposure).
3. H8, H5, H6 (wrong stops and stuck sagas).
4. H7, M5, M6, M1, M2.

H2–H4 may need design choices (cookie stripping, Origin checks, host-scoped credentials), so each should be proposed before it is written.

## Stage B update (2026-12-11, branch `fix/health-baseline`)

Evidence tags: C confirmed by running a failing test, R reported (read from code, not run), X refuted.

| Item | Was | Now | Fix commit |
|---|---|---|---|
| H1 symlink escape | R | **C** (`ConfineRoot accepted ".../clone/apps" outside the clone`; a file outside the workspace was overwritten; docker build ran). Linux container | 0737992 |
| H2 session cookie reaches apps | R | **C** (real Caddy: `app received the session cookie`, all four app routes) | 51fc10c |
| H3 CSRF from tenant apps | R | **C** (`status = 201, want 403` with a cross-origin `text/plain` POST) | d59abb7 |
| H4 GitHub token to any host | R | **C** (test server received the header) | beb1bd2 |
| H5 dependency failure leaves row queued | R | **C** (`status = "queued", want failed` with a leasing worker) | b5530d6 |
| H6 deferral spends recovery budget | R | R, not touched | |
| H7 unlocked route updates | R | R, not touched | |
| H8 inspect error read as stopped | R | **C** (`expected an error when the daemon cannot be reached`) | 314b5f4 |
| M1 ghost node attracts jobs | C (code) | **C** by test and in the smoke environment (8 leftover nodes stayed `ready`) | 8d4647c |
| M5 rollback loses listen port | C (code) | **C** (`listen_port = 0`; `ran on 8080`) | 5c9558b |
| M6 env limit applies to ciphertext | C (arithmetic) | **C** (a 4096-character value refused; longest stored 3038). Surfaced as a 500. Now a 400 with the reason. Storing 4096 needs a migration, not done | e4e0547 |
| M2, M3, M11 and the rest | | unchanged | |

Other results:

- D1 is settled: the integration tests and the restore round trip ran and passed (95 in the first run; 500 passed overall at the end). `COMPLETION_AUDIT.md` was right; the roadmap text was stale and now reflects the run.
- D6: the last step is "review and complete what exists in `deploy/oci/`", not "create".
- Only 3 of 66 routes have a wrong-owner 404 test. This is a prerequisite for increment 7.22 (RBAC) and was deliberately not fixed in Stage B.
- Integration tests in `project_outbox_integration_test.go` leave their node rows behind: the cleanup `DELETE` fails because deployments still reference the node, and the error is discarded.

