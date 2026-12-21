package extract

import "testing"

func TestParseWikipediaArticleURL(t *testing.T) {
	for address, want := range map[string]string{
		"https://en.wikipedia.org/wiki/Foo?action=render":                        "https://en.wikipedia.org/wiki/Foo",
		"https://en.wikipedia.org/w/?title=Foo&action=render":                    "https://en.wikipedia.org/wiki/Foo",
		"https://en.wikipedia.org/w/index.php?title=Rust_(programming_language)": "https://en.wikipedia.org/wiki/Rust_(programming_language)",
		"https://en.wikipedia.org/w/index.php?oldid=123456":                      "https://en.wikipedia.org/w/index.php?oldid=123456",
		"https://simple.wikipedia.org/wiki/Rust":                                 "https://simple.wikipedia.org/wiki/Rust",
		"https://zh-min-nan.wikipedia.org/w/index.php?title=Rust":                "https://zh-min-nan.wikipedia.org/wiki/Rust",
		"https://be-x-old.m.wikipedia.org/wiki/Rust":                             "https://be-x-old.wikipedia.org/wiki/Rust",
		"https://en.wikipedia.org/wiki/%E0%A4%A":                                 "https://en.wikipedia.org/wiki/%25E0%25A4%25A",
		// As in MediaWiki, the last of several parameters counts. A page of another kind among them is refused.
		"https://en.wikipedia.org/w/index.php?title=&title=Rust":               "https://en.wikipedia.org/wiki/Rust",
		"https://en.wikipedia.org/w/index.php?oldid=bad&oldid=0123456":         "https://en.wikipedia.org/w/index.php?oldid=123456",
		"https://en.wikipedia.org/w/index.php?oldid=&curid=009876":             "https://en.wikipedia.org/w/index.php?curid=9876",
		"https://en.wikipedia.org/wiki/Rust?title=Rust&title=Special:Search":   "",
		"https://en.wikipedia.org/w/index.php?title=Special:Search&title=Rust": "",

		"not-a-url":                                                   "",
		"ftp://en.wikipedia.org/wiki/HTTP":                            "",
		"https://en.wikipedia.org/w/api.php":                          "",
		"https://en.wikipedia.org/w/api.php?action=render&oldid=123":  "",
		"https://en.wikipedia.org/wiki/HTTP/2?action=edit":            "",
		"https://en.wikipedia.org/w/index.php?title=Special:Search":   "",
		"https://en.wikipedia.org/w/index.php?title=Foo&action=edit":  "",
		"https://en.wikipedia.org/w/index.php?oldid=123456&diff=prev": "",
		"https://commons.wikipedia.org/wiki/Main_Page":                "",
		"https://meta.wikipedia.org/wiki/Main_Page":                   "",
		"https://login.wikipedia.org/wiki/Main_Page":                  "",
	} {
		got := ""
		if article := ParseWikipediaArticleURL(address); article != nil {
			got = article.CanonicalURL
		}
		if got != want {
			t.Errorf("%s: %q, want %q", address, got, want)
		}
	}
}
