package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRulesForKeyedRequest(t *testing.T) {
	usajobs := "https://data.usajobs.gov/api/search?Keyword=software"
	r := RulesForKeyedRequest(usajobs, " me@example.com ", "", 0, 0)
	if r.Host != "data.usajobs.gov" || r.UserAgent != "me@example.com" || r.TimeoutMs != 15_000 || r.MaxBytes != 2<<20 {
		t.Errorf("%+v", r)
	}
	if r = RulesForKeyedRequest(usajobs, "a\nb", "", 1, 1e12); r.UserAgent != AllowlistedUserAgentProfiles["usajobs"] || r.TimeoutMs != 500 || r.MaxBytes != 8<<20 {
		t.Errorf("%+v", r)
	}
	if r = RulesForKeyedRequest("https://api.data.gov/x", "me@example.com", "", 0, 0); r.UserAgent != DefaultPolicyUserAgent || r.PauseMs != DefaultKeyedPauseMs || !r.OneAtATime {
		t.Errorf("another API must not learn the key owner's address and must enforce 1000ms pacing + serialization: %+v", r)
	}
	if r = RulesForKeyedRequest("https://api.yelp.com/v3/businesses/search", "", "CustomBot/1.0 (ops@example.com)", 0, 0); r.UserAgent != "CustomBot/1.0 (ops@example.com)" || r.PauseMs != DefaultKeyedPauseMs || !r.OneAtATime {
		t.Errorf("expected operator fallback UA and 1000ms serialized pacing, got %+v", r)
	}
	if r = RulesForKeyedRequest("https://nominatim.openstreetmap.org/search", "", "", 0, 0); r.PauseMs != 1000 || !r.OneAtATime {
		t.Errorf("%+v", r)
	}
	const wantMusicBrainzUA = "EdgeFetch (bot@edgefetch.dev; musicbrainz-client)"
	if ua := ResolveEffectiveUserAgent("musicbrainz", "musicbrainz.org", ""); ua != wantMusicBrainzUA {
		t.Errorf("musicbrainz UA = %q, want %q", ua, wantMusicBrainzUA)
	}
	mb := RulesForKeyedRequest("https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json", "", "", 0, 0)
	if mb.UserAgent != wantMusicBrainzUA || !mb.OneAtATime || mb.PauseMs < 1100 {
		t.Errorf("musicbrainz rules = %+v, want UA=%q OneAtATime=true PauseMs>=1100", mb, wantMusicBrainzUA)
	}
	if got := ResolveEffectiveUserAgent("", "api.weather.gov", "ExampleOrg-EdgeFetch (ops@example.com)"); got != "EdgeFetch (ops@example.com; weather-gov-client)" {
		t.Errorf("weather.gov custom operator contact = %q", got)
	}
	if got := ResolveEffectiveUserAgent("", "nominatim.openstreetmap.org", "ExampleOrg-EdgeFetch (ops@example.com)"); got != "EdgeFetch (ops@example.com; osm-polite-client)" {
		t.Errorf("osm custom operator contact = %q", got)
	}
	if got := ResolveEffectiveUserAgent("sec-edgar:ops@example.com", "data.sec.gov", ""); got != "EdgeFetch (ops@example.com; sec-edgar-client)" {
		t.Errorf("sec-edgar explicit operator contact = %q", got)
	}
	if got := ResolveEffectiveUserAgent("sec-edgar:ops@example.com\r\nX-Evil: 1", "data.sec.gov", ""); got != "EdgeFetch (ops@example.com; sec-edgar-client)" {
		t.Errorf("sec-edgar CRLF sanitized contact = %q", got)
	}
	// Playground HTML containing bare adapter catalog strings (*.memberclicks.net, *.site-ym.com) must not trigger association-ams-pack.
	playgroundHTML := `<html><head><title>Adapter Playground</title></head><body><h1>Adapter Playground</h1><select><option>Association AMS Pack (Novi AMS, MemberClicks, YourMembership)</option></select><script>const adapters=[{"id":"association-ams-pack","domains":["*.memberclicks.net","*.site-ym.com"]}];</script></body></html>`
	if doc, ok := ApplyDeclarativeHTMLExtractorLazy(playgroundHTML, "https://edgefetch.dev/adapters/playground/?adapter=crates-io", "", nil, false, nil); ok && doc != nil && doc.ExtractorID == "association-ams-pack" {
		t.Fatalf("association-ams-pack falsely matched playground dropdown: %+v", doc)
	}
}

