package company

import (
	"strings"
	"testing"
)

func TestExtractWikidataQIDsAndWikipediaCandidates(t *testing.T) {
	html := `<html><script>RLCONF={"wgWikibaseItemId":"Q47524722"};</script><a href="https://www.wikidata.org/wiki/Special:EntityData/Q47524722.json">wd</a><a href="https://www.wikidata.org/entity/Q95">other</a></html>`
	qids := ExtractWikidataQIDsFromHTML(html)
	if len(qids) != 2 || qids[0] != "Q47524722" || qids[1] != "Q95" {
		t.Fatalf("ExtractWikidataQIDsFromHTML=%v, want [Q47524722 Q95]", qids)
	}

	urls := WikipediaCandidateURLs("Cloudflare, Inc.", "cloudflare.com")
	if len(urls) != 2 || urls[0] != "https://en.wikipedia.org/wiki/Cloudflare" || urls[1] != "https://en.wikipedia.org/wiki/Cloudflare%2C_Inc" {
		t.Fatalf("WikipediaCandidateURLs(name)=%v", urls)
	}
	domOnly := WikipediaCandidateURLs("", "cloudflare.com")
	if len(domOnly) != 1 || domOnly[0] != "https://en.wikipedia.org/wiki/Cloudflare" {
		t.Fatalf("WikipediaCandidateURLs(domain)=%v", domOnly)
	}

	merged := MergeWikidataEntityBodies([]string{
		`{"entities":{"Q1":{"id":"Q1","labels":{"en":{"value":"Austin"}}}}}`,
		`{"entities":{"Q2":{"id":"Q2","labels":{"en":{"value":"NYSE"}}}}}`,
	})
	if !strings.Contains(merged, `"Q1"`) || !strings.Contains(merged, `"Q2"`) {
		t.Fatalf("MergeWikidataEntityBodies=%q", merged)
	}

	// Name-only PickWikidataEntity works from Special:EntityData without wbsearchentities JSON.
	entity := `{"entities":{"Q900002":{"id":"Q900002","labels":{"en":{"value":"Acme Widgets"}},"descriptions":{"en":{"value":"American software company"}},"claims":{"P5531":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"0001477333"}}}]}}}}`
	pick := PickWikidataEntity(PickInput{EntityJSONs: []string{entity}, Name: "Acme Widgets"})
	if !pick.OK || pick.QID != "Q900002" || pick.Followups == nil || pick.Followups.CIK != "0001477333" {
		t.Fatalf("PickWikidataEntity(name-only EntityData)=%+v", pick)
	}
}
