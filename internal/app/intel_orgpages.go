package app

import (
	"context"
	"database/sql"
	"evesynapse/internal/app/module"
	"evesynapse/internal/htmlsanitize"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// Public corporation and alliance pages (/corporation/, /alliance/):
// where every resolved corporation and alliance name links to. They
// follow the public pilot page: the queue tables hold one assembled
// payload per organization, viewing one without a record notes a
// 'pending' row at viewed priority, and the worker drains those from
// ESI's public endpoints inside the cycle budget. Renders read stored
// rows only; a first visit shows a loading state that fills itself in.
// Ready records refresh in the background after a week; an ESI 404
// settles as 'missing'.
//
// This file is the pages. The worker's side is intel_org_worker.go.
// ---------------------------------------------------------------------------

// Organization record states (corporation_records / alliance_records).
const (
	orgStatePending = "pending"
	orgStateReady   = module.OrgStateReady
	orgStateMissing = "missing"
)

// Drain bounds: the seeded universe (every alliance, every
// roster corporation) drains through the same queues as lookups
// a human just asked for, so the per-cycle cap is sized for the
// backlog, the shared fetch allowance stays the real governor.
// A drain is one or two of ESI's cheapest public calls, which it
// answers far faster than this ever asks (the bulk name fill pulls
// hundreds a second without complaint), so organization records get
// a budget of their own each cycle instead of whatever the rest of
// the cycle leaves.
const (
	orgStaleAfter        = 7 * 24 * time.Hour
	maxOrgDrainsPerCycle = 250
	// orgFetchesPerCycle is that budget: room for every drain
	// plus the alliance each corporation record carries.
	orgFetchesPerCycle = 2 * maxOrgDrainsPerCycle
)

// corporationRecordPayload is the stored public record behind
// /corporation/: the corporation profile, with the alliance's
// name/ticker baked in when the corporation belongs to one, so
// renders never chase names.
// allianceMemberCorp is one member corporation of an alliance;
// Name is baked when the drain could resolve it, "" until then.
// allianceRecordPayload is the stored public record behind
// /alliance/: the alliance profile plus its member corporations.
// decodeCorpPayload reads a stored corporation record. The app writes
// {"corp":{...},"alliance":{...}}; a record a swarm peer sent can be the
// bare ESI corporation instead, which reads as the corp with no
// alliance. ok is false when neither shape names a corporation.
// corporationPageView is the /corporation/ page body.
type corporationPageView struct {
	CorporationID   int64
	State           string // "loading" | "missing" | "ready"
	LogoURL         string
	Name            string
	Ticker          string
	MemberCount     string
	Founded         string
	TaxRate         string
	CEOID           int64
	CEOName         string
	CEOPending      bool // CEO name still on its way; the cell polls for it
	AllianceID      int64
	AllianceLine    string // name [ticker], "" when not in an alliance
	AlliancePending bool   // alliance name still on its way; the cell polls for it
	HomeStationID   int64
	HomeStation     string
	HomePending     bool // home-station name still on its way; the cell polls for it
	HasDescription  bool
	Description     template.HTML // sanitized, same rules as mail bodies
	ViewerChars     map[int64]bool
	Freshness       string // "Updated 40s ago, because ...", "" while loading
}

// allianceMemberView is one member-corporation line.
type allianceMemberView struct {
	CorpID      int64
	Name        string
	NamePending bool // corporation name still on its way; the cell polls for it
}

// alliancePageView is the /alliance/ page body.
type alliancePageView struct {
	AllianceID         int64
	State              string // "loading" | "missing" | "ready"
	LogoURL            string
	Name               string
	Ticker             string
	Founded            string
	CreatorID          int64
	CreatorName        string
	CreatorPending     bool // creator name still on its way; the cell polls for it
	CreatorCorpID      int64
	CreatorCorp        string
	CreatorCorpPending bool // creator-corporation name still on its way
	ExecutorCorpID     int64
	ExecutorCorp       string
	ExecutorPending    bool // executor-corporation name still on its way
	MemberCount        int
	Members            []allianceMemberView
	ViewerChars        map[int64]bool
	Freshness          string // "Updated 40s ago, because ...", "" while loading
}

// handleCorporationPage renders one corporation's public record.
func (app *Application) handleCorporationPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("corporation"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	app.markGuessHit(ctx, pageWantCorporation, id, 0)
	app.foresightOpened(ctx, app.userID(ctx), foresightOrgView(targetCorporation, id))
	data.Corporation = app.loadCorporationView(ctx, id)
	if data.Corporation != nil && data.Corporation.State == "loading" {
		app.notePageWant(ctx, pageWantCorporation, id, 0)
	}
	// Viewing the profile offers the corporation to the history
	// backfill, so its kills store coverage completes in the
	// background.
	app.noteCorpsEncountered([]int64{id})
	if v := data.Corporation; v != nil && v.State == "ready" {
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:         v.Name,
			Description:   v.Name + ": corporation profile, membership and public record. EveSynapse EVE Online universe data.",
			CanonicalPath: "/corporation/",
			ImagePath:     "/corporation/card.png?corporation=" + strconv.FormatInt(id, 10),
		})
	}
	app.render(ctx, w, http.StatusOK, "corporation.html", data)
}

