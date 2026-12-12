# ADR 0003: Sample container usage from the worker, identified by labels

Status: proposed. Date: 2026-12-12. Increment 7.17.

## Context
The Autopilot needs what each container actually uses. Forge already has one process per node that starts
containers (the worker) and the Docker CLI on that node. The deployment row records a container id and name,
but Docker had no Forge-specific labels, and a tenant's image can declare any `LABEL`; every container built
from that image inherits it.

## Decision
- The worker samples every 30 s with `docker ps --filter label=forge.managed=1` then one
  `docker stats --no-stream` for the verified ids, and stores CPU millicores (Docker's 100% is one core,
  measured on Docker 29.6.1), memory used and cap, and process count for 7 days.
- `docker run` sets `forge.managed`, `forge.deployment`, `forge.node` from UUIDs validated before they reach argv.
- A label is only a lookup hint. A reading is stored only when the labelled deployment is a LIVE row on this
  node and its recorded container id equals the container Docker reported.
- The sampler's store interface has no deployment write, so telemetry cannot change deployment state.

## Alternatives
- Match by container name: no change to `docker run`, but names are not a Forge-controlled namespace on a shared daemon, and the owner chose labels.
- Trust the label alone: lets a tenant's image attribute usage to another deployment. Rejected.
- The API samples Docker: the API may not be on the node that runs the container.
- One `docker stats` per container: many processes per tick for no gain.

## Consequences
Containers started before 7.17 have no Forge labels and get no samples until their application is redeployed.
`docker stats` fails whole if a listed container vanished mid-call, so that tick is skipped (30 s of data lost).
Samples are estimates of use on one node, not billing. The `--label` flags change container creation for every
deploy; they carry identifiers only, never env values.
