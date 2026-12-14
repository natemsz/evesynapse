package store

import (
	"database/sql"
	"time"
)

// timeSet wraps t for a nullable column.
func timeSet(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: true}
}
