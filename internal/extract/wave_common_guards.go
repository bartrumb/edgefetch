package extract

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
)

// Shared lazy guard & utility regex bank for wave*.go and round2_*.go (Phase 1.4).
// CRITICAL: waveCommonRxGenericTitle contains ONLY universal empty-shell titles.
// Never add bare brand, domain, or portal names here; pass per-wave/adapter titles
// via waveNegativeTitleOpts.ExtraGenericTitles.
var (
	waveCommonRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|403\s+error|error\s+403|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|404\s+error\s+page|we\s+couldn'?t\s+find\s+that(?:\s+page)?|we'?re\s+unable\s+to\s+find\s+the\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked|unsuccessful)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+(?:check|verification|checkpoint)|verifying\s+your\s+browser|checking\s+your\s+browser|verify\s+you\s+are\s+human|vercel\s+security\s+checkpoint|making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?|cname\s+cross-user\s+banned|warning:\s*blocked)(?:\b|$)`)
	waveCommonRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|temporarily\s+down|service\s+unavailable|site\s+(?:is\s+)?under\s+maintenance|site\s+maintenance|system\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	waveCommonRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|402|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|runtime\s+error|application\s+error|system\s+error|unexpected\s+error|whitelabel\s+error\s+page|404\s+error\s+page|error\s+page|(?:400|401|402|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|402|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	waveCommonRxGenericTitle  = newLazyRegexp(`(?i)^\s*(?:loading(?:\.{0,3})?|please\s+wait\.{0,3}|redirecting\.{0,3}|just\s+a\s+moment\.{0,3}|home|welcome|index|untitled)\s*[:.!]?\s*$`)
	waveCommonRxLoginTitle    = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|login|member\s+login|account\s+login|authentication\s+required|sso\s+login|single\s+sign[- ]on|web\s+login|central\s+authentication)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)

	waveCommonRxISODate   = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	waveCommonRxSlashDate = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})(?:\s+(\d{1,2}:\d{2}))?$`)
	waveCommonRxPriceNum  = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|JPY|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)

	wave3RxEmptyRootDiv     = newLazyRegexp(`(?i)<div\b[^>]*\bid=["'](?:root|app|__next|react-root)["'][^>]*>\s*</div>`)
	wave3RxEmptyRootDivMain = newLazyRegexp(`(?i)<div\b[^>]*\bid=["'](?:root|app|__next|react-root|main-content)["'][^>]*>\s*</div>`)
)

// wave3RootDivIDLiterals are the only `id=` values the empty-root-div regexes accept, quoted either way.
var wave3RootDivIDLiterals = []string{
	`id="root"`, `id='root'`, `id="app"`, `id='app'`, `id="__next"`, `id='__next'`, `id="react-root"`, `id='react-root'`,
}

var wave3MainContentIDLiterals = []string{`id="main-content"`, `id='main-content'`}

func wave3HasRootDivIDLiteral(s string, includeMainContent bool) bool {
	has := func(lit string) bool { return indexFoldASCIIExtract(s, lit) >= 0 }
	for _, lit := range wave3RootDivIDLiterals {
		if has(lit) {
			return true
		}
	}
	if includeMainContent {
		for _, lit := range wave3MainContentIDLiterals {
			if has(lit) {
				return true
			}
		}
	}
	return false
}

func wave3HasEmptyRootDivShell(rawHTML, probeLower string, includeMainContent bool) bool {
	rx := wave3RxEmptyRootDiv
	if includeMainContent {
		rx = wave3RxEmptyRootDivMain
	}
	if strings.Contains(probeLower, "<div") && wave3HasRootDivIDLiteral(probeLower, includeMainContent) && rx.MatchString(probeLower) {
		return true
	}
	if len(rawHTML) > 65536 && len(rawHTML) <= 262144 {
		tail := rawHTML[65400:]
		if indexFoldASCIIExtract(tail, "<div") >= 0 && wave3HasRootDivIDLiteral(tail, includeMainContent) && rx.MatchString(tail) {
			return true
		}
	}
	return false
}

// runCompanionNoOpHTML is the canonical shared HTML no-op stub for companion-only
// manifests that must never preempt commerce/content HTML extractors or Tier 1A/1B fallbacks.
func runCompanionNoOpHTML() *DeclarativePostFetchResult {
	return nil
}

// ── Linear Text, Tag, Whitespace, Date, and Currency Primitives ──────────────────

// waveCommonStripHTMLTags is the exact O(N) linear equivalent of `<[^>]+>.ReplaceAllString(s, sep)`
// where sep is " " when space is true and "" when space is false.
func waveCommonStripHTMLTags(s string, space bool) string {
	if strings.IndexByte(s, '<') < 0 || strings.IndexByte(s, '>') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		if s[i] == '<' && i+1 < n {
			if s[i+1] == '>' {
				sb.WriteByte('<')
				i++
				continue
			}
			rel := strings.IndexByte(s[i+1:], '>')
			if rel < 0 {
				sb.WriteString(s[i:])
				break
			}
			if space {
				sb.WriteByte(' ')
			}
			i = i + 1 + rel + 1
			continue
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

// waveCommonHasHTMLTagProbe is the exact O(N) linear equivalent of `<[a-zA-Z!/]`.
func waveCommonHasHTMLTagProbe(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '<' {
			c := s[i+1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '!' || c == '/' {
				return true
			}
		}
	}
	return false
}

// waveCommonCollapseSpace is the exact O(N) linear equivalent of `[ \t\r\n]+.ReplaceAllString(s, " ")`.
func waveCommonCollapseSpace(s string) string {
	if s == "" {
		return ""
	}
	needs := false
	prevSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' || c == '\r' || c == '\n' {
			needs = true
			break
		}
		if c == ' ' {
			if prevSpace {
				needs = true
				break
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
	}
	if !needs {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	inSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
		} else {
			sb.WriteByte(c)
			inSpace = false
		}
	}
	return sb.String()
}

// waveCommonCollapseHorizSpace is the exact O(N) linear equivalent of `[ \t]+.ReplaceAllString(s, " ")`.
func waveCommonCollapseHorizSpace(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	inSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' {
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
		} else {
			sb.WriteByte(c)
			inSpace = false
		}
	}
	return sb.String()
}

// waveCommonCleanText strips HTML tags with space separation, decodes HTML entities,
// strips any newly decoded tags, collapses ASCII whitespace, and trims ends.
func waveCommonCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = waveCommonStripHTMLTags(s, true)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = waveCommonStripHTMLTags(s, true)
		}
	}
	return strings.TrimSpace(waveCommonCollapseSpace(s))
}

func waveCommonIsCurrency3(s string, allowLower bool) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			continue
		}
		if allowLower && c >= 'a' && c <= 'z' {
			continue
		}
		return false
	}
	return true
}

func waveCommonExtractPriceNum(s string) string {
	if m := waveCommonRxPriceNum.FindStringSubmatch(s); len(m) >= 2 {
		return m[1]
	}
	return ""
}

func waveCommonMatchISODatePrefix(s string, strictSpaceTimeEnd bool) (string, bool) {
	m := waveCommonRxISODate.FindStringSubmatch(s)
	if len(m) < 2 {
		return "", false
	}
	if strictSpaceTimeEnd && len(s) > 10 && s[10] == ' ' {
		// Require full string consumed (`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(?::\d{2})?$`)
		if len(m[0]) != len(s) {
			return "", false
		}
	}
	return m[1], true
}

func waveCommonParseUSSlashDate(s string, allowTime bool) (mm, dd, yyyy, hhmm string, ok bool) {
	m := waveCommonRxSlashDate.FindStringSubmatch(s)
	if len(m) < 4 {
		return "", "", "", "", false
	}
	if !allowTime && len(m) >= 5 && m[4] != "" {
		return "", "", "", "", false
	}
	if len(m) >= 5 {
		hhmm = m[4]
	}
	return m[1], m[2], m[3], hhmm, true
}

