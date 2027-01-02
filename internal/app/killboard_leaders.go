package app

// The killboard's leaderboards (/intel/kills/top/). The worker ranks
// each period's kills into kill_leaders: pilots,
// corporations and alliances by kills and by ISK destroyed, hulls
// destroyed and hulls used, systems, regions and the biggest single
// kills, for New Eden, each region and system, each hull (who flies
// it), and each alliance's and corporation's own members. The page
// reads the stored ranks only: an overview of every board's top five,
// or one board in full.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
)

// killLeaderPeriod is one ranked window and how often it is ranked.
// Days is how many EVE days of totals it adds up, today included; 0
// ranks the rolling last 24 hours. All adds everything before those days,
// which needs the archive's figures (kill_history).
type killLeaderPeriod struct {
	Key   string
	Label string
	Text  string // in a sentence
	Days  int
	Every time.Duration
	All   bool
}

var killLeaderPeriods = []killLeaderPeriod{
	{"day", "Last 24 hours", "the last 24 hours", 0, 10 * time.Minute, false},
	{"week", "Last 7 days", "the last 7 days", 7, time.Hour, false},
	{"month", "Last 30 days", "the last 30 days", 30, 6 * time.Hour, false},
	{"all", "All time", "all time", 30, 24 * time.Hour, true},
}

// ranks reports whether the period ranks a (board, scope) pair. What came
// before the kept days has no single kills, and no systems' or hulls' own
// boards.
func (p killLeaderPeriod) ranks(board, scope int16) bool {
	return !p.All || board != killLeadersBoardCodes["kill"] && scope != 2 && scope != 3
}

// killPaddingValue is the loss under which a kill is padding for the
// leaderboards: an empty capsule, rookie ship, shuttle or bare hull,
// nothing fitted or plugged in.
const killPaddingValue = 1e6

const (
	// killLeadersLate is how long after a day ends it is totalled
	// once more, for the killmails that arrive late.
	killLeadersLate = 6 * time.Hour
	// killLeadersTodayFresh is how old today's totals may be when a
	// 7 or 30 day rank adds them up.
	killLeadersTodayFresh = 10 * time.Minute
)

// killLeadersMu keeps one ranking run at a time: the working set is
// one pair of tables.
var killLeadersMu sync.Mutex

// killLeadersRolling is where the rolling last 24 hours' totals sit:
// a day no kill is from.
var killLeadersRolling = time.Unix(0, 0).UTC()

// killLeadersBefore is where the totals of everything before the kept days
// sit: the archive's, and each day since as it leaves (RollKillLeadersDays).
var killLeadersBefore = killLeadersRolling.AddDate(0, 0, 1)

type killLeadersRetryState struct {
	next  time.Time
	delay time.Duration
}

// killLeadersRetry is a failed rank's next retry and its delay, by
// period key. refreshKillLeaders holds killLeadersMu while it reads
// and writes this map, so no separate lock is needed. A failing
// period backs off instead of retrying on every pass, so it cannot
// block the day totals behind it.
var killLeadersRetry = map[string]killLeadersRetryState{}

// killLeadersBlocked reports whether a period's rank is in backoff.
func killLeadersBlocked(key string, now time.Time) bool {
	if s, ok := killLeadersRetry[key]; ok {
		return now.Before(s.next)
	}
	return false
}

// killLeadersFail records a rank failure: the next retry is the
// current delay from now, and the delay doubles, capped at the
// period's own interval or six hours.
func killLeadersFail(key string, every time.Duration, now time.Time) {
	s := killLeadersRetry[key]
	if s.delay == 0 {
		s.delay = 5 * time.Minute
	}
	s.next = now.Add(s.delay)
	s.delay = min(s.delay*2, every, 6*time.Hour)
	killLeadersRetry[key] = s
}

// killLeadersOK clears a period's backoff after a good rank.
func killLeadersOK(key string) {
	delete(killLeadersRetry, key)
}

// killLeadersBoardCodes are the boards' codes in kill_leaders_totals.
var killLeadersBoardCodes = map[string]int16{
	"character": 1, "corporation": 2, "alliance": 3, "ship_lost": 4, "ship_used": 5, "system": 6, "region": 7, "kill": 8,
}

func killLeadersDayKey(day time.Time) string { return day.Format("2006-01-02") }

