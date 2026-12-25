package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

const (
	abyssalMarketPerPage = 40
	abyssalMarketMaxPage = 100
)

type abyssalMarketSortOpt struct {
	Value    string
	Label    string
	Selected bool
}

type abyssalMarketScoreOpt struct {
	Value    string
	Label    string
	Selected bool
}

type abyssalMarketTab struct {
	Value  string
	Label  string
	Href   string
	Active bool
}

type abyssalMarketRow struct {
	ItemID       int64
	TypeID       int64
	Name         string
	SourceName   string
	MutatorName  string
	FamilyLabel  string
	ItemHref     string
	PickHref     string
	Picked       bool
	ScoreText    string
	HasScore     bool
	ScoreTier    string
	EstText      string
	HasEst       bool
	Listed       bool
	ContractHref string
	AskText      string
	AskKind      string
	Price        string // what a buyer pays: the ask, or the whole bundle's
	PriceNote    string
	DealText     string
	DealGood     bool
	DealBad      bool
	LastSeen     string
	Rolls        itemsheet.RollsView
}

type similarListedItem struct {
	ItemID       int64
	TypeID       int64
	Name         string
	SourceName   string
	ScoreText    string
	HasScore     bool
	AskText      string
	EstText      string
	ItemHref     string
	ContractHref string
}

type abyssalMarketInsp struct {
	ItemID          int64
	TypeID          int64
	Name            string
	ItemHref        string
	Panel           *abyssalPanel
	Listed          bool
	ContractHref    string
	AskText         string
	BundleTotalText string
	EstAgeNote      string
	SimilarHref     string
	SimilarListed   []similarListedItem
}

type abyssalMarketChip struct {
	Label      string
	RemoveHref string
}

type abyssalMarketDerivedOpt struct {
	Key      string
	Label    string
	Selected bool
}

// abyssalViewList is the table's name in the address; the cards, which
// the page opens with, have none.
const abyssalViewList = "list"

type abyssalMarketView struct {
	List           bool   // the results as a table
	ViewHref       string // the same results the other way
	Family         string
	ModuleSize     string
	MetaGroup      string
	MetaLevel      int
	SourceQ        string
	ScoreMin       string
	EstMin         string
	EstMax         string
	DerivedKey     string
	DerivedMin     string
	DerivedOpts    []abyssalMarketDerivedOpt
	DerivedMapJSON string
	ListedMode     string
	ExcludeMulti   bool
	Sort           string
	Families       []familyOption
	Sizes          []string
	MetaGroups     []metaGroupOption
	MetaLevels     []int
	SourceMods     []string
	RollSliders    []rollSlider
	RollCatalogURL string
	SlidersOpen    bool
	ActiveChips    []abyssalMarketChip
	Sorts          []abyssalMarketSortOpt
	ScoreOpts      []abyssalMarketScoreOpt
	StatusTabs     []abyssalMarketTab
	Total          int64
	TotalLabel     string
	Rows           []abyssalMarketRow
	Pager          *module.PageNav
	Depth          int
	CloseHref      string
	Insp           *abyssalMarketInsp
	ContractsHref  string
	HasRollBands   bool
	ClearHref      string
}

func (app *mod) handleAbyssalMarketplace(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.AbyssalMarket = app.buildAbyssalMarketView(ctx, r, r.URL.Query(), time.Now().UTC())
	app.deps.Render(ctx, w, http.StatusOK, "abyssal_marketplace.html", data)
}

type abyssalMarketQuery struct {
	page       int
	itemTypeID int64
	scoreMin   float64
	estMin     float64
	estMax     float64
	derivedMin float64
	rollMin    map[int64]float64
	rollMax    map[int64]float64
	pickID     int64
}