func waveCommonParseCompactYMD(s string) (yyyy, mm, dd string, ok bool) {
	if len(s) != 8 {
		return "", "", "", false
	}
	for i := 0; i < 8; i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", "", "", false
		}
	}
	return s[:4], s[4:6], s[6:8], true
}

func waveCommonParseYMDSlashDate(s string, tailMode int, requireTwoDigits bool) (yyyy, mm, dd string, ok bool) {
	// tailMode: 0 = end-anchored, 1 = optional ` HH:MM(:SS)?`, 2 = allow any trailing suffix
	if len(s) < 8 {
		return "", "", "", false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", "", "", false
		}
	}
	if s[4] != '/' {
		return "", "", "", false
	}
	rest := s[5:]
	sl := strings.IndexByte(rest, '/')
	if sl < 1 || sl > 2 || (requireTwoDigits && sl != 2) {
		return "", "", "", false
	}
	mPart := rest[:sl]
	for i := 0; i < len(mPart); i++ {
		if mPart[i] < '0' || mPart[i] > '9' {
			return "", "", "", false
		}
	}
	dRest := rest[sl+1:]
	dLen := 0
	for dLen < len(dRest) && dLen < 2 && dRest[dLen] >= '0' && dRest[dLen] <= '9' {
		dLen++
	}
	if dLen < 1 || (requireTwoDigits && dLen != 2) {
		return "", "", "", false
	}
	dPart := dRest[:dLen]
	tail := dRest[dLen:]
	if tail != "" {
		if tailMode == 0 {
			return "", "", "", false
		}
		if tailMode == 1 {
			tTrim := strings.TrimLeft(tail, " \t")
			if len(tTrim) == len(tail) || (len(tTrim) != 5 && len(tTrim) != 8) {
				return "", "", "", false
			}
			isDig := func(b byte) bool { return b >= '0' && b <= '9' }
			if !isDig(tTrim[0]) || !isDig(tTrim[1]) || tTrim[2] != ':' || !isDig(tTrim[3]) || !isDig(tTrim[4]) {
				return "", "", "", false
			}
			if len(tTrim) == 8 && (tTrim[5] != ':' || !isDig(tTrim[6]) || !isDig(tTrim[7])) {
				return "", "", "", false
			}
		}
	}
	return s[:4], mPart, dPart, true
}

func waveCommonFindISODateInText(s string, includeTime bool) string {
	isDigit := func(b byte) bool { return b >= '0' && b <= '9' }
	isWord := func(b byte) bool {
		return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
	}
	for i := 0; i+10 <= len(s); i++ {
		if s[i+4] != '-' || s[i+7] != '-' {
			continue
		}
		if i > 0 && isWord(s[i-1]) {
			continue
		}
		if !isDigit(s[i]) || !isDigit(s[i+1]) || !isDigit(s[i+2]) || !isDigit(s[i+3]) ||
			!isDigit(s[i+5]) || !isDigit(s[i+6]) || !isDigit(s[i+8]) || !isDigit(s[i+9]) {
			continue
		}
		end := i + 10
		if includeTime && end+9 <= len(s) && s[end] == 'T' &&
			isDigit(s[end+1]) && isDigit(s[end+2]) && s[end+3] == ':' &&
			isDigit(s[end+4]) && isDigit(s[end+5]) && s[end+6] == ':' &&
			isDigit(s[end+7]) && isDigit(s[end+8]) {
			tEnd := end + 9
			if tEnd < len(s) && s[tEnd] == '.' {
				j := tEnd + 1
				for j < len(s) && isDigit(s[j]) {
					j++
				}
				if j > tEnd+1 {
					tEnd = j
				}
			}
			if tEnd < len(s) && s[tEnd] == 'Z' {
				end = tEnd + 1
			} else if tEnd+6 <= len(s) && (s[tEnd] == '+' || s[tEnd] == '-') &&
				isDigit(s[tEnd+1]) && isDigit(s[tEnd+2]) && s[tEnd+3] == ':' &&
				isDigit(s[tEnd+4]) && isDigit(s[tEnd+5]) {
				end = tEnd + 6
			}
		}
		if end < len(s) && isWord(s[end]) {
			continue
		}
		return s[i:end]
	}
	return ""
}

// ── Shared Negative URL, Negative Title, and Negative HTML Shell Guards ──────────

type waveNegativeURLOpts struct {
	DisableDefaultURLCheck bool
	SkipDefault404AndMaint bool // e.g. wave2c_health_transport only checks path suffixes /404, /404.html, /error*
	RejectError1           bool
	Reject404Dot           bool
	RejectPageNotFound     bool
	RejectLoginPaths       bool
	RejectSigninSignup     bool
	RejectSignupPath       bool
	RejectErrorAspx        bool
	RejectStoreSegments    bool
	ExtraURLSubstrings     []string
	ExtraPathSubstrings    []string
	ExtraPathSuffixes      []string
	PathExemptions         []string
}

func waveCommonExtractURLPathLower(uLower string) string {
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
	return pathOnly
}

func waveCommonIsNegativeURL(rawURL string, opts *waveNegativeURLOpts) bool {
	uLower := strings.ToLower(strings.TrimSpace(rawURL))
	if uLower == "" {
		return false
	}
	if opts != nil && opts.DisableDefaultURLCheck {
		return false
	}
	if opts != nil {
		for _, ex := range opts.PathExemptions {
			if ex != "" && strings.Contains(uLower, ex) {
				return false
			}
		}
		if opts.RejectStoreSegments {
			u, err := url.Parse(strings.TrimSpace(rawURL))
			if err != nil {
				return false
			}
			p := strings.ToLower(u.Path)
			for _, seg := range strings.Split(p, "/") {
				switch seg {
				case "error", "404", "403", "500", "502", "503", "not-found", "page-not-found", "maintenance", "unavailable", "cdn-cgi":
					return true
				}
			}
			return strings.Contains(p, "/cdn-cgi/challenge")
		}
	}

	skipDef := opts != nil && opts.SkipDefault404AndMaint
	if !skipDef {
		if strings.Contains(uLower, "/404") ||
			strings.Contains(uLower, "/not-found") ||
			strings.Contains(uLower, "/maintenance") ||
			strings.Contains(uLower, "error=true") {
			return true
		}
	}
	if opts != nil {
		if opts.RejectError1 && strings.Contains(uLower, "error=1") {
			return true
		}
		if opts.Reject404Dot && strings.Contains(uLower, "404.") {
			return true
		}
		if opts.RejectPageNotFound && strings.Contains(uLower, "/page-not-found") {
			return true
		}
		for _, sub := range opts.ExtraURLSubstrings {
			if sub != "" && strings.Contains(uLower, sub) {
				return true
			}
		}
	}

	pathOnly := waveCommonExtractURLPathLower(uLower)
	if strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") {
		return true
	}
	if opts != nil {
		if opts.RejectErrorAspx && strings.HasSuffix(pathOnly, "/error.aspx") {
			return true
		}
		if opts.RejectLoginPaths && (strings.HasSuffix(pathOnly, "/login") || strings.Contains(pathOnly, "/login/")) {
			return true
		}
		if opts.RejectSigninSignup && (strings.HasSuffix(pathOnly, "/signin") || strings.HasSuffix(pathOnly, "/sign-in")) {
			return true
		}
		if opts.RejectSignupPath && strings.HasSuffix(pathOnly, "/signup") {
			return true
		}
		for _, ps := range opts.ExtraPathSubstrings {
			if ps != "" && strings.Contains(pathOnly, ps) {
				return true
			}
		}
		for _, sfx := range opts.ExtraPathSuffixes {
			if sfx != "" && strings.HasSuffix(pathOnly, sfx) {
				return true
			}
		}
	}
	return false
}

