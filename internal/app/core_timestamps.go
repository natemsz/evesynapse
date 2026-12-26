package app

import (
	"database/sql"

	"evesynapse/internal/app/module"
)

// Times live in the database as timestamptz and in the code as
// time.Time, read back in UTC (the store package sees to that). The
// helpers here cover the two places a time still becomes text or
// has to say "never".

// rfc3339Or is module.RFC3339 for a nullable column, with fallback standing
// in for a time that was never set.
func rfc3339Or(t sql.NullTime, fallback string) string {
	if !t.Valid {
		return fallback
	}
	return module.RFC3339(t.Time)
}
