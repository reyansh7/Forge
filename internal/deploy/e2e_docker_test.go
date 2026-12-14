package deploy

// Fault injection against the real pipeline: PostgreSQL, Redis, Docker
// and a systemd-managed Caddy on the same Linux host, as on the server.
// Only the Git fetch is replaced. It restarts Caddy and Redis, so it is
// meant for a disposable machine and is off unless FORGE_TEST_E2E=1.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/proxy"
	"github.com/reyansh7/Forge/internal/queue"
	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/store"
	"github.com/reyansh7/Forge/internal/worker"
)

type dockerfileFetch struct{ content *string }

func (f dockerfileFetch) Fetch(_ context.Context, _, dest string) error {
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, "Dockerfile"), []byte(*f.content), 0o600)
}

func serves(version string) string {
	return "FROM python:3.12-alpine\nRUN mkdir /srv/w && echo " + version + " > /srv/w/index.html\nEXPOSE 8080\nCMD [\"python\",\"-m\",\"http.server\",\"8080\",\"-d\",\"/srv/w\"]\n"
}

func sh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func TestEndToEndFaults(t *testing.T) {
	if os.Getenv("FORGE_TEST_E2E") != "1" {
		t.Skip("set FORGE_TEST_E2E=1 on a disposable Linux host with Docker, Caddy and Redis")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	pg, err := store.NewPostgres(ctx, os.Getenv("FORGE_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var secret [16]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	hash, err := store.HashPassword(hex.EncodeToString(secret[:]))
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Format("150405000")
	owner, err := pg.CreateUser(ctx, "e2e"+stamp, hash)
	if err != nil {
		t.Fatal(err)
	}
	project, err := pg.CreateProject(ctx, owner.ID, store.ProjectInput{Name: "e2e-" + stamp, RepositoryURL: store.SampleHelloURL})
	if err != nil {
		t.Fatal(err)
	}
	apps, err := pg.ListApplicationsByProject(ctx, project.ID)
	if err != nil || len(apps) == 0 {
		t.Fatalf("apps: %v %v", apps, err)
	}
	app := apps[0]

	source := serves("v1")
	host := runtime.HostDocker{BuildCgroupParent: "forgebuild.slice"}
	base := Handler{
		Store: pg, Fetcher: dockerfileFetch{&source}, Builder: host, Runner: host,
		Router:       proxy.Caddy{AdminURL: "http://127.0.0.1:2019", UpstreamHost: "127.0.0.1", AdminBind: "127.0.0.1:2019"},
		WorkspaceDir: t.TempDir(), ProxyBase: "http://127.0.0.1:80",
		HealthTimeout: 15 * time.Second, BuildTimeout: 2 * time.Minute, RouteMu: &sync.Mutex{},
		BuildCache: pg,
	}

	run := func(h Handler, d store.Deployment) store.Deployment {
		t.Helper()
		id, err := queue.NewID()
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(deployPayload{DeploymentID: d.ID})
		if err := h.Handle(ctx, queue.Job{ID: id, Type: queue.TypeDeploy, Payload: payload}); err != nil {
			t.Logf("handle: %v", err)
		}
		got, err := pg.GetDeployment(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	deploy := func(h Handler, dockerfile string) store.Deployment {
		t.Helper()
		source = dockerfile
		d, err := pg.CreateDeploymentIn(ctx, app.ID, store.EnvProduction)
		if err != nil {
			t.Fatal(err)
		}
		return run(h, d)
	}

	var appHost string
	body := func() string {
		req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:80/", nil)
		req.Host = appHost
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return "error"
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return strings.TrimSpace(string(b))
	}
	serving := func(want, after string) {
		t.Helper()
		var got string
		for i := 0; i < 50; i++ {
			if got = body(); got == want {
				t.Logf("OK %s: route serves %s", after, want)
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("after %s: route serves %q, want %q", after, got, want)
	}
	failed := func(d store.Deployment, contains string) {
		t.Helper()
		if d.Status != store.StatusFailed || !strings.Contains(d.ErrorMessage, contains) {
			t.Fatalf("status = %s, message = %q, want failed with %q", d.Status, d.ErrorMessage, contains)
		}
		t.Logf("reported: %.140s", strings.ReplaceAll(d.ErrorMessage, "\n", " "))
	}

	v1 := deploy(base, serves("v1"))
	if v1.Status != store.StatusLive {
		t.Fatalf("v1 = %s %s", v1.Status, v1.ErrorMessage)
	}
	u, err := url.Parse(v1.PublicURL)
	if err != nil {
		t.Fatal(err)
	}
	appHost = u.Hostname()
	serving("v1", "first deploy")

	failed(deploy(base, "FROM python:3.12-alpine\nRUN echo broken-build && false\n"), "docker build")
	serving("v1", "failed build")

	failed(deploy(base, "FROM python:3.12-alpine\nEXPOSE 8080\nCMD [\"false\"]\n"), "")
	serving("v1", "release that exits at start")

	failed(deploy(base, "FROM python:3.12-alpine\nEXPOSE 8080\nCMD [\"sleep\",\"300\"]\n"), "readiness")
	serving("v1", "release that never listens")

	full := base
	full.Runner = runtime.HostDocker{MemoryBudgetMB: 1}
	failed(deploy(full, serves("nomem")), "not enough memory")
	serving("v1", "memory budget exhausted")

	disk := base
	disk.MinFreeDiskMB = 1 << 40
	failed(deploy(disk, serves("nodisk")), "not enough disk space")
	serving("v1", "disk guard")

	// The build client is killed at the timeout. BuildKit runs the step in
	// its own process, so check that the step died with it.
	slow := base
	slow.BuildTimeout = 20 * time.Second
	failed(deploy(slow, "FROM python:3.12-alpine\nRUN sleep 600\n"), "")
	time.Sleep(3 * time.Second)
	if out, _ := exec.Command("pgrep", "-af", "sleep 600").Output(); len(out) != 0 {
		t.Fatalf("the timed-out build step is still running: %s", out)
	}
	serving("v1", "build timeout")

	sh(t, "systemctl", "restart", "caddy")
	time.Sleep(time.Second)
	if got := body(); got == "v1" {
		t.Fatal("expected the route to be lost after a Caddy restart; the fault was not injected")
	}
	t.Log("fault confirmed: a Caddy restart drops the application route")
	if err := base.ReconcileRoutes(ctx); err != nil {
		t.Fatal(err)
	}
	serving("v1", "route reconcile")

	v2 := deploy(base, serves("v2"))
	if v2.Status != store.StatusLive {
		t.Fatalf("v2 = %s %s", v2.Status, v2.ErrorMessage)
	}
	serving("v2", "second release")
	policy, _ := exec.Command("docker", "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", v2.ContainerName).Output()
	if strings.TrimSpace(string(policy)) != "unless-stopped" {
		t.Fatalf("restart policy of the live container = %q", policy)
	}

	if _, err := host.PruneImages(ctx, func(ctx context.Context) (map[string]bool, error) { return pg.RetainedImages(ctx, 3) }); err != nil {
		t.Fatal(err)
	}
	back, err := pg.CreateRollbackDeployment(ctx, v1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := run(base, back); got.Status != store.StatusLive {
		t.Fatalf("rollback = %s %s", got.Status, got.ErrorMessage)
	}
	serving("v1", "rollback after image cleanup")

	// Image cleanup can delete an image the build cache still points to.
	// The next identical deploy must rebuild instead of failing.
	first := deploy(base, serves("cached"))
	hit := deploy(base, serves("cached"))
	if hit.Status != store.StatusLive || !strings.Contains(hit.BuildLog, "build cache hit") {
		t.Fatalf("expected a cache hit, got %s: %s", hit.Status, hit.ErrorMessage)
	}
	if got := deploy(base, serves("v1")); got.Status != store.StatusLive {
		t.Fatalf("v1 again = %s %s", got.Status, got.ErrorMessage)
	}
	for _, d := range []store.Deployment{first, hit} {
		sh(t, "docker", "rmi", "-f", "forge-app-"+strings.ReplaceAll(d.ID, "-", ""))
	}
	if got := deploy(base, serves("cached")); got.Status != store.StatusLive {
		t.Fatalf("deploy after the cached image was removed = %s %s", got.Status, got.ErrorMessage)
	}
	serving("cached", "cached image removed")
	if got := deploy(base, serves("v1")); got.Status != store.StatusLive {
		t.Fatalf("v1 again = %s %s", got.Status, got.ErrorMessage)
	}

	// A worker that dies mid-build writes nothing more. Cancelling its
	// context has the same effect on the database.
	node, err := pg.EnsureLocalNode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mine := base
	mine.NodeID = node.ID
	source = "FROM python:3.12-alpine\nRUN sleep 30\n"
	crash, err := pg.CreateDeploymentIn(ctx, app.ID, store.EnvProduction)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.ClaimQueuedJob(ctx, crash.ID, "00000000000000000000000000000001"); err != nil {
		t.Fatal(err)
	}
	dying, kill := context.WithTimeout(ctx, 6*time.Second)
	payload, _ := json.Marshal(deployPayload{DeploymentID: crash.ID})
	_ = mine.Handle(dying, queue.Job{ID: "00000000000000000000000000000001", Type: queue.TypeDeploy, Payload: payload})
	kill()
	stuck, _ := pg.GetDeployment(ctx, crash.ID)
	if stuck.Status != store.StatusBuilding {
		t.Fatalf("the crash was not injected mid-build: status %s", stuck.Status)
	}
	serving("v1", "worker crash")
	if _, err := pg.ExpireNodeLeases(ctx, node.ID); err != nil {
		t.Fatal(err)
	}
	source = serves("v3")
	var requeued *queue.Job
	sweeper := Sweeper{Store: pg, Grace: time.Millisecond, Push: func(_ context.Context, d store.Deployment, job queue.Job) error {
		if d.ID == crash.ID {
			requeued = &job
		}
		return nil
	}}
	time.Sleep(50 * time.Millisecond)
	if err := sweeper.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if requeued == nil {
		t.Fatal("the sweeper did not re-queue the abandoned deployment")
	}
	if err := mine.Handle(ctx, *requeued); err != nil {
		t.Fatal(err)
	}
	serving("v3", "crash recovery")

	redisOutage(t, ctx)
}

// redisOutage restarts Redis under a consuming worker and checks that it
// reconnects and takes the next job.
func redisOutage(t *testing.T, ctx context.Context) {
	t.Helper()
	q, err := queue.NewRedis(os.Getenv("FORGE_REDIS_URL"), "forge:e2e:"+time.Now().Format("150405"))
	if err != nil {
		t.Fatal(err)
	}
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan string, 4)
	go func() { _ = worker.Run(wctx, q, recordHandler(done), nil) }()
	send := func(id string) {
		t.Helper()
		var err error
		for i := 0; i < 50; i++ {
			if err = q.Enqueue(wctx, queue.Job{ID: id, Type: queue.TypeExample, Payload: []byte(`{}`)}); err == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		select {
		case got := <-done:
			if got != id {
				t.Fatalf("processed %s, want %s", got, id)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("job %s was not processed", id)
		}
	}
	send("00000000000000000000000000000002")
	sh(t, "systemctl", "stop", "redis-server")
	if err := q.Ping(wctx); err == nil {
		t.Fatal("expected Redis to be unreachable")
	}
	time.Sleep(3 * time.Second)
	sh(t, "systemctl", "start", "redis-server")
	send("00000000000000000000000000000003")
	t.Log("OK Redis outage: the worker reconnected and processed the next job")
}

type recordHandler chan string

func (r recordHandler) Handle(_ context.Context, job queue.Job) error {
	r <- job.ID
	return nil
}
