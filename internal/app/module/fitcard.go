package module

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// FitCard is one fit on any page that lists fits. The "fitcard" partial
// draws it and FitBrowser narrows and sorts a list of them (FRONTEND.md,
// "Fit lists"). A page fills in what it knows; the card leaves out the
// rest.
type FitCard struct {
	ID         int64
	Name       string
	URL        string // where the name leads
	Ship       string
	ShipTypeID int64
	Hull       string // the hull's class: Frigate, Logistics, Citadel, …
	Kind       string // FitKindShip or FitKindStructure
	Updated    time.Time

	// The line under the ship: whichever of these a page has.
	Role        string // its part in the fleet
	DoctrineID  int64
	Doctrine    string
	DoctrineURL string
	Category    string
	By          string // a public fit's author
	Mine        bool
	Saved       string // where the reader's own fit is saved, one of FitSaved…
	Note        string

	Figures *FitFigures // a public fit's rating, views and price

	// Tags are the fit's tags; Browser turns them into TagLinks.
	Tags     []string
	TagLinks []FilterChoice

	// Contents lists what the fit holds. ListFitContents fills it for
	// the cards a page shows, from Doc or else from the stored Items.
	Contents fitview.FitContents
	Doc      *fitview.FitDoc
	Items    string
	// Modules is its lower-case module and charge names, one per line,
	// for the with and without module filters.
	Modules string

	// What can be done with it. A blank address leaves the link out.
	OpenURL string // opens it in the fitting tool
	PageURL string // its public page
	ShopURL string // its shopping list
	PlanURL string // a training plan for it
	Delete  *FitDelete
	Add     *FitAdd // in place of OpenURL while picking fits for a doctrine
	AddURL  string  // opens the page's FitAddWindow for this fit

	// Pick names the fit to a doctrine's add form: "local:12" for one of
	// the reader's own, "eve:90000001:5" for one saved in game, "copy:7" for
	// another doctrine's, "public:3" for somebody else's.
	Pick string
}

// Where a fit of the reader's own is saved, as My Loadouts words it.
const (
	FitSavedHere   = "EveSynapse"
	FitSavedPublic = "Public"
	FitSavedEVE    = "EVE account"
)

// Key tells a page's cards apart: a saved fit and an in-game one can
// carry the same number.
func (c FitCard) Key() string {
	if c.Saved == FitSavedEVE {
		return "eve-" + strconv.FormatInt(c.ID, 10)
	}
	return strconv.FormatInt(c.ID, 10)
}

// FitFigures are the figures of a public fit.
type FitFigures struct {
	Stars  float64
	Rated  int64 // how many rated it
	Views  int64
	Price  string // "" while unknown
	Amount float64
}

// FitDelete is a card's delete button: the saved fit and where to land.
type FitDelete struct {
	ID     int64
	Next   string
	Public bool
}

// FitAdd is a card's form that copies the fit into a doctrine.
type FitAdd struct {
	Action string // where it posts
	Next   string // the page to come back to
	Roles  []string
}

// DoctrineChoices are the doctrines of one owner a reader can add fits to.
type DoctrineChoices struct {
	Owner     string
	Doctrines []NamedChoice
}

// FitAddWindow is the window that copies a fit of the page into a doctrine
// the reader keeps (the "fitadd" partial). A page has one, and each card's
// button says which fit it is for.
type FitAddWindow struct {
	Owners []DoctrineChoices
	Roles  []string
	Next   string   // the page to come back to
	Fit    *FitCard // the fit the address asks for, without JavaScript
}

// OfferDoctrines puts the add button on each card of the page at self and
// returns the window it opens, nil when there is no doctrine to add to.
// asked is the page's "add" value.
func OfferDoctrines(cards []FitCard, to []DoctrineChoices, roles []string, self, asked string) *FitAddWindow {
	if len(to) == 0 {
		return nil
	}
	window := &FitAddWindow{Owners: to, Roles: roles, Next: self}
	join := "?"
	if strings.Contains(self, "?") {
		join = "&"
	}
	for i := range cards {
		c := &cards[i]
		c.AddURL = self + join + url.Values{"add": {c.Pick}}.Encode() + "#fit-add"
		if c.Pick == asked {
			window.Fit = c
		}
	}
	return window
}

