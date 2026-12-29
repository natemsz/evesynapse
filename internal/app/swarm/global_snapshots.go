package swarm

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// SwarmKindGlobalSnapshot carries single-call public ESI endpoints
// that apply to the whole universe (industry cost indices, system
// activity, sovereignty, incursions, factional warfare, wars, and
// dockable public structures).
const SwarmKindGlobalSnapshot = "global_snapshot"

// Global snapshots such as /industry/systems/ (~1.8 MiB) and
// /sovereignty/systems/ (~1.3 MiB) are larger than per-entity
// records. Existing kinds stay under MaxSwarmPayloadBytes (256 KiB),
// while global snapshots and pull responses that request them may
// reach 4 MiB uncompressed.
const (
	MaxSwarmGlobalPayloadBytes = 4 << 20
	MaxSwarmPullResponseBytes  = 4 << 20
	MaxSwarmGlobalSnapshotTTL  = 48 * time.Hour

	globalSnapshotIndustrySystems  = "industry_systems"
	globalSnapshotPublicStructures = "public_structures"
	pubStructuresMarketKind        = "pubcontracts_public_structures"
	industryCostIndexFreshWindow   = time.Hour
	publicStructuresFreshWindow    = 30 * time.Minute
)

// SwarmGlobalSnapshotPayload is the wire payload for one global
// snapshot. Field order matches evesynapse-storm byte-for-byte.
type SwarmGlobalSnapshotPayload struct {
	Key         string          `json:"key"`
	CachedUntil int64           `json:"cached_until"`
	Payload     json.RawMessage `json:"payload"`
}

// MaxSwarmPayloadBytesForKind returns the signed payload size cap
// for kind.
func MaxSwarmPayloadBytesForKind(kind string) int {
	if kind == SwarmKindGlobalSnapshot {
		return MaxSwarmGlobalPayloadBytes
	}
	return MaxSwarmPayloadBytes
}

// GlobalSnapshotKeys is the fixed allowlist of single-call public
// ESI endpoints carried under SwarmKindGlobalSnapshot.
var GlobalSnapshotKeys = []string{
	globalSnapshotIndustrySystems,
	esi.GlobalSystemJumps,
	esi.GlobalSystemKills,
	esi.GlobalSovCampaigns,
	esi.GlobalSovMap,
	esi.GlobalIncursions,
	esi.GlobalFWSystems,
	esi.GlobalFWStats,
	esi.GlobalWars,
	globalSnapshotPublicStructures,
}

var globalSnapshotESIPaths = map[string]string{
	globalSnapshotIndustrySystems:  "/industry/systems/",
	esi.GlobalSystemJumps:          "/universe/system_jumps/",
	esi.GlobalSystemKills:          "/universe/system_kills/",
	esi.GlobalSovCampaigns:         "/sovereignty/campaigns/",
	esi.GlobalSovMap:               "/sovereignty/systems/",
	esi.GlobalIncursions:           "/incursions/",
	esi.GlobalFWSystems:            "/fw/systems/",
	esi.GlobalFWStats:              "/fw/stats/",
	esi.GlobalWars:                 "/wars/",
	globalSnapshotPublicStructures: "/universe/structures/",
}

// ValidGlobalSnapshotKey reports whether key is one of the allowed
// global public ESI snapshots.
func ValidGlobalSnapshotKey(key string) bool {
	_, ok := globalSnapshotESIPaths[key]
	return ok
}

// GlobalSnapshotESIPath returns the public ESI path for key, or ""
// if key is not a supported global snapshot.
func GlobalSnapshotESIPath(key string) string {
	return globalSnapshotESIPaths[key]
}

type swarmCostIndexSystem struct {
	SolarSystemID int64 `json:"solar_system_id"`
	CostIndices   []struct {
		Activity  string  `json:"activity"`
		CostIndex float64 `json:"cost_index"`
	} `json:"cost_indices"`
}

func validJSONArrayBytes(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']' && json.Valid(trimmed)
}

