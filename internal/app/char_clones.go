package app

// The character page's Clones & Implants tab: the clone in use and the jump
// clones as cards, so what is in each can be compared at a glance, and the
// names given to them here.

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/skillplan"
)

// implantSlots is how many numbered slots a clone has: 1 to 5 raise
// attributes and 6 to 10 take hardwirings.
const implantSlots = 10

// implantRow is one implant of a clone.
type implantRow struct {
	Slot   int // 0 when the static data does not know it; Genolution's AU-79 has slot 79
	Name   string
	TypeID int64
	Raises map[int64]float64 // how much it adds to each training attribute, nil for a hardwiring
}

// Bonus says what an implant adds: "+3 Perception", "" for a hardwiring.
func (r implantRow) Bonus() string {
	var parts []string
	for _, attr := range slices.Sorted(maps.Keys(r.Raises)) {
		parts = append(parts, fmt.Sprintf("+%s %s", fmtRate(r.Raises[attr]), skillplan.AttributeName(attr)))
	}
	return strings.Join(parts, " · ")
}

// implantAttrs are the dogma attributes of an implant that raise a training
// attribute, and which one each raises.
var implantAttrs = map[int64]int64{
	175: skillplan.AttrCharisma,
	176: skillplan.AttrIntelligence,
	177: skillplan.AttrMemory,
	178: skillplan.AttrPerception,
	179: skillplan.AttrWillpower,
}

// implantFacts reads the slot and the attributes raised of the given
// implants, by type. What a hardwiring does is spread over dozens of
// attributes, so those keep to their names.
func (app *Application) implantFacts(ctx context.Context, ids []int64) map[int64]implantRow {
	out := map[int64]implantRow{}
	if len(ids) == 0 {
		return out
	}
	rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, ids)
	if err != nil {
		logging.Errorf("character: implant attributes: %v", err)
		return out
	}
	for _, row := range rows {
		fact := out[row.TypeID]
		if row.AttributeID == fitview.FitAttrImplantness {
			fact.Slot = int(row.Value)
		} else if attr, ok := implantAttrs[row.AttributeID]; ok && row.Value != 0 {
			if fact.Raises == nil {
				fact.Raises = map[int64]float64{}
			}
			fact.Raises[attr] += row.Value
		}
		out[row.TypeID] = fact
	}
	return out
}

// cloneCard is one clone on the tab: the one in use, or a jump clone.
type cloneCard struct {
	ID         int64 // the jump clone's, 0 for the clone in use
	Name       string
	SystemID   int64
	System     string
	Sec        template.HTML // the system's security badge
	Place      module.PlaceRef
	Known      bool         // what is in it is known
	Implants   []implantRow // by slot
	Count      string       // "9 of 10 implants", or "9 implants" when their slots are not known
	Empty      string       // the slots with nothing in them: "1, 2 and 7", "" when not known
	Raises     string       // "+3 to all five attributes"
	CustomName string       // the name given here, "" when none
	ESIName    string       // the name given in the game, "" when none
}

// fillImplants puts a clone's implants on its card. Which slots are empty is
// known only when every implant's own slot is, so not before the game data
// has loaded.
func (c *cloneCard) fillImplants(implants []implantRow) {
	c.Known, c.Implants, c.Raises = true, implants, attributesRaised(implants)
	filled := map[int]bool{}
	for _, im := range implants {
		filled[im.Slot] = true
	}
	if filled[0] {
		c.Count = humanize.Plural(len(implants), "implant")
		return
	}
	var empty []string
	for slot := 1; slot <= implantSlots; slot++ {
		if !filled[slot] {
			empty = append(empty, strconv.Itoa(slot))
		}
	}
	c.Count = fmt.Sprintf("%d of %d implants", implantSlots-len(empty), implantSlots)
	c.Empty = humanize.List(empty, "and")
}

