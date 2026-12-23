package battle

import (
	"cmp"
	"slices"
	"time"
)

// Report is one battle, summed up from its killmails. It holds ids and
// figures only; names come from the caller. The JSON is what is stored,
// so its keys are short and a changed key needs a rebuild.
type Report struct {
	Start  time.Time `json:"s"`
	End    time.Time `json:"e"`
	Sides  []Side    `json:"sd"`
	Pilots []Entry   `json:"p"`
	Losses []Loss    `json:"l"`
}

// Side is one side's totals.
type Side struct {
	Groups    []GroupLine `json:"g"`
	Pilots    int         `json:"p"`
	Lost      int         `json:"n"`
	Value     float64     `json:"v"` // what the side lost
	Destroyed float64     `json:"d"` // what it killed
	Damage    int64       `json:"dmg"`
	Both      bool        `json:"b,omitempty"` // it fought both of the others
}

// GroupLine is one group's part in a side.
type GroupLine struct {
	Group
	Pilots int     `json:"p"`
	Lost   int     `json:"n,omitempty"`
	Value  float64 `json:"v,omitempty"`
	Damage int64   `json:"d,omitempty"`
}

// Entry is one pilot, or one structure that was lost or shot.
type Entry struct {
	Character   int64   `json:"c,omitempty"`
	Corporation int64   `json:"o,omitempty"`
	Alliance    int64   `json:"a,omitempty"`
	Side        int     `json:"s,omitempty"`
	Hulls       []Hull  `json:"h"`
	Damage      int64   `json:"d,omitempty"`
	Kills       int     `json:"k,omitempty"` // kills they are on
	FinalBlows  int     `json:"f,omitempty"`
	Value       float64 `json:"v,omitempty"` // what they lost
}

// Hull is one ship a pilot flew, from the first kill it is on to the
// last.
type Hull struct {
	Ship   int64 `json:"t"`
	First  int   `json:"b,omitempty"` // seconds from the start
	Last   int   `json:"e,omitempty"`
	Damage int64 `json:"d,omitempty"`
	Kills  int   `json:"k,omitempty"`
	Loss   int64 `json:"l,omitempty"` // the killmail that ended it
}

// Loss is one ship lost.
type Loss struct {
	ID        int64   `json:"i"`
	At        int     `json:"t,omitempty"` // seconds from the start
	Pilot     int     `json:"p,omitempty"` // whose, in Report.Pilots
	Ship      int64   `json:"s"`
	Value     float64 `json:"v,omitempty"`
	Attackers int     `json:"n"`
	By        int     `json:"b,omitempty"` // the side that dealt the most damage
}

// What it takes to be a battle rather than a gank or a skirmish.
const (
	// MinKills is the fewest killmails a battle has.
	MinKills       = 5
	minimumPilots  = 10
	minimumPerSide = 2
)

type entryKey struct{ character, corporation, structure int64 }

// Build sums up one battle. rank orders ships, the biggest first, so the
// pilots of a side list its capitals before its frigates. ok is false
// when the kills do not amount to a battle: too few ships or pilots, or
// victims who had nothing to do with each other.
func Build(kills []Kill, rank func(ship int64) int) (r *Report, ok bool) {
	if len(kills) < MinKills {
		return nil, false
	}
	sides := sidesOf(kills)
	start := kills[0].At
	r = &Report{Start: start, End: kills[len(kills)-1].At, Sides: make([]Side, 2)}
	index := map[entryKey]int{}
	entry := func(p Party) int {
		k := entryKey{character: p.Character}
		if p.Character <= 0 {
			// A structure: one line per type and corporation.
			k = entryKey{corporation: p.Corporation, structure: p.Ship}
		}
		i, seen := index[k]
		if !seen {
			i = len(r.Pilots)
			index[k] = i
			r.Pilots = append(r.Pilots, Entry{Character: p.Character, Corporation: p.Corporation, Alliance: p.Alliance, Side: sides[p.Group()]})
		}
		return i
	}
	hull := func(e *Entry, ship int64, at int) *Hull {
		for i := len(e.Hulls) - 1; i >= 0; i-- {
			if h := &e.Hulls[i]; h.Ship == ship && h.Loss == 0 {
				h.Last = at
				return h
			}
		}
		e.Hulls = append(e.Hulls, Hull{Ship: ship, First: at, Last: at})
		return &e.Hulls[len(e.Hulls)-1]
	}
	// fired is the ship a pod's damage came from. Drones and missiles
	// land after their ship is gone, and the mail then names the pod.
	fired := func(e *Entry, ship int64) *Hull {
		if IsCapsule(ship) {
			for i := len(e.Hulls) - 1; i >= 0; i-- {
				if !IsCapsule(e.Hulls[i].Ship) {
					return &e.Hulls[i]
				}
			}
		}
		return nil
	}
	for _, k := range kills {
		at := int(k.At.Sub(start) / time.Second)
		dealt := map[int]int64{}
		for _, a := range k.Attackers {
			if a.Group().Kind == NoGroup {
				continue
			}
			i := entry(a)
			e := &r.Pilots[i]
			e.Damage += a.Damage
			e.Kills++
			if a.FinalBlow {
				e.FinalBlows++
			}
			if a.Ship > 0 {
				h := fired(e, a.Ship)
				if h == nil {
					h = hull(e, a.Ship, at)
				}
				h.Damage += a.Damage
				h.Kills++
			}
			dealt[e.Side] += a.Damage + 1
		}
		if k.Victim.Group().Kind == NoGroup {
			continue
		}
		i := entry(k.Victim)
		e := &r.Pilots[i]
		e.Value += k.Value
		hull(e, k.Victim.Ship, at).Loss = k.ID
		by, most := -1, int64(0)
		for s := range thirdParty + 1 {
			if s != e.Side && dealt[s] > most {
				by, most = s, dealt[s]
			}
		}
		if by < 0 {
			by = e.Side // lost to their own side
		}
		r.Losses = append(r.Losses, Loss{ID: k.ID, At: at, Pilot: i, Ship: k.Victim.Ship, Value: k.Value, Attackers: len(k.Attackers), By: by})
	}
	r.total()
	if !r.isBattle() {
		return nil, false
	}
	r.arrange(rank)
	return r, true
}

