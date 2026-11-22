package store

// This file owns the atomic webhook release and its durable scheduling intent.
// It never executes user code. Redis publication is injected by the caller;
// PostgreSQL records the complete plan before any worker can see a job.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// WebhookProjectInput is a validated, ordered service plan from the API.
// DeliveryID and Attempt fence an abandoned HTTP request. OwnerID is checked
// against the stored project, and every application must belong to that project.
type WebhookProjectInput struct {
	DeliveryID, ProjectID, OwnerID, Environment, Note string
	Attempt                                           int
	Plan                                              []byte
	Commit                                            CommitMeta
	Services                                          []ProjectDeploymentService
}

// CreateWebhookProject atomically saves all children, their initial job IDs,
// the release, and its delivery link. A crash before commit saves none of them;
// a crash afterwards can only resume this release. Application preparation is
// idempotent and happens before this transaction, without enqueueing jobs.
func (p *Postgres) CreateWebhookProject(ctx context.Context, in WebhookProjectInput) (ProjectDeployment, []ProjectDeploymentService, error) {
	environment, err := ParseEnvironment(in.Environment)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	if len(in.Services) < 2 || len(in.Services) > 16 {
		return ProjectDeployment{}, nil, fmt.Errorf("invalid project service count")
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	defer tx.Rollback() // An error or cancellation leaves no partial release.
	var attempt int
	var state string
	var existing sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT attempt, state, project_deployment_id::text
		FROM github_webhook_deliveries WHERE delivery_id=$1 FOR UPDATE`, in.DeliveryID).Scan(&attempt, &state, &existing)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	if attempt != in.Attempt || state != DeliveryPending {
		return ProjectDeployment{}, nil, ErrConflict
	}
	if existing.Valid {
		var authorized bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM project_deployments pd
			JOIN projects p ON p.id=pd.project_id WHERE pd.id=$1::uuid
			AND p.id=$2::uuid AND p.owner_id=$3::uuid)`, existing.String, in.ProjectID, in.OwnerID).Scan(&authorized)
		if err != nil {
			return ProjectDeployment{}, nil, err
		}
		if !authorized {
			return ProjectDeployment{}, nil, ErrNotFound
		}
		if err := tx.Commit(); err != nil {
			return ProjectDeployment{}, nil, err
		}
		return p.GetProjectDeployment(ctx, existing.String)
	}
	// Serialize webhook release creation for an owner, then recheck admission
	// inside the transaction. Two different delivery IDs must not race the
	// handler's earlier in-flight check.
	var owner string
	err = tx.QueryRowContext(ctx, `SELECT id::text FROM users WHERE id=$1::uuid FOR UPDATE`, in.OwnerID).Scan(&owner)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	var project string
	err = tx.QueryRowContext(ctx, `SELECT id::text FROM projects WHERE id=$1::uuid AND owner_id=$2::uuid`, in.ProjectID, owner).Scan(&project)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM deployments d JOIN projects p ON p.id=d.project_id
		WHERE p.owner_id=$1::uuid AND d.status IN ('queued','detecting','building','provisioning','deploying','health_check'))`, owner).Scan(&busy)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	if busy {
		return ProjectDeployment{}, nil, ErrConflict
	}
	var releaseID string
	err = tx.QueryRowContext(ctx, `INSERT INTO project_deployments(project_id,status,note,plan)
		VALUES ($1::uuid,'deploying',$2,$3::jsonb) RETURNING id::text`, project, in.Note, string(in.Plan)).Scan(&releaseID)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	commit := SanitizeCommitMeta(in.Commit)
	seen := map[string]bool{}
	for i, svc := range in.Services {
		if seen[svc.ApplicationID] {
			return ProjectDeployment{}, nil, ErrConflict
		}
		seen[svc.ApplicationID] = true
		var id string
		// gen_random_uuid supplies a stable initial job identity. Publication
		// retries reuse it; only the existing execution recovery can rotate it.
		err = tx.QueryRowContext(ctx, `INSERT INTO deployments
			(project_id,application_id,status,environment,commit_sha,commit_message,commit_author,active_job_id)
			SELECT project_id,id,'queued',$3,$4,$5,$6,gen_random_uuid()::text
			FROM applications WHERE id=$1::uuid AND project_id=$2::uuid
			RETURNING id::text`, svc.ApplicationID, project, environment, commit.SHA, commit.Message, commit.Author).Scan(&id)
		if err != nil {
			return ProjectDeployment{}, nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO project_deployment_services
			(project_deployment_id,application_id,deployment_id,service_name,root_directory,build_package,status)
			VALUES ($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,'queued')`,
			releaseID, svc.ApplicationID, id, svc.ServiceName, svc.RootDirectory, svc.BuildPackage)
		if err != nil {
			return ProjectDeployment{}, nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO project_job_outbox(deployment_id,project_deployment_id,ordinal)
			VALUES ($1::uuid,$2::uuid,$3)`, id, releaseID, i)
		if err != nil {
			return ProjectDeployment{}, nil, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE github_webhook_deliveries SET project_deployment_id=$2::uuid, updated_at=now()
		WHERE delivery_id=$1`, in.DeliveryID, releaseID)
	if err != nil {
		return ProjectDeployment{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return ProjectDeployment{}, nil, err
	}
	return p.GetProjectDeployment(ctx, releaseID)
}

