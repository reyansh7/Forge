#!/bin/sh
# Measure the server Forge runs on. Read-only apart from the HTTP
# requests it sends to the local API. Run it idle, again during a build,
# and again with applications deployed; keep the outputs to compare.
#
#   sudo sh deploy/oci/bench.sh [requests]
set -eu
n=${1:-200}
api=${FORGE_BENCH_URL:-http://127.0.0.1:8080/health}
echo "== $(date -u +%FT%TZ) $(uname -m)"
echo "== memory (MB)"; free -m
echo "== load"; cat /proc/loadavg
echo "== pressure (avg10 above 10 means tasks are stalling)"
for r in cpu memory io; do
  [ -r "/proc/pressure/$r" ] && sed "s/^/$r /" "/proc/pressure/$r"
done
echo "== disk"; df -h / ; docker system df
echo "== services (bytes)"
for u in forge-api forge-worker forge-dashboard postgresql@16-main redis-server caddy docker forgebuild.slice; do
  printf '%s current=%s peak=%s\n' "$u" \
    "$(systemctl show -p MemoryCurrent --value "$u")" \
    "$(systemctl show -p MemoryPeak --value "$u")"
done
echo "== containers"
docker stats --no-stream --format '{{.Name}} cpu={{.CPUPerc}} mem={{.MemUsage}}'
echo "== images"; docker image ls --format '{{.Repository}} {{.Size}}'
echo "== API latency, $n requests, 8 at a time (seconds)"
seq "$n" | xargs -P 8 -I{} curl -s -o /dev/null -w '%{time_total} %{http_code}\n' "$api" |
  sort -n | awk 'function at(p,  i) {i = int(NR*p); return t[i < 1 ? 1 : i]}
    {t[NR]=$1; if ($2 != 200) bad++}
    END {printf "p50=%s p95=%s p99=%s max=%s errors=%d\n", at(.5), at(.95), at(.99), t[NR], bad}'
