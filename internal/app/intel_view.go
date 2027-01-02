package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/humanize"
)

// ---------------------------------------------------------------------------
// Intel views: a pick of channels and systems (feedPick), kept as its query
// string. An account names some on the feed, its quick views, and picks one
// for the workbench there or in the workbench's settings.
//
// The workbench's view narrows its threads, activity log and map alike. It is
// in the page's address, which every link of the page and its live poll carry
// on, so what the page says and what it shows stay the same thing, each tab
// has its own, and a workbench opened afresh shows everything. The tab hands
// it to links from other pages (app.js, carryView). The feed's picks are
// apart from it.
// ---------------------------------------------------------------------------

// intelViewsConfigID is where an account's quick views are kept.
const intelViewsConfigID = "intel_views"

// intelView is a view an account saved.
type intelView struct {
	Name string `json:"name"`
	Pick string `json:"pick"`
}

func (v intelView) savedName() string { return v.Name }

// pickOf reads a view's query string, as far as its reader can see it now.
func (app *Application) pickOf(ctx context.Context, query string, channels []accessChannel) feedPick {
	q, _ := url.ParseQuery(query)
	return app.readFeedPick(ctx, q, channels)
}

// pickWords says what a pick shows: "Home Intel, 2 systems". It is empty for
// everything.
func (app *Application) pickWords(ctx context.Context, channels []accessChannel, p feedPick) string {
	var parts []string
	switch n := len(p.Channels); n {
	case 0:
	case 1:
		parts = append(parts, p.from(channels)[0].Name)
	default:
		parts = append(parts, humanize.Plural(n, "channel"))
	}
	switch n := len(p.Systems); n {
	case 0:
	case 1:
		parts = append(parts, app.newKillNames(ctx).system(p.Systems[0]).Name)
	default:
		parts = append(parts, humanize.Plural(n, "system"))
	}
	if p.Character > 0 {
		parts = append(parts, app.newKillNames(ctx).character(p.Character))
	}
	return strings.Join(parts, ", ")
}

// savedFeedViews are the account's quick views on the feed, with the chip
// that saves the picks in force.
func (app *Application) savedFeedViews(ctx context.Context, channels []accessChannel, p feedPick) module.SavedViews {
	v := module.SavedViews{Label: "Quick views", One: "quick view", Path: "/intel/views", Shown: p.values()}
	if p.On() {
		v.Save = "+ Save as a quick view"
	}
	for _, s := range savedList[intelView](ctx, app, app.userID(ctx), intelViewsConfigID) {
		v.Views = append(v.Views, module.NavLink{Label: s.Name, Href: "/intel/feed/?" + s.Pick,
			Active: p.On() && app.pickOf(ctx, s.Pick, channels).query() == p.query()})
	}
	return v
}

// handleIntelViewSave is POST /intel/views: the feed's picks, under a name.
func (app *Application) handleIntelViewSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pick := app.postedPick(r)
	if name := savedName(r.PostFormValue("name")); name != "" && pick.On() &&
		saveNamed(ctx, app, app.userID(ctx), intelViewsConfigID, intelView{Name: name, Pick: pick.query()}) {
		app.flash(ctx, "“"+name+"” is saved. The Intel Workbench lists it too.")
	}
	http.Redirect(w, r, pick.href("/intel/feed/"), http.StatusSeeOther)
}

// handleIntelViewDelete is POST /intel/views/delete.
func (app *Application) handleIntelViewDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dropNamed[intelView](ctx, app, app.userID(ctx), intelViewsConfigID, savedName(r.PostFormValue("name")))
	http.Redirect(w, r, app.postedPick(r).href("/intel/feed/"), http.StatusSeeOther)
}

// postedPick is the pick a form says, in its own fields or as one view's
// query string.
func (app *Application) postedPick(r *http.Request) feedPick {
	ctx := r.Context()
	channels := app.accessibleChannels(ctx, app.intelIdentity(ctx))
	if view := r.PostFormValue("view"); view != "" {
		return app.pickOf(ctx, view, channels)
	}
	return app.readFeedPick(ctx, r.PostForm, channels)
}

