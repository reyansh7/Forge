# Ampere acceptance procedure

These steps run on the future Oracle VM. None of them have been executed there. Until the VM, DNS, and a real GitHub delivery exist, every step below is **BLOCKED**, not passed.

The domain is whatever the operator controls. `forge.com` is only an example. This repository does not establish ownership of that name.

## Before the VM is public

1. `sudo /opt/forge/deploy/oci/install-forge.sh check` shows postgresql, redis-server, caddy, forge-api, forge-worker, and forge-dashboard active, and `GET http://127.0.0.1:8080/health` returns 200.
2. From the operator's machine, `ssh -L 3000:127.0.0.1:3000 ubuntu@THE_PUBLIC_IP` and open `http://127.0.0.1:3000`. Create the owner with the setup token from `/etc/forge/forge.env`. The token is not printed by the installer.
3. Confirm a second password signup is rejected.
4. Disconnect the tunnel only after `FORGE_PUBLIC_BASE` is the real `https://console.YOUR_DOMAIN`.

## After DNS and HTTPS

5. DNS has `A` records for `*` and `console` pointing at the VM address. Caddy obtains a certificate for the dashboard host.
6. Sign in on `https://console.YOUR_DOMAIN`.
7. Connect an allowlisted GitHub account and save one repository and branch. The card must show the webhook as registered.
8. Deploy. The build log must show a `linux/arm64` image. An amd64-pinned Dockerfile must fail before it replaces the previous release.
9. The healthy release is served at `https://APP.YOUR_DOMAIN`.
10. Push one commit. Exactly one new deployment is queued for that SHA.
11. Push a commit that fails its health check. The previous release stays on the public name.
12. `systemctl restart forge-worker` during an idle period, then `sudo reboot`. After boot, `install-forge.sh check` passes and the last healthy release still answers.
13. `sudo /usr/local/sbin/backup-forge.sh` writes a dump under `/var/lib/forge/backups`. Restore that dump into a new database name, not into `forge`, and confirm `schema_migrations` has rows. Drop only that new database.

## Rollback

`sudo /opt/forge/deploy/oci/install-forge.sh rollback` restores the previous API and worker binaries and restarts those two units. It does not drop the database, delete images, or remove volumes. If the new binaries have not been installed yet, the command refuses.
