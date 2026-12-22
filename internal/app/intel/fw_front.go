package intel

import (
	"sort"
	"strings"

	"evesynapse/internal/esi"
)

// Faction Warfare in the new style: the two fronts, each militia against
// the one it fights, with the systems closest to changing hands. Shaped
// from the rows handleFW already holds; nothing more is read.

// The militias, by the ids ESI gives their factions.
const (
	fwCaldari  int64 = 500001
	fwMinmatar int64 = 500002
	fwAmarr    int64 = 500003
	fwGallente int64 = 500004
)

// fwHotShown is how many of a front's closest systems its panel lists.
const fwHotShown = 5

// fwFronts are the wars, each a pair of militias.
var fwFronts = [2][2]int64{{fwAmarr, fwMinmatar}, {fwCaldari, fwGallente}}

// fwEnemy is the militia that fights over a faction's systems.
func fwEnemy(id int64) int64 {
	for _, f := range fwFronts {
		switch id {
		case f[0]:
			return f[1]
		case f[1]:
			return f[0]
		}
	}
	return 0
}

// fwClass is a faction's color class.
func fwClass(id int64) string {
	switch id {
	case fwCaldari:
		return "cal"
	case fwMinmatar:
		return "min"
	case fwAmarr:
		return "ama"
	case fwGallente:
		return "gal"
	}
	return ""
}

// AttackerShort and OwnerShort are the first word of a militia's name,
// "Minmatar", for a phone's narrow columns.
func (r fwSystemRow) AttackerShort() string { return firstWord(r.Attacker) }
func (r fwSystemRow) OwnerShort() string    { return firstWord(r.Owner) }

func firstWord(s string) string {
	word, _, _ := strings.Cut(s, " ")
	return word
}

// fwFront is one war: the two militias side by side.
type fwFront struct {
	Left, Right fwFactionCard
	// LeftShare is the left militia's part of the systems the two hold.
	LeftShare, RightShare float64
	Figures               []fwFigure
	Hot                   []fwSystemRow
}

// fwFigure is one line of the comparison; the larger side's bar is full.
type fwFigure struct {
	Label       string
	Left, Right string
	LPct, RPct  float64
}

// shapeFronts fills the view's fronts, the factions outside them, and
// the systems by contest.
func (v *fwView) shapeFronts(stats esi.FWStats, names map[int64]string) {
	raw := map[int64]esi.FWStat{}
	for _, s := range stats {
		raw[s.FactionID] = s
	}
	cards := map[int64]fwFactionCard{}
	for _, c := range v.Factions {
		cards[c.ID] = c
	}
	for i := range v.Systems {
		row := &v.Systems[i]
		if row.AttackerID = fwEnemy(row.OccupierID); row.AttackerID != 0 {
			row.Attacker = factionDisplay(names, row.AttackerID)
			row.AttackerClass = fwClass(row.AttackerID)
		}
	}
	v.ByContest = append([]fwSystemRow(nil), v.Systems...)
	sort.SliceStable(v.ByContest, func(i, j int) bool { return v.ByContest[i].Percent > v.ByContest[j].Percent })

	placed := map[int64]bool{}
	for _, pair := range fwFronts {
		l, okL := cards[pair[0]]
		r, okR := cards[pair[1]]
		if !okL || !okR {
			continue
		}
		placed[pair[0]], placed[pair[1]] = true, true
		a, b := raw[pair[0]], raw[pair[1]]
		f := fwFront{Left: l, Right: r}
		if held := a.SystemsControlled + b.SystemsControlled; held > 0 {
			f.LeftShare = float64(a.SystemsControlled) / float64(held) * 100
			f.RightShare = 100 - f.LeftShare
		}
		line := func(label, lt, rt string, x, y int64) {
			fig := fwFigure{Label: label, Left: lt, Right: rt}
			if most := max(x, y); most > 0 {
				fig.LPct = float64(x) / float64(most) * 100
				fig.RPct = float64(y) / float64(most) * 100
			}
			f.Figures = append(f.Figures, fig)
		}
		line("Pilots", l.Pilots, r.Pilots, a.Pilots, b.Pilots)
		line("Kills yesterday", l.KillsYesterday, r.KillsYesterday, a.Kills.Yesterday, b.Kills.Yesterday)
		line("Kills, 7 days", l.KillsLastWeek, r.KillsLastWeek, a.Kills.LastWeek, b.Kills.LastWeek)
		line("Victory points yesterday", l.VictoryYesterday, r.VictoryYesterday, a.VictoryPoints.Yesterday, b.VictoryPoints.Yesterday)
		line("Victory points, 7 days", l.VictoryLastWeek, r.VictoryLastWeek, a.VictoryPoints.LastWeek, b.VictoryPoints.LastWeek)
		for _, row := range v.ByContest {
			if row.Percent > 0 && (row.OccupierID == pair[0] || row.OccupierID == pair[1]) && len(f.Hot) < fwHotShown {
				f.Hot = append(f.Hot, row)
			}
		}
		v.Fronts = append(v.Fronts, f)
	}
	for _, c := range v.Factions {
		if !placed[c.ID] {
			v.Others = append(v.Others, c)
		}
	}
}
