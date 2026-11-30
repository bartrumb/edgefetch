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
	wave3SocialMaxHTMLBytes    = 2 * 1024 * 1024
	wave3SocialStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3SocialMaxJSONBytes    = 4 * 1024 * 1024
	wave3SocialMaxRecords      = 25
	wave3SocialMaxNostrEvents  = 20
)

var (
	wave3SocialRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|forbidden|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|checking\s+your\s+browser|blocked|event\s+not\s+found|note\s+not\s+found|post\s+not\s+found|profile\s+not\s+found|user\s+not\s+found|content\s+isn'?t\s+available)(?:\b|$)`)
	wave3SocialRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3SocialRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3SocialRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|log\s*in|sign\s*in|sign\s*up|threads|threads\s*[•|\-]\s*log\s*in|tumblr|farcaster|product\s*hunt|substack|patreon|njump)$`)
	wave3SocialRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3SocialRxTitleTag      = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3SocialRxMetaTag       = newLazyRegexp(`(?is)<meta\b[^>]*>`)
	wave3SocialRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3SocialRxISODuration   = newLazyRegexp(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)
	wave3SocialRxTumblrSuffix  = newLazyRegexp(`(?i)\s*\|\s*Tumblr\s*$`)
	wave3SocialRxPHSuffix      = newLazyRegexp(`(?i)\s*[-|]\s*Product Hunt\s*$`)
	wave3SocialRxPatreonSuffix = newLazyRegexp(`(?i)\s*\|\s*Patreon\s*$`)
	wave3SocialRxJSLink        = newLazyRegexp(`(?i)(?:javascript|vbscript|data|file|blob):`)
)

// registerBuiltinHTMLModesWave3SocialCreator registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3SocialCreator() {
	registerWave3SocialCreatorHTMLModes()
}

// RegisterWave3SocialCreatorHTMLModes registers all Category T Open Social & Creator HTML modes lazily.
func RegisterWave3SocialCreatorHTMLModes() {
	registerWave3SocialCreatorHTMLModes()
}

func registerWave3SocialCreatorHTMLModes() {
	for _, mode := range []string{
		"threads_html",
		"tumblr_html",
		"farcaster_html",
		"nostr_njump_html",
		"product_hunt_html",
		"substack_notes_html",
		"patreon_public_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3SocialCreatorRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3SocialCreatorHTMLMode reports whether mode is one of the 7 Category T HTML modes (#394-#400).
func IsWave3SocialCreatorHTMLMode(mode string) bool {
	switch mode {
	case "threads_html",
		"tumblr_html",
		"farcaster_html",
		"nostr_njump_html",
		"product_hunt_html",
		"substack_notes_html",
		"patreon_public_html":
		return true
	default:
		return false
	}
}

// IsWave3SocialCreatorJSONMode reports whether mode is one of the 7 Category T JSON modes (#393-#399).
func IsWave3SocialCreatorJSONMode(mode string) bool {
	switch mode {
	case "youtube_data_api_json",
		"threads_api_json",
		"tumblr_api_json",
		"farcaster_hub_json",
		"nostr_relay_json",
		"product_hunt_json",
		"beehiiv_api_json":
		return true
	default:
		return false
	}
}

func wave3SocialDefaultExtractorID(mode string) string {
	switch mode {
	case "youtube_data_api_json":
		return "youtube-data-api"
	case "threads_api_json", "threads_html":
		return "threads-api"
	case "tumblr_api_json", "tumblr_html":
		return "tumblr"
	case "farcaster_hub_json", "farcaster_html":
		return "farcaster-hub"
	case "nostr_relay_json", "nostr_njump_html":
		return "nostr-relays"
	case "product_hunt_json", "product_hunt_html":
		return "product-hunt"
	case "beehiiv_api_json", "substack_notes_html":
		return "substack-notes-beehiiv"
	case "patreon_public_html":
		return "patreon-public"
	default:
		return ""
	}
}

// Wave3SocialCreatorRunHTML executes a Category T HTML extractor and returns DeclarativePostFetchResult.
func Wave3SocialCreatorRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3SocialCreatorHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3SocialStdHTMLMaxBytes
	if mode == "tumblr_html" || mode == "substack_notes_html" || mode == "patreon_public_html" {
		maxHTML = wave3SocialMaxHTMLBytes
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

	if !wave3SocialMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3SocialHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3SocialDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "threads_html":
		res = wave3SocialExtractThreadsHTML(rawHTML, baseURL, extractorID)
	case "tumblr_html":
		res = wave3SocialExtractTumblrHTML(rawHTML, baseURL, extractorID)
	case "farcaster_html":
		res = wave3SocialExtractFarcasterHTML(rawHTML, baseURL, extractorID)
	case "nostr_njump_html":
		res = wave3SocialExtractNjumpHTML(rawHTML, baseURL, extractorID)
	case "product_hunt_html":
		res = wave3SocialExtractProductHuntHTML(rawHTML, baseURL, extractorID)
	case "substack_notes_html":
		res = wave3SocialExtractSubstackNotesHTML(rawHTML, baseURL, extractorID)
	case "patreon_public_html":
		res = wave3SocialExtractPatreonHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3SocialFinalizePostFetch(res)
}

// RunWave3SocialCreatorHTMLMode executes a Category T HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3SocialCreatorHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3SocialCreatorRunHTML(mode, rawHTML, baseURL, wave3SocialDefaultExtractorID(mode))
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

// FormatWave3SocialCreatorJSONDoc formats a Category T JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3SocialCreatorJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SocialCreatorJSONMode(mode) || len(raw) == 0 || len(raw) > wave3SocialMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	obj, isObj := parsed.(map[string]any)
	if !isObj || wave3SocialIsGenericJSONError(obj) {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "youtube_data_api_json":
		doc, handled = wave3SocialFormatYouTubeJSON(obj, origURL)
	case "threads_api_json":
		doc, handled = wave3SocialFormatThreadsJSON(obj, origURL)
	case "tumblr_api_json":
		doc, handled = wave3SocialFormatTumblrJSON(obj, origURL)
	case "farcaster_hub_json":
		doc, handled = wave3SocialFormatFarcasterJSON(obj, origURL)
	case "nostr_relay_json":
		doc, handled = wave3SocialFormatNostrJSON(obj, origURL)
	case "product_hunt_json":
		doc, handled = wave3SocialFormatProductHuntJSON(obj, origURL)
	case "beehiiv_api_json":
		doc, handled = wave3SocialFormatBeehiivJSON(obj, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3SocialFinalizeDoc(doc), true
}

// FormatWave3SocialCreatorJSONMode formats a Category T JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SocialCreatorJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SocialCreatorJSONDoc(mode, raw, params, origURL)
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

func wave3SocialMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "threads_html":
		return strings.Contains(urlLower, "threads.net") ||
			strings.Contains(urlLower, "threads.com") ||
			strings.Contains(probeLower, "threads") ||
			strings.Contains(probeLower, "og:title")
	case "tumblr_html":
		return strings.Contains(urlLower, "tumblr.com") ||
			strings.Contains(probeLower, "___initial_state___") ||
			strings.Contains(probeLower, "tumblr")
	case "farcaster_html":
		return strings.Contains(urlLower, "farcaster.xyz") ||
			strings.Contains(probeLower, "farcaster") ||
			strings.Contains(probeLower, "og:title")
	case "nostr_njump_html":
		return strings.Contains(urlLower, "njump.me") ||
			strings.Contains(probeLower, "njump") ||
			strings.Contains(probeLower, `itemprop="articlebody"`) ||
			strings.Contains(probeLower, `itemprop='articlebody'`) ||
			strings.Contains(probeLower, "nostr")
	case "product_hunt_html":
		return strings.Contains(urlLower, "producthunt.com") ||
			strings.Contains(probeLower, "producthunt") ||
			strings.Contains(probeLower, "product hunt") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
	case "substack_notes_html":
		return strings.Contains(urlLower, "substack.com") ||
			strings.Contains(probeLower, "preloads-json") ||
			strings.Contains(probeLower, "window._preloads") ||
			strings.Contains(probeLower, "substackcdn.com") ||
			strings.Contains(probeLower, "substack")
	case "patreon_public_html":
		return strings.Contains(urlLower, "patreon.com") ||
			strings.Contains(probeLower, "structured-data") ||
			strings.Contains(probeLower, "patreonusercontent.com") ||
			strings.Contains(probeLower, "patreon") ||
			strings.Contains(probeLower, "__next_f")
	default:
		return false
	}
}

func wave3SocialIsNegativeURL(urlLower string) bool {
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
		strings.Contains(pathOnly, "/login/") ||
		strings.HasSuffix(pathOnly, "/signin") ||
		strings.HasSuffix(pathOnly, "/signup") ||
		strings.Contains(pathOnly, "/__challenge/")
}

func wave3SocialIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3SocialRxNotFoundTitle.MatchString(t) ||
		wave3SocialRxMaintTitle.MatchString(t) ||
		wave3SocialRxErrorTitle.MatchString(t)
}

func wave3SocialIsGenericTitle(title string) bool {
	return wave3SocialRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3SocialContainsASCIIFold(haystack, needleLower string) bool {
	n := len(needleLower)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		matched := true
		for j := 0; j < n; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 32
			}
			if hc != needleLower[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func wave3SocialExtractTitleBounded(rawHTML string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3SocialContainsASCIIFold(head, "<title") {
		return ""
	}
	if m := wave3SocialRxTitleTag.FindStringSubmatch(head); len(m) >= 2 {
		return wave3SocialCleanText(m[1])
	}
	return ""
}

func wave3SocialExtractMetaBounded(rawHTML, targetKey string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3SocialContainsASCIIFold(head, "<meta") || !wave3SocialContainsASCIIFold(head, strings.ToLower(targetKey)) {
		return ""
	}
	for _, tag := range wave3SocialRxMetaTag.FindAllString(head, 90) {
		attrs := parseHTMLTagAttrsGo(tag)
		k := strings.ToLower(wave3SocialFirstNonEmpty(attrs["property"], attrs["name"]))
		if strings.EqualFold(k, targetKey) {
			if c := strings.TrimSpace(attrs["content"]); c != "" {
				return stdhtml.UnescapeString(c)
			}
		}
	}
	return ""
}

func wave3SocialHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3SocialIsNegativeURL(urlLower) {
		return true
	}
	// Hard WAF / PoW / maintenance / login-wall markers
	for _, marker := range []string{
		"/__challenge/challenge.js",
		"hashcash_config",
		"cf-mitigated",
		"cf-browser-verification",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"checking your browser",
		"sorry, you have been blocked",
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
		"site maintenance",
		"sorry, this content isn't available",
		"log in to patreon",
		"log in to threads",
		`id="login_form"`,
		`name="login_form"`,
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := wave3SocialExtractTitleBounded(rawHTML)
	if wave3SocialIsNegativeTitle(title) {
		return true
	}

	hasRichPayload := wave3SocialContainsASCIIFold(rawHTML, "application/ld+json") ||
		wave3SocialContainsASCIIFold(rawHTML, "___initial_state___") ||
		wave3SocialContainsASCIIFold(rawHTML, "preloads-json") ||
		wave3SocialContainsASCIIFold(rawHTML, "window._preloads") ||
		wave3SocialContainsASCIIFold(rawHTML, "__next_data__") ||
		wave3SocialContainsASCIIFold(rawHTML, "__next_f") ||
		wave3SocialContainsASCIIFold(rawHTML, `itemprop="articlebody"`) ||
		wave3SocialContainsASCIIFold(rawHTML, `itemprop='articlebody'`)

	// Turnstile / challenge-platform is fatal unless a real SSR payload is present without challenge title
	if !hasRichPayload && (strings.Contains(probeLower, "cf-turnstile") ||
		strings.Contains(probeLower, "challenges.cloudflare.com") ||
		strings.Contains(probeLower, "id=\"challenge-platform\"") ||
		strings.Contains(probeLower, "id='challenge-platform'")) {
		return true
	}

	// Empty SPA / CSR shells
	if len(rawHTML) < 32*1024 && !hasRichPayload {
		ogTitle := wave3SocialExtractMetaBounded(rawHTML, "og:title")
		ogDesc := wave3SocialExtractMetaBounded(rawHTML, "og:description")
		isSpaShell := strings.Contains(probeLower, `<div id="root"></div>`) ||
			strings.Contains(probeLower, `<div id='root'></div>`) ||
			strings.Contains(probeLower, `<div id="app"></div>`) ||
			strings.Contains(probeLower, `<div id='app'></div>`) ||
			strings.Contains(probeLower, `<div id="__next"></div>`) ||
			strings.Contains(probeLower, `<div id="entry"></div>`) ||
			strings.Contains(probeLower, `<div id="mount_0_0"></div>`) ||
			strings.Contains(probeLower, `<div id="splash-screen"></div>`) ||
			strings.Contains(probeLower, `<div id="renderpagecontentwrapper"></div>`) ||
			strings.Contains(probeLower, `<app-root></app-root>`)
		if isSpaShell && ogDesc == "" && (ogTitle == "" || wave3SocialIsGenericTitle(ogTitle)) {
			return true
		}
		if (wave3SocialIsGenericTitle(title) || title == "") && ogDesc == "" && ogTitle == "" &&
			!strings.Contains(probeLower, "<article") {
			plainBody := wave3SocialCleanText(rawHTML)
			if len(plainBody) < 80 {
				return true
			}
		}
	}
	return false
}

func wave3SocialIsGenericJSONError(obj map[string]any) bool {
	if len(obj) == 0 {
		return true
	}
	// YouTube / Threads / GraphQL errors
	if errVal, ok := obj["error"]; ok && errVal != nil {
		if _, hasItems := obj["items"]; !hasItems {
			if _, hasData := obj["data"]; !hasData {
				return true
			}
		}
	}
	if errs, ok := obj["errors"].([]any); ok && len(errs) > 0 {
		if dataVal, hasData := obj["data"]; !hasData || dataVal == nil {
			return true
		}
	}
	// Tumblr meta.status >= 400
	if meta, ok := obj["meta"].(map[string]any); ok {
		if st, okNum := wave3SocialToInt(meta["status"]); okNum && st >= 400 {
			return true
		}
	}
	// Neynar / Beehiiv / generic status >= 400 or errCode
	if ec := strings.TrimSpace(jsonScalarToString(obj["errCode"])); ec != "" {
		return true
	}
	if st, okNum := wave3SocialToInt(obj["status"]); okNum && st >= 400 {
		return true
	}
	if code, okNum := wave3SocialToInt(obj["code"]); okNum && code >= 400 {
		if _, hasData := obj["data"]; !hasData {
			return true
		}
	}
	if msg := strings.TrimSpace(jsonScalarToString(obj["message"])); msg != "" {
		if len(obj) <= 3 {
			if _, hasName := obj["name"]; !hasName {
				if _, hasData := obj["data"]; !hasData {
					return true
				}
			}
		}
	}
	return false
}

func wave3SocialCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	s = stripInvisibleAndNUL(s)
	return strings.TrimSpace(wave3SocialRxSpace.ReplaceAllString(s, " "))
}

func wave3SocialPlain(v any, maxLen int) string {
	s := jsonScalarToString(v)
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return SanitizeSchemaPlainField(s, maxLen)
}

func wave3SocialSanitizeUntrustedContent(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	s := stripInvisibleAndNUL(raw)
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	s = wave3SocialRxJSLink.ReplaceAllString(s, "blocked:")
	s = SanitizeScrapedMarkdown(s)
	s = strings.TrimSpace(s)
	if maxRunes > 0 {
		s = sliceRunesMax(s, maxRunes)
	}
	return s
}

func wave3SocialFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3SocialToInt(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, true
		}
		if f, err := x.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		t := strings.TrimSpace(x)
		if t != "" {
			if i, err := strconv.ParseInt(t, 10, 64); err == nil {
				return i, true
			}
		}
	}
	return 0, false
}

func wave3SocialFormatEpochUTC(sec int64) string {
	if sec <= 0 || sec > 4102444800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func wave3SocialFormatISODuration(raw string) string {
	s := strings.TrimSpace(raw)
	m := wave3SocialRxISODuration.FindStringSubmatch(s)
	if len(m) == 0 {
		return s
	}
	days, _ := strconv.Atoi(m[1])
	hrs, _ := strconv.Atoi(m[2])
	mins, _ := strconv.Atoi(m[3])
	secs, _ := strconv.Atoi(m[4])
	hrs += days * 24
	if hrs > 0 {
		return fmt.Sprintf("%d:%02d:%02d (%s)", hrs, mins, secs, s)
	}
	return fmt.Sprintf("%d:%02d (%s)", mins, secs, s)
}

func wave3SocialAddLink(links *[]string, seen map[string]bool, raw, baseURL string) {
	u := SanitizeSchemaHTTPSURL(raw, baseURL)
	if u == "" || seen[u] {
		return
	}
	seen[u] = true
	*links = append(*links, u)
}

func wave3SocialTableCell(s string, maxRunes int) string {
	c := wave3SocialSanitizeUntrustedContent(s, maxRunes)
	c = escapeDeclMarkdownBrackets(c)
	c = strings.ReplaceAll(c, "\r", " ")
	c = strings.ReplaceAll(c, "\n", " ")
	c = strings.ReplaceAll(c, "|", "\\|")
	return strings.TrimSpace(wave3SocialRxSpace.ReplaceAllString(c, " "))
}

func wave3SocialFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3SocialMaxRecords {
		doc.Records = doc.Records[:wave3SocialMaxRecords]
		tr := true
		doc.Truncated = &tr
	}
	if len(doc.Records) > 0 && doc.Returned == nil {
		ret := len(doc.Records)
		doc.Returned = &ret
	}
	san, ok := sanitizeDeclarativeFormattedDocGo(doc)
	if !ok {
		return nil
	}
	return san
}

func wave3SocialFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	if len(res.Records) > wave3SocialMaxRecords {
		res.Records = res.Records[:wave3SocialMaxRecords]
		tr := true
		res.Truncated = &tr
	}
	if len(res.Records) > 0 && res.Returned == nil {
		ret := len(res.Records)
		res.Returned = &ret
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func wave3SocialExtractBalancedJSON(src string, startIdx int) (string, int, bool) {
	if startIdx < 0 || startIdx >= len(src) {
		return "", -1, false
	}
	open := src[startIdx]
	var closeCh byte
	if open == '{' {
		closeCh = '}'
	} else if open == '[' {
		closeCh = ']'
	} else {
		return "", -1, false
	}
	depth := 0
	inStr := false
	escaped := false
	for i := startIdx; i < len(src); i++ {
		c := src[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			continue
		}
		if c == open {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return src[startIdx : i+1], i + 1, true
			}
		}
	}
	return "", -1, false
}

func wave3SocialExtractScriptByID(rawHTML, targetID string) string {
	if !wave3SocialContainsASCIIFold(rawHTML, targetID) {
		return ""
	}
	found := ""
	replaceHTMLTagBlocksLinearFullDocGo(rawHTML, "script", func(_, attrStr, inner string) string {
		if found == "" && strings.EqualFold(parseTagAttrsFullDocGo(attrStr)["id"], targetID) {
			found = inner
		}
		return ""
	}, maxHTMLScanCharsFullDocGo)
	return strings.TrimSpace(found)
}

// ── #393 YouTube Data API v3 (`youtube_data_api_json`) ───────────────────────────────────────────

func wave3SocialFormatYouTubeJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	items, _ := obj["items"].([]any)
	if len(items) == 0 {
		return nil, false
	}
	kind := wave3SocialPlain(obj["kind"], 80)
	nextToken := wave3SocialPlain(obj["nextPageToken"], 120)

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	type ytParsed struct {
		id           string
		itemType     string
		title        string
		channelTitle string
		channelID    string
		publishedAt  string
		description  string
		duration     string
		views        string
		likes        string
		comments     string
		subs         string
		videos       string
		itemCount    string
		customURL    string
		canonicalURL string
		tags         []string
	}
	var parsedItems []ytParsed

	for _, rawIt := range items {
		if len(parsedItems) >= wave3SocialMaxRecords {
			break
		}
		it, ok := rawIt.(map[string]any)
		if !ok {
			continue
		}
		snippet, _ := it["snippet"].(map[string]any)
		stats, _ := it["statistics"].(map[string]any)
		cd, _ := it["contentDetails"].(map[string]any)

		itemKind := wave3SocialPlain(it["kind"], 64)
		var itemID, itemType, canonURL string
		switch idVal := it["id"].(type) {
		case string:
			itemID = SanitizeSchemaPlainField(idVal, 80)
		case map[string]any:
			srKind := wave3SocialPlain(idVal["kind"], 64)
			if vid := wave3SocialPlain(idVal["videoId"], 40); vid != "" {
				itemID = vid
				itemType = "video"
				canonURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(vid)
			} else if cid := wave3SocialPlain(idVal["channelId"], 40); cid != "" {
				itemID = cid
				itemType = "channel"
				canonURL = "https://www.youtube.com/channel/" + url.PathEscape(cid)
			} else if pid := wave3SocialPlain(idVal["playlistId"], 64); pid != "" {
				itemID = pid
				itemType = "playlist"
				canonURL = "https://www.youtube.com/playlist?list=" + url.QueryEscape(pid)
			} else {
				itemType = srKind
			}
		}
		if itemType == "" {
			switch {
			case strings.Contains(itemKind, "channel") || strings.Contains(kind, "channel"):
				itemType = "channel"
				if itemID != "" {
					canonURL = "https://www.youtube.com/channel/" + url.PathEscape(itemID)
				}
			case strings.Contains(itemKind, "playlist") || strings.Contains(kind, "playlist"):
				itemType = "playlist"
				if itemID != "" {
					canonURL = "https://www.youtube.com/playlist?list=" + url.QueryEscape(itemID)
				}
			default:
				itemType = "video"
				if itemID != "" {
					canonURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(itemID)
				}
			}
		}

		title := wave3SocialPlain(snippet["title"], 240)
		if title == "" && itemID == "" {
			continue
		}
		chTitle := wave3SocialPlain(snippet["channelTitle"], 120)
		chID := wave3SocialPlain(snippet["channelId"], 64)
		pub := wave3SocialPlain(snippet["publishedAt"], 48)
		desc := wave3SocialPlain(snippet["description"], 2000)
		dur := ""
		if cd != nil {
			if rawDur := wave3SocialPlain(cd["duration"], 32); rawDur != "" {
				dur = rawDur
			}
		}
		views := wave3SocialPlain(stats["viewCount"], 32)
		likes := wave3SocialPlain(stats["likeCount"], 32)
		comments := wave3SocialPlain(stats["commentCount"], 32)
		subs := wave3SocialPlain(stats["subscriberCount"], 32)
		vidCount := wave3SocialPlain(stats["videoCount"], 32)
		itemCount := wave3SocialPlain(cd["itemCount"], 32)
		customURL := wave3SocialPlain(snippet["customUrl"], 80)

		var tags []string
		if rawTags, ok := snippet["tags"].([]any); ok {
			for _, t := range rawTags {
				if len(tags) >= 12 {
					break
				}
				if ts := wave3SocialPlain(t, 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}

		p := ytParsed{
			id:           itemID,
			itemType:     itemType,
			title:        wave3SocialFirstNonEmpty(title, itemID),
			channelTitle: chTitle,
			channelID:    chID,
			publishedAt:  pub,
			description:  desc,
			duration:     dur,
			views:        views,
			likes:        likes,
			comments:     comments,
			subs:         subs,
			videos:       vidCount,
			itemCount:    itemCount,
			customURL:    customURL,
			canonicalURL: canonURL,
			tags:         tags,
		}
		parsedItems = append(parsedItems, p)

		rec := map[string]any{"type": itemType, "title": p.title}
		if itemID != "" {
			rec["id"] = itemID
		}
		if chTitle != "" {
			rec["channelTitle"] = chTitle
		}
		if chID != "" {
			rec["channelId"] = chID
		}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if dur != "" {
			rec["duration"] = dur
		}
		if views != "" {
			rec["viewCount"] = views
		}
		if likes != "" {
			rec["likeCount"] = likes
		}
		if subs != "" {
			rec["subscriberCount"] = subs
		}
		if canonURL != "" {
			rec["url"] = canonURL
			wave3SocialAddLink(&links, seenLinks, canonURL, origURL)
		}
		recs = append(recs, rec)

		metric := "-"
		if views != "" {
			metric = views + " views"
		} else if subs != "" {
			metric = subs + " subscribers"
		} else if itemCount != "" {
			metric = itemCount + " items"
		}
		rows = append(rows, []string{
			wave3SocialTableCell(p.title, 100),
			escapeDeclMarkdownBrackets(itemType),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(chTitle, 60), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pub), "-"),
			escapeDeclMarkdownBrackets(metric),
		})
	}

	if len(parsedItems) == 0 {
		return nil, false
	}

	var totalPtr *int
	if pageInfo, ok := obj["pageInfo"].(map[string]any); ok {
		if tr, okNum := wave3SocialToInt(pageInfo["totalResults"]); okNum && tr >= 0 {
			tv := int(tr)
			totalPtr = &tv
		}
	}

	if len(parsedItems) == 1 {
		p := parsedItems[0]
		var bullets []string
		if p.id != "" {
			bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(p.id))
		}
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(p.itemType))
		if p.channelTitle != "" {
			bullets = append(bullets, "- **Channel**: "+escapeDeclMarkdownBrackets(p.channelTitle))
		}
		if p.customURL != "" {
			bullets = append(bullets, "- **Handle**: "+escapeDeclMarkdownBrackets(p.customURL))
		}
		if p.publishedAt != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(p.publishedAt))
		}
		if p.duration != "" {
			bullets = append(bullets, "- **Duration**: "+escapeDeclMarkdownBrackets(wave3SocialFormatISODuration(p.duration)))
		}
		if p.views != "" {
			bullets = append(bullets, "- **Views**: "+escapeDeclMarkdownBrackets(p.views))
		}
		if p.likes != "" {
			bullets = append(bullets, "- **Likes**: "+escapeDeclMarkdownBrackets(p.likes))
		}
		if p.comments != "" {
			bullets = append(bullets, "- **Comments**: "+escapeDeclMarkdownBrackets(p.comments))
		}
		if p.subs != "" {
			bullets = append(bullets, "- **Subscribers**: "+escapeDeclMarkdownBrackets(p.subs))
		}
		if p.videos != "" {
			bullets = append(bullets, "- **Videos**: "+escapeDeclMarkdownBrackets(p.videos))
		}
		if p.itemCount != "" {
			bullets = append(bullets, "- **Items**: "+escapeDeclMarkdownBrackets(p.itemCount))
		}
		if len(p.tags) > 0 {
			bullets = append(bullets, "- **Tags**: "+escapeDeclMarkdownBrackets(strings.Join(p.tags, ", ")))
		}
		if p.canonicalURL != "" {
			bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(p.canonicalURL))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(p.title), strings.Join(bullets, "\n")}
		if p.description != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(p.description))
		}
		return &DeclarativeFormattedDoc{
			Title:         p.title,
			Description:   sliceRunesMax(p.description, 260),
			Author:        p.channelTitle,
			PublishedTime: p.publishedAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
			NextCursor:    nextToken,
		}, true
	}

	title := "YouTube Data API Results"
	if strings.Contains(kind, "search") {
		title = "YouTube Search Results"
	} else if strings.Contains(kind, "channel") {
		title = "YouTube Channels"
	} else if strings.Contains(kind, "playlist") {
		title = "YouTube Playlists"
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Type", "Channel", "Published", "Stats"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		Total:      totalPtr,
		NextCursor: nextToken,
	}, true
}

// ── #394 Threads API & HTML (`threads_api_json` / `threads_html`) ────────────────────────────────

func wave3SocialFormatThreadsJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// List endpoint (/v1.0/me/threads, /replies, /conversation, /keyword_search)
	if dataArr, ok := obj["data"].([]any); ok {
		if len(dataArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)

		for _, rawItem := range dataArr {
			if len(recs) >= wave3SocialMaxRecords {
				break
			}
			it, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			id := wave3SocialPlain(it["id"], 64)
			user := wave3SocialPlain(it["username"], 80)
			text := wave3SocialSanitizeUntrustedContent(jsonScalarToString(it["text"]), 600)
			mType := wave3SocialPlain(it["media_type"], 40)
			ts := wave3SocialPlain(it["timestamp"], 48)
			perm := SanitizeSchemaHTTPSURL(jsonScalarToString(it["permalink"]), origURL)
			if id == "" && text == "" && user == "" {
				continue
			}
			rec := map[string]any{}
			if id != "" {
				rec["id"] = id
			}
			if user != "" {
				rec["username"] = user
			}
			if text != "" {
				rec["text"] = text
			}
			if mType != "" {
				rec["mediaType"] = mType
			}
			if ts != "" {
				rec["timestamp"] = ts
			}
			if perm != "" {
				rec["url"] = perm
				wave3SocialAddLink(&links, seenLinks, perm, origURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(user), escapeDeclMarkdownBrackets(id), "-"),
				wave3SocialFirstNonEmpty(wave3SocialTableCell(text, 160), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(mType), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		nextCur := ""
		if paging, ok := obj["paging"].(map[string]any); ok {
			if cursors, ok := paging["cursors"].(map[string]any); ok {
				nextCur = wave3SocialPlain(cursors["after"], 160)
			}
		}
		title := "Threads Posts"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Author", "Text", "Media Type", "Timestamp"}, rows)
		return &DeclarativeFormattedDoc{
			Title:      title,
			Markdown:   md,
			Links:      links,
			Records:    recs,
			NextCursor: nextCur,
		}, true
	}

	// Single profile or thread object
	id := wave3SocialPlain(obj["id"], 64)
	username := wave3SocialPlain(obj["username"], 80)
	name := wave3SocialPlain(obj["name"], 120)
	bio := wave3SocialSanitizeUntrustedContent(jsonScalarToString(obj["threads_biography"]), 1000)
	text := wave3SocialSanitizeUntrustedContent(jsonScalarToString(obj["text"]), 2000)
	mType := wave3SocialPlain(obj["media_type"], 40)
	ts := wave3SocialPlain(obj["timestamp"], 48)
	perm := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["permalink"]), origURL)
	shortcode := wave3SocialPlain(obj["shortcode"], 48)

	if id == "" && username == "" && text == "" && bio == "" {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	if perm != "" {
		wave3SocialAddLink(&links, seenLinks, perm, origURL)
	}
	if mediaURL := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["media_url"]), origURL); mediaURL != "" {
		wave3SocialAddLink(&links, seenLinks, mediaURL, origURL)
	}

	var title string
	if text != "" {
		if username != "" {
			title = "@" + username + " on Threads"
		} else {
			title = sliceRunesMax(text, 90)
		}
	} else {
		title = wave3SocialFirstNonEmpty(name, "@"+username, "Threads Profile "+id)
	}

	var bullets []string
	rec := map[string]any{}
	if id != "" {
		bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(id))
		rec["id"] = id
	}
	if username != "" {
		bullets = append(bullets, "- **Username**: @"+escapeDeclMarkdownBrackets(username))
		rec["username"] = username
	}
	if name != "" {
		bullets = append(bullets, "- **Name**: "+escapeDeclMarkdownBrackets(name))
		rec["name"] = name
	}
	if mType != "" {
		bullets = append(bullets, "- **Media Type**: "+escapeDeclMarkdownBrackets(mType))
		rec["mediaType"] = mType
	}
	if shortcode != "" {
		bullets = append(bullets, "- **Shortcode**: "+escapeDeclMarkdownBrackets(shortcode))
		rec["shortcode"] = shortcode
	}
	if ts != "" {
		bullets = append(bullets, "- **Timestamp**: "+escapeDeclMarkdownBrackets(ts))
		rec["timestamp"] = ts
	}
	if perm != "" {
		bullets = append(bullets, "- **Permalink**: "+escapeDeclMarkdownBrackets(perm))
		rec["url"] = perm
	}
	if bio != "" {
		rec["biography"] = bio
	}
	if text != "" {
		rec["text"] = text
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if text != "" {
		blocks = append(blocks, "## Post\n\n"+escapeDeclPlainTextPreservingNewlines(text))
	}
	if bio != "" {
		blocks = append(blocks, "## Biography\n\n"+escapeDeclPlainTextPreservingNewlines(bio))
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave3SocialFirstNonEmpty(text, bio), 260),
		Author:        wave3SocialFirstNonEmpty(name, username),
		PublishedTime: ts,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func wave3SocialExtractThreadsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	metaDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "description"), 1000)
	titleTag := wave3SocialExtractTitleBounded(rawHTML)

	title := wave3SocialFirstNonEmpty(ogTitle, titleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}

	var ldAuthor, ldBody, ldDate string
	for _, ld := range ldObjs {
		if tp := wave3SocialPlain(ld["@type"], 40); tp == "SocialMediaPosting" || tp == "DiscussionForumPosting" || tp == "ProfilePage" || tp == "Person" {
			ldBody = wave3SocialFirstNonEmpty(ldBody, wave3SocialPlain(ld["articleBody"], 2000), wave3SocialPlain(ld["text"], 2000), wave3SocialPlain(ld["description"], 1600))
			ldDate = wave3SocialFirstNonEmpty(ldDate, wave3SocialPlain(ld["datePublished"], 48))
			if aMap, ok := ld["author"].(map[string]any); ok {
				ldAuthor = wave3SocialFirstNonEmpty(ldAuthor, wave3SocialPlain(aMap["name"], 120), wave3SocialPlain(aMap["alternateName"], 80))
			}
			if me, ok := ld["mainEntity"].(map[string]any); ok {
				ldAuthor = wave3SocialFirstNonEmpty(ldAuthor, wave3SocialPlain(me["name"], 120), wave3SocialPlain(me["alternateName"], 80))
				ldBody = wave3SocialFirstNonEmpty(ldBody, wave3SocialPlain(me["description"], 1600))
			}
			if title == "" {
				title = wave3SocialPlain(ld["headline"], 240)
			}
		}
	}

	body := wave3SocialFirstNonEmpty(ldBody, ogDesc, metaDesc)
	if title == "" || body == "" {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := wave3SocialExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		wave3SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}

	rec := map[string]any{"title": title, "content": body}
	if ldAuthor != "" {
		rec["author"] = ldAuthor
	}
	if ldDate != "" {
		rec["publishedTime"] = ldDate
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if ldAuthor != "" || ldDate != "" {
		var bullets []string
		if ldAuthor != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(ldAuthor))
		}
		if ldDate != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(ldDate))
		}
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(body))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(body, 260),
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

// ── #395 Tumblr API & HTML (`tumblr_api_json` / `tumblr_html`) ───────────────────────────────────

func wave3SocialFormatTumblrJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	resp, ok := obj["response"].(map[string]any)
	if !ok || len(resp) == 0 {
		return nil, false
	}

	blog, _ := resp["blog"].(map[string]any)
	blogTitle := wave3SocialPlain(blog["title"], 200)
	blogName := wave3SocialPlain(blog["name"], 80)
	blogDesc := wave3SocialPlain(blog["description"], 1000)
	blogURL := SanitizeSchemaHTTPSURL(jsonScalarToString(blog["url"]), origURL)
	totalPosts, hasTotal := wave3SocialToInt(wave3SocialFirstNonEmpty(jsonScalarToString(resp["total_posts"]), jsonScalarToString(blog["posts"])))

	posts, _ := resp["posts"].([]any)
	if len(posts) == 0 && blogTitle == "" && blogName == "" {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	if blogURL != "" {
		wave3SocialAddLink(&links, seenLinks, blogURL, origURL)
	}

	var recs []map[string]any
	var rows [][]string
	var singlePostMD, singleTitle, singleDate string

	for idx, rawPost := range posts {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		p, ok := rawPost.(map[string]any)
		if !ok {
			continue
		}
		pid := wave3SocialFirstNonEmpty(wave3SocialPlain(p["id_string"], 48), wave3SocialPlain(p["id"], 48))
		pType := wave3SocialPlain(p["type"], 32)
		pBlog := wave3SocialFirstNonEmpty(wave3SocialPlain(p["blog_name"], 80), blogName)
		pDate := wave3SocialPlain(p["date"], 48)
		if pDate == "" {
			if ts, okTs := wave3SocialToInt(p["timestamp"]); okTs {
				pDate = wave3SocialFormatEpochUTC(ts)
			}
		}
		pURL := SanitizeSchemaHTTPSURL(jsonScalarToString(p["post_url"]), origURL)
		if pURL != "" {
			wave3SocialAddLink(&links, seenLinks, pURL, origURL)
		}
		pTitle := wave3SocialFirstNonEmpty(
			wave3SocialPlain(p["title"], 200),
			wave3SocialPlain(p["summary"], 200),
		)
		pBody := wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(
			jsonScalarToString(p["body"]),
			jsonScalarToString(p["caption"]),
			jsonScalarToString(p["text"]),
			wave3SocialExtractTumblrNPFText(p),
			jsonScalarToString(p["summary"]),
		), 2000)
		noteCount := wave3SocialPlain(p["note_count"], 24)

		var tags []string
		if rawTags, ok := p["tags"].([]any); ok {
			for _, t := range rawTags {
				if len(tags) >= 8 {
					break
				}
				if ts := wave3SocialPlain(t, 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}

		if pTitle == "" && pBody != "" {
			pTitle = sliceRunesMax(pBody, 90)
		}
		if pTitle == "" && pid == "" {
			continue
		}

		rec := map[string]any{"title": wave3SocialFirstNonEmpty(pTitle, "Tumblr Post "+pid)}
		if pid != "" {
			rec["id"] = pid
		}
		if pBlog != "" {
			rec["blog"] = pBlog
		}
		if pType != "" {
			rec["type"] = pType
		}
		if pDate != "" {
			rec["date"] = pDate
		}
		if noteCount != "" {
			rec["noteCount"] = noteCount
		}
		if pURL != "" {
			rec["url"] = pURL
		}
		if len(tags) > 0 {
			rec["tags"] = tags
		}
		recs = append(recs, rec)

		rows = append(rows, []string{
			wave3SocialTableCell(wave3SocialFirstNonEmpty(pTitle, pid), 90),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pType), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pDate), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(noteCount), "-"),
		})
		if idx == 0 {
			singleTitle = wave3SocialFirstNonEmpty(pTitle, blogTitle, pBlog)
			singleDate = pDate
			singlePostMD = pBody
		}
	}

	if len(recs) == 0 && blogTitle == "" {
		return nil, false
	}

	var totalPtr *int
	if hasTotal && totalPosts >= 0 {
		tv := int(totalPosts)
		totalPtr = &tv
	}

	if len(recs) == 1 && singlePostMD != "" {
		var bullets []string
		if blogTitle != "" || blogName != "" {
			bullets = append(bullets, "- **Blog**: "+escapeDeclMarkdownBrackets(wave3SocialFirstNonEmpty(blogTitle, blogName)))
		}
		if singleDate != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(singleDate))
		}
		if nc, _ := recs[0]["noteCount"].(string); nc != "" {
			bullets = append(bullets, "- **Notes**: "+escapeDeclMarkdownBrackets(nc))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(singleTitle)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(singlePostMD))
		return &DeclarativeFormattedDoc{
			Title:         singleTitle,
			Description:   sliceRunesMax(singlePostMD, 260),
			Author:        wave3SocialFirstNonEmpty(blogTitle, blogName),
			PublishedTime: singleDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
		}, true
	}

	title := wave3SocialFirstNonEmpty(blogTitle, blogName, "Tumblr Blog")
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var metaBullets []string
	if blogName != "" {
		metaBullets = append(metaBullets, "- **Blog Name**: "+escapeDeclMarkdownBrackets(blogName))
	}
	if blogURL != "" {
		metaBullets = append(metaBullets, "- **URL**: "+escapeDeclMarkdownBrackets(blogURL))
	}
	if blogDesc != "" {
		metaBullets = append(metaBullets, "- **Description**: "+escapeDeclMarkdownBrackets(blogDesc))
	}
	if len(metaBullets) > 0 {
		blocks = append(blocks, strings.Join(metaBullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Posts\n\n"+formatDeclarativeGFMTable([]string{"Post", "Type", "Date", "Notes"}, rows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(blogDesc, 260),
		Author:      wave3SocialFirstNonEmpty(blogTitle, blogName),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       totalPtr,
	}, true
}

func wave3SocialExtractTumblrNPFText(post map[string]any) string {
	var parts []string
	if content, ok := post["content"].([]any); ok {
		for _, rawBlock := range content {
			if b, ok := rawBlock.(map[string]any); ok {
				if txt := wave3SocialPlain(b["text"], 800); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
	}
	if trail, ok := post["trail"].([]any); ok && len(parts) == 0 {
		for _, rawTr := range trail {
			if tr, ok := rawTr.(map[string]any); ok {
				if txt := wave3SocialPlain(tr["content_raw"], 800); txt != "" {
					parts = append(parts, txt)
				} else if txt := wave3SocialPlain(tr["content"], 800); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func wave3SocialExtractTumblrHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var stateObj map[string]any
	if idx := strings.Index(rawHTML, "___INITIAL_STATE___"); idx >= 0 {
		if eqIdx := strings.IndexByte(rawHTML[idx:], '='); eqIdx >= 0 {
			braceRel := strings.IndexByte(rawHTML[idx+eqIdx:], '{')
			if braceRel >= 0 {
				if jsonStr, _, ok := wave3SocialExtractBalancedJSON(rawHTML, idx+eqIdx+braceRel); ok {
					if parsed, okDec := decodeJSONWithNumbers([]byte(jsonStr)); okDec {
						stateObj, _ = parsed.(map[string]any)
					}
				}
			}
		}
	}

	ogTitle := wave3SocialRxTumblrSuffix.ReplaceAllString(SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	rawTitleTag := wave3SocialRxTumblrSuffix.ReplaceAllString(wave3SocialExtractTitleBounded(rawHTML), "")

	var blogTitle, blogName, blogDesc string
	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	if ogURL := wave3SocialExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		wave3SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}

	if stateObj != nil {
		// Look into PeeprRoute or Blog or queries
		if peepr, ok := stateObj["PeeprRoute"].(map[string]any); ok {
			if b, ok := peepr["blog"].(map[string]any); ok {
				blogTitle = wave3SocialFirstNonEmpty(blogTitle, wave3SocialPlain(b["title"], 200))
				blogName = wave3SocialFirstNonEmpty(blogName, wave3SocialPlain(b["name"], 80))
				blogDesc = wave3SocialFirstNonEmpty(blogDesc, wave3SocialPlain(b["description"], 1000))
			}
			if post, ok := peepr["post"].(map[string]any); ok {
				pid := wave3SocialFirstNonEmpty(wave3SocialPlain(post["idString"], 48), wave3SocialPlain(post["id"], 48))
				pTitle := wave3SocialFirstNonEmpty(wave3SocialPlain(post["title"], 200), wave3SocialPlain(post["summary"], 200), ogTitle)
				pBody := wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(
					wave3SocialExtractTumblrNPFText(post),
					jsonScalarToString(post["body"]),
					ogDesc,
				), 2000)
				pDate := wave3SocialPlain(post["date"], 48)
				if pDate == "" {
					if ts, okTs := wave3SocialToInt(post["timestamp"]); okTs {
						pDate = wave3SocialFormatEpochUTC(ts)
					}
				}
				if pTitle != "" || pBody != "" {
					rec := map[string]any{"title": wave3SocialFirstNonEmpty(pTitle, "Tumblr Post")}
					if pid != "" {
						rec["id"] = pid
					}
					if pDate != "" {
						rec["date"] = pDate
					}
					if pBody != "" {
						rec["summary"] = sliceRunesMax(pBody, 300)
					}
					recs = append(recs, rec)
					rows = append(rows, []string{wave3SocialTableCell(wave3SocialFirstNonEmpty(pTitle, pid), 100), wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pDate), "-")})
				}
			}
			if tl, ok := peepr["timeline"].(map[string]any); ok {
				if elems, ok := tl["elements"].([]any); ok {
					for _, rawEl := range elems {
						if len(recs) >= wave3SocialMaxRecords {
							break
						}
						el, ok := rawEl.(map[string]any)
						if !ok {
							continue
						}
						pid := wave3SocialFirstNonEmpty(wave3SocialPlain(el["idString"], 48), wave3SocialPlain(el["id"], 48))
						pSummary := wave3SocialFirstNonEmpty(wave3SocialPlain(el["summary"], 180), wave3SocialPlain(wave3SocialExtractTumblrNPFText(el), 180))
						pDate := wave3SocialPlain(el["date"], 48)
						pURL := SanitizeSchemaHTTPSURL(jsonScalarToString(el["postUrl"]), baseURL)
						if pSummary == "" && pid == "" {
							continue
						}
						rec := map[string]any{"title": wave3SocialFirstNonEmpty(pSummary, "Post "+pid)}
						if pid != "" {
							rec["id"] = pid
						}
						if pDate != "" {
							rec["date"] = pDate
						}
						if pURL != "" {
							rec["url"] = pURL
							wave3SocialAddLink(&links, seenLinks, pURL, baseURL)
						}
						recs = append(recs, rec)
						rows = append(rows, []string{wave3SocialTableCell(wave3SocialFirstNonEmpty(pSummary, pid), 110), wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pDate), "-")})
					}
				}
			}
		}
		if blogMap, ok := stateObj["Blog"].(map[string]any); ok && blogTitle == "" {
			if blogs, ok := blogMap["blogs"].(map[string]any); ok {
				for _, bv := range blogs {
					if bm, ok := bv.(map[string]any); ok {
						blogTitle = wave3SocialFirstNonEmpty(blogTitle, wave3SocialPlain(bm["title"], 200))
						blogName = wave3SocialFirstNonEmpty(blogName, wave3SocialPlain(bm["name"], 80))
						blogDesc = wave3SocialFirstNonEmpty(blogDesc, wave3SocialPlain(bm["description"], 1000))
						break
					}
				}
			}
		}
	}

	title := wave3SocialFirstNonEmpty(blogTitle, ogTitle, rawTitleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}
	desc := wave3SocialFirstNonEmpty(blogDesc, ogDesc)
	if title == "" && len(recs) == 0 {
		return nil
	}
	if title == "" {
		title = "Tumblr"
	}
	if desc == "" && len(recs) == 0 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if blogName != "" {
		blocks = append(blocks, "- **Blog**: "+escapeDeclMarkdownBrackets(blogName))
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Posts\n\n"+formatDeclarativeGFMTable([]string{"Post", "Date"}, rows))
	}
	if len(recs) == 0 && desc != "" {
		recs = append(recs, map[string]any{"title": title, "description": desc})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      wave3SocialFirstNonEmpty(blogName, blogTitle),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #396 Farcaster Hub & HTML (`farcaster_hub_json` / `farcaster_html`) ──────────────────────────

func wave3SocialFormatFarcasterTS(raw any) string {
	v, ok := wave3SocialToInt(raw)
	if !ok || v <= 0 {
		return ""
	}
	// Hubble timestamps use Farcaster epoch (seconds since 2021-01-01T00:00:00Z = 1609459200).
	// Fnames / Unix timestamps are already >= 1500000000.
	if v < 1_000_000_000 {
		v += 1609459200
	}
	return wave3SocialFormatEpochUTC(v)
}

func wave3SocialFormatFarcasterJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. fnames.farcaster.xyz/transfers
	if transfers, ok := obj["transfers"].([]any); ok {
		if len(transfers) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, rawTr := range transfers {
			if len(recs) >= wave3SocialMaxRecords {
				break
			}
			tr, ok := rawTr.(map[string]any)
			if !ok {
				continue
			}
			uname := wave3SocialPlain(tr["username"], 80)
			owner := wave3SocialPlain(tr["owner"], 64)
			toFid := wave3SocialPlain(tr["to"], 32)
			ts := wave3SocialFormatFarcasterTS(tr["timestamp"])
			id := wave3SocialPlain(tr["id"], 32)
			if uname == "" && toFid == "" {
				continue
			}
			rec := map[string]any{"username": uname}
			if id != "" {
				rec["id"] = id
			}
			if toFid != "" {
				rec["fid"] = toFid
			}
			if owner != "" {
				rec["owner"] = owner
			}
			if ts != "" {
				rec["timestamp"] = ts
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(uname), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(toFid), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(owner), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "Farcaster Name Transfers"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Username", "FID", "Owner", "Timestamp"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
		}, true
	}

	// 2. Hubble messages[] or single Message object (data + hash)
	var messages []any
	if arr, ok := obj["messages"].([]any); ok {
		messages = arr
	} else if _, hasData := obj["data"].(map[string]any); hasData {
		messages = []any{obj}
	}
	if len(messages) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, rawMsg := range messages {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		data, _ := msg["data"].(map[string]any)
		if data == nil {
			continue
		}
		hash := wave3SocialPlain(msg["hash"], 80)
		fid := wave3SocialPlain(data["fid"], 32)
		msgType := wave3SocialPlain(data["type"], 64)
		ts := wave3SocialFormatFarcasterTS(data["timestamp"])

		var text, fieldType string
		if castBody, ok := data["castAddBody"].(map[string]any); ok {
			text = wave3SocialSanitizeUntrustedContent(jsonScalarToString(castBody["text"]), 600)
			fieldType = "cast"
			if embeds, ok := castBody["embeds"].([]any); ok {
				for _, e := range embeds {
					if em, ok := e.(map[string]any); ok {
						if eu := SanitizeSchemaHTTPSURL(jsonScalarToString(em["url"]), origURL); eu != "" {
							wave3SocialAddLink(&links, seenLinks, eu, origURL)
						}
					}
				}
			}
		} else if udBody, ok := data["userDataBody"].(map[string]any); ok {
			fieldType = wave3SocialPlain(udBody["type"], 64)
			text = wave3SocialSanitizeUntrustedContent(jsonScalarToString(udBody["value"]), 600)
		}
		if text == "" && hash == "" {
			continue
		}
		rec := map[string]any{"fid": fid}
		if hash != "" {
			rec["hash"] = hash
		}
		if msgType != "" {
			rec["type"] = msgType
		}
		if fieldType != "" {
			rec["kind"] = fieldType
		}
		if text != "" {
			rec["value"] = text
		}
		if ts != "" {
			rec["timestamp"] = ts
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(fid), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(fieldType), escapeDeclMarkdownBrackets(msgType), "-"),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(text, 160), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	nextCur := wave3SocialPlain(obj["nextPageToken"], 160)
	title := "Farcaster Hub Messages"
	if len(recs) == 1 {
		if fid, _ := recs[0]["fid"].(string); fid != "" {
			title = "Farcaster FID " + fid
		}
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"FID", "Kind", "Content", "Timestamp"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		NextCursor: nextCur,
	}, true
}

func wave3SocialExtractFarcasterHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ogTitle := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	twTitle := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "twitter:title"), 240)
	twDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "twitter:description"), 1600)
	titleTag := wave3SocialExtractTitleBounded(rawHTML)

	title := wave3SocialFirstNonEmpty(ogTitle, twTitle, titleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}
	body := wave3SocialFirstNonEmpty(ogDesc, twDesc)
	if body == "" {
		doc := ParseHTMLDoc(rawHTML, wave3SocialStdHTMLMaxBytes)
		if doc != nil {
			body = SanitizeSchemaPlainField(wave3SocialCleanText(doc.Text("main, article")), 1200)
		}
	}
	if title == "" || body == "" {
		return nil
	}
	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := wave3SocialExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		wave3SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}
	rec := map[string]any{"title": title, "content": body}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + escapeDeclPlainTextPreservingNewlines(body)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(body, 260),
		Markdown:    md,
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #397 Nostr Relays (NIP-11 + NIP-01 Envelope) & njump.me (`nostr_relay_json` / `nostr_njump_html`) ──

// NostrNIP01Plan holds the Go-validated read-only NIP-01 REQ/CLOSE frames and relay endpoints for a Nostr URL.
type NostrNIP01Plan struct {
	Enabled    bool   `json:"enabled"`
	OK         bool   `json:"ok"`
	Reason     string `json:"reason,omitempty"`
	NIP11URL   string `json:"nip11Url,omitempty"`
	WSSURL     string `json:"wssUrl,omitempty"`
	SubID      string `json:"subId,omitempty"`
	ReqFrame   string `json:"reqFrame,omitempty"`
	CloseFrame string `json:"closeFrame,omitempty"`
	MaxEvents  int    `json:"maxEvents,omitempty"`
}

func isHex64LowerGo(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isDigitsOnlyGo(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// PrepareNostrNIP01 parses and validates a Nostr relay URL for bounded read-only NIP-01 WebSocket REQ querying.
func PrepareNostrNIP01(rawURL, selfHost, subID string, maxEvents int) NostrNIP01Plan {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return NostrNIP01Plan{OK: false, Reason: "invalid_url"}
	}
	q := u.Query()
	nip01Val := strings.ToLower(strings.TrimSpace(q.Get("nip01")))
	_, hasKinds := q["kinds"]
	_, hasAuthors := q["authors"]
	_, hasIDs := q["ids"]
	enabled := nip01Val == "1" || nip01Val == "true" || hasKinds || hasAuthors || hasIDs

	if strings.ToLower(u.Scheme) != "https" {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_requires_https"}
	}
	if port := u.Port(); port != "" && port != "443" {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_port_443_only"}
	}
	if u.User != nil {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_credentials_forbidden"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !isSafePublicHostnameWithSelfSchemaGo(host, selfHost) {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "ssrf_blocked"}
	}
	clampMax := maxEvents
	if clampMax < 1 {
		clampMax = 20
	} else if clampMax > 20 {
		clampMax = 20
	}
	var kinds []int
	if rawKinds := q.Get("kinds"); rawKinds != "" {
		seenK := make(map[int]bool)
		for _, part := range strings.Split(rawKinds, ",") {
			trimmed := strings.TrimSpace(part)
			if !isDigitsOnlyGo(trimmed, 5) {
				continue
			}
			n, pErr := strconv.Atoi(trimmed)
			if pErr == nil && n >= 0 && n <= 65535 && !seenK[n] {
				seenK[n] = true
				kinds = append(kinds, n)
				if len(kinds) >= 10 {
					break
				}
			}
		}
	}
	var authors []string
	if rawAuthors := q.Get("authors"); rawAuthors != "" {
		seenA := make(map[string]bool)
		for _, part := range strings.Split(rawAuthors, ",") {
			trimmed := strings.ToLower(strings.TrimSpace(part))
			if isHex64LowerGo(trimmed) && !seenA[trimmed] {
				seenA[trimmed] = true
				authors = append(authors, trimmed)
				if len(authors) >= 10 {
					break
				}
			}
		}
	}
	var ids []string
	if rawIDs := q.Get("ids"); rawIDs != "" {
		seenI := make(map[string]bool)
		for _, part := range strings.Split(rawIDs, ",") {
			trimmed := strings.ToLower(strings.TrimSpace(part))
			if isHex64LowerGo(trimmed) && !seenI[trimmed] {
				seenI[trimmed] = true
				ids = append(ids, trimmed)
				if len(ids) >= 20 {
					break
				}
			}
		}
	}
	limit := 20
	if rawLimit := strings.TrimSpace(q.Get("limit")); isDigitsOnlyGo(rawLimit, 4) {
		if parsed, lErr := strconv.Atoi(rawLimit); lErr == nil && parsed >= 1 && parsed < limit {
			limit = parsed
		}
	}
	if clampMax < limit {
		limit = clampMax
	}
	if len(kinds) == 0 && len(authors) == 0 && len(ids) == 0 {
		kinds = []int{1}
	}
	filter := map[string]any{"limit": limit}
	if len(kinds) > 0 {
		filter["kinds"] = kinds
	}
	if len(authors) > 0 {
		filter["authors"] = authors
	}
	if len(ids) > 0 {
		filter["ids"] = ids
	}
	cleanSub := strings.TrimSpace(subID)
	if cleanSub == "" {
		cleanSub = "ef-nostr"
	}
	reqBytes, _ := json.Marshal([]any{"REQ", cleanSub, filter})
	closeBytes, _ := json.Marshal([]any{"CLOSE", cleanSub})
	return NostrNIP01Plan{
		Enabled:    enabled,
		OK:         true,
		NIP11URL:   "https://" + host + "/",
		WSSURL:     "wss://" + host + "/",
		SubID:      cleanSub,
		ReqFrame:   string(reqBytes),
		CloseFrame: string(closeBytes),
		MaxEvents:  clampMax,
	}
}

// ParseNostrNIP01Frames extracts validated NIP-01 EVENT objects matching subID from raw WebSocket frames.
func ParseNostrNIP01Frames(subID string, frames []string, maxEvents int) []any {
	capEv := maxEvents
	if capEv <= 0 || capEv > wave3SocialMaxNostrEvents {
		capEv = wave3SocialMaxNostrEvents
	}
	events := make([]any, 0, len(frames))
	for _, raw := range frames {
		if len(events) >= capEv {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed[0] != '[' {
			continue
		}
		var arr []any
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil || len(arr) < 3 {
			continue
		}
		kind, _ := arr[0].(string)
		frameSub, _ := arr[1].(string)
		if kind != "EVENT" || (subID != "" && frameSub != subID) {
			continue
		}
		if evObj, ok := arr[2].(map[string]any); ok && evObj != nil {
			events = append(events, evObj)
		}
	}
	return events
}

// FormatNostrNIP01Frames parses optional NIP-11 relay metadata + raw NIP-01 WebSocket frames into a sanitized DeclarativeFormattedDoc.
func FormatNostrNIP01Frames(origURL, relayURL, subID, nip11Raw string, frames []string, maxEvents int) (*DeclarativeFormattedDoc, bool) {
	var nip11Obj map[string]any
	if trimmed := strings.TrimSpace(nip11Raw); trimmed != "" && trimmed[0] == '{' {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && parsed != nil {
			nip11Obj = parsed
		}
	}
	events := ParseNostrNIP01Frames(subID, frames, maxEvents)
	env := map[string]any{
		"relay":  relayURL,
		"events": events,
	}
	if nip11Obj != nil {
		env["nip11"] = nip11Obj
	}
	doc, ok := wave3SocialFormatNostrJSON(env, origURL)
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func wave3SocialIsNIP11Object(m map[string]any) bool {
	if m == nil {
		return false
	}
	for _, k := range []string{"name", "description", "pubkey", "supported_nips", "software", "version", "limitation"} {
		if v, ok := m[k]; ok && v != nil {
			return true
		}
	}
	return false
}

func wave3SocialFormatNostrJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// Support BOTH plain NIP-11 relay metadata JSON AND Hub TS NIP-01 envelopes {relay, nip11, events[]}
	var nip11 map[string]any
	if sub, ok := obj["nip11"].(map[string]any); ok {
		nip11 = sub
	} else if wave3SocialIsNIP11Object(obj) {
		nip11 = obj
	}
	rawEvents, _ := obj["events"].([]any)
	relayRaw := wave3SocialPlain(obj["relay"], 200)

	if nip11 == nil && len(rawEvents) == 0 {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)

	relayName := wave3SocialPlain(nip11["name"], 160)
	relayDesc := wave3SocialSanitizeUntrustedContent(jsonScalarToString(nip11["description"]), 800)
	relayPubkey := wave3SocialPlain(nip11["pubkey"], 80)
	relayContact := wave3SocialPlain(nip11["contact"], 160)
	relaySoftware := wave3SocialPlain(nip11["software"], 160)
	relayVersion := wave3SocialPlain(nip11["version"], 48)
	if relaySoftware != "" && strings.HasPrefix(relaySoftware, "https://") {
		wave3SocialAddLink(&links, seenLinks, relaySoftware, origURL)
	}

	var nipsList []string
	if rawNips, ok := nip11["supported_nips"].([]any); ok {
		for _, n := range rawNips {
			if len(nipsList) >= 40 {
				break
			}
			if s := wave3SocialPlain(n, 16); s != "" {
				nipsList = append(nipsList, s)
			}
		}
	}

	var limSummary []string
	if lim, ok := nip11["limitation"].(map[string]any); ok {
		if mml := wave3SocialPlain(lim["max_message_length"], 24); mml != "" {
			limSummary = append(limSummary, "max_message_length="+mml)
		}
		if ms := wave3SocialPlain(lim["max_subscriptions"], 24); ms != "" {
			limSummary = append(limSummary, "max_subscriptions="+ms)
		}
		if ar, ok := lim["auth_required"].(bool); ok {
			limSummary = append(limSummary, fmt.Sprintf("auth_required=%t", ar))
		}
		if pr, ok := lim["payment_required"].(bool); ok {
			limSummary = append(limSummary, fmt.Sprintf("payment_required=%t", pr))
		}
	}

	var hostLabel string
	if u, err := url.Parse(origURL); err == nil && u.Hostname() != "" {
		hostLabel = u.Hostname()
	}
	title := wave3SocialFirstNonEmpty(relayName, relayRaw, hostLabel, "Nostr Relay")

	var bullets []string
	if relayRaw != "" {
		bullets = append(bullets, "- **Relay**: "+escapeDeclMarkdownBrackets(relayRaw))
	}
	if relaySoftware != "" {
		sw := relaySoftware
		if relayVersion != "" {
			sw += " (" + relayVersion + ")"
		}
		bullets = append(bullets, "- **Software**: "+escapeDeclMarkdownBrackets(sw))
	}
	if len(nipsList) > 0 {
		bullets = append(bullets, "- **Supported NIPs**: "+escapeDeclMarkdownBrackets(strings.Join(nipsList, ", ")))
	}
	if relayPubkey != "" {
		bullets = append(bullets, "- **Pubkey**: "+escapeDeclMarkdownBrackets(relayPubkey))
	}
	if relayContact != "" {
		bullets = append(bullets, "- **Contact**: "+escapeDeclMarkdownBrackets(relayContact))
	}
	if len(limSummary) > 0 {
		bullets = append(bullets, "- **Limitations**: "+escapeDeclMarkdownBrackets(strings.Join(limSummary, ", ")))
	}

	var recs []map[string]any
	var eventRows [][]string

	if len(rawEvents) > 0 {
		for _, rawEv := range rawEvents {
			if len(recs) >= wave3SocialMaxNostrEvents {
				break
			}
			ev, ok := rawEv.(map[string]any)
			if !ok {
				continue
			}
			evID := wave3SocialPlain(ev["id"], 64)
			pubkey := wave3SocialPlain(ev["pubkey"], 64)
			kindStr := wave3SocialPlain(ev["kind"], 16)
			createdAt := ""
			if ca, okCa := wave3SocialToInt(ev["created_at"]); okCa {
				createdAt = wave3SocialFormatEpochUTC(ca)
			}
			content := wave3SocialSanitizeUntrustedContent(jsonScalarToString(ev["content"]), 600)
			if evID == "" && pubkey == "" && content == "" {
				continue
			}
			// Extract safe HTTPS URLs from NIP-01 tags (e.g. ["r", "https://..."])
			if tags, ok := ev["tags"].([]any); ok {
				for _, rawTag := range tags {
					if arr, ok := rawTag.([]any); ok && len(arr) >= 2 {
						tagKey := wave3SocialPlain(arr[0], 16)
						if tagKey == "r" || tagKey == "url" {
							if u := SanitizeSchemaHTTPSURL(jsonScalarToString(arr[1]), origURL); u != "" {
								wave3SocialAddLink(&links, seenLinks, u, origURL)
							}
						}
					}
				}
			}
			rec := map[string]any{}
			if evID != "" {
				rec["id"] = evID
			}
			if pubkey != "" {
				rec["pubkey"] = pubkey
			}
			if kindStr != "" {
				rec["kind"] = kindStr
			}
			if createdAt != "" {
				rec["createdAt"] = createdAt
			}
			if content != "" {
				rec["content"] = content
			}
			recs = append(recs, rec)

			shortPub := pubkey
			if len(shortPub) > 12 {
				shortPub = shortPub[:12] + "..."
			}
			eventRows = append(eventRows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(kindStr), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(shortPub), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(createdAt), "-"),
				wave3SocialFirstNonEmpty(wave3SocialTableCell(content, 160), "-"),
			})
		}
	}

	if len(recs) == 0 && nip11 != nil {
		rec := map[string]any{"name": title}
		if relaySoftware != "" {
			rec["software"] = relaySoftware
		}
		if relayVersion != "" {
			rec["version"] = relayVersion
		}
		if relayPubkey != "" {
			rec["pubkey"] = relayPubkey
		}
		if len(nipsList) > 0 {
			rec["supportedNips"] = nipsList
		}
		recs = append(recs, rec)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if relayDesc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(relayDesc))
	}
	if len(eventRows) > 0 {
		blocks = append(blocks, "## Recent Nostr Events\n\n"+formatDeclarativeGFMTable([]string{"Kind", "Pubkey", "Created At", "Content"}, eventRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(relayDesc, 260),
		Author:      relayPubkey,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}, true
}

func wave3SocialExtractNjumpHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SocialStdHTMLMaxBytes)
	ogTitle := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialExtractTitleBounded(rawHTML)

	var articleBody, author, pubTime string
	if doc != nil {
		articleBody = wave3SocialSanitizeUntrustedContent(doc.Text("article[itemprop='articleBody'], [itemprop='articleBody'], article, main"), 2400)
		author = SanitizeSchemaPlainField(wave3SocialCleanText(doc.Text("[rel='author'], [itemprop='author'], .author")), 120)
		if tNode := doc.First("time[datetime]"); tNode != nil {
			if dt, okDT := tNode.Attr("datetime"); okDT {
				pubTime = SanitizeSchemaPlainField(dt, 48)
			}
		}
	}

	title := wave3SocialFirstNonEmpty(ogTitle, titleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}
	body := wave3SocialFirstNonEmpty(articleBody, ogDesc)
	if title == "" || body == "" {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := wave3SocialExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		wave3SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}
	rec := map[string]any{"title": title, "content": sliceRunesMax(body, 600)}
	if author != "" {
		rec["author"] = author
	}
	if pubTime != "" {
		rec["publishedTime"] = pubTime
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubTime != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pubTime))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(body))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(body, 260),
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

// ── #398 Product Hunt GraphQL & HTML (`product_hunt_json` / `product_hunt_html`) ─────────────────

func wave3SocialFormatProductHuntJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	data, ok := obj["data"].(map[string]any)
	if !ok || len(data) == 0 {
		return nil, false
	}

	var nodes []map[string]any
	if post, ok := data["post"].(map[string]any); ok {
		nodes = append(nodes, post)
	} else if posts, ok := data["posts"].(map[string]any); ok {
		if edges, ok := posts["edges"].([]any); ok {
			for _, re := range edges {
				if em, ok := re.(map[string]any); ok {
					if node, ok := em["node"].(map[string]any); ok {
						nodes = append(nodes, node)
					}
				}
			}
		} else if nl, ok := posts["nodes"].([]any); ok {
			for _, rn := range nl {
				if nm, ok := rn.(map[string]any); ok {
					nodes = append(nodes, nm)
				}
			}
		}
	}
	if len(nodes) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, n := range nodes {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		id := wave3SocialPlain(n["id"], 48)
		name := wave3SocialPlain(n["name"], 200)
		tagline := wave3SocialPlain(n["tagline"], 280)
		desc := wave3SocialPlain(n["description"], 1800)
		votes := wave3SocialPlain(n["votesCount"], 24)
		comments := wave3SocialPlain(n["commentsCount"], 24)
		createdAt := wave3SocialPlain(n["createdAt"], 48)
		phURL := SanitizeSchemaHTTPSURL(jsonScalarToString(n["url"]), origURL)
		siteURL := SanitizeSchemaHTTPSURL(jsonScalarToString(n["website"]), origURL)
		if name == "" {
			continue
		}
		if phURL != "" {
			wave3SocialAddLink(&links, seenLinks, phURL, origURL)
		}
		if siteURL != "" {
			wave3SocialAddLink(&links, seenLinks, siteURL, origURL)
		}

		var topics []string
		if topMap, ok := n["topics"].(map[string]any); ok {
			if edges, ok := topMap["edges"].([]any); ok {
				for _, te := range edges {
					if tem, ok := te.(map[string]any); ok {
						if tn, ok := tem["node"].(map[string]any); ok {
							if nm := wave3SocialPlain(tn["name"], 60); nm != "" {
								topics = append(topics, nm)
							}
						}
					}
				}
			}
		}
		var makers []string
		if rawMakers, ok := n["makers"].([]any); ok {
			for _, rm := range rawMakers {
				if mm, ok := rm.(map[string]any); ok {
					if mn := wave3SocialFirstNonEmpty(wave3SocialPlain(mm["name"], 80), wave3SocialPlain(mm["username"], 80)); mn != "" {
						makers = append(makers, mn)
					}
				}
			}
		}

		rec := map[string]any{"name": name}
		if id != "" {
			rec["id"] = id
		}
		if tagline != "" {
			rec["tagline"] = tagline
		}
		if desc != "" {
			rec["description"] = sliceRunesMax(desc, 400)
		}
		if votes != "" {
			rec["votesCount"] = votes
		}
		if comments != "" {
			rec["commentsCount"] = comments
		}
		if createdAt != "" {
			rec["createdAt"] = createdAt
		}
		if phURL != "" {
			rec["url"] = phURL
		}
		if siteURL != "" {
			rec["website"] = siteURL
		}
		if len(topics) > 0 {
			rec["topics"] = topics
		}
		if len(makers) > 0 {
			rec["makers"] = makers
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialTableCell(name, 80),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(tagline, 120), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(votes), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(topics, ", ")), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		n := nodes[0]
		name := wave3SocialPlain(n["name"], 200)
		tagline := wave3SocialPlain(n["tagline"], 280)
		desc := wave3SocialPlain(n["description"], 1800)
		votes := wave3SocialPlain(n["votesCount"], 24)
		comments := wave3SocialPlain(n["commentsCount"], 24)
		createdAt := wave3SocialPlain(n["createdAt"], 48)

		var bullets []string
		if tagline != "" {
			bullets = append(bullets, "- **Tagline**: "+escapeDeclMarkdownBrackets(tagline))
		}
		if votes != "" {
			bullets = append(bullets, "- **Votes**: "+escapeDeclMarkdownBrackets(votes))
		}
		if comments != "" {
			bullets = append(bullets, "- **Comments**: "+escapeDeclMarkdownBrackets(comments))
		}
		if createdAt != "" {
			bullets = append(bullets, "- **Launched**: "+escapeDeclMarkdownBrackets(createdAt))
		}
		if makers, ok := recs[0]["makers"].([]string); ok && len(makers) > 0 {
			bullets = append(bullets, "- **Makers**: "+escapeDeclMarkdownBrackets(strings.Join(makers, ", ")))
		}
		if topics, ok := recs[0]["topics"].([]string); ok && len(topics) > 0 {
			bullets = append(bullets, "- **Topics**: "+escapeDeclMarkdownBrackets(strings.Join(topics, ", ")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
		}
		return &DeclarativeFormattedDoc{
			Title:         name,
			Description:   sliceRunesMax(wave3SocialFirstNonEmpty(tagline, desc), 260),
			PublishedTime: createdAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
		}, true
	}

	title := "Product Hunt Launches"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Product", "Tagline", "Votes", "Topics"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func wave3SocialExtractProductHuntHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := wave3SocialRxPHSuffix.ReplaceAllString(SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialRxPHSuffix.ReplaceAllString(wave3SocialExtractTitleBounded(rawHTML), "")

	var name, desc, maker, datePub, votes string
	for _, ld := range ldObjs {
		tp := wave3SocialPlain(ld["@type"], 48)
		if tp == "SoftwareApplication" || tp == "Product" || tp == "WebApplication" || tp == "MobileApplication" {
			name = wave3SocialFirstNonEmpty(name, wave3SocialPlain(ld["name"], 200))
			desc = wave3SocialFirstNonEmpty(desc, wave3SocialPlain(ld["description"], 1600))
			datePub = wave3SocialFirstNonEmpty(datePub, wave3SocialPlain(ld["datePublished"], 48))
			if aMap, ok := ld["author"].(map[string]any); ok {
				maker = wave3SocialFirstNonEmpty(maker, wave3SocialPlain(aMap["name"], 120))
			}
			if ar, ok := ld["aggregateRating"].(map[string]any); ok {
				votes = wave3SocialFirstNonEmpty(votes, wave3SocialPlain(ar["ratingCount"], 24), wave3SocialPlain(ar["reviewCount"], 24))
			}
		}
	}

	if (name == "" || desc == "") && wave3SocialContainsASCIIFold(rawHTML, "__NEXT_DATA__") {
		if m := wave3SocialRxNextData.FindStringSubmatch(rawHTML); len(m) >= 2 {
			if parsed, ok := decodeJSONWithNumbers([]byte(m[1])); ok {
				if root, ok := parsed.(map[string]any); ok {
					if props, ok := root["props"].(map[string]any); ok {
						if pp, ok := props["pageProps"].(map[string]any); ok {
							if post, ok := pp["post"].(map[string]any); ok {
								name = wave3SocialFirstNonEmpty(name, wave3SocialPlain(post["name"], 200))
								desc = wave3SocialFirstNonEmpty(desc, wave3SocialPlain(post["tagline"], 280), wave3SocialPlain(post["description"], 1600))
								votes = wave3SocialFirstNonEmpty(votes, wave3SocialPlain(post["votesCount"], 24))
							}
						}
					}
				}
			}
		}
	}

	title := wave3SocialFirstNonEmpty(name, ogTitle, titleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}
	desc = wave3SocialFirstNonEmpty(desc, ogDesc)
	if title == "" || desc == "" {
		return nil
	}

	rec := map[string]any{"name": title, "description": desc}
	var bullets []string
	if maker != "" {
		bullets = append(bullets, "- **Maker**: "+escapeDeclMarkdownBrackets(maker))
		rec["maker"] = maker
	}
	if votes != "" {
		bullets = append(bullets, "- **Votes**: "+escapeDeclMarkdownBrackets(votes))
		rec["votesCount"] = votes
	}
	if datePub != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(datePub))
		rec["publishedTime"] = datePub
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		Author:        maker,
		PublishedTime: datePub,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

// ── #399 Substack Notes & Beehiiv API (`beehiiv_api_json` / `substack_notes_html`) ───────────────

func wave3SocialFormatBeehiivJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	dataVal, exists := obj["data"]
	if !exists || dataVal == nil {
		return nil, false
	}

	var items []map[string]any
	switch dv := dataVal.(type) {
	case []any:
		for _, r := range dv {
			if m, ok := r.(map[string]any); ok {
				items = append(items, m)
			}
		}
	case map[string]any:
		items = append(items, dv)
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, it := range items {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		id := wave3SocialPlain(it["id"], 80)
		title := wave3SocialFirstNonEmpty(wave3SocialPlain(it["title"], 220), wave3SocialPlain(it["name"], 220))
		subtitle := wave3SocialPlain(it["subtitle"], 400)
		status := wave3SocialPlain(it["status"], 40)
		webURL := SanitizeSchemaHTTPSURL(jsonScalarToString(it["web_url"]), origURL)
		if webURL != "" {
			wave3SocialAddLink(&links, seenLinks, webURL, origURL)
		}
		pubDate := ""
		if pd, okPd := wave3SocialToInt(it["publish_date"]); okPd {
			pubDate = wave3SocialFormatEpochUTC(pd)
		} else if cd, okCd := wave3SocialToInt(it["created"]); okCd {
			pubDate = wave3SocialFormatEpochUTC(cd)
		}
		var authors []string
		if rawAuth, ok := it["authors"].([]any); ok {
			for _, a := range rawAuth {
				if as := wave3SocialPlain(a, 80); as != "" {
					authors = append(authors, as)
				}
			}
		}
		if title == "" && id == "" {
			continue
		}
		rec := map[string]any{"title": wave3SocialFirstNonEmpty(title, id)}
		if id != "" {
			rec["id"] = id
		}
		if subtitle != "" {
			rec["subtitle"] = subtitle
		}
		if status != "" {
			rec["status"] = status
		}
		if pubDate != "" {
			rec["publishDate"] = pubDate
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if webURL != "" {
			rec["url"] = webURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialTableCell(wave3SocialFirstNonEmpty(title, id), 100),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(authors, ", ")), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(status), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pubDate), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var totalPtr *int
	if tr, okTr := wave3SocialToInt(obj["total_results"]); okTr && tr >= 0 {
		tv := int(tr)
		totalPtr = &tv
	}

	if len(recs) == 1 {
		it := items[0]
		title := wave3SocialFirstNonEmpty(wave3SocialPlain(it["title"], 220), wave3SocialPlain(it["name"], 220), wave3SocialPlain(it["id"], 80))
		subtitle := wave3SocialPlain(it["subtitle"], 400)
		var contentBody string
		if cMap, ok := it["content"].(map[string]any); ok {
			if freeMap, ok := cMap["free"].(map[string]any); ok {
				contentBody = wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(jsonScalarToString(freeMap["web"]), jsonScalarToString(freeMap["email"])), 3000)
			}
		}
		if contentBody == "" {
			contentBody = subtitle
		}
		var bullets []string
		if id, _ := recs[0]["id"].(string); id != "" {
			bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(id))
		}
		if authors, ok := recs[0]["authors"].([]string); ok && len(authors) > 0 {
			bullets = append(bullets, "- **Authors**: "+escapeDeclMarkdownBrackets(strings.Join(authors, ", ")))
		}
		if pd, _ := recs[0]["publishDate"].(string); pd != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pd))
		}
		if st, _ := recs[0]["status"].(string); st != "" {
			bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(st))
		}
		if u, _ := recs[0]["url"].(string); u != "" {
			bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(u))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if contentBody != "" {
			blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(contentBody))
		}
		authorStr := ""
		if authors, ok := recs[0]["authors"].([]string); ok && len(authors) > 0 {
			authorStr = strings.Join(authors, ", ")
		}
		pubStr, _ := recs[0]["publishDate"].(string)
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   sliceRunesMax(wave3SocialFirstNonEmpty(subtitle, contentBody), 260),
			Author:        authorStr,
			PublishedTime: pubStr,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
		}, true
	}

	title := "Beehiiv Publication Posts"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Authors", "Status", "Published"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    totalPtr,
	}, true
}

func wave3SocialExtractSubstackPreloads(rawHTML string) map[string]any {
	if rawJSON := wave3SocialExtractScriptByID(rawHTML, "preloads-json"); rawJSON != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(rawJSON)); ok {
			if m, okMap := parsed.(map[string]any); okMap {
				return m
			}
		}
	}
	if idx := strings.Index(rawHTML, "window._preloads"); idx >= 0 {
		const prefix = `JSON.parse("`
		if pRel := strings.Index(rawHTML[idx:], prefix); pRel >= 0 {
			startQuote := idx + pRel + len(prefix) - 1
			// Scan JSON-escaped string literal
			escaped := false
			for i := startQuote + 1; i < len(rawHTML) && i-startQuote < 1024*1024; i++ {
				c := rawHTML[i]
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					var inner string
					if err := json.Unmarshal([]byte(rawHTML[startQuote:i+1]), &inner); err == nil {
						if parsed, ok := decodeJSONWithNumbers([]byte(inner)); ok {
							if m, okMap := parsed.(map[string]any); okMap {
								return m
							}
						}
					}
					break
				}
			}
		}
	}
	return nil
}

func wave3SocialExtractSubstackNotesHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	preloads := wave3SocialExtractSubstackPreloads(rawHTML)
	ogTitle := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialExtractTitleBounded(rawHTML)

	var profileName, profileHandle, profileBio, subCount string
	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	var singleBody, singleDate string

	if ogURL := wave3SocialExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
		wave3SocialAddLink(&links, seenLinks, ogURL, baseURL)
	}

	if preloads != nil {
		for _, pk := range []string{"publicProfile", "profile", "user"} {
			if pm, ok := preloads[pk].(map[string]any); ok {
				profileName = wave3SocialFirstNonEmpty(profileName, wave3SocialPlain(pm["name"], 140))
				profileHandle = wave3SocialFirstNonEmpty(profileHandle, wave3SocialPlain(pm["handle"], 80))
				profileBio = wave3SocialFirstNonEmpty(profileBio, wave3SocialPlain(pm["bio"], 1000))
				subCount = wave3SocialFirstNonEmpty(subCount, wave3SocialPlain(pm["subscriberCountString"], 64))
			}
		}

		// Single note comment (`initialComment`, `comment`, `note`)
		var singleComment map[string]any
		for _, ck := range []string{"initialComment", "comment", "note"} {
			if cm, ok := preloads[ck].(map[string]any); ok {
				singleComment = cm
				break
			}
		}
		if singleComment != nil {
			cid := wave3SocialPlain(singleComment["id"], 48)
			cAuthor := wave3SocialFirstNonEmpty(wave3SocialPlain(singleComment["name"], 120), profileName)
			cHandle := wave3SocialFirstNonEmpty(wave3SocialPlain(singleComment["handle"], 80), profileHandle)
			cDate := wave3SocialPlain(singleComment["date"], 48)
			cBody := wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(
				jsonScalarToString(singleComment["body"]),
				jsonScalarToString(singleComment["body_html"]),
			), 2400)
			likes := wave3SocialPlain(singleComment["reaction_count"], 24)
			if likes == "" {
				if rMap, ok := singleComment["reactions"].(map[string]any); ok {
					for _, rv := range rMap {
						likes = wave3SocialPlain(rv, 24)
						break
					}
				}
			}
			restacks := wave3SocialPlain(singleComment["restacks"], 24)
			if cBody != "" {
				singleBody = cBody
				singleDate = cDate
				profileName = wave3SocialFirstNonEmpty(profileName, cAuthor)
				profileHandle = wave3SocialFirstNonEmpty(profileHandle, cHandle)
				rec := map[string]any{"body": sliceRunesMax(cBody, 600)}
				if cid != "" {
					rec["id"] = cid
				}
				if cAuthor != "" {
					rec["author"] = cAuthor
				}
				if cHandle != "" {
					rec["handle"] = cHandle
				}
				if cDate != "" {
					rec["date"] = cDate
				}
				if likes != "" {
					rec["reactions"] = likes
				}
				if restacks != "" {
					rec["restacks"] = restacks
				}
				recs = append(recs, rec)
			}
		}

		// Notes feed array (`notes`, `feedItems`, `items`)
		if len(recs) == 0 {
			var feedList []any
			for _, fk := range []string{"notes", "feedItems", "items"} {
				if arr, ok := preloads[fk].([]any); ok && len(arr) > 0 {
					feedList = arr
					break
				}
			}
			for _, rawItem := range feedList {
				if len(recs) >= wave3SocialMaxRecords {
					break
				}
				im, ok := rawItem.(map[string]any)
				if !ok {
					continue
				}
				cm := im
				if inner, ok := im["comment"].(map[string]any); ok {
					cm = inner
				}
				cid := wave3SocialPlain(cm["id"], 48)
				cAuthor := wave3SocialFirstNonEmpty(wave3SocialPlain(cm["name"], 120), profileName)
				cHandle := wave3SocialFirstNonEmpty(wave3SocialPlain(cm["handle"], 80), profileHandle)
				cDate := wave3SocialPlain(cm["date"], 48)
				cBody := wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(
					jsonScalarToString(cm["body"]),
					jsonScalarToString(cm["body_html"]),
				), 600)
				if cBody == "" {
					continue
				}
				cURL := SanitizeSchemaHTTPSURL(jsonScalarToString(im["url"]), baseURL)
				if cURL != "" {
					wave3SocialAddLink(&links, seenLinks, cURL, baseURL)
				}
				rec := map[string]any{"body": cBody}
				if cid != "" {
					rec["id"] = cid
				}
				if cAuthor != "" {
					rec["author"] = cAuthor
				}
				if cHandle != "" {
					rec["handle"] = cHandle
				}
				if cDate != "" {
					rec["date"] = cDate
				}
				if cURL != "" {
					rec["url"] = cURL
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(cAuthor), escapeDeclMarkdownBrackets(cHandle), "-"),
					wave3SocialTableCell(cBody, 160),
					wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(cDate), "-"),
				})
			}
		}
	}

	title := wave3SocialFirstNonEmpty(profileName, ogTitle, titleTag)
	if title != "" && (wave3SocialIsNegativeTitle(title) || wave3SocialIsGenericTitle(title)) {
		title = ""
	}
	if title == "" && profileHandle != "" {
		title = "@" + profileHandle + " on Substack"
	}
	if title == "" && len(recs) == 0 {
		return nil
	}
	if title == "" {
		title = "Substack Notes"
	}
	if singleBody == "" && len(rows) == 0 && profileBio == "" && ogDesc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if profileHandle != "" {
		bullets = append(bullets, "- **Handle**: @"+escapeDeclMarkdownBrackets(profileHandle))
	}
	if subCount != "" {
		bullets = append(bullets, "- **Subscribers**: "+escapeDeclMarkdownBrackets(subCount))
	}
	if singleDate != "" {
		bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(singleDate))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if profileBio != "" {
		blocks = append(blocks, "## Bio\n\n"+escapeDeclPlainTextPreservingNewlines(profileBio))
	}
	if singleBody != "" {
		blocks = append(blocks, "## Note\n\n"+escapeDeclPlainTextPreservingNewlines(singleBody))
	} else if len(rows) > 0 {
		blocks = append(blocks, "## Notes\n\n"+formatDeclarativeGFMTable([]string{"Author", "Note", "Date"}, rows))
	} else if ogDesc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(ogDesc))
		if len(recs) == 0 {
			recs = append(recs, map[string]any{"title": title, "description": ogDesc})
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(wave3SocialFirstNonEmpty(singleBody, profileBio, ogDesc), 260),
		Author:        wave3SocialFirstNonEmpty(profileName, profileHandle),
		PublishedTime: singleDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
	}
}

