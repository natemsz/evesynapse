package inteltag

import (
	"bytes"
	_ "embed"
	"encoding/gob"
	"fmt"
	"io"
	"math"
	"math/rand"
	"sort"
	"strings"
	"unicode"

	"github.com/klauspost/compress/gzip"
)

const (
	maxModelBytes = 32 << 20 // 32 MiB uncompressed ceiling

	embBuckets = 4096
	embDim     = 32
	inDim      = embDim + tokDenseDim // 80
	hidDim     = 64
	poolDim    = hidDim * 2 // 128

	actionClasses = 4 // sighting, clear, moving, gate camp
	countFeatDim  = 8
	countInDim    = hidDim + poolDim + countFeatDim // 200
	countHid      = 48
	countClasses  = 3 // 0=none, 1=hostiles, 2=pilots

	pairFeatDim = 24
	pairInDim   = hidDim + poolDim + pairFeatDim // 216
	pairHid     = 64
	pairOut     = 2 // 0=entity claim, 1=direction claim (systems only)

	// Token BIOES tags:
	// 0: O
	// 1..4:  B/I/E/S-pilot
	// 5..8:  B/I/E/S-ship
	// 9..12: B/I/E/S-structure
	numBIOES = 13
)

var actionNames = [actionClasses]string{"sighting", "clear", "moving", "gate camp"}

// Lexicon answers which kinds of EVE name a lower-cased phrase is:
// "system", "ship", "area", or "pilot".
type Lexicon interface {
	Kinds(lower string) []string
}

// Span is a labeled byte range returned by TagWith.
type Span struct {
	Start, End int
	Kind       string
}

// Entity is one resolved SDE or character entity offered to the classifier.
type Entity struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// CardInput is one intel report's residue spans paired with the entities
// already resolved by deterministic parsing and sde_system_jumps neighbours.
type CardInput struct {
	ReportID   int64    `json:"report_id"`
	SystemID   int64    `json:"system_id"`
	Pilots     []Entity `json:"pilots"`
	Ships      []Entity `json:"ships"`
	Systems    []Entity `json:"systems"`
	Neighbours []Entity `json:"neighbours"`
	Spans      []string `json:"spans"`
}

