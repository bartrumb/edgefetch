package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// TestMigratedLegacyModeNamesStayCompiledIn: a PRIMITIVES-RFC migration deletes the Go formatter but keeps the
// legacy mode name, dispatching it to the adapter's dslV2 route. Signed packs (including the frozen
// pack_vectors.json baseline) and older manifests still say `uses: legacy/<mode>`, so removing the name would
// make the pack loader reject them with skipped_missing_formatter / "unknown legacy twin formatter mode".
func TestMigratedLegacyModeNamesStayCompiledIn(t *testing.T) {
	type formatFn func(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool)
	cases := []struct {
		mode, adapterDir string
		fixtures         []string
		format           formatFn
	}{
		{"apple_podcast_lookup_json", "commerce-social/podcasts-apple-lookup", []string{"default.json", "multi.json"}, FormatWave2dMediaVideoJSONDoc},
		{"rumble_odysee_json", "commerce-social/rumble-odysee", []string{"default.json", "oembed-full.json", "oembed-sparse.json", "claim-search.json", "claim-value.json", "claim-fallthrough.json", "claim-to-oembed.json"}, FormatWave2dMediaVideoJSONDoc}, // DSL v2 batch 21
		{"twitch_kick_json", "commerce-social/twitch-kick", []string{"default.json", "kick-sparse.json", "kick-bio.json", "helix-user.json", "helix-streams.json", "helix-title-only.json", "kick-public.json"}, FormatWave2dMediaVideoJSONDoc},               // DSL v2 batch 21
		{"usitc_hts_json", "public-records/usitc-hts", []string{"default.json", "export-range.json", "export-heading.json", "data-truncated.json", "hts-key.json"}, FormatWave3TradeJSONDoc},                                                                  // DSL v2 batch 21
		{"bgp_asn_ripe_json", "developer/bgp-asn", []string{"default.json", "prefixes.json"}, FormatWave3SecurityIntelJSONDoc},
		{"coverart_archive_json", "commerce-social/musicbrainz-coverart", []string{"default.json", "multi.json"}, FormatWave3MediaLyricsJSONDoc},
		{"lastfm_json", "commerce-social/setlist-lastfm", []string{"lastfm-artist.json", "lastfm-track.json", "lastfm-album.json"}, FormatWave3MediaLyricsJSONDoc}, // DSL v2 batch 21
		{"nsf_awards_json", "research-health/nsf-awards", []string{"default.json", "awards-list.json", "award-single-parts.json"}, FormatWave3ScholarlyJSONDoc},
		{"confluence_public", "developer/confluence-public", []string{"api-v2-page.json", "rest-storage-body.json"}, formatWave2aJSONModeForTest},
		{"puppet_forge_json", "developer/ansible-puppet-forge", []string{"forgeapi-module.json", "forgeapi-sparse.json"}, FormatWave3DevInfraJSONDoc},
		{"artifact_hub_json", "developer/artifact-hub", []string{"default.json", "api-direct.json"}, FormatWave3DevInfraJSONDoc},
		{"bundlephobia_json", "developer/bundlephobia-packagephobia", []string{"default.json", "bundlephobia-page-twin.json", "bundlephobia-scoped-large.json"}, FormatWave3DevInfraJSONDoc},
		{"packagephobia_json", "developer/bundlephobia-packagephobia", []string{"packagephobia-api.json", "packagephobia-publish-only.json"}, FormatWave3DevInfraJSONDoc},
		// DSL v2 batch 25: both NWIS WaterML JSON and OGC API GeoJSON/collections run on usgs-water's dslV2 routes.
		{"usgs_water_json", "research-health/usgs-water", []string{"default.json", "nwis-site-multi.json", "nwis-truncated.json", "ogc-features.json", "ogc-collections.json", "ogc-single-collection.json"}, FormatWave2cScienceJSONDoc},
		// P5: only appdetails moved to dslV2; appreviews and ISteamNews stay on the Go mode.
		{"steam_store_json", "commerce-social/steam-store", []string{"default.json", "appdetails-api-free.json", "appdetails-computed-price.json", "appreviews.json", "appreviews-summary-only.json", "news.json"}, FormatWave3MediaLyricsJSONDoc}, // + DSL v2 batch 21
		// P9 version ordering / pagination.totalOnly: each mode dispatches to the adapter's dslV2 route for its API host.
		{"anaconda_json", "developer/lang-registry-pack", []string{"anaconda-api.json", "anaconda-page.json", "anaconda-prerelease-only.json", "anaconda-no-versions.json"}, FormatWave2dDevJSONDoc},
		{"winget_json", "developer/os-package-pack", []string{"winget-api.json", "winget-run-prerelease-only.json", "winget-version-field.json"}, FormatWave2dDevJSONDoc},
		{"mcp_registry_json", "developer/mcp-registry", []string{"default.json", "servers-many.json", "server-envelope.json"}, FormatWave2dDevJSONDoc},
		{"smithery_registry_json", "developer/mcp-directories", []string{"default.json", "servers-list.json", "server-detail.json"}, FormatWave2dDevJSONDoc},
		// DSL v2 batch 16: `formatDate` layout table (epoch auto-detect, range window); both AUR routes share one spec.
		{"aur_json", "developer/os-package-pack", []string{"aur-info-multi.json", "aur-info-single.json"}, FormatWave2dDevJSONDoc},
		// DSL v2 batch 23: the three libraries-io twin routes share one spec (search rows or a package page).
		{"libraries_io_json", "developer/libraries-io", []string{"default.json", "api-search.json", "npm-scoped.json", "pypi-pep440.json", "cargo-versions.json", "hex-ties.json", "search-many.json"}, FormatWave2dDevJSONDoc},
		// DSL v2 batch 17: both ORCID twin routes (pub.orcid.org record/person and orcid.org) share one spec.
		{"orcid_json", "research-health/orcid", []string{"record-rich.json", "record-given-family.json", "person-root.json", "id-only.json"}, FormatWave3ScholarlyJSONDoc},
		// DSL v2 batch 17: the api.spotify.com route (the oEmbed route was already dslV2).
		{"spotify_api_json", "commerce-social/spotify-web-api", []string{"api-track.json", "api-show.json", "api-episode.json"}, FormatWave3MediaLyricsJSONDoc},
		// DSL v2 batch 20: the five Discogs twin routes inherit one shared spec (P35).
		{"discogs_json", "commerce-social/discogs", []string{"default.json", "api-database-search.json", "api-label.json", "www-artist.json", "www-label.json", "www-master.json"}, FormatWave3MediaLyricsJSONDoc},
		{"open_icecat_json", "commerce-social/open-icecat", []string{"default.json", "api-gtin-rich.json", "api-icecat-id-minimal.json", "api-titled-short-desc.json"}, FormatWave3GTINIdentityJSONDoc},
		// DSL v2 batch 18: the WebLink DocView route (the folder listing stays on Go). Its links read the vdir / repo
		// route params, so the mode runs through the resolved twin.
		{"laserfiche_doc_json", "public-records/laserfiche-weblink", []string{"doc-rich.json", "doc-minimal.json", "doc-string-ids.json"}, legacyJSONModeViaTwinForTest},
		// The Opendatasoft records route; its title reads the datasetId route param.
		{"opendatasoft_records_json", "public-records/opendatasoft", []string{"records-ordered.json", "records-many.json", "records-empty.json", "records-geo-only.json"}, legacyJSONModeViaTwinForTest},
		// The three Typeform form-definition twin routes (one spec, no route params); typeform_html's rendererData
		// path calls the same spec.
		{"typeform_json", "commerce-social/public-forms", []string{"default.json", "twin-www-many-fields.json", "twin-api-titleless-fields.json", "twin-api-no-fields.json"}, FormatWave2dSportsMiscJSONDoc},
		// DSL v2 batch 19: the six headless-cms-delivery twin routes share one spec; the platform twin's
		// `json:headless_cms_doc` format mode runs through the same name.
		{"headless_cms_doc", "developer/headless-cms-delivery", []string{"contentful-entry.json", "contentful-slug-title.json", "storyblok-story.json", "builder-entry.json", "prismic-doc.json", "sanity-array.json", "strapi-v4.json", "strapi-v5.json"}, formatWave2aJSONModeForTest},
		// DSL v2 batch 20: the five research-repo-pack twin routes inherit one shared spec (P35); Zenodo and Dryad
		// are detected by URL or payload keys, so the mode runs with the fixture's request URL.
		{"research_repo_pack_json", "research-health/research-repo-pack", []string{"default.json", "zenodo-record.json", "zenodo-by-recid.json", "dryad-dataset.json", "dryad-by-keys.json", "osf-node.json", "osf-fallback-url.json", "figshare-fallbacks.json"}, FormatWave3ScholarlyJSONDoc},
		// DSL v2 batch 20: the four ncaa-espn twin routes inherit one shared spec (P35).
		{"ncaa_espn_json", "commerce-social/ncaa-espn", []string{"scoreboard.json", "scoreboard-many.json", "standings.json", "standings-no-teams.json", "core-league.json", "core-team.json", "ncaa-cas-entity.json"}, FormatWave2UpgradedJSONDoc},
		// DSL v2 batch 20: the four regulations-gov twin routes share one spec (wave2c law jsonMode).
		{"regulations_gov_json", "public-records/regulations-gov", []string{"default.json", "docket-single.json", "comment-single.json", "api-document-scalars.json", "api-list.json", "api-list-many.json", "api-list-empty.json"}, legacyJSONModeViaTwinForTest},
		// DSL v2 batch 21: the nine congress-gov twin routes inherit one shared spec (P35, wave2c law jsonMode).
		{"congress_gov_json", "public-records/congress-gov", []string{"default.json", "bill-senate-fallbacks.json", "bills-list.json", "bills-empty.json", "amendment.json", "member.json", "nomination.json", "committee.json", "summaries.json"}, legacyJSONModeViaTwinForTest},
		// DSL v2 batch 21: the three courtlistener twin routes (REST v4, opinion and docket pages) share one spec.
		{"courtlistener_v4_json", "public-records/courtlistener", []string{"default.json", "api-court.json", "cluster-citations.json", "docket.json", "opinion-html.json", "opinion-plain.json", "person.json", "search-list.json", "search-empty.json"}, legacyJSONModeViaTwinForTest},
		// DSL v2 batch 20: the four small-search twin routes (Nosto, Findify, Searchanise, Doofinder) share one spec.
		{"small_search", "commerce-social/small-search", []string{"default.json", "nosto-search.json", "nosto-data-products.json", "nosto-empty-query.json", "findify-search.json", "searchanise-no-query.json", "doofinder-search.json", "doofinder-v6-many.json"}, formatWave2aJSONModeForTest},
		// DSL v2 batch 22: the three bike-index twin routes share one spec.
		{"bike_index_json", "public-records/bike-index", []string{"default.json", "api-bike.json", "search.json", "search-empty.json", "search-many.json"}, formatWave2aJSONModeForTest},
		{"igdb_json", "commerce-social/igdb", []string{"default.json", "api-games-multi.json", "api-single-kept.json", "api-object.json", "api-many.json"}, FormatWave3MediaLyricsJSONDoc},
		{"setlist_fm_json", "commerce-social/setlist-lastfm", []string{"setlist-single.json", "setlist-many-songs.json", "setlist-search.json"}, FormatWave3MediaLyricsJSONDoc},
		{"apis_guru_json", "developer/apis-guru", []string{"metrics.json", "provider.json", "provider-many.json"}, FormatWave3DevInfraJSONDoc},
		// P7 autoColumns: both modes dispatch every shape to the adapter's dslV2 spec.
		{"treasury_fiscal_json", "finance/treasury-fiscal-data", []string{"default.json", "api-labels-truncated.json", "api-no-labels.json", "api-debt-to-penny.json", "canonical-summary.json"}, FormatWave2cMoneyJSONDoc},
		{"cms_data_json", "research-health/cms-data", []string{"default.json", "dataset-page.json", "datastore-query.json", "data-api-rows.json"}, FormatWave2cHealthTransportJSONDoc},
		{"opengov_json", "public-records/opengov-portals", []string{"api-reports.json", "api-dataset-object.json", "transparency-results-truncated.json"}, FormatWave3GovJSONDoc},
		{"coursedog_json", "public-records/coursedog", []string{"courses-list.json", "root-array.json", "self-object.json", "single-course.json"}, FormatWave3EduJSONDoc},
		// DSL v2 batch 2 (research-health)
		{"usda_nass_json", "research-health/usda-nass-fdc", []string{"nass-quickstats.json", "nass-no-commodity.json"}, wave2cEconFormatJSONDoc},
		{"dailymed_list_json", "research-health/dailymed", []string{"spls-list.json", "drugnames.json"}, FormatWave2cHealthTransportJSONDoc},
		{"medlineplus_connect_json", "research-health/medlineplus", []string{"connect-json.json", "connect-single.json"}, FormatWave2cHealthTransportJSONDoc},
		{"airnow_json", "research-health/airnow", []string{"default.json", "multi.json"}, FormatWave2cScienceJSONDoc},
		{"noaa_ncei_cdo_json", "research-health/noaa-ncei-cdo", []string{"default.json", "data-observations.json", "dataset-single.json"}, FormatWave2cScienceJSONDoc},
		{"yext_locator", "commerce-social/yext-locator", []string{"answers-modules.json"}, func(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
			return FormatWave2aJSONPublic(mode, raw, origURL, nil)
		}},
		// P11 line readers: CSV/TSV `delimited` header projection and `text.mode: lines | keyValue`.
		{"cisa_kev_csv", "developer/cisa-kev", []string{"csv-catalog.json", "csv-truncated.json", "csv-cve-filter-hit.json", "csv-cve-filter-miss.json"}, textModeForTest(FormatWave3SecurityIntelTextDoc)},
		{"security_txt_text", "developer/security-txt", []string{"default.json", "pgp-signed.json", "minimal-tel.json"}, textModeForTest(FormatWave3SecurityIntelTextDoc)},
		{"exploit_db_csv", "developer/exploit-db", []string{"csv-index.json", "csv-many.json", "csv-terminated.json"}, textModeForTest(FormatWave3SecurityIntelTextDoc)},
		{"everycrs_csv", "public-records/everycrsreport", []string{"reports-csv.json", "reports-csv-many.json", "reports-csv-title-only.json"}, textModeForTest(FormatWave3RegulatorsHealthTextDoc)},
		{"cms_hpt_txt", "research-health/cms-price-transparency", []string{"hpt-multi-location.json", "hpt-many-locations.json", "hpt-hospital-name.json"}, textModeForTest(FormatWave3RegulatorsHealthTextDoc)},
		{"javadoc_element_list_text", "developer/javadoc-dokka", []string{"element-list.json", "dokka-package-list.json", "package-list-plain.json"}, textModeForTest(FormatWave2dDevTextDoc)},
		{"opengtindb_text", "commerce-social/open-product-wikidata-gtin", []string{"default.json", "gtin-only.json", "name-invalid-gtin-field.json"}, textModeForTest(FormatWave3GTINIdentityTextDoc)},
		// Site-search widget companion modes (PRIMITIVES-RFC P10 policy).
		{"bloomreach_discovery", "commerce-social/bloomreach-discovery", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"constructor_io", "commerce-social/constructor-io", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"coveo", "developer/coveo", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"klevu", "commerce-social/klevu", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"algolia_search", "developer/algolia", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"searchspring_search", "commerce-social/searchspring", []string{"default.json"}, formatWave2aJSONModeForTest},
		{"bazaarvoice_reviews", "commerce-social/bazaarvoice", []string{"default.json", "reviews-shape.json"}, formatWave2aJSONModeForTest},
		{"powerreviews_reviews", "commerce-social/powerreviews", []string{"default.json", "reviews-shape.json", "slug-title.json"}, formatWave2aJSONModeForTest},
		{"yotpo_reviews", "commerce-social/yotpo", []string{"default.json", "reviews-shape.json"}, formatWave2aJSONModeForTest},
		{"okendo_reviews", "commerce-social/okendo", []string{"aggregate.json", "default.json", "store-reviews.json"}, formatWave2aJSONModeForTest},
		// DSL v2 batch 2 (security intel)
		{"first_epss_json", "developer/first-epss", []string{"default.json", "multi.json"}, FormatWave3SecurityIntelJSONDoc},
		{"cisa_kev_json", "developer/cisa-kev", []string{"default.json", "cve-filter.json"}, FormatWave3SecurityIntelJSONDoc},
		{"cert_transparency_json", "developer/certificate-transparency", []string{"default.json", "crt-sh.json"}, FormatWave3SecurityIntelJSONDoc},
		// HTML selection over a JSON string field (`source.json.htmlFragments`): both judge-me shapes.
		{"judgeme_reviews", "commerce-social/judge-me", []string{"default.json", "api-reviews-json.json", "widget-html-many.json", "widget-html-no-product.json", "widget-json-product-title.json"}, formatWave2aJSONModeForTest},
		// Root-array list and Weaknesses / Categories / Views objects (P7 pagination.returnedVar).
		{"mitre_cwe_json", "developer/mitre-cwe-capec", []string{"default.json", "cwe-list-root-array.json", "weakness-mitigations.json", "category-unnamed.json", "view-definition-page.json"}, FormatWave3SecurityIntelJSONDoc},
		// P12 XML tree (`source.xml.mode: tree`): text modes dispatch to the adapter's XML dslV2 route.
		{"medlineplus_xml", "research-health/medlineplus", []string{"default.json", "search-many-truncated.json", "search-no-term.json"}, func(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
			return FormatWave2cHealthTransportTextDoc(mode, string(raw), params, origURL)
		}},
		{"dblp_xml", "research-health/dblp", []string{"rec-inproceedings-xml.json", "rec-multi-xml.json"}, func(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
			return FormatWave3ScholarlyTextDoc(mode, string(raw), params, origURL)
		}},
		// DSL v2 batch 3: wave2c IP / archives twins (every route of the adapter now runs its dslV2 spec).
		{"uspto_tsdr_json", "public-records/uspto-tsdr", []string{"default.json", "multi.json", "serial-only.json", "statusview-invalid-serial.json"}, FormatWave2cIpArchivesJSONDoc},
		{"national_archives_json", "public-records/national-archives", []string{"api-default.json", "api-search-multi.json", "api-single-no-title.json", "direct-record.json"}, FormatWave2cIpArchivesJSONDoc},
		{"dpla_json", "public-records/dpla", []string{"default.json", "item-page-item-object.json", "multi.json"}, FormatWave2cIpArchivesJSONDoc},
		{"uspto_patentsview_json", "public-records/uspto-patentsview", []string{"patentsview-api-single.json", "patentsview-api-multi.json", "default.json", "patents-page-multi-application.json"}, FormatWave2cIpArchivesJSONDoc},
		{"smithsonian_open_access_json", "public-records/smithsonian-open-access", []string{"content.json", "object-page-default.json", "multi.json"}, FormatWave2cIpArchivesJSONDoc},
		// DSL v2 batch 5 (RECLASSIFY batch 2, rest): wave3 dev-infra and regulators twins.
		{"gerrit_json", "developer/gerrit", []string{"default.json", "changes-list.json", "change-detail-sparse.json"}, textModeForTest(FormatWave3DevInfraTextDoc)},
		{"wordpress_plugin_json", "developer/wordpress-org-plugins", []string{"plugin-info-api.json", "plugin-info-short.json"}, FormatWave3DevInfraJSONDoc},
		{"endoflife_json", "developer/endoflife-date", []string{"default.json", "api-v1-product.json", "api-product-json.json"}, FormatWave3DevInfraJSONDoc},
		{"healthcare_marketplace_json", "research-health/healthcare-gov-marketplace", []string{"default.json", "plans-many.json", "plan-detail.json", "states.json", "counties.json"}, FormatWave3RegulatorsHealthJSONDoc},
		{"carrier_tracking_json", "commerce-social/carrier-tracking-official", []string{"default.json", "ups-track.json", "fedex-track.json", "usps-no-events.json"}, FormatWave3RegulatorsHealthJSONDoc},
		{"gao_rss_xml", "public-records/gao-reports", []string{"rss-feed.json"}, textModeForTest(FormatWave3RegulatorsHealthTextDoc)},
		{"cbo_rss_xml", "public-records/cbo", []string{"default.json", "atom-feed.json"}, textModeForTest(FormatWave3RegulatorsHealthTextDoc)},
		// DSL v2 batch 6 (RECLASSIFY batch 3): wave2c money / elections / contracts twins.
		{"fec_json", "public-records/fec", []string{"default.json", "committee.json", "api-candidates-search.json", "api-candidate-district.json", "api-canonical.json"}, FormatWave2cMoneyJSONDoc},
		{"senate_lda_json", "public-records/senate-lda", []string{"default.json", "filing-registrant-only.json", "api-filings-list.json", "api-filing-detail.json"}, FormatWave2cMoneyJSONDoc},
		{"sam_gov_json", "public-records/sam-gov", []string{"api-opportunities.json", "api-prod-opportunities.json", "api-entity-information.json", "api-prod-entity-information.json"}, FormatWave2cMoneyJSONDoc},
		{"grants_gov_json", "public-records/grants-gov", []string{"api-fetch-opportunity.json"}, FormatWave2cMoneyJSONDoc},
		{"fpds_sam_awards_json", "public-records/fpds-sam-contract-awards", []string{"sam-awards-summary.json", "sam-awards-data.json"}, FormatWave2cMoneyJSONDoc},
		{"propublica_nonprofit_json", "public-records/propublica-nonprofits", []string{"default.json", "api-organization.json", "api-short-ein.json"}, FormatWave2cMoneyJSONDoc},
		{"irs_teos_json", "public-records/irs-teos", []string{"default.json", "all-search.json"}, FormatWave2cMoneyJSONDoc},
		{"opencorporates_json", "public-records/opencorporates", []string{"api-company.json"}, FormatWave2cMoneyJSONDoc},
		{"state_sos_json", "public-records/state-sos-business", []string{"api-records.json"}, FormatWave2cMoneyJSONDoc},
		// PRIMITIVES-RFC P14-P17 small primitives: RSS CVE lists (findAll), case-insensitive feed keys,
		// headingTemplate store catalogs.
		{"cisa_advisories_rss", "developer/cisa-advisories-ics", []string{"default.json", "rss-feed.json", "rss-untitled-channel.json"}, textModeForTest(FormatWave3SecurityIntelTextDoc)},
		{"exploit_db_rss", "developer/exploit-db", []string{"rss-feed.json", "rss-untitled-channel.json"}, textModeForTest(FormatWave3SecurityIntelTextDoc)},
		{"paylocity_feed", "jobs/ukg-paylocity-dover", []string{"feed-array.json", "feed-board.json"}, func(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
			tm, ok := ResolveDeclarativeTwin(origURL)
			if !ok {
				tm = &DeclarativeTwinMatch{origURL: origURL}
			}
			return tm.formatJSONBytesTwin(raw, DeclarativeExtractSpec{JSONMode: mode})
		}},
		{"shopify_filter_apps_json", "commerce-social/shopify-filter-apps", []string{"default.json", "globo-filters.json"}, FormatWave3StoreAddonsJSONDoc},
		{"rebuy_searchanise_json", "commerce-social/rebuy-searchanise", []string{"default.json", "rebuy-data.json", "rebuy-products.json"}, FormatWave3StoreAddonsJSONDoc},
		// DSL v2 batch 7 (RECLASSIFY batch 4): wave3 local-government JSON twins.
		{"civicclerk_json", "public-records/civicclerk", []string{"api-event-single.json", "api-events-capped.json", "api-events-list.json"}, FormatWave3GovJSONDoc},
		{"tyler_energov_json", "public-records/tyler-energov", []string{"api-entities.json", "api-result-entities.json", "api-result-single.json", "api-results.json", "api-single-object.json"}, FormatWave3GovJSONDoc},
		{"arcgis_hub_json", "public-records/arcgis-hub", []string{"default.json", "search-geojson-capped.json", "search-geojson-multi.json", "v3-dataset-single.json", "v3-datasets-list.json"}, FormatWave3GovJSONDoc},
		{"junar_tyler_json", "public-records/junar-tyler-data", []string{"catalog-results.json", "catalog-single-result.json", "datastream-guid-only.json", "datastream-single.json"}, FormatWave3GovJSONDoc},
		// DSL v2 batch 8: wave2d / wave3 jobs twins (PRIMITIVES-RFC P19-P22). Modes whose specs read route params
		// (cluster, slug, host, jobId) run through the resolved twin, as the runtime does.
		{"paycom_json", "jobs/midmarket-career-portals", []string{"paycom-com-root-array.json", "paycom-net-envelope.json"}, FormatWave2dJobsJSONDoc},
		{"adp_wfn_json", "jobs/midmarket-career-portals", []string{"default.json", "adp-address-location.json"}, FormatWave2dJobsJSONDoc},
		{"eightfold_job_json", "jobs/enterprise-ats-full", []string{"default.json", "eightfold-job-api-flat.json", "eightfold-job-page-envelope.json"}, legacyJSONModeViaTwinForTest},
		{"eightfold_board_json", "jobs/enterprise-ats-full", []string{"eightfold-board-api.json", "eightfold-board-domain.json", "eightfold-board-tenant.json"}, legacyJSONModeViaTwinForTest},
		{"neogov_json", "jobs/neogov", []string{"json-envelope.json", "json-root-array.json"}, FormatWave3JobsPublicJSONDoc},
		{"bullhorn_joborder_json", "jobs/bullhorn-career-portal", []string{"default.json", "joborder-entity.json", "joborder-search-mixed.json"}, legacyJSONModeViaTwinForTest},
		{"staffing_ats_json", "jobs/staffing-ats-pack", []string{"ceipal-root-array.json", "crelate-api.json", "jobdiva-nested.json"}, FormatWave3JobsPublicJSONDoc},
		{"manatal_jobs_json", "jobs/smb-ats-full", []string{"default.json", "manatal-board-no-org.json", "manatal-board-slug.json", "manatal-detail.json"}, legacyJSONModeViaTwinForTest},
		{"smb_ats_json", "jobs/smb-ats-full", []string{"freshteam-json.json", "zoho-json.json"}, FormatWave3JobsPublicJSONDoc},
		// DSL v2 batch 24: transitland REST API route (first dslV2 route of transitland-gtfs).
		{"transitland_json", "public-records/transitland-gtfs", []string{"api-routes.json", "api-stops-single.json", "api-feeds-many.json", "api-agencies.json", "api-feed-versions.json", "api-operators.json"}, FormatWave2cHealthTransportJSONDoc},
		// DSL v2 batch 25: urlSlugTitle, formatDate communityPassThrough, unnest.keepParent, preferWhere when/fallbackFirst.
		{"khoros_message", "developer/khoros-lithium", []string{"api-message-detail.json", "messages-list.json"}, formatWave2aJSONModeForTest},
		{"townnews_blox_json", "commerce-social/townnews-blox", []string{"twin-article.json", "twin-assets-list.json"}, formatWave2aJSONModeForTest},
		{"fediverse_pack_json", "commerce-social/fediverse-pack", []string{"default.json", "api-notes-renote.json", "activitypub-thread.json"}, legacyJSONModeViaTwinForTest},
		{"fmcsa_safer_json", "public-records/fmcsa-safer", []string{"default.json", "api-carriers-list.json", "api-direct-carrier.json"}, FormatWave2cHealthTransportJSONDoc},
		{"nppes_npi_json", "research-health/nppes-npi", []string{"default.json", "api-providers-multi.json"}, FormatWave2cHealthTransportJSONDoc},
		// DSL v2 batch 26: sort (`semverCore`, `order`, `paths`, `when`, `pattern`, `plainMaxChars`), `reverse`, `pinFirst`.
		{"deps_dev_json", "developer/deps-dev", []string{"default.json", "version-detail.json", "npm-scoped-fallback-stable.json", "pypi-only-prerelease.json", "cargo-all-deprecated.json"}, FormatWave2dDevJSONDoc},
		{"snapcraft_json", "developer/os-package-pack", []string{"snapcraft-api-channels.json", "snapcraft-no-channels.json"}, FormatWave2dDevJSONDoc},
		{"chocolatey_xml", "developer/os-package-pack", []string{"chocolatey-odata-feed.json", "chocolatey-single-entry-no-id.json"}, textModeForTest(FormatWave2dDevTextDoc)},
		{"repology_json", "developer/repology", []string{"default.json", "api-status-ranks-and-cap.json"}, FormatWave2dDevJSONDoc},
		// DSL v2 batch 27: wave2d RSS/Atom XML tree feeds, Kaggle API v1 JSON, Medium anti-XSSI JSON, and Ghost Content API JSON.
		{"edge_cloud_changelog_xml", "developer/edge-cloud-changelogs", []string{"default.json", "cloudflare-changelog-upgrade.json", "vercel-atom.json", "vercel-changelog-upgrade.json", "netlify-feed.json", "netlify-changelog-upgrade.json"}, textModeForTest(FormatWave2dDevTextDoc)},
		{"kaggle_json", "developer/kaggle", []string{"default.json", "datasets-list.json", "dataset-page-upgrade.json"}, FormatWave2dDevJSONDoc},
		{"newsletter_ghost_json", "commerce-social/newsletter-archives", []string{"ghost-api-single.json", "ghost-api-list.json"}, FormatWave2dMediaVideoJSONDoc},
		{"newsletter_rss_xml", "commerce-social/newsletter-archives", []string{"default.json", "beehiiv-rss-host.json", "beehiiv-subdomain-feed.json", "buttondown-rss.json", "ghost-io-rss.json"}, textModeForTest(FormatWave2dMediaVideoTextDoc)},
		{"npr_pbs_rss_xml", "commerce-social/npr-pbs", []string{"default.json", "pbs-newshour-rss.json"}, textModeForTest(FormatWave2dMediaVideoTextDoc)},
		{"newswire_rss_xml", "commerce-social/newswire-pack", []string{"default.json"}, textModeForTest(FormatWave2dMediaVideoTextDoc)},
		{"medium_json", "commerce-social/medium", []string{"default.json", "post-shortlink-xssi.json", "article-slug-xssi.json"}, FormatWave2dMediaVideoJSONDoc},
		{"medium_xssi_json", "commerce-social/medium", []string{"default.json", "post-shortlink-xssi.json", "article-slug-xssi.json"}, textModeForTest(FormatWave2dMediaVideoTextDoc)},
		{"medium_rss_xml", "commerce-social/medium", []string{"feed-rss.json"}, textModeForTest(FormatWave2dMediaVideoTextDoc)},
		// DSL v2 batch 28: SectionSpec.limitVar (statuspage_v2, status_page_pack) + stamped_loox_junip_reviews + vanilla_forums.
		{"statuspage_v2", "developer/atlassian-statuspage", []string{"summary-active-resolved.json", "summary-budget-cap.json"}, formatWave2aJSONModeForTest},
		{"status_page_pack", "developer/status-page-pack", []string{"default.json", "betterstack-index.json", "cachet-incidents.json", "cachet-status.json", "instatus-summary.json", "statusio-status.json"}, formatWave2aJSONModeForTest},
		{"stamped_loox_junip_reviews", "commerce-social/stamped-loox-junip", []string{"default.json", "junip-display-settings.json", "junip-product-reviews.json", "junip-product-summary.json", "loox-bottomline.json", "loox-product-reviews.json"}, formatWave2aJSONModeForTest},
		{"vanilla_forums", "commerce-social/vanilla-forums", []string{"default.json", "discussion-direct-md.json", "discussions-list.json"}, formatWave2aJSONModeForTest},
		// DSL v2 batch 29: Wave 2A/2B/2D pure-data twin migrations (zero new primitives).
		{"changelog_roadmap_json", "developer/changelog-roadmap-pack", []string{"changelog-releases.json", "updates-root-array.json"}, formatWave2aJSONModeForTest},
		{"dealer_locator_pack", "commerce-social/dealer-locator-pack", []string{"default.json", "metalocator-root-array.json", "storepoint-data-locations.json"}, formatWave2aJSONModeForTest},
		{"trailforks_api_json", "commerce-social/trailforks-mtb-project", []string{"api-trail-return-envelope.json", "api-trails-list.json", "default.json"}, formatWave2aJSONModeForTest},
		{"arc_xp_ans", "commerce-social/arc-xp", []string{"ans-content-fetch.json", "ans-global-content-wrap.json"}, formatWave2aJSONModeForTest},
		{"strava_segments_json", "commerce-social/strava-segments", []string{"api-segment-detail.json"}, FormatWave2dSportsMiscJSONDoc},
		{"eventbrite_json", "commerce-social/eventbrite", []string{"api-events-list.json", "event-page-twin.json"}, FormatWave2dLocalJSONDoc},
		{"google_places_json", "commerce-social/google-places", []string{"default.json", "places-search-text.json"}, FormatWave2dLocalJSONDoc},
		{"foursquare_places_json", "commerce-social/foursquare-places", []string{"default.json", "place-detail.json", "place-tips-array.json"}, FormatWave2dLocalJSONDoc},
		{"yelp_fusion_json", "commerce-social/yelp-fusion", []string{"business-detail.json", "business-reviews.json", "default.json"}, FormatWave2dLocalJSONDoc},
		// DSL v2 batch 30: Wave 2D & Wave 2C JSON twins (zero new primitives; 6 more adapters 100% pure-data).
		{"ticketmaster_json", "commerce-social/ticketmaster-discovery", []string{"attractions-list.json", "default.json", "event-single.json", "venues-list.json"}, FormatWave2dLocalJSONDoc},
		{"hud_user_json", "public-records/hud-fhfa", []string{"hud-fmr-basicdata.json", "hud-fmr-single.json", "hud-states.json"}, FormatWave2dLocalJSONDoc},
		{"fhfa_hpi_json", "public-records/hud-fhfa", []string{"fhfa-hpi-json.json"}, FormatWave2dLocalJSONDoc},
		{"mlb_statsapi_json", "commerce-social/mlb-statsapi", []string{"default.json", "game-linescore.json", "player-single.json", "standings.json", "teams-list.json"}, FormatWave2dSportsMiscJSONDoc},
		{"bls_json", "public-records/bls", []string{"default.json", "v2-catalog-multi.json"}, wave2cEconFormatJSONDoc},
		{"usda_fdc_json", "research-health/usda-nass-fdc", []string{"default.json", "fdc-list-array.json", "fdc-search.json"}, wave2cEconFormatJSONDoc},
		{"rxnorm_json", "research-health/rxnorm-rxnav", []string{"approximate-term.json", "default.json", "drugs-group.json", "rxcui-lookup.json"}, FormatWave2cHealthTransportJSONDoc},
		{"fueleconomy_json", "public-records/epa-fueleconomy", []string{"default.json", "menu-array.json", "menu-single.json"}, FormatWave2cHealthTransportJSONDoc},
		{"noaa_tides_json", "research-health/noaa-tides-currents", []string{"datagetter-predictions.json", "default.json", "mdapi-station.json", "stationhome-stations.json"}, FormatWave2cScienceJSONDoc},
		{"nps_json", "public-records/nps", []string{"api-parks-multi.json", "default.json"}, FormatWave2cScienceJSONDoc},
		// DSL v2 batch 31: Wave 2C & Wave 3 JSON twins (zero new primitives; 9 more adapters 100% pure-data).
		{"epa_envirofacts_json", "research-health/epa-envirofacts-echo", []string{"default.json", "echo-facilities.json", "echo-facility-info.json", "enviro-efservice.json"}, FormatWave2cScienceJSONDoc},
		{"fema_openfema_json", "public-records/fema-openfema", []string{"default.json", "generic-dataset.json"}, FormatWave2cScienceJSONDoc},
		{"ridb_json", "public-records/recreation-gov-ridb", []string{"api-facilities-list.json", "default.json"}, FormatWave2cScienceJSONDoc},
		{"usfs_blm_trails_json", "public-records/usfs-blm-trails", []string{"blm-query-single.json", "default.json", "layer-fields.json", "service-layers.json"}, FormatWave2cScienceJSONDoc},
		{"nasa_apis_json", "research-health/nasa-apis", []string{"apod-array.json", "apod-single.json", "default.json", "epic-array.json", "images-search.json"}, FormatWave2cScienceJSONDoc},
		{"vendor_csaf_json", "developer/vendor-csaf", []string{"advisory-no-vulns.json", "default.json", "provider-metadata.json"}, FormatWave3SecurityIntelJSONDoc},
		{"tvmaze_json", "commerce-social/tvmaze", []string{"api-search-shows.json", "api-show-episodes.json", "default.json"}, FormatWave3MediaLyricsJSONDoc},
		{"youtube_data_api_json", "commerce-social/youtube-data-api", []string{"channel-single.json", "default.json", "search-multi.json"}, FormatWave3SocialCreatorJSONDoc},
		{"tumblr_api_json", "commerce-social/tumblr", []string{"api-blog-posts.json", "api-single-npf.json"}, FormatWave3SocialCreatorJSONDoc},
		{"beehiiv_api_json", "commerce-social/substack-notes-beehiiv", []string{"beehiiv-post.json", "beehiiv-posts.json"}, FormatWave3SocialCreatorJSONDoc},
		// DSL v2 batch 32: Wave 2D retail JSON + Google Shopping XML, Socrata (BTS/CDC), EIA, Opendatasoft dataset, and Wave 3 trade twins (zero new primitives; 10 more adapters 100% pure-data).
		{"google_shopping_feed_xml", "commerce-social/google-shopping-feed", []string{"atom-feed-sale.json", "default.json"}, textModeForTest(FormatWave2dRetailTextDoc)},
		{"bestbuy_json", "commerce-social/bestbuy", []string{"api-products-list.json", "default.json", "simple-envelope.json"}, FormatWave2dRetailJSONDoc},
		{"walmart_json", "commerce-social/walmart", []string{"api-items-list.json", "default.json"}, FormatWave2dRetailJSONDoc},
		{"ebay_json", "commerce-social/ebay", []string{"api-search-summaries.json", "default.json"}, FormatWave2dRetailJSONDoc},
		{"etsy_json", "commerce-social/etsy", []string{"api-listings-list.json", "default.json"}, FormatWave2dRetailJSONDoc},
		{"kroger_json", "commerce-social/kroger", []string{"api-products-list.json", "api-products-single-in-array.json", "default.json"}, FormatWave2dRetailJSONDoc},
		{"bts_transtats_json", "public-records/bts-transtats", []string{"catalog-v1.json", "d-view-route.json", "default.json", "resource-rows.json"}, FormatWave2cHealthTransportJSONDoc},
		{"cdc_healthdata_json", "research-health/cdc-wonder-healthdata", []string{"catalog-v1.json", "d-view-route.json", "default.json", "resource-rows.json"}, FormatWave2cHealthTransportJSONDoc},
		{"eia_json", "public-records/eia", []string{"data-slug-and-extra-cols.json", "default.json", "routes-list.json"}, wave2cEconFormatJSONDoc},
		{"opendatasoft_dataset_json", "public-records/opendatasoft", []string{"api-dataset-direct.json", "catalog-datasets-list.json", "default.json"}, FormatRound2JSONDoc},
		{"cbp_cross_json", "public-records/cbp-cross-rulings", []string{"default.json", "root-array.json", "search-rulings-list.json"}, FormatWave3TradeJSONDoc},
		{"trade_gov_csl_json", "public-records/trade-gov-csl", []string{"default.json", "search-by-name-multi.json"}, FormatWave3TradeJSONDoc},
		// DSL v2 batch 33: Wave 3 regulators, media, social, scholarly & GTIN JSON twins (20 twin routes across 10 adapters).
		{"dol_enforcement_json", "public-records/dol-enforcement", []string{"default.json", "osha-multi-penalties.json", "root-array.json"}, FormatWave3RegulatorsJSONDoc},
		{"tmdb_json", "commerce-social/tmdb", []string{"api-search-results.json", "api-tv-collection-parts.json", "default.json"}, FormatWave3MediaLyricsJSONDoc},
		{"farcaster_hub_json", "commerce-social/farcaster-hub", []string{"default.json", "hubble-single-cast.json", "neynar-casts-multi.json"}, FormatWave3SocialCreatorJSONDoc},
		{"product_hunt_json", "commerce-social/product-hunt", []string{"default.json", "posts-multi-nodes.json", "single-post-direct.json"}, FormatWave3SocialCreatorJSONDoc},
		{"semantic_scholar_json", "research-health/semantic-scholar", []string{"default.json", "paper-search-list.json", "www-author-profile.json", "www-paper-detail.json"}, FormatWave3ScholarlyJSONDoc},
		{"unpaywall_json", "research-health/unpaywall", []string{"default.json", "doi-oa-locations.json", "search-results.json"}, FormatWave3ScholarlyJSONDoc},
		{"core_ac_json", "research-health/core-ac", []string{"default.json", "search-works.json", "works-page-fulltext.json"}, FormatWave3ScholarlyJSONDoc},
		{"nasa_ads_json", "research-health/nasa-ads", []string{"default.json", "search-multi.json", "ui-abs-single.json"}, FormatWave3ScholarlyJSONDoc},
		{"gs1_us_json", "commerce-social/gs1-us-datahub", []string{"company-only.json", "default.json", "gtins-multi-list.json"}, FormatWave3GTINIdentityJSONDoc},
		{"upcitemdb_json", "commerce-social/upcitemdb-barcodelookup", []string{"default.json", "upcitemdb-v1-single-bound.json"}, FormatWave3GTINIdentityJSONDoc},
		{"barcodelookup_json", "commerce-social/upcitemdb-barcodelookup", []string{"barcodelookup-products.json"}, FormatWave3GTINIdentityJSONDoc},
		// DSL v2 batch 34: Wave 3 regulators, health, scholarly, GTIN, media, security & developer JSON twins (20 twin routes across 12 adapters).
		{"fcc_uls_json", "public-records/fcc-uls", []string{"catalog-v1.json", "default.json", "license-view.json", "multi.json", "plain-fields.json", "view-metadata.json"}, FormatWave3RegulatorsJSONDoc},
		{"medicaid_nadac_json", "research-health/medicaid-nadac", []string{"api-datastore-nadac.json", "api-datastore.json", "api-metastore.json", "default.json"}, FormatWave3RegulatorsHealthJSONDoc},
		{"sba_dkan_json", "finance/sba-dsbs-loans", []string{"api-datastore.json", "default.json"}, FormatWave3RegulatorsHealthJSONDoc},
		{"ror_json", "research-health/ror", []string{"default.json", "page-twin.json", "search-items.json"}, FormatWave3ScholarlyJSONDoc},
		{"nih_reporter_json", "research-health/nih-reporter", []string{"api-search.json", "default.json"}, FormatWave3ScholarlyJSONDoc},
		{"doe_osti_json", "research-health/doe-osti", []string{"api-record.json", "api-search-multi.json", "default.json"}, FormatWave3ScholarlyJSONDoc},
		{"wikidata_gtin_sparql_json", "commerce-social/open-product-wikidata-gtin", []string{"sparql-bindings.json", "sparql-single.json"}, FormatWave3GTINIdentityJSONDoc},
		{"fcc_test_report_json", "public-records/fcc-test-report", []string{"eas-grants.json", "eas-single.json"}, FormatWave3GTINIdentityJSONDoc},
		{"musicbrainz_json", "commerce-social/musicbrainz-coverart", []string{"mb-release-tracks.json", "mb-search-artists.json"}, FormatWave3MediaLyricsJSONDoc},
		{"podcast_index_json", "commerce-social/podcast-index", []string{"default.json", "episodes-list.json", "podcast-page-twin.json"}, FormatWave3MediaLyricsJSONDoc},
		{"cve_org_json", "developer/cve-org", []string{"default.json"}, FormatWave3SecurityIntelJSONDoc},
		{"bosch_ebike_error_code_json", "developer/bosch-ebike-help", []string{"default.json"}, FormatBoschEbikeErrorCodeJSONDoc},
		// DSL v2 batch 35: delimited CSV/RDB, Atom/SPL XML, and JSON twins (21 twin routes across 12 adapters).
		{"ifixit_json", "developer/ifixit", []string{"default.json", "wiki-category.json"}, FormatWave3CyclingComponentsJSONDoc},
		{"threads_api_json", "commerce-social/threads-api", []string{"default.json", "threads-list.json", "threads-post.json"}, FormatWave3SocialCreatorJSONDoc},
		{"lemmy_json", "commerce-social/lemmy", []string{"api-community.json", "api-post.json", "comments-list.json", "community-view.json", "default.json"}, FormatWave3CommunityJSONDoc},
		{"openstreetmap_json", "public-records/openstreetmap", []string{"default.json", "nominatim-reverse.json", "overpass-elements.json"}, FormatWave2cScienceJSONDoc},
		{"weather_gov_json", "research-health/weather-gov", []string{"alerts-active.json", "alerts-empty.json", "default.json", "gridpoint-forecast.json", "station-observation.json"}, FormatWave2cScienceJSONDoc},
		{"nhl_api_json", "commerce-social/nhl-api", []string{"club-stats.json", "default.json", "gamecenter-landing.json", "schedule-week.json"}, FormatWave2dSportsMiscJSONDoc},
		{"shopify_storefront_graphql_json", "commerce-social/shopify-storefront-graphql", []string{"catalog-collection.json", "default.json"}, FormatRound2JSONDoc},
		{"public_share_csv", "commerce-social/public-share-links", []string{"default.json", "gviz-csv-direct.json"}, textModeForTest(FormatWave2dSportsMiscTextDoc)},
		{"usgs_water_rdb", "research-health/usgs-water", []string{"nwis-rdb-multi.json", "nwis-rdb-site.json"}, textModeForTest(FormatWave2cScienceTextDoc)},
		{"fhfa_hpi_csv", "public-records/hud-fhfa", []string{"default.json", "fhfa-hpi-master-csv.json"}, textModeForTest(FormatWave2dLocalTextDoc)},
		{"fpds_atom_xml", "public-records/fpds-sam-contract-awards", []string{"default.json", "multi-entry.json", "search-do-q.json", "search-do-s.json"}, textModeForTest(FormatWave2cMoneyTextDoc)},
		{"dailymed_spl_xml", "research-health/dailymed", []string{"default.json", "spl-direct-xml.json"}, textModeForTest(FormatWave2cHealthTransportTextDoc)},
		// DSL v2 batch 36: tupleRows, parseJsonFields, raw TSV delimited options, autoColumns.labelField/keepEmptyValues, and recordTypes objects/steps (22 twin routes across 11 adapters).
		{"dkan_metastore_json", "public-records/dkan", []string{"dataset-page.json", "metastore-items.json"}, FormatRound2JSONDoc},
		{"dkan_datastore_json", "public-records/dkan", []string{"default.json"}, legacyJSONModeViaTwinForTest},
		{"laserfiche_folder_json", "public-records/laserfiche-weblink", []string{"default.json"}, legacyJSONModeViaTwinForTest},
		{"rdap_bootstrap_json", "developer/rdap", []string{"bootstrap-dns.json", "bootstrap-ipv4.json"}, FormatWave3SecurityIntelJSONDoc},
		{"rdap_json", "developer/rdap", []string{"default.json", "rdap-subpath.json"}, FormatWave3SecurityIntelJSONDoc},
		{"census_json", "public-records/census", []string{"catalog.json", "default.json", "variables.json"}, wave2cEconFormatJSONDoc},
		{"nasdaq_data_link_json", "finance/nasdaq-data-link", []string{"datatable.json", "default.json"}, FormatWave3FinanceJSONDoc},
		{"finra_brokercheck_json", "finance/finra-brokercheck", []string{"api-search.json", "default.json", "firm-summary.json"}, legacyJSONModeViaTwinForTest},
		{"imdb_datasets_tsv", "commerce-social/imdb-datasets", []string{"default.json"}, textModeForTest(FormatWave3MediaLyricsTextDoc)},
		{"state_legislatures_json", "public-records/state-legislatures", []string{"default.json", "legiscan-bill.json", "legiscan-masterlist.json", "legiscan-search.json", "openstates-jurisdiction.json", "openstates-list.json"}, legacyJSONModeViaTwinForTest},
		{"hathitrust_json", "public-records/hathitrust", []string{"default.json", "record-page.json"}, FormatWave2cIpArchivesJSONDoc},
		{"runsignup_json", "commerce-social/runsignup", []string{"default.json", "races-list.json"}, FormatWave3CommunityJSONDoc},
		{"bikereg_json", "commerce-social/bikereg-usacycling", []string{"default.json"}, FormatWave3CommunityJSONDoc},
		// DSL v2 batch 37: html_document cleanPreset, treeText, map recordTypes, stopWhere/includeParent/keepLast,
		// XML ancestorFields, and delimited preamble headers (23 twin routes across 14 adapters).
		{"html_document", "public-records/eur-lex", []string{"default.json"}, legacyTextModeViaTwinForTest},
		{"html_document", "developer/ietf-rfc", []string{"default.json"}, legacyTextModeViaTwinForTest},
		{"html_document", "public-records/us-cfr-govinfo", []string{"default.json"}, legacyTextModeViaTwinForTest},
		{"jira_public_json", "developer/jira-public", []string{"default.json", "jira-v3-adf.json"}, FormatWave3DevInfraJSONDoc},
		{"hubspot_hubdb_json", "developer/hubspot-cms", []string{"hubdb-rows.json"}, formatWave2aJSONModeForTest},
		{"ffiec_cdr_json", "finance/ffiec-cdr", []string{"ffiec-objects.json", "ffiec-periods.json", "ffiec-record.json"}, FormatWave3FinanceJSONDoc},
		{"boarddocs_text", "public-records/boarddocs", []string{"twin-html.json", "twin-json.json", "twin-xml.json"}, textModeForTest(FormatWave3GovTextDoc)},
		{"nostr_relay_json", "commerce-social/nostr-relays", []string{"default.json", "nip11-only.json"}, FormatWave3SocialCreatorJSONDoc},
		{"ecfr_api_json", "public-records/ecfr", []string{"agencies.json", "default.json", "search.json", "structure.json", "titles.json", "versions.json"}, legacyJSONModeViaTwinForTest},
		{"loc_gov_json", "public-records/loc-gov", []string{"collection.json", "default.json"}, FormatWave2cIpArchivesJSONDoc},
		{"chronicling_america_json", "public-records/chronicling-america", []string{"collection.json", "default.json", "legacy-newspapers.json"}, FormatWave2cIpArchivesJSONDoc},
		{"nuget_registration", "developer/nuget-gallery", []string{"catalog-pages.json", "default.json", "versioned.json"}, legacyJSONModeViaTwinForTest},
		{"kml_placemarks", "commerce-social/google-my-maps-kml", []string{"default.json"}, legacyTextModeViaTwinForTest},
		{"fed_h15_csv", "finance/fed-h15-datadownload", []string{"default.json", "multi-series.json"}, textModeForTest(FormatWave3FinanceTextDoc)},
	}
	for _, tc := range cases {
		if !IsCompiledInFormatterID("legacy/" + tc.mode) {
			t.Errorf("legacy/%s is no longer a compiled-in formatter; packs that name it would be rejected", tc.mode)
		}
		for _, fxName := range tc.fixtures {
			raw, err := os.ReadFile(filepath.Join("adapters", tc.adapterDir, "fixtures", fxName))
			if err != nil {
				t.Fatal(err)
			}
			var fx struct {
				InputURL          string `json:"inputUrl"`
				MockPayload       string `json:"mockPayload"`
				AllowPageKeyTwins *bool  `json:"allowPageKeyTwins"`
			}
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatal(err)
			}
			tm, ok := ResolveDeclarativeTwinWithOptions(fx.InputURL, DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
			if !ok {
				t.Fatalf("%s/%s: twin not resolved", tc.adapterDir, fxName)
			}
			want, okWant := tm.Format(fx.MockPayload)
			got, okGot := tc.format(tc.mode, []byte(fx.MockPayload), nil, fx.InputURL)
			if !okWant || !okGot || !reflect.DeepEqual(want, got) {
				t.Errorf("%s on %s/%s: mode output differs from the adapter's dslV2 route (okWant=%v okGot=%v)", tc.mode, tc.adapterDir, fxName, okWant, okGot)
			}
		}
		if _, ok := tc.format(tc.mode, []byte(`{"error":"not found"}`), nil, "https://example.com/"); ok {
			t.Errorf("%s accepted an error envelope", tc.mode)
		}
	}

	// HTML modes migrated to `mode: dsl_v2` htmlRoutes: the name stays registered and dispatches to the route.
	htmlCases := []struct {
		mode, adapterDir string
		fixtures         []string
	}{
		// DSL v2 batch 4 (RECLASSIFY batch 2): wave3 regulators / health and dev-infra doc pages.
		{"gao_reports_html", "public-records/gao-reports", []string{"default.json"}},
		{"cbo_html", "public-records/cbo", []string{"publication-html.json"}},
		{"everycrs_html", "public-records/everycrsreport", []string{"report-html.json"}},
		{"gov_wp_newsroom_html", "public-records/gov-wordpress-newsrooms", []string{"newsroom-post-html.json"}},
		{"gsa_site_scanning_html", "public-records/gsa-site-scanning", []string{"portal-docs-html.json"}},
		{"usps_docs_html", "public-records/usps-addresses", []string{"developer-portal-html.json"}},
		{"va_facilities_html", "research-health/va-lighthouse-facilities", []string{"facility-page-html.json"}},
		{"healthcare_gov_html", "research-health/healthcare-gov-marketplace", []string{"help-page-html.json"}},
		{"cms_price_transparency_html", "research-health/cms-price-transparency", []string{"price-transparency-page-html.json"}},
		{"medicaid_nadac_html", "research-health/medicaid-nadac", []string{"dataset-page-html.json"}},
		{"sba_dsbs_loans_html", "finance/sba-dsbs-loans", []string{"dataset-page-html.json"}},
		{"apis_guru_html", "developer/apis-guru", []string{"directory-page-html.json"}},
		{"artifact_hub_html", "developer/artifact-hub", []string{"docs-page-html.json"}},
		{"bitbucket_html", "developer/bitbucket-cloud", []string{"repo-page-html.json"}},
		{"sourceforge_launchpad_html", "developer/sourceforge-launchpad", []string{"sourceforge-project-html.json", "launchpad-project-html.json"}},
		// DSL v2 batch 5: `__NEXT_DATA__` initialResult through the bundlephobia spec, else title + meta description.
		{"bundle_packagephobia_html", "developer/bundlephobia-packagephobia", []string{"bundlephobia-page-html.json", "packagephobia-page-html.json"}},
		// DSL v2 batch 7 (RECLASSIFY batch 4): wave3 local-government pages.
		{"boarddocs_html", "public-records/boarddocs", []string{"agenda-many-items.json", "body-only.json", "default.json"}},
		{"civicclerk_html", "public-records/civicclerk", []string{"html-portal-page.json"}},
		{"primegov_html", "public-records/primegov", []string{"html-meeting.json", "html-table-archive.json"}},
		{"agenda_portal_html", "public-records/agenda-portal-pack", []string{"civicweb-table-rows.json", "default.json", "novusagenda-links.json"}},
		{"accela_html", "public-records/accela-citizen-access", []string{"default.json", "permit-number-only.json", "permit-type-only.json"}},
		{"tyler_energov_html", "public-records/tyler-energov", []string{"default.json", "html-case-detail-title-fallback.json", "html-main-fallback.json"}},
		{"arcgis_hub_html", "public-records/arcgis-hub", []string{"html-catalog-titletag.json", "html-dataset-jsonld.json", "html-main-ogtitle.json"}},
		// DSL v2 batch 9 (PRIMITIVES-RFC P23-P24): the wave2c generic gov / portal HTML fallbacks. These names are
		// dispatched by the wave2c family runners (wave2cGenericHTMLModeRunner), not the external mode registry.
		{"airnow_html", "research-health/airnow", []string{"html-page.json"}},
		{"noaa_ncei_html", "research-health/noaa-ncei-cdo", []string{"html-page.json"}},
		{"noaa_tides_html", "research-health/noaa-tides-currents", []string{"html-page.json"}},
		{"epa_echo_html", "research-health/epa-envirofacts-echo", []string{"html-page.json"}},
		{"nps_html", "public-records/nps", []string{"html-page.json"}},
		{"openstreetmap_html", "public-records/openstreetmap", []string{"html-page.json"}},
		{"hrsa_samhsa_html", "research-health/hrsa-samhsa-locator", []string{"html-page.json"}},
		{"bts_transtats_html", "public-records/bts-transtats", []string{"html-page.json"}},
		{"cdc_wonder_html", "research-health/cdc-wonder-healthdata", []string{"html-page.json"}},
		{"cms_data_html", "research-health/cms-data", []string{"html-page.json"}},
		{"nppes_npi_html", "research-health/nppes-npi", []string{"html-page.json"}},
		{"transitland_html", "public-records/transitland-gtfs", []string{"html-page.json"}},
		{"irs_teos_html", "public-records/irs-teos", []string{"html-page.json"}},
		{"fec_html", "public-records/fec", []string{"html-page.json"}},
		{"senate_lda_html", "public-records/senate-lda", []string{"html-page.json"}},
		{"sam_gov_html", "public-records/sam-gov", []string{"html-page.json"}},
		{"grants_gov_html", "public-records/grants-gov", []string{"html-page.json"}},
		{"fpds_sam_awards_html", "public-records/fpds-sam-contract-awards", []string{"html-page.json"}},
		{"treasury_fiscal_html", "finance/treasury-fiscal-data", []string{"html-page.json"}},
		{"fdic_bankfind_html", "finance/fdic-bankfind", []string{"html-page.json"}},
		{"cfpb_complaints_html", "finance/cfpb-complaints", []string{"html-page.json"}},
		{"ncua_html", "finance/ncua-credit-unions", []string{"default.json"}},
		{"propublica_nonprofit_html", "public-records/propublica-nonprofits", []string{"html-page.json"}},
		// DSL v2 batch 10: the wave2c econ generic gov HTML fallback (wave2cEconRunHTMLResult dispatches them).
		{"bls_html", "public-records/bls", []string{"html-page.json"}},
		{"bea_html", "finance/bea", []string{"html-page.json"}},
		{"eia_html", "public-records/eia", []string{"html-page.json"}},
		{"census_html", "public-records/census", []string{"html-page.json", "html-jsonld.json"}},
		{"usda_fdc_html", "research-health/usda-nass-fdc", []string{"html-page.json"}},
		{"college_scorecard_html", "public-records/college-scorecard", []string{"html-page.json"}},
		{"nces_ipeds_html", "public-records/nces-ipeds", []string{"html-page.json"}},
		// DSL v2 batch 11 (PRIMITIVES-RFC P25-P30): dispatched by Wave2dJobsRunHTML after its structural preamble.
		{"usajobs_html", "jobs/usajobs", []string{"html-duties-view.json", "html-jobposting-graph.json", "html-jobposting-itemlist.json", "html-jobposting-ld.json", "html-jsonld-generic-cards.json", "html-search-cards.json"}},
		// DSL v2 batch 12 (PRIMITIVES-RFC P31-P34): dispatched by Wave2dJobsRunHTML after its structural preamble.
		{"enterprise_ats_full_html", "jobs/enterprise-ats-full", []string{"html-avature-board-brand.json", "html-avature-board.json", "html-avature-detail-body.json", "html-avature-detail-candidates.json", "html-avature-jobdetail.json", "html-cornerstone-article.json", "html-cornerstone-generic.json", "html-cornerstone-jsonld-pascal.json", "html-jsonld-posting.json", "html-phenom-ddo-board-many.json", "html-phenom-ddo-board.json", "html-phenom-ddo-detail.json", "html-phenom-ddo-key.json"}},
		// DSL v2 batch 41: retired wave2c_health_transport (4), wave2c_science (2), wave2d_media_video (14), and wave2d_local (3) HTML modes.
		{"dailymed_html", "research-health/dailymed", []string{"html-fallback.json"}},
		{"medlineplus_html", "research-health/medlineplus", []string{"html-fallback.json"}},
		{"fmcsa_safer_html", "public-records/fmcsa-safer", []string{"html-fallback.json"}},
		{"auto_dealer_html", "commerce-social/auto-dealer-inventory", []string{"default.json", "dom-cards.json"}},
		{"weather_gov_html", "research-health/weather-gov", []string{"html-fallback.json"}},
		{"recreation_gov_html", "public-records/recreation-gov-ridb", []string{"html-fallback.json"}},
		{"brightspot_html", "commerce-social/brightspot", []string{"default.json"}},
		{"wp_vip_newspack_html", "commerce-social/wordpress-vip-newspack", []string{"html-fallback.json"}},
		{"nyt_html", "commerce-social/nyt-api", []string{"html-fallback.json"}},
		{"npr_pbs_html", "commerce-social/npr-pbs", []string{"html-fallback.json", "text-npr-html.json"}},
		{"medium_html", "commerce-social/medium", []string{"html-fallback.json"}},
		{"newsletter_archives_html", "commerce-social/newsletter-archives", []string{"html-fallback.json"}},
		{"newswire_html", "commerce-social/newswire-pack", []string{"html-fallback.json"}},
		{"podcasts_apple_html", "commerce-social/podcasts-apple-lookup", []string{"html-fallback.json"}},
		{"vimeo_html", "commerce-social/vimeo", []string{"html-fallback.json"}},
		{"wistia_html", "commerce-social/wistia", []string{"html-fallback.json"}},
		{"brightcove_html", "commerce-social/brightcove", []string{"html-fallback.json"}},
		{"jwplayer_html", "commerce-social/jwplayer", []string{"html-fallback.json"}},
		{"twitch_kick_html", "commerce-social/twitch-kick", []string{"html-fallback.json"}},
		{"rumble_odysee_html", "commerce-social/rumble-odysee", []string{"html-fallback.json"}},
		{"ticketmaster_html", "commerce-social/ticketmaster-discovery", []string{"html-fallback.json"}},
		{"county_assessor_html", "public-records/county-assessor", []string{"default.json", "iasworld-html.json", "qpublic-html.json"}},
		{"hud_fhfa_html", "public-records/hud-fhfa", []string{"html-fallback.json"}},
		// DSL v2 batch 42 (final 28 Wave 2D HTML modes: wave2d_dev, wave2d_sports_misc, wave2d_retail, wave2d_jobs)
		{"deps_dev_html", "developer/deps-dev", []string{"html-fallback.json"}},
		{"cran_html", "developer/lang-registry-pack", []string{"cran-html.json"}},
		{"cocoapods_html", "developer/lang-registry-pack", []string{"cocoapods-html.json"}},
		{"snapcraft_html", "developer/os-package-pack", []string{"snapcraft-html.json"}},
		{"chocolatey_html", "developer/os-package-pack", []string{"chocolatey-html.json"}},
		{"repology_html", "developer/repology", []string{"html-fallback.json"}},
		{"mcp_directory_html", "developer/mcp-directories", []string{"html-fallback.json"}},
		{"api_docs_portal_html", "developer/api-docs-portals", []string{"html-fallback.json"}},
		{"kaggle_html", "developer/kaggle", []string{"html-fallback.json"}},
		{"replicate_html", "genai/model-hub-pack", []string{"default.json"}},
		{"civitai_html", "genai/model-hub-pack", []string{"civitai-html.json"}},
		{"edge_cloud_changelog_html", "developer/edge-cloud-changelogs", []string{"html-fallback.json"}},
		{"mlb_statsapi_html", "commerce-social/mlb-statsapi", []string{"html-fallback.json"}},
		{"nhl_api_html", "commerce-social/nhl-api", []string{"html-fallback.json"}},
		{"slideshare_html", "commerce-social/slide-decks", []string{"slideshare-html.json"}},
		{"speakerdeck_html", "commerce-social/slide-decks", []string{"speakerdeck-html.json"}},
		{"public_share_html", "commerce-social/public-share-links", []string{"html-fallback.json"}},
		{"typeform_html", "commerce-social/public-forms", []string{"html-meta-fallback.json", "html-renderer-data.json", "html-renderer-no-fields.json"}},
		{"jotform_html", "commerce-social/public-forms", []string{"jotform-html.json"}},
		{"home_depot_lowes_html", "commerce-social/home-depot-lowes", []string{"default.json"}},
		{"electronics_retail_specs_html", "commerce-social/electronics-retail-specs", []string{"default.json"}},
		{"home_goods_jsonld_html", "commerce-social/home-goods-jsonld", []string{"default.json"}},
		{"auto_parts_fitment_html", "commerce-social/auto-parts-fitment", []string{"default.json"}},
		{"hardware_farm_specs_html", "commerce-social/hardware-farm-specs", []string{"default.json"}},
		{"tech_job_boards_jsonld_html", "jobs/tech-job-boards-jsonld", []string{"default.json"}},
		{"midmarket_career_html", "jobs/midmarket-career-portals", []string{"html-fallback.json"}},
		{"hourly_smb_ats_html", "jobs/hourly-smb-ats", []string{"default.json"}},
		{"state_workforce_boards_html", "jobs/state-workforce-boards", []string{"default.json"}},
		// DSL v2 batch 43 (26 Wave 3 HTML modes retiring wave3_scholarly.go, wave3_trade.go, and wave3_community.go)
		{"nih_reporter_html", "research-health/nih-reporter", []string{"html-fallback.json"}},
		{"nsf_awards_html", "research-health/nsf-awards", []string{"html-fallback.json"}},
		{"biorxiv_medrxiv_html", "research-health/biorxiv-medrxiv", []string{"html-fallback.json"}},
		{"core_ac_html", "research-health/core-ac", []string{"html-fallback.json"}},
		{"doe_osti_html", "research-health/doe-osti", []string{"html-fallback.json"}},
		{"nasa_ads_html", "research-health/nasa-ads", []string{"html-fallback.json"}},
		{"semantic_scholar_html", "research-health/semantic-scholar", []string{"html-fallback.json"}},
		{"datacite_html", "research-health/datacite", []string{"html-fallback.json"}},
		{"unpaywall_html", "research-health/unpaywall", []string{"html-fallback.json"}},
		{"orcid_html", "research-health/orcid", []string{"html-fallback.json"}},
		{"ror_html", "research-health/ror", []string{"html-fallback.json"}},
		{"dblp_html", "research-health/dblp", []string{"html-fallback.json"}},
		{"research_repo_pack_html", "research-health/research-repo-pack", []string{"html-fallback.json"}},
		{"ofac_html", "public-records/ofac-sdn", []string{"html-fallback.json"}},
		{"trade_gov_csl_html", "public-records/trade-gov-csl", []string{"html-fallback.json"}},
		{"usitc_hts_html", "public-records/usitc-hts", []string{"html-fallback.json"}},
		{"cbp_cross_html", "public-records/cbp-cross-rulings", []string{"html-fallback.json"}},
		{"census_foreign_trade_html", "public-records/census-foreign-trade", []string{"default.json"}},
		{"ustr_301_html", "public-records/ustr-301", []string{"default.json"}},
		{"bis_entity_list_html", "public-records/bis-entity-list", []string{"default.json"}},
		{"import_alerts_fda_aphis_html", "public-records/import-alerts-aphis-fda", []string{"default.json", "aphis-html.json"}},
		{"wild_apricot_html", "commerce-social/wild-apricot", []string{"default.json"}},
		{"association_ams_html", "commerce-social/association-ams-pack", []string{"default.json"}},
		{"bikereg_usacycling_html", "commerce-social/bikereg-usacycling", []string{"html-fallback.json", "bikereg-jsonld-html.json"}},
		{"lemmy_html", "commerce-social/lemmy", []string{"html-fallback.json"}},
		{"fediverse_pack_html", "commerce-social/fediverse-pack", []string{"html-fallback.json"}},
		// DSL v2 batch 44: Wave 3 regulators (10), gov (5 remaining), finance (3), and security-intel (8) HTML modes.
		{"dol_enforcement_html", "public-records/dol-enforcement", []string{"html-fallback.json"}},
		{"osha_establishment_html", "public-records/osha-establishment", []string{"default.json"}},
		{"nlrb_cases_html", "public-records/nlrb-cases", []string{"default.json"}},
		{"eeoc_litigation_html", "public-records/eeoc-litigation", []string{"default.json"}},
		{"ftc_cases_html", "public-records/ftc-cases", []string{"default.json"}},
		{"fcc_ecfs_html", "public-records/fcc-ecfs", []string{"html-fallback.json"}},
		{"fcc_uls_html", "public-records/fcc-uls", []string{"html-fallback.json"}},
		{"ferc_nrc_dockets_html", "public-records/ferc-nrc-dockets", []string{"default.json"}},
		{"financial_regulators_html", "finance/financial-regulators-enforcement", []string{"default.json"}},
		{"oversight_gov_html", "public-records/oversight-gov", []string{"default.json"}},
		{"govdelivery_html", "public-records/granicus-govdelivery", []string{"default.json"}},
		{"municipal_cms_html", "public-records/municipal-cms-pack", []string{"default.json", "opencities-documents.json", "revize-no-container.json", "visioninternet-article.json"}},
		{"opengov_html", "public-records/opengov-portals", []string{"default.json"}},
		{"public_bid_html", "public-records/public-bid-portals", []string{"default.json"}},
		{"junar_tyler_html", "public-records/junar-tyler-data", []string{"default.json", "html-datastream-links.json", "html-datatable-thin.json", "html-fallback-record.json"}},
		{"fed_h15_html", "finance/fed-h15-datadownload", []string{"html-table.json", "html-choose.json"}},
		{"msrb_emma_html", "finance/msrb-emma", []string{"default.json"}},
		{"ffiec_cdr_html", "finance/ffiec-cdr", []string{"default.json"}},
		{"cisa_kev_html", "developer/cisa-kev", []string{"html-fallback.json"}},
		{"mitre_attack_html", "developer/mitre-attack", []string{"html-fallback.json"}},
		{"mitre_cwe_capec_html", "developer/mitre-cwe-capec", []string{"html-fallback.json"}},
		{"cve_org_html", "developer/cve-org", []string{"html-fallback.json"}},
		{"cisa_advisories_html", "developer/cisa-advisories-ics", []string{"html-fallback.json"}},
		{"exploit_db_html", "developer/exploit-db", []string{"default.json"}},
		{"cert_transparency_html", "developer/certificate-transparency", []string{"html-fallback.json"}},
		{"bgp_he_html", "developer/bgp-asn", []string{"html-fallback.json"}},
		// DSL v2 batch 45: Wave 3 resale (1), prop-rest-ir (8), cycling-oems (7), edu (8), and cycling-components (9) HTML modes.
		{"used_bikes_shopify_html", "commerce-social/used-bikes-shopify", []string{"html-fallback.json"}},
		{"multifamily_portals_html", "commerce-social/multifamily-portals", []string{"default.json"}},
		{"idx_broker_showcase_html", "commerce-social/idx-broker-showcase", []string{"default.json"}},
		{"bentobox_html", "commerce-social/bentobox", []string{"default.json"}},
		{"square_toast_menu_html", "commerce-social/square-toast-menu", []string{"default.json"}},
		{"schema_menu_html", "commerce-social/schema-menu", []string{"default.json"}},
		{"q4_ir_html", "finance/q4-ir", []string{"html-fallback.json"}},
		{"ir_portal_pack_html", "finance/ir-portal-pack", []string{"html-fallback.json"}},
		{"company_newsrooms_html", "commerce-social/company-newsrooms", []string{"html-fallback.json"}},
		{"qbp_frame_brands_html", "commerce-social/qbp-frame-brands", []string{"default.json"}},
		{"mtb_geometry_brands_html", "commerce-social/mtb-geometry-brands", []string{"default.json"}},
		{"geometrygeeks_99spokes_html", "commerce-social/geometrygeeks-99spokes", []string{"default.json"}},
		{"sheldon_brown_html", "research-health/sheldon-brown", []string{"default.json"}},
		{"ul_product_iq_html", "public-records/ul-product-iq", []string{"default.json"}},
		{"e_bike_state_laws_html", "public-records/e-bike-state-laws", []string{"default.json"}},
		{"cpsc_ebike_incidents_html", "public-records/cpsc-ebike-incidents", []string{"html-fallback.json"}},
		{"finalsite_html", "public-records/finalsite", []string{"default.json"}},
		{"blackboard_wcm_html", "public-records/blackboard-wcm", []string{"default.json"}},
		{"edlio_thrillshare_html", "public-records/edlio-thrillshare", []string{"default.json"}},
		{"acalog_html", "public-records/acalog", []string{"default.json"}},
		{"coursedog_html", "public-records/coursedog", []string{"default.json"}},
		{"canvas_public_html", "public-records/canvas-public-courses", []string{"html-fallback.json"}},
		{"edx_coursera_html", "public-records/edx-coursera", []string{"html-fallback.json"}},
		{"schema_course_html", "public-records/schema-course", []string{"default.json"}},
		{"fox_ridefox_html", "developer/fox-ridefox", []string{"default.json"}},
		{"park_tool_html", "developer/park-tool", []string{"default.json"}},
		{"ifixit_html", "developer/ifixit", []string{"html-fallback.json"}},
		{"ebike_drive_systems_html", "commerce-social/ebike-drive-systems", []string{"default.json"}},
		{"specialized_turbo_support_html", "developer/specialized-turbo-support", []string{"default.json"}},
		{"bicycle_tire_specs_html", "commerce-social/bicycle-tire-specs", []string{"default.json"}},
		{"wheel_hub_specs_html", "commerce-social/wheel-hub-specs", []string{"default.json"}},
		{"bicycle_brake_docs_html", "commerce-social/bicycle-brake-docs", []string{"default.json"}},
		{"suspension_cockpit_compat_html", "commerce-social/suspension-cockpit-compat", []string{"default.json"}},
		// DSL v2 batch 46: universal Schema.org HTML modes.
		{"schema_vehicle_html", "commerce-social/schema-vehicle", []string{"default.json"}},
		{"schema_event_html", "commerce-social/schema-event", []string{"default.json"}},
		{"schema_localbusiness_html", "commerce-social/schema-localbusiness", []string{"default.json"}},
		{"schema_dataset_html", "research-health/schema-dataset", []string{"default.json"}},
		{"schema_medical_html", "research-health/schema-medical", []string{"default.json"}},
		// DSL v2 batch 47: media, social and developer pages.
		{"igdb_html", "commerce-social/igdb", []string{"game-page.json"}},
		{"podcast_index_html", "commerce-social/podcast-index", []string{"podcast-page-html.json"}},
		{"discogs_html", "commerce-social/discogs", []string{"release-page-id-404.json"}},
		{"spotify_html", "commerce-social/spotify-web-api", []string{"track-page-artist-name.json"}},
		{"tmdb_html", "commerce-social/tmdb", []string{"tv-page-first-air-date.json"}},
		{"setlist_lastfm_html", "commerce-social/setlist-lastfm", []string{"default.json"}},
		{"threads_html", "commerce-social/threads-api", []string{"post-page.json"}},
		{"farcaster_html", "commerce-social/farcaster-hub", []string{"profile-page.json"}},
		{"product_hunt_html", "commerce-social/product-hunt", []string{"product-page.json"}},
		{"bugzilla_html", "developer/bugzilla", []string{"default.json"}},
		{"vscode_marketplace_html", "developer/vscode-open-vsx", []string{"item-page-jicontent.json"}},
		{"chrome_web_store_html", "developer/browser-addons-amo-cws", []string{"cws-item-data.json"}},
		// DSL v2 batch 48: storefront product pages, GTIN and equipment identity pages.
		{"vtex_html", "commerce-social/vtex", []string{"product-page-own-sku-as-gtin.json"}},
		{"sap_occ_html", "commerce-social/sap-commerce-occ", []string{"product-page-images-and-color.json"}},
		{"oracle_commerce_html", "commerce-social/oracle-commerce", []string{"product-page-offered-item.json"}},
		{"hcl_wcs_html", "commerce-social/hcl-websphere-commerce", []string{"product-page-html.json"}},
		{"lightspeed_ecom_html", "commerce-social/lightspeed-ecom", []string{"product-page-microdata.json"}},
		{"smartetailing_html", "commerce-social/smartetailing", []string{"product-page-spec-tables.json"}},
		{"big_cartel_html", "commerce-social/big-cartel", []string{"product-page-image-list.json"}},
		{"spree_solidus_html", "commerce-social/spree-solidus", []string{"product-page-offer-list.json"}},
		{"saleor_html", "commerce-social/saleor", []string{"product-page-variants.json"}},
		{"ecwid_html", "commerce-social/ecwid", []string{"product-page-image-objects.json"}},
		{"gs1_us_html", "commerce-social/gs1-us-datahub", []string{"lookup-page-comparison-table.json"}},
		{"open_icecat_html", "commerce-social/open-icecat", []string{"product-page-attribute-blocks.json"}},
		{"upcitemdb_barcodelookup_html", "commerce-social/upcitemdb-barcodelookup", []string{"product-page-barcode-as-model.json"}},
		{"open_product_wikidata_html", "commerce-social/open-product-wikidata-gtin", []string{"entry-page-layout-tables.json"}},
		{"fcc_id_html", "public-records/fcc-id", []string{"device-page-detail-tables.json"}},
		{"energy_star_html", "public-records/energy-star", []string{"product-page-html.json"}},
		{"fcc_test_report_html", "public-records/fcc-test-report", []string{"exhibit-page-html.json"}},
		// DSL v2 batch 49: public-sector, staffing and small-business job boards.
		{"smb_ats_full_html", "jobs/smb-ats-full", []string{"listing-cards.json", "listing-link-with-space.json"}},
		{"edu_job_boards_html", "jobs/edu-job-boards", []string{"default.json", "listing-lister-items.json"}},
		{"healthcare_careers_html", "jobs/healthcare-careers", []string{"default.json", "listing-item-list.json", "posting-less-than-sign.json"}},
		{"neogov_html", "jobs/neogov", []string{"default.json", "listing-agency-page.json"}},
		{"paradox_olivia_html", "jobs/paradox-olivia", []string{"default.json", "listing-next-data.json"}},
		{"staffing_ats_pack_html", "jobs/staffing-ats-pack", []string{"default.json", "listing-portal-cards.json"}},
		{"bullhorn_portal_html", "jobs/bullhorn-career-portal", []string{"listing-json-ld-array.json", "posting-json-ld.json"}},
		{"ukg_pro_html", "jobs/ukg-paylocity-dover", []string{"ukg-state-long-links.json"}},
		{"paylocity_html", "jobs/ukg-paylocity-dover", []string{"default.json"}},
		{"dover_html", "jobs/ukg-paylocity-dover", []string{"dover-next-data.json"}},
		// DSL v2 batch 50: large storefronts.
		{"shopify_html", "commerce-social/shopify", []string{"product-page-theme-json.json", "product-page-schema-offers.json"}},
		{"woocommerce_html", "commerce-social/woocommerce", []string{"product-page-html.json"}},
		{"shopify_hydrogen_html", "commerce-social/shopify-hydrogen", []string{"default.json"}},
		{"recharge_bold_subscriptions_html", "commerce-social/recharge-bold-subscriptions", []string{"default.json"}},
		{"klaviyo_attentive_forms_html", "commerce-social/klaviyo-attentive-forms", []string{"default.json"}},
		{"squarespace_html", "commerce-social/squarespace-commerce", []string{"product-description.json", "shop-grid.json"}},
		{"square_online_html", "commerce-social/square-online", []string{"product-schema.json", "shop-categories.json"}},
		{"wix_stores_html", "commerce-social/wix-stores", []string{"product-options-page-state.json", "product-stores-app-schema.json"}},
		{"medusa_html", "commerce-social/medusa", []string{"product-state-decimals.json", "product-schema.json"}},
		{"prestashop_html", "commerce-social/prestashop", []string{"product-attribute.json", "product-schema-sale.json"}},
		// DSL v2 batch 51: cycling, status pages, news and public catalogs.
		{"specialized_html", "commerce-social/specialized", []string{"default.json", "product-schema-price-and-groups.json", "product-plain-table-and-state-currency.json"}},
		{"outdoor_retail_specs_html", "commerce-social/outdoor-retail-specs", []string{"default.json", "product-offer-list-and-dl.json"}},
		{"trailforks_mtb_html", "commerce-social/trailforks-mtb-project", []string{"trail-page.json"}},
		{"giant_liv_html", "commerce-social/giant-liv-bikes", []string{"article-page.json", "manuals-folder-tree.json"}},
		{"arc_xp_html", "commerce-social/arc-xp", []string{"default.json", "news-schema-fallback.json"}},
		{"sram_docs_html", "developer/sram-docs", []string{"default.json", "manual-data.json", "topic-page.json"}},
		{"bike_index_html", "public-records/bike-index", []string{"bike-page.json"}},
		{"ebike_state_laws_html", "public-records/ebike-state-laws", []string{"default.json", "law-directory-state.json", "policy-page.json"}},
		{"cpsc_ebike_battery_html", "public-records/cpsc-ebike-battery", []string{"default.json", "standard-page-schema.json"}},
		{"statuspage_html", "developer/atlassian-statuspage", []string{"components-page.json"}},
		{"status_page_pack_html", "developer/status-page-pack", []string{"betterstack-v2-sections.json", "cachet-groups.json", "statusio-components.json"}},
		{"civicplus_agenda_html", "public-records/civicplus", []string{"default.json", "document-center.json"}},
		{"courseleaf_courses_html", "public-records/courseleaf", []string{"default.json", "titles-without-periods.json"}},
		{"stackexchange_html", "developer/stackexchange-qa", []string{"question-and-answers.json"}},
		// DSL v2 batch 52: storefronts, Schema.org recipes and apps, and help centers.
		{"headless_commerce_html", "commerce-social/headless-commerce", []string{"default.json", "next-state.json", "schema-variants.json"}},
		{"legacy_cart_html", "commerce-social/legacy-cart", []string{"default.json", "opencart-page.json", "volusion-page.json"}},
		{"sfcc_html", "commerce-social/sfcc-demandware", []string{"default.json", "schema-swatches.json"}},
		{"costco_sams_club_html", "commerce-social/costco-sams-club", []string{"costco-offers.json", "default.json", "samsclub-state.json"}},
		{"target_html", "commerce-social/target", []string{"default.json", "product-schema.json"}},
		{"schema_recipe_html", "commerce-social/schema-recipe", []string{"default.json", "plain-text-steps.json", "sections.json"}},
		{"schema_software_app_html", "developer/schema-software-app", []string{"default.json", "edgefetch-dev.json", "web-app-offers.json"}},
		{"freshdesk_portal_html", "developer/freshdesk-portal", []string{"custom-domain.json", "default.json", "folder.json"}},
		{"helpscout_docs_html", "developer/helpscout-docs", []string{"collection.json", "default.json"}},
		{"intercom_help_html", "developer/intercom-help", []string{"article-blocks.json", "collection.json", "default.json", "server-rendered.json"}},
		{"kb_platform_pack_html", "developer/kb-platform-pack", []string{"default.json", "helpjuice-article.json", "knowledgeowl-article.json", "knowledgeowl-topic.json"}},
		{"confluence_public_html", "developer/confluence-public", []string{"cloud-page.json", "server-page.json"}},
		{"hubspot_cms_html", "developer/hubspot-cms", []string{"blog-post.json", "default.json"}},
		{"servicenow_kb_html", "developer/servicenow-kb", []string{"default.json", "shown-article.json"}},
		{"salesforce_knowledge_html", "developer/salesforce-knowledge", []string{"article-parts.json", "default.json"}},
		// DSL v2 batch 53: forums, gists, parcel tracking, courts and directories.
		{"xenforo_html", "commerce-social/xenforo-thread", []string{"default.json", "second-page.json"}},
		{"gist_files", "developer/github-gist", []string{"code-and-notes.json"}},
		{"vanilla_forums_html", "commerce-social/vanilla-forums", []string{"thread-page.json"}},
		{"classic_forum_pack_html", "commerce-social/classic-forum-pack", []string{"default.json", "phpbb-topic.json", "vbulletin-thread.json"}},
		{"modern_community_pack_html", "commerce-social/modern-community-pack", []string{"bettermode-post.json", "circle-post.json", "default.json"}},
		{"aftership_tracking_html", "commerce-social/aftership-tracking-page", []string{"default.json", "shown-shipment.json"}},
		{"branded_tracking_pack_html", "commerce-social/branded-tracking-pack", []string{"default.json", "parcelpanel-page.json"}},
		{"gorgias_reamaze_html", "commerce-social/gorgias-reamaze", []string{"default.json", "gorgias-category.json", "reamaze-article.json", "reamaze-topics.json"}},
		{"imdb_datasets_html", "commerce-social/imdb-datasets", []string{"described-files.json"}},
		{"bandcamp_html", "commerce-social/bandcamp", []string{"album-page.json", "default.json"}},
		{"townnews_blox_html", "commerce-social/townnews-blox", []string{"default.json", "page-article.json"}},
		{"chambermaster_html", "commerce-social/chambermaster-growthzone", []string{"category-list.json", "default.json", "member-page.json"}},
		{"pacer_case_locator_html", "public-records/pacer-case-locator", []string{"default.json", "find-a-case.json"}},
		{"state_court_portals_html", "public-records/state-court-portals", []string{"court-page.json", "default.json"}},
		{"laserfiche_missing_repo_html", "public-records/laserfiche-weblink", []string{"crawler-list.json", "missing-repository.json"}},
		// DSL v2 batch 54: changelogs, threads, sports, jobs, questions and lyrics.
		{"changelog_roadmap_html", "developer/changelog-roadmap-pack", []string{"beamer-feed.json", "canny-board.json", "canny-changelog.json", "canny-home.json", "default.json", "headway-widget.json", "launchnotes-page.json", "productboard-portal.json"}},
		{"reddit_shreddit", "commerce-social/reddit-thread", []string{"default.json"}},
		{"ncaa_espn_html", "commerce-social/ncaa-espn", []string{"default.json", "ncaa-article.json", "scoreboard-page.json"}},
		{"puppet_forge_html", "developer/ansible-puppet-forge", []string{"default.json", "forge-readme.json"}},
		{"prop65_warnings_html", "public-records/prop65-warnings", []string{"chemical-list.json", "default.json", "fact-sheet.json", "page-with-odd-text.json", "page-without-main.json"}},
		{"job_boards_jsonld_html", "jobs/job-boards-jsonld-pack", []string{"default.json", "salary-and-places.json", "several-postings.json"}},
		{"schema_faq_howto_html", "public-records/schema-faq-howto", []string{"default.json", "faq-with-html.json", "howto-plain-steps.json", "howto-sections.json"}},
		{"genius_lyrics_html", "commerce-social/genius-lyrics", []string{"azlyrics.json", "default.json", "genius-without-state.json", "musixmatch.json", "songmeanings.json"}},
		{"patreon_public_html", "commerce-social/patreon-public", []string{"default.json", "post-for-members.json", "post.json", "profile-without-page-data.json"}},
		{"musicbrainz_html", "commerce-social/musicbrainz-coverart", []string{"artist-discography-synthetic.json", "release-tracklist-synthetic.json"}},
		// DSL v2 batch 55: React streaming slots.
		{"bosch_help_html", "developer/bosch-ebike-help", []string{"bosch-ebike-help-article.json", "bosch-ebike-help-html.json", "bosch-ebike-help-manuals.json", "bosch-ebike-help-orphan-slots.json", "bosch-ebike-help-suspense.json"}},
	}
	for _, tc := range htmlCases {
		if !IsCompiledInFormatterID("legacy/" + tc.mode) {
			t.Errorf("legacy/%s is no longer a compiled-in HTML mode; manifests that name it would be rejected", tc.mode)
		}
		fn := getExternalHTMLModeLazy(tc.mode)
		if fn == nil {
			fn = wave2cGenericHTMLModeRunner(tc.mode)
		}
		if fn == nil {
			t.Errorf("%s is not registered", tc.mode)
			continue
		}
		for _, fxName := range tc.fixtures {
			raw, err := os.ReadFile(filepath.Join("adapters", tc.adapterDir, "fixtures", fxName))
			if err != nil {
				t.Fatal(err)
			}
			var fx struct {
				InputURL    string `json:"inputUrl"`
				MockPayload string `json:"mockPayload"`
			}
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatal(err)
			}
			want, okWant := ApplyDeclarativeHTMLExtractor(fx.MockPayload, fx.InputURL, "", nil)
			got := fn(fx.MockPayload, fx.InputURL, nil, "")
			if !okWant || got == nil || want.Markdown != got.Markdown || want.Title != got.Title || !reflect.DeepEqual(want.Records, got.Records) || !reflect.DeepEqual(want.Links, got.Links) {
				t.Errorf("%s on %s/%s: mode output differs from the adapter's dslV2 htmlRoute (okWant=%v got=%v)", tc.mode, tc.adapterDir, fxName, okWant, got != nil)
			}
		}
		if got := fn(`<html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`, "https://example.com/", nil, ""); got != nil {
			t.Errorf("%s accepted a challenge page", tc.mode)
		}
	}
}

