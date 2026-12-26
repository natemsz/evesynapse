package app

import (
	"net/http"
	"sync"

	"evesynapse/internal/app/module"
)

const (
	// maxLiveFeedSubscribers caps the open streams of one feed. Past it
	// a new stream is refused with 503, never queued.
	maxLiveFeedSubscribers = 200
	// maxLiveFeedPerIP caps one address's open streams on one feed, so
	// a single host can't take every place.
	maxLiveFeedPerIP = 20
	// liveFeedChanCap is how many events a stream may fall behind
	// before it misses one; its page still shows what was rendered.
	liveFeedChanCap = 32
)

// liveHub is one feed's fan-out: the open streams by what they watch.
// The zero value is ready to use.
type liveHub[K comparable] struct {
	mu   sync.Mutex
	subs map[K]map[*liveSub[K]]struct{}
	open int
	byIP map[string]int
}

// liveSub is one open stream.
type liveSub[K comparable] struct {
	ch    chan []byte
	ip    string
	watch K
}

// send hands the stream an event without waiting: a slow browser never
// holds up the worker, it misses the event.
func (s *liveSub[K]) send(frame []byte) {
	select {
	case s.ch <- frame:
	default:
	}
}

// subscribe opens a stream on watch, at most most of them on the feed.
func (h *liveHub[K]) subscribe(ip string, most int, watch K) (*liveSub[K], bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open >= most || (ip != "" && h.byIP[ip] >= maxLiveFeedPerIP) {
		return nil, false
	}
	if h.subs == nil {
		h.subs, h.byIP = make(map[K]map[*liveSub[K]]struct{}), make(map[string]int)
	}
	if h.subs[watch] == nil {
		h.subs[watch] = make(map[*liveSub[K]]struct{})
	}
	sub := &liveSub[K]{ch: make(chan []byte, liveFeedChanCap), ip: ip, watch: watch}
	h.subs[watch][sub] = struct{}{}
	h.open++
	h.byIP[ip]++
	return sub, true
}

func (h *liveHub[K]) unsubscribe(sub *liveSub[K]) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[sub.watch][sub]; !ok {
		return
	}
	delete(h.subs[sub.watch], sub)
	if len(h.subs[sub.watch]) == 0 {
		delete(h.subs, sub.watch)
	}
	h.open--
	if h.byIP[sub.ip]--; h.byIP[sub.ip] == 0 {
		delete(h.byIP, sub.ip)
	}
}

// Subscribers is how many streams are open.
func (h *liveHub[K]) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open
}

// watched reports whether a stream is open on watch, so nothing is
// rendered for nobody.
func (h *liveHub[K]) watched(watch K) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[watch]) > 0
}

// send hands an event to the streams on watch.
func (h *liveHub[K]) send(watch K, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs[watch] {
		sub.send(frame)
	}
}

// each calls fn with every open stream.
func (h *liveHub[K]) each(fn func(*liveSub[K])) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.subs {
		for sub := range subs {
			fn(sub)
		}
	}
}

// serve holds one stream on watch open until the browser leaves. opened,
// when set, runs once the stream is counted.
func (h *liveHub[K]) serve(w http.ResponseWriter, r *http.Request, most int, watch K, opened func()) {
	if refuseStreamNavigation(w, r) {
		return
	}
	sub, ok := h.subscribe(module.ClientAddr(r), most, watch)
	if !ok {
		http.Error(w, "Too many live feeds are open right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	defer h.unsubscribe(sub)
	if opened != nil {
		opened()
	}
	serveSSE(w, r, sub.ch)
}
