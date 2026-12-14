# Forge Roadmap

## 1. Roadmap Philosophy

Forge is built incrementally.

The objective is not to generate the entire platform in one pass.

Development follows:

```text
PLAN
  ↓
IMPLEMENT
  ↓
VERIFY
  ↓
REVIEW
  ↓
SECURITY REVIEW
  ↓
DOCUMENT
  ↓
NEXT INCREMENT
```

Each phase must produce a working, understandable system before the next phase begins.

Future-phase work must not be implemented merely because it is known to be required later.

`docs/PRODUCT_VISION.md` is long-term direction. It does **not** authorize implementation. This file is the implementation sequence. `START PHASE N` in chat is the only authorization to begin a phase.

**Competitive goals must never override security, correctness, architectural integrity, phase discipline, or maintainability.**

---

## 2. Current, next, and future

| Kind | Phases | Meaning |
|------|--------|---------|
| **CURRENT** | 0, 1, 2, 3, 4, 5, 6, 7.1–7.16, 8 started | Implemented through Phase 6 plus Phase 7 increments 7.1–7.16. Phase 8 is authorized as Oracle Always Free, not an applied tenancy. AWS files in `deploy/aws/` stay as the earlier package. |
| **NEXT** | 8 (OCI, unapplied) | Finish local safety and the Oracle install package. Do not `terraform apply`. Remaining Phase 7 items (7.17+) stay deferred unless named. |
| **FUTURE** | 9–10 | Documented sequence. Not authorized. |

Security requirements apply in every phase. Phases 3 and 5 add **depth**; they do not mark the start of security.

### Why this order (future phases)

```text
0 Local foundation          COMPLETE
1 Core PaaS                 COMPLETE
2 Developer experience      COMPLETE
3 Security hardening        COMPLETE
4 Observability             COMPLETE
5 Production hardening      COMPLETE
6 Multi-node infrastructure   COMPLETE
7 Advanced platform          IN PROGRESS (7.1–7.16)
8 Oracle Always Free         IN PROGRESS (not applied)
9 High availability / scaling
10 Multi-region / operational intelligence
```

**Reasoning:** do not distribute or publicly expose an unauthenticated, weakly observed control plane. Authentication and deeper isolation (Phase 3) come before leaving loopback. Observability (Phase 4) comes before calling the system production. Production hardening (Phase 5) stays **single-node** so TLS, backups, and quotas exist before a second worker. Multi-node (Phase 6) waits until one node is trustworthy. Advanced PaaS features (Phase 7) wait until operation is honest. Phase 8 is a single Oracle Ampere VM running the same roles. It is not Kubernetes and not a rewrite. The earlier AWS package remains in the repo. HA and multi-region come last.

This **reorders unimplemented work**. Former “Phase 5 multi-node before Phase 6 production hardening” is rejected as less safe. Completed Phases 0–5 keep their numbers and status.

Phase 2 already ships **image rollback**. Later phases may add traffic-shifting strategies; they must not describe rollback as unimplemented.

---

## 3. Phase 0 — Local Deployment Foundation

**Status: COMPLETE** (authorized `START PHASE 0`)

### Objective

Build the smallest complete deployment path on a local machine.

```text
Git Repository → Detect → Build → Container → Run → Health Check → Caddy → Accessible Application
```

### Capabilities (implemented)

- Go API, Next.js dashboard, PostgreSQL, Redis, worker, Docker runtime, Caddy, local Compose
- Loopback-only publication (`127.0.0.1`)
- Explicit deployment state machine through LIVE

### Prerequisites

None (first phase).

### Security requirements

User code is untrusted. No host-shell execution of user commands. Loopback binds. Docker isolation for workloads. No AWS.

### Verification / exit criteria (met)

Health, projects, queue, deploy pipeline, Caddy on `127.0.0.1:9080`, dashboard on `127.0.0.1:3000` verified in-phase.

### Out of scope (then and still)

Cloud, multi-node, autoscaling, billing, public DNS, authentication UI.

---

## 4. Phase 1 — Complete Core PaaS Workflow

**Status: COMPLETE** (authorized by implement-Phase-1 request)

### Objective

Turn the local foundation into a coherent local PaaS workflow.

### Capabilities (implemented)

- Applications as the deployable unit (`projects` → `applications` → `deployments`)
- Git URL on the application
- `POST /applications/{id}/deployments` and convenience `POST /projects/{id}/deployments` when the project has exactly one app
- Status machine including `stopped`
- Log snapshot `GET /applications/{id}/logs`
- Environment CRUD injected at `docker run`
- Live-app health `GET /applications/{id}/health`
- Create/update/delete application, `POST …/stop`

### Prerequisites

Phase 0 complete.

### Security requirements

Env key/value validation; reserved `PORT` / `FORGE_*`; loopback health probes; no client-supplied shell.

### Verification / exit criteria (met)

Application-scoped deploy, env, logs, health, stop.

### Historical note

Phase 1 did **not** implement custom domains, rollback, log streaming, authentication, AWS, or multi-node. Rollback arrived in Phase 2.

---

## 5. Phase 2 — Developer Experience

**Status: COMPLETE** (authorized `START PHASE 2`)

### Objective

Make the local PaaS practical to operate.

### Capabilities (implemented)

- Dashboard with deployment history, timestamps, persisted `build_log` and `image_name` (rollback artifact; UI need not advertise Docker internals)
- `docker logs -t` snapshots (polling, not streaming)
- Env hide-in-UI and bulk `PUT /applications/{id}/env/bulk`
- Settings: `root_directory`, `health_path`, `local_host` (`.localhost` Host route — not public DNS, not TLS)
- Rollback: `POST /deployments/{id}/rollback` reuses a prior `image_name` (no client-supplied image or command)
- `failed_stage` plus stored build output

### Prerequisites

Phase 1 complete.

### Security requirements

Path confinement for `root_directory`; health path cannot become SSRF; rollback cannot supply an arbitrary image; dashboard still loopback-only.

### Verification / exit criteria (met)

Settings apply on next deploy; rollback skips fetch/build; dashboard uses existing APIs.

### Out of scope (still future)

Public custom domains, TLS automation, log websockets, authentication, AWS, multi-node.

---

## 6. Phase 3 — Security Hardening

**Status: COMPLETE** (authorized `START PHASE 3`).

### Objective

Deepen isolation and introduce **control-plane identity**. Security already applies; this phase added capabilities the loopback era deferred.

### What shipped

**3.a Control-plane authentication and authorization**

