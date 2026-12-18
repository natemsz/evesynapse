package app

// Abyssal scoring and estimates (schema 057): what a mutated
// module's rolls are worth, computed by the worker and stored
// on abyssal_items, so the appraisal core and the contract
// pages only ever read finished numbers.
//
// The method, in order. Every rolled attribute is placed in
// the multiplier band its mutaplasmid can produce (the FSD
// ranges, schema 055) as a direction-aware percentile: where
// the roll sits between the worst and best outcome that
// mutaplasmid could have made. A percentile is then scaled
// by the width of its band, so a near-perfect roll on a
// narrow band barely speaks and the same percentile on a
// wide band speaks loudly. Family weights say which
// attributes carry the module's value; fitting attributes
// (CPU, powergrid and their kin) are penalty-only: a good
// fitting roll earns nothing, a bad one subtracts, and a
// bricked one caps the score. A bricked primary attribute
// caps the score whatever the rest rolled, and the cap and
// the attribute that set it are stored with the estimate.
//
// The estimate prices the item, not the market's opinion of
// it. Every family has a ladder of ordinary modules -- Tech II,
// faction, deadspace, officer: the source module's SDE group,
// its size class -- whose stats are fixed game data and whose
// prices come from markets far deeper than abyssal contracts.
// The item and every rung are placed on one performance index
// (the scorer's weighted positions and fitting drag, measured
// against the item's own source base and bands, unclamped), and
// the item is priced between the rungs it falls between. Where
// it falls is a fact of its absolute stats, so identical stats
// mutated from different sources price the same. Recreation
// cost -- the cheapest path to roll at least this profile again
// over every base module and mutaplasmid grade seen making the
// type, each on its own odds, every missed roll's resale
// credited at a haircut -- caps the figure: nobody needs to pay
// more than making one. With no priced ladder, the source
// module's price run through the score curve speaks instead,
// with a bounded correction fitted from listings.
//
// Contract listings never set a figure alone. A thin family's
// listings only nudge one per-family factor, clamped to
// [0.8, 1.25] and shrunk toward no correction until enough clean
// listings have spoken (abyssalMarketCalibration). Where a
// family is dense enough, a monotone boosted correction learned
// from its clean listings and confirmed sales replaces the
// factor, within [0.6, 1.6] of the ladder -- but only when it
// beat the factor on newer listings it never saw
// (abyssal_learn.go). Clean means: a listing's price is
// attributed to the item (bundles of abyssals and exchanges are
// refused, small priced passengers subtracted -- schema 069),
// weighted by how it left the market (a sale ESI confirmed
// counts most -- schema 070, pub_contracts_sales.go -- and
// sitting out its term least), by recency and by how long it
// has sat live, with each seller's say growing only as the
// square root of what they list; and a listing priced
// suspiciously close to our own estimate is down-weighted. An
// item's own ask is never an input to its estimate.
//
// Estimates are honest about absence. No ranges, no score.
// No score, or nothing to anchor on (no corpus bucket and no
// source price), no ISK figure: the item shows its rolls and
// percentiles and says why there is no number.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"

	"github.com/jackc/pgx/v5"
)

const (
	// abyssalScoreBatch caps one DB fetch chunk inside a budgeted
	// scoring pass so each chunk bounds memory and transaction size.
	abyssalScoreBatch = 300
	// abyssalScoreBudgetPerCycle is the wall-clock budget of one
	// worker scoring pass: cached-model passes drain multiple chunks
	// per cycle, while cold-start model refits yield cleanly without
	// stalling the shared worker loop.
	abyssalScoreBudgetPerCycle = 25 * time.Second
	// abyssalRescoreAge: stored scores of live listings refresh
	// every three hours so the queue drains inside the window;
	// departed items stay frozen until a new sighting opens.
	abyssalRescoreAge = 3 * time.Hour
	// abyssalInventoryRescoreAge: inventory-only abyssals in user
	// assets refresh daily so asset and appraisal values track
	// current market and model updates without crowding live listings.
	abyssalInventoryRescoreAge = 24 * time.Hour
	// abyssalModelCacheTTL caps how often a family's learned GBM
	// correction may be refit when new sightings arrive.
	abyssalModelCacheTTL = time.Hour
)

// abyssalBandRef is the multiplier-band width at which an
// attribute speaks at full weight: a band spanning 60% of
// the base value is a wide one. Narrower bands scale down
// linearly.
const abyssalBandRef = 0.6

// Primary gating: a primary attribute at percentile p caps
// the score at floor + (1-floor)*p.
const (
	abyssalCapFloor     = 0.2
	abyssalFitCap       = 0.45 // a deeply bricked fitting attribute caps the score here
	abyssalFitBrickPct  = 0.12 // direction-adjusted percentile below which a fitting roll is a brick
	abyssalComboCap     = 0.55 // several fitting bricks together cap here
	abyssalComboDeficit = 1.2  // summed fitting deficit that counts as a combination brick
)

// The score curve: what multiplier over the source module's
// price a score is worth before calibration. Piecewise
// linear through these points; a mid roll is worth about
// the base module, a bricked one less, and the curve opens
// up steeply at the top, where scarcity actually lives.
var abyssalCurvePoints = [][2]float64{
	{0.00, 0.30}, {0.25, 0.55}, {0.50, 1.00}, {0.70, 1.90},
	{0.85, 3.60}, {0.95, 6.50}, {1.00, 10.00},
}

func abyssalCurveMult(score float64) float64 {
	s := clamp01Abyssal(score)
	for i := 1; i < len(abyssalCurvePoints); i++ {
		hi := abyssalCurvePoints[i]
		if s <= hi[0] {
			lo := abyssalCurvePoints[i-1]
			if hi[0] == lo[0] {
				return hi[1]
			}
			return lo[1] + (hi[1]-lo[1])*(s-lo[0])/(hi[0]-lo[0])
		}
	}
	return abyssalCurvePoints[len(abyssalCurvePoints)-1][1]
}

func clamp01Abyssal(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// abyssalRange is one mutaplasmid band for one attribute.
type abyssalRange struct {
	MinMult float64
	MaxMult float64
}

// abyssalAttrResult is one rolled attribute's scoring facts.
type abyssalAttrResult struct {
	AttributeID int64
	Percentile  float64 // direction-adjusted, 0..1
	Weight      float64 // family weight (0 when the family does not score it)
	EffWeight   float64 // weight after band-width scaling
	PenaltyOnly bool
	Primary     bool
	Scored      bool // the family scores this attribute and a percentile exists
}

// abyssalDerived is one derived figure (repair per second
// and kin) with its own percentile in its reachable band.
type abyssalDerived struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	Value      float64 `json:"value"`
	Percentile float64 `json:"pct"`
}

// abyssalScoring is the pure scorer's output.
type abyssalScoring struct {
	HasScore       bool
	Score          float64
	Attrs          []abyssalAttrResult // every ranged roll, by attribute id
	Percentiles    map[int64]float64   // every ranged roll's percentile
	Derived        []abyssalDerived
	CapKind        string // "", "primary", "fitting"
	CapAttributeID int64
	Attempts       float64 // expected attempts to re-roll this profile; 0 when unusable
	// PrimaryAbs is the item's absolute primary performance
	// figure: the derived stat's rolled value when the family
	// scores one, else the rolled value of the highest-weight
	// primary roll. Corpus bucketing matches on it (brief
	// section 9e: buckets are absolute performance profiles,
	// and families like Shield Booster span size classes whose
	// boost amounts differ by an order of magnitude).
	PrimaryAbs float64
}

// abyssalScoringInputs is everything the pure scorer reads.
type abyssalScoringInputs struct {
	Family   string
	Rolls    map[int64]float64        // attribute id -> rolled value
	Ranges   map[int64]abyssalRange   // attribute id -> this mutaplasmid's band
	Base     map[int64]float64        // attribute id -> source module's base value
	HighGood map[int64]bool           // attribute id -> high is good (default true)
	Weights  []db.AbyssalFamilyWeight // the family's weights; empty = unseeded family
}

// abyssalAttrPercentile places a rolled value in its band:
// the direction-adjusted percentile, and whether the inputs
// support one at all (a zero base or an empty band cannot).
func abyssalAttrPercentile(rolled, base float64, r abyssalRange, highGood bool) (float64, bool) {
	if base == 0 {
		return 0, false
	}
	span := r.MaxMult - r.MinMult
	if span <= 0 {
		return 0, false
	}
	pos := clamp01Abyssal((rolled/base - r.MinMult) / span)
	if !highGood {
		pos = 1 - pos
	}
	return pos, true
}

// abyssalBandScale is how loudly an attribute speaks: its
// band's width against the reference width.
func abyssalBandScale(r abyssalRange) float64 {
	w := (r.MaxMult - r.MinMult) / abyssalBandRef
	if w > 1 {
		return 1
	}
	if w < 0 {
		return 0
	}
	return w
}