// --- The workbench's view ---

// workbenchPick is the view an address puts the workbench on. One of
// channels its reader can no longer read gives way to everything.
func (app *Application) workbenchPick(ctx context.Context, q url.Values, channels []accessChannel) feedPick {
	if p := app.readFeedPick(ctx, q, channels); !p.Lost {
		return p
	}
	return feedPick{}
}

// Workbench is the address of a report on the workbench, or of its list for
// 0, under the picks.
func (p feedPick) Workbench(report int64) string {
	path := "/intel/workbench/"
	if report > 0 {
		path += module.IDString(report) + "/"
	}
	return path + p.Search()
}

// Search is what the picks add to an address, "" for everything.
func (p feedPick) Search() string {
	if !p.On() {
		return ""
	}
	return "?" + p.query()
}

// workbenchScope is the view the workbench's list pane is on, and the ways to
// another.
type workbenchScope struct {
	Words   string               // what it shows, "" for everything
	Choices []module.OptionGroup // the quick list, each choice a view's query string
	Filters []module.FilterRow   // the settings' channels and systems
}

func (app *Application) workbenchScope(ctx context.Context, channels []accessChannel, p feedPick) workbenchScope {
	v := workbenchScope{Words: app.pickWords(ctx, channels, p)}
	quick := module.OptionGroup{Label: "Quick views"}
	for _, s := range savedList[intelView](ctx, app, app.userID(ctx), intelViewsConfigID) {
		if saved := app.pickOf(ctx, s.Pick, channels); saved.On() {
			quick.Opts = append(quick.Opts, module.Option{Value: saved.query(), Label: s.Name + ": " + app.pickWords(ctx, channels, saved)})
		}
	}
	all := module.Options{{Value: feedPick{}.query(), Label: "All intel"}}
	v.Choices = []module.OptionGroup{{Opts: all}, quick}
	v.Filters, _ = app.feedFilters(ctx, channels, p)
	for i := range v.Filters {
		row := &v.Filters[i]
		// Nothing ticked is all of them, so the form needs no choice for it.
		row.Any, row.AnyURL = "", ""
		group := module.OptionGroup{Label: row.Title}
		for _, c := range row.Choices {
			q := feedPick{}.values()
			q.Set(row.Key, c.Value)
			group.Opts = append(group.Opts, module.Option{Value: q.Encode(), Label: c.Label})
		}
		v.Choices = append(v.Choices, group)
	}
	now, listed := p.query(), false
	for i := range v.Choices {
		v.Choices[i].Opts = v.Choices[i].Opts.Pick(now)
		listed = listed || v.Choices[i].Opts.Has(now)
	}
	if !listed {
		v.Choices[0].Opts = append(v.Choices[0].Opts, module.Option{Value: now, Label: v.Words, Selected: true})
	}
	return v
}

// handleWorkbenchView is POST /intel/workbench/view: to the workbench under
// the view picked from its quick list or its settings, or under none. With a
// name it is also saved as a quick view.
func (app *Application) handleWorkbenchView(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pick := app.postedPick(r)
	if r.PostForm.Has("clear") {
		pick = feedPick{}
	}
	name := savedName(r.PostFormValue("name"))
	switch {
	case pick.Unknown != "":
		app.flash(ctx, "No system is called “"+pick.Unknown+"”.")
	case name == "" || !pick.On():
	case app.sessionIsDemo(ctx):
		app.flash(ctx, demoWriteNotice)
	default:
		saveNamed(ctx, app, app.userID(ctx), intelViewsConfigID, intelView{Name: name, Pick: pick.query()})
	}
	report, _ := strconv.ParseInt(r.PostFormValue("report"), 10, 64)
	http.Redirect(w, r, pick.Workbench(report), http.StatusSeeOther)
}