type waveNegativeTitleOpts struct {
	DisallowTrailingErrorSep  bool
	HelpCenterStrictTitle     bool
	CheckLoginTitle           bool
	CheckGenericTitleInNeg    bool
	AllowTrailingPunctGeneric bool
	ExtraNotFoundWordTokens   []string // matched word-bounded case-insensitively with collapsed whitespace
	ExtraNotFoundSubstrings   []string
	ExtraMaintSubstrings      []string
	ExtraErrorPrefixes        []string // matched at start before optional separator
	ExtraErrorSuffixes        []string // matched after trailing separator
	ExtraLoginSubstrings      []string
	ExtraGenericTitles        []string // lowercase whitespace-collapsed exact titles (adapter/wave-scoped ONLY)
	ExtraGenericTitlePrefixes []string // lowercase whitespace-collapsed prefixes
}

func waveCommonContainsWordBounded(normLower, phraseLower string) bool {
	if phraseLower == "" {
		return false
	}
	isWord := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
	}
	start := 0
	for start <= len(normLower)-len(phraseLower) {
		idx := strings.Index(normLower[start:], phraseLower)
		if idx < 0 {
			return false
		}
		abs := start + idx
		end := abs + len(phraseLower)
		leftOK := !isWord(phraseLower[0]) || abs == 0 || !isWord(normLower[abs-1])
		rightOK := !isWord(phraseLower[len(phraseLower)-1]) || end == len(normLower) || !isWord(normLower[end])
		if leftOK && rightOK {
			return true
		}
		start = abs + 1
	}
	return false
}

func waveCommonHasTrailingErrorSep(normLower string, extraSuffixes []string) bool {
	checkBeforeSep := func(s string) bool {
		for _, sep := range []string{"|", "-", "\u2013", "\u2014", ":"} {
			if idx := strings.LastIndex(s, sep); idx >= 0 {
				tail := strings.TrimSpace(s[idx+len(sep):])
				if tail == "error" {
					return true
				}
				for _, es := range extraSuffixes {
					if es != "" && tail == es {
						return true
					}
				}
			}
		}
		return false
	}
	return checkBeforeSep(normLower)
}

func waveCommonIsGenericTitle(title string, opts *waveNegativeTitleOpts) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	if waveCommonRxGenericTitle.MatchString(t) {
		return true
	}
	if opts == nil {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(waveCommonCollapseSpace(t)))
	normTrim := norm
	if opts.AllowTrailingPunctGeneric {
		normTrim = strings.TrimSpace(strings.TrimRight(norm, ":.!"))
	}
	for _, gt := range opts.ExtraGenericTitles {
		if gt == "" {
			continue
		}
		if norm == gt || (opts.AllowTrailingPunctGeneric && normTrim == gt) {
			return true
		}
	}
	for _, gp := range opts.ExtraGenericTitlePrefixes {
		if gp != "" && strings.HasPrefix(norm, gp) {
			return true
		}
	}
	return false
}

func waveCommonMatchesHelpCenterTitle(norm string) bool {
	// Strict help-center title rejection preserving Bosch eBike legitimate "Error Code 500" / "Error: ..." titles.
	if waveCommonRxMaintTitle.MatchString(norm) {
		return true
	}
	for _, sub := range []string{
		"oops! page not found",
		"attention required",
		"just a moment",
		"doesn't exist (404)",
		"doesnt exist (404)",
		"4o4!",
		"4o.4!",
	} {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	if strings.Contains(norm, "uh oh.") && strings.Contains(norm, "exist") {
		return true
	}
	if waveCommonContainsWordBounded(norm, "helpjuice login") ||
		waveCommonContainsWordBounded(norm, "log in to atlassian") ||
		strings.Contains(norm, "sign in -") || strings.Contains(norm, "sign in |") || strings.Contains(norm, "sign in :") || strings.Contains(norm, "sign in:") ||
		strings.Contains(norm, "login -") || strings.Contains(norm, "login |") || strings.Contains(norm, "login :") || strings.Contains(norm, "login:") ||
		strings.Contains(norm, "welcome back!") {
		return true
	}
	if waveCommonHasTrailingErrorSep(norm, nil) {
		return true
	}
	// Prefix error check WITHOUT colon separator on bare "error" (so "Error: E500" or "Error Code 500" does not match).
	for _, ep := range []string{
		"403 server error", "404 server error", "500 server error", "502 server error", "503 server error",
		"403 internal server error", "404 internal server error", "500 internal server error", "502 internal server error", "503 internal server error",
		"internal server error", "server error", "application error", "system error", "unexpected error", "error page",
		"403 error", "404 error", "500 error", "502 error", "503 error",
		"error 403", "error 404", "error 500", "error 502", "error 503",
		"error",
	} {
		if norm == ep ||
			strings.HasPrefix(norm, ep+" |") || strings.HasPrefix(norm, ep+"|") ||
			strings.HasPrefix(norm, ep+" \u2013") || strings.HasPrefix(norm, ep+"\u2013") ||
			strings.HasPrefix(norm, ep+" \u2014") || strings.HasPrefix(norm, ep+"\u2014") ||
			strings.HasPrefix(norm, ep+" -") {
			return true
		}
	}
	// Segment-bounded 404 / 403 / not found / access denied / not permitted
	splitSegs := func(s string) []string {
		normalized := s
		for _, sep := range []string{"|", "\u2013", "\u2014", "\u00b7", "\u2022", " - "} {
			normalized = strings.ReplaceAll(normalized, sep, "\x00")
		}
		return strings.Split(normalized, "\x00")
	}
	for _, seg := range splitSegs(norm) {
		st := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(seg), ".!?"))
		if idx := strings.LastIndexByte(st, ':'); idx >= 0 {
			tail := strings.TrimSpace(st[idx+1:])
			if tail != "" {
				st = tail
			}
		}
		switch st {
		case "404", "404 not found", "404 page not found", "404 article not found", "404 error",
			"403", "403 forbidden", "http 403", "http 403 forbidden", "forbidden",
			"page not found", "article not found", "not found", "access denied",
			"error 403", "error 404", "error403", "error404", "not permitted", "(404)":
			return true
		}
		if strings.HasPrefix(st, "(404)") {
			return true
		}
	}
	return false
}

func waveCommonIsNegativeTitle(title string, opts *waveNegativeTitleOpts) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(waveCommonCollapseSpace(t)))
	if opts != nil && opts.HelpCenterStrictTitle {
		return waveCommonMatchesHelpCenterTitle(norm)
	}
	if waveCommonRxNotFoundTitle.MatchString(t) ||
		waveCommonRxMaintTitle.MatchString(t) ||
		waveCommonRxErrorTitle.MatchString(t) {
		return true
	}
	if opts == nil {
		return waveCommonHasTrailingErrorSep(norm, nil)
	}
	if !opts.DisallowTrailingErrorSep && waveCommonHasTrailingErrorSep(norm, opts.ExtraErrorSuffixes) {
		return true
	}
	if opts.CheckLoginTitle && waveCommonRxLoginTitle.MatchString(t) {
		return true
	}
	if opts.CheckGenericTitleInNeg && waveCommonIsGenericTitle(t, opts) {
		return true
	}
	for _, wt := range opts.ExtraNotFoundWordTokens {
		if waveCommonContainsWordBounded(norm, wt) {
			return true
		}
	}
	for _, sub := range opts.ExtraNotFoundSubstrings {
		if sub != "" && strings.Contains(norm, sub) {
			return true
		}
	}
	for _, ms := range opts.ExtraMaintSubstrings {
		if ms != "" && strings.Contains(norm, ms) {
			return true
		}
	}
	for _, ep := range opts.ExtraErrorPrefixes {
		if ep == "" {
			continue
		}
		if norm == ep {
			return true
		}
		if strings.HasPrefix(norm, ep) {
			rest := strings.TrimSpace(norm[len(ep):])
			if rest != "" && (rest[0] == '|' || rest[0] == '-' || rest[0] == ':' || strings.HasPrefix(rest, "\u2013") || strings.HasPrefix(rest, "\u2014")) {
				return true
			}
		}
	}
	for _, ls := range opts.ExtraLoginSubstrings {
		if ls != "" && strings.Contains(norm, ls) {
			return true
		}
	}
	return false
}

