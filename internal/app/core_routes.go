package app

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/holo"
	"evesynapse/internal/logging"
)

func (app *Application) mountHomeAndSiteRoutes(r chi.Router) {
	r.Get("/", app.handleHome)
	r.Route("/home", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/widget/{key}", app.handleHomeWidget)
		r.Get("/widgets", app.handleHomeWidgets)
		r.Post("/layout", app.handleHomeLayout)
		r.Post("/customize-prompt", app.handleCustomizePrompt)
		r.Post("/widget-config", app.handleWidgetConfig)
		r.Post("/briefing/dismiss", app.handleBriefingDismiss)
		r.Post("/briefing/restore", app.handleBriefingRestore)
	})
	r.Get("/healthz", app.handleHealthz)
	// The market API (market_api.go): read-only, key-gated, rate-limited.
	app.mountMarketAPI(r)
	// The public service summary the status page reads (core_status.go).
	r.Get(statusPath, app.handleStatus)
	r.Get("/favicon.ico", handleFavicon)
	// The push service worker, from the root so it can act for the
	// whole site (notify_push.go).
	r.Get("/sw.js", handleServiceWorker)
	// The statement that names the site's Android app (core_assetlinks.go).
	r.Get(assetLinksPath, app.handleAssetLinks)

	// Embedded static assets (stylesheet, scripts, fonts, the 2013
	// wallpaper); core_static.go has the caching rules. A failure here
	// is loud and fail-closed (503 on /static/*): silently
	// skipping the route served every page unstyled with no
	// signal anywhere.
	if assets, err := staticHandler(); err != nil {
		logging.Errorf("evesynapse: static assets unavailable: %v", err)
		r.Handle("/static/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "static assets unavailable", http.StatusServiceUnavailable)
		}))
	} else {
		r.Handle("/static/*", assets)
	}
	// The fitting hologram's baked meshes and stills (internal/holo),
	// named by content and cached for good.
	r.Handle("/holo/*", holo.Handler())
	// The About page (about, contact, privacy policy) is public:
	// the footer on every page links into its anchored sections.
	r.Get("/about", app.handleAbout)
	r.Get("/about/", app.handleAbout)
	r.Get("/license", app.handleLicense)
	r.Get("/license/", app.handleLicense)
	// The changelog is public for the same reason: what each
	// release changed should be readable without an account,
	// and the footer on every page links here.
	r.Get("/changelog", app.handleChangelog)
	r.Get("/changelog/", app.handleChangelog)
	// The Report a bug page is public for the same reason: the
	// people who hit a bug may not have an account yet, and the
	// footer on every page links here.
	r.Get("/report", app.handleReport)
	r.Get("/report/", app.handleReport)
}

