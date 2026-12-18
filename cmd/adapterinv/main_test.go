package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdapterInventoryDeterminismAndCheck(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}

	// 1. End-to-end --check against committed docs/adapters/INVENTORY.{json,md} must succeed (exit 0).
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--check"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("expected --check exit code 0 on committed inventory, got %d:\nstderr: %s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "OK: adapter inventory is fresh") {
		t.Fatalf("unexpected --check stdout: %q", outBuf.String())
	}

	// 2. Two independent BuildInventoryReport + render passes must be 100% byte-for-byte deterministic.
	rep1, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport #1 failed: %v", err)
	}
	json1, err := marshalDeterministicJSON(rep1)
	if err != nil {
		t.Fatalf("marshalDeterministicJSON #1 failed: %v", err)
	}
	md1 := RenderInventoryMarkdown(rep1)

	rep2, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport #2 failed: %v", err)
	}
	json2, err := marshalDeterministicJSON(rep2)
	if err != nil {
		t.Fatalf("marshalDeterministicJSON #2 failed: %v", err)
	}
	md2 := RenderInventoryMarkdown(rep2)

	// 2b. --spans-json (the hub's only source of README `#L` links) must cover every entry point with the exact
	// span the AST analysis computed.
	assertSpansJSONMatchesAST(t, repoRoot, rep1)

	if !bytes.Equal(json1, json2) {
		line, detail := firstDiffLine(json1, json2)
		t.Fatalf("INVENTORY.json generation is non-deterministic across runs (diff at line %d: %s)", line, detail)
	}
	if !bytes.Equal(md1, md2) {
		line, detail := firstDiffLine(md1, md2)
		t.Fatalf("INVENTORY.md generation is non-deterministic across runs (diff at line %d: %s)", line, detail)
	}

	// 3. Enforce LF-only line endings, zero machine paths, and structural invariants.
	if bytes.Contains(json1, []byte("\r\n")) {
		t.Fatal("INVENTORY.json contains CRLF (\\r\\n) bytes")
	}
	if bytes.Contains(md1, []byte("\r\n")) {
		t.Fatal("INVENTORY.md contains CRLF (\\r\\n) bytes")
	}
	for _, needle := range []string{"/mnt/c/", "C:\\", "C:/Users", "BrettBartrum"} {
		if bytes.Contains(json1, []byte(needle)) || bytes.Contains(md1, []byte(needle)) {
			t.Fatalf("inventory output leaked host path %q", needle)
		}
	}
	if rep1.Summary.TotalAdapters < 491 {
		t.Fatalf("expected >= 491 adapters, got %d", rep1.Summary.TotalAdapters)
	}
	// Floor, not target: DSL v2 migrations delete Go formatters and shrink this count on purpose.
	// DSL v2 batch 3 moved 21 companion no-op HTML modes and 4 wave2c IP jsonModes to dslV2 routes (589 -> 564).
	// DSL v2 batch 4 moved 15 wave3 regulators / dev-infra HTML modes to dslV2 htmlRoutes (564 -> 546); the mode
	// names stay registered as dispatchers but no longer count as Go entry points.
	// DSL v2 batch 5 moved the remaining batch-2 wave3 dev-infra / regulators twins (gerrit, wordpress, endoflife,
	// cbo / gao RSS, healthcare marketplace, carrier tracking) and bundle_packagephobia_html to dslV2 (546 -> 538).
	// DSL v2 batch 6 moved 9 wave2c money / elections / contracts jsonModes (FEC, Senate LDA, SAM.gov, Grants.gov,
	// SAM contract awards, ProPublica, IRS TEOS, OpenCorporates, state SOS) to dslV2 routes (538 -> 529).
	// PRIMITIVES-RFC P14-P17 moved the CISA / Exploit-DB RSS textModes, paylocity_feed and the Shopify filter /
	// Rebuy-Searchanise jsonModes to dslV2 routes (529 -> 524).
	// DSL v2 batch 7 moved the wave3 local-government HTML pages (BoardDocs, CivicClerk, PrimeGov, agenda portals,
	// Accela, EnerGov, ArcGIS Hub) and the CivicClerk / EnerGov / ArcGIS Hub / Junar JSON twins to dslV2 (524 -> 513).
	// DSL v2 batch 8 (PRIMITIVES-RFC P19-P22) moved the wave2d / wave3 jobs jsonModes (Paycom, ADP, Eightfold job and
	// board, NeoGov, Bullhorn, staffing ATS, Manatal, SMB ATS) to dslV2 routes (513 -> 504).
	// DSL v2 batch 9 (PRIMITIVES-RFC P23-P24) moved the 23 generic gov / portal HTML fallbacks (wave2c science,
	// health / transport and money modes) to dslV2 htmlRoutes (504 -> 481).
	// DSL v2 batch 10 moved the 7 wave2c econ generic gov HTML fallbacks (bls, bea, eia, census, usda-fdc,
	// college-scorecard, nces-ipeds) to dslV2 htmlRoutes (481 -> 474).
	// DSL v2 batch 11 (PRIMITIVES-RFC P25-P30) moved usajobs_html to a dslV2 htmlRoute (474 -> 473).
	// DSL v2 batch 12 (PRIMITIVES-RFC P31-P34) moved enterprise_ats_full_html to a dslV2 htmlRoute (473 -> 472).
	// DSL v2 batch 15 (P3 fieldTypes, P5 section link fan-out) moved mcp_registry_json and
	// smithery_registry_json to dslV2 twin routes (472 -> 470).
	// DSL v2 batch 16 (formatDate layout table and range bounds) moved aur_json to dslV2 routes (470 -> 469).
	// DSL v2 batch 17 moved orcid_json (both ORCID twin routes) to dslV2 routes (469 -> 468).
	// DSL v2 batch 17 moved spotify_api_json (the api.spotify.com route) to a dslV2 route (468 -> 467).
	// DSL v2 batch 17 moved open_icecat_json to a dslV2 route (467 -> 466).
	// DSL v2 batch 18 moved laserfiche_doc_json (the WebLink DocView route) to a dslV2 route (466 -> 465).
	// DSL v2 batch 18 (P7 autoColumns order: document, records.keepEmpty; P11 recordLimit on autoColumns) moved
	// opendatasoft_records_json to a dslV2 route (465 -> 464).
	// DSL v2 batch 18 moved the three typeform_json routes to one dslV2 spec, which typeform_html's rendererData path
	// now calls too (464 -> 463).
	// DSL v2 batch 19 (formatDate isoPassThrough) moved the six headless_cms_doc routes to one dslV2 spec (463 -> 462).
	// DSL v2 batch 20 (P35 shared route spec) moved research_repo_pack_json, discogs_json, ncaa_espn_json,
	// regulations_gov_json and small_search (22 routes) to one shared dslV2 spec each (462 -> 457).
	// DSL v2 batch 21 (P35) moved congress_gov_json (9 routes), courtlistener_v4_json (3 routes), rumble_odysee_json (3 routes), twitch_kick_json (3 routes), usitc_hts_json (3 routes) and steam_store_json (2 routes) to shared dslV2 specs, and lastfm_json (1 route) to a
	// route-level dslV2 spec (457 -> 450).
	// DSL v2 batch 22 (P35) moved bike_index_json (3 routes) and igdb_json (2 routes) to shared dslV2 specs, and setlist_fm_json
	// (1 route) to a route-level dslV2 spec (450 -> 447).
	// DSL v2 batch 23 (P9 max/min list aggregation) moved libraries_io_json (3 routes) to a shared dslV2 spec (447 -> 446).
	// DSL v2 batch 24 moved transitland_json (the transit.land REST API route) to a P35 top-level dslV2 spec with six
	// payload-array variants (446 -> 445).
	// DSL v2 batch 25 (urlSlugTitle, formatDate communityPassThrough, unnest.keepParent, preferWhere when/fallbackFirst)
	// moved khoros_message (2 routes), townnews_blox_json (1 route), fediverse_pack_json (3 routes), fmcsa_safer_json
	// (2 routes), nppes_npi_json (2 routes) and usgs_water_json OGC (1 route) to dslV2 specs (445 -> 439).
	// DSL v2 batch 26 (sort semverCore/order/paths/when/pattern/plainMaxChars, reverse, pinFirst) moved deps_dev_json
	// (3 routes), snapcraft_json (2 routes), chocolatey_xml (1 route) and repology_json (2 routes) to dslV2 specs (439 -> 435).
	// DSL v2 batch 27 (pure-data P12 XML tree + P20 XSSI/DynamicKeyPath/subsectionsArrayPath + P35 route inheritance,
	// zero new primitives) moved edge_cloud_changelog_xml (6 routes), kaggle_json (2 routes), newsletter_ghost_json (1 route),
	// newsletter_rss_xml (5 routes), npr_pbs_rss_xml (2 routes), newswire_rss_xml (1 route), medium_xssi_json (3 routes)
	// and medium_rss_xml (1 route) to dslV2 specs (435 -> 427).
	// DSL v2 batch 28 (P20 SectionSpec.limitVar dynamic cross-section row cap) moved statuspage_v2 (1 route),
	// status_page_pack (2 routes), stamped_loox_junip_reviews (3 routes, eliminating formatReviewsCommon) and
	// vanilla_forums (3 routes) to dslV2 specs (427 -> 423).
	// DSL v2 batch 29 (zero new primitives; pure-data Wave 2A/2B/2D locators, places, events, sports, trails, changelog
	// & ANS news twins) moved changelog_roadmap_json (1 route), dealer_locator_pack (1 route), trailforks_api_json
	// (2 routes), arc_xp_ans (1 route + arc_xp_html inline bridge), strava_segments_json (1 route), eventbrite_json
	// (2 routes), google_places_json (2 routes), foursquare_places_json (1 route) and yelp_fusion_json (1 route) to
	// dslV2 specs (423 -> 414).
	// DSL v2 batch 30 (zero new primitives; pure-data Wave 2D & Wave 2C housing, sports, labor, nutrition, clinical,
	// fuel-economy, oceanographic & parks JSON twins) moved ticketmaster_json (2 routes), hud_user_json (1 route),
	// fhfa_hpi_json (1 route), mlb_statsapi_json (1 route), bls_json (2 routes), usda_fdc_json (2 routes),
	// rxnorm_json (1 route), fueleconomy_json (1 route), noaa_tides_json (3 routes) and nps_json (2 routes) to
	// dslV2 specs (414 -> 404).
	// DSL v2 batch 31 (zero new primitives; pure-data Wave 2C environmental/disaster/recreation/trails/space & Wave 3
	// CSAF security/TV/video/social/newsletter JSON twins) moved epa_envirofacts_json (3 routes), fema_openfema_json
	// (1 route), ridb_json (2 routes), usfs_blm_trails_json (2 routes), nasa_apis_json (2 routes), vendor_csaf_json
	// (2 routes), tvmaze_json (2 routes), youtube_data_api_json (1 route), tumblr_api_json (1 route) and
	// beehiiv_api_json (1 route) to dslV2 specs (404 -> 394).
	// DSL v2 batch 32 (zero new primitives; pure-data Wave 2D retail JSON + Google Shopping XML, Socrata BTS/CDC, EIA,
	// Opendatasoft dataset/catalog & Wave 3 CBP/CSL trade twins) moved google_shopping_feed_xml (2 routes), bestbuy_json
	// (2 routes), walmart_json (2 routes), ebay_json (2 routes), etsy_json (2 routes), kroger_json (2 routes),
	// bts_transtats_json (2 routes), cdc_healthdata_json (2 routes), eia_json (1 route), opendatasoft_dataset_json
	// (3 routes), cbp_cross_json (1 route) and trade_gov_csl_json (1 route) to dslV2 specs (394 -> 382).
	// DSL v2 batch 33 (zero new primitives; pure-data Wave 3 regulators, media, social, scholarly & GTIN JSON twins)
	// moved dol_enforcement_json (1 route), tmdb_json (2 routes), farcaster_hub_json (3 routes), product_hunt_json
	// (1 route), semantic_scholar_json (3 routes), unpaywall_json (2 routes), core_ac_json (2 routes), nasa_ads_json
	// (2 routes), gs1_us_json (1 route), upcitemdb_json (2 routes) and barcodelookup_json (1 route) to dslV2 specs
	// (382 -> 371).
	// DSL v2 batch 34 (zero new primitives; pure-data Wave 3 regulators, health, scholarly, GTIN, media, security &
	// developer JSON twins) moved fcc_uls_json (3 routes + unified shared spec), medicaid_nadac_json (3 routes),
	// sba_dkan_json (1 route + unified shared spec), ror_json (2 routes), nih_reporter_json (2 routes), doe_osti_json
	// (2 routes), wikidata_gtin_sparql_json (1 route), fcc_test_report_json (1 route), musicbrainz_json (1 route),
	// podcast_index_json (2 routes), cve_org_json (1 route) and bosch_ebike_error_code_json (1 route) to dslV2 specs
	// (371 -> 359).
	// DSL v2 batch 35 (source.delimited header order/skippedRows/blank-row skip, SectionSpec.listStyle,
	// RecordTypeSpec.preserveNewlines, VarSpec.eachEntries) moved fpds_atom_xml (2 routes), public_share_csv (2 routes),
	// usgs_water_rdb (1 route), fhfa_hpi_csv (1 route), dailymed_spl_xml (2 routes), ifixit_json (2 routes),
	// threads_api_json (1 route), lemmy_json (5 routes), openstreetmap_json (2 routes), weather_gov_json (1 route),
	// nhl_api_json (1 route) and shopify_storefront_graphql_json (1 route) to pure-data dslV2 specs (359 -> 347).
	// DSL v2 batch 36 (source.json.parseJsonFields, source.delimited disableQuotes/skipShortRows/nullValues,
	// collections.tupleRows, autoColumns.labelField/keepEmptyValues, RecordTypeSpec paths/steps/unwrapField/unlessField,
	// plus 15 P35 manifest lifts) moved dkan_metastore_json (2 routes), dkan_datastore_json (1 route),
	// laserfiche_folder_json (1 route), rdap_bootstrap_json (1 route), rdap_json (2 routes), census_json (4 routes),
	// nasdaq_data_link_json (1 route), finra_brokercheck_json (3 routes), imdb_datasets_tsv (1 route),
	// state_legislatures_json (3 routes), hathitrust_json (2 routes), runsignup_json (2 routes) and bikereg_json
	// (2 routes; 22 newly pure-data routes total across 13 retired Go entry points) to pure-data dslV2 specs (347 -> 334).
	// DSL v2 batch 37 (source.html.cleanPreset html_document, op: treeText, RecordTypeSpec type: map,
	// collections stopWhere/includeParent/keepLast, source.xml.tree.select.ancestorFields, source.delimited preamble headers
	// & minNonEmptyCells, plus 27 P35 manifest lifts) moved html_document (4 routes across eur-lex, ietf-rfc, us-cfr-govinfo),
	// jira_public_json (1 route), hubspot_hubdb_json (2 routes), ffiec_cdr_json (2 routes), boarddocs_text (1 route),
	// nostr_relay_json (1 route + FormatNostrNIP01Frames), ecfr_api_json (2 routes), loc_gov_json (3 routes),
	// chronicling_america_json (3 routes), nuget_registration (2 routes), kml_placemarks (1 route) and fed_h15_csv
	// (1 route; 23 newly pure-data routes total across 12 retired Go entry points) to pure-data dslV2 specs (334 -> 322).
	// DSL v2 batch 38 ({origin} template var, RecordTypeSpec template/defaultEmpty/firstOnly/whenVar/itemVars,
	// PaginationSpec nextCursorVar/onlyWhenTruncated/pageInfo, op: treeText mode: editorjs, op: plainField mode: escapeMarkdown,
	// plus 3 P35 manifest lifts) moved bigcommerce_sitemap (1 route), vtex_product (3 routes), sap_occ_product (3 routes),
	// oracle_commerce_product (3 routes), hcl_wcs_product (2 routes), lightspeed_ecom_json (1 route), ecwid_v3_json (2 routes),
	// big_cartel_json (2 routes), medusa_product (2 routes), saleor_graphql (1 route) and prestashop_quickview
	// (1 route; 21 newly pure-data commerce twin routes total across 11 retired Go entry points) to pure-data dslV2 specs (322 -> 311).
	// DSL v2 batch 39 ({twinFetchUrl}, op: urlQuery, op: urlEncode mode: component, guard.rejectStrictJsonError,
	// source.json.resolveRefs, collections treeWalk/join, selectAll dlKv/cssAllAttr, htmlToMd.publicHttpsImagesOnly)
	// moved aem_model (2 routes), web_compat_json (3 non-streaming JSON routes), icimsPortal (3 routes),
	// spree_solidus_json (2 routes), woocommerce_catalog_page + woocommerce_product (3 routes) and
	// shopify_catalog_page + shopify_product + shopify_product_js (7 routes across shopify & used-bikes-shopify;
	// 20 newly pure-data twin routes total across 9 retired Go entry points, retiring commerceMode to 0) to pure-data dslV2 specs (311 -> 302).
	// DSL v2 batch 40 (P35 htmlRoutes shared-spec inheritance, guard.rejectWafProbe, op: rejectNegativeTitle,
	// op: cleanCompositeTitle, selectAll excludeCss/withinCss, wildcard jsonLd) moved icims_portal (1 htmlRoute),
	// all 9 wave2c_ip_archives htmlModes, all 9 wave2c_law htmlModes, opencorporates_html + state_sos_html (2 wave2c_money
	// htmlModes) and fred_html (1 wave2c_econ htmlMode; 22 newly pure-data htmlRoutes across 22 retired Go entry points)
	// to pure-data dslV2 specs (302 -> 280).
	// DSL v2 batch 41 (source.html.tables allTables & slidingPairs) retired all remaining HTML modes in
	// wave2c_health_transport (4), wave2c_science (2), wave2d_media_video (14) and wave2d_local (3) — 23 newly
	// pure-data htmlRoutes across 23 retired Go entry points (280 -> 257).
	// DSL v2 batch 42 (jsObjects.allowArray, treeWalk.walkArrays, collections.splitSep, RecordTypeSpec type: object)
	// retired all remaining Wave 2D HTML modes across wave2d_dev (12 modes / 14 htmlRoutes), wave2d_sports_misc
	// (7 modes / 7 htmlRoutes), wave2d_retail (5 modes / 5 htmlRoutes) and wave2d_jobs (4 modes / 4 htmlRoutes) —
	// 30 newly pure-data htmlRoutes across 28 retired Go entry points (257 -> 229).
	// DSL v2 batch 43 (zero new primitives; claimsOnly validate_manifest_set optimization) retired all 26 Wave 3 HTML
	// modes across wave3_scholarly (13 modes / 13 htmlRoutes), wave3_trade (8 modes / 9 htmlRoutes) and
	// wave3_community (5 modes / 5 htmlRoutes) — 27 newly pure-data htmlRoutes across 26 retired Go entry points (229 -> 203).
	// DSL v2 batch 44 (autoColumns.records.keys headers/headersSnake + col0Key, tables minCols/rowHrefField,
	// tableSeparator compactTrailingSpace, multi-occurrence locateJSValue) retired all 26 Wave 3 HTML modes across
	// wave3_regulators (10 modes), wave3_gov (5 remaining modes), wave3_finance (3 modes / 4 htmlRoutes) and
	// wave3_security_intel (8 modes) — 27 newly pure-data htmlRoutes across 26 retired Go entry points (203 -> 177).
	// DSL v2 batch 45 (source.html.nuxtData Nuxt 3 flat-array hydration, selectAll.fields.<k>.parentHeading,
	// groupBy.compactHeading) retired all 33 Wave 3 HTML modes across wave3_resale (1 mode), wave3_prop_rest_ir
	// (8 modes), wave3_cycling_oems (7 modes), wave3_edu (8 modes) and wave3_cycling_components (9 modes) —
	// 33 newly pure-data htmlRoutes across 33 retired Go entry points (177 -> 144).
	// DSL v2 batch 46 (jsonLd exactTypes/nested/resolveRefs, guard.rejectSmallPage) retired 5 universal Schema.org HTML
	// modes (vehicle, dataset, medical, event, localbusiness) — 5 newly pure-data htmlRoutes (144 -> 139).
	// DSL v2 batch 47 (guard.allowMountShell) retired 12 media, social and developer HTML modes from wave3_media_lyrics
	// (6), wave3_social_creator (3) and wave3_dev_infra (3) — 12 newly pure-data htmlRoutes (139 -> 127).
	// DSL v2 batch 48 (jsonLd microdata, emit.replaceLinks) retired 10 storefront product pages of internal/catalog and 7
	// identity pages of wave3_gtin_identity: 17 newly pure-data htmlRoutes (127 -> 110).
	// DSL v2 batch 49 (jsObjects jsLiteral, plainField textLines) retired 7 job boards of wave3_jobs_public and the UKG Pro,
	// Paylocity and Dover boards of m4_extractors: 10 newly pure-data htmlRoutes (110 -> 100).
	// DSL v2 batch 50 (jsObjects scriptTag, requirePaths, attribute) retires 10 storefront product pages (100 -> 90).
	// DSL v2 batch 51 (selectAll labelField and preceding headings, tableInnerHTML) retires 14 cycling, status page, news and
	// public catalog pages (90 -> 76).
	// DSL v2 batch 52 (unnest scalarRows) retires 15 storefront, Schema.org and help center pages (76 -> 61).
	// DSL v2 batch 53 (quotes and code files in selectAll fields) retires 15 forum, tracking, court and directory pages (61 -> 46).
	// DSL v2 batch 54 (objects keyed by id, page state from Next.js and JSON.parse) retires the last 10 HTML modes of this
	// migration: changelogs, Reddit, scores, Puppet modules, jobs, FAQs, lyrics and others (46 -> 36).
	// DSL v2 batch 55 (source.html.reactSuspense) retires the Bosch eBike help pages (36 -> 35).
	if rep1.Summary.DistinctEntryPoints.Total < 35 {
		t.Fatalf("expected >= 35 distinct Go entry points, got %d", rep1.Summary.DistinctEntryPoints.Total)
	}
	if len(rep1.WaveGuardRegexDiffs) == 0 || rep1.Summary.WaveGuardHelperTotalCopies < 6 || rep1.Summary.WaveGuardHelperTotalCopies > 25 {
		t.Fatalf("expected consolidated wave* guard/regex diff audit (6..25 copies), got %d roles / %d copies", len(rep1.WaveGuardRegexDiffs), rep1.Summary.WaveGuardHelperTotalCopies)
	}
	if rep1.ClassifierManualAudit.SampleSize != 20 || len(rep1.ClassifierManualAudit.Samples) != 20 {
		t.Fatalf("expected 20 manual audit samples, got %d", rep1.ClassifierManualAudit.SampleSize)
	}

	for _, pa := range rep1.PureDataAdapters {
		if pa.AdapterID == "shopify" || pa.AdapterID == "woocommerce" {
			t.Fatalf("%s reads catalogs with Go (catalog.platform), so it is not a pure-data adapter", pa.AdapterID)
		}
	}
	for _, ep := range rep1.EntryPoints {
		if strings.Contains(ep.File, "\\") {
			t.Fatalf("entry point %s has non-slash file path %q", ep.ID, ep.File)
		}
		if ep.Expressibility == "" {
			t.Fatalf("entry point %s missing expressibility classification", ep.ID)
		}
		// A mode must resolve past the root twin dispatchers to its own formatter. A family branch that also holds a
		// nested special case for a migrated sibling mode once made every wave2c law mode resolve to
		// formatJSONBytesTwin (so READMEs linked declarative.go and the classifier saw the whole dispatcher).
		if ep.Function == "(DeclarativeTwinMatch).formatJSONBytesTwin" || ep.Function == "(DeclarativeTwinMatch).formatTextTwinWithExt" {
			t.Fatalf("entry point %s resolved to the root dispatcher %s", ep.ID, ep.Function)
		}
	}

	// 4. Verify --check fails with non-zero exit code when stale, CRLF-drifted, or missing!
	tmpDir := t.TempDir()
	tmpJSON := filepath.Join(tmpDir, "INVENTORY.json")
	tmpMD := filepath.Join(tmpDir, "INVENTORY.md")

	if err := os.WriteFile(tmpJSON, json1, 0o644); err != nil {
		t.Fatalf("write tmpJSON: %v", err)
	}
	if err := os.WriteFile(tmpMD, md1, 0o644); err != nil {
		t.Fatalf("write tmpMD: %v", err)
	}

	// Fresh temp copies -> exit 0
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1, 0); code != 0 {
		t.Fatalf("expected exit 0 on fresh temp files, got %d: %s", code, errBuf.String())
	}

	// Case A: Mutated INVENTORY.json -> exit 1 via full runCLI(--check)
	staleJSON := append([]byte(nil), json1...)
	staleJSON[len(staleJSON)/2] ^= 0x01
	if err := os.WriteFile(tmpJSON, staleJSON, 0o644); err != nil {
		t.Fatalf("write staleJSON: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--json-out", tmpJSON, "--md-out", tmpMD, "--check"}, &outBuf, &errBuf); code == 0 {
		t.Fatal("expected non-zero exit code from runCLI --check when INVENTORY.json is stale, got 0")
	}
	if !strings.Contains(errBuf.String(), "STALE: docs/adapters/INVENTORY.json") {
		t.Fatalf("expected STALE error message for INVENTORY.json, got: %s", errBuf.String())
	}

	// Restore JSON, mutate Markdown -> exit 1
	if err := os.WriteFile(tmpJSON, json1, 0o644); err != nil {
		t.Fatalf("restore tmpJSON: %v", err)
	}
	staleMD := append([]byte(nil), md1...)
	staleMD = append(staleMD, []byte("\n<!-- drift -->\n")...)
	if err := os.WriteFile(tmpMD, staleMD, 0o644); err != nil {
		t.Fatalf("write staleMD: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1, 0); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.md is stale, got 0")
	}

	// Case C: CRLF line-ending drift -> exit 1
	crlfMD := bytes.ReplaceAll(md1, []byte("\n"), []byte("\r\n"))
	if err := os.WriteFile(tmpMD, crlfMD, 0o644); err != nil {
		t.Fatalf("write crlfMD: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1, 0); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.md has CRLF line endings, got 0")
	}

	// Case D: Missing file -> exit 1
	if err := os.Remove(tmpJSON); err != nil {
		t.Fatalf("remove tmpJSON: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1, 0); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.json is missing, got 0")
	}
}

