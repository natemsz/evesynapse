package store

// Tests that the kills ingest-time index and history-want request-time
// index exist on a migrated database.

import (
	"context"
	"testing"

	"evesynapse/internal/pgtest"
)

func TestKillAndWantIndexesPresent(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	for _, index := range []string{"kills_ingested_idx", "market_history_wants_requested_idx"} {
		if n := publicIndexCount(t, conn, index); n != 1 {
			t.Fatalf("index %s: %d copies, want 1", index, n)
		}
	}
}
