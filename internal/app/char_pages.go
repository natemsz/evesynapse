package app

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/htmlsanitize"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Shared per-character page plumbing. The Character,
// Fittings and Killmails pages all switch characters the way Assets
// and Skills do; the helpers here keep that logic in one place.
// ---------------------------------------------------------------------------

// pickCharacter resolves the character-switcher state for a
// per-character page: the signed-in user's characters, the active
// one (an explicit ?character= the user owns wins, then the session
// character, then the first linked character), and the switcher
// links pointing at path. A nil slice with a nil error means the
// session carries no user or the user has no characters yet.
func (app *Application) pickCharacter(ctx context.Context, r *http.Request) ([]db.Character, db.Character, []module.CharLink, error) {
	userID := app.userID(ctx)
	if userID == 0 {
		// Dev-login sessions carry no user; nothing to show.
		return nil, db.Character{}, nil, nil
	}

	characters, err := app.userCharacters(ctx, userID)
	if err != nil {
		return nil, db.Character{}, nil, err
	}
	if len(characters) == 0 {
		return nil, db.Character{}, nil, nil
	}

	active := characters[0]
	pick := func(id int64) bool {
		for _, ch := range characters {
			if ch.CharacterID == id {
				active = ch
				return true
			}
		}
		return false
	}
	if want, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64); want != 0 && pick(want) {
		// An explicit pick becomes the session's acting
		// character, so the header switcher and every other
		// page agree on who is being viewed. A hover prefetch
		// renders the pick without moving the pin.
		//
		// A view pick (?view=1) is the exception: notification
		// and briefing links carry it, because following news
		// about a character shows that character's page for
		// this view only, the acting character moves only
		// when the pilot picks one in the switcher.
		if !viewPick(r) {
			app.pinSessionCharacter(ctx, active.CharacterID, active.Name)
		}
	} else if sid := sessionCharID(app.sessions, ctx); sid == 0 || !pick(sid) {
		active = characters[0]
	}

	links := make([]module.CharLink, 0, len(characters))
	for _, ch := range characters {
		links = append(links, module.CharLink{
			ID:     ch.CharacterID,
			Name:   ch.Name,
			Active: ch.CharacterID == active.CharacterID,
			Tags:   ch.Tags,
			Image:  portraitURL(ch.CharacterID, 64),
		})
	}
	return characters, active, links, nil
}

// viewPick reports whether the request views a character without
// acting as them: notification and briefing links carry ?view=1
// beside ?character=, so following news about a pilot never moves
// the session's acting character (see pickCharacter).
func viewPick(r *http.Request) bool {
	return r.URL.Query().Get("view") == "1"
}

// LocationTitle renders a station, structure, or solar-system
// location the way the character pages show it: the SDE/cache name
// when known, a "#<id>" fallback otherwise. Player
// structures show the name the worker resolved for them once it
// lands (structures.go); until then the same "#<id>" fallback.
func (app *Application) LocationTitle(ctx context.Context, id int64, locType string) string {
	if name, ok := app.esi.CachedPlaceName(ctx, id); ok {
		return name
	}
	switch locType {
	case "station":
		app.notePageWantFromContext(ctx, pageWantPlace, id)
		return fmt.Sprintf("Station #%d", id)
	case "structure":
		if name := app.ResolvedStructureTitle(ctx, id); name != "" {
			return name
		}
		// Join the background structure-name queue (when this is
		// a page render) so the name lands without a click.
		app.notePageWantFromContext(ctx, pageWantStructure, id)
		return fmt.Sprintf("Structure #%d", id)
	default:
		app.notePageWantFromContext(ctx, pageWantPlace, id)
		return fmt.Sprintf("System #%d", id)
	}
}

// ---------------------------------------------------------------------------
// Character page: live state (location/ship/online), jump fatigue,
// clones and implants for one character, all from snapshots the
// worker keeps warm. Every section degrades independently, exactly
// like the home sheet.
// ---------------------------------------------------------------------------

