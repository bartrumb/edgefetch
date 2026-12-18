package extract

import (
	"net/url"
	"strings"
)

// dispatchLegacyHTMLModeToDSLV2 runs the built-in adapter's `mode: dsl_v2` htmlRoute for a legacy HTML mode whose
// Go formatter was migrated to DSL v2. Signed packs and older manifests can still say `uses: legacy/<mode>` on an
// htmlRoute; keeping the mode name registered (and dispatching it here) keeps them loading and producing the same
// output as the adapter's own route. Host matching already happened on the caller's route, so the spec runs
// without re-matching the built-in route's hosts.
func dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
	return dispatchLegacyHTMLModeToDSLV2Route(adapterID, -1, rawHTML, baseURL, getCurrentMD, extractorID)
}

// ApplyAdapterDSLV2HTML runs the built-in adapter's dslV2 html routes on one page without matching the route's hosts,
// for callers and tests outside this package that already know which adapter they want.
func ApplyAdapterDSLV2HTML(adapterID, rawHTML, pageURL string) *DeclarativePostFetchResult {
	return ApplyAdapterDSLV2HTMLAs(adapterID, rawHTML, pageURL, adapterID)
}

// ApplyAdapterDSLV2HTMLAs is ApplyAdapterDSLV2HTML with the extractor ID that the result carries.
func ApplyAdapterDSLV2HTMLAs(adapterID, rawHTML, pageURL, extractorID string) *DeclarativePostFetchResult {
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, pageURL, nil, extractorID)
}

// dispatchLegacyHTMLModeToDSLV2Route runs a specific `htmlRoutes[routeIdx]` (or every `mode: dsl_v2` htmlRoute in
// order when routeIdx < 0) on the built-in adapter, without re-matching the built-in route's hosts.
func dispatchLegacyHTMLModeToDSLV2Route(adapterID string, routeIdx int, rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
	m := LookupBuiltInManifest(adapterID)
	if m == nil {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil
	}
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	parts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			parts[i] = dec
		} else {
			parts[i] = rp
		}
	}
	for idx, hr := range m.HTMLRoutes {
		if routeIdx >= 0 && idx != routeIdx {
			continue
		}
		if hr.Mode != "dsl_v2" || hr.DSLV2 == nil {
			continue
		}
		ctx := &htmlExtractContextDeclHTML{
			u:            u,
			baseURL:      trimmedBase,
			host:         strings.TrimSuffix(strings.ToLower(u.Hostname()), "."),
			path:         u.Path,
			parts:        parts,
			rawHTML:      rawHTML,
			getCurrentMD: getCurrentMD,
		}
		id := extractorID
		if id == "" {
			id = hr.ID
		}
		if id == "" {
			id = m.ID
		}
		var params map[string]string
		if p, ok := matchDeclarativeRoute(hr.Match, ctx.u, ctx.host, rawParts); ok {
			params = p
		}
		if out := executeDSLV2HTMLRouteGo(hr, ctx, params, id, true); out != nil {
			return out
		}
	}
	return nil
}

// registerBuiltinHTMLModesBatch51 registers the cycling, status page and public catalog modes that moved to dslV2 routes
// in DSL v2 batch 51; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesBatch51() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"specialized_html":          "specialized",
		"outdoor_retail_specs_html": "outdoor-retail-specs",
		"trailforks_mtb_html":       "trailforks-mtb-project",
		"giant_liv_html":            "giant-liv-bikes",
		"sram_docs_html":            "sram-docs",
		"bike_index_html":           "bike-index",
		"ebike_state_laws_html":     "ebike-state-laws",
		"cpsc_ebike_battery_html":   "cpsc-ebike-battery",
		"arc_xp_html":               "arc-xp",
		"statuspage_html":           "atlassian-statuspage",
		"status_page_pack_html":     "status-page-pack",
		"civicplus_agenda_html":     "civicplus",
		"courseleaf_courses_html":   "courseleaf",
		"stackexchange_html":        "stackexchange-qa",
	})
}

// registerBuiltinHTMLModesBatch55 registers the Bosch eBike help mode that moved to a dslV2 route in DSL v2 batch 55;
// called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesBatch55() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"bosch_help_html": "bosch-ebike-help",
	})
}

