package uikit

import "evesynapse/internal/app/module"

// controlPieces are what people press, pick and type in.
var controlPieces = []Piece{
	{
		ID: "filters", Name: "Filters", Group: Controls,
		Says: "The form above a list: the main choice, the fields people need less often, and a button to apply them.",
		Owns: []string{"l-filterbar", "l-filterbar--stack", "l-filterbar--side", "l-filterbar-pickers", "l-filterbar-actions"},
		Narrow: []Form{
			{"sheet", "The less used fields move into a sheet that rises from the bottom when the reader presses Filters."},
		},
		Marks: []Mark{
			{".filter-fields", "the group of fields that moves into the sheet. Give it an id and a data-sheet-title"},
			{`{{template "filter-toggle" "id"}}`, "the Filters button that opens the sheet with that id. It shows only on a phone"},
			{`{{template "sheet-apply" "Apply"}}`, "the button at the sheet's bottom edge"},
			{"data-sheet-count", "on the group: how many filters are in force, shown on the Filters button"},
			{".l-filterbar--stack", "on the form: its parts go under each other, each as wide as the form, for fields that need more than one row"},
			{".l-filterbar--side", "on the form: it stands in a sidebar's narrow column, so each field takes the column's width"},
			{".l-filterbar-pickers", "holds the main choices, which stay on the page"},
			{".l-filterbar-inline-only", "on a control: it is left out on a phone, because the sheet has it"},
			{".l-filterbar-actions", "holds buttons at the bar's far end"},
			{"data-auto-submit", "on the form: a change applies at once, except in the sheet, which waits for its button. A select outside the form joins it with form=\"its id\""},
		},
		Data:  []chip{{"#", "The Forge"}, {"#", "Over 10m ISK"}},
		Opens: ".filter-toggle",
	},
	{
		ID: "filter-rows", Name: "Filter rows", Group: Controls,
		Says: "Things to narrow a list by, one to a row, with every value in sight as a chip and how many it would leave. They go in a Filters form. In a form with .l-filterbar--side the values are a plain list down the column, their counts at its right edge.",
		Owns: []string{"l-filter-rows", "l-filter-row", "l-filter-choices", "l-filter-any", "l-filter-long", "l-filter-checks"},
		Narrow: []Form{
			{"", "Each row's name goes over its chips. On a phone the rows are in the Filters sheet."},
		},
		Marks: []Mark{
			{`{{template "filter-rows" .}}`, "draws a list of module.FilterRow as chips"},
			{`{{template "filter-selects" .}}`, "draws the same list as pick lists, for values that need no count"},
			{"Any", "on a row: the choice that takes the filter off. Without it each choice is its own yes or no"},
			{"Many", "on a row: several values can be picked, each with a tick box, and Any is a link"},
			{"Lead", "on a value: drawn before its name, such as a system's security"},
			{"over 9 values", "the row scrolls in a box of its own; app.js keeps its place while people pick"},
		},
		Data: []module.FilterRow{
			{Key: "hull", Title: "Hull class", Any: "Any", Many: true, AnyURL: "#", Choices: []module.FilterChoice{
				{Value: "Frigate", Label: "Frigate", Count: 14, Tally: true, On: true}, {Value: "Destroyer", Label: "Destroyer", Count: 6, Tally: true}, {Value: "Cruiser", Label: "Cruiser", Count: 9, Tally: true},
			}},
			{Key: "only", Title: "Only", Choices: []module.FilterChoice{
				{Key: "alpha", Value: "1", Label: "Alpha-friendly"}, {Key: "faction", Value: "none", Label: "No faction modules", On: true},
			}},
		},
	},
	{
		ID: "range", Name: "Range", Group: Controls,
		Says: "A lowest and a highest value picked on one track, such as a security status, with a number for each. Without JavaScript the numbers stay.",
		Owns: []string{"l-range", "l-range-field", "l-range-rail", "l-range-fill", "l-range-thumb"},
		Narrow: []Form{
			{"", "It takes the width it is given. The numbers stay over the track."},
		},
		Marks: []Mark{
			{`{{template "range" .}}`, "draws it from a module.RangeField: its name, the names of the two fields, the ends, the step and the values in force"},
			{"data-auto-submit", "on the form: letting go of a thumb applies it, except in the Filters sheet"},
		},
		Data: module.RangeField{Label: "Security", MinName: "ex_min", MaxName: "ex_max", Min: "-1.0", Max: "1.0", Step: "0.1", Lo: "-0.4", Hi: "0.5"},
	},
	{
		ID: "group", Name: "Folding group", Group: Controls,
		Says: "Rows that fold under a heading, in a pane of filters or a pop-up, so a long list opens as its few headings. It is a details element, so it works without JavaScript.",
		Owns: []string{"l-group"},
		Narrow: []Form{
			{"", "It keeps its shape; its rows wrap as they would on their own."},
		},
		Marks: []Mark{
			{"open", "on the group: it starts open, as it does when a row inside is set"},
			{"small", "in the summary: how many rows it holds"},
		},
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
			{`{{template "saved-views" .}}`, "draws the reader's own named views of the page and the chip that names the one shown, from a module.SavedViews"},
			{".on", "on a chip: it is the one in force"},
		},
	},
	{
		ID: "switch", Name: "Switch", Group: Controls,
		Says: "A few choices where one is always on, such as a view or a time window, joined in one box as tall as a field. Each is a link, so it works without JavaScript.",
		Owns: []string{"l-seg", "l-seg--row"},
		Narrow: []Form{
			{"", "The switches of a row stay on one line: when they do not fit, the widest turns into a select list that shows its pick, then the next widest. Without JavaScript it swipes sideways on a narrow page."},
		},
		Marks: []Mark{
			{`{{template "switch" (switchOf "Slot" .Links)}}`, "draws it from a list of module.NavLink, the active one lit. The words are its name for screen readers, and classes for it can follow the list"},
			{`{{template "switch" (switchOf "Slot" .Links | labeled "above")}}`, "shows the name once the switch is a list: above it, or \"beside\" it. In markup, data-label on the switch"},
			{"Options.Links", "makes that list from a fixed list of choices (module.Options), given the one in force and what each choice's address is"},
			{"Count", "on a link: a figure after its words, quieter and in the same face"},
			{".l-seg--row", "on the switch: it keeps to one line, which scrolls inside the box"},
			{".seg-row--end", "on the row: it sits at the right edge"},
		},
		Data: map[string][]module.NavLink{
			"Window": module.Options{{Value: "1d", Label: "1 day"}, {Value: "7d", Label: "7 days"}, {Value: "30d", Label: "30 days"}}.
				Links("7d", func(days string) string { return "#" + days }),
			"Show": {
				{Href: "#all", Label: "All", Count: "1,204", Active: true},
				{Href: "#originals", Label: "Originals", Count: "310"},
				{Href: "#copies", Label: "Copies", Count: "894"},
			},
		},
	},
	{
		ID: "view-mode", Name: "View mode", Group: Controls,
		Says: "One button that shows the same results the other way, such as a list for a grid. It goes at the right end of the row above them.",
		Narrow: []Form{
			{"", "It keeps its size and its words."},
		},
		Marks: []Mark{
			{`{{template "view-mode" (viewMode "List" $href)}}`, "draws it. The name is Grid, List, Timeline, Table or Heatmap, and picks the picture. A number after $href is how many the other way shows, when that differs"},
		},
	},
	{
		ID: "show-all", Name: "Show all", Group: Controls,
		Says: "The rest of a long list, behind one button under it. Without JavaScript the whole list shows.",
		Narrow: []Form{
			{"", "A list can start shorter on a phone, and the button is tall enough to press with a thumb."},
		},
		Marks: []Mark{
			{"data-expand", "on the button: the id of the part it opens"},
			{"data-less", "on the button: its words while that part is open"},
			{"data-wmore", "on the part, which has the id: it starts closed"},
		},
	},
	{
		ID: "tabs", Name: "Tabs", Group: Controls,
		Says: "Several views of one thing in the same place, one shown at a time. Without JavaScript they all show, each under its own heading.",
		Owns: []string{"l-tab-h", "l-tabbar"},
		Narrow: []Form{
			{"", "The tabs wrap onto more lines."},
		},
		Marks: []Mark{
			{"data-tabs", "on the list of tabs, with hidden: JavaScript shows it"},
			{"aria-controls", "on a tab: the id of the panel it shows. The tab's own id is that id with -tab at the end"},
			{".l-tab-h", "a panel's heading, left out while the tabs show"},
			{".l-tabbar", "a page's own tabs, each a link with its own address (the ui-tabbar part): one line that scrolls sideways, faded at an end with more past it"},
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
		Says: "A form's fields, each with its name over its control. A plain select gets the site's own list by itself.",
		Narrow: []Form{
			{"", "The fields go under each other, each as wide as the form."},
		},
		Marks: []Mark{
			{".form-grid", "holds the fields: as many to a row as fit"},
			{".field", "a label around its name, its control and its hint"},
			{".field.wide", "a field that takes the whole row"},
			{".field-label", "the name"},
			{".field-hint", "a short line under the control"},
			{".check-row", "a label around a checkbox and its words"},
			{".form-actions", "holds the buttons under the fields"},
			{`{{template "options" .}}`, "inside a select: its choices, from module.Options. Pick marks the one in force, Known falls back to the first one"},
		},
		Data: module.Options{{Value: "jita", Label: "Jita"}, {Value: "amarr", Label: "Amarr"}}.Pick("amarr"),
	},
	{
		ID: "settings", Name: "Settings", Group: Controls,
		Says: "Choices that each need a sentence: what it is and what it does at the left, its control at the right. Use it for a page of settings, where Fields would leave the reader guessing. It measures itself, so it works in a panel or beside another one.",
		Owns: []string{"l-settings", "l-setting", "l-setting--wide"},
		Narrow: []Form{
			{"", "The control moves under its words, as wide as the row."},
		},
		Marks: []Mark{
			{".l-setting", "one row: a block with the label and a sentence, then the control. Point the control at its sentence with aria-describedby"},
			{".l-setting--wide", "on a row: the control is always under its words, for a long text"},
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
