package esi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"evesynapse/internal/eveid"
)

// idRoutes are the routes about one character, corporation or alliance, by
// first path segment, with the kinds of id ESI answers each for.
var idRoutes = map[string][]eveid.Kind{
	"characters":   {eveid.Character, eveid.NPCCharacter},
	"corporations": {eveid.Corporation, eveid.NPCCorporation},
	"alliances":    {eveid.Alliance},
}

// wrongIDRoute reports whether path asks one of those routes about an id
// of another kind, such as a corporation's under /characters/. ESI can only
// answer not found, and the failure spends the error budget every request
// shares, so it is answered here. An id in no known range goes through.
func wrongIDRoute(path string) bool {
	route, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	kinds, ok := idRoutes[route]
	if !ok {
		return false
	}
	number, _, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(number, 10, 64)
	if err != nil || eveid.Of(id) == eveid.Unknown {
		return false
	}
	return !slices.ContainsFunc(kinds, func(kind eveid.Kind) bool { return eveid.Fits(id, kind) })
}

// wrongIDError is the answer to such a request: not found.
func wrongIDError(method, path string) error {
	return &StatusError{Method: method, Path: path, Code: http.StatusNotFound, Detail: "the id belongs to another kind of thing"}
}
