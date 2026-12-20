package app

import (
	"context"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

type abyssalBatchFamilies struct {
	byType  map[int64]string
	weights map[string][]db.AbyssalFamilyWeight
	corpus  map[string][]db.ListAbyssalCorpusByGroupNamesRow
}

// Use the mutated type's SDE group. The stored family may still be
// empty because this scoring pass is responsible for writing it.
func (app *Application) loadAbyssalBatchFamilies(ctx context.Context, due []db.ListAbyssalItemsDueScoringRow, cache map[string][]db.ListAbyssalCorpusByGroupNamesRow) (*abyssalBatchFamilies, error) {
	weights, err := app.queries.ListAllAbyssalFamilyWeights(ctx)
	if err != nil {
		return nil, err
	}
	batch := &abyssalBatchFamilies{
		byType:  make(map[int64]string),
		weights: make(map[string][]db.AbyssalFamilyWeight),
		corpus:  make(map[string][]db.ListAbyssalCorpusByGroupNamesRow),
	}
	canonByKey := make(map[string]string)
	for _, w := range weights {
		batch.weights[w.Family] = append(batch.weights[w.Family], w)
		canonByKey[abyssalFamilyKey(w.Family)] = w.Family
	}
	names := make(map[string]string)
	family := func(group string) string {
		if name, ok := names[group]; ok {
			return name
		}
		slug := abyssalSlug(group)
		if canon, ok := canonByKey[abyssalFamilyKey(slug)]; ok {
			slug = canon
		}
		names[group] = slug
		return slug
	}

	typeIDs := make([]int64, 0, len(due))
	for _, item := range due {
		typeIDs = append(typeIDs, item.TypeID)
	}
	if rows, err := app.queries.ListTypeGroupNames(ctx, typeIDs); err == nil {
		for _, row := range rows {
			batch.byType[row.TypeID] = family(row.Name)
		}
	}

	add := func(rows []db.ListAbyssalCorpusByGroupNamesRow) {
		for _, row := range rows {
			name := names[row.GroupName]
			batch.corpus[name] = append(batch.corpus[name], row)
		}
	}
	delete(names, "")
	missing := make([]string, 0, len(names))
	for group := range names {
		if _, ok := cache[group]; !ok {
			missing = append(missing, group)
		}
	}
	if len(missing) > 0 {
		rows, err := app.abyssalCorpus(ctx, missing)
		if err != nil {
			logging.Errorf("worker: abyssal scoring: corpus: %v", err)
		} else if cache == nil {
			add(rows)
		} else {
			// Cache empty groups too. Leave failed reads eligible for retry.
			for _, group := range missing {
				cache[group] = nil
			}
			for _, row := range rows {
				cache[row.GroupName] = append(cache[row.GroupName], row)
			}
		}
	}
	if cache != nil {
		for group := range names {
			add(cache[group])
		}
	}
	return batch, nil
}
