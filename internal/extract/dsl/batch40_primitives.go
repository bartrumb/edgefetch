package dsl

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Batch 40 HTML guard, title-hygiene scalar steps, and `selectAll.excludeCss` bounds.
const (
	MaxTitleStepValues      = 32
	MaxTitleStepValueBytes  = 128
	DefaultCompositeMaxChar = 256

	TitleStepErrValues   = "values allows at most 32 non-empty entries of <= 128 bytes"
	TitleStepErrMaxChars = "maxChars must be 0..32000"
	TitleStepErrNoMax    = "maxChars is not valid on rejectNegativeTitle"
	TitleStepErrVarOp    = "valuesVar applies only to rejectNegativeTitle and cleanCompositeTitle"
	TitleStepErrVarName  = "valuesVar must be a 1..64-char ASCII identifier"
)

var standardWAFProbeNeedles = []string{
	"cf-browser-verification",
	"cf_chl_opt",
	"attention required! | cloudflare",
	"errors.edgesuite.net",
	"<title>access denied</title>",
	"<title>403 forbidden</title>",
	"you don't have permission to access",
	"challenge-platform",
	"cf-turnstile",
	"just a moment...",
	"_incapsula_resource",
	"incapsula incident id",
	"request unsuccessful. incapsula",
	"site under maintenance",
	"scheduled maintenance",
	"temporarily unavailable",
	"server error in '/' application",
}

// wafProbeContentPageBytes is the lowercased-probe size from which a body is a content page rather than a bot wall or a
// maintenance notice, both of which are a few KiB.
const wafProbeContentPageBytes = 16384

// wafNeedleIsIncidental reports whether a matched needle proves nothing on a content page: a banner can say that some
// feature is "temporarily unavailable" or announce scheduled maintenance, and Imperva embeds its script in every page it
// serves. Maintenance wording still rejects a page of any size when it is in the <title>.
func wafNeedleIsIncidental(lowProbe64K, needle string) bool {
	if len(lowProbe64K) < wafProbeContentPageBytes {
		return false
	}
	switch needle {
	case "_incapsula_resource":
		return true
	case "site under maintenance", "scheduled maintenance", "temporarily unavailable":
		open := strings.Index(lowProbe64K, "<title")
		if open < 0 {
			return true
		}
		title := lowProbe64K[open:]
		if end := strings.Index(title, "</title"); end >= 0 {
			title = title[:end]
		}
		return !strings.Contains(title, needle)
	}
	return false
}

// ProbeHasRichBody reports whether an already-lowercased 64 KiB body prefix carries a rich-content marker
// (JSON-LD, <h1>, <article>, <table>, Next.js or Nuxt hydration state), matching `waveCommonHasNegativeShell`'s
// hasRealBody. guard.gateChallengePlatform and guard.rejectShellProbe use it to tell a content page from an empty shell.
func ProbeHasRichBody(lowProbe64K string) bool {
	return strings.Contains(lowProbe64K, "application/ld+json") ||
		strings.Contains(lowProbe64K, "<h1") ||
		strings.Contains(lowProbe64K, "<article") ||
		strings.Contains(lowProbe64K, "<table") ||
		strings.Contains(lowProbe64K, "__next_data__") ||
		strings.Contains(lowProbe64K, "__nuxt")
}

// CheckRejectShellProbe evaluates guard.rejectShellProbe: true (reject) when any needle appears in the lowercased
// 64 KiB probe and the probe has no rich-body marker.
func CheckRejectShellProbe(lowProbe64K string, needles []string) bool {
	if len(needles) == 0 || ProbeHasRichBody(lowProbe64K) {
		return false
	}
	for _, nd := range needles {
		if nd != "" && strings.Contains(lowProbe64K, asciiLowerString(nd)) {
			return true
		}
	}
	return false
}

// CheckWAFProbe evaluates `guard.rejectWafProbe` against an already-lowercased 64 KiB body prefix.
// Embedded `cf-turnstile` form widgets on >= 32 KiB content pages (e.g. report/feedback modals) are exempted
// unless another challenge marker is present, matching Wave 2D's `GateTurnstileBodyMaxB = 32768`.
func CheckWAFProbe(lowProbe64K string) bool {
	return CheckWAFProbeOpts(lowProbe64K, false)
}

