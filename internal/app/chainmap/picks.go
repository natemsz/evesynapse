package chainmap

import (
	"context"
	"fmt"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// MaxPicks is how many items one list offers.
const MaxPicks = 12

// PickList is a titled list of items an empty planner offers to start
// from.
type PickList struct {
	Title, Note string
	Rows        []itemsheet.ItemRef
}

// Add puts an item on the list, with a line under its name.
func (l *PickList) Add(typeID int64, name, href, sub string) {
	l.Rows = append(l.Rows, itemsheet.NewItemRef(typeID, name).Link(href).WithSub(sub))
}

// Offer adds the lists that have something on them.
func (f *Finder) Offer(lists ...*PickList) {
	for _, l := range lists {
		if len(l.Rows) > 0 {
			f.Picks = append(f.Picks, l)
		}
	}
}

// Pinned is what the account's pinned blueprints make, or its pinned
// reaction formulas.
func Pinned(ctx context.Context, queries *db.Queries, userID int64, reactions bool, href func(typeID int64) string) *PickList {
	list := &PickList{Title: "Your pinned blueprints"}
	if reactions {
		list.Title = "Your pinned reactions"
	}
	if userID == 0 {
		return list
	}
	rows, err := queries.ListPinnedProducts(ctx, db.ListPinnedProductsParams{UserID: userID, Reactions: reactions, MaxRows: MaxPicks})
	if err != nil {
		logging.Errorf("planner: pinned blueprints of user %d: %v", userID, err)
	}
	for _, r := range rows {
		list.Add(r.TypeID, r.Name, href(r.TypeID), "")
	}
	return list
}

func ownedLabel(r db.ScreenIndustryRow) string {
	kind := "Original"
	switch {
	case r.RCopyRuns == 1:
		kind = "Copy · 1 run left"
	case r.RCopyRuns > 1:
		kind = fmt.Sprintf("Copy · %d runs left", r.RCopyRuns)
	case r.ROriginalQty > 1:
		kind = fmt.Sprintf("%d originals", r.ROriginalQty)
	}
	if r.RPilot != "" {
		kind += " · " + r.RPilot
	}
	return kind
}

// Top uses the same ranking as the screener, excluding losses and thin markets.
func Top(ctx context.Context, q *db.Queries, a db.ScreenIndustryParams, title, note string, href func(db.ScreenIndustryRow) string) *PickList {
	list := &PickList{Title: title, Note: note}
	a.Picks = true
	a.MaxRows = MaxPicks
	rows, err := q.ScreenIndustry(ctx, a)
	if err != nil {
		logging.Errorf("planner picks: %v", err)
	}
	for _, r := range rows {
		sub := humanize.ISKCompact(r.RPerDay) + " ISK / slot / day"
		if a.Owned {
			sub += fmt.Sprintf(" · ME %d / TE %d · %s", r.RActualMe, r.RActualTe, ownedLabel(r))
		}
		if _, risk := saleWarning(r, a.Sale); risk != "" {
			sub += " · " + risk
		}
		list.Add(r.RTypeID, r.RName, href(r), sub)
	}
	return list
}
