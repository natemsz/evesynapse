package app

import (
	"math"
	"sort"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"

	"github.com/natemsz/xgoboost"
)

// ---------------------------------------------------------------------------
// Monotone xgoboost residual pricing for blueprint copies (BPC) and
// researched blueprint originals (BPO).
//
// Direct exact-variant contract medians (confirmed_sale, likely_sale,
// ask_only) always take precedence. For sparse observed (type_id,
// is_copy, runs, me, te) variants that sit below the direct-median
// floor, these models learn a strictly monotone residual correction on
// top of BaseMargin = log(EstimateBlueprintFormula) using parallel
// subsampled trees (NumParallelTree) and L1/L2 leaf shrinkage (Alpha,
// Lambda). Every bucket must beat the raw static formula on an
// untouched 20% chronological forward holdout before being activated.
// ---------------------------------------------------------------------------

const (
	bpLearnMinComps    = 40
	bpLearnMinNEff     = 20.0
	bpLearnHoldout     = 0.20
	bpLearnMinHoldout  = 10
	bpLearnValShare    = 0.20
	bpLearnMargin      = 0.98
	bpLearnMinMult     = 0.15
	bpLearnMaxMult     = 6.0
	bpLearnTypeCapFrac = 0.08 // no single blueprint type dominates >8% of a pooled bucket
)

var bpLearnCumRes = [11]float64{
	0, 105, 250, 595, 1414, 3360, 8000, 19000, 45255, 107700, 256000,
}

type bpLearnRow struct {
	TypeID     int32
	X          []float64
	Y          float64 // log(sample_price)
	BaseMargin float64 // log(formula_price)
	W          float64
	Seen       time.Time
}

func (r bpLearnRow) target() weightedValue { return weightedValue{v: r.Y - r.BaseMargin, w: r.W} }

type bpBucketFit struct {
	Name        string
	Comps       int
	NEff        float64
	HoldoutN    int
	HasBacktest bool
	MAEFormula  float64
	MAEModel    float64
	UseModel    bool
	model       *xgoboost.Model
}

type blueprintLearnedSet struct {
	bpo  *bpBucketFit
	copy map[string]*bpBucketFit // keyed by pricing.BPClass*
}

func bpResearchedBPOFeatures(key pricing.BlueprintKey, inp pricing.BlueprintFormulaInput) ([]float64, bool) {
	if key.IsCopy || (key.ME <= 0 && key.TE <= 0) || inp.BPOPrice <= 0 {
		return nil, false
	}
	me := int(key.ME)
	if me < 0 {
		me = 0
	} else if me > 10 {
		me = 10
	}
	te := int(key.TE)
	if te < 0 {
		te = 0
	} else if te > 20 {
		te = 20
	}
	teStep := te / 2
	resDays := (bpLearnCumRes[me]/105.0*float64(max(inp.ResMETimeSec, 0)) +
		bpLearnCumRes[teStep]/105.0*float64(max(inp.ResTETimeSec, 0))) / 86400.0 * 0.50
	return []float64{
		float64(me),
		float64(te),
		float64(me * te),
		math.Log1p(math.Max(resDays, 0)),
		math.Log(inp.BPOPrice),
	}, true
}

func bpCopyFeatures(key pricing.BlueprintKey, inp pricing.BlueprintFormulaInput) ([]float64, bool) {
	if !key.IsCopy || key.Runs <= 0 {
		return nil, false
	}
	// Type-level scale anchor evaluated at (runs=1, me=0, te=0) so it stays
	// constant as runs/ME/TE vary for a fixed blueprint, preserving strict
	// monotonicity in runs, ME, and TE.
	anchorKey := pricing.BlueprintKey{
		TypeID: key.TypeID, IsCopy: true, Runs: 1, ME: 0, TE: 0,
	}
	anchor, ok := pricing.EstimateBlueprintFormula(anchorKey, inp)
	if !ok || anchor.Mark <= 0 {
		return nil, false
	}
	me := float64(max(int(key.ME), 0))
	te := float64(max(int(key.TE), 0))
	return []float64{
		math.Log(float64(key.Runs)),
		me,
		te,
		math.Log(anchor.Mark),
	}, true
}

