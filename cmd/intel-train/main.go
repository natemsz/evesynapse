// Command intel-train trains, evaluates, and gates the pure-Go
// distilled intel classifier (internal/inteltag) offline on CPU.
//
// Modes:
//   - train:          train a model from -train (+ optional -verified),
//     automatically excluding any holdout overlap, and
//     write the quantized .gob.gz to -out.
//   - eval:           score -model (or embedded default) on -exam,
//     -probe, and -hardcase.
//   - weekly-retrain: check whether -verified holds at least -min-new
//     unique verified cards beyond -base; if so, train a
//     candidate on low CPU (-workers 2), gate it against
//     the active model on the untouched gold holdouts,
//     and atomically swap -out only if it passes.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"evesynapse/internal/inteltag"
)

type corpusExportRow struct {
	Input  inteltag.CardInput `json:"input"`
	Target struct {
		Claims []inteltag.Claim `json:"claims"`
	} `json:"target"`
	Rejected   []inteltag.Claim `json:"rejected"`
	Provenance string           `json:"provenance"`
}

func spanSystemKey(ci inteltag.CardInput) string {
	return fmt.Sprintf("%d|%s", ci.SystemID, strings.Join(ci.Spans, "\x00"))
}

// loadCorpusRows reads either canonical inteltag.Row JSONL (card_input / target_claims)
// or cmd/residue-corpus export JSONL (input / target.claims / rejected).
func loadCorpusRows(path string) ([]inteltag.Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []inteltag.Row
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var probe struct {
			CardInput json.RawMessage `json:"card_input"`
		}
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if len(probe.CardInput) > 0 && string(probe.CardInput) != "null" {
			var r inteltag.Row
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				return nil, fmt.Errorf("parse %s: %w", path, err)
			}
			out = append(out, r)
			continue
		}
		var exp corpusExportRow
		if err := json.Unmarshal([]byte(line), &exp); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		out = append(out, inteltag.Row{
			Family:         "verified_real",
			Provenance:     exp.Provenance,
			CardInput:      exp.Input,
			TargetClaims:   exp.Target.Claims,
			RejectedClaims: exp.Rejected,
		})
	}
	return out, sc.Err()
}

func loadHoldoutKeys(paths ...string) (map[string]bool, error) {
	keys := map[string]bool{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		rows, err := loadCorpusRows(p)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			keys[spanSystemKey(r.CardInput)] = true
		}
	}
	return keys, nil
}

func loadModelOrDefault(path string) (*inteltag.Model, error) {
	if path == "" {
		return inteltag.Default()
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return inteltag.Load(f)
}

func saveAtomic(m *inteltag.Model, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := m.Save(f); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, dst+".prev")
	}
	return os.Rename(tmp, dst)
}

func printEval(label string, m *inteltag.Model, path string) (inteltag.EvalMetrics, error) {
	rows, err := loadCorpusRows(path)
	if err != nil {
		return inteltag.EvalMetrics{}, err
	}
	ev := inteltag.Evaluate(m, rows)
	fmt.Printf("%-20s n=%-4d P=%.4f R=%.4f F1=%.4f fp=%-3d abstain=%.4f (%d)\n",
		label, len(rows), ev.Precision, ev.Recall, ev.F1, ev.FP, ev.AbstainExact, ev.AbstainTotal)
	return ev, nil
}

