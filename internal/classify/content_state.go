package classify

import (
	"encoding/json"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxHTMLScanCharsCSGo = 2 * 1024 * 1024

// WAFChallengeInput provides HTTP response metadata, HTML, and extracted text/Markdown to ClassifyWAFAndChallengeFull.
type WAFChallengeInput struct {
	Status      int               `json:"status"`
	Headers     map[string]string `json:"headers,omitempty"`
	RawHTML     string            `json:"rawHtml,omitempty"`
	URL         string            `json:"url,omitempty"`
	Title       string            `json:"title,omitempty"`
	VisibleText string            `json:"visibleText,omitempty"`
	Markdown    string            `json:"markdown,omitempty"`
}

// IframeScanResult reports external or ATS/widget iframes discovered in an HTML document.
type IframeScanResult struct {
	HasExternalIframe bool     `json:"hasExternalIframe"`
	IsIcims           bool     `json:"isIcims,omitempty"`
	WidgetHosts       []string `json:"widgetHosts,omitempty"`
	IframeSrcs        []string `json:"iframeSrcs,omitempty"`
}

// ContentStateInput provides full context for ClassifyContentStateFull.
type ContentStateInput struct {
	Status       int    `json:"status"`
	URL          string `json:"url,omitempty"`
	FinalURL     string `json:"finalUrl,omitempty"`
	Title        string `json:"title,omitempty"`
	Markdown     string `json:"markdown"`
	RawHTML      string `json:"rawHtml,omitempty"`
	ValidThrough string `json:"validThrough,omitempty"`
	Rendered     bool   `json:"rendered,omitempty"`
	NowMs        int64  `json:"nowMs,omitempty"`
}

// ContentStateResult describes the semantic availability state of a scraped 2xx page (`R4`).
type ContentStateResult struct {
	State      string  `json:"state"`
	Reason     string  `json:"reason,omitempty"`
	Confidence float64 `json:"confidence"`
}

// BlockedRefinement holds normalized machine-readable block reasons and caller guidance (`waf.ts:refineBlockedInfo`).
type BlockedRefinement struct {
	Reason       string `json:"reason,omitempty"`
	Host         string `json:"host,omitempty"`
	Category     string `json:"category,omitempty"`
	Vendor       string `json:"vendor,omitempty"`
	Retryable    bool   `json:"retryable"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
	Message      string `json:"message,omitempty"`
	Suggestion   string `json:"suggestion,omitempty"`
}

var (
	reNamedEntitiesCSGo             = newLazyRegexp(`(?i)&[a-z0-9#]+;`)
	reRichSchemaInnerCSGo           = newLazyRegexp(`(?is)"@type"\s*:\s*(?:\[[^\]]{0,400})?["'](?:Article|TechArticle|NewsArticle|BlogPosting|ScholarlyArticle|JobPosting|Product|SoftwareSourceCode|FAQPage|APIReference)["']`)
	reJSONLDAttrCSGo                = newLazyRegexp(`(?i)\btype\s*=\s*["']application/ld(?:\+|&#x2b;|&#43;)json["']`)
	reDataScriptAttrCSGo            = newLazyRegexp(`(?i)\b(?:type\s*=\s*["']application/(?:ld(?:\+|&#x2b;|&#43;))?json["']|id\s*=\s*["']__(?:NEXT|NUXT)_DATA__["'])`)
	reProseLeakBlocksCSGo           = newLazyRegexp(`(?is)<(?:script|style|noscript|template)\b[^>]*>.*?</(?:script|style|noscript|template)>`)
	reHeadBlockCSGo                 = newLazyRegexp(`(?is)<head\b[^>]*>.*?</head>`)
	reH1BlockCSGo                   = newLazyRegexp(`(?is)<h1\b[^>]*>(.*?)</h1>`)
	reMarkdownH1CSGo                = newLazyRegexp(`^(?:\s*\r?\n)*[ \t]{0,3}#{1,2}[ \t]+([^\r\n]{1,200})`)
	reCloudflareTitleFullCSGo       = newLazyRegexp(`(?i)^(?:just a moment\.{0,3}|attention required!\s*\|\s*cloudflare|ddos-guard|checking your browser)$`)
	reGenericChallengeTitleFullCSGo = newLazyRegexp(`(?i)^(?:verify you are human|human verification|pardon our interruption|access to this page has been denied|bot verification|security check|vercel security checkpoint)$`)
	reAkamaiRefFullCSGo             = newLazyRegexp(`(?i)reference\s*#18\.[0-9a-f]{4,}\.[0-9]{6,}`)
	reHashcashConfigAssignCSGo      = newLazyRegexp(`(?i)(?:window\.|\b(?:var|let|const)\s+)hashcash_config\b|\bhashcash_config\s*=`)

	reNonContentIframeHostCSGo      = newLazyRegexp(`(?i)(?:googletagmanager\.com|doubleclick\.net|googlesyndication\.com|google-analytics\.com|facebook\.com/tr|challenges\.cloudflare\.com|recaptcha|hcaptcha|captcha-delivery\.com|_incapsula_resource|js\.stripe\.com|newrelic\.com|demdex\.net)`)
	reIframeSkipSchemeCSGo          = newLazyRegexp(`(?i)^(?:about:blank|javascript:|data:)`)
	reIframeSrcValidCSGo            = newLazyRegexp(`(?i)^(?:https?://|//|/[A-Za-z0-9_.-])`)
	reHiddenStyleCSGo               = newLazyRegexp(`(?i)(?:display\s*:\s*none|visibility\s*:\s*hidden)`)
	reHiddenBoolAttrCSGo            = newLazyRegexp(`(?i)(?:^|\s)hidden(?:\s*=\s*(?:""|''|"true"|'true'|"hidden"|'hidden'|true|hidden))?(?:\s|$)`)
	reSimpleTagAttrCSGo             = newLazyRegexp(`([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*(?:=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	reWidgetSameHostHintCSGo        = newLazyRegexp(`(?i)(?:icims|in_iframe|embed|widget|greenhouse|lever|ashby|workday|smartrecruiters|bamboohr|workable|recruitee|jobvite|taleo)`)
	reEmptyItemListingContainerCSGo = newLazyRegexp(`(?is)<div\b[^>]*\bid\s*=\s*["']item-listing-container["'][^>]*>\s*</div>`)

	reClosedPostingCSGo            = newLazyRegexp(`(?i)\b(?:this\s+(?:job|position|role|posting)\s+(?:is\s+no\s+longer|has\s+been\s+(?:filled|closed))|(?:this\s+)?job\s+board\s+(?:is\s+(?:currently\s+)?(?:disabled|unavailable)|does\s+not\s+exist)|no\s+longer\s+accepting\s+applications|position\s+has\s+been\s+filled|job\s+is\s+no\s+longer\s+(?:open|available|active)|sorry,\s*this\s+job\s+(?:opening\s+)?is\s+closed)\b`)
	reSoft404H1CSGo                = newLazyRegexp(`(?m)^#\s+([^\n]+)`)
	reNotFoundHeadingCSGo          = newLazyRegexp(`(?i)\b(?:404\b|(?:page|job|post(?:ing)?|plugin|module|extension)\s+not\s+found|item\s+not\s+available|couldn['’]t\s+find\s+(?:that|this)\s+page|page\s+doesn['’]t\s+exist|this\s+posting\s+has\s+been\s+(?:deleted|removed)|invalid\s+as(?:\s+specified)?|not\s+a\s+valid\s+asn)\b`)
	reNotFound404StatusHeadingCSGo = newLazyRegexp(`(?i)\bnot\s+found\b`)
	reUnambiguousErrorTitleCSGo    = newLazyRegexp(`(?i)^(?:(?:error\s+)?404(?:\s*[-:|–—]\s*.*)?|(?:error\s+)?404\s*(?:page\s+)?not\s+found(?:\s*[-:|–—]\s*.*)?|page\s+not\s+found(?:\s*[-:|–—]\s*.*)?|not\s+found(?:\s*[-:|–—]\s*.*)?)$`)
	reNotFoundBodyCSGo             = newLazyRegexp(`(?i)\b(?:the\s+page\s+you\s+(?:requested|are\s+looking\s+for)\s+(?:could\s+not\s+be\s+found|does\s+not\s+exist)|error\s+404|we\s+can['’]t\s+seem\s+to\s+find\s+the\s+page|this\s+item\s+is\s+no\s+longer\s+available|this\s+posting\s+has\s+been\s+(?:deleted|removed)|invalid\s+as(?:\s+specified)?|not\s+a\s+valid\s+asn)\b`)
	reForumStatusSoft404CSGo       = newLazyRegexp(`(?is)(?:\bvbulletin\s+message\b.{0,200}?\b(?:no|invalid)\s+(?:thread|forum|post)\s+specified\b|\bthe\s+discussion\s+you\s+requested\s+could\s+not\s+be\s+found\b)`)
	reStatusPageNotFoundJSONCSGo   = newLazyRegexp(`(?is)"error"\s*:\s*"status page not found"`)
	reMetaErrorPageDescCSGo        = newLazyRegexp(`(?is)<meta\b[^>]*\bcontent\s*=\s*["'][^"']{0,200}\berror\s+page\b[^"']*["']`)
	reGenericErrorHeadingCSGo      = newLazyRegexp(`(?i)\b(?:an\s+error\s+(?:has\s+)?occurred|error\s+page)\b`)
	reLoginGateHeadingCSGo         = newLazyRegexp(`(?i)^(?:sign\s+in|log\s*in|authentication\s+required|members\s+only)(?:\s+to\s+(?:your\s+)?\S+(?:\s+\S+){0,4}|\s*[-|–]\s*.*)?$`)
	// Present-tense site maintenance notice. The subject must be the site/service itself (or "we"), so news about a
	// bridge or road "down for maintenance" and how-to maintenance articles do not match; future-tense notices
	// ("will undergo maintenance on Saturday") never match because a present-tense verb is required.
	reMaintenanceStatusCSGo     = newLazyRegexp(`(?i)(?:\b(?:(?:this|our|the)\s+)?(?:site|website|web\s+site|page|service|store|shop|app|application|server|platform|portal|repository|catalog)(?:\s+(?:is|are))?|\bwe['’]re|\bwe\s+are)\s+(?:currently\s+)?(?:(?:down\s+for|undergoing|under)\s+(?:some\s+)?(?:scheduled\s+|planned\s+)?maintenance\b|temporarily\s+unavailable\b)|\bbe\s+right\s+back\b`)
	reMaintenance503MarkersCSGo = newLazyRegexp(`(?i)\b(?:scheduled\s+maintenance|down\s+for\s+maintenance|under\s+maintenance|undergoing\s+(?:scheduled\s+|planned\s+)?maintenance|service\s+unavailable|temporarily\s+unavailable)\b`)
	reAccessRestricted402CSGo   = newLazyRegexp(`(?i)\b(?:access\s+restricted|unable\s+to\s+allow\s+access|payment\s+required)\b`)
	reMaintenanceRetryCSGo      = newLazyRegexp(`(?i)\b(?:check\s+back|try\s+again|back\s+(?:soon|shortly|online)|return\s+shortly)\b`)
	reLoginGateCopyCSGo         = newLazyRegexp(`(?i)\b(?:sign\s+in\s+to\s+(?:view|read|continue|access|download|bid)|log\s*in\s+to\s+(?:view|read|continue|access|download|bid)|register\s+to\s+download|must\s+be\s+logged\s+in|login\s+required|please\s+(?:sign|log)\s+in\s+to\s+continue|create\s+a\s+free\s+account\s+to\s+continue\s+reading)\b`)

	reDNSNotFoundCSGo            = newLazyRegexp(`(?i)\b(?:enotfound|nxdomain|dns_not_found|eai_noname)\b|no such host|name or service not known|nodename nor servname provided|domain does not exist`)
	reSchemeDowngradeCSGo        = newLazyRegexp(`(?is)(?:scheme_downgrade|https?-to-http|scheme\s+downgrade|(?:disallowed_url|redirect).{0,140}?(?:only\s+https://|scheme\s+must\s+be\s+https|to\s+http://))`)
	reSSRFBlockedCSGo            = newLazyRegexp(`(?is)\b(?:blocked_ssrf|ssrf)\b|forbidden\s+redirect\s+target.{0,80}?internal|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)`)
	reRobotsUnreachableCSGo      = newLazyRegexp(`(?is)robots\.txt.{0,180}?(?:unreachable|timed out|returned http (?:5\d\d|429)|budget exhausted|redirect failed|unexpected http)`)
	reRobots429CSGo              = newLazyRegexp(`(?is)robots\.txt.{0,180}?returned (?:unexpected )?http 429\b`)
	reContentSignalCSGo          = newLazyRegexp(`(?i)content-signal|ai-input\s*=\s*no`)
	reDisallowsPathInRobotsCSGo  = newLazyRegexp(`(?i)disallows\s+this\s+path\s+in\s+robots\.txt`)
	reAggregatorSugCSGo          = newLazyRegexp(`(?i)aggregator|go\s+directly\s+to\s+the\s+employer|board\s+instead\s+of\s+job\s+boards`)
	reBlockedAggregatorHostCSGo  = newLazyRegexp(`(?i)(?:^|\.)(?:linkedin\.com|indeed\.com|dice\.com|startup\.jobs|glassdoor\.com|ziprecruiter\.com)$`)
	reSmartRecruitersAPIHostCSGo = newLazyRegexp(`(?i)^api\.smartrecruiters\.com$`)
	rePyPIJSONPathCSGo           = newLazyRegexp(`(?i)/json/?$`)
	reJSRedirectShellCSGo        = newLazyRegexp(`(?is)(?:window|document|self|top)?\.?location(?:\.href)?\s*=\s*["']([^"']{1,500})["']|location\.replace\(\s*["']([^"']{1,500})["']\s*\)`)
	reEmptyAppRootCSGo           = newLazyRegexp(`(?is)<app-root\b[^>]*>\s*</app-root>`)
	reEmptyDivAppIDCSGo          = newLazyRegexp(`(?is)<div\b[^>]*\bid\s*=\s*["']application["'][^>]*>\s*</div>`)
)

// SPA shell container ids probed by ClassifyContentState's empty-shell heuristic.
const (
	spaIDRoot = 1 << iota
	spaIDApp
	spaIDSiteContainer
	spaIDRecapp
	spaIDPortalSprawlLoader
	spaIDNext
	spaIDNuxt
	spaIDMain
	spaIDApplication
	spaIDCrPortalTitle
	spaIDMount00
)

var spaShellIDBitsCSGo = map[string]int{
	"root": spaIDRoot, "app": spaIDApp, "site-container": spaIDSiteContainer, "recapp": spaIDRecapp,
	"portal-sprawl-loader": spaIDPortalSprawlLoader, "__next": spaIDNext, "__nuxt": spaIDNuxt, "main": spaIDMain,
	"application": spaIDApplication, "cr-portal-title": spaIDCrPortalTitle, "mount_0_0": spaIDMount00,
}

// spaShellIDsCSGo reports which SPA shell ids occur in lowerHTML, in one pass. A bit is set exactly when the substring
// id="<value>" or id='<value>' occurs, the same test as one strings.Contains per id and quote style (an id= followed by
// a quote, the value and the same quote), without rescanning the whole document for each of the 22 probes.
func spaShellIDsCSGo(lowerHTML string) int {
	found := 0
	for pos := 0; ; {
		rel := strings.Index(lowerHTML[pos:], "id=")
		if rel < 0 {
			return found
		}
		at := pos + rel + 3
		pos = pos + rel + 1
		if at >= len(lowerHTML) {
			return found
		}
		q := lowerHTML[at]
		if q != '"' && q != '\'' {
			continue
		}
		end := strings.IndexByte(lowerHTML[at+1:], q)
		if end < 0 || end > 32 {
			continue
		}
		found |= spaShellIDBitsCSGo[lowerHTML[at+1:at+1+end]]
	}
}

// matchJSRedirectShellCSGo runs reJSRedirectShellCSGo only when its mandatory literal "location" is present.
func matchJSRedirectShellCSGo(window string) []string {
	if indexFoldASCIICSGo(window, "location") < 0 {
		return nil
	}
	return reJSRedirectShellCSGo.FindStringSubmatch(window)
}

func capStringBytesUTF8CSGo(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func readHeaderCaseInsensitiveCSGo(headers map[string]string, name string) string {
	if len(headers) == 0 {
		return ""
	}
	if v, ok := headers[name]; ok {
		return strings.TrimSpace(v)
	}
	target := strings.ToLower(name)
	if v, ok := headers[target]; ok {
		return strings.TrimSpace(v)
	}
	for k, v := range headers {
		if strings.EqualFold(k, target) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func stripTagsQuoteAwareCSGo(s string, maxBytes int) string {
	bounded := capStringBytesUTF8CSGo(s, maxBytes)
	if strings.IndexByte(bounded, '<') < 0 {
		return bounded
	}
	var out strings.Builder
	out.Grow(len(bounded))
	i := 0
	n := len(bounded)
	for i < n {
		relLt := strings.IndexByte(bounded[i:], '<')
		if relLt < 0 {
			out.WriteString(bounded[i:])
			break
		}
		lt := i + relLt
		out.WriteString(bounded[i:lt])
		if lt+1 >= n {
			out.WriteByte('<')
			break
		}
		c1 := bounded[lt+1]
		isTagStart := (c1 >= 'a' && c1 <= 'z') || (c1 >= 'A' && c1 <= 'Z') || c1 == '/' || c1 == '!' || c1 == '?'
		if !isTagStart {
			out.WriteByte('<')
			i = lt + 1
			continue
		}
		cur := lt + 1
		var quote byte
		closed := false
		for cur < n {
			ch := bounded[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				if c1 != '/' {
					quote = ch
				}
			} else if ch == '>' {
				closed = true
				cur++
				break
			}
			cur++
		}
		if !closed {
			out.WriteString(bounded[lt:])
			break
		}
		out.WriteByte(' ')
		i = cur
	}
	return out.String()
}

func isWordTokenRuneCSGo(r rune) bool {
	if r < 0x80 {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '\'' || r == '-'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func countWordTokensUpToLinearCSGo(s string, limit int) int {
	count := 0
	inWord := false
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 {
			isW := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '\'' || b == '-'
			if isW {
				if !inWord {
					count++
					if limit > 0 && count >= limit {
						return count
					}
					inWord = true
				}
			} else {
				inWord = false
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if isWordTokenRuneCSGo(r) {
			if !inWord {
				count++
				if limit > 0 && count >= limit {
					return count
				}
				inWord = true
			}
		} else {
			inWord = false
		}
		i += sz
	}
	return count
}

func countWordTokensLinearCSGo(s string) int {
	return countWordTokensUpToLinearCSGo(s, 0)
}

func countWordsUpToFromTextCSGo(text string, limit int) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return countWordTokensUpToLinearCSGo(trimmed, limit)
}

func countWordsFromHTMLCSGo(htmlFragment string) int {
	plain := stripTagsQuoteAwareCSGo(htmlFragment, 98_304)
	if strings.IndexByte(plain, '&') >= 0 {
		plain = html.UnescapeString(plain)
		plain = reNamedEntitiesCSGo.ReplaceAllString(plain, " ")
	}
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return 0
	}
	return countWordTokensLinearCSGo(plain)
}

func countWordsFromTextCSGo(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return countWordTokensLinearCSGo(trimmed)
}

func indexFoldASCIICSGo(haystack, needleLower string) int {
	nLen := len(needleLower)
	if nLen == 0 {
		return 0
	}
	hLen := len(haystack)
	if nLen > hLen {
		return -1
	}
	// If needle contains a non-letter byte, jump straight to occurrences via strings.IndexByte.
	anchorIdx := -1
	for k := 0; k < nLen; k++ {
		b := needleLower[k]
		if b < 'a' || b > 'z' {
			anchorIdx = k
			break
		}
	}
	limit := hLen - nLen
	if anchorIdx >= 0 {
		anchorByte := needleLower[anchorIdx]
		pos := anchorIdx
		searchEnd := limit + anchorIdx + 1
		for pos < searchEnd {
			rel := strings.IndexByte(haystack[pos:searchEnd], anchorByte)
			if rel < 0 {
				return -1
			}
			hit := pos + rel - anchorIdx
			matched := true
			for j := 0; j < nLen; j++ {
				if j == anchorIdx {
					continue
				}
				hc := haystack[hit+j]
				nc := needleLower[j]
				if hc != nc {
					if nc >= 'a' && nc <= 'z' && (hc|0x20) == nc {
						continue
					}
					matched = false
					break
				}
			}
			if matched {
				return hit
			}
			pos = hit + anchorIdx + 1
		}
		return -1
	}
	first := needleLower[0]
	for i := 0; i <= limit; i++ {
		if (haystack[i] | 0x20) != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			if (haystack[i+j] | 0x20) != needleLower[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func indexFoldASCIICSGoFrom(haystack, needleLower string, start int) int {
	if start <= 0 {
		return indexFoldASCIICSGo(haystack, needleLower)
	}
	if start >= len(haystack) {
		return -1
	}
	rel := indexFoldASCIICSGo(haystack[start:], needleLower)
	if rel < 0 {
		return -1
	}
	return start + rel
}

func stripVisibleHTMLDropBlocksLinearCSGo(rawHTML string) string {
	n := len(rawHTML)
	if n == 0 {
		return rawHTML
	}
	if indexFoldASCIICSGo(rawHTML, "</script") < 0 &&
		indexFoldASCIICSGo(rawHTML, "</style") < 0 &&
		indexFoldASCIICSGo(rawHTML, "</noscript") < 0 &&
		indexFoldASCIICSGo(rawHTML, "</template") < 0 &&
		indexFoldASCIICSGo(rawHTML, "</svg") < 0 {
		return rawHTML
	}
	var sb strings.Builder
	lastCopy := 0
	pos := 0
	for pos < n {
		rel := strings.IndexByte(rawHTML[pos:], '<')
		if rel < 0 {
			break
		}
		lt := pos + rel
		if lt+4 >= n {
			break
		}
		if rawHTML[lt+1] == '!' && lt+3 < n && rawHTML[lt+2] == '-' && rawHTML[lt+3] == '-' {
			if endRel := strings.Index(rawHTML[lt+4:], "-->"); endRel >= 0 {
				pos = lt + 4 + endRel + 3
				continue
			}
			break
		}
		var tagLower, closeTagLower string
		switch c1 := rawHTML[lt+1] | 0x20; c1 {
		case 's':
			if lt+7 < n && (rawHTML[lt+2]|0x20) == 'c' && (rawHTML[lt+3]|0x20) == 'r' && (rawHTML[lt+4]|0x20) == 'i' && (rawHTML[lt+5]|0x20) == 'p' && (rawHTML[lt+6]|0x20) == 't' {
				tagLower = "script"
				closeTagLower = "</script"
			} else if lt+6 < n && (rawHTML[lt+2]|0x20) == 't' && (rawHTML[lt+3]|0x20) == 'y' && (rawHTML[lt+4]|0x20) == 'l' && (rawHTML[lt+5]|0x20) == 'e' {
				tagLower = "style"
				closeTagLower = "</style"
			} else if lt+4 < n && (rawHTML[lt+2]|0x20) == 'v' && (rawHTML[lt+3]|0x20) == 'g' {
				tagLower = "svg"
				closeTagLower = "</svg"
			}
		case 'n':
			if lt+9 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+9], "noscript") == 0 {
				tagLower = "noscript"
				closeTagLower = "</noscript"
			}
		case 't':
			if lt+9 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+9], "template") == 0 {
				tagLower = "template"
				closeTagLower = "</template"
			}
		}
		if tagLower == "" {
			pos = lt + 1
			continue
		}
		afterIdx := lt + 1 + len(tagLower)
		if afterIdx >= n {
			break
		}
		after := rawHTML[afterIdx]
		if after != '>' && after != ' ' && after != '\t' && after != '\n' && after != '\r' && after != '\f' && after != '/' {
			pos = lt + 1
			continue
		}
		// Find end of opening tag (quote-aware)
		cur := afterIdx
		var quote byte
		openEnd := -1
		for cur < n {
			ch := rawHTML[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				openEnd = cur + 1
				break
			}
			cur++
		}
		if openEnd < 0 {
			break
		}
		closeIdx := indexFoldASCIICSGoFrom(rawHTML, closeTagLower, openEnd)
		if closeIdx < 0 {
			pos = openEnd
			continue
		}
		closeEndRel := strings.IndexByte(rawHTML[closeIdx+len(closeTagLower):], '>')
		if closeEndRel < 0 {
			pos = openEnd
			continue
		}
		blockEnd := closeIdx + len(closeTagLower) + closeEndRel + 1
		if lastCopy == 0 {
			sb.Grow(n / 2)
		}
		sb.WriteString(rawHTML[lastCopy:lt])
		sb.WriteByte(' ')
		lastCopy = blockEnd
		pos = blockEnd
	}
	if lastCopy == 0 {
		return rawHTML
	}
	sb.WriteString(rawHTML[lastCopy:])
	return sb.String()
}

func stripWafDropBlocksLinearCSGo(rawHTML string, includeScript bool, dataScriptOnly bool) string {
	n := len(rawHTML)
	if n == 0 || strings.IndexByte(rawHTML, '<') < 0 || !strings.Contains(rawHTML, "</") {
		return rawHTML
	}
	const (
		tagPre = iota
		tagCode
		tagBlockquote
		tagTextarea
		tagSvg
		tagStyle
		tagScript
	)
	var missingClose [7]bool
	var sb strings.Builder
	lastCopy := 0
	pos := 0
	for pos < n {
		rel := strings.IndexByte(rawHTML[pos:], '<')
		if rel < 0 {
			break
		}
		lt := pos + rel
		if lt+4 >= n {
			break
		}
		tagIdx := -1
		var tagLen int
		var closeTagLower string
		c1 := rawHTML[lt+1] | 0x20
		if dataScriptOnly {
			if c1 == 's' && lt+7 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+7], "script") == 0 {
				tagIdx = tagScript
				tagLen = 6
				closeTagLower = "</script"
			}
		} else {
			switch c1 {
			case 'p':
				if lt+4 < n && (rawHTML[lt+2]|0x20) == 'r' && (rawHTML[lt+3]|0x20) == 'e' {
					tagIdx = tagPre
					tagLen = 3
					closeTagLower = "</pre"
				}
			case 'c':
				if lt+5 < n && (rawHTML[lt+2]|0x20) == 'o' && (rawHTML[lt+3]|0x20) == 'd' && (rawHTML[lt+4]|0x20) == 'e' {
					tagIdx = tagCode
					tagLen = 4
					closeTagLower = "</code"
				}
			case 'b':
				if lt+11 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+11], "blockquote") == 0 {
					tagIdx = tagBlockquote
					tagLen = 10
					closeTagLower = "</blockquote"
				}
			case 't':
				if lt+9 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+9], "textarea") == 0 {
					tagIdx = tagTextarea
					tagLen = 8
					closeTagLower = "</textarea"
				}
			case 's':
				if lt+4 < n && (rawHTML[lt+2]|0x20) == 'v' && (rawHTML[lt+3]|0x20) == 'g' {
					tagIdx = tagSvg
					tagLen = 3
					closeTagLower = "</svg"
				} else if lt+6 < n && (rawHTML[lt+2]|0x20) == 't' && (rawHTML[lt+3]|0x20) == 'y' && (rawHTML[lt+4]|0x20) == 'l' && (rawHTML[lt+5]|0x20) == 'e' {
					tagIdx = tagStyle
					tagLen = 5
					closeTagLower = "</style"
				} else if includeScript && lt+7 < n && indexFoldASCIICSGo(rawHTML[lt+1:lt+7], "script") == 0 {
					tagIdx = tagScript
					tagLen = 6
					closeTagLower = "</script"
				}
			}
		}
		if tagIdx < 0 {
			pos = lt + 1
			continue
		}
		afterIdx := lt + 1 + tagLen
		if afterIdx >= n {
			break
		}
		after := rawHTML[afterIdx]
		if after != '>' && after != ' ' && after != '\t' && after != '\n' && after != '\r' && after != '\f' && after != '/' {
			pos = lt + 1
			continue
		}
		openEndRel := strings.IndexByte(rawHTML[afterIdx:], '>')
		if openEndRel < 0 {
			break
		}
		openEnd := afterIdx + openEndRel + 1
		if missingClose[tagIdx] {
			pos = openEnd
			continue
		}
		if dataScriptOnly && !reDataScriptAttrCSGo.MatchString(rawHTML[afterIdx:openEnd-1]) {
			pos = openEnd
			continue
		}
		searchFrom := openEnd
		blockEnd := -1
		for searchFrom < n {
			closeIdx := indexFoldASCIICSGoFrom(rawHTML, closeTagLower, searchFrom)
			if closeIdx < 0 {
				missingClose[tagIdx] = true
				break
			}
			closeAttrStart := closeIdx + len(closeTagLower)
			closeEndRel := strings.IndexByte(rawHTML[closeAttrStart:], '>')
			if closeEndRel < 0 {
				missingClose[tagIdx] = true
				break
			}
			validClose := true
			for k := 0; k < closeEndRel; k++ {
				b := rawHTML[closeAttrStart+k]
				if b != ' ' && b != '\t' && b != '\n' && b != '\r' && b != '\f' {
					validClose = false
					break
				}
			}
			if validClose {
				blockEnd = closeAttrStart + closeEndRel + 1
				break
			}
			searchFrom = closeAttrStart
		}
		if blockEnd < 0 {
			pos = openEnd
			continue
		}
		if lastCopy == 0 {
			sb.Grow(n / 2)
		}
		sb.WriteString(rawHTML[lastCopy:lt])
		sb.WriteByte(' ')
		lastCopy = blockEnd
		pos = blockEnd
	}
	if lastCopy == 0 {
		return rawHTML
	}
	sb.WriteString(rawHTML[lastCopy:])
	return sb.String()
}

func hasRichSchemaJSONLDCSGo(sample string) bool {
	if indexFoldASCIICSGo(sample, "ld+json") < 0 &&
		indexFoldASCIICSGo(sample, "ld&#x2b;json") < 0 &&
		indexFoldASCIICSGo(sample, "ld&#43;json") < 0 {
		return false
	}
	n := len(sample)
	pos := 0
	seen := 0
	for pos < n && seen < 32 {
		lt := indexFoldASCIICSGoFrom(sample, "<script", pos)
		if lt < 0 || lt+8 >= n {
			break
		}
		after := sample[lt+7]
		if after != '>' && after != ' ' && after != '\t' && after != '\n' && after != '\r' && after != '\f' && after != '/' {
			pos = lt + 7
			continue
		}
		cur := lt + 7
		var quote byte
		openEnd := -1
		for cur < n {
			ch := sample[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				openEnd = cur + 1
				break
			}
			cur++
		}
		if openEnd < 0 {
			break
		}
		closeIdx := indexFoldASCIICSGoFrom(sample, "</script", openEnd)
		if closeIdx < 0 {
			break
		}
		attrs := sample[lt+7 : openEnd-1]
		if reJSONLDAttrCSGo.MatchString(attrs) {
			seen++
			inner := capStringBytesUTF8CSGo(sample[openEnd:closeIdx], 24_000)
			if reRichSchemaInnerCSGo.MatchString(inner) {
				return true
			}
		}
		pos = closeIdx + 8
	}
	return false
}

func hasMarkdownBlockquoteLineCSGo(text string) bool {
	if strings.IndexByte(text, '>') < 0 {
		return false
	}
	pos := 0
	n := len(text)
	for pos < n {
		k := pos
		for k < n && k-pos < 3 && (text[k] == ' ' || text[k] == '\t') {
			k++
		}
		if k < n && text[k] == '>' {
			return true
		}
		nl := strings.IndexByte(text[pos:], '\n')
		if nl < 0 {
			break
		}
		pos += nl + 1
	}
	return false
}

func stripMarkdownFencesAndBlockquotesCSGo(text string) string {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") && !hasMarkdownBlockquoteLineCSGo(text) {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	var fenceChar byte
	fenceLen := 0
	for _, line := range lines {
		i := 0
		for i < len(line) && i < 3 && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		trimmedStart := line[i:]
		if fenceChar == 0 {
			if len(trimmedStart) >= 3 && (trimmedStart[0] == '`' || trimmedStart[0] == '~') {
				fc := trimmedStart[0]
				k := 0
				for k < len(trimmedStart) && trimmedStart[k] == fc {
					k++
				}
				if k >= 3 && !(fc == '`' && strings.IndexByte(trimmedStart[k:], '`') >= 0) {
					fenceChar = fc
					fenceLen = k
					continue
				}
			}
			if strings.HasPrefix(trimmedStart, ">") {
				continue
			}
			kept = append(kept, line)
		} else {
			if len(trimmedStart) >= fenceLen && trimmedStart[0] == fenceChar {
				k := 0
				for k < len(trimmedStart) && trimmedStart[k] == fenceChar {
					k++
				}
				rest := strings.TrimRight(trimmedStart[k:], " \t\r")
				if k >= fenceLen && rest == "" {
					fenceChar = 0
					fenceLen = 0
				}
			}
		}
	}
	return strings.Join(kept, "\n")
}

func stripMarkdownFencesOnlyCSGo(text string) string {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	var fenceChar byte
	fenceLen := 0
	for _, line := range lines {
		i := 0
		for i < len(line) && i < 3 && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		trimmedStart := line[i:]
		if fenceChar == 0 {
			if len(trimmedStart) >= 3 && (trimmedStart[0] == '`' || trimmedStart[0] == '~') {
				fc := trimmedStart[0]
				k := 0
				for k < len(trimmedStart) && trimmedStart[k] == fc {
					k++
				}
				if k >= 3 && !(fc == '`' && strings.IndexByte(trimmedStart[k:], '`') >= 0) {
					fenceChar = fc
					fenceLen = k
					continue
				}
			}
			kept = append(kept, line)
		} else {
			if len(trimmedStart) >= fenceLen && trimmedStart[0] == fenceChar {
				k := 0
				for k < len(trimmedStart) && trimmedStart[k] == fenceChar {
					k++
				}
				rest := strings.TrimRight(trimmedStart[k:], " \t\r")
				if k >= fenceLen && rest == "" {
					fenceChar = 0
					fenceLen = 0
				}
			}
		}
	}
	return strings.Join(kept, "\n")
}

// ClassifyWAFAndChallengeFull evaluates HTTP status, headers, raw HTML, Markdown, and visible text against the full
// 10-vendor WAF & Challenge Signature Catalog (`cloudflare`, `akamai`, `datadome`, `perimeterx`, `aws-waf`, `imperva`,
// `vercel`, `fastly`, `kasada`, `generic`) while enforcing all 4 Anti-False-Positive Guardrails (`R2` & `R3`).
func ClassifyWAFAndChallengeFull(in WAFChallengeInput) *WAFMatch {
	status := in.Status

	// --- Layer 1: Authoritative HTTP Response Headers ---
	if cfMit := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "cf-mitigated")); cfMit != "" {
		category := "challenge"
		if cfMit == "block" {
			category = "waf_block"
		} else if cfMit == "rate_limit" {
			category = "rate_limit"
		}
		return &WAFMatch{
			Vendor:     "cloudflare",
			Category:   category,
			Confidence: 1.0,
			Signals:    []string{"header:cf-mitigated=" + cfMit},
			Summary:    "Cloudflare " + category + " (cf-mitigated)",
		}
	}

	if amzWaf := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "x-amzn-waf-action")); amzWaf == "challenge" || amzWaf == "captcha" || amzWaf == "block" {
		category := "challenge"
		if amzWaf == "block" {
			category = "waf_block"
		}
		return &WAFMatch{
			Vendor:     "aws-waf",
			Category:   category,
			Confidence: 1.0,
			Signals:    []string{"header:x-amzn-waf-action=" + amzWaf},
			Summary:    "AWS WAF " + amzWaf + " (x-amzn-waf-action)",
		}
	}

	if vercelMit := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "x-vercel-mitigated")); vercelMit != "" {
		category := "challenge"
		if vercelMit == "deny" || vercelMit == "block" {
			category = "waf_block"
		} else if vercelMit == "rate_limit" {
			category = "rate_limit"
		}
		return &WAFMatch{
			Vendor:     "vercel",
			Category:   category,
			Confidence: 1.0,
			Signals:    []string{"header:x-vercel-mitigated=" + vercelMit},
			Summary:    "Vercel Firewall mitigation (" + vercelMit + ")",
		}
	}

	ddHdr := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "x-datadome"))
	ddB := readHeaderCaseInsensitiveCSGo(in.Headers, "x-dd-b")
	if (status == 403 || status == 401 || status == 429) && (ddHdr == "protected" || ddB != "") {
		return &WAFMatch{
			Vendor:     "datadome",
			Category:   "challenge",
			Confidence: 1.0,
			Signals:    []string{"header:x-datadome"},
			Summary:    "DataDome anti-bot interstitial",
		}
	}

	if kasadaHdr := readHeaderCaseInsensitiveCSGo(in.Headers, "x-kpsdk-ct"); kasadaHdr != "" && (status == 429 || status == 403) {
		return &WAFMatch{
			Vendor:     "kasada",
			Category:   "challenge",
			Confidence: 1.0,
			Signals:    []string{"header:x-kpsdk-ct"},
			Summary:    "Kasada anti-bot challenge",
		}
	}

	if readHeaderCaseInsensitiveCSGo(in.Headers, "x-px-blocked") == "1" {
		return &WAFMatch{
			Vendor:     "perimeterx",
			Category:   "challenge",
			Confidence: 1.0,
			Signals:    []string{"header:x-px-blocked=1"},
			Summary:    "PerimeterX / HUMAN block interstitial",
		}
	}

	rawBody := in.RawHTML
	if rawBody == "" {
		if in.Markdown != "" {
			rawBody = in.Markdown
		} else if in.VisibleText != "" {
			rawBody = in.VisibleText
		}
	}
	if rawBody == "" && strings.TrimSpace(in.Title) == "" {
		return nil
	}
	if (status >= 200 && status < 300 || status == 406) && len(rawBody) > 49_152 {
		return nil
	}

	sample := capStringBytesUTF8CSGo(rawBody, 98_304)
	noComments := stripHTMLCommentsLinearCSGo(sample)
	visibleClean := stripWafDropBlocksLinearCSGo(noComments, true, false)
	visibleWords := countWordsFromHTMLCSGo(visibleClean)
	if in.RawHTML == "" && in.VisibleText != "" {
		if vw := countWordsFromTextCSGo(in.VisibleText); vw > visibleWords {
			visibleWords = vw
		}
	}

	// --- Layer 2 & Layer 4: Structural Content Veto & Payload Geometry Check on 200 OK ---
	if status >= 200 && status < 300 {
		if visibleWords >= 120 {
			return nil
		}
		if hasRichSchemaJSONLDCSGo(sample) {
			return nil
		}
		for _, mm := range reWafMainOrArticle.FindAllStringSubmatch(visibleClean, 4) {
			if len(mm) == 2 && countWordsFromHTMLCSGo(mm[1]) >= 250 {
				return nil
			}
		}
		if len(reWafSubheadings.FindAllStringIndex(visibleClean, 3)) >= 2 && visibleWords >= 100 {
			return nil
		}
		for _, nm := range reWafNavBlock.FindAllStringSubmatch(noComments, 4) {
			if len(nm) == 2 && visibleWords >= 120 && len(reWafNavAnchor.FindAllStringIndex(nm[1], 5)) >= 4 {
				return nil
			}
		}
	}

	// --- Layer 3: Strip <pre>, <code>, <blockquote>, JSON-LD, hydration JSON, Markdown fences, & blockquotes ---
	noDataScripts := stripWafDropBlocksLinearCSGo(noComments, false, true)
	scrubbedDom := stripWafDropBlocksLinearCSGo(noDataScripts, false, false)
	scrubbed := stripMarkdownFencesAndBlockquotesCSGo(scrubbedDom)
	scrubbedLower := strings.ToLower(scrubbed)

	title := ""
	if strings.Contains(scrubbedLower, "<title") {
		title = extractRawTitle(scrubbed)
	}
	if title == "" && strings.TrimSpace(in.Title) != "" {
		title = strings.TrimSpace(in.Title)
	}

	headingTitle := ""
	if title == "" && visibleWords < 80 {
		if strings.Contains(scrubbedLower, "<h1") {
			if hm := reH1BlockCSGo.FindStringSubmatch(scrubbed); len(hm) == 2 {
				headingTitle = strings.Join(strings.Fields(html.UnescapeString(stripTagsQuoteAwareCSGo(hm[1], 1024))), " ")
			}
		}
		if headingTitle == "" {
			if mdm := reMarkdownH1CSGo.FindStringSubmatch(scrubbed); len(mdm) == 2 {
				headingTitle = strings.TrimSpace(strings.TrimRight(mdm[1], " \t#*"))
			}
		}
	}
	effectiveTitle := title
	if effectiveTitle == "" {
		effectiveTitle = headingTitle
	}

	serverHdr := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "server"))
	setCookie := strings.ToLower(readHeaderCaseInsensitiveCSGo(in.Headers, "set-cookie"))
	isGenericChallengeTitle := effectiveTitle != "" && reGenericChallengeTitleFullCSGo.MatchString(effectiveTitle)
	hasCloudflareProseSignals := strings.Contains(scrubbedLower, "enable javascript and cookies to continue") ||
		strings.Contains(scrubbedLower, "needs to review the security of your connection") ||
		strings.Contains(scrubbedLower, "verify you are human") ||
		strings.Contains(scrubbedLower, "why do i have to complete a captcha") ||
		strings.Contains(scrubbedLower, "performance & security by cloudflare") ||
		strings.Contains(scrubbedLower, "checking if the site connection is secure")

	// 1. Cloudflare
	if (title != "" && reCloudflareTitleFullCSGo.MatchString(title)) ||
		(visibleWords < 80 && effectiveTitle != "" && reCloudflareTitleFullCSGo.MatchString(effectiveTitle) && (hasCloudflareProseSignals || visibleWords < 25)) ||
		(visibleWords < 60 &&
			(strings.Contains(scrubbedLower, "enable javascript and cookies to continue") ||
				(strings.Contains(scrubbedLower, "just a moment") && hasCloudflareProseSignals) ||
				(strings.Contains(scrubbedLower, "verify you are human") && strings.Contains(scrubbedLower, "needs to review the security of your connection")) ||
				(strings.Contains(scrubbedLower, "attention required") &&
					strings.Contains(scrubbedLower, "cloudflare") &&
					(strings.Contains(scrubbedLower, "security check") || strings.Contains(scrubbedLower, "captcha"))))) ||
		(strings.Contains(scrubbedLower, "_cf_chl_opt") && strings.Contains(scrubbedLower, "/cdn-cgi/challenge-platform/")) ||
		(visibleWords < 80 && strings.Contains(scrubbedLower, "challenges.cloudflare.com/turnstile") && isGenericChallengeTitle) {
		sig := "prose:cloudflare-challenge"
		if title != "" {
			sig = "dom:cloudflare-challenge"
		}
		return &WAFMatch{
			Vendor:     "cloudflare",
			Category:   "challenge",
			Confidence: 0.95,
			Signals:    []string{sig},
			Summary:    "Cloudflare anti-bot challenge page",
		}
	}

	// 2. DataDome
	if strings.Contains(scrubbedLower, "geo.captcha-delivery.com") ||
		strings.Contains(scrubbedLower, "ct.captcha-delivery.com") ||
		(visibleWords < 60 && strings.Contains(scrubbedLower, "please enable js and disable any ad blocker")) {
		return &WAFMatch{
			Vendor:     "datadome",
			Category:   "challenge",
			Confidence: 0.96,
			Signals:    []string{"dom:captcha-delivery.com"},
			Summary:    "DataDome CAPTCHA interstitial",
		}
	}

	// 3. PerimeterX / HUMAN
	if (strings.Contains(scrubbedLower, "px-captcha") &&
		(strings.Contains(scrubbedLower, "_pxappid") || strings.Contains(scrubbedLower, "perimeterx") || strings.Contains(setCookie, "_pxhd="))) ||
		(strings.Contains(scrubbedLower, `"appid":"px`) && strings.Contains(scrubbedLower, `"blockscript"`)) {
		return &WAFMatch{
			Vendor:     "perimeterx",
			Category:   "challenge",
			Confidence: 0.95,
			Signals:    []string{"dom:px-captcha"},
			Summary:    "PerimeterX / HUMAN anti-bot challenge",
		}
	}

	// 4. Akamai Bot Manager
	if (strings.Contains(serverHdr, "akamaighost") || strings.Contains(serverHdr, "akamai") || strings.Contains(setCookie, "_abck=") || strings.Contains(scrubbedLower, "edgesuite.net")) &&
		(reAkamaiRefFullCSGo.MatchString(scrubbed) || (status == 403 && strings.Contains(scrubbedLower, "edgesuite.net"))) {
		return &WAFMatch{
			Vendor:     "akamai",
			Category:   "waf_block",
			Confidence: 0.95,
			Signals:    []string{"dom:akamai-reference-18"},
			Summary:    "Akamai Bot Manager access denied (Reference #18)",
		}
	}

	// 5. AWS WAF
	if strings.Contains(scrubbedLower, "awswafintegration") ||
		strings.Contains(scrubbedLower, "aws-waf-token") ||
		strings.Contains(scrubbedLower, "awswaf-captcha") {
		return &WAFMatch{
			Vendor:     "aws-waf",
			Category:   "challenge",
			Confidence: 0.94,
			Signals:    []string{"dom:awswaf-captcha"},
			Summary:    "AWS WAF CAPTCHA interstitial",
		}
	}

	// 6. Imperva / Incapsula
	if strings.Contains(scrubbedLower, "/_incapsula_resource") ||
		(strings.Contains(setCookie, "visid_incap_") && strings.Contains(scrubbedLower, "incapsula incident id")) {
		return &WAFMatch{
			Vendor:     "imperva",
			Category:   "challenge",
			Confidence: 0.96,
			Signals:    []string{"dom:_incapsula_resource"},
			Summary:    "Imperva Incapsula security interstitial",
		}
	}

	// 7. Fastly WAF 403 & HTTP 200 Client-Side JS Challenge
	if status == 403 &&
		(strings.Contains(serverHdr, "fastly") || readHeaderCaseInsensitiveCSGo(in.Headers, "x-served-by") != "") &&
		!strings.Contains(scrubbedLower, "fastly error: unknown domain") &&
		strings.Contains(scrubbedLower, "request blocked") &&
		visibleWords < 80 {
		return &WAFMatch{
			Vendor:     "fastly",
			Category:   "waf_block",
			Confidence: 0.88,
			Signals:    []string{"dom:fastly-403-block"},
			Summary:    "Fastly WAF 403 block page",
		}
	}
	if visibleWords < 80 &&
		strings.EqualFold(strings.TrimSpace(effectiveTitle), "client challenge") &&
		(strings.Contains(scrubbedLower, "/_fs-ch-") || strings.Contains(setCookie, "_fs_ch_st_")) {
		return &WAFMatch{
			Vendor:     "fastly",
			Category:   "challenge",
			Confidence: 0.95,
			Signals:    []string{"dom:fastly-client-challenge"},
			Summary:    "Fastly client-side JS challenge page",
		}
	}

	// 8. Kasada anti-bot challenge DOM/script markers on HTTP 403/429 (without x-kpsdk-ct header)
	if (status == 403 || status == 429) &&
		(strings.Contains(scrubbedLower, "window.kpsdk") ||
			strings.Contains(scrubbedLower, "/ips.js?kp_uidz=") ||
			strings.Contains(scrubbedLower, "kp_uidz")) {
		return &WAFMatch{
			Vendor:     "kasada",
			Category:   "challenge",
			Confidence: 0.95,
			Signals:    []string{"dom:kasada-kpsdk"},
			Summary:    "Kasada anti-bot challenge",
		}
	}

	// 9. Vercel Security Checkpoint & Generic interstitial shells (< 80 visible words)
	if visibleWords < 80 {
		if strings.Contains(scrubbedLower, "vercel security checkpoint") ||
			((strings.Contains(scrubbedLower, "we're verifying your browser") || strings.Contains(scrubbedLower, "we are verifying your browser")) &&
				strings.Contains(scrubbedLower, "vercel")) {
			return &WAFMatch{
				Vendor:     "vercel",
				Category:   "challenge",
				Confidence: 0.94,
				Signals:    []string{"prose:vercel-security-checkpoint"},
				Summary:    "Vercel Security Checkpoint challenge page",
			}
		}
		if isGenericChallengeTitle &&
			(strings.Contains(scrubbedLower, "g-recaptcha") ||
				strings.Contains(scrubbedLower, "h-captcha") ||
				strings.Contains(scrubbedLower, "cf-turnstile") ||
				strings.Contains(scrubbedLower, "complete the security check") ||
				strings.Contains(scrubbedLower, "why do i have to complete a captcha")) {
			return &WAFMatch{
				Vendor:     "generic",
				Category:   "challenge",
				Confidence: 0.88,
				Signals:    []string{"title:" + effectiveTitle},
				Summary:    "anti-bot challenge page (" + effectiveTitle + ")",
			}
		}
		anubisSrc := scrubbedLower
		if len(noDataScripts) != len(noComments) || noDataScripts != noComments {
			anubisSrc = strings.ToLower(stripWafDropBlocksLinearCSGo(noComments, false, false))
		}
		if strings.Contains(scrubbedLower, "checking your browser before accessing ") ||
			strings.Contains(scrubbedLower, "please wait while we check your browser") ||
			hasAnubisPoWMarkersCSGo(anubisSrc) ||
			hasHashcashPoWMarkersCSGo(scrubbedLower) {
			return &WAFMatch{
				Vendor:     "generic",
				Category:   "challenge",
				Confidence: 0.90,
				Signals:    []string{"dom:js-pow-interstitial"},
				Summary:    "JavaScript / proof-of-work anti-bot interstitial",
			}
		}
	}

	// 10. Azure Front Door / Application Gateway WAF HTTP 406 block (< 60 visible words, <= 16 KiB body)
	if status == 406 {
		hasAzureHdr := readHeaderCaseInsensitiveCSGo(in.Headers, "x-azure-ref") != "" ||
			readHeaderCaseInsensitiveCSGo(in.Headers, "x-fd-healthprobe") != ""
		if m := detectAzure406WafBlockCSGo(rawBody, visibleClean, hasAzureHdr); m != nil {
			return m
		}
	}

	return nil
}

