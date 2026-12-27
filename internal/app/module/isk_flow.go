package module

import (
	"fmt"
	"math"
	"time"

	"evesynapse/internal/humanize"
)

// ISKFlow is a chart of ISK destroyed and lost over time (the "isk-flow"
// part): a column for each span of days, what was destroyed above the line
// and what was lost below it, both on one scale.
type ISKFlow struct {
	Columns         []ISKFlowColumn
	Destroyed, Lost string
	Busiest         string // "Busiest day Nov 2", "" when nothing has a price
	Width           int

	start time.Time
	days  int  // how many each column covers
	some  bool // a fight was counted
}

type ISKFlowColumn struct {
	X     int
	UpY   int    // top of the destroyed bar
	Up    int    // its height
	Down  int    // the lost bar's height
	Label string // "Nov 2", or "Nov 2 to Nov 8"
	Title string
	Tick  string // the day under the axis, on the first, middle and last column

	destroyed, lost float64
}

// The chart's own units: the line runs at iskFlowBase of a height of 64.
const (
	iskFlowStep = 20
	iskFlowBar  = 12
	iskFlowBase = 32
	iskFlowHalf = 30 // the highest bar, on either side of the line
)

// NewISKFlow is an empty chart whose last column ends today.
func NewISKFlow(now time.Time, columns, days int) *ISKFlow {
	today := now.UTC().Truncate(24 * time.Hour)
	return &ISKFlow{Columns: make([]ISKFlowColumn, columns), start: today.AddDate(0, 0, 1-columns*days), days: days}
}

// Add counts one fight. One from before the chart starts is left out.
func (f *ISKFlow) Add(at time.Time, destroyed, lost float64) {
	i := int(at.Sub(f.start)/(24*time.Hour)) / f.days
	if at.Before(f.start) || i >= len(f.Columns) {
		return
	}
	f.some = true
	f.Columns[i].destroyed += destroyed
	f.Columns[i].lost += lost
}

// Drawn lays the bars out. It is nil when no fight was counted.
func (f *ISKFlow) Drawn() *ISKFlow {
	if !f.some {
		return nil
	}
	var destroyed, lost, peak float64
	for _, c := range f.Columns {
		destroyed += c.destroyed
		lost += c.lost
		peak = max(peak, c.destroyed, c.lost)
	}
	bar := func(v float64) int {
		if v <= 0 {
			return 0
		}
		return max(2, int(math.Round(v/peak*iskFlowHalf))) // a small one keeps a sliver
	}
	span := "day"
	if f.days == 7 {
		span = "week"
	}
	for i := range f.Columns {
		c := &f.Columns[i]
		day := f.start.AddDate(0, 0, i*f.days)
		c.Label = day.Format("Jan 2")
		if i == 0 || i == len(f.Columns)/2 || i == len(f.Columns)-1 {
			c.Tick = c.Label
		}
		if f.days > 1 {
			c.Label += " to " + day.AddDate(0, 0, f.days-1).Format("Jan 2")
		}
		c.X = i*iskFlowStep + (iskFlowStep-iskFlowBar)/2
		c.Up, c.Down = bar(c.destroyed), bar(c.lost)
		c.UpY = iskFlowBase - c.Up
		c.Title = fmt.Sprintf("%s: %s ISK destroyed, %s ISK lost", c.Label, humanize.ISKCompact(c.destroyed), humanize.ISKCompact(c.lost))
		if peak > 0 && f.Busiest == "" && max(c.destroyed, c.lost) == peak {
			f.Busiest = "Busiest " + span + " " + c.Label
		}
	}
	f.Destroyed, f.Lost = humanize.ISKCompact(destroyed), humanize.ISKCompact(lost)
	f.Width = len(f.Columns) * iskFlowStep
	return f
}
