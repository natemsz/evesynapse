package app

import (
	"io/fs"
	"strings"
	"testing"
)

// boxClasses renders skillLevel and returns the class of each of
// the five boxes in order ("" for untrained/dark).
func boxClasses(t *testing.T, trained, next int, state string) []string {
	t.Helper()
	html := string(skillLevel(trained, next, state))
	// Split on "<i" markers; each box is <i> or <i class="...">.
	parts := strings.Split(html, "<i")
	if len(parts) != 6 {
		t.Fatalf("expected 5 boxes, got %d in %q", len(parts)-1, html)
	}
	out := make([]string, 5)
	for i := 0; i < 5; i++ {
		p := parts[i+1]
		if strings.HasPrefix(p, ` class="`) {
			end := strings.Index(p[8:], `"`)
			out[i] = p[8 : 8+end]
		} else {
			out[i] = ""
		}
	}
	return out
}

func eqClasses(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Skill trained to 3, levels 4 and 5 queued.
// The level-5 queue row must show 1-3 trained and 4-5 queued.
func TestSkillLevelQueuedRowShowsOwnLevelRange(t *testing.T) {
	got := boxClasses(t, 3, 5, "queued")
	want := []string{"on", "on", "on", "queued", "queued"}
	if !eqClasses(got, want) {
		t.Fatalf("queued row: got %v want %v", got, want)
	}
}

// Training Power Grid to V from scratch, five
// queue rows. Each row must show queued only up to its own level,
// not all five boxes blue on every row.
func TestSkillLevelQueuedRowOnlyToOwnLevel(t *testing.T) {
	for lvl := 1; lvl <= 5; lvl++ {
		got := boxClasses(t, 0, lvl, "queued")
		want := make([]string, 5)
		for i := 0; i < lvl; i++ {
			want[i] = "queued"
		}
		if !eqClasses(got, want) {
			t.Fatalf("queued row level %d: got %v want %v", lvl, got, want)
		}
	}
}

// The training row pulses only the level actually training,
// never a later queued level.
func TestSkillLevelTrainingPulsesOwnLevel(t *testing.T) {
	got := boxClasses(t, 3, 4, "training")
	want := []string{"on", "on", "on", "training", ""}
	if !eqClasses(got, want) {
		t.Fatalf("training row: got %v want %v", got, want)
	}
}

// TestMapJumpRendersCanonicalIconAndEscapesName renders the shared mini-map icon link for a solar system,
// escapes the system name in attributes, and returns empty when the
// system ID is missing.
func TestMapJumpRendersCanonicalIconAndEscapesName(t *testing.T) {
	if got := mapJump(0, "Jita"); got != "" {
		t.Fatalf("mapJump(0, Jita) = %q, want empty", got)
	}
	if got := mapJump(-1, "Jita"); got != "" {
		t.Fatalf("mapJump(-1, Jita) = %q, want empty", got)
	}
	got := string(mapJump(30000142, `Jita <"4">`))
	want := `<a class="map-jump" href="/map/?system=30000142" title="Open Jita &lt;&#34;4&#34;&gt; on the map" aria-label="Open Jita &lt;&#34;4&#34;&gt; on the map"><svg aria-hidden="true"><use href="#ico-map-mini"/></svg></a>`
	if got != want {
		t.Fatalf("mapJump = %q, want %q", got, want)
	}
	unnamed := string(mapJump(30000142, ""))
	if !strings.Contains(unnamed, `title="Open on the map"`) || !strings.Contains(unnamed, `aria-label="Open on the map"`) {
		t.Fatalf("mapJump with empty name = %q, want generic accessible label", unnamed)
	}
}

// Inline map-jump links in templates must go through the shared
// mapJump helper so every page wears the same #ico-map-mini icon
// and accessible label without drifting.
func TestTemplatesUseSharedMapJumpHelper(t *testing.T) {
	err := fs.WalkDir(templatesFS, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		raw, err := fs.ReadFile(templatesFS, path)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), `class="map-jump"`) {
			t.Errorf("%s hand-codes class=\"map-jump\"; use the shared {{mapJump id name}} helper instead", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}

// TestSignedColorsOnlyGainsAndLosses: an amount takes its color from its
// sign on every page, and nothing else does.
func TestSignedColorsOnlyGainsAndLosses(t *testing.T) {
	for text, want := range map[string]string{
		"-344.99 M ISK": "neg", "−1.2%": "neg", "+0.4 ISK": "pos", "1,250.00": "pos",
		"0.00 ISK": "", "-0.0%": "", "+0": "", "—": "", "": "", "not known": "",
	} {
		if got := signClass(text); got != want {
			t.Errorf("signClass(%q) = %q, want %q", text, got, want)
		}
	}
	got := signed("in +581.42 M, out -904.42 M, 2025-12-26 <Tama-1>, 12.0%")
	want := `in <span class="pos">+581.42 M</span>, out <span class="neg">-904.42 M</span>, 2025-12-26 &lt;Tama-1&gt;, 12.0%`
	if string(got) != want {
		t.Errorf("signed text is %s, want %s", got, want)
	}
}
