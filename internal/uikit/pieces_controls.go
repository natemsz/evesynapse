package uikit

// controlPieces are what people press, pick and type in.
var controlPieces = []Piece{
	{
		ID: "filters", Name: "Filters", Group: Controls,
		Says: "The form above a list: the main choice, the fields people need less often, and a button to apply them.",
		Owns: []string{"l-filterbar", "l-filterbar--stack", "l-filterbar-pickers", "l-filterbar-actions"},
		Narrow: []Form{
			{"sheet", "The less used fields move into a sheet that rises from the bottom when the reader presses Filters."},
		},
		Marks: []Mark{
			{".filter-fields", "the group of fields that moves into the sheet. Give it an id and a data-sheet-title"},
			{`{{template "filter-toggle" "id"}}`, "the Filters button that opens the sheet with that id. It shows only on a phone"},
			{`{{template "sheet-apply" "Apply"}}`, "the button at the sheet's bottom edge"},
			{"data-sheet-count", "on the group: how many filters are in force, shown on the Filters button"},
			{".l-filterbar--stack", "on the form: its parts go under each other, each as wide as the form, for fields that need more than one row"},
			{".l-filterbar-pickers", "holds the main choices, which stay on the page"},
			{".l-filterbar-inline-only", "on a control: it is left out on a phone, because the sheet has it"},
			{".l-filterbar-actions", "holds buttons at the bar's far end"},
			{"data-auto-submit", "on the form: a change applies at once, except in the sheet, which waits for its button"},
		},
		Data:  []chip{{"#", "The Forge"}, {"#", "Over 10m ISK"}},
		Opens: ".filter-toggle",
	},
	{
		ID: "chips", Name: "Chips", Group: Controls,
		Says: "A row of small links, such as the filters in force or the ways to sort.",
		Owns: []string{"l-chips"},
		Narrow: []Form{
			{"swipe", "The chips stay on one line that people swipe sideways."},
			{"wrap", "The chips wrap onto more lines."},
		},
		Marks: []Mark{
			{`{{template "filter-chips" .}}`, "draws the filters in force, each with a cross that removes it"},
			{".on", "on a chip: it is the one in force"},
		},
	},
	{
		ID: "switch", Name: "Switch", Group: Controls,
		Says: "Two to five choices where one is always on, such as a time window. Each is a link, so it works without JavaScript.",
		Narrow: []Form{
			{"", "It stays on one line, and moves under its label when the two do not fit side by side."},
		},
		Marks: []Mark{
			{".on", "on the choice in force, with aria-current=\"page\""},
			{".seg-row--end", "on the row: it sits at the right edge"},
		},
	},
	{
		ID: "tabs", Name: "Tabs", Group: Controls,
		Says: "Several views of one thing in the same place, one shown at a time. Without JavaScript they all show, each under its own heading.",
		Owns: []string{"l-seg", "l-tab-h"},
		Narrow: []Form{
			{"", "The tabs wrap onto more lines."},
		},
		Marks: []Mark{
			{"data-tabs", "on the list of tabs, with hidden: JavaScript shows it"},
			{"aria-controls", "on a tab: the id of the panel it shows. The tab's own id is that id with -tab at the end"},
			{".l-tab-h", "a panel's heading, left out while the tabs show"},
		},
	},
	{
		ID: "buttons", Name: "Buttons", Group: Controls,
		Says: "One plain button for the main action, quiet ones for the rest, and a red one for anything that deletes.",
		Narrow: []Form{
			{"", "They keep their size and are tall enough to press with a thumb."},
		},
		Marks: []Mark{
			{".btn-quiet", "a button that is not the main action"},
			{".btn-neutral", "the same action on every row of a list"},
			{".btn-danger", "a button that deletes something"},
			{".small", "a smaller button, for inside a row"},
			{"data-href", "on a button: it goes to this address on this site"},
			{"data-confirm", "on a form: the question asked before it is sent"},
			{"data-copy-text", "on a button, with data-copy: the text it copies"},
		},
	},
	{
		ID: "fields", Name: "Fields", Group: Controls,
		Says: "A form's fields. Each is a label around its caption and its control. A plain select gets the site's own list by itself.",
		Narrow: []Form{
			{"", "Two fields to a row, with the button across the whole width under them."},
		},
	},
	{
		ID: "dialog", Name: "Dialog", Group: Controls,
		Says: "A window over the page, for one short task. Escape, a press outside it or its close button closes it.",
		Narrow: []Form{
			{"", "It takes the width of the phone and scrolls inside itself."},
		},
		Marks: []Mark{
			{"data-open-modal", "on a button: the id of the dialog it opens"},
			{"data-close-modal", "on a button in the dialog: it closes it"},
		},
		Opens: "[data-open-modal]",
	},
}

// chip is one removable filter, as the filter-chips partial reads it.
type chip struct{ Href, Label string }
