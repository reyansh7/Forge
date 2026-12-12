package httpapi

import (
	"net/http"
	"net/url"
	"strings"
)

// SameSite=Lax is not enough for Forge. Deployed apps are untrusted and run
// on the same host as the dashboard (another port, or *.localhost), which
// browsers call "same-site", so they can make the operator's browser POST
// here with the session cookie attached. Checking the origin of every write
// closes that without a token for the dashboard to carry around.

// withOriginCheck refuses state-changing requests that a browser sent on
// behalf of another origin. Reads are left alone: the browser's same-origin
// policy already hides the response from the other page.
func (s *Server) withOriginCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !s.sameOriginWrite(r) {
				writeError(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginWrite reports whether the request came from the dashboard or
// from a client that is not a browser page at all.
//
// A page cannot forge Sec-Fetch-Site or Origin, and cannot add
// X-Forwarded-Host without a CORS preflight, which this API never approves.
// The dashboard's rewrite replaces Host, so the browser-facing host arrives
// in X-Forwarded-Host.
func (s *Server) sameOriginWrite(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "same-origin" || site == "none" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		// curl, the CLI and GitHub webhooks send neither header.
		return site == ""
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if base, err := url.Parse(s.PublicBase); err == nil && base.Host != "" &&
		strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host) {
		return true
	}
	// Browsers omit Sec-Fetch-Site on plain HTTP outside localhost. With
	// it present, the browser has already said this is another origin.
	if site != "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host) || strings.EqualFold(u.Host, r.Header.Get("X-Forwarded-Host"))
}
