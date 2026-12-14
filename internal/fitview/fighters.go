package fitview

import (
	"fmt"
	"math"
	"strings"

	"evesynapse/internal/fit"
)

// FitFighterChip is a fighter line's launch report and its ability
// switches, shown under the line in the Fighters bay.
type FitFighterChip struct {
	Class      string // "light", "support" or "heavy"
	ClassLabel string // "Light", "Support" or "Heavy"
	Squadrons  int    // squadrons currently in launch tubes
	Reserve    int    // fighters remaining in the hangar
	CanLaunch  bool   // an open tube + class slot + spare fighters are available
	Note       string // how many squadrons launch, and why any stay behind
	Held       bool   // some of the line stays in the hangar
	DPS        string // the launched squadrons' damage, "" when none
	Abilities  []FitFighterAbility
}

// FitFighterDeck is the specialized launch-tube console shown above
// the fighter hangar on carriers, supercarriers, and structures.
type FitFighterDeck struct {
	Tubes    []FitFighterTube
	Options  []FitFighterOption // hangar squadrons ready to load into an empty tube
	Launched int
	Total    int
	ReadOnly bool
}

// FitFighterTube is one numbered launch tube in FitFighterDeck.
type FitFighterTube struct {
	Tube         int
	Label        string // "01", "02", ...
	TypeID       int64
	Name         string
	Class        string // "light", "support", "heavy"
	ClassLabel   string // "Light", "Support", "Heavy"
	Launched     int
	SquadronSize int
	Partial      bool
	DPS          string
	Sub          []FitTipLine
	Abilities    []FitFighterAbility
}

// FitFighterOption is a hangar fighter type that can still launch at
// least one more squadron into an open tube.
type FitFighterOption struct {
	TypeID     int64
	Name       string
	Class      string
	ClassLabel string
	Avail      int
	SquadSize  int
}

// FitFighterAbility is one ability switch on a fighter line.
type FitFighterAbility struct {
	Key     string
	Name    string
	On      bool
	Default bool
	Damage  bool
	Prop    bool // a propulsion ability: one runs at a time
}

// FitFighterLimit is one of the Fighters bay's limits: launch tubes,
// a squadron class's slots, the hangar.
type FitFighterLimit struct {
	Label string
	Value string
	Full  bool // every tube or slot of the kind is taken
	Over  bool // more carried than fits
}

var fitFighterProp = map[string]bool{
	fit.FighterAbilityMWD: true, fit.FighterAbilityAB: true, fit.FighterAbilityEvasive: true, fit.FighterAbilityMJD: true,
}

// FitFighterAbilitiesOf is a document line's switched-on fighter
// abilities for the engine; nil for a line that is not a fighter.
func FitFighterAbilitiesOf(snap *fit.Snapshot, it FitDocItem) []string {
	if snap == nil || it.Cargo || snap.Attrs[it.TypeID][fit.AttrFighterSquadronMaxSize] <= 0 {
		return nil
	}
	return fit.FighterAbilitiesOn(snap, it.TypeID, it.AbilitiesOn, it.AbilitiesOff)
}

