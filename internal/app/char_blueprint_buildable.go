package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// Blueprint buildability: for every blueprint an
// account's characters own, whether one manufacturing run can start
// right now. Skills: every skill the blueprint asks for, trained to
// its level. Materials: one run's direct inputs at the blueprint's
// ME. Two verdicts: the owner's (its skills, its own hangars) and the
// account's (any character's skills, every hangar pooled). The
// worker folds them from the stored snapshots; the Blueprints page
// only reads them.

// blueprintBuildableBatchSize bounds each bulk UNNEST upsert chunk
// inside the fold transaction.
const blueprintBuildableBatchSize = 500

// buildPilot is one character's side of a fold: its trained skills
// and its stock.
type buildPilot struct {
	trained map[int64]int
	stock   map[int64]int64
}

// buildCheck is one verdict: whether the skills and materials are
// there, and what is missing.
type buildCheck struct {
	Skills, Mats bool
	Missing      string // "Mechanical Engineering IV, Industry V"
	Short        int64  // materials short of one run
}

// blueprintVerdict is one owned blueprint's two verdicts.
type blueprintVerdict struct {
	CharacterID, ItemID, TypeID, ME, TE, Quantity, Runs int64
	TotalMats                                           int64
	Own, Any                                            buildCheck
}

// checkBuild judges one blueprint (at its ME) against one set of
// trained skills and one stock.
func checkBuild(me int64, inputs []db.SdeBlueprintMaterial, reqs []db.SdeBlueprintSkill,
	trained map[int64]int, stock map[int64]int64, skillName func(int64) string) buildCheck {
	c := buildCheck{Skills: true}
	var missing []string
	for _, s := range reqs {
		if trained[s.SkillTypeID] < int(s.Level) {
			c.Skills = false
			missing = append(missing, skillName(s.SkillTypeID)+" "+esi.RomanLevel(int(s.Level)))
		}
	}
	c.Missing = strings.Join(missing, ", ")
	for _, m := range inputs {
		perRun := max(int64(math.Ceil(float64(m.Quantity)*(1-float64(me)/100))), 1)
		if stock[m.MaterialTypeID] < perRun {
			c.Short++
		}
	}
	c.Mats = c.Short == 0
	return c
}

// foldBlueprintBuildable judges every owned blueprint for its owner
// and for the account. The account's skills verdict is the best
// character's (fewest missing skills); its materials verdict reads
// the pooled stock. Blueprints with no manufacturing materials in
// the static data (formulas, unknown types) get no verdict.
func foldBlueprintBuildable(owned map[int64]esi.Blueprints, pilots map[int64]buildPilot, pooled map[int64]int64,
	mats map[int64][]db.SdeBlueprintMaterial, reqs map[int64][]db.SdeBlueprintSkill,
	skillName func(int64) string) []blueprintVerdict {
	ids := slices.Sorted(maps.Keys(pilots))
	var out []blueprintVerdict
	for charID, bps := range owned {
		for _, bp := range bps {
			inputs := mats[bp.TypeID]
			if len(inputs) == 0 {
				continue
			}
			v := blueprintVerdict{CharacterID: charID, ItemID: bp.ItemID, TypeID: bp.TypeID, ME: bp.MaterialEfficiency, TE: bp.TimeEfficiency, Quantity: bp.Quantity, Runs: bp.Runs, TotalMats: int64(len(inputs))}
			p := pilots[charID]
			v.Own = checkBuild(bp.MaterialEfficiency, inputs, reqs[bp.TypeID], p.trained, p.stock, skillName)
			v.Any = checkBuild(bp.MaterialEfficiency, inputs, reqs[bp.TypeID], p.trained, pooled, skillName)
			if !v.Any.Skills {
				for _, id := range ids {
					c := checkBuild(bp.MaterialEfficiency, nil, reqs[bp.TypeID], pilots[id].trained, nil, skillName)
					if c.Skills {
						v.Any.Skills, v.Any.Missing = true, ""
						break
					}
					if strings.Count(c.Missing, ",") < strings.Count(v.Any.Missing, ",") {
						v.Any.Missing = c.Missing
					}
				}
			}
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b blueprintVerdict) int {
		return cmp.Or(cmp.Compare(a.CharacterID, b.CharacterID), cmp.Compare(a.ItemID, b.ItemID))
	})
	if len(out) > 1 {
		dedup := out[:1]
		for _, v := range out[1:] {
			prev := dedup[len(dedup)-1]
			if v.CharacterID == prev.CharacterID && v.ItemID == prev.ItemID {
				continue
			}
			dedup = append(dedup, v)
		}
		out = dedup
	}
	return out
}

