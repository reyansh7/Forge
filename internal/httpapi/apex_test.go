package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reyansh7/Forge/internal/store"
)

const apexZone = "forge.example.com"

// With the dashboard on the apex, an application must not be able to take
// the apex or any name under it through a custom domain.
func TestApexCannotBeClaimedAsCustomDomain(t *testing.T) {
	mem := newMemProjects()
	p, err := mem.CreateProject(context.Background(), testUserID, store.ProjectInput{Name: "demo", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	apps := newMemApps()
	app, err := apps.CreateApplication(context.Background(), p.ID, store.ApplicationInput{Name: "web", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	srv := appServer(mem, apps, newMemDeployments())
	srv.Domains = newMemDomains()
	srv.AppsDomain, srv.ControlHost = apexZone, apexZone
	for _, host := range []string{apexZone, "FORGE.example.com.", "other." + apexZone} {
		rec := httptest.NewRecorder()
		body := `{"hostname":"` + host + `","environment":"production"}`
		req := httptest.NewRequest(http.MethodPost, "/applications/"+app.ID+"/domains", bytes.NewReader([]byte(body)))
		testHandler(srv).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s", host, rec.Code, rec.Body.String())
		}
	}
}

func TestReservedNamesUnderTheApex(t *testing.T) {
	for _, slug := range []string{"www", "console", "dashboard", "forge", "admin", "api"} {
		if host, err := store.PlatformHostname(slug, apexZone); err == nil {
			t.Fatalf("an application could take %s", host)
		}
	}
	if host, err := store.PlatformHostname("", apexZone); err == nil {
		t.Fatalf("an empty slug produced %s", host)
	}
}

// Application subdomains are the same site as the apex, so SameSite=Lax
// sends the session cookie with their requests. Only the origin check stops
// such a write.
func TestAppSubdomainCannotWriteToTheApex(t *testing.T) {
	for origin, want := range map[string]int{
		"https://" + apexZone:      http.StatusCreated,
		"https://evil." + apexZone: http.StatusForbidden,
		"http://" + apexZone:       http.StatusForbidden,
	} {
		srv := projectServer(newMemProjects())
		srv.PublicBase = "https://" + apexZone
		req := httptest.NewRequest(http.MethodPost, "/projects", strings.NewReader(`{"name":"planted","repository_url":"forge://hello"}`))
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: testSessionToken})
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: status = %d, want %d, body=%s", origin, rec.Code, want, rec.Body.String())
		}
	}
}