// handleAlliancePage renders one alliance's public record.
func (app *Application) handleAlliancePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.publicPage(ctx) // public: stored rows only

	id, err := strconv.ParseInt(r.URL.Query().Get("alliance"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	app.markGuessHit(ctx, pageWantAlliance, id, 0)
	app.foresightOpened(ctx, app.userID(ctx), foresightOrgView(targetAlliance, id))
	data.Alliance = app.loadAllianceView(ctx, id)
	data.AllianceSov = app.loadAllianceSov(ctx, id, time.Now().UTC())
	if data.Alliance != nil && data.Alliance.State == "loading" {
		app.notePageWant(ctx, pageWantAlliance, id, 0)
	}
	if v := data.Alliance; v != nil && v.State == "ready" {
		data.HeadMeta = app.HeadMeta(module.PageMeta{
			Title:         v.Name,
			Description:   v.Name + ": alliance profile, member corporations and public record. EveSynapse EVE Online universe data.",
			CanonicalPath: "/alliance/",
			ImagePath:     "/alliance/card.png?alliance=" + strconv.FormatInt(id, 10),
		})
	}
	app.render(ctx, w, http.StatusOK, "alliance.html", data)
}

// handleCorporationFragment re-renders just the corporation
// record body from the corporation_records queue.
func (app *Application) handleCorporationFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.URL.Query().Get("corporation"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad corporation fragment request", http.StatusBadRequest)
		return
	}
	app.RenderFragment(w, "corporation.html", "corporation-body", app.loadCorporationView(ctx, id))
}

// handleAllianceFragment re-renders just the alliance record
// body from the alliance_records queue.
func (app *Application) handleAllianceFragment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.URL.Query().Get("alliance"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad alliance fragment request", http.StatusBadRequest)
		return
	}
	app.RenderFragment(w, "alliance.html", "alliance-body", app.loadAllianceView(ctx, id))
}

func (app *Application) orgFreshness(ctx context.Context, kind pageWantKind, id int64, fetched sql.NullTime) string {
	if !fetched.Valid {
		return ""
	}
	now := time.Now().UTC()
	reason := app.fetchReason(ctx, foresightOrgView(string(kind), id), string(kind), id, 0, fetched.Time)
	app.noteServedAge(now.Sub(fetched.Time))
	return freshnessLine(now, fetched.Time, reason)
}

// A ready record reaches this fallback only if its payload failed to decode.
// Missing records stay settled. A pending record or a failed read renews the want.
func (app *Application) orgFallbackState(ctx context.Context, kind pageWantKind, id int64, state string, readErr error) string {
	if readErr == nil {
		switch state {
		case orgStateMissing:
			return "missing"
		case orgStateReady:
			app.requeueUnreadableOrg(ctx, kind, id)
			return "loading"
		}
	}
	var err error
	switch kind {
	case pageWantCorporation:
		err = app.WantCorporation(ctx, id, viewedPriority(ctx))
	case pageWantAlliance:
		err = app.WantAlliance(ctx, id, viewedPriority(ctx))
	}
	if err != nil {
		logging.Errorf("%s: note want for %d: %v", kind, id, err)
	}
	return "loading"
}

