package app

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"evesynapse/internal/app/module"
	"evesynapse/internal/balancechart"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/standing"
)

// Corporation Overview: what needs a decision, then the
// corporation's structures, battles, kills, orders, contracts, plans,
// wallets, members, best pilots and doctrines, each the short form of its
// own page. Every part reads the snapshot of a character that holds the
// role for it, and a part no character can read says which role it needs.

const (
	corpBoardStructures = 6
	corpBoardMembers    = 6
	corpBoardKills      = 10
	corpBoardDoctrines  = 4
	corpBoardShips      = 5
	corpBoardAhead      = 7 * 24 * time.Hour // fleets this far ahead count as coming up
	corpFuelLow         = 7 * 24 * time.Hour
	corpFuelBad         = 3 * 24 * time.Hour
	corpFuelTank        = 30 * 24 * time.Hour // the fuel bar's length
	corpActive          = 7 * 24 * time.Hour
)

type corpBoard struct {
	Todo           []corpTodo
	Structures     []corpBoardStructure
	StructuresMore int
	StructuresHref string
	Battles        *battleStripView
	Kills          *corpBoardKillmails
	Orders         *corpBoardOrders
	Contracts      *corpBoardContracts
	Planned        []corpBoardLine
	Wallets        *corpBoardWallets
	Members        *corpBoardRoster
	Leaders        []corpBoardLeader
	LeadersHref    string
	Doctrines      []corpBoardDoctrine
	DoctrinesHref  string
	Fits           []corpBoardLine
	Discord        []module.NavLink
	// Missing are the parts no character of the account can read.
	Missing []corpBoardMissing
}

// corpTodo is one thing that waits for someone in the corporation.
type corpTodo struct {
	Image, Title, Text string
	Due                string
	Tone               string // "bad", "warn" or ""
	Href, Act          string
	at                 time.Time
}

type corpBoardStructure struct {
	ID                 int64
	Name, Type, System string
	TypeID             int64
	State              string // "" while nothing is going on
	StateTone          string
	Reinforce          string // "19:00 UTC"
	Services           []esi.CorpStructureService
	Fuel, FuelTone     string
	FuelOn             string
	FuelPct            float64
	fuelAt             time.Time
}

type corpBoardKillmails struct {
	Rows            []killmailRow
	Kills, Losses   int
	Destroyed, Lost string
	Efficiency      string
}

type corpBoardWallets struct {
	Href      string
	Total     string
	Divisions []corpBoardDivision
	Label     string // the division the chart and the flow belong to
	In, Out   string
	Span      string
	Graph     *balancechart.BalanceChart
}

type corpBoardDivision struct{ Label, Balance string }

type corpBoardRoster struct {
	Href   string
	Active string // "4 of 6 logged in this week"
	Rows   []corpBoardMember
}

type corpBoardMember struct {
	ID             int64
	Name           string
	Ship, Location string
	Seen           string
}

type corpBoardOrders struct {
	Href           string
	Sells, Buys    int
	Listed, Escrow string
	Rows           []corpBoardLine
}

type corpBoardContracts struct {
	Href                     string
	Open, Couriers           int
	NextExpiry, NextDelivery string
	Rows                     []corpBoardLine
}

type corpBoardDoctrine struct {
	Name, Href, Category string
	Ships                []module.DoctrineFitView
	ShipNames            string
}

type corpBoardMissing struct {
	Part, Role, AddScopes string
	Lapsed, SignIn        string // module.CorpSectionState
	Syncing               bool
}

// corpBoardBuild carries what the parts share while the board is built.
type corpBoardBuild struct {
	app    *Application
	ctx    context.Context
	ref    pulseCorpRef
	userID int64
	now    time.Time
	board  *corpBoard
	names  map[int64]string // the corporation's structures by id
	// standing is what the account may do for the corporation; member is
	// false when it could not be read.
	standing standing.Standing
	member   bool
}

