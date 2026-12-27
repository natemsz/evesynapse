package app

// ---------------------------------------------------------------------------
// The intel workbench (/intel/workbench/{reportID}/): one report
// opened up -- its stored scan or roster reading broken down the
// way the scan tool breaks a paste down, its pilots with what the
// site has stored about them, the difference against the previous
// report in the same channel and system, and the system's gates
// with their stored activity. Everything renders from stored
// rows: the report, its scan reading and the paste it was made
// from, settled pilot records, place activity distilled at
// ingest. Nothing is fetched and nothing is invented: a field no
// stored source speaks for is left out, never filled in.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/intelanalyze"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
	"evesynapse/internal/scan"
)

// wbDossierCap bounds how many roster pilots get their settled
// pilot record read for the page: more than any roster a report
// carries in practice, and a hard stop so a huge local paste
// cannot turn one render into an unbounded read.
const wbDossierCap = 200

// --- Roles ---------------------------------------------------------------

// Workbench roles: what the ships are filtered by, from the SDE group. The
// labels are the design's; the membership is the SDE's group for
// the type, nothing inferred per hull.
var (
	wbRoleOrder = []string{"dictor", "recon", "logi", "command", "capital", "subcap", "probes"}
	wbRoleLabel = map[string]string{
		"dictor":  "Interdictors / HICs",
		"recon":   "Force Recon / Cyno",
		"logi":    "Logistics",
		"command": "Command / Links",
		"capital": "Capitals / Supers",
		"subcap":  "DPS / Tackle",
		"probes":  "Probes & Bubbles",
	}
	// The role of one hull type, in the table.
	wbHullRole = map[string]string{
		"dictor":  "Interdictor / Bubble",
		"recon":   "Force Recon / Cyno",
		"logi":    "Logistics",
		"command": "Command / Links",
		"capital": "Capital / Super",
		"subcap":  "DPS / Tackle",
		"probes":  "Probes / Bubbles",
	}
	wbCapitalGroups = map[string]bool{
		"Titan": true, "Supercarrier": true, "Carrier": true, "Dreadnought": true,
		"Lancer Dreadnought": true, "Force Auxiliary": true,
		"Capital Industrial Ship": true, "Command Carrier": true,
	}
)

// wbRoleOf is a ship type's workbench role from its SDE group.
func wbRoleOf(group string) string {
	switch {
	case group == "Interdictor" || group == "Heavy Interdiction Cruiser":
		return "dictor"
	case group == "Force Recon Ship":
		return "recon"
	case group == "Logistics" || group == "Logistics Frigate":
		return "logi"
	case group == "Command Ship" || group == "Command Destroyer":
		return "command"
	case wbCapitalGroups[group]:
		return "capital"
	default:
		return "subcap"
	}
}

// doctrineFlags names a composition's doctrine from its role
// tallies: the flags a distinctive composition earns, in the
// order the workbench speaks them. A tally earning no flag
// names no doctrine; the hulls are described instead. The
// workbench's d-scan panel and the tracked gang's event line share
// these words (gangDoctrineLabel, intel_gangs.go).
func doctrineFlags(roleN map[string]int) []string {
	var doc []string
	if roleN["dictor"] > 0 {
		doc = append(doc, "Bubble Camp")
	}
	if roleN["capital"] > 0 {
		doc = append(doc, fmt.Sprintf("%d Capital(s)", roleN["capital"]))
	}
	if roleN["recon"] > 0 {
		doc = append(doc, "Cyno")
	}
	return doc
}

// wbCaps are the capability lines a hull class carries in the
// inspector: what the class is for, in the design's own words, from
// the SDE group alone.
func wbCaps(group string) []string {
	switch group {
	case "Interdictor":
		return []string{"Interdiction Sphere Launcher"}
	case "Heavy Interdiction Cruiser":
		return []string{"Warp Disruption Field Generator (Infinite Point / Bubble)"}
	case "Force Recon Ship":
		return []string{"Covert Ops Cloak", "Covert Cynosural Field", "Cynosural Field"}
	case "Combat Recon Ship":
		return []string{"Not Shown on Directional Scan"}
	case "Logistics", "Logistics Frigate":
		return []string{"Remote Repairs"}
	case "Command Ship", "Command Destroyer":
		return []string{"Command Bursts"}
	case "Strategic Cruiser":
		return []string{"Subsystem Dependent (T3C)", "Covert Cloak Subgroup Possible"}
	case "Stealth Bomber":
		return []string{"Covert Ops Cloak", "Bomb Launcher"}
	case "Interceptor":
		return []string{"Immune to Interdiction Bubbles"}
	case "Titan", "Supercarrier", "Carrier", "Dreadnought", "Lancer Dreadnought", "Force Auxiliary":
		return []string{"Capital Hull"}
	}
	return nil
}

// --- View ------------------------------------------------------------------

// wbPick is a choice over the ships or the pilots: it keeps the rows whose
// data-<Key> names the picked value. Its first option, Any, keeps them all.
type wbPick struct {
	Key, Name string
	Options   module.Options
	total     int
}

func newWbPick(key, name, anyLabel string, total int) *wbPick {
	return &wbPick{Key: key, Name: name, Options: module.Options{{Label: anyLabel}}, total: total}
}

// add offers a value n rows have, unless it would keep every row or none.
func (p *wbPick) add(value, label string, n int) {
	if n > 0 && n < p.total {
		p.Options = append(p.Options, module.Option{Value: value, Label: fmt.Sprintf("%s (%d)", label, n)})
	}
}

// wbPicks drops the picks with nothing to choose.
func wbPicks(picks ...*wbPick) []*wbPick {
	return slices.DeleteFunc(picks, func(p *wbPick) bool { return len(p.Options) == 1 })
}

type wbInstance struct {
	Name string // the item's own name from the paste
	Dist string
	On   bool // on grid (a row with no distance shown reads as present)
}

type wbHull struct {
	TypeID  int64
	Name    string
	Class   string // SDE group
	Sub     string // class, then the first item name the paste showed
	Role    string
	RoleKey string
	N       int
	Grid    int // of N, how many on grid
	Range   string
	// Instances are the paste's own rows of this type, for the
	// inspector.
	Instances []wbInstance
}

// Ref is the hull's picture and name, which open it in the inspector of page.
func (h wbHull) Ref(page string) itemsheet.ItemRef {
	return itemsheet.NewItemRef(h.TypeID, h.Name).WithSub(h.Sub).Link(wbOpen(page, wbPart("hull", h.TypeID))).Stepped("in")
}

// Alert is whether the hull's role changes what to do next: a bubble, or a
// cyno.
func (h wbHull) Alert() bool { return h.RoleKey == "dictor" || h.RoleKey == "recon" }

type wbClassRow struct {
	Class   string
	Names   string
	RoleKey string
	N       int
	Grid    int
	Off     int
}

