package proxy

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/store"
)

// Cookies ignore ports, so the browser sends the dashboard's session cookie
// to apps served from the same host. This runs real Caddy with the generated
// configuration and an echo upstream, and locks in that no app route
// forwards forge_session while the app's own cookies still arrive.
func TestRealCaddyDoesNotForwardSessionCookie(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}
	if err := exec.Command("docker", "image", "inspect", "caddy:2-alpine").Run(); err != nil {
		t.Skip("caddy:2-alpine is not available locally")
	}
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const app = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee2"
	body := RenderCaddyfile("127.0.0.1",
		[]store.Deployment{{ID: id, ApplicationID: app, HostPort: 9999, LocalHost: "shop"}},
		[]store.ApplicationDomain{{ApplicationID: app, Environment: store.EnvProduction, Hostname: "shop.example.test", Status: store.DomainActive}},
	)
	// The "app": it answers with the Cookie header it was given.
	body = append(body, "\n:9999 {\n\trespond \"got[{http.request.header.Cookie}]\"\n}\n"...)

	file := filepath.Join(t.TempDir(), "Caddyfile")
	if err := os.WriteFile(file, body, 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	container := run("create", "-p", "127.0.0.1::80", "caddy:2-alpine")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })
	run("cp", file, container+":/etc/caddy/Caddyfile")
	run("start", container)
	base := "http://" + strings.Fields(run("port", container, "80/tcp"))[0]

	get := func(host, path, referer string) (string, error) {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			return "", err
		}
		if host != "" {
			req.Host = host
		}
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		req.Header.Set("Cookie", "forge_session=SECRET1; theme=dark; forge_session=SECRET2; my_forge_session=keep")
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := get("", "/d/"+id+"/", ""); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("caddy did not start: %s", run("logs", container))
		}
		time.Sleep(200 * time.Millisecond)
	}

	routes := []struct{ name, host, path, referer string }{
		{name: "path route", path: "/d/" + id + "/"},
		{name: "localhost host route", host: "shop.localhost", path: "/"},
		{name: "referer asset route", path: "/assets/x.js", referer: base + "/d/" + id + "/"},
		{name: "custom domain", host: "shop.example.test", path: "/"},
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			got, err := get(rt.host, rt.path, rt.referer)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got, "got[") {
				t.Fatalf("request did not reach the app: %q", got)
			}
			if strings.Contains(got, "SECRET") {
				t.Fatalf("app received the session cookie: %q", got)
			}
			if !strings.Contains(got, "theme=dark") || !strings.Contains(got, "my_forge_session=keep") {
				t.Fatalf("app lost its own cookies: %q", got)
			}
		})
	}
}
