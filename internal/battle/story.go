package battle

import (
	"cmp"
	"slices"
	"time"
)

// MomentKind says what a Moment is.
type MomentKind int8

// The moments a battle can turn on.
const (
	// TookLead: from here on Side was ahead in ISK destroyed.
	TookLead MomentKind = iota + 1
	// FirstCapital: the first capital ship lost, Loss in Report.Losses.
	FirstCapital
	// Heaviest: the ten minutes that cost the most ISK start here.
	Heaviest
	// Pause: the longest time without a loss starts here.
	Pause
	// LastLoss: Side lost its last ship while the others still lost some.
	LastLoss
)

// Moment is one point a battle turned on.
type Moment struct {
	Kind  MomentKind
	At    int // seconds from the start
	Side  int
	Loss  int
	Ships int
	Value float64
	Long  int // seconds
}

const (
	heavySpan = int(10 * time.Minute / time.Second)
	// A pause shorter than this is the ordinary rhythm of a fight.
	pauseLeast = int(5 * time.Minute / time.Second)
)

// Moments lists what a battle turned on, in time order. rank is the one
// Build was given.
func (r *Report) Moments(rank func(ship int64) int) []Moment {
	if len(r.Losses) == 0 {
		return nil
	}
	var out []Moment
	destroyed := make([]float64, len(r.Sides))
	leader, since := -1, 0
	capital := false
	last := make([]int, len(r.Sides))
	for i := range last {
		last[i] = -1
	}
	pause := Moment{Kind: Pause}
	heavy := Moment{Kind: Heaviest}
	from, sum := 0, 0.0
	for i, l := range r.Losses {
		own := r.Pilots[l.Pilot].Side
		last[own] = l.At
		if l.By != own {
			destroyed[l.By] += l.Value
			if leader < 0 || destroyed[l.By] > destroyed[leader] {
				if leader != l.By {
					since = l.At
				}
				leader = l.By
			}
		}
		if !capital && IsCapital(rank(l.Ship)) {
			capital = true
			out = append(out, Moment{Kind: FirstCapital, At: l.At, Side: own, Loss: i, Value: l.Value})
		}
		if i > 0 {
			if gap := l.At - r.Losses[i-1].At; gap > pause.Long {
				pause.At, pause.Long = r.Losses[i-1].At, gap
			}
		}
		for sum += l.Value; l.At-r.Losses[from].At > heavySpan; from++ {
			sum -= r.Losses[from].Value
		}
		if sum > heavy.Value {
			heavy.At, heavy.Value, heavy.Ships = r.Losses[from].At, sum, i-from+1
		}
	}
	end := r.Losses[len(r.Losses)-1].At
	if leader >= 0 {
		out = append(out, Moment{Kind: TookLead, At: since, Side: leader, Value: destroyed[leader]})
	}
	if end-r.Losses[0].At > 2*heavySpan && heavy.Value > 0 {
		out = append(out, heavy)
	}
	if pause.Long >= pauseLeast {
		out = append(out, pause)
	}
	for i, at := range last {
		if at >= 0 && end-at >= pauseLeast {
			out = append(out, Moment{Kind: LastLoss, At: at, Side: i})
		}
	}
	slices.SortStableFunc(out, func(a, b Moment) int { return cmp.Or(a.At-b.At, int(a.Kind-b.Kind)) })
	return out
}

// Staying is how well one side kept itself in the fight.
type Staying struct {
	Ships     int // flown by its pilots, pods aside
	Reshipped int // pilots who were seen in another ship after losing one
	Back      int // seconds from such a loss to the next killmail, the median
	LastLoss  int // seconds from the start, -1 when it lost nothing
}

// Staying sums up one side.
func (r *Report) Staying(side int) Staying {
	s := Staying{LastLoss: -1}
	var back []int
	for _, p := range r.Pilots {
		if p.Side != side || p.Character <= 0 {
			continue
		}
		lost, again := -1, false
		for _, h := range p.Hulls {
			if IsCapsule(h.Ship) {
				continue
			}
			s.Ships++
			if lost >= 0 && h.First >= lost {
				back = append(back, h.First-lost)
				again, lost = true, -1
			}
			if h.Loss > 0 {
				lost = h.Last
			}
		}
		if again {
			s.Reshipped++
		}
	}
	for _, l := range r.Losses {
		if r.Pilots[l.Pilot].Side == side {
			s.LastLoss = l.At
		}
	}
	if len(back) > 0 {
		slices.Sort(back)
		s.Back = back[len(back)/2]
	}
	return s
}
