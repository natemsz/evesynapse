package fit

import "testing"

// A structure's own bonuses reach it and never a ship, a pilot's ship
// skills never reach a structure, and an online service puts it at full
// power.
func TestStructureTakesOnlyItsOwnBonuses(t *testing.T) {
	const (
		structure, ship, service, shipSkill = 1, 2, 3, 4
		fullPower, shieldSkill, shieldBonus = 100, 101, 337
	)
	snap := &Snapshot{
		Attrs: map[int64]map[int64]float64{
			structure: {AttrShieldCapacity: 1000, AttrServiceSlots: 3, AttrFullPowerHP: 1, AttrShieldDamageCap: 50},
			ship:      {AttrShieldCapacity: 1000, AttrFullPowerHP: 1},
			service:   {AttrFullPowerHP: 4, AttrServiceFuel: 10},
			shipSkill: {shieldBonus: 25},
		},
		Groups: map[int64]int64{},
		Meta:   map[int64]AttrMeta{},
		Effects: map[int64]*Effect{
			EffectOnline:      {Name: "online", Category: 1},
			EffectServiceSlot: {Name: "serviceSlot"},
			fullPower: {Category: 4, Modifiers: []Modifier{
				{Domain: "structureID", Func: "ItemModifier", ModifiedAttr: AttrShieldCapacity, ModifyingAttr: AttrFullPowerHP, Operation: opPostMult},
				{Domain: "structureID", Func: "ItemModifier", ModifiedAttr: AttrFullPowerHP, ModifyingAttr: AttrFullPowerHP, Operation: opPostAssign},
			}},
			shieldSkill: {Modifiers: []Modifier{
				{Domain: "shipID", Func: "ItemModifier", ModifiedAttr: AttrShieldCapacity, ModifyingAttr: shieldBonus, Operation: opPostPercent},
			}},
		},
		TypeEffects: map[int64][]int64{service: {EffectOnline, fullPower, EffectServiceSlot}, shipSkill: {shieldSkill}},
	}
	levels := map[int64]int{shipSkill: 5}
	items := []ItemInput{{TypeID: service, Quantity: 1}}

	r := Compute(snap, structure, items, levels, nil, nil)
	if r.ShieldHP != 4000 || !r.FullPower || r.ServiceSlotsUsed != 1 || r.FuelPerHour != 10 || r.ShieldDamageCap != 50 {
		t.Errorf("structure with a service online: shield %v, full power %v, services %d, fuel %v, cap %v; want 4000, true, 1, 10, 50",
			r.ShieldHP, r.FullPower, r.ServiceSlotsUsed, r.FuelPerHour, r.ShieldDamageCap)
	}
	if r := Compute(snap, structure, nil, levels, nil, nil); r.ShieldHP != 1000 || r.FullPower {
		t.Errorf("structure with no service: shield %v, full power %v; want 1000, false", r.ShieldHP, r.FullPower)
	}
	if r := Compute(snap, ship, items, levels, nil, nil); r.ShieldHP != 1250 || r.FullPower {
		t.Errorf("ship: shield %v, full power %v; want 1250 (its skill only), false", r.ShieldHP, r.FullPower)
	}
}
