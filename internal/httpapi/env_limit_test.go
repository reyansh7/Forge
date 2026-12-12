package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reyansh7/Forge/internal/store"
)

type tooLongEnv struct{ *memApps }

func (tooLongEnv) PutEnvVar(context.Context, string, string, string) error {
	return store.ErrEnvValueTooLong
}

// The operator's mistake is a 400 with the reason, not a 500.
func TestPutEnvTooLongOnceSealedIsBadRequest(t *testing.T) {
	projects := newMemProjects()
	project, err := projects.CreateProject(context.Background(), testUserID, store.ProjectInput{Name: "p", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	apps := newMemApps()
	app, err := apps.CreateApplication(context.Background(), project.ID, store.ApplicationInput{Name: "web", RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/applications/"+app.ID+"/env", strings.NewReader(`{"key":"BIG","value":"x"}`))
	testHandler(appServer(projects, tooLongEnv{apps}, nil)).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "env value is too long") {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}
