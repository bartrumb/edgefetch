package extract

import (
	"strings"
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
	case "changelog_roadmap_html",
		"hubspot_cms_html":
		return runWave2bStatusChangelogCMSHTMLMode(mode, ctx, extractorID)
	default:
		return nil
	}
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
