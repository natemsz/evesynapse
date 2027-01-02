package app

// ---------------------------------------------------------------------------
// The killboard pages (Intel): the feed at /intel/kills/ and one kill
// at /intel/kill/{id}/. Everything here reads the stored kills
// (killfeed.go) and the local name caches; nothing fetches at render.
// Only public kills are ever shown; private ones (our characters'
// kills nobody posted) count in the headline totals and nowhere else.
//
// The feed takes one scope -- ?system=, ?region=, ?ship=,
// ?character=, ?corporation= or ?alliance= (kills and losses alike for
// an entity) -- plus two narrowings, ?big=1 (a billion ISK and up) and
// ?solo=1, and pages by keyset (?before=<unix>.<killmail id>). Names
// the caches lack are resolved in bulk by the maintenance pass
// (warmKillNames) and show as a plain placeholder until then.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/contracts"
	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/evelink"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

const (
	killPageSize = 40
	killBigValue = 1e9
)

// killNames resolves the names one render needs from the caches and
// the SDE, each looked up once.
type killNames struct {
	app     *Application
	ctx     context.Context
	systems map[int64]db.GetSDESystemRow
	regions map[int64]string
	types   map[int64]string
}

func (app *Application) newKillNames(ctx context.Context) *killNames {
	return &killNames{app: app, ctx: ctx, systems: map[int64]db.GetSDESystemRow{}, regions: map[int64]string{}, types: map[int64]string{}}
}

func (n *killNames) character(id int64) string {
	if id <= 0 {
		return ""
	}
	if s, ok := n.app.pilotName(id); ok && s != "" {
		return s
	}
	if s, ok := n.app.esi.CachedCharacterName(id); ok && s != "" {
		return s
	}
	return "Pilot #" + strconv.FormatInt(id, 10)
}

func (n *killNames) corp(id int64) string {
	if id <= 0 {
		return ""
	}
	if s, ok := n.app.corpName(id); ok && s != "" {
		return s
	}
	if s, ok := n.app.esi.CachedCorpName(id); ok && s != "" {
		return s
	}
	return "Corporation #" + strconv.FormatInt(id, 10)
}

func (n *killNames) alliance(id int64) string {
	if id <= 0 {
		return ""
	}
	if s, ok := n.app.allianceName(id); ok && s != "" {
		return s
	}
	if s, ok := n.app.esi.CachedAllianceName(id); ok && s != "" {
		return s
	}
	return "Alliance #" + strconv.FormatInt(id, 10)
}

func (n *killNames) typeName(id int64) string {
	if id <= 0 {
		return ""
	}
	if s, ok := n.types[id]; ok {
		return s
	}
	s := n.app.esi.CachedTypeName(n.ctx, id)
	n.types[id] = s
	return s
}

func (n *killNames) system(id int64) db.GetSDESystemRow {
	if s, ok := n.systems[id]; ok {
		return s
	}
	if sys, ok := n.app.sdeSystem(id); ok {
		row := db.GetSDESystemRow{
			SystemID: sys.ID,
			Name:     sys.Name,
			RegionID: sys.RegionID,
			Security: sys.Security,
		}
		n.systems[id] = row
		return row
	}
	s, _ := n.app.queries.GetSDESystem(n.ctx, id)
	n.systems[id] = s
	return s
}

func (n *killNames) region(id int64) string {
	if s, ok := n.regions[id]; ok {
		return s
	}
	if rName, ok := n.app.sdeRegion(id); ok && rName != "" {
		n.regions[id] = rName
		return rName
	}
	r, _ := n.app.queries.GetSDERegion(n.ctx, id)
	n.regions[id] = r.Name
	return r.Name
}

// killRow is one kill in the feed. The JSON tags carry it to the map,
// over the live feed (livefeed.go) and in the recent kills it opens
// with.
type killRow struct {
	ID                int64     `json:"id"`
	ShipTypeID        int64     `json:"shipType"`
	ShipName          string    `json:"ship"`
	VictimID          int64     `json:"victim"`
	VictimName        string    `json:"victimName"`
	CorpID            int64     `json:"corp"`
	CorpName          string    `json:"corpName"`
	AllianceID        int64     `json:"alliance"`
	AllianceName      string    `json:"allianceName"`
	SystemID          int64     `json:"system"`
	SystemName        string    `json:"systemName"`
	SecText           string    `json:"sec"`
	SecTier           int       `json:"secTier"`
	RegionID          int64     `json:"region"`
	RegionName        string    `json:"regionName"`
	Value             string    `json:"value"` // short ISK, "" while unpriced
	Big               bool      `json:"big"`
	When              string    `json:"when"` // "14:02" EVE time
	Ago               string    `json:"ago"`
	Time              time.Time `json:"time"`
	Attackers         int       `json:"attackers"`
	FinalName         string    `json:"finalName"`
	FinalID           int64     `json:"final"`
	FinalCorpID       int64     `json:"finalCorp"`
	FinalCorpName     string    `json:"finalCorpName"`
	FinalAllianceID   int64     `json:"finalAlliance"`
	FinalAllianceName string    `json:"finalAllianceName"`
	Solo              bool      `json:"solo"`
	NPC               bool      `json:"npc"`
	Awox              bool      `json:"awox"`
	VictimIsStructure bool      `json:"structure"`
	// Battle is the report of the battle this kill is in, "" for none.
	Battle string `json:"battle,omitempty"`
}