type wbPilot struct {
	ID       int64
	Name     string
	CorpLine string // Corp [TICK] - Alliance, "" when not stored, or where the row's heading says it
	Bucket   string // hostile | friendly | neutral | unknown
	Standing string // the bucket in words, "" where the row's heading says it
	Sec      string // dossier security status, "" when none stored
	Age      string // dossier age ("6.6y", "19d old"), "" when none stored
	Young    bool   // dossier-backed: under 90 days old
	Recent   bool   // dossier-backed: joined this corp within 7 days
	KillHere bool   // the roster reading's own sighting: got a kill in this system this week
	Kills    string // sighting line from the reading, "" when none
	Detail   string // opens this pilot in the inspector, "" without a record
}

// Ref is the pilot's portrait and name, which open them in the inspector,
// or their page when no record is stored.
func (p wbPilot) Ref() itemsheet.ItemRef {
	facts := slices.DeleteFunc([]string{p.Standing, p.CorpLine, p.Kills}, func(s string) bool { return s == "" })
	r := itemsheet.ItemRef{Name: p.Name, Picture: portraitURL(p.ID, 64), Sub: strings.Join(facts, " · ")}
	var warn []string
	if p.KillHere {
		warn = append(warn, "Kill here this week")
	}
	if p.Young {
		warn = append(warn, "Under 90 days old")
	}
	if p.Recent {
		warn = append(warn, "Joined under 7 days ago")
	}
	r.Warn = strings.Join(warn, " · ")
	switch {
	case p.Detail != "":
		return r.Link(p.Detail).Stepped("in")
	case p.ID > 0:
		return r.Link(fmt.Sprintf("/pilot/?character=%d", p.ID))
	}
	return r
}

type wbAlliance struct {
	Name     string
	Badge    string // the majority standing of its pilots, "" when mixed
	BadgeKey string
	CorpLine string // "3 corps: A [X], B [Y]"
	NPilots  int
	Young    int // dossier-backed counts, complete or not shown
	Recent   int
	FlagsOK  bool
	Pilots   []wbPilot
}

// Flags are the alliance's new faces in words, "" for none or not known.
func (a wbAlliance) Flags() string {
	var parts []string
	if a.FlagsOK && a.Young > 0 {
		parts = append(parts, humanize.Plural(a.Young, "pilot")+" under 90 days old")
	}
	if a.FlagsOK && a.Recent > 0 {
		parts = append(parts, fmt.Sprintf("%d joined under 7 days ago", a.Recent))
	}
	return strings.Join(parts, " · ")
}

type wbDelta struct {
	Name string
	N    int    // how many changed hands
	Dir  string // "added" | "left" | "grid"
	Text string // the grid part of it
}

// Change is the hull's change in words: "2 more, 1 on grid now".
func (d wbDelta) Change() string {
	switch d.Dir {
	case "added":
		return strings.TrimSuffix(fmt.Sprintf("%d more, %s", d.N, d.Text), ", ")
	case "left":
		return fmt.Sprintf("%d gone", d.N)
	}
	return d.Text
}

type wbPilotDelta struct {
	ID     int64
	Name   string
	Dir    string // "joined" | "left"
	Bucket string // standing word for a joined pilot
}

type wbGate struct {
	SystemID int64
	Name     string
	SecText  string
	SecTier  int
	Class    string // Highsec | Lowsec | Nullsec
	Region   string
	HasStats bool
	Jumps    int64
	Ship     int64
	Pod      int64
}

// wbPart is how the address names what the inspector shows
// (?open=hull-587), beside "paste" for the paste box.
func wbPart(kind string, id int64) string { return kind + "-" + strconv.FormatInt(id, 10) }

// PasteHref opens the paste box.
func (v *workbenchView) PasteHref() string { return wbOpen(v.Href, "paste") }

// wbOpen is a report's page with a part of it in the inspector.
func wbOpen(page, part string) string {
	if strings.Contains(page, "?") {
		return page + "&open=" + part
	}
	return page + "?open=" + part
}

type wbHullDetail struct {
	Part      string
	TypeID    int64
	Title     string
	Class     string
	Slots     string
	Warp      string
	Mass      string
	Sensor    string
	Role      string
	Caps      []string
	Desc      string
	Instances []wbInstance
}

type wbPilotDetail struct {
	Part     string
	ID       int64
	Name     string
	AgeLine  string // "2410 days (6.6y)"
	Sec      string
	Standing string
	Warn     string // the young / recent-join note, "" when neither
	History  []pilotHistoryView
	Record   *pilotIntelView // the open pilot's; the others' are loaded when opened
}

type workbenchView struct {
	Error string

	ReportID    int64
	ChannelID   int64
	ChannelName string
	CanPost     bool
	SystemID    int64
	Href        string   // the report's own page, under Pick
	Pick        feedPick `json:"-"` // the view the page is on (intel_view.go)
	Open        string   // what the inspector shows (wbPart, or "paste"), "" for nothing

	// Header snapshot.
	Snapshot string    // "HED-GP Gatecamp (Catch)"
	SeenAt   time.Time // the group's latest when grouped
	SysName  string
	Ago      string
	Headline string
	Reporter string
	Hulls    int
	PilotsN  int

	// The group picture: set when the report's group has more
	// than one member and the page renders the stored
	// composite. Rail lists the members; RailKinds summarizes
	// them by kind for the rail's header.
	Grouped   bool
	GroupID   int64
	Rail      []wbRailItem
	RailMore  int // members beyond the rail's cap
	RailKinds string

	// The tracked gang: set when fusion tracks the report's
	// group as part of a gang sighted beyond this group alone
	// (intel_gangs.go). The head carries the gang as an event:
	// its composition, its doctrine where the hulls name one,
	// the systems it has been sighted in, how fresh the
	// tracking is, and its likely ships with their bases.
	GangTracked  bool
	GangComp     string
	GangDoctrine string
	GangTrail    string
	GangSeen     string
	GangConf     int
	GangStale    bool
	GangLikely   []wbGangLikely

	// The standing split of the pilots seen.
	HasCounts bool
	Hostile   int
	Neutral   int
	Friendly  int
	Unclass   int

	// The system.
	SecText  string
	SecTier  int
	RegionID int64
	Region   string
	Space    string // Highsec | Lowsec | Nullsec
	HasStats bool
	LastHour string // "151 jumps, 17 ships and 10 pods killed in the last hour"
	Jumps1h  int64
	ShipPod  string // "27 / 14"
	NPC1h    int64
	Sov      string

	// D-scan panel.
	HasDScan   bool
	OnGrid     int // ships on grid
	PointBlank int // ships within 50 km
	Objects    int
	Roles      string // how many of the objects have each role
	Doctrine   string
	ShipPicks  []*wbPick
	Types      []wbHull // aggregated by type (ships, then deployables)
	Rows       []wbHull // individual rows, closest first
	Classes    []wbClassRow

	// Local panel.
	PilotPicks []*wbPick
	Alliances  []wbAlliance
	AllPilots  []wbPilot
	Unknown    []string
	NoLocal    bool // neither a roster reading nor named pilots

	// Diff view.
	HasPrev     bool
	PrevAgo     string
	PrevBy      string
	DiffGroup   bool // the other side is the group's previous composite
	HullDeltas  []wbDelta
	PilotDeltas []wbPilotDelta

	// System view.
	Gates []wbGate

	// What the inspector can show.
	HullDetails  []wbHullDetail
	PilotDetails []wbPilotDetail
}

