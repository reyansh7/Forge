// Package usage is the Phase 7.17 container telemetry sampler.
//
// Responsibility: every interval, read CPU, memory and process counts of
// the live containers THIS node started, and store them as a time series.
// It only measures. It never starts, stops, resizes or re-routes a
// container, and it never writes a deployment row: its Store interface
// has no method that could.
//
// Called by: cmd/worker, in its own goroutine beside the node heartbeat.
// Calls: Docker (`docker ps`, `docker stats`) and PostgreSQL
// (container_usage_samples).
//
// Trust: a Docker label says which deployment a container belongs to,
// but an image can declare any label and every container built from it
// inherits it. A label is therefore only a lookup hint. A reading is
// stored only when the labelled deployment is a LIVE row on this node
// whose recorded container id equals the container Docker reported.
//
// Failure: a failed tick is logged and skipped. The next one comes one
// interval later. Telemetry must never be able to hurt a deploy.
//
// Deferred: recommendations (7.18), applying limits (7.19).
package usage

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

// Docker is the slice of the runtime the sampler needs. *runtime.HostDocker
// satisfies it; tests use a fake.
type Docker interface {
	ListLabelled(ctx context.Context) ([]runtime.LabelledContainer, error)
	Stats(ctx context.Context, ids []string) ([]runtime.ContainerUsage, error)
}

// Store is deliberately narrow: read live rows, write samples, prune.
// There is no way to change a deployment through it.
type Store interface {
	ListLiveDeployments(ctx context.Context) ([]store.Deployment, error)
	InsertUsageSamples(ctx context.Context, samples []store.UsageSample) error
	PruneUsage(ctx context.Context, before time.Time) (int64, error)
}

// Sampler holds the dependencies of one node's sampling loop.
type Sampler struct {
	Log       *slog.Logger
	Docker    Docker
	Store     Store
	NodeID    string        // nodes.id of this worker
	Retention time.Duration // samples older than this are pruned
	Now       func() time.Time
}

// Once takes one reading of every verified container and stores it. It
// returns how many samples were stored.
func (s Sampler) Once(ctx context.Context, every time.Duration) (int, error) {
	live, err := s.Store.ListLiveDeployments(ctx)
	if err != nil {
		return 0, fmt.Errorf("list live deployments: %w", err)
	}
	// Only rows this node started and recorded a container id for can
	// vouch for a label.
	mine := make(map[string]store.Deployment)
	for _, d := range live {
		if d.NodeID == s.NodeID && d.ContainerID != "" {
			mine[d.ID] = d
		}
	}
	if len(mine) == 0 {
		return 0, nil
	}
	verified, readings, err := s.read(ctx, mine)
	if err != nil {
		// A container that exits between `docker ps` and `docker stats`
		// makes docker fail the WHOLE stats call, so every other
		// container would lose this tick too (and a crash-looping app
		// can do that every tick). Listing again drops the vanished one.
		// One retry only: a Docker that keeps failing must not be
		// hammered inside a single tick.
		verified, readings, err = s.read(ctx, mine)
		if err != nil {
			return 0, err
		}
	}
	if len(verified) == 0 {
		return 0, nil
	}
	bucket := s.Now().UTC().Truncate(every)
	samples := make([]store.UsageSample, 0, len(readings))
	for _, r := range readings {
		depID, ok := verified[r.ID]
		if !ok {
			continue // Docker answered for a container we did not ask about
		}
		samples = append(samples, store.UsageSample{
			DeploymentID: depID, NodeID: s.NodeID, SampledAt: bucket,
			CPUMillis: r.CPUMillis, MemUsedBytes: r.MemUsedBytes, MemLimitBytes: r.MemLimitBytes, Pids: r.Pids,
		})
	}
	if err := s.Store.InsertUsageSamples(ctx, samples); err != nil {
		return 0, err
	}
	return len(samples), nil
}

// read lists the labelled containers, keeps those that pass the
// cross-check against this node's live rows, and asks Docker for their
// usage. It returns container id -> deployment id and the readings.
func (s Sampler) read(ctx context.Context, mine map[string]store.Deployment) (map[string]string, []runtime.ContainerUsage, error) {
	labelled, err := s.Docker.ListLabelled(ctx)
	if err != nil {
		return nil, nil, err
	}
	verified := make(map[string]string) // container id -> deployment id
	var ids []string
	rejected := 0
	for _, c := range labelled {
		// Another worker on the same Docker daemon (the local lab runs two)
		// labels its containers with its own node id. They are its to
		// sample, not suspicious, so skip them without a warning.
		if c.NodeID != s.NodeID {
			continue
		}
		d, ok := mine[c.DeploymentID]
		// The id check is what defeats a spoofed label: the label names
		// a deployment, the row says which container that deployment owns.
		if !ok || d.ContainerID != c.ID {
			rejected++
			continue
		}
		if _, dup := verified[c.ID]; dup {
			continue
		}
		verified[c.ID] = d.ID
		ids = append(ids, c.ID)
	}
	if rejected > 0 {
		// Counts only: a label value is attacker-controlled text.
		s.Log.Warn("usage: labelled containers failed the deployment cross-check", "count", rejected)
	}
	if len(ids) == 0 {
		return verified, nil, nil
	}
	readings, err := s.Docker.Stats(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	return verified, readings, nil
}

// Prune deletes samples older than the retention window.
func (s Sampler) Prune(ctx context.Context) error {
	_, err := s.Store.PruneUsage(ctx, s.Now().Add(-s.Retention))
	return err
}

// PruneEvery is how often RunPrune deletes expired samples.
const PruneEvery = time.Hour

// Run samples every interval until ctx ends. Each tick has its own
// timeout shorter than the interval, and ticks never overlap because
// they run on this one goroutine. It does not prune: see RunPrune.
func Run(ctx context.Context, s Sampler, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop() // release the ticker's timer when the worker shuts down
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tickCtx, cancel := context.WithTimeout(ctx, every*4/5)
			if _, err := s.Once(tickCtx, every); err != nil && ctx.Err() == nil {
				s.Log.Warn("usage sample failed", "err", err)
			}
			cancel()
		}
	}
}

// RunPrune deletes samples past retention once at startup and then every
// `every`. It is separate from Run on purpose: retention is a promise about
// stored data, so it must still hold after an operator sets
// FORGE_USAGE_SAMPLE_EVERY=off (rows written earlier would otherwise stay
// forever). The first pass is immediate so a worker that restarts more often
// than hourly still prunes. A failed pass is logged and retried next time;
// PruneUsage deletes in committed batches, so a pass that runs out of time
// keeps the progress it made.
func RunPrune(ctx context.Context, s Sampler, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		pruneCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if err := s.Prune(pruneCtx); err != nil && ctx.Err() == nil {
			s.Log.Warn("usage prune failed", "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