// refreshKillLeaders does one unit of the ranking per killboard pass,
// the most urgent first: the 24 hours when due, then the longer periods
// when due, then a finished day that has no totals (newest first) or is
// due its late totalling. A longer period waits until every day it adds
// up has totals, so it never ranks a partial window.
func (app *Application) refreshKillLeaders(ctx context.Context) {
	if !killLeadersMu.TryLock() {
		return
	}
	defer killLeadersMu.Unlock()
	states, err := app.queries.ListKillLeadersState(ctx)
	if err != nil {
		logging.Errorf("killboard leaders: state: %v", err)
		return
	}
	ranked := map[string]time.Time{}
	for _, s := range states {
		ranked[s.Period] = s.ComputedAt
	}
	rows, err := app.queries.ListKillLeadersDays(ctx)
	if err != nil {
		logging.Errorf("killboard leaders: days: %v", err)
		return
	}
	totalled := map[string]time.Time{}
	for _, d := range rows {
		totalled[killLeadersDayKey(d.Day)] = d.ComputedAt
	}
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	due := func(p killLeaderPeriod) bool {
		last, ok := ranked[p.Key]
		return !ok || now.Sub(last) >= p.Every
	}
	logRun := func(what string, start time.Time, n int64) {
		logging.Infof("killboard leaders: %s (%d kills) in %s", what, n, time.Since(start).Round(time.Millisecond))
	}

	// The 24 hours: totalled straight from the kills, then ranked.
	if p := killLeaderPeriods[0]; due(p) && !killLeadersBlocked(p.Key, now) {
		start := time.Now()
		n, err := app.totalKillLeaders(ctx, killLeadersRolling, now.Add(-24*time.Hour), now)
		if err == nil {
			err = app.rankKillLeaders(ctx, p, []time.Time{killLeadersRolling}, now.Add(-24*time.Hour), now, n)
		}
		if err != nil {
			killLeadersFail(p.Key, p.Every, now)
			logging.Errorf("killboard leaders: rank %s: %v", p.Key, err)
			return
		}
		killLeadersOK(p.Key)
		logRun("ranked "+p.Text, start, n)
		return
	}

	longest := killLeaderPeriods[len(killLeaderPeriods)-1].Days
	through, err := app.queries.GetKillHistoryThrough(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("killboard leaders: history: %v", err)
		return
	}

	// The longer periods: today's totals refreshed, then the days
	// added up.
	for _, p := range killLeaderPeriods[1:] {
		if !due(p) || killLeadersBlocked(p.Key, now) || p.All && through.IsZero() {
			continue
		}
		days := make([]time.Time, 0, p.Days+1)
		complete := true
		for d := 0; d < p.Days; d++ {
			day := today.AddDate(0, 0, -d)
			if p.All && !day.After(through) {
				break
			}
			if _, ok := totalled[killLeadersDayKey(day)]; !ok && d > 0 {
				complete = false
			}
			days = append(days, day)
		}
		if p.All {
			days = append(days, killLeadersBefore)
		}
		if !complete {
			continue
		}
		start := time.Now()
		if last, ok := totalled[killLeadersDayKey(today)]; !ok || now.Sub(last) >= killLeadersTodayFresh {
			if _, err := app.totalKillLeaders(ctx, today, today, now); err != nil {
				killLeadersFail(p.Key, p.Every, now)
				logging.Errorf("killboard leaders: total %s: %v", killLeadersDayKey(today), err)
				return
			}
		}
		// A day past the longest period joins the all-time totals first, so
		// no ranking finds it in neither.
		if err := app.queries.RollKillLeadersDays(ctx, today.AddDate(0, 0, 1-longest)); err != nil {
			killLeadersFail(p.Key, p.Every, now)
			logging.Errorf("killboard leaders: old days: %v", err)
			return
		}
		if err := app.rankKillLeaders(ctx, p, days, days[len(days)-1], now, 0); err != nil {
			killLeadersFail(p.Key, p.Every, now)
			logging.Errorf("killboard leaders: rank %s: %v", p.Key, err)
			return
		}
		killLeadersOK(p.Key)
		logRun("ranked "+p.Text, start, 0)
		return
	}

	// A finished day without totals, or due its late totalling.
	for d := 1; d < longest; d++ {
		day := today.AddDate(0, 0, -d)
		end := day.Add(24 * time.Hour)
		b := killLeadersDayKey(day)
		last, ok := totalled[b]
		if ok && (!last.Before(end.Add(killLeadersLate)) || now.Before(end.Add(killLeadersLate))) {
			continue
		}
		start := time.Now()
		n, err := app.totalKillLeaders(ctx, day, day, end)
		if err != nil {
			logging.Errorf("killboard leaders: total %s: %v", b, err)
			return
		}
		logRun("totalled "+b, start, n)
		return
	}
}

