#!/bin/sh
# Install or roll back Forge on an Ubuntu ARM64 host.
# Not yet executed on an Oracle VM. Does not create cloud resources
# and does not print secret values.
set -eu

REPO=/opt/forge
ENV_FILE=/etc/forge/forge.env
PREV=/var/lib/forge/previous

need_root() {
  if [ "$(id -u)" -ne 0 ]; then
    echo "run as root" >&2
    exit 1
  fi
}

env_value() {
  key=$1
  grep "^${key}=" "$ENV_FILE" | head -n 1 | cut -d= -f2- || true
}

require_env() {
  key=$1
  val=$(env_value "$key")
  if [ -z "$val" ]; then
    echo "missing $key in $ENV_FILE" >&2
    exit 1
  fi
}

check_env() {
  if [ ! -f "$ENV_FILE" ]; then
    echo "create $ENV_FILE from deploy/oci/forge.env.example and chmod 0600" >&2
    exit 1
  fi
  mode=$(stat -c %a "$ENV_FILE" 2>/dev/null || stat -f %OLp "$ENV_FILE")
  case "$mode" in
    600|640) ;;
    *) echo "$ENV_FILE must be mode 0600 or 0640, found $mode" >&2; exit 1 ;;
  esac
  base=$(env_value FORGE_PUBLIC_BASE)
  case "$base" in
    https://*) ;;
    *) echo "FORGE_PUBLIC_BASE must be the real https origin before this installer runs" >&2; exit 1 ;;
  esac
  token=$(env_value FORGE_SETUP_TOKEN)
  if [ "${#token}" -lt 16 ]; then
    echo "FORGE_SETUP_TOKEN must be at least 16 characters" >&2
    exit 1
  fi
  unset token
  require_env FORGE_POSTGRES_PASSWORD
  require_env FORGE_DATABASE_URL
  require_env FORGE_REDIS_URL
  require_env FORGE_APPS_DOMAIN
  require_env FORGE_CONTROL_HOST
  db=$(env_value FORGE_DATABASE_URL)
  redis=$(env_value FORGE_REDIS_URL)
  api=$(env_value FORGE_API_ADDR)
  bind=$(env_value FORGE_CADDY_ADMIN_BIND)
  case "$db" in
    *127.0.0.1*|*localhost*) ;;
    *) echo "FORGE_DATABASE_URL must point at loopback" >&2; exit 1 ;;
  esac
  case "$redis" in
    *127.0.0.1*|*localhost*) ;;
    *) echo "FORGE_REDIS_URL must point at loopback" >&2; exit 1 ;;
  esac
  case "$api" in
    0.0.0.0:*|"") echo "FORGE_API_ADDR must stay on 127.0.0.1" >&2; exit 1 ;;
  esac
  if [ "$bind" != "127.0.0.1:2019" ]; then
    echo "FORGE_CADDY_ADMIN_BIND must be 127.0.0.1:2019 on this host" >&2
    exit 1
  fi
  signup=$(env_value FORGE_ALLOW_SIGNUP)
  case "$signup" in
    1|true|yes|on) echo "FORGE_ALLOW_SIGNUP is on; public password registration will stay open" >&2 ;;
  esac
}

ensure_users() {
  if ! id forge >/dev/null 2>&1; then
    useradd --system --create-home --home-dir /var/lib/forge --shell /usr/sbin/nologin forge
  fi
  if ! id forge-worker >/dev/null 2>&1; then
    useradd --system --home-dir /var/lib/forge --shell /usr/sbin/nologin --gid forge forge-worker
  fi
  usermod -aG docker forge-worker
  install -d -o forge -g forge -m 0750 /var/lib/forge /var/lib/forge/workspaces /var/lib/forge/backups "$PREV"
}

ensure_data_key() {
  key=/var/lib/forge/data.key
  if [ ! -s "$key" ]; then
    umask 077
    openssl rand -hex 32 > "$key"
  fi
  chown forge:forge "$key"
  chmod 0640 "$key"
}

ensure_postgres() {
  pass=$(env_value FORGE_POSTGRES_PASSWORD)
  # The password is written into a short-lived SQL file. Restricting the
  # alphabet keeps that file from becoming a SQL or shell injection.
  case "$pass" in
    *[!A-Za-z0-9._~-]*)
      echo "FORGE_POSTGRES_PASSWORD must contain only letters, digits, and . _ ~ -" >&2
      exit 1
      ;;
  esac
  if [ "${#pass}" -lt 16 ]; then
    echo "FORGE_POSTGRES_PASSWORD must be at least 16 characters" >&2
    exit 1
  fi
  sql=$(mktemp)
  trap 'rm -f "$sql"' EXIT
  cat > "$sql" <<EOF
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'forge') THEN
    CREATE ROLE forge LOGIN PASSWORD '${pass}';
  ELSE
    ALTER ROLE forge PASSWORD '${pass}';
  END IF;
