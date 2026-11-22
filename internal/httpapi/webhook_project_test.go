package httpapi

// These tests inject Redis failures at the HTTP boundary without GitHub,
// Docker, or a network. PostgreSQL atomicity is tested in store integration tests.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/detect"
	"github.com/reyansh7/Forge/internal/queue"
	"github.com/reyansh7/Forge/internal/store"
)

type webhookProjectMemory struct {
	*memProjectDeploys
	deps      *memDeployments
	gh        *memGitHub
	published map[string]bool
}

func newWebhookProjectMemory(s *Server, gh *memGitHub) *webhookProjectMemory {
	return &webhookProjectMemory{memProjectDeploys: newMemProjectDeploys(), deps: s.Deployments.(*memDeployments), gh: gh, published: map[string]bool{}}
}

func (m *webhookProjectMemory) CreateWebhookProject(ctx context.Context, in store.WebhookProjectInput) (store.ProjectDeployment, []store.ProjectDeploymentService, error) {
	m.gh.mu.Lock()
	defer m.gh.mu.Unlock()
	delivery := m.gh.deliveries[in.DeliveryID]
	if delivery.ProjectDeploymentID != "" {
		return m.GetProjectDeployment(ctx, delivery.ProjectDeploymentID)
	}
	if delivery.Attempt != in.Attempt || delivery.State != store.DeliveryPending {
		return store.ProjectDeployment{}, nil, store.ErrConflict
	}
	rollout, _ := m.CreateProjectDeployment(ctx, in.ProjectID, in.Note, in.Plan)
	for _, row := range in.Services {
		d, err := m.deps.CreateDeploymentIn(ctx, row.ApplicationID, in.Environment)
		if err != nil {
			return store.ProjectDeployment{}, nil, err
		}
		d, _ = m.deps.SetDeploymentCommit(ctx, d.ID, in.Commit)
		d, _ = m.deps.ClaimQueuedJob(ctx, d.ID, "outbox-"+d.ID)
		row.ProjectDeploymentID, row.DeploymentID, row.Status = rollout.ID, d.ID, "queued"
		_, _ = m.AddProjectDeploymentService(ctx, row)
	}
	delivery.ProjectDeploymentID = rollout.ID
	m.gh.deliveries[in.DeliveryID] = delivery
	return m.GetProjectDeployment(ctx, rollout.ID)
}

func (m *webhookProjectMemory) DispatchProjectJobs(ctx context.Context, id string, push func(context.Context, store.Deployment) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for release, rows := range m.svcs {
		if id != "" && release != id {
			continue
		}
		for _, row := range rows {
			if m.published[row.DeploymentID] {
				continue
			}
			d, err := m.deps.GetDeployment(ctx, row.DeploymentID)
			if err != nil {
				return err
			}
			if d.Status == store.StatusQueued && !d.HasLease {
				if err := push(ctx, d); err != nil {
					return err
				}
			}
			m.published[d.ID] = true
		}
		m.gh.mu.Lock()
		for key, delivery := range m.gh.deliveries {
			if delivery.ProjectDeploymentID == release {
				delivery.State = store.DeliveryQueued
				m.gh.deliveries[key] = delivery
			}
		}
		m.gh.mu.Unlock()
	}
	return nil
}

type failProjectJobs struct {
	jobs          []queue.Job
	calls, failAt int
	ambiguous     bool
}

func (q *failProjectJobs) Enqueue(_ context.Context, job queue.Job) error {
	q.calls++
	if q.calls == q.failAt {
		if q.ambiguous {
			q.jobs = append(q.jobs, job)
		}
		return errors.New("injected Redis enqueue failure")
	}
	q.jobs = append(q.jobs, job)
	return nil
}

