package store

// Tests that the core lookup indexes and pg_trgm extension exist on a
// migrated database and that the entity_names trigram index is usable by
// the planner for substring ILIKE lookups.

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"evesynapse/internal/pgtest"
)

var auditIndexNames = []string{
	"market_stats_fallback_type_idx",
	"pub_contracts_issued_idx",
	"pub_contracts_issuer_corp_idx",
	"pub_contracts_start_location_idx",
	"killmail_details_character_idx",
	"contract_details_character_idx",
	"pilot_records_drain_idx",
	"corporation_records_drain_idx",
	"alliance_records_drain_idx",
	"entity_names_name_trgm_idx",
}

func publicIndexCount(t *testing.T, conn *sql.DB, index string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(
		`SELECT COUNT(*) FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1`, index,
	).Scan(&n); err != nil {
		t.Fatalf("look up index %s: %v", index, err)
	}
	return n
}

func TestAuditIndexesPresent(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	for _, index := range auditIndexNames {
		if n := publicIndexCount(t, conn, index); n != 1 {
			t.Fatalf("index %s: %d copies, want 1", index, n)
		}
	}
	var ext int
	if err := conn.QueryRow(
		`SELECT COUNT(*) FROM pg_extension WHERE extname = 'pg_trgm'`).Scan(&ext); err != nil {
		t.Fatalf("look up pg_trgm: %v", err)
	}
	if ext != 1 {
		t.Fatalf("pg_trgm missing")
	}

	// The trigram index serves the substring half of contract search's
	// issuer-name lookup. With sequential scans disabled on a dedicated
	// connection, a substring ILIKE must use the index.
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO entity_names (kind, id, name) VALUES
		 ('character', 1, 'Synapse Tester'),
		 ('character', 2, 'Unrelated Pilot'),
		 ('corporation', 3, 'Synapse Holdings')`); err != nil {
		t.Fatalf("seed entity_names: %v", err)
	}
	sc, err := conn.Conn(ctx)
	if err != nil {
		t.Fatalf("dedicated conn: %v", err)
	}
	defer sc.Close()
	if _, err := sc.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatalf("set enable_seqscan: %v", err)
	}
	rows, err := sc.QueryContext(ctx,
		`EXPLAIN (COSTS OFF) SELECT id FROM entity_names WHERE name ILIKE '%synapse%'`)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "entity_names_name_trgm_idx") {
		t.Fatalf("ILIKE plan did not use entity_names_name_trgm_idx:\n%s", plan.String())
	}
}
