package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// maxUsageBatch bounds one multi-row INSERT. A node runs a few dozen
// containers; the cap only stops a bug from building a huge statement.
const maxUsageBatch = 500

// maxUsageRows bounds what ListUsage returns. Seven days at 30 seconds
// is 20160 rows per container, and an application can have a production
// and a preview container.
const maxUsageRows = 50000

// UsageSample is one reading of one live container.
//
// CPUMillis is thousandths of one core (docker stats percent * 10).
// MemLimitBytes is the cap Docker enforced when the reading was taken.
type UsageSample struct {
	DeploymentID  string
	NodeID        string
	SampledAt     time.Time
	CPUMillis     int
	MemUsedBytes  int64
	MemLimitBytes int64
	Pids          int
}

// InsertUsageSamples stores readings in one statement, so a sampling
// tick costs one connection from the pool of five, not one per container.
//
// ON CONFLICT DO NOTHING: a second worker that sampled the same
// container in the same bucket must not double the series. The CHECK
// constraints refuse impossible values; that error is returned, not
// swallowed, because it means the sampler parsed something wrong.
func (p *Postgres) InsertUsageSamples(ctx context.Context, samples []UsageSample) error {
	if len(samples) == 0 {
		return nil
	}
	if len(samples) > maxUsageBatch {
		return fmt.Errorf("usage: %d samples exceed the batch limit %d", len(samples), maxUsageBatch)
	}
	var b strings.Builder
	b.WriteString(`INSERT INTO container_usage_samples
		(deployment_id, node_id, sampled_at, cpu_millis, mem_used_bytes, mem_limit_bytes, pids) VALUES `)
	args := make([]any, 0, len(samples)*7)
	for i, s := range samples {
		if i > 0 {
			b.WriteString(",")
		}
		n := i * 7
		fmt.Fprintf(&b, "($%d::uuid,$%d::uuid,$%d,$%d,$%d,$%d,$%d)", n+1, n+2, n+3, n+4, n+5, n+6, n+7)
		args = append(args, s.DeploymentID, s.NodeID, s.SampledAt, s.CPUMillis, s.MemUsedBytes, s.MemLimitBytes, s.Pids)
	}
	b.WriteString(` ON CONFLICT (deployment_id, sampled_at) DO NOTHING`)
	if _, err := p.db.ExecContext(ctx, b.String(), args...); err != nil {
		return fmt.Errorf("insert usage samples: %w", err)
	}
	return nil
}

// ListUsage returns the samples of one application since the given time,
// oldest first, but only when ownerID owns the project. A wrong owner
// and an unknown application both return an empty list, so the caller
// cannot tell them apart. The owner check is in the query, not left to
// the handler, so a future caller cannot forget it.
func (p *Postgres) ListUsage(ctx context.Context, ownerID, applicationID string, since time.Time) ([]UsageSample, error) {
	return p.listUsage(ctx, ownerID, applicationID, since, maxUsageRows)
}

