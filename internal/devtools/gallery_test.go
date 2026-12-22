package devtools

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app"
	"evesynapse/internal/apptest"
	"evesynapse/internal/uikit"
	"evesynapse/internal/uikit/uikittest"
)

// TestEveryPieceFitsAtEveryWidth opens the gallery's own check in a
// headless browser: every piece of the kit, in every narrow form, from
// 320 to 1600 pixels. It needs a Chromium on the machine and is skipped
// without one, as in CI, so run it after changing a shared piece.
func TestEveryPieceFitsAtEveryWidth(t *testing.T) {
	rig := apptest.Build(t, &apptest.CountingTransport{})
	got := uikittest.Run(t, func(report http.HandlerFunc) http.Handler {
		return rig.HandlerWith(func(r chi.Router, _ *app.Application) {
			RegisterGallery(r)
			r.Post(uikittest.ReportPath, report)
		})
	}, galleryPath+"check#report")
	forms := 0
	for _, p := range uikit.Pieces() {
		forms += len(p.Narrow)
		if p.Opens != "" {
			forms += len(p.Narrow)
		}
	}
	if len(got) != forms {
		t.Errorf("%d of %d examples were checked", len(got), forms)
	}
}
