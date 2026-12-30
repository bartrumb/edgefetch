package company

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

func TestBuildPrefersWikidataGitHubOrgOverGuessedNamesake(t *testing.T) {
	wdEntity := `{"entities":{"Q12345":{"id":"Q12345","labels":{"en":{"value":"Acme Widgets"}},"claims":{` +
		`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://acmewidgets.example/"}}}],` +
		`"P2037":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"acme-widgets-official"}}}]` +
		`}}}}`
	guessed404 := `{"message":"Not Found","documentation_url":"https://docs.github.com/rest"}`
	officialGH := `{"login":"acme-widgets-official","name":"Acme Widgets Official","blog":"https://acmewidgets.example","public_repos":42,"followers":120}`

	var fetchedURLs []string
	out, err := Build(context.Background(), Request{Name: "Acme Widgets", Domain: "acmewidgets.example"}, Fetchers{
		Page: func(_ context.Context, u string) *HomepageInput {
			if u == "https://acmewidgets.example/" {
				return &HomepageInput{
					URL:      u,
					FinalURL: u,
					HTML:     `<html><head><title>Acme Widgets</title><link rel="sameAs" href="https://www.wikidata.org/entity/Q12345"></head><body></body></html>`,
				}
			}
			return nil
		},
		JSON: func(_ context.Context, u string) string {
			fetchedURLs = append(fetchedURLs, u)
			switch u {
			case "https://api.github.com/orgs/acmewidgets":
				return guessed404
			case "https://api.github.com/orgs/acme-widgets-official":
				return officialGH
			case WikidataEntityURL("Q12345"):
				return wdEntity
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Build error: %v", err)
	}
	if !slices.Contains(fetchedURLs, "https://api.github.com/orgs/acme-widgets-official") {
		t.Fatalf("expected P2037 GitHub org URL to be fetched, fetched=%v", fetchedURLs)
	}
	if out.GitHub == nil || out.GitHub.Login != "acme-widgets-official" || out.GitHub.PublicRepos != 42 {
		t.Fatalf("expected P2037 GitHub org to win over guessed 404 body, got %+v", out.GitHub)
	}
}

func TestWikidataFallsBackToWikipediaWhenHomepageQIDFailsPick(t *testing.T) {
	wrongEntity := `{"entities":{"Q11111":{"id":"Q11111","labels":{"en":{"value":"Unrelated Standard"}},"claims":{` +
		`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://other-org.example/"}}}]` +
		`}}}}`
	rightEntity := `{"entities":{"Q22222":{"id":"Q22222","labels":{"en":{"value":"Nimbus Labs"}},"claims":{` +
		`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://nimbuslabs.example/"}}}],` +
		`"P571":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"time","value":{"time":"+2018-00-00T00:00:00Z","precision":9}}}}]` +
		`}}}}`

	out, err := Build(context.Background(), Request{Name: "Nimbus Labs", Domain: "nimbuslabs.example"}, Fetchers{
		Page: func(_ context.Context, u string) *HomepageInput {
			switch u {
			case "https://nimbuslabs.example/":
				return &HomepageInput{
					URL:      u,
					FinalURL: u,
					HTML:     `<html><head><title>Nimbus Labs</title></head><body>See <a href="https://www.wikidata.org/entity/Q11111">standard</a></body></html>`,
				}
			case "https://en.wikipedia.org/wiki/Nimbus_Labs":
				return &HomepageInput{
					URL:      u,
					FinalURL: u,
					HTML:     `<html><script>RLCONF={"wgWikibaseItemId":"Q22222"};</script></html>`,
				}
			}
			return nil
		},
		JSON: func(_ context.Context, u string) string {
			switch u {
			case WikidataEntityURL("Q11111"):
				return wrongEntity
			case WikidataEntityURL("Q22222"):
				return rightEntity
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Build error: %v", err)
	}
	if out.WikidataID != "Q22222" || out.Founded != 2018 {
		t.Fatalf("expected fallback to Wikipedia QID Q22222 (founded 2018), got wikidataId=%q founded=%d", out.WikidataID, out.Founded)
	}
}

func TestOffsiteHomepageRedirectDoesNotPoisonProfile(t *testing.T) {
	offsiteHTML := `<html><head>
		<title>Parked Domain Broker</title>
		<meta name="description" content="Buy this domain now!">
		<script type="application/ld+json">{"@context":"https://schema.org","@type":"Organization","name":"Evil Broker","url":"https://broker.example/","description":"Domain parking","sameAs":["https://twitter.com/evilbroker"]}</script>
	</head><body><a href="https://github.com/evilbroker">GH</a></body></html>`

	prof := Merge(MergeInput{
		Name:   "Real Corp",
		Domain: "realcorp.example",
		Homepage: &HomepageInput{
			URL:      "https://realcorp.example/",
			FinalURL: "https://broker.example/for-sale",
			HTML:     offsiteHTML,
			Title:    "Parked Domain Broker",
		},
	})

	if !slices.Contains(prof.Warnings, "homepage_redirected_offsite") {
		t.Fatalf("expected homepage_redirected_offsite warning, got %v", prof.Warnings)
	}
	if prof.Name != "Real Corp" {
		t.Errorf("offsite redirect leaked into Name: got %q, want %q", prof.Name, "Real Corp")
	}
	if prof.Description != "" {
		t.Errorf("offsite redirect leaked into Description: got %q", prof.Description)
	}
	if prof.Socials != nil {
		t.Errorf("offsite redirect leaked into Socials: got %+v", prof.Socials)
	}
	if slices.Contains(prof.Sources, SourceHomepageMeta) || slices.Contains(prof.Sources, SourceHomepageLinks) || slices.Contains(prof.Sources, SourceHomepageJSONLD) {
		t.Errorf("offsite redirected homepage must not appear in Sources, got %v", prof.Sources)
	}
}

func TestWikidataTimePrecisionAndRangeValidation(t *testing.T) {
	makeSnak := func(rawJSON string) wdSnak {
		var s wdSnak
		s.Snaktype = "value"
		s.Datavalue.Type = "time"
		s.Datavalue.Value = json.RawMessage(rawJSON)
		return s
	}

	// Year precision (<= 9) zeroes month and day.
	y, k, ok := snakTime(makeSnak(`{"time":"+2023-12-31T00:00:00Z","precision":9}`))
	if !ok || y != 2023 || k != 20230000 || formatDateKey(y, k) != "2023" {
		t.Fatalf("precision=9: got (%d, %d, %v, %q), want (2023, 20230000, true, \"2023\")", y, k, ok, formatDateKey(y, k))
	}

	// Month precision (== 10) zeroes day while keeping month.
	y, k, ok = snakTime(makeSnak(`{"time":"+2023-06-30T00:00:00Z","precision":10}`))
	if !ok || y != 2023 || k != 20230600 || formatDateKey(y, k) != "2023-06" {
		t.Fatalf("precision=10: got (%d, %d, %v, %q), want (2023, 20230600, true, \"2023-06\")", y, k, ok, formatDateKey(y, k))
	}

	// Day precision (11) preserves month and day, so 2023-06-15 sorts after year-only 2023-12-31 (precision 9).
	yDay, kDay, okDay := snakTime(makeSnak(`{"time":"+2023-06-15T00:00:00Z","precision":11}`))
	if !okDay || yDay != 2023 || kDay != 20230615 || kDay <= 20230000 {
		t.Fatalf("precision=11: got (%d, %d, %v), want (2023, 20230615, true)", yDay, kDay, okDay)
	}

	// Out-of-range month (> 12) or day (> 31) must be rejected.
	for _, bad := range []string{
		`{"time":"+2023-13-01T00:00:00Z","precision":11}`,
		`{"time":"+2023-01-32T00:00:00Z","precision":11}`,
		`{"time":"+2023-99-99T00:00:00Z","precision":9}`,
	} {
		if yy, kk, okBad := snakTime(makeSnak(bad)); okBad {
			t.Errorf("snakTime(%s) = (%d, %d, true), want rejected", bad, yy, kk)
		}
	}
}