func stripSimpleAngleTagsCSGo(s string) string {
	if strings.IndexByte(s, '<') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			sb.WriteString(s[i:])
			break
		}
		sb.WriteString(s[i : i+lt])
		cur := i + lt + 1
		removed := false
		for cur < len(s) {
			ch := s[cur]
			if ch == '>' {
				sb.WriteByte(' ')
				i = cur + 1
				removed = true
				break
			}
			if ch == '<' {
				sb.WriteString(s[i+lt : cur])
				i = cur
				removed = true
				break
			}
			cur++
		}
		if !removed {
			sb.WriteString(s[i+lt:])
			break
		}
	}
	return sb.String()
}

func isASCIIWordByteCSGo(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsWordBoundedPhraseCSGo(lowerText, phrase string) bool {
	off := 0
	for off <= len(lowerText)-len(phrase) {
		idx := strings.Index(lowerText[off:], phrase)
		if idx < 0 {
			return false
		}
		abs := off + idx
		end := abs + len(phrase)
		leftOK := abs == 0 || !isASCIIWordByteCSGo(lowerText[abs-1])
		rightOK := end == len(lowerText) || !isASCIIWordByteCSGo(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		off = abs + 1
	}
	return false
}

func hasAzure406ReferenceTokenCSGo(lowerPlain string) bool {
	const needle = "bad request. reference:"
	off := 0
	for off <= len(lowerPlain)-len(needle) {
		idx := strings.Index(lowerPlain[off:], needle)
		if idx < 0 {
			return false
		}
		abs := off + idx
		if abs > 0 && isASCIIWordByteCSGo(lowerPlain[abs-1]) {
			off = abs + 1
			continue
		}
		cur := abs + len(needle)
		for cur < len(lowerPlain) && lowerPlain[cur] == ' ' {
			cur++
		}
		refLen := 0
		for cur+refLen < len(lowerPlain) {
			c := lowerPlain[cur+refLen]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
				refLen++
			} else {
				break
			}
		}
		if refLen >= 4 {
			return true
		}
		off = abs + 1
	}
	return false
}

func detectAzure406WafBlockCSGo(rawBody, visibleClean string, hasAzureHdr bool) *WAFMatch {
	if rawBody == "" || len(rawBody) > 16_384 {
		return nil
	}
	words := strings.Fields(stripSimpleAngleTagsCSGo(visibleClean))
	if len(words) == 0 || len(words) >= 60 {
		return nil
	}
	lowerPlain := strings.ToLower(strings.Join(words, " "))
	if hasAzure406ReferenceTokenCSGo(lowerPlain) {
		return &WAFMatch{
			Vendor:     "generic",
			Category:   "waf_block",
			Confidence: 0.92,
			Signals:    []string{"dom:azure-406-reference"},
			Summary:    "Azure Front Door / App Gateway WAF 406 block",
		}
	}
	if hasAzureHdr && (containsWordBoundedPhraseCSGo(lowerPlain, "bad request") ||
		containsWordBoundedPhraseCSGo(lowerPlain, "not acceptable") ||
		containsWordBoundedPhraseCSGo(lowerPlain, "access denied") ||
		containsWordBoundedPhraseCSGo(lowerPlain, "request blocked")) {
		return &WAFMatch{
			Vendor:     "generic",
			Category:   "waf_block",
			Confidence: 0.90,
			Signals:    []string{"header:x-azure-ref", "status:406"},
			Summary:    "Azure Front Door / App Gateway WAF 406 block",
		}
	}
	return nil
}

func readSimpleTagAttrCSGo(attrChunk, targetKeyLower string) string {
	matches := reSimpleTagAttrCSGo.FindAllStringSubmatch(attrChunk, 32)
	for _, m := range matches {
		if len(m) >= 5 && strings.EqualFold(m[1], targetKeyLower) {
			if m[2] != "" {
				return strings.TrimSpace(m[2])
			}
			if m[3] != "" {
				return strings.TrimSpace(m[3])
			}
			return strings.TrimSpace(m[4])
		}
	}
	return ""
}

func scanOpenTagsLinearCSGo(rawHTML, targetTagLower string, maxBytes int, onTag func(attrs string) bool) {
	src := capStringBytesUTF8CSGo(rawHTML, maxBytes)
	n := len(src)
	tLen := len(targetTagLower)
	pos := 0
	for pos < n {
		relLt := strings.IndexByte(src[pos:], '<')
		if relLt < 0 {
			break
		}
		lt := pos + relLt
		if lt+1+tLen >= n {
			break
		}
		if src[lt+1] == '!' && lt+3 < n && src[lt+2] == '-' && src[lt+3] == '-' {
			relEnd := strings.Index(src[lt+4:], "-->")
			if relEnd < 0 {
				break
			}
			pos = lt + 4 + relEnd + 3
			continue
		}
		match := true
		for k := 0; k < tLen; k++ {
			if (src[lt+1+k] | 0x20) != targetTagLower[k] {
				match = false
				break
			}
		}
		after := src[lt+1+tLen]
		isBoundary := after == ' ' || after == '\t' || after == '\n' || after == '\r' || after == '\f' || after == '/' || after == '>'
		if !match || !isBoundary {
			pos = lt + 1
			continue
		}

		cur := lt + 1 + tLen
		var quote byte
		openEnd := -1
		for cur < n {
			ch := src[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				openEnd = cur
				break
			}
			cur++
		}
		if openEnd < 0 {
			break
		}
		attrEnd := openEnd
		if attrEnd > lt+1+tLen && src[attrEnd-1] == '/' {
			attrEnd--
		}
		attrs := src[lt+1+tLen : attrEnd]
		if !onTag(attrs) {
			return
		}
		pos = openEnd + 1
	}
}

func scanIframesInternalCSGo(rawHTML, pageURL string, anyRelativeShell bool) (IframeScanResult, bool) {
	if rawHTML == "" || indexFoldASCIICSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo), "<iframe") < 0 {
		return IframeScanResult{}, false
	}

	var baseURL *url.URL
	pageHost := ""
	if strings.TrimSpace(pageURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(pageURL)); err == nil && u.Hostname() != "" {
			baseURL = u
			pageHost = strings.ToLower(u.Hostname())
		}
	}

	var res IframeScanResult
	isIcims := false
	seenHosts := make(map[string]bool)
	seenSrcs := make(map[string]bool)

	addHost := func(h string) {
		lh := strings.ToLower(strings.TrimSpace(h))
		if lh != "" && !seenHosts[lh] {
			seenHosts[lh] = true
			res.WidgetHosts = append(res.WidgetHosts, lh)
		}
	}
	addSrc := func(s string) {
		if s != "" && !seenSrcs[s] {
			seenSrcs[s] = true
			res.IframeSrcs = append(res.IframeSrcs, s)
		}
	}

	scanOpenTagsLinearCSGo(rawHTML, "iframe", maxHTMLScanCharsCSGo, func(attrs string) bool {
		id := readSimpleTagAttrCSGo(attrs, "id")
		name := readSimpleTagAttrCSGo(attrs, "name")
		cls := readSimpleTagAttrCSGo(attrs, "class")
		src := html.UnescapeString(readSimpleTagAttrCSGo(attrs, "src"))
		if src == "" {
			src = html.UnescapeString(readSimpleTagAttrCSGo(attrs, "data-src"))
		}
		style := readSimpleTagAttrCSGo(attrs, "style")
		width := readSimpleTagAttrCSGo(attrs, "width")
		height := readSimpleTagAttrCSGo(attrs, "height")
		ariaHidden := readSimpleTagAttrCSGo(attrs, "aria-hidden")

		if strings.EqualFold(ariaHidden, "true") {
			return true
		}
		if width == "0" || width == "1" || height == "0" || height == "1" {
			return true
		}
		if style != "" && reHiddenStyleCSGo.MatchString(style) {
			return true
		}
		if reHiddenBoolAttrCSGo.MatchString(attrs) {
			return true
		}

		combinedMeta := strings.ToLower(id + " " + name + " " + cls + " " + src)
		if strings.Contains(combinedMeta, "icims") {
			res.HasExternalIframe = true
			isIcims = true
			if src != "" {
				resolvedSrc := src
				iframeHost := ""
				if parsedSrc, err := url.Parse(src); err == nil {
					if baseURL != nil {
						resolved := baseURL.ResolveReference(parsedSrc)
						resolvedSrc = resolved.String()
						iframeHost = strings.ToLower(resolved.Hostname())
					} else {
						iframeHost = strings.ToLower(parsedSrc.Hostname())
					}
				}
				addSrc(resolvedSrc)
				if iframeHost != "" {
					addHost(iframeHost)
				} else {
					addHost("icims.com")
				}
			} else {
				addHost("icims.com")
			}
			return true
		}

		if src == "" || reIframeSkipSchemeCSGo.MatchString(src) {
			return true
		}
		if reNonContentIframeHostCSGo.MatchString(src) {
			return true
		}
		if !reIframeSrcValidCSGo.MatchString(src) {
			return true
		}

		resolvedSrc := src
		iframeHost := ""
		if strings.HasPrefix(src, "//") {
			if u, err := url.Parse("https:" + src); err == nil {
				resolvedSrc = u.String()
				iframeHost = strings.ToLower(u.Hostname())
			}
		} else if parsedSrc, err := url.Parse(src); err == nil {
			if parsedSrc.IsAbs() {
				iframeHost = strings.ToLower(parsedSrc.Hostname())
			} else if baseURL != nil {
				resolved := baseURL.ResolveReference(parsedSrc)
				resolvedSrc = resolved.String()
				iframeHost = strings.ToLower(resolved.Hostname())
			}
		}

		if iframeHost != "" && reNonContentIframeHostCSGo.MatchString(iframeHost) {
			return true
		}

		isExternal := (iframeHost != "" && (pageHost == "" || iframeHost != pageHost))
		isWidget := reWidgetSameHostHintCSGo.MatchString(combinedMeta)
		isRelativeNoPage := pageHost == "" && strings.HasPrefix(src, "/")

		if isExternal || isWidget || isRelativeNoPage || anyRelativeShell {
			res.HasExternalIframe = true
			addSrc(resolvedSrc)
			if iframeHost != "" {
				addHost(iframeHost)
			}
		}
		return true
	})

	return res, isIcims
}

