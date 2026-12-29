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
	if badFuture, expired := checkSwarmGlobalSnapshotTiming(good, now, now); badFuture || expired {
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
	// Far-future cached_until (>48h) must flag badFuture.
	farFuture := mustJSON(t, SwarmGlobalSnapshotPayload{
		Key:         "wars",
		CachedUntil: now.Add(72 * time.Hour).Unix(),
		Payload:     json.RawMessage(`[1,2]`),
	})
	if badFuture, _ := checkSwarmGlobalSnapshotTiming(farFuture, now, now); !badFuture {
		t.Fatal("cached_until > 48h must be rejected as badFuture")
	}
	// Already-expired cached_until must flag expired.
	if _, expired := checkSwarmGlobalSnapshotTiming(good, now, until.Add(time.Second)); !expired {
		t.Fatal("expired snapshot must be rejected")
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

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}
