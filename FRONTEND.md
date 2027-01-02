# EveSynapse front end

How the browser side of EveSynapse works, for anyone changing it.
The short version: the server renders finished HTML, JavaScript
only ever *enhances* it, and there is no build step. If you are
looking for the framework, this document is it, the conventions
below are the framework, and the test suite enforces the load-
bearing ones.

## Build a page

A page is made of shared pieces, and every piece already knows what it
becomes on a phone. You say what goes on the page; the pieces decide when
to stack, wrap or turn a table into cards. A new page needs no CSS and no
JavaScript to work from 320 to 1600 pixels.

**1. Copy a page.** Save this as `internal/app/templates/notes.html`:

```html
{{define "title"}}Notes{{end}}
{{define "pagetitle"}}<h1><span class="gt">Notes</span></h1>{{end}}
{{define "pagetabs"}}{{template "sectiontabs" .}}{{end}}
{{define "content"}}
<div class="l-page">
  <div class="l-head">
    <p class="l-head-sum"><b>{{len .Notes}}</b> notes</p>
    <div class="l-head-act"><a class="btn" href="/notes/new">New note</a></div>
  </div>
  <section class="l-panel">
    <h2>Your notes</h2>
    <div class="tw">
      <table data-narrow="cards">
        <thead><tr><th>Note</th><th>Place</th><th>Written</th><th class="num" data-col="figure">Jumps</th></tr></thead>
        <tbody>
          {{range .Notes}}<tr><td>{{.Title}}</td><td>{{.Place}}</td><td>{{.Written}}</td><td class="num">{{.Jumps}}</td></tr>
          {{else}}<tr><td colspan="4">You have no notes yet.</td></tr>{{end}}
        </tbody>
      </table>
    </div>
  </section>
</div>
{{end}}
```

**2. Take the kind of page it is.** Every page is one of these. Open the
one named, and keep its order from top to bottom:

| The page | Top to bottom | Read |
|---|---|---|
| A list of the reader's own things | figures as an `.l-split.l-focus`, then the table in an `.l-panel` | orders.html |
| One thing: a pilot, a place, a fleet | `.l-subject` in an `.l-panel.l-focus`, its figures, then a panel per section, or an `.l-tabbar` over four sections or more | station.html, battle_report.html |
| A screener: many rows, a few fields | `.l-panel.l-filterbar.l-focus`, then the table in its own `.l-panel`, with chips for the filters in force and a `pager` | market_tradefinder.html |
| A search with many filters, or a list that opens what is picked | the console: filters or the list in the list pane, results or the picked one beside it | contract_search.html, skillplans.html |
| A place to run something: settings, permissions | the `owner-head` partial, then an `.l-panel` with `.l-settings` for each group of choices | corp_settings.html |
| A planner | the search (`planner-find`), what is planned with its buttons in an `.l-panel.l-focus`, the result as `.l-tiles.l-tiles--money`, then one work panel with an `.l-tabbar` for its views | planner.html, reactions_plan.html |

A page that fits none of them is usually two pages.

**3. Pick pieces.** `/dev/kit/` on the dev server shows every one at phone,
tablet and desktop width, with its markup to copy. "The kit" below is the
same list in writing. What a piece becomes without room is always the same
attribute in the same place, `data-narrow`:

| Write | On | On a phone it is |
|---|---|---|
| `data-narrow="list"` | a table | a title with its facts under it (the default) |
| `data-narrow="cards"` | a table | a framed card per row |
| `data-narrow="rows"` | a table | two or three short lines per row |
| `data-narrow="strip"` | a table | a title and one line of figures per row |
| `data-narrow="scroll"` | a table | still a table, in a box that scrolls sideways |
| `data-narrow="swipe"` | chips | one line that people swipe (the default) |
| `data-narrow="wrap"` | chips | as many lines as they need |
| `data-narrow="sheet"` | filter fields | a sheet that a Filters button opens |

**4. Serve it.** See "A page of your own, as a module" under "Adding things".

**5. Check it.** Open `/dev/kit/check`, type the page's address and press
Check this page. Then run the tests under "Checking a page".

When a page needs something no piece does, add it to the piece, as a
form or a mark in `internal/uikit`, so every page gets it. A page's own
sheet styles only what is special to its content.

## The model

- **Server-rendered, always.** Go templates produce complete
  pages. With JavaScript disabled the site still works: the nav
  is `<details>`-driven, forms submit, panels are simply
  unfolded. Every script is progressive enhancement, never a
  requirement.
- **No framework, no bundler, no TypeScript, no npm.** This is
  deliberate and settled. The deploy artifact is
  one Go binary with its core assets embedded (scheme wallpapers
  can come from the asset CDN, and the landing gallery loads from
  `cdn.evesynapse.app`), and nothing in the deploy path may depend
  on a Node toolchain or a package registry. CI runs Node only to
  execute the JS tests.
- **Precompute at ingest, never at render** applies to the front
  end too: pages read stored results and ship them as HTML or as
  a JSON payload. Client code formats and interacts; it does not
  go back to the server for data the render already had.

## The files (internal/app/static/)

- `boot.js`, a plain script in `<head>`, not deferred, so a saved
  theme/nav state applies before first paint. Dependency-free and
  tiny on purpose: every byte here delays first paint.
- `swap.js`, the persistent shell. Intercepts navigation,
  fetches the next page, replaces `#main-content`, and fires the
  lifecycle events below. The sidebar, top bar and shell survive
  across pages.
- `app.js`, shell behavior that binds once (quick jump, search
  suggestions, the modal implementation, the content-ready bus
  itself) plus the generic widget kit.
- Per-surface files, loaded only where they belong (base.html
  gates them on section/page): `fit.js` (fitting; its drag and
  drop is `fitdrag.js` and its save, share and EFT buttons are
  `fitsave.js`, which load after it and reach the editor's state and
  helpers only through `window.FitBench`, so a name they need is
  added there, and a jstest checks every name they read is
  published), `fitholo.js`
  (the hull hologram in the fitting ring: WebGL 2 over the server's
  line still, meshes, stills and mode animations baked offline
  (formats in `internal/holo`) and served
  from the binary at `/holo/`; fit.js calls `FitHolo.refresh` after
  a re-simulate, and a tactical destroyer plays the game's own
  animation from one mode to the other; the item page's 3D window
  mounts the same viewer with `FitHolo.mount`, and its mode buttons
  (`data-sim-mode`) hand it the ship in each mode), `plan.js`
  (build planner), `pi.js` (PI planner), `push.js` (notification
  settings), `home.js` (the home grid: placement, list fitting,
  Customize, the fleet filter, the Briefing pager), `map.js` (the universe map: drawn from the
  stored, content-hashed payload at `/map/universe.json`, its
  colors read from `map.css` tokens and the legend's `.sec-N`
  swatches), `mapgl.js` (`MapGL(canvas, lost, again)`: a WebGL pen that
  takes the canvas 2D calls the maps make, so each layer is written
  once and draws with either; null where WebGL is missing or slow, and
  the map then keeps its canvas, as it does when the reader turns
  "Draw with WebGL" off in the View menu; a call the pen does not know
  has to be added to it), `systemmap.js` with `systemmap.css` (the map of one
  solar system: `SystemMap(host, sys)` draws it in the modal on the
  system page, and with a third argument, the way out, as the last
  zoom level of the universe map; it opens in 2D or 3D as last left,
  or always in 2D with a fourth; a fifth makes the small still beside a
  system's name; `close()` on what it returns gives its WebGL back), and
  the surface files split out
  of app.js. A script only some visits need loads on demand with
  `EveSynapseContent.loadScript(url)`, once per page load. A page
  script gated to one page loads after the shell's first
  `content-ready`, so it runs once for the document as it stands
  and subscribes with `onReady` for later swaps (`plan.js` and
  `map.js` show the shape).
- `sw.js`, the service worker.
- CSS: `layout.css` (the layout framework: where page regions go
  and how they collapse; see "Layout" below), `style.css` (the
  core; it is at the practical size ceiling,
  so a feature with substantial styles gets its own file, linked
  in base.html after `plan.css`, see `plan.css`,
  `tradeideas.css`), `bg.css` (wallpaper and the color
  schemes), `phone.css` (what a phone changes on every page: the
  bottom bar, touch sizes), `geo.css` (generated: the sizes and
  places the `geo` template function writes). There is one theme, the
  dark one; the faction color schemes (`html[data-scheme]`) and the
  color-vision modes (`html[data-vision]`) set its tokens again.
- Every asset URL carries `?v={{.AssetVersion}}`. Cache-busting
  depends on it; never link a static file without it.

## The swap lifecycle (the part that bites)

Navigation does not reload the page. swap.js fires, in order:

1. `evesynapse:content-will-swap` on document, teardown time.
2. `#main-content` is replaced.
3. `evesynapse:content-ready` on document, with `detail.root` set
   to the new fragment.

Rules that follow from this:

- **Widgets subscribe, they don't run at parse time.** Use
  `EveSynapseContent.onReady(fn)`; `fn(root)` runs once for the
  first paint and again for every swap, with the fresh fragment
  as `root`. Initialize only what's inside `root`.
- **Initializers must be idempotent and root-scoped.** Running
  twice over the same markup must be harmless; query inside
  `root`, never the whole document, for widget elements.
- **Element bindings are safe; global ones are on you.** Listeners
  on elements inside the fragment die with it. Anything bound to
  `document`/`window`, and every timer, must be guarded against
  double-binding or torn down on `content-will-swap` (the
  countdown ticker and the page-sync loop are the worked
  examples in app.js).
  `EveSynapseContent.whileHere(window, "resize", fn)` does the
  tearing down for a listener one page needs. A listener left on
  the window keeps the whole old page in the tab's memory.
- **Shell code binds once and never re-runs**, if it needs to
  react to new content (the modal closer, the character-selector
  pruner), it listens for the lifecycle events itself.
- A dialog open inside content being swapped out closes with it.
- **The swapper never strands a page without its assets.** A
  swap adopts the incoming page's stylesheet and any page
  scripts the shell hasn't loaded (in document order, against
  the swapped-in content, before content-ready), and prunes the
  stylesheet again when a later page doesn't carry it. Only an
  asset that fails to load falls back to a full navigation,
  plus the pages whose JS holds state (the fitting simulator
  and saved fits always load whole regardless). That's what
  makes per-surface files safe: gate the file in base.html and
  the swap brings it along.

## The common pieces

Everything below already exists. Use these; don't build a
second one. Markup contracts are the whole API, if you change
one side, the other side and its tests change in the same
commit.

### Modal

A window over the page is one of three:

| It is | Use |
| --- | --- |
| a form, a list or details the page already holds | a `.modal-backdrop` around a `.modal`, below |
| a question before something is lost | `data-confirm`, or `EveSynapseContent.ask` from a script |
| a card image to pass on | the share dialog |

**A window of the page's own.** Render the `.modal-backdrop` hidden.
A button or link with `data-open-modal="<id>"` opens it; a script drives
it through `EveSynapseModal`:

- `open(el, {onClose, focus})`, shows the backdrop in the
  browser's top layer (manual popover, so the blur covers top
  bar and sidebar), captures focus and moves it in.
  `focus: false` opts out.
- `close(el)`, `isOpen(el)`, close returns focus to whatever
  had it; `onClose` runs on every close, however it came.
- Backdrop click, any `[data-close-modal]` inside, or Escape
  closes the topmost. Dialogs inside swapped-out content close
  with the swap.
- A window that holds a form must open without JavaScript too. Write the
  opener as a link, `<a href="#<id>" data-open-modal="<id>">`, and the
  close button as `<a class="modal-close" href="#<the form>"
  data-close-modal>`. The Build Planner's two windows are the worked
  example.

**A question.** A form with `data-confirm="Delete this basket? Its value
history goes with it."` asks before it submits: the first question is the
title, the rest is the sentence under it, and the pressed button's own words
go on the button that goes ahead. `EveSynapseContent.ask({title, text, yes,
no}, go)` asks from a script and runs `go` on yes only. No has the focus, and
Escape or a click outside means no. Ask only when something is lost for good.
Never `window.confirm`.

A window with no backdrop (the fitting modelers, manual popovers)
closes on a click outside it and stops that click, so a missed
close never also presses what lies behind. On touch screens
`.modal-close` is a 2.75rem tap target (phone.css, touch band).

### Share dialog

One dialog for passing a card image on: `templates/sharecard.html`
(`{{template "sharecard" .}}` with a `module.ShareCard`). It shows
the card's preview, loaded only when the dialog first opens, with
the link's full address in a read-only box with its Copy URL button,
then Copy image, Download and the device's own share sheet (the
copy image and share buttons show only where the browser supports
them). It is a native `<dialog>`. Any element with
`data-share-card="{id}"` opens it; an opener may carry
`data-share-image`, `data-share-link`, `data-share-download` and
`data-share-name` to point the dialog at another card (the
fitting tool does, once a fit has a page). The address box is
filled from the link when the dialog opens or is pointed at another
card, and hidden while it has none.
Card routes answer
`?download=1` with an attachment disposition.

### Tabs

A strategy/tabbed block is a `[data-tabs]` container whose
tablist renders `hidden` and whose panels, `role="tabpanel"`,
each with an `id`, each tab a `role="tab"` button with
`aria-controls` naming its panel and `id="<panel>-tab"`, all
render stacked under their own headings. That's the no-JS page.
JS unhides the list, shows one panel at a time, and adds
`.tabs-on` to the container so CSS can drop the per-panel
headings. Arrow keys move along the list; a URL hash naming a
panel, or anything inside one, opens it. The trade-ideas page and
home module are the worked example. The build planner's views use it
too: a script that replaces the block with the tabs in it fires
`evesynapse:content-ready` for the new block, and the picked tab stays
open.

A tab the reader picked stays open while the page's path stays the
same: for another corporation, character or page of rows. Where the
server picks the tab from the address or a form, write
`data-tabs="served"` and its choice wins. PI Planner is the worked
example.