// HasExternalOrWidgetIframe linearly scans rawHTML for visible external or ATS/widget `<iframe>` elements,
// ignoring hidden tracking pixels, tag managers, and CAPTCHA widgets.
func HasExternalOrWidgetIframe(rawHTML, pageURL string) IframeScanResult {
	res, isIcims := scanIframesInternalCSGo(rawHTML, pageURL, true)
	res.IsIcims = isIcims
	return res
}

var (
	reGHJobPathCSGo       = newLazyRegexp(`(?i)/jobs/(\d+)`)
	reBoardJobUUIDCSGo    = newLazyRegexp(`(?i)^/[^/]+/([0-9a-f]{8}-[0-9a-f-]{27})\b`)
	reRedirectErrorPathCS = newLazyRegexp(`(?i)(?:^|/)(?:error|errors|40[34](?:-page)?|not-?found|page-?not-?found(?:-sub)?|sorrypages?)(?:\.[a-z0-9]{1,8})?(?:/|$)`)
)

// ClassifyContentStateFull evaluates ContentStateInput with full ATS silent-redirect, validThrough expiry, and rendered-iframe awareness.
func ClassifyContentStateFull(in ContentStateInput) ContentStateResult {
	status := in.Status
	if status == 0 {
		status = 200
	}
	nowMs := in.NowMs
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	checkURLStr := strings.TrimSpace(in.FinalURL)
	if checkURLStr == "" {
		checkURLStr = strings.TrimSpace(in.URL)
	}
	if checkURLStr != "" {
		if finU, err := url.Parse(checkURLStr); err == nil {
			origU := finU
			if strings.TrimSpace(in.URL) != "" {
				if parsedOrig, oErr := url.Parse(strings.TrimSpace(in.URL)); oErr == nil {
					origU = parsedOrig
				}
			}
			finHost := strings.ToLower(finU.Hostname())
			origHost := strings.ToLower(origU.Hostname())
			isGhFin := finHost == "boards.greenhouse.io" || finHost == "job-boards.greenhouse.io" || finHost == "eu-boards.greenhouse.io" || finHost == "job-boards.eu.greenhouse.io"
			isGhOrig := origHost == "boards.greenhouse.io" || origHost == "job-boards.greenhouse.io" || origHost == "eu-boards.greenhouse.io" || origHost == "job-boards.eu.greenhouse.io"
			if (isGhFin || isGhOrig) && finU.Query().Get("error") == "true" {
				return ContentStateResult{State: "closed_posting", Reason: "Greenhouse redirected closed posting to ?error=true.", Confidence: 0.98}
			}
			if strings.HasSuffix(strings.ToLower(finU.Path), "/notset.php") && finU.Query().Get("disabled") == "1" {
				return ContentStateResult{State: "closed_posting", Reason: "ApplicantPro job board is disabled (notset.php?disabled=1).", Confidence: 0.96}
			}
			if in.FinalURL != "" && in.FinalURL != in.URL {
				finPath := strings.TrimSpace(finU.Path)
				origPath := strings.TrimSpace(origU.Path)
				if reRedirectErrorPathCS.MatchString(finPath) && !reRedirectErrorPathCS.MatchString(origPath) {
					return ContentStateResult{
						State:      "soft_404",
						Reason:     "Response redirected to an error/not-found path (" + finPath + ").",
						Confidence: 0.95,
					}
				}
				isTranstatsHost := finHost == "transtats.bts.gov" || finHost == "www.transtats.bts.gov" ||
					origHost == "transtats.bts.gov" || origHost == "www.transtats.bts.gov"
				if isTranstatsHost &&
					strings.EqualFold(strings.TrimRight(finPath, "/"), "/homepage.asp") &&
					!strings.EqualFold(strings.TrimRight(origPath, "/"), "/homepage.asp") {
					return ContentStateResult{
						State:      "soft_404",
						Reason:     "TranStats sub-route redirected to /Homepage.asp (" + finPath + ").",
						Confidence: 0.95,
					}
				}
				if (finHost == "strava.com" || finHost == "www.strava.com") &&
					strings.EqualFold(strings.TrimRight(finPath, "/"), "/register/free") &&
					!strings.EqualFold(strings.TrimRight(origPath, "/"), "/register/free") {
					return ContentStateResult{
						State:      "login_wall",
						Reason:     "Strava redirected missing or gated route to /register/free.",
						Confidence: 0.95,
					}
				}
				if (finHost == "typeform.com" || finHost == "www.typeform.com") &&
					strings.EqualFold(strings.TrimRight(finPath, "/"), "/explore") &&
					strings.Contains(strings.ToLower(finU.RawQuery), "typeform-incorrecturl") {
					return ContentStateResult{
						State:      "soft_404",
						Reason:     "Typeform redirected missing form to /explore with typeform-incorrectURL.",
						Confidence: 0.95,
					}
				}
				finErr := strings.ToLower(strings.TrimSpace(finU.Query().Get("error")))
				origErr := strings.ToLower(strings.TrimSpace(origU.Query().Get("error")))
				if !isGhFin && !isGhOrig && (finErr == "true" || finErr == "1") && origErr != "true" && origErr != "1" {
					return ContentStateResult{
						State:      "soft_404",
						Reason:     "Response redirected to an ?error=" + finErr + " error page.",
						Confidence: 0.92,
					}
				}
			}
			origToken := ""
			if isGhOrig {
				if m := reGHJobPathCSGo.FindStringSubmatch(origU.Path); len(m) == 2 {
					origToken = m[1]
				}
			}
			if origToken == "" {
				origToken = origU.Query().Get("gh_jid")
			}
			if origToken == "" && (origHost == "jobs.lever.co" || origHost == "jobs.eu.lever.co" || origHost == "jobs.ashbyhq.com") {
				if m := reBoardJobUUIDCSGo.FindStringSubmatch(origU.Path); len(m) == 2 {
					origToken = m[1]
				}
			}
			if origToken != "" && in.FinalURL != "" && in.FinalURL != in.URL {
				finCombined := strings.ToLower(finU.Path)
				if finU.RawQuery != "" {
					finCombined += "?" + strings.ToLower(finU.RawQuery)
				}
				if !strings.Contains(finCombined, strings.ToLower(origToken)) {
					return ContentStateResult{
						State:      "closed_posting",
						Reason:     "ATS job posting redirected away from its job ID to a generic careers/board index (role closed).",
						Confidence: 0.96,
					}
				}
			}
		}
	}

	if vt := strings.TrimSpace(in.ValidThrough); vt != "" {
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
			if parsed, err := time.Parse(layout, vt); err == nil {
				if parsed.UnixMilli() < nowMs-86_400_000 {
					short := vt
					if len(short) > 10 {
						short = short[:10]
					}
					return ContentStateResult{
						State:      "closed_posting",
						Reason:     "JobPosting validThrough expired (" + short + ")",
						Confidence: 0.95,
					}
				}
				break
			}
		}
	}

	rawForShell := in.RawHTML
	if in.Rendered {
		// When already rendered in Chromium, keep password input detection but skip unrendered empty_shell classification
		res := ClassifyContentState(status, rawForShell, in.Markdown, checkURLStr, in.Title)
		if res.State == "empty_shell" {
			return ContentStateResult{State: "active", Confidence: 1.0}
		}
		return res
	}
	return ClassifyContentState(status, rawForShell, in.Markdown, checkURLStr, in.Title)
}

