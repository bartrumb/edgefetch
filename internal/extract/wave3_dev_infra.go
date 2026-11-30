package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	wave3DevMaxHTMLBytes    = 2 * 1024 * 1024
	wave3DevStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3DevMaxJSONBytes    = 4 * 1024 * 1024
	wave3DevMaxTextBytes    = 4 * 1024 * 1024
	wave3DevMaxRecords      = 25
)

var (
	wave3DevRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|429|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|vercel\s+security\s+checkpoint|security\s+checkpoint|item\s+not\s+available|extension\s+not\s+found|module\s+not\s+found|plugin\s+not\s+found)(?:\b|$)`)
	wave3DevRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3DevRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3DevRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|bitbucket|artifact\s+hub|can\s+i\s+use\.\.\.\s*support\s+tables.*|chrome\s+web\s+store|visual\s+studio\s+marketplace|wordpress\s+plugins|puppet\s+forge)$`)
	wave3DevRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3DevRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3DevRxISODate       = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3DevRxVersion       = newLazyRegexp(`^[vV]?\d+(?:\.\d+){0,3}(?:[-+_][0-9A-Za-z._-]+)?$`)
	wave3DevRxPkgIdent      = newLazyRegexp(`^(?:@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9][a-zA-Z0-9._@:/+-]{0,200}$`)
	wave3DevRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3DevRxJSONLDScript  = newLazyRegexp(`(?is)<script\b[^>]*\btype\s*=\s*["']application/ld\+json["'][^>]*>(.*?)</script>`)
	wave3DevRxVSSExtScript  = newLazyRegexp(`(?is)<script\b[^>]*\bclass\s*=\s*["'][^"']*vss-extension[^"']*["'][^>]*>(.*?)</script>`)
	wave3DevRxCWSUsers      = newLazyRegexp(`(?i)\b([0-9][0-9,]{1,12})\+?\s+users\b`)
	wave3DevRxCWSVersion    = newLazyRegexp(`(?i)Version\s*</[^>]+>\s*<[^>]+>\s*([0-9][0-9A-Za-z._+-]{0,32})`)
)

// registerBuiltinHTMLModesWave3DevInfra registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3DevInfra() {
	registerWave3DevInfraHTMLModes()
}

// RegisterWave3DevInfraHTMLModes registers all Category N Developer Infrastructure HTML modes lazily.
func RegisterWave3DevInfraHTMLModes() {
	registerWave3DevInfraHTMLModes()
}

func registerWave3DevInfraHTMLModes() {
	for _, mode := range []string{
		"bitbucket_html",
		"sourceforge_launchpad_html",
		"bugzilla_html",
		"jira_public_html",
		"wordpress_plugin_html",
		"vscode_marketplace_html",
		"chrome_web_store_html",
		"artifact_hub_html",
		"puppet_forge_html",
		"apis_guru_html",
		"endoflife_html",
		"caniuse_html",
		"bundle_packagephobia_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3DevInfraRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3DevInfraHTMLMode reports whether mode is one of the 13 Category N Developer Infrastructure HTML modes (#327-#340).
func IsWave3DevInfraHTMLMode(mode string) bool {
	switch mode {
	case "bitbucket_html",
		"sourceforge_launchpad_html",
		"bugzilla_html",
		"jira_public_html",
		"wordpress_plugin_html",
		"vscode_marketplace_html",
		"chrome_web_store_html",
		"artifact_hub_html",
		"puppet_forge_html",
		"apis_guru_html",
		"endoflife_html",
		"caniuse_html",
		"bundle_packagephobia_html":
		return true
	default:
		return false
	}
}

// IsWave3DevInfraJSONMode reports whether mode is handled by Category N JSON formatters.
func IsWave3DevInfraJSONMode(mode string) bool {
	return isWave3DevInfraJSONMode(mode)
}

func isWave3DevInfraJSONMode(mode string) bool {
	switch mode {
	case "bitbucket_json",
		"sourceforge_json",
		"launchpad_json",
		"bugzilla_json",
		"jira_public_json",
		"wordpress_plugin_json",
		"open_vsx_json",
		"amo_addon_json",
		"artifact_hub_json",
		"ansible_galaxy_json",
		"puppet_forge_json",
		"apis_guru_json",
		"endoflife_json",
		"web_compat_json",
		"bundlephobia_json",
		"packagephobia_json":
		return true
	default:
		return false
	}
}

// IsWave3DevInfraTextMode reports whether mode is handled by Category N text/streaming formatters (`gerrit_json`, `apis_guru_list_bounded`, `web_compat_bounded`, `web_compat_json`).
func IsWave3DevInfraTextMode(mode string) bool {
	return isWave3DevInfraTextMode(mode)
}

func isWave3DevInfraTextMode(mode string) bool {
	switch mode {
	case "gerrit_json",
		"apis_guru_list_bounded",
		"web_compat_bounded",
		"web_compat_json":
		return true
	default:
		return false
	}
}

func wave3DevDefaultExtractorID(mode string) string {
	switch mode {
	case "bitbucket_html", "bitbucket_json":
		return "bitbucket-cloud"
	case "sourceforge_launchpad_html", "sourceforge_json", "launchpad_json":
		return "sourceforge-launchpad"
	case "gerrit_json":
		return "gerrit"
	case "bugzilla_html", "bugzilla_json":
		return "bugzilla"
	case "jira_public_html", "jira_public_json":
		return "jira-public"
	case "wordpress_plugin_html", "wordpress_plugin_json":
		return "wordpress-org-plugins"
	case "vscode_marketplace_html", "open_vsx_json":
		return "vscode-open-vsx"
	case "chrome_web_store_html", "amo_addon_json":
		return "browser-addons-amo-cws"
	case "artifact_hub_html", "artifact_hub_json":
		return "artifact-hub"
	case "puppet_forge_html", "ansible_galaxy_json", "puppet_forge_json":
		return "ansible-puppet-forge"
	case "apis_guru_html", "apis_guru_json", "apis_guru_list_bounded":
		return "apis-guru"
	case "endoflife_html", "endoflife_json":
		return "endoflife-date"
	case "caniuse_html", "web_compat_json", "web_compat_bounded":
		return "web-compat-data"
	case "bundle_packagephobia_html", "bundlephobia_json", "packagephobia_json":
		return "bundlephobia-packagephobia"
	default:
		return ""
	}
}

// Wave3DevInfraRunHTML executes a Category N HTML extractor and returns DeclarativePostFetchResult.
func Wave3DevInfraRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3DevInfraHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3DevStdHTMLMaxBytes
	if mode == "chrome_web_store_html" || mode == "wordpress_plugin_html" || mode == "puppet_forge_html" {
		maxHTML = wave3DevMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM parsing.
	if !wave3DevMatchesModePrefilter(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if wave3DevHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3DevDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "bitbucket_html":
		res = wave3DevExtractBitbucketHTML(rawHTML, baseURL, extractorID)
	case "sourceforge_launchpad_html":
		res = wave3DevExtractSourceForgeLaunchpadHTML(rawHTML, baseURL, urlLower, extractorID)
	case "bugzilla_html":
		res = wave3DevExtractBugzillaHTML(rawHTML, baseURL, extractorID)
	case "jira_public_html":
		res = wave3DevExtractJiraHTML(rawHTML, baseURL, extractorID)
	case "wordpress_plugin_html":
		res = wave3DevExtractWordPressPluginHTML(rawHTML, baseURL, extractorID)
	case "vscode_marketplace_html":
		res = wave3DevExtractVSCodeMarketplaceHTML(rawHTML, baseURL, extractorID)
	case "chrome_web_store_html":
		res = wave3DevExtractCWSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "artifact_hub_html":
		res = wave3DevExtractArtifactHubHTML(rawHTML, baseURL, extractorID)
	case "puppet_forge_html":
		res = wave3DevExtractPuppetForgeHTML(rawHTML, baseURL, extractorID)
	case "apis_guru_html":
		res = wave3DevExtractAPIsGuruHTML(rawHTML, baseURL, extractorID)
	case "endoflife_html":
		res = wave3DevExtractEndOfLifeHTML(rawHTML, baseURL, extractorID)
	case "caniuse_html":
		res = wave3DevExtractCanIUseHTML(rawHTML, baseURL, extractorID)
	case "bundle_packagephobia_html":
		res = wave3DevExtractBundlePackagephobiaHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3DevFinalizePostFetch(res)
}

// RunWave3DevInfraHTMLMode executes a Category N HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3DevInfraHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3DevInfraRunHTML(mode, rawHTML, baseURL, wave3DevDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3DevInfraJSONDoc formats a Category N JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3DevInfraJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatWave3DevInfraJSON(mode, raw, params, origURL)
}

func formatWave3DevInfraJSON(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !isWave3DevInfraJSONMode(mode) || len(raw) == 0 || len(raw) > wave3DevMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "bitbucket_json":
		doc, handled = wave3DevFormatBitbucketJSON(parsed, origURL)
	case "sourceforge_json":
		doc, handled = wave3DevFormatSourceForgeJSON(parsed, origURL)
	case "launchpad_json":
		doc, handled = wave3DevFormatLaunchpadJSON(parsed, origURL)
	case "bugzilla_json":
		doc, handled = wave3DevFormatBugzillaJSON(parsed, origURL)
	case "jira_public_json":
		doc, handled = wave3DevFormatJiraJSON(parsed, origURL)
	case "wordpress_plugin_json":
		doc, handled = wave3DevFormatWordPressPluginJSON(parsed, origURL)
	case "open_vsx_json":
		doc, handled = wave3DevFormatOpenVSXJSON(parsed, origURL)
	case "amo_addon_json":
		doc, handled = wave3DevFormatAMOAddonJSON(parsed, origURL)
	case "artifact_hub_json":
		doc, handled = wave3DevFormatArtifactHubJSON(parsed, origURL)
	case "ansible_galaxy_json":
		doc, handled = wave3DevFormatAnsibleGalaxyJSON(parsed, origURL)
	case "puppet_forge_json":
		doc, handled = wave3DevFormatPuppetForgeJSON(parsed, origURL)
	case "apis_guru_json":
		doc, handled = wave3DevFormatAPIsGuruJSON(parsed, origURL)
	case "endoflife_json":
		doc, handled = wave3DevFormatEndOfLifeJSON(parsed, origURL)
	case "web_compat_json":
		doc, handled = wave3DevFormatWebCompatJSON(parsed, origURL)
	case "bundlephobia_json":
		doc, handled = wave3DevFormatBundlephobiaJSON(parsed, origURL)
	case "packagephobia_json":
		doc, handled = wave3DevFormatPackagephobiaJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3DevFinalizeDoc(doc), true
}

// FormatWave3DevInfraJSONMode formats a Category N JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3DevInfraJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3DevInfraJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3DevInfraTextDoc formats a Category N text/streaming twin payload (`gerrit_json`, `apis_guru_list_bounded`, `web_compat_bounded`).
func FormatWave3DevInfraTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatWave3DevInfraText(mode, rawBody, params, origURL)
}

func formatWave3DevInfraText(mode, rawBody string, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !isWave3DevInfraTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3DevMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3DevMaxTextBytes)
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "gerrit_json":
		doc, handled = wave3DevFormatGerritText(rawBody, origURL)
	case "apis_guru_list_bounded":
		doc, handled = wave3DevFormatAPIsGuruListBounded(rawBody, origURL)
	case "web_compat_bounded", "web_compat_json":
		doc, handled = wave3DevFormatWebCompatText(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3DevFinalizeDoc(doc), true
}

// FormatWave3DevInfraTextMode formats a Category N text/streaming payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3DevInfraTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3DevInfraText(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3DevMatchesModePrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	switch mode {
	case "bitbucket_html":
		return strings.Contains(urlLower, "bitbucket.org") ||
			strings.Contains(probeLower, "bitbucket")
	case "sourceforge_launchpad_html":
		return strings.Contains(urlLower, "sourceforge.net") ||
			strings.Contains(urlLower, "launchpad.net") ||
			strings.Contains(probeLower, "sourceforge") ||
			strings.Contains(probeLower, "launchpad")
	case "bugzilla_html":
		return strings.Contains(urlLower, "show_bug.cgi") ||
			strings.Contains(urlLower, "bugzilla") ||
			strings.Contains(probeLower, "bugzilla") ||
			strings.Contains(probeLower, "short_desc_nonedit_display") ||
			strings.Contains(probeLower, "bz_comment")
	case "jira_public_html":
		return strings.Contains(urlLower, "jira") ||
			strings.Contains(probeLower, `content="jira"`) ||
			strings.Contains(probeLower, "ajs-jira-base-url") ||
			strings.Contains(probeLower, "issue-body-content") ||
			strings.Contains(probeLower, "summary-val")
	case "wordpress_plugin_html":
		return strings.Contains(urlLower, "wordpress.org/plugins") ||
			strings.Contains(probeLower, "softwareapplication") ||
			strings.Contains(probeLower, "wporg-plugin") ||
			strings.Contains(probeLower, "plugin-header")
	case "vscode_marketplace_html":
		return strings.Contains(urlLower, "marketplace.visualstudio.com") ||
			strings.Contains(probeLower, "vss-extension") ||
			strings.Contains(probeLower, "jicontent") ||
			strings.Contains(probeLower, "visual studio marketplace")
	case "chrome_web_store_html":
		if strings.Contains(urlLower, "chromewebstore.google.com") ||
			strings.Contains(probeLower, "chromewebstoreconsumerfeui") ||
			strings.Contains(probeLower, "af_initdatacallback") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "af_initdatacallback") >= 0 ||
				indexFoldASCIIExtract(tail, "chromewebstoreconsumerfeui") >= 0
		}
		return false
	case "artifact_hub_html":
		return strings.Contains(urlLower, "artifacthub.io") ||
			strings.Contains(probeLower, "artifact hub") ||
			strings.Contains(probeLower, "artifacthub")
	case "puppet_forge_html":
		return strings.Contains(urlLower, "forge.puppet.com") ||
			(strings.Contains(probeLower, "__next_data__") &&
				(strings.Contains(probeLower, "puppet") || strings.Contains(probeLower, "pageprops")))
	case "apis_guru_html":
		return strings.Contains(urlLower, "apis.guru") ||
			strings.Contains(probeLower, "apis.guru") ||
			strings.Contains(probeLower, "openapi directory")
	case "endoflife_html":
		return strings.Contains(urlLower, "endoflife.date") ||
			strings.Contains(probeLower, "endoflife.date")
	case "caniuse_html":
		return strings.Contains(urlLower, "caniuse.com") ||
			strings.Contains(probeLower, "caniuse.com") ||
			strings.Contains(probeLower, "can i use")
	case "bundle_packagephobia_html":
		return strings.Contains(urlLower, "bundlephobia.com") ||
			strings.Contains(urlLower, "packagephobia.com") ||
			strings.Contains(probeLower, "bundlephobia") ||
			strings.Contains(probeLower, "packagephobia") ||
			strings.Contains(probeLower, "vercel security checkpoint")
	default:
		return false
	}
}