func (n *killNames) row(k db.Kill) killRow {
	sys := n.system(k.SystemID)
	sec, tier := secRound(sys.Security)
	r := killRow{
		ID: k.KillmailID, ShipTypeID: k.ShipTypeID, ShipName: n.typeName(k.ShipTypeID),
		VictimID: k.VictimCharacterID, VictimName: n.character(k.VictimCharacterID),
		CorpID: k.VictimCorporationID, CorpName: n.corp(k.VictimCorporationID),
		AllianceID: k.VictimAllianceID, AllianceName: n.alliance(k.VictimAllianceID),
		SystemID: k.SystemID, SystemName: sys.Name, SecText: sec, SecTier: tier,
		RegionID: sys.RegionID, RegionName: n.region(sys.RegionID),
		When: k.KillmailTime.UTC().Format("15:04"), Ago: ageText(time.Now(), k.KillmailTime),
		Time: k.KillmailTime, Attackers: int(k.AttackerCount),
		FinalID: k.FbCharacterID, FinalName: n.character(k.FbCharacterID),
		FinalCorpID: k.FbCorporationID, FinalCorpName: n.corp(k.FbCorporationID),
		FinalAllianceID: k.FbAllianceID, FinalAllianceName: n.alliance(k.FbAllianceID),
		Solo: k.Solo, NPC: k.Npc, Awox: k.Awox,
	}
	if r.VictimID == 0 {
		// A structure, a deployable or an NPC loss: the corp is the victim.
		r.VictimIsStructure = true
		r.VictimName = r.ShipName
	}
	if k.ValueOurs.Valid {
		r.Value = humanize.ISKCompact(k.ValueOurs.Float64)
		r.Big = k.ValueOurs.Float64 >= killBigValue
	}
	return r
}

// killboardView is the /intel/kills/ page.
type killboardView struct {
	Kills     []killRow
	Battles   *battleStripView // the scope's battles, over the list
	ScopeKind string           // "", "system", "region", "ship", "character", "corporation", "alliance"
	ScopeID   int64
	ScopeName string
	Big, Solo bool
	Older     string // the next page's URL, "" at the end
	Stats     killboardStats
	Top       killboardTop
	BaseQuery string // the scope part of the URL, for the filter chips
	// The narrowing chips, and the scope pill's label and its
	// clear link (which keeps the narrowing).
	Chips      []module.NavLink
	ScopeLabel string
	ClearHref  string
	// ScopeProfileHref links the scope banner's name to the
	// scoped pilot's profile; only a character scope has one,
	// the other kinds keep the plain strong name.
	ScopeProfileHref string
	// SearchQ is a search-box query that resolved to nothing; the
	// page names it so a miss does not read as an empty board.
	SearchQ string
	// Filter is the filter form; ScanNote explains a filtered page
	// that came up short (killboard_filter.go).
	Filter   killFilterView
	ScanNote string
	// ListSince is the month the list starts in, for a pilot whose
	// history before it was never read (pilotHistoryRead).
	ListSince string
	// LeadersHref opens the leaderboards for this scope: New Eden,
	// a place, a hull, or an alliance's or corporation's members.
	LeadersHref string
	// FleetRecord is the scope's place on the fleet leaderboard, for a
	// pilot, corporation or alliance that has one.
	FleetRecord *fleetRecordView
	// Filtered: the list is narrowed beyond its scope, so the live
	// stream carries the same filters.
	Filtered bool
}

var killScopeLabels = map[string]string{
	"system": "System", "region": "Region", "ship": "Ship",
	"character": "Pilot", "corporation": "Corporation", "alliance": "Alliance",
	"fight": "Sov fight",
}

// killHref builds a feed URL from a scope and the narrowings.
func killHref(scope string, big, solo bool) string {
	var q []string
	if scope != "" {
		q = append(q, scope)
	}
	if big {
		q = append(q, "big=1")
	}
	if solo {
		q = append(q, "solo=1")
	}
	if len(q) == 0 {
		return "/intel/kills/"
	}
	return "/intel/kills/?" + strings.Join(q, "&")
}

type killboardStats struct {
	KillsHour, KillsDay int64
	ISKDay              string
	Biggest             *killRow

	// A scoped entity headline. The global fields above stay
	// zero on one of these, and these stay zero on the global
	// headline.
	Scoped          bool
	AriaLabel       string
	ScopeNote       string
	ScopeUpdatedAgo string
	Kills           int64
	Solo            int64
	HasSolo         bool
	Losses          int64
	Uncounted       bool // they did not load, so no 0 stands for them
	ISKDestroyed    string
	// Everything they ever did, beside a figure of the last 90 days;
	// empty until the archive's figures are loaded.
	EverKills, EverLosses, EverISK string
}

type killboardTop struct {
	// Window names a rail read from the stored leaderboards (a place
	// or hull scope); LeadersHref opens its full leaderboard.
	Window      string
	LeadersHref string
	Pilots      []killTopRow // a hull's rail: the pilots flying it
	Alliances   []killTopRow
	TopShips    []killTopRow // a scoped entity's ships flown, on its kills
	Ships       []killTopRow
	Systems     []killTopRow
}

type killTopRow struct {
	ID    int64
	Name  string
	Count int64
	Note  string
	Tier  int // a system's security color step
}

