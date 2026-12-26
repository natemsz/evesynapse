package module

import (
	"net"
	"net/http"
	"strings"
	"time"
)

// Handlers turns a module's methods into HTTP handlers. Each request gets
// a value of its own from make, the module's view of the foundation.
func Handlers[M any](deps Deps, make func(Deps) M) func(func(M, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(f func(M, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { f(make(deps), w, r) }
	}
}

// IsLocalPath reports whether n is safe to hand to http.Redirect
// as an on-site target: a path beginning with a single slash. The
// second byte matters as much as the first, browsers treat "//"
// and "/\" as scheme-relative addresses and leave the site, so a
// backslash is rejected anywhere in the value. Control characters
// are rejected too: CR/LF would let the value break out of the
// Location header, and browsers strip tab and newline from a URL
// before resolving it, so "/\t/evil.com" would land on "//evil.com".
// Every handler that redirects to a user-supplied "next" goes
// through here rather than re-checking by hand.
func IsLocalPath(n string) bool {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") {
		return false
	}
	return !strings.ContainsFunc(n, func(c rune) bool { return c == '\\' || c < 0x20 || c == 0x7f })
}

// FromScript reports whether one of the site's own scripts sent r. It
// gets its answer in place, where a plain form post gets a redirect.
func FromScript(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") != ""
}

// RequestIsSecure reports whether r arrived over HTTPS (directly or
// via a loopback reverse proxy setting X-Forwarded-Proto: https).
func RequestIsSecure(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil || !peer.IsLoopback() {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// SetCookie keeps value in the reader's browser for ttl, out of reach
// of scripts and only sent back under path. A ttl of zero or less
// removes the cookie.
func SetCookie(w http.ResponseWriter, r *http.Request, name, value, path string, ttl time.Duration) {
	age := int(ttl / time.Second)
	if age <= 0 {
		value, age = "", -1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   age,
		HttpOnly: true,
		Secure:   RequestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}
