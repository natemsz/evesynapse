package contracts

import (
	"fmt"
	"math"
	"strings"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// Confidence thresholds for abyssal estimates, based on holdout median
// error (%) and confirmed sales in the holdout test (abyssal_family_fit):
//   - Very high: median error <= 15% and >= 50 holdout confirmed sales
//   - High:      median error <= 25% and >= 20 holdout confirmed sales
//   - Medium:    median error <= 45% and >= 10 holdout confirmed sales
//   - Low:       worse error, fewer than 10 holdout confirmed sales, or no holdout test yet
const (
	abyssalConfVeryHighMaxErrPct = 15
	abyssalConfVeryHighMinSales  = 50
	abyssalConfHighMaxErrPct     = 25
	abyssalConfHighMinSales      = 20
	abyssalConfMediumMaxErrPct   = 45
	abyssalConfMediumMinSales    = 10

	// Minimum holdout confirmed sales required to report sales-only
	// headline median error and sales-only directional bias.
	abyssalHeadlineSalesMin = 10
	abyssalBiasSalesMin     = 5
	abyssalBiasNeutralPct   = 3.0
)

// abyssalModelStats holds the canonical confidence, bias, median error,
// training data, timestamps, and holdout tooltip formatted from one
// stored abyssal_family_fit row. Rendered identically in the marketplace
// inspector and on the item page.
type abyssalModelStats struct {
	ConfidenceWord string // "Very high", "High", "Medium", "Low"
	ConfidenceTier string // "very-high", "high", "medium", "low"
	ConfidenceLine string // e.g. "Medium, typically within 33%"
	HoldoutTooltip string // plain-English holdout detail, tooltip only
	BiasText       string // e.g. "Tends to price about 8% high"
	ErrorText      string // e.g. "±33% (about 63M ISK at this estimate) on confirmed sales"
	TrainingText   string // e.g. "2,271 clean listings in this family (134 confirmed sales)"
	TrainedText    string // e.g. "Model trained 2h ago"
	ScoredText     string // e.g. "Item scored 4h ago"
}

// abyssalConfidenceLevel maps holdout median error (%) and confirmed
// sales count in the holdout to a plain-English confidence word and CSS tier.
func abyssalConfidenceLevel(errPct int, holdoutSales int, hasErr bool) (word, tier string) {
	if !hasErr {
		return "Low", "low"
	}
	switch {
	case errPct <= abyssalConfVeryHighMaxErrPct && holdoutSales >= abyssalConfVeryHighMinSales:
		return "Very high", "very-high"
	case errPct <= abyssalConfHighMaxErrPct && holdoutSales >= abyssalConfHighMinSales:
		return "High", "high"
	case errPct <= abyssalConfMediumMaxErrPct && holdoutSales >= abyssalConfMediumMinSales:
		return "Medium", "medium"
	default:
		return "Low", "low"
	}
}

// abyssalBiasLabel words the signed median log error (actual over prediction)
// on confirmed sales in the holdout. Negative biasLog means prediction > actual
// (the model tends to price high); positive biasLog means prediction < actual
// (the model tends to price low).
func abyssalBiasLabel(biasLog float64, holdoutSales int, hasBias bool) string {
	if !hasBias || holdoutSales < abyssalBiasSalesMin {
		return "Not enough confirmed sales to measure bias yet"
	}
	// pred / actual - 1 = exp(-log(actual / pred)) - 1.
	pct := (math.Exp(-biasLog) - 1) * 100
	if math.Abs(pct) < abyssalBiasNeutralPct {
		return "No strong bias either way"
	}
	if pct > 0 {
		return fmt.Sprintf("Tends to price about %d%% high", int(math.Round(pct)))
	}
	return fmt.Sprintf("Tends to price about %d%% low", int(math.Round(-pct)))
}

// buildAbyssalModelStats formats the stored family fit record and item
// metadata into the canonical model stats block. Nothing is modeled at
// render time; all figures come directly from abyssal_family_fit.
func buildAbyssalModelStats(fit db.AbyssalFamilyFit, estValue float64, hasEst bool, trainedAge, scoredAge string, refreshQueued, perType bool) *abyssalModelStats {
	scope := "in this family"
	if perType {
		scope = "of this kind"
	}
	// Pick headline median absolute log error: prefer confirmed sales when
	// holdout sales count supports it; otherwise fall back to the active
	// method's mixed holdout error and label it honestly.
	var (
		mae        float64
		hasMAE     bool
		basisLabel = "listed and sold prices"
		priceNoun  = "listed or sold price"
	)
	if int(fit.HoldoutSalesN) >= abyssalHeadlineSalesMin && fit.MaeSales.Valid {
		mae = fit.MaeSales.Float64
		hasMAE = true
		basisLabel = "confirmed sales"
		priceNoun = "sale price"
	} else if fit.UseModel && fit.MaeModel.Valid {
		mae = fit.MaeModel.Float64
		hasMAE = true
	} else if fit.MaeLadder.Valid {
		mae = fit.MaeLadder.Float64
		hasMAE = true
	}

	errPct := 0
	if hasMAE {
		errPct = int(math.Round((math.Exp(mae) - 1) * 100))
	}

	word, tier := abyssalConfidenceLevel(errPct, int(fit.HoldoutSalesN), hasMAE)
	confLine := word + ", not yet measured"
	if hasMAE {
		confLine = fmt.Sprintf("%s, typically within %d%%", word, errPct)
	}

	var tip string
	if fit.HoldoutN > 0 && hasMAE {
		tip = fmt.Sprintf("Checked on the newest %s listings %s, which the model had not seen when it priced them. %s of those %s were confirmed sales. Estimates were typically within %d%% of the %s.",
			esi.FormatInt(fit.HoldoutN),
			scope,
			esi.FormatInt(int64(fit.HoldoutSalesN)),
			esi.FormatInt(fit.HoldoutN),
			errPct,
			priceNoun,
		)
	} else {
		tip = fmt.Sprintf("Too few listings %s to hold back a test set yet. The estimate rests on the ordinary module ladder until more clean listings and confirmed sales arrive.", scope)
	}

	errText := "Not yet measured"
	if hasMAE {
		if hasEst && estValue > 0 {
			iskErr := strings.TrimSuffix(formatShortISK(estValue*(math.Exp(mae)-1)), " ISK")
			errText = fmt.Sprintf("±%d%% (about %s ISK at this estimate) on %s", errPct, iskErr, basisLabel)
		} else {
			errText = fmt.Sprintf("±%d%% on %s", errPct, basisLabel)
		}
	}

	var trainText string
	if fit.SalesN > 0 {
		trainText = fmt.Sprintf("%s clean listings %s (%s confirmed sales)",
			esi.FormatInt(fit.Comps), scope, esi.FormatInt(fit.SalesN))
	} else {
		trainText = fmt.Sprintf("%s clean listings %s (no confirmed sales yet)",
			esi.FormatInt(fit.Comps), scope)
	}

	scoredText := ""
	if scoredAge != "" {
		scoredText = "Item scored " + scoredAge
		if refreshQueued {
			scoredText += " (refresh queued)"
		}
	}
	trainedText := ""
	if trainedAge != "" {
		trainedText = "Model trained " + trainedAge
	}

	return &abyssalModelStats{
		ConfidenceWord: word,
		ConfidenceTier: tier,
		ConfidenceLine: confLine,
		HoldoutTooltip: tip,
		BiasText:       abyssalBiasLabel(fit.BiasSales.Float64, int(fit.HoldoutSalesN), fit.BiasSales.Valid),
		ErrorText:      errText,
		TrainingText:   trainText,
		TrainedText:    trainedText,
		ScoredText:     scoredText,
	}
}
