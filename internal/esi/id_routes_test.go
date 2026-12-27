package esi

import "testing"

// TestWrongIDRoute: a request is held back only when its id can belong to
// nothing the route answers for. Holding back a real one would leave a
// pilot or a corporation without a record, with no error to show for it.
func TestWrongIDRoute(t *testing.T) {
	for path, wrong := range map[string]bool{
		"/characters/90000000/":                     false,
		"/characters/97999999/":                     false,
		"/characters/2112000000/skills/":            false,
		"/characters/2147483647/":                   false, // past the end of CCP's table
		"/characters/100000000/":                    false, // before 2010: any of the three
		"/characters/3008416/":                      false, // an agent
		"/characters/1/":                            false, // in no range
		"/characters/2900000001/":                   false, // the demo cast
		"/characters/affiliation/":                  false,
		"/corporations/98000000/":                   false,
		"/corporations/1000125/":                    false, // CONCORD
		"/corporations/2099999999/alliancehistory/": false,
		"/corporations/npccorps/":                   false,
		"/alliances/99999999/corporations/":         false,
		"/alliances/":                               false,
		"/contracts/public/items/98000001/":         false,
		"/characters/98000000/":                     true,
		"/characters/99999999/":                     true,
		"/characters/1000125/":                      true,
		"/characters/500001/":                       true, // a faction
		"/characters/30000142/":                     true,
		"/corporations/97999999/":                   true,
		"/corporations/99000000/":                   true,
		"/corporations/2112000000/":                 true,
		"/alliances/98999999/":                      true,
		"/alliances/1000125/":                       true,
	} {
		if got := wrongIDRoute(path); got != wrong {
			t.Errorf("wrongIDRoute(%s) = %v, want %v", path, got, wrong)
		}
	}
}