func (app *Application) mountAuthRoutes(r chi.Router, anonPages, authStart func(http.Handler) http.Handler) {
	r.Get("/auth/link", app.handleLinkChoose)
	r.With(authStart).Get("/auth/eve", app.handleEVELogin)
	r.With(authStart).Get("/auth/login", app.handleEVELoginIdentity)
	// A Fleets sign-in with no account and no permissions
	// (verified_pilots.go).
	r.With(anonPages).Get("/auth/pilot", app.handlePilotSignIn)
	r.Post("/auth/pilot/forget", app.handlePilotForget)
	// The landing page's Try it now: a session on the shared
	// demo account, no EVE SSO (demo.go).
	r.With(anonPages).Get("/auth/demo", app.handleDemoSignIn)
	r.Get("/auth/callback", app.handleEVECallback)
	r.Get("/auth/confirm", app.handleLinkConfirm)
	r.Post("/auth/confirm", app.handleLinkConfirmPost)
	r.Get("/auth/merge", app.handleMerge)
	r.Post("/auth/merge", app.handleMergePost)
	// Signing out changes state, so it is a POST: a link or an image
	// tag on another page cannot sign the visitor out.
	r.Post("/auth/logout", app.handleSignOut)

	// Second factor (auth_webauthn.go): the assertion page and
	// its ceremonies, plus forced enrollment for admins with no
	// key yet. Pending sessions reach only these, sign-out, and
	// the SSO round trip (factorGate).
	r.Get("/auth/factor", app.handleFactor)
	r.Post("/auth/factor/begin", app.handleFactorBegin)
	r.Post("/auth/factor/finish", app.handleFactorFinish)
	r.Post("/auth/factor/qr", app.handleWebAuthnQRCreate)
	r.Get("/auth/factor/qr/status", app.handleWebAuthnQRStatus)
	r.Post("/auth/factor/qr/cancel", app.handleWebAuthnQRCancel)
	r.Get("/auth/factor/qr/device", app.handleWebAuthnQRDevicePage)
	r.Post("/auth/factor/qr/device/options", app.handleWebAuthnQRDeviceOptions)
	r.Post("/auth/factor/qr/device/verify", app.handleWebAuthnQRDeviceVerify)
	r.Post("/auth/factor/recover", app.handleFactorRecover)
	r.Get("/auth/enroll", app.handleEnroll)
	r.Post("/auth/enroll/begin", app.handleEnrollBegin)
	r.Post("/auth/enroll/finish", app.handleEnrollFinish)
	r.Post("/auth/enroll/confirm", app.handleEnrollConfirm)

	// Settings security section (auth_webauthn.go): key
	// management and recovery codes. Behind requireAuth, so
	// pending sessions never reach them.
	r.With(app.requireAuth).Post("/settings/security/keys/begin", app.handleSecurityKeysBegin)
	r.With(app.requireAuth).Post("/settings/security/keys/finish", app.handleSecurityKeysFinish)
	r.With(app.requireAuth).Post("/settings/security/keys/remove", app.handleSecurityKeysRemove)
	r.With(app.requireAuth).Post("/settings/security/codes/regenerate", app.handleSecurityCodesRegenerate)
}

func (app *Application) mountAdminRoutes(r chi.Router) {
	r.Route("/admin", func(r chi.Router) {
		r.Use(app.requireAdmin)
		r.Get("/", app.handleAdmin)
		// The Usage tab (admin_usage.go): human-only usage analytics split by
		// signed-up and public visitors, peak hours, sign-in entry pages,
		// slow pages, and real user errors.
		r.Get("/usage/", app.handleAdminUsage)
		// The System tab (admin_system.go): host and process
		// telemetry alongside EveSynapse's app-specific memory breakdown.
		r.Get("/system/", app.handleAdminSystem)
		// The live feed the Overview and System tabs hold (admin_live.go).
		r.Get("/stream", app.handleAdminStream)
		// The Accounts tab (core_admin.go): account totals, lookup, removal,
		// and the anonymous-market switch.
		r.Get("/accounts/", app.handleAdminAccounts)
		// The ESI Details tab (admin_esi.go): the instance's ESI
		// traffic and the worker's backlogs, read-only like the rest.
		r.Get("/esi/", app.handleAdminESI)
		// The Sync tab (sync.go): the worker and data-freshness
		// page, living under Admin; /sync/ redirects here.
		r.Get("/sync/", app.handleSync)
		r.Post("/sync/warm", app.handleSyncWarm)
		r.Post("/sync/sde", app.handleSyncSDE)
		// An uploaded dump in place of the regular one (sde_override.go).
		r.Post("/sync/sde/upload", app.handleSDEOverrideUpload)
		r.Post("/sync/sde/upload/clear", app.handleSDEOverrideClear)
		// What the Sync and Admin search boxes suggest while typing.
		r.Get("/suggest", app.handleCharacterSuggest)
		r.Post("/accounts/remove", app.handleAdminAccountRemove)
		r.Post("/market-anon", app.handleAdminMarketAnon)
		// The runtime switches (admin_switches.go).
		r.Post("/switch", app.handleAdminSwitch)
		// The Notices tab (notices.go): global banners and their audit trail.
		r.Get("/notices/", app.handleAdminNotices)
		r.Post("/notices/save", app.handleAdminNoticeSave)
		r.Post("/notices/retire", app.handleAdminNoticeRetire)
		r.Post("/notices/preview", app.handleAdminNoticePreview)
		// The Audit tab (admin_audit.go): every admin write, filterable.
		r.Get("/audit/", app.handleAdminAudit)
		// The Go profiler (admin_pprof.go).
		mountAdminPprof(r)
	})
}

