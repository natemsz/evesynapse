package app

// ---------------------------------------------------------------------------
// Pilot intel: what EveSynapse knows of a pilot's doings, on their public
// page (/pilot/), and the known-hostiles lists intel channels keep.
//
// From the killboard, public kills only (posted to zKillboard), the last
// 90 days: kills, solo kills, losses, ISK destroyed; where and when they
// were last seen and in what; the ships they fly; where they hunt; the
// hours (EVE time) they are active; who they fly with; their latest kills
// and losses. Once the pilot has a stored activity profile
// (pilot_activity.go), the section's aggregates are the profile's
// instead: the whole recorded record, with their usual hull and the
// gang size they fly with. Anyone can see this: it is all public.
//
// For a signed-in reader, from what is theirs to read: reports in their
// intel channels that name the pilot (the last 7 days), their own local
// scans with the pilot in them, and the channels that watch the pilot.
// Anyone who may post to a channel adds a pilot to its known hostiles
// with a note, or takes one off; the channel page lists them
// with where each was last seen, and the map's "Watched pilots" layer
// pins them (map_mine.go).
// ---------------------------------------------------------------------------

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

const (
	pilotIntelWindow   = 90 * 24 * time.Hour
	pilotReportsWindow = 7 * 24 * time.Hour
	watchSeenWindow    = 48 * time.Hour
	maxWatchPerChannel = 500
	// "Flies with" counts a pilot's newest 500 kills in their rolling
	// 365-day window (matching CountPilotCompanions), and pilot.html
	// and look.html disclose the 500-kill cap beside the heading.
	pilotCompanionKills = 500
)

type pilotCount struct {
	ID      int64
	Name    string
	N       int64
	Text    string // the count as prose, when one bare number is not the story (a profile's ship rows: flown, final blows, lost)
	Pct     int
	SecText string
	SecTier int
	Ago     string
}

type pilotCompanion struct {
	ID           int64
	Name         string
	CorpID       int64
	CorpName     string
	AllianceID   int64
	AllianceName string
	N            int64
}

type pilotKill struct {
	KillmailID int64
	Lost       bool
	Ship       string
	ShipTypeID int64
	Flew       string
	SystemID   int64
	System     string
	SecText    string
	SecTier    int
	Value      string
	Ago        string
}

type pilotReport struct {
	Channel  string
	SystemID int64
	System   string
	SecText  string
	SecTier  int
	Text     string
	By       string
	Ago      string
}

// pilotScan is one of the reader's local scans with the pilot in it.
type pilotScan struct {
	ID      string
	System  string
	SecText string
	SecTier int
	Ago     string
}

type pilotWatch struct {
	ChannelID int64
	Channel   string
	Note      string
}

// pilotIntelView is the intel part of the pilot page.
type pilotIntelView struct {
	CharacterID int64
	Name        string
	Any         bool
	// HasIntel: the section holds actual intel on this pilot,
	// killboard activity, or the reader's channel reports, scans or
	// watched lists naming them. The page gives such a section the
	// rail placement (pilot.html); an empty section keeps the plain
	// stacked placement it has always had.
	HasIntel   bool
	Kills      int64
	Solo       int64
	Losses     int64
	ISK        string
	ISKLost    string
	Uncounted  bool   // the counts did not load, so no 0 stands for them
	Lately     string // their kills and losses of the last 90 days
	Ever       string // and of all time
	LastSeen   *pilotKill
	Ships      []pilotCount
	Systems    []pilotCount
	Hours      []module.DayHour
	Peak       string
	Companions []pilotCompanion
	Recent     []pilotKill
	// ProfileBacked: the aggregates above come from the pilot's
	// stored activity profile (pilot_activity.go), the whole of
	// their recorded kills and losses, rather than the last 90
	// days of the local board. Set only when a profile with a
	// record exists; the template labels the section with the
	// wider scope and the profile's own freshness (UpdatedAgo).
	ProfileBacked bool
	UpdatedAgo    string
	UsualShip     string
	Gang          string
	LastActive    string

	SignedIn bool
	Reports  []pilotReport
	Scans    []pilotScan
	Watched  []pilotWatch
	CanWatch []channelRow // channels the reader may add the pilot to
}

