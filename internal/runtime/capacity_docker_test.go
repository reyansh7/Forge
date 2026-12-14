package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These run against a real daemon, because what they check is Docker's
// behaviour, not ours. FORGE_TEST_DOCKER=1 opts in.
func dockerForTest(t *testing.T) context.Context {
	t.Helper()
	if os.Getenv("FORGE_TEST_DOCKER") != "1" {
		t.Skip("set FORGE_TEST_DOCKER=1 to run against a real Docker daemon")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func docker(t *testing.T, ctx context.Context, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestDockerAdmissionRefusesAndPersistSurvives(t *testing.T) {
	ctx := dockerForTest(t)
	const name = "forge-capacity-test"
	_ = exec.Command("docker", "rm", "-f", name).Run()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	docker(t, ctx, "run", "-d", "--name", name, "--memory", "64m", "--memory-swap", "64m", "alpine:3.20", "sleep", "120")

	committed, err := committedMemoryMB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if committed < 64 {
		t.Fatalf("committed = %d, want at least the 64 MB just started", committed)
	}
	h := HostDocker{MemoryBudgetMB: committed + 100}
	if err := h.CheckCapacity(ctx, 100); err != nil {
		t.Fatalf("100 MB should fit: %v", err)
	}
	if err := h.CheckCapacity(ctx, 101); !errors.Is(err, ErrNoMemory) {
		t.Fatalf("101 MB = %v, want ErrNoMemory", err)
	}
	if err := h.Persist(ctx, name); err != nil {
		t.Fatal(err)
	}
	if got := docker(t, ctx, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", name); got != "unless-stopped" {
		t.Fatalf("restart policy = %q", got)
	}
}

func TestDockerPruneImagesKeepsWantedAndUsed(t *testing.T) {
	// Pruning also removes dangling images and old build cache that have
	// nothing to do with Forge, so it needs a daemon you can spare.
	if os.Getenv("FORGE_TEST_PRUNE") != "1" {
		t.Skip("set FORGE_TEST_PRUNE=1 on a disposable Docker daemon: this removes dangling images and build cache")
	}
	ctx := dockerForTest(t)
	dir := t.TempDir()
	const keep, used, stale = "forge-app-prunetestkeep", "forge-app-prunetestused", "forge-app-prunetestold"
	const ctr = "forge-prune-test"
	cleanup := func() {
		_ = exec.Command("docker", "rm", "-f", ctr).Run()
		_ = exec.Command("docker", "image", "rm", keep, used, stale).Run()
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, img := range []string{keep, used, stale} {
		if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine:3.20\nRUN echo "+img+" > /n\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		docker(t, ctx, "build", "-q", "-t", img, dir)
	}
	docker(t, ctx, "run", "-d", "--name", ctr, used, "sleep", "120")

	// Every other forge-app image on this machine is declared wanted, so
	// the test cannot delete a developer's own builds.
	wanted := map[string]bool{keep: true}
	for _, ref := range strings.Fields(docker(t, ctx, "image", "ls", "--format", "{{.Repository}}", "--filter", "reference=forge-app-*")) {
		if ref != stale && ref != used {
			wanted[ref] = true
		}
	}
	removed, err := HostDocker{}.PruneImages(ctx, func(context.Context) (map[string]bool, error) { return wanted, nil })
	if err != nil {
		t.Fatal(err)
	}
	left := docker(t, ctx, "image", "ls", "--format", "{{.Repository}}")
	if removed != 1 || strings.Contains(left, stale) || !strings.Contains(left, keep) || !strings.Contains(left, used) {
		t.Fatalf("removed = %d, images left:\n%s", removed, left)
	}
}

func TestDockerPruneImagesRemovesNothingWithoutKeepSet(t *testing.T) {
	// Pruning also removes dangling images and old build cache that have
	// nothing to do with Forge, so it needs a daemon you can spare.
	if os.Getenv("FORGE_TEST_PRUNE") != "1" {
		t.Skip("set FORGE_TEST_PRUNE=1 on a disposable Docker daemon: this removes dangling images and build cache")
	}
	ctx := dockerForTest(t)
	removed, err := HostDocker{}.PruneImages(ctx, func(context.Context) (map[string]bool, error) {
		return nil, errors.New("database is down")
	})
	if err == nil || removed != 0 {
		t.Fatalf("removed = %d, err = %v; must remove nothing", removed, err)
	}
}

// The build limit is the server's systemd slice, so this runs only where
// one exists: FORGE_TEST_BUILD_CGROUP names it.
func TestDockerBuildIsKilledAtTheCgroupLimit(t *testing.T) {
	ctx := dockerForTest(t)
	parent := os.Getenv("FORGE_TEST_BUILD_CGROUP")
	if parent == "" {
		t.Skip("set FORGE_TEST_BUILD_CGROUP to a memory-limited cgroup parent")
	}
	dir := t.TempDir()
	// tail buffers an endless line. One gives up near 2 GB by itself, so two
	// run together to pass the limit.
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine:3.20\nARG N\nRUN tail /dev/zero & a=$!; tail /dev/zero & wait $a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := HostDocker{BuildCgroupParent: parent}.Build(ctx, dir, "forge-app-oomtest", "dockerfile", nil)
	if err == nil {
		_ = exec.Command("docker", "image", "rm", "forge-app-oomtest").Run()
		t.Fatal("a build that allocates without bound succeeded")
	}
	if !strings.Contains(err.Error(), "was killed") {
		t.Fatalf("err = %v", err)
	}
}
