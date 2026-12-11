package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

// linkOrSkip creates a symlink, or skips on hosts that forbid it (Windows
// without Developer Mode). These tests are meaningful on Linux.
func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks not permitted on this host: ", err)
	}
}

// A committed symlink must not turn root_directory into a host directory.
func TestConfineRootRejectsSymlinkOutOfClone(t *testing.T) {
	base := t.TempDir()
	clone := filepath.Join(base, "clone")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{clone, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	linkOrSkip(t, outside, filepath.Join(clone, "apps"))
	if got, err := ConfineRoot(clone, "apps"); err == nil {
		t.Fatalf("ConfineRoot accepted %q outside the clone", got)
	}
}

// A dangling Dockerfile link looks absent to Stat, so a plain write would
// create its target.
func TestWriteIfAbsentDoesNotWriteThroughSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "planted")
	link := filepath.Join(base, "Dockerfile")
	linkOrSkip(t, target, link)
	if err := writeIfAbsent(link, "FROM scratch\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("the link target was created (lstat err = %v)", err)
	}
}

// Links that stay inside the repository are normal and keep working.
func TestRefuseEscapingSymlinksAllowsInternalLinks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg", "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkOrSkip(t, "pkg/web", filepath.Join(root, "web"))
	linkOrSkip(t, "../../README.md", filepath.Join(root, "pkg", "web", "README.md"))
	if err := RefuseEscapingSymlinks(root); err != nil {
		t.Fatal(err)
	}
}

// A loop must end in an error rather than hang the worker.
func TestRefuseEscapingSymlinksRejectsLoop(t *testing.T) {
	root := t.TempDir()
	linkOrSkip(t, "b", filepath.Join(root, "a"))
	linkOrSkip(t, "a", filepath.Join(root, "b"))
	if err := RefuseEscapingSymlinks(root); err == nil {
		t.Fatal("expected an error for a symlink loop")
	}
}
