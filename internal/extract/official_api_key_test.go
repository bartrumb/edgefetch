package extract

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestKeyOfTheCallerBeatsTheHubsOwn(t *testing.T) {
	env := map[string]string{"DATA_GOV_API_KEY": "hub-key", "NASA_API_KEY": "hub-nasa-key"}
	for _, c := range []struct {
		name, adapter, targetURL string
		keys, headers            string
		env                      map[string]string
		wantKey, source          string
		setting                  string
	}{
		{"shared provider", "regulations-gov", "", `{"api-data-gov":"mine"}`, ``, env, "mine", "caller", "DATA_GOV_API_KEY"},
		{"setting name", "fec", "", `{"DATA_GOV_API_KEY":" mine "}`, ``, env, "mine", "caller", "DATA_GOV_API_KEY"},
		{"adapter name", "fec", "", `{"FEC":"mine"}`, ``, env, "mine", "caller", "DATA_GOV_API_KEY"},
		{"header of one provider", "fec", "", ``, `{"X-Data-Gov-Api-Key":"mine"}`, env, "mine", "caller", "DATA_GOV_API_KEY"},
		{"header over field", "nasa-apis", "", `{"nasa-apis":"field"}`, `{"X-EdgeFetch-Api-Keys":"{\"nasa-apis\":\"header\"}"}`, env, "header", "caller", "NASA_API_KEY"},
		{"malformed header", "nasa-apis", "", ``, `{"x-edgefetch-api-keys":"{not json"}`, env, "hub-nasa-key", "env", "NASA_API_KEY"},
		{"not text", "nasa-apis", "", `{"nasa-apis":7}`, `[1]`, env, "hub-nasa-key", "env", "NASA_API_KEY"},
		{"two lines", "nasa-apis", "", `{"nasa-apis":"a\nb"}`, ``, env, "hub-nasa-key", "env", "NASA_API_KEY"},
		{"the hub's", "fec", "", `{"nasa-apis":"mine"}`, ``, env, "hub-key", "env", "DATA_GOV_API_KEY"},
		{"demo", "nasa-apis", "", ``, ``, nil, "DEMO_KEY", "demo", "NASA_API_KEY"},
		{"second host's setting legiscan", "state-legislatures", "https://api.legiscan.com/?op=getBill", ``, ``, map[string]string{"LEGISCAN_API_KEY": "older"}, "older", "env", "LEGISCAN_API_KEY"},
		{"first setting", "state-legislatures", "", ``, ``, map[string]string{"LEGISCAN_API_KEY": "older", "OPENSTATES_API_KEY": "first"}, "first", "env", "OPENSTATES_API_KEY"},
		{"second host's setting", "usda-nass-fdc", "https://api.nal.usda.gov/fdc/v1/foods/search", ``, ``, map[string]string{"USDA_FDC_API_KEY": "fdc"}, "fdc", "env", "USDA_FDC_API_KEY"},
	} {
		t.Run(c.name, func(t *testing.T) {
			caller := OfficialAPICaller{APIKeys: json.RawMessage(c.keys), Headers: json.RawMessage(c.headers), Env: c.env}
			got := PlanOfficialAPIKey(c.adapter, c.targetURL, caller).WithoutStored
			if !got.OK || got.APIKey != c.wantKey || got.Source != c.source || got.EnvKeyName != c.setting {
				t.Fatalf("answer = %+v", got)
			}
			if got.RequiresPrivateVisibility != (c.source == "caller") {
				t.Errorf("private = %v for a key from %s", got.RequiresPrivateVisibility, c.source)
			}
		})
	}
}

func TestNameSentAsStoredBeatsOneThatNormalizesToIt(t *testing.T) {
	for range 20 { // map order must not decide
		keys := OfficialAPICaller{APIKeys: json.RawMessage(`{"NYT API":"loose","nyt-api":"exact"}`)}.CallerAPIKeys()
		if keys["nyt-api"] != "exact" || keys["NYT API"] != "loose" {
			t.Fatalf("keys = %v", keys)
		}
	}
}

