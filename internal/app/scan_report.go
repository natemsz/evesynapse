package app

import (
	"cmp"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strconv"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// What a scan's page is made of (scans.go stores the reading): the figures
// at its head and, for a d-scan, one list that has every ship type once and
// the rest of the scan beside it.

// scanFigure is one figure at the head of a reading. Its line says how the
// figure splits.
type scanFigure struct {
	Label, Value, Sub string
	Hot               bool
}

// scanThings is one kind of thing on a d-scan besides its ships.
type scanThings struct {
	Title string
	Count int
	Rows  []scanCount
}

// scanShips is a d-scan's ship list as the reader asked for it.
type scanShips struct {
	Show, By        []module.NavLink
	OnGrid, OffGrid bool // the counts it shows
	Groups          []scanShipGroup
}

type scanShipGroup struct {
	Name  string
	N     int
	Pct   int // of the ships listed
	Value string
	Rows  []scanShipRow
	worth float64
}

// scanShipRow is one ship type. The widths are its counts against those of
// the most common type.
type scanShipRow struct {
	ID          int64
	Name, Class string
	Grid, Off   int
	GridW, OffW float64
	Value       template.HTML // "" without a price
	Worth       float64
}

var (
	scanShipSides  = module.Options{{Value: "", Label: "All"}, {Value: "grid", Label: "On grid"}, {Value: "off", Label: "Off grid"}}
	scanShipGroups = module.Options{{Value: "role", Label: "By role"}, {Value: "size", Label: "By size"}, {Value: "class", Label: "By class"}}
)

// GridText says which side of the grid line a count is on.
func (c scanCount) GridText() string {
	switch {
	case c.N == 0:
		return ""
	case c.Grid == 0:
		return "off grid"
	case c.Grid == c.N:
		return "on grid"
	}
	return fmt.Sprintf("%d on grid, %d off", c.Grid, c.N-c.Grid)
}

// GridText is a row's counts in words, where there is no room for columns.
func (r scanShipRow) GridText() string {
	switch {
	case r.Grid == 0:
		return fmt.Sprintf("%d off grid", r.Off)
	case r.Off == 0:
		return fmt.Sprintf("%d on grid", r.Grid)
	}
	return fmt.Sprintf("%d on grid, %d off", r.Grid, r.Off)
}

// scanFigures are the figures at the head of a reading.
func scanFigures(v *scanPageView) []scanFigure {
	r := v.Result
	count := func(label string, n int) scanFigure { return scanFigure{Label: label, Value: strconv.Itoa(n)} }
	var figures []scanFigure
	switch {
	case r.DScan != nil:
		d := r.DScan
		types := count("Ships", d.Ships)
		types.Sub = humanize.Plural(len(d.Types), "type")
		grid := count("On grid", d.ShipsGrid)
		grid.Sub, grid.Hot = fmt.Sprintf("%d off grid", d.Ships-d.ShipsGrid), d.ShipsGrid > 0
		figures = append(figures, types, grid)
		part := func(name string, groups []scanCount) {
			var c scanCount
			if i := slices.IndexFunc(groups, func(g scanCount) bool { return g.Name == name }); i >= 0 {
				c = groups[i]
			}
			f := count(name, c.N)
			f.Sub = c.GridText()
			figures = append(figures, f)
		}
		roles := rollupCounts(d.Types, scanRole)
		part("Logistics", roles)
		part("Interdiction", roles)
		part("Capitals", rollupCounts(d.Types, scanHullClass))
		if d.Value > 0 {
			figures = append(figures, scanFigure{Label: "Hull value", Value: humanize.ISKCompact(d.Value), Sub: fmt.Sprintf("%d of %d priced", d.PricedShips, d.Ships)})
		}
	case r.Local != nil:
		killers := count("With kills in 30 days", len(v.Killers))
		killers.Hot = len(v.Killers) > 0
		figures = append(figures, count("Pilots", len(r.Local.Pilots)), count("Groups", len(r.Local.Alliances)), killers)
		if n := len(r.Local.Unknown); n > 0 {
			figures = append(figures, count("Not found", n))
		}
	case r.Fleet != nil:
		figures = append(figures, count("Members", len(r.Fleet.Members)), count("Ship classes", len(r.Fleet.Classes)), count("Systems", len(r.Fleet.Systems)))
	case r.Probe != nil:
		open := count("Not fully scanned", r.Probe.Unresolved)
		open.Hot = r.Probe.Unresolved > 0
		figures = append(figures, count("Signatures", len(r.Probe.Sigs)), open)
	}
	return figures
}

// scanShipList lists a d-scan's ships, the most common first: ?ships= keeps
// one side of the grid line, ?by= picks the groups.
func scanShipList(d *dscanReading, page string, q url.Values) *scanShips {
	side, by := scanShipSides.Known(q.Get("ships")), scanShipGroups.Known(q.Get("by"))
	href := func(side, by string) string {
		q := url.Values{}
		if side != "" {
			q.Set("ships", side)
		}
		if by != scanShipGroups[0].Value {
			q.Set("by", by)
		}
		if len(q) == 0 {
			return page
		}
		return page + "?" + q.Encode()
	}
	list := &scanShips{OnGrid: side != "off", OffGrid: side != "grid",
		Show: scanShipSides.Links(side, func(v string) string { return href(v, by) }),
		By:   scanShipGroups.Links(by, func(v string) string { return href(side, v) }),
	}
	for i, n := range []int{d.Ships, d.ShipsGrid, d.Ships - d.ShipsGrid} {
		list.Show[i].Count = strconv.Itoa(n)
	}
	group := map[string]func(scanCount) string{"role": scanRole, "size": scanHullClass, "class": func(c scanCount) string { return c.Class }}[by]

	ships, most := 0, 1
	at := map[string]int{}
	for _, c := range d.Types {
		row := scanShipRow{ID: c.ID, Name: c.Name, Class: c.Class, Grid: c.Grid, Off: c.N - c.Grid}
		if !list.OnGrid {
			row.Grid = 0
		}
		if !list.OffGrid {
			row.Off = 0
		}
		n := row.Grid + row.Off
		if n == 0 {
			continue
		}
		name := group(c)
		i, ok := at[name]
		if !ok {
			i = len(list.Groups)
			at[name] = i
			list.Groups = append(list.Groups, scanShipGroup{Name: name})
		}
		g := &list.Groups[i]
		if p, ok := d.Prices[c.ID]; ok {
			row.Worth = p.Unit * float64(n)
			row.Value = scanHullValue(p, row.Worth)
			g.worth += row.Worth
		}
		g.N += n
		g.Rows = append(g.Rows, row)
		ships, most = ships+n, max(most, n)
	}
	slices.SortStableFunc(list.Groups, func(a, b scanShipGroup) int { return cmp.Compare(b.N, a.N) })
	for i := range list.Groups {
		g := &list.Groups[i]
		g.Pct = g.N * 100 / ships
		if g.worth > 0 {
			g.Value = humanize.ISKCompact(g.worth)
		}
		slices.SortStableFunc(g.Rows, func(a, b scanShipRow) int { return cmp.Compare(b.Grid+b.Off, a.Grid+a.Off) })
		for j := range g.Rows {
			g.Rows[j].GridW, g.Rows[j].OffW = sharePct(g.Rows[j].Grid, most), sharePct(g.Rows[j].Off, most)
		}
	}
	return list
}

// scanHullValue is what a row's hulls are worth, over the price of one and
// where it is from. A price that was estimated carries its date.
func scanHullValue(p scanTypePrice, worth float64) template.HTML {
	note := esi.FormatISK(p.Unit) + " ISK each. " + scanTierLabel(p.Tier)
	if (p.Tier == module.AppraisalTierEstimate || p.Tier == module.AppraisalTierFallback) && !p.AsOf.IsZero() {
		note += ", " + p.AsOf.Format("2006-01-02")
	}
	return module.PriceNoted(humanize.ISKCompact(worth), template.HTML(`<span class="spark-note">`+template.HTMLEscapeString(note)+`</span>`), "")
}

// scanAround lists what a d-scan shows besides ships.
func scanAround(d *dscanReading) []scanThings {
	var out []scanThings
	add := func(title string, rows []scanCount) {
		if len(rows) == 0 {
			return
		}
		t := scanThings{Title: title, Rows: rows}
		for _, c := range rows {
			t.Count += c.N
		}
		out = append(out, t)
	}
	add("Structures", d.Structures)
	add("Deployables", d.Deployables)
	add("Drones", d.DroneTypes)
	add("Fighters", d.FighterTypes)
	add("Other objects", d.Objects)
	return out
}
