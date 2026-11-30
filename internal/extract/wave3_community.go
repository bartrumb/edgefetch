package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave3CommMaxHTMLBytes = 2 * 1024 * 1024
	wave3CommMaxJSONBytes = 4 * 1024 * 1024
	wave3CommMaxRecords   = 30
)

var (
	wave3CommRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|we'?re\s+unable\s+to\s+find\s+the\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?)(?:\b|$)`)
	wave3CommRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3CommRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3CommRxLoginTitle    = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|login|member\s+login|authentication\s+required|sso\s+login|single\s+sign[- ]on|web\s+login|account\s+login)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave3CommRxGenericHead   = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|calendar|news|events|menu|navigation|wrong\s+document\s+context!?|athlinks|misskey)$`)
	wave3CommRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3CommRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})(?:\s+(\d{1,2}:\d{2}))?$`)
	wave3CommRxASPNetDate    = newLazyRegexp(`^/Date\((-?\d+)([+-]\d{4})?\)/$`)
	wave3CommRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3CommRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
)

// registerBuiltinHTMLModesWave3Community registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Community() {
	for _, mode := range []string{
		"wild_apricot_html",
		"association_ams_html",
		"runsignup_html",
		"bikereg_usacycling_html",
		"race_results_pack_html",
		"lemmy_html",
		"peertube_html",
		"fediverse_pack_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3CommunityRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3CommunityHTMLMode reports whether mode is handled by Category E Community HTML extractors (#243-#250).
func IsWave3CommunityHTMLMode(mode string) bool {
	switch mode {
	case "wild_apricot_html",
		"association_ams_html",
		"runsignup_html",
		"bikereg_usacycling_html",
		"race_results_pack_html",
		"lemmy_html",
		"peertube_html",
		"fediverse_pack_html":
		return true
	default:
		return false
	}
}

// IsWave3CommunityJSONMode reports whether mode is handled by Category E Community JSON formatters (#245-#250).
func IsWave3CommunityJSONMode(mode string) bool {
	switch mode {
	case "runsignup_json",
		"bikereg_json",
		"lemmy_json",
		"peertube_json",
		"fediverse_pack_json":
		return true
	default:
		return false
	}
}

func wave3CommDefaultExtractorID(mode string) string {
	switch mode {
	case "wild_apricot_html":
		return "wild-apricot"
	case "association_ams_html":
		return "association-ams-pack"
	case "runsignup_html", "runsignup_json":
		return "runsignup"
	case "bikereg_usacycling_html", "bikereg_json":
		return "bikereg-usacycling"
	case "race_results_pack_html":
		return "race-results-pack"
	case "lemmy_html", "lemmy_json":
		return "lemmy"
	case "peertube_html", "peertube_json":
		return "peertube"
	case "fediverse_pack_html", "fediverse_pack_json":
		return "fediverse-pack"
	default:
		return ""
	}
}

func wave3CommMatchesModePrefilter(mode, rawHTML string) bool {
	probe180K := rawHTML
	if len(probe180K) > 180_000 {
		probe180K = probe180K[:180_000]
	}
	switch mode {
	case "chambermaster_growthzone_html":
		probe160K := rawHTML
		if len(probe160K) > 160_000 {
			probe160K = probe160K[:160_000]
		}
		return containsAnyFoldASCIIExtract(probe160K,
			"mn-content", "mn-directory-list", "mn-module-content",
			"gz-card", "gz-list-card", "gz-directory", "gz-member", "gz-al-",
			"cm-cms-", "chambermaster", "growthzone", "cms-members-results", "cms-events-results",
		)
	case "wild_apricot_html":
		return containsAnyFoldASCIIExtract(probe180K, "wagadget", "wildapricot", `id="idevent`, `id='idevent`, "idevent=", "var idevent")
	case "association_ams_html":
		return containsAnyFoldASCIIExtract(probe180K,
			"noviams", "novi-file-uploads", "novi-core-assets", "novi-content-wrapper", "novicon-",
			"personifycorp", "personify.com", "personifycloud", "personify_orig", "memberclicks", "/external/wcpages/", "wc-eventcalendar",
			"site-ym", "yourmembership", "ym-event", "ym-directory",
		)
	case "runsignup_html":
		return hasJSONLDScriptToken(rawHTML) || containsAnyFoldASCIIExtract(rawHTML, "runsignup", "race")
	case "bikereg_usacycling_html":
		return hasJSONLDScriptToken(rawHTML) || containsAnyFoldASCIIExtract(rawHTML, "data-page", "bikereg", "usacycling", "sport80")
	case "lemmy_html":
		return containsAnyFoldASCIIExtract(probe180K, "isodata", "lemmy")
	case "peertube_html":
		return containsAnyFoldASCIIExtract(probe180K, "peertube")
	case "fediverse_pack_html":
		return containsAnyFoldASCIIExtract(probe180K, "page-entry-single", "entry--single", "entry__meta", "magazine-inline", "comments-tree", "entry-comment")
	default:
		return true
	}
}

// Wave3CommunityRunHTML executes a Category E Community HTML extractor and returns DeclarativePostFetchResult.
func Wave3CommunityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CommunityHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3CommMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3CommMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CommDefaultExtractorID(mode)
	}
	if !wave3CommMatchesModePrefilter(mode, rawHTML) {
		return nil
	}
	if wave3CommHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "wild_apricot_html":
		res = wave3CommExtractWildApricotHTML(rawHTML, baseURL, extractorID)
	case "association_ams_html":
		res = wave3CommExtractAssociationAMSHTML(rawHTML, baseURL, extractorID)
	case "runsignup_html":
		res = wave3CommExtractRunSignupHTML(rawHTML, baseURL, extractorID)
	case "bikereg_usacycling_html":
		res = wave3CommExtractBikeRegUSACyclingHTML(rawHTML, baseURL, extractorID)
	case "race_results_pack_html":
		res = wave3CommExtractRaceResultsPackHTML(rawHTML, baseURL, extractorID)
	case "lemmy_html":
		res = wave3CommExtractLemmyHTML(rawHTML, baseURL, extractorID)
	case "peertube_html":
		res = wave3CommExtractPeerTubeHTML(rawHTML, baseURL, extractorID)
	case "fediverse_pack_html":
		res = wave3CommExtractFediversePackHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// FormatWave3CommunityJSONDoc formats a Category E Community JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3CommunityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3CommunityJSONMode(mode) || len(raw) == 0 || len(raw) > wave3CommMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "runsignup_json":
		doc, handled = wave3CommFormatRunSignupJSON(parsed, origURL)
	case "bikereg_json":
		doc, handled = wave3CommFormatBikeRegJSON(parsed, origURL)
	case "lemmy_json":
		doc, handled = wave3CommFormatLemmyJSON(parsed, origURL)
	case "peertube_json":
		doc, handled = wave3CommFormatPeerTubeJSON(parsed, origURL)
	case "fediverse_pack_json":
		doc, handled = wave3CommFormatFediversePackJSON(parsed, params, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3CommFinalizeDoc(doc), true
}

// FormatWave3CommunityJSONMode formats a Category E Community JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CommunityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3CommunityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Hygiene & Parsing Helpers ──────────────────────────────────────────────────────────────

func wave3CommIntPtr(v int) *int    { return &v }
func wave3CommBoolPtr(v bool) *bool { return &v }

func wave3CommFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3CommMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3CommIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3CommMaxRecords]
		doc.Returned = wave3CommIntPtr(len(doc.Records))
		doc.Truncated = wave3CommBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3CommIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "/sys/login") ||
		strings.Contains(uLower, "error=true") ||
		strings.Contains(uLower, "error=1") ||
		strings.Contains(uLower, "404.") {
		return true
	}
	pathOnly := uLower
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
		strings.HasSuffix(pathOnly, "/signin") ||
		strings.HasSuffix(pathOnly, "/sign-in") ||
		strings.Contains(pathOnly, "/login/")
}

