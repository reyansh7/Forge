# Forge

Self-hosted Platform-as-a-Service. See `AGENTS.md` and `docs/` for architecture, roadmap, and development rules.

## Current status (Phase 7 in progress — 7.1–7.7)

Local PaaS workflow on one machine (or a second worker process), with operator identity:

```text
Dashboard / curl → Go API (session required) → PostgreSQL (users, projects, applications, settings, env, links, volumes, deployments, nodes, audit)
                         → scheduler → Redis LIST forge:jobs:{node_id} → that worker
                                      → detect / docker build / docker run (+ env, named volumes per environment, cap-drop)
                                      → health check → Caddy → /d/{id}/, {slug}.localhost, {slug}-preview.localhost
```

- PostgreSQL, Redis, and Caddy via Docker Compose, bound to `127.0.0.1`
- Postgres host port **15432** (avoids a Windows Postgres on 5432)
- Go API on `127.0.0.1:8080` (HTTP by default; optional TLS via `cmd/forge-cert`)
- Caddy apps: HTTP `127.0.0.1:9080`, HTTPS `127.0.0.1:9443` (Caddy local CA)
- Go worker consumes `example` and `deploy` jobs
- Next.js dashboard on `127.0.0.1:3000` (proxies `/forge-api` to the API)

A project groups applications and belongs to the operator who created it. Each application has its own git URL, env vars, settings (`root_directory`, `health_path`, optional `.localhost` slug), and up to two live environments (`production` and `preview`). Creating a project also creates a default application named `app`.

Phase 6 adds worker registration, heartbeat, placement (`internal/schedule`), and per-node queues. Phase 7.1 adds same-project **service links**. Phase 7.2 adds **persistent named volumes** (Docker volumes, not host binds). Phase 7.3 adds **preview vs production** (`{slug}-preview.localhost`, isolated LIVE rows). Phase 7.4 adds **rolling deploy** (new container beside LIVE, Caddy switch after health). Phase 7.5 mounts those volumes on preview under a distinct Docker name and keeps them across rolling cutover. Phase 7.6 adds **custom domains** (DNS TXT ownership, Caddy ACME). Phase 7.7 adds **GitHub OAuth + webhooks + auto deploy** (same TypeDeploy pipeline; tokens never reach the dashboard). Phase 5 already had opt-in API TLS, Caddy HTTPS on loopback, AES-GCM env-at-rest, quotas, deploy rate limits, and `go run ./cmd/backup`. See `docs/DISASTER_RECOVERY.md` and `docs/UPGRADES.md`. It does **not** include a secret vault, live container migration, cron, or GitHub Actions. Name the next Phase 7 increment when you want it.

Redis jobs are still transient. Deployment *status* is in PostgreSQL. A queued row whose job Redis dropped can be re-queued (`POST /deployments/{id}/retry`); the worker runs only the job id stored on that row.

### Prerequisites

- [Go 1.26.12](https://go.dev/dl/) on `PATH` (an older Go 1.21+ downloads it by itself unless `GOTOOLCHAIN=local`)
- Docker Desktop (daemon running)
- Node.js 20+ for the dashboard
- `git` on `PATH` if you deploy an `https://` repository

### Run

```powershell
copy .env.example .env
docker compose up -d
$env:Path = "C:\Program Files\Go\bin;" + $env:Path
go test ./...
go run ./cmd/api
```

Another terminal:

```powershell
$env:Path = "C:\Program Files\Go\bin;" + $env:Path
go run ./cmd/worker
```

Dashboard (optional):

```powershell
cd web
npm install
npm run dev
```

Open `http://127.0.0.1:3000`. First visit creates the operator (`/login`). Then create a project (`forge://hello`), open the default application, then Deploy. When status is `live`, open the `public_url`.

```powershell
curl.exe http://127.0.0.1:8080/health
curl.exe -X POST http://127.0.0.1:8080/auth/bootstrap -H "Content-Type: application/json" -d "{\"username\":\"operator\",\"password\":\"choose-a-long-password\"}"
# Use the returned token (or skip bootstrap and POST /auth/login after the first operator exists):
curl.exe -X POST http://127.0.0.1:8080/projects -H "Content-Type: application/json" -H "Authorization: Bearer <token>" -d "{\"name\":\"hello\",\"repository_url\":\"forge://hello\"}"
curl.exe http://127.0.0.1:8080/projects/<project-id>/applications -H "Authorization: Bearer <token>"
curl.exe -X POST http://127.0.0.1:8080/applications/<application-id>/deployments -H "Content-Type: application/json" -H "Authorization: Bearer <token>" -d "{}"
```

`forge://hello` copies the bundled sample in `internal/runtime/testdata/hello` (not a network fetch). `https://` remotes are cloned with git; loopback/private resolved hosts are rejected.

### Two workers on this machine (Phase 6 lab)

1. Start API and the default worker as above (`FORGE_NODE_NAME` defaults to `local`; no token).
2. Open Observe or `POST /nodes` with `{"name":"lab2"}`. Copy the join token once.
3. In a third terminal:

```powershell
$env:Path = "C:\Program Files\Go\bin;" + $env:Path
$env:FORGE_NODE_NAME = "lab2"
$env:FORGE_NODE_TOKEN = "<join-token>"
go run ./cmd/worker
```

The scheduler places the next deploy on a ready node under the inflight cap. Killing one worker marks it `dead` after ~45s; PostgreSQL stays. Move work with Stop, then Deploy — not live migrate. Do not publish Caddy admin (`:2019`) on the LAN.
