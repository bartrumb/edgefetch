package extract

import (
	"encoding/json"
	"os"
	"testing"
)

func TestRulesForKeyedRequest(t *testing.T) {
	usajobs := "https://data.usajobs.gov/api/search?Keyword=software"
	r := RulesForKeyedRequest(usajobs, " me@example.com ", 0, 0)
	if r.Host != "data.usajobs.gov" || r.UserAgent != "me@example.com" || r.TimeoutMs != 15_000 || r.MaxBytes != 2<<20 {
		t.Errorf("%+v", r)
	}
	if r = RulesForKeyedRequest(usajobs, "a\nb", 1, 1e12); r.UserAgent != AllowlistedUserAgentProfiles["usajobs"] || r.TimeoutMs != 500 || r.MaxBytes != 8<<20 {
		t.Errorf("%+v", r)
	}
	if r = RulesForKeyedRequest("https://api.data.gov/x", "me@example.com", 0, 0); r.UserAgent != DefaultPolicyUserAgent || r.OneAtATime {
		t.Errorf("another API must not learn the key owner's address: %+v", r)
	}
	if r = RulesForKeyedRequest("https://nominatim.openstreetmap.org/search", "", 0, 0); r.PauseMs != 1000 || !r.OneAtATime {
		t.Errorf("%+v", r)
	}
	const wantMusicBrainzUA = "EdgeFetch (bot@edgefetch.dev; musicbrainz-client)"
	if ua := ResolveEffectiveUserAgent("musicbrainz", "musicbrainz.org", ""); ua != wantMusicBrainzUA {
		t.Errorf("musicbrainz UA = %q, want %q", ua, wantMusicBrainzUA)
	}
	mb := RulesForKeyedRequest("https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json", "", 0, 0)
	if mb.UserAgent != wantMusicBrainzUA || !mb.OneAtATime || mb.PauseMs < 1100 {
		t.Errorf("musicbrainz rules = %+v, want UA=%q OneAtATime=true PauseMs>=1100", mb, wantMusicBrainzUA)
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
