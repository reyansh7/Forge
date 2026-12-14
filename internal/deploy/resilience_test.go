package deploy

import (
	"context"
	"errors"
	"strings"
	"sync"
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

// emptySaga is a rollout with nothing promoted yet.
type emptySaga struct {
	Store
	sagaStore
}

func (emptySaga) SagaView(context.Context, string) (store.SagaView, error) {
	return store.SagaView{InSaga: true}, nil
}

// Compensation restores a LIVE row and then its route. It must hold the lock
// the periodic reconcile takes, or the reconcile can apply the older set.
func TestCompensationWaitsForTheRouteLock(t *testing.T) {
	var mu sync.Mutex
	h := Handler{Store: emptySaga{}, RouteMu: &mu}
	mu.Lock()
	done := make(chan struct{})
	go func() { h.compensate(context.Background(), "x"); close(done) }()
	select {
	case <-done:
		t.Fatal("compensation ran while the route lock was held")
	case <-time.After(200 * time.Millisecond):
	}
	mu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("compensation never finished")
	}
}

// lockedSaga is a rollout around the in-memory store whose cutover can fail.
type lockedSaga struct {
	*mem
	cutover error
}

func (lockedSaga) SagaView(context.Context, string) (store.SagaView, error) {
	return store.SagaView{InSaga: true, ProjectID: resProject, RolloutID: resProject}, nil
}
func (lockedSaga) MarkPromoted(context.Context, string, string) error { return nil }
func (lockedSaga) CommitIfReady(context.Context, string) ([]store.Deployment, bool, error) {
	return nil, false, nil
}
func (lockedSaga) RecordCompensation(context.Context, string, string, string) error { return nil }
func (lockedSaga) RestorePrevious(context.Context, string, string) error            { return nil }
func (lockedSaga) SetBuildPackage(context.Context, string, string) error            { return nil }
func (s lockedSaga) CutoverLive(ctx context.Context, d store.Deployment) ([]store.Deployment, error) {
	if s.cutover != nil {
		return nil, s.cutover
	}
	return s.mem.CutoverLive(ctx, d)
}

// A failure while the route lock is held goes on to compensate, which takes
// the same lock. Holding on to it would hang the worker and every reconcile.
func TestFailedTrafficSwitchReleasesTheRouteLock(t *testing.T) {
	boom := errors.New("boom")
	for name, c := range map[string]struct{ route, cutover error }{
		"route":   {route: boom},
		"cutover": {cutover: boom},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			st := resilienceStore()
			st.app.MemoryMB = 0 // joinRun starts without limits
			h := Handler{
				Store: lockedSaga{mem: st, cutover: c.cutover}, Fetcher: stubFetch{}, Builder: stubBuild{},
				Runner: &joinRun{stubRun: &stubRun{}}, Router: &stubRouter{err: c.route}, RouteMu: &mu,
				Health: func(context.Context, int, time.Duration) error { return nil },
			}
			done := make(chan error, 1)
			go func() { done <- h.Handle(context.Background(), testJob(resDeployment)) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the deployment deadlocked on the route lock")
			}
			if st.dep.Status != store.StatusFailed || !strings.Contains(st.dep.ErrorMessage, "boom") {
				t.Fatalf("status %q: %s", st.dep.Status, st.dep.ErrorMessage)
			}
			if !mu.TryLock() {
				t.Fatal("the route lock is still held")
			}
		})
	}
}