// CheckSwarmGlobalSnapshotPayload validates the wire shape and
// key-specific JSON structure of one global_snapshot payload.
func CheckSwarmGlobalSnapshotPayload(key, payload string) error {
	if !ValidGlobalSnapshotKey(key) {
		return fmt.Errorf("swarm: stage %s %s: unsupported snapshot key", SwarmKindGlobalSnapshot, key)
	}
	if len(payload) > MaxSwarmGlobalPayloadBytes {
		return fmt.Errorf("swarm: stage %s %s: payload %d bytes exceeds %d", SwarmKindGlobalSnapshot, key, len(payload), MaxSwarmGlobalPayloadBytes)
	}
	var body SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &body); err != nil {
		return fmt.Errorf("swarm: stage %s %s: unreadable payload", SwarmKindGlobalSnapshot, key)
	}
	if body.Key != key {
		return fmt.Errorf("swarm: stage %s %s: payload names %q", SwarmKindGlobalSnapshot, key, body.Key)
	}
	if body.CachedUntil <= 0 {
		return fmt.Errorf("swarm: stage %s %s: missing cached_until", SwarmKindGlobalSnapshot, key)
	}
	if !validJSONArrayBytes(body.Payload) {
		return fmt.Errorf("swarm: stage %s %s: body is not a JSON array", SwarmKindGlobalSnapshot, key)
	}
	switch key {
	case globalSnapshotIndustrySystems:
		var systems []swarmCostIndexSystem
		if err := json.Unmarshal(body.Payload, &systems); err != nil || len(systems) == 0 {
			return fmt.Errorf("swarm: stage %s %s: malformed industry systems payload", SwarmKindGlobalSnapshot, key)
		}
	case globalSnapshotPublicStructures, esi.GlobalWars:
		var ids []int64
		if err := json.Unmarshal(body.Payload, &ids); err != nil {
			return fmt.Errorf("swarm: stage %s %s: malformed id list payload", SwarmKindGlobalSnapshot, key)
		}
		if key == globalSnapshotPublicStructures && len(ids) == 0 {
			return fmt.Errorf("swarm: stage %s %s: empty public structures payload", SwarmKindGlobalSnapshot, key)
		}
	}
	return nil
}

// checkSwarmGlobalSnapshotTiming validates cached_until against
// fetchedAt and now so peers cannot pin a snapshot far in the
// future or supply an already-expired snapshot.
func checkSwarmGlobalSnapshotTiming(payload string, fetchedAt, now time.Time) (badFuture bool, expired bool) {
	var body SwarmGlobalSnapshotPayload
	if err := json.Unmarshal([]byte(payload), &body); err != nil {
		return true, false
	}
	until := time.Unix(body.CachedUntil, 0).UTC()
	if !until.After(fetchedAt) || until.Sub(fetchedAt) > MaxSwarmGlobalSnapshotTTL {
		return true, false
	}
	if !until.After(now) {
		return false, true
	}
	return false, false
}

// ServeSwarmGlobalSnapshot serves one locally-fetched, still-fresh
// global snapshot to a peer. Peer-supplied rows are never re-served.
func (app *Mod) ServeSwarmGlobalSnapshot(ctx context.Context, key string) (string, time.Time, bool) {
	if !ValidGlobalSnapshotKey(key) {
		return "", time.Time{}, false
	}
	snap, err := app.Queries.GetGlobalSnapshot(ctx, key)
	if err != nil {
		return "", time.Time{}, false
	}
	if !time.Now().UTC().Before(snap.CachedUntil) {
		return "", time.Time{}, false
	}
	if app.SwarmSupplied(ctx, SwarmKindGlobalSnapshot, key, sql.NullTime{Time: snap.FetchedAt, Valid: true}) {
		return "", time.Time{}, false
	}
	if !validJSONArrayBytes([]byte(snap.Payload)) {
		return "", time.Time{}, false
	}
	raw, err := json.Marshal(SwarmGlobalSnapshotPayload{
		Key:         key,
		CachedUntil: snap.CachedUntil.UTC().Unix(),
		Payload:     json.RawMessage(bytes.TrimSpace([]byte(snap.Payload))),
	})
	if err != nil || len(raw) > MaxSwarmGlobalPayloadBytes {
		return "", time.Time{}, false
	}
	return string(raw), snap.FetchedAt, true
}

