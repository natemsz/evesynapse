package app

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// TestAccountThemeSaveAndRender: the theme is an account setting.
// Saving posts to /settings/theme, the stored values are rendered
// onto <html> by the server on later loads, and one account's
// theme never appears on another account's pages.
func TestAccountThemeSaveAndRender(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	userA, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user A: %v", err)
	}
	userB, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user B: %v", err)
	}
	seedCharacter(t, q, userA.ID, fixtureCharA, "Fixture A")
	seedCharacter(t, q, userB.ID, fixtureCharB, "Fixture B")
	cookieA := sessionCookie(t, app, userA.ID, fixtureCharA, "Fixture A")
	cookieB := sessionCookie(t, app, userB.ID, fixtureCharB, "Fixture B")

	post := func(cookie *http.Cookie, form url.Values) int {
		req := httptest.NewRequest(http.MethodPost, "/settings/theme", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		return rec.Code
	}

	legacy := parseThemePrefs(`{"scheme":"minmatar-v3","tier":"minimalistic","backdrop":"muted","vision":"redgreen","starsOnly":true}`)
	if legacy != (themePrefs{Backdrop: "glow", Vision: "redgreen"}) {
		t.Fatalf("saved default theme = %+v", legacy)
	}

	// Nothing saved yet: the load says so, and no theme attributes
	// are rendered.
	code, body := getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters before save: status %d", code)
	}
	mustContain(t, "no saved theme", body, `<meta name="es-theme-account" content="none">`)
	if strings.Contains(body, "data-scheme=") || strings.Contains(body, "data-backdrop=") {
		t.Fatal("theme attributes rendered before any save")
	}

	// The save the browser's adoption posts lands on the account.
	adopt := url.Values{"scheme": {"jove"}, "tier": {"minimalistic"}, "backdrop": {""}}
	if code := post(cookieA, adopt); code != http.StatusOK {
		t.Fatalf("adoption save: status %d", code)
	}
	if prefs, stored := app.themePrefsFor(ctx, userA.ID); !stored || prefs.Scheme != "jove" || prefs.Tier != "minimalistic" {
		t.Fatalf("stored prefs = %+v, stored=%v; want jove/minimalistic", prefs, stored)
	}

	// Later loads render the account's theme in the server's own
	// HTML, ahead of any script.
	code, body = getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters after save: status %d", code)
	}
	mustContain(t, "stored theme rendered", body,
		`<html lang="en" data-nav="rail" data-scheme="jove" data-tier="minimalistic">`)
	mustContain(t, "stored marker", body, `<meta name="es-theme-account" content="stored">`)

	// Account B is untouched by A's theme.
	code, body = getPage(t, app, cookieB, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters for B: status %d", code)
	}
	mustContain(t, "B has no saved theme", body, `<meta name="es-theme-account" content="none">`)
	if strings.Contains(body, "data-scheme=") {
		t.Fatal("account A's theme rendered for account B")
	}

	// A scheme the picker cannot produce is refused, and a return
	// to the default saves as a stored default with its backdrop.
	if code := post(cookieA, url.Values{"scheme": {"neon"}, "tier": {"muted"}}); code != http.StatusBadRequest {
		t.Fatalf("unknown scheme: status %d, want 400", code)
	}
	if code := post(cookieA, url.Values{"scheme": {""}, "tier": {""}, "backdrop": {"muted"}}); code != http.StatusOK {
		t.Fatalf("default save: status %d", code)
	}
	code, body = getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters after default save: status %d", code)
	}
	mustContain(t, "default backdrop rendered", body,
		`<html lang="en" data-nav="rail" data-backdrop="muted">`)
	mustContain(t, "default still stored", body, `<meta name="es-theme-account" content="stored">`)

	// The color-blind mode saves beside the scheme and renders onto
	// <html>; a post that leaves the field out keeps the stored mode,
	// and a mode the picker cannot produce is refused.
	if code := post(cookieA, url.Values{"scheme": {"caldari"}, "tier": {"muted"}, "backdrop": {"muted"}, "vision": {"redgreen"}}); code != http.StatusOK {
		t.Fatalf("vision save: status %d", code)
	}
	if code := post(cookieA, url.Values{"scheme": {"gallente"}, "tier": {"muted"}, "backdrop": {"muted"}}); code != http.StatusOK {
		t.Fatalf("save without vision: status %d", code)
	}
	code, body = getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters after vision save: status %d", code)
	}
	mustContain(t, "vision rendered beside the scheme", body,
		`<html lang="en" data-nav="rail" data-scheme="gallente" data-tier="muted" data-vision="redgreen">`)
	if code := post(cookieA, url.Values{"scheme": {""}, "tier": {""}, "backdrop": {"muted"}, "vision": {"sepia"}}); code != http.StatusBadRequest {
		t.Fatalf("unknown vision: status %d, want 400", code)
	}

	// Starfield-only saves beside Full or Muted tiers and renders onto
	// <html>; a post that leaves the field out keeps the stored choice,
	// while switching to Minimalistic turns Starfield-only off.
	if code := post(cookieA, url.Values{"scheme": {"caldari"}, "tier": {"muted"}, "backdrop": {"muted"}, "starsOnly": {"1"}}); code != http.StatusOK {
		t.Fatalf("starsOnly save: status %d", code)
	}
	if code := post(cookieA, url.Values{"scheme": {"jove"}, "tier": {"muted"}, "backdrop": {"muted"}}); code != http.StatusOK {
		t.Fatalf("save without starsOnly: status %d", code)
	}
	code, body = getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters after starsOnly save: status %d", code)
	}
	mustContain(t, "stars-only rendered beside scheme", body,
		`<html lang="en" data-nav="rail" data-scheme="jove" data-tier="muted" data-vision="redgreen" data-stars-only="1">`)
	if strings.Contains(body, `rel="preload" as="image"`) {
		t.Fatal("stars-only should skip wallpaper image preloads on interior pages")
	}
	code, homeBody := getPage(t, app, cookieA, "/")
	if code != http.StatusOK {
		t.Fatalf("home after starsOnly save: status %d", code)
	}
	mustContain(t, "home carries data-home-page marker", homeBody, `data-home-page`)
	if strings.Contains(homeBody, `rel="preload" as="image"`) {
		t.Fatal("stars-only should skip wallpaper image preloads on the home page")
	}
	if code := post(cookieA, url.Values{"scheme": {"jove"}, "tier": {"minimalistic"}, "backdrop": {"muted"}, "starsOnly": {"1"}}); code != http.StatusOK {
		t.Fatalf("minimalistic save: status %d", code)
	}
	code, body = getPage(t, app, cookieA, "/characters/")
	if code != http.StatusOK {
		t.Fatalf("characters after minimalistic save: status %d", code)
	}
	mustContain(t, "minimalistic clears stars-only", body,
		`<html lang="en" data-nav="rail" data-scheme="jove" data-tier="minimalistic" data-vision="redgreen">`)
	if got := parseThemePrefs(`{"backdrop":"glow","starsOnly":true}`); got.StarsOnly {
		t.Error("parseThemePrefs should turn off starsOnly on default minimalistic glow")
	}
	if got := parseThemePrefs(`{"scheme":"caldari","tier":"minimalistic","starsOnly":true}`); got.StarsOnly {
		t.Error("parseThemePrefs should turn off starsOnly on scheme minimalistic tier")
	}
	if code := post(cookieA, url.Values{"scheme": {"jove"}, "tier": {"muted"}, "backdrop": {"muted"}, "starsOnly": {"maybe"}}); code != http.StatusBadRequest {
		t.Fatalf("unknown starsOnly: status %d, want 400", code)
	}
	for _, invalid := range []string{"1,360,220,50,60", "1,2,3,4,101", "1,red,0,0,0"} {
		if code := post(cookieA, url.Values{"custom": {invalid}}); code != http.StatusBadRequest {
			t.Fatalf("invalid palette %q returned %d", invalid, code)
		}
	}
	if code := post(cookieA, url.Values{"custom": {"1,359,0,240,100"}, "contrast": {"1"}}); code != http.StatusOK {
		t.Fatalf("save palette and contrast returned %d", code)
	}
	if code := post(cookieA, url.Values{"scheme": {"amarr"}, "tier": {"muted"}}); code != http.StatusOK {
		t.Fatalf("older theme client returned %d", code)
	}
	_, body = getPage(t, app, cookieA, "/characters/")
	mustContain(t, "preserved appearance", body, `data-contrast="high"`, `data-palette="1,359,0,240,100"`, `data-vision="redgreen"`)
	_, body = getPage(t, app, cookieA, "/settings")
	mustContain(t, "interface tabs", body, `aria-controls="appearance-reading"`, `aria-controls="appearance-custom"`)
}

