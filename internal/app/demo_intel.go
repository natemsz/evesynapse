package app

// The demo account's intel: one channel of its own around Tama, with a
// gang moving through it, an older camp and a lone tackler. It fills the
// Intel Workbench, the feed and the map for someone trying the demo.
//
// Everything is invented and stays with the demo. The channel belongs to
// the demo account and is shared with no one, so its reports reach no
// other reader. Its scans are stored without a system, because the scan
// page lists every scan of a system to everyone; the reports keep theirs.
// The names are read from the demo's cast and never from the site's own
// list of pilots, so no lookup and no history walk starts for them.
//
// Reports go stale in half an hour, so the worker files the story again
// once its newest report is that old.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/intelanalyze"
	"evesynapse/internal/logging"
	"evesynapse/internal/scan"
)

// demoIntelChannel is the channel's name, and how the seed knows it.
const demoIntelChannel = "Tama pipe"

// demoIntelHostiles are the channel's known hostiles, with the kills a
// local list shows beside each and the ship they made them in.
var demoIntelHostiles = []struct {
	ID    int64
	Note  string
	Kills int64
	Ship  int64
}{
	{demoRivalUlric, "Calls targets for Hollow Tide", 14, 29988}, // Proteus
	{demoRivalVera, "Flies the Loki", 9, 29990},
	{demoRivalWes, "", 6, 17720},                         // Cynabal
	{demoRivalXan, "", 21, 11999},                        // Vagabond
	{demoRivalYara, "Tackle, warps in first", 11, 11174}, // Keres
	{demoRivalZeke, "", 4, 17720},                        // Cynabal
	{demoRivalAdda, "Logistics", 0, 0},
	{demoRivalBoro, "Logistics", 0, 0},
	{demoCharKato, "Runs Kedama Watch", 7, 0},
	{demoCharRhen, "", 3, 0},
	{demoCharLio, "", 5, 0},
}

// demoIntelReport is one report of the story: words someone typed, or a
// pasted d-scan or local list.
type demoIntelReport struct {
	Ago      time.Duration
	By       int64
	System   string
	Text     string
	Hostiles int32
	Clear    bool
	DScan    string
	Local    []int64
}

// demoTamaDScan is the gang on the Kedama gate as the client copies it.
const demoTamaDScan = "29990\tLow Tide\tLoki\t38 km\n" +
	"29988\tUndertow\tProteus\t41 km\n" +
	"17720\tRiptide\tCynabal\t52 km\n" +
	"17720\tBreaker\tCynabal\t2,310 km\n" +
	"11999\tBackwash\tVagabond\t55 km\n" +
	"11174\tEddy\tKeres\t29 km\n" +
	"11978\tLifeline\tScimitar\t78 km\n" +
	"11978\tSecond Wind\tScimitar\t81 km\n" +
	"33470\tJust Passing\tStratios\t1.4 AU\n" +
	"33475\tMobile Tractor Unit\tMobile Tractor Unit\t3.1 AU\n" +
	"26506\tCaldari Frigate Wreck\tCaldari Frigate Wreck\t44 km\n" +
	"29629\tKedama\tStargate (Caldari Region)\t12 km\n" +
	"11\tTama VII\tPlanet (Temperate)\t2.6 AU\n" +
	"7\tTama - Star\tSun K7 (Orange)\t9.8 AU"

