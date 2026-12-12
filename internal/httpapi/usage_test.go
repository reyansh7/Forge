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

// memUsage returns its samples to ANY caller on purpose. If the handler
// ever skipped its own owner check, a stranger would get data back.
type memUsage struct {
	mu      sync.Mutex
	samples []store.UsageSample
	asked   []string // owner ids ListUsage was called with
}

func (m *memUsage) ListUsage(_ context.Context, ownerID, _ string, since time.Time) ([]store.UsageSample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, ownerID)
	var out []store.UsageSample
	for _, s := range m.samples {
		if !s.SampledAt.Before(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

func usageFixture(t *testing.T, samples []store.UsageSample) (*Server, *memUsage, store.Application) {
	t.Helper()
	mem := newMemProjects()
	p, err := mem.CreateProject(context.Background(), testUserID, store.ProjectInput{Name: "demo", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	apps := newMemApps()
	app, err := apps.CreateApplication(context.Background(), p.ID, store.ApplicationInput{Name: "app", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	usage := &memUsage{samples: samples}
	srv := appServer(mem, apps, newMemDeployments())
	srv.Usage = usage
	return srv, usage, app
}

func threeSamples(dep string) []store.UsageSample {
	now := time.Now().UTC()
	mk := func(ago time.Duration, cpu int, mem int64, pids int) store.UsageSample {
		return store.UsageSample{DeploymentID: dep, NodeID: "n", SampledAt: now.Add(-ago),
			CPUMillis: cpu, MemUsedBytes: mem, MemLimitBytes: 256 << 20, Pids: pids}
	}
	return []store.UsageSample{mk(3*time.Minute, 100, 10<<20, 2), mk(2*time.Minute, 300, 30<<20, 5), mk(time.Minute, 200, 20<<20, 3)}
}

func TestUsageRequiresASession(t *testing.T) {
	srv, _, app := usageFixture(t, nil)
	rec := httptest.NewRecorder()
	// Not testHandler: it injects a session when none is present.
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/usage", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUsageWrongOwnerIsIndistinguishableFromUnknown(t *testing.T) {
	srv, usage, app := usageFixture(t, threeSamples("0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"))

	wrong := serveOther(srv, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/usage", nil))
	unknown := serveOther(srv, httptest.NewRequest(http.MethodGet, "/applications/00000000-0000-4000-8000-00000000dead/usage", nil))
	if wrong.Code != http.StatusNotFound || unknown.Code != http.StatusNotFound {
		t.Fatalf("wrong owner = %d, unknown = %d", wrong.Code, unknown.Code)
	}
	if wrong.Body.String() != unknown.Body.String() {
		t.Fatalf("a stranger can tell the application exists:\nwrong:   %s\nunknown: %s", wrong.Body.String(), unknown.Body.String())
	}
	if strings.Contains(wrong.Body.String(), "cpu_millis") {
		t.Fatal("usage data reached a stranger")
	}
	if len(usage.asked) != 0 {
		t.Fatalf("the store was queried for a stranger: %v", usage.asked)
	}
}

func TestUsageOwnerGetsSeriesAndSummary(t *testing.T) {
	const dep = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"
	srv, usage, app := usageFixture(t, threeSamples(dep))
	rec := httptest.NewRecorder()
	testHandler(srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/usage?window=1h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(usage.asked) != 1 || usage.asked[0] != testUserID {
		t.Fatalf("store asked for owner %v, want the session user", usage.asked)
	}
	var got struct {
		Window string `json:"window"`
		Series []struct {
			DeploymentID string `json:"deployment_id"`
			Points       []struct {
				CPUMillis int `json:"cpu_millis"`
			} `json:"points"`
			Summary struct {
				Samples int `json:"samples"`
				CPU     struct {
					Avg, P95, Max int
				} `json:"cpu_millis"`
				Mem struct {
					Max int64 `json:"max"`
				} `json:"mem_used_bytes"`
				PidsMax int `json:"pids_max"`
			} `json:"summary"`
		} `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err, rec.Body.String())
	}
	if got.Window != "1h" || len(got.Series) != 1 || got.Series[0].DeploymentID != dep {
		t.Fatalf("%+v", got)
	}
	s := got.Series[0]
	if len(s.Points) != 3 || s.Summary.Samples != 3 {
		t.Fatalf("points=%d summary=%+v", len(s.Points), s.Summary)
	}
	// 100, 200, 300 millicores: average 200, nearest-rank p95 is the top, max 300.
	if s.Summary.CPU.Avg != 200 || s.Summary.CPU.P95 != 300 || s.Summary.CPU.Max != 300 || s.Summary.Mem.Max != 30<<20 || s.Summary.PidsMax != 5 {
		t.Fatalf("summary %+v", s.Summary)
	}
	if s.Points[0].CPUMillis != 100 {
		t.Fatal("points must be oldest first")
	}
}

func TestUsageRejectsUnknownWindow(t *testing.T) {
	srv, _, app := usageFixture(t, nil)
	for _, w := range []string{"2h", "1y", "-1h", "1h;drop", "9999999999d"} {
		rec := httptest.NewRecorder()
		testHandler(srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/usage?window="+w, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("window %q: status = %d", w, rec.Code)
		}
	}
}

// Seven days at 30 seconds is 20160 points per container. The API caps what
// it sends; the summary still uses every raw sample.
func TestUsageDownsamplesLongSeriesButSummarisesAllSamples(t *testing.T) {
	const dep = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"
	now := time.Now().UTC()
	var many []store.UsageSample
	for i := 0; i < 2000; i++ {
		many = append(many, store.UsageSample{DeploymentID: dep, NodeID: "n", SampledAt: now.Add(-time.Duration(2000-i) * 30 * time.Second),
			CPUMillis: i % 1000, MemUsedBytes: 1 << 20, MemLimitBytes: 256 << 20, Pids: 1})
	}
	srv, _, app := usageFixture(t, many)
	rec := httptest.NewRecorder()
	testHandler(srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/applications/"+app.ID+"/usage?window=24h", nil))
	var got struct {
		Series []struct {
			Points  []json.RawMessage `json:"points"`
			Summary struct {
				Samples int `json:"samples"`
			} `json:"summary"`
		} `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Series) != 1 {
		t.Fatal(err, rec.Body.String()[:200])
	}
	if n := len(got.Series[0].Points); n > 300 {
		t.Fatalf("%d points sent, want at most 300", n)
	}
	if got.Series[0].Summary.Samples != 2000 {
		t.Fatalf("summary counted %d samples, want all 2000", got.Series[0].Summary.Samples)
	}
}
