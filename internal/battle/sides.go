package battle

import (
	"cmp"
	"slices"
)

// Which side a group fought on, counted from 0. Two sides are the rule;
// a group that shot at both, or stood with neither, is on a third.
const thirdParty = 2

const (
	// A group is a third party when at least this much of what the kills
	// say about it speaks against the side it would be on.
	thirdPartyShare = 0.4
	// How many pairs of enemies to start from. The split that explains
	// the most kills wins.
	sideStarts = 12
)

// tie is what the kills say about a group and one other: above 0 when
// they shot together more than at each other, below 0 when they shot at
// each other more.
type tie struct {
	to int
	w  float64
}

// ties holds every group of a battle and how each stands to the others.
type ties struct {
	groups []Group
	near   [][]tie
	// hostile lists the pairs that shot at each other the most, the most
	// first.
	hostile [][2]int
}

// countTies reads the ties off the kills. Each kill has one vote, shared
// out by how many pilots each group had on it, so one kill with 200
// attackers does not outweigh 20 kills.
func countTies(kills []Kill) *ties {
	t := &ties{}
	index := map[Group]int{}
	of := func(g Group) int {
		i, ok := index[g]
		if !ok {
			i = len(t.groups)
			index[g] = i
			t.groups = append(t.groups, g)
		}
		return i
	}
	type votes struct{ with, against float64 }
	all := map[[2]int]*votes{}
	vote := func(a, b int) *votes {
		k := [2]int{min(a, b), max(a, b)}
		v := all[k]
		if v == nil {
			v = &votes{}
			all[k] = v
		}
		return v
	}
	for _, k := range kills {
		pilots := map[int]int{}
		var on []int
		total := 0.0
		for _, a := range k.Attackers {
			g := a.Group()
			if g.Kind == NoGroup {
				continue
			}
			i := of(g)
			if pilots[i] == 0 {
				on = append(on, i)
			}
			pilots[i]++
			total++
		}
		victim := -1
		if g := k.Victim.Group(); g.Kind != NoGroup {
			victim = of(g)
		}
		for n, g := range on {
			if victim >= 0 && g != victim {
				vote(g, victim).against += float64(pilots[g]) / total
			}
			for _, h := range on[n+1:] {
				vote(g, h).with += float64(min(pilots[g], pilots[h])) / total
			}
		}
	}
	pairs := make([][2]int, 0, len(all))
	for p := range all {
		pairs = append(pairs, p)
	}
	slices.SortFunc(pairs, func(a, b [2]int) int {
		return cmp.Or(cmp.Compare(all[b].against, all[a].against), a[0]-b[0], a[1]-b[1])
	})
	t.near = make([][]tie, len(t.groups))
	for _, p := range pairs {
		v := all[p]
		if v.against > 0 && len(t.hostile) < sideStarts {
			t.hostile = append(t.hostile, p)
		}
		w := v.with - v.against
		t.near[p[0]] = append(t.near[p[0]], tie{p[1], w})
		t.near[p[1]] = append(t.near[p[1]], tie{p[0], w})
	}
	return t
}

// split puts every group on side 1 or -1, starting from two enemies, and
// says how well the result fits: the ties it agrees with less the ties
// it goes against.
func (t *ties) split(a, b int) (side []int, fit float64) {
	side = make([]int, len(t.groups))
	pull := make([]float64, len(t.groups)) // toward side 1
	put := func(i, s int) {
		for _, x := range t.near[i] {
			pull[x.to] += x.w * float64(s-side[i])
		}
		side[i] = s
	}
	toward := func(i int) int {
		if pull[i] < 0 {
			return -1
		}
		return 1
	}
	put(a, 1)
	if b != a {
		put(b, -1)
	}
	// Each step places the group with the clearest tie to those placed.
	for {
		next := -1
		for i := range side {
			if side[i] == 0 && (next < 0 || max(pull[i], -pull[i]) > max(pull[next], -pull[next])) {
				next = i
			}
		}
		if next < 0 {
			break
		}
		put(next, toward(next))
	}
	// Then whoever stands on the wrong side moves over.
	for range 20 {
		moved := false
		for i := range side {
			if pull[i]*float64(side[i]) < 0 {
				put(i, -side[i])
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	for i := range side {
		fit += pull[i] * float64(side[i])
	}
	return side, fit
}

// apart takes the third parties off the two sides, the clearest one
// first, as each that leaves can settle where the others stand.
func (t *ties) apart(side []int) {
	for {
		worst, share := -1, thirdPartyShare
		for i := range side {
			if side[i] == 0 {
				continue
			}
			with, against := 0.0, 0.0
			for _, x := range t.near[i] {
				if w := x.w * float64(side[x.to]*side[i]); w > 0 {
					with += w
				} else {
					against -= w
				}
			}
			if s := against / (with + against); with+against > 0 && s > share {
				worst, share = i, s
			}
		}
		if worst < 0 {
			return
		}
		side[worst] = 0
	}
}

// sidesOf puts every group of a battle on a side.
func sidesOf(kills []Kill) map[Group]int {
	t := countTies(kills)
	if len(t.groups) == 0 {
		return nil
	}
	starts := t.hostile
	if len(starts) == 0 {
		starts = [][2]int{{0, 0}}
	}
	var side []int
	best := 0.0
	for _, p := range starts {
		if s, fit := t.split(p[0], p[1]); side == nil || fit > best {
			side, best = s, fit
		}
	}
	t.apart(side)
	out := make(map[Group]int, len(side))
	for i, g := range t.groups {
		out[g] = [3]int{1, thirdParty, 0}[side[i]+1]
	}
	return out
}