// ── #400 Patreon Public Creator & Post Pages (`patreon_public_html`) ─────────────────────────────

func wave3SocialExtractPatreonRSC(rawHTML string) (creatorName, creationName, patronCount, summary string, posts []map[string]string) {
	if !strings.Contains(rawHTML, "__next_f") {
		return
	}
	const needle = `__next_f.push(`
	pos := 0
	scannedChunks := 0
	var combined strings.Builder
	for pos < len(rawHTML) && scannedChunks < 64 {
		rel := strings.Index(rawHTML[pos:], needle)
		if rel < 0 {
			break
		}
		arrStart := pos + rel + len(needle)
		if arrStart >= len(rawHTML) || rawHTML[arrStart] != '[' {
			pos = arrStart + 1
			continue
		}
		arrJSON, nextPos, ok := wave3SocialExtractBalancedJSON(rawHTML, arrStart)
		if !ok {
			pos = arrStart + 1
			continue
		}
		pos = nextPos
		scannedChunks++
		var pair []any
		if err := json.Unmarshal([]byte(arrJSON), &pair); err == nil && len(pair) >= 2 {
			if chunk, okStr := pair[1].(string); okStr && chunk != "" {
				combined.WriteString(chunk)
				combined.WriteByte('\n')
				if combined.Len() > 512*1024 {
					break
				}
			}
		}
	}
	payload := combined.String()
	if payload == "" {
		return
	}

	extractJSONStrField := func(src, key string) string {
		pat := `"` + key + `":"`
		idx := strings.Index(src, pat)
		if idx < 0 {
			return ""
		}
		valStart := idx + len(pat) - 1
		escaped := false
		for i := valStart + 1; i < len(src) && i-valStart < 2048; i++ {
			c := src[i]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				var out string
				if err := json.Unmarshal([]byte(src[valStart:i+1]), &out); err == nil {
					return wave3SocialCleanText(out)
				}
				return ""
			}
		}
		return ""
	}
	extractJSONIntField := func(src, key string) string {
		pat := `"` + key + `":`
		idx := strings.Index(src, pat)
		if idx < 0 {
			return ""
		}
		vStart := idx + len(pat)
		end := vStart
		for end < len(src) && end-vStart < 20 && src[end] >= '0' && src[end] <= '9' {
			end++
		}
		if end > vStart {
			return src[vStart:end]
		}
		return ""
	}

	creatorName = wave3SocialFirstNonEmpty(extractJSONStrField(payload, "vanity"), extractJSONStrField(payload, "name"))
	creationName = extractJSONStrField(payload, "creation_name")
	patronCount = wave3SocialFirstNonEmpty(extractJSONIntField(payload, "patron_count"), extractJSONIntField(payload, "paid_member_count"))
	summary = extractJSONStrField(payload, "summary")

	// Extract up to 10 public posts from RSC `"post_type"` / `"title"` blocks if present
	scan := 0
	for len(posts) < 10 && scan < len(payload) {
		rel := strings.Index(payload[scan:], `"published_at":"`)
		if rel < 0 {
			break
		}
		winStart := scan + rel - 400
		if winStart < scan {
			winStart = scan
		}
		winEnd := scan + rel + 500
		if winEnd > len(payload) {
			winEnd = len(payload)
		}
		window := payload[winStart:winEnd]
		pTitle := extractJSONStrField(window, "title")
		pDate := extractJSONStrField(window, "published_at")
		pURL := extractJSONStrField(window, "url")
		if pTitle != "" {
			posts = append(posts, map[string]string{
				"title": pTitle,
				"date":  pDate,
				"url":   pURL,
			})
		}
		scan = scan + rel + 16
	}
	return
}

