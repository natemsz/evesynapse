package module

import "slices"

// Option is one choice a page offers: an option of a select (the
// "options" template part), a radio card, a checkbox.
type Option struct {
	Value, Label string
	Hint         string // what the choice means, where there is room to say so
	Selected     bool
}

// Options is a fixed list of choices.
type Options []Option

// OptionGroup is a part of a long list of choices, under a label of its own.
type OptionGroup struct {
	Label string
	Opts  Options
}

// Pick is the list with value's choice selected.
func (o Options) Pick(value string) Options {
	out := slices.Clone(o)
	for i := range out {
		out[i].Selected = out[i].Value == value
	}
	return out
}

// Links are the choices as a row of links to what href gives each, value's
// the active one.
func (o Options) Links(value string, href func(value string) string) []NavLink {
	links := make([]NavLink, len(o))
	for i, c := range o {
		links[i] = NavLink{Href: href(c.Value), Label: c.Label, Active: c.Value == value}
	}
	return links
}

// Has reports whether value is one of the choices.
func (o Options) Has(value string) bool {
	return slices.ContainsFunc(o, func(c Option) bool { return c.Value == value })
}

// Known is value when it is one of the choices, else the first choice's.
func (o Options) Known(value string) string {
	if o.Has(value) {
		return value
	}
	return o[0].Value
}

// Label is what value's choice reads, "" for a value not on the list.
func (o Options) Label(value string) string {
	for _, c := range o {
		if c.Value == value {
			return c.Label
		}
	}
	return ""
}

// RangeField is a lowest and a highest value picked on one track (the
// "range" template part). Lo and Hi are the ones in force, and the two
// numbers are the form's fields.
type RangeField struct {
	Label            string
	MinName, MaxName string
	Min, Max, Step   string
	Lo, Hi           string
}
