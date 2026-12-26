package module

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// TestThrottleBucket: a burst, then the steady rate; addresses
// do not share; a full bucket is forgotten.
func TestThrottleBucket(t *testing.T) {
	now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	th := NewThrottle(60, 3) // one a second, burst three
	th.Now = func() time.Time { return now }

	for i := range 3 {
		if ok, _ := th.Allow("198.51.100.7"); !ok {
			t.Fatalf("request %d inside the burst refused", i+1)
		}
	}
	ok, wait := th.Allow("198.51.100.7")
	if ok {
		t.Fatal("fourth request in the same instant allowed")
	}
	if wait <= 0 || wait > time.Second {
		t.Errorf("wait = %v, want up to a second", wait)
	}
	if ok, _ := th.Allow("203.0.113.9"); !ok {
		t.Error("another address refused: buckets are per address")
	}
	now = now.Add(time.Second)
	if ok, _ := th.Allow("198.51.100.7"); !ok {
		t.Error("a second later one more request is due")
	}
	// Idle long enough to fill up: forgotten on the next sweep.
	now = now.Add(2 * time.Minute)
	th.Allow("192.0.2.200")
	if _, kept := th.buckets["198.51.100.7"]; kept {
		t.Error("a refilled address was not forgotten")
	}
}

// TestClientAddr: the proxy's X-Forwarded-For counts only when the
// proxy is on this machine.
func TestClientAddr(t *testing.T) {
	cases := []struct {
		remote, fwd, cf, want string
	}{
		{"198.51.100.7:4242", "", "", "198.51.100.7"},
		// A stranger cannot pick its own address.
		{"198.51.100.7:4242", "203.0.113.9", "", "198.51.100.7"},
		// Caddy on loopback appends the client it saw: the last
		// entry, not one the client sent ahead of it.
		{"127.0.0.1:50000", "10.9.9.9, 203.0.113.9", "", "203.0.113.9"},
		{"[::1]:50000", "2001:db8::5", "", "2001:db8::5"},
		{"127.0.0.1:50000", "", "", "127.0.0.1"},
		{"127.0.0.1:50000", "not-an-address", "", "127.0.0.1"},
		// cloudflared on loopback names the visitor in CF-Connecting-IP.
		{"127.0.0.1:50000", "172.70.1.1", "203.0.113.9", "203.0.113.9"},
		// From anywhere else it is ignored like X-Forwarded-For.
		{"198.51.100.7:4242", "", "203.0.113.9", "198.51.100.7"},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "/fittings/public/", nil)
		r.RemoteAddr = tc.remote
		if tc.fwd != "" {
			r.Header.Set("X-Forwarded-For", tc.fwd)
		}
		if tc.cf != "" {
			r.Header.Set("CF-Connecting-IP", tc.cf)
		}
		if got := ClientAddr(r); got != tc.want {
			t.Errorf("ClientAddr(%s, XFF %q, CF %q) = %q, want %q", tc.remote, tc.fwd, tc.cf, got, tc.want)
		}
	}

	// TRUST_CF_CONNECTING_IP=off: the header names nobody, and a
	// local proxy's X-Forwarded-For still does.
	IgnoreCloudflare.Store(true)
	defer IgnoreCloudflare.Store(false)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := ClientAddr(r); got != "127.0.0.1" {
		t.Errorf("ClientAddr with the header distrusted = %q, want the loopback peer", got)
	}
	r.Header.Set("X-Forwarded-For", "172.70.1.1")
	if got := ClientAddr(r); got != "172.70.1.1" {
		t.Errorf("ClientAddr with the header distrusted and XFF = %q, want the forwarded address", got)
	}
}

func TestThrottleRoomAndPeek(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := NewThrottle(60, 2)
	tr.Now = func() time.Time { return now }

	// Peek must not consume tokens or create entries.
	if ok, _ := tr.Peek("198.51.100.1"); !ok {
		t.Fatal("peek on fresh IP should be allowed")
	}
	if len(tr.buckets) != 0 {
		t.Fatalf("Peek created an entry, len=%d", len(tr.buckets))
	}
	// Exhaust burst (2).
	if ok, _ := tr.Allow("198.51.100.1"); !ok {
		t.Fatal("first allow should succeed")
	}
	if ok, _ := tr.Allow("198.51.100.1"); !ok {
		t.Fatal("second allow should succeed")
	}
	if ok, _ := tr.Peek("198.51.100.1"); ok {
		t.Fatal("peek after burst exhausted should be false")
	}

	// Flood unique IPs past throttleMaxKeys; map must remain bounded.
	for i := range throttleMaxKeys + 500 {
		now = now.Add(time.Millisecond)
		tr.Allow("ip-" + strconv.Itoa(i))
	}
	if got := len(tr.buckets); got > throttleMaxKeys {
		t.Fatalf("the map grew to %d, want <= %d", got, throttleMaxKeys)
	}
}
