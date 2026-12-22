package uikit

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// restyles is how many rules in each page sheet still restyle a shared
// piece. The numbers only go down: a change a page needs becomes a form
// or a mark of the piece (pieces_*.go), where every page can use it.
// Lower a sheet's number when you remove one.
var restyles = map[string]int{
	"admin.css":       1,
	"appraisal.css":   1,
	"baskets.css":     1,
	"battles.css":     7,
	"communities.css": 3,
	"contracts.css":   1,
	"corp.css":        4,
	"fitting.css":     2,
	"fleets.css":      9,
	"home.css":        2,
	"intel.css":       5,
	"items.css":       5,
	"itemsheet.css":   4,
	"jobs.css":        1,
	"killboard.css":   4,
	"killmails.css":   2,
	"lp.css":          3,
	"market.css":      9,
	"markettools.css": 1,
	"mining.css":      1,
	"pi.css":          6,
	"pilot.css":       1,
	"places.css":      1,
	"plan.css":        2,
	"profit.css":      1,
	"trends.css":      2,
	"wallet.css":      2,
}

var (
	cssRule  = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	cssClass = regexp.MustCompile(`\.([a-zA-Z][\w-]*)`)
)

// TestPageSheetsDoNotRestyleMorePieces counts a rule when what it styles
// is a piece itself and it sets a property. Setting the piece's knobs
// (custom properties such as --l-gap) is how a page is meant to adjust
// one, so those do not count, and nor does styling what is inside.
func TestPageSheetsDoNotRestyleMorePieces(t *testing.T) {
	shared := map[string]bool{"is-narrow": true}
	for _, p := range Pieces() {
		for _, c := range p.Owns {
			shared[c] = true
		}
	}
	sheets, err := filepath.Glob("../app/static/*.css")
	if err != nil {
		t.Fatal(err)
	}
	if len(sheets) < 30 {
		t.Fatalf("only %d sheets were found", len(sheets))
	}
	kitSheets := []string{"layout.css", "style.css", "phone.css", "bg.css", "fonts.css"}
	for _, path := range sheets {
		name := filepath.Base(path)
		if slices.Contains(kitSheets, name) {
			continue
		}
		var found []string
		for _, rule := range cssRule.FindAllStringSubmatch(readSheet(t, path), -1) {
			if !setsProperty(rule[2]) {
				continue
			}
			for _, sel := range strings.Split(rule[1], ",") {
				if restylesPiece(strings.TrimSpace(sel), shared) {
					found = append(found, strings.Join(strings.Fields(rule[1]), " "))
					break
				}
			}
		}
		if len(found) > restyles[name] {
			t.Errorf("%s restyles shared pieces in %d rules, and %d is its limit. Add what the page needs to the piece instead. They are:\n\t%s",
				name, len(found), restyles[name], strings.Join(found, "\n\t"))
		}
	}
	for name := range maps.Keys(restyles) {
		if !slices.Contains(sheets, filepath.Join("..", "app", "static", name)) {
			t.Errorf("%s has a limit and is not a sheet", name)
		}
	}
}

// setsProperty reports whether a rule sets anything but custom properties.
func setsProperty(body string) bool {
	for _, decl := range strings.Split(body, ";") {
		if decl = strings.TrimSpace(decl); decl != "" && !strings.HasPrefix(decl, "--") {
			return true
		}
	}
	return false
}

// restylesPiece reports whether the last part of a selector, the thing
// it styles, is one of the kit's classes.
func restylesPiece(sel string, shared map[string]bool) bool {
	last := sel[strings.LastIndexAny(sel, " >+~")+1:]
	if strings.Contains(last, "::") {
		return false
	}
	for _, m := range cssClass.FindAllStringSubmatch(last, -1) {
		if shared[m[1]] {
			return true
		}
	}
	return false
}
