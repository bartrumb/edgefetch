package dsl

import (
	"net/url"
	"strings"
)

// Batch 25 `urlSlugTitle` scalar step bounds and shared validation messages.
const (
	// MaxURLSlugInputBytes caps the trimmed URL string `urlSlugTitle` parses.
	MaxURLSlugInputBytes = 4096
	// MaxURLSlugSegments caps the path segments scanned from the right of the URL path.
	MaxURLSlugSegments = 64
	// MaxURLSlugStopWords caps optional extra stop-words supplied in `step.values`.
	MaxURLSlugStopWords = 32
	// MaxURLSlugStopWordBytes caps one `step.values` stop-word entry.
	MaxURLSlugStopWordBytes = 64
	// DefaultURLSlugMaxChars is the plain-field character cap when `step.maxChars` is omitted.
	DefaultURLSlugMaxChars = 160

	URLSlugTitleErrValues   = "values allows at most 32 non-empty stop words of <= 64 bytes"
	URLSlugTitleErrMaxChars = "maxChars must be 0..32000"
)

var defaultURLSlugStopWords = []string{
	"all", "query", "search", "summary", "reviews", "locations", "stores", "entities",
	"api", "v1", "v2", "v3", "pub", "products", "catalog", "indexes", "ccstore",
	"occ", "wcs", "resources",
}

var defaultURLSlugStopSet = func() map[string]bool {
	m := make(map[string]bool, len(defaultURLSlugStopWords))
	for _, w := range defaultURLSlugStopWords {
		m[w] = true
	}
	return m
}()

var urlSlugExtensions = []string{".html", ".htm", ".json", ".xml"}

// DefaultURLSlugStopWords returns the built-in URL path stop-words in documentation order.
func DefaultURLSlugStopWords() []string {
	return append([]string(nil), defaultURLSlugStopWords...)
}

// ValidateURLSlugTitleStep checks a `urlSlugTitle` step's options and returns "" when valid.
// Mirrored by validateUrlSlugTitleStepV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateURLSlugTitleStep(st StepSpec) string {
	if st.Op != "urlSlugTitle" {
		return ""
	}
	if len(st.Values) > MaxURLSlugStopWords {
		return "urlSlugTitle." + URLSlugTitleErrValues
	}
	for _, v := range st.Values {
		if strings.TrimSpace(v) == "" || len(v) > MaxURLSlugStopWordBytes {
			return "urlSlugTitle." + URLSlugTitleErrValues
		}
	}
	if st.MaxChars < 0 || st.MaxChars > MaxPlainFieldChars {
		return "urlSlugTitle." + URLSlugTitleErrMaxChars
	}
	return ""
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

// EvalURLSlugTitle derives a human-readable fallback title from the last non-stopword URL path segment
// (extension-stripped, `-` and `_` turned to spaces, plain-field sanitized), falling back to the lowercase
// hostname. It runs in bounded linear O(len(rawURL)) time with zero regular expressions.
func EvalURLSlugTitle(rawURL string, st StepSpec, hooks *SanitizerHooks) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > MaxURLSlugInputBytes {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	var extraStops map[string]bool
	if len(st.Values) > 0 {
		capStops := len(st.Values)
		if capStops > MaxURLSlugStopWords {
			capStops = MaxURLSlugStopWords
		}
		extraStops = make(map[string]bool, capStops)
		for _, w := range st.Values[:capStops] {
			if lw := strings.ToLower(strings.TrimSpace(w)); lw != "" {
				extraStops[lw] = true
			}
		}
	}
	maxChars := DefaultURLSlugMaxChars
	if st.MaxChars > 0 {
		if st.MaxChars > MaxPlainFieldChars {
			maxChars = MaxPlainFieldChars
		} else {
			maxChars = st.MaxChars
		}
	}

	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	floor := 0
	if len(parts) > MaxURLSlugSegments {
		floor = len(parts) - MaxURLSlugSegments
	}
	for i := len(parts) - 1; i >= floor; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if decoded, dErr := url.PathUnescape(seg); dErr == nil {
			seg = decoded
		}
		for _, ext := range urlSlugExtensions {
			if len(seg) >= len(ext) && strings.EqualFold(seg[len(seg)-len(ext):], ext) {
				seg = seg[:len(seg)-len(ext)]
				break
			}
		}
		if seg == "" {
			continue
		}
		low := strings.ToLower(seg)
		if defaultURLSlugStopSet[low] || (extraStops != nil && extraStops[low]) {
			continue
		}
		if len(seg) >= 3 && hasASCIILetter(seg) {
			clean := strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " ")
			if s := evalPlainFieldStep(clean, maxChars, hooks); s != "" {
				return capScalarOutput(s)
			}
		}
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h != "" {
		return capScalarOutput(h)
	}
	return ""
}