// Seen is when the report, or the latest of its group, was made.
func (v *workbenchView) Seen() string { return humanize.Moment(v.SeenAt) }

// opens is whether the inspector has the part an address names.
func (v *workbenchView) opens(part string) bool {
	return part == "paste" && v.CanPost ||
		slices.ContainsFunc(v.HullDetails, func(d wbHullDetail) bool { return d.Part == part }) ||
		slices.ContainsFunc(v.PilotDetails, func(d wbPilotDetail) bool { return d.Part == part })
}

// --- Handler ---------------------------------------------------------------

// reportFromPath is the stored report the address names and its channel,
// when the reader has access to it.
func (app *Application) reportFromPath(r *http.Request) (rep db.IntelReport, c accessChannel, ok bool) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "reportID"), 10, 64)
	if err != nil {
		return rep, c, false
	}
	if rep, err = app.queries.GetIntelReportFull(ctx, id); err != nil {
		return rep, c, false
	}
	c, ok = app.channelAccess(ctx, app.intelIdentity(ctx), rep.ChannelID)
	return rep, c, ok
}

// handleWorkbenchReport is GET /intel/workbench/{reportID}/report: the
// open report alone, which dashboard.js puts beside the list.
func (app *Application) handleWorkbenchReport(w http.ResponseWriter, r *http.Request) {
	rep, c, ok := app.reportFromPath(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	pick := app.workbenchPick(ctx, r.URL.Query(), app.accessibleChannels(ctx, app.intelIdentity(ctx)))
	app.RenderFragment(w, "intel_workbench.html", "wbd-report", app.buildWorkbench(ctx, rep, c, pick))
}

func (app *Application) handleWorkbench(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx)
	id := app.intelIdentity(ctx)
	rep, c, ok := app.reportFromPath(r)
	if !ok {
		data.Workbench = &workbenchView{Error: "This report does not exist, or you have no access to its channel."}
		data.IntelDashboard = app.workbenchDashboard(ctx, id, r.URL.Query(), 0)
		app.render(ctx, w, http.StatusNotFound, "intel_workbench.html", data)
		return
	}
	data.IntelDashboard = app.workbenchDashboard(ctx, id, r.URL.Query(), app.reportThread(ctx, rep.GroupID))
	v := app.buildWorkbench(ctx, rep, c, data.IntelDashboard.Pick)
	data.Workbench = v
	if part := r.URL.Query().Get("open"); v.opens(part) {
		v.Open, data.IntelDashboard.Depth = part, 2
		for i := range v.PilotDetails {
			if d := &v.PilotDetails[i]; d.Part == part {
				d.Record = app.pilotRecord(ctx, d.ID, d.Name)
			}
		}
	}
	title := v.SysName
	if title == "" {
		title = "Report"
	}
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: title + " · Intel Workbench", CanonicalPath: feedPick{}.Workbench(rep.ID)})
	app.render(ctx, w, http.StatusOK, "intel_workbench.html", data)
}

// buildWorkbench assembles the page from the report's stored rows, its links
// under pick.
func (app *Application) buildWorkbench(ctx context.Context, rep db.IntelReport, c accessChannel, pick feedPick) *workbenchView {
	names := app.newKillNames(ctx)
	v := &workbenchView{
		ReportID: rep.ID, ChannelID: rep.ChannelID, ChannelName: c.Name,
		CanPost: c.CanPost, SystemID: rep.SystemID, Href: pick.Workbench(rep.ID), Pick: pick,
		Headline: rep.Text, Reporter: rep.Reporter,
		Ago: ageText(time.Now(), rep.SeenAt), SeenAt: rep.SeenAt,
	}
	sys := names.system(rep.SystemID)
	v.SysName = sys.Name
	v.SecText, v.SecTier = secRound(sys.Security)
	region := names.region(sys.RegionID)
	v.Region, v.RegionID, v.Space = region, sys.RegionID, secClassWord(sys.Security)
	// The snapshot's name: system, what the report is, region.
	label := intelKindLabels[rep.Kind]
	if label == "" {
		label = "Report"
	}
	v.Snapshot = sys.Name + " " + label
	if region != "" {
		v.Snapshot += " (" + region + ")"
	}

	var analysis intelanalyze.Analysis
	if rep.Analysis != "" {
		_ = json.Unmarshal([]byte(rep.Analysis), &analysis)
	}
	if analysis.Counts != nil {
		v.HasCounts = true
		v.Hostile, v.Friendly = analysis.Counts.Hostile, analysis.Counts.Friendly
		v.Neutral, v.Unclass = analysis.Counts.Neutral, analysis.Counts.Unclassified
	}

	// The stored reading behind the report, and the paste it was
	// made from (kept with the scan): the reading gives the
	// tallies, the paste gives back each row's own distance.
	var res scanResult
	var rawRows []scan.DScanRow
	if rep.ScanID != "" {
		if row, err := app.queries.GetScan(ctx, rep.ScanID); err == nil {
			_ = json.Unmarshal([]byte(row.Result), &res)
			rawRows = scanDScanRows(row)
		}
	}

	// The group picture: when the report's group has more than
	// one member, the page renders the stored composite (the
	// newest d-scan governing, the locals merged) and the diff
	// runs against the previous composite. A singleton renders
	// exactly as it always has, from its own stored rows.
	var comp, prevComp *intelComposite
	grouped := false
	if rep.GroupID > 0 {
		var ok bool
		comp, prevComp, ok = app.loadGroupComposite(ctx, rep.GroupID)
		grouped = ok && len(comp.Members) > 1
	}
	fillAnalysis := &analysis
	dscan, dscanRows, local := res.DScan, rawRows, res.Local
	if grouped {
		now := time.Now()
		v.Grouped = true
		v.GroupID = rep.GroupID
		if comp.Headline != "" {
			v.Headline = comp.Headline
		}
		if !comp.LatestAt.IsZero() {
			v.Ago = ageText(now, comp.LatestAt)
			v.SeenAt = comp.LatestAt
		}
		v.Rail, v.RailMore = wbRail(now, comp, rep.ID)
		v.RailKinds = wbRailKinds(comp)
		if comp.Counts != nil {
			v.HasCounts = true
			v.Hostile, v.Friendly = comp.Counts.Hostile, comp.Counts.Friendly
			v.Neutral, v.Unclass = comp.Counts.Neutral, comp.Counts.Unclassified
		} else if comp.Local != nil {
			v.HasCounts = false // wbFillLocal recounts from the union
		}
		if comp.DScan != nil {
			dscan, dscanRows = comp.DScan, comp.DScanRows
		}
		local = comp.Local
		fillAnalysis = &intelanalyze.Analysis{Pilots: comp.Pilots, Ships: comp.Ships, Counts: comp.Counts}
	}

	// A lone gate reading's headline is its sentence, phrased
	// from its own system's side, as on the feed (intel_analysis.go).
	if !grouped && rep.ScanID == "" && analysis.Gate > 0 {
		if s, ok := gateReadingSentence(rep.Kind, analysis, v.SysName, names.system(analysis.Gate).Name); ok {
			v.Headline = s
		}
	}

	if dscan != nil {
		app.wbFillDScan(ctx, v, dscan, dscanRows)
	}
	app.wbFillLocal(ctx, v, rep.ChannelID, rep.SystemID, fillAnalysis, local, names)
	if v.Hulls == 0 {
		for _, s := range fillAnalysis.Ships {
			n := s.N
			if n == 0 {
				n = 1
			}
			v.Hulls += n
		}
	}
	if v.HasCounts {
		v.Headline = localNotes(v.Headline)
	}
	app.wbFillSystem(ctx, v, rep.SystemID, names)
	app.wbFillGang(ctx, v, rep, names)
	if grouped {
		if prevComp != nil {
			v.HasPrev = true
			v.DiffGroup = true
			if n := len(prevComp.Members); n > 0 {
				last := prevComp.Members[n-1]
				v.PrevAgo = ageText(time.Now(), last.SeenAt)
				v.PrevBy = last.Reporter
			}
			curRes := &scanResult{DScan: comp.DScan, Local: comp.Local}
			prevRes := &scanResult{DScan: prevComp.DScan, Local: prevComp.Local}
			prevA := &intelanalyze.Analysis{Pilots: prevComp.Pilots, Ships: prevComp.Ships}
			app.wbFillDiffSets(v, curRes, fillAnalysis, prevRes, prevA)
		}
	} else {
		app.wbFillDiff(ctx, v, rep, &analysis, &res)
	}
	return v
}

