package inteltag

import (
	"bytes"
	"encoding/gob"
	"reflect"
	"testing"

	"github.com/klauspost/compress/gzip"
)

func TestTokenize(t *testing.T) {
	var got []string
	for _, tk := range Tokenize("1DQ1-A  Calebyr* (Ikitursa), +3reds sabre/loki, status?") {
		got = append(got, tk.Text)
	}
	want := []string{"1DQ1-A", "Calebyr*", "(", "Ikitursa", ")", ",", "+3", "reds", "sabre", "/", "loki", ",", "status", "?"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tokens %q, want %q", got, want)
	}
}

func TestSaveLoad(t *testing.T) {
	m := NewModel(42)
	m.ThreshAct = [actionClasses]float32{0.6, 0.5, 0.55, 0.5}
	m.BIOBiasO = 0.5
	var b bytes.Buffer
	if err := m.Save(&b); err != nil {
		t.Fatal(err)
	}
	got, err := Load(&b)
	if err != nil {
		t.Fatal(err)
	}
	if got.ThreshAct != m.ThreshAct || got.ThreshLink != m.ThreshLink || got.BIOBiasO != m.BIOBiasO {
		t.Errorf("thresholds changed on round trip")
	}
	if len(got.Emb) != len(m.Emb) || len(got.Trans) != len(m.Trans) {
		t.Errorf("layer lengths changed on round trip")
	}
}

func TestLoadRejectsInvalidDimensions(t *testing.T) {
	bad := quantizedModel{
		Version: 2,
		Emb:     qTensor{Scale: 1, Data: []int8{1, 2, 3}}, // wrong length
		Trans:   []float32{0},
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := gob.NewEncoder(zw).Encode(&bad); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bytes.NewReader(buf.Bytes())); err == nil {
		t.Fatal("Load accepted model with mismatched dimensions")
	}
}

type mapLex map[string][]string

func (l mapLex) Kinds(lower string) []string { return l[lower] }

// The embedded distilled student loads, resolves misspelled neighbour gates,
// splits multi-word pilots cleanly with a lexicon, and abstains on non-ship objects.
func TestDefaultModel(t *testing.T) {
	m, err := Default()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Misspelled neighbour gate and dropped-hyphen nullsec code resolve to real neighbours.
	claims := m.PredictCard(CardInput{
		SystemID: 30002537,
		Systems:  []Entity{{ID: 30002537, Name: "Auga"}},
		Neighbours: []Entity{
			{ID: 30002538, Name: "Amamake"},
			{ID: 30002539, Name: "Dal"},
		},
		Spans: []string{"amamke gate"},
	})
	foundGate := false
	for _, c := range claims {
		if c.Kind == "system" && c.ID == 30002538 && c.Name == "Amamake" {
			foundGate = true
		}
	}
	if !foundGate {
		t.Fatalf("expected Amamake gate resolution, got %+v", claims)
	}

	// 2. Non-ship d-scan objects and non-neighbour near-miss gates abstain cleanly.
	abstain := m.PredictCard(CardInput{
		SystemID:   30001644,
		Systems:    []Entity{{ID: 30001644, Name: "Tividu"}},
		Neighbours: []Entity{{ID: 30001646, Name: "Goram"}},
		Spans:      []string{"staym gate", "CONCORD Billboard", "Large Secure Container"},
	})
	if len(abstain) != 0 {
		t.Fatalf("expected clean abstention, got %+v", abstain)
	}

	// 3. TagWith splits adjacent multi-word known pilots cleanly.
	lex := mapLex{
		"sort dragon":      {"pilot"},
		"kanea":            {"pilot"},
		"raven navy issue": {"ship"},
		"1dq1-a":           {"system"},
	}
	text := "1DQ1-A Sort Dragon Kanea Raven Navy Issue"
	spans := m.TagWith(text, lex)
	var pilots []string
	var ships []string
	for _, sp := range spans {
		switch sp.Kind {
		case "pilot":
			pilots = append(pilots, text[sp.Start:sp.End])
		case "ship":
			ships = append(ships, text[sp.Start:sp.End])
		}
	}
	if !reflect.DeepEqual(pilots, []string{"Sort Dragon", "Kanea"}) {
		t.Fatalf("TagWith pilots = %q, want [Sort Dragon Kanea] (all spans=%+v)", pilots, spans)
	}
	if !reflect.DeepEqual(ships, []string{"Raven Navy Issue"}) {
		t.Fatalf("TagWith ships = %q, want [Raven Navy Issue] (all spans=%+v)", ships, spans)
	}
}
