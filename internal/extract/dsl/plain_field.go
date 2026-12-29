package dsl

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxPlainFieldChars caps the `plainField` step's maxChars.
const MaxPlainFieldChars = 32_000

var (
	reEscapeMdDangerousInlineLink = regexp.MustCompile(`(?i)\]\(\s*(?:javascript|vbscript|data|file|blob):[^)]*\)`)
	reEscapeMdCloseBracketParen   = regexp.MustCompile(`\]\s*\(`)
	reEscapeMdCloseBracketOpen    = regexp.MustCompile(`\]\s*\[`)
	reEscapeMdCloseBracketColon   = regexp.MustCompile(`\]\s*:`)
)

func stripANSICSILinear(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	n := len(s)
	for i := 0; i < n; {
		if s[i] == 0x1b && i+1 < n && s[i+1] == '[' {
			p := i + 2
			for p < n && ((s[p] >= '0' && s[p] <= '9') || s[p] == ';' || s[p] == '?') {
				p++
			}
			for p < n && s[p] >= ' ' && s[p] <= '/' {
				p++
			}
			if p < n && s[p] >= '@' && s[p] <= '~' {
				i = p + 1
				continue
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func isEscapeMarkdownInvisibleRune(r rune) bool {
	return (r >= 0x0000 && r <= 0x0008) ||
		r == 0x000B || r == 0x000C ||
		(r >= 0x000E && r <= 0x001F) ||
		r == 0x007F || r == 0x00AD || r == 0x061C || r == 0x180E ||
		(r >= 0x200B && r <= 0x200F) ||
		(r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2060 && r <= 0x206F) ||
		r == 0xFEFF ||
		(r >= 0xE0000 && r <= 0xE01EF)
}

func escapeUnescapedASCIIByte(s string, target byte) string {
	if strings.IndexByte(s, target) < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		if s[i] == target {
			bs := 0
			for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
				bs++
			}
			if bs%2 == 0 {
				sb.WriteByte('\\')
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// evalEscapeMarkdownPlainField implements `plainField` with `mode: "escapeMarkdown"`: non-destructively sanitizes
// single-line untrusted text by stripping ANSI CSI + invisible runes, collapsing whitespace, slicing to maxChars
// UTF-16 code units, HTML-escaping `&`/`<`/`>`, neutralizing dangerous inline link schemes, and backslash-escaping
// unescaped Markdown syntax (`[`, `]`, `*`, `_`, `~`, “ ` “, `#`).
func evalEscapeMarkdownPlainField(in string, maxChars int) string {
	if in == "" {
		return ""
	}
	if maxChars <= 0 || maxChars > MaxPlainFieldChars {
		maxChars = MaxPlainFieldChars
	}
	rawStr := in
	if !utf8.ValidString(rawStr) {
		rawStr = strings.ToValidUTF8(rawStr, "\uFFFD")
	}
	s := stripANSICSILinear(rawStr)

	var flat strings.Builder
	flat.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if isEscapeMarkdownInvisibleRune(r) {
			continue
		}
		if r == '\r' || r == '\n' || r == '\t' || r == 0x0085 || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r) {
			if !prevSpace {
				flat.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		flat.WriteRune(r)
	}
	s = strings.TrimSpace(flat.String())
	if s == "" {
		return ""
	}
	if sliced := sliceUTF16UnitsMax(s, maxChars); len(sliced) < len(s) {
		if maxChars >= 2 {
			s = strings.TrimSpace(sliceUTF16UnitsMax(s, maxChars-1)) + "…"
		} else {
			s = strings.TrimSpace(sliced)
		}
	} else {
		s = strings.TrimSpace(sliced)
	}
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = strings.ReplaceAll(s, "&", "&amp;")
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = strings.ReplaceAll(s, "<", "&lt;")
	}
	if strings.IndexByte(s, '>') >= 0 {
		s = strings.ReplaceAll(s, ">", "&gt;")
	}
	if strings.Contains(s, "](") {
		s = reEscapeMdDangerousInlineLink.ReplaceAllString(s, "](#)")
	}
	if strings.IndexByte(s, '[') >= 0 || strings.IndexByte(s, ']') >= 0 {
		s = reEscapeMdCloseBracketParen.ReplaceAllString(s, `\] \(`)
		s = reEscapeMdCloseBracketOpen.ReplaceAllString(s, `\] \[`)
		s = reEscapeMdCloseBracketColon.ReplaceAllString(s, `\]:`)
		s = escapeUnescapedASCIIByte(s, '[')
		s = escapeUnescapedASCIIByte(s, ']')
	}
	for _, ch := range []byte{'*', '_', '~', '`', '#'} {
		s = escapeUnescapedASCIIByte(s, ch)
	}
	return s
}

// evalPlainFieldStep runs the `plainField` step: SanitizerHooks.SanitizePlainField when wired, else the DSL's
// own tag strip + entity decode + whitespace collapse, capped at maxChars runes.
func evalPlainFieldStep(in string, maxChars int, hooks *SanitizerHooks) string {
	if strings.TrimSpace(in) == "" {
		return ""
	}
	if maxChars <= 0 || maxChars > MaxPlainFieldChars {
		maxChars = MaxPlainFieldChars
	}
	if hooks != nil && hooks.SanitizePlainField != nil {
		return hooks.SanitizePlainField(in, maxChars)
	}
	s := stripTagsInlineLinear(stripInvisibleSmugglingChars(in))
	if r := []rune(s); len(r) > maxChars {
		if maxChars >= 2 {
			s = strings.TrimSpace(string(r[:maxChars-1])) + "…"
		} else {
			s = strings.TrimSpace(string(r[:maxChars]))
		}
	}
	return s
}

// ValidateTextSanitizeStep checks the step options and returns "" or a short reason.
func ValidateTextSanitizeStep(st StepSpec) string {
	if st.NoImages && st.Op != "htmlToMd" {
		return "noImages applies only to op htmlToMd"
	}
	if st.PublicHTTPSImagesOnly && st.Op != "htmlToMd" {
		return "publicHttpsImagesOnly applies only to op htmlToMd"
	}
	if st.NoImages && st.PublicHTTPSImagesOnly {
		return "noImages and publicHttpsImagesOnly are mutually exclusive"
	}
	if st.Op == "plainField" {
		if st.MaxChars < 1 || st.MaxChars > MaxPlainFieldChars {
			return "plainField requires maxChars 1.." + strconv.Itoa(MaxPlainFieldChars)
		}
		if st.Mode != "" && st.Mode != "escapeMarkdown" && st.Mode != "richMarkdown" && st.Mode != "textLines" {
			return "plainField.mode " + strconv.Quote(st.Mode) + " must be escapeMarkdown, richMarkdown or textLines"
		}
	}
	if st.Op == "resolveUrl" && st.Mode != "" && st.Mode != "encode" {
		return "resolveUrl.mode " + strconv.Quote(st.Mode) + " must be encode"
	}
	return ""
}

// ValidateFallbackUnlessVars checks `guard.fallbackUnlessVars`: the spec must declare a fallback and every
// listed var, and a name may appear once. It returns "" or a short reason.
func ValidateFallbackUnlessVars(spec Spec) string {
	if spec.Guard == nil || len(spec.Guard.FallbackUnlessVars) == 0 {
		return ""
	}
	if spec.Fallback == nil {
		return "guard.fallbackUnlessVars requires a fallback"
	}
	if len(spec.Guard.FallbackUnlessVars) > 16 {
		return "guard.fallbackUnlessVars allows at most 16 vars"
	}
	seen := make(map[string]bool, len(spec.Guard.FallbackUnlessVars))
	for _, name := range spec.Guard.FallbackUnlessVars {
		if _, ok := spec.Vars[name]; !ok {
			return "guard.fallbackUnlessVars names undeclared var " + strconv.Quote(name)
		}
		if seen[name] {
			return "guard.fallbackUnlessVars repeats " + strconv.Quote(name)
		}
		seen[name] = true
	}
	return ""
}
