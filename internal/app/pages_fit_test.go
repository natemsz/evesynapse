//go:build !core_only

package app_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app"
	"evesynapse/internal/devtools"
	"evesynapse/internal/uikit/uikittest"
)

// TestEveryPageFitsAtEveryWidth draws every page of the demo's menu from
// 320 to 1600 pixels in a headless browser and fails one that scrolls
// sideways. It needs a Chromium on the machine and is skipped without
// one, as in CI, so run it after changing a page's layout.
func TestEveryPageFitsAtEveryWidth(t *testing.T) {
	site := app.DemoTestApp(t)
	got := uikittest.Run(t, func(report http.HandlerFunc) http.Handler {
		var h http.Handler
		h = site.Handler(func(r chi.Router, _ *app.Application) {
			devtools.RegisterGallery(r)
			r.Post(uikittest.ReportPath, report)
			// Signs the browser in to the demo, then opens the check.
			r.Get("/dev/kit/demo/{part}", func(w http.ResponseWriter, req *http.Request) {
				in := httptest.NewRequest(http.MethodGet, "/auth/demo", nil)
				in.Host = req.Host
				in.Header.Set("User-Agent", uikittest.UserAgent)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, in)
				for _, c := range rec.Result().Cookies() {
					http.SetCookie(w, c)
				}
				http.Redirect(w, req, "/dev/kit/check#report-menu-"+chi.URLParam(req, "part")+"-3", http.StatusSeeOther)
			})
		})
		return h
	}, "/dev/kit/demo/0", "/dev/kit/demo/1", "/dev/kit/demo/2")
	if len(got) < 50 {
		t.Errorf("only %d pages were checked", len(got))
	}
}