func wave3SocialExtractPatreonHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	ogTitle := wave3SocialRxPatreonSuffix.ReplaceAllString(SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(wave3SocialExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialRxPatreonSuffix.ReplaceAllString(wave3SocialExtractTitleBounded(rawHTML), "")

	var creatorName, creatorDesc, creatorURL, memberCount string
	var links []string
	seenLinks := make(map[string]bool)

	for _, ld := range ldObjs {
		tp := wave3SocialPlain(ld["@type"], 48)
		if tp == "ProfilePage" || tp == "Person" || tp == "Organization" || tp == "Article" || tp == "CreativeWork" {
			target := ld
			if me, ok := ld["mainEntity"].(map[string]any); ok {
				target = me
			}
			creatorName = wave3SocialFirstNonEmpty(creatorName, wave3SocialPlain(target["name"], 200), wave3SocialPlain(ld["headline"], 200))
			creatorDesc = wave3SocialFirstNonEmpty(creatorDesc, wave3SocialPlain(target["description"], 1600), wave3SocialPlain(ld["description"], 1600))
			if u := SanitizeSchemaHTTPSURL(jsonScalarToString(target["url"]), baseURL); u != "" {
				creatorURL = u
				wave3SocialAddLink(&links, seenLinks, u, baseURL)
			}
			if stats, ok := target["interactionStatistic"].([]any); ok {
				for _, rs := range stats {
					if sm, ok := rs.(map[string]any); ok {
						if uc := wave3SocialPlain(sm["userInteractionCount"], 32); uc != "" {
							memberCount = uc
							break
						}
					}
				}
			}
		}
	}

	rscName, rscCreation, rscPatrons, rscSummary, rscPosts := wave3SocialExtractPatreonRSC(rawHTML)
	creatorName = wave3SocialFirstNonEmpty(creatorName, rscName, ogTitle, titleTag)
	if creatorName != "" && (wave3SocialIsNegativeTitle(creatorName) || wave3SocialIsGenericTitle(creatorName)) {
		creatorName = ""
	}
	creatorDesc = wave3SocialFirstNonEmpty(creatorDesc, rscSummary, ogDesc)
	memberCount = wave3SocialFirstNonEmpty(memberCount, rscPatrons)

	if creatorName == "" || (creatorDesc == "" && rscCreation == "" && len(rscPosts) == 0) {
		return nil
	}

	var recs []map[string]any
	var postRows [][]string
	for _, p := range rscPosts {
		rec := map[string]any{"title": p["title"]}
		if p["date"] != "" {
			rec["publishedAt"] = p["date"]
		}
		if pu := SanitizeSchemaHTTPSURL(p["url"], baseURL); pu != "" {
			rec["url"] = pu
			wave3SocialAddLink(&links, seenLinks, pu, baseURL)
		}
		recs = append(recs, rec)
		postRows = append(postRows, []string{
			wave3SocialTableCell(p["title"], 120),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(p["date"]), "-"),
		})
	}
	if len(recs) == 0 {
		rec := map[string]any{"creator": creatorName}
		if rscCreation != "" {
			rec["creating"] = rscCreation
		}
		if memberCount != "" {
			rec["members"] = memberCount
		}
		if creatorDesc != "" {
			rec["description"] = sliceRunesMax(creatorDesc, 400)
		}
		if creatorURL != "" {
			rec["url"] = creatorURL
		}
		recs = append(recs, rec)
	}

	var bullets []string
	if rscCreation != "" {
		bullets = append(bullets, "- **Creating**: "+escapeDeclMarkdownBrackets(rscCreation))
	}
	if memberCount != "" {
		bullets = append(bullets, "- **Members / Patrons**: "+escapeDeclMarkdownBrackets(memberCount))
	}
	if creatorURL != "" {
		bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(creatorURL))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(creatorName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if creatorDesc != "" {
		blocks = append(blocks, "## About\n\n"+escapeDeclPlainTextPreservingNewlines(creatorDesc))
	}
	if len(postRows) > 0 {
		blocks = append(blocks, "## Public Posts\n\n"+formatDeclarativeGFMTable([]string{"Post", "Published"}, postRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       creatorName,
		Description: sliceRunesMax(wave3SocialFirstNonEmpty(creatorDesc, rscCreation), 260),
		Author:      creatorName,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}
