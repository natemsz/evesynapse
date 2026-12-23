//go:build !core_only

package app

import (
	"html/template"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jba/templatecheck"
)

// TestTemplatesUseOnlyFieldsThatExist checks every page template against
// the Go type it is drawn with, branches the page did not take included:
// a field or method that is not there otherwise fails only for the
// reader who first takes that branch. The types are noted while the
// demo's pages are drawn, so there is no list to keep. A page the walk
// does not reach is checked against pageData, which the pages outside
// the modules use.
func TestTemplatesUseOnlyFieldsThatExist(t *testing.T) {
	site, _, _ := demoTestApp(t)
	DisableBotGuard(site)

	files, err := templatesFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	var pages []string
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		src, err := templatesFS.ReadFile("templates/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), `{{define "content"}}`) {
			pages = append(pages, f.Name())
		}
	}

	// Each page is put in the render cache with a base that notes its
	// data first.
	var mu sync.Mutex
	drawnWith := map[string]any{}
	t.Cleanup(pageTemplates.Clear)
	for _, page := range pages {
		note := template.FuncMap{"notedata": func(data any) string {
			mu.Lock()
			defer mu.Unlock()
			drawnWith[page] = data
			return ""
		}}
		ts, err := template.New("base").Funcs(linkFuncMap()).Funcs(note).
			ParseFS(templatesFS, append(slices.Clone(pageTemplateFiles(page)), "templates/"+page)...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ts.AddParseTree("base-itself", ts.Lookup("base").Tree.Copy()); err != nil {
			t.Fatal(err)
		}
		if _, err := ts.Parse(`{{define "base"}}{{notedata .}}{{template "base-itself" .}}{{end}}`); err != nil {
			t.Fatal(err)
		}
		pageTemplates.Store(page, ts)
	}
	walkDemo(t, site, "/", "/contracts/search/1/", "/items/abyssal/1/")
	if len(drawnWith) < 80 {
		t.Errorf("the walk drew only %d of %d pages", len(drawnWith), len(pages))
	}

	var fresh sync.Map
	for _, page := range pages {
		ts, err := parsedTemplate(&fresh, "base", page, pageTemplateFiles(page)...)
		if err != nil {
			t.Fatal(err)
		}
		data, drawn := drawnWith[page]
		if !drawn {
			data = pageData{}
		}
		if err := templatecheck.CheckHTML(ts.Lookup("base"), data); err != nil {
			t.Errorf("%s: %v", page, err)
			if !drawn {
				t.Logf("the demo never drew %s, so pageData was assumed: if it has a type of its own, start walkDemo at its address too", page)
			}
		}
	}
}

// walkDemo signs in to the demo and follows links from the given
// addresses, opening one page of each kind: /pilot/1/ and /pilot/2/ are
// one kind, and so is a page with another query.
func walkDemo(t *testing.T, site *Application, from ...string) {
	t.Helper()
	var cookie *http.Cookie
	for _, c := range get(site, nil, "/auth/demo").Result().Cookies() {
		if c.Name == "evesynapse_session" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("demo sign-in set no session cookie")
	}
	link := regexp.MustCompile(`href="(/[^"#]*)"`)
	number := regexp.MustCompile(`[0-9]+`)
	seen := map[string]bool{}
	for len(from) > 0 {
		page := get(site, cookie, from[0])
		from = from[1:]
		if !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
			continue
		}
		for _, m := range link.FindAllStringSubmatch(page.Body.String(), -1) {
			path := strings.ReplaceAll(m[1], "&amp;", "&")
			kind, _, _ := strings.Cut(number.ReplaceAllString(path, "0"), "?")
			if seen[kind] || strings.HasPrefix(path, "//") || strings.HasPrefix(path, "/static/") ||
				strings.HasPrefix(path, "/auth/") || strings.HasPrefix(path, "/logout") {
				continue
			}
			seen[kind] = true
			from = append(from, path)
		}
	}
}