// CheckWAFProbeOpts evaluates `guard.rejectWafProbe`, additionally exempting passive `challenge-platform` / `cf-turnstile`
// script embeds on >= 16 KiB pages or pages with rich content markers when `gateChallengePlatform` is true
// (`waveCommonHasNegativeShell` `GateChallengePlatform`).
func CheckWAFProbeOpts(lowProbe64K string, gateChallengePlatform bool) bool {
	if lowProbe64K == "" {
		return false
	}
	hasRealBody := false
	if gateChallengePlatform {
		hasRealBody = ProbeHasRichBody(lowProbe64K)
	}
	for _, nd := range standardWAFProbeNeedles {
		if nd == "cf-turnstile" && (len(lowProbe64K) >= 32768 || (gateChallengePlatform && (len(lowProbe64K) >= 16384 || hasRealBody))) {
			continue
		}
		if gateChallengePlatform && nd == "challenge-platform" && (len(lowProbe64K) >= 16384 || hasRealBody) {
			continue
		}
		if strings.Contains(lowProbe64K, nd) && !wafNeedleIsIncidental(lowProbe64K, nd) {
			return true
		}
	}
	if gateChallengePlatform && strings.Contains(lowProbe64K, "challenges.cloudflare.com") && len(lowProbe64K) < 16384 && !hasRealBody {
		return true
	}
	return false
}

var (
	reNegTitleNotFound = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|403\s+error|error\s+403|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|404\s+error\s+page|we\s+couldn'?t\s+find\s+that(?:\s+page)?|we'?re\s+unable\s+to\s+find\s+the\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked|unsuccessful)|could\s+not\s+be\s+satisfied|unauthorized)(?:\b|$)`)
	})
	reNegTitleChallenge = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)(?:^|\b)(?:attention\s+required|just\s+a\s+moment|human\s+verification|security\s+(?:check|verification|checkpoint)|verifying\s+your\s+browser|checking\s+your\s+browser|verify\s+you\s+are\s+human|vercel\s+security\s+checkpoint|making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?|cname\s+cross-user\s+banned|warning:\s*blocked)(?:\b|$)`)
	})
	reNegTitleMaint = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|temporarily\s+down|service\s+unavailable|site\s+(?:is\s+)?under\s+maintenance|site\s+maintenance|system\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	})
	reNegTitleServerErr = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?im)^(?:(?:(?:400|401|402|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|runtime\s+error|application\s+error|system\s+error|unexpected\s+error|whitelabel\s+error\s+page|404\s+error\s+page|error\s+page|(?:400|401|402|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|402|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|(?:\||-|\x{2013}|\x{2014}|:)\s*error\s*$`)
	})
	reCompositeTitleSplit = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\s*:\s+|\s+:\s*|\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	})
	reBareGenericShellTitle = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^\s*(?:loading(?:\.{0,3})?|please\s+wait\.{0,3}|redirecting\.{0,3}|just\s+a\s+moment\.{0,3}|home|welcome|index|untitled)\s*[:.!]?\s*$`)
	})
)

// ValidateTitleStep checks `rejectNegativeTitle` and `cleanCompositeTitle` step options (`""` when valid).
// Mirrored by validateTitleStepV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateTitleStep(st StepSpec) string {
	if st.Op != "rejectNegativeTitle" && st.Op != "cleanCompositeTitle" {
		if st.ValuesVar != "" {
			return TitleStepErrVarOp
		}
		return ""
	}
	if st.ValuesVar != "" && !isValidSelectAllIdent(st.ValuesVar) {
		return st.Op + "." + TitleStepErrVarName
	}
	if len(st.Values) > MaxTitleStepValues {
		return st.Op + "." + TitleStepErrValues
	}
	for _, v := range st.Values {
		if strings.TrimSpace(v) == "" || len(v) > MaxTitleStepValueBytes {
			return st.Op + "." + TitleStepErrValues
		}
	}
	if st.Op == "rejectNegativeTitle" {
		if st.MaxChars != 0 {
			return st.Op + "." + TitleStepErrNoMax
		}
		return ""
	}
	if st.MaxChars < 0 || st.MaxChars > MaxPlainFieldChars {
		return st.Op + "." + TitleStepErrMaxChars
	}
	return ""
}

