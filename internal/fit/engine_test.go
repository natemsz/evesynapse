package fit

// Calibration tests for the fitting engine. Fixtures use real
// SDE values copied from the live Fuzzwork dump (2026-10-04), so
// every expected number can be re-derived by hand from the data;
// the arithmetic is spelled out next to each assertion.

import (
	"context"
	"database/sql"
	"math"
	"testing"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

// testDB opens a fresh database carrying the app's schema, for the
// tests that drive the snapshot loader against real tables.
func testDB(t *testing.T) (*sql.DB, *db.Queries) {
	t.Helper()
	conn, pool, err := store.Open(context.Background(), pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	return conn, db.New(pool)
}

// fitFixture builds an in-memory Snapshot for engine tests.
type fitFixture struct {
	snap *Snapshot
}

func newFitFixture() *fitFixture {
	return &fitFixture{snap: &Snapshot{
		Attrs:        map[int64]map[int64]float64{},
		Physics:      map[int64]Physics{},
		Groups:       map[int64]int64{},
		Meta:         map[int64]AttrMeta{},
		Effects:      map[int64]*Effect{},
		TypeEffects:  map[int64][]int64{},
		Requirements: map[int64][]SkillReq{},
	}}
}

func (f *fitFixture) attrs(typeID int64, attrs map[int64]float64) *fitFixture {
	f.snap.Attrs[typeID] = attrs
	return f
}

func (f *fitFixture) group(typeID, groupID int64) *fitFixture {
	f.snap.Groups[typeID] = groupID
	return f
}

func (f *fitFixture) meta(attr int64, stackable bool, def float64) *fitFixture {
	f.snap.Meta[attr] = AttrMeta{Stackable: stackable, Default: def}
	return f
}

func (f *fitFixture) phys(typeID int64, p Physics) *fitFixture {
	f.snap.Physics[typeID] = p
	return f
}

func (f *fitFixture) requires(typeID int64, reqs ...SkillReq) *fitFixture {
	f.snap.Requirements[typeID] = append(f.snap.Requirements[typeID], reqs...)
	return f
}

// effect attaches an effect (with modifiers) to a type.
func (f *fitFixture) effect(typeID, effectID int64, category int64, mods ...Modifier) *fitFixture {
	f.snap.TypeEffects[typeID] = append(f.snap.TypeEffects[typeID], effectID)
	f.snap.Effects[effectID] = &Effect{Category: category, Modifiers: mods}
	return f
}

// flag attaches a no-modifier effect (slot markers etc.) to a type.
func (f *fitFixture) flag(typeID, effectID int64) *fitFixture {
	f.snap.TypeEffects[typeID] = append(f.snap.TypeEffects[typeID], effectID)
	return f
}

func fitMod(domain, fn string, modified, modifying, op int64) Modifier {
	return Modifier{Domain: domain, Func: fn, ModifiedAttr: modified, ModifyingAttr: modifying, Operation: op}
}

func fitModGroup(modified, modifying, op, groupID int64) Modifier {
	return Modifier{Domain: "shipID", Func: "LocationGroupModifier", ModifiedAttr: modified, ModifyingAttr: modifying, Operation: op, GroupID: groupID}
}

func fitModSkill(modified, modifying, op, skillTypeID int64) Modifier {
	return Modifier{Domain: "shipID", Func: "LocationRequiredSkillModifier", ModifiedAttr: modified, ModifyingAttr: modifying, Operation: op, SkillTypeID: skillTypeID}
}

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v (+/- %v)", what, got, want, tol)
	}
}

// TestFitEngineOperationSemantics pins the dogma operation
// mapping at the fold level (see engine.go's header for the
// dump evidence behind each code).
func TestFitEngineOperationSemantics(t *testing.T) {
	const ship = int64(1001)

	t.Run("ModAdd adds flat hit points (plate, effect 2837)", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{265: 500})
		fx.attrs(2001, map[int64]float64{1159: 1200})
		fx.effect(2001, 2837, 4, fitMod("shipID", "ItemModifier", 265, 1159, 2))
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2001}}, nil, nil, nil)
		near(t, "armorHP", res.ArmorHP, 1700, 0.001)
	})

	t.Run("skill level pre-multiplies the ship bonus, then percent applies (Punisher/Maller chain)", func(t *testing.T) {
		fx := newFitFixture()
		// Ship: armor EM resonance 0.5, per-level bonus -4.
		fx.attrs(ship, map[int64]float64{267: 0.5, 464: -4})
		// Ship effect 1804: resonance percent by shipBonusAF.
		fx.effect(ship, 1804, 0, fitMod("shipID", "ItemModifier", 267, 464, 6))
		// Skill 2005 ("frigate skill"): effect pre-multiplies the
		// ship's bonus attribute by skillLevel (real effect 510
		// shape on Amarr Frigate).
		fx.attrs(2005, map[int64]float64{})
		fx.effect(2005, 510, 0, fitMod("shipID", "ItemModifier", 464, 280, 0))
		res := Compute(fx.snap, ship, nil, map[int64]int{2005: 5}, nil, nil)
		// -4 * 5 = -20 -> 0.5 * (1 - 20/100) = 0.40.
		near(t, "armor EM resonance", res.ShipAttrs[267], 0.4, 1e-9)
	})

	t.Run("stacking penalty damps the second gyro (eos curve)", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{64: 2.0})
		fx.meta(64, false, 1)
		for _, mod := range []int64{2002, 2003} {
			fx.attrs(mod, map[int64]float64{64: 1.1})
			fx.effect(mod, 9001, 4, fitMod("shipID", "ItemModifier", 64, 64, 4))
		}
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2002}, {TypeID: 2003}}, nil, nil, nil)
		// 2.0 * 1.1 * (1 + 0.1 * exp(-1/7.1289)) = 2.3912...
		want := 2.0 * 1.1 * (1 + 0.1*math.Exp(-1.0/7.1289))
		near(t, "stacked multiplier", res.ShipAttrs[64], want, 1e-6)
	})

	t.Run("a ship's mode stays out of the modules' stacking penalty", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{64: 2.0})
		fx.meta(64, false, 1)
		fx.attrs(2002, map[int64]float64{64: 1.1})
		fx.effect(2002, 9001, 4, fitMod("shipID", "ItemModifier", 64, 64, 4))
		// The sharpshooter mode: damage divided by 0.75.
		fx.group(34321, groupShipMode).attrs(34321, map[int64]float64{2000: 0.75})
		fx.effect(34321, 6000, 0, fitMod("shipID", "ItemModifier", 64, 2000, 5))
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2002}, {TypeID: 34321}}, nil, nil, nil)
		near(t, "module and mode", res.ShipAttrs[64], 2.0*1.1/0.75, 1e-9)
	})

	t.Run("bonuses and penalties penalize in separate chains", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{64: 2.0})
		fx.meta(64, false, 1)
		fx.attrs(2004, map[int64]float64{64: 1.21})
		fx.effect(2004, 9002, 4, fitMod("shipID", "ItemModifier", 64, 64, 4))
		fx.attrs(2005, map[int64]float64{64: 0.8})
		fx.effect(2005, 9003, 4, fitMod("shipID", "ItemModifier", 64, 64, 4))
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2004}, {TypeID: 2005}}, nil, nil, nil)
		// Each is first in its own chain: both at full strength.
		near(t, "bonus/penalty chains", res.ShipAttrs[64], 2.0*1.21*0.8, 1e-9)
	})

	t.Run("percent hardeners stack-penalize as penalties", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{267: 0.5})
		fx.meta(267, false, 1)
		for _, mod := range []int64{2006, 2007} {
			fx.attrs(mod, map[int64]float64{9001: -30})
			fx.effect(mod, 9004, 4, fitMod("shipID", "ItemModifier", 267, 9001, 6))
		}
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2006}, {TypeID: 2007}}, nil, nil, nil)
		// 0.5 * (1-0.30) * (1 - 0.30*exp(-1/7.1289)).
		want := 0.5 * 0.7 * (1 - 0.3*math.Exp(-1.0/7.1289))
		near(t, "hardener stacking", res.ShipAttrs[267], want, 1e-6)
	})

	t.Run("pre-multiply lands before post-percent (Damage Control shape)", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{267: 0.5})
		fx.meta(267, false, 1)
		fx.attrs(2008, map[int64]float64{267: 0.85})
		// Real effect 2302: resonance pre-multiplied by the
		// module's own resonance attribute (op 0).
		fx.effect(2008, 2302, 4, fitMod("shipID", "ItemModifier", 267, 267, 0))
		fx.attrs(2009, map[int64]float64{9001: -20})
		fx.effect(2009, 9005, 4, fitMod("shipID", "ItemModifier", 267, 9001, 6))
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2008}, {TypeID: 2009}}, nil, nil, nil)
		// (0.5 * 0.85) * (1 - 20/100) = 0.34.
		near(t, "premul-then-percent", res.ShipAttrs[267], 0.34, 1e-9)
	})

	t.Run("pre-multiply modules stack-penalize (Ballistic Control shape)", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{212: 1})
		fx.meta(212, false, 1)
		for _, mod := range []int64{2013, 2014} {
			fx.attrs(mod, map[int64]float64{213: 1.1})
			// Effect 763's shape: missile damage multiplier
			// pre-multiplied by the module's bonus (op 0).
			fx.effect(mod, 763, 4, fitMod("shipID", "ItemModifier", 212, 213, 0))
		}
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2013}, {TypeID: 2014}}, nil, nil, nil)
		// 1.1 * (1 + 0.1 * exp(-1/7.1289)), not 1.1 * 1.1.
		want := 1.1 * (1 + 0.1*math.Exp(-1.0/7.1289))
		near(t, "missile damage multiplier", res.ShipAttrs[212], want, 1e-9)
	})

	t.Run("assign / subtract / divide operations", func(t *testing.T) {
		fx := newFitFixture()
		fx.attrs(ship, map[int64]float64{192: 2, 714: 100, 76: 20000})
		fx.meta(192, true, 0)
		// PostAssign (op 7, real effect 2886 setMaxLockedTargets).
		fx.attrs(2010, map[int64]float64{235: 7})
		fx.effect(2010, 2886, 0, fitMod("shipID", "ItemModifier", 192, 235, 7))
		// ModSub (op 3, real effect 1650 consumption quantity).
		fx.attrs(2011, map[int64]float64{885: 30})
		fx.effect(2011, 1650, 0, fitModSkill(714, 885, 3, 0))
		// PostDiv (op 5, real effect 6010 shipMode MaxTargetRange).
		fx.attrs(2012, map[int64]float64{1991: 2})
		fx.effect(2012, 6010, 0, fitMod("shipID", "ItemModifier", 76, 1991, 5))
		res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2010}, {TypeID: 2011}, {TypeID: 2012}}, nil, nil, nil)
		near(t, "maxLockedTargets", res.ShipAttrs[192], 7, 1e-9)
		near(t, "maxTargetRange postdiv", res.ShipAttrs[76], 10000, 1e-9)
	})
}

