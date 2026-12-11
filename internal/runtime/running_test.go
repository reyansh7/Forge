package runtime

import (
	"context"
	"os/exec"
	"testing"
)

// An unreachable daemon says nothing about the container. Reporting "not
// running" makes the API mark a healthy deployment stopped.
func TestRunningReportsDaemonFailure(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	if _, err := (HostDocker{}).Running(context.Background(), "forge-app"); err == nil {
		t.Fatal("expected an error when the daemon cannot be reached")
	}
}

func TestRunningMissingContainerIsNotAnError(t *testing.T) {
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("docker daemon not available")
	}
	ok, err := (HostDocker{}).Running(context.Background(), "forge-test-no-such-container")
	if err != nil || ok {
		t.Fatalf("running = %v, err = %v", ok, err)
	}
}
