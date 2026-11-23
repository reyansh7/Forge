# Compatibility matrix

Checked from this repository. "Multi-arch tag" means the official image name is published for more than one architecture. It is not a claim that `docker manifest inspect` was run in every environment. A build on an Ampere VM still has to pull the arm64 variant.

| Component | linux/arm64 | Evidence |
|-----------|-------------|----------|
| `cmd/api`, `cmd/worker` | Expected | `GOOS=linux GOARCH=arm64 go build` in this checkpoint. The binary was not executed on an Ampere CPU. |
| Next.js dashboard | Expected | JavaScript production build. No native addon is required by this app. |
| `postgres:16-alpine`, `redis:7-alpine`, `caddy:2-alpine` | Yes, as published manifests | `docker buildx imagetools inspect` on this machine listed `linux/arm64/v8` and `linux/amd64` for all three. The running containers were not started on an Ampere CPU. |
| Generated Node, Go, Python, nginx, Rust, Ruby, PHP, Java, .NET, gcc recipes | Expected | `FROM` lines use official tags without `--platform`. A missing arm64 variant fails the pull instead of silently building amd64. |
| User Dockerfile with `--platform=linux/amd64` or an `amd64` tag | Rejected on an arm64 worker | `detect.DockerfilePlatformError`. After `docker build`, the worker also refuses an image whose architecture is not `runtime.GOARCH`. |
| User Dockerfile with no platform pin | Host architecture | Docker pulls the manifest for the engine's architecture. |
| Oracle VM shape | arm64 only | `deploy/oci` uses `VM.Standard.A1.Flex`. The image OCID must be Ubuntu aarch64 from the home region. An AMD64 image OCID will not boot. |

Forge does not emulate amd64 on purpose. An image that only exists for amd64 is an unsupported application, not a reason to install QEMU.

This matrix does not mean every framework version has been deployed. See `docs/COMPLETION_AUDIT.md` for what was actually executed.