// wbGangLikely is one likely ship attribution on the gang
// strip: the pilot, the ship, the probability where the
// attribution carries one (an elimination link carries none),
// and the basis stated in full.
type wbGangLikely struct {
	PilotID int64
	Pilot   string
	Ship    string
	ShipID  int64
	Prob    int // percent; 0 for an elimination link
	Basis   string
}

// wbFillGang fills the tracked-gang strip from the gang the
// report's group stands in, when fusion tracks one and it has
// been sighted beyond this group alone. Everything reads the
// stored gang row; the confidence decays from it at render.
func (app *Application) wbFillGang(ctx context.Context, v *workbenchView, rep db.IntelReport, names *killNames) {
	if rep.GroupID <= 0 {
		return
	}
	g := app.gangForGroup(ctx, rep.GroupID)
	if !g.showsAsEvent() {
		return
	}
	now := time.Now()
	jumps, jumpOK := app.jumpDistance(ctx, g.LastSystem, rep.SystemID)
	conf := gangConfidenceAt(g, now, jumps, jumpOK)
	v.GangTracked = true
	v.GangComp = gangCompLine(g.Snap)
	v.GangDoctrine = gangDoctrineLabel(g.Snap)
	v.GangSeen = "last seen " + ageText(now, g.LastSeen)
	v.GangConf = int(math.Round(100 * conf))
	v.GangStale = conf < gangStaleConfidence
	if len(g.Snap.Systems) > 1 {
		parts := make([]string, 0, len(g.Snap.Systems))
		for _, id := range g.Snap.Systems {
			if s := names.system(id).Name; s != "" {
				parts = append(parts, s)
			}
		}
		v.GangTrail = strings.Join(parts, " → ")
	}
	for _, l := range g.Snap.Likely {
		wl := wbGangLikely{PilotID: l.PilotID, Pilot: l.PilotName, Ship: l.ShipName, ShipID: l.TypeID, Basis: l.Basis}
		if l.Prob > 0 {
			wl.Prob = int(math.Round(100 * l.Prob))
		}
		v.GangLikely = append(v.GangLikely, wl)
	}
}

// wbScanKindLabel names a scan's kind the way the page does.
func wbScanKindLabel(k scan.Kind) string {
	switch k {
	case scan.KindDScan:
		return "D-Scan"
	case scan.KindLocal:
		return "Local"
	case scan.KindFleet:
		return "Fleet"
	case scan.KindProbe:
		return "Probe Scan"
	}
	return "Scan"
}

// secClassWord names a security band the way the design does.
func secClassWord(sec float64) string {
	switch {
	case sec >= 0.5:
		return "Highsec"
	case sec > 0.0:
		return "Lowsec"
	default:
		return "Nullsec"
	}
}

// wbDist words a d-scan distance the way the design does: metres
// under a kilometre, kilometres under an AU, then AU.
func wbDist(km float64) string {
	switch {
	case km < 0:
		return "-"
	case km < 1:
		return strconv.FormatFloat(km*1000, 'f', 0, 64) + " m"
	case km < scan.AUKm:
		return strconv.FormatFloat(km, 'f', 0, 64) + " km"
	default:
		return strconv.FormatFloat(km/scan.AUKm, 'f', 1, 64) + " AU"
	}
}

// --- The d-scan panel ------------------------------------------------------

// wbTypeRows is the paste's rows by type.
type wbTypeRows map[int64][]scan.DScanRow

func wbGroupRows(rows []scan.DScanRow) wbTypeRows {
	g := wbTypeRows{}
	for _, r := range rows {
		g[r.TypeID] = append(g[r.TypeID], r)
	}
	return g
}

func (g wbTypeRows) instances(typeID int64) []wbInstance {
	rows := g[typeID]
	out := make([]wbInstance, 0, len(rows))
	for _, r := range rows {
		out = append(out, wbInstance{Name: r.Name, Dist: wbDist(r.DistKm), On: r.DistKm < 0 || r.DistKm <= scanGridKm})
	}
	return out
}

func (g wbTypeRows) rangeText(typeID int64) string {
	rows := g[typeID]
	lo, hi, any := 0.0, 0.0, false
	for _, r := range rows {
		if r.DistKm < 0 {
			continue
		}
		if !any || r.DistKm < lo {
			lo = r.DistKm
		}
		if !any || r.DistKm > hi {
			hi = r.DistKm
		}
		any = true
	}
	if !any {
		return ""
	}
	if hi-lo < 0.5 {
		return wbDist(lo)
	}
	return wbDist(lo) + " – " + wbDist(hi)
}

func (g wbTypeRows) firstName(typeID int64) string {
	if rows := g[typeID]; len(rows) > 0 {
		return rows[0].Name
	}
	return ""
}