// totalKillLeaders fills the working set with the kills of [since,
// until) and replaces one day's totals with theirs, in one
// transaction.
func (app *Application) totalKillLeaders(ctx context.Context, day, since, until time.Time) (int64, error) {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL work_mem = '128MB'"); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '120s'"); err != nil {
		return 0, err
	}
	q := db.New(tx)
	if err := q.ClearKillLeadersStage(ctx); err != nil {
		return 0, err
	}
	n, err := q.FillKillLeadersWin(ctx, db.FillKillLeadersWinParams{Since: since, Until: until, PaddingValue: killPaddingValue})
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, "ANALYZE kill_leaders_win"); err != nil {
		return 0, err
	}
	if err := q.FillKillLeadersAtt(ctx); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, "ANALYZE kill_leaders_att"); err != nil {
		return 0, err
	}
	for _, board := range []string{"character", "corporation", "alliance"} {
		if err := q.InsertKillLeadersTotalsEntity(ctx, db.InsertKillLeadersTotalsEntityParams{Day: day, Board: killLeadersBoardCodes[board]}); err != nil {
			return 0, fmt.Errorf("%s: %w", board, err)
		}
	}
	for _, board := range []string{"ship_lost", "system", "region"} {
		if err := q.InsertKillLeadersTotalsPlace(ctx, db.InsertKillLeadersTotalsPlaceParams{Day: day, Board: killLeadersBoardCodes[board]}); err != nil {
			return 0, fmt.Errorf("%s: %w", board, err)
		}
	}
	if err := q.InsertKillLeadersTotalsKills(ctx, day); err != nil {
		return 0, fmt.Errorf("kill: %w", err)
	}
	if err := q.InsertKillLeadersTotalsShipsUsed(ctx, day); err != nil {
		return 0, fmt.Errorf("ship_used: %w", err)
	}
	// The day's totals were staged; merge them so unchanged totals
	// are not written again.
	if err := q.MergeKillLeadersTotalsDay(ctx, day); err != nil {
		return 0, fmt.Errorf("merge: %w", err)
	}
	if err := q.ClearKillLeadersStage(ctx); err != nil {
		return 0, err
	}
	if err := q.UpsertKillLeadersDay(ctx, db.UpsertKillLeadersDayParams{Day: day, ComputedAt: time.Now().UTC()}); err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// killLeaderRankPairs are the (board, scope) pairs that have totals,
// as the totals queries write them: every board in New Eden, then
// the scopes each board reaches. A rank writes one pair per
// statement so its sums and sorts stay small enough for memory.
var killLeaderRankPairs = [][2]int16{
	{1, 0}, {1, 1}, {1, 2}, {1, 3}, {1, 4}, {1, 5},
	{2, 0}, {2, 1}, {2, 2}, {2, 3}, {2, 4},
	{3, 0}, {3, 1}, {3, 2}, {3, 3},
	{4, 0}, {4, 1}, {4, 2},
	{5, 0}, {5, 1},
	{6, 0}, {6, 1},
	{7, 0},
	{8, 0}, {8, 1}, {8, 2},
}

