package chainmap

import (
	"context"
	"time"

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

// slotDaysEvery is how often the worker works out what a slot earns.
const slotDaysEvery = 24 * time.Hour

// KeepSlotDays has store write what one job slot sells and spends in a
// day on every build or every reaction, once a day. The worker runs it;
// with nothing priced yet it tries again next cycle.
func KeepSlotDays(ctx context.Context, queries *db.Queries, reactions bool, store func(now time.Time) error) {
	last, err := queries.IndustrySlotDaysAt(ctx, reactions)
	now := time.Now().UTC()
	if err == nil && now.Sub(last) < slotDaysEvery {
		return
	}
	if err == nil {
		err = store(now)
	}
	if err == nil {
		err = queries.DeleteIndustrySlotDaysBefore(ctx, db.DeleteIndustrySlotDaysBeforeParams{IsReaction: reactions, ComputedAt: now})
	}
	if err != nil {
		logging.Errorf("planner: what a job slot earns in a day: %v", err)
	}
}

// Reader is whose figures a list shows: what their sales tax and broker
// fee take of a sale, as a fraction, and what their skills multiply a
// job's time by.
type Reader struct {
	Fees, TimeFactor float64
}

// Top fills list with the builds or reactions that earn the reader the
// most, from the worker's figures: among the blueprints of the account
// ownerID, or with 0 among those somebody sells.
func (r Reader) Top(ctx context.Context, queries *db.Queries, reactions bool, ownerID int64, list *PickList, href func(typeID int64) string) *PickList {
	rows, err := queries.ListTopSlotDays(ctx, db.ListTopSlotDaysParams{
		Fees: r.Fees, TimeFactor: r.TimeFactor, IsReaction: reactions, OwnerID: ownerID, MaxRows: MaxPicks,
	})
	if err != nil {
		logging.Errorf("planner: what earns the most: %v", err)
	}
	for _, row := range rows {
		list.Add(row.TypeID, row.Name, href(row.TypeID), humanize.ISKCompact(row.PerDay)+" ISK / day")
	}
	return list
}
