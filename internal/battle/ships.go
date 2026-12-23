package battle

// Capsules are lost with the ship and are not a ship of their own.
const (
	capsule       = 670
	goldenCapsule = 33328
)

// IsCapsule says a ship type is a pod.
func IsCapsule(ship int64) bool { return ship == capsule || ship == goldenCapsule }

// The ship groups in the order a report lists them: capitals, then the
// ships that win a fight, down to the ones nobody brings to one.
var shipOrder = []int64{
	30,        // Titan
	659, 5120, // Supercarrier, Command Carrier
	485, 4594, 547, 1538, // Dreadnought, Lancer Dreadnought, Carrier, Force Auxiliary
	883, 902, 513, // Capital Industrial Ship, Jump Freighter, Freighter
	898, 900, 27, // Black Ops, Marauder, Battleship
	4902, 941, // Expedition Command Ship, Industrial Command Ship
	540, 1201, 419, // Command Ship, Attack Battlecruiser, Combat Battlecruiser
	963, 358, 1972, // Strategic Cruiser, Heavy Assault Cruiser, Flag Cruiser
	894, 906, 833, 832, 26, // Heavy Interdiction Cruiser, Recon Ships, Logistics, Cruiser
	541, 1534, 1305, 420, // Interdictor, Command Destroyer, Tactical Destroyer, Destroyer
	1527, 324, 834, 893, 830, 831, 25, // Logistics Frigate and the other frigates
	543, 463, 380, 1202, 28, 1283, 1022, 5087, // Mining and hauling
	237, 31, // Corvette, Shuttle
}

var shipRank = func() map[int64]int {
	m := make(map[int64]int, len(shipOrder))
	for i, g := range shipOrder {
		m[g] = i + 1
	}
	return m
}()

// The categories a victim's type can be of.
const (
	shipCategory      = 6
	structureCategory = 65
	controlTower      = 365 // a group, of the starbase category
)

// Rank orders a ship by its group and category: structures first, then
// ships from titans to shuttles, then drones, guns and the rest.
func Rank(group, category int64) int {
	switch {
	case category == structureCategory, group == controlTower:
		return 0
	case category == shipCategory:
		if r, ok := shipRank[group]; ok {
			return r
		}
		return len(shipOrder) + 1
	}
	return len(shipOrder) + 2
}