// scoreAbyssal is the pure scorer. It is monotone by
// construction: improving any roll (moving its
// direction-adjusted percentile up), all else equal, never
// lowers the score. Percentiles come first and exist even
// when the family has no weights (the rolls still display);
// the score needs the weights.
func scoreAbyssal(in abyssalScoringInputs) abyssalScoring {
	out := abyssalScoring{Percentiles: map[int64]float64{}}
	highGood := make(map[int64]bool, len(in.Rolls))
	for id := range in.Rolls {
		highGood[id] = true
		if hg, ok := in.HighGood[id]; ok {
			highGood[id] = hg
		}
	}
	ids := make([]int64, 0, len(in.Rolls))
	for id := range in.Rolls {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	// Percentiles for every roll the mutaplasmid can move.
	for _, id := range ids {
		rng, ok := in.Ranges[id]
		if !ok {
			continue
		}
		base, ok := in.Base[id]
		if !ok {
			continue
		}
		high := highGood[id]
		pct, ok := abyssalAttrPercentile(in.Rolls[id], base, rng, high)
		if !ok {
			continue
		}
		out.Percentiles[id] = pct
		out.Attrs = append(out.Attrs, abyssalAttrResult{AttributeID: id, Percentile: pct})
	}

	// Derived figures: where a family's value is a ratio, the
	// ratio is what gets scored. Repair per second replaces
	// the raw amount percentile in the weighted sum below.
	derivedPctByAttr := map[int64]float64{}
	derivedHasPrimary := false
	if ds, amountAttr := abyssalDerivedStatsList(in); len(ds) > 0 {
		out.Derived = ds
		if amountAttr > 0 {
			derivedPctByAttr[amountAttr] = ds[0].Percentile
			derivedHasPrimary = true
		}
	}

	if len(in.Weights) == 0 {
		return out
	}
	weightBy := make(map[int64]db.AbyssalFamilyWeight, len(in.Weights))
	maxPrimary := 0.0
	for _, w := range in.Weights {
		weightBy[w.AttributeID] = w
		if !w.PenaltyOnly && w.Weight > maxPrimary {
			maxPrimary = w.Weight
		}
	}

	var sumW, sumWV float64
	var penaltyDrag, deficitSum float64
	type capCand struct {
		pct  float64
		attr int64
	}
	var primaries []capCand
	var fitBricks []int64
	for i := range out.Attrs {
		a := &out.Attrs[i]
		w, ok := weightBy[a.AttributeID]
		if !ok {
			continue
		}
		rng := in.Ranges[a.AttributeID]
		a.Weight = w.Weight
		a.PenaltyOnly = w.PenaltyOnly
		a.EffWeight = w.Weight * abyssalBandScale(rng)
		a.Scored = true
		a.Primary = !w.PenaltyOnly && w.Weight >= maxPrimary && maxPrimary > 0
		pct := a.Percentile
		if dp, ok := derivedPctByAttr[a.AttributeID]; ok {
			pct = dp // the ratio speaks for the amount attribute
		}
		if w.PenaltyOnly {
			// The percentile of the unmutated value in this
			// band: rolls at or better than it cost nothing.
			basePctAdj := abyssalBasePercentile(rng, highGood[a.AttributeID])
			deficit := basePctAdj - pct
			if deficit < 0 {
				deficit = 0
			}
			deficitSum += deficit
			penaltyDrag += a.EffWeight * deficit
			if pct < abyssalFitBrickPct {
				fitBricks = append(fitBricks, a.AttributeID)
			}
			continue
		}
		sumW += a.EffWeight
		sumWV += a.EffWeight * pct
		if a.Primary {
			primaries = append(primaries, capCand{pct: pct, attr: a.AttributeID})
		}
	}
	if sumW <= 0 {
		return out // the family scores nothing this item rolled
	}
	out.HasScore = true
	score := sumWV / sumW
	// Penalty drag, normalized against every scored weight
	// (penalties included), so a fitting brick visibly dents
	// even a perfect roll set.
	totalW := sumW
	for i := range out.Attrs {
		if out.Attrs[i].Scored && out.Attrs[i].PenaltyOnly {
			totalW += out.Attrs[i].EffWeight
		}
	}
	if totalW > 0 {
		score -= penaltyDrag / totalW
	}

	// Gates. The lowest binding cap wins and names itself.
	capVal := math.Inf(1)
	capKind := ""
	var capAttr int64
	for _, p := range primaries {
		if c := abyssalCapFloor + (1-abyssalCapFloor)*p.pct; c < capVal {
			capVal, capKind, capAttr = c, "primary", p.attr
		}
	}
	if len(fitBricks) > 0 && abyssalFitCap < capVal {
		capVal, capKind, capAttr = abyssalFitCap, "fitting", fitBricks[0]
	}
	if deficitSum > abyssalComboDeficit && abyssalComboCap < capVal {
		capVal, capKind = abyssalComboCap, "fitting"
		capAttr = 0
		for i := range out.Attrs {
			if out.Attrs[i].Scored && out.Attrs[i].PenaltyOnly {
				capAttr = out.Attrs[i].AttributeID // the first fitting contributor
				break
			}
		}
	}
	if capVal < score {
		score = capVal
		out.CapKind, out.CapAttributeID = capKind, capAttr
	}
	out.Score = clamp01Abyssal(score)
	if derivedHasPrimary && len(out.Derived) > 0 {
		out.PrimaryAbs = out.Derived[0].Value
	} else {
		bestW := 0.0
		for i := range out.Attrs {
			a := &out.Attrs[i]
			if a.Scored && a.Primary && a.EffWeight > bestW {
				bestW = a.EffWeight
				out.PrimaryAbs = in.Rolls[a.AttributeID]
			}
		}
	}

	// Recreation survival: joint probability that one fresh roll matches
	// or beats this profile across scored attributes, weighted relative
	// to the primary attribute (non-penalty stats up to 1.0, fitting
	// penalties at 0.25x so strong multi-stat rolls scale realistically).
	maxPrimaryEff := 0.0
	for i := range out.Attrs {
		a := &out.Attrs[i]
		if a.Scored && !a.PenaltyOnly && a.EffWeight > maxPrimaryEff {
			maxPrimaryEff = a.EffWeight
		}
	}
	logP := 0.0
	if maxPrimaryEff > 0 {
		for i := range out.Attrs {
			a := &out.Attrs[i]
			if !a.Scored {
				continue
			}
			pct := a.Percentile
			if dp, ok := derivedPctByAttr[a.AttributeID]; ok {
				pct = dp
			}
			survive := 1 - pct
			if survive < 0.005 {
				survive = 0.005
			}
			exp := math.Min(1.0, a.EffWeight/maxPrimaryEff)
			if a.PenaltyOnly {
				exp *= 0.25
			}
			logP += exp * math.Log(survive)
		}
	}
	if logP < 0 {
		out.Attempts = math.Exp(-logP)
		if out.Attempts > 100000 {
			out.Attempts = 100000
		}
		if out.Attempts < 1 {
			out.Attempts = 1
		}
	}
	return out
}

// abyssalBasePercentile is the direction-adjusted percentile
// of the unmutated value (multiplier exactly 1) in a band:
// the neutral point fitting deficits are measured from.
func abyssalBasePercentile(r abyssalRange, highGood bool) float64 {
	span := r.MaxMult - r.MinMult
	if span <= 0 {
		return 0.5
	}
	pos := clamp01Abyssal((1 - r.MinMult) / span)
	if !highGood {
		pos = 1 - pos
	}
	return pos
}

// The derived-stat families: value is amount per second, not
// amount per cycle. Amount attribute 84 (armor) or 68
// (shield), cycle attribute 73 (duration, milliseconds).
var abyssalDerivedFamilies = map[string]int64{
	"armor_repair_unit":        84,
	"ancillary_armor_repairer": 84,
	"remote_armor_repairer":    84,
	"shield_booster":           68,
	"ancillary_shield_booster": 68,
}

const abyssalDurationAttr = 73

// abyssalDerivedStat computes the family's ratio figure for
// an item: its value, and its percentile between the worst
// ratio the mutaplasmid could produce (least amount, longest
// cycle) and the best (most amount, shortest cycle).
func abyssalDerivedStat(in abyssalScoringInputs) (abyssalDerived, int64, bool) {
	amountAttr, ok := abyssalDerivedFamilies[in.Family]
	if !ok {
		return abyssalDerived{}, 0, false
	}
	amount, okA := in.Rolls[amountAttr]
	dur, okD := in.Rolls[abyssalDurationAttr]
	baseA, okBA := in.Base[amountAttr]
	baseD, okBD := in.Base[abyssalDurationAttr]
	rngA, okRA := in.Ranges[amountAttr]
	rngD, okRD := in.Ranges[abyssalDurationAttr]
	if !okA || !okD || !okBA || !okBD || !okRA || !okRD || baseA == 0 || baseD == 0 || dur <= 0 {
		return abyssalDerived{}, 0, false
	}
	perSec := func(amount, durMs float64) float64 { return amount / (durMs / 1000) }
	value := perSec(amount, dur)
	worst := perSec(baseA*rngA.MinMult, baseD*rngD.MaxMult)
	best := perSec(baseA*rngA.MaxMult, baseD*rngD.MinMult)
	if best <= worst {
		return abyssalDerived{}, 0, false
	}
	label := "Repair per second"
	if amountAttr == 68 {
		label = "Shield boost per second"
	}
	return abyssalDerived{
		Key:        "per_second",
		Label:      label,
		Value:      value,
		Percentile: clamp01Abyssal((value - worst) / (best - worst)),
	}, amountAttr, true
}

// abyssalDerivedStatsList computes all player-useful derived stats for
// UI display, search, and sort. The primary repair/boost per-second
// figure (when applicable) stays first so existing scoring behavior is
// preserved; propulsion speed_per_sig is included here for display and
// search only (never as a model feature).
func abyssalDerivedStatsList(in abyssalScoringInputs) ([]abyssalDerived, int64) {
	var out []abyssalDerived
	var amountAttr int64
	if d, aID, ok := abyssalDerivedStat(in); ok {
		out = append(out, d)
		amountAttr = aID
	}
	eff := func(id int64) (float64, bool) {
		if v, ok := in.Rolls[id]; ok {
			return v, true
		}
		if v, ok := in.Base[id]; ok {
			return v, true
		}
		return 0, false
	}
	bounds := func(id int64, highIsGood bool) (worst, best float64, ok bool) {
		b, okB := in.Base[id]
		if !okB {
			return 0, 0, false
		}
		r, okR := in.Ranges[id]
		if !okR {
			return b, b, true
		}
		lo, hi := b*r.MinMult, b*r.MaxMult
		if lo > hi {
			lo, hi = hi, lo
		}
		if highIsGood {
			return lo, hi, true
		}
		return hi, lo, true
	}
	addRatio := func(key, label string, val, worst, best float64) {
		if val <= 0 || math.IsNaN(val) || math.IsInf(val, 0) {
			return
		}
		pct := -1.0
		if best > worst {
			pct = clamp01Abyssal((val - worst) / (best - worst))
		}
		out = append(out, abyssalDerived{
			Key:        key,
			Label:      label,
			Value:      val,
			Percentile: pct,
		})
	}
	switch in.Family {
	case "shield_booster", "ancillary_shield_booster":
		amt, okA := eff(68)
		dur, okD := eff(73)
		capN, okC := eff(6)
		pg, okP := eff(30)
		wA, bA, okBA := bounds(68, true)
		wD, bD, okBD := bounds(73, false)
		wC, bC, okBC := bounds(6, false)
		wP, bP, okBP := bounds(30, false)
		if okA && okC && capN > 0 {
			w, b := 0.0, 0.0
			if okBA && okBC && wC > 0 && bC > 0 {
				w, b = wA/wC, bA/bC
			}
			addRatio("per_gj", "Shield boost per GJ", amt/capN, w, b)
		}
		if okA && okC && okD && capN > 0 && dur > 0 {
			val := (amt / capN) / (dur / 1000.0)
			w, b := 0.0, 0.0
			if okBA && okBC && okBD && wC > 0 && bC > 0 && wD > 0 && bD > 0 {
				w = (wA / wC) / (wD / 1000.0)
				b = (bA / bC) / (bD / 1000.0)
			}
			addRatio("per_gj_per_sec", "Shield boost/s per GJ", val, w, b)
		}
		if okA && okD && okP && dur > 0 && pg > 0 {
			val := (amt / (dur / 1000.0)) / pg
			w, b := 0.0, 0.0
			if okBA && okBD && okBP && wD > 0 && bD > 0 && wP > 0 && bP > 0 {
				w = (wA / (wD / 1000.0)) / wP
				b = (bA / (bD / 1000.0)) / bP
			}
			addRatio("output_per_pg", "Boost/s per PG", val, w, b)
		}
	case "armor_repair_unit", "ancillary_armor_repairer", "remote_armor_repairer":
		amt, okA := eff(84)
		dur, okD := eff(73)
		capN, okC := eff(6)
		pg, okP := eff(30)
		wA, bA, okBA := bounds(84, true)
		wD, bD, okBD := bounds(73, false)
		wC, bC, okBC := bounds(6, false)
		wP, bP, okBP := bounds(30, false)
		if okA && okC && capN > 0 {
			w, b := 0.0, 0.0
			if okBA && okBC && wC > 0 && bC > 0 {
				w, b = wA/wC, bA/bC
			}
			addRatio("per_gj", "Armor repair per GJ", amt/capN, w, b)
		}
		if okA && okC && okD && capN > 0 && dur > 0 {
			val := (amt / capN) / (dur / 1000.0)
			w, b := 0.0, 0.0
			if okBA && okBC && okBD && wC > 0 && bC > 0 && wD > 0 && bD > 0 {
				w = (wA / wC) / (wD / 1000.0)
				b = (bA / bC) / (bD / 1000.0)
			}
			addRatio("per_gj_per_sec", "Armor repair/s per GJ", val, w, b)
		}
		if okA && okD && okP && dur > 0 && pg > 0 {
			val := (amt / (dur / 1000.0)) / pg
			w, b := 0.0, 0.0
			if okBA && okBD && okBP && wD > 0 && bD > 0 && wP > 0 && bP > 0 {
				w = (wA / (wD / 1000.0)) / wP
				b = (bA / (bD / 1000.0)) / bP
			}
			addRatio("output_per_pg", "Repair/s per PG", val, w, b)
		}
	case "capacitor_battery":
		capBonus, okC := eff(67)
		neutRes, _ := eff(2267)
		pg, okP := eff(30)
		cpu, okCPU := eff(50)
		if okC && capBonus > 0 {
			val := capBonus / math.Max(0.05, 1.0+neutRes/100.0)
			wC, bC, okBC := bounds(67, true)
			wN, bN, okBN := bounds(2267, false) // negative: more negative is better
			w, b := 0.0, 0.0
			if okBC && okBN {
				w = wC / math.Max(0.05, 1.0+wN/100.0)
				b = bC / math.Max(0.05, 1.0+bN/100.0)
			}
			addRatio("eff_cap_vs_neut", "Effective cap vs neut", val, w, b)
			if okP && pg > 0 {
				wP, bP, okBP := bounds(30, false)
				wp, bp := 0.0, 0.0
				if okBC && okBP && wP > 0 && bP > 0 {
					wp, bp = wC/wP, bC/bP
				}
				addRatio("output_per_pg", "Cap per PG", capBonus/pg, wp, bp)
			}
			if okCPU && cpu > 0 {
				wU, bU, okBU := bounds(50, false)
				wu, bu := 0.0, 0.0
				if okBC && okBU && wU > 0 && bU > 0 {
					wu, bu = wC/wU, bC/bU
				}
				addRatio("output_per_cpu", "Cap per CPU", capBonus/cpu, wu, bu)
			}
		}
	case "armor_plate":
		hp, okH := eff(1159)
		pg, okP := eff(30)
		if okH && okP && hp > 0 && pg > 0 {
			wH, bH, okBH := bounds(1159, true)
			wP, bP, okBP := bounds(30, false)
			w, b := 0.0, 0.0
			if okBH && okBP && wP > 0 && bP > 0 {
				w, b = wH/wP, bH/bP
			}
			addRatio("output_per_pg", "Armor HP per PG", hp/pg, w, b)
		}
	case "damage_control":
		cpu, okU := eff(50)
		invWith := func(fn func(int64) float64, a, b, c, d int64) float64 {
			s := fn(a) + fn(b) + fn(c) + fn(d)
			if s > 0.05 {
				return 4.0 / s
			}
			return 0
		}
		effVal := func(id int64) float64 { v, _ := eff(id); return v }
		worstVal := func(id int64) float64 {
			w, _, ok := bounds(id, false)
			if ok {
				return w
			}
			return effVal(id)
		}
		bestVal := func(id int64) float64 {
			_, b, ok := bounds(id, false)
			if ok {
				return b
			}
			return effVal(id)
		}
		tot := invWith(effVal, 974, 975, 976, 977) + invWith(effVal, 267, 268, 269, 270) + invWith(effVal, 271, 272, 273, 274)
		if okU && cpu > 0 && tot > 0 {
			wU, bU, okBU := bounds(50, false)
			w, b := 0.0, 0.0
			if okBU && wU > 0 && bU > 0 {
				wTot := invWith(worstVal, 974, 975, 976, 977) + invWith(worstVal, 267, 268, 269, 270) + invWith(worstVal, 271, 272, 273, 274)
				bTot := invWith(bestVal, 974, 975, 976, 977) + invWith(bestVal, 267, 268, 269, 270) + invWith(bestVal, 271, 272, 273, 274)
				w, b = wTot/wU, bTot/bU
			}
			addRatio("output_per_cpu", "Resist factor per CPU", tot/cpu, w, b)
		}
	case "drone_damage_modules":
		dmg, okD := eff(1255)
		cpu, okU := eff(50)
		if okD && okU && dmg > 0 && cpu > 0 {
			wD, bD, okBD := bounds(1255, true)
			wU, bU, okBU := bounds(50, false)
			w, b := 0.0, 0.0
			if okBD && okBU && wU > 0 && bU > 0 {
				w, b = wD/wU, bD/bU
			}
			addRatio("output_per_cpu", "Drone dmg per CPU", dmg/cpu, w, b)
		}
	case "heat_sink", "magnetic_field_stabilizer", "gyrostabilizer", "entropic_radiation_sink", "vorton_projector_upgrade", "ballistic_control_system":
		dmgAttr := int64(64)
		if in.Family == "ballistic_control_system" {
			dmgAttr = 213
		}
		dmg, okD := eff(dmgAttr)
		rof, okR := eff(204)
		cpu, okU := eff(50)
		if okD && okR && dmg > 0 && rof > 0 {
			mult := dmg / rof
			wD, bD, okBD := bounds(dmgAttr, true)
			wR, bR, okBR := bounds(204, false)
			w, b := 0.0, 0.0
			if okBD && okBR && wR > 0 && bR > 0 {
				w, b = wD/wR, bD/bR
			}
			addRatio("dps_mult", "DPS multiplier", mult, w, b)
			if okU && cpu > 0 {
				wU, bU, okBU := bounds(50, false)
				if in.Family == "heat_sink" || in.Family == "magnetic_field_stabilizer" {
					gain := math.Max(0, mult-1.0)
					wc, bc := 0.0, 0.0
					if okBU && w > 0 && b > 0 && wU > 0 && bU > 0 {
						wc, bc = math.Max(0, w-1.0)/wU, math.Max(0, b-1.0)/bU
					}
					addRatio("output_per_cpu", "DPS gain per CPU", gain/cpu, wc, bc)
				} else {
					wc, bc := 0.0, 0.0
					if okBU && w > 0 && b > 0 && wU > 0 && bU > 0 {
						wc, bc = w/wU, b/bU
					}
					addRatio("output_per_cpu", "DPS mult per CPU", mult/cpu, wc, bc)
				}
			}
		}
	case "energy_nosferatu":
		amt, okA := eff(90)
		dur, okD := eff(73)
		if okA && okD && amt > 0 && dur > 0 {
			wA, bA, okBA := bounds(90, true)
			wD, bD, okBD := bounds(73, false)
			w, b := 0.0, 0.0
			if okBA && okBD && wD > 0 && bD > 0 {
				w = wA / (wD / 1000.0)
				b = bA / (bD / 1000.0)
			}
			addRatio("per_second", "Nosferatu drain/s", amt/(dur/1000.0), w, b)
		}
	case "energy_neutralizer":
		amt, okA := eff(97)
		dur, okD := eff(73)
		rng, okR := eff(54)
		if okA && okD && okR && amt > 0 && dur > 0 && rng > 0 {
			perSec := amt / (dur / 1000.0)
			wA, bA, okBA := bounds(97, true)
			wD, bD, okBD := bounds(73, false)
			wR, bR, okBR := bounds(54, true)
			w, b := 0.0, 0.0
			if okBA && okBD && okBR && wD > 0 && bD > 0 {
				w = (wA / (wD / 1000.0)) * wR
				b = (bA / (bD / 1000.0)) * bR
			}
			addRatio("neut_amt_x_range", "Neut/s x range", perSec*rng, w, b)
		}
	case "stasis_web":
		wv, okW := eff(20)
		rng, okR := eff(54)
		if okW && okR && rng > 0 {
			sr := 1.0 / math.Max(0.05, 1.0-math.Abs(wv)/100.0)
			wS, bS, okBS := bounds(20, false) // negative speedFactor: more negative is better
			wR, bR, okBR := bounds(54, true)
			w, b := 0.0, 0.0
			if okBS && okBR {
				w = (1.0 / math.Max(0.05, 1.0-math.Abs(wS)/100.0)) * wR
				b = (1.0 / math.Max(0.05, 1.0-math.Abs(bS)/100.0)) * bR
			}
			addRatio("web_control_index", "Web control index", sr*rng, w, b)
		}
	case "siege_module":
		amtB, okA := eff(2347)
		durB, okD := eff(2346)
		if okA && okD {
			val := (1.0 + amtB/100.0) / math.Max(0.05, 1.0+durB/100.0)
			wA, bA, okBA := bounds(2347, true)
			wD, bD, okBD := bounds(2346, false) // negative: more negative is better
			w, b := 0.0, 0.0
			if okBA && okBD {
				w = (1.0 + wA/100.0) / math.Max(0.05, 1.0+wD/100.0)
				b = (1.0 + bA/100.0) / math.Max(0.05, 1.0+bD/100.0)
			}
			addRatio("siege_rep_bonus_mult", "Siege rep bonus mult", val, w, b)
		}
	case "smart_bomb":
		em, _ := eff(114)
		ex, _ := eff(116)
		ki, _ := eff(117)
		th, _ := eff(118)
		capN, okC := eff(6)
		tot := math.Max(0, em) + math.Max(0, ex) + math.Max(0, ki) + math.Max(0, th)
		if okC && tot > 0 && capN > 0 {
			wC, bC, okBC := bounds(6, false)
			w, b := 0.0, 0.0
			if okBC && wC > 0 && bC > 0 {
				var wTot, bTot float64
				for _, id := range []int64{114, 116, 117, 118} {
					if v, ok := eff(id); ok && v > 0 {
						wd, bd, okBD := bounds(id, true)
						if okBD {
							wTot += math.Max(0, wd)
							bTot += math.Max(0, bd)
						} else {
							wTot += v
							bTot += v
						}
					}
				}
				w, b = wTot/wC, bTot/bC
			}
			addRatio("smartbomb_dmg_per_gj", "Smartbomb dmg per GJ", tot/capN, w, b)
		}
	case "propulsion_module":
		// Display, search, and sort only (not a model feature).
		spd, okS := eff(20)
		sig, okSig := eff(554)
		if okS && okSig && spd > 0 && sig > 0 {
			wS, bS, okBS := bounds(20, true)
			wSig, bSig, okBSig := bounds(554, false)
			w, b := 0.0, 0.0
			if okBS && okBSig && wSig > 0 && bSig > 0 {
				w, b = wS/wSig, bS/bSig
			}
			addRatio("speed_per_sig", "Speed bonus per sig", spd/sig, w, b)
		}
	}
	return out, amountAttr
}

// ---------------------------------------------------------------------
// The estimate: corpus bands first, the score curve behind
// them, recreation stored alongside as a cross-check.
// ---------------------------------------------------------------------

// abyssalComp is one corpus comparable: a scored item of the
// family, its attributed ask, its source module price (for the
// curve correction), its uncalibrated ladder figure (for the
// market calibration), and its prior weight. The item being
// estimated is never among its own comps: callers exclude it.
type abyssalComp struct {
	ItemID        int64
	TypeID        int64
	SourceTypeID  int64
	IssuerID      int64
	Score         float64
	Ask           float64
	SourceTypical float64
	// LadderValue is the comp's own uncalibrated ladder figure
	// from its last scoring; 0 when it has none.
	LadderValue float64
	// DynamicsWeight is the comp's prior say for the legacy bounded
	// factor: exit dynamics, recency, attribution and 1/sqrt(n) seller share.
	DynamicsWeight float64
	// RawWeight is the pre-seller-normalization sighting weight for
	// xgoboost (which applies wall collapse, 15% seller cap, and n_eff scaling).
	RawWeight  float64
	PrimaryAbs float64
	// For the learned model: the comp's rolls and the mutaplasmid that
	// made them, when it was first listed, sale status, and censoring.
	Rolls         json.RawMessage
	MutatorTypeID int64
	FirstSeen     time.Time
	Sold          bool
	Censored      bool
	CensFrac      float64
}

// abyssalRung is one ordinary module on an item's ladder: its
// type, our price for it, and its performance index measured
// exactly as the item's is (abyssalLadderIndex, against the
// item's own source base and mutaplasmid bands).
type abyssalRung struct {
	TypeID int64
	Price  float64
	Index  float64
}

// abyssalEstimateInput is the estimator's whole world.
type abyssalEstimateInput struct {
	Score         float64
	SourceTypical float64 // the item's own source module price; 0 = none
	SourceTypeID  int64
	PrimaryAbs    float64
	// Index is the item's ladder index; HasIndex is false when
	// the family scores nothing the item rolled.
	Index    float64
	HasIndex bool
	Rungs    []abyssalRung // priced, same size class
	// Recreation is the expected cost to roll another at
	// least this good; 0 when unknown. It caps the figure.
	Recreation float64
	Comps      []abyssalComp // same family, the item itself excluded
	// Learned is the legacy learned multiplier over the ladder; 0 when unused.
	Learned float64
	// DirectEst, DirectLow, DirectHigh carry a direct price prediction
	// and calibrated conformal interval from xgoboost when its model
	// passed the forward holdout gate (DirectEst > 0).
	DirectEst  float64
	DirectLow  float64
	DirectHigh float64
	// ErrFloor is the family's measured out-of-sample median
	// log error for whichever adjustment applies (0: none yet).
	// The range is never narrower than it.
	ErrFloor float64
}

// abyssalEstimate is one stored estimate.
type abyssalEstimate struct {
	OK    bool
	Value float64
	Low   float64
	High  float64
	// Basis: "ladder", "curve" or "prior". Scope, for the
	// ladder: "between" two rungs, "above" the top rung,
	// "below" the bottom one, or "single" (one priced rung).
	Basis       string
	Scope       string
	Comps       int // ladder: priced rungs; curve: listings
	PremiumMult float64
	LadderValue float64 // the uncalibrated ladder figure
	LadderLo    int64   // the rung just below (0: none)
	LadderHi    int64   // the rung just above (0: none)
	Calib       float64 // the multiplier applied to the ladder figure
	// MarketBasis names that multiplier: "factor" (the bounded
	// per-family factor) or "learned" (the learned correction).
	MarketBasis string
}

type weightedValue struct {
	v float64
	w float64
}

// abyssalWeightedQuantile: the value at cumulative weight
// fraction q of the weight-sorted values.
func abyssalWeightedQuantile(vals []weightedValue, q float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := append([]weightedValue(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].v < sorted[j].v })
	total := 0.0
	for _, x := range sorted {
		total += x.w
	}
	if total <= 0 {
		return sorted[len(sorted)/2].v
	}
	target := q * total
	cum := 0.0
	for _, x := range sorted {
		cum += x.w
		if cum >= target {
			return x.v
		}
	}
	return sorted[len(sorted)-1].v
}

