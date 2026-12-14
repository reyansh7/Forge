#!/bin/sh
# Restore a dump into a separate scratch database and compare it with the
# live one. Never writes to the live database, and leaves the scratch
# database for you to inspect and drop.
#
#   sudo sh deploy/oci/restore-drill.sh [dump.sql]
set -eu
SCRATCH=forge_restore_check
dump=${1:-$(ls -1t /var/lib/forge/backups/forge-*.sql | head -n 1)}
[ -s "$dump" ] || { echo "no dump to restore" >&2; exit 1; }
pg() { su -s /bin/sh postgres -c "$1"; }
if pg "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='$SCRATCH'\"" | grep -q 1; then
  echo "$SCRATCH already exists; drop it yourself before another drill" >&2
  exit 1
fi
pg "createdb $SCRATCH"
pg "psql -q -v ON_ERROR_STOP=1 -d $SCRATCH" < "$dump" >/dev/null
count="SELECT 'projects',count(*) FROM projects UNION ALL SELECT 'applications',count(*) FROM applications UNION ALL SELECT 'deployments',count(*) FROM deployments UNION ALL SELECT 'migrations',count(*) FROM schema_migrations ORDER BY 1"
echo "restored from $dump"
echo "--- scratch"; pg "psql -tA -d $SCRATCH -c \"$count\""
echo "--- live";    pg "psql -tA -d forge -c \"$count\""
echo "The dump may hold secrets: keep it private. Sealed values also need the same data.key."
echo "When done: sudo -u postgres dropdb $SCRATCH"