// punisherFixture assembles the canonical frigate fit from real
// SDE values (dump of 2026-10-04; type IDs and numbers are the
// game's own).
func punisherFixture() *fitFixture {
	fx := newFitFixture()

	// Punisher (597). Resonances EM/TH/KN/EX as in the dump.
	fx.attrs(597, map[int64]float64{
		9: 450, 11: 67, 12: 5, 13: 2, 14: 4, 37: 355, 48: 140,
		55: 160000, 70: 2.9, 76: 25000, 101: 0, 102: 4,
		109: 0.67, 110: 0.67, 111: 0.67, 113: 0.67,
		192: 5, 208: 10,
		263: 350, 265: 500,
		267: 0.5, 268: 0.8, 269: 0.75, 270: 0.65,
		271: 1.0, 272: 0.5, 273: 0.6, 274: 0.8,
		479: 625000, 482: 400, 552: 37, 564: 640,
		1132: 400, 1137: 3,
	})
	fx.phys(597, Physics{Mass: 1190000, Volume: 28600, Capacity: 275})

	// 200mm AutoCannon II (2889), group 55.
	fx.attrs(2889, map[int64]float64{9: 40, 30: 4, 50: 9, 51: 3750, 64: 3.465, 6: 0, 160: 315})
	fx.group(2889, 55)
	fx.flag(2889, 12).flag(2889, 42).flag(2889, 16)
	fx.requires(2889, SkillReq{SkillTypeID: 3300, Level: 1}, SkillReq{SkillTypeID: 3302, Level: 3})

	// Gyrostabilizer II (519).
	fx.attrs(519, map[int64]float64{9: 40, 30: 1, 50: 30, 64: 1.1, 204: 0.895})
	fx.group(519, 59)
	fx.flag(519, 11).flag(519, 16)
	fx.effect(519, 89, 4, fitModGroup(51, 204, 4, 55))
	fx.effect(519, 92, 4, fitModGroup(64, 64, 4, 55))

	// 400mm Steel Plates II (20349).
	fx.attrs(20349, map[int64]float64{9: 40, 30: 35, 50: 23, 796: 375000, 1159: 1200})
	fx.group(20349, 329)
	fx.flag(20349, 11).flag(20349, 16)
	fx.effect(20349, 1959, 4, fitMod("shipID", "ItemModifier", 4, 796, 2))
	fx.effect(20349, 2837, 4, fitMod("shipID", "ItemModifier", 265, 1159, 2))

	// Small Shield Extender I (377).
	fx.attrs(377, map[int64]float64{9: 40, 30: 2, 50: 20, 72: 400, 983: 2})
	fx.group(377, 38)
	fx.flag(377, 13).flag(377, 16)
	fx.effect(377, 21, 4, fitMod("shipID", "ItemModifier", 263, 72, 2))
	fx.effect(377, 2029, 4, fitMod("shipID", "ItemModifier", 552, 983, 2))

	// Small Shield Booster II (400).
	fx.attrs(400, map[int64]float64{9: 40, 30: 3, 50: 29, 6: 20, 68: 35, 73: 2000})
	fx.group(400, 40)
	fx.flag(400, 13).flag(400, 16)
	fx.flag(400, 4)

	// EMP S (185): EM 9 / EX 2 / KN 1.
	fx.attrs(185, map[int64]float64{114: 9, 116: 2, 117: 1, 118: 0, 120: 0.5, 244: 1})
	fx.group(185, 83)
	fx.effect(185, 596, 0, fitMod("otherID", "ItemModifier", 54, 120, 0))
	fx.effect(185, 600, 0, fitMod("otherID", "ItemModifier", 160, 244, 4))

	// Gunnery (3300): -2% turret cycle per level; applications
	// mirror real effects 413/414. Effect 132 (skillEffect) is
	// included to prove skillLevel stays an engine input.
	fx.attrs(3300, map[int64]float64{441: -2})
	fx.effect(3300, 132, 0,
		fitMod("itemID", "ItemModifier", 280, 276, 2),
		fitMod("itemID", "ItemModifier", 280, 275, 9))
	fx.effect(3300, 413, 0, fitMod("itemID", "ItemModifier", 441, 280, 0))
	fx.effect(3300, 414, 0, fitModSkill(51, 441, 6, 3300))

	// Small Projectile Turret (3302): +5% damage per level
	// (modeled on real effects 152/157 of Large Hybrid Turret).
	fx.attrs(3302, map[int64]float64{292: 5})
	fx.effect(3302, 152, 0, fitMod("itemID", "ItemModifier", 292, 280, 0))
	fx.effect(3302, 157, 0, fitModSkill(64, 292, 6, 3302))

	// Attribute metadata the fold needs.
	fx.meta(64, false, 1) // damageMultiplier: stacking-penalized
	fx.meta(51, false, 0) // speed (cycle)
	fx.meta(263, true, 0) // shieldCapacity
	fx.meta(265, true, 0) // armorHP
	for _, a := range []int64{267, 268, 269, 270, 271, 272, 273, 274, 109, 110, 111, 113} {
		fx.meta(a, false, 1) // resonances
	}
	return fx
}