func wave3DevIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/")
}

func wave3DevIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3DevRxNotFoundTitle.MatchString(t) ||
		wave3DevRxMaintTitle.MatchString(t) ||
		wave3DevRxErrorTitle.MatchString(t)
}

func wave3DevIsGenericTitle(title string) bool {
	return wave3DevRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3DevHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3DevIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-turnstile",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"your support id is",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"vercel security checkpoint",
		"failed to verify your browser",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
		"packagenotfounderror",
		"whoops, we couldn't find that page",
		"no project found",
		"you are not authorized to access bug",
		"invalid bug id",
		"issue does not exist",
		"you can't view this issue",
		`id="login-form"`,
		"log in to jira",
		"the extension could not be found",
		"this item is no longer available",
		"item not available",
		"plugin not found",
		"module not found",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	if mode == "chrome_web_store_html" && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		if indexFoldASCIIExtract(tail, "this item is no longer available") >= 0 ||
			indexFoldASCIIExtract(tail, "item not available") >= 0 ||
			indexFoldASCIIExtract(tail, "the extension could not be found") >= 0 {
			return true
		}
	}
	title := wave3DevExtractTitleBounded(rawHTML)
	if wave3DevIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(wave3DevExtractMetaBounded(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}
	// Check empty SPA roots (for CWS, stay bounded on probeLower + <h1 scan without lowercasing 2 MiB).
	rawLower := probeLower
	if mode != "chrome_web_store_html" && len(rawHTML) > len(probeLower) {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	hasRealBodyMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		(mode == "chrome_web_store_html" && len(rawHTML) > 65536 && indexFoldASCIIExtract(rawHTML[65536:], "<h1") >= 0)
	if mode != "artifact_hub_html" {
		if (strings.Contains(rawLower, "<app-root></app-root>") || strings.Contains(rawLower, "<gr-app")) && !hasRealBodyMarkers {
			return true
		}
		if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRealBodyMarkers {
			return true
		}
	} else {
		// Artifact Hub SSR meta tags may accompany `<div id="root"></div>`, but a generic title "<title>Artifact Hub</title>" with empty root is a negative shell.
		if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && (strings.TrimSpace(title) == "" || wave3DevIsGenericTitle(title)) {
			return true
		}
	}
	return false
}

func wave3DevIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if errFlag, ok := obj["error"].(bool); ok && errFlag {
		return true
	}
	for _, k := range []string{"error", "errors", "errorMessages", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	if strings.EqualFold(wave3DevPlain(obj["type"], 32), "error") {
		return true
	}
	for _, k := range []string{"error_code", "statusCode", "status_code", "code"} {
		if f, ok := wave3DevFloatVal(obj[k]); ok && f >= 100 && (k != "code" || f == 404 || f >= 400 || obj["error"] != nil) {
			return true
		}
	}
	if st := strings.ToUpper(wave3DevPlain(obj["status"], 48)); st == "ERROR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "UNAUTHORIZED" {
		return true
	}
	for _, mk := range []string{"message", "detail"} {
		if msg := wave3DevPlain(obj[mk], 240); msg != "" && len(obj) <= 4 {
			lm := strings.ToLower(msg)
			if strings.Contains(lm, "not found") ||
				strings.Contains(lm, "unauthorized") ||
				strings.Contains(lm, "invalid") ||
				strings.Contains(lm, "forbidden") ||
				strings.Contains(lm, "does not exist") ||
				strings.Contains(lm, "login required") ||
				strings.Contains(lm, "authentication") {
				return true
			}
		}
	}
	return false
}

func wave3DevIntPtr(n int) *int    { return &n }
func wave3DevBoolPtr(b bool) *bool { return &b }

func wave3DevFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3DevMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3DevIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3DevMaxRecords]
		doc.Returned = wave3DevIntPtr(len(doc.Records))
		doc.Truncated = wave3DevBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3DevFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3DevMaxRecords {
		if res.Total == nil {
			res.Total = wave3DevIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3DevMaxRecords]
		res.Returned = wave3DevIntPtr(len(res.Records))
		res.Truncated = wave3DevBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3DevCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3DevRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3DevRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3DevRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3DevStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3DevFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(tv, ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3DevPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3DevStringVal(v), maxLen)
}

func wave3DevFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3DevNormalizeISODate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if m := wave3DevRxISODate.FindStringSubmatch(s); len(m) == 4 {
		return m[1] + "-" + m[2] + "-" + m[3]
	}
	return ""
}

func wave3DevValidVersion(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave3DevRxVersion.MatchString(s) {
		return s
	}
	return ""
}

func wave3DevValidPkgIdent(raw string) string {
	s := SanitizeSchemaPlainField(raw, 200)
	if s == "" {
		return ""
	}
	if wave3DevRxPkgIdent.MatchString(s) {
		return s
	}
	return ""
}

func wave3DevAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3DevExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("h1")), 240); h1 != "" && !wave3DevIsGenericTitle(h1) && !wave3DevIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3DevIsGenericTitle(og) && !wave3DevIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240); t != "" && !wave3DevIsGenericTitle(t) && !wave3DevIsNegativeTitle(t) {
		return t
	}
	return ""
}

func wave3DevExtractMetaDesc(rawHTML string) string {
	return wave3DevFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
	)
}

func wave3DevFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3DevFormatBytes(n float64) string {
	if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return ""
	}
	if n >= 1024*1024 {
		return fmt.Sprintf("%.2f MiB (%.0f B)", n/(1024*1024), n)
	}
	if n >= 1024 {
		return fmt.Sprintf("%.2f KiB (%.0f B)", n/1024, n)
	}
	return fmt.Sprintf("%.0f B", n)
}

func wave3DevExtractNextDataObj(rawHTML string) map[string]any {
	m := wave3DevRxNextData.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil
	}
	raw := strings.TrimSpace(m[1])
	if raw == "" || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func wave3DevNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3DevFormatTableFromHTML(doc *HTMLDoc) (string, [][]string) {
	if doc == nil {
		return "", nil
	}
	rows := doc.TableRows("table")
	if len(rows) < 2 {
		return "", nil
	}
	headers := rows[0]
	if len(headers) == 0 {
		return "", nil
	}
	cols := len(headers)
	if cols > 6 {
		cols = 6
	}
	cleanHdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 80)
		if cleanHdr[i] == "" {
			cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave3DevMaxRecords; rIdx++ {
		r := rows[rIdx]
		if len(r) == 0 {
			continue
		}
		dr := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				dr[c] = SanitizeSchemaPlainField(r[c], 140)
				if dr[c] != "" {
					nonEmpty = true
				}
			}
		}
		if nonEmpty {
			dataRows = append(dataRows, dr)
		}
	}
	if len(dataRows) == 0 {
		return "", nil
	}
	return formatDeclarativeGFMTable(cleanHdr, dataRows), dataRows
}

// ── #327 Bitbucket Cloud ─────────────────────────────────────────────────────────────────────────

