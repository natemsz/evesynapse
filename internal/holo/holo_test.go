package holo

import (
	"strings"
	"testing"
)

// TestBakeIsWhole pins the embedded bake: a hull or subsystem whose
// mesh or still is missing would leave a blank ring with no error, a T3
// with all four subsystems fitted must be drawn from four parts, and a
// tactical destroyer must have a shape for each mode.
func TestBakeIsWhole(t *testing.T) {
	idx := loadIndex()
	if len(idx.Ships) < 300 {
		t.Fatalf("index has %d ships, want the whole bake", len(idx.Ships))
	}
	for name, h := range idx.Hulls {
		files := []string{"data/m/" + h.Mesh, "data/s/" + h.Still}
		if h.Rig != "" {
			files = append(files, "data/r/"+h.Rig)
		}
		for _, p := range h.Poses {
			files = append(files, "data/s/"+p.Still)
		}
		for _, f := range files {
			if _, err := data.Open(f); err != nil {
				t.Errorf("hull %s: %v", name, err)
			}
		}
	}
	for _, sub := range idx.Subsystems {
		if idx.Hulls[sub.Hull] == nil {
			t.Errorf("subsystem part %s is not in the bake", sub.Hull)
		}
	}
	// Loki: core, defensive, offensive and propulsion, one of each.
	v := For(29990, 45632, 45595, 45609, 45620)
	if v == nil || len(v.Parts) != 4 {
		t.Fatalf("Loki with four subsystems: %+v, want four parts", v)
	}
	for _, p := range v.Parts {
		if !strings.HasPrefix(p.Mesh, MeshPath) || !strings.HasPrefix(p.Still, StillPath) {
			t.Errorf("part %+v: want mesh and still URLs", p)
		}
	}
	// Jackdaw: a shape per mode, Defense when none is given.
	defense, sharpshooter := For(34828), For(34828, 35678)
	if defense == nil || defense.Rig == "" || defense.Pose != 0 || sharpshooter.Pose != 1 ||
		defense.Parts[0].Still == sharpshooter.Parts[0].Still {
		t.Errorf("Jackdaw: %+v in Defense, %+v in Sharpshooter, want a rig and a shape each", defense, sharpshooter)
	}
}
