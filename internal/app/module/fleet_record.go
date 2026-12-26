package module

import (
	"fmt"

	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
)

// FleetLeadersPath is the public fleet leaderboard.
const FleetLeadersPath = "/fleets/leaderboard/"

// FleetLeadersFor is one owner's all-time board on the fleet leaderboard,
// the span a fleet record states, named by its owner key.
func FleetLeadersFor(ownerKey string) string {
	return FleetLeadersPath + "?period=all&owner=" + ownerKey
}

// FleetRecordText says where a pilot or group stands on the public
// fleet leaderboard, in one sentence.
func FleetRecordText(place int32, fleets, kills, deaths, points int64) string {
	return fmt.Sprintf("Number %d on the fleet leaderboard, with %s, %s, %s and %s.", place,
		CountOf(fleets, "fleet"), CountOf(kills, "kill"), CountOf(deaths, "death"), CountOf(points, "point"))
}

// CountOf writes a count with its word: "1 run", "1,200 units".
func CountOf(n int64, word string) string {
	return esi.FormatInt(n) + " " + word + humanize.PluralSuffix(int(n))
}
