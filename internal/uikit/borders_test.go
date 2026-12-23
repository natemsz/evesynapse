package uikit

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	lineDecl  = regexp.MustCompile(`(?:^|[;\s])((?:border|outline)[a-z-]*\s*:[^;]*)`)
	fixedGray = regexp.MustCompile(`(?i)#(?:000|111|222|333|444|555|666|777|888|999|aaa|bbb|ccc|ddd|eee|fff|[0-9a-f]{6})\b`)
)

// TestLinesUseSharedColors fails a border or an outline drawn in a fixed
// gray. A fixed gray fits one theme: --hairline (around a block, between
// rows) and --glass-edge (around what people press or type in) follow
// the theme.
func TestLinesUseSharedColors(t *testing.T) {
	// A ring in the page's own color, cut out of a portrait.
	cutOut := map[string]bool{".pilot .dot": true}
	sheets, err := filepath.Glob("../app/static/*.css")
	if err != nil {
		t.Fatal(err)
	}
	if len(sheets) < 30 {
		t.Fatalf("only %d sheets were found", len(sheets))
	}
	for _, path := range sheets {
		for _, rule := range cssRule.FindAllStringSubmatch(readSheet(t, path), -1) {
			sel := strings.Join(strings.Fields(rule[1]), " ")
			if cutOut[sel] {
				continue
			}
			for _, d := range lineDecl.FindAllStringSubmatch(rule[2], -1) {
				for _, c := range fixedGray.FindAllString(d[1], -1) {
					if isGray(c) {
						t.Errorf("%s: %s draws a line in %s. Use var(--hairline) around a block or between rows, or var(--glass-edge) around a control", filepath.Base(path), sel, c)
					}
				}
			}
		}
	}
}

// isGray reports whether a hex color has as much red as green as blue.
func isGray(c string) bool {
	c = strings.ToLower(strings.TrimPrefix(c, "#"))
	return len(c) == 3 || (c[:2] == c[2:4] && c[:2] == c[4:])
}