**Link tabs** split one page into tabs that can be shared. Build a
`*pageTabs` with `buildPageTabs` (core_pagetabs.go): the tabs in
order, each present only when it has something to show, the first
being the page's default. Render the bar with
`{{template "ui-tabbar" $tabs}}` (sectiontabs.html) and each panel
as `{{with $tabs.Panel "key"}}<div {{template "ui-tabpanel" .}}>…</div>{{end}}`.
Each tab is a link to `?tab=<key>` (the first has no parameter, and the
page's own address may carry others), the server renders every panel and hides all but the chosen one, so the
page works with JS off and a shared link opens on its tab. app.js
switches panels in place with no reload and writes the tab's address
into the location bar. An in-page link carrying `data-tab-open="<panel-id>"`
(with the tab's `?tab=<key>` address as its `href` for no-JS) switches
to that panel in place too. A page with one tab renders no bar and plain
panels. Links that page a section inside a tab, or change its chart
range, should name the tab or let the server infer it (the item
page's `layoutTabs` does both). The bar is `.l-tabbar` (style.css):
display-face capitals over a hairline, the shown tab underlined in
the accent, scrolling sideways when it overflows, faded at an end with more past
it. The fitting tool's
Fit / Browse tabs wear the same class. The item page
(`itemTypeDetail.layoutTabs`, items_tabs.go) is the worked example:
its Overview leads with what that kind of item is looked up for.

When the views are heavy, the server renders only the one asked for.
The bar is then a plain `<nav class="l-tabbar">` of links to
`?tab=<key>`, with `aria-current="page"` on the shown one and
`data-land-target` naming the bar, so a switch lands back on it. A
battle report (battle_report.html) is the worked example. It has no tab
roles: those are for panels that are all on the page.

### Switches (`.l-seg`)

`.l-seg` (layout.css) is the one switch: a joined box, as tall as a
field, for a few choices of which one is always on. Views, time windows,
listing states and local panels all use it. It is lit from above like the
landing page's buttons: the box is glass, and the pick is filled with
`--accent`, running to the box's edges, with its text in `--on-accent`. A
count goes in a `.cnt`: it gets its parentheses there (in a tab bar and a
chip too) and stays in the words' face, so both share a line.

- **Links:** `{{template "switch" (switchOf "Time shown" .Spans)}}`
  (framework_parts.html) draws it from a `[]module.NavLink`: the address,
  the words, a count when there is one, and which one is active. The words
  in `switchOf` are its name for screen readers; a page's own classes can
  follow the list. For a fixed list of choices, `module.Options` holds
  them and its `Links` makes the row.
- **Panels on the page:** `<div class="l-seg" role="tablist" data-tabs
  hidden>` around `<button role="tab" aria-selected="true|false"
  aria-controls="...">` items (see "Tabs").
- **In a form:** `<label>` items around an `<input>` each, whose own box
  stays unseen. Checkboxes where several can be on, in a `role="group"`
  (Contract Search's `Item Exchange | Auctions | Couriers`); radio buttons
  where one is, in a `role="radiogroup"` (the PI Planner's `Start from`).
- **With a label:** `.seg-row > .seg-group`, with a `.seg-label` before the
  switch. Add `.seg-row--end` to put the row at the right edge.
  Market Trends and Abyssal Market are the worked examples.
- **Radio buttons** drawn by a script: `role="radiogroup"` around
  `<button role="radio" aria-checked="true|false">` items (the map).
- **Out of room:** the switches of a row stay on one line. When they no
  longer fit, app.js first brings the choices closer together. Where that
  is not enough it turns the widest into a select list that shows its
  pick, then the next widest, until they do, and more room brings the
  switch back. Switches with a name (`data-label`) fold together. The fit is measured, so write no breakpoint for it and
  nothing in the page: put the switches that belong together in one flex
  row. A list shows one choice, so where the pick alone does not say what
  it picks, `data-label="above"` or `data-label="beside"` on the switch
  (`switchOf "Split" .Links | labeled "beside"`) shows its name with the
  list. Where something else is placed on its line, `--seg-room` says how
  wide it may be (the periods over a price chart). A pick in the list
  clicks the choice itself, so its link, tab or radio button works as
  always. Without JavaScript, and where several can be on, the switch
  swipes sideways on a narrow page. Where every choice has to stay in
  sight, like over the map or the fitting tool's module search,
  `.l-seg--row` keeps the switch, on one line that scrolls inside the box
  and fades out at an end that has more.
- **Its own color on a choice:** a dot before the words (a reaction
  family, a trade strategy). The fill stays the theme's.

Two switches never touch: side by side in a toolbar they keep apart, and
straight in a panel each takes its own row.

A filter that can be off is a chip (`.fchip`), and so is a pick from a list
that grows with the reader's own data, like their tags. Sections of a page or
of a work panel are tabs (`.l-tabbar`).

### View mode (`view-mode`)

Where a page shows the same results in two ways, one button at the right
end of the row names the other: `{{template "view-mode" (viewMode "List"
$href)}}` (framework_parts.html). The name is `Grid`, `List`, `Timeline`,
`Table` or `Heatmap`, and picks its glyph (`#ico-list` in base.html).
Where the other way shows another number of results, that number follows
the address: `viewMode "List" $href 14` reads "List (14)". The
Abyssal Market, My Jobs and the Sector Heatmap are the worked examples.

### Names in a sentence (`names`)

`{{template "names" .Warming}}` writes a list of characters into a
sentence: up to three by name, more as "23 characters", which opens the
names. It is a details element, so the sentence stands in a `div`.

### Expanders (More / Less)

One mechanism for every summary/detail pair: the detail block
carries `data-wmore`, its control carries `data-expand` naming
the block's id. `data-less` on the control holds its words while
the block is open: `<button class="btn btn-quiet"
data-expand="x-more" data-less="Show fewer">Show all 40</button>`,
with the rest of a table in a second `<tbody id="x-more"
data-wmore>`. Table rows that own a detail row render their
control server-side and use the same switch. Without JS every
detail block renders open. Home widgets do not use it: a card is
exactly its cells, so it has Expand instead (below).

### Collapsible sections

Panels stay open. Only what most readers don't need folds, and it is
a `<details>`, so it works without a script: `<details class="l-group">`
in a panel or a list of filters, `<details class="l-panel">` for a panel
of its own, its title an `<h2>` in the `<summary>`. Open it from the
server when it holds something to act on. An address that names the
fold's `id` after the `#` opens it, on arrival and on the same page.

### Section tabs (the sub-nav)

A page's section tabs are `{{template "sectiontabs" .}}` in its
`pagetabs` block. base.html renders that block inside the sub-nav
bar (`.subnav`), first in main, so it docks under the top bar and
rides with it. The bar carries the section's category navigation
on one row. The active group and page have matching type and
different underline strengths. It renders the current
section's links from `sectionNav` (nav.go), the same list the
sidebar menus render from, and appears only on the section's own
pages. Never hand-write a tab strip in a page body. When tabs stop
fitting their row, app.js folds the ones that don't fit into the
strip's More disclosure: the fit is measured, the active tab never
folds, and widening restores.

In the phone band (max-width: 45rem) the shell navigates from a
fixed bottom bar instead: Home, the `bottomBarSlots` sections
(nav.go) and a Sections button opening a sheet with every section,
its groups, the character switcher and the account actions, all
derived from the same `sectionNav`. The sub-nav keeps one row
there: the group tabs step aside and the page tabs swipe sideways.
The bar and sheet live in the shell (base.html); app.js re-marks
their active section after each swap.

### Search boxes

Search inputs and character selectors share a magnifier drawn with
`--glyph`. To tint a field or select, set its background color alone.
Leave the input's left padding and the select's right padding to style.css.

Every search box is the same autocomplete widget over one
suggestion endpoint. Markup: a form whose input carries
`role="combobox"`, `aria-controls` naming a
`<ul class="suggest" role="listbox" hidden>` beside it. The
surface's JS calls `attachSuggest(input, list, endpoint,
onPick)`: the box names its feed (items, pilots, types, ..., a
pool of the one endpoint) and what a pick does (navigate, fill
a hidden id, add a row). Binding is idempotent and returns a
small handle (`{ close, fetch }`). Results arrive with no row
preselected, so `Enter` submits the typed query unless the user
moves into the list with `ArrowDown`/`ArrowUp` or picks a row
with the pointer; closing cancels any pending timer or in-flight
fetch. Without JS, or without a feed, the plain form submits
exactly as before.

A box that names its own feed needs no script: `data-suggest="<url>"`,
with `data-suggest-target="<id>"` for a hidden field that takes the
picked id, or `data-suggest-go="<parameter>"` where a pick opens the
form's own page with that parameter set. **Several names in one box** (a mail's recipients): add
`data-suggest-list`. The names are separated by commas, the suggestions
are for the one the caret is in, and a pick writes the row's `value`, or
its name. The box is the only record of what was picked, so where a name
can mean two things the feed's `value` says which: Mail writes `Signal
Works (corporation)`. A checkbox with `data-adds-to="<box id>"` puts its value in
that box and takes it out again; Mail's contact book is the worked
example.

### Quick jump

Ctrl+K opens the palette, a modal over two sources: pages,
from `quickJumpPages` in app.js (which must mirror `sectionNav`
exactly; `TestQuickJumpPagesMatchNav` enforces it), and
entities (Pages / Characters / Items / Corporations /
Alliances / Pilots) from the search endpoint, each kind with
its own target URL. Adding a page to the palette is the nav
recipe under "Adding things".

### Buttons and forms

- `.btn` is the button, and its weight says how much it matters:

  | Class | Look | Use |
  | --- | --- | --- |
  | `.btn.btn-main` | filled with the accent | the one thing the page is for, once per page or per row of work |
  | `.btn` | raised, accent edge | an ordinary action |
  | `.btn.btn-neutral` | raised, plain edge | the same action on every row of a list |
  | `.btn.btn-quiet` | flat, plain edge | a way elsewhere, an option |
  | `.btn.btn-danger` | red | deletes or ends something |

  Disabled is the native attribute / `aria-disabled`.
- A mark goes before the words: an `<svg>`, then the words in a `<span>`;
  the gap comes with them. Every CSV export wears the same one:
  `<a class="btn btn-quiet" …>{{template "csv-ico"}}<span>Export CSV</span></a>`,
  or the mark alone in a toolbar of icons, with an `aria-label`. Every
  share button wears `{{template "share-ico"}}` before its `<span>`.
- A button that navigates carries `data-href="/path"` (same-
  site paths only), CSP allows no inline handlers, so there is
  no `onclick`, ever.
- A form that needs a confirm carries `data-confirm="…"` (see
  "Modal"); it still works without JS as a plain submit.
- A filter control that should apply immediately carries
  `data-autosubmit`; its form keeps its submit button for
  no-JS readers.

### Pending names (live regions)

Pages render cache-only, so a name the app hasn't resolved yet
renders as a live region that fills itself in: the view sets a
`Pending` flag, and the template renders

```html
<span data-live-region data-poll-url="/labels/corporation-fragment?id={{.ID}}"
      data-poll-state="pending"><span class="loading-pulse"></span> Loading name…</span>
```

instead of the name. The fragment endpoints exist per kind
(character / corporation / alliance / place); a settled miss
stops polling and leaves the plain `#<id>` text. A whole page
still loading uses the same mechanism on a wrapper with the
page's own fragment URL. Once resolved, names render through
the link helpers (`charLink`, `corpLink`, …), a resolved name
is a link to its page, never bare text.

### Countdowns

Any element with `data-finish="<RFC3339>"` counts down to that
moment. The server renders the static remainder as the text,
that's the no-JS fallback and the pre-JS paint, and one shared
ticker updates all of them, stopping on will-swap and starting
on content-ready. Each tick reads every countdown in the document,
so a fragment swapped in alone joins the same ticker.

### Tables with a filter box

An `<input data-table-filter="<table id>" data-row-class="<row
class>" data-header-class="<header class>">` filters its table
client-side: rows carry a `data-search` attribute, rows whose
text misses hide, and category headers with no visible rows
hide with them (`data-header-class` is optional). The industry
pages are the worked example. This is a convenience over an
already-rendered table, never a substitute for the bounded-
read rule on big data.

### Sortable tables

Every table under `#main-content` with a `<thead>` sorts client-side on
header click via `app.js` (clicking again reverses between `ascending`
and `descending`, setting `aria-sort` on the active `<th>` so
`style.css` renders `▲`/`▼`). Cells may carry `data-sort="<raw>"` to
sort on an unformatted number; `data-sort-barrier` marks group-header
rows that never move and bound sorting to each segment; `data-nosort`
opts a table out (used when sorting must happen server-side across
paginated rows, as on Assets, Contract Search and the Industry
screeners, where the server sets `aria-sort` on the active `<th>` and
toggles `asc`/`desc` links). Adding `data-sort-asc` and `data-sort-desc`
URLs on server-sorted `<th>` cells lets the narrow card Sort picker
(`cardSortPicker` in `app.js`) navigate those server orders on phones too.

### Clickable table rows

A `<tr>` carrying `data-row-sel` and `data-sel="<href>"` (or
`.amx-trow[data-sel]`) routes clicks anywhere on the row through its
matching `<a href>` link (`initMatrixRows` in `app.js`, styled by
`layout.css`), ignoring clicks on interactive controls (`a`, `button`,
`input`, `select`, `details`, `summary`) and active text selections.
Spread Scanner, Industry Jobs, Assets, and the LP Store use it.

### Pagination (`pager`)

Reusable pagination controls live in `templates/pager.html`
(`{{template "pager" .}}` with a `*module.PageNav` from
`module.BuildPageNav`, and `module.PageWindow` for the slice bounds;
styled by `.l-pager` in `layout.css`): first, previous, `Page X of Y`,
next and last. Set `Count` ("61 types") and it reads
`61 types · page X of Y`, also on a single page (the Item Browser). Any
button that steps draws its arrow with `{{template "step-ico" "prev"}}`
("first", "prev", "next" or "last"), never a typed character, which sits
low in its button and changes size with the font.
Links carrying
`data-land-target="<id>"` tell `swap.js` to swap the new page in place
without a full reload and scroll straight to `#<id>` cleanly below any
sticky pane bar (Assets is the worked example).

To swap only one part of the page instead (a feed under its own
filters), give the part an `id` and `data-frag-root`, serve the part
from a fragment endpoint, and call `WithFragments(fragFor)` on the
`*module.PageNav`: each link then carries `data-frag-url`, and `app.js`
fetches it and replaces the `[data-frag-root]` element with the same
`id` from the response, keeping the address bar on the plain link,
which still loads the whole page with JS off. The Trends change feed
(`trends-changes`, `/market/trends/changes-fragment`) is the worked
example.

A form inside a `[data-frag-root]` that carries `data-frag-submit`
saves the same way: `app.js` posts it through fetch on submit, or half
a second after a field changes, and swaps the root with the same `id`
from the page the post redirects to. Without JS the form posts and the
page reloads. The basket page's quantity editor (`#bk-page`,
`/market/baskets/{id}/qty`) is the worked example.

### Dynamic chart range switching

Price-history range pills inside `.history-body .viz-ranges` carry
`data-no-swap`, `data-history-fragment="<fragment url>"`, and
`data-range="<key>"`. `app.js` intercepts clicks, fetches
`/market/history-fragment`, replaces only the enclosing `.history-body`
in place, updates `?range=` with `history.replaceState`, and fires
`evesynapse:content-ready` (`part: true`). Without JS, the plain `href`
still navigates to the page with `?range=`.

### Items and attributes (`ui-item`, `ui-attr-row`, `ui-resists`, `ui-item-stats`)

One look for an EVE item and its attributes on every page:
`templates/item_components.html` renders views from
`internal/itemsheet/ui.go` with the classes in
`static/item_primitives.css` (linked on every page right after
style.css). New item markup uses these; existing pages move to them
page by page, and the `fit-tip-*` rules stay until the last caller
has moved. The resist bars are SVG geometry, so they draw with JS
off.

- **`{{template "ui-item" .}}`** takes an `itemsheet.ItemRef`: icon
  (through `eveimg`, `loading="lazy"`, falling back to
  `/static/img/item.svg`), name (linked when `Href` is set), sub-line,
  quantity and tier pip. A template builds one with `itemRef` and
  chained options:
  `{{template "ui-item" (((itemRef .TypeID .Name).Sized "sm").ItemPage.Count .Qty)}}`.
  Options: `Sized` (`xs` 16px, `sm` 24px, `md` 28px default for
  table rows, `lg` 56px for inspector heads), `Link href`, `ItemPage`
  (the in-app item page), `Stepped "in"` (the link is a console level
  step, `data-l-step`), `Trunc` (one
  line with an ellipsis in a table cell or drawer), `Plain` (no icon),
  `Render` (the 3D render), `Blueprint` and `BlueprintCopy` (their own
  pictures), `Count n` ("x5" after the name),
  `CountFirst n` ("5 x" before it), `WithSub`, `Tier key` (the pip:
  `itemsheet.MetaTier(group).Key`: t2, t3, storyline, faction,
  officer, deadspace, abyssal, or bpc). In Go, `Warn` is a line under
  the sub-line in the warning color, and `Picture` is an address of its
  own for a row that is no item: the Intel Workbench's pilots are the
  same row as its ships. Classes: `.itm`,
  `.itm--{xs,sm,md,lg}`, `.itm--trunc`, `.itm--noicon`, `.itm-pic`,
  `.itm-icon`, `.itm-meta.meta-<tier>`, `.itm-name`, `.itm-qty`,
  `.itm-sub`, `.itm-warn`.
- **`{{template "ui-attr-row" .}}`** takes an `itemsheet.AttrRow`:
  the kind's glyph and color, label, value (linked when `Link` is
  set), and under a changed value its base and change, `good` or
  `bad`; a row with `Resists` draws as a resist row. Classes:
  `.attr-list` (`.attr-list--full` at the data size), `.attr-row`,
  `.attr-g`, `.attr-k`, `.attr-v`, `.attr-base`.
- **`{{template "ui-resists" .}}`** takes an `itemsheet.ResistsView`
  (rows, and `Full` for item sheets and fitting): each layer with its
  four cells filled to their figures in the vision scheme's damage
  colors. Full is the headed grid the item page's Defense and the
  fitting workbench's Defense panel show (`FitStatsView.TankView`); a
  row's or cell's `Fig` puts the workbench's `data-fit-fig` hook on
  its layer or cell.
  The full grid takes its host's text size. Classes: `.attr-resists` (`--full`), `.attr-res`,
  `.attr-rc.res-<em|th|kin|exp>`, `.attr-rbar` (an SVG bar sized in its viewBox).
- **`{{template "ui-rolls" .}}`** takes an `itemsheet.RollsView`: a
  mutated (abyssal) item's rolls, each an `AttrRow` with its glyph,
  short roll name (`itemsheet.RollLabel`, the names the contract roll
  filters use), value, change and good or bad. Compact
  (`Rolled.Compact`, `Rolled.Changed`) shows a single scannable line
  without bars (appraisal lines, marketplace rows, tooltips). Full
  (`Rolled.Full`, `Rolled.DerivedView`) renders a single-line header
  (`base -> rolled (+delta)`), a base-anchored diverging SVG bar
  (track runs left-to-right from smaller to larger magnitude with a
  vertical tick at the unmutated `1.0x` base; additions grow right and
  subtractions grow left, colored green when the move is good and red
  when it is bad, plus an endpoint pin at the roll position), and a
  range footer showing the mutaplasmid's lower value, quality
  percentile (`Roll 89%`), and upper value. Every abyssal surface
  (item page, contract search drawer, contract detail page, appraisal,
  abyssal marketplace) renders through `ui-rolls` so rolls never
  diverge. Build the view with `itemsheet.LoadRolled(ctx, queries,
  items, name)`: stored `abyssal_items` rows in, `*itemsheet.Rolled`
  by item id out (rolls, derived figures, score), each source module's
  sheet read once. One parser (`ParseRolls`, `ParsePercentiles`,
  `ParseDerived`) and one score text (`ScoreText` "84 / 100",
  `ScoreTag` "Roll 84/100") serve every page. Classes: `.attr-rolls`
  (`--full`), `.attr-from`, `.attr-num`, `.attr-delta`,
  `.attr-rollbar`, `.attr-rollmeta`.
- **Other shared Abyssal UI elements** (kept in one place so Contract
  Search, Contract Detail, Abyssal Market, and the Abyssal item page
  stay identical):
  - **`{{template "abyssal-howto" "Label"}}`** (`abyssalhowto.html`,
    `contracts.css`): the dotted pricing explainer label and hover/focus
    card explaining how EveSynapse prices abyssal modules. Positioned
    with CSS anchor positioning (`position: absolute` + `@position-try`
    flip/span fallbacks, never `position: fixed`) so it stays inside the
    page and narrow inspector panes.
  - **Per-module roll-band sliders** (`data-ab-roll-form`,
    `data-ab-sliders`, `.cs-roll-card`, `.l-range`,
    `contracts.js`, `contracts.css`): unified single-track dual-thumb
    native `<input type="range">` sliders hydrated from the versioned
    roll catalog JSON (`#cs-roll-catalog`), grouped into clean module
    categories (`<optgroup>`) and sizes so each slider scales to that
    module's true min-to-max range. Clickable non-mutated variant
    circle markers (`.cs-roll-mark`) sit directly on the track using a
    darkening/contrast/desaturation CSS visual filter inside the active
    range, paired with a 5-point labeled stat scale (`.cs-roll-ticks`)
    underneath. Contract Search and Abyssal Market share the same
    markup contract and wiring.
- **`{{template "ui-bonus" .}}`** takes an `itemsheet.BonusBlock`: a
  hull's bonuses under one heading, inside an `.is-bonus` that holds the
  heading. The item page, the info drawer and the quick look show it.
- **`{{template "ui-item-stats" .}}`** takes an
  `itemsheet.ItemStatsView`: the inspectors' stats block (slot, slot
  counts, resists, top rows), built by `app.buildItemBasicStats(ctx,
  typeID)` or `app.buildItemBasicStatsWithValues(ctx, typeID,
  overlay)` (items_sheet.go), which read the stored item sheet and
  can overlay an item's rolled values (`(*itemsheet.Sheet).WithValues`).
  The Assets inspector shows it; the item page's Defense grid and
  attribute sections are `ui-resists` (full) and `ui-attr-row` in an
  `attr-list--lined`.

### Figure kinds (`k-*` and `#fg-*`)

A fitting figure (DPS, optimal, tracking, CPU, shield HP and so on)
carries a kind: one word that picks its glyph and its color. A kind
looks the same everywhere: the workbench and its tooltips, the search
and Browse rows, the charge rows, the item sheet and the inspectors.

- **Kinds:** `shield`, `armor`, `structure`, `bonus`, `capacitor`,
  `targeting`, `navigation`, `weapon`, `drones`, `fitting`,
  `miscellaneous`, `cpu`, `powergrid`, `calibration`, `optimal`,
  `falloff`, `tracking`, `repair`, `shieldboost`, `time` (cycle,
  reload and delay times), `heat` (heat damage, overload bonuses),
  `skill` (required skill levels, attribute modifiers), `ewar`
  (electronic warfare strengths and resistances), `charge` (charge
  size, groups, charges per cycle), `meta` (tech and meta level),
  `restrict` (where an item may be used or fitted), `mining`,
  `signature`. A weapon can say which one it is: `turret`, `missile`,
  `bomb`, `breacher`, `smartbomb`, `doomsday`, `fighter`.
- **Color:** the class `k-<kind>` sets `--k` from the `--k-<kind>`
  token (item_primitives.css). Everything inside reads `var(--k)`: the glyph's
  stroke, and the value where the markup tints it (a 70% mix of `--k`
  into `--text`). A `good` or `bad` class on a value wins with its
  status color.
- **Glyph:** the symbol `#fg-<kind>` in base.html, drawn as
  `<svg class="fit-g" viewBox="0 0 16 16" aria-hidden="true"><use href="#fg-<kind>"/></svg>`:
  `{{template "fit-g" "<kind>"}}` in the workbench templates,
  `FitTipUI.glyph(kind)` in JS (class `fit-tip-g`, the same rule).
- **Damage types:** `em`, `thermal`, `kinetic` and `explosive` have a
  glyph (`#fg-em`) and a class (`k-em`) like a kind, and their color is
  the resist's (`--res-em`, `--res-th`, `--res-kin`, `--res-exp`). A
  resistance row wears the type it resists. `fitview.FitDamageShares`
  turns a `fit.DamageMix` into the types dealt, in game order, each
  with its glyph, class, share and DPS. The `fit-dmg-mix` partial
  draws one in a line (glyph, bold share, DPS in brackets, a slash
  between types); the range chart's legend draws the same line in JS
  (`mixLine` in fitrange.js) from each weapon group's `mix`.
- **Ship modes:** `#fg-mode-defense`, `#fg-mode-sharpshooter`,
  `#fg-mode-propulsion` and `#fg-mode-1` to `#fg-mode-3` are glyphs
  too, drawn after the game's own mode icons. The workbench's mode
  picker (`.l-seg.fit-modes`, over the hardpoint tiles) wears them.
- **Where a kind comes from:** the server, never a template's own
  pick, and always the one registry in `internal/itemsheet/kinds.go`.
  A fitted figure's is `itemsheet.KindForLabel(label)` (the tooltip
  rows' `FitTipLine.Kind`). An item sheet row's is
  `itemsheet.RowKind(section, row)`: the attribute's own
  (`KindForAttribute`), else its label's, else its attribute
  category's (`categoryKinds`: EWar, heat, mining and the like, which
  the sheet files under Miscellaneous), else its section's, which
  the sheet, its tooltip rows (`sheetTopRows`) and the inspectors'
  stats all read; `FittingCostKind` picks out CPU, powergrid and
  calibration. A new kind of figure gets its label in `labelKinds` or
  its attribute in `attributeKinds` there; a new kind also needs its
  `Kind*` constant, `--k-*` token and `.k-*` rule
  (item_primitives.css) and `fg-*` symbol. Resist kinds are
  `itemsheet.ResistKinds`, meta tiers `itemsheet.MetaTier`.
