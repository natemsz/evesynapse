package module

import (
	"strconv"
	"time"
)

// TrainingBar is the training still ahead of a character, drawn to scale from
// now on: a segment for each level in the order they train, dates under them,
// and what the colors mean. The "training-bar" part draws it, for Skill Plans
// and the character page.
type TrainingBar struct {
	Segments []TrainingSegment
	Cut      string // where a slash says a segment is drawn shorter than it is, "" for none
	Ticks    []TrainingTick
	Keys     []TrainingKey
}

// The kinds of segment, each with its own color.
const (
	TrainingNow     = "now"     // in training
	TrainingQueued  = "queued"  // in the character's queue
	TrainingPlanned = "planned" // from a skill plan
	TrainingPrereq  = "prereq"  // pulled in by a planned skill
)

const (
	// TrainingBarWidth is the width positions on the bar are counted in.
	TrainingBarWidth = 1000.0
	// TrainingTickRoom is what a date under the bar needs on a phone.
	TrainingTickRoom = 120.0
)

// TrainingSegment is one stretch of the bar.
type TrainingSegment struct {
	X, W  string // in TrainingBarWidth
	Kind  string
	Title string // "Amarr Battleship IV, 2d 4h"
}

// TrainingTick is a date under the bar.
type TrainingTick struct {
	Left  string // percent of the bar's width
	Label string // "Now", "Jan 7", "+2d"
	Edge  string // "start" or "end" at the bar's own ends
}

// TrainingKey says what a color of the bar stands for.
type TrainingKey struct {
	Kind, Label string
}

func barUnits(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// Segment adds a stretch from x, w wide.
func (b *TrainingBar) Segment(kind string, x, w float64, title string) {
	b.Segments = append(b.Segments, TrainingSegment{X: barUnits(x), W: barUnits(w), Kind: kind, Title: title})
}

// CutAt marks a stretch as drawn shorter than it is.
func (b *TrainingBar) CutAt(x float64) { b.Cut = barUnits(x) }

// Tick puts a label under x.
func (b *TrainingBar) Tick(x float64, label, edge string) {
	b.Ticks = append(b.Ticks, TrainingTick{Left: strconv.FormatFloat(x/TrainingBarWidth*100, 'f', 2, 64), Label: label, Edge: edge})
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
