package app

import (
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/itemsheet"
)

// =====================================================================
// Name links, one policy, every page
//
// EveSynapse's names exist to be followed. Anywhere a resolved name
// appears it renders as a link to the page that describes it:
//
//   - Items link to the item details page (/items/type/<typeID>/).
//   - The signed-in user's own linked characters link to their
//     character sheet (/character/?character=<id>), everywhere,
//     including kill contexts.
//   - Everyone else links to the public pilot page
//     (/pilot/?character=<id>), in kill contexts too: the pilot
//     page serves any character, settling unknown ones from the
//     worker's queue, so no name ever leaves the site.
//   - Corporations link to the public corporation page
//     (/corporation/?corporation=<id>) and alliances to the public
//     alliance page (/alliance/?alliance=<id>), in every context,
//     kill pages included: only characters change destination in
//     kill contexts, organizations stay in-app.
//   - Solar systems link to the system page (/system/?system=<id>)
//     and NPC stations to the station page
//     (/station/?station=<id>), again in every context. Player
//     structures link to the structure page
//     (/structure/?structure=<id>) once the worker has resolved
//     their name or the app knows their context; while a structure
//     is still just "Structure #<id>", its name stays text.
//
// The helpers are template functions (registered in core_pages.go's
// render) taking the page's ViewerChars set, so templates phrase
// every link identically and the policy lives in exactly one place.
// All of them degrade to plain escaped text when the id is unknown
// (<= 0) or the name unresolved, an unresolvable name stays text
// instead of becoming a dead link.
// =====================================================================

// itemLink renders an item name as a link to its item details
// page. Plain text when either side of the resolution is missing.
func itemLink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// templateItemRef is the templates' itemRef: an item for the ui-item
// partial from a type id of any integer type (view models carry int32
// and int64 ids) and a name.
func templateItemRef(typeID any, name string) itemsheet.ItemRef {
	var id int64
	switch v := typeID.(type) {
	case int64:
		id = v
	case int32:
		id = int64(v)
	case int:
		id = int64(v)
	case uint32:
		id = int64(v)
	}
	return itemsheet.NewItemRef(id, name)
}

// itemSublink is itemLink carrying the sublink class: a link
// that sits in a card directly under a header that is itself
// a link (the ship line under a fit card's name) keeps the
// plain secondary tone instead of the title's lighter shade.
func itemSublink(typeID int64, name string) template.HTML {
	if typeID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a class="sublink" href="/items/type/%d/">%s</a>`, typeID, html.EscapeString(name)))
}

// charLink renders a character name by the link policy above: own
// characters to their sheet, strangers to the public pilot page.
// viewer is the signed-in user's linked-character set (pageData's
// ViewerChars). Plain text when the id is unknown.
func charLink(viewer map[int64]bool, charID int64, name string) template.HTML {
	if charID <= 0 || name == "" || demoInventedPilot(charID) {
		return template.HTML(html.EscapeString(name))
	}
	if viewer[charID] {
		return template.HTML(fmt.Sprintf(`<a href="/character/?character=%d">%s</a>`, charID, html.EscapeString(name)))
	}
	return template.HTML(fmt.Sprintf(`<a href="/pilot/?character=%d">%s</a>`, charID, html.EscapeString(name)))
}

// killPageLink renders the "View kill" link for one killmail,
// to the site's own kill page. An unknown id degrades to empty.
func killPageLink(killmailID int64) template.HTML {
	if killmailID <= 0 {
		return ""
	}
	return template.HTML(fmt.Sprintf(`<a href="/intel/kill/%d/">View kill</a>`, killmailID))
}

// corpLink renders a corporation name as a link to the public
// corporation page. Plain text when either side is missing.
func corpLink(corpID int64, name string) template.HTML {
	if corpID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/corporation/?corporation=%d">%s</a>`, corpID, html.EscapeString(name)))
}

// allianceLink renders an alliance name as a link to the public
// alliance page. Plain text when either side is missing.
func allianceLink(allianceID int64, name string) template.HTML {
	if allianceID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/alliance/?alliance=%d">%s</a>`, allianceID, html.EscapeString(name)))
}

// systemLink renders a solar-system name as a link to the system
// page. Plain text when either side is missing.
func systemLink(systemID int64, name string) template.HTML {
	if systemID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/system/?system=%d">%s</a>`, systemID, html.EscapeString(name)))
}

