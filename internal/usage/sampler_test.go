package usage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

const (
	thisNode  = "9a8b7c6d-1111-4222-8333-444455556666"
	otherNode = "aaaaaaaa-1111-4222-8333-444455556666"
	depA      = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"
	depB      = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a2222"
	depOther  = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a3333"
)

var (
	idA     = strings.Repeat("a", 64)
	idB     = strings.Repeat("b", 64)
	idOther = strings.Repeat("c", 64)
	idEvil  = strings.Repeat("d", 64)
)

type fakeDocker struct {
	labelled   []runtime.LabelledContainer
	usage      []runtime.ContainerUsage
	statsErr   error
	statsCalls int
	statsIDs   []string
}

func (f *fakeDocker) ListLabelled(context.Context) ([]runtime.LabelledContainer, error) {
	return f.labelled, nil
}

func (f *fakeDocker) Stats(_ context.Context, ids []string) ([]runtime.ContainerUsage, error) {
	f.statsCalls++
	f.statsIDs = ids
	if f.statsErr != nil {
		return nil, f.statsErr
	}
	return f.usage, nil
}

type fakeStore struct {
	mu       sync.Mutex
	live     []store.Deployment
	inserted []store.UsageSample
	pruned   []time.Time
}

func (f *fakeStore) ListLiveDeployments(context.Context) ([]store.Deployment, error) {
	return f.live, nil
}

func (f *fakeStore) InsertUsageSamples(_ context.Context, s []store.UsageSample) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inserted = append(f.inserted, s...)
	return nil
}

func (f *fakeStore) PruneUsage(_ context.Context, before time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = append(f.pruned, before)
	return 0, nil
}

func (f *fakeStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.inserted)
}

func newSampler(d *fakeDocker, s *fakeStore) Sampler {
	return Sampler{
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Docker:    d,
		Store:     s,
		NodeID:    thisNode,
		Retention: 7 * 24 * time.Hour,
		Now:       func() time.Time { return time.Date(2026, 12, 12, 10, 0, 47, 0, time.UTC) },
	}
}

func reading(id string, cpu int) runtime.ContainerUsage {
	return runtime.ContainerUsage{ID: id, CPUMillis: cpu, MemUsedBytes: 1 << 20, MemLimitBytes: 256 << 20, Pids: 3}
}

func TestOnceStoresOnlyContainersThatMatchALiveRowOnThisNode(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{
		{ID: depA, NodeID: thisNode, ContainerID: idA},
		{ID: depB, NodeID: thisNode, ContainerID: idB},
		{ID: depOther, NodeID: otherNode, ContainerID: idOther},
	}}
	dk := &fakeDocker{
		labelled: []runtime.LabelledContainer{
			{ID: idA, DeploymentID: depA, NodeID: thisNode},
			{ID: idB, DeploymentID: depB, NodeID: thisNode},
		},
		usage: []runtime.ContainerUsage{reading(idA, 100), reading(idB, 200)},
	}
	n, err := newSampler(dk, st).Once(context.Background(), 30*time.Second)
	if err != nil || n != 2 {
		t.Fatalf("stored %d, err %v", n, err)
	}
	// The bucket is the tick time rounded down to the interval, so two
	// workers sharing a node name write the same key.
	want := time.Date(2026, 12, 12, 10, 0, 30, 0, time.UTC)
	for _, s := range st.inserted {
		if !s.SampledAt.Equal(want) || s.NodeID != thisNode {
			t.Fatalf("sample %+v, want bucket %v on this node", s, want)
		}
	}
}

// An image can declare LABEL forge.deployment=<another deployment>. The
// label alone must never attribute usage to that deployment.
func TestSpoofedLabelProducesNoSample(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{
		{ID: depA, NodeID: thisNode, ContainerID: idA},
		{ID: depOther, NodeID: otherNode, ContainerID: idOther}, // someone else's, on another node
	}}
	dk := &fakeDocker{
		labelled: []runtime.LabelledContainer{
			{ID: idEvil, DeploymentID: depA, NodeID: thisNode},                                   // claims A, but A's container is idA
			{ID: idEvil, DeploymentID: depOther, NodeID: thisNode},                               // claims a deployment from another node
			{ID: idA, DeploymentID: depA, NodeID: otherNode},                                     // right container, wrong node label
			{ID: idEvil, DeploymentID: "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0affff", NodeID: thisNode}, // no such row
		},
		usage: []runtime.ContainerUsage{reading(idEvil, 999999)},
	}
	n, err := newSampler(dk, st).Once(context.Background(), 30*time.Second)
	if err != nil || n != 0 || st.count() != 0 {
		t.Fatalf("stored %d (err %v): a spoofed label was believed: %+v", n, err, st.inserted)
	}
	if dk.statsCalls != 0 {
		t.Fatalf("docker stats ran for containers that failed the cross-check: %v", dk.statsIDs)
	}
}

