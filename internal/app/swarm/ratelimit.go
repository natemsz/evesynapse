package swarm

import (
	"net/http"

	"evesynapse/internal/app/module"
)

// What one address may ask of the machine API: a burst, then two a second.
const (
	swarmRatePerMinute = 120
	swarmRateBurst     = 60
)

func swarmRateLimitMiddleware() func(http.Handler) http.Handler {
	throttle := module.NewThrottle(swarmRatePerMinute, swarmRateBurst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ok, wait := throttle.Allow(module.ClientAddr(r)); !ok {
				module.RetryAfter(w, wait)
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
