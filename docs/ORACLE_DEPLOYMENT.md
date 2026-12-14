# Oracle deployment

Forge's Phase 8 target is one Oracle Cloud Infrastructure Ampere A1 VM in the Always Free allowance, running the same API, worker, PostgreSQL, Redis, Docker, Caddy, and Next.js dashboard as local development. This file is the operator guide. Nothing in the repository has created an OCI instance.

`deploy/aws/` remains the earlier package. Do not apply it and call the result Oracle.

## Before you create anything

You need:

- An OCI tenancy whose home region has Ampere A1 capacity. "Out of host capacity" means try another availability domain or wait. Do not upgrade to paid to get around that unless you accept charges.
- A domain you control. `forge.com` in examples is a name, not proof this project owns that zone. Set `FORGE_APPS_DOMAIN` to your zone.
- A GitHub OAuth app whose callback is `https://<your-zone>/forge-api/integrations/github/callback`, and your numeric GitHub user id.
- No paid services. Do not add a NAT Gateway, a load balancer, a managed database, or a second paid volume.

Confirm the live allowance on [Always Free Resources](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm) and in the tenancy Limits page. As checked on 2026-12-13, Always Free Ampere A1 is 2 OCPUs and 12 GB total, block storage is 200 GB combined, object storage is 20 GB, and outbound transfer is 10 TB per month. Oracle's default boot volume is 50 GB; this repository's Terraform asks for 100 GB of that pool. Idle A1 instances can be reclaimed when, over seven days, CPU and network stay under 20 percent and memory stays under 20 percent. A quiet personal PaaS can hit that. This repository does not generate fake load to avoid reclamation.

South Korea North (Chuncheon) is excluded for Always Free A1 in Oracle's current page.

## What stays private

Public ingress is TCP 80 and 443, plus SSH from your IP only. PostgreSQL, Redis, Docker, the API listen address, the worker, and Caddy admin (`:2019`) stay on the host. The Docker socket is not published and is not mounted into application containers.

## Create the VM yourself

