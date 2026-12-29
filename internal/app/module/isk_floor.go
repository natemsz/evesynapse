package module

import (
	"strconv"

	"evesynapse/internal/humanize"
	"evesynapse/internal/markethistory"
)

// ISKFloors are the choices of how much ISK an item must trade a day to
// be listed. "auto" is the region's own floor
// (markethistory.DefaultMinISK).
var ISKFloors = Options{
	{Value: "auto", Label: "Hub default (100M Forge, 20M other hubs)"},
	{Value: "0", Label: "Any (0 ISK)"},
	{Value: "5000000", Label: "5M ISK"},
	{Value: "20000000", Label: "20M ISK"},
	{Value: "50000000", Label: "50M ISK"},
	{Value: "100000000", Label: "100M ISK"},
	{Value: "250000000", Label: "250M ISK"},
	{Value: "500000000", Label: "500M ISK"},
	{Value: "1000000000", Label: "1B ISK"},
}

// PickISKFloor is ISKFloors with floor selected, its hub default named by
// what it comes to in regionID. One that is not on the list joins it, so
// the form still says what the page is filtered by.
func PickISKFloor(floor string, regionID int64) Options {
	out := ISKFloors.Pick(floor)
	for i := range out {
		if out[i].Value == "auto" {
			out[i].Label = "Hub default (" + strconv.FormatInt(markethistory.DefaultMinISK(regionID)/1_000_000, 10) + "M ISK)"
		}
	}
	if n, err := strconv.ParseFloat(floor, 64); err == nil && !out.Has(floor) {
		out = append(out, Option{Value: floor, Label: humanize.ISKCompact(n) + " ISK", Selected: true})
	}
	return out
}