func wave3CommLowerProbe(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3CommContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3CommHasNegativeShell(rawHTML, baseURL string) bool {
	if wave3CommIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	// WAF, Cloudflare, Anubis PoW, and access-denied interstitials
	if wave3CommContainsAny(lower,
		"cf-browser-verification",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"errors.edgesuite.net",
		"you don't have permission to access",
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
		`id="anubis_version"`,
		`id="anubis_challenge"`,
		"/.within.website/x/xess/",
		"making sure you're not a bot!",
		"making sure you&#39;re not a bot!",
	) {
		return true
	}
	if !hasJSONLDScriptToken(probe) && !strings.Contains(lower, "data-page=") &&
		wave3CommContainsAny(lower, "scheduled maintenance", "down for maintenance", "under maintenance", "temporarily unavailable", "503 service unavailable") &&
		len(rawHTML) < 48*1024 {
		return true
	}
	title := wave3CommCleanText(extractTitleLinearQuick(probe))
	if title != "" && (wave3CommRxNotFoundTitle.MatchString(title) || wave3CommRxMaintTitle.MatchString(title) || wave3CommRxErrorTitle.MatchString(title)) {
		return true
	}
	if title != "" && wave3CommRxLoginTitle.MatchString(title) && !hasJSONLDScriptToken(probe) && len(rawHTML) < 48*1024 {
		return true
	}
	if len(rawHTML) < 32*1024 && !hasJSONLDScriptToken(probe) && !strings.Contains(lower, "data-page=") &&
		wave3CommContainsAny(lower, `name="samlrequest"`, `name="samlresponse"`, `<input type="password"`, `type='password'`) &&
		!wave3CommContainsAny(lower, "wagadgetevents", "wagadgetupcomingevents", "wagadgetmemberdirectory", "mn-content", "novi-content-wrapper") {
		return true
	}
	// Empty unhydrated CSR SPA shells (including Athlinks/ACTIVE <meta name="fragment" content="!"> and Misskey SPA shell)
	hasInertia := strings.Contains(lower, "data-page=")
	hasJSONLD := hasJSONLDScriptToken(probe)
	if len(rawHTML) < 24*1024 && !hasJSONLD && !hasInertia {
		isSpaShell := wave3CommContainsAny(lower,
			`<div id="root"></div>`,
			`<div id='root'></div>`,
			`<div id="app"></div>`,
			`<div id='app'></div>`,
			`<div id="__next"></div>`,
			`<div id="__nuxt"></div>`,
			`<div id="misskey_app"></div>`,
			`<app-root></app-root>`,
			`<ui-view></ui-view>`,
		) || (strings.Contains(lower, `<meta name="fragment" content="!"`) && !strings.Contains(lower, "<table") && !strings.Contains(lower, "<article")) ||
			(strings.Contains(lower, "isnotprerender=!1") && !strings.Contains(lower, "<table") && !strings.Contains(lower, "<article"))
		if isSpaShell && !strings.Contains(lower, "<table") && !strings.Contains(lower, "<article") {
			return true
		}
	}
	return false
}

func wave3CommCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3CommRxSpace.ReplaceAllString(s, " "))
}

func wave3CommFragToMD(frag, baseURL string) string {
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

func wave3CommFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CommPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3CommParseASPNetDate(raw string) string {
	s := strings.TrimSpace(raw)
	m := wave3CommRxASPNetDate.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	ms, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return ""
	}
	loc := time.UTC
	if len(m) >= 3 && m[2] != "" {
		if len(m[2]) != 5 {
			return ""
		}
		sign := 1
		if m[2][0] == '-' {
			sign = -1
		}
		hh, errH := strconv.Atoi(m[2][1:3])
		mm, errM := strconv.Atoi(m[2][3:5])
		if errH != nil || errM != nil || hh > 14 || mm > 59 {
			return ""
		}
		loc = time.FixedZone("TZ", sign*(hh*3600+mm*60))
	}
	t := time.UnixMilli(ms).In(loc)
	if t.Year() < 1970 || t.Year() > 2035 {
		return ""
	}
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format(time.RFC3339)
}

func wave3CommNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "/Date(") {
		return wave3CommParseASPNetDate(s)
	}
	if m := wave3CommRxISODate.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if m := wave3CommRxSlashDate.FindStringSubmatch(s); len(m) >= 4 {
		mo, errMo := strconv.Atoi(m[1])
		dy, errDy := strconv.Atoi(m[2])
		yr, errYr := strconv.Atoi(m[3])
		if errMo == nil && errDy == nil && errYr == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			iso := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if len(m) >= 5 && m[4] != "" {
				return iso + " " + m[4]
			}
			return iso
		}
	}
	return ""
}

func wave3CommFormatPrice(raw any) string {
	switch v := raw.(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil && f >= 0 {
			return fmt.Sprintf("$%.2f", f)
		}
	case float64:
		if v >= 0 {
			return fmt.Sprintf("$%.2f", v)
		}
	case int:
		if v >= 0 {
			return fmt.Sprintf("$%d.00", v)
		}
	case string:
		s := strings.TrimSpace(strings.TrimPrefix(v, "$"))
		s = strings.ReplaceAll(s, ",", "")
		if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
			return fmt.Sprintf("$%.2f", f)
		}
	}
	return ""
}

func wave3CommResolveURL(rawRef, baseURL string) string {
	ref := strings.TrimSpace(stdhtml.UnescapeString(rawRef))
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(strings.ToLower(ref), "javascript:") || strings.HasPrefix(strings.ToLower(ref), "mailto:") {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		if u.Scheme == "https" || u.Scheme == "http" {
			return u.String()
		}
		return ""
	}
	if baseURL == "" {
		return ""
	}
	b, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	res := b.ResolveReference(u)
	if res.Scheme == "https" || res.Scheme == "http" {
		return res.String()
	}
	return ""
}

func wave3CommExtractAttr(tag, attrName string) string {
	lowTag := asciiLowerExtractString(tag)
	needle := strings.ToLower(attrName) + "="
	idx := strings.Index(lowTag, needle)
	for idx > 0 {
		prev := lowTag[idx-1]
		if prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' {
			break
		}
		nextIdx := strings.Index(lowTag[idx+len(needle):], needle)
		if nextIdx < 0 {
			idx = -1
			break
		}
		idx = idx + len(needle) + nextIdx
	}
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(tag[idx+len(needle):], " \t\r\n")
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote == '"' || quote == '\'' {
		rest = rest[1:]
		if end := strings.IndexByte(rest, quote); end >= 0 {
			return rest[:end]
		}
		return ""
	}
	end := strings.IndexAny(rest, " \t\r\n>")
	if end >= 0 {
		return rest[:end]
	}
	return rest
}

func wave3CommExtractMeta(rawHTML, key string) string {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	target := strings.ToLower(key)
	pos := 0
	for pos < len(probe) {
		idx := indexFoldASCIIExtract(probe[pos:], "<meta")
		if idx < 0 {
			break
		}
		start := pos + idx
		end := strings.IndexByte(probe[start:], '>')
		if end < 0 {
			break
		}
		tag := probe[start : start+end+1]
		pos = start + end + 1
		lowTag := asciiLowerExtractString(tag)
		if !strings.Contains(lowTag, target) {
			continue
		}
		nameVal := wave3CommExtractAttr(tag, "property")
		if nameVal == "" {
			nameVal = wave3CommExtractAttr(tag, "name")
		}
		if strings.EqualFold(nameVal, key) {
			if content := wave3CommCleanText(wave3CommExtractAttr(tag, "content")); content != "" {
				return content
			}
		}
	}
	return ""
}

type wave3CommTagMatch struct {
	Tag     string
	OpenTag string
	Inner   string
}

