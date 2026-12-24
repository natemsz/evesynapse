package fitview

import (
	"context"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fit"
)

// ---------------------------------------------------------------------------
// What is in a fit, for pages that list many of them: the items by slot
// and the fit as text. A whole list costs one name lookup and one slot
// lookup, whatever its length, and never loads the engine's data.
// ---------------------------------------------------------------------------

// FitContents is one fit's items by slot and its text, as the game
// imports it.
type FitContents struct {
	Groups []FittingGroup
	Text   string
}

// FitContents reads the contents of some fits, in the order given; a
// nil document gives an empty entry.
func (app *Builder) FitContents(ctx context.Context, docs []*FitDoc) []FitContents {
	var typeIDs []int64
	for _, doc := range docs {
		if doc != nil {
			typeIDs = append(typeIDs, FitDocTypeIDs(doc)...)
		}
	}
	out := make([]FitContents, len(docs))
	if len(typeIDs) == 0 {
		return out
	}
	nameOf := app.typeNamer(ctx, typeIDs)
	familyOf := app.SlotFamilies(ctx, typeIDs)
	for i, doc := range docs {
		if doc == nil {
			continue
		}
		groups := fitGroups(doc, familyOf, nameOf)
		if ammo := doc.LoadedCharges(); len(ammo) > 0 {
			loaded := FittingGroup{Label: "Loaded ammo"}
			for _, id := range ammo {
				loaded.Items = append(loaded.Items, FittingItemRow{Name: nameOf(id), TypeID: id})
			}
			groups = append(groups, loaded)
		}
		out[i] = FitContents{Groups: groups, Text: fitText(doc, familyOf, nameOf)}
	}
	return out
}

// SlotFamilies names the slot each type goes in (FitFamilyHigh and so
// on). It is empty when the static data cannot be read.
func (app *Builder) SlotFamilies(ctx context.Context, typeIDs []int64) map[int64]string {
	out := map[int64]string{}
	effects, err := app.queries.ListSDETypeEffectsIn(ctx, db.ListSDETypeEffectsInParams{
		TypeIds:   typeIDs,
		EffectIds: []int64{fit.EffectRigSlot, fit.EffectSubsystemSlot, fit.EffectServiceSlot, fit.EffectHiPower, fit.EffectMedPower, fit.EffectLoPower},
	})
	if err != nil {
		return out
	}
	attrs, err := app.queries.ListSDETypeAttributesIn(ctx, db.ListSDETypeAttributesInParams{
		TypeIds:      typeIDs,
		AttributeIds: []int64{fit.AttrFighterSquadronMaxSize, fit.AttrDroneBandwidthUsed},
	})
	if err != nil {
		return out
	}
	snap := &fit.Snapshot{TypeEffects: map[int64][]int64{}, Attrs: map[int64]map[int64]float64{}}
	for _, row := range effects {
		snap.TypeEffects[row.TypeID] = append(snap.TypeEffects[row.TypeID], row.EffectID)
	}
	for _, row := range attrs {
		if snap.Attrs[row.TypeID] == nil {
			snap.Attrs[row.TypeID] = map[int64]float64{}
		}
		snap.Attrs[row.TypeID][row.AttributeID] = row.Value
	}
	for _, id := range typeIDs {
		out[id] = FitSlotFamilyOf(snap, id)
	}
	return out
}

