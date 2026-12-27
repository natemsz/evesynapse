package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/eveid"
	"evesynapse/internal/logging"
)

// plausibleCharacterID reports whether id can be a player's character
// or is one of the demo cast (demo.go). Only wants are gated on this: a
// record that already exists renders whatever its ID.
func plausibleCharacterID(id int64) bool {
	return eveid.Fits(id, eveid.Character) || id >= demoCharacterID && id < demoCharacterID+1_000_000
}

// anonPilotWantsPerMinute caps how many pilots never seen before a
// signed-out visitor can add to the public records queue. Each new
// pilot costs ESI calls in the public records drain, and a 'missing'
// row stays forever, so walking IDs on /pilot/ must not grow the
// queue faster than the drain empties it. Real visitors open known
// pilots; a view over the cap shows the loading state and a later
// view queues the pilot.
const anonPilotWantsPerMinute = 30

// pilotWantBudget is a token bucket for anonPilotWantsPerMinute,
// shared by every signed-out view. The zero value starts full.
type pilotWantBudget struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	now    func() time.Time // nil: time.Now (tests freeze it)
}

func (b *pilotWantBudget) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.now != nil {
		now = b.now()
	}
	if b.last.IsZero() {
		b.tokens = anonPilotWantsPerMinute
	} else if dt := now.Sub(b.last); dt > 0 {
		b.tokens = min(float64(anonPilotWantsPerMinute), b.tokens+dt.Minutes()*anonPilotWantsPerMinute)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// notePilotView queues the public record of a pilot a page (or its
// fragment poll) shows while it is not ready. It writes at most once
// per pilot: a pending row is bumped only when it sits below the
// view's priority, so repeat views and polls leave it alone.
// Implausible IDs are never queued, and new pilots from signed-out
// views take from the shared budget unless our kills name them.
// rec and err are the GetPilotRecord read the caller made.
func (app *Application) notePilotView(ctx context.Context, id int64, rec db.GetPilotRecordRow, err error) {
	prio := viewedPriority(ctx)
	switch {
	case err == nil:
		if rec.Priority >= prio {
			return
		}
	case !errors.Is(err, pgx.ErrNoRows):
		logging.Errorf("pilot: read record %d: %v", id, err)
		return
	}
	if !plausibleCharacterID(id) {
		return
	}
	if err != nil && app.userID(ctx) == 0 && !app.pilotInOwnKills(ctx, id) && !app.pilotWants.take() {
		return
	}
	if qerr := app.wantPilot(ctx, id, prio); qerr != nil {
		logging.Errorf("pilot: note want for %d: %v", id, qerr)
	}
}

// pilotInOwnKills reports whether a stored killmail names the pilot.
func (app *Application) pilotInOwnKills(ctx context.Context, id int64) bool {
	rows, err := app.queries.ListPilotRecentKills(ctx, db.ListPilotRecentKillsParams{CharacterID: id, MaxRows: 1})
	return err == nil && len(rows) > 0
}
