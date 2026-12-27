package evelink

import "testing"

// TestMailText pins what a mail loses or keeps on its way out: a wrong
// answer reaches the reader in game, where nobody here sees it.
func TestMailText(t *testing.T) {
	for _, tc := range []struct{ name, got, want string }{
		{"text", Text(`O'Brien & "Co" <x>`), `O'Brien &amp; "Co" &lt;x&gt;`},
		{"typed", Typed(`I <3 <b>this</b>, 2 > 1 <url=showinfo:5//30000142>Jita</url>`),
			`I &lt;3 <b>this</b>, 2 &gt; 1 <url=showinfo:5//30000142>Jita</url>`},
		{"plain", Plain(`<font size="12">Go to <a href="showinfo:5//30000142"><b>Jita</b></a><br>see <a href="https://example.com">this</a> &lt;3</font>`),
			"Go to <url=showinfo:5//30000142>Jita</url>\nsee this <3"},
		{"forwarded example", Typed(Plain(`Type &lt;url=showinfo:648&gt;Badger&lt;/url&gt;, as in <url=showinfo:648>Badger</url>`)),
			`Type &lt;url=showinfo:648&gt;Badger&lt;/url&gt;, as in <url=showinfo:648>Badger</url>`},
		{"tag", Tag(Kill(5001, "abc"), "Rifter <lost>"), `<url=killReport:5001:abc>Rifter lost</url>`},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
