# 0004: Run tenant workloads on k3s

Status: **Proposed** (2026-12-12). Nothing here is implemented. The plan is in
`docs/DEPLOY_PLAN.md`, where this record is called "ADR-001".

## Context

`docs/ROADMAP.md` section 11 already targets Oracle Always Free: one A1 VM
running the API, worker, PostgreSQL, Redis, Docker, Caddy and the dashboard,
and it says "No Kubernetes". `deploy/oci/` and `docs/ORACLE_DEPLOYMENT.md`
implement that design. It has never been applied. The new plan was written
against `origin/main` (`c03e899`), which is older than that work.

So this decision replaces an unapplied package. It does not only extend the
AWS one.

## Owner decisions (2026-12-13)

- Apply `deploy/oci/` first, k3s afterwards. M1 has not started. This record
  stays Proposed until it does.
- M1 branches from `main`, after the owner reviews and merges 7.18.
- The keep, defer and drop table and the node-wide PID ceiling are accepted.
- `client-go` is approved for M4, still subject to a clean `govulncheck`.
- BuildKit gets a per-pod AppArmor profile before any node-wide change.

## Kubernetes terms used here

- **Pod**: one or more containers sharing a network address; the unit that runs.
- **Deployment**: keeps a chosen number of identical pods running and replaces dead ones.
- **Service**: a stable name and virtual IP in front of pods, whose own IPs change.
- **Ingress**: a rule "this hostname goes to that Service", read by Traefik.
- **Namespace**: a named scope for objects, and the unit permissions and network rules attach to.
- **NetworkPolicy**: a firewall rule selecting pods. Traffic is open until a policy selects a pod.
- **ReplicaSet**: the object a Deployment creates to hold one version of its pods.
- **StatefulSet**: like a Deployment, but each pod keeps a fixed name and its own disk; used for databases.
- **PVC** (PersistentVolumeClaim): a pod's request for a disk that outlives the pod.
- **ClusterIP**: the virtual address of a Service, reachable from inside the cluster.
- **Readiness probe**: a repeated check; a pod that fails it gets no traffic.
- **kubelet**: the agent on each node that starts pods and enforces their limits.

## Decision (proposed)

Add `FORGE_RUNTIME=docker|k8s`, default `docker`. In `k8s` mode, tenant
workloads run on single-node k3s, BuildKit builds, an in-cluster registry
stores images and Traefik plus cert-manager serve HTTPS. Compose mode keeps
working and keeps its tests.

## Where the plan and the code disagree

1. **One Deployment per application.** The code runs one container per Forge
   *deployment* and controls cutover itself (health, route switch, stop the
   old one, multi-service compensation). A native rolling update would switch
   traffic on its own and hide that. Proposal: one Deployment and Service per
   Forge deployment; cutover moves the Ingress to the new Service. Rollback
   scales the previous one up, or recreates it from its image digest.
2. **Container names cannot carry a namespace.** `Stop`, `Logs`, `Inspect`,
   `Running` take only a name, and `validateContainerName` rejects `/`.
   Proposal: an opaque workload reference, `<namespace>.<name>` in k8s mode.
3. **The dashboard rewrite is fixed at `http://127.0.0.1:8080`**
   (`web/next.config.*`). A dashboard pod cannot reach an API pod that way.
   It must become a build-time setting in M5.
4. **Caddy strips the Forge session cookie before proxying to apps**
   (`writeAppProxy`). Traefik's built-in header middleware cannot remove one
   cookie. Proposal for k8s mode: apps only on their own hostnames (no
   `/d/{id}` path routes), and a `__Host-` prefixed session cookie over HTTPS
   so a sibling subdomain cannot overwrite it. Needs a test before M6.
5. **Service links** inject public `{slug}.localhost` URLs. In k8s mode they
   should use the in-namespace Service name.
6. **Usage telemetry and right-sizing** (7.17, 7.18) read `docker stats`. The
   plan does not mention them.

## Corrections to the plan

### Interfaces (M4)

Call sites that are tied to Docker today:

