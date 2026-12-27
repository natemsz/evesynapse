package app

import (
	"context"
	"fmt"
	"slices"

	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Assets, nested. ESI lists every asset flat, with the id of where it
// is: a station, a structure, a system, or another asset (the ship or
// container it is inside).
//
// The tree below arranges one owner's list by that containment: every
// asset knows the place its outermost container sits in, which is what
// the matrix page (char_assets_matrix.go), the value fold
// (char_assets_values.go) and the search all file by.
// ---------------------------------------------------------------------------

// assetNestMax bounds how deep containment is followed. EVE's own
// nesting stops well short of it; the bound is what makes a damaged
// or looping snapshot harmless.
const assetNestMax = 12

// assetTree is one owner's assets arranged by containment.
type assetTree struct {
	byID     map[int64]esi.Asset
	children map[int64][]esi.Asset // an asset's id -> the assets directly inside it
}

func newAssetTree(items []esi.Asset) assetTree {
	t := assetTree{byID: make(map[int64]esi.Asset, len(items)), children: map[int64][]esi.Asset{}}
	for _, it := range items {
		t.byID[it.ItemID] = it
	}
	for _, it := range items {
		if in, ok := t.holder(it); ok {
			t.children[in.ItemID] = append(t.children[in.ItemID], it)
		}
	}
	return t
}

// holder is the asset another one is inside. What is in a station, a
// system or a structure is inside nothing, even when the list holds the
// structure as well.
func (t assetTree) holder(it esi.Asset) (esi.Asset, bool) {
	switch it.LocationType {
	case "station", "solar_system", "structure":
		return esi.Asset{}, false
	}
	in, ok := t.byID[it.LocationID]
	return in, ok && in.ItemID != it.ItemID
}

// place finds where an asset really is: the location of its
// outermost container. containers lists what it is inside, outermost
// first (empty for a top-level asset).
func (t assetTree) place(it esi.Asset) (locID int64, locType string, containers []esi.Asset) {
	for range assetNestMax {
		in, ok := t.holder(it)
		if !ok {
			break
		}
		containers = append(containers, in)
		it = in
	}
	slices.Reverse(containers)
	return it.LocationID, it.LocationType, containers
}

// assetIndex is an asset tree with its names.
type assetIndex struct {
	assetTree
	names map[int64]string // type id -> name, as far as local data knows
	given map[int64]string // an asset's id -> the name its owner gave it (ships, containers)
}

func (app *Application) newAssetIndex(ctx context.Context, items []esi.Asset) *assetIndex {
	ix := &assetIndex{assetTree: newAssetTree(items)}
	typeIDs := make([]int64, 0, len(items))
	for _, it := range items {
		typeIDs = append(typeIDs, it.TypeID)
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
