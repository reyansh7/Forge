package backup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoreIntoSeparateDatabase(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "exec", "forge-postgres-1", "pg_isready", "-U", "forge", "-d", "forge").Run(); err != nil {
		t.Skip("forge-postgres-1 is not accepting connections")
	}
	const drill = "forge_restore_drill"
	drop := func() {
		_ = exec.CommandContext(context.Background(), "docker", "exec", "forge-postgres-1",
			"psql", "-U", "forge", "-d", "postgres", "-c", "DROP DATABASE IF EXISTS "+drill).Run()
	}
	drop()
	t.Cleanup(drop)
	if out, err := exec.CommandContext(ctx, "docker", "exec", "forge-postgres-1",
		"psql", "-U", "forge", "-d", "postgres", "-c", "CREATE DATABASE "+drill).CombinedOutput(); err != nil {
		t.Fatalf("create drill database: %v %s", err, out)
	}
	dest := filepath.Join(t.TempDir(), "forge.sql")
	dump := exec.CommandContext(ctx, "docker", "exec", "forge-postgres-1",
		"pg_dump", "-U", "forge", "--no-owner", "--no-acl", "forge")
	raw, err := dump.Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	restore := exec.CommandContext(ctx, "docker", "exec", "-i", "forge-postgres-1",
		"psql", "-U", "forge", "-d", drill, "-v", "ON_ERROR_STOP=1")
	f, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	restore.Stdin = f
	if out, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("restore: %v %s", err, out)
	}
	count := exec.CommandContext(ctx, "docker", "exec", "forge-postgres-1",
		"psql", "-U", "forge", "-d", drill, "-tAc", "SELECT count(*) FROM schema_migrations")
	out, err := count.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) == "" || strings.TrimSpace(string(out)) == "0" {
		t.Fatalf("restored schema_migrations = %q", out)
	}
}
