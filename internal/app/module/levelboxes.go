package module

import (
	"fmt"
	"html/template"
	"strings"
)

// SkillLevels is where a skill stands, for its five level boxes: the
// level trained, the one in training now, and the highest the queue and
// a plan take it to. Zero means none.
type SkillLevels struct {
	Trained, Training, Queued, Planned int
}

// Boxes draws the five level boxes, each in the first state that holds
// it: trained, in training, queued, planned, or empty.
func (l SkillLevels) Boxes() template.HTML {
	label := fmt.Sprintf("Level %d of 5", min(max(l.Trained, 0), 5))
	if l.Training > 0 {
		label += fmt.Sprintf(", training level %d", l.Training)
	}
	if l.Queued > max(l.Trained, l.Training) {
		label += fmt.Sprintf(", queued to level %d", l.Queued)
	}
	if l.Planned > max(l.Trained, l.Training, l.Queued) {
		label += fmt.Sprintf(", planned to level %d", l.Planned)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<span class="lvl" role="img" aria-label="%s">`, label)
	for i := 1; i <= 5; i++ {
		class := ""
		switch {
		case i <= l.Trained && l.Trained >= 5:
			class = "on max"
		case i <= l.Trained:
			class = "on"
		case i == l.Training:
			class = "training"
		case i <= l.Queued:
			class = "queued"
		case i <= l.Planned:
			class = "plan"
		}
		if class == "" {
			b.WriteString("<i></i>")
		} else {
			fmt.Fprintf(&b, `<i class="%s"></i>`, class)
		}
	}
	b.WriteString("</span>")
	return template.HTML(b.String())
}
