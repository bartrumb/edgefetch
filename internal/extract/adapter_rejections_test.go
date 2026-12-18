package extract

import (
	"strings"
	"testing"
)

// TestAdaptersRejectErrorAnswers: an API error must not be formatted as if it were a record.
func TestAdaptersRejectErrorAnswers(t *testing.T) {
	for _, ref := range []string{
		"airnow", "algolia", "ansible-puppet-forge#1", "apis-guru#1", "arc-xp", "arcgis-hub", "artifact-hub",
		"atlassian-statuspage", "bazaarvoice", "bestbuy", "bgp-asn", "bike-index", "bikereg-usacycling",
		"bloomreach-discovery", "bls", "boarddocs", "bosch-ebike-help", "bts-transtats", "bullhorn-career-portal",
		"bundlephobia-packagephobia", "bundlephobia-packagephobia#2", "carrier-tracking-official", "cbo",
		"cbp-cross-rulings", "cdc-wonder-healthdata", "census", "certificate-transparency", "changelog-roadmap-pack",
		"chronicling-america", "cisa-advisories-ics", "cisa-kev", "cisa-kev#1", "civicclerk", "cms-data",
		"cms-price-transparency", "confluence-public", "congress-gov", "constructor-io", "core-ac", "coursedog",
		"courtlistener", "coveo", "cve-org", "dailymed", "dailymed#1", "dblp#1", "dealer-locator-pack", "deps-dev",
		"discogs", "dkan", "dkan#1", "doe-osti", "dol-enforcement", "dpla", "ebay", "ecfr", "edge-cloud-changelogs",
		"eia", "endoflife-date", "enterprise-ats-full", "enterprise-ats-full#2", "epa-envirofacts-echo",
		"epa-fueleconomy", "etsy", "eventbrite", "everycrsreport#2", "exploit-db", "exploit-db#1", "farcaster-hub",
		"fcc-test-report", "fcc-uls", "fec", "fed-h15-datadownload", "fediverse-pack", "fema-openfema", "ffiec-cdr",
		"finra-brokercheck", "first-epss", "fmcsa-safer", "foursquare-places", "fpds-sam-contract-awards",
		"fpds-sam-contract-awards#3", "gao-reports", "gerrit", "google-my-maps-kml", "google-places",
		"google-shopping-feed", "grants-gov", "gs1-us-datahub", "hathitrust", "headless-cms-delivery",
		"healthcare-gov-marketplace", "hubspot-cms", "hud-fhfa", "hud-fhfa#1", "hud-fhfa#2", "ifixit", "igdb",
		"imdb-datasets", "irs-teos", "javadoc-dokka", "jira-public", "judge-me", "junar-tyler-data", "kaggle",
		"khoros-lithium", "klevu", "kroger", "lang-registry-pack#2", "laserfiche-weblink", "laserfiche-weblink#1",
		"lemmy", "libraries-io", "loc-gov", "mcp-directories", "mcp-registry", "medicaid-nadac", "medium",
		"medium#3", "medlineplus", "medlineplus#1", "midmarket-career-portals", "midmarket-career-portals#2",
		"mitre-cwe-capec", "mlb-statsapi", "musicbrainz-coverart", "musicbrainz-coverart#1", "nasa-ads", "nasa-apis",
		"nasdaq-data-link", "national-archives", "ncaa-espn", "neogov#1", "newsletter-archives",
		"newsletter-archives#1", "newswire-pack", "nhl-api", "nih-reporter", "noaa-ncei-cdo", "noaa-tides-currents",
		"nostr-relays", "nppes-npi", "npr-pbs", "nps", "nsf-awards", "nuget-gallery", "okendo", "open-icecat",
		"open-product-wikidata-gtin", "open-product-wikidata-gtin#1", "opencorporates", "opendatasoft",
		"opendatasoft#1", "opengov-portals", "openstreetmap", "orcid", "os-package-pack#2", "os-package-pack#4",
		"os-package-pack#6", "os-package-pack#8", "podcast-index", "podcasts-apple-lookup", "powerreviews",
		"product-hunt", "propublica-nonprofits", "public-forms", "public-share-links", "rdap", "rdap#1",
		"rebuy-searchanise", "recreation-gov-ridb", "regulations-gov", "repology", "research-repo-pack", "ror",
		"rumble-odysee", "runsignup", "rxnorm-rxnav", "sam-gov#1", "sba-dsbs-loans", "searchspring", "security-txt",
		"semantic-scholar", "senate-lda", "setlist-lastfm", "setlist-lastfm#1", "shopify-filter-apps",
		"shopify-storefront-graphql", "small-search", "smb-ats-full", "smb-ats-full#2", "smithsonian-open-access",
		"spotify-web-api", "staffing-ats-pack#1", "stamped-loox-junip", "state-legislatures", "state-sos-business",
		"status-page-pack", "steam-store#2", "strava-segments", "substack-notes-beehiiv", "threads-api",
		"ticketmaster-discovery", "tmdb", "townnews-blox", "trade-gov-csl", "trailforks-mtb-project",
		"transitland-gtfs", "treasury-fiscal-data", "tumblr", "tvmaze", "twitch-kick", "tyler-energov",
		"ukg-paylocity-dover", "unpaywall", "upcitemdb-barcodelookup", "upcitemdb-barcodelookup#2", "usda-nass-fdc",
		"usda-nass-fdc#2", "usfs-blm-trails", "usgs-water", "usgs-water#1", "usitc-hts", "uspto-patentsview#1",
		"uspto-tsdr", "vanilla-forums", "vendor-csaf", "walmart", "weather-gov", "wordpress-org-plugins",
		"yelp-fusion", "yext-locator", "yotpo", "youtube-data-api",
	} {
		if doc, ok := formatTwin(ref, `{"error":"not found"}`, nil, "https://example.com/"); ok {
			t.Errorf("%s accepted an error answer: %q", ref, doc.Markdown)
		}
	}
}

