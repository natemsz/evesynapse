package app

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// TestAnonThrottleRoutes: an anonymous address that spends its
// allowance on the public pages gets 429 with Retry-After; another
// address and a signed-in visitor are untouched; the simulator has
// its own allowance.
func TestAnonThrottleRoutes(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	user, err := q.CreateUser(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Ceo")
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Ceo")
	// A frozen clock: under the race detector 60 requests take long enough
	// for real time to refill a token and the burst would not run out.
	pages, sim := app.anonThrottles()
	frozen := time.Now()
	pages.Now = func() time.Time { return frozen }
	sim.Now = func() time.Time { return frozen }
	handler := app.Handler()
	get := func(path, addr string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = addr + ":1234"
		if c != nil {
			r.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	for i := range anonPagesBurst {
		if rec := get("/fittings/public/", "198.51.100.7", nil); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d of the burst throttled", i+1)
		}
	}
	rec := get("/fittings/public/", "198.51.100.7", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("past the burst: status %d, want 429", rec.Code)
	}
	if secs, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || secs < 1 {
		t.Errorf("Retry-After = %q, want whole seconds", rec.Header().Get("Retry-After"))
	}
	// The same allowance covers the other public pages.
	if rec := get("/ships/587/", "198.51.100.7", nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("ship page from the spent address: status %d, want 429", rec.Code)
	}
	if rec := get("/fittings/public/", "203.0.113.9", nil); rec.Code == http.StatusTooManyRequests {
		t.Error("another address throttled")
	}
	if rec := get("/fittings/public/", "198.51.100.7", cookie); rec.Code == http.StatusTooManyRequests {
		t.Error("a signed-in visitor throttled")
	}

	// The simulator spends from its own bucket.
	post := func(addr string) int {
		r := httptest.NewRequest(http.MethodPost, "/fittings/simulate/", nil)
		r.RemoteAddr = addr + ":1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec.Code
	}
	for i := range anonSimBurst {
		if code := post("192.0.2.33"); code == http.StatusTooManyRequests {
			t.Fatalf("simulate %d of the burst throttled", i+1)
		}
	}
	if code := post("192.0.2.33"); code != http.StatusTooManyRequests {
		t.Errorf("simulate past the burst: status %d, want 429", code)
	}
}