- First operator via `POST /auth/bootstrap` (empty `users` table only) or `POST /auth/signup`
- `POST /auth/signup` creates the first owner while `users` is empty. After that it returns 403 unless `FORGE_ALLOW_SIGNUP=1`
- `POST /auth/login`, `POST /auth/logout`, `GET /auth/me`, `GET /auth/status`
- bcrypt password hashes; sessions store SHA-256 of the token, not the token
- Bearer `Authorization` and `forge_session` cookie. A new login/signup replaces the cookie and revokes the previous session presented by that browser. Cookie wins if both are present.
- All control-plane routes except `/health`, `/auth/status`, `/auth/bootstrap`, `/auth/signup`, `/auth/login`, `/auth/github`, `/auth/logout`, `/integrations/github/callback`, and `POST /webhooks/github/{id}` (HMAC required) require a session
- Projects have `owner_id`. A UUID in the path is not proof of access (wrong owner → 404)
- Dashboard `/login` asks for Sign in first; a “create an account” link opens Sign up (name + password + confirm). **Continue with GitHub** is on the same page when the OAuth app is configured

**3.b Workload and build isolation**

- `docker run`: `--cap-drop ALL`, tmpfs `/tmp`, `--pull never`, existing memory/CPU/pids/`no-new-privileges`/loopback publish
- Still forbidden: Docker socket in workloads, `--privileged`, host network
- Build isolation documented: no host network, no socket; public image pulls remain a supply-chain review item

**3.c Secrets, audit, abuse, supply chain**

- Env in Postgres remains operator metadata, not a vault (comments + architecture)
- `audit_events` for bootstrap, login, project/app/env/deploy/stop/rollback (keys, not values)
- Login/bootstrap rate limit (10 / 10 minutes per client IP; no `X-Forwarded-For`)
- Image/dependency review documented as an operator process, not a scanner product

### Security requirements (held)

Loopback binds unchanged. Caddy was **not** published on `0.0.0.0`.

### Verification / exit criteria

- Unauthenticated mutating calls return 401
- Authorization negatives: another operator cannot list or GET a project (404)
- Workload argv still cannot include Docker socket or `--privileged`
- Env values are not written to audit metadata
- Tests cover the above

### Intentionally deferred

TLS, public bind, secret manager, team RBAC, AWS. Observability is Phase 4 (done). Say `START PHASE 5` for production hardening.

---

## 7. Phase 4 — Observability

**Status: COMPLETE** (authorized `implement phase 4`).

### Objective

Make failures and live behavior diagnosable without SSH folklore.

### What shipped

- Structured JSON `slog` on API (`http` lines: request_id, method, path without query, status, duration_ms) and worker (`deploy stage`, `job finished`, `deployment live` with elapsed_ms). No request bodies, cookies, Authorization, or env values.
- Runtime log streaming: `GET /applications/{id}/logs/stream` (SSE, `docker logs -f`). Snapshot `GET /applications/{id}/logs` remains. Same owner check as other app routes (wrong owner → 404).
- Metrics: `GET /metrics` (session required). Process HTTP counters plus this operator’s deploy totals, last deploy duration, and `docker inspect` running count for their LIVE rows.
- Dashboard `/observe` and live Logs tab (EventSource). Deployment rows expose `duration_ms` and `failed_stage`.
- No tracing. No alerts. No Prometheus/Grafana sidecar. No privileged host agent.

### Security requirements (held)

Streaming and `/metrics` are not public. Telemetry must not include secrets. Loopback binds unchanged.

### Verification / exit criteria

- Unauthenticated `/metrics` and `/logs/stream` return 401
- Another operator’s stream is 404
- Operator can see failed stage + duration on a deployment and live-tail a LIVE app from the dashboard

### Intentionally deferred

Distributed tracing, alert routing, log retention quotas (Phase 5), AI summaries (Phase 10).

---

## 8. Phase 5 — Production Hardening

**Status: COMPLETE** (authorized `START PHASE 5` / `START PAHSE 5`). Still **one machine**.

### Objective

Prepare realistic **external** use of a single node: encryption in transit, quotas, backup, recovery, operational limits.

### Prerequisites

Phase 3 (auth) and Phase 4 (enough observability to see abuse and failed deploys).

### Capabilities (implemented)

- **Operator TLS (opt-in):** `go run ./cmd/forge-cert` writes `.forge/tls/`; set `FORGE_TLS_CERT_FILE` / `FORGE_TLS_KEY_FILE`. Default API remains HTTP on loopback. ACME is not enabled (`auto_https off`); public hostname UX is Phase 7
- **App-facing TLS:** Caddy `:443` with `tls internal`, published `127.0.0.1:9443`. HTTP `127.0.0.1:9080` remains. `FORGE_PROXY_PUBLIC_BASE` stays the HTTP URL
- **Quotas:** projects per owner, in-flight deploys per owner, fetched workspace bytes, build-log retention prune
- **Rate limiting:** login/bootstrap (Phase 3) plus per-actor deploy attempts (10 / 10 minutes)
- **Backup/restore:** `go run ./cmd/backup` / `-restore`; Redis-loss documented in `docs/DISASTER_RECOVERY.md`
- **Env at rest:** AES-256-GCM (`enc:v1:`), key in `.forge/data.key` or `FORGE_DATA_KEY`. Not a vault
- **Schema upgrades:** `docs/UPGRADES.md`; `GET /operator/status` lists applied migrations
- **Public bind:** `0.0.0.0` / unspecified rejected unless `FORGE_ALLOW_PUBLIC_BIND=1`

### Security requirements

TLS does not replace authorization. Backups are secrets. Restore drills must not use production credentials in git.

### Verification / exit criteria (met)

Backup dump test when Postgres is reachable. Quota and rate-limit HTTP tests. Workspace disk-cap deploy test. Env cell ≠ plaintext when a crypter is set. Bind-to-world rejected without the flag. TLS pair required together.

### Out of scope (then and still)

Multi-node, ACME on a public hostname, team vault product, `0.0.0.0` as the default bind.

---

## 9. Phase 6 — Multi-Node Infrastructure

**Status: COMPLETE** (authorized `START PHASE 6`)

### Objective

More than one worker/runtime node without rewriting the control plane.

### Prerequisites

Phase 5. A scheduler is useless if the API is still a loopback toy without backups.

### Capabilities (implemented)