// TestAdaptersRejectChallengePages: a bot-check page must not be read as the page it stands in front of.
func TestAdaptersRejectChallengePages(t *testing.T) {
	const challenge = `<html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`
	for _, ref := range []string{
		"acalog", "accela-citizen-access", "aftership-tracking-page", "agenda-portal-pack", "airnow",
		"ansible-puppet-forge", "api-docs-portals", "apis-guru", "arc-xp", "arcgis-hub", "artifact-hub",
		"association-ams-pack", "atlassian-statuspage", "auto-dealer-inventory", "auto-parts-fitment", "bandcamp",
		"bea", "bentobox", "bgp-asn", "bicycle-brake-docs", "bicycle-tire-specs", "big-cartel", "bike-index",
		"bikereg-usacycling", "biorxiv-medrxiv", "bis-entity-list", "bitbucket-cloud", "blackboard-wcm", "bls",
		"boarddocs", "bosch-ebike-help", "branded-tracking-pack", "brightcove", "brightspot",
		"browser-addons-amo-cws", "bts-transtats", "bugzilla", "bullhorn-career-portal",
		"bundlephobia-packagephobia", "canvas-public-courses", "cbo", "cbp-cross-rulings", "cdc-wonder-healthdata",
		"census", "census-foreign-trade", "certificate-transparency", "cfpb-complaints", "chambermaster-growthzone",
		"changelog-roadmap-pack", "cisa-advisories-ics", "cisa-kev", "civicclerk", "civicplus", "classic-forum-pack",
		"cms-data", "cms-price-transparency", "college-scorecard", "company-newsrooms", "confluence-public",
		"core-ac", "costco-sams-club", "county-assessor", "coursedog", "courseleaf", "cpsc-ebike-battery",
		"cpsc-ebike-incidents", "cve-org", "dailymed", "datacite", "dblp", "deps-dev", "discogs", "doe-osti",
		"dol-enforcement", "e-bike-state-laws", "ebike-drive-systems", "ebike-state-laws", "ecwid",
		"edge-cloud-changelogs", "edlio-thrillshare", "edu-job-boards", "edx-coursera", "eeoc-litigation", "eia",
		"electronics-retail-specs", "energy-star", "enterprise-ats-full", "epa-envirofacts-echo", "everycrsreport",
		"exploit-db", "farcaster-hub", "fcc-ecfs", "fcc-id", "fcc-test-report", "fcc-uls", "fdic-bankfind", "fec",
		"fed-h15-datadownload", "fediverse-pack", "ferc-nrc-dockets", "ffiec-cdr", "finalsite",
		"financial-regulators-enforcement", "fmcsa-safer", "fox-ridefox", "fpds-sam-contract-awards",
		"freshdesk-portal", "ftc-cases", "gao-reports", "genius-lyrics", "geometrygeeks-99spokes", "giant-liv-bikes",
		"github-gist", "gorgias-reamaze", "gov-wordpress-newsrooms", "granicus-govdelivery", "grants-gov",
		"gs1-us-datahub", "gsa-site-scanning", "hardware-farm-specs", "hcl-websphere-commerce", "headless-commerce",
		"healthcare-careers", "healthcare-gov-marketplace", "helpscout-docs", "home-depot-lowes",
		"home-goods-jsonld", "hourly-smb-ats", "hrsa-samhsa-locator", "hubspot-cms", "hud-fhfa",
		"idx-broker-showcase", "ifixit", "igdb", "imdb-datasets", "import-alerts-aphis-fda", "intercom-help",
		"ir-portal-pack", "irs-teos", "job-boards-jsonld-pack", "junar-tyler-data", "jwplayer", "kaggle",
		"kb-platform-pack", "klaviyo-attentive-forms", "lang-registry-pack#0", "lang-registry-pack#1",
		"laserfiche-weblink", "legacy-cart", "lemmy", "lightspeed-ecom", "mcp-directories", "medicaid-nadac",
		"medium", "medlineplus", "medusa", "midmarket-career-portals", "mitre-attack", "mitre-cwe-capec",
		"mlb-statsapi", "model-hub-pack#0", "model-hub-pack#1", "modern-community-pack", "msrb-emma",
		"mtb-geometry-brands", "multifamily-portals", "municipal-cms-pack", "musicbrainz-coverart", "nasa-ads",
		"ncaa-espn", "nces-ipeds", "ncua-credit-unions", "neogov", "newsletter-archives", "newswire-pack", "nhl-api",
		"nih-reporter", "nlrb-cases", "noaa-ncei-cdo", "noaa-tides-currents", "nppes-npi", "npr-pbs", "nps",
		"nsf-awards", "nyt-api", "ofac-sdn", "open-icecat", "open-product-wikidata-gtin", "opengov-portals",
		"openstreetmap", "oracle-commerce", "orcid", "os-package-pack#0", "os-package-pack#1", "osha-establishment",
		"outdoor-retail-specs", "oversight-gov", "pacer-case-locator", "paradox-olivia", "park-tool",
		"patreon-public", "podcast-index", "podcasts-apple-lookup", "prestashop", "primegov", "product-hunt",
		"prop65-warnings", "propublica-nonprofits", "public-bid-portals", "public-forms#0", "public-forms#1",
		"public-share-links", "q4-ir", "qbp-frame-brands", "recharge-bold-subscriptions", "recreation-gov-ridb",
		"reddit-thread", "repology", "research-repo-pack", "ror", "rumble-odysee", "saleor", "salesforce-knowledge",
		"sam-gov", "sap-commerce-occ", "sba-dsbs-loans", "schema-course", "schema-dataset", "schema-event",
		"schema-faq-howto", "schema-localbusiness", "schema-medical", "schema-menu", "schema-recipe",
		"schema-software-app", "schema-vehicle", "semantic-scholar", "senate-lda", "servicenow-kb", "setlist-lastfm",
		"sfcc-demandware", "sheldon-brown", "shopify", "shopify-hydrogen", "slide-decks#0", "slide-decks#1",
		"smartetailing", "smb-ats-full", "sourceforge-launchpad", "specialized", "specialized-turbo-support",
		"spotify-web-api", "spree-solidus", "square-online", "square-toast-menu", "squarespace-commerce",
		"sram-docs", "stackexchange-qa", "staffing-ats-pack", "state-court-portals", "state-workforce-boards",
		"status-page-pack", "suspension-cockpit-compat", "target", "tech-job-boards-jsonld", "threads-api",
		"ticketmaster-discovery", "tmdb", "townnews-blox", "trade-gov-csl", "trailforks-mtb-project",
		"transitland-gtfs", "treasury-fiscal-data", "twitch-kick", "tyler-energov", "ukg-paylocity-dover#0",
		"ukg-paylocity-dover#1", "ukg-paylocity-dover#2", "ul-product-iq", "unpaywall", "upcitemdb-barcodelookup",
		"usajobs", "usda-nass-fdc", "used-bikes-shopify", "usitc-hts", "usps-addresses", "ustr-301",
		"va-lighthouse-facilities", "vanilla-forums", "vimeo", "vscode-open-vsx", "vtex", "weather-gov",
		"wheel-hub-specs", "wild-apricot", "wistia", "wix-stores", "woocommerce", "wordpress-vip-newspack",
		"xenforo-thread",
	} {
		if res := readPage(ref, challenge, "https://example.com/", ""); res != nil {
			t.Errorf("%s accepted a challenge page: %q", ref, res.Markdown)
		}
	}
}

