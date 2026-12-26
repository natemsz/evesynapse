package pricing

import (
	"fmt"
	"strconv"
	"time"

	"evesynapse/internal/humanize"
)

// NoMarketNote leads every no-real-market note; a page that also lists
// the true value's basis skips it when the note already says it.
const NoMarketNote = "No real market"

// ValueNote is the engine's one wording of why an item's estimated value
// (Mark) is what it is, when that needs saying: no real market (and what
// the value rests on), an NPC seeded price, or our own record of trades
// standing in for an empty book. Every page shows this note through the
// one price hover (no page writes its own). "" when the
// value is the ordinary book and history figure.
func ValueNote(p ItemPrice) string {
	switch {
	case p.Seeded:
		return "NPC seeded price: a fixed price CCP sells at"
	case p.Source == SourceContractHistory:
		return NoMarketNote + ": estimated value " + contractBasis(p) + verifiedAgo(p.UpdatedAt, time.Now())
	case p.NoMarket:
		return NoMarketNote + ": estimated value from the order book and its history"
	case p.Source == SourceRegionMicrostructure && p.RawBestSell <= 0 && p.HMid > 0:
		return "Nothing listed now: estimated value from recent market trades"
	}
	return ""
}

// contractBasis words what a contract-history value rests on.
func contractBasis(p ItemPrice) string {
	n := p.Samples
	var kind string
	switch p.Evidence {
	case EvidenceConfirmedSale:
		kind = "recorded contract sale"
	case EvidenceLikelySale:
		kind = "likely contract sale"
	case EvidenceAskOnly:
		kind = "contract listing"
	default:
		return "from contract evidence"
	}
	if n <= 0 {
		return "from " + kind + "s"
	}
	if n != 1 {
		kind += "s"
	}
	return "from " + strconv.Itoa(n) + " " + kind
}

// verifiedAgo words how old the newest evidence behind a contract
// estimate is, once it is two days or more: a rare item keeps its last
// verified estimate when its evidence ages, and says so. "" otherwise.
func verifiedAgo(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	days := int(now.Sub(at).Hours() / 24)
	if days < 2 {
		return ""
	}
	return ", last verified " + strconv.Itoa(days) + " days ago"
}

// BookNote is the note that rides with a no-market item's price in a
// tool that would otherwise trade the book: the hub's orders exist but
// are not its price. bestBuy and bestSell are the hub's best orders
// (AskBest, BidBest); 0 leaves that side out.
func BookNote(bestBuy, bestSell float64) string {
	var parts []string
	if bestBuy > 0 {
		parts = append(parts, "best buy order "+ShortISK(bestBuy))
	}
	if bestSell > 0 {
		parts = append(parts, "listed at "+ShortISK(bestSell))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return "At the hub: " + parts[0]
	}
	return "At the hub: " + parts[0] + ", " + parts[1]
}

// farOverValue is how many times its estimated value a price off the sell
// orders has to be before a page warns of it: over an ordinary spread.
const farOverValue = 1.5

// SellOrderWarning warns of a unit price read off market's sell orders that
// is far over the item's estimated value; "" when it is not, or there is no
// estimate. cheapest is the lowest order in it, 0 when none is on file: with
// that one near the value the price is high because the quantity is, not
// because of a listing nobody trades at.
func SellOrderWarning(unit, cheapest float64, market ItemPrice) string {
	value := market.Mark
	if value <= 0 || unit < farOverValue*value {
		return ""
	}
	if unit < cheapest && !market.NoMarket {
		return "" // a buy order's price, which nobody has to sell at
	}
	over := fmt.Sprintf("%.1f times its estimated value of %s ISK", unit/value, humanize.ISKCompact(value))
	switch {
	case cheapest > 0 && cheapest < farOverValue*value:
		return over + ": the cheaper orders run out"
	case market.NoMarket:
		return over + ", with no real market there"
	case cheapest > 0:
		return "likely manipulated: " + over
	}
	return over
}

// ValuedAt is a market's price row with its value taken from hub when
// only the hub has a real market in it: where nobody trades, a lone order is
// all the value there is, and would be checked against itself.
func (p ItemPrice) ValuedAt(hub ItemPrice) ItemPrice {
	if p.NoMarket && !hub.NoMarket && hub.Mark > 0 {
		p.Mark = hub.Mark
	}
	return p
}

// OutputWarning is SellOrderWarning for what a plan makes, with what the
// units are worth at the estimated value. It speaks of the price the plan
// counts on: the lowest sell order, or a local estimate where nobody trades
// the item. A plan that sells at another price is not warned.
func OutputWarning(name string, unit float64, market ItemPrice, units int64) string {
	warning := SellOrderWarning(unit, unit, market)
	if warning == "" {
		return ""
	}
	price := "lowest sell order"
	if unit != market.AskBest {
		if !market.NoMarket {
			return ""
		}
		price = "local estimate"
	}
	isk := humanize.ISKCompact
	return fmt.Sprintf("The %s for %s, %s ISK, is %s. At that value the batch is worth %s ISK, not %s ISK.",
		price, name, isk(unit), warning, isk(market.Mark*float64(units)), isk(unit*float64(units)))
}

// JoinNotes joins non-empty notes into one, in order.
func JoinNotes(notes ...string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += ". "
		}
		out += n
	}
	return out
}

// ShortISK formats an ISK figure compactly for a note: 1.97B, 400M,
// 12.5K, 950.
func ShortISK(v float64) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	trim := func(x float64, unit string) string {
		s := strconv.FormatFloat(x, 'f', 2, 64)
		for len(s) > 0 && s[len(s)-1] == '0' {
			s = s[:len(s)-1]
		}
		if len(s) > 0 && s[len(s)-1] == '.' {
			s = s[:len(s)-1]
		}
		return s + unit + " ISK"
	}
	switch {
	case abs >= 1e12:
		return trim(v/1e12, "T")
	case abs >= 1e9:
		return trim(v/1e9, "B")
	case abs >= 1e6:
		return trim(v/1e6, "M")
	case abs >= 1e3:
		return trim(v/1e3, "K")
	}
	return fmt.Sprintf("%.2f ISK", v)
}