// rankKillLeaders replaces a period's ranks with its days added up, in one
// transaction: a page reads the old ranks until the new ones land.
func (app *Application) rankKillLeaders(ctx context.Context, p killLeaderPeriod, days []time.Time, since, now time.Time, kills int64) error {
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL work_mem = '128MB'"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '120s'"); err != nil {
		return err
	}
	q := db.New(tx)
	if err := q.ClearKillLeadersRankStage(ctx); err != nil {
		return err
	}
	for _, pair := range killLeaderRankPairs {
		if !p.ranks(pair[0], pair[1]) {
			continue
		}
		if err := q.RankKillLeaders(ctx, db.RankKillLeadersParams{Period: p.Key, Days: days, Board: pair[0], Scope: pair[1]}); err != nil {
			return err
		}
	}
	// The period's ranks were staged; merge them so unchanged rows are
	// not written again.
	if err := q.MergeKillLeadersPeriod(ctx, p.Key); err != nil {
		return err
	}
	if err := q.ClearKillLeadersRankStage(ctx); err != nil {
		return err
	}
	if err := q.UpsertKillLeadersState(ctx, db.UpsertKillLeadersStateParams{Period: p.Key, Since: since, ComputedAt: now, Kills: kills}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// killLeaderBoardDef is one board: what it ranks and how it reads.
type killLeaderBoardDef struct {
	Key   string
	Title string
	Count string // the count column's word
	ISK   string // the ISK column's word
}

var killLeaderBoardDefs = map[string]killLeaderBoardDef{
	"character":   {"character", "Pilots", "kills", "ISK destroyed"},
	"corporation": {"corporation", "Corporations", "kills", "ISK destroyed"},
	"alliance":    {"alliance", "Alliances", "kills", "ISK destroyed"},
	"ship_lost":   {"ship_lost", "Ships destroyed", "lost", "ISK lost"},
	"ship_used":   {"ship_used", "Ships used", "kills", "ISK destroyed"},
	"system":      {"system", "Systems", "kills", "ISK destroyed"},
	"region":      {"region", "Regions", "kills", "ISK destroyed"},
	"kill":        {"kill", "Biggest kills", "", "value"},
}

// killLeaderBoards lists a scope's boards in page order.
func killLeaderBoards(kind string) []string {
	switch kind {
	case "":
		return []string{"alliance", "corporation", "character", "ship_lost", "ship_used", "system", "region", "kill"}
	case "region":
		return []string{"alliance", "corporation", "character", "ship_lost", "ship_used", "system", "kill"}
	case "system":
		return []string{"alliance", "corporation", "character", "ship_lost", "kill"}
	case "ship":
		return []string{"alliance", "corporation", "character"}
	case "alliance":
		return []string{"corporation", "character"}
	case "corporation":
		return []string{"character"}
	case "character":
		return []string{"ship_used", "ship_lost", "system", "corporation", "alliance", "kill"}
	}
	return nil
}

// killLeaderCut is how deep a scope's boards go, as the worker cut
// them (queries_killleaders.sql).
func killLeaderCut(kind string) int32 {
	switch kind {
	case "":
		return 50
	case "system":
		return 5
	}
	return 10
}

const killLeaderOverviewRows = 5

type killLeaderRow struct {
	Rank    int
	ID      int64
	Name    string
	Img     string // the icon or logo URL, "" for places
	Href    string // the killboard feed this row opens
	TopHref string // this row's own leaderboard, "" when it has none
	TopName string
	Sub     string // a second line: a kill's victim, a system's region
	SecText string
	SecTier int
	HasSec  bool
	Count   int64
	Solo    int64
	ISK     string
}

type killLeaderBoard struct {
	Key   string
	Title string
	Note  string
	Count string
	ISK   string
	Rows  []killLeaderRow
	Href  string // the board in full, "" when the overview shows it all
}

type killLeadersView struct {
	Period       string
	PeriodText   string
	ByISK        bool
	Periods      []module.NavLink
	Ranks        []module.NavLink
	ScopeKind    string
	ScopeID      int64
	ScopeName    string
	ScopeLabel   string
	ScopeHref    string // the scope's killboard feed or profile
	ClearHref    string
	RegionPicker module.RegionPicker
	ShowRegion   bool
	Hidden       module.Options
	Board        string           // one board in full, "" for the overview
	OverHref     string           // back to the overview
	Standings    *killLeaderBoard // pilot's own ranks on the global/org/place boards
	Boards       []killLeaderBoard
	Updated      string
	UpdatedAt    time.Time
	Warming      bool
}

// killLeadersHref builds a leaderboard URL.
func killLeadersHref(period string, byISK bool, kind string, id int64, board string) string {
	u := url.Values{}
	if kind != "" {
		u.Set(kind, strconv.FormatInt(id, 10))
	}
	if period != "" && period != "week" {
		u.Set("period", period)
	}
	if byISK {
		u.Set("rank", "isk")
	}
	if board != "" {
		u.Set("board", board)
	}
	if len(u) == 0 {
		return "/intel/kills/top/"
	}
	return "/intel/kills/top/?" + encodeKillQuery(u, kind)
}

func (app *Application) handleKillLeaders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx)
	qs := r.URL.Query()
	v := &killLeadersView{ByISK: qs.Get("rank") == "isk"}
	for _, s := range []string{"region", "system", "ship", "alliance", "corporation", "character"} {
		if n, err := strconv.ParseInt(qs.Get(s), 10, 64); err == nil && n > 0 {
			v.ScopeKind, v.ScopeID = s, n
			break
		}
	}
	ranked := map[string]time.Time{}
	states, err := app.queries.ListKillLeadersState(ctx)
	if err != nil {
		logging.Errorf("killboard leaders: state: %v", err)
	}
	for _, s := range states {
		ranked[s.Period] = s.ComputedAt
	}
	var periods []killLeaderPeriod
	for _, p := range killLeaderPeriods {
		if !p.All || v.ScopeKind == "character" || (!ranked[p.Key].IsZero() && v.ScopeKind != "system" && v.ScopeKind != "ship") {
			periods = append(periods, p)
		}
	}
	period := periods[1]
	for _, p := range periods {
		if qs.Get("period") == p.Key {
			period = p
		}
	}
	v.Period, v.PeriodText = period.Key, period.Text
	// The form's empty region means New Eden: answer with the short
	// URL, as the killboard does.
	if qs.Has("region") && (qs.Get("region") == "" || qs.Get("region") == "0") {
		http.Redirect(w, r, killLeadersHref(v.Period, v.ByISK, "", 0, qs.Get("board")), http.StatusFound)
		return
	}
	boards := killLeaderBoards(v.ScopeKind)
	if v.ScopeKind != "character" {
		boards = slices.DeleteFunc(boards, func(b string) bool { return b == "kill" && period.All })
	}
	for _, b := range boards {
		if qs.Get("board") == b {
			v.Board = b
		}
	}
	names := app.newKillNames(ctx)
	for _, p := range periods {
		v.Periods = append(v.Periods, module.NavLink{Label: p.Label, Href: killLeadersHref(p.Key, v.ByISK, v.ScopeKind, v.ScopeID, v.Board), Active: p.Key == v.Period})
	}
	v.Ranks = []module.NavLink{
		{Label: "By kills", Href: killLeadersHref(v.Period, false, v.ScopeKind, v.ScopeID, v.Board), Active: !v.ByISK},
		{Label: "By ISK", Href: killLeadersHref(v.Period, true, v.ScopeKind, v.ScopeID, v.Board), Active: v.ByISK},
	}
	if v.ScopeKind != "" {
		v.ScopeName = names.scopeName(v.ScopeKind, v.ScopeID)
		v.ScopeLabel = map[string]string{"region": "Region", "system": "System", "ship": "Flying", "alliance": "Members of", "corporation": "Members of", "character": "Pilot"}[v.ScopeKind]
		v.ScopeHref = "/intel/kills/?" + v.ScopeKind + "=" + strconv.FormatInt(v.ScopeID, 10)
		if v.ScopeKind == "character" {
			if app.isOwnCharacter(ctx, v.ScopeID) {
				v.ScopeHref = "/character/?character=" + strconv.FormatInt(v.ScopeID, 10)
			} else {
				v.ScopeHref = "/pilot/?character=" + strconv.FormatInt(v.ScopeID, 10)
			}
		}
		v.ClearHref = killLeadersHref(v.Period, v.ByISK, "", 0, "")
	}
	v.ShowRegion = v.ScopeKind == "" || v.ScopeKind == "region"
	if v.ShowRegion {
		sel := ""
		if v.ScopeKind == "region" {
			sel = strconv.FormatInt(v.ScopeID, 10)
		}
		var regions module.Options
		for _, o := range app.killSDE(ctx).regions {
			o.Selected = o.Value == sel
			regions = append(regions, o)
		}
		v.RegionPicker = killOptRegionPicker(regions, "All of New Eden")
		if v.Period != "week" {
			v.Hidden = append(v.Hidden, module.Option{Value: "period", Label: v.Period})
		}
		if v.ByISK {
			v.Hidden = append(v.Hidden, module.Option{Value: "rank", Label: "isk"})
		}
		if v.Board != "" && v.Board != "region" {
			v.Hidden = append(v.Hidden, module.Option{Value: "board", Label: v.Board})
		}
	}
	if v.Board != "" {
		v.OverHref = killLeadersHref(v.Period, v.ByISK, v.ScopeKind, v.ScopeID, "")
	}

	if at := ranked[v.Period]; !at.IsZero() {
		v.Updated = agoText(time.Since(at))
		v.UpdatedAt = at
	} else if v.ScopeKind != "character" {
		v.Warming = true
	}

	cut := killLeaderCut(v.ScopeKind)
	show := boards
	rows := int32(killLeaderOverviewRows)
	if v.Board != "" {
		show, rows = []string{v.Board}, cut
	}
	if v.ScopeKind == "character" {
		app.fillPilotLeaderBoards(ctx, names, v, period, show, rows, cut, !ranked[v.Period].IsZero())
	} else if !v.Warming {
		for _, key := range show {
			v.Boards = append(v.Boards, app.killLeaderBoard(ctx, names, v, key, rows, cut))
		}
	}

	data.KillLeaders = v
	if !v.Warming && v.ScopeKind != "character" && !v.UpdatedAt.IsZero() {
		data.SubTabMeta = &module.SubTabMeta{
			Dot:  time.Since(v.UpdatedAt) <= 2*period.Every+15*time.Minute,
			Text: "Updated ",
			At:   v.UpdatedAt,
			Age:  v.Updated,
		}
	}
	title := "Killboard leaderboards"
	if v.ScopeName != "" {
		title = v.ScopeName + " · " + title
	}
	data.HeadMeta = app.HeadMeta(module.PageMeta{Title: title,
		Description:   "Top pilots, corporations, alliances, ships, systems and kills across New Eden over the last day, week and month, ranked by EveSynapse from every public killmail.",
		CanonicalPath: "/intel/kills/top/"})
	app.kickNameResolve()
	app.render(ctx, w, http.StatusOK, "killboard_top.html", data)
}

