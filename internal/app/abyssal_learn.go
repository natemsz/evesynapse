package app

// ---------------------------------------------------------------------
// Abyssal valuation engine powered by github.com/natemsz/xgoboost.
//
// Each mutated module type (type_id) with enough clean comps gets its
// own monotone gradient-boosted model predicting market-normalized log
// price directly:
//
//   y = log(ask / M_type(t))
//
// where M_type(t) is the type's provenance-free market basket index
// (geometric mean of its ordinary base modules and mutaplasmids). The
// model takes the item's effective stats (rolled + unrolled, signed so
// higher is always better), strictly monotone derived physics figures
// (rep/s, rep/GJ, DPS mult, web speed ratio, neut/s, drone DPS, etc.),
// and the provenance-free ladder anchor z_L = log(L_type(x) / M_type)
// as a +1 monotone feature rather than subtracting the ladder from the
// target. That lets xgoboost learn exact stat premiums and fix ladder
// gaps without fighting non-monotone residuals.
//
// Training hygiene:
//   - Seller wall collapse + 15% per-seller share cap per type_id.
//   - Effective-sample weight normalization (sum w = n_eff, row cap).
//   - 3-pass Tobit EM right-censoring on expired listings so unsold
//     wishlist asks exert zero upward pull while failed asks below our
//     prediction pull estimates down.
//   - 5-fold seller-grouped out-of-fold predictions (GroupKFold) so no
//     seller's asks price their own listings.
//   - Time-ordered 3-way split (60% train, 20% early-stopping val, 20%
//     untouched forward backtest).
//   - Conformalized residual scale model (depth-2 Huber on log|r_oof|)
//     producing calibrated [low, high] bands instead of fixed-error
//     multipliers.
//   - Strictly monotone god-roll tail extrapolation above the training
//     maximum ordinary-ladder anchor (zLMax), bounded by recreation cost.
//
// Thin type_ids fall back to a dimensionless pooled family model (stats
// normalized against each type_id's canonical base so cross-size power/
// CPU never invert monotonicity), and families without enough comps
// stay on the repaired size-pure provenance-free ladder.
// ---------------------------------------------------------------------

import (
	"math"
	"runtime"
	"sort"
	"time"

	db "evesynapse/internal/db/sqlc"

	"github.com/natemsz/xgoboost"
)

const (
	abyssalLearnMinComps   = 40   // clean comps before a model is tried
	abyssalLearnMinHoldout = 10   // newer comps the backtest must score
	abyssalLearnMinNEff    = 25.0 // effective comps after weighting
	abyssalLearnPrior      = 40.0 // legacy constant kept for shared stats callers
	abyssalLearnBandMin    = 0.6  // kept for compatibility with residual fallback
	abyssalLearnBandMax    = 1.6
	abyssalLearnMargin     = 0.98 // model backtest error must beat ladder x factor
	abyssalLearnHoldout    = 0.20 // newest 20% untouched forward backtest
	abyssalLearnValShare   = 0.20 // middle 20% for early stopping
	abyssalLearnFolds      = 5
	abyssalLearnTrimMADs   = 4.5  // drop only extreme typos/mispastes
	abyssalSellerShareCap  = 0.15 // max weight share any one seller may hold per type
	abyssalTobitIters      = 3    // 0: uncensored init, 1..2: Tobit EM with expired bounds
	abyssalExpiredWeight   = 0.85 // relative weight of right-censored expired bounds (net 0.51 with 0.6 sighting weight)
	abyssalWallBinWidth    = 0.05 // log-price bin width (~5%) for collapsing seller walls
)

// abyssalLearnRow is one training sighting for xgoboost: its feature
// vector X, market-normalized target Y = log(ask / M_type), raw weight
// W, seller ID (for GroupKFold and wall collapse), ladder anchor ZL =
// log(L_type / M_type), censoring status, and timestamp.
type abyssalLearnRow struct {
	ItemID     int64
	IssuerID   int64
	X          []float64
	Y          float64
	W          float64
	ZL         float64 // log(L_type(x) / M_type), 0 if unavailable
	ZRec       float64 // log(recreation_cost / M_type), falls back to ZL
	BaseMargin float64 // optional Tier-2 pooled family prior margin (when Spec.HasFamilyPrior)
	Seen       time.Time
	Sold       bool
	Censored   bool    // true for expired listings (strict upper bound Y* <= Y)
	CensFrac   float64 // 0..1 partial censoring fraction for stale live listings
}

// abyssalFeatureSpec describes the ordered feature schema and per-feature
// xgoboost monotone constraints (+1, -1, 0) for a model.
type abyssalFeatureSpec struct {
	Family         string
	AttrIDs        []int64
	Dirs           []float64 // +1 or -1 per AttrID so Dir*val is higher-is-better
	CanonBase      map[int64]float64
	Monotone       []int
	Pooled         bool // true for Tier-2 dimensionless family fallback
	HasLadderZL    bool
	HasRecZ        bool
	HasFamilyPrior bool
}

// abyssalAttrDirection returns +1 or -1 such that dir*val strictly
// increases as the attribute improves in EVE gameplay.
func abyssalAttrDirection(family string, attrID int64, highGood bool, canonBase float64) float64 {
	// Assault Damage Controls roll active invulnerability duration (73),
	// where longer duration is strictly better even though SDE marks
	// duration high_is_good=0 for repairers and neutralizers.
	if family == "damage_control" && attrID == abyssalDurationAttr {
		return 1
	}
	// Negative-base attributes whose SDE high_is_good=1 (e.g. stasis_web
	// speedFactor -60% -> -66.93%) improve as the value becomes MORE
	// negative, so multiplying by -1 maps -66.93 -> +66.93 > +60.
	if canonBase < 0 {
		if highGood {
			return -1
		}
		return 1
	}
	if highGood {
		return 1
	}
	return -1
}