| Caller | Uses |
|---|---|
| `cmd/api/main.go:135,136,166` | `HostDocker` as runtime and compensation `Stop`; `proxy.Caddy` |
| `cmd/worker/main.go:104,121-123,187` | usage sampler, builder, runner, `proxy.Caddy`, compensation `Stop` |
| `internal/deploy/saga.go:300-333` | `Run`, `RunLimited`, `EnsureNetwork`, `RunJoined`, `RunJoinedLimited` |
| `internal/deploy/saga.go:209,219` | `Inspect`, `Stop` |
| `internal/deploy/deploy.go:284-341` | `Instance.HostPort`, `Inspect`, `Logs`, `Stop`, health on a host port |
| `internal/runtime/health.go:50` | `http://127.0.0.1:{port}` |
| `internal/deploy/buildcache.go:77-115`, `deploy.go:940` | `Build`, `ImageID`, `Tag`, `ImageBytes` |
| `internal/httpapi/applications.go`, `deployments.go`, `observe.go` | `Logs`, `FollowLogs`, `Stop`, `Running` |
| `internal/httpapi/volumes.go:195` | `RemoveVolume` |
| `internal/usage/sampler.go:116,150` | `ListLabelled`, `Stats` |
| `internal/proxy/caddy.go:202-256` | upstream is `host:HostPort`; rows without a host port are skipped |
| `internal/store` | `host_port` column; node `advertise_host` |

Proposed changes, before any adapter:

1. Replace the four `Run*` variants with one `Run(ctx, RunSpec)`. `RunSpec`
   carries name, project, application and deployment IDs, image, env, port,
   volumes, limits, network alias and health path.
2. `Instance` returns a `Ref` and an `Endpoint{Host, Port}`. Docker returns
   `127.0.0.1` and the host port; k8s returns the Service name.
3. Health becomes a runner operation, `WaitHealthy(ctx, ref, spec)`. Docker
   keeps the HTTP poll; k8s waits on the readiness probe. This also lets a
   worker outside the cluster check health during M4.
4. `proxy.Router.Apply(ctx, live)` stays. The k8s router reconciles Ingress
   objects to that list.
5. `Builder.Build` stays. `ImageID`, `Tag` and `ImageBytes` are implemented
   against the registry HTTP API.
6. One constructor, chosen by `FORGE_RUNTIME`, used by both `cmd/` programs.

### PID limits (M4)

