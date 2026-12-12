package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// reviewedPublicRoutes is the complete list of routes that may answer without
// a session. Adding a route here is a security decision: it must be argued in
// review, not slipped in by a new handler. Everything else must refuse.
var reviewedPublicRoutes = []string{
	"GET /health",
	"GET /auth/status",
	"POST /auth/bootstrap",
	"POST /auth/signup",
	"POST /auth/login",
	"GET /auth/github",
	"POST /auth/logout",
	"GET /integrations/github/callback",
	"POST /webhooks/github/{id}",
}

var routePattern = regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+) ([^"]+)"`)

// registeredRoutes reads the route table from the source, because Go's
// ServeMux cannot list its patterns. Reading it means a route added later is
// covered without anyone remembering to add a test.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("health.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range routePattern.FindAllStringSubmatch(string(src), -1) {
		out = append(out, m[1]+" "+m[2])
	}
	if len(out) < 50 {
		t.Fatalf("found only %d routes in health.go; the route-table parser is broken", len(out))
	}
	return out
}

func concretePath(pattern string) string {
	p := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(pattern, "00000000-0000-4000-8000-000000000001")
	return strings.TrimSuffix(p, "$")
}

func TestEveryRouteRefusesAnUnauthenticatedRequest(t *testing.T) {
	srv := appServer(newMemProjects(), newMemApps(), newMemDeployments())
	h := srv.Handler()

	var open []string
	refused := 0
	for _, route := range registeredRoutes(t) {
		method, pattern, _ := strings.Cut(route, " ")
		path := concretePath(pattern)
		// isPublicPath is the middleware's own allow-list, so this finds what
		// is really open. Asking it (not the reviewed list) is what makes the
		// comparison below meaningful.
		if isPublicPath(method, path) {
			open = append(open, route)
			continue
		}
		rec := httptest.NewRecorder()
		// No cookie, no Authorization header: a stranger on the network.
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader("{}")))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s answered %d without a session, want 401", route, rec.Code)
			continue
		}
		refused++
	}

	// What the middleware lets through must be exactly the reviewed list:
	// neither a stale entry nor a route that quietly became public.
	sort.Strings(open)
	want := append([]string(nil), reviewedPublicRoutes...)
	sort.Strings(want)
	if strings.Join(open, "|") != strings.Join(want, "|") {
		t.Errorf("routes the auth middleware treats as public:\n  %v\nreviewed list:\n  %v", open, want)
	}
	t.Logf("%d routes refused an unauthenticated request; %d are public by review", refused, len(open))
}

// The same refusal must hold for a request that carries a token which is not a
// session, and for a cookie holding garbage.
func TestEveryNonPublicRouteRefusesAForgedSession(t *testing.T) {
	srv := appServer(newMemProjects(), newMemApps(), newMemDeployments())
	h := srv.Handler()
	for _, route := range registeredRoutes(t) {
		method, pattern, _ := strings.Cut(route, " ")
		if isPublicPath(method, concretePath(pattern)) {
			continue
		}
		for name, set := range map[string]func(*http.Request){
			"bad bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer not-a-real-session-token") },
			"bad cookie": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "forged"}) },
		} {
			req := httptest.NewRequest(method, concretePath(pattern), strings.NewReader("{}"))
			set(req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s with %s answered %d, want 401", route, name, rec.Code)
			}
		}
	}
}
