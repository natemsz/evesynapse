package app

import (
	"context"
	"database/sql"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/esi"
)

type salesProbeTransport func(*http.Request) (*http.Response, error)

func (f salesProbeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestContractExitFromStatus403Bodies(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)

	acceptedErr := &esi.StatusError{
		Method: "GET",
		Path:   "/contracts/public/items/1/",
		Code:   http.StatusForbidden,
		Detail: "Contract accepted by player, requires authorization",
	}
	if got := contractExitFromStatus(acceptedErr, future, now); got != exitSold {
		t.Fatalf("403 accepted body = %v, want exitSold", got)
	}
	if got := saleProvenanceFromStatus(http.StatusForbidden); got != soldProvenanceESI403Accepted {
		t.Fatalf("403 provenance = %q, want %q", got, soldProvenanceESI403Accepted)
	}

	genericErr := &esi.StatusError{
		Method: "GET",
		Path:   "/contracts/public/items/2/",
		Code:   http.StatusForbidden,
		Detail: "Contract not public",
	}
	if got := contractExitFromStatus(genericErr, future, now); got != exitClosed {
		t.Fatalf("403 generic body = %v, want exitClosed", got)
	}

	noContentErr := &esi.StatusError{
		Method: "GET",
		Path:   "/contracts/public/items/3/",
		Code:   http.StatusNoContent,
	}
	if got := contractExitFromStatus(noContentErr, future, now); got != exitSold {
		t.Fatalf("204 before expiry = %v, want exitSold", got)
	}
	if got := saleProvenanceFromStatus(http.StatusNoContent); got != soldProvenanceESI204 {
		t.Fatalf("204 provenance = %q, want %q", got, soldProvenanceESI204)
	}
}

func TestPR905GentleCensoringAndCaps(t *testing.T) {
	// Half-life floor is 60 days.
	if abyssalAgeHalfLife != 60*24*time.Hour {
		t.Fatalf("abyssalAgeHalfLife = %v, want 60d", abyssalAgeHalfLife)
	}

	// Live CensFrac is 0 up to 7 days and capped at 0.35.
	if got := abyssalLiveCensFrac(7); got != 0 {
		t.Errorf("CensFrac(7d) = %v, want 0", got)
	}
	if got := abyssalLiveCensFrac(90); math.Abs(got-0.35) > 1e-9 {
		t.Errorf("CensFrac(90d) = %v, want 0.35 cap", got)
	}

	// Confirmed non-sales are censored: expired, relisted cheaper, confirmed 404.
	if !abyssalRowCensored(false, true, "expired", sql.NullInt64{}, false) {
		t.Error("expired non-sale should be censored")
	}
	if !abyssalRowCensored(false, true, "vanished", sql.NullInt64{Int64: 403, Valid: true}, true) {
		t.Error("relisted cheaper non-sale should be censored")
	}
	if !abyssalRowCensored(false, true, "vanished", sql.NullInt64{Int64: 404, Valid: true}, false) {
		t.Error("confirmed 404 deleted non-sale should be censored")
	}

	// Degraded generic 403s must NEVER be censored.
	if abyssalRowCensored(false, true, "vanished", sql.NullInt64{Int64: 403, Valid: true}, false) {
		t.Error("degraded generic 403 must never be censored")
	}
	// Confirmed sales are never censored.
	if abyssalRowCensored(true, true, "vanished", sql.NullInt64{Int64: 403, Valid: true}, false) {
		t.Error("confirmed sale must never be censored")
	}

	// Multi-item contracts are excluded from single-module final_price training.
	if !abyssalIsMultiItemContract(true, 2, 0, 0) {
		t.Error("2 abyssal lines should be multi-item")
	}
	if !abyssalIsMultiItemContract(true, 1, 1, 0) {
		t.Error("other_lines > 0 should be multi-item")
	}
	if abyssalIsMultiItemContract(true, 1, 0, 0) {
		t.Error("single module contract should not be multi-item")
	}
}

