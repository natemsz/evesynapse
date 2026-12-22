package app

import (
	"context"
	"math"
	"sort"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

type abyssalDailyMark struct {
	day  string
	mark float64
}

type abyssalBatchRefs struct {
	app              *Application
	ctx              context.Context
	now              time.Time
	due              []db.ListAbyssalItemsDueScoringRow
	families         *abyssalBatchFamilies
	rangesByMutator  map[int64]map[int64]abyssalRange
	baseBySource     map[int64]map[int64]float64
	mutatorsByType   map[int64][]int64
	sourcesByMutator map[int64][]int64
	mappingsByType   map[int64][]db.ListAbyssalMappingsForResultingTypesRow
	highGood         map[int64]bool
	ladderBySource   map[int64][]int64
	priceByType      map[int64]float64
	typeRefs         map[int64]*abyssalTypeRef
	dailyMarks       map[int64][]abyssalDailyMark
	dailyLoaded      map[int64]bool
	sinceDay         string
}

func (app *Application) newAbyssalBatchRefs(ctx context.Context, due []db.ListAbyssalItemsDueScoringRow, families *abyssalBatchFamilies, now time.Time) *abyssalBatchRefs {
	r := &abyssalBatchRefs{
		app:              app,
		ctx:              ctx,
		now:              now,
		due:              due,
		families:         families,
		rangesByMutator:  map[int64]map[int64]abyssalRange{},
		baseBySource:     map[int64]map[int64]float64{},
		mutatorsByType:   map[int64][]int64{},
		sourcesByMutator: map[int64][]int64{},
		mappingsByType:   map[int64][]db.ListAbyssalMappingsForResultingTypesRow{},
		highGood:         map[int64]bool{},
		ladderBySource:   map[int64][]int64{},
		priceByType:      map[int64]float64{},
		typeRefs:         map[int64]*abyssalTypeRef{},
		dailyMarks:       map[int64][]abyssalDailyMark{},
		dailyLoaded:      map[int64]bool{},
		sinceDay:         now.AddDate(0, 0, -180).UTC().Format("2006-01-02"),
	}
	r.loadMappings()
	r.loadHighGood()
	r.loadLadders()
	r.loadPrices()
	return r
}

func (r *abyssalBatchRefs) rangesFor(mutator int64) map[int64]abyssalRange {
	if m, ok := r.rangesByMutator[mutator]; ok {
		return m
	}
	m := map[int64]abyssalRange{}
	if rows, err := r.app.queries.ListAbyssalRangesForMutator(r.ctx, mutator); err == nil {
		for _, row := range rows {
			m[row.AttributeID] = abyssalRange{MinMult: row.MinMult, MaxMult: row.MaxMult}
		}
	}
	r.rangesByMutator[mutator] = m
	return m
}

func (r *abyssalBatchRefs) baseFor(source int64) map[int64]float64 {
	if m, ok := r.baseBySource[source]; ok {
		return m
	}
	m := map[int64]float64{}
	if rows, err := r.app.queries.ListSDETypeAttributes(r.ctx, source); err == nil {
		for _, row := range rows {
			m[row.AttributeID] = row.Value
		}
	}
	r.baseBySource[source] = m
	return m
}

// Every mutaplasmid grade seen producing a mutated type: the
// recreation paths beyond the grade this item was rolled with.
func (r *abyssalBatchRefs) mutatorsFor(typeID, own int64) []int64 {
	ms, ok := r.mutatorsByType[typeID]
	if !ok {
		if rows, err := r.app.queries.ListAbyssalMutatorsForType(r.ctx, typeID); err == nil {
			ms = rows
		}
		r.mutatorsByType[typeID] = ms
	}
	for _, m := range ms {
		if m == own {
			return ms
		}
	}
	return append([]int64{own}, ms...)
}

func (r *abyssalBatchRefs) sourcesFor(mutator int64) []int64 {
	if s, ok := r.sourcesByMutator[mutator]; ok {
		return s
	}
	var s []int64
	if rows, err := r.app.queries.ListAbyssalSourcesForMutator(r.ctx, mutator); err == nil {
		s = rows
	}
	r.sourcesByMutator[mutator] = s
	return s
}

// SDE mappings for every mutated type_id touched by the batch or its
// family corpora: exact (mutator_type_id, applicable_type_id) pairs
// that guarantee size-pure ladders and provenance-free type anchors.
func (r *abyssalBatchRefs) loadMappings() {
	resSet := map[int64]bool{}
	for _, it := range r.due {
		if it.TypeID > 0 {
			resSet[it.TypeID] = true
		}
	}
	for _, rows := range r.families.corpus {
		for _, row := range rows {
			if row.TypeID > 0 {
				resSet[row.TypeID] = true
			}
		}
	}
	if len(resSet) == 0 {
		return
	}
	resIDs := make([]int64, 0, len(resSet))
	for id := range resSet {
		resIDs = append(resIDs, id)
	}
	if rows, err := r.app.queries.ListAbyssalMappingsForResultingTypes(r.ctx, resIDs); err == nil {
		for _, row := range rows {
			r.mappingsByType[row.ResultingTypeID] = append(r.mappingsByType[row.ResultingTypeID], row)
		}
	} else {
		logging.Errorf("worker: abyssal scoring: mappings: %v", err)
	}
}

// Attribute directions across everything the batch can touch.
func (r *abyssalBatchRefs) loadHighGood() {
	attrIDs := map[int64]bool{}
	for _, weights := range r.families.weights {
		for _, w := range weights {
			attrIDs[w.AttributeID] = true
		}
	}
	for _, it := range r.due {
		for attr := range r.rangesFor(it.MutatorTypeID) {
			attrIDs[attr] = true
		}
	}
	for _, ms := range r.mappingsByType {
		seenMut := map[int64]bool{}
		for _, m := range ms {
			if seenMut[m.MutatorTypeID] {
				continue
			}
			seenMut[m.MutatorTypeID] = true
			for attr := range r.rangesFor(m.MutatorTypeID) {
				attrIDs[attr] = true
			}
		}
	}
	if len(attrIDs) == 0 {
		return
	}
	ids := make([]int64, 0, len(attrIDs))
	for id := range attrIDs {
		ids = append(ids, id)
	}
	if rows, err := r.app.queries.ListSDEAttributeTypesByIDs(r.ctx, ids); err == nil {
		for _, row := range rows {
			r.highGood[row.AttributeID] = row.HighIsGood != 0
		}
	}
}

// Ordinary modules in the same SDE group as each due/corpus source:
// captures officer/deadspace rungs that are not directly rollable in
// abyssal_mappings, filtered strictly by size class.
func (r *abyssalBatchRefs) loadLadders() {
	srcSet := map[int64]bool{}
	for _, it := range r.due {
		if it.SourceTypeID > 0 {
			srcSet[it.SourceTypeID] = true
		}
	}
	for _, rows := range r.families.corpus {
		for _, row := range rows {
			if row.SourceTypeID > 0 {
				srcSet[row.SourceTypeID] = true
			}
		}
	}
	if len(srcSet) == 0 {
		return
	}
	ids := make([]int64, 0, len(srcSet))
	for id := range srcSet {
		ids = append(ids, id)
	}
	rows, err := r.app.queries.ListAbyssalLadderTypes(r.ctx, ids)
	if err != nil {
		logging.Errorf("worker: abyssal scoring: ladder: %v", err)
	}
	for _, row := range rows {
		r.ladderBySource[row.SourceTypeID] = append(r.ladderBySource[row.SourceTypeID], row.TypeID)
		r.baseFor(row.TypeID)
	}
}

// Prices for everything the math can anchor on: due items' sources
// and mutators, SDE applicable bases and mutators, ladder rungs, and
// corpus comps' sources. One AppraiseLines call, house order.
func (r *abyssalBatchRefs) loadPrices() {
	priceTypes := map[int64]bool{}
	for _, rungs := range r.ladderBySource {
		for _, t := range rungs {
			priceTypes[t] = true
		}
	}
	for _, ms := range r.mappingsByType {
		for _, m := range ms {
			priceTypes[m.MutatorTypeID] = true
			priceTypes[m.ApplicableTypeID] = true
			r.rangesFor(m.MutatorTypeID)
			r.baseFor(m.ApplicableTypeID)
		}
	}
	for _, it := range r.due {
		priceTypes[it.SourceTypeID] = true
		for _, m := range r.mutatorsFor(it.TypeID, it.MutatorTypeID) {
			priceTypes[m] = true
			r.rangesFor(m)
			for _, src := range r.sourcesFor(m) {
				priceTypes[src] = true
				r.baseFor(src)
			}
		}
	}
	for _, rows := range r.families.corpus {
		for _, row := range rows {
			priceTypes[row.SourceTypeID] = true
			priceTypes[row.MutatorTypeID] = true
		}
	}
	lines := make([]module.AppraisalLine, 0, len(priceTypes))
	for id := range priceTypes {
		if id > 0 {
			lines = append(lines, module.AppraisalLine{TypeID: id, Quantity: 1, Included: true})
		}
	}
	if len(lines) == 0 {
		return
	}
	if priced, err := r.app.AppraiseLines(r.ctx, lines); err == nil {
		for _, l := range priced.Lines {
			if l.Priced {
				r.priceByType[l.TypeID] = l.UnitPrice
			}
		}
	} else {
		logging.Errorf("worker: abyssal scoring: prices: %v", err)
	}
}

func (r *abyssalBatchRefs) typeRefFor(typeID int64, family string) *abyssalTypeRef {
	if ref, ok := r.typeRefs[typeID]; ok {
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

	if ms := r.mappingsByType[typeID]; len(ms) > 0 {
		for _, m := range ms {
			baseSet[m.ApplicableTypeID] = true
			mutSet[m.MutatorTypeID] = true
			pathSet[pairKey{m.MutatorTypeID, m.ApplicableTypeID}] = true
		}
	} else {
		// Fallback when abyssal_mappings is unpopulated (e.g. unit tests):
		// gather observed sources and mutators for this type_id deterministically.
		for _, it := range r.due {
			if it.TypeID == typeID {
				if it.SourceTypeID > 0 {
					baseSet[it.SourceTypeID] = true
				}
				for _, m := range r.mutatorsFor(typeID, it.MutatorTypeID) {
					mutSet[m] = true
					for _, src := range r.sourcesFor(m) {
						baseSet[src] = true
						pathSet[pairKey{m, src}] = true
					}
				}
			}
		}
		for _, row := range r.families.corpus[family] {
			if row.TypeID == typeID {
				if row.SourceTypeID > 0 {
					baseSet[row.SourceTypeID] = true
				}
				if row.MutatorTypeID > 0 {
					mutSet[row.MutatorTypeID] = true
				}
				if row.MutatorTypeID > 0 && row.SourceTypeID > 0 {
					pathSet[pairKey{row.MutatorTypeID, row.SourceTypeID}] = true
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
		for attr, v := range r.baseFor(sid) {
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
		for attr, rng := range r.rangesFor(mid) {
			if cur, ok := ref.canonRange[attr]; ok {
				if rng.MinMult < cur.MinMult {
					cur.MinMult = rng.MinMult
				}
				if rng.MaxMult > cur.MaxMult {
					cur.MaxMult = rng.MaxMult
				}
				ref.canonRange[attr] = cur
			} else {
				ref.canonRange[attr] = rng
			}
		}
	}

	ref.canonIn = abyssalScoringInputs{
		Family:   family,
		Ranges:   ref.canonRange,
		Base:     ref.canonBase,
		HighGood: r.highGood,
		Weights:  abyssalRolledWeights(r.families.weights[family], ref.canonRange),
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
			BaseTypical:    r.priceByType[pk.src],
			Base:           r.baseFor(pk.src),
			MutatorTypeID:  pk.mut,
			MutatorTypical: r.priceByType[pk.mut],
			Ranges:         r.rangesFor(pk.mut),
		})
	}

	// Size-pure ordinary ladder rungs: all applicable bases plus any
	// same-group ordinary module (e.g. officer) matching this type's size class.
	rungCandidates := map[int64]bool{}
	for _, sid := range baseIDs {
		rungCandidates[sid] = true
		for _, t := range r.ladderBySource[sid] {
			rungCandidates[t] = true
		}
	}
	rungIDs := make([]int64, 0, len(rungCandidates))
	for id := range rungCandidates {
		rungIDs = append(rungIDs, id)
	}
	sort.Slice(rungIDs, func(i, j int) bool { return rungIDs[i] < rungIDs[j] })
	for _, t := range rungIDs {
		vals := r.baseFor(t)
		if !baseSet[t] && !abyssalSameSize(ref.canonIn, vals) {
			continue
		}
		if ri, ok := abyssalLadderIndex(ref.canonIn, vals); ok {
			ref.rawRungs = append(ref.rawRungs, abyssalRung{
				TypeID: t,
				Price:  r.priceByType[t],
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
		if p := r.priceByType[sid]; p > 0 {
			logSum += math.Log(p)
			mIDs = append(mIDs, sid)
		}
	}
	if len(mIDs) < 2 {
		for _, rung := range ref.rawRungs {
			if rung.Price > 0 && !baseSet[rung.TypeID] {
				logSum += math.Log(rung.Price)
				mIDs = append(mIDs, rung.TypeID)
			}
		}
	}
	if len(mIDs) == 0 {
		for _, mid := range mutIDs {
			if p := r.priceByType[mid]; p > 0 {
				logSum += math.Log(p)
				mIDs = append(mIDs, mid)
			}
		}
	}
	if len(mIDs) > 0 {
		ref.mType = math.Exp(logSum / float64(len(mIDs)))
		ref.mTypeIDs = mIDs
	}

	r.typeRefs[typeID] = ref
	return ref
}

// Historical M_type(day): lazily loads Forge daily marks for each base type
// so weeks-old asks normalize against the market basket on the day they
// were first listed instead of today's live basket.
func (r *abyssalBatchRefs) mTypeAt(ref *abyssalTypeRef, seen time.Time) float64 {
	if ref == nil || ref.mType <= 0 || len(ref.mTypeIDs) == 0 || seen.IsZero() || r.now.Sub(seen) < 24*time.Hour {
		if ref == nil {
			return 0
		}
		return ref.mType
	}
	var missing []int64
	for _, id := range ref.mTypeIDs {
		if !r.dailyLoaded[id] {
			missing = append(missing, id)
			r.dailyLoaded[id] = true
		}
	}
	if len(missing) > 0 {
		if rows, err := r.app.queries.ListMarketDailyMarksForTypes(r.ctx, db.ListMarketDailyMarksForTypesParams{
			RegionID: 10000002, // The Forge
			TypeIds:  missing,
			SinceDay: r.sinceDay,
		}); err == nil {
			for _, row := range rows {
				r.dailyMarks[row.TypeID] = append(r.dailyMarks[row.TypeID], abyssalDailyMark{day: row.Day, mark: row.Mark})
			}
		}
	}
	day := seen.UTC().Format("2006-01-02")
	logRatioSum := 0.0
	matched := 0
	for _, id := range ref.mTypeIDs {
		pts := r.dailyMarks[id]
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

// Phase one: score every due item in memory, so the corpus an item is
// priced against already carries this batch's fresh scores rather than
// last cycle's.
func (r *abyssalBatchRefs) scoreDue() ([]abyssalScoredItem, map[int64]float64) {
	entries := make([]abyssalScoredItem, 0, len(r.due))
	batchScores := map[int64]float64{}
	for _, it := range r.due {
		family := r.families.byType[it.TypeID]
		var rollList []abyssalRollKV
		if err := json.Unmarshal(it.Attributes, &rollList); err != nil {
			continue
		}
		rolls := make(map[int64]float64, len(rollList))
		for _, kv := range rollList {
			rolls[kv.AttributeID] = kv.Value
		}
		ranges := r.rangesFor(it.MutatorTypeID)
		in := abyssalScoringInputs{
			Family:   family,
			Rolls:    rolls,
			Ranges:   ranges,
			Base:     r.baseFor(it.SourceTypeID),
			HighGood: r.highGood,
			Weights:  abyssalRolledWeights(r.families.weights[family], ranges),
		}
		sc := scoreAbyssal(in)
		entries = append(entries, abyssalScoredItem{it: it, family: family, rolls: rolls, sc: sc})
		if sc.HasScore {
			batchScores[it.ItemID] = sc.Score
		}
	}
	return entries, batchScores
}

// Merge canonBase beneath rolls so missing unrolled attributes never
// leak source provenance while rolled attributes dominate.
func (ref *abyssalTypeRef) effectiveRolls(rolls map[int64]float64) map[int64]float64 {
	eff := make(map[int64]float64, len(ref.canonBase)+len(rolls))
	for k, v := range ref.canonBase {
		eff[k] = v
	}
	for k, v := range rolls {
		eff[k] = v
	}
	return eff
}

func (ref *abyssalTypeRef) ladder(rolls map[int64]float64) (ladderISK, index float64, hasIndex bool) {
	if ref == nil || len(ref.canonIn.Weights) == 0 {
		return 0, 0, false
	}
	eff := ref.effectiveRolls(rolls)
	index, hasIndex = abyssalLadderIndex(ref.canonIn, eff)
	if !hasIndex {
		return 0, 0, false
	}
	if logV, _, _, _, _, ok := abyssalLadderPrice(index, ref.rungs); ok {
		return math.Exp(logV), index, true
	}
	return 0, index, true
}

func (ref *abyssalTypeRef) recreation(rolls map[int64]float64) (cost, attempts float64, ok bool) {
	if ref == nil || len(ref.canonIn.Weights) == 0 || len(ref.paths) == 0 {
		return 0, 0, false
	}
	eff := ref.effectiveRolls(rolls)
	in := ref.canonIn
	in.Rolls = eff
	sc := scoreAbyssal(in)
	return abyssalRecreationCost(sc, ref.canonIn, eff, ref.paths, ref.residual)
}
