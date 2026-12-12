-- Increment 7.17: container usage telemetry.
--
-- One row is one reading of one live container: how much CPU, memory
-- and how many processes it used at sampled_at. The worker that started
-- the container writes it from `docker stats`. Nothing here changes a
-- container, a limit or a deployment; 7.17 only measures.
--
-- cpu_millis is thousandths of ONE core (500 = half a core), the same
-- unit as applications.cpu_millis. `docker stats` reports 100% for one
-- core, so cpu_millis = percent * 10. A container limited to 2 cores can
-- read up to 2000.
--
-- mem_limit_bytes is the cap Docker enforced when the sample was taken,
-- so a window that spans a limit change stays interpretable. The
-- deployment row does not record the limits it ran with.
--
-- (deployment_id, sampled_at) is unique: two workers that share a node
-- name can sample the same container in the same bucket and the second
-- insert is ignored instead of doubling the series. The worker rounds
-- sampled_at down to its interval to make buckets line up.
--
-- Samples go with their deployment (and so with the project). Rows
-- older than the retention window (default 7 days) are pruned by the
-- worker. No env value, secret or log text is stored here.

CREATE TABLE IF NOT EXISTS container_usage_samples (
    deployment_id UUID NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    node_id UUID NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    sampled_at TIMESTAMPTZ NOT NULL,
    cpu_millis INTEGER NOT NULL CHECK (cpu_millis BETWEEN 0 AND 1000000),
    mem_used_bytes BIGINT NOT NULL CHECK (mem_used_bytes >= 0),
    mem_limit_bytes BIGINT NOT NULL CHECK (mem_limit_bytes >= 0),
    pids INTEGER NOT NULL CHECK (pids >= 0),
    PRIMARY KEY (deployment_id, sampled_at)
);

-- Pruning scans by age across every deployment.
CREATE INDEX IF NOT EXISTS container_usage_samples_sampled_at_idx
    ON container_usage_samples (sampled_at);
