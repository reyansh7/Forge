package deploy

// Protections for a single small server: refuse work that cannot fit,
// bring live releases back after a reboot, keep Caddy's routes in step
// with the database, and remove images nothing needs.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

// capacityChecker and persister are optional Runner abilities, so test
// stubs that only run and stop need no changes.
type capacityChecker interface {
	CheckCapacity(ctx context.Context, memoryMB int) error
}

type persister interface {
	Persist(ctx context.Context, containerName string) error
}

func (h Handler) preflight(ctx context.Context, app store.Application) error {
	if h.MinFreeDiskMB > 0 {
		if free, ok := runtime.FreeDiskMB("/"); ok && free < h.MinFreeDiskMB {
			return fmt.Errorf("not enough disk space on this server: %d MB free, %d MB required to build. The previous live release was not replaced", free, h.MinFreeDiskMB)
		}
	}
	if c, ok := h.Runner.(capacityChecker); ok {
		return c.CheckCapacity(ctx, app.MemoryMB)
	}
	return nil
}

// persistContainer is best-effort. The release is already live; a
// failure only means it would not return after a reboot, and Reconcile
// tries again at the next worker start.
func (h Handler) persistContainer(ctx context.Context, d store.Deployment) {
	p, ok := h.Runner.(persister)
	if !ok {
		return
	}
	name := runtime.ResolveContainerName(d.ID, d.ContainerName)
	if err := p.Persist(ctx, name); err != nil {
		h.log().Error("set restart policy failed", "deployment_id", d.ID, "container", name, "err", err)
	}
}

// lockRoutes returns an unlock that is safe to call twice.
func (h Handler) lockRoutes() func() {
	if h.RouteMu == nil {
		return func() {}
	}
	h.RouteMu.Lock()
	var once sync.Once
	return func() { once.Do(h.RouteMu.Unlock) }
}

// ReconcileRoutes applies the LIVE rows to Caddy. Caddy keeps its
// configuration in memory, so a Caddy restart drops every application
// route until someone applies it again. An unchanged configuration is
// not reloaded by Caddy, so repeating this is cheap.
func (h Handler) ReconcileRoutes(ctx context.Context) error {
	unlock := h.lockRoutes()
	defer unlock()
	return h.restoreRoutes(ctx)
}

// PersistLive re-applies the restart policy to this node's live
// releases. It covers a worker that died between cutover and Persist.
func (h Handler) PersistLive(ctx context.Context) error {
	live, err := h.Store.ListLiveDeployments(ctx)
	if err != nil {
		return err
	}
	for _, d := range live {
		if d.NodeID == "" || d.NodeID == h.NodeID {
			h.persistContainer(ctx, d)
		}
	}
	return nil
}

// RunEvery calls fn now and on each tick until ctx ends.
func RunEvery(ctx context.Context, every time.Duration, fn func(context.Context)) {
	fn(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn(ctx)
		}
	}
}