func parseAbyssalMarketQuery(q url.Values) (*abyssalMarketView, abyssalMarketQuery) {
	v := &abyssalMarketView{
		Family:     strings.TrimSpace(q.Get("family")),
		ModuleSize: strings.TrimSpace(q.Get("module_size")),
		MetaGroup:  validAbyssalMetaGroup(strings.TrimSpace(q.Get("meta_group"))),
		MetaLevel:  -1,
		SourceQ:    strings.TrimSpace(q.Get("source_q")),
		ScoreMin:   strings.TrimSpace(q.Get("score_min")),
		EstMin:     strings.TrimSpace(q.Get("est_min")),
		EstMax:     strings.TrimSpace(q.Get("est_max")),
		ListedMode: "listed",
		Sort:       "newest",
		Depth:      1,
		ClearHref:  buildAbyssalMarketHref(nil, nil),
		ViewHref:   buildAbyssalMarketHref(q, map[string]string{"view": abyssalViewList}),
	}
	if q.Get("view") == abyssalViewList {
		v.List = true
		v.ClearHref = buildAbyssalMarketHref(nil, map[string]string{"view": abyssalViewList})
		v.ViewHref = buildAbyssalMarketHref(q, map[string]string{"view": ""})
	}
	if ml := intOr(q, "meta_level", -1); ml >= 0 && ml <= 30 {
		v.MetaLevel = int(ml)
	}
	if v.SourceQ != "" && v.ModuleSize == "" {
		if sz := detectModuleSize(v.SourceQ); sz != "" {
			v.ModuleSize = sz
		}
	}
	switch q.Get("status") {
	case "all", "listed", "unlisted":
		v.ListedMode = q.Get("status")
	}
	if bm := q.Get("exclude_multi"); bm == "1" || bm == "true" || bm == "on" {
		v.ExcludeMulti = true
	}
	v.DerivedKey = validAbyssalDerivedKey(strings.TrimSpace(q.Get("derived_key")))
	v.DerivedMin = strings.TrimSpace(q.Get("derived_min"))
	derivedMin := -1.0
	if v.DerivedKey == "" {
		v.DerivedMin = ""
	} else if v.DerivedMin != "" {
		if dv, err := strconv.ParseFloat(v.DerivedMin, 64); err == nil && dv >= 0 && !math.IsNaN(dv) && !math.IsInf(dv, 0) {
			derivedMin = dv
		} else {
			v.DerivedMin = ""
		}
	}
	switch q.Get("sort") {
	case "score", "est_desc", "price_asc", "deal", "derived_desc", "newest":
		v.Sort = q.Get("sort")
	}
	page := 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		page = min(p, abyssalMarketMaxPage)
	}
	scoreMin := -1.0
	if sc := intOr(q, "score_min", -1); sc >= 0 && sc <= 100 {
		scoreMin = float64(sc) / 100
	}
	rollMin, rollMax := parseRollBands(q)
	return v, abyssalMarketQuery{
		page:       page,
		itemTypeID: intOr(q, "item_type", 0),
		scoreMin:   scoreMin,
		estMin:     iskBand(q, "est_min"),
		estMax:     iskBand(q, "est_max"),
		derivedMin: derivedMin,
		rollMin:    rollMin,
		rollMax:    rollMax,
		pickID:     intOr(q, "pick", 0),
	}
}

func buildAbyssalMarketHref(q url.Values, overrides map[string]string) string {
	cp := url.Values{}
	for k, vals := range q {
		for _, val := range vals {
			cp.Add(k, val)
		}
	}
	for k, val := range overrides {
		if val == "" {
			cp.Del(k)
		} else {
			cp.Set(k, val)
		}
	}
	enc := cp.Encode()
	if enc == "" {
		return "/market/abyssal/"
	}
	return "/market/abyssal/?" + enc
}