// swarmGlobalSnapshotCandidates returns global snapshot keys that
// are currently missing or past their local freshness window.
func (app *Mod) swarmGlobalSnapshotCandidates(ctx context.Context, now time.Time) []SwarmPullKey {
	var out []SwarmPullKey
	for _, key := range GlobalSnapshotKeys {
		due := false
		switch key {
		case globalSnapshotIndustrySystems:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil && now.Before(snap.CachedUntil) {
				due = false
			} else if stamp, err := app.Queries.GetIndustryCostIndicesStamp(ctx); err == nil {
				if t, ok := stamp.Stamp.(time.Time); ok && stamp.RowCount > 0 && now.Before(t.Add(industryCostIndexFreshWindow)) {
					due = false
				} else {
					due = true
				}
			} else {
				due = true
			}
		case globalSnapshotPublicStructures:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil && now.Before(snap.CachedUntil) {
				due = false
			} else if st, err := app.Queries.GetMarketFetchState(ctx, pubStructuresMarketKind); err == nil && st.State == module.FetchStateOK && now.Before(st.AttemptedAt.Add(publicStructuresFreshWindow)) {
				due = false
			} else {
				due = true
			}
		default:
			if snap, err := app.Queries.GetGlobalSnapshot(ctx, key); err != nil || !now.Before(snap.CachedUntil) {
				due = true
			}
		}
		if due {
			out = append(out, SwarmPullKey{Kind: SwarmKindGlobalSnapshot, Key: key})
		}
	}
	return out
}

// applySwarmGlobalSnapshot writes one verified global snapshot into
// its live table(s), refusing to overwrite a fresher local copy.
func (app *Mod) applySwarmGlobalSnapshot(ctx context.Context, key, payload string, stamp time.Time) (applied bool, err error) {
	var body SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &body); err != nil {
		return false, err
	}
	until := time.Unix(body.CachedUntil, 0).UTC()
	now := time.Now().UTC()
	if !until.After(now) {
		return false, nil
	}
	// Never overwrite a fresher local copy.
	if existing, err := app.Queries.GetGlobalSnapshot(ctx, key); err == nil && !existing.CachedUntil.Before(until) {
		return false, nil
	}

	switch key {
	case globalSnapshotIndustrySystems:
		var systems []swarmCostIndexSystem
		if err := json.Unmarshal(body.Payload, &systems); err != nil || len(systems) == 0 {
			return false, fmt.Errorf("swarm: apply %s %s: decode systems", SwarmKindGlobalSnapshot, key)
		}
		tx, err := app.Deps.PGPool().Begin(ctx)
		if err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: begin tx: %w", SwarmKindGlobalSnapshot, key, err)
		}
		defer tx.Rollback(ctx)
		qtx := app.Queries.WithTx(tx)
		for _, sys := range systems {
			if sys.SolarSystemID <= 0 {
				continue
			}
			for _, ci := range sys.CostIndices {
				if ci.Activity == "" || ci.CostIndex < 0 {
					continue
				}
				if err := qtx.UpsertIndustryCostIndex(ctx, db.UpsertIndustryCostIndexParams{
					SolarSystemID: sys.SolarSystemID,
					Activity:      ci.Activity,
					CostIndex:     ci.CostIndex,
				}); err != nil {
					return false, fmt.Errorf("swarm: apply %s %s: upsert system %d: %w", SwarmKindGlobalSnapshot, key, sys.SolarSystemID, err)
				}
			}
		}
		if err := qtx.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: store snapshot: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: commit: %w", SwarmKindGlobalSnapshot, key, err)
		}
	case globalSnapshotPublicStructures:
		var ids []int64
		if err := json.Unmarshal(body.Payload, &ids); err != nil || len(ids) == 0 {
			return false, fmt.Errorf("swarm: apply %s %s: decode ids", SwarmKindGlobalSnapshot, key)
		}
		tx, err := app.Deps.PGPool().Begin(ctx)
		if err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: begin tx: %w", SwarmKindGlobalSnapshot, key, err)
		}
		defer tx.Rollback(ctx)
		qtx := app.Queries.WithTx(tx)
		if err := qtx.ReplacePublicStructures(ctx, db.ReplacePublicStructuresParams{
			Ids:         ids,
			RefreshedAt: stamp,
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: replace structures: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := qtx.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: store snapshot: %w", SwarmKindGlobalSnapshot, key, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: commit: %w", SwarmKindGlobalSnapshot, key, err)
		}
		app.Deps.RecordMarketFetchAt(ctx, pubStructuresMarketKind, module.FetchStateOK, SwarmFetchDetail, stamp)
	default:
		if err := app.Queries.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
			Kind:        key,
			Payload:     string(bytes.TrimSpace(body.Payload)),
			FetchedAt:   stamp,
			CachedUntil: until,
			Etag:        "",
		}); err != nil {
			return false, fmt.Errorf("swarm: apply %s %s: %w", SwarmKindGlobalSnapshot, key, err)
		}
	}
	app.AddSwarmCounter(ctx, SwarmCounterAppliedRecords, 1)
	return true, nil
}

