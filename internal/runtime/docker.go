package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/reyansh7/Forge/internal/detect"
)

// EnvPair is one KEY=VALUE injected at `docker build` and `docker run`.
//
// This type lives in runtime (not store) so Docker isolation does not
// import the persistence package. The worker maps store.EnvVar here
// after store validation; Run validates again so a buggy caller cannot
// smuggle PORT or a newline into argv.
type EnvPair struct {
	Key   string
	Value string
}

// Builder turns a source directory into a local image name.
//
// kind is the pack ID from detect (runtime_kind). HostDocker re-runs
// detect.Tree and writes a Forge Dockerfile when the repo has none.
//
// The returned string is docker build's combined output (truncated by
// the worker before Postgres). Tests can return a stub log. A build
// failure still returns whatever output was captured so the dashboard
// can show why docker build died.
//
// env is applied at build time (Vite/Next/CRA public keys) and again
// at docker run for server processes. Values must not be written into
// build_log by Forge; docker itself may echo ARG names.
type Builder interface {
	Build(ctx context.Context, dir, image, kind string, env []EnvPair) (buildLog string, err error)
}

// Runner starts and stops isolated containers. Implementations must not
// mount the host Docker socket into the workload. vols may be empty;
// when set they must be Forge-named Docker volumes, never host binds.
type Runner interface {
	// containerPort is the listen port inside the image (EXPOSE / pack
	// default). 0 means detect.DefaultPort. The host publish port is
	// allocated separately and stored on the deployment.
	Run(ctx context.Context, image, containerName string, env []EnvPair, containerPort int, vols []VolumeMount) (Instance, error)
	Stop(ctx context.Context, containerName string) error
	Logs(ctx context.Context, containerName string, tail int) (string, error)
	// Inspect is required so the worker can fail a dead container
	// before the health loop. Tests return a stub running state.
	Inspect(ctx context.Context, containerName string) (ContainerState, error)
}

// Running reports whether a named container is currently up.
// Missing containers are not an error: they are simply not running. Any
// other failure is returned, because an unreachable daemon says nothing about
// the container and callers mark a deployment stopped on false.
//
// The dashboard polls application health on this, not HTTP GET to the
// published port. Inspect does not generate access-log lines in the app.
func (HostDocker) Running(ctx context.Context, containerName string) (bool, error) {
	if err := validateContainerName(containerName); err != nil {
		return false, err
	}
	// --type container: an image with the same name must not answer.
	cmd := exec.CommandContext(ctx, "docker", "inspect", "--type", "container", "-f", "{{.State.Running}}", "--", containerName)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return false, fmt.Errorf("docker inspect: %w", err)
		}
		msg := strings.TrimSpace(string(exit.Stderr))
		// Wording differs between Docker versions.
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "no such container") || strings.Contains(lower, "no such object") {
			return false, nil
		}
		return false, fmt.Errorf("docker inspect: %w: %s", err, msg)
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

// Instance is a running workload as seen from the host.
type Instance struct {
	ContainerID string
	HostPort    int
}

// HostDocker talks to the Docker CLI with argv only (no shell).
//
// The worker is the control plane: it may invoke docker. User code runs
// *inside* build and run, not as `sh -c` on the host.
type HostDocker struct {
	// BuildCgroupParent bounds docker build. Empty leaves it unbounded.
	BuildCgroupParent string
	// MemoryBudgetMB is the sum of container memory limits this host
	// accepts. Zero disables admission.
	MemoryBudgetMB int
}

// StageBuildInputs writes the Dockerfile recipe and the public build
// env file before a cache key is hashed or docker build runs. Build
// calls it again; both writes are deterministic for the same inputs.
func StageBuildInputs(dir, kind string, env []EnvPair) error {
	if err := prepareDockerfile(dir, kind); err != nil {
		return err
	}
	return writeProductionEnv(dir, PublicBuildEnv(env))
}

