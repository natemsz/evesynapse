package contracts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// The roll sliders' catalog rows (every mutated abyssal type's rollable
// attributes with their applicable base modules) come from a join over
// the abyssal corpus and the SDE. It changes only when a new mutated
// type, mutaplasmid or base module is first seen, so the rows are held
// in memory and re-read by the worker; a search render never runs the join.

// rollCatalogMaxAge is how old the held rows may get before the
// worker reads them again.
const rollCatalogMaxAge = 30 * time.Minute

// The count of everything listed now, which the Abyssal Market opens with,
// is held the same way: the worker counts again once it is
// listedCountMaxAge old, and a render only when it is listedCountStale old
// (no worker runs in this process).
const (
	listedCountMaxAge = 2 * time.Minute
	listedCountStale  = 10 * time.Minute
)

type rollCatalogRows struct {
	mu        sync.Mutex
	rows      []db.ListAbyssalFamilyMetaVariantsRow
	seenTypes []db.ListAbyssalSeenTypesRow
	attrs     []db.ListAbyssalFamilyRollAttributesAllRow
	readAt    time.Time
	listed    int64
	listedAt  time.Time
	// payload is the slider catalog JSON the search page links to
	// (/contracts/search/rolls.json), version its content hash.
	payload []byte
	version string
}

// rollCatalogs holds one application's rows, keyed by its query
// handle.
var rollCatalogs sync.Map // *db.Queries -> *rollCatalogRows

func rollCatalogFor(q *db.Queries) *rollCatalogRows {
	if c, ok := rollCatalogs.Load(q); ok {
		return c.(*rollCatalogRows)
	}
	c, _ := rollCatalogs.LoadOrStore(q, &rollCatalogRows{})
	return c.(*rollCatalogRows)
}

// read runs the catalog joins and holds their rows.
func (c *rollCatalogRows) read(ctx context.Context, q *db.Queries) error {
	rows, err := q.ListAbyssalFamilyMetaVariants(ctx)
	if err != nil {
		return err
	}
	seen, err := q.ListAbyssalSeenTypes(ctx)
	if err != nil {
		return err
	}
	attrs, err := q.ListAbyssalFamilyRollAttributesAll(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.rows, c.seenTypes, c.attrs, c.readAt = rows, seen, attrs, time.Now()
	c.mu.Unlock()
	return nil
}

// plainListedCount is the count of everything listed, with no filter on.
func plainListedCount(now time.Time) db.CountAbyssalMarketplaceParams {
	return db.CountAbyssalMarketplaceParams{
		AbTypeIds: []int64{}, AbSourceTypeIds: []int64{}, ScoreMin: -1, EstMin: -1, EstMax: -1,
		ListedMode: "listed", NowAt: now, RollBands: json.RawMessage("{}"), DerivedMin: -1,
	}
}

// countListed counts everything listed and holds the figure.
func (c *rollCatalogRows) countListed(ctx context.Context, q *db.Queries) (int64, error) {
	now := time.Now().UTC()
	n, err := q.CountAbyssalMarketplace(ctx, plainListedCount(now))
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.listed, c.listedAt = n, now
	c.mu.Unlock()
	return n, nil
}

// countAbyssalMarket answers a page's count: the held figure when nothing
// is filtered, else a count of its own.
func (app *mod) countAbyssalMarket(ctx context.Context, p db.CountAbyssalMarketplaceParams) (int64, error) {
	if !reflect.DeepEqual(p, plainListedCount(p.NowAt)) {
		return app.queries.CountAbyssalMarketplace(ctx, p)
	}
	c := rollCatalogFor(app.queries)
	c.mu.Lock()
	n, at := c.listed, c.listedAt
	c.mu.Unlock()
	if time.Since(at) < listedCountStale {
		return n, nil
	}
	return c.countListed(ctx, app.queries)
}

// familyMetaVariants returns the held catalog rows and distinct seen mutated
// types. Before the worker's first read (a fresh start) the caller's render
// reads them once.
func (app *mod) familyMetaVariants(ctx context.Context) ([]db.ListAbyssalFamilyMetaVariantsRow, []db.ListAbyssalSeenTypesRow, error) {
	c := rollCatalogFor(app.queries)
	c.mu.Lock()
	rows, seen, held := c.rows, c.seenTypes, !c.readAt.IsZero()
	c.mu.Unlock()
	if held {
		return rows, seen, nil
	}
	if err := c.read(ctx, app.queries); err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rows, c.seenTypes, nil
}

// refreshRollCatalog is the worker job: it re-reads the rows and the
// listed count once they are past their age, off the cycle.
func refreshRollCatalog(ctx context.Context, deps module.Deps) {
	q := deps.DB()
	c := rollCatalogFor(q)
	c.mu.Lock()
	rowsDue := time.Since(c.readAt) >= rollCatalogMaxAge
	countDue := time.Since(c.listedAt) >= listedCountMaxAge
	c.mu.Unlock()
	if !rowsDue && !countDue {
		return
	}
	deps.Background(func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if rowsDue {
			if err := c.read(rctx, q); err != nil {
				logging.Errorf("contracts: roll catalog: %v", err)
			}
		}
		if countDue {
			if _, err := c.countListed(rctx, q); err != nil {
				logging.Errorf("contracts: listed abyssal count: %v", err)
			}
		}
	})
}