func applyAbyssalMarketOptions(v *abyssalMarketView, rc abyssalRollControls, pq *abyssalMarketQuery) {
	v.Family = rc.CategorySlug
	v.Families = rc.Families
	v.Sizes = rc.Sizes
	v.MetaGroups = rc.MetaGroups
	v.MetaLevels = rc.MetaLevels
	v.SourceMods = rc.SourceMods
	v.RollSliders = rc.RollSliders
	v.RollCatalogURL = rc.RollCatalogURL
	v.HasRollBands = len(pq.rollMin) > 0 || len(pq.rollMax) > 0
	v.SlidersOpen = v.HasRollBands || (v.Family != "" && (len(v.Sizes) == 0 || v.ModuleSize != "" || v.SourceQ != ""))

	derivedScope := rc.CategorySlug
	if derivedScope == "" {
		derivedScope = rc.FilterFamily
	}
	hasCategoryScope := derivedScope != "" || pq.itemTypeID > 0
	if !hasCategoryScope {
		v.DerivedKey = ""
		v.DerivedMin = ""
		pq.derivedMin = -1.0
	} else {
		opts := abyssalDerivedOptsForFamily(derivedScope)
		keyAllowed := false
		for _, opt := range opts {
			if opt.key == v.DerivedKey {
				keyAllowed = true
			}
			v.DerivedOpts = append(v.DerivedOpts, abyssalMarketDerivedOpt{
				Key:      opt.key,
				Label:    opt.label,
				Selected: v.DerivedKey == opt.key,
			})
		}
		if v.DerivedKey != "" && !keyAllowed {
			v.DerivedKey = ""
			v.DerivedMin = ""
			pq.derivedMin = -1.0
		}
	}
	if v.Sort == "derived_desc" && v.DerivedKey == "" {
		v.Sort = "newest"
	}
	v.DerivedMapJSON = abyssalDerivedMapJSON()
	for _, sc := range []struct{ val, label string }{
		{"newest", "Newest first"},
		{"score", "Roll score"},
		{"est_desc", "Highest estimate"},
		{"price_asc", "Lowest ask price"},
		{"deal", "Best deal vs estimate"},
		{"derived_desc", "Derived efficiency"},
	} {
		v.Sorts = append(v.Sorts, abyssalMarketSortOpt{Value: sc.val, Label: sc.label, Selected: v.Sort == sc.val})
	}
	for _, sc := range []struct{ val, label string }{
		{"", "Any score"},
		{"50", "50+ / 100"},
		{"60", "60+ / 100"},
		{"70", "70+ / 100"},
		{"80", "80+ / 100"},
		{"90", "90+ / 100"},
	} {
		v.ScoreOpts = append(v.ScoreOpts, abyssalMarketScoreOpt{Value: sc.val, Label: sc.label, Selected: v.ScoreMin == sc.val})
	}
}

func populateAbyssalMarketNav(v *abyssalMarketView, rc abyssalRollControls, q url.Values, pq abyssalMarketQuery) {
	for _, st := range []struct{ val, label string }{
		{"listed", "Active"},
		{"all", "All"},
		{"unlisted", "Off-market"},
	} {
		val := st.val
		if val == "listed" {
			val = ""
		}
		v.StatusTabs = append(v.StatusTabs, abyssalMarketTab{
			Value:  st.val,
			Label:  st.label,
			Href:   buildAbyssalMarketHref(q, map[string]string{"status": val, "page": "", "pick": ""}),
			Active: v.ListedMode == st.val,
		})
	}

	// Removable active filter chips.
	if v.Family != "" {
		famLbl := rc.CategoryLabel
		if famLbl == "" {
			famLbl = abyssalFamilyLabel(v.Family)
		}
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Category: " + famLbl,
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"family": "", "module_size": "", "source_q": "", "page": "", "pick": ""}),
		})
	}
	if v.ModuleSize != "" {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Size: " + v.ModuleSize,
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"module_size": "", "page": "", "pick": ""}),
		})
	}
	if v.MetaGroup != "" {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Meta: " + abyssalMetaGroupLabel(v.MetaGroup),
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"meta_group": "", "source_q": "", "page": "", "pick": ""}),
		})
	}
	if v.MetaLevel >= 0 {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      fmt.Sprintf("Meta level: %d", v.MetaLevel),
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"meta_level": "", "source_q": "", "page": "", "pick": ""}),
		})
	}
	if v.SourceQ != "" {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Base: " + v.SourceQ,
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"source_q": "", "page": "", "pick": ""}),
		})
	}
	if v.ExcludeMulti {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Exclude multi-item",
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"exclude_multi": "", "page": "", "pick": ""}),
		})
	}
	if v.ScoreMin != "" {
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      "Score: " + v.ScoreMin + "+",
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"score_min": "", "page": "", "pick": ""}),
		})
	}
	if v.EstMin != "" || v.EstMax != "" {
		lbl := "Estimate: "
		switch {
		case v.EstMin != "" && v.EstMax != "":
			lbl += v.EstMin + " to " + v.EstMax
		case v.EstMin != "":
			lbl += ">= " + v.EstMin
		default:
			lbl += "<= " + v.EstMax
		}
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      lbl,
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"est_min": "", "est_max": "", "page": "", "pick": ""}),
		})
	}
	if v.DerivedKey != "" {
		lbl := "Derived: " + abyssalDerivedKeyLabel(v.DerivedKey)
		if v.DerivedMin != "" {
			lbl += " >= " + v.DerivedMin
		}
		v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
			Label:      lbl,
			RemoveHref: buildAbyssalMarketHref(q, map[string]string{"derived_key": "", "derived_min": "", "page": "", "pick": ""}),
		})
	}
	if v.HasRollBands {
		idSet := map[int64]bool{}
		for id := range pq.rollMin {
			idSet[id] = true
		}
		for id := range pq.rollMax {
			idSet[id] = true
		}
		ids := make([]int64, 0, len(idSet))
		for id := range idSet {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			name := rc.RollAttrNames[id]
			if name == "" {
				name = fmt.Sprintf("Attr #%d", id)
			}
			mn, hasMin := pq.rollMin[id]
			mx, hasMax := pq.rollMax[id]
			band := ""
			switch {
			case hasMin && hasMax:
				band = fmt.Sprintf("%d%%-%d%%", int(math.Round(mn*100)), int(math.Round(mx*100)))
			case hasMin:
				band = fmt.Sprintf(">= %d%%", int(math.Round(mn*100)))
			case hasMax:
				band = fmt.Sprintf("<= %d%%", int(math.Round(mx*100)))
			}
			v.ActiveChips = append(v.ActiveChips, abyssalMarketChip{
				Label: fmt.Sprintf("Roll: %s %s", name, band),
				RemoveHref: buildAbyssalMarketHref(q, map[string]string{
					fmt.Sprintf("rollmin_%d", id): "",
					fmt.Sprintf("rollmax_%d", id): "",
					"page":                        "",
					"pick":                        "",
				}),
			})
		}
	}

	// Cross-link to Contract Search preserving active abyssal filters.
	csq := url.Values{}
	if v.Family != "" {
		csq.Set("family", v.Family)
	}
	if v.ModuleSize != "" {
		csq.Set("module_size", v.ModuleSize)
	}
	if v.MetaGroup != "" {
		csq.Set("meta_group", v.MetaGroup)
	}
	if v.MetaLevel >= 0 {
		csq.Set("meta_level", strconv.Itoa(v.MetaLevel))
	}
	if pq.itemTypeID > 0 {
		csq.Set("item_type", strconv.FormatInt(pq.itemTypeID, 10))
	}
	if v.SourceQ != "" {
		csq.Set("source_q", v.SourceQ)
	}
	if v.ScoreMin != "" {
		csq.Set("score_min", v.ScoreMin)
	}
	if v.EstMin != "" {
		csq.Set("est_min", v.EstMin)
	}
	if v.EstMax != "" {
		csq.Set("est_max", v.EstMax)
	}
	for k, vals := range q {
		if (strings.HasPrefix(k, "rollmin_") || strings.HasPrefix(k, "rollmax_")) && len(vals) > 0 {
			csq.Set(k, vals[0])
		}
	}
	v.ContractsHref = "/contracts/search/"
	if enc := csq.Encode(); enc != "" {
		v.ContractsHref += "?" + enc
	}
}