func (app *Application) mountAccountRoutes(r chi.Router) {
	r.Route("/corporations", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleCorporations)
		r.Get("/settings/", app.handleCorpSettings)
		r.Post("/settings/save", app.handleCorpSettingsSave)
		r.Get("/killmails/", app.handleCorpKillmails)
	})

	r.Route("/profit", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleProfit)
		r.Post("/prefs", app.handleProfitPrefs)
		r.Post("/basis", app.handleProfitBasis)
		r.Get("/blueprint/", app.handleProfitBlueprint)
		r.Post("/job-event", app.handleProfitJobEvent)
		r.Post("/facility", app.handleProfitFacility)
		r.Post("/lp-pick", app.handleProfitLPPick)
		r.Post("/lp-value", app.handleProfitLPValue)
	})

	r.Route("/assets", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleAssets)
		r.Post("/filters", app.handleAssetsFilterSave)
		r.Post("/filters/delete", app.handleAssetsFilterDelete)
	})

	r.Route("/planets", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handlePlanets)
	})

	// Settings (notify_pages.go): one page with Notifications and
	// Interface tabs. The notification settings live on the first
	// tab; the old address redirects there.
	r.With(app.requireAuth).Get("/settings", app.handleSettings)
	r.With(app.requireAuth).Get("/status/freshness", app.handleStatusFreshness)
	r.With(app.requireAuth).Post("/settings/theme", app.handleSettingsThemeSave)
	r.With(app.requireAuth).Post("/settings/visualizations", app.handleSettingsVisualizationsSave)
	r.With(app.requireAuth).Post("/settings/fitting", app.handleSettingsFittingSave)
	r.With(app.requireAuth).Post("/settings/api-keys", app.handleAPIKeyCreate)
	r.With(app.requireAuth).Post("/settings/api-keys/revoke", app.handleAPIKeyRevoke)
	// A signed-in visitor dismissing a global notice (notices.go);
	// anonymous visitors keep theirs in a cookie only.
	r.With(app.requireAuth).Post("/notices/dismiss", app.handleNoticeDismiss)

	// Notifications (notify_pages.go): the list, and the two actions
	// that change what is unread.
	r.Route("/notifications", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleNotifications)
		r.Get(strings.TrimPrefix(notifyBadgePath, "/notifications"), app.handleNotifyBadge)
		r.Post("/read", app.handleNotificationsRead)
		r.Post("/open", app.handleNotificationsOpen)
		r.Post("/prompt", app.handleNotifyPrompt)
		r.Get("/settings", app.handleNotificationSettingsRedirect)
		r.Post("/settings", app.handleNotificationSettingsSave)
		r.Post("/push/subscribe", app.handlePushSubscribe)
		r.Post("/push/unsubscribe", app.handlePushUnsubscribe)
		r.Post("/push/test", app.handlePushTest)
	})
}

