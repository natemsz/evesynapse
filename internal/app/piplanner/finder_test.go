package piplanner

import (
	"slices"
	"testing"

	"evesynapse/internal/piplan"
)

// TestFinderFindsWhereAProductCanBeMade walks a line of three systems. Alpha
// has every type but one that Coolant needs, Beta between them is low
// security, and Gamma has the one missing.
func TestFinderFindsWhereAProductCanBeMade(t *testing.T) {
	sys := func(id int64, name string, sec int, gates []int32, types ...string) finderSystem {
		s := finderSystem{ID: id, Name: name, RegionID: 10000002, Sec: sec, Gates: gates}
		for _, pt := range types {
			s.Planets[slices.Index(piplan.PlanetTypes, pt)] = 1
			s.Types |= maskOf(pt)
			s.Total++
		}
		return s
	}
	// Coolant is Electrolytes (Ionic Solutions: Gas, Storm) and Water
	// (Aqueous Liquids: Barren, Gas, Ice, Oceanic, Storm, Temperate).
	m := &finderMap{byName: map[string]int32{"alpha": 0, "beta": 1, "gamma": 2}, systems: []finderSystem{
		sys(1, "Alpha", 9, []int32{1}, "Ice", "Lava"),
		sys(2, "Beta", 3, []int32{0, 2}, "Lava"),
		sys(3, "Gamma", 8, []int32{1}, "Gas"),
	}}
	names := func(q finderQuery) []string {
		var out []string
		hits, _ := m.search(q)
		for _, h := range hits {
			out = append(out, m.systems[h.at].Name)
		}
		return out
	}
	q := finderQuery{Product: "Coolant", SecMin: -10, SecMax: 10}
	if got := names(q); !slices.Equal(got, []string{"Gamma"}) {
		t.Errorf("in one system: %v, want Gamma", got)
	}
	q.Apart = 2
	if got := names(q); !slices.Equal(got, []string{"Gamma", "Beta", "Alpha"}) {
		t.Errorf("up to 2 jumps apart: %v, want Gamma, Beta, Alpha", got)
	}
	// Beta's own planets fall out, the way through it stays.
	q.SecMin, q.Home, q.Jumps = 5, "alpha", 1
	if got := names(q); !slices.Equal(got, []string{"Alpha"}) {
		t.Errorf("near Alpha in high security: %v, want Alpha", got)
	}
	with := m.partners(q, finderHit{at: 0, apart: 2})
	if len(with) != 1 || with[0].Name != "Gamma" || with[0].Jumps != "2 jumps" {
		t.Errorf("Alpha's partners: %+v, want Gamma 2 jumps away", with)
	}
	if on := finderRecipes()["Broadcast Node"].on; on[maskOf("Gas")] || !on[255] {
		t.Error("a P4 product needs more than a Gas planet, and all eight types make every product")
	}
}
