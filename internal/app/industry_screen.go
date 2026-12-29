package app

import (
	"context"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// Backfill existing sweeps and retry a failed write on the next pass.
func (app *Application) backfillIndustryScreens(ctx context.Context) {
	hubs, err := app.queries.MissingSlotDays(ctx, marketHubRegionIDs())
	if err != nil {
		logging.Errorf("industry screeners: missing hubs: %v", err)
		return
	}
	for _, h := range hubs {
		app.refreshIndustryScreen(ctx, h.RegionID)
	}
}

// Serialize retries with sweeps. A failed pass leaves the previous
// figures and their original timestamp visible.
func (app *Application) refreshIndustryScreen(ctx context.Context, hub int64) {
	tx, err := app.pool.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		q := db.New(tx)
		stamp, lockErr := q.LockSlotDaySweep(ctx, hub)
		err = lockErr
		if err == nil {
			// JIT compilation dominates the cost of this once-per-sweep query.
			_, err = tx.Exec(ctx, "SET LOCAL jit = off")
		}
		if err == nil {
			err = q.ClearSlotDays(ctx, hub)
		}
		if err == nil {
			err = q.PriceSlotDays(ctx, db.PriceSlotDaysParams{Hub: hub, Stamp: stamp})
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		logging.Errorf("industry screeners: hub %d: %v", hub, err)
	}
}