func (app *mod) queryAbyssalMarketplace(ctx context.Context, v *abyssalMarketView, rc abyssalRollControls, pq abyssalMarketQuery, now time.Time) ([]db.SearchAbyssalMarketplaceRow, int, int) {
	rollBands := (searchFilters{AbRollMin: pq.rollMin, AbRollMax: pq.rollMax}).rollBandsJSON()
	effectiveSource := searchFilters{
		AbFamily:       v.Family,
		AbSize:         v.ModuleSize,
		AbSourceQ:      v.SourceQ,
		AbTypeIDs:      rc.FilterTypeIDs,
		AbUseSizeAsSrc: rc.UseSizeAsSrc,
	}.effectiveSourceQ()
	abTypeIDs := rc.FilterTypeIDs
	if abTypeIDs == nil {
		abTypeIDs = []int64{}
	}
	abSourceTypeIDs := rc.FilterSourceTypeIDs
	if abSourceTypeIDs == nil {
		abSourceTypeIDs = []int64{}
	}

	// The bundle lateral runs only when exclude-multi is on; the
	// plain count answers listed/off-market with EXISTS.
	var total int64
	var err error
	if v.ExcludeMulti {
		total, err = app.queries.CountAbyssalMarketplaceExcludeMulti(ctx, db.CountAbyssalMarketplaceExcludeMultiParams{
			AbFamily:        rc.FilterFamily,
			AbTypeIds:       abTypeIDs,
			AbSourceTypeIds: abSourceTypeIDs,
			ItemTypeID:      pq.itemTypeID,
			SourceQ:         effectiveSource,
			ScoreMin:        pq.scoreMin,
			EstMin:          pq.estMin,
			EstMax:          pq.estMax,
			ListedMode:      v.ListedMode,
			ExcludeMulti:    true,
			NowAt:           now,
			RollBands:       rollBands,
			DerivedKey:      v.DerivedKey,
			DerivedMin:      pq.derivedMin,
		})
	} else {
		total, err = app.countAbyssalMarket(ctx, db.CountAbyssalMarketplaceParams{
			AbFamily:        rc.FilterFamily,
			AbTypeIds:       abTypeIDs,
			AbSourceTypeIds: abSourceTypeIDs,
			ItemTypeID:      pq.itemTypeID,
			SourceQ:         effectiveSource,
			ScoreMin:        pq.scoreMin,
			EstMin:          pq.estMin,
			EstMax:          pq.estMax,
			ListedMode:      v.ListedMode,
			NowAt:           now,
			RollBands:       rollBands,
			DerivedKey:      v.DerivedKey,
			DerivedMin:      pq.derivedMin,
		})
	}
	if err != nil {
		logging.Errorf("abyssal market count: %v", err)
	}
	v.Total = total
	v.TotalLabel = esi.FormatInt(total)

	pages := int((total + abyssalMarketPerPage - 1) / abyssalMarketPerPage)
	if pages > abyssalMarketMaxPage {
		pages = abyssalMarketMaxPage
	}
	page := pq.page
	if pages > 0 && page > pages {
		page = pages
	}

	rows, err := app.queries.SearchAbyssalMarketplace(ctx, db.SearchAbyssalMarketplaceParams{
		NowAt:           now,
		AbFamily:        rc.FilterFamily,
		AbTypeIds:       abTypeIDs,
		AbSourceTypeIds: abSourceTypeIDs,
		ItemTypeID:      pq.itemTypeID,
		SourceQ:         effectiveSource,
		ScoreMin:        pq.scoreMin,
		EstMin:          pq.estMin,
		EstMax:          pq.estMax,
		ListedMode:      v.ListedMode,
		ExcludeMulti:    v.ExcludeMulti,
		RollBands:       rollBands,
		DerivedKey:      v.DerivedKey,
		DerivedMin:      pq.derivedMin,
		SortBy:          v.Sort,
		PageLimit:       abyssalMarketPerPage,
		PageOffset:      int32((page - 1) * abyssalMarketPerPage),
	})
	if err != nil {
		logging.Errorf("abyssal market search: %v", err)
	}
	return rows, page, pages
}