func (app *Application) requeueUnreadableOrg(ctx context.Context, kind pageWantKind, id int64) {
	logging.Warnf("%s: unreadable payload for %d, requeueing", kind, id)
	var err error
	switch kind {
	case pageWantCorporation:
		err = app.setCorporationRecord(ctx, db.SetCorporationRecordParams{CorporationID: id, State: orgStatePending})
	case pageWantAlliance:
		err = app.setAllianceRecord(ctx, db.SetAllianceRecordParams{AllianceID: id, State: orgStatePending})
	}
	if err != nil {
		logging.Errorf("%s: requeue %d: %v", kind, id, err)
	}
}

// loadCorporationView builds the render model for a corporation's
// record from the corporation_records queue, noting (and bumping)
// the want when no settled record exists. Cache-only; shared by
// the page and its live-region fragment.
func (app *Application) loadCorporationView(ctx context.Context, id int64) *corporationPageView {
	rec, err := app.queries.GetCorporationRecord(ctx, id)
	if err == nil && rec.State == orgStateReady {
		if view, ok := app.buildCorporationView(ctx, id, rec.Payload); ok {
			view.Freshness = app.orgFreshness(ctx, pageWantCorporation, id, rec.FetchedAt)
			return view
		}
	}
	return &corporationPageView{
		CorporationID: id,
		State:         app.orgFallbackState(ctx, pageWantCorporation, id, rec.State, err),
		LogoURL:       fmt.Sprintf("https://images.evetech.net/corporations/%d/logo?size=128", id),
		ViewerChars:   app.viewerCharSet(ctx),
	}
}

// buildCorporationView turns a stored payload into the render
// model. The CEO's name and the home-station name resolve from
// the same local tiers every other page uses (and note their own
// wants while unresolved).
func (app *Application) buildCorporationView(ctx context.Context, id int64, payload string) (*corporationPageView, bool) {
	p, ok := decodeCorpPayload(payload)
	if !ok {
		return nil, false
	}
	view := &corporationPageView{
		CorporationID: id,
		State:         "ready",
		LogoURL:       fmt.Sprintf("https://images.evetech.net/corporations/%d/logo?size=128", id),
		Name:          p.Corp.Name,
		Ticker:        p.Corp.Ticker,
		MemberCount:   esi.FormatInt(p.Corp.MemberCount),
		TaxRate:       fmt.Sprintf("%.1f%%", p.Corp.TaxRate*100),
		ViewerChars:   app.viewerCharSet(ctx),
	}
	if len(p.Corp.DateFounded) >= 10 {
		view.Founded = p.Corp.DateFounded[:10]
	}
	if p.Corp.CEOID > 0 {
		view.CEOID = p.Corp.CEOID
		view.CEOName = app.DisplayCharacter(ctx, p.Corp.CEOID)
		view.CEOPending = app.CharacterLabelPending(ctx, p.Corp.CEOID)
	}
	if p.Corp.AllianceID > 0 {
		view.AllianceID = p.Corp.AllianceID
		if p.Alliance.Name != "" {
			view.AllianceLine = p.Alliance.Name
			if p.Alliance.Ticker != "" {
				view.AllianceLine += " [" + p.Alliance.Ticker + "]"
			}
		} else {
			view.AllianceLine = app.AllianceDisplayName(ctx, p.Corp.AllianceID)
			view.AlliancePending = app.allianceNamePending(ctx, p.Corp.AllianceID)
		}
	}
	if p.Corp.HomeStationID > 0 {
		view.HomeStationID = p.Corp.HomeStationID
		if name, ok := app.esi.CachedPlaceName(ctx, p.Corp.HomeStationID); ok && name != "" {
			view.HomeStation = name
		} else if name := app.ResolvedStructureTitle(ctx, p.Corp.HomeStationID); name != "" {
			view.HomeStation = name
		} else {
			if isStructureID(p.Corp.HomeStationID) {
				app.notePageWantFromContext(ctx, pageWantStructure, p.Corp.HomeStationID)
			} else {
				app.notePageWantFromContext(ctx, pageWantPlace, p.Corp.HomeStationID)
			}
			view.HomeStation = fmt.Sprintf("Station #%d", p.Corp.HomeStationID)
			view.HomePending = true
		}
	}
	if p.Corp.Description != "" {
		view.HasDescription = true
		view.Description = htmlsanitize.Sanitize(htmlsanitize.DecodeEVEEscapes(p.Corp.Description))
	}
	return view, true
}