// characterView is what the Character page is made of: what each stored
// snapshot says about the character, a Known flag to each so that one that
// has not loaded leaves only its own part of the page out, and Overview,
// the page worked out from them (char_overview.go).
type characterView struct {
	CharacterID   int64
	CharacterName string
	Loaded        bool                 // anything has loaded
	Warming       bool                 // nothing has been read from ESI yet
	Read          map[string]string    // how long ago each snapshot was read, by its kind
	ReadAt        map[string]time.Time // raw fetched_at timestamp per snapshot kind

	Share            *module.ShareCard // the Share Pilot Card dialog
	ShareProfileHref string            // the character's public profile
	TrainedEntries   []trainedBannerEntry

	OnlineKnown bool
	Online      bool
	LastLogin   string
	LastLogout  string
	Logins      string

	LocationKnown bool
	SystemName    string
	SystemID      int64         // 0 when the static data does not know it
	SystemSec     template.HTML // its security badge
	RegionID      int64
	RegionName    string
	Docked        module.PlaceRef // the station or structure, no name in space
	ShipKnown     bool
	ShipTypeName  string
	ShipGroupName string
	ShipTypeID    int64
	ShipName      string

	FatigueKnown bool
	LastJump     string
	FatigueLeft  string // "2h 10m", "" for none
	FatigueUntil string

	ClonesKnown      bool
	Clones           []cloneCard // the one in use first
	Home             module.PlaceRef
	LastCloneJump    string
	LastCloneJumpRaw string // RFC3339

	IdentityKnown         bool
	CorpID                int64
	CorpName              string
	CorpTicker            string
	AllianceID            int64
	AllianceName          string
	Birthday              string
	SecurityStatus        string
	CharacterTitle        string
	CorpTitle             template.HTML
	AchievementScoreKnown bool
	AchievementScore      string

	WalletKnown bool
	Balance     float64

	SkillsKnown    bool
	TotalSP        int64
	UnallocatedSP  int64
	SkillLevels    map[int64]int
	SkillSP        map[int64]int64
	InfomorphLevel int // the active level of Infomorph Synchronizing
	Catalog        []skillCatalogEntry
	CatalogLoaded  bool // Catalog has every skill of the game, not only the trained ones
	Plans          []skillPlanSummary
	QueueKnown     bool
	Queue          []skillQueueRow
	AttrsKnown     bool
	Attrs          esi.Attributes

	PIKnown      bool
	PINotEnabled bool // the character was linked without the permission
	PIColonies   int
	PIExpired    int
	PISoonestIn  string // when the first running extractor stops: "in 2d 3h"

	State    overviewState
	Overview *overviewView
}

// trainedBannerEntry is a level that finished since the last visit, as the
// banner announces it.
type trainedBannerEntry struct {
	Skill     string
	SkillID   int64 // 0 when no skill has that name
	Level     string
	When      string // "finished 2h ago"
	Add       string // the level the banner offers for a plan: "IV", "" when none is left
	StageHref string
}

