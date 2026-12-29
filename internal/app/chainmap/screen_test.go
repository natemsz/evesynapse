package chainmap

import (
	"testing"

	db "evesynapse/internal/db/sqlc"
)

func TestScreenPriceWarningUsesUnitPrice(t *testing.T) {
	row := db.ScreenIndustryRow{RProductQty: 12, RGross: 12 * 215000, RSaleMark: 215000}
	if note, risk := saleWarning(row, "ask"); note != "" || risk != "" {
		t.Fatal("ordinary batch price flagged", note, risk)
	}
	row.RGross = 12 * 4100000
	if note, risk := saleWarning(row, "ask"); note == "" || risk != "Ask 19.1× estimated value" {
		t.Fatal("outlying sell order missing its warning", note, risk)
	}
	if note, risk := saleWarning(row, "bid"); note != "" || risk != "" {
		t.Fatal("instant sale flagged as a sell order", note, risk)
	}
}