// corporationBoard builds the board of one of the account's
// corporations.
func (app *Application) corporationBoard(ctx context.Context, userID int64, ref pulseCorpRef) *corpBoard {
	b := &corpBoardBuild{app: app, ctx: ctx, ref: ref, userID: userID, now: time.Now().UTC(), board: &corpBoard{}}
	if st, err := app.StandingFor(ctx, userID); err != nil {
		logging.Errorf("corporation: standing of user %d: %v", userID, err)
	} else {
		b.standing, b.member = st, st.Belongs(b.owner())
	}
	b.structures()
	b.wallets()
	b.members()
	b.orders()
	b.contracts()
	b.board.Battles = app.battleStrip(ctx, app.newKillNames(ctx), standing.OwnerCorporation, ref.CorpID)
	b.kills()
	b.leaders()
	b.claims()
	b.planned()
	b.doctrines()
	b.fits()
	b.discord()
	slices.SortStableFunc(b.board.Todo, func(a, b corpTodo) int { return cmp.Compare(a.rank(), b.rank()) })
	return b.board
}

func (b *corpBoardBuild) owner() standing.Owner {
	return standing.Owner{Kind: standing.OwnerCorporation, ID: b.ref.CorpID}
}

// rank puts what has a deadline that hurts first.
func (t corpTodo) rank() int {
	switch t.Tone {
	case "bad":
		return 0
	case "warn":
		return 1
	}
	return 2
}

// read loads a corporation snapshot under a character that holds one of
// the roles for it, and notes the part as missing when none does.
func (b *corpBoardBuild) read(part, kind string, roles []string, out any) (reader int64, ok bool) {
	if reader = b.ref.reader(roles...); reader == 0 {
		reader = b.ref.LinkChar
	}
	st := b.app.CorpSection(b.ctx, reader, kind, out)
	if st.Loaded {
		return reader, true
	}
	if part != "" {
		m := corpBoardMissing{Part: part, Role: st.RoleMissing, Lapsed: st.Lapsed, SignIn: st.SignInURL}
		switch {
		case st.Lapsed != "":
		case st.NoFeeder:
			m.AddScopes = st.AddScopesURL
		case st.Forbidden:
			if m.Role == "" {
				m.Role = corpKindRole(kind)
			}
		default:
			m.Syncing = true
		}
		b.board.Missing = append(b.board.Missing, m)
	}
	return reader, false
}

func corpBoardHref(path string, character int64) string {
	return path + "?character=" + strconv.FormatInt(character, 10)
}

func (b *corpBoardBuild) structures() {
	var structures esi.CorpStructures
	reader, ok := b.read("Structures", esi.SnapCorpStructures, pulseStructureRoles, &structures)
	if !ok {
		return
	}
	href := corpBoardHref("/corporations/structures/", reader)
	b.board.StructuresHref = href
	b.names = make(map[int64]string, len(structures))
	rows := make([]corpBoardStructure, 0, len(structures))
	for _, s := range structures {
		b.names[s.StructureID] = s.Name
		row := corpBoardStructure{ID: s.StructureID, Name: structureName(s), Type: b.app.typeNameOrID(b.ctx, s.TypeID), TypeID: s.TypeID,
			System: b.app.LocationTitle(b.ctx, s.SystemID, "solar_system"), Services: s.Services}
		if s.Name == "" {
			row.ID = 0
		}
		if s.ReinforceHour != nil {
			row.Reinforce = fmt.Sprintf("%02d:00 UTC", *s.ReinforceHour)
		}
		switch {
		case s.UnanchorsAt != "":
			row.State, row.StateTone = "Unanchoring", "bad"
		case strings.HasSuffix(s.State, "_reinforce"):
			row.State, row.StateTone = startUpper(module.HumanizeEnum(s.State)), "bad"
		case s.State != "" && s.State != "shield_vulnerable" && s.State != "shield_full":
			row.State, row.StateTone = startUpper(module.HumanizeEnum(s.State)), "warn"
		}
		if at, ok := module.ParseRFC3339(s.FuelExpires); ok {
			left := at.Sub(b.now)
			row.fuelAt, row.FuelOn = at, humanize.MomentOf(s.FuelExpires)
			row.Fuel, row.FuelTone = "Out of fuel", "bad"
			if left > 0 {
				row.Fuel, row.FuelTone = humanize.Duration(left), ""
				row.FuelPct = min(100, float64(left)/float64(corpFuelTank)*100)
				if left < corpFuelBad {
					row.FuelTone = "bad"
				} else if left < corpFuelLow {
					row.FuelTone = "warn"
				}
			}
		}
		b.structureTodo(s, row, href)
		rows = append(rows, row)
	}
	// Soonest out of fuel first; without a fuel time last.
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].fuelAt.IsZero() != rows[j].fuelAt.IsZero() {
			return !rows[i].fuelAt.IsZero()
		}
		return rows[i].fuelAt.Before(rows[j].fuelAt)
	})
	if len(rows) > corpBoardStructures {
		b.board.StructuresMore = len(rows) - corpBoardStructures
		rows = rows[:corpBoardStructures]
	}
	b.board.Structures = rows
}

