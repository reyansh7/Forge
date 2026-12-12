package deploy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

// linkFetch stands in for a clone of a repository that committed symlinks.
type linkFetch struct {
	links map[string]string // path inside the clone -> link target
}

func (f linkFetch) Fetch(_ context.Context, _, dest string) error {
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dest, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		return err
	}
	for name, target := range f.links {
		if err := os.Symlink(target, filepath.Join(dest, name)); err != nil {
			return err
		}
	}
	return nil
}

type countingBuild struct{ calls *int }

func (b countingBuild) Build(context.Context, string, string, string, []runtime.EnvPair) (string, error) {
	*b.calls++
	return "", nil
}

// A repository whose links leave the workspace must stop in detecting: before
// the worker writes into the tree and before Docker reads it.
func TestHandlerRefusesSymlinkOutOfWorkspace(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink("x", probe); err != nil {
		t.Skip("symlinks not permitted on this host: ", err)
	}
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")

	tests := []struct {
		name  string
		root  string
		links map[string]string
	}{
		{name: "root_directory is a link to a host directory", root: "apps", links: map[string]string{"apps": outside}},
		{name: "generated file is a link to a host file", links: map[string]string{".forge-build-package": canary}},
		{name: "relative link climbs out", links: map[string]string{"data": "../../../etc"}},
		// Textually "here/../x" stays inside; the filesystem follows "here"
		// first and then climbs above the clone.
		{name: "dangling link escapes through another link", links: map[string]string{"here": ".", "later": "here/../not-yet-created"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			// ./cmd/api makes the worker write .forge-build-package.
			st := &mem{
				app: store.Application{ID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2", Name: "app", RepositoryURL: store.SampleHelloURL, RootDirectory: tc.root, BuildPackage: "./cmd/api"},
				dep: store.Deployment{ID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", ApplicationID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2", Status: store.StatusQueued},
			}
			// A buildable host directory: without the check it would be
			// written into and handed to docker build.
			if err := os.WriteFile(filepath.Join(outside, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			builds := 0
			h := Handler{Store: st, Fetcher: linkFetch{links: tc.links}, Builder: countingBuild{calls: &builds}, Runner: &stubRun{}, Router: &stubRouter{}, WorkspaceDir: t.TempDir(),
				Health: func(context.Context, int, time.Duration) error { return nil }}
			_ = h.Handle(context.Background(), testJob(st.dep.ID))

			if got, err := os.ReadFile(canary); err != nil || string(got) != "original" {
				t.Fatalf("a file outside the workspace was changed to %q (err = %v)", got, err)
			}
			if _, err := os.Lstat(filepath.Join(outside, ".forge-build-package")); !os.IsNotExist(err) {
				t.Fatalf("a file was created outside the workspace (lstat err = %v)", err)
			}
			if builds != 0 {
				t.Fatal("docker build ran on a tree with an escaping symlink")
			}
			if st.dep.Status != store.StatusFailed || st.dep.FailedStage != string(store.StatusDetecting) {
				t.Fatalf("status = %q, stage = %q", st.dep.Status, st.dep.FailedStage)
			}
		})
	}
}
