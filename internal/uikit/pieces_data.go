package uikit

import (
	"time"

	"evesynapse/internal/app/module"
)

// dataPieces show facts and figures.
var dataPieces = []Piece{
	{
		ID: "stats", Name: "Stats", Group: Data,
		Says: "Figures in tiles of their own, each with a label and a short line under it. Use them when a figure has a state that colors its tile, such as money won or lost, and on Home. Figures that only belong together go in a Split card.",
		Owns: []string{"l-tiles", "l-tiles--cards", "l-tiles--money", "l-tiles--fit", "l-stat", "l-stat-value", "l-stat-sub"},
		Narrow: []Form{
			{"", "Two to a row. With an odd number, the first one takes the whole row."},
			{"figures", "Two to a row, and only the figures: the lines under them go, so the work below starts higher."},
		},
		Marks: []Mark{
			{".l-tiles--cards", "on the row: for panels in place of stats, where each figure needs several lines. They stay one to a row until a pair fits"},
			{".l-tiles--money", "on the row, for ISK won or lost: a tile is lit in the color of its state (.ok, .warn, .hot), or of the sign its figure carries (.pos, .neg)"},
			{".l-tiles--fit", "on the row: as many to a row as the row itself has room for. Use it inside a panel or a side pane. --l-tile is the narrowest one may be"},
			{".warn", "on a stat: the figure in the warning color (.hot for bad, .ok for good, .todo for something that waits for the reader, in the theme's color)"},
			{".pos, .neg", "on a figure or its line: good news in green, bad news in red, in the reader's own colors"},
			{".keep", "on a line under a figure: it stays when the others go"},
			{".on", "on a stat that is a link: this filter is in force, and pressing it again clears it"},
			{".l-stat-value.text", "the figure is words, so it may wrap"},
			{"--l-stat-color", "on a stat: a color that means something on that page, such as a side in a battle"},
			{"--fs-stat", "on the row or a stat: the largest step of the type scale a figure may reach. --l-stat-fit is how fast it grows with its tile, 9cqw unless you set it"},
		},
	},
	{
		ID: "split", Name: "Split card", Group: Data,
		Says: "Figures that belong together, in one block with a divider between them. It measures itself, so it works in a page, a panel or a drawer: up to six stand in one row, seven to ten in two even rows. Give it .l-focus when the page opens with it.",
		Owns: []string{"l-split"},
		Narrow: []Form{
			{"", "Two to a row. With an odd number, the last one takes the whole row."},
			{"figures", "Two to a row, and only the figures: the lines under them go, so the work below starts higher."},
		},
		Marks: []Mark{
			{".l-stat", "each figure is a stat, with the same marks as in Stats. One that is a link fills under the pointer"},
			{".l-focus", "on the card: the bright line along its top, and a faint light in its top left corner. The neutral schemes leave the light out"},
			{"--fs-stat", "on a stat: the largest step of the type scale its figure may reach"},
		},
	},
	{
		ID: "cards", Name: "Picture cards", Group: Data,
		Says: "Things people choose by their look and a few figures: a fit, a rolled module. The top of a card takes its color from the picture, and a press anywhere above its bottom line opens its link.",
		Owns: []string{"l-cards", "l-card", "l-card-wash", "l-card-pic", "l-card-body", "l-card-link", "l-card-more", "l-card-foot", "l-card-icon"},
		Narrow: []Form{
			{"", "As many to a row as there is room for, down to one."},
		},
		Marks: []Mark{
			{".l-card-wash", "in a card: the same picture again, blurred, for the color. Leave it and the picture out for a card without one"},
			{".l-card-more", "in a card: more facts, across its whole width"},
			{".l-card-foot", "in a card: one line of what can be done with it, apart from the card's own link. .l-card-icon stands at its far end"},
			{".yours", "on a card: it is highlighted"},
			{"--l-card", "on the row: the narrowest a card may be, 21rem unless you set it"},
			{"--l-pic", "on the row: the picture's size, 4.5rem unless you set it"},
			{"--l-wash", "on the row: how strong the color is, 0.28 unless you set it. An icon needs more than a ship's picture"},
			{"--l-card-gap", "on the row: the space between the things in a card's last line"},
		},
	},
	{
		ID: "table", Name: "Table", Group: Data,
		Owns: []string{"l-more", "l-row-in"},
		Says: "Rows of data under a header row. It stays a table for as long as its columns fit, and people can sort it by any header.",
		Narrow: []Form{
			{"list", "Each row becomes a title with its facts under it, each with its label. A figure gets a line of its own."},
			{"cards", "Each row becomes a framed card with its facts side by side: two on a phone, as many as fit on a wider page."},
			{"rows", "Each row becomes two or three short lines without labels. Use it for a long list people scan. It has places for a title, two figures, two text columns and two .num columns; mark the rest data-col=\"extra\"."},
			{"strip", "Each row becomes a title with its facts in one line under it. Use it for up to four short figures."},
			{"scroll", "It stays a table and scrolls sideways in its own box. Use it only when people compare across columns, such as an order book."},
		},
		Marks: []Mark{
			{`data-col="title"`, "on a header cell: this column names the row. Without it, the first column does"},
			{`data-col="figure"`, "on a header cell: this column is the headline figure, on the title's line at the right edge"},
			{`data-col="extra"`, "on a header cell: this column is left out when there is no room"},
			{".num", "on a header cell and its cells: figures, aligned right"},
			{".mid", "on a header cell and its cells: a short mark of its own width (a badge, a trend line, a percent change), centered under its heading"},
			{".pos, .neg", "on a cell: good news in green, bad news in red, in the reader's own colors"},
			{".narrow-only", "on text in a cell: it shows only when the table is not a table, such as a unit the header gave"},
			{".wide-only", "on text in a cell: it shows only while the table is a table, such as a second line a phone can do without"},
			{`<th scope="rowgroup">`, "alone in a row, with colspan: it names the rows under it. Give each group its own tbody"},
			{".yours", "on a row: it is highlighted"},
			{"data-long", "on any other list of over 30 entries: on a phone it shows 25 and a Show all button, as a table does by itself"},
			{"data-row-sel", "on a row, with data-sel naming the address of a link in it: the whole row can be clicked"},
			{"data-sort", "on a cell: the plain value to sort by"},
			{"data-nosort", "on the table: people cannot sort it"},
			{"--row-edge", "on a row, with --row-edge-w: a colored edge"},
			{".l-row-in", "on a row that belongs to the one above, like a charge under its gun: it starts further in"},
		},
	},
	{
		ID: "words", Name: "Words and figures", Group: Data,
		Says: "The small parts a block is written with: a picture, a label, a figure and the line under it.",
		Owns: []string{"l-pic", "l-label", "l-fig", "l-sub", "l-dim"},
		Narrow: []Form{
			{"", "Labels and figures stay on one line, and the line under them wraps."},
		},
		Marks: []Mark{
			{".l-pic", "an item's or a pilot's picture on its own ground. --l-pic, on it or around it, is its size"},
			{".l-label", "names a figure or a group"},
			{".l-fig", "a figure on its own. .pos and .neg color it, --l-fig-color gives it another color, and --fs-fig around it is its step of the type scale"},
			{".l-sub", "the small line under a name or a figure"},
			{".l-dim", "quieter text in a line"},
		},
	},
	{
		ID: "facts", Name: "Facts", Group: Data,
		Says: "Names and values, one pair to a line: a table with a th and a td in each row and no header row.",
		Narrow: []Form{
			{"", "Long values wrap in their own column."},
		},
	},
	{
		ID: "meter", Name: "Meter", Group: Data,
		Says: "A thin bar that shows how much of something is used. It goes with the figure it draws, which is what a screen reader reads.",
		Owns: []string{"l-meter", "l-metered", "l-metered--end"},
		Narrow: []Form{
			{"", "The bar moves under its figure when there is no room beside it. It hides in a table's strip form."},
		},
		Marks: []Mark{
			{`{{template "meter" .Pct}}`, "draws the bar, filled from 0 to 100 percent"},
			{".l-metered", "around a figure and its bar: puts them on one line"},
			{".l-metered--end", "on the same: the figure sits at the right edge"},
			{".full", "on the bar: at its limit, in the warning color"},
			{"--l-meter", "on the bar or anything around it: the bar's width. --l-meter-h is its height, --l-meter-gap the space above it"},
			{"--l-meter-fill", "the same way: the bar's color"},
			{"--l-meter-figure", "around a list of them: one width for every figure, so the bars line up"},
		},
	},
	{
		ID: "hours", Name: "Hours of the day", Group: Data,
		Says: "When in the day something happens, in EVE time: a bar an hour, each as tall as its share of the busiest. Build it with module.DayHours from the 24 counts, which returns nil when nothing was counted; module.BusiestHours puts the busiest three into words.",
		Owns: []string{"l-hours", "l-hours-axis"},
		Narrow: []Form{
			{"", "It is as wide as the block it sits in. Its height is --l-hours-h."},
		},
		Data: exampleHours(),
	},
	{
		ID: "training-bar", Name: "Training timeline", Group: Data,
		Says: "The training still ahead of a character, to scale from now on: a segment for each level, dates under it, and a legend. Build it from a module.TrainingBar with module.NewTrainingBar, then Segment, Tick and Key. The kinds are module.TrainingNow, TrainingQueued, TrainingPlanned and TrainingPrereq, each with its own color; CutAt marks a segment drawn shorter than it is.",
		Owns: []string{"l-train", "l-train-ticks"},
		Narrow: []Form{
			{"", "It is as wide as the block it sits in. Tick leaves out a date that would touch another, and shows one that fits only a wider bar only there."},
		},
		Data: exampleTraining(),
	},
	{
		ID: "isk-flow", Name: "ISK flow", Group: Data,
		Says: "What was destroyed and what was lost over time: a column a day or a week, above and below one line. Build it with module.NewISKFlow, add each fight, and draw what Drawn returns. It returns nil when no fight was counted.",
		Owns: []string{"l-flow", "l-flow-key", "l-flow-axis", "l-flow-col", "l-flow-hit", "l-flow-up", "l-flow-down", "l-flow-ticks"},
		Narrow: []Form{
			{"", "It is as wide as the block it sits in, and its height follows."},
		},
		Data: exampleFlow(),
	},
	{
		ID: "levels", Name: "Level boxes", Group: Data,
		Says: "A skill's five levels as boxes: trained, in training, queued, planned (light blue) or none. All of them are gold at level V, in every color scheme. Build them with module.SkillLevels, which also writes them out for a screen reader.",
		Narrow: []Form{
			{"", "They stay on one line."},
		},
		Data: []levelRow{
			{"Trained to V", module.SkillLevels{Trained: 5}},
			{"Level IV in training, V queued", module.SkillLevels{Trained: 3, Training: 4, Queued: 5}},
			{"Planned to IV", module.SkillLevels{Trained: 2, Planned: 4}},
		},
	},
	{
		ID: "pager", Name: "Pager", Group: Data,
		Says: "First, previous, next and last page. Build it with module.BuildPageNav. It draws nothing when there is only one page. With Count set it says how many things the pages hold, also on a single page.",
		Owns: []string{"l-pager", "l-pager-btn", "l-pager-pos", "l-step-ico"},
		Narrow: []Form{
			{"", "It stays on one line."},
		},
		Data: &module.PageNav{Page: 3, Pages: 12, Total: 590, Count: "590 types", FirstHref: "#1", PrevHref: "#2", NextHref: "#4", LastHref: "#12"},
	},
	{
		ID: "local-time", Name: "Local time", Group: Data,
		Says: "The reader's own time next to an EVE time. The browser fills it in, and it stays hidden without JavaScript.",
		Owns: []string{"l-local"},
		Narrow: []Form{
			{"", "It wraps with the text around it."},
		},
		Marks: []Mark{
			{"data-local-time", "the moment, as 2026-12-22T19:00:00Z"},
		},
	},
}

