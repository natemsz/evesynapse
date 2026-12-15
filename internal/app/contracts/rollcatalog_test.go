package contracts

import "testing"

func TestAbyssalCategoryForMutated(t *testing.T) {
	cases := []struct {
		name, sdeFam string
		slug, label  string
		group, size  string
		mapped       bool
	}{
		{"Abyssal Warp Scrambler", "warp_scrambler", "warp_scrambler", "Warp Scrambler", "Electronic Warfare", "", true},
		{"Heavy Abyssal Warp Scrambler", "warp_scrambler", "heavy_warp_scrambler", "Heavy Warp Scrambler", "Electronic Warfare", "", true},
		{"Abyssal Warp Disruptor", "warp_scrambler", "warp_disruptor", "Warp Disruptor", "Electronic Warfare", "", true},
		{"Heavy Abyssal Warp Disruptor", "warp_scrambler", "heavy_warp_disruptor", "Heavy Warp Disruptor", "Electronic Warfare", "", true},
		{"100MN Abyssal Afterburner", "propulsion_module", "afterburner", "Afterburner", "Propulsion", "100MN", true},
		{"50MN Abyssal Microwarpdrive", "propulsion_module", "microwarpdrive", "Microwarpdrive", "Propulsion", "50MN", true},
		{"Abyssal Damage Control", "damage_control", "damage_control", "Damage Control", "Miscellaneous", "Regular", true},
		{"Abyssal Assault Damage Control", "damage_control", "damage_control", "Damage Control", "Miscellaneous", "Assault", true},
		{"Large Abyssal EMP Smartbomb", "smart_bomb", "emp_smartbomb", "EMP Smartbombs", "Miscellaneous", "Large", true},
		{"Large Abyssal Ancillary Shield Booster", "ancillary_shield_booster", "ancillary_shield_booster", "Ancillary Shield Booster", "Shield", "Large", true},
		{"Capital Abyssal Remote Armor Repairer", "remote_armor_repairer", "remote_armor_repairer", "Remote Armor Repairer", "Armor", "Capital", true},
		{"Sentry Mutated Drone", "combat_drone", "drones", "Drones", "Miscellaneous", "Sentry", true},
		{"Mutated 'Excavator' Mining Drone", "mining_drone", "excavator_mining_drone", "'Excavator' Mining Drone", "Mining Drones", "", true},
		{"Abyssal Test Damage", "test_damage_thing", "test_damage_thing", "Test Damage Thing", "", "", false},
	}
	for _, tc := range cases {
		got := abyssalCategoryForMutated(tc.name, tc.sdeFam)
		if got.Slug != tc.slug || got.Label != tc.label || got.Group != tc.group || got.Size != tc.size || got.Mapped != tc.mapped {
			t.Errorf("abyssalCategoryForMutated(%q, %q) = %+v, want slug=%q label=%q group=%q size=%q mapped=%v",
				tc.name, tc.sdeFam, got, tc.slug, tc.label, tc.group, tc.size, tc.mapped)
		}
	}
}

func TestBuildRollTicks(t *testing.T) {
	ticks := buildRollTicks(6375, 18750, "m")
	if len(ticks) != 5 {
		t.Fatalf("len(ticks) = %d, want 5", len(ticks))
	}
	if ticks[0].Label != "6,375 m" || ticks[0].Tone != "bad" {
		t.Errorf("ticks[0] = %+v, want 6,375 m bad", ticks[0])
	}
	if ticks[4].Label != "18,750 m" || ticks[4].Tone != "good" {
		t.Errorf("ticks[4] = %+v, want 18,750 m good", ticks[4])
	}
	if ticks[2].Pct != 50 || ticks[2].Tone != "" {
		t.Errorf("ticks[2] = %+v, want pct=50 neutral", ticks[2])
	}
}

func TestIsMarketBookTier(t *testing.T) {
	for _, nonMarket := range []string{"", "unpriced", "abyssal", "copy_median", "copy_runs_estimate", "research_median", "blueprint_formula", "build_cost", "estimate"} {
		if isMarketBookTier(nonMarket) {
			t.Errorf("isMarketBookTier(%q) = true, want false", nonMarket)
		}
	}
	for _, market := range []string{"worth", "fill_sell", "fill_buy", "buy_depth", "sell_depth", "typical", "fallback"} {
		if !isMarketBookTier(market) {
			t.Errorf("isMarketBookTier(%q) = false, want true", market)
		}
	}
}
