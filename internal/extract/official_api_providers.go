package extract

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// OfficialAPIKeyInjection describes how an official API key is injected into an origin-pinned request.
type OfficialAPIKeyInjection struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Prefix string `json:"prefix,omitempty"`
}

// OfficialAPIKeyProviderSpec describes the metadata, env var, vault slug, aliases, and auth injection for an official API provider.
type OfficialAPIKeyProviderSpec struct {
	Provider         string                   `json:"provider"`
	EnvKeyName       string                   `json:"envKeyName"`
	VaultProvider    string                   `json:"vaultProvider"`
	Aliases          []string                 `json:"aliases,omitempty"`
	FallbackDemoKey  string                   `json:"fallbackDemoKey,omitempty"`
	DefaultInjection *OfficialAPIKeyInjection `json:"defaultInjection,omitempty"`
}

var dataGovAdapterIDSet = map[string]bool{
	"congress-gov":            true,
	"regulations-gov":         true,
	"fec":                     true,
	"college-scorecard":       true,
	"nps":                     true,
	"smithsonian-open-access": true,
	"fcc-ecfs":                true,
	"gsa-site-scanning":       true,
}

var officialProviderSpecs = map[string]OfficialAPIKeyProviderSpec{
	"api-data-gov": {
		Provider:         "api-data-gov",
		EnvKeyName:       "DATA_GOV_API_KEY",
		VaultProvider:    "api-data-gov",
		Aliases:          []string{"data-gov", "data.gov", "api.data.gov", "DATA_GOV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-Api-Key"},
	},
	"courtlistener": {
		Provider:         "courtlistener",
		EnvKeyName:       "COURTLISTENER_API_KEY",
		VaultProvider:    "courtlistener",
		Aliases:          []string{"COURTLISTENER_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Token "},
	},
	"sam-gov": {
		Provider:         "sam-gov",
		EnvKeyName:       "SAM_GOV_API_KEY",
		VaultProvider:    "sam-gov",
		Aliases:          []string{"SAM_GOV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"fpds-sam-contract-awards": {
		Provider:         "sam-gov",
		EnvKeyName:       "SAM_GOV_API_KEY",
		VaultProvider:    "sam-gov",
		Aliases:          []string{"SAM_GOV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"senate-lda": {
		Provider:         "senate-lda",
		EnvKeyName:       "SENATE_LDA_API_KEY",
		VaultProvider:    "senate-lda",
		Aliases:          []string{"SENATE_LDA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Token "},
	},
	"state-legislatures": {
		Provider:         "state-legislatures",
		EnvKeyName:       "OPENSTATES_API_KEY",
		VaultProvider:    "state-legislatures",
		Aliases:          []string{"openstates", "OPENSTATES_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-API-KEY"},
	},
	"legiscan": {
		Provider:         "legiscan",
		EnvKeyName:       "LEGISCAN_API_KEY",
		VaultProvider:    "legiscan",
		Aliases:          []string{"LEGISCAN_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
	},
	"opencorporates": {
		Provider:         "opencorporates",
		EnvKeyName:       "OPENCORPORATES_API_KEY",
		VaultProvider:    "opencorporates",
		Aliases:          []string{"OPENCORPORATES_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_token"},
	},
	"fred": {
		Provider:         "fred",
		EnvKeyName:       "FRED_API_KEY",
		VaultProvider:    "fred",
		Aliases:          []string{"FRED_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"bls": {
		Provider:         "bls",
		EnvKeyName:       "BLS_API_KEY",
		VaultProvider:    "bls",
		Aliases:          []string{"BLS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "registrationkey"},
	},
	"bea": {
		Provider:         "bea",
		EnvKeyName:       "BEA_API_KEY",
		VaultProvider:    "bea",
		Aliases:          []string{"BEA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "UserID"},
	},
	"census": {
		Provider:         "census",
		EnvKeyName:       "CENSUS_API_KEY",
		VaultProvider:    "census",
		Aliases:          []string{"CENSUS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
	},
	"eia": {
		Provider:         "eia",
		EnvKeyName:       "EIA_API_KEY",
		VaultProvider:    "eia",
		Aliases:          []string{"EIA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"usda-nass-fdc": {
		Provider:         "usda-nass-fdc",
		EnvKeyName:       "USDA_NASS_API_KEY",
		VaultProvider:    "usda-nass-fdc",
		Aliases:          []string{"usda-nass", "USDA_NASS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"noaa-ncei-cdo": {
		Provider:         "noaa-ncei-cdo",
		EnvKeyName:       "NOAA_NCEI_TOKEN",
		VaultProvider:    "noaa-ncei-cdo",
		Aliases:          []string{"ncei", "ncei-cdo", "noaa-cdo", "NOAA_NCEI_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "token"},
	},
	"nasa-apis": {
		Provider:         "nasa-apis",
		EnvKeyName:       "NASA_API_KEY",
		VaultProvider:    "nasa-apis",
		Aliases:          []string{"nasa", "api.nasa.gov", "NASA_API_KEY"},
		FallbackDemoKey:  "DEMO_KEY",
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"airnow": {
		Provider:         "airnow",
		EnvKeyName:       "AIRNOW_API_KEY",
		VaultProvider:    "airnow",
		Aliases:          []string{"airnowapi", "airnow.gov", "airnowapi.org", "AIRNOW_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "API_KEY"},
	},
	"recreation-gov-ridb": {
		Provider:         "recreation-gov-ridb",
		EnvKeyName:       "RECREATION_GOV_API_KEY",
		VaultProvider:    "recreation-gov-ridb",
		Aliases:          []string{"ridb", "recreation-gov", "ridb.recreation.gov", "RECREATION_GOV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "apikey"},
	},
	"fmcsa-safer": {
		Provider:         "fmcsa-safer",
		EnvKeyName:       "FMCSA_WEB_KEY",
		VaultProvider:    "fmcsa-safer",
		Aliases:          []string{"fmcsa", "qcmobile", "safer", "FMCSA_WEB_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "webKey"},
	},
	"transitland-gtfs": {
		Provider:         "transitland-gtfs",
		EnvKeyName:       "TRANSITLAND_API_KEY",
		VaultProvider:    "transitland-gtfs",
		Aliases:          []string{"transitland", "TRANSITLAND_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "apikey"},
	},
	"uspto-patentsview": {
		Provider:         "uspto-patentsview",
		EnvKeyName:       "USPTO_API_KEY",
		VaultProvider:    "uspto-patentsview",
		Aliases:          []string{"patentsview", "PATENTSVIEW_API_KEY", "uspto-odp", "USPTO_ODP_API_KEY", "USPTO_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-Api-Key"},
	},
	"uspto-tsdr": {
		Provider:         "uspto-tsdr",
		EnvKeyName:       "USPTO_API_KEY",
		VaultProvider:    "uspto-tsdr",
		Aliases:          []string{"tsdr", "USPTO_TSDR_API_KEY", "USPTO_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "USPTO-API-KEY"},
	},
	"national-archives": {
		Provider:         "national-archives",
		EnvKeyName:       "NARA_API_KEY",
		VaultProvider:    "national-archives",
		Aliases:          []string{"nara", "NARA_CATALOG_API_KEY", "NARA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-Api-Key"},
	},
	"dpla": {
		Provider:         "dpla",
		EnvKeyName:       "DPLA_API_KEY",
		VaultProvider:    "dpla",
		Aliases:          []string{"DPLA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"bestbuy": {
		Provider:         "bestbuy",
		EnvKeyName:       "BESTBUY_API_KEY",
		VaultProvider:    "bestbuy",
		Aliases:          []string{"BESTBUY_API_KEY", "api.bestbuy.com"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "apiKey"},
	},
	"walmart": {
		Provider:         "walmart",
		EnvKeyName:       "WALMART_API_KEY",
		VaultProvider:    "walmart",
		Aliases:          []string{"WALMART_API_KEY", "walmart-io", "developer.api.walmart.com"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "WM_SEC.KEY_VERSION"},
	},
	"ebay": {
		Provider:         "ebay",
		EnvKeyName:       "EBAY_API_KEY",
		VaultProvider:    "ebay",
		Aliases:          []string{"EBAY_API_KEY", "api.ebay.com"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"etsy": {
		Provider:         "etsy",
		EnvKeyName:       "ETSY_API_KEY",
		VaultProvider:    "etsy",
		Aliases:          []string{"ETSY_API_KEY", "openapi.etsy.com"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "x-api-key"},
	},
	"kroger": {
		Provider:         "kroger",
		EnvKeyName:       "KROGER_API_KEY",
		VaultProvider:    "kroger",
		Aliases:          []string{"KROGER_API_KEY", "api.kroger.com"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"nyt-api": {
		Provider:         "nyt-api",
		EnvKeyName:       "NYT_API_KEY",
		VaultProvider:    "nyt-api",
		Aliases:          []string{"NYT_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api-key"},
	},
	"twitch-kick": {
		Provider:         "twitch-kick",
		EnvKeyName:       "TWITCH_API_TOKEN",
		VaultProvider:    "twitch-kick",
		Aliases:          []string{"twitch", "TWITCH_API_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"usajobs": {
		Provider:         "usajobs",
		EnvKeyName:       "USAJOBS_API_KEY",
		VaultProvider:    "usajobs",
		Aliases:          []string{"USAJOBS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization-Key"},
	},
	"libraries-io": {
		Provider:         "libraries-io",
		EnvKeyName:       "LIBRARIES_IO_API_KEY",
		VaultProvider:    "libraries-io",
		Aliases:          []string{"LIBRARIES_IO_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"kaggle": {
		Provider:         "kaggle",
		EnvKeyName:       "KAGGLE_API_KEY",
		VaultProvider:    "kaggle",
		Aliases:          []string{"KAGGLE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"yelp-fusion": {
		Provider:         "yelp-fusion",
		EnvKeyName:       "YELP_API_KEY",
		VaultProvider:    "yelp-fusion",
		Aliases:          []string{"yelp", "YELP_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"google-places": {
		Provider:         "google-places",
		EnvKeyName:       "GOOGLE_PLACES_API_KEY",
		VaultProvider:    "google-places",
		Aliases:          []string{"GOOGLE_PLACES_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-Goog-Api-Key"},
	},
	"foursquare-places": {
		Provider:         "foursquare-places",
		EnvKeyName:       "FOURSQUARE_API_KEY",
		VaultProvider:    "foursquare-places",
		Aliases:          []string{"FOURSQUARE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization"},
	},
	"eventbrite": {
		Provider:         "eventbrite",
		EnvKeyName:       "EVENTBRITE_API_KEY",
		VaultProvider:    "eventbrite",
		Aliases:          []string{"EVENTBRITE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"ticketmaster-discovery": {
		Provider:         "ticketmaster-discovery",
		EnvKeyName:       "TICKETMASTER_API_KEY",
		VaultProvider:    "ticketmaster-discovery",
		Aliases:          []string{"TICKETMASTER_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "apikey"},
	},
	"hud-fhfa": {
		Provider:         "hud-fhfa",
		EnvKeyName:       "HUD_API_KEY",
		VaultProvider:    "hud-fhfa",
		Aliases:          []string{"HUD_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"trailforks-mtb-project": {
		Provider:         "trailforks-mtb-project",
		EnvKeyName:       "TRAILFORKS_API_KEY",
		VaultProvider:    "trailforks-mtb-project",
		Aliases:          []string{"trailforks", "TRAILFORKS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
	},
	"strava-segments": {
		Provider:         "strava-segments",
		EnvKeyName:       "STRAVA_ACCESS_TOKEN",
		VaultProvider:    "strava",
		Aliases:          []string{"strava", "STRAVA_ACCESS_TOKEN", "STRAVA_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"trade-gov-csl": {
		Provider:         "trade-gov-csl",
		EnvKeyName:       "TRADE_GOV_CSL_API_KEY",
		VaultProvider:    "trade-gov-csl",
		Aliases:          []string{"TRADE_GOV_CSL_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "subscription-key"},
	},
	"dol-enforcement": {
		Provider:         "dol-enforcement",
		EnvKeyName:       "DOL_API_KEY",
		VaultProvider:    "dol-enforcement",
		Aliases:          []string{"DOL_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-API-KEY"},
	},
	"va-lighthouse-facilities": {
		Provider:         "va-lighthouse-facilities",
		EnvKeyName:       "VA_LIGHTHOUSE_API_KEY",
		VaultProvider:    "va-lighthouse-facilities",
		Aliases:          []string{"va-lighthouse", "va-facilities", "VA_LIGHTHOUSE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "apikey"},
	},
	"healthcare-gov-marketplace": {
		Provider:         "healthcare-gov-marketplace",
		EnvKeyName:       "HEALTHCARE_GOV_API_KEY",
		VaultProvider:    "healthcare-gov-marketplace",
		Aliases:          []string{"healthcare-gov", "cms-marketplace", "HEALTHCARE_GOV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "apikey"},
	},
	"usps-addresses": {
		Provider:         "usps-addresses",
		EnvKeyName:       "USPS_ACCESS_TOKEN",
		VaultProvider:    "usps-addresses",
		Aliases:          []string{"usps", "USPS_ACCESS_TOKEN", "USPS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"carrier-tracking-official": {
		Provider:         "carrier-tracking-official",
		EnvKeyName:       "USPS_ACCESS_TOKEN",
		VaultProvider:    "usps-addresses",
		Aliases:          []string{"usps", "usps-addresses", "USPS_ACCESS_TOKEN", "USPS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"core-ac": {
		Provider:         "core-ac",
		EnvKeyName:       "CORE_AC_API_KEY",
		VaultProvider:    "core-ac",
		Aliases:          []string{"CORE_AC_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"nasa-ads": {
		Provider:         "nasa-ads",
		EnvKeyName:       "NASA_ADS_API_KEY",
		VaultProvider:    "nasa-ads",
		Aliases:          []string{"adsabs", "NASA_ADS_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"semantic-scholar": {
		Provider:         "semantic-scholar",
		EnvKeyName:       "SEMANTIC_SCHOLAR_API_KEY",
		VaultProvider:    "semantic-scholar",
		Aliases:          []string{"s2", "SEMANTIC_SCHOLAR_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "x-api-key"},
	},
	"gs1-us-datahub": {
		Provider:         "gs1-us-datahub",
		EnvKeyName:       "GS1_US_API_KEY",
		VaultProvider:    "gs1-us-datahub",
		Aliases:          []string{"gs1-us", "GS1_US_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"open-icecat": {
		Provider:         "open-icecat",
		EnvKeyName:       "ICECAT_API_TOKEN",
		VaultProvider:    "open-icecat",
		Aliases:          []string{"icecat", "ICECAT_API_TOKEN", "ICECAT_APP_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "app_key"},
	},
	"upcitemdb-barcodelookup": {
		Provider:         "upcitemdb-barcodelookup",
		EnvKeyName:       "UPCITEMDB_API_KEY",
		VaultProvider:    "upcitemdb-barcodelookup",
		Aliases:          []string{"upcitemdb", "UPCITEMDB_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "user_key"},
	},
	"tmdb": {
		Provider:         "tmdb",
		EnvKeyName:       "TMDB_API_KEY",
		VaultProvider:    "tmdb",
		Aliases:          []string{"TMDB_API_KEY", "TMDB_READ_ACCESS_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"discogs": {
		Provider:         "discogs",
		EnvKeyName:       "DISCOGS_API_TOKEN",
		VaultProvider:    "discogs",
		Aliases:          []string{"DISCOGS_API_TOKEN", "DISCOGS_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Discogs token="},
	},
	"podcast-index": {
		Provider:         "podcast-index",
		EnvKeyName:       "PODCASTINDEX_API_KEY",
		VaultProvider:    "podcast-index",
		Aliases:          []string{"podcastindex", "PODCASTINDEX_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "X-Auth-Key"},
	},
	"spotify-web-api": {
		Provider:         "spotify-web-api",
		EnvKeyName:       "SPOTIFY_ACCESS_TOKEN",
		VaultProvider:    "spotify-web-api",
		Aliases:          []string{"spotify", "SPOTIFY_ACCESS_TOKEN", "SPOTIFY_API_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"setlist-lastfm": {
		Provider:         "setlist-lastfm",
		EnvKeyName:       "SETLISTFM_API_KEY",
		VaultProvider:    "setlist-lastfm",
		Aliases:          []string{"setlistfm", "setlist.fm", "SETLISTFM_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "x-api-key"},
	},
	"igdb": {
		Provider:         "igdb",
		EnvKeyName:       "TWITCH_API_TOKEN",
		VaultProvider:    "igdb",
		Aliases:          []string{"TWITCH_API_TOKEN", "IGDB_API_TOKEN", "twitch"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"nasdaq-data-link": {
		Provider:         "nasdaq-data-link",
		EnvKeyName:       "NASDAQ_DATA_LINK_API_KEY",
		VaultProvider:    "nasdaq-data-link",
		Aliases:          []string{"quandl", "NASDAQ_DATA_LINK_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"market-quotes-pack": {
		Provider:         "market-quotes-pack",
		EnvKeyName:       "ALPHAVANTAGE_API_KEY",
		VaultProvider:    "market-quotes-pack",
		Aliases:          []string{"alphavantage", "ALPHAVANTAGE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "apikey"},
	},
	"ffiec-cdr": {
		Provider:         "ffiec-cdr",
		EnvKeyName:       "FFIEC_CDR_API_TOKEN",
		VaultProvider:    "ffiec-cdr",
		Aliases:          []string{"FFIEC_CDR_API_TOKEN", "FFIEC_CDR_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"youtube-data-api": {
		Provider:         "youtube-data-api",
		EnvKeyName:       "YOUTUBE_DATA_API_KEY",
		VaultProvider:    "youtube-data-api",
		Aliases:          []string{"youtube", "YOUTUBE_DATA_API_KEY", "YOUTUBE_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
	},
	"threads-api": {
		Provider:         "threads-api",
		EnvKeyName:       "THREADS_ACCESS_TOKEN",
		VaultProvider:    "threads-api",
		Aliases:          []string{"threads", "THREADS_ACCESS_TOKEN", "THREADS_API_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"tumblr": {
		Provider:         "tumblr",
		EnvKeyName:       "TUMBLR_API_KEY",
		VaultProvider:    "tumblr",
		Aliases:          []string{"TUMBLR_API_KEY", "TUMBLR_CONSUMER_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
	},
	"farcaster-hub": {
		Provider:         "farcaster-hub",
		EnvKeyName:       "NEYNAR_API_KEY",
		VaultProvider:    "farcaster-hub",
		Aliases:          []string{"neynar", "NEYNAR_API_KEY", "FARCASTER_HUB_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "x-api-key"},
	},
	"product-hunt": {
		Provider:         "product-hunt",
		EnvKeyName:       "PRODUCTHUNT_API_TOKEN",
		VaultProvider:    "product-hunt",
		Aliases:          []string{"producthunt", "PRODUCTHUNT_API_TOKEN", "PRODUCT_HUNT_API_TOKEN"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
	"substack-notes-beehiiv": {
		Provider:         "substack-notes-beehiiv",
		EnvKeyName:       "BEEHIIV_API_KEY",
		VaultProvider:    "substack-notes-beehiiv",
		Aliases:          []string{"beehiiv", "BEEHIIV_API_KEY"},
		DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
	},
}

// NormalizeAPIKeyUserID normalizes a Hub API-key vault user identifier.
func NormalizeAPIKeyUserID(rawUserID string) string {
	trimmed := strings.TrimSpace(rawUserID)
	if trimmed == "" {
		return "owner"
	}
	var sb strings.Builder
	sb.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('_')
		}
	}
	cleaned := sb.String()
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	if cleaned == "" {
		return "owner"
	}
	return cleaned
}

// NormalizeProviderID normalizes a provider or adapter slug for API key lookup.
func NormalizeProviderID(rawProvider string) string {
	trimmed := strings.ToLower(strings.TrimSpace(rawProvider))
	var sb strings.Builder
	sb.Grow(len(trimmed))
	prevDash := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			sb.WriteByte(c)
			prevDash = false
		} else if !prevDash {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	cleaned := strings.Trim(sb.String(), "-")
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
}

func envKeyNameFromNormProvider(norm string) string {
	upper := strings.ToUpper(norm)
	var sb strings.Builder
	sb.Grow(len(upper) + 8)
	prevUnderscore := false
	for i := 0; i < len(upper); i++ {
		c := upper[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			sb.WriteByte(c)
			prevUnderscore = false
		} else if !prevUnderscore {
			sb.WriteByte('_')
			prevUnderscore = true
		}
	}
	return sb.String() + "_API_KEY"
}

func cloneProviderSpec(spec OfficialAPIKeyProviderSpec) OfficialAPIKeyProviderSpec {
	out := spec
	if len(spec.Aliases) > 0 {
		out.Aliases = append([]string(nil), spec.Aliases...)
	}
	if spec.DefaultInjection != nil {
		inj := *spec.DefaultInjection
		out.DefaultInjection = &inj
	}
	return out
}

// ResolveOfficialAPIProviderSpec returns the canonical OfficialAPIKeyProviderSpec for a provider or adapter slug.
func ResolveOfficialAPIProviderSpec(providerOrAdapter string) OfficialAPIKeyProviderSpec {
	norm := NormalizeProviderID(providerOrAdapter)
	if dataGovAdapterIDSet[norm] || norm == "api-data-gov" || norm == "data-gov" || norm == "api_data_gov" {
		return cloneProviderSpec(officialProviderSpecs["api-data-gov"])
	}
	if direct, ok := officialProviderSpecs[norm]; ok {
		return cloneProviderSpec(direct)
	}
	envKeyName := envKeyNameFromNormProvider(norm)
	return OfficialAPIKeyProviderSpec{
		Provider:      norm,
		EnvKeyName:    envKeyName,
		VaultProvider: norm,
		Aliases:       []string{envKeyName},
	}
}

// ResolveOfficialAPIProviderSpecForURL refines ResolveOfficialAPIProviderSpec for multi-host providers based on targetURL's host.
func ResolveOfficialAPIProviderSpecForURL(providerOrAdapter, targetURL string) OfficialAPIKeyProviderSpec {
	base := ResolveOfficialAPIProviderSpec(providerOrAdapter)
	if strings.TrimSpace(targetURL) == "" {
		return base
	}
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || u.Hostname() == "" {
		return base
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if base.Provider == "state-legislatures" && (host == "api.legiscan.com" || strings.HasSuffix(host, ".legiscan.com")) {
		return cloneProviderSpec(officialProviderSpecs["legiscan"])
	}
	if base.Provider == "usda-nass-fdc" {
		if host == "quickstats.nass.usda.gov" {
			out := base
			out.EnvKeyName = "USDA_NASS_API_KEY"
			out.Aliases = []string{"usda-nass", "USDA_NASS_API_KEY"}
			out.DefaultInjection = &OfficialAPIKeyInjection{Kind: "query", Name: "key"}
			return out
		}
		if host == "api.nal.usda.gov" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "usda-fdc",
				EnvKeyName:       "USDA_FDC_API_KEY",
				VaultProvider:    "usda-fdc",
				Aliases:          []string{"usda-fdc", "USDA_FDC_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
			}
		}
	}
	if base.Provider == "twitch-kick" && (host == "kick.com" || host == "api.kick.com" || strings.HasSuffix(host, ".kick.com")) {
		return OfficialAPIKeyProviderSpec{
			Provider:         "kick",
			EnvKeyName:       "KICK_API_TOKEN",
			VaultProvider:    "kick",
			Aliases:          []string{"kick", "KICK_API_TOKEN"},
			DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
		}
	}
	return resolveProviderSpecForHost(base, host)
}

func resolveProviderSpecForHost(base OfficialAPIKeyProviderSpec, host string) OfficialAPIKeyProviderSpec {
	if base.Provider == "carrier-tracking-official" {
		if host == "apis.usps.com" || host == "apis-tem.usps.com" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "usps-addresses",
				EnvKeyName:       "USPS_ACCESS_TOKEN",
				VaultProvider:    "usps-addresses",
				Aliases:          []string{"usps", "usps-addresses", "USPS_ACCESS_TOKEN", "USPS_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
			}
		}
		if host == "onlinetools.ups.com" || host == "wwwcie.ups.com" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "ups",
				EnvKeyName:       "UPS_ACCESS_TOKEN",
				VaultProvider:    "ups",
				Aliases:          []string{"ups", "UPS_ACCESS_TOKEN", "UPS_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
			}
		}
		if host == "apis.fedex.com" || host == "apis-sandbox.fedex.com" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "fedex",
				EnvKeyName:       "FEDEX_ACCESS_TOKEN",
				VaultProvider:    "fedex",
				Aliases:          []string{"fedex", "FEDEX_ACCESS_TOKEN", "FEDEX_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
			}
		}
	}
	if base.Provider == "trailforks-mtb-project" && (host == "mtbproject.com" || strings.HasSuffix(host, ".mtbproject.com")) {
		return OfficialAPIKeyProviderSpec{
			Provider:         "mtb-project",
			EnvKeyName:       "MTBPROJECT_API_KEY",
			VaultProvider:    "mtb-project",
			Aliases:          []string{"mtbproject", "mtb-project", "MTBPROJECT_API_KEY"},
			DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
		}
	}
	if base.Provider == "upcitemdb-barcodelookup" && (host == "barcodelookup.com" || host == "api.barcodelookup.com" || strings.HasSuffix(host, ".barcodelookup.com")) {
		return OfficialAPIKeyProviderSpec{
			Provider:         "barcodelookup",
			EnvKeyName:       "BARCODELOOKUP_API_KEY",
			VaultProvider:    "barcodelookup",
			Aliases:          []string{"barcodelookup", "BARCODELOOKUP_API_KEY"},
			DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "key"},
		}
	}
	if base.Provider == "setlist-lastfm" && (host == "last.fm" || strings.HasSuffix(host, ".last.fm") || host == "ws.audioscrobbler.com" || strings.HasSuffix(host, ".audioscrobbler.com")) {
		return OfficialAPIKeyProviderSpec{
			Provider:         "lastfm",
			EnvKeyName:       "LASTFM_API_KEY",
			VaultProvider:    "lastfm",
			Aliases:          []string{"lastfm", "last.fm", "LASTFM_API_KEY"},
			DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
		}
	}
	if base.Provider == "market-quotes-pack" {
		if host == "www.alphavantage.co" || host == "alphavantage.co" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "alphavantage",
				EnvKeyName:       "ALPHAVANTAGE_API_KEY",
				VaultProvider:    "alphavantage",
				Aliases:          []string{"alphavantage", "ALPHAVANTAGE_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "query", Name: "apikey"},
			}
		}
		if host == "api.polygon.io" || host == "api.massive.com" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "polygon",
				EnvKeyName:       "POLYGON_API_KEY",
				VaultProvider:    "polygon",
				Aliases:          []string{"polygon", "massive", "POLYGON_API_KEY", "MASSIVE_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
			}
		}
		if host == "api.tiingo.com" {
			return OfficialAPIKeyProviderSpec{
				Provider:         "tiingo",
				EnvKeyName:       "TIINGO_API_KEY",
				VaultProvider:    "tiingo",
				Aliases:          []string{"tiingo", "TIINGO_API_KEY"},
				DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Token "},
			}
		}
	}
	if base.Provider == "substack-notes-beehiiv" && host == "api.beehiiv.com" {
		return OfficialAPIKeyProviderSpec{
			Provider:         "beehiiv",
			EnvKeyName:       "BEEHIIV_API_KEY",
			VaultProvider:    "beehiiv",
			Aliases:          []string{"beehiiv", "BEEHIIV_API_KEY"},
			DefaultInjection: &OfficialAPIKeyInjection{Kind: "header", Name: "Authorization", Prefix: "Bearer "},
		}
	}
	return base
}

// CleanAPIKey trims a key. It returns "" for one that is empty, too long or more than one line.
func CleanAPIKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf16CodeUnitLen(trimmed) > 2048 {
		return ""
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return ""
	}
	return trimmed
}

func isValidFieldMask(s string) bool {
	if s == "" || len(s) > 512 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == ',' || c == '*' {
			continue
		}
		return false
	}
	return true
}

func isValidUPSTransHeader(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == ':' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// OfficialAPICompanionInput is what decides which headers go with a key.
type OfficialAPICompanionInput struct {
	Provider    string            `json:"provider"`
	TargetURL   string            `json:"targetUrl"`
	Caller      OfficialAPICaller `json:"caller"`
	BaseHeaders map[string]string `json:"baseHeaders"`
	RandomNonce string            `json:"randomNonce"`
	APIKey      string            `json:"apiKey"`
	NowMs       int64             `json:"nowMs"`
}

// OfficialAPICompanions are the headers that an API wants next to its key, and every secret among them.
type OfficialAPICompanions struct {
	Headers map[string]string `json:"headers"`
	Secrets []string          `json:"secrets"`
	// SignText is set for an API that wants each request signed: the SHA-1 of this text, in hex, is the Authorization
	// header. The hub does the hashing.
	SignText string `json:"signText,omitempty"`
}

// ResolveOfficialAPICompanions returns the headers that go with the key of a provider, and the secrets that must not
// show up in a reply or a trace.
func ResolveOfficialAPICompanions(in OfficialAPICompanionInput) OfficialAPICompanions {
	callerKeys := in.Caller.CallerAPIKeys()
	out := OfficialAPICompanions{Headers: companionHeaders(in, callerKeys)}
	out.Secrets = ExtractSensitiveHeaderSecrets(out.Headers)
	provider := NormalizeProviderID(in.Provider)
	if provider == "podcast-index" || provider == "podcastindex" {
		if secret := podcastIndexSecret(callerKeys, in.Caller.Env); secret != "" {
			date := strconv.FormatInt(in.NowMs/1000, 10)
			out.Headers["X-Auth-Key"], out.Headers["X-Auth-Date"] = in.APIKey, date
			out.SignText = in.APIKey + secret + date
			out.Secrets = append(out.Secrets, secret)
		}
	}
	if provider == "igdb" || provider == "twitch-kick" || provider == "twitch" {
		if clientID := lookupCallerOrEnvSecret(callerKeys, in.Caller.Env, igdbClientIDNames, "TWITCH_CLIENT_ID"); clientID != "" {
			out.Secrets = append(out.Secrets, clientID)
		}
	}
	return out
}

var igdbClientIDNames = []string{"twitch-client-id", "TWITCH_CLIENT_ID", "igdb-client-id", "IGDB_CLIENT_ID"}

func podcastIndexSecret(callerKeys, env map[string]string) string {
	const name = "PODCASTINDEX_API_SECRET"
	return lookupCallerOrEnvSecret(callerKeys, env, []string{"podcastindex-api-secret", name, "podcast-index-secret"}, name)
}

func lookupCallerOrEnvSecret(callerMap, env map[string]string, callerKeys []string, envKey string) string {
	for _, ck := range callerKeys {
		if v := CleanAPIKey(callerMap[ck]); v != "" {
			return v
		}
	}
	if envKey != "" {
		if v := CleanAPIKey(env[envKey]); v != "" {
			return v
		}
	}
	return ""
}

// companionHeaders adds what one host wants to the headers a request already has: the Client-Id of Twitch, the field mask
// of Google Places, the transaction IDs of UPS.
func companionHeaders(in OfficialAPICompanionInput, callerKeys map[string]string) map[string]string {
	callerHeaders := textEntries(in.Caller.Headers)
	out := make(map[string]string, len(in.BaseHeaders)+2)
	for k, v := range in.BaseHeaders {
		out[k] = v
	}
	host := ""
	if strings.TrimSpace(in.TargetURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(in.TargetURL)); err == nil {
			host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
		}
	}
	normProvider := NormalizeProviderID(in.Provider)
	if (normProvider == "twitch-kick" || normProvider == "twitch") && host == "api.twitch.tv" {
		if clientID := lookupCallerOrEnvSecret(callerKeys, in.Caller.Env, igdbClientIDNames[:2], "TWITCH_CLIENT_ID"); clientID != "" {
			out["Client-Id"] = clientID
		}
	}
	if normProvider == "igdb" && host == "api.igdb.com" {
		if clientID := lookupCallerOrEnvSecret(callerKeys, in.Caller.Env, igdbClientIDNames, "TWITCH_CLIENT_ID"); clientID != "" {
			out["Client-ID"] = clientID
		}
	}
	if normProvider == "google-places" && host == "places.googleapis.com" {
		for hk, hv := range callerHeaders {
			if strings.ToLower(strings.TrimSpace(hk)) == "x-goog-fieldmask" {
				cleanMask := strings.TrimSpace(hv)
				if isValidFieldMask(cleanMask) {
					out["X-Goog-FieldMask"] = cleanMask
				}
				break
			}
		}
	}
	if (normProvider == "carrier-tracking-official" || normProvider == "ups") && (host == "onlinetools.ups.com" || host == "wwwcie.ups.com") {
		for hk, hv := range callerHeaders {
			lk := strings.ToLower(strings.TrimSpace(hk))
			cleanVal := strings.TrimSpace(hv)
			if !isValidUPSTransHeader(cleanVal) {
				continue
			}
			if lk == "transid" {
				out["transId"] = cleanVal
			} else if lk == "transactionsrc" {
				out["transactionSrc"] = cleanVal
			}
		}
		if out["transId"] == "" {
			nonce := strings.TrimSpace(in.RandomNonce)
			if len(nonce) > 12 {
				nonce = nonce[:12]
			}
			if nonce == "" {
				nonce = "000000000000"
			}
			out["transId"] = "edgefetch-" + nonce
		}
		if out["transactionSrc"] == "" {
			out["transactionSrc"] = "edgefetch"
		}
	}
	return out
}

// ExtractSensitiveHeaderSecrets returns non-empty values of sensitive companion headers that must be scrubbed from responses/spans.
func ExtractSensitiveHeaderSecrets(extraHeaders map[string]string) []string {
	if len(extraHeaders) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(extraHeaders))
	for k := range extraHeaders {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(extraHeaders))
	for _, k := range keys {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "client-id", "authorization", "x-api-key", "x-auth-key", "user_key", "apikey", "subscription-key", "ocp-apim-subscription-key":
			if trimmed := strings.TrimSpace(extraHeaders[k]); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

// OfficialAPIOutboundInput describes parameters for constructing an authenticated outbound official API URL & header map.
type OfficialAPIOutboundInput struct {
	URL          string                  `json:"url"`
	PinnedOrigin string                  `json:"pinnedOrigin"`
	APIKey       string                  `json:"apiKey"`
	Injection    OfficialAPIKeyInjection `json:"injection"`
	Method       string                  `json:"method,omitempty"`
	ContentType  string                  `json:"contentType,omitempty"`
	Accept       string                  `json:"accept,omitempty"`
	UserAgent    string                  `json:"userAgent,omitempty"`
	ExtraHeaders map[string]string       `json:"extraHeaders,omitempty"`
}

// OfficialAPIOutboundOutput returns the origin-pinned outbound URL and sanitized request headers.
type OfficialAPIOutboundOutput struct {
	OK          bool              `json:"ok"`
	OutboundURL string            `json:"outboundUrl,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// BuildOfficialAPIOutboundRequest builds the outbound URL (with query-key injection when configured) and headers while enforcing origin pinning.
func BuildOfficialAPIOutboundRequest(in OfficialAPIOutboundInput) OfficialAPIOutboundOutput {
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return OfficialAPIOutboundOutput{OK: false}
	}
	headers := map[string]string{
		"user-agent": in.UserAgent,
		"accept":     "application/json",
	}
	if strings.TrimSpace(in.Accept) != "" {
		headers["accept"] = in.Accept
	}
	for k, v := range in.ExtraHeaders {
		cleanK := strings.TrimSpace(k)
		lowerK := strings.ToLower(cleanK)
		if lowerK == "" || lowerK == "cookie" || lowerK == "cookie2" || lowerK == "set-cookie" || strings.ContainsAny(v, "\r\n\x00") {
			continue
		}
		// Remove case-insensitive duplicate keys before setting caller casing
		for ek := range headers {
			if ek != cleanK && strings.EqualFold(ek, cleanK) {
				delete(headers, ek)
			}
		}
		headers[cleanK] = strings.TrimSpace(v)
	}
	if in.Injection.Kind == "query" {
		q := u.Query()
		q.Set(in.Injection.Name, in.APIKey)
		u.RawQuery = q.Encode()
	} else if in.Injection.Name != "" {
		injName := strings.TrimSpace(in.Injection.Name)
		for ek := range headers {
			if ek != injName && strings.EqualFold(ek, injName) {
				delete(headers, ek)
			}
		}
		headers[injName] = in.Injection.Prefix + in.APIKey
	}
	if in.Method == "POST" || in.Method == "PUT" {
		ct := in.ContentType
		if strings.TrimSpace(ct) == "" {
			ct = "application/json"
		}
		for ek := range headers {
			if ek != "content-type" && strings.EqualFold(ek, "content-type") {
				delete(headers, ek)
			}
		}
		headers["content-type"] = ct
	}
	actualOrigin := strings.ToLower(u.Scheme + "://" + u.Host)
	if in.PinnedOrigin != "" && actualOrigin != strings.ToLower(strings.TrimSpace(in.PinnedOrigin)) {
		return OfficialAPIOutboundOutput{OK: false}
	}
	return OfficialAPIOutboundOutput{
		OK:          true,
		OutboundURL: u.String(),
		Headers:     headers,
	}
}

func utf16CodeUnitLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func lastUTF16CodeUnits(s string, want int) string {
	if want <= 0 || s == "" {
		return ""
	}
	units := 0
	idx := len(s)
	for idx > 0 && units < want {
		r, width := utf8.DecodeLastRuneInString(s[:idx])
		uLen := 1
		if r > 0xFFFF {
			uLen = 2
		}
		units += uLen
		idx -= width
	}
	return s[idx:]
}

// MakeAPIKeyHint returns a non-secret display hint (`****` when < 16 UTF-16 code units; `...<last4>` otherwise).
func MakeAPIKeyHint(apiKey string) string {
	if utf16CodeUnitLen(apiKey) < 16 {
		return "****"
	}
	return "..." + lastUTF16CodeUnits(apiKey, 4)
}

// IsSameAPIEndpointOriginAndPath reports whether fetchURL and normalizedURL share the same origin and decoded pathname.
func IsSameAPIEndpointOriginAndPath(fetchURL, normalizedURL string) bool {
	if fetchURL == normalizedURL {
		return true
	}
	fParsed, err1 := url.Parse(fetchURL)
	nParsed, err2 := url.Parse(normalizedURL)
	if err1 != nil || err2 != nil || fParsed.Scheme == "" || nParsed.Scheme == "" || fParsed.Host == "" || nParsed.Host == "" {
		return fetchURL == normalizedURL
	}
	fOrigin := strings.ToLower(fParsed.Scheme) + "://" + canonicalOriginHostPort(fParsed)
	nOrigin := strings.ToLower(nParsed.Scheme) + "://" + canonicalOriginHostPort(nParsed)
	if fOrigin != nOrigin {
		return false
	}
	return decodePathnameForCompare(fParsed) == decodePathnameForCompare(nParsed)
}

func canonicalOriginHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	scheme := strings.ToLower(u.Scheme)
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return host + ":" + port
	}
	return host
}

func decodePathnameForCompare(u *url.URL) string {
	rawPath := u.EscapedPath()
	if rawPath == "" {
		rawPath = u.Path
	}
	if rawPath == "" {
		rawPath = "/"
	}
	if dec, err := url.PathUnescape(rawPath); err == nil {
		return dec
	}
	return rawPath
}

func encodeURIComponentJS(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') ||
			b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0F])
		}
	}
	return sb.String()
}

// encodeURLSearchParamsJSGo implements WHATWG application/x-www-form-urlencoded byte serialization
// matching JavaScript `new URLSearchParams([['k', s]]).toString().slice(2)` (`*` unescaped, `~` -> `%7E`, `' '` -> `+`).
func encodeURLSearchParamsJS(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == ' ' {
			sb.WriteByte('+')
		} else if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') ||
			b == '*' || b == '-' || b == '.' || b == '_' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0F])
		}
	}
	return sb.String()
}

func isHexByteProvider(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'F') || (b >= 'a' && b <= 'f')
}

func hasHexLettersInPercentEscapes(v string) bool {
	for i := 0; i+2 < len(v); i++ {
		if v[i] == '%' && isHexByteProvider(v[i+1]) && isHexByteProvider(v[i+2]) {
			c1, c2 := v[i+1], v[i+2]
			if (c1 >= 'A' && c1 <= 'F') || (c1 >= 'a' && c1 <= 'f') || (c2 >= 'A' && c2 <= 'F') || (c2 >= 'a' && c2 <= 'f') {
				return true
			}
			i += 2
		}
	}
	return false
}

func replacePercentHexCaseInsensitive(s, variant, repl string) string {
	vLen := len(variant)
	if vLen == 0 || len(s) < vLen {
		return s
	}
	if !hasHexLettersInPercentEscapes(variant) {
		if strings.Contains(s, variant) {
			return strings.ReplaceAll(s, variant, repl)
		}
		return s
	}
	var sb strings.Builder
	emitFrom := 0
	i := 0
	limit := len(s) - vLen
	for i <= limit {
		matched := true
		for j := 0; j < vLen; {
			vb := variant[j]
			if vb == '%' && j+2 < vLen && isHexByteProvider(variant[j+1]) && isHexByteProvider(variant[j+2]) {
				if s[i+j] != '%' || !hexByteEqualFold(s[i+j+1], variant[j+1]) || !hexByteEqualFold(s[i+j+2], variant[j+2]) {
					matched = false
					break
				}
				j += 3
				continue
			}
			if s[i+j] != vb {
				matched = false
				break
			}
			j++
		}
		if matched {
			if emitFrom == 0 {
				sb.Grow(len(s))
			}
			sb.WriteString(s[emitFrom:i])
			sb.WriteString(repl)
			i += vLen
			emitFrom = i
		} else {
			i++
		}
	}
	if emitFrom == 0 {
		return s
	}
	sb.WriteString(s[emitFrom:])
	return sb.String()
}

func hexByteEqualFold(a, b byte) bool {
	if a == b {
		return true
	}
	if a >= 'A' && a <= 'F' {
		a += 'a' - 'A'
	}
	if b >= 'A' && b <= 'F' {
		b += 'a' - 'A'
	}
	return a == b
}

// RedactSecretsInBody replaces every injected secret (>= 4 UTF-16 code units) in an upstream response body with
// `[redacted]` across raw, encodeURIComponent (`%20` & `+`), URLSearchParams (`+` & `%20`), and mixed-case `%xx`/`%XX` forms.
func RedactSecretsInBody(body string, secrets []string) string {
	if body == "" || len(secrets) == 0 {
		return body
	}
	out := body
	for _, s := range secrets {
		if s == "" || utf16CodeUnitLen(s) < 4 {
			continue
		}
		if strings.Contains(out, s) {
			out = strings.ReplaceAll(out, s, "[redacted]")
		}
		enc := encodeURIComponentJS(s)
		encPlus := strings.ReplaceAll(enc, "%20", "+")
		usp := encodeURLSearchParamsJS(s)
		uspSpacePct20 := strings.ReplaceAll(usp, "+", "%20")
		goQ := url.QueryEscape(s)
		goQSpacePct20 := strings.ReplaceAll(goQ, "+", "%20")
		seen := map[string]bool{s: true}
		for _, v := range []string{enc, encPlus, usp, uspSpacePct20, goQ, goQSpacePct20} {
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = replacePercentHexCaseInsensitive(out, v, "[redacted]")
		}
	}
	return out
}

// ScrubSecretsFromText removes injected secrets, runs the caller-supplied text redactor (e.g. otlp.ErrorText), and
// re-scrubs secrets in one pass.
func ScrubSecretsFromText(text string, secrets []string, redactText func(string) string) string {
	out := RedactSecretsInBody(text, secrets)
	if redactText != nil {
		out = redactText(out)
	}
	return RedactSecretsInBody(out, secrets)
}