func wave3CommScanTags(htmlStr string, limit int) []wave3CommTagMatch {
	var out []wave3CommTagMatch
	pos := 0
	for pos < len(htmlStr) && len(out) < limit {
		lt := strings.IndexByte(htmlStr[pos:], '<')
		if lt < 0 {
			break
		}
		start := pos + lt
		if start+2 >= len(htmlStr) {
			break
		}
		if htmlStr[start+1] == '/' || htmlStr[start+1] == '!' || htmlStr[start+1] == '?' {
			gt := strings.IndexByte(htmlStr[start:], '>')
			if gt < 0 {
				break
			}
			pos = start + gt + 1
			continue
		}
		gt := strings.IndexByte(htmlStr[start:], '>')
		if gt < 0 {
			break
		}
		openTag := htmlStr[start : start+gt+1]
		nameEnd := 1
		for nameEnd < len(openTag)-1 {
			c := openTag[nameEnd]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '>' {
				break
			}
			nameEnd++
		}
		tag := asciiLowerExtractString(openTag[1:nameEnd])
		pos = start + gt + 1
		if tag == "script" || tag == "style" || tag == "noscript" || tag == "svg" {
			if closeIdx := indexFoldASCIIExtract(htmlStr[pos:], "</"+tag); closeIdx >= 0 {
				if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
					pos = pos + closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tag {
		case "h1", "h2", "h3", "p", "li", "tr", "td", "th", "article", "time", "span":
			closeTok := "</" + tag
			closeIdx := indexFoldASCIIExtract(htmlStr[pos:], closeTok)
			if closeIdx >= 0 && closeIdx <= 16384 {
				out = append(out, wave3CommTagMatch{
					Tag:     tag,
					OpenTag: openTag,
					Inner:   htmlStr[pos : pos+closeIdx],
				})
				if tag != "article" && tag != "tr" {
					if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
						pos = pos + closeIdx + cgt + 1
					}
				}
			}
		}
	}
	return out
}

func wave3CommExtractBestHeadingAndSite(rawHTML string) (string, string) {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	pageTitle := wave3CommCleanText(extractTitleLinearQuick(probe))
	ogTitle := wave3CommExtractMeta(probe, "og:title")
	siteName := wave3CommExtractMeta(probe, "og:site_name")

	h1 := ""
	for _, m := range wave3CommScanTags(probe, 80) {
		if m.Tag == "h1" {
			cand := wave3CommCleanText(m.Inner)
			if cand != "" && !wave3CommRxGenericHead.MatchString(cand) && len(cand) <= 220 {
				h1 = cand
				break
			}
		}
	}

	cleanedPage := pageTitle
	if cleanedPage != "" {
		parts := wave3CommRxTitleSep.Split(cleanedPage, 4)
		for _, p := range parts {
			cand := strings.TrimSpace(p)
			if cand != "" && !wave3CommRxGenericHead.MatchString(cand) {
				cleanedPage = cand
				break
			}
		}
	}
	best := wave3CommFirstNonEmpty(h1, ogTitle, cleanedPage, pageTitle)
	return best, siteName
}

func wave3CommExtractBalancedDivsByClass(rawHTML, classNeedle string, limit int) []string {
	var out []string
	needleLower := strings.ToLower(classNeedle)
	pos := 0
	for pos < len(rawHTML) && len(out) < limit {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needleLower)
		if idx < 0 {
			break
		}
		hit := pos + idx
		openStart := strings.LastIndex(rawHTML[:hit], "<div")
		if openStart < 0 || hit-openStart > 400 {
			pos = hit + len(needleLower)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needleLower)
			continue
		}
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], "<div")
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], "</div")
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				depth++
				cur += nextOpen + 4
			} else {
				depth--
				cur += nextClose + 6
				if depth == 0 {
					endPos = cur
					break
				}
			}
		}
		if endPos > openStart {
			out = append(out, rawHTML[openStart:endPos])
			pos = endPos
		} else {
			pos = hit + len(needleLower)
		}
	}
	return out
}

