package app

import (
	"context"
	"slices"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
	"evesynapse/internal/standing"
)

// pageSyncSpec names the snapshot kinds that back one signed-in page
// and how old the freshest of them may be before the subnav dot dims.
type pageSyncSpec struct {
	kinds   []string
	okUnder time.Duration
	corp    bool
}

func pageSyncSpecFor(section, page string) (pageSyncSpec, bool) {
	if section == "corporation" {
		switch page {
		case "corporations.html":
			return pageSyncSpec{
				kinds: []string{
					esi.SnapCorpWallets, esi.SnapCorpOrders, esi.SnapCorpMembers,
					esi.SnapCorpContracts, esi.SnapCorpKillmails,
				},
				okUnder: 30 * time.Minute,
				corp:    true,
			}, true
		case "corp_members.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpMembers, esi.SnapCorpMemberTracking}, okUnder: 90 * time.Minute, corp: true}, true
		case "killmails.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpKillmails}, okUnder: 30 * time.Minute, corp: true}, true
		case "corp_wallets.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpWallets}, okUnder: 20 * time.Minute, corp: true}, true
		case "corp_orders.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpOrders}, okUnder: 30 * time.Minute, corp: true}, true
		case "corp_contracts.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpContracts}, okUnder: 30 * time.Minute, corp: true}, true
		case "corp_assets.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpAssets}, okUnder: 90 * time.Minute, corp: true}, true
		case "corp_structures.html":
			return pageSyncSpec{kinds: []string{esi.SnapCorpStructures}, okUnder: 90 * time.Minute, corp: true}, true
		}
		return pageSyncSpec{}, false
	}

	switch page {
	case "assets.html":
		return pageSyncSpec{kinds: []string{esi.SnapAssets}, okUnder: 90 * time.Minute}, true
	case "wallet.html":
		return pageSyncSpec{kinds: []string{esi.SnapWallet, esi.SnapWalletJournal, esi.SnapWalletTxns}, okUnder: 15 * time.Minute}, true
	case "orders.html":
		return pageSyncSpec{kinds: []string{esi.SnapOrders}, okUnder: 25 * time.Minute}, true
	case "contracts.html":
		return pageSyncSpec{kinds: []string{esi.SnapContracts}, okUnder: 45 * time.Minute}, true
	case "profit.html", "profit_blueprint.html":
		return pageSyncSpec{kinds: []string{esi.SnapWalletTxns, esi.SnapIndustryJobs, esi.SnapContracts}, okUnder: 90 * time.Minute}, true
	case "killmails.html":
		return pageSyncSpec{kinds: []string{esi.SnapKillmails}, okUnder: 15 * time.Minute}, true
	case "mail.html":
		return pageSyncSpec{kinds: []string{esi.SnapMail}, okUnder: 15 * time.Minute}, true
	case "calendar.html":
		return pageSyncSpec{kinds: []string{esi.SnapCalendar}, okUnder: 15 * time.Minute}, true
	case "contacts.html":
		return pageSyncSpec{kinds: []string{esi.SnapContacts}, okUnder: 15 * time.Minute}, true
	case "skillplans.html":
		return pageSyncSpec{kinds: []string{esi.SnapSkills, esi.SnapSkillqueue}, okUnder: 15 * time.Minute}, true
	case "industry.html":
		return pageSyncSpec{kinds: []string{esi.SnapBlueprints}, okUnder: 90 * time.Minute}, true
	case "industry_jobs.html":
		return pageSyncSpec{kinds: []string{esi.SnapIndustryJobs}, okUnder: 15 * time.Minute}, true
	case "industry_mining.html":
		return pageSyncSpec{kinds: []string{esi.SnapMining}, okUnder: 20 * time.Minute}, true
	case "planets.html":
		return pageSyncSpec{kinds: []string{esi.SnapPlanets}, okUnder: 25 * time.Minute}, true
	}
	return pageSyncSpec{}, false
}

// subTabSyncMeta computes the subnav's "Last synced <age>" telemetry
// for signed-in character, industry and corporation pages from the
// lightweight snapshot metadata rows (no payloads read).
func (app *Application) subTabSyncMeta(ctx context.Context, shell *module.ShellData, page string, userID int64) *module.SubTabMeta {
	if !shell.LoggedIn || len(shell.SectionTabs) == 0 {
		return nil
	}
	spec, ok := pageSyncSpecFor(shell.Section, page)
	if !ok {
		return nil
	}

	var charIDs []int64
	addChar := func(id int64) {
		if id > 0 && !slices.Contains(charIDs, id) {
			charIDs = append(charIDs, id)
		}
	}
	addChar(shell.NavCharacter)
	if spec.corp && userID > 0 && shell.NavOwner.Kind == standing.OwnerCorporation && shell.NavOwner.ID > 0 {
		if rows, err := app.queries.ListCharacterCorporationsByUser(ctx, userID); err == nil {
			for _, r := range rows {
				if r.CorporationID == shell.NavOwner.ID {
					addChar(r.CharacterID)
				}
			}
		}
	} else if len(charIDs) == 0 {
		addChar(app.SessionCharacterID(ctx))
	}
	if len(charIDs) == 0 {
		return nil
	}

	var latest time.Time
	for _, cid := range charIDs {
		metas, err := app.queries.ListSnapshotMetaByCharacter(ctx, cid)
		if err != nil {
			continue
		}
		for _, m := range metas {
			if slices.Contains(spec.kinds, m.Kind) && m.FetchedAt.After(latest) {
				latest = m.FetchedAt
			}
		}
		// For personal pages (one character) or once a corp reader matched, stop.
		if !spec.corp {
			break
		}
	}
	if latest.IsZero() {
		return nil
	}
	now := time.Now()
	return &module.SubTabMeta{
		Dot:  now.Sub(latest) <= spec.okUnder,
		Text: "Last synced ",
		At:   latest,
		Age:  ageText(now, latest),
	}
}