func (app *Application) mountFleetRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// Fleets (fleets.go): open to anyone at the level each page allows;
	// the handlers decide, so a Fleets entry point never falls through
	// to the full sign-in.
	fleets := r.With(anonPages)
	fleets.Get("/fleets", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, fleetsPath, http.StatusMovedPermanently)
	})
	fleets.Get(fleetsPath, app.handleFleets)
	fleets.Get(planPath, app.handleOpNew)
	fleets.Get("/fleets/example/", app.handleFleetExample)
	fleets.Post("/fleets/save", app.handleOpSave)
	fleets.Get(fleetHistoryPath, app.handleFleetHistory)
	// The list of reports was a page of its own until it joined Past Fleets.
	fleets.Get("/fleets/reports/", func(w http.ResponseWriter, r *http.Request) {
		to := url.URL{Path: fleetHistoryPath, RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, to.String(), http.StatusMovedPermanently)
	})
	fleets.Get(module.FleetLeadersPath, app.handleFleetLeaders)
	fleets.Get(fleetPermissionsPath, app.handleFleetPermissions)
	fleets.Post(fleetPermissionsPath, app.handleFleetPermissionsSave)
	fleets.Get("/fleets/{opID:[0-9]+}/", app.handleOp)
	fleets.Get("/fleets/{opID:[0-9]+}/edit", app.handleOpEdit)
	fleets.Post("/fleets/{opID:[0-9]+}/signup", app.handleOpSignup)
	fleets.Post("/fleets/{opID:[0-9]+}/cancel", app.handleOpCancel)
	fleets.Post("/fleets/{opID:[0-9]+}/attendance", app.handleOpAttendance)
	fleets.Post("/fleets/{opID:[0-9]+}/commanders", app.handleFleetCommander)
	fleets.Post("/fleets/{opID:[0-9]+}/share", app.handleFleetShareReset)
	fleets.Get("/fleets/{opID:[0-9]+}/composition", app.handleFleetComposition)
	fleets.Get("/fleets/{opID:[0-9]+}/composition/live", app.handleFleetLive)
	fleets.Get("/fleets/{opID:[0-9]+}/composition/stream", app.handleFleetStream)
	fleets.Post("/fleets/{opID:[0-9]+}/composition/try", app.handleFleetTry)
	fleets.Post("/fleets/{opID:[0-9]+}/pilot", app.handleFleetPilot)
	fleets.Post("/fleets/{opID:[0-9]+}/invite", app.handleFleetInvite)
	fleets.Post("/fleets/{opID:[0-9]+}/ready", app.handleFleetReady)
	fleets.Get("/fleets/{opID:[0-9]+}/report", app.handleFleetReport)
	fleets.Get("/fleets/{opID:[0-9]+}/report/battle/{seq:[0-9]+}/moment/{m:[0-9]+}/", app.handleFleetReportMoment)
	fleets.Post("/fleets/{opID:[0-9]+}/report/logs", app.handleFleetReportLogs)
	fleets.Post("/fleets/{opID:[0-9]+}/report/killmails", app.handleFleetReportKillmails)
	fleets.Get("/fleets/{opID:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, module.OpURL(mustFleetID(r)), http.StatusMovedPermanently)
	})
	fleets.Get("/f/{token}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, fleetSharePath(chi.URLParam(r, "token")), http.StatusMovedPermanently)
	})
	fleets.Get("/f/{token}/", app.handleFleetShare)
	fleets.Get("/f/{token}/fleet.ics", app.handleFleetICS)
	// Addresses from before Fleets, kept in stored notifications and
	// posted Discord messages.
	r.Handle("/ops/*", http.HandlerFunc(handleOldOpPath))
}

func (app *Application) mountLabelRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// Generic entity-label live regions (worker_pagewants.go): a pending
	// character/structure label anywhere polls its own fragment.
	// Name labels answer a pending label's poll from stored rows
	// only, so the public record pages can use them too.
	r.Route("/labels", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/character-fragment", app.handleCharacterLabelFragment)
		r.Get("/corporation-fragment", app.handleCorporationLabelFragment)
		r.Get("/alliance-fragment", app.handleAllianceLabelFragment)
		r.Get("/place-fragment", app.handlePlaceLabelFragment)
	})
}