// TestFitEngineCanonicalPunisherFit is the canonical
// check: a complete small fit whose headline numbers are worked
// by hand from the SDE fixture values.
func TestFitEngineCanonicalPunisherFit(t *testing.T) {
	fx := punisherFixture()
	items := []ItemInput{
		{TypeID: 2889}, {TypeID: 2889}, {TypeID: 2889},
		{TypeID: 519}, {TypeID: 20349}, {TypeID: 377}, {TypeID: 400},
	}
	res := Compute(fx.snap, 597, items, map[int64]int{3300: 5, 3302: 5},
		map[int64]int64{2889: 185}, nil)

	// Resources: PG 3*4 + 1 + 35 + 2 + 3 = 53 of 67;
	// CPU 3*9 + 30 + 23 + 20 + 29 = 129 of 140.
	near(t, "PG used", res.PowergridUsed, 53, 1e-9)
	near(t, "PG max", res.PowergridMax, 67, 1e-9)
	near(t, "CPU used", res.CPUUsed, 129, 1e-9)
	near(t, "CPU max", res.CPUMax, 140, 1e-9)

	// Slots: 3/4 high, 2/2 med (extender + booster), 2/5 low
	// (gyro + plate); turret hardpoints 3/4.
	if res.HighSlotsUsed != 3 || res.HighSlots != 4 ||
		res.MediumSlotsUsed != 2 || res.MediumSlots != 2 ||
		res.LowSlotsUsed != 2 || res.LowSlots != 5 ||
		res.TurretHardpointsUsed != 3 || res.TurretHardpoints != 4 {
		t.Fatalf("slots = hi %d/%d med %d/%d low %d/%d turret %d/%d",
			res.HighSlotsUsed, res.HighSlots, res.MediumSlotsUsed, res.MediumSlots,
			res.LowSlotsUsed, res.LowSlots, res.TurretHardpointsUsed, res.TurretHardpoints)
	}

	// Turret DPS, by hand:
	//   damage multiplier = 3.465 * 1.1 (gyro, first in chain)
	//                       * 1.25 (Small Projectile Turret V:
	//                       +5%/level pre-multiplied to +25)
	//   cycle = 3750ms * 0.895 (gyro) * 0.90 (Gunnery V: -2%/level)
	//   volley = (9+2+1) = 12 charge damage * multiplier
	//   DPS = 3 turrets * volley / cycle
	wantDPS := 3 * (12 * (3.465 * 1.1 * 1.25)) / (3750 * 0.895 * 0.90 / 1000)
	near(t, "turret DPS", res.TurretDPS, wantDPS, 0.001)
	near(t, "total DPS", res.DPS, wantDPS, 0.001)

	// HP: shield 350 + 400 (extender) = 750; armor 500 + 1200
	// (plate) = 1700; hull 450.
	near(t, "shield HP", res.ShieldHP, 750, 1e-9)
	near(t, "armor HP", res.ArmorHP, 1700, 1e-9)
	near(t, "hull HP", res.HullHP, 450, 1e-9)

	// EHP (omni = HP / mean resonance):
	//   shield mean = (1.0+0.8+0.6+0.5)/4 = 0.725 -> 1034.48
	//   armor  mean = (0.5+0.65+0.75+0.8)/4 = 0.675 -> 2518.52
	//   hull   450 / 0.67 -> 671.64
	near(t, "shield EHP", res.ShieldEHP.Omni, 750/0.725, 0.01)
	near(t, "armor EHP", res.ArmorEHP.Omni, 1700/0.675, 0.01)
	near(t, "hull EHP", res.HullEHP.Omni, 450/0.67, 0.01)
	near(t, "total EHP", res.EHP.Omni, 750/0.725+1700/0.675+450/0.67, 0.02)
	// Per-type spot check: shield vs pure EM = 750 / 1.0.
	near(t, "shield EM EHP", res.ShieldEHP.EM, 750, 0.01)

	// Tank rates: shield regen peak 2.5*750/625 = 3.0 HP/s;
	// booster 35 HP / 2 s = 17.5 HP/s.
	near(t, "shield regen peak", res.ShieldRegenPeak, 3.0, 1e-9)
	near(t, "shield boost rate", res.ShieldBoostRate, 17.5, 1e-9)

	// Capacitor: 400 GJ, 160 s recharge -> peak 6.25 GJ/s.
	// Booster draws 20/2 = 10 GJ/s > peak -> unstable.
	near(t, "cap capacity", res.CapacitorCapacity, 400, 1e-9)
	near(t, "cap peak", res.CapacitorPeakRecharge, 6.25, 1e-9)
	near(t, "cap draw", res.CapacitorDraw, 10, 1e-9)
	if res.CapacitorStable {
		t.Fatal("cap reported stable with draw 10 > peak 6.25")
	}
	if res.CapacitorDepletionSecs < 15 || res.CapacitorDepletionSecs > 300 {
		t.Fatalf("cap depletion = %v s, want a plausible minute-ish value", res.CapacitorDepletionSecs)
	}

	// Mobility: mass 1,190,000 + 375,000 (plate) = 1,565,000;
	// align = mass * agility * ln(4) / 1e6; speed untouched at
	// 355 (no propulsion module); signature 37 + 2 (extender).
	near(t, "mass", res.Mass, 1565000, 1)
	near(t, "align", res.AlignSeconds, 1565000*2.9*math.Log(4)/1e6, 0.001)
	near(t, "velocity", res.Velocity, 355, 1e-9)
	near(t, "signature", res.SignatureRadius, 39, 1e-9)
	near(t, "cargo (physics fallback)", res.CargoCapacity, 275, 1e-9)

	// The charge's otherID effects bound silently; nothing about
	// this ordinary fit should be reported unmodeled.
	for _, note := range res.Unmodeled {
		t.Fatalf("unexpected unmodeled note: %s", note)
	}
}

// TestFitEngineDrones checks drone activation limits and DPS.
func TestFitEngineDrones(t *testing.T) {
	fx := newFitFixture()
	// Drone boat: 25 Mbit/s bandwidth, 500 m3 bay.
	fx.attrs(1002, map[int64]float64{1271: 25, 283: 500, 263: 100, 265: 100, 9: 100, 482: 100, 55: 100000, 479: 100000})
	// Hobgoblin II (2456) real values: thermal 20 per volley,
	// damageMultiplier 1.92, 4 s cycle, 5 Mbit/s each.
	fx.attrs(2456, map[int64]float64{118: 20, 64: 1.92, 51: 4000, 1272: 5})
	fx.group(2456, 100)
	fx.phys(2456, Physics{Mass: 3000, Volume: 5})
	fx.meta(64, false, 1)

	fit := []ItemInput{{TypeID: 2456, Quantity: 5}}

	// Drones V: 5 active, DPS = 5 * 20 * 1.92 / 4 = 48.
	res := Compute(fx.snap, 1002, fit, map[int64]int{3436: 5}, nil, nil)
	if res.DronesActive != 5 {
		t.Fatalf("drones active = %d, want 5", res.DronesActive)
	}
	near(t, "drone DPS (V)", res.DroneDPS, 48, 0.001)
	near(t, "bandwidth used", res.DroneBandwidthUsed, 25, 1e-9)
	near(t, "drone bay used", res.DroneBayUsed, 25, 1e-9)

	// Drones II: only 2 controlled.
	res = Compute(fx.snap, 1002, fit, map[int64]int{3436: 2}, nil, nil)
	if res.DronesActive != 2 {
		t.Fatalf("drones active = %d, want 2", res.DronesActive)
	}
	near(t, "drone DPS (II)", res.DroneDPS, 19.2, 0.001)

	// Launched drones are in space, not in the ship: a hull bonus
	// to everything in the ship requiring Drones (the shape of the
	// Mining skill's yield bonus) leaves them alone.
	fx.requires(2456, SkillReq{SkillTypeID: 3436, Level: 1})
	fx.snap.Attrs[1002][9001] = 50
	fx.effect(1002, 9006, 0, fitModSkill(64, 9001, 6, 3436))
	res = Compute(fx.snap, 1002, fit, map[int64]int{3436: 5}, nil, nil)
	near(t, "drone DPS with a ship-located bonus", res.DroneDPS, 48, 0.001)
}

// TestFitEngineCapacitorEquilibrium pins the cap
// state: the equilibrium percentage when stable.
func TestFitEngineCapacitorEquilibrium(t *testing.T) {
	fx := newFitFixture()
	fx.attrs(1003, map[int64]float64{482: 400, 55: 160000, 263: 100, 265: 100, 9: 100, 479: 100000})
	// Draw 5 GJ/s (5 GJ per 1 s cycle): below the 6.25 peak.
	fx.attrs(2013, map[int64]float64{6: 5, 73: 1000})
	res := Compute(fx.snap, 1003, []ItemInput{{TypeID: 2013}}, nil, nil, nil)
	if !res.CapacitorStable {
		t.Fatal("cap should be stable at draw 5 < peak 6.25")
	}
	// Solve (sqrt(x)-x) = 5*160/(10*400) = 0.2 for the upper
	// root: x = ((1+sqrt(1-0.8))/2)^2 = 0.5236 -> 52.36%.
	s := (1 + math.Sqrt(1-0.8)) / 2
	near(t, "cap stable %", res.CapacitorStablePercent, 100*s*s, 0.05)

	// No draw at all: stable at 100%.
	res = Compute(fx.snap, 1003, nil, nil, nil, nil)
	if !res.CapacitorStable || res.CapacitorStablePercent != 100 {
		t.Fatalf("idle cap = stable %v at %v%%, want stable at 100", res.CapacitorStable, res.CapacitorStablePercent)
	}
}

