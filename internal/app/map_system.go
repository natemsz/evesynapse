package app

// ---------------------------------------------------------------------------
// The map's system card, kills and camp (GET /map/system.json?system=):
// the data behind the kills and threat layers, for one system, so the
// player can see what made a system hot without leaving the map.
//
// kills is the system's latest public kills, newest first, with a
// link to the killboard for the rest. camp, when the system has one
// right now, is the camp the threat layer marks (map_threat.go), found
// the same way from this system's kills alone: who is camping, the
// ships they fly, how many pilots, and their victims. Public kills
// only, like the killboard; answered from a short cache per system.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const (
	mapSystemKills   = 6
	mapSystemBattles = 3
	mapSystemTTL     = 30 * time.Second
)

type mapSystemKill struct {
	ID     int64  `json:"id"`
	Ship   string `json:"ship"`
	ShipID int64  `json:"shipID"`
	Victim string `json:"victim"`
	Group  string `json:"group,omitempty"` // the victim's alliance, else corporation
	Value  string `json:"value,omitempty"`
	At     int64  `json:"at"`
	Solo   bool   `json:"solo,omitempty"`
	NPC    bool   `json:"npc,omitempty"`
}

type mapSystemShip struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	N    int    `json:"n"`
}

type mapSystemCamp struct {
	Kind    string          `json:"kind"`
	GroupID int64           `json:"gid"`
	Group   string          `json:"group"`
	Href    string          `json:"href"` // the group on the killboard
	Kills   int             `json:"n"`
	Since   int64           `json:"since"`
	Pilots  int             `json:"pilots"`
	Ships   []mapSystemShip `json:"ships"`
	Victims []mapSystemKill `json:"victims"`
	// Celestial names where the camp sits ("Stargate (Hrokkur)")
	// when its located kills cluster on one; Spread reports the
	// opposite finding. Crew is the camp's recurring pilots.
	Celestial string   `json:"cel,omitempty"`
	Spread    bool     `json:"spread,omitempty"`
	Crew      []string `json:"crew,omitempty"`
}

// mapSystemBattle is one of the system's battle reports.
type mapSystemBattle struct {
	Href  string `json:"href"`
	Text  string `json:"text"`
	Value string `json:"value"`
	At    int64  `json:"at"`
}

type mapSystemData struct {
	Kills   []mapSystemKill   `json:"kills"`
	More    string            `json:"more"`
	Camp    *mapSystemCamp    `json:"camp,omitempty"`
	Battles []mapSystemBattle `json:"battles,omitempty"`
}

var mapSystemCache = module.NewViewCache[[]byte](mapSystemTTL, 512)

// handleMapSystem is GET /map/system.json?system=.
func (app *Application) handleMapSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sys, err := strconv.ParseInt(r.URL.Query().Get("system"), 10, 64)
	if err != nil || !isKSpaceSystem(sys) {
		http.Error(w, "unknown system", http.StatusBadRequest)
		return
	}
	key := fmt.Sprintf("%p:%d", app, sys)
	bodyPtr := mapSystemCache.GetOrBuild(key, func() (*[]byte, bool) {
		now := time.Now().UTC()
		names := app.newKillNames(ctx)
		out := mapSystemData{Kills: []mapSystemKill{}, More: "/intel/kills/?system=" + strconv.FormatInt(sys, 10)}
		// Enough rows for both the latest few and a camp's hour.
		rows, err := app.queries.ListKillsBySystem(ctx, db.ListKillsBySystemParams{SystemID: sys, BeforeTime: now.Add(time.Hour), BeforeID: 1 << 62, MaxRows: 40})
		if err != nil {
			logging.Errorf("map: system %d: kills: %v", sys, err)
		}
		for i, k := range rows {
			if i < mapSystemKills {
				out.Kills = append(out.Kills, mapKillRow(names, k))
			}
		}
		out.Camp = app.mapSystemCamp(ctx, names, sys, now, rows)
		for _, b := range app.battlesOf(ctx, names, "system", sys, mapSystemBattles) {
			out.Battles = append(out.Battles, mapSystemBattle{Href: b.Href, Text: b.versus(), Value: b.Value, At: b.At.Unix()})
		}
		body, err := json.Marshal(out)
		if err != nil {
			return nil, false
		}
		return &body, true
	})
	if bodyPtr == nil {
		http.Error(w, "could not encode", http.StatusInternalServerError)
		return
	}
	writeMapSystem(w, *bodyPtr)
}