func (app *Application) mountMarketAndItemRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	r.Route("/market", func(r chi.Router) {
		// Public: the market reads shared data. Anonymous visitors
		// are throttled per address and their renders read stored
		// data only (the order book is the stored sweep snapshot,
		// never a fetch); they may queue market wants only, and
		// even that the admin can switch off live (market_anon.go).
		// The personal pieces (restock, watches) stay signed-in.
		r.With(anonPages).Get("/", app.handleMarket)
		r.With(anonPages).Get("/card.png", app.handleMarketCard)
		r.With(anonPages).Get("/stream", app.handleMarketStream)
		r.With(anonPages).Get("/stream/heat", app.handleHeatStream)
		r.With(anonPages).Get("/suggest", app.handleMarketSuggest)
		r.With(anonPages).Get("/history-fragment", app.handleMarketHistoryFragment)
		r.With(anonPages).Get("/trader-fragment", app.handleMarketTraderFragment)
		r.With(anonPages).Get("/browse-fragment", app.handleMarketBrowseFragment)
		r.With(anonPages).Get("/browse-children", app.handleMarketBrowseChildren)
		r.With(anonPages).Get("/trends/", app.handleMarketTrends)
		r.With(anonPages).Get("/trends/changes-fragment", app.handleMarketTrendsChangesFragment)
		r.With(anonPages).Get("/lp/", app.handleMarketLP)
		r.With(anonPages).Get("/lp/export.csv", app.handleMarketLPExportCSV)
		r.With(anonPages).Get("/lp/export.json", app.handleMarketLPExportJSON)
		r.With(anonPages).Get("/baskets/", app.handleMarketBaskets)
		r.With(anonPages).Get("/baskets/{basketID}/", app.handleMarketBasket)
		r.With(app.requireAuth).Post("/baskets/", app.handleMarketBasketCreate)
		r.With(app.requireAuth).Post("/baskets/{basketID}/edit", app.handleMarketBasketEdit)
		r.With(app.requireAuth).Post("/baskets/{basketID}/delete", app.handleMarketBasketDelete)
		r.With(app.requireAuth).Post("/baskets/{basketID}/add", app.handleMarketBasketAddItem)
		r.With(app.requireAuth).Post("/baskets/{basketID}/qty", app.handleMarketBasketQuantities)
		r.With(app.requireAuth).Get("/baskets/{basketID}/items.json", app.handleMarketBasketItemsJSON)
		r.With(app.requireAuth).Get("/baskets/prices", app.handleMarketBasketPrices)
		r.With(app.requireAuth).Get("/baskets/suggest", app.handleMarketBasketSuggest)
		r.With(app.requireAuth).Get("/baskets/group-types", app.handleMarketBasketGroupTypes)
		r.With(app.requireAuth).Post("/baskets/api", app.handleMarketBasketCreateAPI)
		r.With(app.requireAuth).Post("/baskets/{basketID}/api-edit", app.handleMarketBasketEditAPI)
		r.With(app.requireAuth).Post("/watch", app.handleMarketWatch)
	})

	r.Route("/items", func(r chi.Router) {
		// The browser is public: market browse data is shared by
		// nature and the render depends on no session or
		// character state. Anonymous renders read stored rows
		// only (a description not stored yet is not queued).
		r.With(anonPages).Get("/", app.handleItems)
		r.With(anonPages).Get("/type/{typeID}/", app.handleItemType)
		r.With(anonPages).Get("/type/{typeID}/section/{section}", app.handleItemSectionFragment)
		r.With(anonPages).Get("/type/{typeID}/card.png", app.handleItemCard)
		r.With(anonPages).Get("/sheet/abyssal/{file}", app.handleAbyssalItemSheetJSON)
		r.With(anonPages).Get("/sheet/{file}", app.handleItemSheetJSON)
		r.With(anonPages).Get("/compare/{file}", app.handleItemCompareJSON)
		r.With(anonPages).Get("/search.json", app.handleItemSearchJSON)
		r.With(anonPages).Get("/description-fragment", app.handleItemDescriptionFragment)
		r.With(anonPages).Get("/category/{categoryID}/", app.handleItemsCategory)
		r.With(anonPages).Get("/group/{groupID}/", app.handleItemsGroup)
	})

	// Top banner global search (items + own characters + warmed
	// pilot records, all local).
	r.With(anonPages).Get("/search.json", app.handleTopbarSearch)
	// Enter in the top bar: every kind of result, with filters.
	r.With(anonPages).Get("/search/", app.handleSearchPage)
}

func (app *Application) mountCharacterAndPlaceRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	r.Route("/skills", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleSkills)
	})

	r.Route("/character", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleCharacter)
		r.Post("/clones/rename", app.handleCloneRename)
	})

	// Public pilot page: a stranger's public record (profile +
	// employment history), warmed by the worker from public ESI.
	r.Route("/pilot", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handlePilot)
		r.Get("/fragment", app.handlePilotFragment)
		// The pilot's summary card, the page's og:image (cards.go).
		r.Get("/card.png", app.handlePilotCard)
		// The large share sheet the character sheet's Share
		// button previews (cards_pilotshare.go).
		r.Get("/share.png", app.handlePilotShareCard)
		r.With(app.requireAuth).Post("/watch", app.handlePilotWatch)
	})

	// The quick look at any of them, for a page already open.
	r.With(anonPages).Get("/look/{key}", app.handleLook)

	// Public record pages (pilot, corporation, alliance, system,
	// station, structure). Every render reads stored rows only: the
	// instance's own data and the swarm data it has applied (which
	// lands in the same tables; staged entries are never read). A
	// miss renders the not-yet-known state and is queued for the
	// worker; nothing is fetched while the page renders.
	r.Route("/corporation", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleCorporationPage)
		r.Get("/fragment", app.handleCorporationFragment)
		r.Get("/card.png", app.handleCorporationCard)
	})
	r.Route("/alliance", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleAlliancePage)
		r.Get("/fragment", app.handleAllianceFragment)
		r.Get("/card.png", app.handleAllianceCard)
	})

	// Solar system & station pages: an SDE place record, the
	// destination every system/station name links to. Nothing to
	// warm, both render from the local SDE.
	r.Route("/system", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleSystemPage)
		r.Get("/card.png", app.handleSystemCard)
	})
	r.Route("/region", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleRegionPage)
		r.Get("/card.png", app.handleRegionCard)
	})
	r.Route("/station", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleStationPage)
	})
}