// handleCharacter renders the Character page for one of the
// signed-in user's characters (switchable via ?character=).
func (app *Application) handleCharacter(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)

	_, active, links, err := app.pickCharacter(ctx, r)
	if err != nil {
		logging.Errorf("character: list characters: %v", err)
		data.Error = "Could not load character data; check the server log."
		app.render(ctx, w, http.StatusOK, "character.html", data)
		return
	}
	if links == nil {
		app.render(ctx, w, http.StatusOK, "character.html", data)
		return
	}
	data.CharChars = links

	app.foresightOpened(ctx, app.userID(ctx), foresightSkillsView(active.CharacterID))
	app.applyAccountTheme(ctx, &data.ShellData)
	view := &characterView{CharacterID: active.CharacterID, CharacterName: active.Name, Read: map[string]string{}, ReadAt: map[string]time.Time{}}
	view.Share = pilotShareView(active.CharacterID, active.Name, data.ThemeScheme, data.ThemeVision)
	view.ShareProfileHref = "/pilot/?character=" + strconv.FormatInt(active.CharacterID, 10) + "&view=public"

	// The share dialog shows the public pilot sheet; queue the
	// public record while it is not ready so the sheet resolves
	// instead of serving the fallback image.
	if rec, err := app.queries.GetPilotRecord(ctx, active.CharacterID); err != nil || rec.State != pilotStateReady {
		if werr := app.wantPilot(ctx, active.CharacterID, viewedPriority(ctx)); werr != nil {
			logging.Errorf("character: note pilot want for %d: %v", active.CharacterID, werr)
		}
	}
	view.State = parseOverviewState(r)
	data.CharacterPage = view
	app.fillCharacterView(ctx, active, view)
	if syncAt := characterFrequentSyncAt(view.ReadAt); !syncAt.IsZero() {
		now := time.Now()
		data.SubTabMeta = &module.SubTabMeta{
			Dot:  cadenceCharacterSync.state(syncAt, now) == "ok",
			Text: "Last synced ",
			At:   syncAt,
			Age:  ageText(now, syncAt),
		}
	}

	app.render(ctx, w, http.StatusOK, "character.html", data)
}

// fillCharacterView loads every section of the page from the stored
// snapshots. One that has none stays out; the rest render.
func (app *Application) fillCharacterView(ctx context.Context, ch db.Character, view *characterView) {
	userID := app.userID(ctx)
	app.fillCharacterStatus(ctx, view)
	app.fillCharacterLocation(ctx, view)
	app.fillCharacterShip(ctx, view)
	app.fillCharacterFatigue(ctx, view)
	app.fillCharacterClones(ctx, view, userID)
	app.fillCharacterIdentity(ctx, view)
	view.WalletKnown = app.characterSnapshot(ctx, view, esi.SnapWallet, &view.Balance)
	view.AttrsKnown = app.characterSnapshot(ctx, view, esi.SnapAttributes, &view.Attrs)
	app.fillCharacterSkills(ctx, view, userID)
	app.fillCharacterQueue(ctx, view)
	app.fillCharacterTrained(ctx, ch, view, userID)
	app.fillCharacterPI(ctx, ch, view)
	app.fillOverview(ctx, view)
	app.fillCharacterLoaded(ctx, view)
}

// characterSnapshot reads one of the character's snapshots into out and
// notes how old it is. False means there is none to show.
func (app *Application) characterSnapshot(ctx context.Context, view *characterView, kind string, out any) bool {
	at, ok := app.loadSnapshotAt(ctx, view.CharacterID, kind, out)
	if ok {
		view.Read[kind] = ageText(time.Now(), at)
		if view.ReadAt != nil {
			view.ReadAt[kind] = at
		}
	}
	return ok
}

// characterFrequentKinds are the character snapshots ESI refreshes on
// a short window (5s to 2m), used for the subnav's "Last synced"
// readout so long-window snapshots like profile (24h) or fatigue (5m)
// never skew it.
var characterFrequentKinds = []string{
	esi.SnapLocation,
	esi.SnapShip,
	esi.SnapOnline,
	esi.SnapWallet,
	esi.SnapSkillqueue,
	esi.SnapSkills,
}

func characterFrequentSyncAt(readAt map[string]time.Time) time.Time {
	var latest time.Time
	for _, kind := range characterFrequentKinds {
		if at, ok := readAt[kind]; ok && at.After(latest) {
			latest = at
		}
	}
	return latest
}

// fillCharacterStatus: online state and login history.
func (app *Application) fillCharacterStatus(ctx context.Context, view *characterView) {
	var online esi.Online
	if app.characterSnapshot(ctx, view, esi.SnapOnline, &online) {
		view.OnlineKnown = true
		view.Online = online.Online
		view.LastLogin = humanize.MomentOf(online.LastLogin)
		view.LastLogout = humanize.MomentOf(online.LastLogout)
		view.Logins = esi.FormatInt(online.Logins)
	}
}

