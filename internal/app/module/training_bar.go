package module

import (
	"slices"
	"strconv"
	"time"
)

// TrainingBar is the training still ahead of a character, drawn to scale from
// now on: a segment for each level in the order they train, dates under them,
// and what the colors mean. The "training-bar" part draws it, for Skill Plans
// and the character page.
type TrainingBar struct {
	Segments []TrainingSegment
	Cut      string         // where a slash says a segment is drawn shorter than it is, "" for none
	Ticks    []TrainingTick // Now, the last day, then those between
	Keys     []TrainingKey
}

// The kinds of segment, each with its own color.
const (
	TrainingNow     = "now"     // in training
	TrainingQueued  = "queued"  // in the character's queue
	TrainingPlanned = "planned" // from a skill plan
	TrainingPrereq  = "prereq"  // pulled in by a planned skill
)

// TrainingBarWidth is the width positions on the bar are counted in.
const TrainingBarWidth = 1000.0

// What the labels under the bar are spaced by, in pixels.
const (
	trainingLetter  = 6.0 // a letter of a label
	trainingTickGap = 5.0 // between two labels
)

// trainingBarWidths are the widths in pixels a label is fitted at, and the
// class that keeps it off a narrower bar: the smallest phone, most phones,
// and wider.
var trainingBarWidths = [...]struct {
	px    float64
	class string
}{{273, ""}, {340, "from-phone"}, {400, "from-wide"}}

// TrainingSegment is one stretch of the bar.
type TrainingSegment struct {
	X, W     string // in TrainingBarWidth
	Kind     string
	Title    string // "Amarr Battleship IV, 2d 4h"
	TipName  string // hover tooltip heading (optional)
	TipSub   string // hover tooltip subline (optional)
	TipLines string // hover tooltip rows, label|value joined by ";" (optional)
}

// TrainingTick is a date under the bar.
type TrainingTick struct {
	Left  string // percent of the bar's width
	Label string // "Now", "Jan 7", "+2d"
	Edge  string // "start" or "end" at the bar's own ends
	From  string // the class of the narrowest bar it has room on

	x    float64
	from int // that bar in trainingBarWidths
}

// TrainingKey says what a color of the bar stands for.
type TrainingKey struct {
	Kind, Label string
}

// NewTrainingBar is an empty bar from now to the day end names.
func NewTrainingBar(end string) *TrainingBar {
	return &TrainingBar{Ticks: []TrainingTick{
		{Left: "0.00", Label: "Now", Edge: "start"},
		{Left: "100.00", Label: end, Edge: "end", x: TrainingBarWidth},
	}}
}

func barUnits(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// Segment adds a stretch from x, w wide.
func (b *TrainingBar) Segment(kind string, x, w float64, title string) {
	b.Segments = append(b.Segments, TrainingSegment{X: barUnits(x), W: barUnits(w), Kind: kind, Title: title})
}

// SegmentTip adds a stretch with fields for the shared hover tooltip.
func (b *TrainingBar) SegmentTip(kind string, x, w float64, title, name, sub, lines string) {
	b.Segments = append(b.Segments, TrainingSegment{
		X: barUnits(x), W: barUnits(w), Kind: kind, Title: title,
		TipName: name, TipSub: sub, TipLines: lines,
	})
}

// CutAt marks a stretch as drawn shorter than it is.
func (b *TrainingBar) CutAt(x float64) { b.Cut = barUnits(x) }

// Tick puts a label under x, on bars wide enough to keep it clear of those
// already there.
func (b *TrainingBar) Tick(x float64, label string) {
	t := TrainingTick{Left: strconv.FormatFloat(x/TrainingBarWidth*100, 'f', 2, 64), Label: label, x: x, from: len(trainingBarWidths)}
	for t.from > 0 && b.fits(t, t.from-1) {
		t.from--
	}
	if t.from == len(trainingBarWidths) {
		return
	}
	t.From = trainingBarWidths[t.from].class
	b.Ticks = append(b.Ticks, t)
}

// fits is whether a label stays clear of the others shown on a bar of one
// of the trainingBarWidths.
func (b *TrainingBar) fits(t TrainingTick, bar int) bool {
	width := trainingBarWidths[bar].px
	left, right := t.span(width)
	return !slices.ContainsFunc(b.Ticks, func(other TrainingTick) bool {
		l, r := other.span(width)
		return other.from <= bar && left < r+trainingTickGap && l < right+trainingTickGap
	})
}

// span is where a label starts and ends on a bar width pixels wide.
func (t TrainingTick) span(width float64) (left, right float64) {
	at, w := t.x/TrainingBarWidth*width, float64(len(t.Label))*trainingLetter
	switch t.Edge {
	case "start":
		return at, at + w
	case "end":
		return at - w, at
	}
	return at - w/2, at + w/2
}

// Key adds a color to the legend.
func (b *TrainingBar) Key(kind, label string) {
	b.Keys = append(b.Keys, TrainingKey{Kind: kind, Label: label})
}

// TrainingDay names a day under the bar, with the year in place of the day
// for one most of a year off.
func TrainingDay(now, at time.Time) string {
	if at.Sub(now) > 300*24*time.Hour {
		return at.UTC().Format("Jan 2006")
	}
	return at.UTC().Format("Jan 2")
}
