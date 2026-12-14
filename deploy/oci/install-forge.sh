#!/bin/sh
# Install or roll back Forge on an Ubuntu ARM64 host.
# Not yet executed on an Oracle VM. Does not create cloud resources
# and does not print secret values.
set -eu

REPO=/opt/forge
ENV_FILE=/etc/forge/forge.env
PREV=/var/lib/forge/previous
# Keep in step with the toolchain line in go.mod. Checksum from
# https://go.dev/dl/ for go${GO_VERSION}.linux-arm64.tar.gz.
GO_VERSION=1.26.12
GO_SHA256=f9d17b1a3568a74cf5ff519f43de64dd6b90460fb0fc875324b3df8aba991428
IPTABLES_RULES=/etc/iptables/rules.v4
# Active or Maintenance LTS only. Checksum from
# https://nodejs.org/dist/v${NODE_VERSION}/SHASUMS256.txt
NODE_VERSION=24.24.0
NODE_SHA256=1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31
SWAPFILE=/swapfile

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

require_value() {
  key=$1
  want=$2
  if [ "$(env_value "$key")" != "$want" ]; then
    echo "$key must be $want in $ENV_FILE" >&2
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
  # The defaults assume Caddy runs in Docker (host.docker.internal) and
  # that the process starts in the repository (.forge/data.key). On this
  # host neither is true, and the console and every app would answer 502.
  require_value FORGE_CADDY_UPSTREAM_HOST 127.0.0.1
  require_value FORGE_DASHBOARD_UPSTREAM 127.0.0.1:3000
  require_value FORGE_DATA_KEY_FILE /var/lib/forge/data.key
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

# Ubuntu's packaged Go is older than go.mod requires. Install the official
# toolchain, and only after its checksum matches.
ensure_go() {
  if [ "$(GOTOOLCHAIN=local /usr/local/go/bin/go env GOVERSION 2>/dev/null)" = "go$GO_VERSION" ]; then
    return
  fi
  tgz=$(mktemp)
  curl -fsSL -o "$tgz" "https://go.dev/dl/go${GO_VERSION}.linux-arm64.tar.gz"
  echo "$GO_SHA256  $tgz" | sha256sum -c -
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$tgz"
  rm -f "$tgz"
}

# Ubuntu's Node is end of life. Same rule as Go: official build, pinned.
ensure_node() {
  if [ "$(/usr/local/bin/node -v 2>/dev/null)" = "v$NODE_VERSION" ]; then
    return
  fi
  txz=$(mktemp)
  curl -fsSL -o "$txz" "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-arm64.tar.xz"
  echo "$NODE_SHA256  $txz" | sha256sum -c -
  rm -rf /usr/local/node
  mkdir -p /usr/local/node
  tar -C /usr/local/node --strip-components=1 -xJf "$txz"
  rm -f "$txz"
  for tool in node npm npx; do
    ln -sfn "/usr/local/node/bin/$tool" "/usr/local/bin/$tool"
  done
}

# Swap is a cushion against a sudden OOM kill, not extra capacity:
# application containers are started without it.
ensure_swap() {
  if ! swapon --show=NAME --noheadings | grep -qx "$SWAPFILE"; then
    if [ ! -f "$SWAPFILE" ]; then
      # Built under another name: a half-made file left at $SWAPFILE would
      # be taken as finished by the next run and swapon would reject it.
      rm -f "$SWAPFILE.new"
      if ! { fallocate -l 2G "$SWAPFILE.new" && chmod 0600 "$SWAPFILE.new" && mkswap "$SWAPFILE.new"; }; then
        rm -f "$SWAPFILE.new"
        echo "could not create the swap file; free some disk space and run again" >&2
        exit 1
      fi
      mv "$SWAPFILE.new" "$SWAPFILE"
    fi
    swapon "$SWAPFILE"
  fi
  if ! grep -q "^$SWAPFILE " /etc/fstab; then
    echo "$SWAPFILE none swap sw 0 0" >> /etc/fstab
  fi
  echo 'vm.swappiness=10' > /etc/sysctl.d/60-forge.conf
  sysctl -q -p /etc/sysctl.d/60-forge.conf
}

configure_docker() {
  if [ ! -f /etc/docker/daemon.json ]; then
    install -D -m 0644 "$REPO/deploy/oci/daemon.json" /etc/docker/daemon.json
    # live-restore is not yet in force for the daemon being stopped, and
    # older containers have no restart policy.
    running=$(docker ps -q 2>/dev/null || true)
    systemctl restart docker
    if [ -n "$running" ]; then
      # shellcheck disable=SC2086  # one argument per container id
      docker start $running >/dev/null
    fi
  elif ! cmp -s "$REPO/deploy/oci/daemon.json" /etc/docker/daemon.json; then
    echo "warning: /etc/docker/daemon.json differs from deploy/oci/daemon.json; left as it is" >&2
  fi
  install -m 0644 "$REPO/deploy/oci/forgebuild.slice" /etc/systemd/system/forgebuild.slice
  install -m 0644 "$REPO/deploy/oci/forgebuild-hold.service" /etc/systemd/system/forgebuild-hold.service
  install -m 0755 "$REPO/deploy/oci/block-metadata.sh" /usr/local/sbin/block-metadata.sh
  install -m 0644 "$REPO/deploy/oci/forge-metadata-block.service" /etc/systemd/system/forge-metadata-block.service
  systemctl daemon-reload
  systemctl enable --now forgebuild-hold.service
  # Run the script here: restarting the unit would restart Docker with it.
  /usr/local/sbin/block-metadata.sh
  systemctl enable --now forge-metadata-block.service
}

configure_services() {
  install -m 0644 "$REPO/deploy/oci/redis-forge.conf" /etc/redis/forge.conf
  if ! grep -qxF 'include /etc/redis/forge.conf' /etc/redis/redis.conf; then
    echo 'include /etc/redis/forge.conf' >> /etc/redis/redis.conf
  fi
  local pgconf
  for pgconf in /etc/postgresql/*/main/conf.d; do
    [ -d "$pgconf" ] && install -m 0644 "$REPO/deploy/oci/postgres-forge.conf" "$pgconf/forge.conf"
  done
  for unit in redis-server caddy; do
    install -D -m 0644 "$REPO/deploy/oci/oom-protect.conf" "/etc/systemd/system/$unit.service.d/forge-oom.conf"
  done
  if [ -d /etc/ssh/sshd_config.d ]; then
    install -m 0644 "$REPO/deploy/oci/sshd-forge.conf" /etc/ssh/sshd_config.d/00-forge.conf
    if sshd -t; then
      systemctl reload ssh 2>/dev/null || true
    else
      rm -f /etc/ssh/sshd_config.d/00-forge.conf
      echo "warning: sshd rejected the Forge drop-in; SSH settings left as they were" >&2
    fi
  fi
}

build_forge() {
  cd "$REPO"
  save_previous
  GOTOOLCHAIN=local GOOS=linux GOARCH=arm64 CGO_ENABLED=0 /usr/local/go/bin/go build -o /usr/local/bin/forge-api ./cmd/api
  GOTOOLCHAIN=local GOOS=linux GOARCH=arm64 CGO_ENABLED=0 /usr/local/go/bin/go build -o /usr/local/bin/forge-worker ./cmd/worker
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

# Oracle's Ubuntu images ship iptables rules that allow only SSH, and
# Oracle warns that editing them with UFW can stop the instance booting.
# Add 80 and 443 ahead of the final REJECT, live and in the saved file.
# The file is edited rather than re-saved from the running table, which
# would also freeze Docker's generated rules into it.
open_firewall() {
  if [ ! -f "$IPTABLES_RULES" ] || ! grep -q '^-A INPUT -j REJECT' "$IPTABLES_RULES"; then
    echo "$IPTABLES_RULES has no INPUT REJECT rule; open TCP 80 and 443 by hand" >&2
    exit 1
  fi
  for port in 80 443; do
    rule="-A INPUT -p tcp -m state --state NEW -m tcp --dport $port -j ACCEPT"
    if ! grep -qxF -- "$rule" "$IPTABLES_RULES"; then
      sed -i "0,/^-A INPUT -j REJECT/s//$rule\n&/" "$IPTABLES_RULES"
    fi
    if ! iptables -C INPUT -p tcp -m state --state NEW -m tcp --dport "$port" -j ACCEPT 2>/dev/null; then
      iptables -I INPUT -p tcp -m state --state NEW -m tcp --dport "$port" -j ACCEPT
    fi
  done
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
  apt-get install -y ca-certificates curl openssl xz-utils postgresql redis-server caddy docker.io docker-buildx iptables iproute2
  systemctl enable --now docker
  ensure_swap
  configure_docker
  configure_services
  ensure_users
  ensure_data_key
  check_env
  ensure_postgres
  ensure_redis
  ensure_go
  ensure_node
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