func (h HostDocker) Build(ctx context.Context, dir, image, kind string, env []EnvPair) (string, error) {
	if err := StageBuildInputs(dir, kind, env); err != nil {
		return "", err
	}
	// Only browser-facing keys enter the image. A secret in the same
	// env list is still passed to docker run and must not become a
	// layer or a Next.js client bundle.
	buildEnv := PublicBuildEnv(env)
	if err := validateImageName(image); err != nil {
		return "", err
	}
	if err := buildLimitActive(h.BuildCgroupParent); err != nil {
		return "", err
	}
	args := []string{"build", "-t", image}
	if h.BuildCgroupParent != "" {
		// BuildKit ignores --memory. A parent cgroup is what actually
		// bounds the RUN steps; on the server it is a systemd slice.
		args = append(args, "--cgroup-parent", h.BuildCgroupParent)
	}
	for _, ev := range buildEnv {
		if err := validateEnvPair(ev); err != nil {
			return "", err
		}
		// --build-arg is for operator Dockerfiles that declare ARG.
		// Vite/CRA/Next read .env.production.local from the context
		// (written above). Changing the value changes that file, so
		// the COPY layer cannot be reused. Do not log these values.
		args = append(args, "--build-arg", ev.Key+"="+ev.Value)
	}
	args = append(args, "--", dir)
	cmd := exec.CommandContext(ctx, "docker", args...)
	// docker build runs the Dockerfile as untrusted execution inside
	// the build container. We do not pass --network=host, --privileged,
	// or -v /var/run/docker.sock. The build can still reach the public
	// internet to pull base images (needed for FROM). That is a supply-
	// chain risk the operator accepts by deploying the repo; it is not
	// a path onto the control-plane Postgres/Redis sockets, which stay
	// published on loopback only.
	// A cancelled build must not wait forever on a child that still
	// holds the output pipe.
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	log := string(out)
	if err != nil {
		// BuildKit reports the kernel kill as ResourceExhausted; the
		// legacy builder as exit code 137.
		if strings.Contains(log, "ResourceExhausted") || strings.Contains(log, "exit code: 137") {
			return log, fmt.Errorf("docker build was killed, most likely for exceeding the build memory limit of this server")
		}
		return log, fmt.Errorf("docker build: %s", truncate(log, 400))
	}
	// A Dockerfile can force --platform=linux/amd64 and still exit 0
	// when emulation is installed. The resulting image will not run
	// on an Ampere host. Refuse it before the container is started.
	arch, aerr := imageArch(ctx, image)
	if aerr != nil {
		return log, aerr
	}
	if arch != runtime.GOARCH {
		return log, fmt.Errorf("image is linux/%s but this worker is linux/%s. Use a base image that publishes linux/%s and remove any --platform pin for a different architecture", arch, runtime.GOARCH, runtime.GOARCH)
	}
	return log, nil
}

func imageArch(ctx context.Context, image string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "-f", "{{.Architecture}}", image)
	out, err := cmd.CombinedOutput()
	arch := strings.TrimSpace(string(out))
	if err != nil || arch == "" {
		return "", fmt.Errorf("docker image inspect architecture: %s", truncate(string(out), 200))
	}
	return arch, nil
}

// ImageBytes is the image's reported Size after a successful build.
// A failure here is not a failed deploy: the caller logs the size as
// unavailable and still runs the image. This does not delete images.
// ImageID is the content ID from docker image inspect. Reuse compares
// it to the ID stored when the image was built. A retagged or replaced
// name with a different ID is not a cache hit.
func (HostDocker) ImageID(ctx context.Context, image string) (string, error) {
	if err := validateImageName(image); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "-f", "{{.Id}}", image)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker image inspect: %s", truncate(string(out), 200))
	}
	return strings.TrimSpace(string(out)), nil
}

// Tag adds dest as another name for source. It does not delete source
// and does not remove any image. Rollback candidates keep their tags.
func (HostDocker) Tag(ctx context.Context, source, dest string) error {
	if err := validateImageName(source); err != nil {
		return err
	}
	if err := validateImageName(dest); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", "tag", source, dest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker tag: %s", truncate(string(out), 200))
	}
	return nil
}

func (HostDocker) ImageBytes(ctx context.Context, image string) (int64, error) {
	if err := validateImageName(image); err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "-f", "{{.Size}}", image)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("docker image inspect: %s", truncate(string(out), 200))
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("docker image inspect: size %q", truncate(string(out), 80))
	}
	return n, nil
}