func wave3DevFormatBitbucketJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	// Paginated list (`values: [...]`)
	if vals, isVals := obj["values"].([]any); isVals {
		if len(vals) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for i, rawItem := range vals {
			if i >= wave3DevMaxRecords {
				break
			}
			it, okIt := rawItem.(map[string]any)
			if !okIt {
				continue
			}
			name := wave3DevFirstNonEmpty(wave3DevPlain(it["full_name"], 160), wave3DevPlain(it["title"], 180), wave3DevPlain(it["name"], 160))
			if name == "" {
				continue
			}
			lang := wave3DevFirstNonEmpty(wave3DevPlain(it["language"], 48), wave3DevPlain(it["state"], 48), "-")
			updated := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(it["updated_on"])), "-")
			desc := wave3DevFirstNonEmpty(wave3DevPlain(it["description"], 180), "-")
			rows = append(rows, []string{escapeDeclMarkdownBrackets(name), lang, updated, escapeDeclMarkdownBrackets(desc)})
			rec := map[string]any{"name": name, "kind": wave3DevPlain(it["type"], 48)}
			if lang != "-" {
				rec["detail"] = lang
			}
			if updated != "-" {
				rec["updated"] = updated
			}
			if lm := wave3DevNestedMap(it, "links", "html"); lm != nil {
				if href := SanitizeSchemaHTTPSURL(wave3DevStringVal(lm["href"]), origURL); href != "" {
					rec["url"] = href
					wave3DevAddLink(&links, seen, href, origURL)
				}
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "Bitbucket Cloud Results"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "Lang / State", "Updated", "Description"}, rows)
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Links:    links,
			Records:  recs,
		}
		if sz, okSz := wave3DevFloatVal(obj["size"]); okSz && sz >= 0 {
			doc.Total = wave3DevIntPtr(int(sz))
		}
		return doc, true
	}

	kind := wave3DevPlain(obj["type"], 48)
	fullName := wave3DevFirstNonEmpty(wave3DevPlain(obj["full_name"], 180), wave3DevPlain(obj["name"], 180), wave3DevPlain(obj["title"], 220))
	if fullName == "" || (kind == "" && obj["uuid"] == nil && obj["slug"] == nil) {
		return nil, false
	}
	desc := wave3DevPlain(obj["description"], 1200)
	lang := wave3DevPlain(obj["language"], 64)
	scm := wave3DevPlain(obj["scm"], 32)
	created := wave3DevNormalizeISODate(wave3DevStringVal(obj["created_on"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["updated_on"]))
	var owner string
	if om := wave3DevNestedMap(obj, "owner"); om != nil {
		owner = wave3DevFirstNonEmpty(wave3DevPlain(om["display_name"], 120), wave3DevPlain(om["username"], 120))
	}
	if owner == "" {
		if wm := wave3DevNestedMap(obj, "workspace"); wm != nil {
			owner = wave3DevFirstNonEmpty(wave3DevPlain(wm["name"], 120), wave3DevPlain(wm["slug"], 120))
		}
	}
	var mainBranch string
	if mb := wave3DevNestedMap(obj, "mainbranch"); mb != nil {
		mainBranch = wave3DevPlain(mb["name"], 80)
	}
	var projName string
	if pm := wave3DevNestedMap(obj, "project"); pm != nil {
		projName = wave3DevPlain(pm["name"], 120)
	}
	var links []string
	seen := make(map[string]bool)
	var htmlURL string
	if hl := wave3DevNestedMap(obj, "links", "html"); hl != nil {
		htmlURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(hl["href"]), origURL)
		wave3DevAddLink(&links, seen, htmlURL, origURL)
	}
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["website"]), origURL)

	var bullets []string
	if kind != "" {
		bullets = append(bullets, "- **Type**: "+kind)
	}
	if owner != "" {
		bullets = append(bullets, "- **Owner / Workspace**: "+owner)
	}
	if projName != "" {
		bullets = append(bullets, "- **Project**: "+projName)
	}
	if scm != "" {
		bullets = append(bullets, "- **SCM**: `"+scm+"`")
	}
	if lang != "" {
		bullets = append(bullets, "- **Language**: "+lang)
	}
	if mainBranch != "" {
		bullets = append(bullets, "- **Main Branch**: `"+mainBranch+"`")
	}
	if priv, okP := obj["is_private"].(bool); okP {
		if priv {
			bullets = append(bullets, "- **Visibility**: Private")
		} else {
			bullets = append(bullets, "- **Visibility**: Public")
		}
	}
	if sz, okSz := wave3DevFloatVal(obj["size"]); okSz && sz > 0 {
		bullets = append(bullets, "- **Repository Size**: "+wave3DevFormatBytes(sz))
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}
	if htmlURL != "" {
		bullets = append(bullets, "- **URL**: "+htmlURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(fullName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	rec := map[string]any{
		"fullName": fullName,
		"type":     kind,
	}
	if lang != "" {
		rec["language"] = lang
	}
	if mainBranch != "" {
		rec["mainBranch"] = mainBranch
	}
	if updated != "" {
		rec["updated"] = updated
	}
	return &DeclarativeFormattedDoc{
		Title:         fullName,
		Description:   sliceRunesMax(desc, 260),
		Author:        owner,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3DevExtractBitbucketHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3DevExtractMetaDesc(rawHTML)
	mainMD := wave3DevFragToMD(doc.HTML("main, article, [data-qa='repository-directory']"), baseURL)
	if desc == "" && mainMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if mainMD != "" {
		blocks = append(blocks, mainMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #328 SourceForge & Launchpad ─────────────────────────────────────────────────────────────────

func wave3DevFormatSourceForgeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave3DevFirstNonEmpty(wave3DevPlain(obj["name"], 180), wave3DevPlain(obj["shortname"], 120))
	shortname := wave3DevPlain(obj["shortname"], 120)
	if name == "" || shortname == "" {
		return nil, false
	}
	summary := wave3DevFirstNonEmpty(wave3DevPlain(obj["short_description"], 1200), wave3DevPlain(obj["summary"], 1200))
	created := wave3DevNormalizeISODate(wave3DevStringVal(obj["creation_date"]))
	status := wave3DevPlain(obj["status"], 64)
	var links []string
	seen := make(map[string]bool)
	projURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["url"]), origURL)
	extHome := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["external_homepage"]), origURL)
	wave3DevAddLink(&links, seen, projURL, origURL)
	wave3DevAddLink(&links, seen, extHome, origURL)

	var cats []string
	if catMap := wave3DevNestedMap(obj, "categories"); catMap != nil {
		for _, ck := range []string{"topic", "license", "os", "language"} {
			if arr, isArr := catMap[ck].([]any); isArr {
				for _, item := range arr {
					if cm, okCM := item.(map[string]any); okCM {
						if lbl := wave3DevFirstNonEmpty(wave3DevPlain(cm["fullname"], 80), wave3DevPlain(cm["shortname"], 60)); lbl != "" {
							cats = append(cats, lbl)
							if len(cats) >= 8 {
								break
							}
						}
					}
				}
			}
		}
	}
	var devs []string
	if devArr, isD := obj["developers"].([]any); isD {
		for i, rd := range devArr {
			if i >= 10 {
				break
			}
			if dm, okDM := rd.(map[string]any); okDM {
				if dn := wave3DevFirstNonEmpty(wave3DevPlain(dm["name"], 80), wave3DevPlain(dm["username"], 80)); dn != "" {
					devs = append(devs, dn)
				}
			}
		}
	}

	var bullets []string
	bullets = append(bullets, "- **SourceForge Project**: `"+shortname+"`")
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if len(cats) > 0 {
		bullets = append(bullets, "- **Categories / Licenses**: "+strings.Join(cats, ", "))
	}
	if len(devs) > 0 {
		bullets = append(bullets, "- **Maintainers**: "+strings.Join(devs, ", "))
	}
	if extHome != "" {
		bullets = append(bullets, "- **Homepage**: "+extHome)
	}
	if projURL != "" {
		bullets = append(bullets, "- **Project URL**: "+projURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+summary)
	}
	rec := map[string]any{"shortname": shortname, "name": name}
	if status != "" {
		rec["status"] = status
	}
	if created != "" {
		rec["created"] = created
	}
	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   sliceRunesMax(summary, 260),
		PublishedTime: created,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3DevFormatLaunchpadJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	selfLink := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["self_link"]), origURL)
	title := wave3DevFirstNonEmpty(wave3DevPlain(obj["display_name"], 180), wave3DevPlain(obj["title"], 200), wave3DevPlain(obj["name"], 160))
	if title == "" || (selfLink == "" && obj["resource_type_link"] == nil) {
		return nil, false
	}
	summary := wave3DevFirstNonEmpty(wave3DevPlain(obj["summary"], 1200), wave3DevPlain(obj["description"], 1200))
	created := wave3DevNormalizeISODate(wave3DevStringVal(obj["date_created"]))
	lang := wave3DevPlain(obj["programming_language"], 80)
	licInfo := wave3DevPlain(obj["license_info"], 160)
	webLink := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["web_link"]), origURL)
	homeURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["homepage_url"]), origURL)
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, webLink, origURL)
	wave3DevAddLink(&links, seen, homeURL, origURL)
	wave3DevAddLink(&links, seen, selfLink, origURL)

	var bullets []string
	if name := wave3DevPlain(obj["name"], 120); name != "" {
		bullets = append(bullets, "- **Identifier**: `"+name+"`")
	}
	if active, okA := obj["active"].(bool); okA {
		if active {
			bullets = append(bullets, "- **Active**: true")
		} else {
			bullets = append(bullets, "- **Active**: false")
		}
	}
	if lang != "" {
		bullets = append(bullets, "- **Programming Language**: "+lang)
	}
	if licInfo != "" {
		bullets = append(bullets, "- **License**: "+licInfo)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if webLink != "" {
		bullets = append(bullets, "- **Launchpad URL**: "+webLink)
	}
	if homeURL != "" {
		bullets = append(bullets, "- **Homepage**: "+homeURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+summary)
	}
	rec := map[string]any{"name": wave3DevPlain(obj["name"], 120), "title": title}
	if created != "" {
		rec["created"] = created
	}
	if webLink != "" {
		rec["url"] = webLink
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(summary, 260),
		PublishedTime: created,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3DevExtractSourceForgeLaunchpadHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3DevExtractMetaDesc(rawHTML)
	var bodyParts []string
	if strings.Contains(urlLower, "launchpad.net") {
		if sum := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#summary")), 1500); sum != "" {
			bodyParts = append(bodyParts, sum)
		}
		if mainFrag := doc.HTML("#maincontent, main, .yui-main"); mainFrag != "" {
			if md := wave3DevFragToMD(mainFrag, baseURL); md != "" {
				bodyParts = append(bodyParts, md)
			}
		}
	} else {
		if mainFrag := doc.HTML("main, .project-info, #project-overview, article"); mainFrag != "" {
			if md := wave3DevFragToMD(mainFrag, baseURL); md != "" {
				bodyParts = append(bodyParts, md)
			}
		}
	}
	if len(bodyParts) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	blocks = append(blocks, bodyParts...)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #329 Gerrit Code Review (XSSI )]}' Stripper) ─────────────────────────────────────────────────

func stripGerritXSSIPrefix(raw string) string {
	s := strings.TrimPrefix(raw, "\xEF\xBB\xBF")
	s = strings.TrimLeft(s, " \t\r\n")
	if strings.HasPrefix(s, ")]}'") {
		s = s[4:]
		s = strings.TrimLeft(s, " \t\r\n")
	}
	return s
}

func wave3DevFormatGerritText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	cleaned := stripGerritXSSIPrefix(rawBody)
	if cleaned == "" || (cleaned[0] != '{' && cleaned[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(cleaned))
	if !ok || parsed == nil {
		return nil, false
	}
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for i, rawItem := range arr {
			if i >= wave3DevMaxRecords {
				break
			}
			it, okIt := rawItem.(map[string]any)
			if !okIt {
				continue
			}
			num := wave3DevPlain(it["_number"], 32)
			subj := wave3DevPlain(it["subject"], 180)
			proj := wave3DevPlain(it["project"], 120)
			if subj == "" && num == "" {
				continue
			}
			branch := wave3DevFirstNonEmpty(wave3DevPlain(it["branch"], 64), "-")
			status := wave3DevFirstNonEmpty(wave3DevPlain(it["status"], 32), "-")
			updated := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(it["updated"])), "-")
			rows = append(rows, []string{num, escapeDeclMarkdownBrackets(proj), branch, status, updated, escapeDeclMarkdownBrackets(subj)})
			rec := map[string]any{
				"number":  num,
				"project": proj,
				"branch":  branch,
				"status":  status,
				"subject": subj,
			}
			if cid := wave3DevPlain(it["change_id"], 80); cid != "" {
				rec["changeId"] = cid
			}
			if updated != "-" {
				rec["updated"] = updated
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "Gerrit Changes"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"#", "Project", "Branch", "Status", "Updated", "Subject"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
		}, true
	}

	obj, okObj := parsed.(map[string]any)
	if !okObj || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	subj := wave3DevPlain(obj["subject"], 240)
	num := wave3DevPlain(obj["_number"], 32)
	cid := wave3DevPlain(obj["change_id"], 80)
	if subj == "" && cid == "" && num == "" {
		return nil, false
	}
	proj := wave3DevPlain(obj["project"], 120)
	branch := wave3DevPlain(obj["branch"], 80)
	topic := wave3DevPlain(obj["topic"], 120)
	status := wave3DevPlain(obj["status"], 48)
	created := wave3DevNormalizeISODate(wave3DevStringVal(obj["created"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["updated"]))
	ins := wave3DevPlain(obj["insertions"], 24)
	del := wave3DevPlain(obj["deletions"], 24)
	var owner string
	if om := wave3DevNestedMap(obj, "owner"); om != nil {
		owner = wave3DevFirstNonEmpty(wave3DevPlain(om["name"], 120), wave3DevPlain(om["username"], 120))
	}

	title := subj
	if num != "" && subj != "" {
		title = fmt.Sprintf("Change %s: %s", num, subj)
	} else if title == "" {
		title = "Gerrit Change " + wave3DevFirstNonEmpty(num, cid)
	}

	var bullets []string
	if num != "" {
		bullets = append(bullets, "- **Change Number**: `"+num+"`")
	}
	if cid != "" {
		bullets = append(bullets, "- **Change-Id**: `"+cid+"`")
	}
	if proj != "" {
		bullets = append(bullets, "- **Project**: `"+proj+"`")
	}
	if branch != "" {
		bullets = append(bullets, "- **Branch**: `"+branch+"`")
	}
	if topic != "" {
		bullets = append(bullets, "- **Topic**: "+topic)
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if owner != "" {
		bullets = append(bullets, "- **Owner**: "+owner)
	}
	if ins != "" || del != "" {
		bullets = append(bullets, fmt.Sprintf("- **Diff Stats**: +%s / -%s", wave3DevFirstNonEmpty(ins, "0"), wave3DevFirstNonEmpty(del, "0")))
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if msgs, isM := obj["messages"].([]any); isM && len(msgs) > 0 {
		var msgRows [][]string
		for i, rm := range msgs {
			if i >= 10 {
				break
			}
			mm, okM := rm.(map[string]any)
			if !okM {
				continue
			}
			mDate := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(mm["date"])), "-")
			var mAuthor string
			if am := wave3DevNestedMap(mm, "author"); am != nil {
				mAuthor = wave3DevFirstNonEmpty(wave3DevPlain(am["name"], 80), wave3DevPlain(am["username"], 80), "-")
			}
			mTxt := wave3DevPlain(mm["message"], 200)
			if mTxt != "" {
				msgRows = append(msgRows, []string{mDate, escapeDeclMarkdownBrackets(mAuthor), escapeDeclMarkdownBrackets(mTxt)})
			}
		}
		if len(msgRows) > 0 {
			blocks = append(blocks, "## Recent Messages\n\n"+formatDeclarativeGFMTable([]string{"Date", "Author", "Message"}, msgRows))
		}
	}

	rec := map[string]any{"number": num, "changeId": cid, "project": proj, "branch": branch, "status": status, "subject": subj}
	if updated != "" {
		rec["updated"] = updated
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        owner,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

// ── #330 Bugzilla JSON & HTML ────────────────────────────────────────────────────────────────────

func wave3DevFormatBugzillaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	bugs, isB := obj["bugs"].([]any)
	if !isB || len(bugs) == 0 {
		return nil, false
	}
	b0, okB := bugs[0].(map[string]any)
	if !okB {
		return nil, false
	}
	id := wave3DevPlain(b0["id"], 32)
	summary := wave3DevPlain(b0["summary"], 240)
	if id == "" || summary == "" {
		return nil, false
	}
	status := wave3DevPlain(b0["status"], 48)
	resolution := wave3DevPlain(b0["resolution"], 48)
	product := wave3DevPlain(b0["product"], 120)
	component := wave3DevPlain(b0["component"], 120)
	severity := wave3DevPlain(b0["severity"], 48)
	priority := wave3DevPlain(b0["priority"], 48)
	creator := wave3DevPlain(b0["creator"], 120)
	assigned := wave3DevPlain(b0["assigned_to"], 120)
	created := wave3DevNormalizeISODate(wave3DevStringVal(b0["creation_time"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(b0["last_change_time"]))

	title := fmt.Sprintf("Bug %s: %s", id, summary)
	var bullets []string
	bullets = append(bullets, "- **Bug ID**: `"+id+"`")
	if status != "" {
		st := status
		if resolution != "" {
			st += " (" + resolution + ")"
		}
		bullets = append(bullets, "- **Status**: "+st)
	}
	if product != "" {
		bullets = append(bullets, "- **Product**: "+product)
	}
	if component != "" {
		bullets = append(bullets, "- **Component**: "+component)
	}
	if severity != "" {
		bullets = append(bullets, "- **Severity**: "+severity)
	}
	if priority != "" {
		bullets = append(bullets, "- **Priority**: "+priority)
	}
	if creator != "" {
		bullets = append(bullets, "- **Reporter**: "+creator)
	}
	if assigned != "" {
		bullets = append(bullets, "- **Assignee**: "+assigned)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Last Modified**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	var recs []map[string]any
	for i, rb := range bugs {
		if i >= wave3DevMaxRecords {
			break
		}
		bm, okBM := rb.(map[string]any)
		if !okBM {
			continue
		}
		bid := wave3DevPlain(bm["id"], 32)
		bsum := wave3DevPlain(bm["summary"], 240)
		if bid == "" && bsum == "" {
			continue
		}
		recs = append(recs, map[string]any{
			"id":        bid,
			"summary":   bsum,
			"status":    wave3DevPlain(bm["status"], 48),
			"product":   wave3DevPlain(bm["product"], 120),
			"component": wave3DevPlain(bm["component"], 120),
		})
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        creator,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
	}, true
}

func wave3DevExtractBugzillaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	shortDesc := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#short_desc_nonedit_display, #summary-val, h1")), 240)
	title := wave3DevFirstNonEmpty(shortDesc, wave3DevExtractTitle(doc, rawHTML))
	if title == "" {
		return nil
	}
	desc := wave3DevExtractMetaDesc(rawHTML)
	status := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#static_bug_status")), 80)
	product := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#field_container_product")), 120)
	component := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#field_container_component")), 120)

	var bullets []string
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if product != "" {
		bullets = append(bullets, "- **Product**: "+product)
	}
	if component != "" {
		bullets = append(bullets, "- **Component**: "+component)
	}
	if tw1 := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "twitter:data1"), 80); tw1 != "" && status == "" {
		bullets = append(bullets, "- **Status**: "+tw1)
	}

	var comments []string
	for i, cEl := range doc.Select(".bz_comment_text, pre.bz_comment_text", 8) {
		txt := SanitizeSchemaPlainField(wave3DevCleanText(cEl.Text()), 1200)
		if txt != "" {
			comments = append(comments, fmt.Sprintf("### Comment %d\n\n%s", i, txt))
		}
	}

	if len(bullets) == 0 && len(comments) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+desc)
	}
	blocks = append(blocks, comments...)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #331 Jira Public JSON & HTML ─────────────────────────────────────────────────────────────────

