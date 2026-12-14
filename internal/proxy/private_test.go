package proxy

import (
	"strings"
	"testing"

	"github.com/reyansh7/Forge/internal/store"
)

// The periodic reconcile writes every LIVE row, so the renderer itself has
// to leave private services out.
func TestPrivateServiceIsNeverRouted(t *testing.T) {
	const public, private = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	raw := string(RenderCaddyfile("127.0.0.1", []store.Deployment{
		{ID: public, HostPort: 4001, PublicURL: "http://web.localhost:9080/"},
		{ID: private, ApplicationID: "api", Environment: store.EnvProduction, HostPort: 4002, PublicURL: store.InternalServiceURL("api", 5000)},
	}, []store.ApplicationDomain{{ApplicationID: "api", Hostname: "api.example.com", Environment: store.EnvProduction, Status: store.DomainActive}}))
	if strings.Contains(raw, "api.example.com") {
		t.Fatalf("private service has a custom domain site: %s", raw)
	}
	if !strings.Contains(raw, public) {
		t.Fatalf("public service lost its route: %s", raw)
	}
	if strings.Contains(raw, private) || strings.Contains(raw, "4002") {
		t.Fatalf("private service is exposed: %s", raw)
	}
	for _, u := range []string{"", "http://web.localhost:9080/", "http://127.0.0.1:9080/d/x/", "https://web.example.com/"} {
		if store.IsInternalServiceURL(u) {
			t.Fatalf("%q treated as private", u)
		}
	}
}

// Whatever a service is called, the address built from its alias must be
// recognised as private, or the proxy would publish it.
func TestEveryAliasMakesARecognisedInternalURL(t *testing.T) {
	const app = "33333333-3333-3333-3333-333333333333"
	for _, c := range [][2]string{{"localhost", ""}, {"Localhost", ""}, {"api", "localhost"}, {"a.b", ""}, {"host", ""}, {"", ""}, {"api", "my-api"}} {
		alias := store.BridgeAlias(c[0], c[1], app)
		if u := store.InternalServiceURL(alias, 8080); !store.IsInternalServiceURL(u) {
			t.Fatalf("name %q local host %q gives %q, which would be routed", c[0], c[1], u)
		}
	}
}
