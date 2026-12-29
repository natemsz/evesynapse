package swarm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGlobalSnapshotPayloadValidationAndSigning(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(30 * time.Minute)

	good := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "industry_systems",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(`[{"solar_system_id":30000142,"cost_indices":[{"activity":"manufacturing","cost_index":0.05}]}]`),
	})
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "industry_systems", good); err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	if badFuture, expired := checkSwarmGlobalSnapshotTiming("industry_systems", good, now, now); badFuture || expired {
		t.Fatalf("valid timing rejected: badFuture=%v expired=%v", badFuture, expired)
	}

	// Key mismatch must fail.
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "wars", good); err == nil {
		t.Fatal("mismatched key must fail")
	}
	// Unsupported key must fail.
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "not_a_snapshot", good); err == nil {
		t.Fatal("unsupported key must fail")
	}
	// Non-array payload must fail.
	badObj := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "wars",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(`{"not":"array"}`),
	})
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "wars", badObj); err == nil {
		t.Fatal("non-array payload must fail")
	}
	// Beyond per-key maxTTL must flag badFuture (incursions max is 15m; wars max is 90m).
	farFuture := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "wars",
		CachedUntil: now.Add(2 * time.Hour).Unix(),
		Payload:     json.RawMessage(`[1,2]`),
	})
	if badFuture, _ := checkSwarmGlobalSnapshotTiming("wars", farFuture, now, now); !badFuture {
		t.Fatal("wars cached_until > 90m must be rejected as badFuture")
	}
	incFar := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "incursions",
		CachedUntil: now.Add(30 * time.Minute).Unix(),
		Payload:     json.RawMessage(`[]`),
	})
	if badFuture, _ := checkSwarmGlobalSnapshotTiming("incursions", incFar, now, now); !badFuture {
		t.Fatal("incursions cached_until > 15m must be rejected as badFuture")
	}
	// Already-expired cached_until must flag expired.
	if _, expired := checkSwarmGlobalSnapshotTiming("industry_systems", good, now, until.Add(time.Second)); !expired {
		t.Fatal("expired snapshot must be rejected")
	}

	// Duplicate/negative IDs and invalid industry activities must fail staging.
	dupWars := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "wars",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(`[1001,1001]`),
	})
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "wars", dupWars); err == nil {
		t.Fatal("duplicate war IDs must fail")
	}
	negWars := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "wars",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(`[-5]`),
	})
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "wars", negWars); err == nil {
		t.Fatal("negative war IDs must fail")
	}
	badAct := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "industry_systems",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(`[{"solar_system_id":30000142,"cost_indices":[{"activity":"bogus","cost_index":0.05}]}]`),
	})
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "industry_systems", badAct); err == nil {
		t.Fatal("unknown industry activity must fail")
	}

	// Large global snapshot (>256 KiB, <4 MiB) signs and verifies cleanly,
	// while normal kinds remain capped at MaxSwarmPayloadBytes.
	id, err := MintSwarmIdentity()
	if err != nil {
		t.Fatalf("mint identity: %v", err)
	}
	var big bytes.Buffer
	big.WriteByte('[')
	for i := 0; i < 4000; i++ {
		if i > 0 {
			big.WriteByte(',')
		}
		fmt.Fprintf(&big, `{"solar_system_id":%d,"cost_indices":[{"activity":"manufacturing","cost_index":0.05123456}]}`, 30000000+i)
	}
	big.WriteByte(']')
	largePayload := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "industry_systems",
		CachedUntil: until.Unix(),
		Payload:     json.RawMessage(big.Bytes()),
	})
	if len(largePayload) <= MaxSwarmPayloadBytes {
		t.Fatalf("fixture too small: %d", len(largePayload))
	}
	entry, err := SignSwarmEntry(id, id.ID, SwarmKindGlobalSnapshot, "industry_systems", largePayload, now)
	if err != nil {
		t.Fatalf("sign large global snapshot: %v", err)
	}
	if !VerifySwarmEntry(entry, base64.StdEncoding.EncodeToString(id.Public)) {
		t.Fatal("large global snapshot failed signature verify")
	}
	if _, err := SignSwarmEntry(id, id.ID, SwarmKindTypeName, "34", strings.Repeat("x", MaxSwarmPayloadBytes+1), now); err == nil {
		t.Fatal("non-snapshot kind must stay capped at MaxSwarmPayloadBytes")
	}
}

