package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"evesynapse/internal/app/swarm"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func swarmGlobalSnapshotJSON(t *testing.T, key string, cachedUntil time.Time, raw string) string {
	t.Helper()
	b, err := json.Marshal(swarm.SwarmGlobalSnapshotPayload{
		Key:         key,
		CachedUntil: cachedUntil.UTC().Unix(),
		Payload:     json.RawMessage(raw),
	})
	if err != nil {
		t.Fatalf("marshal global snapshot: %v", err)
	}
	return string(b)
}

func TestSwarmGlobalSnapshotApplyServeAndRollback(t *testing.T) {
	p := newSwarmPair(t, swarm.SwarmOpen)
	ctx := context.Background()
	p.pinA(t)
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(45 * time.Minute)

	// 1. Stage and apply industry_systems, wars, and public_structures.
	cases := []struct {
		key string
		raw string
	}{
		{
			key: "industry_systems",
			raw: `[{"solar_system_id":30000142,"cost_indices":[{"activity":"manufacturing","cost_index":0.0625}]}]`,
		},
		{
			key: esi.GlobalWars,
			raw: `[9001,9002]`,
		},
		{
			key: "public_structures",
			raw: `[1000000000123,1000000000456]`,
		},
	}

	modB := swarm.StateFor(p.b)
	for _, tc := range cases {
		payload := swarmGlobalSnapshotJSON(t, tc.key, until, tc.raw)
		entry := signedBy(t, swarm.StateFor(p.a).SwarmID, swarm.SwarmKindGlobalSnapshot, tc.key, payload, now)
		if err := modB.StageSwarmEntry(ctx, entry, p.idA, now); err != nil {
			t.Fatalf("stage %s: %v", tc.key, err)
		}
		origin := swarm.SwarmOrigin{Source: p.idA, Signer: p.idA, FetchedAt: now}
		if err := modB.ApplySwarmEntry(ctx, swarm.SwarmKindGlobalSnapshot, tc.key, payload, origin, now); err != nil {
			t.Fatalf("apply %s: %v", tc.key, err)
		}
	}

	// Verify industry_cost_indices populated.
	ci, err := p.b.queries.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{
		SolarSystemID: 30000142,
		Activity:      "manufacturing",
	})
	if err != nil || ci.CostIndex != 0.0625 {
		t.Fatalf("industry cost index: %+v err=%v", ci, err)
	}
	// Verify wars global_snapshot populated with peer cached_until.
	warsSnap, err := p.b.queries.GetGlobalSnapshot(ctx, esi.GlobalWars)
	if err != nil || !warsSnap.CachedUntil.Equal(until) || warsSnap.Payload != `[9001,9002]` {
		t.Fatalf("wars snapshot: %+v err=%v", warsSnap, err)
	}
	// Verify public_structures populated.
	var pubCount int64
	if err := p.b.pool.QueryRow(ctx, `SELECT count(*) FROM public_structures`).Scan(&pubCount); err != nil || pubCount != 2 {
		t.Fatalf("public_structures count=%d err=%v", pubCount, err)
	}

	// 2. Peer-supplied snapshot must never be re-served (no second-hand relay).
	if _, _, ok := modB.ServeSwarmKey(ctx, swarm.SwarmKindGlobalSnapshot, esi.GlobalWars); ok {
		t.Fatal("peer-supplied global snapshot must not be re-served")
	}

	// 3. Fresher local snapshot must not be overwritten by an older peer copy,
	// and a locally-fetched snapshot IS served.
	fresherUntil := until.Add(30 * time.Minute)
	if err := p.b.queries.UpsertGlobalSnapshot(ctx, db.UpsertGlobalSnapshotParams{
		Kind:        esi.GlobalIncursions,
		Payload:     `[{"constellation_id":20000020}]`,
		FetchedAt:   now,
		CachedUntil: fresherUntil,
		Etag:        `"local"`,
	}); err != nil {
		t.Fatalf("seed local incursions: %v", err)
	}
	if _, _, ok := modB.ServeSwarmKey(ctx, swarm.SwarmKindGlobalSnapshot, esi.GlobalIncursions); !ok {
		t.Fatal("locally-fetched fresh global snapshot must serve")
	}
	olderPayload := swarmGlobalSnapshotJSON(t, esi.GlobalIncursions, until, `[{"constellation_id":99999999}]`)
	if err := modB.ApplySwarmEntry(ctx, swarm.SwarmKindGlobalSnapshot, esi.GlobalIncursions, olderPayload, swarm.SwarmOrigin{Source: p.idA, Signer: p.idA, FetchedAt: now}, now); err != nil {
		t.Fatalf("apply older incursions: %v", err)
	}
	incSnap, err := p.b.queries.GetGlobalSnapshot(ctx, esi.GlobalIncursions)
	if err != nil || incSnap.Payload != `[{"constellation_id":20000020}]` {
		t.Fatalf("older peer copy overwrote fresher local snapshot: %+v", incSnap)
	}

	// 4. Excluding signer rolls back peer-supplied global snapshots by expiring them.
	if err := p.b.queries.SetSwarmPeerExcluded(ctx, db.SetSwarmPeerExcludedParams{InstanceID: p.idA, Excluded: true, ExcludeNote: "test"}); err != nil {
		t.Fatalf("exclude peer A: %v", err)
	}
	if undone := modB.SwarmRollBack(ctx); undone != 3 {
		t.Fatalf("rollback undone=%d, want 3", undone)
	}
	warsAfter, err := p.b.queries.GetGlobalSnapshot(ctx, esi.GlobalWars)
	if err != nil || esi.GlobalSnapshotFresh(warsAfter) {
		t.Fatalf("rolled-back wars snapshot should be expired: %+v err=%v", warsAfter, err)
	}
	stamp, err := p.b.queries.GetIndustryCostIndicesStamp(ctx)
	if err != nil {
		t.Fatalf("cost indices stamp: %v", err)
	}
	if ts, ok := stamp.Stamp.(time.Time); !ok || ts.After(now.Add(-time.Hour)) {
		t.Fatalf("rolled-back industry_cost_indices should be expired: %+v", stamp)
	}
}
