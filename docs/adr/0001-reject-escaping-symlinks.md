# ADR 0001: Refuse repository symlinks that leave the workspace

Status: proposed (not committed). Date: 2026-12-11.

## Context
A repository can commit symlinks, and git recreates them on the worker host. Detection, the
generated Dockerfile, the env file and `docker build` read or write paths in that tree before
any container isolation exists. A link pointing outside the clone redirects the worker's own file
access, including writes (`.forge-build-package`, `.dockerignore`, the generated Dockerfile).

## Decision
After fetch, `runtime.RefuseEscapingSymlinks` walks the tree and resolves every symlink as the
filesystem would, including dangling ones and links reached through other links. Absolute links
and links that end outside the clone fail the deployment in `detecting`. `ConfineRoot` resolves
`root_directory` the same way, and `writeIfAbsent` uses `O_EXCL` as a second layer.

## Alternatives
- Check only `root_directory`: leaves the generated-file writes open.
- `filepath.EvalSymlinks`: fails on a target that does not exist yet, which is where a write would create it.
- Delete the links: silently changes the repository the operator deployed.
- Run detection in a container: the right long-term answer, much larger change.

## Consequences
Repositories with absolute links or links out of the repo now fail with a message naming the link.
Relative links inside the repository keep working. A check-then-use race is possible only if
something else writes into the clone between the check and the build; the clone is private to one
worker job.
