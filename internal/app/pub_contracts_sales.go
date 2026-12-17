package app

// ---------------------------------------------------------------------------
// Confirmed sales from the public route. ESI's public contract
// items route (/contracts/public/items/{id}/) answers a contract
// that has left the market in several ways:
//   - 200: still listed after all (clears false departure).
//   - 204 before expiry: accepted (provenance: esi_204).
//   - 403 with body "Contract accepted by player, requires authorization":
//     accepted (provenance: esi_403_accepted), present for roughly the
//     first week after departure before degrading to generic 403.
//   - 403 with generic body ("Contract not public"): final, no sale
//     evidence either way.
//   - 404 (or 204 at/after expiry): deleted or expired, no sale.
//
// Each final answer's status and provenance are stored with the probe
// so the canary ratio (esi_403_accepted / total 403s) flags any future
// CCP rewording of the 403 error body immediately.
// ---------------------------------------------------------------------------

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	// esiContractAcceptedDetail is the exact ESI 403 JSON "error" text
	// returned for an accepted public item exchange contract during the
	// first ~7 days after departure (verified 2026-12-16).
	esiContractAcceptedDetail = "Contract accepted by player, requires authorization"

	soldProvenanceESI204         = "esi_204"
	soldProvenanceESI403Accepted = "esi_403_accepted"
	soldProvenanceAuctionBid     = "auction_bid"

	abyssalSaleCanaryWindow  = 24 * time.Hour
	abyssalSaleCanaryMin403s = 20
)

// contractExit is what the public items route says about a
// contract that left the public list.
type contractExit int

const (
	exitUnknown contractExit = iota // transient answer: ask again later
	exitLive                        // 200: still listed after all
	exitSold                        // 204 before expiry, or 403 accepted body
	exitGone                        // 404, or 204 at or after expiry: no sale to read
	exitClosed                      // generic 403 "not public": final, says nothing about a sale
)

// isESIContractAcceptedError reports whether err is an ESI 403 whose
// error body explicitly states the contract was accepted by a player.
func isESIContractAcceptedError(err error) bool {
	se, ok := errors.AsType[*esi.StatusError](err)
	if !ok || se.Code != http.StatusForbidden {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(se.Detail), esiContractAcceptedDetail)
}

// saleProvenanceFromStatus maps a confirmed sale HTTP status to its
// recorded provenance label.
func saleProvenanceFromStatus(status int64) string {
	if status == http.StatusForbidden {
		return soldProvenanceESI403Accepted
	}
	return soldProvenanceESI204
}

// contractExitFromStatus classifies one items-route answer for a
// contract that expires at expiresAt, asked at now. err is the
// fetch's error (nil on 200).
func contractExitFromStatus(err error, expiresAt, now time.Time) contractExit {
	if err == nil {
		return exitLive
	}
	code, ok := esi.StatusCode(err)
	switch {
	case !ok:
		return exitUnknown
	case code == http.StatusNoContent:
		if !expiresAt.IsZero() && !now.Before(expiresAt) {
			return exitGone // expiry explains the 204
		}
		return exitSold
	case code == http.StatusNotFound:
		return exitGone
	case code == http.StatusForbidden:
		if isESIContractAcceptedError(err) {
			return exitSold
		}
		return exitClosed
	}
	return exitUnknown
}

// probeContractExit asks the items route about one contract, and
// reports the status ESI answered with (200 for a listing) for the
// record. The error is ESI's error limit only: callers stop their
// pass on it.
func (app *Application) probeContractExit(ctx context.Context, contractID int64, expiresAt, now time.Time) (exit contractExit, status int64, err error) {
	_, _, ferr := app.esi.FetchRaw(ctx, "", fmt.Sprintf("/contracts/public/items/%d/", contractID))
	if errors.Is(ferr, esi.ErrErrorLimit) {
		return exitUnknown, 0, ferr
	}
	status = http.StatusOK
	if code, ok := esi.StatusCode(ferr); ok {
		status = int64(code)
	}
	return contractExitFromStatus(ferr, expiresAt, now), status, nil
}

