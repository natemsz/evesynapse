package module

import "testing"

// TestIsLocalPath: a redirect target stays on the site only when it is
// a path under a single leading slash. Scheme-relative and backslash
// forms leave the site in a browser, and CR/LF would break out of the
// Location header.
func TestIsLocalPath(t *testing.T) {
	for _, n := range []string{
		"/",
		"/a/b?x=1",
		"/market/?type=34",
		"/intel/workbench/12/?x=1",
	} {
		if !IsLocalPath(n) {
			t.Errorf("IsLocalPath(%q) = false, want true", n)
		}
	}
	for _, n := range []string{
		"",
		"ok",
		"https://evil.com",
		"//evil.com",
		"/\\evil.com",
		"javascript:alert(1)",
		"/ok\r\nLocation: https://evil.com",
		"/\t/evil.com",
		"/ok\x00",
		"/ok\x7f",
	} {
		if IsLocalPath(n) {
			t.Errorf("IsLocalPath(%q) = true, want false", n)
		}
	}
}