func TestMinPureDataPctRatchetGate(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}
	rep, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport failed: %v", err)
	}
	actualPct := rep.Summary.CombinedRoutes.PureDataPct
	if actualPct <= 0 {
		t.Fatalf("expected positive pureDataPct, got %.2f", actualPct)
	}

	// 1. Threshold <= actualPct succeeds under --check.
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=23.0"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("expected --min-pure-data-pct=23.0 to pass (actual %.2f%%), got %d:\nstderr: %s", actualPct, code, errBuf.String())
	}

	// 2. Threshold > actualPct fails with clear error message and exit code 1.
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=99.9"}, &outBuf, &errBuf); code != 1 {
		t.Fatalf("expected --min-pure-data-pct=99.9 to fail with exit code 1 (actual %.2f%%), got %d:\nstderr: %s", actualPct, code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "is below --min-pure-data-pct=99.90%") {
		t.Fatalf("expected ratchet error message in stderr, got: %q", errBuf.String())
	}

	// 3. Out-of-range flag value returns exit code 2.
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=-1"}, &outBuf, &errBuf); code != 2 {
		t.Fatalf("expected invalid negative --min-pure-data-pct to return exit code 2, got %d", code)
	}
}

func TestAdapterInventoryCountsDSLV2AsPureDataAndFindsDualLayoutFixtures(t *testing.T) {
	tmpRoot := t.TempDir()
	manifestsDir := filepath.Join(tmpRoot, "internal", "extract", "manifests")
	if err := os.MkdirAll(manifestsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compiledJSON := `{
  "version": 2,
  "manifests": [
    {
      "id": "pure-v2-demo",
      "name": "Pure V2 Demo",
      "category": "developer",
      "dsl": 2,
      "domains": ["v2demo.example.com"],
      "exampleUrls": ["https://v2demo.example.com/item/1"],
      "routes": [
        {
          "match": {"exactSegments": true, "pathSegments": ["item", "1"]},
          "twin": {"id": "pure-v2-twin", "fetchUrl": "https://v2demo.example.com/api/1.json", "kind": "json", "accept": "application/json"},
          "dslV2": {"source": {"kind": "json"}, "emit": {"titleTemplate": "Demo"}}
        }
      ],
      "htmlRoutes": [
        {
          "id": "pure-v2-html",
          "match": {"exactSegments": true, "pathSegments": ["page", "1"]},
          "mode": "dsl_v2",
          "dslV2": {"source": {"kind": "html"}, "emit": {"titleTemplate": "Demo"}}
        }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(manifestsDir, "compiled.json"), []byte(compiledJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := &CodebaseIndex{
		RepoRoot: tmpRoot,
		Funcs:    map[string]*FuncInfo{},
		Packages: map[string]*ParsedPackage{},
	}
	// Stub builtin universal engines so ResolveAllEntryPoints succeeds on minimal index.
	for _, ue := range builtinGoUniversalEngines {
		idx.Funcs[ue.FuncKey] = &FuncInfo{Key: ue.FuncKey, DisplayName: ue.FuncKey, File: "internal/extract/stub.go", StartLine: 1, EndLine: 2, LOC: 2}
	}

	res, err := ResolveAllEntryPoints(idx)
	if err != nil {
		t.Fatalf("ResolveAllEntryPoints: %v", err)
	}
	if res.TwinRoutes.PureData != 1 || res.TwinRoutes.GoBacked != 0 {
		t.Fatalf("expected 1 pureData twin route and 0 Go-backed, got %+v", res.TwinRoutes)
	}
	if res.HTMLRoutes.PureData != 1 || res.HTMLRoutes.GoBacked != 0 {
		t.Fatalf("expected 1 pureData HTML route and 0 Go-backed, got %+v", res.HTMLRoutes)
	}
	if len(res.PureDataAdapters) != 1 || res.AdaptersWithGoCode != 0 {
		t.Fatalf("expected 1 pureDataOnly adapter and 0 Go-backed adapters, got pure=%d go=%d", len(res.PureDataAdapters), res.AdaptersWithGoCode)
	}

	// Verify dual-layout fixture discovery finds both co-located and legacy fixtures.
	colocDir := filepath.Join(tmpRoot, "internal", "extract", "adapters", "developer", "pure-v2-demo", "fixtures")
	legacyDir := filepath.Join(tmpRoot, "hub", "test", "fixtures", "adapters")
	if err := os.MkdirAll(colocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colocDir, "default.json"), []byte(`{"adapterId":"pure-v2-demo","mode":"twin","inputUrl":"https://v2demo.example.com/item/1","mockPayload":"{}"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "legacy.json"), []byte(`{"adapterId":"legacy","mode":"twin","inputUrl":"https://legacy.example.com/1","mockPayload":"{}"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	found, err := discoverAdapterFixtures(tmpRoot)
	if err != nil {
		t.Fatalf("discoverAdapterFixtures: %v", err)
	}
	if len(found) != 2 || found[0].relFile != "internal/extract/adapters/developer/pure-v2-demo/fixtures/default.json" || found[1].relFile != "hub/test/fixtures/adapters/legacy.json" {
		t.Fatalf("unexpected discovered fixtures: %#v", found)
	}
}
