package app

import (
	"context"
	"database/sql"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

func TestAbyssalAntiEchoSnapshotSurvivesRescore(t *testing.T) {
	ctx := context.Background()
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := app.db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Hour)
	t2 := t0.Add(24 * time.Hour)

	// Seed two items:
	// 3001: scored BEFORE the sighting (est_value = 5e9 at t0) -> should snapshot 5e9.
	// 3002: scored AFTER the sighting (est_value = 5e9 at t2) -> should NOT snapshot.
	exec(`INSERT INTO abyssal_items (item_id, type_id, source_type_id, mutator_type_id, family, attributes, est_value, fetched_at, first_seen_at, last_seen_at, scored_at) VALUES
		(3001, 47740, 30001, 47735, 'dda', '[]'::jsonb, 5000000000, $1, $1, $1, $1),
		(3002, 47740, 30001, 47735, 'dda', '[]'::jsonb, 5000000000, $1, $1, $1, $2)`,
		t0, t2)

	for _, itemID := range []int64{3001, 3002} {
		if err := q.UpsertAbyssalSighting(ctx, db.UpsertAbyssalSightingParams{
			ItemID:       itemID,
			ContractID:   7000 + itemID,
			ContractType: "item_exchange",
			Price:        5000000000,
			RegionID:     10000002,
			LocationID:   60003760,
			FirstSeenAt:  t1,
			LastSeenAt:   t1,
		}); err != nil {
			t.Fatalf("UpsertAbyssalSighting(%d): %v", itemID, err)
		}
	}

	// Simulate rescoring 3001 later at t2 with a new est_value (8e9) and re-upserting the sighting.
	exec(`UPDATE abyssal_items SET est_value = 8000000000, scored_at = $1 WHERE item_id = 3001`, t2)
	if err := q.UpsertAbyssalSighting(ctx, db.UpsertAbyssalSightingParams{
		ItemID:       3001,
		ContractID:   10001,
		ContractType: "item_exchange",
		Price:        5000000000,
		RegionID:     10000002,
		LocationID:   60003760,
		FirstSeenAt:  t1,
		LastSeenAt:   t2,
	}); err != nil {
		t.Fatalf("UpsertAbyssalSighting refresh(3001): %v", err)
	}

	var snap3001, snap3002 sql.NullFloat64
	if err := app.db.QueryRowContext(ctx, `SELECT est_value_at_seen FROM abyssal_sightings WHERE item_id = 3001 AND contract_id = 10001`).Scan(&snap3001); err != nil {
		t.Fatalf("query 3001 snapshot: %v", err)
	}
	if !snap3001.Valid || snap3001.Float64 != 5000000000 {
		t.Fatalf("3001 est_value_at_seen = %+v, want 5000000000", snap3001)
	}

	if err := app.db.QueryRowContext(ctx, `SELECT est_value_at_seen FROM abyssal_sightings WHERE item_id = 3002 AND contract_id = 10002`).Scan(&snap3002); err != nil {
		t.Fatalf("query 3002 snapshot: %v", err)
	}
	if snap3002.Valid {
		t.Fatalf("3002 est_value_at_seen = %+v, want NULL", snap3002)
	}
}
