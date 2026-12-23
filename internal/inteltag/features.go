package inteltag

import (
	"math"
	"strings"
	"unicode"
)

// Small EVE domain keyword tables used as orthographic/context signals.
var (
	gateWords = map[string]bool{
		"gate": true, "stargate": true, "gates": true, "ig": true,
	}
	dirPreps = map[string]bool{
		"to": true, "on": true, "at": true, "from": true, "into": true,
		"toward": true, "towards": true, "->": true, "=>": true, "-->": true,
		"<-": true, "left": true, "heading": true, "headed": true, "warping": true,
		"jumping": true, "jumped": true, "going": true, "inbound": true, "outbound": true,
	}
	clearWords = map[string]bool{
		"clr": true, "clear": true, "cleared": true, "gone": true, "empty": true,
	}
	movingWords = map[string]bool{
		"moving": true, "warping": true, "warped": true, "jumping": true, "jumped": true,
		"heading": true, "headed": true, "going": true, "left": true, "leaving": true,
		"inbound": true, "outbound": true, "in": true, "out": true, "passing": true,
	}
	campWords = map[string]bool{
		"camp": true, "camping": true, "camped": true, "gatecamp": true, "gc": true,
		"bubble": true, "bubbles": true, "bubbled": true, "drag": true,
	}
	hostileCountNouns = map[string]bool{
		"red": true, "reds": true, "neut": true, "neuts": true, "hostile": true,
		"hostiles": true, "gang": true, "fleet": true, "pilots": true, "pilot": true,
		"spike": true, "spiked": true, "local": true, "ships": true,
	}
	nonShipObjectWords = map[string]bool{
		"container": true, "containers": true, "billboard": true, "wreck": true, "wrecks": true,
		"stargate": true, "concord": true, "jetcan": true, "depot": true, "mtu": true,
		"beacon": true, "asteroid": true, "moon": true, "planet": true, "sun": true,
		"belt": true, "station": true, "customs": true, "office": true, "sentry": true,
		"probe": true, "probes": true, "secure": true, "standard": true, "audit": true,
		"log": true, "large": true, "medium": true, "small": true, "giant": true,
		"freight": true, "cargo": true, "drone": true, "drones": true, "mobile": true,
		"tractor": true, "unit": true, "warp": true, "disruptor": true, "bubble": true,
		"signature": true, "sig": true, "wormhole": true, "combat": true, "site": true,
		"hub": true, "forsaken": true, "sanctum": true, "haven": true,
	}
	structureKeywords = map[string]bool{
		"fortizar": true, "keepstar": true, "astrahus": true, "raitaru": true,
		"azbel": true, "sotiyo": true, "athanor": true, "tatara": true,
		"ansiblex": true, "tenebrex": true, "pharolux": true, "metenox": true,
		"palatine": true, "citadel": true, "jammer": true, "drill": true,
		"control": true, "tower": true, "jump": true, "bridge": true,
		"marginis": true, "moreau": true, "prometheus": true, "horizon": true, "draccous": true,
		"upwell": true, "cyno": true, "skyhook": true, "poco": true, "ihub": true, "tcu": true,
	}
	commonProseWords = map[string]bool{
		"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "in": true,
		"on": true, "at": true, "to": true, "from": true, "by": true, "with": true, "for": true,
		"is": true, "are": true, "was": true, "were": true, "be": true, "has": true, "have": true,
		"just": true, "still": true, "there": true, "here": true, "now": true, "up": true,
		"down": true, "out": true, "off": true, "over": true, "status": true, "stat": true,
		"anyone": true, "any": true, "no": true, "nv": true, "vis": true, "visual": true,
		"tackled": true, "holding": true, "spotted": true, "seen": true, "saw": true,
		"nano": true, "gang": true, "fleet": true, "spiked": true, "local": true, "ess": true,
		"connection": true, "thera": true, "gate": true, "gates": true, "clr": true, "clear": true,
		"left": true, "moving": true, "warping": true, "jumping": true, "jumped": true,
		"camp": true, "camping": true, "hostile": true, "hostiles": true, "red": true, "reds": true,
		"neut": true, "neuts": true, "pilots": true, "ships": true, "ship": true, "pod": true,
		"pods": true, "cyno": true, "bridging": true, "undock": true, "docked": true, "cloaked": true,
		"wormhole": true, "sig": true, "forsaken": true, "hub": true, "anom": true, "site": true,
		"system": true, "minmatar": true, "amarr": true, "caldari": true, "gallente": true,
	}
)

// damerauDist computes optimal string alignment (Damerau-Levenshtein) distance on runes.
func damerauDist(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	if la > 48 {
		ra, la = ra[:48], 48
	}
	if lb > 48 {
		rb, lb = rb[:48], 48
	}
	prev2 := make([]int, lb+1)
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			v := prev[j] + 1
			if cur[j-1]+1 < v {
				v = cur[j-1] + 1
			}
			if prev[j-1]+cost < v {
				v = prev[j-1] + cost
			}
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				if prev2[j-2]+1 < v {
					v = prev2[j-2] + 1
				}
			}
			cur[j] = v
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[lb]
}