// ---------------------------------------------------------------------
// The ladder. An abyssal module is priced as an item, not by
// what other abyssals were listed for: every family has a
// ladder of ordinary modules (Tech II, faction, deadspace,
// officer -- the same SDE group as the source module, the same
// size class), whose stats are fixed game data and whose prices
// come from markets far deeper than abyssal contracts. The item
// and every rung are placed on one performance index -- the
// family's weighted roll positions, measured against the item's
// own source base and mutaplasmid bands, unclamped so a rung
// beyond the band still ranks above one inside it -- and the
// item is priced between the rungs it falls between, in log
// space (rung prices made non-decreasing in index first, so a
// better module never prices lower). The ladder is closed from
// above by the perfect roll -- every stat at its band's good end,
// priced at what making one would cost (abyssalPerfectRung) -- so
// an item past the top ordinary rung prices between it and the
// perfect roll; with no priced perfect roll, the top rung is the
// price. Below the bottom rung the first step extends, to at most
// a tenth of that rung.
// Because the item and the rungs are measured against the same
// base, where the item falls between two rungs is a fact of its
// absolute stats: identical stats from a different source
// module land in the same place.
//
// Recreation cost (rolling another at least this good, at base
// module and mutaplasmid prices) caps the figure: nobody needs
// to pay more than making one. Contract listings never set the
// figure; cleaned of bundles, exchanges, stale and one-seller
// floods, they nudge one bounded per-family factor, learned
// slowly (abyssalMarketCalibration).
//
// The range is the ladder's own uncertainty where the item sits
// -- tight next to a rung, widest midway across a big price gap,
// wider still past the ends -- plus the calibration's.
// ---------------------------------------------------------------------

const (
	abyssalCalibMin     = 0.8  // the market factor's floor
	abyssalCalibMax     = 1.25 // and its ceiling
	abyssalCalibPrior   = 20.0 // effective listings the factor needs to move halfway
	abyssalRungRatioMin = 0.55 // size class: a rung's primary figure against the source base's
	abyssalRungRatioMax = 1.8
	abyssalQuartileZ    = 0.6745
	// abyssalLadderStep is the log-price step per index unit
	// used below the bottom rung when the ladder has a single
	// rung: about the curve's own steepness at mid-range. A
	// fitted end step is held within [0.25x, 4x] of it, so two
	// rungs at nearly the same index cannot make a vertical one.
	abyssalLadderStep = 2.0
	// abyssalBelowMaxDrop: below the bottom rung the price falls
	// at most to a tenth of that rung's (log 10).
	abyssalBelowMaxDrop = 2.302585092994046
	// abyssalAboveSD is the log uncertainty of an item past the
	// top rung, which prices at that rung: it is at least that
	// good, and how much better the ladder cannot say.
	abyssalAboveSD = 0.25
	// abyssalLadderSaneMax bounds a stored ladder figure the
	// corpus will read: nothing the game trades comes near it,
	// so a figure past it is a pre-clamp extrapolation awaiting
	// its rescore, and reads as missing.
	abyssalLadderSaneMax = 1e13
)

// abyssalLadderIndex is the performance index of a set of
// attribute values (an item's rolls, or a rung's base stats)
// against the item's source base and mutaplasmid bands: the
// scorer's weighted positions and fitting drag, unclamped and
// without caps. ok is false when the family scores none of the
// attributes present.
func abyssalLadderIndex(in abyssalScoringInputs, vals map[int64]float64) (float64, bool) {
	if len(in.Weights) == 0 {
		return 0, false
	}
	pos := func(id int64, v float64) (float64, bool) {
		rng, ok := in.Ranges[id]
		if !ok {
			return 0, false
		}
		base := in.Base[id]
		span := rng.MaxMult - rng.MinMult
		if base == 0 || span <= 0 {
			return 0, false
		}
		p := (v/base - rng.MinMult) / span
		hg := true
		if h, ok := in.HighGood[id]; ok {
			hg = h
		}
		if !hg {
			p = 1 - p
		}
		return p, true
	}
	// The derived families score amount per second, not amount.
	derived := map[int64]float64{}
	if amountAttr, ok := abyssalDerivedFamilies[in.Family]; ok {
		amount, okA := vals[amountAttr]
		dur, okD := vals[abyssalDurationAttr]
		baseA, baseD := in.Base[amountAttr], in.Base[abyssalDurationAttr]
		rngA, okRA := in.Ranges[amountAttr]
		rngD, okRD := in.Ranges[abyssalDurationAttr]
		if okA && okD && okRA && okRD && baseA != 0 && baseD != 0 && dur > 0 {
			perSec := func(a, d float64) float64 { return a / (d / 1000) }
			worst := perSec(baseA*rngA.MinMult, baseD*rngD.MaxMult)
			best := perSec(baseA*rngA.MaxMult, baseD*rngD.MinMult)
			if best > worst {
				derived[amountAttr] = (perSec(amount, dur) - worst) / (best - worst)
			}
		}
	}
	var sumW, sumWV, drag, penW float64
	for _, w := range in.Weights {
		v, ok := vals[w.AttributeID]
		if !ok {
			continue
		}
		p, ok := pos(w.AttributeID, v)
		if !ok {
			continue
		}
		if dp, ok := derived[w.AttributeID]; ok {
			p = dp
		}
		rng := in.Ranges[w.AttributeID]
		ew := w.Weight * abyssalBandScale(rng)
		if w.PenaltyOnly {
			hg := true
			if h, ok := in.HighGood[w.AttributeID]; ok {
				hg = h
			}
			if d := abyssalBasePercentile(rng, hg) - p; d > 0 {
				drag += ew * d
			}
			penW += ew
			continue
		}
		sumW += ew
		sumWV += ew * p
	}
	if sumW <= 0 {
		return 0, false
	}
	return sumWV/sumW - drag/(sumW+penW), true
}

// abyssalPrimaryFigure is the size-class figure of a set of
// values: amount per second for the derived families, else the
// family's highest-weight primary attribute. 0 when absent.
func abyssalPrimaryFigure(in abyssalScoringInputs, vals map[int64]float64) float64 {
	if amountAttr, ok := abyssalDerivedFamilies[in.Family]; ok {
		a, d := vals[amountAttr], vals[abyssalDurationAttr]
		if a > 0 && d > 0 {
			return a / (d / 1000)
		}
		return 0
	}
	best, bestW := 0.0, 0.0
	for _, w := range in.Weights {
		if w.PenaltyOnly || w.Weight <= bestW {
			continue
		}
		if v, ok := vals[w.AttributeID]; ok && v != 0 {
			best, bestW = math.Abs(v), w.Weight
		}
	}
	return best
}

// abyssalRolledWeights is a family's weights cut to the
// attributes one mutaplasmid moves. A family's weights cover
// every class in its SDE group (an afterburner shares
// propulsion's MWD signature weight, each smart bomb class rolls
// one damage type of four), and a weight its mutaplasmid never
// rolls must not choose the primary stat or the size figure.
func abyssalRolledWeights(weights []db.AbyssalFamilyWeight, ranges map[int64]abyssalRange) []db.AbyssalFamilyWeight {
	out := make([]db.AbyssalFamilyWeight, 0, len(weights))
	for _, w := range weights {
		if _, ok := ranges[w.AttributeID]; ok {
			out = append(out, w)
		}
	}
	return out
}

// abyssalDroneBandwidthAttr is droneBandwidthUsed: a drone's size
// class itself (light 5, medium 10, heavy 25, ...).
const abyssalDroneBandwidthAttr = 1272

// abyssalSameSize reports whether a rung belongs to the item's
// size class. Drones size by bandwidth (1272); propulsion modules
// separate MWD vs AB by signatureRadiusBonus (554) and size by
// massAddition (796); modules with significant powergrid (30) also
// check PG ratio so different size classes sharing a percentage primary
// (like 5MN..50000MN MWDs at 500% speedFactor) never contaminate ladders.
func abyssalSameSize(in abyssalScoringInputs, rung map[int64]float64) bool {
	if bw, ok := in.Base[abyssalDroneBandwidthAttr]; ok && bw > 0 {
		return rung[abyssalDroneBandwidthAttr] == bw
	}
	// Separate MWD (has signatureRadiusBonus > 0) from AB (no sig bloom).
	if (in.Base[554] > 0) != (rung[554] > 0) {
		return false
	}
	// Propulsion modules & plates scale massAddition (796) by ~10x per size tier.
	if mSrc, mRung := in.Base[796], rung[796]; mSrc > 0 && mRung > 0 {
		mr := mRung / mSrc
		if mr < 0.4 || mr > 2.5 {
			return false
		}
	}
	// Powergrid (30) cleanly separates Small/Medium/Large/Capital modules.
	if pgSrc, pgRung := in.Base[30], rung[30]; pgSrc >= 5 && pgRung >= 5 {
		pr := pgRung / pgSrc
		if pr < 0.25 || pr > 4.0 {
			return false
		}
	}
	src := abyssalPrimaryFigure(in, in.Base)
	r := abyssalPrimaryFigure(in, rung)
	if src <= 0 || r <= 0 {
		return false
	}
	ratio := r / src
	return ratio >= abyssalRungRatioMin && ratio <= abyssalRungRatioMax
}

// abyssalLadderPrice prices an index on a ladder: the log price
// and its log-space uncertainty, the rungs either side, and
// where the index fell. ok is false with no priced rung.
func abyssalLadderPrice(index float64, rungs []abyssalRung) (logV, sd float64, lo, hi int64, scope string, ok bool) {
	rs := make([]abyssalRung, 0, len(rungs))
	for _, r := range rungs {
		if r.Price > 0 {
			rs = append(rs, r)
		}
	}
	if len(rs) == 0 {
		return 0, 0, 0, 0, "", false
	}
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].Index != rs[j].Index {
			return rs[i].Index < rs[j].Index
		}
		return rs[i].Price < rs[j].Price
	})
	// A better module never prices lower: pool adjacent
	// violators over log price in index order.
	logs := make([]float64, len(rs))
	ones := make([]float64, len(rs))
	for i, r := range rs {
		logs[i], ones[i] = math.Log(r.Price), 1
	}
	mono := abyssalIsotonic(logs, ones)
	// Below the bottom rung the price falls along the end step,
	// never past abyssalBelowMaxDrop. Above the top rung it does
	// not climb at all: with nothing above to interpolate toward,
	// the top rung is the price (recreation cost and the learned
	// correction are what can still lift it).
	drop := func(step, d float64) float64 { return math.Min(step*d, abyssalBelowMaxDrop) }
	if len(rs) == 1 {
		d := index - rs[0].Index
		if d >= 0 {
			return mono[0], 0.3, rs[0].TypeID, 0, "single", true
		}
		dr := drop(abyssalLadderStep, -d)
		return mono[0] - dr, 0.3 + 0.5*dr, 0, rs[0].TypeID, "single", true
	}
	stepAt := func(i, j int) float64 {
		di := rs[j].Index - rs[i].Index
		if di <= 1e-9 {
			return abyssalLadderStep
		}
		s := (mono[j] - mono[i]) / di
		// A flat end still climbs; near-equal indices never
		// make a vertical one.
		return math.Min(math.Max(s, 0.25*abyssalLadderStep), 4*abyssalLadderStep)
	}
	last := len(rs) - 1
	switch {
	case index <= rs[0].Index:
		dr := drop(stepAt(0, 1), rs[0].Index-index)
		return mono[0] - dr, 0.12 + 0.6*dr, 0, rs[0].TypeID, "below", true
	case index >= rs[last].Index:
		return mono[last], abyssalAboveSD, rs[last].TypeID, 0, "above", true
	}
	for i := 1; i <= last; i++ {
		if index <= rs[i].Index {
			a, b := i-1, i
			span := rs[b].Index - rs[a].Index
			f := 0.0
			if span > 1e-9 {
				f = (index - rs[a].Index) / span
			}
			logV = mono[a] + (mono[b]-mono[a])*f
			gap := mono[b] - mono[a]
			// Tight beside a rung, widest midway across a gap.
			sd = 0.08 + 0.5*gap*2*math.Min(f, 1-f)
			return logV, sd, rs[a].TypeID, rs[b].TypeID, "between", true
		}
	}
	return mono[last], abyssalAboveSD, rs[last].TypeID, 0, "above", true
}