// setISK is what was destroyed and what was lost, each empty at nothing.
func (v *pilotIntelView) setISK(killed, lost float64) {
	if killed > 0 {
		v.ISK = humanize.ISKCompact(killed)
	}
	if lost > 0 {
		v.ISKLost = humanize.ISKCompact(lost)
	}
}

func killsAndLosses(kills, losses int64) string {
	return fmt.Sprintf("%s kills, %s losses", esi.FormatInt(kills), esi.FormatInt(losses))
}

func pctOf(n, top int64) int {
	if top <= 0 {
		return 0
	}
	return max(3, int(n*100/top))
}

// pilotYearStats reads a pilot's rolling 365-day ISK and solo totals
// from the stored daily aggregates over [endDay - 364d .. endDay] UTC
// (365 inclusive UTC dates), pairing them with the gathered profile's
// kill and loss counts over the same UTC-day window.
func (app *Application) pilotYearStats(ctx context.Context, id int64, endAt time.Time, kills, losses int64) (db.GetKillEntityStatsRangeRow, error) {
	if endAt.IsZero() {
		endAt = time.Now().UTC()
	}
	since := pilotActivityWindowStart(endAt)
	st, err := app.queries.GetKillEntityStatsRange(ctx, db.GetKillEntityStatsRangeParams{
		Kind: "character", EntityID: id, Since: since, Until: endAt,
	})
	st.Kills, st.Losses = kills, losses
	return st, err
}