func (app *Application) mountIntelRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// The killboard (killboard.go): core pages in the Intel section,
	// beside the Intel module's /intel routes.
	r.With(anonPages).Get("/intel/kills/", app.handleKillboard)
	// The sovereignty tracker (intel_sov_page.go): public.
	r.With(anonPages).Get("/intel/sov/", app.handleSovTracker)
	r.With(anonPages).Get("/intel/sov/card.png", app.handleSovCard)
	r.With(anonPages).Get("/intel/sov/fight/{id}/", app.handleSovFight)
	r.With(anonPages).Get("/intel/kills/stream", app.handleKillStream)
	r.With(anonPages).Get("/intel/kills/top/", app.handleKillLeaders)
	r.With(anonPages).Get("/intel/kills/suggest", app.handleKillboardSuggest)
	r.With(anonPages).Get("/intel/kill/{id}/", app.handleKillPage)
	r.With(anonPages).Get("/intel/kill/{id}/card.png", app.handleKillCard)
	if moduleCompiledIn("heatmap") {
		// The Sector HMAP's share card (cards_heatmap.go), beside the
		// page the heatmap module routes.
		r.With(anonPages).Get("/market/heatmap/card.png", app.handleHeatmapCard)
	}
	if moduleCompiledIn("publicfits") {
		// The public fit page's card (cards_more.go), beside the
		// page the publicfits module routes.
		r.With(anonPages).Get(module.PublicFitsPath+"fit/{fitID}/card.png", app.handleFitCard)
		r.With(anonPages).Get("/fittings/share/{token}/card.png", app.handleSharedFitCard)
	}
	// Battle reports (public_battle_pages.go): built from public
	// killmails, public to everyone.
	r.With(anonPages).Get("/intel/battles/", app.handlePublicBattles)
	r.With(anonPages).Get("/intel/battles/suggest", app.handleBattleSuggest)
	r.With(anonPages).Get("/intel/battles/{id}/", app.handlePublicBattle)
	r.Get("/intel/battles/{id}/card.png", app.handlePublicBattleCard)
	// Fight analysis (battle_pages.go): the account's own, and a
	// shared one at its unlisted link.
	r.With(app.requireAuth).Get("/intel/fights/", app.handleBattles)
	r.With(app.requireAuth).Post("/intel/fights/upload", app.handleBattleUpload)
	r.With(app.requireAuth).Get("/intel/fights/queue", app.handleBattleQueue)
	r.With(app.requireAuth).Get("/intel/fight/{id}/", app.handleBattle)
	r.With(app.requireAuth).Get("/intel/fight/{id}/moment/{seq}/", app.handleBattleMoment)
	r.With(app.requireAuth).Post("/intel/fight/{id}/share", app.handleBattleShare)
	r.With(anonPages).Get("/intel/fight/s/{token}/", app.handleBattleShared)
	r.With(anonPages).Get("/intel/fight/s/{token}/card.png", app.handleBattleCard)
	r.With(anonPages).Get("/intel/fight/s/{token}/moment/{seq}/", app.handleBattleSharedMoment)
	// Links shared while this was called a battle report.
	r.With(anonPages).Get("/intel/battle/*", func(w http.ResponseWriter, r *http.Request) {
		to := url.URL{Path: "/intel/fight/" + chi.URLParam(r, "*"), RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, to.String(), http.StatusMovedPermanently)
	})
	// Scans (scans.go): the paste box, and each reading at its
	// unlisted link. Anyone may paste, throttled like the pages.
	r.With(anonPages).Get("/intel/scan/", app.handleScanForm)
	r.With(anonPages).Post("/intel/scan/", app.handleScanSubmit)
	r.With(anonPages).Get("/intel/scan/compare/", app.handleScanCompare)
	r.With(anonPages).Get("/intel/scan/{id}/", app.handleScanPage)
	r.With(anonPages).Get("/intel/scan/{id}/og.png", app.handleScanOG)
	r.With(anonPages).Post("/intel/scan/{id}/system", app.handleScanSystem)
	// Intel channels (channels.go) are an account's, the list
	// included: a visitor goes to the landing page.
	r.Group(func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/intel/channels/", app.handleChannels)
		r.Post("/intel/scan/{id}/post", app.handleScanPost)
		r.Get("/intel/feed/", app.handleIntelFeed)
		// The workbench dashboard (intel_dashboard.go) and its rows.
		r.Get("/intel/workbench/", app.handleIntelDashboard)
		r.Get("/intel/workbench/threads", app.handleIntelThreads)
		r.Post("/intel/workbench/view", app.handleWorkbenchView)
		r.Post("/intel/views", app.handleIntelViewSave)
		r.Post("/intel/views/delete", app.handleIntelViewDelete)
		r.Get("/intel/workbench/{reportID}/", app.handleWorkbench)
		r.Get("/intel/workbench/{reportID}/report", app.handleWorkbenchReport)
		r.Get("/intel/workbench/pilot/{characterID}", app.handleWorkbenchPilot)
		r.Get("/intel/feed/reports", app.handleFeedReports)
		r.Post("/intel/channels/create", app.handleChannelCreate)
		r.Get("/intel/channels/{channelID}/", app.handleChannel)
		r.Get("/intel/channels/{channelID}/reports", app.handleChannelReports)
		r.Post("/intel/channels/{channelID}/report", app.handleChannelReport)
		r.Post("/intel/channels/{channelID}/reports/{reportID}/delete", app.handleReportDelete)
		r.Post("/intel/channels/{channelID}/edit", app.handleChannelEdit)
		r.Post("/intel/channels/{channelID}/delete", app.handleChannelDelete)
		r.Post("/intel/channels/{channelID}/grants", app.handleGrantAdd)
		r.Post("/intel/channels/{channelID}/grants/remove", app.handleGrantRemove)
		r.Post("/intel/channels/pairing", app.handlePairingCodeCreate)
		r.Post("/intel/channels/tokens/{tokenID}/revoke", app.handleIntelTokenRevoke)
	})
}

func (app *Application) mountIntelAPIRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// EveSynapse Axon's API (intel_tokens.go): a posting
	// token, not a session, is the credential. The pairing
	// exchange has no credential at all, so it takes the
	// per-address anonymous throttle like the public pages.
	r.With(anonPages).Post("/api/intel/v1/pair", app.handleAPIPair)
	r.Route("/api/intel/v1", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(app.intelTokenAuth)
			r.Get("/channels", app.handleAPIChannels)
			r.Post("/channels/{channelID}/lines", app.handleAPILines)
			r.Post("/preview", app.handleAPIPreview)
			// Axon's intel windows (intel_api.go).
			r.Get("/threads", app.handleAPIThreads)
			r.Get("/feed", app.handleAPIFeed)
			r.Get("/reports/{reportID}", app.handleAPIReport)
		})
		// Fight analysis (battle_ingest.go): the game log text
		// Axon read, gzipped, checked by the game log queue
		// (battle_queue.go) before its body is read.
		r.With(app.intelTokenAuthGate(battleWireMax, app.battleAPIGate)).Post("/gamelog", app.handleAPIGameLog)
	})
}

