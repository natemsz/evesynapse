package app

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
)

// messageView is a page that has only a message: what was asked for is
// not there, not for this reader, or did not work.
type messageView struct {
	Title string
	Text  string
}

var (
	messageNotFound  = messageView{"Page not found", "There is no page at this address. It may have moved, or the link may be cut short."}
	messageForbidden = messageView{"Not available to you", "This page is for administrators of this site."}
	messageBroken    = messageView{"Something went wrong", "EveSynapse could not show this page. Try again in a moment."}
)

// readsPages reports whether a request is a reader opening a page, as
// opposed to a script, a form or a feed, which want the bare status.
func readsPages(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// renderMessage answers a page load with a message inside the site's own
// shell, so the reader has the menu and a way on. Anything else gets the
// status and its name.
func (app *Application) renderMessage(w http.ResponseWriter, r *http.Request, status int, m messageView) {
	if !readsPages(r) {
		http.Error(w, http.StatusText(status), status)
		return
	}
	ctx := r.Context()
	w.Header().Set("X-Robots-Tag", "noindex")
	app.render(ctx, w, status, "message.html", pageData{ShellData: app.PublicShell(ctx), Message: &m})
}

// recoverPage answers a page load whose handler panicked with a message
// instead of a blank page. A page already partly sent, and everything
// that is not a page load, is left to middleware.Recoverer outside it.
func (app *Application) recoverPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !readsPages(r) {
			next.ServeHTTP(w, r)
			return
		}
		sent := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			fault := recover()
			if fault == nil {
				return
			}
			if fault == http.ErrAbortHandler || sent.Status() != 0 {
				panic(fault)
			}
			middleware.PrintPrettyStack(fault)
			app.renderMessage(w, r, http.StatusInternalServerError, messageBroken)
		}()
		next.ServeHTTP(sent, r)
	})
}
