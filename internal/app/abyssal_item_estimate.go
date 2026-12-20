package app

import (
	"database/sql"
	"encoding/json"
	"math"
	"strconv"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// Provenance-free canonical reference per mutated type_id:
// median applicable base, union mutaplasmid range, market basket
// M_type, SDE recreation paths, and size-pure ordinary ladder.
type abyssalTypeRef struct {
	typeID     int64
	family     string
	canonBase  map[int64]float64
	canonRange map[int64]abyssalRange
	canonIn    abyssalScoringInputs
	mType      float64
	mTypeIDs   []int64
	paths      []abyssalRecreationPath
	residual   func(abyssalRecreationPath) float64
	rungs      []abyssalRung // includes perfect rung when applicable
	rawRungs   []abyssalRung // ordinary rungs only (for residual pricing)
}

type abyssalScoredItem struct {
	it     db.ListAbyssalItemsDueScoringRow
	family string
	rolls  map[int64]float64
	sc     abyssalScoring
}

// Predict with the fitted model when available. Use the ladder backtest
// error whenever the direct estimate is unavailable.
func (ref *abyssalTypeRef) predict(learned *abyssalLearned, rolls map[int64]float64, ladderISK, recreation float64) (value, low, high, errFloor float64) {
	if learned != nil && learned.Fit.UseModel && ref.mType > 0 {
		logM := math.Log(ref.mType)
		zL := 0.0
		if ladderISK > 0 {
			zL = math.Log(ladderISK / ref.mType)
		}
		zRec := zL
		if recreation > 0 {
			zRec = math.Log(recreation / ref.mType)
		}
		margin := 0.0
		if learned.Spec.HasFamilyPrior && learned.familyPrior != nil {
			px := abyssalExtractFeatures(learned.familyPrior.Spec, rolls, ref.canonBase, zL, zRec, 0, logM)
			if lp, ok := learned.familyPrior.PredictRawMean(px, 0); ok {
				w := learned.priorWeight
				if w <= 0 {
					w = 1.0
				}
				margin = w*lp + (1.0-w)*zL
			} else {
				margin = zL
			}
		}
		x := abyssalExtractFeatures(learned.Spec, rolls, ref.canonBase, zL, zRec, 0, logM)
		if v, lo, hi, ok := learned.Predict(x, zL, zRec, margin, ref.mType); ok {
			value, low, high = v, lo, hi
		}
	}
	if learned != nil && learned.Fit.HasBacktest {
		errFloor = learned.Fit.MAELadder
		if value > 0 {
			errFloor = learned.Fit.MAEModel
		}
	}
	return value, low, high, errFloor
}

// estimateParams translates the calculation into one stored item row.
func (e *abyssalScoredItem) estimateParams(now time.Time, fingerprint string, est abyssalEstimate, cost, attempts float64, hasCost bool) db.UpdateAbyssalItemEstimateParams {
	it, family, sc := e.it, e.family, e.sc
	params := db.UpdateAbyssalItemEstimateParams{
		ItemID:         it.ItemID,
		Family:         family,
		PremiumMult:    1,
		CapAttributeID: sc.CapAttributeID,
		CapKind:        sc.CapKind,
		PrimaryAbs:     sql.NullFloat64{Float64: sc.PrimaryAbs, Valid: sc.HasScore && sc.PrimaryAbs > 0},
		MarketCalib:    1,
		MarketBasis:    "factor",
		ScoredAt:       now,
	}
	pcts := make(map[string]float64, len(sc.Percentiles))
	for id, p := range sc.Percentiles {
		pcts[strconv.FormatInt(id, 10)] = math.Round(p*10000) / 10000
	}
	params.Percentiles, _ = json.Marshal(pcts)
	if sc.Derived != nil {
		params.DerivedStats, _ = json.Marshal(sc.Derived)
	} else {
		params.DerivedStats = []byte("[]")
	}
	if params.Percentiles == nil {
		params.Percentiles = []byte("{}")
	}
	params.ModelFingerprint = fingerprint
	if sc.HasScore {
		params.Score = sql.NullFloat64{Float64: sc.Score, Valid: true}
	}
	if hasCost {
		params.RecreationCost = sql.NullFloat64{Float64: cost, Valid: true}
		params.RecreationAttempts = sql.NullFloat64{Float64: attempts, Valid: true}
	}
	if est.OK {
		params.EstValue = sql.NullFloat64{Float64: est.Value, Valid: true}
		params.EstLow = sql.NullFloat64{Float64: est.Low, Valid: true}
		params.EstHigh = sql.NullFloat64{Float64: est.High, Valid: true}
		params.EstBasis = est.Basis
		params.EstScope = est.Scope
		params.EstComps = int64(est.Comps)
		params.PremiumMult = est.PremiumMult
		params.MarketCalib = est.Calib
		params.MarketBasis = est.MarketBasis
		if est.LadderValue > 0 {
			params.LadderValue = sql.NullFloat64{Float64: est.LadderValue, Valid: true}
		}
		params.LadderLoTypeID, params.LadderHiTypeID = est.LadderLo, est.LadderHi
	}
	return params
}
