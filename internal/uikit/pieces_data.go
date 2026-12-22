package uikit

import "evesynapse/internal/app/module"

// dataPieces show facts and figures.
var dataPieces = []Piece{
	{
		ID: "stats", Name: "Stats", Group: Data,
		Says: "A row of headline figures, each with a label and a short line under it.",
		Owns: []string{"l-tiles", "l-tiles--cards", "l-stat", "l-stat-value", "l-stat-sub"},
		Narrow: []Form{
			{"", "Two to a row. With an odd number, the first one takes the whole row."},
		},
		Marks: []Mark{
			{".l-tiles--cards", "on the row: for taller cards that hold several lines, which stay one to a row until a pair fits"},
			{".warn", "on a stat: the figure in the warning color (.hot for bad, .ok for good)"},
			{".on", "on a stat that is a link: this filter is in force"},
			{".l-stat-value.text", "the figure is words, so it may wrap"},
		},
	},
	{
		ID: "table", Name: "Table", Group: Data,
		Says: "Rows of data under a header row. It stays a table for as long as its columns fit, and people can sort it by any header.",
		Narrow: []Form{
			{"list", "Each row becomes a title with its facts under it, each with its label. A figure gets a line of its own."},
			{"cards", "Each row becomes a framed card with its facts in boxes, two across."},
			{"rows", "Each row becomes two or three short lines without labels. Use it for a long list people scan."},
			{"strip", "Each row becomes a title with its facts in one line under it. Use it for up to four short figures."},
			{"scroll", "It stays a table and scrolls sideways in its own box. Use it only when people compare across columns, such as an order book."},
		},
		Marks: []Mark{
			{`data-col="title"`, "on a header cell: this column names the row. Without it, the first column does"},
			{`data-col="figure"`, "on a header cell: this column is the headline figure, on the title's line at the right edge"},
			{`data-col="extra"`, "on a header cell: this column is left out when there is no room"},
			{".num", "on a header cell and its cells: figures, aligned right"},
			{".pos, .neg", "on a cell: good news in green, bad news in red, in the reader's own colors"},
			{".narrow-only", "on text in a cell: it shows only when the table is not a table, such as a unit the header gave"},
			{".yours", "on a row: it is highlighted"},
			{"data-row-sel", "on a row, with data-sel naming the address of a link in it: the whole row can be clicked"},
			{"data-sort", "on a cell: the plain value to sort by"},
			{"data-nosort", "on the table: people cannot sort it"},
			{"--row-edge", "on a row, with --row-edge-w: a colored edge"},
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
		Says: "A thin bar that shows how much of something is used.",
		Owns: []string{"l-meter"},
		Narrow: []Form{
			{"", "It takes the width it is given. It hides in a table's strip form."},
		},
		Marks: []Mark{
			{".full", "the bar in the warning color"},
			{"width", "on the rect: the share filled, from 0 to 100"},
		},
	},
	{
		ID: "pager", Name: "Pager", Group: Data,
		Says: "First, previous, next and last page. Build it with module.BuildPageNav. It draws nothing when there is only one page.",
		Owns: []string{"l-pager", "l-pager-btn", "l-pager-pos"},
		Narrow: []Form{
			{"", "It stays on one line."},
		},
		Data: &module.PageNav{Page: 3, Pages: 12, Total: 590, FirstHref: "#1", PrevHref: "#2", NextHref: "#4", LastHref: "#12"},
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
