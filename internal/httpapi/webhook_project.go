package httpapi

// Project webhook scheduling crosses HTTP -> PostgreSQL -> Redis. No workload
// runs here. The store persists intent; worker leases fence repeated messages.

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/reyansh7/Forge/internal/queue"
	"github.com/reyansh7/Forge/internal/store"
)

// webhookProjectStore deliberately requires atomic creation. Falling back to
// the old per-service insert/enqueue loop would silently lose crash recovery.
type webhookProjectStore interface {
	CreateWebhookProject(context.Context, store.WebhookProjectInput) (store.ProjectDeployment, []store.ProjectDeploymentService, error)
	DispatchProjectJobs(context.Context, string, func(context.Context, store.Deployment) error) error
}

// PublishProjectJob preserves the outbox's job identity. Placement failure is
// transient scheduling failure, not a failed application build or failed saga.
// The API recovery sweep also uses this publisher after a request has ended.
func (s *Server) PublishProjectJob(ctx context.Context, d store.Deployment) error {
	if d.NodeID == "" {
		var err error
		d, err = s.placeDeployment(ctx, d)
		if err != nil {
			return err
		}
	}
	payload, err := json.Marshal(struct {
		DeploymentID string `json:"deployment_id"`
	}{d.ID})
	if err != nil {
		return err
	}
	if err := s.pushDeployJob(ctx, d, queue.Job{ID: d.ActiveJobID, Type: queue.TypeDeploy, Payload: payload}); err != nil {
		return err
	}
	// This is a process-local count of accepted publications, as for the
	// single-application path; it is not a count of distinct live releases.
	if s.Metrics != nil {
		s.Metrics.IncDeploysQueued()
	}
	return nil
}

func (s *Server) recoverWebhookProject(w http.ResponseWriter, ctx context.Context, binding store.ApplicationGitHub, id string) {
	durable, ok := s.ProjectDeploys.(webhookProjectStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "durable project scheduling is not configured")
		return
	}
	rollout, rows, err := s.ProjectDeploys.GetProjectDeployment(ctx, id)
	if err != nil {
		// A deleted release remains a delivery tombstone. Never recreate it.
		writeError(w, http.StatusServiceUnavailable, "could not load the recorded project release")
		return
	}
	// Delivery IDs are externally supplied, not authorization. Even a valid
	// HMAC for another application's binding cannot disclose or resume this
	// project's release by reusing its delivery ID.
	app, err := s.Apps.GetApplication(ctx, binding.ApplicationID)
	if err != nil || app.ProjectID != rollout.ProjectID {
		writeError(w, http.StatusNotFound, "project release not found")
		return
	}
	project, err := s.Projects.GetProject(ctx, rollout.ProjectID)
	if err != nil || project.OwnerID != binding.OwnerID {
		writeError(w, http.StatusNotFound, "project release not found")
		return
	}
	if err := durable.DispatchProjectJobs(ctx, id, s.PublishProjectJob); err != nil {
		s.logger().Error("recover webhook project scheduling failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "project scheduling is incomplete; recovery will retry")
		return
	}
	writeJSON(w, http.StatusAccepted, s.projectDeployJSON(ctx, rollout, rows))
}