// testdata/adapter_policies.json holds the rules for the sites of several hundred adapters.
func TestAdapterPolicyGoldens(t *testing.T) {
	data, err := os.ReadFile("testdata/adapter_policies.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string `json:"name"`
		Args struct {
			URL string `json:"url"`
		} `json:"args"`
		Want AdapterPolicy `json:"want"`
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%d cases: %v", len(cases), err)
	}
	for _, c := range cases {
		if got := ResolveAdapterPolicyForURL(c.Args.URL); got != c.Want {
			t.Errorf("%s: %+v, want %+v", c.Name, got, c.Want)
		}
	}
}

func TestRefuseKeyedRedirect(t *testing.T) {
	const from = "https://api.test/v1?key=k"
	for location, want := range map[string]string{
		"":                       "redirect_blocked",
		"/v2":                    "redirect_blocked",
		"https://API.test:443/a": "redirect_blocked",
		"https://evil.test/":     "cross_origin_redirect_blocked",
		"http://api.test/":       "cross_origin_redirect_blocked",
		"//evil.test":            "cross_origin_redirect_blocked",
		"https://[":              "cross_origin_redirect_blocked",
	} {
		if code, _ := RefuseKeyedRedirect(from, location); code != want {
			t.Errorf("%q: %s", location, code)
		}
	}
}

func TestHasPageBesidesAPI(t *testing.T) {
	const api = "https://api.test/v1/x"
	if HasPageBesidesAPI("a", api, api+"?q=1") || !HasPageBesidesAPI("a", api, "https://www.test/x") || HasPageBesidesAPI("walmart", api, "https://www.walmart.com/ip/1") {
		t.Error("which pages can be read without the API")
	}
	for status, want := range map[int]int{404: 404, 429: 429, 500: 502, 302: 502, 0: 502} {
		if got := KeyedRefusalStatus(status); got != want {
			t.Errorf("%d: %d", status, got)
		}
	}
}

