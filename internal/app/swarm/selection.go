package swarm

import "time"

// Unknown or stale peers receive only public keys. A warming peer gets
// only advertised kinds. A regular ES peer can still serve public misses.
func (app *Mod) pullKinds(id string, now time.Time) map[string]bool {
	app.SwarmCover.Mu.Lock()
	defer app.SwarmCover.Mu.Unlock()
	c, ok := app.SwarmCover.ByPeer[id]
	if ok && now.Sub(c.At) < 2*SwarmCoverRefresh {
		if c.ServesStructures {
			return map[string]bool{SwarmKindTypeName: true, SwarmKindHistory: true, SwarmKindCorporation: true, SwarmKindAlliance: true, SwarmKindContract: true, SwarmKindStructure: true, SwarmKindGlobalSnapshot: true}
		}
		return c.Kinds
	}
	return nil
}

func eligiblePull(kind string, kinds map[string]bool) bool {
	if kind == SwarmKindStructure {
		return kinds[kind]
	}
	return ValidSwarmKind(kind) && (len(kinds) == 0 || kinds[kind])
}

// Preserve the history allowance while reserving room for each other
// queue. Rotate within queues so a full response cannot strand the tail.
func selectPullKeys(all []SwarmPullKey, kinds map[string]bool, round uint64, fresh map[string]bool) []SwarmPullKey {
	queues := map[string][]SwarmPullKey{}
	seen := map[SwarmPullKey]bool{}
	for _, k := range all {
		if seen[k] || !eligiblePull(k.Kind, kinds) {
			continue
		}
		seen[k] = true
		queues[k.Kind] = append(queues[k.Kind], k)
	}
	order := []string{SwarmKindGlobalSnapshot, SwarmKindTypeName, SwarmKindContract, SwarmKindCorporation, SwarmKindAlliance, SwarmKindStructure, SwarmKindHistory}
	out := make([]SwarmPullKey, 0, MaxSwarmDemandKeys)
	take := func(kind string, n int) {
		q := queues[kind]
		for len(q) > 0 && n > 0 && len(out) < MaxSwarmDemandKeys {
			out = append(out, q[0])
			q = q[1:]
			n--
		}
		queues[kind] = q
	}
	for _, kind := range order {
		q := queues[kind]
		if len(q) == 0 {
			continue
		}
		offset := int(round % uint64(len(q)))
		q = append(q[offset:], q[:offset]...)
		if kind == SwarmKindHistory {
			var held, unknown []SwarmPullKey
			for _, k := range q {
				if fresh[k.Key] {
					held = append(held, k)
				} else {
					unknown = append(unknown, k)
				}
			}
			// Keep at least four places for discovery even when a peer
			// advertises more fresh rows than can fit in one response.
			reserve := min(4, len(unknown))
			held = held[:min(len(held), MaxSwarmHistoryDemand-reserve)]
			q = append(held, unknown...)
			q = q[:min(len(q), MaxSwarmHistoryDemand)]
		}
		queues[kind] = q
		take(kind, 4)
	}
	take(SwarmKindHistory, MaxSwarmHistoryDemand-4)
	for len(out) < MaxSwarmDemandKeys {
		before := len(out)
		for _, kind := range order {
			take(kind, 1)
		}
		if len(out) == before {
			break
		}
	}
	return out
}

// Hints affect only ordering. Never stage from the hint, defer an ESI
// request because of one, or let a peer add demand to the local queue.
type historyHint struct {
	at   time.Time
	keys map[string]bool
}

func (app *Mod) historyHintFor(id string, now time.Time) map[string]bool {
	c := &app.SwarmCover
	c.Mu.Lock()
	defer c.Mu.Unlock()
	h := c.hints[id]
	if now.Sub(h.at) >= 15*time.Minute {
		return nil
	}
	return h.keys
}
func (app *Mod) rememberHistory(id string, now time.Time, asked []SwarmPullKey, fresh []string, entries []SwarmSignedEntry) {
	pending := map[string]bool{}
	for _, k := range asked {
		if k.Kind == SwarmKindHistory {
			pending[k.Key] = true
		}
	}
	for _, e := range entries {
		if e.Kind == SwarmKindHistory {
			delete(pending, e.Key)
		}
	}
	keys := map[string]bool{}
	for _, k := range fresh {
		if pending[k] {
			keys[k] = true
		}
	}
	c := &app.SwarmCover
	c.Mu.Lock()
	defer c.Mu.Unlock()
	for peer, h := range c.hints {
		if now.Sub(h.at) >= 15*time.Minute {
			delete(c.hints, peer)
		}
	}
	if len(keys) == 0 {
		delete(c.hints, id)
		return
	}
	if c.hints == nil {
		c.hints = map[string]historyHint{}
	}
	c.hints[id] = historyHint{now, keys}
}