// demoIntelStory is the channel's reports, oldest first, as the reports
// would have come in: each joins the group and the thread of the ones
// before it.
var demoIntelStory = []demoIntelReport{
	{Ago: 5 * time.Hour, By: demoCharMina, System: "Kedama", Text: "Lio Marsh in a Claw on the Nisuwa gate", Hostiles: 1},
	{Ago: 3*time.Hour + 20*time.Minute, By: demoCharDario, System: "Sujarento", Text: "Kato Vire, Rhen Absalom camping the Tama gate, Drake, Thrasher", Hostiles: 2},
	{Ago: 2*time.Hour + 40*time.Minute, By: demoCharMina, System: "Kedama", Text: "Kedama clear", Clear: true},
	{Ago: 26 * time.Minute, By: demoCharSera, System: "Kedama", Text: "Hollow Tide moving to the Tama gate, Loki, Proteus, 2 Cynabal, Vagabond, Keres", Hostiles: 6},
	{Ago: 21 * time.Minute, By: demoCharDario, System: "Tama", Text: "Ulric Stone, Vera Pike on the Kedama gate, Loki, Proteus", Hostiles: 2},
	{Ago: 15 * time.Minute, By: demoCharacterID, System: "Tama", Local: []int64{
		demoCharacterID, demoCharSera, demoCharMarcus, demoCharIlya,
		demoRivalUlric, demoRivalVera, demoRivalWes, demoRivalXan, demoRivalYara, demoRivalZeke,
	}},
	{Ago: 9 * time.Minute, By: demoCharSera, System: "Tama", DScan: demoTamaDScan},
	{Ago: 4 * time.Minute, By: demoCharacterID, System: "Tama", Local: []int64{
		demoCharacterID, demoCharSera, demoCharDario, demoCharMarcus, demoCharIlya,
		demoRivalUlric, demoRivalVera, demoRivalWes, demoRivalXan, demoRivalYara, demoRivalZeke, demoRivalAdda, demoRivalBoro,
	}},
}

// keepDemoIntelRecent files the demo's reports again once the newest one
// no longer counts as recent on the workbench.
func (app *Application) keepDemoIntelRecent(ctx context.Context, now time.Time) {
	userID := app.demoUserID(ctx)
	if !app.demoOpen() || userID == 0 {
		return
	}
	ch, err := app.queries.GetDemoIntelChannel(ctx, db.GetDemoIntelChannelParams{UserID: userID, Name: demoIntelChannel})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("demo: read intel channel: %v", err)
		return
	}
	if err == nil && now.Sub(ch.NewestAt) < dashRecent {
		return
	}
	if err := app.writeDemoIntel(ctx, userID, now.UTC()); err != nil {
		logging.Errorf("demo: %v", err)
	}
}

// writeDemoIntel clears the demo channel and files its story, ending a
// few minutes before now. The channel keeps its ID from one time to the
// next.
func (app *Application) writeDemoIntel(ctx context.Context, userID int64, now time.Time) error {
	q := app.queries
	ch, err := q.GetDemoIntelChannel(ctx, db.GetDemoIntelChannelParams{UserID: userID, Name: demoIntelChannel})
	if errors.Is(err, pgx.ErrNoRows) {
		ch.ID, err = q.CreateIntelChannel(ctx, db.CreateIntelChannelParams{
			OwnerUserID: userID, Name: demoIntelChannel, Description: "Sightings around Tama and Kedama.", CreatedAt: now,
		})
	}
	if err != nil {
		return fmt.Errorf("intel channel: %w", err)
	}
	if err := q.ClearDemoIntel(ctx, ch.ID); err != nil {
		return fmt.Errorf("clear intel: %w", err)
	}
	for _, h := range demoIntelHostiles {
		if err := q.AddIntelWatch(ctx, db.AddIntelWatchParams{ChannelID: ch.ID, CharacterID: h.ID, Note: h.Note, AddedBy: userID, AddedAt: now}); err != nil {
			return fmt.Errorf("known hostile %d: %w", h.ID, err)
		}
	}
	names := map[string]int64{}
	for _, h := range demoIntelHostiles {
		names[strings.ToLower(demoCastName(h.ID))] = h.ID
	}
	dict := app.intelDict(ctx, ch.ID, nil)
	dict.Names = nil
	dict.Pilot = func(lower string) (int64, string, bool, bool) {
		id, ok := names[lower]
		return id, demoCastName(id), ok, true
	}
	for _, r := range demoIntelStory {
		sys, err := q.GetSDESystemByName(ctx, r.System)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // this install's SDE lacks the system
		}
		if err != nil {
			return fmt.Errorf("intel system %q: %w", r.System, err)
		}
		at := now.Add(-r.Ago)
		p := db.InsertIntelReportParams{
			ChannelID: ch.ID, SystemID: sys.SystemID, AuthorUserID: userID, AuthorCharacterID: r.By, Reporter: demoCastName(r.By),
			Text: r.Text, Pilots: r.Text, Hostiles: r.Hostiles, Clear: r.Clear, Source: "form", SeenAt: at, CreatedAt: at,
		}
		var counts *intelanalyze.StandingCounts
		if r.DScan != "" || len(r.Local) > 0 {
			if counts, err = app.fileDemoScan(ctx, &p, r); err != nil {
				return err
			}
		}
		a := intelanalyze.Analyze(intelanalyze.Input{System: p.SystemID, Text: p.Text, Hostiles: int(p.Hostiles), Clear: p.Clear}, dict)
		// Nothing is left over and nothing is owed, so no later pass
		// takes these reports up again.
		a.Residue = nil
		a.Flags = append(a.Flags, rosterOfferedFlag)
		if counts != nil && counts.Total() > 0 {
			a.Counts = counts
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return err
		}
		p.Kind, p.Analysis = a.Kind, string(raw)
		if _, err := app.storeIntelReport(ctx, p); err != nil {
			return fmt.Errorf("intel report: %w", err)
		}
	}
	return nil
}