func (app *mod) shapeAbyssalMarketRows(ctx context.Context, rows []db.SearchAbyssalMarketplaceRow, q url.Values, pickID int64) []abyssalMarketRow {
	abItems := make([]db.AbyssalItem, 0, len(rows))
	for _, r := range rows {
		abItems = append(abItems, db.AbyssalItem{
			ItemID:        r.ItemID,
			TypeID:        r.TypeID,
			SourceTypeID:  r.SourceTypeID,
			MutatorTypeID: r.MutatorTypeID,
			Family:        r.Family,
			Score:         r.Score,
			Attributes:    r.Attributes,
			Percentiles:   r.Percentiles,
			DerivedStats:  r.DerivedStats,
		})
	}
	rolledByID := itemsheet.LoadRolled(ctx, app.queries, abItems, nil)

	out := make([]abyssalMarketRow, 0, len(rows))
	for _, r := range rows {
		name := r.ItemName
		if name == "" {
			name = app.deps.TypeNameOrID(ctx, r.TypeID)
		}
		row := abyssalMarketRow{
			ItemID:      r.ItemID,
			TypeID:      r.TypeID,
			Name:        name,
			SourceName:  r.SourceName,
			MutatorName: r.MutatorName,
			FamilyLabel: abyssalFamilyLabel(r.Family),
			ItemHref:    fmt.Sprintf("/items/abyssal/%d/", r.ItemID),
			PickHref:    buildAbyssalMarketHref(q, map[string]string{"pick": strconv.FormatInt(r.ItemID, 10)}),
			Picked:      pickID > 0 && r.ItemID == pickID,
			LastSeen:    app.deps.AgeText(r.LastSeenAt),
		}
		if r.Score.Valid {
			row.HasScore = true
			row.ScoreText = itemsheet.ScoreText(r.Score.Float64)
			pct := int(math.Round(r.Score.Float64 * 100))
			switch {
			case pct >= 80:
				row.ScoreTier = "high"
			case pct >= 55:
				row.ScoreTier = "mid"
			default:
				row.ScoreTier = "low"
			}
		}
		if r.EstValue.Valid && r.EstValue.Float64 > 0 {
			row.HasEst = true
			row.EstText = humanize.ISKCompact(r.EstValue.Float64) + " ISK"
		}
		if r.OpenContractID > 0 {
			row.Listed = true
			row.ContractHref = fmt.Sprintf("/contracts/search/%d/", r.OpenContractID)
			switch {
			case r.OpenBundle:
				// Market status leads with this line item's own price,
				// with the bundle's total ask under it.
				if r.EstValue.Valid && r.EstValue.Float64 > 0 {
					row.AskText = humanize.ISKCompact(r.EstValue.Float64) + " ISK"
				}
				row.AskKind, row.PriceNote = "Bundle Total:", "Bundle"
				if r.OpenPrice > 0 {
					row.Price = humanize.ISKCompact(r.OpenPrice) + " ISK"
					row.AskKind += " " + row.Price
					row.PriceNote = "Bundle total"
				}
				extra := ""
				if r.OpenBarterUnpriced {
					extra = " · plus barter items"
				} else if r.OpenBarter {
					extra = " · incl. barter items"
				}
				if r.OpenType == "auction" {
					extra += " · auction"
				}
				row.AskKind += extra
				row.PriceNote += extra
			case r.OpenBarterUnpriced:
				row.AskKind = "Barter"
			default:
				if r.OpenPrice > 0 {
					row.AskText = humanize.ISKCompact(r.OpenPrice) + " ISK"
				}
				if r.OpenType == "auction" {
					row.AskKind = "Auction"
				} else if r.OpenBarter {
					row.AskKind = "incl. barter items"
				}
				if r.EstValue.Valid && r.EstValue.Float64 > 0 && r.OpenPrice > 0 {
					diff := (r.OpenPrice - r.EstValue.Float64) / r.EstValue.Float64 * 100
					row.DealText = fmt.Sprintf("%+.0f%% vs est.", diff)
					row.DealGood = diff <= -5
					row.DealBad = diff >= 5
				}
			}
			if !r.OpenBundle {
				row.Price, row.PriceNote = row.AskText, row.AskKind
			}
		}
		if rolled := rolledByID[r.ItemID]; rolled != nil {
			row.Rolls = rolled.Compact()
		}
		out = append(out, row)
	}
	return out
}