// ukgPaylocityDoverModes are the boards that share the ukg-paylocity-dover adapter, in the order of its HTML routes.
var ukgPaylocityDoverModes = []string{"ukg_pro_html", "paylocity_html", "dover_html"}

// wave2cGenericHTMLModeRunner runs a DSL v2 batch 9 or 10 wave2c HTML mode through its family runner (the path a
// `uses: legacy/<mode>` htmlRoute takes in declarative_html.go), or returns nil for other modes.
func wave2cGenericHTMLModeRunner(mode string) func(rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
	switch {
	case slices.Contains(ukgPaylocityDoverModes, mode):
		return func(rawHTML, baseURL string, _ func() string, _ string) *DeclarativePostFetchResult {
			return dispatchLegacyHTMLModeToDSLV2Route("ukg-paylocity-dover", slices.Index(ukgPaylocityDoverModes, mode), rawHTML, baseURL, nil, "")
		}
	case wave2cScienceDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave2cScienceRunHTMLResult(mode, rawHTML, baseURL, extractorID)
		}
	case wave2cHTDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, extractorID)
		}
	case wave2cMoneyDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			res, _ := RunWave2cMoneyHTMLResult(mode, rawHTML, baseURL, "", nil, extractorID)
			return res
		}
	case wave2cEconDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave2cEconRunHTMLResult(mode, rawHTML, baseURL, extractorID)
		}
	case wave2dJobsDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave2dJobsRunHTML(mode, rawHTML, baseURL, extractorID)
		}
	case wave2dMediaVideoDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave2dMediaVideoRunHTML(mode, rawHTML, baseURL, extractorID)
		}
	case wave2dLocalDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			out, ok := RunWave2dLocalHTMLMode(mode, rawHTML, baseURL)
			if !ok {
				return nil
			}
			var res DeclarativePostFetchResult
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				return nil
			}
			if extractorID != "" {
				res.ExtractorID = extractorID
			}
			return &res
		}
	case IsWave2dDevHTMLMode(mode):
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave2dDevRunHTML(mode, rawHTML, baseURL, extractorID)
		}
	case IsWave2dSportsMiscHTMLMode(mode):
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave2dSportsMiscRunHTML(mode, rawHTML, baseURL, extractorID)
		}
	case wave2dRetailDSLV2HTMLModes[mode] != "":
		return func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			out, ok := RunWave2dRetailHTMLMode(mode, rawHTML, baseURL)
			if !ok {
				return nil
			}
			var res DeclarativePostFetchResult
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				return nil
			}
			if extractorID != "" {
				res.ExtractorID = extractorID
			}
			return &res
		}
	}
	return nil
}

