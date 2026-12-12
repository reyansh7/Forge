package store

import (
	"context"
	"testing"
	"time"
)

// A node row exists before its first heartbeat. If the worker dies in that
// window, the row stays "ready" with no last_seen_at, and the scheduler would
// keep queueing deployments to a machine that is not there.
func TestNeverHeartbeatedNodeBecomesStaleAgainstPostgres(t *testing.T) {
	pg := postgresForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	node, _, err := pg.CreateNode(ctx, "ghost-"+time.Now().UTC().Format("150405000000"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.db.ExecContext(context.Background(), `DELETE FROM nodes WHERE id=$1::uuid`, node.ID) })

	ready := func() bool {
		nodes, err := pg.ListReadyNodes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.ID == node.ID {
				return true
			}
		}
		return false
	}
	if !ready() {
		t.Fatal("a node registered moments ago must be placeable")
	}
	if _, err := pg.db.ExecContext(ctx, `UPDATE nodes SET created_at = now() - interval '10 minutes' WHERE id = $1::uuid`, node.ID); err != nil {
		t.Fatal(err)
	}
	if ready() {
		t.Fatal("a node that never sent a heartbeat for 10 minutes is still offered to the scheduler")
	}
}
