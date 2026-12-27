package app

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// The lists on the Corporation Overview's board (corp_board.go): what is
// coming up, the newest orders, contracts and fits, and the best pilots.
// Each is short and links to the page that has the rest.

const (
	corpBoardPlanned = 6
	corpBoardEvents  = 20 // in-game events looked at for the corporation's own
	corpBoardNewest  = 10 // orders and contracts
	corpBoardFits    = 4
	corpBoardBattles = 4 // two rows of two where one row has no room
)

// corpBoardLine is one line of a list: a picture, what it is with a line
// under it, and a figure with a note under that.
type corpBoardLine struct {
	Image        string
	Href, Title  string
	Sub          string
	Figure, Note string
	Tone         string // of the note: "good", "bad" or ""
	at           time.Time
}

// corpBoardLeader is the pilot with the most kills in a period.
type corpBoardLeader struct {
	ID           int64
	Name         string
	Period       string
	Kills, Value string
}

// battles fills the corporation's newest battles.
func (b *corpBoardBuild) battles() {
	strip := b.app.battleStrip(b.ctx, b.app.newKillNames(b.ctx), standing.OwnerCorporation, b.ref.CorpID)
	if strip != nil {
		strip.Rows = strip.Rows[:min(len(strip.Rows), corpBoardBattles)]
	}
	b.board.Battles = strip
}

// planned fills what is coming up: the fleets that run now, then fleets
// and in-game events by their start, of the corporation and its alliance.
func (b *corpBoardBuild) planned() {
	alliance, _ := b.app.CorpAlliance(b.ctx, b.ref.CorpID)
	ours := func(kind string, id int64) bool {
		return kind == standing.OwnerCorporation && id == b.ref.CorpID || kind == standing.OwnerAlliance && id == alliance && id != 0
	}
	lines := append(b.fleets(ours), b.events(ours)...)
	slices.SortStableFunc(lines, func(x, y corpBoardLine) int { return x.at.Compare(y.at) })
	b.board.Planned = lines[:min(len(lines), corpBoardPlanned)]
}

// fleets lists the running and coming fleets. One of the corporation's own
// that starts soon and has nobody on it needs a decision as well.
func (b *corpBoardBuild) fleets(ours func(string, int64) bool) []corpBoardLine {
	ops, _, _ := b.app.visibleFleets(b.ctx, b.app.accountFleetViewer(b.ctx, b.userID), b.now, b.now.Add(fleetsAhead), false)
	ops = slices.DeleteFunc(ops, func(op db.Op) bool { return op.CancelledAt.Valid || !ours(op.OwnerKind, op.OwnerID) })
	lines := make([]corpBoardLine, 0, len(ops))
	for _, op := range ops {
		l := corpBoardLine{Image: ownerLogo(op.OwnerKind, op.OwnerID), Href: module.OpURL(op.ID), Title: op.Title, Sub: "Fleet", at: op.StartsAt}
		if op.OwnerKind == standing.OwnerAlliance {
			l.Sub = "Alliance fleet"
		}
		l.Sub += ", " + humanize.Moment(op.StartsAt)
		if op.StartsAt.After(b.now) {
			l.Figure, l.Note = dueText(op.StartsAt, b.now), fleetCountText(op)
		} else {
			l.Figure, l.Note, l.Tone = fleetRunningText(b.now.Sub(op.StartsAt)), "Running now", "good"
		}
		lines = append(lines, l)
		if op.OwnerKind == standing.OwnerCorporation && op.ComingCount == 0 && op.StartsAt.After(b.now) && op.StartsAt.Before(b.now.Add(corpBoardAhead)) {
			b.board.Todo = append(b.board.Todo, corpTodo{Image: l.Image, Title: "Nobody has signed up for " + op.Title,
				Text: "Starts " + op.StartsAt.UTC().Format("Mon, Jan 2, 15:04") + " EVE time.", Due: l.Figure, Href: l.Href, Act: "Open fleet"})
		}
	}
	return lines
}

// ownerLogo is the logo of the corporation or alliance behind a fleet or an
// event. A fleet's ships are its own page's to show or hold back.
func ownerLogo(kind string, id int64) string {
	return fmt.Sprintf("https://images.evetech.net/%ss/%d/logo?size=64", kind, id)
}