// TestFitEngineAncillaryShieldBoosterCharge pins a loaded
// ancillary shield booster: its Cap Booster charge cancels the
// module's capacitor need and is used up four to a clip with a
// reload after, but never counts as capacitor injection (only a
// capacitor booster injects).
func TestFitEngineAncillaryShieldBoosterCharge(t *testing.T) {
	const hull, asb, capBooster, charge = 1003, 32772, 3566, 3552
	fx := newFitFixture()
	fx.attrs(hull, map[int64]float64{482: 400, 55: 160000})
	fx.attrs(asb, map[int64]float64{6: 198, 73: 3000, 68: 146, 56: 1, 1795: 60000})
	fx.phys(asb, Physics{Capacity: 14})
	fx.effect(asb, 4936, 1) // fueledShieldBoosting: no modifier rows
	fx.attrs(capBooster, map[int64]float64{73: 10000, 56: 1, 1795: 10000})
	fx.phys(capBooster, Physics{Capacity: 14})
	fx.effect(capBooster, EffectPowerBooster, 1)
	fx.attrs(charge, map[int64]float64{67: 75, 317: -100})
	fx.phys(charge, Physics{Volume: 3})
	fx.effect(charge, 804, 0, fitMod("otherID", "ItemModifier", AttrCapacitorNeed, 317, 6))

	res := Compute(fx.snap, hull, []ItemInput{{TypeID: asb, State: StateActive}}, nil, nil, nil)
	near(t, "unloaded draw", res.CapacitorDraw, 66, 1e-9)

	res = Compute(fx.snap, hull, []ItemInput{{TypeID: asb, State: StateActive}}, nil, map[int64]int64{asb: charge}, nil)
	near(t, "loaded draw", res.CapacitorDraw, 0, 1e-9)
	near(t, "loaded injection", res.CapacitorInjection, 0, 1e-9)
	near(t, "boost", res.ShieldBoostRate, 146.0/3, 1e-9)
	clip := res.ChargeClips[StateAttrKey(asb, StateActive)]
	if clip.Cycles != 4 || clip.ActiveSecs != 12 || clip.ReloadSecs != 60 {
		t.Fatalf("clip = %+v, want 4 cycles over 12 s then a 60 s reload", clip)
	}

	// The same charge in a capacitor booster injects 4 x 75 GJ
	// over 4 x 10 s of cycles and a 10 s reload.
	res = Compute(fx.snap, hull, []ItemInput{{TypeID: capBooster, State: StateActive}}, nil, map[int64]int64{capBooster: charge}, nil)
	near(t, "injection", res.CapacitorInjection, 300.0/50, 1e-9)
}

// TestFitEngineLoadSnapshot drives the DB loader end to end on
// fixture rows in the schema-029 tables.
func TestFitEngineLoadSnapshot(t *testing.T) {
	conn, q := testDB(t)
	ctx := context.Background()

	stmts := []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		   (597, 'Fixture Punisher', 25, 0, 1),
		   (20349, 'Fixture Plate', 329, 0, 1),
		   (2889, 'Fixture Autocannon', 55, 0, 1)`,
		`INSERT INTO sde_type_physics (type_id, mass, volume, capacity) VALUES (597, 1190000, 28600, 275)`,
		`INSERT INTO sde_attribute_types (attribute_id, name, stackable, high_is_good, unit_id, default_value) VALUES
		   (64, 'damageMultiplier', 0, 1, 0, 1),
		   (265, 'armorHP', 1, 1, 0, 0)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		   (597, 265, 500), (597, 263, 350),
		   (20349, 1159, 1200),
		   (2889, 64, 3.465)`,
		`INSERT INTO sde_effects (effect_id, name, category) VALUES (2837, 'armorHPBonusAdd', 4)`,
		`INSERT INTO sde_effect_modifiers (effect_id, domain, func, modified_attr, modifying_attr, operation, group_id, skill_type_id)
		   VALUES (2837, 'shipID', 'ItemModifier', 265, 1159, 2, 0, 0)`,
		`INSERT INTO sde_type_effects (type_id, effect_id, is_default) VALUES (20349, 2837, 0)`,
		`INSERT INTO sde_requirements (type_id, skill_type_id, level) VALUES (2889, 3302, 3)`,
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		   (3302, 'Fixture Small Projectile Turret', 255, 0, 1)`,
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES (3302, 292, 5)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	snap, err := LoadSnapshot(ctx, q, []int64{597, 20349, 2889})
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if got := snap.Attrs[597][265]; got != 500 {
		t.Fatalf("snapshot ship armor = %v, want 500", got)
	}
	if got := snap.Physics[597].Mass; got != 1190000 {
		t.Fatalf("snapshot ship mass = %v, want 1190000", got)
	}
	// The skill closure pulled 3302 in via the requirement.
	if got := snap.Attrs[3302][292]; got != 5 {
		t.Fatalf("snapshot skill attr = %v, want 5", got)
	}
	if eff := snap.Effects[2837]; eff == nil || len(eff.Modifiers) != 1 {
		t.Fatalf("snapshot effect 2837 = %+v", eff)
	}

	res := Compute(snap, 597, []ItemInput{{TypeID: 20349}}, nil, nil, nil)
	near(t, "armor after plate", res.ArmorHP, 1700, 0.001)
}

// TestFitEngineT3Subsystems pins strategic-cruiser slot morphing:
// the T3 hull carries no slots of its own; fitted subsystems grant
// them through the hiSlotModifier / medSlotModifier /
// lowSlotModifier attributes (1374/1375/1376) plus hardpoint
// modifiers (1368/1369). The dump's slotModifier effect (3774)
// carries no dogma modifiers, so the grants sum directly.
// Fixture values mirror the live dump for a Tengu (29984) with
// four real subsystems (45601/45589/45613/45625): 8/6/2 in game.
func TestFitEngineT3Subsystems(t *testing.T) {
	conn, q := testDB(t)
	ctx := context.Background()

	stmts := []string{
		`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES
		   (29984, 'Fixture Tengu', 963, 0, 1),
		   (45601, 'Fixture Offensive', 956, 0, 1),
		   (45589, 'Fixture Defensive', 954, 0, 1),
		   (45613, 'Fixture Propulsion', 957, 0, 1),
		   (45625, 'Fixture Core', 958, 0, 1)`,
		// Hull: no slots of its own, 3 rig slots.
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		   (29984, 14, 0), (29984, 13, 0), (29984, 12, 0), (29984, 1137, 3)`,
		// Subsystem slot/hardpoint grants (live dump values).
		`INSERT INTO sde_type_attributes (type_id, attribute_id, value) VALUES
		   (45601, 1374, 7), (45601, 1375, 0), (45601, 1376, 0), (45601, 1369, 6),
		   (45589, 1374, 1), (45589, 1375, 3), (45589, 1376, 0),
		   (45613, 1374, 0), (45613, 1375, 0), (45613, 1376, 1),
		   (45625, 1374, 0), (45625, 1375, 3), (45625, 1376, 1)`,
		`INSERT INTO sde_effects (effect_id, name, category) VALUES (3772, 'subSystem', 0)`,
		`INSERT INTO sde_type_effects (type_id, effect_id, is_default) VALUES
		   (45601, 3772, 0), (45589, 3772, 0), (45613, 3772, 0), (45625, 3772, 0)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	snap, err := LoadSnapshot(ctx, q, []int64{29984, 45601, 45589, 45613, 45625})
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}

	// Bare hull: no slots.
	bare := Compute(snap, 29984, nil, nil, nil, nil)
	if bare.HighSlots != 0 || bare.MediumSlots != 0 || bare.LowSlots != 0 {
		t.Fatalf("bare T3 slots = %d/%d/%d, want 0/0/0",
			bare.HighSlots, bare.MediumSlots, bare.LowSlots)
	}

	// Full subsystem set: 8 high, 6 mid, 2 low, 6 launcher hardpoints.
	res := Compute(snap, 29984, []ItemInput{
		{TypeID: 45601}, {TypeID: 45589}, {TypeID: 45613}, {TypeID: 45625},
	}, nil, nil, nil)
	if res.HighSlots != 8 || res.MediumSlots != 6 || res.LowSlots != 2 {
		t.Fatalf("T3 slots = %d/%d/%d, want 8/6/2",
			res.HighSlots, res.MediumSlots, res.LowSlots)
	}
	if res.LauncherHardpoints != 6 {
		t.Fatalf("T3 launcher hardpoints = %d, want 6", res.LauncherHardpoints)
	}
	if res.RigSlots != 3 {
		t.Fatalf("T3 rig slots = %d, want 3", res.RigSlots)
	}
}

// TestFitEngineSubsystemSkillScaling pins the Loki acceptance
// case with the live SDE's per-level pattern (verified
// 2026-10-05): the subsystem skill's effect pre-multiplies the
// subsystem's bonus attribute by skillLevel (op 0), and the
// subsystem's effect applies the scaled bonus to webifiers
// (op 6, postPercent). Effective strength = base x (1 +
// bonusPerLevel x skillLevel).
func TestFitEngineSubsystemSkillScaling(t *testing.T) {
	const (
		ship   = 1002
		sub    = 6001
		web    = 6002
		skill  = 2002
		subGrp = 900
		webGrp = 902
		bonus  = 2000 // web bonus attr, 10.0 = 10% per level
	)
	f := newFitFixture().
		group(ship, 25).group(sub, subGrp).group(web, webGrp).
		attrs(ship, map[int64]float64{14: 3, 13: 3, 12: 2}).
		attrs(sub, map[int64]float64{bonus: 10.0}).
		attrs(web, map[int64]float64{20: -60.0}).
		attrs(skill, map[int64]float64{}).
		flag(sub, 3772). // subsystem slot marker
		flag(web, 12).   // high slot marker
		effect(sub, 9001, 0,
			fitModGroup(20, bonus, 6, webGrp)).
		effect(skill, 9002, 0,
			fitModGroup(bonus, 280, 0, subGrp)).
		requires(sub, SkillReq{SkillTypeID: skill, Level: 1})
	items := []ItemInput{{TypeID: sub, Quantity: 1}, {TypeID: web, Quantity: 1}}

	// Level 3: 10% x 3 -> factor 1.3 -> -60 x 1.3 = -78.
	res := Compute(f.snap, ship, items, map[int64]int{skill: 3}, nil, nil)
	near(t, "web strength at skill 3", res.ItemAttrs[web][20], -78, 1e-9)

	// All V: factor 1.5 -> -90.
	res = Compute(f.snap, ship, items, map[int64]int{skill: 5}, nil, nil)
	near(t, "web strength at skill 5", res.ItemAttrs[web][20], -90, 1e-9)
}

