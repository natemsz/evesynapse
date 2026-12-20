package app

import (
	"bytes"
	"context"
	"net/http"

	"evesynapse/internal/app/module"
	"evesynapse/internal/holo"
	"evesynapse/internal/logging"
)

// The anonymous landing page: a standalone shell (its own slim
// header, no sidebar) rendered from templates/landing.html. It
// is the site's public face: a hero with the three doors (sign
// up, the demo, the public tools), the tool inventory, what
// sets EveSynapse apart, and the trust points. Everything on it
// is static copy; the page reads no live data at render.

type landingData struct {
	module.ShellData
	Fleet         map[string]string
	Error         string
	SSOConfigured bool
	PublicTools   landingPublicTools
}

// buildLanding assembles the landing page's data.
func (app *Application) buildLanding() landingData {
	d := landingData{
		SSOConfigured: app.cfg.SSOConfigured(),
		PublicTools:   buildLandingPublicTools(app.cfg.publicTools),
	}
	d.PublicTools.Demo = app.demoOpen()
	// Share the fitting viewer's content-addressed hulls. A missing bake
	// should never prevent someone from reaching the landing page.
	d.Fleet = make(map[string]string)
	for name, id := range map[string]int64{"hel": 22852, "loki": 29990, "tempest": 639, "hurricane": 24702} {
		if v := holo.For(id, nil); v != nil && len(v.Parts) == 1 {
			d.Fleet[name] = v.Parts[0].Mesh
		}
	}
	return d
}

func (app *Application) renderLanding(ctx context.Context, w http.ResponseWriter, data landingData) {
	app.fillShell(ctx, &data.ShellData, "landing.html")
	ts, err := parsedTemplate(&pageTemplates, "landing", "landing.html", "templates/wordmark.html", "templates/noticebanners.html")
	if err != nil {
		logging.Errorf("parse template landing.html: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	buf := new(bytes.Buffer)
	if err := ts.ExecuteTemplate(buf, "landing", data); err != nil {
		logging.Errorf("execute template landing.html: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = buf.WriteTo(w)
}
