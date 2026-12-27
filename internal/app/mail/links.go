package mail

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/evelink"
	"evesynapse/internal/logging"
)

// A mail links to things in the game. The links themselves never
// render (htmlsanitize drops every <a> in player-written text and shows
// only its text), so what they lead to is listed under the mail, each
// under the name we know it by, whatever the sender called it.

// mailLink is one thing a mail links to that has a page here.
type mailLink struct {
	Kind  string // item | character | corporation | alliance | place | kill
	ID    int64
	Name  string
	Place module.PlaceRef
}

// mailFit is a fitting linked in a mail, ready for the fitting tool.
type mailFit struct {
	Ship   string
	ShipID int64
	EFT    string
}

// maxMailFits and maxMailLinks bound how many fittings and how many
// other things one mail can list.
const (
	maxMailFits  = 20
	maxMailLinks = 40
)

// collectFits reads the fittings a mail links to.
func (app *mod) collectFits(ctx context.Context, links []evelink.Link) []mailFit {
	var fits []mailFit
	for _, l := range links {
		if !l.Is("fitting") {
			continue
		}
		if f, ok := app.fitFromDNA(ctx, l.Payload); ok {
			fits = append(fits, f)
			if len(fits) >= maxMailFits {
				break
			}
		}
	}
	return fits
}

// The types the game uses to say what kind of thing a link shows.
const (
	eveTypeCorporation = 2
	eveTypeAlliance    = 16159
)

// eveTypeCharacter reports the types of a character: one per bloodline
// and the later shared one.
func eveTypeCharacter(typeID int64) bool {
	return typeID >= 1373 && typeID <= 1386 || typeID == 34574
}

// collectLinks reads the other things a mail links to. What we have no
// name or no page for is left out.
func (app *mod) collectLinks(ctx context.Context, links []evelink.Link) []mailLink {
	var out []mailLink
	var killIDs []int64
	for _, l := range links {
		if len(out) >= maxMailLinks {
			break
		}
		if id, ok := l.KillID(); ok {
			killIDs = append(killIDs, id)
			out = append(out, mailLink{Kind: "kill", ID: id})
			continue
		}
		typeID, id, ok := l.Shown()
		switch {
		case !ok:
		case id == 0:
			out = append(out, mailLink{Kind: "item", ID: typeID})
		case eveTypeCharacter(typeID):
			out = append(out, mailLink{Kind: "character", ID: id, Name: app.deps.DisplayCharacter(ctx, id)})
		case typeID == eveTypeCorporation:
			out = append(out, mailLink{Kind: "corporation", ID: id, Name: app.deps.CorpDisplayName(ctx, id)})
		case typeID == eveTypeAlliance:
			out = append(out, mailLink{Kind: "alliance", ID: id, Name: app.deps.AllianceDisplayName(ctx, id)})
		default:
			if place := app.deps.LinkPlace(ctx, id, app.deps.EconLocationTitle(ctx, id)); place.SystemID+place.StationID+place.StructureID > 0 {
				out = append(out, mailLink{Kind: "place", ID: id, Name: place.Name, Place: place})
			}
		}
	}

	ships := map[int64]int64{}
	if len(killIDs) > 0 {
		kills, err := app.queries.ListPublicKillsByID(ctx, killIDs)
		if err != nil {
			logging.Errorf("mail: linked kills: %v", err)
		}
		for _, k := range kills {
			ships[k.KillmailID] = k.ShipTypeID
		}
	}
	var typeIDs []int64
	for _, l := range out {
		switch l.Kind {
		case "item":
			typeIDs = append(typeIDs, l.ID)
		case "kill":
			typeIDs = append(typeIDs, ships[l.ID])
		}
	}
	names := app.deps.CachedTypeNames(ctx, typeIDs)
	for i := range out {
		switch l := &out[i]; l.Kind {
		case "item":
			l.Name = names[l.ID]
		case "kill":
			l.Name = names[ships[l.ID]]
		}
	}
	return slices.DeleteFunc(out, func(l mailLink) bool { return l.Name == "" })
}

// fitFromDNA turns EVE's fitting string (ship type, then
// type;count pairs) into EFT text the fitting tool imports.
func (app *mod) fitFromDNA(ctx context.Context, dna string) (mailFit, bool) {
	parts := strings.Split(strings.Trim(dna, ":"), ":")
	if len(parts) == 0 {
		return mailFit{}, false
	}
	shipID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || shipID <= 0 {
		return mailFit{}, false
	}
	ship := app.deps.TypeName(ctx, shipID)
	var b strings.Builder
	fmt.Fprintf(&b, "[%s, Fit from mail]\n", ship)
	for _, p := range parts[1:] {
		idText, countText, _ := strings.Cut(p, ";")
		id, err := strconv.ParseInt(strings.TrimSuffix(idText, "_"), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		count, _ := strconv.Atoi(countText)
		if count <= 0 {
			count = 1
		}
		name := app.deps.TypeName(ctx, id)
		if count == 1 {
			b.WriteString(name + "\n")
		} else {
			fmt.Fprintf(&b, "%s x%d\n", name, count)
		}
	}
	return mailFit{Ship: ship, ShipID: shipID, EFT: b.String()}, true
}

// replyHref and forwardHref open the compose page filled in for an
// answer to, or a copy of, the open mail; back returns to it after
// sending.
func replyHref(charID int64, d *mailDetail, back string) string {
	v := url.Values{}
	v.Set("character", strconv.FormatInt(charID, 10))
	v.Set("to", d.ReplyTo)
	v.Set("subject", prefixSubject("Re: ", d.Subject))
	v.Set("back", back)
	return "/mail/compose/?" + v.Encode()
}

func forwardHref(charID int64, d *mailDetail, plain, back string) string {
	v := url.Values{}
	v.Set("character", strconv.FormatInt(charID, 10))
	v.Set("subject", prefixSubject("Fwd: ", d.Subject))
	v.Set("body", "\n\n-------- Forwarded mail --------\nFrom: "+d.From+"\nDate: "+d.Date+"\nSubject: "+d.Subject+"\n\n"+plain)
	v.Set("back", back)
	return "/mail/compose/?" + v.Encode()
}

func prefixSubject(prefix, subject string) string {
	if strings.HasPrefix(strings.ToLower(subject), strings.ToLower(prefix)) {
		return subject
	}
	return prefix + subject
}

// safeBack keeps a return path on the mail pages only.
func safeBack(back string) string {
	if strings.HasPrefix(back, "/mail/") && module.IsLocalPath(back) {
		return back
	}
	return ""
}
