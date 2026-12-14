package store

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The schema, one embedded file per step in schema_pg/. schemaSteps
// discovers and orders them numerically by their filename prefix, and
// migrateSchema applies whichever a database is missing, each in one
// transaction, recording it in schema_migrations. A new schema change
// is simply the next numbered .sql file in schema_pg/.

//go:embed schema_pg/*.sql
var schemaPGFS embed.FS

// schemaBaselineVersion is the squashed baseline migration (v1.0.7.0).
// Fresh databases apply 212_baseline.sql and record version 212 before
// running later migrations. Existing databases at version 212 or higher
// skip 212_baseline.sql and apply only migrations above their current
// version. Legacy databases below 212 must upgrade to v1.0.7.0 first.
const (
	schemaBaselineVersion = 212
	schemaUpgradeStopTag  = "v1.0.7.0"
)

// schemaStep is one numbered file in schema_pg. Steps apply in
// version order, each exactly once per database; schema_migrations
// records which ones have landed.
type schemaStep struct {
	version int
	name    string
	script  string
}

// schemaSteps discovers every numbered .sql file in schema_pg/ and
// returns them sorted numerically by version prefix. Gaps in numbering
// are preserved as-is.
var schemaSteps = sync.OnceValue(func() []schemaStep {
	entries, err := fs.ReadDir(schemaPGFS, "schema_pg")
	if err != nil {
		panic(fmt.Sprintf("schema: read embedded schema_pg: %v", err))
	}
	steps := make([]schemaStep, 0, len(entries))
	seen := make(map[int]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, rest, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			panic(fmt.Sprintf("schema: migration file %q missing numeric prefix", entry.Name()))
		}
		version, err := strconv.Atoi(prefix)
		if err != nil || version <= 0 {
			panic(fmt.Sprintf("schema: invalid version prefix in %q: %v", entry.Name(), err))
		}
		if prev, dup := seen[version]; dup {
			panic(fmt.Sprintf("schema: duplicate version %d in %q and %q", version, prev, entry.Name()))
		}
		seen[version] = entry.Name()
		raw, err := schemaPGFS.ReadFile("schema_pg/" + entry.Name())
		if err != nil {
			panic(fmt.Sprintf("schema: read %q: %v", entry.Name(), err))
		}
		steps = append(steps, schemaStep{
			version: version,
			name:    strings.TrimSuffix(rest, ".sql"),
			script:  string(raw),
		})
	}
	slices.SortFunc(steps, func(a, b schemaStep) int {
		return cmp.Compare(a.version, b.version)
	})
	return steps
})

// schemaMigrationsDDL is the record of applied steps. It lives
// here rather than in schema_pg because it has to exist before any
// step can be recorded.
const schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// migrateSchema brings the database up to the latest schema step:
//   - Fresh installs (currentVersion == 0) apply 212_baseline.sql,
//     record version 212, and then apply migrations 213 through latest.
//   - Existing installs at currentVersion >= 212 skip 212_baseline.sql
//     and apply only migrations with version > currentVersion.
//   - Legacy installs at 0 < currentVersion < 212 (or pre-record installs
//     that already have tables) fail fast without mutating the database,
//     instructing the operator to upgrade to v1.0.7.0 first.
func migrateSchema(ctx context.Context, conn *sql.DB) error {
	currentVersion, err := inspectCurrentSchemaVersion(ctx, conn)
	if err != nil {
		return err
	}
	if currentVersion > 0 && currentVersion < schemaBaselineVersion {
		return legacySchemaVersionError(currentVersion)
	}
	if _, err := conn.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		return fmt.Errorf("schema: create schema_migrations: %w", err)
	}
	for _, step := range schemaSteps() {
		if currentVersion >= schemaBaselineVersion && step.version <= currentVersion {
			continue
		}
		if err := applySchemaStep(ctx, conn, step); err != nil {
			return fmt.Errorf("schema step %03d (%s): %w", step.version, step.name, err)
		}
	}
	return nil
}

// inspectCurrentSchemaVersion reads the highest applied version without
// creating or mutating any tables. If the database already contains
// application tables without a schema_migrations record, it returns an
// upgrade-stop error so the database is not mutated.
func inspectCurrentSchemaVersion(ctx context.Context, conn *sql.DB) (int, error) {
	var hasMigrations bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&hasMigrations); err != nil {
		return 0, fmt.Errorf("schema: inspect schema_migrations: %w", err)
	}
	if hasMigrations {
		var current int
		if err := conn.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
			return 0, fmt.Errorf("schema: read current version: %w", err)
		}
		if current > 0 {
			return current, nil
		}
	}
	var hasUsers bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.users') IS NOT NULL`).Scan(&hasUsers); err != nil {
		return 0, fmt.Errorf("schema: inspect existing tables: %w", err)
	}
	if hasUsers {
		return 0, fmt.Errorf("schema: database has existing tables without a migration record at or above %d; upgrade to %s first before upgrading to this version",
			schemaBaselineVersion, schemaUpgradeStopTag)
	}
	return 0, nil
}

func legacySchemaVersionError(currentVersion int) error {
	return fmt.Errorf("schema: database is at version %d, below the required upgrade-stop baseline %d; upgrade to %s first before upgrading to this version",
		currentVersion, schemaBaselineVersion, schemaUpgradeStopTag)
}

