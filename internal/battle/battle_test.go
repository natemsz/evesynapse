package battle

import (
	"slices"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// Pilots are numbered by who they fly for: 101 to 199 for alliance 1, and
// so on. Alliance ids start at 99000001.
func pilot(n int64) Party {
	return Party{Character: 90000000 + n, Corporation: 98000000 + n/100, Alliance: 99000000 + n/100, Ship: 600 + n/100, Damage: 100}
}

func kill(id int64, minute float64, victim int64, by ...int64) Kill {
	k := Kill{ID: id, At: noon.Add(time.Duration(minute * float64(time.Minute))), Victim: pilot(victim), Value: 10}
	for i, n := range by {
		a := pilot(n)
		a.FinalBlow = i == 0
		k.Attackers = append(k.Attackers, a)
	}
	return k
}

func ids(battles [][]Kill) (out [][]int64) {
	for _, b := range battles {
		var in []int64
		for _, k := range b {
			in = append(in, k.ID)
		}
		out = append(out, in)
	}
	return out
}

func same(a [][]int64, b ...[]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for j := range a[i] {
			if a[i][j] != b[i][j] {
				return false
			}
		}
	}
	return true
}

func TestSplitKeepsAFightTogether(t *testing.T) {
	// Alliance 1 and 2 trade kills for half an hour, never quiet for
	// more than ten minutes, with other pilots each time.
	got := ids(Split([]Kill{
		kill(1, 0, 201, 101, 102), kill(2, 8, 103, 202, 203), kill(3, 17, 204, 104, 105), kill(4, 26, 106, 205),
	}))
	if !same(got, []int64{1, 2, 3, 4}) {
		t.Errorf("one fight came out as %v", got)
	}
}

func TestSplitTellsNeighborsApart(t *testing.T) {
	// Two fights in the same system at the same minute with nobody in
	// common.
	got := ids(Split([]Kill{
		kill(1, 0, 201, 101), kill(2, 0.5, 401, 301), kill(3, 1, 102, 202), kill(4, 1.5, 302, 402),
	}))
	if !same(got, []int64{1, 3}, []int64{2, 4}) {
		t.Errorf("two fights side by side came out as %v", got)
	}
}

func TestSplitSeparatesACampsVisitors(t *testing.T) {
	// Alliance 1 camps a gate. Its victims come five minutes apart and
	// have nothing to do with each other.
	got := ids(Split([]Kill{kill(1, 0, 201, 101, 102), kill(2, 5, 301, 101, 102), kill(3, 10, 401, 101, 102)}))
	if !same(got, []int64{1}, []int64{2}, []int64{3}) {
		t.Errorf("a gate camp came out as %v", got)
	}
}

func TestSplitFollowsAPilotWhoCameBack(t *testing.T) {
	// 201 dies, comes back in a new ship 14 minutes later and dies to
	// somebody else. After 16 minutes it is another fight.
	got := ids(Split([]Kill{kill(1, 0, 201, 101), kill(2, 14, 201, 301), kill(3, 30.1, 201, 401)}))
	if !same(got, []int64{1, 2}, []int64{3}) {
		t.Errorf("a pilot who came back gave %v", got)
	}
}

func TestSplitLeavesOutKillsByNPCs(t *testing.T) {
	npc := Kill{ID: 2, At: noon, Victim: pilot(201), Attackers: []Party{{Corporation: 1000125, Ship: 5, Damage: 9, FinalBlow: true}}}
	if got := ids(Split([]Kill{kill(1, 0, 201, 101), npc})); !same(got, []int64{1}) {
		t.Errorf("a kill by NPCs joined a battle: %v", got)
	}
}

// bigFight is alliance 1 with its friend 3 against 2, with 4 shooting at
// both sides.
func bigFight() []Kill {
	return []Kill{
		kill(1, 0, 201, 101, 102, 301),
		kill(2, 1, 202, 101, 103, 302),
		kill(3, 2, 104, 203, 204, 205),
		kill(4, 3, 203, 102, 301, 303),
		kill(5, 4, 303, 204, 205),
		kill(6, 5, 206, 103, 302),
		kill(7, 6, 105, 401, 402),
		kill(8, 7, 207, 401, 402),
		kill(9, 8, 204, 101, 301),
	}
}

func anyRank(int64) int { return 0 }

func TestBuildFindsTheSides(t *testing.T) {
	r, ok := Build(bigFight(), anyRank)
	if !ok {
		t.Fatal("nine kills with two sides are a battle")
	}
	side := map[int64]int{}
	for _, p := range r.Pilots {
		side[p.Alliance-99000000] = p.Side
	}
	if side[1] != side[3] || side[1] == side[2] {
		t.Errorf("alliances 1 and 3 fought together against 2, got sides %v", side)
	}
	if side[4] != thirdParty || len(r.Sides) != 3 {
		t.Errorf("alliance 4 shot at both sides and belongs to neither, got side %d of %d", side[4], len(r.Sides))
	}
	// The side that destroyed the most comes first.
	if side[1] != 0 {
		t.Errorf("alliance 1 destroyed the most and is on side %d", side[1])
	}
	a, b := r.Sides[0], r.Sides[1]
	if a.Pilots != 8 || a.Lost != 3 || a.Value != 30 || a.Destroyed != 50 {
		t.Errorf("first side: %+v", a)
	}
	if b.Pilots != 7 || b.Lost != 6 || b.Value != 60 || b.Destroyed != 20 {
		t.Errorf("second side: %+v", b)
	}
}