// fileDemoScan stores a report's d-scan or local list and gives the
// report the sentence a pasted one would carry.
func (app *Application) fileDemoScan(ctx context.Context, p *db.InsertIntelReportParams, r demoIntelReport) (*intelanalyze.StandingCounts, error) {
	res := scanResult{Kind: scan.KindLocal, SystemID: p.SystemID}
	var pasted *scan.Result
	raw := r.DScan
	if raw != "" {
		parsed, err := scan.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("d-scan: %w", err)
		}
		res = app.readScan(ctx, parsed, p.SystemID)
		app.priceScan(ctx, res.DScan)
		pasted = &parsed
	} else {
		res.Local, raw = app.demoLocal(r.Local, p.SystemID, p.SeenAt)
	}
	body, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	id, err := newScanID()
	if err != nil {
		return nil, err
	}
	if err := app.queries.InsertScan(ctx, db.InsertScanParams{
		ID: id, Kind: string(res.Kind), UserID: p.AuthorUserID, Raw: raw, Result: string(body), CreatedAt: p.SeenAt, DscanRows: dscanRowsOf(raw),
	}); err != nil {
		return nil, fmt.Errorf("scan: %w", err)
	}
	text, split := app.scanReportText(ctx, p.ChannelID, res, pasted, p.AuthorCharacterID)
	p.Text, p.Pilots, p.Hostiles, p.ScanID, p.Source = text, text, scanHostiles(res), id, "scan"
	return standingCountsOf(split), nil
}

// demoLocal reads a local list of the demo's cast, and gives back the
// list as pasted.
func (app *Application) demoLocal(ids []int64, systemID int64, at time.Time) (*localReading, string) {
	kills := map[int64]int64{}
	for _, h := range demoIntelHostiles {
		kills[h.ID] = h.Kills
	}
	l := &localReading{}
	corps := map[int64]string{}
	names := make([]string, len(ids))
	for i, id := range ids {
		p := localPilot{ID: id, Name: demoCastName(id), CorpID: demoCastCorp(id)}
		if n := kills[id]; n > 0 {
			p.Kills, p.LastSystem = n, systemID
			p.LastKill = at.Add(-time.Duration(20+n) * time.Hour)
		}
		if n, ok := app.CachedCorpName(p.CorpID); ok {
			corps[p.CorpID] = n
		}
		l.Pilots = append(l.Pilots, p)
		names[i] = p.Name
	}
	l.Alliances = groupLocal(l.Pilots, corps)
	return l, strings.Join(names, "\n")
}
