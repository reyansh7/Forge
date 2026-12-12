// Package testdb decides which database integration tests may touch.
//
// What: a single check used by every test that opens PostgreSQL. Why: the
// store tests fall back to the repository's .env, which names the
// developer's real database, and then run migrations and insert rows there.
// How it fails closed: anything that is not provably a "*_test" database is
// refused, including a connection string that cannot be parsed.
package testdb

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// suffix marks a database as disposable. The name is the only thing the
// server and the developer both see, so it is what the guard trusts.
const suffix = "_test"

// Require returns an error unless databaseURL selects a database whose name
// ends in "_test".
//
// The string is parsed with the driver's own parser rather than inspected as
// text, because the driver also honours "dbname=" keywords, a ?dbname= query
// parameter and the PGDATABASE environment variable. The error never quotes
// the connection string: it contains a password.
func Require(databaseURL string) error {
	cfg, err := pgconn.ParseConfig(databaseURL)
	if err != nil {
		return errors.New("test database: connection string cannot be parsed")
	}
	if !strings.HasSuffix(cfg.Database, suffix) {
		return fmt.Errorf("test database: %q does not end in %q; set FORGE_DATABASE_URL to a disposable database", cfg.Database, suffix)
	}
	return nil
}