func TestProbeAbyssalSales403AcceptedProvenanceAndCanary(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	makeResp := func(code int, body string) *http.Response {
		h := make(http.Header)
		h.Set("Content-Type", "application/json")
		h.Set("X-ESI-Error-Limit-Remain", "98")
		h.Set("X-ESI-Error-Limit-Reset", "60")
		return &http.Response{
			StatusCode: code,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	tr := salesProbeTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/contracts/public/items/7001/"):
			return makeResp(http.StatusForbidden, `{"error":"Contract accepted by player, requires authorization"}`), nil
		case strings.HasSuffix(r.URL.Path, "/contracts/public/items/7002/"):
			return makeResp(http.StatusForbidden, `{"error":"Contract not public"}`), nil
		case strings.HasSuffix(r.URL.Path, "/contracts/public/items/7003/"):
			return makeResp(http.StatusNotFound, `{"error":"Contract not found"}`), nil
		default:
			return makeResp(http.StatusOK, `[]`), nil
		}
	})

	app, _, q := buildCorpTestApp(t, tr)

	seedSighting := func(itemID, contractID int64, price float64, departAt time.Time) {
		t.Helper()
		_, err := app.db.ExecContext(ctx, `
			INSERT INTO abyssal_sightings (
				item_id, contract_id, contract_type, price, region_id, location_id,
				first_seen_at, last_seen_at, departed_at, depart_kind,
				abyssal_lines, wanted_lines, other_lines
			) VALUES ($1, $2, 'item_exchange', $3, 10000002, 60003760, $4, $5, $6, 'vanished', 1, 0, 0)`,
			itemID, contractID, price, departAt.Add(-2*time.Hour), departAt.Add(-time.Minute), departAt)
		if err != nil {
			t.Fatalf("seed sighting %d: %v", contractID, err)
		}
	}

	d1 := now.Add(-30 * time.Minute)
	d2 := now.Add(-45 * time.Minute)
	d3 := now.Add(-60 * time.Minute)
	seedSighting(90001, 7001, 250e6, d1)
	seedSighting(90002, 7002, 180e6, d2)
	seedSighting(90003, 7003, 120e6, d3)

	stored, limited := app.probeAbyssalSales(ctx, &fetchBudget{left: 10})
	if limited || stored != 3 {
		t.Fatalf("probeAbyssalSales = (%d, %v), want (3, false)", stored, limited)
	}

	// Verify 7001 stamped sold_at=departed_at, final_price=250e6,
	// provenance=esi_403_accepted, status=403.
	var soldAt sql.NullTime
	var finalPrice sql.NullFloat64
	var prov sql.NullString
	var status sql.NullInt64
	err := app.db.QueryRowContext(ctx, `
		SELECT sold_at, final_price, sold_provenance, sale_probe_status
		FROM abyssal_sightings WHERE contract_id = 7001`).Scan(&soldAt, &finalPrice, &prov, &status)
	if err != nil {
		t.Fatalf("query 7001: %v", err)
	}
	if !soldAt.Valid || !soldAt.Time.Equal(d1) {
		t.Errorf("7001 sold_at = %v, want %v", soldAt, d1)
	}
	if !finalPrice.Valid || finalPrice.Float64 != 250e6 {
		t.Errorf("7001 final_price = %v, want 250e6", finalPrice)
	}
	if !prov.Valid || prov.String != soldProvenanceESI403Accepted {
		t.Errorf("7001 provenance = %v, want %q", prov, soldProvenanceESI403Accepted)
	}
	if !status.Valid || status.Int64 != 403 {
		t.Errorf("7001 status = %v, want 403", status)
	}

	// Verify canary counts: 1 accepted_403 out of 2 total_403, plus 1 probed_404.
	canary, err := q.GetAbyssalSaleProbeCanary(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("GetAbyssalSaleProbeCanary: %v", err)
	}
	if canary.Accepted403 != 1 || canary.Total403 != 2 || canary.Probed404 != 1 {
		t.Errorf("canary = %+v, want Accepted403=1 Total403=2 Probed404=1", canary)
	}

	// Verify label counts query.
	labels, err := q.GetAbyssalLabelCounts(ctx)
	if err != nil {
		t.Fatalf("GetAbyssalLabelCounts: %v", err)
	}
	if labels.SoldEsi403Accepted != 1 || labels.Deleted404 != 1 || labels.VanishedUnknown != 1 {
		t.Errorf("labels = %+v, want SoldEsi403Accepted=1 Deleted404=1 VanishedUnknown=1", labels)
	}
}