func (app *Application) loadPilotIntel(ctx context.Context, id int64, name string) *pilotIntelView {
	v := &pilotIntelView{CharacterID: id, Name: name}
	now := time.Now().UTC()
	names := app.newKillNames(ctx)
	if v.Name == "" {
		v.Name = names.character(id)
	}
	// Stored activity profile first: when it backs the page, its
	// rolling 365-day aggregates take the place of the unprofiled
	// daily queries below.
	act := app.loadPilotActivity(ctx, id, names, now)
	profileBacked := act != nil && act.Any

	historyRead := app.pilotHistoryRead(ctx, id)
	var recentLatest time.Time
	if rows, err := app.queries.ListPilotRecentKills(ctx, db.ListPilotRecentKillsParams{CharacterID: id, MaxRows: 10}); err == nil {
		for _, r := range rows {
			if !historyRead && r.KillmailTime.Before(everyKillSince) {
				break
			}
			if recentLatest.IsZero() {
				recentLatest = r.KillmailTime.UTC()
			}
			sys := names.system(r.SystemID)
			k := pilotKill{KillmailID: r.KillmailID, Lost: r.Lost, SystemID: r.SystemID, ShipTypeID: r.ShipTypeID, Ship: names.typeName(r.ShipTypeID),
				System: sys.Name, Ago: ageText(now, r.KillmailTime)}
			k.SecText, k.SecTier = secRound(sys.Security)
			if r.Flew > 0 {
				k.Flew = names.typeName(r.Flew)
			}
			if r.Value > 0 {
				k.Value = humanize.ISKCompact(r.Value)
			}
			v.Recent = append(v.Recent, k)
		}
		if len(v.Recent) > 0 {
			last := v.Recent[0]
			v.LastSeen = &last
		}
	}

	// The rolling 365-day window ends at the pilot's own latest kill or
	// loss on record, not today, so a pilot who took a break keeps their
	// most recent active year.
	endAt := now
	if profileBacked && !act.LastActiveAt.IsZero() {
		endAt = act.LastActiveAt
	} else if !recentLatest.IsZero() {
		endAt = recentLatest
	} else {
		minTime := time.Unix(0, 0).UTC()
		if !historyRead {
			minTime = everyKillSince
		}
		if latest, err := app.queries.GetPilotLatestFeedTime(ctx, db.GetPilotLatestFeedTimeParams{
			CharacterID: id, MinTime: minTime,
		}); err == nil && !latest.IsZero() {
			endAt = latest.UTC()
		}
	}
	since := pilotActivityWindowStart(endAt)

	if !profileBacked {
		if st, err := app.queries.GetKillEntityStatsRange(ctx, db.GetKillEntityStatsRangeParams{
			Kind: "character", EntityID: id, Since: since, Until: endAt,
		}); err == nil {
			v.Kills, v.Solo, v.Losses = st.Kills, st.Solo, st.Losses
			v.setISK(st.IskKilled, st.IskLost)
			v.Lately = killsAndLosses(st.Kills, st.Losses)
		} else {
			v.Uncounted = true
			logging.Warnf("pilot intel %d: stats: %v", id, err)
		}
		if rows, err := app.queries.ListKillEntityTopShipsRange(ctx, db.ListKillEntityTopShipsRangeParams{Kind: "character", EntityID: id, Since: since, Until: endAt, MaxRows: 8}); err == nil && len(rows) > 0 {
			for _, r := range rows {
				if r.Flown > 0 {
					v.Ships = append(v.Ships, pilotCount{ID: r.ShipTypeID, Name: names.typeName(r.ShipTypeID), N: r.Flown, Pct: pctOf(r.Flown, rows[0].Flown)})
				}
			}
		}
		if rows, err := app.queries.ListKillEntityTopSystemsRange(ctx, db.ListKillEntityTopSystemsRangeParams{Kind: "character", EntityID: id, Since: since, Until: endAt, MaxRows: 8}); err == nil && len(rows) > 0 {
			for _, r := range rows {
				sys := names.system(r.SystemID)
				c := pilotCount{ID: r.SystemID, Name: sys.Name, N: r.N, Pct: pctOf(r.N, rows[0].N)}
				c.SecText, c.SecTier = secRound(sys.Security)
				v.Systems = append(v.Systems, c)
			}
		}
	}
	if profileBacked && act.HasCompanions {
		if rows, err := app.queries.ListPilotActivityCompanions(ctx, id); err == nil {
			for _, r := range rows {
				v.Companions = append(v.Companions, pilotCompanion{ID: r.CompanionID, Name: names.character(r.CompanionID), N: r.Kills,
					CorpID: r.CorporationID, CorpName: names.corp(r.CorporationID), AllianceID: r.AllianceID, AllianceName: names.alliance(r.AllianceID)})
			}
		} else {
			logging.Warnf("pilot intel %d: companions: %v", id, err)
		}
	} else if rows, err := app.queries.ListPilotCompanions(ctx, db.ListPilotCompanionsParams{
		CharacterID: id, Since: since, Until: endAt, MaxKills: pilotCompanionKills,
	}); err == nil {
		for _, r := range rows {
			v.Companions = append(v.Companions, pilotCompanion{ID: r.CharacterID, Name: names.character(r.CharacterID), N: r.N,
				CorpID: r.CorporationID, CorpName: names.corp(r.CorporationID), AllianceID: r.AllianceID, AllianceName: names.alliance(r.AllianceID)})
		}
	}
	if profileBacked {
		st, err := app.pilotYearStats(ctx, id, endAt, act.Kills, act.Losses)
		if err != nil {
			logging.Warnf("pilot intel %d: stats: %v", id, err)
		}
		v.Kills, v.Losses, v.Solo = st.Kills, st.Losses, st.Solo
		v.setISK(st.IskKilled, st.IskLost)
		v.Ships = nil
		for _, s := range act.Ships {
			v.Ships = append(v.Ships, pilotCount{ID: s.ID, Name: s.Name, Pct: s.Pct, Text: s.Text})
		}
		v.Systems = act.Systems
		v.Hours = act.Hours
		v.Peak = act.Peak
		v.ProfileBacked = true
		v.UpdatedAgo = act.UpdatedAgo
		v.UsualShip = act.UsualShip
		v.Gang = act.Gang
		v.LastActive = act.LastActive
	}
	// No stored activity yet: offer the pilot to the background
	// history backfill and render what is stored. The page never
	// fetches at render; the record fills in behind it.
	if v.Kills+v.Losses == 0 && len(v.Recent) == 0 {
		app.notePilotsEncountered([]int64{id})
	}
	v.Any = v.Kills+v.Losses > 0 || len(v.Recent) > 0
	v.HasIntel = v.Any

	// The reader's own: channel reports naming the pilot, their scans
	// with the pilot in them, the channels watching the pilot.
	ident := app.intelIdentity(ctx)
	if ident.userID == 0 {
		return v
	}
	v.SignedIn = true
	chans := app.accessibleChannels(ctx, ident)
	chanName := map[int64]string{}
	var chanIDs []int64
	for _, c := range chans {
		chanName[c.ID] = c.Name
		chanIDs = append(chanIDs, c.ID)
	}
	if len(chanIDs) > 0 && utf8.RuneCountInString(v.Name) >= 3 && !strings.HasPrefix(v.Name, "Pilot #") {
		if rows, err := app.queries.ListReportsNaming(ctx, db.ListReportsNamingParams{ChannelIds: chanIDs, Since: now.Add(-pilotReportsWindow), Pattern: module.EscapeLike(v.Name)}); err == nil {
			for _, r := range rows {
				sys := names.system(r.SystemID)
				p := pilotReport{Channel: chanName[r.ChannelID], SystemID: r.SystemID, System: sys.Name, Text: r.Text, By: r.Reporter, Ago: ageText(now, r.SeenAt)}
				p.SecText, p.SecTier = secRound(sys.Security)
				v.Reports = append(v.Reports, p)
			}
		}
	}
	ids := app.sessionScanIDs(ctx)
	if ids == nil {
		ids = []string{}
	}
	if rows, err := app.queries.ListScansWithPilot(ctx, db.ListScansWithPilotParams{UserID: ident.userID, Ids: ids, CharacterID: id}); err == nil {
		for _, r := range rows {
			s := pilotScan{ID: r.ID, Ago: ageText(now, r.CreatedAt)}
			if r.SystemID > 0 {
				sys := names.system(r.SystemID)
				s.System = sys.Name
				s.SecText, s.SecTier = secRound(sys.Security)
			}
			v.Scans = append(v.Scans, s)
		}
	}
	watching := map[int64]bool{}
	if len(chanIDs) > 0 {
		if rows, err := app.queries.ListIntelWatch(ctx, chanIDs); err == nil {
			for _, r := range rows {
				if r.CharacterID == id {
					watching[r.ChannelID] = true
					v.Watched = append(v.Watched, pilotWatch{ChannelID: r.ChannelID, Channel: chanName[r.ChannelID], Note: r.Note})
				}
			}
		}
	}
	for _, c := range chans {
		if c.CanPost && !watching[c.ID] {
			v.CanWatch = append(v.CanWatch, channelRow{ID: c.ID, Name: c.Name})
		}
	}
	v.HasIntel = v.HasIntel || len(v.Reports) > 0 || len(v.Scans) > 0 || len(v.Watched) > 0
	return v
}

