// Package inteltag is the pure-Go distilled neural intel classifier
// used by EveSynapse and Axon. It runs in-process at sub-millisecond
// CPU latency with zero GPU or external runtime dependencies, and
// serves both report token tagging (TagWith) and residue span reading
// (PredictCard).
package inteltag

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Token is one span-preserving token in byte coordinates.
type Token struct {
	Start, End int
	Text       string
	Clean      string
	HasStar    bool
}

var (
	sysCodeRe   = regexp.MustCompile(`^[a-z0-9]{1,4}-[a-z0-9]{2,5}$`)
	whCodeRe    = regexp.MustCompile(`^j\d{6}$`)
	celestRe    = regexp.MustCompile(`^(p\d{1,2}(m\d{1,2})?|m\d{1,2}|\d{1,2}-\d{1,2})$`)
	plusCountRe = regexp.MustCompile(`^\+(\d{1,3})([a-zA-Z].*)$`)
	xCountPreRe = regexp.MustCompile(`^[xX](\d{1,3})([a-zA-Z].*)$`)
	xCountSufRe = regexp.MustCompile(`^(\d{1,3})[xX]([a-zA-Z].*)$`)
)

// Tokenize splits text into tokens preserving exact byte offsets.
// Handles attached punctuation, slashes, arrows (->, =>, <-), colons,
// and attached count prefixes (+5reds, 3xcerb) while keeping system
// codes (1DQ1-A, J125245, 4-4), apostrophes (Jin'taan), and trailing
// link stars (*) intact.
func Tokenize(text string) []Token {
	var out []Token
	emit := func(s, e int) {
		if e <= s {
			return
		}
		raw := text[s:e]
		star := strings.HasSuffix(raw, "*")
		cl := strings.ToLower(strings.Trim(raw, ",.;:*!()[]?\"'"))
		out = append(out, Token{Start: s, End: e, Text: raw, Clean: cl, HasStar: star})
	}
	i := 0
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			i += size
			continue
		}
		j := i
		for j < len(text) {
			r, size := utf8.DecodeRuneInString(text[j:])
			if unicode.IsSpace(r) {
				break
			}
			j += size
		}
		tokenizeChunk(text, i, j, emit)
		i = j
	}
	return out
}

func tokenizeChunk(text string, s, e int, emit func(int, int)) {
	for s < e && strings.ContainsRune("([\"`", rune(text[s])) {
		emit(s, s+1)
		s++
	}
	var tail [][2]int
	for e > s && strings.ContainsRune(",;:!?)]\"`", rune(text[e-1])) {
		tail = append(tail, [2]int{e - 1, e})
		e--
	}
	slices.Reverse(tail)
	if e > s {
		splitInner(text, s, e, emit)
	}
	for _, p := range tail {
		emit(p[0], p[1])
	}
}

func splitInner(text string, s, e int, emit func(int, int)) {
	chunk := text[s:e]
	for _, arrow := range []string{"-->", "->", "=>", "<-"} {
		if idx := strings.Index(chunk, arrow); idx >= 0 {
			if idx > 0 {
				splitInner(text, s, s+idx, emit)
			}
			emit(s+idx, s+idx+len(arrow))
			if idx+len(arrow) < len(chunk) {
				splitInner(text, s+idx+len(arrow), e, emit)
			}
			return
		}
	}
	if idx := strings.IndexByte(chunk, '/'); idx >= 0 && strings.ToLower(chunk) != "o/" {
		if idx > 0 {
			splitInner(text, s, s+idx, emit)
		}
		emit(s+idx, s+idx+1)
		if idx+1 < len(chunk) {
			splitInner(text, s+idx+1, e, emit)
		}
		return
	}
	if m := plusCountRe.FindStringSubmatchIndex(chunk); m != nil {
		emit(s, s+m[3])
		emit(s+m[4], e)
		return
	}
	if m := xCountPreRe.FindStringSubmatchIndex(chunk); m != nil {
		emit(s, s+m[3])
		emit(s+m[4], e)
		return
	}
	if m := xCountSufRe.FindStringSubmatchIndex(chunk); m != nil {
		emit(s, s+m[3]+1)
		emit(s+m[4], e)
		return
	}
	emit(s, e)
}

var wordNumbers = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6,
	"seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12,
	"thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17,
	"eighteen": 18, "nineteen": 19, "twenty": 20,
}

func parseCountToken(raw string) (int, bool) {
	cl := strings.ToLower(strings.Trim(raw, ",.;:*!()[]?\"'"))
	if n, ok := wordNumbers[cl]; ok {
		return n, true
	}
	t := strings.TrimPrefix(cl, "+")
	t = strings.TrimPrefix(t, "x")
	t = strings.TrimSuffix(t, "x")
	if t == "" || len(t) > 3 {
		return 0, false
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < 1 || n > 999 {
		return 0, false
	}
	return n, true
}
