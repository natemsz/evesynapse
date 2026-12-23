package inteltag

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"sync"
)

// Row is one labeled training or evaluation card in the canonical corpus shape.
type Row struct {
	Family         string    `json:"family"`
	Provenance     string    `json:"provenance"`
	CardInput      CardInput `json:"card_input"`
	TargetClaims   []Claim   `json:"target_claims"`
	RejectedClaims []Claim   `json:"rejected_claims"`
}

// EvalMetrics summarizes precision, recall, F1, exact abstention rate, and FP count.
type EvalMetrics struct {
	Precision    float64
	Recall       float64
	F1           float64
	AbstainExact float64
	AbstainTotal int
	TP           int
	FP           int
	FN           int
}

// TrainConfig controls offline classifier training.
type TrainConfig struct {
	Epochs    int
	BatchSize int
	LR        float64
	Seed      int64
	Workers   int       // <=0 uses runtime.NumCPU()
	Log       io.Writer // optional progress output
}

// LoadRows reads a JSONL dataset of corpus cards.
func LoadRows(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []Row
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Row
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func claimNum(c Claim) int {
	if c.N != 0 {
		return c.N
	}
	return c.Value
}

// Evaluate scores m on rows using canonical entity/span matching.
func Evaluate(m *Model, rows []Row) EvalMetrics {
	var tp, fp, fn, absTotal, absExact int
	canon := func(c Claim) string {
		if c.Kind == "count" {
			return fmt.Sprintf("cnt|%s|%d", c.Span, claimNum(c))
		}
		if c.Kind == "pilot" || c.Kind == "ship" || c.Kind == "system" {
			if c.ID > 0 {
				return fmt.Sprintf("e|%s|%s|%d", c.Kind, c.Span, c.ID)
			}
			return fmt.Sprintf("en|%s|%s|%s", c.Kind, c.Span, strings.ToLower(strings.TrimSpace(c.Name)))
		}
		return fmt.Sprintf("r|%s|%s|%s", c.Kind, c.Span, strings.ToLower(strings.TrimSpace(c.Name)))
	}
	for _, row := range rows {
		preds := m.PredictCard(row.CardInput)
		if len(row.TargetClaims) == 0 {
			absTotal++
			if len(preds) == 0 {
				absExact++
			}
		}
		ts := map[string]bool{}
		for _, c := range row.TargetClaims {
			ts[canon(c)] = true
		}
		ps := map[string]bool{}
		for _, c := range preds {
			ps[canon(c)] = true
		}
		for k := range ps {
			if ts[k] {
				tp++
			} else {
				fp++
			}
		}
		for k := range ts {
			if !ps[k] {
				fn++
			}
		}
	}
	var out EvalMetrics
	out.TP, out.FP, out.FN, out.AbstainTotal = tp, fp, fn, absTotal
	if tp+fp > 0 {
		out.Precision = float64(tp) / float64(tp+fp)
	}
	if tp+fn > 0 {
		out.Recall = float64(tp) / float64(tp+fn)
	}
	if out.Precision+out.Recall > 0 {
		out.F1 = 2 * out.Precision * out.Recall / (out.Precision + out.Recall)
	}
	if absTotal > 0 {
		out.AbstainExact = float64(absExact) / float64(absTotal)
	}
	return out
}

type grads struct {
	Emb   map[int][]float32
	ProjW []float32
	ProjB []float32
	C1W   []float32
	C1B   []float32
	C2W   []float32
	C2B   []float32
	BIOW  []float32
	BIOB  []float32
	Trans []float32
	Act1W []float32
	Act1B []float32
	Act2W []float32
	Act2B []float32
	Cnt1W []float32
	Cnt1B []float32
	Cnt2W []float32
	Cnt2B []float32
	Lnk1W []float32
	Lnk1B []float32
	Lnk2W []float32
	Lnk2B []float32
}

func newGrads(m *Model) *grads {
	return &grads{
		Emb:   make(map[int][]float32, 256),
		ProjW: make([]float32, len(m.Proj.W)),
		ProjB: make([]float32, len(m.Proj.B)),
		C1W:   make([]float32, len(m.Conv1.W)),
		C1B:   make([]float32, len(m.Conv1.B)),
		C2W:   make([]float32, len(m.Conv2.W)),
		C2B:   make([]float32, len(m.Conv2.B)),
		BIOW:  make([]float32, len(m.BIO.W)),
		BIOB:  make([]float32, len(m.BIO.B)),
		Trans: make([]float32, len(m.Trans)),
		Act1W: make([]float32, len(m.Act1.W)),
		Act1B: make([]float32, len(m.Act1.B)),
		Act2W: make([]float32, len(m.Act2.W)),
		Act2B: make([]float32, len(m.Act2.B)),
		Cnt1W: make([]float32, len(m.Cnt1.W)),
		Cnt1B: make([]float32, len(m.Cnt1.B)),
		Cnt2W: make([]float32, len(m.Cnt2.W)),
		Cnt2B: make([]float32, len(m.Cnt2.B)),
		Lnk1W: make([]float32, len(m.Link1.W)),
		Lnk1B: make([]float32, len(m.Link1.B)),
		Lnk2W: make([]float32, len(m.Link2.W)),
		Lnk2B: make([]float32, len(m.Link2.B)),
	}
}

func addVec(dst, src []float32) {
	for i := range dst {
		dst[i] += src[i]
	}
}

func (g *grads) addFrom(o *grads) {
	for id, v := range o.Emb {
		dst, ok := g.Emb[id]
		if !ok {
			dst = make([]float32, embDim)
			g.Emb[id] = dst
		}
		for d := 0; d < embDim; d++ {
			dst[d] += v[d]
		}
	}
	addVec(g.ProjW, o.ProjW)
	addVec(g.ProjB, o.ProjB)
	addVec(g.C1W, o.C1W)
	addVec(g.C1B, o.C1B)
	addVec(g.C2W, o.C2W)
	addVec(g.C2B, o.C2B)
	addVec(g.BIOW, o.BIOW)
	addVec(g.BIOB, o.BIOB)
	addVec(g.Trans, o.Trans)
	addVec(g.Act1W, o.Act1W)
	addVec(g.Act1B, o.Act1B)
	addVec(g.Act2W, o.Act2W)
	addVec(g.Act2B, o.Act2B)
	addVec(g.Cnt1W, o.Cnt1W)
	addVec(g.Cnt1B, o.Cnt1B)
	addVec(g.Cnt2W, o.Cnt2W)
	addVec(g.Cnt2B, o.Cnt2B)
	addVec(g.Lnk1W, o.Lnk1W)
	addVec(g.Lnk1B, o.Lnk1B)
	addVec(g.Lnk2W, o.Lnk2W)
	addVec(g.Lnk2B, o.Lnk2B)
}

type adamState struct {
	Step int
	M    [][]float32
	V    [][]float32
}

func paramSlices(m *Model) [][]float32 {
	return [][]float32{
		m.Emb,
		m.Proj.W, m.Proj.B, m.Conv1.W, m.Conv1.B, m.Conv2.W, m.Conv2.B,
		m.BIO.W, m.BIO.B, m.Trans,
		m.Act1.W, m.Act1.B, m.Act2.W, m.Act2.B,
		m.Cnt1.W, m.Cnt1.B, m.Cnt2.W, m.Cnt2.B,
		m.Link1.W, m.Link1.B, m.Link2.W, m.Link2.B,
	}
}

func newAdam(m *Model) *adamState {
	ps := paramSlices(m)
	mv := make([][]float32, len(ps))
	vv := make([][]float32, len(ps))
	for i, p := range ps {
		mv[i] = make([]float32, len(p))
		vv[i] = make([]float32, len(p))
	}
	return &adamState{M: mv, V: vv}
}

func (a *adamState) stepUpdate(m *Model, g *grads, scale, lr, wd float32) {
	a.Step++
	b1, b2, eps := float32(0.9), float32(0.999), float32(1e-8)
	bc1 := float32(1.0 - math.Pow(float64(b1), float64(a.Step)))
	bc2 := float32(1.0 - math.Pow(float64(b2), float64(a.Step)))

	mE, vE := a.M[0], a.V[0]
	for id, gv := range g.Emb {
		base := id * embDim
		for d := 0; d < embDim; d++ {
			gi := max(-5, min(5, gv[d]*scale))
			idx := base + d
			mE[idx] = b1*mE[idx] + (1-b1)*gi
			vE[idx] = b2*vE[idx] + (1-b2)*gi*gi
			mh := mE[idx] / bc1
			vh := vE[idx] / bc2
			m.Emb[idx] -= lr * (mh/(float32(math.Sqrt(float64(vh)))+eps) + wd*m.Emb[idx])
		}
	}

	ps := paramSlices(m)[1:]
	gs := [][]float32{
		g.ProjW, g.ProjB, g.C1W, g.C1B, g.C2W, g.C2B,
		g.BIOW, g.BIOB, g.Trans,
		g.Act1W, g.Act1B, g.Act2W, g.Act2B,
		g.Cnt1W, g.Cnt1B, g.Cnt2W, g.Cnt2B,
		g.Lnk1W, g.Lnk1B, g.Lnk2W, g.Lnk2B,
	}
	for k, p := range ps {
		gv := gs[k]
		mv, vv := a.M[k+1], a.V[k+1]
		wDecay := wd
		if k%2 == 1 {
			wDecay = 0
		}
		for i := range p {
			gi := max(-5, min(5, gv[i]*scale))
			mv[i] = b1*mv[i] + (1-b1)*gi
			vv[i] = b2*vv[i] + (1-b2)*gi*gi
			mh := mv[i] / bc1
			vh := vv[i] / bc2
			p[i] -= lr * (mh/(float32(math.Sqrt(float64(vh)))+eps) + wDecay*p[i])
		}
	}
}

func backpropEncoder(m *Model, c *encCache, dH2 [][]float32, dPool []float32, g *grads) {
	T := c.T
	if T == 0 {
		return
	}
	invT := float32(1.0 / float64(T))
	for d := 0; d < hidDim; d++ {
		dH2[c.MaxIdx[d]][d] += dPool[d]
		dm := dPool[hidDim+d] * invT
		for t := 0; t < T; t++ {
			dH2[t][d] += dm
		}
	}
	dH1 := make([][]float32, T)
	for t := 0; t < T; t++ {
		dH1[t] = make([]float32, hidDim)
		copy(dH1[t], dH2[t])
	}
	dz := make([]float32, hidDim)
	dcin := make([]float32, 3*hidDim)
	for t := 0; t < T; t++ {
		for d := 0; d < hidDim; d++ {
			dz[d] = dH2[t][d] * dsilu(c.Z2[t][d])
		}
		clear(dcin)
		m.Conv2.backward(c.C2In[t], dz, dcin, g.C2W, g.C2B)
		if t >= 2 {
			addVec(dH1[t-2], dcin[0:hidDim])
		}
		addVec(dH1[t], dcin[hidDim:2*hidDim])
		if t+2 < T {
			addVec(dH1[t+2], dcin[2*hidDim:3*hidDim])
		}
	}
	dH0 := make([][]float32, T)
	for t := 0; t < T; t++ {
		dH0[t] = make([]float32, hidDim)
		copy(dH0[t], dH1[t])
	}
	for t := 0; t < T; t++ {
		for d := 0; d < hidDim; d++ {
			dz[d] = dH1[t][d] * dsilu(c.Z1[t][d])
		}
		clear(dcin)
		m.Conv1.backward(c.C1In[t], dz, dcin, g.C1W, g.C1B)
		if t > 0 {
			addVec(dH0[t-1], dcin[0:hidDim])
		}
		addVec(dH0[t], dcin[hidDim:2*hidDim])
		if t+1 < T {
			addVec(dH0[t+1], dcin[2*hidDim:3*hidDim])
		}
	}
	dx := make([]float32, inDim)
	for t := 0; t < T; t++ {
		for d := 0; d < hidDim; d++ {
			dz[d] = dH0[t][d] * dsilu(c.Z0[t][d])
		}
		clear(dx)
		m.Proj.backward(c.X[t], dz, dx, g.ProjW, g.ProjB)
		ids := c.HashIDs[t]
		inv := float32(1.0 / float64(max(1, len(ids))))
		for _, id := range ids {
			ge, ok := g.Emb[id]
			if !ok {
				ge = make([]float32, embDim)
				g.Emb[id] = ge
			}
			for d := 0; d < embDim; d++ {
				ge[d] += dx[d] * inv
			}
		}
	}
}

func alignBIOES(toks []Token, claims []Claim) []int {
	T := len(toks)
	y := make([]int, T)
	words := make([]string, T)
	for i, t := range toks {
		words[i] = t.Clean
	}
	mark := func(phrase string, base int) {
		pw := Tokenize(phrase)
		m := len(pw)
		if m == 0 || m > T {
			return
		}
		for i := 0; i+m <= T; i++ {
			ok := true
			for k := 0; k < m; k++ {
				if words[i+k] != pw[k].Clean {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			busy := false
			for k := 0; k < m; k++ {
				if y[i+k] != 0 {
					busy = true
					break
				}
			}
			if busy {
				continue
			}
			if m == 1 {
				y[i] = base + 3
			} else {
				y[i] = base
				y[i+m-1] = base + 2
				for k := 1; k < m-1; k++ {
					y[i+k] = base + 1
				}
			}
			return
		}
	}
	for _, c := range claims {
		switch c.Kind {
		case "pilot":
			if c.ID == 0 && c.Name != "" {
				mark(c.Name, 1)
			}
		case "ship":
			if c.ID == 0 && c.Name != "" {
				mark(c.Name, 5)
			}
		case "structure":
			if c.Name != "" {
				mark(c.Name, 9)
			}
		}
	}
	return y
}

func maybeAugmentTypo(row Row, rng *rand.Rand) Row {
	if len(row.TargetClaims) == 0 || len(row.RejectedClaims) > 0 || rng.Float64() >= 0.12 {
		return row
	}
	out := row
	out.CardInput.Spans = append([]string(nil), row.CardInput.Spans...)
	out.TargetClaims = append([]Claim(nil), row.TargetClaims...)
	spanMap := map[string]string{}
	for i, sp := range out.CardInput.Spans {
		mut := sp
		for _, c := range out.TargetClaims {
			if c.Span != sp || c.ID <= 0 || (c.Kind != "system" && c.Kind != "ship") {
				continue
			}
			nm := c.Name
			idx := strings.Index(strings.ToLower(mut), strings.ToLower(nm))
			if idx < 0 {
				continue
			}
			orig := mut[idx : idx+len(nm)]
			var rep string
			switch {
			case c.Kind == "system" && strings.ContainsRune(orig, '-') && rng.Float64() < 0.6:
				rep = strings.ReplaceAll(orig, "-", "")
			case c.Kind == "ship" && len(orig) >= 5 && !strings.HasSuffix(strings.ToLower(orig), "s") && rng.Float64() < 0.5:
				rep = orig + "s"
			case len(orig) >= 6:
				rs := []rune(orig)
				pos := 1 + rng.Intn(len(rs)-2)
				if rng.Float64() < 0.5 && rs[pos] != rs[pos+1] && rs[pos] != ' ' && rs[pos+1] != ' ' {
					rs[pos], rs[pos+1] = rs[pos+1], rs[pos]
					rep = string(rs)
				} else if rs[pos] != ' ' {
					rep = string(append(rs[:pos], rs[pos+1:]...))
				}
			}
			if rep != "" && rep != orig {
				mut = mut[:idx] + rep + mut[idx+len(nm):]
				break
			}
		}
		if mut == sp && rng.Float64() < 0.35 {
			mut = strings.ToLower(sp)
		}
		out.CardInput.Spans[i] = mut
		spanMap[sp] = mut
	}
	for i := range out.TargetClaims {
		if ns, ok := spanMap[out.TargetClaims[i].Span]; ok {
			out.TargetClaims[i].Span = ns
		}
	}
	return out
}

func trainCard(m *Model, row Row, g *grads) float64 {
	var totalLoss float64
	inp := row.CardInput

	tBySpan := map[string][]Claim{}
	for _, c := range row.TargetClaims {
		tBySpan[c.Span] = append(tBySpan[c.Span], c)
	}
	rBySpan := map[string][]Claim{}
	for _, c := range row.RejectedClaims {
		rBySpan[c.Span] = append(rBySpan[c.Span], c)
	}

	for _, span := range inp.Spans {
		toks := Tokenize(span)
		T := len(toks)
		if T == 0 {
			continue
		}
		enc := m.encode(span, toks, inp)
		dH2 := make([][]float32, T)
		for t := 0; t < T; t++ {
			dH2[t] = make([]float32, hidDim)
		}
		dPool := make([]float32, poolDim)

		tClaims := tBySpan[span]
		rClaims := rBySpan[span]

		// Head A: BIOES
		goldBIO := alignBIOES(toks, tClaims)
		emit := make([][]float32, T)
		for t := 0; t < T; t++ {
			logits := make([]float32, numBIOES)
			m.BIO.forward(enc.H2[t], logits)
			emit[t] = logits
			mx := logits[0]
			for l := 1; l < numBIOES; l++ {
				if logits[l] > mx {
					mx = logits[l]
				}
			}
			var sumExp float64
			probs := make([]float32, numBIOES)
			for l := 0; l < numBIOES; l++ {
				e := math.Exp(float64(logits[l] - mx))
				probs[l] = float32(e)
				sumExp += e
			}
			for l := 0; l < numBIOES; l++ {
				probs[l] /= float32(sumExp)
			}
			gl := goldBIO[t]
			wt := float32(1.0)
			if gl != 0 {
				wt = 1.8
			} else if len(tClaims) == 0 || len(rClaims) > 0 {
				wt = 2.5
			}
			totalLoss += -float64(wt) * math.Log(math.Max(1e-7, float64(probs[gl])))
			dlog := make([]float32, numBIOES)
			for l := 0; l < numBIOES; l++ {
				target := float32(0)
				if l == gl {
					target = 1
				}
				dlog[l] = wt * (probs[l] - target) / float32(T)
			}
			m.BIO.backward(enc.H2[t], dlog, dH2[t], g.BIOW, g.BIOB)
		}
		predPath := m.viterbiBIOES(emit)
		for t := 0; t < T; t++ {
			if predPath[t] != goldBIO[t] {
				gp, pp := numBIOES, numBIOES
				if t > 0 {
					gp, pp = goldBIO[t-1], predPath[t-1]
				}
				g.Trans[gp*numBIOES+goldBIO[t]] -= 0.15
				g.Trans[pp*numBIOES+predPath[t]] += 0.15
			}
		}

		// Head B: Span Action
		var goldAct [actionClasses]float32
		for _, c := range tClaims {
			if c.Kind == "action" {
				nm := strings.ToLower(strings.TrimSpace(c.Name))
				for a, an := range actionNames {
					if nm == an {
						goldAct[a] = 1
					}
				}
			}
		}
		ah1 := make([]float32, 48)
		aa1 := make([]float32, 48)
		m.Act1.forward(enc.Pool, ah1)
		for i := range ah1 {
			aa1[i] = silu(ah1[i])
		}
		alog := make([]float32, actionClasses)
		m.Act2.forward(aa1, alog)
		dalog := make([]float32, actionClasses)
		for a := 0; a < actionClasses; a++ {
			p := sigmoid(alog[a])
			wt := float32(1.0)
			if goldAct[a] == 0 {
				if len(tClaims) == 0 {
					wt = 3.0
				} else if len(rClaims) > 0 {
					wt = 2.5
				}
			}
			totalLoss += -float64(wt) * (float64(goldAct[a])*math.Log(math.Max(1e-7, float64(p))) + float64(1-goldAct[a])*math.Log(math.Max(1e-7, float64(1-p))))
			dalog[a] = wt * (p - goldAct[a])
		}
		daa1 := make([]float32, 48)
		m.Act2.backward(aa1, dalog, daa1, g.Act2W, g.Act2B)
		dah1 := make([]float32, 48)
		for i := range dah1 {
			dah1[i] = daa1[i] * dsilu(ah1[i])
		}
		m.Act1.backward(enc.Pool, dah1, dPool, g.Act1W, g.Act1B)

		// Head C: Count Token
		goldCount := map[int]int{}
		for _, c := range tClaims {
			if c.Kind == "count" {
				cls := 1
				if strings.EqualFold(c.Name, "pilots") {
					cls = 2
				}
				goldCount[claimNum(c)] = cls
			}
		}
		for t := 0; t < T; t++ {
			num, ok := parseCountToken(toks[t].Text)
			if !ok {
				continue
			}
			gl := goldCount[num]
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
			var se float64
			var pr [countClasses]float32
			for k := 0; k < countClasses; k++ {
				e := math.Exp(float64(clog[k] - mx))
				pr[k] = float32(e)
				se += e
			}
			for k := 0; k < countClasses; k++ {
				pr[k] /= float32(se)
			}
			wt := float32(1.5)
			totalLoss += -float64(wt) * math.Log(math.Max(1e-7, float64(pr[gl])))
			dcl := make([]float32, countClasses)
			for k := 0; k < countClasses; k++ {
				tgt := float32(0)
				if k == gl {
					tgt = 1
				}
				dcl[k] = wt * (pr[k] - tgt)
			}
			dca1 := make([]float32, countHid)
			m.Cnt2.backward(ca1, dcl, dca1, g.Cnt2W, g.Cnt2B)
			dch1 := make([]float32, countHid)
			for i := range dch1 {
				dch1[i] = dca1[i] * dsilu(ch1[i])
			}
			dcin := make([]float32, countInDim)
			m.Cnt1.backward(cin, dch1, dcin, g.Cnt1W, g.Cnt1B)
			addVec(dH2[t], dcin[0:hidDim])
			addVec(dPool, dcin[hidDim:hidDim+poolDim])
		}

		// Head D: Pairwise Entity Linker
		cands := buildPairCandidates(span, toks, inp)
		type entKey struct {
			kind string
			id   int64
			name string
		}
		tEnt := map[entKey]bool{}
		tDir := map[string]bool{}
		rEnt := map[entKey]bool{}
		for _, c := range tClaims {
			if c.Kind == "direction" {
				tDir[strings.ToLower(strings.TrimSpace(c.Name))] = true
			} else if c.Kind == "system" || c.Kind == "ship" || c.Kind == "pilot" {
				if c.ID > 0 {
					tEnt[entKey{c.Kind, c.ID, ""}] = true
				}
				if c.Name != "" {
					tEnt[entKey{c.Kind, 0, strings.ToLower(strings.TrimSpace(c.Name))}] = true
				}
			}
		}
		for _, c := range rClaims {
			if c.ID > 0 {
				rEnt[entKey{c.Kind, c.ID, ""}] = true
			}
			if c.Name != "" {
				rEnt[entKey{c.Kind, 0, strings.ToLower(strings.TrimSpace(c.Name))}] = true
			}
		}

		for _, cd := range cands {
			lname := strings.ToLower(strings.TrimSpace(cd.Entity.Name))
			y0 := float32(0)
			if tEnt[entKey{cd.Kind, cd.Entity.ID, ""}] || tEnt[entKey{cd.Kind, 0, lname}] {
				y0 = 1
			}
			y1 := float32(0)
			if cd.KindIdx == 0 && tDir[lname] {
				y1 = 1
			}
			isRej := rEnt[entKey{cd.Kind, cd.Entity.ID, ""}] || rEnt[entKey{cd.Kind, 0, lname}]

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

			dllog := make([]float32, pairOut)
			p0 := sigmoid(llog[0])
			wt0 := float32(1.0)
			if y0 == 1 {
				wt0 = 2.0
			} else if isRej {
				wt0 = 3.5
			} else if cd.BestSim >= 0.55 {
				wt0 = 2.0
			}
			totalLoss += -float64(wt0) * (float64(y0)*math.Log(math.Max(1e-7, float64(p0))) + float64(1-y0)*math.Log(math.Max(1e-7, float64(1-p0))))
			dllog[0] = wt0 * (p0 - y0)

			if cd.KindIdx == 0 {
				p1 := sigmoid(llog[1])
				wt1 := float32(1.0)
				if y1 == 1 {
					wt1 = 2.5
				}
				totalLoss += -float64(wt1) * (float64(y1)*math.Log(math.Max(1e-7, float64(p1))) + float64(1-y1)*math.Log(math.Max(1e-7, float64(1-p1))))
				dllog[1] = wt1 * (p1 - y1)
			}

			dla1 := make([]float32, pairHid)
			m.Link2.backward(la1, dllog, dla1, g.Lnk2W, g.Lnk2B)
			dlh1 := make([]float32, pairHid)
			for i := range dlh1 {
				dlh1[i] = dla1[i] * dsilu(lh1[i])
			}
			dpin := make([]float32, pairInDim)
			m.Link1.backward(pin, dlh1, dpin, g.Lnk1W, g.Lnk1B)
			addVec(dH2[cd.BestTok], dpin[0:hidDim])
			addVec(dPool, dpin[hidDim:hidDim+poolDim])
		}

		backpropEncoder(m, enc, dH2, dPool, g)
	}
	return totalLoss
}

func calibrateOnDev(m *Model, dev []Row, logw io.Writer) EvalMetrics {
	score := func() (float64, EvalMetrics) {
		ev := Evaluate(m, dev)
		return ev.F1 + 0.04*ev.AbstainExact, ev
	}
	bestObj, bestEv := score()
	grid := []float32{0.40, 0.45, 0.50, 0.55, 0.60, 0.65, 0.70}
	bioGrid := []float32{-0.25, 0.0, 0.25, 0.5, 0.75, 1.0}

	for pass := 0; pass < 2; pass++ {
		for a := 0; a < actionClasses; a++ {
			bestV := m.ThreshAct[a]
			for _, v := range grid {
				m.ThreshAct[a] = v
				if o, ev := score(); o > bestObj+1e-7 {
					bestObj, bestEv, bestV = o, ev, v
				}
			}
			m.ThreshAct[a] = bestV
		}
		for k := 0; k < 4; k++ {
			bestV := m.ThreshLink[k]
			for _, v := range grid {
				m.ThreshLink[k] = v
				if o, ev := score(); o > bestObj+1e-7 {
					bestObj, bestEv, bestV = o, ev, v
				}
			}
			m.ThreshLink[k] = bestV
		}
		{
			bestV := m.ThreshCnt
			for _, v := range grid {
				m.ThreshCnt = v
				if o, ev := score(); o > bestObj+1e-7 {
					bestObj, bestEv, bestV = o, ev, v
				}
			}
			m.ThreshCnt = bestV
		}
		{
			bestV := m.BIOBiasO
			for _, v := range bioGrid {
				m.BIOBiasO = v
				if o, ev := score(); o > bestObj+1e-7 {
					bestObj, bestEv, bestV = o, ev, v
				}
			}
			m.BIOBiasO = bestV
		}
	}
	if logw != nil {
		fmt.Fprintf(logw, "calibrated dev: F1=%.4f abstain=%.4f fp=%d ThreshAct=%v ThreshLink=%v ThreshCnt=%.2f BIOBiasO=%.2f\n",
			bestEv.F1, bestEv.AbstainExact, bestEv.FP, m.ThreshAct, m.ThreshLink, m.ThreshCnt, m.BIOBiasO)
	}
	return bestEv
}

// Train trains a fresh Model on rows (holding out 10% deterministically as dev for
// checkpoint selection and threshold calibration) and returns the best calibrated model.
func Train(rows []Row, cfg TrainConfig) (*Model, EvalMetrics) {
	if cfg.Epochs <= 0 {
		cfg.Epochs = 18
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 32
	}
	if cfg.LR <= 0 {
		cfg.LR = 3e-3
	}
	if cfg.Seed == 0 {
		cfg.Seed = 20261222
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}

	rng := rand.New(rand.NewSource(cfg.Seed))
	perm := rng.Perm(len(rows))
	devN := max(1, len(rows)/10)
	if devN >= len(rows) {
		devN = 1
	}
	dev := make([]Row, devN)
	train := make([]Row, len(rows)-devN)
	for i, idx := range perm {
		if i < devN {
			dev[i] = rows[idx]
		} else {
			train[i-devN] = rows[idx]
		}
	}

	net := NewModel(cfg.Seed)
	adam := newAdam(net)
	totalSteps := cfg.Epochs * ((len(train) + cfg.BatchSize - 1) / cfg.BatchSize)
	step := 0
	bestF1 := -1.0
	var bestBytes []byte

	for ep := 1; ep <= cfg.Epochs; ep++ {
		rng.Shuffle(len(train), func(i, j int) { train[i], train[j] = train[j], train[i] })
		var epLoss float64
		for start := 0; start < len(train); start += cfg.BatchSize {
			end := min(len(train), start+cfg.BatchSize)
			batch := train[start:end]
			step++
			warm := max(1, totalSteps/20)
			var lr float32
			if step <= warm {
				lr = float32(cfg.LR) * float32(step) / float32(warm)
			} else {
				prog := float64(step-warm) / float64(max(1, totalSteps-warm))
				lr = float32(cfg.LR * (0.05 + 0.95*0.5*(1.0+math.Cos(math.Pi*prog))))
			}

			wN := min(workers, len(batch))
			partials := make([]*grads, wN)
			losses := make([]float64, wN)
			var wg sync.WaitGroup
			chunk := (len(batch) + wN - 1) / wN
			for wi := 0; wi < wN; wi++ {
				s := wi * chunk
				if s >= len(batch) {
					continue
				}
				e := min(len(batch), s+chunk)
				wg.Add(1)
				go func(wi, s, e int) {
					defer wg.Done()
					lg := newGrads(net)
					lrng := rand.New(rand.NewSource(int64(step*997 + wi*31 + 7)))
					var ll float64
					for k := s; k < e; k++ {
						ll += trainCard(net, maybeAugmentTypo(batch[k], lrng), lg)
					}
					partials[wi] = lg
					losses[wi] = ll
				}(wi, s, e)
			}
			wg.Wait()
			agg := newGrads(net)
			for wi := 0; wi < wN; wi++ {
				if partials[wi] != nil {
					agg.addFrom(partials[wi])
					epLoss += losses[wi]
				}
			}
			adam.stepUpdate(net, agg, float32(1.0/float64(len(batch))), lr, 1e-4)
		}
		ev := Evaluate(net, dev)
		if cfg.Log != nil {
			fmt.Fprintf(cfg.Log, "epoch %2d/%d  loss=%.3f  dev P=%.4f R=%.4f F1=%.4f\n",
				ep, cfg.Epochs, epLoss/float64(max(1, len(train))), ev.Precision, ev.Recall, ev.F1)
		}
		if ev.F1 > bestF1 {
			bestF1 = ev.F1
			var buf bytes.Buffer
			if err := net.Save(&buf); err == nil {
				bestBytes = buf.Bytes()
			}
		}
	}

	bestNet := net
	if len(bestBytes) > 0 {
		if loaded, err := Load(bytes.NewReader(bestBytes)); err == nil {
			bestNet = loaded
		}
	}
	devEv := calibrateOnDev(bestNet, dev, cfg.Log)
	return bestNet, devEv
}