func TestGlobalSnapshotPullClientLargeResponse(t *testing.T) {
	id, err := MintSwarmIdentity()
	if err != nil {
		t.Fatalf("mint identity: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var big bytes.Buffer
	big.WriteByte('[')
	for i := 0; i < 16000; i++ {
		if i > 0 {
			big.WriteByte(',')
		}
		fmt.Fprintf(&big, `{"solar_system_id":%d,"cost_indices":[{"activity":"manufacturing","cost_index":0.05123456}]}`, 30000000+i)
	}
	big.WriteByte(']')
	if big.Len() <= MaxSwarmBodyBytes {
		t.Fatalf("fixture must exceed 1 MiB to prove 4 MiB pull response cap, got %d", big.Len())
	}
	payload := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "industry_systems",
		CachedUntil: now.Add(time.Hour).Unix(),
		Payload:     json.RawMessage(big.Bytes()),
	})
	entry, err := SignSwarmEntry(id, id.ID, SwarmKindGlobalSnapshot, "industry_systems", payload, now)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteSwarmJSON(w, map[string]any{"entries": []SwarmSignedEntry{entry}})
	}))
	defer srv.Close()

	cli := &SwarmClient{Secret: "test-secret-012345678901234567890123456789", Http: srv.Client(), ID: id}
	entries, err := cli.PullEntries(context.Background(), srv.URL, []SwarmPullKey{
		{Kind: SwarmKindGlobalSnapshot, Key: "industry_systems"},
	})
	if err != nil {
		t.Fatalf("PullEntries >1MiB global snapshot failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Key != "industry_systems" {
		t.Fatalf("unexpected entries: %d", len(entries))
	}
}

func TestSelectPullKeysIncludesGlobalSnapshots(t *testing.T) {
	all := []SwarmPullKey{
		{Kind: SwarmKindGlobalSnapshot, Key: "industry_systems"},
		{Kind: SwarmKindGlobalSnapshot, Key: "wars"},
		{Kind: SwarmKindHistory, Key: "10000002/34"},
	}
	// Peer advertising global_snapshot receives them.
	got := selectPullKeys(all, map[string]bool{SwarmKindGlobalSnapshot: true, SwarmKindHistory: true}, 0, nil)
	if len(got) != 3 {
		t.Fatalf("expected 3 keys, got %v", got)
	}
	// Peer not advertising global_snapshot does not receive them.
	gotNoSnap := selectPullKeys(all, map[string]bool{SwarmKindHistory: true}, 0, nil)
	if len(gotNoSnap) != 1 || gotNoSnap[0].Kind != SwarmKindHistory {
		t.Fatalf("expected only history key, got %v", gotNoSnap)
	}
}

