package module

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Throttle is a token bucket per key, normally the visitor's address
// (ClientAddr). A key costs a few dozen bytes while it is active. One
// whose bucket has filled up again is forgotten, being back where a new
// key starts, and throttleMaxKeys bounds the rest, so a flood of addresses
// cannot grow it.
type Throttle struct {
	Now func() time.Time // the clock, which tests set

	mu        sync.Mutex
	perSecond float64
	burst     float64
	buckets   map[string]throttleBucket
	lastSweep time.Time
}

type throttleBucket struct {
	tokens float64
	at     time.Time
}

const throttleMaxKeys = 16384

// NewThrottle allows each key a burst, then perMinute a minute.
func NewThrottle(perMinute, burst int) *Throttle {
	return &Throttle{
		Now:       time.Now,
		perSecond: float64(perMinute) / 60,
		burst:     float64(burst),
		buckets:   make(map[string]throttleBucket),
	}
}

// Allow spends one token of key's bucket. When none is left it reports
// how long until one is.
func (t *Throttle) Allow(key string) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	if now.Sub(t.lastSweep) >= time.Minute {
		t.sweep(now)
	}
	if _, known := t.buckets[key]; !known && len(t.buckets) >= throttleMaxKeys {
		t.makeRoom(now)
	}
	tokens := t.tokens(key, now)
	ok, wait := t.due(tokens)
	if ok {
		tokens--
	}
	t.buckets[key] = throttleBucket{tokens: tokens, at: now}
	return ok, wait
}

// Peek is Allow without spending the token or remembering the key.
func (t *Throttle) Peek(key string) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.due(t.tokens(key, t.Now()))
}

// tokens is what key's bucket holds at now: a full one for a new key.
func (t *Throttle) tokens(key string, now time.Time) float64 {
	b, known := t.buckets[key]
	if !known {
		return t.burst
	}
	return min(b.tokens+now.Sub(b.at).Seconds()*t.perSecond, t.burst)
}

// due reports whether that many tokens are enough for one request, and if
// not how long until they are.
func (t *Throttle) due(tokens float64) (bool, time.Duration) {
	if tokens >= 1 {
		return true, 0
	}
	return false, time.Duration((1 - tokens) / t.perSecond * float64(time.Second))
}

// sweep forgets the keys whose bucket has filled up again.
func (t *Throttle) sweep(now time.Time) {
	t.lastSweep = now
	full := time.Duration(t.burst / t.perSecond * float64(time.Second))
	for key, b := range t.buckets {
		if now.Sub(b.at) >= full {
			delete(t.buckets, key)
		}
	}
}

// makeRoom frees places in a full map: the filled-up keys, or else a batch
// of the oldest, so that a steady flood pays for the search only once per
// batch.
func (t *Throttle) makeRoom(now time.Time) {
	t.sweep(now)
	if len(t.buckets) < throttleMaxKeys {
		return
	}
	oldest := now
	for _, b := range t.buckets {
		if b.at.Before(oldest) {
			oldest = b.at
		}
	}
	cutoff, batch := oldest.Add(now.Sub(oldest)/4), 1024
	for key, b := range t.buckets {
		if b.at.After(cutoff) {
			continue
		}
		delete(t.buckets, key)
		if batch--; batch == 0 {
			break
		}
	}
}

// RetryAfter tells a client that was turned away when to come back, in
// whole seconds and at least one.
func RetryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
}
