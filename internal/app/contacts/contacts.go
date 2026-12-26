package contacts

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Contacts page (/contacts/): the character's contact list with
// standings, cache-only from the worker-warmed contacts snapshot
// (every page merged). Read-only: editing contacts needs
// esi-characters.write_contacts.v1, which the app never requested.
// Names resolve per contact kind from the local caches; factions
// resolve from the warmed global factions snapshot.
// ---------------------------------------------------------------------------

type contactRow struct {
	Name        string
	ID          int64
	IsChar      bool   // contact is a character (others stay text)
	Kind        string // raw contact kind: character | corporation | alliance | faction
	NamePending bool   // character name still on its way; the row polls for it
	PollURL     string // live-region fragment for a pending character name
	Type        string // display-cased contact kind
	Standing    string // signed, one decimal
	Watched     bool
	Blocked     bool
	Tier        string // EVE's standing band: excellent | good | neutral | bad | terrible
	TierLabel   string
}

// standingTier is EVE's own banding of a standing.
func standingTier(s float64) (key, label string) {
	switch {
	case s > 5:
		return "excellent", "Excellent"
	case s > 0:
		return "good", "Good"
	case s == 0:
		return "neutral", "Neutral"
	case s >= -5:
		return "bad", "Bad"
	default:
		return "terrible", "Terrible"
	}
}

var contactTiers = []struct{ key, label string }{
	{"excellent", "Excellent"}, {"good", "Good"}, {"neutral", "Neutral"}, {"bad", "Bad"}, {"terrible", "Terrible"},
}

// contactSegment is one tier's share of the standings bar, in a
// 1000-unit viewBox.
type contactSegment struct {
	Tier  string
	Label string
	Count int
	X, W  string
}

type contactsView struct {
	CharacterName string
	Contacts      module.EconSectionState
	Rows          []contactRow
	Total         int
	Tabs          []module.NavLink // standing tiers, watched, blocked
	Kinds         []module.NavLink // characters, corporations, alliances, factions
	Bar           []contactSegment
}

func (app *mod) handleContacts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PageShell(ctx)}

	_, active, links, err := app.deps.PickCharacter(ctx, r, "/contacts/")
	if err != nil {
		logging.Errorf("contacts: list characters: %v", err)
		data.Error = "Could not load contacts; check the server log."
		app.deps.Render(ctx, w, http.StatusOK, "contacts.html", data)
		return
	}
	if links == nil {
		app.deps.Render(ctx, w, http.StatusOK, "contacts.html", data)
		return
	}
	data.ContactsChars = links

	view := &contactsView{CharacterName: active.Name}
	data.Contacts = view

	var contacts esi.Contacts
	view.Contacts = app.deps.EconSection(ctx, active.CharacterID, esi.SnapContacts, &contacts)
	if view.Contacts.Loaded {
		type pendingRow struct {
			row      contactRow
			standing float64
		}
		pending := make([]pendingRow, 0, len(contacts))
		for _, c := range contacts {
			row := contactRow{
				ID:       c.ContactID,
				IsChar:   c.ContactType == "character",
				Kind:     c.ContactType,
				Type:     app.deps.HumanizeEnum(c.ContactType),
				Standing: fmt.Sprintf("%+.1f", c.Standing),
				Watched:  c.IsWatched,
				Blocked:  c.IsBlocked,
			}
			if row.IsChar {
				// A contact's name is current-page data: an
				// unresolved one leaves a viewed-priority want
				// and renders as a live region that swaps the
				// resolved, linked name in without a refresh.
				if name, settled := app.deps.ResolvedCharacterName(ctx, c.ContactID); settled && name != "" {
					row.Name = name
				} else if settled {
					row.Name = fmt.Sprintf("Character #%d", c.ContactID)
				} else {
					app.deps.NoteCharacterWant(ctx, c.ContactID)
					row.Name = fmt.Sprintf("Character #%d", c.ContactID)
					row.NamePending = true
					row.PollURL = fmt.Sprintf("/contacts/name-fragment?character=%d&contact=%d", active.CharacterID, c.ContactID)
				}
			} else {
				row.Name = app.contactDisplayName(ctx, c)
			}
			pending = append(pending, pendingRow{row: row, standing: c.Standing})
		}
		// Standing first (excellent → terrible), then name:
		// the order a pilot triages a contact list in.
		sort.SliceStable(pending, func(i, j int) bool {
			if pending[i].standing != pending[j].standing {
				return pending[i].standing > pending[j].standing
			}
			return pending[i].row.Name < pending[j].row.Name
		})
		// Tiers, kinds and the standings bar, counted over every
		// contact; then the filters in force narrow the list.
		q := r.URL.Query()
		tab, kind := q.Get("tier"), q.Get("kind")
		base := "/contacts/?character=" + strconv.FormatInt(active.CharacterID, 10)
		href := func(t, k string) string {
			h := base
			if t != "" {
				h += "&tier=" + t
			}
			if k != "" {
				h += "&kind=" + k
			}
			return h
		}
		tierCount, kindCount := map[string]int{}, map[string]int{}
		watched, blocked := 0, 0
		for i := range pending {
			p := &pending[i]
			p.row.Tier, p.row.TierLabel = standingTier(p.standing)
			tierCount[p.row.Tier]++
			kindCount[p.row.Kind]++
			if p.row.Watched {
				watched++
			}
			if p.row.Blocked {
				blocked++
			}
		}
		view.Total = len(pending)
		view.Tabs = append(view.Tabs, module.NavLink{Label: "All", Count: esi.FormatInt(int64(len(pending))), Href: href("", kind), Active: tab == ""})
		var at float64
		for _, t := range contactTiers {
			n := tierCount[t.key]
			view.Tabs = append(view.Tabs, module.NavLink{Label: t.label, Count: esi.FormatInt(int64(n)), Href: href(t.key, kind), Active: tab == t.key})
			if n > 0 && len(pending) > 0 {
				w := float64(n) / float64(len(pending)) * 1000
				view.Bar = append(view.Bar, contactSegment{Tier: t.key, Label: t.label, Count: n, X: strconv.FormatFloat(at, 'f', 1, 64), W: strconv.FormatFloat(w, 'f', 1, 64)})
				at += w
			}
		}
		view.Tabs = append(view.Tabs, module.NavLink{Label: "Watched", Count: esi.FormatInt(int64(watched)), Href: href("watched", kind), Active: tab == "watched"})
		if blocked > 0 || tab == "blocked" {
			view.Tabs = append(view.Tabs, module.NavLink{Label: "Blocked", Count: esi.FormatInt(int64(blocked)), Href: href("blocked", kind), Active: tab == "blocked"})
		}
		view.Kinds = append(view.Kinds, module.NavLink{Label: "All kinds", Count: esi.FormatInt(int64(len(pending))), Href: href(tab, ""), Active: kind == ""})
		for _, k := range []struct{ key, label string }{{"character", "Characters"}, {"corporation", "Corporations"}, {"alliance", "Alliances"}, {"faction", "Factions"}} {
			if kindCount[k.key] == 0 && kind != k.key {
				continue
			}
			view.Kinds = append(view.Kinds, module.NavLink{Label: k.label, Count: esi.FormatInt(int64(kindCount[k.key])), Href: href(tab, k.key), Active: kind == k.key})
		}
		for _, p := range pending {
			switch {
			case tab == "watched" && !p.row.Watched, tab == "blocked" && !p.row.Blocked:
				continue
			case tab != "" && tab != "watched" && tab != "blocked" && p.row.Tier != tab:
				continue
			case kind != "" && p.row.Kind != kind:
				continue
			}
			view.Rows = append(view.Rows, p.row)
		}
	}

	app.deps.Render(ctx, w, http.StatusOK, "contacts.html", data)
}