func (HostDocker) Run(ctx context.Context, image, containerName string, env []EnvPair, containerPort int, vols []VolumeMount) (Instance, error) {
	return (HostDocker{}).RunLimited(ctx, image, containerName, env, containerPort, vols, Resources{})
}

// RunLimited is Run with an operator budget. A zero Resources value is
// the historical 256 MiB / 0.5 CPU / 256 PID default. Invalid budgets
// are rejected before Docker is invoked.
func (h HostDocker) RunLimited(ctx context.Context, image, containerName string, env []EnvPair, containerPort int, vols []VolumeMount, limits Resources) (Instance, error) {
	if err := validateImageName(image); err != nil {
		return Instance{}, err
	}
	if err := validateContainerName(containerName); err != nil {
		return Instance{}, err
	}
	if containerPort < 1 || containerPort > 65535 {
		containerPort = detect.DefaultPort
	}

	port, err := freeLoopbackPort()
	if err != nil {
		return Instance{}, err
	}

	// Isolation (Phase 0 limits + Phase 3 + Phase 7.2/7.5 volumes):
	// - publish on 127.0.0.1 only (not 0.0.0.0)
	// - memory / cpu / pids caps
	// - cap-drop ALL, tmpfs /tmp, pull=never
	// - no --privileged, no host bind mounts, no Docker socket
	// - named volumes only (forgevol_*), created below, persist after Stop
	// - user env first, then PORT=<detected> so Forge wins if a key collides
	if err := ensureNamedVolumes(ctx, vols); err != nil {
		return Instance{}, err
	}
	publish := "127.0.0.1:" + strconv.Itoa(port) + ":" + strconv.Itoa(containerPort)
	args, err := dockerRunArgs(image, containerName, publish, env, containerPort, vols, "", "", limits)
	if err != nil {
		return Instance{}, err
	}
	release, err := h.admit(ctx, limits)
	if err != nil {
		return Instance{}, err
	}
	defer release()
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Instance{}, fmt.Errorf("docker run: %s", truncate(string(out), 400))
	}
	id := strings.TrimSpace(string(out))
	if len(id) > 64 {
		id = id[:64]
	}
	return Instance{ContainerID: id, HostPort: port}, nil
}

// dockerRunArgs is the argv after "docker" for a workload container.
//
// Phase 3 isolation on top of Phase 0 limits:
//   - --cap-drop ALL: the process cannot use Linux capabilities
//     (NET_ADMIN, SYS_ADMIN, …) even if the image's user is root.
//   - tmpfs /tmp: writable scratch that is not a host bind mount.
//   - --pull never: the tag must already exist locally (we just built
//     it, or rollback reused it). A typo must not pull from a registry.
//
// Still forbidden: --privileged, Docker socket mounts, host network,
// host bind mounts (`-v /host:/dest`), publishing on 0.0.0.0.
// Named volumes (`-v forgevol_…:/data`) are Phase 7.2/7.5: Docker owns
// the bytes; Stop/rm does not delete them. Preview uses a distinct
// name so it cannot share production files. Two containers of the
// same environment may mount the same volume during a rolling health
// window — that is reuse, not a copy, and not a delete. Read-only
// rootfs is not set — many images write under /app (pyc, npm) and
// would fail closed incorrectly.
// EnsureNetwork creates the project bridge if it does not exist.
//
// The name must be a Forge project network (forgep- plus 12 hex
// characters). "host" and any user-supplied string are rejected.
// Create is idempotent: two builds of the same project may race.
func (HostDocker) EnsureNetwork(ctx context.Context, name string) error {
	if err := validateProjectNetwork(name); err != nil {
		return err
	}
	inspect := exec.CommandContext(ctx, "docker", "network", "inspect", "--", name)
	if out, err := inspect.CombinedOutput(); err == nil {
		return nil
	} else if !strings.Contains(strings.ToLower(string(out)), "not found") && !strings.Contains(strings.ToLower(string(out)), "no such") {
		// inspect failed for a reason other than absence. Try create anyway
		// only when Docker says the network is missing.
	}
	cmd := exec.CommandContext(ctx, "docker", "network", "create", "--driver", "bridge", "--", name)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.ToLower(string(out))
	if strings.Contains(msg, "already exists") {
		return nil
	}
	return fmt.Errorf("docker network create: %s", truncate(string(out), 300))
}