func bpWeightRows(in []bpLearnRow) []bpLearnRow {
	rows := make([]bpLearnRow, 0, len(in))
	for _, r := range in {
		if r.W > 0 && !math.IsNaN(r.Y) && !math.IsInf(r.Y, 0) &&
			!math.IsNaN(r.BaseMargin) && !math.IsInf(r.BaseMargin, 0) {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	// Cap any single blueprint type's share so high-volume staples (e.g.
	// Retriever/Raven) cannot drown out the rest of the class curve.
	byType := map[int32]float64{}
	totalW := 0.0
	for _, r := range rows {
		byType[r.TypeID] += r.W
		totalW += r.W
	}
	if totalW > 0 && len(byType) >= 15 {
		capW := bpLearnTypeCapFrac * totalW
		for i := range rows {
			if tw := byType[rows[i].TypeID]; tw > capW {
				rows[i].W *= capW / tw
			}
		}
	}
	// Normalize to effective sample size n_eff = s1^2 / s2.
	s1, s2 := 0.0, 0.0
	for _, r := range rows {
		s1 += r.W
		s2 += r.W * r.W
	}
	if s2 <= 0 {
		return nil
	}
	nEff := s1 * s1 / s2
	scale := s1 / s2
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

func fitBlueprintXGOBoost(rows []bpLearnRow, mono []int, rounds int, val *xgoboost.ValidationSet) *xgoboost.Model {
	if len(rows) == 0 {
		return nil
	}
	n := len(rows)
	x := make([][]float64, n)
	y := make([]float64, n)
	w := make([]float64, n)
	margin := make([]float64, n)
	for i, r := range rows {
		x[i] = r.X
		y[i] = r.Y
		w[i] = r.W
		margin[i] = r.BaseMargin
	}
	p := xgoboost.Params{
		Loss:            xgoboost.Huber{Delta: 0.5},
		Rounds:          rounds,
		LearningRate:    0.08,
		MaxDepth:        3,
		Lambda:          6.0,
		Alpha:           0.5,
		MinChildWeight:  4.0,
		MinSplitGain:    0.02,
		Monotone:        mono,
		Subsample:       0.80,
		ColSample:       0.80,
		NumParallelTree: 4,
		BaseMargin:      margin,
		Seed:            42,
		Method:          xgoboost.Auto,
		Workers:         xgoboostWorkers(),
	}
	if val != nil && len(val.Y) >= 8 {
		p.Validation = val
		p.EarlyStoppingRounds = 15
	}
	m, err := xgoboost.Train(x, y, w, p)
	if err != nil {
		return nil
	}
	return m
}

func learnBlueprintBucket(name string, in []bpLearnRow, mono []int) *bpBucketFit {
	rows := bpWeightRows(in)
	rows = trimLearnOutliers(rows)
	fit := &bpBucketFit{Name: name, Comps: len(rows), NEff: learnNEff(rows)}
	if len(rows) < bpLearnMinComps || fit.NEff < bpLearnMinNEff {
		return fit
	}

	sorted := append([]bpLearnRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].Seen.Equal(sorted[j].Seen) {
			return sorted[i].Seen.Before(sorted[j].Seen)
		}
		return sorted[i].TypeID < sorted[j].TypeID
	})
	n := len(sorted)
	holdN := int(math.Ceil(float64(n) * bpLearnHoldout))
	if holdN < bpLearnMinHoldout {
		holdN = bpLearnMinHoldout
	}
	if holdN >= n/2 {
		return fit
	}
	dev, test := sorted[:n-holdN], sorted[n-holdN:]

	var train []bpLearnRow
	var valSet *xgoboost.ValidationSet
	if len(dev) >= 60 {
		valN := int(math.Ceil(float64(len(dev)) * bpLearnValShare))
		if valN < 8 {
			valN = 8
		}
		train = dev[:len(dev)-valN]
		valRows := dev[len(dev)-valN:]
		vX := make([][]float64, len(valRows))
		vY := make([]float64, len(valRows))
		vW := make([]float64, len(valRows))
		vM := make([]float64, len(valRows))
		for i, r := range valRows {
			vX[i] = r.X
			vY[i] = r.Y
			vW[i] = r.W
			vM[i] = r.BaseMargin
		}
		valSet = &xgoboost.ValidationSet{X: vX, Y: vY, W: vW, BaseMargin: vM}
	} else {
		train = dev
	}

	bt := fitBlueprintXGOBoost(train, mono, 100, valSet)
	if bt == nil {
		return fit
	}
	var errFormula, errModel []weightedValue
	for _, r := range test {
		pred := bt.PredictWithMargin(r.X, r.BaseMargin)
		errFormula = append(errFormula, weightedValue{v: math.Abs(r.Y - r.BaseMargin), w: r.W})
		errModel = append(errModel, weightedValue{v: math.Abs(r.Y - pred), w: r.W})
	}
	fit.HasBacktest = true
	fit.HoldoutN = len(test)
	fit.MAEFormula = abyssalWeightedQuantile(errFormula, 0.5)
	fit.MAEModel = abyssalWeightedQuantile(errModel, 0.5)
	if fit.MAEModel >= bpLearnMargin*fit.MAEFormula {
		return fit
	}

	prodRounds := 80
	if bt.BestIteration > 0 {
		prodRounds = int(math.Round(float64(bt.BestIteration+1) * 1.1))
		if prodRounds < 25 {
			prodRounds = 25
		}
		if prodRounds > 100 {
			prodRounds = 100
		}
	}
	full := fitBlueprintXGOBoost(rows, mono, prodRounds, nil)
	if full == nil {
		return fit
	}
	fit.UseModel = true
	fit.model = full
	return fit
}

func learnBlueprintModels(obs []db.ListTVObservationSamplesRow, formulas map[int32]pricing.BlueprintFormulaInput, now time.Time) *blueprintLearnedSet {
	set := &blueprintLearnedSet{
		copy: make(map[string]*bpBucketFit, 3),
	}
	var bpoRows []bpLearnRow
	copyRows := map[string][]bpLearnRow{}

	for _, r := range obs {
		smp, ok := tvObservationSample(r)
		if !ok || smp.price <= 0 {
			continue
		}
		inp, hasInp := formulas[int32(r.TypeID)]
		if !hasInp {
			continue
		}
		k := pricing.BlueprintKey{
			TypeID: int32(r.TypeID), IsCopy: r.IsCopy, Runs: r.Runs, ME: r.Me, TE: r.Te,
		}
		form, ok := pricing.EstimateBlueprintFormula(k, inp)
		if !ok || form.Mark <= 0 {
			continue
		}
		w := tvSampleWeight(smp, now)
		if w <= 0 {
			continue
		}
		if !r.IsCopy {
			x, ok := bpResearchedBPOFeatures(k, inp)
			if !ok {
				continue
			}
			bpoRows = append(bpoRows, bpLearnRow{
				TypeID:     k.TypeID,
				X:          x,
				Y:          math.Log(smp.price),
				BaseMargin: math.Log(form.Mark),
				W:          w,
				Seen:       smp.at,
			})
		} else {
			x, ok := bpCopyFeatures(k, inp)
			if !ok {
				continue
			}
			copyRows[inp.BPClass] = append(copyRows[inp.BPClass], bpLearnRow{
				TypeID:     k.TypeID,
				X:          x,
				Y:          math.Log(smp.price),
				BaseMargin: math.Log(form.Mark),
				W:          w,
				Seen:       smp.at,
			})
		}
	}

	bpoMono := []int{+1, +1, +1, +1, 0}
	copyMono := []int{+1, +1, +1, 0}
	set.bpo = learnBlueprintBucket("bpo_research", bpoRows, bpoMono)
	for _, cls := range []string{pricing.BPClassT1BPO, pricing.BPClassT2Invented, pricing.BPClassDropMargin} {
		set.copy[cls] = learnBlueprintBucket("bpc_"+cls, copyRows[cls], copyMono)
	}
	return set
}

func (s *blueprintLearnedSet) logSummary() {
	if s == nil {
		return
	}
	logOne := func(f *bpBucketFit) {
		if f == nil || !f.HasBacktest {
			return
		}
		logging.Infof("true values: blueprint xgoboost %s: comps=%d holdout=%d mae_formula=%.3f mae_model=%.3f use_model=%v",
			f.Name, f.Comps, f.HoldoutN, f.MAEFormula, f.MAEModel, f.UseModel)
	}
	logOne(s.bpo)
	for _, cls := range []string{pricing.BPClassT1BPO, pricing.BPClassT2Invented, pricing.BPClassDropMargin} {
		logOne(s.copy[cls])
	}
}

// Predict returns the monotone xgoboost estimate for a sparse blueprint
// variant when its bucket's model passed chronological holdout gating.
func (s *blueprintLearnedSet) Predict(key pricing.BlueprintKey, inp pricing.BlueprintFormulaInput) (float64, bool) {
	if s == nil {
		return 0, false
	}
	form, ok := pricing.EstimateBlueprintFormula(key, inp)
	if !ok || form.Mark <= 0 {
		return 0, false
	}
	var fit *bpBucketFit
	var x []float64
	if !key.IsCopy {
		fit = s.bpo
		x, ok = bpResearchedBPOFeatures(key, inp)
	} else {
		fit = s.copy[inp.BPClass]
		x, ok = bpCopyFeatures(key, inp)
	}
	if !ok || fit == nil || !fit.UseModel || fit.model == nil {
		return 0, false
	}
	logForm := math.Log(form.Mark)
	predLog := fit.model.PredictWithMargin(x, logForm)
	if math.IsNaN(predLog) || math.IsInf(predLog, 0) {
		return 0, false
	}
	est := math.Exp(predLog)
	lo := form.Mark * bpLearnMinMult
	hi := form.Mark * bpLearnMaxMult
	if est < lo {
		est = lo
	}
	if est > hi {
		est = hi
	}
	if !key.IsCopy && inp.BPOPrice > 0 && est < inp.BPOPrice {
		est = inp.BPOPrice
	}
	return est, true
}