// blueprintBuildableFoldKey hashes every input that affects an
// account's blueprint buildability verdicts: its sorted character
// roster, every character's blueprint/asset/skill snapshot timestamp,
// and the active SDE import stamp.
func blueprintBuildableFoldKey(charIDs []int64, stamps []db.ListSnapshotStampsRow, sdeStamp string) string {
	sortedStamps := append([]db.ListSnapshotStampsRow(nil), stamps...)
	slices.SortFunc(sortedStamps, func(a, b db.ListSnapshotStampsRow) int {
		return cmp.Or(cmp.Compare(a.CharacterID, b.CharacterID), cmp.Compare(a.Kind, b.Kind))
	})
	h := sha256.New()
	h.Write([]byte("chars:"))
	for i, id := range charIDs {
		if i > 0 {
			h.Write([]byte{','})
		}
		h.Write([]byte(strconv.FormatInt(id, 10)))
	}
	h.Write([]byte(";stamps:"))
	for i, s := range sortedStamps {
		if i > 0 {
			h.Write([]byte{','})
		}
		h.Write([]byte(strconv.FormatInt(s.CharacterID, 10)))
		h.Write([]byte{':'})
		h.Write([]byte(s.Kind))
		h.Write([]byte{'='})
		h.Write([]byte(s.FetchedAt.UTC().Format(time.RFC3339Nano)))
	}
	h.Write([]byte(";sde:"))
	h.Write([]byte(sdeStamp))
	return "v2:" + hex.EncodeToString(h.Sum(nil))
}

// blueprintBuildableInputs reads the account's character roster and
// blueprint/asset/skill snapshot stamps and returns its fold key.
func (app *Application) blueprintBuildableInputs(ctx context.Context, userID int64) (charIDs []int64, key string, hasBlueprints, ok bool) {
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || len(chars) == 0 {
		return nil, "", false, false
	}
	charIDs = make([]int64, len(chars))
	for i, c := range chars {
		charIDs[i] = c.CharacterID
	}
	slices.Sort(charIDs)

	kinds := []string{esi.SnapBlueprints, esi.SnapAssets, esi.SnapSkills}
	stamps, err := app.queries.ListSnapshotStamps(ctx, db.ListSnapshotStampsParams{CharacterIds: charIDs, Kinds: kinds})
	if err != nil {
		logging.Errorf("worker: blueprint buildable stamps for user %d: %v", userID, err)
		return nil, "", false, false
	}
	for _, s := range stamps {
		if s.Kind == esi.SnapBlueprints {
			hasBlueprints = true
			break
		}
	}
	if !hasBlueprints {
		return charIDs, "", false, true
	}
	sdeStamp, _ := app.sdeMeta(ctx, "imported_at")
	key = blueprintBuildableFoldKey(charIDs, stamps, sdeStamp)
	return charIDs, key, true, true
}

// blueprintBuildableUpToDate reports whether the stored fold already
// matches key.
func (app *Application) blueprintBuildableUpToDate(ctx context.Context, userID int64, key string) (upToDate, ok bool) {
	fold, err := app.queries.GetBlueprintBuildableFold(ctx, userID)
	if err == nil {
		return fold.Characters == key, true
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, true
	}
	logging.Errorf("worker: blueprint buildable fold for user %d: %v", userID, err)
	return false, false
}