// ListFitContents fills in what each card's fit holds, in one pass.
func ListFitContents(ctx context.Context, b *fitview.Builder, cards []FitCard) {
	docs := make([]*fitview.FitDoc, len(cards))
	for i := range cards {
		docs[i] = cards[i].Doc
		if docs[i] == nil && cards[i].Items != "" {
			docs[i] = ReadFitDoc(cards[i].Items, cards[i].Name)
		}
	}
	for i, contents := range b.FitContents(ctx, docs) {
		cards[i].Contents = contents
	}
}

// NameFitShips names each card's ship and its class, given the lookup of
// type names, in one read of each.
func NameFitShips(ctx context.Context, typeNames func(context.Context, []int64) map[int64]string, q *db.Queries, cards []FitCard) {
	ids := make([]int64, len(cards))
	for i, c := range cards {
		ids[i] = c.ShipTypeID
	}
	names := typeNames(ctx, ids)
	for i := range cards {
		if cards[i].Ship = names[ids[i]]; cards[i].Ship == "" {
			cards[i].Ship = "Type #" + IDString(ids[i])
		}
	}
	NameFitHulls(ctx, q, cards)
}

// The two kinds of hull a fit can have, as an address names them.
const (
	FitKindShip      = "ships"
	FitKindStructure = "structures"
)

// NameFitHulls names the class of each card's hull, its group in the
// game's data, and whether it is a ship or a structure.
func NameFitHulls(ctx context.Context, q *db.Queries, cards []FitCard) {
	seen := map[int64]bool{}
	var ids []int64
	for _, c := range cards {
		if c.ShipTypeID != 0 && !seen[c.ShipTypeID] {
			seen[c.ShipTypeID] = true
			ids = append(ids, c.ShipTypeID)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := q.ListTypeGroupNames(ctx, ids)
	if err != nil {
		logging.Errorf("fit list: ship classes: %v", err)
		return
	}
	class, kind := map[int64]string{}, map[int64]string{}
	for _, row := range rows {
		class[row.TypeID], kind[row.TypeID] = row.Name, FitKindShip
		if row.CategoryID == itemsheet.CategoryStructure {
			kind[row.TypeID] = FitKindStructure
		}
	}
	for i := range cards {
		// A hull the game's data does not know counts as a ship.
		cards[i].Hull, cards[i].Kind = class[cards[i].ShipTypeID], cmp.Or(kind[cards[i].ShipTypeID], FitKindShip)
	}
}

// ReadFitDoc decodes a stored fit; nil when it cannot be read.
func ReadFitDoc(itemsJSON, name string) *fitview.FitDoc {
	var doc fitview.FitDoc
	if json.Unmarshal([]byte(itemsJSON), &doc) != nil {
		return nil
	}
	doc.Name = name
	return &doc
}

// PublicFitCardOf is one public fit as a card.
func PublicFitCardOf(row db.ListPublicFitsRow, userID int64) FitCard {
	id := strconv.FormatInt(row.ID, 10)
	card := FitCard{
		ID: row.ID, Name: row.Name, Ship: row.ShipName, ShipTypeID: row.ShipTypeID, Hull: row.Hull,
		By: row.AuthorName, Mine: userID > 0 && row.UserID == userID, Updated: row.UpdatedAt,
		URL: PublicFitsPath + "fit/" + id + "/", Doc: ReadFitDoc(row.ItemsJson, row.Name),
		Figures: &FitFigures{Views: row.ViewCount, Amount: row.TotalPrice},
	}
	card.PageURL = card.URL
	if card.Mine {
		// A public fit is a saved fit made public: the author's own
		// opens, and adds to a doctrine, as one of their saved fits.
		card.OpenURL = "/fittings/?local=" + id
		card.Pick = "local:" + id
	} else {
		card.OpenURL = "/fittings/?public=" + id
		card.Pick = "public:" + id
	}
	if row.TotalPrice > 0 {
		card.Figures.Price = esi.FormatISK(row.TotalPrice) + " ISK"
	}
	if row.RatingCount > 0 {
		card.Figures.Stars = float64(row.RatingSum) / float64(row.RatingCount)
		card.Figures.Rated = row.RatingCount
	}
	if card.Ship == "" {
		card.Ship = "Type #" + strconv.FormatInt(row.ShipTypeID, 10)
	}
	if card.Doc != nil {
		card.Doc.ShipTypeID = row.ShipTypeID
		card.Tags = card.Doc.Tags
	}
	return card
}
