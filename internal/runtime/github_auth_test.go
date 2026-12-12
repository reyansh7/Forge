package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// repository_url is editable, while the token follows the application's
// GitHub binding. This locks in that real git never presents that token to a
// server other than GitHub.
func TestGitAuthTokenNotSentToOtherHost(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	var (
		mu   sync.Mutex
		seen []string
	)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer other.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := append(gitCommandConfig(), "ls-remote", "--", other.URL+"/owner/repo.git")
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = gitAuthEnv("not-a-real-token")
	// The server answers 404, so git fails. Only the request matters.
	out, _ := cmd.CombinedOutput()

	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatalf("git never contacted the server: %s", out)
	}
	for _, header := range seen {
		if header != "" {
			t.Fatal("git sent the GitHub token to a non-GitHub server")
		}
	}
}

// The other half of the contract: clones from github.com still authenticate.
// git itself resolves which configuration applies to a URL.
func TestGitAuthTokenAppliesToGitHub(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	headerFor := func(url string) string {
		cmd := exec.Command("git", "config", "--get-urlmatch", "http.extraHeader", url)
		cmd.Env = gitAuthEnv("not-a-real-token")
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	if got := headerFor("https://github.com/owner/repo.git"); !strings.HasPrefix(got, "Authorization: Basic ") {
		t.Fatalf("github.com header = %q, want Basic authorization", got)
	}
	for _, url := range []string{
		"https://example.com/owner/repo.git",
		"https://github.com.example.com/owner/repo.git",
		"http://github.com/owner/repo.git",
	} {
		if got := headerFor(url); got != "" {
			t.Fatalf("%s would receive the token", url)
		}
	}
}