// ResolveTitleStepValues returns st with `valuesVar` applied: every non-blank line of that var's value (trimmed,
// at most MaxTitleStepValueBytes) is appended to `values`, up to MaxTitleStepValues entries in all. A step without
// `valuesVar` is returned unchanged.
func ResolveTitleStepValues(st StepSpec, varLookup func(string) string) StepSpec {
	if st.ValuesVar == "" || varLookup == nil {
		return st
	}
	raw := varLookup(st.ValuesVar)
	if strings.TrimSpace(raw) == "" {
		return st
	}
	vals := make([]string, 0, MaxTitleStepValues)
	for _, v := range st.Values {
		if len(vals) >= MaxTitleStepValues {
			break
		}
		vals = append(vals, v)
	}
	for _, line := range strings.Split(raw, "\n") {
		if len(vals) >= MaxTitleStepValues {
			break
		}
		if v := strings.TrimSpace(line); v != "" && len(v) <= MaxTitleStepValueBytes {
			vals = append(vals, v)
		}
	}
	st.Values = vals
	return st
}

// EvalRejectNegativeTitle blanks s when it (or any line of s) matches standard HTTP error, WAF challenge,
// maintenance, or error-separator title patterns, or any case-insensitive exact title in `st.Values`.
func EvalRejectNegativeTitle(s string, st StepSpec) string {
	if s == "" || len(s) > MaxRegexInputBytes {
		return ""
	}
	if reNegTitleNotFound().MatchString(s) ||
		reNegTitleChallenge().MatchString(s) ||
		reNegTitleMaint().MatchString(s) ||
		reNegTitleServerErr().MatchString(s) ||
		reBareGenericShellTitle().MatchString(s) {
		return ""
	}
	if len(st.Values) > 0 {
		capV := minInt(len(st.Values), MaxTitleStepValues)
		extra := make(map[string]bool, capV)
		for _, v := range st.Values[:capV] {
			if lv := strings.ToLower(strings.TrimSpace(v)); lv != "" {
				extra[lv] = true
			}
		}
		for _, line := range strings.Split(s, "\n") {
			clean := strings.ToLower(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line), ":.!")))
			rawLow := strings.ToLower(strings.TrimSpace(line))
			if (rawLow != "" && extra[rawLow]) || (clean != "" && extra[clean]) {
				return ""
			}
		}
	}
	return capScalarOutput(s)
}

func isCompositeGenericSegment(seg string, extra map[string]bool) bool {
	trimmed := strings.TrimSpace(seg)
	if trimmed == "" {
		return true
	}
	if reBareGenericShellTitle().MatchString(trimmed) {
		return true
	}
	if len(extra) > 0 {
		low := strings.ToLower(trimmed)
		if extra[low] {
			return true
		}
		noPunct := strings.TrimSpace(strings.TrimRight(low, ":.!"))
		if noPunct != "" && extra[noPunct] {
			return true
		}
	}
	return false
}

// EvalCleanCompositeTitle splits a composite HTML page title (`"GDP | FRED | Home"`) on standard title
// separators (` : `, ` | `, ` - ` / ` – ` / ` — `), drops bare generic shell words and optional `st.Values`
// generic tokens, and rejoins surviving segments with `" — "` (returning `""` when the whole title or every
// segment is generic).
func EvalCleanCompositeTitle(raw string, st StepSpec, hooks *SanitizerHooks) string {
	maxChars := DefaultCompositeMaxChar
	if st.MaxChars > 0 {
		maxChars = minInt(st.MaxChars, MaxPlainFieldChars)
	}
	clean := evalPlainFieldStep(raw, maxChars, hooks)
	if clean == "" {
		return ""
	}
	var extra map[string]bool
	if len(st.Values) > 0 {
		capV := minInt(len(st.Values), MaxTitleStepValues)
		extra = make(map[string]bool, capV)
		for _, v := range st.Values[:capV] {
			if lv := strings.ToLower(strings.TrimSpace(v)); lv != "" {
				extra[lv] = true
			}
		}
	}
	if isCompositeGenericSegment(clean, extra) {
		return ""
	}
	parts := reCompositeTitleSplit().Split(clean, 8)
	if len(parts) <= 1 {
		return capScalarOutput(clean)
	}
	kept := make([]string, 0, len(parts))
	dropped := false
	for _, p := range parts {
		seg := strings.TrimSpace(strings.Trim(p, ":|-"))
		if seg == "" || isCompositeGenericSegment(seg, extra) {
			dropped = true
			continue
		}
		kept = append(kept, seg)
	}
	if !dropped {
		return capScalarOutput(clean)
	}
	if len(kept) > 0 {
		return capScalarOutput(evalPlainFieldStep(strings.Join(kept, " — "), maxChars, hooks))
	}
	return ""
}