type waveNegativeShellOpts struct {
	URL                     waveNegativeURLOpts
	Title                   waveNegativeTitleOpts
	AllowEmptyRawHTML       bool
	RequireAngleBracket     bool
	GateChallengePlatform   bool // only reject challenge-platform / cf-turnstile when small & !hasRealBodyMarkers
	GateTurnstileBodyMaxB   int  // e.g. 32768 for wave2d_dev (default 16384 when GateChallengePlatform is true)
	GatePermissionOnDOM     bool // wave2b_help_centers visible permission check
	CheckOGURL404           bool
	CheckH1Negative         bool
	CheckLoginTitleMaxBytes int
	CheckPasswordWall       bool
	PasswordRequireSmall    bool // require len(rawHTML) < 32768 && !hasJSONLD for password check
	PasswordExemptMarkers   []string
	HardBodyMarkers         []string
	ConditionalMaintMaxB    int
	SPAShellMaxBytes        int  // < 0 disables SPA shell check; 0 = unbounded when !hasRealBodyMarkers; > 0 = byte cap
	UseRootDivRegex         bool // check wave3HasEmptyRootDivShell
	IncludeMainContentDiv   bool
	CheckAppRootPrefix      bool // also match `<app-root ` / `<app-root>`
	ExtraSPAShellMarkers    []string
	ExtraRichBodyMarkers    []string
	FullScanRichBodyMaxB    int // max rawHTML size to lowercase for rich markers (default 262144; 0 = 262144; -1 = full)
	CustomCheck             func(mode, rawHTML, probeLower, baseURL, title string, hasRealBody bool) bool
}

var waveDefaultHardWAFMarkers = []string{
	"cf-browser-verification",
	"_cf_chl_opt",
	"cf_chl_opt",
	"attention required! | cloudflare",
	"errors.edgesuite.net",
	"<title>access denied</title>",
	"<title>403 forbidden</title>",
}

func waveCommonHasNegativeShell(mode, rawHTML, preProbeLower, baseURL string, opts *waveNegativeShellOpts) bool {
	if opts == nil || !opts.AllowEmptyRawHTML {
		if strings.TrimSpace(rawHTML) == "" {
			return true
		}
	}
	if opts != nil && opts.RequireAngleBracket && strings.IndexByte(rawHTML, '>') < 0 {
		return true
	}
	var urlOpts *waveNegativeURLOpts
	var titleOpts *waveNegativeTitleOpts
	if opts != nil {
		urlOpts = &opts.URL
		titleOpts = &opts.Title
	}
	if waveCommonIsNegativeURL(baseURL, urlOpts) {
		return true
	}

	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := preProbeLower
	if probeLower == "" {
		probeLower = asciiLowerExtractString(probe)
	}

	for _, m := range waveDefaultHardWAFMarkers {
		if strings.Contains(probeLower, m) {
			return true
		}
	}

	gatePerm := opts != nil && opts.GatePermissionOnDOM
	if !gatePerm && strings.Contains(probeLower, "you don't have permission to access") {
		return true
	}
	if gatePerm && (strings.Contains(probeLower, "you don't have permission to access") || strings.Contains(probeLower, "you do not have permission to access")) {
		visLower := asciiLowerExtractString(stripScriptsStylesNoscriptDeclHTML(probe))
		if (strings.Contains(visLower, "you don't have permission to access") || strings.Contains(visLower, "you do not have permission to access")) && !hasNonErrorHelpCenterBodyDOM(rawHTML) {
			return true
		}
	}

	gateChallenge := opts != nil && opts.GateChallengePlatform
	if !gateChallenge {
		if strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "cf-turnstile") {
			return true
		}
	}

	if opts != nil {
		for _, hm := range opts.HardBodyMarkers {
			if hm != "" && strings.Contains(probeLower, hm) {
				return true
			}
		}
	}

	title := waveCommonExtractTitleBounded(rawHTML)
	if waveCommonIsNegativeTitle(title, titleOpts) {
		return true
	}
	if opts != nil && opts.CheckH1Negative {
		if h1 := waveCommonExtractH1Bounded(probe); h1 != "" && waveCommonIsNegativeTitle(h1, titleOpts) {
			return true
		}
	}
	if opts != nil && opts.CheckOGURL404 {
		if canon := strings.ToLower(waveCommonExtractMetaBounded(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
			return true
		}
	}

	// Compute real/rich body markers across probe + tail when needed.
	maxFullLower := 262144
	if opts != nil {
		if opts.FullScanRichBodyMaxB < 0 {
			maxFullLower = len(rawHTML)
		} else if opts.FullScanRichBodyMaxB > 0 {
			maxFullLower = opts.FullScanRichBodyMaxB
		}
	}
	rawLower := probeLower
	if len(rawHTML) > len(probeLower) && len(rawHTML) <= maxFullLower {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	hasJSONLD := hasJSONLDScriptToken(rawHTML)
	hasRealBody := hasJSONLD ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		strings.Contains(rawLower, "__nuxt")
	if !hasRealBody && opts != nil {
		for _, rm := range opts.ExtraRichBodyMarkers {
			if rm != "" && strings.Contains(rawLower, rm) {
				hasRealBody = true
				break
			}
		}
	}
	if !hasRealBody && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRealBody = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<article") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(tail, "__next_data__") >= 0
		if !hasRealBody && opts != nil {
			for _, rm := range opts.ExtraRichBodyMarkers {
				if rm != "" && indexFoldASCIIExtract(tail, rm) >= 0 {
					hasRealBody = true
					break
				}
			}
		}
	}

	if gateChallenge {
		maxChalBytes := 16384
		if opts != nil && opts.GateTurnstileBodyMaxB > 0 {
			maxChalBytes = opts.GateTurnstileBodyMaxB
		}
		if (strings.Contains(probeLower, "challenge-platform") ||
			strings.Contains(probeLower, "cf-turnstile") ||
			strings.Contains(probeLower, "challenges.cloudflare.com")) &&
			len(rawHTML) < maxChalBytes && !hasRealBody {
			return true
		}
	}

	if opts != nil {
		if opts.ConditionalMaintMaxB > 0 && len(rawHTML) < opts.ConditionalMaintMaxB && !hasJSONLD && !strings.Contains(probeLower, "data-page=") {
			for _, mm := range []string{"scheduled maintenance", "down for maintenance", "under maintenance", "system maintenance", "temporarily unavailable", "service unavailable", "503 service unavailable"} {
				if strings.Contains(probeLower, mm) {
					return true
				}
			}
		}
		if opts.CheckLoginTitleMaxBytes > 0 && title != "" && len(rawHTML) < opts.CheckLoginTitleMaxBytes && !hasJSONLD {
			if waveCommonRxLoginTitle.MatchString(strings.TrimSpace(title)) {
				return true
			}
		}
		if opts.CheckPasswordWall {
			sizeOK := !opts.PasswordRequireSmall || (len(rawHTML) < 32768 && !hasJSONLD && !strings.Contains(probeLower, "data-page="))
			if sizeOK && (strings.Contains(rawLower, `name="samlrequest"`) ||
				strings.Contains(rawLower, `name="samlresponse"`) ||
				strings.Contains(rawLower, `type="password"`) ||
				strings.Contains(rawLower, `type='password'`)) {
				exempt := false
				for _, ex := range opts.PasswordExemptMarkers {
					if ex != "" && strings.Contains(rawLower, ex) {
						exempt = true
						break
					}
				}
				if !exempt {
					return true
				}
			}
		}
	}

	// Empty SPA / CSR root shell check.
	spaMax := 4096
	if opts != nil {
		spaMax = opts.SPAShellMaxBytes
	}
	if spaMax >= 0 && (spaMax == 0 || len(rawHTML) < spaMax) && !hasRealBody {
		isSPA := strings.Contains(rawLower, `<div id="root"></div>`) ||
			strings.Contains(rawLower, `<div id='root'></div>`) ||
			strings.Contains(rawLower, `<div id="app"></div>`) ||
			strings.Contains(rawLower, `<div id='app'></div>`) ||
			strings.Contains(rawLower, `<div id="__next"></div>`) ||
			strings.Contains(rawLower, `<div id="__nuxt"></div>`) ||
			strings.Contains(rawLower, `<app-root></app-root>`)
		if !isSPA && len(rawHTML) > 65536 && len(rawHTML) <= 262144 {
			isSPA = indexFoldASCIIExtract(rawHTML[65400:], `<app-root></app-root>`) >= 0
		}
		if !isSPA && opts != nil {
			if opts.CheckAppRootPrefix && (strings.Contains(rawLower, "<app-root ") || strings.Contains(rawLower, "<app-root>")) {
				isSPA = true
			}
			if !isSPA && opts.UseRootDivRegex && wave3HasEmptyRootDivShell(rawHTML, probeLower, opts.IncludeMainContentDiv) {
				isSPA = true
			}
			if !isSPA {
				for _, sm := range opts.ExtraSPAShellMarkers {
					if sm != "" && strings.Contains(rawLower, sm) {
						isSPA = true
						break
					}
				}
			}
		}
		if isSPA {
			return true
		}
	}

	if opts != nil && opts.CustomCheck != nil {
		if opts.CustomCheck(mode, rawHTML, probeLower, baseURL, title, hasRealBody) {
			return true
		}
	}
	return false
}