// attributesRaised says in one line what a clone's implants add to the
// training attributes, the most first: "+3 to all five attributes", or
// "+4 to Perception and Willpower, +3 to Memory".
func attributesRaised(implants []implantRow) string {
	sum := map[int64]float64{}
	for _, im := range implants {
		for attr, by := range im.Raises {
			sum[attr] += by
		}
	}
	byAmount := map[float64][]string{}
	for _, attr := range slices.Sorted(maps.Keys(sum)) {
		byAmount[sum[attr]] = append(byAmount[sum[attr]], skillplan.AttributeName(attr))
	}
	amounts := slices.SortedFunc(maps.Keys(byAmount), func(a, b float64) int { return cmp.Compare(b, a) })
	parts := make([]string, 0, len(amounts))
	for _, by := range amounts {
		to := humanize.List(byAmount[by], "and")
		if len(byAmount[by]) == len(implantAttrs) {
			to = "all five attributes"
		}
		parts = append(parts, fmt.Sprintf("+%s to %s", fmtRate(by), to))
	}
	return strings.Join(parts, ", ")
}

// fillCharacterClones: the clone in use and the jump clones, with their
// implants. userID picks whose names for them to show; the game gives out
// the types in a clone, but not their slots.
func (app *Application) fillCharacterClones(ctx context.Context, view *characterView, userID int64) {
	var implants esi.Implants
	implantsKnown := app.characterSnapshot(ctx, view, esi.SnapImplants, &implants)
	var clones esi.Clones
	view.ClonesKnown = app.characterSnapshot(ctx, view, esi.SnapClones, &clones)
	if !implantsKnown && !view.ClonesKnown {
		return
	}

	ids := slices.Clone(implants)
	for _, jc := range clones.JumpClones {
		ids = append(ids, jc.Implants...)
	}
	typeNames, facts := app.esi.CachedTypeNames(ctx, ids), app.implantFacts(ctx, ids)
	rows := func(ids []int64) []implantRow {
		rows := make([]implantRow, 0, len(ids))
		for _, id := range ids {
			row := facts[id]
			row.TypeID, row.Name = id, cmp.Or(typeNames[id], fmt.Sprintf("Type #%d", id))
			rows = append(rows, row)
		}
		slices.SortStableFunc(rows, func(a, b implantRow) int { return cmp.Compare(a.Slot, b.Slot) })
		return rows
	}

	active := cloneCard{Name: "Active clone", SystemID: view.SystemID, System: view.SystemName, Sec: view.SystemSec, Place: view.Docked}
	if implantsKnown {
		active.fillImplants(rows(implants))
	}
	view.Clones = append(view.Clones, active)
	if !view.ClonesKnown {
		return
	}

	home := clones.HomeLocation
	view.Home = app.LinkPlace(ctx, home.LocationID, app.LocationTitle(ctx, home.LocationID, home.LocationType))
	view.LastCloneJump, view.LastCloneJumpRaw = humanize.MomentOf(clones.LastCloneJumpDate), clones.LastCloneJumpDate
	given := map[int64]string{}
	names, err := app.queries.ListCloneNames(ctx, db.ListCloneNamesParams{UserID: userID, CharacterID: view.CharacterID})
	if err != nil {
		logging.Errorf("character: clone names for character %d: %v", view.CharacterID, err)
	}
	for _, n := range names {
		given[n.CloneID] = n.CustomName
	}
	places := app.newKillNames(ctx)
	for i, jc := range clones.JumpClones {
		card := cloneCard{ID: jc.JumpCloneID, CustomName: given[jc.JumpCloneID], ESIName: jc.Name,
			Name:  cmp.Or(given[jc.JumpCloneID], jc.Name, fmt.Sprintf("Jump Clone %d", i+1)),
			Place: app.LinkPlace(ctx, jc.LocationID, app.LocationTitle(ctx, jc.LocationID, jc.LocationType))}
		if id, ok := app.assetLocationSystem(ctx, jc.LocationID, jc.LocationType); ok {
			sys := places.system(id)
			card.SystemID, card.System, card.Sec = id, sys.Name, secStatus(sys.Security)
			card.Place.Name = placeInSystem(card.Place.Name, sys.Name)
		}
		card.fillImplants(rows(jc.Implants))
		view.Clones = append(view.Clones, card)
	}
}