// textModeForTest adapts a text-mode entry (string body) to the table's []byte signature.
func textModeForTest(fn func(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool)) func(string, []byte, map[string]string, string) (*DeclarativeFormattedDoc, bool) {
	return func(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
		return fn(mode, string(raw), params, origURL)
	}
}

// legacyJSONModeViaTwinForTest runs a legacy JSON mode the way a `uses: legacy/<mode>` route does: through the twin
// resolved from origURL, so the mode sees that route's params.
func legacyJSONModeViaTwinForTest(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	tm, ok := ResolveDeclarativeTwin(origURL)
	if !ok {
		tm = &DeclarativeTwinMatch{origURL: origURL}
	}
	return tm.formatJSONBytesTwin(raw, DeclarativeExtractSpec{JSONMode: mode})
}

// legacyTextModeViaTwinForTest runs a legacy textMode (`html_document`, `kml_placemarks`) through the twin resolved
// from origURL so route params and sanitization match `uses: legacy/<mode>`.
func legacyTextModeViaTwinForTest(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	tm, ok := ResolveDeclarativeTwin(origURL)
	if !ok {
		tm = &DeclarativeTwinMatch{origURL: origURL}
	}
	doc, okDoc := tm.formatTextTwinWithExt(string(raw), DeclarativeExtractSpec{TextMode: mode})
	if !okDoc || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

// formatWave2aJSONModeForTest adapts FormatWave2aJSONPublic (the Wave 2A/2B jsonMode entry) to the table's signature.
func formatWave2aJSONModeForTest(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatWave2aJSONPublic(mode, raw, origURL, nil)
}
