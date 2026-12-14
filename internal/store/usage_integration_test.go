package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// usageFixture is one operator with one deployment on one node: the
// smallest graph a usage sample can hang from.
type usageFixture struct {
	owner      User
	projectID  string
	appID      string
	deployment Deployment
	nodeID     string
}

func newUsageFixture(t *testing.T, pg *Postgres) usageFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	owner := operatorForTest(t, pg)
	project, err := pg.CreateProject(ctx, owner.ID, ProjectInput{
		Name:          "usage-" + time.Now().UTC().Format("20060102T150405.000000000"),
		RepositoryURL: SampleHelloURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.db.ExecContext(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project.ID)
	})
	apps, err := pg.ListApplicationsByProject(ctx, project.ID)
	if err != nil || len(apps) == 0 {
		t.Fatalf("applications = %d, err = %v", len(apps), err)
	}
	dep, err := pg.CreateDeploymentIn(ctx, apps[0].ID, EnvProduction)
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := pg.CreateNode(ctx, "usage-"+time.Now().UTC().Format("150405000000"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.db.ExecContext(context.Background(), `DELETE FROM nodes WHERE id = $1::uuid`, node.ID)
	})
	return usageFixture{owner: owner, projectID: project.ID, appID: apps[0].ID, deployment: dep, nodeID: node.ID}
}

func (f usageFixture) sample(at time.Time) UsageSample {
	return UsageSample{
		DeploymentID: f.deployment.ID, NodeID: f.nodeID, SampledAt: at,
		CPUMillis: 480, MemUsedBytes: 64 << 20, MemLimitBytes: 256 << 20, Pids: 12,
	}
}

func TestUsageSamplesRoundTripForOwnerOnly(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	now := time.Now().UTC().Truncate(time.Second)
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(now.Add(-30 * time.Second)), f.sample(now)}); err != nil {
		t.Fatal(err)
	}

	got, err := pg.ListUsage(ctx, f.owner.ID, f.appID, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SampledAt.After(got[1].SampledAt) {
		t.Fatalf("owner got %d samples (want 2, oldest first): %+v", len(got), got)
	}
	if got[1].CPUMillis != 480 || got[1].MemUsedBytes != 64<<20 || got[1].MemLimitBytes != 256<<20 || got[1].Pids != 12 {
		t.Fatalf("values did not round-trip: %+v", got[1])
	}

	// Another operator asking for this application's samples must get
	// nothing, not an error that proves the application exists.
	stranger := operatorForTest(t, pg)
	other, err := pg.ListUsage(ctx, stranger.ID, f.appID, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 0 {
		t.Fatalf("a different owner read %d samples", len(other))
	}
}

// Two workers that share a node name sample the same container in the
// same bucket. The second insert must not double the series.
func TestUsageDuplicateBucketIsIgnored(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	at := time.Now().UTC().Truncate(time.Second)
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(at)}); err != nil {
		t.Fatal(err)
	}
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(at)}); err != nil {
		t.Fatalf("duplicate bucket must be ignored, got %v", err)
	}
	got, _ := pg.ListUsage(ctx, f.owner.ID, f.appID, at.Add(-time.Minute))
	if len(got) != 1 {
		t.Fatalf("samples = %d, want 1", len(got))
	}
}

func TestUsageRefusesImpossibleValues(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	bad := f.sample(time.Now().UTC())
	bad.MemUsedBytes = -1
	if err := pg.InsertUsageSamples(ctx, []UsageSample{bad}); err == nil {
		t.Fatal("a negative memory reading was stored")
	}
	bad = f.sample(time.Now().UTC())
	bad.CPUMillis = -5
	if err := pg.InsertUsageSamples(ctx, []UsageSample{bad}); err == nil {
		t.Fatal("a negative cpu reading was stored")
	}
}