// TestFitEngineDPSVolley pins DPS and volley on a gunned ship:
// 5x T2 medium guns (damageMultiplier 5, 5s cycle, charge volley
// 20) plus drones. Volley = multiplier x charge volley; DPS =
// volley / cycle.
func TestFitEngineDPSVolley(t *testing.T) {
	const (
		ship   = 1001
		gun    = 3001
		charge = 4001
		drone  = 5001
	)
	f := newFitFixture().
		group(ship, 25).group(gun, 59).group(charge, 901).group(drone, 100).
		attrs(ship, map[int64]float64{14: 3, 13: 3, 12: 2, 1271: 50, 283: 50}).
		attrs(gun, map[int64]float64{64: 5, 51: 5000, 50: 15, 30: 10}).
		attrs(charge, map[int64]float64{114: 5, 116: 5, 117: 5, 118: 5, 64: 1}).
		attrs(drone, map[int64]float64{1272: 10, 51: 1000, 64: 1.2, 114: 4, 116: 3, 117: 2, 118: 1}).
		flag(gun, 12). // high slot
		flag(gun, 42). // turret fitted (effect 42)
		phys(drone, Physics{Volume: 5})
	// effect 42 = turret marker; the engine checks EffectTurretFitted.
	f.snap.TypeEffects[gun] = append(f.snap.TypeEffects[gun], 42)
	f.snap.Effects[42] = &Effect{Category: 0}

	items := []ItemInput{{TypeID: gun, Quantity: 5}, {TypeID: drone, Quantity: 5}}
	charges := map[int64]int64{gun: charge}
	res := Compute(f.snap, ship, items, map[int64]int{3436: 5}, charges, nil)

	// Per gun: volley 20 x multiplier 5 = 100; 5 guns = 500.
	near(t, "turret volley", res.TurretVolley, 500, 1e-9)
	// DPS: 500 / 5s = 100.
	near(t, "turret DPS", res.TurretDPS, 100, 1e-9)
	// Drones: 5 active (bandwidth 50/10), volley 10 x 1.2 = 12 each.
	near(t, "drone volley", res.DroneVolley, 60, 1e-9)
	near(t, "drone DPS", res.DroneDPS, 60, 1e-9)
	near(t, "total DPS", res.DPS, 160, 1e-9)
	near(t, "total volley", res.Volley, 560, 1e-9)
}

// TestFitEngineHullAndSkillBonusesReachMissiles pins both ways a
// loaded missile gains damage: the Drake's kinetic hull bonus (a
// charID OwnerRequiredSkillModifier, effect 5340) and the Heavy
// Missiles skill's bonus, which the SDE carries as effect 668 with
// no modifier rows.
func TestFitEngineHullAndSkillBonusesReachMissiles(t *testing.T) {
	const (
		ship     = 1001
		launcher = 3002
		missile  = 4002
		skill    = 3324
	)
	f := newFitFixture().
		group(ship, 419).group(launcher, 510).group(missile, 385).
		attrs(ship, map[int64]float64{14: 2, 743: 10}).
		attrs(launcher, map[int64]float64{51: 10000}).
		attrs(missile, map[int64]float64{117: 100}).
		attrs(skill, map[int64]float64{292: 5}).
		requires(missile, SkillReq{SkillTypeID: skill, Level: 1}).
		meta(64, false, 1).meta(212, false, 1).meta(117, true, 0).
		effect(ship, 5340, 0, Modifier{Domain: "charID", Func: "OwnerRequiredSkillModifier", ModifiedAttr: 117, ModifyingAttr: 743, Operation: 6, SkillTypeID: skill}).
		effect(skill, 152, 0, fitMod("itemID", "ItemModifier", 292, 280, 0)).
		flag(skill, 668).
		flag(launcher, EffectHiPower).
		flag(launcher, EffectLauncherFitted)

	items := []ItemInput{{TypeID: launcher, Quantity: 2}}
	res := Compute(f.snap, ship, items, map[int64]int{skill: 5}, map[int64]int64{launcher: missile}, nil)

	// Kinetic 100 x 1.10 (hull) x 1.25 (skill 5 x 5%) = 137.5 per
	// volley; two launchers on a 10 s cycle = 27.5 DPS.
	near(t, "missile volley", res.MissileVolley, 275, 1e-9)
	near(t, "missile DPS", res.MissileDPS, 27.5, 1e-9)
}

// TestFitEngineCapWarfare pins neutralizer and nosferatu drain.
// Remote capacitor transmitters (group 67) are logistics, not
// offensive drain, even though they share powerTransferAmount.
func TestFitEngineCapWarfare(t *testing.T) {
	const (
		ship = 1001
		neut = 6003
		nos  = 6004
		xfer = 6005
	)
	f := newFitFixture().
		group(ship, 25).group(neut, 903).group(nos, 68).group(xfer, 67).
		attrs(ship, map[int64]float64{14: 3, 13: 3, 12: 2}).
		attrs(neut, map[int64]float64{97: 180, 73: 12000}).
		attrs(nos, map[int64]float64{90: 90, 73: 10000}).
		attrs(xfer, map[int64]float64{90: 90, 73: 10000}).
		flag(neut, 13).flag(nos, 13).flag(xfer, 13)
	items := []ItemInput{
		{TypeID: neut, Quantity: 2},
		{TypeID: nos, Quantity: 1},
		{TypeID: xfer, Quantity: 1},
	}
	res := Compute(f.snap, ship, items, map[int64]int{2001: 5}, nil, nil)

	near(t, "neut per cycle", res.NeutDrainPerCycle, 360, 1e-9)
	near(t, "neut per sec", res.NeutDrainPerSec, 30, 1e-9)
	near(t, "nos per cycle", res.NosDrainPerCycle, 90, 1e-9)
	near(t, "nos per sec", res.NosDrainPerSec, 9, 1e-9)
}

// TestFitEngineShipRestricted: a siege module (canFitShipGroup01
// = 485 Dreadnought) is allowed on a dread and flagged on a
// cruiser.
func TestFitEngineShipRestricted(t *testing.T) {
	const (
		dread = 1003
		ship  = 1001
		siege = 6006
	)
	f := newFitFixture().
		group(dread, 485).group(ship, 25).group(siege, 903).
		attrs(dread, map[int64]float64{14: 3, 13: 3, 12: 2}).
		attrs(ship, map[int64]float64{14: 3, 13: 3, 12: 2}).
		attrs(siege, map[int64]float64{1298: 485}).
		flag(siege, 13)
	items := []ItemInput{{TypeID: siege, Quantity: 1}}

	res := Compute(f.snap, dread, items, map[int64]int{2001: 5}, nil, nil)
	if len(res.Restricted) != 0 {
		t.Errorf("siege on dread: %d restrictions, want 0", len(res.Restricted))
	}

	res = Compute(f.snap, ship, items, map[int64]int{2001: 5}, nil, nil)
	if len(res.Restricted) != 1 {
		t.Fatalf("siege on cruiser: %d restrictions, want 1", len(res.Restricted))
	}
	if res.Restricted[0].TypeID != siege {
		t.Errorf("restricted type = %d, want %d", res.Restricted[0].TypeID, siege)
	}
	if len(res.Restricted[0].NeedGroup) != 1 || res.Restricted[0].NeedGroup[0] != 485 {
		t.Errorf("restricted needs %v, want group [485]", res.Restricted[0].NeedGroup)
	}
}

