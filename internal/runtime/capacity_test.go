package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdmitMemory(t *testing.T) {
	if err := admitMemory(3000, 1000, 4000); err != nil {
		t.Fatalf("exactly the budget must fit: %v", err)
	}
	err := admitMemory(3000, 1001, 4000)
	if !errors.Is(err, ErrNoMemory) {
		t.Fatalf("over budget = %v, want ErrNoMemory", err)
	}
	if !strings.Contains(err.Error(), "1001 MB and 1000 of 4000 MB") {
		t.Fatalf("message does not say what is free: %v", err)
	}
	if err := admitMemory(5000, 64, 4000); err == nil || !strings.Contains(err.Error(), "0 of 4000 MB") {
		t.Fatalf("already overcommitted = %v", err)
	}
}

// A slice systemd has not started has no limit; building then would be
// unbounded and silent.
func TestBuildLimitActive(t *testing.T) {
	root := t.TempDir()
	old := cgroupRoot
	cgroupRoot = root
	t.Cleanup(func() { cgroupRoot = old })
	if err := buildLimitActive(""); err != nil {
		t.Fatal(err)
	}
	if err := buildLimitActive("x.slice"); err == nil {
		t.Fatal("a missing cgroup must refuse the build")
	}
	if err := os.MkdirAll(filepath.Join(root, "x.slice"), 0o700); err != nil {
		t.Fatal(err)
	}
	for value, ok := range map[string]bool{"max\n": false, "3221225472\n": true} {
		if err := os.WriteFile(filepath.Join(root, "x.slice", "memory.max"), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := buildLimitActive("x.slice"); (err == nil) != ok {
			t.Fatalf("memory.max %q: err = %v", value, err)
		}
	}
}

// A zero budget must not touch Docker: development hosts and unit tests
// run without one.
func TestCheckCapacityDisabled(t *testing.T) {
	if err := (HostDocker{}).CheckCapacity(context.Background(), 1<<20); err != nil {
		t.Fatal(err)
	}
}
