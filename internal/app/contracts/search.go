package contracts

// ---------------------------------------------------------------------------
// Public contract search and detail: pages over the stored
// public corpus core sweeps and appraises.
// Everything here is a stored read -- no ESI, no
// pricing math at render: the appraisal columns the worker
// stamped are displayed as they stand, coverage and tier mix
// included, because a number without its basis is how price
// tools lie.
//
// The search is anonymous (the corpus is public data; the
// pages ride the anonymous gate like the other public market
// surfaces) and bounded: filters and sorts run in SQL with a
// limit, and each result page reads its contracts' lines in
// one follow-up query.
//
// Courier contents are private by design -- ESI refuses the
// items route for them -- so courier rows and pages show the
// route and the economics only, never an items placeholder.
// ---------------------------------------------------------------------------

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/eveimg"
	"evesynapse/internal/evelink"
	"evesynapse/internal/humanize"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// openWindowScope is the enhancement scope this module
// declares for View in game (see module.go).
const openWindowScope = "esi-ui.open_window.v1"

// searchPageSize is the results page: bounded, and the count
// line tells the reader how much more the filters hold.
const searchPageSize = 50

// searchPageCap bounds paging depth: filters narrow the corpus
// far sooner than anyone pages this deep.
const searchPageCap = 40

// searchFilters is the parsed filter form. Numeric bands use
// -1 for off -- except the two timestamps, where the generated
// query takes a plain time: zero means "no lower bound" and
// the far sentinel "no upper bound" (see searchParams).
type searchFilters struct {
	Types      []string
	RegionIDs  []int64
	TitleQ     string
	ItemQ      string
	ItemTypeID int64  // 0 off, else contracts holding exactly this type (item pages deep-link it)
	ItemDir    string // offered | wanted | either
	// ItemFamilyID and ItemGroupID narrow to contracts with a
	// line in that SDE category / group; QtyMin and QtyMax band
	// that same line's quantity. One stored line must satisfy
	// every set one of the four, on the side ItemDir names
	// (the blueprint filters' same-line pattern, in the search
	// SQL). 0 / -1 is off.
	ItemFamilyID int64
	ItemGroupID  int64
	QtyMin       int64
	QtyMax       int64
	IssuerQ      string
	ForCorp      int64 // -1 any, 0 pilots, 1 corporations
	PriceMin     float64
	PriceMax     float64
	BuyoutMax    float64
	PlaceQ       string
	PlaceEndQ    string
	RewardMin    float64
	RewardMax    float64
	CollatMax    float64
	VolumeMin    float64
	VolumeMax    float64
	DaysMax      int64
	// CourierActive: any courier-drawer filter is set, which
	// narrows the search to courier contracts alone.
	CourierActive bool
	BPActive      bool
	BPMode        string // any | bpo | bpc
	MEMin         int64
	TEMin         int64
	RunsMin       int64
	IssuedHrs     int64 // -1 off
	ExpiringHrs   int64 // -1 off
	DealsOnly     bool
	// Exclusion filters: contracts at player structures
	// outside the stored public set, multi-item offers,
	// and a minimum start-system security (SecMin is the
	// floor on the rounded status, -1 off).
	ExcludeUndockable bool
	ExcludeMulti      bool
	SecMin            float64
	// Abyssal filters: all off unless AbActive.
	AbActive        bool
	AbFamily        string
	AbFamilyLabel   string
	AbSQLFamily     string
	AbTypeIDs       []int64
	AbSourceTypeIDs []int64
	AbUseSizeAsSrc  bool
	AbSize          string
	AbMetaGroup     string
	AbMetaLevel     int     // -1 off
	AbScoreMin      float64 // -1 off, else 0..1
	AbQuality       string  // "" | "75" | "90": the "one roll at least" preset, a score floor
	AbSourceQ       string
	AbEstMin        float64
	AbEstMax        float64
	AbAttrKey       string  // attribute id as text, "" off
	AbAttrMin       float64 // one named roll's percentile floor (URL-only)
	AbPosMin        float64 // -1 off, else 0..1: the primary roll's percentile floor
	// Roll slider bands: per-attribute percentile bounds
	// (0..1 fractions) from the drawer's rollmin_<id> /
	// rollmax_<id> inputs. A side is present only when its
	// map holds the attribute; buildSearchView prunes ids
	// no mutaplasmid can roll before either map is read.
	AbRollMin map[int64]float64
	AbRollMax map[int64]float64
	Sort      string
	Page      int
}

var searchSorts = []struct{ Key, Label string }{
	{"newest", "Newest first"},
	{"deal_asc", "Best deal % (discount vs our value)"},
	{"margin_desc", "Highest net spread (ISK)"},
	{"price_asc", "Price, low to high"},
	{"price_desc", "Price, high to low"},
	{"value_desc", "Cost to buy, high to low"},
	{"expiry_asc", "Ending soonest"},
	{"reward_desc", "Courier reward, high to low"},
	{"reward_m3_desc", "Courier reward per m3"},
	{"score_desc", "Abyssal score, high to low"},
}

// DealMaxRatio is the deal line: a contract asking at or under this
// share of what its items cost to buy now is priced under our
// numbers. The
// contract search queries hold the same line in SQL.
const DealMaxRatio = 0.85

// dealEvidenceNote returns the plain-English reason an under-85% contract
// shows as "Estimated deal" rather than "Deal".
func dealEvidenceNote(evidence string) string {
	switch evidence {
	case pricing.EvidenceAskOnly:
		return "Valued from contract asks"
	case pricing.EvidenceEstimate:
		return "Valued from estimates"
	default:
		return ""
	}
}

func validSort(key string) bool {
	for _, s := range searchSorts {
		if s.Key == key {
			return true
		}
	}
	return false
}

// parseISKAmount reads a typed ISK figure: plain digits,
// commas, and the k/m/b suffixes traders type ("1.5b",
// "250m"). ok is false for anything else; the filter treats
// unparseable input as unset rather than guessing.
func parseISKAmount(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if s == "" {
		return 0, false
	}
	mult := 1.0
	switch last := s[len(s)-1]; {
	case last == 'b' || last == 'B':
		mult, s = 1e9, s[:len(s)-1]
	case last == 'm' || last == 'M':
		mult, s = 1e6, s[:len(s)-1]
	case last == 'k' || last == 'K':
		mult, s = 1e3, s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v * mult, true
}

func iskBand(q url.Values, key string) float64 {
	if v, ok := parseISKAmount(q.Get(key)); ok {
		return v
	}
	return -1
}

func intOr(q url.Values, key string, off int64) int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(q.Get(key)), 10, 64); err == nil {
		return v
	}
	return off
}

func parseSearchFilters(q url.Values) searchFilters {
	f := searchFilters{
		ItemDir:  "either",
		ForCorp:  -1,
		PriceMin: -1, PriceMax: -1, BuyoutMax: -1,
		RewardMin: -1, RewardMax: -1, CollatMax: -1,
		VolumeMin: -1, VolumeMax: -1, DaysMax: -1,
		BPMode: "any", MEMin: -1, TEMin: -1, RunsMin: -1,
		QtyMin: -1, QtyMax: -1,
		IssuedHrs: -1, ExpiringHrs: -1,
		AbScoreMin: -1, AbMetaLevel: -1, AbEstMin: -1, AbEstMax: -1, AbPosMin: -1,
		SecMin: -1,
		Sort:   "newest", Page: 1,
	}
	for _, t := range q["type"] {
		switch t {
		case "item_exchange", "auction", "courier":
			f.Types = append(f.Types, t)
		}
	}
	for _, rs := range q["region"] {
		if id, err := strconv.ParseInt(rs, 10, 64); err == nil && id > 0 {
			f.RegionIDs = append(f.RegionIDs, id)
		}
	}
	f.TitleQ = strings.TrimSpace(q.Get("q_title"))
	f.ItemQ = strings.TrimSpace(q.Get("q_item"))
	if v := intOr(q, "item_type", 0); v > 0 {
		f.ItemTypeID = v
	}
	switch q.Get("item_dir") {
	case "offered", "wanted":
		f.ItemDir = q.Get("item_dir")
	}
	if v := intOr(q, "item_family", 0); v > 0 {
		f.ItemFamilyID = v
	}
	if v := intOr(q, "item_group", 0); v > 0 {
		f.ItemGroupID = v
	}
	if v := intOr(q, "qty_min", -1); v >= 0 {
		f.QtyMin = v
	}
	if v := intOr(q, "qty_max", -1); v >= 0 {
		f.QtyMax = v
	}
	f.IssuerQ = strings.TrimSpace(q.Get("q_issuer"))
	switch q.Get("for_corp") {
	case "0":
		f.ForCorp = 0
	case "1":
		f.ForCorp = 1
	}
	f.PriceMin = iskBand(q, "price_min")
	f.PriceMax = iskBand(q, "price_max")
	f.BuyoutMax = iskBand(q, "buyout_max")
	f.PlaceQ = strings.TrimSpace(q.Get("place"))
	f.PlaceEndQ = strings.TrimSpace(q.Get("place_end"))
	f.RewardMin = iskBand(q, "reward_min")
	f.RewardMax = iskBand(q, "reward_max")
	f.CollatMax = iskBand(q, "collateral_max")
	if v, ok := parseISKAmount(q.Get("volume_min")); ok {
		f.VolumeMin = v
	}
	if v, ok := parseISKAmount(q.Get("volume_max")); ok {
		f.VolumeMax = v
	}
	f.DaysMax = intOr(q, "days_max", -1)
	f.CourierActive = f.PlaceEndQ != "" || f.RewardMin >= 0 || f.RewardMax >= 0 ||
		f.CollatMax >= 0 || f.VolumeMin >= 0 || f.VolumeMax >= 0 || f.DaysMax >= 0
	switch q.Get("bp") {
	case "bpo", "bpc":
		f.BPMode = q.Get("bp")
	}
	f.MEMin = intOr(q, "me_min", -1)
	f.TEMin = intOr(q, "te_min", -1)
	f.RunsMin = intOr(q, "runs_min", -1)
	f.BPActive = f.BPMode != "any" || f.MEMin >= 0 || f.TEMin >= 0 || f.RunsMin >= 0
	f.IssuedHrs = intOr(q, "issued_hrs", -1)
	f.ExpiringHrs = intOr(q, "expiring_hrs", -1)
	f.DealsOnly = q.Get("deals") == "1"
	f.ExcludeUndockable = q.Get("exclude_undockable") == "1"
	f.ExcludeMulti = q.Get("exclude_multi") == "1"
	// The security floor steps in tenths across [-1, 1];
	// anything unparseable or below -0.95 is simply off.
	if v, err := strconv.ParseFloat(strings.TrimSpace(q.Get("sec_min")), 64); err == nil {
		v = min(math.Round(v*10)/10, 1)
		if v > -1 {
			f.SecMin = v
		}
	}
	// Abyssal filters: family slug, minimum roll score,
	// source module name, estimate band, and one attribute's
	// minimum percentile.
	f.AbFamily = strings.TrimSpace(q.Get("family"))
	if len(f.AbFamily) > 64 {
		f.AbFamily = f.AbFamily[:64]
	}
	if v := intOr(q, "score_min", -1); v >= 0 && v <= 100 {
		f.AbScoreMin = float64(v) / 100
	}
	// The quality preset "One roll at least" tests the roll score
	// itself (Solid 75+, God Roll 90+), so it folds into the
	// score floor.
	switch q.Get("quality") {
	case "75", "90":
		f.AbQuality = q.Get("quality")
		preset, _ := strconv.ParseFloat(f.AbQuality, 64)
		if preset/100 > f.AbScoreMin {
			f.AbScoreMin = preset / 100
		}
	}
	f.AbSize = strings.TrimSpace(q.Get("module_size"))
	f.AbMetaGroup = validAbyssalMetaGroup(strings.TrimSpace(q.Get("meta_group")))
	if v := intOr(q, "meta_level", -1); v >= 0 && v <= 30 {
		f.AbMetaLevel = int(v)
	}
	f.AbSourceQ = strings.TrimSpace(q.Get("source_q"))
	if f.AbSourceQ != "" && f.AbSize == "" {
		if sz := detectModuleSize(f.AbSourceQ); sz != "" {
			f.AbSize = sz
		}
	}
	f.AbEstMin = iskBand(q, "est_min")
	f.AbEstMax = iskBand(q, "est_max")
	if v := intOr(q, "attr", -1); v >= 0 {
		f.AbAttrKey = strconv.FormatInt(v, 10)
		if p := intOr(q, "attr_min", -1); p >= 0 && p <= 100 {
			f.AbAttrMin = float64(p) / 100
		}
	}
	if v := intOr(q, "pos_min", -1); v >= 0 && v <= 100 {
		f.AbPosMin = float64(v) / 100
	}
	f.AbRollMin, f.AbRollMax = parseRollBands(q)
	f.AbActive = f.AbFamily != "" || f.AbSize != "" || f.AbMetaGroup != "" || f.AbMetaLevel >= 0 ||
		f.AbScoreMin >= 0 || f.AbSourceQ != "" ||
		f.AbEstMin >= 0 || f.AbEstMax >= 0 || f.AbAttrKey != "" || f.AbPosMin >= 0 ||
		len(f.AbRollMin) > 0 || len(f.AbRollMax) > 0
	if s := q.Get("sort"); validSort(s) {
		f.Sort = s
	}
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		f.Page = p
	}
	if f.Page > searchPageCap {
		f.Page = searchPageCap
	}
	return f
}

