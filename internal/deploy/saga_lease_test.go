package deploy

import (
	"context"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/store"
)

// leasedSaga enforces the ownership rule of Postgres.UpdateOwnedDeployment:
// a worker may only write a row it holds a lease on.
type leasedSaga struct {
	*sagaMem
	leased bool
}

func (s *leasedSaga) AcquireLease(_ context.Context, _, jobID, nodeID string, _ time.Duration) (store.Deployment, error) {
	if s.leased || s.dep.Status != store.StatusQueued || s.dep.ActiveJobID != jobID {
		return store.Deployment{}, store.ErrLeaseLost
	}
	s.leased = true
	s.dep.NodeID = nodeID
	return s.dep, nil
}

func (s *leasedSaga) RenewLease(context.Context, string, string, string, time.Duration) error {
	return nil
}

func (s *leasedSaga) UpdateOwnedDeployment(ctx context.Context, d store.Deployment) error {
	if !s.leased {
		return store.ErrLeaseLost
	}
	return s.UpdateDeployment(ctx, d)
}

// On a real worker (NodeID set) a service whose dependency failed must end up
// failed, not stay queued forever.
func TestDependencyFailureMarksDeploymentFailedOnLeasingWorker(t *testing.T) {
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const aid = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2"
	st := &leasedSaga{sagaMem: &sagaMem{
		mem: &mem{
			app: store.Application{ID: aid, Name: "frontend", RepositoryURL: store.SampleHelloURL},
			dep: store.Deployment{ID: id, ApplicationID: aid, Status: store.StatusQueued, ActiveJobID: "j1"},
		},
		view: store.SagaView{InSaga: true, ServiceName: "frontend", Siblings: []store.SagaSibling{
			{Name: "frontend", Status: "queued"},
			{Name: "api", Status: string(store.StatusFailed)},
		}},
	}}
	h := Handler{
		Store: st, Fetcher: stubFetch{}, Builder: boomBuild{}, Runner: &stubRun{}, Router: &stubRouter{},
		NodeID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee9",
	}
	if dependencyFailed(st.view) == "" {
		t.Fatal("fixture: the view must report a failed dependency")
	}
	if err := h.Handle(context.Background(), testJob(id)); err != nil {
		t.Logf("handle: %v", err)
	}
	if st.dep.Status != store.StatusFailed {
		t.Fatalf("status = %q, want failed", st.dep.Status)
	}
}