// Real SDE values for the High-grade Snake implant set, copied
// from the live ESI dogma endpoints on 2026-10-05. Attribute 315
// = velocityBonus, 802 = implantSetSerpentis, 37 = maxVelocity.
// Effect 394 (navigationVelocityBonusPostPercentMaxVelocityShip)
// post-percents each implant's velocityBonus onto the ship;
// effect 1261 (setBonusSerpentis) is a charID
// LocationGroupModifier that PRE-MULTIPLIES (operator 0) every
// set implant's velocityBonus by each set implant's
// implantSetSerpentis. EVE University documents the full-set
// total as +24.73% velocity, and its stated formula (set
// multiplier = product of all set bonuses; each effect bonus
// times that; the results multiplied together) is exactly what
// this SDE mechanism computes, no special-case code.
func snakeSetFixture() (*fitFixture, int64) {
	fx := newFitFixture()
	ship := int64(1001)
	fx.attrs(ship, map[int64]float64{37: 300})
	fx.meta(37, false, 0)
	fx.meta(315, false, 0)
	fx.meta(802, false, 0)
	snakes := []struct {
		id  int64
		vb  float64 // 315; -1 = attribute absent (omega)
		set float64 // 802
	}{
		{19540, 0.5, 1.15},   // Alpha
		{19551, 0.625, 1.15}, // Beta
		{19553, 0.75, 1.15},  // Gamma
		{19554, 0.875, 1.15}, // Delta
		{19555, 1.0, 1.15},   // Epsilon
		{19556, -1, 3.0},     // Omega: set bonus only, no direct bonus
	}
	for _, s := range snakes {
		a := map[int64]float64{802: s.set}
		if s.vb >= 0 {
			a[315] = s.vb
		}
		fx.attrs(s.id, a)
		fx.group(s.id, 300)
		fx.effect(s.id, 394, 0, Modifier{Domain: "shipID", Func: "ItemModifier", ModifiedAttr: 37, ModifyingAttr: 315, Operation: 6})
		fx.effect(s.id, 1261, 0, Modifier{Domain: "charID", Func: "LocationGroupModifier", ModifiedAttr: 315, ModifyingAttr: 802, Operation: 0, GroupID: 300})
	}
	return fx, ship
}

func TestFitEngineImplantSetBonusFull(t *testing.T) {
	fx, ship := snakeSetFixture()
	implants := []int64{19540, 19551, 19553, 19554, 19555, 19556}
	res := Compute(fx.snap, ship, nil, nil, nil, implants)
	// Set multiplier = 1.15^5 * 3.0 = 6.0340715625; each
	// velocityBonus times that; ship x prod(1 + vb/100):
	// 300 * 1.2473815114 = 374.214453 (+24.74%, the documented
	// +24.73% within rounding).
	if math.Abs(res.Velocity-374.214453) > 0.01 {
		t.Errorf("full HG Snake set velocity = %.6f, want 374.214453", res.Velocity)
	}
}

func TestFitEngineImplantSetBonusPartial(t *testing.T) {
	fx, ship := snakeSetFixture()
	// Alpha + Beta + Gamma only: set multiplier = 1.15^3.
	implants := []int64{19540, 19551, 19553}
	res := Compute(fx.snap, ship, nil, nil, nil, implants)
	// 300 * 1.0287846784 = 308.635404.
	if math.Abs(res.Velocity-308.635404) > 0.01 {
		t.Errorf("partial HG Snake set velocity = %.6f, want 308.635404", res.Velocity)
	}
}

func TestFitEngineImplantsNoImplants(t *testing.T) {
	fx, ship := snakeSetFixture()
	res := Compute(fx.snap, ship, nil, nil, nil, nil)
	if math.Abs(res.Velocity-300) > 1e-9 {
		t.Errorf("no implants velocity = %.6f, want 300", res.Velocity)
	}
}

// ---------------------------------------------------------------------------
// Module states.
// ---------------------------------------------------------------------------

// stateFixture builds a ship plus three modules:
//   - 2001 "Test Booster": active (cat 1) effect adding its bonus
//     attr 1000 to ship attr 2000; CPU 10, PG 10, cap need 5/cycle,
//     cycle 5 s.
//   - 2002 "Test Plate": passive (cat 0) effect adding flat 50 to
//     ship attr 2001, plus the onlining effect (16, filed in the
//     active category like every real module); CPU 5, PG 5.
//   - 2003 "Test Heater": like 2001, plus an overload (cat 5)
//     effect raising its own bonus attr 1000 by 20% (op 6).
//   - 2004 "Test Rig": rig-slot flag, passive bonus.
func stateFixture() (*fitFixture, int64) {
	const ship = int64(1001)
	fx := newFitFixture()
	fx.attrs(ship, map[int64]float64{2000: 100, 2001: 200})
	// Active module.
	fx.attrs(2001, map[int64]float64{50: 10, 30: 10, 6: 5, 73: 5000, 1000: 10})
	fx.effect(2001, 9001, 1, fitMod("shipID", "ItemModifier", 2000, 1000, 2))
	// Passive module.
	fx.attrs(2002, map[int64]float64{50: 5, 30: 5, 1002: 50})
	fx.effect(2002, 9002, 0, fitMod("shipID", "ItemModifier", 2001, 1002, 2))
	fx.effect(2002, EffectOnline, 1)
	// Heatable active module.
	fx.attrs(2003, map[int64]float64{50: 10, 30: 10, 6: 5, 73: 5000, 1000: 10, 1001: 20})
	fx.effect(2003, 9003, 1, fitMod("shipID", "ItemModifier", 2000, 1000, 2))
	fx.effect(2003, 9004, 5, fitMod("itemID", "ItemModifier", 1000, 1001, 6))
	// Rig.
	fx.attrs(2004, map[int64]float64{1153: 10})
	fx.flag(2004, EffectRigSlot)
	fx.effect(2004, 9005, 0, fitMod("shipID", "ItemModifier", 2001, 1002, 2))
	return fx, ship
}

// TestFitRepairModulesCycle: armor repairers, shield boosters and
// hull repairers define themselves by an active-category effect
// that carries no modifiers (armorRepair 27, shieldBoosting 21 in
// the real dump). The snapshot keeps such effects for their
// categories, so the modules default to Active and their rates
// land; when the category is missing they fall back to Online and
// every rate (and their capacitor draw) silently reads zero.
func TestFitRepairModulesCycle(t *testing.T) {
	const ship = int64(1001)
	fx := newFitFixture()
	fx.attrs(ship, map[int64]float64{
		263: 1000, 265: 1000, 9: 1000, 482: 1000, 55: 100000,
		267: 0.5, 268: 0.5, 269: 0.5, 270: 0.5,
		271: 0.5, 272: 0.5, 273: 0.5, 274: 0.5,
		109: 0.5, 110: 0.5, 111: 0.5, 113: 0.5,
		479: 100000,
	})
	// Repair modules: amount / duration / capacitor need, with a
	// modifier-less active effect each (kept for its category).
	fx.attrs(3001, map[int64]float64{84: 300, 73: 10000, 6: 100}) // armor: 300 HP / 10 s
	fx.attrs(3002, map[int64]float64{68: 240, 73: 4000, 6: 40})   // shield: 240 HP / 4 s
	fx.attrs(3003, map[int64]float64{83: 90, 73: 6000, 6: 30})    // hull: 90 HP / 6 s
	for _, m := range []struct {
		typeID, effectID int64
	}{{3001, 27}, {3002, 21}, {3003, 9027}} {
		fx.snap.TypeEffects[m.typeID] = append(fx.snap.TypeEffects[m.typeID], m.effectID)
		fx.snap.Effects[m.effectID] = &Effect{Name: "activeNoModifiers", Category: 1}
		fx.flag(m.typeID, 16)
	}

	for _, typeID := range []int64{3001, 3002, 3003} {
		states := ModuleValidStates(fx.snap, typeID)
		found := false
		for _, s := range states {
			found = found || s == StateActive
		}
		if !found {
			t.Errorf("type %d states = %v, want Active among them", typeID, states)
		}
		if got := NormalizeModuleState(fx.snap, typeID, ""); got != StateActive {
			t.Errorf("type %d defaults to %q, want Active", typeID, got)
		}
	}

	res := Compute(fx.snap, ship, []ItemInput{{TypeID: 3001}, {TypeID: 3002}, {TypeID: 3003}}, nil, nil, nil)
	near(t, "armor repair rate", res.ArmorRepairRate, 30, 1e-9)
	near(t, "shield boost rate", res.ShieldBoostRate, 60, 1e-9)
	near(t, "hull repair rate", res.HullRepairRate, 15, 1e-9)
	// Capacitor draw counts all three: 100/10 + 40/4 + 30/6 = 25.
	near(t, "capacitor draw", res.CapacitorDraw, 25, 1e-9)
}

// TestFitSmartbombDamage: a smartbomb's damage rides on the
// module itself (no charge), and counts toward the totals. Two
// Small Proton Smartbomb I shapes: 50 explosive damage per 10 s
// cycle each.
func TestFitSmartbombDamage(t *testing.T) {
	const ship = int64(1001)
	fx := newFitFixture()
	fx.attrs(ship, map[int64]float64{263: 1000, 265: 1000, 9: 1000})
	fx.attrs(3001, map[int64]float64{116: 50, 73: 10000})
	fx.group(3001, groupSmartbomb)
	fx.snap.TypeEffects[3001] = append(fx.snap.TypeEffects[3001], 9030)
	fx.snap.Effects[9030] = &Effect{Name: "smartBomb", Category: 1}

	res := Compute(fx.snap, ship, []ItemInput{{TypeID: 3001}, {TypeID: 3001}}, nil, nil, nil)
	near(t, "smartbomb DPS", res.SmartbombDPS, 10, 1e-9)
	near(t, "smartbomb volley", res.SmartbombVolley, 100, 1e-9)
	near(t, "total DPS", res.DPS, 10, 1e-9)
	near(t, "total volley", res.Volley, 100, 1e-9)
}