func hasPasswordInputLinearCSGo(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCIICSGo(cleanVisibleHTML, "password") < 0 {
		return false
	}
	found := false
	scanOpenTagsLinearCSGo(cleanVisibleHTML, "input", maxHTMLScanCharsCSGo, func(attrs string) bool {
		if strings.EqualFold(readSimpleTagAttrCSGo(attrs, "type"), "password") {
			found = true
			return false
		}
		return true
	})
	return found
}

func splitBalancedTagBlocksCSGo(src, tagLower string) (inside, outside string, found bool) {
	if src == "" || indexFoldASCIICSGo(src, "<"+tagLower) < 0 {
		return "", src, false
	}
	openNeedle := "<" + tagLower
	closeNeedle := "</" + tagLower
	var insideSb strings.Builder
	var outsideSb strings.Builder
	lastCopy := 0
	pos := 0
	n := len(src)
	for pos < n {
		rel := indexFoldASCIICSGoFrom(src, openNeedle, pos)
		if rel < 0 {
			break
		}
		afterIdx := rel + len(openNeedle)
		if afterIdx >= n {
			break
		}
		nb := src[afterIdx]
		if nb != '>' && nb != ' ' && nb != '\t' && nb != '\n' && nb != '\r' && nb != '\f' && nb != '/' {
			pos = afterIdx
			continue
		}
		depth := 1
		scan := afterIdx
		endBlock := -1
		for scan < n && depth > 0 {
			nextOpen := indexFoldASCIICSGoFrom(src, openNeedle, scan)
			nextClose := indexFoldASCIICSGoFrom(src, closeNeedle, scan)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + len(openNeedle)
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				continue
			}
			ca := nextClose + len(closeNeedle)
			if ca < n && src[ca] != '>' && src[ca] != ' ' && src[ca] != '\t' && src[ca] != '\n' && src[ca] != '\r' && src[ca] != '\f' {
				scan = ca
				continue
			}
			gtRel := strings.IndexByte(src[ca:], '>')
			if gtRel < 0 {
				break
			}
			depth--
			scan = ca + gtRel + 1
			if depth == 0 {
				endBlock = scan
			}
		}
		if endBlock < 0 {
			pos = afterIdx
			continue
		}
		if lastCopy == 0 {
			outsideSb.Grow(n)
		}
		insideSb.WriteString(src[rel:endBlock])
		insideSb.WriteByte(' ')
		outsideSb.WriteString(src[lastCopy:rel])
		outsideSb.WriteByte(' ')
		lastCopy = endBlock
		pos = endBlock
	}
	if lastCopy == 0 {
		return "", src, false
	}
	outsideSb.WriteString(src[lastCopy:])
	return insideSb.String(), outsideSb.String(), true
}

func stripBalancedTagBlocksCSGo(src, tagLower string) string {
	_, outside, _ := splitBalancedTagBlocksCSGo(src, tagLower)
	return outside
}

func hasDivWithClassSubstrCSGo(src, classSubLower string) bool {
	if src == "" || indexFoldASCIICSGo(src, classSubLower) < 0 {
		return false
	}
	found := false
	scanOpenTagsLinearCSGo(src, "div", maxHTMLScanCharsCSGo, func(attrs string) bool {
		cls := readSimpleTagAttrCSGo(attrs, "class")
		if indexFoldASCIICSGo(cls, classSubLower) >= 0 {
			found = true
			return false
		}
		return true
	})
	return found
}

func stripDivsWithClassSubstrCSGo(src, classSubLower string) string {
	if src == "" || indexFoldASCIICSGo(src, classSubLower) < 0 {
		return src
	}
	var sb strings.Builder
	lastCopy := 0
	pos := 0
	n := len(src)
	for pos < n {
		rel := indexFoldASCIICSGoFrom(src, "<div", pos)
		if rel < 0 {
			break
		}
		after := rel + 4
		if after >= n {
			break
		}
		nb := src[after]
		if nb != '>' && nb != ' ' && nb != '\t' && nb != '\n' && nb != '\r' && nb != '\f' && nb != '/' {
			pos = after
			continue
		}
		gtRel := strings.IndexByte(src[after:], '>')
		if gtRel < 0 {
			break
		}
		openEnd := after + gtRel + 1
		cls := readSimpleTagAttrCSGo(src[after:openEnd-1], "class")
		if indexFoldASCIICSGo(cls, classSubLower) < 0 {
			pos = openEnd
			continue
		}
		depth := 1
		scan := openEnd
		endBlock := -1
		for scan < n && depth > 0 {
			nextOpen := indexFoldASCIICSGoFrom(src, "<div", scan)
			nextClose := indexFoldASCIICSGoFrom(src, "</div", scan)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + 4
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				continue
			}
			ca := nextClose + 5
			cgtRel := strings.IndexByte(src[ca:], '>')
			if cgtRel < 0 {
				break
			}
			depth--
			scan = ca + cgtRel + 1
			if depth == 0 {
				endBlock = scan
			}
		}
		if endBlock < 0 {
			pos = openEnd
			continue
		}
		if lastCopy == 0 {
			sb.Grow(n)
		}
		sb.WriteString(src[lastCopy:rel])
		sb.WriteByte(' ')
		lastCopy = endBlock
		pos = endBlock
	}
	if lastCopy == 0 {
		return src
	}
	sb.WriteString(src[lastCopy:])
	return sb.String()
}

func splitMainPrePostCSGo(src string) (mainInside, preMainOutside, postMainOutside string, found bool) {
	if src == "" || indexFoldASCIICSGo(src, "<main") < 0 {
		return "", src, "", false
	}
	const openNeedle = "<main"
	const closeNeedle = "</main"
	var insideSb strings.Builder
	var preSb strings.Builder
	var postSb strings.Builder
	lastCopy := 0
	pos := 0
	n := len(src)
	matched := 0
	for pos < n {
		rel := indexFoldASCIICSGoFrom(src, openNeedle, pos)
		if rel < 0 {
			break
		}
		afterIdx := rel + len(openNeedle)
		if afterIdx >= n {
			break
		}
		nb := src[afterIdx]
		if nb != '>' && nb != ' ' && nb != '\t' && nb != '\n' && nb != '\r' && nb != '\f' && nb != '/' {
			pos = afterIdx
			continue
		}
		depth := 1
		scan := afterIdx
		endBlock := -1
		for scan < n && depth > 0 {
			nextOpen := indexFoldASCIICSGoFrom(src, openNeedle, scan)
			nextClose := indexFoldASCIICSGoFrom(src, closeNeedle, scan)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + len(openNeedle)
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				continue
			}
			ca := nextClose + len(closeNeedle)
			if ca < n && src[ca] != '>' && src[ca] != ' ' && src[ca] != '\t' && src[ca] != '\n' && src[ca] != '\r' && src[ca] != '\f' {
				scan = ca
				continue
			}
			gtRel := strings.IndexByte(src[ca:], '>')
			if gtRel < 0 {
				break
			}
			depth--
			scan = ca + gtRel + 1
			if depth == 0 {
				endBlock = scan
			}
		}
		if endBlock < 0 {
			pos = afterIdx
			continue
		}
		insideSb.WriteString(src[rel:endBlock])
		insideSb.WriteByte(' ')
		if matched == 0 {
			preSb.WriteString(src[lastCopy:rel])
		} else {
			postSb.WriteString(src[lastCopy:rel])
			postSb.WriteByte(' ')
		}
		matched++
		lastCopy = endBlock
		pos = endBlock
	}
	if matched == 0 {
		return "", src, "", false
	}
	postSb.WriteString(src[lastCopy:])
	return insideSb.String(), preSb.String(), postSb.String(), true
}

func hasNonHeaderPasswordInputCSGo(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCIICSGo(cleanVisibleHTML, "password") < 0 {
		return false
	}
	stripped := stripBalancedTagBlocksCSGo(cleanVisibleHTML, "header")
	stripped = stripBalancedTagBlocksCSGo(stripped, "nav")
	return hasPasswordInputLinearCSGo(stripped)
}

func isPublicBidHeaderOnlyPasswordCSGo(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCIICSGo(cleanVisibleHTML, "mets-field") < 0 {
		return false
	}
	var bodyOnly string
	mainInside, preMainOutside, postMainOutside, hasMain := splitMainPrePostCSGo(cleanVisibleHTML)
	if hasMain {
		if hasPasswordInputLinearCSGo(mainInside) || hasDivWithClassSubstrCSGo(mainInside, "loginwindow") {
			return false
		}
		preOutside := stripBalancedTagBlocksCSGo(preMainOutside, "header")
		preOutside = stripBalancedTagBlocksCSGo(preOutside, "nav")
		preOutside = stripDivsWithClassSubstrCSGo(preOutside, "loginwindow")
		postOutside := stripBalancedTagBlocksCSGo(postMainOutside, "header")
		postOutside = stripBalancedTagBlocksCSGo(postOutside, "nav")
		bodyOnly = mainInside + " " + preOutside + " " + postOutside
	} else {
		bodyOnly = stripBalancedTagBlocksCSGo(cleanVisibleHTML, "header")
		bodyOnly = stripBalancedTagBlocksCSGo(bodyOnly, "nav")
	}
	if hasPasswordInputLinearCSGo(bodyOnly) {
		return false
	}
	if indexFoldASCIICSGo(bodyOnly, "mets-field") < 0 {
		return false
	}
	// Require a non-empty non-login <h1> solicitation heading in the main body.
	hasValidH1 := false
	for _, m := range reH1BlockCSGo.FindAllStringSubmatch(capStringBytesUTF8CSGo(bodyOnly, 65_536), 6) {
		h1Text := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAwareCSGo(m[1], 4096)))
		if h1Text != "" && !reLoginGateHeadingCSGo.MatchString(h1Text) {
			hasValidH1 = true
			break
		}
	}
	if !hasValidH1 {
		return false
	}
	lowBodyText := strings.ToLower(html.UnescapeString(stripTagsQuoteAwareCSGo(capStringBytesUTF8CSGo(bodyOnly, 65_536), 65_536)))
	collapsedBodyText := strings.Join(strings.Fields(lowBodyText), " ")
	for _, phrase := range []string{
		"register to download",
		"must be logged in",
		"sign in to view",
		"log in to view",
		"login to view",
		"sign in to download",
		"log in to download",
		"login to download",
		"sign in to bid",
		"log in to bid",
		"login to bid",
		"login required",
	} {
		if strings.Contains(collapsedBodyText, phrase) {
			return false
		}
	}
	return true
}

func isSamlLoginWithPasswordCSGo(finalURL, rawHTML, precomputedVisible string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
	if indexFoldASCIICSGo(boundedRaw, "password") < 0 {
		return false
	}
	hasSamlURL := indexFoldASCIICSGo(finalURL, "/idp/profile/saml2/") >= 0 ||
		indexFoldASCIICSGo(finalURL, "/saml2/") >= 0 ||
		indexFoldASCIICSGo(finalURL, "samlrequest") >= 0
	hasSamlRaw := hasSamlURL ||
		indexFoldASCIICSGo(boundedRaw, "samlrequest") >= 0 ||
		indexFoldASCIICSGo(boundedRaw, "/idp/profile/saml2/") >= 0 ||
		indexFoldASCIICSGo(boundedRaw, "/saml2/") >= 0
	if !hasSamlRaw {
		return false
	}
	visible := precomputedVisible
	if visible == "" {
		visible = stripVisibleHTMLDropBlocksLinearCSGo(boundedRaw)
	}
	if !hasPasswordInputLinearCSGo(visible) {
		return false
	}
	if !hasSamlURL &&
		indexFoldASCIICSGo(visible, "samlrequest") < 0 &&
		indexFoldASCIICSGo(visible, "/idp/profile/saml2/") < 0 &&
		indexFoldASCIICSGo(visible, "/saml2/") < 0 {
		return false
	}
	return !hasRichSchemaJSONLDCSGo(boundedRaw)
}

func hasNonEmptyElementMatchingCSGo(rawHTML string, matchTagAndAttrs func(tagLower, attrs string) bool) bool {
	if rawHTML == "" {
		return false
	}
	src := stripVisibleHTMLDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
	n := len(src)
	pos := 0
	for pos < n {
		relLt := strings.IndexByte(src[pos:], '<')
		if relLt < 0 {
			break
		}
		lt := pos + relLt
		if lt+2 >= n {
			break
		}
		if src[lt+1] == '!' && lt+3 < n && src[lt+2] == '-' && src[lt+3] == '-' {
			relEnd := strings.Index(src[lt+4:], "-->")
			if relEnd < 0 {
				break
			}
			pos = lt + 4 + relEnd + 3
			continue
		}
		if src[lt+1] == '/' || src[lt+1] == '!' || src[lt+1] == '?' {
			pos = lt + 1
			continue
		}
		nameStart := lt + 1
		nameEnd := nameStart
		for nameEnd < n {
			c := src[nameEnd]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				break
			}
			nameEnd++
		}
		if nameEnd == nameStart || nameEnd >= n {
			pos = lt + 1
			continue
		}
		after := src[nameEnd]
		if after != '>' && after != ' ' && after != '\t' && after != '\n' && after != '\r' && after != '\f' && after != '/' {
			pos = lt + 1
			continue
		}
		tagLower := strings.ToLower(src[nameStart:nameEnd])
		cur := nameEnd
		var quote byte
		openEnd := -1
		for cur < n {
			ch := src[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				openEnd = cur + 1
				break
			}
			cur++
		}
		if openEnd < 0 {
			break
		}
		attrEnd := openEnd - 1
		if attrEnd > nameEnd && src[attrEnd-1] == '/' {
			pos = openEnd
			continue
		}
		attrs := src[nameEnd:attrEnd]
		if !matchTagAndAttrs(tagLower, attrs) {
			pos = openEnd
			continue
		}
		innerLimit := openEnd + 131_072
		if innerLimit > n {
			innerLimit = n
		}
		openNeedle := "<" + tagLower
		closeNeedle := "</" + tagLower
		depth := 1
		scan := openEnd
		innerEnd := -1
		for scan < innerLimit && depth > 0 {
			nextOpen := indexFoldASCIICSGoFrom(src[:innerLimit], openNeedle, scan)
			nextClose := indexFoldASCIICSGoFrom(src[:innerLimit], closeNeedle, scan)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + len(openNeedle)
				if na < innerLimit && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					oc := na
					var oq byte
					oEnd := -1
					for oc < innerLimit {
						ch := src[oc]
						if oq != 0 {
							if ch == oq {
								oq = 0
							}
						} else if ch == '"' || ch == '\'' {
							oq = ch
						} else if ch == '>' {
							oEnd = oc + 1
							break
						}
						oc++
					}
					if oEnd > 0 {
						if src[oEnd-2] != '/' {
							depth++
						}
						scan = oEnd
						continue
					}
				}
				scan = na
				continue
			}
			ca := nextClose + len(closeNeedle)
			if ca < innerLimit && src[ca] != '>' && src[ca] != ' ' && src[ca] != '\t' && src[ca] != '\n' && src[ca] != '\r' && src[ca] != '\f' {
				scan = ca
				continue
			}
			gtRel := strings.IndexByte(src[ca:innerLimit], '>')
			if gtRel < 0 {
				break
			}
			depth--
			if depth == 0 {
				innerEnd = nextClose
				break
			}
			scan = ca + gtRel + 1
		}
		if innerEnd > openEnd {
			inner := src[openEnd:innerEnd]
			plain := stripTagsQuoteAwareCSGo(inner, 65_536)
			plain = html.UnescapeString(plain)
			plain = strings.TrimSpace(plain)
			if plain != "" {
				return true
			}
		}
		pos = openEnd
	}
	return false
}

func hasLaserficheDocumentRowsCSGo(boundedRaw string) bool {
	if indexFoldASCIICSGo(boundedRaw, "ocrtext") >= 0 ||
		indexFoldASCIICSGo(boundedRaw, "metadatapanel") >= 0 ||
		indexFoldASCIICSGo(boundedRaw, "doctext") >= 0 {
		if hasNonEmptyElementMatchingCSGo(boundedRaw, func(tagLower, attrs string) bool {
			if tagLower != "div" && tagLower != "span" && tagLower != "p" && tagLower != "section" && tagLower != "td" {
				return false
			}
			if indexFoldASCIICSGo(attrs, "ocrtext") < 0 &&
				indexFoldASCIICSGo(attrs, "metadatapanel") < 0 &&
				indexFoldASCIICSGo(attrs, "doctext") < 0 {
				return false
			}
			id := strings.ToLower(readSimpleTagAttrCSGo(attrs, "id"))
			if id == "ocrtext" || id == "metadatapanel" {
				return true
			}
			cls := strings.ToLower(readSimpleTagAttrCSGo(attrs, "class"))
			for _, tok := range strings.Fields(cls) {
				if tok == "doctext" {
					return true
				}
			}
			return false
		}) {
			return true
		}
	}
	hasDocLink := false
	scanOpenTagsLinearCSGo(boundedRaw, "a", maxHTMLScanCharsCSGo, func(attrs string) bool {
		href := strings.ToLower(readSimpleTagAttrCSGo(attrs, "href"))
		if strings.Contains(href, "docview.aspx") || strings.Contains(href, "electronicfile.aspx") {
			hasDocLink = true
			return false
		}
		return true
	})
	return hasDocLink
}

