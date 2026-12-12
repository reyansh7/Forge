# Forge: first git push deploy on k3s

> Saved from the owner's plan on 2026-12-12, reformatted with a few sentences
> trimmed; it is not a verbatim copy. It was written against `origin/main`
> at `c03e899` (22 November) and does not know about later local work. Where it
> disagrees with the code, see `docs/adr/0004-run-tenant-workloads-on-k3s.md`.
> The plan calls that record "ADR-001"; 0001 was already taken.

Milestone plan. Free-tier limits checked on Dec 12, 2026.

## Where Forge stands today

Forge already does git push to deploy, but only on one machine with Docker. Increment 7.7 (GitHub OAuth, signed webhooks, auto deploy) is done, and so are rolling cutover, health-gated releases, image rollback, custom domains with ACME, and multi-node workers. The roadmap marks Phase 8 (cloud) as the next big step, and `docs/AWS.md` holds an unapplied single-EC2 package that deliberately says "no Kubernetes".

So the first milestone is not "make git push work". It is: a push to GitHub builds and serves the app on a public HTTPS URL, from your own k3s cluster, at zero cost. That changes three things in the code (the runtime, the builder and the proxy move to Kubernetes) and adds the whole cloud and cluster layer around it. Because this reverses the "no Kubernetes" line in `docs/AWS.md` and `docs/ARCHITECTURE.md`, write it down first as ADR-001 "Run tenant workloads on k3s". That also settles the open question about an ADR template.

## The stack for the first deploy

| Layer | Choice | Why |
|---|---|---|
| Where k3s runs | Oracle Cloud Always Free, one Ampere A1 VM (2 OCPU, 12 GB RAM), Ubuntu 24.04 arm64, home region Mumbai or Hyderabad | The only free tier with enough memory for k3s plus image builds. AWS free instances have 1 GB, and Forge's own AWS doc says builds run out of memory there. |
| Disk | 50 GB boot volume plus a 150 GB block volume for images, the registry and volumes | Uses the whole 200 GB Always Free block storage allowance. |
| Kubernetes | k3s, single server node, default embedded datastore | Small, arm64 builds are official, ships Traefik, local-path storage and network policy out of the box. |
| Git hosting and webhooks | GitHub, reusing Forge's 7.7 OAuth app and HMAC-checked webhooks | Already built and tested. Only the callback and webhook base URL change. |
| Image builds | BuildKit, rootless, running as a Deployment in a `forge-build` namespace; the worker drives it with `buildctl` | Google archived Kaniko in June 2025 and Chainguard's fork is maintenance only. Rootless BuildKit needs an unconfined seccomp profile but not a privileged pod, so it stays inside Forge's "no privileged, no Docker socket" rule. Builds are native arm64 on the A1. |
| Image registry | CNCF Distribution (`registry:2`) inside the cluster on the block volume, reachable only from the node; k3s pulls through `registries.yaml` | No external quota, and tenant images never leave your machine, which fits the data-sovereign direction. GitHub's container registry stays an option for Forge's own public images. |
| Ingress and TLS | Traefik (bundled with k3s) plus cert-manager, Let's Encrypt HTTP-01, staging issuer first | The standard Kubernetes pattern. Forge writes an Ingress per app instead of calling the Caddy admin API. |
| DNS | A domain you control, DNS on Cloudflare's free plan; records `console.<domain>` and `*.apps.<domain>` pointing at the VM | One wildcard record covers every app hostname. |
| First database | Forge's control-plane PostgreSQL 16 as a StatefulSet on local-path storage, Redis as a Deployment | Same roles as today, now in the cluster. Oracle's free Autonomous Database is Oracle Database, not PostgreSQL, so it doesn't fit. |
| Backups | Forge's `cmd/backup` as a nightly CronJob, uploaded to OCI Object Storage | Always Free includes 20 GB of object storage. |
| Cluster access | `kubectl` over an SSH tunnel; only ports 80 and 443 open to the internet, SSH only from your IP | The Kubernetes API (6443), Postgres, Redis and the registry are never public. |

Memory budget for 12 GB in k3s mode. These are estimates, none measured:

| Part | Budget |
|------|--------|
| Ubuntu, k3s server, containerd, CoreDNS, local-path | 1.8 GB |
| Traefik and cert-manager | 0.4 GB |
| PostgreSQL, Redis and the registry | 1.0 GB |
| Forge API, worker and dashboard | 1.5 GB |
| One BuildKit build (hard pod limit) | 3.0 GB |
| Tenant apps | 4.3 GB |

That is about 17 apps at the 256 MB default. Measure with `kubectl top` once it
runs and adjust. The budget for the Docker mode on the same VM is in
`docs/ORACLE_DEPLOYMENT.md`.

## Free-tier facts this plan rests on

Checked on the providers' own pages. Free tiers change, so check again before you sign up.

- Oracle Ampere A1 was halved on June 15, 2026. It is now 2 OCPU and 12 GB in total (1,500 OCPU hours and 9,000 GB hours a month), down from 4 OCPU and 24 GB. (Re-checked 2026-12-13: Oracle's page confirms the current figures; it gives no date for the change.)
- Oracle block storage: 200 GB total for boot and block volumes, home region only, five backups.
- Oracle network: 10 TB a month outbound, one flexible load balancer and one network load balancer (not needed here).
- Oracle idle rule: Oracle may reclaim an Always Free VM if, over 7 days, its 95th-percentile CPU, network and memory use are all under 20%.
- Oracle object storage: 20 GB once the trial credits end.
- GitHub Packages: container registry storage and bandwidth are "currently free", with a month's notice before any change; public packages are free.
- Let's Encrypt: 50 certificates per registered domain every 7 days, and only 5 duplicate certificates per 7 days. Use the staging environment while testing.

## Milestones

Each milestone ends in something you can show working. Do them in order.

### M0. Decide and prepare

- Write ADR-001 (k3s runtime) and update the Phase 8 section of `docs/ROADMAP.md` from AWS to Oracle plus k3s. Keep the Docker Compose path as a supported mode.
- Pick the domain and move its DNS to Cloudflare.
- Create the Oracle Cloud account yourself and set a budget alert at the smallest amount. Create only Always Free shapes.

Done when: the ADR is merged, the domain resolves through Cloudflare, and the Oracle account shows only Always Free resources.

### M1. Cluster up

- Create the A1 VM (2 OCPU, 12 GB) and attach the 150 GB block volume. If Oracle says it is out of capacity, try another availability domain or try again later.
- Ingress rules: 80 and 443 from anywhere, 22 from your IP only. Ubuntu images on OCI also ship host firewall rules, so open 80 and 443 there too.
- Install k3s. Point local-path storage and containerd's image store at the block volume.
- Write it as code from the start (cloud-init plus OpenTofu or Terraform with the OCI provider), next to `deploy/aws/`, so the cluster can be rebuilt in one command.

Done when: `kubectl get nodes` shows the node Ready from your laptop through the SSH tunnel, and a port scan from outside shows only 22, 80 and 443.

### M2. Ingress and TLS

- Install cert-manager. Create two ClusterIssuers, Let's Encrypt staging and production, both HTTP-01 through Traefik.
- Deploy a throwaway hello Deployment, Service and Ingress at `hello.apps.<domain>`.

Done when: `https://hello.apps.<domain>` loads with a valid production certificate, and deleting the Ingress removes the route.

### M3. Registry and builder

- Run `registry:2` with a persistent volume, reachable only on the node. Add it to k3s `registries.yaml`.
- Run rootless BuildKit as a Deployment with CPU and memory limits and one build at a time.
- By hand, build `internal/runtime/testdata/hello` with `buildctl`, push it to the registry and run it as a pod.

Done when: that image builds on the cluster, lands in the in-cluster registry, and a pod pulls and serves it.

### M4. Kubernetes adapters in Forge (the main code work)

Forge already has the seams for this: the `runtime.Builder` and `runtime.Runner` interfaces and the `proxy` package. Add a second implementation of each, chosen by `FORGE_RUNTIME=docker|k8s`, so local Compose keeps working.

- Builder: send the build context to BuildKit, tag `registry/<project>/<app>:<deployment-id>`, return the build log. Keep the content-addressed reuse from 7.14.
- Runner: one namespace per project; a Deployment and Service per application; CPU, memory and PID limits from `cpu_millis`, `memory_mb` and `pids_limit`; non-root, read-only root filesystem where the pack allows, no service account token. Logs reads pod logs, Inspect reads pod status, Stop scales to zero.
- Health and rolling cutover: a readiness probe on `health_path`, plus Forge's existing health check before switching traffic. A failed release leaves the old ReplicaSet serving. Rollback re-points to the previous image tag without rebuilding.
- Proxy: write an Ingress with the cert-manager annotation for each live app; keep preview hostnames (`<slug>-preview`).
- Isolation: a NetworkPolicy per project namespace so projects can't reach each other or the control plane; the worker's service account has rights only in tenant namespaces.
- Tests: unit tests against the Kubernetes fake client, and one acceptance test against the real cluster.

Done when: `go test ./...` passes in both modes, and deploying `forge://hello` from the dashboard with `FORGE_RUNTIME=k8s` goes live on the cluster.

### M5. Control plane on the cluster

- Build images for the API, worker and dashboard. Run them as Deployments in a `forge-system` namespace, with Postgres as a StatefulSet and Redis beside it.
- Put `FORGE_*` settings and the env-encryption key in Kubernetes Secrets, never in git.
- Ingress for `console.<domain>`. Update the GitHub OAuth callback and `FORGE_WEBHOOK_BASE` to that host. Set `FORGE_GITHUB_ALLOWED_USER_IDS` to your numeric GitHub id.
- Nightly backup CronJob to object storage.

Done when: you can sign in at `https://console.<domain>` with your GitHub account, and another account is refused.

### M6. First git push to deploy (definition of done)

Use a small real repo, such as a FastAPI or Next.js app. The milestone is done when every line below holds:

1. Connect the repo and branch to an app with slug `myapp` from the dashboard.
2. `git push` to that branch. GitHub shows the webhook delivered with a 2xx response.
3. The deployment moves through queued, building and live without manual steps.
4. The image was built on the cluster by BuildKit, stored in the in-cluster registry, and runs as a non-root Deployment with limits in the project's namespace.
5. `https://myapp.apps.<domain>` serves the new commit with a valid Let's Encrypt certificate.
6. A commit that fails its health check never takes traffic, and the previous release keeps serving.
7. A push to another branch does not deploy, and a redelivered webhook does not start a second release.
8. Rollback from the dashboard returns to the previous release without a rebuild.
9. From outside, only 22 (your IP), 80 and 443 answer. 6443, Postgres, Redis and the registry don't.
10. The cluster can be rebuilt from the repo's code and runbook, and a backup restores into a separate database name.
11. Oracle billing shows zero spend and only Always Free resources.

For the resume: record a 60-second screen capture of steps 2 to 6, and add an architecture diagram and the ADR to the README.

## After the first deploy

In rough order, each its own milestone:

- Databases for apps: PostgreSQL per app with an operator such as CloudNativePG, linked through Forge's existing service links.
- Preview environments per pull request, torn down on merge.
- ML agent workloads: CPU-only (no free GPU here), with model files on volumes and stricter memory limits.
- Cost autopilot: collect usage with metrics-server, recommend and then apply right-sized limits.
- Wildcard certificate through DNS-01 with a Cloudflare API token, to stay far from Let's Encrypt limits.
- Chaos and self-healing: kill pods and the worker on purpose and show Forge's recovery sweep at work.

## Risks to watch

- Free tiers change without notice. Keeping the cluster as code means moving providers is a rebuild, not a rewrite.
- A1 capacity. Creating the VM can fail in busy regions. Retry or switch availability domain.
- arm64. Most base images support it, but some user repos pin amd64-only images. Detection should report that before the build.
- Memory pressure. Builds are the largest spike. Keep BuildKit to one build at a time with a hard memory limit.
- Let's Encrypt limits. Use the staging issuer until M6, and never wipe cert-manager's secrets on redeploy.
- Single node. One VM is one failure domain. That's acceptable for the first deploy and is what Phase 9 addresses.

## Sources

Checked on December 12, 2026: Oracle "Always Free Resources"; InfoQ's July 2026 report on the Oracle free tier cut; GitHub Docs "How use of GitHub Packages is measured"; Let's Encrypt "Rate Limits"; the k3s installation requirements page; Chainguard's June 2025 post on forking Kaniko.