// applySchemaStep lands one step atomically: its statements and
// its schema_migrations row commit together or not at all (DDL is
// transactional in Postgres). A step that fails halfway therefore
// leaves nothing behind for the next boot to mistake for a
// finished schema, it simply runs again. The advisory lock keeps
// two processes starting at the same moment (the server and a
// maintenance run) from applying the same step twice; it is
// released with the transaction.
func applySchemaStep(ctx context.Context, conn *sql.DB, step schemaStep) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op once committed

	// Migrations run DDL and one-time backfills that may outlast a
	// server-wide statement_timeout; clear it for this transaction only.
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
		return err
	}

	// 1165387091 is "EveS" in ASCII (0x45766553): an arbitrary
	// key this app alone takes.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(1165387091)`); err != nil {
		return err
	}
	var maxVersion int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&maxVersion); err != nil {
		return err
	}
	if maxVersion > 0 && maxVersion < schemaBaselineVersion {
		return legacySchemaVersionError(maxVersion)
	}
	if step.version == schemaBaselineVersion && maxVersion >= schemaBaselineVersion {
		return tx.Commit()
	}
	var recorded int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = $1`, step.version,
	).Scan(&recorded); err != nil {
		return err
	}
	if recorded > 0 {
		return tx.Commit()
	}

	for _, stmt := range splitSchemaStatements(step.script) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, step.version, step.name,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// splitSchemaStatements cuts a schema script into its statements (the
// pgx stdlib driver executes one statement at a time). The split is
// lexically aware: semicolons inside string literals, quoted
// identifiers, comments, and dollar-quoted function bodies do not end a
// statement, and comments are stripped.
func splitSchemaStatements(script string) []string {
	var stmts []string
	var cur strings.Builder
	flush := func() {
		if stmt := strings.TrimSpace(cur.String()); stmt != "" {
			stmts = append(stmts, stmt)
		}
		cur.Reset()
	}
	i, n := 0, len(script)
	for i < n {
		c := script[i]
		switch {
		case c == ';':
			flush()
			i++
		case c == '\'':
			i = copyQuoted(&cur, script, i, '\'', isEscapeStringPrefix(script, i))
		case c == '"':
			i = copyQuoted(&cur, script, i, '"', false)
		case c == '-' && i+1 < n && script[i+1] == '-':
			// Line comment to the end of the line; the newline that
			// ends it is not skipped, so the tokens around it cannot fuse.
			j := i + 2
			for j < n && script[j] != '\n' {
				j++
			}
			i = j
		case c == '/' && i+1 < n && script[i+1] == '*':
			// Block comment, which nests in Postgres; a space
			// stays behind for the same reason as above.
			depth := 1
			j := i + 2
			for j < n && depth > 0 {
				if script[j] == '/' && j+1 < n && script[j+1] == '*' {
					depth++
					j += 2
				} else if script[j] == '*' && j+1 < n && script[j+1] == '/' {
					depth--
					j += 2
				} else {
					j++
				}
			}
			cur.WriteByte(' ')
			i = j
		case c == '$':
			if end, ok := scanDollarQuote(script, i); ok {
				cur.WriteString(script[i:end])
				i = end
			} else {
				cur.WriteByte(c) // a $1 parameter, not a quote
				i++
			}
		default:
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return stmts
}

// copyQuoted copies a '- or "-quoted span starting at script[i]
// (the opening quote) into cur and returns the index past it. A
// doubled quote is an escaped quote; with escapes (E'...' strings)
// a backslash escapes the next byte too. An unterminated span
// copies to the end and lets Postgres report the error.
func copyQuoted(cur *strings.Builder, script string, i int, quote byte, escapes bool) int {
	j, n := i+1, len(script)
	for j < n {
		if escapes && script[j] == '\\' {
			j += 2
			continue
		}
		if script[j] == quote {
			if j+1 < n && script[j+1] == quote {
				j += 2
				continue
			}
			j++
			break
		}
		j++
	}
	if j > n {
		j = n
	}
	cur.WriteString(script[i:j])
	return j
}

// isEscapeStringPrefix reports whether the quote at script[i] opens
// an E'...' escape string: an E immediately before it that is not
// itself part of a longer identifier.
func isEscapeStringPrefix(script string, i int) bool {
	if i == 0 || (script[i-1] != 'e' && script[i-1] != 'E') {
		return false
	}
	if i >= 2 && isIdentByte(script[i-2]) {
		return false
	}
	return true
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// scanDollarQuote matches the dollar-quoted body starting at
// script[i] (the opening $) and returns the index past its closing
// tag. It reports false when the $ opens no quote (a $1 parameter)
// or the body never closes (copied literally; Postgres reports it).
func scanDollarQuote(script string, i int) (int, bool) {
	j, n := i+1, len(script)
	if j < n && script[j] >= '0' && script[j] <= '9' {
		return 0, false // $1: a parameter (tags never start with a digit)
	}
	for j < n && script[j] != '$' {
		if !isDollarTagByte(script[j]) {
			return 0, false
		}
		j++
	}
	if j >= n {
		return 0, false
	}
	tag := script[i : j+1]
	end := strings.Index(script[j+1:], tag)
	if end < 0 {
		return 0, false
	}
	return j + 1 + end + len(tag), true
}

func isDollarTagByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
