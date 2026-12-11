package deploy

import (
	"context"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

type portRun struct {
	*stubRun
	port int
}

func (p *portRun) Run(ctx context.Context, image, name string, env []runtime.EnvPair, port int, vols []runtime.VolumeMount) (runtime.Instance, error) {
	p.port = port
	return p.stubRun.Run(ctx, image, name, env, port, vols)
}

// A rolled-back image listens where it always did, not on Forge's default.
func TestHandlerRollbackKeepsListenPort(t *testing.T) {
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const aid = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2"
	st := &mem{
		app: store.Application{ID: aid, Name: "app", RepositoryURL: store.SampleHelloURL, HealthPath: "/"},
		dep: store.Deployment{
			ID: id, ApplicationID: aid, Status: store.StatusQueued, RollbackOf: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeef",
			ImageName: "forge-app-old", RuntimeKind: "dockerfile",
			ListenPort: 3000, PortSource: "dockerfile_expose", RuntimeType: "static",
		},
	}
	run := &portRun{stubRun: &stubRun{}}
	h := Handler{
		Store: st, Fetcher: boomFetch{}, Builder: boomBuild{}, Runner: run, Router: &stubRouter{},
		Health: func(context.Context, int, time.Duration) error { return nil },
	}
	if err := h.Handle(context.Background(), testJob(id)); err != nil {
		t.Fatal(err)
	}
	if run.port != 3000 || st.dep.ListenPort != 3000 || st.dep.PortSource != "dockerfile_expose" || st.dep.RuntimeType != "static" {
		t.Fatalf("ran on %d; stored listen_port = %d, port_source = %q, runtime_type = %q", run.port, st.dep.ListenPort, st.dep.PortSource, st.dep.RuntimeType)
	}
}
