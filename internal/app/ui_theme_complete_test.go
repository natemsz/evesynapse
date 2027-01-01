package app

import (
	"regexp"
	"testing"
)

// TestEveryThemeIsComplete fails a theme that is missing from one of the
// places a theme lives in (FRONTEND.md, "Colors and themes"): it would
// save and then not show, or show with half its colors.
func TestEveryThemeIsComplete(t *testing.T) {
	ids := func(body, pattern string) map[string]bool {
		found := map[string]bool{}
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(body, -1) {
			if len(m) == 3 && m[1] != m[2] {
				t.Errorf("palette %q is paired with swatch %q", m[1], m[2])
			}
			found[m[1]] = true
		}
		return found
	}
	bg := readStatic(t, "bg.css")
	for label, pattern := range map[string]string{
		"palette": `html\[data-scheme="([a-z0-9-]+)"\],\s*\.sw-([a-z0-9-]+)\s*\{\s*--sch-hi:`,
		"status":  `html\[data-scheme="([a-z0-9-]+)"\]\s*\{\s*--recycled:`,
	} {
		found := ids(bg, pattern)
		for _, scheme := range themeSchemes {
			if scheme.ID != "" && !found[scheme.ID] {
				t.Errorf("missing %s for %q in bg.css", label, scheme.ID)
			}
		}
		for id := range found {
			if id != "default" && !validThemeScheme(id) {
				t.Errorf("unknown theme %q in bg.css %s", id, label)
			}
		}
	}
}
