package app

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"evesynapse/internal/app/module"
)

func TestLiveFeedPerIPCap(t *testing.T) {
	var h liveHub[int]
	open := func(ip string) *liveSub[int] {
		sub, _ := h.subscribe(ip, maxLiveFeedSubscribers, 1)
		return sub
	}
	first := open("203.0.113.10")
	for range maxLiveFeedPerIP - 1 {
		if open("203.0.113.10") == nil {
			t.Fatal("refused a stream within the address's cap")
		}
	}
	if open("203.0.113.10") != nil {
		t.Fatalf("stream %d from one address was let in", maxLiveFeedPerIP+1)
	}
	if open("203.0.113.11") == nil {
		t.Fatal("another address was refused")
	}
	h.unsubscribe(first)
	if open("203.0.113.10") == nil {
		t.Fatal("a closed stream did not free its place")
	}
}

func TestAnonThrottleMapCapAndPeek(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := newAnonThrottle(60, 2)
	tr.now = func() time.Time { return now }

	// Peek must not consume tokens or create entries.
	if ok, _ := tr.peek("198.51.100.1"); !ok {
		t.Fatal("peek on fresh IP should be allowed")
	}
	if len(tr.clients) != 0 {
		t.Fatalf("peek created map entry, len=%d", len(tr.clients))
	}
	// Exhaust burst (2).
	if ok, _ := tr.allow("198.51.100.1"); !ok {
		t.Fatal("first allow should succeed")
	}
	if ok, _ := tr.allow("198.51.100.1"); !ok {
		t.Fatal("second allow should succeed")
	}
	if ok, _ := tr.peek("198.51.100.1"); ok {
		t.Fatal("peek after burst exhausted should be false")
	}

	// Flood unique IPs past anonThrottleMaxClients; map must remain bounded.
	for i := range anonThrottleMaxClients + 500 {
		now = now.Add(time.Millisecond)
		tr.allow("ip-" + strconv.Itoa(i))
	}
	if got := len(tr.clients); got > anonThrottleMaxClients {
		t.Fatalf("clients map grew to %d, want <= %d", got, anonThrottleMaxClients)
	}
}

func TestWebAuthnForwardedProtoLoopbackOnly(t *testing.T) {
	reqRemote := httptest.NewRequest(http.MethodPost, "http://example.com/auth/factor/finish", nil)
	reqRemote.RemoteAddr = "198.51.100.99:5555"
	reqRemote.Header.Set("X-Forwarded-Proto", "https")
	if module.RequestIsSecure(reqRemote) {
		t.Fatal("RequestIsSecure trusted X-Forwarded-Proto from non-loopback peer")
	}

	reqLocal := httptest.NewRequest(http.MethodPost, "http://example.com/auth/factor/finish", nil)
	reqLocal.RemoteAddr = "127.0.0.1:5555"
	reqLocal.Header.Set("X-Forwarded-Proto", "https")
	if !module.RequestIsSecure(reqLocal) {
		t.Fatal("RequestIsSecure ignored X-Forwarded-Proto from loopback peer")
	}
}

func TestWebAuthnQRPerUserCapProtectsOtherUsers(t *testing.T) {
	var q webauthnQRHandoffs
	now := time.Now()
	victimHash := sha256.Sum256([]byte("victim"))
	q.put("victim-id", &webauthnQRHandoff{
		userID:      100,
		desktopHash: victimHash,
		expires:     now.Add(5 * time.Minute),
	}, now)

	// Attacker user 200 creates many handoffs; per-user cap should evict
	// only user 200's own older handoffs, never victim 100.
	attackerHash := sha256.Sum256([]byte("attacker"))
	for i := range webauthnQRMaxPending + 20 {
		q.put("att-"+strconv.Itoa(i), &webauthnQRHandoff{
			userID:      200,
			desktopHash: attackerHash,
			expires:     now.Add(5 * time.Minute),
		}, now)
	}
	if got := q.get("victim-id", now); got == nil {
		t.Fatal("victim QR handoff was evicted by another user's flood")
	}
}