// wbFillDScan fills the d-scan panel from the stored reading and its
// paste.
func (app *Application) wbFillDScan(ctx context.Context, v *workbenchView, d *dscanReading, rawRows []scan.DScanRow) {
	v.HasDScan = true
	v.OnGrid = d.ShipsGrid
	v.Hulls = d.Ships
	v.Objects = d.Ships
	groups := wbGroupRows(rawRows)

	// Roles over the ship types, deployables as their own.
	roleN := map[string]int{}
	onGrid := 0
	for _, c := range d.Types {
		roleN[wbRoleOf(c.Class)] += c.N
		onGrid += c.Grid
	}
	for _, c := range d.Deployables {
		roleN["probes"] += c.N
		onGrid += c.Grid
		v.Objects += c.N
	}
	role := newWbPick("role", "Role", "Any role", v.Objects)
	var roles []string
	for _, slug := range wbRoleOrder {
		role.add(slug, wbRoleLabel[slug], roleN[slug])
		if n := roleN[slug]; n > 0 {
			roles = append(roles, fmt.Sprintf("%d %s", n, wbRoleLabel[slug]))
		}
	}
	v.Roles = strings.Join(roles, ", ")
	grid := newWbPick("grid", "Range", "Any range", v.Objects)
	grid.add("on", "On grid", onGrid)
	grid.add("off", "Off grid", v.Objects-onGrid)
	v.ShipPicks = wbPicks(role, grid)
	v.Doctrine = strings.Join(doctrineFlags(roleN), " + ")

	// The aggregated table: ship types in the reading's own
	// order, then the deployables.
	mk := func(c scanCount, probes bool) wbHull {
		role := wbRoleOf(c.Class)
		if probes {
			role = "probes"
		}
		h := wbHull{TypeID: c.ID, Name: c.Name, Class: c.Class, Role: wbHullRole[role], RoleKey: role,
			N: c.N, Grid: c.Grid, Range: groups.rangeText(c.ID), Instances: groups.instances(c.ID)}
		h.Sub = c.Class
		if first := groups.firstName(c.ID); first != "" && first != c.Name {
			h.Sub += " · \u201c" + first + "\u201d"
		}
		return h
	}
	for _, c := range d.Types {
		v.Types = append(v.Types, mk(c, false))
	}
	for _, c := range d.Deployables {
		v.Types = append(v.Types, mk(c, true))
	}

	// Individual rows: the paste's ship and deployable rows,
	// closest first, a row the client showed no distance for
	// last.
	shipOrDep := map[int64]bool{}
	byID := map[int64]wbHull{}
	for _, h := range v.Types {
		shipOrDep[h.TypeID] = true
		byID[h.TypeID] = h
	}
	sorted := append([]scan.DScanRow(nil), rawRows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		di, dj := sorted[i].DistKm, sorted[j].DistKm
		if di < 0 {
			di = 1 << 40
		}
		if dj < 0 {
			dj = 1 << 40
		}
		return di < dj
	})
	for _, r := range sorted {
		if !shipOrDep[r.TypeID] {
			continue
		}
		base := byID[r.TypeID]
		if base.RoleKey != "probes" && r.DistKm >= 0 && r.DistKm < 50 {
			v.PointBlank++
		}
		row := wbHull{TypeID: r.TypeID, Name: r.TypeName, Class: base.Class, Role: base.Role, RoleKey: base.RoleKey,
			N: 1, Range: wbDist(r.DistKm)}
		if r.DistKm >= 0 && r.DistKm <= scanGridKm {
			row.Grid = 1
		}
		row.Sub = base.Class
		if r.Name != "" && r.Name != r.TypeName {
			row.Sub += " · \u201c" + r.Name + "\u201d"
		}
		v.Rows = append(v.Rows, row)
	}

	// By class: the table's types folded by SDE group, so the
	// three modes agree with each other.
	classN := map[string]*wbClassRow{}
	var classOrder []string
	for _, h := range v.Types {
		cr := classN[h.Class]
		if cr == nil {
			cr = &wbClassRow{Class: h.Class, RoleKey: h.RoleKey}
			classN[h.Class] = cr
			classOrder = append(classOrder, h.Class)
		}
		cr.N += h.N
		cr.Grid += h.Grid
		if cr.Names == "" {
			cr.Names = h.Name
		} else if !strings.Contains(cr.Names, h.Name) {
			cr.Names += ", " + h.Name
		}
	}
	for _, name := range classOrder {
		cr := classN[name]
		cr.Off = cr.N - cr.Grid
		v.Classes = append(v.Classes, *cr)
	}
	slices.SortStableFunc(v.Classes, func(a, b wbClassRow) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Class, b.Class))
	})

	app.wbFillHullDetails(ctx, v)
}

// wbFillHullDetails builds what the inspector shows of each type from
// stored data: slot layout, warp, mass and sensor from the type's
// stored dogma attributes (one batched read), its SDE
// description, and its instances in this scan.
func (app *Application) wbFillHullDetails(ctx context.Context, v *workbenchView) {
	if len(v.Types) == 0 {
		return
	}
	ids := make([]int64, 0, len(v.Types))
	for _, h := range v.Types {
		ids = append(ids, h.TypeID)
	}
	attrs := map[int64]map[int64]float64{}
	if rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, ids); err == nil {
		for _, r := range rows {
			if attrs[r.TypeID] == nil {
				attrs[r.TypeID] = map[int64]float64{}
			}
			attrs[r.TypeID][r.AttributeID] = r.Value
		}
	} else {
		logging.Warnf("workbench: type attributes: %v", err)
	}
	for _, h := range v.Types {
		d := wbHullDetail{Part: wbPart("hull", h.TypeID), TypeID: h.TypeID, Title: h.Name, Class: h.Class, Role: h.Role,
			Caps: wbCaps(h.Class), Instances: h.Instances}
		if a := attrs[h.TypeID]; a != nil {
			hi, med, low, rig := int(a[14]), int(a[13]), int(a[12]), int(a[1137])
			if hi+med+low+rig > 0 {
				d.Slots = fmt.Sprintf("%dH / %dM / %dL / %dR", hi, med, low, rig)
			}
			if w := a[600]; w > 0 {
				d.Warp = strconv.FormatFloat(3*w, 'f', 1, 64) + " AU/s"
			}
			if m := a[4]; m > 0 {
				d.Mass = wbKg(m)
			}
			for _, s := range []struct {
				id   int64
				name string
			}{{211, "Gravimetric"}, {210, "Magnetometric"}, {209, "Ladar"}, {208, "Radar"}} {
				if sv := a[s.id]; sv > 0 {
					d.Sensor = fmt.Sprintf("%s (%d)", s.name, int(sv))
					break
				}
			}
		}
		if t, ok := app.sdeType(h.TypeID); ok {
			d.Desc = strings.TrimSpace(t.Description)
		} else if t, err := app.queries.GetSDEType(ctx, h.TypeID); err == nil {
			d.Desc = strings.TrimSpace(t.Description)
		}
		v.HullDetails = append(v.HullDetails, d)
	}
}

// wbKg words a mass in kilograms with thousands separators.
func wbKg(m float64) string {
	s := strconv.FormatFloat(m, 'f', 0, 64)
	var out strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(r)
	}
	return out.String() + " kg"
}

// --- The local panel, the pilots' details ----------------------------------

// wbBucketWord names a standing bucket the way the page speaks
// of it; the buckets are channelStanding's.
func wbBucketWord(b int) string {
	switch b {
	case bucketHostile:
		return "hostile"
	case bucketFriendly:
		return "friendly"
	case bucketNeutral:
		return "neutral"
	}
	return "unknown"
}

func wbBucketTitle(b string) string {
	switch b {
	case "hostile":
		return "Hostile"
	case "friendly":
		return "Friendly"
	case "neutral":
		return "Neutral"
	}
	return "Unclassified"
}

// wbDossier is one pilot's settled record, read for the page.
type wbDossier struct {
	payload  pilotPayload
	ageDays  int
	sec      float64
	ageOK    bool
	joinDays int // days in the current corporation, -1 when unknown
}