// loadAllianceView builds the render model for an alliance's
// record from the alliance_records queue, noting (and bumping)
// the want when no settled record exists. Cache-only; shared by
// the page and its live-region fragment.
func (app *Application) loadAllianceView(ctx context.Context, id int64) *alliancePageView {
	rec, err := app.queries.GetAllianceRecord(ctx, id)
	if err == nil && rec.State == orgStateReady {
		if view, ok := app.buildAllianceView(ctx, id, rec.Payload); ok {
			view.Freshness = app.orgFreshness(ctx, pageWantAlliance, id, rec.FetchedAt)
			return view
		}
	}
	return &alliancePageView{
		AllianceID:  id,
		State:       app.orgFallbackState(ctx, pageWantAlliance, id, rec.State, err),
		LogoURL:     fmt.Sprintf("https://images.evetech.net/alliances/%d/logo?size=128", id),
		ViewerChars: app.viewerCharSet(ctx),
	}
}

// buildAllianceView turns a stored payload into the render model.
func (app *Application) buildAllianceView(ctx context.Context, id int64, payload string) (*alliancePageView, bool) {
	p, ok := decodeAlliancePayload(payload)
	if !ok {
		return nil, false
	}
	view := &alliancePageView{
		AllianceID:  id,
		State:       "ready",
		LogoURL:     fmt.Sprintf("https://images.evetech.net/alliances/%d/logo?size=128", id),
		Name:        p.Alliance.Name,
		Ticker:      p.Alliance.Ticker,
		MemberCount: len(p.Corporations),
		ViewerChars: app.viewerCharSet(ctx),
	}
	if len(p.Alliance.DateFounded) >= 10 {
		view.Founded = p.Alliance.DateFounded[:10]
	}
	if p.Alliance.CreatorID > 0 {
		view.CreatorID = p.Alliance.CreatorID
		view.CreatorName = app.DisplayCharacter(ctx, p.Alliance.CreatorID)
		view.CreatorPending = app.CharacterLabelPending(ctx, p.Alliance.CreatorID)
	}
	if p.Alliance.CreatorCorporationID > 0 {
		view.CreatorCorpID = p.Alliance.CreatorCorporationID
		view.CreatorCorp = app.CorpDisplayName(ctx, p.Alliance.CreatorCorporationID)
		view.CreatorCorpPending = app.corpNamePending(ctx, p.Alliance.CreatorCorporationID)
	}
	if p.Alliance.ExecutorCorporationID > 0 {
		view.ExecutorCorpID = p.Alliance.ExecutorCorporationID
		view.ExecutorCorp = app.CorpDisplayName(ctx, p.Alliance.ExecutorCorporationID)
		view.ExecutorPending = app.corpNamePending(ctx, p.Alliance.ExecutorCorporationID)
	}
	// Member names in one lookup (memory, then one query against
	// entity_names) rather than a record read per corporation: an
	// alliance of hundreds rendered in hundreds of round trips. The
	// name baked into the record is the fallback. Only a few names
	// still unknown after that take the per-corporation path, which
	// also queues their fetch; the rest show as pending until the
	// next alliance refresh names them.
	ids := make([]int64, len(p.Corporations))
	for i, member := range p.Corporations {
		ids[i] = member.ID
	}
	known := app.namesFor(ctx, esi.NameCorporation, ids)
	resolveLeft := allianceMemberResolveCap
	for _, member := range p.Corporations {
		row := allianceMemberView{CorpID: member.ID, Name: known[member.ID]}
		if row.Name == "" {
			row.Name = member.Name
		}
		if row.Name == "" && resolveLeft > 0 {
			resolveLeft--
			row.Name = app.CorpDisplayName(ctx, member.ID)
			row.NamePending = row.Name == fmt.Sprintf("Corporation #%d", member.ID) &&
				app.corpNamePending(ctx, member.ID)
		} else if row.Name == "" {
			row.Name = fmt.Sprintf("Corporation #%d", member.ID)
			row.NamePending = true
		}
		view.Members = append(view.Members, row)
	}
	return view, true
}

// allianceMemberResolveCap bounds the per-corporation resolves one
// alliance render may make for names no lookup knows yet.
const allianceMemberResolveCap = 20

