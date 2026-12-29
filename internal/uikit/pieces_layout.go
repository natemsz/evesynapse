package uikit

// layoutPieces arrange whatever you put in them.
var layoutPieces = []Piece{
	{
		ID: "stack", Name: "Stack", Group: Layout,
		Says: "One thing under another, with the same gap between them.",
		Owns: []string{"l-stack", "l-stack--fill"},
		Narrow: []Form{
			{"", "It stays a column."},
		},
		Marks: []Mark{
			{".l-stack--fill", "the last thing takes the height that is left, so two stacks side by side end on one line"},
			{"--l-gap", "the gap. It counts for the piece it is set on, not for pieces inside it"},
		},
	},
	{
		ID: "cluster", Name: "Cluster", Group: Layout,
		Says: "A row of small things, such as buttons or labels.",
		Owns: []string{"l-cluster", "l-cluster--acts", "l-push"},
		Narrow: []Form{
			{"", "The row wraps onto more lines."},
		},
		Marks: []Mark{
			{".l-cluster--acts", "what you can do with the thing a page is about: every button in the one row, all .btn-quiet.small. On a phone they stand in two even columns, an odd last one across both"},
			{".l-push", "on one of them: it moves to the far end"},
			{"--l-gap", "the gap"},
		},
	},
	{
		ID: "switcher", Name: "Switcher", Group: Layout,
		Says: "Equal columns that are all side by side or all stacked, never a mix.",
		Owns: []string{"l-switcher"},
		Narrow: []Form{
			{"", "Every column stacks at once."},
		},
		Marks: []Mark{
			{"--l-min", "the narrowest a column may be before they all stack"},
			{"--l-gap", "the gap"},
		},
	},
	{
		ID: "sidebar", Name: "Sidebar", Group: Layout,
		Says: "A narrow side next to a main part that takes the rest.",
		Owns: []string{"l-sidebar", "l-sidebar--end"},
		Narrow: []Form{
			{"", "The second part moves under the first."},
		},
		Marks: []Mark{
			{".l-sidebar--end", "puts the narrow side on the right"},
			{"--l-side", "the side's width"},
			{"--l-main-min", "the narrowest the main part may be before it moves under"},
			{"--l-gap", "the gap"},
		},
	},
	{
		ID: "grid", Name: "Grid", Group: Layout,
		Says: "Blocks of different widths in rows of 12 columns.",
		Owns: []string{"l-grid"},
		Narrow: []Form{
			{"", "On a tablet each block takes at least half a row, and on a phone the whole row."},
		},
		Marks: []Mark{
			{".s3", "on a block: how many of the 12 columns it takes, from .s3 to .s9. A block without one takes the whole row"},
		},
	},
	{
		ID: "scroll", Name: "Scroll box", Group: Layout,
		Says: "A box that scrolls on its own. While there is more below, its foot fades.",
		Owns: []string{"l-scroll"},
		Narrow: []Form{
			{"", "It stays as it is, up to its height."},
		},
		Marks: []Mark{
			{"--l-height", "the most height it takes, 16rem unless you set it"},
			{"--l-ground", "the color the foot fades to, when the box does not sit on a panel"},
		},
	},
}