// DispatchProjectJobs publishes pending intent, bounded to 100 jobs per pass.
// A nonempty releaseID is the webhook's synchronous attempt; an empty one is
// the background sweeper. An advisory lock lets API and worker sweepers coexist.
// The outbox row lock spans a bounded Redis call, but NOT a deployment lock:
// placement and workers may safely update the child through another connection.
// A crash after RPUSH and before commit repeats the SAME job ID. AcquireLease
// admits one worker, so duplicate messages are not duplicate deployments.
func (p *Postgres) DispatchProjectJobs(ctx context.Context, releaseID string, push func(context.Context, Deployment) error) error {
	if push == nil {
		return fmt.Errorf("project outbox publisher is not configured")
	}
	for i := 0; i < 100; i++ {
		found, err := p.dispatchProjectJob(ctx, releaseID, push)
		if err != nil {
			return err
		}
		if !found {
			break
		}
	}
	// Reconcile even on an empty pass: the process may have crashed after
	// committing the last publication but before updating its delivery.
	_, err := p.db.ExecContext(ctx, `UPDATE github_webhook_deliveries w SET state='queued',updated_at=now()
		WHERE project_deployment_id IS NOT NULL AND state <> 'queued'
		AND EXISTS (SELECT 1 FROM project_job_outbox o WHERE o.project_deployment_id=w.project_deployment_id)
		AND NOT EXISTS (SELECT 1 FROM project_job_outbox o WHERE o.project_deployment_id=w.project_deployment_id AND o.published_at IS NULL)`)
	if err != nil {
		return err
	}
	if releaseID != "" {
		var pending bool
		err = p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM project_job_outbox
			WHERE project_deployment_id=$1::uuid AND published_at IS NULL)`, releaseID).Scan(&pending)
		if err != nil {
			return err
		}
		if pending {
			return ErrConflict
		} // Another publisher still owns a job.
	}
	return nil
}

func (p *Postgres) dispatchProjectJob(ctx context.Context, releaseID string, push func(context.Context, Deployment) error) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel() // Bound the row lock even if Redis is unresponsive.
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// A single short publisher per database avoids exhausting the small pool
	// with transactions that all need an extra connection for placement.
	// This transaction-scoped lock is released automatically on process death.
	var locked bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(72603125)`).Scan(&locked); err != nil {
		return false, err
	}
	if !locked {
		return false, nil
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT deployment_id::text FROM project_job_outbox
		WHERE published_at IS NULL AND ($1='' OR project_deployment_id=NULLIF($1,'')::uuid)
		AND ($1<>'' OR next_attempt_at <= now())
		ORDER BY next_attempt_at,project_deployment_id,ordinal LIMIT 1 FOR UPDATE SKIP LOCKED`, releaseID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	d, err := scanDeployment(tx.QueryRowContext(ctx, deploymentSelect+` WHERE d.id=$1::uuid`, id))
	if err != nil {
		return false, err
	}
	// Nonqueued means a previous ambiguous publish reached a worker, or the
	// operator cancelled. Never resurrect a terminal deployment.
	if d.Status == StatusQueued && !d.HasLease {
		if err := push(ctx, d); err != nil {
			// Leave intent pending and give other releases a turn on the next
			// sweep. Redis/capacity outages never exhaust execution retries.
			if _, saveErr := tx.ExecContext(ctx, `UPDATE project_job_outbox SET next_attempt_at=now()+interval '20 seconds'
				WHERE deployment_id=$1::uuid`, id); saveErr != nil {
				return false, errors.Join(err, saveErr)
			}
			if saveErr := tx.Commit(); saveErr != nil {
				return false, errors.Join(err, saveErr)
			}
			return false, err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE project_job_outbox SET published_at=now() WHERE deployment_id=$1::uuid`, id)
	if err != nil {
		return false, err
	}
	// Start the queue-loss grace period at publication, not at intent creation
	// (which may have preceded a long Redis outage). Do not touch live leases.
	_, err = tx.ExecContext(ctx, `UPDATE deployments SET updated_at=now()
		WHERE id=$1::uuid AND status='queued' AND lease_until IS NULL`, id)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}