// handleKillboard renders the feed.
func (app *Application) handleKillboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx)
	v := &killboardView{}
	qs := r.URL.Query()
	var f killFilter
	v.ScopeKind, v.ScopeID, v.Big, v.Solo, f = parseKillQuery(qs)
	// The filter form sends every picker, empty ones too, and the
	// chips' steps under the pickers' names: answer with the page's
	// own short URL.
	if r.Method == http.MethodGet && qs.Get("q") == "" && killQueryUntidy(qs) {
		http.Redirect(w, r, killTidyHref(v.ScopeKind, v.ScopeID, v.Big, v.Solo, f, qs.Get("before")), http.StatusFound)
		return
	}
	// The search form's path (no script): a name in q resolves
	// through the same merged lookup the suggestions use, and a
	// hit goes straight to its scoped feed. No hit renders the
	// board with the query named under the bar.
	if v.ScopeKind == "" {
		if q := strings.TrimSpace(qs.Get("q")); q != "" {
			if hits, _ := app.killboardSearch(ctx, q, app.userID(ctx)); len(hits) > 0 {
				http.Redirect(w, r, "/intel/kills/?"+hits[0].Kind+"="+strconv.FormatInt(hits[0].ID, 10), http.StatusFound)
				return
			}
			v.SearchQ = q
		}
	}
	beforeTime, beforeID := time.Now().Add(time.Hour).UTC(), int64(1<<62)
	paged := false
	if b := qs.Get("before"); b != "" {
		if dot := strings.IndexByte(b, '.'); dot > 0 {
			if sec, err := strconv.ParseInt(b[:dot], 10, 64); err == nil {
				if id, err := strconv.ParseInt(b[dot+1:], 10, 64); err == nil {
					beforeTime, beforeID = time.Unix(sec, 0).UTC(), id
					paged = true
				}
			}
		}
	}
	if !paged && !f.Date.IsZero() {
		beforeTime, beforeID = killDateCursor(f.Date)
	}
	minValue := 0.0
	if v.Big {
		minValue = killBigValue
	}
	v.Filtered = f.filtering()
	var kills []db.Kill
	var edge db.KillScanEdgeRecentRow
	var err error
	if v.Filtered {
		kills, edge, err = app.listKillsFiltered(ctx, v.ScopeKind, v.ScopeID, f, beforeTime, beforeID, minValue, v.Solo)
	} else {
		kills, err = app.listKills(ctx, v.ScopeKind, v.ScopeID, beforeTime, beforeID, minValue, v.Solo)
	}
	if err != nil {
		logging.Errorf("killboard: list: %v", err)
	}
	if v.ScopeKind == "character" && !app.pilotHistoryRead(ctx, v.ScopeID) {
		v.ListSince = everyKillSince.Format("January 2006")
		kills = slices.DeleteFunc(kills, func(k db.Kill) bool { return k.KillmailTime.Before(everyKillSince) })
		if edge.KillmailTime.Before(everyKillSince) {
			edge = db.KillScanEdgeRecentRow{}
		}
	}
	names := app.newKillNames(ctx)
	ids := make([]int64, 0, len(kills))
	for _, k := range kills {
		v.Kills = append(v.Kills, names.row(k))
		ids = append(ids, k.KillmailID)
	}
	battles := app.publicBattleLinks(ctx, ids)
	for i := range v.Kills {
		v.Kills[i].Battle = battles[v.Kills[i].ID]
	}
	// The battles head the scope's own first page, not a narrowed one.
	if !paged && !v.Filtered && !v.Big && !v.Solo {
		v.Battles = app.battleStrip(ctx, names, v.ScopeKind, v.ScopeID)
	}
	// BaseQuery is the scope with its filters: the chips, the older
	// page and the clear links all keep it.
	v.BaseQuery = killFilterQuery(v.ScopeKind, v.ScopeID, f)
	if v.ScopeKind != "" {
		v.ScopeName = names.scopeName(v.ScopeKind, v.ScopeID)
		v.ScopeLabel = killScopeLabels[v.ScopeKind]
		// Clearing the scope keeps the filters that stand without it.
		rest := f
		rest.Side = ""
		v.ClearHref = killHref(killFilterQuery("", 0, rest), v.Big, v.Solo)
		if v.ScopeKind == "character" {
			v.ScopeProfileHref = "/pilot/?character=" + strconv.FormatInt(v.ScopeID, 10)
		}
	}
	v.LeadersHref = killLeadersScopeHref(v.ScopeKind, v.ScopeID)
	if v.ScopeKind != "fight" {
		v.Filter = killFilterViewFor(app.killSDE(ctx), names, v.ScopeKind, v.ScopeID, v.Big, v.Solo, f, time.Now().UTC())
	}
	v.Chips = []module.NavLink{
		{Label: "All kills", Href: killHref(v.BaseQuery, false, false), Active: !v.Big && !v.Solo},
		{Label: "Big kills", Href: killHref(v.BaseQuery, !v.Big, v.Solo), Active: v.Big},
		{Label: "Solo", Href: killHref(v.BaseQuery, v.Big, !v.Solo), Active: v.Solo},
	}
	older := func(t time.Time, id int64) string {
		q := []string{}
		if v.BaseQuery != "" {
			q = append(q, v.BaseQuery)
		}
		if v.Big {
			q = append(q, "big=1")
		}
		if v.Solo {
			q = append(q, "solo=1")
		}
		q = append(q, fmt.Sprintf("before=%d.%d", t.Unix(), id))
		return "/intel/kills/?" + strings.Join(q, "&")
	}
	switch {
	case len(kills) == killPageSize:
		last := kills[len(kills)-1]
		v.Older = older(last.KillmailTime, last.KillmailID)
	case v.Filtered && edge.KillmailID > 0:
		// A short filtered page: the window ended before a page
		// filled, and older kills remain behind it.
		v.Older = older(edge.KillmailTime, edge.KillmailID)
		v.ScanNote = killScanNote(len(kills))
	}
	v.Stats, v.Top = app.killboardBoardStats(ctx, names, v.ScopeKind, v.ScopeID, v.ScopeName)
	v.FleetRecord = app.fleetRecord(ctx, v.ScopeKind, v.ScopeID)
	data.Killboard = v
	if !paged && f.Date.IsZero() {
		data.SubTabMeta = &module.SubTabMeta{Live: true}
	}
	title := "Killboard"
	if v.ScopeName != "" {
		title = v.ScopeName + " · Killboard"
	}
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: title, Description: "Live kills across New Eden: every ship lost, priced by EveSynapse's own appraisal.", CanonicalPath: "/intel/kills/"})
	app.kickNameResolve()
	app.render(ctx, w, http.StatusOK, "killboard.html", data)
}

// everyKillSince is when the site began recording every kill. It has older
// ones only where it read a pilot's or corporation's whole history.
var everyKillSince = time.Date(2026, time.October, 21, 0, 0, 0, 0, time.UTC)

