// Package battle finds battles in public killmails and sums each one up.
//
// It works on killmails alone and knows nothing of the database or the
// pages: Split tells which kills of one system belong to the same
// battle, and Build turns those kills into a report with its sides,
// pilots, losses and ships.
package battle

import (
	"cmp"
	"slices"
	"time"
)

// Party is one pilot on a killmail, as the victim or an attacker. On a
// victim, Damage is the damage taken.
type Party struct {
	Character   int64
	Corporation int64
	Alliance    int64
	Ship        int64
	Damage      int64
	FinalBlow   bool
}

// Kill is one killmail.
type Kill struct {
	ID        int64
	At        time.Time
	Victim    Party
	Value     float64
	Attackers []Party
}

// Group is who a pilot fights for: their alliance, else their player
// corporation, else the pilot alone. NPC corporations are not a group:
// two pilots who share one do not know each other.
type Group struct {
	Kind GroupKind `json:"k"`
	ID   int64     `json:"id"`
}

// GroupKind says what a Group's ID names.
type GroupKind int8

// The kinds of group.
const (
	NoGroup GroupKind = iota
	Alliance
	Corporation
	Pilot
)

// playerCorp says a corporation is run by players.
func playerCorp(id int64) bool { return id > 0 && (id < 1_000_000 || id >= 2_000_000) }

// Group is who this pilot fights for. An NPC has none.
func (p Party) Group() Group {
	switch {
	case p.Alliance > 0:
		return Group{Alliance, p.Alliance}
	case playerCorp(p.Corporation):
		return Group{Corporation, p.Corporation}
	case p.Character > 0:
		return Group{Pilot, p.Character}
	}
	return Group{}
}

// Two kills in one system belong to the same battle when the same people
// carry it from one to the other. How long the evidence holds depends on
// how much it says.
const (
	// A pilot who shot on one mail and died on the other, or died on
	// both, was in the fight the whole time.
	pilotGap = 15 * time.Minute
	// The same two groups shooting at each other.
	groupGap = 10 * time.Minute
	// The same attackers with an unrelated victim. In a battle the next
	// kill comes at once; a gate camp waits for its next visitor, and
	// two visitors are not one battle.
	attackerGap = 2 * time.Minute

	// MaxGap is the longest pause a battle can have.
	MaxGap = pilotGap
)

type groupPair struct{ a, b Group }

func pairOf(a, b Group) groupPair {
	if a.Kind > b.Kind || a.Kind == b.Kind && a.ID > b.ID {
		a, b = b, a
	}
	return groupPair{a, b}
}

// Split sorts one system's kills into battles, each in time order. Kills
// without a player among the attackers belong to none.
func Split(kills []Kill) [][]Kill {
	kills = slices.Clone(kills)
	slices.SortFunc(kills, func(a, b Kill) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID))
	})
	parent := make([]int, len(kills))
	for i := range parent {
		parent[i] = i
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	// The last kill each pilot died on, each pilot shot on, and each two
	// groups met on.
	died, shot := map[int64]int{}, map[int64]int{}
	met := map[groupPair]int{}
	link := func(i, j int, ok bool, gap time.Duration) {
		if ok && kills[i].At.Sub(kills[j].At) <= gap {
			parent[root(i)] = root(j)
		}
	}
	players := make([]bool, len(kills))
	for i, k := range kills {
		victim := k.Victim.Group()
		groups := map[Group]bool{}
		for _, a := range k.Attackers {
			if g := a.Group(); g.Kind != NoGroup {
				groups[g] = true
			}
			if a.Character <= 0 {
				continue
			}
			players[i] = true
			j, ok := died[a.Character]
			link(i, j, ok, pilotGap)
			j, ok = shot[a.Character]
			link(i, j, ok, attackerGap)
			shot[a.Character] = i
		}
		if c := k.Victim.Character; c > 0 {
			j, ok := died[c]
			link(i, j, ok, pilotGap)
			j, ok = shot[c]
			link(i, j, ok && j != i, pilotGap)
			died[c] = i
		}
		if victim.Kind == NoGroup {
			continue
		}
		for g := range groups {
			p := pairOf(victim, g)
			j, ok := met[p]
			link(i, j, ok, groupGap)
			met[p] = i
		}
	}
	place := map[int]int{}
	var out [][]Kill
	for i, k := range kills {
		if !players[i] {
			continue
		}
		r := root(i)
		n, ok := place[r]
		if !ok {
			n = len(out)
			place[r] = n
			out = append(out, nil)
		}
		out[n] = append(out[n], k)
	}
	return out
}
