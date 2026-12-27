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
const (
	maxRecipients     = 50
	tooManyRecipients = "EVE takes up to 50 recipients on one mail."
)

// recipientKinds are what a mail can go to: EVE's word for each, and the
// site's. A faction takes no mail.
var recipientKinds = map[string]string{"character": "Pilot", "corporation": "Corporation", "alliance": "Alliance"}

// address writes a recipient the way the To box holds it, "Signal Works
// (corporation)". A pilot and a corporation can share a name, so what the
// site fills in always says which one it is.
func address(name, kind string) string { return name + " (" + strings.ToLower(kind) + ")" }

// readAddress splits what the To box holds into the name and EVE's word for
// its kind, which a typed name may leave out.
func readAddress(written string) (name, kind string) {
	for kind, word := range recipientKinds {
		suffix := address("", word)
		if n := len(written) - len(suffix); n > 0 && strings.EqualFold(written[n:], suffix) {
			return written[:n], kind
		}
	}
	return written, ""
}

// contact is one entry of a pilot's contact book a mail can go to.
type contact struct {
	Name     string
	Kind     string // "Pilot" | "Corporation" | "Alliance"
	Address  string
	Standing string
}

// contactBook is a pilot's contacts from the stored snapshot, the best
// standing first. A contact whose name is still being looked up is left out.
func (app *mod) contactBook(ctx context.Context, characterID int64) []contact {
	var stored esi.Contacts
	app.deps.LoadSnapshot(ctx, characterID, esi.SnapContacts, &stored)
	slices.SortStableFunc(stored, func(a, b esi.Contact) int { return cmp.Compare(b.Standing, a.Standing) })
	var book []contact
	for _, c := range stored {
		kind, ok := recipientKinds[c.ContactType]
		if !ok {
			continue
		}
		name := app.mailRecipientDisplay(ctx, esi.MailRecipient{RecipientID: c.ContactID, RecipientType: c.ContactType}, nil).Name
		if strings.Contains(name, "#") { // "Character #123": no name in EVE has one
			continue
		}
		book = append(book, contact{Name: name, Kind: kind, Address: address(name, kind), Standing: fmt.Sprintf("%+.1f", c.Standing)})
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

// recipientsFor looks the recipients up in EVE and returns who they are, or
// why the mail can't go: too many of them, a name nobody has, or one that
// more than one kind has and that doesn't say which is meant.
func (app *mod) recipientsFor(ctx context.Context, written []string) (to []esi.MailRecipient, refusal string, err error) {
	if len(written) > 2*maxRecipients { // each can stand there with and without its kind
		return nil, tooManyRecipients, nil
	}
	names := make([]string, len(written))
	for i, w := range written {
		names[i], _ = readAddress(w)
	}
	var ids esi.UniverseIDs
	if err := app.deps.PostESIPublic(ctx, "/universe/ids/", recipientNames(names...), &ids); err != nil {
		return nil, "", err
	}
	kinds := []struct {
		kind    string
		entries []esi.UniverseIDEntry
	}{{"character", ids.Characters}, {"corporation", ids.Corporations}, {"alliance", ids.Alliances}}
	var unknown []string
	for _, w := range written {
		name, wanted := readAddress(w)
		var found []esi.MailRecipient
		var choices []string
		for _, k := range kinds {
			at := slices.IndexFunc(k.entries, func(e esi.UniverseIDEntry) bool { return strings.EqualFold(e.Name, name) })
			if at >= 0 && (wanted == "" || wanted == k.kind) {
				found = append(found, esi.MailRecipient{RecipientID: k.entries[at].ID, RecipientType: k.kind})
				choices = append(choices, address(k.entries[at].Name, recipientKinds[k.kind]))
			}
		}
		switch {
		case len(found) == 0:
			unknown = append(unknown, w)
		case len(found) > 1:
			return nil, "More than one goes by the name " + name + ". Write " + strings.Join(choices, " or ") + " to say which you mean.", nil
		case !slices.Contains(to, found[0]):
			to = append(to, found[0])
		}
	}
	if len(unknown) > 0 {
		return nil, "No character, corporation, or alliance named " + strings.Join(unknown, " or ") + " found.", nil
	}
	if len(to) > maxRecipients {
		return nil, tooManyRecipients, nil
	}
	return to, "", nil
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
			rows = append(rows, module.SuggestItem{Name: c.Name, Label: "Contact · " + c.Kind, Value: c.Address})
		}
	}
	for _, p := range app.deps.SuggestPeople(ctx, q, recipientSuggestions) {
		p.Value = address(p.Name, p.Kind)
		if !slices.ContainsFunc(rows, func(row module.SuggestItem) bool { return strings.EqualFold(row.Value, p.Value) }) {
			rows = append(rows, p)
		}
	}
	app.deps.WriteSuggest(w, rows[:min(len(rows), recipientSuggestions)])
}