// Containers started before 7.17 have no labels. They are not sampled.
func TestUnlabelledLiveContainerIsNotSampled(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	dk := &fakeDocker{}
	n, err := newSampler(dk, st).Once(context.Background(), 30*time.Second)
	if err != nil || n != 0 || dk.statsCalls != 0 {
		t.Fatalf("n=%d err=%v stats calls=%d", n, err, dk.statsCalls)
	}
}

func TestStatsFailureWritesNothingAndReturnsError(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	dk := &fakeDocker{
		labelled: []runtime.LabelledContainer{{ID: idA, DeploymentID: depA, NodeID: thisNode}},
		statsErr: errors.New("No such container"),
	}
	n, err := newSampler(dk, st).Once(context.Background(), 30*time.Second)
	if err == nil || n != 0 || st.count() != 0 {
		t.Fatalf("n=%d err=%v inserted=%d", n, err, st.count())
	}
}

// A usage row for a container we did not ask about is ignored.
func TestUnrequestedStatsRowIsIgnored(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	dk := &fakeDocker{
		labelled: []runtime.LabelledContainer{{ID: idA, DeploymentID: depA, NodeID: thisNode}},
		usage:    []runtime.ContainerUsage{reading(idA, 100), reading(idEvil, 5)},
	}
	n, _ := newSampler(dk, st).Once(context.Background(), 30*time.Second)
	if n != 1 || st.inserted[0].DeploymentID != depA {
		t.Fatalf("inserted %+v", st.inserted)
	}
}

