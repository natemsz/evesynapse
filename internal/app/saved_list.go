package app

import (
	"context"
	"errors"
	"slices"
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

// savedList is one of an account's lists, to show.
func savedList[T named](ctx context.Context, app *Application, userID int64, id string) []T {
	list, err := readSavedList[T](ctx, app, userID, id)
	if err != nil {
		logging.Errorf("saved list %s: load for user %d: %v", id, userID, err)
	}
	return list
}

func readSavedList[T named](ctx context.Context, app *Application, userID int64, id string) ([]T, error) {
	raw, err := app.queries.GetWidgetConfig(ctx, db.GetWidgetConfigParams{UserID: userID, WidgetID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var blob savedListBlob[T]
	err = json.Unmarshal([]byte(raw), &blob)
	return blob.Filters, err
}

// saveNamed puts an entry at the end of a list, in place of the one of its
// name, and reports whether it is stored.
func saveNamed[T named](ctx context.Context, app *Application, userID int64, id string, entry T) bool {
	return editSavedList(ctx, app, userID, id, func(list []T) []T {
		list = append(withoutNamed(list, entry.savedName()), entry)
		return list[max(0, len(list)-savedListMost):]
	})
}

// dropNamed takes the entry of that name off a list.
func dropNamed[T named](ctx context.Context, app *Application, userID int64, id, name string) {
	editSavedList(ctx, app, userID, id, func(list []T) []T { return withoutNamed(list, name) })
}

// editSavedList stores what edit makes of a list. One that cannot be read is
// left as it is, and either failure is told to the visitor.
func editSavedList[T named](ctx context.Context, app *Application, userID int64, id string, edit func([]T) []T) bool {
	list, err := readSavedList[T](ctx, app, userID, id)
	if err == nil {
		err = app.storeConfig(ctx, userID, id, savedListBlob[T]{Filters: edit(list)})
	}
	if err != nil {
		logging.Errorf("saved list %s: edit for user %d: %v", id, userID, err)
		app.flash(ctx, "That could not be saved. Try again in a moment.")
	}
	return err == nil
}

func withoutNamed[T named](list []T, name string) []T {
	return slices.DeleteFunc(list, func(entry T) bool { return entry.savedName() == name })
}

// savedName is a posted name as a list keeps it.
func savedName(posted string) string {
	return module.ClipRunes(strings.Join(strings.Fields(posted), " "), savedNameMost)
}