// wbDossiers reads the settled pilot records of ids in one
// bounded pass; pilots without a settled record are absent.
func (app *Application) wbDossiers(ctx context.Context, ids []int64) map[int64]*wbDossier {
	out := map[int64]*wbDossier{}
	if len(ids) == 0 {
		return out
	}
	// The page of records is sorted and bounded in SQL
	// (ORDER BY + LIMIT): the handler reads about a page of
	// rows, not the full matching set truncated in Go.
	slices.Sort(ids)
	rows, err := app.queries.ListPilotRecordsByIDs(ctx, db.ListPilotRecordsByIDsParams{
		CharacterIds: ids, MaxRows: wbDossierCap,
	})
	if err != nil {
		logging.Warnf("workbench: pilot records: %v", err)
		return out
	}
	now := time.Now()
	for _, r := range rows {
		var p pilotPayload
		if json.Unmarshal([]byte(r.Payload), &p) != nil || p.Profile.Name == "" {
			continue
		}
		p.History = reconcilePilotHistory(p)
		d := &wbDossier{payload: p, sec: p.Profile.SecurityStatus, joinDays: -1}
		if t, err := time.Parse(time.RFC3339, p.Profile.Birthday); err == nil {
			d.ageDays = int(now.Sub(t).Hours() / 24)
			d.ageOK = true
		}
		if n := len(p.History); n > 0 {
			if t, err := time.Parse(time.RFC3339, p.History[n-1].Start); err == nil {
				d.joinDays = int(now.Sub(t).Hours() / 24)
			}
		}
		out[r.CharacterID] = d
	}
	return out
}

// settle fills what a pilot's settled record knows; page is the report's.
func (p *wbPilot) settle(d *wbDossier, page string) {
	if d == nil {
		return
	}
	p.Detail = wbOpen(page, wbPart("pilot", p.ID))
	p.Sec = strconv.FormatFloat(d.sec, 'f', 1, 64)
	if d.ageOK {
		p.Age = wbAge(d.ageDays)
		p.Young = d.ageDays < 90
	}
	p.Recent = d.joinDays >= 0 && d.joinDays <= 7
}

// wbPilotPicks are the choices over the pilots. New faces need every
// pilot's record: over some of them the counts would understate.
func wbPilotPicks(pilots []wbPilot, allSettled bool) []*wbPick {
	n := map[string]int{}
	for _, p := range pilots {
		n[p.Bucket]++
		if p.Young {
			n["young"]++
		}
		if p.Recent {
			n["recent"]++
		}
	}
	standing := newWbPick("standing", "Standing", "Any standing", len(pilots))
	for _, b := range []string{"hostile", "neutral", "friendly", "unknown"} {
		standing.add(b, wbBucketTitle(b), n[b])
	}
	faces := newWbPick("flag", "New faces", "New or not", len(pilots))
	if allSettled {
		faces.add("young", "Under 90 days old", n["young"])
		faces.add("recent", "Joined under 7 days ago", n["recent"])
	}
	return wbPicks(standing, faces)
}

// wbAge words a dossier age the way the roster shows it.
func wbAge(days int) string {
	if days < 365 {
		return fmt.Sprintf("%dd old", days)
	}
	return strconv.FormatFloat(float64(days)/365.25, 'f', 1, 64) + "y"
}

// wbFillLocal fills the local panel and the pilots' details: from the report's roster reading when it has
// one, else from the pilots its analysis named.
func (app *Application) wbFillLocal(ctx context.Context, v *workbenchView, channelID, systemID int64, analysis *intelanalyze.Analysis, local *localReading, names *killNames) {
	now := time.Now()
	if local != nil && len(local.Pilots) > 0 {
		v.PilotsN = len(local.Pilots) + len(local.Unknown)
		v.Unknown = local.Unknown
		st := app.channelStandingOf(ctx, channelID)
		ids := make([]int64, 0, len(local.Pilots))
		for _, lp := range local.Pilots {
			ids = append(ids, lp.ID)
		}
		dossiers := app.wbDossiers(ctx, ids)
		// Names the reading itself stores, group by group.
		corpName, alliName := map[int64]string{}, map[int64]string{}
		for _, g := range local.Alliances {
			alliName[g.ID] = g.Name
			if g.Corp {
				corpName[g.ID] = g.Name
			}
			for _, c := range g.Corps {
				corpName[c.ID] = c.Name
			}
		}
		buckets := map[int64]int{}
		counts := [4]int{}
		byID := map[int64]*wbPilot{}
		for _, lp := range local.Pilots {
			b := st.ofLocal(lp)
			buckets[lp.ID] = b
			counts[b]++
			p := &wbPilot{ID: lp.ID, Name: lp.Name, Bucket: wbBucketWord(b), Standing: wbBucketTitle(wbBucketWord(b))}
			// Corp line from the reading, tickers from the
			// pilot's own settled record where it has one.
			cn := corpName[lp.CorpID]
			an := alliName[lp.AllianceID]
			d := dossiers[lp.ID]
			ct, at := "", ""
			if d != nil {
				if cn == "" {
					cn = d.payload.Corp.Name
				}
				ct = d.payload.Corp.Ticker
				at = d.payload.Alliance.Ticker
				if an == "" {
					an = d.payload.Alliance.Name
				}
			}
			if cn != "" {
				p.CorpLine = cn
				if ct != "" {
					p.CorpLine += " [" + ct + "]"
				}
				if an != "" {
					p.CorpLine += " • "
					if at != "" {
						p.CorpLine += at
					} else {
						p.CorpLine += an
					}
				}
			}
			p.settle(d, v.Href)
			p.KillHere = lp.LastSystem == systemID && !lp.LastKill.IsZero() && now.Sub(lp.LastKill) <= 7*24*time.Hour
			if lp.Kills > 0 {
				p.Kills = humanize.Plural(int(lp.Kills), "kill")
				if lp.LastSystem > 0 && !p.KillHere {
					p.Kills += " · last in " + names.system(lp.LastSystem).Name
				}
			}
			byID[lp.ID] = p
			v.AllPilots = append(v.AllPilots, *p)
		}
		if !v.HasCounts {
			v.HasCounts = true
			v.Hostile, v.Friendly = counts[bucketHostile], counts[bucketFriendly]
			v.Neutral, v.Unclass = counts[bucketNeutral], counts[bucketUnknown]
		}
		v.PilotPicks = wbPilotPicks(v.AllPilots, len(dossiers) == len(local.Pilots))
		// Alliance sections, in the reading's own order; a
		// corporation outside any alliance is its own section,
		// and any pilot no group claims falls into a last one.
		grouped := map[int64]bool{}
		mkSection := func(name string, members []localPilot) {
			if len(members) == 0 {
				return
			}
			sec := wbAlliance{Name: name, NPilots: len(members)}
			bc := [4]int{}
			allDossiers := true
			corpsSeen := map[string]bool{}
			var corps []string
			for _, lp := range members {
				grouped[lp.ID] = true
				bc[buckets[lp.ID]]++
				p := byID[lp.ID]
				sec.Pilots = append(sec.Pilots, *p)
				if dossiers[lp.ID] == nil {
					allDossiers = false
				}
				if p.Young {
					sec.Young++
				}
				if p.Recent {
					sec.Recent++
				}
				if cn := corpName[lp.CorpID]; cn != "" && !corpsSeen[cn] {
					corpsSeen[cn] = true
					corps = append(corps, cn)
				}
			}
			sec.FlagsOK = allDossiers
			for b, word := range map[int]string{bucketHostile: "hostile", bucketFriendly: "friendly", bucketNeutral: "neutral"} {
				if bc[b]*2 > len(members) {
					sec.Badge, sec.BadgeKey = wbBucketTitle(word), word
				}
			}
			for i := range sec.Pilots {
				if sec.Pilots[i].Bucket == sec.BadgeKey {
					sec.Pilots[i].Standing = ""
				}
				if len(corps) == 1 {
					sec.Pilots[i].CorpLine = ""
				}
			}
			if len(corps) > 1 || (len(corps) == 1 && corps[0] != sec.Name) {
				shown := corps
				if len(shown) > 2 {
					shown = shown[:2]
				}
				sec.CorpLine = humanize.Plural(len(corps), "corp") + ": " + strings.Join(shown, ", ")
			}
			v.Alliances = append(v.Alliances, sec)
		}
		membersOf := func(g localGroup) []localPilot {
			var out []localPilot
			for _, lp := range local.Pilots {
				if g.Corp && lp.CorpID == g.ID && lp.AllianceID == 0 {
					out = append(out, lp)
				} else if !g.Corp && lp.AllianceID == g.ID {
					out = append(out, lp)
				}
			}
			return out
		}
		for _, g := range local.Alliances {
			var name strings.Builder
			name.WriteString(g.Name)
			if !g.Corp {
				// The alliance's ticker, from any member's record.
				for _, lp := range membersOf(g) {
					if d := dossiers[lp.ID]; d != nil && d.payload.Alliance.Ticker != "" {
						name.WriteString(" [" + d.payload.Alliance.Ticker + "]")
						break
					}
				}
			}
			mkSection(name.String(), membersOf(g))
		}
		var rest []localPilot
		for _, lp := range local.Pilots {
			if !grouped[lp.ID] {
				rest = append(rest, lp)
			}
		}
		if len(rest) > 0 {
			mkSection("Unallied / Independent", rest)
		}
		v.fillPilotDetails(dossiers, buckets)
		return
	}

	if analysis != nil && len(analysis.Pilots) > 0 {
		v.PilotsN = len(analysis.Pilots)
		ids := make([]int64, 0, len(analysis.Pilots))
		for _, p := range analysis.Pilots {
			ids = append(ids, p.ID)
		}
		dossiers := app.wbDossiers(ctx, ids)
		buckets := map[int64]int{}
		for _, ap := range analysis.Pilots {
			b := bucketUnknown
			if ap.Red {
				b = bucketHostile
			} else if ap.Friendly {
				b = bucketFriendly
			}
			buckets[ap.ID] = b
			p := wbPilot{ID: ap.ID, Name: ap.Name, Bucket: wbBucketWord(b), Standing: wbBucketTitle(wbBucketWord(b))}
			if d := dossiers[ap.ID]; d != nil {
				if d.payload.Corp.Name != "" {
					p.CorpLine = d.payload.Corp.Name
					if d.payload.Corp.Ticker != "" {
						p.CorpLine += " [" + d.payload.Corp.Ticker + "]"
					}
					if d.payload.Alliance.Ticker != "" {
						p.CorpLine += " • " + d.payload.Alliance.Ticker
					}
				}
			}
			p.settle(dossiers[ap.ID], v.Href)
			v.AllPilots = append(v.AllPilots, p)
		}
		v.PilotPicks = wbPilotPicks(v.AllPilots, len(dossiers) == len(analysis.Pilots))
		v.fillPilotDetails(dossiers, buckets)
		return
	}
	v.NoLocal = true
}