// RunJoined starts a workload on a project bridge and still publishes
// only on 127.0.0.1 so the worker can health-check it. The alias is
// the name other containers on that bridge resolve. There is no host
// network and no extra published interface.
func (h HostDocker) RunJoined(ctx context.Context, image, containerName string, env []EnvPair, containerPort int, vols []VolumeMount, network, alias string) (Instance, error) {
	return h.RunJoinedLimited(ctx, image, containerName, env, containerPort, vols, network, alias, Resources{})
}

// RunJoinedLimited is RunJoined with an operator budget. The network
// is still a project bridge and the publish is still loopback.
func (h HostDocker) RunJoinedLimited(ctx context.Context, image, containerName string, env []EnvPair, containerPort int, vols []VolumeMount, network, alias string, limits Resources) (Instance, error) {
	if err := validateImageName(image); err != nil {
		return Instance{}, err
	}
	if err := validateContainerName(containerName); err != nil {
		return Instance{}, err
	}
	if err := validateProjectNetwork(network); err != nil {
		return Instance{}, err
	}
	if err := validateNetworkAlias(alias); err != nil {
		return Instance{}, err
	}
	if containerPort < 1 || containerPort > 65535 {
		containerPort = detect.DefaultPort
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return Instance{}, err
	}
	if err := ensureNamedVolumes(ctx, vols); err != nil {
		return Instance{}, err
	}
	publish := "127.0.0.1:" + strconv.Itoa(port) + ":" + strconv.Itoa(containerPort)
	args, err := dockerRunArgs(image, containerName, publish, env, containerPort, vols, network, alias, limits)
	if err != nil {
		return Instance{}, err
	}
	release, err := h.admit(ctx, limits)
	if err != nil {
		return Instance{}, err
	}
	defer release()
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Instance{}, fmt.Errorf("docker run: %s", truncate(string(out), 400))
	}
	id := strings.TrimSpace(string(out))
	if len(id) > 64 {
		id = id[:64]
	}
	return Instance{ContainerID: id, HostPort: port}, nil
}

func validateProjectNetwork(name string) error {
	if !projectNetworkPattern.MatchString(name) {
		return fmt.Errorf("invalid project network")
	}
	return nil
}

func validateNetworkAlias(alias string) error {
	if !networkAliasPattern.MatchString(alias) {
		return fmt.Errorf("invalid network alias")
	}
	if alias == "host" || alias == "bridge" || alias == "none" {
		return fmt.Errorf("invalid network alias")
	}
	return nil
}

var (
	projectNetworkPattern = regexp.MustCompile(`^forgep-[0-9a-f]{12}$`)
	networkAliasPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func dockerRunArgs(image, containerName, publish string, env []EnvPair, containerPort int, vols []VolumeMount, network, alias string, limits Resources) ([]string, error) {
	flags, err := resourceFlags(limits)
	if err != nil {
		return nil, err
	}
	args := []string{
		"run", "-d",
		"--name", containerName,
	}
	args = append(args, flags...)
	labels, err := labelFlags(limits.Identity)
	if err != nil {
		return nil, err
	}
	args = append(args, labels...)
	args = append(args,
		"--security-opt", "no-new-privileges",
		"--cap-drop", "ALL",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=64m",
		"--pull", "never",
	)
	for _, v := range vols {
		if err := validateVolumeMount(v); err != nil {
			return nil, err
		}
		// name:path — name has no slash, so Docker treats it as a
		// named volume, not a bind mount.
		args = append(args, "-v", v.Name+":"+v.Path)
	}
	for _, ev := range env {
		if err := validateEnvPair(ev); err != nil {
			return nil, err
		}
		args = append(args, "-e", ev.Key+"="+ev.Value)
	}
	if containerPort < 1 || containerPort > 65535 {
		containerPort = detect.DefaultPort
	}
	if network != "" {
		if err := validateProjectNetwork(network); err != nil {
			return nil, err
		}
		if err := validateNetworkAlias(alias); err != nil {
			return nil, err
		}
		// A user-defined bridge, never --network host. The alias is
		// how siblings resolve this container. The publish is still
		// loopback-only, below.
		args = append(args, "--network", network, "--network-alias", alias)
	}
	args = append(args, "-e", "HOST=0.0.0.0", "-e", "PORT="+strconv.Itoa(containerPort), "-p", publish, "--", image)
	return args, nil
}

// ensureNamedVolumes runs `docker volume create` for each mount.
//
// create is idempotent: a second deploy (including rolling, while the
// previous container still holds the volume) reuses the same name so
// SQLite/uploads survive. Missing volumes would make `docker run -v`
// create them implicitly; we create first so a permission error is a
// provision failure, not a mystery start. Never `docker volume rm`.
func ensureNamedVolumes(ctx context.Context, vols []VolumeMount) error {
	for _, v := range vols {
		if err := validateVolumeMount(v); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "docker", "volume", "create", "--", v.Name)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("docker volume create: %s", truncate(string(out), 300))
		}
	}
	return nil
}

