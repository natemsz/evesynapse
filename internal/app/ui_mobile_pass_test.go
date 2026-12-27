package app

import (
	"io/fs"
	"strings"
	"testing"
)

// mediaBlock returns the text of the first @media block whose
// query starts with the given prefix, up to the next @media.
func mediaBlock(t *testing.T, css, query string) string {
	t.Helper()
	start := strings.Index(css, query)
	if start < 0 {
		t.Fatalf("the %s block is missing", query)
	}
	block := css[start:]
	rest := block[len(query):]
	if next := strings.Index(rest, "@media"); next >= 0 {
		block = block[:len(query)+next]
	}
	return block
}

func readStatic(t *testing.T, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(staticFS, "static/"+name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

// TestResponsiveCanon pins the breakpoint canon: the colliding
// one-pixel-apart widths are gone from style.css (719/720 and
// 1099/1100 were the same intent a pixel apart), the canonical
// 45rem/70rem queries carry those blocks now, and the canon
// itself stays written at the top of the sheet.
func TestResponsiveCanon(t *testing.T) {
	css := readStatic(t, "style.css")
	if !strings.Contains(css, "Responsive canon") {
		t.Error("style.css lost the responsive canon comment")
	}
	for _, gone := range []string{
		"@media (max-width: 719px)",
		"@media (max-width: 720px)",
		"@media (max-width: 1099px)",
		"@media (max-width: 1100px)",
	} {
		if strings.Contains(css, gone) {
			t.Errorf("style.css still carries the off-canon query %q", gone)
		}
	}
	for _, want := range []string{
		"@media (max-width: 45rem)",
		"@media (max-width: 70rem)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css is missing the canonical query %q", want)
		}
	}
}

// TestKPIFiguresNeverBreakMidNumber pins the Fold-width defect
// from my screenshots: the home KPI figures wrapped
// inside the number ("176,032,199,750." / "38 ISK"). Figures now
// wrap at their spaces only, and in the intermediate band the
// glance band rewraps as whole cards, two across.
func TestKPIFiguresNeverBreakMidNumber(t *testing.T) {
	css := readStatic(t, "style.css")
	at := strings.Index(css, "\n.kpi-v {")
	if at < 0 {
		t.Fatal("the .kpi-v rule is missing from style.css")
	}
	rule := css[at:]
	if end := strings.Index(rule, "}"); end >= 0 {
		rule = rule[:end]
	}
	if !strings.Contains(rule, "overflow-wrap: normal;") {
		t.Error(".kpi-v no longer wraps at spaces only; a figure can break mid-number again")
	}
	if strings.Contains(rule, "overflow-wrap: anywhere") {
		t.Error(".kpi-v regained overflow-wrap: anywhere; figures break mid-number")
	}
	band := mediaBlock(t, css, "@media (max-width: 70rem) {\n  .home-grid .kpis")
	if !strings.Contains(band, ".home-grid .kpis > * { flex-basis: 40%; }") {
		t.Error("the intermediate band no longer rewraps the home KPI band two across")
	}
}

// TestCoarsePointerTapFloor pins the touch-target floor: the
// shared small controls reach 2.5rem on coarse pointers only, so
// desktop metrics are untouched.
func TestCoarsePointerTapFloor(t *testing.T) {
	css := readStatic(t, "style.css")
	block := mediaBlock(t, css, "@media (hover: none), (pointer: coarse)")
	if !strings.Contains(block, "min-height: 2.5rem;") {
		t.Error("the coarse-pointer block lost the 2.5rem floor")
	}
	for _, sel := range []string{".chip", ".l-seg > *", ".ap-preset", ".ap-hub", ".ap-samplebtn", ".btn.small"} {
		if !strings.Contains(block, sel) {
			t.Errorf("the coarse-pointer floor no longer covers %s", sel)
		}
	}

	cs := readStatic(t, "contracts.css")
	csBlock := mediaBlock(t, cs, "@media (hover: none), (pointer: coarse)")
	if !strings.Contains(csBlock, "min-height: 2.5rem;") {
		t.Error("contracts.css lost its coarse-pointer 2.5rem floor")
	}
	if !strings.Contains(csBlock, ".cs-copy") {
		t.Error("the contracts coarse-pointer floor no longer covers .cs-copy")
	}

	// Fields, switches, chips and buttons take theirs from the tokens.
	tokens := mediaBlock(t, readStatic(t, "phone.css"), "@media (hover: none), (pointer: coarse)")
	for _, size := range []string{"--control-h-sm: 2.5rem;", "--control-h-lg: 2.5rem;"} {
		if !strings.Contains(tokens, size) {
			t.Errorf("phone.css no longer sets %s on a coarse pointer", size)
		}
	}
}