// FuzzySim returns (sim [0..1], editDist, isPrefixMatch) between two lowercased strings.
// Handles dropped hyphens in nullsec codes ("1dq1a" <-> "1dq1-a"), short nullsec prefixes
// ("1dq" -> "1dq1-a"), and pluralized ship names ("munins" -> "munin", "sabres" -> "sabre").
func FuzzySim(a, b string) (float32, int, bool) {
	if a == "" || b == "" {
		return 0, 99, false
	}
	if a == b {
		return 1.0, 0, true
	}
	la, lb := len([]rune(a)), len([]rune(b))
	maxL := max(la, lb)
	d := damerauDist(a, b)
	if strings.ContainsRune(b, '-') && !strings.ContainsRune(a, '-') {
		bNoDash := strings.ReplaceAll(b, "-", "")
		if a == bNoDash {
			return 0.96, 1, true
		}
		if dd := damerauDist(a, bNoDash); dd+1 < d {
			d = dd + 1
		}
	}
	if la >= 5 && strings.HasSuffix(a, "s") && strings.TrimSuffix(a, "s") == b {
		return 0.95, 1, true
	}
	sim := float32(1.0 - float64(d)/float64(maxL))
	if sim < 0 {
		sim = 0
	}
	pref := (la >= 4 && strings.HasPrefix(b, a)) || (la >= 3 && strings.ContainsRune(b, '-') && strings.HasPrefix(b, a))
	if pref && sim < 0.85 {
		sim = 0.85
	}
	return sim, d, pref
}

func hashFeat(s string, buckets int) int {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return int(h % uint32(buckets))
}

func tokenHashIDs(tok Token, buckets int) []int {
	ids := make([]int, 0, 24)
	w := tok.Clean
	ids = append(ids, hashFeat("w:"+w, buckets))
	ids = append(ids, hashFeat("sh:"+tokShape(tok.Text), buckets))
	if len(w) > 0 {
		padded := "^" + w + "$"
		for n := 2; n <= 4; n++ {
			for i := 0; i+n <= len(padded) && len(ids) < 32; i++ {
				ids = append(ids, hashFeat("g"+string(rune('0'+n))+":"+padded[i:i+n], buckets))
			}
		}
	}
	return ids
}

func tokShape(s string) string {
	s = strings.TrimRight(s, "*")
	var b strings.Builder
	var last rune
	for _, r := range s {
		c := r
		switch {
		case unicode.IsUpper(r):
			c = 'X'
		case unicode.IsLower(r):
			c = 'x'
		case unicode.IsDigit(r):
			c = 'd'
		}
		if c != last {
			b.WriteRune(c)
			last = c
		}
	}
	return b.String()
}

const tokDenseDim = 48

