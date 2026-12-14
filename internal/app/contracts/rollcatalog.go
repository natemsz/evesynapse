package contracts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// The roll sliders' catalog rows (every abyssal family's rollable
// attributes with their base modules) come from a join over the
// whole abyssal corpus and the SDE. It changes only when a new
// family, mutaplasmid or base module is first seen, so the rows
// are held in memory and re-read by the worker; a search render
// never runs the join.

// rollCatalogMaxAge is how old the held rows may get before the
// worker reads them again.
const rollCatalogMaxAge = 30 * time.Minute

type rollCatalogRows struct {
	mu     sync.Mutex
	rows   []db.ListAbyssalFamilyMetaVariantsRow
	readAt time.Time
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

// read runs the join and holds its rows.
func (c *rollCatalogRows) read(ctx context.Context, q *db.Queries) error {
	rows, err := q.ListAbyssalFamilyMetaVariants(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.rows, c.readAt = rows, time.Now()
	c.mu.Unlock()
	return nil
}

// familyMetaVariants is the held catalog rows. Before the worker's
// first read (a fresh start) the caller's render reads them once.
func (app *mod) familyMetaVariants(ctx context.Context) ([]db.ListAbyssalFamilyMetaVariantsRow, error) {
	c := rollCatalogFor(app.queries)
	c.mu.Lock()
	rows, held := c.rows, !c.readAt.IsZero()
	c.mu.Unlock()
	if held {
		return rows, nil
	}
	if err := c.read(ctx, app.queries); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rows, nil
}

// refreshRollCatalog is the worker job: it re-reads the rows once
// they are older than rollCatalogMaxAge, off the cycle.
func refreshRollCatalog(ctx context.Context, deps module.Deps) {
	q := deps.DB()
	c := rollCatalogFor(q)
	c.mu.Lock()
	fresh := !c.readAt.IsZero() && time.Since(c.readAt) < rollCatalogMaxAge
	c.mu.Unlock()
	if fresh {
		return
	}
	deps.Background(func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := c.read(rctx, q); err != nil {
			logging.Errorf("contracts: roll catalog: %v", err)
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

// abyssalRollControls holds the shared per-family/size/module roll filter
// controls used by both Contract Search and Abyssal Marketplace.
type abyssalRollControls struct {
	Sizes          []string
	SourceMods     []string
	RollSliders    []rollSlider
	RollAttrNames  map[int64]string
	RollCatalogURL string
}

// buildAbyssalRollControls prunes invalid attribute IDs from rollMin and
// rollMax, computes the per-family/size variant metadata and cached JSON
// catalog, and builds the ordered roll sliders for contracts.js.
func (app *mod) buildAbyssalRollControls(ctx context.Context, family, size string, rollMin, rollMax map[int64]float64) abyssalRollControls {
	var out abyssalRollControls
	rollIDs, err := app.queries.ListAbyssalRollAttributeIDs(ctx)
	if err != nil {
		return out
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
	if rows, err := app.queries.ListSDEAttributeTypesByIDs(ctx, rollIDs); err == nil {
		for _, row := range rows {
			names[row.AttributeID] = attrDisplayName(row.AttributeID, row.Name)
		}
	}
	out.RollAttrNames = names

	familyMeta := map[string]map[int64]*rollAttrMeta{}
	familyMetaBySize := map[string]map[string]map[int64]*rollAttrMeta{}
	familySizes := map[string][]string{}
	familyModules := map[string]map[string][]string{}

	if rows, err := app.familyMetaVariants(ctx); err == nil {
		type varEntry struct {
			name string
			val  float64
			size string
		}
		type attrAccum struct {
			unitID   int64
			highGood bool
			minMult  float64
			maxMult  float64
			sdeName  string
			variants []varEntry
		}
		accum := map[string]map[int64]*attrAccum{}
		accumBySize := map[string]map[string]map[int64]*attrAccum{}
		familySizesSet := map[string]map[string]bool{}
		familyModulesSet := map[string]map[string]map[string]bool{}

		for _, r := range rows {
			fMap := accum[r.Family]
			if fMap == nil {
				fMap = map[int64]*attrAccum{}
				accum[r.Family] = fMap
			}
			a := fMap[r.AttributeID]
			if a == nil {
				a = &attrAccum{
					unitID:   r.UnitID,
					highGood: r.HighIsGood != 0,
					minMult:  r.MinMult,
					maxMult:  r.MaxMult,
					sdeName:  r.AttrSdeName,
				}
				fMap[r.AttributeID] = a
			}
			if r.MinMult < a.minMult {
				a.minMult = r.MinMult
			}
			if r.MaxMult > a.maxMult {
				a.maxMult = r.MaxMult
			}
			sz := detectModuleSize(r.SourceName)
			a.variants = append(a.variants, varEntry{name: r.SourceName, val: r.BaseValue, size: sz})

			if sz != "" {
				if familySizesSet[r.Family] == nil {
					familySizesSet[r.Family] = map[string]bool{}
				}
				familySizesSet[r.Family][sz] = true

				if accumBySize[r.Family] == nil {
					accumBySize[r.Family] = map[string]map[int64]*attrAccum{}
				}
				if accumBySize[r.Family][sz] == nil {
					accumBySize[r.Family][sz] = map[int64]*attrAccum{}
				}
				sAttr := accumBySize[r.Family][sz][r.AttributeID]
				if sAttr == nil {
					sAttr = &attrAccum{
						unitID:   r.UnitID,
						highGood: r.HighIsGood != 0,
						minMult:  r.MinMult,
						maxMult:  r.MaxMult,
						sdeName:  r.AttrSdeName,
					}
					accumBySize[r.Family][sz][r.AttributeID] = sAttr
				}
				if r.MinMult < sAttr.minMult {
					sAttr.minMult = r.MinMult
				}
				if r.MaxMult > sAttr.maxMult {
					sAttr.maxMult = r.MaxMult
				}
				sAttr.variants = append(sAttr.variants, varEntry{name: r.SourceName, val: r.BaseValue, size: sz})
			}

			if familyModulesSet[r.Family] == nil {
				familyModulesSet[r.Family] = map[string]map[string]bool{}
			}
			if familyModulesSet[r.Family][sz] == nil {
				familyModulesSet[r.Family][sz] = map[string]bool{}
			}
			familyModulesSet[r.Family][sz][r.SourceName] = true
		}

		buildMetaFromAccum := func(attrID int64, a *attrAccum) *rollAttrMeta {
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
			}
		}

		sizeOrder := map[string]int{
			"Small": 1, "Medium": 2, "Large": 3, "X-Large": 4, "Capital": 5,
		}

		for fam, aMap := range accum {
			familyMeta[fam] = map[int64]*rollAttrMeta{}
			for attrID, a := range aMap {
				if meta := buildMetaFromAccum(attrID, a); meta != nil {
					familyMeta[fam][attrID] = meta
				}
			}

			if sMap, ok := accumBySize[fam]; ok {
				familyMetaBySize[fam] = map[string]map[int64]*rollAttrMeta{}
				for sz, szAttrMap := range sMap {
					familyMetaBySize[fam][sz] = map[int64]*rollAttrMeta{}
					for attrID, a := range szAttrMap {
						if meta := buildMetaFromAccum(attrID, a); meta != nil {
							familyMetaBySize[fam][sz][attrID] = meta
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
					ri, rj := sizeOrder[sizes[i]], sizeOrder[sizes[j]]
					if ri != rj {
						return ri < rj
					}
					return sizes[i] < sizes[j]
				})
				familySizes[fam] = sizes
			}

			if modMap, ok := familyModulesSet[fam]; ok {
				familyModules[fam] = map[string][]string{}
				for sz, namesMap := range modMap {
					var list []string
					for name := range namesMap {
						list = append(list, name)
					}
					sort.Strings(list)
					familyModules[fam][sz] = list
				}
			}
		}
	}

	sliderFor := func(id int64) rollSlider {
		name := names[id]
		if name == "" {
			name = fmt.Sprintf("Attribute #%d", id)
		}
		s := rollSlider{ID: id, Name: name}
		if v, ok := rollMin[id]; ok {
			s.Min, s.MinSet = int(math.Round(v*100)), true
		}
		if v, ok := rollMax[id]; ok {
			s.Max, s.MaxSet = int(math.Round(v*100)), true
		}
		var meta *rollAttrMeta
		if size != "" && familyMetaBySize[family] != nil && familyMetaBySize[family][size] != nil {
			meta = familyMetaBySize[family][size][id]
		}
		if meta == nil && familyMeta[family] != nil {
			meta = familyMeta[family][id]
		}
		if meta != nil {
			s.Unit = meta.Unit
			s.MinVal = meta.MinVal
			s.MaxVal = meta.MaxVal
			s.Worst = meta.Worst
			s.Best = meta.Best
			s.HighGood = meta.HighGood
			s.RangeText = meta.RangeText
			s.Marks = meta.Marks
		}
		return s
	}

	byFamily := map[string][]int64{}
	if rows, err := app.queries.ListAbyssalFamilyRollAttributesAll(ctx); err == nil {
		for _, row := range rows {
			byFamily[row.Family] = append(byFamily[row.Family], row.AttributeID)
		}
	}
	famSlugs := make([]string, 0, len(byFamily))
	for slug := range byFamily {
		famSlugs = append(famSlugs, slug)
	}
	sort.Strings(famSlugs)
	catalog := make([]rollFamilyGroup, 0, len(famSlugs))
	for _, slug := range famSlugs {
		var metas []rollAttrMeta
		if fm, ok := familyMeta[slug]; ok {
			for _, attrID := range byFamily[slug] {
				if m, okM := fm[attrID]; okM {
					metas = append(metas, *m)
				}
			}
		}
		metaBySize := map[string][]rollAttrMeta{}
		if fmb, ok := familyMetaBySize[slug]; ok {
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
			Sizes:      familySizes[slug],
			Modules:    familyModules[slug],
			MetaBySize: metaBySize,
		})
	}
	out.Sizes = familySizes[family]
	if family != "" {
		if size != "" && familyModules[family] != nil {
			out.SourceMods = familyModules[family][size]
		} else if familyModules[family] != nil {
			var allMods []string
			for _, list := range familyModules[family] {
				allMods = append(allMods, list...)
			}
			sort.Strings(allMods)
			out.SourceMods = allMods
		}
	}
	if payload, err := json.Marshal(catalog); err == nil {
		out.RollCatalogURL = "/contracts/search/rolls.json?v=" + app.storeRollCatalog(payload)
	}

	famAttrs := byFamily[family]
	if family != "" && famAttrs == nil {
		if rows, err := app.queries.ListAbyssalFamilyRollAttributes(ctx, family); err == nil {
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
		s := sliderFor(id)
		s.Visible = true
		out.RollSliders = append(out.RollSliders, s)
	}
	for _, id := range rollIDs {
		if !visible[id] {
			out.RollSliders = append(out.RollSliders, sliderFor(id))
		}
	}
	return out
}
