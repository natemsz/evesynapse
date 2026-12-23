package publicfits

import (
	"strings"
	"testing"

	"evesynapse/internal/app/module"
)

// The browser's addresses leave out defaults (newest first, any faction,
// any age) and drop the page unless it is named.
func TestPublicFitAddress(t *testing.T) {
	blank := publicFitFilters{Sort: publicFitDefaultSort, Faction: "any", Page: 1}
	if got := blank.browser().Address(nil); got != module.PublicFitsPath {
		t.Errorf("blank filters = %q, want %q", got, module.PublicFitsPath)
	}

	full := publicFitFilters{
		Q: "rift", Role: "Logistics", Hull: "Frigate", HullQ: "rif",
		IncludeName: "Medium Shield Extender I", ExcludeName: "Warp Disruptor",
		Faction: "none", Tag: "pvp", Sort: "rank", SinceDays: 14,
		MinStars: 4.5, MaxPrice: 1000000, Alpha: true, Page: 3, For: "7",
	}
	first := module.PublicFitsPath + "?alpha=1&exclude=Warp+Disruptor&faction=none&for=7&hull=Frigate" +
		"&hullq=rif&include=Medium+Shield+Extender+I&maxprice=1000000" +
		"&q=rift&role=Logistics&sort=rank&stars=4.5&tag=pvp&updated=14"
	if got := full.browser().Address(nil); got != first {
		t.Errorf("full filters:\n got %q\nwant %q", got, first)
	}
	if got := full.browser().View().Self; !strings.Contains(got, "&page=3&") {
		t.Errorf("this page's own address = %q, want page=3 kept", got)
	}

	changed := full.browser().Address(map[string]string{"sort": publicFitDefaultSort, "q": "", "tag": "solo", "updated": ""})
	for _, dropped := range []string{"sort=", "q=rift", "tag=pvp", "updated="} {
		if strings.Contains(changed, dropped) {
			t.Errorf("changed address %q keeps %q", changed, dropped)
		}
	}
	if !strings.Contains(changed, "tag=solo") {
		t.Errorf("changed address %q misses tag=solo", changed)
	}
}
