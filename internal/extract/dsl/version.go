package dsl

import (
	"fmt"
	"strings"
)

// ── PRIMITIVES-RFC P9: version ordering (`sort.type: version`) and the `prerelease` condition op ──
//
// A version is, after trimming:
//
//	[v|V] core [sep tag] [+build]
//
//   - core: 1..MaxVersionSegments numeric segments joined by ".", each 1..MaxVersionSegmentBytes digits
//     ("2", "1.10.3", "2024.11.15.1"). A "." that is not followed by a digit ends the core.
//   - tag: whatever follows the core up to "+", after one optional "-", "." or "_" separator ("rc.1",
//     "beta2", "post1", "11-15"). Characters are [0-9A-Za-z._-]. It is split into identifiers on ".", "-"
//     and "_" and again at every letter/digit boundary ("rc10" -> "rc", "10"); empty identifiers do not
//     parse, and at most MaxVersionTagParts identifiers are allowed.
//   - build: the part after "+", [0-9A-Za-z.-]+. It never affects precedence, only the final tie-break.
//
// Anything else (empty, longer than MaxVersionBytes, no leading digit, bad characters) does not parse.
//
// A tag is a pre-release tag when any of its identifiers is a pre-release keyword (versionPrereleaseWords,
// case-insensitive): "1.0.0-rc.1", "2.0.0b1", "5.0-M2", "1.0-SNAPSHOT". Any other tag is a post-release
// qualifier: "1.0.0-1" (a Debian revision), "3.2.post1", "4.0.0.RELEASE", "2022-11-15".
//
// Precedence, lowest to highest, compares in order:
//  1. core segments numerically (missing segments count as 0, so "1.0" and "1.0.0" tie here);
//  2. tag class: pre-release < no tag < post-release qualifier;
//  3. tag identifiers left to right: numbers numerically, words by lowercase ASCII, a number below a word,
//     and a tag that is a prefix of another below it ("rc" < "rc.1" < "rc.2" < "rc.10");
//  4. the trimmed input bytewise, so distinct strings never tie ("1.0" < "1.0.0" < "v1.0.0").
//
// The order is total on parseable strings, so sorting does not depend on input order. In a sort,
// parseable versions always come before values that do not parse, in both directions, and values that
// do not parse keep their input order (like `type: num`).

// PRIMITIVES-RFC P9 bounds. hub/test/adapter-dsl-version-order.test.ts pins the hub copies.
const (
	MaxVersionBytes        = 256 // trimmed input; longer values do not parse
	MaxVersionSegments     = 16  // numeric core segments
	MaxVersionSegmentBytes = 64  // digits per core segment
	MaxVersionTagParts     = 16  // tag identifiers after the letter/digit split
	MaxSortKeys            = 8   // keys in one `sort` list
	MaxSortKeyPaths        = 8   // fallback dot-paths in one `sort[].paths`
	MaxSortOrderValues     = 32  // explicit rank entries in one `sort[].order`
	MaxSortOrderValueLen   = 64  // max bytes per `sort[].order` entry
)

// versionPrereleaseWords are the tag identifiers that make a version a pre-release.
var versionPrereleaseWords = map[string]bool{
	"a": true, "alpha": true, "b": true, "beta": true, "c": true, "rc": true, "cr": true,
	"pre": true, "prerelease": true, "preview": true, "dev": true, "snapshot": true, "nightly": true,
	"canary": true, "m": true, "milestone": true, "ea": true, "insiders": true, "next": true,
	"experimental": true, "unstable": true,
}

// ParsedVersion is a parsed P9 version. The zero value (OK false) is a value that does not parse.
type ParsedVersion struct {
	OK   bool
	core []string // numeric segments with leading zeros stripped ("" is zero)
	tag  []string // lowercased tag identifiers
	cls  int      // -1 pre-release tag, 0 no tag, +1 post-release qualifier
	raw  string   // trimmed input (final tie-break)
}

