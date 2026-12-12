# Oracle deployment

Forge's Phase 8 target is one Oracle Cloud Infrastructure Ampere A1 VM in the Always Free allowance, running the same API, worker, PostgreSQL, Redis, Docker, Caddy, and Next.js dashboard as local development. This file is the operator guide. Nothing in the repository has created an OCI instance.

`deploy/aws/` remains the earlier package. Do not apply it and call the result Oracle.

## Before you create anything

You need:

- An OCI tenancy whose home region has Ampere A1 capacity. "Out of host capacity" means try another availability domain or wait. Do not upgrade to paid to get around that unless you accept charges.
- A domain you control. `forge.com` in examples is a name, not proof this project owns that zone. Set `FORGE_APPS_DOMAIN` to your zone.
- A GitHub OAuth app whose callback is `https://console.<your-zone>/forge-api/integrations/github/callback`, and your numeric GitHub user id.
- No paid services. Do not add a NAT Gateway, a load balancer, a managed database, or a second paid volume.

Confirm the live allowance on [Always Free Resources](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm) and in the tenancy Limits page. As checked on 2026-12-13, Always Free Ampere A1 is 2 OCPUs and 12 GB total, block storage is 200 GB combined, object storage is 20 GB, and outbound transfer is 10 TB per month. The default boot volume is 50 GB of that block pool. Idle A1 instances can be reclaimed when, over seven days, CPU and network stay under 20 percent and memory stays under 20 percent. A quiet personal PaaS can hit that. This repository does not generate fake load to avoid reclamation.

South Korea North (Chuncheon) is excluded for Always Free A1 in Oracle's current page.

## What stays private

Public ingress is TCP 80 and 443, plus SSH from your IP only. PostgreSQL, Redis, Docker, the API listen address, the worker, and Caddy admin (`:2019`) stay on the host. The Docker socket is not published and is not mounted into application containers.

## Create the VM yourself

From `deploy/oci/`, after `terraform init` and a review of `terraform plan`:

```text
terraform apply -var confirm_apply=create-always-free-vm -var compartment_ocid=... -var availability_domain=... -var image_ocid=... -var ssh_public_key=... -var ssh_cidr=YOUR.IP.IP.IP/32
```

Use an aarch64 Ubuntu LTS image OCID from that home region. An AMD64 image will not boot on A1. Do not commit `terraform.tfvars` or `*.pem`.

Cloud-init installs Docker. It does not install Forge. The installer opens 80 and 443 in the image's iptables rules; Oracle warns that UFW can stop these images booting.

## DNS

After the instance has a public IPv4:

| Type | Host | Value |
|------|------|--------|
| A | `*` | that IPv4 |
| A | `console` | that IPv4 |

A wildcard answers `myapp.your-zone` without a new record. Caddy still has to route that name and obtain a certificate. Creating the DNS record is an operator action. This repository does not change DNS.

## Install Forge on the VM

The production layout is the existing processes, supervised by systemd, not three development terminals:

1. Install PostgreSQL and Redis from Ubuntu packages, bound to `127.0.0.1` only.
2. Build `cmd/api` and `cmd/worker` on the VM (`GOARCH=arm64`) or copy those two binaries built for `linux/arm64`.
3. Build the Next.js dashboard with `npm ci` and `npm run build`, then `npm run start` bound to `127.0.0.1:3000`.
4. Run Caddy from `deploy/caddy` with ports 80 and 443 public and admin on `127.0.0.1:2019` only.
5. Put secrets in `/etc/forge/forge.env`, mode `0600`, owned by the service user. Required names include `FORGE_DATABASE_URL`, `FORGE_REDIS_URL`, `FORGE_DATA_KEY_FILE`, `FORGE_PUBLIC_BASE=https://console.your-zone`, `FORGE_WEBHOOK_BASE=https://console.your-zone/forge-api`, `FORGE_APPS_DOMAIN`, `FORGE_CONTROL_HOST=console.your-zone`, `FORGE_GITHUB_CLIENT_ID`, `FORGE_GITHUB_CLIENT_SECRET`, `FORGE_GITHUB_ALLOWED_USER_IDS`, and `FORGE_SETUP_TOKEN` (at least 16 characters). Leave `FORGE_ALLOW_SIGNUP` unset. The setup token is what creates the first owner. Without it, a public empty server refuses signup instead of letting the first visitor claim it. The dashboard talks to the API through loopback, so checking the client IP does not identify that visitor.
6. `deploy/oci/install-forge.sh` builds `linux/arm64` binaries, builds the dashboard, and installs `forge-api.service`, `forge-worker.service`, and `forge-dashboard.service`. It has not been executed on an ARM host. Do not treat `deploy/aws/user-data.sh` as this installer. Review the script before running it.

## First owner and GitHub

