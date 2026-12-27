// Package testdb decides which PostgreSQL the tests may use.
//
// Tests insert, truncate and drop. Their old default was localhost:5432 with
// the stock credentials, which on a self-hosted machine is the production
// server; and when that login failed the suite printed "Skipping" and exited 0,
// which reads as a pass.
package testdb

import (
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// DefaultURL is the development server started by scripts/dev-db.sh.
const DefaultURL = "postgres://multica:multica@localhost:15432/multica?sslmode=disable"

const productionPort = 5432

// URL returns DATABASE_URL, or DefaultURL when it is unset. It panics if the
// result is the production server, so that no caller can connect to it by
// ignoring an error.
func URL() string {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		url = DefaultURL
	}
	if err := check(url, os.Getenv("CI") != ""); err != nil {
		panic(err)
	}
	return url
}

// FromEnv is URL for tests that only run when a database is configured. It
// returns "" when DATABASE_URL is unset.
func FromEnv() string {
	if os.Getenv("DATABASE_URL") == "" {
		return ""
	}
	return URL()
}

// Unavailable reports a database that could not be reached. A configured
// database is a promise, so failing to reach it fails the test; without
// DATABASE_URL the test is skipped, and `go test ./...` still works on a
// machine that has no PostgreSQL.
func Unavailable(t testing.TB, err error) {
	t.Helper()
	if os.Getenv("DATABASE_URL") != "" {
		t.Fatalf("DATABASE_URL is set but the database is unavailable: %v", err)
	}
	t.Skipf("no DATABASE_URL and no development database: %v", err)
}

// check rejects a PostgreSQL on this machine's production port. A CI job owns
// its whole machine, and its service container uses 5432.
func check(url string, ci bool) error {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return fmt.Errorf("DATABASE_URL is not a valid PostgreSQL URL")
	}
	if ci || cfg.Port != productionPort || !isLocal(cfg.Host) {
		return nil
	}
	return fmt.Errorf("refusing to run tests against %s:%d, the production PostgreSQL port on this machine; use the development server (make db-up, port 15432)", cfg.Host, cfg.Port)
}

func isLocal(host string) bool {
	if host == "localhost" || strings.HasPrefix(host, "/") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