func TestFitModuleStateDefaults(t *testing.T) {
	fx, ship := stateFixture()
	// No states given: active module behaves active, passive online.
	res := Compute(fx.snap, ship, []ItemInput{{TypeID: 2001}, {TypeID: 2002}}, nil, nil, nil)
	near(t, "default active bonus", res.ShipAttrs[2000], 110, 1e-9)
	near(t, "default passive bonus", res.ShipAttrs[2001], 250, 1e-9)
	near(t, "default CPU", res.CPUUsed, 15, 1e-9)
	near(t, "default PG", res.PowergridUsed, 15, 1e-9)
}

func TestFitModuleStateOffline(t *testing.T) {
	fx, ship := stateFixture()
	res := Compute(fx.snap, ship, []ItemInput{
		{TypeID: 2001, State: StateOffline},
		{TypeID: 2002, State: StateOffline},
	}, nil, nil, nil)
	// Offline: no PG, no CPU, no effects, no cap draw.
	near(t, "offline CPU", res.CPUUsed, 0, 1e-9)
	near(t, "offline PG", res.PowergridUsed, 0, 1e-9)
	near(t, "offline active bonus", res.ShipAttrs[2000], 100, 1e-9)
	near(t, "offline passive bonus", res.ShipAttrs[2001], 200, 1e-9)
	near(t, "offline cap draw", res.CapacitorDraw, 0, 1e-9)
}

func TestFitModuleStateOnlineInactive(t *testing.T) {
	fx, ship := stateFixture()
	res := Compute(fx.snap, ship, []ItemInput{
		{TypeID: 2001, State: StateOnline},
		{TypeID: 2002, State: StateOnline},
	}, nil, nil, nil)
	// Online: PG/CPU counted, passive effect applies, active
	// effect does not, nothing cycles (no cap draw).
	near(t, "online CPU", res.CPUUsed, 15, 1e-9)
	near(t, "online PG", res.PowergridUsed, 15, 1e-9)
	near(t, "online active bonus absent", res.ShipAttrs[2000], 100, 1e-9)
	near(t, "online passive bonus present", res.ShipAttrs[2001], 250, 1e-9)
	near(t, "online cap draw", res.CapacitorDraw, 0, 1e-9)
}

func TestFitModuleStateOverheated(t *testing.T) {
	fx, ship := stateFixture()
	active := Compute(fx.snap, ship, []ItemInput{{TypeID: 2003, State: StateActive}}, nil, nil, nil)
	heated := Compute(fx.snap, ship, []ItemInput{{TypeID: 2003, State: StateOverheated}}, nil, nil, nil)
	// Active: 100 + 10 = 110. Overheated: bonus attr 10 -> 12
	// (+20% overload), ship 100 + 12 = 112.
	near(t, "active bonus", active.ShipAttrs[2000], 110, 1e-9)
	near(t, "overheated bonus", heated.ShipAttrs[2000], 112, 1e-9)
	// Heat costs the same PG/CPU and still cycles.
	near(t, "overheated CPU", heated.CPUUsed, 10, 1e-9)
	near(t, "overheated cap draw", heated.CapacitorDraw, 1, 1e-9)
	// The heat note must not fire: overload is modeled now.
	for _, n := range heated.Unmodeled {
		if len(n) >= 8 && n[:8] == "effect 9" {
			t.Errorf("overheated fit still notes unmodeled: %q", n)
		}
	}
}

func TestFitModuleStateMixedInstances(t *testing.T) {
	fx, ship := stateFixture()
	// Two identical modules, one active one overheated: separate
	// entities, both bonuses stack (100 + 10 + 12).
	res := Compute(fx.snap, ship, []ItemInput{
		{TypeID: 2003, Quantity: 1, State: StateActive},
		{TypeID: 2003, Quantity: 1, State: StateOverheated},
	}, nil, nil, nil)
	near(t, "mixed states bonus", res.ShipAttrs[2000], 122, 1e-9)
	near(t, "mixed states CPU", res.CPUUsed, 20, 1e-9)
}

func TestFitModuleValidStates(t *testing.T) {
	fx, _ := stateFixture()
	eq := func(what string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s = %v, want %v", what, got, want)
			}
		}
	}
	// Passive-only module: offline/online.
	eq("passive", ModuleValidStates(fx.snap, 2002), []string{"offline", "online"})
	// Active, not heatable: + active.
	eq("active", ModuleValidStates(fx.snap, 2001), []string{"offline", "online", "active"})
	// Active + overload: all four.
	eq("heatable", ModuleValidStates(fx.snap, 2003), []string{"offline", "online", "active", "overheated"})
	// Rig: no states.
	if vs := ModuleValidStates(fx.snap, 2004); len(vs) != 0 {
		t.Errorf("rig states = %v, want none", vs)
	}
	// A targeted module (nosferatu, web, warp disruptor) carries
	// only a target-category effect: it still cycles, heats, and by
	// default draws capacitor, 5 GJ every 5 s.
	fx.attrs(2005, map[int64]float64{50: 10, 30: 10, 6: 5, 73: 5000})
	fx.effect(2005, 9006, 2)
	fx.effect(2005, 9007, 5)
	fx.effect(2005, EffectOnline, 1)
	eq("targeted", ModuleValidStates(fx.snap, 2005), []string{"offline", "online", "active", "overheated"})
	res := Compute(fx.snap, 1001, []ItemInput{{TypeID: 2005, Quantity: 1}}, nil, nil, nil)
	near(t, "targeted module cap draw", res.CapacitorDraw, 1, 1e-9)
}

func TestFitNormalizeModuleState(t *testing.T) {
	fx, _ := stateFixture()
	if got := NormalizeModuleState(fx.snap, 2001, ""); got != StateActive {
		t.Errorf("active default = %q, want active", got)
	}
	if got := NormalizeModuleState(fx.snap, 2002, ""); got != StateOnline {
		t.Errorf("passive default = %q, want online", got)
	}
	// Overheat on a passive module demotes to the default.
	if got := NormalizeModuleState(fx.snap, 2002, StateOverheated); got != StateOnline {
		t.Errorf("passive overheated = %q, want online", got)
	}
	// Bogus input demotes to the default.
	if got := NormalizeModuleState(fx.snap, 2001, "meltdown"); got != StateActive {
		t.Errorf("bogus state = %q, want active", got)
	}
}

// TestFitEnginePerWeaponFigures pins the per-weapon record
// the module tooltip reads: one gun's own DPS and volley,
// not the rack total, keyed by the weapon's state key.
func TestFitEnginePerWeaponFigures(t *testing.T) {
	fx := punisherFixture()
	items := []ItemInput{
		{TypeID: 2889}, {TypeID: 2889}, {TypeID: 2889},
		{TypeID: 519}, {TypeID: 20349}, {TypeID: 377}, {TypeID: 400},
	}
	res := Compute(fx.snap, 597, items, map[int64]int{3300: 5, 3302: 5},
		map[int64]int64{2889: 185}, nil)
	mult := 3.465 * 1.1 * 1.25
	cycle := 3750 * 0.895 * 0.90 / 1000
	key := StateAttrKey(2889, "")
	near(t, "per-gun volley", res.WeaponVolley[key], 12*mult, 0.001)
	near(t, "per-gun DPS", res.WeaponDPS[key], 12*mult/cycle, 0.001)
	near(t, "per-gun DPS x3 = rack total", 3*res.WeaponDPS[key], res.TurretDPS, 0.001)
	// A module that deals no damage records nothing.
	if _, ok := res.WeaponDPS[StateAttrKey(519, "")]; ok {
		t.Errorf("non-weapon type 519 has a per-weapon DPS entry")
	}
}

