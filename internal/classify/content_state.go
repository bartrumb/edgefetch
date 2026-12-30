package classify

// This file inspects HTTP headers, titles, raw HTML, and extracted Markdown to detect WAF and
// CAPTCHA pages, embedded third-party job or widget iframes, and soft-error states such as
// closed postings, login walls, or empty shells. It works with `classify.go`, `browser_check.go`,
// and `failover.go` so challenge pages halt immediately while normal articles that mention
// CAPTCHAs are not misclassified. Raw HTML scans stop at `maxHTMLScanChars` (2 MiB), and
// patterns compile lazily on first use to keep WASM startup memory small.

import (
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

const maxHTMLScanChars = 2 * 1024 * 1024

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

// ContentStateResult describes the semantic availability state of a scraped 2xx page.
type ContentStateResult struct {
	State      string  `json:"state"`
	Reason     string  `json:"reason,omitempty"`
	Confidence float64 `json:"confidence"`
}

var (
	reNamedEntities             = newLazyRegexp(`(?i)&[a-z0-9#]+;`)
	reRichSchemaInner           = newLazyRegexp(`(?is)"@type"\s*:\s*(?:\[[^\]]{0,400})?["'](?:Article|TechArticle|NewsArticle|BlogPosting|ScholarlyArticle|JobPosting|Product|SoftwareSourceCode|FAQPage|APIReference)["']`)
	reJSONLDAttr                = newLazyRegexp(`(?i)\btype\s*=\s*["']application/ld(?:\+|&#x2b;|&#43;)json["']`)
	reDataScriptAttr            = newLazyRegexp(`(?i)\b(?:type\s*=\s*["']application/(?:ld(?:\+|&#x2b;|&#43;))?json["']|id\s*=\s*["']__(?:NEXT|NUXT)_DATA__["'])`)
	reProseLeakBlocks           = newLazyRegexp(`(?is)<(?:script|style|noscript|template)\b[^>]*>.*?</(?:script|style|noscript|template)>`)
	reHeadBlock                 = newLazyRegexp(`(?is)<head\b[^>]*>.*?</head>`)
	reH1Block                   = newLazyRegexp(`(?is)<h1\b[^>]*>(.*?)</h1>`)
	reMarkdownH1                = newLazyRegexp(`^(?:\s*\r?\n)*[ \t]{0,3}#{1,2}[ \t]+([^\r\n]{1,200})`)
	reCloudflareTitleFull       = newLazyRegexp(`(?i)^(?:just a moment\.{0,3}|attention required!\s*\|\s*cloudflare|ddos-guard|checking your browser)$`)
	reGenericChallengeTitleFull = newLazyRegexp(`(?i)^(?:verify you are human|human verification|pardon our interruption|access to this page has been denied|bot verification|security check|vercel security checkpoint)$`)
	reAkamaiRefFull             = newLazyRegexp(`(?i)reference\s*#18\.[0-9a-f]{4,}\.[0-9]{6,}`)
	reHashcashConfigAssign      = newLazyRegexp(`(?i)(?:window\.|\b(?:var|let|const)\s+)hashcash_config\b|\bhashcash_config\s*=`)

	reNonContentIframeHost      = newLazyRegexp(`(?i)(?:googletagmanager\.com|doubleclick\.net|googlesyndication\.com|google-analytics\.com|facebook\.com/tr|challenges\.cloudflare\.com|recaptcha|hcaptcha|captcha-delivery\.com|_incapsula_resource|js\.stripe\.com|newrelic\.com|demdex\.net)`)
	reIframeSkipScheme          = newLazyRegexp(`(?i)^(?:about:blank|javascript:|data:)`)
	reIframeSrcValid            = newLazyRegexp(`(?i)^(?:https?://|//|/[A-Za-z0-9_.-])`)
	reHiddenStyle               = newLazyRegexp(`(?i)(?:display\s*:\s*none|visibility\s*:\s*hidden)`)
	reHiddenBoolAttr            = newLazyRegexp(`(?i)(?:^|\s)hidden(?:\s*=\s*(?:""|''|"true"|'true'|"hidden"|'hidden'|true|hidden))?(?:\s|$)`)
	reSimpleTagAttr             = newLazyRegexp(`([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*(?:=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
	reWidgetSameHostHint        = newLazyRegexp(`(?i)(?:icims|in_iframe|embed|widget|greenhouse|lever|ashby|workday|smartrecruiters|bamboohr|workable|recruitee|jobvite|taleo)`)
	reEmptyItemListingContainer = newLazyRegexp(`(?is)<div\b[^>]*\bid\s*=\s*["']item-listing-container["'][^>]*>\s*</div>`)

	reClosedPosting            = newLazyRegexp(`(?i)\b(?:this\s+(?:job|position|role|posting)\s+(?:is\s+no\s+longer|has\s+been\s+(?:filled|closed))|(?:this\s+)?job\s+board\s+(?:is\s+(?:currently\s+)?(?:disabled|unavailable)|does\s+not\s+exist)|no\s+longer\s+accepting\s+applications|position\s+has\s+been\s+filled|job\s+is\s+no\s+longer\s+(?:open|available|active)|sorry,\s*this\s+job\s+(?:opening\s+)?is\s+closed)\b`)
	reSoft404H1                = newLazyRegexp(`(?m)^#\s+([^\n]+)`)
	reNotFoundHeading          = newLazyRegexp(`(?i)\b(?:404\b|(?:page|job|post(?:ing)?|plugin|module|extension)\s+not\s+found|item\s+not\s+available|couldn['’]t\s+find\s+(?:that|this)\s+page|page\s+doesn['’]t\s+exist|this\s+posting\s+has\s+been\s+(?:deleted|removed)|invalid\s+as(?:\s+specified)?|not\s+a\s+valid\s+asn)\b`)
	reNotFound404StatusHeading = newLazyRegexp(`(?i)\bnot\s+found\b`)
	reUnambiguousErrorTitle    = newLazyRegexp(`(?i)^(?:(?:error\s+)?404(?:\s*[-:|–—]\s*.*)?|(?:error\s+)?404\s*(?:page\s+)?not\s+found(?:\s*[-:|–—]\s*.*)?|page\s+not\s+found(?:\s*[-:|–—]\s*.*)?|not\s+found(?:\s*[-:|–—]\s*.*)?)$`)
	reNotFoundBody             = newLazyRegexp(`(?i)\b(?:the\s+page\s+you\s+(?:requested|are\s+looking\s+for)\s+(?:could\s+not\s+be\s+found|does\s+not\s+exist)|error\s+404|we\s+can['’]t\s+seem\s+to\s+find\s+the\s+page|this\s+item\s+is\s+no\s+longer\s+available|this\s+posting\s+has\s+been\s+(?:deleted|removed)|invalid\s+as(?:\s+specified)?|not\s+a\s+valid\s+asn)\b`)
	reForumStatusSoft404       = newLazyRegexp(`(?is)(?:\bvbulletin\s+message\b.{0,200}?\b(?:no|invalid)\s+(?:thread|forum|post)\s+specified\b|\bthe\s+discussion\s+you\s+requested\s+could\s+not\s+be\s+found\b)`)
	reStatusPageNotFoundJSON   = newLazyRegexp(`(?is)"error"\s*:\s*"status page not found"`)
	reMetaErrorPageDesc        = newLazyRegexp(`(?is)<meta\b[^>]*\bcontent\s*=\s*["'][^"']{0,200}\berror\s+page\b[^"']*["']`)
	reGenericErrorHeading      = newLazyRegexp(`(?i)\b(?:an\s+error\s+(?:has\s+)?occurred|error\s+page)\b`)
	reLoginGateHeading         = newLazyRegexp(`(?i)^(?:sign\s+in|log\s*in|authentication\s+required|members\s+only)(?:\s+to\s+(?:your\s+)?\S+(?:\s+\S+){0,4}|\s*[-|–]\s*.*)?$`)
	// Present-tense site maintenance notice. The subject must be the site/service itself (or "we"), so news about a
	// bridge or road "down for maintenance" and how-to maintenance articles do not match; future-tense notices
	// ("will undergo maintenance on Saturday") never match because a present-tense verb is required.
	reMaintenanceStatus     = newLazyRegexp(`(?i)(?:\b(?:(?:this|our|the)\s+)?(?:site|website|web\s+site|page|service|store|shop|app|application|server|platform|portal|repository|catalog)(?:\s+(?:is|are))?|\bwe['’]re|\bwe\s+are)\s+(?:currently\s+)?(?:(?:down\s+for|undergoing|under)\s+(?:some\s+)?(?:scheduled\s+|planned\s+)?maintenance\b|temporarily\s+unavailable\b)|\bbe\s+right\s+back\b`)
	reMaintenance503Markers = newLazyRegexp(`(?i)\b(?:scheduled\s+maintenance|down\s+for\s+maintenance|under\s+maintenance|undergoing\s+(?:scheduled\s+|planned\s+)?maintenance|service\s+unavailable|temporarily\s+unavailable)\b`)
	reAccessRestricted402   = newLazyRegexp(`(?i)\b(?:access\s+restricted|unable\s+to\s+allow\s+access|payment\s+required)\b`)
	reMaintenanceRetry      = newLazyRegexp(`(?i)\b(?:check\s+back|try\s+again|back\s+(?:soon|shortly|online)|return\s+shortly)\b`)
	reLoginGateCopy         = newLazyRegexp(`(?i)\b(?:sign\s+in\s+to\s+(?:view|read|continue|access|download|bid)|log\s*in\s+to\s+(?:view|read|continue|access|download|bid)|register\s+to\s+download|must\s+be\s+logged\s+in|login\s+required|please\s+(?:sign|log)\s+in\s+to\s+continue|create\s+a\s+free\s+account\s+to\s+continue\s+reading)\b`)

	reDNSNotFound           = newLazyRegexp(`(?i)\b(?:enotfound|nxdomain|dns_not_found|eai_noname)\b|no such host|name or service not known|nodename nor servname provided|domain does not exist`)
	reSchemeDowngrade       = newLazyRegexp(`(?is)(?:scheme_downgrade|https?-to-http|scheme\s+downgrade|redirect\s+downgrade\s+to\s+cleartext\s+http|(?:disallowed_url|redirect).{0,140}?(?:only\s+https://|scheme\s+must\s+be\s+https|to\s+http://))`)
	reSSRFBlocked           = newLazyRegexp(`(?is)\b(?:blocked_ssrf|ssrf)\b|forbidden\s+redirect\s+target.{0,80}?internal|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)`)
	reRobotsUnreachable     = newLazyRegexp(`(?is)robots\.txt.{0,180}?(?:unreachable|timed out|returned http (?:5\d\d|429)|budget exhausted|redirect failed|unexpected http)`)
	reRobots429             = newLazyRegexp(`(?is)robots\.txt.{0,180}?returned (?:unexpected )?http 429\b`)
	reRobotsTLS             = newLazyRegexp(`(?i)\bx509: |\btls: failed to verify certificate`)
	reDisallowsPathInRobots = newLazyRegexp(`(?i)disallows\s+this\s+path\s+in\s+robots\.txt`)
	reAggregatorSug         = newLazyRegexp(`(?i)aggregator|go\s+directly\s+to\s+the\s+employer|board\s+instead\s+of\s+job\s+boards`)
	reJSRedirectShell       = newLazyRegexp(`(?is)(?:window|document|self|top)?\.?location(?:\.href)?\s*=\s*["']([^"']{1,500})["']|location\.replace\(\s*["']([^"']{1,500})["']\s*\)`)
	reEmptyAppRoot          = newLazyRegexp(`(?is)<app-root\b[^>]*>\s*</app-root>`)
	reEmptyDivAppID         = newLazyRegexp(`(?is)<div\b[^>]*\bid\s*=\s*["']application["'][^>]*>\s*</div>`)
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

var spaShellIDBits = map[string]int{
	"root": spaIDRoot, "app": spaIDApp, "site-container": spaIDSiteContainer, "recapp": spaIDRecapp,
	"portal-sprawl-loader": spaIDPortalSprawlLoader, "__next": spaIDNext, "__nuxt": spaIDNuxt, "main": spaIDMain,
	"application": spaIDApplication, "cr-portal-title": spaIDCrPortalTitle, "mount_0_0": spaIDMount00,
}

// spaShellIDsCSGo reports which SPA shell ids occur in lowerHTML, in one pass. A bit is set exactly when the substring
// id="<value>" or id='<value>' occurs, the same test as one strings.Contains per id and quote style (an id= followed by
// a quote, the value and the same quote), without rescanning the whole document for each of the 22 probes.
func spaShellIDs(lowerHTML string) int {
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
		found |= spaShellIDBits[lowerHTML[at+1:at+1+end]]
	}
}

// matchJSRedirectShellCSGo runs reJSRedirectShellCSGo only when its mandatory literal "location" is present.
func matchJSRedirectShell(window string) []string {
	if indexFoldASCII(window, "location") < 0 {
		return nil
	}
	return reJSRedirectShell.FindStringSubmatch(window)
}

func capStringBytesUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func readHeaderCaseInsensitive(headers map[string]string, name string) string {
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

func stripTagsQuoteAware(s string, maxBytes int) string {
	bounded := capStringBytesUTF8(s, maxBytes)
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(bounded, cur) {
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

func isWordTokenRune(r rune) bool {
	if r < 0x80 {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '\'' || r == '-'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func countWordTokensUpToLinear(s string, limit int) int {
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
		if isWordTokenRune(r) {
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

func countWordTokensLinear(s string) int {
	return countWordTokensUpToLinear(s, 0)
}

func countWordsUpToFromText(text string, limit int) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return countWordTokensUpToLinear(trimmed, limit)
}

func countWordsFromHTML(htmlFragment string) int {
	plain := stripTagsQuoteAware(htmlFragment, 98_304)
	if strings.IndexByte(plain, '&') >= 0 {
		plain = html.UnescapeString(plain)
		plain = reNamedEntities.ReplaceAllString(plain, " ")
	}
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return 0
	}
	return countWordTokensLinear(plain)
}

func countWordsFromText(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return countWordTokensLinear(trimmed)
}

func indexFoldASCII(haystack, needleLower string) int {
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
		return indexFoldASCII(haystack, needleLower)
	}
	if start >= len(haystack) {
		return -1
	}
	rel := indexFoldASCII(haystack[start:], needleLower)
	if rel < 0 {
		return -1
	}
	return start + rel
}

func stripVisibleHTMLDropBlocksLinear(rawHTML string) string {
	n := len(rawHTML)
	if n == 0 {
		return rawHTML
	}
	if indexFoldASCII(rawHTML, "</script") < 0 &&
		indexFoldASCII(rawHTML, "</style") < 0 &&
		indexFoldASCII(rawHTML, "</noscript") < 0 &&
		indexFoldASCII(rawHTML, "</template") < 0 &&
		indexFoldASCII(rawHTML, "</svg") < 0 {
		return rawHTML
	}
	const (
		visTagScript = iota
		visTagStyle
		visTagSVG
		visTagNoscript
		visTagTemplate
	)
	var missingClose [5]bool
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
		tagID := -1
		var tagLower, closeTagLower string
		switch c1 := rawHTML[lt+1] | 0x20; c1 {
		case 's':
			if lt+7 < n && (rawHTML[lt+2]|0x20) == 'c' && (rawHTML[lt+3]|0x20) == 'r' && (rawHTML[lt+4]|0x20) == 'i' && (rawHTML[lt+5]|0x20) == 'p' && (rawHTML[lt+6]|0x20) == 't' {
				tagID = visTagScript
				tagLower = "script"
				closeTagLower = "</script"
			} else if lt+6 < n && (rawHTML[lt+2]|0x20) == 't' && (rawHTML[lt+3]|0x20) == 'y' && (rawHTML[lt+4]|0x20) == 'l' && (rawHTML[lt+5]|0x20) == 'e' {
				tagID = visTagStyle
				tagLower = "style"
				closeTagLower = "</style"
			} else if lt+4 < n && (rawHTML[lt+2]|0x20) == 'v' && (rawHTML[lt+3]|0x20) == 'g' {
				tagID = visTagSVG
				tagLower = "svg"
				closeTagLower = "</svg"
			}
		case 'n':
			if lt+9 < n && indexFoldASCII(rawHTML[lt+1:lt+9], "noscript") == 0 {
				tagID = visTagNoscript
				tagLower = "noscript"
				closeTagLower = "</noscript"
			}
		case 't':
			if lt+9 < n && indexFoldASCII(rawHTML[lt+1:lt+9], "template") == 0 {
				tagID = visTagTemplate
				tagLower = "template"
				closeTagLower = "</template"
			}
		}
		if tagID < 0 {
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(rawHTML, cur) {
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
		if missingClose[tagID] {
			pos = openEnd
			continue
		}
		closeIdx := indexFoldASCIICSGoFrom(rawHTML, closeTagLower, openEnd)
		if closeIdx < 0 {
			missingClose[tagID] = true
			pos = openEnd
			continue
		}
		closeEndRel := strings.IndexByte(rawHTML[closeIdx+len(closeTagLower):], '>')
		if closeEndRel < 0 {
			missingClose[tagID] = true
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

func stripWafDropBlocksLinear(rawHTML string, includeScript bool, dataScriptOnly bool) string {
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
			if c1 == 's' && lt+7 < n && indexFoldASCII(rawHTML[lt+1:lt+7], "script") == 0 {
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
				if lt+11 < n && indexFoldASCII(rawHTML[lt+1:lt+11], "blockquote") == 0 {
					tagIdx = tagBlockquote
					tagLen = 10
					closeTagLower = "</blockquote"
				}
			case 't':
				if lt+9 < n && indexFoldASCII(rawHTML[lt+1:lt+9], "textarea") == 0 {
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
				} else if includeScript && lt+7 < n && indexFoldASCII(rawHTML[lt+1:lt+7], "script") == 0 {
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
		if dataScriptOnly && !reDataScriptAttr.MatchString(rawHTML[afterIdx:openEnd-1]) {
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

func hasRichSchemaJSONLD(sample string) bool {
	if indexFoldASCII(sample, "ld+json") < 0 &&
		indexFoldASCII(sample, "ld&#x2b;json") < 0 &&
		indexFoldASCII(sample, "ld&#43;json") < 0 {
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(sample, cur) {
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
		if reJSONLDAttr.MatchString(attrs) {
			seen++
			inner := capStringBytesUTF8(sample[openEnd:closeIdx], 24_000)
			if reRichSchemaInner.MatchString(inner) {
				return true
			}
		}
		pos = closeIdx + 8
	}
	return false
}

func hasMarkdownBlockquoteLine(text string) bool {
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

func stripMarkdownFencesAndBlockquotes(text string) string {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") && !hasMarkdownBlockquoteLine(text) {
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

func stripMarkdownFencesOnly(text string) string {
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

func stripSimpleAngleTags(s string) string {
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

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsWordBoundedPhrase(lowerText, phrase string) bool {
	off := 0
	for off <= len(lowerText)-len(phrase) {
		idx := strings.Index(lowerText[off:], phrase)
		if idx < 0 {
			return false
		}
		abs := off + idx
		end := abs + len(phrase)
		leftOK := abs == 0 || !isASCIIWordByte(lowerText[abs-1])
		rightOK := end == len(lowerText) || !isASCIIWordByte(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		off = abs + 1
	}
	return false
}

func hasAzure406ReferenceToken(lowerPlain string) bool {
	const needle = "bad request. reference:"
	off := 0
	for off <= len(lowerPlain)-len(needle) {
		idx := strings.Index(lowerPlain[off:], needle)
		if idx < 0 {
			return false
		}
		abs := off + idx
		if abs > 0 && isASCIIWordByte(lowerPlain[abs-1]) {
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

func detectAzure406WafBlock(rawBody, visibleClean string, hasAzureHdr bool) *WAFMatch {
	if rawBody == "" || len(rawBody) > 16_384 {
		return nil
	}
	words := strings.Fields(stripSimpleAngleTags(visibleClean))
	if len(words) == 0 || len(words) >= 60 {
		return nil
	}
	lowerPlain := strings.ToLower(strings.Join(words, " "))
	if hasAzure406ReferenceToken(lowerPlain) {
		return &WAFMatch{
			Vendor:     "generic",
			Category:   "waf_block",
			Confidence: 0.92,
			Signals:    []string{"dom:azure-406-reference"},
			Summary:    "Azure Front Door / App Gateway WAF 406 block",
		}
	}
	if hasAzureHdr && (containsWordBoundedPhrase(lowerPlain, "bad request") ||
		containsWordBoundedPhrase(lowerPlain, "not acceptable") ||
		containsWordBoundedPhrase(lowerPlain, "access denied") ||
		containsWordBoundedPhrase(lowerPlain, "request blocked")) {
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

func readSimpleTagAttr(attrChunk, targetKeyLower string) string {
	matches := reSimpleTagAttr.FindAllStringSubmatch(attrChunk, 32)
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

func scanOpenTagsLinear(rawHTML, targetTagLower string, maxBytes int, onTag func(attrs string) bool) {
	src := capStringBytesUTF8(rawHTML, maxBytes)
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(src, cur) {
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

func scanIframesInternal(rawHTML, pageURL string, anyRelativeShell bool) (IframeScanResult, bool) {
	if rawHTML == "" || indexFoldASCII(capStringBytesUTF8(rawHTML, maxHTMLScanChars), "<iframe") < 0 {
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

	scanOpenTagsLinear(rawHTML, "iframe", maxHTMLScanChars, func(attrs string) bool {
		id := readSimpleTagAttr(attrs, "id")
		name := readSimpleTagAttr(attrs, "name")
		cls := readSimpleTagAttr(attrs, "class")
		src := html.UnescapeString(readSimpleTagAttr(attrs, "src"))
		if src == "" {
			src = html.UnescapeString(readSimpleTagAttr(attrs, "data-src"))
		}
		style := readSimpleTagAttr(attrs, "style")
		width := readSimpleTagAttr(attrs, "width")
		height := readSimpleTagAttr(attrs, "height")
		ariaHidden := readSimpleTagAttr(attrs, "aria-hidden")

		if strings.EqualFold(ariaHidden, "true") {
			return true
		}
		if width == "0" || width == "1" || height == "0" || height == "1" {
			return true
		}
		if style != "" && reHiddenStyle.MatchString(style) {
			return true
		}
		if reHiddenBoolAttr.MatchString(attrs) {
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

		if src == "" || reIframeSkipScheme.MatchString(src) {
			return true
		}
		if reNonContentIframeHost.MatchString(src) {
			return true
		}
		if !reIframeSrcValid.MatchString(src) {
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

		if iframeHost != "" && reNonContentIframeHost.MatchString(iframeHost) {
			return true
		}

		isExternal := (iframeHost != "" && (pageHost == "" || iframeHost != pageHost))
		isWidget := reWidgetSameHostHint.MatchString(combinedMeta)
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
	res, isIcims := scanIframesInternal(rawHTML, pageURL, true)
	res.IsIcims = isIcims
	return res
}

var (
	reGHJobPath           = newLazyRegexp(`(?i)/jobs/(\d+)`)
	reBoardJobUUID        = newLazyRegexp(`(?i)^/[^/]+/([0-9a-f]{8}-[0-9a-f-]{27})\b`)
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
				if m := reGHJobPath.FindStringSubmatch(origU.Path); len(m) == 2 {
					origToken = m[1]
				}
			}
			if origToken == "" {
				origToken = origU.Query().Get("gh_jid")
			}
			if origToken == "" && (origHost == "jobs.lever.co" || origHost == "jobs.eu.lever.co" || origHost == "jobs.ashbyhq.com") {
				if m := reBoardJobUUID.FindStringSubmatch(origU.Path); len(m) == 2 {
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

func hasPasswordInputLinear(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCII(cleanVisibleHTML, "password") < 0 {
		return false
	}
	found := false
	scanOpenTagsLinear(cleanVisibleHTML, "input", maxHTMLScanChars, func(attrs string) bool {
		if strings.EqualFold(readSimpleTagAttr(attrs, "type"), "password") {
			found = true
			return false
		}
		return true
	})
	return found
}

func splitBalancedTagBlocks(src, tagLower string) (inside, outside string, found bool) {
	if src == "" || indexFoldASCII(src, "<"+tagLower) < 0 {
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
		nextOpen := indexFoldASCIICSGoFrom(src, openNeedle, scan)
		nextClose := indexFoldASCIICSGoFrom(src, closeNeedle, scan)
		for scan < n && depth > 0 {
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + len(openNeedle)
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
				continue
			}
			ca := nextClose + len(closeNeedle)
			if ca < n && src[ca] != '>' && src[ca] != ' ' && src[ca] != '\t' && src[ca] != '\n' && src[ca] != '\r' && src[ca] != '\f' {
				scan = ca
				nextClose = indexFoldASCIICSGoFrom(src, closeNeedle, scan)
				if nextOpen >= 0 && nextOpen < scan {
					nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
				}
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
				break
			}
			nextClose = indexFoldASCIICSGoFrom(src, closeNeedle, scan)
			if nextOpen >= 0 && nextOpen < scan {
				nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
			}
		}
		if endBlock < 0 {
			break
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

func stripBalancedTagBlocks(src, tagLower string) string {
	_, outside, _ := splitBalancedTagBlocks(src, tagLower)
	return outside
}

func hasDivWithClassSubstr(src, classSubLower string) bool {
	if src == "" || indexFoldASCII(src, classSubLower) < 0 {
		return false
	}
	found := false
	scanOpenTagsLinear(src, "div", maxHTMLScanChars, func(attrs string) bool {
		cls := readSimpleTagAttr(attrs, "class")
		if indexFoldASCII(cls, classSubLower) >= 0 {
			found = true
			return false
		}
		return true
	})
	return found
}

func stripDivsWithClassSubstr(src, classSubLower string) string {
	if src == "" || indexFoldASCII(src, classSubLower) < 0 {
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
		cls := readSimpleTagAttr(src[after:openEnd-1], "class")
		if indexFoldASCII(cls, classSubLower) < 0 {
			pos = openEnd
			continue
		}
		depth := 1
		scan := openEnd
		endBlock := -1
		nextOpen := indexFoldASCIICSGoFrom(src, "<div", scan)
		nextClose := indexFoldASCIICSGoFrom(src, "</div", scan)
		for scan < n && depth > 0 {
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + 4
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				nextOpen = indexFoldASCIICSGoFrom(src, "<div", scan)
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
				break
			}
			nextClose = indexFoldASCIICSGoFrom(src, "</div", scan)
			if nextOpen >= 0 && nextOpen < scan {
				nextOpen = indexFoldASCIICSGoFrom(src, "<div", scan)
			}
		}
		if endBlock < 0 {
			break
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

func splitMainPrePost(src string) (mainInside, preMainOutside, postMainOutside string, found bool) {
	if src == "" || indexFoldASCII(src, "<main") < 0 {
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
		nextOpen := indexFoldASCIICSGoFrom(src, openNeedle, scan)
		nextClose := indexFoldASCIICSGoFrom(src, closeNeedle, scan)
		for scan < n && depth > 0 {
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				na := nextOpen + len(openNeedle)
				if na < n && (src[na] == '>' || src[na] == ' ' || src[na] == '\t' || src[na] == '\n' || src[na] == '\r' || src[na] == '\f' || src[na] == '/') {
					depth++
				}
				scan = na
				nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
				continue
			}
			ca := nextClose + len(closeNeedle)
			if ca < n && src[ca] != '>' && src[ca] != ' ' && src[ca] != '\t' && src[ca] != '\n' && src[ca] != '\r' && src[ca] != '\f' {
				scan = ca
				nextClose = indexFoldASCIICSGoFrom(src, closeNeedle, scan)
				if nextOpen >= 0 && nextOpen < scan {
					nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
				}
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
				break
			}
			nextClose = indexFoldASCIICSGoFrom(src, closeNeedle, scan)
			if nextOpen >= 0 && nextOpen < scan {
				nextOpen = indexFoldASCIICSGoFrom(src, openNeedle, scan)
			}
		}
		if endBlock < 0 {
			break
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

func hasNonHeaderPasswordInput(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCII(cleanVisibleHTML, "password") < 0 {
		return false
	}
	stripped := stripBalancedTagBlocks(cleanVisibleHTML, "header")
	stripped = stripBalancedTagBlocks(stripped, "nav")
	return hasPasswordInputLinear(stripped)
}

func isPublicBidHeaderOnlyPassword(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCII(cleanVisibleHTML, "mets-field") < 0 {
		return false
	}
	var bodyOnly string
	mainInside, preMainOutside, postMainOutside, hasMain := splitMainPrePost(cleanVisibleHTML)
	if hasMain {
		if hasPasswordInputLinear(mainInside) || hasDivWithClassSubstr(mainInside, "loginwindow") {
			return false
		}
		preOutside := stripBalancedTagBlocks(preMainOutside, "header")
		preOutside = stripBalancedTagBlocks(preOutside, "nav")
		preOutside = stripDivsWithClassSubstr(preOutside, "loginwindow")
		postOutside := stripBalancedTagBlocks(postMainOutside, "header")
		postOutside = stripBalancedTagBlocks(postOutside, "nav")
		bodyOnly = mainInside + " " + preOutside + " " + postOutside
	} else {
		bodyOnly = stripBalancedTagBlocks(cleanVisibleHTML, "header")
		bodyOnly = stripBalancedTagBlocks(bodyOnly, "nav")
	}
	if hasPasswordInputLinear(bodyOnly) {
		return false
	}
	if indexFoldASCII(bodyOnly, "mets-field") < 0 {
		return false
	}
	// Require a non-empty non-login <h1> solicitation heading in the main body.
	hasValidH1 := false
	for _, m := range reH1Block.FindAllStringSubmatch(capStringBytesUTF8(bodyOnly, 65_536), 6) {
		h1Text := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAware(m[1], 4096)))
		if h1Text != "" && !reLoginGateHeading.MatchString(h1Text) {
			hasValidH1 = true
			break
		}
	}
	if !hasValidH1 {
		return false
	}
	lowBodyText := strings.ToLower(html.UnescapeString(stripTagsQuoteAware(capStringBytesUTF8(bodyOnly, 65_536), 65_536)))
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

func isSamlLoginWithPassword(finalURL, rawHTML, precomputedVisible string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8(rawHTML, maxHTMLScanChars)
	if indexFoldASCII(boundedRaw, "password") < 0 {
		return false
	}
	hasSamlURL := indexFoldASCII(finalURL, "/idp/profile/saml2/") >= 0 ||
		indexFoldASCII(finalURL, "/saml2/") >= 0 ||
		indexFoldASCII(finalURL, "samlrequest") >= 0
	hasSamlRaw := hasSamlURL ||
		indexFoldASCII(boundedRaw, "samlrequest") >= 0 ||
		indexFoldASCII(boundedRaw, "/idp/profile/saml2/") >= 0 ||
		indexFoldASCII(boundedRaw, "/saml2/") >= 0
	if !hasSamlRaw {
		return false
	}
	visible := precomputedVisible
	if visible == "" {
		visible = stripVisibleHTMLDropBlocksLinear(boundedRaw)
	}
	if !hasPasswordInputLinear(visible) {
		return false
	}
	if !hasSamlURL &&
		indexFoldASCII(visible, "samlrequest") < 0 &&
		indexFoldASCII(visible, "/idp/profile/saml2/") < 0 &&
		indexFoldASCII(visible, "/saml2/") < 0 {
		return false
	}
	return !hasRichSchemaJSONLD(boundedRaw)
}

func hasNonEmptyElementMatching(rawHTML string, matchTagAndAttrs func(tagLower, attrs string) bool) bool {
	if rawHTML == "" {
		return false
	}
	src := stripVisibleHTMLDropBlocksLinear(capStringBytesUTF8(rawHTML, maxHTMLScanChars))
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(src, cur) {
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
						} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(src, oc) {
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
			plain := stripTagsQuoteAware(inner, 65_536)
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

func hasLaserficheDocumentRows(boundedRaw string) bool {
	if indexFoldASCII(boundedRaw, "ocrtext") >= 0 ||
		indexFoldASCII(boundedRaw, "metadatapanel") >= 0 ||
		indexFoldASCII(boundedRaw, "doctext") >= 0 {
		if hasNonEmptyElementMatching(boundedRaw, func(tagLower, attrs string) bool {
			if tagLower != "div" && tagLower != "span" && tagLower != "p" && tagLower != "section" && tagLower != "td" {
				return false
			}
			if indexFoldASCII(attrs, "ocrtext") < 0 &&
				indexFoldASCII(attrs, "metadatapanel") < 0 &&
				indexFoldASCII(attrs, "doctext") < 0 {
				return false
			}
			id := strings.ToLower(readSimpleTagAttr(attrs, "id"))
			if id == "ocrtext" || id == "metadatapanel" {
				return true
			}
			cls := strings.ToLower(readSimpleTagAttr(attrs, "class"))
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
	scanOpenTagsLinear(boundedRaw, "a", maxHTMLScanChars, func(attrs string) bool {
		href := strings.ToLower(readSimpleTagAttr(attrs, "href"))
		if strings.Contains(href, "docview.aspx") || strings.Contains(href, "electronicfile.aspx") {
			hasDocLink = true
			return false
		}
		return true
	})
	return hasDocLink
}

func isLaserficheEmptyShell(finalURL, rawHTML string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8(rawHTML, maxHTMLScanChars)
	if (strings.Contains(boundedRaw, "STR_ERROR_PAGE_TITLE") || strings.Contains(boundedRaw, "INDEX_COOKIE_WARNING")) &&
		!hasRichSchemaJSONLD(boundedRaw) {
		return true
	}
	if strings.Contains(boundedRaw, "STR_VIDEO_LINK_DESCRIPTION") &&
		!hasLaserficheDocumentRows(boundedRaw) &&
		!hasRichSchemaJSONLD(boundedRaw) {
		return true
	}
	if indexFoldASCII(finalURL, "/weblink/") >= 0 &&
		(indexFoldASCII(finalURL, "cookiecheck.aspx") >= 0 ||
			indexFoldASCII(finalURL, "?cr=1") >= 0 ||
			indexFoldASCII(finalURL, "&cr=1") >= 0) {
		return !hasLaserficheDocumentRows(boundedRaw)
	}
	return false
}

func hasNonEmptyH1(cleanVisibleHTML string) bool {
	if cleanVisibleHTML == "" || indexFoldASCII(cleanVisibleHTML, "<h1") < 0 {
		return false
	}
	for _, m := range reH1Block.FindAllStringSubmatch(capStringBytesUTF8(cleanVisibleHTML, 131_072), 4) {
		if len(m) == 2 {
			txt := strings.TrimSpace(html.UnescapeString(stripTagsQuoteAware(m[1], 4096)))
			if txt != "" {
				return true
			}
		}
	}
	return false
}

func isMediaOnlyIframeHosts(hosts []string) bool {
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

func hasATSWidgetHost(hosts, srcs []string) bool {
	for _, h := range hosts {
		if reWidgetSameHostHint.MatchString(h) {
			return true
		}
	}
	for _, s := range srcs {
		if reWidgetSameHostHint.MatchString(s) {
			return true
		}
	}
	return false
}

func isPacerLoginWall(finalURL, rawHTML, proseOnly, title string, words int) bool {
	lowURL := strings.ToLower(finalURL)
	if rawHTML != "" {
		boundedRaw := capStringBytesUTF8(rawHTML, 262_144)
		if indexFoldASCII(boundedRaw, "log in to pcl") < 0 && indexFoldASCII(boundedRaw, "log in to pacer systems") < 0 {
			return false
		}
		if hasRichSchemaJSONLD(boundedRaw) {
			return false
		}
		vis := stripVisibleHTMLDropBlocksLinear(boundedRaw)
		if indexFoldASCII(vis, "<pre") >= 0 || indexFoldASCII(vis, "<code") >= 0 {
			vis = stripWafDropBlocksLinear(vis, false, false)
		}
		if indexFoldASCII(vis, "log in to pcl") < 0 && indexFoldASCII(vis, "log in to pacer systems") < 0 {
			return false
		}
		if hasPasswordInputLinear(vis) ||
			strings.Contains(lowURL, "pcl.uscourts.gov") ||
			strings.Contains(lowURL, "pacer.login.uscourts.gov") ||
			words < 200 ||
			indexFoldASCII(title, "pacer") >= 0 {
			return true
		}
		return false
	}
	if strings.Contains(lowURL, "pcl.uscourts.gov") || strings.Contains(lowURL, "pacer.login.uscourts.gov") {
		return indexFoldASCII(proseOnly, "log in to pcl") >= 0 || indexFoldASCII(proseOnly, "log in to pacer systems") >= 0
	}
	return false
}

func hasNonEmptySpanOrDivID(boundedRaw, idNeedleLower string) bool {
	if boundedRaw == "" || idNeedleLower == "" || indexFoldASCII(boundedRaw, idNeedleLower) < 0 {
		return false
	}
	return hasNonEmptyElementMatching(boundedRaw, func(tagLower, attrs string) bool {
		if tagLower != "span" && tagLower != "div" {
			return false
		}
		if indexFoldASCII(attrs, idNeedleLower) < 0 {
			return false
		}
		id := strings.ToLower(readSimpleTagAttr(attrs, "id"))
		return id != "" && strings.Contains(id, idNeedleLower)
	})
}

func isAccelaEmptyShell(finalURL, rawHTML, title string) bool {
	if rawHTML == "" {
		return false
	}
	boundedRaw := capStringBytesUTF8(rawHTML, maxHTMLScanChars)
	isAccelaHostOrPath := indexFoldASCII(finalURL, "accela.com") >= 0 ||
		indexFoldASCII(finalURL, "/citizenaccess/") >= 0
	isAccelaTitle := indexFoldASCII(title, "accela citizen access") >= 0 ||
		indexFoldASCII(boundedRaw, "accela citizen access") >= 0
	isDefaultAspx := indexFoldASCII(finalURL, "/default.aspx") >= 0
	hasMsgBar := indexFoldASCII(boundedRaw, "message bar") >= 0
	hasAspNetForm := indexFoldASCII(boundedRaw, "aspnetform") >= 0
	hasAccelaMarker := isAccelaHostOrPath || isAccelaTitle ||
		(hasAspNetForm && hasMsgBar && indexFoldASCII(boundedRaw, "accela") >= 0)

	if !(hasAccelaMarker && (isDefaultAspx || (hasMsgBar && hasAspNetForm))) {
		return false
	}
	if hasNonEmptySpanOrDivID(boundedRaw, "lblpermitnumber") ||
		hasNonEmptySpanOrDivID(boundedRaw, "lblpermittype") ||
		hasNonEmptySpanOrDivID(boundedRaw, "divworklocation") ||
		hasNonEmptySpanOrDivID(boundedRaw, "divprojectdescription") ||
		hasRichSchemaJSONLD(boundedRaw) {
		return false
	}
	return true
}

func hasAnubisPoWMarkers(lowerBody string) bool {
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
	return hasAnubisStructure(lowerBody)
}

func hasHashcashPoWMarkers(lowerBody string) bool {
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
		reHashcashConfigAssign.MatchString(lowerBody)
}

func isChamberMasterEmptyMnContent(rawHTML string) bool {
	if !hasDivWithClassSubstr(rawHTML, "mn-content") {
		return false
	}
	return !hasNonEmptyElementMatching(rawHTML, func(tagLower, attrs string) bool {
		if tagLower != "div" {
			return false
		}
		cls := strings.ToLower(readSimpleTagAttr(attrs, "class"))
		for _, tok := range strings.Fields(cls) {
			if tok == "mn-content" {
				return true
			}
		}
		return false
	})
}

func isEmptyMainDataBasepathShell(rawHTML string) bool {
	if (indexFoldASCII(rawHTML, `id="main"`) < 0 && indexFoldASCII(rawHTML, `id='main'`) < 0) ||
		indexFoldASCII(rawHTML, "data-basepath=") < 0 {
		return false
	}
	matchedOpenTag := false
	hasNonEmpty := hasNonEmptyElementMatching(rawHTML, func(tagLower, attrs string) bool {
		if tagLower != "div" && tagLower != "main" && tagLower != "section" {
			return false
		}
		if indexFoldASCII(attrs, "data-basepath") < 0 {
			return false
		}
		if strings.ToLower(readSimpleTagAttr(attrs, "id")) != "main" {
			return false
		}
		if readSimpleTagAttr(attrs, "data-basepath") == "" && indexFoldASCII(attrs, "data-basepath=") < 0 {
			return false
		}
		matchedOpenTag = true
		return true
	})
	return matchedOpenTag && !hasNonEmpty
}

func isWildApricotLoginOnlyShell(rawHTML string) bool {
	lowRaw := strings.ToLower(capStringBytesUTF8(rawHTML, maxHTMLScanChars))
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
	low := strings.ToLower(capStringBytesUTF8(trimmed, 8_192))
	if strings.Contains(low, "<html") || strings.Contains(low, "<!doctype") {
		return false
	}
	return reStatusPageNotFoundJSON.MatchString(low)
}

func stripHTMLCommentsLinear(s string) string {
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

func stripVisibleSoft404Noise(cleanVisibleHTML string) string {
	stripped := stripHTMLCommentsLinear(cleanVisibleHTML)
	if indexFoldASCII(stripped, "</head") >= 0 {
		stripped = reHeadBlock.ReplaceAllString(stripped, " ")
	}
	if indexFoldASCII(stripped, "</pre") >= 0 ||
		indexFoldASCII(stripped, "</code") >= 0 ||
		indexFoldASCII(stripped, "</blockquote") >= 0 ||
		indexFoldASCII(stripped, "</textarea") >= 0 {
		stripped = stripWafDropBlocksLinear(stripped, false, false)
	}
	return stripped
}

func isNonEmptyJSONErrorVal(v any) bool {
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

func isAPIErrorJSONNestedResult(m map[string]any, depth int) (hasErr bool, hasData bool) {
	if len(m) == 0 || depth > 3 {
		return false, false
	}
	for k, v := range m {
		lk := strings.ToLower(k)
		// servicenotification: NSF Awards API error envelope {"response":{"serviceNotification":[...]}}.
		if lk == "error" || lk == "errors" || lk == "err" || lk == "errormessage" || lk == "webserviceerror" || lk == "servicenotification" {
			if isNonEmptyJSONErrorVal(v) {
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
				subErr, subData := isAPIErrorJSONNestedResult(sub, depth+1)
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

func stripXSSIJSONPrefix(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "])}while(1);</x>") {
		return strings.TrimSpace(trimmed[len("])}while(1);</x>"):])
	}
	if strings.HasPrefix(trimmed, "])}while(1);") {
		return strings.TrimSpace(trimmed[len("])}while(1);"):])
	}
	return trimmed
}

func isAPIErrorJSONArrayItem(m map[string]any) bool {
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
			if isNonEmptyJSONErrorVal(v) {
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

func isAPIErrorJSONShell(raw string) bool {
	trimmed := stripXSSIJSONPrefix(raw)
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
			if !ok || !isAPIErrorJSONArrayItem(m) {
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
			if isNonEmptyJSONErrorVal(v) {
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
				subErr, subData := isAPIErrorJSONNestedResult(m, 1)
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
				if reNotFoundBody.MatchString(s) ||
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

func isXMLShortErrorShell(raw string) bool {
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

func hasSecurityTxtContact(raw string) bool {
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

func isEmptyJSONResponseShell(raw string) bool {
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

func isEmptySDNListShell(raw string) bool {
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

func isEmptyXMLFeedShell(raw string) bool {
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

func isProtectedWPJSONShell(raw string) bool {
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
		h := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
		if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
			h == "archive.org" || strings.HasSuffix(h, ".archive.org") {
			return false
		}
	}

	out := strings.ToLower(strings.TrimSpace(outcome))
	switch out {
	case "ok",
		"not_tried",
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

// robotsUnreachableSuggestion explains a `robots_unreachable` block. An HTTP 429 on /robots.txt is reported as
// rate limiting rather than "timed out or returned 5xx" (both assume disallow temporarily).
func robotsUnreachableSuggestion(labelHost, diag string) string {
	if reRobots429.MatchString(diag) {
		return labelHost + "'s /robots.txt is rate-limited (429) (disallow assumed temporarily). Retry after a pause."
	}
	if reRobotsTLS.MatchString(diag) {
		return labelHost + " presents a TLS certificate that does not verify for this host, so /robots.txt could not be read. This is a fault on the site; retrying will not help until the site fixes its certificate."
	}
	return labelHost + "'s /robots.txt timed out or returned 5xx (disallow assumed temporarily). Retry shortly."
}

// RefineBlockedMapInput is what RefineBlockedMap reads of a fetch.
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

	if outStr == "dns_not_found" || reDNSNotFound.MatchString(probStr) {
		return nil
	}

	baseReason, _ := in.BaseBlocked["reason"].(string)
	if outStr == "scheme_downgrade" || (outStr == "blocked" && baseReason == "scheme_downgrade") || reSchemeDowngrade.MatchString(probStr) {
		return map[string]any{
			"reason":    "scheme_downgrade",
			"retryable": false,
			"message":   "HTTPS-to-HTTP scheme downgrade redirect was blocked.",
		}
	}

	if outStr == "blocked_ssrf" || (outStr == "blocked" && baseReason == "ssrf") || reSSRFBlocked.MatchString(probStr) {
		return map[string]any{
			"reason":    "ssrf",
			"retryable": false,
			"message":   "Target or redirect resolved to a non-public/metadata IP address and was blocked.",
		}
	}

	if strings.HasPrefix(strings.ToLower(probStr), "robots_unreachable") ||
		((outStr == "stop" || outStr == "robots_unreachable" || outStr == "error") && reRobotsUnreachable.MatchString(probStr)) {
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
			const maxRetryAfterSecs = 86400 * 365
			secs, err := strconv.ParseInt(ra, 10, 64)
			if errors.Is(err, strconv.ErrRange) {
				secs = maxRetryAfterSecs
				err = nil
			}
			if err == nil && secs >= 0 {
				if secs > maxRetryAfterSecs {
					secs = maxRetryAfterSecs
				}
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
		if baseSug != "" && !reDisallowsPathInRobots.MatchString(baseSug) {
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
		if reAggregatorSug.MatchString(sug) || cat == "aggregator" {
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