const (
	// abyssalSaleProbesPerCycle bounds sale probes in one pass.
	// A deleted or 403 contract costs error budget, so the probe
	// keeps the existing per-cycle cap with zero added call volume.
	abyssalSaleProbesPerCycle = 40
	// abyssalSaleProbeWindow: departed contracts older than this
	// are not probed by the live worker.
	abyssalSaleProbeWindow = 12 * time.Hour
)

// probeAbyssalSales asks each abyssal exchange listing that left
// the market before its expiry what happened to it, once. A sale
// (204 before expiry or 403 accepted body) stamps sold_at with
// departed_at, records final_price, and records provenance; any
// other definite answer stamps only the probe. Transient answers
// leave it for the next pass.
func (app *Application) probeAbyssalSales(ctx context.Context, allowance *fetchBudget) (stored int, limited bool) {
	now := time.Now().UTC()
	due, err := app.queries.ListAbyssalSaleProbes(ctx, db.ListAbyssalSaleProbesParams{
		Since: now.Add(-abyssalSaleProbeWindow), MaxRows: abyssalSaleProbesPerCycle,
	})
	if err != nil {
		logging.Errorf("worker: abyssal sales: due list: %v", err)
		return 0, false
	}
	sold, sold403, generic403 := 0, 0, 0
	for _, d := range due {
		if app.esi.ErrorBudgetLow() || !allowance.Take() {
			break
		}
		// The departure stamp already ruled expiry out
		// ("vanished" means it left before date_expired).
		exit, status, err := app.probeContractExit(ctx, d.ContractID, time.Time{}, now)
		if err != nil {
			return stored, true
		}
		switch exit {
		case exitSold:
			prov := saleProvenanceFromStatus(status)
			if err := app.queries.MarkAbyssalSightingsSold(ctx, db.MarkAbyssalSightingsSoldParams{
				SoldAt:     d.DepartedAt,
				ProbedAt:   now,
				Status:     status,
				Provenance: prov,
				ContractID: d.ContractID,
			}); err != nil {
				logging.Errorf("worker: abyssal sales: mark %d sold (%s): %v", d.ContractID, prov, err)
				continue
			}
			sold++
			if prov == soldProvenanceESI403Accepted {
				sold403++
			}
		case exitLive:
			if err := app.queries.TouchAbyssalSightingLive(ctx, db.TouchAbyssalSightingLiveParams{
				SeenAt: now, ContractID: d.ContractID,
			}); err != nil {
				logging.Errorf("worker: abyssal sales: touch live %d: %v", d.ContractID, err)
				continue
			}
		case exitGone, exitClosed:
			if err := app.queries.MarkAbyssalSaleProbed(ctx, db.MarkAbyssalSaleProbedParams{
				ProbedAt: now, Status: status, ContractID: d.ContractID,
			}); err != nil {
				logging.Errorf("worker: abyssal sales: mark %d probed: %v", d.ContractID, err)
				continue
			}
			if status == http.StatusForbidden {
				generic403++
			}
		default:
			continue
		}
		stored++
	}
	if stored > 0 {
		logging.Infof("worker: abyssal sales: %d departures asked, %d confirmed sold (%d via 403 accepted, %d generic 403)",
			stored, sold, sold403, generic403)
		if sold403 > 0 || generic403 > 0 {
			app.logAbyssalSaleCanary(ctx, now)
		}
	}
	return stored, false
}

// logAbyssalSaleCanary checks the 24-hour ratio of esi_403_accepted over
// total 403 probes so a CCP rewording of the error body is surfaced
// immediately in logs.
func (app *Application) logAbyssalSaleCanary(ctx context.Context, now time.Time) {
	c, err := app.queries.GetAbyssalSaleProbeCanary(ctx, now.Add(-abyssalSaleCanaryWindow))
	if err != nil || c.Total403 == 0 {
		return
	}
	ratio := float64(c.Accepted403) / float64(c.Total403)
	if c.Total403 >= abyssalSaleCanaryMin403s && c.Accepted403 == 0 {
		logging.Warnf("worker: abyssal sales canary: 0/%d 403s matched accepted body over last 24h (check if ESI error text changed)",
			c.Total403)
		return
	}
	logging.Infof("worker: abyssal sales canary: 24h 403 accepted ratio %.1f%% (%d/%d, 204=%d, 404=%d)",
		ratio*100, c.Accepted403, c.Total403, c.Confirmed204, c.Probed404)
}