func isLaserficheEmptyShellCSGo(finalURL, rawHTML string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
	if (strings.Contains(boundedRaw, "STR_ERROR_PAGE_TITLE") || strings.Contains(boundedRaw, "INDEX_COOKIE_WARNING")) &&
		!hasRichSchemaJSONLDCSGo(boundedRaw) {
		return true
	}
	if strings.Contains(boundedRaw, "STR_VIDEO_LINK_DESCRIPTION") &&
		!hasLaserficheDocumentRowsCSGo(boundedRaw) &&
		!hasRichSchemaJSONLDCSGo(boundedRaw) {
		return true
	}
	if indexFoldASCIICSGo(finalURL, "/weblink/") >= 0 &&
		(indexFoldASCIICSGo(finalURL, "cookiecheck.aspx") >= 0 ||
			indexFoldASCIICSGo(finalURL, "?cr=1") >= 0 ||
			indexFoldASCIICSGo(finalURL, "&cr=1") >= 0) {
		return !hasLaserficheDocumentRowsCSGo(boundedRaw)
	}
	return false
}

func hasNonEmptyH1CSGo(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCIICSGo(cleanVisibleHTML, "<h1") < 0 {
		return false
	}
	for _, m := range reH1BlockCSGo.FindAllStringSubmatch(capStringBytesUTF8CSGo(cleanVisibleHTML, 131_072), 4) {
		if len(m) == 2 {
			txt := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAwareCSGo(m[1], 4096)))
			if txt != "" {
				return true
			}
		}
	}
	return false
}

func isMediaOnlyIframeHostsCSGo(hosts []string) bool {
	if len(hosts) == 0 {
		return false
	}
	for _, h := range hosts {
		lh := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
		switch lh {
		case "youtube.com",
			"www.youtube.com",
			"m.youtube.com",
			"youtube-nocookie.com",
			"www.youtube-nocookie.com",
			"youtu.be",
			"player.vimeo.com",
			"vimeo.com",
			"fast.wistia.net",
			"fast.wistia.com",
			"open.spotify.com",
			"w.soundcloud.com",
			"maps.google.com",
			"www.google.com":
			continue
		default:
			if strings.HasSuffix(lh, ".youtube.com") || strings.HasSuffix(lh, ".youtube-nocookie.com") || strings.HasSuffix(lh, ".vimeo.com") {
				continue
			}
			return false
		}
	}
	return true
}

func hasATSWidgetHostCSGo(hosts, srcs []string) bool {
	for _, h := range hosts {
		if reWidgetSameHostHintCSGo.MatchString(h) {
			return true
		}
	}
	for _, s := range srcs {
		if reWidgetSameHostHintCSGo.MatchString(s) {
			return true
		}
	}
	return false
}

func isPacerLoginWallCSGo(finalURL, rawHTML, proseOnly, title string, words int) bool {
	lowURL := strings.ToLower(finalURL)
	if rawHTML != "" {
		boundedRaw := capStringBytesUTF8CSGo(rawHTML, 262_144)
		if indexFoldASCIICSGo(boundedRaw, "log in to pcl") < 0 && indexFoldASCIICSGo(boundedRaw, "log in to pacer systems") < 0 {
			return false
		}
		if hasRichSchemaJSONLDCSGo(boundedRaw) {
			return false
		}
		vis := stripVisibleHTMLDropBlocksLinearCSGo(boundedRaw)
		if indexFoldASCIICSGo(vis, "<pre") >= 0 || indexFoldASCIICSGo(vis, "<code") >= 0 {
			vis = stripWafDropBlocksLinearCSGo(vis, false, false)
		}
		if indexFoldASCIICSGo(vis, "log in to pcl") < 0 && indexFoldASCIICSGo(vis, "log in to pacer systems") < 0 {
			return false
		}
		if hasPasswordInputLinearCSGo(vis) ||
			strings.Contains(lowURL, "pcl.uscourts.gov") ||
			strings.Contains(lowURL, "pacer.login.uscourts.gov") ||
			words < 200 ||
			indexFoldASCIICSGo(title, "pacer") >= 0 {
			return true
		}
		return false
	}
	if strings.Contains(lowURL, "pcl.uscourts.gov") || strings.Contains(lowURL, "pacer.login.uscourts.gov") {
		return indexFoldASCIICSGo(proseOnly, "log in to pcl") >= 0 || indexFoldASCIICSGo(proseOnly, "log in to pacer systems") >= 0
	}
	return false
}

func hasNonEmptySpanOrDivIDCSGo(boundedRaw, idNeedleLower string) bool {
	if boundedRaw == "" || idNeedleLower == "" || indexFoldASCIICSGo(boundedRaw, idNeedleLower) < 0 {
		return false
	}
	return hasNonEmptyElementMatchingCSGo(boundedRaw, func(tagLower, attrs string) bool {
		if tagLower != "span" && tagLower != "div" {
			return false
		}
		if indexFoldASCIICSGo(attrs, idNeedleLower) < 0 {
			return false
		}
		id := strings.ToLower(readSimpleTagAttrCSGo(attrs, "id"))
		return id != "" && strings.Contains(id, idNeedleLower)
	})
}

func isAccelaEmptyShellCSGo(finalURL, rawHTML, title string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
	isAccelaHostOrPath := indexFoldASCIICSGo(finalURL, "accela.com") >= 0 ||
		indexFoldASCIICSGo(finalURL, "/citizenaccess/") >= 0
	isAccelaTitle := indexFoldASCIICSGo(title, "accela citizen access") >= 0 ||
		indexFoldASCIICSGo(boundedRaw, "accela citizen access") >= 0
	isDefaultAspx := indexFoldASCIICSGo(finalURL, "/default.aspx") >= 0
	hasMsgBar := indexFoldASCIICSGo(boundedRaw, "message bar") >= 0
	hasAspNetForm := indexFoldASCIICSGo(boundedRaw, "aspnetform") >= 0
	hasAccelaMarker := isAccelaHostOrPath || isAccelaTitle ||
		(hasAspNetForm && hasMsgBar && indexFoldASCIICSGo(boundedRaw, "accela") >= 0)

	if !(hasAccelaMarker && (isDefaultAspx || (hasMsgBar && hasAspNetForm))) {
		return false
	}
	if hasNonEmptySpanOrDivIDCSGo(boundedRaw, "lblpermitnumber") ||
		hasNonEmptySpanOrDivIDCSGo(boundedRaw, "lblpermittype") ||
		hasNonEmptySpanOrDivIDCSGo(boundedRaw, "divworklocation") ||
		hasNonEmptySpanOrDivIDCSGo(boundedRaw, "divprojectdescription") ||
		hasRichSchemaJSONLDCSGo(boundedRaw) {
		return false
	}
	return true
}

func hasAnubisPoWMarkersCSGo(lowerBody string) bool {
	if lowerBody == "" {
		return false
	}
	hasPhrase := strings.Contains(lowerBody, "making sure you're not a bot") ||
		strings.Contains(lowerBody, "making sure you&#39;re not a bot") ||
		strings.Contains(lowerBody, "making sure you&#x27;re not a bot")
	hasScriptOrAsset := strings.Contains(lowerBody, `id="anubis_version"`) ||
		strings.Contains(lowerBody, `id='anubis_version'`) ||
		strings.Contains(lowerBody, `id="anubis_challenge"`) ||
		strings.Contains(lowerBody, `id='anubis_challenge'`) ||
		strings.Contains(lowerBody, "/.within.website/x/xess/")
	if hasPhrase && (strings.Contains(lowerBody, "anubis") || hasScriptOrAsset) {
		return true
	}
	return hasScriptOrAsset && strings.Contains(lowerBody, "/.within.website/x/xess/") &&
		(strings.Contains(lowerBody, `id="anubis_version"`) || strings.Contains(lowerBody, `id='anubis_version'`) ||
			strings.Contains(lowerBody, `id="anubis_challenge"`) || strings.Contains(lowerBody, `id='anubis_challenge'`))
}

func hasHashcashPoWMarkersCSGo(lowerBody string) bool {
	if lowerBody == "" {
		return false
	}
	if strings.Contains(lowerBody, "/__challenge/challenge.js") {
		return true
	}
	if !strings.Contains(lowerBody, "<script") || !strings.Contains(lowerBody, "hashcash_config") {
		return false
	}
	return strings.Contains(lowerBody, "window.hashcash_config") ||
		reHashcashConfigAssignCSGo.MatchString(lowerBody)
}

func isChamberMasterEmptyMnContentCSGo(rawHTML string) bool {
	if !hasDivWithClassSubstrCSGo(rawHTML, "mn-content") {
		return false
	}
	return !hasNonEmptyElementMatchingCSGo(rawHTML, func(tagLower, attrs string) bool {
		if tagLower != "div" {
			return false
		}
		cls := strings.ToLower(readSimpleTagAttrCSGo(attrs, "class"))
		for _, tok := range strings.Fields(cls) {
			if tok == "mn-content" {
				return true
			}
		}
		return false
	})
}

func isEmptyMainDataBasepathShellCSGo(rawHTML string) bool {
	if (indexFoldASCIICSGo(rawHTML, `id="main"`) < 0 && indexFoldASCIICSGo(rawHTML, `id='main'`) < 0) ||
		indexFoldASCIICSGo(rawHTML, "data-basepath=") < 0 {
		return false
	}
	matchedOpenTag := false
	hasNonEmpty := hasNonEmptyElementMatchingCSGo(rawHTML, func(tagLower, attrs string) bool {
		if tagLower != "div" && tagLower != "main" && tagLower != "section" {
			return false
		}
		if indexFoldASCIICSGo(attrs, "data-basepath") < 0 {
			return false
		}
		if strings.ToLower(readSimpleTagAttrCSGo(attrs, "id")) != "main" {
			return false
		}
		if readSimpleTagAttrCSGo(attrs, "data-basepath") == "" && indexFoldASCIICSGo(attrs, "data-basepath=") < 0 {
			return false
		}
		matchedOpenTag = true
		return true
	})
	return matchedOpenTag && !hasNonEmpty
}

func isWildApricotLoginOnlyShellCSGo(rawHTML string) bool {
	lowRaw := strings.ToLower(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
	if !strings.Contains(lowRaw, "wagadgetloginbutton") {
		return false
	}
	if strings.Contains(lowRaw, "wagadgetevents") ||
		strings.Contains(lowRaw, "wagadgetupcomingevents") ||
		strings.Contains(lowRaw, "wagadgetmemberdirectory") ||
		strings.Contains(lowRaw, "wagadgetcontent") {
		return false
	}
	return true
}

func isStatusIOErrorJSONBody(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	low := strings.ToLower(capStringBytesUTF8CSGo(trimmed, 8_192))
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	return reStatusPageNotFoundJSONCSGo.MatchString(low)
}

func stripHTMLCommentsLinearCSGo(s string) string {
	first := strings.Index(s, "<!--")
	if first < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) / 2)
	pos := 0
	for pos < len(s) {
		rel := strings.Index(s[pos:], "<!--")
		if rel < 0 {
			sb.WriteString(s[pos:])
			break
		}
		start := pos + rel
		endRel := strings.Index(s[start+4:], "-->")
		if endRel < 0 {
			sb.WriteString(s[pos:])
			break
		}
		sb.WriteString(s[pos:start])
		sb.WriteByte(' ')
		pos = start + 4 + endRel + 3
	}
	return sb.String()
}

func stripVisibleSoft404NoiseCSGo(cleanVisibleHTML string) string {
	stripped := stripHTMLCommentsLinearCSGo(cleanVisibleHTML)
	if indexFoldASCIICSGo(stripped, "</head") >= 0 {
		stripped = reHeadBlockCSGo.ReplaceAllString(stripped, " ")
	}
	if indexFoldASCIICSGo(stripped, "</pre") >= 0 ||
		indexFoldASCIICSGo(stripped, "</code") >= 0 ||
		indexFoldASCIICSGo(stripped, "</blockquote") >= 0 ||
		indexFoldASCIICSGo(stripped, "</textarea") >= 0 {
		stripped = stripWafDropBlocksLinearCSGo(stripped, false, false)
	}
	return stripped
}

func isNonEmptyJSONErrorValCSGo(v any) bool {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv) != ""
	case map[string]any:
		return len(tv) > 0
	case []any:
		return len(tv) > 0
	case bool:
		return tv
	default:
		return false
	}
}

func isAPIErrorJSONNestedResultCSGo(m map[string]any, depth int) (hasErr bool, hasData bool) {
	if len(m) == 0 || depth > 3 {
		return false, false
	}
	for k, v := range m {
		lk := strings.ToLower(k)
		// servicenotification: NSF Awards API error envelope {"response":{"serviceNotification":[...]}}.
		if lk == "error" || lk == "errors" || lk == "err" || lk == "errormessage" || lk == "webserviceerror" || lk == "servicenotification" {
			if isNonEmptyJSONErrorValCSGo(v) {
				hasErr = true
			}
			continue
		}
		if lk == "message" || lk == "status" || lk == "queryrows" || lk == "count" || lk == "code" {
			continue
		}
		if lk == "results" || lk == "result" || lk == "response" {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				return false, true
			}
			if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
				subErr, subData := isAPIErrorJSONNestedResultCSGo(sub, depth+1)
				if subData {
					return false, true
				}
				if subErr {
					hasErr = true
				} else {
					return false, true
				}
			}
			continue
		}
		if arr, ok := v.([]any); ok {
			if len(arr) > 0 {
				return false, true
			}
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			if len(sub) > 0 {
				return false, true
			}
			continue
		}
		return false, true
	}
	return hasErr, hasData
}

func stripXSSIJSONPrefixCSGo(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "])}while(1);</x>") {
		return strings.TrimSpace(trimmed[len("])}while(1);</x>"):])
	}
	if strings.HasPrefix(trimmed, "])}while(1);") {
		return strings.TrimSpace(trimmed[len("])}while(1);"):])
	}
	return trimmed
}

func isAPIErrorJSONArrayItemCSGo(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	hasErr := false
	hasStatus := false
	hasMsg := false
	for k, v := range m {
		lk := strings.ToLower(k)
		switch lk {
		case "title", "name", "products", "items", "results", "records", "data", "headline", "url":
			return false
		case "error_code", "errorcode", "error", "errors", "err", "errormessage", "fault":
			if isNonEmptyJSONErrorValCSGo(v) {
				hasErr = true
			}
		case "status":
			if num, ok := v.(float64); ok && num >= 400 && num <= 599 {
				hasStatus = true
			}
		case "message", "detail":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				hasMsg = true
			}
		}
	}
	return hasErr || (hasStatus && hasMsg)
}

func isAPIErrorJSONShellCSGo(raw string) bool {
	trimmed := stripXSSIJSONPrefixCSGo(raw)
	if len(trimmed) < 2 || len(trimmed) > 8192 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return false
	}
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	if trimmed[0] == '[' {
		var arr []any
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil || len(arr) == 0 || len(arr) > 10 {
			return false
		}
		for _, el := range arr {
			m, ok := el.(map[string]any)
			if !ok || !isAPIErrorJSONArrayItemCSGo(m) {
				return false
			}
		}
		return true
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || len(obj) == 0 {
		return false
	}
	hasErr := false
	hasNonErrorComplex := false
	hasProblemStatus := false
	hasProblemIdentity := false
	hasNotFoundMessage := false
	hasCodeStr := false
	hasNumericProblemCode := false
	hasDataProblemStatus := false
	for k, v := range obj {
		lk := strings.ToLower(k)
		if lk == "error" || lk == "errors" || lk == "error-list" || lk == "error_list" || lk == "err" || lk == "webserviceerror" ||
			lk == "errorcode" || lk == "errormessage" || lk == "fault" || lk == "unavailability_reason" {
			if isNonEmptyJSONErrorValCSGo(v) {
				hasErr = true
			}
		} else if lk == "content" {
			switch tv := v.(type) {
			case string:
				s := strings.ToLower(strings.TrimSpace(tv))
				if strings.Contains(s, "webkey") &&
					(strings.Contains(s, "must provide") || strings.Contains(s, "not found") || strings.Contains(s, "invalid") || strings.Contains(s, "required")) {
					hasErr = true
				} else if s != "" {
					return false
				}
			case []any:
				if len(tv) > 0 {
					return false
				}
			case map[string]any:
				if len(tv) > 0 {
					return false
				}
			}
		} else if lk == "results" || lk == "result" || lk == "response" {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				return false
			}
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				subErr, subData := isAPIErrorJSONNestedResultCSGo(m, 1)
				if subData || !subErr {
					return false
				}
				hasErr = true
			}
		} else if lk == "data" {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				return false
			}
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				if failed, okFail := m["failed"].(bool); okFail && failed {
					hasErr = true
					continue
				}
				// WordPress REST errors use {"code":"rest_*","message":"...","data":{"status":404}}
				if stNum, okSt := m["status"].(float64); okSt && stNum >= 400 && stNum <= 599 && len(m) <= 3 {
					nestedComplex := false
					for _, dv := range m {
						if _, isArr := dv.([]any); isArr {
							nestedComplex = true
						} else if _, isMap := dv.(map[string]any); isMap {
							nestedComplex = true
						}
					}
					if !nestedComplex {
						hasDataProblemStatus = true
						continue
					}
				}
				return false
			}
		} else if lk == "rows" || lk == "records" ||
			lk == "items" || lk == "features" || lk == "docs" || lk == "feeds" || lk == "recdata" ||
			lk == "facilities" || lk == "carriers" || lk == "properties" {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				return false
			}
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				return false
			}
		} else {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				hasNonErrorComplex = true
			} else if m, ok := v.(map[string]any); ok && len(m) > 0 {
				hasNonErrorComplex = true
			}
		}
		if lk == "code" || lk == "messagenumber" {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				hasCodeStr = true
			} else if num, ok := v.(float64); ok && num > 0 {
				hasNumericProblemCode = true
			}
		}
		if lk == "status" {
			if num, ok := v.(float64); ok && num >= 400 && num <= 599 {
				hasProblemStatus = true
			}
		}
		if lk == "information" || lk == "note" {
			if s, ok := v.(string); ok && len(obj) == 1 {
				ls := strings.ToLower(s)
				if strings.Contains(ls, "rate limit") ||
					strings.Contains(ls, "api key") ||
					strings.Contains(ls, "alpha vantage") ||
					strings.Contains(ls, "call frequency") {
					hasProblemIdentity = true
					hasErr = true
				}
			}
		}
		if lk == "type" || lk == "title" || lk == "message" || lk == "detail" || lk == "description" {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				hasProblemIdentity = true
				ls := strings.ToLower(s)
				if lk == "message" && len(obj) <= 2 &&
					(strings.HasPrefix(strings.TrimSpace(ls), "403 forbidden") ||
						strings.HasPrefix(strings.TrimSpace(ls), "401 unauthorized") ||
						strings.HasPrefix(strings.TrimSpace(ls), "missing authentication token")) {
					hasErr = true
				}
				if reNotFoundBodyCSGo.MatchString(s) ||
					strings.Contains(ls, "not found") ||
					strings.Contains(ls, "does not exist") ||
					strings.Contains(ls, "unavailable") {
					hasNotFoundMessage = true
				}
			}
		}
	}
	if hasErr {
		return true
	}
	return (hasProblemStatus ||
		(hasCodeStr && (hasDataProblemStatus || (hasNotFoundMessage && len(obj) <= 6))) ||
		(hasNumericProblemCode && hasNotFoundMessage && len(obj) <= 6) ||
		(hasNotFoundMessage && len(obj) <= 2)) && hasProblemIdentity && !hasNonErrorComplex
}

func isXMLShortErrorShellCSGo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > 2048 || trimmed[0] != '<' {
		return false
	}
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	return strings.Contains(low, "<error") && strings.Contains(low, "</error>")
}

func hasSecurityTxtContactCSGo(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		clean := strings.TrimSpace(strings.TrimPrefix(line, "\uFEFF"))
		if clean == "" || strings.HasPrefix(clean, "#") {
			continue
		}
		if len(clean) >= 8 && strings.EqualFold(clean[:8], "contact:") && strings.TrimSpace(clean[8:]) != "" {
			return true
		}
	}
	return false
}

