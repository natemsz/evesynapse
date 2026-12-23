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
// leaves, the choice in force is never folded away, and paging keeps
// the filters.
func TestFitBrowserRows(t *testing.T) {
	cards := []FitCard{
		{Name: "a", Hull: "Frigate", Tags: []string{"solo"}}, {Name: "b", Hull: "Frigate", Tags: []string{"gang"}},
		{Name: "c", Hull: "Cruiser", Tags: []string{"gang"}}, {Name: "d", Hull: "Battleship", Tags: []string{"gang"}},
		{Name: "e", Hull: "Destroyer", Tags: []string{"gang"}},
	}
	hull := FilterFitHull("destroyer")
	hull.Most = 2
	b := &FitBrowser{Path: "/x/", Sorts: []FitSort{SortFitName, SortFitShip}, Filters: []FitFilter{hull, FilterFitTag("gang")}, Per: 1, Page: 1}
	view := b.Run(cards)
	if got := cardNames(view); got != "e" || view.Found != 1 || view.Total != 5 {
		t.Fatalf("shows %q (%d of %d), want e, 1 of 5", got, view.Found, view.Total)
	}
	classes := view.Rows[0]
	if len(classes.Choices) != 2 || !classes.Choices[1].On || classes.Choices[1].Value != "Destroyer" || len(classes.More) != 2 {
		t.Errorf("ship classes %+v, more %+v: want the one in force in sight and two folded", classes.Choices, classes.More)
	}
	for _, c := range append(classes.Choices, classes.More...) {
		if c.Count != 1 {
			t.Errorf("%s counts %d, want 1: only the fits tagged gang", c.Label, c.Count)
		}
	}
	b.Filters[0].Value = ""
	if view = b.Run(cards); view.Found != 4 || len(view.Cards) != 1 || view.Pager == nil || view.Pager.NextHref != "/x/?page=2&tag=gang" {
		t.Errorf("found %d, drew %d, pager %+v: want four fits one to a page, the tag kept", view.Found, len(view.Cards), view.Pager)
	}
	// A form on a page past the end leads back to the page shown.
	b.Page = 9
	if view = b.Run(cards); view.Self != "/x/?page=4&tag=gang" {
		t.Errorf("page 9 of 4 calls itself %s", view.Self)
	}
}