// ResolvedCorpName reads the corporation-name tiers without
// queueing work: the name, and whether the answer is settled (a
// settled empty name means EVE has no such corporation).
func (app *Application) ResolvedCorpName(ctx context.Context, corpID int64) (string, bool) {
	if name, ok := app.esi.CachedCorpName(corpID); ok && name != "" {
		return name, true
	}
	rec, err := app.queries.GetCorporationRecord(ctx, corpID)
	if err != nil {
		return "", false
	}
	if rec.State == orgStateReady {
		if payload, ok := decodeCorpPayload(rec.Payload); ok {
			app.esi.StoreCorpName(corpID, payload.Corp.Name)
			return payload.Corp.Name, true
		}
		// Ready but unreadable: the drain would leave it a week, so it
		// goes back in the queue now, at the priority it had.
		app.requeueUnreadableOrg(ctx, pageWantCorporation, corpID)
	}
	if rec.State == orgStateMissing {
		return "", true
	}
	return "", false
}

// corpNamePending reports whether a corporation label is still
// waiting on its first local answer.
func (app *Application) corpNamePending(ctx context.Context, corpID int64) bool {
	_, settled := app.ResolvedCorpName(ctx, corpID)
	return !settled
}

// CorpDisplayName resolves a corporation's display name from the
// local tiers, the in-process cache, then a ready organization
// record, noting a viewed-priority want while it is unresolved
// so the name (and its page) warm in the background. The
// "Corporation #<id>" fallback is the answer until then. Shared
// by every surface that renders a corporation name.
func (app *Application) CorpDisplayName(ctx context.Context, corpID int64) string {
	if name, settled := app.ResolvedCorpName(ctx, corpID); settled && name != "" {
		return name
	}
	app.notePageWantFromContext(ctx, pageWantCorporation, corpID)
	return fmt.Sprintf("Corporation #%d", corpID)
}

// resolvedAllianceName is resolvedCorpName for alliances.
func (app *Application) resolvedAllianceName(ctx context.Context, allianceID int64) (string, bool) {
	if name, ok := app.esi.CachedAllianceName(allianceID); ok && name != "" {
		return name, true
	}
	rec, err := app.queries.GetAllianceRecord(ctx, allianceID)
	if err != nil {
		return "", false
	}
	if rec.State == orgStateReady {
		if payload, ok := decodeAlliancePayload(rec.Payload); ok {
			app.esi.StoreAllianceName(allianceID, payload.Alliance.Name)
			return payload.Alliance.Name, true
		}
		app.requeueUnreadableOrg(ctx, pageWantAlliance, allianceID)
	}
	if rec.State == orgStateMissing {
		return "", true
	}
	return "", false
}

// allianceNamePending reports whether an alliance label is
// still waiting on its first local answer.
func (app *Application) allianceNamePending(ctx context.Context, allianceID int64) bool {
	_, settled := app.resolvedAllianceName(ctx, allianceID)
	return !settled
}

// AllianceDisplayName is corpDisplayName for alliances.
func (app *Application) AllianceDisplayName(ctx context.Context, allianceID int64) string {
	if name, settled := app.resolvedAllianceName(ctx, allianceID); settled && name != "" {
		return name
	}
	app.notePageWantFromContext(ctx, pageWantAlliance, allianceID)
	return fmt.Sprintf("Alliance #%d", allianceID)
}

// resolvedPlaceName reads the place-name tiers without queueing
// work: the SDE/cache station or system name, then a resolved
// structure title; settled with an empty name when the structure
// queue has a settled miss for the id.
func (app *Application) resolvedPlaceName(ctx context.Context, id int64) (string, bool) {
	if name, ok := app.esi.CachedPlaceName(ctx, id); ok && name != "" {
		return name, true
	}
	if name := app.ResolvedStructureTitle(ctx, id); name != "" {
		return name, true
	}
	if row, err := app.queries.GetStructureName(ctx, id); err == nil && row.State == esi.StructureMissing {
		return "", true
	}
	return "", false
}

type corporationRecordPayload = module.CorporationRecordPayload
type allianceMemberCorp = module.AllianceMemberCorp
type allianceRecordPayload = module.AllianceRecordPayload

func decodeCorpPayload(raw string) (corporationRecordPayload, bool) {
	return module.DecodeCorpPayload(raw)
}

func decodeAlliancePayload(raw string) (allianceRecordPayload, bool) {
	return module.DecodeAlliancePayload(raw)
}