func isEmptyJSONResponseShellCSGo(raw string) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "\uFEFF"))
	if strings.HasPrefix(trimmed, ")]}'") {
		trimmed = strings.TrimSpace(trimmed[4:])
	}
	if len(trimmed) < 2 || len(trimmed) > 8192 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return false
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return false
	}
	hasEmptyContainer := false
	hasContent := false
	var inspect func(v any, inMeta bool, allowPosNum bool)
	inspect = func(v any, inMeta bool, allowPosNum bool) {
		if hasContent {
			return
		}
		switch tv := v.(type) {
		case []any:
			if len(tv) == 0 {
				hasEmptyContainer = true
			} else {
				hasContent = true
			}
		case map[string]any:
			if len(tv) == 0 {
				hasEmptyContainer = true
				return
			}
			for k, val := range tv {
				lk := strings.ToLower(k)
				if lk == "type" {
					if s, ok := val.(string); ok && strings.EqualFold(strings.TrimSpace(s), "FeatureCollection") {
						continue
					}
				}
				isPaginationIndex := lk == "page" || lk == "pages" || lk == "per_page" ||
					lk == "limit" || lk == "offset" || lk == "skip" || lk == "top" || lk == "start" ||
					lk == "status-code" || lk == "status_code"
				isMetaKey := inMeta || isPaginationIndex || lk == "meta" || lk == "metadata" || lk == "pagination" ||
					lk == "total" || lk == "@total" || lk == "totalrecords" || lk == "total_records" || lk == "total-count" ||
					lk == "total_count" || lk == "totalpages" || lk == "recordcount" || lk == "hit_count" ||
					lk == "num_results" || lk == "resultcount" || lk == "section" ||
					lk == "searchresultcount" || lk == "searchresultcountall" || lk == "totalcount" ||
					lk == "totalitems" || lk == "total_items" || lk == "totalgames" || lk == "total_games" ||
					lk == "totalelements" || lk == "total_elements" ||
					lk == "numbermatched" || lk == "numberreturned" ||
					lk == "next" || lk == "previous" || lk == "@odata.context" ||
					lk == "count" || lk == "value" || lk == "api_version" || lk == "version" || lk == "status"
				isContainerKey := lk == "hits" || lk == "result" || lk == "results" || lk == "response" || lk == "data" || lk == "items" ||
					lk == "records" || lk == "rows" || lk == "organizations" || lk == "opportunitiesdata" ||
					lk == "recdata" || lk == "idgroup" || lk == "features" || lk == "docs" ||
					lk == "entries" || lk == "feeds" || lk == "products" || lk == "itemsummaries" ||
					lk == "vulnerabilities" ||
					lk == "playlist" || lk == "media" || lk == "searchresult" || lk == "searchresultitems" ||
					lk == "getpressreleaselistresult" || lk == "geteventlistresult" ||
					lk == "_embedded"
				_, isEmptySlice := val.([]any)
				isEmptyArrVal := isEmptySlice && len(val.([]any)) == 0
				if isContainerKey || isMetaKey || isEmptyArrVal {
					inspect(val, isMetaKey, allowPosNum || isPaginationIndex)
				} else {
					hasContent = true
					return
				}
			}
		case float64:
			if (!inMeta || tv != 0) && !(allowPosNum && tv >= 0) {
				hasContent = true
			}
		case string:
			if !inMeta && strings.TrimSpace(tv) != "" {
				hasContent = true
			}
		case bool:
			if !inMeta || tv {
				hasContent = true
			}
		case nil:
			// nil inside meta/container is empty
		default:
			hasContent = true
		}
	}
	inspect(parsed, false, false)
	return hasEmptyContainer && !hasContent
}

func isEmptySDNListShellCSGo(raw string) bool {
	trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "\uFEFF"))
	if len(trimmed) == 0 || len(trimmed) > 65536 || trimmed[0] != '<' {
		return false
	}
	headLen := len(trimmed)
	if headLen > 4096 {
		headLen = 4096
	}
	head := strings.ToLower(trimmed[:headLen])
	if !strings.Contains(head, "<sdnlist") {
		return false
	}
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	return !strings.Contains(low, "<sdnentry")
}

func isEmptyXMLFeedShellCSGo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > 8192 || trimmed[0] != '<' {
		return false
	}
	low := strings.ToLower(trimmed)
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	if strings.Contains(low, "<nlmsearchresult") {
		return !strings.Contains(low, "<document")
	}
	if strings.Contains(low, "<courseinfo") {
		return !strings.Contains(low, "<course ") && !strings.Contains(low, "<course>") && !strings.Contains(low, "<program")
	}
	if strings.Contains(low, "<urlset") {
		return !strings.Contains(low, "<url>") && !strings.Contains(low, "<url ")
	}
	if strings.Contains(low, "<sdnlist") {
		return !strings.Contains(low, "<sdnentry")
	}
	if !strings.Contains(low, "<feed") && !strings.Contains(low, "<rss") {
		return false
	}
	return !strings.Contains(low, "<entry") && !strings.Contains(low, "<item")
}

func isProtectedWPJSONShellCSGo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 || len(trimmed) > 8192 || trimmed[0] != '{' {
		return false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil || parsed == nil {
		return false
	}
	contentObj, ok := parsed["content"].(map[string]any)
	if !ok {
		return false
	}
	prot, _ := contentObj["protected"].(bool)
	rendered, _ := contentObj["rendered"].(string)
	return prot && strings.TrimSpace(rendered) == ""
}