// structureTodo adds what one structure is waiting for: a running
// clock, low fuel, or a service that is off.
func (b *corpBoardBuild) structureTodo(s esi.CorpStructure, row corpBoardStructure, href string) {
	var off []string
	for _, svc := range s.Services {
		if svc.State != "online" {
			off = append(off, svc.Name)
		}
	}
	todo := corpTodo{Image: eveimg.TypeRender(s.TypeID, 64), Href: href, Act: "Open structures"}
	place := row.Type + " in " + row.System + "."
	if s.TypeID == 0 {
		todo.Image, place = "", "In "+row.System+"."
	}
	services := ""
	switch len(off) {
	case 0:
	case 1:
		services = " " + off[0] + " is offline."
	default:
		services = " " + strconv.Itoa(len(off)) + " services are offline."
	}
	for _, c := range structureClocks(esi.CorpStructures{s}) {
		t := todo
		t.Title, t.Tone, t.at = c.Name+" is "+c.Text, "bad", c.At
		if c.Text != "unanchoring" {
			t.Title = c.Name + " changes state"
		}
		t.Text = place + " " + c.When + "."
		t.Due = dueText(c.At, b.now)
		b.board.Todo = append(b.board.Todo, t)
	}
	switch {
	case row.FuelTone != "":
		t := todo
		t.Tone, t.at = row.FuelTone, row.fuelAt
		t.Title, t.Due = row.Name+" runs out of fuel", row.Fuel
		t.Text = place + " Fuel lasts until " + row.FuelOn + "." + services
		if !row.fuelAt.After(b.now) {
			t.Title, t.Due = row.Name+" is out of fuel", "Now"
			t.Text = place + services
		}
		b.board.Todo = append(b.board.Todo, t)
	case services != "":
		t := todo
		t.Title = row.Name + " has a service offline"
		t.Text = place + services
		b.board.Todo = append(b.board.Todo, t)
	}
}

// startUpper gives an ESI word a capital, for the start of a line.
func startUpper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func dueText(at, now time.Time) string {
	if !at.After(now) {
		return "Now"
	}
	return humanize.Duration(at.Sub(now))
}

func (b *corpBoardBuild) wallets() {
	var wallets esi.CorpWallets
	reader, ok := b.read("Wallets", esi.SnapCorpWallets, pulseWalletRoles, &wallets)
	if !ok {
		return
	}
	v := &corpBoardWallets{Href: corpBoardHref("/corporations/wallets/", reader), Label: module.WalletDivisionLabel(1)}
	total, first := 0.0, 0.0
	for _, w := range wallets {
		total += w.Balance
		if w.Division == 1 {
			first = w.Balance
		}
		if w.Balance != 0 {
			v.Divisions = append(v.Divisions, corpBoardDivision{Label: module.WalletDivisionLabel(w.Division), Balance: humanize.ISKCompact(w.Balance)})
		}
	}
	v.Total = humanize.ISKCompact(total)
	b.board.Wallets = v

	var journal esi.CorpJournal
	at, ok := b.app.loadSnapshotAt(b.ctx, reader, esi.CorpJournalKind(1), &journal)
	if !ok || len(journal) == 0 {
		return
	}
	in, out := 0.0, 0.0
	entries := make(esi.WalletJournal, 0, len(journal))
	oldest := b.now
	for _, e := range journal {
		if e.Amount > 0 {
			in += e.Amount
		} else {
			out += e.Amount
		}
		if t, ok := module.ParseRFC3339(e.Date); ok && t.Before(oldest) {
			oldest = t
		}
		entries = append(entries, esi.WalletJournalEntry{Date: e.Date, Balance: e.Balance})
	}
	v.In, v.Out = humanize.ISKCompactSigned(in), humanize.ISKCompactSigned(out)
	v.Span = "since " + module.ShortDate(oldest)
	points := balancechart.BuildBalanceSeries(entries, nil, &balancechart.BalancePoint{At: at, Balance: first})
	if chart, ok := balancechart.BuildBalanceChart(points); ok {
		chart.Label = v.Label + " balance over time"
		v.Graph = &chart
	}
}

