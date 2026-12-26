package store

// Tests for the schema bootstrap (schema.go): a new database starts from
// the baseline, one at the baseline or past it applies only newer steps,
// an older one is refused untouched, a second start changes nothing, and
// a failing step rolls back whole.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pgtest"
)

func recordedSchemaSteps(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	return n
}

func recordedVersions(t *testing.T, conn *sql.DB) []int {
	t.Helper()
	rows, err := conn.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("list schema_migrations: %v", err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

// TestEverySchemaFileIsAStep: every file in schema_pg is registered in
// schemaSteps, and the baseline is the first step.
func TestEverySchemaFileIsAStep(t *testing.T) {
	steps := schemaSteps()
	if len(steps) == 0 {
		t.Fatal("schemaSteps is empty")
	}
	if steps[0].version != schemaBaselineVersion || steps[0].name != "baseline" {
		t.Fatalf("first step = %03d_%s, want %03d_baseline", steps[0].version, steps[0].name, schemaBaselineVersion)
	}
	byVersion := map[int]bool{}
	for _, s := range steps {
		byVersion[s.version] = true
	}
	files, err := os.ReadDir("schema_pg")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		var v int
		if _, err := fmt.Sscanf(f.Name(), "%03d_", &v); err != nil || !byVersion[v] {
			t.Errorf("schema_pg/%s is not a step in schemaSteps", f.Name())
		}
	}
}

func publicTableCount(t *testing.T, conn *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(
		`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1`, table,
	).Scan(&n); err != nil {
		t.Fatalf("look up table %s: %v", table, err)
	}
	return n
}

// TestSchemaFreshInstallAndIdempotentRerun: a new database applies every
// step and fills its seed tables, and opening it again changes nothing.
func TestSchemaFreshInstallAndIdempotentRerun(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	steps := schemaSteps()

	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	gotVersions := recordedVersions(t, conn)
	if len(gotVersions) != len(steps) {
		conn.Close()
		pool.Close()
		t.Fatalf("first open recorded %d steps, want %d", len(gotVersions), len(steps))
	}
	for i, s := range steps {
		if gotVersions[i] != s.version {
			conn.Close()
			pool.Close()
			t.Fatalf("recorded version[%d] = %d, want %d", i, gotVersions[i], s.version)
		}
	}

	// The baseline fills the seed tables.
	for _, tbl := range []string{
		"abyssal_family_weights",
		"kill_archive_restore_state",
		"kill_feed_backfill_state",
		"kill_stats_rebuild_state",
		"market_baskets",
		"market_basket_items",
	} {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if n == 0 {
			t.Errorf("seed table %s is empty after fresh install", tbl)
		}
	}

	// Snapshot applied_at timestamps before reopening.
	firstApplied := make(map[int]time.Time, len(steps))
	rows, err := conn.QueryContext(ctx, `SELECT version, applied_at FROM schema_migrations`)
	if err != nil {
		t.Fatalf("read applied_at: %v", err)
	}
	for rows.Next() {
		var v int
		var at time.Time
		if err := rows.Scan(&v, &at); err != nil {
			t.Fatalf("scan applied_at: %v", err)
		}
		firstApplied[v] = at
	}
	rows.Close()
	conn.Close()
	pool.Close()

	// Re-open at latest: must be a no-op with identical schema_migrations rows.
	conn, pool, err = Open(ctx, dsn)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()
	if got := recordedSchemaSteps(t, conn); got != len(steps) {
		t.Fatalf("second open recorded %d steps, want %d", got, len(steps))
	}
	rows, err = conn.QueryContext(ctx, `SELECT version, applied_at FROM schema_migrations`)
	if err != nil {
		t.Fatalf("re-read applied_at: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var v int
		var at time.Time
		if err := rows.Scan(&v, &at); err != nil {
			t.Fatalf("scan applied_at: %v", err)
		}
		if prev, ok := firstApplied[v]; !ok || !prev.Equal(at) {
			t.Errorf("version %d applied_at changed on idempotent rerun: before=%v after=%v", v, prev, at)
		}
	}
}

// TestSchemaUpgradeFromTheBaseline: a database that reached the baseline
// step on the release before it skips the file, keeps its rows and its
// record of the step, and applies only what came after.
func TestSchemaUpgradeFromTheBaseline(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.FreshDSN(t)
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := raw.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, stmt := range splitSchemaStatements(schemaSteps()[0].script) {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply baseline statement: %v", err)
		}
	}
	oldAppliedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if _, err := raw.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES ($1, 'its_own_name', $2)`,
		schemaBaselineVersion, oldAppliedAt,
	); err != nil {
		t.Fatalf("record the baseline step: %v", err)
	}
	var canaryUserID int64
	if err := raw.QueryRowContext(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&canaryUserID); err != nil {
		t.Fatalf("insert canary user: %v", err)
	}
	raw.Close()

	conn, pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open at the baseline step: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	var gotName string
	var gotAppliedAt time.Time
	if err := conn.QueryRowContext(ctx, `SELECT name, applied_at FROM schema_migrations WHERE version = $1`, schemaBaselineVersion).Scan(&gotName, &gotAppliedAt); err != nil {
		t.Fatalf("read the baseline record: %v", err)
	}
	if gotName != "its_own_name" || !gotAppliedAt.Equal(oldAppliedAt) {
		t.Errorf("the record of the baseline step changed: name=%q applied_at=%v", gotName, gotAppliedAt)
	}
	var userCount int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = $1`, canaryUserID).Scan(&userCount); err != nil {
		t.Fatalf("check canary user: %v", err)
	}
	if userCount != 1 {
		t.Fatalf("canary user count = %d, want 1", userCount)
	}
	if got, want := recordedSchemaSteps(t, conn), len(schemaSteps()); got != want {
		t.Fatalf("recorded %d steps after the upgrade, want %d", got, want)
	}
}