func wave3DevExtractJiraADFText(v any, depth int) string {
	if v == nil || depth > 8 {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case map[string]any:
		if txt := wave3DevStringVal(tv["text"]); txt != "" {
			return txt
		}
		if arr, ok := tv["content"].([]any); ok {
			var parts []string
			for _, child := range arr {
				if ct := wave3DevExtractJiraADFText(child, depth+1); ct != "" {
					parts = append(parts, ct)
				}
			}
			return strings.Join(parts, " ")
		}
	case []any:
		var parts []string
		for _, child := range tv {
			if ct := wave3DevExtractJiraADFText(child, depth+1); ct != "" {
				parts = append(parts, ct)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func wave3DevFormatJiraJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	key := wave3DevPlain(obj["key"], 64)
	fields := wave3DevNestedMap(obj, "fields")
	if key == "" || fields == nil {
		return nil, false
	}
	summary := wave3DevPlain(fields["summary"], 240)
	if summary == "" {
		return nil, false
	}
	var issueType, status, priority, resolution, project, reporter, assignee string
	if it := wave3DevNestedMap(fields, "issuetype"); it != nil {
		issueType = wave3DevPlain(it["name"], 64)
	}
	if st := wave3DevNestedMap(fields, "status"); st != nil {
		status = wave3DevPlain(st["name"], 64)
	}
	if pr := wave3DevNestedMap(fields, "priority"); pr != nil {
		priority = wave3DevPlain(pr["name"], 64)
	}
	if rs := wave3DevNestedMap(fields, "resolution"); rs != nil {
		resolution = wave3DevPlain(rs["name"], 64)
	}
	if pj := wave3DevNestedMap(fields, "project"); pj != nil {
		project = wave3DevFirstNonEmpty(wave3DevPlain(pj["name"], 120), wave3DevPlain(pj["key"], 48))
	}
	if rp := wave3DevNestedMap(fields, "reporter"); rp != nil {
		reporter = wave3DevPlain(rp["displayName"], 120)
	}
	if as := wave3DevNestedMap(fields, "assignee"); as != nil {
		assignee = wave3DevPlain(as["displayName"], 120)
	}
	created := wave3DevNormalizeISODate(wave3DevStringVal(fields["created"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(fields["updated"]))
	desc := SanitizeSchemaPlainField(wave3DevExtractJiraADFText(fields["description"], 0), 2500)

	title := fmt.Sprintf("[%s] %s", key, summary)
	var bullets []string
	bullets = append(bullets, "- **Issue Key**: `"+key+"`")
	if project != "" {
		bullets = append(bullets, "- **Project**: "+project)
	}
	if issueType != "" {
		bullets = append(bullets, "- **Type**: "+issueType)
	}
	if status != "" {
		st := status
		if resolution != "" {
			st += " (" + resolution + ")"
		}
		bullets = append(bullets, "- **Status**: "+st)
	}
	if priority != "" {
		bullets = append(bullets, "- **Priority**: "+priority)
	}
	if reporter != "" {
		bullets = append(bullets, "- **Reporter**: "+reporter)
	}
	if assignee != "" {
		bullets = append(bullets, "- **Assignee**: "+assignee)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	if cmObj := wave3DevNestedMap(fields, "comment"); cmObj != nil {
		if comments, isC := cmObj["comments"].([]any); isC && len(comments) > 0 {
			var cRows [][]string
			for i, rc := range comments {
				if i >= 10 {
					break
				}
				cm, okCM := rc.(map[string]any)
				if !okCM {
					continue
				}
				cDate := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(cm["created"])), "-")
				var cAuth string
				if am := wave3DevNestedMap(cm, "author"); am != nil {
					cAuth = wave3DevFirstNonEmpty(wave3DevPlain(am["displayName"], 80), "-")
				}
				cBody := SanitizeSchemaPlainField(wave3DevExtractJiraADFText(cm["body"], 0), 220)
				if cBody != "" {
					cRows = append(cRows, []string{cDate, escapeDeclMarkdownBrackets(cAuth), escapeDeclMarkdownBrackets(cBody)})
				}
			}
			if len(cRows) > 0 {
				blocks = append(blocks, "## Comments\n\n"+formatDeclarativeGFMTable([]string{"Date", "Author", "Comment"}, cRows))
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		Author:        reporter,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"key":     key,
			"summary": summary,
			"type":    issueType,
			"status":  status,
			"project": project,
		}},
	}, true
}

func wave3DevExtractJiraHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	summary := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#summary-val, h1")), 240)
	title := wave3DevFirstNonEmpty(summary, wave3DevExtractTitle(doc, rawHTML))
	if title == "" {
		return nil
	}
	issueKey := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#key-val")), 64)
	if issueKey != "" && !strings.Contains(title, issueKey) {
		title = fmt.Sprintf("[%s] %s", issueKey, title)
	}
	typeVal := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#type-val")), 64)
	statusVal := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#status-val")), 64)
	priorityVal := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#priority-val")), 64)
	resVal := SanitizeSchemaPlainField(wave3DevCleanText(doc.Text("#resolution-val")), 64)
	descMD := wave3DevFragToMD(doc.HTML("#description-val, .user-content-block"), baseURL)
	if descMD == "" {
		descMD = wave3DevExtractMetaDesc(rawHTML)
	}

	var bullets []string
	if issueKey != "" {
		bullets = append(bullets, "- **Issue Key**: `"+issueKey+"`")
	}
	if typeVal != "" {
		bullets = append(bullets, "- **Type**: "+typeVal)
	}
	if statusVal != "" {
		bullets = append(bullets, "- **Status**: "+statusVal)
	}
	if priorityVal != "" {
		bullets = append(bullets, "- **Priority**: "+priorityVal)
	}
	if resVal != "" {
		bullets = append(bullets, "- **Resolution**: "+resVal)
	}
	if len(bullets) == 0 && descMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if descMD != "" {
		blocks = append(blocks, "## Description\n\n"+descMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(descMD, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #332 WordPress.org Plugins ───────────────────────────────────────────────────────────────────

func wave3DevFormatWordPressPluginJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave3DevPlain(obj["name"], 180)
	slug := wave3DevValidPkgIdent(wave3DevStringVal(obj["slug"]))
	if name == "" || slug == "" {
		return nil, false
	}
	ver := wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	author := SanitizeSchemaPlainField(wave3DevCleanText(wave3DevStringVal(obj["author"])), 120)
	requires := wave3DevValidVersion(wave3DevStringVal(obj["requires"]))
	tested := wave3DevValidVersion(wave3DevStringVal(obj["tested"]))
	reqPHP := wave3DevValidVersion(wave3DevStringVal(obj["requires_php"]))
	rating := wave3DevPlain(obj["rating"], 24)
	installs := wave3DevPlain(obj["active_installs"], 32)
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["last_updated"]))
	homepage := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["homepage"]), origURL)
	dlLink := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["download_link"]), origURL)

	var desc string
	if secMap := wave3DevNestedMap(obj, "sections"); secMap != nil {
		desc = SanitizeSchemaPlainField(wave3DevCleanText(wave3DevStringVal(secMap["description"])), 2500)
	}
	if desc == "" {
		desc = wave3DevPlain(obj["short_description"], 1000)
	}

	var bullets []string
	bullets = append(bullets, "- **Slug**: `"+slug+"`")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Author**: "+author)
	}
	if installs != "" {
		bullets = append(bullets, "- **Active Installations**: "+installs)
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+rating)
	}
	if requires != "" {
		bullets = append(bullets, "- **Requires WordPress**: "+requires)
	}
	if tested != "" {
		bullets = append(bullets, "- **Tested up to**: "+tested)
	}
	if reqPHP != "" {
		bullets = append(bullets, "- **Requires PHP**: "+reqPHP)
	}
	if updated != "" {
		bullets = append(bullets, "- **Last Updated**: "+updated)
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, homepage, origURL)
	wave3DevAddLink(&links, seen, dlLink, origURL)

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   sliceRunesMax(desc, 260),
		Author:        author,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"slug":           slug,
			"name":           name,
			"version":        ver,
			"activeInstalls": installs,
		}},
	}, true
}

func wave3DevFindSoftwareAppJSONLD(rawHTML string) map[string]any {
	for _, m := range wave3DevRxJSONLDScript.FindAllStringSubmatch(rawHTML, 8) {
		if len(m) < 2 {
			continue
		}
		raw := strings.TrimSpace(m[1])
		if raw == "" {
			continue
		}
		parsed, ok := decodeJSONWithNumbers([]byte(raw))
		if !ok || parsed == nil {
			continue
		}
		var walk func(v any) map[string]any
		walk = func(v any) map[string]any {
			switch tv := v.(type) {
			case []any:
				for _, it := range tv {
					if hit := walk(it); hit != nil {
						return hit
					}
				}
			case map[string]any:
				if tVal := tv["@type"]; tVal != nil {
					tStr := strings.ToLower(fmt.Sprintf("%v", tVal))
					if strings.Contains(tStr, "softwareapplication") {
						return tv
					}
				}
				if g, hasG := tv["@graph"]; hasG {
					if hit := walk(g); hit != nil {
						return hit
					}
				}
			}
			return nil
		}
		if hit := walk(parsed); hit != nil {
			return hit
		}
	}
	return nil
}

func wave3DevExtractWordPressPluginHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ld := wave3DevFindSoftwareAppJSONLD(rawHTML)
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	var title, desc, ver, author, updated, dlURL, osName, ratingStr string
	var links []string
	seen := make(map[string]bool)

	if ld != nil {
		title = wave3DevPlain(ld["name"], 200)
		desc = wave3DevPlain(ld["description"], 1600)
		ver = wave3DevValidVersion(wave3DevStringVal(ld["softwareVersion"]))
		osName = wave3DevPlain(ld["operatingSystem"], 80)
		updated = wave3DevNormalizeISODate(wave3DevStringVal(ld["dateModified"]))
		dlURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(ld["downloadUrl"]), baseURL)
		wave3DevAddLink(&links, seen, dlURL, baseURL)
		if ar := wave3DevNestedMap(ld, "aggregateRating"); ar != nil {
			rv := wave3DevPlain(ar["ratingValue"], 16)
			rc := wave3DevPlain(ar["ratingCount"], 24)
			if rv != "" {
				ratingStr = rv
				if rc != "" {
					ratingStr += " (" + rc + " ratings)"
				}
			}
		}
		if authObj := wave3DevNestedMap(ld, "author"); authObj != nil {
			author = wave3DevPlain(authObj["name"], 120)
		} else if authArr, okA := ld["author"].([]any); okA && len(authArr) > 0 {
			if am, okAM := authArr[0].(map[string]any); okAM {
				author = wave3DevPlain(am["name"], 120)
			}
		}
	}

	if title == "" {
		title = wave3DevExtractTitle(doc, rawHTML)
	}
	if title == "" {
		return nil
	}
	if desc == "" {
		desc = wave3DevExtractMetaDesc(rawHTML)
	}
	var domBody string
	if doc != nil {
		domBody = wave3DevFragToMD(doc.HTML("#tab-description, .plugin-description"), baseURL)
	}
	if desc == "" && domBody == "" && ver == "" {
		return nil
	}

	var bullets []string
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Author**: "+author)
	}
	if osName != "" {
		bullets = append(bullets, "- **Platform**: "+osName)
	}
	if ratingStr != "" {
		bullets = append(bullets, "- **Rating**: "+ratingStr)
	}
	if updated != "" {
		bullets = append(bullets, "- **Last Updated**: "+updated)
	}
	if dlURL != "" {
		bullets = append(bullets, "- **Download**: "+dlURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if domBody != "" {
		blocks = append(blocks, "## Description\n\n"+domBody)
	} else if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	rec := map[string]any{"name": title}
	if ver != "" {
		rec["version"] = ver
	}
	if author != "" {
		rec["author"] = author
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		Author:        author,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

// ── #333 VS Code Marketplace & Open VSX ──────────────────────────────────────────────────────────

func wave3DevFormatOpenVSXJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	ns := wave3DevValidPkgIdent(wave3DevStringVal(obj["namespace"]))
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	ver := wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	if ns == "" || name == "" || ver == "" {
		return nil, false
	}
	display := wave3DevFirstNonEmpty(wave3DevPlain(obj["displayName"], 180), ns+"."+name)
	desc := wave3DevPlain(obj["description"], 1200)
	lic := wave3DevPlain(obj["license"], 64)
	dlCount := wave3DevPlain(obj["downloadCount"], 32)
	avgRating := wave3DevPlain(obj["averageRating"], 24)
	ts := wave3DevNormalizeISODate(wave3DevStringVal(obj["timestamp"]))
	var publisher string
	if pb := wave3DevNestedMap(obj, "publishedBy"); pb != nil {
		publisher = wave3DevPlain(pb["loginName"], 120)
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["repository"]), origURL)
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["homepage"]), origURL)
	if fm := wave3DevNestedMap(obj, "files"); fm != nil {
		wave3DevAddLink(&links, seen, wave3DevStringVal(fm["download"]), origURL)
	}

	var bullets []string
	bullets = append(bullets, "- **Extension ID**: `"+ns+"."+name+"`")
	bullets = append(bullets, "- **Version**: `"+ver+"`")
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if dlCount != "" {
		bullets = append(bullets, "- **Downloads**: "+dlCount)
	}
	if avgRating != "" {
		bullets = append(bullets, "- **Rating**: "+avgRating)
	}
	if ts != "" {
		bullets = append(bullets, "- **Published**: "+ts)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(display), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	return &DeclarativeFormattedDoc{
		Title:         display,
		Description:   sliceRunesMax(desc, 260),
		Author:        wave3DevFirstNonEmpty(publisher, ns),
		PublishedTime: ts,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"id":        ns + "." + name,
			"version":   ver,
			"license":   lic,
			"downloads": dlCount,
		}},
	}, true
}

func wave3DevExtractVSCodeMarketplaceHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, publisher, itemID, ver, desc string
	if m := wave3DevRxVSSExtScript.FindStringSubmatch(rawHTML); len(m) >= 2 {
		if parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(m[1]))); ok {
			if obj, okObj := parsed.(map[string]any); okObj {
				extName := wave3DevPlain(obj["extensionName"], 120)
				pubName := wave3DevPlain(obj["publisherName"], 120)
				if pubName == "" {
					if pm := wave3DevNestedMap(obj, "publisher"); pm != nil {
						pubName = wave3DevPlain(pm["publisherName"], 120)
						publisher = wave3DevFirstNonEmpty(wave3DevPlain(pm["displayName"], 120), pubName)
					}
				}
				if pubName != "" && extName != "" {
					itemID = pubName + "." + extName
				}
				title = wave3DevPlain(obj["displayName"], 180)
				desc = wave3DevPlain(obj["shortDescription"], 800)
				if vers, okV := obj["versions"].([]any); okV && len(vers) > 0 {
					if vm, okVM := vers[0].(map[string]any); okVM {
						ver = wave3DevValidVersion(wave3DevStringVal(vm["version"]))
					}
				}
			}
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if title == "" {
		title = wave3DevExtractTitle(doc, rawHTML)
	}
	if title == "" {
		return nil
	}
	if desc == "" {
		desc = wave3DevExtractMetaDesc(rawHTML)
	}
	if publisher == "" && doc != nil {
		publisher = SanitizeSchemaPlainField(wave3DevCleanText(doc.Text(".ux-item-publisher, .publisher-name")), 120)
	}
	var bodyMD string
	if doc != nil {
		bodyMD = wave3DevFragToMD(doc.HTML("#overview, .ux-item-details"), baseURL)
	}
	if desc == "" && bodyMD == "" && itemID == "" {
		return nil
	}
	var bullets []string
	if itemID != "" {
		bullets = append(bullets, "- **Item Name**: `"+itemID+"`")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	}
	rec := map[string]any{"title": title}
	if itemID != "" {
		rec["itemName"] = itemID
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      publisher,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #334 Browser Add-ons (Firefox AMO & Chrome Web Store) ────────────────────────────────────────

func wave3DevAMOLocalized(v any) string {
	switch tv := v.(type) {
	case string:
		return wave3DevPlain(tv, 2500)
	case map[string]any:
		if s := wave3DevPlain(tv["en-US"], 2500); s != "" {
			return s
		}
		if s := wave3DevPlain(tv["en"], 2500); s != "" {
			return s
		}
		for _, val := range tv {
			if s := wave3DevPlain(val, 2500); s != "" {
				return s
			}
		}
	}
	return ""
}

func wave3DevFormatAMOAddonJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	slug := wave3DevValidPkgIdent(wave3DevStringVal(obj["slug"]))
	name := wave3DevAMOLocalized(obj["name"])
	if name == "" || slug == "" {
		return nil, false
	}
	guid := wave3DevPlain(obj["guid"], 120)
	summary := wave3DevCleanText(wave3DevAMOLocalized(obj["summary"]))
	desc := wave3DevCleanText(wave3DevAMOLocalized(obj["description"]))
	users := wave3DevPlain(obj["average_daily_users"], 32)
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["last_updated"]))
	var ver, lic string
	if cv := wave3DevNestedMap(obj, "current_version"); cv != nil {
		ver = wave3DevValidVersion(wave3DevStringVal(cv["version"]))
		if lm := wave3DevNestedMap(cv, "license"); lm != nil {
			lic = wave3DevAMOLocalized(lm["name"])
		}
	}
	var authors []string
	if aArr, isA := obj["authors"].([]any); isA {
		for i, ra := range aArr {
			if i >= 6 {
				break
			}
			if am, okAM := ra.(map[string]any); okAM {
				if an := wave3DevPlain(am["name"], 80); an != "" {
					authors = append(authors, an)
				}
			}
		}
	}
	var ratingStr string
	if rm := wave3DevNestedMap(obj, "ratings"); rm != nil {
		avg := wave3DevPlain(rm["average"], 16)
		cnt := wave3DevPlain(rm["count"], 24)
		if avg != "" {
			ratingStr = avg
			if cnt != "" {
				ratingStr += " (" + cnt + " ratings)"
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["url"]), origURL)
	wave3DevAddLink(&links, seen, wave3DevAMOLocalized(obj["homepage"]), origURL)
	wave3DevAddLink(&links, seen, wave3DevAMOLocalized(obj["support_url"]), origURL)

	var bullets []string
	bullets = append(bullets, "- **Slug**: `"+slug+"`")
	if guid != "" {
		bullets = append(bullets, "- **GUID**: `"+guid+"`")
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if users != "" {
		bullets = append(bullets, "- **Average Daily Users**: "+users)
	}
	if ratingStr != "" {
		bullets = append(bullets, "- **Rating**: "+ratingStr)
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if updated != "" {
		bullets = append(bullets, "- **Last Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+summary)
	}
	if desc != "" && desc != summary {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	return &DeclarativeFormattedDoc{
		Title:         name,
		Description:   sliceRunesMax(wave3DevFirstNonEmpty(summary, desc), 260),
		Author:        strings.Join(authors, ", "),
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"slug":              slug,
			"name":              name,
			"version":           ver,
			"averageDailyUsers": users,
		}},
	}, true
}

func wave3DevExtractTitleBounded(rawHTML string) string {
	if len(rawHTML) <= 65536 {
		return extractTitleLinearQuick(rawHTML)
	}
	idx := indexFoldASCIIExtract(rawHTML, "<title")
	if idx < 0 {
		return ""
	}
	end := idx + 2048
	if end > len(rawHTML) {
		end = len(rawHTML)
	}
	return extractTitleLinearQuick(rawHTML[idx:end])
}

func wave3DevExtractMetaBounded(rawHTML, key string) string {
	if val := extractMetaContentDeclHTML(rawHTML, key); val != "" {
		return val
	}
	if len(rawHTML) <= 120_000 {
		return ""
	}
	searchFrom := 119_000
	lowerKey := strings.ToLower(key)
	for tries := 0; tries < 4 && searchFrom < len(rawHTML); tries++ {
		rel := indexFoldASCIIExtract(rawHTML[searchFrom:], lowerKey)
		if rel < 0 {
			break
		}
		abs := searchFrom + rel
		start := abs - 512
		if start < 0 {
			start = 0
		}
		if metaOpen := strings.LastIndexByte(rawHTML[start:abs+1], '<'); metaOpen >= 0 {
			start += metaOpen
		}
		end := abs + 1024
		if end > len(rawHTML) {
			end = len(rawHTML)
		}
		if val := extractMetaContentDeclHTML(rawHTML[start:end], key); val != "" {
			return val
		}
		searchFrom = abs + len(lowerKey)
	}
	return ""
}

func wave3DevFindCWSUsersBounded(rawHTML string) string {
	searchFrom := 0
	for tries := 0; tries < 8 && searchFrom < len(rawHTML); tries++ {
		rel := indexFoldASCIIExtract(rawHTML[searchFrom:], " users")
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		wStart := idx - 24
		if wStart < 0 {
			wStart = 0
		}
		wEnd := idx + 12
		if wEnd > len(rawHTML) {
			wEnd = len(rawHTML)
		}
		if um := wave3DevRxCWSUsers.FindStringSubmatch(rawHTML[wStart:wEnd]); len(um) >= 2 {
			return SanitizeSchemaPlainField(um[1], 32)
		}
		searchFrom = idx + 6
	}
	return ""
}

func wave3DevFindCWSVersionBounded(rawHTML string) string {
	searchFrom := 0
	for tries := 0; tries < 512 && searchFrom < len(rawHTML); tries++ {
		rel := indexFoldASCIIExtract(rawHTML[searchFrom:], "version")
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		after := idx + 7
		for after < len(rawHTML) && after < idx+24 && (rawHTML[after] == ' ' || rawHTML[after] == '\t' || rawHTML[after] == '\n' || rawHTML[after] == '\r') {
			after++
		}
		if after+1 < len(rawHTML) && rawHTML[after] == '<' && rawHTML[after+1] == '/' {
			wEnd := idx + 128
			if wEnd > len(rawHTML) {
				wEnd = len(rawHTML)
			}
			if vm := wave3DevRxCWSVersion.FindStringSubmatch(rawHTML[idx:wEnd]); len(vm) >= 2 {
				if ver := wave3DevValidVersion(vm[1]); ver != "" {
					return ver
				}
			}
		}
		searchFrom = idx + 7
	}
	return ""
}

func wave3DevExtractCWSHTML(rawHTML, _ string, baseURL, extractorID string) *DeclarativePostFetchResult {
	// CWS HTML places <title>, <h1>, and AF_initDataCallback past byte 262144 (~844 KB - 1.63 MB total).
	// Search using bounded SIMD-accelerated index scans without full-doc lowercasing or full-doc regexes.
	ogTitle := SanitizeSchemaPlainField(wave3DevExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(wave3DevExtractMetaBounded(rawHTML, "og:description"), 600)
	if ogDesc == "" {
		ogDesc = SanitizeSchemaPlainField(wave3DevExtractMetaBounded(rawHTML, "description"), 600)
	}
	rawTitle := SanitizeSchemaPlainField(wave3DevExtractTitleBounded(rawHTML), 240)
	rawTitle = strings.TrimSpace(strings.TrimSuffix(rawTitle, "- Chrome Web Store"))
	var h1Text string
	if idx := indexFoldASCIIExtract(rawHTML, "<h1"); idx >= 0 {
		end := strings.IndexByte(rawHTML[idx:], '>')
		if end > 0 {
			rest := rawHTML[idx+end+1:]
			if closeIdx := indexFoldASCIIExtract(rest, "</h1>"); closeIdx > 0 && closeIdx < 1024 {
				h1Text = SanitizeSchemaPlainField(wave3DevCleanText(rest[:closeIdx]), 240)
			}
		}
	}
	title := wave3DevFirstNonEmpty(h1Text, ogTitle, rawTitle)
	if title == "" || wave3DevIsGenericTitle(title) || wave3DevIsNegativeTitle(title) {
		return nil
	}

	users := wave3DevFindCWSUsersBounded(rawHTML)
	ver := wave3DevFindCWSVersionBounded(rawHTML)

	var bullets []string
	bullets = append(bullets, "- **Store**: Chrome Web Store")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if users != "" {
		bullets = append(bullets, "- **Users**: "+users+"+")
	}
	if canonical := SanitizeSchemaHTTPSURL(baseURL, baseURL); canonical != "" {
		bullets = append(bullets, "- **URL**: "+canonical)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if ogDesc != "" {
		blocks = append(blocks, "## Overview\n\n"+ogDesc)
	}
	rec := map[string]any{"name": title, "store": "chrome-web-store"}
	if ver != "" {
		rec["version"] = ver
	}
	if users != "" {
		rec["users"] = users
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: ogDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

// ── #335 Artifact Hub ────────────────────────────────────────────────────────────────────────────

func wave3DevFormatArtifactHubJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	pkgID := wave3DevPlain(obj["package_id"], 80)
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	if pkgID == "" || name == "" {
		return nil, false
	}
	display := wave3DevFirstNonEmpty(wave3DevPlain(obj["display_name"], 180), name)
	ver := wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	appVer := wave3DevValidVersion(wave3DevStringVal(obj["app_version"]))
	cat := wave3DevPlain(obj["category_display_name"], 80)
	desc := wave3DevPlain(obj["description"], 1200)
	lic := wave3DevPlain(obj["license"], 64)
	stars := wave3DevPlain(obj["stars"], 24)
	homeURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["home_url"]), origURL)
	var repoName, orgName, repoURL string
	if rm := wave3DevNestedMap(obj, "repository"); rm != nil {
		repoName = wave3DevPlain(rm["name"], 120)
		orgName = wave3DevFirstNonEmpty(wave3DevPlain(rm["organization_display_name"], 120), wave3DevPlain(rm["user_alias"], 120))
		repoURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(rm["url"]), origURL)
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, homeURL, origURL)
	wave3DevAddLink(&links, seen, repoURL, origURL)
	if lArr, isL := obj["links"].([]any); isL {
		for _, rl := range lArr {
			if lm, okLM := rl.(map[string]any); okLM {
				wave3DevAddLink(&links, seen, wave3DevStringVal(lm["url"]), origURL)
			}
		}
	}

	var bullets []string
	bullets = append(bullets, "- **Package**: `"+name+"` (`"+pkgID+"`)")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if appVer != "" {
		bullets = append(bullets, "- **App Version**: `"+appVer+"`")
	}
	if cat != "" {
		bullets = append(bullets, "- **Category**: "+cat)
	}
	if repoName != "" {
		rLabel := repoName
		if orgName != "" {
			rLabel = orgName + " / " + repoName
		}
		bullets = append(bullets, "- **Repository**: "+rLabel)
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if stars != "" {
		bullets = append(bullets, "- **Stars**: "+stars)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(display), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	if readme := SanitizeSchemaPlainField(wave3DevStringVal(obj["readme"]), 2000); readme != "" {
		blocks = append(blocks, "## README Excerpt\n\n"+readme)
	}
	return &DeclarativeFormattedDoc{
		Title:       display,
		Description: sliceRunesMax(desc, 260),
		Author:      orgName,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"packageId":  pkgID,
			"name":       name,
			"version":    ver,
			"appVersion": appVer,
			"repository": repoName,
		}},
	}, true
}

func wave3DevExtractArtifactHubHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	title := wave3DevExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3DevExtractMetaDesc(rawHTML)
	if desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), desc}
	if doc != nil {
		if md := wave3DevFragToMD(doc.HTML("main, article"), baseURL); md != "" {
			blocks = append(blocks, md)
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #336 Ansible Galaxy & Puppet Forge ───────────────────────────────────────────────────────────

func wave3DevFormatAnsibleGalaxyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	ns := wave3DevValidPkgIdent(wave3DevStringVal(obj["namespace"]))
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	if ns == "" || name == "" {
		return nil, false
	}
	var hv string
	if hm := wave3DevNestedMap(obj, "highest_version"); hm != nil {
		hv = wave3DevValidVersion(wave3DevStringVal(hm["version"]))
	}
	if hv == "" {
		hv = wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	}
	dlCount := wave3DevPlain(obj["download_count"], 32)
	created := wave3DevNormalizeISODate(wave3DevStringVal(obj["created_at"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["updated_at"]))
	var desc, lic string
	if mdObj := wave3DevNestedMap(obj, "metadata"); mdObj != nil {
		desc = wave3DevPlain(mdObj["description"], 1200)
		if lArr, isL := mdObj["license"].([]any); isL && len(lArr) > 0 {
			lic = wave3DevPlain(lArr[0], 64)
		}
	}

	fqcn := ns + "." + name
	var bullets []string
	bullets = append(bullets, "- **Collection**: `"+fqcn+"`")
	if hv != "" {
		bullets = append(bullets, "- **Version**: `"+hv+"`")
	}
	if dlCount != "" {
		bullets = append(bullets, "- **Downloads**: "+dlCount)
	}
	if dep, okD := obj["deprecated"].(bool); okD {
		bullets = append(bullets, fmt.Sprintf("- **Deprecated**: %t", dep))
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + fqcn, strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:         fqcn,
		Description:   sliceRunesMax(desc, 260),
		Author:        ns,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"namespace":  ns,
			"name":       name,
			"collection": fqcn,
			"version":    hv,
			"downloads":  dlCount,
		}},
	}, true
}

