package fit

import (
	"context"
	"slices"
	"strings"
	"sync"

	"evesynapse/internal/db/sqlc"
)

// groupShipMode holds the modes some ships switch between: a tactical
// destroyer's defense, sharpshooter and propulsion modes, and the
// Anhinga's three.
const groupShipMode = 1306

// ShipMode is one mode of a ship. A ship that has modes is always in one.
type ShipMode struct {
	TypeID  int64
	Name    string   // "Defense"
	Bonuses []string // what it gives, in the game's words, a line each
}

// shipModeOrder is the order a ship's modes are listed in; the first is
// the one it starts in.
var shipModeOrder = []string{"Defense", "Sharpshooter", "Propulsion", "Primary", "Secondary", "Tertiary"}

var (
	shipModeMu    sync.Mutex
	shipModeCache map[int64][]ShipMode
)

// ShipModes returns the modes a ship switches between, none for most
// ships. Every ship's are loaded once.
func ShipModes(ctx context.Context, q *db.Queries, shipTypeID int64) ([]ShipMode, error) {
	shipModeMu.Lock()
	defer shipModeMu.Unlock()
	if shipModeCache == nil {
		rows, err := q.ListShipModes(ctx)
		if err != nil {
			return nil, err
		}
		modes := map[int64][]ShipMode{}
		for _, r := range rows {
			m := ShipMode{TypeID: r.TypeID, Name: strings.TrimSuffix(strings.TrimPrefix(r.Name, r.ShipName+" "), " Mode")}
			for line := range strings.Lines(r.Description) {
				if line = strings.TrimSpace(line); line != "" {
					m.Bonuses = append(m.Bonuses, line)
				}
			}
			modes[r.ShipTypeID] = append(modes[r.ShipTypeID], m)
		}
		for _, list := range modes {
			slices.SortStableFunc(list, func(a, b ShipMode) int {
				return slices.Index(shipModeOrder, a.Name) - slices.Index(shipModeOrder, b.Name)
			})
		}
		if len(modes) == 0 {
			return nil, nil // the static data is not in yet
		}
		shipModeCache = modes
	}
	return shipModeCache[shipTypeID], nil
}

// ShipModeIn is the mode a ship is in: the one asked for when it is one
// of the ship's, else the one it starts in. 0 for a ship without modes.
func ShipModeIn(modes []ShipMode, asked int64) int64 {
	for _, m := range modes {
		if m.TypeID == asked {
			return asked
		}
	}
	if len(modes) == 0 {
		return 0
	}
	return modes[0].TypeID
}
