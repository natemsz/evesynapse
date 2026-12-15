package store

import (
	"context"
	"testing"
	"time"

	"evesynapse/internal/pgtest"
)

// TestLastSeenDefault: a newly created user defaults last_seen_at to now.
func TestLastSeenDefault(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close(); conn.Close() })
	var at time.Time
	if err := conn.QueryRowContext(ctx, `INSERT INTO users DEFAULT VALUES RETURNING last_seen_at`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	age := time.Since(at)
	if age > time.Minute || age < -time.Minute {
		t.Errorf("a new account was last seen %v ago, want now", age)
	}
}