// ── Shared JSON Error-Envelope Guard ─────────────────────────────────────────────

type waveJSONErrorOpts struct {
	AllowNilMap              bool // wave3_jobs_public returns false on nil map
	CaseInsensitiveKeys      bool // wave3_jobs_public case-insensitive key lookup
	IgnoreErrorsWhenDataPres bool // wave3_social_creator: ignore error/errors when data or items is non-nil
	AllowNumericSuccessZero  bool // wave3_media_lyrics: success == 0 or status == false/"false"
	CheckStatusCodeSmallSet  bool // wave3_media_lyrics: TMDB status_code in {6,7,34}
	CheckGRPCErrorCodes      bool // wave2d_dev: integer code in {3,5,7,16} with non-empty message
	CheckDevCode100          bool // wave3_dev_infra: code >= 100 when error != nil
	CheckFCCErrorsSubErr     bool // wave3_regulators: Errors map only fails if Errors["Err"] is non-empty
	CheckMetaResponseCode    bool // wave2b_search_reviews_locators: meta.responseCode >= 400
	CheckDataStatus          bool // wave2d_dev / wave2d_media_video: data.status >= 400
	CheckTypeError           bool // type == "error"
	CheckStatusFailWords     bool // status in {"error","err","fail","failed","not_found","permission_denied","unauthenticated","notauthenticated","unauthorized","not_authorized","invalid_argument","forbidden"}
	CheckTitleNeg            bool // wave2d_local: title matches negative title
	CheckUnboundedDetail     bool // wave2c_ip_archives: any non-empty detail string
	CheckMessageMaxKeys      int  // if > 0 (or -1 for unbounded), inspect message/detail for error substrings when len(obj) <= maxKeys
	ExtraErrorKeys           []string
	ExtraPresenceErrorKeys   []string // e.g. "quandl_error", "Error Message", "messageNumber"
	ExtraMessageSubstrings   []string
	CustomCheck              func(obj map[string]any) bool
}

func waveCommonIsJSONError(obj map[string]any, opts *waveJSONErrorOpts) bool {
	if obj == nil {
		return !(opts != nil && opts.AllowNilMap)
	}
	if len(obj) == 0 && opts != nil && len(opts.ExtraPresenceErrorKeys) > 0 && opts.ExtraPresenceErrorKeys[0] == "quandl_error" {
		return true
	}
	getField := func(k string) (any, bool) {
		if v, ok := obj[k]; ok {
			return v, true
		}
		if opts != nil && opts.CaseInsensitiveKeys {
			if v := caseInsensitiveFieldM4(obj, k); v != nil {
				return v, true
			}
		}
		return nil, false
	}

	if opts != nil {
		for _, pk := range opts.ExtraPresenceErrorKeys {
			if _, ok := obj[pk]; ok {
				return true
			}
		}
	}

	if succVal, ok := getField("success"); ok {
		if succ, okB := succVal.(bool); okB && !succ {
			return true
		}
		if opts != nil && opts.AllowNumericSuccessZero {
			if f, okF := jsonValueToFloat(succVal); okF && f == 0 {
				return true
			}
		}
	}

	if opts != nil && opts.AllowNumericSuccessZero {
		if stVal, ok := getField("status"); ok {
			if sb, okB := stVal.(bool); okB && !sb {
				return true
			}
			if ss, okS := stVal.(string); okS && strings.EqualFold(strings.TrimSpace(ss), "false") {
				return true
			}
		}
	}

	skipErrKeys := false
	if opts != nil && opts.IgnoreErrorsWhenDataPres {
		if (obj["data"] != nil) || (obj["items"] != nil) {
			skipErrKeys = true
		}
	}

	errKeys := []string{"error", "errors", "errorMessages", "error_message", "errorMessage", "errorCode", "error-code", "error_description", "developer-message", "fault", "exception"}
	if opts != nil && len(opts.ExtraErrorKeys) > 0 {
		errKeys = append(errKeys, opts.ExtraErrorKeys...)
	}
	for _, k := range errKeys {
		if skipErrKeys && (k == "error" || k == "errors") {
			continue
		}
		v, exists := getField(k)
		if !exists || v == nil {
			continue
		}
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
				if k == "Errors" && opts != nil && opts.CheckFCCErrorsSubErr {
					if errVal, okE := tv["Err"]; okE && errVal != nil {
						if s, okS := errVal.(string); !okS || strings.TrimSpace(s) != "" {
							return true
						}
					}
					continue
				}
				return true
			}
		case bool:
			if tv {
				return true
			}
		default:
			if k == "errorCode" || k == "error-code" {
				if f, okF := jsonValueToFloat(tv); okF && f != 0 {
					return true
				}
			}
		}
	}

	for _, sk := range []string{"error_code", "statusCode", "status_code", "HTTP_status_code", "status-code", "status", "code"} {
		v, ok := getField(sk)
		if !ok || v == nil {
			continue
		}
		f, okF := jsonValueToFloat(v)
		if !okF {
			continue
		}
		if f >= 400 {
			return true
		}
		if sk == "status_code" && opts != nil && opts.CheckStatusCodeSmallSet && (int(f) == 6 || int(f) == 7 || int(f) == 34) {
			return true
		}
		if sk == "code" && opts != nil && opts.CheckGRPCErrorCodes && (int(f) == 3 || int(f) == 5 || int(f) == 7 || int(f) == 16) {
			if strings.TrimSpace(jsonScalarToString(obj["message"])) != "" {
				return true
			}
		}
		if sk != "code" && sk != "status" && opts != nil && opts.CheckDevCode100 && f >= 100 {
			return true
		}
	}

	if codeStr := strings.TrimSpace(jsonScalarToString(obj["code"])); strings.HasPrefix(codeStr, "rest_") {
		return true
	}

	if opts != nil {
		if opts.CheckTypeError && strings.EqualFold(strings.TrimSpace(jsonScalarToString(obj["type"])), "error") {
			return true
		}
		if opts.CheckStatusFailWords {
			st := strings.ToLower(strings.TrimSpace(jsonScalarToString(obj["status"])))
			switch st {
			case "error", "err", "fail", "failed", "not_found", "permission_denied",
				"unauthenticated", "notauthenticated", "unauthorized", "not_authorized",
				"invalid_argument", "forbidden":
				return true
			}
			cd := strings.ToLower(strings.TrimSpace(jsonScalarToString(obj["code"])))
			if cd == "not_found" || cd == "unauthorized" {
				return true
			}
		}
		if opts.CheckMetaResponseCode {
			if meta, okM := obj["meta"].(map[string]any); okM {
				if rc, okRC := jsonValueToFloat(meta["responseCode"]); okRC && rc >= 400 {
					return true
				}
			}
		}
		if opts.CheckDataStatus {
			if dm, okD := obj["data"].(map[string]any); okD {
				if ds, okDS := jsonValueToFloat(dm["status"]); okDS && ds >= 400 {
					return true
				}
			}
		}
		if opts.CheckTitleNeg {
			if t := strings.TrimSpace(jsonScalarToString(obj["title"])); t != "" && waveCommonIsNegativeTitle(t, nil) {
				return true
			}
		}
		if opts.CheckUnboundedDetail {
			if d := strings.TrimSpace(jsonScalarToString(obj["detail"])); d != "" {
				return true
			}
		}
		if opts.CaseInsensitiveKeys {
			if detVal, ok := getField("detail"); ok {
				det := strings.ToLower(strings.TrimSpace(jsonScalarToString(detVal)))
				if det == "not found." || det == "not found" {
					return true
				}
			}
		}
		if opts.CheckMessageMaxKeys != 0 {
			sizeOK := opts.CheckMessageMaxKeys < 0 || len(obj) <= opts.CheckMessageMaxKeys
			if sizeOK {
				for _, mk := range []string{"message", "detail", "Message"} {
					msg := strings.TrimSpace(jsonScalarToString(obj[mk]))
					if msg == "" {
						continue
					}
					if mk == "detail" && len(obj) <= 3 && opts.CheckMessageMaxKeys == -2 {
						return true
					}
					lm := strings.ToLower(msg)
					for _, sub := range []string{
						"not found", "unauthorized", "invalid", "forbidden",
						"missing authentication", "api key", "api_key_missing",
						"invalid_token", "access token", "rate limit",
						"does not exist", "no http resource", "notauthenticated",
						"login required", "authentication", "missing",
					} {
						if strings.Contains(lm, sub) {
							return true
						}
					}
					for _, extra := range opts.ExtraMessageSubstrings {
						if extra != "" && strings.Contains(lm, extra) {
							return true
						}
					}
				}
			}
		}
		if opts.CustomCheck != nil && opts.CustomCheck(obj) {
			return true
		}
	}
	return false
}