// abyssalSaneLadder reads a stored ladder figure for the corpus:
// a non-finite or runaway one (stored before the top-rung clamp,
// and rewritten by its next rescore) is missing, 0, so neither
// the market factor nor the learned correction ever trains on it.
func abyssalSaneLadder(v sql.NullFloat64) float64 {
	if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) ||
		v.Float64 <= 0 || v.Float64 > abyssalLadderSaneMax {
		return 0
	}
	return v.Float64
}

// abyssalIsotonic pools adjacent violators: the weighted
// non-decreasing sequence closest to vals.
func abyssalIsotonic(vals, weights []float64) []float64 {
	type block struct {
		v, w float64
		n    int
	}
	var st []block
	for i := range vals {
		st = append(st, block{vals[i], weights[i], 1})
		for len(st) > 1 && st[len(st)-2].v > st[len(st)-1].v {
			a, b := st[len(st)-2], st[len(st)-1]
			w := a.w + b.w
			st = append(st[:len(st)-2], block{(a.v*a.w + b.v*b.w) / w, w, a.n + b.n})
		}
	}
	out := make([]float64, 0, len(vals))
	for _, b := range st {
		for k := 0; k < b.n; k++ {
			out = append(out, b.v)
		}
	}
	return out
}

// abyssalMarketCalibration is the family's bounded market
// factor: the weighted median of clean listings' asks over their
// own ladder figures, in log space, shrunk toward no correction
// until abyssalCalibPrior effective listings have spoken, and
// clamped to [abyssalCalibMin, abyssalCalibMax]. A median cannot
// be dragged by a few bait or joke asks, and the clamp means no
// amount of listing can move a figure more than a quarter. Also
// returns the effective listings and the factor's log-space
// uncertainty.
func abyssalMarketCalibration(comps []abyssalComp) (factor, nEff, sd float64) {
	var logs []weightedValue
	for _, c := range comps {
		if c.Ask <= 0 || c.LadderValue <= 0 {
			continue
		}
		w := c.DynamicsWeight
		if w <= 0 {
			w = 1
		}
		logs = append(logs, weightedValue{v: math.Log(c.Ask / c.LadderValue), w: w})
	}
	if len(logs) == 0 {
		return 1, 0, 0.2
	}
	shrunk, nEff := abyssalShrunkLogFactor(logs)
	return math.Exp(shrunk), nEff, 0.2 / math.Sqrt(1+nEff/4)
}

// abyssalShrunkLogFactor is the factor's arithmetic over weighted
// log ratios: the weighted median, shrunk by the effective count,
// clamped to the factor's bounds. Shared with the backtest, which
// judges the learned correction against exactly this.
func abyssalShrunkLogFactor(logs []weightedValue) (logFactor, nEff float64) {
	return shrunkLogFactor(logs, abyssalCalibPrior, abyssalCalibMin, abyssalCalibMax)
}

// abyssalCurveCorrection fits the bounded per-family
// correction for the curve fallback: the weighted median ratio
// of observed asks to what the curve predicts for each comp's
// own score and source price, clamped to [0.7, 1.4]. Returns the
// correction and how many comps carried a usable ratio.
func abyssalCurveCorrection(comps []abyssalComp) (float64, int) {
	var ratios []weightedValue
	for _, c := range comps {
		if c.Ask <= 0 || c.SourceTypical <= 0 {
			continue
		}
		pred := c.SourceTypical * abyssalCurveMult(c.Score)
		if pred <= 0 {
			continue
		}
		w := c.DynamicsWeight
		if w <= 0 {
			w = 1
		}
		ratios = append(ratios, weightedValue{v: c.Ask / pred, w: w})
	}
	if len(ratios) == 0 {
		return 1, 0
	}
	corr := abyssalWeightedQuantile(ratios, 0.5)
	return math.Min(math.Max(corr, 0.7), 1.4), len(ratios)
}

// estimateAbyssal is the pure estimator. Anchors in order: the
// item's place on its family's ladder of ordinary modules, then
// the score curve over the source module's price, then the
// source price alone as a labeled prior. No anchor, no estimate.

// abyssalApplySoftRecreationCap applies a strictly monotone soft ceiling
// above recreation cost (up to 1.25x recreation) while preserving the
// model's own lower-tail spread rather than resetting low to a flat 0.75x.
func abyssalApplySoftRecreationCap(value, low, high, recreation float64) (float64, float64, float64) {
	if recreation <= 0 || value <= 0 {
		return value, low, high
	}
	origVal := value
	origRatio := 0.75
	if low > 0 && low < origVal {
		origRatio = math.Min(math.Max(low/origVal, 0.45), 0.90)
	}
	if value > recreation {
		const maxOver = 0.25
		value = recreation * (1.0 + maxOver*math.Tanh(math.Log(value/recreation)))
	}
	if high > recreation {
		high = math.Max(recreation, value)
	}
	if low >= value {
		low = value * origRatio
	}
	return value, low, high
}

func estimateAbyssal(in abyssalEstimateInput) abyssalEstimate {
	est := abyssalEstimate{PremiumMult: 1, Calib: 1, MarketBasis: "factor"}
	usable := make([]abyssalComp, 0, len(in.Comps))
	for _, c := range in.Comps {
		if c.Ask > 0 {
			usable = append(usable, c)
		}
	}

	if in.DirectEst > 0 {
		value := in.DirectEst
		low, high := in.DirectLow, in.DirectHigh
		if low <= 0 || low > value {
			low = value * 0.75
		}
		if high < value {
			high = value * 1.35
		}
		if in.Recreation > 0 {
			value, low, high = abyssalApplySoftRecreationCap(value, low, high, in.Recreation)
		}
		est.OK = true
		est.Value, est.Low, est.High = value, low, high
		est.MarketBasis = "learned"
		if in.HasIndex {
			if logV, _, lo, hi, scope, ok := abyssalLadderPrice(in.Index, in.Rungs); ok {
				ladder := math.Exp(logV)
				priced := 0
				for _, r := range in.Rungs {
					if r.Price > 0 && r.TypeID != abyssalPerfectRungID {
						priced++
					}
				}
				est.Basis, est.Scope = "ladder", scope
				est.Comps = priced
				est.LadderValue = ladder
				est.LadderLo, est.LadderHi = lo, hi
				if ladder > 0 {
					est.Calib = value / ladder
				}
				return est
			}
		}
		est.Basis, est.Scope = "learned", "type"
		est.Comps = len(usable)
		est.Calib = 1
		return est
	}

	if in.HasIndex {
		if logV, sd, lo, hi, scope, ok := abyssalLadderPrice(in.Index, in.Rungs); ok {
			factor, _, sdCal := abyssalMarketCalibration(usable)
			if in.Learned > 0 {
				// The learned correction replaces the factor; its
				// uncertainty is its measured error (the floor below).
				factor, sdCal = in.Learned, 0
				est.MarketBasis = "learned"
			}
			ladder := math.Exp(logV)
			value := ladder * factor
			total := math.Sqrt(sd*sd + sdCal*sdCal)
			// The middle half is never narrower than the median
			// error the family's backtest measured.
			half := math.Max(abyssalQuartileZ*total, in.ErrFloor)
			low, high := value*math.Exp(-half), value*math.Exp(half)
			// Nobody needs to pay more than making one.
			if in.Recreation > 0 {
				if value > in.Recreation {
					value = in.Recreation
				}
				if high > in.Recreation {
					high = math.Max(in.Recreation, value)
				}
				if low > value {
					low = value
				}
			}
			priced := 0
			for _, r := range in.Rungs {
				if r.Price > 0 && r.TypeID != abyssalPerfectRungID {
					priced++
				}
			}
			est.OK = true
			est.Value, est.Low, est.High = value, low, high
			est.Basis, est.Scope = "ladder", scope
			est.Comps = priced
			est.LadderValue = ladder
			est.LadderLo, est.LadderHi = lo, hi
			est.Calib = factor
			return est
		}
	}

	// Curve / prior: needs the source module's own price.
	if in.SourceTypical <= 0 {
		return est
	}
	corr, n := abyssalCurveCorrection(usable)
	value := in.SourceTypical * abyssalCurveMult(in.Score) * corr
	est.OK = true
	est.Value = value
	if n > 0 {
		est.Basis = "curve"
		est.Comps = n
		est.Low, est.High = value*0.65, value*1.55
	} else {
		est.Basis = "prior"
		est.Low, est.High = value*0.6, value*1.7
	}
	return est
}

// abyssalRecreationPath is one way to roll another item: a base
// module and a mutaplasmid grade that produces the item's type,
// with our prices for both, the base's attributes and the
// grade's bands.
type abyssalRecreationPath struct {
	SourceTypeID   int64
	BaseTypical    float64
	Base           map[int64]float64
	MutatorTypeID  int64
	MutatorTypical float64
	Ranges         map[int64]abyssalRange
}

// Failed rolls are not worthless: each one is a module someone
// will buy. Their resale is credited against the next attempt,
// at a haircut (selling a pile of mediocre rolls is slow and
// discounted), and never for more than a share of an attempt's
// cost, so making one always costs at least a quarter of what
// the bare attempts would.
const (
	abyssalResidualHaircut  = 0.5
	abyssalResidualMaxShare = 0.75
)

// abyssalRecreationCost prices rolling another item at least
// this good along the cheapest path: for every base and
// mutaplasmid grade that can reach the item's primary rolls,
// the expected attempts on that path's own odds (the scorer's
// survival measure with the item as the target, placed in that
// base's bands), each attempt costing the base plus the
// mutaplasmid less the resale of the roll that missed. residual
// prices a typical roll on a path (0 when unknown); nil credits
// nothing. ok is false when no priced, reachable path exists;
// attempts is the cheapest path's.
func abyssalRecreationCost(sc abyssalScoring, in abyssalScoringInputs, target map[int64]float64, paths []abyssalRecreationPath, residual func(abyssalRecreationPath) float64) (cost, attempts float64, ok bool) {
	if !sc.HasScore {
		return 0, 0, false
	}
	// Every scored non-penalty stat must be physically reachable by
	// the candidate base and mutaplasmid (e.g. both web strength and
	// optimal range on a stasis webifier). Comparing want/base handles
	// negative-valued attributes (speedFactor) cleanly.
	var required []int64
	for _, a := range sc.Attrs {
		if a.Scored && !a.PenaltyOnly {
			required = append(required, a.AttributeID)
		}
	}
	best := math.Inf(1)
	for _, p := range paths {
		if p.BaseTypical <= 0 || p.MutatorTypical <= 0 || p.Base == nil || len(p.Ranges) == 0 {
			continue
		}
		reachable := true
		for _, id := range required {
			rng, okR := p.Ranges[id]
			base, okB := p.Base[id]
			want, okW := target[id]
			if !okR || !okB || !okW || base == 0 {
				reachable = false
				break
			}
			high := true
			if hg, ok := in.HighGood[id]; ok {
				high = hg
			}
			needMult := want / base
			if needMult <= 0 || (high && needMult > rng.MaxMult) || (!high && needMult < rng.MinMult) {
				reachable = false
				break
			}
		}
		if !reachable {
			continue
		}
		odds := scoreAbyssal(abyssalScoringInputs{
			Family: in.Family, Rolls: target, Ranges: p.Ranges,
			Base: p.Base, HighGood: in.HighGood, Weights: in.Weights,
		})
		n := odds.Attempts
		if !odds.HasScore || n <= 0 {
			continue
		}
		try := p.BaseTypical + p.MutatorTypical
		credit := 0.0
		if residual != nil {
			credit = math.Min(abyssalResidualHaircut*residual(p), abyssalResidualMaxShare*try)
			credit = math.Max(credit, 0)
		}
		if c := try + (n-1)*(try-credit); c < best {
			best, attempts = c, n
		}
	}
	if math.IsInf(best, 1) {
		return 0, 0, false
	}
	return best, attempts, true
}

// abyssalPerfectRungID marks the ladder's perfect-roll rung: not
// a module anyone lists, the best roll the item's mutaplasmid can
// make on its source base.
const abyssalPerfectRungID = -1

// abyssalPerfectRoll is the best roll the item's bands allow on
// its source base: every moved attribute at its band's good end.
func abyssalPerfectRoll(in abyssalScoringInputs) map[int64]float64 {
	vals := make(map[int64]float64, len(in.Base))
	for id, v := range in.Base {
		vals[id] = v
	}
	for id, r := range in.Ranges {
		b, ok := in.Base[id]
		if !ok {
			continue
		}
		high := true
		if hg, ok := in.HighGood[id]; ok {
			high = hg
		}
		if high {
			vals[id] = b * r.MaxMult
		} else {
			vals[id] = b * r.MinMult
		}
	}
	return vals
}

// abyssalPerfectRung is the ladder's fixed point past the top
// rung: the perfect roll, at its own index, priced at what making
// one would cost (the same recreation paths and resale credit as
// the item's own cap). An item past the top rung then prices
// between that rung and this one instead of stopping at the top:
// better rolls price higher, and nothing can pass what a perfect
// roll costs to make. ok is false when the perfect roll does not
// sit above the top rung, cannot be priced, or would price below
// it (the top rung is then the ceiling).
func abyssalPerfectRung(in abyssalScoringInputs, rungs []abyssalRung, paths []abyssalRecreationPath, residual func(abyssalRecreationPath) float64) (abyssalRung, bool) {
	// The ladder's top: its highest index, and its dearest price
	// (the isotonic top end is never dearer than that).
	topIdx, topPrice := math.Inf(-1), 0.0
	for _, r := range rungs {
		if r.Price > 0 {
			topIdx = math.Max(topIdx, r.Index)
			topPrice = math.Max(topPrice, r.Price)
		}
	}
	if math.IsInf(topIdx, -1) {
		return abyssalRung{}, false
	}
	perfect := abyssalPerfectRoll(in)
	idx, ok := abyssalLadderIndex(in, perfect)
	if !ok || idx <= topIdx+1e-6 {
		return abyssalRung{}, false
	}
	sc := scoreAbyssal(abyssalScoringInputs{
		Family: in.Family, Rolls: perfect, Ranges: in.Ranges,
		Base: in.Base, HighGood: in.HighGood, Weights: in.Weights,
	})
	cost, _, ok := abyssalRecreationCost(sc, in, perfect, paths, residual)
	if !ok || cost <= topPrice {
		return abyssalRung{}, false
	}
	return abyssalRung{TypeID: abyssalPerfectRungID, Price: cost, Index: idx}, true
}

