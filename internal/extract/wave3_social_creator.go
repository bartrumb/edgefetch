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
	wave3SocialRxPHSuffix      = newLazyRegexp(`(?i)\s*[-|]\s*Product Hunt\s*$`)
	wave3SocialRxPatreonSuffix = newLazyRegexp(`(?i)\s*\|\s*Patreon\s*$`)
	wave3SocialRxJSLink        = newLazyRegexp(`(?i)(?:javascript|vbscript|data|file|blob):`)
)

var wave3SocialTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "blocked", "event not found", "note not found",
		"post not found", "profile not found", "user not found",
		"content isn't available", "content isnt available",
	},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in", "signup", "sign up",
		"threads", "threads \u2022 log in", "threads | log in", "threads - log in",
		"threads \u2022 login", "threads | login", "threads - login",
		"tumblr", "farcaster", "producthunt", "product hunt", "substack", "patreon", "njump",
	},
}

var wave3SocialNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectErrorAspx:     true,
		RejectLoginPaths:    true,
		RejectSigninSignup:  true,
		RejectSignupPath:    true,
		ExtraPathSubstrings: []string{"/__challenge/"},
	},
	Title:                 wave3SocialTitleOpts,
	GateChallengePlatform: true,
	SPAShellMaxBytes:      -1, // handled in CustomCheck with og:title / og:description exemption
	HardBodyMarkers: []string{
		"/__challenge/challenge.js", "hashcash_config", "cf-mitigated",
		"just a moment...", "checking your browser", "sorry, you have been blocked",
		"error from cloudfront", "the request could not be satisfied",
		"the requested url was rejected", "your support id is",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "sorry, this content isn't available",
		"log in to patreon", "log in to threads", `id="login_form"`, `name="login_form"`,
	},
	CustomCheck: func(_, rawHTML, probeLower, _, title string, _ bool) bool {
		hasRichPayload := indexFoldASCIIExtract(rawHTML, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "___initial_state___") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "preloads-json") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "window._preloads") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_data__") >= 0 ||
			indexFoldASCIIExtract(rawHTML, "__next_f") >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop="articlebody"`) >= 0 ||
			indexFoldASCIIExtract(rawHTML, `itemprop='articlebody'`) >= 0
		if !hasRichPayload && (strings.Contains(probeLower, "cf-turnstile") ||
			strings.Contains(probeLower, "challenges.cloudflare.com") ||
			strings.Contains(probeLower, `id="challenge-platform"`) ||
			strings.Contains(probeLower, `id='challenge-platform'`)) {
			return true
		}
		if len(rawHTML) < 32*1024 && !hasRichPayload {
			ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
			ogDesc := waveCommonExtractMetaBounded(rawHTML, "og:description")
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
			if isSpaShell && ogDesc == "" && (ogTitle == "" || waveCommonIsGenericTitle(ogTitle, &wave3SocialTitleOpts)) {
				return true
			}
			if (waveCommonIsGenericTitle(title, &wave3SocialTitleOpts) || title == "") && ogDesc == "" && ogTitle == "" &&
				!strings.Contains(probeLower, "<article") {
				plainBody := waveCommonCleanText(stripInvisibleAndNUL(rawHTML))
				if len(plainBody) < 80 {
					return true
				}
			}
		}
		return false
	},
}

var wave3SocialJSONErrOpts = waveJSONErrorOpts{
	IgnoreErrorsWhenDataPres: true,
	CustomCheck: func(obj map[string]any) bool {
		if len(obj) == 0 {
			return true
		}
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
		if meta, ok := obj["meta"].(map[string]any); ok {
			if st, okNum := wave3SocialToInt(meta["status"]); okNum && st >= 400 {
				return true
			}
		}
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
		if msg := strings.TrimSpace(jsonScalarToString(obj["message"])); msg != "" && len(obj) <= 3 {
			if _, hasName := obj["name"]; !hasName {
				if _, hasData := obj["data"]; !hasData {
					return true
				}
			}
		}
		return false
	},
}

var wave3SocialFinalizeOpts = waveFinalizeOpts{
	MaxRecords:  wave3SocialMaxRecords,
	SocialStyle: true,
}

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
		"farcaster_html",
		"product_hunt_html",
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
		"farcaster_html",
		"product_hunt_html",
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
	case "tumblr_api_json":
		return "tumblr"
	case "farcaster_hub_json", "farcaster_html":
		return "farcaster-hub"
	case "nostr_relay_json":
		return "nostr-relays"
	case "product_hunt_json", "product_hunt_html":
		return "product-hunt"
	case "beehiiv_api_json":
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
	if mode == "patreon_public_html" {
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
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3SocialNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3SocialDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "threads_html":
		res = wave3SocialExtractThreadsHTML(rawHTML, baseURL, extractorID)
	case "farcaster_html":
		res = wave3SocialExtractFarcasterHTML(rawHTML, baseURL, extractorID)
	case "product_hunt_html":
		res = wave3SocialExtractProductHuntHTML(rawHTML, baseURL, extractorID)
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
	// DSL v2 batch 31: these three social/creator adapters are now 100% pure-data dslV2; keep the legacy mode names
	// compiled in so signed packs and older manifests that say `uses: legacy/<mode>` keep validating.
	switch mode {
	case "youtube_data_api_json":
		return formatAdapterDSLV2CompanionJSON("youtube-data-api", trimmed, origURL)
	case "tumblr_api_json":
		return formatAdapterDSLV2CompanionJSON("tumblr", trimmed, origURL)
	case "beehiiv_api_json":
		return formatAdapterDSLV2CompanionJSON("substack-notes-beehiiv", trimmed, origURL)
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "threads_api_json":
		doc, handled = wave3SocialFormatThreadsJSON(obj, origURL)
	case "farcaster_hub_json":
		doc, handled = wave3SocialFormatFarcasterJSON(obj, origURL)
	case "nostr_relay_json":
		doc, handled = wave3SocialFormatNostrJSON(obj, origURL)
	case "product_hunt_json":
		doc, handled = wave3SocialFormatProductHuntJSON(obj, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3SocialFinalizeOpts), true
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
	case "farcaster_html":
		return strings.Contains(urlLower, "farcaster.xyz") ||
			strings.Contains(probeLower, "farcaster") ||
			strings.Contains(probeLower, "og:title")
	case "product_hunt_html":
		return strings.Contains(urlLower, "producthunt.com") ||
			strings.Contains(probeLower, "producthunt") ||
			strings.Contains(probeLower, "product hunt") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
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
	return strings.TrimSpace(waveCommonCollapseSpace(c))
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
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	metaDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "description"), 1000)
	titleTag := waveCommonExtractTitleBounded(rawHTML)

	title := wave3SocialFirstNonEmpty(ogTitle, titleTag)
	if title != "" && (waveCommonIsNegativeTitle(title, &wave3SocialTitleOpts) || waveCommonIsGenericTitle(title, &wave3SocialTitleOpts)) {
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
	if ogURL := waveCommonExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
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
	ogTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240)
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	twTitle := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "twitter:title"), 240)
	twDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "twitter:description"), 1600)
	titleTag := waveCommonExtractTitleBounded(rawHTML)

	title := wave3SocialFirstNonEmpty(ogTitle, twTitle, titleTag)
	if title != "" && (waveCommonIsNegativeTitle(title, &wave3SocialTitleOpts) || waveCommonIsGenericTitle(title, &wave3SocialTitleOpts)) {
		title = ""
	}
	body := wave3SocialFirstNonEmpty(ogDesc, twDesc)
	if body == "" {
		doc := ParseHTMLDoc(rawHTML, wave3SocialStdHTMLMaxBytes)
		if doc != nil {
			body = SanitizeSchemaPlainField(waveCommonCleanText(stripInvisibleAndNUL(doc.Text("main, article"))), 1200)
		}
	}
	if title == "" || body == "" {
		return nil
	}
	var links []string
	seenLinks := make(map[string]bool)
	if ogURL := waveCommonExtractMetaBounded(rawHTML, "og:url"); ogURL != "" {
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
	ogTitle := wave3SocialRxPHSuffix.ReplaceAllString(SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialRxPHSuffix.ReplaceAllString(waveCommonExtractTitleBounded(rawHTML), "")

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

	if name == "" || desc == "" {
		if root := waveCommonExtractNextDataObj(rawHTML); root != nil {
			{
				{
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
	if title != "" && (waveCommonIsNegativeTitle(title, &wave3SocialTitleOpts) || waveCommonIsGenericTitle(title, &wave3SocialTitleOpts)) {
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
					return waveCommonCleanText(stripInvisibleAndNUL(out))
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
	ogTitle := wave3SocialRxPatreonSuffix.ReplaceAllString(SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240), "")
	ogDesc := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 1600)
	titleTag := wave3SocialRxPatreonSuffix.ReplaceAllString(waveCommonExtractTitleBounded(rawHTML), "")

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
	if creatorName != "" && (waveCommonIsNegativeTitle(creatorName, &wave3SocialTitleOpts) || waveCommonIsGenericTitle(creatorName, &wave3SocialTitleOpts)) {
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