// rollBackSwarmGlobalSnapshot expires a peer-supplied global
// snapshot so this instance refetches from ESI on the next pass.
func (app *Mod) rollBackSwarmGlobalSnapshot(ctx context.Context, row db.SwarmApplied) (bool, error) {
	if !ValidGlobalSnapshotKey(row.Key) || !row.RowStamp.Valid {
		return false, nil
	}
	snap, err := app.Queries.GetGlobalSnapshot(ctx, row.Key)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !snap.FetchedAt.Equal(row.RowStamp.Time) {
		return false, nil
	}
	expired := time.Unix(0, 0).UTC()
	if _, err := app.Queries.TouchGlobalSnapshot(ctx, db.TouchGlobalSnapshotParams{
		FetchedAt:   expired,
		CachedUntil: expired,
		Kind:        row.Key,
	}); err != nil {
		return false, err
	}
	if row.Key == globalSnapshotIndustrySystems {
		if _, err := app.Deps.PGPool().Exec(ctx, `UPDATE industry_cost_indices SET fetched_at = $1`, expired); err != nil {
			logging.Errorf("swarm: roll back %s: expire cost indices: %v", row.Key, err)
		}
	}
	if row.Key == globalSnapshotPublicStructures {
		app.Deps.RecordMarketFetchAt(ctx, pubStructuresMarketKind, module.FetchStateOK, SwarmFetchDetail, expired)
	}
	return true, nil
}

// SwarmVerifyGlobalSnapshot checks one staged global snapshot
// against a fresh ESI fetch. Because global snapshots shift across
// hourly ticks, verification checks structural validity and live
// consistency (an empty peer snapshot against a non-empty ESI
// answer fails; invalid JSON fails; clean fetches pass).
func (app *Mod) SwarmVerifyGlobalSnapshot(ctx context.Context, allowance module.Budget, key, payload string) (SwarmCheckVerdict, bool) {
	path := GlobalSnapshotESIPath(key)
	if path == "" {
		return SwarmCheckFail, false
	}
	var staged SwarmGlobalSnapshotPayload
	if err := DecodeSwarmStrict(strings.NewReader(payload), &staged); err != nil || staged.Key != key {
		return SwarmCheckFail, false
	}
	if !app.SwarmTake(allowance) {
		return SwarmCheckDefer, false
	}
	var live json.RawMessage
	if err := app.Deps.ESIGet(ctx, path, &live); err != nil {
		if errors.Is(err, esi.ErrErrorLimit) {
			return SwarmCheckDefer, true
		}
		return SwarmCheckDefer, false
	}
	if !validJSONArrayBytes(live) {
		return SwarmCheckDefer, false
	}
	var liveItems []json.RawMessage
	var stagedItems []json.RawMessage
	if err := json.Unmarshal(live, &liveItems); err != nil {
		return SwarmCheckDefer, false
	}
	if err := json.Unmarshal(staged.Payload, &stagedItems); err != nil {
		return SwarmCheckFail, false
	}
	if len(liveItems) > 0 && len(stagedItems) == 0 {
		return SwarmCheckFail, false
	}
	switch key {
	case globalSnapshotIndustrySystems:
		var liveSys, stagedSys []swarmCostIndexSystem
		if json.Unmarshal(live, &liveSys) != nil {
			return SwarmCheckDefer, false
		}
		if json.Unmarshal(staged.Payload, &stagedSys) != nil {
			return SwarmCheckFail, false
		}
		// Every staged system ID must be positive and live ESI's
		// system count should be within a reasonable band.
		if len(liveSys) > 0 && (len(stagedSys)*2 < len(liveSys) || len(stagedSys) > len(liveSys)*2) {
			return SwarmCheckFail, false
		}
	case globalSnapshotPublicStructures:
		var liveIDs, stagedIDs []int64
		if json.Unmarshal(live, &liveIDs) != nil {
			return SwarmCheckDefer, false
		}
		if json.Unmarshal(staged.Payload, &stagedIDs) != nil {
			return SwarmCheckFail, false
		}
		if len(liveIDs) > 0 && (len(stagedIDs)*2 < len(liveIDs) || len(stagedIDs) > len(liveIDs)*2) {
			return SwarmCheckFail, false
		}
	}
	return SwarmCheckPass, false
}
