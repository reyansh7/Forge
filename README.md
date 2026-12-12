<div align="center">

# Forge

**A self-hosted Platform-as-a-Service, built from first principles.**

`git push` → detect → build → isolate → health check → route → observe

[![CI](https://github.com/reyansh7/Forge/actions/workflows/ci.yml/badge.svg)](https://github.com/reyansh7/Forge/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26.12-00ADD8?logo=go&logoColor=white)
![Next.js](https://img.shields.io/badge/Next.js-15-000000?logo=nextdotjs&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)
![Redis](https://img.shields.io/badge/Redis-7-DC382D?logo=redis&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-runtime-2496ED?logo=docker&logoColor=white)

[Quick start](#quick-start) · [How it works](#how-it-works) · [Features](#features) · [Security](#security-model) · [Docs](#documentation)

</div>

---

Forge is a small alternative to Railway, Render and Heroku that runs on your own
machine. It is a learning project about infrastructure: deployment sagas,
queues, container isolation, reverse proxies and failure recovery.

> **Status:** works locally with Docker Compose. The Oracle Cloud package in
> [`deploy/oci/`](deploy/oci/) has **not** been run on a real server yet, and
> there is no hosted version.

## How it works

```mermaid
flowchart LR
    U([Dashboard · curl · GitHub webhook]) --> API[Go API]
    API --> PG[(PostgreSQL)]
    API --> Q[(Redis queue<br/>per node)]
    Q --> W[Go worker]
    W --> D[Detect and build<br/>Docker]
    D --> R[Run container<br/>with limits]
    R --> H{Healthy?}
    H -- yes --> C[Caddy switches route]
    H -- no --> K[Previous release<br/>keeps serving]
    C --> V([Your app])
    W --> PG
```

PostgreSQL is the source of truth for deployment state. Redis only carries jobs,
so a queued deployment whose job is lost can be retried.

## Features

| | |
|---|---|
| **Deploys** | Push-to-deploy through GitHub OAuth and signed webhooks, rolling cutover, health-gated releases, rollback without a rebuild |
| **Builds** | Your own Dockerfile, or a generated recipe for Node, Python, Go, Rust, Java, .NET, PHP, Ruby, C/C++ and static sites |
| **Projects** | Several applications per project, service links, persistent named volumes, separate preview and production |
| **Routing** | `*.localhost` hostnames, custom domains with DNS ownership checks and automatic certificates |
| **Operations** | Multiple workers with heartbeat and placement, runtime logs, usage sampling, read-only right-sizing suggestions, database backup |

Which combinations have actually been exercised is recorded in the
[compatibility matrix](docs/COMPATIBILITY_MATRIX.md) and the
[completion audit](docs/COMPLETION_AUDIT.md).

**Not included:** a secret vault, live container migration, cron jobs, or CI
pipelines for your apps.

## Quick start

**You need:** [Go 1.26.12](https://go.dev/dl/) (an older Go 1.21+ downloads it by
itself unless `GOTOOLCHAIN=local`), Docker with the daemon running, Node.js 20+,
and `git`.

The commands are PowerShell.

**1. Start the data services and the API**

```powershell
copy .env.example .env
docker compose up -d
go run ./cmd/api
```

**2. Start a worker** (second terminal)

```powershell
go run ./cmd/worker
```

**3. Start the dashboard** (third terminal)

```powershell
cd web
npm ci
npm run dev
```

Open <http://127.0.0.1:3000>. The first visit creates the operator account.
Create a project with the repository URL `forge://hello` (a bundled sample, no
network needed), open its `app` application and press **Deploy**. When the
status is `live`, open the URL shown.

<details>
<summary><b>Do the same with the API</b></summary>

```powershell
curl.exe http://127.0.0.1:8080/health
curl.exe -X POST http://127.0.0.1:8080/auth/bootstrap -H "Content-Type: application/json" -d "{\"username\":\"operator\",\"password\":\"choose-a-long-password\"}"
# Use the returned token. After the first operator exists, use POST /auth/login.
curl.exe -X POST http://127.0.0.1:8080/projects -H "Content-Type: application/json" -H "Authorization: Bearer <token>" -d "{\"name\":\"hello\",\"repository_url\":\"forge://hello\"}"
curl.exe http://127.0.0.1:8080/projects/<project-id>/applications -H "Authorization: Bearer <token>"
curl.exe -X POST http://127.0.0.1:8080/applications/<application-id>/deployments -H "Content-Type: application/json" -H "Authorization: Bearer <token>" -d "{}"
```

</details>

<details>
<summary><b>Run a second worker on the same machine</b></summary>

1. Start the API and the default worker as above (`FORGE_NODE_NAME` defaults to
   `local` and needs no token).
2. Open Observe, or `POST /nodes` with `{"name":"lab2"}`. Copy the join token; it
   is shown once.
3. In another terminal:

```powershell
$env:FORGE_NODE_NAME = "lab2"
$env:FORGE_NODE_TOKEN = "<join-token>"
go run ./cmd/worker
```

The scheduler places the next deploy on a ready node under its in-flight cap. A
stopped worker is marked `dead` after about 45 seconds. To move an app, stop it
and deploy again; containers are not migrated.

</details>

### Default local addresses

| Service | Address |
|---|---|
| Dashboard | `127.0.0.1:3000` |
| API | `127.0.0.1:8080` |
| Apps (HTTP / HTTPS) | `127.0.0.1:9080` / `127.0.0.1:9443` |
| PostgreSQL | `127.0.0.1:15432` |

## Security model

Deployed code is treated as untrusted.

- Services bind to loopback by default.
- App containers get memory, CPU and process limits and dropped capabilities.
  They never get the Docker socket or `--privileged`.
- Environment values are encrypted at rest with AES-GCM.
- Git URLs that resolve to loopback or private addresses are rejected.
- Accessing another owner's resources returns `404`.

Containers share the host kernel, and builds run repository code. **Only deploy
repositories you trust.** Never expose the Caddy admin port (`2019`).

## Repository layout

```text
cmd/        api, worker, backup, forge-cert
internal/   deploy (saga), detect, httpapi, store, runtime, proxy, queue, schedule, ...
web/        Next.js dashboard
deploy/     Caddy, AWS and Oracle Cloud packages
docs/       architecture, roadmap, decisions, runbooks
```

## Development

```powershell
go build ./...
go vet ./...
go test ./... -count=1
```

Database and queue tests need the Compose services and a `FORGE_DATABASE_URL`
whose database name ends in `_test`.

## Documentation

| Read | For |
|---|---|
| [Architecture](docs/ARCHITECTURE.md) | How the pieces fit and why |
| [Roadmap](docs/ROADMAP.md) | What is done and what is next |
| [Decisions](docs/adr/) | Architecture decision records |
| [Disaster recovery](docs/DISASTER_RECOVERY.md) · [Upgrades](docs/UPGRADES.md) | Backups, restore, schema changes |
| [Oracle deployment](docs/ORACLE_DEPLOYMENT.md) | Step-by-step apply guide (not yet run) |
| [Development rules](docs/DEVELOPMENT_RULES.md) · [Agent contract](AGENTS.md) | How changes are made |