Worker registration (`POST /nodes` join token), node heartbeat and stale → `dead`, scheduler placement (`internal/schedule`), per-node Redis LIST + inflight cap, node-scoped abandon of interrupted deploys, Caddy `advertise_host`, Observe node list. Workload move is Stop + Deploy (not live migrate). No AWS, no Kubernetes, no overlay mesh.

```text
Control Plane
      │
      ▼
Scheduler
      │
 ┌────┼────┐
 ▼    ▼    ▼
Node Node Node
```

### Security requirements

Node join must be authenticated. Workloads still cannot reach other tenants or the control plane. Network policies between nodes are explicit.

### Verification / exit criteria (met)

A second worker process (`FORGE_NODE_NAME` + join token) consumes `forge:jobs:{id}` and can run a deploy the API placed. Marking a node `dead` does not drop PostgreSQL. Lab: two `go run ./cmd/worker` processes on one machine. No AWS.

---

## 10. Phase 7 — Advanced Platform Capabilities

**Status: IN PROGRESS** (authorized `START PHASE 7`). Increments 7.1–7.16 are done (service links, volumes, preview/production, rolling, env-isolated volumes, custom domains + ACME, GitHub OAuth + webhooks + auto deploy, deployment lease and recovery sweep, personal allowlist and platform hostnames, project Deploy All, workspace diagnostics and stage timings, nested service discovery, post-fetch Git metadata cleanup, content-addressed image reuse, deeper discovery and preflight, deployment doctor). Nested discovery walks directories that are not themselves services, up to eight path segments (increment 7.15). A ninth segment is not discovered. Nested service discovery is not build caching. After fetch, the worker removes `.git` before the workspace quota. The quota value is unchanged, application files are kept, and a cleanup failure stops the deploy before build. That cleanup does not shrink the Git download. Cron, team RBAC, canary, managed application datastores, a shared dependency cache, a Git mirror, resumable builds, production Compose image pulls, and hooks are not implemented. The Postgres backup drill is not complete. AWS is documented in `docs/AWS.md` and has not been applied. Do not implement the rest of the list until the developer picks the next increment.

### Objective

PaaS product depth **on** a secure, observable, multi-node-capable (or still single-node if 6 is skipped by an explicit later decision) foundation.

### Prerequisites

Phase 5 at minimum. Phase 6 if the feature needs more than one node.

### Increment 7.1 — same-project service links (COMPLETE)

Operator declares that application A receives application B’s Host URL as an env key on the next deploy. Same project only. No overlay mesh. No custom domains.

### Increment 7.2 — persistent volumes (COMPLETE)

Operator declares a Docker **named** volume mounted at a container path. Data survives Stop + Deploy. Host bind mounts are rejected. Volumes are node-local; placement prefers the last node when volumes exist. No size quota, no sharing across apps, no live migrate.

### Increment 7.3 — preview vs production (COMPLETE)

Each application has two first-class environments: `production` and `preview`. One LIVE row per `(application_id, environment)`. Production keeps `{slug}.localhost`. Preview is `{slug}-preview.localhost`. At 7.3, preview did not mount named volumes (isolation by omission). Increment 7.5 gives preview its own Docker volume names. Service links still inject the production Host URL. Chat named this increment “7.2”; persistent volumes already occupied that number, so the repository records it as 7.3.

### Increment 7.4 — rolling deployments (COMPLETE)

A new container starts beside the current LIVE container. Caddy switches the Host only after health checks pass. Then the previous container is stopped. A failed deploy leaves the previous LIVE version running. Preview and production roll independently. Not canary (no split traffic), not live migrate across nodes.

### Increment 7.5 — persistent volumes, environment isolation (COMPLETE)

Operator-declared named volumes already existed (7.2). This increment mounts them on **both** environments with isolated Docker names (`forgevol_<app>_<name>` production, `forgevol_<app>_preview_<name>` preview) so trial data cannot clobber live files. Rolling deploys remount the same env-scoped volume while the old container is still up; `docker rm` never passes `-v`. The worker never deletes volumes. Operator delete is blocked while any environment is LIVE and removes both Docker names. Chat named this increment “Phase 7.5”; 7.2 remains the original volume schema. No new migration.

### Increment 7.6 — custom domains + ACME TLS (COMPLETE)

