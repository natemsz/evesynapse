package buildplanner

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// TestPlanBlueprintGroups: each researchable blueprint is listed once
// under what it makes, the product's own first, formulas left out, and a
// group holding a set figure opens.
func TestPlanBlueprintGroups(t *testing.T) {
	part := func(id int64, reaction bool, kids ...*buildplan.Node) *buildplan.Node {
		return &buildplan.Node{TypeID: id, Children: kids,
			Blueprint: &buildplan.Blueprint{BlueprintTypeID: id + 1000, Reaction: reaction}}
	}
	root := part(1, false, part(3, false), part(2, false, part(3, false), part(4, true)))
	own := buildplan.OwnedBlueprint{ME: 9, TE: 18}
	in := buildplan.Input{Owned: map[int64]buildplan.OwnedBlueprint{1001: own}, MEOverride: map[int64]int{1002: 8}}
	groups := map[int64]string{1: "Hull", 2: "Component", 3: "Fuel Block", 4: "Composite"}
	got, anyOwned := planBlueprintGroups(root, groups, in, planFixtureName)
	want := []planBlueprintGroup{
		{Open: true, Rows: []planBlueprint{{ID: 1001, Product: "Type 1", Owned: true, Own: own}}},
		{Open: true, Name: "Component", Rows: []planBlueprint{{ID: 1002, Product: "Type 2"}}},
		{Open: true, Name: "Fuel Block", Rows: []planBlueprint{{ID: 1003, Product: "Type 3"}}},
	}
	if !reflect.DeepEqual(got, want) || !anyOwned {
		t.Errorf("groups = %+v, any owned %v, want %+v, true", got, anyOwned, want)
	}
}

// TestDefaultJudgeParam: fresh plans scope to the acting
// character, falling back to the first character when the
// session names none of the account's own, and to the All V
// stand-in when there are no characters (an anonymous visitor).
func TestDefaultJudgeParam(t *testing.T) {
	chars := []db.Character{{CharacterID: 1}, {CharacterID: 2}}
	if got := defaultJudgeParam(chars, 2); got != "char:2" {
		t.Errorf("acting = %q, want char:2", got)
	}
	if got := defaultJudgeParam(chars, 9); got != "char:1" {
		t.Errorf("stale session = %q, want char:1", got)
	}
	if got := defaultJudgeParam(nil, 9); got != judgeAllV {
		t.Errorf("no characters = %q, want the All V stand-in", got)
	}
}

// An empty preset (stock covers everything) must marshal its lists as [], never null,
// the client dereferences both on first load, and a null shopping
// list is what blanked capital plans until a preset was clicked.
func TestPlannerEmptyPresetMarshalsLists(t *testing.T) {
	r := &planRollup{preset: planPresetOptimized, shop: make(map[int64]int64)}
	r.tot.Complete = true
	r.tot.FeesKnown = true
	root := &buildplan.Node{TypeID: 999, ProducedQty: 1}
	planFinishPreset(r, root, map[int64]esi.MarketPrice{}, nil, planSlotCount{Mfg: 1, Rx: 1},
		func(int64) string { return "X" },
		func(int64) (float64, bool) { return 0, false })
	raw, err := json.Marshal(r.tot)
	if err != nil {
		t.Fatalf("marshal totals: %v", err)
	}
	for _, want := range []string{`"shopping":[]`, `"jobs":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("empty preset marshaled %s missing %s (null lists break first load)", raw, want)
		}
	}
}
