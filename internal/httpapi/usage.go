package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/reyansh7/Forge/internal/store"
)

// UsageStore is the read side of container usage telemetry (7.17).
// The worker writes the samples; the API only reads them.
type UsageStore interface {
	// ListUsage must scope by ownerID itself: Postgres joins to the
	// project owner, so a caller that forgets the check still gets nothing.
	ListUsage(ctx context.Context, ownerID, applicationID string, since time.Time) ([]store.UsageSample, error)
}

// usageWindows is the allow-list for ?window=. A free-form duration would
// let a client ask for an unbounded scan.
var usageWindows = map[string]time.Duration{
	"1h":  time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
}

// maxUsagePoints caps the points returned per container. Seven days at
// 30 seconds is 20160; the dashboard cannot draw that and the response
// would be megabytes. Summaries still use every raw sample.
const maxUsagePoints = 288

type usagePoint struct {
	At            time.Time `json:"t"`
	CPUMillis     int       `json:"cpu_millis"`
	MemUsedBytes  int64     `json:"mem_used_bytes"`
	MemLimitBytes int64     `json:"mem_limit_bytes"`
	Pids          int       `json:"pids"`
}

type usageStat struct {
	Avg int `json:"avg"`
	P95 int `json:"p95"`
	Max int `json:"max"`
}

type usageStatBytes struct {
	Avg int64 `json:"avg"`
	P95 int64 `json:"p95"`
	Max int64 `json:"max"`
}

type usageSummary struct {
	Samples int            `json:"samples"`
	CPU     usageStat      `json:"cpu_millis"`
	Mem     usageStatBytes `json:"mem_used_bytes"`
	PidsMax int            `json:"pids_max"`
}

type usageSeries struct {
	DeploymentID string       `json:"deployment_id"`
	Points       []usagePoint `json:"points"`
	Summary      usageSummary `json:"summary"`
}

// getApplicationUsage answers GET /applications/{id}/usage?window=1h|24h|7d.
//
// Authorization: loadApplication requires a session and returns the same
// 404 for a missing application and for one the caller does not own, and
// the store query is owner-scoped as well. Nothing here writes.
func (s *Server) getApplicationUsage(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApplication(w, r)
	if !ok {
		return
	}
	actor, ok := ActorFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.Usage == nil {
		writeError(w, http.StatusInternalServerError, "usage is not configured")
		return
	}
	// r.URL.Query() silently drops a pair it cannot parse (for example one
	// containing ";"), which would turn a malformed window into the default.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "malformed query string")
		return
	}
	window := q.Get("window")
	if window == "" {
		window = "1h"
	}
	span, known := usageWindows[window]
	if !known {
		writeError(w, http.StatusBadRequest, "window must be 1h, 24h or 7d")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := s.Usage.ListUsage(ctx, actor.UserID, app.ID, time.Now().UTC().Add(-span))
	if err != nil {
		s.logger().Error("list usage failed", "err", err)
		writeError(w, http.StatusInternalServerError, "failed to read usage")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"window": window, "series": buildUsageSeries(rows)})
}

// buildUsageSeries groups samples by deployment (a production and a
// preview container, or an old and a new release, are separate series).
// Input is oldest first; output order is by first appearance.
func buildUsageSeries(rows []store.UsageSample) []usageSeries {
	byDep := map[string][]store.UsageSample{}
	var order []string
	for _, r := range rows {
		if _, seen := byDep[r.DeploymentID]; !seen {
			order = append(order, r.DeploymentID)
		}
		byDep[r.DeploymentID] = append(byDep[r.DeploymentID], r)
	}
	out := make([]usageSeries, 0, len(order))
	for _, id := range order {
		raw := byDep[id]
		out = append(out, usageSeries{DeploymentID: id, Points: downsample(raw, maxUsagePoints), Summary: summarize(raw)})
	}
	return out
}

func summarize(rows []store.UsageSample) usageSummary {
	sum := usageSummary{Samples: len(rows)}
	if len(rows) == 0 {
		return sum
	}
	cpu := make([]int, len(rows))
	mem := make([]int64, len(rows))
	var cpuTotal int
	var memTotal int64
	for i, r := range rows {
		cpu[i], mem[i] = r.CPUMillis, r.MemUsedBytes
		cpuTotal += r.CPUMillis
		memTotal += r.MemUsedBytes
		if r.Pids > sum.PidsMax {
			sum.PidsMax = r.Pids
		}
	}
	sort.Ints(cpu)
	sort.Slice(mem, func(i, j int) bool { return mem[i] < mem[j] })
	// Nearest-rank percentile: the smallest value with at least 95% of
	// samples at or below it. Simple, and never invents a value between two readings.
	rank := (95*len(rows) + 99) / 100
	sum.CPU = usageStat{Avg: cpuTotal / len(rows), P95: cpu[rank-1], Max: cpu[len(cpu)-1]}
	sum.Mem = usageStatBytes{Avg: memTotal / int64(len(rows)), P95: mem[rank-1], Max: mem[len(mem)-1]}
	return sum
}

// downsample reduces rows to at most limit points by averaging equal
// groups of consecutive samples (max for pids, so a spike stays visible).
func downsample(rows []store.UsageSample, limit int) []usagePoint {
	if len(rows) <= limit {
		pts := make([]usagePoint, len(rows))
		for i, r := range rows {
			pts[i] = usagePoint{r.SampledAt, r.CPUMillis, r.MemUsedBytes, r.MemLimitBytes, r.Pids}
		}
		return pts
	}
	group := (len(rows) + limit - 1) / limit
	pts := make([]usagePoint, 0, limit)
	for start := 0; start < len(rows); start += group {
		end := min(start+group, len(rows))
		chunk := rows[start:end]
		var cpu int
		var mem int64
		p := usagePoint{At: chunk[0].SampledAt, MemLimitBytes: chunk[len(chunk)-1].MemLimitBytes}
		for _, r := range chunk {
			cpu += r.CPUMillis
			mem += r.MemUsedBytes
			p.Pids = max(p.Pids, r.Pids)
		}
		p.CPUMillis = cpu / len(chunk)
		p.MemUsedBytes = mem / int64(len(chunk))
		pts = append(pts, p)
	}
	return pts
}
