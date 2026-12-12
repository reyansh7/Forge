package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/store"
)

// memSizing answers ANY caller on purpose, so a handler that skipped its own
// owner check would leak data to a stranger.
type memSizing struct {
	mu      sync.Mutex
	samples []store.SizingSample
	asked   []string
}

func (m *memSizing) ListSizingSamples(_ context.Context, ownerID, _ string, _ time.Time) ([]store.SizingSample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, ownerID)
	return m.samples, nil
}

func recommendationFixture(t *testing.T, samples []store.SizingSample) (*Server, *memSizing, store.Application) {
	t.Helper()
	srv, _, app := usageFixture(t, nil)
	sz := &memSizing{samples: samples}
	srv.Sizing = sz
	return srv, sz, app
}

// 3000 samples over 25 hours, every one under the application's resolved
// default limits (256 MiB, 500 millicores), a steady 100 MiB and 100 millicores.
func steadySizing(memMB, cpuLimit int) []store.SizingSample {
	now := time.Now().UTC()
	out := make([]store.SizingSample, 3000)
	for i := range out {
		out[i] = store.SizingSample{
			DeploymentID: "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111",
			SampledAt:    now.Add(-25*time.Hour + time.Duration(i)*25*time.Hour/3000),
			CPUMillis:    100, MemUsedBytes: 100 << 20, MemoryMB: memMB, CPUMillisLimit: cpuLimit,
		}
	}
	return out
}

func TestRecommendationRequiresASession(t *testing.T) {
	srv, _, app := recommendationFixture(t, nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/recommendation", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRecommendationWrongOwnerIsIndistinguishableFromUnknown(t *testing.T) {
	srv, sz, app := recommendationFixture(t, steadySizing(256, 500))
	wrong := serveOther(srv, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/recommendation", nil))
	unknown := serveOther(srv, httptest.NewRequest(http.MethodGet, "/applications/00000000-0000-4000-8000-00000000dead/recommendation", nil))
	if wrong.Code != http.StatusNotFound || unknown.Code != http.StatusNotFound {
		t.Fatalf("wrong owner = %d, unknown = %d", wrong.Code, unknown.Code)
	}
	if wrong.Body.String() != unknown.Body.String() {
		t.Fatalf("a stranger can tell the application exists:\n%s\n%s", wrong.Body.String(), unknown.Body.String())
	}
	if strings.Contains(wrong.Body.String(), "recommended") || len(sz.asked) != 0 {
		t.Fatalf("data reached or store queried for a stranger: %v", sz.asked)
	}
}

type recommendationBody struct {
	Status          string `json:"status"`
	Reason          string `json:"reason"`
	SamplesUsed     int    `json:"samples_used"`
	SamplesExcluded int    `json:"samples_excluded"`
	Memory          struct {
		CurrentMB     int  `json:"current_mb"`
		RecommendedMB int  `json:"recommended_mb"`
		PeakMB        int  `json:"peak_mb"`
		Change        bool `json:"change"`
	} `json:"memory"`
	CPU struct {
		CurrentMillis     int  `json:"current_millis"`
		RecommendedMillis int  `json:"recommended_millis"`
		P95Millis         int  `json:"p95_millis"`
		Change            bool `json:"change"`
	} `json:"cpu"`
	Note string `json:"note"`
}

func getRecommendation(t *testing.T, srv *Server, appID string) recommendationBody {
	t.Helper()
	rec := httptest.NewRecorder()
	testHandler(srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+appID+"/recommendation", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got recommendationBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// The application has no explicit limits, so it runs on the defaults
// (256 MiB, 500 millicores); samples under exactly those limits are used.
func TestRecommendationUsesTheApplicationsResolvedLimits(t *testing.T) {
	srv, sz, app := recommendationFixture(t, steadySizing(256, 500))
	got := getRecommendation(t, srv, app.ID)
	if len(sz.asked) != 1 || sz.asked[0] != testUserID {
		t.Fatalf("store asked for %v, want the session user", sz.asked)
	}
	if got.Status != "ok" || got.SamplesUsed != 3000 || got.SamplesExcluded != 0 {
		t.Fatalf("%+v", got)
	}
	if got.Memory.CurrentMB != 256 || got.Memory.RecommendedMB != 160 || got.Memory.PeakMB != 100 || !got.Memory.Change {
		t.Fatalf("memory %+v", got.Memory)
	}
	if got.CPU.CurrentMillis != 500 || got.CPU.RecommendedMillis != 150 || got.CPU.P95Millis != 100 || !got.CPU.Change {
		t.Fatalf("cpu %+v", got.CPU)
	}
	if !strings.Contains(got.Note, "estimate") {
		t.Fatalf("the response must say a saving is an estimate of reserved capacity: %q", got.Note)
	}
}

// Samples measured under another budget, or with unknown limits, are not used.
func TestRecommendationNeverMixesLimits(t *testing.T) {
	mixed := append(steadySizing(256, 500), steadySizing(1024, 2000)...)
	mixed = append(mixed, steadySizing(0, 0)...) // started before limits were recorded
	srv, _, app := recommendationFixture(t, mixed)
	got := getRecommendation(t, srv, app.ID)
	if got.SamplesUsed != 3000 || got.SamplesExcluded != 6000 {
		t.Fatalf("used %d excluded %d, want 3000 and 6000", got.SamplesUsed, got.SamplesExcluded)
	}
}

func TestRecommendationWithNoDataSaysWhy(t *testing.T) {
	srv, _, app := recommendationFixture(t, nil)
	got := getRecommendation(t, srv, app.ID)
	if got.Status != "insufficient_data" || got.Reason == "" {
		t.Fatalf("%+v", got)
	}
}

// Read-only: nothing but GET is routed, so no verb can change a limit.
func TestRecommendationIsReadOnly(t *testing.T) {
	srv, _, app := recommendationFixture(t, steadySizing(256, 500))
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := httptest.NewRecorder()
		testHandler(srv).ServeHTTP(rec, httptest.NewRequest(method, "/applications/"+app.ID+"/recommendation", nil))
		if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d; the route must be GET only", method, rec.Code)
		}
	}
}
