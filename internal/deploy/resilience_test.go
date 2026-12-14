package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

const (
	resDeployment = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	resProject    = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee1"
	resApp        = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2"
)

func resilienceStore() *mem {
	return &mem{
		app: store.Application{ID: resApp, ProjectID: resProject, Name: "app", RepositoryURL: store.SampleHelloURL, MemoryMB: 512},
		dep: store.Deployment{ID: resDeployment, ProjectID: resProject, ApplicationID: resApp, Status: store.StatusQueued, ActiveJobID: "j1"},
	}
}

type fullRun struct{ *stubRun }

func (fullRun) CheckCapacity(_ context.Context, mb int) error {
	return runtime.ErrNoMemory
}

// A deploy that cannot fit is refused before the build is paid for.
func TestHandlerRefusesBeforeBuildWhenFull(t *testing.T) {
	st := resilienceStore()
	h := Handler{Store: st, Fetcher: stubFetch{}, Builder: boomBuild{}, Runner: fullRun{&stubRun{}}, Router: &stubRouter{}}
	_ = h.Handle(context.Background(), testJob(resDeployment))
	if st.dep.Status != store.StatusFailed || !strings.Contains(st.dep.ErrorMessage, "not enough memory") {
		t.Fatalf("status = %q, message = %q", st.dep.Status, st.dep.ErrorMessage)
	}
}

type hungBuild struct{}

func (hungBuild) Build(ctx context.Context, _, _, _ string, _ []runtime.EnvPair) (string, error) {
	<-ctx.Done()
	return "", errors.New("signal: killed")
}

func TestHandlerStopsHungBuild(t *testing.T) {
	st := resilienceStore()
	h := Handler{Store: st, Fetcher: stubFetch{}, Builder: hungBuild{}, Runner: &stubRun{}, Router: &stubRouter{}, BuildTimeout: 100 * time.Millisecond}
	_ = h.Handle(context.Background(), testJob(resDeployment))
	if st.dep.Status != store.StatusFailed || !strings.Contains(st.dep.ErrorMessage, "did not finish within") {
		t.Fatalf("status = %q, message = %q", st.dep.Status, st.dep.ErrorMessage)
	}
}

type persistRun struct {
	*stubRun
	persisted *[]string
}

func (p persistRun) Persist(_ context.Context, name string) error {
	*p.persisted = append(*p.persisted, name)
	return nil
}

func TestPersistLiveCoversOnlyThisNode(t *testing.T) {
	st := resilienceStore()
	st.dep.Status, st.dep.NodeID, st.dep.ContainerName = store.StatusLive, "other-node", "forge-app-x"
	var got []string
	h := Handler{Store: st, Runner: persistRun{&stubRun{}, &got}, NodeID: "this-node"}
	if err := h.PersistLive(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("persisted another node's container: %v", got)
	}
}
