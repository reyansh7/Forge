package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reyansh7/Forge/internal/secrets"
)

// With encryption on, the column holds ciphertext, which is longer than the
// value. A value that cannot fit must be refused with a sentence an operator
// can act on, on every write path, and must leave the stored set alone. It
// must not surface as a database constraint violation.
func TestEnvValueTooLongOnceSealedAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	pg.SetCrypter(box)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	owner := operatorForTest(t, pg)
	project, err := pg.CreateProject(ctx, owner.ID, ProjectInput{
		Name:          "envlimit-" + time.Now().UTC().Format("20060102T150405.000000000"),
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
	app := apps[0].ID

	// 3038 bytes is the longest that seals into 4096 characters.
	fits := strings.Repeat("a", 3038)
	if err := pg.PutEnvVar(ctx, app, "BIG", fits); err != nil {
		t.Fatalf("longest value that fits was refused: %v", err)
	}

	tooLong := []EnvVar{{Key: "BIG", Value: fits + "a"}}
	// Fewer characters, but three bytes each, so it seals just as long.
	multibyte := []EnvVar{{Key: "BIG", Value: strings.Repeat("€", 1100)}}
	for name, write := range map[string]func([]EnvVar) error{
		"put":     func(v []EnvVar) error { return pg.PutEnvVar(ctx, app, v[0].Key, v[0].Value) },
		"replace": func(v []EnvVar) error { return pg.ReplaceEnvVars(ctx, app, v) },
		"merge":   func(v []EnvVar) error { return pg.MergeEnvVars(ctx, app, v) },
	} {
		for _, vars := range [][]EnvVar{tooLong, multibyte} {
			err := write(vars)
			if err == nil || !strings.Contains(err.Error(), "env value is too long") {
				t.Errorf("%s: err = %v, want a too-long validation error", name, err)
			}
		}
	}
	got, err := pg.ListEnvVars(ctx, app)
	if err != nil || len(got) != 1 || got[0].Value != fits {
		t.Fatalf("stored set changed: %d rows, err = %v", len(got), err)
	}
}