func wave3CommExtractAnchorLinks(rawHTML, baseURL string, pathNeedles []string, limit int) []struct{ Text, URL string } {
	var out []struct{ Text, URL string }
	seen := make(map[string]bool)
	scan := rawHTML
	if len(scan) > 512*1024 {
		scan = scan[:512*1024]
	}
	pos := 0
	for pos < len(scan) && len(out) < limit {
		idx := indexFoldASCIIExtract(scan[pos:], "<a ")
		if idx < 0 {
			break
		}
		start := pos + idx
		gt := strings.IndexByte(scan[start:], '>')
		if gt < 0 {
			break
		}
		openTag := scan[start : start+gt+1]
		closeIdx := indexFoldASCIIExtract(scan[start+gt+1:], "</a>")
		pos = start + gt + 1
		if closeIdx < 0 || closeIdx > 2048 {
			continue
		}
		inner := wave3CommCleanText(scan[pos : pos+closeIdx])
		pos += closeIdx + 4
		href := wave3CommExtractAttr(openTag, "href")
		resolved := wave3CommResolveURL(href, baseURL)
		if resolved == "" || seen[resolved] {
			continue
		}
		if len(pathNeedles) > 0 {
			lowURL := strings.ToLower(resolved)
			matched := false
			for _, pn := range pathNeedles {
				if strings.Contains(lowURL, pn) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		seen[resolved] = true
		if inner == "" {
			inner = resolved
		}
		out = append(out, struct{ Text, URL string }{Text: inner, URL: resolved})
	}
	return out
}

func wave3CommExtractDOMSnippets(rawHTML string, maxSnippets int) (headings []string, paragraphs []string, listItems []string) {
	scan := rawHTML
	if len(scan) > 256*1024 {
		scan = scan[:256*1024]
	}
	lower := asciiLowerExtractString(scan)
	if idx := strings.Index(lower, "<main"); idx >= 0 {
		if end := strings.Index(lower[idx:], "</main>"); end > 0 {
			scan = scan[idx : idx+end+7]
		}
	}
	seen := make(map[string]bool)
	for _, m := range wave3CommScanTags(scan, 260) {
		txt := wave3CommCleanText(m.Inner)
		if len(txt) < 4 || len(txt) > 800 || seen[txt] {
			continue
		}
		seen[txt] = true
		switch m.Tag {
		case "h1", "h2", "h3":
			if !wave3CommRxGenericHead.MatchString(txt) && len(headings) < maxSnippets {
				headings = append(headings, txt)
			}
		case "p", "article":
			if len(txt) >= 24 && len(paragraphs) < maxSnippets {
				paragraphs = append(paragraphs, txt)
			}
		case "li":
			if len(txt) >= 10 && len(listItems) < maxSnippets {
				listItems = append(listItems, txt)
			}
		}
	}
	return headings, paragraphs, listItems
}

func wave3CommRenderBulletsAndSections(title string, bullets []string, sections []string) string {
	var sb strings.Builder
	if title != "" {
		sb.WriteString("# ")
		sb.WriteString(escapeDeclMarkdownBrackets(title))
		sb.WriteString("\n\n")
	}
	for _, b := range bullets {
		if strings.TrimSpace(b) != "" {
			sb.WriteString(b)
			sb.WriteByte('\n')
		}
	}
	if len(bullets) > 0 && len(sections) > 0 {
		sb.WriteByte('\n')
	}
	for _, sec := range sections {
		if strings.TrimSpace(sec) != "" {
			sb.WriteString(sec)
			sb.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// ── #243 Wild Apricot HTML Extractor ──────────────────────────────────────────────────────────────

func wave3CommExtractWildApricotHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	if !wave3CommContainsAny(lowerProbe, "wagadget", "wildapricot", `id="idevent`, `id='idevent`, "idevent=", "var idevent") {
		return nil
	}
	// Reject WaGadgetLoginButton-only gated shells without public event/directory content
	hasPublicGadget := wave3CommContainsAny(lowerProbe,
		"wagadgetevents", "wagadgetupcomingevents", "wagadgetmemberdirectory", "wagadgetcontent",
	)
	if strings.Contains(lowerProbe, "wagadgetloginbutton") && !hasPublicGadget {
		return nil
	}
	if wave3CommContainsAny(lowerProbe, "login to view", "members only", "log in to continue") &&
		!wave3CommContainsAny(lowerProbe, "wagadgeteventsstatedetails", "wagadgetmemberdirectorystatelist", "wagadgetupcomingevents") {
		return nil
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Wild Apricot Portal"
	}
	desc := wave3CommExtractMeta(rawHTML, "description")

	var records []map[string]any
	var links []string
	var eventLines []string
	var memberLines []string

	// Event details or upcoming events
	for _, cls := range []string{"WaGadgetEventsStateDetails", "WaGadgetUpcomingEvents", "WaGadgetEvents"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 10) {
			for _, ln := range wave3CommExtractAnchorLinks(blk, baseURL, []string{"/event-", "event"}, 15) {
				if len(records) >= wave3CommMaxRecords {
					break
				}
				records = append(records, map[string]any{"kind": "event", "title": ln.Text, "url": ln.URL})
				links = append(links, ln.URL)
				eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
			}
			for _, m := range wave3CommScanTags(blk, 40) {
				if m.Tag == "p" || m.Tag == "li" {
					txt := wave3CommCleanText(m.Inner)
					if len(txt) >= 18 && len(eventLines) < 20 {
						eventLines = append(eventLines, "- "+escapeDeclMarkdownBrackets(txt))
					}
				}
			}
		}
	}

	// Member directory
	for _, cls := range []string{"WaGadgetMemberDirectory", "memberDirectoryContainer"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 5) {
			for _, m := range wave3CommScanTags(blk, 60) {
				if m.Tag == "tr" || m.Tag == "li" || m.Tag == "p" {
					txt := wave3CommCleanText(m.Inner)
					if len(txt) >= 8 && len(txt) <= 240 && len(records) < wave3CommMaxRecords {
						records = append(records, map[string]any{"kind": "member", "entry": txt})
						memberLines = append(memberLines, "- "+escapeDeclMarkdownBrackets(txt))
					}
				}
			}
		}
	}

	headings, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	// Filter out Wild Apricot's hidden "Wrong document context!" heading if present
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if len(eventLines) == 0 && len(memberLines) == 0 && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: Wild Apricot")
	if siteName != "" {
		bullets = append(bullets, "- **Association**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Events\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(memberLines) > 0 {
		sections = append(sections, "## Member Directory\n\n"+strings.Join(memberLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Details\n\n"+strings.Join(paras, "\n\n"))
	}

	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #244 Association AMS Pack HTML Extractor (Novi AMS, MemberClicks, YourMembership) ─────────────

func wave3CommExtractAssociationAMSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	isNovi := wave3CommContainsAny(lowerProbe, "noviams", "novi-file-uploads", "novi-core-assets", "novi-content-wrapper", "novicon-")
	isMemberClicks := wave3CommContainsAny(lowerProbe, "personifycorp", "personify.com", "personifycloud", "personify_orig", "memberclicks", "/external/wcpages/", "wc-eventcalendar")
	isYM := wave3CommContainsAny(lowerProbe, "site-ym", "yourmembership", "ym-event", "ym-directory")
	if !isNovi && !isMemberClicks && !isYM {
		return nil
	}

	platform := "Novi AMS"
	if isMemberClicks && !isNovi {
		platform = "MemberClicks / Personify"
	} else if isYM && !isNovi {
		platform = "YourMembership"
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = platform + " Association Portal"
	}
	desc := wave3CommExtractMeta(rawHTML, "description")

	var records []map[string]any
	var links []string
	var eventLines []string

	for _, cls := range []string{"event-list-container", "novi-content-wrapper", "wc-EventCalendarSmallBox", "g-events__content"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 12) {
			for _, ln := range wave3CommExtractAnchorLinks(blk, baseURL, []string{"event", "directory", "member", "calendar"}, 20) {
				if len(records) >= wave3CommMaxRecords {
					break
				}
				records = append(records, map[string]any{"title": ln.Text, "url": ln.URL})
				links = append(links, ln.URL)
				eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
			}
		}
	}

	headings, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	if len(eventLines) == 0 {
		for _, ln := range wave3CommExtractAnchorLinks(rawHTML, baseURL, []string{"/events/", "/event/", "/directory/", "/external/wcpages/"}, 20) {
			if len(records) >= wave3CommMaxRecords {
				break
			}
			records = append(records, map[string]any{"title": ln.Text, "url": ln.URL})
			links = append(links, ln.URL)
			eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(ln.Text), ln.URL))
		}
	}
	if len(eventLines) == 0 && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: "+platform)
	if siteName != "" {
		bullets = append(bullets, "- **Association**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Events & Directory\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(eventLines) == 0 && len(listItems) > 0 {
		var lines []string
		for _, li := range listItems {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(li))
		}
		sections = append(sections, "## Items\n\n"+strings.Join(lines, "\n"))
	}

	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #245 RunSignup JSON & HTML Extractors ─────────────────────────────────────────────────────────

func wave3CommFormatRunSignupJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	var races []map[string]any
	if rawRaces, ok := m["races"].([]any); ok {
		for _, item := range rawRaces {
			if im, ok := item.(map[string]any); ok {
				if rm, ok := im["race"].(map[string]any); ok {
					races = append(races, rm)
				} else if im["race_id"] != nil || im["name"] != nil {
					races = append(races, im)
				}
			}
		}
	} else if rm, ok := m["race"].(map[string]any); ok {
		races = append(races, rm)
	}
	if len(races) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	var links []string

	for _, r := range races {
		name := wave3CommPlain(r["name"], 220)
		if name == "" {
			continue
		}
		raceID := wave3CommPlain(r["race_id"], 32)
		raceURL := SanitizeSchemaHTTPSURL(r["url"], origURL)
		nextDate := wave3CommNormalizeDate(wave3CommPlain(r["next_date"], 64))
		lastDate := wave3CommNormalizeDate(wave3CommPlain(r["last_date"], 64))
		regOpen := wave3CommPlain(r["is_registration_open"], 16)
		descRaw := jsonScalarToString(r["description"])
		descMD := wave3CommFragToMD(descRaw, origURL)
		if len(descMD) > 1500 {
			descMD = descMD[:1500]
		}

		locStr := ""
		if addr, ok := r["address"].(map[string]any); ok {
			city := wave3CommPlain(addr["city"], 80)
			state := wave3CommPlain(addr["state"], 40)
			zip := wave3CommPlain(addr["zipcode"], 20)
			parts := make([]string, 0, 3)
			if city != "" {
				parts = append(parts, city)
			}
			if state != "" {
				parts = append(parts, state)
			}
			if zip != "" {
				parts = append(parts, zip)
			}
			locStr = strings.Join(parts, ", ")
		}

		rec := map[string]any{"name": name}
		if raceID != "" {
			rec["raceId"] = raceID
		}
		if nextDate != "" {
			rec["nextDate"] = nextDate
		}
		if lastDate != "" {
			rec["lastDate"] = lastDate
		}
		if locStr != "" {
			rec["location"] = locStr
		}
		if raceURL != "" {
			rec["url"] = raceURL
			links = append(links, raceURL)
		}
		if len(records) < wave3CommMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		if len(races) > 1 {
			sb.WriteString("### " + escapeDeclMarkdownBrackets(name) + "\n\n")
		}
		if raceID != "" {
			sb.WriteString("- **Race ID**: `" + raceID + "`\n")
		}
		if nextDate != "" {
			sb.WriteString("- **Next Date**: " + nextDate + "\n")
		}
		if lastDate != "" {
			sb.WriteString("- **Last Date**: " + lastDate + "\n")
		}
		if locStr != "" {
			sb.WriteString("- **Location**: " + escapeDeclMarkdownBrackets(locStr) + "\n")
		}
		if regOpen != "" {
			sb.WriteString("- **Registration Open**: " + regOpen + "\n")
		}
		if raceURL != "" {
			sb.WriteString("- **Race URL**: " + raceURL + "\n")
		}
		if evArr, ok := r["events"].([]any); ok && len(evArr) > 0 {
			var evRows []string
			for _, evEl := range evArr {
				em, ok := evEl.(map[string]any)
				if !ok {
					continue
				}
				evName := wave3CommPlain(em["name"], 140)
				if evName == "" {
					continue
				}
				evDist := wave3CommPlain(em["distance"], 60)
				evStart := wave3CommPlain(em["start_time"], 64)
				evRows = append(evRows, fmt.Sprintf("| %s | %s | %s |",
					escapeDeclMarkdownBrackets(evName),
					wave3CommFirstNonEmpty(evDist, "-"),
					wave3CommFirstNonEmpty(evStart, "-"),
				))
				if len(evRows) >= 15 {
					break
				}
			}
			if len(evRows) > 0 {
				sb.WriteString("\n| Event | Distance | Start Time |\n|---|---|---|\n" + strings.Join(evRows, "\n") + "\n")
			}
		}
		if descMD != "" {
			sb.WriteString("\n" + descMD + "\n")
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
	}

	if len(records) == 0 {
		return nil, false
	}
	title := wave3CommPlain(races[0]["name"], 220)
	if len(races) > 1 {
		title = fmt.Sprintf("RunSignup Races (%d)", len(races))
	}
	bullets := []string{"- **Platform**: RunSignup"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func wave3CommExtractRunSignupHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) && !containsAnyFoldASCIIExtract(rawHTML, "runsignup", "race") {
		return nil
	}
	if res := wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, "RunSignup"); res != nil {
		return res
	}
	title, _ := wave3CommExtractBestHeadingAndSite(rawHTML)
	desc := wave3CommExtractMeta(rawHTML, "description")
	_, paras, _ := wave3CommExtractDOMSnippets(rawHTML, 10)
	if title == "" || (desc == "" && len(paras) == 0) {
		return nil
	}
	bullets := []string{"- **Platform**: RunSignup"}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Race Info\n\n"+strings.Join(paras, "\n\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #246 BikeReg & USA Cycling JSON & HTML Extractors ─────────────────────────────────────────────

func wave3CommFormatBikeRegJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	rawEvents, ok := m["MatchingEvents"].([]any)
	if !ok || len(rawEvents) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	var links []string

	for _, el := range rawEvents {
		ev, ok := el.(map[string]any)
		if !ok {
			continue
		}
		name := wave3CommPlain(ev["EventName"], 220)
		if name == "" {
			continue
		}
		evID := wave3CommPlain(ev["EventId"], 32)
		evDate := wave3CommNormalizeDate(wave3CommPlain(ev["EventDate"], 64))
		evEndDate := wave3CommNormalizeDate(wave3CommPlain(ev["EventEndDate"], 64))
		city := wave3CommPlain(ev["EventCity"], 80)
		state := wave3CommPlain(ev["EventState"], 40)
		addr := wave3CommPlain(ev["EventAddress"], 140)
		evURL := SanitizeSchemaHTTPSURL(ev["EventUrl"], origURL)

		locParts := make([]string, 0, 3)
		if addr != "" {
			locParts = append(locParts, addr)
		}
		if city != "" {
			locParts = append(locParts, city)
		}
		if state != "" {
			locParts = append(locParts, state)
		}
		locStr := strings.Join(locParts, ", ")

		rec := map[string]any{"eventName": name}
		if evID != "" {
			rec["eventId"] = evID
		}
		if evDate != "" {
			rec["eventDate"] = evDate
		}
		if evEndDate != "" {
			rec["eventEndDate"] = evEndDate
		}
		if locStr != "" {
			rec["location"] = locStr
		}
		if evURL != "" {
			rec["url"] = evURL
			links = append(links, evURL)
		}

		var catRows []string
		if cats, ok := ev["Categories"].([]any); ok {
			for _, ce := range cats {
				cm, ok := ce.(map[string]any)
				if !ok {
					continue
				}
				cName := wave3CommPlain(cm["CategoryName"], 160)
				if cName == "" {
					continue
				}
				dist := wave3CommPlain(cm["Distance"], 60)
				fee := wave3CommFormatPrice(cm["EntryFee"])
				startTime := wave3CommPlain(cm["StartTime"], 32)
				catDate := ""
				if cdArr, ok := cm["CategoryDates"].([]any); ok && len(cdArr) > 0 {
					catDate = wave3CommNormalizeDate(wave3CommPlain(cdArr[0], 64))
				}
				catRows = append(catRows, fmt.Sprintf("| %s | %s | %s | %s | %s |",
					escapeDeclMarkdownBrackets(cName),
					wave3CommFirstNonEmpty(catDate, "-"),
					wave3CommFirstNonEmpty(startTime, "-"),
					wave3CommFirstNonEmpty(dist, "-"),
					wave3CommFirstNonEmpty(fee, "-"),
				))
				if len(catRows) >= 15 {
					break
				}
			}
		}
		if len(records) < wave3CommMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		sb.WriteString("### " + escapeDeclMarkdownBrackets(name) + "\n\n")
		if evID != "" {
			sb.WriteString("- **Event ID**: `" + evID + "`\n")
		}
		if evDate != "" {
			sb.WriteString("- **Event Date**: " + evDate + "\n")
		}
		if locStr != "" {
			sb.WriteString("- **Location**: " + escapeDeclMarkdownBrackets(locStr) + "\n")
		}
		if evURL != "" {
			sb.WriteString("- **URL**: " + evURL + "\n")
		}
		if len(catRows) > 0 {
			sb.WriteString("\n| Category | Date | Start | Distance | Entry Fee |\n|---|---|---|---|---|\n" + strings.Join(catRows, "\n") + "\n")
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
		if len(sections) >= wave3CommMaxRecords {
			break
		}
	}

	if len(records) == 0 {
		return nil, false
	}
	title := wave3CommPlain(records[0]["eventName"], 220)
	if len(records) > 1 {
		title = fmt.Sprintf("BikeReg Events (%d)", len(records))
	}
	bullets := []string{"- **Platform**: BikeReg"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func wave3CommExtractBikeRegUSACyclingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	// 1. Sport80 / USA Cycling Inertia data-page JSON
	if jb, ok := extractInertiaDataPageBytesGo(rawHTML); ok {
		if parsed, okDec := decodeJSONWithNumbers(jb); okDec {
			if root, okMap := parsed.(map[string]any); okMap {
				component := wave3CommPlain(root["component"], 120)
				props, _ := root["props"].(map[string]any)
				if props != nil {
					if res := wave3CommExtractSport80Inertia(component, props, baseURL, extractorID); res != nil {
						return res
					}
				}
			}
		}
	}

	// 2. Unchallenged BikeReg / USA Cycling SportsEvent JSON-LD or HTML
	if hasJSONLDScriptToken(rawHTML) {
		if res := wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, "BikeReg / USA Cycling"); res != nil {
			return res
		}
	}
	lowerProbe := wave3CommLowerProbe(rawHTML, 128*1024)
	if !wave3CommContainsAny(lowerProbe, "bikereg", "usacycling", "sport80") {
		return nil
	}
	title, _ := wave3CommExtractBestHeadingAndSite(rawHTML)
	desc := wave3CommExtractMeta(rawHTML, "description")
	_, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 12)
	if title == "" || (desc == "" && len(paras) == 0 && len(listItems) == 0) {
		return nil
	}
	bullets := []string{"- **Platform**: BikeReg / USA Cycling"}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Event Details\n\n"+strings.Join(paras, "\n\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

func wave3CommExtractSport80Inertia(component string, props map[string]any, baseURL, extractorID string) *DeclarativePostFetchResult {
	orgName := "USA Cycling"
	if shared, ok := props["_shared"].(map[string]any); ok {
		if sd, ok := shared["subdomain_data"].(map[string]any); ok {
			if n := wave3CommPlain(sd["name"], 120); n != "" {
				orgName = n
			}
		}
	}

	var records []map[string]any
	var links []string
	var sections []string

	// FindEventsPage: props.events[]
	if evArr, ok := props["events"].([]any); ok && len(evArr) > 0 {
		var rows []string
		for _, el := range evArr {
			em, ok := el.(map[string]any)
			if !ok {
				continue
			}
			evName := wave3CommFirstNonEmpty(wave3CommPlain(em["name"], 180), wave3CommPlain(em["title"], 180))
			if evName == "" {
				continue
			}
			loc := wave3CommPlain(em["location"], 160)
			evURL := SanitizeSchemaHTTPSURL(wave3CommFirstNonEmpty(wave3CommPlain(em["full_details_url"], 300), wave3CommPlain(em["main_action_url"], 300)), baseURL)
			dateStr := ""
			if dm, ok := em["date"].(map[string]any); ok {
				dateStr = strings.TrimSpace(wave3CommPlain(dm["month"], 16) + " " + wave3CommPlain(dm["day"], 8) + " " + wave3CommPlain(dm["year"], 8))
			}
			if dateStr == "" {
				dateStr = wave3CommPlain(em["entry_open_date"], 40)
			}
			rec := map[string]any{"name": evName}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			if loc != "" {
				rec["location"] = loc
			}
			if evURL != "" {
				rec["url"] = evURL
				links = append(links, evURL)
			}
			if len(records) < wave3CommMaxRecords {
				records = append(records, rec)
			}
			rows = append(rows, fmt.Sprintf("| %s | %s | %s |",
				escapeDeclMarkdownBrackets(evName),
				wave3CommFirstNonEmpty(dateStr, "-"),
				escapeDeclMarkdownBrackets(wave3CommFirstNonEmpty(loc, "-")),
			))
			if len(rows) >= wave3CommMaxRecords {
				break
			}
		}
		if len(rows) > 0 {
			sections = append(sections, "## Events\n\n| Event | Date | Location |\n|---|---|---|\n"+strings.Join(rows, "\n"))
		}
	}

	// ResultsPage: props.results_page
	if rp, ok := props["results_page"].(map[string]any); ok {
		rHead := wave3CommPlain(rp["results_heading"], 180)
		rOverview := wave3CommFragToMD(stdhtml.UnescapeString(jsonScalarToString(rp["results_and_rankings_overview_text"])), baseURL)
		if rHead != "" || rOverview != "" {
			var sb strings.Builder
			if rHead != "" {
				sb.WriteString("## " + escapeDeclMarkdownBrackets(rHead) + "\n\n")
			}
			if rOverview != "" {
				sb.WriteString(rOverview)
			}
			sections = append(sections, strings.TrimSpace(sb.String()))
		}
		if resList, ok := rp["results"].([]any); ok && len(resList) > 0 {
			var rRows []string
			for _, re := range resList {
				rm, ok := re.(map[string]any)
				if !ok {
					continue
				}
				rName := wave3CommFirstNonEmpty(wave3CommPlain(rm["name"], 160), wave3CommPlain(rm["event_name"], 160), wave3CommPlain(rm["title"], 160))
				rDate := wave3CommNormalizeDate(wave3CommPlain(rm["date"], 64))
				if rName != "" {
					records = append(records, map[string]any{"name": rName, "date": rDate})
					rRows = append(rRows, fmt.Sprintf("- %s (%s)", escapeDeclMarkdownBrackets(rName), wave3CommFirstNonEmpty(rDate, "-")))
				}
			}
			if len(rRows) > 0 {
				sections = append(sections, "## Results\n\n"+strings.Join(rRows, "\n"))
			}
		}
	}

	if len(sections) == 0 {
		return nil
	}
	title := wave3CommFirstNonEmpty(wave3CommPlain(props["title"], 160), orgName+" ("+component+")")
	if title == "Events" || title == "Results" {
		title = orgName + " " + title
	}
	bullets := []string{
		"- **Organization**: " + escapeDeclMarkdownBrackets(orgName),
		"- **Platform**: Sport80 Inertia",
	}
	if component != "" {
		bullets = append(bullets, "- **View**: `"+component+"`")
	}
	if rc := wave3CommPlain(props["result_count"], 24); rc != "" {
		bullets = append(bullets, "- **Result Count**: "+rc)
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #247 Race Results Pack HTML Extractor (Athlinks, Race Roster, ACTIVE) ─────────────────────────

func wave3CommExtractRaceResultsPackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 256*1024)
	// Strictly reject empty/unhydrated CSR shells even if GTM/favicon is present
	if wave3CommContainsAny(lowerProbe, `<meta name="fragment" content="!"`, `isnotprerender=!1`, `<div id="root"></div>`, `<div id="app"></div>`) {
		hasSubstantive := hasJSONLDScriptToken(rawHTML) ||
			wave3CommContainsAny(lowerProbe, "athlete-result", "race-results", "<table", "<tr")
		if !hasSubstantive {
			return nil
		}
	}

	// 1. SportsEvent / Event JSON-LD (e.g. active.com event pages, raceroster event pages)
	if hasJSONLDScriptToken(rawHTML) {
		if res := wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, "Race Results Pack"); res != nil {
			return res
		}
	}

	// 2. Rendered results tables or athlete result blocks
	var records []map[string]any
	var rowsMD []string
	if wave3CommContainsAny(lowerProbe, "athlete-result", "race-results", "results-table", "<table") {
		for _, m := range wave3CommScanTags(rawHTML, 120) {
			if m.Tag == "tr" {
				txt := wave3CommCleanText(m.Inner)
				if len(txt) >= 8 && len(txt) <= 260 && len(records) < wave3CommMaxRecords {
					records = append(records, map[string]any{"row": txt})
					rowsMD = append(rowsMD, "- "+escapeDeclMarkdownBrackets(txt))
				}
			}
		}
	}
	for _, cls := range []string{"athlete-result", "race-results", "event-details"} {
		for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, cls, 15) {
			txt := wave3CommCleanText(blk)
			if len(txt) >= 12 && len(txt) <= 300 && len(records) < wave3CommMaxRecords {
				records = append(records, map[string]any{"entry": txt})
				rowsMD = append(rowsMD, "- "+escapeDeclMarkdownBrackets(txt))
			}
		}
	}
	if len(rowsMD) == 0 {
		return nil
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Race Results"
	}
	desc := wave3CommExtractMeta(rawHTML, "description")
	bullets := []string{"- **Platform**: Endurance Race Results"}
	if siteName != "" {
		bullets = append(bullets, "- **Site**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	sections = append(sections, "## Results & Event Details\n\n"+strings.Join(rowsMD, "\n"))
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Records:     records,
	}
}

func wave3CommExtractSportsEventJSONLD(rawHTML, baseURL, extractorID, platform string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
		t := strings.ToLower(wave3CommPlain(ent["@type"], 80))
		if !strings.Contains(t, "event") {
			continue
		}
		name := wave3CommPlain(ent["name"], 220)
		if name == "" {
			continue
		}
		start := wave3CommNormalizeDate(wave3CommPlain(ent["startDate"], 64))
		end := wave3CommNormalizeDate(wave3CommPlain(ent["endDate"], 64))
		desc := wave3CommPlain(ent["description"], 1200)
		evURL := SanitizeSchemaHTTPSURL(ent["url"], baseURL)

		locName := ""
		if loc, ok := ent["location"].(map[string]any); ok {
			ln := wave3CommPlain(loc["name"], 120)
			addrParts := []string{}
			if addr, ok := loc["address"].(map[string]any); ok {
				for _, k := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode"} {
					if v := wave3CommPlain(addr[k], 80); v != "" {
						addrParts = append(addrParts, v)
					}
				}
			}
			if ln != "" && len(addrParts) > 0 {
				locName = ln + " (" + strings.Join(addrParts, ", ") + ")"
			} else {
				locName = wave3CommFirstNonEmpty(ln, strings.Join(addrParts, ", "))
			}
		}

		bullets := []string{"- **Platform**: " + platform}
		if start != "" {
			bullets = append(bullets, "- **Start Date**: "+start)
		}
		if end != "" {
			bullets = append(bullets, "- **End Date**: "+end)
		}
		if locName != "" {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(locName))
		}
		if baseURL != "" {
			bullets = append(bullets, "- **Source**: "+baseURL)
		}

		rec := map[string]any{"name": name}
		if start != "" {
			rec["startDate"] = start
		}
		if locName != "" {
			rec["location"] = locName
		}
		var links []string
		if evURL != "" {
			rec["url"] = evURL
			links = append(links, evURL)
		}

		var sections []string
		if desc != "" {
			sections = append(sections, desc)
		}
		md := wave3CommRenderBulletsAndSections(name, bullets, sections)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: desc,
			Markdown:    md,
			Links:       links,
			Records:     []map[string]any{rec},
		}
	}
	return nil
}