Kubernetes has no per-pod PID limit in the pod spec. It is the kubelet's
`podPidsLimit` (`--pod-max-pids`), set per node. Proposal: k3s
`--kubelet-arg=pod-max-pids=1024` (Forge's `MaxPids`). It applies to every
pod. The per-app `pids_limit` is **not enforced** in k8s mode, where the
default today is 256. The dashboard must say so.

### Non-root (M4, M6)

Generated Dockerfiles and `testdata/hello` set no `USER`. Proposal: Forge sets
`runAsUser` and `runAsGroup` 10001, `runAsNonRoot`, drops all capabilities and
disallows privilege escalation on every tenant pod. Packs are changed so their
files are readable by that user. A user Dockerfile that needs root fails with
a message saying why. Read-only root filesystem is per pack, only where a test
proves it. Every pack claimed as supported gets a real run as that user.

### Registry and builder networking (M3, M4)

- Images are named `registry.forge-registry.svc.cluster.local:5000/...`.
  BuildKit resolves that through cluster DNS. The node does not use cluster
  DNS, so `registries.yaml` mirrors the name to the Service's fixed ClusterIP
  over `http://`, with a username and password.
- The registry requires a username and password. This keeps out tenant apps
  and other non-build traffic. It does **not** protect one app's images from a
  hostile build: basic auth shows no per-repository permissions (not stated
  either way in the Distribution docs, so treat every login as able to push
  everywhere), and a build step may be able to read the credential from the
  daemon (see below). Deploying by digest means a retag cannot change what is
  already chosen to run. The real boundary is the allowlist of trusted
  repositories. M3 tests what a build step can actually reach.
- During M4 the worker is outside the cluster and reaches BuildKit with
  `buildctl --addr kube-pod://...` through the SSH-tunnelled API, so BuildKit
  opens no TCP port. That helper is not mentioned in BuildKit's README and
  must be proven in M3.

### Rootless BuildKit is weaker than the plan says

BuildKit's rootless guide asks for unconfined seccomp **and** AppArmor, uses
`--oci-worker-no-process-sandbox` on Kubernetes, and on Ubuntu 24.04 needs
`kernel.apparmor_restrict_unprivileged_userns=0` on the node. That sysctl
loosens a protection for the whole host, not only for BuildKit. The guide also
says that with no process sandbox, build containers can `kill` (and potentially
`ptrace`, depending on seccomp) any process in the daemon container, and it
discourages the flag. So builds stay limited to trusted, allowlisted
repositories, as section 11 already requires.

### AppArmor: per-pod profile first (M3 experiment)

Ubuntu 24.04 lets an unprivileged program create a user namespace only if its
AppArmor profile has the `userns` rule. BuildKit's guide turns the restriction
off for the whole node and names no profile. Try this first:

1. Load on the node with `apparmor_parser`, from a file in `/etc/apparmor.d/`:

   ```text
   abi <abi/4.0>,
   include <tunables/global>
   profile forge-buildkit flags=(default_allow) {
     userns,
   }
   ```

2. Set `securityContext.appArmorProfile` on the BuildKit pod to
   `type: Localhost`, `localhostProfile: forge-buildkit` (stable since
   Kubernetes 1.31).
3. Keep `kernel.apparmor_restrict_unprivileged_userns=1`.

Pass: the M3 test image builds, and another unprivileged pod still cannot
create a user namespace. `default_allow` leaves BuildKit unconfined, as the
guide already asks; the gain is that the rest of the node keeps the
restriction. If it fails, record the error and ask the owner before changing
the sysctl. This has not been run.

### Backups (M5)

`cmd/backup` writes a local file with `pg_dump`, falls back to
`docker compose exec`, has a 2 minute timeout and no upload.
`deploy/oci/backup-forge.sh` also keeps the file on the VM. M5 adds an upload
to object storage and puts `pg_dump` in the image. The upload method (signed
URL, or the S3-compatible API and its dependency) is decided then.

### Webhook and public URLs (M5)

No conflict: the route is `POST /webhooks/github/{id}`, and
`https://console.<domain>/forge-api` reaches it through the dashboard rewrite.
`FORGE_WEBHOOK_BASE` should include `/forge-api`. A real GitHub delivery has
never been tested.

### Tenant egress (M4)

Default-deny ingress and egress in each project namespace, then allow: DNS,
pods in the same namespace, ingress from Traefik, and egress to
`0.0.0.0/0` except `169.254.0.0/16`, the pod and service ranges, the VCN range
and the node's own addresses. Build pods get the same, plus the registry. The
acceptance test must try the metadata address, the Kubernetes API, PostgreSQL,
Redis and another project from inside a tenant pod and a build step, and see
each fail. k3s ships a NetworkPolicy controller; whether it blocks traffic to
the node's own addresses must be measured, with a host firewall rule as the
fallback.

### Secrets

Tenant env values become Kubernetes Secrets. k3s does not encrypt them at rest
unless started with `--secrets-encryption`, so M1 passes that flag.

## Existing features in k8s mode (accepted 2026-12-13)

| Feature | Decision | Note |
|---|---|---|
| Multi-service Deploy All and compensation | Keep | Works with one Deployment per Forge deployment |
| Service links | Keep | Switch to in-cluster names |
| Per-project network | Keep | Namespace plus allow-same-namespace |
| Named volumes | Keep | PVC on local-path: one node, size not enforced; preview and production stay separate |
| Preview environments | Keep | `<slug>-preview` hostname |
| Stop, rollback | Keep | Required by M6 |
| Build cache | Keep | Through the registry API |
| Runtime logs and live follow | Keep | Pod logs |
| Custom domains | Defer | Not in M6 |
| Multi-node placement | Defer | One node; refuse a second in k8s mode |
| `/d/{id}` path URLs | Drop in k8s mode | See disagreement 4 |
| Usage telemetry and right-sizing | Defer | Needs metrics-server; UI shows "not available in k8s mode" |

## Alternatives

- **Apply the existing `deploy/oci/` package first, then move to k3s.** Gets
  the first public push much sooner with little new code, and proves DNS, TLS
  and webhooks before the runtime changes. Costs: a second migration later.
  **The owner chose this** on 2026-12-13.
- **k3s straight away (the plan).** One cloud setup, more to learn at once,
  several weeks of M4 before anything is public.
- **Kaniko instead of BuildKit.** Rejected in the plan: the original is
  archived.

## Consequences

- Two runtime implementations to test and keep in step.
- The control plane, builds and tenant apps share one 2 OCPU, 12 GB node.
- Some Docker-mode limits and features are weaker or missing in k8s mode, as
  listed above.
- `client-go` becomes a new production dependency. It is large; it is approved
  for M4 and needs a clean `govulncheck` then.
- `docs/ARCHITECTURE.md` is updated when this is accepted.

## Verified

Checked 2026-12-12: Oracle Always Free (2 OCPU, 12 GB, 200 GB block, 20 GB
object, 10 TB egress, idle reclaim rule); Kubernetes PID limiting; k3s private
registry, network policy controller and secrets encryption; BuildKit rootless
guide. Not checked: cert-manager behaviour, Let's Encrypt limits, GitHub
Packages terms. Nothing was run on a cluster.

Checked 2026-12-13: the same Oracle A1 limit and idle rule (all of CPU,
network and memory under 20% for seven days); Oracle's UFW warning; the
Kubernetes AppArmor fields; Ubuntu's `userns` profile rule.