func TestMediumAnswerWithScriptGuardPrefix(t *testing.T) {
	raw := `])}while(1);</x>{"success":true,"payload":{"value":{"title":"Synthetic Post","creatorId":"u1","firstPublishedAt":1700000000000,"content":{"subtitle":"A synthetic subtitle"}},"references":{"User":{"u1":{"name":"Example Author"}}}}}`
	doc, ok := formatTwin("medium", raw, nil, "https://medium.com/p/000000000000")
	if !ok || !strings.Contains(doc.Markdown+doc.Title, "Synthetic Post") {
		t.Fatalf("ok=%v doc=%+v", ok, doc)
	}
}

// The adapters that format the answer behind a page refuse a body that is valid JSON but not an object or array.
func TestPlatformAdaptersRejectScalarAnswers(t *testing.T) {
	for _, id := range []string{
		"aem", "algolia", "arc-xp", "bazaarvoice", "big-cartel", "ecwid", "hcl-websphere-commerce", "headless-cms-delivery",
		"hubspot-cms", "khoros-lithium", "klevu", "lightspeed-ecom", "medusa", "oracle-commerce", "powerreviews", "saleor",
		"sap-commerce-occ", "searchspring", "shopify-storefront-graphql", "spree-solidus", "status-page-pack", "stockist",
		"storemapper", "storerocket", "townnews-blox", "vtex", "yext-locator", "yotpo",
	} {
		for _, body := range []string{"null", "5", "true", `"text"`, "[]", "{}"} {
			if doc, ok := formatWithFirstJSONRoute(id, body, "https://shop.example.com/products/item"); ok {
				t.Errorf("%s formats %s as %q", id, body, doc.Markdown)
			}
		}
	}
}