func wave3DevFormatPuppetForgeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	slug := wave3DevValidPkgIdent(wave3DevStringVal(obj["slug"]))
	if name == "" && slug == "" {
		return nil, false
	}
	var owner string
	if om := wave3DevNestedMap(obj, "owner"); om != nil {
		owner = wave3DevPlain(om["username"], 120)
	}
	title := wave3DevFirstNonEmpty(slug, name)
	if owner != "" && name != "" && !strings.Contains(title, "-") && !strings.Contains(title, "/") {
		title = owner + "-" + name
	}
	downloads := wave3DevPlain(obj["downloads"], 32)
	score := wave3DevPlain(obj["feedback_score"], 24)
	endorsement := wave3DevPlain(obj["endorsement"], 64)
	updated := wave3DevNormalizeISODate(wave3DevStringVal(obj["updated_at"]))

	var ver, summary, lic, srcURL string
	if cr := wave3DevNestedMap(obj, "current_release"); cr != nil {
		ver = wave3DevValidVersion(wave3DevStringVal(cr["version"]))
		if updated == "" {
			updated = wave3DevNormalizeISODate(wave3DevStringVal(cr["created_at"]))
		}
		if mm := wave3DevNestedMap(cr, "metadata"); mm != nil {
			summary = wave3DevPlain(mm["summary"], 1200)
			lic = wave3DevPlain(mm["license"], 64)
			srcURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(mm["source"]), origURL)
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, wave3DevStringVal(obj["homepage_url"]), origURL)
	wave3DevAddLink(&links, seen, srcURL, origURL)

	var bullets []string
	bullets = append(bullets, "- **Module**: `"+title+"`")
	if owner != "" {
		bullets = append(bullets, "- **Owner**: "+owner)
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if endorsement != "" {
		bullets = append(bullets, "- **Endorsement**: "+endorsement)
	}
	if sup, okS := obj["supported"].(bool); okS {
		bullets = append(bullets, fmt.Sprintf("- **Supported**: %t", sup))
	}
	if downloads != "" {
		bullets = append(bullets, "- **Downloads**: "+downloads)
	}
	if score != "" {
		bullets = append(bullets, "- **Feedback Score**: "+score)
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+lic)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+summary)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(summary, 260),
		Author:        owner,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"slug":      title,
			"version":   ver,
			"downloads": downloads,
			"license":   lic,
		}},
	}, true
}

func wave3DevSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || (delim != '{' && delim != '[') {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, errT := dec.Token()
		if errT != nil {
			return errT
		}
		if d, isDelim := t.(json.Delim); isDelim {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

func wave3DevExtractNextDataScriptLinear(rawHTML string) string {
	if indexFoldASCIIExtract(rawHTML, "__next_data__") < 0 {
		return ""
	}
	pos := 0
	for pos < len(rawHTML) {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.EqualFold(strings.TrimSpace(idVal), "__NEXT_DATA__")
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(rawHTML, "script", open.openEnd)
		if !okClose {
			break
		}
		if closeStart > open.openEnd {
			return strings.TrimSpace(rawHTML[open.openEnd:closeStart])
		}
		pos = closeEnd
	}
	return ""
}

func wave3DevStreamPuppetForgeModuleFromNextData(nextDataJSON string) map[string]any {
	trimmed := strings.TrimSpace(nextDataJSON)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	readObjUntilKey := func(targetKey string) bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if delim, ok := tok.(json.Delim); !ok || delim != '{' {
			return false
		}
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return false
			}
			k, okK := kt.(string)
			if !okK {
				return false
			}
			if k == targetKey {
				return true
			}
			if wave3DevSkipJSONValue(dec) != nil {
				return false
			}
		}
		return false
	}

	if !readObjUntilKey("props") || !readObjUntilKey("pageProps") || !readObjUntilKey("module") {
		return nil
	}
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil
	}

	mod := make(map[string]any, 12)
	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		k, okK := kt.(string)
		if !okK {
			break
		}
		switch k {
		case "name", "slug", "downloads", "feedback_score", "endorsement", "supported", "updated_at", "homepage_url":
			var v any
			if dec.Decode(&v) != nil {
				return mod
			}
			mod[k] = v
		case "owner":
			var om map[string]any
			if dec.Decode(&om) != nil {
				return mod
			}
			if om != nil {
				mod["owner"] = om
			}
		case "current_release":
			crTok, crErr := dec.Token()
			if crErr != nil {
				return mod
			}
			if d, okD := crTok.(json.Delim); !okD || d != '{' {
				break
			}
			cr := make(map[string]any, 4)
			for dec.More() {
				ckt, ckErr := dec.Token()
				if ckErr != nil {
					break
				}
				ck, okCK := ckt.(string)
				if !okCK {
					break
				}
				switch ck {
				case "version", "created_at":
					var v any
					if dec.Decode(&v) != nil {
						mod["current_release"] = cr
						return mod
					}
					cr[ck] = v
				case "metadata":
					var mm map[string]any
					if dec.Decode(&mm) != nil {
						mod["current_release"] = cr
						return mod
					}
					if mm != nil {
						cr["metadata"] = mm
					}
				default:
					if wave3DevSkipJSONValue(dec) != nil {
						mod["current_release"] = cr
						return mod
					}
				}
			}
			_, _ = dec.Token()
			mod["current_release"] = cr
		default:
			if wave3DevSkipJSONValue(dec) != nil {
				return mod
			}
		}
	}
	if len(mod) == 0 {
		return nil
	}
	return mod
}

func wave3DevExtractPuppetForgeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if ndRaw := wave3DevExtractNextDataScriptLinear(rawHTML); ndRaw != "" {
		if mod := wave3DevStreamPuppetForgeModuleFromNextData(ndRaw); mod != nil {
			if doc, ok := wave3DevFormatPuppetForgeJSON(mod, baseURL); ok && doc != nil {
				md := doc.Markdown
				if len(md) > 24_576 {
					md = truncateUTF8SafeFullDocGo(md, 24_576) + "\n"
				}
				return &DeclarativePostFetchResult{
					ExtractorID:   extractorID,
					Title:         doc.Title,
					Description:   doc.Description,
					Author:        doc.Author,
					PublishedTime: doc.PublishedTime,
					Markdown:      md,
					Links:         doc.Links,
					Records:       doc.Records,
				}
			}
		}
	}
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 262_144 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 262_144)
	}
	doc := ParseHTMLDoc(slimHTML, 262_144)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, headProbe)
	desc := wave3DevExtractMetaDesc(headProbe)
	if title == "" || desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
	}
}

// ── #337 APIs.guru (metrics.json, <provider>.json & bounded Range list.json) ─────────────────────

func wave3DevFormatAPIsGuruJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) || len(obj) == 0 {
		return nil, false
	}
	// 1. metrics.json
	if obj["numSpecs"] != nil || obj["numAPIs"] != nil {
		numSpecs := wave3DevPlain(obj["numSpecs"], 24)
		numAPIs := wave3DevPlain(obj["numAPIs"], 24)
		numEndpoints := wave3DevPlain(obj["numEndpoints"], 24)
		var bullets []string
		if numSpecs != "" {
			bullets = append(bullets, "- **OpenAPI Specs**: "+numSpecs)
		}
		if numAPIs != "" {
			bullets = append(bullets, "- **Unique APIs**: "+numAPIs)
		}
		if numEndpoints != "" {
			bullets = append(bullets, "- **Endpoints**: "+numEndpoints)
		}
		if stars := wave3DevPlain(obj["stars"], 24); stars != "" {
			bullets = append(bullets, "- **GitHub Stars**: "+stars)
		}
		if len(bullets) == 0 {
			return nil, false
		}
		title := "APIs.guru Directory Metrics"
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: "# " + title + "\n\n" + strings.Join(bullets, "\n"),
			Records: []map[string]any{{
				"numSpecs":     numSpecs,
				"numAPIs":      numAPIs,
				"numEndpoints": numEndpoints,
			}},
		}, true
	}

	// 2. <provider>.json (`apis: { ... }`)
	apisMap := wave3DevNestedMap(obj, "apis")
	if len(apisMap) == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(apisMap))
	for k := range apisMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var rows [][]string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	var firstTitle string
	for _, ak := range keys {
		if len(recs) >= wave3DevMaxRecords {
			break
		}
		entry, okE := apisMap[ak].(map[string]any)
		if !okE {
			continue
		}
		info := wave3DevNestedMap(entry, "info")
		apiTitle := ak
		var ver, prov string
		if info != nil {
			apiTitle = wave3DevFirstNonEmpty(wave3DevPlain(info["title"], 140), ak)
			ver = wave3DevPlain(info["version"], 48)
			prov = wave3DevPlain(info["x-providerName"], 80)
		}
		if firstTitle == "" {
			firstTitle = wave3DevFirstNonEmpty(prov, apiTitle)
		}
		added := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(entry["added"])), "-")
		swURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(entry["swaggerUrl"]), origURL)
		wave3DevAddLink(&links, seen, swURL, origURL)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(ak),
			escapeDeclMarkdownBrackets(apiTitle),
			wave3DevFirstNonEmpty(ver, "-"),
			added,
		})
		rec := map[string]any{"apiKey": ak, "title": apiTitle, "version": ver}
		if swURL != "" {
			rec["swaggerUrl"] = swURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "APIs.guru: " + firstTitle
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"API Key", "Title", "Version", "Added"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    wave3DevIntPtr(len(apisMap)),
	}, true
}

