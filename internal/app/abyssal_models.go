package app

import (
	"fmt"
	"math"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
)

// Tier-1 per-type_id xgoboost models and Tier-2 pooled dimensionless
// family fallbacks, cached by (key, corpus fingerprint, TTL).
type abyssalBatchModels struct {
	app         *Application
	now         time.Time
	families    *abyssalBatchFamilies
	refs        *abyssalBatchRefs
	calibration *abyssalCalibration
	fits        *abyssalBatchFits
	cache       map[string]*abyssalLearned
}

type abyssalRowPriorInput struct {
	rolls map[int64]float64
	zL    float64
	zRec  float64
}

func newAbyssalBatchModels(app *Application, now time.Time, families *abyssalBatchFamilies, refs *abyssalBatchRefs, calibration *abyssalCalibration, fits *abyssalBatchFits) *abyssalBatchModels {
	return &abyssalBatchModels{
		app:         app,
		now:         now,
		families:    families,
		refs:        refs,
		calibration: calibration,
		fits:        fits,
		cache:       map[string]*abyssalLearned{},
	}
}

func (m *abyssalBatchModels) corpusRowsForType(family string, typeID int64) []db.ListAbyssalCorpusByGroupNamesRow {
	all := m.families.corpus[family]
	out := make([]db.ListAbyssalCorpusByGroupNamesRow, 0, len(all))
	for _, r := range all {
		if r.TypeID == typeID {
			out = append(out, r)
		}
	}
	return out
}

func (m *abyssalBatchModels) poolSubtypeOf(typeID int64, family string) string {
	if family != "propulsion_module" {
		return ""
	}
	ref := m.refs.typeRefFor(typeID, family)
	return abyssalPoolSubtype(family, ref.canonBase, ref.canonRange)
}

func (m *abyssalBatchModels) buildLearnRow(spec abyssalFeatureSpec, ref *abyssalTypeRef, c abyssalComp, logM float64) (abyssalLearnRow, abyssalRowPriorInput, bool) {
	var kv []abyssalRollKV
	if json.Unmarshal(c.Rolls, &kv) != nil {
		return abyssalLearnRow{}, abyssalRowPriorInput{}, false
	}
	rolls := make(map[int64]float64, len(kv))
	for _, a := range kv {
		rolls[a.AttributeID] = a.Value
	}
	ladderISK, _, _ := ref.ladder(rolls)
	if ladderISK <= 0 {
		ladderISK = c.LadderValue
	}
	zL := 0.0
	if ladderISK > 0 {
		zL = math.Log(ladderISK / ref.mType)
	}
	zRec := zL
	if recCost, _, ok := ref.recreation(rolls); ok && recCost > 0 {
		zRec = math.Log(recCost / ref.mType)
	}
	mAtSeen := m.refs.mTypeAt(ref, c.FirstSeen)
	if mAtSeen <= 0 {
		return abyssalLearnRow{}, abyssalRowPriorInput{}, false
	}
	row := abyssalLearnRow{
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
	}
	return row, abyssalRowPriorInput{rolls: rolls, zL: zL, zRec: zRec}, true
}

func (m *abyssalBatchModels) fitPooledFamily(family string, excludeTypeID int64, poolSubtype string) *abyssalLearned {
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
	if l, ok := m.cache[key]; ok {
		return l
	}
	famRows := m.families.corpus[family]
	if excludeTypeID > 0 || poolSubtype != "" {
		filtered := make([]db.ListAbyssalCorpusByGroupNamesRow, 0, len(famRows))
		for _, r := range famRows {
			if excludeTypeID > 0 && r.TypeID == excludeTypeID {
				continue
			}
			if poolSubtype != "" && m.poolSubtypeOf(r.TypeID, family) != poolSubtype {
				continue
			}
			filtered = append(filtered, r)
		}
		famRows = filtered
		if excludeTypeID > 0 && len(famRows) < abyssalLearnMinComps {
			m.cache[key] = nil
			return nil
		}
	}
	fp := abyssalCorpusFingerprint(famRows)
	if l, ok := m.app.cachedAbyssalModel(key, fp, m.now); ok {
		m.cache[key] = l
		return l
	}
	weights := m.families.weights[family]
	// Build a representative pooled feature spec across the family/subtype.
	repBase := map[int64]float64{}
	comps := m.calibration.compsFor(family, 0)
	for _, c := range comps {
		if excludeTypeID > 0 && c.TypeID == excludeTypeID {
			continue
		}
		if poolSubtype != "" && m.poolSubtypeOf(c.TypeID, family) != poolSubtype {
			continue
		}
		ref := m.refs.typeRefFor(c.TypeID, family)
		for attr, b := range ref.canonBase {
			if _, ok := repBase[attr]; !ok {
				repBase[attr] = b
			}
		}
	}
	var spec abyssalFeatureSpec
	if excludeTypeID > 0 {
		spec = buildAbyssalPriorFeatureSpec(family, weights, m.refs.highGood, repBase)
	} else {
		spec = buildAbyssalFeatureSpec(family, weights, m.refs.highGood, repBase, true, false)
	}
	var rows []abyssalLearnRow
	if len(weights) > 0 {
		for _, c := range comps {
			if c.Ask <= 0 || (excludeTypeID > 0 && c.TypeID == excludeTypeID) {
				continue
			}
			if poolSubtype != "" && m.poolSubtypeOf(c.TypeID, family) != poolSubtype {
				continue
			}
			ref := m.refs.typeRefFor(c.TypeID, family)
			if ref.mType <= 0 {
				continue
			}
			row, _, ok := m.buildLearnRow(spec, ref, c, math.Log(ref.mType))
			if !ok {
				continue
			}
			rows = append(rows, row)
		}
	}
	l := abyssalLearnModel(rows, spec)
	m.app.storeAbyssalModel(key, fp, m.now, l)
	m.cache[key] = l
	if excludeTypeID == 0 && (poolSubtype == "" || l.Fit.HasBacktest) {
		if m.fits.tier2[family] == nil {
			m.fits.tier2[family] = map[string]abyssalFamilyFitRecord{}
		}
		m.fits.tier2[family][poolSubtype] = l.Fit
	}
	return l
}

