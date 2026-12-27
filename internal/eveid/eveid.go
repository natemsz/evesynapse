// Package eveid tells what an EVE id belongs to from the number alone. CCP
// numbers each kind of thing in a range of its own:
// https://developers.eveonline.com/docs/guides/id-ranges/
package eveid

import "math"

// Kind is what an id belongs to.
type Kind uint8

const (
	Unknown Kind = iota // in no range below
	Faction
	NPCCorporation // the game's own corporations, which nobody runs
	NPCCharacter   // agents and the heads of NPC corporations
	Region
	Constellation
	System
	Celestial // suns, planets, moons and asteroid belts
	Stargate
	Station
	Fixture // universes, asteroids, control bunkers, promenades and districts
	Character
	Corporation
	Alliance
	Legacy // a character, corporation or alliance from before 2010-11-03
	Item   // a spawned item; player structures are numbered as items
)

// ranges is CCP's table, ends included. CCP's last range for characters
// stops at 2,129,999,999; the rest of the 32 bits is where the next ones go.
var ranges = []struct {
	from, to int64
	kind     Kind
}{
	{500_000, 599_999, Faction},
	{1_000_000, 1_999_999, NPCCorporation},
	{3_000_000, 3_999_999, NPCCharacter},
	{9_000_000, 9_999_999, Fixture},
	{10_000_000, 19_999_999, Region},
	{20_000_000, 29_999_999, Constellation},
	{30_000_000, 39_999_999, System},
	{40_000_000, 49_999_999, Celestial},
	{50_000_000, 59_999_999, Stargate},
	{60_000_000, 69_999_999, Station},
	{70_000_000, 80_099_999, Fixture},
	{81_000_000, 84_999_999, Fixture},
	{90_000_000, 97_999_999, Character},
	{98_000_000, 98_999_999, Corporation},
	{99_000_000, 99_999_999, Alliance},
	{100_000_000, 2_099_999_999, Legacy},
	{2_100_000_000, math.MaxInt32, Character},
	{1_000_000_000_000, math.MaxInt64, Item},
}

// Of names the kind of thing id belongs to.
func Of(id int64) Kind {
	for _, r := range ranges {
		if id >= r.from && id <= r.to {
			return r.kind
		}
	}
	return Unknown
}

// Fits reports whether id is in a range that kind is numbered from. An id
// from before 2010-11-03 fits a character, a corporation and an alliance.
func Fits(id int64, kind Kind) bool {
	of := Of(id)
	return of == kind || of == Legacy && (kind == Character || kind == Corporation || kind == Alliance)
}

// PlayerCorporation reports whether id is a corporation players run.
func PlayerCorporation(id int64) bool { return id > 0 && Of(id) != NPCCorporation }