// registerBuiltinHTMLModesBatch54 registers the changelog, Reddit, sports and job board modes that moved to dslV2 routes
// in DSL v2 batch 54; called once by ensureBuiltinHTMLModesRegistered. The other modes of that batch stay in the tables
// of their own files.
func registerBuiltinHTMLModesBatch54() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"changelog_roadmap_html": "changelog-roadmap-pack",
		"reddit_shreddit":        "reddit-thread",
		"ncaa_espn_html":         "ncaa-espn",
		"job_boards_jsonld_html": "job-boards-jsonld-pack",
	})
}

// registerBuiltinHTMLModesBatch53 registers the forum, gist, news, directory and court modes that moved to dslV2 routes in
// DSL v2 batch 53; called once by ensureBuiltinHTMLModesRegistered. The store and media modes of that batch stay in the
// tables of their own files.
func registerBuiltinHTMLModesBatch53() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"xenforo_html":                 "xenforo-thread",
		"vanilla_forums_html":          "vanilla-forums",
		"classic_forum_pack_html":      "classic-forum-pack",
		"modern_community_pack_html":   "modern-community-pack",
		"gist_files":                   "github-gist",
		"townnews_blox_html":           "townnews-blox",
		"chambermaster_html":           "chambermaster-growthzone",
		"laserfiche_missing_repo_html": "laserfiche-weblink",
		"pacer_case_locator_html":      "pacer-case-locator",
		"state_court_portals_html":     "state-court-portals",
	})
}

// registerBuiltinHTMLModesBatch52 registers the help center, schema.org and big-box retail modes that moved to dslV2
// routes in DSL v2 batch 52; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesBatch52() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"costco_sams_club_html":     "costco-sams-club",
		"target_html":               "target",
		"schema_recipe_html":        "schema-recipe",
		"schema_software_app_html":  "schema-software-app",
		"freshdesk_portal_html":     "freshdesk-portal",
		"helpscout_docs_html":       "helpscout-docs",
		"intercom_help_html":        "intercom-help",
		"kb_platform_pack_html":     "kb-platform-pack",
		"confluence_public_html":    "confluence-public",
		"hubspot_cms_html":          "hubspot-cms",
		"servicenow_kb_html":        "servicenow-kb",
		"salesforce_knowledge_html": "salesforce-knowledge",
	})
}

// registerBuiltinHTMLModesStorefronts registers the storefront product pages that moved from internal/catalog to dslV2
// routes (DSL v2 batches 48, 50 and 52); called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesStorefronts() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"vtex_html":              "vtex",
		"sap_occ_html":           "sap-commerce-occ",
		"oracle_commerce_html":   "oracle-commerce",
		"hcl_wcs_html":           "hcl-websphere-commerce",
		"lightspeed_ecom_html":   "lightspeed-ecom",
		"smartetailing_html":     "smartetailing",
		"ecwid_html":             "ecwid",
		"big_cartel_html":        "big-cartel",
		"spree_solidus_html":     "spree-solidus",
		"saleor_html":            "saleor",
		"shopify_html":           "shopify",
		"woocommerce_html":       "woocommerce",
		"squarespace_html":       "squarespace-commerce",
		"square_online_html":     "square-online",
		"wix_stores_html":        "wix-stores",
		"medusa_html":            "medusa",
		"prestashop_html":        "prestashop",
		"sfcc_html":              "sfcc-demandware",
		"legacy_cart_html":       "legacy-cart",
		"headless_commerce_html": "headless-commerce",
	})
}

// registerDSLV2DispatchHTMLModes registers each migrated legacy HTML mode as a dispatcher to its adapter's dslV2 route.
func registerDSLV2DispatchHTMLModes(modeToAdapter map[string]string) {
	for mode, adapterID := range modeToAdapter {
		id := adapterID
		registerExternalHTMLModeLazyBuiltin(mode, func(rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
			return dispatchLegacyHTMLModeToDSLV2(id, rawHTML, baseURL, getCurrentMD, extractorID)
		})
	}
}