// parseRollBands reads the roll sliders' bounds:
// rollmin_<attribute id> and rollmax_<attribute id>, each a
// percentile 0..100. Values clamp to the percentile range;
// an unparseable value or a malformed attribute id drops
// that one bound, never the search.
func parseRollBands(q url.Values) (mins, maxs map[int64]float64) {
	mins, maxs = map[int64]float64{}, map[int64]float64{}
	for k := range q {
		var dst map[int64]float64
		var suffix string
		switch {
		case strings.HasPrefix(k, "rollmin_"):
			dst, suffix = mins, strings.TrimPrefix(k, "rollmin_")
		case strings.HasPrefix(k, "rollmax_"):
			dst, suffix = maxs, strings.TrimPrefix(k, "rollmax_")
		default:
			continue
		}
		id, err := strconv.ParseInt(suffix, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		raw := strings.TrimSpace(q.Get(k))
		if raw == "" {
			continue
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		v = min(max(v, 0), 100)
		dst[id] = v / 100
	}
	return mins, maxs
}

// rollBandsJSON flattens the slider bounds into the search
// queries' single JSONB argument: attribute id (as text) to
// [min, max] percentiles, an unset side reading as the
// range end. No bands marshals as the empty object the SQL
// treats as off.
func (f searchFilters) rollBandsJSON() []byte {
	if len(f.AbRollMin) == 0 && len(f.AbRollMax) == 0 {
		return []byte("{}")
	}
	bands := map[int64][2]float64{}
	for id, mn := range f.AbRollMin {
		b := [2]float64{mn, 1}
		if mx, ok := f.AbRollMax[id]; ok {
			b[1] = mx
		}
		bands[id] = b
	}
	for id, mx := range f.AbRollMax {
		if _, ok := bands[id]; !ok {
			bands[id] = [2]float64{0, mx}
		}
	}
	for id, b := range bands {
		if b[0] > b[1] {
			bands[id] = [2]float64{b[1], b[0]}
		}
	}
	raw, err := json.Marshal(bands)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

// params maps the parsed filters onto the sqlc pair
// (search + count share every filter argument).
func (f searchFilters) params(now time.Time) (sp db.SearchPublicContractsParams, cp db.CountPublicContractsSearchParams) {
	issuedAfter := time.Time{}
	if f.IssuedHrs >= 0 {
		issuedAfter = now.Add(-time.Duration(f.IssuedHrs) * time.Hour)
	}
	expiringBefore := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if f.ExpiringHrs >= 0 {
		expiringBefore = now.Add(time.Duration(f.ExpiringHrs) * time.Hour)
	}
	sp = db.SearchPublicContractsParams{
		Types: f.Types, RegionIds: f.RegionIDs, TitleQ: f.TitleQ,
		ItemQ: f.ItemQ, ItemType: f.ItemTypeID, ItemDir: f.ItemDir,
		ItemFamily: f.ItemFamilyID, ItemGroup: f.ItemGroupID, QtyMin: f.QtyMin, QtyMax: f.QtyMax,
		IssuerQ: f.IssuerQ, ForCorp: f.ForCorp,
		PriceMin: f.PriceMin, PriceMax: f.PriceMax, BuyoutMax: f.BuyoutMax,
		PlaceQ: f.PlaceQ, PlaceEndQ: f.PlaceEndQ,
		RewardMin: f.RewardMin, RewardMax: f.RewardMax, CollateralMax: f.CollatMax,
		VolumeMin: f.VolumeMin, VolumeMax: f.VolumeMax, DaysMax: f.DaysMax,
		CourierActive: f.CourierActive,
		BpActive:      f.BPActive, BpMode: f.BPMode, MeMin: f.MEMin, TeMin: f.TEMin, RunsMin: f.RunsMin,
		IssuedAfter: issuedAfter, ExpiringBefore: expiringBefore, DealsOnly: f.DealsOnly,
		ExcludeUndockable: f.ExcludeUndockable, ExcludeMulti: f.ExcludeMulti, SecMin: f.SecMin,
		AbyssalActive: f.AbActive, AbFamily: f.AbSQLFamily, AbTypeIds: f.AbTypeIDs, AbSourceTypeIds: f.AbSourceTypeIDs, AbScoreMin: f.AbScoreMin,
		AbSourceQ: f.effectiveSourceQ(), AbEstMin: f.AbEstMin, AbEstMax: f.AbEstMax,
		AbAttrKey: f.AbAttrKey, AbAttrMin: f.AbAttrMin, AbPosMin: f.AbPosMin,
		AbRollBands: f.rollBandsJSON(),
		Sort:        f.Sort, MaxRows: searchPageSize, RowOffset: int64((f.Page - 1) * searchPageSize),
	}
	if sp.Types == nil {
		sp.Types = []string{}
	}
	if sp.RegionIds == nil {
		sp.RegionIds = []int64{}
	}
	if sp.AbTypeIds == nil {
		sp.AbTypeIds = []int64{}
	}
	if sp.AbSourceTypeIds == nil {
		sp.AbSourceTypeIds = []int64{}
	}
	cp = db.CountPublicContractsSearchParams{
		Types: sp.Types, RegionIds: sp.RegionIds, TitleQ: sp.TitleQ,
		ItemQ: sp.ItemQ, ItemType: sp.ItemType, ItemDir: sp.ItemDir,
		ItemFamily: sp.ItemFamily, ItemGroup: sp.ItemGroup, QtyMin: sp.QtyMin, QtyMax: sp.QtyMax,
		IssuerQ: sp.IssuerQ, ForCorp: sp.ForCorp,
		PriceMin: sp.PriceMin, PriceMax: sp.PriceMax, BuyoutMax: sp.BuyoutMax,
		PlaceQ: sp.PlaceQ, PlaceEndQ: sp.PlaceEndQ,
		RewardMin: sp.RewardMin, RewardMax: sp.RewardMax, CollateralMax: sp.CollateralMax,
		VolumeMin: sp.VolumeMin, VolumeMax: sp.VolumeMax, DaysMax: sp.DaysMax,
		CourierActive: sp.CourierActive,
		BpActive:      sp.BpActive, BpMode: sp.BpMode, MeMin: sp.MeMin, TeMin: sp.TeMin, RunsMin: sp.RunsMin,
		IssuedAfter: sp.IssuedAfter, ExpiringBefore: sp.ExpiringBefore, DealsOnly: sp.DealsOnly,
		ExcludeUndockable: sp.ExcludeUndockable, ExcludeMulti: sp.ExcludeMulti, SecMin: sp.SecMin,
		AbyssalActive: sp.AbyssalActive, AbFamily: sp.AbFamily, AbTypeIds: sp.AbTypeIds, AbSourceTypeIds: sp.AbSourceTypeIds, AbScoreMin: sp.AbScoreMin,
		AbSourceQ: sp.AbSourceQ, AbEstMin: sp.AbEstMin, AbEstMax: sp.AbEstMax,
		AbAttrKey: sp.AbAttrKey, AbAttrMin: sp.AbAttrMin, AbPosMin: sp.AbPosMin,
		AbRollBands: sp.AbRollBands,
	}
	return sp, cp
}

// effectiveSourceQ returns the search query string for the source module name.
// When an explicit original module or substring is given, it is used directly;
// when a mapped category already pinned mutated type IDs, size needs no name
// match (so faction/deadspace names without size words still match).
func (f searchFilters) effectiveSourceQ() string {
	if f.AbSourceQ != "" {
		return f.AbSourceQ
	}
	if f.AbSize == "" || (len(f.AbTypeIDs) > 0 && !f.AbUseSizeAsSrc) {
		return ""
	}
	switch f.AbFamily {
	case "propulsion_module":
		switch f.AbSize {
		case "Small":
			return "1MN"
		case "Medium":
			return "10MN"
		case "Large":
			return "100MN"
		case "Capital":
			return "10000MN"
		}
	case "armor_plate", "armor_plates":
		switch f.AbSize {
		case "Small":
			return "100mm"
		case "Medium":
			return "400mm"
		case "Large":
			return "1600mm"
		}
	default:
		return f.AbSize
	}
	return f.AbSize
}

// pageURL rebuilds the search URL for another page, filters
// intact. The inspector pick does not ride along: another
// page is another list, and the picked contract is not on it.
func (f searchFilters) pageURL(q url.Values, page int) string {
	next := url.Values{}
	for k, vs := range q {
		if k == "page" || k == "pick" {
			continue
		}
		for _, v := range vs {
			next.Add(k, v)
		}
	}
	if page > 1 {
		next.Set("page", strconv.Itoa(page))
	}
	if enc := next.Encode(); enc != "" {
		return "/contracts/search/?" + enc
	}
	return "/contracts/search/"
}

// --- display helpers -------------------------------------------------------

// tierLabel words a stored price tier for readers.
func tierLabel(tier string) string {
	return module.TierLabel(tier, "Forge")
}

// tierMixLabel words the stored tier mix stamp ("typical:4,
// fallback:1") for the appraisal summary.
func tierMixLabel(mix string) string {
	if mix == "" {
		return ""
	}
	var parts []string
	for seg := range strings.SplitSeq(mix, ",") {
		kv := strings.SplitN(seg, ":", 2)
		if len(kv) != 2 {
			continue
		}
		parts = append(parts, kv[1]+" × "+tierLabel(kv[0]))
	}
	return strings.Join(parts, ", ")
}

// countdownText words the time until a timestamp: "3d 2h",
// "5h 12m", "12m", or "expired".
func countdownText(until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "expired"
	}
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	mins := int(d / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// formatShortISK writes a contract figure in the house compact form
// with its unit: "205.00M ISK", "940 ISK".
func formatShortISK(v float64) string {
	return humanize.ISKCompact(v) + " ISK"
}

// formatFullISK writes a contract figure with full comma-separated precision.
func formatFullISK(v float64) string {
	return esi.FormatISK(v) + " ISK"
}

// isMarketBookTier reports whether an appraisal tier came from a real
// regional/hub market order book (as opposed to abyssal, blueprint,
// contract-history, or build-cost estimates).
func isMarketBookTier(tier string) bool {
	switch tier {
	case "", module.AppraisalTierUnpriced, module.AppraisalTierAbyssal,
		module.AppraisalTierCopyMedian, module.AppraisalTierCopyRunsEstimate,
		module.AppraisalTierResearchMedian, module.AppraisalTierBlueprintFormula,
		module.AppraisalTierBuildCost, module.AppraisalTierEstimate:
		return false
	default:
		return true
	}
}

// expiryText words the time until expiry for a result row:
// whole days while a day or more remains, then hours, then
// minutes -- "Expires in 13 days", "Expires in 5 hours",
// "Expired" once it has passed.
func expiryText(until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "Expired"
	}
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("Expires in %s", humanize.Plural(int(d/(24*time.Hour)), "day"))
	case d >= time.Hour:
		return fmt.Sprintf("Expires in %s", humanize.Plural(int(d/time.Hour), "hour"))
	default:
		mins := max(int(d/time.Minute), 1)
		return fmt.Sprintf("Expires in %s", humanize.Plural(mins, "min"))
	}
}

// BlueprintCategoryID is the SDE category blueprint types
// live in; reaction formulas are in it too.
const BlueprintCategoryID = 9

// SkinCategoryID is the SDE category permanent SKIN types
// live in.
const SkinCategoryID = 91

// The SDE categories of ancient relics and of the old reactions, which
// the image server keeps under names of their own.
const (
	RelicCategoryID    = 34
	ReactionCategoryID = 24
)

// ItemPlaceholderPath is the app-served picture that stands in
// for a type the image server has no picture of at all. The
// assets templates name it as their data-fallback-src, so a
// picture that fails for any other reason lands here too.
const ItemPlaceholderPath = "/static/img/item.svg"

// TypeCategoryIconURL is the picture URL of one type on the surfaces
// that know the type's SDE category but hold no contract line (asset
// rows, LP store requirements, and the like). The category decides what
// the image server actually serves: blueprint-category types serve /bp,
// relics /relic, old reactions /reaction, SKIN-category types serve
// nothing at all (no /icon, /render, /bp or /bpc), so the app
// placeholder stands in, and every other type serves /icon. The app
// stores no skin-to-hull mapping, so a SKIN never borrows its hull's
// picture. Callers that lead with a ship /render keep doing so; this is
// the URL for everything that is not a ship render.
func TypeCategoryIconURL(typeID, categoryID int64, size int) string {
	switch categoryID {
	case BlueprintCategoryID:
		return fmt.Sprintf("https://images.evetech.net/types/%d/bp?size=%d", typeID, size)
	case RelicCategoryID:
		return fmt.Sprintf("https://images.evetech.net/types/%d/relic?size=%d", typeID, size)
	case ReactionCategoryID:
		return fmt.Sprintf("https://images.evetech.net/types/%d/reaction?size=%d", typeID, size)
	case SkinCategoryID:
		return ItemPlaceholderPath
	}
	return fmt.Sprintf("https://images.evetech.net/types/%d/icon?size=%d", typeID, size)
}

// renderCategories are the SDE categories whose types have a 3D
// model, and so a /render on the image server: ships, drones,
// deployables, starbases, structures and fighters. Every other
// type serves an icon only and answers 400 to /render.
var renderCategories = map[int64]bool{6: true, 18: true, 22: true, 23: true, 65: true, 87: true}

// TypeArtURLs is the large picture for a type whose SDE category
// is known: the render for a type that has a model, with its icon
// as the fallback the page swaps in should the render be missing;
// for everything else the category's own icon (TypeCategoryIconURL)
// and no fallback. A type of unknown category (0) asks for the icon.
func TypeArtURLs(typeID, categoryID int64, size int) (src, fallback string) {
	if renderCategories[categoryID] {
		return eveimg.TypeRender(typeID, size),
			fmt.Sprintf("https://images.evetech.net/types/%d/icon?size=%d", typeID, size)
	}
	return TypeCategoryIconURL(typeID, categoryID, size), ""
}

// blueprintNote words a line's blueprint facts, "" for a plain
// item line.
func blueprintNote(it db.PubContractItem) string {
	if !it.MaterialEfficiency.Valid {
		return ""
	}
	kind := "BPO"
	if it.IsBlueprintCopy {
		kind = "BPC"
	}
	note := fmt.Sprintf("%s · ME %d · TE %d", kind, it.MaterialEfficiency.Int64, it.TimeEfficiency.Int64)
	if it.Runs.Valid && it.Runs.Int64 > 0 {
		note += fmt.Sprintf(" · %d run", it.Runs.Int64)
		if it.Runs.Int64 != 1 {
			note += "s"
		}
	}
	return note
}

// --- search page -----------------------------------------------------------

// searchRow is one result, display-ready.
type searchRow struct {
	ContractID int64
	// PickHref opens this contract in the inspector over the
	// same filtered list (?pick=); Picked marks the row the
	// open inspector shows.
	PickHref  string
	Picked    bool
	RegionID  int64
	TypeLabel string
	Title     string
	Courier   bool
	// Lead is the contents as the row shows them.
	Lead *rowLead
	// Price block: exchanges show the ask, auctions the
	// standing bid (or starting price), couriers the reward.
	PriceLabel          string
	Price               string
	Buyout              string // auction buyout, short format, "" when none
	Value               string // what buying the offered items on the market costs now (cost to buy), the estimated value before that is stored; "" until appraised
	EstValue            string // the offered items' estimated value, beside the cost to buy
	ValueNote           string // "collateral" / "Not appraised yet"
	PricedText          string // "priced N of M lines", appraised rows
	IsDeal              bool
	IsEstimatedDeal     bool
	DealEvidenceNote    string // plain-English reason when IsEstimatedDeal
	Spread              string // "+N" ISK the value beats the ask by, "-N" when it falls short, "" when none
	SpreadTitle         string // full-precision ISK tooltip for compact Spread
	SpreadNeg           bool   // the spread is a shortfall, painted in the negative tone
	PriceTitle          string // full-precision ISK tooltip for compact Price
	ValueTitle          string // full-precision ISK tooltip for compact Value
	PricedLine          int64
	TotalLine           int64
	Location            module.PlaceRef
	LocationIsStructure bool
	LocationNotPublic   bool
	Abyssal             *rowAbyssal // the lead item's roll
	VolumeText          string      // a courier's cargo, "58,500 m³"
	IssuerName          string
	IssuerID            int64
	IssuerCorp          bool
	RegionName          string
	SecText             string
	SecTier             int
	SecKnown            bool
	ExpiresText         string
	IssuedAgo           string
	CopyText            string // the EVE Notepad contract link
}

type regionOption struct {
	ID       int64
	Name     string
	Selected bool
}

type familyOption struct {
	Slug     string
	Label    string
	Group    string
	Selected bool
}

type attrOption struct {
	Key      string // attribute id as text
	Name     string
	Selected bool
}

// rollMetaMark is a tick mark on a roll slider indicating
// where a base module variant sits in the attribute's roll range.
type rollMetaMark struct {
	Label      string  `json:"label"`
	Percentile int     `json:"pct"`
	Value      float64 `json:"val"`
	Formatted  string  `json:"fmt"`
}

// rollTick is one labeled scale point below a roll slider track.
type rollTick struct {
	Pct   int    `json:"pct"`
	Label string `json:"label"`
	Tone  string `json:"tone,omitempty"`
}

// rollAttrMeta carries the range span, unit, meta marks, and labeled
// scale ticks for one attribute in a module category.
type rollAttrMeta struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Unit      string         `json:"unit"`
	MinVal    float64        `json:"min_val"`
	MaxVal    float64        `json:"max_val"`
	Worst     float64        `json:"worst"`
	Best      float64        `json:"best"`
	HighGood  bool           `json:"high_good"`
	RangeText string         `json:"range_text"`
	Marks     []rollMetaMark `json:"marks"`
	Ticks     []rollTick     `json:"ticks,omitempty"`
}

// rollSlider is one attribute's pair of percentile bounds
// in the abyssal drawer: the range/number slider pairs the
// template prints. The drawer carries a slider for every
// rollable attribute; Visible marks the ones the render
// shows (and the form submits): the family in scope's set,
// plus any attribute carrying a band outside that set, so
// an active band is never invisible. The rest render
// hidden and disabled, and contracts.js re-derives the
// same split in place when the family pick changes.
// Min/Max are whole percentiles; a side the search left
// unset renders empty.
type rollSlider struct {
	ID        int64
	Name      string
	Min       int
	Max       int
	MinSet    bool
	MaxSet    bool
	Visible   bool
	Unit      string
	MinVal    float64
	MaxVal    float64
	Worst     float64
	Best      float64
	HighGood  bool
	RangeText string
	Marks     []rollMetaMark
	Ticks     []rollTick
}

type rollModuleMeta struct {
	Name      string `json:"name"`
	MetaGroup string `json:"mg,omitempty"`
	MetaLevel int    `json:"ml"`
}

// rollFamilyGroup is one family's entry in the roll slider
// catalog the page carries as JSON (the #plan-data
// pattern): the attributes its mutaplasmids roll, heaviest
// scoring weight first, along with their value ranges, meta marks,
// and available module sizes and source modules.
type rollFamilyGroup struct {
	Family     string                      `json:"family"`
	Attrs      []int64                     `json:"attrs"`
	Meta       []rollAttrMeta              `json:"meta,omitempty"`
	Sizes      []string                    `json:"sizes,omitempty"`
	Modules    map[string][]string         `json:"modules,omitempty"`
	ModuleMeta map[string][]rollModuleMeta `json:"module_meta,omitempty"`
	MetaBySize map[string][]rollAttrMeta   `json:"meta_by_size,omitempty"`
}

// rowAbyssal is a result row's mutated-line summary for
// its contents pill: the stored roll score and the primary
// roll's position. The rolls themselves render inline in
// the inspector and in full on the contract page.
type rowAbyssal struct {
	Score       int // roll score 0..100, valid when HasScore
	HasScore    bool
	Position    string // the primary roll's position ("Top 3%" / "Bottom 30%"), valid when HasPosition
	HasPosition bool
}

type searchView struct {
	Filters      searchFilters
	ItemTypeName string // resolved name for the item_type filter's chip, "" when unset
	Raw          url.Values
	Echo         map[string]string // first raw value per form field
	TypeSet      map[string]bool   // checked contract types
	Regions      []regionOption
	Families     []familyOption
	Sizes        []string
	MetaGroups   []module.Option
	MetaLevels   []int
	SourceMods   []string
	SlidersOpen  bool
	AttrOpts     []attrOption
	// RollSliders are the abyssal drawer's per-attribute
	// percentile bands, one per rollable attribute;
	// RollAttrNames names every rollable attribute for the
	// band chips. RollCatalogURL is where contracts.js reads
	// the per-family slider catalog (JSON, versioned).
	RollSliders    []rollSlider
	RollAttrNames  map[int64]string
	RollCatalogURL string
	// ItemFamilies and ItemGroups are the item filter's
	// options: every SDE category, and the chosen category's
	// groups (every group while no category is chosen).
	ItemFamilies []regionOption
	ItemGroups   []regionOption
	// Depth is the console's level (1 the list, 2 the
	// inspector over it); Insp is the picked contract's
	// inspector, CloseHref the same list with no pick.
	Depth     int
	Insp      *panelView
	CloseHref string
	Sorts     []struct{ Key, Label string }
	Rows      []searchRow
	Total     int64
	TotalText string
	Page      int
	Pages     int
	Pager     *module.PageNav
	Beyond    string // said when more match than the pages list
	// The filter panel's furniture: active-filter chips, per-drawer
	// active counts, the drawer the page opens with, and the
	// quick-hunt preset URLs.
	Chips []module.NavLink
	// Live marks the unfiltered first page, newest first: the one
	// listing the live feed (live.go) keeps current.
	Live         bool
	BPCount      int
	AbCount      int
	CourierCount int
	OpenDrawer   string // "", "blueprints", "abyssal", "couriers"
	// SpecAsked: the address names the drawer, so the reader had it
	// open; false when it only opened for the filters it holds.
	SpecAsked bool
	// Sortable column headers: each header links at the
	// current search (page reset) under its own next sort
	// key, and carries the chevron its state shows -- the
	// idle double arrow, or the live direction.
	PriceSortURL string
	PriceChev    string // "↕" idle, "↓" price_desc, "↑" price_asc
	PriceSorted  bool
	ValueSortURL string
	ValueChev    string // "↕" idle, "↓" while either value sort is live
	ValueSorted  bool
	// SecMinText is the security floor as the slider
	// prints it, one decimal ("-1.0" reads as off).
	SecMinText    string
	HuntJita      string
	HuntAbyssal   string
	HuntBlueprint string
	HuntCourier   string
}

// SpecialtyCount counts the filters behind the compact specialty button.
func (v *searchView) SpecialtyCount() int {
	return v.BPCount + v.AbCount + v.CourierCount
}

// GeneralCount excludes chips counted on the separate specialty button.
func (v *searchView) GeneralCount() int {
	return len(v.Chips) - v.SpecialtyCount()
}

func (app *mod) handleContractSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Every render of this page runs the search (the default
	// listing included), so every render ticks the Admin
	// analytics Activity counter.
	app.deps.NoteActivity(module.ActivityContractSearch)
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.ContractSearch = app.buildSearchView(ctx, r.URL.Query())
	data.SubTabNote = app.sweepNote(ctx)
	app.deps.Render(ctx, w, http.StatusOK, "contract_search.html", data)
}

// sweepNote words the subtab row's corpus telemetry: the
// freshest contract sweep stamp and the stored live
// corpus size -- "ESI Sweep: 12 minutes ago • 48,912
// Public Contracts Indexed". Stored reads only; a failed
// read, an unswept corpus or an empty one shows nothing
// rather than a guess.
func (app *mod) sweepNote(ctx context.Context) string {
	stats, err := app.queries.GetPublicContractCorpusStats(ctx)
	if err != nil || stats.LastSweepAt.IsZero() || stats.OpenContracts == 0 {
		return ""
	}
	return fmt.Sprintf("ESI Sweep: %s • %s Public Contracts Indexed",
		app.deps.AgeText(stats.LastSweepAt), esi.FormatInt(stats.OpenContracts))
}

func (app *mod) buildSearchView(ctx context.Context, q url.Values) *searchView {
	f := parseSearchFilters(q)
	now := time.Now().UTC()
	view := &searchView{Filters: f, Raw: q, Sorts: searchSorts, Page: f.Page, Depth: 1,
		Echo: map[string]string{}, TypeSet: map[string]bool{}, Live: unfilteredSearch(q)}
	for k, vs := range q {
		if len(vs) > 0 {
			view.Echo[k] = vs[0]
		}
	}
	for _, t := range f.Types {
		view.TypeSet[t] = true
	}
	if f.ItemTypeID > 0 {
		// The filter names an SDE type: the SDE row is the
		// name of record; the shared name cache is the
		// fallback for a type the local SDE lacks.
		if t, err := app.queries.GetSDEType(ctx, f.ItemTypeID); err == nil && t.Name != "" {
			view.ItemTypeName = t.Name
		} else {
			view.ItemTypeName = app.deps.TypeNameOrID(ctx, f.ItemTypeID)
		}
	}

	regionRows, err := app.queries.ListPublicContractRegions(ctx)
	if err != nil {
		logging.Errorf("contract search: regions: %v", err)
	}
	selected := map[int64]bool{}
	for _, id := range f.RegionIDs {
		selected[id] = true
	}
	regionNames := map[int64]string{}
	for _, rr := range regionRows {
		name := rr.RegionName
		if name == "" {
			name = fmt.Sprintf("Region #%d", rr.RegionID)
		}
		regionNames[rr.RegionID] = name
		view.Regions = append(view.Regions, regionOption{ID: rr.RegionID, Name: name, Selected: selected[rr.RegionID]})
	}

	if attrIDs, err := app.queries.ListAbyssalWeightAttributeIDs(ctx); err == nil && len(attrIDs) > 0 {
		names := map[int64]string{}
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, attrIDs); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = row.Name
			}
		}
		for _, id := range attrIDs {
			name := names[id]
			if name == "" {
				name = fmt.Sprintf("Attribute #%d", id)
			}
			key := strconv.FormatInt(id, 10)
			view.AttrOpts = append(view.AttrOpts, attrOption{Key: key, Name: name, Selected: key == f.AbAttrKey})
		}
	}

	// Roll band controls and clean module categories, shared with Abyssal Marketplace.
	rc := app.buildAbyssalRollControls(ctx, f.AbFamily, f.AbSize, f.AbMetaGroup, f.AbMetaLevel, f.AbRollMin, f.AbRollMax)
	f.AbFamily = rc.CategorySlug
	f.AbFamilyLabel = rc.CategoryLabel
	f.AbSQLFamily = rc.FilterFamily
	f.AbTypeIDs = rc.FilterTypeIDs
	f.AbSourceTypeIDs = rc.FilterSourceTypeIDs
	f.AbUseSizeAsSrc = rc.UseSizeAsSrc
	view.Filters = f
	view.Families = rc.Families
	view.RollAttrNames = rc.RollAttrNames
	view.Sizes = rc.Sizes
	view.MetaGroups = rc.MetaGroups
	view.MetaLevels = rc.MetaLevels
	view.SourceMods = rc.SourceMods
	view.RollCatalogURL = rc.RollCatalogURL
	view.RollSliders = rc.RollSliders
	hasRollBands := len(f.AbRollMin) > 0 || len(f.AbRollMax) > 0
	view.SlidersOpen = hasRollBands || (f.AbFamily != "" && (len(rc.Sizes) == 0 || f.AbSize != "" || f.AbSourceQ != ""))

	app.loadItemFilterOptions(ctx, view, f)

	// The inspector pick: ?pick=<contractID> opens that
	// contract over this list, server-rendered like the
	// Abyssal Market's. A pick naming no stored contract
	// leaves the plain list.
	view.CloseHref = searchHref(q, map[string]string{"pick": ""})
	pickID := intOr(q, "pick", 0)
	if pickID > 0 {
		if insp, ok := app.buildPanelView(ctx, pickID, pinFromQuery(q)); ok {
			insp.CloseHref = view.CloseHref
			view.Insp, view.Depth = insp, 2
		} else {
			pickID = 0
		}
	}

	app.buildSearchFurniture(view, f, q, regionNames)

	// Sortable headers: the price header alternates
	// direction on the effective price (the ask, or the
	// reward for a courier -- the same figure the price
	// sorts already order by); the value header alternates
	// the metric, net ISK spread then discount percent.
	// Both ride the one sort parameter, so the URL stays
	// the only state.
	sortURL := func(key string) string {
		next := url.Values{}
		for k, vs := range q {
			if k == "page" || k == "sort" || k == "pick" {
				continue
			}
			for _, v := range vs {
				next.Add(k, v)
			}
		}
		next.Set("sort", key)
		return "/contracts/search/?" + next.Encode()
	}
	priceNext := "price_desc"
	view.PriceChev = "↕"
	switch f.Sort {
	case "price_desc":
		priceNext, view.PriceChev, view.PriceSorted = "price_asc", "↓", true
	case "price_asc":
		view.PriceChev, view.PriceSorted = "↑", true
	}
	view.PriceSortURL = sortURL(priceNext)
	valueNext := "margin_desc"
	view.ValueChev = "↕"
	switch f.Sort {
	case "margin_desc":
		valueNext, view.ValueChev, view.ValueSorted = "deal_asc", "↓", true
	case "deal_asc":
		view.ValueChev, view.ValueSorted = "↓", true
	}
	view.ValueSortURL = sortURL(valueNext)
	view.SecMinText = fmt.Sprintf("%.1f", f.SecMin)

	sp, cp := f.params(now)
	total, err := app.queries.CountPublicContractsSearch(ctx, cp)
	if err != nil {
		logging.Errorf("contract search: count: %v", err)
		return view
	}
	view.Total = total
	view.TotalText = esi.FormatInt(total)
	view.Pages = max(int((total+searchPageSize-1)/searchPageSize), 1)
	view.Pager = module.BuildPageNav(f.Page, min(view.Pages, searchPageCap), int(total), "cs-results", func(p int) string {
		return f.pageURL(q, p)
	})
	if view.Pages > searchPageCap {
		view.Beyond = "The first " + esi.FormatInt(searchPageCap*searchPageSize) + " are listed here. Filters reach the rest."
	}

	rows, err := app.queries.SearchPublicContracts(ctx, sp)
	if err != nil {
		logging.Errorf("contract search: rows: %v", err)
		return view
	}
	if len(rows) == 0 {
		return view
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ContractID)
	}
	items, err := app.queries.ListPublicContractItemsForContracts(ctx, ids)
	if err != nil {
		logging.Errorf("contract search: items: %v", err)
		items = nil
	}
	byContract := map[int64][]db.PubContractItem{}
	typeIDs := map[int64]bool{}
	for _, it := range items {
		byContract[it.ContractID] = append(byContract[it.ContractID], it)
		typeIDs[it.TypeID] = true
	}
	names := map[int64]string{}
	for id := range typeIDs {
		names[id] = app.deps.TypeNameOrID(ctx, id)
	}
	abData := app.pageAbyssalData(ctx, items)
	structIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		structIDs = append(structIDs, row.StartLocationID)
		if row.Type == "courier" {
			structIDs = append(structIDs, row.EndLocationID)
		}
	}
	pubStructs, pubKnown := app.publicStructureSet(ctx, structIDs...)
	memo := map[int64]module.PlaceRef{}
	for _, row := range rows {
		sr := app.searchRow(ctx, memo, row, byContract[row.ContractID], names, regionNames, abData, now)
		sr.LocationIsStructure, sr.LocationNotPublic = structureNotice(row.StartLocationID, row.EndLocationID, row.Type == "courier", pubStructs, pubKnown)
		sr.PickHref = searchHref(q, map[string]string{"pick": strconv.FormatInt(sr.ContractID, 10)})
		sr.Picked = pickID > 0 && sr.ContractID == pickID
		view.Rows = append(view.Rows, sr)
	}
	return view
}

