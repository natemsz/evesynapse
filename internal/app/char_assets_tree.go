package app

import (
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Assets, nested. ESI lists every asset flat, with the id of where it
// is: a station, a structure, a system, or another asset (the ship or
// container it is inside).
//
// The index below arranges one character's snapshot by that
// containment: every asset knows the place its outermost container
// sits in, which is what the matrix page (char_assets_matrix.go),
// the value fold (char_assets_values.go) and the search all file by.
// ---------------------------------------------------------------------------

// assetNestMax bounds how deep containment is followed. EVE's own
// nesting stops well short of it; the bound is what makes a damaged
// or looping snapshot harmless.
const assetNestMax = 12

// assetIndex is one character's assets arranged by containment.
type assetIndex struct {
	byID     map[int64]esi.Asset
	children map[int64][]esi.Asset // an asset's id -> the assets directly inside it
	names    map[int64]string      // type id -> name, as far as local data knows
	given    map[int64]string      // an asset's id -> the name its owner gave it (ships, containers)
}

func (app *Application) newAssetIndex(ctx context.Context, items []esi.Asset) *assetIndex {
	ix := &assetIndex{
		byID:     make(map[int64]esi.Asset, len(items)),
		children: map[int64][]esi.Asset{},
	}
	typeIDs := make([]int64, 0, len(items))
	for _, it := range items {
		ix.byID[it.ItemID] = it
		typeIDs = append(typeIDs, it.TypeID)
	}
	for _, it := range items {
		if _, inside := ix.byID[it.LocationID]; inside && it.LocationID != it.ItemID {
			ix.children[it.LocationID] = append(ix.children[it.LocationID], it)
		}
	}
	ix.names = app.esi.CachedTypeNames(ctx, typeIDs)
	// Player-given names, where the worker has fetched them
	// (char_assets_names_worker.go). Only singletons can have one.
	ix.given = map[int64]string{}
	var singles []int64
	for _, it := range items {
		if it.IsSingleton {
			singles = append(singles, it.ItemID)
		}
	}
	if len(singles) > 0 {
		if rows, err := app.queries.ListItemNamesByIDs(ctx, singles); err != nil {
			logging.Errorf("assets: list item names: %v", err)
		} else {
			for _, row := range rows {
				if row.Name != "" {
					ix.given[row.ItemID] = row.Name
				}
			}
		}
	}
	// Types no local tier can name yet become current-page wants on a
	// page render (a no-op elsewhere).
	seen := make(map[int64]bool, len(typeIDs))
	for _, id := range typeIDs {
		if !seen[id] {
			seen[id] = true
			if _, ok := ix.names[id]; !ok {
				app.notePageWantFromContext(ctx, pageWantTypeDescription, id)
			}
		}
	}
	return ix
}

func (ix *assetIndex) nameOf(typeID int64) string {
	if n, ok := ix.names[typeID]; ok {
		return n
	}
	return fmt.Sprintf("Type #%d", typeID)
}

// label is how an asset is named on the page: the name its owner gave
// it when there is one (with its type beside it), else its type.
func (ix *assetIndex) label(it esi.Asset) (name, typeName string) {
	if given := ix.given[it.ItemID]; given != "" {
		return given, ix.nameOf(it.TypeID)
	}
	return ix.nameOf(it.TypeID), ""
}

// place finds where an asset really is: the location of its
// outermost container. containers lists what it is inside, outermost
// first (empty for a top-level asset).
func (ix *assetIndex) place(it esi.Asset) (locID int64, locType string, containers []esi.Asset) {
	cur := it
	for depth := 0; depth < assetNestMax; depth++ {
		parent, inside := ix.byID[cur.LocationID]
		if !inside || parent.ItemID == cur.ItemID {
			break
		}
		containers = append([]esi.Asset{parent}, containers...)
		cur = parent
	}
	return cur.LocationID, cur.LocationType, containers
}

// inside counts every stack within an asset, at any depth.
func (ix *assetIndex) inside(it esi.Asset, depth int) int {
	if depth >= assetNestMax {
		return 0
	}
	n := 0
	for _, child := range ix.children[it.ItemID] {
		n += 1 + ix.inside(child, depth+1)
	}
	return n
}

// characterAssets reads one character's stored asset list. ok is
// false when there is none yet or it cannot be read.
func (app *Application) characterAssets(ctx context.Context, ch db.Character) (items []esi.Asset, ok bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: ch.CharacterID, Kind: esi.SnapAssets})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("assets: read snapshot for character %d: %v", ch.CharacterID, err)
		}
		return nil, false
	}
	if err := json.Unmarshal([]byte(snap.Payload), &items); err != nil {
		logging.Errorf("assets: decode snapshot for character %d: %v", ch.CharacterID, err)
		return nil, false
	}
	return items, true
}