func (m *abyssalBatchModels) pooledFallbackFor(family, poolSub string) *abyssalLearned {
	if poolSub == "unknown" {
		return &abyssalLearned{}
	}
	pf := m.fitPooledFamily(family, 0, poolSub)
	if poolSub != "" && (pf == nil || !pf.Fit.UseModel) {
		if wf := m.fitPooledFamily(family, 0, ""); wf != nil && wf.Fit.UseModel {
			return wf
		}
	}
	return pf
}

func (m *abyssalBatchModels) modelForType(typeID int64, family string) *abyssalLearned {
	poolSub := m.poolSubtypeOf(typeID, family)
	key := fmt.Sprintf("type:%d", typeID)
	if l, ok := m.cache[key]; ok {
		if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
			return l
		}
		m.fits.stale[typeID] = true
		return m.pooledFallbackFor(family, poolSub)
	}
	typeRows := m.corpusRowsForType(family, typeID)
	if len(typeRows) < abyssalLearnMinComps {
		m.fits.stale[typeID] = true
		return m.pooledFallbackFor(family, poolSub)
	}
	fp := abyssalCorpusFingerprint(typeRows)
	if l, fittedAt, ok := m.app.cachedAbyssalModelWithTime(key, fp, m.now); ok {
		m.cache[key] = l
		if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
			if m.app.persistedAbyssalTypeFP(typeID) != m.fits.current[family] {
				m.fits.byType[typeID] = abyssalTypeFitEntry{family: family, fp: m.fits.current[family], fittedAt: fittedAt, fit: l.Fit}
			}
			return l
		}
		m.fits.stale[typeID] = true
		return m.pooledFallbackFor(family, poolSub)
	}
	ref := m.refs.typeRefFor(typeID, family)
	weights := m.families.weights[family]
	standaloneSpec := buildAbyssalFeatureSpec(family, weights, m.refs.highGood, ref.canonBase, false, false)
	var rows []abyssalLearnRow
	var priorInputs []abyssalRowPriorInput
	var logM float64
	if len(weights) > 0 && ref.mType > 0 {
		logM = math.Log(ref.mType)
		for _, c := range m.calibration.compsFor(family, 0) {
			if c.TypeID != typeID || c.Ask <= 0 {
				continue
			}
			row, pin, ok := m.buildLearnRow(standaloneSpec, ref, c, logM)
			if !ok {
				continue
			}
			priorInputs = append(priorInputs, pin)
			rows = append(rows, row)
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
		for _, r := range m.families.corpus[family] {
			if r.TypeID == typeID {
				continue
			}
			if poolSub != "" && m.poolSubtypeOf(r.TypeID, family) != poolSub {
				continue
			}
			siblingRows++
		}
		if siblingRows >= abyssalLearnMinComps {
			if famPrior := m.fitPooledFamily(family, typeID, poolSub); famPrior != nil && famPrior.Fit.UseModel {
				priorSpec := buildAbyssalFeatureSpec(family, weights, m.refs.highGood, ref.canonBase, false, true)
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
	m.app.storeAbyssalModel(key, fp, m.now, l)
	m.cache[key] = l
	if l.Fit.UseModel || l.Fit.Comps >= abyssalLearnMinComps {
		m.fits.tier1[family] = append(m.fits.tier1[family], l.Fit)
		m.fits.byType[typeID] = abyssalTypeFitEntry{family: family, fp: m.fits.current[family], fittedAt: m.now, fit: l.Fit}
		return l
	}
	m.fits.stale[typeID] = true
	return m.pooledFallbackFor(family, poolSub)
}