// pilotHistoryRead reports whether the site has the pilot's kills from before
// everyKillSince. Of anyone else it has the odd one, from the histories of
// others who were there, and lists leave those out.
func (app *Application) pilotHistoryRead(ctx context.Context, id int64) bool {
	p, err := app.queries.GetPilotActivityProfile(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Warnf("pilot %d: read profile: %v", id, err)
		return true
	}
	return p.BackfilledAt.Valid
}

func (app *Application) listKills(ctx context.Context, kind string, id int64, bt time.Time, bid int64, minValue float64, solo bool) ([]db.Kill, error) {
	if kind == "" {
		if kills, ok := app.getRecentKills(ctx, bt, bid, minValue, solo, killPageSize); ok {
			return kills, nil
		}
	}
	q := app.queries
	switch kind {
	case "system":
		return q.ListKillsBySystem(ctx, db.ListKillsBySystemParams{SystemID: id, BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
	case "region":
		return q.ListKillsByRegion(ctx, db.ListKillsByRegionParams{RegionID: id, BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
	case "ship":
		return q.ListKillsByShip(ctx, db.ListKillsByShipParams{ShipTypeID: id, BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
	case "fight":
		return q.ListKillsByFight(ctx, db.ListKillsByFightParams{CampaignID: id, BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
	case "character", "corporation", "alliance":
		return q.ListKillsByEntityFeed(ctx, db.ListKillsByEntityFeedParams{Kind: kind, EntityID: id, BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
	}
	return q.ListKillsRecent(ctx, db.ListKillsRecentParams{BeforeTime: bt, BeforeID: bid, MinValue: minValue, SoloOnly: solo, MaxRows: killPageSize})
}

func (n *killNames) scopeName(kind string, id int64) string {
	switch kind {
	case "system":
		return n.system(id).Name
	case "region":
		return n.region(id)
	case "ship":
		return n.typeName(id)
	case "character":
		return n.character(id)
	case "corporation":
		return n.corp(id)
	case "alliance":
		return n.alliance(id)
	case "fight":
		if f, err := n.app.queries.GetSovFight(n.ctx, id); err == nil {
			return f.SystemName + ", " + strings.ToLower(sovEventLabel(f.EventType))
		}
		return "Fight #" + strconv.FormatInt(id, 10)
	}
	return ""
}

// killboardHeadline is the feed's totals and leaderboards for the
// last day, held a minute.
func (app *Application) killboardHeadline(ctx context.Context, names *killNames) (killboardStats, killboardTop) {
	st := killboardStats{AriaLabel: "The last day across New Eden"}
	h, err := app.queries.GetKillboardHeadline(ctx)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("killboard: headline: %v", err)
		}
		return st, killboardTop{}
	}
	st.KillsHour, st.KillsDay = h.KillsHour, h.KillsDay
	st.ISKDay = humanize.ISKCompact(h.IskDay)
	if h.BiggestKillmailID > 0 {
		if k, err := app.queries.GetPublicKill(ctx, h.BiggestKillmailID); err == nil {
			row := names.row(k)
			st.Biggest = &row
		}
	}
	var top killboardTop
	if rows, err := app.queries.ListKillboardTop(ctx, db.ListKillboardTopParams{Kind: "alliance", MaxRows: 8}); err == nil {
		for _, r := range rows {
			top.Alliances = append(top.Alliances, killTopRow{ID: r.EntityID, Name: names.alliance(r.EntityID), Count: r.Kills, Note: humanize.ISKCompact(r.Isk)})
		}
	}
	if rows, err := app.queries.ListKillboardTop(ctx, db.ListKillboardTopParams{Kind: "ship", MaxRows: 8}); err == nil {
		for _, r := range rows {
			top.Ships = append(top.Ships, killTopRow{ID: r.EntityID, Name: names.typeName(r.EntityID), Count: r.Kills})
		}
	}
	if rows, err := app.queries.ListKillboardTop(ctx, db.ListKillboardTopParams{Kind: "system", MaxRows: 8}); err == nil {
		for _, r := range rows {
			s := names.system(r.EntityID)
			sec, tier := secRound(s.Security)
			top.Systems = append(top.Systems, killTopRow{ID: r.EntityID, Name: s.Name, Count: r.Kills, Note: sec, Tier: tier})
		}
	}
	return st, top
}

// killStatsEntity reports whether a scope kind has a headline of its
// own; every other scope (none, a system, a region, a ship) shows New
// Eden's.
func killStatsEntity(kind string) bool {
	return kind == "character" || kind == "corporation" || kind == "alliance"
}

// killboardBoardStats is a board's headline and leaders rail: the
// scoped entity's own for a character, corporation or alliance,
// New Eden's for every other scope. The page render and the live
// stats event (publishKillboardStats) both read it, from stored
// rows only.
func (app *Application) killboardBoardStats(ctx context.Context, names *killNames, kind string, id int64, scopeName string) (killboardStats, killboardTop) {
	if !killStatsEntity(kind) {
		st, top := app.killboardHeadline(ctx, names)
		switch kind {
		case "system", "region", "ship":
			top = app.killLeaderRail(ctx, names, kind, id)
		case "fight":
			top = killboardTop{}
		}
		return st, top
	}
	st, top := app.killboardScopedHeadline(ctx, names, kind, id)
	st.AriaLabel = scopeName + ": " + st.ScopeNote
	if st.ScopeUpdatedAgo != "" {
		st.AriaLabel += " · updated " + st.ScopeUpdatedAgo
	}
	return st, top
}

// scopedBiggestRow renders an entity's biggest kill using our own
// valuation only (never third-party zKillboard values).
func scopedBiggestRow(names *killNames, k db.Kill) *killRow {
	row := names.row(k)
	return &row
}

// killboardScopedHeadline is a character, corporation or
// alliance board's headline: the scoped entity's own figures
// instead of New Eden's. A character with a stored activity
// profile shows its whole record. A character without one, and
// corporations and alliances, show the last 90 days, with their
// whole record beside it.
func (app *Application) killboardScopedHeadline(ctx context.Context, names *killNames, kind string, id int64) (killboardStats, killboardTop) {
	now := time.Now().UTC()
	since := now.Add(-pilotIntelWindow)
	st := killboardStats{Scoped: true, ScopeNote: "last 90 days"}
	if kind == "character" {
		if act := app.loadPilotActivity(ctx, id, names, now); act != nil && act.Any {
			st.ScopeNote = "last 365 days on record"
			st.ScopeUpdatedAgo = act.UpdatedAgo
			endAt := act.LastActiveAt
			if endAt.IsZero() {
				endAt = now
			}
			yearSince := pilotActivityWindowStart(endAt)
			s, err := app.pilotYearStats(ctx, id, endAt, act.Kills, act.Losses)
			if err != nil {
				logging.Warnf("killboard scoped %s %d: stats: %v", kind, id, err)
			}
			st.Kills, st.Losses, st.Solo, st.HasSolo = s.Kills, s.Losses, s.Solo, err == nil
			if s.IskKilled > 0 {
				st.ISKDestroyed = humanize.ISKCompact(s.IskKilled)
			}
			st.Biggest = app.killEntityBiggest(ctx, names, kind, id, yearSince, endAt)
			return st, app.killEntityTop(ctx, names, kind, id, yearSince, endAt)
		}
	}
	if s, err := app.queries.GetKillEntityStats(ctx, db.GetKillEntityStatsParams{Kind: kind, EntityID: id, Since: since}); err == nil {
		st.Kills, st.Solo, st.Losses = s.Kills, s.Solo, s.Losses
		st.HasSolo = true
		if s.IskKilled > 0 {
			st.ISKDestroyed = humanize.ISKCompact(s.IskKilled)
		}
	} else {
		st.Uncounted = true
		logging.Warnf("killboard scoped %s %d: stats: %v", kind, id, err)
	}
	if s, err := app.queries.GetKillEntityAllTime(ctx, db.GetKillEntityAllTimeParams{Kind: kind, EntityID: id}); err != nil {
		logging.Warnf("killboard scoped %s %d: all time: %v", kind, id, err)
	} else if s.Complete {
		st.EverKills, st.EverLosses, st.EverISK = esi.FormatInt(s.Kills), esi.FormatInt(s.Losses), humanize.ISKCompact(s.IskKilled)
	}
	st.Biggest = app.killEntityBiggest(ctx, names, kind, id, since, time.Time{})
	return st, app.killEntityTop(ctx, names, kind, id, since, time.Time{})
}

// --- One kill ---

// killItemRow is one line of the victim's fitting or cargo.
type killItemRow struct {
	TypeID  int64
	Name    string
	Qty     int64
	Dropped bool
	Value   string
	Depth   int  // 1 for a loaded charge and for what is in a container
	Copy    bool // a blueprint copy
	Icon    string
}

type killSlotGroup struct {
	Label string
	Items []killItemRow
}

type killAttackerRow struct {
	CharacterID  int64
	Name         string
	CorpID       int64
	CorpName     string
	AllianceID   int64
	AllianceName string
	ShipTypeID   int64
	ShipName     string
	WeaponTypeID int64
	WeaponName   string
	Damage       string
	DamageDone   int64
	Share        int // percent of the damage taken
	FinalBlow    bool
	NPC          bool
}

// killPageView is /intel/kill/{id}/.
type killPageView struct {
	Row           killRow
	ShipGroup     string
	ShipLinkHref  string // /items/type/<id>/ when the victim type is a player-ownable item
	Damage        string
	ValueFull     string
	DroppedFull   string
	DestroyedFull string
	DroppedPct    int
	Coverage      int // percent of lines our appraisal priced, 100 when full
	Priced        bool
	// BuildPriced: at least one retained line price came from
	// the build-cost tier, so the page asterisks the value and
	// labels it.
	BuildPriced bool
	Slots       []killSlotGroup
	Attackers   []killAttackerRow
	Detailed    bool   // the full killmail is still held (two years)
	Aged        bool   // older than those two years
	Fit         string // the lost fitting as EFT text, "" without the full killmail
	ViewerChars map[int64]bool
	GameLink    string // the kill report's in-game link
}

// categories is the SDE category of some items and of what is in them. A
// charge is ammunition, a script or the like, that a module is loaded with.
func (n *killNames) categories(items []killItem) map[int64]int64 {
	var ids []int64
	var add func(items []killItem)
	add = func(items []killItem) {
		for _, it := range items {
			ids = append(ids, it.ItemTypeID)
			add(it.Items)
		}
	}
	add(items)
	rows, err := n.app.queries.ListSDETypeCategories(n.ctx, ids)
	if err != nil {
		logging.Warnf("killboard: item categories: %v", err)
	}
	out := map[int64]int64{}
	for _, r := range rows {
		out[r.TypeID] = r.CategoryID
	}
	return out
}

// inSlots orders what a ship was fitted with by slot, each module before
// what it is loaded with. Bays and holds keep the game's order.
func inSlots(items []killItem, categories map[int64]int64) []killItem {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b killItem) int {
		c := cmp.Compare(a.Flag, b.Flag)
		if c == 0 && killFitted(a.Flag) {
			return cmp.Compare(boolInt(categories[a.ItemTypeID] == sdeCategoryCharge), boolInt(categories[b.ItemTypeID] == sdeCategoryCharge))
		}
		return c
	})
	return out
}

// killFitted reports whether an inventory flag is a slot, not a bay or a hold.
func killFitted(flag int64) bool {
	_, group := killSlot(flag)
	return group <= 5
}

// killSlot names the slot group an inventory flag belongs to, and
// its order on the page.
func killSlot(flag int64) (string, int) {
	switch {
	case flag >= 27 && flag <= 34:
		return "High slots", 0
	case flag >= 19 && flag <= 26:
		return "Mid slots", 1
	case flag >= 11 && flag <= 18:
		return "Low slots", 2
	case flag >= 92 && flag <= 99:
		return "Rigs", 3
	case flag >= 125 && flag <= 132:
		return "Subsystems", 4
	case flag >= 164 && flag <= 171:
		return "Service slots", 5
	case flag == 87:
		return "Drone bay", 6
	case flag == 158 || (flag >= 159 && flag <= 163):
		return "Fighters", 7
	case flag == 5:
		return "Cargo", 8
	case flag == 89:
		return "Implants", 10
	case flag == 90 || flag == 155 || (flag >= 133 && flag <= 154) || flag == 176 || flag == 177:
		return "Holds and hangars", 9
	// A structure's own bays.
	case flag == 180:
		return "Core", 11
	case flag == 172:
		return "Fuel", 12
	case flag == 186:
		return "Moon materials", 13
	}
	return "Other", 14
}

// handleKillPage renders one public kill.
func (app *Application) handleKillPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx)
	id, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(r.URL.Path, "/intel/kill/"), "/"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	k, err := app.queries.GetPublicKill(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("killboard: kill %d: %v", id, err)
		}
		// Unknown, or a kill nobody posted: the page says so.
		data.KillPage = &killPageView{}
		app.render(ctx, w, http.StatusNotFound, "kill.html", data)
		return
	}
	names := app.newKillNames(ctx)
	v := app.killPageFor(ctx, names, k)
	data.KillPage = v
	title := v.Row.ShipName
	if !v.Row.VictimIsStructure {
		title = v.Row.VictimName + " · " + v.Row.ShipName
	}
	desc := fmt.Sprintf("%s lost in %s, %s.", v.Row.ShipName, v.Row.SystemName, v.Row.RegionName)
	if v.ValueFull != "" {
		desc = fmt.Sprintf("%s lost in %s, %s: %s ISK.", v.Row.ShipName, v.Row.SystemName, v.Row.RegionName, v.ValueFull)
	}
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: title, Description: desc, CanonicalPath: fmt.Sprintf("/intel/kill/%d/", id),
		ImagePath: fmt.Sprintf("/intel/kill/%d/card.png", id)})
	app.kickNameResolve()
	app.render(ctx, w, http.StatusOK, "kill.html", data)
}

// killPageFor builds one kill's view from its board row: the value
// split, the ship group, and the fitting and attackers while the full
// killmail is held. The kill page and the Killmails inspector share it.
func (app *Application) killPageFor(ctx context.Context, names *killNames, k db.Kill) *killPageView {
	v := &killPageView{Row: names.row(k), ViewerChars: app.viewerCharSet(ctx)}
	v.Row.Battle = app.publicBattleLinks(ctx, []int64{k.KillmailID})[k.KillmailID]
	v.Damage = esi.FormatInt(k.DamageTaken)
	if k.Hash != "" {
		v.GameLink = evelink.Tag(evelink.Kill(k.KillmailID, k.Hash), "Kill: "+v.Row.VictimName+" ("+v.Row.ShipName+")")
	}
	if k.ValueOurs.Valid {
		v.Priced = true
		v.ValueFull = humanize.ISKCompact(k.ValueOurs.Float64)
		v.DroppedFull = humanize.ISKCompact(k.ValueDroppedOurs.Float64)
		v.DestroyedFull = humanize.ISKCompact(k.ValueOurs.Float64 - k.ValueDroppedOurs.Float64)
		if k.ValueOurs.Float64 > 0 {
			v.DroppedPct = int(k.ValueDroppedOurs.Float64/k.ValueOurs.Float64*100 + 0.5)
		}
		v.Coverage = int(float64(k.ValueCoverage.Float64)*100 + 0.5)
	}
	if t, err := app.queries.GetSDEType(ctx, k.ShipTypeID); err == nil {
		catID := int64(-1)
		if grp, gerr := app.queries.GetSDEGroup(ctx, t.GroupID); gerr == nil {
			v.ShipGroup = grp.Name
			catID = grp.CategoryID
		}
		if itemCanHaveContracts(t, catID) {
			v.ShipLinkHref = "/items/type/" + module.IDString(k.ShipTypeID) + "/"
		}
	}
	v.Aged = time.Since(k.KillmailTime) > killDetailRetention
	if payload, err := app.queries.GetKillDetail(ctx, k.KillmailID); err == nil {
		if km, ok := decodeKillDetail(payload); ok {
			v.Detailed = true
			categories := names.categories(km.Victim.Items)
			app.fillKillDetail(ctx, names, v, km, categories, k.DamageTaken)
			v.Fit = killFitEFT(names, v.Row.ShipName, km.Victim.Items, categories)
		}
	}
	return v
}

// killFitEFT writes the lost fitting as EFT text, the format the
// fitting tool and the game's own import read: low, mid and high
// slots, rigs, subsystems and service slots, then drones and cargo
// with counts. A slot's module comes first and its loaded charge after
// a comma.
func killFitEFT(names *killNames, ship string, items []killItem, categories map[int64]int64) string {
	type line struct {
		id  int64
		qty int64
	}
	byFlag := map[int64][]line{}
	for _, it := range inSlots(items, categories) {
		byFlag[it.Flag] = append(byFlag[it.Flag], line{it.ItemTypeID, it.QuantityDestroyed + it.QuantityDropped})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s, Lost %s]\n", ship, ship)
	racks := [][2]int64{{11, 18}, {19, 26}, {27, 34}, {92, 99}, {125, 132}, {164, 171}}
	for i, rack := range racks {
		if i > 0 {
			b.WriteString("\n")
		}
		for f := rack[0]; f <= rack[1]; f++ {
			ls := byFlag[f]
			if len(ls) == 0 || categories[ls[0].id] == sdeCategoryCharge { // empty, or a charge without its module
				continue
			}
			b.WriteString(names.typeName(ls[0].id))
			if len(ls) > 1 {
				b.WriteString(", ")
				b.WriteString(names.typeName(ls[1].id))
			}
			b.WriteString("\n")
		}
	}
	// Drones, then fighters (the bay and the five launch tubes as one
	// block), then cargo, each type once with its total count.
	for _, flags := range [][]int64{{87}, {158, 159, 160, 161, 162, 163}, {5}} {
		var order []int64
		total := map[int64]int64{}
		for _, f := range flags {
			for _, l := range byFlag[f] {
				if _, ok := total[l.id]; !ok {
					order = append(order, l.id)
				}
				total[l.id] += l.qty
			}
		}
		if len(order) == 0 {
			continue
		}
		b.WriteString("\n")
		for _, id := range order {
			fmt.Fprintf(&b, "%s x%d\n", names.typeName(id), total[id])
		}
	}
	return b.String()
}

// killFitEFTFor is a public kill's lost fitting as EFT text and the
// system it was lost in, for the workbench's ?kill= link; false when the
// kill is not public or its full killmail is no longer kept.
func (app *Application) killFitEFTFor(ctx context.Context, killID int64) (eft string, systemID int64, ok bool) {
	k, err := app.queries.GetPublicKill(ctx, killID)
	if err != nil {
		return "", 0, false
	}
	payload, err := app.queries.GetKillDetail(ctx, k.KillmailID)
	if err != nil {
		return "", 0, false
	}
	km, ok := decodeKillDetail(payload)
	if !ok {
		return "", 0, false
	}
	names := app.newKillNames(ctx)
	return killFitEFT(names, names.typeName(k.ShipTypeID), km.Victim.Items, names.categories(km.Victim.Items)), k.SystemID, true
}

func decodeKillDetail(payload []byte) (killmailFull, bool) {
	var km killmailFull
	raw, err := killDetailRaw(payload)
	if err != nil {
		return km, false
	}
	return km, json.Unmarshal(raw, &km) == nil
}

// fillKillDetail lays out the fitting by slot and the attackers by
// damage, items priced at the same unit prices the kill's value
// used.
func (app *Application) fillKillDetail(ctx context.Context, names *killNames, v *killPageView, km killmailFull, categories map[int64]int64, damageTaken int64) {
	// Stored at ingest, read here: a render never reprices.
	price := map[int64]float64{}
	rows, err := app.queries.GetKillLinePrices(ctx, km.KillmailID)
	for _, r := range rows {
		price[r.TypeID] = r.UnitPrice
		if r.Tier == module.AppraisalTierBuildCost {
			v.BuildPriced = true
		}
	}
	groups := map[string]*killSlotGroup{}
	order := map[string]int{}
	add := func(flag int64, row killItemRow) {
		label, o := killSlot(flag)
		g, ok := groups[label]
		if !ok {
			g = &killSlotGroup{Label: label}
			groups[label] = g
			order[label] = o
		}
		g.Items = append(g.Items, row)
	}
	var lines func(items []killItem, flag int64, depth int)
	lines = func(items []killItem, flag int64, depth int) {
		fitted := int64(-1) // the slot whose module was listed last
		for _, it := range items {
			f, depth := it.Flag, depth
			switch {
			case depth > 0:
				f = flag // a container's contents sit with the container
			case categories[it.ItemTypeID] != sdeCategoryCharge:
				fitted = f
			case fitted == f && killFitted(f):
				depth = 1 // what that module was loaded with
			}
			for _, part := range []struct {
				qty     int64
				dropped bool
			}{{it.QuantityDestroyed, false}, {it.QuantityDropped, true}} {
				if part.qty <= 0 {
					continue
				}
				row := killItemRow{TypeID: it.ItemTypeID, Name: names.typeName(it.ItemTypeID), Qty: part.qty,
					Dropped: part.dropped, Depth: depth, Copy: it.Singleton == 2,
					Icon: contracts.TypeCategoryIconURL(it.ItemTypeID, categories[it.ItemTypeID], 32)}
				if row.Copy {
					row.Icon = eveimg.TypeBlueprintCopy(it.ItemTypeID, 32)
				}
				if p, ok := price[it.ItemTypeID]; ok && !row.Copy {
					row.Value = humanize.ISKCompact(p * float64(part.qty))
				} else if v.Priced && err == nil {
					row.Value = "no price"
				}
				add(f, row)
			}
			lines(it.Items, f, depth+1)
		}
	}
	lines(inSlots(km.Victim.Items, categories), 0, 0)
	for _, g := range groups {
		v.Slots = append(v.Slots, *g)
	}
	slices.SortFunc(v.Slots, func(a, b killSlotGroup) int { return cmp.Compare(order[a.Label], order[b.Label]) })

	atk := km.Attackers
	sort.SliceStable(atk, func(i, j int) bool {
		if atk[i].FinalBlow != atk[j].FinalBlow {
			return atk[i].FinalBlow
		}
		return atk[i].DamageDone > atk[j].DamageDone
	})
	for _, a := range atk {
		row := killAttackerRow{
			CharacterID: a.CharacterID, Name: names.character(a.CharacterID),
			CorpID: a.CorporationID, CorpName: names.corp(a.CorporationID),
			AllianceID: a.AllianceID, AllianceName: names.alliance(a.AllianceID),
			ShipTypeID: a.ShipTypeID, ShipName: names.typeName(a.ShipTypeID),
			WeaponTypeID: a.WeaponTypeID, WeaponName: names.typeName(a.WeaponTypeID),
			Damage: esi.FormatInt(a.DamageDone), DamageDone: a.DamageDone, FinalBlow: a.FinalBlow, NPC: a.CharacterID == 0,
		}
		if row.NPC {
			row.Name = row.ShipName
		}
		if damageTaken > 0 {
			row.Share = int(float64(a.DamageDone)/float64(damageTaken)*100 + 0.5)
		}
		v.Attackers = append(v.Attackers, row)
	}
}

// killUnitPricesAtDate prices a kill's item types using immutable daily Mark
// from market_item_price_daily on killTime's UTC date, falling back to
// canonical ItemPrice for today before snapshot or thin/contract items.
func (app *Application) killUnitPricesAtDate(ctx context.Context, types map[int64]bool, killTime time.Time) (map[int64]float64, map[int64]string, error) {
	out := map[int64]float64{}
	tiers := map[int64]string{}
	if len(types) == 0 {
		return out, tiers, nil
	}
	typeIDs := make([]int64, 0, len(types))
	for id := range types {
		typeIDs = append(typeIDs, id)
	}
	if killTime.IsZero() {
		killTime = time.Now().UTC()
	}
	daily, err := app.GetDailyPricesAtDate(ctx, defaultMarketRegion, typeIDs, killTime)
	if err != nil {
		return out, tiers, err
	}
	for id, ip := range daily {
		// ISK destroyed is the estimated value on the kill's day.
		u := ip.Mark
		if u <= 0 {
			continue
		}
		out[id] = u
		tiers[id] = pricingTierForItemPrice(ip, module.AppraisalModeMark)
	}
	return out, tiers, nil
}

// warmKillNames resolves, in bulk, the names recent public kills
// will show and the caches lack: up to three /universe/names calls a
// pass. Unresolved IDs stay as placeholders until a later pass.
func (app *Application) warmKillNames(ctx context.Context) {
	ids, err := app.queries.ListRecentKillEntities(ctx, time.Now().UTC().Add(-2*time.Hour))
	if err != nil {
		return
	}
	app.resolveEntityNames(ctx, ids)
}

const maxKillNameMisses = 8192

// killNameBackedOff reports whether the ID was asked about
// within the last hour and ESI had no answer for it.
func (app *Application) killNameBackedOff(id int64) bool {
	app.killNameMissesMu.Lock()
	defer app.killNameMissesMu.Unlock()
	t, bad := app.killNameMisses[id]
	if !bad {
		return false
	}
	if time.Since(t) >= time.Hour {
		delete(app.killNameMisses, id)
		return false
	}
	return true
}

// markKillNameMiss records that the ID was asked about and ESI
// had no answer, so it is not re-asked within the hour.
func (app *Application) markKillNameMiss(id int64) {
	app.killNameMissesMu.Lock()
	defer app.killNameMissesMu.Unlock()
	now := time.Now()
	if app.killNameMisses == nil {
		app.killNameMisses = map[int64]time.Time{}
	}
	if _, exists := app.killNameMisses[id]; !exists && len(app.killNameMisses) >= maxKillNameMisses {
		for k, t := range app.killNameMisses {
			if now.Sub(t) >= time.Hour {
				delete(app.killNameMisses, k)
			}
		}
		for len(app.killNameMisses) >= maxKillNameMisses {
			var oldestKey int64
			var oldestAt time.Time
			first := true
			for k, t := range app.killNameMisses {
				if first || t.Before(oldestAt) {
					oldestKey, oldestAt, first = k, t, false
				}
			}
			if first {
				break
			}
			delete(app.killNameMisses, oldestKey)
		}
	}
	app.killNameMisses[id] = now
}

// resolveEntityNames settles a set of entity IDs into the shared
// name caches in bulk: IDs already cached, or in the one-hour
// no-answer backoff, are skipped; the rest go through the bulk
// names path, bounded per pass, and the ones ESI does not answer
// enter the backoff. The recent-kills warming pass and the
// render-noted drain share it, so both keep the same bookkeeping.
func (app *Application) resolveEntityNames(ctx context.Context, ids []int64) {
	seen := make(map[int64]bool, len(ids))
	var missing []int64
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := app.esi.CachedCharacterName(id); ok {
			continue
		}
		if _, ok := app.esi.CachedCorpName(id); ok {
			continue
		}
		if _, ok := app.esi.CachedAllianceName(id); ok {
			continue
		}
		if app.killNameBackedOff(id) {
			continue // asked within the hour; EVE had no answer
		}
		missing = append(missing, id)
		if len(missing) >= 3*universeNamesChunk {
			break
		}
	}
	if len(missing) == 0 {
		return
	}
	got, _ := app.resolveUniverseNamesLimited(ctx, &fetchBudget{left: 6}, missing)
	for _, id := range missing {
		if _, ok := got[id]; !ok {
			app.markKillNameMiss(id)
		}
	}
	if len(got) > 0 {
		logging.Debugf("killboard: resolved %d of %d names", len(got), len(missing))
	}
}