// TestSchemaLegacyUpgradeStopError: a database below the baseline, or with
// tables and no record of its steps, is refused and left as it was, and the
// error names the release to upgrade to first.
func TestSchemaLegacyUpgradeStopError(t *testing.T) {
	ctx := context.Background()

	for _, legacyVersion := range []int{1, 212, schemaBaselineVersion - 1} {
		t.Run(fmt.Sprintf("version_%d", legacyVersion), func(t *testing.T) {
			dsn := pgtest.FreshDSN(t)
			raw, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatalf("open raw: %v", err)
			}
			if _, err := raw.ExecContext(ctx, schemaMigrationsDDL); err != nil {
				t.Fatalf("create schema_migrations: %v", err)
			}
			if _, err := raw.ExecContext(ctx,
				`INSERT INTO schema_migrations (version, name) VALUES ($1, 'legacy_step')`, legacyVersion,
			); err != nil {
				t.Fatalf("seed legacy version: %v", err)
			}
			raw.Close()

			conn, pool, err := Open(ctx, dsn)
			if err == nil {
				pool.Close()
				conn.Close()
				t.Fatalf("Open succeeded on legacy version %d, want upgrade-stop error", legacyVersion)
			}
			if !strings.Contains(err.Error(), schemaUpgradeStopTag) || !strings.Contains(err.Error(), fmt.Sprint(schemaBaselineVersion)) {
				t.Errorf("error %q should name %s and step %d", err, schemaUpgradeStopTag, schemaBaselineVersion)
			}

			// Verify the database was not mutated.
			check, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatalf("reopen raw: %v", err)
			}
			defer check.Close()
			gotVersions := recordedVersions(t, check)
			if len(gotVersions) != 1 || gotVersions[0] != legacyVersion {
				t.Fatalf("schema_migrations mutated: got %v, want [%d]", gotVersions, legacyVersion)
			}
			if publicTableCount(t, check, "users") != 0 {
				t.Fatal("legacy database was mutated: users table was created")
			}
		})
	}

	t.Run("pre_record_tables", func(t *testing.T) {
		dsn := pgtest.FreshDSN(t)
		raw, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open raw: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `CREATE TABLE users (id BIGINT PRIMARY KEY)`); err != nil {
			t.Fatalf("create legacy users: %v", err)
		}
		raw.Close()

		conn, pool, err := Open(ctx, dsn)
		if err == nil {
			pool.Close()
			conn.Close()
			t.Fatal("Open succeeded on pre-record legacy database, want upgrade-stop error")
		}
		if !strings.Contains(err.Error(), schemaUpgradeStopTag) {
			t.Errorf("error %q should mention %s", err.Error(), schemaUpgradeStopTag)
		}

		// schema_migrations must not have been created.
		check, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("reopen raw: %v", err)
		}
		defer check.Close()
		if publicTableCount(t, check, "schema_migrations") != 0 {
			t.Fatal("pre-record legacy database was mutated: schema_migrations was created")
		}
	})
}