func (b *corpBoardBuild) members() {
	var tracking esi.CorpMemberTrackings
	reader, ok := b.read("Members' last logins", esi.SnapCorpMemberTracking, pulseMemberRoles, &tracking)
	v := &corpBoardRoster{Href: corpBoardHref("/corporations/members/", reader)}
	if !ok {
		return
	}
	slices.SortStableFunc(tracking, func(a, b esi.CorpMemberTracking) int { return cmp.Compare(b.LogonDate, a.LogonDate) })
	active := 0
	for i, t := range tracking {
		seen, known := module.ParseRFC3339(t.LogonDate)
		if known && b.now.Sub(seen) < corpActive {
			active++
		}
		if i >= corpBoardMembers {
			continue
		}
		row := corpBoardMember{ID: t.CharacterID, Name: b.app.DisplayCharacter(b.ctx, t.CharacterID)}
		if known {
			row.Seen = humanize.Duration(b.now.Sub(seen)) + " ago"
		}
		if t.ShipTypeID > 0 {
			row.Ship = b.app.typeNameOrID(b.ctx, t.ShipTypeID)
		}
		if t.LocationID > 0 {
			row.Location = b.app.CorpLocationTitle(b.ctx, t.LocationID, b.names)
		}
		v.Rows = append(v.Rows, row)
	}
	v.Active = fmt.Sprintf("%d of %d logged in this week", active, len(tracking))
	b.board.Members = v
}

func (b *corpBoardBuild) orders() {
	var orders esi.CorpOrders
	reader, ok := b.read("Market orders", esi.SnapCorpOrders, []string{"Director", "Accountant", "Junior_Accountant", "Trader"}, &orders)
	if !ok {
		return
	}
	v := &corpBoardOrders{Href: corpBoardHref("/corporations/orders/", reader), Rows: b.orderLines(orders)}
	b.board.Orders = v
	listed, escrow := 0.0, 0.0
	sells := make(map[int64]esi.CorpOrder, len(orders))
	for _, o := range orders {
		if o.IsBuyOrder {
			v.Buys++
			escrow += o.Escrow
			continue
		}
		v.Sells++
		listed += o.Price * float64(o.VolumeRemain)
		sells[o.OrderID] = o
	}
	v.Listed, v.Escrow = humanize.ISKCompact(listed), humanize.ISKCompact(escrow)
	if len(sells) == 0 {
		return
	}
	health, err := b.app.queries.ListOrderHealthByUser(b.ctx, b.userID)
	if err != nil {
		logging.Errorf("corporation: order health of user %d: %v", b.userID, err)
		return
	}
	var worst esi.CorpOrder
	beaten := 0
	for _, h := range health {
		o, ok := sells[h.OrderID]
		if !ok || o.IssuedBy != h.CharacterID {
			continue
		}
		if _, bad := orderHealthText(h.MyPrice, h.Status, h.StationBest, h.RegionBest); bad {
			beaten++
			if o.Price*float64(o.VolumeRemain) > worst.Price*float64(worst.VolumeRemain) {
				worst = o
			}
		}
	}
	if beaten == 0 {
		return
	}
	name := b.app.typeNameOrID(b.ctx, worst.TypeID)
	todo := corpTodo{Image: eveimg.TypeIcon(worst.TypeID, 64), Title: "The " + name + " sell order is beaten", Href: v.Href, Act: "Open orders",
		Text: esi.FormatInt(worst.VolumeRemain) + " left at " + esi.FormatISK(worst.Price) + " ISK."}
	if beaten > 1 {
		todo.Title = strconv.Itoa(beaten) + " sell orders are beaten"
		todo.Text = "The largest is " + name + ", " + esi.FormatInt(worst.VolumeRemain) + " left at " + esi.FormatISK(worst.Price) + " ISK."
	}
	b.board.Todo = append(b.board.Todo, todo)
}