// fillPilotDetails builds what the inspector shows of each pilot whose
// settled record is on file. Their kills follow when one is opened
// (pilotRecord).
func (v *workbenchView) fillPilotDetails(dossiers map[int64]*wbDossier, buckets map[int64]int) {
	for i := range v.AllPilots {
		p := &v.AllPilots[i]
		d := dossiers[p.ID]
		if d == nil {
			continue
		}
		dr := wbPilotDetail{Part: wbPart("pilot", p.ID), ID: p.ID, Name: p.Name, Sec: strconv.FormatFloat(d.sec, 'f', 2, 64),
			Standing: wbBucketTitle(wbBucketWord(buckets[p.ID]))}
		if d.ageOK {
			dr.AgeLine = fmt.Sprintf("%d days old", d.ageDays)
			if d.ageDays >= 365 {
				dr.AgeLine = fmt.Sprintf("%d days (%s)", d.ageDays, wbAge(d.ageDays))
			}
		}
		young := d.ageOK && d.ageDays < 90
		recent := d.joinDays >= 0 && d.joinDays <= 7
		if young || recent {
			var parts []string
			if young {
				parts = append(parts, fmt.Sprintf("Character is %d days old", d.ageDays))
			}
			if recent && d.payload.Corp.Name != "" {
				parts = append(parts, fmt.Sprintf("joined %s %d days ago", d.payload.Corp.Name, d.joinDays))
			}
			if len(parts) > 0 {
				dr.Warn = strings.Join(parts, " and ") + ". Frequently indicates a dedicated Cyno, dictor, or eyes alt."
			}
		}
		dr.History = buildPilotHistoryViews(d.payload)
		v.PilotDetails = append(v.PilotDetails, dr)
	}
}

// pilotRecord is what is on record of a pilot's doings, cut to what the
// inspector shows. Of the intel channels it holds only the reader's own.
func (app *Application) pilotRecord(ctx context.Context, id int64, name string) *pilotIntelView {
	v := app.loadPilotIntel(ctx, id, name)
	v.Ships = v.Ships[:min(len(v.Ships), 4)]
	v.Systems = v.Systems[:min(len(v.Systems), 4)]
	v.Companions = v.Companions[:min(len(v.Companions), 6)]
	v.Recent = v.Recent[:min(len(v.Recent), 6)]
	v.Reports = v.Reports[:min(len(v.Reports), 3)]
	return v
}

// handleWorkbenchPilot is GET /intel/workbench/pilot/{characterID}: a
// pilot's record for the inspector, which workbench.js loads when the
// pilot is opened. It says nothing of the report they are in.
func (app *Application) handleWorkbenchPilot(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "characterID"), 10, 64)
	if err != nil || !plausibleCharacterID(id) {
		http.NotFound(w, r)
		return
	}
	app.RenderFragment(w, "intel_workbench.html", "wb-pilot-record", app.pilotRecord(r.Context(), id, ""))
}

// --- The system view --------------------------------------------------------