- **The markups that wear one:**
  - Tooltip rows: `.fit-tip-line.k-<kind>` (glyph, `.fit-tip-k`
    label, `.fit-tip-v` value), from `FitTipUI`, which also gives
    them the shared `attr-row`, `attr-k`, `attr-v`, `attr-res` and
    `attr-rc` classes.
  - Inspector and item sheet rows: `.attr-row.k-<kind>` (glyph,
    `.attr-k` label, `.attr-v` value), from `ui-attr-row`.
  - Rack row figures: `.fit-fig.k-<kind>` (glyph, label, `<b>`
    value), the `fit-chip-sub` partial.
  - Search, Browse and charge rows: `.sug-fact.k-<kind>` (glyph,
    text), `factEl` in fit.js. A bare figure is `.sug-fig`: the value
    in the kind's color, its label in the title, a slash between
    figures (`chargeFigs`).
  - Panels and the item sheet's attribute lists: the row carries
    `k-<kind>` and its `dt` leads with the glyph; the item sheet
    tints the `dd` value.
- **Charge rows:** a weapon's ammunition search and charge drawer
  list each charge with what it does in the fit, in place of a tier
  and a price: `POST /fittings/charge-stats/?weapon=` with the
  editor's fit (`fitview.FitChargeStats`, the engine run once per
  charge through `LoadFitRun`, the workbench's own setup) gives the
  DPS of every fitted weapon that takes the charge (a pick loads it
  into all of them, `setCharge`), and the picked weapon's reach
  (optimal plus falloff, or flight range) and tracking or explosion
  radius. fit.js asks once
  per weapon and fit state (`chargeStats`) and filters as you type.

### Security status (`.sec`)

A solar system's name has its security status before it, as a badge in
EVE's colors: `{{secStatus .Security}} {{systemLink .ID .Name}}`, or
`{{secBadge .SecText .SecTier}}` for a status already rounded. A script
writes `<span class="sec sec-N">0.3</span>` itself. Every badge has the
same width, so names under each other line up. `.sec-N` without `.sec`
is only the plain color, for a dot or a bar.

### Change cues (`data-fit-fig`, `.fit-delta`, `.fit-pulse`)