// The loop must survive a failing tick and keep sampling.
func TestRunKeepsGoingAfterAFailedTick(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	dk := &flakyDocker{fakeDocker: fakeDocker{
		labelled: []runtime.LabelledContainer{{ID: idA, DeploymentID: depA, NodeID: thisNode}},
		usage:    []runtime.ContainerUsage{reading(idA, 100)},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { Run(ctx, newSampler(&dk.fakeDocker, st).withDocker(dk), 10*time.Millisecond); close(done) }()
	for st.count() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("no sample was stored after the first tick failed")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done
}

type flakyDocker struct {
	fakeDocker
	mu    sync.Mutex
	calls int
}

func (f *flakyDocker) Stats(ctx context.Context, ids []string) ([]runtime.ContainerUsage, error) {
	f.mu.Lock()
	f.calls++
	// Fail the first TWO calls: Once retries a failed stats call once, so a
	// single failure would be absorbed and the tick would not fail at all.
	first := f.calls <= 2
	f.mu.Unlock()
	if first {
		return nil, errors.New("docker stats: exit status 1")
	}
	return f.fakeDocker.Stats(ctx, ids)
}

func (s Sampler) withDocker(d Docker) Sampler { s.Docker = d; return s }

func TestPruneUsesRetention(t *testing.T) {
	st := &fakeStore{}
	sm := newSampler(&fakeDocker{}, st)
	if err := sm.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := sm.Now().Add(-7 * 24 * time.Hour)
	if len(st.pruned) != 1 || !st.pruned[0].Equal(want) {
		t.Fatalf("pruned before %v, want %v", st.pruned, want)
	}
}

// Two workers can share one Docker daemon (the supported local lab). The
// other worker's containers are not suspicious and must not raise warnings
// on every tick; a container that claims THIS node but fails the check must.
func TestOtherNodesContainersAreSkippedQuietly(t *testing.T) {
	var logs strings.Builder
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	dk := &fakeDocker{
		labelled: []runtime.LabelledContainer{
			{ID: idA, DeploymentID: depA, NodeID: thisNode},
			{ID: idOther, DeploymentID: depOther, NodeID: otherNode}, // the other worker's, legitimately
		},
		usage: []runtime.ContainerUsage{reading(idA, 100)},
	}
	sm := newSampler(dk, st)
	sm.Log = slog.New(slog.NewTextHandler(&logs, nil))
	if n, err := sm.Once(context.Background(), 30*time.Second); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if logs.Len() != 0 {
		t.Fatalf("a legitimate other-node container logged: %s", logs.String())
	}

	// Now a container that claims this node but is not the row's container.
	dk.labelled = append(dk.labelled, runtime.LabelledContainer{ID: idEvil, DeploymentID: depA, NodeID: thisNode})
	if _, err := sm.Once(context.Background(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "cross-check") || strings.Contains(logs.String(), depA) {
		t.Fatalf("want a count-only cross-check warning, got: %q", logs.String())
	}
}

// scriptedDocker answers Stats from a list of canned results and lets the
// list of containers shrink between ticks, like a container that exits
// between `docker ps` and `docker stats`.
type scriptedDocker struct {
	lists      [][]runtime.LabelledContainer // one entry per ListLabelled call; the last repeats
	statsErrs  []error                       // one per Stats call; nil entry = success
	usage      []runtime.ContainerUsage
	listCalls  int
	statsCalls int
	askedIDs   [][]string
}

func (d *scriptedDocker) ListLabelled(context.Context) ([]runtime.LabelledContainer, error) {
	i := d.listCalls
	if i >= len(d.lists) {
		i = len(d.lists) - 1
	}
	d.listCalls++
	return d.lists[i], nil
}

func (d *scriptedDocker) Stats(_ context.Context, ids []string) ([]runtime.ContainerUsage, error) {
	d.askedIDs = append(d.askedIDs, ids)
	var err error
	if d.statsCalls < len(d.statsErrs) {
		err = d.statsErrs[d.statsCalls]
	}
	d.statsCalls++
	if err != nil {
		return nil, err
	}
	return d.usage, nil
}

// One vanished container makes `docker stats` fail for every id in the call.
// Sampling once more after re-listing keeps the other container's reading.
func TestStatsFailureIsRetriedOnceAfterRelisting(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{
		{ID: depA, NodeID: thisNode, ContainerID: idA},
		{ID: depB, NodeID: thisNode, ContainerID: idB},
	}}
	both := []runtime.LabelledContainer{
		{ID: idA, DeploymentID: depA, NodeID: thisNode},
		{ID: idB, DeploymentID: depB, NodeID: thisNode},
	}
	onlyA := both[:1]
	dk := &scriptedDocker{
		lists:     [][]runtime.LabelledContainer{both, onlyA},
		statsErrs: []error{errors.New("No such container: " + idB)},
		usage:     []runtime.ContainerUsage{reading(idA, 100)},
	}
	n, err := newSampler(nil, st).withDocker(dk).Once(context.Background(), 30*time.Second)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if dk.statsCalls != 2 || dk.listCalls != 2 {
		t.Fatalf("stats calls %d, list calls %d, want 2 and 2", dk.statsCalls, dk.listCalls)
	}
	if len(dk.askedIDs[1]) != 1 || dk.askedIDs[1][0] != idA {
		t.Fatalf("retry asked for %v, want only the surviving container", dk.askedIDs[1])
	}
}

// The retry is one attempt, not a loop: a Docker that keeps failing must
// not be hammered inside a single tick.
func TestStatsFailureIsRetriedOnlyOnce(t *testing.T) {
	st := &fakeStore{live: []store.Deployment{{ID: depA, NodeID: thisNode, ContainerID: idA}}}
	one := []runtime.LabelledContainer{{ID: idA, DeploymentID: depA, NodeID: thisNode}}
	boom := errors.New("docker stats: exit status 1")
	dk := &scriptedDocker{lists: [][]runtime.LabelledContainer{one}, statsErrs: []error{boom, boom, boom}}
	n, err := newSampler(nil, st).withDocker(dk).Once(context.Background(), 30*time.Second)
	if err == nil || n != 0 || dk.statsCalls != 2 {
		t.Fatalf("n=%d err=%v stats calls=%d, want an error after exactly 2 calls", n, err, dk.statsCalls)
	}
}

func (f *fakeStore) pruneCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pruned)
}

// Retention is a promise about stored data, so it must hold even when
// sampling is switched off: the prune loop is separate from the sample loop.
func TestSamplingLoopDoesNotPrune(t *testing.T) {
	st := &fakeStore{}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	Run(ctx, newSampler(&fakeDocker{}, st), 10*time.Millisecond)
	if n := st.pruneCount(); n != 0 {
		t.Fatalf("the sampling loop pruned %d times; pruning belongs to RunPrune", n)
	}
}

// The first prune must happen at startup, not an hour later: a worker that
// restarts often would otherwise never prune.
func TestRunPrunesAtStartupThenOnTheInterval(t *testing.T) {
	st := &fakeStore{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { RunPrune(ctx, newSampler(&fakeDocker{}, st), 20*time.Millisecond); close(done) }()
	for st.pruneCount() < 3 {
		select {
		case <-ctx.Done():
			t.Fatalf("only %d prunes happened", st.pruneCount())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done
}