Operator adds a public hostname to an application environment. The name is unique across every application. Ownership is a DNS TXT at `_forge-challenge.<hostname>` before Caddy routes it. Verified domains become dedicated Caddy sites with `tls { issuer acme }` (Let's Encrypt). `*.localhost` and `/d/{id}/` stay on catch-all `:80` / `:443` with `tls internal`; `auto_https disable_redirects` keeps certificate management on for named sites. ACME certs persist in the Caddy `/data` volume. Not wildcards, not DNS-01, not GitHub, not publishing `:2019`.

### Increment 7.7 — GitHub OAuth + webhooks + auto deploy (COMPLETE)

Operators connect a GitHub account (OAuth App via `FORGE_GITHUB_CLIENT_ID` / `FORGE_GITHUB_CLIENT_SECRET`), pick owner/repo + branch on the application GitHub card (`PUT /applications/{id}/github`), and Forge creates a `push` webhook only when `FORGE_WEBHOOK_BASE` is not loopback or a private address. The card shows the API `webhook` and `warning` fields. A linked account or a Git URL is not push-to-deploy. Tokens and webhook secrets are sealed at rest and never returned to the dashboard. `POST /webhooks/github/{application_id}` is public but HMAC-verified (`X-Hub-Signature-256`). A delivery stays `pending` until Redis accepts the job (migration 0024). A failed enqueue is `failed`, and GitHub's retry of that same id re-queues the existing deployment instead of starting a second one. A finished id is `queued` and is not deployed again. A matching branch push creates a queued deployment with commit SHA/message/author and RPUSH `TypeDeploy` — the same rolling pipeline as the Deploy button (preview/production, volumes, domains, TLS). Manual deploy is unchanged. GitHub Actions is not used. A real push from GitHub.com to this laptop is unverified until the operator sets a public `FORGE_WEBHOOK_BASE`. Chat named this increment; it was not on the remaining-7 list, so the repository records it as 7.7.

The login page also offers **Continue with GitHub** (`GET /auth/github`, same OAuth app and callback). A `github_oauth_states` row with a NULL `user_id` is a sign-in. The callback requires the `forge_github_state` cookie from the browser that started it. Identity match is `github_user_id`. A new GitHub user gets a Forge user with a random unused password hash. A password account is not taken over because the GitHub login string matches its username. Connecting a repo stays on the application overview GitHub card.

### Increment 7.8 — deployment lease and recovery sweep (COMPLETE)

A worker lease and an API/worker sweeper. Lost queued messages and expired leases on `detecting`/`building` are re-queued at most twice. Expired leases on `provisioning` and later fail that attempt and stop its container without replacing the previous live row. Stale job ids and lost leases cannot cut over. Not a durable queue product and not Phase 8. The operator backup/restore drill is still required before any AWS claim.

### Increment 7.9 — personal allowlist and platform hostnames (COMPLETE)

GitHub login and GitHub connect require `FORGE_GITHUB_ALLOWED_USER_IDS` (numeric GitHub user ids). An empty list refuses both. Webhook trust stays the HMAC check. When `FORGE_APPS_DOMAIN` is set, Forge reserves `https://{slug}.{zone}/` as an active `application_domains` row with `origin=platform` (migration 0017). Those names skip the TXT challenge. Custom domains under that zone are rejected. Caddy routes platform hosts and an optional `FORGE_CONTROL_HOST` (dashboard + `/forge-api` webhooks) only when the zone is set, reusing the 7.6 per-hostname ACME issuer. Local Compose stays on loopback. `deploy/aws/` and `docs/AWS.md` are the single-host install package (public 80/443 only). Not DNS-01, not a wildcard certificate, not an applied AWS account.

### Increment 7.10 — project Deploy All

`POST /projects/{id}/deploy` snapshots `detect.Discover`, ensures one application per selected service (Go `build_package` such as `./cmd/api` stays at the module root), creates a `project_deployments` saga (migration 0019), and queues the existing per-application deploy jobs. A root `forge.yaml` replaces heuristic discovery. A production `docker-compose.yml` with more than one service and no root `Dockerfile` does not deploy the root or the child directories under different names. Detection names the Compose services, omits `docker-compose.dev.yml`, and does not print environment values. Prebuilt images are not pulled and their volumes are not created or deleted. A root `Dockerfile` stays on the single-application path. It may set service names, roots, ports, health paths, `public`, `depends_on`, generated env references, and named volumes. A cycle or a path that leaves the repository is rejected. When the file is absent, one frontend and one backend still get a browser key plus `CORS_ORIGIN`, and one backend and one ML service get `ML_SERVICE_URL`. Explicit env refs are not mixed with those guesses. `applications.exposure` (migration 0022) is `public`, `private`, or empty. Empty keeps the role default. Private stays off Caddy even if the name looks like a frontend. Public is routed even if the name looks like ML.

A matching GitHub push that discovers more than one deployable service queues that same project deployment once, with the push commit on every child. A second delivery id does the same after the previous attempt has finished. The same delivery id does not create a second release. A repository with fewer than two deployable services keeps the single-application webhook. An invalid manifest is acknowledged and not retried by GitHub. The worker loads `depends_on` from the saga plan. A failed dependency is not fetched or built. The recovery sweeper marks the project deployment failed when it fail-closes an abandoned child, so a dead worker does not leave the saga on `deploying`. `POST /projects/{id}/deploys/{deployId}/rollback` queues image rollbacks for every service in that release. Unchanged services are still queued; Docker may reuse layers because `docker build` does not pass `--no-cache`. That is not a Forge build-cache product. A public build value change changes `.env.production.local`, so that frontend layer is not reused.

Independent services may build together up to `FORGE_MAX_INFLIGHT_PER_NODE`. Services join a per-project Docker bridge (`forgep-` plus the project id). A private target's value is its bridge URL. A public target and every browser build key use the Caddy URL with one trailing slash. `CORS_ORIGIN` drops the path.

The previous container is kept until every required service is live (migration 0020). If a required service fails after another was promoted, compensation restores the previous release in reverse promotion order and records a failure when the previous container is gone, the database restore fails, or Caddy does not switch back. That does not reverse database migrations or delete volumes. A Go build error that names exactly one `./cmd/<name>` is repaired by setting `build_package` and rebuilding once. Two commands are not guessed. An unhealthy release is not promoted.

#### 7.7 / 7.10 correctness follow-up — multi-service webhook scheduling

- [x] Persist the release, all child deployments with exact commit and binding
  environment, stable job IDs, outbox entries, and delivery-to-release link
  atomically (migration 0025).
- [x] Resume partial publication from a redelivery or API/worker recovery sweep;
  return 503 while scheduling is incomplete and mark the delivery queued only
  after every required entry settles.
- [x] Offline regressions for second/third enqueue failure, ambiguous Redis
  acceptance, duplicate delivery, saved-plan recovery, fresh-sweeper recovery,
  and cross-project authorization. Full `go test ./... -count=1`, `go vet ./...`,
  and `go build ./...` passed.
- [x] Run the added PostgreSQL atomicity, concurrency, and lease/restart
  integration tests, plus Redis integration. Verified 2026-12-11 on branch
  `fix/health-baseline` against a `forge_test` database and local Redis:
  `go test ./... -count=1 -v` gave 500 passed, 0 failed, 10 skipped (nine
  Windows-symlink tests that pass in Linux, one opt-in acceptance test). The
  backup restore round trip ran too (see `docs/audit/HEALTH_REPORT.md`).
- [x] Run race checks with a compatible 64-bit C compiler: installed GCC cannot
  compile 64-bit code, so the race detector runs in a `golang:1.25` container
  (`go test -race -p 2 -count=1`, package groups one at a time, with Postgres
  `forge_test` and Redis reachable). Passed with no data race on the 7.17 branch
  head; an earlier run on `golang:1.22` at 5c9558b skipped the Postgres tests.
  See `docs/audit/HEALTH_REPORT.md` and `docs/audit/CHECKPOINT_7.17.md`.
- [ ] Verify actual process crashes and a real GitHub push end to end. Docker
  Desktop and a public webhook test environment were unavailable.

This fixes the existing webhook path, not a new phase. Initial intent survives
Redis failure without spending execution retries. Published jobs retain normal
bounded execution recovery. Historical deliveries already marked queued are
not reopened or deleted. Manual Deploy All and rollback scheduling are unchanged.
Details and independent verification commands: `docs/DEPLOYMENT_RECOVERY.md`.

### Increment 7.11 — workspace diagnostics (COMPLETE)

Authorized in chat as the measurement increment after 7.10. A fetched tree that exceeds `FORGE_WORKSPACE_MAX_BYTES` (default `256 << 20`, 256 MiB) fails before build with the configured limit, the measured regular-file total, and the largest few relative paths. Symlinks are not followed. The error is the application quota, not a full host disk. The worker logs `deploy measurements` with fetch, detect, build, container-start, health, and total durations. Stages that did not run are `unavailable`, not 0. `transferred_bytes` is always `unavailable` because shallow `git clone` does not report wire size. `workspace_bytes` is the extracted regular-file sum when the walk finishes. No migration. The default cap is unchanged. Not BuildKit, not archive fetch, not a larger quota.

### Increment 7.12 — nested service discovery (COMPLETE)

`detect.Discover` still classifies the root and each child. A child with no service marker is opened once more, so `apps/web` and `services/api` become services. A directory that already matched is not opened, so `frontend/src` is not a second application. Increment 7.15 later raised the walk to eight path segments, so `group/team/web` is discovered. This paragraph's original two-level stop is historical. A Go `cmd/<name>` inside a nested module keeps the module path in the service name (`services/api/worker`) and the module directory as `root_directory`. The GitHub plan snapshot already saved manifests two levels down; it now also opens `cmd/` at that depth so the plan sees `main.go`. Saga compensation, the workspace quota, and fetch behavior are unchanged. Not a build cache. Not an editable plan.

### Increment 7.13 — post-fetch Git metadata cleanup (COMPLETE)

Authorized in chat after a shallow clone of a large repository failed the workspace quota while still in detecting. `git clone --depth 1` is unchanged, so the download size is unchanged. Once checkout is finished, the worker deletes the workspace `.git` directory or gitdir file before `checkWorkspaceSize`. A missing `.git` is success. A symlink named `.git` is unlinked and not followed. Application files are not deleted. If removal fails, the deployment fails in detecting and does not build. The quota limit is unchanged. An oversized working-tree file still fails the quota. Not a partial clone, not sparse checkout, and not build caching.

Verified on the running worker on 16 October 2026. Deployment `ce25317c-aa5a-40bc-a154-af496e6dfc8b` failed in detecting at 4,851,073,426 bytes, over the 4,294,967,296-byte cap, with `.git/objects/pack/pack-c1d7e42f57b648c6cfcb88d5098a2e9180558349.pack` (2,235,893,491 bytes) as the largest file. After the worker that contains this cleanup was running, one new production deploy of the same application, `e271b07c-8cf3-4388-8d5b-0fd45cbd05ed`, had no `.git` directory while status was `building` and did not fail the quota. That attempt later failed health check because the root `package.json` has no `start` script. Detection now fails that shape during detecting, before `docker build`, when the recipe would be `npm start`. The cap was not raised.

Before `docker build`, Forge appends a `.dockerignore` block. `.git` is always excluded. `node_modules` and Python virtualenv/bytecode caches are excluded only when Forge generated the Dockerfile, because that recipe reinstalls them. A user Dockerfile does not gain those cache rules. Datasets, models, assets, and committed outputs such as `dist` and `.next` are not ignored. Deployment `5fd5071a-76b1-401c-9e52-7cf3c57215c4` logged `transferring context: 2.62GB 522.6s`; that transfer is the working tree after git removal, and the datasets in it stay. A comparable fixture of 256 KiB junk files plus the same datasets measured 1,840,000 bytes before the rules, 1,310,000 bytes with the Node rules, and 1,050,000 bytes with the Python rules. The failed images were not deleted.

Generated recipes also exclude caches that recipe recreates: Rust `target`, Java `target` and `.gradle`, and .NET `bin` and `obj`. Go `vendor` and the directory name `build` stay. `deploy measurements` adds `context_bytes` when the Docker log reports a transfer and `image_bytes` when `docker image inspect` returns a size. Both stay `unavailable` when the number was not reported. `transferred_bytes` is still `unavailable`. A checkout that declares Git submodules or a Git LFS filter fails in fetch instead of building empty directories or pointer files. Forge does not fetch those URLs and does not upload assets to an external store. `docker build` does not pass `--no-cache`, so on a cache miss the local builder can still reuse layers. That layer cache is not the 7.14 image index. The quota was not raised and the failed images were not deleted.

### Increment 7.14 — content-addressed image reuse (COMPLETE)

Authorized in chat as the build-cache increment, scoped to the poisoning boundary. After a successful `docker build`, the worker inspects the image ID and inserts one `build_cache` row (migration 0023) keyed by a sha256 of the confined build directory plus the sorted public build env (`NEXT_PUBLIC_`, `VITE_`, `REACT_APP_`). The git commit is not the key. Runtime secrets are not hashed and are not stored. A later deploy with the same key retags that image onto the new deployment and skips `docker build`. Reuse requires `docker image inspect` to still return the recorded ID. A missing or replaced image drops the index row and builds. A failed build is not indexed. `ON CONFLICT DO NOTHING` keeps the first validated image when two builds race. Prune deletes index rows beyond the newest eight only when no deployment of that application still names the image. Prune does not delete Docker images, volumes, or deployment rows. `FORGE_BUILD_CACHE=off` skips the index. A hit is not a health result: the container still starts and the health check still gates cutover. `deploy measurements` adds `build_cache=hit|miss|bypass`. The deployment log shows the same word, and the dashboard repeats it.

Not implemented in this increment: a shared npm/pip/Go module cache, a Git object mirror, BuildKit cache mounts, and resuming a failed deploy from a mid-build checkpoint. A shared package cache is the poisoning case this increment refuses. Docker layer reuse on a miss remains the builder's own cache because `--no-cache` is still not passed. Deeper discovery is increment 7.15.

### Increment 7.15 — deeper discovery and deployment preflight (COMPLETE)

Authorized in chat after 7.14. `detect.Discover` walks directories that are not themselves services, up to eight path segments. `group/team/web` is a service. A ninth segment is not planned. A matched directory is still not opened, so `frontend/src` and `node_modules` stay out. More than 16 service roots add one non-deployable `preflight_service_cap` row and stop. `forge.yaml` still replaces the walk when it is present. It is not required when the detectors recognize the project.

A service the packs cannot start is `missing_start` or `unsupported_strategy` and is not deployed. A production Compose project without a root Dockerfile stays `unsupported_compose`. `EXPOSE` outside 1–65535 is `invalid_port` and fails in detecting, before `docker build`. A missing `EXPOSE` still uses the existing default. Increment 7.16 later reads example-file key names and still discards values. The GitHub plan snapshot uses the same depth and still does not download source inside a service directory, apart from `cmd/`. Health checks, rollback, resource limits, and the 7.14 image index are unchanged.

Verified by `go test ./internal/detect/ ./internal/githubapi/ ./internal/deploy/ -count=1`. No live deploy was run.

### Increment 7.16 — deployment doctor and environment intelligence (COMPLETE)

Authorized in chat as the first of the remaining Phase 7 increments. The doctor reads `.env.example`, `.env.sample`, or `.env.template` for key names and drops the value side before any finding is built. A symlink is not opened. A file over 64 KiB is skipped. The repository plan, which has not loaded stored environment, reports `env_declared` with confidence `hypothesis`. A deploy that has loaded stored keys reports `env_missing` only for names that are absent, and does not mention names that are already set. `PORT` and `FORGE_*` are `env_reserved`. None of these findings block the deploy, overwrite a stored value, or edit application source. The only automatic source write remains the existing Go package repair. Findings are attached to each planned service and shown on the project page. The worker appends the same codes and key names to the build log, and to a detect failure, after the Docker output so the log tail keeps them. The GitHub plan snapshot downloads the example file into its temporary directory so the plan can name keys. That directory is deleted with the snapshot. An oversized example file does not fail the rest of the plan.

Verified by `go test ./internal/detect/ ./internal/githubapi/ ./internal/deploy/ -count=1` and `go vet` on those packages. No live deploy was run.

### Increment 7.17 — container usage telemetry (IMPLEMENTED, checkpoint pending)

Authorized in chat as the first of increments 7.17–7.24 (Autopilot and Trust Layer). Plan: `docs/audit/PLAN_7.17.md`. The worker samples CPU, memory and process count of the live containers it started, every 30 seconds, with `docker stats`; containers are identified by Forge-set Docker labels that are cross-checked against the deployment row, never trusted alone. Samples are kept for 7 days. An owner-only read route and a read-only dashboard panel show them. 7.17 only measures: it changes no limit and recommends nothing (7.18). Adds one migration (0026) and a `--label` set on `docker run`, so containers started before this change have no labels and are not sampled until their application redeploys.

Unit, Postgres integration and race tests pass, and a real labelled container was sampled end to end with a throwaway test. A full deploy through the real API, worker and Caddy, and the dashboard card in a browser, were run and recorded in `docs/audit/OVERNIGHT_REPORT.md`. Waiting for the owner's checkpoint review; 7.18 is not started.

### Increment 7.18 — right-sizing recommendations (PROPOSED: not approved, not started)

Proposal only. Nothing here is authorized until the owner approves the three numbers below. It reads the 7.17 samples and says what limits an application could use. It never changes a limit (applying is 7.19) and every saving is an estimate of reserved capacity, not an invoice.

**Shape.** A pure function `rightsize.Recommend(samples, limits, now)` in a new `internal/rightsize` package; a read-only owner route `GET /applications/{id}/recommendation` (same 404 for wrong owner and unknown id, built on `loadApplication`); a card under the usage card. Bounds come from `store.ValidateResources` (memory 64–2048 MB, CPU 100–2000 millicores, pids 32–1024), so a recommendation can always be applied later without a validation error. Tests first: idle, steady, spike, mixed limits, too few samples, a recent deploy, and the owner 404.

**Proposed numbers and why.**

| Setting | Proposal | Reason |
|---|---|---|
| Memory headroom | observed **maximum** x 1.30, rounded up to 32 MiB | Memory is not compressible: exceeding the cap is an OOM kill, not a slowdown. So size from the peak, not p95, and keep a margin for a day not yet seen. |
| CPU headroom | **p95** x 1.50, rounded up to 50 millicores | CPU over the cap is throttled, not killed, so a rare spike costs latency, not an outage. p95 ignores a one-off burst; 1.5 covers growth. |
| Minimum window | **24 hours** between the first and last sample of the current release; "high confidence" at 7 days (the retention) | One full daily cycle is the least that can show a quiet night and a busy afternoon. Less than that would recommend from one part of the day. |
| Minimum sample count | **2,000 samples** (about 70% of the 2,880 a 24 h window holds at 30 s) | Tolerates worker restarts and lost ticks (7.17 skips a tick when Docker fails) without accepting a window that is mostly gaps. |
| Minimum change | only suggest when the new value differs from the current one by **20% or more** | Avoids flapping advice from noise, and a recommendation to move 256 MiB to 250 MiB. |
| Floor of idle apps | an idle container reads 0 millicores (sub-millicore rounds down), so CPU recommends the 100 minimum | The bound is the real limit; do not invent a lower number. |

**Gaps this design must handle (found while building 7.17).**
1. Samples store the memory cap but **not** the CPU cap, and resources are not snapshotted on the deployment row. A window can therefore mix limits. Memory: use only samples whose `mem_limit_bytes` equals the current setting. CPU: use only samples of releases started after the application's resources last changed; if that cannot be known, say "not enough data" rather than guess. Whether to add a resource snapshot to `deployments` (a migration) is a decision for the owner, not assumed here.
2. A 30 s sample cannot see a burst shorter than 30 s; the card must say so.
3. Do not recommend during or right after a deploy: ignore the first sampling window of a new release.
4. Show "at risk" (memory at 90% of the cap in any sample) separately and sooner than the 24 h minimum, because that warning is about safety, not savings. Proposed, optional.

Verified when implemented by: unit tests of the function, an owner-404 test, and one real run against a deployed sample. Not started.

### Remaining capabilities (do not implement the list at once)

- Zero-downtime **canary** (weighted split) **on top of rolling + rollback**
- Scheduled jobs
- Managed-style databases/Redis for **apps** (not replacing control-plane Postgres/Redis)
- Team permissions (beyond single-operator auth)
- Extensibility hooks (detect/notify) without host exec

**Already exists (do not re-list as greenfield):** image rollback, HTTP health gate, env vars, log snapshots, `.localhost` DX, same-project service links (7.1), persistent named volumes (7.2), preview vs production (7.3), rolling cutover (7.4), environment-isolated volume mounts (7.5), custom domains + Caddy ACME (7.6), GitHub OAuth + auto deploy (7.7), deployment lease and recovery sweep (7.8), personal GitHub allowlist and platform hostnames (7.9), project Deploy All with reverse-order compensation (7.10), workspace-quota diagnostics and stage timings (7.11), nested service discovery (7.12), post-fetch Git metadata cleanup (7.13).

**Not in this phase:** billing as a reason to weaken isolation; AWS account creation.

### Security requirements

Multi-tenant features require tenant isolation tests. Volumes must not mount host secrets. Custom domains must not steal Host routing from other apps (the local slug uniqueness rule is the seed of this).

### Verification / exit criteria

Each increment has tests and a security review. Rollback + new strategy coexist.

---

## 11. Phase 8 — Oracle Cloud Always Free

**Status: IN PROGRESS** (authorized in chat as `START PHASE 8`, retargeted from the earlier AWS-first wording). No OCI tenancy has been created by this repository. Do not run `terraform apply` or `terraform destroy` without a separate operator approval. Do not create paid resources.

### Objective

Run the **same roles** (API, worker, PostgreSQL, Redis, Docker, Caddy, Next.js dashboard) on one Oracle Cloud Infrastructure Ampere A1 virtual machine inside the Always Free allowance. No Kubernetes, no paid load balancer, no paid managed database, no NAT Gateway.

`deploy/aws/` and `docs/AWS.md` remain the earlier single-host package. They are not the Phase 8 target and must not be applied as if they were Oracle.

### Prerequisites

Phases 5 and 6 are already in the codebase. The operator must own the DNS zone used for `console` and application hostnames. `forge.com` is an example, not a claim that this repository owns that domain. Set `FORGE_APPS_DOMAIN` and `FORGE_CONTROL_HOST` to the zone the operator controls.

### Capabilities in progress

- Password registration closed after the first owner (`FORGE_ALLOW_SIGNUP` defaults off)
- Session cookie `Secure` when `FORGE_PUBLIC_BASE` is `https://`
- `deploy/oci/` configuration for one `VM.Standard.A1.Flex` at most 2 OCPUs and 12 GB, ports 80/443, SSH restricted to an operator CIDR, and no public database, API, or Caddy admin port
- Host installer `deploy/oci/install-forge.sh` (`install`, `check`, `rollback`), systemd units, a loopback Caddyfile, and a backup timer that does not delete older dumps. Syntax-checked only. Not executed on Ubuntu.
- Operator guide in `docs/ORACLE_DEPLOYMENT.md` and the blocked smoke procedure in `docs/OCI_ACCEPTANCE.md`

### Still not done

- No `terraform apply` has been run
- No ARM64 build of a user application has been verified here
- No public HTTPS name has been issued
- No GitHub.com webhook has been delivered to a public Forge
- Wildcard DNS-01 certificates are not implemented
- systemd install on a real Ubuntu ARM host is not verified

### Security requirements

No long-lived cloud keys in git. Workloads stay untrusted. The Docker socket is not mounted into an internet-facing application container. A shared Docker host is not strong isolation against hostile build code. First deployment is trusted, allowlisted repositories only.

### Verification / exit criteria

A named operator deploy the operator can tear down, staying inside Always Free limits, with local `go test` still passing. Cost assumptions documented. Until a real VM exists, Phase 8 is not complete.

**Documenting this phase is not permission to provision it.**

### Proposed change: run tenant workloads on k3s (not accepted)

`docs/adr/0004-run-tenant-workloads-on-k3s.md` proposes replacing the Docker and Caddy host above with single-node k3s on the same Always Free VM. The text above stays in force until the owner accepts it. Docker Compose remains a supported mode either way (`FORGE_RUNTIME=docker|k8s`, default `docker`). Milestones are in `docs/DEPLOY_PLAN.md`; each needs its own `START M<n>`.

- [ ] M0 decide and prepare (baseline and ADR drafted; owner decisions, domain and Oracle account outstanding)
- [ ] M1 cluster up
- [ ] M2 ingress and TLS
- [ ] M3 registry and builder
- [ ] M4 Kubernetes adapters
- [ ] M5 control plane on the cluster
- [ ] M6 first git push deploy

---

## 12. Phase 9 — High Availability and Scaling

**Status: FUTURE.** Do not implement until `START PHASE 9`.

### Objective

Survive node loss and grow capacity **after** the control plane is already production-shaped.

### Prerequisites

Phase 6 and Phase 8 (or a documented self-hosted HA lab that is not AWS). Autoscaling is not a substitute for quotas (Phase 5).

### Capabilities

HA for control-plane data, worker redundancy, autoscaling **with** resource enforcement.

### Security requirements

Scale-out must not scale privileges. Autoscaling policies cannot bypass isolation.

### Verification / exit criteria

Documented failover test. Cost of extra capacity is explicit.

---

## 13. Phase 10 — Multi-Region and Operational Intelligence

**Status: FUTURE.** Do not implement until `START PHASE 10`.

### Objective

Multi-region operation and better diagnosis — including optional AI **summaries** of signals Forge already collects.

### Prerequisites

Phase 9 or a written exception. Tracing and metrics from Phase 4 must exist before “intelligence” that claims to explain them.

### Capabilities

- Multi-region data and routing (with latency and consistency trade-offs documented)
- Cross-region DR beyond Phase 5 backups
- Deployment intelligence: explain failed stages using stored logs/metrics
- AI-assisted diagnostics **read-only** unless a later increment defines a tool sandbox

### Security requirements

Models do not get cloud credentials or Docker sockets. Prompt injection is treated as untrusted input. No host execution of model-emitted commands.

### Verification / exit criteria

Intelligence features cite evidence from Forge data. Multi-region runbook exists. No silent production AWS expansion.

---

## 14. Phase Gates

A phase should not be considered complete merely because its code exists.

Before moving forward:

**Functional gate** — the intended functionality works.

**Verification gate** — relevant tests and checks pass.

**Security gate** — known security implications have been reviewed.

**Architecture gate** — the implementation remains consistent with `ARCHITECTURE.md`.

**Documentation gate** — important behavior and decisions are documented.

**Review gate** — the changes have been independently reviewed.

**Vision gate** — work matches `PRODUCT_VISION.md` principles without pulling future features forward.

---

## 15. Current Status

**Phase 0 — COMPLETE** (authorized `START PHASE 0`)

**Phase 1 — COMPLETE** (authorized by implement-Phase-1 request)

**Phase 2 — COMPLETE** (authorized `START PHASE 2`)

**Phase 3 — COMPLETE** (authorized `START PHASE 3`)

**Phase 4 — COMPLETE** (authorized `implement phase 4`)

**Phase 5 — COMPLETE** (authorized `START PHASE 5`)

**Phase 6 — COMPLETE** (authorized `START PHASE 6`)

**Phase 7 — IN PROGRESS** (authorized `START PHASE 7`). Increments 7.1–7.16 are done. The status paragraph in section 10 is authoritative.

**Phase 8 — IN PROGRESS** (authorized in chat as Oracle Always Free, replacing the AWS-first target). No tenancy has been provisioned. `deploy/aws/` is historical. See section 11. Phase 8 is not complete.

Increment 0.1 (done): loopback Postgres + Redis, Go API `GET /health`.

Increment 0.2 (done): `projects` table, migrations, and `POST/GET /projects`.

Increment 0.3 (done): Redis LIST as a transient job queue, `POST /jobs`, and `cmd/worker` consuming an allowlisted `example` job.

Increments 0.4–0.8 (done): `deployments` table and explicit status machine; `POST /projects/{id}/deployments`; worker `deploy` pipeline (fetch, detect, Docker build/run, health check); Caddy on `127.0.0.1:9080`; Next.js dashboard on `127.0.0.1:3000`.

Phase 1 (done): `applications` + `application_env_vars`; deployments belong to an application; worker fetches the app repo and injects env; log snapshot, live health, stop; dashboard application page.

Phase 2 (done): application settings (`root_directory`, `health_path`, `local_host`); persisted `build_log` / `image_name`; rollback from a prior image; bulk env replace; dashboard history.

Phase 3 (done): operator bootstrap/login; project `owner_id`; session cookies/bearer; audit log; login rate limit; tighter `docker run` isolation (`--cap-drop ALL`, tmpfs, `--pull never`). Still loopback. Not TLS, not public bind, not a secret vault, not AWS.

Phase 4 (done): structured API/worker logs; authorized SSE log follow; `/metrics` + `/observe`; deploy `duration_ms`. Not tracing, not alerts, not TLS.

Phase 5 (done): opt-in API TLS; Caddy `tls internal` on `127.0.0.1:9443`; env AES-GCM at rest; project/deploy/workspace/log quotas; deploy rate limit; `cmd/backup`; `docs/DISASTER_RECOVERY.md` + `docs/UPGRADES.md`; `FORGE_ALLOW_PUBLIC_BIND` for `0.0.0.0`. Still one node. Not ACME, not a vault, not multi-node.

Phase 6 (done): `nodes` table; `EnsureLocalNode`; join token; heartbeat / stale → dead; `internal/schedule`; `forge:jobs:{node_id}`; Caddy advertise host; Observe nodes. Not live migrate, not AWS. A queued deploy whose Redis job was lost is re-queued with `POST /deployments/{id}/retry` (`active_job_id` in migration 0014). `FORGE_ALLOW_PUBLIC_BIND=1` also requires API TLS and a non-default Postgres password.

Phase 7.8 (done as a recovery gate, not a new product feature): worker lease (`0015_deployment_lease.sql`), sweeper for expired leases and lost queued messages, bounded automatic re-queue, owned status writes so a stale pipeline cannot cut over. Documented in `docs/DEPLOYMENT_RECOVERY.md`. This is not Phase 8. The backup/restore drill is still an operator step and is not marked done by unit tests. AWS remains Phase 8.

Phase 7.1 (done): `application_links`; worker injects sibling `{slug}.localhost` URLs; dashboard Services tab. Not a mesh, not custom domains.

Phase 7.2 (done): `application_volumes`; worker mounts Forge-owned Docker named volumes; dashboard Storage tab. Not host binds, not a mesh, not size quotas.

Phase 7.3 (done): `deployments.environment` (`preview`|`production`); unique LIVE per app+env; preview Host `{slug}-preview.localhost`; dashboard environment selector. Not custom domains, not staging as a third slot, not canary.

Phase 7.4 (done): rolling cutover — new container + health + Caddy Host switch, then stop previous. Failed health keeps LIVE. Not canary.

Phase 7.5 (done): preview and production mount isolated Docker named volumes; rolling remounts the same env volume without `docker volume rm`. Not size quotas, not host binds, not managed databases.

Phase 7.6 (done): `application_domains`; DNS TXT ownership; Caddy ACME site blocks for verified hostnames; `.localhost` unchanged. Not wildcards, not DNS-01, not GitHub.

Phase 7.7 (done): GitHub OAuth connect/disconnect; application GitHub card saves repo, branch, and environment; HMAC webhooks; delivery state `pending`/`failed`/`queued` so a failed enqueue can be retried once; auto-deploy reuses `TypeDeploy` with commit metadata. Tokens never in JSON. A webhook is registered only for a public `FORGE_WEBHOOK_BASE`. Not GitHub Actions, not a second pipeline, not a tunnel. Sign-in with GitHub uses the same OAuth app (`GET /auth/github`); it matches `github_user_id` and does not take over a password account by name. End-to-end delivery from GitHub.com is unverified without that public URL.

Phase 7.8 (done): `lease_until` and `recovery_count`; worker renews the lease; API and worker sweep expired leases and queued rows whose message was never taken. Early stages re-queue at most twice. Later stages fail closed without replacing the previous live row. Not AWS, not a durable Redis, not HA.

Phase 7.9 and 7.10 (done): personal allowlist, platform hostnames, and project Deploy All. A root `forge.yaml` is the service plan. A Git push of a multi-service repository queues one project deployment for that commit. Private services stay off the public proxy unless `exposure` is `public`. The full write-up is in section 10. This does not deploy any particular repository and does not raise the workspace quota.

Phase 7.11 (done): workspace quota failures name the limit, measured regular-file bytes, and the largest few relative paths. `deploy measurements` logs stage durations. `transferred_bytes` is `unavailable`. Default cap stays 256 MiB. Not build cache, not a larger quota.

Phase 7.12 (done): discovery opens one extra directory when the parent is not a service. A third level is not discovered. Not a build cache.

Phase 7.13 (done): after fetch, `.git` is removed before the workspace quota. The cap is unchanged. Application files stay. Cleanup failure stops the deploy before build. The Git download size is unchanged. Not build caching.

Service-scoped fetch (done as a follow-up to 7.13, not a new phase): a `root_directory` other than `.` is cloned with `--filter=blob:none` and a cone sparse-checkout. Sparse checkout without the filter does not shrink the pack. Root `.` stays a full shallow clone. Git LFS and submodules still fail closed. Per-application memory, CPU, PID, and health-timeout settings default to the previous hardcoded values and reject anything outside the ceiling. The workspace quota is unchanged.

---

## 16. Roadmap Rule

The roadmap describes direction.

It does not authorize implementation.

Knowing that a feature exists in Phase 8 does not authorize implementing it during Phase 2.

The current phase and current increment are always authoritative.
