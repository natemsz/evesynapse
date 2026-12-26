package module

import (
	"net"
	"net/http"
	"strings"
	"sync/atomic"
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
// gets its answer in place, where a plain form post gets a redirect. Any
// other value is not a script: the browser inside an Android app (Discord,
// Slack) sends the app's name in this header with every page it opens.
func FromScript(r *http.Request) bool {
	by := r.Header.Get("X-Requested-With")
	return by == "XMLHttpRequest" || by == "fetch"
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
	if _, proxied := peerOf(r); !proxied {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// peerOf is the address that connected, and whether it is a proxy on this
// machine: the app sits behind one (Ferron, Caddy or cloudflared), which
// connects from loopback and passes the visitor on in headers. From any
// other peer those headers are the visitor's own say-so.
func peerOf(r *http.Request) (host string, proxied bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return host, ip != nil && ip.IsLoopback()
}

// IgnoreCloudflare is TRUST_CF_CONNECTING_IP=off, set once when the
// application starts: an install with no Cloudflare in front turns the
// trust off, so that a visitor cannot name their own address in a header
// the proxy passes through.
var IgnoreCloudflare atomic.Bool

// FromCloudflare reports whether Cloudflare's headers on r can be believed.
func FromCloudflare(r *http.Request) bool {
	_, proxied := peerOf(r)
	return proxied && !IgnoreCloudflare.Load()
}

// ClientAddr is the address a request came from: behind a proxy on this
// machine CF-Connecting-IP where it can be believed, then the last
// X-Forwarded-For entry, which is the one the proxy appended.
func ClientAddr(r *http.Request) string {
	host, proxied := peerOf(r)
	if !proxied {
		return host
	}
	if FromCloudflare(r) {
		if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); ip != nil {
			return ip.String()
		}
	}
	if fwd := r.Header.Values("X-Forwarded-For"); len(fwd) > 0 {
		last := fwd[len(fwd)-1]
		if ip := net.ParseIP(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])); ip != nil {
			return ip.String()
		}
	}
	return host
}

// HostIsLocal reports whether a hostname is this machine itself: a
// localhost name or a loopback address.
func HostIsLocal(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
