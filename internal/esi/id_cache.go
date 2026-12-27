package esi

import (
	"sync"

	"evesynapse/internal/memsize"
)

// idCache keeps what is known about EVE IDs (a name, a group) in this
// process. The zero value is ready to use, from any goroutine.
type idCache[V comparable] struct {
	mu sync.RWMutex
	m  map[int64]V
}

func (c *idCache[V]) get(id int64) (V, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.m[id]
	return v, ok
}

// put keeps v for id and reports whether that is news.
func (c *idCache[V]) put(id int64, v V) (changed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[int64]V{}
	}
	old, known := c.m[id]
	c.m[id] = v
	return !known || old != v
}

func (c *idCache[V]) drop(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, id)
}

// split answers the IDs it knows and lists the others, each positive ID
// once, in the order asked.
func (c *idCache[V]) split(ids []int64) (known map[int64]V, missing []int64) {
	todo := dedupePositiveIDs(ids)
	known = make(map[int64]V, len(todo))
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, id := range todo {
		if v, ok := c.m[id]; ok {
			known[id] = v
		} else {
			missing = append(missing, id)
		}
	}
	return known, missing
}

// size is how many IDs are known and the memory they take, estimated.
func (c *idCache[V]) size() (n int, bytes int64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.m), memsize.Of(c.m)
}