// fillCharacterLocation: the system the character is in and where they are
// docked.
func (app *Application) fillCharacterLocation(ctx context.Context, view *characterView) {
	var loc esi.Location
	if !app.characterSnapshot(ctx, view, esi.SnapLocation, &loc) {
		return
	}
	view.LocationKnown = true
	view.SystemName = app.LocationTitle(ctx, loc.SolarSystemID, "solar_system")
	if sys, err := app.queries.GetSDESystem(ctx, loc.SolarSystemID); err == nil {
		view.SystemID, view.SystemSec, view.RegionID = loc.SolarSystemID, secStatus(sys.Security), sys.RegionID
		if region, err := app.queries.GetSDERegion(ctx, sys.RegionID); err == nil {
			view.RegionName = region.Name
		}
	}
	if id := cmp.Or(loc.StationID, loc.StructureID); id > 0 {
		kind := "structure"
		if loc.StationID > 0 {
			kind = "station"
		}
		view.Docked = app.LinkPlace(ctx, id, app.LocationTitle(ctx, id, kind))
		view.Docked.Name = placeInSystem(view.Docked.Name, view.SystemName)
	}
}

// fillCharacterShip: the ship being flown.
func (app *Application) fillCharacterShip(ctx context.Context, view *characterView) {
	var ship esi.Ship
	if app.characterSnapshot(ctx, view, esi.SnapShip, &ship) {
		view.ShipKnown = true
		view.ShipTypeID = ship.ShipTypeID
		view.ShipTypeName = app.typeNameOrID(ctx, ship.ShipTypeID)
		if ship.ShipName != view.ShipTypeName {
			view.ShipName = ship.ShipName
		}
		if g, err := app.queries.ListTypeGroupNames(ctx, []int64{ship.ShipTypeID}); err == nil && len(g) > 0 {
			view.ShipGroupName = g[0].Name
		}
	}
}

// fillCharacterFatigue: jump fatigue and when it clears.
func (app *Application) fillCharacterFatigue(ctx context.Context, view *characterView) {
	var fatigue esi.Fatigue
	if !app.characterSnapshot(ctx, view, esi.SnapFatigue, &fatigue) {
		return
	}
	view.FatigueKnown = true
	view.LastJump = humanize.MomentOf(fatigue.LastJumpDate)
	if until, ok := module.ParseRFC3339(fatigue.JumpFatigueExpireDate); ok && time.Until(until) > 0 {
		view.FatigueLeft, view.FatigueUntil = humanize.Duration(time.Until(until)), humanize.Moment(until)
	}
}

// fillCharacterIdentity: birthday, security status, titles and corporation.
// The names come from the records the worker keeps, with the ID in their
// place until those arrive.
func (app *Application) fillCharacterIdentity(ctx context.Context, view *characterView) {
	var profile esi.Character
	if !app.characterSnapshot(ctx, view, esi.SnapProfile, &profile) {
		return
	}
	view.IdentityKnown = true
	if len(profile.Birthday) >= 10 {
		view.Birthday = profile.Birthday[:10]
	}
	view.SecurityStatus = fmt.Sprintf("%.2f", profile.SecurityStatus)
	view.CorpTitle = htmlsanitize.Title(profile.Title)
	if titleID := strings.ToLower(strings.TrimSpace(profile.CharacterTitleID)); titleID != "" {
		if name, err := app.queries.GetSDECharacterTitle(ctx, titleID); err == nil {
			view.CharacterTitle = strings.TrimSpace(name)
		}
	}
	if profile.AchievementScore != nil {
		view.AchievementScoreKnown = true
		view.AchievementScore = esi.FormatInt(*profile.AchievementScore)
	}
	view.CorpID = profile.CorporationID
	if view.CorpID == 0 {
		if mapping, err := app.queries.GetCharacterCorporation(ctx, view.CharacterID); err == nil {
			view.CorpID = mapping.CorporationID
		}
	}
	if view.CorpID > 0 {
		view.CorpName = fmt.Sprintf("Corporation #%d", view.CorpID)
		var info esi.Corporation
		if app.LoadSnapshot(ctx, view.CharacterID, esi.SnapCorpInfo, &info) && info.Name != "" {
			view.CorpName, view.CorpTicker = info.Name, info.Ticker
		}
	}
	if profile.AllianceID > 0 {
		if name, ok := app.resolvedAllianceName(ctx, profile.AllianceID); ok {
			view.AllianceID, view.AllianceName = profile.AllianceID, name
		}
	}
}