// ── #248 Lemmy JSON & HTML Extractors ─────────────────────────────────────────────────────────────

func wave3CommFormatLemmyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	// 1. Single post_view
	if pv, ok := m["post_view"].(map[string]any); ok {
		post, _ := pv["post"].(map[string]any)
		if post == nil {
			return nil, false
		}
		title := wave3CommPlain(post["name"], 260)
		if title == "" {
			return nil, false
		}
		body := strings.TrimSpace(jsonScalarToString(post["body"]))
		postURL := SanitizeSchemaHTTPSURL(post["url"], origURL)
		published := wave3CommNormalizeDate(wave3CommPlain(post["published"], 64))
		author := ""
		if cr, ok := pv["creator"].(map[string]any); ok {
			author = wave3CommFirstNonEmpty(wave3CommPlain(cr["display_name"], 80), wave3CommPlain(cr["name"], 80))
		}
		commName := ""
		if cm, ok := pv["community"].(map[string]any); ok {
			commName = wave3CommPlain(cm["name"], 80)
		}
		bullets := []string{"- **Platform**: Lemmy"}
		if commName != "" {
			bullets = append(bullets, "- **Community**: `!"+commName+"`")
		}
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if published != "" {
			bullets = append(bullets, "- **Published**: "+published)
		}
		if counts, ok := pv["counts"].(map[string]any); ok {
			score := wave3CommPlain(counts["score"], 20)
			cmts := wave3CommPlain(counts["comments"], 20)
			if score != "" || cmts != "" {
				bullets = append(bullets, fmt.Sprintf("- **Engagement**: score %s, %s comments", wave3CommFirstNonEmpty(score, "0"), wave3CommFirstNonEmpty(cmts, "0")))
			}
		}
		var links []string
		if postURL != "" {
			bullets = append(bullets, "- **External Link**: "+postURL)
			links = append(links, postURL)
		}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		var sections []string
		if body != "" {
			sections = append(sections, body)
		}
		rec := map[string]any{"title": title}
		if commName != "" {
			rec["community"] = commName
		}
		if author != "" {
			rec["author"] = author
		}
		if published != "" {
			rec["published"] = published
		}
		md := wave3CommRenderBulletsAndSections(title, bullets, sections)
		return &DeclarativeFormattedDoc{
			Title:         title,
			Author:        author,
			PublishedTime: published,
			Markdown:      md,
			Links:         links,
			Records:       []map[string]any{rec},
		}, true
	}

	// 2. community_view
	if cv, ok := m["community_view"].(map[string]any); ok {
		comm, _ := cv["community"].(map[string]any)
		if comm == nil {
			return nil, false
		}
		cName := wave3CommPlain(comm["name"], 100)
		cTitle := wave3CommFirstNonEmpty(wave3CommPlain(comm["title"], 200), cName)
		if cTitle == "" {
			return nil, false
		}
		desc := strings.TrimSpace(jsonScalarToString(comm["description"]))
		bullets := []string{"- **Platform**: Lemmy Community"}
		if cName != "" {
			bullets = append(bullets, "- **Handle**: `!"+cName+"`")
		}
		if counts, ok := cv["counts"].(map[string]any); ok {
			subs := wave3CommPlain(counts["subscribers"], 20)
			posts := wave3CommPlain(counts["posts"], 20)
			if subs != "" {
				bullets = append(bullets, "- **Subscribers**: "+subs)
			}
			if posts != "" {
				bullets = append(bullets, "- **Posts**: "+posts)
			}
		}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		var sections []string
		if desc != "" {
			sections = append(sections, desc)
		}
		md := wave3CommRenderBulletsAndSections(cTitle, bullets, sections)
		return &DeclarativeFormattedDoc{
			Title:    cTitle,
			Markdown: md,
			Records:  []map[string]any{{"name": cName, "title": cTitle}},
		}, true
	}

	// 3. comments[] list
	if rawCmts, ok := m["comments"].([]any); ok && len(rawCmts) > 0 {
		var records []map[string]any
		var cLines []string
		postTitle := ""
		for _, el := range rawCmts {
			cmView, ok := el.(map[string]any)
			if !ok {
				continue
			}
			cObj, _ := cmView["comment"].(map[string]any)
			if cObj == nil {
				continue
			}
			if postTitle == "" {
				if pObj, ok := cmView["post"].(map[string]any); ok {
					postTitle = wave3CommPlain(pObj["name"], 200)
				}
			}
			content := strings.TrimSpace(jsonScalarToString(cObj["content"]))
			if content == "" {
				continue
			}
			author := ""
			if cr, ok := cmView["creator"].(map[string]any); ok {
				author = wave3CommPlain(cr["name"], 80)
			}
			pub := wave3CommNormalizeDate(wave3CommPlain(cObj["published"], 64))
			rec := map[string]any{"author": author, "content": content}
			if pub != "" {
				rec["published"] = pub
			}
			if len(records) < wave3CommMaxRecords {
				records = append(records, rec)
			}
			cLines = append(cLines, fmt.Sprintf("### %s (%s)\n\n%s",
				wave3CommFirstNonEmpty(escapeDeclMarkdownBrackets(author), "user"),
				wave3CommFirstNonEmpty(pub, "-"),
				content,
			))
			if len(cLines) >= wave3CommMaxRecords {
				break
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := wave3CommFirstNonEmpty(postTitle, "Lemmy Comments")
		bullets := []string{"- **Platform**: Lemmy Comments"}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		md := wave3CommRenderBulletsAndSections(title, bullets, cLines)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  records,
		}, true
	}

	return nil, false
}

