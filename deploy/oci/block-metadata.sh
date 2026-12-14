#!/bin/sh
# Containers must not read the instance metadata service. Only HTTP and
# HTTPS are dropped: on OCI the same address is also the DNS resolver.
#
# The rule sits in raw/PREROUTING, matched on the container bridges, so it
# exists before Docker starts any container after a reboot. A rule in
# DOCKER-USER could only be added once Docker, and with it the
# applications, was already running. The host's own requests do not pass
# PREROUTING and are not affected.
set -eu
for bridge in docker0 br-+; do
  for port in 80 443; do
    set -- PREROUTING -i "$bridge" -p tcp -d 169.254.169.254 --dport "$port" -j DROP
    iptables -w -t raw -C "$@" 2>/dev/null || iptables -w -t raw -I "$@"
  done
done