func TestUsagePruneKeepsRecentAndDeletingProjectCascades(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-8 * 24 * time.Hour)
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(old), f.sample(now)}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.PruneUsage(ctx, now.Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ := pg.ListUsage(ctx, f.owner.ID, f.appID, old.Add(-time.Hour))
	if len(got) != 1 || !got[0].SampledAt.Equal(now) {
		t.Fatalf("after prune: %+v, want only the recent sample", got)
	}

	if err := pg.DeleteProject(ctx, f.projectID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pg.db.QueryRowContext(ctx, `SELECT count(*) FROM container_usage_samples WHERE deployment_id = $1::uuid`, f.deployment.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d samples outlived their project", n)
	}
}

// When a window holds more rows than the cap, the NEWEST rows must survive:
// summaries and the chart are about "now", not about the start of the window.
func TestListUsageKeepsNewestRowsWhenCapped(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	now := time.Now().UTC().Truncate(time.Second)
	var in []UsageSample
	for i := 0; i < 5; i++ {
		s := f.sample(now.Add(-time.Duration(4-i) * 30 * time.Second))
		s.CPUMillis = i // 0 is the oldest, 4 the newest
		in = append(in, s)
	}
	if err := pg.InsertUsageSamples(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := pg.listUsage(ctx, f.owner.ID, f.appID, now.Add(-time.Hour), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].CPUMillis != 2 || got[2].CPUMillis != 4 {
		t.Fatalf("want the newest three (cpu 2,3,4) oldest first, got %+v", got)
	}
}

// A backlog bigger than one batch must still be cleared completely. One
// giant DELETE can outlast the caller's timeout and roll back every
// time, so the delete runs in small committed batches in a loop.
func TestPruneUsageClearsABacklogLargerThanOneBatch(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	now := time.Now().UTC().Truncate(time.Second)
	var in []UsageSample
	for i := 0; i < 5; i++ {
		in = append(in, f.sample(now.Add(-8*24*time.Hour+time.Duration(i)*30*time.Second)))
	}
	in = append(in, f.sample(now)) // recent: must survive
	if err := pg.InsertUsageSamples(ctx, in); err != nil {
		t.Fatal(err)
	}

	cutoff := now.Add(-7 * 24 * time.Hour)
	deleted, err := pg.pruneUsage(ctx, cutoff, 2) // 5 old rows, batch of 2: three passes
	if err != nil {
		t.Fatal(err)
	}
	if deleted < 5 {
		t.Fatalf("deleted %d, want at least the 5 old rows of this test", deleted)
	}
	got, _ := pg.ListUsage(ctx, f.owner.ID, f.appID, now.Add(-9*24*time.Hour))
	if len(got) != 1 || !got[0].SampledAt.Equal(now) {
		t.Fatalf("after prune: %d rows left, want only the recent one: %+v", len(got), got)
	}
}

// The limits a container STARTED with are recorded on its deployment row,
// because the application's settings can change later and the container keeps
// the budget it started with. Right-sizing must never mix samples taken under
// different limits, so every sample needs a trustworthy limit to join on.
func TestDeploymentRecordsTheLimitsItStartedWith(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	d := f.deployment
	d.Status = StatusDeploying
	d.MemoryMB, d.CPUMillis, d.PidsLimit = 512, 750, 128
	if err := pg.UpdateDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
	read := func() (mem, cpu, pids int) {
		var m, c, p sql.NullInt64
		if err := pg.db.QueryRowContext(ctx, `SELECT memory_mb, cpu_millis, pids_limit FROM deployments WHERE id = $1::uuid`, d.ID).Scan(&m, &c, &p); err != nil {
			t.Fatal(err)
		}
		return int(m.Int64), int(c.Int64), int(p.Int64)
	}
	if m, c, p := read(); m != 512 || c != 750 || p != 128 {
		t.Fatalf("snapshot = %d/%d/%d, want 512/750/128", m, c, p)
	}

	// A later status-only write carries zeros and must not erase the snapshot.
	later := f.deployment
	later.Status = StatusLive
	if err := pg.UpdateDeployment(ctx, later); err != nil {
		t.Fatal(err)
	}
	if m, c, p := read(); m != 512 || c != 750 || p != 128 {
		t.Fatalf("status-only write changed the snapshot to %d/%d/%d", m, c, p)
	}
}

// Right-sizing reads usage together with the limits each container started
// with. Only production counts (a preview is a different workload), the owner
// scoping is the same as ListUsage, and an unknown limit stays unknown.
func TestListSizingSamplesCarryRecordedLimitsOwnerOnlyProductionOnly(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)

	// Production deployment with a recorded budget.
	d := f.deployment
	d.Status = StatusDeploying
	d.MemoryMB, d.CPUMillis, d.PidsLimit = 512, 750, 128
	if err := pg.UpdateDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
	// A preview deployment of the same app: must not appear.
	prev, err := pg.CreateDeploymentIn(ctx, f.appID, EnvPreview)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	pv := f.sample(now)
	pv.DeploymentID = prev.ID
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(now), pv}); err != nil {
		t.Fatal(err)
	}

	got, err := pg.ListSizingSamples(ctx, f.owner.ID, f.appID, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].DeploymentID != f.deployment.ID || got[0].MemoryMB != 512 || got[0].CPUMillisLimit != 750 {
		t.Fatalf("got %+v, want the one production sample with limits 512/750", got)
	}
	if got[0].CPUMillis != 480 || got[0].MemUsedBytes != 64<<20 {
		t.Fatalf("usage values lost: %+v", got[0])
	}

	// A stranger gets nothing.
	other, err := pg.ListSizingSamples(ctx, "00000000-0000-4000-8000-000000000001", f.appID, now.Add(-time.Hour))
	if err != nil || len(other) != 0 {
		t.Fatalf("stranger got %d rows, err %v", len(other), err)
	}
}

// A deployment that started before limits were recorded has NULL limits;
// they come back as 0 (unknown), never as a guessed default.
func TestListSizingSamplesReportsUnknownLimitsAsZero(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := newUsageFixture(t, pg)
	now := time.Now().UTC().Truncate(time.Second)
	if err := pg.InsertUsageSamples(ctx, []UsageSample{f.sample(now)}); err != nil {
		t.Fatal(err)
	}
	got, err := pg.ListSizingSamples(ctx, f.owner.ID, f.appID, now.Add(-time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatalf("rows %d err %v", len(got), err)
	}
	if got[0].MemoryMB != 0 || got[0].CPUMillisLimit != 0 {
		t.Fatalf("unknown limits must be 0, got %d/%d", got[0].MemoryMB, got[0].CPUMillisLimit)
	}
}