// RemoveVolume deletes a Forge-owned named volume.
//
// Called by the API after the operator deletes the volume declaration
// (or the application) — never by the deploy pipeline. A missing
// volume is success. In-use is an error so a live or rolling
// container cannot lose its mount under it. Host paths are rejected
// by the name check.
func (HostDocker) RemoveVolume(ctx context.Context, name string) error {
	if !dockerVolumeNamePattern.MatchString(strings.TrimSpace(name)) {
		return fmt.Errorf("invalid volume name")
	}
	cmd := exec.CommandContext(ctx, "docker", "volume", "rm", "--", name)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.ToLower(string(out))
	if strings.Contains(msg, "no such volume") || strings.Contains(msg, "not found") {
		return nil
	}
	if strings.Contains(msg, "in use") || strings.Contains(msg, "being used") {
		return fmt.Errorf("volume is in use")
	}
	return fmt.Errorf("docker volume rm: %s", truncate(string(out), 300))
}

func (HostDocker) Stop(ctx context.Context, containerName string) error {
	if err := validateContainerName(containerName); err != nil {
		return err
	}
	// Best-effort: a missing container is not a pipeline failure.
	// -t 2: default docker stop waits 10s for SIGTERM. That outlived
	// the HTTP timeout and skipped persisting STOPPED (LIVE + dead).
	// `docker rm` without `-v`: named volumes must survive rolling
	// cutover, restart, rollback, and failed deploys. Only operator
	// volume delete (RemoveVolume) may destroy data.
	stop := exec.CommandContext(ctx, "docker", "stop", "-t", "2", "--", containerName)
	_ = stop.Run()
	rm := exec.CommandContext(ctx, "docker", "rm", "-f", "--", containerName)
	_ = rm.Run()
	return nil
}

func (HostDocker) Logs(ctx context.Context, containerName string, tail int) (string, error) {
	if err := validateContainerName(containerName); err != nil {
		return "", err
	}
	if tail < 1 {
		tail = 100
	}
	if tail > 500 {
		tail = 500
	}
	cmd := exec.CommandContext(ctx, "docker", "logs", "-t", "--tail", strconv.Itoa(tail), "--", containerName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker logs: %s", truncate(string(out), 300))
	}
	text := string(out)
	if len(text) > 64*1024 {
		text = text[len(text)-64*1024:]
	}
	return text, nil
}

// dockerLogsFollowArgs is `docker logs -f` for the SSE stream.
//
// -f follows until the context is cancelled. The API owns the deadline
// (client disconnect or a max stream time). -- is the name boundary so
// a crafted container name cannot become another docker flag.
func dockerLogsFollowArgs(containerName string, tail int) ([]string, error) {
	if err := validateContainerName(containerName); err != nil {
		return nil, err
	}
	if tail < 1 {
		tail = 100
	}
	if tail > 500 {
		tail = 500
	}
	return []string{"logs", "-f", "-t", "--tail", strconv.Itoa(tail), "--", containerName}, nil
}