// abyssalTypicalRoll is a path's middle roll: every attribute
// the grade moves at the centre of its band on that base.
func abyssalTypicalRoll(p abyssalRecreationPath) map[int64]float64 {
	vals := make(map[int64]float64, len(p.Base))
	for id, v := range p.Base {
		vals[id] = v
	}
	for id, r := range p.Ranges {
		if b, ok := p.Base[id]; ok {
			vals[id] = b * (r.MinMult + r.MaxMult) / 2
		}
	}
	return vals
}

// ---------------------------------------------------------------------
// The worker pass: score and estimate the due slice, store
// everything, and mark the holding contracts for repricing.
// ---------------------------------------------------------------------

// abyssalFamilyKey normalizes a family or group name for
// matching: the seeded family names are slugs of SDE group
// names, and matching with underscores removed absorbs the
// groups whose names slug ambiguously.
func abyssalFamilyKey(s string) string {
	return strings.ReplaceAll(abyssalSlug(s), "_", "")
}

// abyssalSlug turns an SDE group name into the seeded
// family slug shape ("Warp Scrambler" -> "warp_scrambler").
func abyssalSlug(s string) string {
	var b strings.Builder
	lastUnderscore := true // trims a leading separator too
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	return strings.TrimSuffix(b.String(), "_")
}

// abyssalSoldWeight is the say of a confirmed sale: ESI
// answered that the contract was accepted (pub_contracts_sales.go),
// so its price is what a buyer paid, not an ask.
const abyssalSoldWeight = 2.5

// abyssalSightingWeight: exit dynamics over ask levels. A
// confirmed sale counts most; a listing still live counts
// once; one that vanished before its term without a confirmed
// sale counts a little more (deleted, or accepted too long ago
// for ESI to say); one that expired counts least (it sat the
// whole term at that ask).
func abyssalSightingWeight(departed bool, departKind string, sold bool) float64 {
	if sold {
		return abyssalSoldWeight
	}
	if !departed {
		return 1.0
	}
	if departKind == "vanished" {
		return 1.25
	}
	return 0.6
}

// abyssalAttribution is what a sighting's contract held
// besides the item (schema 069), stamped while it was stored.
type abyssalAttribution struct {
	Price         float64
	Stamped       bool // false: stamped before schema 069, contract gone
	AbyssalLines  int64
	WantedLines   int64
	OtherLines    int64
	OtherUnpriced int64
	OtherValue    float64
}

// abyssalUnstampedWeight is the say of a sighting whose
// contract mix was never recorded: it may be a bundle.
const abyssalUnstampedWeight = 0.35

// abyssalAttributedAsk is the price a sighting says the item
// itself asked, and the say that attribution earns. A contract
// is the item's own ask when the item is all it offers. Other
// offered lines are subtracted at their appraised value when
// every one is priced and together they are a small part of the
// price (a bundle priced mostly by its passengers says little
// about the item). Two or more abyssal items, or anything
// wanted in exchange, cannot be split without guessing -- or
// without pricing items by our own estimates, which would feed
// the model its own output -- so those sightings are left out.
func abyssalAttributedAsk(a abyssalAttribution) (ask, weight float64, ok bool) {
	if a.Price <= 0 {
		return 0, 0, false
	}
	if !a.Stamped {
		return a.Price, abyssalUnstampedWeight, true
	}
	if a.AbyssalLines > 1 || a.WantedLines > 0 {
		return 0, 0, false
	}
	if a.OtherLines == 0 {
		return a.Price, 1, true
	}
	if a.OtherUnpriced > 0 || a.OtherValue > 0.25*a.Price {
		return 0, 0, false
	}
	// The subtraction is an estimate itself; the residual
	// speaks a little more quietly the bigger it was.
	return a.Price - a.OtherValue, 1 - a.OtherValue/a.Price, true
}

// abyssalAgeHalfLife: PR #905 gentle variant 60-day floor so
// balance patches and meta shifts still decay while thin and
// high-tier families retain enough training weight.
const abyssalAgeHalfLife = 60 * 24 * time.Hour

// abyssalLiveCensFracCap bounds partial right-censoring on stale
// live listings (PR #905 gentle variant).
const abyssalLiveCensFracCap = 0.35

// abyssalLiveCensFrac returns the partial censoring fraction for a
// still-live listing that has sat on the market for ageDays.
func abyssalLiveCensFrac(ageDays float64) float64 {
	if ageDays <= 7 {
		return 0
	}
	return math.Min(abyssalLiveCensFracCap, (ageDays-7.0)/38.0)
}

// abyssalRowCensored reports whether a sighting is a confirmed non-sale
// eligible for Tobit right-censoring: expired listings, relisted-cheaper
// listings, and confirmed 404/deleted exits. Degraded generic 403s older
// than the accepted-body window are never censored because many sold.
func abyssalRowCensored(sold, departed bool, departKind string, saleProbeStatus sql.NullInt64, relistedCheaper bool) bool {
	if sold {
		return false
	}
	if departed && departKind == "expired" {
		return true
	}
	if relistedCheaper {
		return true
	}
	if departed && departKind == "vanished" && saleProbeStatus.Valid && saleProbeStatus.Int64 == 404 {
		return true
	}
	return false
}

// abyssalIsMultiItemContract reports whether a stamped sighting comes
// from a multi-item or swap contract rather than a single-module listing.
func abyssalIsMultiItemContract(stamped bool, abyssalLines, otherLines, wantedLines int64) bool {
	if !stamped {
		return false
	}
	return abyssalLines > 1 || otherLines > 0 || wantedLines > 0
}

// abyssalAgeWeight is a sighting's recency and staleness: its
// say decays with time since it was last seen (or left), never
// below a tenth; a listing still live after more than ten days
// is evidence its ask is above what clears, and loses say as it
// sits (to a floor of 0.35 at two months).
func abyssalAgeWeight(departed sql.NullTime, firstSeen, lastSeen, now time.Time) float64 {
	ref := lastSeen
	if departed.Valid {
		ref = departed.Time
	}
	age := now.Sub(ref)
	if age < 0 {
		age = 0
	}
	w := math.Max(0.1, math.Pow(0.5, float64(age)/float64(abyssalAgeHalfLife)))
	if !departed.Valid {
		sat := lastSeen.Sub(firstSeen).Hours() / 24
		if sat > 10 {
			w *= math.Max(0.35, 1-(sat-10)/50)
		}
	}
	return w
}

type abyssalRollKV struct {
	AttributeID int64   `json:"attribute_id"`
	Value       float64 `json:"value"`
}

type abyssalCorpusFP struct {
	comps         int
	stamped       int
	sold          int
	departed      int
	ladder        int
	maxFirstSeen  int64
	maxDeparted   int64
	maxSold       int64
	otherUnpriced int64
}

type abyssalCachedModel struct {
	fp       abyssalCorpusFP
	fittedAt time.Time
	learned  *abyssalLearned
}

func abyssalCorpusFingerprint(rows []db.ListAbyssalCorpusByGroupNamesRow) abyssalCorpusFP {
	fp := abyssalCorpusFP{comps: len(rows)}
	for _, r := range rows {
		if ns := r.FirstSeenAt.UnixNano(); ns > fp.maxFirstSeen {
			fp.maxFirstSeen = ns
		}
		if r.AbyssalLines.Valid {
			fp.stamped++
		}
		if r.SoldAt.Valid {
			fp.sold++
			if ns := r.SoldAt.Time.UnixNano(); ns > fp.maxSold {
				fp.maxSold = ns
			}
		}
		if r.DepartedAt.Valid {
			fp.departed++
			if ns := r.DepartedAt.Time.UnixNano(); ns > fp.maxDeparted {
				fp.maxDeparted = ns
			}
		}
		if r.OtherUnpriced.Valid {
			fp.otherUnpriced += r.OtherUnpriced.Int64
		}
		if r.LadderValue.Valid && r.LadderValue.Float64 > 0 {
			fp.ladder++
		}
	}
	return fp
}

func (app *Application) cachedAbyssalModel(family string, fp abyssalCorpusFP, now time.Time) (*abyssalLearned, bool) {
	l, _, ok := app.cachedAbyssalModelWithTime(family, fp, now)
	return l, ok
}

func (app *Application) cachedAbyssalModelWithTime(family string, fp abyssalCorpusFP, now time.Time) (*abyssalLearned, time.Time, bool) {
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	e, ok := app.abyssalModels[family]
	if !ok || e.learned == nil {
		return nil, time.Time{}, false
	}
	if e.fp == fp || now.Before(e.fittedAt.Add(abyssalModelCacheTTL)) {
		return e.learned, e.fittedAt, true
	}
	return nil, time.Time{}, false
}

// abyssalModelFeatureVersion tags the model and feature schema in the
// per-family fingerprint so schema or model upgrades invalidate only
// items scored under an older version.
const abyssalModelFeatureVersion = "v5"

// abyssalFamilyModelFingerprint hashes (family, model and feature version,
// family corpus summary) into a compact deterministic string. Because it
// is keyed per family, refitting one family never invalidates other families.
func abyssalFamilyModelFingerprint(family string, fp abyssalCorpusFP) string {
	raw := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%d|%d|%d|%d",
		family, abyssalModelFeatureVersion,
		fp.comps, fp.stamped, fp.sold, fp.departed, fp.ladder,
		fp.maxFirstSeen, fp.maxDeparted, fp.maxSold, fp.otherUnpriced)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func (app *Application) storeAbyssalModel(family string, fp abyssalCorpusFP, now time.Time, l *abyssalLearned) {
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	if app.abyssalModels == nil {
		app.abyssalModels = make(map[string]abyssalCachedModel)
	}
	app.abyssalModels[family] = abyssalCachedModel{fp: fp, fittedAt: now, learned: l}
}

func (app *Application) setAbyssalFamilyFP(family, fp string) {
	if family == "" || fp == "" {
		return
	}
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	if app.abyssalFamilyFP == nil {
		app.abyssalFamilyFP = make(map[string]string)
	}
	app.abyssalFamilyFP[family] = fp
}

func (app *Application) setAbyssalTypeFP(typeID int64, fp string) {
	if typeID <= 0 || fp == "" {
		return
	}
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	if app.abyssalTypeFP == nil {
		app.abyssalTypeFP = make(map[int64]string)
	}
	app.abyssalTypeFP[typeID] = fp
}

func (app *Application) persistedAbyssalTypeFP(typeID int64) string {
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	return app.abyssalTypeFP[typeID]
}

func (app *Application) clearAbyssalTypeFP(typeID int64) {
	if typeID <= 0 {
		return
	}
	app.abyssalModelsMu.Lock()
	defer app.abyssalModelsMu.Unlock()
	delete(app.abyssalTypeFP, typeID)
}

func (app *Application) currentAbyssalFamilyFP(ctx context.Context, family string) string {
	if family == "" {
		return ""
	}
	// Always read the persisted family fit row (PK lookup on ~20 rows) so
	// web handlers stay aligned with SQL and separate scoring workers.
	if fit, err := app.queries.GetAbyssalFamilyFit(ctx, family); err == nil && fit.ModelFingerprint != "" {
		app.setAbyssalFamilyFP(family, fit.ModelFingerprint)
		return fit.ModelFingerprint
	}
	app.abyssalModelsMu.Lock()
	fp := app.abyssalFamilyFP[family]
	app.abyssalModelsMu.Unlock()
	return fp
}

// RequestAbyssalRescore queues a viewed marketplace item for high-priority
// rescoring when its estimate is older than 3 hours and its family model
// fingerprint has changed since it was scored. Never blocks page load on
// a model fit. Allowed crawlers short-circuit before touching any rate
// limit bucket; anonymous users use an isolated per-IP bucket respecting
// TRUST_CF_CONNECTING_IP; logged-in users are not rate limited.
func (app *Application) RequestAbyssalRescore(ctx context.Context, r *http.Request, ab db.AbyssalItem) bool {
	if r == nil || ab.ItemID <= 0 {
		return false
	}
	// Short-circuit allowed crawlers through the existing bot-suppression
	// path before touching the anonymous rate-limit bucket.
	if isBotRequest(ctx) || isBotUserAgent(r.UserAgent()) {
		return false
	}
	// Nothing lazily reprices if it was scored within the last 3 hours.
	now := time.Now().UTC()
	if !ab.ScoredAt.Valid || now.Sub(ab.ScoredAt.Time) < abyssalRescoreAge {
		return false
	}
	if ab.RescoreRequestedAt.Valid {
		return false
	}
	// Skip items already scored with the current per-family model fingerprint.
	if curFP := app.currentAbyssalFamilyFP(ctx, ab.Family); curFP != "" && ab.ModelFingerprint == curFP {
		return false
	}
	// Logged-in non-demo users are not rate limited; anonymous visitors
	// spend from an isolated view-trigger bucket keyed by clientAddr(r).
	loggedIn := app.sessions != nil && app.sessions.GetBool(ctx, sessionAuthenticated) && !app.sessionIsDemo(ctx)
	if !loggedIn {
		if ok, _ := app.abyssalViewThrottle().allow(clientAddr(r)); !ok {
			return false
		}
	}
	n, err := app.queries.QueueAbyssalViewRescore(ctx, db.QueueAbyssalViewRescoreParams{
		ItemID:      ab.ItemID,
		RequestedAt: now,
		Cutoff:      now.Add(-abyssalRescoreAge),
	})
	if err != nil {
		logging.Errorf("abyssal view trigger: queue %d: %v", ab.ItemID, err)
		return false
	}
	return n > 0
}

func (app *Application) scoreAbyssalItems(ctx context.Context) int {
	return app.scoreAbyssalItemsWithin(ctx, abyssalScoreBudgetPerCycle)
}

// scoreAbyssalItemsWithin drains due abyssal items in chunks of
// abyssalScoreBatch until the queue is empty or the wall-clock budget
// expires. A non-positive budget runs a single chunk.
func (app *Application) scoreAbyssalItemsWithin(ctx context.Context, budget time.Duration) int {
	return app.scoreAbyssalItemsAtWithin(ctx, time.Now().UTC(), abyssalScoreBatch, budget)
}

// abyssalValueHistoryDays is how long each rolled item's daily
// estimated value is kept (abyssal_item_values_daily).
const abyssalValueHistoryDays = 365

func (app *Application) scoreAbyssalItemsAt(ctx context.Context, now time.Time) int {
	return app.scoreAbyssalItemsAtWithin(ctx, now, abyssalScoreBatch, 0)
}

func (app *Application) scoreAbyssalItemsAtWithin(ctx context.Context, now time.Time, batchSize int64, budget time.Duration) int {
	if batchSize <= 0 {
		batchSize = abyssalScoreBatch
	}
	// The value history the estimates below write keeps a year; the
	// delete reads the day index, so a pass with nothing past it is
	// nearly free.
	if err := app.queries.PruneAbyssalItemValuesDaily(ctx, now.AddDate(0, 0, -abyssalValueHistoryDays)); err != nil {
		logging.Errorf("worker: abyssal scoring: prune value history: %v", err)
	}
	started := time.Now()
	total := 0
	// Cache each SDE group's calibration corpus across chunks in the
	// same scoring pass so repeated chunks reuse it instead of
	// re-running ListAbyssalCorpusByGroupNames on every batch.
	corpusCache := map[string][]db.ListAbyssalCorpusByGroupNamesRow{}
	for {
		if ctx.Err() != nil {
			break
		}
		due, err := app.queries.ListAbyssalItemsDueScoring(ctx, db.ListAbyssalItemsDueScoringParams{
			Cutoff:          now.Add(-abyssalRescoreAge),
			InventoryCutoff: now.Add(-abyssalInventoryRescoreAge),
			MaxRows:         batchSize,
		})
		if err != nil {
			logging.Errorf("worker: abyssal scoring: due list: %v", err)
			break
		}
		if len(due) == 0 {
			break
		}
		scored := app.scoreAbyssalRowsWithCache(ctx, due, now, corpusCache)
		total += scored
		// Stop if no forward progress was made (avoids spinning on
		// un-scorable rows), the queue drained, or the budget ran out.
		if scored == 0 || len(due) < int(batchSize) || budget <= 0 || time.Since(started) >= budget {
			break
		}
	}
	// Spare-budget rolling off-market refresh: off-market items run last,
	// oldest estimate first, strictly inside the remaining wall-clock budget.
	for budget > 0 && ctx.Err() == nil && time.Since(started) < budget {
		offDue, err := app.queries.ListAbyssalOffMarketDueScoring(ctx, db.ListAbyssalOffMarketDueScoringParams{
			Cutoff:  now.Add(-abyssalInventoryRescoreAge),
			MaxRows: batchSize,
		})
		if err != nil {
			logging.Errorf("worker: abyssal scoring: off-market due list: %v", err)
			break
		}
		if len(offDue) == 0 {
			break
		}
		batch := make([]db.ListAbyssalItemsDueScoringRow, len(offDue))
		for i, r := range offDue {
			batch[i] = db.ListAbyssalItemsDueScoringRow(r)
		}
		scored := app.scoreAbyssalRowsWithCache(ctx, batch, now, corpusCache)
		total += scored
		if scored == 0 || len(offDue) < int(batchSize) || time.Since(started) >= budget {
			break
		}
	}
	return total
}