// ── Shared HTML <title>, <meta>, <h1>, __NEXT_DATA__, JSON-LD, Links & Tables ───

func waveCommonExtractTitleBounded(rawHTML string) string {
	if rawHTML == "" {
		return ""
	}
	scanSlice := func(src string) string {
		if indexFoldASCIIExtract(src, "<title") < 0 {
			return ""
		}
		if strings.Contains(src, "<!--") {
			src = stripHtmlCommentsLinearGo(src, false)
		}
		tIdx := indexFoldASCIIExtract(src, "<title")
		if tIdx < 0 {
			return ""
		}
		if svgIdx := indexFoldASCIIExtract(src, "<svg"); svgIdx >= 0 && svgIdx < tIdx {
			src = stripHTMLDropTagsDeclHTML(src, map[string]bool{"svg": true})
		}
		open, ok := findOpenTagLinearDeclHTML(src, "title", nil, 0)
		if !ok {
			return ""
		}
		cStart, _, cOk := findCloseTagLinearDeclHTML(src, "title", open.openEnd)
		if !cOk || cStart < open.openEnd || cStart-open.openEnd > 2048 {
			return ""
		}
		return waveCommonCleanText(src[open.openEnd:cStart])
	}
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if t := scanSlice(head); t != "" {
		return t
	}
	if len(rawHTML) > 65536 {
		if idx := indexFoldASCIIExtract(rawHTML[65536:], "<title"); idx >= 0 {
			abs := 65536 + idx
			end := abs + 2048
			if end > len(rawHTML) {
				end = len(rawHTML)
			}
			return scanSlice(rawHTML[abs:end])
		}
	}
	return ""
}

func waveCommonExtractMetaBounded(rawHTML, targetKey string) string {
	if val := extractMetaContentDeclHTML(rawHTML, targetKey); val != "" {
		return waveCommonCleanText(val)
	}
	if len(rawHTML) <= 120_000 {
		return ""
	}
	searchFrom := 119_000
	lowerKey := strings.ToLower(strings.TrimSpace(targetKey))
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
		if val := extractMetaContentDeclHTML(rawHTML[start:end], targetKey); val != "" {
			return waveCommonCleanText(val)
		}
		searchFrom = abs + len(lowerKey)
	}
	return ""
}

func waveCommonExtractMetaDesc(rawHTML string) string {
	if og := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:description"), 600); og != "" {
		return og
	}
	return SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "description"), 600)
}

func waveCommonExtractDocMetaTriple(doc *HTMLDoc) (title, desc, siteName string) {
	if doc == nil {
		return "", "", ""
	}
	for _, m := range doc.Select("meta", 64) {
		name := strings.ToLower(strings.TrimSpace(m.AttrOrEmpty("name")))
		prop := strings.ToLower(strings.TrimSpace(m.AttrOrEmpty("property")))
		content := strings.TrimSpace(SanitizeSchemaPlainField(m.AttrOrEmpty("content"), 400))
		if content == "" {
			continue
		}
		switch {
		case prop == "og:title" && title == "":
			title = content
		case name == "title" && title == "":
			title = content
		case prop == "og:description" && desc == "":
			desc = content
		case name == "description" && desc == "":
			desc = content
		case prop == "og:site_name" && siteName == "":
			siteName = content
		}
	}
	return title, desc, siteName
}

func waveCommonExtractH1(rawHTML string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "h1", nil, 0)
	if !ok {
		return ""
	}
	return waveCommonCleanText(inner)
}

func waveCommonExtractH1Bounded(probe string) string {
	if indexFoldASCIIExtract(probe, "<h1") < 0 {
		return ""
	}
	return waveCommonExtractH1(probe)
}

func waveCommonExtractDocTitle(doc *HTMLDoc, rawHTML string, titleOpts *waveNegativeTitleOpts, checkNeg, fallbackH2 bool) string {
	okTitle := func(s string) bool {
		if s == "" || waveCommonIsGenericTitle(s, titleOpts) {
			return false
		}
		if checkNeg && waveCommonIsNegativeTitle(s, titleOpts) {
			return false
		}
		return true
	}
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240); okTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(waveCommonExtractMetaBounded(rawHTML, "og:title"), 240); okTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(waveCommonExtractTitleBounded(rawHTML), 240); okTitle(t) {
		return t
	}
	if fallbackH2 && doc != nil {
		if h2 := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h2")), 240); okTitle(h2) {
			return h2
		}
	}
	return ""
}

