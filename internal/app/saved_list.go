package app

import (
	"context"
	"errors"
	"strings"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Saved lists: an account's own named entries of one kind, such as its Assets
// filters or its intel views. A list is short and kept as one JSON value
// beside the account's other settings (storeConfig), oldest entry first.
// ---------------------------------------------------------------------------

const (
	// savedListMost is how many entries a list holds; the oldest leaves first.
	savedListMost = 12
	// savedNameMost is how many characters a name keeps.
	savedNameMost = 40
)

// named is an entry of a saved list.
type named interface{ savedName() string }

type savedListBlob[T named] struct {
	Filters []T `json:"filters,omitempty"`
}

// savedList reads one of an account's lists. An absent or broken one is empty.
func savedList[T named](ctx context.Context, app *Application, userID int64, id string) []T {
	raw, err := app.queries.GetWidgetConfig(ctx, db.GetWidgetConfigParams{UserID: userID, WidgetID: id})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("saved list %s: load for user %d: %v", id, userID, err)
		}
		return nil
	}
	var blob savedListBlob[T]
	if json.Unmarshal([]byte(raw), &blob) != nil {
		return nil
	}
	return blob.Filters
}

// saveNamed puts an entry at the end of a list, in place of the one of its
// name.
func saveNamed[T named](ctx context.Context, app *Application, userID int64, id string, entry T) {
	list := append(withoutNamed(savedList[T](ctx, app, userID, id), entry.savedName()), entry)
	storeSavedList(ctx, app, userID, id, list[max(0, len(list)-savedListMost):])
}

// dropNamed takes the entry of that name off a list.
func dropNamed[T named](ctx context.Context, app *Application, userID int64, id, name string) {
	list := savedList[T](ctx, app, userID, id)
	if rest := withoutNamed(list, name); len(rest) != len(list) {
		storeSavedList(ctx, app, userID, id, rest)
	}
}

func withoutNamed[T named](list []T, name string) []T {
	out := make([]T, 0, len(list)+1)
	for _, entry := range list {
		if entry.savedName() != name {
			out = append(out, entry)
		}
	}
	return out
}

func storeSavedList[T named](ctx context.Context, app *Application, userID int64, id string, list []T) {
	if err := app.storeConfig(ctx, userID, id, savedListBlob[T]{Filters: list}); err != nil {
		logging.Errorf("saved list %s: store for user %d: %v", id, userID, err)
	}
}

// savedName is a posted name as a list keeps it.
func savedName(posted string) string {
	return module.ClipRunes(strings.Join(strings.Fields(posted), " "), savedNameMost)
}
