package extract

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave2dMaxRecords   = 25
	wave2dMaxJSONBytes = 4 * 1024 * 1024
	wave2dMaxXMLBytes  = 4 * 1024 * 1024
	wave2dMaxHTMLBytes = 1024 * 1024
	wave2dMaxXMLTokens = 50_000
)

var (
	wave2dRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+check|verify\s+you\s+are\s+human)(?:\b|$)`)
	wave2dRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|temporarily\s+down)`)
	wave2dRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|402|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|402|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|402|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave2dRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|please\s+wait\.{0,3}|redirecting\.{0,3}|just\s+a\s+moment\.{0,3}|sign\s+in|log\s+in)$`)
	wave2dRxISODatePrefix = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
)

// IsWave2dMediaVideoJSONMode reports whether mode is handled by M4A Group B (US News & Video) JSON formatters.
func IsWave2dMediaVideoJSONMode(mode string) bool {
	switch mode {
	case "wp_vip_posts_json",
		"nyt_api_json",
		"medium_json",
		"newsletter_ghost_json",
		"apple_podcast_lookup_json",
		"vimeo_oembed_json",
		"wistia_media_json",
		"brightcove_playback_json",
		"jwplayer_json",
		"twitch_kick_json",
		"rumble_odysee_json":
		return true
	default:
		return false
	}
}

// IsWave2dMediaVideoTextMode reports whether mode is handled by M4A Group B text/XML formatters.
func IsWave2dMediaVideoTextMode(mode string) bool {
	switch mode {
	case "npr_pbs_rss_xml",
		"medium_xssi_json",
		"medium_rss_xml",
		"newsletter_rss_xml",
		"newswire_rss_xml":
		return true
	default:
		return false
	}
}

// IsWave2dMediaVideoHTMLMode reports whether mode is handled by M4A Group B HTML fallback extractors.
func IsWave2dMediaVideoHTMLMode(mode string) bool {
	switch mode {
	case "brightspot_html",
		"gannett_usatoday_html",
		"wp_vip_newspack_html",
		"nyt_html",
		"npr_pbs_html",
		"ap_news_html",
		"medium_html",
		"newsletter_archives_html",
		"newswire_html",
		"podcasts_apple_html",
		"vimeo_html",
		"wistia_html",
		"brightcove_html",
		"jwplayer_html",
		"twitch_kick_html",
		"rumble_odysee_html":
		return true
	default:
		return false
	}
}

// FormatWave2dMediaVideoJSONDoc formats an M4A Group B JSON twin payload (including Medium linear anti-XSSI stripping).
func FormatWave2dMediaVideoJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dMediaVideoJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dMaxJSONBytes {
		return nil, false
	}

	payload := raw
	if mode == "medium_json" {
		payload = wave2dStripMediumAntiXSSI(raw)
		if len(payload) == 0 {
			return nil, false
		}
	} else {
		payload = bytes.TrimPrefix(payload, []byte("\xEF\xBB\xBF"))
		payload = bytes.TrimSpace(payload)
		if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
			return nil, false
		}
	}

	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "wp_vip_posts_json":
		doc, handled = wave2dFormatWPVipPostsJSON(parsed, origURL)
	case "nyt_api_json":
		doc, handled = wave2dFormatNYTApiJSON(parsed, origURL)
	case "medium_json":
		doc, handled = wave2dFormatMediumJSON(parsed, origURL)
	case "newsletter_ghost_json":
		doc, handled = wave2dFormatNewsletterGhostJSON(parsed, origURL)
	case "apple_podcast_lookup_json":
		doc, handled = wave2dFormatApplePodcastLookupJSON(parsed, origURL)
	case "vimeo_oembed_json":
		doc, handled = wave2dFormatVimeoOEmbedJSON(parsed, origURL)
	case "wistia_media_json":
		doc, handled = wave2dFormatWistiaMediaJSON(parsed, origURL)
	case "brightcove_playback_json":
		doc, handled = wave2dFormatBrightcovePlaybackJSON(parsed, origURL)
	case "jwplayer_json":
		doc, handled = wave2dFormatJWPlayerJSON(parsed, origURL)
	case "twitch_kick_json":
		doc, handled = wave2dFormatTwitchKickJSON(parsed, origURL)
	case "rumble_odysee_json":
		doc, handled = wave2dFormatRumbleOdyseeJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dFinalizeDoc(doc), true
}

// FormatWave2dMediaVideoTextDoc formats an M4A Group B text/XML payload into a DeclarativeFormattedDoc.
func FormatWave2dMediaVideoTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dMediaVideoTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dMaxXMLBytes {
		return nil, false
	}
	if mode == "medium_xssi_json" {
		return FormatWave2dMediaVideoJSONDoc("medium_json", []byte(rawBody), params, origURL)
	}
	var sourceLabel string
	switch mode {
	case "npr_pbs_rss_xml":
		sourceLabel = "npr-pbs"
	case "medium_rss_xml":
		sourceLabel = "medium"
	case "newsletter_rss_xml":
		sourceLabel = "newsletter-archives"
	case "newswire_rss_xml":
		sourceLabel = "newswire-pack"
	default:
		return nil, false
	}
	doc, ok := wave2dFormatFeedXML(rawBody, origURL, sourceLabel)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dFinalizeDoc(doc), true
}

// Wave2dMediaVideoRunHTML executes an M4A Group B post-fetch HTML extractor.
func Wave2dMediaVideoRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dMediaVideoHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = wave2dDefaultExtractorIDForHTMLMode(mode)
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	var out *DeclarativePostFetchResult
	switch mode {
	case "brightspot_html":
		out = wave2dRunBrightspotHTML(rawHTML, trimmedBase, host, extractorID)
	case "gannett_usatoday_html":
		out = wave2dRunGannettHTML(rawHTML, trimmedBase, extractorID)
	case "wp_vip_newspack_html":
		out = wave2dRunWPVipNewspackHTML(rawHTML, trimmedBase, host, extractorID)
	case "nyt_html":
		out = wave2dRunNYTHTML(rawHTML, trimmedBase, extractorID)
	case "npr_pbs_html":
		out = wave2dRunNprPbsHTML(rawHTML, trimmedBase, host, extractorID)
	case "ap_news_html":
		out = wave2dRunAPNewsHTML(rawHTML, trimmedBase, extractorID)
	case "medium_html":
		out = wave2dRunMediumHTML(rawHTML, trimmedBase, host, extractorID)
	case "newsletter_archives_html":
		out = wave2dRunNewsletterArchivesHTML(rawHTML, trimmedBase, host, extractorID)
	case "newswire_html":
		out = wave2dRunNewswireHTML(rawHTML, trimmedBase, extractorID)
	case "podcasts_apple_html":
		out = wave2dRunApplePodcastsHTML(rawHTML, trimmedBase, extractorID)
	case "vimeo_html":
		out = wave2dRunVideoHTML(rawHTML, trimmedBase, extractorID, "Vimeo Video")
	case "wistia_html":
		out = wave2dRunWistiaHTML(rawHTML, trimmedBase, extractorID)
	case "brightcove_html":
		out = wave2dRunBrightcoveHTML(rawHTML, trimmedBase, extractorID)
	case "jwplayer_html":
		out = wave2dRunVideoHTML(rawHTML, trimmedBase, extractorID, "JW Player Video")
	case "twitch_kick_html":
		out = wave2dRunTwitchKickHTML(rawHTML, trimmedBase, extractorID)
	case "rumble_odysee_html":
		out = wave2dRunRumbleOdyseeHTML(rawHTML, trimmedBase, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	if wave2dHasNegativeHTMLShell(rawHTML, trimmedBase) {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

func wave2dDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "brightspot_html":
		return "brightspot"
	case "gannett_usatoday_html":
		return "gannett-usatoday-network"
	case "wp_vip_newspack_html":
		return "wordpress-vip-newspack"
	case "nyt_html":
		return "nyt-api"
	case "npr_pbs_html":
		return "npr-pbs"
	case "ap_news_html":
		return "ap-news"
	case "medium_html":
		return "medium"
	case "newsletter_archives_html":
		return "newsletter-archives"
	case "newswire_html":
		return "newswire-pack"
	case "podcasts_apple_html":
		return "podcasts-apple-lookup"
	case "vimeo_html":
		return "vimeo"
	case "wistia_html":
		return "wistia"
	case "brightcove_html":
		return "brightcove"
	case "jwplayer_html":
		return "jwplayer"
	case "twitch_kick_html":
		return "twitch-kick"
	case "rumble_odysee_html":
		return "rumble-odysee"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

// wave2dStripMediumAntiXSSI strips Medium's anti-XSSI prefix linearly in O(N) time without regexes.
func wave2dStripMediumAntiXSSI(raw []byte) []byte {
	b := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	b = bytes.TrimLeft(b, " \t\r\n")
	if bytes.HasPrefix(b, []byte("])}while(1);</x>")) {
		b = b[len("])}while(1);</x>"):]
	} else if bytes.HasPrefix(b, []byte("])}while(1);")) {
		b = b[len("])}while(1);"):]
	}
	b = bytes.TrimLeft(b, " \t\r\n")
	if len(b) == 0 || (b[0] != '{' && b[0] != '[') {
		return nil
	}
	return b
}

func wave2dIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

func wave2dNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2dRxISODatePrefix.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		return s
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dUnixToISO(v any) string {
	f, ok := jsonValueToFloat(v)
	if !ok || f <= 0 {
		return ""
	}
	sec := int64(f)
	if sec > 10_000_000_000 {
		sec = sec / 1000
	}
	if sec < 946684800 || sec > 4102444800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func wave2dFormatDurationSeconds(sec float64) string {
	if sec <= 0 || sec > 864000 {
		return ""
	}
	total := int(sec + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func wave2dIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_code", "errorMessage", "error_message", "fault"} {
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
	if st, ok := jsonValueToFloat(obj["status"]); ok && int(st) >= 400 {
		return true
	}
	if code, ok := jsonValueToFloat(obj["code"]); ok && int(code) >= 400 {
		return true
	}
	if dataMap, ok := obj["data"].(map[string]any); ok {
		if st, okSt := jsonValueToFloat(dataMap["status"]); okSt && int(st) >= 400 {
			return true
		}
	}
	return false
}

func wave2dHTMLFragmentToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(clean, maxLen)
	}
	if maxLen > 0 && maxLen <= 600 {
		capLen := maxLen * 32
		if capLen < 16384 {
			capLen = 16384
		}
		probe := clean
		if len(probe) > capLen {
			probe = probe[:capLen]
		}
		return SanitizeSchemaPlainField(stripTagsInlineLinear(probe), maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func wave2dContainsASCIIFold(haystack, needleLower string) bool {
	return indexFoldASCIIExtract(haystack, needleLower) >= 0
}

func wave2dIndexASCIIFold(haystack, needleLower string) int {
	nl := len(needleLower)
	if nl == 0 {
		return 0
	}
	hl := len(haystack)
	if nl > hl {
		return -1
	}
	b0 := needleLower[0]
	u0 := b0
	if b0 >= 'a' && b0 <= 'z' {
		u0 = b0 - 32
	}
	limit := hl - nl
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c != b0 && c != u0 {
			continue
		}
		match := true
		for j := 1; j < nl; j++ {
			hc := haystack[i+j]
			nc := needleLower[j]
			if hc != nc {
				if nc >= 'a' && nc <= 'z' && hc == nc-32 {
					continue
				}
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func wave2dPrefixProbe(rawHTML string, maxBytes int) string {
	if maxBytes > 0 && len(rawHTML) > maxBytes {
		return rawHTML[:maxBytes]
	}
	return rawHTML
}

func wave2dHeadProbe(rawHTML string, maxBytes int) string {
	probe := wave2dPrefixProbe(rawHTML, maxBytes)
	if idx := wave2dIndexASCIIFold(probe, "</head>"); idx >= 0 {
		return probe[:idx+len("</head>")]
	}
	if len(probe) > 48*1024 {
		return probe[:48*1024]
	}
	return probe
}

func wave2dHasMediumMetaTag(head string) bool {
	pos := 0
	for {
		idx := wave2dIndexASCIIFold(head[pos:], "<meta")
		if idx < 0 {
			return false
		}
		start := pos + idx
		endRel := strings.IndexByte(head[start:], '>')
		if endRel < 0 {
			return false
		}
		tag := head[start : start+endRel+1]
		pos = start + endRel + 1

		hasContentMedium := wave2dContainsASCIIFold(tag, `content="medium"`) || wave2dContainsASCIIFold(tag, `content='medium'`)
		if hasContentMedium && (wave2dContainsASCIIFold(tag, "al:ios:app_name") ||
			wave2dContainsASCIIFold(tag, "al:android:app_name") ||
			wave2dContainsASCIIFold(tag, "twitter:app:name:iphone") ||
			wave2dContainsASCIIFold(tag, `name="generator"`) ||
			wave2dContainsASCIIFold(tag, `name='generator'`) ||
			wave2dContainsASCIIFold(tag, "og:site_name")) {
			return true
		}
		if wave2dContainsASCIIFold(tag, `content="medium://`) || wave2dContainsASCIIFold(tag, `content='medium://`) {
			return true
		}
	}
}