// events lists the in-game events the corporation or its alliance made,
// read from the calendar of the first of the account's pilots in the
// corporation that has one stored: every member's holds the same ones.
func (b *corpBoardBuild) events(ours func(string, int64) bool) []corpBoardLine {
	calendars, err := b.app.queries.ListSnapshotsForUser(b.ctx, db.ListSnapshotsForUserParams{UserID: b.userID, Kinds: []string{esi.SnapCalendar}})
	if err != nil {
		logging.Errorf("corporation: calendars of user %d: %v", b.userID, err)
		return nil
	}
	i := slices.IndexFunc(calendars, func(c db.ListSnapshotsForUserRow) bool { return b.ref.Names[c.CharacterID] != "" })
	if i < 0 {
		return nil
	}
	pilot := calendars[i].CharacterID
	var events esi.CalendarEventSummaries
	if json.Unmarshal([]byte(calendars[i].Payload), &events) != nil {
		return nil
	}
	events = slices.DeleteFunc(events, func(e esi.CalendarEventSummary) bool {
		at, ok := module.ParseRFC3339(e.EventDate)
		return !ok || !at.After(b.now)
	})
	slices.SortFunc(events, func(x, y esi.CalendarEventSummary) int { return cmp.Compare(x.EventDate, y.EventDate) })
	events = events[:min(len(events), corpBoardEvents)]
	answers := make(map[int64]string, len(events))
	kinds := make([]string, len(events))
	for i, e := range events {
		answers[e.EventID], kinds[i] = e.EventResponse, esi.CalendarEventKind(e.EventID)
	}
	// Who made an event is only in its own record.
	details, err := b.app.queries.ListSnapshotsForKinds(b.ctx, db.ListSnapshotsForKindsParams{CharacterID: pilot, Kinds: kinds})
	if err != nil {
		logging.Errorf("corporation: calendar events of character %d: %v", pilot, err)
	}
	var lines []corpBoardLine
	for _, d := range details {
		var e esi.CalendarEvent
		if json.Unmarshal([]byte(d.Payload), &e) != nil || !ours(e.OwnerType, e.OwnerID) {
			continue
		}
		at, ok := module.ParseRFC3339(e.Date)
		if !ok {
			continue
		}
		l := corpBoardLine{Image: ownerLogo(e.OwnerType, e.OwnerID), Href: fmt.Sprintf("/calendar/?character=%d&view=1&event=%d", pilot, e.EventID), Title: cmp.Or(e.Title, "Calendar event"),
			Sub: "Event, " + humanize.Moment(at), Figure: dueText(at, b.now), at: at}
		if answer := answers[e.EventID]; answer != "not_responded" {
			l.Note = startUpper(module.HumanizeEnum(answer))
		}
		lines = append(lines, l)
	}
	return lines
}

// leaders names the pilot with the most kills for the corporation in each
// of the killboard's ranked periods longer than a day.
func (b *corpBoardBuild) leaders() {
	b.board.LeadersHref = killLeadersScopeHref(standing.OwnerCorporation, b.ref.CorpID)
	names := b.app.newKillNames(b.ctx)
	for _, p := range killLeaderPeriods[1:] {
		rows, err := b.app.queries.ListKillLeaders(b.ctx, db.ListKillLeadersParams{Period: p.Key, ScopeKind: standing.OwnerCorporation, ScopeID: b.ref.CorpID, Board: "character", MaxRows: 1})
		if err != nil {
			logging.Errorf("corporation: best pilot of %d over the %s: %v", b.ref.CorpID, p.Key, err)
		}
		for _, r := range rows {
			b.board.Leaders = append(b.board.Leaders, corpBoardLeader{ID: r.EntityID, Name: names.character(r.EntityID), Period: "Last " + p.Label,
				Kills: humanize.Plural(int(r.Kills), "kill"), Value: humanize.ISKCompact(r.Isk)})
		}
	}
}