// buildAbyssalFeatureSpec builds a deterministic feature layout and
// xgoboost Monotone vector for a family (or single type_id in that family).
func buildAbyssalFeatureSpec(family string, weights []db.AbyssalFamilyWeight, highGood map[int64]bool, canonBase map[int64]float64, pooled, hasFamilyPrior bool) abyssalFeatureSpec {
	attrSet := map[int64]bool{}
	for _, w := range weights {
		attrSet[w.AttributeID] = true
	}
	// Combat drones vary heavily by base unrolled damage channels and ROF
	// across T2 / Faction / Augmented hulls inside the same mutated type_id.
	if family == "combat_drone" {
		for _, id := range []int64{114, 116, 117, 118, 51} {
			attrSet[id] = true
		}
	}
	// Damage Controls & Assault Damage Controls carry unrolled passive
	// armor/shield damage resonances (267..274) that vary across T2/Faction/Officer.
	if family == "damage_control" {
		for _, id := range []int64{267, 268, 269, 270, 271, 272, 273, 274} {
			attrSet[id] = true
		}
	}
	ids := make([]int64, 0, len(attrSet))
	for id := range attrSet {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	dirs := make([]float64, len(ids))
	mono := make([]int, 0, len(ids)+8)
	for i, id := range ids {
		hg := true
		if h, ok := highGood[id]; ok {
			hg = h
		}
		dirs[i] = abyssalAttrDirection(family, id, hg, canonBase[id])
		mono = append(mono, +1)
	}
	// Derived strictly-monotone physics features (+1), plus optional
	// unordered damage flavor fractions (0) for combat drones.
	derivedMono := abyssalDerivedMonotone(family)
	mono = append(mono, derivedMono...)
	// Provenance-free ladder anchor z_L = log(L_type(x) / M_type) and
	// continuous recreation-cost anchor z_rec = log(recreation / M_type).
	mono = append(mono, +1, +1)
	// Tier-2 pooled family model also gets log(M_type) unconstrained (0)
	// so sibling sizes can adjust their offset freely without inverting stats.
	// Tier-1 models with a sibling family prior boost directly on top of
	// Params.BaseMargin (no extra feature column needed).
	if pooled {
		mono = append(mono, 0)
	}
	return abyssalFeatureSpec{
		Family:         family,
		AttrIDs:        ids,
		Dirs:           dirs,
		CanonBase:      canonBase,
		Monotone:       mono,
		Pooled:         pooled,
		HasLadderZL:    true,
		HasRecZ:        true,
		HasFamilyPrior: hasFamilyPrior && !pooled,
	}
}

func abyssalDerivedMonotone(family string) []int {
	switch family {
	case "armor_repair_unit", "ancillary_armor_repairer", "remote_armor_repairer",
		"shield_booster", "ancillary_shield_booster", "energy_neutralizer", "energy_nosferatu":
		return []int{+1, +1} // per_sec, per_gj
	case "ballistic_control_system", "gyrostabilizer", "heat_sink",
		"magnetic_field_stabilizer", "entropic_radiation_sink", "vorton_projector_upgrade":
		return []int{+1} // dps_mult
	case "stasis_web":
		return []int{+1} // speed_ratio = 1 / (1 - |web|/100)
	case "combat_drone":
		return []int{+1, +1, +1, +1, 0, 0, 0, 0} // total_dmg, drone_dps, total_ehp, eff_range, em/exp/kin/therm share
	case "mining_laser", "strip_miner", "frequency_mining_laser", "gas_cloud_scoops", "gas_cloud_harvesters":
		return []int{+1, +1} // eff_yield_per_sec, -expected_waste
	case "armor_plate":
		return []int{+1} // hp_per_mass
	case "shield_extender":
		return []int{+1} // hp_per_sig
	case "damage_control":
		return []int{+1, +1, +1} // mean_hull_res_inv, mean_armor_res_inv, mean_shield_res_inv
	default:
		return nil
	}
}

// abyssalExtractFeatures turns an item's effective stats (rolls merged
// over its base stats, never hiding unrolled attributes behind NaN) plus
// its provenance-free ladder anchor z_L into the feature vector for spec.
func abyssalExtractFeatures(spec abyssalFeatureSpec, rolls, base map[int64]float64, zL, zRec, zPool, logMType float64) []float64 {
	eff := func(id int64) (float64, bool) {
		if v, ok := rolls[id]; ok {
			return v, true
		}
		if v, ok := base[id]; ok {
			return v, true
		}
		return 0, false
	}
	valOr0 := func(id int64) float64 {
		v, _ := eff(id)
		return v
	}

	x := make([]float64, 0, len(spec.Monotone))
	for i, id := range spec.AttrIDs {
		v, ok := eff(id)
		if !ok {
			if spec.Pooled {
				x = append(x, 0)
			} else {
				x = append(x, 0)
			}
			continue
		}
		if spec.Pooled {
			cb := base[id]
			if cb == 0 {
				cb = spec.CanonBase[id]
			}
			scale := math.Abs(cb)
			if scale < 1e-6 {
				scale = 1
			}
			x = append(x, spec.Dirs[i]*(v-cb)/scale)
		} else {
			x = append(x, spec.Dirs[i]*v)
		}
	}

	// Strictly monotone derived physics features.
	// In pooled (cross-size) mode, normalize size-scaling physics against the
	// type's canonical base so small and capital modules share one scale.
	baseOr0 := func(id int64) float64 {
		if base == nil {
			return 0
		}
		return base[id]
	}
	normPooled := func(val, bVal float64) float64 {
		if !spec.Pooled || bVal <= 1e-9 {
			return val
		}
		return val / bVal
	}
	switch spec.Family {
	case "armor_repair_unit", "ancillary_armor_repairer", "remote_armor_repairer":
		amt, dur, capN := valOr0(84), valOr0(73), valOr0(6)
		perSec, perGJ := 0.0, 0.0
		if amt > 0 && dur > 0 {
			perSec = amt / (dur / 1000.0)
		}
		if amt > 0 && capN > 0 {
			perGJ = amt / capN
		}
		bAmt, bDur, bCap := baseOr0(84), baseOr0(73), baseOr0(6)
		bPS, bPG := 0.0, 0.0
		if bAmt > 0 && bDur > 0 {
			bPS = bAmt / (bDur / 1000.0)
		}
		if bAmt > 0 && bCap > 0 {
			bPG = bAmt / bCap
		}
		x = append(x, normPooled(perSec, bPS), normPooled(perGJ, bPG))
	case "shield_booster", "ancillary_shield_booster":
		amt, dur, capN := valOr0(68), valOr0(73), valOr0(6)
		perSec, perGJ := 0.0, 0.0
		if amt > 0 && dur > 0 {
			perSec = amt / (dur / 1000.0)
		}
		if amt > 0 && capN > 0 {
			perGJ = amt / capN
		}
		bAmt, bDur, bCap := baseOr0(68), baseOr0(73), baseOr0(6)
		bPS, bPG := 0.0, 0.0
		if bAmt > 0 && bDur > 0 {
			bPS = bAmt / (bDur / 1000.0)
		}
		if bAmt > 0 && bCap > 0 {
			bPG = bAmt / bCap
		}
		x = append(x, normPooled(perSec, bPS), normPooled(perGJ, bPG))
	case "energy_neutralizer":
		amt, dur, capN := valOr0(97), valOr0(73), valOr0(6)
		perSec, perGJ := 0.0, 0.0
		if amt > 0 && dur > 0 {
			perSec = amt / (dur / 1000.0)
		}
		if amt > 0 && capN > 0 {
			perGJ = amt / capN
		}
		bAmt, bDur, bCap := baseOr0(97), baseOr0(73), baseOr0(6)
		bPS, bPG := 0.0, 0.0
		if bAmt > 0 && bDur > 0 {
			bPS = bAmt / (bDur / 1000.0)
		}
		if bAmt > 0 && bCap > 0 {
			bPG = bAmt / bCap
		}
		x = append(x, normPooled(perSec, bPS), normPooled(perGJ, bPG))
	case "energy_nosferatu":
		amt, dur, capN := valOr0(90), valOr0(73), valOr0(6)
		perSec, perGJ := 0.0, 0.0
		if amt > 0 && dur > 0 {
			perSec = amt / (dur / 1000.0)
		}
		if amt > 0 && capN > 0 {
			perGJ = amt / capN
		}
		bAmt, bDur, bCap := baseOr0(90), baseOr0(73), baseOr0(6)
		bPS, bPG := 0.0, 0.0
		if bAmt > 0 && bDur > 0 {
			bPS = bAmt / (bDur / 1000.0)
		}
		if bAmt > 0 && bCap > 0 {
			bPG = bAmt / bCap
		}
		x = append(x, normPooled(perSec, bPS), normPooled(perGJ, bPG))
	case "ballistic_control_system":
		dmg, rof := valOr0(213), valOr0(204)
		mult := 1.0
		if dmg > 0 {
			mult = dmg
		}
		if rof > 0 {
			mult /= rof
		}
		x = append(x, mult)
	case "gyrostabilizer", "heat_sink", "magnetic_field_stabilizer", "entropic_radiation_sink", "vorton_projector_upgrade":
		dmg, rof := valOr0(64), valOr0(204)
		mult := 1.0
		if dmg > 0 {
			mult = dmg
		}
		if rof > 0 {
			mult /= rof
		}
		x = append(x, mult)
	case "stasis_web":
		w := math.Abs(valOr0(20))
		rem := 1.0 - w/100.0
		if rem < 0.05 {
			rem = 0.05
		}
		x = append(x, 1.0/rem)
	case "combat_drone":
		em, ex, ki, th := math.Max(0, valOr0(114)), math.Max(0, valOr0(116)), math.Max(0, valOr0(117)), math.Max(0, valOr0(118))
		totDmg := em + ex + ki + th
		dmgMult := valOr0(64)
		if dmgMult <= 0 {
			dmgMult = 1
		}
		rof := valOr0(51)
		dps := 0.0
		if totDmg > 0 && rof > 0 {
			dps = totDmg * dmgMult / (rof / 1000.0)
		}
		ehp := math.Max(0, valOr0(9)) + math.Max(0, valOr0(263)) + math.Max(0, valOr0(265))
		effRng := math.Max(0, valOr0(54)) + 0.5*math.Max(0, valOr0(158))
		fEm, fEx, fKi, fTh := 0.0, 0.0, 0.0, 0.0
		if totDmg > 0 {
			fEm, fEx, fKi, fTh = em/totDmg, ex/totDmg, ki/totDmg, th/totDmg
		}
		x = append(x, totDmg, dps, ehp, effRng, fEm, fEx, fKi, fTh)
	case "mining_laser", "strip_miner", "frequency_mining_laser", "gas_cloud_scoops", "gas_cloud_harvesters":
		yld, dur := valOr0(77), valOr0(73)
		critP, critB := math.Max(0, valOr0(5967)), math.Max(0, valOr0(5969))
		perSec := 0.0
		if yld > 0 && dur > 0 {
			perSec = yld * (1.0 + critP*critB) / (dur / 1000.0)
		}
		waste := math.Max(0, valOr0(3154)) * math.Max(0, valOr0(3153))
		x = append(x, perSec, -waste)
	case "armor_plate":
		hp, mass := valOr0(1159), valOr0(796)
		ratio := 0.0
		if hp > 0 {
			ratio = hp / math.Max(1, mass)
		}
		x = append(x, ratio)
	case "shield_extender":
		hp, sig := valOr0(72), valOr0(983)
		ratio := 0.0
		if hp > 0 {
			ratio = hp / math.Max(1, sig)
		}
		x = append(x, ratio)
	case "damage_control":
		invRes := func(a, b, c, d int64) float64 {
			s := valOr0(a) + valOr0(b) + valOr0(c) + valOr0(d)
			if s > 0.05 {
				return 4.0 / s
			}
			return 0
		}
		x = append(x,
			invRes(974, 975, 976, 977), // hull
			invRes(267, 268, 269, 270), // armor
			invRes(271, 272, 273, 274), // shield
		)
	}

	if math.IsNaN(zL) || math.IsInf(zL, 0) {
		zL = 0
	}
	x = append(x, zL)
	if spec.HasRecZ {
		if math.IsNaN(zRec) || math.IsInf(zRec, 0) {
			zRec = zL
		}
		x = append(x, zRec)
	}
	if spec.Pooled {
		x = append(x, logMType)
	}
	return x
}

// abyssalFamilyFitRecord is a family's or type's backtest, as stored.
type abyssalFamilyFitRecord struct {
	Comps            int
	SalesN           int
	NEff             float64
	HoldoutN         int
	HoldoutSalesN    int
	HasBacktest      bool
	HasSalesBacktest bool
	MAELadder        float64 // median absolute log error, ladder x factor
	MAEModel         float64 // median absolute log error, xgoboost model
	BiasModel        float64 // median signed log error (actual over prediction)
	MAESales         float64 // median absolute log error on confirmed sales in holdout
	BiasSales        float64 // median signed log error (actual over prediction) on confirmed sales in holdout
	UseModel         bool
}

// abyssalLearned is one fitted cross-fitted bagged xgoboost ensemble
// (per type_id or pooled family).
type abyssalLearned struct {
	Fit         abyssalFamilyFitRecord
	Spec        abyssalFeatureSpec
	models      []*xgoboost.Model // cross-fitted seller-grouped bagged ensemble
	familyPrior *abyssalLearned   // optional Tier-2 pooled family model for hierarchical stacking
	spread      *xgoboost.Model
	cLo         float64 // calibrated lower conformal multiplier (negative)
	cHi         float64 // calibrated upper conformal multiplier (positive)
	zLMax       float64 // highest training z_L (tree support ceiling)
	zRecMax     float64 // highest training z_rec (tree support ceiling)
}

// PredictRawMean returns the bagged ensemble's raw log(price / M_type)
// prediction before tail extrapolation, used as a monotone BaseMargin prior
// for Tier-1 residual boosting without double-counting tail lifts.
func (l *abyssalLearned) PredictRawMean(x []float64, margin float64) (float64, bool) {
	if l == nil || !l.Fit.UseModel || len(l.models) == 0 {
		return 0, false
	}
	sum := 0.0
	for _, m := range l.models {
		if l.Spec.HasFamilyPrior {
			sum += m.PredictWithMargin(x, margin)
		} else {
			sum += m.Predict(x)
		}
	}
	logRel := sum / float64(len(l.models))
	if math.IsNaN(logRel) || math.IsInf(logRel, 0) {
		return 0, false
	}
	return logRel, true
}

// predictLogRelWithTail returns the bagged ensemble's log(price / M_type)
// prediction plus the strictly monotone god-roll tail lift past the highest
// training ordinary-ladder anchor zLMax.
func (l *abyssalLearned) predictLogRelWithTail(x []float64, zL, margin float64) (logRel, tailLift float64, ok bool) {
	logRel, ok = l.PredictRawMean(x, margin)
	if !ok {
		return 0, 0, false
	}
	// Strictly monotone god-roll tail extrapolation only past the training
	// maximum ordinary-ladder anchor zLMax so rolls beyond training support
	// climb with real ordinary-module prices without double-counting the top
	// 2% of training data or inflating point estimates toward expected
	// rolling (gambling) cost.
	if !math.IsNaN(zL) && !math.IsInf(zL, 0) && zL > l.zLMax {
		tailLift = zL - l.zLMax
	}
	logRel += tailLift
	if math.IsNaN(logRel) || math.IsInf(logRel, 0) {
		return 0, 0, false
	}
	return logRel, tailLift, true
}

// PredictLogRel returns the bagged ensemble's log(price / M_type) prediction
// with strictly monotone god-roll tail extrapolation past the highest training
// ordinary-ladder anchor zLMax. Every item is scored by the same ensemble so
// cross-item monotonicity holds everywhere.
func (l *abyssalLearned) PredictLogRel(x []float64, zL, margin float64) (float64, bool) {
	logRel, _, ok := l.predictLogRelWithTail(x, zL, margin)
	return logRel, ok
}

// Predict returns the bagged xgoboost predicted price and calibrated [low, high]
// range in ISK for an item with features x, ladder anchor zL, recreation anchor
// zRec, optional family-prior margin, and live market basket M_type.
func (l *abyssalLearned) Predict(x []float64, zL, zRec, margin, mType float64) (val, lo, hi float64, ok bool) {
	if mType <= 0 {
		return 0, 0, 0, false
	}
	logRel, tailLift, ok := l.predictLogRelWithTail(x, zL, margin)
	if !ok {
		return 0, 0, 0, false
	}
	val = mType * math.Exp(logRel)
	if math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, 0, 0, false
	}
	s := 0.35
	if l.spread != nil {
		s = math.Exp(l.spread.Predict(x))
		s = math.Min(math.Max(s, 0.12), 1.25)
	}
	cLo, cHi := l.cLo, l.cHi
	if cLo >= -0.25 {
		cLo = -0.5
	}
	if cHi <= 0.25 {
		cHi = 0.5
	}
	// Out-of-distribution tail extrapolation widens the likely band
	// proportionally to how far past training support the item sits.
	// High recreation cost past zRecMax widens only the upper collector
	// upside band (bounded), never the point estimate.
	tailLo := 0.35 * tailLift
	tailHi := 0.50 * tailLift
	if l.Spec.HasRecZ && !math.IsNaN(zRec) && !math.IsInf(zRec, 0) && zRec > l.zRecMax {
		recSpread := math.Min(0.25*(zRec-l.zRecMax), 0.50)
		if recSpread > tailHi {
			tailHi = recSpread
		}
	}
	lo = val * math.Exp(cLo*s-tailLo)
	hi = val * math.Exp(cHi*s+tailHi)
	if lo >= val {
		lo = val * 0.75
	}
	if hi <= val {
		hi = val * 1.35
	}
	return val, lo, hi, true
}