The commands and their checks are in [Apply, step by step](#apply-step-by-step).

Use an aarch64 Ubuntu LTS image OCID from that home region. An AMD64 image will not boot on A1. Do not commit `terraform.tfvars` or `*.pem`.

Cloud-init installs Docker. It does not install Forge. The installer opens 80 and 443 in the image's iptables rules; Oracle warns that UFW can stop these images booting.

## Hostnames

The dashboard is served on the zone itself and each application on
`{slug}.zone`. Application names cannot take the zone, and labels such as
`www`, `console`, `api` and `forge` are reserved. The session cookie is
host-only, so applications never receive it. Applications are still the same
site as the dashboard: writes are protected by the origin check, and an
application can set a cookie for the whole zone. Deploy trusted code only.

## DNS

After the instance has a public IPv4:

| Type | Host | Value |
|------|------|--------|
| A | `*` | that IPv4 |
| A | `@` (the zone itself) | that IPv4 |

A wildcard answers `myapp.your-zone` without a new record. Caddy still has to route that name and obtain a certificate. Creating the DNS record is an operator action. This repository does not change DNS.

## Install Forge on the VM

The production layout is the existing processes, supervised by systemd, not three development terminals:

1. Install PostgreSQL and Redis from Ubuntu packages, bound to `127.0.0.1` only.
2. Build `cmd/api` and `cmd/worker` on the VM (`GOARCH=arm64`) or copy those two binaries built for `linux/arm64`.
3. Build the Next.js dashboard with `npm ci` and `npm run build`, then `npm run start` bound to `127.0.0.1:3000`.
4. Run Caddy from `deploy/oci/Caddyfile` with ports 80 and 443 public and admin on `127.0.0.1:2019` only.
5. Put secrets in `/etc/forge/forge.env`, mode `0600`, owned by the service user. Required names include `FORGE_DATABASE_URL`, `FORGE_REDIS_URL`, `FORGE_DATA_KEY_FILE`, `FORGE_PUBLIC_BASE=https://your-zone`, `FORGE_WEBHOOK_BASE=https://your-zone/forge-api`, `FORGE_APPS_DOMAIN`, `FORGE_CONTROL_HOST=your-zone`, `FORGE_GITHUB_CLIENT_ID`, `FORGE_GITHUB_CLIENT_SECRET`, `FORGE_GITHUB_ALLOWED_USER_IDS`, and `FORGE_SETUP_TOKEN` (at least 16 characters). Leave `FORGE_ALLOW_SIGNUP` unset. The setup token is what creates the first owner. Without it, a public empty server refuses signup instead of letting the first visitor claim it. The dashboard talks to the API through loopback, so checking the client IP does not identify that visitor.
6. `deploy/oci/install-forge.sh` builds `linux/arm64` binaries, builds the dashboard, and installs `forge-api.service`, `forge-worker.service`, and `forge-dashboard.service`. It has not been executed on an ARM host. Do not treat `deploy/aws/user-data.sh` as this installer. Review the script before running it.

## First owner and GitHub

Open `https://your-zone` and create the first password account, or sign in with an allowlisted GitHub user. The next password signup is rejected. Connect a repository from the application GitHub card, save the branch, and confirm the card says the webhook was registered. A Git URL alone does not enable push-to-deploy.

## HTTPS

Caddy already requests a certificate per public hostname when `FORGE_APPS_DOMAIN` is set. That path is not a wildcard DNS-01 certificate. Per-host ACME is the mechanism to test first. A wildcard certificate is optional later and is not implemented.

Do not point a release's route at a container that has not passed its health check. That rule already exists in the worker.

## Backups

`pg_dump` the Forge database, and copy `/etc/forge/forge.env` plus the data-key file to a place that is not only this disk. Object Storage's Always Free 20 GB can hold those dumps if you create the bucket yourself. A dump that has never been restored is not a proven backup.

- Test a restore with `sudo sh /opt/forge/deploy/oci/restore-drill.sh`. It loads
  the newest dump into a new database, `forge_restore_check`, prints row counts
  beside the live ones, and refuses to run if that database already exists. It
  never drops anything.
- Treat a dump as secret. Environment values are sealed and need the same
  data-key file, so keep that off this VM too, but rows restored from an older
  install can still be plaintext.
- Dumps are never deleted, so prune old ones by hand.
- The dump holds Forge's database, not data inside application volumes.
- Always Free includes five manual boot-volume backups. Nothing here creates or
  schedules one.

## Memory budget (one A1 VM, 12 GB)

Planning numbers, not measurements of this VM. "Enforced" means the kernel or
Forge refuses to go past it.

| Part | Budget | Basis |
|------|--------|-------|
| Ubuntu, sshd, journald, dockerd | 1.0 GB | estimate |
| PostgreSQL | 0.5 GB | estimate; `shared_buffers` 128 MB and 40 connections are set |
| Redis and Caddy | 0.5 GB | Redis enforced at 256 MB of data; Caddy estimate |
| `forge-api` | 0.5 GB | enforced (`MemoryMax=512M`) |
| `forge-worker` | 1.0 GB | enforced (`MemoryMax=1G`), excludes builds |
| `forge-dashboard` | 0.5 GB | enforced (`MemoryMax=512M`) |
| One build at a time | 3.0 GB, 1.5 CPUs | enforced (`forgebuild.slice`) |
| Application containers | 4.0 GB | enforced by the worker (`FORGE_WORKLOAD_MEMORY_MB=4096`) |
| Headroom | 1.0 GB | plus 2 GB of swap |

- Each app container is capped at 256 MB by default and 2048 MB at most, so
  4 GB is 16 default apps. The worker adds up the limits of running containers
  and refuses a release that would not fit. A release briefly runs beside the
  one it replaces, so it needs room too.
- A build that goes over 3 GB is killed and the deployment fails with that
  reason. The previous release keeps serving.
- The worker unit sets `FORGE_MAX_INFLIGHT_PER_NODE=1`, so one build runs at a
  time. Raising it shares the same 3 GB between builds.
- A build is refused when the disk has under 10 GB free.
- Oracle's idle rule needs CPU, network **and** memory all under 20% over seven
  days. 20% of 12 GB is about 2.4 GB. An idle Forge may sit below that; check
  `free -h` after a day. Do not generate fake load.

The tunables are `Environment=` lines in `forge-worker.service`. The environment
file overrides them.

## What protects the server

| Failure | Prevented or contained by | Recovered by | Reported in |
|---------|---------------------------|--------------|-------------|
| Build uses too much memory or CPU | `forgebuild.slice`, held in place by `forgebuild-hold.service` | deployment fails, old release stays | deployment error |
| Build or clone hangs | 20-minute timeout | same | deployment error |
| Apps do not fit in memory | admission check before `docker run` | stop an app or lower a limit | deployment error |
| Disk fills | 10 GB guard, log rotation, image and cache cleanup | free space | deployment error, worker log |
| Release does not start | readiness check | old release stays | deployment error |
| Reboot or Docker restart | `unless-stopped` on live containers, `live-restore` | automatic | |
| Caddy restart | routes re-applied at worker start and every 30 s | automatic | worker log |
| Worker dies mid-build | lease expires, sweeper re-queues (at most twice) | automatic | deployment status |
| Redis restart | worker reconnects | automatic | worker log |
| A container reaches instance metadata | `block-metadata.sh` drops TCP 80/443 to 169.254.169.254 before Docker starts | | |

Not covered: nothing sends an alert, one VM is one point of failure, and losing
the VM is recovered only from backups you copied elsewhere.

## Apply, step by step

Nothing here has been applied to a tenancy. The server settings were run in an
x86 Ubuntu 24.04 systemd container, not on an ARM VM. Stop at the first check
that fails. "Laptop" blocks are PowerShell; "VM" blocks run in the SSH session.

### 0. `release/oracle` has the fixes

Check, on the laptop:

```powershell
git grep -q forgebuild-hold release/oracle -- deploy/oci/install-forge.sh; $?
git grep -q disable_redirects release/oracle -- internal/proxy/caddy.go; $?
```

Both print `True`.

### 1. Accounts

Create the Oracle account, a budget alert at the smallest amount, and an API key
for `~/.oci/config`. Pick a domain you control. Register a GitHub OAuth app with
callback `https://ZONE/forge-api/integrations/github/callback`. Install
Terraform 1.5 or later.

Check: `terraform version` prints 1.5 or later. The tenancy's Limits page shows
A1 at 2 OCPUs and 12 GB, unused, and no other volume uses the 200 GB pool.

### 2. Plan

Put these in `forge-oci.tfvars` in your home folder, outside the repository:
`confirm_apply = "create-always-free-vm"`, `compartment_ocid`,
`availability_domain`, `image_ocid` (Ubuntu 24.04 **aarch64**, home region),
`ssh_public_key` and `ssh_cidr` (your public IP as `/32`).

```powershell
cd deploy/oci
terraform init
terraform validate
terraform plan "-var-file=$HOME\forge-oci.tfvars" "-out=forge.tfplan"
```

Check: `6 to add, 0 to change, 0 to destroy`; shape `VM.Standard.A1.Flex` with
2 OCPUs and 12 GB; 100 GB boot volume at 10 VPUs; port 22 open to your IP only.
A `boot_volume_gbs` line in your variables file overrides the default of 100.
A boot volume can grow but not shrink.

Cost: 100 GB is inside the 200 GB Always Free block allowance. Oracle's price
list also has a charge per volume performance unit, and the Always Free page
does not say whether the default 10 units are included. A Free Tier account is
not billed without an upgrade. Check cost analysis a day after applying.

### 3. Apply

```powershell
terraform apply forge.tfplan
terraform output public_ip
```

Check: an IPv4 address is printed. "Out of host capacity" means try another
availability domain or wait. Keep the state file, and do not commit it.

### 4. First boot

VM, after `ssh ubuntu@PUBLIC_IP`:

```text
cloud-init status --wait                                      # status: done
uname -m                                                      # aarch64
systemctl is-active docker                                    # active
sudo grep -c '^-A INPUT -j REJECT' /etc/iptables/rules.v4     # 1
```

If the last is not `1`, the installer cannot open 80 and 443; look at the rules
file first. Never run `ufw enable` on this image.

### 5. DNS

Add the two records under [Domain](#domain) (on Cloudflare, "DNS only"). Do this
before installing: Caddy asks Let's Encrypt as soon as the worker starts, and
failed attempts are rate limited.

A free DuckDNS name works: `ZONE` is `NAME.duckdns.org`, you set its IP to the
VM's address on duckdns.org, and every name under it resolves there without
extra records. Keep the DuckDNS token private.

Check: `nslookup ZONE` and `nslookup test.ZONE` return the VM address.

### 6. Copy the code

Laptop, from the repository root. The two `-c` settings stop Windows from
putting CRLF line endings into the shell scripts.

```powershell
git -c core.autocrlf=false -c core.eol=lf archive --format=tar.gz -o forge.tar.gz release/oracle
scp forge.tar.gz ubuntu@PUBLIC_IP:
```

VM:

```text
sudo mkdir -p /opt/forge
sudo tar -xzf forge.tar.gz -C /opt/forge
tr -cd '\r' < /opt/forge/deploy/oci/install-forge.sh | wc -c   # 0
```

### 7. Settings

VM:

```text
sudo install -d -m 0755 /etc/forge
sudo install -m 0600 /opt/forge/deploy/oci/forge.env.example /etc/forge/forge.env
sudo nano /etc/forge/forge.env
```

Fill in the database and Redis URLs (both on `127.0.0.1`),
`FORGE_POSTGRES_PASSWORD`, `FORGE_SETUP_TOKEN` (16 characters or more), the
GitHub client id and secret, and `FORGE_GITHUB_ALLOWED_USER_IDS`. Make sure
these are present too:

```text
FORGE_PUBLIC_BASE=https://ZONE
FORGE_WEBHOOK_BASE=https://ZONE/forge-api
FORGE_APPS_DOMAIN=ZONE
FORGE_CONTROL_HOST=ZONE
FORGE_API_ADDR=127.0.0.1:8080
FORGE_CADDY_ADMIN_BIND=127.0.0.1:2019
FORGE_CADDY_UPSTREAM_HOST=127.0.0.1
FORGE_DASHBOARD_UPSTREAM=127.0.0.1:3000
FORGE_DATA_KEY_FILE=/var/lib/forge/data.key
```

Check, printing names only; every name above appears once:

```text
sudo sed -n 's/^\(FORGE_[A-Z_]*\)=..*/\1/p' /etc/forge/forge.env
```

### 8. Install

VM:

```text
sudo /opt/forge/deploy/oci/install-forge.sh
sudo /opt/forge/deploy/oci/install-forge.sh check
/usr/local/go/bin/go version
```

Check: every unit is `active`, Redis answers `PONG`, the health request
succeeds, Go is `go1.26.12 linux/arm64`, and PostgreSQL, Redis, 8080, 3000 and
2019 listen on loopback only.

Then check the limits, here and again after the reboot in step 9:

```text
cat /sys/fs/cgroup/forgebuild.slice/memory.max           # 3221225472
systemctl is-active forgebuild-hold forge-metadata-block # active, active
sudo iptables -t raw -S PREROUTING | grep -c 169.254      # 4
sudo sshd -T | grep -E '^(passwordauthentication|permitrootlogin)'  # both no
swapon --show                                            # /swapfile 2G
redis-cli config get maxmemory                           # 268435456
/usr/local/bin/node --version                            # v24
```

Upgrading an existing install: run the installer again. It adds
`forgebuild-hold.service`, and the worker gives already-running apps the
`unless-stopped` restart policy when it starts. Apps built earlier keep their
old Node image until they are deployed again.

### 9. Ports, then reboot

Laptop:

```powershell
foreach ($p in 22,80,443,2019,3000,5432,6379,8080) { "$p " + (Test-NetConnection PUBLIC_IP -Port $p -WarningAction SilentlyContinue).TcpTestSucceeded }
```

Check: `True` for 22, 80 and 443 only. Reboot the VM, then run this and step
8's `check` again.

### 10. Certificate

Laptop:

```powershell
$h="ZONE"; $c=[Net.Sockets.TcpClient]::new($h,443); $s=[Net.Security.SslStream]::new($c.GetStream()); $s.AuthenticateAsClient($h); $s.RemoteCertificate.Issuer; $c.Close()
```

Check: the issuer names Let's Encrypt. If not, read
`journalctl -u caddy --since -15min` on the VM.

### 11. First owner

`http://ZONE` redirects to HTTPS. Create the owner through a tunnel, so
it exists before anyone else can reach the sign-up page:

```powershell
ssh -L 3000:127.0.0.1:3000 ubuntu@PUBLIC_IP
```

Open `http://127.0.0.1:3000` and enter `FORGE_SETUP_TOKEN`; the installer does
not print it. Check: a second password signup is refused.

### 12. First deploy

Follow steps 5 to 13 of `docs/OCI_ACCEPTANCE.md`. Open the app at
`https://SLUG.ZONE`: the URL the dashboard shows is built from
`FORGE_PROXY_PUBLIC_BASE` and does not use your zone.

### Undo

`sudo /opt/forge/deploy/oci/install-forge.sh rollback` restores the previous API
and worker binaries without touching the database. `terraform destroy` removes
the VM with its disk and every database on it.

## Domain

Use a zone you control. This repository does not show that `forge.com` belongs to the operator. Set `FORGE_APPS_DOMAIN` to that zone and `FORGE_CONTROL_HOST` to the same zone: the dashboard is served on the zone itself and applications on `{slug}.zone`. DNS, at your DNS host, not in Terraform:

| Type | Host | Value |
|------|------|--------|
| A | `*` | the VM IPv4 |
| A | `@` (the zone itself) | the VM IPv4 |

A wildcard answers new application names. Caddy still has to route each name and obtain a certificate. Per-host ACME is the mechanism to test. A wildcard DNS-01 certificate is not implemented.

## Security notes for this host

- Password signup after the first owner stays closed unless `FORGE_ALLOW_SIGNUP` is set.
- A public origin without `FORGE_SETUP_TOKEN` refuses to create the owner.
- The session cookie is `Secure` when `FORGE_PUBLIC_BASE` is `https://`, `HttpOnly`, and `SameSite=Lax`. It is host-only, so an application subdomain does not receive it.
- The API does not trust `X-Forwarded-For`.
- Generated Caddy config on the VM must keep admin at `127.0.0.1:2019` (`FORGE_CADDY_ADMIN_BIND`). Compose still defaults to `0.0.0.0:2019` inside the container because that port is published only on the host loopback.
- PostgreSQL, Redis, the API, the dashboard, and the Docker socket stay off the OCI security list. The host iptables rules allow 22, 80, and 443.
- The worker user is in the `docker` group. The API user is not. Application containers still share the host kernel with the control plane. That is not strong isolation against hostile build code.
- Daily dumps go to `/var/lib/forge/backups` and are not deleted automatically. Restoring a dump into the live `forge` database is not a drill. Restore into a separate database name.

## Not done

No VM was created from this repo. No public certificate has been issued. No GitHub push has reached a public Forge. The full installer has not run; its server-setting steps ran in an x86 Ubuntu 24.04 container. Nothing ran on ARM64 except Go cross-compilation: the dashboard build, swap, SSH reload and the OCI network rules are unverified. A single VM is not highly available. Trusted, allowlisted repositories only. The acceptance list in `docs/OCI_ACCEPTANCE.md` is BLOCKED.
