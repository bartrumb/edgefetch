package extract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dslV2MigrationGoldenAdapters lists adapters whose Go formatters were migrated to `dsl: 2` by a
// PRIMITIVES-RFC primitive PR. Each golden file was captured from the legacy Go formatter on the
// adapter's recorded fixtures BEFORE the switch, so this test proves the DSL output is byte-identical.
//
// Regenerate only on purpose: UPDATE_DSLV2_MIGRATION_GOLDEN=1 go test ./internal/extract -run TestDSLV2MigrationGolden
var dslV2MigrationGoldenAdapters = []string{
	// P11 line readers (CSV/TSV `delimited` header projection, `text.mode: lines | keyValue`)
	"developer/cisa-kev",
	"developer/exploit-db",
	"public-records/everycrsreport",
	"developer/security-txt",
	"commerce-social/open-product-wikidata-gtin",
	"developer/javadoc-dokka",
	"research-health/cms-price-transparency",
	// P9 version ordering (`sort.type: version`, `op: prerelease`) and total-only pagination (`pagination.totalOnly`)
	"developer/os-package-pack",
	"developer/lang-registry-pack",
	"developer/apis-guru",
	// P7 data-driven columns (`autoColumns`: labels map + first-row keys, union of the first rows' keys)
	"finance/treasury-fiscal-data",
	"research-health/cms-data",
	// P6 collection sources (`arrayPaths`, root rows, `unnest`)
	"commerce-social/yext-locator",
	"public-records/opengov-portals",
	"public-records/coursedog",
	// P3 ConditionSpec everywhere (variant when.condition lenEq, guard.rejectWhen lenGte / any-contains, step matches)
	"research-health/nsf-awards",
	"developer/confluence-public",
	"developer/ansible-puppet-forge",
	// P1 typed record fields (recordTypes)
	"commerce-social/musicbrainz-coverart",
	"commerce-social/podcasts-apple-lookup",
	"developer/bgp-asn",
	// P4 per-element mapping (`each`)
	"public-records/cpsc-ebike-incidents",
	"developer/sourceforge-launchpad",
	// P10 shared defaults across variants (one store-locator row shape, several envelopes)
	"commerce-social/stockist",
	"commerce-social/storemapper",
	"commerce-social/storerocket",
	// Batch 2: site-search widget twins (search companion modes)
	"commerce-social/bloomreach-discovery",
	"commerce-social/constructor-io",
	"developer/coveo",
	"commerce-social/klevu",
	"developer/algolia",
	"commerce-social/searchspring",
	// Batch 2: research-health JSON twins (usda_nass_json, dailymed_list_json, medlineplus_connect_json, airnow_json, noaa_ncei_cdo_json)
	"research-health/usda-nass-fdc",
	"research-health/dailymed",
	"research-health/medlineplus",
	"research-health/airnow",
	"research-health/noaa-ncei-cdo",
	// Batch 2: review-widget JSON twins (shared formatReviewsCommon layout)
	"commerce-social/bazaarvoice",
	"commerce-social/powerreviews",
	"commerce-social/yotpo",
	"commerce-social/okendo",
	// Batch 2: developer security-intel JSON twins (wave3_security_intel.go); developer/cisa-kev is listed under P11 above
	"developer/first-epss",
	"developer/certificate-transparency",
	// Batch 2: developer package-registry twins
	"developer/bundlephobia-packagephobia",
	"developer/artifact-hub",
	// P5 path extensions (`[-1]` latest reading, `[*]` fan-out, `*` dynamic-key unwrap)
	"research-health/usgs-water",
	"commerce-social/steam-store",
	// HTML selection over a JSON string field (`source.json.htmlFragments`) + P7 `pagination.returnedVar`
	"commerce-social/judge-me",
	"developer/mitre-cwe-capec",
	// P12 XML tree source (`source.xml.mode: tree`: keyAttr, mixedText, alwaysArray, select); research-health/medlineplus is listed under batch 2 above
	"research-health/dblp",
	// Batch 3: wave2c IP / archives twins whose second route still ran the legacy formatter (sibling dslV2 reused)
	"public-records/uspto-tsdr",
	"public-records/national-archives",
	"public-records/dpla",
	"public-records/smithsonian-open-access",
	"public-records/uspto-patentsview",
	// Batch 4 (RECLASSIFY batch 2): wave3 regulators/health and dev-infra HTML and JSON routes
	"public-records/gsa-site-scanning",
	"public-records/usps-addresses",
	"public-records/cbo",
	"public-records/gao-reports",
	"public-records/gov-wordpress-newsrooms",
	"research-health/va-lighthouse-facilities",
	"research-health/healthcare-gov-marketplace",
	"research-health/medicaid-nadac",
	"finance/sba-dsbs-loans",
	"developer/bitbucket-cloud",
	// Batch 5 (RECLASSIFY batch 2, rest): wave3 dev-infra and regulators twins still on Go. cbo, gao-reports,
	// healthcare-gov-marketplace and bundlephobia-packagephobia are listed above; their new twin and HTML
	// fixtures land in the same goldens.
	"developer/gerrit",
	"developer/wordpress-org-plugins",
	"developer/endoflife-date",
	"commerce-social/carrier-tracking-official",
	// Batch 6 (RECLASSIFY batch 3): wave2c money / elections / contracts twins. sam-gov, grants-gov, opencorporates
	// and state-sos-business already had a dslV2 first route; their legacy secondary routes reuse it.
	"public-records/fec",
	"public-records/senate-lda",
	"public-records/sam-gov",
	"public-records/grants-gov",
	"public-records/fpds-sam-contract-awards",
	"public-records/propublica-nonprofits",
	"public-records/irs-teos",
	"public-records/opencorporates",
	"public-records/state-sos-business",
	// P14-P17 small primitives: regex findAll (RSS CVE lists; developer/exploit-db is listed under P11 above),
	// caseInsensitive key lookup, emit.headingTemplate and the sanitizeUntrusted scalar op.
	"developer/cisa-advisories-ics",
	"jobs/ukg-paylocity-dover",
	"commerce-social/shopify-filter-apps",
	"commerce-social/rebuy-searchanise",
	"commerce-social/threads-api",
	"commerce-social/substack-notes-beehiiv",
	// Batch 7 (RECLASSIFY batch 4): wave3 gov agenda / permit / open-data routes and wave3 / wave2d jobs routes.
	"public-records/municipal-cms-pack",
	"public-records/boarddocs",
	"public-records/civicclerk",
	"public-records/primegov",
	"public-records/agenda-portal-pack",
	"public-records/accela-citizen-access",
	"public-records/tyler-energov",
	"public-records/arcgis-hub",
	"public-records/junar-tyler-data",
	"jobs/neogov",
	"jobs/bullhorn-career-portal",
	"jobs/staffing-ats-pack",
	"jobs/smb-ats-full",
	"jobs/usajobs",
	"jobs/midmarket-career-portals",
	"jobs/enterprise-ats-full",
	// Batch 9: the shared generic gov / portal HTML fallbacks (waveCommonExtractGenericPortalHTML and
	// wave2cMoneyRunGenericGovHTML). airnow, noaa-ncei-cdo, cms-data, treasury-fiscal-data and the wave2c money
	// adapters are listed above; their new html-page fixtures land in the same goldens.
	"research-health/noaa-tides-currents",
	"research-health/epa-envirofacts-echo",
	"public-records/nps",
	"public-records/openstreetmap",
	"research-health/hrsa-samhsa-locator",
	"public-records/bts-transtats",
	"research-health/cdc-wonder-healthdata",
	"research-health/nppes-npi",
	"public-records/transitland-gtfs",
	"finance/ncua-credit-unions",
	"finance/fdic-bankfind",
	"finance/cfpb-complaints",
	// Batch 10: the wave2c econ generic gov HTML fallback (wave2cEconExtractGenericGovHTML) with its census JSON-LD,
	// SPA-shell and IPEDS URL guards. usda-nass-fdc is listed above; its new html-page fixture lands in that golden.
	// These adapters' twin fixtures are pinned too, unchanged.
	"public-records/bls",
	"finance/bea",
	"public-records/eia",
	"public-records/census",
	"public-records/college-scorecard",
	"public-records/nces-ipeds",
	// Batch 15: entry points the inventory classed "already-expressible" (no new primitive). os-package-pack (AUR)
	// and open-product-wikidata-gtin (SPARQL) are listed above; their new twin fixtures land in the same goldens.
	"developer/mcp-registry",
	"developer/mcp-directories",
	// Batch 17: the remaining batch-15 JSON targets (wave3 scholarly, media, GTIN identity, wave2d forms and the
	// round-2 platform universalEngine twins).
	"research-health/orcid",
	"commerce-social/spotify-web-api",
	"commerce-social/open-icecat",
	// Batch 18: the round-2 platform and wave2d forms universalEngine twins batch 17 left on Go.
	"public-records/laserfiche-weblink",
	"public-records/opendatasoft",
	"commerce-social/public-forms",
	// Batch 19: multi-route jsonMode entry points (formatDate isoPassThrough).
	"developer/headless-cms-delivery",
	// Batch 20: research_repo_pack_json (Zenodo, Figshare, Dryad, OSF twin routes; one shared spec).
	"research-health/research-repo-pack",
	// Batch 20: discogs_json (five Discogs API / www twin routes, one shared spec).
	"commerce-social/discogs",
	// Batch 20: ncaa_espn_json (ESPN scoreboard, standings and core API entity twins; four routes, one shared spec).
	"commerce-social/ncaa-espn",
	// Batch 20: regulations_gov_json (API v4 and web document / docket / comment twins; one shared spec).
	"public-records/regulations-gov",
	// Batch 20: small_search (Searchanise, Doofinder, Findify, Nosto shape cascade) on a P35 shared route spec.
	"commerce-social/small-search",
	// Batch 21: congress_gov_json (API v3 and eight www bill twins; seven response shapes, one shared spec).
	"public-records/congress-gov",
	// Batch 21: courtlistener_v4_json (REST v4 list, court, cluster/docket, opinion and person shapes; one shared spec).
	"public-records/courtlistener",
	// Batch 21: rumble_odysee_json (Odysee oEmbed and JSON-RPC claim list / claim value; one shared spec).
	"commerce-social/rumble-odysee",
	// Batch 21: twitch_kick_json (Kick v2 channel, Twitch Helix / Kick public v1 `data[]`; one shared spec).
	"commerce-social/twitch-kick",
	// Batch 21: usitc_hts_json (root array or results / items / hts / data rows; query-derived titles; one shared spec).
	"public-records/usitc-hts",
	// Batch 21: lastfm_json (Audioscrobbler artist, else track or album; the Setlist.fm routes stay on Go).
	"commerce-social/setlist-lastfm",
	// Batch 21: rdap_bootstrap_json (IANA `services` [[keys], [urls]] pairs; the RDAP object routes stay on Go).
	"developer/rdap",
	// Batch 22: bike_index_json (single `bike` record, else the `bikes` search table; one shared spec).
	"public-records/bike-index",
	// Batch 22: igdb_json (per-item wave3 media error check; one kept game is a detail page, more are a table).
	"commerce-social/igdb",
	// Batch 23: libraries_io_json (search table or package page; newest-stable pick by the P9 `max` aggregation).
	"developer/libraries-io",
	// Batch 25: urlSlugTitle, formatDate community formats, unnest keepParent, preferWhere when/fallbackFirst
	// (research-health/nppes-npi and research-health/usgs-water are listed above; their new twin fixtures land in those goldens).
	"developer/khoros-lithium",
	"commerce-social/townnews-blox",
	"commerce-social/fediverse-pack",
	"public-records/fmcsa-safer",
	// Batch 26: version-ranking formatters (deps_dev_json, snapcraft_json, chocolatey_xml, repology_json);
	// developer/os-package-pack is listed under P9 above.
	"developer/deps-dev",
	"developer/repology",
	// Batch 27: wave2d RSS/Atom tree feeds, Kaggle API v1 JSON, Medium anti-XSSI JSON, and Ghost Content API JSON.
	"developer/edge-cloud-changelogs",
	"developer/kaggle",
	"commerce-social/newsletter-archives",
	"commerce-social/npr-pbs",
	"commerce-social/newswire-pack",
	"commerce-social/medium",
	// Batch 28: SectionSpec.limitVar + statuspage_v2, status_page_pack, stamped_loox_junip_reviews, vanilla_forums.
	"developer/atlassian-statuspage",
	"developer/status-page-pack",
	"commerce-social/stamped-loox-junip",
	"commerce-social/vanilla-forums",
	// Batch 29: Wave 2A/2B & Wave 2D local/places/events/sports JSON twins (zero new primitives).
	"developer/changelog-roadmap-pack",
	"commerce-social/dealer-locator-pack",
	"commerce-social/trailforks-mtb-project",
	"commerce-social/arc-xp",
	"commerce-social/strava-segments",
	"commerce-social/eventbrite",
	"commerce-social/google-places",
	"commerce-social/foursquare-places",
	"commerce-social/yelp-fusion",
	// Batch 30: Wave 2D & Wave 2C JSON twins (ticketmaster_json, hud_user_json, fhfa_hpi_json, mlb_statsapi_json,
	// bls_json, usda_fdc_json, rxnorm_json, fueleconomy_json, noaa_tides_json, nps_json; bls, usda-nass-fdc,
	// noaa-tides-currents and nps are already listed above).
	"commerce-social/ticketmaster-discovery",
	"public-records/hud-fhfa",
	"commerce-social/mlb-statsapi",
	"research-health/rxnorm-rxnav",
	"public-records/epa-fueleconomy",
	// Batch 31: Wave 2C & Wave 3 JSON twins (epa_envirofacts_json, fema_openfema_json, ridb_json,
	// usfs_blm_trails_json, nasa_apis_json, vendor_csaf_json, tvmaze_json, youtube_data_api_json,
	// tumblr_api_json, beehiiv_api_json; zero new primitives, 9 adapters -> 100% pure-data).
	"research-health/epa-envirofacts-echo",
	"public-records/fema-openfema",
	"public-records/recreation-gov-ridb",
	"public-records/usfs-blm-trails",
	"research-health/nasa-apis",
	"developer/vendor-csaf",
	"commerce-social/tvmaze",
	"commerce-social/youtube-data-api",
	"commerce-social/tumblr",
	"commerce-social/substack-notes-beehiiv",
	// Batch 32: Wave 2D retail/Merchant XML, Wave 2C Socrata/EIA, Round 2 Opendatasoft dataset & Wave 3 trade twins
	// (bts-transtats, cdc-wonder-healthdata, eia and opendatasoft are already listed above; zero new primitives).
	"commerce-social/google-shopping-feed",
	"commerce-social/bestbuy",
	"commerce-social/walmart",
	"commerce-social/ebay",
	"commerce-social/etsy",
	"commerce-social/kroger",
	"public-records/cbp-cross-rulings",
	"public-records/trade-gov-csl",
	// Batch 33: Wave 3 regulators, media, social, scholarly & GTIN JSON twins (dol_enforcement_json, tmdb_json,
	// farcaster_hub_json, product_hunt_json, semantic_scholar_json, unpaywall_json, core_ac_json, nasa_ads_json,
	// gs1_us_json, upcitemdb_json, barcodelookup_json; zero new primitives, 20 twin routes across 10 adapters).
	"public-records/dol-enforcement",
	"commerce-social/tmdb",
	"commerce-social/farcaster-hub",
	"commerce-social/product-hunt",
	"research-health/semantic-scholar",
	"research-health/unpaywall",
	"research-health/core-ac",
	"research-health/nasa-ads",
	"commerce-social/gs1-us-datahub",
	"commerce-social/upcitemdb-barcodelookup",
	// Batch 34: Wave 3 regulators, scholarly, GTIN, media, security & developer JSON twins (fcc_uls_json,
	// medicaid_nadac_json, sba_dkan_json, ror_json, nih_reporter_json, doe_osti_json, wikidata_gtin_sparql_json,
	// fcc_test_report_json, musicbrainz_json, podcast_index_json, cve_org_json, bosch_ebike_error_code_json;
	// medicaid-nadac, sba-dsbs-loans, open-product-wikidata-gtin and musicbrainz-coverart are already listed above;
	// zero new primitives, 20 twin routes across 12 adapters).
	"public-records/fcc-uls",
	"research-health/ror",
	"research-health/nih-reporter",
	"research-health/doe-osti",
	"public-records/fcc-test-report",
	"commerce-social/podcast-index",
	"developer/cve-org",
	"developer/bosch-ebike-help",
	// Batch 35: delimited document column order, section listStyle, and multiline record strings (public_share_csv,
	// usgs_water_rdb, ifixit_json, threads_api_json, lemmy_json, fpds_atom_xml, dailymed_spl_xml, fhfa_hpi_csv,
	// openstreetmap_json, weather_gov_json, nhl_api_json, shopify_storefront_graphql_json; usgs-water, threads-api,
	// fpds-sam-contract-awards, dailymed, hud-fhfa and openstreetmap are already listed above).
	"commerce-social/public-share-links",
	"developer/ifixit",
	"commerce-social/lemmy",
	"research-health/weather-gov",
	"commerce-social/nhl-api",
	"commerce-social/shopify-storefront-graphql",
	// Batch 36: parseJsonFields, tupleRows, delimited disableQuotes/nullValues, autoColumns.labelField, and recordTypes
	// paths/steps/unwrapField/unlessField (dkan_datastore_json, dkan_metastore_json, rdap_json, rdap_bootstrap_json,
	// census_json, nasdaq_data_link_json, laserfiche_folder_json, finra_brokercheck_json, imdb_datasets_tsv,
	// state_legislatures_json, hathitrust_json, runsignup_json, bikereg_json; census, laserfiche-weblink and rdap are
	// already listed above).
	"public-records/dkan",
	"finance/nasdaq-data-link",
	"finance/finra-brokercheck",
	"commerce-social/imdb-datasets",
	"public-records/state-legislatures",
	"public-records/hathitrust",
	"commerce-social/runsignup",
	"commerce-social/bikereg-usacycling",
	// Batch 37: unnest.includeParent, collections.keepLast, recordTypes type:map, op:treeText, xml.tree.select.ancestorFields,
	// delimited headerFirstCell/preambleField/headerFallbackKeys, and cleanPreset:html_document (boarddocs is already listed above).
	"public-records/eur-lex",
	"developer/ietf-rfc",
	"public-records/us-cfr-govinfo",
	"developer/jira-public",
	"developer/hubspot-cms",
	"finance/ffiec-cdr",
	"commerce-social/nostr-relays",
	"public-records/ecfr",
	"public-records/loc-gov",
	"public-records/chronicling-america",
	"developer/nuget-gallery",
	"commerce-social/google-my-maps-kml",
	"finance/fed-h15-datadownload",
	// Batch 38: {origin}, recordTypes template/defaultEmpty/firstOnly/whenVar/itemVars, pagination nextCursorVar/pageInfo,
	// and treeText mode:editorjs (11 commerceMode twin entry points across 21 routes).
	"commerce-social/bigcommerce-store",
	"commerce-social/hcl-websphere-commerce",
	"commerce-social/vtex",
	"commerce-social/sap-commerce-occ",
	"commerce-social/oracle-commerce",
	"commerce-social/lightspeed-ecom",
	"commerce-social/ecwid",
	"commerce-social/big-cartel",
	"commerce-social/medusa",
	"commerce-social/saleor",
	"commerce-social/prestashop",
	// Batch 39: {twinFetchUrl}, urlQuery, urlEncode mode:component, guard.rejectStrictJsonError, source.json.resolveRefs,
	// collections treeWalk/join, selectAll dlKv/cssAllAttr, and htmlToMd.publicHttpsImagesOnly (final 20 migratable twin
	// routes across 7 adapters; commerceMode retired to 0 remaining Go entry points).
	"developer/aem",
	"developer/web-compat-data",
	"jobs/icims",
	"commerce-social/spree-solidus",
	"commerce-social/woocommerce",
	"commerce-social/shopify",
	"commerce-social/used-bikes-shopify",
	// Batch 40: P35 htmlRoutes shared-spec inheritance, guard.rejectWafProbe, op:rejectNegativeTitle,
	// op:cleanCompositeTitle, selectAll.excludeCss, and wildcard jsonLd (22 htmlMode routes across icims +
	// wave2c_ip_archives, wave2c_law, wave2c_money, and wave2c_econ; 14 of the 22 adapters are already listed above).
	"public-records/uspto-ppubs",
	"public-records/copyright-office",
	"public-records/supremecourt-gov",
	"public-records/uscode-house",
	"public-records/municode",
	"public-records/ecode360-general-code",
	"public-records/american-legal-publishing",
	"finance/fred",
	// Batch 41: source.html.tables allTables & slidingPairs, plus 23 htmlMode routes retiring wave2c_health_transport,
	// wave2c_science, wave2d_media_video, and wave2d_local (14 of the 23 adapters are already listed above).
	"commerce-social/auto-dealer-inventory",
	"commerce-social/brightspot",
	"commerce-social/wordpress-vip-newspack",
	"commerce-social/nyt-api",
	"commerce-social/vimeo",
	"commerce-social/wistia",
	"commerce-social/brightcove",
	"commerce-social/jwplayer",
	"public-records/county-assessor",
	// Batch 42: recordTypes type:object, jsObjects.allowArray, treeWalk.walkArrays, plus all 28 remaining Wave 2D
	// htmlMode routes retiring wave2d_dev, wave2d_sports_misc, wave2d_retail, and wave2d_jobs (12 of the 23 adapters
	// are already listed above).
	"developer/api-docs-portals",
	"genai/model-hub-pack",
	"commerce-social/slide-decks",
	"commerce-social/home-depot-lowes",
	"commerce-social/home-goods-jsonld",
	"commerce-social/electronics-retail-specs",
	"commerce-social/auto-parts-fitment",
	"commerce-social/hardware-farm-specs",
	"jobs/tech-job-boards-jsonld",
	"jobs/hourly-smb-ats",
	"jobs/state-workforce-boards",
	// Batch 43: all 26 Wave 3 scholarly, trade, and community htmlMode routes retiring wave3_scholarly.go,
	// wave3_trade.go, and wave3_community.go HTML extractors (17 of the 26 adapters are already listed above).
	"research-health/biorxiv-medrxiv",
	"research-health/datacite",
	"public-records/ofac-sdn",
	"public-records/census-foreign-trade",
	"public-records/ustr-301",
	"public-records/bis-entity-list",
	"public-records/import-alerts-aphis-fda",
	"commerce-social/wild-apricot",
	"commerce-social/association-ams-pack",
	// Batch 44: all 26 Wave 3 regulators, gov, finance, and security-intel htmlMode routes retiring wave3_regulators.go,
	// wave3_gov.go, wave3_finance.go, and wave3_security_intel.go HTML extractors (14 of the 26 adapters are already listed above).
	"public-records/osha-establishment",
	"public-records/nlrb-cases",
	"public-records/eeoc-litigation",
	"public-records/ftc-cases",
	"public-records/fcc-ecfs",
	"public-records/ferc-nrc-dockets",
	"finance/financial-regulators-enforcement",
	"public-records/oversight-gov",
	"public-records/granicus-govdelivery",
	"public-records/public-bid-portals",
	"finance/msrb-emma",
	"developer/mitre-attack",
	// Batch 45: all 33 Wave 3 resale, prop-rest-ir, cycling-oems, edu, and cycling-components htmlMode routes retiring
	// wave3_resale.go, wave3_prop_rest_ir.go, wave3_cycling_oems.go, wave3_edu.go, and wave3_cycling_components.go HTML extractors
	// (4 of the 33 adapters are already listed above).
	"commerce-social/bentobox",
	"commerce-social/bicycle-brake-docs",
	"commerce-social/bicycle-tire-specs",
	"commerce-social/company-newsrooms",
	"commerce-social/ebike-drive-systems",
	"commerce-social/geometrygeeks-99spokes",
	"commerce-social/idx-broker-showcase",
	"commerce-social/mtb-geometry-brands",
	"commerce-social/multifamily-portals",
	"commerce-social/qbp-frame-brands",
	"commerce-social/schema-menu",
	"commerce-social/square-toast-menu",
	"commerce-social/suspension-cockpit-compat",
	"commerce-social/wheel-hub-specs",
	"developer/fox-ridefox",
	"developer/park-tool",
	"developer/specialized-turbo-support",
	"finance/ir-portal-pack",
	"finance/q4-ir",
	"public-records/acalog",
	"public-records/blackboard-wcm",
	"public-records/canvas-public-courses",
	"public-records/e-bike-state-laws",
	"public-records/edlio-thrillshare",
	"public-records/edx-coursera",
	"public-records/finalsite",
	"public-records/schema-course",
	"public-records/ul-product-iq",
	"research-health/sheldon-brown",
	// Batch 46: universal Schema.org htmlMode routes from wave3_schema.go and round2_platforms_schema.go.
	"commerce-social/schema-event",
	"commerce-social/schema-localbusiness",
	"commerce-social/schema-vehicle",
	"research-health/schema-dataset",
	"research-health/schema-medical",
	// DSL v2 batch 47: bug tracker and browser/editor extension pages. The media and social adapters of the batch are listed above.
	"developer/bugzilla",
	"developer/vscode-open-vsx",
	"developer/browser-addons-amo-cws",
	// DSL v2 batch 48: storefront and equipment identity pages. The other adapters of the batch are listed above.
	"commerce-social/smartetailing",
	"public-records/fcc-id",
	"public-records/energy-star",
	// DSL v2 batch 49: job boards. The other adapters of the batch are listed above.
	"jobs/edu-job-boards",
	"jobs/healthcare-careers",
	"jobs/paradox-olivia",
	// DSL v2 batch 50: large storefronts.
	"commerce-social/batavus",
	"commerce-social/shopify-hydrogen",
	"commerce-social/recharge-bold-subscriptions",
	"commerce-social/square-online",
	"commerce-social/squarespace-commerce",
	"commerce-social/wix-stores",
	"commerce-social/klaviyo-attentive-forms",
	// DSL v2 batch 51: cycling, status pages, news and public catalogs.
	"commerce-social/specialized",
	"commerce-social/outdoor-retail-specs",
	"commerce-social/giant-liv-bikes",
	"developer/sram-docs",
	"public-records/ebike-state-laws",
	"public-records/cpsc-ebike-battery",
	"public-records/civicplus",
	"public-records/courseleaf",
	"developer/stackexchange-qa",
	// DSL v2 batch 52: storefronts, Schema.org recipes and apps, and help centers.
	"commerce-social/headless-commerce",
	"commerce-social/legacy-cart",
	"commerce-social/sfcc-demandware",
	"commerce-social/costco-sams-club",
	"commerce-social/target",
	"commerce-social/schema-recipe",
	"developer/schema-software-app",
	"developer/freshdesk-portal",
	"developer/helpscout-docs",
	"developer/intercom-help",
	"developer/kb-platform-pack",
	"developer/servicenow-kb",
	"developer/salesforce-knowledge",
	// DSL v2 batch 53: forums, gists, parcel tracking, courts and directories.
	"commerce-social/xenforo-thread",
	"developer/github-gist",
	"commerce-social/classic-forum-pack",
	"commerce-social/modern-community-pack",
	"commerce-social/aftership-tracking-page",
	"commerce-social/branded-tracking-pack",
	"commerce-social/gorgias-reamaze",
	"commerce-social/bandcamp",
	"commerce-social/chambermaster-growthzone",
	"public-records/pacer-case-locator",
	"public-records/state-court-portals",
	// DSL v2 batch 54: changelogs, threads, sports, jobs, questions and lyrics.
	"commerce-social/reddit-thread",
	"public-records/prop65-warnings",
	"jobs/job-boards-jsonld-pack",
	"public-records/schema-faq-howto",
	"commerce-social/genius-lyrics",
	"commerce-social/patreon-public",
}