func wave2dExtractJSONStringAfterKey(raw, keyLower string) string {
	pos := 0
	for {
		idx := strings.Index(raw[pos:], keyLower)
		if idx < 0 {
			return ""
		}
		i := pos + idx + len(keyLower)
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
			i++
		}
		if i < len(raw) && raw[i] == ':' {
			i++
			for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
				i++
			}
			if i < len(raw) && raw[i] == '"' {
				qStart := i
				i++
				escaped := false
				for i < len(raw) {
					c := raw[i]
					if escaped {
						escaped = false
						i++
						continue
					}
					if c == '\\' {
						escaped = true
						i++
						continue
					}
					if c == '"' {
						var val string
						if err := json.Unmarshal([]byte(raw[qStart:i+1]), &val); err == nil && val != "" {
							return val
						}
						break
					}
					i++
				}
				return ""
			}
		}
		pos = pos + idx + len(keyLower)
	}
}

func wave2dFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		filtered := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, lk := range doc.Links {
			u := wave2dValidHTTPS(lk)
			if u != "" && !seen[u] {
				seen[u] = true
				filtered = append(filtered, u)
			}
		}
		doc.Links = filtered
	}
	if len(doc.Records) > wave2dMaxRecords {
		doc.Records = doc.Records[:wave2dMaxRecords]
	}
	return doc
}

func wave2dHostMatchesAny(host string, targets ...string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, t := range targets {
		if h == t || strings.HasSuffix(h, "."+t) {
			return true
		}
	}
	return false
}

func wave2dExtractFirstTagTextLinear(probe string, tagLower string) string {
	idx := indexFoldASCIIExtract(probe, "<"+tagLower)
	for idx >= 0 {
		nameEnd := idx + 1 + len(tagLower)
		if nameEnd < len(probe) && isTagNameBoundaryByteFullDocGo(probe[nameEnd]) {
			gt := strings.IndexByte(probe[nameEnd:], '>')
			if gt < 0 {
				return ""
			}
			innerStart := nameEnd + gt + 1
			closeIdx := indexFoldASCIIExtract(probe[innerStart:], "</"+tagLower)
			if closeIdx < 0 {
				return ""
			}
			inner := probe[innerStart : innerStart+closeIdx]
			if strings.IndexByte(inner, '<') >= 0 {
				inner = stripHTMLTagsQuoteAwareLinearFullDocGo(inner, " ", 4096)
			}
			return strings.TrimSpace(DecodeHTMLEntities(inner))
		}
		next := indexFoldASCIIExtract(probe[idx+1:], "<"+tagLower)
		if next < 0 {
			break
		}
		idx = idx + 1 + next
	}
	return ""
}

func wave2dHasNegativeHTMLShell(rawHTML string, baseURL string) bool {
	if strings.TrimSpace(rawHTML) == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return true
	}
	probe := rawHTML
	if len(probe) > 64*1024 {
		probe = probe[:64*1024]
	}

	for _, marker := range []string{
		"just a moment...",
		"attention required! | cloudflare",
		"cf-browser-verification",
		"cf-turnstile",
		"challenge-platform",
		"we're unable to allow access",
		"sign in to your wistia account",
		"geo.captcha-delivery.com",
		"datadome",
		"px-captcha",
		"<title>access restricted</title>",
		"<h1>access restricted</h1>",
	} {
		if wave2dContainsASCIIFold(probe, marker) {
			return true
		}
	}

	title := wave2dExtractFirstTagTextLinear(probe, "title")
	if title != "" && (wave2dRxNotFoundTitle.MatchString(title) || wave2dRxMaintTitle.MatchString(title) || wave2dRxErrorTitle.MatchString(title)) {
		return true
	}
	h1 := wave2dExtractFirstTagTextLinear(probe, "h1")
	if h1 != "" && (wave2dRxNotFoundTitle.MatchString(h1) || wave2dRxMaintTitle.MatchString(h1) || wave2dRxErrorTitle.MatchString(h1)) {
		return true
	}

	// Empty SPA shell guard: only parse DOM when markers actually warrant body inspection.
	needSPABodyCheck := false
	if !wave2dContainsASCIIFold(probe, "application/ld+json") && !wave2dContainsASCIIFold(probe, "serialized-server-data") {
		if wave2dContainsASCIIFold(probe, `id="root"`) ||
			wave2dContainsASCIIFold(probe, `id="app"`) ||
			wave2dContainsASCIIFold(probe, `id="__next"`) ||
			wave2dContainsASCIIFold(probe, "enable javascript") ||
			wave2dRxGenericTitle.MatchString(title) {
			needSPABodyCheck = true
		}
	}
	isErrPath := false
	if u, err := url.Parse(baseURL); err == nil {
		p := strings.ToLower(u.Path)
		if p == "/error" || p == "/404" || p == "/not-found" {
			isErrPath = true
		}
	}
	if !needSPABodyCheck && !isErrPath {
		return false
	}

	doc := ParseHTMLDoc(probe, 64*1024)
	bodyText := strings.TrimSpace(doc.Text("body"))
	if needSPABodyCheck {
		if len(bodyText) < 20 && (wave2dContainsASCIIFold(probe, `id="root"`) || wave2dContainsASCIIFold(probe, `id="app"`) || wave2dContainsASCIIFold(probe, `id="__next"`) || wave2dContainsASCIIFold(probe, "enable javascript")) {
			return true
		}
		if len(bodyText) < 12 && wave2dRxGenericTitle.MatchString(title) {
			return true
		}
	}
	if isErrPath && len(bodyText) < 400 {
		return true
	}
	return false
}

// ── #149 WordPress VIP & Newspack JSON ──────────────────────────────────────────────────────────