// mapJump renders the inline mini-map icon link beside a system
// name, pointing to that system on the universe map. Empty when
// the system ID is missing.
func mapJump(systemID int64, name string) template.HTML {
	if systemID <= 0 {
		return ""
	}
	label := "Open on the map"
	if name != "" {
		label = "Open " + html.EscapeString(name) + " on the map"
	}
	return template.HTML(fmt.Sprintf(`<a class="map-jump" href="/map/?system=%d" title="%s" aria-label="%s"><svg aria-hidden="true"><use href="#ico-map-mini"/></svg></a>`, systemID, label, label))
}

// solarJump is mapJump for the system's own map: it opens in the page's
// system map window (pi_finder.html), and leads to the system's page
// without JavaScript.
func solarJump(systemID int64, name string) template.HTML {
	name = html.EscapeString(name)
	return template.HTML(fmt.Sprintf(`<a class="map-jump" href="/system/?system=%d" data-open-system-map="%d" data-name="%s" title="Map of %s" aria-label="Map of %s"><svg aria-hidden="true"><use href="#ico-map-mini"/></svg></a>`, systemID, systemID, name, name, name))
}

// regionLink renders a region name as a link to the region page.
// Plain text when either side is missing.
func regionLink(regionID int64, name string) template.HTML {
	if regionID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/region/?region=%d">%s</a>`, regionID, html.EscapeString(name)))
}

// secRound is a security status as EVE shows it (module.SecRound).
func secRound(sec float64) (text string, tier int) { return module.SecRound(sec) }

// mapSecTiers is the security color steps, 1.0 down to null: the
// map's legend, whose swatches the canvas reads its colors from.
func mapSecTiers() []int { return []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0} }

// secStatus renders a security status in its in-game color. It goes
// before the system's name, where a column of them lines up.
func secStatus(sec float64) template.HTML {
	return secBadge(secRound(sec))
}

// secBadge is secStatus for a status secRound already read.
func secBadge(text string, tier int) template.HTML {
	return template.HTML(fmt.Sprintf(`<span class="sec sec-%d">%s</span>`, tier, html.EscapeString(text)))
}

// signClass is the color of an amount that is gained or lost: "neg" for
// one written below zero, "pos" for one above, "" for zero or words.
func signClass(amount string) string {
	a := strings.TrimPrefix(strings.TrimSpace(amount), "+")
	switch {
	case strings.Trim(a, "-−—0.,% ISK") == "":
		return ""
	case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "−"):
		return "neg"
	case a[0] >= '0' && a[0] <= '9':
		return "pos"
	}
	return ""
}

// signedAmount is an amount written with its sign, and its unit.
var signedAmount = regexp.MustCompile(`(?:^|[\s(])([+\-−]\d+(?:,\d{3})*(?:\.\d+)?(?:[\s\x{00a0}]?(?:%|[KMBT]\b|ISK\b))*)`)

// signed writes text with its signed amounts in the color of their sign,
// and leaves every other figure as it is.
func signed(text string) template.HTML {
	var b strings.Builder
	at := 0
	for _, m := range signedAmount.FindAllStringSubmatchIndex(text, -1) {
		amount := text[m[2]:m[3]]
		if class := signClass(amount); class != "" {
			b.WriteString(html.EscapeString(text[at:m[2]]) + `<span class="` + class + `">` + html.EscapeString(amount) + `</span>`)
			at = m[3]
		}
	}
	b.WriteString(html.EscapeString(text[at:]))
	return template.HTML(b.String())
}

// stationLink renders an NPC station name as a link to the
// station page. Plain text when either side is missing.
func stationLink(stationID int64, name string) template.HTML {
	if stationID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/station/?station=%d">%s</a>`, stationID, html.EscapeString(name)))
}

// structureLink renders a player structure's resolved name as a
// link to the structure page. Plain text when either side is
// missing, callers pass the id only once resolution has landed,
// so an unresolved "Structure #<id>" stays text.
func structureLink(structureID int64, name string) template.HTML {
	if structureID <= 0 || name == "" {
		return template.HTML(html.EscapeString(name))
	}
	return template.HTML(fmt.Sprintf(`<a href="/structure/?structure=%d">%s</a>`, structureID, html.EscapeString(name)))
}

// placeLink renders a module.PlaceRef by the policy: station wins, then
// structure, then system, otherwise the plain title.
func placeLink(ref module.PlaceRef) template.HTML {
	if ref.StationID > 0 {
		return stationLink(ref.StationID, ref.Name)
	}
	if ref.StructureID > 0 {
		return structureLink(ref.StructureID, ref.Name)
	}
	if ref.SystemID > 0 {
		return systemLink(ref.SystemID, ref.Name)
	}
	return template.HTML(html.EscapeString(ref.Name))
}

