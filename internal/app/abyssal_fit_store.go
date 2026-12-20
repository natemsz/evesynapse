package app

import (
	"context"
	"database/sql"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

type abyssalTypeFitEntry struct {
	family   string
	fp       string
	fittedAt time.Time
	fit      abyssalFamilyFitRecord
}

// A batch can fit individual types, pooled families or both.
// Only publish a fingerprint in memory after its database write succeeds.
type abyssalBatchFits struct {
	tier1     map[string][]abyssalFamilyFitRecord
	tier2     map[string]map[string]abyssalFamilyFitRecord
	byType    map[int64]abyssalTypeFitEntry
	stale     map[int64]bool
	current   map[string]string
	persisted map[string]string
}

func (app *Application) newAbyssalBatchFits(ctx context.Context, corpus map[string][]db.ListAbyssalCorpusByGroupNamesRow) *abyssalBatchFits {
	b := &abyssalBatchFits{
		tier1:     make(map[string][]abyssalFamilyFitRecord),
		tier2:     make(map[string]map[string]abyssalFamilyFitRecord),
		byType:    make(map[int64]abyssalTypeFitEntry),
		stale:     make(map[int64]bool),
		current:   make(map[string]string),
		persisted: make(map[string]string),
	}
	for family, rows := range corpus {
		b.current[family] = abyssalFamilyModelFingerprint(family, abyssalCorpusFingerprint(rows))
		if fit, err := app.queries.GetAbyssalFamilyFit(ctx, family); err == nil {
			b.persisted[family] = fit.ModelFingerprint
		}
	}
	return b
}

func (b *abyssalBatchFits) fingerprint(family string) string {
	if len(b.tier1[family]) == 0 && len(b.tier2[family]) == 0 && b.persisted[family] != "" {
		return b.persisted[family]
	}
	return b.current[family]
}

// Combine fresh Tier-1 and Tier-2 fits without double-counting:
// when Tier-1 type fits exist for a family, aggregate only Tier-1 fits;
// otherwise use Tier-2 fits (preferring whole-family "" if present over
// summing overlapping subtype pools).
func (b *abyssalBatchFits) familyFits() map[string][]abyssalFamilyFitRecord {
	freshFitsByFamily := map[string][]abyssalFamilyFitRecord{}
	for fam, fits := range b.tier1 {
		if len(fits) > 0 {
			freshFitsByFamily[fam] = fits
		}
	}
	for fam, subMap := range b.tier2 {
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
	return freshFitsByFamily
}

func aggregateAbyssalFits(fits []abyssalFamilyFitRecord) abyssalFamilyFitRecord {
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
	return agg
}

func (app *Application) storeAbyssalFits(ctx context.Context, b *abyssalBatchFits, now time.Time) {
	q := app.queries
	for fam, fits := range b.familyFits() {
		agg := aggregateAbyssalFits(fits)
		nf := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: agg.HasBacktest} }
		nfs := func(v float64) sql.NullFloat64 { return sql.NullFloat64{Float64: v, Valid: agg.HasSalesBacktest} }
		if err := q.UpsertAbyssalFamilyFit(ctx, db.UpsertAbyssalFamilyFitParams{
			Family: fam, Comps: int64(agg.Comps), NEff: agg.NEff,
			HoldoutN: int64(agg.HoldoutN), SalesN: int64(agg.SalesN),
			MaeLadder: nf(agg.MAELadder), MaeModel: nf(agg.MAEModel), BiasModel: nf(agg.BiasModel),
			UseModel: agg.UseModel, FittedAt: now, ModelFingerprint: b.current[fam],
			HoldoutSalesN: int32(agg.HoldoutSalesN), MaeSales: nfs(agg.MAESales), BiasSales: nfs(agg.BiasSales),
		}); err != nil {
			logging.Errorf("worker: abyssal scoring: store fit %s: %v", fam, err)
		} else {
			app.setAbyssalFamilyFP(fam, b.current[fam])
		}
	}
	for typeID, entry := range b.byType {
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
	for typeID := range b.stale {
		if _, ok := b.byType[typeID]; ok {
			continue
		}
		if err := q.DeleteAbyssalTypeFit(ctx, typeID); err != nil {
			logging.Errorf("worker: abyssal scoring: clear stale type fit %d: %v", typeID, err)
		} else {
			app.clearAbyssalTypeFP(typeID)
		}
	}
}
