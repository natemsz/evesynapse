package app

// The pilot activity recount: rebuilds profiles flagged with recount=true
// (new kills from the stream, or first gather after migration) over each
// pilot's rolling 365 days on record, in bounded passes.

import (
	"context"
	"time"

	"evesynapse/internal/logging"
)

const (
	// pilotMendPilots and pilotMendBudget bound one recount pass so
	// the killboard worker never stalls behind it.
	pilotMendPilots = 20
	pilotMendBudget = 20 * time.Second
)

// mendPilotActivity runs one pass of the mend.
func (app *Application) mendPilotActivity(ctx context.Context) {
	pilots, err := app.queries.ListPilotsToRecount(ctx, pilotMendPilots)
	if err != nil {
		logging.Errorf("pilot activity recount: list: %v", err)
		return
	}
	start := time.Now()
	done := 0
	for _, p := range pilots {
		if time.Since(start) > pilotMendBudget || ctx.Err() != nil {
			break
		}
		if err := app.recountPilotActivity(ctx, p.CharacterID, !p.GatheredAt.Valid); err != nil {
			logging.Errorf("pilot activity recount: pilot %d: %v", p.CharacterID, err)
			continue
		}
		done++
	}
	if done > 0 {
		logging.Infof("pilot activity recount: recounted %d profile(s)", done)
	}
}