// ESIFitDoc turns a saved EVE fitting into a document by the slot each
// item sits in, given the types' slots (SlotFamilies). A slot holding a
// module and a charge loads the charge. FitDocFromESI, which the fitting
// tool opens a fit with, also loads ammunition out of the cargo hold.
func ESIFitDoc(f esi.Fitting, familyOf map[int64]string) *FitDoc {
	doc := &FitDoc{Name: f.Name, ShipTypeID: f.ShipTypeID, Charges: map[int64]int64{}}
	// Each slot's module and its charge. The module is the item that fits
	// a slot at all, or the first one while the static data knows neither.
	module, charge := map[string]int{}, map[string]int64{}
	inSlot := func(it esi.FittingItem) bool { return strings.Contains(it.Flag, "Slot") }
	for i, it := range f.Items {
		held, taken := module[it.Flag]
		if inSlot(it) && (!taken || familyOf[f.Items[held].TypeID] == FitFamilyCargo && familyOf[it.TypeID] != FitFamilyCargo) {
			module[it.Flag] = i
		}
	}
	for i, it := range f.Items {
		if m, ok := module[it.Flag]; ok && m != i {
			charge[it.Flag] = it.TypeID
		}
	}
	for i, it := range f.Items {
		if m, ok := module[it.Flag]; ok && m != i {
			continue
		}
		line := FitDocItem{TypeID: it.TypeID, Qty: max(int(it.Quantity), 1), Cargo: strings.HasPrefix(it.Flag, "Cargo"), slot: esiSlotFamily(it.Flag)}
		if id := charge[it.Flag]; id != 0 {
			line.Charges = []int64{id}
		}
		doc.Items = append(doc.Items, line)
	}
	SanitizeFitDoc(doc)
	return doc
}

// esiSlotFamily is the family of the slot or bay an EVE fitting's flag
// names (HiSlot0, DroneBay), "" for the cargo hold.
func esiSlotFamily(flag string) string {
	for _, s := range []struct{ prefix, family string }{
		{"HiSlot", FitFamilyHigh}, {"MedSlot", FitFamilyMedium}, {"LoSlot", FitFamilyLow}, {"RigSlot", FitFamilyRig},
		{"SubSystemSlot", FitFamilySubsystem}, {"ServiceSlot", FitFamilyService}, {"DroneBay", FitFamilyDrone}, {"FighterBay", FitFamilyFighter},
	} {
		if strings.HasPrefix(flag, s.prefix) {
			return s.family
		}
	}
	return ""
}

// typeNamer names types from the local caches, in one lookup.
func (app *Builder) typeNamer(ctx context.Context, typeIDs []int64) func(int64) string {
	names := app.env.CachedTypeNames(ctx, typeIDs)
	return func(id int64) string {
		if n, ok := names[id]; ok && n != "" {
			return n
		}
		return "Type #" + idString(id)
	}
}

// fitSlotLabels names the slots in the order a fit lists them.
var fitSlotLabels = []struct{ Family, Label string }{
	{FitFamilyHigh, "High slots"}, {FitFamilyMedium, "Medium slots"}, {FitFamilyLow, "Low slots"},
	{FitFamilyRig, "Rig slots"}, {FitFamilySubsystem, "Subsystem slots"}, {FitFamilyService, "Service slots"}, {FitFamilyDrone, "Drone bay"},
	{FitFamilyFighter, "Fighter bay"}, {FitFamilyCargo, "Cargo hold"},
}

// fitGroups is a document's items by slot. An item of no known slot
// lands in Other rather than vanishing.
func fitGroups(doc *FitDoc, familyOf map[int64]string, nameOf func(int64) string) []FittingGroup {
	labels := map[string]string{}
	for _, s := range fitSlotLabels {
		labels[s.Family] = s.Label
	}
	bySlot := map[string][]FittingItemRow{}
	for _, it := range doc.Items {
		label := labels[it.FamilyIn(familyOf)]
		if label == "" {
			label = "Other"
		}
		bySlot[label] = append(bySlot[label], FittingItemRow{Name: nameOf(it.TypeID), TypeID: it.TypeID, Quantity: esi.FormatInt(int64(it.Qty))})
	}
	var groups []FittingGroup
	for _, s := range fitSlotLabels {
		if items := bySlot[s.Label]; len(items) > 0 {
			groups = append(groups, FittingGroup{Label: s.Label, Items: items})
		}
	}
	if items := bySlot["Other"]; len(items) > 0 {
		groups = append(groups, FittingGroup{Label: "Other", Items: items})
	}
	return groups
}
