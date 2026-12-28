package module

import (
	"fmt"
	"math"
)

// SecRound is a security status as EVE shows it: one decimal, with
// anything above 0.0 and under 0.05 shown as 0.1 (it is still
// high enough to count as low-sec, not null). tier is the color
// step, 0 (null) to 10 (1.0).
func SecRound(sec float64) (text string, tier int) {
	r := math.Round(sec*10) / 10
	switch {
	case sec > 0 && sec < 0.05:
		r = 0.1
	case r == 0:
		r = 0 // never "-0.0"
	}
	if r <= 0 {
		return fmt.Sprintf("%.1f", r), 0
	}
	return fmt.Sprintf("%.1f", r), int(math.Round(r * 10))
}