// Prerelease reports whether v parsed and carries a pre-release tag.
func (v ParsedVersion) Prerelease() bool { return v.OK && v.cls < 0 }

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isASCIILetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// ParseVersion parses s by the P9 grammar in linear time.
func ParseVersion(s string) ParsedVersion {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > MaxVersionBytes {
		return ParsedVersion{}
	}
	out := ParsedVersion{OK: true, raw: s}
	i := 0
	if s[0] == 'v' || s[0] == 'V' {
		i = 1
	}
	for {
		start := i
		for i < len(s) && isASCIIDigit(s[i]) {
			i++
		}
		if i == start || i-start > MaxVersionSegmentBytes || len(out.core) == MaxVersionSegments {
			return ParsedVersion{}
		}
		out.core = append(out.core, strings.TrimLeft(s[start:i], "0"))
		if i+1 < len(s) && s[i] == '.' && isASCIIDigit(s[i+1]) {
			i++
			continue
		}
		break
	}
	rest := s[i:]
	if plus := strings.IndexByte(rest, '+'); plus >= 0 {
		build := rest[plus+1:]
		if build == "" {
			return ParsedVersion{}
		}
		for j := 0; j < len(build); j++ {
			if c := build[j]; !isASCIIDigit(c) && !isASCIILetter(c) && c != '.' && c != '-' {
				return ParsedVersion{}
			}
		}
		rest = rest[:plus]
	}
	if rest == "" {
		return out
	}
	if rest[0] == '-' || rest[0] == '.' || rest[0] == '_' {
		rest = rest[1:]
	}
	if rest == "" {
		return ParsedVersion{}
	}
	tokStart := 0
	flush := func(end int) bool {
		if end == tokStart || len(out.tag) == MaxVersionTagParts {
			return false
		}
		out.tag = append(out.tag, strings.ToLower(rest[tokStart:end]))
		return true
	}
	for j := 0; j < len(rest); j++ {
		c := rest[j]
		switch {
		case c == '.' || c == '-' || c == '_':
			if !flush(j) {
				return ParsedVersion{}
			}
			tokStart = j + 1
		case isASCIIDigit(c) || isASCIILetter(c):
			if j > tokStart && isASCIIDigit(rest[j-1]) != isASCIIDigit(c) {
				if !flush(j) {
					return ParsedVersion{}
				}
				tokStart = j
			}
		default:
			return ParsedVersion{}
		}
	}
	if !flush(len(rest)) {
		return ParsedVersion{}
	}
	out.cls = 1
	for _, t := range out.tag {
		if versionPrereleaseWords[t] {
			out.cls = -1
			break
		}
	}
	return out
}

// IsPrereleaseVersion reports whether s parses as a P9 version with a pre-release tag. Values that do not
// parse are not pre-releases.
func IsPrereleaseVersion(s string) bool { return ParseVersion(s).Prerelease() }

func compareDigitStrings(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return s != ""
}