// trainedBannerWindow is how long a skill notification that was
// just marked read still counts as news on the sheet. Following
// the notification's link marks its kind read during the redirect,
// so the arrival itself would fall outside an unread-only rule.
const trainedBannerWindow = 10 * time.Minute

// recentTrainedNotes lists one pilot's current trained-skill
// notifications, oldest first: the banner's entries and the
// dismissal's keys both derive from these.
func (app *Application) recentTrainedNotes(ctx context.Context, userID, charID int64) ([]db.Notification, error) {
	rows, err := app.queries.ListRecentSkillNotifications(ctx, db.ListRecentSkillNotificationsParams{
		UserID: userID, CharacterID: charID, Kind: notifySkill,
		ReadSince: sql.NullTime{Time: time.Now().UTC().Add(-trainedBannerWindow), Valid: true}, RowLimit: 10,
	})
	if err != nil {
		return nil, err
	}
	// Rows arrive newest first; the banner reads in the order the
	// skills finished, so walk them backwards.
	notes := make([]db.Notification, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		notes = append(notes, rows[i])
	}
	return notes, nil
}

// fillCharacterTrained: the "trained since your last visit"
// banner. Its rows are the notification store's skill events for
// this pilot: unread ones, plus ones read within the window (the
// click-through that brought the visitor here just marked them).
// The queue view leaves finished entries out on purpose; this is
// where they are announced.
func (app *Application) fillCharacterTrained(ctx context.Context, ch db.Character, view *characterView, userID int64) {
	notes, err := app.recentTrainedNotes(ctx, userID, ch.CharacterID)
	if err != nil {
		logging.Errorf("character: trained banner for %d: %v", ch.CharacterID, err)
		return
	}
	titles := make([]string, 0, len(notes))
	for _, n := range notes {
		titles = append(titles, n.Title)
	}
	// A dismissal hides only the entries it covered: skip the
	// dismissed titles, and prune dismissal keys whose
	// notifications are no longer recent. Later finishes still
	// announce, and the click-through window above is untouched.
	dismissed := map[string]bool{}
	if keys, err := app.queries.ListTrainedBannerDismissals(ctx, db.ListTrainedBannerDismissalsParams{
		UserID: userID, CharacterID: ch.CharacterID,
	}); err != nil {
		logging.Errorf("character: trained banner dismissals for %d: %v", ch.CharacterID, err)
	} else if len(keys) > 0 {
		present := map[string]bool{}
		for _, title := range titles {
			present[title] = true
		}
		for _, key := range keys {
			if !present[key] {
				if derr := app.queries.DeleteTrainedBannerDismissal(ctx, db.DeleteTrainedBannerDismissalParams{
					UserID: userID, CharacterID: ch.CharacterID, EntryKey: key,
				}); derr != nil {
					logging.Errorf("character: trained banner prune for %d: %v", ch.CharacterID, derr)
				}
				continue
			}
			dismissed[key] = true
		}
	}
	// The same finish announced twice (re-announced after ageing
	// out) shows once.
	seen := map[string]bool{}
	now := time.Now()
	for _, n := range notes {
		if dismissed[n.Title] {
			continue
		}
		entry, ok := trainedEntry(ch.Name, n.Title)
		if !ok || seen[entry] {
			continue
		}
		seen[entry] = true
		// Skill name and level split back out of "<skill> <level>", the
		// finish time from the notification's own clock, and the type ID
		// from the catalog for the quick-add.
		be := trainedBannerEntry{When: "finished " + agoLabel(now.Sub(n.CreatedAt))}
		if j := strings.LastIndexByte(entry, ' '); j > 0 {
			be.Skill = entry[:j]
			be.Level = entry[j+1:]
		}
		for _, cat := range view.Catalog {
			if cat.Name == be.Skill {
				be.SkillID = cat.TypeID
				break
			}
		}
		view.TrainedEntries = append(view.TrainedEntries, be)
	}
}

