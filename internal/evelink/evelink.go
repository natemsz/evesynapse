// Package evelink writes and reads EVE's in-game links: a target that
// opens a window in the game, such as showinfo:648, in the markup that
// mail, chat and the Notepad share.
package evelink

import (
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Type is the target that shows an item type.
func Type(typeID int64) string { return "showinfo:" + strconv.FormatInt(typeID, 10) }

// Kill is the target that shows a kill report.
func Kill(killID int64, hash string) string {
	return "killReport:" + strconv.FormatInt(killID, 10) + ":" + hash
}

// Contract is the target that shows a contract in the place it is in.
func Contract(placeID, contractID int64) string {
	return "contract:" + strconv.FormatInt(placeID, 10) + "//" + strconv.FormatInt(contractID, 10)
}

// Fitting is the target that opens a fit, given as Ship DNA.
func Fitting(dna string) string { return "fitting:" + dna }

var noAngles = strings.NewReplacer("<", "", ">", "")

// Tag is a link to the target, ready to paste or to mail.
func Tag(target, label string) string {
	return "<url=" + target + ">" + noAngles.Replace(label) + "</url>"
}

var (
	escapeText   = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	escapeAngles = strings.NewReplacer("<", "&lt;", ">", "&gt;")
)

// Text is plain text made safe to put in a mail. The game decodes only
// these three characters, so quotes and apostrophes stay as they are.
func Text(s string) string { return escapeText.Replace(s) }

// gameTag is a tag the game knows; anything else between angle brackets
// is dropped by the game, with the text around it when it never closes.
var gameTag = regexp.MustCompile(`(?i)</?(?:a|b|i|u|t|br|url|font|hint|left|right|color|center|fontsize|localized|uppercase|letterspace)\b[^<>]*>`)

// Typed is a mail as a person wrote it, ready to send: the game's own
// tags work, and any other angle bracket is text, as in "I <3 this".
func Typed(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range gameTag.FindAllStringIndex(s, -1) {
		b.WriteString(escapeAngles.Replace(s[last:m[0]]))
		b.WriteString(s[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(escapeAngles.Replace(s[last:]))
	return b.String()
}

var (
	anyTag   = regexp.MustCompile(`</?([A-Za-z][A-Za-z0-9]*)[^<>]*>`)
	linkOpen = regexp.MustCompile(`(?i)<(?:a\s[^<>]*?href|url)\s*=\s*["']?([a-z]+):([^"'<>\s]*)`)
)

// plainText decodes a run of a mail's text. One that spells out a tag of
// the game's keeps its escapes, or sending it on would make the tag work.
func plainText(s string) string {
	if text := html.UnescapeString(s); !gameTag.MatchString(text) {
		return text
	}
	return s
}

// Plain is a mail as text to write on from: tags dropped, line breaks
// and links into the game kept.
func Plain(body string) string {
	var b strings.Builder
	last, linked := 0, false
	for _, m := range anyTag.FindAllStringSubmatchIndex(body, -1) {
		b.WriteString(plainText(body[last:m[0]]))
		last = m[1]
		tag, name := body[m[0]:m[1]], strings.ToLower(body[m[2]:m[3]])
		closing := strings.HasPrefix(tag, "</")
		switch {
		case name == "br" || name == "p" && closing:
			b.WriteByte('\n')
		case name != "a" && name != "url":
		case closing && linked:
			b.WriteString("</url>")
			linked = false
		case !closing && !linked:
			if found := Find(tag); len(found) == 1 {
				b.WriteString("<url=" + found[0].Scheme + ":" + found[0].Payload + ">")
				linked = true
			}
		}
	}
	b.WriteString(plainText(body[last:]))
	if linked {
		b.WriteString("</url>")
	}
	return strings.TrimSpace(b.String())
}

// Link is a link into the game: what opens it, and what it opens.
type Link struct{ Scheme, Payload string }

// Is reports whether the link is of the scheme. The game writes schemes
// in camel case and reads them in any.
func (l Link) Is(scheme string) bool { return strings.EqualFold(l.Scheme, scheme) }

// Find lists the links into the game in a mail, each once, in order.
// The game writes a link as <a href="...">, and as <url=...> in chat.
func Find(body string) []Link {
	var out []Link
	for _, m := range linkOpen.FindAllStringSubmatch(body, -1) {
		l := Link{Scheme: m[1], Payload: html.UnescapeString(m[2])}
		if !l.Is("http") && !l.Is("https") && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// Shown reads a showinfo link: a type, and the one thing of that type
// it shows, 0 when it shows the type itself.
func (l Link) Shown() (typeID, itemID int64, ok bool) {
	if !l.Is("showinfo") {
		return 0, 0, false
	}
	typeText, itemText, one := strings.Cut(l.Payload, "//")
	typeID, err := strconv.ParseInt(typeText, 10, 64)
	if err != nil || typeID <= 0 {
		return 0, 0, false
	}
	if one {
		if itemID, err = strconv.ParseInt(itemText, 10, 64); err != nil || itemID <= 0 {
			return 0, 0, false
		}
	}
	return typeID, itemID, true
}

// KillID reads a kill report link.
func (l Link) KillID() (int64, bool) {
	if !l.Is("killReport") {
		return 0, false
	}
	idText, _, _ := strings.Cut(l.Payload, ":")
	id, err := strconv.ParseInt(idText, 10, 64)
	return id, err == nil && id > 0
}