func (app *Application) wbFillSystem(ctx context.Context, v *workbenchView, systemID int64, names *killNames) {
	if stats, err := app.queries.GetSystemActivityStats(ctx, systemID); err == nil {
		v.HasStats = true
		v.Jumps1h = stats.Jumps1h
		v.ShipPod = fmt.Sprintf("%d / %d", stats.ShipKills1h, stats.PodKills1h)
		v.NPC1h = stats.NpcKills1h
		v.LastHour = fmt.Sprintf("%s, %s and %s killed in the last hour", humanize.Plural(int(stats.Jumps1h), "jump"), humanize.Plural(int(stats.ShipKills1h), "ship"), humanize.Plural(int(stats.PodKills1h), "pod"))
	}
	if sov, err := app.queries.GetSystemSovereignty(ctx, systemID); err == nil {
		switch {
		case sov.AllianceID > 0:
			v.Sov = names.alliance(sov.AllianceID)
		case sov.CorporationID > 0:
			v.Sov = names.corp(sov.CorporationID)
		case sov.FactionID > 0 && sov.FactionName != "":
			v.Sov = sov.FactionName
		}
	}
	neighbours, err := app.queries.ListSDESystemNeighbours(ctx, systemID)
	if err != nil || len(neighbours) == 0 {
		return
	}
	statsByID := map[int64]db.SystemActivityStat{}
	if rows, err := app.queries.ListSystemActivityStatsByIDs(ctx, neighbours); err == nil {
		for _, s := range rows {
			statsByID[s.SystemID] = s
		}
	}
	for _, id := range neighbours {
		sys := names.system(id)
		g := wbGate{SystemID: id, Name: sys.Name, Class: secClassWord(sys.Security), Region: names.region(sys.RegionID)}
		g.SecText, g.SecTier = secRound(sys.Security)
		if s, ok := statsByID[id]; ok {
			g.HasStats = true
			g.Jumps, g.Ship, g.Pod = s.Jumps1h, s.ShipKills1h, s.PodKills1h
		}
		v.Gates = append(v.Gates, g)
	}
	slices.SortStableFunc(v.Gates, func(a, b wbGate) int {
		return cmp.Or(cmp.Compare(b.Jumps, a.Jumps), cmp.Compare(a.Name, b.Name))
	})
}

// --- The diff view -----------------------------------------------------------

// wbTally is one side of the diff: how many of a hull, and how
// many of them on grid when the reading counted grids.
type wbTally struct {
	N, Grid int
	Known   bool // grid split known (a scan reading, not prose)
}

// wbTallies reads a report's hull tallies from its scan reading
// when it carries one, else from the ships its analysis named.
func wbTallies(res *scanResult, a *intelanalyze.Analysis) map[string]wbTally {
	out := map[string]wbTally{}
	if res != nil && res.DScan != nil {
		for _, c := range res.DScan.Types {
			out[c.Name] = wbTally{N: c.N, Grid: c.Grid, Known: true}
		}
		for _, c := range res.DScan.Deployables {
			out[c.Name] = wbTally{N: c.N, Grid: c.Grid, Known: true}
		}
		return out
	}
	if a != nil {
		for _, s := range a.Ships {
			n := s.N
			if n == 0 {
				n = 1
			}
			out[s.Name] = wbTally{N: n}
		}
	}
	return out
}

// wbRoster reads a report's pilot set: the roster reading's
// pilots, else the pilots its analysis named.
func wbRoster(res *scanResult, a *intelanalyze.Analysis) map[int64]string {
	out := map[int64]string{}
	if res != nil && res.Local != nil {
		for _, lp := range res.Local.Pilots {
			out[lp.ID] = lp.Name
		}
		return out
	}
	if a != nil {
		for _, p := range a.Pilots {
			out[p.ID] = p.Name
		}
	}
	return out
}

// wbReadStored loads a report's analysis and scan reading, as
// buildWorkbench loads the current report's.
func (app *Application) wbReadStored(ctx context.Context, rep db.IntelReport) (intelanalyze.Analysis, scanResult) {
	var a intelanalyze.Analysis
	if rep.Analysis != "" {
		_ = json.Unmarshal([]byte(rep.Analysis), &a)
	}
	var res scanResult
	if rep.ScanID != "" {
		if row, err := app.queries.GetScan(ctx, rep.ScanID); err == nil {
			_ = json.Unmarshal([]byte(row.Result), &res)
		}
	}
	return a, res
}

func (app *Application) wbFillDiff(ctx context.Context, v *workbenchView, rep db.IntelReport, cur *intelanalyze.Analysis, curRes *scanResult) {
	prev, err := app.queries.GetPreviousIntelReport(ctx, db.GetPreviousIntelReportParams{
		ChannelID: rep.ChannelID, SystemID: rep.SystemID, BeforeAt: rep.SeenAt, BeforeID: rep.ID})
	if err != nil {
		return
	}
	v.HasPrev = true
	v.PrevAgo = ageText(time.Now(), prev.SeenAt)
	v.PrevBy = prev.Reporter
	prevA, prevRes := app.wbReadStored(ctx, prev)
	app.wbFillDiffSets(v, curRes, cur, &prevRes, &prevA)
}

// wbFillDiffSets computes the diff view's deltas between two
// readings: hull tallies and rosters, current against previous.
// The report diff calls it with the previous report's reading;
// the group diff calls it with the previous composite's faces.
func (app *Application) wbFillDiffSets(v *workbenchView, curRes *scanResult, cur *intelanalyze.Analysis, prevRes *scanResult, prev *intelanalyze.Analysis) {
	curT, prevT := wbTallies(curRes, cur), wbTallies(prevRes, prev)
	names := map[string]bool{}
	for n := range curT {
		names[n] = true
	}
	for n := range prevT {
		names[n] = true
	}
	var added, left, grid []wbDelta
	for n := range names {
		c, p := curT[n], prevT[n]
		switch {
		case c.N > p.N:
			d := wbDelta{Name: n, N: c.N - p.N, Dir: "added"}
			if c.Known {
				d.Text = fmt.Sprintf("%d on grid now", c.Grid)
			}
			added = append(added, d)
		case c.N < p.N:
			left = append(left, wbDelta{Name: n, N: p.N - c.N, Dir: "left"})
		case c.Known && p.Known && c.Grid != p.Grid:
			grid = append(grid, wbDelta{Name: n, Dir: "grid",
				Text: fmt.Sprintf("%d on grid, %d before", c.Grid, p.Grid)})
		}
	}
	byN := func(ds []wbDelta) {
		slices.SortStableFunc(ds, func(a, b wbDelta) int {
			return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name))
		})
	}
	byN(added)
	byN(left)
	v.HullDeltas = append(append(added, left...), grid...)

	curR, prevR := wbRoster(curRes, cur), wbRoster(prevRes, prev)
	buckets := map[int64]string{}
	for _, p := range v.AllPilots {
		buckets[p.ID] = p.Bucket
	}
	var joined, departed []wbPilotDelta
	for id, name := range curR {
		if _, ok := prevR[id]; !ok {
			joined = append(joined, wbPilotDelta{ID: id, Name: name, Dir: "joined", Bucket: wbBucketTitle(buckets[id])})
		}
	}
	for id, name := range prevR {
		if _, ok := curR[id]; !ok {
			departed = append(departed, wbPilotDelta{ID: id, Name: name, Dir: "left"})
		}
	}
	byName := func(ds []wbPilotDelta) {
		slices.SortStableFunc(ds, func(a, b wbPilotDelta) int { return cmp.Compare(a.Name, b.Name) })
	}
	byName(joined)
	byName(departed)
	v.PilotDeltas = append(joined, departed...)
}