// agoLabel renders how long ago a finish landed, the banner's
// "(finished 2h ago)" phrasing: "just now" inside a minute.
func agoLabel(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return humanize.Duration(d) + " ago"
}

// romanLevelNum reads a roman skill level (I..V) back to its
// number; 0 for anything else.
func romanLevelNum(s string) int {
	switch s {
	case "I":
		return 1
	case "II":
		return 2
	case "III":
		return 3
	case "IV":
		return 4
	case "V":
		return 5
	}
	return 0
}

// trainedEntry reads one skill notification's title, in the
// producer's pinned format "<char> finished training <skill>
// <level>" (notifySkillEvents), and returns the banner's
// "<skill> <level>". Anything else is not a skill event's title.
func trainedEntry(charName, title string) (string, bool) {
	rest, ok := strings.CutPrefix(title, charName+" finished training ")
	if !ok {
		return "", false
	}
	// The remainder is "<skill> <level>": the skill may contain
	// spaces, the level never does.
	i := strings.LastIndexByte(rest, ' ')
	if i <= 0 || i == len(rest)-1 {
		return "", false
	}
	switch rest[i+1:] {
	case "I", "II", "III", "IV", "V":
		return rest, true
	}
	return "", false
}

// fillCharacterPI: the colony count and what their extractors are up to.
func (app *Application) fillCharacterPI(ctx context.Context, ch db.Character, view *characterView) {
	pi := app.characterPISummary(ctx, ch)
	view.PIKnown, view.PINotEnabled = pi.Known, pi.NotEnabled
	view.PIColonies, view.PIExpired = pi.Colonies, pi.Expired
	if left := time.Until(pi.Soonest); pi.SoonestOK && left > 0 {
		view.PISoonestIn = "in " + humanize.Duration(left)
	}
}

// fillCharacterLoaded: whether there is anything to show and, when there is
// not, whether that is because nothing has been read from ESI yet.
func (app *Application) fillCharacterLoaded(ctx context.Context, view *characterView) {
	view.Loaded = len(view.Read) > 0 || view.PIKnown || view.PINotEnabled
	if view.Loaded {
		return
	}
	stored, err := app.queries.ListSnapshotMetaByCharacter(ctx, view.CharacterID)
	if err != nil {
		return
	}
	sections := []string{esi.SnapLocation, esi.SnapShip, esi.SnapOnline, esi.SnapClones, esi.SnapImplants,
		esi.SnapFatigue, esi.SnapProfile, esi.SnapWallet, esi.SnapSkills, esi.SnapSkillqueue}
	view.Warming = !slices.ContainsFunc(stored, func(snap db.ListSnapshotMetaByCharacterRow) bool { return slices.Contains(sections, snap.Kind) })
}

// typeNameOrID resolves one type ID from the local caches, falling
// back to the "Type #<id>" placeholder.
func (app *Application) typeNameOrID(ctx context.Context, id int64) string {
	if name := app.esi.CachedTypeName(ctx, id); name != "" {
		return name
	}
	// A type the SDE lacks can still be named by its ESI type
	// payload; on a page that becomes a current-page want.
	app.notePageWantFromContext(ctx, pageWantTypeDescription, id)
	return fmt.Sprintf("Type #%d", id)
}
