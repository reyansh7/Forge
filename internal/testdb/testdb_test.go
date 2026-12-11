package testdb

import (
	"strings"
	"testing"
)

// Integration tests run migrations and insert rows. This locks in that they
// can only ever do that to a database whose name marks it as disposable,
// whichever way the connection string spells the name.
func TestRequire(t *testing.T) {
	tests := []struct {
		name       string
		url        string
		pgdatabase string
		allowed    bool
	}{
		{name: "url with test database", url: "postgres://u:p@127.0.0.1:15432/forge_test?sslmode=disable", allowed: true},
		{name: "keyword form with test database", url: "host=127.0.0.1 user=u dbname=forge_test", allowed: true},
		{name: "dev database", url: "postgres://u:p@127.0.0.1:15432/forge?sslmode=disable"},
		{name: "keyword form dev database", url: "host=127.0.0.1 user=u dbname=forge"},
		{name: "query parameter overrides path", url: "postgres://u:p@127.0.0.1:15432/forge_test?dbname=forge"},
		{name: "suffix only in the middle", url: "postgres://u:p@127.0.0.1:15432/forge_test_live"},
		{name: "no database named", url: "postgres://u:p@127.0.0.1:15432/"},
		{name: "empty string with dev PGDATABASE", url: "", pgdatabase: "forge"},
		{name: "unparsable", url: "postgres://u:p@127.0.0.1:notaport/forge_test"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PGDATABASE", tc.pgdatabase)
			err := Require(tc.url)
			if tc.allowed && err != nil {
				t.Fatalf("Require() = %v, want allowed", err)
			}
			if !tc.allowed && err == nil {
				t.Fatal("Require() allowed a database that is not disposable")
			}
			// The connection string carries a password; errors must not.
			if err != nil && strings.Contains(err.Error(), "u:p@") {
				t.Fatalf("error leaks the connection string: %v", err)
			}
		})
	}
}
