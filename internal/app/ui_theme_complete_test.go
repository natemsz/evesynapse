package app

import (
	"regexp"
	"testing"
)

// TestEveryThemeIsComplete fails a theme that is missing from one of the
// places a theme lives in (FRONTEND.md, "Colors and themes"): it would
// save and then not show, or show with half its colors.
func TestEveryThemeIsComplete(t *testing.T) {
	picker, err := templatesFS.ReadFile("templates/themepicker.html")
	if err != nil {
		t.Fatal(err)
	}
	signup := map[string]bool{}
	for _, s := range signupThemeSchemes {
		signup[s.ID] = true
	}
	ids := func(body, pattern string) map[string]bool {
		found := map[string]bool{}
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(body, -1) {
			found[m[1]] = true
		}
		return found
	}
	bg := readStatic(t, "bg.css")
	places := []struct {
		name string
		has  map[string]bool
		// offeredOnly is a place that needs no line for a theme that is
		// not offered.
		offeredOnly bool
	}{
		{"bg.css, the line that starts with --sch-hi", ids(bg, `html\[data-scheme="([a-z0-9-]+)"\] \{ --sch-hi:`), false},
		{"bg.css, the line that starts with --recycled", ids(bg, `html\[data-scheme="([a-z0-9-]+)"\] \{ --recycled:`), true},
		{"bg.css, its .sw- swatch", ids(bg, `\.sw-([a-z0-9-]+) \{`), false},
		{"boot.js, the check of the saved theme", ids(readStatic(t, "boot.js"), `savedScheme === "([a-z0-9-]+)"`), false},
		{"app.js, the check of the saved theme", ids(readStatic(t, "app.js"), `savedScheme === "([a-z0-9-]+)"`), false},
		{"templates/themepicker.html", ids(string(picker), `data-scheme-row="([a-z0-9-]+)"`), true},
		{"signupThemeSchemes in link_page.go", signup, true},
	}
	// Works where it is saved, and is not offered: its colors are the
	// standard look's, the status colors included.
	notOffered := map[string]bool{"minmatar-v3": true}
	for _, place := range places {
		for id := range themeSchemes {
			if !place.has[id] && !(place.offeredOnly && notOffered[id]) {
				t.Errorf("the theme %q is missing from %s", id, place.name)
			}
		}
		for id := range place.has {
			if id != "" && id != "default" && !themeSchemes[id] {
				t.Errorf("%s has the theme %q, which themeSchemes in ui_theme.go does not", place.name, id)
			}
		}
	}
}
