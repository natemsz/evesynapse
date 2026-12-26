package module

import (
	"html"
	"html/template"
	"net/url"
	"strings"

	json "github.com/goccy/go-json"
)

// ---------------------------------------------------------------------------
// PageMeta: the ONE head-metadata mechanism for public pages.
//
// A handler fills a PageMeta with the values it already loaded and
// RenderPageMeta turns it into the .HeadMeta block base.html prints:
// meta description, canonical, Open Graph, twitter:card, and any
// structured data. Every value is attribute-escaped with
// html.EscapeString before assembly (the public fit page's existing
// discipline); only then is the result template.HTML.
// ---------------------------------------------------------------------------

// CanonicalHost is the host every canonical and og:url is built on.
const CanonicalHost = "https://evesynapse.app"

// FallbackImagePath is the global share card (the front page's
// wallpaper card): the og:image of every page without a card of
// its own, and what a card route serves for an entity it cannot
// resolve.
const FallbackImagePath = "/static/og-card.jpg"

// PageMeta is one public page's head metadata.
type PageMeta struct {
	// Title is the og:title (usually the page's displayed title);
	// the document title itself stays the templates' business.
	Title string
	// Description is the page's unique plain description (<=160
	// chars by convention; the patterns live with the handlers).
	Description string
	// CanonicalPath is the page's clean path ("/items/type/34/").
	// Any query or fragment on it is stripped; "" emits no
	// canonical and no og:url.
	CanonicalPath string
	// CanonicalURL, when set, is the canonical address verbatim
	// and wins over CanonicalPath. It exists for pages that have
	// always carried their own absolute address, the public fit
	// page, whose og:url is the install's configured origin and
	// is omitted entirely where the install has none. Moving it
	// onto the helper must not change that output.
	CanonicalURL string
	// InstallOrigin marks a page whose addresses are the install's
	// own (the public fit page): its image is served from
	// CanonicalURL's origin, and with no origin configured it
	// carries no image, never another site's address.
	InstallOrigin bool
	// ImagePath is the page's summary card ("/intel/kill/{id}/card.png"),
	// emitted as an absolute og:image on the canonical host with
	// the summary_large_image twitter card. Pages without a card of
	// their own get FallbackImagePath.
	ImagePath string
	// WebApplication asks for the front page's static
	// WebApplication JSON-LD block.
	WebApplication bool
	// Breadcrumbs, when the page itself displays a real hierarchy
	// (never invented): root first, the page itself last.
	Breadcrumbs []Breadcrumb
}

// Breadcrumb is one level of a displayed hierarchy.
type Breadcrumb struct {
	Name string
	Path string
}

// CanonicalURL builds a canonical address: the canonical host plus
// the clean path, with any query string or fragment stripped.
func CanonicalURL(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if path == "" {
		return ""
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return CanonicalHost + path
}

// RenderPageMeta composes a PageMeta into the head block. The tag
// order and formats are the public fit page's original ones, so a
// migrated page keeps its existing tags byte-for-byte, with the
// canonical and twitter card added by the shared mechanism.
func RenderPageMeta(m PageMeta) template.HTML {
	esc := html.EscapeString
	canonical := CanonicalURL(m.CanonicalPath)
	if m.CanonicalURL != "" {
		canonical = m.CanonicalURL
	}
	var b strings.Builder
	if m.Description != "" {
		b.WriteString(`<meta name="description" content="` + esc(m.Description) + `">` + "\n")
	}
	if canonical != "" {
		b.WriteString(`<link rel="canonical" href="` + esc(canonical) + `">` + "\n")
	}
	if m.Title != "" {
		b.WriteString(`<meta property="og:title" content="` + esc(m.Title) + `">` + "\n")
	}
	if m.Description != "" {
		b.WriteString(`<meta property="og:description" content="` + esc(m.Description) + `">` + "\n")
	}
	b.WriteString(`<meta property="og:type" content="website">` + "\n")
	b.WriteString(`<meta property="og:site_name" content="EveSynapse">` + "\n")
	if canonical != "" {
		b.WriteString(`<meta property="og:url" content="` + esc(canonical) + `">` + "\n")
	}
	imagePath := m.ImagePath
	if imagePath == "" {
		imagePath = FallbackImagePath
	}
	img := CanonicalHost + imagePath
	if m.InstallOrigin {
		img = ""
		if u, err := url.Parse(m.CanonicalURL); err == nil && u.Scheme != "" && u.Host != "" {
			img = u.Scheme + "://" + u.Host + imagePath
		}
	}
	if img != "" {
		b.WriteString(`<meta property="og:image" content="` + esc(img) + `">` + "\n")
		b.WriteString(`<meta name="twitter:image" content="` + esc(img) + `">` + "\n")
		b.WriteString(`<meta name="twitter:card" content="summary_large_image">` + "\n")
	} else {
		b.WriteString(`<meta name="twitter:card" content="summary">` + "\n")
	}
	if m.WebApplication {
		b.WriteString(`<script type="application/ld+json">` +
			jsonLD(map[string]any{
				"@context":            "https://schema.org",
				"@type":               "WebApplication",
				"name":                "EveSynapse",
				"url":                 CanonicalHost + "/",
				"applicationCategory": "GameApplication",
				"operatingSystem":     "Web",
				"offers":              map[string]any{"@type": "Offer", "price": 0},
			}) + `</script>` + "\n")
		// The WebSite entity is what search engines read for the site
		// name; alternateName is the fallback they may show instead.
		b.WriteString(`<script type="application/ld+json">` +
			jsonLD(map[string]any{
				"@context":      "https://schema.org",
				"@type":         "WebSite",
				"name":          "EveSynapse",
				"alternateName": []string{"EveSynapse.app"},
				"url":           CanonicalHost + "/",
			}) + `</script>` + "\n")
		// The logo is the shaded bolt mark (logo.svg) on transparency;
		// sameAs names the Forgejo repo, the project's home.
		b.WriteString(`<script type="application/ld+json">` +
			jsonLD(map[string]any{
				"@context": "https://schema.org",
				"@type":    "Organization",
				"name":     "EveSynapse",
				"url":      CanonicalHost + "/",
				"logo":     CanonicalHost + "/static/logo-512.png",
				"sameAs":   []string{"https://forge.natems.dev/EveSynapse/evesynapse"},
			}) + `</script>` + "\n")
	}
	if len(m.Breadcrumbs) > 0 {
		items := make([]any, 0, len(m.Breadcrumbs))
		for i, c := range m.Breadcrumbs {
			item := map[string]any{"@type": "ListItem", "position": i + 1, "name": c.Name}
			if u := CanonicalURL(c.Path); u != "" {
				item["item"] = u
			}
			items = append(items, item)
		}
		b.WriteString(`<script type="application/ld+json">` +
			jsonLD(map[string]any{
				"@context":        "https://schema.org",
				"@type":           "BreadcrumbList",
				"itemListElement": items,
			}) + `</script>` + "\n")
	}
	return template.HTML(b.String())
}

// jsonLD marshals one structured-data value. encoding/json escapes
// <, > and & in strings by default, so a name can never close the
// script element it lands in.
func jsonLD(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
