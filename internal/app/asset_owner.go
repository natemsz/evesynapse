package app

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Whose assets. A pilot and a corporation have the same kind of asset
// list, so one page and one fold serve both; this file is where they
// differ: which stored list to read, and which hangar a thing is in.
// ---------------------------------------------------------------------------

// assetOwner is whose assets a page shows or a fold prices.
type assetOwner struct {
	UserID int64
	ID     int64 // the character or the corporation: the stored rows go by it
	Name   string
	reader int64 // the character the list is stored under
	kind   string
}

func pilotAssets(ch db.Character) assetOwner {
	return assetOwner{UserID: ch.UserID, ID: ch.CharacterID, Name: ch.Name, reader: ch.CharacterID, kind: esi.SnapAssets}
}

// corpAssets is a corporation's list as reader, one of the account's
// pilots, may see it: EVE gives it to directors only.
func corpAssets(userID, corpID int64, name string, reader int64) assetOwner {
	return assetOwner{UserID: userID, ID: corpID, Name: name, reader: reader, kind: esi.SnapCorpAssets}
}

func (o assetOwner) corp() bool { return o.kind == esi.SnapCorpAssets }

// ownerAssets reads an owner's stored list and when it was fetched. ok is
// false when there is none yet or it cannot be read.
func (app *Application) ownerAssets(ctx context.Context, o assetOwner) (items []esi.Asset, at time.Time, ok bool) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{CharacterID: o.reader, Kind: o.kind})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("assets: read %s of character %d: %v", o.kind, o.reader, err)
		}
		return nil, time.Time{}, false
	}
	items, ok = app.decodeAssets(ctx, snap)
	return items, snap.FetchedAt, ok
}

// decodeAssets reads a stored asset list, each asset where a player finds it.
func (app *Application) decodeAssets(ctx context.Context, snap db.CharacterSnapshot) (items []esi.Asset, ok bool) {
	if err := json.Unmarshal([]byte(snap.Payload), &items); err != nil {
		logging.Errorf("assets: decode %s of character %d: %v", snap.Kind, snap.CharacterID, err)
		return nil, false
	}
	return app.placeAssets(ctx, items), true
}

// officeType is a corporation's office at a station, an asset of its own.
const officeType = 27

// placeAssets puts what a stored list holds where a player finds it. EVE
// files a corporation's hangars inside an office, which is no container
// anyone opens: they are at the office's own place. And it calls a player
// structure an "item", as it does a container, whether or not the list
// holds the structure too.
func (app *Application) placeAssets(ctx context.Context, items []esi.Asset) []esi.Asset {
	byID := make(map[int64]esi.Asset, len(items))
	var inSpace []int64
	for _, it := range items {
		byID[it.ItemID] = it
		if it.LocationType == "solar_system" {
			inSpace = append(inSpace, it.TypeID)
		}
	}
	structures := map[int64]bool{}
	if len(inSpace) > 0 {
		rows, err := app.queries.ListSDETypeCategories(ctx, inSpace)
		if err != nil {
			logging.Errorf("assets: categories of what is in space: %v", err)
		}
		for _, row := range rows {
			structures[row.TypeID] = row.CategoryID == catStructure
		}
	}
	placed := make([]esi.Asset, 0, len(items))
	for _, it := range items {
		if it.TypeID == officeType {
			continue
		}
		in, held := byID[it.LocationID]
		if held && in.TypeID == officeType {
			if in.LocationFlag == "Impounded" {
				it.LocationFlag = in.LocationFlag
			}
			it.LocationID, it.LocationType = in.LocationID, in.LocationType
			in, held = byID[it.LocationID]
		}
		if held && structures[in.TypeID] || !held && it.LocationType == "item" && isStructureID(it.LocationID) {
			it.LocationType = "structure"
		}
		placed = append(placed, it)
	}
	return placed
}

// assetHangar is the hangar of a corporation that something directly in a
// place is in, as the stored rows and the page's links name it.
func assetHangar(it esi.Asset) string {
	if division, ok := strings.CutPrefix(it.LocationFlag, "CorpSAG"); ok {
		return division
	}
	switch {
	case it.LocationFlag == "CorpDeliveries":
		return "deliveries"
	case it.LocationFlag == "Impounded":
		return "impounded"
	case it.LocationFlag == "AssetSafety":
		return "safety"
	case it.LocationType == "structure":
		return "structure"
	case it.LocationType == "solar_system":
		return "space"
	}
	return "other"
}

// corpHangars are a corporation's hangars in the order the page lists them,
// its divisions by the names it gave them.
func (app *Application) corpHangars(ctx context.Context, reader int64) []assetTab {
	var divisions esi.CorpDivisions
	app.LoadSnapshot(ctx, reader, esi.SnapCorpDivisions, &divisions)
	given := map[int64]string{}
	for _, d := range divisions.Hangar {
		given[d.Division] = d.Name
	}
	tabs := []assetTab{{"all", "All Assets"}}
	for n := int64(1); n <= 7; n++ {
		id := strconv.FormatInt(n, 10)
		tabs = append(tabs, assetTab{id, cmp.Or(given[n], "Division "+id)})
	}
	return append(tabs, assetTab{"deliveries", "Deliveries"}, assetTab{"impounded", "Impounded"}, assetTab{"safety", "Asset Safety"},
		assetTab{"structure", "Structure Fittings"}, assetTab{"space", "In Space"}, assetTab{"other", "Other"})
}
