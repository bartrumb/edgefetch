package jobs

import (
	"strconv"
	"strings"
)

func normalizeCanonicalAshbyURL(rawURL any, fallbackOrg, jobID string) string {
	encOrg := EncodeURIComponent(fallbackOrg)
	fallback := "https://jobs.ashbyhq.com/" + encOrg
	if jobID != "" {
		fallback = fallback + "/" + EncodeURIComponent(jobID)
	}
	if s, ok := rawURL.(string); ok && strings.TrimSpace(s) != "" {
		if parsed, okP := parseStrictURL(strings.TrimSpace(s)); okP && strings.EqualFold(parsed.Scheme, "https") {
			return sanitizeATSHttpsURL(canonicalWhatwgURLString(parsed), fallback)
		}
		return sanitizeATSHttpsURL(s, fallback)
	}
	return sanitizeATSHttpsURL(fallback, "")
}

func hasASCIIControlOrNUL(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x1F || s[i] == 0x7F {
			return true
		}
	}
	return false
}

func isSafeWorkdayPathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || hasASCIIControlOrNUL(seg) || reWorkdayBadPct.MatchString(seg) {
		return false
	}
	if strings.Contains(strings.ToLower(seg), "%25") {
		return false
	}
	cur := seg
	for pass := 0; pass < 4; pass++ {
		if reWorkdayBadPct.MatchString(cur) {
			return false
		}
		dec, ok := DecodeURIComponent(cur)
		if !ok || dec == "" || dec == "." || dec == ".." || hasASCIIControlOrNUL(dec) || strings.Contains(dec, "..") || strings.ContainsAny(dec, "/\\") {
			return false
		}
		if dec == cur {
			break
		}
		cur = dec
	}
	return true
}

func splitCleanPathSegments(escapedPath string) []string {
	var parts []string
	for _, seg := range strings.Split(escapedPath, "/") {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	return parts
}

func parseNonNegOffset(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// LiteFallbackSpec returns a `?content=false` (`/jobs`) spec for `greenhouse-board` and `greenhouse-eu-board`
// when `?content=true` exceeds the response size budget, preserving the adapter ID (`greenhouse-board` /
// `greenhouse-eu-board`). Returns nil if this spec has no lightweight fallback.
func (s *ATSPreFetchSpec) LiteFallbackSpec() *ATSPreFetchSpec {
	if s == nil || (s.ID != "greenhouse-board" && s.ID != "greenhouse-eu-board") {
		return nil
	}
	const contentTrueSuffix = "?content=true"
	if !strings.HasSuffix(s.FetchURL, contentTrueSuffix) {
		return nil
	}
	clone := *s
	clone.FetchURL = strings.TrimSuffix(s.FetchURL, contentTrueSuffix)
	return &clone
}
