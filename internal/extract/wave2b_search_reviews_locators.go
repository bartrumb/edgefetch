package extract

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var wave2bJSONErrorOpts = waveJSONErrorOpts{
	CheckMetaResponseCode: true,
}

func isWave2bJSONMode(mode string) bool {
	switch mode {
	case "constructor_io",
		"bloomreach_discovery",
		"klevu",
		"coveo",
		// small_search is pure-data dslV2 (DSL v2 batch 20); the name stays for the platform twin and packs.
		"small_search",
		"okendo_reviews",
		"judgeme_reviews",
		"stamped_loox_junip_reviews",
		"dealer_locator_pack",
		// bike_index_json is pure-data dslV2 (DSL v2 batch 22); the name stays for packs.
		"bike_index_json",
		"trailforks_api_json",
		"confluence_public", // runs the confluence-public adapter's dslV2 route (PRIMITIVES-RFC P3)
		"notion_public_site",
		"vanilla_forums",
		"status_page_pack",
		"changelog_roadmap_json",
		// headless_cms_doc is pure-data dslV2 (DSL v2 batch 19); the name stays for the platform twin and packs.
		"headless_cms_doc",
		"hubspot_hubdb_json":
		return true
	default:
		return false
	}
}

func isWave2aOr2bJSONMode(mode string) bool {
	if isWave2bJSONMode(mode) {
		return true
	}
	switch mode {
	case "algolia_search",
		"searchspring_search",
		"bazaarvoice_reviews",
		"powerreviews_reviews",
		"yotpo_reviews",
		"stockist_locations",
		"storemapper_locations",
		"storerocket_locations",
		"yext_locator",
		"khoros_message",
		"statuspage_v2",
		"aem_model",
		"arc_xp_ans",
		"townnews_blox_json":
		return true
	default:
		return false
	}
}

func formatWave2bJSONMode(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "notion_public_site":
		return formatWave2bHelpCenterJSONMode(mode, parsed, params, origURL)
	default:
		return nil, false
	}
}

func runWave2bHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	switch mode {
	case "bike_index_html",
		"specialized_html",
		"outdoor_retail_specs_html",
		"trailforks_mtb_html",
		"ebike_state_laws_html",
		"cpsc_ebike_battery_html":
		return runWave2bCyclingHTMLMode(mode, ctx, extractorID)
	case "freshdesk_portal_html",
		"intercom_help_html",
		"helpscout_docs_html",
		"kb_platform_pack_html",
		"servicenow_kb_html",
		"salesforce_knowledge_html",
		"confluence_public_html",
		"notion_public_site_html":
		return runWave2bHelpCenterHTMLMode(mode, ctx, extractorID)
	case "vanilla_forums_html",
		"classic_forum_pack_html",
		"modern_community_pack_html":
		return runWave2bCommunityHTMLMode(mode, ctx, extractorID)
	case "status_page_pack_html",
		"changelog_roadmap_html",
		"hubspot_cms_html":
		return runWave2bStatusChangelogCMSHTMLMode(mode, ctx, extractorID)
	default:
		return nil
	}
}

func normalizeCurrencyWave2b(raw any) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return ""
}

func normalizeDateWave2b(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 1, true); ok {
		cand := fmt.Sprintf("%s-%s-%s", yyyy, mm, dd)
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	return ""
}

func parseValidLatLngWave2b(latVal, lngVal any) (float64, float64, bool) {
	lat, okLat := parseFiniteFloatWave2b(latVal)
	lng, okLng := parseFiniteFloatWave2b(lngVal)
	if !okLat || !okLng {
		return 0, 0, false
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return 0, 0, false
	}
	if lat == 0 && lng == 0 {
		return 0, 0, false
	}
	return math.Round(lat*1e6) / 1e6, math.Round(lng*1e6) / 1e6, true
}

func parseFiniteFloatWave2b(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func extractNextDataJSONDeclHTML(rawHTML string) string {
	pos := 0
	limit := len(rawHTML)
	if limit > 2*1024*1024 {
		limit = 2 * 1024 * 1024
	}
	scan := rawHTML[:limit]
	for pos < len(scan) {
		open, ok := findOpenTagLinearDeclHTML(scan, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.TrimSpace(idVal) == "__NEXT_DATA__"
		}, pos)
		if !ok {
			return ""
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(scan, "script", open.openEnd)
		if !okClose {
			return ""
		}
		if closeStart > open.openEnd && closeStart-open.openEnd <= 2*1024*1024 {
			return strings.TrimSpace(scan[open.openEnd:closeStart])
		}
		pos = closeEnd
	}
	return ""
}