// wave3DevFormatAPIsGuruListBounded scans Range-truncated list.json linearly up to 25 complete top-level provider entries.
func wave3DevFormatAPIsGuruListBounded(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(s) < 2 || s[0] != '{' {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	i := 1
	n := len(s)
	skipWS := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == ',') {
			i++
		}
	}
	parseJSONStringEnd := func(start int) (string, int, bool) {
		if start >= n || s[start] != '"' {
			return "", start, false
		}
		j := start + 1
		for j < n {
			c := s[j]
			if c == '\\' {
				j += 2
				continue
			}
			if c == '"' {
				var out string
				if err := json.Unmarshal([]byte(s[start:j+1]), &out); err != nil {
					return "", j + 1, false
				}
				return out, j + 1, true
			}
			j++
		}
		return "", n, false
	}

	for i < n && len(recs) < wave3DevMaxRecords {
		skipWS()
		if i >= n || s[i] == '}' {
			break
		}
		if s[i] != '"' {
			break
		}
		apiKey, afterKey, okKey := parseJSONStringEnd(i)
		i = afterKey
		if !okKey {
			break
		}
		skipWS()
		if i >= n || s[i] != ':' {
			break
		}
		i++
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		if i >= n || s[i] != '{' {
			break
		}
		valStart := i
		depth := 0
		inStr := false
		complete := false
		for i < n {
			c := s[i]
			if inStr {
				if c == '\\' {
					i += 2
					continue
				}
				if c == '"' {
					inStr = false
				}
				i++
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					i++
					complete = true
				}
			}
			if complete {
				break
			}
			i++
		}
		if !complete {
			// Truncated trailing entry at Range boundary — stop cleanly without failing.
			break
		}
		parsedEntry, okDec := decodeJSONWithNumbers([]byte(s[valStart:i]))
		if !okDec {
			continue
		}
		entry, okMap := parsedEntry.(map[string]any)
		if !okMap {
			continue
		}
		preferred := wave3DevPlain(entry["preferred"], 48)
		var apiTitle, swURL string
		if versMap := wave3DevNestedMap(entry, "versions"); versMap != nil {
			var vObj map[string]any
			if preferred != "" {
				vObj = wave3DevNestedMap(versMap, preferred)
			}
			if vObj == nil {
				for _, rv := range versMap {
					if vm, okVM := rv.(map[string]any); okVM {
						vObj = vm
						break
					}
				}
			}
			if vObj != nil {
				if info := wave3DevNestedMap(vObj, "info"); info != nil {
					apiTitle = wave3DevPlain(info["title"], 140)
				}
				swURL = SanitizeSchemaHTTPSURL(wave3DevStringVal(vObj["swaggerUrl"]), origURL)
				wave3DevAddLink(&links, seen, swURL, origURL)
			}
		}
		apiTitle = wave3DevFirstNonEmpty(apiTitle, apiKey)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(apiKey),
			escapeDeclMarkdownBrackets(apiTitle),
			wave3DevFirstNonEmpty(preferred, "-"),
		})
		rec := map[string]any{"apiKey": apiKey, "title": apiTitle, "preferred": preferred}
		if swURL != "" {
			rec["swaggerUrl"] = swURL
		}
		recs = append(recs, rec)
	}

	skipWS()
	reachedClose := i < n && s[i] == '}'
	if len(recs) == 0 {
		if i >= n {
			title := "APIs.guru Directory Index (Bounded Sample)"
			md := "# " + title + "\n\n- **Returned**: 0\n- **Truncated**: true\n\nNo complete API entries fit within the bounded prefix."
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  md,
				Returned:  wave3DevIntPtr(0),
				Truncated: wave3DevBoolPtr(true),
			}, true
		}
		return nil, false
	}
	isTruncated := !reachedClose
	nextCur := ""
	if isTruncated {
		nextCur = strconv.Itoa(len(recs))
	}
	title := "APIs.guru Directory Index (Bounded Sample)"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"API Key", "Title", "Preferred"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		Returned:   wave3DevIntPtr(len(recs)),
		Truncated:  wave3DevBoolPtr(isTruncated),
		NextCursor: nextCur,
	}, true
}

func wave3DevExtractAPIsGuruHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	title := wave3DevExtractTitle(doc, rawHTML)
	desc := wave3DevExtractMetaDesc(rawHTML)
	if title == "" || desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), desc}
	if doc != nil {
		if md := wave3DevFragToMD(doc.HTML("main, article"), baseURL); md != "" {
			blocks = append(blocks, md)
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #338 endoflife.date ──────────────────────────────────────────────────────────────────────────

func wave3DevFormatEOLExtract(v any) string {
	switch tv := v.(type) {
	case bool:
		if tv {
			return "EOL (true)"
		}
		return "Supported (false)"
	default:
		s := wave3DevStringVal(tv)
		if iso := wave3DevNormalizeISODate(s); iso != "" {
			return iso
		}
		return wave3DevPlain(s, 32)
	}
}

func wave3DevFormatEndOfLifeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Legacy endpoint: /api/<product>.json -> array of release cycle objects
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var rows [][]string
		var recs []map[string]any
		for i, rc := range arr {
			if i >= wave3DevMaxRecords {
				break
			}
			cm, okCM := rc.(map[string]any)
			if !okCM {
				continue
			}
			cycle := wave3DevPlain(cm["cycle"], 48)
			if cycle == "" {
				continue
			}
			relDate := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(cm["releaseDate"])), "-")
			eol := wave3DevFirstNonEmpty(wave3DevFormatEOLExtract(cm["eol"]), "-")
			latest := wave3DevFirstNonEmpty(wave3DevValidVersion(wave3DevStringVal(cm["latest"])), wave3DevPlain(cm["latest"], 48), "-")
			lts := wave3DevFirstNonEmpty(wave3DevFormatEOLExtract(cm["lts"]), "-")
			rows = append(rows, []string{cycle, relDate, eol, latest, lts})
			recs = append(recs, map[string]any{
				"cycle":       cycle,
				"releaseDate": relDate,
				"eol":         eol,
				"latest":      latest,
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		prod := ExtractSlugTitleFromURL(origURL)
		prod = strings.TrimSuffix(prod, ".json")
		title := "endoflife.date: " + wave3DevFirstNonEmpty(prod, "Product Lifecycle")
		md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Cycle", "Release Date", "EOL", "Latest", "LTS"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
			Total:    wave3DevIntPtr(len(arr)),
		}, true
	}

	// 2. v1 endpoint: /api/v1/products/<product>/
	obj, okObj := parsed.(map[string]any)
	if !okObj || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	res := wave3DevNestedMap(obj, "result")
	if res == nil {
		return nil, false
	}
	name := wave3DevPlain(res["name"], 120)
	label := wave3DevFirstNonEmpty(wave3DevPlain(res["label"], 160), name)
	if label == "" {
		return nil, false
	}
	cat := wave3DevPlain(res["category"], 64)
	rels, isR := res["releases"].([]any)
	if !isR || len(rels) == 0 {
		return nil, false
	}

	var rows [][]string
	var recs []map[string]any
	for i, rr := range rels {
		if i >= wave3DevMaxRecords {
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		rName := wave3DevPlain(rm["name"], 48)
		if rName == "" {
			continue
		}
		relDate := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(rm["releaseDate"])), "-")
		eolFrom := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(rm["eolFrom"])), "-")
		var latestVer string
		if lm := wave3DevNestedMap(rm, "latest"); lm != nil {
			latestVer = wave3DevFirstNonEmpty(wave3DevValidVersion(wave3DevStringVal(lm["name"])), wave3DevPlain(lm["name"], 48))
		}
		isLts := "-"
		if b, okB := rm["isLts"].(bool); okB && b {
			isLts = "LTS"
		}
		rows = append(rows, []string{rName, relDate, eolFrom, wave3DevFirstNonEmpty(latestVer, "-"), isLts})
		recs = append(recs, map[string]any{
			"cycle":       rName,
			"releaseDate": relDate,
			"eolFrom":     eolFrom,
			"latest":      latestVer,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	var bullets []string
	if name != "" {
		bullets = append(bullets, "- **Product**: `"+name+"`")
	}
	if cat != "" {
		bullets = append(bullets, "- **Category**: "+cat)
	}
	title := label + " Lifecycle (endoflife.date)"
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n") + "\n\n" + formatDeclarativeGFMTable([]string{"Cycle", "Release Date", "EOL From", "Latest", "LTS"}, rows)
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, wave3DevStringVal(res["link"]), origURL)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    wave3DevIntPtr(len(rels)),
	}, true
}

