package dsl

import (
	"fmt"
	"strings"
)

// `guard.rejectSmallPage` bounds (batch 46).
const (
	MaxSmallPageRules       = 4
	MaxSmallPageNeedles     = 16
	MaxSmallPageNeedleChars = 128
	// MaxSmallPageBytes is the guard probe size, so a rule always sees the whole page.
	MaxSmallPageBytes = 65536
)

// SmallPageRule rejects a page shorter than MaxBytes that contains any AnyOf text and none of the UnlessAny texts
// (ASCII case-insensitive). Words such as "temporarily unavailable" mark an outage page when the page is short, but
// are ordinary prose in a long article, which the size limit keeps.
type SmallPageRule struct {
	MaxBytes  int      `json:"maxBytes"`
	AnyOf     []string `json:"anyOf"`
	UnlessAny []string `json:"unlessAny,omitempty"`
}

// CheckRejectSmallPage reports whether any rule rejects a page of bodyLen bytes whose lowercased probe is lowProbe64K.
func CheckRejectSmallPage(lowProbe64K string, bodyLen int, rules []SmallPageRule) bool {
	containsAny := func(needles []string) bool {
		for _, nd := range needles[:minInt(len(needles), MaxSmallPageNeedles)] {
			if nd != "" && strings.Contains(lowProbe64K, asciiLowerString(nd)) {
				return true
			}
		}
		return false
	}
	for _, r := range rules[:minInt(len(rules), MaxSmallPageRules)] {
		if bodyLen < minInt(r.MaxBytes, MaxSmallPageBytes) && containsAny(r.AnyOf) && !containsAny(r.UnlessAny) {
			return true
		}
	}
	return false
}

// ValidateRejectSmallPage holds the compile-time rules of `guard.rejectSmallPage` (mirrored by rejectSmallPageReason in
// hub/scripts/adapter-schema-and-docs.mjs). It returns "" when the guard is valid.
func ValidateRejectSmallPage(g *GuardSpec) string {
	if g == nil || g.RejectSmallPage == nil {
		return ""
	}
	const at = "guard.rejectSmallPage"
	if len(g.RejectSmallPage) == 0 || len(g.RejectSmallPage) > MaxSmallPageRules {
		return fmt.Sprintf("%s needs 1..%d rules", at, MaxSmallPageRules)
	}
	for i, r := range g.RejectSmallPage {
		if r.MaxBytes < 1 || r.MaxBytes > MaxSmallPageBytes {
			return fmt.Sprintf("%s[%d].maxBytes must be 1..%d", at, i, MaxSmallPageBytes)
		}
		if len(r.AnyOf) == 0 || len(r.AnyOf) > MaxSmallPageNeedles || len(r.UnlessAny) > MaxSmallPageNeedles {
			return fmt.Sprintf("%s[%d] needs 1..%d anyOf texts and at most %d unlessAny texts", at, i, MaxSmallPageNeedles, MaxSmallPageNeedles)
		}
		for _, list := range [][]string{r.AnyOf, r.UnlessAny} {
			for _, nd := range list {
				if strings.TrimSpace(nd) == "" || len(nd) > MaxSmallPageNeedleChars || !isPrintableASCIIText(nd) {
					return fmt.Sprintf("%s[%d] texts must be 1..%d printable ASCII chars", at, i, MaxSmallPageNeedleChars)
				}
			}
		}
	}
	return ""
}

func isPrintableASCIIText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
