package fitview

import (
	"testing"

	"evesynapse/internal/fit"
)

// TestBuildFitStatsEHPTileFormatsLargeValuesInMillions verifies that
// subcap EHP values render as full comma-separated integers on the
// glance tile, while million-scale values (capitals and structures)
// render in compact millions while preserving the full EHPOmni figure.
func TestBuildFitStatsEHPTileFormatsLargeValuesInMillions(t *testing.T) {
	cases := []struct {
		name     string
		ehp      float64
		wantTile string
		wantOmni string
	}{
		{name: "subcap", ehp: 84200, wantTile: "84,200", wantOmni: "84,200"},
		{name: "battleship", ehp: 425000, wantTile: "425,000", wantOmni: "425,000"},
		{name: "capital", ehp: 4860000, wantTile: "4.9M", wantOmni: "4,860,000"},
		{name: "structure", ehp: 58500000, wantTile: "58.5M", wantOmni: "58,500,000"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := &fit.Result{
				EHP: fit.EHPProfile{Omni: tc.ehp},
			}
			st := FitBuildStats(res)
			if st.EHPTile != tc.wantTile {
				t.Errorf("EHPTile = %q, want %q", st.EHPTile, tc.wantTile)
			}
			if st.EHPOmni != tc.wantOmni {
				t.Errorf("EHPOmni = %q, want %q", st.EHPOmni, tc.wantOmni)
			}
		})
	}
}

// TestBuildFitStatsCapChipFormatsOverAnHourCompactly verifies that an
// unstable capacitor lasting beyond the simulation horizon renders as
// ">1hr" on the glance tile while keeping full wording in CapState.
func TestBuildFitStatsCapChipFormatsOverAnHourCompactly(t *testing.T) {
	res := &fit.Result{
		CapacitorStable:        false,
		CapacitorDepletionSecs: 0,
	}
	st := FitBuildStats(res)
	if st.CapChip != ">1hr" {
		t.Errorf("CapChip = %q, want %q", st.CapChip, ">1hr")
	}
	if st.CapState != "Runs out in over an hour" {
		t.Errorf("CapState = %q, want %q", st.CapState, "Runs out in over an hour")
	}
}