// skillLevel draws the level boxes of a queue row: next is the level
// in training or queued, by state ("training", "queued" or "").
func skillLevel(trained, next int, state string) template.HTML {
	l := module.SkillLevels{Trained: trained}
	switch state {
	case "training":
		l.Training = next
	case "queued":
		l.Queued = next
	}
	return l.Boxes()
}

// switchLinks is a row of links, the active one lit.
type switchLinks struct {
	Label, Class string
	Named        string // where its name shows once it is a list: above, beside, or nowhere
	Links        []module.NavLink
}

// viewModeLink shows a page's results the other way.
type viewModeLink struct {
	Name, Glyph, Href string
	Count             int // how many the other way shows, when that differs
}

// linkFuncMap is the template function set carrying the link
// policy; core_pages.go registers it for every render.
func linkFuncMap() template.FuncMap {
	return template.FuncMap{
		// moduleOn: whether an optional module is compiled into this
		// build, for the core links that lead to its pages.
		"moduleOn":       moduleCompiledIn,
		"assetsBase":     assetsBase,
		"gallery":        galleryURL,
		"fullWallpapers": fullWallpapers,
		"themeSchemes":   func() []themeScheme { return themeSchemes },
		"itemLink":       itemLink,
		"itemSublink":    itemSublink,
		"charLink":       charLink,
		"killPageLink":   killPageLink,
		"corpLink":       corpLink,
		"allianceLink":   allianceLink,
		"systemLink":     systemLink,
		"mapJump":        mapJump,
		"solarJump":      solarJump,
		"regionLink":     regionLink,
		"secStatus":      secStatus,
		"secBadge":       secBadge,
		"mapSecTiers":    mapSecTiers,
		"stationLink":    stationLink,
		"structureLink":  structureLink,
		"placeLink":      placeLink,
		"skillLevel":     skillLevel,
		// Not a link: a type's 3D render on the image server.
		"typeRender": eveimg.TypeRender,
		"typeIcon":   eveimg.TypeIcon,
		// An item for the ui-item partial (item_components.html), with
		// chainable options: (itemRef .TypeID .Name).Sized "sm".ItemPage
		"itemRef": templateItemRef,
		// Not a link: a character's portrait (portraitURL).
		"portrait": portraitOfAny,
		// Not links: a formatted ISK amount in the house money
		// format (see core_iskfig.go).
		"iskFig":  iskFig,
		"iskHero": iskHero,
		// Not a link: a listed price wrapped in its hover card
		// (sparkline.go) when it has one, the bare figure otherwise.
		"sparkFig":         sparkFig,
		"sparkFigFallback": sparkFigFallback,
		// Not a link: the classes that size or place an element
		// without script (ui_geometry.go, geo.css).
		"geo": geoClass,
		// Not links: an amount's sign as a class, and its color in a text.
		"signClass": signClass, "signed": signed,
		// Not a link: how a stored time is written out (core_timestamps.go).
		"rfc3339": module.RFC3339,
		// Not a link: a whole number with thousands separators (the
		// fight analysis's cards).
		"battleNum": battleNum,
		// Not a link: the color class of a part in a fleet (DPS,
		// Logistics...), shared by fleets and doctrines.
		"roleClass": fleetRoleClass,
		// The view switch (framework_parts.html): the other view's name,
		// which is its glyph's too (ico-list, ico-grid, ico-timeline), and
		// the address that shows it, with its count where the two differ.
		"viewMode": func(name, href string, count ...int) viewModeLink {
			v := viewModeLink{Name: name, Glyph: strings.ToLower(name), Href: href}
			if len(count) > 0 {
				v.Count = count[0]
			}
			return v
		},
		// The row of links that shows a page one of a few ways (the
		// "switch" part), under a name for screen readers and with the
		// page's own classes, if any.
		"switchOf": func(label string, links []module.NavLink, class ...string) switchLinks {
			return switchLinks{Label: label, Links: links, Class: strings.Join(class, " ")}
		},
		// Shows a switch's name when it is out of room and turns into a
		// list: "above" it or "beside" it.
		"labeled": func(where string, s switchLinks) (switchLinks, error) {
			if where != "above" && where != "beside" {
				return s, fmt.Errorf("labeled: %q is neither above nor beside", where)
			}
			s.Named = where
			return s, nil
		},
		// Not a link: a fleet report's party table with its column
		// headings, for the one row template both tables share.
		"fleetTableHead": func(t fleetPartyTable, a, b, c string) fleetTableWithHead {
			return fleetTableWithHead{Table: t, A: a, B: b, C: c}
		},
	}
}
