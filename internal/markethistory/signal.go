package markethistory

// ValueTrend pairs an item's momentum with where its current book price
// stands: the trend is VWAP (7d) against VWAP (30d) (the stored
// ma_trend_pct), and the gap is the credibility-weighted book price
// (pricing.ItemPrice.SpotPrice: bookAt = BuyRef + pos*(SellRef - BuyRef),
// fallback Mark) against recent trades (VWAP (7d)), both in percent.
// Because the book spot price reacts before VWAP (7d) catches up, a
// positive gap is a price running ahead of what traders paid and a
// negative one a price that has dropped under it.
//
// The gap is judged against the item's own 2-sigma band: twice its
// Volatility (30d), never under 2% (the book's own noise). Without a
// volatility figure (under 7 traded days) the band is 5%. Standard
// VWAP and Bollinger bands use 2 standard deviations for the same
// reason: 1 sigma is normal in-trend movement, while >2 sigma marks
// genuine extension. Label reads the pair at a glance:
//
//   - Supported: rising, and the value within the band of recent trades.
//   - Stretched: rising, and the value above the band.
//   - Pullback: rising, and the value under the band.
//   - Falling: falling, and the value within the band.
//   - Discount: falling, and the value under the band.
//   - Rebound: falling, and the value above the band.
//   - Range: VWAP (7d) within 2% of VWAP (30d).
//
// The item page's market read, Trends and Trade Ideas all read it, so
// the three never disagree.
type ValueTrend struct {
	Label    string
	Trend    float64 // VWAP (7d) against VWAP (30d), percent
	Gap      float64 // the estimated value against VWAP (7d), percent
	Band     float64 // the gap counted as in line, percent
	HasTrend bool
}

// The band's floor and its stand-in without a volatility figure, and
// the trend that counts as moving, all in percent.
const (
	ValueBandFloor    = 2.0
	ValueBandNoVol    = 5.0
	ValueTrendMinimum = 2.0
)
