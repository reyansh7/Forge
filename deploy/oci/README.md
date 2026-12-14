# Oracle Always Free package

This directory describes one Ampere A1 virtual machine for the existing Forge processes. It is not an applied tenancy, and it is not a replacement for `deploy/aws/`.

Do not run `terraform apply` or `terraform destroy` until you have read `docs/ORACLE_DEPLOYMENT.md` and decided to create the VM yourself.

`confirm_apply` defaults to empty. Terraform will refuse to create the instance until you set it to `create-always-free-vm`.

What this package does not do:

- Cloud-init does not install the Forge API, worker, or dashboard. It installs Docker. The installer opens 80 and 443 in the image's iptables rules; UFW is not used. After SSH, run `install-forge.sh` from this directory. That script has not been executed on Ubuntu.
- It does not open PostgreSQL, Redis, the Docker API, the Go API, or Caddy's admin port.
- It does not add a NAT Gateway or a paid load balancer.
- It does not pick an image OCID. Use an Ubuntu LTS aarch64 image from your home region.
- It does not prove ARM64 application builds. That is still unverified.

Limits below are from Oracle's Always Free Resources page, checked 2026-12-13. Re-read that page and the tenancy Limits screen before apply. Oracle can change them.

- Ampere A1: 2 OCPUs and 12 GB total, home region only
- Block storage: 200 GB combined, including this boot volume
- Object storage: 20 GB
- Outbound data: 10 TB per month
- Idle Always Free instances can be reclaimed

Default shape is 2 OCPUs, 12 GB, and a 100 GB boot volume, leaving 100 GB of the block pool for a data volume later. A boot volume can grow but not shrink. Apply steps and the memory budget are in `docs/ORACLE_DEPLOYMENT.md`.
