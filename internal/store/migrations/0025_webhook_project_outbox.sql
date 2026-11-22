-- Keep the delivery's release identity even if the operator deletes the
-- project. A replay must never manufacture a replacement release.
ALTER TABLE github_webhook_deliveries ADD COLUMN IF NOT EXISTS project_deployment_id UUID;
CREATE UNIQUE INDEX IF NOT EXISTS github_webhook_deliveries_project_release_idx
    ON github_webhook_deliveries (project_deployment_id)
    WHERE project_deployment_id IS NOT NULL;

-- Inserted in the SAME transaction as the entire release and its children.
-- A null published_at is durable scheduling intent, not a failed build.
CREATE TABLE IF NOT EXISTS project_job_outbox (
    deployment_id UUID PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    project_deployment_id UUID NOT NULL REFERENCES project_deployments(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ,
    UNIQUE (project_deployment_id, ordinal)
);
CREATE INDEX IF NOT EXISTS project_job_outbox_pending_idx
    ON project_job_outbox (project_deployment_id, ordinal)
    WHERE published_at IS NULL;