// A later failure must leave a complete persisted release and retry every
// missing child, even when discovery changes or another child becomes live.
func TestWebhookProjectPartialEnqueueRecovery(t *testing.T) {
	for _, failAt := range []int{2, 3} {
		for _, ambiguous := range []bool{false, true} {
			t.Run(fmt.Sprintf("service_%d/ambiguous_%t", failAt, ambiguous), func(t *testing.T) {
				srv, gh, app := githubAppFixture(t)
				mem := newWebhookProjectMemory(srv, gh)
				srv.ProjectDeploys = mem
				jobs := &failProjectJobs{failAt: failAt, ambiguous: ambiguous}
				srv.Jobs = jobs
				srv.Discoverer = func(context.Context, store.Project) ([]detect.Service, error) {
					return []detect.Service{
						{Name: "api", Root: "api", Deployable: true},
						{Name: "worker", Root: "worker", Deployable: true},
						{Name: "web", Root: "web", Deployable: true},
					}, nil
				}
				bindWebhook(t, gh, app.ID)
				body := pushBody("refs/heads/main", "abc1234dead", "octo/hello", false)
				id := "99999999-9999-4999-8999-999999999999"
				first := postWebhook(srv, app.ID, id, body)
				if first.Code != http.StatusServiceUnavailable {
					t.Fatalf("first: %d %s", first.Code, first.Body.String())
				}
				row := gh.deliveries[id]
				if row.State == store.DeliveryQueued || row.ProjectDeploymentID == "" {
					t.Fatalf("premature completion: %+v", row)
				}
				_, children, _ := mem.GetProjectDeployment(context.Background(), row.ProjectDeploymentID)
				if len(children) != 3 || len(mem.deps.byID) != 3 {
					t.Fatalf("incomplete intent: %d children, %d deployments", len(children), len(mem.deps.byID))
				}
				// A process can finish an earlier service before recovery occurs.
				d, _ := mem.deps.GetDeployment(context.Background(), children[0].DeploymentID)
				d.Status = store.StatusLive
				_ = mem.deps.UpdateDeployment(context.Background(), d)
				srv.Discoverer = func(context.Context, store.Project) ([]detect.Service, error) {
					t.Fatal("recovery rediscovered moving repository")
					return nil, nil
				}
				row.UpdatedAt = time.Now().Add(-store.DeliveryStale - time.Second)
				gh.deliveries[id] = row
				retry := postWebhook(srv, app.ID, id, body)
				if retry.Code != http.StatusAccepted {
					t.Fatalf("retry: %d %s", retry.Code, retry.Body.String())
				}
				if len(mem.byID) != 1 || len(mem.deps.byID) != 3 || gh.deliveries[id].State != store.DeliveryQueued {
					t.Fatal("recovery duplicated or left incomplete release")
				}
				unique := map[string]string{}
				for _, job := range jobs.jobs {
					unique[job.ID] = string(job.Payload)
				}
				if len(unique) != 3 {
					t.Fatalf("effective jobs: %d", len(unique))
				}
				for _, d := range mem.deps.byID {
					if d.CommitSHA != "abc1234dead" {
						t.Fatalf("commit changed: %s", d.CommitSHA)
					}
				}
				count := len(jobs.jobs)
				dup := postWebhook(srv, app.ID, id, body)
				if dup.Code != http.StatusOK || len(jobs.jobs) != count {
					t.Fatal("repeat delivery enqueued again")
				}
			})
		}
	}
}

// A valid signature for another project's binding is not permission to read
// or resume the saved release, even if the attacker knows its delivery ID.
func TestWebhookProjectRecoveryChecksProject(t *testing.T) {
	srv, gh, app := githubAppFixture(t)
	mem := newWebhookProjectMemory(srv, gh)
	srv.ProjectDeploys = mem
	foreign, err := mem.CreateProjectDeployment(context.Background(), "00000000-0000-4000-8000-000000000099", "", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	id := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	gh.deliveries[id] = store.DeliveryRow{Exists: true, State: store.DeliveryFailed, Attempt: 1, ProjectDeploymentID: foreign.ID}
	bindWebhook(t, gh, app.ID)
	response := postWebhook(srv, app.ID, id, pushBody("refs/heads/main", "abc1234dead", "octo/hello", false))
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-project recovery: %d %s", response.Code, response.Body.String())
	}
}