func buildAbyssalMarketPager(q url.Values, page, pages, total int) *module.PageNav {
	return module.BuildPageNav(page, pages, total, "abm", func(p int) string {
		return buildAbyssalMarketHref(q, map[string]string{"page": module.PageParam(p), "pick": ""})
	})
}

func (app *mod) buildAbyssalMarketView(ctx context.Context, r *http.Request, q url.Values, now time.Time) *abyssalMarketView {
	v, pq := parseAbyssalMarketQuery(q)
	rc := app.buildAbyssalRollControls(ctx, v.Family, v.ModuleSize, v.MetaGroup, v.MetaLevel, pq.rollMin, pq.rollMax)
	applyAbyssalMarketOptions(v, rc, &pq)
	populateAbyssalMarketNav(v, rc, q, pq)

	rows, page, pages := app.queryAbyssalMarketplace(ctx, v, rc, pq, now)
	v.CloseHref = buildAbyssalMarketHref(q, map[string]string{"pick": ""})
	v.Rows = app.shapeAbyssalMarketRows(ctx, rows, q, pq.pickID)
	v.Pager = buildAbyssalMarketPager(q, page, pages, int(v.Total))

	if pq.pickID > 0 {
		if ab, err := app.queries.GetAbyssalItem(ctx, pq.pickID); err == nil {
			v.Depth = 2
			v.Insp = app.buildAbyssalMarketInsp(ctx, r, ab, now)
		}
	}
	return v
}