func main() {
	mode := flag.String("mode", "eval", "train, eval, or weekly-retrain")
	basePath := flag.String("train", "", "base training corpus JSONL")
	verifiedPath := flag.String("verified", "", "optional verified production corpus JSONL (from cmd/residue-corpus)")
	examPath := flag.String("exam", "", "untouched gold exam JSONL")
	probePath := flag.String("probe", "", "untouched neighbour probe JSONL")
	hardPath := flag.String("hardcase", "", "untouched hardcase probe JSONL")
	modelPath := flag.String("model", "", "active model .gob.gz (empty uses embedded default)")
	outPath := flag.String("out", "internal/inteltag/tagger.gob.gz", "output model .gob.gz")
	minNew := flag.Int("min-new", 50, "minimum new unique verified cards required to trigger weekly-retrain")
	epochs := flag.Int("epochs", 18, "training epochs")
	batch := flag.Int("batch", 32, "mini-batch size")
	lr := flag.Float64("lr", 3e-3, "peak learning rate")
	workers := flag.Int("workers", 0, "worker goroutines (0 = all CPUs for train, 2 for weekly-retrain)")
	seed := flag.Int64("seed", 20261222, "deterministic RNG seed")
	flag.Parse()

	switch *mode {
	case "eval":
		m, err := loadModelOrDefault(*modelPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load model: %v\n", err)
			os.Exit(1)
		}
		for _, pair := range [][2]string{{"exam", *examPath}, {"probe", *probePath}, {"hardcase", *hardPath}} {
			if pair[1] == "" {
				continue
			}
			if _, err := printEval(pair[0], m, pair[1]); err != nil {
				fmt.Fprintf(os.Stderr, "eval %s: %v\n", pair[0], err)
				os.Exit(1)
			}
		}

	case "train", "weekly-retrain":
		if *basePath == "" {
			fmt.Fprintln(os.Stderr, "-train is required")
			os.Exit(2)
		}
		holdKeys, err := loadHoldoutKeys(*examPath, *probePath, *hardPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load holdouts: %v\n", err)
			os.Exit(1)
		}
		baseRows, err := loadCorpusRows(*basePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load -train: %v\n", err)
			os.Exit(1)
		}
		seen := map[string]bool{}
		var combined []inteltag.Row
		for _, r := range baseRows {
			k := spanSystemKey(r.CardInput)
			if holdKeys[k] || seen[k] {
				continue
			}
			seen[k] = true
			combined = append(combined, r)
		}
		newVerified := 0
		if *verifiedPath != "" {
			vRows, err := loadCorpusRows(*verifiedPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "load -verified: %v\n", err)
				os.Exit(1)
			}
			for _, r := range vRows {
				k := spanSystemKey(r.CardInput)
				if holdKeys[k] || seen[k] {
					continue
				}
				seen[k] = true
				combined = append(combined, r)
				newVerified++
			}
		}
		if *mode == "weekly-retrain" && newVerified < *minNew {
			fmt.Printf("skip: only %d new verified cards (threshold %d); keeping existing model\n", newVerified, *minNew)
			return
		}
		w := *workers
		if w <= 0 && *mode == "weekly-retrain" {
			w = 2 // leave headroom for live traffic on a production box
		}
		t0 := time.Now()
		fmt.Fprintf(os.Stderr, "training on %d cards (%d new verified, 0 holdout overlap, workers=%d)\n", len(combined), newVerified, w)
		cand, _ := inteltag.Train(combined, inteltag.TrainConfig{
			Epochs:    *epochs,
			BatchSize: *batch,
			LR:        *lr,
			Seed:      *seed,
			Workers:   w,
			Log:       os.Stderr,
		})
		fmt.Fprintf(os.Stderr, "trained candidate in %v\n", time.Since(t0).Round(time.Millisecond))

		if *mode == "weekly-retrain" {
			if *examPath == "" {
				fmt.Fprintln(os.Stderr, "-exam is required for weekly-retrain gate")
				os.Exit(2)
			}
			cur, err := loadModelOrDefault(*modelPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "load active model: %v\n", err)
				os.Exit(1)
			}
			curExam, err := printEval("active/exam", cur, *examPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "eval active exam: %v\n", err)
				os.Exit(1)
			}
			candExam, err := printEval("candidate/exam", cand, *examPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "eval candidate exam: %v\n", err)
				os.Exit(1)
			}
			pass := candExam.F1 >= curExam.F1-0.001 && candExam.FP <= curExam.FP+2
			if *probePath != "" {
				curProbe, err := printEval("active/probe", cur, *probePath)
				if err != nil {
					fmt.Fprintf(os.Stderr, "eval active probe: %v\n", err)
					os.Exit(1)
				}
				candProbe, err := printEval("candidate/probe", cand, *probePath)
				if err != nil {
					fmt.Fprintf(os.Stderr, "eval candidate probe: %v\n", err)
					os.Exit(1)
				}
				pass = pass && candProbe.F1 >= curProbe.F1-0.002 && candProbe.FP <= curProbe.FP+1
			}
			if *hardPath != "" {
				curHard, err := printEval("active/hardcase", cur, *hardPath)
				if err != nil {
					fmt.Fprintf(os.Stderr, "eval active hardcase: %v\n", err)
					os.Exit(1)
				}
				candHard, err := printEval("candidate/hardcase", cand, *hardPath)
				if err != nil {
					fmt.Fprintf(os.Stderr, "eval candidate hardcase: %v\n", err)
					os.Exit(1)
				}
				pass = pass && candHard.F1 >= curHard.F1-0.005 && candHard.AbstainExact >= curHard.AbstainExact-0.02
			}
			if !pass {
				fmt.Println("gate: REJECT candidate; keeping active model unchanged")
				return
			}
			fmt.Println("gate: PASS; promoting candidate")
		}
		if err := saveAtomic(cand, *outPath); err != nil {
			fmt.Fprintf(os.Stderr, "save %s: %v\n", *outPath, err)
			os.Exit(1)
		}
		fmt.Printf("wrote %s\n", *outPath)

	default:
		fmt.Fprintf(os.Stderr, "unknown -mode %q\n", *mode)
		os.Exit(2)
	}
}