func wave2dFormatWPVipPostsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if wave2dIsGenericJSONError(obj) {
			return nil, false
		}
		if contentMap, ok := obj["content"].(map[string]any); ok {
			if prot, _ := contentMap["protected"].(bool); prot {
				return nil, false
			}
		}
		title := ""
		if tm, ok := obj["title"].(map[string]any); ok {
			title = wave2dHTMLFragmentToPlain(jsonScalarToString(tm["rendered"]), 320)
		}
		if title == "" {
			title = wave2dPlain(obj["slug"], 200)
		}
		if title == "" {
			return nil, false
		}
		author := ""
		if yoast, ok := obj["yoast_head_json"].(map[string]any); ok {
			author = wave2dPlain(yoast["author"], 160)
		}
		pubDate := wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(obj["date_gmt"], 48), wave2dPlain(obj["date"], 48)))
		excerpt := ""
		if em, ok := obj["excerpt"].(map[string]any); ok {
			excerpt = wave2dHTMLFragmentToPlain(jsonScalarToString(em["rendered"]), 400)
		}
		contentHTML := ""
		if cm, ok := obj["content"].(map[string]any); ok {
			contentHTML = jsonScalarToString(cm["rendered"])
		}
		bodyMD := wave2dHTMLFragmentToPlain(contentHTML, 12000)
		linkURL := wave2dValidHTTPS(wave2dFirstNonEmpty(wave2dPlain(obj["link"], 400), origURL))

		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			bullets = append(bullets, "- **Published**: "+pubDate)
		}
		if linkURL != "" {
			bullets = append(bullets, "- **URL**: "+linkURL)
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if bodyMD != "" {
			blocks = append(blocks, bodyMD)
		} else if excerpt != "" {
			blocks = append(blocks, excerpt)
		}
		rec := map[string]any{
			"source": "wordpress-vip-newspack",
			"title":  title,
		}
		if idStr := wave2dPlain(obj["id"], 32); idStr != "" {
			rec["id"] = idStr
		}
		if slug := wave2dPlain(obj["slug"], 160); slug != "" {
			rec["slug"] = slug
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if linkURL != "" {
			rec["url"] = linkURL
		}
		var links []string
		if linkURL != "" {
			links = []string{linkURL}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   excerpt,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2dIntPtr(1),
			Returned:      wave2dIntPtr(1),
			Truncated:     wave2dBoolPtr(false),
		}, true
	}

	arr, isArr := parsed.([]any)
	if !isArr || len(arr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok || wave2dIsGenericJSONError(m) {
			continue
		}
		if len(recs) >= wave2dMaxRecords {
			continue
		}
		title := ""
		if tm, okT := m["title"].(map[string]any); okT {
			title = wave2dHTMLFragmentToPlain(jsonScalarToString(tm["rendered"]), 240)
		}
		if title == "" {
			continue
		}
		pubDate := wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(m["date_gmt"], 48), wave2dPlain(m["date"], 48)))
		linkURL := wave2dValidHTTPS(wave2dPlain(m["link"], 400))
		slug := wave2dPlain(m["slug"], 160)
		rec := map[string]any{
			"source": "wordpress-vip-newspack",
			"title":  title,
		}
		if idStr := wave2dPlain(m["id"], 32); idStr != "" {
			rec["id"] = idStr
		}
		if slug != "" {
			rec["slug"] = slug
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if linkURL != "" {
			rec["url"] = linkURL
			links = append(links, linkURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dFirstNonEmpty(pubDate, "-"), wave2dFirstNonEmpty(linkURL, slug, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(arr)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     "WordPress VIP / Newspack Posts",
		Markdown:  "# WordPress VIP / Newspack Posts\n\n" + formatDeclarativeGFMTable([]string{"Title", "Published", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dIntPtr(total),
		Returned:  wave2dIntPtr(len(recs)),
		Truncated: wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #150 NYT API JSON ───────────────────────────────────────────────────────────────────────────

func wave2dFormatNYTApiJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	if strings.EqualFold(wave2dPlain(obj["status"], 24), "ERROR") {
		return nil, false
	}

	var rawItems []any
	isArticleSearch := false
	if res, okR := obj["results"].([]any); okR && len(res) > 0 {
		rawItems = res
	} else if resp, okResp := obj["response"].(map[string]any); okResp {
		if docs, okD := resp["docs"].([]any); okD && len(docs) > 0 {
			rawItems = docs
			isArticleSearch = true
		}
	}
	if len(rawItems) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	for _, el := range rawItems {
		if len(recs) >= wave2dMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		var title, byline, pubDate, section, itemURL, abstract string
		if isArticleSearch {
			if hl, okHL := m["headline"].(map[string]any); okHL {
				title = wave2dPlain(hl["main"], 280)
			}
			if bl, okBL := m["byline"].(map[string]any); okBL {
				byline = wave2dPlain(bl["original"], 180)
			}
			pubDate = wave2dNormalizeDate(wave2dPlain(m["pub_date"], 48))
			section = wave2dPlain(m["section_name"], 80)
			itemURL = wave2dValidHTTPS(wave2dPlain(m["web_url"], 400))
			abstract = wave2dPlain(wave2dFirstNonEmpty(wave2dPlain(m["abstract"], 400), wave2dPlain(m["lead_paragraph"], 400)), 400)
		} else {
			title = wave2dPlain(m["title"], 280)
			byline = wave2dPlain(m["byline"], 180)
			pubDate = wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(m["published_date"], 48), wave2dPlain(m["updated_date"], 48)))
			section = wave2dPlain(m["section"], 80)
			itemURL = wave2dValidHTTPS(wave2dPlain(m["url"], 400))
			abstract = wave2dPlain(m["abstract"], 400)
		}
		if title == "" {
			continue
		}
		rec := map[string]any{
			"source": "nyt-api",
			"title":  title,
		}
		if section != "" {
			rec["section"] = section
		}
		if byline != "" {
			rec["author"] = byline
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if itemURL != "" {
			rec["url"] = itemURL
			links = append(links, itemURL)
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dFirstNonEmpty(section, "-"), wave2dFirstNonEmpty(pubDate, "-"), wave2dFirstNonEmpty(itemURL, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	sectionHeading := wave2dPlain(obj["section"], 80)
	heading := "New York Times API"
	if sectionHeading != "" {
		heading = "New York Times — " + sectionHeading
	}
	total := len(rawItems)
	if n, okN := jsonValueToFloat(obj["num_results"]); okN && int(n) > total {
		total = int(n)
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     heading,
		Markdown:  "# " + escapeDeclMarkdownBrackets(heading) + "\n\n" + formatDeclarativeGFMTable([]string{"Headline", "Section", "Published", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dIntPtr(total),
		Returned:  wave2dIntPtr(len(recs)),
		Truncated: wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #153 Medium JSON (after linear anti-XSSI strip) ─────────────────────────────────────────────

func wave2dFormatMediumJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	payload, _ := obj["payload"].(map[string]any)
	if payload == nil {
		payload = obj
	}
	postObj, _ := payload["value"].(map[string]any)
	if postObj == nil {
		postObj, _ = payload["post"].(map[string]any)
	}
	if postObj == nil {
		if _, hasTitle := payload["title"]; hasTitle {
			postObj = payload
		}
	}

	usersByID := map[string]string{}
	if refs, okR := payload["references"].(map[string]any); okR {
		if userMap, okU := refs["User"].(map[string]any); okU {
			for uid, uv := range userMap {
				if um, okUM := uv.(map[string]any); okUM {
					if name := wave2dPlain(um["name"], 120); name != "" {
						usersByID[uid] = name
					}
				}
			}
		}
	}

	if postObj != nil {
		title := wave2dPlain(postObj["title"], 320)
		if title == "" {
			return nil, false
		}
		author := usersByID[wave2dPlain(postObj["creatorId"], 64)]
		if author == "" {
			author = wave2dPlain(postObj["author"], 160)
		}
		pubDate := wave2dUnixToISO(postObj["firstPublishedAt"])
		if pubDate == "" {
			pubDate = wave2dNormalizeDate(wave2dPlain(postObj["publishedAt"], 48))
		}
		subtitle := ""
		readTime := ""
		if virt, okV := postObj["virtuals"].(map[string]any); okV {
			subtitle = wave2dPlain(virt["subtitle"], 400)
			if rt, okRT := jsonValueToFloat(virt["readingTime"]); okRT && rt > 0 {
				readTime = fmt.Sprintf("%.1f min", rt)
			}
		}
		canonical := wave2dValidHTTPS(wave2dFirstNonEmpty(
			wave2dPlain(postObj["canonicalUrl"], 400),
			wave2dPlain(postObj["mediumUrl"], 400),
			origURL,
		))

		var paraBlocks []string
		if content, okC := postObj["content"].(map[string]any); okC {
			if bm, okBM := content["bodyModel"].(map[string]any); okBM {
				if paras, okP := bm["paragraphs"].([]any); okP {
					for i, p := range paras {
						if i >= 150 {
							break
						}
						pm, okPM := p.(map[string]any)
						if !okPM {
							continue
						}
						txt := wave2dPlain(pm["text"], 4000)
						if txt == "" {
							continue
						}
						if i == 0 && strings.EqualFold(txt, title) {
							continue
						}
						ptype := 0
						if tVal, okT := jsonValueToFloat(pm["type"]); okT {
							ptype = int(tVal)
						}
						switch ptype {
						case 3, 13:
							paraBlocks = append(paraBlocks, "## "+escapeDeclMarkdownBrackets(txt))
						case 4:
							paraBlocks = append(paraBlocks, "> "+txt)
						case 9:
							paraBlocks = append(paraBlocks, "- "+txt)
						case 10:
							paraBlocks = append(paraBlocks, "1. "+txt)
						case 8:
							paraBlocks = append(paraBlocks, "```\n"+txt+"\n```")
						default:
							paraBlocks = append(paraBlocks, txt)
						}
					}
				}
			}
		}

		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			bullets = append(bullets, "- **Published**: "+pubDate)
		}
		if readTime != "" {
			bullets = append(bullets, "- **Reading Time**: "+readTime)
		}
		if canonical != "" {
			bullets = append(bullets, "- **URL**: "+canonical)
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if subtitle != "" && len(paraBlocks) == 0 {
			blocks = append(blocks, subtitle)
		}
		blocks = append(blocks, paraBlocks...)

		rec := map[string]any{
			"source": "medium",
			"title":  title,
		}
		if pid := wave2dPlain(postObj["id"], 48); pid != "" {
			rec["id"] = pid
		}
		if author != "" {
			rec["author"] = author
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if canonical != "" {
			rec["url"] = canonical
		}
		var links []string
		if canonical != "" {
			links = []string{canonical}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   subtitle,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2dIntPtr(1),
			Returned:      wave2dIntPtr(1),
			Truncated:     wave2dBoolPtr(false),
		}, true
	}

	return nil, false
}

// ── #154 Newsletter Archives (Ghost Content API JSON) ───────────────────────────────────────────

func wave2dFormatNewsletterGhostJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	posts, okP := obj["posts"].([]any)
	if !okP || len(posts) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	var singleDoc *DeclarativeFormattedDoc

	for _, el := range posts {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := wave2dPlain(m["title"], 280)
		if title == "" {
			continue
		}
		author := ""
		if pa, okPA := m["primary_author"].(map[string]any); okPA {
			author = wave2dPlain(pa["name"], 160)
		}
		pubDate := wave2dNormalizeDate(wave2dPlain(m["published_at"], 48))
		itemURL := wave2dValidHTTPS(wave2dPlain(m["url"], 400))
		excerpt := wave2dPlain(wave2dFirstNonEmpty(wave2dPlain(m["custom_excerpt"], 400), wave2dPlain(m["excerpt"], 400)), 400)
		bodyMD := wave2dHTMLFragmentToPlain(jsonScalarToString(m["html"]), 8000)

		if len(posts) == 1 {
			var blocks []string
			blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
			var bullets []string
			if author != "" {
				bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
			}
			if pubDate != "" {
				bullets = append(bullets, "- **Published**: "+pubDate)
			}
			if itemURL != "" {
				bullets = append(bullets, "- **URL**: "+itemURL)
			}
			if len(bullets) > 0 {
				blocks = append(blocks, strings.Join(bullets, "\n"))
			}
			if bodyMD != "" {
				blocks = append(blocks, bodyMD)
			} else if excerpt != "" {
				blocks = append(blocks, excerpt)
			}
			rec := map[string]any{"source": "newsletter-archives", "title": title}
			if pubDate != "" {
				rec["publishedAt"] = pubDate
			}
			if itemURL != "" {
				rec["url"] = itemURL
				links = append(links, itemURL)
			}
			singleDoc = &DeclarativeFormattedDoc{
				Title:         title,
				Description:   excerpt,
				Author:        author,
				PublishedTime: pubDate,
				Markdown:      strings.Join(blocks, "\n\n"),
				Links:         links,
				Records:       []map[string]any{rec},
				Total:         wave2dIntPtr(1),
				Returned:      wave2dIntPtr(1),
				Truncated:     wave2dBoolPtr(false),
			}
			break
		}

		if len(recs) >= wave2dMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "newsletter-archives",
			"title":  title,
		}
		if slug := wave2dPlain(m["slug"], 160); slug != "" {
			rec["slug"] = slug
		}
		if author != "" {
			rec["author"] = author
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if itemURL != "" {
			rec["url"] = itemURL
			links = append(links, itemURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dFirstNonEmpty(author, "-"), wave2dFirstNonEmpty(pubDate, "-"), wave2dFirstNonEmpty(itemURL, "-")})
	}
	if singleDoc != nil {
		return singleDoc, true
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(posts)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     "Ghost Newsletter Posts",
		Markdown:  "# Ghost Newsletter Posts\n\n" + formatDeclarativeGFMTable([]string{"Title", "Author", "Published", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dIntPtr(total),
		Returned:  wave2dIntPtr(len(recs)),
		Truncated: wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #156 Apple Podcasts / iTunes Lookup JSON ────────────────────────────────────────────────────

func wave2dFormatApplePodcastLookupJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	results, okR := obj["results"].([]any)
	if !okR || len(results) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	var firstTitle, firstAuthor, firstDate, firstFeed, firstView, firstGenre string

	for _, el := range results {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		name := wave2dFirstNonEmpty(wave2dPlain(m["collectionName"], 240), wave2dPlain(m["trackName"], 240))
		if name == "" {
			continue
		}
		artist := wave2dPlain(m["artistName"], 160)
		feedURL := wave2dValidHTTPS(wave2dPlain(m["feedUrl"], 400))
		viewURL := wave2dValidHTTPS(wave2dFirstNonEmpty(wave2dPlain(m["collectionViewUrl"], 400), wave2dPlain(m["trackViewUrl"], 400)))
		genre := wave2dPlain(m["primaryGenreName"], 80)
		relDate := wave2dNormalizeDate(wave2dPlain(m["releaseDate"], 48))
		idStr := wave2dPlain(m["collectionId"], 32)
		if idStr == "" {
			idStr = wave2dPlain(m["trackId"], 32)
		}

		if firstTitle == "" {
			firstTitle = name
			firstAuthor = artist
			firstDate = relDate
			firstFeed = feedURL
			firstView = viewURL
			firstGenre = genre
		}
		if len(recs) >= wave2dMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "podcasts-apple-lookup",
			"title":  name,
		}
		if idStr != "" {
			rec["id"] = idStr
		}
		if artist != "" {
			rec["author"] = artist
		}
		if genre != "" {
			rec["genre"] = genre
		}
		if feedURL != "" {
			rec["feedUrl"] = feedURL
			links = append(links, feedURL)
		}
		if viewURL != "" {
			rec["url"] = viewURL
			links = append(links, viewURL)
		}
		if relDate != "" {
			rec["publishedAt"] = relDate
		}
		if tc, okTC := jsonValueToFloat(m["trackCount"]); okTC && tc >= 0 {
			rec["episodeCount"] = int(tc)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{name, wave2dFirstNonEmpty(artist, "-"), wave2dFirstNonEmpty(genre, "-"), wave2dFirstNonEmpty(feedURL, viewURL, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(firstTitle))
	var bullets []string
	if firstAuthor != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(firstAuthor))
	}
	if firstGenre != "" {
		bullets = append(bullets, "- **Genre**: "+escapeDeclMarkdownBrackets(firstGenre))
	}
	if firstDate != "" {
		bullets = append(bullets, "- **Updated**: "+firstDate)
	}
	if firstFeed != "" {
		bullets = append(bullets, "- **Feed URL**: "+firstFeed)
	}
	if firstView != "" {
		bullets = append(bullets, "- **Apple Podcasts URL**: "+firstView)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(recs) > 1 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Title", "Publisher", "Genre", "URL"}, rows))
	}

	total := len(results)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         firstTitle,
		Author:        firstAuthor,
		PublishedTime: firstDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dIntPtr(total),
		Returned:      wave2dIntPtr(len(recs)),
		Truncated:     wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #157 Vimeo oEmbed JSON ──────────────────────────────────────────────────────────────────────

func wave2dFormatVimeoOEmbedJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	title := wave2dPlain(obj["title"], 280)
	vidID := wave2dPlain(obj["video_id"], 32)
	if title == "" && vidID == "" {
		return nil, false
	}
	if title == "" {
		title = "Vimeo Video " + vidID
	}
	author := wave2dPlain(obj["author_name"], 160)
	authorURL := wave2dValidHTTPS(wave2dPlain(obj["author_url"], 400))
	desc := wave2dPlain(obj["description"], 2000)
	pubDate := wave2dNormalizeDate(wave2dPlain(obj["upload_date"], 48))
	durSec, hasDur := jsonValueToFloat(obj["duration"])
	durStr := ""
	if hasDur && durSec > 0 {
		durStr = wave2dFormatDurationSeconds(durSec)
	}
	videoURL := ""
	if vidID != "" {
		videoURL = "https://vimeo.com/" + vidID
	} else {
		videoURL = wave2dValidHTTPS(origURL)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if vidID != "" {
		bullets = append(bullets, "- **Video ID**: `"+vidID+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if durStr != "" {
		bullets = append(bullets, "- **Duration**: "+durStr)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Uploaded**: "+pubDate)
	}
	if videoURL != "" {
		bullets = append(bullets, "- **URL**: "+videoURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": "vimeo",
		"title":  title,
	}
	if vidID != "" {
		rec["videoId"] = vidID
	}
	if author != "" {
		rec["author"] = author
	}
	if durStr != "" {
		rec["duration"] = durStr
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	if videoURL != "" {
		rec["url"] = videoURL
	}
	var links []string
	if videoURL != "" {
		links = append(links, videoURL)
	}
	if authorURL != "" {
		links = append(links, authorURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dIntPtr(1),
		Returned:      wave2dIntPtr(1),
		Truncated:     wave2dBoolPtr(false),
	}, true
}

// ── #158 Wistia Media JSON ──────────────────────────────────────────────────────────────────────

func wave2dFormatWistiaMediaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	media, okM := obj["media"].(map[string]any)
	if !okM || len(media) == 0 {
		return nil, false
	}
	title := wave2dPlain(media["name"], 280)
	hashedID := wave2dPlain(media["hashedId"], 48)
	if title == "" && hashedID == "" {
		return nil, false
	}
	if title == "" {
		title = "Wistia Media " + hashedID
	}
	desc := wave2dHTMLFragmentToPlain(wave2dFirstNonEmpty(jsonScalarToString(media["description"]), jsonScalarToString(media["seoDescription"])), 2000)
	pubDate := wave2dUnixToISO(media["createdAt"])
	if pubDate == "" {
		pubDate = wave2dNormalizeDate(wave2dPlain(media["createdAt"], 48))
	}
	durSec, hasDur := jsonValueToFloat(media["duration"])
	durStr := ""
	if hasDur && durSec > 0 {
		durStr = wave2dFormatDurationSeconds(durSec)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if hashedID != "" {
		bullets = append(bullets, "- **Media ID**: `"+hashedID+"`")
	}
	if durStr != "" {
		bullets = append(bullets, "- **Duration**: "+durStr)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Created**: "+pubDate)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var recs []map[string]any
	var links []string
	if assets, okA := media["assets"].([]any); okA && len(assets) > 0 {
		var rows [][]string
		for _, el := range assets {
			if len(recs) >= wave2dMaxRecords {
				break
			}
			am, okAM := el.(map[string]any)
			if !okAM {
				continue
			}
			atype := wave2dPlain(am["type"], 80)
			aurl := wave2dValidHTTPS(wave2dPlain(am["url"], 400))
			dim := ""
			w, okW := jsonValueToFloat(am["width"])
			h, okH := jsonValueToFloat(am["height"])
			if okW && okH && w > 0 && h > 0 {
				dim = fmt.Sprintf("%dx%d", int(w), int(h))
			}
			if atype == "" && aurl == "" {
				continue
			}
			rec := map[string]any{
				"source":   "wistia",
				"hashedId": hashedID,
				"type":     atype,
			}
			if dim != "" {
				rec["resolution"] = dim
			}
			if aurl != "" {
				rec["url"] = aurl
				links = append(links, aurl)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{wave2dFirstNonEmpty(atype, "asset"), wave2dFirstNonEmpty(dim, "-"), wave2dFirstNonEmpty(aurl, "-")})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Assets\n\n"+formatDeclarativeGFMTable([]string{"Type", "Resolution", "URL"}, rows))
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source":   "wistia",
			"title":    title,
			"hashedId": hashedID,
		})
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dIntPtr(len(recs)),
		Returned:      wave2dIntPtr(len(recs)),
		Truncated:     wave2dBoolPtr(false),
	}, true
}

// ── #159 Brightcove Playback API JSON ───────────────────────────────────────────────────────────

func wave2dFormatBrightcovePlaybackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// Brightcove returns an array of error objects on 404/401/403 (e.g. [{"error_code":"VIDEO_NOT_FOUND"}]).
	if _, isArr := parsed.([]any); isArr {
		return nil, false
	}
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	title := wave2dPlain(obj["name"], 280)
	vidID := wave2dPlain(obj["id"], 48)
	if title == "" && vidID == "" {
		return nil, false
	}
	if title == "" {
		title = "Brightcove Video " + vidID
	}
	accountID := wave2dPlain(obj["account_id"], 32)
	desc := wave2dPlain(wave2dFirstNonEmpty(wave2dPlain(obj["long_description"], 2000), wave2dPlain(obj["description"], 2000)), 2000)
	pubDate := wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(obj["published_at"], 48), wave2dPlain(obj["created_at"], 48)))
	durMs, hasDur := jsonValueToFloat(obj["duration"])
	durStr := ""
	if hasDur && durMs > 0 {
		durStr = wave2dFormatDurationSeconds(durMs / 1000.0)
	}
	poster := wave2dValidHTTPS(wave2dPlain(obj["poster"], 400))

	var tags []string
	if tagArr, okT := obj["tags"].([]any); okT {
		for _, t := range tagArr {
			if len(tags) >= 12 {
				break
			}
			if s := wave2dPlain(t, 48); s != "" {
				tags = append(tags, s)
			}
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if vidID != "" {
		bullets = append(bullets, "- **Video ID**: `"+vidID+"`")
	}
	if accountID != "" {
		bullets = append(bullets, "- **Account ID**: `"+accountID+"`")
	}
	if durStr != "" {
		bullets = append(bullets, "- **Duration**: "+durStr)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(tags, ", "))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var links []string
	if poster != "" {
		links = append(links, poster)
	}
	if sources, okS := obj["sources"].([]any); okS && len(sources) > 0 {
		var rows [][]string
		for _, el := range sources {
			if len(rows) >= wave2dMaxRecords {
				break
			}
			sm, okSM := el.(map[string]any)
			if !okSM {
				continue
			}
			srcURL := wave2dValidHTTPS(wave2dPlain(sm["src"], 400))
			if srcURL == "" {
				continue
			}
			ctype := wave2dFirstNonEmpty(wave2dPlain(sm["type"], 80), wave2dPlain(sm["container"], 40))
			links = append(links, srcURL)
			rows = append(rows, []string{wave2dFirstNonEmpty(ctype, "stream"), srcURL})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Streams\n\n"+formatDeclarativeGFMTable([]string{"Type", "Source"}, rows))
		}
	}

	rec := map[string]any{
		"source": "brightcove",
		"title":  title,
	}
	if vidID != "" {
		rec["videoId"] = vidID
	}
	if accountID != "" {
		rec["accountId"] = accountID
	}
	if durStr != "" {
		rec["duration"] = durStr
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dIntPtr(1),
		Returned:      wave2dIntPtr(1),
		Truncated:     wave2dBoolPtr(false),
	}, true
}

// ── #160 JW Player JSON ─────────────────────────────────────────────────────────────────────────

func wave2dFormatJWPlayerJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}
	playlist, _ := obj["playlist"].([]any)
	topTitle := wave2dPlain(obj["title"], 280)
	if topTitle == "" && len(playlist) == 0 {
		return nil, false
	}
	topDesc := wave2dPlain(obj["description"], 1000)

	var recs []map[string]any
	var rows [][]string
	var links []string
	var firstPub string

	for _, el := range playlist {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := wave2dPlain(m["title"], 240)
		mid := wave2dPlain(m["mediaid"], 32)
		if title == "" && mid == "" {
			continue
		}
		if title == "" {
			title = "JW Media " + mid
		}
		if topTitle == "" {
			topTitle = title
		}
		if topDesc == "" {
			topDesc = wave2dPlain(m["description"], 1000)
		}
		pubDate := wave2dUnixToISO(m["pubdate"])
		if firstPub == "" {
			firstPub = pubDate
		}
		durSec, hasDur := jsonValueToFloat(m["duration"])
		durStr := ""
		if hasDur && durSec > 0 {
			durStr = wave2dFormatDurationSeconds(durSec)
		}
		linkURL := wave2dValidHTTPS(wave2dPlain(m["link"], 400))
		if linkURL != "" {
			links = append(links, linkURL)
		}
		if len(recs) >= wave2dMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "jwplayer",
			"title":  title,
		}
		if mid != "" {
			rec["mediaId"] = mid
		}
		if durStr != "" {
			rec["duration"] = durStr
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if linkURL != "" {
			rec["url"] = linkURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dFirstNonEmpty(mid, "-"), wave2dFirstNonEmpty(durStr, "-"), wave2dFirstNonEmpty(pubDate, "-")})
	}
	if topTitle == "" {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(topTitle))
	if topDesc != "" {
		blocks = append(blocks, topDesc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Title", "Media ID", "Duration", "Published"}, rows))
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "jwplayer",
			"title":  topTitle,
		})
	}
	total := len(playlist)
	if total < len(recs) {
		total = len(recs)
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         topTitle,
		Description:   sliceRunesMax(topDesc, 300),
		PublishedTime: firstPub,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dIntPtr(total),
		Returned:      wave2dIntPtr(len(recs)),
		Truncated:     wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #161 Twitch & Kick JSON ─────────────────────────────────────────────────────────────────────

func wave2dFormatTwitchKickJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Kick v2 channel object (`slug`, `user`, `livestream`, `followers_count`)
	if slug := wave2dPlain(obj["slug"], 120); slug != "" {
		if _, hasUser := obj["user"]; hasUser || obj["followers_count"] != nil || obj["chatroom"] != nil {
			displayName := slug
			bio := ""
			if u, okU := obj["user"].(map[string]any); okU {
				displayName = wave2dFirstNonEmpty(wave2dPlain(u["username"], 120), slug)
				bio = wave2dPlain(u["bio"], 800)
			}
			channelURL := "https://kick.com/" + slug
			var bullets []string
			bullets = append(bullets, "- **Platform**: Kick")
			bullets = append(bullets, "- **Channel**: `"+slug+"`")
			if fc, okFC := jsonValueToFloat(obj["followers_count"]); okFC && fc >= 0 {
				bullets = append(bullets, fmt.Sprintf("- **Followers**: %d", int(fc)))
			}
			streamTitle := ""
			if ls, okLS := obj["livestream"].(map[string]any); okLS && ls != nil {
				streamTitle = wave2dPlain(ls["session_title"], 240)
				if streamTitle != "" {
					bullets = append(bullets, "- **Live Stream**: "+escapeDeclMarkdownBrackets(streamTitle))
				}
				if vc, okVC := jsonValueToFloat(ls["viewer_count"]); okVC && vc >= 0 {
					bullets = append(bullets, fmt.Sprintf("- **Viewers**: %d", int(vc)))
				}
			}
			bullets = append(bullets, "- **URL**: "+channelURL)

			var blocks []string
			blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(displayName))
			blocks = append(blocks, strings.Join(bullets, "\n"))
			if bio != "" {
				blocks = append(blocks, bio)
			}
			rec := map[string]any{
				"source":   "twitch-kick",
				"platform": "kick",
				"slug":     slug,
				"name":     displayName,
				"url":      channelURL,
			}
			if streamTitle != "" {
				rec["streamTitle"] = streamTitle
			}
			return &DeclarativeFormattedDoc{
				Title:       displayName,
				Description: sliceRunesMax(bio, 300),
				Markdown:    strings.Join(blocks, "\n\n"),
				Links:       []string{channelURL},
				Records:     []map[string]any{rec},
				Total:       wave2dIntPtr(1),
				Returned:    wave2dIntPtr(1),
				Truncated:   wave2dBoolPtr(false),
			}, true
		}
	}

	// 2. Twitch Helix / Kick Public v1 (`data[]`)
	dataArr, okD := obj["data"].([]any)
	if !okD || len(dataArr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string

	for _, el := range dataArr {
		if len(recs) >= wave2dMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		name := wave2dFirstNonEmpty(
			wave2dPlain(m["display_name"], 160),
			wave2dPlain(m["user_name"], 160),
			wave2dPlain(m["broadcaster_name"], 160),
			wave2dPlain(m["slug"], 160),
			wave2dPlain(m["name"], 160),
		)
		title := wave2dFirstNonEmpty(
			wave2dPlain(m["title"], 240),
			wave2dPlain(m["stream_title"], 240),
			wave2dPlain(m["description"], 240),
			name,
		)
		if name == "" && title == "" {
			continue
		}
		idStr := wave2dFirstNonEmpty(wave2dPlain(m["id"], 48), wave2dPlain(m["broadcaster_user_id"], 48))
		game := wave2dFirstNonEmpty(wave2dPlain(m["game_name"], 120), wave2dPlain(m["category"], 120))
		login := wave2dFirstNonEmpty(wave2dPlain(m["login"], 100), wave2dPlain(m["user_login"], 100), wave2dPlain(m["slug"], 100))
		itemURL := wave2dValidHTTPS(wave2dPlain(m["url"], 400))
		if itemURL == "" && login != "" {
			if strings.Contains(strings.ToLower(origURL), "kick.com") {
				itemURL = "https://kick.com/" + login
			} else {
				itemURL = "https://www.twitch.tv/" + login
			}
		}
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{
			"source": "twitch-kick",
			"name":   wave2dFirstNonEmpty(name, login),
			"title":  title,
		}
		if idStr != "" {
			rec["id"] = idStr
		}
		if game != "" {
			rec["category"] = game
		}
		if vc, okVC := jsonValueToFloat(m["viewer_count"]); okVC && vc >= 0 {
			rec["viewerCount"] = int(vc)
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2dFirstNonEmpty(name, login, "-"), title, wave2dFirstNonEmpty(game, "-"), wave2dFirstNonEmpty(itemURL, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	heading := "Twitch / Kick Channels"
	if firstName := wave2dPlain(recs[0]["name"], 120); len(recs) == 1 && firstName != "" {
		heading = firstName
	}
	total := len(dataArr)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     heading,
		Markdown:  "# " + escapeDeclMarkdownBrackets(heading) + "\n\n" + formatDeclarativeGFMTable([]string{"Channel", "Title / Bio", "Category", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dIntPtr(total),
		Returned:  wave2dIntPtr(len(recs)),
		Truncated: wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #162 Rumble & Odysee JSON ───────────────────────────────────────────────────────────────────

func wave2dFormatRumbleOdyseeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Odysee LBRY JSON-RPC response (`result.value` or `result.items[]`)
	if resObj, okRes := obj["result"].(map[string]any); okRes {
		if items, okItems := resObj["items"].([]any); okItems && len(items) > 0 {
			var recs []map[string]any
			var rows [][]string
			var links []string
			for _, el := range items {
				if len(recs) >= wave2dMaxRecords {
					break
				}
				im, okIM := el.(map[string]any)
				if !okIM {
					continue
				}
				val, _ := im["value"].(map[string]any)
				title := wave2dFirstNonEmpty(wave2dPlain(val["title"], 240), wave2dPlain(im["name"], 160))
				if title == "" {
					continue
				}
				relTime := wave2dUnixToISO(val["release_time"])
				canURL := wave2dValidHTTPS(strings.Replace(wave2dPlain(im["canonical_url"], 300), "lbry://", "https://odysee.com/", 1))
				if canURL != "" {
					links = append(links, canURL)
				}
				rec := map[string]any{"source": "rumble-odysee", "title": title}
				if cid := wave2dPlain(im["claim_id"], 64); cid != "" {
					rec["claimId"] = cid
				}
				if relTime != "" {
					rec["publishedAt"] = relTime
				}
				if canURL != "" {
					rec["url"] = canURL
				}
				recs = append(recs, rec)
				rows = append(rows, []string{title, wave2dFirstNonEmpty(relTime, "-"), wave2dFirstNonEmpty(canURL, "-")})
			}
			if len(recs) > 0 {
				total := len(items)
				truncated := total > len(recs)
				return &DeclarativeFormattedDoc{
					Title:     "Odysee Claims",
					Markdown:  "# Odysee Claims\n\n" + formatDeclarativeGFMTable([]string{"Title", "Released", "URL"}, rows),
					Links:     links,
					Records:   recs,
					Total:     wave2dIntPtr(total),
					Returned:  wave2dIntPtr(len(recs)),
					Truncated: wave2dBoolPtr(truncated),
				}, true
			}
		}
		if val, okV := resObj["value"].(map[string]any); okV {
			title := wave2dPlain(val["title"], 280)
			if title != "" {
				desc := wave2dPlain(val["description"], 2000)
				relTime := wave2dUnixToISO(val["release_time"])
				var blocks []string
				blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
				if relTime != "" {
					blocks = append(blocks, "- **Published**: "+relTime)
				}
				if desc != "" {
					blocks = append(blocks, desc)
				}
				return &DeclarativeFormattedDoc{
					Title:         title,
					Description:   sliceRunesMax(desc, 300),
					PublishedTime: relTime,
					Markdown:      strings.Join(blocks, "\n\n"),
					Records:       []map[string]any{{"source": "rumble-odysee", "title": title}},
					Total:         wave2dIntPtr(1),
					Returned:      wave2dIntPtr(1),
					Truncated:     wave2dBoolPtr(false),
				}, true
			}
		}
	}

	// 2. Odysee oEmbed JSON
	title := wave2dPlain(obj["title"], 280)
	if title == "" {
		return nil, false
	}
	author := wave2dPlain(obj["author_name"], 160)
	authorURL := wave2dValidHTTPS(wave2dPlain(obj["author_url"], 400))
	thumbURL := wave2dValidHTTPS(wave2dPlain(obj["thumbnail_url"], 400))
	provider := wave2dPlain(obj["provider_name"], 80)

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if provider != "" {
		bullets = append(bullets, "- **Provider**: "+escapeDeclMarkdownBrackets(provider))
	}
	if author != "" {
		bullets = append(bullets, "- **Channel**: "+escapeDeclMarkdownBrackets(author))
	}
	if authorURL != "" {
		bullets = append(bullets, "- **Channel URL**: "+authorURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	if authorURL != "" {
		links = append(links, authorURL)
	}
	if thumbURL != "" {
		links = append(links, thumbURL)
	}
	rec := map[string]any{
		"source": "rumble-odysee",
		"title":  title,
	}
	if author != "" {
		rec["author"] = author
	}
	if authorURL != "" {
		rec["authorUrl"] = authorURL
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Author:    author,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dIntPtr(1),
		Returned:  wave2dIntPtr(1),
		Truncated: wave2dBoolPtr(false),
	}, true
}

// ── Shared Streaming RSS/Atom XML Formatter (#151, #153, #154, #155) ────────────────────────────

type wave2dFeedItem struct {
	title   string
	link    string
	pubDate string
	author  string
	summary string
}

func wave2dFormatFeedXML(rawXML string, origURL string, sourceID string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := asciiLowerExtractString(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<rss") && !strings.Contains(low, "<feed") && !strings.Contains(low, "<channel") && !strings.Contains(low, "<rdf:rdf") {
		return nil, false
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false

	var stack []string
	var channelTitle, channelLink, channelDesc string
	var items []wave2dFeedItem
	totalItems := 0
	var cur *wave2dFeedItem
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		tokens++
		if tokens > wave2dMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "item" || name == "entry" {
				cur = &wave2dFeedItem{}
			} else if cur != nil && name == "link" {
				if len(items) < wave2dMaxRecords {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
							cur.link = wave2dValidHTTPS(attr.Value)
						}
					}
				} else if cur.link == "" {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "href") && strings.TrimSpace(attr.Value) != "" {
							cur.link = "1"
							break
						}
					}
				}
			} else if cur == nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && channelLink == "" {
						channelLink = wave2dValidHTTPS(attr.Value)
					}
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if (name == "item" || name == "entry") && cur != nil {
				if cur.title != "" || cur.link != "" {
					totalItems++
					if len(items) < wave2dMaxRecords {
						items = append(items, *cur)
					}
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			curTag := stack[len(stack)-1]
			if cur != nil && len(items) >= wave2dMaxRecords {
				if (curTag == "title" || curTag == "link") && len(t) > 0 {
					txt := strings.TrimSpace(string(t))
					if txt != "" {
						if curTag == "title" && cur.title == "" {
							cur.title = "1"
						} else if curTag == "link" && cur.link == "" {
							cur.link = "1"
						}
					}
				}
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			if cur != nil {
				switch curTag {
				case "title":
					if cur.title == "" {
						cur.title = wave2dHTMLFragmentToPlain(txt, 280)
					}
				case "link":
					if cur.link == "" {
						cur.link = wave2dValidHTTPS(txt)
					}
				case "pubdate", "published", "updated", "date":
					if cur.pubDate == "" {
						cur.pubDate = wave2dNormalizeDate(txt)
					}
				case "creator", "contributor", "author", "name":
					if cur.author == "" {
						cur.author = SanitizeSchemaPlainField(txt, 140)
					}
				case "description", "summary", "encoded", "content":
					if cur.summary == "" {
						cur.summary = wave2dHTMLFragmentToPlain(txt, 300)
					}
				}
			} else {
				switch curTag {
				case "title":
					if channelTitle == "" {
						channelTitle = wave2dHTMLFragmentToPlain(txt, 240)
					}
				case "link":
					if channelLink == "" {
						channelLink = wave2dValidHTTPS(txt)
					}
				case "description", "subtitle":
					if channelDesc == "" {
						channelDesc = wave2dHTMLFragmentToPlain(txt, 400)
					}
				}
			}
		}
	}

	if len(items) == 0 {
		return nil, false
	}
	if channelTitle == "" {
		channelTitle = wave2dFirstNonEmpty(ExtractSlugTitleFromURL(origURL), sourceID+" Feed")
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	if channelLink != "" {
		links = append(links, channelLink)
	}
	for _, it := range items {
		if len(recs) >= wave2dMaxRecords {
			break
		}
		t := wave2dFirstNonEmpty(it.title, it.link)
		if t == "" {
			continue
		}
		rec := map[string]any{
			"source": sourceID,
			"title":  t,
		}
		if it.author != "" {
			rec["author"] = it.author
		}
		if it.pubDate != "" {
			rec["publishedAt"] = it.pubDate
		}
		if it.link != "" {
			rec["url"] = it.link
			links = append(links, it.link)
		}
		if it.summary != "" {
			rec["summary"] = it.summary
		}
		recs = append(recs, rec)
		rows = append(rows, []string{t, wave2dFirstNonEmpty(it.author, "-"), wave2dFirstNonEmpty(it.pubDate, "-"), wave2dFirstNonEmpty(it.link, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(channelTitle))
	if channelDesc != "" {
		blocks = append(blocks, channelDesc)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Title", "Author", "Published", "URL"}, rows))

	total := totalItems
	if total < len(recs) {
		total = len(recs)
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       channelTitle,
		Description: channelDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dIntPtr(total),
		Returned:    wave2dIntPtr(len(recs)),
		Truncated:   wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── Shared HTML Extraction Helpers & 16 HTML Modes ──────────────────────────────────────────────

func wave2dExtractNewsArticleLD(rawHTML string) (title, desc, author, pubDate, body string, found bool) {
	objs := ExtractJSONLDObjects(rawHTML, 50)
	for _, ld := range objs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if !strings.Contains(t, "article") && !strings.Contains(t, "blogposting") && !strings.Contains(t, "reportage") {
			continue
		}
		title = wave2dFirstNonEmpty(wave2dPlain(ld["headline"], 320), wave2dPlain(ld["name"], 320))
		if title == "" {
			continue
		}
		desc = wave2dPlain(ld["description"], 600)
		author = wave2dExtractAuthorLD(ld["author"])
		pubDate = wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(ld["datePublished"], 48), wave2dPlain(ld["dateModified"], 48)))
		body = wave2dPlain(ld["articleBody"], 12000)
		return title, desc, author, pubDate, body, true
	}
	return "", "", "", "", "", false
}

func wave2dExtractVideoLD(rawHTML string) (title, desc, author, pubDate, dur, contentURL string, found bool) {
	objs := ExtractJSONLDObjects(rawHTML, 50)
	for _, ld := range objs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if !strings.Contains(t, "videoobject") && !strings.Contains(t, "broadcastevent") {
			continue
		}
		title = wave2dFirstNonEmpty(wave2dPlain(ld["name"], 320), wave2dPlain(ld["headline"], 320))
		if title == "" {
			continue
		}
		desc = wave2dPlain(ld["description"], 1200)
		author = wave2dExtractAuthorLD(ld["author"])
		pubDate = wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(ld["uploadDate"], 48), wave2dPlain(ld["datePublished"], 48)))
		dur = wave2dPlain(ld["duration"], 48)
		contentURL = wave2dValidHTTPS(wave2dFirstNonEmpty(wave2dPlain(ld["contentUrl"], 400), wave2dPlain(ld["embedUrl"], 400)))
		return title, desc, author, pubDate, dur, contentURL, true
	}
	return "", "", "", "", "", "", false
}

func wave2dExtractAuthorLD(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 160)
	case map[string]any:
		return wave2dPlain(tv["name"], 160)
	case []any:
		var names []string
		for _, el := range tv {
			if len(names) >= 5 {
				break
			}
			if s := wave2dExtractAuthorLD(el); s != "" {
				names = append(names, s)
			}
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func wave2dBuildArticleHTMLResultWithDoc(rawHTML, baseURL, extractorID string, preDoc *HTMLDoc, bodySelectors ...string) *DeclarativePostFetchResult {
	ldTitle, ldDesc, ldAuthor, ldPub, ldBody, hasLD := wave2dExtractNewsArticleLD(rawHTML)

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			doc = preDoc
			return doc
		}
		doc = ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		return doc
	}

	selText := ""
	if !(hasLD && ldTitle != "" && len(ldBody) >= 200) {
		d := ensureDoc()
		for _, sel := range bodySelectors {
			if t := SanitizeSchemaPlainField(d.Text(sel), 12000); len(t) > len(selText) {
				selText = t
				if len(selText) >= 120 && sel != "article" && sel != "main" && sel != "section" && sel != "body" {
					break
				}
			}
		}
		if selText == "" && ldBody == "" {
			var paras []string
			for _, pNode := range d.Select("p", 40) {
				if t := SanitizeSchemaPlainField(pNode.Text(), 1500); t != "" {
					paras = append(paras, t)
				}
			}
			if len(paras) > 0 {
				selText = strings.Join(paras, "\n\n")
				if len(selText) > 12000 {
					selText = sliceRunesMax(selText, 12000)
				}
			}
		}
	}

	var headDoc *HTMLDoc
	ensureHeadOrDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			return preDoc
		}
		if headDoc == nil {
			head := wave2dHeadProbe(rawHTML, 64*1024)
			headDoc = ParseHTMLDoc(head, 64*1024)
		}
		return headDoc
	}

	title := ldTitle
	if title == "" {
		d := ensureDoc()
		title = wave2dFirstNonEmpty(
			SanitizeSchemaPlainField(d.Text("h1"), 320),
			SanitizeSchemaPlainField(d.AttrOf(`meta[property="og:title"]`, "content"), 320),
			SanitizeSchemaPlainField(d.Text("title"), 320),
			ExtractSlugTitleFromURL(baseURL),
		)
	}
	if title == "" {
		return nil
	}
	if wave2dRxNotFoundTitle.MatchString(title) || wave2dRxMaintTitle.MatchString(title) || wave2dRxErrorTitle.MatchString(title) {
		return nil
	}
	author := ldAuthor
	if author == "" {
		author = SanitizeSchemaPlainField(ensureHeadOrDoc().AttrOf(`meta[name="author"]`, "content"), 160)
	}
	pubDate := ldPub
	if pubDate == "" {
		pubDate = wave2dNormalizeDate(ensureHeadOrDoc().AttrOf(`meta[property="article:published_time"]`, "content"))
	}
	desc := ldDesc
	if desc == "" {
		hd := ensureHeadOrDoc()
		desc = wave2dFirstNonEmpty(
			SanitizeSchemaPlainField(hd.AttrOf(`meta[property="og:description"]`, "content"), 500),
			SanitizeSchemaPlainField(hd.AttrOf(`meta[name="description"]`, "content"), 500),
		)
	}
	body := wave2dFirstNonEmpty(selText, ldBody, desc)
	if ldBody != "" && (len(ldBody) > len(selText) || strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(selText, "# ")), title)) {
		body = ldBody
	}
	if !hasLD && strings.TrimSpace(body) == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if body != "" {
		blocks = append(blocks, body)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records: []map[string]any{
			{
				"source": extractorID,
				"title":  title,
				"url":    baseURL,
			},
		},
		Total:     wave2dIntPtr(1),
		Returned:  wave2dIntPtr(1),
		Truncated: wave2dBoolPtr(false),
	}
}

func wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID string, bodySelectors ...string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResultWithDoc(rawHTML, baseURL, extractorID, nil, bodySelectors...)
}

func wave2dRunBrightspotHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if !wave2dHostMatchesAny(host, "latimes.com", "news.byu.edu") {
		probe := wave2dPrefixProbe(rawHTML, 256*1024)
		if !containsAnyFoldASCIIExtract(probe,
			"brightspotcdn.",
			"brightspot.cached",
			"bspcontentuuid",
			"bsp-",
			"richtextarticlebody",
			"richtextstorybody",
			"page-headline",
		) {
			return nil
		}
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".RichTextArticleBody", ".RichTextStoryBody", "article", "main")
}

func wave2dRunGannettHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := wave2dPrefixProbe(rawHTML, 64*1024)
	if wave2dContainsASCIIFold(probe, "access restricted") || wave2dContainsASCIIFold(probe, "unable to allow access") {
		return nil
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".gnt_ar_b", "article", "main")
}

func wave2dRunWPVipNewspackHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := wave2dPrefixProbe(rawHTML, 128*1024)
	// Never hijack WooCommerce storefronts (avoid matching Jetpack analytics identifiers like jetpack-woocommerce-stats).
	if wave2dContainsASCIIFold(probe, "woocommerce-page") ||
		wave2dContainsASCIIFold(probe, `class="woocommerce`) ||
		wave2dContainsASCIIFold(probe, "/wp-content/plugins/woocommerce/") ||
		wave2dContainsASCIIFold(probe, `content="woocommerce`) ||
		wave2dContainsASCIIFold(probe, "wc-block") ||
		wave2dContainsASCIIFold(probe, "/wp-json/wc/") {
		return nil
	}
	// Require explicit Newspack / WordPress VIP markers or claimed newsroom hosts so standard WordPress blogs stay on Tier 1B wordpress-rest.
	if !wave2dHostMatchesAny(host, "calmatters.org", "missionlocal.org", "berkeleyside.org") &&
		!wave2dContainsASCIIFold(probe, "newspack-") &&
		!wave2dContainsASCIIFold(probe, "newspack_") &&
		!wave2dContainsASCIIFold(probe, "wpcomvip") &&
		!wave2dContainsASCIIFold(probe, "automattic.com/vip") &&
		!wave2dContainsASCIIFold(probe, "wp-vip") {
		return nil
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".entry-content", ".newspack-post", "article", "main")
}

func wave2dRunNYTHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, `section[name="articleBody"]`, ".StoryBodyCompanionColumn", "article", "main")
}

func wave2dRunNprPbsHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if strings.EqualFold(host, "text.npr.org") {
		return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".story-text", ".paragraphs-container", "main", "body")
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".storytext", ".body-text", "article", "main")
}

func wave2dRunAPNewsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".RichTextStoryBody", "article", "main")
}

func wave2dRunMediumHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if !wave2dHostMatchesAny(host, "medium.com") {
		// Inspect only <head> metadata and Medium runtime CDN signals; NEVER match outbound medium.com/ hyperlinks in body/footer.
		head := wave2dHeadProbe(rawHTML, 128*1024)
		if !wave2dHasMediumMetaTag(head) &&
			!wave2dContainsASCIIFold(head, "cdn-client.medium.com") &&
			!wave2dContainsASCIIFold(head, "glyph.medium.com") {
			return nil
		}
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "section", "main")
}

func wave2dRunNewsletterArchivesHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	isPlatform := wave2dHostMatchesAny(host, "ghost.org", "buttondown.com", "beehiiv.com", "ghost.io", "ck.page", "kit.com")
	if !isPlatform {
		probe := wave2dPrefixProbe(rawHTML, 128*1024)
		isPlatform = wave2dContainsASCIIFold(probe, "media.beehiiv.com") ||
			wave2dContainsASCIIFold(probe, "beehiivusercontent.com") ||
			wave2dContainsASCIIFold(probe, `name="generator" content="ghost`) ||
			wave2dContainsASCIIFold(probe, "storage.ghost.io") ||
			wave2dContainsASCIIFold(probe, "gh-content") ||
			wave2dContainsASCIIFold(probe, `name="generator" content="buttondown"`) ||
			wave2dContainsASCIIFold(probe, "static-assets.buttondown.com") ||
			wave2dContainsASCIIFold(probe, "convertkit.com") ||
			wave2dContainsASCIIFold(probe, "ck.page")
	}
	if !isPlatform {
		return nil
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".gh-content", ".post-content", ".newsletter-body", "article", "main")
}

func wave2dRunNewswireHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".release-body", ".bw-release-story", ".article-body", "article", "main")
}

func wave2dRunApplePodcastsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, author, desc, feedURL, pubDate, genre string
	var recs []map[string]any
	var rows [][]string

	var showLD, ssd string
	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dMaxHTMLBytes, func(attrStr, inner string) bool {
		if showLD == "" && wave2dContainsASCIIFold(attrStr, "schema:show") {
			showLD = strings.TrimSpace(inner)
		} else if ssd == "" && wave2dContainsASCIIFold(attrStr, "serialized-server-data") {
			ssd = strings.TrimSpace(inner)
		}
		return showLD == "" || ssd == ""
	})

	// 1. Parse <script id="schema:show" type="application/ld+json">
	if showLD != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(showLD)); ok {
			if m, okM := parsed.(map[string]any); okM {
				title = wave2dPlain(m["name"], 280)
				desc = wave2dPlain(m["description"], 1200)
				author = wave2dExtractAuthorLD(m["author"])
				if author == "" {
					author = wave2dExtractAuthorLD(m["publisher"])
				}
				genre = wave2dPlain(m["genre"], 80)
				if eps, okE := m["workExample"].([]any); okE {
					for _, el := range eps {
						if len(recs) >= wave2dMaxRecords {
							break
						}
						em, okEM := el.(map[string]any)
						if !okEM {
							continue
						}
						epTitle := wave2dPlain(em["name"], 220)
						if epTitle == "" {
							continue
						}
						epDate := wave2dNormalizeDate(wave2dPlain(em["datePublished"], 48))
						epURL := wave2dValidHTTPS(wave2dPlain(em["url"], 400))
						recs = append(recs, map[string]any{
							"source":      extractorID,
							"title":       epTitle,
							"publishedAt": epDate,
							"url":         epURL,
						})
						rows = append(rows, []string{epTitle, wave2dFirstNonEmpty(epDate, "-"), wave2dFirstNonEmpty(epURL, "-")})
					}
				}
			}
		}
	}

	// 2. Fast linear extraction on <script id="serialized-server-data"> before full JSON tree decode.
	if ssd != "" {
		if feedURL == "" {
			if fu := wave2dValidHTTPS(wave2dExtractJSONStringAfterKey(ssd, `"feedUrl"`)); fu != "" {
				feedURL = fu
			}
		}
		if title == "" {
			if t := SanitizeSchemaPlainField(wave2dExtractJSONStringAfterKey(ssd, `"title"`), 280); t != "" {
				title = t
			}
		}
		if author == "" {
			if a := SanitizeSchemaPlainField(wave2dExtractJSONStringAfterKey(ssd, `"artistName"`), 160); a != "" {
				author = a
			}
		}
		if feedURL == "" && title == "" && len(ssd) <= 128*1024 {
			if parsed, ok := decodeJSONWithNumbers([]byte(ssd)); ok {
				var scan func(v any, depth int)
				scan = func(v any, depth int) {
					if depth > 10 {
						return
					}
					switch tv := v.(type) {
					case map[string]any:
						if feedURL == "" {
							if fu := wave2dValidHTTPS(wave2dPlain(tv["feedUrl"], 400)); fu != "" {
								feedURL = fu
							}
						}
						if title == "" {
							if t := wave2dPlain(tv["title"], 280); t != "" {
								title = t
							}
						}
						if author == "" {
							if a := wave2dPlain(tv["artistName"], 160); a != "" {
								author = a
							}
						}
						for _, child := range tv {
							scan(child, depth+1)
						}
					case []any:
						for i, child := range tv {
							if i >= 20 {
								break
							}
							scan(child, depth+1)
						}
					}
				}
				scan(parsed, 0)
			}
		}
	}

	if title == "" {
		for _, ld := range ExtractJSONLDObjects(rawHTML, 25) {
			t := strings.ToLower(jsonScalarToString(ld["@type"]))
			if strings.Contains(t, "podcast") || strings.Contains(t, "creativeworkseries") {
				title = wave2dPlain(ld["name"], 280)
				if desc == "" {
					desc = wave2dPlain(ld["description"], 1200)
				}
				if author == "" {
					author = wave2dExtractAuthorLD(ld["author"])
				}
				break
			}
		}
	}
	if title == "" {
		doc := ParseHTMLDoc(wave2dHeadProbe(rawHTML, 128*1024), 128*1024)
		title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("title"),
		), 280)
	}
	if title == "" || wave2dRxNotFoundTitle.MatchString(title) {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(author))
	}
	if genre != "" {
		bullets = append(bullets, "- **Genre**: "+escapeDeclMarkdownBrackets(genre))
	}
	if feedURL != "" {
		bullets = append(bullets, "- **Feed URL**: "+feedURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Episodes\n\n"+formatDeclarativeGFMTable([]string{"Episode", "Published", "URL"}, rows))
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": extractorID, "title": title, "url": baseURL}
		if feedURL != "" {
			rec["feedUrl"] = feedURL
		}
		recs = append(recs, rec)
	}
	var links []string
	if feedURL != "" {
		links = append(links, feedURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dIntPtr(len(recs)),
		Returned:      wave2dIntPtr(len(recs)),
		Truncated:     wave2dBoolPtr(false),
	}
}

func wave2dRunVideoHTML(rawHTML, baseURL, extractorID, fallbackPrefix string) *DeclarativePostFetchResult {
	return wave2dRunVideoHTMLWithDoc(rawHTML, baseURL, extractorID, fallbackPrefix, nil)
}

func wave2dRunVideoHTMLWithDoc(rawHTML, baseURL, extractorID, fallbackPrefix string, preDoc *HTMLDoc) *DeclarativePostFetchResult {
	title, desc, author, pubDate, dur, contentURL, hasLD := wave2dExtractVideoLD(rawHTML)
	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			doc = preDoc
			return doc
		}
		doc = ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		return doc
	}
	if title == "" {
		d := ensureDoc()
		title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			d.AttrOf(`meta[property="og:title"]`, "content"),
			d.Text("h1"),
			d.Text("title"),
			ExtractSlugTitleFromURL(baseURL),
		), 280)
	}
	if title == "" || wave2dRxNotFoundTitle.MatchString(title) {
		return nil
	}
	if desc == "" {
		var metaDoc *HTMLDoc
		if doc != nil {
			metaDoc = doc
		} else if preDoc != nil {
			metaDoc = preDoc
		} else {
			head := wave2dHeadProbe(rawHTML, 64*1024)
			metaDoc = ParseHTMLDoc(head, 64*1024)
		}
		desc = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			metaDoc.AttrOf(`meta[property="og:description"]`, "content"),
			metaDoc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	bodyFallback := ""
	if !hasLD && desc == "" {
		d := ensureDoc()
		bodyFallback = SanitizeSchemaPlainField(wave2dFirstNonEmpty(d.Text("article"), d.Text("main")), 4000)
	}
	if !hasLD && desc == "" && bodyFallback == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if dur != "" {
		bullets = append(bullets, "- **Duration**: "+escapeDeclMarkdownBrackets(dur))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if contentURL != "" {
		bullets = append(bullets, "- **Media URL**: "+contentURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	} else if bodyFallback != "" {
		blocks = append(blocks, bodyFallback)
	}
	var links []string
	if contentURL != "" {
		links = append(links, contentURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{
			{
				"source": extractorID,
				"title":  title,
				"url":    baseURL,
			},
		},
		Total:     wave2dIntPtr(1),
		Returned:  wave2dIntPtr(1),
		Truncated: wave2dBoolPtr(false),
	}
}

func wave2dRunWistiaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave2dContainsASCIIFold(wave2dPrefixProbe(rawHTML, 64*1024), "sign in to your wistia account") {
		return nil
	}
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Wistia Video"); res != nil {
		return res
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "main")
}

func wave2dRunBrightcoveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
	accountID := SanitizeSchemaPlainField(doc.AttrOf("video-js", "data-account"), 32)
	videoID := SanitizeSchemaPlainField(doc.AttrOf("video-js", "data-video-id"), 64)
	if videoID == "" {
		if u, err := url.Parse(baseURL); err == nil {
			videoID = SanitizeSchemaPlainField(u.Query().Get("videoId"), 64)
		}
	}
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Brightcove Video"); res != nil {
		var extras []string
		if videoID != "" && !strings.Contains(res.Markdown, videoID) {
			extras = append(extras, "- **Video ID**: `"+videoID+"`")
		}
		if accountID != "" && !strings.Contains(res.Markdown, accountID) {
			extras = append(extras, "- **Account ID**: `"+accountID+"`")
		}
		if len(extras) > 0 {
			res.Markdown = res.Markdown + "\n\n" + strings.Join(extras, "\n")
		}
		if len(res.Records) > 0 {
			if videoID != "" {
				res.Records[0]["videoId"] = videoID
			}
			if accountID != "" {
				res.Records[0]["accountId"] = accountID
			}
		}
		return res
	}
	title := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("h1"),
		doc.Text("title"),
	), 240)
	if title == "" && videoID == "" {
		return nil
	}
	if title == "" {
		title = "Brightcove Player " + videoID
	}
	desc := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 500)
	var bullets []string
	if videoID != "" {
		bullets = append(bullets, "- **Video ID**: `"+videoID+"`")
	}
	if accountID != "" {
		bullets = append(bullets, "- **Account ID**: `"+accountID+"`")
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	rec := map[string]any{"source": extractorID, "title": title, "url": baseURL}
	if videoID != "" {
		rec["videoId"] = videoID
	}
	if accountID != "" {
		rec["accountId"] = accountID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
		Total:       wave2dIntPtr(1),
		Returned:    wave2dIntPtr(1),
		Truncated:   wave2dBoolPtr(false),
	}
}

func wave2dRunTwitchKickHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Twitch / Kick"); res != nil {
		return res
	}
	headDoc := ParseHTMLDoc(wave2dHeadProbe(rawHTML, 64*1024), 64*1024)
	title := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		headDoc.AttrOf(`meta[property="og:title"]`, "content"),
		headDoc.Text("title"),
	), 240)
	desc := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		headDoc.AttrOf(`meta[property="og:description"]`, "content"),
		headDoc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	if title == "" || desc == "" {
		doc := ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		if title == "" {
			title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(doc.Text("h1"), title), 240)
		}
		if title == "" || (desc == "" && len(strings.TrimSpace(doc.Text("main"))) < 20) {
			return nil
		}
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dIntPtr(1),
		Returned:    wave2dIntPtr(1),
		Truncated:   wave2dBoolPtr(false),
	}
}

func wave2dRunRumbleOdyseeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Rumble / Odysee"); res != nil {
		return res
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "main")
}