// TestSignupThemePrefs: the sign-up theme step's two answers map
// onto the stored account theme: the default look's types are its
// backdrop strengths and a scheme's types are its tiers.
func TestSignupThemePrefs(t *testing.T) {
	setAssetsBase("https://cdn.example.com")
	t.Cleanup(func() { setAssetsBase("") })
	cases := []struct {
		scheme, tierType string
		want             themePrefs
		ok               bool
	}{
		{"", "full", themePrefs{Backdrop: "full"}, true},
		{"", "muted", themePrefs{Backdrop: "muted"}, true},
		{"", "minimalistic", themePrefs{Backdrop: "glow"}, true},
		{"soe", "muted", themePrefs{Scheme: "soe", Tier: "muted"}, true},
		{"soe", "minimalistic", themePrefs{Scheme: "soe", Tier: "minimalistic"}, true},
		{"soe", "full", themePrefs{Scheme: "soe", Tier: "full"}, true},
		{"minmatar", "full", themePrefs{Scheme: "minmatar", Tier: "full"}, true},
		{"minmatar", "muted", themePrefs{Scheme: "minmatar", Tier: "muted"}, true},
		{"nope", "muted", themePrefs{}, false},
		{"soe", "loud", themePrefs{}, false},
		{"", "", themePrefs{}, false},
	}
	for _, c := range cases {
		got, ok := signupThemePrefs(c.scheme, c.tierType)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("signupThemePrefs(%q, %q) = %v, %v; want %v, %v", c.scheme, c.tierType, got, ok, c.want, c.ok)
		}
	}
}

