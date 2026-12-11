package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A deployed app on another port of the same host is "same-site", so
// SameSite=Lax still attaches the session cookie to its requests.
func TestCrossOriginWritesAreRefused(t *testing.T) {
	const body = `{"name":"planted","repository_url":"forge://hello"}`
	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{name: "app on another port", headers: map[string]string{"Origin": "http://127.0.0.1:9080", "Sec-Fetch-Site": "same-site"}, want: http.StatusForbidden},
		{name: "other site", headers: map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, want: http.StatusForbidden},
		{name: "old browser, other origin", headers: map[string]string{"Origin": "http://127.0.0.1:9080"}, want: http.StatusForbidden},
		{name: "opaque origin", headers: map[string]string{"Origin": "null"}, want: http.StatusForbidden},
		{name: "dashboard", headers: map[string]string{"Origin": "http://127.0.0.1:3000", "Sec-Fetch-Site": "same-origin"}, want: http.StatusCreated},
		{name: "dashboard over plain http", headers: map[string]string{"Origin": "http://forge.lan:3000", "X-Forwarded-Host": "forge.lan:3000"}, want: http.StatusCreated},
		{name: "configured public base", headers: map[string]string{"Origin": "https://console.example.test"}, want: http.StatusCreated},
		{name: "command line client", want: http.StatusCreated},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := projectServer(newMemProjects())
			srv.PublicBase = "https://console.example.test"
			req := httptest.NewRequest(http.MethodPost, "/projects", strings.NewReader(body))
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: testSessionToken})
			// A "simple" content type needs no CORS preflight.
			req.Header.Set("Content-Type", "text/plain")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d, body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