// buildAbyssalMarketInsp builds the inspector pane for one item:
// the valuation panel, its live listing or similar listed rolls.
// Shared by the full page (?pick=) and the fragment endpoint, so a
// pick never needs the list rebuilt around it.
func (app *mod) buildAbyssalMarketInsp(ctx context.Context, r *http.Request, ab db.AbyssalItem, now time.Time) *abyssalMarketInsp {
	app.deps.RequestAbyssalRescore(ctx, r, ab)
	name := app.deps.TypeNameOrID(ctx, ab.TypeID)
	insp := &abyssalMarketInsp{
		ItemID:      ab.ItemID,
		TypeID:      ab.TypeID,
		Name:        name,
		ItemHref:    fmt.Sprintf("/items/abyssal/%d/", ab.ItemID),
		Panel:       app.abyssalPanel(ctx, ab),
		SimilarHref: "/contracts/search/?q_item=" + url.QueryEscape(name),
	}
	if ab.Family != "" || ab.TypeID > 0 {
		sq := url.Values{}
		if ab.TypeID > 0 {
			sq.Set("item_type", strconv.FormatInt(ab.TypeID, 10))
		}
		if ab.Family != "" {
			sq.Set("family", ab.Family)
		}
		insp.SimilarHref = "/contracts/search/?" + sq.Encode()
	}
	if ab.ScoredAt.Valid && now.Sub(ab.ScoredAt.Time) >= 3*time.Hour {
		note := "Estimated " + app.deps.AgeText(ab.ScoredAt.Time)
		if ab.RescoreRequestedAt.Valid {
			note += " (refresh queued)"
		}
		insp.EstAgeNote = note
	}
	if listings, err := app.queries.ListAbyssalItemListings(ctx, ab.ItemID); err == nil {
		for _, l := range listings {
			if !l.DepartedAt.Valid && l.Stored {
				insp.Listed = true
				insp.ContractHref = fmt.Sprintf("/contracts/search/%d/", l.ContractID)
				if l.Price > 0 {
					if l.IsBundle {
						insp.BundleTotalText = esi.FormatISK(l.Price) + " ISK"
					} else {
						insp.AskText = esi.FormatISK(l.Price) + " ISK"
					}
				}
				break
			}
		}
	}
	if !insp.Listed {
		insp.SimilarListed = app.loadSimilarListedAbyssal(ctx, ab, now)
	}
	return insp
}

// handleAbyssalMarketInspector answers a row pick: the inspector
// pane alone, rendered without the base layout or the results
// list. The list page's query rides along so the pane's close
// link returns to the same filtered view.
func (app *mod) handleAbyssalMarketInspector(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "itemID"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ab, err := app.queries.GetAbyssalItem(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	closeQ := url.Values{}
	for k, vals := range r.URL.Query() {
		if k == "pick" {
			continue
		}
		for _, val := range vals {
			closeQ.Add(k, val)
		}
	}
	closeHref := "/market/abyssal/"
	if enc := closeQ.Encode(); enc != "" {
		closeHref += "?" + enc
	}
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.AbyssalMarket = &abyssalMarketView{
		Depth:     2,
		CloseHref: closeHref,
		Insp:      app.buildAbyssalMarketInsp(ctx, r, ab, time.Now().UTC()),
	}
	app.deps.RenderFragmentStatus(w, http.StatusOK, "abyssal_marketplace.html", "abyssalinsp", data)
}

// loadSimilarListedAbyssal returns up to 5 currently-open public
// contracts holding the same abyssal module type with nearest score,
// used to suggest listed alternatives when an item is off-market.
func (app *mod) loadSimilarListedAbyssal(ctx context.Context, ab db.AbyssalItem, now time.Time) []similarListedItem {
	if ab.TypeID <= 0 {
		return nil
	}
	targetScore := 0.5
	if ab.Score.Valid {
		targetScore = ab.Score.Float64
	}
	rows, err := app.queries.ListSimilarListedAbyssalItems(ctx, db.ListSimilarListedAbyssalItemsParams{
		NowAt:         now,
		TypeID:        ab.TypeID,
		ExcludeItemID: ab.ItemID,
		Family:        ab.Family,
		TargetScore:   targetScore,
	})
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]similarListedItem, 0, len(rows))
	for _, r := range rows {
		item := similarListedItem{
			ItemID:       r.ItemID,
			TypeID:       r.TypeID,
			Name:         app.deps.TypeNameOrID(ctx, r.TypeID),
			SourceName:   app.deps.TypeNameOrID(ctx, r.SourceTypeID),
			ItemHref:     fmt.Sprintf("/items/abyssal/%d/", r.ItemID),
			ContractHref: fmt.Sprintf("/contracts/search/%d/", r.ContractID),
		}
		if r.Score.Valid {
			item.HasScore = true
			item.ScoreText = itemsheet.ScoreText(r.Score.Float64)
		}
		if r.Price > 0 {
			item.AskText = esi.FormatISK(r.Price) + " ISK"
		}
		if r.EstValue.Valid && r.EstValue.Float64 > 0 {
			item.EstText = esi.FormatISK(r.EstValue.Float64) + " ISK"
		}
		out = append(out, item)
	}
	return out
}

