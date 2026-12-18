package extract

import "testing"

func TestWikimediaHostsAndLanguages(t *testing.T) {
	for _, host := range []string{"en.wiktionary.org", "www.wikidata.org", "www.mediawiki.org", "commons.wikimedia.org", "DE.wikipedia.org."} {
		if !IsWikimediaHost(host) {
			t.Errorf("IsWikimediaHost(%q) = false", host)
		}
	}
	for _, host := range []string{"", "evilwikipedia.org", ".wikimedia.org", "wikipedia.org.evil.example"} {
		if IsWikimediaHost(host) {
			t.Errorf("IsWikimediaHost(%q) = true", host)
		}
	}
	for host, want := range map[string]string{"de.m.wikipedia.org": "de", "www.wikipedia.org": "", "example.com": ""} {
		if got := ExtractWikipediaLangFromHost(host); got != want {
			t.Errorf("ExtractWikipediaLangFromHost(%q) = %q, want %q", host, got, want)
		}
	}
	if got := NormalizeWikipediaLang("  ZH  ", "en"); got != "zh" {
		t.Errorf("language = %q, want zh", got)
	}
	if got := NormalizeWikipediaLang("bad_lang!!", "en"); got != "en" {
		t.Errorf("invalid language = %q, want the fallback", got)
	}
}

func TestWikipediaTitlesOutsideArticlesAreRefused(t *testing.T) {
	for _, title := range []string{"", "Special:Search", ":Special:Search", "Special : Search", "Spezial:Suche", "Custom_talk:Topic", "../w/api.php"} {
		if !IsDisallowedWikipediaTitle(title) {
			t.Errorf("IsDisallowedWikipediaTitle(%q) = false", title)
		}
		if got := BuildWikipediaDirectTitleGuessURL(title, "en"); got != "" {
			t.Errorf("title guess for %q = %q, want none", title, got)
		}
	}
	if IsDisallowedWikipediaTitle("Star_Wars:_Episode_IV") {
		t.Error("an article title with a colon was refused")
	}
}

func TestWikipediaTitleGuess(t *testing.T) {
	for _, tc := range []struct{ query, lang, want string }{
		{"history of the internet", "en", "https://en.wikipedia.org/wiki/History_of_the_Internet"},
		{"HTTP/2 protocol", "de", "https://de.wikipedia.org/wiki/HTTP/2_Protocol"},
		{"site:en.wikipedia.org robots", "en", ""},
		{"one two three four five six seven", "en", ""},
	} {
		if got := BuildWikipediaDirectTitleGuessURL(tc.query, tc.lang); got != tc.want {
			t.Errorf("guess for %q = %q, want %q", tc.query, got, tc.want)
		}
	}
}