// placeInSystem is a place's name for beside its system's, which the names
// of most places start with.
func placeInSystem(place, system string) string {
	if system == "" {
		return place
	}
	return strings.TrimPrefix(strings.TrimPrefix(place, system+" - "), system+" ")
}

// cloneJump is when the character can clone jump again.
type cloneJump struct {
	Known bool // false when what it is worked out from has not loaded
	Ready bool
	Left  string // "5h 20m", while there is time left
	Until string // RFC3339, for the countdown
	At    string // "Jan 7, 03:02 UTC"
}

// cloneJumpReady is when a character who last clone jumped at last can do so
// again: a day later, less an hour for each active level of Infomorph
// Synchronizing. ok is false for one who never did.
func cloneJumpReady(last string, level int) (at time.Time, ok bool) {
	jumped, ok := module.ParseRFC3339(last)
	if !ok {
		return time.Time{}, false
	}
	return jumped.Add(time.Duration(24-level) * time.Hour).UTC(), true
}

func ovCloneJump(view *characterView, now time.Time) cloneJump {
	if !view.ClonesKnown {
		return cloneJump{}
	}
	at, jumped := cloneJumpReady(view.LastCloneJumpRaw, view.InfomorphLevel)
	if !jumped || !at.After(now) {
		return cloneJump{Known: true, Ready: true}
	}
	if !view.SkillsKnown {
		return cloneJump{}
	}
	return cloneJump{Known: true, Left: humanize.Duration(at.Sub(now)), Until: at.Format(time.RFC3339), At: humanize.Moment(at)}
}

// handleCloneRename stores the name given to one of the signed-in user's
// jump clones, or clears it when it is empty (the game has no names for them
// to change), then returns to the clone.
func (app *Application) handleCloneRename(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	if err := r.ParseForm(); err != nil || userID == 0 {
		http.Redirect(w, r, "/character/", http.StatusSeeOther)
		return
	}
	characterID, _ := strconv.ParseInt(r.FormValue("character"), 10, 64)
	cloneID, _ := strconv.ParseInt(r.FormValue("clone"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}

	// The clone must belong to a character this user owns.
	owned := false
	if characters, err := app.queries.ListCharactersByUser(ctx, userID); err == nil {
		for _, ch := range characters {
			if ch.CharacterID == characterID {
				owned = true
				break
			}
		}
	} else {
		logging.Errorf("character: rename clone list characters for user %d: %v", userID, err)
	}
	back := r.FormValue("return")
	if !module.IsLocalPath(back) {
		back = fmt.Sprintf("/character/?character=%d&tab=%s#clone-%d", characterID, charTabClones, cloneID)
	}
	var clones esi.Clones
	if !owned || !app.LoadSnapshot(ctx, characterID, esi.SnapClones, &clones) ||
		!slices.ContainsFunc(clones.JumpClones, func(jc esi.JumpClone) bool { return jc.JumpCloneID == cloneID }) {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	if name == "" {
		if err := app.queries.DeleteCloneName(ctx, db.DeleteCloneNameParams{
			UserID: userID, CharacterID: characterID, CloneID: cloneID,
		}); err != nil {
			logging.Errorf("character: delete clone name: %v", err)
		}
	} else if err := app.queries.UpsertCloneName(ctx, db.UpsertCloneNameParams{
		UserID: userID, CharacterID: characterID, CloneID: cloneID, CustomName: name,
	}); err != nil {
		logging.Errorf("character: upsert clone name: %v", err)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
