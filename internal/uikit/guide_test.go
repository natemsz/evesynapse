package uikit

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"evesynapse/internal/app"
)

var update = flag.Bool("update", false, "write the kit's reference into FRONTEND.md")

const (
	guidePath = "../../FRONTEND.md"
	kitStart  = "<!-- kit:start. Written from internal/uikit by: go test ./internal/uikit -run TestGuideListsTheKit -update -->\n"
	kitEnd    = "<!-- kit:end -->\n"
)

// TestGuideListsTheKit keeps the reference in FRONTEND.md the same as
// the declarations. After changing a piece, run it once with -update.
func TestGuideListsTheKit(t *testing.T) {
	guide := readGuide(t)
	before, rest, ok := strings.Cut(guide, kitStart)
	listed, after, ok2 := strings.Cut(rest, kitEnd)
	if !ok || !ok2 {
		t.Fatal("FRONTEND.md has lost its kit:start or kit:end line")
	}
	want := reference()
	if listed == want {
		return
	}
	if !*update {
		t.Fatal("FRONTEND.md does not match the kit. Run: go test ./internal/uikit -run TestGuideListsTheKit -update")
	}
	if err := os.WriteFile(guidePath, []byte(before+kitStart+want+kitEnd+after), 0o644); err != nil { // #nosec G306 -- the repository's own guide
		t.Fatal(err)
	}
}

// reference is every piece as FRONTEND.md lists it.
func reference() string {
	var b strings.Builder
	for _, group := range Groups {
		fmt.Fprintf(&b, "\n### Kit: %s\n", group)
		for _, p := range Pieces() {
			if p.Group != group {
				continue
			}
			fmt.Fprintf(&b, "\n**%s** (`/dev/kit/%s`). %s\n", p.Name, p.ID, p.Says)
			if p.Narrow[0].Name == "" {
				fmt.Fprintf(&b, "With less room: %s\n", lowerFirst(p.Narrow[0].Says))
			}
			if changes := p.Changes(); len(changes) > 0 {
				b.WriteString("\n")
				for _, m := range changes {
					fmt.Fprintf(&b, "- `%s`: %s\n", m.Name, m.Says)
				}
			}
		}
	}
	return b.String() + "\n"
}

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

// TestGuidePageDraws draws the page the guide tells a newcomer to copy.
func TestGuidePageDraws(t *testing.T) {
	_, rest, ok := strings.Cut(readGuide(t), "## Build a page\n")
	_, page, ok2 := strings.Cut(rest, "```html\n")
	page, _, ok3 := strings.Cut(page, "```\n")
	if !ok || !ok2 || !ok3 {
		t.Fatal("FRONTEND.md has no page to copy under Build a page")
	}
	ts, err := app.ParseKitExample(fstest.MapFS{"page.html": {Data: []byte(page)}}, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	type note struct {
		Title, Place, Written string
		Jumps                 int
	}
	for _, notes := range [][]note{nil, {{"Buy fuel", "Jita", "2 hours ago", 12}}} {
		var out strings.Builder
		if err := ts.ExecuteTemplate(&out, "content", map[string]any{"Notes": notes}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `class="l-page"`) || strings.Contains(out.String(), "Buy fuel") != (notes != nil) {
			t.Errorf("the page drew %d notes as:\n%s", len(notes), out.String())
		}
	}
}

func readGuide(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
