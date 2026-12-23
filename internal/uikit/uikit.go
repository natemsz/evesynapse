// Package uikit is the catalog of the site's shared interface pieces.
//
// A piece is one declaration (pieces_*.go) and one example
// (examples/<id>.html). The declaration says what the piece is, which
// classes belong to it, what it becomes when it runs out of room, and
// what can be changed on it. Everything else is built from that: the
// gallery on the dev server (/dev/kit/), the reference in FRONTEND.md,
// and the tests that stop a change from breaking a piece.
//
// Only the dev server and the tests import this package, so a release
// binary carries none of it.
package uikit

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"strings"

	"evesynapse/internal/app"
)

//go:embed examples/*.html
var examples embed.FS

// Form is one thing a piece can become when it runs out of room.
type Form struct {
	// Name is the word that picks it: data-narrow="<Name>". Empty when
	// the piece does this on its own and there is nothing to write.
	Name string
	// Says is one plain sentence: what the reader sees.
	Says string
}

// Mark is something you can add to a piece to change it.
type Mark struct {
	Name string // as you write it: data-col="title", --l-gap, .yours
	Says string
}

// Piece is one shared interface piece.
type Piece struct {
	ID     string // the example's file name and the gallery's address
	Name   string
	Group  string // one of Groups
	Says   string // one or two plain sentences: what it is and when to use it
	Owns   []string
	Narrow []Form // what it becomes without room, the default first
	Marks  []Mark
	Data   any    // what the example draws, for a piece that is a Go partial
	Opens  string // the selector of the button that opens it, for a piece that starts closed
}

// Groups are the kit's groups, in the order they are listed.
var Groups = []string{Page, Layout, Data, Controls}

const (
	Page     = "Page"
	Layout   = "Layout"
	Data     = "Data"
	Controls = "Controls"
)

// Pieces is the whole kit, in the order it is listed.
func Pieces() []Piece {
	var out []Piece
	for _, group := range [][]Piece{pagePieces, layoutPieces, dataPieces, controlPieces} {
		out = append(out, group...)
	}
	return out
}

// Find returns the piece with this id.
func Find(id string) (Piece, bool) {
	for _, p := range Pieces() {
		if p.ID == id {
			return p, true
		}
	}
	return Piece{}, false
}

// Form returns the narrow form with this name, or the default form when
// the piece has none by that name.
func (p Piece) Form(name string) Form {
	for _, f := range p.Narrow {
		if f.Name == name {
			return f
		}
	}
	if len(p.Narrow) == 0 {
		return Form{}
	}
	return p.Narrow[0]
}

// Changes is everything that can be written on the piece to change it:
// its narrow forms first, then its marks.
func (p Piece) Changes() []Mark {
	var out []Mark
	for i, f := range p.Narrow {
		if f.Name == "" {
			continue
		}
		says := "without room: " + strings.ToLower(f.Says[:1]) + f.Says[1:]
		if i == 0 && len(p.Narrow) > 1 {
			says += " This is the default."
		}
		out = append(out, Mark{fmt.Sprintf("data-narrow=%q", f.Name), says})
	}
	return append(out, p.Marks...)
}

// Source is the example as it is written, with the narrow form filled in.
func (p Piece) Source(form string) (string, error) {
	raw, err := fs.ReadFile(examples, "examples/"+p.ID+".html")
	if err != nil {
		return "", err
	}
	src := string(raw)
	if form == "" {
		src = strings.ReplaceAll(src, ` data-narrow="{{.Narrow}}"`, "")
	}
	return strings.TrimSpace(strings.ReplaceAll(src, "{{.Narrow}}", form)), nil
}

// Render draws the example in one of the piece's narrow forms.
func (p Piece) Render(form string) (string, error) {
	ts, err := app.ParseKitExample(examples, "examples/"+p.ID+".html")
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	err = ts.ExecuteTemplate(&out, p.ID+".html", struct {
		Narrow string
		Data   any
	}{form, p.Data})
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.ID, err)
	}
	if form == "" {
		return strings.ReplaceAll(out.String(), ` data-narrow=""`, ""), nil
	}
	return out.String(), nil
}