func extractTokenFeatures(span string, toks []Token, inp CardInput) [][]float32 {
	n := len(toks)
	out := make([][]float32, n)
	if n == 0 {
		return out
	}
	words := make([]string, n)
	for i, t := range toks {
		words[i] = t.Clean
	}
	pilotSet := map[string]bool{}
	shipSet := map[string]bool{}
	sysSet := map[string]bool{}
	nbSet := map[string]bool{}
	for _, e := range inp.Pilots {
		pilotSet[strings.ToLower(e.Name)] = true
	}
	for _, e := range inp.Ships {
		shipSet[strings.ToLower(e.Name)] = true
	}
	for _, e := range inp.Systems {
		sysSet[strings.ToLower(e.Name)] = true
	}
	for _, e := range inp.Neighbours {
		nbSet[strings.ToLower(e.Name)] = true
	}

	inParens := make([]bool, n)
	depth := 0
	for i, t := range toks {
		if t.Text == "(" || t.Text == "[" {
			depth++
		} else if t.Text == ")" || t.Text == "]" {
			if depth > 0 {
				depth--
			}
		} else if depth > 0 {
			inParens[i] = true
		}
	}

	hasQuestion := strings.Contains(span, "?")
	spanLenF := float32(math.Log1p(float64(n)) / 4.0)

	for i, t := range toks {
		v := make([]float32, tokDenseDim)
		w := words[i]
		raw := strings.TrimRight(t.Text, "*")
		var hasUpper, hasLower, hasDigit, hasHyphen, hasApos bool
		allUpper := len(raw) > 0
		for _, r := range raw {
			if unicode.IsUpper(r) {
				hasUpper = true
			} else if unicode.IsLower(r) {
				hasLower = true
				allUpper = false
			} else if unicode.IsDigit(r) {
				hasDigit = true
			} else if r == '-' {
				hasHyphen = true
			} else if r == '\'' || r == '’' {
				hasApos = true
			}
		}
		if hasUpper && len(raw) > 0 && unicode.IsUpper(rune(raw[0])) {
			v[0] = 1
		}
		if allUpper && hasUpper {
			v[1] = 1
		}
		if hasUpper && hasLower {
			v[2] = 1
		}
		if hasDigit {
			v[3] = 1
		}
		if hasHyphen {
			v[4] = 1
		}
		if hasApos {
			v[5] = 1
		}
		if t.HasStar {
			v[6] = 1
		}
		if i > 0 && toks[i-1].HasStar {
			v[7] = 1
		}
		if i > 0 && t.Start-toks[i-1].End >= 2 {
			v[8] = 1
		}
		if inParens[i] {
			v[9] = 1
		}
		if sysCodeRe.MatchString(w) || whCodeRe.MatchString(w) {
			v[10] = 1
		}
		if celestRe.MatchString(w) {
			v[11] = 1
		}
		if _, ok := parseCountToken(t.Text); ok {
			v[12] = 1
		}
		if gateWords[w] {
			v[13] = 1
		}
		if dirPreps[w] {
			v[14] = 1
		}
		if clearWords[w] {
			v[15] = 1
		}
		if movingWords[w] {
			v[16] = 1
		}
		if campWords[w] {
			v[17] = 1
		}
		if hostileCountNouns[w] {
			v[18] = 1
		}
		if nonShipObjectWords[w] {
			v[19] = 1
		}
		if structureKeywords[w] {
			v[20] = 1
		}
		if commonProseWords[w] {
			v[21] = 1
		}
		if hasQuestion {
			v[22] = 1
		}
		v[23] = spanLenF
		v[24] = float32(i) / float32(max(1, n-1))
		if i == 0 {
			v[25] = 1
		}
		if i == n-1 {
			v[26] = 1
		}
		v[27] = float32(min(len(w), 16)) / 16.0

		var bestNb, bestSys, bestShip, bestPilot float32
		if len(w) >= 3 {
			for _, e := range inp.Neighbours {
				if sim, _, _ := FuzzySim(w, strings.ToLower(e.Name)); sim > bestNb {
					bestNb = sim
				}
			}
			for _, e := range inp.Systems {
				if sim, _, _ := FuzzySim(w, strings.ToLower(e.Name)); sim > bestSys {
					bestSys = sim
				}
			}
			for _, e := range inp.Ships {
				if sim, _, _ := FuzzySim(w, strings.ToLower(e.Name)); sim > bestShip {
					bestShip = sim
				}
			}
			for _, e := range inp.Pilots {
				if sim, _, _ := FuzzySim(w, strings.ToLower(e.Name)); sim > bestPilot {
					bestPilot = sim
				}
			}
		}
		v[28] = bestNb
		v[29] = bestSys
		v[30] = bestShip
		v[31] = bestPilot
		out[i] = v
	}

	markBIOES := func(set map[string]bool, baseIdx int) {
		for i := range n {
			for m := 1; m <= 4 && i+m <= n; m++ {
				phrase := strings.Join(words[i:i+m], " ")
				if phrase == "" || !set[phrase] {
					continue
				}
				if m == 1 {
					out[i][baseIdx+3] = 1
				} else {
					out[i][baseIdx+0] = 1
					out[i+m-1][baseIdx+2] = 1
					for k := 1; k < m-1; k++ {
						out[i+k][baseIdx+1] = 1
					}
				}
			}
		}
	}
	markBIOES(pilotSet, 32)
	markBIOES(shipSet, 36)
	markBIOES(sysSet, 40)
	markBIOES(nbSet, 44)
	return out
}

func buildCountFeatures(toks []Token, idx int) [countFeatDim]float32 {
	var f [countFeatDim]float32
	raw := toks[idx].Text
	if strings.HasPrefix(raw, "+") {
		f[0] = 1
	}
	if strings.ContainsAny(strings.ToLower(raw), "x") {
		f[1] = 1
	}
	if _, ok := wordNumbers[toks[idx].Clean]; ok {
		f[2] = 1
	}
	if idx+1 < len(toks) && hostileCountNouns[toks[idx+1].Clean] {
		f[3] = 1
	}
	if idx+1 < len(toks) && (toks[idx+1].Clean == "pilots" || toks[idx+1].Clean == "pilot") {
		f[4] = 1
	}
	if idx > 0 && hostileCountNouns[toks[idx-1].Clean] {
		f[5] = 1
	}
	if celestRe.MatchString(toks[idx].Clean) || sysCodeRe.MatchString(toks[idx].Clean) {
		f[6] = 1
	}
	n, _ := parseCountToken(raw)
	f[7] = float32(math.Log1p(float64(n)) / 7.0)
	return f
}
