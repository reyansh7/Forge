package deploy

import (
	"context"
	"testing"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

// limitRecorder is a Runner that supports limits, as HostDocker does, and
// remembers the Resources it was given.
type limitRecorder struct {
	stubRun
	got runtime.Resources
}

func (l *limitRecorder) RunLimited(_ context.Context, _, _ string, _ []runtime.EnvPair, _ int, _ []runtime.VolumeMount, limits runtime.Resources) (runtime.Instance, error) {
	l.got = limits
	return runtime.Instance{ContainerID: "cid", HostPort: 49152}, nil
}

// The usage sampler finds a container by its Forge labels, so the saga must
// hand the runner this deployment's id and this worker's node id.
func TestStartContainerPassesDeploymentIdentity(t *testing.T) {
	const dep = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"
	const node = "9a8b7c6d-1111-4222-8333-444455556666"
	rec := &limitRecorder{}
	h := Handler{Runner: rec, NodeID: node}

	_, _, err := h.startContainer(context.Background(), store.Deployment{ID: dep}, store.Application{Name: "web"}, nil, 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec.got.Identity.DeploymentID != dep || rec.got.Identity.NodeID != node {
		t.Fatalf("runner got identity %+v", rec.got.Identity)
	}
}