// handlePilotWatch is POST /pilot/watch: add (or, with remove, take
// off) a pilot on a channel's known hostiles.
func (app *Application) handlePilotWatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PostFormValue("character"), 10, 64)
	cid, _ := strconv.ParseInt(r.PostFormValue("channel"), 10, 64)
	back := r.PostFormValue("back")
	if !module.IsLocalPath(back) {
		back = "/pilot/?character=" + strconv.FormatInt(id, 10)
	}
	flash := app.flashBack(w, r, back)
	if id <= 0 {
		flash("No pilot named.")
		return
	}
	ident := app.intelIdentity(ctx)
	c, ok := app.channelAccess(ctx, ident, cid)
	if !ok || !c.CanPost {
		flash("You cannot change that channel's known hostiles.")
		return
	}
	if r.PostFormValue("remove") != "" {
		if err := app.queries.RemoveIntelWatch(ctx, db.RemoveIntelWatchParams{ChannelID: c.ID, CharacterID: id}); err != nil {
			flash("That did not go through. Please try again.")
			return
		}
		flash("Off " + c.Name + "'s known hostiles.")
		return
	}
	if rows, err := app.queries.ListIntelWatch(ctx, []int64{c.ID}); err == nil && len(rows) >= maxWatchPerChannel {
		flash(fmt.Sprintf("A channel watches up to %d pilots.", maxWatchPerChannel))
		return
	}
	note := module.ClipRunes(strings.TrimSpace(r.PostFormValue("note")), 140)
	if err := app.queries.AddIntelWatch(ctx, db.AddIntelWatchParams{ChannelID: c.ID, CharacterID: id, Note: note, AddedBy: ident.userID, AddedAt: time.Now().UTC()}); err != nil {
		logging.Errorf("pilot watch: %v", err)
		flash("That did not go through. Please try again.")
		return
	}
	flash("On " + c.Name + "'s known hostiles.")
}