When an edit in the fitting workbench moves a figure, fit.js shows it
where the figure stands: a chip with the change (`.fit-delta`, `good` or
`bad`), a glow on the box that holds it (`.fit-pulse`, in the box's
`--k` or a resist cell's damage color), and its bar running from the
old level to the new. The chip stands right beside its number, except a
resist's, which rides its cell's top edge for want of room. The cues
never widen or move a box; reduced motion keeps the chip and a still
glow.

A figure joins by carrying `data-fit-fig="<key>"` on its element, with
the same key in the `figures` list `FitBuildVisual` writes to
`data-fit-figures`. A figure with a unit also shows in the search row
previews; one without shows in the stat panel only.

### Copy buttons

Any button with `data-copy` copies text, through one delegated
handler in app.js (never write a second clipboard handler: two
document-level ones fight over every copy button on the site,
since a swap never unloads a script). What it copies:
`data-copy-text="…"`, else the text of the element whose id is in
`data-copy-from`, else the full address of `data-copy-url` (a path
on this site). The label flips to "Copied" for a moment, or to
`data-copied-label` when the button names its own, and the button
carries `.copied` meanwhile.

```html
<button type="button" class="btn small" data-copy data-copy-from="ap-multisell">Copy multi-sell list</button>
<button type="button" class="cs-copy" data-copy data-copy-text="{{.Link}}" data-copied-label="✓" aria-label="Copy contract link">⧉</button>
```

### Small wiring attributes

Delegated in app.js, so swapped pages need nothing:

| Attribute | What it does |
|---|---|
| `data-confirm="Question?"` on a form | asks before the form submits |
| `data-autosubmit` on a control | submits its form when it changes (the form's button stays for readers without JavaScript) |
| `data-href="/path"` on a button | goes to that same-site path on click (no inline handlers under the CSP) |
| `data-open-modal="<id>"` on a button | opens that dialog through `EveSynapseModal` |
| `data-from-opener="<attribute>"` on a control in a dialog | when several openers share the dialog, the control takes that attribute of the one pressed |
| `data-row-sel` + `data-sel="/path"` on a `tr` | clicking anywhere in the row activates its matching link |
| `data-land-target="<id>"` on an `a` | after a `swap.js` swap, scrolls cleanly to `#<id>` below sticky pane bars |
| `data-history-fragment="<url>"` on `.viz-ranges a` | swaps `.history-body` in place without reloading or leaving the page |
| `data-local-time="<RFC3339>"` | the browser writes in the reader's own local time for that moment (the element stays hidden without JS) |
| `data-finish="<RFC3339>"` | a countdown (see Countdowns); only for times, never for anything else |
| `data-scroll-edges` on a scroll box | shows where more content is above or below |

Attribute names belong to one helper each. A page that needs an
endpoint or a setting on an element uses its own name for it
(`data-finish-url`, `data-begin`), never a helper's.

Use `data-scroll-edges` on a vertically scrolling list, or
`data-scroll-edges="table"` on a scrolling table's `.tw` so the cue
sits under the pinned header. app.js marks only edges with content
beyond them, rechecks after scrolling, resizing or filtering, and
disconnects its observers on page swap. Native scrollbars and keyboard
navigation stay in place. The market order books show ten matching
rows and half of the next row when more than ten match; exactly ten
have no false overflow hint. The fitting tree uses the same list cue.

### Price hovers

A figure wrapped in `.spark-hover` with a server-rendered hidden
`.spark-pop` (sparkline.go) shows the pop in one fixed layer on
hover or focus, so a scrolling table never clips it; a pop naming
`data-layer` dresses the layer in that class. When the figure is a link,
add `data-peek="Open this moment"` (what following it does): on a touch
screen the first tap shows the card with a button of that name, and the
button or a second tap follows the link. Links under the same finger
(the same parent, less than 24px apart) are listed on the card as "Also
here". On a phone the card docks to the edge of the screen away from what
was tapped; a script with a card of its own calls
`EveSynapseDockCard(card, element)` for the same. Wrap card text meant only for a
mouse in `.spark-mouse`. The battle timelines use it. Use a hover for a price
that has history.

A price note (why the price is what it is: no real market and what
the value rests on, an NPC seeded price, a book walk, the hub's stray
orders) never widens a cell. `module.PriceNoted(fig, card, note)` is
the one renderer: a small `*` after the figure (`.price-note`) opens
the note in the same layer, under the sparkline when `card` has one
(`.spark-note`); with JS off the note rides as the title. The words
come from the pricing engine (`pricing.ValueNote`, `pricing.BookNote`),
never from a page.

A planner counts on the sell orders that are really there, so it keeps
their price and warns when it is over 1.5 times the item's estimated
value: `pricing.SellOrderWarning` words it for a line of a buy list
(`.price-warn`), and `pricing.OutputWarning` says above the page what the
batch is worth at that value. A gain counted on such a price takes the
warning color, not the gain's.

### Chart hover columns

A chart in a `.pchart` with `data-chart-scrub` gets the shared
tooltip: full-height `rect.cdot` hit columns carrying `data-date`
and JSON `data-tip-rows`, and a `.ctip` the shared code fills (the
home kit's `w-chart` and the Profit charts are the worked examples).
Don't write a chart tooltip of your own.

### Live feeds

`window.esLive` is the shared live-feed treatment. `page(find)` holds
a page's event stream: `find` returns `{ url, pill, on, back }` (the
address, the `[data-live-pill]` that shows its state, a handler per
event, what to run after a dropped connection) or null, and it is
asked on load and after every swap. `mark` gives a row that streamed in
`.is-live`: it glows in and fades back once it has been seen in a
visible tab. `seen(key, idOf, max)` does that for a whole feed and
remembers the newest row, so the next visit highlights what arrived
meanwhile. `flash` marks a value that changed in place
(`.live-changed`, `data-dir` up or down), and `retime` keeps
`time[data-live-ago]` ages current. A live page uses these, never its
own `EventSource` or glow.

For a polled feed use `esLive.pill(element, state)` on a
`data-live-pill` status element (or a NodeList/array when a page pairs
a subnav pill with an in-page `.l-subtab-note-fallback`). Show `pending`
until the first check, `live` after a successful check (including 204),
and `stale` when the check fails. Keep the reports visible during
recovery. Streams use `retry` and `down` for disconnected and closed
connections. The label changes only when the state changes.

A row that streams in is the page's own row: the server renders it from
the define the page lists it with and sends it as `html` in the event.
No script builds a row's markup a second time. A page that asks instead
of listening gets the same rows from a fragment: the intel feed and an
intel channel (channels.js) ask every ten seconds for the reports after
the newest shown and get their cards from the same define, or a 204.

A page whose render differs per viewer, or is too big to send in
an event, takes an event that only says something changed and
fetches its own render: the fragment endpoint gets the revision the
page holds and answers 204 when it is still current. The Sector
HMAP (`sweep`), the fleet Composition tab (`fleet`, with `read` for
a read that found nothing new) and the admin Overview and System
tabs (`sample`, admin_live.go) work this way.

### First-run cards

A small card that drops from a control the first time it matters
(the notification card under the bell, the Customize hint and the
Customize exit card under the home bar) uses the
`.notify-prompt` card: `.notify-prompt-title`, `.notify-prompt-sub`,
`.notify-prompt-actions`, a `.notify-prompt-close` button, and the
`is-open` class for its drop. Each card is shown once per account
(shown is seen, whatever the reader does with it), remembered on the
account so it follows the person, and two cards that would show on
the same view queue one behind the other: the second renders hidden
and drops when the first closes.

### Fit lists

Every page that lists fits, of ships or structures, draws the same card,
and the pages with a search draw the same browser over them: Corporate
Loadouts, My Loadouts, the Public Loadouts Browser, a doctrine's page and
a hull's Fits tab. Don't write a fit card by hand.

- `{{template "fitcards" .Cards}}` draws a list of `module.FitCard`, and
  `"fitcard"` draws one. Fill in what the page knows; the card leaves
  out what is blank. The card takes its color from its ship: the same
  picture, blurred, behind the framed one. Keep that wash faint enough
  for the small text over a pale hull such as the Astero.
  A press on the card goes where its name goes. What
  else can be done with the fit is one quiet line at its foot, and
  "Open in fitting tool" is there only when the name leads elsewhere.
- `module.ListFitContents` fills in what each fit holds, for the
  "Modules" preview and "Copy". Call it once, on the
  cards the page shows. `module.NameFitHulls` names the hull classes and
  sets each card's `Kind`, `FitKindShip` or `FitKindStructure`.
- `{{template "fitbrowser" .Browser}}` draws a console: the search and
  the filters in its list pane, and beside them the count, the sort list, the cards and the
  pager, from a `*module.FitBrowserView`. `Where` follows the count
  ("263 fits saved in …") and `NewURL` adds the "New fit" button.
- `module.FitBrowser` says where the page lives and what it filters and
  sorts by. `Run(cards)` does the work for a list held in memory. A page
  that filters in SQL takes `View()` and fills in the rest, as the public
  browser does.
- To add a filter, add a `module.FitFilter`: its address key, its title
  and the values a fit has. Its row, counts, active chip and links follow.
  `module.FilterFitKind` is the ships or structures filter: it shows
  itself once a list holds both. `FilterFitRole`, `FilterFitHull` and
  `FilterFitTag` are the same on every page. Their order is always: what the
  page is about (a doctrine, where a fit is saved), then kind, role, hull
  class and tag.
- With `Many` a reader can pick several values, and a fit needs one of
  them. Use it wherever the values are open-ended. A page that filters in
  SQL hands its counts to `Offer`.
- Rows in `Rows` show every value with its count: use them for what the
  fits have, such as hull classes. More than nine scroll in a box of their
  own. Rows in `Selects` are pick lists for a few set choices.
- A form with `data-auto-submit` keeps the reader's place: the control that
  was used has the focus in the new page, and its list and the page are
  where they were.
- `AddTo(doctrine, roles)` swaps each card's button for the form that
  copies the fit into a doctrine.
- **A list to buy in the game:** add the items to a `humanize.Multibuy` and
  put its text behind a `data-copy` button. The appraisal, the fitting tool,
  the Reaction Planner and a fit's shopping list all copy that one format.
- **Add to a doctrine from any card:** set each card's `Pick`, the fit's
  name for the server (`local:12`, `eve:90000001:5`, `copy:7`,
  `public:3`), and hand the cards to `module.OfferDoctrines` with the
  doctrines the reader may change (`Deps.DoctrinesKept`). The cards get an
  icon, and the view's `AddWindow` is the one window they share. Without a
  doctrine to offer, neither is drawn.

A page that draws either one needs `fitlist.css` and `fitlist.js`: add its
template to their two lines in `base.html`.

### Home widgets

A widget is one declaration and one template file:

- `internal/app/homew_<id>.go` calls `registerHomeWidget` from
  `init()` with a `homeWidgetDef`: id, title, description,
  category, manifest feature, the module it requires (if any),
  the page it links to, its default size, its forms with the
  sizes that draw each one, the snapshot kinds its builder reads
  (`Needs`), its options, and the builder. The sizes the forms
  list are exactly the sizes the widget may take; a stored size
  outside them snaps to one of them. The types, the registry and
  the size rules are in `home_widget_kit.go`.
- `internal/app/templates/widgets/<id>.html` defines one body per
  form, `w-<id>-<form>`. Its data is the card view (`.Size`,
  `.Form`, `.Cap`, `.Customize`, `.ViewerChars`) with the
  builder's value as `.Data`. Element ids come from
  `{{.Uid "name"}}`, never a fixed id: a page may hold more than
  one body.

Nothing else names the widget: the catalog, the size picker's
bounds, the snapshot read (one batched query for the union of the
visible widgets' `Needs`) and the card shell all come from the
declaration. `templates/widgets/_card.html` is the one shell,
`<section class="card w-card" data-widget data-key data-gw
data-gh data-sizes …>` with an `<h3>` title (a link to the
widget's page outside Customize), the Expand button, and a
`.card-body` holding the rendered bodies, plus `data-size-names`
(JSON: each size to its form and the size picker's sentence),
`data-href` and `data-href-name` (the page and its menu name, for
"3 more on the Jobs page"). Bodies render from stored data only.
Data that can have nothing to say implements `Quiet() bool`, and
a quiet card is left off the home outside Customize. Customize
(drag, resize, remove, add) is layered over the plain customize
forms, never a replacement for them.

**Forms.** A size draws the form that lists it, and a template
picks parts, never sizes: the builder is told which forms this
render draws (`in.Draws("large")`) and skips data no drawn form
shows. When every size of the drawn form is two or more columns
wide and the widget has a one-column size, the card also renders
that one-column form (at the nearest height) into `NarrowBody`;
home.css shows it in place of the wide body when the card is
under 30rem wide, which is a phone. Options are declared with the
widget and drawn by Customize's settings sheet (see "Defining a
home widget").

**Kit parts** (`templates/widgets/_kit.html`; Go types in
home_widget_kit.go and home_widget_chart.go; styles in home.css).
A form's body is one `<div class="w-body {{.BodyClass}}">`, a
column of parts:

- `w-lead` (`wLead`): the hero figure, short ("4.6B ISK"), the
  whole figure as its title, its change with direction and
  whether up is good news (`.w-good`, `.w-bad`).
- `w-tiles` (`[]wTile`): stat tiles on `.l-stat` that wrap by
  width; where rows are fixed a second row of tiles is not drawn.
- `w-chart` (`*wChart`): a line or stacked area chart that fills
  the room the other parts leave. Built by `wLineChart` and
  `wStackedChart` from at most a year of days (a long series keeps
  every nth day): data units on an SVG with
  `preserveAspectRatio="none"`, lines that keep 2px through
  `vector-effect`, a legend for two or more series, value labels
  in a gutter (hidden on a chart under 6rem tall), dates placed by
  `geo "l"`, hover columns for the shared chart tooltip
  (`data-date`, `data-tip-rows`), and a visually hidden table twin
  (`w-twin`). Where rows are fixed a chart claims more than half
  its body, so a later part that no longer fits is not drawn.
- `w-spark`: the same line with no labels, filling its slot.
- `w-bars` and `w-barspark` (`wBarChart`): one bar per day above or
  below a zero line (gains in `--good`, losses in `--bad`), with
  the chart's ticks, hover columns and table twin; the spark form
  draws the bars alone.
- `w-segbar` (`wSegments`): one whole split into up to six parts,
  a thin bar with each part's name and figure under it.
- `w-rank` (`wRankedBars`): ranked bars, largest first; it fits
  its card like any list.
- `w-meters`: name, figure and bar rows (`.Name`, `.Pct`, `.Text`,
  `.Tone`).
- `w-note`: the muted as-of or provenance line, left out on a card
  under 12rem tall. `w-empty` (`wEmpty`): one sentence and the next
  step, centred.
- Lists: any list marked `data-w-fit` (its children are its rows)
  fits its card; rows past the server's cap carry `data-w-over`.
  home.js writes the "3 more on the Jobs page" line after it
  (`.w-more`). When a card has no room, the row lowest on the card
  goes first: stacked lists give up rows the last list first, and
  lists side by side give up rows in turn.

Arrangement, the same for every widget: `.w-split` puts the first
part (or a `.w-side`) beside the rest when the card is much wider
than tall (a size container's aspect ratio, so cards that take
their content's height stack); `.w-head` sets the lead beside its
tiles (on one line where rows are fixed: tiles that do not fit
beside the lead are not drawn); `.w-cols` sets the chart beside a side list. Series colors
are `--w-s1` to `--w-s5` (`.w-s1` on a mark), one categorical
order checked for color-blind separation on the card surface;
text never takes them. They stay the same in every scheme, and so do
the pie slices (`--pie-*`): an order that follows the accent loses its
separation as soon as the accent is one of its own hues.

**Expand.** Each card's heading has an Expand button (shown by
home.js): it opens the widget's largest form in the shared modal,
fetched from the one-card route with `view=expand` into a box the
form fills. A legacy widget's detail blocks (`data-w-detail`) and
its rows past the cap show only there. Without JavaScript the
title links to the widget's page.

One card renders alone at `GET /home/widget/{key}` (signed in, own
home only, `Cache-Control: no-store`): at its stored size, at `w`
and `h` when the widget declares that size, or with `view=expand`
at its largest. It reads only that widget's `Needs`, answers 204
when the widget has nothing to show, and never moves the
Briefing's "since you last looked" mark. Customize swaps a card
for this render after each resize, each add and each settings save; the old card
stays, dimmed, until the new one lands. home.js then dispatches
`evesynapse:content-ready` with `detail.root` set to the card and
`detail.part` set, so every `onReady` initializer runs over the
card alone. A listener that restarts page-level work (the page
sync poller) skips events marked `part`.

A card's `{key}` is its layout key: the widget id, or `id#2` to
`id#4` for a copy. Every widget with a scope option may stand on the
home more than once (`Multi`), each copy with its own settings,
stored under its key. `GET /home/widgets` renders every card the
same way, for the live refresh: outside Customize home.js fetches it
every five minutes while the page is in view and no dialog is open,
and swaps each card whose markup changed and whose size still
matches. In Customize every arrangement change can be undone and
redone (Undo and Redo in the home bar; Ctrl+Z, and Ctrl+Shift+Z or
Ctrl+Y): each saved change records the arrangement it replaced, and
undo saves one back whole (`action=arrange`, `key:WxH` pairs in
order). Fill gaps saves the sizes that close the grid's holes
(`action=sizes`).

### Defining a home widget

A widget is two files, and nothing else names it: the catalog, the
size picker, the snapshot read, the card shell, Customize and the
settings sheet all come from the declaration. Add its rules to
home.css when it needs any, and add it to a preset only if it
belongs there.

1. `internal/app/homew_<id>.go`: the declaration and the builder.
2. `internal/app/templates/widgets/<id>.html`: one body per form.

Net Worth (`homew_networth.go`, `templates/widgets/networth.html`)
is the worked example:

```go
func init() {
	registerHomeWidget(homeWidgetDef{
		ID: widgetNetWorth, Title: "Net Worth", Category: wcatMoney, Feature: "networth", Href: "/wallet/",
		Description: "Wallets, assets and buy-order escrow across your characters, and how the total has moved.",
		Default:     wSize{1, 2},
		Forms: []homeWidgetForm{
			{Name: "small", Sizes: "1x1", Says: "The total, its 7-day change and a 30-day line."},
			{Name: "wide", Sizes: "2x1 3x1", Says: "The total beside its chart."},
			{Name: "tall", Sizes: "1x2 1x3", Says: "The total, how it splits, and its chart."},
			{Name: "medium", Sizes: "2x2 2x3", Says: "Wallets, assets and escrow over a chart with dates and values."},
			{Name: "large", Sizes: "3x2 3x3", Says: "Adds the split by character or by location."},
		},
		Needs: []string{esi.SnapWallet, esi.SnapAssets, esi.SnapOrders},
		Options: []widgetOption{optScope(),
			optChoice("range", "History", "30", "30:30 days", "90:90 days", "365:A year"),
			optChoice("split", "Split by", "chars", "chars:Character", "places:Location")},
		Build: buildNetWorthWidget,
	})
}
```

**The declaration.** `registerHomeWidget` is called from `init()`
with a `homeWidgetDef` (types in `home_widget_kit.go`):

| Field | What it is |
|---|---|
| `ID` | Stored in every account's layout: never rename one. A const beside the others (`widgetNetWorth`). |
| `Title`, `Description` | The card's title; the one plain sentence in Add a widget. |
| `Category` | One of the `wcat*` constants; the catalog groups by it. |
| `Feature` | The manifest feature whose scopes power it (module_manifest.go). |
| `Requires` | A module id that must be built in, or `""` for a core widget. A widget whose module is left out drops out quietly, so code and tests must also pass in a `core_only` build. |
| `Href` | The page with all of it: the title links there, and "3 more on the Wallet page" names it. |
| `Default` | The size a new card takes; must be one of the forms' sizes. |
| `Forms` | The looks, each with the sizes that draw it (below). The sizes listed are exactly the sizes the widget may take. |
| `Needs` | The snapshot kinds the builder reads (`esi.Snap*`, `needPlanetLayouts`). The home reads the union of the visible widgets' needs in one batched query. |
| `Options` | The settings sheet's fields (below). |
| `Multi` | May stand on the home more than once, each copy with its own settings. Set for you on every widget with a scope option. |
| `Build` | `func(ctx, app, in *widgetInput) any`: the data the forms draw. |

Each `homeWidgetForm` is:

| Field | What it is |
|---|---|
| `Name` | `small`, `wide`, `tall`, `medium` or `large`: the template's suffix and the size picker's name. |
| `Sizes` | `"2x1 3x1"`: W columns (1 to 3) by H rows (1 to 4). A size belongs to one form only. |
| `Says` | One plain sentence for the size picker: what this form shows. |
| `Grow` | The one exception to "a card is exactly its cells": the card is as tall as what it draws. Only for a band or a roster whose length is the point (the Briefing and At a Glance bands, the Fleet Overview tables). |
| `GrowRows` | With `Grow`, the rows its scrolling list shows before it scrolls inside. |

`registerHomeWidget` panics on a duplicate id, a malformed size, a
size in two forms, a default outside the forms, `GrowRows` without
`Grow`, and an option whose default is not one of its choices:
declarations are code, and every test run loads them.

**Forms and sizes.**
- Name each form by what it shows. Every size must show something
  its neighbours do not (more rows, a chart, a breakdown); if two
  sizes would look alike, leave one out.
- Give the widget a one-column size where it can have one: a phone
  draws that form in place of a wide one (the card's `NarrowBody`).
- A stored size the widget no longer declares snaps to the nearest
  one it does, so sizes can be removed without breaking layouts.

**The builder.**
- Read stored data only, never ESI or another service at render.
  Every query is bounded, with filters, sorts and limits in SQL;
  anything bigger is precomputed at ingest into a stored table.
- Build only what this render draws: `in.Draws("large")` says
  whether a form is drawn (the card's form, and the phone body's).
- Take shared facts from `in.Shared` (net worth, queue ends, fleets,
  market tables...), computed once per render for every widget. A
  fact two widgets show gets a getter there, not a second query.
- `in.Chars` and `in.Bundles` are already narrowed to the scope
  option, and `in.Opts.Get(key)` reads an option, already checked
  against the account. Never read an option from the request.
- Return one value for every form. Give it a `wEmpty` (one sentence
  and the next step) for the nothing-yet case, and a `Quiet() bool`
  method when a card with nothing to say should leave the home
  outside Customize.
- Prices follow the price rules everywhere else on the site. Kill
  values on the home are EveSynapse's own stored appraisal
  (`value_ours`) or a gap that says how many kills are unpriced.

**The templates.** One `{{define "w-<id>-<form>"}}` per form, each
a single `<div class="w-body {{.BodyClass}}">` holding kit parts
(`templates/widgets/_kit.html`: `w-lead`, `w-tiles`, `w-chart`,
`w-spark`, `w-bars`, `w-segbar`, `w-rank`, `w-meters`, `w-note`,
`w-empty`; listed under Home widgets above) and the widget's own
markup. The data is the card view, with the builder's value as
`.Data`.
- No size checks: a template picks parts, never sizes. Anything
  that depends on room is home.css's job (below).
- No fixed ids: `{{.Uid "name"}}` (a page can hold a card, its phone
  body and its Expand view at once). No inline `style=` and no
  inline scripts.
- Links to pilots go through `charLink` with `.ViewerChars`, items
  through `itemLink`, places through `placeLink`.
- Lists: mark a list `data-w-fit` and home.js shows the whole rows
  that fit, then "N more" linking to `Href`; rows past the server's
  cap (`.Cap`) carry `data-w-over` so the list holds without
  JavaScript. A list that scrolls inside the card instead is
  `data-w-scroll`, with its rows marked `data-w-row` when the form
  grows.
- Copy is plain English, sentence case, no em dashes.

**Styling.** Most widgets need no CSS of their own: the kit parts
fill their box. A widget that does gets a block in home.css under
its own heading, with classes named for it (`training-*`, `fl-*`).
- Read the card, never the window: `@container widget (...)`. The
  card is the container, so its own width or height decides, at any
  window size and in any column. No media queries.
- Table columns a narrow card has no room for carry `data-col="extra"`
  (hidden under 34rem) or `opt2` (under 24rem).
- A column that should fold into its neighbour on a narrow card,
  rather than vanish, is drawn twice: once as its own cell and once
  inside the neighbour, and the widget's rules show one of the two
  by the card's width. Training Horizon's level pips have their own
  column from 32rem and follow the skill's name below that.
- A column of names that must never widen the table takes the width
  the others leave (`max-width: 0` and a share of the width on the
  cell) and ends a long name in an ellipsis, the full name in the
  title.
- Sizes and families come only from the type tokens (`--fs-*`,
  `--font-*`); colors from the theme tokens (see "Tokens"),
  chart series from `--w-s1` to `--w-s5`.

**Options.** Declared, never drawn by the widget: `optScope()`
(all characters, one, or a tag), `optCorp()`, `optChoice(key,
label, default, "value:Label", ...)`, `optToggle(key, label)`
and `optMulti(key, label, defaults, max, ...)`, with `withHint` for
a sentence under the field. Customize draws the settings sheet from
them, stores the values per layout key and checks them against the
account; the card's title names the scope.

**Before it ships.**
- `TestHomeWidgetDeclarationsHoldTheirContract` checks the
  declaration, its options, and that every form has its template.
- Run the home tests, and `go test -tags core_only -run '^TestHome'`
  when the widget requires a module.
- Look at every size in the sealed rig at several widths: no
  overflow, a chart at two rows or more is at least 40% of the body,
  the phone body at 390px, and Expand.
- Grep the tests for every template and stylesheet the change
  touches, and run each test that names them.

### Character selector

Pages scoped to one pilot render the `charselector` partial
(templates/charselector.html) with the viewer's character
list: a filterable dropdown of `?character=` links. Picking
one reloads the page under that character, and the page's
section links carry the parameter from there. Character-
scoped pages take the selected character from the shared page
data, don't parse the parameter or build a second picker.

A page about one corporation, alliance or community takes it from
`PickOwner` (`?owner=`) and sets `data.NavOwner` to it. The menu's
links to every page marked `PerOwner` in its `NavEntry` then name that
owner, so a pick made on Doctrines is still there on Ship Replacement.
Such a page can be listed under Corporation and Fleets both: a
corporation's opens in the menu the reader came from, an alliance's or
a community's always under Fleets (`sectionFor`, core_pages.go).

The selector's script is shared by every picker on its markup
(`.charselector[data-charselector]`): typing filters the options by
`data-name` and `data-tags`, ArrowDown moves from the box into the
list, the arrow keys move between the options still showing, and
Escape returns to the box.

Without JavaScript the box cannot open, so every picker on this
markup (`charselector`, `corpselector`, `ownerselector`, and the
Assets scope `charselectormulti`) carries a `<noscript>` disclosure,
`details.selector-nojs`, naming the current choice and listing every
option as a plain link; the box and its chevron hide
(`html:not(.js)`). A new picker on the markup carries the same
fallback.

### Select lists

Write a plain single-choice `<select>` with a label; never build a
dropdown of your own. Its choices are a `module.Options`, drawn with
`{{template "options" .Sorts}}`; `Pick` marks the one in force. app.js
("Select lists") gives every one, on every page and in markup a script
builds, the selector's styled list in place of the browser's popup: one
delegated handler, nothing to wire. The select stays the control. Its
box, label, form field and value are untouched; a pick sets the value and fires `input` and
`change`, so `data-autosubmit` and a script's change handler work as
before, and a script that sets `.value` or rebuilds the options needs
nothing more (the list is built from the options on each open). The
list sits beside the select in the top layer (`popover="auto"`,
placed under it, or over it when there is more room), so a window
around the select stays open and no overflow clips it. Optgroups
show as Label-role headings. Eight or more choices get a box that
filters them; Enter there takes the first match. Keys: Enter, Space,
F4 or Alt+Down open it, the arrows, Home and End move, Escape closes
it back to the select, a letter jumps in a short list.

The closed select wears the selector's accent chevron
(`select:not([multiple]):not([size])` in style.css). The chevron and
the select's right padding are marked important, so a page sheet's
`background` or `padding` shorthand cannot wipe the arrow; a page
sets only the select's colors, border and other sides. Touch screens
keep the system picker; `data-native` on a select keeps the browser's
popup for that one. Multiple and sized selects are left alone.
Without JavaScript the select is the browser's own, so the fallback
is free.

### Region picker

Every page that picks a market region renders the `regionselector`
partial (templates/fitbrowser.html) with a `module.RegionPicker`,
built by `app.regionPicks(ctx, ids, current, href)`: the trade hubs
first ("Trade hub, Jita", found by "hub" or the system's name), then
every other region by name ("No public orders" on one whose last
sweep found none). Each page passes its own list:
`app.marketAllRegions(ctx)` where every region is offered,
`marketHubRegionIDs()` where only the hubs are. Modules get the same
through `Deps.MarketAllRegions`, `Deps.RegionPicks` and
`Deps.MarketRegions`. It sits with the page's other filters: in the
filter panel, inside a `.region-pick` with a `.field-label` caption
saying what the region is for ("Region", "Pricing region"), beside
the controls it works with. Only where it is the page's one control
and its own heading says what it picks does it take the page head's
`.l-head-pick`.

Without JavaScript the box cannot open, so the partial carries its
own fallback in `<noscript>`, and the box and its chevron hide
(`html:not(.js)`): in link mode a disclosure (`details.selector-nojs`)
listing the options as plain links, in field mode a plain `<select>`
under the field's name, placed before the hidden field so its value
is the one the form sends (every handler reads a parameter's first
value).

Two modes on the selector's markup:

- **Link mode** (no `Field`): each option is a link. Use it on a
  page that only switches what it shows; the link keeps the page's
  other parameters and replaces the region.

  ```go
  view.RegionPicker = module.RegionPicker{Picks: app.regionPicks(ctx, app.marketAllRegions(ctx), regionID,
  	func(id int64) string { return "/market/restock/?region=" + strconv.FormatInt(id, 10) })}
  ```

- **Field mode** (`Field` set): each option is a button that fills
  the hidden `<input name="{Field}">` the partial renders inside the
  page's form, so text the reader typed into the form is kept. Put
  the partial inside the form (or give the form its submit); the
  field fires `change`, so `data-autosubmit` on the form's controls
  works as for any field.

  ```go
  view.RegionPicker = module.RegionPicker{Field: "region", Value: regionID,
  	Picks: app.regionPicks(ctx, marketHubRegionIDs(), regionID, nil)}
  ```

```html
<form method="get" action="/market/scanner/" class="l-panel mk-filters">
  <div class="region-pick"><span class="field-label">Region</span>{{template "regionselector" .RegionPicker}}</div>
  <input type="hidden" name="region" value="{{.RegionID}}">
  …the page's other filters…
</form>
```

Two pickers that belong together (a route's two ends, the trade
finder's Buy in and Sell in) are two such fields in the same filter
panel. Give each its own `Label` so screen readers can tell them
apart.

Outside the market (the killboard, its leaderboards, sov, search) a
page keeps the region list and names it already offers, wormhole
regions included, and builds the picker with `namedRegionPicker`
(`killOptRegionPicker` for a killboard option list): field mode
with `Submit` set, so a pick submits the page's filter form with
every other field kept, and the page's own "no region" wording
("Anywhere", "All regions") as the first option, which empties the
field.

### Auto-refresh pages

A page that refreshes itself sets `data-autorefresh` on the
body (the page data's AutoRefresh flag) and ships a
`<noscript>` meta-refresh doing the same. The JS reload waits
out typing in a field and hidden tabs, never runs for
reduced-motion readers, and dies on swap-away, swaps *onto*
an auto-refresh page fall back to a full load, so the chain
only ever starts on first paint. Sync is the worked example.

### Tables

A data table with a header row fits its box at every width with
nothing extra. app.js measures each one, and re-measures whenever
its box changes width (the window, the sidebar, a pane beside it):
a table whose columns fit stays a table, and a table that would
scroll sideways, or squeeze a column past reading, takes its narrow
form. A column has room at 10rem, or at half the width its longest
text asks for (about two lines), so names need no minimum width of
their own. `data-narrow` on the table picks that form, always in the
same place:

| `data-narrow` | On a phone, or in any box too narrow |
|---|---|
| `list` (the default) | a title with its facts under it, each with its label |
| `cards` | a framed card with its facts side by side: two on a phone, as many as fit on a wider page |
| `rows` | two or three short lines without labels, for a long list people scan |
| `strip` | a title with up to four short figures in one line under it |
| `scroll` | it stays a table and scrolls sideways in its own box, only for comparing columns: order books, price history, the calendar |

While a table is in that form it carries `.is-narrow`; style that, never
a window width. `/dev/kit/table` on the dev server shows every form at
three widths, with markup to copy.

The first cell is the title and every other cell a fact under its column's
label. The labels are copied from the header row (`data-label`), so
no template carries them twice, and a sortable table keeps a Sort
picker. Both use `EveSynapseContent.sortTable(th, direction)`. A live
refresh can call it with `ascending` or `descending` after replacing
the body. The picker's As listed option restores the original row
order within each group and clears the active header. A table's wrapper never
grows past its container, so the measure is always honest. Levers
on the markup:

- `data-col="title"` on a header cell makes that column the title in
  place of the first cell (Killmails titles each row with the victim's
  ship, not the time). A cell with nothing in it is left out.
- `data-col="figure"` on a header cell makes that column the headline
  figure: unlabelled, on the title's line at the right edge (a basket
  item's worth).
- `data-narrow="rows"` shows the title, up to two figures, two text
  columns and two `.num` columns. Give every other column
  `data-col="extra"`. `TestRowsHaveAPlaceForEveryColumn` fails a table
  with more. Past Fleets is the worked example.
- `data-col="extra"` on a header cell leaves that column out when there
  is no room.
- `class="mid"` on a header cell and its cells centers a short mark of
  its own width under its heading: a badge, a trend line, a percent
  change. Figures stay `.num`, aligned right.
- `<th scope="rowgroup" colspan="…">` in a row of its own names the rows
  under it, one `tbody` a group (the Intel Workbench's pilots by
  alliance). It reads as a kicker in a table and in its narrow form.
- `class="wrap-heads"` on a table of many columns lets its headings
  wrap, so the figures set the widths and it stays a table longer
  (Trends, the Reaction Screener).
- `.narrow-only` on text in a cell shows it only in the narrow form,
  such as a unit the header gave. `.wide-only` shows it only while the
  table is a table, such as a second line a phone can do without.
- Action-only cells (a Pin, move arrows) gather on the
  bottom row, the last at the right edge. app.js marks them itself. A
  picker that saves as it changes (`data-autosubmit`) is a value and
  keeps its column's label (Skill Plans' Planned). A table's shrink-to-fit
  cell (`width: 1%`) is reset on cards, so it never collapses.
- The Sort picker sits inside the table's wrapper, so a table laid
  out in a grid keeps its place.
- A narrow table with over 30 rows shows its first 25 and a **Show
  all** button. The first 25 are of the rows showing, so a sort or a
  filter picks them again, and Back returns to an opened list. Mark any
  other long list `data-long` for the same (Wars).
- Column widths set with a `<colgroup>` hold only while the table is a
  table.
- With `data-narrow="scroll"` the text columns wrap on phones.
- Key/value tables (`th` + `td` rows, no header row) wrap their
  values on phones on their own.
- A highlighted row (`tr.yours`) takes the theme's selection
  paint, the pinned first cell included; as a card the highlight is
  the card's own.
- A row marks itself with an edge (ready to build, a loss, an
  order outbid) by setting `--row-edge` (a color) and
  `--row-edge-w` (a width) on the `tr`, never a box-shadow of its
  own: the edge rides the first cell in a table and the card's side
  as cards, so it never lands beside a control.
- A row that belongs to the one above, like a charge under its gun,
  takes `.l-row-in`: it starts further in, its edge and its color with
  it.

KPI tiles (`.kpis` > `.kpi`) wrap as many across as fit, each at
least `--kpi-min` wide (13rem); tiles on a
short last row grow to fill it, so a lone tile never leaves a hole.
For two across, set the tiles' `flex-basis: 40%`, not an exact half.
A live-updated part of a tile sits in `.kpi-live` (`display: contents`,
so its lines stay the tile's own flex items): the live feed swaps that
span's markup by its `data-kpi` name and leaves the tile's other lines.

Grid cells (`.l-grid` with `.s3`/`.s4`): in the six-track band a
half cell left alone on its row takes the whole row.

### Phone sheets

A block of secondary controls can fold into a bottom sheet. Give
it an `id`, `data-narrow="sheet"` and a `data-sheet-title`. Render
a button with `data-sheet-open="<id>"` and `hidden`. Without scripts
the controls stay inline. On phones, app.js shows the button and opens
the sheet in the top layer as a manual popover. Fields keep their form
owner. A filter rail marked `data-narrow="above"` stays inline while
it stands beside the results.

When a component also runs short of space on larger screens, add
`data-sheet-fit` to the sheet. Use its parent as an inline-size
container that stays in flow. Set `--sheet-compact: 1` on the sheet in
the container query that changes the layout. The shared observer in
app.js handles resizing and focus. Sheet styles live in style.css so
they also work when phone.css is absent.

Contract search groups Quick Hunts and specialty tabs inside the
results pane. They fold together when the results switch to cards,
including when the rail opens. Each filter button gets its own count
from `data-sheet-count` on its sheet.

JS adds the
sheet's head and close button. Anything inside marked
`.sheet-only` shows only in sheet mode, and a `.sheet-foot`
rides the sheet's bottom edge: put the submit there. Contract
search's filters are the worked example. The character picker
(`[data-checkselector]`) builds its own sheet, titled from its
`data-title`: a picker needs no sheet markup.

Add `.filter-toggle` to a filter button for the funnel icon.
Use `.filter-fields` on a sheet that groups secondary fields in
a flex form. It uses `display: contents` inline, so target labels
inside the group too. In a phone sheet, `data-auto-submit` waits
for the submit button in `.sheet-foot.sheet-only`. Keep a submit
outside for the primary fields and for use without JavaScript.

When a phone sheet has sub-screens (such as PI Planner's main
fields drilling into Settings), mark direct child panes with
`data-sheet-page="<key>"` and `data-sheet-page-title="<Title>"`,
with `"root"` as the opening pane, and trigger a drill-down with
a `.sheet-drill.sheet-only` button carrying `data-sheet-go="<key>"`.
app.js adds a breadcrumb back button in the sheet header and slides
between panes on phones, while showing every pane inline off the
phone band.

For a removable filter chip, `module.FilterResetLink` builds a link
from the page path, query, parameter name and visible label. It drops
that filter, pagination, the selected row and export mode. Use the
resolved filter values for the labels and keep default settings out
of the chip list. `{{template "filter-chips" .ActiveFilters}}` draws
them. See Spread Scanner and Trade Finder.

Views the reader names and keeps (the Assets filters, the Intel Feed's
quick views) are a `module.SavedViews`, drawn inside a `.fchips` row by
`{{template "saved-views" .Saved}}`: a chip and a cross for each, and the
chip that names the view shown. The page's own fields go in `Shown`, so
its handlers get them back with the name. On the server the entries are a
saved list (saved_list.go): `savedList`, `saveNamed` and `dropNamed`, the
oldest of twelve leaving first.

A data or market ranking table uses `data-narrow="cards"`, with
`data-col="title"` on the item header and `data-col="figure"` on the key
figure's.

On a card, a field one row lacks and another has keeps its place with a
dash (`data-blank="kept"`, set by app.js); a column no row fills stays
off. In a table, a stat's sub line, a small note (`.l-sub`) and a head's
summary, app.js keeps a date, an age or an amount on one line
(`.keep-whole`). A page does
nothing for either. A row marked `data-narrow="swipe"` fades at the end
that has more.

Use `.l-filterbar` on a page's filter form so header, primary pickers
(`.l-filterbar-pickers`), drawer trigger (`{{template "filter-toggle" "sheet-id"}}`),
secondary `.filter-fields` sheet, active chips (`{{template "filter-chips" .ActiveFilters}}`),
and results share one spacing rhythm across desktop and phone. Mark
desktop-only header shortcut switches `.l-filterbar-inline-only` so
they yield cleanly to the drawer on phones. A row of chips (`.l-chips`)
stays on one line that people swipe on phones; `data-narrow="wrap"` lets
it wrap instead. A list in the bar is never narrower than the choice it
shows: the fields wrap to another row instead of cutting it. Keep the
words of a choice short, and leave out `width: 100%` and `min-width: 0`
on a page's own fields, which would cut them again.

Labelled forms on phones (a `<label>` wrapping its caption and
field) share rows two-up with the submit under them; the rule holds
in a page's column layout too, where every field takes the full
width. Don't override it per form.

A block that already carries `popover` is a popover on a wide page and a
sheet on a phone, opened by one button: give the button both
`popovertarget="<id>"` and `data-sheet-open="<id>"`, and leave out
`hidden`. Without JavaScript the browser opens the popover at every
width. A fit card's "Modules" is the worked example.

### Phone and touch styles

`phone.css` is the touch and phone layer. base.html links it
last behind a media attribute, so mouse desktops never block on
it. It is split into bands (touch, phone, short landscape),
each with its own query. Shared phone treatment goes there, in
the band it belongs to. A page with substantial phone styles
keeps them in its own sheet inside the same 45rem query.
Sticky in-page bars offset from `--l-top` (or `--sticky-top` on a
page without a sub-nav), never a literal header height. A form's
fields share a row on a phone; a list takes the width its choice needs,
or a row of its own. On short landscape screens the top bar scrolls
away, and the token follows it.

### Geometry through classes

CSP forbids inline `style`, and the page must lay out with
JavaScript off, so a server-rendered element's numbers ride
classes from the `geo` template function (ui_geometry.go) that
geo.css turns back into the value, one class per digit, to a
tenth: `{{geo "w" .Pct}}` (width, %, held to 0 to 100), `"h"`
(height, %, same), `"l"` / `"t"` (left / top, %), `"r"`
(rotation, deg, the element centred on its left/top point).
Put it in the element's `class` attribute, beside its other
classes. The value is any Go number or numeric string. If a
number describes an element, it goes through `geo`, never a
style attribute or a script.

Markup that script builds writes the same classes: plan.js
carries a `geo(prop, v)` twin of the template function. Nothing
sets geometry from data attributes any more.

### Tooltips

Shell controls (nav, top bar) use `data-tip="…"`, CSS-only,
positioned by the shell's styles. Rich content tooltips (fit
modules, market chart points) are surface code (fit.js, the
chart code in app.js) with their own anchoring rules; don't
stretch `data-tip` into one of those.

Item tooltips build and place through `FitTipUI` (fittip.js). A
ring slot's opens beside the slot, outward from the ring. A list
row's (rack chips, cargo) opens at the pointer: pass the opening
event's `{ x: clientX, y: clientY }` to `FitTipUI.place`, which
flips it left of or above the pointer near an edge. Opened from
the keyboard it sits beside the row.

Any other element with `data-tip-hover` plus the tooltip's fields
(`data-tip-name`, `data-tip-sub`, `data-tip-lines` as
`label|value|good-or-bad` rows joined by `;`, optional
`data-tip-note`) gets the same tooltip on mouse hover, at the
pointer, from fittip.js's shared wiring; gate fittip.js in base.html
for its page. Touch taps still follow the element's link. Keep a
`title` on it as the fallback without JS: the wiring holds it back
while the tooltip shows. Rows without a glyph kind drop the glyph
column. The Sector HMAP's tiles are the worked example.

An explanation longer than a phrase hangs from its label: a focusable
label with a `role="tooltip"` child the stylesheet shows on hover and
focus. Mark the label `data-tip-lift` and app.js opens the child in the
top layer, so a scrolling pane or table never cuts it off. The
stylesheet places it (`position-area`), and must give it a position only
while it is not lifted (`:not(:popover-open)`). `.ab-howto`
(`abyssalhowto.html`, contracts.css) is the worked example.

### Chain map

`templates/chain_map.html` (`{{template "chain-map" .}}`) and
`static/chainmap.css` render multi-stage production and reaction
chains on the server so both the Reaction Planner and the Build
Planner share one card layout, stage spine and no-JS fallback.
Pass a `chainmap.Map` (`internal/app/chainmap`): stages sit left
to right (target first) on wide containers and stack vertically
under `@container page (max-width: 46rem)`. Setting `Interactive`
adds `data-cmap-node`, `data-cmap-feeds` and `data-cmap-uses`
for click-path highlighting.

Both planners open the same way, from a `chainmap.Finder`:
`{{template "planner-find" .}}` is the search for what to plan, with a
button to the page to pick from instead and the matches for a typed name;
`{{template "planner-blank" .}}` offers items to start from until
something is picked: `Finder.Offer` takes `chainmap.PickList`s and shows
the ones with something on them, today the account's pinned blueprints or
formulas (`chainmap.Pinned`) and the most profitable ones
(`chainmap.Top`). The worker updates `industry_slot_days` after each hub sweep.
SQL ranks the stored figures for the reader and omits losses, thin markets
and unusually high sell orders from the starter picks. Under it the card with the plan's name carries the
buttons (`.plan-headrow`, `.cmap-act`).

Both planners draw the same card: the item's icon and name, its
decision, its cost with the facts beside it, and a bar for its share.
A card has one color, its decision's, on the left edge and the bar.
A click picks a card the same way in both: one outline, its lines,
and its own inputs in the next column. The Build Planner's columns
come from plan.js, which writes this markup again for its live edits,
so a change to the card goes in both.

A card's name links to the item's page. A part that another planner makes
has a pill to it (`.cmap-link`): blue to the Reaction Planner, green to
the PI Planner (`.cmap-link--pi`). `.cmap-legend` names the colors.

The profit pop-up is shared too. A planner fills a `chainmap.Breakdown`
and renders it once with `{{template "profit-breakdown" .}}`. Its margin
tile opens it: `<a class="l-stat bd-tile" href="#profit-lines"
data-open-modal="profit-breakdown">`. Without JavaScript the same figures
stand at the end of the page.

### ISK figures

One compact form for ISK everywhere: two decimals, a no-break space,
then the unit ("312.40 M", "1.27 B", "940.00 K"; the space is U+00A0
so the unit never wraps away from its number), a whole number under
1,000, and a figure that rounds up to a whole unit takes that unit
(999,996 is "1.00 M"). Changes carry their sign ("+820.50 M",
"-1.74 B"). Share cards draw the no-break space as a plain space
(not every card font has the glyph).

A loss is red and a gain is green on every page. The amount's own sign
decides, through two template functions:

- `class="{{signClass .Amount}}"` where every figure is a gain or a loss:
  a journal, a profit, a margin. It returns `neg` or `pos`, and an amount
  without a sign is a gain.
- `{{signed .Text}}` for any other text: it colors the amounts written with
  a sign ("in +581.42 M, out -904.42 M") and leaves the rest as it is.

Zero, a dash and words stay plain. plan.js has its own `signClass(number)`. Text
that sits on a colored bar, and a chart's scale, keep the text color.

- Go: `humanize.ISKCompact` and `humanize.ISKCompactSigned`.
- JS: `EveSynapseContent.iskCompact(v)` in app.js, the same rules
  (pinned by jstest/isk.test.js against the Go cases). Don't write
  a local formatter in a page script.
- Exact figures (tooltips, the full line under a hero number) use
  `esi.FormatISK`. Chart axis ticks drop trailing zeros ("15B",
  "12.5B"); they label a scale, not a figure.

## Layout

`layout.css` owns where a page's regions go and how they collapse.
A page composes from its parts; its own sheet styles what the
content looks like, never where it goes or when it stacks. That
is the whole rule, and `TestFrameworkPageSheetsMeasureTheirOwnSpace`
holds it for every page on the framework.

### The design language

One job has one part, and the part looks the same on every page. A
reader who has learned one page then knows the next one before reading
it. Find the job here and use its part as it is.

| The job | The part | Why this one |
| --- | --- | --- |
| Figures that belong together: what a page opens with, a hull's slots, a report's totals | one `.l-split` of `.l-stat`, under the page's toolbar or subject. It measures itself, so the same card works in a panel or a drawer | one block with dividers reads as one set of facts, and has one light instead of five side by side |
| ISK destroyed and lost over time | `{{template "isk-flow" .}}` from a `module.ISKFlow`: Killmails by day, Past Fleets by week | one chart, so the same bar means the same thing on both |
| The training ahead of a character | `{{template "training-bar" .}}` from a `module.TrainingBar`: the character page and Skill Plans | the same colors mean the same thing on both: in training, queued, planned, pulled in by a plan |
| When in the day something happens | `{{template "hours" .}}` from `module.DayHours`: the pilot page and the Intel Workbench's pilot inspector | 24 bars show at a glance when a pilot plays, and both pages show the same ones |
| Figures with a state each: ISK won or lost, a widget's counts | `.l-tiles` of `.l-stat`, with `.l-tiles--money` where the state is a gain or a loss | the state lights the tile it belongs to, and nothing beside it: that is what separate tiles are for |
| What a page is about: a pilot, a place, an item | `.l-subject` in an `.l-panel` | the picture, name, tags and ways onward sit in the same place every time |
| How far a block stands out | flat, without a class. Raised (lit from above, with a shadow) are a tile in the color of its state, the row of tiles a page opens with (`.l-focus`) and Home's glance tiles. `--edge-light` is the color, for a state | the light has something to say there. On a plain tile it only looks heavy, and across a wide card, or behind fields, rows and text, it reads as a hollow |
| The one block a page opens with | `.l-focus`: a bright line along the top of the subject, the filter bar, the split card or the row of tiles | it says "start here", so a page has one, and a pop-up has its own |
| Light inside a block | money tiles with a state, pop-ups, and linked figures under the pointer | keep focus panels and Home glance tiles neutral |
| The block under the pointer | the same light, brighter, with its fade kept: in the state's color, or the theme's where there is no state. A card that is flat at rest catches it along its top and right | the fade is what makes it light; one color all the way around is only a box |
| A line inside a block: under a heading, between rows | `--hairline`, a neutral gray | the theme's color is for a pick or an action, and a divider is neither |
| A gain, a loss, a warning | `--good`, `--bad`, `--warn`; an amount takes its color from its sign with `signClass` or `signed` ("ISK figures") | one color for each meaning, no page decides it for itself, and the color vision modes re-color all three in one place |
| Something that opens | `--gold`; the pills from one planner to another keep the color of what they lead to (`.cmap-link`) | a gold word is always a link, so a figure or a warning is never gold |
| The pick in force | a switch fills with `--accent`, lit like the landing page's main button; a chip, a card or a row in a list takes `--sel-bg` and `--sel-edge`. A switch that means good or bad keeps that color, on and off: Deals only is `--good` | a switch always has one pick, so it can be loud; a list can have many |
| Things people choose by their look: fits, rolled modules | `.l-cards` of `.l-card`, each with its picture's color behind it | the picture is how a reader finds one again; facts people compare down a column stay a table, and a page can offer both |
| A list with many filters | the console, filters in the list pane | the filters stay beside the results, and both sit in one frame |
| A search with a few fields | `.l-panel.l-filterbar` over the results' own `.l-panel` | the question and the answer are two blocks |
| A field with a name | the name over the control: a `<label>` with a `<small>` in a filter bar, `.field` with a `.field-label` in a form | a name above its box keeps the box's full width at any size, and the names of a row line up |
| Choices that each need a sentence: settings, permissions | `.l-settings` of `.l-setting`: what it is and what it does at the left, its control at the right | a choice with a consequence is made with its sentence in sight; a field whose name says it all stays a `.field` |
| Moving between the pages one corporation, alliance or community is run from | the `owner-head` partial (sectiontabs.html): the chooser or the name, then an alliance's or a community's pages as an `.l-tabbar`; a corporation's are in the site menu, which keeps the one picked | the one picked stays picked from page to page, where an alliance's or a community's link in the menu starts over with the first one |
| The size of the controls | two sizes, never mixed in one component. Regular: a page's head, the bar it opens with, a form, a page of settings, a pop-up (`.l-head`, `.l-filterbar`, `.seg-row`, `.l-settings`, `.modal`, or `.controls-lg` on anything else). Small: six filters or more together, a pane, a table, a pop-up that is a list of boxes (`.l-filterbar--stack`, `.l-filterbar--side`, or `.controls-sm`). The size is the height, `--control-h`; the text in both is `--fs-xs` | what the page is for is easy to hit; a dense set stays in sight without a scroll |
| A pane of filters | no scroll until the reader opens something: short fields two to a row, and the closed control says what is chosen | the button that sends it stays in sight |
| Rows that fold under a heading, in a pane of filters or a pop-up | `.l-group`, a `<details>` with a `<small>` count in its `<summary>` | a long list opens as its few headings, and works without a script |
| A number the page can work out by itself | the box holds that figure, and `data-own` names it so the page sends only one the reader changed. The server holds it to its limits and shows the one it used. A typed figure stays until its box is emptied. Without a script every box is sent as it stands | a figure nobody typed never sticks to the next pilot or structure |
| Narrowing one table | a box or a switch in that table's panel head | it changes that table and nothing else |
| A question before something is lost | `data-confirm` on the form, or `EveSynapseContent.ask` from a script ("Modal") | the button that goes ahead says what it does, and No has the focus, so a stray press loses nothing |
| One of a few: a view, with one always on, or a set of filters, with none open at first | `.l-seg` | a joined box says "pick one" |
| Filters that can be off | `.fchip`; the ones in force from the `filter-chips` partial | loose chips say "any of these" |
| A view worth coming back to | the `saved-views` partial, beside the filters in force | the reader names it where they made it, and it is one press from then on |
| The channel a report came from | `.ch-from`: the `ch-ico` mark, then its name, ahead of who and when | the same mark in the same place says where intel is from before it is read |
| Sections of a page or a work panel | `.l-tabbar` | an underline says "more of the same thing" |
| The one thing a page is for | `.btn.btn-main` | it is only loud when it is alone, so a small filter bar's Search is a plain `.btn`; Contract Search, which is a search page, fills it |
| A status word or a kind | a badge, which sets its color and nothing else | the box comes from the word's color (style.css, "The box a badge") |
| The state of a row or a card | a colored left edge | it lines up down a list; a colored top would read as an opening figure |
| A share of a whole | `.l-meter`, in `--data` unless it carries a state | a colored bar means something is good, bad or running out |
| A skill's levels | the five boxes of `module.SkillLevels` | light is trained, blue is in the queue, light blue is only planned, and gold is level V: the colors of the game's own skill window |
| More pages | the `pager` partial; a feed that has no count puts its "Older" link in `.l-pager` | one place and one look for "there is more" |
| A point in time | `humanize.Moment`: `Jan 24, 16:05 UTC`, with the year when it is not this one; a column of records keeps `2026-01-24 16:05 UTC` (`humanize.Finish`) | a sentence reads like a sentence, and a column lines up |

Three times keep a form of their own. A planned fleet names its weekday
first (`Tue 2026-12-29 03:00 UTC`), because people plan by the day. A
clock with no date says `EVE`, the clock in the game. A chart's axis
writes `Dec 24`, because a label has little room.

**Before you make a new part**, look for the job above and in "The kit".
If a part does the job, use it, and change the part itself when it falls
short, so every page gains. A new part needs a job that none of these
does. Give it a row here with its reason, and a piece in the kit, in the
same pull request. `TestPageSheetsDoNotRestylePieces` fails a page sheet
that restyles a kit piece.

### Three rules

1. **Measure the space you have, not the window.** A framework page
   wraps its content in `.l-page`, and the console measures itself.
   Both are size containers. Use the parts below, or a container
   query (`@container page (…)` or `@container console (…)`), when
   something must change with width. Never a window-width
   `@media` in a page sheet: the sidebar opens, collapses and hides,
   so the window says nothing about the page's room.
2. **Collapse into something usable.** Fitting is not enough. When a
   page runs out of room it shows fewer things, never a longer
   stack of everything: one level of a console at a time, the
   pane's search and filters at its top, an obvious way back.
3. **Nothing fixed inside a page.** A size container is the
   containing block for fixed children. Overlays inside `.l-page`
   use the console drawer or the top layer (the modal, the sheets).

### The frame

- The top bar, sidebar and section tabs use opaque theme colors.
  Sidebar width changes in one step to avoid repeated page layouts.
  The sub-nav (`.subnav`) docks under the top bar.
- The page body shares the gutters' gradients without the stars.
  Reserve backdrop filters for floating menus and Home widgets over
  the sky. The phone navigation bar stays opaque.
- In-page sticky bars park on `--l-top` (under the top bar and the
  sub-nav), never on a literal height.

### Tokens

- Spacing: `--space-1` to `--space-6` and `--gutter`, each fluid
  between a floor and a ceiling. Use them for gaps and padding
  instead of fixed rem values that jump at breakpoints.
- Surfaces follow the scheme's ground and panel colors. The interior
  page's nebula wash is a fixed, opaque viewport layer, clipped to the
  page body by the decorative `.page-wash-layer` (no backdrop blur).
  The footer continues the same light and fades it toward the background.
  Do not place page controls inside the layer. Home and flat backdrop modes
  retain their own surface treatment.

  | Token | For |
  | --- | --- |
  | `--surface-page` | opaque base of the page and gutter lighting |
  | `--page-sky` | the shared nebula softened with its own ground color, without stars |
  | `--surface-well` | set into a panel: a console's list, a picture's ground |
  | `--surface-inset` | the solid ground behind pinned content |
  | `--panel-fill` | solid fill for panels, consoles and tiles, tinted by the page color |
  | `--surface-directory` | the darker opaque directory alongside a console's main pane |
  | `--input-bg` | the inset field surface |
  | `--surface-raise` | what stands off a panel: a button |
  | `--row-alt` | a box on a panel; see-through, so a box inside that one is a step lighter again |
  | `--surface-pane`, `--surface-float` | drawers, bars, anything over content |
  | `--map-space` | the ground of a star map |

- Colors, each with one meaning. A scheme and a color-vision mode set
  the same names again, so a page never writes a hex value or names a
  scheme:

  | Token | For |
  | --- | --- |
  | `--accent`, `--on-accent` | an action or a pick, and the text on it |
  | `--ink` | the text on any other bright fill: a pill in `--good`, a bar's segment |
  | `--gold` | a link |
  | `--glyph` | an icon that belongs to the site's own frame |
  | `--good`, `--bad`, `--warn` | a gain, a loss, a warning |
  | `--info`, `--info-ink` | a note that is neither, and its text |
  | `--neutral`, `--unknown` | a share with no side, a value not known |
  | `--level-v`, `--level-queued` | a skill at level V, and a level in the queue |
  | `--ser-*` | a chart's series: line, total, volume, averages, orders |
  | `--pie-0` to `--pie-5` | a pie's slices, largest first |
  | `--sec-0` to `--sec-10` | security status, from -1.0 to 1.0 |
  | `--res-*`, `--res-*-bar` | the four damage types, as text and as a bar |

- Layers, lowest first: `--z-pop` (a pop-over), `--z-bar` (the top and
  bottom bars), `--z-sheet` (a drawer), `--z-full` (full screen),
  `--z-modal`, `--z-palette` (quick jump). A plain number only orders the
  pieces inside one part.
- Use `--panel-edge` around containers, `--glass-edge` around controls
  and `--flyout-edge` around floating menus. All three use the same
  resting edge, mixed once from 3% of the theme's bright text color
  in style.css. Keep row separators on `--hairline` and inset details
  on `--box-edge`. Preserve visible focus, selection and status colors.
  Navigation labels use the text color. Menu group names
  and links in content use `--gold`. Mark selection with the accent and a background.
  `TestLinesUseSharedColors` fails a border in a fixed gray.
- Ground: `--ground` is the color of the
  block something sits in: `.l-panel`, `.l-panes` and `.l-pane--dir` set
  it, and whatever pins itself over scrolling content (a table's first
  column, a pane's bar) paints with it. A block with its own background
  sets `--ground` too.
- Selection: `--sel-bg`, `--sel-edge` and `--sel-row`, all from the
  theme's accent, so every scheme highlights in its own color. Never a fixed color for "selected".
- Figures and bars: `--track` is a bar's groove, `--data` its fill.
  `--good`, `--bad` and `--warn` are a figure's states and follow the
  colorblind modes.
- Sides: `--side-1`, `--side-2` and `--side-3` tell up to three parties
  apart on one page, such as the sides of a battle. A party keeps its
  color in every bar, key and chart of the page, always with its name
  beside it: text never wears a side's color. The three are apart for
  every kind of color vision, and each colorblind mode has its own set
  (bg.css), clear of that mode's `--good` and `--bad`. The share cards
  draw them from `card.Sides`.
- Accent: it marks the action and the selection, nothing else. As text
  it is `--accent-text` (three schemes have an accent too deep to read),
  and text on a filled accent is `--on-accent`.
  Anything in the theme's color names `var(--accent)`,
  and a wash, edge or glow mixes it to strength with
  `color-mix(in oklab, var(--accent) N%, transparent)`. Never a
  literal ember (`#ff6a1a`, `rgba(255, 106, 26, …)`): a scheme
  cannot reach it, so it stays orange on every scheme. bg.css
  re-tints only the few rules whose default is a lighter or darker
  ember than the accent.
- Hologram: `--holo`, `--holo-hi` and `--holo-lo` (bg.css), the
  fitting hologram's glow, line and shadow colors, by default the
  scheme's ring colors. fitholo.js reads them resolved from its
  canvas and again when `<html>` changes scheme, so a scheme
  re-tones the hologram by setting these three.
- `--tap`: the smallest touch target (2.75rem).
- `--t-quick`: how long a control takes to answer a hover or a press
  (140ms).
- Depth: light comes from above. Every block standing on its own has
  the same frame: one hairline and `--lift`, the shadow under it
  (`.l-panel`, `.l-panes`, `.l-split`), and lies flat. A button adds
  `--lit`, a lit top edge. A tile with a state's color is raised, and
  `.l-focus` draws the line a page starts with (layout.css, "Depth"). The classes only set tokens,
  and one rule draws them, so what uses a tile somewhere else changes
  these and nothing more: `--edge-light` (the color of the
  light and of the top line: a state's; neutral light and the theme's
  line without it), `--edge-ground` (what the block is made of; Home sets
  glass), `--edge-line` (its border), `--edge-glow` (how strong the light
  inside is) and `--edge-lamp` (the light under the pointer).
- The default look is the `:root` values in style.css and layout.css: a
  neutral dark whose lines and washes are white. A scheme (bg.css) names
  its own `--panel` and inks, and the steps follow from them, so a new
  scheme never lists surfaces.

### Type roles

Type is information. Each attribute says one thing everywhere, so a
reader learns it once and reads every page by it:

- **Face** says what kind of text it is. Rajdhani capitals
  (`--font-display`) are the interface talking: titles, labels,
  column headers, buttons, tabs, chips, badges. Eve Sans Neue
  (`--font-body`) is the data and the sentences: names, places,
  values, descriptions. The figure face (`--font-num`) is a figure
  that stands on its own: a KPI value, a total, a count in a chip.
  Prose (`.prose`) explains.
- **Size** says rank. One step per level, never a one-off.
- **Weight** says emphasis or state, never decoration. Regular is
  the norm; bold marks a group or category row, a total, unread or
  new, or the one figure a panel exists to show. A list entry's
  name is never bold: its color already marks it.
- **Color** says what the text does. Gold (`--gold`) opens
  something. `--text` is plain data, `--text-bright` the name of a
  row that does not link. `--muted` is secondary (sub-lines, units,
  timestamps). Status colors (`--good`, `--bad`,
  `--warn`) carry a state and nothing else. Titles and figures are
  plain, so gold always means a link and the accent always means an
  action.

| Role | Face | Size | Weight | Color |
| --- | --- | --- | --- | --- |
| Page title (h1) | display caps | `--fs-4xl` | `--fw-display-strong` | `--text-bright` |
| Panel title (the heading a panel opens with, h2 or h3) | display caps | `--fs-xl` | `--fw-display` | `--text-bright` |
| Card, pane or Home widget title (h3, `.l-pane-title`) | display caps | `--fs-md` | `--fw-display` | `--text-bright` |
| Kicker (a sub-section inside a panel) | display caps | `--fs-xs` | `--fw-display` | `--text-bright` |
| Label (field label, filter group, legend; `.l-label`) | display caps | `--fs-2xs` | `--fw-display` | `--muted-2` |
| Column header (`thead th`) | display caps | `--fs-2xs` | `--fw-display` | `--text-bright` |
| Stat label (over a tile figure) | display caps | `--fs-xs` | `--fw-display` | `--muted-2` |
| Button, tab | display caps | `--fs-xs` | `--fw-display` | as its rule |
| Chip (a filter control) | display caps | `--fs-2xs` | `--fw-display` | `--muted`, on: `--text-bright` |
| Badge (a status word) | display caps | `--fs-2xs` | `--fw-display` | its tone |
| Security status | figure face in a pill | `--fs-2xs` | `--fw-num` | `.sec-N` |
| Data (cells, list rows, row headers) | body | `--fs-sm` | 400 | gold if it links, else `--text` |
| Sub-line (under a name; `.l-sub`) | body | `--fs-xs` | 400 | `--muted` |
| Figure (tile value, total; `.l-fig`) | figure face | by its tile | `--fw-num` | `--text-bright` |
| Prose (an explanation; `.prose`, `.l-note`) | body | `--fs-xs` | 400 | `--muted` |
| Hint (under a control) | body | `--fs-xs` | 400 | `--muted` |

#### Weights per platform

Each desktop system draws the same font weight differently, so the
display and figure faces take their weights from tokens, and style.css
evens out the rest from a mark on `<html>`. boot.js sets it before
first paint: `data-os="windows"` or `data-os="linux"`. macOS, phones
and anything else get no mark and the defaults.

| Token | Used for | Default | Windows |
| --- | --- | --- | --- |
| `--fw-display` | the display face in every role above that names it | 600 | 500 |
| `--fw-display-strong` | a bold display face, such as the page title | 700 | 600 |
| `--fw-num` | the figure face | 600 | 500 |
| `--fw-num-strong` | a bold figure, such as a total | 700 | 500 |

- Windows draws a weight heavier, so the tokens step lighter there
  (`:root[data-os="windows"]`): one weight, and two for
  `--fw-num-strong` (below).
- The figure face covers digits, comma and period only, with files
  at 400, 500 and 600. Under `--fw-num-strong` the digits draw from
  the 600 file and the letters and signs around them ("B", "ISK",
  "%") from Eve Sans Neue at 700. On Windows it is 500, so the
  digits step down like every other figure; the letters go two
  steps.
- A figure or label one step lighter than its role (a unit inside a
  bold figure) takes `calc(var(--fw-num) - 100)` or
  `calc(var(--fw-display) - 100)`, so it steps down on Windows too.
- Linux (Chromium) snaps glyphs to the pixel grid, which reads thin
  and jagged at these sizes, so `:root[data-os="linux"] body` sets
  `text-rendering: geometricPrecision` and draws the true outlines,
  as macOS does.
- `body` sets `font-synthesis: none`. The browser never fakes a
  weight; it draws the nearest real file instead, because a faked
  weight is what makes text look bloated on Windows.
- `-webkit-font-smoothing` stays `auto`. Thinning text on macOS only
  widens the gap with Windows.

Never write a literal 500, 600 or 700 for the display or figure face:
name the token. Body text (Eve Sans) is not tokenized.

In style.css each role is one rule under "Type roles", and a class
takes a role by joining that rule's selector list. A page sheet
gives a member its shape, spacing and tone, never its face, size,
weight, case or letter spacing.

### Page parts

"The kit" lists every part with what it does and what can be changed on
it. These are the rules that go with them:

- **The page** (`.l-page`) spaces its blocks: its gap is the only space
  between them. A block's own top and bottom margins are zeroed, so a page
  sheet never spaces them.
- **The page head** (`.l-head`) puts the picker and the action on one row on
  a phone. Actions too wide for that take their own row.
- **Tiles** (`.l-tiles`) count themselves, so a tile that is only
  sometimes there needs nothing extra, and a row never splits 3 and 1.
  They count from the page's width, so a row inside
  a panel or a side pane takes `.l-tiles--fit`, which counts from its own.
- **A split card** (`.l-split`) counts and measures itself, wherever it
  stands: two to a row on a phone, up to six in one row, seven to ten in
  two even rows until there is room for one (64rem for seven or eight,
  80rem for nine or ten), and the last row always fills. A name of several words
  does not fit a cell: put that in a list of facts.
- **What holds a block spaces it.** A panel has no margin of its own, and
  tabs, headings and buttons drop theirs inside a stack, a row or a heading
  row. If two blocks touch, put them in an `.l-stack`; never give one a
  margin.
- **A panel** (`.l-panel`) that stands on its own in the page body has one
  hairline and the shadow under it, and lies flat. That holds for the
  older `.card` and `.searchpanel` too (style.css,
  "A block standing on its own"). A block inside another one flattens to
  a cell, because the outer block carries the depth. Nest a block only
  when it really sits in another.
- **A tile is flat** like every other block, until its state gives it a
  color (`.l-tiles--money`): then it is raised and lit in that color, and
  stands out from the plain ones beside it. `.l-focus` goes on one block,
  at the top: the subject, the filter bar, the split card or the row of
  tiles, which it raises. Each scheme uses the same accent line at the
  top and keeps the interior neutral. Home glance tiles keep their
  state in the figures and meters. Money tiles can use `--edge-light` for
  a state. The frame uses the tile's `::after`.
- **Tiles that filter a list:** build a `figureTile`, give it its filter
  with `.filters(current, value, href)`, and draw it with
  `{{template "figure" .}}`. Pressing the tile in force clears it.
- **The subject** (`.l-subject`) is what the page is about: `.l-pic` for
  the picture, `.l-subject-id` for the name, the tags and the ways onward.
  It comes first, in an `.l-panel`, and the page's figures follow it.
- **`.l-root`** marks what belongs to the page's top level (summary cards,
  overview tables, banners). On a narrow page it steps aside once the
  reader goes below the console's top level.

**No intro lines.** A sentence at the top of a page stays only if it
says how a figure is worked out or what to do next. A page whose tables
speak for themselves opens with them.

### Colors and themes

Dominion v4 is the default. Its id is the empty string and the browser
omits `data-scheme`. The eight faction schemes use the same rules for
surfaces, text, and controls. All CSS files below live in
`internal/app/static/`.

| Change | Where to edit |
| --- | --- |
| Dominion palette | `style.css`, the block shared by `:root` and `.sw-default` |
| Faction palette and picker preview | `bg.css`, the block shared by `html[data-scheme="<id>"]` and `.sw-<id>` |
| Text, links, hover, and focus | Shared roles in `style.css` |
| Surface depth, selection, and text on filled controls | `layout.css` |
| Lighting, faction status colors, and vision overrides | `bg.css` |

Use OKLCH for palette inputs. `--sch-core` is the accent, `--sch-hi`
the highlight and default link color, and `--sch-end` the deep end of
the ramp. Set `--sch-gold` when links need a different color. The two
sky colors are `--sch-ground` and `--sch-ground-2`. Set `--panel` for
the surface base and `--text-bright`, `--muted`, and `--note` for ink.
The picker reads the local palette directly so changing the active
theme leaves every preview intact.

Use Oklab for shared mixes. For example, `--surface-inset` mixes
the panel and page colors. `--panel-fill` uses that result, and
`--surface-directory` darkens it for the side pane. Change the shared
mix to adjust depth across all schemes. A page consumes the resulting
role, such as `var(--panel-fill)`. Keep the sRGB conversion on
`--holo`, `--holo-hi`, and `--holo-lo` because the WebGL reader expects
RGB channels.

Define inputs and derived roles on the same root element. CSS resolves
references before inheritance. The custom palette supplies
the same inputs and keeps the shared roles in place. Keep profit,
loss, and security colors independent of the accent. Charts use their
own series tokens, some of which follow the scheme. Apply `data-vision`
overrides last so a reader can change color vision mode without
switching palettes.

Use `--accent-text` for accent-colored text and `--on-accent` for a
label on a filled control. If the label loses contrast on a gradient,
adjust `--accent-light` for buttons and `--accent-blend` for selected
tabs. Triglavian uses its red highlight for both.

#### Accessibility and the Customizer

The shared picker in `themepicker.html` uses the standard `data-tabs`
behavior in Settings and Home. Choosing a preset disables the personal
palette and retains its sliders. Reset clears the saved values. Contrast
and color vision stay independent of that choice.

`ui_theme.go` stores `contrast` and `custom` in the existing account
theme. An empty custom string clears the palette. Otherwise, for example,
`1,285,340,255,65` means enabled, accent hue, link hue, nebula hue
(0–359 degrees each), then glow strength (0–100 percent). Keep the Go
validator and `EveSynapsePalette` in `boot.js` in sync. Only bounded
numbers reach CSS. The server renders `data-palette` and `data-contrast`.
The bootstrap applies the palette before paint. Signed-out and demo
visitors use browser storage. Older clients can omit both fields.

`bg.css` derives the custom OKLCH hues and glow colors. The static
`--page-wash` paints the same light behind the stars and inside the
page. The page omits stars and uses `--sky-veil` to soften the glow.
High contrast increases the veil, text brightness and edge opacity.
Use `--input-bg` for fields.
Dropdown lists need an opaque surface to hide the content behind them.

Check the picker on a phone and desktop with a preset, a custom palette,
both vision modes and high contrast. Reload after changing one option,
then switch presets and re-enable the saved palette. Verify the starfield
and Minimalistic modes too.

#### Performance

Settings adds a Performance tab to the shared theme picker. The map
renderer follows the View menu's `evesynapse-map-renderer` browser
preference. The 3D ship form posts to `/settings/fitting`. The standalone
landing page and Settings load `landing-motion.js` before their controls.
Use `EveSynapseLandingMotion.read()` and `.write("on" | "off")` to
share the `landing-motion` cookie, with local storage as the fallback.
Reduced motion still takes precedence.

#### Adding a faction scheme

1. Add its id, name, and description to `themeSchemes` in
   `internal/app/ui_theme.go`. Keep Dominion first. Signup, Settings,
   Home, validation, and the first paint share this list.
2. In `bg.css`, copy a paired palette and swatch rule, starting with
   `--sch-hi`. Give both selectors the same id. Add the separate
   status block starting with `--recycled`. Check the wordmark,
   accent text, and fitting ring for any needed adjustments.
3. Check the profile card colors in `internal/card/theme.go`. Cards
   render outside the browser.
4. Run `go test ./internal/app -run '^TestEveryThemeIsComplete$'`.
   In Settings, Interface, switch between Dominion and the new scheme
   with each color vision mode. Check the picker, text on panel fills,
   both ends of selected controls, and the fitting hologram. Aim for
   at least 4.5:1 for normal text. Check phone and desktop widths.

### The home grid

The home is a grid of widget cards on its own sheet, `home.css`,
inside `.l-page`, so it measures the page and never the window.

- **Columns** come from the page's width: three when the page is
  at least 60rem wide, two from 36rem, one below. A card takes
  `gw1`-`gw3` columns and `gh1`-`gh4` rows (its stored size); with
  two columns a width of 3 draws as 2, and with one every card is
  full width. `--home-cols` on the grid carries the count to
  home.js.
- **Rows**: with two or three columns every row is `--w-row` tall,
  growing with the page, and a card is exactly its cells. Cards are
  size containers there (`container: widget / size`), so their parts
  can read the box. Below 36rem rows are auto and cards are only
  inline-size containers: a size container with an auto height
  collapses to nothing. The one exception is a form declared with
  `Grow` (the Briefing and At a Glance bands, the Fleet Overview tables): its card
  is as tall as what it draws, home.js writes the grid's row tracks
  so the rows it spans take that height (`homeRowTracks`; a row it
  shares with another card keeps at least `--w-row`), and with
  `GrowRows` its scrolling list (`data-w-scroll`, rows marked
  `data-w-row`) shows that many rows, then scrolls inside.
- **Placement**: home.js writes each card's `grid-column` and
  `grid-row` through the CSSOM. `homePack` puts each card at the
  first free spot at or after the card before it, so cards keep
  their order and a hole stays until the reader fills it; on a grid
  narrower than three columns `homeFillGaps` then closes a hole
  beside a card by widening it, or under one by lengthening it, only
  to a size the card declares. In Customize the holes show as "Add
  a widget" cells: the widget picked there goes into that hole, at
  the largest size it allows that the hole holds. It runs on load,
  on content-ready, when the grid changes width, and inside every
  Customize change. Without JavaScript the span classes and row
  placement lay the grid out.
- **Dragging** reads intent from where the pointer rests: the middle
  of another card swaps the two (each keeps its size), its edges put
  the card beside it, an empty cell puts it there (`homeInsertAt`
  finds the place in the order that moves the other cards least).
  Held still a moment, the card fits the space instead: a swap
  trades sizes, a move into a space takes the largest size the free
  cells hold (`homeFitSpace`). The slot says which and fills a bar
  while the hold counts. Each intent is laid out from the order the
  drag started with (`homeReorder`), so passing over cards leaves no
  trail, and the drop saves order and sizes in one call.
- **Fitting** (fixed rows): a list marked `data-w-fit` (its
  children are its rows) shows the whole rows that fit, and a line
  after it says how many more there are, linking to the card's
  `data-href`. When the card still does not fit, its parts after the
  first are not drawn, the last first: a card never shows a part cut
  in half; in a kit body the parts are the `.w-body`'s children.
  `homeFitCount` is the pure count. Where cards take their
  content's height (auto rows, one column) the server's cap
  (`data-w-over`) holds, with the same line.

### The console

The master-detail page: a directory, a main pane and an inspector.
Assets and the Character overview are the worked examples.

```html
<div class="l-console" data-depth="1" data-land-top>
  <div class="l-panes">
    <nav class="l-pane l-pane--dir">
      <div class="l-pane-bar"><h2 class="l-pane-title">…</h2> …filter…</div>
      … entries, each <a … data-l-step="in"> …
    </nav>
    <section class="l-pane l-pane--main">
      <div class="l-pane-bar"><a class="l-back" data-l-step="out" href="…">Directory</a> …search…</div>
      …
    </section>
    <aside class="l-pane l-pane--insp">…</aside>
    <a class="l-scrim" href="…close…" aria-label="Close" tabindex="-1"></a>
  </div>
</div>
```

- **Depth comes from the URL.** The page renders `data-depth`: 0
  with nothing picked (the directory is the reader's place), 1 with
  a directory entry open, 2 with a row open in the inspector. The
  server already knows this from the query; no script decides it.
- **A script asks how many panes show.** `EveSynapseContent.panes(con)`
  is 1 in the phone's form, 2 or 3 side by side, and 0 without a
  console. Don't measure the width for it.
- **A script that opens a pane in place says so.**
  `EveSynapseContent.stepTo(href)` adds the step to the browser's
  history, so Back closes the pane again. Call it before the page
  changes, while the reader's place can still be read. Never call
  `pushState` yourself: Back would change the address and leave the
  page as it is.
- **The console shows as many panes as fit, always the deepest.**
  70rem and up: all three side by side (the inspector's column
  opens with it). 46 to 70rem: directory and main, and an open
  inspector is a drawer over the main pane with a scrim that closes
  it. Under 46rem: one pane, the reader's own level.
- **Every pane has a bar.** `.l-pane-bar` is its top: sticky, and
  the home of the pane's search and filters, so they stay at the
  top in every form. `.l-back` in the bar returns one level; it
  shows only while the pane it returns to is off screen, so it is
  the native back control on a phone and invisible on a desktop.
  `.l-close` closes the inspector: every one has it, in this bar, and
  it shows wherever the inspector can be closed.
- **Level links carry `data-l-step`** (`in` or `out`). With one
  pane showing they land at the console's top like a new screen;
  side by side they keep the reader's place (swap.js).
- **An ambient inspector** (`data-insp="ambient"` on the console)
  is one that shows a default detail before anything is picked. It
  takes the third column in the wide form and stays out of the way
  in the others until a pick opens it.
  A main pane of cards needs it: a column that opens with the pick takes
  room from the grid, and the card just pressed jumps to another place.
  My Colonies is the example.
- **An inspector over the list** (`data-insp="over"` on the console)
  is for a main pane that needs the whole width, like the Trends
  ranking table. The drawer form holds up to 120rem, so opening an
  item never squeezes or hides the list's columns; only from 120rem,
  where both fit, does the inspector sit beside it.
- **Escape leaves an open inspector** (app.js) by the way out that
  shows, `.l-close` or on a phone `.l-back`, unless the reader is typing
  or in a dialog. A page writes no close link or key handler of its own.
- **A list pane that holds only filters** takes `data-narrow="above"`: it
  stays beside the results down to 34rem, and under that it goes above
  them instead of being a screen of its own. Its bar says "Filters", with
  "Clear filters" there only while one is in force, and its button names
  what it brings: "Show offers", "Show fits", "Show contracts". LP Store,
  Contract Search and the loadout lists are the worked examples.
  Beside its results the same filter-only pane offers a Hide control in
  its header, or uses its existing native disclosure. app.js keeps the
  fields in place, gives the directory track's room to the results, and
  puts Show filters in the results bar. The choice is local to this page
  in the browser tab. The controls step aside when the filters move
  above the results; the existing phone sheet and filter values stay
  unchanged. Directory panes without `data-narrow="above"` never collapse
  this way.
- **A main pane made of panels** goes in `.l-panes.l-panes--bare`, which
  draws no frame around them, and an open inspector is a panel beside
  them. The pane is the size container `page`, so its parts rearrange as
  it narrows. The market's item page and the battle report use it.
- Column widths are the page's: set `--l-dir` and `--l-insp` on
  its `.l-panes`.
- Without JS every level is a plain link and the server renders
  the right one.

### The quick look (`look`, `data-look`)

A page that names pilots, corporations, alliances, items or killmails can
show any of them in its inspector, so its reader looks something up
without leaving. The links stay plain links to the full pages. `look.js`
answers a plain click on one, and a clickable row's, with the quick look;
a new-tab click, and every click without JavaScript, goes to the page.

To give a page one:

1. Put its body in a console without a directory: `data-look` on the
   `.l-console`, `data-depth="{{if $.Look.Key}}2{{else}}1{{end}}"`, and
   `{{template "look" $.Look}}` as the last thing in the `.l-panes`.
2. Set `data.Look = app.pageLook(r)` in its handler.
3. Add the page to the `look.js` and `kill.css` lines in base.html.

The address names what is open (`?look=pilot-90000001`; the other words
are `corporation`, `alliance`, `item` and `kill`), so Back closes it and a
copied address opens it. `/look/{key}` serves the content alone. It comes
from the loaders the full pages use (`loadLook` in look.go), so a fact
added to a page's view is there to show, and `templates/look.html` says
which ones the quick look does show: few, with the link to the full page
first. A new kind takes a line in `lookTarget`, a case in `loadLook`, a
block in the template and its page's address in look.js.

In the page, every link to what is open takes `aria-current="true"`, and
the row that is about it (its `data-sel`, or its first link) the class
`on`. The battle report is the worked example.
`kill-record` (kills and losses), `kill-worth`, `kill-fitting` and `kill-attackers` (one
kill) are also the Intel Workbench's and the Killmails page's inspectors.

### Checking a page

A page is done when it is right at every width, not at three.
Sweep it from 320 to 1600px in 20px steps, with the sidebar open,
collapsed and hidden: zero page-level sideways overflow, zero
panels or tables painting outside their box. Then walk it on a
phone width as a reader would: the first screen answers the page's
question, every pick opens a screen that starts at its top, back
returns, and search is where the thumb expects it.

**What the tests stop.** Each shared piece is declared in
`internal/uikit` (what it is, its phone version, its classes, an
example), and these fail when something would break it:

- `go test ./internal/uikit`: a piece with no phone version or an example
  that does not draw, a class in layout.css that belongs to no piece, a
  `data-narrow` or `data-col` value no piece offers, and a page sheet that
  restyles a shared piece. When a page needs a piece to look different,
  set one of its knobs (`--l-gap`, `--l-stat-color` and the like) or give
  the piece a new form that every page can use.
- `go test ./internal/devtools`: a piece that runs out of its box anywhere
  from 320 to 1600 pixels.
- `go test ./internal/app -run TestEveryPageFitsAtEveryWidth`: a page in
  the menu that does.
- `go test ./internal/app -run TestTemplatesUseOnlyFieldsThatExist`: a
  template that reads a field its page's Go type does not have, in any
  branch. It names the file, the line and the field.

The two width tests draw in a headless Chromium or Chrome and are skipped
without one, and under the race detector. Run them after a layout change.
`/dev/kit/check` on the dev server runs the same check by hand.

## The kit

Every shared piece, from its declaration in `internal/uikit`. To change
this list, change the piece and run the command below; a test fails while
the two differ.

<!-- kit:start. Written from internal/uikit by: go test ./internal/uikit -run TestGuideListsTheKit -update -->

### Kit: Page

**Page** (`/dev/kit/page`). The box every page body goes in. Everything inside it sizes itself from this box, never from the window.
With less room: its parts stack in one column, in the order they are written.

- `.l-root`: on a part: it steps aside on a phone once the reader opens something in a console, so the next screen starts at its top

**Page head** (`/dev/kit/page-head`). The first lines of a page: the pilot or scope picker, one line that sums the page up, and the main action.
With less room: the picker and the action share the first row, and the summary runs under them. Without a picker, the summary and the action share the row.

- `.l-head-title`: a page about one named thing says its name here
- `.l-head-pick`: holds the picker; it hides itself while it is empty
- `.l-head-sum`: the one-line summary
- `.l-head-who`: on the name of whom the page is about, in the sum: it is left out where the picker beside it already says it
- `.l-head-act`: holds the main action and sits at the far end
- `.l-subtab-note-fallback`: repeats a subtab note (`ShellData.SubTabNote` or `ShellData.SubTabMeta`) inside the page below 1280px or when `.subnav-note-fallback` is set because the tab row lacks horizontal room for both its tabs and the note

**Panel** (`/dev/kit/panel`). The standard solid block. Put one section of the page in each, and do not nest them. It lies flat: only a tile in the color of a state, and the row a page opens with, are raised. It has no margin of its own: put it in the page, a stack or a grid, which space it.
With less room: it takes the full width. The heading row's link or tabs move under the heading when both do not fit.

- `.l-focus`: a bright line along its top: the one block a page starts with. The interior stays neutral in every scheme. Set `--focus-edge` to soften the line, as in the Fitting search panel
- `--edge-light`: on a tile: the color of its light and its line, for a state. Without it the light is neutral and the line is the theme's
- `.l-panel-head`: the heading row: the heading, then its link, note or tabs at the far end. Put things that stay next to the heading in an .l-cluster with it
- `.l-panel-foot`: the last row: a note, then its pages or links at the far end
- `.l-keepcase`: on a heading that is an item, pilot or place name: it keeps the case the game writes it in
- `.l-note`: a sentence at the foot: how a figure is worked out

**Subject** (`/dev/kit/subject`). The one thing a page is about: its picture, its name, what it is and where to go from here. It opens the page, and its figures follow it as Stats.
With less room: the picture gets smaller and the text wraps beside it.

- `.l-pic`: the picture. --l-pic on the block is its size
- `.l-subject-id`: the name, a line of what it is, and the links onward in an .l-cluster. --l-id-at places it beside the picture: center, or start for level with the picture's top

**Console** (`/dev/kit/console`). A list, what you picked from it, and the detail of one row, side by side. Use it for any page where people pick from a list.
With less room: it shows one pane at a time, like the screens of a phone app, with a back link at the top.

- `data-narrow="above"`: without room: on the list pane: it stays above the main pane instead of being a screen of its own. Use it when that pane holds only filters.
- `data-depth="0"`: on the console: how deep the reader is. 0 is the list, 1 is what they picked, 2 is one row's detail
- `data-insp="ambient"`: on the console: the detail pane shows on a wide page before anything is picked
- `data-insp="over"`: on the console: the detail opens over the list instead of beside it
- `data-l-step="in"`: on a link that goes one level deeper ("out" for one that goes back), so a phone lands at the top of the new screen
- `.diritem`: an entry in the list, inside a .dirlist; .on marks the one that is open
- `.l-pane-bar`: the bar that stays at a pane's top: put the search or filters here
- `.l-panes--bare`: on .l-panes: no frame around the panes, for a main pane made of panels
- `--l-dir`: on .l-panes: the list's width
- `--l-insp`: on .l-panes: the detail pane's width

### Kit: Layout

**Stack** (`/dev/kit/stack`). One thing under another, with the same gap between them.
With less room: it stays a column.

- `.l-stack--fill`: the last thing takes the height that is left, so two stacks side by side end on one line
- `--l-gap`: the gap. It counts for the piece it is set on, not for pieces inside it

**Cluster** (`/dev/kit/cluster`). A row of small things, such as buttons or labels.
With less room: the row wraps onto more lines.

- `.l-cluster--acts`: what you can do with the thing a page is about: every button in the one row, all .btn-quiet.small. On a phone they stand in two even columns, an odd last one across both
- `.l-push`: on one of them: it moves to the far end
- `--l-gap`: the gap

**Switcher** (`/dev/kit/switcher`). Equal columns that are all side by side or all stacked, never a mix.
With less room: every column stacks at once.

- `--l-min`: the narrowest a column may be before they all stack
- `--l-gap`: the gap

**Sidebar** (`/dev/kit/sidebar`). A narrow side next to a main part that takes the rest.
With less room: the second part moves under the first.

- `.l-sidebar--end`: puts the narrow side on the right
- `--l-side`: the side's width
- `--l-main-min`: the narrowest the main part may be before it moves under
- `--l-gap`: the gap

**Grid** (`/dev/kit/grid`). Blocks of different widths in rows of 12 columns.
With less room: on a tablet each block takes at least half a row, and on a phone the whole row.

- `.s3`: on a block: how many of the 12 columns it takes, from .s3 to .s9. A block without one takes the whole row

**Scroll box** (`/dev/kit/scroll`). A box that scrolls on its own. While there is more below, its foot fades.
With less room: it stays as it is, up to its height.

- `--l-height`: the most height it takes, 16rem unless you set it
- `--l-ground`: the color the foot fades to, when the box does not sit on a panel

### Kit: Data

**Stats** (`/dev/kit/stats`). Figures in tiles of their own, each with a label and a short line under it. Use them when a figure has a state that colors its tile, such as money won or lost, and on Home. Figures that only belong together go in a Split card.
With less room: two to a row. With an odd number, the first one takes the whole row.

- `data-narrow="figures"`: without room: two to a row, and only the figures: the lines under them go, so the work below starts higher.
- `.l-tiles--cards`: on the row: for panels in place of stats, where each figure needs several lines. They stay one to a row until a pair fits
- `.l-tiles--money`: on the row, for ISK won or lost: a tile is lit in the color of its state (.ok, .warn, .hot), or of the sign its figure carries (.pos, .neg)
- `.l-tiles--fit`: on the row: as many to a row as the row itself has room for. Use it inside a panel or a side pane. --l-tile is the narrowest one may be
- `.warn`: on a stat: the figure in the warning color (.hot for bad, .ok for good, .todo for something that waits for the reader, in the theme's color)
- `.pos, .neg`: on a figure or its line: good news in green, bad news in red, in the reader's own colors
- `.keep`: on a line under a figure: it stays when the others go
- `.on`: on a stat that is a link: this filter is in force, and pressing it again clears it
- `.l-stat-value.text`: the figure is words, so it may wrap
- `--l-stat-color`: on a stat: a color that means something on that page, such as a side in a battle
- `--fs-stat`: on the row or a stat: the largest step of the type scale a figure may reach. --l-stat-fit is how fast it grows with its tile, 9cqw unless you set it

**Split card** (`/dev/kit/split`). Figures that belong together, in one block with a divider between them. It measures itself, so it works in a page, a panel or a drawer: up to six stand in one row, seven to ten in two even rows. Give it .l-focus when the page opens with it.
With less room: two to a row. With an odd number, the last one takes the whole row.

- `data-narrow="figures"`: without room: two to a row, and only the figures: the lines under them go, so the work below starts higher.
- `.l-stat`: each figure is a stat, with the same marks as in Stats. One that is a link fills under the pointer
- `.l-focus`: on the card: the bright line along its top, with a neutral interior
- `--fs-stat`: on a stat: the largest step of the type scale its figure may reach

**Picture cards** (`/dev/kit/cards`). Things people choose by their look and a few figures: a fit, a rolled module. The top of a card takes its color from the picture, and a press anywhere above its bottom line opens its link.
With less room: as many to a row as there is room for, down to one.

- `.l-card-wash`: in a card: the same picture again, blurred, for the color. Leave it and the picture out for a card without one
- `.l-card-more`: in a card: more facts, across its whole width
- `.l-card-foot`: in a card: one line of what can be done with it, apart from the card's own link. .l-card-icon stands at its far end
- `.yours`: on a card: it is highlighted
- `--l-card`: on the row: the narrowest a card may be, 21rem unless you set it
- `--l-pic`: on the row: the picture's size, 4.5rem unless you set it
- `--l-wash`: on the row: how strong the color is, 0.28 unless you set it. An icon needs more than a ship's picture
- `--l-card-gap`: on the row: the space between the things in a card's last line

**Table** (`/dev/kit/table`). Rows of data under a header row. It stays a table for as long as its columns fit, and people can sort it by any header.

- `data-narrow="list"`: without room: each row becomes a title with its facts under it, each with its label. A figure gets a line of its own. This is the default.
- `data-narrow="cards"`: without room: each row becomes a framed card with its facts side by side: two on a phone, as many as fit on a wider page.
- `data-narrow="rows"`: without room: each row becomes two or three short lines without labels. Use it for a long list people scan. It has places for a title, two figures, two text columns and two .num columns; mark the rest data-col="extra".
- `data-narrow="strip"`: without room: each row becomes a title with its facts in one line under it. Use it for up to four short figures.
- `data-narrow="scroll"`: without room: it stays a table and scrolls sideways in its own box. Use it only when people compare across columns, such as an order book.
- `data-col="title"`: on a header cell: this column names the row. Without it, the first column does
- `data-col="figure"`: on a header cell: this column is the headline figure, on the title's line at the right edge
- `data-col="extra"`: on a header cell: this column is left out when there is no room
- `.num`: on a header cell and its cells: figures, aligned right
- `.mid`: on a header cell and its cells: a short mark of its own width (a badge, a trend line, a percent change), centered under its heading
- `.pos, .neg`: on a cell: good news in green, bad news in red, in the reader's own colors
- `.narrow-only`: on text in a cell: it shows only when the table is not a table, such as a unit the header gave
- `.wide-only`: on text in a cell: it shows only while the table is a table, such as a second line a phone can do without
- `<th scope="rowgroup">`: alone in a row, with colspan: it names the rows under it. Give each group its own tbody
- `.yours`: on a row: it is highlighted
- `data-long`: on any other list of over 30 entries: on a phone it shows 25 and a Show all button, as a table does by itself
- `data-row-sel`: on a row, with data-sel naming the address of a link in it: the whole row can be clicked
- `data-sort`: on a cell: the plain value to sort by
- `data-nosort`: on the table: people cannot sort it
- `--row-edge`: on a row, with --row-edge-w: a colored edge
- `.l-row-in`: on a row that belongs to the one above, like a charge under its gun: it starts further in

**Words and figures** (`/dev/kit/words`). The small parts a block is written with: a picture, a label, a figure and the line under it.
With less room: labels and figures stay on one line, and the line under them wraps.

- `.l-pic`: an item's or a pilot's picture on its own ground. --l-pic, on it or around it, is its size
- `.l-label`: names a figure or a group
- `.l-fig`: a figure on its own. .pos and .neg color it, --l-fig-color gives it another color, and --fs-fig around it is its step of the type scale
- `.l-sub`: the small line under a name or a figure
- `.l-dim`: quieter text in a line

**Facts** (`/dev/kit/facts`). Names and values, one pair to a line: a table with a th and a td in each row and no header row.
With less room: long values wrap in their own column.

**Meter** (`/dev/kit/meter`). A thin bar that shows how much of something is used. It goes with the figure it draws, which is what a screen reader reads.
With less room: the bar moves under its figure when there is no room beside it. It hides in a table's strip form.

- `{{template "meter" .Pct}}`: draws the bar, filled from 0 to 100 percent
- `.l-metered`: around a figure and its bar: puts them on one line
- `.l-metered--end`: on the same: the figure sits at the right edge
- `.full`: on the bar: at its limit, in the warning color
- `--l-meter`: on the bar or anything around it: the bar's width. --l-meter-h is its height, --l-meter-gap the space above it
- `--l-meter-fill`: the same way: the bar's color
- `--l-meter-figure`: around a list of them: one width for every figure, so the bars line up

**Hours of the day** (`/dev/kit/hours`). When in the day something happens, in EVE time: a bar an hour, each as tall as its share of the busiest. Build it with module.DayHours from the 24 counts, which returns nil when nothing was counted; module.BusiestHours puts the busiest three into words.
With less room: it is as wide as the block it sits in. Its height is --l-hours-h.

**Training timeline** (`/dev/kit/training-bar`). The training still ahead of a character, to scale from now on: a segment for each level, dates under it, and a legend. Build it from a module.TrainingBar with module.NewTrainingBar, then Segment, Tick and Key. The kinds are module.TrainingNow, TrainingQueued, TrainingPlanned and TrainingPrereq, each with its own color; CutAt marks a segment drawn shorter than it is.
With less room: it is as wide as the block it sits in. Tick leaves out a date that would touch another, and shows one that fits only a wider bar only there.

**ISK flow** (`/dev/kit/isk-flow`). What was destroyed and what was lost over time: a column a day or a week, above and below one line. Build it with module.NewISKFlow, add each fight, and draw what Drawn returns. It returns nil when no fight was counted.
With less room: it is as wide as the block it sits in, and its height follows.

**Level boxes** (`/dev/kit/levels`). A skill's five levels as boxes: trained, in training, queued, planned (light blue) or none. All of them are gold at level V, in every color scheme. Build them with module.SkillLevels, which also writes them out for a screen reader.
With less room: they stay on one line.

**Pager** (`/dev/kit/pager`). First, previous, next and last page. Build it with module.BuildPageNav. It draws nothing when there is only one page. With Count set it says how many things the pages hold, also on a single page.
With less room: it stays on one line.

**Local time** (`/dev/kit/local-time`). The reader's own time next to an EVE time. The browser fills it in, and it stays hidden without JavaScript.
With less room: it wraps with the text around it.

- `data-local-time`: the moment, as 2026-12-22T19:00:00Z

### Kit: Controls

**Filters** (`/dev/kit/filters`). The form above a list: the main choice, the fields people need less often, and a button to apply them.

- `data-narrow="sheet"`: without room: the less used fields move into a sheet that rises from the bottom when the reader presses Filters.
- `.filter-fields`: the group of fields that moves into the sheet. Give it an id and a data-sheet-title
- `{{template "filter-toggle" "id"}}`: the Filters button that opens the sheet with that id. It shows only on a phone
- `{{template "sheet-apply" "Apply"}}`: the button at the sheet's bottom edge
- `data-sheet-count`: on the group: how many filters are in force, shown on the Filters button
- `.l-filterbar--stack`: on the form: its parts go under each other, each as wide as the form, for fields that need more than one row
- `.l-filterbar--side`: on the form: it stands in a sidebar's narrow column, so each field takes the column's width
- `.l-filterbar-pickers`: holds the main choices, which stay on the page
- `.l-filterbar-inline-only`: on a control: it is left out on a phone, because the sheet has it
- `.l-filterbar-actions`: holds buttons at the bar's far end
- `data-auto-submit`: on the form: a change applies at once, except in the sheet, which waits for its button. A select outside the form joins it with form="its id"

**Filter rows** (`/dev/kit/filter-rows`). Things to narrow a list by, one to a row, with every value in sight as a chip and how many it would leave. They go in a Filters form. In a form with .l-filterbar--side the values are a plain list down the column, their counts at its right edge.
With less room: each row's name goes over its chips. On a phone the rows are in the Filters sheet.

- `{{template "filter-rows" .}}`: draws a list of module.FilterRow as chips
- `{{template "filter-selects" .}}`: draws the same list as pick lists, for values that need no count
- `Any`: on a row: the choice that takes the filter off. Without it each choice is its own yes or no
- `Many`: on a row: several values can be picked, each with a tick box, and Any is a link
- `Lead`: on a value: drawn before its name, such as a system's security
- `over 9 values`: the row scrolls in a box of its own; app.js keeps its place while people pick

**Range** (`/dev/kit/range`). A lowest and a highest value picked on one track, such as a security status, with a number for each. Without JavaScript the numbers stay.
With less room: it takes the width it is given. The numbers stay over the track.

- `{{template "range" .}}`: draws it from a module.RangeField: its name, the names of the two fields, the ends, the step and the values in force
- `data-auto-submit`: on the form: letting go of a thumb applies it, except in the Filters sheet

**Folding group** (`/dev/kit/group`). Rows that fold under a heading, in a pane of filters or a pop-up, so a long list opens as its few headings. It is a details element, so it works without JavaScript.
With less room: it keeps its shape; its rows wrap as they would on their own.

- `open`: on the group: it starts open, as it does when a row inside is set
- `small`: in the summary: how many rows it holds

**Chips** (`/dev/kit/chips`). A row of small links, such as the filters in force or the ways to sort.

- `data-narrow="swipe"`: without room: the chips stay on one line that people swipe sideways. This is the default.
- `data-narrow="wrap"`: without room: the chips wrap onto more lines.
- `{{template "filter-chips" .}}`: draws the filters in force, each with a cross that removes it
- `{{template "saved-views" .}}`: draws the reader's own named views of the page and the chip that names the one shown, from a module.SavedViews
- `.on`: on a chip: it is the one in force

**Switch** (`/dev/kit/switch`). A few choices where one is always on, such as a view or a time window, joined in one box as tall as a field. Each is a link, so it works without JavaScript.
With less room: the switches of a row stay on one line: when they do not fit, the widest turns into a select list that shows its pick, then the next widest. Without JavaScript it swipes sideways on a narrow page.

- `{{template "switch" (switchOf "Slot" .Links)}}`: draws it from a list of module.NavLink, the active one lit. The words are its name for screen readers, and classes for it can follow the list
- `{{template "switch" (switchOf "Slot" .Links | labeled "above")}}`: shows the name once the switch is a list: above it, or "beside" it. In markup, data-label on the switch
- `Options.Links`: makes that list from a fixed list of choices (module.Options), given the one in force and what each choice's address is
- `Count`: on a link: a figure after its words, quieter and in the same face
- `.l-seg--row`: on the switch: it keeps to one line, which scrolls inside the box
- `.seg-row--end`: on the row: it sits at the right edge

**View mode** (`/dev/kit/view-mode`). One button that shows the same results the other way, such as a list for a grid. It goes at the right end of the row above them.
With less room: it keeps its size and its words.

- `{{template "view-mode" (viewMode "List" $href)}}`: draws it. The name is Grid, List, Timeline, Table or Heatmap, and picks the picture. A number after $href is how many the other way shows, when that differs

**Show all** (`/dev/kit/show-all`). The rest of a long list, behind one button under it. Without JavaScript the whole list shows.
With less room: a list can start shorter on a phone, and the button is tall enough to press with a thumb.

- `data-expand`: on the button: the id of the part it opens
- `data-less`: on the button: its words while that part is open
- `data-wmore`: on the part, which has the id: it starts closed

**Tabs** (`/dev/kit/tabs`). Several views of one thing in the same place, one shown at a time. Without JavaScript they all show, each under its own heading.
With less room: the tabs wrap onto more lines.

- `data-tabs`: on the list of tabs, with hidden: JavaScript shows it
- `aria-controls`: on a tab: the id of the panel it shows. The tab's own id is that id with -tab at the end
- `.l-tab-h`: a panel's heading, left out while the tabs show
- `.l-tabbar`: a page's own tabs, each a link with its own address (the ui-tabbar part): one line that scrolls sideways, faded at an end with more past it

**Buttons** (`/dev/kit/buttons`). One plain button for the main action, quiet ones for the rest, and a red one for anything that deletes.
With less room: they keep their size and are tall enough to press with a thumb.

- `.btn-quiet`: a button that is not the main action
- `.btn-neutral`: the same action on every row of a list
- `.btn-danger`: a button that deletes something
- `.small`: a smaller button, for inside a row
- `data-href`: on a button: it goes to this address on this site
- `data-confirm`: on a form: the question asked before it is sent
- `data-copy-text`: on a button, with data-copy: the text it copies

**Fields** (`/dev/kit/fields`). A form's fields, each with its name over its control. A plain select gets the site's own list by itself.
With less room: the fields go under each other, each as wide as the form.

- `.form-grid`: holds the fields: as many to a row as fit
- `.field`: a label around its name, its control and its hint
- `.field.wide`: a field that takes the whole row
- `.field-label`: the name
- `.field-hint`: a short line under the control
- `.check-row`: a label around a checkbox and its words
- `.form-actions`: holds the buttons under the fields
- `{{template "options" .}}`: inside a select: its choices, from module.Options. Pick marks the one in force, Known falls back to the first one

**Settings** (`/dev/kit/settings`). Choices that each need a sentence: what it is and what it does at the left, its control at the right. Use it for a page of settings, where Fields would leave the reader guessing. It measures itself, so it works in a panel or beside another one.
With less room: the control moves under its words, as wide as the row.

- `.l-setting`: one row: a block with the label and a sentence, then the control. Point the control at its sentence with aria-describedby
- `.l-setting--wide`: on a row: the control is always under its words, for a long text

**Dialog** (`/dev/kit/dialog`). A window over the page, for one short task. Escape, a press outside it or its close button closes it.
With less room: it takes the width of the phone and scrolls inside itself.

- `data-open-modal`: on a button: the id of the dialog it opens
- `data-close-modal`: on a button in the dialog: it closes it

<!-- kit:end -->

## Components are Go partials

Reusable UI is a shared template with a documented data shape,
rendered by the server, `templates/fit_workbench.html` is the
model (the simulator and the read-only public copies render the
same markup). The shared set lives in `pageSharedTemplates`
(core_pages.go): base, wordmark, notifybell,
balancechart, walletflow, charselector, fitbrowser, fit_workbench,
locked, sectiontabs, historysection, abyssalhowto, contractcards,
contractlist, reportcard, mapview, themepicker, noticebanners,
yourorders, reqicons, itemsheet, item_components, sharecard,
fleetboard, fleetparts, battletable, pager, sectorheat, reactions_parts,
chain_map, market_controls, place_parts, framework_parts, look.

In framework_parts, call `{{template "filter-toggle" "sheet-id"}}` for
the phone drawer trigger (app.js syncs the `.filter-count` badge from
active chips or `data-sheet-count`), `{{template "filter-chips" .ActiveFilters}}`
for a swipeable removable filter chip strip, and `{{template "sheet-apply" "Apply"}}`
for a phone sheet submit footer.

In market_controls, call `{{template "basket-editor" .}}` once inside
the editable basket view. The editor is a static template cloned by
baskets.js. Pass the RollSliders slice to `{{template "roll-sliders" .RollSliders}}`
inside the roll grid. The page supplies the catalog URL and filter form.

In place_parts, call `{{template "place-market-tiles" .}}` with a
place market summary, `{{template "place-activity-tiles" .}}` with a
system or region activity summary, and `{{template "place-activity-table" .}}`
inside a `.tw` wrapper for the activity breakdown table.

Before building a new pattern, check whether a partial already
does it; before changing a partial, check every page that
renders it.

Two registries are single sources of truth, and tests hold them
to it:

- **Navigation:** `sectionNav` in nav.go drives the sidebar menus
  AND the section tab strip. The quick-jump palette in app.js
  (`quickJumpPages`) must carry the same labels,
  `TestQuickJumpPagesMatchNav` fails otherwise.
- **Home widgets:** one declaration per widget (`homew_<id>.go`,
  on the registry in home_widget_kit.go) defines its id, title,
  sizes and forms, data needs, and the module it requires; its
  manifest feature names the scopes that power it. A widget's
  bodies are `w-<id>-<form>` templates in templates/widgets; its
  data comes from stored sources.

## Industry screeners

The Blueprint and Reaction screeners share `industry-screen`. Research, facility and price assumptions live in a Settings modal on desktop (`#screen-settings`, opened via `data-open-modal` and `:target` without JavaScript) that becomes a second page inside the mobile Filters sheet (`data-sheet-page="settings"`). Table columns sort server-side through `aria-sort` header links (`data-sort-asc`/`data-sort-desc` drive the mobile card Sort picker), while the filter bar offers a max share of daily volume (`maxvol`) beside daily ISK traded. The account comes from the session. Owned uses the research on each original or copy. Copies cap daily profit and daily volume share at the runs remaining. The signed-in pilot supplies the time skills. The reaction screener remembers its facility separately from the planner, starting without bonuses. Owned · Pinned also requires a pin on that blueprint type for the same account. Market or invention uses market categories and invention outputs after excluding special variants and known LP offers. Daily volume share divides up to 24 hours of output (capped at remaining runs for copies) by average daily units sold over 14 days. The market worker prices recipes per hub. SQL applies the reader factors and returns 40 ranked results, with sparklines loaded for the visible products. The same query supplies profitable planner picks.

## Server → JS contracts

- Data reaches JS as `data-*` attributes for small facts and as a
  JSON payload for structured state (the planner). The contract
  lives on the Go DTO: invariants are written there (planner
  payload lists are never null, they are coerced in
  `planFinishPreset`, because Go nil slices marshal to `null`
  and plan.js dereferences them) and mirrored in the JS, which
  normalizes defensively in one place (`setPayload`).
- Mirror each payload's shape as a JSDoc `@typedef` in the JS
  file that consumes it. Editors light up, no toolchain needed.
- When a contract changes, the Go DTO comment, the typedef and
  the tests change in the same commit.

## Adding things

### A page of your own, as a module

A feature is a folder under `internal/app/` that can be left out of a
build. It reaches the site only through `internal/app/module`, and never
imports the app or another module. `internal/app/calendar/module.go` is a
complete one. For the page in "Build a page":

```go
// Package notes is the Notes module.
package notes

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
)

// Module is the Notes module's registration.
var Module = module.Module{
	ID:            "notes",
	Title:         "Notes",
	Requires:      []string{}, // empty lists are written out
	Scopes:        []module.Scope{},
	EnhanceScopes: []module.Scope{},
	Activities:    []string{"pilots"},
	Nav: []module.NavSection{{
		Section: "pilot",
		Entries: []module.NavEntry{{Href: "/notes/", Label: "Notes", Pages: []string{"notes.html"}}},
	}},
	Pages: []module.Page{{Template: "notes.html", Section: "pilot"}},
	Routes: func(r chi.Router, deps module.Deps) {
		r.With(deps.RequireAuth()).Get("/notes/", func(w http.ResponseWriter, req *http.Request) {
			data := &PageData{ShellData: deps.PageShell(req.Context())}
			deps.Render(req.Context(), w, http.StatusOK, "notes.html", data)
		})
	},
}

// PageData is what notes.html is drawn from.
type PageData struct {
	module.ShellData
	Notes []Note
}

// Shell returns the part every page has.
func (p *PageData) Shell() *module.ShellData { return &p.ShellData }

// Note is one row.
type Note struct {
	Title, Place, Written string
	Jumps                 int
}
```

Then:

1. Add the module to `internal/app/modulecatalog/catalog.go` and run
   `go run ./cmd/modbuild -all -write`, which puts it in the build.
2. Add the page to a group in `sectionGroups` (nav.go). A page in no
   group turns the whole section's menu into a flat list.
3. Add its line to `quickJumpPages` (app.js), with the same label.
4. Add its address to the lists in `TestModuleNavKeepsItsPlace` and
   `TestNavGroupsMirror`, which pin the menu's order.

### Everything else

- **A nav item:** add the entry to `sectionNav` (nav.go) and the
  matching line to `quickJumpPages` (app.js), same label, Title
  Case. The parity test checks you.
- **A page:** template in `templates/`, route + section wiring,
  and if it needs its own JS, a per-surface file gated in
  base.html on the section or NavPage. No executable inline
  scripts in templates: CSP serves scripts from 'self' only. The
  single inline pattern is a `<script type="application/json">` data
  block (the planner's `plan-data`), which is data, not code.
- **A JS widget:** a banner section in the surface's file (the
  `// --- Name ---` banners are the table of contents), an
  `onReady` subscription scoped to `root`, teardown on
  will-swap for anything global, and a node test in
  `internal/app/jstest/` if it carries logic worth pinning,
  the pipeline's JS step names its files explicitly, so add new
  test files to `.github/workflows/heavy-gates.yml` too.
- **A home widget:** follow "Defining a home widget" (under Home
  widgets above): one declaration, one template file, and its own
  rules in home.css when it needs any.

## Testing

Mirror CI exactly before pushing: `make assets`, `gofmt -l cmd
internal`, `go vet ./...`, `go test ./...`, and the node list
from the workflow. Tests ship in the same commit as the behavior
change, every historical CI failure here was tests lagging the
code, never the reverse. While iterating, run the affected
package only; run the full gate once, on the final tree.

## Don'ts

- No bundler, TypeScript, or npm dependency for the shipped
  front end (see "The model"). Native language features only.
- No new global namespace. The existing surface is
  `window.EveSynapseContent`, `window.EveSynapseModal`,
  `window.esLive`, `window.FitHolo`, `window.FitTipUI`,
  `window.EveSynapseSheets`, `window.EveSynapseHitLabel`,
  `window.EveSynapseDockCard`, and `window.EveSynapseChainMap`
  (plus `window.FitBench` and `window.FitChart` for the fitting
  editor); extend those patterns rather than minting
  another.
- No `hidden` on an element whose class sets `display` without a
  `[hidden]` rule for that class: any `display` beats the attribute.
- No document-level listener or timer without a will-swap
  teardown or a bind-once guard.
- No fetching at render what ingest could have stored.
- No inline event handlers or executable inline scripts in
  templates (JSON data blocks are the one exception).
- No second implementation of anything in "The common pieces".
