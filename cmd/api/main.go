// Command api is the Forge control-plane HTTP process.
//
// A "control plane" is the software that *manages* deployments. This
// binary is that process: it loads config, checks that Postgres and Redis
// are reachable, serves HTTP, and enqueues jobs. It must never clone user
// git repos or exec user build commands on the host — that is untrusted code.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/reyansh7/Forge/internal/config"
	"github.com/reyansh7/Forge/internal/deploy"
	"github.com/reyansh7/Forge/internal/githubapi"
	"github.com/reyansh7/Forge/internal/httpapi"
	"github.com/reyansh7/Forge/internal/proxy"
	"github.com/reyansh7/Forge/internal/queue"
	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/schedule"
	"github.com/reyansh7/Forge/internal/secrets"
	"github.com/reyansh7/Forge/internal/store"
)

func main() {
	// slog is Go's structured logger. JSON on stdout is easy to grep and
	// later ship to a log aggregator. We do not log connection URLs or
	// passwords — those live only in env / .env.
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("api exited", "err", err)
		// Non-zero exit tells Compose/systemd/the shell that the process
		// failed. Returning from main with no os.Exit would look like success.
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	// Load() reads FORGE_* from the environment (and a local .env if present).
	// Fail here, before opening sockets, if required store URLs are missing.
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// NotifyContext cancels ctx when the OS sends Ctrl+C (SIGINT) or SIGTERM
	// (what Docker/Kubernetes send on stop). That is how we shut down cleanly
	// instead of dying mid-request.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop() // stop() undoes the signal registration; always pair with NotifyContext.

	// Open the control-plane database first. If it is down, there is no
	// point listening: /health would only report failure, and /projects
	// cannot persist. NewPostgres pings so a bad URL fails here.
	pg, err := store.NewPostgres(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pg.Close() // Close the pool when run() returns (shutdown or startup failure after open).

	// Apply embedded SQL before serving HTTP so /projects cannot race an
	// empty database. Migrate is idempotent (schema_migrations): restart
	// does not recreate tables or fail on "already exists".
	if err := pg.Migrate(ctx); err != nil {
		return err
	}

	// AES-GCM box for application_env_vars. The worker must load the
	// same key or docker -e would receive ciphertext. Never log the key.
	box, err := secrets.LoadOrCreate(cfg.DataKeyFile, cfg.DataKey)
	if err != nil {
		return err
	}
	pg.SetCrypter(box)

	// The reserved "local" node lets the first laptop worker join
	// without POST /nodes. Jobs wait on forge:jobs:{local-id} until
	// that process claims and BLPOP's.
	if _, err := pg.EnsureLocalNode(ctx); err != nil {
		return err
	}

	if n, err := pg.PruneOldBuildLogs(ctx, time.Duration(cfg.LogRetentionDays)*24*time.Hour); err != nil {
		log.Error("prune build logs failed", "err", err)
	} else if n > 0 {
		log.Info("pruned old build logs", "rows", n, "retention_days", cfg.LogRetentionDays)
	}

	rdb, err := store.NewRedisPinger(cfg.RedisURL)
	if err != nil {
		return err
	}

	// Redis client used as JobQueue (legacy Enqueue) and JobSink
	// (EnqueueOn). Production deploys always Place then RPUSH
	// forge:jobs:{node_id}. HTTP tests leave Placer/Sink nil.
	jobs, err := queue.NewRedis(cfg.RedisURL, queue.DefaultKey)
	if err != nil {
		return err
	}

	api := &httpapi.Server{
		Log:                  log,
		Postgres:             pg,
		Redis:                rdb,
		Projects:             pg,
		Apps:                 pg,
		Usage:                pg,
		Sizing:               pg,
		Deployments:          pg,
		Jobs:                 jobs,
		Nodes:                pg,
		Placer:               &schedule.Scheduler{Nodes: pg, MaxInflight: cfg.MaxInflightPerNode},
		Sink:                 jobs,
		Links:                pg,
		ProjectDeploys:       pg,
		Volumes:              pg,
		Domains:              pg,
		GitHubAccounts:       pg,
		GitHub:               &githubapi.Client{ClientID: cfg.GitHubClientID, ClientSecret: cfg.GitHubClientSecret},
		GitHubClientID:       cfg.GitHubClientID,
		GitHubClientSecret:   cfg.GitHubClientSecret,
		GitHubAllowedUserIDs: cfg.GitHubAllowedUserIDs,
		PublicBase:           cfg.PublicBase,
		WebhookBase:          cfg.WebhookBase,
		AppsDomain:           cfg.AppsDomain,
		ControlHost:          cfg.ControlHost,
		ProxyPublicBase:      cfg.ProxyPublicBase,
		Runtime:              runtime.HostDocker{},
		Router: proxy.Caddy{
			AdminURL:        cfg.CaddyAdminURL,
			AdminBind:       cfg.CaddyAdminBind,
			UpstreamHost:    cfg.CaddyUpstreamHost,
			Domains:         pg,
			AppsDomain:      cfg.AppsDomain,
			ControlHost:     cfg.ControlHost,
			ControlUpstream: cfg.DashboardUpstream,
		},
		Auth:          pg,
		Schemas:       pg,
		SecureCookies: cfg.TLSEnabled(),
		AllowSignup:   cfg.AllowSignup,
		SetupToken:    cfg.SetupToken,
		PublicBind:    cfg.AllowPublicBind,
		Limits: httpapi.Limits{
			MaxProjectsPerOwner: cfg.MaxProjectsPerOwner,
			MaxInflightDeploys:  cfg.MaxInflightDeploys,
			MaxInflightPerNode:  cfg.MaxInflightPerNode,
		},
	}

	// Initialize shared HTTP metrics before background publication can use them.
	handler := api.Handler()
	sched := &schedule.Scheduler{Nodes: pg, MaxInflight: cfg.MaxInflightPerNode}
	go deploy.RunSweep(ctx, deploy.Sweeper{
		Log:            log,
		Store:          pg,
		PublishProject: api.PublishProjectJob,
		Stop: func(ctx context.Context, name string) error {
			return runtime.HostDocker{}.Stop(ctx, name)
		},
		// PlacePrefer keeps a volume on its node when that node is
		// ready. A dead node falls through to another ready worker.
		Push: func(ctx context.Context, d store.Deployment, job queue.Job) error {
			node, err := sched.PlacePrefer(ctx, d.NodeID)
			if err != nil {
				return err
			}
			if err := pg.SetDeploymentNode(ctx, d.ID, node.ID); err != nil {
				return err
			}
			return jobs.EnqueueOn(ctx, node.ID, job)
		},
	}, 20*time.Second)

	srv := &http.Server{
		Addr:    cfg.Addr,
		Handler: handler,
		// ReadHeaderTimeout is Slowloris protection: a client that dribbles
		// headers forever cannot hold a goroutine open indefinitely.
		ReadHeaderTimeout: 5 * time.Second,
	}

	// ListenAndServe blocks until the server stops. We run it in a goroutine
	// so this function can also wait on the shutdown signal. The buffer of 1
	// means a send to errCh never blocks if we already left the select.
	errCh := make(chan error, 1)
	go func() {
		// ListenAndServeTLS is opt-in (FORGE_TLS_* files). Default stays
		// HTTP on loopback: a local dashboard rewrite does not need a
		// cert. Binding 0.0.0.0 still requires FORGE_ALLOW_PUBLIC_BIND=1.
		if cfg.TLSEnabled() {
			log.Info("api listening", "addr", cfg.Addr, "tls", true)
			errCh <- srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
			return
		}
		log.Info("api listening", "addr", cfg.Addr, "tls", false)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		// Signal received. Shutdown stops accepting new connections and waits
		// for in-flight handlers, bounded by this 5s timeout so we cannot hang
		// forever on a stuck client.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		// ListenAndServe returns ErrServerClosed after a successful Shutdown.
		// Treat that as a clean exit, not a crash.
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