func waveCommonExtractNextDataJSON(rawHTML string) string {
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

func waveCommonExtractNextDataObj(rawHTML string) map[string]any {
	raw := waveCommonExtractNextDataJSON(rawHTML)
	if raw == "" || len(raw) > 2*1024*1024 || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func waveCommonIsJSONLDScriptAttr(attrStr string) bool {
	if attrStr == "" {
		return false
	}
	if IsJSONLDScriptAttr(attrStr) {
		return true
	}
	if strings.IndexByte(attrStr, '&') < 0 {
		return false
	}
	decoded := stdhtml.UnescapeString(attrStr)
	return decoded != attrStr && IsJSONLDScriptAttr(decoded)
}

func waveCommonExtractJSONLDObjects(rawHTML string, maxEntities int, rawFilter func(string) bool, expandItemList bool) []map[string]any {
	if rawHTML == "" {
		return nil
	}
	if indexFoldASCIIExtract(rawHTML, "ld+json") < 0 &&
		indexFoldASCIIExtract(rawHTML, "ld&#x2b;json") < 0 &&
		indexFoldASCIIExtract(rawHTML, "ld&#43;json") < 0 {
		return nil
	}
	capCount := maxEntities
	if capCount <= 0 || capCount > 100 {
		capCount = 60
	}
	src := rawHTML
	if len(src) > 2*1024*1024 {
		src = src[:2*1024*1024]
	}
	var results []map[string]any
	var pushItem func(item any, depth int)
	pushItem = func(item any, depth int) {
		if item == nil || depth > 16 || len(results) >= capCount {
			return
		}
		switch tv := item.(type) {
		case []any:
			for _, el := range tv {
				if len(results) >= capCount {
					break
				}
				pushItem(el, depth+1)
			}
		case map[string]any:
			results = append(results, tv)
			if graph, isArr := tv["@graph"].([]any); isArr {
				for _, g := range graph {
					if len(results) >= capCount {
						break
					}
					pushItem(g, depth+1)
				}
			}
			if expandItemList {
				if items, isArr := tv["itemListElement"].([]any); isArr {
					for _, el := range items {
						if len(results) >= capCount {
							break
						}
						if elMap, ok := el.(map[string]any); ok {
							if inner, hasInner := elMap["item"]; hasInner {
								pushItem(inner, depth+1)
								continue
							}
						}
						pushItem(el, depth+1)
					}
				}
			}
		}
	}

	pos := 0
	for pos < len(src) && len(results) < capCount {
		open, ok := findOpenTagLinearDeclHTML(src, "script", waveCommonIsJSONLDScriptAttr, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(src, "script", open.openEnd)
		if !okClose {
			break
		}
		raw := strings.TrimSpace(src[open.openEnd:closeStart])
		pos = closeEnd
		if raw == "" || len(raw) > 2*1024*1024 {
			continue
		}
		if rawFilter != nil && !rawFilter(raw) {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(raw))
		if !okP && strings.IndexByte(raw, '&') >= 0 {
			parsed, okP = decodeJSONWithNumbers([]byte(stdhtml.UnescapeString(raw)))
		}
		if okP {
			pushItem(parsed, 0)
		}
	}
	return results
}

func waveCommonHasJSONLDType(obj map[string]any, wanted ...string) bool {
	for _, w := range wanted {
		if jsonLDHasType(obj, w) {
			return true
		}
	}
	return false
}

// waveCommonExtractAnchors scans `<a href="...">inner</a>` linearly without regex backtracking.
func waveCommonExtractAnchors(frag string, limit int) [][2]string {
	if frag == "" || limit <= 0 || indexFoldASCIIExtract(frag, "<a") < 0 {
		return nil
	}
	var out [][2]string
	pos := 0
	for pos < len(frag) && len(out) < limit {
		open, ok := findOpenTagLinearDeclHTML(frag, "a", nil, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		cStart, cEnd, okC := findCloseTagLinearDeclHTML(frag, "a", open.openEnd)
		if !okC {
			pos = open.openEnd
			continue
		}
		pos = cEnd
		href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href")
		if !okH {
			continue
		}
		href = strings.TrimSpace(href)
		if href == "" || href[0] == '#' {
			continue
		}
		out = append(out, [2]string{href, frag[open.openEnd:cStart]})
	}
	return out
}

// waveCommonExtractTableRows scans `<tr>` and `<td|th>` cells linearly without regex backtracking.
func waveCommonExtractTableRows(frag string, maxRows, maxCells int) [][]string {
	if frag == "" || maxRows <= 0 || indexFoldASCIIExtract(frag, "<tr") < 0 {
		return nil
	}
	var rows [][]string
	pos := 0
	for pos < len(frag) && len(rows) < maxRows {
		openTR, ok := findOpenTagLinearDeclHTML(frag, "tr", nil, pos)
		if !ok {
			break
		}
		if openTR.selfClosing {
			pos = openTR.openEnd
			continue
		}
		cStart, cEnd, okC := findCloseTagLinearDeclHTML(frag, "tr", openTR.openEnd)
		if !okC {
			break
		}
		pos = cEnd
		rowFrag := frag[openTR.openEnd:cStart]
		var cells []string
		cPos := 0
		var noDbl, noSgl bool
		for cPos < len(rowFrag) && len(cells) < maxCells {
			tag, okT := scanNextHTMLTagQuoteAwareGo(rowFrag, cPos, &noDbl, &noSgl)
			if !okT {
				break
			}
			cPos = tag.end
			if tag.isClosing || tag.selfClosing || (tag.tagLower != "td" && tag.tagLower != "th") {
				continue
			}
			cellClose, cellEnd, okCell := findCloseTagLinearDeclHTML(rowFrag, tag.tagLower, tag.end)
			if !okCell {
				break
			}
			cells = append(cells, rowFrag[tag.end:cellClose])
			cPos = cellEnd
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
		}
	}
	return rows
}

// ── Shared JSON Casts, Safe URL Resolvers, GFM Table, and Doc Finalizer ──────────

func waveCommonAsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func waveCommonAsSlice(v any) []any {
	if v == nil {
		return nil
	}
	if s, ok := v.([]any); ok {
		return s
	}
	return []any{v}
}

func waveCommonHostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func waveCommonSafeHTTPSURL(raw, baseURL string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "https://") {
		if isSafePublicHTTPSFeedURL(s) {
			return s
		}
		return ""
	}
	if strings.HasPrefix(s, "/") && baseURL != "" {
		if bu, err := url.Parse(baseURL); err == nil && bu.Scheme == "https" && bu.Host != "" {
			if rel, rErr := url.Parse(s); rErr == nil {
				resolved := bu.ResolveReference(rel).String()
				if isSafePublicHTTPSFeedURL(resolved) {
					return resolved
				}
			}
		}
	}
	return ""
}

func waveCommonResolveHTTPURL(rawRef, baseURL string, allowProtoRel bool) string {
	ref := strings.TrimSpace(stdhtml.UnescapeString(rawRef))
	lowRef := strings.ToLower(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(lowRef, "javascript:") || strings.HasPrefix(lowRef, "mailto:") {
		return ""
	}
	if allowProtoRel && strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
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

func waveCommonEscapeCell(s string, maxRunes int) string {
	if maxRunes > 0 {
		s = SanitizeSchemaPlainField(s, maxRunes)
	} else {
		s = escapeDeclMarkdownBrackets(s)
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func waveCommonBuildGFMTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteByte('|')
	for _, h := range headers {
		sb.WriteByte(' ')
		sb.WriteString(waveCommonEscapeCell(h, 0))
		sb.WriteString(" |")
	}
	sb.WriteByte('\n')
	sb.WriteByte('|')
	for range headers {
		sb.WriteString(" --- |")
	}
	sb.WriteByte('\n')
	for _, row := range rows {
		sb.WriteByte('|')
		for i := range headers {
			val := ""
			if i < len(row) {
				val = waveCommonEscapeCell(row[i], 0)
			}
			sb.WriteByte(' ')
			sb.WriteString(val)
			sb.WriteString(" |")
		}
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}

type waveFinalizeOpts struct {
	MaxRecords                int
	MaxBodyChars              int
	MaxLinks                  int
	SanitizeScrapedMD         bool // use SanitizeScrapedMeta + SanitizeScrapedMarkdown + SanitizeSchemaHTTPSURL link dedupe
	SanitizeScrapedBeforeDecl bool // wave2d_sports_misc: run SanitizeScrapedMarkdown before sanitizeDeclarativeFormattedDocGo
	EscapeRawHTML             bool // run escapeDangerousRawHTMLOutsideFencesDeclGo before SanitizeScrapedMarkdown
	PublishedMeta             bool // sanitize PublishedTime with SanitizeScrapedMeta instead of SanitizeSchemaPlainField(..., 64)
	PlainFieldsOnly           bool // wave3_gtin_identity: SanitizeSchemaPlainField on meta fields + cap Records/Links
	SetReturnedTotal          bool // wave3_gov / wave3_regulators: set Returned & Total when len(Records) > 0
	SocialStyle               bool // wave3_social_creator: set Truncated without NextCursor & set Returned when > 0
	KeepOnEmptyMD             bool // return doc even if sanitizeDeclarativeFormattedDocGo reports empty Markdown
}

func waveCommonFinalizeDoc(doc *DeclarativeFormattedDoc, opts waveFinalizeOpts) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	intPtr := func(v int) *int { return &v }
	boolPtr := func(v bool) *bool { return &v }

	if opts.PlainFieldsOnly {
		doc.Title = SanitizeSchemaPlainField(doc.Title, 240)
		doc.Description = SanitizeSchemaPlainField(doc.Description, 600)
		doc.Author = SanitizeSchemaPlainField(doc.Author, 160)
		doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
		if opts.MaxRecords > 0 && len(doc.Records) > opts.MaxRecords {
			doc.Records = doc.Records[:opts.MaxRecords]
		}
		if opts.MaxLinks > 0 && len(doc.Links) > opts.MaxLinks {
			doc.Links = doc.Links[:opts.MaxLinks]
		}
		return doc
	}

	if opts.SanitizeScrapedMD {
		doc.Title = SanitizeScrapedMeta(doc.Title)
		doc.Description = SanitizeScrapedMeta(doc.Description)
		doc.Author = SanitizeScrapedMeta(doc.Author)
		if opts.PublishedMeta {
			doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
		} else {
			doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
		}
		md := doc.Markdown
		if opts.EscapeRawHTML {
			md = escapeDangerousRawHTMLOutsideFencesDeclGo(md)
		}
		doc.Markdown = SanitizeScrapedMarkdown(md)
		if len(doc.Links) > 0 {
			cleanLinks := make([]string, 0, len(doc.Links))
			seen := make(map[string]bool, len(doc.Links))
			for _, lk := range doc.Links {
				if u := SanitizeSchemaHTTPSURL(lk, ""); u != "" && !seen[u] {
					seen[u] = true
					cleanLinks = append(cleanLinks, u)
				}
			}
			if len(cleanLinks) > 0 {
				doc.Links = cleanLinks
			} else {
				doc.Links = nil
			}
		}
		if opts.MaxRecords > 0 && len(doc.Records) > opts.MaxRecords {
			if opts.SetReturnedTotal || doc.Total != nil || !opts.PublishedMeta {
				total := len(doc.Records)
				if doc.Total != nil && *doc.Total > total {
					total = *doc.Total
				}
				doc.Records = doc.Records[:opts.MaxRecords]
				if !opts.PublishedMeta {
					doc.Total = intPtr(total)
					doc.Returned = intPtr(len(doc.Records))
					doc.Truncated = boolPtr(true)
					if doc.NextCursor == "" {
						doc.NextCursor = strconv.Itoa(len(doc.Records))
					}
				}
			} else {
				doc.Records = doc.Records[:opts.MaxRecords]
			}
		} else if opts.SetReturnedTotal && len(doc.Records) > 0 {
			if doc.Returned == nil {
				doc.Returned = intPtr(len(doc.Records))
			}
			if doc.Total == nil {
				doc.Total = intPtr(len(doc.Records))
			}
		}
		return doc
	}

	if opts.SocialStyle {
		if opts.MaxRecords > 0 && len(doc.Records) > opts.MaxRecords {
			doc.Records = doc.Records[:opts.MaxRecords]
			doc.Truncated = boolPtr(true)
		}
		if len(doc.Records) > 0 && doc.Returned == nil {
			doc.Returned = intPtr(len(doc.Records))
		}
		if san, ok := sanitizeDeclarativeFormattedDocGo(doc); ok {
			return san
		}
		return nil
	}

	if opts.SanitizeScrapedBeforeDecl {
		doc.Title = SanitizeScrapedMeta(doc.Title)
		doc.Description = SanitizeScrapedMeta(doc.Description)
		doc.Author = SanitizeScrapedMeta(doc.Author)
		doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
		doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	}
	if opts.MaxRecords > 0 && len(doc.Records) > opts.MaxRecords {
		if doc.Total == nil {
			doc.Total = intPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:opts.MaxRecords]
		doc.Returned = intPtr(len(doc.Records))
		doc.Truncated = boolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if opts.MaxBodyChars > 0 && len(doc.Markdown) > opts.MaxBodyChars {
		doc.Markdown = truncateUTF8SafeFullDocGo(doc.Markdown, opts.MaxBodyChars)
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	if opts.KeepOnEmptyMD {
		return doc
	}
	return nil
}

func waveCommonExtractTableBlock(doc *HTMLDoc, selector string, maxRows int, emptyDash bool) (string, [][]string) {
	if doc == nil {
		return "", nil
	}
	if selector == "" {
		selector = "table"
	}
	rows := doc.TableRows(selector)
	if len(rows) < 2 || len(rows[0]) == 0 {
		return "", nil
	}
	cols := len(rows[0])
	if cols > 6 {
		cols = 6
	}
	cleanHdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		cleanHdr[i] = SanitizeSchemaPlainField(rows[0][i], 80)
		if cleanHdr[i] == "" {
			cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < maxRows; rIdx++ {
		r := rows[rIdx]
		if len(r) == 0 {
			continue
		}
		dr := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				dr[c] = SanitizeSchemaPlainField(r[c], 140)
			}
			if dr[c] != "" {
				nonEmpty = true
			} else if emptyDash {
				dr[c] = "-"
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

func waveCommonExtractGenericPortalHTML(rawHTML, baseURL, extractorID, source string, maxHTMLBytes, maxTableRows int, titleOpts *waveNegativeTitleOpts) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, maxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, titleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	var paras []string
	seen := make(map[string]bool)
	for _, p := range doc.Select("main p, article p, p", 24) {
		txt := SanitizeSchemaPlainField(p.Text(), 900)
		if len(txt) < 20 || seen[txt] {
			continue
		}
		seen[txt] = true
		paras = append(paras, txt)
		if len(paras) >= 10 {
			break
		}
	}
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", maxTableRows, false)
	if desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	one := 1
	trunc := false
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": source,
			"title":  title,
			"url":    baseURL,
		}},
		Total:     &one,
		Returned:  &one,
		Truncated: &trunc,
	}
}

func waveCommonFormatJSONBytesMode(
	raw []byte,
	maxBytes int,
	allowArray bool,
	origURL string,
	fn func(any, string) (*DeclarativeFormattedDoc, bool),
	finOpts waveFinalizeOpts,
) (*DeclarativeFormattedDoc, bool) {
	if len(raw) == 0 || len(raw) > maxBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && (!allowArray || trimmed[0] != '[')) {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	doc, handled := fn(parsed, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, finOpts), true
}

func waveCommonFormatTextMode(
	rawBody string,
	maxBytes int,
	params map[string]string,
	origURL string,
	fn func(string, map[string]string, string) (*DeclarativeFormattedDoc, bool),
	finOpts waveFinalizeOpts,
) (*DeclarativeFormattedDoc, bool) {
	if len(rawBody) == 0 || len(rawBody) > maxBytes {
		return nil, false
	}
	doc, handled := fn(rawBody, params, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, finOpts), true
}