type dslV2MigrationGoldenCase struct {
	Fixture string                   `json:"fixture"`
	Case    string                   `json:"case"`
	OK      bool                     `json:"ok"`
	Doc     *DeclarativeFormattedDoc `json:"doc,omitempty"`
}

func runDSLV2MigrationFixtureCases(t *testing.T, adapterDir string) []dslV2MigrationGoldenCase {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	if len(files) == 0 {
		t.Fatalf("%s: no fixtures", adapterDir)
	}
	type negCase struct {
		Name     string `json:"name"`
		InputURL string `json:"inputUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		Mode              string    `json:"mode"`
		AllowPageKeyTwins *bool     `json:"allowPageKeyTwins"`
		InputURL          string    `json:"inputUrl"`
		ExpectedFetchURL  string    `json:"expectedFetchUrl"`
		MockPayload       string    `json:"mockPayload"`
		NegativeCases     []negCase `json:"negativeCases"`
		// FormatterOnlyNegativeCases are legacy rejections whose 2xx payloads still look like live content
		// (a header-only CSV, a PGP-signed security.txt without a usable Contact, ...). The hub fixture
		// harness requires every 2xx negativeCase to classify as non-active, so these live in a Go-only list;
		// they run after negativeCases under the same "negative:" golden keys.
		FormatterOnlyNegativeCases []negCase `json:"formatterOnlyNegativeCases"`
	}
	var out []dslV2MigrationGoldenCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx fixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		run := func(name, inURL, payload string, checkFetchURL bool) {
			c := dslV2MigrationGoldenCase{Fixture: filepath.ToSlash(filepath.Base(f)), Case: name}
			if fx.Mode == "twin" {
				tm, ok := ResolveDeclarativeTwinWithOptions(inURL, DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
				if ok {
					if checkFetchURL && fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
						t.Errorf("%s: FetchURL = %q, want %q", f, tm.FetchURL, fx.ExpectedFetchURL)
					}
					c.Doc, c.OK = tm.Format(payload)
				}
			} else {
				res, ok := ApplyDeclarativeHTMLExtractor(payload, inURL, "", nil)
				if ok && res != nil {
					c.OK = true
					c.Doc = &DeclarativeFormattedDoc{
						Title: res.Title, Description: res.Description, Author: res.Author, PublishedTime: res.PublishedTime,
						Markdown: res.Markdown, Links: res.Links, Records: res.Records, Total: res.Total,
						Returned: res.Returned, Truncated: res.Truncated, NextCursor: res.NextCursor,
					}
				}
			}
			if !c.OK {
				c.Doc = nil
			}
			out = append(out, c)
		}
		run("positive", fx.InputURL, fx.MockPayload, true)
		for _, nc := range append(append([]negCase(nil), fx.NegativeCases...), fx.FormatterOnlyNegativeCases...) {
			u := nc.InputURL
			if u == "" {
				u = fx.InputURL
			}
			run("negative:"+nc.Name, u, nc.Payload, false)
		}
	}
	return out
}

func TestDSLV2MigrationGolden(t *testing.T) {
	for _, ad := range dslV2MigrationGoldenAdapters {
		got := runDSLV2MigrationFixtureCases(t, ad)
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		golden := filepath.Join("testdata", "dslv2_migrations", filepath.Base(ad)+".golden.json")
		if os.Getenv("UPDATE_DSLV2_MIGRATION_GOLDEN") != "" {
			if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, gotJSON, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s: missing golden %s: %v", ad, golden, err)
		}
		if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), gotJSON) {
			if dir := os.Getenv("DSLV2_GOLDEN_GOT_DIR"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(ad)+".got.json"), gotJSON, 0o644)
			}
			t.Errorf("%s: output differs from legacy Go golden %s (set DSLV2_GOLDEN_GOT_DIR to dump)", ad, golden)
		}
		if !got[0].OK {
			t.Errorf("%s: positive fixture must succeed", ad)
		}
	}
}

// TestDSLV2NSFAwardsFormatterOnlyRejects covers legacy rejections whose payloads still look like live
// data, so they cannot be fixture negativeCases (the hub harness also requires every 2xx negative to be
// non-active for the content classifier):
//   - any serviceNotification rejects even when awards are present (guard.rejectWhen lenGte);
//   - awards without a title are skipped, so a list of only untitled awards rejects (failIfEmptyRows).
func TestDSLV2NSFAwardsFormatterOnlyRejects(t *testing.T) {
	const u = "https://api.nsf.gov/services/v1/awards.json?keyword=synthetic"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no nsf-awards twin for %s", u)
	}
	award := `{"id":"2400101","title":"Synthetic Award","awardeeName":"Example University"}`
	if _, ok := tm.Format(`{"response":{"award":[` + award + `]}}`); !ok {
		t.Fatal("control: a plain award list must format")
	}
	for _, body := range []string{
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `]}}`,
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `,` + award + `]}}`,
		`{"response":{"award":[{"id":"2400103","agency":"NSF","title":"","awardeeName":"Skipped University"}]}}`,
		`{"response":{"award":[{"id":"2400103","title":""},{"id":"","title":"No Id"}]}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2ConfluencePublicFormatterOnlyRejects covers confluence-public rejections that still carry page
// data, so they cannot be hub fixture negativeCases: an error message beside a page, a trashed/deleted
// status (guard.rejectWhen), and a missing title or blank body (guard.requireVars). It also pins
// collectLinks: only https, deduplicated body links reach doc.Links.
func TestDSLV2ConfluencePublicFormatterOnlyRejects(t *testing.T) {
	const u = "https://ecosystem.atlassian.net/wiki/api/v2/pages/424242"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no confluence-public twin for %s", u)
	}
	page := func(extra string) string {
		return `{"id":"1","title":"Synthetic Page"` + extra + `,"body":{"view":{"value":"<p>Body <a href=\"https://docs.example.com/a\">a</a> <a href=\"http://x.example.com/\">b</a> <a href=\"https://docs.example.com/a\">c</a></p>"}}}`
	}
	doc, ok := tm.Format(page(""))
	if !ok {
		t.Fatal("control: a plain page must format")
	}
	if len(doc.Links) != 1 || doc.Links[0] != "https://docs.example.com/a" {
		t.Errorf("collectLinks: got %q, want one https link", doc.Links)
	}
	for _, body := range []string{
		page(`,"message":"NotFoundException: page"`),
		page(`,"message":"Forbidden"`),
		page(`,"message":"You cannot access Confluence content"`),
		page(`,"status":"TRASHED"`),
		page(`,"status":"deleted"`),
		`{"id":"1","title":"","body":{"view":{"value":"<p>Body</p>"}}}`,
		`{"id":"1","title":"Synthetic Page","body":{"view":{"value":"   "}}}`,
		`{"id":"1","title":"Synthetic Page"}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2PuppetForgeConditionRules pins the forgeapi.puppet.com twin's ConditionSpec rules: slug and name must
// be valid package identifiers (`matches`), a hyphen-free title becomes "<owner>-<name>" (`all` of `matches` and
// `truthy`), invalid versions are dropped, and a module with neither a valid slug nor a valid name is rejected.
func TestDSLV2PuppetForgeConditionRules(t *testing.T) {
	const u = "https://forgeapi.puppet.com/v3/modules/examplecorp-synthmod"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no ansible-puppet-forge twin for %s", u)
	}
	for _, tc := range []struct{ body, title, notIn string }{
		{`{"slug":"examplecorp-synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod"}`, "synthmod", ""},
		{`{"slug":"not valid","name":"tool","current_release":{"version":"1.x"}}`, "tool", "**Version**"},
		{`{"name":"tool","supported":"yes"}`, "tool", "**Supported**"},
	} {
		doc, ok := tm.Format(tc.body)
		if !ok {
			t.Errorf("must format %s", tc.body)
			continue
		}
		if doc.Title != tc.title {
			t.Errorf("title %q, want %q for %s", doc.Title, tc.title, tc.body)
		}
		if tc.notIn != "" && strings.Contains(doc.Markdown, tc.notIn) {
			t.Errorf("markdown must not contain %q for %s", tc.notIn, tc.body)
		}
	}
	for _, body := range []string{
		`{"slug":"bad slug","name":"bad name","owner":{"username":"examplecorp"}}`,
		`{"owner":{"username":"examplecorp"}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2YextLocatorFormatterOnlyRejects covers yext-locator rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: Answers modules whose results carry no
// `data` rows, and empty or missing module and entity lists.
func TestDSLV2YextLocatorFormatterOnlyRejects(t *testing.T) {
	const u = "https://liveapi.yext.com/v2/accounts/me/answers/query"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no yext-locator twin for %s", u)
	}
	if _, ok := tm.Format(`{"response":{"modules":[{"results":[{"data":{"id":"e1","name":"Sample Clinic"}}]}]}}`); !ok {
		t.Fatal("control: a module with one data row must format")
	}
	for _, body := range []string{
		`{"response":{"modules":[{"results":[{"highlightedFields":{}}]}]}}`,
		`{"response":{"modules":[]}}`,
		`{"response":{"entities":[]}}`,
		`{"response":{}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2OpenGovFormatterOnlyRejects covers opengov-portals JSON rejections whose 2xx payloads cannot be fixture
// negativeCases: empty envelopes, rows without a title or name, and error envelopes. A lone root object is only a
// row when no envelope array matched and it carries a title or name.
func TestDSLV2OpenGovFormatterOnlyRejects(t *testing.T) {
	const u = "https://exampleville.opengov.com/api/v1/reports"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no opengov-portals twin for %s", u)
	}
	if doc, ok := tm.Format(`{"reports":[{"id":"r1","name":"Sample Budget"}]}`); !ok || doc.Title != "OpenGov Transparency (exampleville.opengov.com)" {
		t.Fatalf("control: a named report must format, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"data":[]}`,
		`{"data":[{"id":"r1","description":"no title or name"}]}`,
		`{"status":"error","message":"Report not found"}`,
		`{"error":"not found"}`,
		`{"id":"r1"}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2CoursedogFormatterOnlyRejects covers coursedog JSON rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: an in-body `statusCode >= 400` that still
// carries course rows, plus `error` envelopes and payloads without any course code or name.
func TestDSLV2CoursedogFormatterOnlyRejects(t *testing.T) {
	const u = "https://app.coursedog.com/api/v1/cm/demo/courses/search"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("no coursedog twin for %s", u)
	}
	if doc, ok := tm.Format(`{"items":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`); !ok || doc.Title != "SYN-101 — Synthetic Foundations" {
		t.Fatalf("control: one course must format with a code — name title, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"statusCode":500,"data":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`,
		`{"statusCode":404,"message":"Not Found"}`,
		`{"error":"Unauthorized","data":[{"code":"SYN-101"}]}`,
		`{"data":[{"description":"no code or name"}]}`,
		`{"results":[{"description":"No code and no name: skipped by both formatters."}]}`,
		`{"meta":{"page":1}}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}