func TestPlanNamesWhereAStoredKeyCanBe(t *testing.T) {
	plan := PlanOfficialAPIKey("congress-gov", "https://api.congress.gov/v3/bill", OfficialAPICaller{})
	if want := []string{"api-data-gov", "congress-gov", "data_gov_api_key", "data-gov", "data.gov", "api.data.gov"}; !slices.Equal(plan.VaultNames, want) {
		t.Errorf("vault names = %q, want %q", plan.VaultNames, want)
	}
	if want := []string{"api-data-gov", "congress-gov"}; !slices.Equal(plan.ConnectorSlugs, want) {
		t.Errorf("connector slugs = %q, want %q", plan.ConnectorSlugs, want)
	}
	none := plan.WithoutStored
	if none.OK || none.Status != 422 || none.Outcome != "key_required" || none.EnvKeyName != "DATA_GOV_API_KEY" || !strings.Contains(none.Message, `payload.apiKeys["api-data-gov"]`) {
		t.Errorf("without a key = %+v", none)
	}
	if stored := plan.WithStored; !stored.OK || stored.Source != "vault" || !stored.RequiresPrivateVisibility || stored.Injection == nil {
		t.Errorf("with a stored key = %+v", stored)
	}
}

func TestPodcastIndexNeedsItsSecretToo(t *testing.T) {
	env := map[string]string{"PODCASTINDEX_API_KEY": "key"}
	plan := PlanOfficialAPIKey("podcast-index", "", OfficialAPICaller{Env: env})
	for _, answer := range []OfficialAPIKeyAnswer{plan.WithStored, plan.WithoutStored} {
		if answer.OK || answer.Error != "key_required" || answer.EnvKeyName != "PODCASTINDEX_API_SECRET" {
			t.Fatalf("answer = %+v", answer)
		}
	}
	plan = PlanOfficialAPIKey("podcast-index", "", OfficialAPICaller{Env: env, APIKeys: json.RawMessage(`{"podcastindex-api-secret":"s"}`)})
	if !plan.WithStored.OK || !plan.WithoutStored.OK {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestKeyInTheCredentialsOfAConnector(t *testing.T) {
	for _, c := range []struct {
		name, token string
		headers     map[string]string
		prefix      string
		want        string
	}{
		{"sign-in", "token", nil, "", "token"},
		{"known header first", "", map[string]string{"Authorization": "Bearer a", "X-Api-Key": "b"}, "", "b"},
		{"bearer is added again later", "", map[string]string{"Authorization": "bearer \t a"}, "Bearer ", "a"},
		{"bearer is part of the value", "", map[string]string{"Authorization": "Bearer a"}, "", "Bearer a"},
		{"a key that starts like it", "", map[string]string{"Authorization": "bearers"}, "Bearer ", "bearers"},
		{"only header", "", map[string]string{"X-Vendor": "a"}, "", "a"},
		{"unknown headers", "", map[string]string{"X-Vendor": "a", "X-Other": "b"}, "", ""},
		{"nothing", "", nil, "", ""},
	} {
		if got := OfficialAPIKeyFromConnector(c.token, c.headers, c.prefix); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEachAPIHostHasItsOwnSettingAndPlaceForTheKey(t *testing.T) {
	header := func(name, prefix string) OfficialAPIKeyInjection {
		return OfficialAPIKeyInjection{Kind: "header", Name: name, Prefix: prefix}
	}
	query := func(name string) OfficialAPIKeyInjection { return OfficialAPIKeyInjection{Kind: "query", Name: name} }
	for _, c := range []struct {
		adapter, url, setting string
		injection             OfficialAPIKeyInjection
	}{
		{"twitch-kick", "https://api.kick.com/public/v1/channels", "KICK_API_TOKEN", header("Authorization", "Bearer ")},
		{"carrier-tracking-official", "https://apis.usps.com/tracking/v3/tracking/9400111899223344556677", "USPS_ACCESS_TOKEN", header("Authorization", "Bearer ")},
		{"carrier-tracking-official", "https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784", "UPS_ACCESS_TOKEN", header("Authorization", "Bearer ")},
		{"carrier-tracking-official", "https://apis.fedex.com/track/v1/trackingnumbers", "FEDEX_ACCESS_TOKEN", header("Authorization", "Bearer ")},
		{"gsa-site-scanning", "", "DATA_GOV_API_KEY", header("X-Api-Key", "")},
		{"healthcare-gov-marketplace", "", "", query("apikey")},
		{"upcitemdb-barcodelookup", "https://api.barcodelookup.com/v3/products?barcode=012000161155", "BARCODELOOKUP_API_KEY", query("key")},
		{"setlist-lastfm", "https://ws.audioscrobbler.com/2.0/?method=artist.getinfo", "LASTFM_API_KEY", query("api_key")},
		{"market-quotes-pack", "https://www.alphavantage.co/query?function=GLOBAL_QUOTE", "ALPHAVANTAGE_API_KEY", query("apikey")},
		{"market-quotes-pack", "https://api.polygon.io/v2/aggs/ticker/AAPL/prev", "POLYGON_API_KEY", header("Authorization", "Bearer ")},
		{"market-quotes-pack", "https://api.massive.com/v2/aggs/ticker/AAPL/prev", "POLYGON_API_KEY", header("Authorization", "Bearer ")},
		{"market-quotes-pack", "https://api.tiingo.com/tiingo/daily/aapl/prices", "TIINGO_API_KEY", header("Authorization", "Token ")},
		{"substack-notes-beehiiv", "https://api.beehiiv.com/v2/publications/pub_1/posts", "BEEHIIV_API_KEY", header("Authorization", "Bearer ")},
		{"an-adapter-without-a-spec", "", "AN_ADAPTER_WITHOUT_A_SPEC_API_KEY", query("key")},
	} {
		answer := PlanOfficialAPIKey(c.adapter, c.url, OfficialAPICaller{}).WithStored
		if (c.setting != "" && answer.EnvKeyName != c.setting) || answer.Injection == nil || *answer.Injection != c.injection {
			t.Errorf("%s %s: %s %+v", c.adapter, c.url, answer.EnvKeyName, answer.Injection)
		}
	}
	for adapter, want := range map[string]string{
		"upcitemdb-barcodelookup": "UPCITEMDB_API_KEY", "setlist-lastfm": "SETLISTFM_API_KEY", "open-icecat": "ICECAT_API_TOKEN",
	} {
		if got := PlanOfficialAPIKey(adapter, "", OfficialAPICaller{}).WithStored.EnvKeyName; got != want {
			t.Errorf("%s: %s, want %s", adapter, got, want)
		}
	}
	if got := PlanOfficialAPIKey("va-lighthouse-facilities", "", OfficialAPICaller{}).WithStored.Injection.Name; got != "apikey" {
		t.Errorf("va-lighthouse-facilities: %s", got)
	}
	if got := PlanOfficialAPIKey("discogs", "", OfficialAPICaller{}).Prefix; got != "Discogs token=" {
		t.Errorf("discogs: %s", got)
	}
}

func TestSecretsAmongHeaders(t *testing.T) {
	got := ExtractSensitiveHeaderSecrets(map[string]string{"transId": "edgefetch-123", "Subscription-Key": " made-up ", "Client-ID": "client"})
	if !slices.Equal(got, []string{"client", "made-up"}) {
		t.Errorf("secrets = %q", got)
	}
}

func TestCompanionsOfAKey(t *testing.T) {
	caller := OfficialAPICaller{
		Headers: json.RawMessage(`{"X-Goog-FieldMask":"id,displayName","transId":"order-7"}`),
		Env:     map[string]string{"TWITCH_CLIENT_ID": "client", "PODCASTINDEX_API_SECRET": "secret"},
	}
	ask := func(provider, url string) OfficialAPICompanions {
		return ResolveOfficialAPICompanions(OfficialAPICompanionInput{Provider: provider, TargetURL: url, Caller: caller, RandomNonce: "abc", APIKey: "key", NowMs: 1_700_000_000_999})
	}
	if got := ask("google-places", "https://places.googleapis.com/v1/places/abc"); got.Headers["X-Goog-FieldMask"] != "id,displayName" || len(got.Secrets) != 0 {
		t.Errorf("google: %+v", got)
	}
	if got := ask("igdb", "https://api.igdb.com/v4/games"); got.Headers["Client-ID"] != "client" || !slices.Contains(got.Secrets, "client") {
		t.Errorf("igdb: %+v", got)
	}
	if got := ask("ups", "https://onlinetools.ups.com/api"); got.Headers["transId"] != "order-7" || got.Headers["transactionSrc"] != "edgefetch" {
		t.Errorf("ups: %+v", got)
	}
	if got := ask("podcast-index", "https://api.podcastindex.org/api"); got.SignText != "keysecret1700000000" || got.Headers["X-Auth-Key"] != "key" ||
		got.Headers["X-Auth-Date"] != "1700000000" || !slices.Equal(got.Secrets, []string{"secret"}) {
		t.Errorf("podcast index: %+v", got)
	}
}

func TestHintForAStoredKey(t *testing.T) {
	for key, want := range map[string]string{
		"abcd1234": "****", "short-15-chars!": "****", "long-enough-16ch": "...16ch", "a-long-enough-sample-key-9876": "...9876",
	} {
		if got := MakeAPIKeyHint(key); got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
}
