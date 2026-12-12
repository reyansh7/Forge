package runtime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A repository may commit symlinks, and git recreates them on the worker
// host. Detection, the generated Dockerfile, the env file and docker build
// all read or write paths inside that tree, before any container isolation
// exists. One link pointing outside turns each of those into access to the
// worker's own files.

// maxLinkHops bounds link chains and loops, like the kernel's own limit.
const maxLinkHops = 40

var errLinkEscapes = errors.New("symlink leaves the repository")

// RefuseEscapingSymlinks fails if any symlink under root resolves to a
// location outside it. It is the single gate: it runs once after fetch, so
// that no later reader or writer has to think about links. Links that stay
// inside the repository are allowed.
func RefuseEscapingSymlinks(root string) error {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	// WalkDir reports a symlink as an entry and does not descend into it,
	// so the walk itself cannot leave base.
	return filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return fmt.Errorf("fetch: %w", err)
		}
		if err := resolveInside(base, rel); err != nil {
			// Only the link's own path is reported. Its target is a
			// location on this host that the repository chose to probe.
			return fmt.Errorf("fetch: %q: %w. Forge does not follow links outside the clone; replace it with a regular file or a relative link inside the repository", filepath.ToSlash(rel), err)
		}
		return nil
	})
}

// resolveInside follows rel from base the way the filesystem would and fails
// if the result is outside base. base must already be free of symlinks.
//
// Why not filepath.Clean or EvalSymlinks: Clean collapses "a/.." as text even
// when "a" is itself a link, and EvalSymlinks gives up on a target that does
// not exist yet, which is exactly the case where a write would create it.
func resolveInside(base, rel string) error {
	hops := 0
	end, err := followPath(base, rel, &hops)
	if err != nil {
		return err
	}
	out, err := filepath.Rel(base, end)
	if err != nil || out == ".." || strings.HasPrefix(out, ".."+string(os.PathSeparator)) {
		return errLinkEscapes
	}
	return nil
}

func followPath(cur, path string, hops *int) (string, error) {
	// An absolute link names a location on this host, never a file the
	// repository carries with it.
	if filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "/") {
		return "", errLinkEscapes
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			cur = next
			continue
		case err != nil:
			return "", err
		case info.Mode()&os.ModeSymlink == 0:
			cur = next
			continue
		}
		if *hops++; *hops > maxLinkHops {
			return "", errors.New("too many levels of symlinks")
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if cur, err = followPath(cur, target, hops); err != nil {
			return "", err
		}
	}
	return cur, nil
}