// sanitizeFighterAbilities keeps a line's ability lists to known
// keys, each once; a line in the hold carries none.
func sanitizeFighterAbilities(it *FitDocItem) {
	if it.Cargo {
		it.AbilitiesOn, it.AbilitiesOff = nil, nil
		return
	}
	known := map[string]bool{
		fit.FighterAbilityAttack: true, fit.FighterAbilityMissiles: true, fit.FighterAbilityBomb: true,
		fit.FighterAbilityMWD: true, fit.FighterAbilityAB: true, fit.FighterAbilityMJD: true, fit.FighterAbilityEvasive: true,
		fit.FighterAbilityECM: true, fit.FighterAbilityNeut: true, fit.FighterAbilityWeb: true,
		fit.FighterAbilityPoint: true, fit.FighterAbilityTackle: true,
	}
	clean := func(keys []string) []string {
		seen := map[string]bool{}
		var out []string
		for _, k := range keys {
			if known[k] && !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
		return out
	}
	it.AbilitiesOn = clean(it.AbilitiesOn)
	it.AbilitiesOff = clean(it.AbilitiesOff)
}

var fitFighterClassNames = map[string]string{"light": "light", "support": "support", "heavy": "heavy"}
var fitFighterClassLabels = map[string]string{"light": "Light", "support": "Support", "heavy": "Heavy"}

// ApplyFighterTubes attaches explicit 1-based launch tube assignments
// from FitDoc.FighterTubes onto the fighter ItemInputs. When tubes is
// empty/nil, items stay in auto-launch mode.
func ApplyFighterTubes(items []fit.ItemInput, snap *fit.Snapshot, tubes []int64) {
	if snap == nil || len(tubes) == 0 {
		return
	}
	byType := make(map[int64][]int, len(tubes))
	for i, tid := range tubes {
		if tid > 0 {
			byType[tid] = append(byType[tid], i+1)
		}
	}
	for i := range items {
		if FitSlotFamilyOf(snap, items[i].TypeID) != FitFamilyFighter {
			continue
		}
		ts := byType[items[i].TypeID]
		items[i].Tubes = ts
		n := len(ts)
		items[i].Active = &n
	}
}

func fighterClassHasRoom(res *fit.Result, class string) bool {
	if res == nil || res.SquadronsLaunched >= res.FighterTubes {
		return false
	}
	switch class {
	case "heavy":
		return res.FighterHeavyUsed < res.FighterHeavySlots
	case "support":
		return res.FighterSupportUsed < res.FighterSupportSlots
	default:
		return res.FighterLightUsed < res.FighterLightSlots
	}
}

func fighterAbilityViews(snap *fit.Snapshot, typeID int64, active []string) []FitFighterAbility {
	on := map[string]bool{}
	for _, k := range active {
		on[k] = true
	}
	var out []FitFighterAbility
	for _, a := range fit.FighterAbilities(snap, typeID) {
		out = append(out, FitFighterAbility{
			Key: a.Key, Name: a.Name, On: on[a.Key], Default: a.Default, Damage: a.Damage, Prop: fitFighterProp[a.Key],
		})
	}
	return out
}

// fitFighterChip builds a fighter line's report from the engine's
// launch report; nil when the engine has no line for the type.
func fitFighterChip(res *fit.Result, snap *fit.Snapshot, typeID int64) *FitFighterChip {
	if res == nil {
		return nil
	}
	var line *fit.FighterLine
	for i := range res.FighterLines {
		if res.FighterLines[i].TypeID == typeID {
			line = &res.FighterLines[i]
			break
		}
	}
	if line == nil {
		return nil
	}
	reserve := line.Carried - line.Launched
	if reserve < 0 {
		reserve = 0
	}
	chip := &FitFighterChip{
		Class:      line.Class,
		ClassLabel: fitFighterClassLabels[line.Class],
		Squadrons:  line.Squadrons,
		Reserve:    reserve,
		CanLaunch:  reserve > 0 && line.Held != fit.FighterNoSlots && fighterClassHasRoom(res, line.Class),
		Held:       line.Held != "",
	}
	class := fitFighterClassNames[line.Class]
	squads := "squadrons"
	if line.Squadrons == 1 {
		squads = "squadron"
	}
	var why string
	switch line.Held {
	case fit.FighterNoSlots:
		why = "this hull launches no " + class + " fighters"
	case fit.FighterSlotsFull:
		why = "the " + class + " slots are full"
	case fit.FighterTubesFull:
		why = "every launch tube is in use"
	}
	switch {
	case line.Squadrons == 0 && why != "":
		chip.Note = "Stays in the hangar: " + why
	case line.Squadrons == 0:
		chip.Note = fmt.Sprintf("In hangar (%d per squadron)", line.SquadronSize)
	case line.Held != "":
		chip.Note = fmt.Sprintf("%d %s of %d launched, %d in hangar: %s",
			line.Squadrons, squads, line.SquadronSize, reserve, why)
	case reserve > 0:
		chip.Note = fmt.Sprintf("%d %s in tubes · %d in reserve", line.Squadrons, squads, reserve)
	default:
		chip.Note = fmt.Sprintf("%d %s of %d launched", line.Squadrons, squads, line.SquadronSize)
		if rem := line.Launched % line.SquadronSize; rem != 0 {
			chip.Note += fmt.Sprintf(", the last with %d", rem)
		}
	}
	if line.DPS > 0 {
		chip.DPS = FitFmt0(line.DPS) + " DPS"
	}
	chip.Abilities = fighterAbilityViews(snap, typeID, line.Abilities)
	return chip
}

// FitFighterDeckView builds the launch-tube console model from the
// engine result; nil when the hull has no fighter tubes.
func FitFighterDeckView(res *fit.Result, snap *fit.Snapshot, nameOf func(int64) string, readOnly bool) *FitFighterDeck {
	if res == nil || res.FighterTubes <= 0 {
		return nil
	}
	deck := &FitFighterDeck{
		Launched: res.SquadronsLaunched,
		Total:    res.FighterTubes,
		ReadOnly: readOnly,
	}
	for _, t := range res.FighterTubesList {
		ft := FitFighterTube{
			Tube:         t.Tube,
			Label:        fmt.Sprintf("%02d", t.Tube),
			TypeID:       t.TypeID,
			Class:        t.Class,
			ClassLabel:   fitFighterClassLabels[t.Class],
			Launched:     t.Launched,
			SquadronSize: t.SquadronSize,
			Partial:      t.TypeID > 0 && t.Launched < t.SquadronSize,
		}
		if t.TypeID > 0 {
			ft.Name = nameOf(t.TypeID)
			if t.DPS > 0 {
				ft.DPS = FitFmt0(t.DPS) + " DPS"
			}
			ft.Sub = fighterTubeStats(res, snap, t)
			ft.Abilities = fighterAbilityViews(snap, t.TypeID, t.Abilities)
		}
		deck.Tubes = append(deck.Tubes, ft)
	}
	if !readOnly {
		for _, l := range res.FighterLines {
			avail := l.Carried - l.Launched
			if avail <= 0 || l.Held == fit.FighterNoSlots || !fighterClassHasRoom(res, l.Class) {
				continue
			}
			deck.Options = append(deck.Options, FitFighterOption{
				TypeID:     l.TypeID,
				Name:       nameOf(l.TypeID),
				Class:      l.Class,
				ClassLabel: fitFighterClassLabels[l.Class],
				Avail:      avail,
				SquadSize:  l.SquadronSize,
			})
		}
	}
	return deck
}

func fighterShieldEHP(eff map[int64]float64) float64 {
	cap := eff[fit.AttrShieldCapacity]
	if cap <= 0 {
		return 0
	}
	res := func(attr int64) float64 {
		v := eff[attr]
		if v <= 0 {
			return 1
		}
		return v
	}
	avg := (res(fit.AttrShieldEM) + res(fit.AttrShieldThermal) + res(fit.AttrShieldKinetic) + res(fit.AttrShieldExplosive)) / 4
	if avg <= 0 {
		return cap
	}
	return cap / avg
}

func fighterRangeText(opt, fall float64) string {
	if opt <= 0 && fall <= 0 {
		return ""
	}
	if fall > 0 {
		return FitVisualNum(opt/1000) + " + " + FitVisualNum(fall/1000) + " km"
	}
	return FitVisualNum(opt/1000) + " km"
}

func fighterDamageMixLine(m fit.DamageMix) (FitTipLine, bool) {
	total := m.EM + m.Thermal + m.Kinetic + m.Explosive
	if total <= 0 {
		return FitTipLine{}, false
	}
	parts := []struct {
		name, kind string
		v          float64
	}{
		{"EM", "em", m.EM},
		{"Therm", "thermal", m.Thermal},
		{"Kin", "kinetic", m.Kinetic},
		{"Exp", "explosive", m.Explosive},
	}
	var labels []string
	bestKind := "weapon"
	bestV := 0.0
	for _, p := range parts {
		if p.v <= 0 {
			continue
		}
		if p.v > bestV {
			bestV = p.v
			bestKind = p.kind
		}
		labels = append(labels, p.name)
	}
	return FitTipLine{Label: "Damage", Value: strings.Join(labels, "/"), Kind: bestKind}, true
}

// fighterTubeStats builds the compact combat, mobility, survivability, and
// electronic-warfare figures displayed inside an armed launch tube card.
func fighterTubeStats(res *fit.Result, snap *fit.Snapshot, t fit.FighterTube) []FitTipLine {
	if snap == nil || t.TypeID <= 0 {
		return nil
	}
	eff := FitEffAttrsCharge(res, snap, t.TypeID, "", 0)
	if eff == nil {
		return nil
	}
	base := snap.Attrs[t.TypeID]
	on := make(map[string]bool, len(t.Abilities))
	for _, k := range t.Abilities {
		on[k] = true
	}
	var out []FitTipLine
	add := func(label, value, class, kind string) {
		if value != "" {
			out = append(out, FitTipLine{Label: label, Value: value, Class: class, Kind: kind})
		}
	}
	if t.Volley > 0 {
		add("Volley", FitFmt0(t.Volley), "", "weapon")
	}
	if dl, ok := fighterDamageMixLine(t.Mix); ok {
		out = append(out, dl)
	}
	opt, fall := eff[fit.AttrFighterAttackMissileOptimal], eff[fit.AttrFighterAttackMissileFalloff]
	if opt <= 0 && fall <= 0 {
		opt, fall = eff[fit.AttrFighterAttackTurretOptimal], eff[fit.AttrFighterAttackTurretFalloff]
	}
	if opt <= 0 && fall <= 0 {
		opt = eff[fit.AttrFighterMissilesRange]
	}
	if rng := fighterRangeText(opt, fall); rng != "" {
		add("Range", rng, "", "optimal")
	}
	n := float64(max(t.Launched, 1))
	if snap.HasEffect(t.TypeID, fit.EffectFighterWeb) {
		if pen := math.Abs(eff[fit.AttrFighterWebPenalty]); pen > 0 {
			v := fmt.Sprintf("-%s%%", FitVisualNum(pen*n))
			if r := fighterRangeText(eff[fit.AttrFighterWebOptimal], eff[fit.AttrFighterWebFalloff]); r != "" {
				v += " @ " + r
			}
			add("Web", v, "", "ewar")
		}
	}
	if snap.HasEffect(t.TypeID, fit.EffectFighterPoint) {
		if pts := eff[fit.AttrFighterPointStrength]; pts > 0 {
			v := fmt.Sprintf("%s pt", FitVisualNum(pts*n))
			if pts*n != 1 {
				v += "s"
			}
			if r := fighterRangeText(eff[fit.AttrFighterPointRange], 0); r != "" {
				v += " @ " + r
			}
			add("Point", v, "", "ewar")
		}
	}
	if snap.HasEffect(t.TypeID, fit.EffectFighterTackle) {
		var bits []string
		if pts := eff[fit.AttrFighterTacklePointStrength]; pts > 0 {
			bits = append(bits, fmt.Sprintf("%s pts", FitVisualNum(pts*n)))
		}
		if pen := math.Abs(eff[fit.AttrFighterTackleWebPenalty]); pen > 0 {
			bits = append(bits, fmt.Sprintf("-%s%%", FitVisualNum(pen*n)))
		}
		if len(bits) > 0 {
			v := strings.Join(bits, ", ")
			if r := fighterRangeText(eff[fit.AttrFighterTackleRange], 0); r != "" {
				v += " @ " + r
			}
			add("Tackle", v, "", "ewar")
		}
	}
	if snap.HasEffect(t.TypeID, fit.EffectFighterNeut) {
		if amt := eff[fit.AttrFighterNeutAmount]; amt > 0 {
			v := FitVisualNum(amt*n) + " GJ"
			if dur := eff[fit.AttrFighterNeutDuration] / 1000; dur > 0 {
				v += "/" + FitVisualNum(dur) + "s"
			}
			if r := fighterRangeText(eff[fit.AttrFighterNeutOptimal], eff[fit.AttrFighterNeutFalloff]); r != "" {
				v += " @ " + r
			}
			add("Neut", v, "", "capacitor")
		}
	}
	if snap.HasEffect(t.TypeID, fit.EffectFighterECM) {
		str := max(eff[fit.AttrFighterECMGrav], max(eff[fit.AttrFighterECMLadar], max(eff[fit.AttrFighterECMMag], eff[fit.AttrFighterECMRadar])))
		if str > 0 {
			v := FitVisualNum(str * n)
			if r := fighterRangeText(eff[fit.AttrFighterECMOptimal], eff[fit.AttrFighterECMFalloff]); r != "" {
				v += " @ " + r
			}
			add("ECM", v, "", "ewar")
		}
	}
	speed := eff[fit.AttrMaxVelocity]
	if speed > 0 {
		add("Speed", FitFmt0(speed)+" m/s", FitTipClass(speed, base[fit.AttrMaxVelocity], true), "navigation")
	}
	addProp := func(label string, effect int64, bonus, ms float64) {
		if bonus == 0 || speed <= 0 || !snap.HasEffect(t.TypeID, effect) {
			return
		}
		v := FitFmt0(speed*(1+bonus/100)) + " m/s"
		if ms > 0 {
			v += " (" + FitFmt0(ms/1000) + "s)"
		}
		add(label, v, "", "navigation")
	}
	addProp("MWD", fit.EffectFighterMWD, eff[fit.AttrFighterMWDSpeedBonus], eff[fit.AttrFighterMWDDuration])
	addProp("AB", fit.EffectFighterAB, eff[fit.AttrFighterABSpeedBonus], eff[fit.AttrFighterABDuration])
	addProp("Evasive", fit.EffectFighterEvasive, eff[fit.AttrFighterEvasiveSpeedBonus], eff[fit.AttrFighterEvasiveDuration])
	if d := eff[fit.AttrFighterMJDDistance]; d > 0 && snap.HasEffect(t.TypeID, fit.EffectFighterMJD) {
		add("Jump", FitVisualNum(d/1000)+" km", "", "navigation")
	}
	if sig := eff[fit.AttrSignatureRadius]; sig > 0 {
		sigVal := FitFmt0(sig) + " m"
		if on[fit.FighterAbilityMWD] && eff[fit.AttrFighterMWDSigBonus] != 0 {
			sigVal = FitFmt0(sig*(1+eff[fit.AttrFighterMWDSigBonus]/100)) + " m (MWD)"
		} else if on[fit.FighterAbilityEvasive] && eff[fit.AttrFighterEvasiveSigBonus] != 0 {
			sigVal = FitFmt0(sig*(1+eff[fit.AttrFighterEvasiveSigBonus]/100)) + " m (evading)"
		}
		add("Sig", sigVal, FitTipClass(sig, base[fit.AttrSignatureRadius], false), "targeting")
	}
	if ehp := fighterShieldEHP(eff); ehp > 0 {
		add("Shield EHP", FitFmt0(ehp)+"/ea", "", "shield")
	}
	return out
}

// fighterHangarStats builds compact figures for a fighter line in the hangar.
func fighterHangarStats(res *fit.Result, snap *fit.Snapshot, typeID int64, qty int) []FitTipLine {
	if snap == nil || typeID <= 0 {
		return nil
	}
	eff := FitEffAttrsCharge(res, snap, typeID, "", 0)
	if eff == nil {
		return nil
	}
	var out []FitTipLine
	if speed := eff[fit.AttrMaxVelocity]; speed > 0 {
		out = append(out, FitTipLine{Label: "Speed", Value: FitFmt0(speed) + " m/s", Kind: "navigation"})
	}
	if ehp := fighterShieldEHP(eff); ehp > 0 {
		out = append(out, FitTipLine{Label: "Shield EHP", Value: FitFmt0(ehp) + "/ea", Kind: "shield"})
	}
	if phys, ok := snap.Physics[typeID]; ok && phys.Volume > 0 && qty > 0 {
		out = append(out, FitTipLine{Label: "Hangar", Value: FitFmt0(phys.Volume*float64(qty)) + " m³", Kind: "cargo"})
	}
	return out
}

// FitFighterLimits lists the Fighters bay's limits: launch tubes,
// each squadron class the hull launches or the fit carries, and the
// hangar.
func FitFighterLimits(res *fit.Result) []FitFighterLimit {
	if res == nil || (res.FighterTubes == 0 && res.FightersCarried == 0) {
		return nil
	}
	carried := map[string]bool{}
	for _, l := range res.FighterLines {
		carried[l.Class] = true
	}
	out := []FitFighterLimit{{Label: "Launch tubes", Value: fmt.Sprintf("%d/%d", res.SquadronsLaunched, res.FighterTubes),
		Full: res.FighterTubes > 0 && res.SquadronsLaunched >= res.FighterTubes}}
	for _, c := range []struct {
		key, label string
		used, max  int
	}{
		{"light", "Light", res.FighterLightUsed, res.FighterLightSlots},
		{"support", "Support", res.FighterSupportUsed, res.FighterSupportSlots},
		{"heavy", "Heavy", res.FighterHeavyUsed, res.FighterHeavySlots},
	} {
		if c.max == 0 && !carried[c.key] {
			continue
		}
		out = append(out, FitFighterLimit{Label: c.label, Value: fmt.Sprintf("%d/%d", c.used, c.max),
			Full: c.max > 0 && c.used >= c.max, Over: c.max == 0})
	}
	out = append(out, FitFighterLimit{Label: "Hangar",
		Value: FitFmt1(res.FighterHangarUsed) + " / " + FitFmt1(res.FighterHangarCapacity) + " m³",
		Over:  res.FighterHangarUsed > res.FighterHangarCapacity})
	return out
}
