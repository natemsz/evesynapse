package app

import (
	"testing"
	"time"
)

func TestAbyssalCollapseRelistChains(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	rows := []abyssalLearnRow{
		// Item 100 relisted 3 times: 2.0 (rejected), 1.5 (rejected), 1.0 (sold)
		{ItemID: 100, IssuerID: 1, Y: 2.0, W: 1.0, Seen: now.Add(-20 * day)},
		{ItemID: 100, IssuerID: 1, Y: 1.5, W: 1.0, Seen: now.Add(-10 * day)},
		{ItemID: 100, IssuerID: 1, Y: 1.0, W: 3.5, Seen: now.Add(-2 * day), Sold: true},
		// Item 200 relisted twice at identical price (within 3% bin)
		{ItemID: 200, IssuerID: 2, Y: 0.50, W: 1.0, Seen: now.Add(-15 * day)},
		{ItemID: 200, IssuerID: 2, Y: 0.51, W: 1.0, Seen: now.Add(-5 * day)},
	}

	got := abyssalCollapseRelistChains(rows)
	var item100Sold, item100Cens, item200Count int
	for _, r := range got {
		switch r.ItemID {
		case 100:
			if r.Sold && r.Y == 1.0 {
				item100Sold++
			} else if r.Censored && r.W < 0.5 {
				item100Cens++
			} else {
				t.Fatalf("unexpected item 100 row: %+v", r)
			}
		case 200:
			item200Count++
		}
	}
	if item100Sold != 1 || item100Cens != 2 {
		t.Fatalf("item 100: got sold=%d cens=%d, want 1 and 2", item100Sold, item100Cens)
	}
	if item200Count != 1 {
		t.Fatalf("item 200 identical-price relist should collapse to 1 row, got %d", item200Count)
	}
	again := abyssalCollapseRelistChains(got)
	if len(again) != len(got) {
		t.Fatalf("collapse is not idempotent: %d rows became %d", len(got), len(again))
	}
	for i := range got {
		if again[i].ItemID != got[i].ItemID || again[i].Y != got[i].Y || again[i].W != got[i].W ||
			again[i].Censored != got[i].Censored || again[i].RelistBound != got[i].RelistBound {
			t.Fatalf("collapse is not idempotent at row %d: %+v became %+v", i, got[i], again[i])
		}
	}
}

func TestAbyssalSellerShareCapTenPercent(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var rows []abyssalLearnRow
	// 1 dominant seller with 20 distinct-price items, 5 normal sellers with 2 each.
	for i := 0; i < 20; i++ {
		rows = append(rows, abyssalLearnRow{ItemID: int64(1000 + i), IssuerID: 99, Y: float64(i) * 0.2, W: 1.0, Seen: now})
	}
	for s := int64(1); s <= 5; s++ {
		for j := 0; j < 2; j++ {
			rows = append(rows, abyssalLearnRow{ItemID: s*100 + int64(j), IssuerID: s, Y: float64(j) * 0.2, W: 1.0, Seen: now})
		}
	}
	weighted := abyssalWeightRows(rows)
	var domW, totW float64
	for _, r := range weighted {
		totW += r.W
		if r.IssuerID == 99 {
			domW += r.W
		}
	}
	if share := domW / totW; share > 0.26 {
		t.Fatalf("dominant seller share too high after 10%% pre-normalization cap: %.3f", share)
	}
}