// storeRollCatalog holds the slider catalog JSON and returns its
// version (a content hash), for the page's link to it. The same
// bytes keep their version, so browsers cache the file for good.
func (app *mod) storeRollCatalog(payload []byte) string {
	sum := sha256.Sum256(payload)
	version := hex.EncodeToString(sum[:8])
	c := rollCatalogFor(app.queries)
	c.mu.Lock()
	if c.version != version {
		c.payload, c.version = payload, version
	}
	c.mu.Unlock()
	return version
}

// handleRollCatalog serves GET /contracts/search/rolls.json: the
// slider catalog the last search render built. Asked for by its
// current version it is cached for good; a page that names an
// older version gets the current file, briefly cached. Before any
// render there is none, and the page keeps its server-drawn
// sliders.
func (app *mod) handleRollCatalog(w http.ResponseWriter, r *http.Request) {
	c := rollCatalogFor(app.queries)
	c.mu.Lock()
	payload, version := c.payload, c.version
	c.mu.Unlock()
	if len(payload) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.URL.Query().Get("v") == version {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=60")
	}
	_, _ = w.Write(payload)
}

type abyssalCategoryInfo struct {
	Slug   string
	Label  string
	Group  string
	Size   string
	Mapped bool
}

var abyssalExactCategories = map[string]abyssalCategoryInfo{
	// Electronic Warfare
	"Abyssal Stasis Webifier":      {Slug: "stasis_webifier", Label: "Stasis Webifier", Group: "Electronic Warfare", Mapped: true},
	"Abyssal Warp Scrambler":       {Slug: "warp_scrambler", Label: "Warp Scrambler", Group: "Electronic Warfare", Mapped: true},
	"Abyssal Warp Disruptor":       {Slug: "warp_disruptor", Label: "Warp Disruptor", Group: "Electronic Warfare", Mapped: true},
	"Heavy Abyssal Warp Scrambler": {Slug: "heavy_warp_scrambler", Label: "Heavy Warp Scrambler", Group: "Electronic Warfare", Mapped: true},
	"Heavy Abyssal Warp Disruptor": {Slug: "heavy_warp_disruptor", Label: "Heavy Warp Disruptor", Group: "Electronic Warfare", Mapped: true},
	// Weapon Upgrades
	"Abyssal Magnetic Field Stabilizer": {Slug: "magnetic_field_stabilizer", Label: "Magnetic Field Stabilizer", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Heat Sink":                 {Slug: "heat_sink", Label: "Heat Sink", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Gyrostabilizer":            {Slug: "gyrostabilizer", Label: "Gyrostabilizer", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Entropic Radiation Sink":   {Slug: "entropic_radiation_sink", Label: "Entropic Radiation Sink", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Ballistic Control System":  {Slug: "ballistic_control_system", Label: "Ballistic Control System", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Siege Module":              {Slug: "siege_module", Label: "Siege Module", Group: "Weapon Upgrades", Mapped: true},
	"Abyssal Vorton Tuning System":      {Slug: "vorton_tuning_system", Label: "Vorton Tuning System", Group: "Weapon Upgrades", Mapped: true},
	// Drone Upgrades
	"Mutated Drone Damage Amplifier":            {Slug: "drone_damage_amplifier", Label: "Drone Damage Amplifier", Group: "Drone Upgrades", Mapped: true},
	"Mutated Drone Link Augmentor":              {Slug: "drone_link_augmentor", Label: "Drone Link Augmentor", Group: "Drone Upgrades", Mapped: true},
	"Mutated Drone Navigation Computer":         {Slug: "drone_navigation_computer", Label: "Drone Navigation Computer", Group: "Drone Upgrades", Mapped: true},
	"Mutated Omnidirectional Tracking Link":     {Slug: "omnidirectional_tracking_link", Label: "Omnidirectional Tracking Link", Group: "Drone Upgrades", Mapped: true},
	"Mutated Omnidirectional Tracking Enhancer": {Slug: "omnidirectional_tracking_enhancer", Label: "Omnidirectional Tracking Enhancer", Group: "Drone Upgrades", Mapped: true},
	"Mutated Fighter Support Unit":              {Slug: "fighter_support_unit", Label: "Fighter Support Unit", Group: "Drone Upgrades", Mapped: true},
	// Gas Harvesting
	"Abyssal Gas Cloud Scoop":     {Slug: "gas_cloud_scoop", Label: "Gas Cloud Scoop", Group: "Gas Harvesting", Mapped: true},
	"Abyssal Gas Cloud Harvester": {Slug: "gas_cloud_harvester", Label: "Gas Cloud Harvester", Group: "Gas Harvesting", Mapped: true},
	// Mining Lasers
	"Abyssal Mining Laser":              {Slug: "mining_laser", Label: "Mining Laser", Group: "Mining Lasers", Mapped: true},
	"Abyssal Deep Core Mining Laser":    {Slug: "deep_core_mining_laser", Label: "Deep Core Mining Laser", Group: "Mining Lasers", Mapped: true},
	"Abyssal Modulated Deep Core Miner": {Slug: "modulated_deep_core_miner", Label: "Modulated Deep Core Miner", Group: "Mining Lasers", Mapped: true},
	// Strip Miners
	"Abyssal Strip Miner":                     {Slug: "strip_miner", Label: "Strip Miner", Group: "Strip Miners", Mapped: true},
	"Abyssal Deep Core Strip Miner":           {Slug: "deep_core_strip_miner", Label: "Deep Core Strip Miner", Group: "Strip Miners", Mapped: true},
	"Abyssal Modulated Strip Miner":           {Slug: "modulated_strip_miner", Label: "Modulated Strip Miner", Group: "Strip Miners", Mapped: true},
	"Abyssal Modulated Deep Core Strip Miner": {Slug: "modulated_deep_core_strip_miner", Label: "Modulated Deep Core Strip Miner", Group: "Strip Miners", Mapped: true},
	// Ice Mining
	"Abyssal Ice Mining Laser": {Slug: "ice_mining_laser", Label: "Ice Mining Laser", Group: "Ice Mining", Mapped: true},
	"Abyssal Ice Harvester":    {Slug: "ice_harvester", Label: "Ice Harvester", Group: "Ice Mining", Mapped: true},
	// Mining Drones
	"Mutated Mining Drone":                     {Slug: "mining_drone", Label: "Mining Drone", Group: "Mining Drones", Mapped: true},
	"Mutated Ice Harvesting Drone":             {Slug: "ice_harvesting_drone", Label: "Ice Harvesting Drone", Group: "Mining Drones", Mapped: true},
	"Mutated 'Excavator' Mining Drone":         {Slug: "excavator_mining_drone", Label: "'Excavator' Mining Drone", Group: "Mining Drones", Mapped: true},
	"Mutated 'Excavator' Ice Harvesting Drone": {Slug: "excavator_ice_harvesting_drone", Label: "'Excavator' Ice Harvesting Drone", Group: "Mining Drones", Mapped: true},
	// Miscellaneous (Damage Control variants)
	"Abyssal Damage Control":         {Slug: "damage_control", Label: "Damage Control", Group: "Miscellaneous", Size: "Regular", Mapped: true},
	"Abyssal Assault Damage Control": {Slug: "damage_control", Label: "Damage Control", Group: "Miscellaneous", Size: "Assault", Mapped: true},
}

var abyssalSuffixCategories = []struct {
	Suffix string
	Slug   string
	Label  string
	Group  string
}{
	// Shield (more specific suffixes first)
	{" Abyssal Ancillary Shield Booster", "ancillary_shield_booster", "Ancillary Shield Booster", "Shield"},
	{" Abyssal Shield Booster", "shield_booster", "Shield Booster", "Shield"},
	{" Abyssal Shield Extender", "shield_extender", "Shield Extender", "Shield"},
	// Armor (more specific suffixes first)
	{" Abyssal Ancillary Armor Repairer", "ancillary_armor_repairer", "Ancillary Armor Repairer", "Armor"},
	{" Abyssal Remote Armor Repairer", "remote_armor_repairer", "Remote Armor Repairer", "Armor"},
	{" Abyssal Armor Repairer", "armor_repairer", "Armor Repairer", "Armor"},
	{" Abyssal Armor Plates", "armor_plates", "Armor Plates", "Armor"},
	// Propulsion
	{" Abyssal Afterburner", "afterburner", "Afterburner", "Propulsion"},
	{" Abyssal Microwarpdrive", "microwarpdrive", "Microwarpdrive", "Propulsion"},
	// Engineering
	{" Abyssal Energy Neutralizer", "energy_neutralizer", "Energy Neutralizer", "Engineering"},
	{" Abyssal Energy Nosferatu", "energy_nosferatu", "Energy Nosferatu", "Engineering"},
	{" Abyssal Cap Battery", "cap_battery", "Cap Battery", "Engineering"},
	// Smartbombs (split by damage type)
	{" Abyssal EMP Smartbomb", "emp_smartbomb", "EMP Smartbombs", "Miscellaneous"},
	{" Abyssal Graviton Smartbomb", "graviton_smartbomb", "Graviton Smartbombs", "Miscellaneous"},
	{" Abyssal Plasma Smartbomb", "plasma_smartbomb", "Plasma Smartbombs", "Miscellaneous"},
	{" Abyssal Proton Smartbomb", "proton_smartbomb", "Proton Smartbombs", "Miscellaneous"},
	// Combat Drones
	{" Mutated Drone", "drones", "Drones", "Miscellaneous"},
}

var abyssalLegacySlugAliases = map[string]string{
	"stasis_web":                 "stasis_webifier",
	"armor_plate":                "armor_plates",
	"armor_repair_unit":          "armor_repairer",
	"capacitor_battery":          "cap_battery",
	"combat_drone":               "drones",
	"drone_damage_modules":       "drone_damage_amplifier",
	"drone_control_range_module": "drone_link_augmentor",
	"drone_tracking_enhancer":    "omnidirectional_tracking_enhancer",
	"drone_tracking_modules":     "omnidirectional_tracking_link",
	"gas_cloud_harvesters":       "gas_cloud_harvester",
	"gas_cloud_scoops":           "gas_cloud_scoop",
	"vorton_projector_upgrade":   "vorton_tuning_system",
}

var abyssalCategoryGroupOrder = map[string]int{
	"Electronic Warfare": 1,
	"Weapon Upgrades":    2,
	"Drone Upgrades":     3,
	"Shield":             4,
	"Armor":              5,
	"Propulsion":         6,
	"Engineering":        7,
	"Mining Lasers":      8,
	"Strip Miners":       9,
	"Ice Mining":         10,
	"Gas Harvesting":     11,
	"Mining Drones":      12,
	"Miscellaneous":      13,
}

var abyssalSizeOrder = map[string]int{
	"Small": 1, "Light": 1, "Regular": 1, "1MN": 1, "5MN": 1,
	"Medium": 2, "Assault": 2, "10MN": 2, "50MN": 2,
	"Large": 3, "Heavy": 3, "100MN": 3, "500MN": 3,
	"X-Large": 4, "Sentry": 4,
	"Capital": 5, "10000MN": 5, "50000MN": 5,
}

// normalizeAbyssalCategorySlug maps old coarse single-category SDE family
// slugs onto their current canonical category slugs so bookmarked links keep
// working.
func normalizeAbyssalCategorySlug(slug string) string {
	if mapped, ok := abyssalLegacySlugAliases[slug]; ok {
		return mapped
	}
	return slug
}

// abyssalCategoryForMutated classifies a mutated abyssal type name into a
// clean UI category, group heading, and size label. Unrecognized or synthetic
// test types fall back to their stored SDE family slug.
func abyssalCategoryForMutated(mutatedName, sdeFamily string) abyssalCategoryInfo {
	if info, ok := abyssalExactCategories[mutatedName]; ok {
		return info
	}
	for _, sc := range abyssalSuffixCategories {
		if prefix, ok := strings.CutSuffix(mutatedName, sc.Suffix); ok && prefix != "" {
			return abyssalCategoryInfo{
				Slug:   sc.Slug,
				Label:  sc.Label,
				Group:  sc.Group,
				Size:   prefix,
				Mapped: true,
			}
		}
	}
	return abyssalCategoryInfo{
		Slug:   sdeFamily,
		Label:  abyssalFamilyLabel(sdeFamily),
		Mapped: false,
	}
}

// formatRollTickVal formats an intermediate tick label on a roll slider
// scale, rounding large non-multiplier values to whole integers so 5 labels
// sit cleanly without crowding.
func formatRollTickVal(v float64, unit string) string {
	if unit != "x" && math.Abs(v) >= 100 {
		v = math.Round(v)
	}
	return formatRollVal(v, unit)
}

// buildRollTicks produces 5 evenly-spaced scale points from worst (0%) to
// best (100%) for a roll slider.
func buildRollTicks(worst, best float64, unit string) []rollTick {
	ticks := make([]rollTick, 5)
	for i, pct := range []int{0, 25, 50, 75, 100} {
		val := worst + (best-worst)*float64(pct)/100
		var lbl, tone string
		switch pct {
		case 0:
			lbl, tone = formatRollVal(worst, unit), "bad"
		case 100:
			lbl, tone = formatRollVal(best, unit), "good"
		default:
			lbl = formatRollTickVal(val, unit)
		}
		ticks[i] = rollTick{Pct: pct, Label: lbl, Tone: tone}
	}
	return ticks
}

var abyssalMetaGroupSpecs = []struct {
	ID    int64
	Slug  string
	Label string
}{
	{1, "t1", "Tech I"},
	{2, "t2", "Tech II"},
	{3, "storyline", "Storyline"},
	{4, "faction", "Faction"},
	{6, "deadspace", "Deadspace"},
	{5, "officer", "Officer"},
}

func abyssalMetaGroupSlug(id int64) string {
	for _, s := range abyssalMetaGroupSpecs {
		if s.ID == id {
			return s.Slug
		}
	}
	return ""
}

func abyssalMetaGroupLabel(slug string) string {
	for _, s := range abyssalMetaGroupSpecs {
		if s.Slug == slug {
			return s.Label
		}
	}
	return ""
}

func validAbyssalMetaGroup(slug string) string {
	if abyssalMetaGroupLabel(slug) != "" {
		return slug
	}
	return ""
}

// abyssalRollControls holds the shared per-category/size/meta/module roll
// filter controls used by both Contract Search and Abyssal Marketplace.
type abyssalRollControls struct {
	Families            []familyOption
	CategorySlug        string
	CategoryLabel       string
	Sizes               []string
	MetaGroups          []metaGroupOption
	MetaLevels          []int
	SourceMods          []string
	RollSliders         []rollSlider
	RollAttrNames       map[int64]string
	RollCatalogURL      string
	FilterFamily        string
	FilterTypeIDs       []int64
	FilterSourceTypeIDs []int64
	UseSizeAsSrc        bool
}

type rollCatRecord struct {
	Slug        string
	Label       string
	Group       string
	Mapped      bool
	TypeIDs     map[int64]bool
	SizeTypeIDs map[string]map[int64]bool
}

type rollSourceMetaRec struct {
	typeID    int64
	name      string
	size      string
	metaGroup string
	metaLevel int
}

type rollVarEntry struct {
	name string
	val  float64
	size string
}

type rollAttrAccum struct {
	unitID   int64
	highGood bool
	minMult  float64
	maxMult  float64
	sdeName  string
	seenSrc  map[string]bool
	variants []rollVarEntry
}

func recordRollAttrAccum(target map[int64]*rollAttrAccum, r db.ListAbyssalFamilyMetaVariantsRow, sz string) {
	a := target[r.AttributeID]
	if a == nil {
		a = &rollAttrAccum{
			unitID:   r.UnitID,
			highGood: r.HighIsGood != 0,
			minMult:  r.MinMult,
			maxMult:  r.MaxMult,
			sdeName:  r.AttrSdeName,
			seenSrc:  map[string]bool{},
		}
		target[r.AttributeID] = a
	}
	if r.MinMult < a.minMult {
		a.minMult = r.MinMult
	}
	if r.MaxMult > a.maxMult {
		a.maxMult = r.MaxMult
	}
	if !a.seenSrc[r.SourceName] {
		a.seenSrc[r.SourceName] = true
		a.variants = append(a.variants, rollVarEntry{name: r.SourceName, val: r.BaseValue, size: sz})
	}
}

func buildRollAttrMeta(attrID int64, a *rollAttrAccum, names map[int64]string) *rollAttrMeta {
	if a == nil || len(a.variants) == 0 {
		return nil
	}
	unit := attrUnitSymbol(attrID, a.unitID, a.sdeName)
	attrName := names[attrID]
	if attrName == "" {
		attrName = attrDisplayName(attrID, a.sdeName)
	}

	minBase := a.variants[0].val
	maxBase := a.variants[0].val
	for _, v := range a.variants {
		if v.val < minBase {
			minBase = v.val
		}
		if v.val > maxBase {
			maxBase = v.val
		}
	}

	var worst, best float64
	if a.highGood {
		if maxBase <= 0 {
			worst = maxBase * a.minMult
			best = minBase * a.maxMult
		} else {
			worst = minBase * a.minMult
			best = maxBase * a.maxMult
		}
	} else {
		worst = maxBase * a.maxMult
		best = minBase * a.minMult
	}

	minVal := math.Min(worst, best)
	maxVal := math.Max(worst, best)
	rangeText := fmt.Sprintf("%s – %s", formatRollVal(minVal, unit), formatRollVal(maxVal, unit))

	markMap := map[int]*rollMetaMark{}
	var markPcts []int
	span := best - worst
	for _, v := range a.variants {
		var pct int
		if span != 0 {
			pct = min(max(int(math.Round((v.val-worst)/span*100)), 0), 100)
		} else {
			pct = 50
		}
		lbl := variantShortLabel(v.name)
		if existing, ok := markMap[pct]; ok {
			if !strings.Contains(existing.Label, lbl) {
				existing.Label += " / " + lbl
			}
		} else {
			markPcts = append(markPcts, pct)
			markMap[pct] = &rollMetaMark{
				Label:      lbl,
				Percentile: pct,
				Value:      v.val,
				Formatted:  formatRollVal(v.val, unit),
			}
		}
	}
	sort.Ints(markPcts)
	var marks []rollMetaMark
	for _, pct := range markPcts {
		marks = append(marks, *markMap[pct])
	}

	return &rollAttrMeta{
		ID:        attrID,
		Name:      attrName,
		Unit:      unit,
		MinVal:    minVal,
		MaxVal:    maxVal,
		Worst:     worst,
		Best:      best,
		HighGood:  a.highGood,
		RangeText: rangeText,
		Marks:     marks,
		Ticks:     buildRollTicks(worst, best, unit),
	}
}

type rollCatalogSummary struct {
	cats               map[string]*rollCatRecord
	familyMeta         map[string]map[int64]*rollAttrMeta
	familyMetaBySize   map[string]map[string]map[int64]*rollAttrMeta
	familySizes        map[string][]string
	familyModules      map[string]map[string][]string
	familyModuleMeta   map[string]map[string][]rollModuleMeta
	catSources         map[string]map[int64]rollSourceMetaRec
	activeFilteredMeta map[int64]*rollAttrMeta
}

func (s *rollCatalogSummary) ensureCat(info abyssalCategoryInfo) *rollCatRecord {
	rec := s.cats[info.Slug]
	if rec == nil {
		rec = &rollCatRecord{
			Slug:        info.Slug,
			Label:       info.Label,
			Group:       info.Group,
			Mapped:      info.Mapped,
			TypeIDs:     map[int64]bool{},
			SizeTypeIDs: map[string]map[int64]bool{},
		}
		s.cats[info.Slug] = rec
	} else if info.Mapped && !rec.Mapped {
		rec.Label = info.Label
		rec.Group = info.Group
		rec.Mapped = true
	}
	return rec
}

func (app *mod) summarizeRollCatalogVariants(ctx context.Context, family, size, metaGroup string, metaLevel int, names map[int64]string) *rollCatalogSummary {
	sum := &rollCatalogSummary{
		cats:               map[string]*rollCatRecord{},
		familyMeta:         map[string]map[int64]*rollAttrMeta{},
		familyMetaBySize:   map[string]map[string]map[int64]*rollAttrMeta{},
		familySizes:        map[string][]string{},
		familyModules:      map[string]map[string][]string{},
		familyModuleMeta:   map[string]map[string][]rollModuleMeta{},
		catSources:         map[string]map[int64]rollSourceMetaRec{},
		activeFilteredMeta: map[int64]*rollAttrMeta{},
	}
	rows, seenTypes, metaErr := app.familyMetaVariants(ctx)
	if metaErr != nil {
		return sum
	}
	for _, st := range seenTypes {
		info := abyssalCategoryForMutated(st.MutatedName, st.Family)
		rec := sum.ensureCat(info)
		if st.MutatedTypeID > 0 {
			rec.TypeIDs[st.MutatedTypeID] = true
			if info.Size != "" {
				if rec.SizeTypeIDs[info.Size] == nil {
					rec.SizeTypeIDs[info.Size] = map[int64]bool{}
				}
				rec.SizeTypeIDs[info.Size][st.MutatedTypeID] = true
			}
		}
	}

	accum := map[string]map[int64]*rollAttrAccum{}
	accumBySize := map[string]map[string]map[int64]*rollAttrAccum{}
	accumActiveFiltered := map[int64]*rollAttrAccum{}
	familySizesSet := map[string]map[string]bool{}
	familyModulesSet := map[string]map[string]map[string]rollSourceMetaRec{}
	wantMetaFilter := metaGroup != "" || metaLevel >= 0

	for _, r := range rows {
		info := abyssalCategoryForMutated(r.MutatedName, r.Family)
		catSlug := info.Slug
		rec := sum.ensureCat(info)
		if r.MutatedTypeID > 0 {
			rec.TypeIDs[r.MutatedTypeID] = true
		}
		sz := info.Size
		if sz == "" && !info.Mapped {
			sz = detectModuleSize(r.SourceName)
		}
		if sz != "" && info.Mapped && r.MutatedTypeID > 0 {
			if rec.SizeTypeIDs[sz] == nil {
				rec.SizeTypeIDs[sz] = map[int64]bool{}
			}
			rec.SizeTypeIDs[sz][r.MutatedTypeID] = true
		}
		mgSlug := abyssalMetaGroupSlug(r.MetaGroupID)
		ml := int(r.MetaLevel)
		srcRec := rollSourceMetaRec{
			typeID:    r.SourceTypeID,
			name:      r.SourceName,
			size:      sz,
			metaGroup: mgSlug,
			metaLevel: ml,
		}
		if sum.catSources[catSlug] == nil {
			sum.catSources[catSlug] = map[int64]rollSourceMetaRec{}
		}
		sum.catSources[catSlug][r.SourceTypeID] = srcRec

		if accum[catSlug] == nil {
			accum[catSlug] = map[int64]*rollAttrAccum{}
		}
		recordRollAttrAccum(accum[catSlug], r, sz)

		if sz != "" {
			if familySizesSet[catSlug] == nil {
				familySizesSet[catSlug] = map[string]bool{}
			}
			familySizesSet[catSlug][sz] = true
			if accumBySize[catSlug] == nil {
				accumBySize[catSlug] = map[string]map[int64]*rollAttrAccum{}
			}
			if accumBySize[catSlug][sz] == nil {
				accumBySize[catSlug][sz] = map[int64]*rollAttrAccum{}
			}
			recordRollAttrAccum(accumBySize[catSlug][sz], r, sz)
		}

		if wantMetaFilter && catSlug == family && (size == "" || sz == size) &&
			(metaGroup == "" || mgSlug == metaGroup) && (metaLevel < 0 || ml == metaLevel) {
			recordRollAttrAccum(accumActiveFiltered, r, sz)
		}

		if familyModulesSet[catSlug] == nil {
			familyModulesSet[catSlug] = map[string]map[string]rollSourceMetaRec{}
		}
		if familyModulesSet[catSlug][sz] == nil {
			familyModulesSet[catSlug][sz] = map[string]rollSourceMetaRec{}
		}
		familyModulesSet[catSlug][sz][r.SourceName] = srcRec
	}

	for fam, aMap := range accum {
		sum.familyMeta[fam] = map[int64]*rollAttrMeta{}
		for attrID, a := range aMap {
			if meta := buildRollAttrMeta(attrID, a, names); meta != nil {
				sum.familyMeta[fam][attrID] = meta
			}
		}
		if sMap, ok := accumBySize[fam]; ok {
			sum.familyMetaBySize[fam] = map[string]map[int64]*rollAttrMeta{}
			for sz, szAttrMap := range sMap {
				sum.familyMetaBySize[fam][sz] = map[int64]*rollAttrMeta{}
				for attrID, a := range szAttrMap {
					if meta := buildRollAttrMeta(attrID, a, names); meta != nil {
						sum.familyMetaBySize[fam][sz][attrID] = meta
					}
				}
			}
		}
		if szSet, ok := familySizesSet[fam]; ok && len(szSet) > 0 {
			var sizes []string
			for sz := range szSet {
				sizes = append(sizes, sz)
			}
			sort.Slice(sizes, func(i, j int) bool {
				ri, rj := abyssalSizeOrder[sizes[i]], abyssalSizeOrder[sizes[j]]
				if ri != rj {
					return ri < rj
				}
				return sizes[i] < sizes[j]
			})
			sum.familySizes[fam] = sizes
		}
		if modMap, ok := familyModulesSet[fam]; ok {
			sum.familyModules[fam] = map[string][]string{}
			sum.familyModuleMeta[fam] = map[string][]rollModuleMeta{}
			for sz, namesMap := range modMap {
				var list []string
				var metaList []rollModuleMeta
				for name, sm := range namesMap {
					list = append(list, name)
					metaList = append(metaList, rollModuleMeta{
						Name:      name,
						MetaGroup: sm.metaGroup,
						MetaLevel: sm.metaLevel,
					})
				}
				sort.Strings(list)
				sort.Slice(metaList, func(i, j int) bool { return metaList[i].Name < metaList[j].Name })
				sum.familyModules[fam][sz] = list
				sum.familyModuleMeta[fam][sz] = metaList
			}
		}
	}
	for attrID, fa := range accumActiveFiltered {
		if meta := buildRollAttrMeta(attrID, fa, names); meta != nil {
			sum.activeFilteredMeta[attrID] = meta
		}
	}
	return sum
}

func (s *rollCatalogSummary) applyCategories(out *abyssalRollControls, rawFamily, family, size string) {
	catList := make([]*rollCatRecord, 0, len(s.cats))
	for _, rec := range s.cats {
		catList = append(catList, rec)
	}
	sort.Slice(catList, func(i, j int) bool {
		gi := abyssalCategoryGroupOrder[catList[i].Group]
		gj := abyssalCategoryGroupOrder[catList[j].Group]
		if gi == 0 {
			gi = 99
		}
		if gj == 0 {
			gj = 99
		}
		if gi != gj {
			return gi < gj
		}
		if catList[i].Group != catList[j].Group {
			return catList[i].Group < catList[j].Group
		}
		return catList[i].Label < catList[j].Label
	})
	for _, rec := range catList {
		out.Families = append(out.Families, familyOption{
			Slug:     rec.Slug,
			Label:    rec.Label,
			Group:    rec.Group,
			Selected: rec.Slug == family,
		})
	}

	if rec := s.cats[family]; rec != nil {
		out.CategoryLabel = rec.Label
		if rec.Mapped {
			srcMap := rec.TypeIDs
			if size != "" && len(rec.SizeTypeIDs[size]) > 0 {
				srcMap = rec.SizeTypeIDs[size]
			}
			for tid := range srcMap {
				out.FilterTypeIDs = append(out.FilterTypeIDs, tid)
			}
			slices.Sort(out.FilterTypeIDs)
		} else {
			out.FilterFamily = family
			out.UseSizeAsSrc = size != ""
		}
	} else if rawFamily != "" {
		// Unrecognized or legacy multi-category slug (e.g. propulsion_module).
		out.CategoryLabel = abyssalFamilyLabel(rawFamily)
		out.FilterFamily = rawFamily
		out.UseSizeAsSrc = size != ""
	}
}

func (app *mod) loadRollAttrsByFamily(ctx context.Context) map[string][]int64 {
	type attrWeight struct {
		id     int64
		weight float64
	}
	byCatWeight := map[string]map[int64]float64{}
	if _, _, err := app.familyMetaVariants(ctx); err == nil { // reads the catalog on a fresh start
		c := rollCatalogFor(app.queries)
		c.mu.Lock()
		attrRows := c.attrs
		c.mu.Unlock()
		for _, row := range attrRows {
			info := abyssalCategoryForMutated(row.MutatedName, row.Family)
			if byCatWeight[info.Slug] == nil {
				byCatWeight[info.Slug] = map[int64]float64{}
			}
			if prev, ok := byCatWeight[info.Slug][row.AttributeID]; !ok || row.Weight > prev {
				byCatWeight[info.Slug][row.AttributeID] = row.Weight
			}
		}
	}
	byFamily := map[string][]int64{}
	for slug, wMap := range byCatWeight {
		list := make([]attrWeight, 0, len(wMap))
		for id, w := range wMap {
			list = append(list, attrWeight{id: id, weight: w})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].weight != list[j].weight {
				return list[i].weight > list[j].weight
			}
			return list[i].id < list[j].id
		})
		ids := make([]int64, len(list))
		for i, aw := range list {
			ids[i] = aw.id
		}
		byFamily[slug] = ids
	}
	return byFamily
}

func (s *rollCatalogSummary) applyMetaFilters(out *abyssalRollControls, family, size, metaGroup string, metaLevel int) {
	if family == "" || len(s.catSources[family]) == 0 {
		return
	}
	mgPresent := map[string]bool{}
	mlPresent := map[int]bool{}
	var matchedSrcIDs []int64
	var matchedNames []string
	for _, sm := range s.catSources[family] {
		if size != "" && sm.size != size {
			continue
		}
		if sm.metaGroup != "" {
			mgPresent[sm.metaGroup] = true
		}
		if metaGroup == "" || sm.metaGroup == metaGroup {
			if sm.metaLevel >= 0 {
				mlPresent[sm.metaLevel] = true
			}
		}
		if (metaGroup == "" || sm.metaGroup == metaGroup) && (metaLevel < 0 || sm.metaLevel == metaLevel) {
			matchedSrcIDs = append(matchedSrcIDs, sm.typeID)
			matchedNames = append(matchedNames, sm.name)
		}
	}
	for _, spec := range abyssalMetaGroupSpecs {
		if mgPresent[spec.Slug] {
			out.MetaGroups = append(out.MetaGroups, metaGroupOption{
				Slug:     spec.Slug,
				Label:    spec.Label,
				Selected: spec.Slug == metaGroup,
			})
		}
	}
	for ml := range mlPresent {
		out.MetaLevels = append(out.MetaLevels, ml)
	}
	sort.Ints(out.MetaLevels)
	if metaGroup != "" || metaLevel >= 0 {
		if len(matchedSrcIDs) == 0 {
			out.FilterSourceTypeIDs = []int64{-1}
		} else {
			slices.Sort(matchedSrcIDs)
			out.FilterSourceTypeIDs = matchedSrcIDs
		}
	}
	sort.Strings(matchedNames)
	out.SourceMods = matchedNames
}

func (s *rollCatalogSummary) buildCatalogGroups(byFamily map[string][]int64) []rollFamilyGroup {
	famSlugs := make([]string, 0, len(byFamily))
	for slug := range byFamily {
		famSlugs = append(famSlugs, slug)
	}
	sort.Strings(famSlugs)
	catalog := make([]rollFamilyGroup, 0, len(famSlugs))
	for _, slug := range famSlugs {
		var metas []rollAttrMeta
		if fm, ok := s.familyMeta[slug]; ok {
			for _, attrID := range byFamily[slug] {
				if m, okM := fm[attrID]; okM {
					metas = append(metas, *m)
				}
			}
		}
		metaBySize := map[string][]rollAttrMeta{}
		if fmb, ok := s.familyMetaBySize[slug]; ok {
			for sz, szMetaMap := range fmb {
				var szMetas []rollAttrMeta
				for _, attrID := range byFamily[slug] {
					if m, okM := szMetaMap[attrID]; okM {
						szMetas = append(szMetas, *m)
					}
				}
				metaBySize[sz] = szMetas
			}
		}
		catalog = append(catalog, rollFamilyGroup{
			Family:     slug,
			Attrs:      byFamily[slug],
			Meta:       metas,
			Sizes:      s.familySizes[slug],
			Modules:    s.familyModules[slug],
			ModuleMeta: s.familyModuleMeta[slug],
			MetaBySize: metaBySize,
		})
	}
	return catalog
}

func (s *rollCatalogSummary) sliderFor(id int64, family, size string, names map[int64]string, rollMin, rollMax map[int64]float64) rollSlider {
	name := names[id]
	if name == "" {
		name = fmt.Sprintf("Attribute #%d", id)
	}
	sl := rollSlider{ID: id, Name: name}
	if v, ok := rollMin[id]; ok {
		sl.Min, sl.MinSet = int(math.Round(v*100)), true
	}
	if v, ok := rollMax[id]; ok {
		sl.Max, sl.MaxSet = int(math.Round(v*100)), true
	}
	var meta *rollAttrMeta
	if len(s.activeFilteredMeta) > 0 {
		meta = s.activeFilteredMeta[id]
	}
	if meta == nil && size != "" && s.familyMetaBySize[family] != nil && s.familyMetaBySize[family][size] != nil {
		meta = s.familyMetaBySize[family][size][id]
	}
	if meta == nil && s.familyMeta[family] != nil {
		meta = s.familyMeta[family][id]
	}
	if meta != nil {
		sl.Unit = meta.Unit
		sl.MinVal = meta.MinVal
		sl.MaxVal = meta.MaxVal
		sl.Worst = meta.Worst
		sl.Best = meta.Best
		sl.HighGood = meta.HighGood
		sl.RangeText = meta.RangeText
		sl.Marks = meta.Marks
		sl.Ticks = meta.Ticks
	}
	return sl
}

// buildAbyssalRollControls prunes invalid attribute IDs from rollMin and
// rollMax, computes the per-category/size/meta variant metadata and cached JSON
// catalog, resolves the clean SQL filters for the chosen category/size/meta,
// and builds the ordered roll sliders for contracts.js.
func (app *mod) buildAbyssalRollControls(ctx context.Context, rawFamily, size, rawMetaGroup string, metaLevel int, rollMin, rollMax map[int64]float64) abyssalRollControls {
	var out abyssalRollControls
	family := normalizeAbyssalCategorySlug(rawFamily)
	metaGroup := validAbyssalMetaGroup(rawMetaGroup)
	out.CategorySlug = family

	rollIDs, err := app.queries.ListAbyssalRollAttributeIDs(ctx)
	if err != nil {
		rollIDs = nil
	}
	rollable := make(map[int64]bool, len(rollIDs))
	for _, id := range rollIDs {
		rollable[id] = true
	}
	for id := range rollMin {
		if !rollable[id] {
			delete(rollMin, id)
		}
	}
	for id := range rollMax {
		if !rollable[id] {
			delete(rollMax, id)
		}
	}
	names := map[int64]string{}
	if len(rollIDs) > 0 {
		if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, rollIDs); err == nil {
			for _, row := range rows {
				names[row.AttributeID] = attrDisplayName(row.AttributeID, row.Name)
			}
		}
	}
	out.RollAttrNames = names

	sum := app.summarizeRollCatalogVariants(ctx, family, size, metaGroup, metaLevel, names)
	sum.applyCategories(&out, rawFamily, family, size)
	byFamily := app.loadRollAttrsByFamily(ctx)
	sum.applyMetaFilters(&out, family, size, metaGroup, metaLevel)

	out.Sizes = sum.familySizes[family]
	if family != "" && out.SourceMods == nil {
		if size != "" && sum.familyModules[family] != nil {
			out.SourceMods = sum.familyModules[family][size]
		} else if sum.familyModules[family] != nil {
			var allMods []string
			for _, list := range sum.familyModules[family] {
				allMods = append(allMods, list...)
			}
			sort.Strings(allMods)
			out.SourceMods = allMods
		}
	}
	if payload, err := json.Marshal(sum.buildCatalogGroups(byFamily)); err == nil {
		out.RollCatalogURL = "/contracts/search/rolls.json?v=" + app.storeRollCatalog(payload)
	}

	famAttrs := byFamily[family]
	if family != "" && famAttrs == nil {
		if rows, err := app.queries.ListAbyssalFamilyRollAttributes(ctx, rawFamily); err == nil {
			for _, row := range rows {
				famAttrs = append(famAttrs, row.AttributeID)
			}
		}
	}

	visible := map[int64]bool{}
	ordered := []int64{}
	add := func(id int64) {
		if !visible[id] {
			visible[id] = true
			ordered = append(ordered, id)
		}
	}
	for _, id := range famAttrs {
		add(id)
	}
	extraSeen := map[int64]bool{}
	extra := []int64{}
	for _, banded := range []map[int64]float64{rollMin, rollMax} {
		for id := range banded {
			if !visible[id] && !extraSeen[id] {
				extraSeen[id] = true
				extra = append(extra, id)
			}
		}
	}
	slices.Sort(extra)
	for _, id := range extra {
		add(id)
	}
	for _, id := range ordered {
		sl := sum.sliderFor(id, family, size, names, rollMin, rollMax)
		sl.Visible = true
		out.RollSliders = append(out.RollSliders, sl)
	}
	for _, id := range rollIDs {
		if !visible[id] {
			out.RollSliders = append(out.RollSliders, sum.sliderFor(id, family, size, names, rollMin, rollMax))
		}
	}
	return out
}
