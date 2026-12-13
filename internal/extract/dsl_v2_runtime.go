package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func isValidRouteUsesGo(uses string) (prefix, name string, ok bool) {
	slash := strings.IndexByte(uses, '/')
	if slash <= 0 || slash == len(uses)-1 {
		return "", "", false
	}
	prefix = uses[:slash]
	switch prefix {
	case "shared", "engines", "self", "legacy":
	default:
		return "", "", false
	}
	name = uses[slash+1:]
	if len(name) == 0 || len(name) > 96 {
		return "", "", false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLowerNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isUpper := c >= 'A' && c <= 'Z'
		if i == 0 && !isLowerNum {
			return "", "", false
		}
		// Allow `:` + uppercase only in optional legacy kind disambiguator (`jsonMode:`, `textMode:`, `commerceMode:`, `htmlMode:`).
		if !isLowerNum && !isUpper && c != '_' && c != '.' && c != '-' && c != ':' {
			return "", "", false
		}
		if isUpper && prefix != "legacy" {
			return "", "", false
		}
	}
	if prefix != "legacy" && strings.IndexByte(name, ':') >= 0 {
		return "", "", false
	}
	return prefix, name, true
}

func isPrintableASCIIRangeGo(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isZeroDeclarativeExtractSpec(e DeclarativeExtractSpec) bool {
	return reflect.ValueOf(e).IsZero()
}

func isKnownUniversalEngineNameGo(name string) bool {
	switch name {
	case "universalEngine",
		"universal_delimited_csv_tsv",
		"universal_gatsby_pagedata_twin",
		"universal_git_patch",
		"universal_hackernews_html",
		"universal_icalendar",
		"universal_inertia_page_props",
		"universal_jupyter_notebook",
		"universal_llms_txt",
		"universal_microdata_product",
		"universal_nextjs_rsc_flight",
		"universal_openapi_spec",
		"universal_pdf_text",
		"universal_platform_companion_twin",
		"universal_rss_atom_feed_xml",
		"universal_schema_org_jsonld",
		"universal_source_code",
		"universal_ssr_hydration",
		"universal_substack_preload_html",
		"universal_vcard",
		"universal_wordpress_rest_twin",
		"universal_youtube_watch_html",
		"schema-org", "shopify", "woocommerce", "mediawiki":
		return true
	default:
		return false
	}
}

func isKnownCommerceModeGo(mode string) bool {
	switch mode {
	case "shopify_product", "shopify_product_js", "shopify_catalog_page",
		"woocommerce_catalog_page", "woocommerce_product", "squarespace_json",
		"bigcommerce_sitemap", "sfcc_variation", "magento2_render_info",
		"vtex_product", "sap_occ_product", "oracle_commerce_product",
		"hcl_wcs_product", "lightspeed_ecom_json", "ecwid_v3_json",
		"big_cartel_json", "spree_solidus_json", "medusa_product",
		"saleor_graphql", "prestashop_quickview":
		return true
	default:
		return getExternalCommerceMode(mode) != nil
	}
}

func isKnownJSONModeGo(mode string) bool {
	if mode == "" {
		return false
	}
	switch mode {
	case "nuget_registration", "paylocity_feed":
		return true
	}
	return isWave2aOr2bJSONMode(mode) || IsWave2cLawJSONMode(mode) || IsWave2cMoneyJSONMode(mode) ||
		IsWave2cEconJSONMode(mode) || IsWave2cHealthTransportJSONMode(mode) || IsWave2cScienceJSONMode(mode) ||
		IsWave2cIpArchivesJSONMode(mode) || IsWave2dRetailJSONMode(mode) || IsWave2dMediaVideoJSONMode(mode) ||
		IsWave2dJobsJSONMode(mode) || IsWave2dDevJSONMode(mode) || IsWave2dLocalJSONMode(mode) ||
		IsWave2dSportsMiscJSONMode(mode) || IsRound2JSONMode(mode) || IsBoschEbikeErrorCodeJSONMode(mode) ||
		IsWave2UpgradedJSONMode(mode) || IsWave3GovJSONMode(mode) || IsWave3EduJSONMode(mode) ||
		IsWave3JobsPublicJSONMode(mode) || IsWave3CommunityJSONMode(mode) ||
		IsWave3StoreAddonsJSONMode(mode) || IsWave3TradeJSONMode(mode) || IsWave3RegulatorsJSONMode(mode) ||
		IsWave3RegulatorsHealthJSONMode(mode) || IsWave3ScholarlyJSONMode(mode) || isWave3SecurityIntelJSONMode(mode) ||
		IsWave3DevInfraJSONMode(mode) || IsWave3CyclingComponentsJSONMode(mode) ||
		IsWave3GTINIdentityJSONMode(mode) || IsWave3MediaLyricsJSONMode(mode) ||
		IsWave3FinanceJSONMode(mode) || IsWave3SocialCreatorJSONMode(mode)
}

func isKnownTextModeGo(mode string) bool {
	if mode == "" {
		return false
	}
	switch mode {
	case "icimsPortal", "html_document", "kml_placemarks", "yaml_frontmatter_card",
		"frontmatter_card", "code_or_markdown_by_path", "git_patch":
		return true
	}
	return IsWave2cMoneyTextMode(mode) || IsWave2cHealthTransportTextMode(mode) || IsWave2cScienceTextMode(mode) ||
		IsWave2dRetailTextMode(mode) || IsWave2dMediaVideoTextMode(mode) || IsWave2dDevTextMode(mode) ||
		IsWave2dLocalTextMode(mode) || IsWave2dSportsMiscTextMode(mode) || IsWave3GovTextMode(mode) ||
		IsWave3TradeTextMode(mode) || IsWave3RegulatorsHealthTextMode(mode) ||
		IsWave3ScholarlyTextMode(mode) || isWave3SecurityIntelTextMode(mode) || IsWave3DevInfraTextMode(mode) ||
		IsWave3GTINIdentityTextMode(mode) || IsWave3MediaLyricsTextMode(mode) || IsWave3FinanceTextMode(mode)
}

func isPureDataHTMLModeGo(mode string) bool {
	switch mode {
	case "dom", "embedded_json", "xml_items_table", "markdown_clean", "dsl_v2":
		return true
	default:
		return false
	}
}

func isKnownGoHTMLModeGo(mode string) bool {
	if mode == "" || isPureDataHTMLModeGo(mode) {
		return false
	}
	switch mode {
	case "shopify_html", "woocommerce_html", "icims_portal", "gist_files",
		"reddit_shreddit", "xenforo_html", "squarespace_html", "bigcommerce_html",
		"sfcc_html", "shopware_magento_html", "bosch_help_html",
		"ukg_pro_html", "paylocity_html", "dover_html", "sitecore_jss_html",
		"vtex_html", "sap_occ_html", "oracle_commerce_html",
		"hcl_wcs_html", "lightspeed_ecom_html", "algolia_html", "searchspring_html",
		"bazaarvoice_html", "powerreviews_html", "yotpo_html", "stockist_html",
		"storemapper_html", "storerocket_html", "yext_locator_html", "smartetailing_html",
		"aem_html", "townnews_blox_html",
		"ecwid_html", "big_cartel_html", "wix_stores_html", "square_online_html",
		"spree_solidus_html", "medusa_html", "saleor_html", "prestashop_html",
		"legacy_cart_html", "headless_commerce_html", "constructor_io_html",
		"bloomreach_discovery_html", "klevu_html", "coveo_html", "small_search_html",
		"okendo_html", "judgeme_html", "stamped_loox_junip_html",
		"dealer_locator_pack_html",
		"freshdesk_portal_html", "intercom_help_html",
		"helpscout_docs_html", "kb_platform_pack_html", "servicenow_kb_html",
		"salesforce_knowledge_html", "confluence_public_html", "notion_public_site_html",
		"vanilla_forums_html", "classic_forum_pack_html", "modern_community_pack_html",
		"changelog_roadmap_html", "hubspot_cms_html":
		return true
	}
	return IsWave2cLawHTMLMode(mode) || IsWave2cMoneyHTMLMode(mode) || IsWave2cEconHTMLMode(mode) ||
		IsWave2cHealthTransportHTMLMode(mode) || IsWave2cScienceHTMLMode(mode) || IsWave2cIpArchivesHTMLMode(mode) ||
		IsWave2dRetailHTMLMode(mode) || IsWave2dMediaVideoHTMLMode(mode) || IsWave2dJobsHTMLMode(mode) ||
		IsWave2dDevHTMLMode(mode) || IsWave2dLocalHTMLMode(mode) || IsWave2dSportsMiscHTMLMode(mode) ||
		IsRound2HTMLMode(mode) || getExternalHTMLModeLazy(mode) != nil
}

// resolveTwinUsesToExtractGo maps a route-level `uses:` reference (`legacy/<mode>` or `legacy/<kind>:<mode>`)
// to its equivalent DeclarativeExtractSpec for Go twin dispatch.
func resolveTwinUsesToExtractGo(uses, twinKind string) (ext DeclarativeExtractSpec, isLegacy bool, err error) {
	prefix, name, ok := isValidRouteUsesGo(uses)
	if !ok {
		return DeclarativeExtractSpec{}, false, fmt.Errorf("invalid uses %q: must match ^(shared|engines|self|legacy)/[a-z0-9][a-z0-9_.:-]{0,95}$", uses)
	}
	if prefix != "legacy" {
		return DeclarativeExtractSpec{}, false, nil
	}
	if colon := strings.IndexByte(name, ':'); colon > 0 {
		kindPart := name[:colon]
		modePart := name[colon+1:]
		switch kindPart {
		case "commerceMode":
			if !isKnownCommerceModeGo(modePart) {
				return DeclarativeExtractSpec{}, false, fmt.Errorf("unknown legacy commerceMode %q in uses %q", modePart, uses)
			}
			return DeclarativeExtractSpec{CommerceMode: modePart}, true, nil
		case "jsonMode":
			if !isKnownJSONModeGo(modePart) {
				return DeclarativeExtractSpec{}, false, fmt.Errorf("unknown legacy jsonMode %q in uses %q", modePart, uses)
			}
			return DeclarativeExtractSpec{JSONMode: modePart}, true, nil
		case "textMode":
			if modePart == "icimsPortal" {
				return DeclarativeExtractSpec{IcimsPortal: true}, true, nil
			}
			if !isKnownTextModeGo(modePart) {
				return DeclarativeExtractSpec{}, false, fmt.Errorf("unknown legacy textMode %q in uses %q", modePart, uses)
			}
			return DeclarativeExtractSpec{TextMode: modePart}, true, nil
		default:
			return DeclarativeExtractSpec{}, false, fmt.Errorf("unsupported legacy kind %q in uses %q (expected jsonMode, textMode, or commerceMode)", kindPart, uses)
		}
	}

	if name == "web_compat_json" {
		if twinKind == "text" {
			return DeclarativeExtractSpec{TextMode: "web_compat_json"}, true, nil
		}
		return DeclarativeExtractSpec{JSONMode: "web_compat_json"}, true, nil
	}
	if isKnownCommerceModeGo(name) {
		return DeclarativeExtractSpec{CommerceMode: name}, true, nil
	}
	if name == "icimsPortal" {
		return DeclarativeExtractSpec{IcimsPortal: true}, true, nil
	}
	if isKnownTextModeGo(name) {
		return DeclarativeExtractSpec{TextMode: name}, true, nil
	}
	if isKnownJSONModeGo(name) {
		return DeclarativeExtractSpec{JSONMode: name}, true, nil
	}
	return DeclarativeExtractSpec{}, false, fmt.Errorf("unknown legacy twin formatter mode %q in uses %q", name, uses)
}

func resolveHTMLUsesToLegacyModeGo(uses string) (mode string, isLegacy bool, err error) {
	prefix, name, ok := isValidRouteUsesGo(uses)
	if !ok {
		return "", false, fmt.Errorf("invalid uses %q: must match ^(shared|engines|self|legacy)/[a-z0-9][a-z0-9_.:-]{0,95}$", uses)
	}
	if prefix != "legacy" {
		return "", false, nil
	}
	modeCand := name
	if strings.HasPrefix(name, "htmlMode:") {
		modeCand = strings.TrimPrefix(name, "htmlMode:")
	} else if strings.IndexByte(name, ':') >= 0 {
		return "", false, fmt.Errorf("unsupported legacy kind in htmlRoute uses %q (expected htmlMode:<mode> or legacy/<mode>)", uses)
	}
	if isPureDataHTMLModeGo(modeCand) {
		return "", false, fmt.Errorf("pure-data HTML mode %q must be set via mode: %q rather than uses: %q", modeCand, modeCand, uses)
	}
	if !isKnownGoHTMLModeGo(modeCand) && !isKnownUniversalEngineNameGo(modeCand) {
		return "", false, fmt.Errorf("unknown legacy HTML formatter mode %q in uses %q", modeCand, uses)
	}
	return modeCand, true, nil
}

// ResolveRouteUsesKindAndMode resolves a route's `uses:` identifier to its canonical `(kind, mode)` pair
// (e.g. `("jsonMode", "congress_gov_json")`, `("htmlMode", "congress_gov_html")`, or `("uses", "shared/foo")`).
func ResolveRouteUsesKindAndMode(uses string, isHTML bool, twinKind string) (kind, mode string) {
	if isHTML {
		if m, ok, err := resolveHTMLUsesToLegacyModeGo(uses); err == nil && ok {
			return "htmlMode", m
		}
		return "uses", uses
	}
	if ext, ok, err := resolveTwinUsesToExtractGo(uses, twinKind); err == nil && ok {
		switch {
		case ext.CommerceMode != "":
			return "commerceMode", ext.CommerceMode
		case ext.JSONMode != "":
			return "jsonMode", ext.JSONMode
		case ext.TextMode != "":
			return "textMode", ext.TextMode
		case ext.IcimsPortal:
			return "textMode", "icimsPortal"
		}
	}
	return "uses", uses
}

func validateRouteUsesFieldsGo(scope, uses string, params map[string]string, justification string, isHTML bool, twinKind string) error {
	prefix, _, ok := isValidRouteUsesGo(uses)
	if !ok {
		return fmt.Errorf("%s.uses %q must match ^(shared|engines|self|legacy)/[a-z0-9][a-z0-9_.:-]{0,95}$", scope, uses)
	}
	if len(params) > 16 {
		return fmt.Errorf("%s.params exceeds 16 entries", scope)
	}
	for pk, pv := range params {
		if !isPrintableASCIIRangeGo(pk, 1, 64) || !isPrintableASCIIRangeGo(pv, 0, 512) {
			return fmt.Errorf("%s.params[%q] must be printable ASCII (key <= 64, val <= 512)", scope, pk)
		}
	}
	if justification != "" && !isPrintableASCIIRangeGo(justification, 1, 512) {
		return fmt.Errorf("%s.justification must be printable ASCII <= 512 chars", scope)
	}
	if prefix == "legacy" {
		if isHTML {
			_, _, err := resolveHTMLUsesToLegacyModeGo(uses)
			return err
		}
		_, _, err := resolveTwinUsesToExtractGo(uses, twinKind)
		return err
	}
	if strings.TrimSpace(justification) == "" {
		return fmt.Errorf("%s.uses %q requires a non-empty justification", scope, uses)
	}
	return nil
}

// dslVarConvertsHTML reports whether a var runs the HTML-to-Markdown converter (`format: html_to_md` or an
// `htmlToMd` step), the only conversions whose links `collectLinks` can capture.
func dslVarConvertsHTML(v dsl.VarSpec) bool {
	if v.Format == "html_to_md" {
		return true
	}
	for _, st := range v.Steps {
		if st.Op == "htmlToMd" {
			return true
		}
	}
	return false
}

func validateDSLV2VarGo(scope string, v dsl.VarSpec) error {
	if reason := dsl.ValidateEachSpec(v, 0); reason != "" {
		return fmt.Errorf("%s: %s", scope, reason)
	}
	return validateDSLV2VarBodyGo(scope, v)
}

// validateDSLV2VarBodyGo checks one var and, recursively, the element var of its `each`.
func validateDSLV2VarBodyGo(scope string, v dsl.VarSpec) error {
	if v.Each != nil {
		if err := validateDSLV2VarBodyGo(scope+".each", *v.Each); err != nil {
			return err
		}
	}
	for _, name := range sortedMapKeys(v.EachVars) {
		if err := validateDSLV2VarBodyGo(scope+".eachVars."+name, v.EachVars[name]); err != nil {
			return err
		}
	}
	if reason := dsl.ValidateCaseInsensitiveVar(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateRegexSplit(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateCSSHTMLToMdExclude(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidatePathTypes(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateAggregateVar(v); reason != "" {
		return fmt.Errorf("%s: %s", scope, reason)
	}
	if reason := dsl.ValidatePreferWhere(v.PreferWhere); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if v.MainContentMd && len(v.CSSHTMLToMd) > 0 {
		return fmt.Errorf("%s.mainContentMd cannot be combined with cssHtmlToMd", scope)
	}
	if v.CSSHTMLToMdNoImages && len(v.CSSHTMLToMd) == 0 {
		return fmt.Errorf("%s.cssHtmlToMdNoImages requires cssHtmlToMd", scope)
	}
	if v.CollectLinks && !dslVarConvertsHTML(v) {
		return fmt.Errorf("%s.collectLinks requires format html_to_md or an htmlToMd step", scope)
	}
	if v.RegexExtract != nil {
		if v.RegexExtract.Pattern == "" || len(v.RegexExtract.Pattern) > 512 {
			return fmt.Errorf("%s.regexExtract.pattern must be 1..512 chars", scope)
		}
		if _, err := regexp.Compile("(?i)" + v.RegexExtract.Pattern); err != nil {
			return fmt.Errorf("%s.regexExtract.pattern invalid RE2: %w", scope, err)
		}
		switch v.RegexExtract.Source {
		case "", "doc_text_and_img_alts", "probe", "raw":
		default:
			return fmt.Errorf("%s.regexExtract.source %q must be doc_text_and_img_alts, probe or raw", scope, v.RegexExtract.Source)
		}
	}
	if v.LenOf != "" {
		if len(v.LenOf) > 256 {
			return fmt.Errorf("%s.lenOf must be <= 256 chars", scope)
		}
		if len(v.Paths) > 0 || v.Literal != "" || v.Template != "" || len(v.CoalesceVars) > 0 {
			return fmt.Errorf("%s.lenOf cannot be combined with paths, literal, template or coalesceVars", scope)
		}
	}
	return validateDSLV2StepsSliceGo(scope, v.Steps, dsl.MaxPipelineSteps)
}

func validateDSLV2StepsSliceGo(scope string, steps []dsl.StepSpec, maxSteps int) error {
	if len(steps) > maxSteps {
		return fmt.Errorf("%s.steps exceeds MaxPipelineSteps (%d)", scope, maxSteps)
	}
	for si, st := range steps {
		switch st.Op {
		case "parseJson", "path", "resolveUrl",
			"split", "join", "replaceLiteral", "trimPrefix", "trimSuffix", "stripFrontmatter",
			"truncate", "case", "slugToTitle", "urlSlugTitle", "rejectNegativeTitle", "cleanCompositeTitle",
			"trim", "stripTags", "stripLeadingH1", "demoteH1", "htmlToMd",
			"coalesce", "lookup", "when", "boolMap",
			"formatDate", "formatCurrency", "formatNumber", "formatBytes", "formatDuration", "formatUnit",
			"count", "sum", "max", "min",
			"regex", "math", "joinNonEmpty", "urlEncode", "urlDecode", "urlQuery",
			"checkDigit", "sanitizeUntrusted", "plainField", "toInt", "treeText":
		default:
			return fmt.Errorf("%s.steps[%d].op %q is unsupported", scope, si, st.Op)
		}
		if reason := dsl.ValidateAggregateStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateURLSlugTitleStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateTitleStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if st.Op == "toInt" {
			if reason := dsl.ValidateToIntStep(st); reason != "" {
				return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
			}
		}
		if reason := dsl.ValidateDateFormatSpec(st.Date); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateTextSanitizeStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateURLQueryStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if err := dsl.ValidateScalarStep(st); err != nil {
			return fmt.Errorf("%s.steps[%d].%w", scope, si, err)
		}
		if st.MaxBytes < 0 || st.MaxBytes > dsl.MaxParseJSONBytes {
			return fmt.Errorf("%s.steps[%d].maxBytes (%d) out of range 0..%d", scope, si, st.MaxBytes, dsl.MaxParseJSONBytes)
		}
		if st.MaxDepth < 0 || st.MaxDepth > dsl.MaxParseJSONDepth {
			return fmt.Errorf("%s.steps[%d].maxDepth (%d) out of range 0..%d", scope, si, st.MaxDepth, dsl.MaxParseJSONDepth)
		}
		if len(st.Map) > dsl.MaxLookupEntries {
			return fmt.Errorf("%s.steps[%d].map exceeds MaxLookupEntries (%d)", scope, si, dsl.MaxLookupEntries)
		}
	}
	return nil
}

var (
	dslConditionSpecType  = reflect.TypeOf(dsl.ConditionSpec{})
	dslGuardSpecType      = reflect.TypeOf(dsl.GuardSpec{})
	dslShapePredicateType = reflect.TypeOf(dsl.ShapePredicate{})
	dslDelimitedSpecType  = reflect.TypeOf(dsl.DelimitedSpec{})
	dslResolveRefSpecType = reflect.TypeOf(dsl.ResolveRefSpec{})
)

// validateDSLV2ConditionsGo walks a spec and checks every ConditionSpec against the PRIMITIVES-RFC P3 bounds
// (op, depth, leaves, RE2 pattern). Guard rejectWhen/requireWhen and variant when.condition run before
// vars exist, so they may not use var/valueVar.
func validateDSLV2ConditionsGo(v reflect.Value, path string, allowVars bool) error {
	return walkDSLV2Conditions(v, newWalkPath(path), allowVars)
}

// walkDSLV2Conditions skips subtrees whose type cannot hold a ConditionSpec and renders the
// error path only on failure; the checks and their order are those of the eager walk it replaced.
func walkDSLV2Conditions(v reflect.Value, path *walkPath, allowVars bool) error {
	if !mayHoldConditionSpec.may(v.Type()) {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkDSLV2Conditions(v.Elem(), path, allowVars)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			path.index(i)
			err := walkDSLV2Conditions(v.Index(i), path, allowVars)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			path.mapKey(iter.Key())
			err := walkDSLV2Conditions(iter.Value(), path, allowVars)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Struct:
		t := v.Type()
		if t == dslConditionSpecType {
			if err := dsl.ValidateConditionTree(v.Interface().(dsl.ConditionSpec), allowVars); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			return nil
		}
		for _, f := range exportedFieldMeta(t) {
			childAllow := allowVars
			if (t == dslGuardSpecType && (f.goName == "RejectWhen" || f.goName == "RequireWhen")) ||
				(t == dslShapePredicateType && f.goName == "Condition") ||
				(t == dslDelimitedSpecType && f.goName == "Where") ||
				(t == dslResolveRefSpecType && f.goName == "PoolWhere") {
				childAllow = false
			}
			path.field(f.name)
			err := walkDSLV2Conditions(v.Field(f.index), path, childAllow)
			path.pop()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// isDSLV2PathField reports whether a JSON field name holds dot-path expressions (`path`, `paths`,
// `*Path`, `*Paths`, `lenOf`). Mirrors isDslV2PathKey in hub/scripts/adapter-schema-and-docs.mjs.
func isDSLV2PathField(name string) bool {
	return name == "path" || name == "paths" || name == "lenOf" ||
		strings.HasSuffix(name, "Path") || strings.HasSuffix(name, "Paths")
}

// validateDSLV2PathsGo walks a spec and checks every path-ish string against the PRIMITIVES-RFC P5
// bounds (dsl.ValidatePathExpr). inPath is true below a path-ish field (e.g. the elements of `paths`).
func validateDSLV2PathsGo(v reflect.Value, path string, inPath bool) error {
	return walkDSLV2Paths(v, newWalkPath(path), inPath)
}

// walkDSLV2Paths outside a path-ish field skips subtrees whose type has no path-ish field below it.
func walkDSLV2Paths(v reflect.Value, path *walkPath, inPath bool) error {
	if !inPath && !mayHoldPathField.may(v.Type()) {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkDSLV2Paths(v.Elem(), path, inPath)
	case reflect.String:
		if inPath {
			if err := dsl.ValidatePathExpr(v.String()); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			path.index(i)
			err := walkDSLV2Paths(v.Index(i), path, inPath)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			path.mapKey(iter.Key())
			err := walkDSLV2Paths(iter.Value(), path, inPath)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Struct:
		for _, f := range exportedFieldMeta(v.Type()) {
			// Same rule as validateDslV2PathExprs in JS: the field name decides, and string fields of an
			// object under a path-ish field (e.g. dynamicKeyPath.base) stay path-ish.
			childIn := isDSLV2PathField(f.name) || (inPath && f.typ.Kind() == reflect.String)
			path.field(f.name)
			err := walkDSLV2Paths(v.Field(f.index), path, childIn)
			path.pop()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// validateDSLV2RecordTypesGo mirrors validateDslV2RecordTypes in hub/scripts/adapter-schema-and-docs.mjs (PRIMITIVES-RFC P1).
func validateDSLV2RecordTypesGo(scope string, rt map[string]dsl.RecordTypeSpec) error {
	if len(rt) > 64 {
		return fmt.Errorf("%s: at most 64 typed record fields", scope)
	}
	keys := make([]string, 0, len(rt))
	for k := range rt {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		// The per-entry rules (types, bounds and the `type: objects` sub-field tree) live in dsl.ValidateRecordTypeSpec.
		if msg := dsl.ValidateRecordTypeSpec(rt[k], 0); msg != "" {
			return fmt.Errorf("%s.%s: %s", scope, k, msg)
		}
		if err := validateDSLV2RecordTypeStepsGo(scope+"."+k, rt[k]); err != nil {
			return err
		}
	}
	return nil
}

func validateDSLV2RecordTypeStepsGo(scope string, ts dsl.RecordTypeSpec) error {
	if len(ts.Steps) > 0 {
		if err := validateDSLV2StepsSliceGo(scope, ts.Steps, dsl.MaxRecordTypeSteps); err != nil {
			return err
		}
	}
	for _, ivk := range sortedMapKeys(ts.ItemVars) {
		if err := validateDSLV2VarGo(scope+".itemVars."+ivk, ts.ItemVars[ivk]); err != nil {
			return err
		}
	}
	for _, fk := range sortedMapKeys(ts.Fields) {
		if err := validateDSLV2RecordTypeStepsGo(scope+".fields."+fk, ts.Fields[fk]); err != nil {
			return err
		}
	}
	return nil
}

func validateDSLV2SpecGo(scope string, spec dsl.Spec, depth int) error {
	if depth > 4 {
		return fmt.Errorf("%s: dslV2 variant/fallback nesting exceeds depth 4", scope)
	}
	if depth == 0 {
		if err := validateDSLV2ConditionsGo(reflect.ValueOf(spec), scope, true); err != nil {
			return err
		}
		if err := validateDSLV2PathsGo(reflect.ValueOf(spec), scope, false); err != nil {
			return err
		}
	}
	if spec.DSL != 0 && spec.DSL != dsl.Version2 {
		return fmt.Errorf("%s.dsl (%d) must be 2 when set", scope, spec.DSL)
	}
	if spec.Defaults != nil {
		// PRIMITIVES-RFC P10: dsl.Spec.UnmarshalJSON merges `defaults` into the branches validated below.
		return fmt.Errorf("%s.defaults must be resolved by decoding the spec from JSON", scope)
	}
	if len(spec.Variants) > dsl.MaxVariants {
		return fmt.Errorf("%s.variants (%d) exceeds MaxVariants (%d)", scope, len(spec.Variants), dsl.MaxVariants)
	}
	if msg := dsl.ValidateNeverGuard(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateFallbackUnlessVars(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for i, vr := range spec.Variants {
		if err := validateDSLV2SpecGo(fmt.Sprintf("%s.variants[%d].extract", scope, i), vr.Spec, depth+1); err != nil {
			return err
		}
	}
	if spec.Fallback != nil {
		if err := validateDSLV2SpecGo(scope+".fallback", *spec.Fallback, depth+1); err != nil {
			return err
		}
	}
	if len(spec.Variants) == 0 || spec.Source.Kind != "" {
		switch spec.Source.Kind {
		case "json", "html", "hydration", "xml", "delimited", "text":
		default:
			return fmt.Errorf("%s.source.kind %q must be one of json, html, hydration, xml, delimited, text", scope, spec.Source.Kind)
		}
	}
	if msg := dsl.ValidateRejectSmallPage(spec.Guard); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateAllowMountShell(spec.Guard); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateReplaceLinks(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if js := spec.Source.JSON; js != nil {
		switch js.EmbeddedFrom {
		case "", "inertia_data_page", "script_id", "data_attr", "xssi":
		default:
			return fmt.Errorf("%s.source.json.embeddedFrom %q is invalid", scope, js.EmbeddedFrom)
		}
		if js.ParallelArrays != nil && (js.ParallelArrays.MaxItems < 0 || js.ParallelArrays.MaxItems > dsl.MaxCollectionItems) {
			return fmt.Errorf("%s.source.json.parallelArrays.maxItems (%d) out of range 0..%d", scope, js.ParallelArrays.MaxItems, dsl.MaxCollectionItems)
		}
		if msg := dsl.ValidateHTMLFragments(js.HTMLFragments); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if msg := dsl.ValidateParseJSONFields(js.ParseJSONFields); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if msg := dsl.ValidateResolveRefs(js.ResolveRefs); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
	}
	if hs := spec.Source.HTML; hs != nil {
		switch hs.CleanPreset {
		case "", "ietf_rfc", "jsr_io", "mediawiki", "html_document":
		default:
			return fmt.Errorf("%s.source.html.cleanPreset %q is invalid", scope, hs.CleanPreset)
		}
		if msg := dsl.ValidateHTMLScriptState(hs, scope+".source.html"); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		for k, sa := range hs.SelectAll {
			if strings.TrimSpace(sa.CSS) == "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.css is required", scope, k)
			}
			if sa.MaxItems < 0 || sa.MaxItems > dsl.MaxSelectAllItems {
				return fmt.Errorf("%s.source.html.selectAll.%s.maxItems (%d) out of range 0..%d", scope, k, sa.MaxItems, dsl.MaxSelectAllItems)
			}
			if msg := dsl.ValidateSelectAllRichText(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
			if msg := dsl.ValidateSelectAllStructuredFields(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
			if msg := dsl.ValidateSelectAllExcludeCSS(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
		}
		for k, tb := range hs.Tables {
			if tb.Mode != "" && tb.Mode != "rows" && tb.Mode != "kv" {
				return fmt.Errorf("%s.source.html.tables.%s.mode %q must be rows or kv", scope, k, tb.Mode)
			}
			if tb.MaxRows < 0 || tb.MaxRows > dsl.MaxTableRows {
				return fmt.Errorf("%s.source.html.tables.%s.maxRows (%d) out of range 0..%d", scope, k, tb.MaxRows, dsl.MaxTableRows)
			}
			if tb.MaxCols < 0 || tb.MaxCols > dsl.MaxTableCols {
				return fmt.Errorf("%s.source.html.tables.%s.maxCols (%d) out of range 0..%d", scope, k, tb.MaxCols, dsl.MaxTableCols)
			}
			if msg := dsl.ValidateHTMLTableExt(tb); msg != "" {
				return fmt.Errorf("%s.source.html.tables.%s.%s", scope, k, msg)
			}
		}
	}
	if hy := spec.Source.Hydration; hy != nil {
		if hy.MaxBytes < 0 || hy.MaxBytes > dsl.MaxHydrationBytes {
			return fmt.Errorf("%s.source.hydration.maxBytes (%d) out of range 0..%d", scope, hy.MaxBytes, dsl.MaxHydrationBytes)
		}
		if hy.MaxDepth < 0 || hy.MaxDepth > dsl.MaxHydrationDepth {
			return fmt.Errorf("%s.source.hydration.maxDepth (%d) out of range 0..%d", scope, hy.MaxDepth, dsl.MaxHydrationDepth)
		}
	}
	if xm := spec.Source.XML; xm != nil {
		switch xm.Mode {
		case "", "items", "items_table", "jats_article", "tree":
		default:
			return fmt.Errorf("%s.source.xml.mode %q is invalid", scope, xm.Mode)
		}
		if msg := dsl.ValidateXMLTree(xm); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if xm.MaxItems < 0 || xm.MaxItems > dsl.MaxXMLItems {
			return fmt.Errorf("%s.source.xml.maxItems (%d) out of range 0..%d", scope, xm.MaxItems, dsl.MaxXMLItems)
		}
		for ti, itag := range xm.ItemTags {
			if strings.TrimSpace(itag) == "" || strings.ContainsAny(itag, "/<> \t\r\n") {
				return fmt.Errorf("%s.source.xml.itemTags[%d] %q contains invalid tag characters", scope, ti, itag)
			}
		}
		for fk, fs := range xm.Fields {
			for ti, ftag := range fs.Tags {
				tagPart := ftag
				if at := strings.IndexByte(tagPart, '@'); at >= 0 {
					tagPart = tagPart[:at]
				}
				if br := strings.IndexByte(tagPart, '['); br >= 0 {
					tagPart = tagPart[:br]
				}
				if strings.TrimSpace(tagPart) == "" || strings.ContainsAny(tagPart, "/<> \t\r\n") {
					return fmt.Errorf("%s.source.xml.fields.%s.tags[%d] %q contains invalid tag characters", scope, fk, ti, ftag)
				}
			}
		}
	}
	if msg := dsl.ValidateLineReaderSource(spec.Source); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for ck, col := range spec.Collections {
		if col.Limit < 0 || col.Limit > dsl.MaxCollectionItems {
			return fmt.Errorf("%s.collections.%s.limit (%d) out of range 0..%d", scope, ck, col.Limit, dsl.MaxCollectionItems)
		}
	}
	if msg := dsl.ValidateCollections(spec.Collections); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for vk, vs := range spec.Vars {
		if err := validateDSLV2VarGo(scope+".vars."+vk, vs); err != nil {
			return err
		}
	}
	for i, ml := range spec.Emit.MetaLine {
		if strings.ContainsAny(ml.Label, "{}") {
			return fmt.Errorf("%s.emit.metaLine[%d].label: template variables ({...}) are forbidden in labels", scope, i)
		}
	}
	for i, b := range spec.Emit.Bullets {
		if strings.ContainsAny(b.Label, "{}") {
			return fmt.Errorf("%s.emit.bullets[%d].label: template variables ({...}) are forbidden in labels", scope, i)
		}
	}
	if pg := spec.Emit.Pagination; pg != nil && pg.TotalVar != "" {
		if pg.TotalPath != "" {
			return fmt.Errorf("%s.emit.pagination: totalVar and totalPath are mutually exclusive", scope)
		}
		if len(pg.TotalVar) > 64 {
			return fmt.Errorf("%s.emit.pagination.totalVar must be <= 64 chars", scope)
		}
	}
	if len(spec.Emit.HeadingTemplate) > dsl.MaxHeadingTemplateBytes {
		return fmt.Errorf("%s.emit.headingTemplate %s", scope, dsl.HeadingTemplateErrLen)
	}
	if pg := spec.Emit.Pagination; pg != nil && len(pg.ReturnedVar) > 64 {
		return fmt.Errorf("%s.emit.pagination.returnedVar must be <= 64 chars", scope)
	}
	if msg := dsl.ValidatePagination(spec.Emit.Pagination); msg != "" {
		return fmt.Errorf("%s.emit.%s", scope, msg)
	}
	if err := validateDSLV2RecordTypesGo(scope+".emit.recordTypes", spec.Emit.RecordTypes); err != nil {
		return err
	}
	for i, sec := range spec.Emit.Sections {
		if err := validateDSLV2RecordTypesGo(fmt.Sprintf("%s.emit.sections[%d].recordTypes", scope, i), sec.RecordTypes); err != nil {
			return err
		}
		if sec.Limit < 0 || sec.Limit > dsl.MaxCollectionItems {
			return fmt.Errorf("%s.emit.sections[%d].limit (%d) out of range 0..%d", scope, i, sec.Limit, dsl.MaxCollectionItems)
		}
		if sec.TableSeparator != "" && sec.TableSeparator != dsl.TableSeparatorCompact && sec.TableSeparator != dsl.TableSeparatorCompactTrailingSpace {
			return fmt.Errorf("%s.emit.sections[%d].tableSeparator (%q) must be empty, %q or %q", scope, i, sec.TableSeparator, dsl.TableSeparatorCompact, dsl.TableSeparatorCompactTrailingSpace)
		}
		if sec.GroupBy != nil && (sec.GroupBy.MaxGroups < 0 || sec.GroupBy.MaxGroups > dsl.MaxGroups) {
			return fmt.Errorf("%s.emit.sections[%d].groupBy.maxGroups (%d) out of range 0..%d", scope, i, sec.GroupBy.MaxGroups, dsl.MaxGroups)
		}
		if msg := dsl.ValidateSectionEmptyRecord(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSectionRecordLimit(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSectionAutoColumns(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateObjectEntries(sec.ObjectEntries); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateLimitAfterRequire(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateRowNumberVar(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateLimitVar(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateListStyle(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSortKeys(sec.Sort); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		for ivk, ivs := range sec.ItemVars {
			if ivs.CollectLinks {
				return fmt.Errorf("%s.emit.sections[%d].itemVars.%s.collectLinks is only allowed on top-level vars", scope, i, ivk)
			}
			if err := validateDSLV2VarGo(fmt.Sprintf("%s.emit.sections[%d].itemVars.%s", scope, i, ivk), ivs); err != nil {
				return err
			}
		}
	}
	return nil
}

func dslSpecHasNonJatsXMLSource(spec dsl.Spec, depth int) bool {
	if depth > 5 {
		return false
	}
	// Feed-item modes run the full Markdown sanitizer; `jats_article` and `tree` (JSON-like values) do not.
	if spec.Source.Kind == "xml" && (spec.Source.XML == nil || (spec.Source.XML.Mode != "jats_article" && spec.Source.XML.Mode != "tree")) {
		return true
	}
	for _, v := range spec.Variants {
		if dslSpecHasNonJatsXMLSource(v.Spec, depth+1) {
			return true
		}
	}
	if spec.Fallback != nil && dslSpecHasNonJatsXMLSource(*spec.Fallback, depth+1) {
		return true
	}
	return false
}

func formatDSLV2TwinRouteGo(spec dsl.Spec, rawBody, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	return formatDSLV2TwinRouteWithFetchGo(spec, rawBody, origURL, "", params)
}

func formatDSLV2TwinRouteWithFetchGo(spec dsl.Spec, rawBody, origURL, fetchURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	htmlToMD := func(frag, base string) (string, []string) {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
			BaseURL:         base,
			OnlyMainContent: false,
			IncludeImages:   true,
			IsFragment:      true,
		})
		return doc.Markdown, doc.Links
	}
	usesFullMarkdownSanitizer := dslSpecHasNonJatsXMLSource(spec, 0)
	hooks := &dsl.SanitizerHooks{
		SanitizeMeta: SanitizeScrapedMeta,
		SanitizeMarkdown: func(md string) string {
			if usesFullMarkdownSanitizer {
				return escapeDangerousRawHTMLOutsideFencesDeclGo(SanitizeScrapedMarkdown(md))
			}
			return escapeDangerousRawHTMLOutsideFencesDeclGo(md)
		},
		IsSafePublicHTTPSURL:      isSafePublicHTTPSFeedURL,
		SanitizeUntrustedMarkdown: SanitizeScrapedMarkdown,
		SanitizePlainField:        dslPlainFieldHookGo,
		SanitizeRichField:         dslRichFieldHookGo,
		ResolveEncodedHTTPSURL:    dslEncodedHTTPSURLHookGo,
	}
	v2Doc, ok := dsl.Execute(spec, dsl.Input{
		Body:     rawBody,
		URL:      origURL,
		FetchURL: fetchURL,
		Params:   params,
	}, dsl.ExecuteOptions{
		HTMLToMarkdown:              htmlToMD,
		HTMLToMarkdownNoImages:      dslHTMLToMarkdownNoImagesGo,
		ExtractMainDocument:         dslExtractMainHTMLDocumentGo,
		ExtractMainMarkdownNoImages: dslExtractMainMarkdownNoImagesGo,
		Sanitizer:                   hooks,
	})
	if !ok || v2Doc == nil || strings.TrimSpace(v2Doc.Markdown) == "" {
		return nil, false
	}
	var pag *DeclarativePagination
	if p := v2Doc.Pagination; p != nil {
		pag = &DeclarativePagination{
			Page:     p.Page,
			Returned: p.Returned,
			Limit:    p.Limit,
			HasMore:  p.HasMore,
			NextURL:  p.NextURL,
		}
	}
	// Stage 3 (`dsl.Execute`) already ran `SanitizeScrapedMeta`, `escapeDangerousRawHTMLOutsideFencesDeclGo`,
	// `enforceStandaloneMetaInvariants` on `Records`, and `isSafePublicHTTPSFeedURL` on `Links`.
	return &DeclarativeFormattedDoc{
		Title:         v2Doc.Title,
		Description:   v2Doc.Description,
		Author:        v2Doc.Author,
		PublishedTime: v2Doc.PublishedTime,
		Markdown:      v2Doc.Markdown,
		Links:         v2Doc.Links,
		Records:       v2Doc.Records,
		Total:         v2Doc.Total,
		Returned:      v2Doc.Returned,
		Truncated:     v2Doc.Truncated,
		NextCursor:    v2Doc.NextCursor,
		Pagination:    pag,
	}, true
}

// dslV2Body is the page a spec reads. The readers stop at dsl.MaxHTMLBytes; a page over that loses its inline images
// first, because a few base64 pictures ahead of the text would push all of it out of reach.
func (ctx *htmlExtractContextDeclHTML) dslV2Body() string {
	if len(ctx.rawHTML) <= dsl.MaxHTMLBytes {
		return ctx.rawHTML
	}
	if ctx.dslBody == "" {
		ctx.dslBody = stripDataImageURIsDeclHTML(truncateUTF8SafeFullDocGo(ctx.rawHTML, HardMaxHTMLDocChars))
	}
	return ctx.dslBody
}

func executeDSLV2HTMLRouteGo(
	hr DeclarativeHTMLRouteSpec,
	ctx *htmlExtractContextDeclHTML,
	params map[string]string,
	extractorID string,
	sanitizeMarkdown bool,
) *DeclarativePostFetchResult {
	if hr.DSLV2 == nil {
		return nil
	}
	body := ctx.dslV2Body()
	rejected, screened := hr.DSLV2.RejectsPage(dsl.Input{Body: body, URL: ctx.baseURL, Params: params})
	if rejected {
		return nil
	}
	spec := hr.DSLV2.Spec()
	if spec == nil {
		return nil
	}
	htmlToMD := ctx.htmlToMD
	if htmlToMD == nil {
		isFragment := spec.Source.Kind == "json" && spec.Source.JSON != nil && spec.Source.JSON.EmbeddedFrom != ""
		htmlToMD = func(frag, base string) (string, []string) {
			ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
				BaseURL:         base,
				OnlyMainContent: false,
				IncludeImages:   true,
				IsFragment:      isFragment,
			})
			return ext.Markdown, ext.Links
		}
	}
	hooks := &dsl.SanitizerHooks{
		SanitizeMeta:              SanitizeScrapedMeta,
		IsSafePublicHTTPSURL:      isSafePublicHTTPSFeedURL,
		SanitizeUntrustedMarkdown: SanitizeScrapedMarkdown,
		SanitizePlainField:        dslPlainFieldHookGo,
		SanitizeRichField:         dslRichFieldHookGo,
		ResolveEncodedHTTPSURL:    dslEncodedHTTPSURLHookGo,
	}
	if sanitizeMarkdown {
		hooks.SanitizeMarkdown = SanitizeScrapedMarkdown
	}
	v2Doc, ok := dsl.Execute(*spec, dsl.Input{
		Body:               body,
		URL:                ctx.baseURL,
		Params:             params,
		CurrentMarkdown:    ctx.currentMD,
		GetCurrentMarkdown: ctx.getMD,
	}, dsl.ExecuteOptions{
		HTMLToMarkdown:              htmlToMD,
		HTMLToMarkdownNoImages:      dslHTMLToMarkdownNoImagesGo,
		JSLiteralToJSON:             dslJSLiteralToJSONGo,
		ExtractMainDocument:         dslExtractMainHTMLDocumentGo,
		ExtractMainMarkdownNoImages: dslExtractMainMarkdownNoImagesGo,
		Sanitizer:                   hooks,
		PageScreened:                screened,
	})
	if !ok || v2Doc == nil || strings.TrimSpace(v2Doc.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(&DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         v2Doc.Title,
		Description:   v2Doc.Description,
		Author:        v2Doc.Author,
		PublishedTime: v2Doc.PublishedTime,
		Markdown:      v2Doc.Markdown,
		Links:         v2Doc.Links,
		ReplaceLinks:  v2Doc.ReplaceLinks,
		Records:       v2Doc.Records,
		Total:         v2Doc.Total,
		Returned:      v2Doc.Returned,
		Truncated:     v2Doc.Truncated,
		NextCursor:    v2Doc.NextCursor,
	}, false)
}

// dslPlainFieldHookGo backs the PRIMITIVES-RFC P29 `plainField` step with the Schema.org plain-field sanitizer
// the legacy Go formatters use, so a migrated route keeps the same tag stripping, entity decoding, invisible-char
// removal, whitespace collapse, Markdown-link neutralization and cap.
func dslPlainFieldHookGo(s string, maxChars int) string {
	return SanitizeSchemaPlainField(s, maxChars)
}

// dslRichFieldHookGo backs `plainField` `mode: richMarkdown` with the Schema.org rich-text sanitizer.
func dslRichFieldHookGo(s, baseURL string, maxChars int) string {
	return SanitizeSchemaRichMarkdown(s, baseURL, nil, maxChars)
}

// dslEncodedHTTPSURLHookGo backs `resolveUrl` with `mode: encode`: the schema.org URL rules, which percent-encode
// characters that would break a Markdown link. An http link to the page's own host is returned as https.
func dslEncodedHTTPSURLHookGo(raw, baseURL string) string {
	if u := SanitizeSchemaHTTPSURL(raw, baseURL); u != "" {
		return u
	}
	raw = strings.TrimSpace(decodeBasicEntitiesSchemaGo(raw))
	if raw == "" {
		return ""
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	ref, err := base.Parse(raw)
	if err != nil || ref.Scheme != "http" || ref.Port() != "" || !strings.EqualFold(ref.Hostname(), base.Hostname()) {
		return ""
	}
	ref.Scheme = "https"
	return SanitizeSchemaHTTPSURL(ref.String(), baseURL)
}

// dslJSLiteralToJSONGo backs `jsObjects` `jsLiteral`: the balanced object literal at the start of src as strict JSON.
func dslJSLiteralToJSONGo(src string) (string, bool) {
	raw, _, ok := extractBalancedJSObjectAtM4(src, 0, len(src))
	if !ok {
		return "", false
	}
	if !json.Valid([]byte(raw)) {
		raw = normalizeJSObjectLiteralToJSONM4(raw)
	}
	return raw, json.Valid([]byte(raw))
}

// dslExtractMainHTMLDocumentGo backs `source.html.cleanPreset: "html_document"` with the shared main-content
// Readability/GFM HTML document pipeline (`OnlyMainContent: true, IncludeImages: true, SkipUniversalExtractors: true, SkipPlainText: true`).
func dslExtractMainHTMLDocumentGo(rawHTML, baseURL string) *dsl.Document {
	extDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return &dsl.Document{
		Title:         strings.TrimSpace(extDoc.Title),
		Description:   extDoc.Description,
		Author:        extDoc.Author,
		PublishedTime: extDoc.PublishedTime,
		Markdown:      extDoc.Markdown,
		Links:         extDoc.Links,
	}
}

// dslExtractMainMarkdownNoImagesGo backs `mainContentMd` with the options the legacy Go formatters used.
func dslExtractMainMarkdownNoImagesGo(rawHTML, baseURL string) (string, []string) {
	doc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown), doc.Links
}

// dslHTMLToMarkdownNoImagesGo backs the P29 `htmlToMd` `noImages` option: an HTML fragment converted without
// images and passed through the full scraped-Markdown sanitizer, as the legacy job formatters' rich text does.
func dslHTMLToMarkdownNoImagesGo(frag, base string) (string, []string) {
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:         base,
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	return strings.TrimSpace(SanitizeScrapedMarkdown(doc.Markdown)), doc.Links
}