END
\$\$;
EOF
  chown postgres:postgres "$sql"
  chmod 0600 "$sql"
  su -s /bin/sh postgres -c "psql -v ON_ERROR_STOP=1 -f '$sql'"
  rm -f "$sql"
  unset pass
  if ! su -s /bin/sh postgres -c "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='forge'\"" | grep -q 1; then
    su -s /bin/sh postgres -c "createdb -O forge forge"
  fi
  if ss -ltn | awk '{print $4}' | grep -Eq '(^|:)(0\.0\.0\.0|\[::\]|\*):5432$'; then
    echo "PostgreSQL is listening on a public address" >&2
    exit 1
  fi
}

ensure_redis() {
  if ss -ltn | awk '{print $4}' | grep -Eq '(^|:)(0\.0\.0\.0|\[::\]|\*):6379$'; then
    echo "Redis is listening on a public address" >&2
    exit 1
  fi
}

save_previous() {
  if [ -x /usr/local/bin/forge-api ]; then
    cp -a /usr/local/bin/forge-api "$PREV/forge-api"
  fi
  if [ -x /usr/local/bin/forge-worker ]; then
    cp -a /usr/local/bin/forge-worker "$PREV/forge-worker"
  fi
}

build_forge() {
  cd "$REPO"
  save_previous
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o /usr/local/bin/forge-api ./cmd/api
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o /usr/local/bin/forge-worker ./cmd/worker
  (cd web && npm ci && npm run build)
}

install_units() {
  install -m 0644 "$REPO/deploy/oci/forge-api.service" /etc/systemd/system/forge-api.service
  install -m 0644 "$REPO/deploy/oci/forge-worker.service" /etc/systemd/system/forge-worker.service
  install -m 0644 "$REPO/deploy/oci/forge-dashboard.service" /etc/systemd/system/forge-dashboard.service
  install -m 0644 "$REPO/deploy/oci/forge-backup.service" /etc/systemd/system/forge-backup.service
  install -m 0644 "$REPO/deploy/oci/forge-backup.timer" /etc/systemd/system/forge-backup.timer
  install -m 0755 "$REPO/deploy/oci/backup-forge.sh" /usr/local/sbin/backup-forge.sh
  if [ ! -f /etc/caddy/Caddyfile.dist ]; then
    cp -a /etc/caddy/Caddyfile /etc/caddy/Caddyfile.dist 2>/dev/null || true
  fi
  install -m 0644 "$REPO/deploy/oci/Caddyfile" /etc/caddy/Caddyfile
  install -d /etc/systemd/journald.conf.d
  printf '%s\n' '[Journal]' 'SystemMaxUse=200M' > /etc/systemd/journald.conf.d/forge.conf
  systemctl daemon-reload
  systemctl restart systemd-journald || true
  systemctl enable postgresql redis-server caddy forge-api forge-worker forge-dashboard forge-backup.timer
  systemctl restart postgresql redis-server caddy
  systemctl restart forge-api forge-worker forge-dashboard
  systemctl start forge-backup.timer
}

open_firewall() {
  # Allow SSH before enabling UFW. Keep the current SSH session open
  # until a second login works. OCI must still restrict port 22 to your IP.
  ufw allow OpenSSH
  ufw allow 80/tcp
  ufw allow 443/tcp
  ufw --force enable
}

cmd_check() {
  need_root
  systemctl is-active postgresql redis-server caddy forge-api forge-worker forge-dashboard
  pg_isready -h 127.0.0.1 -p 5432
  redis-cli ping
  curl -fsS http://127.0.0.1:8080/health
  echo "loopback listeners:"
  ss -ltn | awk 'NR==1 || $4 ~ /:(22|80|443|5432|6379|2019|3000|8080)$/'
}

cmd_rollback() {
  need_root
  if [ ! -x "$PREV/forge-api" ] || [ ! -x "$PREV/forge-worker" ]; then
    echo "no previous binaries in $PREV" >&2
    exit 1
  fi
  cp -a "$PREV/forge-api" /usr/local/bin/forge-api
  cp -a "$PREV/forge-worker" /usr/local/bin/forge-worker
  systemctl restart forge-api forge-worker
  echo "restored the previous API and worker binaries. The database was not changed."
}

cmd_install() {
  need_root
  if [ ! -d "$REPO/cmd/api" ]; then
    echo "copy this repository to $REPO first" >&2
    exit 1
  fi
  check_env
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y ca-certificates curl openssl postgresql redis-server caddy golang-go nodejs npm docker.io ufw iproute2
  node -e 'const n=Number(process.versions.node.split(".")[0]); if (n<18) process.exit(1)'
  systemctl enable --now docker
  ensure_users
  ensure_data_key
  check_env
  ensure_postgres
  ensure_redis
  build_forge
  install_units
  open_firewall
  cmd_check
  echo "Forge units are enabled. Create the owner with FORGE_SETUP_TOKEN over SSH, then open the public dashboard."
}

case "${1:-install}" in
  install) cmd_install ;;
  rollback) cmd_rollback ;;
  check) cmd_check ;;
  *) echo "usage: $0 [install|rollback|check]" >&2; exit 1 ;;
esac
