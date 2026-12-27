package uikit

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	cssRule  = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	cssClass = regexp.MustCompile(`\.([a-zA-Z][\w-]*)`)
)

// TestPageSheetsDoNotRestylePieces fails a page sheet that changes how a
// shared piece looks: the next change to the piece would miss that page.
// What a page needs becomes a form or a mark of the piece (pieces_*.go),
// where every page can use it.
//
// A rule counts when what it styles is a piece itself and it sets a
// property. Setting the piece's knobs (custom properties such as
// --l-gap) is how a page is meant to adjust one, so those do not count,
// and nor does styling what is inside.
func TestPageSheetsDoNotRestylePieces(t *testing.T) {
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
			for sel := range strings.SplitSeq(rule[1], ",") {
				if restylesPiece(strings.TrimSpace(sel), shared) {
					found = append(found, strings.Join(strings.Fields(rule[1]), " "))
					break
				}
			}
		}
		if len(found) > 0 {
			t.Errorf("%s restyles shared pieces in %d rules. Add what the page needs to the piece instead. They are:\n\t%s",
				name, len(found), strings.Join(found, "\n\t"))
		}
	}
}

// setsProperty reports whether a rule sets anything but custom properties.
func setsProperty(body string) bool {
	for decl := range strings.SplitSeq(body, ";") {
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