func compareTagIdent(a, b string) int {
	na, nb := isAllDigits(a), isAllDigits(b)
	switch {
	case na && nb:
		return compareDigitStrings(strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0"))
	case na:
		return -1
	case nb:
		return 1
	}
	return strings.Compare(a, b)
}

// CompareParsedVersions orders two parsed versions (see the package comment above); both must be OK.
func CompareParsedVersions(a, b ParsedVersion) int {
	n := len(a.core)
	if len(b.core) > n {
		n = len(b.core)
	}
	for i := 0; i < n; i++ {
		sa, sb := "", ""
		if i < len(a.core) {
			sa = a.core[i]
		}
		if i < len(b.core) {
			sb = b.core[i]
		}
		if c := compareDigitStrings(sa, sb); c != 0 {
			return c
		}
	}
	if a.cls != b.cls {
		if a.cls < b.cls {
			return -1
		}
		return 1
	}
	for i := 0; i < len(a.tag) && i < len(b.tag); i++ {
		if c := compareTagIdent(a.tag[i], b.tag[i]); c != 0 {
			return c
		}
	}
	if len(a.tag) != len(b.tag) {
		if len(a.tag) < len(b.tag) {
			return -1
		}
		return 1
	}
	return strings.Compare(a.raw, b.raw)
}

// CompareVersions orders two strings by P9 precedence. Values that parse sort above values that do not;
// two values that do not parse compare equal.
func CompareVersions(a, b string) int {
	pa, pb := ParseVersion(a), ParseVersion(b)
	switch {
	case pa.OK && pb.OK:
		return CompareParsedVersions(pa, pb)
	case pa.OK:
		return 1
	case pb.OK:
		return -1
	}
	return 0
}

// ValidSortType reports whether t is a supported `sort[].type` ("" means str).
func ValidSortType(t string) bool {
	switch t {
	case "", "str", "num", "date", "bool", "version", "semverCore":
		return true
	}
	return false
}

// ValidateSortKeys checks a `sort` list ("" when valid). It mirrors validateSortKeysV2 in
// hub/scripts/adapter-schema-and-docs.mjs; version_validation_cases.json pins both, down to the message.
func ValidateSortKeys(keys []SortKeySpec) string {
	if len(keys) > MaxSortKeys {
		return fmt.Sprintf("sort has %d keys (max %d)", len(keys), MaxSortKeys)
	}
	for i, k := range keys {
		if k.When != nil {
			if k.Field != "" || len(k.Paths) > 0 {
				return fmt.Sprintf("sort[%d].when cannot be combined with field or paths", i)
			}
			if k.Type != "" || len(k.Order) > 0 || k.Pattern != "" || k.PlainMaxChars != 0 {
				return fmt.Sprintf("sort[%d].when cannot be combined with type, order, pattern or plainMaxChars", i)
			}
		} else if len(k.Paths) > 0 {
			if k.Field != "" {
				return fmt.Sprintf("sort[%d]: field and paths are mutually exclusive", i)
			}
			if len(k.Paths) > MaxSortKeyPaths {
				return fmt.Sprintf("sort[%d].paths has %d paths (max %d)", i, len(k.Paths), MaxSortKeyPaths)
			}
			for pi, p := range k.Paths {
				if strings.TrimSpace(p) == "" {
					return fmt.Sprintf("sort[%d].paths[%d] must be a non-empty path", i, pi)
				}
			}
		} else if strings.TrimSpace(k.Field) == "" {
			return fmt.Sprintf("sort[%d].field is required", i)
		}
		if k.Dir != "" && k.Dir != "asc" && k.Dir != "desc" {
			return fmt.Sprintf("sort[%d].dir %q must be asc or desc", i, k.Dir)
		}
		if !ValidSortType(k.Type) {
			return fmt.Sprintf("sort[%d].type %q must be one of str, num, date, bool, version, semverCore", i, k.Type)
		}
		if len(k.Order) > 0 {
			if k.Type != "" && k.Type != "str" {
				return fmt.Sprintf("sort[%d].order is only valid on str sort keys", i)
			}
			if len(k.Order) > MaxSortOrderValues {
				return fmt.Sprintf("sort[%d].order has %d values (max %d)", i, len(k.Order), MaxSortOrderValues)
			}
			for oi, ov := range k.Order {
				if strings.TrimSpace(ov) == "" || len(ov) > MaxSortOrderValueLen {
					return fmt.Sprintf("sort[%d].order[%d] must be 1..%d non-space chars", i, oi, MaxSortOrderValueLen)
				}
			}
		}
		if k.Pattern != "" {
			if k.Type != "" && k.Type != "str" && k.Type != "version" && k.Type != "semverCore" {
				return fmt.Sprintf("sort[%d].pattern is only valid on str, version or semverCore sort keys", i)
			}
			if strings.TrimSpace(k.Pattern) == "" {
				return fmt.Sprintf("sort[%d].pattern must be non-blank", i)
			}
			if len(k.Pattern) > MaxConditionRegexBytes {
				return fmt.Sprintf("sort[%d].pattern exceeds %d bytes", i, MaxConditionRegexBytes)
			}
			if _, err := compileConditionRegex(k.Pattern, false); err != nil {
				return fmt.Sprintf("sort[%d].pattern is not a valid regular expression", i)
			}
		}
		if k.PlainMaxChars != 0 {
			if k.Type != "" && k.Type != "str" && k.Type != "version" && k.Type != "semverCore" {
				return fmt.Sprintf("sort[%d].plainMaxChars is only valid on str, version or semverCore sort keys", i)
			}
			if k.PlainMaxChars < 1 || k.PlainMaxChars > MaxPlainFieldChars {
				return fmt.Sprintf("sort[%d].plainMaxChars must be 1..%d", i, MaxPlainFieldChars)
			}
		}
	}
	return ""
}

// ValidatePagination checks the P11 `truncatedVar` bound and the P9 `totalOnly` option ("" when valid or unused). It mirrors
// validatePaginationV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidatePagination(pg *PaginationSpec) string {
	if pg == nil {
		return ""
	}
	if len(pg.TruncatedVar) > 64 {
		return "pagination.truncatedVar must be a var name of 1..64 chars"
	}
	if len(pg.NextCursorVar) > 64 {
		return "pagination.nextCursorVar must be a var name of 1..64 chars"
	}
	if pg.NextCursorVar != "" && pg.NextCursorPath != "" {
		return "pagination: nextCursorVar and nextCursorPath are mutually exclusive"
	}
	if pg.OmitTruncated && (pg.TruncatedVar != "" || pg.OmitFalseTruncated || pg.CursorMode != "" || pg.TotalOnly) {
		return "pagination.omitTruncated " + OmitTruncatedErr
	}
	if msg := ValidatePageSize(pg); msg != "" {
		return msg
	}
	if pi := pg.PageInfo; pi != nil {
		if pg.TotalOnly || pg.OmitTruncated {
			return "pagination.pageInfo cannot be combined with totalOnly or omitTruncated"
		}
		if pi.PageVar != "" && !validHTMLFragmentName(pi.PageVar) {
			return "pagination.pageInfo.pageVar must be a var name of 1..64 chars"
		}
		if pi.LimitVar != "" && !validHTMLFragmentName(pi.LimitVar) {
			return "pagination.pageInfo.limitVar must be a var name of 1..64 chars"
		}
		if pi.NextURLVar != "" && !validHTMLFragmentName(pi.NextURLVar) {
			return "pagination.pageInfo.nextUrlVar must be a var name of 1..64 chars"
		}
		if pi.Limit < 0 || pi.Limit > MaxCollectionItems {
			return "pagination.pageInfo.limit must be 0..2000"
		}
		if pi.Limit > 0 && pi.LimitVar != "" {
			return "pagination.pageInfo: limit and limitVar are mutually exclusive"
		}
	}
	if pg.OnlyWhenTruncated && (pg.TotalOnly || pg.OmitTruncated || pg.OmitFalseTruncated) {
		return "pagination.onlyWhenTruncated cannot be combined with totalOnly, omitTruncated or omitFalseTruncated"
	}
	if !pg.TotalOnly {
		return ""
	}
	if pg.TotalPath == "" && pg.TotalVar == "" && !pg.TotalFromCollection && pg.DefaultTotal == nil {
		return "pagination.totalOnly requires totalPath, totalVar, totalFromCollection or defaultTotal"
	}
	if pg.ReturnedVar != "" || pg.OmitFalseTruncated || pg.CursorMode != "" || pg.IDField != "" {
		return "pagination.totalOnly cannot be combined with returnedVar, omitFalseTruncated, cursorMode or idField"
	}
	return ""
}
