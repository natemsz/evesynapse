package store

// Tests that timestamp columns use timestamptz with the expected
// nullability and read back in UTC regardless of the session time zone.

import (
	"context"
	"database/sql"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pgtest"
)

// timeColumn is one timestamp column and whether it may be NULL.
type timeColumn struct {
	table, column string
	nullable      bool
}

var accountTimeColumns = []timeColumn{
	{"users", "created_at", false},
	{"users", "last_briefing_at", true},
	{"characters", "token_expiry", true},
	{"characters", "cached_until", true},
	{"characters", "created_at", false},
	{"characters", "updated_at", false},
	{"characters", "link_state_at", true},
	{"character_snapshots", "fetched_at", false},
	{"character_snapshots", "cached_until", true},
	{"global_snapshots", "fetched_at", false},
	{"global_snapshots", "cached_until", false},
	{"killmail_details", "fetched_at", false},
	{"contract_details", "fetched_at", false},
	{"war_details", "fetched_at", false},
	{"snapshot_fetch_state", "attempted_at", false},
	{"character_corporations", "updated_at", false},
	{"skill_plans", "created_at", false},
	{"widget_configs", "updated_at", false},
	{"wallet_history", "sampled_at", false},
	{"local_fittings", "created_at", false},
	{"local_fittings", "updated_at", false},
}

var marketTimeColumns = []timeColumn{
	{"guide_prices_meta", "fetched_at", false},
	{"guide_prices_meta", "cached_until", false},
	{"guide_price_wants", "wanted_at", false},
	{"market_history_wants", "last_requested_at", false},
	{"market_fetch_state", "attempted_at", false},
	{"market_watchlist", "created_at", false},
	{"order_health", "computed_at", false},
	{"order_lifecycle", "first_seen_at", false},
	{"order_lifecycle", "last_seen_at", false},
	{"order_lifecycle", "closed_at", true},
	{"market_region_stats", "updated_at", false},
	{"market_station_stats", "updated_at", false},
	{"market_sweep_state", "started_at", false},
	{"market_sweep_state", "updated_at", false},
	{"market_station_leaderboard", "updated_at", false},
}

var recordTimeColumns = []timeColumn{
	{"structure_names", "resolved_at", true},
	{"structure_context", "updated_at", false},
	{"planet_names", "resolved_at", true},
	{"pilot_records", "fetched_at", true},
	{"corporation_records", "fetched_at", true},
	{"alliance_records", "fetched_at", true},
	{"pilot_name_wants", "requested_at", false},
	{"pilot_name_wants", "resolved_at", true},
	{"pilot_name_wants", "next_try_at", true},
	{"type_details", "fetched_at", true},
}

func checkTimeColumns(t *testing.T, conn *sql.DB, columns []timeColumn) {
	t.Helper()
	for _, col := range columns {
		var dataType, isNullable string
		err := conn.QueryRow(
			`SELECT data_type, is_nullable FROM information_schema.columns
			 WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`,
			col.table, col.column,
		).Scan(&dataType, &isNullable)
		if err != nil {
			t.Errorf("%s.%s: %v", col.table, col.column, err)
			continue
		}
		if dataType != "timestamp with time zone" {
			t.Errorf("%s.%s is %s, want timestamp with time zone", col.table, col.column, dataType)
		}
		if got := isNullable == "YES"; got != col.nullable {
			t.Errorf("%s.%s nullable = %v, want %v", col.table, col.column, got, col.nullable)
		}
	}
}

// TestSchemaTimeColumnTypes: on a fresh database every time column is
// a timestamptz, nullable exactly where "never" is a possible answer.
func TestSchemaTimeColumnTypes(t *testing.T) {
	conn, pool, err := Open(context.Background(), pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	checkTimeColumns(t, conn, accountTimeColumns)
	checkTimeColumns(t, conn, marketTimeColumns)
	checkTimeColumns(t, conn, recordTimeColumns)

	// And none was missed: nothing named like a time is still text.
	// (The calendar days the market history and wallet history are
	// keyed by are dates, not times, and are named accordingly.)
	rows, err := conn.Query(
		`SELECT table_name, column_name FROM information_schema.columns
		 WHERE table_schema = 'public' AND data_type = 'text'
		   AND (column_name LIKE '%\_at' OR column_name LIKE '%\_until' OR column_name LIKE '%\_expiry')
		 ORDER BY table_name, column_name`)
	if err != nil {
		t.Fatalf("list text columns: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatalf("scan: %v", err)
		}
		t.Errorf("%s.%s is named like a time but is still text", table, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list text columns: %v", err)
	}
}

// TestStoredTimesReadBackInUTC: whatever zone the machine or the
// database session is in, a time read from the database is in UTC,
// so every page prints EVE time without having to ask for it.
func TestStoredTimesReadBackInUTC(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	q := db.New(pool)

	// One connection, so the session zone set here is the one the
	// read below runs in.
	conn.SetMaxOpenConns(1)
	if _, err := conn.ExecContext(ctx, `SET TIME ZONE 'Asia/Tokyo'`); err != nil {
		t.Fatalf("set the session zone: %v", err)
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	east := time.FixedZone("east", 9*60*60)
	written := time.Date(2026, 10, 6, 21, 0, 0, 0, east)
	if err := q.SetUserBriefingAnchor(ctx, db.SetUserBriefingAnchorParams{
		LastBriefingAt: timeSet(written), ID: user.ID,
	}); err != nil {
		t.Fatalf("write anchor: %v", err)
	}
	got, err := q.GetUserBriefingAnchor(ctx, user.ID)
	if err != nil {
		t.Fatalf("read anchor: %v", err)
	}
	if !got.Valid || !got.Time.Equal(written) {
		t.Fatalf("read back %v, want the instant %v", got.Time, written)
	}
	if got.Time.Location() != time.UTC {
		t.Errorf("read back in zone %q, want UTC", got.Time.Location())
	}
	if text := got.Time.Format(time.RFC3339); text != "2026-10-06T12:00:00Z" {
		t.Errorf("printed as %q, want 2026-10-06T12:00:00Z", text)
	}
}
