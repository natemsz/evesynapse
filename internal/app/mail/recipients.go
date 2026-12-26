package mail

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
)

// ---------------------------------------------------------------------------
// Who a mail goes to: names separated by commas, typed, picked from the
// suggestions or ticked in the pilot's contact book.
// ---------------------------------------------------------------------------

// maxRecipients is how many EVE takes on one mail.
const maxRecipients = 50

// contact is one entry of a pilot's contact book a mail can go to.
type contact struct {
	ID       int64
	Name     string
	Kind     string // "Pilot" | "Corporation" | "Alliance"
	Standing string
}

// contactKinds names what a mail can go to; a faction takes none.
var contactKinds = map[string]string{"character": "Pilot", "corporation": "Corporation", "alliance": "Alliance"}

// contactBook is a pilot's contacts from the stored snapshot, the best
// standing first. A contact whose name is still being looked up is left out.
func (app *mod) contactBook(ctx context.Context, characterID int64) []contact {
	var stored esi.Contacts
	app.deps.LoadSnapshot(ctx, characterID, esi.SnapContacts, &stored)
	slices.SortStableFunc(stored, func(a, b esi.Contact) int { return cmp.Compare(b.Standing, a.Standing) })
	var book []contact
	for _, c := range stored {
		kind, ok := contactKinds[c.ContactType]
		if !ok {
			continue
		}
		name := app.mailRecipientDisplay(ctx, esi.MailRecipient{RecipientID: c.ContactID, RecipientType: c.ContactType}, nil).Name
		if strings.Contains(name, "#") { // "Character #123": no name in EVE has one
			continue
		}
		book = append(book, contact{
			ID: c.ContactID, Name: name,
			Kind: kind, Standing: fmt.Sprintf("%+.1f", c.Standing),
		})
	}
	return book
}

// recipientNames reads the names out of what was typed and ticked, each
// once.
func recipientNames(lists ...string) []string {
	var names []string
	for _, name := range strings.Split(strings.Join(lists, ","), ",") {
		name = strings.Join(strings.Fields(name), " ")
		if name != "" && !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			names = append(names, name)
		}
	}
	return names
}

// recipientsFor looks the names up in EVE and returns who they are, with the
// names nobody has. A name a pilot shares with a corporation or an alliance
// goes to the one with the higher preference, else to the pilot.
func (app *mod) recipientsFor(ctx context.Context, names []string, preference map[int64]int) (to []esi.MailRecipient, unknown []string, err error) {
	var ids esi.UniverseIDs
	if err := app.deps.PostESIPublic(ctx, "/universe/ids/", names, &ids); err != nil {
		return nil, nil, err
	}
	kinds := []struct {
		kind    string
		entries []esi.UniverseIDEntry
	}{{"character", ids.Characters}, {"corporation", ids.Corporations}, {"alliance", ids.Alliances}}
	for _, name := range names {
		var found []esi.MailRecipient
		for _, k := range kinds {
			for _, e := range k.entries {
				if strings.EqualFold(e.Name, name) {
					found = append(found, esi.MailRecipient{RecipientID: e.ID, RecipientType: k.kind})
				}
			}
		}
		if len(found) == 0 {
			unknown = append(unknown, name)
			continue
		}
		to = append(to, slices.MaxFunc(found, func(a, b esi.MailRecipient) int {
			return cmp.Compare(preference[a.RecipientID], preference[b.RecipientID])
		}))
	}
	return to, unknown, nil
}

// recipientPreference ranks the ids a shared name can mean: one picked from
// the suggestions before one in the contact book.
func recipientPreference(picked string, book []contact) map[int64]int {
	rank := make(map[int64]int, len(book))
	for _, c := range book {
		rank[c.ID] = 1
	}
	for _, id := range strings.Split(picked, ",") {
		if id, err := strconv.ParseInt(id, 10, 64); err == nil {
			rank[id] = 2
		}
	}
	return rank
}

// recipientSuggestions caps the list under the To box.
const recipientSuggestions = 10

// handleMailSuggest serves GET /mail/suggest?character=&q=: who the name
// being typed may be, the pilot's contacts before everyone else.
func (app *mod) handleMailSuggest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		app.deps.WriteSuggest(w, nil)
		return
	}
	var rows []module.SuggestItem
	charID, _ := strconv.ParseInt(r.URL.Query().Get("character"), 10, 64)
	if ch, err := app.queries.GetCharacter(ctx, charID); err == nil && ch.UserID == app.deps.UserID(ctx) {
		at := func(c contact) int { return strings.Index(strings.ToLower(c.Name), strings.ToLower(q)) }
		hits := slices.DeleteFunc(app.contactBook(ctx, charID), func(c contact) bool { return at(c) < 0 })
		slices.SortStableFunc(hits, func(a, b contact) int { return cmp.Compare(min(at(a), 1), min(at(b), 1)) })
		for _, c := range hits {
			rows = append(rows, module.SuggestItem{ID: c.ID, Name: c.Name, Label: "Contact · " + c.Kind})
		}
	}
	for _, p := range app.deps.SuggestPeople(ctx, q, recipientSuggestions) {
		if !slices.ContainsFunc(rows, func(row module.SuggestItem) bool { return row.ID == p.ID }) {
			rows = append(rows, p)
		}
	}
	app.deps.WriteSuggest(w, rows[:min(len(rows), recipientSuggestions)])
}
