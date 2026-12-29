package swarm

import (
	"strconv"
	"testing"
	"time"
)

func TestHistoryInventoryIsOnlyAHint(t *testing.T) {
	var app Mod
	now := time.Now()
	var all []SwarmPullKey
	var fresh []string
	for i := 0; i < 60; i++ {
		key := "10000002/" + strconv.Itoa(i+1)
		all = append(all, SwarmPullKey{Kind: SwarmKindHistory, Key: key})
		if i >= 30 {
			fresh = append(fresh, key)
		}
	}
	app.rememberHistory("storm", now, all[30:], append(fresh, "unasked"), nil)
	hints := app.historyHintFor("storm", now)
	if len(hints) != 30 || hints["unasked"] || app.historyHintFor("storm", now.Add(16*time.Minute)) != nil {
		t.Fatal(hints)
	}
	got := selectPullKeys(all, nil, 0, hints)
	misses := 0
	for _, k := range got {
		if !hints[k.Key] {
			misses++
		}
	}
	if len(got) != 30 || misses != 4 || got[0] != all[30] {
		t.Fatal(got)
	}
}

func TestSelectPullKeysFullQueues(t *testing.T) {
	var keys []SwarmPullKey
	for _, kind := range []string{SwarmKindTypeName, SwarmKindHistory, SwarmKindCorporation, SwarmKindAlliance, SwarmKindContract, SwarmKindStructure} {
		n := 10
		if kind == SwarmKindHistory {
			n = 30
		}
		for i := 1; i <= n; i++ {
			keys = append(keys, SwarmPullKey{Kind: kind, Key: strconv.Itoa(i)})
		}
	}
	got := selectPullKeys(keys, nil, 0, nil)
	counts := map[string]int{}
	for _, k := range got {
		counts[k.Kind]++
	}
	if len(got) != 50 || counts[SwarmKindContract] < 4 || counts[SwarmKindHistory] != 30 || counts[SwarmKindStructure] != 0 {
		t.Fatal(counts)
	}
	next := selectPullKeys(keys, nil, 1, nil)
	if got[0] == next[0] {
		t.Fatal("no rotation")
	}
	only := selectPullKeys(append(keys, keys...), map[string]bool{SwarmKindContract: true}, 0, nil)
	if len(only) != 10 {
		t.Fatal(only)
	}
	for _, k := range only {
		if k.Kind != SwarmKindContract {
			t.Fatal(k)
		}
	}
}