// listUsage is ListUsage with the row cap as a parameter so a test can
// exercise the cap without inserting fifty thousand rows.
func (p *Postgres) listUsage(ctx context.Context, ownerID, applicationID string, since time.Time, limit int) ([]UsageSample, error) {
	// The inner query takes the NEWEST rows up to the cap; the outer one
	// puts them back oldest first. Capping the oldest instead would hide
	// the most recent readings of a long window without any sign of it.
	rows, err := p.db.QueryContext(ctx, `
		SELECT deployment_id, node_id, sampled_at, cpu_millis, mem_used_bytes, mem_limit_bytes, pids
		FROM (
			SELECT s.deployment_id, s.node_id, s.sampled_at, s.cpu_millis,
			       s.mem_used_bytes, s.mem_limit_bytes, s.pids
			FROM container_usage_samples s
			JOIN deployments d ON d.id = s.deployment_id
			JOIN applications a ON a.id = d.application_id
			JOIN projects pr ON pr.id = a.project_id
			WHERE a.id = $2::uuid AND pr.owner_id = $1::uuid AND s.sampled_at >= $3
			ORDER BY s.sampled_at DESC
			LIMIT $4
		) newest
		ORDER BY sampled_at ASC
	`, ownerID, applicationID, since, limit)
	if err != nil {
		return nil, fmt.Errorf("list usage: %w", err)
	}
	defer rows.Close()
	var out []UsageSample
	for rows.Next() {
		var s UsageSample
		if err := rows.Scan(&s.DeploymentID, &s.NodeID, &s.SampledAt, &s.CPUMillis, &s.MemUsedBytes, &s.MemLimitBytes, &s.Pids); err != nil {
			return nil, fmt.Errorf("scan usage: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// PruneUsage deletes samples older than before and returns how many.
// It never touches a deployment or a container.
func (p *Postgres) PruneUsage(ctx context.Context, before time.Time) (int64, error) {
	return p.pruneUsage(ctx, before, pruneBatch)
}

// pruneBatch is rows per DELETE statement. Small enough that one statement
// finishes in well under a second on a large table.
const pruneBatch = 10000

// pruneUsage deletes in batches. Each batch is its own autocommitted
// statement on purpose: a single huge DELETE is one transaction, so if it
// outlasts the caller's timeout everything rolls back and the next attempt
// starts from zero (a backlog could then never clear). With batches, a pass
// that runs out of time has still committed everything it deleted, and the
// next pass resumes. It stops when a batch comes back short, or on ctx.
// The (deployment_id, sampled_at) primary key identifies rows, so no
// physical row id is needed.
func (p *Postgres) pruneUsage(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = pruneBatch // a zero batch would delete nothing and never end the loop
	}
	var total int64
	for {
		res, err := p.db.ExecContext(ctx, `
			DELETE FROM container_usage_samples
			WHERE (deployment_id, sampled_at) IN (
				SELECT deployment_id, sampled_at FROM container_usage_samples
				WHERE sampled_at < $1 LIMIT $2)
		`, before, batch)
		if err != nil {
			return total, fmt.Errorf("prune usage: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("prune usage: %w", err)
		}
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// SizingSample is one usage reading joined with the limits its container
// started with. MemoryMB and CPUMillisLimit are 0 when the deployment started
// before migration 0027 recorded them: unknown, not a default.
type SizingSample struct {
	DeploymentID   string
	SampledAt      time.Time
	CPUMillis      int
	MemUsedBytes   int64
	MemoryMB       int
	CPUMillisLimit int
}

// ListSizingSamples returns the newest production samples of one application
// (up to maxUsageRows, oldest first) with each container's recorded limits.
// Production only: a preview is a different workload, and mixing it in would
// size the application from the wrong data. Owner-scoped like ListUsage.
func (p *Postgres) ListSizingSamples(ctx context.Context, ownerID, applicationID string, since time.Time) ([]SizingSample, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT deployment_id, sampled_at, cpu_millis, mem_used_bytes, memory_mb, cpu_limit
		FROM (
			SELECT s.deployment_id, s.sampled_at, s.cpu_millis, s.mem_used_bytes,
			       COALESCE(d.memory_mb, 0) AS memory_mb, COALESCE(d.cpu_millis, 0) AS cpu_limit
			FROM container_usage_samples s
			JOIN deployments d ON d.id = s.deployment_id
			JOIN applications a ON a.id = d.application_id
			JOIN projects pr ON pr.id = a.project_id
			WHERE a.id = $2::uuid AND pr.owner_id = $1::uuid AND s.sampled_at >= $3
			  AND d.environment = 'production'
			ORDER BY s.sampled_at DESC
			LIMIT $4
		) newest
		ORDER BY sampled_at ASC
	`, ownerID, applicationID, since, maxUsageRows)
	if err != nil {
		return nil, fmt.Errorf("list sizing samples: %w", err)
	}
	defer rows.Close()
	var out []SizingSample
	for rows.Next() {
		var s SizingSample
		if err := rows.Scan(&s.DeploymentID, &s.SampledAt, &s.CPUMillis, &s.MemUsedBytes, &s.MemoryMB, &s.CPUMillisLimit); err != nil {
			return nil, fmt.Errorf("scan sizing sample: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
