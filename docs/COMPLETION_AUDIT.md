# Completion audit

Checkpoint for the Oracle-first personal PaaS. This is an inspection of the repository plus the checks named at the bottom. It is not a claim that Forge is production-ready or that a public site exists.

## Confirmed in this tree

- Go API and worker, PostgreSQL migrations, Redis job lists, Docker build/run, Caddy route updates, health checks, and rolling cutover that keeps the previous live release when the new one fails.
- Dashboard: Next.js 15, project and application pages, GitHub card that calls `PUT /applications/{id}/github`, environment paste, logs, and deploy actions.
- GitHub OAuth, numeric user allowlist, HMAC-SHA256 webhook verification, branch filter, exact commit SHA on the deployment row, and delivery states `pending` / `failed` / `queued` so a failed enqueue can be retried without a second deployment.
- Password signup now creates only the first owner unless `FORGE_ALLOW_SIGNUP` is set. The GitHub allowlist does not open that password route.
- Session cookies are `Secure` when the API terminates TLS or `FORGE_PUBLIC_BASE` starts with `https://`.

## Implemented, not verified end to end

- A GitHub.com push creating a deployment. The webhook URL on a laptop is loopback, and GitHub cannot reach it. No public `FORGE_WEBHOOK_BASE` was exercised.
- Per-hostname Caddy ACME for `https://name.example`. Local Compose publishes Caddy on `127.0.0.1:9080` and `9443`. No public certificate was issued.
- Multi-service webhook fan-out when a later service fails to enqueue. The project function can still return 202, which marks the delivery finished. The stuck deployment uses the existing retry button. A second project release is not created.
- Worker crash recovery and Redis loss. The lease and sweeper exist and have unit tests. A crash of a live worker during fetch or build was not reproduced in this checkpoint.
- ARM64 image compatibility on a real Ampere CPU. The worker now refuses a Dockerfile that pins a foreign platform and refuses a built image whose architecture is not the worker's. That check has not run on an Ampere host.

## Missing for the personal PaaS

- A booted Oracle VM, systemd units that were actually started, and an install that does not use three dev terminals.
- DNS for a zone the operator owns. `forge.com` is not registered by this repository.
- Wildcard DNS-01 certificates.
- A dashboard success screen that only appears after a real public URL is healthy.
- Proven backup restore onto a second database.
- CI that builds `linux/arm64` images. No GitHub Actions workflow was added in this checkpoint.

## Security

- Closed: extra password operators via `POST /auth/signup` after the first user. Default is 403. `FORGE_ALLOW_SIGNUP=1` reopens it on purpose.
- Still true: builds run in Docker on the same host as the control plane. CPU, memory, PID, and filesystem limits are not a sandbox against a hostile Dockerfile. First use should be allowlisted personal repositories only.
- Still true: `GET /webhooks/github/{id}` trust is the HMAC, and an unknown application id returns 200 before the signature check so the route does not reveal which ids exist. That is intentional and is not a bypass of a known binding's signature.
- Still true: Caddy admin, Postgres, and Redis must stay off the public security list. `deploy/oci` does that on paper. It has not been applied.

## Oracle blockers

- No tenancy credentials are in the repo, and none should be added.
- `deploy/oci` refuses to create an instance until `confirm_apply=create-always-free-vm`.
- Ampere capacity is not guaranteed. Idle Always Free VMs can be reclaimed.
- Third-party images without ARM64 fail the worker's architecture check before they replace a live release. That check has not run on A1.
- Phase 8 is in progress. It is not complete.

## Milestone order

1. Production safety — signup closed in this checkpoint. Queue recovery and a real GitHub delivery remain.
2. Deployment plans and the one-click dashboard — existing detect and project deploy stay; a full framework matrix was not added here.
3. Oracle package — Terraform and the operator guide are written and unapplied.
4. Public DNS, HTTPS, and a live webhook — blocked on a VM and a domain.
5. Crash, reboot, and restore drills — not run.

## Verification for the ARM64 and setup-token checkpoint

- `go test ./... -count=1` passed: backup, config, deploy, detect, githubapi, httpapi, observe, proxy, queue, runtime, schedule, secrets, store, tlscert, worker. Postgres, Redis, and Docker were running, and the store, queue, and backup packages did not skip their service tests.
- Skipped tests, with the reason from the test: `TestAcceptanceGitHubTrees` unless `FORGE_ACCEPTANCE=1`; three symlink tests on this Windows host (`TestBuildCacheKeyDoesNotFollowSymlinks`, `TestCheckWorkspaceSizeSkipsSymlinks`, `TestRemoveGitMetadataUnlinksSymlinkWithoutDeletingTarget`, `TestRefuseIncompleteCheckoutSkipsSymlink`).
- `go vet ./...` and `go build ./...` passed.
- `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build` of `./cmd/api` and `./cmd/worker` passed. Those binaries were not executed on an Ampere CPU.
- `docker buildx imagetools inspect` listed `linux/arm64/v8` for `postgres:16-alpine`, `redis:7-alpine`, and `caddy:2-alpine`.
- `go test -race` did not run. This machine's gcc reports `cc1.exe: sorry, unimplemented: 64-bit mode not compiled in`.
- `npx tsc --noEmit` passed. `npx next build` passed. Port 3000 was free, so the build did not interrupt a dev server.
- `FORGE_ACCEPTANCE=1 go test ./internal/runtime -run TestAcceptanceGitHubTrees` passed on this machine's Docker engine, which is not an Ampere CPU.
- Terraform 1.9.8 in Docker: `fmt`, `init -backend=false`, and `validate` succeeded for `deploy/oci`. No `terraform apply`.
- A separate database `forge_restore_drill` was created, loaded from a dump of `forge`, checked for `schema_migrations`, and dropped. The `forge` database was not dropped.
- No worker process was killed mid-build. Sweep and webhook tests passed in-process. A live GitHub.com retry was not performed.
- The login page was not clicked in a browser.

## OCI preflight checkpoint

- `deploy/oci/install-forge.sh` supports `install`, `check`, and `rollback`. It has passed `sh -n` and has not been executed on Ubuntu.
- Host Caddy admin is `127.0.0.1:2019` in `deploy/oci/Caddyfile`. Generated reloads stay there only when `FORGE_CADDY_ADMIN_BIND` is set. Compose still uses `0.0.0.0:2019` inside the container.
- The Ampere smoke procedure is `docs/OCI_ACCEPTANCE.md`. Every step that needs the VM or DNS is BLOCKED.
- No `terraform apply` and no tenancy plan. The earlier Docker `terraform validate` still stands; Terraform files were not changed in this checkpoint.