// resolveNotedNames drains the name caches' miss registry: the
// IDs pages asked for and the caches did not hold. Resolving
// them here is what makes a name a page showed as a placeholder
// settle because it was viewed, on any page that reads the
// caches. The killboard maintenance cycle calls it as a
// backstop; renders kick it directly (kickNameResolve).
func (app *Application) resolveNotedNames(ctx context.Context) {
	ids := app.esi.DrainNameMisses()
	if len(ids) == 0 {
		return
	}
	app.resolveEntityNames(ctx, ids)
}

// kickNameResolve starts the noted-names pass in the background
// when a render left misses in the registry. Single-flight: a
// kick while a pass is running is a no-op (that pass drained
// already, or the misses wait for the next kick or the worker
// cycle). The render never waits on ESI. Without a worker
// context (a bare test literal) there is no background lifecycle
// to run the pass on, so nothing is kicked; tests drive
// resolveNotedNames directly.
func (app *Application) kickNameResolve() {
	if app.workerCtx == nil || !app.esi.NameMissesPending() {
		return
	}
	app.nameResolveMu.Lock()
	if app.nameResolveRunning {
		app.nameResolveMu.Unlock()
		return
	}
	app.nameResolveRunning = true
	app.nameResolveMu.Unlock()
	if !app.startBackground(func() {
		defer func() {
			app.nameResolveMu.Lock()
			app.nameResolveRunning = false
			app.nameResolveMu.Unlock()
		}()
		app.resolveNotedNames(app.workerCtx)
	}) {
		app.nameResolveMu.Lock()
		app.nameResolveRunning = false
		app.nameResolveMu.Unlock()
	}
}
