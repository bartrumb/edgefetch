package extract

import "testing"

func TestOfficialAPIHostEnvKeysIsolated(t *testing.T) {
	isolated := []struct {
		adapter  string
		url      string
		wrongEnv string
		rightEnv string
	}{
		{"twitch-kick", "https://api.kick.com/public/v1/channels", "TWITCH_API_TOKEN", "KICK_API_TOKEN"},
		{"twitch-kick", "https://api.twitch.tv/helix/streams", "KICK_API_TOKEN", "TWITCH_API_TOKEN"},
		{"state-legislatures", "https://v3.openstates.org/bills", "LEGISCAN_API_KEY", "OPENSTATES_API_KEY"},
		{"state-legislatures", "https://api.legiscan.com/?op=getBill", "OPENSTATES_API_KEY", "LEGISCAN_API_KEY"},
		{"upcitemdb-barcodelookup", "https://api.upcitemdb.com/prod/trial/lookup", "BARCODELOOKUP_API_KEY", "UPCITEMDB_API_KEY"},
		{"upcitemdb-barcodelookup", "https://api.barcodelookup.com/v3/products", "UPCITEMDB_API_KEY", "BARCODELOOKUP_API_KEY"},
		{"setlist-lastfm", "https://api.setlist.fm/rest/1.0/setlist/1", "LASTFM_API_KEY", "SETLISTFM_API_KEY"},
		{"setlist-lastfm", "https://ws.audioscrobbler.com/2.0/", "SETLISTFM_API_KEY", "LASTFM_API_KEY"},
		{"trailforks-mtb-project", "https://www.trailforks.com/api/1/trail", "MTBPROJECT_API_KEY", "TRAILFORKS_API_KEY"},
		{"trailforks-mtb-project", "https://www.mtbproject.com/data/get-trails", "TRAILFORKS_API_KEY", "MTBPROJECT_API_KEY"},
		{"usda-nass-fdc", "https://quickstats.nass.usda.gov/api/api_GET/", "USDA_FDC_API_KEY", "USDA_NASS_API_KEY"},
		{"usda-nass-fdc", "https://api.nal.usda.gov/fdc/v1/foods/search", "USDA_NASS_API_KEY", "USDA_FDC_API_KEY"},
		{"market-quotes-pack", "https://www.alphavantage.co/query", "POLYGON_API_KEY", "ALPHAVANTAGE_API_KEY"},
		{"market-quotes-pack", "https://api.polygon.io/v2/aggs/ticker/AAPL", "ALPHAVANTAGE_API_KEY", "POLYGON_API_KEY"},
		{"market-quotes-pack", "https://api.tiingo.com/tiingo/daily/aapl", "POLYGON_API_KEY", "TIINGO_API_KEY"},
	}

	for _, tc := range isolated {
		wrong := PlanOfficialAPIKey(tc.adapter, tc.url, OfficialAPICaller{
			Env: map[string]string{tc.wrongEnv: "wrong-key-value"},
		})
		if wrong.WithoutStored.APIKey != "" {
			t.Errorf("%s (%s) accepted wrong env key %s (got EnvKeyName=%q)", tc.adapter, tc.url, tc.wrongEnv, wrong.WithoutStored.EnvKeyName)
		}
		right := PlanOfficialAPIKey(tc.adapter, tc.url, OfficialAPICaller{
			Env: map[string]string{tc.rightEnv: "right-key-value"},
		})
		if right.WithoutStored.APIKey != "right-key-value" || right.WithoutStored.EnvKeyName != tc.rightEnv {
			t.Errorf("%s (%s) did not resolve own env key %s (got key=%q env=%q)", tc.adapter, tc.url, tc.rightEnv, right.WithoutStored.APIKey, right.WithoutStored.EnvKeyName)
		}
	}

	// Ensure no multi-host key-mode adapter exposes more than one distinct env var prefix on any single URL.
	for _, spec := range officialProviderSpecs {
		seen := make(map[string]bool)
		if spec.EnvKeyName != "" {
			seen[spec.EnvKeyName] = true
		}
		for _, a := range spec.Aliases {
			if isEnvName(a) {
				seen[a] = true
			}
		}
		// Spot-check that unrelated sibling keys are never mixed in the base spec.
		if seen["TWITCH_API_TOKEN"] && seen["KICK_API_TOKEN"] {
			t.Errorf("provider %q mixes TWITCH_API_TOKEN and KICK_API_TOKEN", spec.Provider)
		}
		if seen["OPENSTATES_API_KEY"] && seen["LEGISCAN_API_KEY"] {
			t.Errorf("provider %q mixes OPENSTATES_API_KEY and LEGISCAN_API_KEY", spec.Provider)
		}
		if seen["UPCITEMDB_API_KEY"] && seen["BARCODELOOKUP_API_KEY"] {
			t.Errorf("provider %q mixes UPCITEMDB_API_KEY and BARCODELOOKUP_API_KEY", spec.Provider)
		}
		if seen["SETLISTFM_API_KEY"] && seen["LASTFM_API_KEY"] {
			t.Errorf("provider %q mixes SETLISTFM_API_KEY and LASTFM_API_KEY", spec.Provider)
		}
		if seen["TRAILFORKS_API_KEY"] && seen["MTBPROJECT_API_KEY"] {
			t.Errorf("provider %q mixes TRAILFORKS_API_KEY and MTBPROJECT_API_KEY", spec.Provider)
		}
	}
}