// exampleHours is a pilot who plays in the European evening.
func exampleHours() []module.DayHour {
	return module.DayHours([24]int64{2, 0, 0, 0, 0, 0, 0, 1, 0, 0, 2, 3, 1, 0, 2, 4, 6, 9, 14, 21, 18, 11, 6, 3})
}

// exampleTraining is a queue of two levels and a plan behind it.
func exampleTraining() *module.TrainingBar {
	bar := module.NewTrainingBar("Jan 7")
	bar.Segment(module.TrainingNow, 0, 140, "Mechanics V, 1d 15h")
	bar.Segment(module.TrainingQueued, 140, 360, "Gunnery IV, 4d 5h")
	bar.Segment(module.TrainingPrereq, 500, 180, "Engineering IV, 2d 2h")
	bar.Segment(module.TrainingPlanned, 680, 320, "Shield Operation V, 3d 18h")
	bar.Tick(140, "Dec 28")
	bar.Tick(500, "Jan 1")
	bar.Key(module.TrainingNow, "In training")
	bar.Key(module.TrainingQueued, "In the queue")
	bar.Key(module.TrainingPlanned, "This plan")
	bar.Key(module.TrainingPrereq, "Prerequisites in it")
	return bar
}

// exampleFlow is a fortnight with a good weekend and a bad evening.
func exampleFlow() *module.ISKFlow {
	now := time.Now()
	flow := module.NewISKFlow(now, 14, 1)
	flow.Add(now.AddDate(0, 0, -8), 1.2e9, 3.1e8)
	flow.Add(now.AddDate(0, 0, -7), 2.4e9, 9e7)
	flow.Add(now.AddDate(0, 0, -2), 0, 1.6e9)
	flow.Add(now, 4e8, 0)
	return flow.Drawn()
}

// levelRow is one skill of the level boxes' example.
type levelRow struct {
	Name   string
	Levels module.SkillLevels
}
