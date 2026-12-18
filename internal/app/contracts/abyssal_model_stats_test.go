package contracts

import (
	"database/sql"
	"math"
	"strings"
	"testing"

	db "evesynapse/internal/db/sqlc"
)

func TestAbyssalConfidenceThresholds(t *testing.T) {
	cases := []struct {
		name         string
		errPct       int
		holdoutSales int
		hasErr       bool
		wantWord     string
		wantTier     string
	}{
		{"unmeasured", 10, 100, false, "Low", "low"},
		{"very_high", 15, 50, true, "Very high", "very-high"},
		{"very_high_drops_on_sales", 12, 49, true, "High", "high"},
		{"high", 25, 20, true, "High", "high"},
		{"high_drops_on_err", 26, 30, true, "Medium", "medium"},
		{"medium_example_33pct_134sales", 33, 134, true, "Medium", "medium"},
		{"low_thin_example_138pct_6sales", 138, 6, true, "Low", "low"},
		{"low_good_err_too_few_sales", 18, 9, true, "Low", "low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			word, tier := abyssalConfidenceLevel(tc.errPct, tc.holdoutSales, tc.hasErr)
			if word != tc.wantWord || tier != tc.wantTier {
				t.Fatalf("abyssalConfidenceLevel(%d, %d, %v) = (%q, %q), want (%q, %q)",
					tc.errPct, tc.holdoutSales, tc.hasErr, word, tier, tc.wantWord, tc.wantTier)
			}
		})
	}
}

func TestAbyssalBiasDirectionFlips(t *testing.T) {
	highLog := math.Log(100.0 / 108.0)
	gotHigh := abyssalBiasLabel(highLog, 20, true)
	if !strings.Contains(gotHigh, "8% high") {
		t.Fatalf("negative biasLog (pred > actual) = %q, want '8%% high'", gotHigh)
	}

	lowLog := -highLog
	gotLow := abyssalBiasLabel(lowLog, 20, true)
	if !strings.Contains(gotLow, "low") {
		t.Fatalf("positive biasLog (pred < actual) = %q, want 'low'", gotLow)
	}

	neutral := abyssalBiasLabel(0.01, 20, true)
	if neutral != "No strong bias either way" {
		t.Fatalf("small biasLog = %q, want 'No strong bias either way'", neutral)
	}

	thin := abyssalBiasLabel(highLog, 4, true)
	if !strings.Contains(thin, "Not enough confirmed sales") {
		t.Fatalf("thin sales bias = %q, want insufficient sales message", thin)
	}
}

func TestBuildAbyssalModelStatsExamples(t *testing.T) {
	well := buildAbyssalModelStats(db.AbyssalFamilyFit{
		Family:        "stasis_web",
		Comps:         2271,
		SalesN:        520,
		HoldoutN:      452,
		HoldoutSalesN: 134,
		UseModel:      true,
		MaeSales:      sql.NullFloat64{Float64: math.Log(1.33), Valid: true},
		BiasSales:     sql.NullFloat64{Float64: math.Log(1.0 / 1.08), Valid: true},
	}, 200_000_000, true, "2h ago", "4h ago", false, false)

	if well.ConfidenceLine != "Medium, typically within 33%" {
		t.Fatalf("well ConfidenceLine = %q", well.ConfidenceLine)
	}
	if !strings.Contains(well.HoldoutTooltip, "newest 452 listings") ||
		!strings.Contains(well.HoldoutTooltip, "134 of those 452 were confirmed sales") ||
		strings.Contains(well.HoldoutTooltip, "priced without them") {
		t.Fatalf("well HoldoutTooltip = %q", well.HoldoutTooltip)
	}
	if !strings.Contains(well.BiasText, "8% high") {
		t.Fatalf("well BiasText = %q", well.BiasText)
	}
	if !strings.Contains(well.ErrorText, "±33%") || !strings.Contains(well.ErrorText, "confirmed sales") {
		t.Fatalf("well ErrorText = %q", well.ErrorText)
	}
	if well.TrainedText != "Model trained 2h ago" || well.ScoredText != "Item scored 4h ago" {
		t.Fatalf("timestamps = %q / %q", well.TrainedText, well.ScoredText)
	}

	thin := buildAbyssalModelStats(db.AbyssalFamilyFit{
		Family:        "thin_family",
		Comps:         111,
		SalesN:        12,
		HoldoutN:      22,
		HoldoutSalesN: 6,
		UseModel:      true,
		MaeModel:      sql.NullFloat64{Float64: math.Log(2.38), Valid: true},
		BiasSales:     sql.NullFloat64{Float64: math.Log(1.12), Valid: true},
	}, 100_000_000, true, "5h ago", "1h ago", true, false)

	if thin.ConfidenceLine != "Low, typically within 138%" {
		t.Fatalf("thin ConfidenceLine = %q", thin.ConfidenceLine)
	}
	if !strings.Contains(thin.HoldoutTooltip, "newest 22 listings") ||
		!strings.Contains(thin.HoldoutTooltip, "6 of those 22 were confirmed sales") {
		t.Fatalf("thin HoldoutTooltip = %q", thin.HoldoutTooltip)
	}
	if !strings.Contains(thin.ErrorText, "listed and sold prices") {
		t.Fatalf("thin ErrorText should disclose mixed basis: %q", thin.ErrorText)
	}
	if !strings.Contains(thin.ScoredText, "refresh queued") {
		t.Fatalf("thin ScoredText should mention refresh queued: %q", thin.ScoredText)
	}
}
