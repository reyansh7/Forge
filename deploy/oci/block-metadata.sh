#!/bin/sh
# Containers must not read the instance metadata service. Only HTTP and
# HTTPS are dropped: on OCI the same address is also the DNS resolver.
set -eu
for port in 80 443; do
  iptables -C DOCKER-USER -p tcp -d 169.254.169.254 --dport "$port" -j DROP 2>/dev/null ||
    iptables -I DOCKER-USER -p tcp -d 169.254.169.254 --dport "$port" -j DROP
done
