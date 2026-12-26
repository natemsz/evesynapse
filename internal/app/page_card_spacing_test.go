package app

import (
	"strings"
	"testing"
)

// TestStackedPageCardsCarryTheSectionGap pins the spacing rhythm
// of stacked page cards: a page-card that follows another keeps a
// gap instead of sitting flush against it. A lone page-card carries
// no extra margin, and the phone band tightens the gap.
func TestStackedPageCardsCarryTheSectionGap(t *testing.T) {
	style := readStatic(t, "style.css")
	for _, want := range []string{
		// A page-card keeps its padding and gains no margin of
		// its own; the gap belongs to the following card only.
		".page-card { padding: 1rem 1.25rem; }",
		".page-body:not(:has(.home-grid)) .page-card + .page-card { margin-top: 1.25rem; }",
	} {
		if !strings.Contains(style, want) {
			t.Errorf("style.css missing stacked-card rule %q", want)
		}
	}
	phone := readStatic(t, "phone.css")
	if want := ".page-body:not(:has(.home-grid)) .page-card + .page-card { margin-top: 0.85rem; }"; !strings.Contains(phone, want) {
		t.Errorf("phone.css missing stacked-card rule %q", want)
	}
}