// refreshBlueprintBuildable folds the verdicts for the account that
// owns ch, when any of its characters' blueprint, asset or skill
// snapshots moved or its characters changed. Concurrent refreshes of
// alts on the same account serialize on a per-user lock with a
// double-checked fold lookup so only one fold runs per change.
// Best-effort like the asset values fold beside it: a failure logs
// and leaves the last verdicts in place.
func (app *Application) refreshBlueprintBuildable(ctx context.Context, ch db.Character) {
	if ch.UserID == 0 {
		return
	}
	_, key, hasBlueprints, ok := app.blueprintBuildableInputs(ctx, ch.UserID)
	if !ok || !hasBlueprints {
		return
	}
	if upToDate, ok := app.blueprintBuildableUpToDate(ctx, ch.UserID, key); !ok {
		return
	} else if upToDate {
		app.recordBlueprintFoldResult(true)
		return
	}

	unlock := app.blueprintFoldLocks.lock(ch.UserID)
	defer unlock()

	// Double-check under the per-user lock in case an alt just folded
	// while we waited.
	charIDs, key, hasBlueprints, ok := app.blueprintBuildableInputs(ctx, ch.UserID)
	if !ok || !hasBlueprints {
		return
	}
	if upToDate, ok := app.blueprintBuildableUpToDate(ctx, ch.UserID, key); !ok {
		return
	} else if upToDate {
		app.recordBlueprintFoldResult(true)
		return
	}

	owned := make(map[int64]esi.Blueprints)
	pilots := make(map[int64]buildPilot, len(charIDs))
	pooled := make(map[int64]int64)
	typeSet := make(map[int64]bool)
	for _, id := range charIDs {
		p := buildPilot{trained: map[int64]int{}, stock: map[int64]int64{}}
		var bps esi.Blueprints
		if app.LoadSnapshot(ctx, id, esi.SnapBlueprints, &bps) {
			owned[id] = bps
			for _, bp := range bps {
				typeSet[bp.TypeID] = true
			}
		}
		var assets []esi.Asset
		if app.LoadSnapshot(ctx, id, esi.SnapAssets, &assets) {
			for _, a := range assets {
				if a.Quantity > 0 {
					p.stock[a.TypeID] += a.Quantity
					pooled[a.TypeID] += a.Quantity
				}
			}
		}
		var skills esi.Skills
		if app.LoadSnapshot(ctx, id, esi.SnapSkills, &skills) {
			for _, s := range skills.Skills {
				p.trained[s.SkillID] = s.TrainedSkillLevel
			}
		}
		pilots[id] = p
	}
	typeIDs := make([]int64, 0, len(typeSet))
	for id := range typeSet {
		typeIDs = append(typeIDs, id)
	}
	mats := make(map[int64][]db.SdeBlueprintMaterial)
	if len(typeIDs) > 0 {
		rows, err := app.queries.ListSDEBlueprintMaterialsForBlueprints(ctx, typeIDs)
		if err != nil {
			logging.Errorf("worker: blueprint buildable materials for user %d: %v", ch.UserID, err)
			return
		}
		for _, r := range rows {
			mats[r.BlueprintTypeID] = append(mats[r.BlueprintTypeID], r)
		}
	}
	reqs := make(map[int64][]db.SdeBlueprintSkill)
	if len(typeIDs) > 0 {
		skillRows, err := app.queries.ListSDEBlueprintSkillsForBlueprints(ctx, typeIDs)
		if err != nil {
			logging.Errorf("worker: blueprint buildable skills for user %d: %v", ch.UserID, err)
			return
		}
		for _, r := range skillRows {
			reqs[r.BlueprintTypeID] = append(reqs[r.BlueprintTypeID], r)
		}
	}

	verdicts := foldBlueprintBuildable(owned, pilots, pooled, mats, reqs,
		func(id int64) string { return app.typeNameOrID(ctx, id) })
	now := time.Now().UTC()

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("worker: blueprint buildable begin for user %d: %v", ch.UserID, err)
		return
	}
	defer tx.Rollback(ctx)
	q := app.queries.WithTx(tx)

	for start := 0; start < len(verdicts); start += blueprintBuildableBatchSize {
		end := min(start+blueprintBuildableBatchSize, len(verdicts))
		chunk := verdicts[start:end]
		n := len(chunk)
		params := db.UpsertBlueprintBuildableBatchParams{
			UserID:            ch.UserID,
			CharacterIds:      make([]int64, n),
			ItemIds:           make([]int64, n),
			BlueprintTypes:    make([]int64, n),
			TotalMaterials:    make([]int64, n),
			HasSkills:         make([]bool, n),
			HasMaterials:      make([]bool, n),
			MissingSkills:     make([]string, n),
			ShortMaterials:    make([]int64, n),
			AnySkills:         make([]bool, n),
			AnyMaterials:      make([]bool, n),
			AnyMissingSkills:  make([]string, n),
			AnyShortMaterials: make([]int64, n),
			ComputedAt:        now,
		}
		for i, v := range chunk {
			params.CharacterIds[i] = v.CharacterID
			params.ItemIds[i] = v.ItemID
			params.BlueprintTypes[i] = v.TypeID
			params.MeLevels = append(params.MeLevels, v.ME)
			params.TeLevels = append(params.TeLevels, v.TE)
			params.BlueprintQuantities = append(params.BlueprintQuantities, v.Quantity)
			params.RemainingRuns = append(params.RemainingRuns, v.Runs)
			params.TotalMaterials[i] = v.TotalMats
			params.HasSkills[i] = v.Own.Skills
			params.HasMaterials[i] = v.Own.Mats
			params.MissingSkills[i] = v.Own.Missing
			params.ShortMaterials[i] = v.Own.Short
			params.AnySkills[i] = v.Any.Skills
			params.AnyMaterials[i] = v.Any.Mats
			params.AnyMissingSkills[i] = v.Any.Missing
			params.AnyShortMaterials[i] = v.Any.Short
		}
		if err := q.UpsertBlueprintBuildableBatch(ctx, params); err != nil {
			logging.Errorf("worker: blueprint buildable store for user %d: %v", ch.UserID, err)
			return
		}
	}

	if len(verdicts) == 0 {
		if err := q.DeleteBlueprintBuildableByUser(ctx, ch.UserID); err != nil {
			logging.Errorf("worker: blueprint buildable sweep for user %d: %v", ch.UserID, err)
			return
		}
	} else {
		keepCharIDs := make([]int64, len(verdicts))
		keepItemIDs := make([]int64, len(verdicts))
		for i, v := range verdicts {
			keepCharIDs[i] = v.CharacterID
			keepItemIDs[i] = v.ItemID
		}
		if err := q.DeleteBlueprintBuildableExcept(ctx, db.DeleteBlueprintBuildableExceptParams{
			UserID:           ch.UserID,
			KeepCharacterIds: keepCharIDs,
			KeepItemIds:      keepItemIDs,
		}); err != nil {
			logging.Errorf("worker: blueprint buildable sweep for user %d: %v", ch.UserID, err)
			return
		}
	}

	if err := q.UpsertBlueprintBuildableFold(ctx, db.UpsertBlueprintBuildableFoldParams{
		UserID:     ch.UserID,
		Characters: key,
		ComputedAt: now,
	}); err != nil {
		logging.Errorf("worker: blueprint buildable fold record for user %d: %v", ch.UserID, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("worker: blueprint buildable commit for user %d: %v", ch.UserID, err)
		return
	}
	app.recordBlueprintFoldResult(false)
}
