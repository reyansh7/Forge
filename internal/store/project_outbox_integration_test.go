package store

// These tests use real PostgreSQL transactions and injected queue failures.
// They create only owned test rows; no containers or application code run.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func webhookProjectForTest(t *testing.T, pg *Postgres) WebhookProjectInput {
	t.Helper()
	ctx := context.Background()
	owner := operatorForTest(t, pg)
	project, err := pg.CreateProject(ctx, owner.ID, ProjectInput{Name: "outbox", RepositoryURL: SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	apps, err := pg.ListApplicationsByProject(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "worker"} {
		app, err := pg.CreateApplication(ctx, project.ID, ApplicationInput{Name: name, RepositoryURL: SampleHelloURL, RootDirectory: ".", HealthPath: "/"})
		if err != nil {
			t.Fatal(err)
		}
		apps = append(apps, app)
	}
	delivery := "outbox-" + project.ID
	lease, err := pg.BeginWebhookDelivery(ctx, delivery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Only this fixture's delivery and project are removed.
		_, _ = pg.db.ExecContext(context.Background(), `DELETE FROM github_webhook_deliveries WHERE delivery_id=$1`, delivery)
		_, _ = pg.db.ExecContext(context.Background(), `DELETE FROM projects WHERE id=$1::uuid`, project.ID)
	})
	in := WebhookProjectInput{DeliveryID: delivery, Attempt: lease.Attempt, ProjectID: project.ID, OwnerID: owner.ID,
		Environment: EnvPreview, Plan: []byte(`{"services":[]}`), Commit: CommitMeta{SHA: "abc1234dead", Message: "ship", Author: "Ada"}}
	for _, app := range apps {
		in.Services = append(in.Services, ProjectDeploymentService{ApplicationID: app.ID, ServiceName: app.Name, RootDirectory: "."})
	}
	return in
}

// Atomicity covers the pre-publication crash: even failure while inserting the
// last service cannot strand a release, child, or delivery-to-release link.
func TestWebhookProjectAtomicIntentAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	ctx := context.Background()
	in := webhookProjectForTest(t, pg)
	bad := in
	bad.Services = append([]ProjectDeploymentService(nil), in.Services...)
	bad.Services[2].ApplicationID = "00000000-0000-4000-8000-000000000000"
	if _, _, err := pg.CreateWebhookProject(ctx, bad); err == nil {
		t.Fatal("invalid child committed")
	}
	var n int
	if err := pg.db.QueryRowContext(ctx, `SELECT count(*) FROM deployments WHERE project_id=$1::uuid`, in.ProjectID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphan children %d: %v", n, err)
	}
	if err := pg.db.QueryRowContext(ctx, `SELECT count(*) FROM project_deployments WHERE project_id=$1::uuid`, in.ProjectID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphan releases %d: %v", n, err)
	}
	release, children, err := pg.CreateWebhookProject(ctx, in)
	if err != nil || len(children) != 3 {
		t.Fatalf("create: %v children=%d", err, len(children))
	}
	// Reusing the same active attempt cannot create another release.
	again, _, err := pg.CreateWebhookProject(ctx, in)
	if err != nil || again.ID != release.ID {
		t.Fatalf("duplicate intent: %v", err)
	}
	for _, row := range children {
		d, err := pg.GetDeployment(ctx, row.DeploymentID)
		if err != nil || d.CommitSHA != in.Commit.SHA || d.Environment != EnvPreview || d.ActiveJobID == "" {
			t.Fatalf("child identity: %+v %v", d, err)
		}
	}
	// Simulate API death before the very first Redis call. The database
	// retains every job, and background dispatch needs no delivery retry.
	calls := 0
	if err := pg.DispatchProjectJobs(ctx, release.ID, func(context.Context, Deployment) error { calls++; return nil }); err != nil || calls != 3 {
		t.Fatalf("restart publish calls=%d: %v", calls, err)
	}
	lease, err := pg.BeginWebhookDelivery(ctx, in.DeliveryID)
	if err != nil || lease.Proceed || lease.Busy {
		t.Fatalf("completed delivery: %+v %v", lease, err)
	}
}