// handleContactNameFragment re-renders one contact's name cell
// from the local caches: the resolved name as a pilot link once
// it lands, a settled plain fallback when ESI has no such
// character, and the pending live region until then. Cache-only,
// the contacts page already left the want; this read never
// enqueues and never fetches.
func (app *mod) handleContactNameFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	ownerID, oerr := strconv.ParseInt(q.Get("character"), 10, 64)
	contactID, cerr := strconv.ParseInt(q.Get("contact"), 10, 64)
	if oerr != nil || cerr != nil || ownerID <= 0 || contactID <= 0 {
		http.Error(w, "bad contact name fragment request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	name, settled := app.deps.ResolvedCharacterName(ctx, contactID)
	switch {
	case settled && name != "":
		fmt.Fprintf(w, `<span data-poll-state="ready">%s</span>`, app.deps.CharLinkHTML(ctx, contactID, name))
	case settled:
		fmt.Fprintf(w, `<span data-poll-state="ready">Character #%d</span>`, contactID)
	default:
		fmt.Fprintf(w, `<span data-poll-state="pending"><span class="loading-pulse" aria-hidden="true"></span> Loading name for Character #%d…</span>`, contactID)
	}
}

// contactDisplayName resolves a contact's name by kind from the
// local caches, with id fallbacks.
func (app *mod) contactDisplayName(ctx context.Context, c esi.Contact) string {
	switch c.ContactType {
	case "character":
		return app.deps.DisplayCharacter(ctx, c.ContactID)
	case "corporation":
		return app.deps.CorpDisplayName(ctx, c.ContactID)
	case "alliance":
		return app.deps.AllianceDisplayName(ctx, c.ContactID)
	case "faction":
		if name := app.factionName(ctx, c.ContactID); name != "" {
			return name
		}
		return fmt.Sprintf("Faction #%d", c.ContactID)
	default:
		return fmt.Sprintf("#%d", c.ContactID)
	}
}

// factionName resolves an NPC faction id from the warmed global
// factions snapshot (intel cluster), "" when absent.
func (app *mod) factionName(ctx context.Context, factionID int64) string {
	var factions esi.Factions
	if !app.deps.LoadGlobalSnapshot(ctx, esi.GlobalFactions, &factions) {
		return ""
	}
	for _, f := range factions {
		if f.FactionID == factionID {
			return f.Name
		}
	}
	return ""
}
