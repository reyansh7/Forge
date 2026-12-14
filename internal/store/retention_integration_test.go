package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRetainedImagesAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	owner := operatorForTest(t, pg)
	project, err := pg.CreateProject(ctx, owner.ID, ProjectInput{
		Name:          "retain-" + time.Now().UTC().Format("20060102T150405.000000000"),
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
	add := func(status Status, image string) Deployment {
		d, err := pg.CreateDeploymentIn(ctx, apps[0].ID, EnvProduction)
		if err != nil {
			t.Fatal(err)
		}
		d.Status, d.ImageName = status, image
		if err := pg.UpdateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	add(StatusStopped, "forge-app-oldest")
	add(StatusStopped, "forge-app-middle")
	add(StatusStopped, "forge-app-newest")
	add(StatusFailed, "forge-app-broken")
	building := add(StatusBuilding, "")

	got, err := pg.RetainedImages(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	inProgress := "forge-app-" + strings.ReplaceAll(building.ID, "-", "")
	for _, want := range []string{"forge-app-newest", "forge-app-middle", inProgress} {
		if !got[want] {
			t.Errorf("%s was not retained", want)
		}
	}
	for _, gone := range []string{"forge-app-oldest", "forge-app-broken"} {
		if got[gone] {
			t.Errorf("%s must be prunable", gone)
		}
	}
}