Open `https://console.your-zone` and create the first password account, or sign in with an allowlisted GitHub user. The next password signup is rejected. Connect a repository from the application GitHub card, save the branch, and confirm the card says the webhook was registered. A Git URL alone does not enable push-to-deploy.

## HTTPS

Caddy already requests a certificate per public hostname when `FORGE_APPS_DOMAIN` is set. That path is not a wildcard DNS-01 certificate. Per-host ACME is the mechanism to test first. A wildcard certificate is optional later and is not implemented.

Do not point a release's route at a container that has not passed its health check. That rule already exists in the worker.

## Backups

`pg_dump` the Forge database, and copy `/etc/forge/forge.env` plus the data-key file to a place that is not only this disk. Object Storage's Always Free 20 GB can hold those dumps if you create the bucket yourself. A dump that has never been restored is not a proven backup. Restoring onto a second database is still an operator drill.

## Memory budget (one A1 VM, 12 GB)

Planning numbers, not measurements of this VM. "Cap" means systemd enforces it.

| Part | Budget | Basis |
|------|--------|-------|
| Ubuntu, sshd, journald, dockerd | 1.0 GB | estimate |
| PostgreSQL | 0.5 GB | estimate; 60 MiB idle on the local Compose stack |
| Redis and Caddy | 0.2 GB | estimate; 6 MiB and 11 MiB idle locally |
| `forge-api` | 0.5 GB | cap (`MemoryMax=512M`) |
| `forge-worker` | 1.0 GB | cap (`MemoryMax=1G`), excludes builds |
| `forge-dashboard` | 1.0 GB | cap (`MemoryMax=1G`) |
| One build at a time | 3.0 GB | reserve, **not enforced** |
| Tenant apps | 4.8 GB | the remainder |

- Each app container is capped at 256 MB by default and 2048 MB at most, so
  4.8 GB is about 18 default apps. Forge does not add the limits up and refuse
  an app that would not fit.
- `docker build` gets no memory limit. A heavy build can take more than 3 GB
  and push the host into the OOM killer.
- The worker unit sets `FORGE_MAX_INFLIGHT_PER_NODE=1` (the code's default is
  4), so one build runs at a time. Raising it multiplies the build reserve.
- Oracle's idle rule needs CPU, network **and** memory all under 20% over seven
  days. 20% of 12 GB is about 2.4 GB. An idle Forge may sit below that; check
  `free -h` after a day. Do not generate fake load.

## First deployment commands

Do not run these until you have reviewed `terraform plan` and accepted that it creates a real Always Free VM. Nothing here has been applied.

```text
cd deploy/oci
terraform init -backend=false
terraform validate
terraform plan -var confirm_apply=create-always-free-vm -var compartment_ocid=... -var availability_domain=... -var image_ocid=ARM64_UBUNTU_OCID -var ssh_public_key=... -var ssh_cidr=YOUR.IP.IP.IP/32
```

`image_ocid` must be an aarch64 Ubuntu image from the tenancy home region. Shape defaults are 2 OCPUs, 12 GB, and a 50 GB boot volume, out of the 200 GB Always Free block pool. There is no NAT Gateway and no load balancer. SSH is only your CIDR. Ports 80 and 443 are public. 5432, 6379, 2019, 3000, and 8080 are not.

After the VM exists and you can SSH in, copy the repository to `/opt/forge`, copy `deploy/oci/forge.env.example` to `/etc/forge/forge.env`, fill it, `chmod 0600`, and run:

```text
sudo /opt/forge/deploy/oci/install-forge.sh
sudo /opt/forge/deploy/oci/install-forge.sh check
```

The script adds 80 and 443 to the image's iptables rules and leaves SSH as it was. OCI must still limit port 22 to your IP; do not open port 22 to the internet as a shortcut.

Create the owner through an SSH tunnel before treating the site as public:

```text
ssh -L 3000:127.0.0.1:3000 ubuntu@THE_PUBLIC_IP
```

Open `http://127.0.0.1:3000` and enter `FORGE_SETUP_TOKEN`. The installer does not print that token.

Rollback of the two Go binaries, without touching the database:

```text
sudo /opt/forge/deploy/oci/install-forge.sh rollback
```

## Domain

Use a zone you control. This repository does not show that `forge.com` belongs to the operator. Set `FORGE_APPS_DOMAIN` to that zone and `FORGE_CONTROL_HOST` to `console.that-zone`. DNS, at your DNS host, not in Terraform:

| Type | Host | Value |
|------|------|--------|
| A | `*` | the VM IPv4 |
| A | `console` | the VM IPv4 |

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

No VM was created from this repo. No `terraform plan` was run against a tenancy, because this machine has no OCI credentials. `terraform validate` was run earlier in Docker and succeeded. No public certificate has been issued. No GitHub push has reached a public Forge. The installer has not been executed on Ubuntu. A single VM is not highly available. Trusted, allowlisted repositories only. The acceptance list in `docs/OCI_ACCEPTANCE.md` is BLOCKED.