// handleMapSolar is GET /map/solar.json?system=: what the map draws once it
// is zoomed into a system. It changes only with the static data.
func (app *Application) handleMapSolar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.URL.Query().Get("system"), 10, 64)
	sys, err := app.queries.GetSDESystemDetail(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("map: read system %d: %v", id, err)
	}
	body := ""
	if err == nil {
		body = app.systemMapData(ctx, id, sys.Name)
	}
	if body == "" {
		http.Error(w, "no map of this system", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = io.WriteString(w, body)
}

func writeMapSystem(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=30")
	_, _ = w.Write(body)
}

func mapKillRow(names *killNames, k db.Kill) mapSystemKill {
	row := names.row(k)
	group := row.AllianceName
	if group == "" {
		group = row.CorpName
	}
	return mapSystemKill{ID: row.ID, Ship: row.ShipName, ShipID: row.ShipTypeID, Victim: row.VictimName, Group: group,
		Value: row.Value, At: k.KillmailTime.Unix(), Solo: row.Solo, NPC: row.NPC}
}

// mapSystemCamp finds this system's camp as the threat layer does,
// then reports it from the camp's public kills: the group's pilots and
// ships across them, and the victims. recent is the system's latest
// public kills, newest first.
func (app *Application) mapSystemCamp(ctx context.Context, names *killNames, sys int64, now time.Time, recent []db.Kill) *mapSystemCamp {
	krows, err := app.queries.ListSystemThreatKills(ctx, db.ListSystemThreatKillsParams{SystemID: sys, Since: now.Add(-threatWindow)})
	if err != nil || len(krows) == 0 {
		return nil
	}
	since := now.Add(-threatCampWindow)
	arows, err := app.queries.ListSystemKillAttackers(ctx, db.ListSystemKillAttackersParams{SystemID: sys, Since: since})
	if err != nil {
		logging.Errorf("map: system %d: attackers: %v", sys, err)
		return nil
	}
	types := make([]int64, len(krows))
	for i, r := range krows {
		types[i] = r.ShipTypeID
	}
	structs := app.structureTypes(ctx, types)
	kills := make([]threatKill, len(krows))
	for i, r := range krows {
		kills[i] = threatKill{ID: r.KillmailID, System: r.SystemID, Time: r.KillmailTime, Public: r.Public, VictimCorp: r.VictimCorporationID, Location: r.LocationID, Structure: structs[r.ShipTypeID]}
	}
	atk := make([]threatAttacker, len(arows))
	for i, a := range arows {
		atk[i] = threatAttacker{Kill: a.KillmailID, Character: a.CharacterID, Corp: a.CorporationID, Alliance: a.AllianceID}
	}
	th := buildThreat(now, kills, atk, func(kind string, id int64) string {
		switch kind {
		case "alliance":
			return names.alliance(id)
		case "corporation":
			return names.corp(id)
		}
		return names.character(id)
	})
	var c *mapCamp
	for i := range th.Camps {
		if th.Camps[i].System == sys {
			c = &th.Camps[i]
		}
	}
	if c == nil {
		return nil
	}
	app.dressCamps(ctx, names, th.Camps)
	camp := &mapSystemCamp{Kind: c.Kind, GroupID: c.GroupID, Group: c.Group, Kills: c.Kills, Since: c.Since,
		Href: "/intel/kills/?" + c.Kind + "=" + strconv.FormatInt(c.GroupID, 10), Ships: []mapSystemShip{}, Victims: []mapSystemKill{},
		Celestial: c.Celestial, Spread: c.Spread, Crew: c.Crew}
	// The group's pilots and ships across the camp's kills.
	member := func(a db.ListSystemKillAttackersRow) bool {
		switch c.Kind {
		case "alliance":
			return a.AllianceID == c.GroupID
		case "corporation":
			return a.CorporationID == c.GroupID
		}
		return a.CharacterID == c.GroupID
	}
	// Composition counts distinct campers: a pilot counts once per
	// ship type they flew in the window, however many of the camp's
	// kills they were on. (Counting involvements instead would call
	// one Loki pilot on sixteen kills "Loki x16".)
	pilots, onKill := map[int64]bool{}, map[int64]bool{}
	shipPilots := map[int64]map[int64]bool{}
	for _, a := range arows {
		if !member(a) {
			continue
		}
		onKill[a.KillmailID] = true
		pilots[a.CharacterID] = true
		if a.ShipTypeID > 0 {
			flying := shipPilots[a.ShipTypeID]
			if flying == nil {
				flying = map[int64]bool{}
				shipPilots[a.ShipTypeID] = flying
			}
			flying[a.CharacterID] = true
		}
	}
	camp.Pilots = len(pilots)
	for id, flying := range shipPilots {
		camp.Ships = append(camp.Ships, mapSystemShip{ID: id, Name: names.typeName(id), N: len(flying)})
	}
	slices.SortFunc(camp.Ships, func(a, b mapSystemShip) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name))
	})
	if len(camp.Ships) > 6 {
		camp.Ships = camp.Ships[:6]
	}
	for _, k := range recent {
		if onKill[k.KillmailID] && !k.KillmailTime.Before(since) {
			camp.Victims = append(camp.Victims, mapKillRow(names, k))
		}
	}
	if len(camp.Victims) > 8 {
		camp.Victims = camp.Victims[:8]
	}
	return camp
}

// dressCamps fills in what buildThreat leaves as IDs: each camp's
// celestial name and its recurring crew's names. Celestials
// resolve against the stored denormalize rows in one
// batched read, stations against sde_stations; a celestial that
// resolves nowhere keeps no name, and the camp simply says
// nothing about place.
func (app *Application) dressCamps(ctx context.Context, names *killNames, camps []mapCamp) {
	seen := map[int64]bool{}
	ids := []int64{}
	for _, c := range camps {
		if c.CelestialID > 0 && !seen[c.CelestialID] {
			seen[c.CelestialID] = true
			ids = append(ids, c.CelestialID)
		}
	}
	resolved := map[int64]string{}
	if len(ids) > 0 {
		if rows, err := app.queries.ListCelestialNames(ctx, ids); err == nil {
			for _, r := range rows {
				resolved[r.ItemID] = r.Name
			}
		} else {
			logging.Errorf("map: celestial names: %v", err)
		}
		for _, id := range ids {
			if _, ok := resolved[id]; ok {
				continue
			}
			if st, err := app.queries.GetSDEStation(ctx, id); err == nil {
				resolved[id] = st.Name
			}
		}
	}
	for i := range camps {
		camps[i].Celestial = resolved[camps[i].CelestialID]
		for _, pid := range camps[i].CrewIDs {
			camps[i].Crew = append(camps[i].Crew, names.character(pid))
		}
	}
}