// watchRow is one known hostile on a channel page.
type watchRow struct {
	ID       int64
	Name     string
	Note     string
	SystemID int64 // where they were last seen, 0 when not lately
	System   string
	SecText  string
	SecTier  int
	Ago      string
}

// channelWatch lists a channel's known hostiles with where each was
// last seen on a public kill (the last 48 hours).
func (app *Application) channelWatch(ctx context.Context, channelID int64) []watchRow {
	rows, err := app.queries.ListIntelWatch(ctx, []int64{channelID})
	if err != nil || len(rows) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.CharacterID)
	}
	seen := map[int64]db.ListPilotsLastSeenRow{}
	if s, err := app.queries.ListPilotsLastSeen(ctx, db.ListPilotsLastSeenParams{CharacterIds: ids, Since: time.Now().Add(-watchSeenWindow)}); err == nil {
		for _, x := range s {
			seen[x.CharacterID] = x
		}
	}
	names := app.newKillNames(ctx)
	now := time.Now()
	out := make([]watchRow, 0, len(rows))
	for _, r := range rows {
		w := watchRow{ID: r.CharacterID, Name: names.character(r.CharacterID), Note: r.Note}
		if s, ok := seen[r.CharacterID]; ok {
			sys := names.system(s.SystemID)
			w.SystemID, w.System, w.Ago = s.SystemID, sys.Name, ageText(now, s.KillmailTime)
			w.SecText, w.SecTier = secRound(sys.Security)
		}
		out = append(out, w)
	}
	// The recently seen first.
	sort.SliceStable(out, func(i, j int) bool { return out[i].SystemID != 0 && out[j].SystemID == 0 })
	return out
}

// mineWatched is the map's "Watched pilots": the reader's channels'
// known hostiles, where each was last seen on a public kill.
type mineWatched struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Sys  int64  `json:"sys"`
	At   int64  `json:"at"`
	Note string `json:"note,omitempty"`
}

func (app *Application) mineWatched(ctx context.Context, userID int64) []mineWatched {
	ident := app.intelIdentityFor(ctx, userID, 0)
	var chanIDs []int64
	for _, c := range app.accessibleChannels(ctx, ident) {
		chanIDs = append(chanIDs, c.ID)
	}
	out := []mineWatched{}
	if len(chanIDs) == 0 {
		return out
	}
	rows, err := app.queries.ListIntelWatch(ctx, chanIDs)
	if err != nil || len(rows) == 0 {
		return out
	}
	note := map[int64]string{}
	var ids []int64
	for _, r := range rows {
		if _, dup := note[r.CharacterID]; !dup {
			ids = append(ids, r.CharacterID)
		}
		if note[r.CharacterID] == "" {
			note[r.CharacterID] = r.Note
		}
	}
	seen, err := app.queries.ListPilotsLastSeen(ctx, db.ListPilotsLastSeenParams{CharacterIds: ids, Since: time.Now().Add(-watchSeenWindow)})
	if err != nil {
		return out
	}
	names := app.newKillNames(ctx)
	for _, s := range seen {
		out = append(out, mineWatched{ID: s.CharacterID, Name: names.character(s.CharacterID), Sys: s.SystemID, At: s.KillmailTime.Unix(), Note: note[s.CharacterID]})
	}
	return out
}