func (b *corpBoardBuild) contracts() {
	var contracts esi.Contracts
	reader, ok := b.read("Contracts", esi.SnapCorpContracts, nil, &contracts)
	if !ok {
		return
	}
	v := &corpBoardContracts{Href: corpBoardHref("/corporations/contracts/", reader)}
	v.Rows = b.contractLines(contracts, v.Href)
	b.board.Contracts = v
	var unsold, offered, late []esi.Contract
	var expiry, delivery time.Time
	sooner := func(t *time.Time, at time.Time) {
		if t.IsZero() || at.Before(*t) {
			*t = at
		}
	}
	for _, c := range contracts {
		ours := c.ForCorporation && c.IssuerCorporationID == b.ref.CorpID
		switch c.Status {
		case "outstanding":
			at, ok := module.ParseRFC3339(c.DateExpired)
			switch {
			case ok && !at.After(b.now):
				if ours {
					unsold = append(unsold, c)
				}
			default:
				v.Open++
				if ok {
					sooner(&expiry, at)
				}
				if c.AssigneeID == b.ref.CorpID && !ours {
					offered = append(offered, c)
				}
			}
		case "in_progress":
			v.Couriers++
			if at, ok := module.ParseRFC3339(c.DateAccepted); ok && c.DaysToComplete > 0 {
				due := at.Add(time.Duration(c.DaysToComplete) * 24 * time.Hour)
				sooner(&delivery, due)
				if !due.After(b.now) {
					late = append(late, c)
				}
			}
		}
	}
	if !expiry.IsZero() {
		v.NextExpiry = "next expires in " + dueText(expiry, b.now)
	}
	if !delivery.IsZero() {
		v.NextDelivery = "due in " + dueText(delivery, b.now)
		if !delivery.After(b.now) {
			v.NextDelivery = "one is overdue"
		}
	}
	b.contractTodo(unsold, "expired without a buyer", "%d contracts expired without a buyer", "Expired", "", v.Href)
	b.contractTodo(offered, "waits to be accepted", "%d contracts wait to be accepted", "", "", v.Href)
	b.contractTodo(late, "is overdue", "%d couriers are overdue", "Overdue", "bad", v.Href)
}

// contractTodo adds one line for the contracts that wait for the same
// thing: the contract itself when it is the only one, else how many.
func (b *corpBoardBuild) contractTodo(list []esi.Contract, one, many, due, tone, href string) {
	if len(list) == 0 {
		return
	}
	c := slices.MaxFunc(list, func(x, y esi.Contract) int { return strings.Compare(x.DateExpired, y.DateExpired) })
	name := corpContractName(c)
	amount, label := c.Price, " ISK"
	if c.Type == "courier" {
		amount, label = c.Reward, " ISK reward"
	}
	todo := corpTodo{Image: b.contractImages(c)[c.ContractID], Title: name + " " + one, Due: due, Tone: tone, Href: contractHref(href, c), Act: "Open contract"}
	todo.Text = startUpper(module.HumanizeEnum(c.Type)) + ", " + esi.FormatISK(amount) + label + "."
	if due == "" {
		if at, ok := module.ParseRFC3339(c.DateExpired); ok {
			todo.Due = dueText(at, b.now)
		}
	}
	if len(list) > 1 {
		todo.Title = fmt.Sprintf(many, len(list))
		todo.Text = "The newest is " + name + ", " + esi.FormatISK(amount) + label + "."
		todo.Href, todo.Act = href, "Open contracts"
	}
	b.board.Todo = append(b.board.Todo, todo)
}

// corpContractName is a contract's title, or its kind when it has none.
func corpContractName(c esi.Contract) string {
	return cmp.Or(c.Title, startUpper(module.HumanizeEnum(c.Type))+" contract")
}

// contractHref opens a contract in the list at href.
func contractHref(href string, c esi.Contract) string {
	return href + "&contract=" + strconv.FormatInt(c.ContractID, 10)
}

// contractImages is the first item of each contract whose items are
// stored.
func (b *corpBoardBuild) contractImages(contracts ...esi.Contract) map[int64]string {
	ids := make([]int64, len(contracts))
	for i, c := range contracts {
		ids[i] = c.ContractID
	}
	rows, err := b.app.queries.ListContractDetailPayloadsForContracts(b.ctx, ids)
	if err != nil {
		logging.Errorf("corporation: contract items: %v", err)
	}
	images := make(map[int64]string, len(rows))
	for _, r := range rows {
		var items esi.ContractItems
		if json.Unmarshal([]byte(r.Payload), &items) == nil && len(items) > 0 {
			images[r.ContractID] = eveimg.TypeIcon(items[0].TypeID, 64)
		}
	}
	return images
}