// ClassifyContentState classifies a response into `"active"`, `"closed_posting"`, `"soft_404"`, `"temporarily_unavailable"`,
// `"login_wall"`, or `"empty_shell"`
// while applying word-count and structural vetoes so technical articles discussing HTTP 404 or authentication stay `"active"`.
func ClassifyContentState(status int, rawHTML, markdown, finalURL, title string) ContentStateResult {
	if status == 0 {
		status = 200
	}

	// 0. Deterministic ATS silent-redirect dead-link trap (e.g. Greenhouse `?error=true`)
	if strings.TrimSpace(finalURL) != "" {
		if finU, err := url.Parse(strings.TrimSpace(finalURL)); err == nil {
			finHost := strings.ToLower(finU.Hostname())
			isGhFinHost := finHost == "boards.greenhouse.io" ||
				finHost == "job-boards.greenhouse.io" ||
				finHost == "eu-boards.greenhouse.io" ||
				finHost == "job-boards.eu.greenhouse.io"
			if isGhFinHost && finU.Query().Get("error") == "true" {
				return ContentStateResult{
					State:      "closed_posting",
					Reason:     "Greenhouse redirected closed posting to ?error=true.",
					Confidence: 0.98,
				}
			}
			if strings.HasSuffix(strings.ToLower(finU.Path), "/notset.php") && finU.Query().Get("disabled") == "1" {
				return ContentStateResult{
					State:      "closed_posting",
					Reason:     "ApplicantPro job board is disabled (notset.php?disabled=1).",
					Confidence: 0.96,
				}
			}
			if (finHost == "strava.com" || finHost == "www.strava.com") &&
				strings.EqualFold(strings.TrimRight(finU.Path, "/"), "/register/free") {
				return ContentStateResult{
					State:      "login_wall",
					Reason:     "Strava /register/free is an authentication/registration redirect shell.",
					Confidence: 0.95,
				}
			}
			if (finHost == "typeform.com" || finHost == "www.typeform.com") &&
				strings.EqualFold(strings.TrimRight(finU.Path, "/"), "/explore") &&
				strings.Contains(strings.ToLower(finU.RawQuery), "typeform-incorrecturl") {
				return ContentStateResult{
					State:      "soft_404",
					Reason:     "Typeform /explore?typeform-incorrectURL is a soft-404 redirect shell.",
					Confidence: 0.95,
				}
			}
			lowPath := strings.ToLower(finU.Path)
			if strings.Contains(lowPath, "/page-not-found-sub") && !hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
				return ContentStateResult{
					State:      "soft_404",
					Reason:     "AppFolio /page-not-found-sub redirect target is a soft-404 page.",
					Confidence: 0.95,
				}
			}
			if strings.HasSuffix(strings.TrimRight(lowPath, "/"), "/sys/login") && !hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
				return ContentStateResult{
					State:      "login_wall",
					Reason:     "Wild Apricot /sys/login authentication wall.",
					Confidence: 0.92,
				}
			}
			if strings.Contains(lowPath, "/datalet.aspx") || strings.Contains(lowPath, "/commonsearch.aspx") {
				lowRawShell := strings.ToLower(rawHTML)
				if strings.Contains(lowPath, "/datalet.aspx") &&
					strings.EqualFold(finU.Query().Get("UseSearch"), "no") &&
					!strings.Contains(lowRawShell, "dataletdata") &&
					countWordsFromTextCSGo(markdown) < 50 {
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "Tyler iasWorld Datalet.aspx?UseSearch=no shell without parcel rows.",
						Confidence: 0.90,
					}
				}
				if strings.Contains(lowPath, "/commonsearch.aspx") &&
					(strings.Contains(lowRawShell, "iasworld") || strings.Contains(lowRawShell, "frmsearch")) &&
					!strings.Contains(lowRawShell, "dataletdata") &&
					countWordsFromTextCSGo(markdown) < 50 &&
					countWordsFromHTMLCSGo(rawHTML) < 40 {
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "Tyler iasWorld commonsearch.aspx search form shell without parcel rows.",
						Confidence: 0.90,
					}
				}
			}
		}
	}

	// 0b. Apollo / Magento PWA Studio client-side route redirect shell (HTTP 200 site chrome whose
	// `__APOLLO_STATE__` route entity carries a 3xx `redirect_code` to a different product URL).
	// A page that still carries its own Product/Article-class JSON-LD is real content and keeps its state.
	if status >= 200 && status < 300 && rawHTML != "" {
		if from, to, ok := ApolloRouteSoftRedirect(rawHTML); ok && !hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
			target := to
			if finU, err := url.Parse(strings.TrimSpace(finalURL)); err == nil && finU.Host != "" && finU.Scheme != "" {
				target = finU.Scheme + "://" + finU.Host + to
			}
			return ContentStateResult{
				State:      "soft_404",
				Reason:     "Client-side route redirect shell: " + from + " now redirects to " + target + " (no page content served at the requested URL).",
				Confidence: 0.93,
			}
		}
	}

	boundedMD := capStringBytesUTF8CSGo(markdown, maxHTMLScanCharsCSGo)
	withoutFences := stripMarkdownFencesOnlyCSGo(boundedMD)
	if strings.Contains(withoutFences, "</") {
		withoutFences = reProseLeakBlocksCSGo.ReplaceAllString(withoutFences, " ")
	}
	proseOnly := strings.TrimSpace(withoutFences)
	words := countWordsUpToFromTextCSGo(proseOnly, 350)

	cleanVisibleHTML := ""
	needVisibleHTML := rawHTML != "" && words < 110
	if needVisibleHTML {
		boundedRaw := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
		cleanVisibleHTML = stripVisibleHTMLDropBlocksLinearCSGo(boundedRaw)
		if strings.TrimSpace(title) == "" && cleanVisibleHTML != "" {
			title = extractRawTitle(cleanVisibleHTML)
		}
	} else if rawHTML != "" && strings.TrimSpace(title) == "" {
		title = extractRawTitle(capStringBytesUTF8CSGo(rawHTML, 32_768))
	}
	// cleanVisibleHTML is fixed from here on; several shell heuristics below ask whether it has a non-empty <h1>, so
	// scan it at most once instead of once per heuristic (each scan is O(N) over up to maxHTMLScanCharsCSGo bytes).
	cleanH1State := 0 // 0 = not yet scanned, 1 = no <h1>, 2 = non-empty <h1>
	cleanHasNonEmptyH1 := func() bool {
		if cleanH1State == 0 {
			cleanH1State = 1
			if hasNonEmptyH1CSGo(cleanVisibleHTML) {
				cleanH1State = 2
			}
		}
		return cleanH1State == 2
	}
	// Same for the visible-HTML word count, which many thin-shell heuristics consult.
	cleanWordCount := -1
	cleanVisibleWordCount := func() int {
		if cleanWordCount < 0 {
			cleanWordCount = countWordsFromHTMLCSGo(cleanVisibleHTML)
		}
		return cleanWordCount
	}

	topProse := capStringBytesUTF8CSGo(proseOnly, 900)
	topSlice := title + "\n" + topProse

	// 1. Closed / expired job posting check
	if words < 350 && reClosedPostingCSGo.MatchString(topSlice) {
		return ContentStateResult{
			State:      "closed_posting",
			Reason:     "Page indicates the job posting is closed or no longer accepting applications.",
			Confidence: 0.92,
		}
	}
	if words == 0 && cleanVisibleHTML != "" && !hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
		visibleClosed := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAwareCSGo(capStringBytesUTF8CSGo(cleanVisibleHTML, 32_768), 32_768)))
		if countWordsFromTextCSGo(visibleClosed) < 120 && reClosedPostingCSGo.MatchString(title+"\n"+visibleClosed) {
			return ContentStateResult{
				State:      "closed_posting",
				Reason:     "Page indicates the job posting or job board is closed or disabled.",
				Confidence: 0.92,
			}
		}
	}

	// 2. Soft-404 check (unambiguous 404/not-found <title> even with >= 120 words of nav chrome, OR HTTP 2xx/404/410 with compact < 120-word body & 404/not-found title/H1 or < 60-word not-found body)
	if (status >= 200 && status < 300) || status == 404 || status == 410 {
		trimmedTitle := strings.TrimSpace(title)
		if trimmedTitle != "" && (reUnambiguousErrorTitleCSGo.MatchString(trimmedTitle) || strings.EqualFold(trimmedTitle, "Page not found | AppFolio")) {
			return ContentStateResult{
				State:      "soft_404",
				Reason:     "HTTP " + strconv.Itoa(status) + " response has an unambiguous 404/Not Found <title>.",
				Confidence: 0.91,
			}
		}
	}
	if ((status >= 200 && status < 300) || status == 400 || status == 401 || status == 403 || status == 404 || status == 410 || (status >= 500 && status <= 599)) && words < 120 {
		if rawHTML != "" && (isAPIErrorJSONShellCSGo(rawHTML) || isXMLShortErrorShellCSGo(rawHTML) || isStatusIOErrorJSONBody(rawHTML)) {
			errState := "soft_404"
			if status >= 500 || status == 403 {
				errState = "temporarily_unavailable"
			}
			return ContentStateResult{
				State:      errState,
				Reason:     "HTTP " + strconv.Itoa(status) + " API response contains an error envelope without data.",
				Confidence: 0.90,
			}
		}
	}
	if ((status >= 200 && status < 300) || status == 404 || status == 410) && words < 120 {
		h1Text := ""
		if m := reSoft404H1CSGo.FindStringSubmatch(proseOnly); len(m) == 2 {
			h1Text = m[1]
		}
		headingText := strings.TrimSpace(title + " " + h1Text)
		isNotFoundHeading := headingText != "" && (reNotFoundHeadingCSGo.MatchString(headingText) || ((status == 404 || status == 410) && reNotFound404StatusHeadingCSGo.MatchString(headingText)))
		isNotFoundBody := proseOnly != "" && (reNotFoundBodyCSGo.MatchString(proseOnly) || reForumStatusSoft404CSGo.MatchString(proseOnly) || isStatusIOErrorJSONBody(proseOnly))
		if !isNotFoundBody && words < 40 && cleanVisibleHTML != "" &&
			!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
			visibleWindow := capStringBytesUTF8CSGo(stripVisibleSoft404NoiseCSGo(cleanVisibleHTML), 98_304)
			visibleBody := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAwareCSGo(visibleWindow, 98_304)))
			if countWordsFromTextCSGo(visibleBody) < 60 &&
				(reNotFoundBodyCSGo.MatchString(visibleBody) ||
					reForumStatusSoft404CSGo.MatchString(visibleBody) ||
					isStatusIOErrorJSONBody(cleanVisibleHTML) ||
					isAPIErrorJSONShellCSGo(rawHTML) ||
					isXMLShortErrorShellCSGo(rawHTML) ||
					(countWordsFromTextCSGo(visibleBody) < 20 &&
						reMetaErrorPageDescCSGo.MatchString(capStringBytesUTF8CSGo(cleanVisibleHTML, 16_384)) &&
						reGenericErrorHeadingCSGo.MatchString(visibleBody)) ||
					(countWordsFromTextCSGo(visibleBody) < 30 &&
						strings.EqualFold(strings.TrimSpace(title), "Application Error") &&
						(strings.Contains(strings.ToLower(visibleBody), "system error") ||
							strings.Contains(strings.ToLower(visibleBody), "unexpected error")))) {
				isNotFoundBody = true
			}
		}
		if isNotFoundHeading || (words < 60 && isNotFoundBody) {
			return ContentStateResult{
				State:      "soft_404",
				Reason:     "HTTP 200 response contains a Page Not Found (soft-404) body.",
				Confidence: 0.90,
			}
		}
	}

	// 2b. Temporary maintenance page (HTTP 2xx, < 250 words, present-tense site maintenance notice AND a retry
	// phrase, and no Article/Product/JobPosting-class JSON-LD).
	if status >= 200 && status < 300 && words < 250 {
		scan := title + "\n" + capStringBytesUTF8CSGo(proseOnly, 8_000)
		if words < 40 && cleanVisibleHTML != "" {
			visibleText := html.UnescapeString(stripTagsQuoteAwareCSGo(capStringBytesUTF8CSGo(cleanVisibleHTML, 64_000), 64_000))
			if countWordsFromTextCSGo(visibleText) < 250 {
				scan += "\n" + visibleText
			}
		}
		if reMaintenanceStatusCSGo.MatchString(scan) && reMaintenanceRetryCSGo.MatchString(scan) &&
			!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP 2xx response is a temporary maintenance / unavailable notice; retry later.",
				Confidence: 0.85,
			}
		}
	}
	if ((status >= 200 && status < 300) || status == 403 || status == 429 || status == 445) && rawHTML != "" && words < 120 &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
		anubisCandidate := strings.ToLower(stripWafDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, 65_536), false, false))
		if hasAnubisPoWMarkersCSGo(anubisCandidate) {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "Anubis proof-of-work anti-bot challenge interstitial.",
				Confidence: 0.92,
			}
		}
	}
	if status >= 200 && status < 300 && rawHTML != "" && words < 40 &&
		reCloudflareTitleFullCSGo.MatchString(strings.TrimSpace(title)) &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
		lowCF := strings.ToLower(stripWafDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, 65_536), false, false))
		if strings.Contains(lowCF, "enable javascript and cookies to continue") ||
			strings.Contains(lowCF, "challenges.cloudflare.com/turnstile") ||
			strings.Contains(lowCF, "cf-turnstile") ||
			strings.Contains(lowCF, "_cf_chl_opt") ||
			strings.Contains(lowCF, "challenge-platform") ||
			strings.Contains(lowCF, "checking your browser") {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP " + strconv.Itoa(status) + " response is a Cloudflare challenge interstitial.",
				Confidence: 0.92,
			}
		}
	}
	if status >= 200 && status < 300 && rawHTML != "" && words < 80 &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
		lowF5 := strings.ToLower(stripWafDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, 65_536), false, false))
		if strings.Contains(lowF5, "the requested url was rejected") &&
			strings.Contains(lowF5, "your support id is") {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP " + strconv.Itoa(status) + " response is an F5 BIG-IP ASM WAF block page.",
				Confidence: 0.92,
			}
		}
		if words < 40 && cleanVisibleWordCount() < 40 {
			lowBlockTitle := strings.ToLower(strings.TrimSpace(title))
			if lowBlockTitle == "blocked" ||
				strings.HasPrefix(lowBlockTitle, "warning: blocked") ||
				lowBlockTitle == "forbidden" ||
				strings.HasPrefix(lowBlockTitle, "forbidden - ") ||
				strings.HasPrefix(lowBlockTitle, "403 forbidden") ||
				lowBlockTitle == "access denied" ||
				strings.HasPrefix(lowBlockTitle, "access denied - ") ||
				strings.HasPrefix(lowBlockTitle, "access denied |") ||
				strings.HasPrefix(lowBlockTitle, "request blocked") {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "HTTP " + strconv.Itoa(status) + " response is a soft-block / access-denied page.",
					Confidence: 0.90,
				}
			}
		}
		if words < 25 && cleanVisibleWordCount() < 25 {
			lowVisibleCS := strings.ToLower(cleanVisibleHTML)
			if strings.Contains(lowF5, "bot-need-challenge") || strings.Contains(lowVisibleCS, "bot-need-challenge") {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "HTTP " + strconv.Itoa(status) + " response is an anti-bot challenge interstitial (bot-need-challenge).",
					Confidence: 0.90,
				}
			}
			if (strings.Contains(lowF5, "missing authentication token") || strings.Contains(lowVisibleCS, "missing authentication token") || strings.Contains(strings.ToLower(proseOnly), "missing authentication token")) &&
				!strings.Contains(lowF5, "<article") &&
				!strings.Contains(lowF5, "<table") {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "HTTP " + strconv.Itoa(status) + " thin response is a Missing Authentication Token gateway error shell.",
					Confidence: 0.90,
				}
			}
		}
		if strings.Contains(lowF5, "/__meb_verify") ||
			strings.Contains(lowF5, "/_fs-ch-") ||
			(cleanVisibleWordCount() < 80 && hasHashcashPoWMarkersCSGo(lowF5)) ||
			(strings.EqualFold(strings.TrimSpace(title), "verifying your browser") &&
				(strings.Contains(lowF5, "verify") || strings.Contains(lowF5, "challenge"))) {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP " + strconv.Itoa(status) + " response is a browser proof-of-work verification challenge.",
				Confidence: 0.92,
			}
		}
	}
	if (status == 503 || status == 402 || status == 403 || status == 406 || status == 429) && rawHTML != "" && words < 120 &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
		if status == 403 || status == 429 {
			lowChallengeRaw := strings.ToLower(stripWafDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo), false, false))
			if strings.Contains(lowChallengeRaw, "_cf_chl_opt") ||
				strings.Contains(lowChallengeRaw, "challenge-platform") ||
				strings.Contains(lowChallengeRaw, "cf-turnstile") ||
				strings.Contains(lowChallengeRaw, "challenges.cloudflare.com/turnstile") ||
				strings.Contains(lowChallengeRaw, "window.kpsdk") ||
				strings.Contains(lowChallengeRaw, "kp_uidz") ||
				strings.Contains(lowChallengeRaw, "_incapsula_resource") ||
				strings.Contains(lowChallengeRaw, "x-amzn-waf-action") ||
				(cleanVisibleWordCount() < 80 && hasHashcashPoWMarkersCSGo(lowChallengeRaw)) ||
				reCloudflareTitleFullCSGo.MatchString(strings.TrimSpace(title)) {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "HTTP " + strconv.Itoa(status) + " response is a WAF / anti-bot challenge interstitial.",
					Confidence: 0.92,
				}
			}
		}
		if status == 406 && words < 40 {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP 406 Not Acceptable response without page content.",
				Confidence: 0.90,
			}
		}
		if status == 429 && words < 40 {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP 429 rate-limit or anti-bot challenge response without page content.",
				Confidence: 0.90,
			}
		}
		scan := title + "\n" + capStringBytesUTF8CSGo(proseOnly, 8_000)
		if words < 40 && cleanVisibleHTML != "" {
			visibleText := html.UnescapeString(stripTagsQuoteAwareCSGo(capStringBytesUTF8CSGo(cleanVisibleHTML, 64_000), 64_000))
			if countWordsFromTextCSGo(visibleText) < 120 {
				scan += "\n" + visibleText
			}
		}
		if status == 503 && (reMaintenanceStatusCSGo.MatchString(scan) || reMaintenance503MarkersCSGo.MatchString(scan)) {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP 503 response is a maintenance / service-unavailable notice.",
				Confidence: 0.90,
			}
		}
		if status == 402 && reAccessRestricted402CSGo.MatchString(scan) {
			return ContentStateResult{
				State:      "temporarily_unavailable",
				Reason:     "HTTP 402 response is an access-restricted / payment-required notice.",
				Confidence: 0.90,
			}
		}
		if status == 403 {
			lowScan := strings.ToLower(scan)
			if strings.Contains(lowScan, "403") || strings.Contains(lowScan, "forbidden") ||
				strings.Contains(lowScan, "access denied") || strings.Contains(lowScan, "access restricted") {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "HTTP 403 response is a forbidden / access-denied block page.",
					Confidence: 0.90,
				}
			}
		}
	}

	// 3. Login-wall check (explicit SAML/IdP SSO password forms regardless of word count, or thin body < 110 words gated by sign-in prompt / password input)
	if (status < 400 || status == 401) && rawHTML != "" && isSamlLoginWithPasswordCSGo(finalURL, rawHTML, cleanVisibleHTML) {
		return ContentStateResult{
			State:      "login_wall",
			Reason:     "SAML/IdP SSO login page with password authentication form.",
			Confidence: 0.92,
		}
	}
	if (status < 400 || status == 401) && isPacerLoginWallCSGo(finalURL, rawHTML, proseOnly, title, words) {
		return ContentStateResult{
			State:      "login_wall",
			Reason:     "PACER / PCL portal authentication wall.",
			Confidence: 0.92,
		}
	}
	if words < 110 {
		if rawHTML != "" && isProtectedWPJSONShellCSGo(rawHTML) {
			return ContentStateResult{
				State:      "login_wall",
				Reason:     "WordPress REST post is password-protected with empty rendered content.",
				Confidence: 0.90,
			}
		}
		hasPasswordInput := hasPasswordInputLinearCSGo(cleanVisibleHTML)
		if hasPasswordInput && isPublicBidHeaderOnlyPasswordCSGo(cleanVisibleHTML) {
			hasPasswordInput = false
		}
		trimmedTitle := strings.TrimSpace(title)
		hasLoginGateHeading := trimmedTitle != "" && reLoginGateHeadingCSGo.MatchString(trimmedTitle)
		loginProse := proseOnly
		if len(loginProse) > 4096 {
			loginProse = capStringBytesUTF8CSGo(loginProse, 4096)
		}
		hasLoginGateCopy := reLoginGateCopyCSGo.MatchString(title + "\n" + loginProse)
		if !hasLoginGateCopy && hasPasswordInput && cleanVisibleHTML != "" {
			visLoginText := html.UnescapeString(stripTagsQuoteAwareCSGo(capStringBytesUTF8CSGo(cleanVisibleHTML, 32_768), 32_768))
			hasLoginGateCopy = reLoginGateCopyCSGo.MatchString(visLoginText)
		}
		hasBodyOrModalPassword := hasPasswordInput && (words < 65 || hasLoginGateHeading || (hasNonHeaderPasswordInputCSGo(cleanVisibleHTML) && (indexFoldASCIICSGo(cleanVisibleHTML, "mets-field") >= 0 || hasDivWithClassSubstrCSGo(cleanVisibleHTML, "loginwindow"))))
		if hasLoginGateCopy || hasBodyOrModalPassword ||
			(hasLoginGateHeading && words < 20 && (cleanVisibleHTML == "" || cleanVisibleWordCount() < 25) && !hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))) {
			return ContentStateResult{
				State:      "login_wall",
				Reason:     "Content is gated behind an authentication / sign-in wall.",
				Confidence: 0.90,
			}
		}
	}
	if (status < 400 || status == 401) && rawHTML != "" && words < 40 &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) &&
		isWildApricotLoginOnlyShellCSGo(rawHTML) {
		return ContentStateResult{
			State:      "login_wall",
			Reason:     "Wild Apricot login-only gadget shell without public member or event content.",
			Confidence: 0.90,
		}
	}
	if status == 403 && words < 40 &&
		!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) &&
		(cleanVisibleHTML == "" || cleanVisibleWordCount() < 40) {
		return ContentStateResult{
			State:      "temporarily_unavailable",
			Reason:     "HTTP 403 response has an empty or WAF-only body without page content.",
			Confidence: 0.90,
		}
	}

	// 4. Unrendered thin `<iframe>` or SPA/empty-feed shell check
	if status >= 300 && status < 400 && status != 304 {
		return ContentStateResult{
			State:      "empty_shell",
			Reason:     "HTTP " + strconv.Itoa(status) + " unresolved redirect response.",
			Confidence: 0.90,
		}
	}
	if status >= 200 && status < 300 && status != 204 && words == 0 && strings.TrimSpace(rawHTML) == "" && strings.TrimSpace(title) == "" {
		return ContentStateResult{
			State:      "empty_shell",
			Reason:     "HTTP 2xx response has an empty body.",
			Confidence: 0.90,
		}
	}
	if ((status >= 200 && status < 300) || status == 404 || status == 410) && rawHTML != "" {
		if (words < 120 && (isEmptyJSONResponseShellCSGo(rawHTML) || isEmptyXMLFeedShellCSGo(rawHTML))) || isEmptySDNListShellCSGo(rawHTML) {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "HTTP 2xx feed/JSON response has an empty result set / empty object shell.",
				Confidence: 0.90,
			}
		}
		if words < 80 && !strings.Contains(proseOnly, "| API Key |") && strings.Contains(strings.ToLower(finalURL), "apis.guru/v2/list.json") {
			trimmedPrefix := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawHTML), "\uFEFF"))
			if strings.HasPrefix(trimmedPrefix, "{") {
				var completeObj any
				if err := json.Unmarshal([]byte(trimmedPrefix), &completeObj); err != nil {
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "Truncated APIs.guru list.json prefix contains 0 complete API entries.",
						Confidence: 0.90,
					}
				}
			}
		}
	}
	if status >= 200 && status < 300 && words < 10 {
		trimmedRaw := strings.TrimSpace(rawHTML)
		if trimmedRaw == "" {
			trimmedRaw = strings.TrimSpace(proseOnly)
		}
		if trimmedRaw != "" &&
			strings.HasPrefix(trimmedRaw, "error=") &&
			!strings.HasPrefix(trimmedRaw, "error=0\n") &&
			!strings.HasPrefix(trimmedRaw, "error=0\r") &&
			trimmedRaw != "error=0" &&
			!strings.Contains(trimmedRaw, "<") {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "OpenGTINdb query returned a non-zero error status without product data.",
				Confidence: 0.90,
			}
		}
	}
	if status >= 200 && status < 300 && words < 80 {
		if strings.Contains(proseOnly, "No matching KEV entry found for ") {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "CISA KEV CVE filter matched 0 catalog entries.",
				Confidence: 0.90,
			}
		}
		if strings.Contains(proseOnly, "No complete API entries fit within the bounded prefix.") {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "Truncated APIs.guru list.json prefix contains 0 complete API entries.",
				Confidence: 0.90,
			}
		}
	}
	if status >= 200 && status < 300 && rawHTML != "" {
		if isLaserficheEmptyShellCSGo(finalURL, rawHTML) {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "Laserfiche WebLink cookie-check / ?cr=1 error shell without substantive document rows.",
				Confidence: 0.90,
			}
		}
		if isAccelaEmptyShellCSGo(finalURL, rawHTML, title) {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "Accela Citizen Access Default.aspx / Message Bar shell without permit data.",
				Confidence: 0.90,
			}
		}
	}
	if status >= 200 && status < 300 && words < 200 && rawHTML != "" &&
		indexFoldASCIICSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo), "fallback_tracking_number") >= 0 &&
		indexFoldASCIICSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo), "narvar") >= 0 {
		lowCleanNarvar := strings.ToLower(cleanVisibleHTML)
		if strings.Contains(lowCleanNarvar, "fallback_tracking_number") &&
			strings.Contains(lowCleanNarvar, "your delivery status is temporarily unavailable") {
			return ContentStateResult{
				State:      "empty_shell",
				Reason:     "Unhydrated Narvar tracking template shell (fallback_tracking_number without tracking payload).",
				Confidence: 0.90,
			}
		}
	}
	if status >= 200 && status < 300 {
		if secU, err := url.Parse(strings.TrimSpace(finalURL)); err == nil &&
			strings.HasSuffix(strings.ToLower(secU.Path), "/security.txt") {
			secBody := rawHTML
			if secBody == "" {
				secBody = markdown
			}
			if secBody != "" &&
				!strings.Contains(strings.ToLower(secBody), "<html") &&
				!hasSecurityTxtContactCSGo(secBody) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "RFC 9116 security.txt response lacks any required Contact: directive.",
					Confidence: 0.90,
				}
			}
		}
	}
	if status >= 200 && status < 300 && words < 250 && rawHTML != "" &&
		indexFoldASCIICSGo(capStringBytesUTF8CSGo(rawHTML, 262_144), "<app-root") >= 0 {
		boundedRawApp := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
		if !hasRichSchemaJSONLDCSGo(boundedRawApp) {
			visApp := cleanVisibleHTML
			if visApp == "" {
				visApp = stripVisibleHTMLDropBlocksLinearCSGo(capStringBytesUTF8CSGo(rawHTML, 262_144))
			}
			lowVisApp := strings.ToLower(visApp)
			hasArtOrTableApp := strings.Contains(lowVisApp, "<article") || strings.Contains(lowVisApp, "<table")
			if !hasArtOrTableApp && indexFoldASCIICSGo(visApp, "<app-root") >= 0 && !hasNonEmptyH1CSGo(visApp) && reEmptyAppRootCSGo.MatchString(capStringBytesUTF8CSGo(visApp, 262_144)) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unhydrated Angular <app-root></app-root> CSR shell without rendered content.",
					Confidence: 0.88,
				}
			}
		}
	}
	if status >= 200 && status < 300 && words < 110 && rawHTML != "" {
		boundedRaw110 := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
		if !hasRichSchemaJSONLDCSGo(boundedRaw110) {
			lowClean110 := strings.ToLower(cleanVisibleHTML)
			hasArtOrTable := strings.Contains(lowClean110, "<article") || strings.Contains(lowClean110, "<table")
			hasH1 := cleanHasNonEmptyH1()
			headSample64 := capStringBytesUTF8CSGo(rawHTML, 65_536)
			if words < 80 && !hasArtOrTable && !hasH1 && strings.Contains(headSample64, "<!-- layout: page-react.html -->") {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unhydrated React layout shell (page-react.html) without heading or article content.",
					Confidence: 0.88,
				}
			}
			if indexFoldASCIICSGo(cleanVisibleHTML, "item-listing-container") >= 0 &&
				reEmptyItemListingContainerCSGo.MatchString(capStringBytesUTF8CSGo(cleanVisibleHTML, 262_144)) &&
				(indexFoldASCIICSGo(boundedRaw110, "ko.hoganTemplateEngine") >= 0 ||
					strings.Contains(lowClean110, "there are no items matching the current filter")) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unhydrated Cision KnockoutJS listing shell (#item-listing-container empty).",
					Confidence: 0.88,
				}
			}
			headSample8 := capStringBytesUTF8CSGo(rawHTML, 8_192)
			if words < 40 && (indexFoldASCIICSGo(headSample8, `data-ng-app="app.main"`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `data-ng-app='app.main'`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `ng-app="app.main"`) >= 0 ||
				indexFoldASCIICSGo(headSample8, `ng-app='app.main'`) >= 0) {
				nonNavVis := stripBalancedTagBlocksCSGo(stripBalancedTagBlocksCSGo(cleanVisibleHTML, "header"), "nav")
				if (countWordsFromHTMLCSGo(nonNavVis) < 25 && !hasH1) ||
					strings.Contains(lowClean110, "welcome to portal home") ||
					strings.Contains(lowClean110, "{{vm.") {
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "Unhydrated AngularJS (app.main) SPA shell.",
						Confidence: 0.88,
					}
				}
			}
		}
	}
	if status >= 200 && status < 300 && words < 50 && rawHTML != "" {
		iframeShell, isIcims := scanIframesInternalCSGo(rawHTML, finalURL, true)
		if iframeShell.HasExternalIframe {
			boundedRawIframe := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
			skipIframeEmptyShell := false
			if !isIcims {
				if hasRichSchemaJSONLDCSGo(boundedRawIframe) && (words >= 15 || cleanVisibleWordCount() >= 25) {
					skipIframeEmptyShell = true
				} else if isMediaOnlyIframeHostsCSGo(iframeShell.WidgetHosts) && (words >= 15 || cleanVisibleWordCount() >= 35 || cleanHasNonEmptyH1()) {
					skipIframeEmptyShell = true
				} else if words >= 20 && cleanVisibleWordCount() >= 80 && cleanHasNonEmptyH1() && !hasATSWidgetHostCSGo(iframeShell.WidgetHosts, iframeShell.IframeSrcs) {
					skipIframeEmptyShell = true
				}
			}
			if !skipIframeEmptyShell {
				reason := "Unrendered HTML shell (< 50 words) wrapping an external or widget <iframe>."
				if isIcims {
					reason = "Unrendered iCIMS ATS iframe shell (#icims_content_iframe) with < 50 words of outer chrome."
				}
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     reason,
					Confidence: 0.88,
				}
			}
		}
		if words < 40 && (indexFoldASCIICSGo(rawHTML, "aura") >= 0 || indexFoldASCIICSGo(rawHTML, "siteforce:communityapp") >= 0) {
			lowRawSF := strings.ToLower(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
			lowCleanVisibleSF := strings.ToLower(cleanVisibleHTML)
			isAuraErrorOrLoad := (strings.Contains(lowCleanVisibleSF, "sorry to interrupt") && strings.Contains(lowCleanVisibleSF, "css error")) ||
				(strings.Contains(lowRawSF, "auraloadingbox") && strings.Contains(lowRawSF, "auraerrormask"))
			isAuraPlatform := strings.Contains(lowRawSF, "siteforce:communityapp") ||
				strings.Contains(lowRawSF, "aura_prod.js") ||
				strings.Contains(lowRawSF, "auraerrormask") ||
				strings.Contains(lowRawSF, "auraloadingbox")
			hasHydratedSF := strings.Contains(lowRawSF, "forcecommunityrichtext") ||
				strings.Contains(lowRawSF, "lightning-formatted-rich-text") ||
				strings.Contains(lowRawSF, `"techarticle"`) ||
				hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
			if isAuraErrorOrLoad && isAuraPlatform && !hasHydratedSF && cleanVisibleWordCount() < 40 {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unhydrated Salesforce Aura CSR loading/error shell without article content.",
					Confidence: 0.90,
				}
			}
		}
		// Title gate first: lower-casing the whole bounded document is only worth it for a "Route Tracking" page.
		if words < 30 && strings.EqualFold(strings.TrimSpace(title), "Route Tracking") {
			lowRawRoute := strings.ToLower(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
			if (strings.Contains(lowRawRoute, `id="root"`) || strings.Contains(lowRawRoute, `id='root'`)) &&
				!strings.Contains(lowRawRoute, "trackingnumber") &&
				!strings.Contains(lowRawRoute, "tracking_number") &&
				!strings.Contains(lowRawRoute, "checkpoints") &&
				!strings.Contains(lowRawRoute, "trackingstatus") &&
				!strings.Contains(lowRawRoute, "deliverystatus") &&
				!strings.Contains(lowRawRoute, "ordernumber") &&
				!strings.Contains(lowRawRoute, "order_number") &&
				!strings.Contains(lowRawRoute, "courierslug") &&
				cleanVisibleWordCount() < 30 {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unrendered Route Tracking CSR shell without hydrated tracking or order payload.",
					Confidence: 0.90,
				}
			}
		}
		if words < 20 {
			lowRaw := strings.ToLower(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo))
			boundedRawHTML := capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)
			hasRichLD := hasRichSchemaJSONLDCSGo(boundedRawHTML)
			hasMetaFrag := (strings.Contains(lowRaw, `name="fragment"`) || strings.Contains(lowRaw, `name='fragment'`)) &&
				(strings.Contains(lowRaw, `content="!"`) || strings.Contains(lowRaw, `content='!'`))
			hasNotPrerender := strings.Contains(lowRaw, "isnotprerender=!1")
			hasEmptyChamberMn := isChamberMasterEmptyMnContentCSGo(boundedRawHTML)
			if words == 0 && strings.Contains(lowRaw, "_incapsula_resource") &&
				(strings.Contains(lowRaw, "incapsula incident id") || cleanVisibleWordCount() == 0) {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "Imperva/Incapsula challenge interstitial.",
					Confidence: 0.90,
				}
			}
			if words == 0 && (strings.Contains(lowRaw, "challenges.cloudflare.com/turnstile") ||
				(strings.Contains(lowRaw, "cf-turnstile") && strings.Contains(strings.ToLower(title), "just a moment")) ||
				(strings.Contains(lowRaw, "_cf_chl_opt") && strings.Contains(lowRaw, "challenge-platform"))) {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "Cloudflare Turnstile challenge interstitial.",
					Confidence: 0.90,
				}
			}
			if words == 0 && (strings.Contains(lowRaw, "window.kpsdk") || strings.Contains(lowRaw, "kp_uidz")) {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "Kasada anti-bot challenge interstitial.",
					Confidence: 0.90,
				}
			}
			if cleanVisibleWordCount() <= 5 && strings.Contains(lowRaw, "x-amzn-waf-action") {
				return ContentStateResult{
					State:      "temporarily_unavailable",
					Reason:     "AWS WAF challenge interstitial.",
					Confidence: 0.90,
				}
			}
			spaIDs := spaShellIDsCSGo(lowRaw)
			hasSpaMarker := spaIDs&(spaIDRoot|spaIDApp|spaIDSiteContainer|spaIDRecapp|spaIDPortalSprawlLoader|spaIDNext|spaIDNuxt) != 0 ||
				(spaIDs&spaIDMain != 0 && (strings.Contains(lowRaw, `<div id="main"></div>`) || strings.Contains(lowRaw, `<div id='main'></div>`))) ||
				(spaIDs&spaIDApplication != 0 && (strings.Contains(lowRaw, `<div id="application"></div>`) || strings.Contains(lowRaw, `<div id='application'></div>`))) ||
				(strings.Contains(lowRaw, "application") && reEmptyDivAppIDCSGo.MatchString(capStringBytesUTF8CSGo(lowRaw, 65_536))) ||
				(strings.TrimSpace(title) == "" && spaIDs&spaIDCrPortalTitle != 0) ||
				(spaIDs&spaIDMount00 != 0 && !hasRichLD) ||
				(strings.Contains(lowRaw, "parselaunchparams") && strings.Contains(lowRaw, "loading_container") && !hasRichLD) ||
				(strings.Contains(lowRaw, `<app-root`) && (reEmptyAppRootCSGo.MatchString(capStringBytesUTF8CSGo(cleanVisibleHTML, 262_144)) || !cleanHasNonEmptyH1())) ||
				strings.Contains(lowRaw, `<hts-root`) ||
				strings.Contains(lowRaw, `<ui-view`) ||
				strings.Contains(lowRaw, `<ng-view`) ||
				strings.Contains(lowRaw, `<div class="layout"></div>`) ||
				strings.Contains(lowRaw, `<div class='layout'></div>`) ||
				((strings.Contains(lowRaw, `class="layout"`) || strings.Contains(lowRaw, `class='layout'`)) && strings.Contains(lowRaw, `<script`)) ||
				(strings.Contains(lowRaw, `<noscript`) && strings.Contains(lowRaw, `javascript`)) ||
				((hasMetaFrag || hasNotPrerender) && !hasRichLD && !strings.Contains(lowRaw, "<table") && !strings.Contains(lowRaw, "<article")) ||
				hasEmptyChamberMn
			if words < 15 && !hasRichLD && isEmptyMainDataBasepathShellCSGo(boundedRawHTML) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Unrendered SPA container (#main[data-basepath]) with empty inner content.",
					Confidence: 0.88,
				}
			}
			if hasSpaMarker {
				if cleanVisibleWordCount() < 15 {
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "Unrendered SPA HTML shell with < 15 visible words.",
						Confidence: 0.88,
					}
				}
			}
			if words < 10 &&
				cleanVisibleWordCount() < 10 &&
				!hasRichLD &&
				!cleanHasNonEmptyH1() &&
				!strings.Contains(lowRaw, "<article") &&
				!strings.Contains(lowRaw, "<table") &&
				strings.Contains(lowRaw, "<script") {
				// reJSRedirectShellCSGo requires the literal "location"; the fold-insensitive probe skips the submatch engine on
				// script-heavy shells with no redirect (adversarial unclosed <script> floods otherwise scan all 32 KiB).
				jsWindow := capStringBytesUTF8CSGo(rawHTML, 32_768)
				if jm := matchJSRedirectShellCSGo(jsWindow); len(jm) >= 3 {
					target := strings.ToLower(strings.TrimSpace(jm[1] + jm[2]))
					if strings.Contains(target, "login") || strings.Contains(target, "signin") || strings.Contains(target, "sign-in") || strings.Contains(target, "sso") || strings.Contains(target, "auth") {
						return ContentStateResult{
							State:      "login_wall",
							Reason:     "JavaScript redirect shell targeting a login/authentication endpoint.",
							Confidence: 0.90,
						}
					}
					return ContentStateResult{
						State:      "empty_shell",
						Reason:     "JavaScript redirect HTML shell without server-rendered content.",
						Confidence: 0.88,
					}
				}
			}
			lowTitleShell := strings.ToLower(strings.TrimSpace(title))
			if (lowTitleShell == "job details" || lowTitleShell == "careers" || lowTitleShell == "job posting" || lowTitleShell == "loading" || lowTitleShell == "loading...") &&
				words < 5 &&
				cleanVisibleWordCount() <= 6 &&
				!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Generic unrendered ATS/portal shell heading with <= 6 visible words and no structured data.",
					Confidence: 0.88,
				}
			}
			if words < 5 &&
				cleanVisibleWordCount() <= 6 &&
				!hasRichSchemaJSONLDCSGo(capStringBytesUTF8CSGo(rawHTML, maxHTMLScanCharsCSGo)) &&
				strings.Contains(lowRaw, "<form") &&
				!strings.Contains(lowRaw, "<table") &&
				!strings.Contains(lowRaw, "<article") &&
				(strings.Contains(lowRaw, "genericsearch.cfm") || strings.Contains(lowTitleShell, "search")) {
				return ContentStateResult{
					State:      "empty_shell",
					Reason:     "Empty unsubmitted search form shell with <= 6 visible words and no results.",
					Confidence: 0.88,
				}
			}
		}
	}

	return ContentStateResult{
		State:      "active",
		Confidence: 1.0,
	}
}

