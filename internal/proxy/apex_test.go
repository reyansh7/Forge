package proxy

import (
	"strings"
	"testing"
)

// The dashboard may live on the apps zone itself (forge.example.com with
// applications on {slug}.forge.example.com).
func TestControlPlaneSiteOnTheApex(t *testing.T) {
	site := controlPlaneSite("forge.example.com", "forge.example.com", "127.0.0.1:3000")
	for _, want := range []string{
		"http://forge.example.com {\n\tredir https://forge.example.com{uri} permanent",
		"https://forge.example.com {",
		"issuer acme",
		"reverse_proxy 127.0.0.1:3000",
	} {
		if !strings.Contains(site, want) {
			t.Fatalf("missing %q in %s", want, site)
		}
	}
	if strings.Contains(site, "*") {
		t.Fatalf("the dashboard site must not match application subdomains: %s", site)
	}
}
