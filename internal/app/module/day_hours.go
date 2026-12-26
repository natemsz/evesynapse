package module

import (
	"fmt"
	"slices"
)

// DayHour is one hour of the day in the "hours" partial: how often something
// happened in it, and that as a share of the busiest hour in percent.
type DayHour struct {
	Hour int
	N    int64
	Pct  int
}

// DayHours are a day's hours from their counts, nil when nothing was counted.
func DayHours(counts [24]int64) []DayHour {
	top := slices.Max(counts[:])
	if top <= 0 {
		return nil
	}
	hours := make([]DayHour, len(counts))
	for h, n := range counts {
		hours[h] = DayHour{Hour: h, N: n}
		if n > 0 {
			hours[h].Pct = max(3, int(n*100/top)) // a lone kill still shows
		}
	}
	return hours
}

// BusiestHours names the three hours in a row, past midnight too, in which
// the most happened: "18:00–21:00 EVE".
func BusiestHours(hours []DayHour) string {
	if len(hours) == 0 {
		return ""
	}
	most, at := int64(-1), 0
	for h := range hours {
		if n := hours[h].N + hours[(h+1)%24].N + hours[(h+2)%24].N; n > most {
			most, at = n, h
		}
	}
	return fmt.Sprintf("%02d:00–%02d:00 EVE", at, (at+3)%24)
}