// FollowLogs streams `docker logs -f` lines to write until ctx ends.
//
// This is the Phase 4 live-tail. It is still an operator control-plane
// read, not a privileged host agent. write must not block forever —
// a stuck SSE client should cancel ctx. Lines are not redacted: they
// are whatever the workload printed. Authorization happens in HTTP.
func (HostDocker) FollowLogs(ctx context.Context, containerName string, tail int, write func(line string) error) error {
	args, err := dockerLogsFollowArgs(containerName, tail)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return fmt.Errorf("docker logs follow: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		_ = pw.Close()
	}()

	scanner := bufio.NewScanner(pr)
	// App log lines can be large; the default 64KiB token is tight.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil
		}
		if err := write(scanner.Text()); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("docker logs follow read: %w", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		return nil
	}
	return nil
}

func prepareDockerfile(dir, kind string) error {
	// Re-inspect the confined tree. The worker already ran detect.Tree;
	// doing it again keeps Builder’s signature (kind string) stable and
	// ensures the recipe matches the files we are about to COPY.
	spec, err := detect.Tree(dir)
	if err != nil {
		if kind != "" {
			return fmt.Errorf("docker build: %w", err)
		}
		return err
	}
	if err := writeExtraFiles(dir, spec.ExtraFiles); err != nil {
		return err
	}
	generated := spec.GeneratedDockerfile != ""
	if generated {
		// A Dockerfile already in the repo is the operator's recipe.
		// writeIfAbsent refuses to replace it; detection normally
		// takes the Dockerfile pack first, so this is a second guard.
		if err := writeIfAbsent(filepath.Join(dir, "Dockerfile"), spec.GeneratedDockerfile); err != nil {
			return err
		}
	}
	// The ignore file is not a Dockerfile. It only drops VCS metadata
	// and, for a generated recipe, caches that recipe reinstalls.
	return mergeBuildIgnore(dir, spec.Kind, generated)
}

func writeExtraFiles(dir string, files map[string]string) error {
	for name, body := range files {
		// Basenames only. A generated sidecar must not escape the
		// confined build directory via ../ or a slash.
		if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
			return fmt.Errorf("docker build: refused generated file %q", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func writeIfAbsent(path, body string) error {
	// O_EXCL makes "absent" mean no directory entry at all. Stat follows
	// links, so a dangling one looked absent and the write created its
	// target.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(body)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func validateImageName(name string) error {
	if name == "" || strings.ContainsAny(name, " \t\n/:@") {
		return fmt.Errorf("invalid image name")
	}
	return nil
}

func validateContainerName(name string) error {
	if name == "" || strings.ContainsAny(name, " \t\n/") {
		return fmt.Errorf("invalid container name")
	}
	return nil
}

func validateEnvPair(p EnvPair) error {
	if p.Key == "" || !envKeyPattern.MatchString(p.Key) {
		return fmt.Errorf("invalid env key")
	}
	if strings.EqualFold(p.Key, "PORT") || strings.EqualFold(p.Key, "HOST") {
		return fmt.Errorf("%s is reserved by Forge", strings.ToUpper(p.Key))
	}
	if strings.HasPrefix(strings.ToUpper(p.Key), "FORGE_") {
		return fmt.Errorf("FORGE_ keys are reserved")
	}
	if strings.ContainsAny(p.Value, "\x00\r\n") {
		return fmt.Errorf("invalid env value")
	}
	if len(p.Value) > 4096 {
		return fmt.Errorf("env value too long")
	}
	return nil
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate port: %w", err)
	}
	defer l.Close()
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("allocate port: unexpected addr")
	}
	return addr.Port, nil
}

// HealthGET polls http://127.0.0.1:{port}/ until a 2xx or timeout.
// The worker is on the host, so loopback is the published mapping.
// This is a one-shot deploy gate. After LIVE, the API must not keep
// GETting the app — that would flood docker logs with control-plane probes.
func HealthGET(ctx context.Context, port int, timeout time.Duration) error {
	return HealthGETPath(ctx, port, "/", timeout)
}

// HealthGETPath is HealthGET with an operator-configured path.
//
// path is appended to loopback; it is never used as a full URL. The
// store already rejected "://". We reject it again so a corrupted
// health_path cannot turn this probe into SSRF.
func HealthGETPath(ctx context.Context, port int, path string, timeout time.Duration) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("health: invalid port")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "://") || strings.ContainsAny(path, "\r\n\x00 ") {
		return fmt.Errorf("health: invalid path")
	}
	return ProbeHTTP(ctx, Probe{Port: port, Path: path, Timeout: timeout})
}