// dropParamURL rebuilds the search URL without the given
// parameters (drops: key -> value to remove, "" removes every
// value of the key), back on page 1.
func dropParamURL(q url.Values, drops map[string]string) string {
	next := url.Values{}
	for k, vs := range q {
		if k == "page" || k == "pick" {
			continue
		}
		for _, v := range vs {
			if dv, ok := drops[k]; ok && (dv == "" || dv == v) {
				continue
			}
			next.Add(k, v)
		}
	}
	if enc := next.Encode(); enc != "" {
		return "/contracts/search/?" + enc
	}
	return "/contracts/search/"
}

// searchHref rebuilds the search URL with the given
// parameters set ("" removes one), every other parameter
// kept: a row's pick link and the inspector's close link.
func searchHref(q url.Values, set map[string]string) string {
	next := url.Values{}
	for k, vs := range q {
		for _, v := range vs {
			next.Add(k, v)
		}
	}
	for k, v := range set {
		if v == "" {
			next.Del(k)
		} else {
			next.Set(k, v)
		}
	}
	if enc := next.Encode(); enc != "" {
		return "/contracts/search/?" + enc
	}
	return "/contracts/search/"
}

// optionName names one chosen option from its list, "" when
// the list does not hold it.
func optionName(opts []regionOption, id int64) string {
	for _, o := range opts {
		if o.ID == id {
			return o.Name
		}
	}
	return ""
}

// loadItemFilterOptions fills the item family's and item
// type's options: every SDE category, and the groups of the
// chosen category (ListSDEGroupsInCategory) or every group
// while none is chosen (ListSDEGroups, bounded). A chosen
// value the list does not hold -- a group paired with
// another family by a hand-built link, a group past the
// bound -- still renders, selected, under its own name, so
// the form never silently drops what the search ran.
func (app *mod) loadItemFilterOptions(ctx context.Context, view *searchView, f searchFilters) {
	if rows, err := app.queries.ListSDECategories(ctx); err == nil {
		for _, r := range rows {
			view.ItemFamilies = append(view.ItemFamilies, regionOption{
				ID: r.CategoryID, Name: r.Name, Selected: r.CategoryID == f.ItemFamilyID})
		}
	} else {
		logging.Errorf("contract search: item families: %v", err)
	}
	if f.ItemFamilyID > 0 && optionName(view.ItemFamilies, f.ItemFamilyID) == "" {
		name := fmt.Sprintf("Category #%d", f.ItemFamilyID)
		if c, err := app.queries.GetSDECategory(ctx, f.ItemFamilyID); err == nil && c.Name != "" {
			name = c.Name
		}
		view.ItemFamilies = append(view.ItemFamilies, regionOption{
			ID: f.ItemFamilyID, Name: name, Selected: true})
	}
	if f.ItemFamilyID > 0 {
		if rows, err := app.queries.ListSDEGroupsInCategory(ctx, f.ItemFamilyID); err == nil {
			for _, r := range rows {
				view.ItemGroups = append(view.ItemGroups, regionOption{
					ID: r.GroupID, Name: r.Name, Selected: r.GroupID == f.ItemGroupID})
			}
		} else {
			logging.Errorf("contract search: item groups of category %d: %v", f.ItemFamilyID, err)
		}
	} else if rows, err := app.queries.ListSDEGroups(ctx); err == nil {
		for _, r := range rows {
			view.ItemGroups = append(view.ItemGroups, regionOption{
				ID: r.GroupID, Name: r.Name, Selected: r.GroupID == f.ItemGroupID})
		}
	} else {
		logging.Errorf("contract search: item groups: %v", err)
	}
	if f.ItemGroupID > 0 && optionName(view.ItemGroups, f.ItemGroupID) == "" {
		name := fmt.Sprintf("Group #%d", f.ItemGroupID)
		if g, err := app.queries.GetSDEGroup(ctx, f.ItemGroupID); err == nil && g.Name != "" {
			name = g.Name
		}
		view.ItemGroups = append(view.ItemGroups, regionOption{
			ID: f.ItemGroupID, Name: name, Selected: true})
	}
}

