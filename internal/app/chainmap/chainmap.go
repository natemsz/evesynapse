// Package chainmap holds the shared server-rendered view model for
// multi-stage production and reaction chain maps. Both the Reaction
// Planner and the Build Planner populate Map and render it through
// templates/chain_map.html and static/chainmap.css.
package chainmap

import "evesynapse/internal/app/module"

// Finder is what a planner opens with (the "planner-find" and
// "planner-blank" parts): a search for what to plan, the matches for a
// typed name, and items to start from while nothing is planned.
type Finder struct {
	Path    string // the planner's address, which the search goes to
	Param   string // its parameter for what is planned
	Suggest string // where the search box gets its suggestions
	Keep    []Field
	Hint    string // what the empty box says
	Label   string
	Query   string
	Fix     string // the corrected name the matches answer, when Query found nothing
	Matches []module.NavLink
	NoMatch string
	Browse  module.NavLink // the page to pick from instead
	Blank   string         // what a search shows, up to the Browse page's name
	Picks   []*PickList    // items to start from
}

// Field is a setting the search carries along.
type Field struct{ Name, Value string }

// Map is one multi-stage chain rendered left-to-right (target first,
// inputs to the right) on wide containers and stacked vertically on
// narrow containers.
type Map struct {
	Interactive bool // enables click-path highlighting via data-cmap-* attributes
	Stages      []Stage
}

// Stage is one depth column of the chain map.
type Stage struct {
	Depth int
	Label string
	Dense bool
	Cards []Card
}

// Card is one item node inside a Stage.
type Card struct {
	TypeID     int64
	Name       string
	Chip       string // BUILD | REACT | BUY | HAVE
	Tone       string // build | buy | have | risk
	ToggleHref string
	ToggleTo   string
	Flag       string // optional status flag (e.g. RUNNING)
	Cost       string
	Meta       string
	Note       string // optional secondary line (e.g. "Feeds Ferrogel")
	LinkHref   string // optional cross-planner link
	LinkLabel  string
	LinkPI     bool // the link goes to the PI Planner, not the Reaction Planner
	LinkTitle  string
	FeedsIDs   string // comma-separated parent type IDs
	UsesIDs    string // comma-separated input type IDs
	W          string // bar width percent
	BarTone    string // "" (build) | buy | risk
	HideBar    bool
}
