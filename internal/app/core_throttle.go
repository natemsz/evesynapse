package app

import (
	"net/http"

	"evesynapse/internal/app/module"
)

// ---------------------------------------------------------------------------
// Anonymous throttle: how often one client address may call the
// routes that serve visitors without a session and cost real work
// (the public fit browser and pages, the simulator, ship and item
// pages). Signed-in requests are never counted.
//
// What it buys: one host (a scraper, a loop, a broken client) can no
// longer keep the simulator and the public pages busy for everyone.
// What it does not: many hosts, each under the limit, still get
// through, and visitors behind one shared address (a carrier NAT, an
// office) share one allowance. Each address costs a few dozen bytes
// of memory while it is active.
// ---------------------------------------------------------------------------

// The allowances. Pages: a burst of 60, then two a second. The
// simulator, which runs the fitting engine on every edit: a burst of
// 30, then one a second.
const (
	anonPagesPerMinute       = 120
	anonPagesBurst           = 60
	anonSimPerMinute         = 60
	anonSimBurst             = 30
	anonAbyssalViewPerMinute = 12
	anonAbyssalViewBurst     = 6
)

// throttleAnon wraps routes in t: requests without a signed-in
// session spend from their address's bucket and get 429 Too Many
// Requests, with Retry-After, once it is empty.
func (app *Application) throttleAnon(t *module.Throttle) func(http.Handler) http.Handler {
	if app.anonThrottleOff {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The shared demo account is open to anyone, so its
			// sessions spend from the address's bucket too.
			if app.sessions.GetBool(r.Context(), sessionAuthenticated) && !app.sessionIsDemo(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}
			if ok, wait := t.Allow(module.ClientAddr(r)); !ok {
				module.RetryAfter(w, wait)
				http.Error(w, "Too many requests from your address. Try again in a minute, or sign in.", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// DisableAnonThrottle lifts the anonymous throttles. Only the dev
// entrypoint (internal/devtools) calls it, so a local server answers its
// developer as often as they ask. It has to run before Handler builds the
// routes.
func DisableAnonThrottle(app *Application) {
	app.anonThrottleOff = true
}

// anonThrottles returns the page and simulator throttles, made on
// first use (the test rig builds an Application without New).
func (app *Application) anonThrottles() (pages, sim *module.Throttle) {
	app.anonThrottleOnce.Do(func() {
		app.anonPageThrottle = module.NewThrottle(anonPagesPerMinute, anonPagesBurst)
		app.anonSimThrottle = module.NewThrottle(anonSimPerMinute, anonSimBurst)
		app.anonAbyssalViewThrottle = module.NewThrottle(anonAbyssalViewPerMinute, anonAbyssalViewBurst)
	})
	return app.anonPageThrottle, app.anonSimThrottle
}

// abyssalViewThrottle returns the isolated per-IP token bucket for
// anonymous abyssal view-triggered repricing. It never shares or
// consumes appraisal, page, or simulator rate limits.
func (app *Application) abyssalViewThrottle() *module.Throttle {
	app.anonThrottles()
	return app.anonAbyssalViewThrottle
}
