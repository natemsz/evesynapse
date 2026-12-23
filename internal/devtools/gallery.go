package devtools

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app"
	"evesynapse/internal/logging"
	"evesynapse/internal/uikit"
)

// The gallery of the interface kit (internal/uikit): every shared
// piece drawn at phone, tablet and desktop width with its markup to
// copy, and a check that sweeps each one, or any page of the site,
// from 320 to 1600 pixels. It draws made-up examples only.
const galleryPath = "/dev/kit/"

//go:embed gallery/*
var galleryFS embed.FS

var galleryPages = template.Must(template.ParseFS(galleryFS, "gallery/*.html"))

// galleryPage is what every gallery page is drawn from.
type galleryPage struct {
	Head   template.HTML
	Title  string
	Groups []galleryGroup
	Piece  *uikit.Piece
	Form   uikit.Form
	Source string
	Body   template.HTML // the example itself, on a frame
	Bare   bool          // the example brings its own .l-page
	Frames []galleryFrame
}

type galleryGroup struct {
	Name   string
	Pieces []uikit.Piece
}

// galleryFrame is one example in one form, for the check. Press is the
// button to press first, for a piece drawn open.
type galleryFrame struct{ Label, Href, Press string }

// gallerySize is one screen a piece's page shows it on.
type gallerySize struct {
	Name  string
	Width int
	Press string
}

// Sizes are the screens a piece's page shows it on. A piece that starts
// closed is shown open on a phone too.
func (p galleryPage) Sizes() []gallerySize {
	sizes := []gallerySize{{"Phone", 390, ""}, {"Tablet", 820, ""}, {"Desktop", 1280, ""}}
	if p.Piece.Opens != "" {
		sizes = append(sizes, gallerySize{"Phone, open", 390, p.Piece.Opens})
	}
	return sizes
}

func frameHref(id, form string) string {
	return galleryPath + "frame/" + id + "?narrow=" + url.QueryEscape(form)
}

// FrameHref is the address of the piece on show, by itself.
func (p galleryPage) FrameHref() string { return frameHref(p.Piece.ID, p.Form.Name) }

// RegisterGallery mounts the gallery under /dev/kit/.
func RegisterGallery(r chi.Router) {
	files := http.StripPrefix(galleryPath+"files/", http.FileServerFS(galleryFS))
	r.Get(galleryPath+"files/*", files.ServeHTTP)
	r.Get(galleryPath, func(w http.ResponseWriter, _ *http.Request) {
		showGallery(w, "index", galleryPage{Title: "Interface kit"})
	})
	r.Get(galleryPath+"check", func(w http.ResponseWriter, _ *http.Request) {
		page := galleryPage{Title: "Check every width"}
		for _, p := range uikit.Pieces() {
			for _, f := range p.Narrow {
				label := p.Name
				if len(p.Narrow) > 1 && f.Name != "" {
					label += ", " + f.Name
				}
				page.Frames = append(page.Frames, galleryFrame{label, frameHref(p.ID, f.Name), ""})
				if p.Opens != "" {
					page.Frames = append(page.Frames, galleryFrame{label + ", open", frameHref(p.ID, f.Name), p.Opens})
				}
			}
		}
		showGallery(w, "check", page)
	})
	r.Get(galleryPath+"frame/{id}", func(w http.ResponseWriter, r *http.Request) {
		page, ok := pieceOnShow(w, r)
		if !ok {
			return
		}
		body, err := page.Piece.Render(page.Form.Name)
		if err != nil {
			galleryFailed(w, err)
			return
		}
		page.Body = template.HTML(body) // #nosec G203 -- the kit's own embedded example
		page.Bare = strings.Contains(body, `class="l-page"`)
		// The site refuses to be framed; only this page may be, and only here.
		h := w.Header()
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Content-Security-Policy", strings.Replace(h.Get("Content-Security-Policy"), "frame-ancestors 'none'", "frame-ancestors 'self'", 1))
		showGallery(w, "frame", page)
	})
	r.Get(galleryPath+"{id}", func(w http.ResponseWriter, r *http.Request) {
		page, ok := pieceOnShow(w, r)
		if !ok {
			return
		}
		src, err := page.Piece.Source(page.Form.Name)
		if err != nil {
			galleryFailed(w, err)
			return
		}
		page.Source = src
		showGallery(w, "piece", page)
	})
}

// pieceOnShow reads which piece and which of its narrow forms the
// address asks for.
func pieceOnShow(w http.ResponseWriter, r *http.Request) (galleryPage, bool) {
	p, ok := uikit.Find(chi.URLParam(r, "id"))
	if !ok {
		http.NotFound(w, r)
		return galleryPage{}, false
	}
	return galleryPage{Title: p.Name, Piece: &p, Form: p.Form(r.URL.Query().Get("narrow"))}, true
}

func showGallery(w http.ResponseWriter, name string, page galleryPage) {
	head, err := app.KitHead()
	if err != nil {
		galleryFailed(w, err)
		return
	}
	page.Head = head
	for _, name := range uikit.Groups {
		group := galleryGroup{Name: name}
		for _, p := range uikit.Pieces() {
			if p.Group == name {
				group.Pieces = append(group.Pieces, p)
			}
		}
		page.Groups = append(page.Groups, group)
	}
	var out bytes.Buffer
	if err := galleryPages.ExecuteTemplate(&out, name, page); err != nil {
		galleryFailed(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(out.Bytes())
}

func galleryFailed(w http.ResponseWriter, err error) {
	logging.Errorf("dev gallery: %v", err)
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
