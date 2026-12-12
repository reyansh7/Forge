package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/reyansh7/Forge/internal/rightsize"
	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
)

// SizingStore is the read side of right-sizing (7.18).
type SizingStore interface {
	ListSizingSamples(ctx context.Context, ownerID, applicationID string, since time.Time) ([]store.SizingSample, error)
}

// recommendationWindow is how far back samples are read: the retention
// default, so everything still stored is considered.
const recommendationWindow = 7 * 24 * time.Hour

type memoryAdvice struct {
	CurrentMB     int  `json:"current_mb"`
	RecommendedMB int  `json:"recommended_mb"`
	PeakMB        int  `json:"peak_mb"`
	Change        bool `json:"change"`
}

type cpuAdvice struct {
	CurrentMillis     int  `json:"current_millis"`
	RecommendedMillis int  `json:"recommended_millis"`
	P95Millis         int  `json:"p95_millis"`
	Change            bool `json:"change"`
}

// getApplicationRecommendation answers GET /applications/{id}/recommendation.
//
// Read-only by construction: it reads samples and returns numbers. There is
// no way through this route to change a limit (applying one is a later
// increment). Authorization is the same as the usage route: loadApplication
// gives one 404 for unknown and for not-owned, and the store query is
// owner-scoped as well.
func (s *Server) getApplicationRecommendation(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApplication(w, r)
	if !ok {
		return
	}
	actor, ok := ActorFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if s.Sizing == nil {
		writeError(w, http.StatusInternalServerError, "right-sizing is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := s.Sizing.ListSizingSamples(ctx, actor.UserID, app.ID, time.Now().UTC().Add(-recommendationWindow))
	if err != nil {
		s.logger().Error("list sizing samples failed", "err", err)
		writeError(w, http.StatusInternalServerError, "failed to read usage")
		return
	}

	// The limits a NEXT deploy would use: the stored values with the
	// defaults filled in, exactly as the worker resolves them.
	budget := runtime.Resources{MemoryMB: app.MemoryMB, CPUMillis: app.CPUMillis, Pids: app.PidsLimit}.Resolved()
	current := rightsize.Limits{MemoryMB: budget.MemoryMB, CPUMillis: budget.CPUMillis}
	samples := make([]rightsize.Sample, len(rows))
	for i, row := range rows {
		samples[i] = rightsize.Sample{
			At: row.SampledAt, CPUMillis: row.CPUMillis, MemUsedBytes: row.MemUsedBytes,
			Limits: rightsize.Limits{MemoryMB: row.MemoryMB, CPUMillis: row.CPUMillisLimit},
		}
	}
	res := rightsize.Recommend(samples, current)

	body := map[string]any{
		"environment":      "production",
		"status":           res.Status,
		"reason":           res.Reason,
		"samples_used":     res.Used,
		"samples_excluded": res.Excluded,
		"span_seconds":     int64(res.Span.Seconds()),
		"note":             "A suggestion, not a change: nothing was applied. Savings are an estimate of reserved capacity, not a bill. Based on production samples taken every 30 seconds under the current limits only.",
	}
	if res.Status != rightsize.StatusInsufficient {
		body["memory"] = memoryAdvice{CurrentMB: res.Memory.Current, RecommendedMB: res.Memory.Recommended, PeakMB: res.Memory.Observed, Change: res.Memory.Change}
		body["cpu"] = cpuAdvice{CurrentMillis: res.CPU.Current, RecommendedMillis: res.CPU.Recommended, P95Millis: res.CPU.Observed, Change: res.CPU.Change}
		// Negative means the suggestion would free reserved capacity.
		body["reserved_change"] = map[string]int{
			"memory_mb":  res.Memory.Recommended - res.Memory.Current,
			"cpu_millis": res.CPU.Recommended - res.CPU.Current,
		}
	}
	writeJSON(w, http.StatusOK, body)
}
