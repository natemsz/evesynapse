package app

import (
	"math"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// All estimates in a batch use the same clock, price snapshot and fresh scores.
type abyssalCalibration struct {
	now          time.Time
	scores       map[int64]float64
	prices       map[int64]float64
	corpus       map[string][]db.ListAbyssalCorpusByGroupNamesRow
	sellerCounts map[string]map[int64]int
}

func newAbyssalCalibration(now time.Time, corpus map[string][]db.ListAbyssalCorpusByGroupNamesRow, scores, prices map[int64]float64) *abyssalCalibration {
	// How many of each family's comps each seller lists, for DynamicsWeight.
	sellerCount := map[string]map[int64]int{}
	for fam, rows := range corpus {
		m := map[int64]int{}
		for _, r := range rows {
			if r.IssuerID.Valid {
				m[r.IssuerID.Int64]++
			}
		}
		sellerCount[fam] = m
	}
	return &abyssalCalibration{
		now:          now,
		scores:       scores,
		prices:       prices,
		corpus:       corpus,
		sellerCounts: sellerCount,
	}
}

// Model fitting uses the whole family. For an individual estimate, exclude
// every sighting of that item before applying the contract and seller weights.
func (batch *abyssalCalibration) compsFor(family string, selfID int64) []abyssalComp {
	rows := batch.corpus[family]
	comps := make([]abyssalComp, 0, len(rows))
	for _, r := range rows {
		if r.ItemID == selfID {
			continue // an item's own ask never prices the item
		}
		score, ok := batch.scores[r.ItemID]
		if !ok {
			if !r.Score.Valid {
				continue
			}
			score = r.Score.Float64
		}
		ask, attrW, ok := abyssalAttributedAsk(abyssalAttribution{
			Price:         r.Price,
			Stamped:       r.AbyssalLines.Valid,
			AbyssalLines:  r.AbyssalLines.Int64,
			WantedLines:   r.WantedLines.Int64,
			OtherLines:    r.OtherLines.Int64,
			OtherUnpriced: r.OtherUnpriced.Int64,
			OtherValue:    r.OtherValue.Float64,
		})
		if !ok {
			continue // the contract cannot say what this item asked
		}
		sold := r.SoldAt.Valid || r.AuctionSold
		// Exclude multi-item contracts from single-module final_price training.
		if sold && abyssalIsMultiItemContract(r.AbyssalLines.Valid, r.AbyssalLines.Int64, r.OtherLines.Int64, r.WantedLines.Int64) {
			continue
		}
		departKind := r.DepartKind
		if !sold && (r.RelistedCheaper || (r.SaleProbeStatus.Valid && r.SaleProbeStatus.Int64 == 404)) {
			departKind = "expired"
		}
		departed := r.DepartedAt.Valid && departKind != ""
		rawW := abyssalSightingWeight(departed, departKind, sold) * attrW
		rawW *= abyssalAgeWeight(r.DepartedAt, r.FirstSeenAt, r.LastSeenAt, batch.now)
		// Only damp a listing hugging an estimate that already existed
		// BEFORE the listing first appeared. Prefer the sighting's
		// creation-time snapshot so later rescores never erase it, and
		// fall back to abyssal_items.est_value when scored_at predates
		// first_seen_at.
		echoEst := 0.0
		if r.EstValueAtSeen.Valid && r.EstValueAtSeen.Float64 > 0 {
			echoEst = r.EstValueAtSeen.Float64
		} else if r.EstValue.Valid && r.EstValue.Float64 > 0 &&
			r.ScoredAt.Valid && r.ScoredAt.Time.Before(r.FirstSeenAt) {
			echoEst = r.EstValue.Float64
		}
		if echoEst > 0 {
			if d := math.Abs(ask-echoEst) / echoEst; d < 0.01 {
				rawW *= 0.5
			}
		}
		w := rawW
		// One seller's listings share one voice in the market factor,
		// which grows only with the square root of how many they list.
		if r.IssuerID.Valid {
			if n := batch.sellerCounts[family][r.IssuerID.Int64]; n > 1 {
				w /= math.Sqrt(float64(n))
			}
		}
		censored := abyssalRowCensored(sold, departed, departKind, r.SaleProbeStatus, r.RelistedCheaper)
		censFrac := 0.0
		if !departed && !sold {
			censFrac = abyssalLiveCensFrac(batch.now.Sub(r.FirstSeenAt).Hours() / 24.0)
		}
		comps = append(comps, abyssalComp{
			ItemID:         r.ItemID,
			TypeID:         r.TypeID,
			SourceTypeID:   r.SourceTypeID,
			IssuerID:       r.IssuerID.Int64,
			Score:          score,
			Ask:            ask,
			SourceTypical:  batch.prices[r.SourceTypeID],
			LadderValue:    abyssalSaneLadder(r.LadderValue),
			DynamicsWeight: w,
			RawWeight:      rawW,
			PrimaryAbs:     r.PrimaryAbs.Float64,
			Rolls:          r.Attributes,
			MutatorTypeID:  r.MutatorTypeID,
			FirstSeen:      r.FirstSeenAt,
			Sold:           sold,
			Censored:       censored,
			CensFrac:       censFrac,
		})
	}
	return comps
}
