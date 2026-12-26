package module

import "net/url"

// SavedViews is an account's own named views of a page, for the "saved-views"
// partial: a chip for each, and the form that names the view shown.
type SavedViews struct {
	Label string     // what the chips are: "My filters"
	One   string     // what one of them is called: "filter"
	Path  string     // where a view is saved; Path + "/delete" deletes one
	Save  string     // the chip that saves the view shown, "" to offer none
	Views []NavLink  // the saved ones, the one shown active
	Shown url.Values // the view shown, as the form fields that say it
}