// killLeaderBoard reads one stored board and dresses its rows.
func (app *Application) killLeaderBoard(ctx context.Context, names *killNames, v *killLeadersView, key string, rows, cut int32) killLeaderBoard {
	def := killLeaderBoardDefs[key]
	b := killLeaderBoard{Key: key, Title: def.Title, Count: def.Count, ISK: def.ISK}
	if v.ScopeKind == "ship" {
		b.Note = "Kills where they flew a " + v.ScopeName
	}
	if v.Board == "" && cut > rows {
		b.Href = killLeadersHref(v.Period, v.ByISK, v.ScopeKind, v.ScopeID, key)
	}
	list, err := app.queries.ListKillLeaders(ctx, db.ListKillLeadersParams{
		Period: v.Period, ScopeKind: v.ScopeKind, ScopeID: v.ScopeID, Board: key, ByIsk: v.ByISK || key == "kill", MaxRows: rows,
	})
	if err != nil {
		logging.Errorf("killboard leaders: %s: %v", key, err)
		return b
	}
	var kills map[int64]db.Kill
	if key == "kill" && len(list) > 0 {
		ids := make([]int64, len(list))
		for i, r := range list {
			ids[i] = r.EntityID
		}
		kills = map[int64]db.Kill{}
		if ks, err := app.queries.ListPublicKillsByID(ctx, ids); err == nil {
			for _, k := range ks {
				kills[k.KillmailID] = k
			}
		}
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	for i, r := range list {
		row := killLeaderRow{Rank: i + 1, ID: r.EntityID, Count: r.Kills, Solo: r.Solo, ISK: humanize.ISKCompact(r.Isk)}
		switch key {
		case "character":
			row.Name = names.character(r.EntityID)
			row.Img = portraitURL(r.EntityID, 64)
			row.Href = "/intel/kills/?character=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "character", r.EntityID, "")
		case "corporation":
			row.Name = names.corp(r.EntityID)
			row.Img = "https://images.evetech.net/corporations/" + id(r.EntityID) + "/logo?size=64"
			row.Href = "/intel/kills/?corporation=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "corporation", r.EntityID, "")
		case "alliance":
			row.Name = names.alliance(r.EntityID)
			row.Img = "https://images.evetech.net/alliances/" + id(r.EntityID) + "/logo?size=64"
			row.Href = "/intel/kills/?alliance=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "alliance", r.EntityID, "")
		case "ship_lost", "ship_used":
			row.Name = names.typeName(r.EntityID)
			row.Img = "https://images.evetech.net/types/" + id(r.EntityID) + "/icon?size=64"
			row.Href = "/intel/kills/?ship=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "ship", r.EntityID, "")
		case "system":
			s := names.system(r.EntityID)
			row.Name = s.Name
			row.SecText, row.SecTier = secRound(s.Security)
			row.HasSec = true
			row.Sub = names.region(s.RegionID)
			row.Href = "/intel/kills/?system=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "system", r.EntityID, "")
		case "region":
			row.Name = names.region(r.EntityID)
			row.Href = "/intel/kills/?region=" + id(r.EntityID)
			row.TopHref = killLeadersHref(v.Period, v.ByISK, "region", r.EntityID, "")
		case "kill":
			k, ok := kills[r.EntityID]
			if !ok {
				continue
			}
			kr := names.row(k)
			row.Name = kr.ShipName
			row.Img = "https://images.evetech.net/types/" + id(k.ShipTypeID) + "/icon?size=64"
			row.Href = "/intel/kill/" + id(r.EntityID) + "/"
			row.Sub = kr.VictimName
			if kr.VictimIsStructure || row.Sub == "" {
				row.Sub = kr.CorpName
			}
			row.Sub += " · " + kr.SystemName
		}
		if row.TopHref != "" {
			row.TopName = row.Name
		}
		b.Rows = append(b.Rows, row)
	}
	return b
}

// killLeaderRail is the leaders rail of a killboard scoped to a
// system, region or hull: its alliances, hulls lost and systems from
// the stored week, in place of New Eden's day. A hull's rail ranks
// the alliances and pilots flying it.
func (app *Application) killLeaderRail(ctx context.Context, names *killNames, kind string, id int64) killboardTop {
	top := killboardTop{Window: "last 7 days", LeadersHref: killLeadersHref("week", false, kind, id, "")}
	read := func(board string) []db.ListKillLeadersRow {
		rows, err := app.queries.ListKillLeaders(ctx, db.ListKillLeadersParams{Period: "week", ScopeKind: kind, ScopeID: id, Board: board, MaxRows: 8})
		if err != nil {
			logging.Errorf("killboard rail %s %d: %s: %v", kind, id, board, err)
		}
		return rows
	}
	for _, r := range read("alliance") {
		top.Alliances = append(top.Alliances, killTopRow{ID: r.EntityID, Name: names.alliance(r.EntityID), Count: r.Kills, Note: humanize.ISKCompact(r.Isk)})
	}
	if kind == "ship" {
		for _, r := range read("character") {
			top.Pilots = append(top.Pilots, killTopRow{ID: r.EntityID, Name: names.character(r.EntityID), Count: r.Kills})
		}
		return top
	}
	for _, r := range read("ship_lost") {
		top.Ships = append(top.Ships, killTopRow{ID: r.EntityID, Name: names.typeName(r.EntityID), Count: r.Kills})
	}
	if kind == "region" {
		for _, r := range read("system") {
			s := names.system(r.EntityID)
			sec, tier := secRound(s.Security)
			top.Systems = append(top.Systems, killTopRow{ID: r.EntityID, Name: s.Name, Count: r.Kills, Note: sec, Tier: tier})
		}
	}
	return top
}

// fillPilotLeaderBoards populates one pilot's personal boards (ships
// flown, hulls destroyed, systems, target corporations, target
// alliances, biggest kills) from their bounded attacker index, and
// looks up any ranked positions they hold on the stored leaderboards.
func (app *Application) fillPilotLeaderBoards(ctx context.Context, names *killNames, v *killLeadersView, period killLeaderPeriod, show []string, rows, cut int32, hasRanked bool) {
	now := time.Now().UTC()
	var since time.Time
	switch {
	case period.All:
		since = time.Unix(0, 0).UTC()
	case period.Days == 0:
		since = now.Add(-24 * time.Hour)
	default:
		since = now.AddDate(0, 0, -period.Days)
	}
	list, err := app.queries.ListPilotLeaderBoards(ctx, db.ListPilotLeaderBoardsParams{
		CharacterID:  v.ScopeID,
		Since:        since,
		PaddingValue: killPaddingValue,
		ByIsk:        v.ByISK,
		OnlyBoard:    v.Board,
		MaxRows:      rows,
	})
	if err != nil {
		logging.Errorf("killboard leaders: pilot %d: %v", v.ScopeID, err)
		return
	}
	byBoard := map[string][]db.ListPilotLeaderBoardsRow{}
	var killIDs []int64
	for _, r := range list {
		byBoard[r.Board] = append(byBoard[r.Board], r)
		if r.Board == "kill" {
			killIDs = append(killIDs, r.EntityID)
		}
	}
	kills := map[int64]db.Kill{}
	if len(killIDs) > 0 {
		if ks, err := app.queries.ListPublicKillsByID(ctx, killIDs); err == nil {
			for _, k := range ks {
				kills[k.KillmailID] = k
			}
		}
	}
	pilotTitles := map[string]killLeaderBoardDef{
		"ship_used":   {"ship_used", "Ships flown", "kills", "ISK destroyed"},
		"ship_lost":   {"ship_lost", "Ships destroyed", "kills", "ISK destroyed"},
		"system":      {"system", "Top systems", "kills", "ISK destroyed"},
		"corporation": {"corporation", "Corporations hit", "kills", "ISK destroyed"},
		"alliance":    {"alliance", "Alliances hit", "kills", "ISK destroyed"},
		"kill":        {"kill", "Biggest kills", "", "value"},
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	for _, key := range show {
		def := pilotTitles[key]
		b := killLeaderBoard{Key: key, Title: def.Title, Count: def.Count, ISK: def.ISK}
		if v.Board == "" && cut > rows && len(byBoard[key]) >= int(rows) {
			b.Href = killLeadersHref(v.Period, v.ByISK, v.ScopeKind, v.ScopeID, key)
		}
		for i, r := range byBoard[key] {
			row := killLeaderRow{Rank: i + 1, ID: r.EntityID, Count: r.Kills, Solo: r.Solo, ISK: humanize.ISKCompact(r.Isk)}
			switch key {
			case "ship_used", "ship_lost":
				row.Name = names.typeName(r.EntityID)
				row.Img = "https://images.evetech.net/types/" + id(r.EntityID) + "/icon?size=64"
				row.Href = "/intel/kills/?ship=" + id(r.EntityID)
				row.TopHref = killLeadersHref(v.Period, v.ByISK, "ship", r.EntityID, "")
			case "system":
				s := names.system(r.EntityID)
				row.Name = s.Name
				row.SecText, row.SecTier = secRound(s.Security)
				row.HasSec = true
				row.Sub = names.region(s.RegionID)
				row.Href = "/intel/kills/?system=" + id(r.EntityID)
				row.TopHref = killLeadersHref(v.Period, v.ByISK, "system", r.EntityID, "")
			case "corporation":
				row.Name = names.corp(r.EntityID)
				row.Img = "https://images.evetech.net/corporations/" + id(r.EntityID) + "/logo?size=64"
				row.Href = "/intel/kills/?corporation=" + id(r.EntityID)
				row.TopHref = killLeadersHref(v.Period, v.ByISK, "corporation", r.EntityID, "")
			case "alliance":
				row.Name = names.alliance(r.EntityID)
				row.Img = "https://images.evetech.net/alliances/" + id(r.EntityID) + "/logo?size=64"
				row.Href = "/intel/kills/?alliance=" + id(r.EntityID)
				row.TopHref = killLeadersHref(v.Period, v.ByISK, "alliance", r.EntityID, "")
			case "kill":
				k, ok := kills[r.EntityID]
				if !ok {
					continue
				}
				kr := names.row(k)
				row.Name = kr.ShipName
				row.Img = "https://images.evetech.net/types/" + id(k.ShipTypeID) + "/icon?size=64"
				row.Href = "/intel/kill/" + id(r.EntityID) + "/"
				row.Sub = kr.VictimName
				if kr.VictimIsStructure || row.Sub == "" {
					row.Sub = kr.CorpName
				}
				row.Sub += " · " + kr.SystemName
			}
			if row.TopHref != "" {
				row.TopName = row.Name
			}
			b.Rows = append(b.Rows, row)
		}
		v.Boards = append(v.Boards, b)
	}

	if !hasRanked || v.Board != "" {
		return
	}
	// Build candidate (scope_kind, scope_id) keys to probe kill_leaders_pkey
	// directly: New Eden, the pilot's corporation and alliance, and the
	// ships, systems and regions they were active in.
	seenScope := map[string]bool{}
	var scopeKinds []string
	var scopeIDs []int64
	addScope := func(kind string, sid int64) {
		key := kind + ":" + strconv.FormatInt(sid, 10)
		if seenScope[key] {
			return
		}
		seenScope[key] = true
		scopeKinds = append(scopeKinds, kind)
		scopeIDs = append(scopeIDs, sid)
	}
	addScope("", 0)
	if rec, err := app.queries.GetPilotRecord(ctx, v.ScopeID); err == nil && rec.Payload != "" {
		var p pilotPayload
		if json.Unmarshal([]byte(rec.Payload), &p) == nil {
			if p.Profile.CorporationID > 0 {
				addScope("corporation", p.Profile.CorporationID)
			}
			if p.Profile.AllianceID > 0 {
				addScope("alliance", p.Profile.AllianceID)
			}
		}
	} else if aff, err := app.queries.GetIntelPilotAffiliation(ctx, v.ScopeID); err == nil {
		if aff.CorporationID > 0 {
			addScope("corporation", aff.CorporationID)
		}
		if aff.AllianceID > 0 {
			addScope("alliance", aff.AllianceID)
		}
	}
	for _, r := range byBoard["ship_used"] {
		addScope("ship", r.EntityID)
	}
	for _, r := range byBoard["system"] {
		addScope("system", r.EntityID)
		if reg := names.system(r.EntityID).RegionID; reg > 0 {
			addScope("region", reg)
		}
	}
	standings, err := app.queries.ListPilotLeaderRanks(ctx, db.ListPilotLeaderRanksParams{
		Period:      v.Period,
		CharacterID: v.ScopeID,
		ScopeKinds:  scopeKinds,
		ScopeIds:    scopeIDs,
		ByIsk:       v.ByISK,
	})
	if err != nil || len(standings) == 0 {
		return
	}
	sb := &killLeaderBoard{Key: "standings", Title: "Leaderboard standings", Count: "kills", ISK: "ISK destroyed"}
	for _, s := range standings {
		rank := int(s.RankKills)
		if v.ByISK {
			rank = int(s.RankIsk)
		}
		row := killLeaderRow{
			Rank:  rank,
			ID:    s.ScopeID,
			Count: s.Kills,
			Solo:  s.Solo,
			ISK:   humanize.ISKCompact(s.Isk),
			Href:  killLeadersHref(v.Period, v.ByISK, s.ScopeKind, s.ScopeID, "character"),
		}
		switch s.ScopeKind {
		case "":
			row.Name = "New Eden"
			row.Sub = "Global pilot leaderboard"
		case "corporation":
			row.Name = names.corp(s.ScopeID)
			row.Img = "https://images.evetech.net/corporations/" + id(s.ScopeID) + "/logo?size=64"
			row.Sub = "Corporation"
		case "alliance":
			row.Name = names.alliance(s.ScopeID)
			row.Img = "https://images.evetech.net/alliances/" + id(s.ScopeID) + "/logo?size=64"
			row.Sub = "Alliance"
		case "ship":
			row.Name = names.typeName(s.ScopeID)
			row.Img = "https://images.evetech.net/types/" + id(s.ScopeID) + "/icon?size=64"
			row.Sub = "Flying hull"
		case "system":
			sys := names.system(s.ScopeID)
			row.Name = sys.Name
			row.SecText, row.SecTier = secRound(sys.Security)
			row.HasSec = true
			row.Sub = "System · " + names.region(sys.RegionID)
		case "region":
			row.Name = names.region(s.ScopeID)
			row.Sub = "Region"
		}
		sb.Rows = append(sb.Rows, row)
	}
	v.Standings = sb
}

// killLeadersScopeHref is the leaderboard for a killboard scope.
func killLeadersScopeHref(kind string, id int64) string {
	switch kind {
	case "system", "region", "ship", "alliance", "corporation", "character":
		return killLeadersHref("week", false, kind, id, "")
	}
	return "/intel/kills/top/"
}
