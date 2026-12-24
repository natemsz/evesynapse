package fitview

import (
	"strings"

	"evesynapse/internal/fit"
)

// FitModeOption is one mode of the ship in the workbench's mode picker.
type FitModeOption struct {
	TypeID   int64
	Name     string // "Defense"
	Glyph    string // its fg- symbol
	TipLines string // what it gives, serialized for the tooltip
	On       bool
}

// fitModeGlyphs draws each mode: the game's own three, and numbered ones
// for the Anhinga, whose modes the game only numbers.
var fitModeGlyphs = map[string]string{
	"Defense": "mode-defense", "Sharpshooter": "mode-sharpshooter", "Propulsion": "mode-propulsion",
	"Primary": "mode-1", "Secondary": "mode-2", "Tertiary": "mode-3",
}

// FitModeOptions lists a ship's modes for the picker, the one it is in
// marked.
func FitModeOptions(modes []fit.ShipMode, in int64) []FitModeOption {
	out := make([]FitModeOption, 0, len(modes))
	for _, m := range modes {
		glyph := fitModeGlyphs[m.Name]
		if glyph == "" {
			glyph = "mode-1"
		}
		lines := make([]FitTipLine, 0, len(m.Bonuses))
		for _, b := range m.Bonuses {
			lines = append(lines, fitModeTipLine(b))
		}
		out = append(out, FitModeOption{TypeID: m.TypeID, Name: m.Name, Glyph: glyph, TipLines: FitTipLinesString(lines), On: m.TypeID == in})
	}
	return out
}

// fitModeTipLine splits the game's "33.3% bonus to all armor resistances"
// into the bonus and what it is on.
func fitModeTipLine(bonus string) FitTipLine {
	bonus = strings.NewReplacer("|", " ", ";", ",").Replace(strings.TrimSuffix(bonus, "."))
	value, what, ok := strings.Cut(bonus, " ")
	if !ok || !strings.HasSuffix(value, "%") {
		return FitTipLine{Label: bonus}
	}
	return FitTipLine{Label: strings.ToUpper(what[:1]) + what[1:], Value: value}
}