func TestBuildKeepsAThreeWayFight(t *testing.T) {
	// Three alliances, each against both others. Two of them lead a side
	// each; the third is on neither.
	r, ok := Build([]Kill{
		kill(1, 0, 201, 101, 102), kill(2, 1, 301, 103, 104), kill(3, 2, 105, 202, 203), kill(4, 3, 302, 204, 205),
		kill(5, 4, 106, 303, 304), kill(6, 5, 206, 305, 306),
	}, anyRank)
	if !ok || len(r.Sides) != 3 {
		t.Fatalf("a three-way fight gave ok %v, %+v", ok, r)
	}
}

func TestBuildAddsUpEachPilot(t *testing.T) {
	kills := bigFight()
	kills = append(kills, kill(10, 9, 201, 101))
	pod := kill(11, 9.2, 201, 101)
	pod.Victim.Ship = capsule
	kills = append(kills, pod)
	r, ok := Build(kills, anyRank)
	if !ok {
		t.Fatal("not a battle")
	}
	var lost, shot *Entry
	for i := range r.Pilots {
		switch r.Pilots[i].Character {
		case 90000201:
			lost = &r.Pilots[i]
		case 90000101:
			shot = &r.Pilots[i]
		}
	}
	// 201 lost two of the same ship, one after the other, and its pod.
	if len(lost.Hulls) != 3 || lost.Hulls[0].Loss != 1 || lost.Hulls[1].Loss != 10 || lost.Hulls[2].Loss != 11 || lost.Value != 30 {
		t.Errorf("pilot 201: %+v", lost)
	}
	if shot.Kills != 5 || shot.Damage != 500 || shot.FinalBlows != 5 || len(shot.Hulls) != 1 || shot.Hulls[0].Last != 552 {
		t.Errorf("pilot 101: %+v", shot)
	}
	for _, l := range r.Losses {
		if e := r.Pilots[l.Pilot]; l.ID == 3 && e.Character != 90000104 {
			t.Errorf("kill 3 is on pilot %d", e.Character)
		}
	}
}

func TestBuildPutsTheBiggestShipsFirst(t *testing.T) {
	kills := bigFight()
	kills[8].Attackers[1].Ship = 11567 // pilot 301 brings a titan
	r, _ := Build(kills, func(ship int64) int {
		if ship == 11567 {
			return 1
		}
		return 50
	})
	if first := r.Pilots[0]; first.Character != 90000301 {
		t.Errorf("the first pilot listed is %d, not the one in the titan", first.Character)
	}
}

func TestBuildTurnsDownWhatIsNoBattle(t *testing.T) {
	few := bigFight()[:4]
	if _, ok := Build(few, anyRank); ok {
		t.Error("four kills are no battle")
	}
	// Six strangers who ran into the same camp one after the other.
	var ganks []Kill
	for i := range int64(6) {
		ganks = append(ganks, kill(i+1, float64(i), 201+i*100, 101, 102, 103, 104))
	}
	if r, ok := Build(ganks, anyRank); ok {
		t.Errorf("a gang that caught six strangers is no battle: %+v", r.Sides)
	}
}

func TestRankPutsCapitalsBeforeFrigates(t *testing.T) {
	titan, frigate, structure, depot := Rank(30, 6), Rank(25, 6), Rank(1657, 65), Rank(1246, 22)
	if !(structure < titan && titan < frigate && frigate < depot) {
		t.Errorf("order: structure %d, titan %d, frigate %d, depot %d", structure, titan, frigate, depot)
	}
}

func TestMomentsTellHowTheFightWent(t *testing.T) {
	// Side 0 takes the lead on its second kill, the 30 minute mark opens
	// the dearest ten minutes, and side 0 stops dying at minute 12.
	r := &Report{Sides: make([]Side, 2), Pilots: []Entry{{Character: 1, Side: 0}, {Character: 2, Side: 1}}}
	for _, l := range []struct {
		minute, pilot int
		value         float64
	}{{0, 0, 5}, {2, 1, 4}, {4, 1, 4}, {12, 0, 1}, {30, 1, 50}, {38, 1, 60}, {41, 1, 1}} {
		r.Losses = append(r.Losses, Loss{At: l.minute * 60, Pilot: l.pilot, Ship: 600, Value: l.value, By: 1 - l.pilot})
	}
	want := []Moment{
		{Kind: FirstCapital, At: 0, Side: 0, Value: 5},
		{Kind: TookLead, At: 4 * 60, Side: 0, Value: 119},
		{Kind: Pause, At: 12 * 60, Long: 18 * 60},
		{Kind: LastLoss, At: 12 * 60, Side: 0},
		{Kind: Heaviest, At: 30 * 60, Ships: 2, Value: 110},
	}
	if got := r.Moments(func(int64) int { return 1 }); !slices.Equal(got, want) {
		t.Errorf("moments are\n%+v, want\n%+v", got, want)
	}
}

func TestStayingCountsWhoCameBack(t *testing.T) {
	// One pilot loses two ships and is seen again after 3 and 5 minutes,
	// one swaps ships without a loss, one never returns.
	r := &Report{Sides: make([]Side, 2), Pilots: []Entry{
		{Character: 1, Hulls: []Hull{{Ship: 600, Last: 60, Loss: 1}, {Ship: capsule, First: 61, Last: 61, Loss: 2}, {Ship: 601, First: 240, Last: 300, Loss: 3}, {Ship: 602, First: 600, Last: 700}}},
		{Character: 2, Hulls: []Hull{{Ship: 600, Last: 100}, {Ship: 601, First: 200, Last: 300}}},
		{Character: 3, Hulls: []Hull{{Ship: 600, Last: 400, Loss: 4}}},
	}, Losses: []Loss{{At: 60}, {At: 400, Pilot: 2}}}
	if got, want := r.Staying(0), (Staying{Ships: 6, Reshipped: 1, Back: 300, LastLoss: 400}); got != want {
		t.Errorf("staying is %+v, want %+v", got, want)
	}
}
