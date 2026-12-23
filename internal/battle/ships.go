package battle

// Capsules are lost with the ship and are not a ship of their own.
const (
	capsule       = 670
	goldenCapsule = 33328
)

// IsCapsule says a ship type is a pod.
func IsCapsule(ship int64) bool { return ship == capsule || ship == goldenCapsule }

// The ship groups in the order a report lists them: capitals, then the
// ships that win a fight, down to the ones nobody brings to one. Each run
// has the class a reader knows it by.
var shipOrder = []struct {
	class  string
	groups []int64
}{
	{"Titans", []int64{30}},
	{"Supercarriers", []int64{659, 5120}}, // and Command Carrier
	{"Dreadnoughts", []int64{485, 4594}},  // and Lancer Dreadnought
	{"Carriers", []int64{547}},
	{"Force auxiliaries", []int64{1538}},
	{"Freighters", []int64{883, 902, 513}},      // Capital Industrial Ship, Jump Freighter, Freighter
	{"Battleships", []int64{898, 900, 27}},      // Black Ops, Marauder, Battleship
	{"Mining and hauling", []int64{4902, 941}},  // Expedition Command Ship, Industrial Command Ship
	{"Battlecruisers", []int64{540, 1201, 419}}, // Command Ship, Attack and Combat Battlecruiser
	{"Cruisers", []int64{963, 358, 1972}},       // Strategic Cruiser, Heavy Assault Cruiser, Flag Cruiser
	{"Interdictors", []int64{894}},              // Heavy Interdiction Cruiser
	{"Cruisers", []int64{906, 833}},             // Recon Ships
	{"Logistics", []int64{832}},
	{"Cruisers", []int64{26}},
	{"Interdictors", []int64{541}},
	{"Destroyers", []int64{1534, 1305, 420}}, // Command Destroyer, Tactical Destroyer, Destroyer
	{"Logistics", []int64{1527}},             // Logistics Frigate
	{"Frigates", []int64{324, 834, 893, 830, 831, 25}},
	{"Mining and hauling", []int64{543, 463, 380, 1202, 28, 1283, 1022, 5087}},
	{"Corvettes and shuttles", []int64{237, 31}},
}

// classOrder is where a class stands among the others: at its last run.
var classOrder = map[string]int{}

var shipRank, shipClass, lastCapital = func() (map[int64]int, map[int64]string, int) {
	rank, class, capital := map[int64]int{}, map[int64]string{}, 0
	for i, run := range shipOrder {
		classOrder[run.class] = i + 1
		for _, g := range run.groups {
			rank[g], class[g] = len(rank)+1, run.class
		}
		if run.class == "Force auxiliaries" {
			capital = len(rank)
		}
	}
	return rank, class, capital
}()

// IsCapital says a Rank is a combat capital's.
func IsCapital(rank int) bool { return rank >= 1 && rank <= lastCapital }

// Class is the kind of ship a reader knows a group by, and where that
// kind stands in a list of them.
func Class(group, category int64) (name string, order int) {
	name = shipClass[group]
	switch {
	case category == structureCategory, group == controlTower:
		return "Structures", 0
	case name != "":
		return name, classOrder[name]
	case category == shipCategory:
		return "Other ships", len(shipOrder) + 1
	}
	return "Drones, guns and deployables", len(shipOrder) + 2
}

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
		return len(shipRank) + 1
	}
	return len(shipRank) + 2
}
