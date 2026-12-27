package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The quick look (look.html, look.js): one pilot, corporation, alliance, item
// or killmail in the inspector of the page that names it, read from the same
// stored record its own page shows. An address names it (?look=pilot-90000001)
// and /look/pilot-90000001 serves it alone, for a page that is already open.
// ---------------------------------------------------------------------------

// lookAttackers is how many of a kill's attackers a quick look lists.
const lookAttackers = 10

// lookView is what the quick look shows. Without a Key it is closed.
type lookView struct {
	Key            string
	CloseHref      string // the page without it
	Href, Page     string // its own page, and what the link to it says
	Pic, Name, Sub string
	State          string // of its record: "ready", "loading", or neither

	Pilot       *pilotView
	Corporation *corporationPageView
	Alliance    *alliancePageView
	Item        *lookItem
	Kill        *killPageView
	Record      *pilotIntelView
}

type lookItem struct {
	Price, PriceNote string // "" when nothing prices it
	Stats            *itemsheet.ItemStatsView
	Bonuses          []itemsheet.BonusBlock
}

// lookTarget reads a quick look's key: what it is, which one, and the address
// of its own page, "" for a key that names nothing.
func lookTarget(key string) (kind string, id int64, href string) {
	kind, num, _ := strings.Cut(key, "-")
	id, err := strconv.ParseInt(num, 10, 64)
	if err != nil || id <= 0 {
		return "", 0, ""
	}
	num = strconv.FormatInt(id, 10)
	switch kind {
	case "pilot":
		return kind, id, "/pilot/?character=" + num
	case "corporation":
		return kind, id, "/corporation/?corporation=" + num
	case "alliance":
		return kind, id, "/alliance/?alliance=" + num
	case "item":
		return kind, id, "/items/type/" + num + "/"
	case "kill":
		return kind, id, "/intel/kill/" + num + "/"
	}
	return "", 0, ""
}

// pageLook is the quick look a page's address asks for. It is never nil: a
// page without one gets the closed pane that look.js opens.
func (app *Application) pageLook(r *http.Request) *lookView {
	q := r.URL.Query()
	v := app.loadLook(r.Context(), q.Get("look"))
	if v == nil {
		v = &lookView{}
	}
	q.Del("look")
	v.CloseHref = (&url.URL{Path: r.URL.Path, RawQuery: q.Encode()}).String()
	return v
}

// handleLook is GET /look/{key}.
func (app *Application) handleLook(w http.ResponseWriter, r *http.Request) {
	v := app.loadLook(r.Context(), chi.URLParam(r, "key"))
	if v == nil {
		http.NotFound(w, r)
		return
	}
	app.kickNameResolve()
	app.RenderFragment(w, "look.html", "look-body", v)
}

// loadLook builds a quick look from stored rows, nil when the key names
// nothing we have.
func (app *Application) loadLook(ctx context.Context, key string) *lookView {
	kind, id, href := lookTarget(key)
	names := app.newKillNames(ctx)
	v := &lookView{Key: key, Href: href, Page: "Full " + kind + " page", State: "ready"}
	switch kind {
	case "pilot":
		v.Pilot = app.loadPilotView(ctx, id)
		v.Record = app.pilotRecord(ctx, id, v.Pilot.Name)
		v.State, v.Pic, v.Name = v.Pilot.State, v.Pilot.PortraitURL, v.Record.Name
	case "corporation":
		c := app.loadCorporationView(ctx, id)
		v.Corporation, v.State, v.Pic, v.Name, v.Sub = c, c.State, c.LogoURL, c.Name, c.Ticker
		if v.Name == "" {
			v.Name = names.corp(id)
		}
		v.Record = app.orgRecord(ctx, kind, id)
	case "alliance":
		a := app.loadAllianceView(ctx, id)
		v.Alliance, v.State, v.Pic, v.Name, v.Sub = a, a.State, a.LogoURL, a.Name, a.Ticker
		if v.Name == "" {
			v.Name = names.alliance(id)
		}
		v.Record = app.orgRecord(ctx, kind, id)
	case "item":
		sh := app.loadItemSheet(ctx, id)
		if sh == nil {
			return nil
		}
		v.Name, v.Sub, v.Pic = sh.Name, sh.GroupName, eveimg.TypeIcon(id, 64)
		if sh.CategoryID == itemsheet.CategoryShip || sh.CategoryID == itemsheet.CategoryStructure {
			v.Pic = eveimg.TypeRender(id, 128)
		}
		v.Item = &lookItem{Stats: app.buildItemBasicStatsFromSheet(ctx, id, sh, nil), Bonuses: sh.Bonuses}
		if v.Item.Stats != nil {
			v.Item.Stats.Full = true
		}
		if res, err := app.AppraiseLines(ctx, []module.AppraisalLine{{TypeID: id, Quantity: 1}}); err != nil {
			logging.Errorf("look: price %d: %v", id, err)
		} else if len(res.Lines) == 1 && res.Lines[0].Priced {
			v.Item.Price = humanize.ISKCompact(res.Lines[0].UnitPrice)
			v.Item.PriceNote = variationPriceNote(res.Lines[0], time.Now())
		}
	case "kill":
		k, err := app.queries.GetPublicKill(ctx, id)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				logging.Errorf("look: kill %d: %v", id, err)
			}
			return nil
		}
		p := app.killPageFor(ctx, names, k)
		p.Attackers = p.Attackers[:min(len(p.Attackers), lookAttackers)]
		v.Kill, v.Page, v.Name, v.Pic = p, "Full killmail", p.Row.ShipName, eveimg.TypeRender(p.Row.ShipTypeID, 128)
		v.Sub = p.Row.Time.UTC().Format("2006-01-02 15:04") + " UTC"
		if p.ShipGroup != "" {
			v.Sub = p.ShipGroup + " · " + v.Sub
		}
	default:
		return nil
	}
	return v
}

// orgRecord is a corporation's or an alliance's last 90 days. What it flies
// and where is left to its killboard: for a large alliance that takes seconds
// to add up.
func (app *Application) orgRecord(ctx context.Context, kind string, id int64) *pilotIntelView {
	st, err := app.queries.GetKillEntityStats(ctx, db.GetKillEntityStatsParams{Kind: kind, EntityID: id, Since: time.Now().Add(-pilotIntelWindow)})
	if err != nil {
		logging.Errorf("look: %s %d kills: %v", kind, id, err)
	}
	v := &pilotIntelView{Kills: st.Kills, Solo: st.Solo, Losses: st.Losses, Any: st.Kills+st.Losses > 0, Uncounted: err != nil}
	v.setISK(st.IskKilled, st.IskLost)
	return v
}