func (b *corpBoardBuild) kills() {
	var refs []esi.KillmailRef
	if reader := b.ref.reader("Director"); reader != 0 {
		b.app.CorpSection(b.ctx, reader, esi.SnapCorpKillmails, &refs)
	}
	if len(refs) > corpBoardKills {
		refs = refs[:corpBoardKills]
	}
	beforeTime, beforeID, _ := parseKillmailCursor(url.Values{})
	rows, _ := b.app.killmailUnionRows(b.ctx, killmailViewer{corporationID: b.ref.CorpID}, refs, corpBoardKills, beforeTime, beforeID)
	v := &corpBoardKillmails{}
	destroyed, lost := 0.0, 0.0
	for _, row := range rows {
		if row.Warming {
			continue
		}
		if row.Loss {
			v.Losses++
			lost += row.ISK
		} else {
			v.Kills++
			destroyed += row.ISK
		}
		if row.Priced {
			row.Value = humanize.ISKCompact(row.ISK)
		} else {
			row.Value = ""
		}
		v.Rows = append(v.Rows, row)
	}
	v.Destroyed, v.Lost = humanize.ISKCompact(destroyed), humanize.ISKCompact(lost)
	if sum := destroyed + lost; sum > 0 {
		v.Efficiency = fmt.Sprintf("%.0f%%", destroyed/sum*100)
	}
	b.board.Kills = v
}

// claims adds the ship replacement requests this account may decide.
func (b *corpBoardBuild) claims() {
	owner := b.owner()
	open, err := b.app.queries.CountOpenSRPRequests(b.ctx, db.CountOpenSRPRequestsParams{OwnerKind: owner.Kind, OwnerID: owner.ID})
	if err != nil || open.Requests == 0 {
		return
	}
	if !b.member || !b.app.OwnerPermits(b.ctx, b.standing, owner, permSRP) {
		return
	}
	reqs, err := b.app.queries.ListOpenSRPRequests(b.ctx, db.ListOpenSRPRequestsParams{OwnerKind: owner.Kind, OwnerID: owner.ID, RowLimit: 1})
	if err != nil || len(reqs) == 0 {
		return
	}
	r := reqs[0]
	ship := b.app.typeNameOrID(b.ctx, r.ShipTypeID)
	todo := corpTodo{Image: eveimg.TypeRender(r.ShipTypeID, 64), Title: "A ship replacement request is waiting", Due: humanize.Duration(b.now.Sub(r.CreatedAt)) + " old",
		Href: standing.Address(srpPath, owner.Key()), Act: "Review request"}
	todo.Text = b.app.srpPilotName(b.ctx, r.CharacterID) + ", " + ship + "."
	if r.SuggestedPayout > 0 {
		todo.Text += " Suggested payout " + humanize.ISKCompact(r.SuggestedPayout) + " ISK."
	}
	if open.Requests > 1 {
		todo.Title = fmt.Sprintf("%d ship replacement requests are waiting", open.Requests)
		todo.Act = "Review requests"
		if open.Owed > 0 {
			todo.Text = "Suggested payouts add up to " + humanize.ISKCompact(open.Owed) + " ISK."
		}
	}
	b.board.Todo = append(b.board.Todo, todo)
}

// doctrines shows the newest ones.
func (b *corpBoardBuild) doctrines() {
	owner := b.owner()
	list, err := b.app.queries.ListDoctrinesForOwner(b.ctx, db.ListDoctrinesForOwnerParams{OwnerKind: owner.Kind, OwnerID: owner.ID})
	if err != nil {
		logging.Errorf("corporation: doctrines of %s: %v", owner.Key(), err)
		return
	}
	slices.SortStableFunc(list, func(x, y db.Doctrine) int { return y.CreatedAt.Compare(x.CreatedAt) })
	b.board.DoctrinesHref = standing.Address("/doctrines/", owner.Key())
	var ids []int64
	for _, d := range list {
		if len(ids) < corpBoardDoctrines && (b.member || d.Visibility == module.DoctrinePublic) {
			ids = append(ids, d.ID)
			b.board.Doctrines = append(b.board.Doctrines, corpBoardDoctrine{Name: d.Name, Href: module.DoctrineURL(d.ID), Category: d.Category})
		}
	}
	fits := b.app.DoctrineFitViews(b.ctx, ids)
	for i, id := range ids {
		var names []string
		for _, fit := range fits[id] {
			if slices.Contains(names, fit.Ship) {
				continue
			}
			names = append(names, fit.Ship)
			if len(b.board.Doctrines[i].Ships) < corpBoardShips {
				b.board.Doctrines[i].Ships = append(b.board.Doctrines[i].Ships, fit)
			}
		}
		b.board.Doctrines[i].ShipNames = strings.Join(names, ", ")
	}
}