// A failure on a later RPUSH, including an ambiguous success, keeps the same
// release and stable job IDs. PostgreSQL worker leases admit only one copy.
func TestWebhookProjectPartialPublishAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	for _, failAt := range []int{2, 3} {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			ctx := context.Background()
			in := webhookProjectForTest(t, pg)
			release, children, err := pg.CreateWebhookProject(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			delivered := map[string][]string{}
			publish := func(_ context.Context, d Deployment) error {
				calls++
				delivered[d.ID] = append(delivered[d.ID], d.ActiveJobID)
				if calls == failAt {
					return errors.New("Redis accepted but response was lost")
				}
				return nil
			}
			if err := pg.DispatchProjectJobs(ctx, release.ID, publish); err == nil {
				t.Fatal("missing enqueue error")
			}
			if err := pg.FinishWebhookDelivery(ctx, in.DeliveryID, in.Attempt, DeliveryQueued, ""); err == nil {
				t.Fatal("incomplete delivery marked queued")
			}
			// Simulate an expired HTTP lease and a fresh API process.
			if _, err := pg.db.ExecContext(ctx, `UPDATE github_webhook_deliveries SET updated_at=now()-interval '1 minute' WHERE delivery_id=$1`, in.DeliveryID); err != nil {
				t.Fatal(err)
			}
			lease, err := pg.BeginWebhookDelivery(ctx, in.DeliveryID)
			if err != nil || !lease.Recover || lease.ProjectDeploymentID != release.ID {
				t.Fatalf("recovery: %+v %v", lease, err)
			}
			in.Attempt = lease.Attempt
			again, _, err := pg.CreateWebhookProject(ctx, in)
			if err != nil || again.ID != release.ID {
				t.Fatalf("recovery created new release: %v", err)
			}
			// A long outage must not let ordinary recovery consume the
			// still-unpublished children's worker-crash retry budget.
			_, err = pg.db.ExecContext(ctx, `UPDATE deployments SET updated_at=now()-interval '1 hour' WHERE project_id=$1::uuid`, in.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			for _, child := range children {
				var pending bool
				if err := pg.db.QueryRowContext(ctx, `SELECT published_at IS NULL FROM project_job_outbox WHERE deployment_id=$1::uuid`, child.DeploymentID).Scan(&pending); err != nil {
					t.Fatal(err)
				}
				if pending {
					_, ok, err := pg.RequeueRecoverable(ctx, child.DeploymentID, "queued", "wrong-job", 2, time.Second)
					if err != nil || ok {
						t.Fatalf("pending intent consumed execution retry: %v", err)
					}
				}
			}
			if err := pg.DispatchProjectJobs(ctx, release.ID, publish); err != nil {
				t.Fatal(err)
			}
			if len(delivered) != 3 {
				t.Fatalf("jobs=%d", len(delivered))
			}
			node, _, err := pg.CreateNode(ctx, "outbox-"+release.ID[:8], "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = pg.db.ExecContext(context.Background(), `DELETE FROM nodes WHERE id=$1::uuid`, node.ID) })
			for id, jobs := range delivered {
				for _, job := range jobs {
					if job != jobs[0] {
						t.Fatal("publication rotated job ID")
					}
				}
				if _, err := pg.AcquireLease(ctx, id, jobs[0], node.ID, LeaseTTL); err != nil {
					t.Fatal(err)
				}
				if _, err := pg.AcquireLease(ctx, id, jobs[0], node.ID, LeaseTTL); !errors.Is(err, ErrLeaseLost) {
					t.Fatalf("duplicate worker admitted: %v", err)
				}
			}
			// Restart in the tiny AcquireLease -> detecting window. Queued
			// leased rows must recover too; otherwise this crash is stranded.
			if _, err := pg.ExpireNodeLeases(ctx, node.ID); err != nil {
				t.Fatal(err)
			}
			d, err := pg.GetDeployment(ctx, children[0].DeploymentID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pg.AcquireLease(ctx, d.ID, d.ActiveJobID, node.ID, LeaseTTL); !errors.Is(err, ErrLeaseLost) {
				t.Fatalf("expired identity was reused before recovery: %v", err)
			}
			next, ok, err := pg.RequeueRecoverable(ctx, d.ID, "queued", "restart-job", 2, time.Second)
			if err != nil || !ok || next.RecoveryCount != 1 {
				t.Fatalf("restart recovery: %+v %v", next, err)
			}
			if _, err := pg.AcquireLease(ctx, d.ID, d.ActiveJobID, node.ID, LeaseTTL); !errors.Is(err, ErrLeaseLost) {
				t.Fatalf("stale job admitted: %v", err)
			}
			if _, err := pg.AcquireLease(ctx, d.ID, next.ActiveJobID, node.ID, LeaseTTL); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := pg.db.QueryRowContext(ctx, `SELECT count(*) FROM project_deployments WHERE project_id=$1::uuid`, in.ProjectID).Scan(&n); err != nil || n != 1 {
				t.Fatalf("release count=%d %v", n, err)
			}
		})
	}
}

// Concurrent retries must converge at the delivery row lock, and concurrent
// publishers must not deadlock the pool or create a second effective job.
func TestWebhookProjectConcurrentRetriesAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	in := webhookProjectForTest(t, pg)
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, _, err := pg.CreateWebhookProject(ctx, in)
			results <- result{release.ID, err}
		}()
	}
	wg.Wait()
	close(results)
	id := ""
	for res := range results {
		if res.err != nil {
			t.Fatal(res.err)
		}
		if id != "" && id != res.id {
			t.Fatal("concurrent retry created two releases")
		}
		id = res.id
	}
	var mu sync.Mutex
	delivered := map[string]int{}
	push := func(_ context.Context, d Deployment) error {
		mu.Lock()
		defer mu.Unlock()
		delivered[d.ActiveJobID]++
		return nil
	}
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- pg.DispatchProjectJobs(ctx, id, push)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if err := pg.DispatchProjectJobs(ctx, id, push); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 3 {
		t.Fatalf("scheduled jobs=%d", len(delivered))
	}
	for _, count := range delivered {
		if count != 1 {
			t.Fatalf("concurrent publish count=%d", count)
		}
	}
}