// TestSheetsReadTokensThatExist: a sheet may only read a token that a
// sheet or a script sets, and a color-vision mode may only set tokens
// that are read. Browsers drop a misspelled token without a word.
func TestSheetsReadTokensThatExist(t *testing.T) {
	var css, scripts strings.Builder
	names, _ := fs.Glob(staticFS, "static/*.*s")
	for _, name := range names {
		raw, err := fs.ReadFile(staticFS, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.HasSuffix(name, ".css") {
			css.Write(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAll(raw, nil))
		} else {
			scripts.Write(raw)
		}
	}
	sheets, js := css.String(), scripts.String()
	for _, m := range regexp.MustCompile(`var\((--[\w-]+)\s*\)`).FindAllStringSubmatch(sheets, -1) {
		if !strings.Contains(js, m[1]) && !regexp.MustCompile(regexp.QuoteMeta(m[1])+`\s*:`).MatchString(sheets) {
			t.Errorf("a sheet reads %s, which nothing sets", m[1])
		}
	}
	for _, rule := range regexp.MustCompile(`html\[data-vision[^{}]*\{([^}]*)\}`).FindAllStringSubmatch(sheets, -1) {
		for _, m := range regexp.MustCompile(`(--[\w-]+)\s*:`).FindAllStringSubmatch(rule[1], -1) {
			if strings.HasPrefix(m[1], "--pi-k-") {
				continue // the PI map looks these up by kind
			}
			if !strings.Contains(js, m[1]) && !regexp.MustCompile(`var\(`+m[1]+`[\s,)]`).MatchString(sheets) {
				t.Errorf("a color-vision mode sets %s, which nothing reads", m[1])
			}
		}
	}
}
