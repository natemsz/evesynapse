package uikit

// pagePieces hold a page together.
var pagePieces = []Piece{
	{
		ID: "page", Name: "Page", Group: Page,
		Says: "The box every page body goes in. Everything inside it sizes itself from this box, never from the window.",
		Owns: []string{"l-page", "l-root"},
		Narrow: []Form{
			{"", "Its parts stack in one column, in the order they are written."},
		},
		Marks: []Mark{
			{".l-root", "on a part: it steps aside on a phone once the reader opens something in a console, so the next screen starts at its top"},
		},
	},
	{
		ID: "page-head", Name: "Page head", Group: Page,
		Says: "The first lines of a page: the pilot or scope picker, one line that sums the page up, and the main action.",
		Owns: []string{"l-head", "l-head-title", "l-head-pick", "l-head-sum", "l-head-act", "l-subtab-note-fallback"},
		Narrow: []Form{
			{"", "The picker and the action share the first row, and the summary runs under them. Without a picker, the summary and the action share the row."},
		},
		Marks: []Mark{
			{".l-head-title", "a page about one named thing says its name here"},
			{".l-head-pick", "holds the picker; it hides itself while it is empty"},
			{".l-head-sum", "the one-line summary"},
			{".l-head-act", "holds the main action and sits at the far end"},
			{".l-subtab-note-fallback", "repeats a tab's note in the page on a phone, where the tab row has no room for it"},
		},
	},
	{
		ID: "panel", Name: "Panel", Group: Page,
		Says: "The standard solid block. Put one section of the page in each, and do not nest them. It lies flat; raise one only when it should stand out, by one of three steps. It has no margin of its own: put it in the page, a stack or a grid, which space it.",
		Owns: []string{"l-panel", "l-lift", "l-glow", "l-focus", "l-flat", "l-panel-head", "l-panel-foot", "l-keepcase", "l-note"},
		Narrow: []Form{
			{"", "It takes the full width. The heading row's link or tabs move under the heading when both do not fit."},
		},
		Marks: []Mark{
			{".l-lift", "raised: lit from above, darker toward its foot, with a shadow under it"},
			{".l-glow", "raised, with a light inside its top right corner"},
			{".l-focus", "raised, with that light and a bright line along its top: the one block a page starts with. The three work on any block: a panel, a subject, a filter bar, a split card, or a row of tiles, where each tile takes it"},
			{".l-flat", "takes the light off again, on a block or a row of tiles, for a page that is already full of blocks: a plain border, and a block with .l-focus keeps only its line"},
			{"--edge-light", "on a raised block: the color of its light and its line, for a state. Without it the light is neutral and the line is the theme's"},
			{".l-panel-head", "the heading row: the heading, then its link, note or tabs at the far end. Put things that stay next to the heading in an .l-cluster with it"},
			{".l-panel-foot", "the last row: a note, then its pages or links at the far end"},
			{".l-keepcase", "on a heading that is an item, pilot or place name: it keeps the case the game writes it in"},
			{".l-note", "a sentence at the foot: how a figure is worked out"},
		},
	},
	{
		ID: "subject", Name: "Subject", Group: Page,
		Says: "The one thing a page is about: its picture, its name, what it is and where to go from here. It opens the page, and its figures follow it as Stats.",
		Owns: []string{"l-subject", "l-subject-id"},
		Narrow: []Form{
			{"", "The picture gets smaller and the text wraps beside it."},
		},
		Marks: []Mark{
			{".l-pic", "the picture. --l-pic on the block is its size"},
			{".l-subject-id", "the name, a line of what it is, and the links onward in an .l-cluster"},
		},
	},
	{
		ID: "console", Name: "Console", Group: Page,
		Says: "A list, what you picked from it, and the detail of one row, side by side. Use it for any page where people pick from a list.",
		Owns: []string{"l-console", "l-panes", "l-panes--bare", "l-pane", "l-pane--dir", "l-pane--main", "l-pane--insp", "l-pane-bar", "l-pane-title", "l-back", "l-close", "l-scrim"},
		Narrow: []Form{
			{"", "It shows one pane at a time, like the screens of a phone app, with a back link at the top."},
			{"above", "On the list pane: it stays above the main pane instead of being a screen of its own. Use it when that pane holds only filters."},
		},
		Marks: []Mark{
			{`data-depth="0"`, "on the console: how deep the reader is. 0 is the list, 1 is what they picked, 2 is one row's detail"},
			{`data-insp="ambient"`, "on the console: the detail pane shows on a wide page before anything is picked"},
			{`data-insp="over"`, "on the console: the detail opens over the list instead of beside it"},
			{`data-l-step="in"`, "on a link that goes one level deeper (\"out\" for one that goes back), so a phone lands at the top of the new screen"},
			{".diritem", "an entry in the list, inside a .dirlist; .on marks the one that is open"},
			{".l-pane-bar", "the bar that stays at a pane's top: put the search or filters here"},
			{".l-panes--bare", "on .l-panes: no frame around the panes, for a main pane made of panels"},
			{"--l-dir", "on .l-panes: the list's width"},
			{"--l-insp", "on .l-panes: the detail pane's width"},
		},
	},
}