// TestSchemaStepIsAtomic: a step is all-or-nothing. When one of
// its statements fails, the ones before it roll back with it and
// the step is not recorded, so the next start runs it again from
// the top instead of mistaking a half-built schema for a finished
// one.
func TestSchemaStepIsAtomic(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	broken := schemaStep{
		version: 9001,
		name:    "atomic_probe",
		script: `CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);
CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);`,
	}
	if err := applySchemaStep(ctx, conn, broken); err == nil {
		t.Fatal("a step with a failing statement reported success")
	}
	if publicTableCount(t, conn, "schema_atomic_probe") != 0 {
		t.Fatal("the failed step left its first table behind")
	}
	var recorded int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9001`).Scan(&recorded); err != nil {
		t.Fatalf("count record: %v", err)
	}
	if recorded != 0 {
		t.Fatal("the failed step was recorded as applied")
	}

	// Repaired, the same step applies and is recorded; applying it
	// again is a no-op (running it twice would fail on the table).
	fixed := broken
	fixed.script = `CREATE TABLE schema_atomic_probe (id BIGINT PRIMARY KEY);`
	for pass := 1; pass <= 2; pass++ {
		if err := applySchemaStep(ctx, conn, fixed); err != nil {
			t.Fatalf("apply %d of the repaired step: %v", pass, err)
		}
	}
	if publicTableCount(t, conn, "schema_atomic_probe") != 1 {
		t.Fatal("the repaired step did not create its table")
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9001`).Scan(&recorded); err != nil {
		t.Fatalf("count record: %v", err)
	}
	if recorded != 1 {
		t.Fatalf("repaired step recorded %d times, want 1", recorded)
	}
}

// userOwnedTables are per-user tables tied to users with ON DELETE CASCADE.
var userOwnedTables = []struct {
	name   string
	insert string // inserts one row for user $1
}{
	{"local_fittings", `INSERT INTO local_fittings (user_id, name) VALUES ($1, 'fit')`},
	{"restock_targets", `INSERT INTO restock_targets (user_id, type_id) VALUES ($1, 34)`},
	{"clone_names", `INSERT INTO clone_names (user_id, character_id, clone_id) VALUES ($1, 90000001, 1)`},
	{"wallet_history", `INSERT INTO wallet_history (user_id, character_id, day, balance, sampled_at) VALUES ($1, 0, '2026-10-01', 0, '2026-10-01T00:00:00Z')`},
}

func rowsForUser(t *testing.T, conn *sql.DB, table string, userID int64) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE user_id = $1`, userID).Scan(&n); err != nil {
		t.Fatalf("count %s rows: %v", table, err)
	}
	return n
}

// TestSchemaUserForeignKeys: a row in a per-user table needs a user
// that exists, and goes when that user does.
func TestSchemaUserForeignKeys(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer pool.Close()
	defer conn.Close()

	const nobody = int64(424242)
	var userID int64
	if err := conn.QueryRow(`INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	for _, table := range userOwnedTables {
		if _, err := conn.Exec(table.insert, nobody); err == nil {
			t.Errorf("%s accepted a row for a user that does not exist", table.name)
		}
		if _, err := conn.Exec(table.insert, userID); err != nil {
			t.Fatalf("%s: insert for a real user: %v", table.name, err)
		}
	}
	if _, err := conn.Exec(`DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	for _, table := range userOwnedTables {
		if n := rowsForUser(t, conn, table.name, userID); n != 0 {
			t.Errorf("%s kept %d row(s) of a deleted user", table.name, n)
		}
	}
}