// scoreAbyssalItemIDs scores the given stored items now, outside the
// worker's pass: an appraisal that just read an item's rolls prices
// it in the same request.
func (app *Application) scoreAbyssalItemIDs(ctx context.Context, itemIDs []int64, now time.Time) int {
	if len(itemIDs) == 0 {
		return 0
	}
	rows, err := app.queries.ListAbyssalItemsForScoringByIDs(ctx, itemIDs)
	if err != nil {
		logging.Errorf("abyssal scoring: items %v: %v", itemIDs, err)
		return 0
	}
	due := make([]db.ListAbyssalItemsDueScoringRow, len(rows))
	for i, r := range rows {
		due[i] = db.ListAbyssalItemsDueScoringRow(r)
	}
	return app.scoreAbyssalRows(ctx, due, now)
}

// scoreAbyssalRows scores one batch of stored items: their family's
// model, score, estimate and recreation cost, written back.
func (app *Application) scoreAbyssalRows(ctx context.Context, due []db.ListAbyssalItemsDueScoringRow, now time.Time) int {
	return app.scoreAbyssalRowsWithCache(ctx, due, now, nil)
}

func (app *Application) scoreAbyssalRowsWithCache(ctx context.Context, due []db.ListAbyssalItemsDueScoringRow, now time.Time, corpusCache map[string][]db.ListAbyssalCorpusByGroupNamesRow) int {
	q := app.queries
	if len(due) == 0 {
		return 0
	}

	// Family weights, keyed canonically and by loose key.
	weightRows, err := q.ListAllAbyssalFamilyWeights(ctx)
	if err != nil {
		logging.Errorf("worker: abyssal scoring: weights: %v", err)
		return 0
	}
	weightsByFamily := map[string][]db.AbyssalFamilyWeight{}
	canonByKey := map[string]string{}
	for _, w := range weightRows {
		weightsByFamily[w.Family] = append(weightsByFamily[w.Family], w)
		canonByKey[abyssalFamilyKey(w.Family)] = w.Family
	}

	// Each due item's family: its mutated type's SDE group,
	// slugged, canonicalized against the seeded families.
	typeIDs := make([]int64, 0, len(due))
	for _, it := range due {
		typeIDs = append(typeIDs, it.TypeID)
	}
	groupByType := map[int64]string{}
	if rows, err := q.ListTypeGroupNames(ctx, typeIDs); err == nil {
		for _, r := range rows {
			groupByType[r.TypeID] = r.Name
		}
	}
	familyOf := func(typeID int64) string {
		slug := abyssalSlug(groupByType[typeID])
		if canon, ok := canonByKey[abyssalFamilyKey(slug)]; ok {
			return canon
		}
		return slug
	}

	// Ranges per mutator, base attributes per source type,
	// attribute directions: cached across the batch.
	rangesByMutator := map[int64]map[int64]abyssalRange{}
	rangesFor := func(mutator int64) map[int64]abyssalRange {
		if m, ok := rangesByMutator[mutator]; ok {
			return m
		}
		m := map[int64]abyssalRange{}
		if rows, err := q.ListAbyssalRangesForMutator(ctx, mutator); err == nil {
			for _, r := range rows {
				m[r.AttributeID] = abyssalRange{MinMult: r.MinMult, MaxMult: r.MaxMult}
			}
		}
		rangesByMutator[mutator] = m
		return m
	}
	baseBySource := map[int64]map[int64]float64{}
	baseFor := func(source int64) map[int64]float64 {
		if m, ok := baseBySource[source]; ok {
			return m
		}
		m := map[int64]float64{}
		if rows, err := q.ListSDETypeAttributes(ctx, source); err == nil {
			for _, r := range rows {
				m[r.AttributeID] = r.Value
			}
		}
		baseBySource[source] = m
		return m
	}
	// Every mutaplasmid grade seen producing a mutated type: the
	// recreation paths beyond the grade this item was rolled with.
	mutatorsByType := map[int64][]int64{}
	mutatorsFor := func(typeID, own int64) []int64 {
		ms, ok := mutatorsByType[typeID]
		if !ok {
			if rows, err := q.ListAbyssalMutatorsForType(ctx, typeID); err == nil {
				ms = rows
			}
			mutatorsByType[typeID] = ms
		}
		for _, m := range ms {
			if m == own {
				return ms
			}
		}
		return append([]int64{own}, ms...)
	}
	sourcesByMutator := map[int64][]int64{}
	sourcesFor := func(mutator int64) []int64 {
		if s, ok := sourcesByMutator[mutator]; ok {
			return s
		}
		var s []int64
		if rows, err := q.ListAbyssalSourcesForMutator(ctx, mutator); err == nil {
			s = rows
		}
		sourcesByMutator[mutator] = s
		return s
	}

	// The calibration corpora of the batch's families,
	// selected by SDE group name (the family's identity)
	// rather than the stored family column, which this very
	// pass is responsible for filling.
	corpusByFamily := map[string][]db.ListAbyssalCorpusByGroupNamesRow{}
	{
		groupNames := map[string]bool{}
		for _, name := range groupByType {
			if name != "" {
				groupNames[name] = true
			}
		}
		missing := make([]string, 0, len(groupNames))
		for n := range groupNames {
			if corpusCache != nil {
				if _, cached := corpusCache[n]; cached {
					continue
				}
			}
			missing = append(missing, n)
		}
		if len(missing) > 0 {
			rows, err := app.abyssalCorpus(ctx, missing)
			if err != nil {
				logging.Errorf("worker: abyssal scoring: corpus: %v", err)
			} else if corpusCache != nil {
				for _, n := range missing {
					corpusCache[n] = nil
				}
				for _, r := range rows {
					corpusCache[r.GroupName] = append(corpusCache[r.GroupName], r)
				}
			} else {
				for _, r := range rows {
					slug := abyssalSlug(r.GroupName)
					fam := slug
					if canon, ok := canonByKey[abyssalFamilyKey(slug)]; ok {
						fam = canon
					}
					corpusByFamily[fam] = append(corpusByFamily[fam], r)
				}
			}
		}
		if corpusCache != nil {
			for n := range groupNames {
				for _, r := range corpusCache[n] {
					slug := abyssalSlug(r.GroupName)
					fam := slug
					if canon, ok := canonByKey[abyssalFamilyKey(slug)]; ok {
						fam = canon
					}
					corpusByFamily[fam] = append(corpusByFamily[fam], r)
				}
			}
		}
	}

	// SDE mappings for every mutated type_id touched by the batch or its
	// family corpora: exact (mutator_type_id, applicable_type_id) pairs
	// that guarantee size-pure ladders and provenance-free type anchors.
	mappingsByType := map[int64][]db.ListAbyssalMappingsForResultingTypesRow{}
	{
		resSet := map[int64]bool{}
		for _, it := range due {
			if it.TypeID > 0 {
				resSet[it.TypeID] = true
			}
		}
		for _, rows := range corpusByFamily {
			for _, r := range rows {
				if r.TypeID > 0 {
					resSet[r.TypeID] = true
				}
			}
		}
		if len(resSet) > 0 {
			resIDs := make([]int64, 0, len(resSet))
			for id := range resSet {
				resIDs = append(resIDs, id)
			}
			if rows, err := q.ListAbyssalMappingsForResultingTypes(ctx, resIDs); err == nil {
				for _, r := range rows {
					mappingsByType[r.ResultingTypeID] = append(mappingsByType[r.ResultingTypeID], r)
				}
			} else {
				logging.Errorf("worker: abyssal scoring: mappings: %v", err)
			}
		}
	}

	// Attribute directions across everything the batch can touch.
	attrIDs := map[int64]bool{}
	for _, w := range weightRows {
		attrIDs[w.AttributeID] = true
	}
	for _, it := range due {
		for attr := range rangesFor(it.MutatorTypeID) {
			attrIDs[attr] = true
		}
	}
	for _, ms := range mappingsByType {
		seenMut := map[int64]bool{}
		for _, m := range ms {
			if seenMut[m.MutatorTypeID] {
				continue
			}
			seenMut[m.MutatorTypeID] = true
			for attr := range rangesFor(m.MutatorTypeID) {
				attrIDs[attr] = true
			}
		}
	}
	highGood := map[int64]bool{}
	if len(attrIDs) > 0 {
		ids := make([]int64, 0, len(attrIDs))
		for id := range attrIDs {
			ids = append(ids, id)
		}
		if rows, err := q.ListSDEAttributeTypesByIDs(ctx, ids); err == nil {
			for _, r := range rows {
				highGood[r.AttributeID] = r.HighIsGood != 0
			}
		}
	}

	// Ordinary modules in the same SDE group as each due/corpus source:
	// captures officer/deadspace rungs that are not directly rollable in
	// abyssal_mappings, filtered strictly by size class.
	ladderBySource := map[int64][]int64{}
	{
		srcSet := map[int64]bool{}
		for _, it := range due {
			if it.SourceTypeID > 0 {
				srcSet[it.SourceTypeID] = true
			}
		}
		for _, rows := range corpusByFamily {
			for _, r := range rows {
				if r.SourceTypeID > 0 {
					srcSet[r.SourceTypeID] = true
				}
			}
		}
		ids := make([]int64, 0, len(srcSet))
		for id := range srcSet {
			ids = append(ids, id)
		}
		if len(ids) > 0 {
			rows, err := q.ListAbyssalLadderTypes(ctx, ids)
			if err != nil {
				logging.Errorf("worker: abyssal scoring: ladder: %v", err)
			}
			for _, r := range rows {
				ladderBySource[r.SourceTypeID] = append(ladderBySource[r.SourceTypeID], r.TypeID)
				baseFor(r.TypeID)
			}
		}
	}

	// Prices for everything the math can anchor on: due items' sources
	// and mutators, SDE applicable bases and mutators, ladder rungs, and
	// corpus comps' sources. One AppraiseLines call, house order.
	priceTypes := map[int64]bool{}
	for _, rungs := range ladderBySource {
		for _, t := range rungs {
			priceTypes[t] = true
		}
	}
	for _, ms := range mappingsByType {
		for _, m := range ms {
			priceTypes[m.MutatorTypeID] = true
			priceTypes[m.ApplicableTypeID] = true
			rangesFor(m.MutatorTypeID)
			baseFor(m.ApplicableTypeID)
		}
	}
	for _, it := range due {
		priceTypes[it.SourceTypeID] = true
		for _, m := range mutatorsFor(it.TypeID, it.MutatorTypeID) {
			priceTypes[m] = true
			rangesFor(m)
			for _, src := range sourcesFor(m) {
				priceTypes[src] = true
				baseFor(src)
			}
		}
	}
	for _, rows := range corpusByFamily {
		for _, r := range rows {
			priceTypes[r.SourceTypeID] = true
			priceTypes[r.MutatorTypeID] = true
		}
	}
	priceByType := map[int64]float64{}
	{
		lines := make([]module.AppraisalLine, 0, len(priceTypes))
		for id := range priceTypes {
			if id > 0 {
				lines = append(lines, module.AppraisalLine{TypeID: id, Quantity: 1, Included: true})
			}
		}
		if len(lines) > 0 {
			if priced, err := app.AppraiseLines(ctx, lines); err == nil {
				for _, l := range priced.Lines {
					if l.Priced {
						priceByType[l.TypeID] = l.UnitPrice
					}
				}
			} else {
				logging.Errorf("worker: abyssal scoring: prices: %v", err)
			}
		}
	}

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
	typeRefs := map[int64]*abyssalTypeRef{}
	typeRefFor := func(typeID int64, family string) *abyssalTypeRef {
		if ref, ok := typeRefs[typeID]; ok {
			return ref
		}
		ref := &abyssalTypeRef{
			typeID:     typeID,
			family:     family,
			canonBase:  map[int64]float64{},
			canonRange: map[int64]abyssalRange{},
		}
		baseSet := map[int64]bool{}
		mutSet := map[int64]bool{}
		type pairKey struct{ mut, src int64 }
		pathSet := map[pairKey]bool{}

		if ms := mappingsByType[typeID]; len(ms) > 0 {
			for _, m := range ms {
				baseSet[m.ApplicableTypeID] = true
				mutSet[m.MutatorTypeID] = true
				pathSet[pairKey{m.MutatorTypeID, m.ApplicableTypeID}] = true
			}
		} else {
			// Fallback when abyssal_mappings is unpopulated (e.g. unit tests):
			// gather observed sources and mutators for this type_id deterministically.
			for _, it := range due {
				if it.TypeID == typeID {
					if it.SourceTypeID > 0 {
						baseSet[it.SourceTypeID] = true
					}
					for _, m := range mutatorsFor(typeID, it.MutatorTypeID) {
						mutSet[m] = true
						for _, src := range sourcesFor(m) {
							baseSet[src] = true
							pathSet[pairKey{m, src}] = true
						}
					}
				}
			}
			for _, r := range corpusByFamily[family] {
				if r.TypeID == typeID {
					if r.SourceTypeID > 0 {
						baseSet[r.SourceTypeID] = true
					}
					if r.MutatorTypeID > 0 {
						mutSet[r.MutatorTypeID] = true
					}
					if r.MutatorTypeID > 0 && r.SourceTypeID > 0 {
						pathSet[pairKey{r.MutatorTypeID, r.SourceTypeID}] = true
					}
				}
			}
		}

		// Canonical base: median attribute value across all applicable bases.
		baseIDs := make([]int64, 0, len(baseSet))
		for id := range baseSet {
			baseIDs = append(baseIDs, id)
		}
		sort.Slice(baseIDs, func(i, j int) bool { return baseIDs[i] < baseIDs[j] })
		valsByAttr := map[int64][]float64{}
		for _, sid := range baseIDs {
			for attr, v := range baseFor(sid) {
				valsByAttr[attr] = append(valsByAttr[attr], v)
			}
		}
		for attr, vs := range valsByAttr {
			sort.Float64s(vs)
			ref.canonBase[attr] = vs[len(vs)/2]
		}

		// Canonical range: union [min(MinMult), max(MaxMult)] across applicable mutators.
		mutIDs := make([]int64, 0, len(mutSet))
		for id := range mutSet {
			mutIDs = append(mutIDs, id)
		}
		sort.Slice(mutIDs, func(i, j int) bool { return mutIDs[i] < mutIDs[j] })
		for _, mid := range mutIDs {
			for attr, r := range rangesFor(mid) {
				if cur, ok := ref.canonRange[attr]; ok {
					if r.MinMult < cur.MinMult {
						cur.MinMult = r.MinMult
					}
					if r.MaxMult > cur.MaxMult {
						cur.MaxMult = r.MaxMult
					}
					ref.canonRange[attr] = cur
				} else {
					ref.canonRange[attr] = r
				}
			}
		}

		ref.canonIn = abyssalScoringInputs{
			Family:   family,
			Ranges:   ref.canonRange,
			Base:     ref.canonBase,
			HighGood: highGood,
			Weights:  abyssalRolledWeights(weightsByFamily[family], ref.canonRange),
		}

		// Recreation paths for this type_id (sorted deterministically).
		pairs := make([]pairKey, 0, len(pathSet))
		for pk := range pathSet {
			pairs = append(pairs, pk)
		}
		sort.Slice(pairs, func(i, j int) bool {
			if pairs[i].mut != pairs[j].mut {
				return pairs[i].mut < pairs[j].mut
			}
			return pairs[i].src < pairs[j].src
		})
		for _, pk := range pairs {
			ref.paths = append(ref.paths, abyssalRecreationPath{
				SourceTypeID:   pk.src,
				BaseTypical:    priceByType[pk.src],
				Base:           baseFor(pk.src),
				MutatorTypeID:  pk.mut,
				MutatorTypical: priceByType[pk.mut],
				Ranges:         rangesFor(pk.mut),
			})
		}

		// Size-pure ordinary ladder rungs: all applicable bases plus any
		// same-group ordinary module (e.g. officer) matching this type's size class.
		rungCandidates := map[int64]bool{}
		for _, sid := range baseIDs {
			rungCandidates[sid] = true
			for _, t := range ladderBySource[sid] {
				rungCandidates[t] = true
			}
		}
		rungIDs := make([]int64, 0, len(rungCandidates))
		for id := range rungCandidates {
			rungIDs = append(rungIDs, id)
		}
		sort.Slice(rungIDs, func(i, j int) bool { return rungIDs[i] < rungIDs[j] })
		for _, t := range rungIDs {
			vals := baseFor(t)
			if !baseSet[t] && !abyssalSameSize(ref.canonIn, vals) {
				continue
			}
			if ri, ok := abyssalLadderIndex(ref.canonIn, vals); ok {
				ref.rawRungs = append(ref.rawRungs, abyssalRung{
					TypeID: t,
					Price:  priceByType[t],
					Index:  ri,
				})
			}
		}
		ref.rungs = append([]abyssalRung(nil), ref.rawRungs...)
		pathRes := make(map[pairKey]float64, len(ref.paths))
		for _, p := range ref.paths {
			idx, ok := abyssalLadderIndex(ref.canonIn, abyssalTypicalRoll(p))
			if !ok {
				continue
			}
			if logV, _, _, _, _, ok := abyssalLadderPrice(idx, ref.rawRungs); ok {
				pathRes[pairKey{p.MutatorTypeID, p.SourceTypeID}] = math.Exp(logV)
			}
		}
		ref.residual = func(p abyssalRecreationPath) float64 {
			return pathRes[pairKey{p.MutatorTypeID, p.SourceTypeID}]
		}
		// Keep ref.rungs anchored strictly to real traded base modules (rawRungs);
		// omitting the synthetic perfect-roll rung avoids inflating zL on high rolls.

		// Provenance-free market basket M_type: geometric mean of priced
		// applicable bases (falling back to priced rungs + mutators).
		var logSum float64
		var mIDs []int64
		for _, sid := range baseIDs {
			if p := priceByType[sid]; p > 0 {
				logSum += math.Log(p)
				mIDs = append(mIDs, sid)
			}
		}
		if len(mIDs) < 2 {
			for _, r := range ref.rawRungs {
				if r.Price > 0 && !baseSet[r.TypeID] {
					logSum += math.Log(r.Price)
					mIDs = append(mIDs, r.TypeID)
				}
			}
		}
		if len(mIDs) == 0 {
			for _, mid := range mutIDs {
				if p := priceByType[mid]; p > 0 {
					logSum += math.Log(p)
					mIDs = append(mIDs, mid)
				}
			}
		}
		if len(mIDs) > 0 {
			ref.mType = math.Exp(logSum / float64(len(mIDs)))
			ref.mTypeIDs = mIDs
		}

		typeRefs[typeID] = ref
		return ref
	}

	// Historical M_type(day): lazily loads Forge daily marks for each base type
	// so weeks-old asks normalize against the market basket on the day they
	// were first listed instead of today's live basket.
	type dailyMarkPt struct {
		day  string
		mark float64
	}
	dailyMarks := map[int64][]dailyMarkPt{}
	dailyLoaded := map[int64]bool{}
	sinceDay := now.AddDate(0, 0, -180).UTC().Format("2006-01-02")
	mTypeAt := func(ref *abyssalTypeRef, seen time.Time) float64 {
		if ref == nil || ref.mType <= 0 || len(ref.mTypeIDs) == 0 || seen.IsZero() || now.Sub(seen) < 24*time.Hour {
			if ref == nil {
				return 0
			}
			return ref.mType
		}
		var missing []int64
		for _, id := range ref.mTypeIDs {
			if !dailyLoaded[id] {
				missing = append(missing, id)
				dailyLoaded[id] = true
			}
		}
		if len(missing) > 0 {
			if rows, err := q.ListMarketDailyMarksForTypes(ctx, db.ListMarketDailyMarksForTypesParams{
				RegionID: 10000002, // The Forge
				TypeIds:  missing,
				SinceDay: sinceDay,
			}); err == nil {
				for _, r := range rows {
					dailyMarks[r.TypeID] = append(dailyMarks[r.TypeID], dailyMarkPt{day: r.Day, mark: r.Mark})
				}
			}
		}
		day := seen.UTC().Format("2006-01-02")
		logRatioSum := 0.0
		matched := 0
		for _, id := range ref.mTypeIDs {
			pts := dailyMarks[id]
			if len(pts) < 2 {
				continue
			}
			// Compare daily mark at sighting date against the latest daily
			// mark from the same table (apples-to-apples, avoiding mark vs
			// sell spread bias).
			latest := pts[len(pts)-1].mark
			if latest <= 0 {
				continue
			}
			// Latest daily mark on or before day.
			idx := sort.Search(len(pts), func(i int) bool { return pts[i].day > day }) - 1
			if idx < 0 {
				continue
			}
			if hist := pts[idx].mark; hist > 0 {
				logRatioSum += math.Log(hist / latest)
				matched++
			}
		}
		if matched == 0 || matched*2 < len(ref.mTypeIDs) {
			return ref.mType
		}
		ratio := math.Exp(logRatioSum / float64(matched))
		if ratio < 0.35 || ratio > 3.0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return ref.mType
		}
		return ref.mType * ratio
	}

	ladderForType := func(ref *abyssalTypeRef, rolls map[int64]float64) (ladderISK, index float64, hasIndex bool) {
		if ref == nil || len(ref.canonIn.Weights) == 0 {
			return 0, 0, false
		}
		// Merge canonBase beneath rolls so missing unrolled attributes never
		// leak source provenance while rolled attributes dominate.
		eff := make(map[int64]float64, len(ref.canonBase)+len(rolls))
		for k, v := range ref.canonBase {
			eff[k] = v
		}
		for k, v := range rolls {
			eff[k] = v
		}
		index, hasIndex = abyssalLadderIndex(ref.canonIn, eff)
		if !hasIndex {
			return 0, 0, false
		}
		if logV, _, _, _, _, ok := abyssalLadderPrice(index, ref.rungs); ok {
			return math.Exp(logV), index, true
		}
		return 0, index, true
	}

	recreationForType := func(ref *abyssalTypeRef, rolls map[int64]float64) (cost, attempts float64, ok bool) {
		if ref == nil || len(ref.canonIn.Weights) == 0 || len(ref.paths) == 0 {
			return 0, 0, false
		}
		eff := make(map[int64]float64, len(ref.canonBase)+len(rolls))
		for k, v := range ref.canonBase {
			eff[k] = v
		}
		for k, v := range rolls {
			eff[k] = v
		}
		in := ref.canonIn
		in.Rolls = eff
		sc := scoreAbyssal(in)
		return abyssalRecreationCost(sc, ref.canonIn, eff, ref.paths, ref.residual)
	}

	// Phase one: score every due item in memory, so the
	// corpus an item is priced against already carries this
	// batch's fresh scores rather than last cycle's.
	type scoredItem struct {
		it     db.ListAbyssalItemsDueScoringRow
		family string
		rolls  map[int64]float64
		in     abyssalScoringInputs
		sc     abyssalScoring
	}
	entries := make([]scoredItem, 0, len(due))
	batchScores := map[int64]float64{}
	for _, it := range due {
		family := familyOf(it.TypeID)
		var rollList []abyssalRollKV
		if err := json.Unmarshal(it.Attributes, &rollList); err != nil {
			continue
		}
		rolls := make(map[int64]float64, len(rollList))
		for _, kv := range rollList {
			rolls[kv.AttributeID] = kv.Value
		}
		ranges := rangesFor(it.MutatorTypeID)
		in := abyssalScoringInputs{
			Family:   family,
			Rolls:    rolls,
			Ranges:   ranges,
			Base:     baseFor(it.SourceTypeID),
			HighGood: highGood,
			Weights:  abyssalRolledWeights(weightsByFamily[family], ranges),
		}
		sc := scoreAbyssal(in)
		entries = append(entries, scoredItem{it: it, family: family, rolls: rolls, in: in, sc: sc})
		if sc.HasScore {
			batchScores[it.ItemID] = sc.Score
		}
	}

	// Per-family model corpus fingerprint: keyed on (family, model/feature
	// version, family corpus hash) so refitting one family never invalidates others.
	// Only commit to app.abyssalFamilyFP after UpsertAbyssalFamilyFit persists it.
	familyFP := map[string]string{}
	for fam, rows := range corpusByFamily {
		familyFP[fam] = abyssalFamilyModelFingerprint(fam, abyssalCorpusFingerprint(rows))
	}
	persistedFamilyFP := map[string]string{}
	for fam := range corpusByFamily {
		if fit, err := q.GetAbyssalFamilyFit(ctx, fam); err == nil && fit.ModelFingerprint != "" {
			persistedFamilyFP[fam] = fit.ModelFingerprint
		}
	}

	// How many of each family's comps each seller lists (used by legacy factor).
	sellerCount := map[string]map[int64]int{}
	for fam, rows := range corpusByFamily {
		m := map[int64]int{}
		for _, r := range rows {
			if r.IssuerID.Valid {
				m[r.IssuerID.Int64]++
			}
		}
		sellerCount[fam] = m
	}

	compsFor := func(family string, selfID int64) []abyssalComp {
		rows := corpusByFamily[family]
		comps := make([]abyssalComp, 0, len(rows))
		for _, r := range rows {
			if r.ItemID == selfID {
				continue // an item's own ask never prices the item
			}
			score, ok := batchScores[r.ItemID]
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
			rawW *= abyssalAgeWeight(r.DepartedAt, r.FirstSeenAt, r.LastSeenAt, now)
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
			// One seller's listings share one voice that grows
			// only with the square root of how many they list (legacy factor).
			if r.IssuerID.Valid {
				if n := sellerCount[family][r.IssuerID.Int64]; n > 1 {
					w /= math.Sqrt(float64(n))
				}
			}
			censored := abyssalRowCensored(sold, departed, departKind, r.SaleProbeStatus, r.RelistedCheaper)
			censFrac := 0.0
			if !departed && !sold {
				censFrac = abyssalLiveCensFrac(now.Sub(r.FirstSeenAt).Hours() / 24.0)
			}
			comps = append(comps, abyssalComp{
				ItemID:         r.ItemID,
				TypeID:         r.TypeID,
				SourceTypeID:   r.SourceTypeID,
				IssuerID:       r.IssuerID.Int64,
				Score:          score,
				Ask:            ask,
				SourceTypical:  priceByType[r.SourceTypeID],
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

	// Tier-1 per-type_id xgoboost models and Tier-2 pooled dimensionless
	// family fallbacks, cached by (key, corpus fingerprint, TTL).
	modelCache := map[string]*abyssalLearned{}
	freshTier1ByFamily := map[string][]abyssalFamilyFitRecord{}
	freshTier2ByFamily := map[string]map[string]abyssalFamilyFitRecord{}
	type abyssalTypeFitEntry struct {
		family   string
		fp       string
		fittedAt time.Time
		fit      abyssalFamilyFitRecord
	}
	freshFitsByType := map[int64]abyssalTypeFitEntry{}
	staleTypeFits := map[int64]bool{}

	corpusRowsForType := func(family string, typeID int64) []db.ListAbyssalCorpusByGroupNamesRow {
		all := corpusByFamily[family]
		out := make([]db.ListAbyssalCorpusByGroupNamesRow, 0, len(all))
		for _, r := range all {
			if r.TypeID == typeID {
				out = append(out, r)
			}
		}
		return out
	}

	poolSubtypeOf := func(typeID int64, family string) string {
		if family != "propulsion_module" {
			return ""
		}
		ref := typeRefFor(typeID, family)
		return abyssalPoolSubtype(family, ref.canonBase, ref.canonRange)
	}

	fitPooledFamily := func(family string, excludeTypeID int64, poolSubtype string) *abyssalLearned {
		if poolSubtype == "unknown" {
			// Unknown propulsion subtypes fail closed rather than pooling into AB or MWD.
			if excludeTypeID > 0 {
				return nil
			}
			return &abyssalLearned{}
		}
		key := "fam:" + family
		if poolSubtype != "" {
			key += ":" + poolSubtype
		}
		if excludeTypeID > 0 {
			if poolSubtype != "" {
				key = fmt.Sprintf("fam-prior:%s:%s:excl:%d", family, poolSubtype, excludeTypeID)
			} else {
				key = fmt.Sprintf("fam-prior:%s:excl:%d", family, excludeTypeID)
			}
		}
		if l, ok := modelCache[key]; ok {
			return l
		}
		famRows := corpusByFamily[family]
		if excludeTypeID > 0 || poolSubtype != "" {
			filtered := make([]db.ListAbyssalCorpusByGroupNamesRow, 0, len(famRows))
			for _, r := range famRows {
				if excludeTypeID > 0 && r.TypeID == excludeTypeID {
					continue
				}
				if poolSubtype != "" && poolSubtypeOf(r.TypeID, family) != poolSubtype {
					continue
				}
				filtered = append(filtered, r)
			}
			famRows = filtered
			if excludeTypeID > 0 && len(famRows) < abyssalLearnMinComps {
				modelCache[key] = nil
				return nil
			}
		}
		fp := abyssalCorpusFingerprint(famRows)
		if l, ok := app.cachedAbyssalModel(key, fp, now); ok {
			modelCache[key] = l
			return l
		}
		weights := weightsByFamily[family]
		// Build a representative pooled feature spec across the family/subtype.
		repBase := map[int64]float64{}
		comps := compsFor(family, 0)
		for _, c := range comps {
			if excludeTypeID > 0 && c.TypeID == excludeTypeID {
				continue
			}
			if poolSubtype != "" && poolSubtypeOf(c.TypeID, family) != poolSubtype {
				continue
			}
			ref := typeRefFor(c.TypeID, family)
			for attr, b := range ref.canonBase {
				if _, ok := repBase[attr]; !ok {
					repBase[attr] = b
				}
			}
		}
		var spec abyssalFeatureSpec
		if excludeTypeID > 0 {
			spec = buildAbyssalPriorFeatureSpec(family, weights, highGood, repBase)
		} else {
			spec = buildAbyssalFeatureSpec(family, weights, highGood, repBase, true, false)
		}
		var rows []abyssalLearnRow
		if len(weights) > 0 {
			for _, c := range comps {
				if c.Ask <= 0 || (excludeTypeID > 0 && c.TypeID == excludeTypeID) {
					continue
				}
				if poolSubtype != "" && poolSubtypeOf(c.TypeID, family) != poolSubtype {
					continue
				}
				ref := typeRefFor(c.TypeID, family)
				if ref.mType <= 0 {
					continue
				}
				var kv []abyssalRollKV
				if json.Unmarshal(c.Rolls, &kv) != nil {
					continue
				}
				rolls := make(map[int64]float64, len(kv))
				for _, a := range kv {
					rolls[a.AttributeID] = a.Value
				}
				ladderISK, _, _ := ladderForType(ref, rolls)
				if ladderISK <= 0 {
					ladderISK = c.LadderValue
				}
				zL := 0.0
				if ladderISK > 0 {
					zL = math.Log(ladderISK / ref.mType)
				}
				zRec := zL
				if recCost, _, ok := recreationForType(ref, rolls); ok && recCost > 0 {
					zRec = math.Log(recCost / ref.mType)
				}
				mAtSeen := mTypeAt(ref, c.FirstSeen)
				if mAtSeen <= 0 {
					continue
				}
				logM := math.Log(ref.mType)
				rows = append(rows, abyssalLearnRow{
					ItemID:   c.ItemID,
					IssuerID: c.IssuerID,
					X:        abyssalExtractFeatures(spec, rolls, ref.canonBase, zL, zRec, 0, logM),
					Y:        math.Log(c.Ask / mAtSeen),
					W:        c.RawWeight,
					ZL:       zL,
					ZRec:     zRec,
					Seen:     c.FirstSeen,
					Sold:     c.Sold,
					Censored: c.Censored,
					CensFrac: c.CensFrac,
				})
			}
		}
		l := abyssalLearnModel(rows, spec)
		app.storeAbyssalModel(key, fp, now, l)
		modelCache[key] = l
		if excludeTypeID == 0 && (poolSubtype == "" || l.Fit.HasBacktest) {
			if freshTier2ByFamily[family] == nil {
				freshTier2ByFamily[family] = map[string]abyssalFamilyFitRecord{}
			}
			freshTier2ByFamily[family][poolSubtype] = l.Fit
		}
		return l
	}

	pooledFallbackFor := func(family, poolSub string) *abyssalLearned {
		if poolSub == "unknown" {
			return &abyssalLearned{}
		}
		pf := fitPooledFamily(family, 0, poolSub)
		if poolSub != "" && (pf == nil || !pf.Fit.UseModel) {
			if wf := fitPooledFamily(family, 0, ""); wf != nil && wf.Fit.UseModel {
				return wf
			}
		}
		return pf
	}

	modelForType := func(typeID int64, family string) *abyssalLearned {
		poolSub := poolSubtypeOf(typeID, family)
		key := fmt.Sprintf("type:%d", typeID)
		if l, ok := modelCache[key]; ok {
			if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
				return l
			}
			staleTypeFits[typeID] = true
			return pooledFallbackFor(family, poolSub)
		}
		typeRows := corpusRowsForType(family, typeID)
		if len(typeRows) < abyssalLearnMinComps {
			staleTypeFits[typeID] = true
			return pooledFallbackFor(family, poolSub)
		}
		fp := abyssalCorpusFingerprint(typeRows)
		if l, fittedAt, ok := app.cachedAbyssalModelWithTime(key, fp, now); ok {
			modelCache[key] = l
			if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
				if app.persistedAbyssalTypeFP(typeID) != familyFP[family] {
					freshFitsByType[typeID] = abyssalTypeFitEntry{family: family, fp: familyFP[family], fittedAt: fittedAt, fit: l.Fit}
				}
				return l
			}
			staleTypeFits[typeID] = true
			return pooledFallbackFor(family, poolSub)
		}
		ref := typeRefFor(typeID, family)
		weights := weightsByFamily[family]
		standaloneSpec := buildAbyssalFeatureSpec(family, weights, highGood, ref.canonBase, false, false)
		type rowPriorInput struct {
			rolls map[int64]float64
			zL    float64
			zRec  float64
		}
		var rows []abyssalLearnRow
		var priorInputs []rowPriorInput
		var logM float64
		if len(weights) > 0 && ref.mType > 0 {
			logM = math.Log(ref.mType)
			for _, c := range compsFor(family, 0) {
				if c.TypeID != typeID || c.Ask <= 0 {
					continue
				}
				var kv []abyssalRollKV
				if json.Unmarshal(c.Rolls, &kv) != nil {
					continue
				}
				rolls := make(map[int64]float64, len(kv))
				for _, a := range kv {
					rolls[a.AttributeID] = a.Value
				}
				ladderISK, _, _ := ladderForType(ref, rolls)
				if ladderISK <= 0 {
					ladderISK = c.LadderValue
				}
				zL := 0.0
				if ladderISK > 0 {
					zL = math.Log(ladderISK / ref.mType)
				}
				zRec := zL
				if recCost, _, ok := recreationForType(ref, rolls); ok && recCost > 0 {
					zRec = math.Log(recCost / ref.mType)
				}
				mAtSeen := mTypeAt(ref, c.FirstSeen)
				if mAtSeen <= 0 {
					continue
				}
				priorInputs = append(priorInputs, rowPriorInput{rolls: rolls, zL: zL, zRec: zRec})
				rows = append(rows, abyssalLearnRow{
					ItemID:   c.ItemID,
					IssuerID: c.IssuerID,
					X:        abyssalExtractFeatures(standaloneSpec, rolls, ref.canonBase, zL, zRec, 0, logM),
					Y:        math.Log(c.Ask / mAtSeen),
					W:        c.RawWeight,
					ZL:       zL,
					ZRec:     zRec,
					Seen:     c.FirstSeen,
					Sold:     c.Sold,
					Censored: c.Censored,
					CensFrac: c.CensFrac,
				})
			}
		}
		// Smoothly taper famPrior BaseMargin weight from 1.0 (<=60 comps) to 0.0
		// (>=160 comps), and select between standalone and famPrior strictly on an
		// inner forward validation split inside the training prefix so the final
		// 20% holdout is evaluated only once with zero selection bias.
		var l *abyssalLearned
		priorW := abyssalPriorBlendWeight(len(rows))
		if len(rows) >= abyssalLearnMinComps && priorW > 0 && poolSub != "unknown" {
			siblingRows := 0
			for _, r := range corpusByFamily[family] {
				if r.TypeID == typeID {
					continue
				}
				if poolSub != "" && poolSubtypeOf(r.TypeID, family) != poolSub {
					continue
				}
				siblingRows++
			}
			if siblingRows >= abyssalLearnMinComps {
				if famPrior := fitPooledFamily(family, typeID, poolSub); famPrior != nil && famPrior.Fit.UseModel {
					priorSpec := buildAbyssalFeatureSpec(family, weights, highGood, ref.canonBase, false, true)
					priorRows := make([]abyssalLearnRow, len(rows))
					copy(priorRows, rows)
					for i, in := range priorInputs {
						px := abyssalExtractFeatures(famPrior.Spec, in.rolls, ref.canonBase, in.zL, in.zRec, 0, logM)
						bm := in.zL
						if lp, ok := famPrior.PredictRawMean(px, 0); ok {
							bm = priorW*lp + (1.0-priorW)*in.zL
						}
						priorRows[i].BaseMargin = bm
					}
					if abyssalSelectPriorOnInnerVal(rows, priorRows, standaloneSpec, priorSpec) {
						withPrior := abyssalLearnModel(priorRows, priorSpec)
						withPrior.familyPrior = famPrior
						withPrior.priorWeight = priorW
						l = withPrior
					}
				}
			}
		}
		if l == nil {
			l = abyssalLearnModel(rows, standaloneSpec)
		}
		app.storeAbyssalModel(key, fp, now, l)
		modelCache[key] = l
		if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
			freshTier1ByFamily[family] = append(freshTier1ByFamily[family], l.Fit)
			freshFitsByType[typeID] = abyssalTypeFitEntry{family: family, fp: familyFP[family], fittedAt: now, fit: l.Fit}
			return l
		}
		staleTypeFits[typeID] = true
		return pooledFallbackFor(family, poolSub)
	}

	// Phase two: estimate and store.
	scored := 0
	touched := make([]int64, 0, len(entries))
	for _, e := range entries {
		it, family, rolls, _, sc := e.it, e.family, e.rolls, e.in, e.sc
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
		if sc.HasScore {
			params.Score = sql.NullFloat64{Float64: sc.Score, Valid: true}
			ref := typeRefFor(it.TypeID, family)
			ladderISK, index, hasIndex := ladderForType(ref, rolls)

			// Provenance-free recreation cap over SDE paths for this type_id.
			recreation := 0.0
			if cost, attempts, ok := recreationForType(ref, rolls); ok {
				recreation = cost
				params.RecreationCost = sql.NullFloat64{Float64: cost, Valid: true}
				params.RecreationAttempts = sql.NullFloat64{Float64: attempts, Valid: true}
			}

			// Direct xgoboost estimate (Tier-1 per-type_id or Tier-2 pooled
			// family), falling back cleanly to the provenance-free ladder.
			learned := modelForType(it.TypeID, family)
			var directEst, directLo, directHi float64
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
					directEst, directLo, directHi = v, lo, hi
				}
			}
			errFloor := 0.0
			if learned != nil && learned.Fit.HasBacktest {
				errFloor = learned.Fit.MAELadder
				if directEst > 0 {
					errFloor = learned.Fit.MAEModel
				}
			}
			est := estimateAbyssal(abyssalEstimateInput{
				DirectEst:     directEst,
				DirectLow:     directLo,
				DirectHigh:    directHi,
				ErrFloor:      errFloor,
				Score:         sc.Score,
				SourceTypical: priceByType[it.SourceTypeID],
				SourceTypeID:  it.SourceTypeID,
				PrimaryAbs:    sc.PrimaryAbs,
				Index:         index,
				HasIndex:      hasIndex,
				Rungs:         ref.rungs,
				Recreation:    recreation,
				Comps:         compsFor(family, it.ItemID),
			})
			params.MarketCalib = 1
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
		}
		if len(freshTier1ByFamily[family]) > 0 || len(freshTier2ByFamily[family]) > 0 {
			params.ModelFingerprint = familyFP[family]
		} else if pfp := persistedFamilyFP[family]; pfp != "" {
			params.ModelFingerprint = pfp
		} else if params.ModelFingerprint == "" {
			params.ModelFingerprint = familyFP[family]
		}
		if err := q.UpdateAbyssalItemEstimate(ctx, params); err != nil {
			if ctx.Err() != nil {
				break // shutting down: one line per item would say nothing more
			}
			logging.Errorf("worker: abyssal scoring: store %d: %v", it.ItemID, err)
			continue
		}
		scored++
		touched = append(touched, it.ItemID)
	}

	// Combine fresh Tier-1 and Tier-2 fits without double-counting:
	// when Tier-1 type fits exist for a family, aggregate only Tier-1 fits;
	// otherwise use Tier-2 fits (preferring whole-family "" if present over
	// summing overlapping subtype pools).
	freshFitsByFamily := map[string][]abyssalFamilyFitRecord{}
	for fam, fits := range freshTier1ByFamily {
		if len(fits) > 0 {
			freshFitsByFamily[fam] = fits
		}
	}
	for fam, subMap := range freshTier2ByFamily {
		if len(freshFitsByFamily[fam]) > 0 {
			continue
		}
		if whole, ok := subMap[""]; ok {
			freshFitsByFamily[fam] = []abyssalFamilyFitRecord{whole}
			continue
		}
		for _, rec := range subMap {
			freshFitsByFamily[fam] = append(freshFitsByFamily[fam], rec)
		}
	}

	// Persist aggregated backtest metrics for any family whose model(s)
	// were freshly fitted during this pass.
	for fam, fits := range freshFitsByFamily {
		var agg abyssalFamilyFitRecord
		var wSum, wLad, wMod, wBias float64
		var wSalesSum, wSalesMAE, wSalesBias float64
		for _, f := range fits {
			agg.Comps += f.Comps
			agg.SalesN += f.SalesN
			agg.NEff += f.NEff
			agg.HoldoutN += f.HoldoutN
			agg.HoldoutSalesN += f.HoldoutSalesN
			if f.HasBacktest && f.HoldoutN > 0 {
				agg.HasBacktest = true
				w := float64(f.HoldoutN)
				wSum += w
				wLad += w * f.MAELadder
				wMod += w * f.MAEModel
				wBias += w * f.BiasModel
				if f.UseModel {
					agg.UseModel = true
				}
			}
			if f.HasSalesBacktest && f.HoldoutSalesN > 0 {
				agg.HasSalesBacktest = true
				ws := float64(f.HoldoutSalesN)
				wSalesSum += ws
				wSalesMAE += ws * f.MAESales
				wSalesBias += ws * f.BiasSales
			}
		}
		if wSum > 0 {
			agg.MAELadder = wLad / wSum
			agg.MAEModel = wMod / wSum
			agg.BiasModel = wBias / wSum
		}
		if wSalesSum > 0 {
			agg.MAESales = wSalesMAE / wSalesSum
			agg.BiasSales = wSalesBias / wSalesSum
		}
		nf := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: agg.HasBacktest} }
		nfs := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: agg.HasSalesBacktest} }
		if err := q.UpsertAbyssalFamilyFit(ctx, db.UpsertAbyssalFamilyFitParams{
			Family: fam, Comps: int64(agg.Comps), NEff: agg.NEff,
			HoldoutN: int64(agg.HoldoutN), SalesN: int64(agg.SalesN),
			MaeLadder: nf(agg.MAELadder), MaeModel: nf(agg.MAEModel), BiasModel: nf(agg.BiasModel),
			UseModel: agg.UseModel, FittedAt: now, ModelFingerprint: familyFP[fam],
			HoldoutSalesN: int32(agg.HoldoutSalesN), MaeSales: nfs(agg.MAESales), BiasSales: nfs(agg.BiasSales),
		}); err != nil {
			logging.Errorf("worker: abyssal scoring: store fit %s: %v", fam, err)
		} else {
			app.setAbyssalFamilyFP(fam, familyFP[fam])
		}
	}
	for typeID, entry := range freshFitsByType {
		f := entry.fit
		fittedAt := entry.fittedAt
		if fittedAt.IsZero() {
			fittedAt = now
		}
		nf := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: f.HasBacktest} }
		nfs := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: f.HasSalesBacktest} }
		if err := q.UpsertAbyssalTypeFit(ctx, db.UpsertAbyssalTypeFitParams{
			TypeID: typeID, Family: entry.family, Comps: int64(f.Comps), NEff: f.NEff,
			HoldoutN: int64(f.HoldoutN), SalesN: int64(f.SalesN),
			MaeLadder: nf(f.MAELadder), MaeModel: nf(f.MAEModel), BiasModel: nf(f.BiasModel),
			UseModel: f.UseModel, FittedAt: fittedAt, ModelFingerprint: entry.fp,
			HoldoutSalesN: int32(f.HoldoutSalesN), MaeSales: nfs(f.MAESales), BiasSales: nfs(f.BiasSales),
		}); err != nil {
			logging.Errorf("worker: abyssal scoring: store type fit %d: %v", typeID, err)
		} else {
			app.setAbyssalTypeFP(typeID, entry.fp)
		}
	}
	for typeID := range staleTypeFits {
		if _, ok := freshFitsByType[typeID]; ok {
			continue
		}
		if err := q.DeleteAbyssalTypeFit(ctx, typeID); err != nil {
			logging.Errorf("worker: abyssal scoring: clear stale type fit %d: %v", typeID, err)
		} else {
			app.clearAbyssalTypeFP(typeID)
		}
	}
	if len(touched) > 0 {
		if err := q.TouchPublicContractsForItemIDs(ctx, touched); err != nil {
			logging.Errorf("worker: abyssal scoring: touch contracts: %v", err)
		}
	}
	return scored
}

// abyssalCorpus reads the calibration corpora of some families (by
// SDE group name) in a read-only transaction with room to sort in
// memory: the read sorts every exchange sighting of the families,
// tens of megabytes, which spilled to disk on every scoring batch.
func (app *Application) abyssalCorpus(ctx context.Context, names []string) ([]db.ListAbyssalCorpusByGroupNamesRow, error) {
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only, nothing to keep
	if _, err := tx.Exec(ctx, setLocalSortMem); err != nil {
		return nil, err
	}
	return app.queries.WithTx(tx).ListAbyssalCorpusByGroupNames(ctx, names)
}
