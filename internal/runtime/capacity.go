package runtime

// Host capacity: what protects one small server from the workloads on
// it. Admission refuses a container that would overcommit memory,
// Persist brings a promoted release back after a reboot, and
// PruneImages keeps the disk from filling. All three ask Docker rather
// than keeping a second set of books that could drift from it.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ErrNoMemory means the container was not started because the host's
// workload budget is already committed.
var ErrNoMemory = errors.New("not enough memory on this server")

// admitMu makes "count what is committed" and "docker run" one step.
// Without it two jobs could each see room for one and both start.
var admitMu sync.Mutex

// cgroupRoot is where the unified cgroup hierarchy is mounted. Tests
// replace it.
var cgroupRoot = "/sys/fs/cgroup"

// buildLimitActive refuses to build when the build slice has no memory
// limit in the kernel. Docker's builder creates the cgroup itself if
// systemd has not started the slice, and that cgroup is unlimited: the
// build succeeds and nothing says the limit was never there. Only a
// systemd slice is checked; other parents are a development setting.
func buildLimitActive(parent string) error {
	if !strings.HasSuffix(parent, ".slice") {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(cgroupRoot, parent, "memory.max"))
	if err != nil || strings.TrimSpace(string(raw)) == "max" {
		return fmt.Errorf("the build memory limit is not active on this server, so the build was not started. Run: systemctl restart forgebuild-hold.service and then systemctl restart %s", parent)
	}
	return nil
}

func admitMemory(committedMB, needMB, budgetMB int) error {
	if committedMB+needMB <= budgetMB {
		return nil
	}
	free := budgetMB - committedMB
	if free < 0 {
		free = 0
	}
	return fmt.Errorf("%w: this release needs %d MB and %d of %d MB is free for applications. Stop an application or lower a memory limit. The previous live release was not replaced", ErrNoMemory, needMB, free, budgetMB)
}

// CheckCapacity reports whether a container with this memory limit fits.
// The limit is what is counted, not current usage: a quiet application
// may use its whole limit at any moment. A zero budget disables the
// check. The worker calls this before a build so a deploy that cannot
// run does not spend the build.
func (h HostDocker) CheckCapacity(ctx context.Context, memoryMB int) error {
	if h.MemoryBudgetMB <= 0 {
		return nil
	}
	committed, err := committedMemoryMB(ctx)
	if err != nil {
		// Fail closed. Starting blind is how the host runs out of memory.
		return fmt.Errorf("cannot measure committed memory: %w", err)
	}
	return admitMemory(committed, Resources{MemoryMB: memoryMB}.Resolved().MemoryMB, h.MemoryBudgetMB)
}

// admit holds the lock until the returned release, so the caller's
// docker run is counted by the next admission.
func (h HostDocker) admit(ctx context.Context, limits Resources) (func(), error) {
	admitMu.Lock()
	if err := h.CheckCapacity(ctx, limits.MemoryMB); err != nil {
		admitMu.Unlock()
		return nil, err
	}
	return admitMu.Unlock, nil
}

// committedMemoryMB sums the memory limits of every running container.
// Every container on the host counts, not only Forge's: they share the
// same RAM. BuildKit steps are not listed here; the build slice bounds
// them separately.
func committedMemoryMB(ctx context.Context) (int, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-q", "--no-trunc").Output()
	if err != nil {
		return 0, fmt.Errorf("docker ps: %w", err)
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return 0, nil
	}
	args := append([]string{"inspect", "-f", "{{.HostConfig.Memory}}", "--"}, ids...)
	out, err = exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		// A container removed between ps and inspect makes this fail.
		// The deploy fails closed and can be run again.
		return 0, fmt.Errorf("docker inspect: %w", err)
	}
	var total int64
	for _, field := range strings.Fields(string(out)) {
		n, err := strconv.ParseInt(field, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("docker inspect memory %q: %w", field, err)
		}
		total += n
	}
	return int(total >> 20), nil
}

// Persist makes a promoted container come back after a reboot or a
// Docker restart. It is applied only after health passed and traffic
// switched: a restart policy during the health check would hide a
// process that exits at startup. Stop removes the container, so a
// stopped or replaced release does not return.
func (HostDocker) Persist(ctx context.Context, containerName string) error {
	if err := validateContainerName(containerName); err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "docker", "update", "--restart", "unless-stopped", "--", containerName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker update: %s", truncate(string(out), 300))
	}
	return nil
}

// appImagePrefix is the repository name every Forge-built image starts
// with. PruneImages never removes anything else.
const appImagePrefix = "forge-app-"

// PruneImages removes Forge application images that are not in the keep
// set, then week-old build cache and untagged layers.
//
// keep is called after the images are listed. A deployment row exists
// before its image does, so anything listed here that is still wanted is
// already visible to keep; a build that starts later is not listed.
// Removal is never forced: Docker refuses an image a container uses.
// Volumes are not touched.
func (HostDocker) PruneImages(ctx context.Context, keep func(context.Context) (map[string]bool, error)) (int, error) {
	out, err := exec.CommandContext(ctx, "docker", "image", "ls", "--format", "{{.Repository}}:{{.Tag}}", "--filter", "reference="+appImagePrefix+"*").Output()
	if err != nil {
		return 0, fmt.Errorf("docker image ls: %w", err)
	}
	wanted, err := keep(ctx)
	if err != nil {
		// Without the keep set every image looks unused. Remove nothing.
		return 0, fmt.Errorf("list retained images: %w", err)
	}
	removed := 0
	for _, ref := range strings.Fields(string(out)) {
		name, _, _ := strings.Cut(ref, ":")
		if !strings.HasPrefix(name, appImagePrefix) || wanted[name] || validateImageName(name) != nil {
			continue
		}
		if err := exec.CommandContext(ctx, "docker", "image", "rm", "--", ref).Run(); err == nil {
			removed++
		}
	}
	for _, args := range [][]string{
		{"builder", "prune", "-f", "--filter", "until=168h"},
		{"image", "prune", "-f"},
	} {
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			return removed, fmt.Errorf("docker %s prune: %s", args[0], truncate(string(out), 300))
		}
	}
	return removed, nil
}
