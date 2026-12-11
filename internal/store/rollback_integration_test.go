package store

import (
	"context"
	"testing"
	"time"
)

// The rollback skips detection, so everything detection learned about the
// image has to come from the source row.
func TestRollbackCopiesListenPortAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	owner := operatorForTest(t, pg)
	project, err := pg.CreateProject(ctx, owner.ID, ProjectInput{
		Name:          "rollback-" + time.Now().UTC().Format("20060102T150405.000000000"),
		RepositoryURL: SampleHelloURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pg.db.ExecContext(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project.ID)
	})
	apps, err := pg.ListApplicationsByProject(ctx, project.ID)
	if err != nil || len(apps) == 0 {
		t.Fatalf("applications = %d, err = %v", len(apps), err)
	}
	source, err := pg.CreateDeploymentIn(ctx, apps[0].ID, EnvProduction)
	if err != nil {
		t.Fatal(err)
	}
	source.Status = StatusFailed
	source.ImageName = "forge-app-test"
	source.ListenPort = 3000
	source.PortSource = "dockerfile_expose"
	source.RuntimeType = "static"
	if err := pg.UpdateDeployment(ctx, source); err != nil {
		t.Fatal(err)
	}

	got, err := pg.CreateRollbackDeployment(ctx, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ListenPort != 3000 || got.PortSource != "dockerfile_expose" || got.RuntimeType != "static" {
		t.Fatalf("listen_port = %d, port_source = %q, runtime_type = %q", got.ListenPort, got.PortSource, got.RuntimeType)
	}
}
