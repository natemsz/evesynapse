package module

import (
	"strings"
	"testing"
)

func cardNames(v *FitBrowserView) string {
	var names []string
	for _, c := range v.Cards {
		names = append(names, c.Name)
	}
	return strings.Join(names, ",")
}

// TestFitBrowserModuleFilters: the with and without module filters keep
// only fits carrying the one and not the other, and each can be taken
// off by itself.
func TestFitBrowserModuleFilters(t *testing.T) {
	cards := []FitCard{
		{Name: "Brawler", Ship: "Rifter", Modules: "200mm autocannon ii\nsmall armor repairer ii"},
		{Name: "Kiter", Ship: "Slicer", Modules: "dual light pulse laser ii\nsmall ancillary armor repairer"},
		{Name: "Unfit", Ship: "Punisher"},
	}
	b := &FitBrowser{Path: "/doctrines/fits/", Include: "Autocannon", Exclude: "ancillary"}
	view := b.Run(cards)
	if got := cardNames(view); got != "Brawler" {
		t.Fatalf("module filters kept %q, want only Brawler", got)
	}
	if len(view.Active) != 2 || view.Active[0].Href != "/doctrines/fits/?exclude=ancillary" {
		t.Fatalf("filters in force = %+v, want the pair, each link keeping the other", view.Active)
	}
}

// TestFitBrowserRows: a row's counts are of the fits every other filter
// leaves, several values of one filter each let their fits in, each can be
// taken off by itself, and paging keeps the filters.
func TestFitBrowserRows(t *testing.T) {
	cards := []FitCard{
		{Name: "a", Hull: "Frigate", Tags: []string{"solo"}}, {Name: "b", Hull: "Frigate", Tags: []string{"gang"}},
		{Name: "c", Hull: "Cruiser", Tags: []string{"gang"}}, {Name: "d", Hull: "Battleship", Tags: []string{"gang"}},
		{Name: "e", Hull: "Destroyer", Tags: []string{"gang"}},
	}
	b := &FitBrowser{Path: "/x/", Sorts: []FitSort{SortFitName, SortFitShip}, Per: 2, Page: 1,
		Filters: []FitFilter{FilterFitHull([]string{"destroyer", "Cruiser"}), FilterFitTag([]string{"gang"}, nil)}}
	view := b.Run(cards)
	if got := cardNames(view); got != "c,e" || view.Found != 2 || view.Total != 5 {
		t.Fatalf("shows %q (%d of %d), want c and e, 2 of 5", got, view.Found, view.Total)
	}
	classes := view.Rows[0]
	if len(classes.Choices) != 4 || classes.AnyURL != "/x/?tag=gang" || view.Active[0].Href != "/x/?hull=Cruiser&tag=gang" {
		t.Errorf("ship classes %+v, filters in force %+v", classes, view.Active)
	}
	for _, c := range classes.Choices {
		if picked := c.Label == "Destroyer" || c.Label == "Cruiser"; c.Count != 1 || c.On != picked {
			t.Errorf("%s counts %d, picked %v: want 1, only the fits tagged gang", c.Label, c.Count, c.On)
		}
	}
	b.Per = 1
	b.Filters[0].Picked = nil
	if view = b.Run(cards); view.Found != 4 || len(view.Cards) != 1 || view.Pager == nil || view.Pager.NextHref != "/x/?page=2&tag=gang" {
		t.Errorf("found %d, drew %d, pager %+v: want four fits one to a page, the tag kept", view.Found, len(view.Cards), view.Pager)
	}
	// A form on a page past the end leads back to the page shown.
	b.Page = 9
	if view = b.Run(cards); view.Self != "/x/?page=4&tag=gang" {
		t.Errorf("page 9 of 4 calls itself %s", view.Self)
	}
}