func isValidSelectAllIdent(s string) bool {
	if s == "" || len(s) > 64 || s == "__proto__" || s == "constructor" || s == "prototype" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
		} else if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// ValidateSelectAllExcludeCSS checks `excludeCss`, `withinCss`, `parentHeading` and each field's `cssHtmlToMdExclude` on a `selectAll` spec (`""` when valid or absent).
// Mirrored by validateSelectAllExcludeCssV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateSelectAllExcludeCSS(sa HTMLSelectAllSpec) string {
	for _, name := range sortedMapKeys(sa.Fields) {
		if msg := validateHTMLToMdExclude(sa.Fields[name].CSSHTMLToMd, sa.Fields[name].CSSHTMLToMdExclude); msg != "" {
			return "fields." + name + "." + msg
		}
		if sa.Fields[name].CSSHTMLToMdQuotes && len(sa.Fields[name].CSSHTMLToMd) == 0 {
			return "fields." + name + ".cssHtmlToMdQuotes " + CSSHTMLToMdExcludeErrNoSource
		}
	}
	if sa.WithinCSS != nil {
		w := *sa.WithinCSS
		if strings.TrimSpace(w) == "" || len(w) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "withinCss must be 1.." + strconv.Itoa(MaxCSSHTMLToMdExcludeSelectorBytes) + " bytes"
		}
		if _, ok := parseSelectorDOM(w); !ok {
			return "withinCss is not a supported CSS selector"
		}
	}
	if ph := sa.ParentHeading; ph != nil {
		if ph.ParentCSS != "" && strings.TrimSpace(ph.ParentCSS) == "" || len(ph.ParentCSS) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "parentHeading.parentCss must be 1.." + strconv.Itoa(MaxCSSHTMLToMdExcludeSelectorBytes) + " bytes"
		}
		if _, ok := parseSelectorDOM(ph.ParentCSS); !ok && ph.ParentCSS != "" {
			return "parentHeading.parentCss is not a supported CSS selector"
		}
		if strings.TrimSpace(ph.HeadingCSS) == "" || len(ph.HeadingCSS) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "parentHeading.headingCss must be 1.." + strconv.Itoa(MaxCSSHTMLToMdExcludeSelectorBytes) + " bytes"
		}
		if _, ok := parseSelectorDOM(ph.HeadingCSS); !ok {
			return "parentHeading.headingCss is not a supported CSS selector"
		}
		if !isValidSelectAllIdent(ph.IntoField) {
			return "parentHeading.intoField must be a 1..64-char ASCII identifier"
		}
		if _, exists := sa.Fields[ph.IntoField]; exists {
			return "parentHeading.intoField collides with fields." + ph.IntoField
		}
	}
	if sa.LabelField != "" {
		if !isValidSelectAllIdent(sa.LabelField) {
			return "labelField must be a 1..64-char ASCII identifier"
		}
		if _, exists := sa.Fields[sa.LabelField]; exists || (sa.ParentHeading != nil && sa.ParentHeading.IntoField == sa.LabelField) {
			return "labelField collides with another field"
		}
	}
	if sa.ExcludeCSS == nil {
		return ""
	}
	if len(sa.ExcludeCSS) == 0 || len(sa.ExcludeCSS) > MaxCSSHTMLToMdExclude {
		return "excludeCss must list 1.." + strconv.Itoa(MaxCSSHTMLToMdExclude) + " selectors"
	}
	for i, sel := range sa.ExcludeCSS {
		if sel == "" || len(sel) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "excludeCss[" + strconv.Itoa(i) + "] must be 1.." + strconv.Itoa(MaxCSSHTMLToMdExcludeSelectorBytes) + " bytes"
		}
		if _, ok := parseSelectorDOM(sel); !ok {
			return "excludeCss[" + strconv.Itoa(i) + "] is not a supported CSS selector"
		}
	}
	return ""
}