// IsEligibleForWaybackFallback reports whether a failed origin fetch is strictly eligible for Internet Archive
// (`Wayback CDX`) link-rot recovery: ONLY `5xx` or network/DNS unreachability (`status == 0`) on unauthenticated
// `GET`/`HEAD` requests — NEVER on `robots.txt`, challenges/WAF, SSRF, `401`, `402`, `403`, `404`, `410`, `429`, or `451`.
func IsEligibleForWaybackFallback(status int, outcome, wafCategory, urlStr, method string, hasAuthHeaders bool) bool {
	if hasAuthHeaders {
		return false
	}
	if strings.TrimSpace(wafCategory) != "" {
		return false
	}
	m := strings.ToUpper(strings.TrimSpace(method))
	if m != "" && m != "GET" && m != "HEAD" {
		return false
	}
	if strings.TrimSpace(urlStr) != "" {
		u, err := url.Parse(strings.TrimSpace(urlStr))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return false
		}
		h := strings.ToLower(u.Hostname())
		if h == "localhost" || strings.HasSuffix(h, ".local") || h == "archive.org" || h == "web.archive.org" {
			return false
		}
	}

	out := strings.ToLower(strings.TrimSpace(outcome))
	switch out {
	case "ok",
		"challenge",
		"blocked",
		"blocked_ssrf",
		"ssrf",
		"scheme_downgrade",
		"robots_disallowed",
		"robots",
		"robots_unreachable",
		"content_signal_disallowed",
		"content-signal",
		"payment_required",
		"rate_limited",
		"not_found",
		"gone",
		"use_bulk_channel":
		return false
	}
	if strings.Contains(out, "robots") ||
		strings.Contains(out, "challenge") ||
		strings.Contains(out, "cf-mitigated") ||
		strings.Contains(out, "content-signal") ||
		strings.Contains(out, "ai-input=no") ||
		strings.Contains(out, "ssrf") ||
		strings.Contains(out, "non-public ip") {
		return false
	}

	switch status {
	case 401, 402, 403, 404, 410, 429, 451:
		return false
	}
	return status == 0 || (status >= 500 && status <= 599)
}

func isWikimediaHostCSGo(host string) bool {
	suffixes := []string{
		"wikipedia.org",
		"wikimedia.org",
		"wiktionary.org",
		"wikibooks.org",
		"wikiquote.org",
		"wikisource.org",
		"wikiversity.org",
		"wikivoyage.org",
		"wikidata.org",
		"mediawiki.org",
	}
	for _, sfx := range suffixes {
		if host == sfx || (strings.HasSuffix(host, "."+sfx) && len(host) > len(sfx)+1) {
			return true
		}
	}
	return false
}

func extractWikiLangCSGo(host string) string {
	if !strings.HasSuffix(host, ".wikipedia.org") || len(host) <= len(".wikipedia.org") {
		return "en"
	}
	sub := strings.TrimSuffix(host, ".wikipedia.org")
	sub = strings.TrimSuffix(sub, ".m")
	if sub == "" || sub == "www" || sub == "m" || sub == "meta" || sub == "commons" || sub == "foundation" {
		return "en"
	}
	return sub
}

func buildDefaultBlockedSuggestionCSGo(host, pathname, reason string) string {
	if reason == "robots" && isWikimediaHostCSGo(host) {
		lang := extractWikiLangCSGo(host)
		wikiHost := lang + ".wikipedia.org"
		return "Wikipedia search and API paths are robots-disallowed. Use `search` with `site:" + wikiHost + "` (or `wikipedia: true`), " +
			"or fetch `https://" + wikiHost + "/wiki/<Title>` directly. For bulk or structured corpus access, use Wikimedia Enterprise " +
			"(https://enterprise.wikimedia.com/) or Wikimedia Dumps (https://dumps.wikimedia.org/)."
	}
	if reSmartRecruitersAPIHostCSGo.MatchString(host) {
		return "api.smartrecruiters.com disallows automated access in robots.txt. Scrape the public HTML posting on `https://jobs.smartrecruiters.com/{Company}/{JobId}` instead (it embeds structured schema.org JobPosting metadata)."
	}
	if host == "icims.com" || strings.HasSuffix(host, ".icims.com") {
		return host + " is the employer's iCIMS ATS portal. Try rendering with browser / ?in_iframe=1 or check if the employer mirrors openings on its main careers site."
	}
	if reBlockedAggregatorHostCSGo.MatchString(host) {
		how := "requests with an anti-bot challenge"
		if reason == "robots" {
			how = "crawlers via robots.txt"
		}
		return host + " blocks automated " + how + ". Run `jobs` or `search` with `site:job-boards.greenhouse.io OR site:jobs.ashbyhq.com OR site:jobs.lever.co OR site:myworkdayjobs.com \"<company> <role>\"` (or `builtin.com`) to read the employer's official posting directly."
	}
	if host == "pypi.org" && rePyPIJSONPathCSGo.MatchString(pathname) {
		return "pypi.org disallows /pypi/*/json in robots.txt; scrape https://pypi.org/project/<package>/ instead."
	}
	if host == "openstreetmap.org" || strings.HasSuffix(host, ".openstreetmap.org") {
		return "openstreetmap.org disallows /node/, /way/, /relation/, and /api/ in robots.txt to protect community servers. Query Nominatim, the Overpass API, or bulk Planet.osm extracts instead."
	}
	if host == "npr.org" || strings.HasSuffix(host, ".npr.org") {
		how := "bot protection"
		if reason == "robots" {
			how = "robots.txt"
		}
		return host + " blocks automated HTML scraping via " + how + ". Fetch NPR's official public RSS feeds instead: `https://feeds.npr.org/1001/rss.xml` (News), `https://feeds.npr.org/1003/rss.xml` (US), or `https://feeds.npr.org/1004/rss.xml` (World)."
	}
	if host == "bbc.com" || strings.HasSuffix(host, ".bbc.com") || host == "bbc.co.uk" || strings.HasSuffix(host, ".bbc.co.uk") {
		how := "bot protection"
		if reason == "robots" {
			how = "robots.txt"
		}
		return host + " restricts automated HTML scraping via " + how + ". Fetch BBC News's official public RSS feed instead: `https://feeds.bbci.co.uk/news/rss.xml` (or `https://feeds.bbci.co.uk/news/world/rss.xml`)."
	}
	if host == "apnews.com" || strings.HasSuffix(host, ".apnews.com") || host == "reuters.com" || strings.HasSuffix(host, ".reuters.com") {
		how := "anti-bot challenge"
		if reason == "robots" {
			how = "robots.txt"
		}
		return host + " blocks automated HTML scraping via " + how + ". Call `search` with `topic: \"news\"` or scrape official broadcaster RSS feeds (`https://www.cbsnews.com/latest/rss/main`, `https://feeds.nbcnews.com/nbcnews/public/news`, `https://feeds.npr.org/1001/rss.xml`, `https://feeds.bbci.co.uk/news/rss.xml`)."
	}
	labelHost := host
	if labelHost == "" {
		labelHost = "origin"
	}
	if reason == "robots" {
		return labelHost + " disallows this path in robots.txt."
	}
	return labelHost + " blocked automated access with an anti-bot challenge. Do not retry or attempt to bypass; check for an official API, RSS feed, or public dataset instead."
}

// RefineBlockedInfo normalizes block metadata across SSRF, HTTPS->HTTP scheme downgrades, RFC 9309 §2.3.1.4
// `robots_unreachable`, non-challenge HTTP 429 rate limits, iCIMS ATS portals, robots disallows, and WAF challenges.
// robotsUnreachableSuggestion explains a `robots_unreachable` block. An HTTP 429 on /robots.txt is reported as
// rate limiting rather than "timed out or returned 5xx" (both assume disallow temporarily per RFC 9309 §2.3.1.4).
func robotsUnreachableSuggestion(labelHost, diag string) string {
	if reRobots429CSGo.MatchString(diag) {
		return labelHost + "'s /robots.txt is rate-limited (429) (disallow assumed temporarily per RFC 9309 §2.3.1.4). Retry after a pause."
	}
	return labelHost + "'s /robots.txt timed out or returned 5xx (disallow assumed temporarily per RFC 9309 §2.3.1.4). Retry shortly."
}

func RefineBlockedInfo(urlStr string, status int, outcome string, waf *WAFMatch, existingSuggestion string) BlockedRefinement {
	host := ""
	pathname := ""
	if strings.TrimSpace(urlStr) != "" {
		if u, err := url.Parse(strings.TrimSpace(urlStr)); err == nil {
			host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
			pathname = u.Path
		}
	}

	outStr := strings.ToLower(strings.TrimSpace(outcome))
	sugStr := strings.TrimSpace(existingSuggestion)
	diag := outStr + " " + sugStr

	if outStr == "dns_not_found" || reDNSNotFoundCSGo.MatchString(diag) {
		return BlockedRefinement{}
	}

	if outStr == "scheme_downgrade" || reSchemeDowngradeCSGo.MatchString(diag) {
		return BlockedRefinement{
			Reason:    "scheme_downgrade",
			Host:      host,
			Retryable: false,
			Message:   "HTTPS-to-HTTP scheme downgrade redirect was blocked.",
		}
	}

	if outStr == "blocked_ssrf" || outStr == "ssrf" || reSSRFBlockedCSGo.MatchString(diag) {
		return BlockedRefinement{
			Reason:    "ssrf",
			Host:      host,
			Retryable: false,
			Message:   "Target or redirect resolved to a non-public/metadata IP address and was blocked.",
		}
	}

	if strings.HasPrefix(outStr, "robots_unreachable") ||
		strings.HasPrefix(strings.ToLower(sugStr), "robots_unreachable") ||
		((outStr == "stop" || outStr == "robots_unreachable" || outStr == "error") && reRobotsUnreachableCSGo.MatchString(diag)) {
		labelHost := host
		if labelHost == "" {
			labelHost = "origin"
		}
		return BlockedRefinement{
			Reason:     "robots_unreachable",
			Host:       labelHost,
			Retryable:  true,
			Suggestion: robotsUnreachableSuggestion(labelHost, diag),
		}
	}

	if status == 402 || outStr == "payment_required" {
		labelHost := host
		if labelHost == "" {
			labelHost = "This origin"
		}
		sug := sugStr
		if sug == "" {
			sug = labelHost + " returned HTTP 402 Payment Required. EdgeFetch never pays automatically; inform the user or select a free public source."
		}
		return BlockedRefinement{
			Reason:     "payment_required",
			Host:       host,
			Retryable:  false,
			Suggestion: sug,
		}
	}

	if outStr == "content_signal_disallowed" || outStr == "content-signal" || reContentSignalCSGo.MatchString(diag) {
		labelHost := host
		if labelHost == "" {
			labelHost = "This host"
		}
		sug := sugStr
		if sug == "" {
			sug = labelHost + " declares `Content-Signal: ai-input=no` in robots.txt, opting out of agent input retrieval. Respect the publisher's preference and use an official API or opted-in source instead."
		}
		return BlockedRefinement{
			Reason:     "content-signal",
			Host:       host,
			Retryable:  false,
			Suggestion: sug,
		}
	}

	if (status == 429 || outStr == "rate_limited") && outStr != "challenge" && (waf == nil || waf.Category == "rate_limit") {
		labelHost := host
		if labelHost == "" {
			labelHost = "origin"
		}
		sug := sugStr
		if sug == "" || reDisallowsPathInRobotsCSGo.MatchString(sug) {
			sug = labelHost + " returned HTTP 429 Too Many Requests. Wait out the cooldown window before retrying."
		}
		vend := ""
		if waf != nil {
			vend = waf.Vendor
		}
		return BlockedRefinement{
			Reason:     "rate_limited",
			Host:       labelHost,
			Category:   "rate_limit",
			Vendor:     vend,
			Retryable:  true,
			Suggestion: sug,
		}
	}

	if host == "icims.com" || strings.HasSuffix(host, ".icims.com") {
		isRobots := outStr == "robots_disallowed" || outStr == "robots" || strings.Contains(strings.ToLower(sugStr), "robots.txt")
		isChallenge := waf != nil || outStr == "challenge"
		if isRobots || isChallenge || sugStr != "" {
			reason := "challenge"
			if isRobots {
				reason = "robots"
			}
			sug := sugStr
			if sug == "" || reAggregatorSugCSGo.MatchString(sug) {
				sug = host + " is the employer's iCIMS ATS portal. Try rendering with browser / ?in_iframe=1 or check if the employer mirrors openings on its main careers site."
			}
			vend := ""
			cat := ""
			if waf != nil {
				vend = waf.Vendor
				cat = waf.Category
			}
			return BlockedRefinement{
				Reason:     reason,
				Host:       host,
				Vendor:     vend,
				Category:   cat,
				Retryable:  false,
				Suggestion: sug,
			}
		}
	}

	isRobots := outStr == "robots_disallowed" || outStr == "robots" || strings.Contains(strings.ToLower(sugStr), "robots.txt")
	if isRobots {
		sug := sugStr
		if sug == "" {
			sug = buildDefaultBlockedSuggestionCSGo(host, pathname, "robots")
		}
		return BlockedRefinement{
			Reason:     "robots",
			Host:       host,
			Retryable:  false,
			Suggestion: sug,
		}
	}

	if waf != nil || outStr == "challenge" {
		sug := sugStr
		if sug == "" {
			sug = buildDefaultBlockedSuggestionCSGo(host, pathname, "challenge")
		}
		vend := ""
		cat := "challenge"
		if waf != nil {
			vend = waf.Vendor
			cat = waf.Category
		}
		return BlockedRefinement{
			Reason:     "challenge",
			Host:       host,
			Vendor:     vend,
			Category:   cat,
			Retryable:  false,
			Suggestion: sug,
		}
	}

	if sugStr != "" {
		return BlockedRefinement{
			Reason:     outStr,
			Host:       host,
			Retryable:  false,
			Suggestion: sugStr,
		}
	}

	return BlockedRefinement{}
}

// RefineBlockedMapInput mirrors `waf.ts:refineBlockedInfo` parameters for exact Hub parity.
type RefineBlockedMapInput struct {
	URL         string         `json:"url"`
	Outcome     string         `json:"outcome,omitempty"`
	Problem     string         `json:"problem,omitempty"`
	Status      int            `json:"status,omitempty"`
	RetryAfter  string         `json:"retryAfter,omitempty"`
	BaseBlocked map[string]any `json:"baseBlocked,omitempty"`
	NowMs       int64          `json:"nowMs,omitempty"`
}

// RefineBlockedInfoMap post-processes `baseBlocked` map metadata with exact Hub parity (`dns_not_found` -> nil,
// `scheme_downgrade`, `ssrf`, `robots_unreachable`, `rate_limited` + `retryAfterMs`, and `icims.com` ATS guidance).
func RefineBlockedInfoMap(in RefineBlockedMapInput) map[string]any {
	nowMs := in.NowMs
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	host := ""
	if strings.TrimSpace(in.URL) != "" {
		if u, err := url.Parse(strings.TrimSpace(in.URL)); err == nil {
			host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
		}
	}
	outStr := strings.ToLower(strings.TrimSpace(in.Outcome))
	probStr := strings.TrimSpace(in.Problem)

	if outStr == "dns_not_found" || reDNSNotFoundCSGo.MatchString(probStr) {
		return nil
	}

	baseReason, _ := in.BaseBlocked["reason"].(string)
	if outStr == "scheme_downgrade" || (outStr == "blocked" && baseReason == "scheme_downgrade") || reSchemeDowngradeCSGo.MatchString(probStr) {
		return map[string]any{
			"reason":    "scheme_downgrade",
			"retryable": false,
			"message":   "HTTPS-to-HTTP scheme downgrade redirect was blocked.",
		}
	}

	if outStr == "blocked_ssrf" || (outStr == "blocked" && baseReason == "ssrf") || reSSRFBlockedCSGo.MatchString(probStr) {
		return map[string]any{
			"reason":    "ssrf",
			"retryable": false,
			"message":   "Target or redirect resolved to a non-public/metadata IP address and was blocked.",
		}
	}

	if strings.HasPrefix(strings.ToLower(probStr), "robots_unreachable") ||
		((outStr == "stop" || outStr == "robots_unreachable" || outStr == "error") && reRobotsUnreachableCSGo.MatchString(probStr)) {
		labelHost := host
		if labelHost == "" {
			labelHost = "origin"
		}
		return map[string]any{
			"reason":     "robots_unreachable",
			"host":       labelHost,
			"suggestion": robotsUnreachableSuggestion(labelHost, probStr),
		}
	}

	var retryAfterMs *int64
	if ra := strings.TrimSpace(in.RetryAfter); ra != "" {
		allDigits := true
		for i := 0; i < len(ra); i++ {
			if ra[i] < '0' || ra[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			if secs, err := strconv.ParseInt(ra, 10, 64); err == nil && secs >= 0 {
				ms := secs * 1000
				retryAfterMs = &ms
			}
		} else {
			for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC850, time.ANSIC} {
				if parsedDate, err := time.Parse(layout, ra); err == nil {
					delta := parsedDate.UnixMilli() - nowMs
					if delta < 0 {
						delta = 0
					}
					retryAfterMs = &delta
					break
				}
			}
		}
	}

	if (in.Status == 429 || outStr == "rate_limited") && outStr != "challenge" && baseReason != "challenge" {
		labelHost := host
		if labelHost == "" {
			if bh, ok := in.BaseBlocked["host"].(string); ok && bh != "" {
				labelHost = bh
			} else {
				labelHost = "origin"
			}
		}
		out := make(map[string]any, len(in.BaseBlocked)+4)
		for k, v := range in.BaseBlocked {
			out[k] = v
		}
		out["reason"] = "rate_limited"
		out["host"] = labelHost
		if retryAfterMs != nil {
			out["retryAfterMs"] = *retryAfterMs
		}
		baseSug, _ := in.BaseBlocked["suggestion"].(string)
		if baseSug != "" && !reDisallowsPathInRobotsCSGo.MatchString(baseSug) {
			out["suggestion"] = baseSug
		} else {
			raNote := ""
			if retryAfterMs != nil {
				secs := (*retryAfterMs + 999) / 1000
				raNote = " (Retry-After: " + strconv.FormatInt(secs, 10) + "s)"
			}
			out["suggestion"] = labelHost + " returned HTTP 429 Too Many Requests" + raNote + ". Wait out the cooldown window before retrying."
		}
		return out
	}

	if in.BaseBlocked != nil && (host == "icims.com" || strings.HasSuffix(host, ".icims.com")) {
		sug, _ := in.BaseBlocked["suggestion"].(string)
		cat, _ := in.BaseBlocked["category"].(string)
		if reAggregatorSugCSGo.MatchString(sug) || cat == "aggregator" {
			cp := make(map[string]any, len(in.BaseBlocked))
			for k, v := range in.BaseBlocked {
				if k != "category" {
					cp[k] = v
				}
			}
			cp["suggestion"] = host + " is the employer's iCIMS ATS portal. Try rendering with browser / ?in_iframe=1 or check if the employer mirrors openings on its main careers site."
			return cp
		}
	}

	return in.BaseBlocked
}