// TestFitEngineSynchronizerChain pins a four-deep modifier chain in
// the shape of the Imperial Navy Synchronizer (effects 12963, 12982,
// 12980, 13071): each navy module adds 1 to the rig's module count,
// the count adds to the rig's damage bonus, the bonus raises the
// rig's hidden multiplier, and the multiplier scales turret damage.
// Every link must be final before the next one reads it, and only
// one synchronizer may be fitted (maxGroupFitted 1).
func TestFitEngineSynchronizerChain(t *testing.T) {
	const (
		ship    = 1003
		navy    = 6101 // navy module, carries the count attribute
		rig     = 6102
		turret  = 6103
		rigGrp  = 5140
		gunGrp  = 53
		navyGrp = 52
	)
	f := newFitFixture().
		group(ship, 25).group(navy, navyGrp).group(rig, rigGrp).group(turret, gunGrp).
		attrs(ship, map[int64]float64{14: 3, 13: 3, 12: 3, 1137: 3}).
		attrs(navy, map[int64]float64{6312: 1}).
		attrs(rig, map[int64]float64{6405: 5, 6316: 0, 6529: 1, AttrMaxGroupFitted: 1}).
		attrs(turret, map[int64]float64{64: 3}).
		flag(navy, 13).flag(rig, EffectRigSlot).flag(turret, 12).
		effect(navy, 12963, 0, fitModGroup(6316, 6312, 2, rigGrp)).
		effect(rig, 12982, 0, fitMod("itemID", "ItemModifier", 6405, 6316, 2)).
		effect(rig, 12980, 0, fitModGroup(6529, 6405, 6, rigGrp)).
		effect(rig, 13071, 0, fitModGroup(64, 6529, 4, gunGrp))
	items := []ItemInput{{TypeID: navy, Quantity: 2}, {TypeID: rig, Quantity: 1}, {TypeID: turret, Quantity: 1}}

	// Two navy modules: count 2, bonus 5 + 2 = 7%, multiplier 1.07,
	// turret damage multiplier 3 x 1.07 = 3.21.
	res := Compute(f.snap, ship, items, nil, nil, nil)
	near(t, "rig module count", res.ItemAttrs[rig][6316], 2, 1e-9)
	near(t, "turret damage multiplier", res.ItemAttrs[turret][64], 3.21, 1e-9)
	if len(res.OverGroupLimit) != 0 {
		t.Fatalf("one rig flagged over its group limit: %+v", res.OverGroupLimit)
	}

	// One synchronizer per ship: a second is a fit error.
	items[1].Quantity = 2
	res = Compute(f.snap, ship, items, nil, nil, nil)
	if want := (GroupLimit{GroupID: rigGrp, Allowed: 1, Fitted: 2}); len(res.OverGroupLimit) != 1 || res.OverGroupLimit[0] != want {
		t.Fatalf("group limits = %+v, want [%+v]", res.OverGroupLimit, want)
	}
}

// TestFitEngineReactivationDelaySpreadsCapUse pins sustained rates
// for a module that must wait before running again (the Aberrant
// 'Vital' modules: 20 s burst, 120 s reactivation delay): its cap
// need spreads over duration plus delay.
func TestFitEngineReactivationDelaySpreadsCapUse(t *testing.T) {
	const ship, mod = 1004, 6201
	f := newFitFixture().
		attrs(ship, map[int64]float64{482: 1000, 55: 100000, 13: 1}).
		attrs(mod, map[int64]float64{AttrCapacitorNeed: 70, AttrDuration: 20000, AttrReactivationDelay: 120000}).
		flag(mod, 13).
		effect(mod, 9101, 1)
	res := Compute(f.snap, ship, []ItemInput{{TypeID: mod, Quantity: 1}}, nil, nil, nil)
	// 70 GJ every 20 s + 120 s = 0.5 GJ/s.
	near(t, "capacitor draw", res.CapacitorDraw, 0.5, 1e-9)
}

// TestFitEngineFighterSquadrons pins fighter launch and damage: a
// hull with two tubes, one light slot and no heavy slots launches
// one light squadron of six from 18 carried. With its abilities at
// their defaults, attack (6 x 100 / 5 s = 120) and the missile
// salvo (6 x 200 / 14 s) both count toward DPS; switching missiles
// off leaves the attack. A heavy line never launches and says why.
func TestFitEngineFighterSquadrons(t *testing.T) {
	const (
		carrier = 1001
		fighter = 4003
		heavy   = 4004
	)
	f := newFitFixture().
		attrs(carrier, map[int64]float64{AttrFighterTubes: 2, AttrFighterLightSlots: 1}).
		attrs(fighter, map[int64]float64{
			AttrFighterSquadronMaxSize: 6, AttrFighterSquadronIsLight: 1,
			2227: 100, AttrFighterAttackMissileMult: 1, AttrFighterAttackMissileDuration: 5000,
			2131: 200, AttrFighterMissilesMult: 1, AttrFighterMissilesDuration: 14000,
		}).
		flag(fighter, EffectFighterAttack).flag(fighter, EffectFighterMissiles).
		attrs(heavy, map[int64]float64{AttrFighterSquadronMaxSize: 3, AttrFighterSquadronIsHeavy: 1}).
		flag(heavy, EffectFighterAttack)
	res := Compute(f.snap, carrier, []ItemInput{{TypeID: fighter, Quantity: 18}, {TypeID: heavy, Quantity: 3}}, nil, nil, nil)
	if res.SquadronsLaunched != 1 || res.FightersCarried != 21 {
		t.Fatalf("launched %d squadrons of %d carried, want 1 of 21", res.SquadronsLaunched, res.FightersCarried)
	}
	salvoDPS := 6 * 200 / 14.0
	near(t, "fighter DPS", res.FighterDPS, 120+salvoDPS, 1e-9)
	near(t, "total DPS", res.DPS, 120+salvoDPS, 1e-9)
	near(t, "salvo", res.FighterSalvo, 1200, 1e-9)
	if len(res.FighterLines) != 2 || res.FighterLines[0].Held != FighterSlotsFull || res.FighterLines[0].Launched != 6 ||
		res.FighterLines[1].Held != FighterNoSlots || res.FighterLines[1].Launched != 0 {
		t.Fatalf("launch report = %+v, want light 6 launched with the slots full, heavy held for want of slots", res.FighterLines)
	}

	res = Compute(f.snap, carrier, []ItemInput{{TypeID: fighter, Quantity: 6, Abilities: []string{FighterAbilityAttack}}}, nil, nil, nil)
	near(t, "attack only", res.FighterDPS, 120, 1e-9)
}

// A module loads only charges of a group it names and, where both
// carry a size, of its own size; an unsized charge in a named group
// (cap booster charges) loads.
func TestChargeFitsGroupAndSize(t *testing.T) {
	const largeGun, crystalL, crystalXL, capCharge, otherGroup = 1, 2, 3, 4, 5
	snap := &Snapshot{
		Attrs: map[int64]map[int64]float64{
			largeGun:   {604: 100, 128: 3},
			crystalL:   {128: 3},
			crystalXL:  {128: 4},
			capCharge:  {},
			otherGroup: {128: 3},
		},
		Groups: map[int64]int64{crystalL: 100, crystalXL: 100, capCharge: 100, otherGroup: 200},
	}
	for _, c := range []struct {
		charge int64
		want   bool
	}{{crystalL, true}, {crystalXL, false}, {capCharge, true}, {otherGroup, false}} {
		if got := ChargeFits(snap, largeGun, c.charge); got != c.want {
			t.Errorf("ChargeFits(large gun, %d) = %v, want %v", c.charge, got, c.want)
		}
	}
}

// Rolled abyssal modules keep separate entities per ItemID, apply their
// rolled base attributes instead of folding into the unmutated source
// type, and report their folded attributes in Result.ItemInstanceAttrs
// without overwriting the unmutated type's entry.
func TestAbyssalItemInstanceSimulation(t *testing.T) {
	const ship, plate, effArmor = 1001, 3002, 2837
	f := newFitFixture().
		attrs(ship, map[int64]float64{
			AttrLowSlots: 4, AttrPowerOutput: 100, AttrCPUOutput: 100,
			AttrArmorHP: 500,
		}).
		attrs(plate, map[int64]float64{
			AttrPower: 10, AttrCPU: 10, 1159: 200,
		}).
		flag(plate, EffectLoPower).
		effect(plate, effArmor, 4, Modifier{
			Domain: "shipID", Func: "ItemModifier",
			ModifiedAttr: AttrArmorHP, ModifyingAttr: 1159, Operation: opModAdd,
		})

	res := Compute(f.snap, ship, []ItemInput{
		{TypeID: plate, Quantity: 1},
		{TypeID: plate, Quantity: 1, ItemID: 90001, Attrs: map[int64]float64{AttrPower: 7, AttrCPU: 8, 1159: 310}},
		{TypeID: plate, Quantity: 1, ItemID: 90002, Attrs: map[int64]float64{AttrPower: 12, AttrCPU: 6, 1159: 150}},
	}, nil, nil, nil)

	near(t, "armor HP", res.ArmorHP, 500+200+310+150, 1e-6)
	near(t, "powergrid", res.PowergridUsed, 10+7+12, 1e-6)
	near(t, "cpu", res.CPUUsed, 10+8+6, 1e-6)
	near(t, "unmutated item attrs", res.ItemAttrs[plate][1159], 200, 1e-6)
	near(t, "abyssal 90001 armor bonus", res.ItemInstanceAttrs[90001][1159], 310, 1e-6)
	near(t, "abyssal 90002 armor bonus", res.ItemInstanceAttrs[90002][1159], 150, 1e-6)
}