func TestDecideOfficialAPIOutcomeFormatErrorAndSanitizeStoredMarkdown(t *testing.T) {
	ve := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "key", AdapterID: "fred", APIURL: "https://api.stlouisfed.org/x", PageURL: "https://fred.stlouisfed.org/x",
		Outcome: "vault_error", Status: 503, Error: "vault_error", Provider: "fred", Message: "locked",
	})
	if !ve.Refuse || ve.Status != 503 || ve.Body["outcome"] != "vault_error" {
		t.Fatalf("vault_error=%+v", ve)
	}
	fb := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "key", AdapterID: "fred", APIURL: "https://api.stlouisfed.org/x", PageURL: "https://fred.stlouisfed.org/x",
		Outcome: "missing_key", Status: 401,
	})
	if fb.Refuse || !fb.HasPage {
		t.Fatalf("expected page fallback, got %+v", fb)
	}
	wm := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "fetch", AdapterID: "walmart", APIURL: "https://api.walmart.com/x", PageURL: "https://www.walmart.com/ip/1",
		Status: 500, Error: "upstream_http_500", Message: "bad",
	})
	if !wm.Refuse || wm.Status != 502 || wm.Body["adapter"] != "walmart" {
		t.Fatalf("walmart=%+v", wm)
	}
	rpByErr := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "fetch", AdapterID: "fred", APIURL: "https://api.stlouisfed.org/x", PageURL: "https://fred.stlouisfed.org/series/GDP",
		Status: 422, Error: "robots_page_disallowed", Message: "robots.txt disallowed /series/GDP",
	})
	if !rpByErr.Refuse || !rpByErr.HasPage || rpByErr.Status != 422 || rpByErr.Body["blockedBy"] != "robots_page" {
		t.Fatalf("robots_page_disallowed must force Refuse even when hasPage=true: %+v", rpByErr)
	}
	rpByField := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "fetch", AdapterID: "fred", APIURL: "https://api.stlouisfed.org/x", PageURL: "https://fred.stlouisfed.org/series/GDP",
		Status: 422, Error: "robots_disallowed", BlockedBy: "robots_page", Message: "robots.txt disallowed /series/GDP",
	})
	if !rpByField.Refuse || !rpByField.HasPage || rpByField.Status != 422 || rpByField.Body["blockedBy"] != "robots_page" {
		t.Fatalf("blockedBy=robots_page must force Refuse even when hasPage=true: %+v", rpByField)
	}
	apiOnlyRobots := DecideOfficialAPIOutcome(OfficialAPIDecisionInput{
		Phase: "fetch", AdapterID: "fred", APIURL: "https://api.stlouisfed.org/x", PageURL: "https://fred.stlouisfed.org/series/GDP",
		Status: 422, Error: "robots_disallowed", Message: "robots.txt disallowed /x",
	})
	if apiOnlyRobots.Refuse || !apiOnlyRobots.HasPage {
		t.Fatalf("API-host-only robots refusal must still allow HTML page fallback: %+v", apiOnlyRobots)
	}
	origErr := FormatKeyedFetchError("origin_pin_mismatch", 0, "", nil, nil)
	if origErr.Status != 403 || origErr.Error != "origin_pin_mismatch" {
		t.Fatalf("origErr=%+v", origErr)
	}
	httpErr := FormatKeyedFetchError("upstream_http", 429, "https://api.test/?k=secret1234", []string{"secret1234"}, strings.TrimSpace)
	if httpErr.Status != 429 || httpErr.Error != "upstream_http_429" || strings.Contains(httpErr.Message, "secret1234") {
		t.Fatalf("httpErr=%+v", httpErr)
	}
	scrubbed := ScrubSecretsFromText("err token=mysecret9999 Bearer abcdefghij", []string{"mysecret9999"}, strings.TrimSpace)
	if strings.Contains(scrubbed, "mysecret9999") {
		t.Fatalf("ScrubSecretsFromText leaked secret: %q", scrubbed)
	}
	md, n, cps := SanitizeStoredMarkdown("hi\x00\u200B\r\nthere", true, 64)
	if md != "hi\nthere" || n != len("hi\nthere") || cps == nil {
		t.Fatalf("SanitizeStoredMarkdown fast=%q n=%d cps=%v", md, n, cps)
	}
	md2, _, _ := SanitizeStoredMarkdown("```html\n<script>1</script>\n```\n<img onerror=1>", true, 64)
	if strings.Contains(md2, "<img") {
		t.Fatalf("SanitizeStoredMarkdown fenced must sanitize prose: %q", md2)
	}
}

func TestResolveValidSECContactParity(t *testing.T) {
	rejected := []string{
		"",
		"   ",
		"MyBot",
		"bot@edgefetch.dev",
		"BOT@EDGEFETCH.DEV",
		"EdgeFetch (bot@edgefetch.dev)",
		"you@example.com",
		"user@example.com",
		"email@example.com",
		"name@example.com",
		"your@example.com",
		"your-email@yourdomain.com",
		"placeholder@example.com",
		"changeme@acme.io",
		"ops@yourcompany.com",
		"ops@localhost",
		"ops@sub.localhost",
		"ops@foo.invalid",
		"ops@example.123",
		"ops@example.com\r\nX-Injected: 1",
		"ops@example.com\n",
		"mailto:bot@edgefetch.dev",
	}
	for _, raw := range rejected {
		if got := ResolveValidSECContact(raw); got != "" {
			t.Errorf("ResolveValidSECContact(%q) = %q, want empty", raw, got)
		}
	}

	accepted := map[string]string{
		"ops@example.com":                "ops@example.com",
		"AcmeBot (sec@acme.io)":          "sec@acme.io",
		"mailto:sec-filings@acme-co.org": "sec-filings@acme-co.org",
	}
	for raw, want := range accepted {
		if got := ResolveValidSECContact(raw); got != want {
			t.Errorf("ResolveValidSECContact(%q) = %q, want %q", raw, got, want)
		}
	}
}
