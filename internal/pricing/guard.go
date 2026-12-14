package pricing

// DegenerateBidRatio is how far under the value (Mark; the best sell
// when there is no value) the hub's best buy may sit before it counts as
// no buyer at all: a 1 ISK joke bid under a 15M item. Under it no spread
// or margin percentage is shown or stored, and the change feed reports
// the empty buy side instead. The SQL in queries_market.sql
// (RefreshMarketStatPackTrends, DetectMarketChanges and the
// daily_spread_profit figures) writes the same 0.1.
const DegenerateBidRatio = 0.1

// BuySideEmpty reports whether the hub's buy side is empty for trading:
// the item has a sell side and no best buy at or over DegenerateBidRatio
// of its value.
func BuySideEmpty(p ItemPrice) bool {
	ref := p.Mark
	if ref <= 0 {
		ref = p.AskBest
	}
	return p.AskBest > 0 && ref > 0 && p.BidBest < DegenerateBidRatio*ref
}

// LiveBookRef returns the hub's current book reference price used to judge
// where live pricing sits against recent trades (VWAP 7d). When both sides
// of the hub book are populated and the buy side is not a joke bid
// (Bid >= DegenerateBidRatio * ref), it uses the depth-median midpoint
// 0.5*(Ask + Bid), matching RefreshMarketValueMoves in queries_market.sql.
// Otherwise it falls back to Mark.
func LiveBookRef(p ItemPrice) float64 {
	ref := p.Mark
	if ref <= 0 {
		ref = p.Ask
	}
	if p.Ask > 0 && p.Bid > 0 && ref > 0 && p.Bid >= DegenerateBidRatio*ref {
		return 0.5 * (p.Ask + p.Bid)
	}
	return p.Mark
}