// Claim is one structured reading emitted for a residue span.
type Claim struct {
	Span  string `json:"span"`
	Kind  string `json:"kind"`
	ID    int64  `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	N     int    `json:"n,omitempty"`
	Value int    `json:"value,omitempty"`
}

type linearLayer struct {
	In, Out int
	W       []float32
	B       []float32
}

func newLinear(rng *rand.Rand, in, out int) linearLayer {
	scale := float32(math.Sqrt(2.0 / float64(in+out)))
	w := make([]float32, out*in)
	for i := range w {
		w[i] = float32(rng.NormFloat64()) * scale
	}
	return linearLayer{In: in, Out: out, W: w, B: make([]float32, out)}
}

func (l *linearLayer) forward(x, y []float32) {
	in, out := l.In, l.Out
	w, b := l.W, l.B
	for o := 0; o < out; o++ {
		sum := b[o]
		row := w[o*in : (o+1)*in]
		for i := 0; i < in; i++ {
			sum += row[i] * x[i]
		}
		y[o] = sum
	}
}

func (l *linearLayer) backward(x, dy, dx, gW, gB []float32) {
	in, out := l.In, l.Out
	w := l.W
	for o := 0; o < out; o++ {
		d := dy[o]
		if d == 0 {
			continue
		}
		gB[o] += d
		row := w[o*in : (o+1)*in]
		gRow := gW[o*in : (o+1)*in]
		for i := 0; i < in; i++ {
			gRow[i] += d * x[i]
			if dx != nil {
				dx[i] += d * row[i]
			}
		}
	}
}

// Model is the compact pure-Go distilled neural intel classifier.
// Safe for concurrent read-only inference across goroutines.
type Model struct {
	Emb        []float32
	Proj       linearLayer
	Conv1      linearLayer
	Conv2      linearLayer
	BIO        linearLayer
	Trans      []float32
	Act1       linearLayer
	Act2       linearLayer
	Cnt1       linearLayer
	Cnt2       linearLayer
	Link1      linearLayer
	Link2      linearLayer
	ThreshAct  [actionClasses]float32
	ThreshLink [4]float32 // 0:sys, 1:dir, 2:ship, 3:pilot
	ThreshCnt  float32
	BIOBiasO   float32
}

// NewModel initializes a freshly seeded untrained Model.
func NewModel(seed int64) *Model {
	rng := rand.New(rand.NewSource(seed))
	emb := make([]float32, embBuckets*embDim)
	for i := range emb {
		emb[i] = float32(rng.NormFloat64()) * 0.08
	}
	return &Model{
		Emb:        emb,
		Proj:       newLinear(rng, inDim, hidDim),
		Conv1:      newLinear(rng, 3*hidDim, hidDim),
		Conv2:      newLinear(rng, 3*hidDim, hidDim),
		BIO:        newLinear(rng, hidDim, numBIOES),
		Trans:      make([]float32, (numBIOES+1)*numBIOES),
		Act1:       newLinear(rng, poolDim, 48),
		Act2:       newLinear(rng, 48, actionClasses),
		Cnt1:       newLinear(rng, countInDim, countHid),
		Cnt2:       newLinear(rng, countHid, countClasses),
		Link1:      newLinear(rng, pairInDim, pairHid),
		Link2:      newLinear(rng, pairHid, pairOut),
		ThreshAct:  [actionClasses]float32{0.5, 0.5, 0.5, 0.5},
		ThreshLink: [4]float32{0.5, 0.5, 0.5, 0.5},
		ThreshCnt:  0.5,
	}
}

type qTensor struct {
	Scale float32
	Data  []int8
}

func quantizeSlice(src []float32) qTensor {
	var mx float32
	for _, v := range src {
		if a := float32(math.Abs(float64(v))); a > mx {
			mx = a
		}
	}
	if mx < 1e-12 {
		return qTensor{Scale: 1, Data: make([]int8, len(src))}
	}
	scale := mx / 127.0
	inv := 127.0 / mx
	q := make([]int8, len(src))
	for i, v := range src {
		r := int(math.Round(float64(v * inv)))
		if r > 127 {
			r = 127
		} else if r < -127 {
			r = -127
		}
		q[i] = int8(r)
	}
	return qTensor{Scale: scale, Data: q}
}

func dequantizeSlice(q qTensor) []float32 {
	out := make([]float32, len(q.Data))
	for i, v := range q.Data {
		out[i] = float32(v) * q.Scale
	}
	return out
}

type qLinear struct {
	In  int
	Out int
	W   qTensor
	B   []float32
}

type quantizedModel struct {
	Version    int
	Emb        qTensor
	Proj       qLinear
	Conv1      qLinear
	Conv2      qLinear
	BIO        qLinear
	Trans      []float32
	Act1       qLinear
	Act2       qLinear
	Cnt1       qLinear
	Cnt2       qLinear
	Link1      qLinear
	Link2      qLinear
	ThreshAct  [actionClasses]float32
	ThreshLink [4]float32
	ThreshCnt  float32
	BIOBiasO   float32
}

func packLinear(l linearLayer) qLinear {
	return qLinear{In: l.In, Out: l.Out, W: quantizeSlice(l.W), B: l.B}
}

func unpackLinear(name string, q qLinear, wantIn, wantOut int) (linearLayer, error) {
	if q.In != wantIn || q.Out != wantOut {
		return linearLayer{}, fmt.Errorf("inteltag: %s shape %dx%d, want %dx%d", name, q.In, q.Out, wantIn, wantOut)
	}
	if len(q.W.Data) != wantIn*wantOut {
		return linearLayer{}, fmt.Errorf("inteltag: %s weights %d, want %d", name, len(q.W.Data), wantIn*wantOut)
	}
	if len(q.B) != wantOut {
		return linearLayer{}, fmt.Errorf("inteltag: %s bias %d, want %d", name, len(q.B), wantOut)
	}
	return linearLayer{In: q.In, Out: q.Out, W: dequantizeSlice(q.W), B: q.B}, nil
}

// Save writes the int8-quantized model as gzipped gob.
func (m *Model) Save(w io.Writer) error {
	qm := quantizedModel{
		Version:    2,
		Emb:        quantizeSlice(m.Emb),
		Proj:       packLinear(m.Proj),
		Conv1:      packLinear(m.Conv1),
		Conv2:      packLinear(m.Conv2),
		BIO:        packLinear(m.BIO),
		Trans:      m.Trans,
		Act1:       packLinear(m.Act1),
		Act2:       packLinear(m.Act2),
		Cnt1:       packLinear(m.Cnt1),
		Cnt2:       packLinear(m.Cnt2),
		Link1:      packLinear(m.Link1),
		Link2:      packLinear(m.Link2),
		ThreshAct:  m.ThreshAct,
		ThreshLink: m.ThreshLink,
		ThreshCnt:  m.ThreshCnt,
		BIOBiasO:   m.BIOBiasO,
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	if err := gob.NewEncoder(zw).Encode(&qm); err != nil {
		return err
	}
	return zw.Close()
}

// Load reads and validates a quantized model written by Save.
func Load(r io.Reader) (*Model, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	lr := io.LimitReader(zr, maxModelBytes+1)
	var qm quantizedModel
	if err := gob.NewDecoder(lr).Decode(&qm); err != nil {
		return nil, err
	}
	if lr.(*io.LimitedReader).N <= 0 {
		return nil, fmt.Errorf("inteltag: model exceeds %d bytes", maxModelBytes)
	}
	if qm.Version != 2 {
		return nil, fmt.Errorf("inteltag: unsupported model version %d", qm.Version)
	}
	if len(qm.Emb.Data) != embBuckets*embDim {
		return nil, fmt.Errorf("inteltag: embedding size %d, want %d", len(qm.Emb.Data), embBuckets*embDim)
	}
	if len(qm.Trans) != (numBIOES+1)*numBIOES {
		return nil, fmt.Errorf("inteltag: transition size %d, want %d", len(qm.Trans), (numBIOES+1)*numBIOES)
	}
	proj, err := unpackLinear("proj", qm.Proj, inDim, hidDim)
	if err != nil {
		return nil, err
	}
	conv1, err := unpackLinear("conv1", qm.Conv1, 3*hidDim, hidDim)
	if err != nil {
		return nil, err
	}
	conv2, err := unpackLinear("conv2", qm.Conv2, 3*hidDim, hidDim)
	if err != nil {
		return nil, err
	}
	bio, err := unpackLinear("bio", qm.BIO, hidDim, numBIOES)
	if err != nil {
		return nil, err
	}
	act1, err := unpackLinear("act1", qm.Act1, poolDim, 48)
	if err != nil {
		return nil, err
	}
	act2, err := unpackLinear("act2", qm.Act2, 48, actionClasses)
	if err != nil {
		return nil, err
	}
	cnt1, err := unpackLinear("cnt1", qm.Cnt1, countInDim, countHid)
	if err != nil {
		return nil, err
	}
	cnt2, err := unpackLinear("cnt2", qm.Cnt2, countHid, countClasses)
	if err != nil {
		return nil, err
	}
	link1, err := unpackLinear("link1", qm.Link1, pairInDim, pairHid)
	if err != nil {
		return nil, err
	}
	link2, err := unpackLinear("link2", qm.Link2, pairHid, pairOut)
	if err != nil {
		return nil, err
	}
	return &Model{
		Emb:        dequantizeSlice(qm.Emb),
		Proj:       proj,
		Conv1:      conv1,
		Conv2:      conv2,
		BIO:        bio,
		Trans:      qm.Trans,
		Act1:       act1,
		Act2:       act2,
		Cnt1:       cnt1,
		Cnt2:       cnt2,
		Link1:      link1,
		Link2:      link2,
		ThreshAct:  qm.ThreshAct,
		ThreshLink: qm.ThreshLink,
		ThreshCnt:  qm.ThreshCnt,
		BIOBiasO:   qm.BIOBiasO,
	}, nil
}

// Embedded distilled neural classifier weights (155 KB int8 gzipped).
// INTEL_TAGGER_WEIGHTS overrides this file at runtime.
//
//go:embed tagger.gob.gz
var defaultModel []byte

// Default loads the embedded model.
func Default() (*Model, error) {
	return Load(bytes.NewReader(defaultModel))
}

func sigmoid(x float32) float32 {
	if x < -15 {
		return 0
	}
	if x > 15 {
		return 1
	}
	return float32(1.0 / (1.0 + math.Exp(float64(-x))))
}

func silu(x float32) float32 {
	return x * sigmoid(x)
}

func dsilu(x float32) float32 {
	s := sigmoid(x)
	return s * (1.0 + x*(1.0-s))
}

func bioesAllowed(prev, cur int) bool {
	if cur == 0 || cur == 1 || cur == 4 || cur == 5 || cur == 8 || cur == 9 || cur == 12 {
		if prev == numBIOES {
			return true
		}
		if prev == 1 || prev == 2 || prev == 5 || prev == 6 || prev == 9 || prev == 10 {
			return false
		}
		return true
	}
	if prev == numBIOES {
		return false
	}
	curGrp := (cur - 1) / 4
	prevGrp := (prev - 1) / 4
	if prev == 0 || prevGrp != curGrp {
		return false
	}
	prevPos := (prev - 1) % 4
	return prevPos == 0 || prevPos == 1
}

type encCache struct {
	T       int
	HashIDs [][]int
	X       [][]float32
	Z0      [][]float32
	H0      [][]float32
	C1In    [][]float32
	Z1      [][]float32
	H1      [][]float32
	C2In    [][]float32
	Z2      [][]float32
	H2      [][]float32
	MaxIdx  []int
	Pool    []float32
}

func (m *Model) encode(span string, toks []Token, inp CardInput) *encCache {
	T := len(toks)
	c := &encCache{
		T:       T,
		HashIDs: make([][]int, T),
		X:       make([][]float32, T),
		Z0:      make([][]float32, T),
		H0:      make([][]float32, T),
		C1In:    make([][]float32, T),
		Z1:      make([][]float32, T),
		H1:      make([][]float32, T),
		C2In:    make([][]float32, T),
		Z2:      make([][]float32, T),
		H2:      make([][]float32, T),
		MaxIdx:  make([]int, hidDim),
		Pool:    make([]float32, poolDim),
	}
	if T == 0 {
		return c
	}
	dense := extractTokenFeatures(span, toks, inp)
	for t := 0; t < T; t++ {
		ids := tokenHashIDs(toks[t], embBuckets)
		c.HashIDs[t] = ids
		x := make([]float32, inDim)
		inv := float32(1.0 / float64(max(1, len(ids))))
		for _, id := range ids {
			base := id * embDim
			for d := 0; d < embDim; d++ {
				x[d] += m.Emb[base+d] * inv
			}
		}
		copy(x[embDim:], dense[t])
		c.X[t] = x

		z0 := make([]float32, hidDim)
		h0 := make([]float32, hidDim)
		m.Proj.forward(x, z0)
		for d := 0; d < hidDim; d++ {
			h0[d] = silu(z0[d])
		}
		c.Z0[t], c.H0[t] = z0, h0
	}
	for t := 0; t < T; t++ {
		cin := make([]float32, 3*hidDim)
		if t > 0 {
			copy(cin[0:hidDim], c.H0[t-1])
		}
		copy(cin[hidDim:2*hidDim], c.H0[t])
		if t+1 < T {
			copy(cin[2*hidDim:3*hidDim], c.H0[t+1])
		}
		z1 := make([]float32, hidDim)
		h1 := make([]float32, hidDim)
		m.Conv1.forward(cin, z1)
		for d := 0; d < hidDim; d++ {
			h1[d] = c.H0[t][d] + silu(z1[d])
		}
		c.C1In[t], c.Z1[t], c.H1[t] = cin, z1, h1
	}
	for t := 0; t < T; t++ {
		cin := make([]float32, 3*hidDim)
		if t >= 2 {
			copy(cin[0:hidDim], c.H1[t-2])
		}
		copy(cin[hidDim:2*hidDim], c.H1[t])
		if t+2 < T {
			copy(cin[2*hidDim:3*hidDim], c.H1[t+2])
		}
		z2 := make([]float32, hidDim)
		h2 := make([]float32, hidDim)
		m.Conv2.forward(cin, z2)
		for d := 0; d < hidDim; d++ {
			h2[d] = c.H1[t][d] + silu(z2[d])
		}
		c.C2In[t], c.Z2[t], c.H2[t] = cin, z2, h2
	}
	invT := float32(1.0 / float64(T))
	for d := 0; d < hidDim; d++ {
		mx := float32(-1e9)
		mi := 0
		var sum float32
		for t := 0; t < T; t++ {
			v := c.H2[t][d]
			sum += v
			if v > mx {
				mx = v
				mi = t
			}
		}
		c.Pool[d] = mx
		c.MaxIdx[d] = mi
		c.Pool[hidDim+d] = sum * invT
	}
	return c
}

type pairCandidate struct {
	Kind      string
	KindIdx   int
	Entity    Entity
	IsNb      bool
	BestTok   int
	BestSim   float32
	Features  [pairFeatDim]float32
	MatchSpan [2]int
}

func buildPairCandidates(span string, toks []Token, inp CardInput) []pairCandidate {
	n := len(toks)
	if n == 0 {
		return nil
	}
	words := make([]string, n)
	for i, t := range toks {
		words[i] = t.Clean
	}
	lowSpan := strings.ToLower(strings.TrimSpace(span))
	hasQ := strings.Contains(span, "?")
	hasObjWord := false
	for _, w := range words {
		if nonShipObjectWords[w] {
			hasObjWord = true
			break
		}
	}
	pilotExact := map[string]bool{}
	for _, p := range inp.Pilots {
		pilotExact[strings.ToLower(p.Name)] = true
	}

	type rawCand struct {
		kind    string
		kindIdx int
		ent     Entity
		isNb    bool
	}
	var raw []rawCand
	seenSys := map[int64]bool{}
	for _, e := range inp.Systems {
		if !seenSys[e.ID] {
			seenSys[e.ID] = true
			raw = append(raw, rawCand{"system", 0, e, false})
		}
	}
	for _, e := range inp.Neighbours {
		if !seenSys[e.ID] {
			seenSys[e.ID] = true
			raw = append(raw, rawCand{"system", 0, e, true})
		}
	}
	for _, e := range inp.Ships {
		raw = append(raw, rawCand{"ship", 1, e, false})
	}
	for _, e := range inp.Pilots {
		raw = append(raw, rawCand{"pilot", 2, e, false})
	}

	out := make([]pairCandidate, len(raw))
	bestByKind := [3]float32{}
	secondByKind := [3]float32{}

	for idx, rc := range raw {
		ename := strings.ToLower(strings.TrimSpace(rc.ent.Name))
		ewords := strings.Fields(ename)
		ewLen := len(ewords)
		if ewLen == 0 {
			continue
		}
		var bestSim float32
		bestDist := 99
		bestPref := false
		bestS, bestE := 0, 1
		exactWhole := lowSpan == ename || strings.TrimRight(lowSpan, "*") == ename
		exactSub := false
		hasStar := false

		minW := max(1, ewLen-1)
		maxW := min(n, ewLen+1)
		for wlen := minW; wlen <= maxW; wlen++ {
			for i := 0; i+wlen <= n; i++ {
				phrase := strings.Join(words[i:i+wlen], " ")
				if phrase == "" {
					continue
				}
				sim, d, pref := FuzzySim(phrase, ename)
				if rc.kindIdx == 1 && strings.HasSuffix(phrase, "s") && len(phrase) > 3 {
					s2, d2, p2 := FuzzySim(strings.TrimSuffix(phrase, "s"), ename)
					if s2 > sim {
						sim, d, pref = s2, d2, p2
					}
				}
				if sim > bestSim || (sim == bestSim && d < bestDist) {
					bestSim, bestDist, bestPref = sim, d, pref
					bestS, bestE = i, i+wlen
					if d == 0 {
						exactSub = true
					}
					hasStar = toks[i+wlen-1].HasStar
				}
			}
		}

		nextGate := (bestE < n && gateWords[words[bestE]]) || (bestE+1 < n && gateWords[words[bestE+1]])
		prevGate := bestS > 0 && gateWords[words[bestS-1]]
		prevDir := (bestS > 0 && dirPreps[words[bestS-1]]) || (bestS > 1 && dirPreps[words[bestS-2]])
		nextCapWord := bestE < n && len(toks[bestE].Text) > 0 && unicode.IsUpper(rune(toks[bestE].Text[0])) && !commonProseWords[words[bestE]] && !gateWords[words[bestE]]
		nextCapGate := bestE < n && (toks[bestE].Text == "Gate" || toks[bestE].Text == "Gate*")
		inPilotsAlso := pilotExact[ename]
		isStructWord := structureKeywords[ename]

		var f [pairFeatDim]float32
		f[rc.kindIdx] = 1.0
		if rc.isNb {
			f[3] = 1.0
		}
		if exactWhole {
			f[4] = 1.0
		}
		if exactSub {
			f[5] = 1.0
		}
		f[6] = bestSim
		switch bestDist {
		case 0:
			f[7] = 1.0
		case 1:
			f[8] = 1.0
		case 2:
			f[9] = 1.0
		}
		if bestPref {
			f[10] = 1.0
		}
		if hasStar {
			f[11] = 1.0
		}
		if nextGate || prevGate {
			f[12] = 1.0
		}
		if prevDir {
			f[13] = 1.0
		}
		if hasQ {
			f[14] = 1.0
		}
		if hasObjWord {
			f[15] = 1.0
		}
		if nextCapWord {
			f[16] = 1.0
		}
		if nextCapGate {
			f[17] = 1.0
		}
		if inPilotsAlso {
			f[18] = 1.0
		}
		if isStructWord {
			f[19] = 1.0
		}
		matchedLen := len([]rune(strings.Join(words[bestS:bestE], " ")))
		entLen := len([]rune(ename))
		f[20] = float32(min(matchedLen, entLen)) / float32(max(1, max(matchedLen, entLen)))
		f[21] = float32(bestE-bestS) / float32(n)
		f[22] = float32(min(entLen, 16)) / 16.0

		out[idx] = pairCandidate{
			Kind:      rc.kind,
			KindIdx:   rc.kindIdx,
			Entity:    rc.ent,
			IsNb:      rc.isNb,
			BestTok:   bestS,
			BestSim:   bestSim,
			Features:  f,
			MatchSpan: [2]int{bestS, bestE},
		}
		if bestSim > bestByKind[rc.kindIdx] {
			secondByKind[rc.kindIdx] = bestByKind[rc.kindIdx]
			bestByKind[rc.kindIdx] = bestSim
		} else if bestSim > secondByKind[rc.kindIdx] {
			secondByKind[rc.kindIdx] = bestSim
		}
	}
	for i := range out {
		k := out[i].KindIdx
		if out[i].BestSim == bestByKind[k] {
			out[i].Features[23] = out[i].BestSim - secondByKind[k]
		} else {
			out[i].Features[23] = out[i].BestSim - bestByKind[k]
		}
	}
	return out
}

func (m *Model) viterbiBIOES(emit [][]float32) []int {
	T := len(emit)
	if T == 0 {
		return nil
	}
	score := make([][]float64, T)
	back := make([][]int, T)
	for t := 0; t < T; t++ {
		score[t] = make([]float64, numBIOES)
		back[t] = make([]int, numBIOES)
	}
	for l := 0; l < numBIOES; l++ {
		if bioesAllowed(numBIOES, l) {
			score[0][l] = float64(emit[0][l]) + float64(m.Trans[numBIOES*numBIOES+l])
		} else {
			score[0][l] = math.Inf(-1)
		}
	}
	for t := 1; t < T; t++ {
		for l := 0; l < numBIOES; l++ {
			best := math.Inf(-1)
			arg := 0
			for p := 0; p < numBIOES; p++ {
				if !bioesAllowed(p, l) {
					continue
				}
				s := score[t-1][p] + float64(m.Trans[p*numBIOES+l])
				if s > best {
					best, arg = s, p
				}
			}
			score[t][l] = best + float64(emit[t][l])
			back[t][l] = arg
		}
	}
	path := make([]int, T)
	best := math.Inf(-1)
	for l := 0; l < numBIOES; l++ {
		if l == 1 || l == 2 || l == 5 || l == 6 || l == 9 || l == 10 {
			continue
		}
		if score[T-1][l] > best {
			best = score[T-1][l]
			path[T-1] = l
		}
	}
	for t := T - 1; t > 0; t-- {
		path[t-1] = back[t][path[t]]
	}
	return path
}

// PredictCard runs pure-Go neural inference over one residue card and returns canonical claims.
func (m *Model) PredictCard(inp CardInput) []Claim {
	var claims []Claim
	for _, span := range inp.Spans {
		toks := Tokenize(span)
		T := len(toks)
		if T == 0 {
			continue
		}
		enc := m.encode(span, toks, inp)
		seenKey := map[string]bool{}
		addClaim := func(c Claim) {
			k := fmt.Sprintf("%s|%s|%d|%s|%d", c.Span, c.Kind, c.ID, strings.ToLower(c.Name), c.N)
			if seenKey[k] {
				return
			}
			seenKey[k] = true
			claims = append(claims, c)
		}

		// 1. Pairwise Entity Linker (listed systems, directions, ships, pilots)
		linkedNames := map[string]bool{}
		linkedAny := map[string]bool{}
		linkedTok := make([]bool, T)
		cands := buildPairCandidates(span, toks, inp)
		for _, cd := range cands {
			pin := make([]float32, pairInDim)
			copy(pin[0:hidDim], enc.H2[cd.BestTok])
			copy(pin[hidDim:hidDim+poolDim], enc.Pool)
			copy(pin[hidDim+poolDim:], cd.Features[:])
			lh1 := make([]float32, pairHid)
			la1 := make([]float32, pairHid)
			m.Link1.forward(pin, lh1)
			for i := range lh1 {
				la1[i] = silu(lh1[i])
			}
			llog := make([]float32, pairOut)
			m.Link2.forward(la1, llog)

			p0 := sigmoid(llog[0])
			var thr float32
			switch cd.KindIdx {
			case 0:
				thr = m.ThreshLink[0]
			case 1:
				thr = m.ThreshLink[2]
			case 2:
				thr = m.ThreshLink[3]
			}
			if p0 >= thr {
				addClaim(Claim{Span: span, Kind: cd.Kind, ID: cd.Entity.ID, Name: cd.Entity.Name})
				lname := strings.ToLower(cd.Entity.Name)
				linkedNames[cd.Kind+":"+lname] = true
				linkedAny[lname] = true
				for ti := cd.MatchSpan[0]; ti < cd.MatchSpan[1] && ti < T; ti++ {
					linkedTok[ti] = true
				}
			}
			if cd.KindIdx == 0 {
				p1 := sigmoid(llog[1])
				if p1 >= m.ThreshLink[1] {
					addClaim(Claim{Span: span, Kind: "direction", ID: cd.Entity.ID, Name: cd.Entity.Name})
				}
			}
		}

		// 2. BIOES sequence tagger (unlisted pilots, unlisted ships, structures)
		emit := make([][]float32, T)
		for t := 0; t < T; t++ {
			logits := make([]float32, numBIOES)
			m.BIO.forward(enc.H2[t], logits)
			logits[0] += m.BIOBiasO
			emit[t] = logits
		}
		path := m.viterbiBIOES(emit)
		for t := 0; t < T; {
			lab := path[t]
			if lab == 0 {
				t++
				continue
			}
			grp := (lab - 1) / 4
			pos := (lab - 1) % 4
			start := t
			end := t
			if pos == 0 {
				for end+1 < T && (path[end+1]-1)/4 == grp && ((path[end+1]-1)%4 == 1 || (path[end+1]-1)%4 == 2) {
					end++
					if (path[end]-1)%4 == 2 {
						break
					}
				}
			}
			byteS := toks[start].Start
			byteE := toks[end].End
			if toks[end].HasStar {
				byteE--
			}
			txt := strings.TrimSpace(span[byteS:byteE])
			if txt != "" {
				kind := "pilot"
				if grp == 1 {
					kind = "ship"
				} else if grp == 2 {
					kind = "structure"
				}
				ltxt := strings.ToLower(txt)
				allLinked := true
				for ti := start; ti <= end; ti++ {
					if !linkedTok[ti] {
						allLinked = false
						break
					}
				}
				if !linkedNames[kind+":"+ltxt] && !linkedAny[ltxt] && !allLinked {
					addClaim(Claim{Span: span, Kind: kind, Name: txt})
				}
			}
			t = end + 1
		}

		// 3. Span Action head
		ah1 := make([]float32, 48)
		aa1 := make([]float32, 48)
		m.Act1.forward(enc.Pool, ah1)
		for i := range ah1 {
			aa1[i] = silu(ah1[i])
		}
		alog := make([]float32, actionClasses)
		m.Act2.forward(aa1, alog)
		for a := 0; a < actionClasses; a++ {
			if sigmoid(alog[a]) >= m.ThreshAct[a] {
				addClaim(Claim{Span: span, Kind: "action", Name: actionNames[a]})
			}
		}

		// 4. Count Token head
		for t := 0; t < T; t++ {
			num, ok := parseCountToken(toks[t].Text)
			if !ok {
				continue
			}
			cin := make([]float32, countInDim)
			copy(cin[0:hidDim], enc.H2[t])
			copy(cin[hidDim:hidDim+poolDim], enc.Pool)
			cf := buildCountFeatures(toks, t)
			copy(cin[hidDim+poolDim:], cf[:])
			ch1 := make([]float32, countHid)
			ca1 := make([]float32, countHid)
			m.Cnt1.forward(cin, ch1)
			for i := range ch1 {
				ca1[i] = silu(ch1[i])
			}
			clog := make([]float32, countClasses)
			m.Cnt2.forward(ca1, clog)
			mx := max(clog[0], max(clog[1], clog[2]))
			e0, e1, e2 := math.Exp(float64(clog[0]-mx)), math.Exp(float64(clog[1]-mx)), math.Exp(float64(clog[2]-mx))
			se := e0 + e1 + e2
			p1, p2 := float32(e1/se), float32(e2/se)
			if p1 >= m.ThreshCnt && p1 >= p2 {
				addClaim(Claim{Span: span, Kind: "count", Name: "hostiles", N: num})
			} else if p2 >= m.ThreshCnt {
				addClaim(Claim{Span: span, Kind: "count", Name: "pilots", N: num})
			}
		}
	}
	if claims == nil {
		claims = []Claim{}
	}
	return claims
}

// TagWith labels a report's text using lex as the live EVE name lists,
// returning non-overlapping byte-offset spans (stripping trailing link stars).
func (m *Model) TagWith(text string, lex Lexicon) []Span {
	toks := Tokenize(text)
	T := len(toks)
	if T == 0 {
		return nil
	}
	words := make([]string, T)
	for i, tk := range toks {
		words[i] = tk.Clean
	}

	// 1. Pairwise Linker over lexicon-matched entities.
	// Score each candidate against its tight local window so long multi-entity
	// reports match the residue-span length distribution, and compute margin only
	// against overlapping/competing candidates of the same kind (not unrelated
	// entities elsewhere in the report).
	type lexMatch struct {
		kind    string
		kindIdx int
		ent     Entity
		tokS    int
		tokE    int
	}
	var lexMatches []lexMatch
	inp := CardInput{Spans: []string{text}}
	if lex != nil {
		seenSpan := map[string]bool{}
		var nextID int64 = 1
		for i := 0; i < T; i++ {
			for wlen := 4; wlen >= 1; wlen-- {
				if i+wlen > T {
					continue
				}
				phrase := strings.Join(words[i:i+wlen], " ")
				if phrase == "" {
					continue
				}
				kinds := lex.Kinds(phrase)
				if len(kinds) == 0 {
					continue
				}
				rawEnd := toks[i+wlen-1].End
				if toks[i+wlen-1].HasStar {
					rawEnd--
				}
				rawName := strings.TrimSpace(text[toks[i].Start:rawEnd])
				if rawName == "" {
					continue
				}
				for _, k := range kinds {
					var ki int
					switch k {
					case "system":
						ki = 0
					case "ship":
						ki = 1
					case "pilot":
						ki = 2
					default:
						continue
					}
					key := fmt.Sprintf("%d:%d:%d", ki, i, i+wlen)
					if seenSpan[key] {
						continue
					}
					seenSpan[key] = true
					ent := Entity{ID: nextID, Name: rawName}
					lexMatches = append(lexMatches, lexMatch{
						kind:    k,
						kindIdx: ki,
						ent:     ent,
						tokS:    i,
						tokE:    i + wlen,
					})
					switch ki {
					case 0:
						inp.Systems = append(inp.Systems, ent)
					case 1:
						inp.Ships = append(inp.Ships, ent)
					case 2:
						inp.Pilots = append(inp.Pilots, ent)
					}
					nextID++
				}
			}
		}
	}

	enc := m.encode(text, toks, inp)
	type scoredSpan struct {
		Span
		tokS, tokE int
		score      float32
	}
	var candsOut []scoredSpan

	for _, lm := range lexMatches {
		// Tight local window around [lm.tokS, lm.tokE): include 1 token before/after
		// only if it is a structural cue (gate, prep, count, parens, question),
		// otherwise keep the matched phrase itself as the span.
		wS, wE := lm.tokS, lm.tokE
		if wS > 0 && (dirPreps[words[wS-1]] || gateWords[words[wS-1]] || toks[wS-1].Text == "(") {
			wS--
		}
		if wE < T && (gateWords[words[wE]] || toks[wE].Text == ")" || toks[wE].Text == "?") {
			wE++
		}
		subText := text[toks[wS].Start:toks[wE-1].End]
		subToks := Tokenize(subText)
		if len(subToks) == 0 {
			continue
		}
		subInp := CardInput{Spans: []string{subText}}
		switch lm.kindIdx {
		case 0:
			subInp.Systems = []Entity{lm.ent}
		case 1:
			subInp.Ships = []Entity{lm.ent}
		case 2:
			subInp.Pilots = []Entity{lm.ent}
		}
		// Include any other lexicon match overlapping this window so collisions
		// (e.g. "Raitaru" pilot vs ship/structure, "Raven" vs "Raven Navy Issue")
		// compete cleanly on candidate features.
		for _, other := range lexMatches {
			if other.ent.ID == lm.ent.ID {
				continue
			}
			if other.tokE <= wS || other.tokS >= wE {
				continue
			}
			switch other.kindIdx {
			case 0:
				subInp.Systems = append(subInp.Systems, other.ent)
			case 1:
				subInp.Ships = append(subInp.Ships, other.ent)
			case 2:
				subInp.Pilots = append(subInp.Pilots, other.ent)
			}
		}
		subEnc := m.encode(subText, subToks, subInp)
		for _, cd := range buildPairCandidates(subText, subToks, subInp) {
			if cd.Entity.ID != lm.ent.ID {
				continue
			}
			pin := make([]float32, pairInDim)
			copy(pin[0:hidDim], subEnc.H2[cd.BestTok])
			copy(pin[hidDim:hidDim+poolDim], subEnc.Pool)
			copy(pin[hidDim+poolDim:], cd.Features[:])
			lh1 := make([]float32, pairHid)
			la1 := make([]float32, pairHid)
			m.Link1.forward(pin, lh1)
			for i := range lh1 {
				la1[i] = silu(lh1[i])
			}
			llog := make([]float32, pairOut)
			m.Link2.forward(la1, llog)
			p0 := sigmoid(llog[0])
			var thr float32
			switch cd.KindIdx {
			case 0:
				thr = m.ThreshLink[0]
			case 1:
				thr = m.ThreshLink[2]
			case 2:
				thr = m.ThreshLink[3]
			}
			if p0 >= thr {
				byteS := toks[lm.tokS].Start
				byteE := toks[lm.tokE-1].End
				if toks[lm.tokE-1].HasStar {
					byteE--
				}
				if byteE > byteS {
					// Prefer longer exact matches when scores are close (e.g. "Raven Navy Issue" over "Raven")
					lenBonus := float32(lm.tokE-lm.tokS) * 0.15
					candsOut = append(candsOut, scoredSpan{
						Span:  Span{Start: byteS, End: byteE, Kind: lm.kind},
						tokS:  lm.tokS,
						tokE:  lm.tokE - 1,
						score: p0 + 1.0 + lenBonus,
					})
				}
			}
		}
	}

	// Greedily accept highest-scoring non-overlapping linked spans (longer breaks ties).
	sort.Slice(candsOut, func(i, j int) bool {
		if candsOut[i].score != candsOut[j].score {
			return candsOut[i].score > candsOut[j].score
		}
		return (candsOut[i].tokE - candsOut[i].tokS) > (candsOut[j].tokE - candsOut[j].tokS)
	})
	usedTok := make([]bool, T)
	var out []Span
	for _, sc := range candsOut {
		conflict := false
		for ti := sc.tokS; ti <= sc.tokE; ti++ {
			if usedTok[ti] {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		for ti := sc.tokS; ti <= sc.tokE; ti++ {
			usedTok[ti] = true
		}
		out = append(out, sc.Span)
	}

	// 2. BIOES tagger for unlisted pilots, ships, and structures
	emit := make([][]float32, T)
	for t := 0; t < T; t++ {
		logits := make([]float32, numBIOES)
		m.BIO.forward(enc.H2[t], logits)
		logits[0] += m.BIOBiasO
		emit[t] = logits
	}
	path := m.viterbiBIOES(emit)
	for t := 0; t < T; {
		lab := path[t]
		if lab == 0 {
			t++
			continue
		}
		grp := (lab - 1) / 4
		pos := (lab - 1) % 4
		start, end := t, t
		if pos == 0 {
			for end+1 < T && (path[end+1]-1)/4 == grp && ((path[end+1]-1)%4 == 1 || (path[end+1]-1)%4 == 2) {
				end++
				if (path[end]-1)%4 == 2 {
					break
				}
			}
		}
		overlap := false
		for ti := start; ti <= end; ti++ {
			if usedTok[ti] {
				overlap = true
				break
			}
		}
		if !overlap {
			byteS := toks[start].Start
			byteE := toks[end].End
			if toks[end].HasStar {
				byteE--
			}
			if byteE > byteS {
				kind := "pilot"
				if grp == 1 {
					kind = "ship"
				} else if grp == 2 {
					kind = "structure"
				}
				out = append(out, Span{Start: byteS, End: byteE, Kind: kind})
				for ti := start; ti <= end; ti++ {
					usedTok[ti] = true
				}
			}
		}
		t = end + 1
	}

	// 3. Count head
	for t := 0; t < T; t++ {
		if usedTok[t] {
			continue
		}
		if _, ok := parseCountToken(toks[t].Text); !ok {
			continue
		}
		cin := make([]float32, countInDim)
		copy(cin[0:hidDim], enc.H2[t])
		copy(cin[hidDim:hidDim+poolDim], enc.Pool)
		cf := buildCountFeatures(toks, t)
		copy(cin[hidDim+poolDim:], cf[:])
		ch1 := make([]float32, countHid)
		ca1 := make([]float32, countHid)
		m.Cnt1.forward(cin, ch1)
		for i := range ch1 {
			ca1[i] = silu(ch1[i])
		}
		clog := make([]float32, countClasses)
		m.Cnt2.forward(ca1, clog)
		mx := max(clog[0], max(clog[1], clog[2]))
		e0, e1, e2 := math.Exp(float64(clog[0]-mx)), math.Exp(float64(clog[1]-mx)), math.Exp(float64(clog[2]-mx))
		se := e0 + e1 + e2
		if float32(e1/se) >= m.ThreshCnt || float32(e2/se) >= m.ThreshCnt {
			out = append(out, Span{Start: toks[t].Start, End: toks[t].End, Kind: "count"})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}