func wave3CommExtractLemmyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	hasLemmyApp := strings.Contains(lowerProbe, "isodata") ||
		(strings.Contains(lowerProbe, "lemmy") && wave3CommContainsAny(lowerProbe, "/pictrs/", "lemmy-ui", "/api/v3/", "join-lemmy", "community_view", "post_view"))
	if !hasLemmyApp {
		return nil
	}
	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Lemmy Discussion"
	}
	desc := wave3CommExtractMeta(rawHTML, "description")
	_, paras, listItems := wave3CommExtractDOMSnippets(rawHTML, 15)
	if desc == "" && len(paras) == 0 && len(listItems) == 0 {
		return nil
	}
	bullets := []string{"- **Platform**: Lemmy"}
	if siteName != "" {
		bullets = append(bullets, "- **Instance**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(listItems) > 0 {
		var lines []string
		for _, li := range listItems {
			lines = append(lines, "- "+escapeDeclMarkdownBrackets(li))
		}
		sections = append(sections, "## Discussion\n\n"+strings.Join(lines, "\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #249 PeerTube JSON & HTML Extractors ──────────────────────────────────────────────────────────

func wave3CommFormatPeerTubeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	// 1. /api/v1/videos/{id}/captions -> { total, data: [...] }
	if dataArr, hasData := m["data"].([]any); hasData {
		if len(dataArr) == 0 {
			return nil, false
		}
		var records []map[string]any
		var rows []string
		for _, el := range dataArr {
			cm, ok := el.(map[string]any)
			if !ok {
				continue
			}
			langLabel := ""
			if lm, ok := cm["language"].(map[string]any); ok {
				langLabel = wave3CommFirstNonEmpty(wave3CommPlain(lm["label"], 60), wave3CommPlain(lm["id"], 24))
			}
			capPath := wave3CommPlain(cm["captionPath"], 300)
			if langLabel == "" && capPath == "" {
				continue
			}
			rec := map[string]any{"language": langLabel, "captionPath": capPath}
			records = append(records, rec)
			rows = append(rows, fmt.Sprintf("- **%s**: `%s`", wave3CommFirstNonEmpty(langLabel, "Unknown"), capPath))
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "PeerTube Video Captions"
		bullets := []string{"- **Platform**: PeerTube"}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		md := wave3CommRenderBulletsAndSections(title, bullets, []string{"## Captions\n\n" + strings.Join(rows, "\n")})
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  records,
		}, true
	}

	// 2. Video detail (/api/v1/videos/{id})
	name := wave3CommPlain(m["name"], 240)
	if name == "" {
		return nil, false
	}
	desc := strings.TrimSpace(wave3CommFirstNonEmpty(jsonScalarToString(m["description"]), jsonScalarToString(m["truncatedDescription"])))
	if len(desc) > 2000 {
		desc = desc[:2000]
	}
	shortUUID := wave3CommPlain(m["shortUUID"], 40)
	uuid := wave3CommPlain(m["uuid"], 64)
	vidURL := SanitizeSchemaHTTPSURL(m["url"], origURL)
	published := wave3CommNormalizeDate(wave3CommFirstNonEmpty(wave3CommPlain(m["originallyPublishedAt"], 64), wave3CommPlain(m["publishedAt"], 64)))
	dur := wave3CommPlain(m["duration"], 24)
	views := wave3CommPlain(m["views"], 24)
	likes := wave3CommPlain(m["likes"], 24)

	channelName := ""
	if ch, ok := m["channel"].(map[string]any); ok {
		channelName = wave3CommFirstNonEmpty(wave3CommPlain(ch["displayName"], 100), wave3CommPlain(ch["name"], 100))
	}
	author := channelName
	if author == "" {
		if acc, ok := m["account"].(map[string]any); ok {
			author = wave3CommFirstNonEmpty(wave3CommPlain(acc["displayName"], 100), wave3CommPlain(acc["name"], 100))
		}
	}

	bullets := []string{"- **Platform**: PeerTube"}
	if channelName != "" {
		bullets = append(bullets, "- **Channel**: "+escapeDeclMarkdownBrackets(channelName))
	}
	if published != "" {
		bullets = append(bullets, "- **Published**: "+published)
	}
	if dur != "" {
		bullets = append(bullets, "- **Duration (s)**: "+dur)
	}
	if views != "" {
		bullets = append(bullets, "- **Views**: "+views)
	}
	if likes != "" {
		bullets = append(bullets, "- **Likes**: "+likes)
	}
	if cat, ok := m["category"].(map[string]any); ok {
		if lbl := wave3CommPlain(cat["label"], 60); lbl != "" && lbl != "Unknown" {
			bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(lbl))
		}
	}
	if lic, ok := m["licence"].(map[string]any); ok {
		if lbl := wave3CommPlain(lic["label"], 80); lbl != "" && lbl != "Unknown" {
			bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(lbl))
		}
	}
	var links []string
	if vidURL != "" {
		bullets = append(bullets, "- **Watch URL**: "+vidURL)
		links = append(links, vidURL)
	}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}

	rec := map[string]any{"name": name}
	if shortUUID != "" {
		rec["shortUUID"] = shortUUID
	}
	if uuid != "" {
		rec["uuid"] = uuid
	}
	if channelName != "" {
		rec["channel"] = channelName
	}
	if published != "" {
		rec["publishedAt"] = published
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	md := wave3CommRenderBulletsAndSections(name, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:         name,
		Author:        author,
		PublishedTime: published,
		Markdown:      md,
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3CommExtractPeerTubeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	if !strings.Contains(lowerProbe, "peertube") ||
		!wave3CommContainsAny(lowerProbe, "videoobject", "/videos/embed/", "/static/streaming-playlists/", "peertube-", "joinpeertube") {
		return nil
	}

	if hasJSONLDScriptToken(rawHTML) {
		for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
			t := strings.ToLower(wave3CommPlain(ent["@type"], 80))
			if !strings.Contains(t, "videoobject") {
				continue
			}
			name := wave3CommPlain(ent["name"], 240)
			if name == "" {
				continue
			}
			desc := wave3CommPlain(ent["description"], 1200)
			dur := wave3CommPlain(ent["duration"], 40)
			pub := wave3CommNormalizeDate(wave3CommPlain(ent["uploadDate"], 64))
			author := extractAuthorNameSchemaGo(ent["author"])
			embedURL := SanitizeSchemaHTTPSURL(ent["embedUrl"], baseURL)

			bullets := []string{"- **Platform**: PeerTube"}
			if author != "" {
				bullets = append(bullets, "- **Author / Channel**: "+escapeDeclMarkdownBrackets(author))
			}
			if pub != "" {
				bullets = append(bullets, "- **Upload Date**: "+pub)
			}
			if dur != "" {
				bullets = append(bullets, "- **Duration**: "+dur)
			}
			var links []string
			if embedURL != "" {
				bullets = append(bullets, "- **Embed URL**: "+embedURL)
				links = append(links, embedURL)
			}
			if baseURL != "" {
				bullets = append(bullets, "- **Source**: "+baseURL)
			}
			var sections []string
			if desc != "" {
				sections = append(sections, desc)
			}
			md := wave3CommRenderBulletsAndSections(name, bullets, sections)
			return &DeclarativePostFetchResult{
				ExtractorID:   extractorID,
				Title:         name,
				Description:   desc,
				Author:        author,
				PublishedTime: pub,
				Markdown:      md,
				Links:         links,
				Records:       []map[string]any{{"name": name, "duration": dur, "uploadDate": pub}},
			}
		}
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CommExtractMeta(rawHTML, "description")
	if desc == "" {
		desc = wave3CommExtractMeta(rawHTML, "og:description")
	}
	if desc == "" {
		return nil
	}
	bullets := []string{"- **Platform**: PeerTube"}
	if siteName != "" {
		bullets = append(bullets, "- **Instance**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, []string{desc})
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #250 Fediverse Pack JSON & HTML Extractors (Misskey, Kbin / Mbin) ────────────────────────────

func wave3CommFormatFediversePackJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	// 1. ActivityPub JSON (Kbin / Mbin / Federated Page/Note/Article)
	if m["@context"] != nil && m["type"] != nil {
		apType := wave3CommPlain(m["type"], 60)
		apTitle := wave3CommFirstNonEmpty(wave3CommPlain(m["name"], 240), wave3CommPlain(m["summary"], 240))
		apContent := wave3CommFragToMD(jsonScalarToString(m["content"]), origURL)
		pub := wave3CommNormalizeDate(wave3CommPlain(m["published"], 64))
		attr := wave3CommPlain(m["attributedTo"], 240)
		audience := wave3CommPlain(m["audience"], 240)
		if apTitle == "" && apContent == "" {
			return nil, false
		}
		if apTitle == "" {
			apTitle = "ActivityPub " + apType
		}
		bullets := []string{"- **Platform**: Fediverse ActivityPub (" + apType + ")"}
		if attr != "" {
			bullets = append(bullets, "- **Attributed To**: "+attr)
		}
		if audience != "" {
			bullets = append(bullets, "- **Audience**: "+audience)
		}
		if pub != "" {
			bullets = append(bullets, "- **Published**: "+pub)
		}
		var links []string
		if attArr, ok := m["attachment"].([]any); ok {
			for _, a := range attArr {
				if am, ok := a.(map[string]any); ok {
					if href := SanitizeSchemaHTTPSURL(am["href"], origURL); href != "" {
						links = append(links, href)
						bullets = append(bullets, "- **Attachment**: "+href)
					}
				}
			}
		}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		var sections []string
		if apContent != "" {
			sections = append(sections, apContent)
		}
		md := wave3CommRenderBulletsAndSections(apTitle, bullets, sections)
		return &DeclarativeFormattedDoc{
			Title:         apTitle,
			Author:        attr,
			PublishedTime: pub,
			Markdown:      md,
			Links:         links,
			Records:       []map[string]any{{"type": apType, "title": apTitle, "published": pub}},
		}, true
	}

	// 2. Misskey Note JSON (/api/notes/show)
	noteID := wave3CommPlain(m["id"], 40)
	text := strings.TrimSpace(jsonScalarToString(m["text"]))
	cw := wave3CommPlain(m["cw"], 200)
	createdAt := wave3CommNormalizeDate(wave3CommPlain(m["createdAt"], 64))
	userMap, _ := m["user"].(map[string]any)
	if noteID == "" || userMap == nil {
		return nil, false
	}
	username := wave3CommPlain(userMap["username"], 80)
	displayName := wave3CommFirstNonEmpty(wave3CommPlain(userMap["name"], 100), username)
	host := wave3CommPlain(userMap["host"], 120)
	if host == "" && origURL != "" {
		if u, err := url.Parse(origURL); err == nil {
			host = u.Hostname()
		}
	}
	if host == "" {
		host = params["host"]
	}
	handle := "@" + username
	if host != "" {
		handle += "@" + host
	}
	title := fmt.Sprintf("%s (%s)", displayName, handle)

	bullets := []string{
		"- **Platform**: Misskey",
		"- **Author**: " + escapeDeclMarkdownBrackets(handle),
	}
	if createdAt != "" {
		bullets = append(bullets, "- **Created**: "+createdAt)
	}
	if vis := wave3CommPlain(m["visibility"], 32); vis != "" {
		bullets = append(bullets, "- **Visibility**: "+vis)
	}
	if cw != "" {
		bullets = append(bullets, "- **Content Warning**: "+escapeDeclMarkdownBrackets(cw))
	}
	if rc := wave3CommPlain(m["reactionCount"], 20); rc != "" {
		bullets = append(bullets, "- **Reactions**: "+rc)
	}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}

	var sections []string
	if text != "" {
		sections = append(sections, text)
	} else if renote, ok := m["renote"].(map[string]any); ok {
		if rText := strings.TrimSpace(jsonScalarToString(renote["text"])); rText != "" {
			sections = append(sections, "## Renote\n\n"+rText)
		}
	}
	if len(sections) == 0 && cw == "" {
		return nil, false
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        handle,
		PublishedTime: createdAt,
		Markdown:      md,
		Records:       []map[string]any{{"noteId": noteID, "author": handle, "createdAt": createdAt}},
	}, true
}

func wave3CommExtractFediversePackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3CommLowerProbe(rawHTML, 180_000)
	// Reject Misskey empty CSR shell
	if strings.Contains(lowerProbe, `content="misskey"`) && !strings.Contains(lowerProbe, "entry--single") {
		return nil
	}
	if !wave3CommContainsAny(lowerProbe,
		"page-entry-single", "entry--single", "entry__meta", "magazine-inline", "comments-tree", "entry-comment",
	) {
		return nil
	}

	title, siteName := wave3CommExtractBestHeadingAndSite(rawHTML)
	if title == "" {
		title = "Mbin / Kbin Thread"
	}
	desc := wave3CommExtractMeta(rawHTML, "description")

	var records []map[string]any
	var comments []string
	for _, blk := range wave3CommExtractBalancedDivsByClass(rawHTML, "entry-comment", 20) {
		txt := wave3CommCleanText(blk)
		if len(txt) >= 8 && len(txt) <= 600 && len(records) < wave3CommMaxRecords {
			records = append(records, map[string]any{"kind": "comment", "text": txt})
			comments = append(comments, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}
	_, paras, _ := wave3CommExtractDOMSnippets(rawHTML, 12)
	if len(paras) == 0 && len(comments) == 0 && desc == "" {
		return nil
	}

	bullets := []string{"- **Platform**: Mbin / Kbin"}
	if siteName != "" {
		bullets = append(bullets, "- **Instance**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Entry\n\n"+strings.Join(paras, "\n\n"))
	}
	if len(comments) > 0 {
		sections = append(sections, "## Comments\n\n"+strings.Join(comments, "\n"))
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Records:     records,
	}
}
