// Command worker is the Forge asynchronous job consumer.
//
// It is a separate process from cmd/api so HTTP handlers stay fast and
// so build/deploy never runs inside an API request.
//
// Phase 1 jobs: "example" (log and return) and "deploy" (fetch an
// application's repo → detect → docker build → docker run with env →
// health → Caddy). User application code is not executed on this host.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/reyansh7/Forge/internal/config"
	"github.com/reyansh7/Forge/internal/deploy"
	"github.com/reyansh7/Forge/internal/proxy"
	"github.com/reyansh7/Forge/internal/queue"
	"github.com/reyansh7/Forge/internal/runtime"
	"github.com/reyansh7/Forge/internal/schedule"
	"github.com/reyansh7/Forge/internal/secrets"
	"github.com/reyansh7/Forge/internal/store"
	"github.com/reyansh7/Forge/internal/usage"
	"github.com/reyansh7/Forge/internal/worker"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("worker exited", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.LoadWorker()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pg, err := store.NewPostgres(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pg.Close()
	if err := pg.Migrate(ctx); err != nil {
		return err
	}

	// Same data key as cmd/api. Start both from the repo root so the
	// default .forge/data.key file is shared. A mismatch injects
	// ciphertext into the container environment.
	box, err := secrets.LoadOrCreate(cfg.DataKeyFile, cfg.DataKey)
	if err != nil {
		return err
	}
	pg.SetCrypter(box)

	nodeName := cfg.NodeName
	if nodeName == "" {
		nodeName = store.DefaultNodeName
	}
	// local is created here too so a worker started before the API
	// can still claim. Named nodes must already exist (POST /nodes).
	if nodeName == store.DefaultNodeName {
		if _, err := pg.EnsureLocalNode(ctx); err != nil {
			return err
		}
	}
	node, err := pg.ClaimNode(ctx, nodeName, cfg.NodeToken, cfg.NodeAdvertiseHost)
	if err != nil {
		// Name the node: a leftover FORGE_NODE_NAME in the shell is a
		// common "I ran go run ./cmd/worker" failure. Do not log the token.
		return fmt.Errorf("claim node %q: %w", nodeName, err)
	}
	key, err := queue.NodeKey(node.ID)
	if err != nil {
		return err
	}
	q, err := queue.NewRedis(cfg.RedisURL, key)
	if err != nil {
		return err
	}
	if err := q.Ping(ctx); err != nil {
		return err
	}

	go heartbeatNode(ctx, log, pg, node.ID, cfg.NodeAdvertiseHost)

	// Increment 7.17: measure the containers this node started. It only
	// reads Docker and writes samples; a failed tick is logged and skipped,
	// so it cannot affect a deploy. FORGE_USAGE_SAMPLE_EVERY=off disables it.
	usageSampler := usage.Sampler{
		Log:       log,
		Docker:    runtime.HostDocker{},
		Store:     pg,
		NodeID:    node.ID,
		Retention: cfg.UsageRetention,
		Now:       time.Now,
	}
	if cfg.UsageSampleEvery > 0 {
		go usage.Run(ctx, usageSampler, cfg.UsageSampleEvery)
	}
	// Pruning runs whether or not sampling does: turning sampling off must
	// not leave old rows behind past the retention window.
	go usage.RunPrune(ctx, usageSampler, usage.PruneEvery)

	host := runtime.HostDocker{
		BuildCgroupParent: cfg.BuildCgroupParent,
		MemoryBudgetMB:    cfg.WorkloadMemoryMB,
	}
	deployHandler := deploy.Handler{
		Log:     log,
		Store:   pg,
		Fetcher: runtime.HostFetcher{},
		Builder: host,
		Runner:  host,
		Router: proxy.Caddy{
			AdminURL:        cfg.CaddyAdminURL,
			AdminBind:       cfg.CaddyAdminBind,
			UpstreamHost:    cfg.CaddyUpstreamHost,
			Domains:         pg,
			AppsDomain:      cfg.AppsDomain,
			ControlHost:     cfg.ControlHost,
			ControlUpstream: cfg.DashboardUpstream,
		},
		WorkspaceDir:      cfg.WorkspaceDir,
		WorkspaceMaxBytes: cfg.WorkspaceMaxBytes,
		ProxyBase:         cfg.ProxyPublicBase,
		NodeID:            node.ID,
		AppsDomain:        cfg.AppsDomain,
		ControlHost:       cfg.ControlHost,
		BuildCache:        buildCache(cfg.BuildCache, pg),
		BuildTimeout:      cfg.BuildTimeout,
		MinFreeDiskMB:     cfg.MinFreeDiskMB,
		RouteMu:           &sync.Mutex{},
	}

	// The previous process is dead. Expire its leases so the sweeper can
	// re-queue early stages or fail later ones. Do not mark them failed
	// here: a blind fail skips the bounded re-queue and can race a live
	// cutover. LIVE rows are not expired.
	if n, err := pg.ExpireNodeLeases(ctx, node.ID); err != nil {
		log.Error("expire node leases failed", "err", err)
	} else if n > 0 {
		log.Info("expired leases from previous worker process", "rows", n, "node_id", node.ID)
	}
	go deploy.RunSweep(ctx, deploy.Sweeper{
		Log:   log,
		Store: pg,
		// Initial intent survives an API crash. Placement still goes through
		// the scheduler; restarting a worker must not bypass node capacity.
		PublishProject: func(ctx context.Context, d store.Deployment) error {
			if d.NodeID == "" {
				previous, err := pg.ListDeploymentsByApplication(ctx, d.ApplicationID)
				if err != nil {
					return err
				}
				prefer := ""
				for _, old := range previous {
					if old.NodeID != "" && store.SameEnvironment(old.Environment, d.Environment) {
						prefer = old.NodeID
						break
					}
				}
				sched := schedule.Scheduler{Nodes: pg, MaxInflight: cfg.MaxInflightPerNode}
				target, err := sched.PlacePrefer(ctx, prefer)
				if err != nil {
					return err
				}
				if err := pg.SetDeploymentNode(ctx, d.ID, target.ID); err != nil {
					return err
				}
				d.NodeID = target.ID
			}
			payload, err := json.Marshal(struct {
				DeploymentID string `json:"deployment_id"`
			}{d.ID})
			if err != nil {
				return err
			}
			return q.EnqueueOn(ctx, d.NodeID, queue.Job{ID: d.ActiveJobID, Type: queue.TypeDeploy, Payload: payload})
		},
		Stop: func(ctx context.Context, name string) error {
			return runtime.HostDocker{}.Stop(ctx, name)
		},
		Push: func(ctx context.Context, d store.Deployment, job queue.Job) error {
			target := d.NodeID
			if target == "" {
				target = node.ID
			}
			return q.EnqueueOn(ctx, target, job)
		},
	}, 20*time.Second)

	// Caddy's in-memory config dies on container restart. Re-apply LIVE
	// routes so a worker start restores the proxy without a new deploy.
	// Repeated, because Caddy can restart while the worker keeps running.
	if err := deployHandler.PersistLive(ctx); err != nil {
		log.Error("persist live containers failed", "err", err)
	}
	go deploy.RunEvery(ctx, 30*time.Second, func(ctx context.Context) {
		if err := deployHandler.ReconcileRoutes(ctx); err != nil {
			log.Error("caddy reconcile failed", "err", err)
		}
	})
	go deploy.RunEvery(ctx, 6*time.Hour, func(ctx context.Context) {
		removed, err := host.PruneImages(ctx, func(ctx context.Context) (map[string]bool, error) {
			return pg.RetainedImages(ctx, cfg.RollbackImages)
		})
		if err != nil {
			log.Error("image cleanup failed", "err", err)
		}
		if removed > 0 {
			log.Info("image cleanup", "removed", removed)
		}
	})

	log.Info("worker consuming", "node", node.Name, "node_id", node.ID, "queue_key", key, "concurrency", cfg.MaxInflightPerNode)
	return worker.RunConcurrent(ctx, q, worker.Dispatcher{
		Example: worker.ExampleHandler{Log: log},
		Deploy:  deployHandler,
	}, cfg.MaxInflightPerNode, log)
}

// heartbeatNode keeps last_seen_at fresh so the scheduler does not
// mark this process dead. Interval is one-third of NodeStaleAfter so
// a single missed tick is not fatal. Never logs the join token.
// buildCache is the image index when the operator left caching on.
// Off returns nil so the worker always calls docker build. The index
// never deletes images.
func buildCache(enabled bool, pg *store.Postgres) deploy.BuildCacheIndex {
	if !enabled || pg == nil {
		return nil
	}
	return pg
}

func heartbeatNode(ctx context.Context, log *slog.Logger, pg *store.Postgres, id, advertiseHost string) {
	t := time.NewTicker(store.NodeHeartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			hbCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, err := pg.HeartbeatNode(hbCtx, id, advertiseHost)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Error("node heartbeat failed", "err", err, "node_id", id)
			}
		}
	}
}