func TestGlobalSnapshotValueComparison(t *testing.T) {
	// Matching industry cost indices pass; fabricated cost index fails.
	liveInd := []byte(`[{"solar_system_id":30000142,"cost_indices":[{"activity":"manufacturing","cost_index":0.05}]}]`)
	fakeInd := []byte(`[{"solar_system_id":30000142,"cost_indices":[{"activity":"manufacturing","cost_index":0.95}]}]`)
	if got := compareGlobalSnapshotValues("industry_systems", liveInd, liveInd); got != SwarmCheckPass {
		t.Fatalf("matching industry_systems got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("industry_systems", fakeInd, liveInd); got != SwarmCheckFail {
		t.Fatalf("fabricated industry_systems got %v, want Fail", got)
	}

	// Matching sov map (wrapped ESI object shape) passes; fabricated alliance owner fails;
	// shifted ADM defers instead of passing.
	liveSov := []byte(`{"solar_systems":[{"solar_system_id":30000142,"claim":{"alliance":{"alliance_id":99000001,"corporation_id":98000001,"development":{"activity_defense_multiplier":3.5}}}}]}`)
	fakeSov := []byte(`{"solar_systems":[{"solar_system_id":30000142,"claim":{"alliance":{"alliance_id":99009999,"corporation_id":98000001,"development":{"activity_defense_multiplier":3.5}}}}]}`)
	shiftedSov := []byte(`{"solar_systems":[{"solar_system_id":30000142,"claim":{"alliance":{"alliance_id":99000001,"corporation_id":98000001,"development":{"activity_defense_multiplier":4.0}}}}]}`)
	if err := CheckSwarmPayload(SwarmKindGlobalSnapshot, "sov_map", mustJSON(t, SwarmGlobalSnapshotPayload{
		Key: "sov_map", CachedUntil: time.Now().UTC().Add(30 * time.Minute).Unix(), Payload: json.RawMessage(liveSov),
	})); err != nil {
		t.Fatalf("wrapped sov_map rejected at staging: %v", err)
	}
	if got := compareGlobalSnapshotValues("sov_map", liveSov, liveSov); got != SwarmCheckPass {
		t.Fatalf("matching sov_map got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("sov_map", fakeSov, liveSov); got != SwarmCheckFail {
		t.Fatalf("fabricated sov_map got %v, want Fail", got)
	}
	if got := compareGlobalSnapshotValues("sov_map", shiftedSov, liveSov); got != SwarmCheckDefer {
		t.Fatalf("shifted sov_map ADM got %v, want Defer", got)
	}

	// Fabricated scores/influence/vp/pilots must never pass (defer on same IDs, fail on bogus IDs).
	liveCamp := []byte(`[{"campaign_id":1,"solar_system_id":30000142,"defender_score":0.6,"attackers_score":0.4}]`)
	shiftedCamp := []byte(`[{"campaign_id":1,"solar_system_id":30000142,"defender_score":0.9,"attackers_score":0.1}]`)
	if got := compareGlobalSnapshotValues("sov_campaigns", liveCamp, liveCamp); got != SwarmCheckPass {
		t.Fatalf("exact sov_campaigns got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("sov_campaigns", shiftedCamp, liveCamp); got != SwarmCheckDefer {
		t.Fatalf("shifted sov_campaigns score got %v, want Defer", got)
	}
	liveFW := []byte(`[{"solar_system_id":30000142,"owner_faction_id":500001,"occupier_faction_id":500001,"contested":"contested","victory_points":100,"victory_points_threshold":3000}]`)
	shiftedFW := []byte(`[{"solar_system_id":30000142,"owner_faction_id":500001,"occupier_faction_id":500001,"contested":"contested","victory_points":500,"victory_points_threshold":3000}]`)
	if got := compareGlobalSnapshotValues("fw_systems", liveFW, liveFW); got != SwarmCheckPass {
		t.Fatalf("exact fw_systems got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("fw_systems", shiftedFW, liveFW); got != SwarmCheckDefer {
		t.Fatalf("shifted fw_systems vp got %v, want Defer", got)
	}
	liveStats := []byte(`[{"faction_id":500001,"pilots":1000,"systems_controlled":30,"kills":{"yesterday":10,"last_week":50,"total":100},"victory_points":{"yesterday":1,"last_week":5,"total":10}}]`)
	shiftedStats := []byte(`[{"faction_id":500001,"pilots":9999,"systems_controlled":30,"kills":{"yesterday":10,"last_week":50,"total":100},"victory_points":{"yesterday":1,"last_week":5,"total":10}}]`)
	if got := compareGlobalSnapshotValues("fw_stats", liveStats, liveStats); got != SwarmCheckPass {
		t.Fatalf("exact fw_stats got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("fw_stats", shiftedStats, liveStats); got != SwarmCheckDefer {
		t.Fatalf("shifted fw_stats pilots got %v, want Defer", got)
	}

	// Hourly jumps: exact match passes; rolled tick defers instead of awarding good check.
	liveJumps := []byte(`[{"system_id":30000142,"ship_jumps":100}]`)
	rolledJumps := []byte(`[{"system_id":30000142,"ship_jumps":120}]`)
	if got := compareGlobalSnapshotValues("system_jumps", liveJumps, liveJumps); got != SwarmCheckPass {
		t.Fatalf("exact system_jumps got %v, want Pass", got)
	}
	if got := compareGlobalSnapshotValues("system_jumps", rolledJumps, liveJumps); got != SwarmCheckDefer {
		t.Fatalf("rolled system_jumps got %v, want Defer", got)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}