// total adds the pilots and losses up by side and by group.
func (r *Report) total() {
	third := slices.ContainsFunc(r.Pilots, func(e Entry) bool { return e.Side == thirdParty })
	if third {
		r.Sides = append(r.Sides, Side{Both: true})
	}
	lines := make([]map[Group]*GroupLine, len(r.Sides))
	for i := range lines {
		lines[i] = map[Group]*GroupLine{}
	}
	line := func(e Entry) *GroupLine {
		g := Party{Character: e.Character, Corporation: e.Corporation, Alliance: e.Alliance}.Group()
		l := lines[e.Side][g]
		if l == nil {
			l = &GroupLine{Group: g}
			lines[e.Side][g] = l
		}
		return l
	}
	for _, e := range r.Pilots {
		s, l := &r.Sides[e.Side], line(e)
		if e.Character > 0 {
			s.Pilots++
			l.Pilots++
		}
		s.Damage += e.Damage
		l.Damage += e.Damage
	}
	for _, x := range r.Losses {
		e := r.Pilots[x.Pilot]
		s, l := &r.Sides[e.Side], line(e)
		s.Lost++
		s.Value += x.Value
		l.Lost++
		l.Value += x.Value
		if x.By != e.Side {
			r.Sides[x.By].Destroyed += x.Value
		}
	}
	for i := range r.Sides {
		for _, l := range lines[i] {
			r.Sides[i].Groups = append(r.Sides[i].Groups, *l)
		}
		slices.SortFunc(r.Sides[i].Groups, func(a, b GroupLine) int {
			return cmp.Or(b.Pilots-a.Pilots, cmp.Compare(b.Damage, a.Damage), cmp.Compare(a.ID, b.ID))
		})
	}
}

// isBattle says there were enough ships and pilots, and that each of the
// two sides was more than strangers who met the same trouble: at least
// two of its pilots fly together or shot back.
func (r *Report) isBattle() bool {
	pilots := 0
	for _, s := range r.Sides {
		pilots += s.Pilots
	}
	if len(r.Losses) < MinKills || pilots < minimumPilots {
		return false
	}
	for i := range 2 {
		s := r.Sides[i]
		if len(s.Groups) == 0 {
			return false
		}
		fought := 0
		for _, e := range r.Pilots {
			if e.Side == i && e.Kills > 0 {
				fought++
			}
		}
		if fought < minimumPerSide && s.Groups[0].Pilots < minimumPerSide {
			return false
		}
	}
	return true
}

// arrange puts the side that destroyed the most first, and each side's
// pilots in the order a reader looks for them: the biggest ships, then
// the dearest losses, then the most damage.
func (r *Report) arrange(rank func(ship int64) int) {
	was := []int{0, 1, 2}[:len(r.Sides)]
	slices.SortStableFunc(was, func(a, b int) int { return cmp.Compare(r.Sides[b].Destroyed, r.Sides[a].Destroyed) })
	sides, now := make([]Side, len(was)), make([]int, len(was))
	for n, i := range was {
		sides[n], now[i] = r.Sides[i], n
	}
	r.Sides = sides
	for i := range r.Pilots {
		r.Pilots[i].Side = now[r.Pilots[i].Side]
	}
	for i := range r.Losses {
		r.Losses[i].By = now[r.Losses[i].By]
	}
	best := make([]int, len(r.Pilots))
	order := make([]int, len(r.Pilots))
	for i, e := range r.Pilots {
		order[i] = i
		best[i] = 1 << 30
		for _, h := range e.Hulls {
			if !IsCapsule(h.Ship) {
				best[i] = min(best[i], rank(h.Ship))
			}
		}
	}
	slices.SortFunc(order, func(a, b int) int {
		x, y := r.Pilots[a], r.Pilots[b]
		return cmp.Or(x.Side-y.Side, best[a]-best[b], cmp.Compare(y.Value, x.Value), cmp.Compare(y.Damage, x.Damage), cmp.Compare(x.Character, y.Character))
	})
	pilots, to := make([]Entry, len(order)), make([]int, len(order))
	for n, i := range order {
		pilots[n], to[i] = r.Pilots[i], n
	}
	r.Pilots = pilots
	for i := range r.Losses {
		r.Losses[i].Pilot = to[r.Losses[i].Pilot]
	}
}