type abyssalDerivedKeyOpt struct {
	key, label string
}

var abyssalDerivedCatalog = []abyssalDerivedKeyOpt{
	{"per_second", "Output per second"},
	{"per_gj", "Output per GJ"},
	{"per_gj_per_sec", "Output/s per GJ"},
	{"output_per_pg", "Output per PG"},
	{"output_per_cpu", "Output per CPU"},
	{"eff_cap_vs_neut", "Effective cap vs neut"},
	{"siege_rep_bonus_mult", "Siege rep bonus mult"},
	{"neut_amt_x_range", "Neut/s x range"},
	{"web_control_index", "Web control index"},
	{"smartbomb_dmg_per_gj", "Smartbomb dmg per GJ"},
	{"dps_mult", "DPS multiplier"},
	{"speed_per_sig", "Speed bonus per sig"},
}

var abyssalFamilyDerivedKeys = map[string][]string{
	"shield_booster":            {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"ancillary_shield_booster":  {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"armor_repairer":            {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"armor_repair_unit":         {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"ancillary_armor_repairer":  {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"remote_armor_repairer":     {"per_second", "per_gj", "per_gj_per_sec", "output_per_pg"},
	"cap_battery":               {"eff_cap_vs_neut", "output_per_pg", "output_per_cpu"},
	"capacitor_battery":         {"eff_cap_vs_neut", "output_per_pg", "output_per_cpu"},
	"armor_plates":              {"output_per_pg"},
	"armor_plate":               {"output_per_pg"},
	"damage_control":            {"output_per_cpu"},
	"drone_damage_amplifier":    {"output_per_cpu"},
	"drone_damage_modules":      {"output_per_cpu"},
	"heat_sink":                 {"dps_mult", "output_per_cpu"},
	"magnetic_field_stabilizer": {"dps_mult", "output_per_cpu"},
	"gyrostabilizer":            {"dps_mult", "output_per_cpu"},
	"ballistic_control_system":  {"dps_mult", "output_per_cpu"},
	"entropic_radiation_sink":   {"dps_mult", "output_per_cpu"},
	"vorton_tuning_system":      {"dps_mult", "output_per_cpu"},
	"vorton_projector_upgrade":  {"dps_mult", "output_per_cpu"},
	"energy_neutralizer":        {"neut_amt_x_range"},
	"stasis_webifier":           {"web_control_index"},
	"stasis_web":                {"web_control_index"},
	"siege_module":              {"siege_rep_bonus_mult"},
	"emp_smartbomb":             {"smartbomb_dmg_per_gj"},
	"graviton_smartbomb":        {"smartbomb_dmg_per_gj"},
	"plasma_smartbomb":          {"smartbomb_dmg_per_gj"},
	"proton_smartbomb":          {"smartbomb_dmg_per_gj"},
	"smart_bomb":                {"smartbomb_dmg_per_gj"},
	"energy_nosferatu":          {"per_second"},
	"microwarpdrive":            {"speed_per_sig"},
	"afterburner":               {},
	"propulsion_module":         {"speed_per_sig"},
}

func abyssalDerivedMapJSON() string {
	type jsOpt struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	}
	out := make(map[string][]jsOpt, len(abyssalFamilyDerivedKeys))
	for fam, keys := range abyssalFamilyDerivedKeys {
		opts := make([]jsOpt, 0, len(keys))
		for _, k := range keys {
			opts = append(opts, jsOpt{Key: k, Label: abyssalDerivedKeyLabel(k)})
		}
		out[fam] = opts
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func validAbyssalDerivedKey(k string) string {
	for _, opt := range abyssalDerivedCatalog {
		if opt.key == k {
			return k
		}
	}
	return ""
}

func abyssalDerivedKeyLabel(k string) string {
	for _, opt := range abyssalDerivedCatalog {
		if opt.key == k {
			return opt.label
		}
	}
	return k
}

func abyssalDerivedOptsForFamily(family string) []abyssalDerivedKeyOpt {
	if family == "" {
		return abyssalDerivedCatalog
	}
	keys, ok := abyssalFamilyDerivedKeys[family]
	if !ok {
		return nil
	}
	out := make([]abyssalDerivedKeyOpt, 0, len(keys))
	for _, k := range keys {
		out = append(out, abyssalDerivedKeyOpt{key: k, label: abyssalDerivedKeyLabel(k)})
	}
	return out
}
