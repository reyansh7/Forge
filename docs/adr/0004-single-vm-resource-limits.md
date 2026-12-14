# 0004. Resource limits on a single VM

## Context

Forge runs its control plane, its builds and every application on one Oracle
A1 VM with 2 OCPUs and 12 GB. Without limits one build or a few applications
can exhaust memory, and the kernel then picks what dies, possibly PostgreSQL.
BuildKit ignores `docker build --memory`.

## Decision

- Builds run under `--cgroup-parent forgebuild.slice`. systemd sets the limit.
  One idle service stays inside the slice, because a cgroup that is removed is
  recreated by Docker with no limit while systemd still reports it active. The
  worker refuses to build if `memory.max` is not set.
- The worker sums the memory limits of running containers before `docker run`
  and refuses a release that would exceed the budget.
- Control-plane units get `OOMScoreAdjust` so applications die first.

## Alternatives

- `docker build --memory`: has no effect with BuildKit.
- A separate rootless BuildKit daemon: stronger isolation, more to install and
  run on a 12 GB machine. Worth revisiting if repositories stop being trusted.
- k3s resource quotas: later phase; the single-VM deployment does not use it.

## Consequences

Admission counts limits, not use, so it is conservative: 16 default apps fit
even though an idle one may use far less. It applies per node and is not a
scheduler. The build limit needs the systemd cgroup driver and cgroup v2.
