package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/skillplan"
)

// skillPlanSummary is one of the character's plans, for the staged skills to
// go to (the Skill Plans module owns the plans themselves).
type skillPlanSummary struct {
	ID   int64
	Name string
}

// skillCatalogEntry is one of the game's skills.
type skillCatalogEntry struct {
	TypeID    int64
	Name      string
	GroupName string
	Rank      float64 // 0 when the static data does not know the skill
	Primary   int64   // the training attributes, by dogma ID
	Secondary int64
}

func (e skillCatalogEntry) meta() skillplan.SkillMeta {
	return skillplan.SkillMeta{Rank: e.Rank, Primary: e.Primary, Secondary: e.Secondary}
}

// skillQueueRow is one level still to train.
type skillQueueRow struct {
	SkillID int64
	Skill   string
	Level   int
	Finish  time.Time // zero while the queue is paused
}

// Name is the level by its skill: "Mechanics V".
func (r skillQueueRow) Name() string { return r.Skill + " " + esi.RomanLevel(r.Level) }

// handleSkills sends the address the skills used to have to the character
// page, keeping an explicit ?character= pick.
func (app *Application) handleSkills(w http.ResponseWriter, r *http.Request) {
	target := "/character/"
	if cid := r.URL.Query().Get("character"); cid != "" {
		target = "/character/?character=" + url.QueryEscape(cid)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// fillCharacterSkills: what the character has trained, the game's skills it
// is listed among, and the plans skills can go to.
func (app *Application) fillCharacterSkills(ctx context.Context, view *characterView, userID int64) {
	view.SkillLevels, view.SkillSP = map[int64]int{}, map[int64]int64{}
	var skills esi.Skills
	if !app.characterSnapshot(ctx, view, esi.SnapSkills, &skills) {
		return
	}
	view.SkillsKnown = true
	view.TotalSP, view.UnallocatedSP = skills.TotalSP, skills.UnallocatedSP
	for _, s := range skills.Skills {
		view.SkillLevels[s.SkillID], view.SkillSP[s.SkillID] = s.TrainedSkillLevel, s.SkillpointsInSkill
		if s.SkillID == infomorphSynchronizingID {
			view.InfomorphLevel = s.ActiveSkillLevel
		}
	}
	app.fillSkillCatalog(ctx, view)

	if userID == 0 || !moduleCompiledIn("skillplans") {
		return
	}
	plans, err := app.queries.ListSkillPlanSummaries(ctx, db.ListSkillPlanSummariesParams{UserID: userID, CharacterID: view.CharacterID})
	if err != nil {
		logging.Errorf("character: plans of character %d: %v", view.CharacterID, err)
		return
	}
	for _, p := range plans {
		view.Plans = append(view.Plans, skillPlanSummary{ID: p.ID, Name: p.Name})
	}
}

// fillSkillCatalog lists the game's skills, and any trained skill the static
// data does not know, by the names in the local caches. Before the first
// import that is all of the trained ones.
func (app *Application) fillSkillCatalog(ctx context.Context, view *characterView) {
	rows, err := app.queries.ListSDESkillCatalog(ctx)
	if err != nil {
		logging.Errorf("character: skill catalog: %v", err)
	}
	view.CatalogLoaded = len(rows) > 0
	listed := make(map[int64]bool, len(rows))
	for _, row := range rows {
		listed[row.TypeID] = true
		view.Catalog = append(view.Catalog, skillCatalogEntry{
			TypeID: row.TypeID, Name: row.Name, GroupName: row.GroupName,
			Rank: row.Rank, Primary: row.PrimaryAttr, Secondary: row.SecondaryAttr,
		})
	}
	var unlisted []int64
	for id := range view.SkillLevels {
		if !listed[id] {
			unlisted = append(unlisted, id)
		}
	}
	if len(unlisted) == 0 {
		return
	}
	names, groupOf := app.esi.CachedTypeNames(ctx, unlisted), app.esi.CachedTypeGroups(ctx, unlisted)
	groupIDs := make([]int64, 0, len(groupOf))
	for _, group := range groupOf {
		groupIDs = append(groupIDs, group)
	}
	slices.Sort(groupIDs)
	groupNames := app.esi.CachedGroupNames(ctx, slices.Compact(groupIDs))
	for _, id := range unlisted {
		view.Catalog = append(view.Catalog, skillCatalogEntry{
			TypeID: id, Name: cmp.Or(names[id], fmt.Sprintf("Type #%d", id)), GroupName: cmp.Or(groupNames[groupOf[id]], "Other skills"),
		})
	}
}

// fillCharacterQueue: the levels still to train, in order. The skills
// snapshot can lag behind the queue, so a level the queue is past counts as
// trained.
func (app *Application) fillCharacterQueue(ctx context.Context, view *characterView) {
	var queue esi.Skillqueue
	if !app.characterSnapshot(ctx, view, esi.SnapSkillqueue, &queue) {
		return
	}
	view.QueueKnown = true
	ids := make([]int64, 0, len(queue))
	for _, e := range queue {
		ids = append(ids, e.SkillID)
	}
	names := app.esi.CachedTypeNames(ctx, ids)
	now := time.Now()
	pending := pendingLevels{}
	for _, e := range liveSkillqueue(queue, now) {
		finish, _ := module.ParseRFC3339(e.FinishDate)
		view.Queue = append(view.Queue, skillQueueRow{SkillID: e.SkillID, Skill: cmp.Or(names[e.SkillID], fmt.Sprintf("Type #%d", e.SkillID)), Level: e.FinishedLevel, Finish: finish})
		pending.add(e.SkillID, e.FinishedLevel)
	}
	if !view.SkillsKnown {
		return
	}
	for _, e := range queue {
		reached, waiting := pending.trained(e.SkillID)
		if !waiting {
			reached = e.FinishedLevel
		}
		view.SkillLevels[e.SkillID] = max(view.SkillLevels[e.SkillID], reached)
	}
}