// abyssalWeightRows applies seller wall collapse (same seller, same ~5%
// price bin), per-seller 15% share cap, and effective-sample normalization
// (sum w = n_eff, single-row cap min(2.0, 0.10*n_eff)) so xgoboost
// regularization is scale-consistent across thin and dense types.
func abyssalWeightRows(in []abyssalLearnRow) []abyssalLearnRow {
	rows := make([]abyssalLearnRow, 0, len(in))
	for _, r := range in {
		if r.W > 0 && !math.IsNaN(r.Y) && !math.IsInf(r.Y, 0) {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	// 1. Collapse identical-price walls from the same seller.
	type wallKey struct {
		issuer int64
		bin    int
	}
	wallCounts := map[wallKey]int{}
	for _, r := range rows {
		if r.IssuerID > 0 {
			k := wallKey{issuer: r.IssuerID, bin: int(math.Round(r.Y / abyssalWallBinWidth))}
			wallCounts[k]++
		}
	}
	for i := range rows {
		if rows[i].IssuerID > 0 {
			k := wallKey{issuer: rows[i].IssuerID, bin: int(math.Round(rows[i].Y / abyssalWallBinWidth))}
			if c := wallCounts[k]; c > 1 {
				rows[i].W /= float64(c)
			}
		}
	}
	// 2. Cap any single seller's total weight share at 15% of the type.
	sellerSum := map[int64]float64{}
	totalW := 0.0
	for _, r := range rows {
		totalW += r.W
		if r.IssuerID > 0 {
			sellerSum[r.IssuerID] += r.W
		}
	}
	if totalW > 0 && len(sellerSum) >= 4 {
		capW := abyssalSellerShareCap * totalW
		for i := range rows {
			if rows[i].IssuerID > 0 {
				if sw := sellerSum[rows[i].IssuerID]; sw > capW {
					rows[i].W *= capW / sw
				}
			}
		}
	}
	// 3. Normalize to effective sample size n_eff = s1^2 / s2 with row cap.
	s1, s2 := 0.0, 0.0
	for _, r := range rows {
		s1 += r.W
		s2 += r.W * r.W
	}
	if s2 <= 0 {
		return nil
	}
	nEff := s1 * s1 / s2
	scale := s1 / s2 // maps sum(w) -> n_eff
	rowCap := math.Min(2.0, 0.10*math.Max(nEff, 10))
	for i := range rows {
		w := rows[i].W * scale
		if w > rowCap {
			w = rowCap
		}
		rows[i].W = w
	}
	return rows
}

func xgoboostWorkers() int {
	n := runtime.GOMAXPROCS(0)
	if n > 4 {
		return 4
	}
	if n < 1 {
		return 1
	}
	return n
}

func abyssalXGOParams(monotone []int, nEff float64, rounds int, seed uint64, margin []float64, val *xgoboost.ValidationSet) xgoboost.Params {
	depth := 4
	if nEff < 80 {
		depth = 3
	}
	p := xgoboost.Params{
		Loss:            xgoboost.Huber{Delta: 0.8},
		Rounds:          rounds,
		LearningRate:    0.08,
		MaxDepth:        depth,
		Lambda:          6.0,
		Alpha:           0.1,
		MinChildWeight:  3.0,
		MinSplitGain:    0.02,
		Monotone:        monotone,
		Subsample:       0.80,
		ColSample:       0.80,
		NumParallelTree: 2,
		BaseMargin:      margin,
		Seed:            seed,
		Method:          xgoboost.Auto,
		Workers:         xgoboostWorkers(),
	}
	if val != nil && len(val.Y) >= 8 {
		p.Validation = val
		p.EarlyStoppingRounds = 15
	}
	return p
}

// upperBoundTarget treats a failed (expired) ask u as an asymmetric
// right-censored upper bound:
//   - If u >= mu: prediction already respects the upper bound (zero pull up
//     from delusional wishlist asks, and zero artificial downward spiral in
//     slow-moving markets).
//   - If u < mu: the listing failed to sell below our prediction, pulling
//     the model down toward u.
func upperBoundTarget(u, mu, sigma float64) float64 {
	if u >= mu {
		return mu
	}
	return u - 0.10*math.Min(sigma, mu-u)
}

// fitAbyssalTobitXGOBoost runs iterative upper-bound censoring using
// github.com/natemsz/xgoboost. Pass 0 trains on uncensored rows (sold,
// vanished, live). Passes 1..2 incorporate expired listings whose ask
// fell below the current prediction (active upper-bound constraints) and
// damp stale live asks that sit above the current prediction.
func fitAbyssalTobitXGOBoost(rows []abyssalLearnRow, monotone []int, useMargin bool, rounds int, seed uint64, val *xgoboost.ValidationSet) *xgoboost.Model {
	if len(rows) == 0 {
		return nil
	}
	nEff := learnNEff(rows)
	predRow := func(m *xgoboost.Model, r abyssalLearnRow) float64 {
		if useMargin {
			return m.PredictWithMargin(r.X, r.BaseMargin)
		}
		return m.Predict(r.X)
	}

	// Pass 0: uncensored rows (sold, vanished, live).
	var uX [][]float64
	var uY, uW, uM []float64
	for _, r := range rows {
		if r.Censored {
			continue
		}
		uX = append(uX, r.X)
		uY = append(uY, r.Y)
		uW = append(uW, r.W)
		if useMargin {
			uM = append(uM, r.BaseMargin)
		}
	}
	// If almost every row is expired (rare degenerate family), initialize on all rows.
	if len(uY) < 10 {
		uX, uY, uW, uM = uX[:0], uY[:0], uW[:0], uM[:0]
		for _, r := range rows {
			uX = append(uX, r.X)
			uY = append(uY, r.Y)
			uW = append(uW, r.W)
			if useMargin {
				uM = append(uM, r.BaseMargin)
			}
		}
	}
	p0 := abyssalXGOParams(monotone, nEff, rounds, seed, uM, val)
	m, err := xgoboost.Train(uX, uY, uW, p0)
	if err != nil || m == nil {
		return nil
	}

	hasCensored := false
	for _, r := range rows {
		if r.Censored || r.CensFrac > 0.05 {
			hasCensored = true
			break
		}
	}
	if !hasCensored {
		return m
	}

	for iter := 1; iter < abyssalTobitIters; iter++ {
		var absRes []weightedValue
		for _, r := range rows {
			if r.Censored {
				continue
			}
			pred := predRow(m, r)
			absRes = append(absRes, weightedValue{v: math.Abs(r.Y - pred), w: r.W})
		}
		sigma := 0.35
		if len(absRes) >= 5 {
			sigma = 1.4826 * abyssalWeightedQuantile(absRes, 0.5)
			sigma = math.Min(math.Max(sigma, 0.15), 0.70)
		}
		iterX := make([][]float64, 0, len(rows))
		iterY := make([]float64, 0, len(rows))
		iterW := make([]float64, 0, len(rows))
		var iterM []float64
		if useMargin {
			iterM = make([]float64, 0, len(rows))
		}
		for _, r := range rows {
			mu := predRow(m, r)
			switch {
			case r.Censored:
				// Only active upper bounds (failed ask < prediction) pull down;
				// delusional or non-violating expired asks exert zero pull.
				if r.Y < mu {
					iterX = append(iterX, r.X)
					iterY = append(iterY, upperBoundTarget(r.Y, mu, sigma))
					iterW = append(iterW, r.W*abyssalExpiredWeight)
					if useMargin {
						iterM = append(iterM, r.BaseMargin)
					}
				}
			case r.CensFrac > 0.05 && r.Y > mu:
				// Stale overpriced live listing: progressively damp its upward pull.
				iterX = append(iterX, r.X)
				iterY = append(iterY, (1-r.CensFrac)*r.Y+r.CensFrac*mu)
				iterW = append(iterW, r.W)
				if useMargin {
					iterM = append(iterM, r.BaseMargin)
				}
			default:
				iterX = append(iterX, r.X)
				iterY = append(iterY, r.Y)
				iterW = append(iterW, r.W)
				if useMargin {
					iterM = append(iterM, r.BaseMargin)
				}
			}
		}
		if len(iterY) < 10 {
			break
		}
		p := abyssalXGOParams(monotone, nEff, rounds, seed, iterM, val)
		next, err := xgoboost.Train(iterX, iterY, iterW, p)
		if err != nil || next == nil {
			break
		}
		m = next
	}
	return m
}

// abyssalLearnModel fits, backtests, and calibrates one xgoboost model
// (either Tier-1 per-type_id or Tier-2 pooled family).
func abyssalLearnModel(in []abyssalLearnRow, spec abyssalFeatureSpec) *abyssalLearned {
	rows := abyssalWeightRows(in)
	rows = trimLearnOutliers(rows)
	l := &abyssalLearned{Spec: spec}
	l.Fit.Comps = len(rows)
	for _, r := range rows {
		if r.Sold {
			l.Fit.SalesN++
		}
	}
	l.Fit.NEff = learnNEff(rows)
	if len(rows) < abyssalLearnMinComps || l.Fit.NEff < abyssalLearnMinNEff {
		return l
	}

	// Sort chronologically for strict forward 3-way split:
	// [0..60%] train, [60%..80%] early-stopping val, [80%..100%] untouched backtest.
	sorted := append([]abyssalLearnRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].Seen.Equal(sorted[j].Seen) {
			return sorted[i].Seen.Before(sorted[j].Seen)
		}
		return sorted[i].ItemID < sorted[j].ItemID
	})

	n := len(sorted)
	holdN := int(math.Ceil(float64(n) * abyssalLearnHoldout))
	if holdN < abyssalLearnMinHoldout {
		holdN = abyssalLearnMinHoldout
	}
	if holdN >= n/2 {
		return l
	}
	dev, test := sorted[:n-holdN], sorted[n-holdN:]

	var train []abyssalLearnRow
	var valSet *xgoboost.ValidationSet
	if len(dev) >= 60 {
		valN := int(math.Ceil(float64(len(dev)) * abyssalLearnValShare))
		if valN < 8 {
			valN = 8
		}
		train = dev[:len(dev)-valN]
		valRows := dev[len(dev)-valN:]
		var vX [][]float64
		var vY, vW, vM []float64
		for _, r := range valRows {
			if !r.Censored {
				vX = append(vX, r.X)
				vY = append(vY, r.Y)
				vW = append(vW, r.W)
				if spec.HasFamilyPrior {
					vM = append(vM, r.BaseMargin)
				}
			}
		}
		if len(vY) >= 8 {
			valSet = &xgoboost.ValidationSet{X: vX, Y: vY, W: vW, BaseMargin: vM}
		}
	} else {
		train = dev
	}

	// Baseline comparator: ladder x bounded factor fitted on the same train split.
	var baseLogs []weightedValue
	for _, r := range train {
		if !r.Censored {
			baseLogs = append(baseLogs, weightedValue{v: r.Y - r.ZL, w: r.W})
		}
	}
	if len(baseLogs) == 0 {
		for _, r := range train {
			baseLogs = append(baseLogs, weightedValue{v: r.Y - r.ZL, w: r.W})
		}
	}
	logF, _ := abyssalShrunkLogFactor(baseLogs)

	// 3-seed bagged ensemble on the chronological train split so the forward
	// backtest evaluates the same bagged variance-reduced predictor we serve.
	var btModels []*xgoboost.Model
	bestIterSum, bestIterN := 0, 0
	for s := 0; s < 3; s++ {
		m := fitAbyssalTobitXGOBoost(train, spec.Monotone, spec.HasFamilyPrior, 150, uint64(42+s), valSet)
		if m == nil {
			continue
		}
		btModels = append(btModels, m)
		if m.BestIteration > 0 {
			bestIterSum += m.BestIteration + 1
			bestIterN++
		}
	}
	if len(btModels) == 0 {
		return l
	}
	// Compute training-only max z_L anchor over uncensored rows (the actual
	// tree support ceiling) so backtest extrapolation matches production
	// without leaking test rows or being inflated by skipped expired asks.
	btZLMax := math.Inf(1)
	hasBTZLMax := false
	for _, r := range train {
		if r.Censored || math.IsNaN(r.ZL) || math.IsInf(r.ZL, 0) {
			continue
		}
		if !hasBTZLMax || r.ZL > btZLMax {
			btZLMax = r.ZL
			hasBTZLMax = true
		}
	}
	predictBT := func(r abyssalLearnRow) float64 {
		sum := 0.0
		for _, m := range btModels {
			if spec.HasFamilyPrior {
				sum += m.PredictWithMargin(r.X, r.BaseMargin)
			} else {
				sum += m.Predict(r.X)
			}
		}
		p := sum / float64(len(btModels))
		if !math.IsNaN(r.ZL) && !math.IsInf(r.ZL, 0) && r.ZL > btZLMax {
			p += r.ZL - btZLMax
		}
		return p
	}
	// Evaluate untouched forward backtest on uncensored test rows (or all test rows if all censored).
	var errLadder, errModel, signed []weightedValue
	var errSalesLadder, signedSalesLadder, errSalesModel, signedSalesModel []weightedValue
	evalTest := func(includeCensored bool) {
		errLadder, errModel, signed = errLadder[:0], errModel[:0], signed[:0]
		errSalesLadder, signedSalesLadder = errSalesLadder[:0], signedSalesLadder[:0]
		errSalesModel, signedSalesModel = errSalesModel[:0], signedSalesModel[:0]
		for _, r := range test {
			if r.Censored && !includeCensored {
				continue
			}
			predM := predictBT(r)
			predL := r.ZL + logF
			errLadder = append(errLadder, weightedValue{v: math.Abs(r.Y - predL), w: r.W})
			errModel = append(errModel, weightedValue{v: math.Abs(r.Y - predM), w: r.W})
			signed = append(signed, weightedValue{v: r.Y - predM, w: r.W})
			if r.Sold {
				errSalesLadder = append(errSalesLadder, weightedValue{v: math.Abs(r.Y - predL), w: r.W})
				signedSalesLadder = append(signedSalesLadder, weightedValue{v: r.Y - predL, w: r.W})
				errSalesModel = append(errSalesModel, weightedValue{v: math.Abs(r.Y - predM), w: r.W})
				signedSalesModel = append(signedSalesModel, weightedValue{v: r.Y - predM, w: r.W})
			}
		}
	}
	evalTest(false)
	if len(errModel) < 5 {
		evalTest(true)
	}
	if len(errModel) == 0 {
		return l
	}

	l.Fit.HasBacktest = true
	l.Fit.HoldoutN = len(errModel)
	l.Fit.MAELadder = abyssalWeightedQuantile(errLadder, 0.5)
	l.Fit.MAEModel = abyssalWeightedQuantile(errModel, 0.5)
	l.Fit.BiasModel = abyssalWeightedQuantile(signed, 0.5)
	l.Fit.UseModel = l.Fit.MAEModel < abyssalLearnMargin*l.Fit.MAELadder
	if l.Fit.UseModel {
		if len(errSalesModel) > 0 {
			l.Fit.HoldoutSalesN = len(errSalesModel)
			l.Fit.HasSalesBacktest = true
			l.Fit.MAESales = abyssalWeightedQuantile(errSalesModel, 0.5)
			l.Fit.BiasSales = abyssalWeightedQuantile(signedSalesModel, 0.5)
		}
	} else {
		if len(errSalesLadder) > 0 {
			l.Fit.HoldoutSalesN = len(errSalesLadder)
			l.Fit.HasSalesBacktest = true
			l.Fit.MAESales = abyssalWeightedQuantile(errSalesLadder, 0.5)
			l.Fit.BiasSales = abyssalWeightedQuantile(signedSalesLadder, 0.5)
		}
		return l
	}

	// Pick production rounds from early-stopping best iteration (scaled 1.1x).
	prodRounds := 120
	if bestIterN > 0 {
		avgBest := float64(bestIterSum) / float64(bestIterN)
		prodRounds = int(math.Round(avgBest * 1.1))
		if prodRounds < 30 {
			prodRounds = 30
		}
		if prodRounds > 150 {
			prodRounds = 150
		}
	}

	// Maximum uncensored training z_L and z_rec (tree support ceiling) so
	// tail extrapolation only activates strictly outside training support
	// and cannot be inflated by skipped overpriced expired asks.
	l.zLMax = math.Inf(1)
	l.zRecMax = math.Inf(1)
	hasZLMax, hasZRecMax := false, false
	for _, r := range rows {
		if r.Censored {
			continue
		}
		if !math.IsNaN(r.ZL) && !math.IsInf(r.ZL, 0) {
			if !hasZLMax || r.ZL > l.zLMax {
				l.zLMax = r.ZL
				hasZLMax = true
			}
		}
		if !math.IsNaN(r.ZRec) && !math.IsInf(r.ZRec, 0) {
			if !hasZRecMax || r.ZRec > l.zRecMax {
				l.zRecMax = r.ZRec
				hasZRecMax = true
			}
		}
	}

	// Cross-fitted 5-fold seller-grouped bagging (GroupKFold by IssuerID):
	// each fold model trains with its own deterministic seed and serves both
	// as one member of the production bagged ensemble (zero extra CPU, 100%
	// cross-item monotone, capped single-seller influence) and to produce
	// leakage-free OOF residuals for the conformal spread model.
	foldOf := make([]int, len(rows))
	for i, r := range rows {
		key := r.IssuerID
		if key <= 0 {
			key = r.ItemID
		}
		foldOf[i] = int(uint64(key) % abyssalLearnFolds)
	}
	oofByIdx := make([]float64, len(rows))
	hasOOFIdx := make([]bool, len(rows))
	for k := 0; k < abyssalLearnFolds; k++ {
		var rest []abyssalLearnRow
		for i, r := range rows {
			if foldOf[i] != k {
				rest = append(rest, r)
			}
		}
		if len(rest) < 15 {
			continue
		}
		fm := fitAbyssalTobitXGOBoost(rest, spec.Monotone, spec.HasFamilyPrior, prodRounds, uint64(42+k), nil)
		if fm == nil {
			continue
		}
		l.models = append(l.models, fm)
		for i, r := range rows {
			if foldOf[i] == k {
				if spec.HasFamilyPrior {
					oofByIdx[i] = fm.PredictWithMargin(r.X, r.BaseMargin)
				} else {
					oofByIdx[i] = fm.Predict(r.X)
				}
				hasOOFIdx[i] = true
			}
		}
	}
	if len(l.models) < 3 {
		l.models = l.models[:0]
		for s := 0; s < abyssalLearnFolds; s++ {
			if m := fitAbyssalTobitXGOBoost(rows, spec.Monotone, spec.HasFamilyPrior, prodRounds, uint64(42+s), nil); m != nil {
				l.models = append(l.models, m)
			}
		}
	}
	if len(l.models) == 0 {
		l.Fit.UseModel = false
		return l
	}

	// Conformalized residual scale model: depth-2 Huber on log(|r_oof| + 0.05)
	// over uncensored rows, then calibrated weighted (0.25, 0.75) quantiles of r/s(x).
	var sX [][]float64
	var sY, sW []float64
	var resIdx []int
	for i, r := range rows {
		if r.Censored || !hasOOFIdx[i] {
			continue
		}
		sX = append(sX, r.X)
		sY = append(sY, math.Log(math.Abs(r.Y-oofByIdx[i])+0.05))
		sW = append(sW, r.W)
		resIdx = append(resIdx, i)
	}
	if len(sY) >= 20 {
		sp := xgoboost.Params{
			Loss:           xgoboost.Huber{Delta: 0.5},
			Rounds:         35,
			LearningRate:   0.08,
			MaxDepth:       2,
			Lambda:         10.0,
			MinChildWeight: 10.0,
			MinSplitGain:   0.02,
			Subsample:      0.85,
			ColSample:      0.85,
			Seed:           43,
			Method:         xgoboost.Auto,
			Workers:        xgoboostWorkers(),
		}
		if sm, err := xgoboost.Train(sX, sY, sW, sp); err == nil && sm != nil {
			l.spread = sm
		}
	}
	var stdRes []weightedValue
	for _, i := range resIdx {
		r := rows[i]
		s := 0.35
		if l.spread != nil {
			s = math.Min(math.Max(math.Exp(l.spread.Predict(r.X)), 0.12), 1.25)
		}
		stdRes = append(stdRes, weightedValue{v: (r.Y - oofByIdx[i]) / s, w: r.W})
	}
	if len(stdRes) >= 10 {
		l.cLo = math.Min(abyssalWeightedQuantile(stdRes, 0.25), -0.35)
		l.cHi = math.Max(abyssalWeightedQuantile(stdRes, 0.75), 0.35)
	} else {
		l.cLo, l.cHi = -0.6745, 0.6745
	}
	return l
}