// orderLines are the newest of the corporation's open orders.
func (b *corpBoardBuild) orderLines(orders esi.CorpOrders) []corpBoardLine {
	newest := slices.SortedStableFunc(slices.Values(orders), func(x, y esi.CorpOrder) int { return cmp.Compare(y.Issued, x.Issued) })
	lines := make([]corpBoardLine, 0, corpBoardNewest)
	for _, o := range newest[:min(len(newest), corpBoardNewest)] {
		side := "Sell"
		if o.IsBuyOrder {
			side = "Buy"
		}
		lines = append(lines, corpBoardLine{Image: eveimg.TypeIcon(o.TypeID, 64), Href: fmt.Sprintf("/items/type/%d/", o.TypeID), Title: b.app.typeNameOrID(b.ctx, o.TypeID),
			Sub: side + ", " + b.app.CorpLocationTitle(b.ctx, o.LocationID, b.names), Figure: esi.FormatISK(o.Price),
			Note: esi.FormatInt(o.VolumeRemain) + " of " + esi.FormatInt(o.VolumeTotal)})
	}
	return lines
}

// contractLines are the newest of the corporation's contracts, whatever
// became of them.
func (b *corpBoardBuild) contractLines(contracts esi.Contracts, href string) []corpBoardLine {
	newest := slices.SortedStableFunc(slices.Values(contracts), func(x, y esi.Contract) int { return cmp.Compare(y.DateIssued, x.DateIssued) })
	newest = newest[:min(len(newest), corpBoardNewest)]
	images := b.contractImages(newest...)
	lines := make([]corpBoardLine, 0, len(newest))
	for _, c := range newest {
		amount := c.Price
		if c.Type == "courier" {
			amount = c.Reward
		}
		l := corpBoardLine{Image: images[c.ContractID], Href: contractHref(href, c), Title: corpContractName(c),
			Sub: startUpper(module.HumanizeEnum(c.Type)), Figure: humanize.ISKCompact(amount), Note: startUpper(module.HumanizeEnum(c.Status))}
		if at, ok := module.ParseRFC3339(c.DateIssued); ok {
			l.Sub += ", " + humanize.Moment(at)
		}
		switch c.Status {
		case "outstanding":
			if at, ok := module.ParseRFC3339(c.DateExpired); ok && at.After(b.now) {
				l.Note = "Expires " + module.TimeLeft(at, b.now)
			} else if ok {
				l.Note, l.Tone = "Expired", "bad"
			}
		case "rejected", "failed", "deleted", "reversed":
			l.Tone = "bad"
		}
		lines = append(lines, l)
	}
	return lines
}

// fits are the ones added last to the corporation's doctrines.
func (b *corpBoardBuild) fits() {
	owner := b.owner()
	rows, err := b.app.queries.ListNewestDoctrineFits(b.ctx, db.ListNewestDoctrineFitsParams{OwnerKind: owner.Kind, OwnerID: owner.ID, IncludeMembers: b.member, MaxRows: corpBoardFits})
	if err != nil {
		logging.Errorf("corporation: newest fits of %s: %v", owner.Key(), err)
	}
	for _, r := range rows {
		b.board.Fits = append(b.board.Fits, corpBoardLine{Image: eveimg.TypeRender(r.ShipTypeID, 64), Href: module.DoctrineURL(r.DoctrineID), Title: r.Name,
			Sub: b.app.typeNameOrID(b.ctx, r.ShipTypeID) + ", " + r.DoctrineName, Note: humanize.Duration(b.now.Sub(r.AddedAt)) + " ago"})
	}
}

// discord links the corporation's servers, to its members only.
func (b *corpBoardBuild) discord() {
	if !b.member {
		return
	}
	owner := b.owner()
	guilds, err := b.app.queries.ListDiscordGuildsOfOwner(b.ctx, db.ListDiscordGuildsOfOwnerParams{OwnerKind: owner.Kind, OwnerID: owner.ID})
	if err != nil {
		logging.Errorf("corporation: discord servers of %s: %v", owner.Key(), err)
	}
	for _, g := range guilds {
		b.board.Discord = append(b.board.Discord, module.NavLink{Label: g.Name, Href: "https://discord.com/channels/" + g.GuildID})
	}
}
