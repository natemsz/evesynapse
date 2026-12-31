package app

import (
	"context"
	"database/sql"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Daily wallet history: the worker writes one row per character per day
// from the snapshots it already keeps. No extra ESI calls.
//
// A day's row keeps the latest values seen that day: it is rewritten
// when the wallet snapshot advances and left alone otherwise. net_worth
// is filled only when the house price sources can value assets the way
// the home Net worth widget does; otherwise it stays NULL, which must
// never read as zero.
// ---------------------------------------------------------------------------

// sampleWalletHistory records (or refreshes) today's wallet
// history row for one character. Best-effort: every failure is a
// quiet return, history must never break the sync cycle.
func (app *Application) sampleWalletHistory(ctx context.Context, ch db.Character, now time.Time) {
	snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{
		CharacterID: ch.CharacterID, Kind: esi.SnapWallet,
	})
	if err != nil {
		return // no wallet snapshot yet, nothing to record
	}
	var balance float64
	if err := json.Unmarshal([]byte(snap.Payload), &balance); err != nil {
		return
	}

	day := now.UTC().Format("2006-01-02")
	if existing, err := app.queries.GetWalletHistorySample(ctx, db.GetWalletHistorySampleParams{
		UserID: ch.UserID, CharacterID: ch.CharacterID, Day: day,
	}); err == nil {
		// Already recorded from this exact wallet snapshot:
		// nothing newer exists to write.
		if !snap.FetchedAt.After(existing.SampledAt) {
			return
		}
	}

	netWorth := sql.NullFloat64{}
	// Net worth is sampled only when the house order prices some of
	// the character's assets (or it has escrow), so a day with no
	// prices leaves net worth unset rather than storing a bare balance.
	if total, ok := app.characterNetWorth(ctx, ch, balance); ok {
		netWorth = sql.NullFloat64{Float64: total, Valid: true}
	}

	if err := app.queries.UpsertWalletHistorySample(ctx, db.UpsertWalletHistorySampleParams{
		UserID:      ch.UserID,
		CharacterID: ch.CharacterID,
		Day:         day,
		Balance:     balance,
		NetWorth:    netWorth,
		SampledAt:   now.UTC(),
	}); err != nil {
		logging.Errorf("worker: wallet history sample for character %d: %v", ch.CharacterID, err)
	}
}

// characterNetWorth values one character the way the home Net
// worth widget does: wallet balance, plus assets at house
// prices, plus buy-order escrow. ok=false when the stored data
// can't support the estimate (no asset or order snapshot, or
// assets none of the price sources can value), the caller then
// leaves the day's net worth unset rather than storing a
// balance wearing a net-worth label.
func (app *Application) characterNetWorth(ctx context.Context, ch db.Character, balance float64) (float64, bool) {
	total := balance
	valued := false
	rows, err := app.queries.ListAssetValueTotalsByCharacter(ctx, db.ListAssetValueTotalsByCharacterParams{
		UserID: ch.UserID, CharacterIds: []int64{ch.CharacterID},
	})
	if err != nil {
		logging.Errorf("worker: asset total for %d: %v", ch.CharacterID, err)
		return 0, false
	}
	if len(rows) > 0 && rows[0].PricedStacks > 0 {
		total += rows[0].EstValue
		valued = true
	}

	escrowSeen := false
	if snap, err := app.queries.GetSnapshot(ctx, db.GetSnapshotParams{
		CharacterID: ch.CharacterID, Kind: esi.SnapOrders,
	}); err == nil {
		var orders []esi.CharOrder
		if json.Unmarshal([]byte(snap.Payload), &orders) == nil {
			for _, o := range orders {
				if o.IsBuyOrder {
					total += o.Escrow
					escrowSeen = true
				}
			}
		}
	}

	return total, valued || escrowSeen
}