func (app *Application) mountMapAndStructureRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// The universe map: the page shell and its stored payload
	// (universe_map.go), public like the place pages it links to.
	r.Route("/map", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleMapPage)
		r.Get("/card.png", app.handleMapCard)
		r.Get("/universe.json", app.handleUniverseJSON)
		r.Get("/layers.json", app.handleMapLayersJSON)
		r.Get("/territory/geometry.json", app.territoryHandler("geometry"))
		r.Get("/territory/holders.json", app.territoryHandler("holders"))
		r.Get("/scans.json", app.handleMapScans)
		r.Get("/system.json", app.handleMapSystem)
		r.Get("/solar.json", app.handleMapSolar)
		r.Get("/intel.json", app.handleMapIntel)
		r.Get("/mine.json", app.handleMapMine)
		r.Get("/jump.json", app.handleMapJump)
		// The live kills layer's first picture (map_kills.go).
		r.Get("/kills.json", app.handleMapKills)
		// A planned route to the game's autopilot (map_route.go);
		// it answers JSON, signed-in or not.
		r.Post("/route", app.handleMapRoute)
	})

	// Player structure page: what this instance knows about one
	// Upwell structure (resolved name, owning corporation, system,
	// type), filled in by the background structure resolution.
	r.Route("/structure", func(r chi.Router) {
		r.Use(anonPages)
		r.Get("/", app.handleStructurePage)
		r.Get("/fragment", app.handleStructureFragment)
	})
}

func (app *Application) mountCharacterManagementRoutes(r chi.Router) {
	r.Route("/characters", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleCharacters)
		r.Get("/switch", app.handleCharacterSwitch)
		r.Post("/tags", app.handleCharacterTags)
		r.Post("/unlink", app.handleCharacterUnlink)
	})
}

func (app *Application) mountCrawlerAndLegacyRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// Crawlers and anonymous readers receive public data.
	// Crawlers carry no cookie; anonymous readers get stored
	// rows only, never per-user data.
	r.Get("/robots.txt", app.handleRobots)
	r.Get("/sitemap.xml", app.handleSitemap)

	r.Route("/ships", func(r chi.Router) {
		r.With(anonPages).Get("/{typeID}/", app.handleShipRedirect)
	})

	r.Route("/killmails", func(r chi.Router) {
		r.Use(app.requireAuth)
		r.Get("/", app.handleKillmails)
	})
}

func (app *Application) mountIndustryRoutes(r chi.Router, anonPages func(http.Handler) http.Handler) {
	// Public structure lookups and signed-in industry tools.
	r.Route("/industry", func(r chi.Router) {
		r.With(app.requireAuth).Get("/", app.handleIndustry)
		r.With(app.requireAuth).Get("/jobs/", app.handleIndustryJobs)
		r.With(app.requireAuth).Get("/mining/", app.handleIndustryMining)
		r.With(app.requireAuth).Post("/pin/", app.handleBlueprintPin)
		r.With(anonPages).Get("/structures/", app.handleIndustryStructures)
		r.With(app.requireAuth).Post("/structures/", app.handleIndustryStructureSave)
		r.With(app.requireAuth).Post("/structures/delete", app.handleIndustryStructureDelete)
	})
}

func (app *Application) mountSyncRoutes(r chi.Router) {
	r.Route("/sync", func(r chi.Router) {
		// The banner indicator's poll runs on every signed-in
		// page (app.js), so it is gated on login only; the handler
		// reads nothing but the caller's own pending wants.
		r.With(app.requireAuth).Get("/page-status", app.handlePageSyncStatus)
		r.Group(func(r chi.Router) {
			r.Use(app.requireAdmin)
			// The page itself moved to /admin/sync/; the old
			// address redirects there with its query intact.
			// The two actions keep answering here as well, so
			// a form on a page rendered before the move still
			// works; they bounce to the new page either way.
			r.Get("/", app.handleSyncMoved)
			r.Post("/warm", app.handleSyncWarm)
			r.Post("/sde", app.handleSyncSDE)
		})
	})
}