func wave3DevExtractEndOfLifeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3DevExtractMetaDesc(rawHTML)
	tblMD, _ := wave3DevFormatTableFromHTML(doc)
	if tblMD == "" && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tblMD != "" {
		blocks = append(blocks, tblMD)
	} else if md := wave3DevFragToMD(doc.HTML("main, article"), baseURL); md != "" {
		blocks = append(blocks, md)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #339 Web Compatibility Data (webstatus.dev, MDN BCD, CanIUse JSON, web-features, caniuse HTML) ─

// Wave3DevFormatWebCompatText streams a bounded/truncated web-features/data.json prefix
// (or complete web-compat JSON payload) using json.NewDecoder, extracting top-level metadata
// and up to 25 feature entries without unmarshaling the full multi-megabyte JSON document.
func Wave3DevFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := wave3DevFormatWebCompatText(rawBody, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3DevFinalizeDoc(doc), true
}

func wave3DevFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, false
	}

	var browserNames []string
	var groupCount int
	var snapshotCount int
	var rows [][]string
	var recs []map[string]any
	sawFeatures := false
	sawMoreFeatures := false
	sawTopError := false

	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, okK := kt.(string)
		if !okK {
			break
		}
		switch key {
		case "error", "errors", "errorMessage":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			if s := wave3DevStringVal(v); s != "" {
				sawTopError = true
			}
		case "browsers":
			var bm map[string]any
			if dec.Decode(&bm) != nil {
				goto doneStream
			}
			for bk := range bm {
				browserNames = append(browserNames, bk)
			}
			sort.Strings(browserNames)
		case "groups":
			var gm map[string]any
			if dec.Decode(&gm) != nil {
				goto doneStream
			}
			groupCount = len(gm)
		case "snapshots":
			var sm map[string]any
			if dec.Decode(&sm) != nil {
				goto doneStream
			}
			snapshotCount = len(sm)
		case "features":
			sawFeatures = true
			fTok, fErr := dec.Token()
			if fErr != nil {
				sawMoreFeatures = true
				goto doneStream
			}
			if fd, okFD := fTok.(json.Delim); !okFD || fd != '{' {
				goto doneStream
			}
			for dec.More() {
				if len(recs) >= wave3DevMaxRecords {
					sawMoreFeatures = true
					goto doneStream
				}
				fkt, fkErr := dec.Token()
				if fkErr != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				fk, okFK := fkt.(string)
				if !okFK {
					break
				}
				var fm map[string]any
				if dec.Decode(&fm) != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				if fm == nil {
					continue
				}
				fname := wave3DevFirstNonEmpty(wave3DevPlain(fm["name"], 120), fk)
				var baseStr string
				if st := wave3DevNestedMap(fm, "status"); st != nil {
					baseStr = wave3DevPlain(st["baseline"], 32)
				}
				desc := wave3DevFirstNonEmpty(wave3DevPlain(fm["description"], 160), "-")
				rows = append(rows, []string{fk, escapeDeclMarkdownBrackets(fname), wave3DevFirstNonEmpty(baseStr, "-"), escapeDeclMarkdownBrackets(desc)})
				recs = append(recs, map[string]any{"featureId": fk, "name": fname, "baseline": baseStr})
			}
			// Consumed all features in the object; try reading closing '}'.
			if endTok, endErr := dec.Token(); endErr != nil {
				sawMoreFeatures = true
			} else if ed, okED := endTok.(json.Delim); !okED || ed != '}' {
				sawMoreFeatures = true
			}
			goto doneStream
		default:
			if wave3DevSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if sawTopError && len(recs) == 0 {
		return nil, false
	}
	if sawFeatures {
		if len(recs) == 0 {
			return nil, false
		}
		title := "web-features Baseline Dataset"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n")
		if len(browserNames) > 0 {
			md.WriteString("- **Browsers**: ")
			md.WriteString(strings.Join(browserNames, ", "))
			md.WriteByte('\n')
		}
		if groupCount > 0 {
			md.WriteString(fmt.Sprintf("- **Groups**: %d\n", groupCount))
		}
		if snapshotCount > 0 {
			md.WriteString(fmt.Sprintf("- **Snapshots**: %d\n", snapshotCount))
		}
		md.WriteString(fmt.Sprintf("- **Returned**: %d", len(recs)))
		if sawMoreFeatures {
			md.WriteString(" (bounded prefix stream)")
		}
		md.WriteString("\n\n")
		md.WriteString(formatDeclarativeGFMTable([]string{"ID", "Feature", "Baseline", "Description"}, rows))
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  md.String(),
			Records:   recs,
			Returned:  wave3DevIntPtr(len(recs)),
			Truncated: wave3DevBoolPtr(sawMoreFeatures),
		}
		if sawMoreFeatures {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// Non-`features` web-compat payloads (`api.webstatus.dev`, `caniuse`, `@mdn/browser-compat-data`) when complete JSON.
	if len(trimmed) <= wave3DevMaxJSONBytes {
		if parsed, ok := decodeJSONWithNumbers([]byte(trimmed)); ok && parsed != nil {
			return wave3DevFormatWebCompatJSON(parsed, origURL)
		}
	}
	return nil, false
}

func wave3DevFormatWebCompatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) || len(obj) == 0 {
		return nil, false
	}

	// (a) api.webstatus.dev/v1/features/<id>
	if obj["feature_id"] != nil && obj["name"] != nil {
		fid := wave3DevValidPkgIdent(wave3DevStringVal(obj["feature_id"]))
		name := wave3DevPlain(obj["name"], 180)
		if fid == "" || name == "" {
			return nil, false
		}
		var baseStatus, lowDate, highDate string
		if bm := wave3DevNestedMap(obj, "baseline"); bm != nil {
			baseStatus = wave3DevPlain(bm["status"], 48)
			lowDate = wave3DevNormalizeISODate(wave3DevStringVal(bm["low_date"]))
			highDate = wave3DevNormalizeISODate(wave3DevStringVal(bm["high_date"]))
		}
		var rows [][]string
		if bi := wave3DevNestedMap(obj, "browser_implementations"); bi != nil {
			bNames := make([]string, 0, len(bi))
			for bk := range bi {
				bNames = append(bNames, bk)
			}
			sort.Strings(bNames)
			for _, bk := range bNames {
				if bm, okBM := bi[bk].(map[string]any); okBM {
					rows = append(rows, []string{
						bk,
						wave3DevFirstNonEmpty(wave3DevPlain(bm["status"], 48), "-"),
						wave3DevFirstNonEmpty(wave3DevPlain(bm["version"], 32), "-"),
						wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(bm["date"])), "-"),
					})
				}
			}
		}
		var bullets []string
		bullets = append(bullets, "- **Feature ID**: `"+fid+"`")
		if baseStatus != "" {
			bullets = append(bullets, "- **Baseline Status**: `"+baseStatus+"`")
		}
		if lowDate != "" {
			bullets = append(bullets, "- **Baseline Newly Available**: "+lowDate)
		}
		if highDate != "" {
			bullets = append(bullets, "- **Baseline Widely Available**: "+highDate)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
		if len(rows) > 0 {
			blocks = append(blocks, "## Browser Implementations\n\n"+formatDeclarativeGFMTable([]string{"Browser", "Status", "Version", "Date"}, rows))
		}
		var links []string
		seen := make(map[string]bool)
		if sp := wave3DevNestedMap(obj, "spec"); sp != nil {
			if slArr, okSL := sp["links"].([]any); okSL {
				for _, rsl := range slArr {
					if sm, okSM := rsl.(map[string]any); okSM {
						wave3DevAddLink(&links, seen, wave3DevStringVal(sm["link"]), origURL)
					}
				}
			}
		}
		return &DeclarativeFormattedDoc{
			Title:    name + " (Web Platform Status)",
			Markdown: strings.Join(blocks, "\n\n"),
			Links:    links,
			Records: []map[string]any{{
				"featureId": fid,
				"name":      name,
				"baseline":  baseStatus,
			}},
		}, true
	}

	// (b) web-features compiled data.json (`features: { ... }`)
	if featMap := wave3DevNestedMap(obj, "features"); len(featMap) > 0 {
		keys := make([]string, 0, len(featMap))
		for k := range featMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var rows [][]string
		var recs []map[string]any
		for _, fk := range keys {
			if len(recs) >= wave3DevMaxRecords {
				break
			}
			fm, okFM := featMap[fk].(map[string]any)
			if !okFM {
				continue
			}
			fname := wave3DevFirstNonEmpty(wave3DevPlain(fm["name"], 120), fk)
			var baseStr string
			if st := wave3DevNestedMap(fm, "status"); st != nil {
				baseStr = wave3DevPlain(st["baseline"], 32)
			}
			desc := wave3DevFirstNonEmpty(wave3DevPlain(fm["description"], 160), "-")
			rows = append(rows, []string{fk, escapeDeclMarkdownBrackets(fname), wave3DevFirstNonEmpty(baseStr, "-"), escapeDeclMarkdownBrackets(desc)})
			recs = append(recs, map[string]any{"featureId": fk, "name": fname, "baseline": baseStr})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "web-features Baseline Dataset"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Feature", "Baseline", "Description"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
			Total:    wave3DevIntPtr(len(featMap)),
		}, true
	}

	// (c) Fyrd/caniuse feature JSON (`title` + `stats` + `status`)
	if obj["title"] != nil && obj["stats"] != nil {
		title := wave3DevPlain(obj["title"], 200)
		if title == "" {
			return nil, false
		}
		desc := wave3DevPlain(obj["description"], 1000)
		spec := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["spec"]), origURL)
		status := wave3DevPlain(obj["status"], 48)
		var links []string
		seen := make(map[string]bool)
		wave3DevAddLink(&links, seen, spec, origURL)

		var rows [][]string
		if stats := wave3DevNestedMap(obj, "stats"); stats != nil {
			for _, b := range []string{"chrome", "edge", "firefox", "safari", "ios_saf", "and_chr", "and_ff"} {
				if bm := wave3DevNestedMap(stats, b); bm != nil {
					var firstFull string
					vers := make([]string, 0, len(bm))
					for vk := range bm {
						vers = append(vers, vk)
					}
					sort.Strings(vers)
					for _, vk := range vers {
						if strings.HasPrefix(wave3DevStringVal(bm[vk]), "y") {
							firstFull = vk
							break
						}
					}
					if firstFull != "" {
						rows = append(rows, []string{b, "Supported (" + firstFull + "+)"})
					}
				}
			}
		}
		var bullets []string
		if status != "" {
			bullets = append(bullets, "- **Spec Status**: `"+status+"`")
		}
		if spec != "" {
			bullets = append(bullets, "- **Specification**: "+spec)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, desc)
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Browser Support Summary\n\n"+formatDeclarativeGFMTable([]string{"Browser", "Support"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:       title + " (Can I Use)",
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     []map[string]any{{"title": title, "status": status}},
		}, true
	}

	// (d) @mdn/browser-compat-data recursive `__compat` walk
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	var walkBCD func(path string, node map[string]any, depth int)
	walkBCD = func(path string, node map[string]any, depth int) {
		if depth > 6 || len(recs) >= wave3DevMaxRecords || node == nil {
			return
		}
		if compat := wave3DevNestedMap(node, "__compat"); compat != nil {
			mdnURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(compat["mdn_url"]), origURL)
			specURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(compat["spec_url"]), origURL)
			wave3DevAddLink(&links, seen, mdnURL, origURL)
			wave3DevAddLink(&links, seen, specURL, origURL)
			sup := wave3DevNestedMap(compat, "support")
			browserSummary := func(bk string) string {
				if sup == nil {
					return "-"
				}
				var bObj map[string]any
				switch tv := sup[bk].(type) {
				case map[string]any:
					bObj = tv
				case []any:
					if len(tv) > 0 {
						bObj, _ = tv[0].(map[string]any)
					}
				}
				if bObj == nil {
					return "-"
				}
				if va := wave3DevStringVal(bObj["version_added"]); va != "" {
					return va
				}
				return "-"
			}
			chromeV := browserSummary("chrome")
			ffV := browserSummary("firefox")
			safariV := browserSummary("safari")
			rows = append(rows, []string{escapeDeclMarkdownBrackets(path), chromeV, ffV, safariV})
			rec := map[string]any{"feature": path, "chrome": chromeV, "firefox": ffV, "safari": safariV}
			if mdnURL != "" {
				rec["mdnUrl"] = mdnURL
			}
			recs = append(recs, rec)
		}
		keys := make([]string, 0, len(node))
		for k := range node {
			if k != "__compat" && k != "__meta" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(recs) >= wave3DevMaxRecords {
				break
			}
			if sub, okSub := node[k].(map[string]any); okSub {
				nextPath := k
				if path != "" {
					nextPath = path + "." + k
				}
				walkBCD(nextPath, sub, depth+1)
			}
		}
	}
	walkBCD("", obj, 0)
	if len(recs) == 0 {
		return nil, false
	}
	slug := strings.TrimSuffix(ExtractSlugTitleFromURL(origURL), ".json")
	title := "MDN Browser Compat Data: " + wave3DevFirstNonEmpty(slug, "Feature")
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Feature Path", "Chrome", "Firefox", "Safari"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func wave3DevExtractCanIUseHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3DevFirstNonEmpty(
		SanitizeSchemaPlainField(wave3DevCleanText(doc.Text(".feature-description")), 800),
		wave3DevExtractMetaDesc(rawHTML),
	)
	supportMD := wave3DevFragToMD(doc.HTML(".support-list, .ciu-support-list, main"), baseURL)
	if desc == "" && supportMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if supportMD != "" {
		blocks = append(blocks, supportMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
	}
}

// ── #340 Bundlephobia & Packagephobia ────────────────────────────────────────────────────────────

func wave3DevFormatBundlephobiaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	if name == "" || (obj["size"] == nil && obj["gzip"] == nil) {
		return nil, false
	}
	ver := wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	desc := wave3DevPlain(obj["description"], 800)
	repo := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["repository"]), origURL)
	sizeF, okSize := wave3DevFloatVal(obj["size"])
	gzipF, okGzip := wave3DevFloatVal(obj["gzip"])
	depCount := wave3DevPlain(obj["dependencyCount"], 24)

	title := name
	if ver != "" {
		title += "@" + ver
	}
	title += " Bundle Size (Bundlephobia)"

	var bullets []string
	bullets = append(bullets, "- **Package**: `"+name+"`")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if okSize {
		bullets = append(bullets, "- **Minified Size**: "+wave3DevFormatBytes(sizeF))
	}
	if okGzip {
		bullets = append(bullets, "- **Minified + Gzipped Size**: "+wave3DevFormatBytes(gzipF))
	}
	if depCount != "" {
		bullets = append(bullets, "- **Dependencies**: "+depCount)
	}
	if esm, okE := obj["hasJSModule"].(bool); okE {
		bullets = append(bullets, fmt.Sprintf("- **Tree-shakeable ES Module**: %t", esm))
	}
	if repo != "" {
		bullets = append(bullets, "- **Repository**: "+repo)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, repo, origURL)
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"name":            name,
			"version":         ver,
			"size":            wave3DevPlain(obj["size"], 24),
			"gzip":            wave3DevPlain(obj["gzip"], 24),
			"dependencyCount": depCount,
		}},
	}, true
}

func wave3DevFormatPackagephobiaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3DevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave3DevValidPkgIdent(wave3DevStringVal(obj["name"]))
	if name == "" {
		return nil, false
	}
	inst := wave3DevNestedMap(obj, "install")
	pub := wave3DevNestedMap(obj, "publish")
	if inst == nil && pub == nil {
		return nil, false
	}
	ver := wave3DevValidVersion(wave3DevStringVal(obj["version"]))
	title := name
	if ver != "" {
		title += "@" + ver
	}
	title += " Install Size (Packagephobia)"

	var bullets []string
	bullets = append(bullets, "- **Package**: `"+name+"`")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	var instBytes, pubBytes string
	if inst != nil {
		if f, okF := wave3DevFloatVal(inst["bytes"]); okF {
			instBytes = wave3DevPlain(inst["bytes"], 24)
			bullets = append(bullets, "- **Install Size**: "+wave3DevFormatBytes(f))
		}
	}
	if pub != nil {
		if f, okF := wave3DevFloatVal(pub["bytes"]); okF {
			pubBytes = wave3DevPlain(pub["bytes"], 24)
			bullets = append(bullets, "- **Publish Size**: "+wave3DevFormatBytes(f))
		}
	}
	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:    links,
		Records: []map[string]any{{
			"name":         name,
			"version":      ver,
			"installBytes": instBytes,
			"publishBytes": pubBytes,
		}},
	}, true
}

func wave3DevExtractBundlePackagephobiaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if nd := wave3DevExtractNextDataObj(rawHTML); nd != nil {
		if initial := wave3DevNestedMap(nd, "props", "pageProps", "initialResult"); initial != nil {
			if doc, ok := wave3DevFormatBundlephobiaJSON(initial, baseURL); ok && doc != nil {
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       doc.Title,
					Description: doc.Description,
					Markdown:    doc.Markdown,
					Links:       doc.Links,
					Records:     doc.Records,
				}
			}
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3DevMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3DevExtractTitle(doc, rawHTML)
	desc := wave3DevExtractMetaDesc(rawHTML)
	if title == "" || desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
	}
}
