package uikit

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestEveryPieceIsComplete fails a piece that does not say what it
// becomes without room, or whose example does not draw in each form.
func TestEveryPieceIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Pieces() {
		if seen[p.ID] {
			t.Errorf("%s: two pieces have this id", p.ID)
		}
		seen[p.ID] = true
		if p.Name == "" || p.Says == "" || !slices.Contains(Groups, p.Group) {
			t.Errorf("%s: needs a Name, a Says and a Group from Groups", p.ID)
		}
		if len(p.Narrow) == 0 {
			t.Errorf("%s: has no phone version. Say in Narrow what it becomes without room", p.ID)
		}
		for _, f := range p.Narrow {
			if f.Says == "" {
				t.Errorf("%s: the narrow form %q needs a Says", p.ID, f.Name)
			}
			drawn, err := p.Render(f.Name)
			if err != nil {
				t.Errorf("%s: the example does not draw as %q: %v", p.ID, f.Name, err)
			}
			if f.Name != "" && !strings.Contains(drawn, `data-narrow="`+f.Name+`"`) {
				t.Errorf("%s: the example never writes data-narrow=%q. Put data-narrow=\"{{.Narrow}}\" on it", p.ID, f.Name)
			}
		}
		for _, m := range p.Marks {
			if m.Name == "" || m.Says == "" {
				t.Errorf("%s: the mark %q needs a Name and a Says", p.ID, m.Name)
			}
		}
	}
	files, err := fs.Glob(examples, "examples/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if id := strings.TrimSuffix(filepath.Base(f), ".html"); !seen[id] {
			t.Errorf("examples/%s.html belongs to no piece", id)
		}
	}
}

var (
	cssComment  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	layoutClass = regexp.MustCompile(`\.(l-[a-z0-9-]+)`)
	narrowWord  = regexp.MustCompile(`data-(narrow|col)="([^"{]*)"`)
	colMark     = regexp.MustCompile(`^data-col="([a-z]+)"$`)
)

// TestEveryLayoutClassBelongsToAPiece keeps layout.css and the kit in
// step: a class in the sheet that no piece owns is one nobody can find,
// and an owned class that left the sheet is one that does nothing.
func TestEveryLayoutClassBelongsToAPiece(t *testing.T) {
	inSheet := map[string]bool{}
	for _, m := range layoutClass.FindAllStringSubmatch(readSheet(t, "../app/static/layout.css"), -1) {
		inSheet[m[1]] = true
	}
	owner := map[string]string{}
	for _, p := range Pieces() {
		for _, c := range p.Owns {
			if owner[c] != "" {
				t.Errorf(".%s belongs to both %s and %s", c, owner[c], p.ID)
			}
			owner[c] = p.ID
			if !inSheet[c] {
				t.Errorf("%s owns .%s, which is not in layout.css", p.ID, c)
			}
		}
	}
	for c := range inSheet {
		if owner[c] == "" {
			t.Errorf(".%s is in layout.css and belongs to no piece. Add it to a piece's Owns in internal/uikit", c)
		}
	}
}

// TestTemplatesUseOnlyKnownForms fails a data-narrow or data-col value
// no piece offers: a misspelled one does nothing, and only on a phone.
func TestTemplatesUseOnlyKnownForms(t *testing.T) {
	known := map[string][]string{"col": {"controls"}} // app.js writes "controls" itself
	for _, p := range Pieces() {
		for _, f := range p.Narrow {
			known["narrow"] = append(known["narrow"], f.Name)
		}
		for _, m := range p.Marks {
			if c := colMark.FindStringSubmatch(m.Name); c != nil {
				known["col"] = append(known["col"], c[1])
			}
		}
	}
	checked := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".html" || !strings.Contains(path, "templates") {
			return err
		}
		body, err := os.ReadFile(path) // #nosec G304 -- walks this repository's own templates
		if err != nil {
			return err
		}
		checked++
		for _, m := range narrowWord.FindAllStringSubmatch(string(body), -1) {
			if m[2] == "" || !slices.Contains(known[m[1]], m[2]) {
				t.Errorf("%s: %s is not a form any piece has. /dev/kit/ lists them", path, m[0])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("only %d templates were found", checked)
	}
}

func readSheet(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path) // #nosec G304 -- a fixed file of this repository
	if err != nil {
		t.Fatal(err)
	}
	return cssComment.ReplaceAllString(string(body), "")
}