// buildSearchFurniture fills the filter panel's furniture:
// active-filter chips, the per-drawer active counts, which
// drawer (if any) opens with the page, and the quick-hunt
// preset URLs. Every chip and hunt is a plain GET URL, so
// each one applies its filters server-side exactly like a
// form submit.
func (app *mod) buildSearchFurniture(view *searchView, f searchFilters, q url.Values, regionNames map[int64]string) {
	add := func(label string, drops map[string]string) {
		view.Chips = append(view.Chips, module.NavLink{Label: label, Href: dropParamURL(q, drops)})
	}
	if f.DealsOnly {
		add("Deals ≤ 85%", map[string]string{"deals": ""})
	}
	for _, id := range f.RegionIDs {
		name := regionNames[id]
		if name == "" {
			name = fmt.Sprintf("Region #%d", id)
		}
		add("Region: "+name, map[string]string{"region": strconv.FormatInt(id, 10)})
	}
	typeLabels := map[string]string{"item_exchange": "Item exchange", "auction": "Auction", "courier": "Courier"}
	for _, t := range f.Types {
		add("Type: "+typeLabels[t], map[string]string{"type": t})
	}
	if f.ItemQ != "" {
		add(fmt.Sprintf("Item: %q", f.ItemQ), map[string]string{"q_item": ""})
	}
	if f.ItemTypeID > 0 {
		name := view.ItemTypeName
		if name == "" {
			name = fmt.Sprintf("Type #%d", f.ItemTypeID)
		}
		add("Item: "+name, map[string]string{"item_type": ""})
	}
	if f.ItemDir != "either" {
		label := "Side: Offered"
		if f.ItemDir == "wanted" {
			label = "Side: Wanted"
		}
		add(label, map[string]string{"item_dir": ""})
	}
	if f.ItemFamilyID > 0 {
		name := optionName(view.ItemFamilies, f.ItemFamilyID)
		if name == "" {
			name = fmt.Sprintf("Category #%d", f.ItemFamilyID)
		}
		// Removing the family keeps the group: the group
		// alone still names its lines.
		add("Item category: "+name, map[string]string{"item_family": ""})
	}
	if f.ItemGroupID > 0 {
		name := optionName(view.ItemGroups, f.ItemGroupID)
		if name == "" {
			name = fmt.Sprintf("Group #%d", f.ItemGroupID)
		}
		add("Item group: "+name, map[string]string{"item_group": ""})
	}
	if f.QtyMin >= 0 {
		add("Qty ≥ "+esi.FormatInt(f.QtyMin), map[string]string{"qty_min": ""})
	}
	if f.QtyMax >= 0 {
		add("Qty ≤ "+esi.FormatInt(f.QtyMax), map[string]string{"qty_max": ""})
	}
	if f.TitleQ != "" {
		add(fmt.Sprintf("Title: %q", f.TitleQ), map[string]string{"q_title": ""})
	}
	if f.IssuerQ != "" {
		add(fmt.Sprintf("Issuer: %q", f.IssuerQ), map[string]string{"q_issuer": ""})
	}
	if f.ForCorp == 0 {
		add("Issued by: Pilots", map[string]string{"for_corp": ""})
	} else if f.ForCorp == 1 {
		add("Issued by: Corporations", map[string]string{"for_corp": ""})
	}
	if f.PlaceQ != "" {
		add(fmt.Sprintf("Location: %q", f.PlaceQ), map[string]string{"place": ""})
	}
	if f.PriceMin >= 0 {
		add("Price ≥ "+formatShortISK(f.PriceMin), map[string]string{"price_min": ""})
	}
	if f.PriceMax >= 0 {
		add("Price ≤ "+formatShortISK(f.PriceMax), map[string]string{"price_max": ""})
	}
	if f.BuyoutMax >= 0 {
		add("Buyout ≤ "+formatShortISK(f.BuyoutMax), map[string]string{"buyout_max": ""})
	}
	if f.IssuedHrs >= 0 {
		add(fmt.Sprintf("Issued within %dh", f.IssuedHrs), map[string]string{"issued_hrs": ""})
	}
	if f.ExpiringHrs >= 0 {
		add(fmt.Sprintf("Expiring within %dh", f.ExpiringHrs), map[string]string{"expiring_hrs": ""})
	}
	if f.ExcludeUndockable {
		add("Exclude: un-dockable citadels", map[string]string{"exclude_undockable": ""})
	}
	if f.ExcludeMulti {
		add("Exclude: multi-item contracts", map[string]string{"exclude_multi": ""})
	}
	if f.SecMin > -1 {
		add(fmt.Sprintf("Sec ≥ %.1f", f.SecMin), map[string]string{"sec_min": ""})
	}
	// Blueprint drawer.
	if f.BPMode == "bpo" {
		add("Blueprints: Originals", map[string]string{"bp": ""})
		view.BPCount++
	} else if f.BPMode == "bpc" {
		add("Blueprints: Copies", map[string]string{"bp": ""})
		view.BPCount++
	}
	if f.MEMin >= 0 {
		add(fmt.Sprintf("Min ME: %d", f.MEMin), map[string]string{"me_min": ""})
		view.BPCount++
	}
	if f.TEMin >= 0 {
		add(fmt.Sprintf("Min TE: %d", f.TEMin), map[string]string{"te_min": ""})
		view.BPCount++
	}
	if f.RunsMin >= 0 {
		add(fmt.Sprintf("Min runs: %d", f.RunsMin), map[string]string{"runs_min": ""})
		view.BPCount++
	}
	// Abyssal drawer.
	if f.AbFamily != "" {
		lbl := f.AbFamilyLabel
		if lbl == "" {
			lbl = abyssalFamilyLabel(f.AbFamily)
		}
		add("Family: "+lbl, map[string]string{"family": "", "module_size": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbSize != "" {
		add("Size: "+f.AbSize, map[string]string{"module_size": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbMetaGroup != "" {
		add("Meta: "+abyssalMetaGroupLabel(f.AbMetaGroup), map[string]string{"meta_group": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbMetaLevel >= 0 {
		add(fmt.Sprintf("Meta level: %d", f.AbMetaLevel), map[string]string{"meta_level": "", "source_q": ""})
		view.AbCount++
	}
	if f.AbSourceQ != "" {
		add(fmt.Sprintf("Source: %q", f.AbSourceQ), map[string]string{"source_q": ""})
		view.AbCount++
	}
	if raw := view.Echo["score_min"]; raw != "" {
		add("Roll score ≥ "+raw, map[string]string{"score_min": ""})
		view.AbCount++
	}
	if f.AbQuality == "75" {
		add("One roll at least: Solid (75+)", map[string]string{"quality": ""})
		view.AbCount++
	} else if f.AbQuality == "90" {
		add("One roll at least: God Roll (90+)", map[string]string{"quality": ""})
		view.AbCount++
	}
	if f.AbEstMin >= 0 {
		add("Estimate ≥ "+formatShortISK(f.AbEstMin), map[string]string{"est_min": ""})
		view.AbCount++
	}
	if f.AbEstMax >= 0 {
		add("Estimate ≤ "+formatShortISK(f.AbEstMax), map[string]string{"est_max": ""})
		view.AbCount++
	}
	if raw := view.Echo["pos_min"]; raw != "" {
		add("Roll position ≥ "+raw+"%", map[string]string{"pos_min": ""})
		view.AbCount++
	}
	if f.AbAttrKey != "" {
		name := f.AbAttrKey
		for _, ao := range view.AttrOpts {
			if ao.Key == f.AbAttrKey {
				name = ao.Name
			}
		}
		add(fmt.Sprintf("Roll: %s ≥ %s%%", name, view.Echo["attr_min"]), map[string]string{"attr": "", "attr_min": ""})
		view.AbCount++
	}
	// Roll slider bands: one chip per banded attribute,
	// naming the bounds the search actually carries.
	{
		ids := []int64{}
		seen := map[int64]bool{}
		for id := range f.AbRollMin {
			seen[id] = true
			ids = append(ids, id)
		}
		for id := range f.AbRollMax {
			if !seen[id] {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			name := view.RollAttrNames[id]
			if name == "" {
				name = fmt.Sprintf("Attribute #%d", id)
			}
			mn, hasMin := f.AbRollMin[id]
			mx, hasMax := f.AbRollMax[id]
			var label string
			switch {
			case hasMin && hasMax:
				label = fmt.Sprintf("Roll: %s %d–%d%%", name, int(math.Round(mn*100)), int(math.Round(mx*100)))
			case hasMin:
				label = fmt.Sprintf("Roll: %s ≥ %d%%", name, int(math.Round(mn*100)))
			default:
				label = fmt.Sprintf("Roll: %s ≤ %d%%", name, int(math.Round(mx*100)))
			}
			key := strconv.FormatInt(id, 10)
			add(label, map[string]string{"rollmin_" + key: "", "rollmax_" + key: ""})
			view.AbCount++
		}
	}
	// Courier drawer.
	if f.PlaceEndQ != "" {
		add(fmt.Sprintf("Deliver to: %q", f.PlaceEndQ), map[string]string{"place_end": ""})
		view.CourierCount++
	}
	if f.RewardMin >= 0 {
		add("Reward ≥ "+formatShortISK(f.RewardMin), map[string]string{"reward_min": ""})
		view.CourierCount++
	}
	if f.RewardMax >= 0 {
		add("Reward ≤ "+formatShortISK(f.RewardMax), map[string]string{"reward_max": ""})
		view.CourierCount++
	}
	if f.CollatMax >= 0 {
		add("Collateral ≤ "+formatShortISK(f.CollatMax), map[string]string{"collateral_max": ""})
		view.CourierCount++
	}
	if f.VolumeMin >= 0 {
		add("Volume ≥ "+view.Echo["volume_min"]+" m³", map[string]string{"volume_min": ""})
		view.CourierCount++
	}
	if f.VolumeMax >= 0 {
		add("Volume ≤ "+view.Echo["volume_max"]+" m³", map[string]string{"volume_max": ""})
		view.CourierCount++
	}
	if f.DaysMax >= 0 {
		add(fmt.Sprintf("Days ≤ %d", f.DaysMax), map[string]string{"days_max": ""})
		view.CourierCount++
	}
	if f.Sort != "newest" {
		label := f.Sort
		for _, s := range searchSorts {
			if s.Key == f.Sort {
				label = s.Label
			}
		}
		add("Sort: "+label, map[string]string{"sort": ""})
	}

	// Drawer the page opens with: an explicit spec parameter
	// (the quick hunts set it), else the first drawer holding
	// active filters.
	switch q.Get("spec") {
	case "blueprints", "abyssal", "couriers":
		view.OpenDrawer, view.SpecAsked = q.Get("spec"), true
	default:
		switch {
		case view.BPCount > 0:
			view.OpenDrawer = "blueprints"
		case view.AbCount > 0:
			view.OpenDrawer = "abyssal"
		case view.CourierCount > 0:
			view.OpenDrawer = "couriers"
		}
	}

	// Quick hunts: presets that set their fields and search
	// in one action.
	var forgeID int64
	for id, name := range regionNames {
		if name == "The Forge" {
			forgeID = id
		}
	}
	jita := url.Values{"deals": {"1"}, "sort": {"deal_asc"}}
	if forgeID > 0 {
		jita.Set("region", strconv.FormatInt(forgeID, 10))
	}
	view.HuntJita = "/contracts/search/?" + jita.Encode()
	view.HuntAbyssal = "/contracts/search/?" + url.Values{
		"quality": {"75"}, "spec": {"abyssal"}}.Encode()
	view.HuntBlueprint = "/contracts/search/?" + url.Values{
		"me_min": {"10"}, "spec": {"blueprints"}}.Encode()
	view.HuntCourier = "/contracts/search/?" + url.Values{
		"type": {"courier"}, "spec": {"couriers"}}.Encode()
}

func (app *mod) searchRow(ctx context.Context, memo map[int64]module.PlaceRef, row db.SearchPublicContractsRow, items []db.PubContractItem, names map[int64]string, regionNames map[int64]string, abData *pageAbyssalData, now time.Time) searchRow {
	out := searchRow{
		ContractID:  row.ContractID,
		RegionID:    row.RegionID,
		Title:       row.Title,
		Location:    app.deps.LinkPlaceMemo(ctx, memo, row.StartLocationID, app.deps.EconLocationTitle(ctx, row.StartLocationID)),
		ExpiresText: expiryText(row.DateExpired, now),
		IssuedAgo:   app.deps.AgeText(row.DateIssued),
		Lead:        app.leadFor(ctx, memo, row, items, names, abData),
	}
	// The security pill reads the location's system: the
	// place ref carries it directly for system locations;
	// station locations resolve through the station's row.
	secSystem := out.Location.SystemID
	if secSystem == 0 && out.Location.StationID > 0 {
		if st, err := app.queries.GetSDEStation(ctx, out.Location.StationID); err == nil {
			secSystem = st.SystemID
		}
	}
	if secSystem > 0 {
		if text, tier, known := app.deps.SystemSecurity(ctx, secSystem); known {
			out.SecText, out.SecTier, out.SecKnown = text, tier, true
		}
	}
	switch row.Type {
	case "auction":
		out.TypeLabel = "Auction"
	case "courier":
		out.TypeLabel = "Courier"
		out.Courier = true
	default:
		out.TypeLabel = "Item exchange"
	}
	if name, ok := regionNames[row.RegionID]; ok {
		out.RegionName = name
	} else {
		out.RegionName = fmt.Sprintf("Region #%d", row.RegionID)
	}
	// Issuer: a for-corporation contract is issued by the
	// corporation; otherwise by the character.
	if row.ForCorporation {
		if name := app.deps.CorpDisplayName(ctx, row.IssuerCorporationID); name != "" {
			out.IssuerName, out.IssuerID, out.IssuerCorp = name, row.IssuerCorporationID, true
		}
	}
	if out.IssuerName == "" {
		if name := app.deps.DisplayCharacter(ctx, row.IssuerID); name != "" {
			out.IssuerName, out.IssuerID = name, row.IssuerID
		} else {
			out.IssuerName, out.IssuerID = fmt.Sprintf("Character #%d", row.IssuerID), row.IssuerID
		}
	}

	wanted, pricedWanted := 0, 0
	for _, it := range items {
		if it.IsIncluded {
			continue
		}
		wanted++
		if it.PriceTier != "" && it.PriceTier != module.AppraisalTierUnpriced {
			pricedWanted++
		}
	}

	// The roll under the lead is the lead's own; another mutated
	// module in the contract has its score beside its name.
	if abData != nil && out.Lead.itemID != 0 {
		if ab, ok := abData.items[out.Lead.itemID]; ok && ab.Family != "" {
			out.Abyssal = app.rowAbyssalFor(ab, abData)
		}
	}

	// effPrice is the figure the price column shows, for
	// the spread below: the reward for a courier, the
	// standing bid (or start) for an auction, the ask else.
	effPrice := row.Price
	switch row.Type {
	case "courier":
		out.PriceLabel = "Reward"
		out.Price, out.PriceTitle = formatShortISK(row.Reward), formatFullISK(row.Reward)
		out.VolumeText = fmt.Sprintf("%s m³", esi.FormatInt(int64(row.Volume)))
		effPrice = row.Reward
	case "auction":
		if row.BidCount > 0 {
			out.PriceLabel = "Current Bid"
			out.Price, out.PriceTitle = formatShortISK(row.TopBid), formatFullISK(row.TopBid)
			effPrice = row.TopBid
		} else {
			out.PriceLabel = "Starting Price"
			out.Price, out.PriceTitle = formatShortISK(row.Price), formatFullISK(row.Price)
		}
		if row.Buyout > 0 {
			out.Buyout = formatShortISK(row.Buyout)
		}
	default:
		out.PriceLabel = "Price"
		out.Price, out.PriceTitle = formatShortISK(row.Price), formatFullISK(row.Price)
	}

	if row.PricedAt.Valid && row.TotalLines > 0 {
		// The figure itself only renders once at least one
		// line is priced -- an appraisal that priced nothing
		// shows its coverage note, not a hollow 0.00.
		// The deal measure is the cost to buy the same items on the
		// market (offered_cost, the walked sell orders, or the
		// estimated value where there is no real market); the
		// estimated value shows beside it. A contract not yet
		// re-appraised for the cost shows its value alone.
		offered, wantValue := row.OfferedValue, row.WantValue
		if row.OfferedCost.Valid && row.OfferedCost.Float64 > 0 {
			offered = row.OfferedCost.Float64
			if row.WantCost.Valid {
				wantValue = row.WantCost.Float64
			}
			if row.PricedLines > 0 {
				out.EstValue = formatShortISK(row.OfferedValue)
			}
		}
		if row.PricedLines > 0 {
			out.Value, out.ValueTitle = formatShortISK(offered), formatFullISK(offered)
		}
		out.PricedLine, out.TotalLine = row.PricedLines, row.TotalLines
		out.PricedText = fmt.Sprintf("priced %d of %d lines", row.PricedLines, row.TotalLines)
		if row.PricedLines == row.TotalLines && row.DealRatio.Valid {
			if row.DealRatio.Float64 <= DealMaxRatio {
				if pricing.IsStrongDealEvidence(row.DealEvidence) {
					out.IsDeal = true
				} else if note := dealEvidenceNote(row.DealEvidence); note != "" {
					out.IsEstimatedDeal = true
					out.DealEvidenceNote = note
				}
			}
		}
		// The spread is the offered value over everything the
		// buyer hands over: the ask plus, on an exchange, the
		// valued wanted side -- the same effective cost the
		// deal ratio judges. A wanted side that is not fully
		// priced leaves the true cost unknowable, so no spread
		// shows rather than one that omits real cost.
		cost, costKnown := effPrice, true
		if row.Type == "item_exchange" && wanted > 0 {
			if pricedWanted < wanted {
				costKnown = false
			} else {
				cost += wantValue
			}
		}
		if !out.Courier && costKnown && row.PricedLines > 0 {
			out.Lead.noteSpread(cost, offered, row.Type == "item_exchange" && wanted > 0)
		}
		if !out.Courier && costKnown && offered > cost {
			out.Spread = "+" + formatShortISK(offered-cost)
			out.SpreadTitle = "+" + formatFullISK(offered-cost)
		} else if !out.Courier && costKnown && row.PricedLines > 0 && offered < cost {
			// A shortfall shows too, in the negative
			// tone: the value column's honesty runs both
			// ways. (PricedLines guards the unpriced row,
			// whose stored value is no figure at all.)
			out.Spread = "-" + formatShortISK(cost-offered)
			out.SpreadTitle = "-" + formatFullISK(cost-offered)
			out.SpreadNeg = true
		}
	}
	if out.Courier {
		// A courier's cargo is private and never appraised;
		// the figure in the value column is its collateral,
		// labeled as itself.
		out.Value, out.ValueTitle = formatShortISK(row.Collateral), formatFullISK(row.Collateral)
		out.ValueNote = "collateral"
	} else if out.Value == "" && out.PricedText == "" {
		out.ValueNote = "Not appraised yet"
	}

	// The EVE Notepad link for the row's copy button.
	label := row.Title
	if label == "" {
		label = out.TypeLabel
	}
	out.CopyText = contractCopyText(row.RegionID, row.ContractID, label)
	return out
}

// contractCopyText is a contract's in-game link with its number after
// the name, for the copy buttons.
func contractCopyText(regionID, contractID int64, label string) string {
	return evelink.Tag(evelink.Contract(regionID, contractID), fmt.Sprintf("%s [%d]", label, contractID))
}

// --- abyssal display -------------------------------------------------------

// pageAbyssalData is the search page's stored abyssal facts:
// the page's mutated items and their families' weights
// (for the pill's primary-roll position).
type pageAbyssalData struct {
	items   map[int64]db.AbyssalItem
	weights map[string][]db.AbyssalFamilyWeight
}

func (app *mod) pageAbyssalData(ctx context.Context, items []db.PubContractItem) *pageAbyssalData {
	var ids []int64
	for _, it := range items {
		if it.ItemID.Valid {
			ids = append(ids, it.ItemID.Int64)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := app.queries.ListAbyssalItemsByIDs(ctx, ids)
	if err != nil || len(rows) == 0 {
		return nil
	}
	data := &pageAbyssalData{
		items:   map[int64]db.AbyssalItem{},
		weights: map[string][]db.AbyssalFamilyWeight{},
	}
	families := map[string]bool{}
	for _, row := range rows {
		data.items[row.ItemID] = row
		if row.Family != "" {
			families[row.Family] = true
		}
	}
	if len(families) > 0 {
		fams := make([]string, 0, len(families))
		for fam := range families {
			fams = append(fams, fam)
		}
		if wrows, err := app.queries.ListAbyssalFamilyWeightsByFamilies(ctx, fams); err == nil {
			for _, w := range wrows {
				data.weights[w.Family] = append(data.weights[w.Family], w)
			}
		}
	}
	return data
}

// abyssalPositionText words a primary roll's direction-
// adjusted percentile (0..1, 1 = the best roll its
// mutaplasmid could produce) as the share of the band the
// roll sits in. Above the median that share is the elite
// fraction above the roll ("Top 3%"); at or below the
// median it is the fraction at or below it ("Bottom
// 30%") -- a weak roll never gets to wear the word "top".
func abyssalPositionText(p float64) string {
	pct := int(p*100 + 0.5)
	if pct > 50 {
		return fmt.Sprintf("Top %d%%", 100-pct)
	}
	return fmt.Sprintf("Bottom %d%%", pct)
}

// rowAbyssalFor reads one stored abyssal row for a search
// result's pill: the roll score, and the primary roll's
// position -- the best percentile among the family's
// heaviest non-penalty rolls, the same rolls the position
// filter tests.
func (app *mod) rowAbyssalFor(ab db.AbyssalItem, data *pageAbyssalData) *rowAbyssal {
	out := &rowAbyssal{}
	if ab.Score.Valid {
		out.Score = int(ab.Score.Float64*100 + 0.5)
		out.HasScore = true
	}
	pcts := itemsheet.ParsePercentiles(ab.Percentiles)
	maxW := 0.0
	for _, w := range data.weights[ab.Family] {
		if !w.PenaltyOnly && w.Weight > maxW {
			maxW = w.Weight
		}
	}
	if maxW > 0 {
		best := -1.0
		for _, w := range data.weights[ab.Family] {
			if w.PenaltyOnly || w.Weight != maxW {
				continue
			}
			if p, ok := pcts[w.AttributeID]; ok && p > best {
				best = p
			}
		}
		if best >= 0 {
			out.Position = abyssalPositionText(best)
			out.HasPosition = true
		}
	}
	return out
}

// abyssalFamilyLabel prettifies a family slug for the filter
// list ("warp_scrambler" -> "Warp Scrambler").
func abyssalFamilyLabel(slug string) string {
	parts := strings.Split(slug, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// capAttrDisplayName: fitting costs get their plain-words
// names; everything else gets its display name.
func capAttrDisplayName(attrID int64, sdeName string) string {
	switch attrID {
	case 50:
		return "CPU fitting cost"
	case 30:
		return "Powergrid fitting cost"
	}
	return attrDisplayName(attrID, sdeName)
}

// attrDisplayName words an SDE dogma attribute name for
// display: camelCase becomes spaced, capitalized words
// ("damageMultiplier" -> "Damage Multiplier",
// "capacitorNeed" -> "Capacitor Need"); known abbreviations
// keep their capitals ("cpu" -> "CPU"). Display only -- the
// stored name, and everything keyed on it, is untouched.
func attrDisplayName(attrID int64, sdeName string) string {
	if name := itemsheet.ShortRollLabel(attrID); name != "" {
		return name
	}
	if sdeName == "" {
		return fmt.Sprintf("Attribute #%d", attrID)
	}
	if sdeName == "cpu" {
		return "CPU"
	}
	var b strings.Builder
	for i, r := range sdeName {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	words := strings.Split(b.String(), " ")
	for i, w := range words {
		switch w {
		case "Em":
			words[i] = "EM"
		case "Hp":
			words[i] = "HP"
		}
	}
	out := strings.Join(words, " ")
	return strings.ToUpper(out[:1]) + out[1:]
}

func attrUnitSymbol(attrID, unitID int64) string {
	switch attrID {
	case 50:
		return "tf"
	case 30:
		return "MW"
	case 6:
		return "GJ"
	case 73, 1795:
		return "s"
	case 64, 204, 213:
		return "x"
	case 68, 84, 1159:
		return "HP"
	case 67, 90, 97:
		return "GJ"
	case 77:
		return "m³"
	case 54, 459:
		return "m"
	case 20, 767, 351, 349, 1255, 974, 975, 976, 977, 2267, 2335, 2336, 2337, 2338:
		return "%"
	case 796:
		return "kg"
	}
	// The SDE's unit ids (itemsheet names them): an id whose value
	// reads as no plain unit (resonance, group, type, size class,
	// relative or real percent) gets none rather than a wrong one.
	switch unitID {
	case 105:
		return "%"
	case 104:
		return "x"
	case 114:
		return "GJ"
	case 120:
		return "pts"
	case 30:
		return "MW"
	case 50:
		return "tf"
	default:
		return ""
	}
}

func formatRollVal(v float64, unit string) string {
	if unit == "x" {
		return fmt.Sprintf("%.2fx", v)
	}
	formatted := formatAttrValue(v)
	if unit == "" {
		return formatted
	}
	if unit == "%" {
		return formatted + "%"
	}
	return formatted + " " + unit
}

func detectModuleSize(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "x-large") || strings.Contains(lower, "xlarge") || strings.Contains(lower, "xl "):
		return "X-Large"
	case strings.Contains(lower, "capital") || strings.Contains(lower, "10000mn") || strings.Contains(lower, "50000mn"):
		return "Capital"
	case strings.Contains(lower, "large") || strings.Contains(lower, "heavy") ||
		strings.Contains(lower, "100mn") || strings.Contains(lower, "500mn") ||
		strings.Contains(lower, "800mm") || strings.Contains(lower, "1600mm") ||
		strings.HasPrefix(lower, "corpus ") || strings.HasPrefix(lower, "gist ") ||
		strings.Contains(lower, "core x-type") || strings.Contains(lower, "core a-type") ||
		strings.Contains(lower, "core b-type") || strings.Contains(lower, "core c-type"):
		return "Large"
	case strings.Contains(lower, "medium") || strings.Contains(lower, "10mn") ||
		strings.Contains(lower, "50mn") || strings.Contains(lower, "200mm") ||
		strings.Contains(lower, "400mm") || strings.HasPrefix(lower, "corpum ") ||
		strings.HasPrefix(lower, "gistum ") || strings.HasPrefix(lower, "corelum "):
		return "Medium"
	case strings.Contains(lower, "small") || strings.Contains(lower, "micro") ||
		strings.Contains(lower, "1mn") || strings.Contains(lower, "5mn") ||
		strings.Contains(lower, "50mm") || strings.Contains(lower, "100mm") ||
		strings.HasPrefix(lower, "corpii ") || strings.HasPrefix(lower, "gistii ") ||
		strings.HasPrefix(lower, "coreli "):
		return "Small"
	}
	return ""
}

func variantShortLabel(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "compact"):
		return "Compact"
	case strings.Contains(lower, "enduring"):
		return "Enduring"
	case strings.Contains(lower, "scoped"):
		return "Scoped"
	case strings.Contains(lower, "ample"):
		return "Ample"
	case strings.Contains(lower, "restrained"):
		return "Restrained"
	case strings.Contains(lower, "precise"):
		return "Precise"
	case strings.Contains(lower, "republic fleet"):
		return "Republic Fleet"
	case strings.Contains(lower, "caldari navy"):
		return "Caldari Navy"
	case strings.Contains(lower, "federation navy"):
		return "Fed Navy"
	case strings.Contains(lower, "imperial navy"):
		return "Imp Navy"
	case strings.Contains(lower, "dark blood"):
		return "Dark Blood"
	case strings.Contains(lower, "true sansha"):
		return "True Sansha"
	case strings.Contains(lower, "dread guristas"):
		return "Dread Guristas"
	case strings.Contains(lower, "shadow serpentis"):
		return "Shadow Serp"
	case strings.Contains(lower, "domination"):
		return "Domination"
	case strings.Contains(lower, "a-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "A-Type"
	case strings.Contains(lower, "b-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "B-Type"
	case strings.Contains(lower, "c-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "C-Type"
	case strings.Contains(lower, "x-type"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "-Type") || strings.HasSuffix(w, "-type") {
				return w
			}
		}
		return "X-Type"
	case strings.Contains(lower, "modified") || strings.Contains(name, "'s"):
		for w := range strings.FieldsSeq(name) {
			if strings.HasSuffix(w, "'s") {
				return w
			}
		}
		return "Officer"
	case strings.HasSuffix(name, " II") || strings.Contains(name, " II "):
		return "Tech II"
	case strings.HasSuffix(name, " I") || strings.Contains(name, " I "):
		return "Tech I"
	}
	return name
}

// --- detail page -----------------------------------------------------------

type detailLine struct {
	Name   string
	TypeID int64
	ItemID int64 // the physical item's ID, 0 when the line is not a singleton
	Qty    string
	QtyNum int64  // the raw quantity, for surfaces that print it unseparated
	Group  string // the type's SDE group name, for the contract page's line sub
	Note   string // blueprint facts
	// Blueprint marks a blueprint line (its icon is the /bp
	// picture: blueprints have no /icon), BPCopy a copy.
	Blueprint, BPCopy bool
	UnitPrice         string
	LineValue         string
	// Tier is the line's stored appraisal tier key and
	// LineValueNum its stored figure: the inspector
	// phrases the basis from these, the detail page from
	// the worded fields above.
	Tier         string
	LineValueNum float64
	TierLabel    string
	TierNote     string // provenance as-of, fallback only spoken aloud
	// AskNote words the live contract asks behind an unpriced
	// line, with the warning that they are not a price.
	AskNote string
	Abyssal *abyssalPanel
}

type abyssalPanel struct {
	SourceName    string
	SourceTypeID  int64
	MutatorName   string
	MutatorTypeID int64
	// Rolled is the item's rolls, its derived figures and score as
	// every surface shows them (itemsheet.Rolled, ui-rolls).
	Rolled      *itemsheet.Rolled
	HasScore    bool
	ScoreText   string // "87 / 100"
	HasEstimate bool
	Estimate    string
	EstLow      string
	EstHigh     string
	// The stored range as figures, for surfaces that
	// format it themselves (the telemetry card's head).
	EstLowNum    float64
	EstHighNum   float64
	HasRange     bool
	BasisLabel   string             // what the estimate rests on
	ScoredNote   string             // "Scored 3h ago"
	CapNote      string             // the capping attribute, in plain words
	Recreation   string             // rolling another this good, priced
	ModelStats   *abyssalModelStats // canonical confidence, bias, median error, training counts, and holdout tooltip
	NoEstimate   string             // why there is no figure, when there is none
	ContextPrice string             // the source module's own price, context only
	ContextTier  string
}

type bidRow struct {
	Amount string
	When   string
}

type viewInGameState struct {
	Visible bool // signed in
	Enabled bool // some linked character holds the scope
	Note    string
	Relink  string // sign-in-again URL when not enabled
}

type detailView struct {
	// Panel is the appraisal cards the inspector shows, in their
	// full form, for the contract page.
	Panel *panelView

	Found      bool
	ContractID int64
	TypeLabel  string
	Title      string
	StateNote  string // items private / still gathering
	Offered    []detailLine
	Wanted     []detailLine

	OfferedValue    string
	WantValue       string
	OfferedBuy      string // instant-flip floor at real market buy orders
	OfferedBuyLabel string // "Instant sale" or "Instant sale (market items)"
	WantBuy         string
	OfferedCost     string // what the offered items cost to buy now, the deal's basis
	CoverageNote    string
	TierMix         string
	AppraisedNote   string

	PriceLabel       string
	Price            string
	Buyout           string
	DealNote         string
	IsDeal           bool
	IsEstimatedDeal  bool
	DealEvidenceNote string

	TopBid string
	// TopBidNum is the standing bid as a figure, for the
	// inspector summary's arithmetic.
	TopBidNum float64
	HasTopBid bool
	BidCount  int64
	Bids      []bidRow

	Reward     string
	Collateral string
	Volume     string
	Days       int64

	IssuerName string
	IssuerID   int64
	IssuerCorp bool
	CorpName   string
	CorpID     int64
	HasCorp    bool

	Location            module.PlaceRef
	Dropoff             module.PlaceRef
	LocationIsStructure bool
	LocationNotPublic   bool
	HasRoute            bool
	RegionName          string
	IssuedNote          string
	ExpiresNote         string
	LastSeenNote        string

	ViewInGame viewInGameState
}

func (app *mod) handleContractDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	if err != nil || id <= 0 {
		data.ContractDetail = &detailView{}
		app.deps.Render(ctx, w, http.StatusNotFound, "contract_detail.html", data)
		return
	}
	view, ok := app.buildDetailView(ctx, id)
	if !ok {
		data.ContractDetail = &detailView{}
		app.deps.Render(ctx, w, http.StatusNotFound, "contract_detail.html", data)
		return
	}
	if row, err := app.queries.GetPublicContract(ctx, id); err == nil {
		view.Panel = app.panelFromDetail(view, row, pinSearch{}, true, false)
	}
	data.ContractDetail = view
	app.deps.Render(ctx, w, http.StatusOK, "contract_detail.html", data)
}

// ---- inline expansion panel ----

// panelLine is one line of the appraisal: the item, its
// quantity and side, and the basis phrase printed at the
// line's right.
type panelLine struct {
	Name   string
	TypeID int64
	Qty    string // raw, unseparated
	Side   string // "Offered" | "Wanted"
	Group  string // SDE group name for the chip, "" when unknown
	BPNote string // blueprint facts ("Copy · ME 10 · TE 20 · 40 runs"), "" for non-blueprints
	// Href is a rolled (abyssal) line's own item page, "" for a line
	// whose name links to its type's page.
	Href string
	// QtyText is Qty with separators for the contract page;
	// Blueprint and BPCopy pick the line's icon and tier pip.
	QtyText           string
	Blueprint, BPCopy bool
	RollTag           string // "Roll 94/100" for a scored abyssal line
	// AbItemID is an abyssal line's item ID when the panel
	// carries a telemetry card for it: the roll tag picks it.
	AbItemID int64
	// AbTier marks a line priced at the abyssal tier, whose
	// basis phrase carries the pricing explainer.
	AbTier bool
	// BasisText is the line's appraisal phrase ("Swept
	// Forge Typical: 5.12B ISK", "Outside Aggregate Est:
	// ...", "Not priced"); BasisAmber marks the phrases
	// that are not our own swept figures. BasisNote is a
	// copy-median line's sample basis, "" for other tiers.
	BasisText  string
	BasisNote  string
	BasisAmber bool
	// Basis and Value are BasisText's two halves, the source's
	// words and the figure, for the contract page's columns.
	Basis, Value, ValueTitle string
	FullValue                bool
	// ValueNum and QtyNum are the figures behind Value and
	// QtyText, so the page can merge repeated lines.
	ValueNum float64
	QtyNum   int64
	// ShowBasis is false on the contract page when the line's
	// source is the list's common one, named once in its head.
	ShowBasis bool
	Priced    bool
	Abyssal   *abyssalPanel
	// Matched marks the line the reader's item search
	// matched, pinned to the head of the panel's list
	// (see pinMatchedLines).
	Matched bool
}

// panelSide is one side of a contract's item list on its page.
type panelSide struct {
	Key, Heading string
	Lines        []panelLine
	Count        int // the contract's lines on this side, before merging
}

// panelSides splits the lines into what the reader gets and what
// they give; a contract that wants nothing has one list, Items.
func panelSides(lines []panelLine, wants bool) ([]panelSide, string) {
	got := panelSide{Key: "offered", Heading: "Items"}
	give := panelSide{Key: "wanted", Heading: "You give"}
	if wants {
		got.Heading = "You get"
	}
	// The source most priced lines share is named once, in the
	// list head, and only the lines priced another way say so.
	count, priced, common := map[string]int{}, 0, ""
	for _, l := range lines {
		if l.Priced {
			priced++
			count[l.Basis]++
			if count[l.Basis] > count[common] {
				common = l.Basis
			}
		}
	}
	if count[common]*2 < priced || priced < 2 {
		common = ""
	}
	for _, l := range lines {
		l.ShowBasis = l.Basis != common
		side := &got
		if l.Side == "Wanted" {
			side = &give
		}
		side.Lines = mergeRepeatedLine(side.Lines, l)
		side.Count++
	}
	var out []panelSide
	for _, s := range []panelSide{got, give} {
		if len(s.Lines) > 0 {
			out = append(out, s)
		}
	}
	return out, common
}

// mergeRepeatedLine adds l to lines, folding it into an earlier
// line of the same item priced the same way (a fitted ship's five
// launchers read as one line of five; ten copies with the same ME,
// TE and runs as one line of ten). Abyssal items, each its own
// roll, and the reader's matched line keep their own rows.
func mergeRepeatedLine(lines []panelLine, l panelLine) []panelLine {
	plain := func(x panelLine) bool {
		return x.Abyssal == nil && x.AbItemID == 0 && !x.Matched
	}
	if plain(l) {
		for i := range lines {
			m := &lines[i]
			if plain(*m) && m.TypeID == l.TypeID && m.BPNote == l.BPNote && m.Basis == l.Basis && m.BasisNote == l.BasisNote && m.Priced == l.Priced {
				m.QtyNum += l.QtyNum
				m.QtyText = esi.FormatInt(m.QtyNum)
				if m.Priced {
					m.ValueNum += l.ValueNum
					m.ValueTitle = formatFullISK(m.ValueNum)
					if m.FullValue {
						m.Value = m.ValueTitle
					} else {
						m.Value = formatShortISK(m.ValueNum)
					}
				}
				return lines
			}
		}
	}
	return append(lines, l)
}

// telemetryView is one abyssal line's mutaplasmid card:
// the item it belongs to, its stored estimate
// range and every rolled attribute that moved. A contract
// carries one per abyssal line; the line's roll tag picks
// which one shows.
type telemetryView struct {
	ItemID   int64               // the physical item ID, 0 when unknown
	Name     string              // the mutated module's name
	RollTag  string              // "Roll 86/100", "" when unscored
	EstRange string              // "180.0M – 240.0M ISK", "" when no range is stored
	Rolls    itemsheet.RollsView // the rolls with their band bars
	// Full is the contract page's card: every roll (not only
	// the ones that moved) and the stored panel's words.
	Full  bool
	Panel *abyssalPanel
}

// panelView is one contract's appraisal cards: the
// inspector over the search list, and the contract page's
// own copy. The line appraisal, the deal execution summary
// and one mutaplasmid card per abyssal line. Built from the
// same stored reads as the detail page -- nothing is
// computed here that the detail page would not show.
type panelView struct {
	ContractID  int64
	Title       string // the contract's own title, "" when it has none
	TypeLabel   string // "Item exchange" | "Auction" | "Courier"
	IssuerText  string // "Issuer One (Pilot)"
	SourceLabel string // the valuation source the appraisal stands on
	StateNote   string
	Lines       []panelLine
	// Sides is the contract page's item list: the offered lines,
	// then the wanted ones, each under its heading.
	Sides []panelSide
	// CommonBasis is the value source most of the page's priced
	// lines share, named once in the list head; "" when none does.
	CommonBasis string
	Telemetry   []telemetryView // one per abyssal line that carries rolls or a range
	// Full marks the contract page's use of the cards (every
	// roll and the estimate's words on each telemetry card,
	// and no summary card: the page's head carries it).
	Full bool
	// Inspector marks the search list's inspector: the full
	// abyssal stats like Full, and the deal summary and the
	// contract actions beside them, which Full leaves to the
	// page. CloseHref returns to the list with no pick.
	Inspector bool
	CloseHref string
	// The execution summary (the right card when there is
	// no telemetry): the effective ask, our value, and the
	// spread between them where both are honestly known. A
	// courier's are its reward and its collateral.
	Courier          bool
	SumAsking        string
	SumAskingTitle   string
	SumValue         string // cost to buy the offered items on the market (the estimated value before that is stored)
	SumValueTitle    string
	SumEstValue      string // the offered items' estimated value, beside the cost to buy
	SumEstValueTitle string
	SumSpread        string // "930.0M ISK (16.7%)", "" when not computable
	SumSpreadTitle   string
	SumSpreadNeg     bool // the spread is a shortfall, painted in the negative tone
	CopyText         string
}

// pinSearch is the item context of the search that led
// to a panel: the typed item text, an exact type (item
// pages deep-link it), and the side the search matched.
// The panel request carries it from the results page's
// own URL; the pin is decided here, server-side, with
// the same matching the search SQL runs.
type pinSearch struct {
	ItemQ      string
	ItemTypeID int64
	ItemDir    string // offered | wanted | either
}

func (p pinSearch) active() bool { return p.ItemQ != "" || p.ItemTypeID > 0 }

func (p pinSearch) matches(l panelLine) bool {
	switch p.ItemDir {
	case "offered":
		if l.Side != "Offered" {
			return false
		}
	case "wanted":
		if l.Side != "Wanted" {
			return false
		}
	}
	if p.ItemTypeID > 0 {
		return l.TypeID == p.ItemTypeID
	}
	return strings.Contains(strings.ToLower(l.Name), strings.ToLower(p.ItemQ))
}

// pinMatchedLines moves the lines the item search
// matched to the head of the panel's list, marked
// Matched, every other line keeping its place -- the
// reader sees why this contract surfaced before anything
// else inside it. No item context, or no match, returns
// the list exactly as built.
func pinMatchedLines(lines []panelLine, pin pinSearch) []panelLine {
	if !pin.active() {
		return lines
	}
	var head, tail []panelLine
	for _, l := range lines {
		if pin.matches(l) {
			l.Matched = true
			head = append(head, l)
		} else {
			tail = append(tail, l)
		}
	}
	if len(head) == 0 {
		return lines
	}
	return append(head, tail...)
}

func (app *mod) buildPanelView(ctx context.Context, id int64, pin pinSearch) (*panelView, bool) {
	dv, ok := app.buildDetailView(ctx, id)
	if !ok {
		return nil, false
	}
	row, err := app.queries.GetPublicContract(ctx, id)
	if err != nil {
		return nil, false
	}
	return app.panelFromDetail(dv, row, pin, false, true), true
}

// panelFromDetail builds the appraisal cards from a built
// detail view: the inspector's (inspector, the full abyssal
// stats and the deal summary) and the contract page's
// (full, every roll and the estimate's words, no summary).
func (app *mod) panelFromDetail(dv *detailView, row db.PubContract, pin pinSearch, full, inspector bool) *panelView {
	id := dv.ContractID
	out := &panelView{ContractID: id, Title: dv.Title, TypeLabel: dv.TypeLabel,
		StateNote: dv.StateNote, Full: full, Inspector: inspector}
	// The inspector omits the private-cargo note: the
	// summary card already sets the courier's reward
	// against its collateral, so the empty appraisal
	// card needs no explanation. (The detail page,
	// which has no summary card, keeps the note.)
	if row.ItemsState == "private" {
		out.StateNote = ""
	}
	issuerKind := "Pilot"
	if dv.IssuerCorp {
		issuerKind = "Corporation"
	}
	out.IssuerText = fmt.Sprintf("%s (%s)", dv.IssuerName, issuerKind)

	tiers := map[string]bool{}
	addLines := func(lines []detailLine, side string) {
		for _, l := range lines {
			pl := panelLine{
				Name: l.Name, TypeID: l.TypeID, Qty: strconv.FormatInt(l.QtyNum, 10),
				Side: side, Group: l.Group, BPNote: l.Note, Abyssal: l.Abyssal,
				Priced: l.LineValue != "", QtyText: l.Qty, QtyNum: l.QtyNum, Blueprint: l.Blueprint, BPCopy: l.BPCopy,
			}
			if l.Abyssal != nil && l.Abyssal.HasScore {
				pl.RollTag = l.Abyssal.Rolled.ScoreTag()
			}
			if l.Abyssal != nil && l.ItemID > 0 {
				pl.Href = fmt.Sprintf("/items/abyssal/%d/", l.ItemID)
			}
			// Each abyssal line with rolls or a range gets its
			// own telemetry card, in line order.
			if a := l.Abyssal; a != nil && ((a.Rolled != nil && len(a.Rolled.Rows) > 0) || a.HasRange) {
				out.Telemetry = append(out.Telemetry, telemetryCard(l, pl.RollTag, full || inspector))
				pl.AbItemID = l.ItemID
			}
			pl.AbTier = l.Tier == module.AppraisalTierAbyssal
			// The basis phrase, in plain words: the
			// typical tier is the typical Jita price, the
			// abyssal model's lines price as the abyssal
			// typical (the card header credits the model
			// too), the copy corpus and the stored
			// estimates under their own words, the outside
			// aggregate named as itself, and an honest
			// blank where nothing priced the line.
			switch {
			case !pl.Priced:
				pl.BasisText = "Not priced"
				pl.BasisAmber = true
				pl.BasisNote = l.AskNote
			case l.Tier == module.AppraisalTierFallback:
				pl.BasisText = "Outside Aggregate Est: " + formatShortISK(l.LineValueNum)
				pl.BasisAmber = true
			case l.Tier == module.AppraisalTierCopyMedian:
				pl.BasisText = "Our copy median: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierCopyRunsEstimate:
				pl.BasisText = "Our copy estimate: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierResearchMedian:
				pl.BasisText = "Our research median: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierBlueprintFormula:
				pl.BasisText = "Our blueprint estimate: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierBuildCost:
				pl.BasisText = "Build cost: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierEstimate:
				pl.BasisText = "Estimated sell: " + formatShortISK(l.LineValueNum)
				pl.BasisNote = l.TierNote
			case l.Tier == module.AppraisalTierAbyssal:
				pl.BasisText = "Our abyssal estimate: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierWorth:
				pl.BasisText = "Forge estimated value: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFillBuy:
				pl.BasisText = "Forge Ask, depth-weighted: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFillSell:
				pl.BasisText = "Forge Bid, depth-weighted: " + formatShortISK(l.LineValueNum)
			case l.Tier == module.AppraisalTierFallback:
				pl.BasisText = "Fuzzwork aggregate: " + formatShortISK(l.LineValueNum)
			default:
				pl.BasisText = module.TierLabel(l.Tier, "Forge") + ": " + formatShortISK(l.LineValueNum)
			}
			if pl.Priced {
				shortVal := formatShortISK(l.LineValueNum)
				fullVal := formatFullISK(l.LineValueNum)
				pl.ValueNum = l.LineValueNum
				pl.Basis = strings.TrimSuffix(pl.BasisText, ": "+shortVal)
				pl.ValueTitle = fullVal
				pl.FullValue = full
				if full {
					pl.Value = fullVal
				} else {
					pl.Value = shortVal
				}
			} else {
				pl.Basis = pl.BasisText
			}
			if l.Tier != "" && l.Tier != module.AppraisalTierUnpriced {
				tiers[l.Tier] = true
			}
			out.Lines = append(out.Lines, pl)
		}
	}
	addLines(dv.Offered, "Offered")
	addLines(dv.Wanted, "Wanted")
	out.Lines = pinMatchedLines(out.Lines, pin)
	out.Sides, out.CommonBasis = panelSides(out.Lines, len(dv.Wanted) > 0)
	out.SourceLabel = panelSourceLabel(row.Type, tiers)

	// The execution summary: the effective cost (the reward
	// for a courier, the standing bid for an auction, else
	// the price -- plus a fully priced wanted side on an
	// exchange, the same cost the deal ratio judges), our
	// value where one is stored, and the spread over that
	// cost. A courier's summary sets its reward against
	// its collateral and shows no spread: collateral
	// minus reward is not a deal figure.
	effAsk := row.Price
	switch row.Type {
	case "courier":
		effAsk, out.Courier = row.Reward, true
		out.SumValue, out.SumValueTitle = formatShortISK(row.Collateral), formatFullISK(row.Collateral)
	case "auction":
		if dv.HasTopBid {
			effAsk = dv.TopBidNum
		}
	}
	// The full cost the buyer hands over: the ask plus the
	// valued wanted side. A wanted side that is not fully
	// priced leaves the true cost unknowable, so the asking
	// line falls back to the ISK alone and no spread shows
	// rather than one that omits real cost.
	// The deal measure is the cost to buy the same items on the market
	// (offered_cost; the estimated value before it is stored).
	offered, wantValue := row.OfferedValue, row.WantValue
	hasCost := row.OfferedCost.Valid && row.OfferedCost.Float64 > 0
	if hasCost {
		offered = row.OfferedCost.Float64
		if row.WantCost.Valid {
			wantValue = row.WantCost.Float64
		}
	}
	cost, costKnown := effAsk, true
	if row.Type != "courier" && len(dv.Wanted) > 0 {
		for _, l := range dv.Wanted {
			if l.LineValue == "" {
				costKnown = false
				break
			}
		}
		if costKnown {
			cost += wantValue
		}
	}
	if costKnown {
		out.SumAsking, out.SumAskingTitle = formatShortISK(cost), formatFullISK(cost)
	} else {
		out.SumAsking, out.SumAskingTitle = formatShortISK(effAsk), formatFullISK(effAsk)
	}
	if row.Type != "courier" && row.PricedAt.Valid && row.PricedLines > 0 {
		out.SumValue, out.SumValueTitle = formatShortISK(offered), formatFullISK(offered)
		if hasCost {
			out.SumEstValue, out.SumEstValueTitle = formatShortISK(row.OfferedValue), formatFullISK(row.OfferedValue)
		}
		if costKnown && offered != cost {
			// The spread runs both ways: a value under
			// the cost is a shortfall, signed and painted
			// in the negative tone, never quietly dropped.
			spread := offered - cost
			figure := formatShortISK(spread)
			fullFig := formatFullISK(spread)
			if spread < 0 {
				figure = "-" + formatShortISK(-spread)
				fullFig = "-" + formatFullISK(-spread)
				out.SumSpreadNeg = true
			}
			out.SumSpreadTitle = fullFig
			if offered > 0 {
				out.SumSpread = fmt.Sprintf("%s (%.1f%%)", figure, spread/offered*100)
			} else {
				out.SumSpread = figure
			}
		}
	}

	label := row.Title
	if label == "" {
		label = dv.TypeLabel
	}
	out.CopyText = contractCopyText(row.RegionID, row.ContractID, label)
	return out
}

// telemetryCard builds one abyssal line's mutaplasmid card:
// the same stored rolls the detail page renders, every roll
// the mutaplasmid carries (Rolled.Full, unchanged ones
// included) with the panel's estimate and notes. The
// inspector and the contract page share the full card.
func telemetryCard(l detailLine, rollTag string, full bool) telemetryView {
	a := l.Abyssal
	tv := telemetryView{ItemID: l.ItemID, Name: l.Name, RollTag: rollTag, Full: full}
	if full {
		tv.Panel = a
	}
	if a.HasRange {
		low := strings.TrimSuffix(formatShortISK(a.EstLowNum), " ISK")
		tv.EstRange = low + " – " + formatShortISK(a.EstHighNum)
	}
	tv.Rolls = a.Rolled.Full()
	return tv
}

// panelSourceLabel names the valuation source the panel
// header credits, from the tiers the contract's lines were
// priced under: our own sweep heads the list, then the
// copy corpus, the abyssal model (credited on its own when
// no swept typical stands beside it), stored estimates,
// and the outside aggregate. A courier's appraisal is its
// hauling rate.
func panelSourceLabel(contractType string, tiers map[string]bool) string {
	if contractType == "courier" {
		return "Route Hauling Rate"
	}
	var parts []string
	hubPriced := module.IsHubTierIn(tiers)
	if hubPriced {
		parts = append(parts, "Forge Sweep")
	}
	if tiers[module.AppraisalTierCopyMedian] || tiers[module.AppraisalTierCopyRunsEstimate] {
		parts = append(parts, "Copy Medians")
	}
	if tiers[module.AppraisalTierResearchMedian] {
		parts = append(parts, "Research Medians")
	}
	if tiers[module.AppraisalTierBlueprintFormula] {
		parts = append(parts, "Blueprint Estimates")
	}
	if tiers[module.AppraisalTierAbyssal] && !hubPriced {
		parts = append(parts, "Abyssal Neural Model")
	}
	if tiers[module.AppraisalTierEstimate] {
		parts = append(parts, "Stored Estimates")
	}
	if tiers[module.AppraisalTierFallback] {
		parts = append(parts, "Outside Aggregate")
	}
	return strings.Join(parts, " + ")
}

// pinFromQuery reads the item context out of a search URL:
// the typed item text, an exact type, and the side.
func pinFromQuery(q url.Values) pinSearch {
	pin := pinSearch{ItemQ: strings.TrimSpace(q.Get("q_item")), ItemDir: "either"}
	if v, err := strconv.ParseInt(strings.TrimSpace(q.Get("item_type")), 10, 64); err == nil && v > 0 {
		pin.ItemTypeID = v
	}
	switch q.Get("item_dir") {
	case "offered", "wanted":
		pin.ItemDir = q.Get("item_dir")
	}
	return pin
}

// handleContractPanel answers a row pick: the inspector pane
// alone (aside and scrim), rendered without the base layout
// or the results list. The list page's query rides along so
// the pane can pin the line the search matched and its close
// link returns to the same filtered view. Stored reads
// only, one contract per fetch.
func (app *mod) handleContractPanel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	view, ok := app.buildPanelView(ctx, id, pinFromQuery(q))
	if !ok {
		http.NotFound(w, r)
		return
	}
	view.CloseHref = searchHref(q, map[string]string{"pick": ""})
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	data.ContractPanel = view
	app.deps.RenderFragmentStatus(w, http.StatusOK, "contract_search.html", "contractpanel", data)
}

func (app *mod) buildDetailView(ctx context.Context, contractID int64) (*detailView, bool) {
	c, err := app.queries.GetPublicContract(ctx, contractID)
	if err != nil {
		return nil, false
	}
	now := time.Now().UTC()
	v := &detailView{Found: true, ContractID: contractID, Title: c.Title, Days: c.DaysToComplete}
	switch c.Type {
	case "auction":
		v.TypeLabel = "Auction"
	case "courier":
		v.TypeLabel = "Courier"
	default:
		v.TypeLabel = "Item exchange"
	}
	if reg, err := app.queries.GetSDERegion(ctx, c.RegionID); err == nil && reg.Name != "" {
		v.RegionName = reg.Name
	} else {
		v.RegionName = fmt.Sprintf("Region #%d", c.RegionID)
	}
	memo := map[int64]module.PlaceRef{}
	v.Location = app.deps.LinkPlaceMemo(ctx, memo, c.StartLocationID, app.deps.EconLocationTitle(ctx, c.StartLocationID))
	endLoc := int64(0)
	if c.Type == "courier" {
		endLoc = c.EndLocationID
		v.Dropoff = app.deps.LinkPlaceMemo(ctx, memo, c.EndLocationID, app.deps.EconLocationTitle(ctx, c.EndLocationID))
		v.HasRoute = true
		v.Reward = esi.FormatISK(c.Reward)
		v.Collateral = esi.FormatISK(c.Collateral)
		v.Volume = fmt.Sprintf("%s m3", esi.FormatInt(int64(c.Volume)))
	}
	pubStructs, pubKnown := app.publicStructureSet(ctx, c.StartLocationID, endLoc)
	v.LocationIsStructure, v.LocationNotPublic = structureNotice(c.StartLocationID, endLoc, c.Type == "courier", pubStructs, pubKnown)
	v.IssuedNote = humanize.Moment(c.DateIssued) + " (" + app.deps.AgeText(c.DateIssued) + ")"
	v.ExpiresNote = humanize.Moment(c.DateExpired) + " (" + countdownText(c.DateExpired, now) + " left)"
	v.LastSeenNote = "Last seen by our sweep " + app.deps.AgeText(c.LastSeen)

	// Issuer block: the issuing character, and the
	// corporation when the contract is for one.
	if name := app.deps.DisplayCharacter(ctx, c.IssuerID); name != "" {
		v.IssuerName = name
	} else {
		v.IssuerName = fmt.Sprintf("Character #%d", c.IssuerID)
	}
	v.IssuerID = c.IssuerID
	if c.ForCorporation || c.IssuerCorporationID > 0 {
		v.HasCorp = true
		v.CorpID = c.IssuerCorporationID
		v.IssuerCorp = c.ForCorporation
		if name := app.deps.CorpDisplayName(ctx, c.IssuerCorporationID); name != "" {
			v.CorpName = name
		} else {
			v.CorpName = fmt.Sprintf("Corporation #%d", c.IssuerCorporationID)
		}
	}

	switch c.Type {
	case "auction":
		v.PriceLabel = "Starting price"
		v.Price = esi.FormatISK(c.Price)
		if c.Buyout > 0 {
			v.Buyout = esi.FormatISK(c.Buyout)
		}
	case "courier":
		v.PriceLabel = "Reward"
		v.Price = esi.FormatISK(c.Reward)
	default:
		v.PriceLabel = "Asking price"
		v.Price = esi.FormatISK(c.Price)
	}

	// Lines and appraisal.
	switch c.ItemsState {
	case "private":
		v.StateNote = "Courier cargo is private. The game does not publish what a courier contract carries, so there is no contents list to show."
	case "pending":
		v.StateNote = "Our sweep has the contract but has not gathered its contents yet."
	case "parked":
		v.StateNote = "Our sweep could not read this contract's contents list, so there is no contents list to show."
	case "gone":
		v.StateNote = "The contents list is no longer available."
	}
	items, err := app.queries.ListPublicContractItems(ctx, contractID)
	if err != nil {
		logging.Errorf("contract detail: items %d: %v", contractID, err)
		items = nil
	}
	// Abyssal membership for the singleton lines, in one read.
	var abyssal map[int64]db.AbyssalItem
	{
		var itemIDs []int64
		for _, it := range items {
			if it.ItemID.Valid {
				itemIDs = append(itemIDs, it.ItemID.Int64)
			}
		}
		if len(itemIDs) > 0 {
			rows, err := app.queries.ListAbyssalItemsByIDs(ctx, itemIDs)
			if err != nil {
				logging.Errorf("contract detail: abyssal %d: %v", contractID, err)
			}
			abyssal = map[int64]db.AbyssalItem{}
			for _, row := range rows {
				abyssal[row.ItemID] = row
			}
		}
	}
	var abTypeFits map[int64]db.AbyssalTypeFit
	var abFamFits map[string]db.AbyssalFamilyFit
	if len(abyssal) > 0 {
		typeIDSet := map[int64]bool{}
		famSet := map[string]bool{}
		var abTypeIDs []int64
		var abFams []string
		for _, ab := range abyssal {
			if ab.TypeID > 0 && !typeIDSet[ab.TypeID] {
				typeIDSet[ab.TypeID] = true
				abTypeIDs = append(abTypeIDs, ab.TypeID)
			}
			if ab.Family != "" && !famSet[ab.Family] {
				famSet[ab.Family] = true
				abFams = append(abFams, ab.Family)
			}
		}
		abTypeFits = map[int64]db.AbyssalTypeFit{}
		if len(abTypeIDs) > 0 {
			if rows, err := app.queries.ListAbyssalTypeFitsByIDs(ctx, abTypeIDs); err == nil {
				for _, r := range rows {
					abTypeFits[r.TypeID] = r
				}
			} else if ctx.Err() == nil {
				logging.Errorf("contract detail: abyssal type fits %d: %v", contractID, err)
			}
		}
		abFamFits = map[string]db.AbyssalFamilyFit{}
		if len(abFams) > 0 {
			if rows, err := app.queries.ListAbyssalFamilyFitsByNames(ctx, abFams); err == nil {
				for _, r := range rows {
					abFamFits[r.Family] = r
				}
			} else if ctx.Err() == nil {
				logging.Errorf("contract detail: abyssal family fits %d: %v", contractID, err)
			}
		}
	}
	itemTypeIDs := make([]int64, 0, len(items))
	seenType := map[int64]bool{}
	for _, it := range items {
		if !seenType[it.TypeID] {
			seenType[it.TypeID] = true
			itemTypeIDs = append(itemTypeIDs, it.TypeID)
		}
	}
	// The SDE group each line's type sits in, in one read:
	// the contract page's line sub names it.
	groups := map[int64]string{}
	if grows, err := app.queries.ListTypeGroupNames(ctx, itemTypeIDs); err == nil {
		for _, row := range grows {
			groups[row.TypeID] = row.Name
		}
	}
	// Unified blueprint valuation notes for any blueprint-priced lines,
	// read once per render through GetBlueprintPrices.
	var bpPrices map[pricing.BlueprintKey]pricing.ItemPrice
	{
		var bpKeys []pricing.BlueprintKey
		for _, it := range items {
			switch it.PriceTier {
			case module.AppraisalTierCopyMedian,
				module.AppraisalTierCopyRunsEstimate,
				module.AppraisalTierResearchMedian,
				module.AppraisalTierBlueprintFormula:
				if k, ok := blueprintKeyForContractItem(it); ok {
					bpKeys = append(bpKeys, k)
				}
			}
		}
		if len(bpKeys) > 0 {
			var err error
			bpPrices, err = app.deps.GetBlueprintPrices(ctx, bpKeys)
			if err != nil {
				logging.Errorf("contract detail: blueprint prices %d: %v", contractID, err)
			}
		}
	}
	pricedWanted := 0
	for _, it := range items {
		line := app.detailLine(ctx, it, abyssal, abTypeFits, abFamFits, bpPrices, groups)
		if it.IsIncluded {
			v.Offered = append(v.Offered, line)
		} else {
			v.Wanted = append(v.Wanted, line)
			if it.PriceTier != "" && it.PriceTier != module.AppraisalTierUnpriced {
				pricedWanted++
			}
		}
	}
	if c.PricedAt.Valid {
		v.AppraisedNote = "Appraised " + humanize.Moment(c.PricedAt.Time)
		v.TierMix = tierMixLabel(c.TierMix)
		if c.TotalLines > 0 {
			v.OfferedValue = esi.FormatISK(c.OfferedValue)
		}
		if c.WantValue > 0 {
			v.WantValue = esi.FormatISK(c.WantValue)
		}
		if c.OfferedBuy.Valid && c.OfferedBuy.Float64 > 0 {
			hasMarketOffered, hasNonMarketOffered := false, false
			for _, l := range v.Offered {
				if isMarketBookTier(l.Tier) {
					hasMarketOffered = true
				} else if l.Tier != "" {
					hasNonMarketOffered = true
				}
			}
			if hasMarketOffered {
				v.OfferedBuy = esi.FormatISK(c.OfferedBuy.Float64)
				if hasNonMarketOffered {
					v.OfferedBuyLabel = "Instant sale (market items)"
				} else {
					v.OfferedBuyLabel = "Instant sale"
				}
			}
		}
		if c.WantBuy.Valid && c.WantBuy.Float64 > 0 {
			v.WantBuy = esi.FormatISK(c.WantBuy.Float64)
		}
		if c.OfferedCost.Valid && c.OfferedCost.Float64 > 0 {
			v.OfferedCost = esi.FormatISK(c.OfferedCost.Float64)
		}
		var cov []string
		if c.TotalLines > 0 {
			cov = append(cov, fmt.Sprintf("offered side priced %d of %d lines", c.PricedLines, c.TotalLines))
		}
		if len(v.Wanted) > 0 {
			cov = append(cov, fmt.Sprintf("wanted side priced %d of %d lines", pricedWanted, len(v.Wanted)))
		}
		v.CoverageNote = strings.Join(cov, " · ")
		if c.DealRatio.Valid {
			pct := int(c.DealRatio.Float64*100 + 0.5)
			if pct > 100 {
				v.DealNote = fmt.Sprintf("Asking %d%% above what the items cost to buy now", pct-100)
			} else {
				v.DealNote = fmt.Sprintf("Asking %d%% of what the items cost to buy now", pct)
			}
			if c.DealRatio.Float64 <= DealMaxRatio {
				if pricing.IsStrongDealEvidence(c.DealEvidence) {
					v.IsDeal = true
				} else if note := dealEvidenceNote(c.DealEvidence); note != "" {
					v.IsEstimatedDeal = true
					v.DealEvidenceNote = note
				}
			}
		}
	}

	// Auction bids.
	if c.Type == "auction" {
		bids, err := app.queries.ListPublicContractBids(ctx, contractID)
		if err != nil {
			logging.Errorf("contract detail: bids %d: %v", contractID, err)
		}
		slices.SortFunc(bids, func(a, b db.PubContractBid) int {
			return cmp.Or(cmp.Compare(b.Amount, a.Amount), b.DateBid.Compare(a.DateBid))
		})
		v.BidCount = int64(len(bids))
		for _, b := range bids {
			v.Bids = append(v.Bids, bidRow{
				Amount: esi.FormatISK(b.Amount),
				When:   humanize.Moment(b.DateBid) + " (" + app.deps.AgeText(b.DateBid) + ")",
			})
		}
		if len(bids) > 0 {
			v.TopBid = esi.FormatISK(bids[0].Amount)
			v.TopBidNum = bids[0].Amount
			v.HasTopBid = true
		}
	}

	v.ViewInGame = app.viewInGameState(ctx)
	return v, true
}

// publicStructureSet looks up which of the given player structure IDs
// appear in public_structures in one batched read.
func (app *mod) publicStructureSet(ctx context.Context, ids ...int64) (map[int64]bool, bool) {
	seen := map[int64]bool{}
	var query []int64
	for _, id := range ids {
		if module.IsStructureID(id) && !seen[id] {
			seen[id] = true
			query = append(query, id)
		}
	}
	if len(query) == 0 {
		return nil, false
	}
	rows, err := app.queries.ListPublicStructureIDsIn(ctx, query)
	if err != nil {
		logging.Errorf("contracts: public structures lookup: %v", err)
		return nil, false
	}
	out := make(map[int64]bool, len(rows))
	for _, id := range rows {
		out[id] = true
	}
	return out, true
}

func structureNotice(startID, endID int64, isCourier bool, pub map[int64]bool, pubKnown bool) (isStruct, notPublic bool) {
	startStruct := module.IsStructureID(startID)
	endStruct := isCourier && module.IsStructureID(endID)
	isStruct = startStruct || endStruct
	if !isStruct || !pubKnown {
		return isStruct, false
	}
	notPublic = (startStruct && !pub[startID]) || (endStruct && !pub[endID])
	return isStruct, notPublic
}

func blueprintKeyForContractItem(it db.PubContractItem) (pricing.BlueprintKey, bool) {
	var me, te int16
	if it.MaterialEfficiency.Valid {
		me = int16(it.MaterialEfficiency.Int64)
	}
	if it.TimeEfficiency.Valid {
		te = int16(it.TimeEfficiency.Int64)
	}
	if it.IsBlueprintCopy {
		if !it.Runs.Valid || it.Runs.Int64 <= 0 {
			return pricing.BlueprintKey{}, false
		}
		return pricing.BlueprintKey{
			TypeID: int32(it.TypeID),
			IsCopy: true,
			Runs:   int32(min(it.Runs.Int64, math.MaxInt32)),
			ME:     me,
			TE:     te,
		}, true
	}
	if me > 0 || te > 0 {
		return pricing.BlueprintKey{
			TypeID: int32(it.TypeID),
			IsCopy: false,
			Runs:   0,
			ME:     me,
			TE:     te,
		}, true
	}
	return pricing.BlueprintKey{}, false
}

func (app *mod) detailLine(ctx context.Context, it db.PubContractItem, abyssal map[int64]db.AbyssalItem, abTypeFits map[int64]db.AbyssalTypeFit, abFamFits map[string]db.AbyssalFamilyFit, bpPrices map[pricing.BlueprintKey]pricing.ItemPrice, groups map[int64]string) detailLine {
	line := detailLine{
		Name:   app.deps.TypeNameOrID(ctx, it.TypeID),
		TypeID: it.TypeID,
		Qty:    esi.FormatInt(it.Quantity),
		QtyNum: it.Quantity,
		Group:  groups[it.TypeID],
		Note:   blueprintNote(it),
	}
	line.Blueprint, line.BPCopy = it.MaterialEfficiency.Valid, it.IsBlueprintCopy
	if it.ItemID.Valid {
		line.ItemID = it.ItemID.Int64
	}
	if it.PriceTier != "" {
		line.Tier = it.PriceTier
		if it.LineValue.Valid {
			line.LineValueNum = it.LineValue.Float64
		}
		line.TierLabel = tierLabel(it.PriceTier)
		if it.UnitPrice.Valid {
			line.UnitPrice = esi.FormatISK(it.UnitPrice.Float64)
		}
		if it.LineValue.Valid {
			line.LineValue = esi.FormatISK(it.LineValue.Float64)
		}
		if it.PriceAsof.Valid && !it.PriceAsof.Time.IsZero() {
			line.TierNote = "as of " + app.deps.AgeText(it.PriceAsof.Time)
		}
		switch it.PriceTier {
		case module.AppraisalTierCopyMedian,
			module.AppraisalTierCopyRunsEstimate,
			module.AppraisalTierResearchMedian,
			module.AppraisalTierBlueprintFormula:
			if k, ok := blueprintKeyForContractItem(it); ok {
				if bp, ok := bpPrices[k]; ok && bp.Note != "" {
					if line.TierNote != "" {
						line.TierNote = bp.Note + " · " + line.TierNote
					} else {
						line.TierNote = bp.Note
					}
				}
			}
		case module.AppraisalTierEstimate:
			if basis := app.deps.EstimateBasis(ctx, it.TypeID); basis != "" {
				if line.TierNote != "" {
					line.TierNote = basis + " · " + line.TierNote
				} else {
					line.TierNote = basis
				}
			}
		}
	}
	if it.ItemID.Valid {
		if ab, ok := abyssal[it.ItemID.Int64]; ok {
			line.Abyssal = app.abyssalPanelWithFits(ctx, ab, abTypeFits, abFamFits)
		}
	}
	if line.LineValue == "" && line.Abyssal == nil {
		if asks, ok := app.deps.AskEvidence(ctx, it.TypeID); ok {
			line.AskNote = asks.Note()
		}
	}
	return line
}

// abyssalTypeFitFresh reports whether a stored per-type fit row is still fresh
// relative to its family fit row (matching fingerprint when both are present,
// and not trailing a newer family refit by more than 24h).
func abyssalTypeFitFresh(tf db.AbyssalTypeFit, ff db.AbyssalFamilyFit, hasFF bool) bool {
	if !hasFF {
		return true
	}
	if ff.ModelFingerprint != "" && tf.ModelFingerprint != "" && tf.ModelFingerprint != ff.ModelFingerprint {
		return false
	}
	if !ff.FittedAt.IsZero() && !tf.FittedAt.IsZero() && ff.FittedAt.Sub(tf.FittedAt) > 24*time.Hour {
		return false
	}
	return true
}

// abyssalPanel builds a mutated item's display from its
// stored row: every attribute its mutaplasmid rolled, with its value, the
// source module's base value, which way the roll went, and
// where the roll sits in the band its mutaplasmid could
// produce -- then the stored score and estimate with their
// spread, basis and cap, all computed by core's scoring pass
// and read here as they stand. The source module's own price
// rides along as context only.
func (app *mod) abyssalPanel(ctx context.Context, ab db.AbyssalItem) *abyssalPanel {
	return app.abyssalPanelWithFits(ctx, ab, nil, nil)
}

func (app *mod) abyssalPanelWithFits(ctx context.Context, ab db.AbyssalItem, preTypeFits map[int64]db.AbyssalTypeFit, preFamFits map[string]db.AbyssalFamilyFit) *abyssalPanel {
	panel := &abyssalPanel{
		SourceName:    app.deps.TypeNameOrID(ctx, ab.SourceTypeID),
		SourceTypeID:  ab.SourceTypeID,
		MutatorName:   app.deps.TypeNameOrID(ctx, ab.MutatorTypeID),
		MutatorTypeID: ab.MutatorTypeID,
	}
	// The rolls, derived figures and score through the shared model
	// (itemsheet.LoadRolled): only the attributes the mutaplasmid
	// moves, or for an item not yet scored the ones that differ from
	// its source module, each with its kind, base, change and band.
	rolled := itemsheet.LoadRolled(ctx, app.queries, []db.AbyssalItem{ab}, nil)[ab.ItemID]
	if rolled == nil {
		logging.Errorf("contract detail: abyssal attributes %d could not be read", ab.ItemID)
		return panel
	}
	rolled.SourceName, rolled.MutatorName = panel.SourceName, panel.MutatorName
	panel.Rolled = rolled
	if rolled.HasScore {
		panel.HasScore = true
		panel.ScoreText = rolled.ScoreText()
	}
	pcts := itemsheet.ParsePercentiles(ab.Percentiles)
	names := map[int64]db.ListSDEAttributeTypesByIDsRow{}
	if ab.CapAttributeID > 0 {
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, []int64{ab.CapAttributeID}); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = row
			}
		}
	}
	if ab.ScoredAt.Valid {
		panel.ScoredNote = "Scored " + app.deps.AgeText(ab.ScoredAt.Time)
	}
	if ab.EstValue.Valid {
		panel.HasEstimate = true
		panel.Estimate = strings.TrimSuffix(formatShortISK(ab.EstValue.Float64), " ISK")
		if ab.EstLow.Valid {
			panel.EstLow = strings.TrimSuffix(formatShortISK(ab.EstLow.Float64), " ISK")
			panel.EstLowNum = ab.EstLow.Float64
		}
		if ab.EstHigh.Valid {
			panel.EstHigh = strings.TrimSuffix(formatShortISK(ab.EstHigh.Float64), " ISK")
			panel.EstHighNum = ab.EstHigh.Float64
		}
		panel.HasRange = ab.EstLow.Valid && ab.EstHigh.Valid
		switch ab.EstBasis {
		case "ladder":
			panel.BasisLabel = app.ladderBasisLabel(ctx, ab)
		case "learned":
			panel.BasisLabel = "priced by the learned stat model from clean listings and sales"
		case "corpus":
			if ab.EstScope == "module" {
				panel.BasisLabel = fmt.Sprintf("from %d current and recent listings of this module", ab.EstComps)
			} else {
				panel.BasisLabel = fmt.Sprintf("from %d current and recent listings of similar modules", ab.EstComps)
			}
		case "curve":
			panel.BasisLabel = "score curve (few listings)"
		case "prior":
			panel.BasisLabel = "the base module's price and the rolls alone"
		}
	} else if ab.Score.Valid {
		panel.NoEstimate = "No estimate: the base module has no price of its own and too few listings of its kind exist to price the rolls against, so this item shows its rolls and score without an ISK figure rather than a guess."
	} else if len(pcts) > 0 {
		panel.NoEstimate = "Not scored: this family has no scoring weights yet, so the item shows its rolls and where each one sits in its range, with no score and no ISK figure."
	}
	if ab.CapAttributeID > 0 {
		name := ""
		if at, ok := names[ab.CapAttributeID]; ok {
			name = at.Name
		}
		name = capAttrDisplayName(ab.CapAttributeID, name)
		if ab.CapKind == "fitting" {
			panel.CapNote = fmt.Sprintf("Held back by: %s. A fitting cost that far above the base module's makes the module hard to fit at all, so the score and the estimate are capped no matter how well the rest rolled.", name)
		} else {
			panel.CapNote = fmt.Sprintf("Held back by: %s. That roll is one this module is bought for, and it landed near the bottom of its range, so the score and the estimate are capped no matter how well the rest rolled.", name)
		}
	}
	if ab.RecreationCost.Valid && ab.RecreationAttempts.Valid {
		panel.Recreation = fmt.Sprintf("Rolling another this good takes about %s attempts on average on the cheapest reachable base and mutaplasmid, around %s ISK at current prices after reselling the misses.",
			formatAttempts(ab.RecreationAttempts.Float64), esi.FormatISK(ab.RecreationCost.Float64))
	}
	if ab.EstValue.Valid && ab.Family != "" {
		var ff db.AbyssalFamilyFit
		var hasFF bool
		if preFamFits != nil {
			ff, hasFF = preFamFits[ab.Family]
		} else if row, err := app.queries.GetAbyssalFamilyFit(ctx, ab.Family); err == nil {
			ff = row
			hasFF = true
		}
		var fit db.AbyssalFamilyFit
		var hasFit bool
		var perType bool
		if ab.TypeID > 0 {
			var tf db.AbyssalTypeFit
			var hasTF bool
			if preTypeFits != nil {
				tf, hasTF = preTypeFits[ab.TypeID]
			} else {
				row, err := app.queries.GetAbyssalTypeFit(ctx, ab.TypeID)
				if err == nil {
					tf = row
					hasTF = true
				} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
					logging.Errorf("contracts: abyssal type fit lookup %d: %v", ab.TypeID, err)
				}
			}
			if hasTF && (tf.UseModel || (tf.Comps >= 40 && tf.HoldoutN > 0)) && abyssalTypeFitFresh(tf, ff, hasFF) {
				fit = db.AbyssalFamilyFit{
					Family:           tf.Family,
					Comps:            tf.Comps,
					NEff:             tf.NEff,
					HoldoutN:         tf.HoldoutN,
					SalesN:           tf.SalesN,
					MaeLadder:        tf.MaeLadder,
					MaeModel:         tf.MaeModel,
					BiasModel:        tf.BiasModel,
					UseModel:         tf.UseModel,
					FittedAt:         tf.FittedAt,
					ModelFingerprint: tf.ModelFingerprint,
					HoldoutSalesN:    tf.HoldoutSalesN,
					MaeSales:         tf.MaeSales,
					BiasSales:        tf.BiasSales,
				}
				hasFit = true
				perType = true
			}
		}
		if !hasFit && hasFF {
			fit = ff
			hasFit = true
		}
		if hasFit {
			trainedAge := ""
			if !fit.FittedAt.IsZero() {
				trainedAge = app.deps.AgeText(fit.FittedAt)
			}
			scoredAge := ""
			if ab.ScoredAt.Valid {
				scoredAge = app.deps.AgeText(ab.ScoredAt.Time)
			}
			panel.ModelStats = buildAbyssalModelStats(
				fit,
				ab.EstValue.Float64,
				ab.EstValue.Valid,
				trainedAge,
				scoredAge,
				ab.RescoreRequestedAt.Valid,
				perType,
			)
		}
	}
	// Source context: what the unmutated module prices at
	// through the same house order. Display only.
	if res, err := app.deps.AppraiseLines(ctx, []module.AppraisalLine{
		{TypeID: ab.SourceTypeID, Quantity: 1, Included: true},
	}); err == nil && len(res.Lines) == 1 && res.Lines[0].Priced {
		panel.ContextPrice = esi.FormatISK(res.Lines[0].UnitPrice)
		panel.ContextTier = tierLabel(res.Lines[0].Tier)
	}
	return panel
}

// ladderBasisLabel words a ladder estimate: where the item sits
// among its family's ordinary modules, by name, and the market
// factor when listings moved it.
func (app *mod) ladderBasisLabel(ctx context.Context, ab db.AbyssalItem) string {
	name := func(id int64) string { return app.deps.TypeNameOrID(ctx, id) }
	var out string
	switch {
	case ab.EstScope == "between" && ab.LadderLoTypeID > 0 && ab.LadderHiTypeID == -1:
		// An older valuation, still stored, whose upper rung is a perfect roll.
		out = fmt.Sprintf("past %s, the strongest ordinary module of its kind, priced toward what a perfect roll would cost to make", name(ab.LadderLoTypeID))
	case ab.EstScope == "between" && ab.LadderLoTypeID > 0 && ab.LadderHiTypeID > 0:
		out = fmt.Sprintf("placed between %s and %s on the ladder of ordinary modules", name(ab.LadderLoTypeID), name(ab.LadderHiTypeID))
	case ab.EstScope == "above" && ab.LadderLoTypeID > 0:
		out = fmt.Sprintf("above %s, the strongest ordinary module of its kind", name(ab.LadderLoTypeID))
	case ab.EstScope == "below" && ab.LadderHiTypeID > 0:
		out = fmt.Sprintf("below %s, the weakest ordinary module of its kind", name(ab.LadderHiTypeID))
	case ab.LadderLoTypeID > 0 || ab.LadderHiTypeID > 0:
		id := ab.LadderLoTypeID
		if id == 0 {
			id = ab.LadderHiTypeID
		}
		out = fmt.Sprintf("measured against %s, the only priced module of its kind", name(id))
	default:
		out = "placed on the ladder of ordinary modules"
	}
	switch {
	case ab.MarketBasis == "learned":
		if ab.LadderLoTypeID <= 0 && ab.LadderHiTypeID <= 0 {
			return "priced by the learned stat model from clean listings and sales"
		}
		return "priced by the learned stat model from clean listings and sales; ordinary ladder " + out
	case math.Abs(ab.MarketCalib-1) >= 0.01:
		out += fmt.Sprintf("; clean contract listings adjust it ×%.2f", ab.MarketCalib)
	}
	return out
}

// formatAttempts words an expected-attempts figure:
// whole numbers once they are big, one decimal while small.
func formatAttempts(v float64) string {
	if v >= 100 {
		return esi.FormatInt(int64(v + 0.5))
	}
	if v >= 10 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// formatAttrValue renders a dogma attribute value compactly:
// integers whole, fractions to two places.
func formatAttrValue(v float64) string {
	if v == float64(int64(v)) {
		return esi.FormatInt(int64(v))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

// viewInGameState works out what the detail page's View in
// game control should say for this reader: hidden signed out,
// live when one of their characters holds the scope, and an
// honest sign-in-again note when every grant predates it --
// never a button that silently does nothing.
func (app *mod) viewInGameState(ctx context.Context) viewInGameState {
	userID := app.deps.UserID(ctx)
	if userID == 0 {
		return viewInGameState{}
	}
	state := viewInGameState{Visible: true}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil || len(chars) == 0 {
		state.Note = "Link a character to open contracts in the game client."
		return state
	}
	for _, ch := range chars {
		if module.CharacterHasScope(ch, openWindowScope) {
			state.Enabled = true
			return state
		}
	}
	state.Note = "Your characters were linked before EveSynapse could open contracts in the game."
	state.Relink = app.deps.RelinkURL("contracts", chars[0].CharacterID)
	return state
}

// handleOpenContractInGame posts ESI's open-window call for
// the contract as one of the reader's characters holding the
// scope (the session character when it qualifies, else the
// first that does). A reader whose grants all predate the
// scope gets the sign-in-again flash, never a silent failure.
func (app *mod) handleOpenContractInGame(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	detailURL := "/contracts/search/"
	id, err := strconv.ParseInt(chi.URLParam(r, "contractID"), 10, 64)
	if err != nil || id <= 0 {
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	detailURL = fmt.Sprintf("/contracts/search/%d/", id)
	userID := app.deps.UserID(ctx)
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("openwindow: characters for user %d: %v", userID, err)
		app.deps.FlashBack(w, r, "That did not go through. Please try again.")
		return
	}
	var chosen *db.Character
	sessionID := app.deps.SessionCharacterID(ctx)
	for i := range chars {
		if module.CharacterHasScope(chars[i], openWindowScope) {
			if chars[i].CharacterID == sessionID {
				chosen = &chars[i]
				break
			}
			if chosen == nil {
				chosen = &chars[i]
			}
		}
	}
	if chosen == nil {
		app.deps.FlashBack(w, r, "None of your linked characters can open contracts in the game yet. Sign in again to grant EveSynapse permission to open windows in your game client.")
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	token, err := app.deps.AccessToken(ctx, *chosen)
	if err != nil {
		logging.Errorf("openwindow: token for character %d: %v", chosen.CharacterID, err)
		app.deps.FlashBack(w, r, "That did not go through. Please try again.")
		return
	}
	path := fmt.Sprintf("/ui/openwindow/contract/?contract_id=%d", id)
	if err := app.deps.PostESINoContent(ctx, token, path, nil); err != nil {
		var se *esi.StatusError
		if errors.As(err, &se) && se.Code == http.StatusForbidden {
			app.deps.FlashBack(w, r, "The game says this character cannot open windows for EveSynapse. Sign in again to grant that permission.")
		} else {
			logging.Errorf("openwindow: contract %d as %d: %v", id, chosen.CharacterID, err)
			app.deps.FlashBack(w, r, "The game did not answer. The contract was not opened.")
		}
		http.Redirect(w, r, detailURL, http.StatusSeeOther)
		return
	}
	app.deps.FlashBack(w, r, "Opening that contract in your game client now.")
	http.Redirect(w, r, detailURL, http.StatusSeeOther)
}
