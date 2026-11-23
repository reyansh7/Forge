#!/bin/sh
# Dump the control-plane database. Does not delete older dumps, images,
# volumes, or the live database. The file contains sealed secrets.
set -eu
umask 077
install -d -o forge -g forge -m 0700 /var/lib/forge/backups
dest="/var/lib/forge/backups/forge-$(date -u +%Y%m%d-%H%M%S).sql"
su -s /bin/sh postgres -c "pg_dump --no-owner --no-acl forge" > "$dest"
chown forge:forge "$dest"
chmod 0600 "$dest"
echo "wrote $dest"
