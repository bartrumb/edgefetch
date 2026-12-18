package main

import (
	"fmt"
	"go/ast"
	"sort"
	"strings"
)

type guardRoleSpec struct {
	role               string
	kind               string // "regex" | "guard-func"
	consolidationNotes string
}

var guardRoleOrder = []guardRoleSpec{
	{
		role:               "not_found_title_regex",
		kind:               "regex",
		consolidationNotes: "Merge universal HTTP/WAF/404/403/410/429/bot-challenge title tokens into a single package-level compiled regex in internal/extract; pass domain-specific entity-not-found phrases (e.g. 'no aircraft found', 'deck not found', 'cname cross-user banned') via optional per-adapter extraNotFoundPatterns gated on fixture parity.",
	},
	{
		role:               "maintenance_title_regex",
		kind:               "regex",
		consolidationNotes: "Safe to unify into one shared regex covering scheduled/site/system/under maintenance, temporarily unavailable/down, service unavailable, 502 bad gateway, and 503 service; move domain-specific quota strings ('all query workers are busy', 'form over quota') to per-adapter config.",
	},
	{
		role:               "error_title_regex",
		kind:               "regex",
		consolidationNotes: "Unify status-code prefix/suffix set (400/401/402/403/404/406/410/429/500/502/503) and keep the trailing separator '| Error' branch (missing in 5 Wave 2C/2D files—verify against positive fixtures that have 'error' in legitimate titles such as bosch-ebike-help before enabling trailing branch globally).",
	},
	{
		role:               "generic_title_regex",
		kind:               "regex",
		consolidationNotes: "CRITICAL FOR PHASE 1.4: Split into (1) universal generic shell titles (loading, please wait, redirecting, home, welcome, search, index, untitled, sign in, log in) and (2) per-adapter brand/portal bare-name rejections (e.g. 'target', 'espn', 'strava', 'uspto'). Never merge brand names into a global regex or unrelated pages titled 'Target' will false-positive!",
	},
	{
		role:               "login_title_regex",
		kind:               "regex",
		consolidationNotes: "Unify login/SSO/authentication-required heading and title patterns into one shared auth-wall detector with optional portal-specific login prefixes.",
	},
	{
		role:               "html_tag_strip_regex",
		kind:               "regex",
		consolidationNotes: "Replace all ~20 per-file `<[^>]+>` regexes with the allocation-free linear tag stripper (`stripTagsInlineLinear` / `cleanPlainHTMLTextFullDocGo`) already in internal/extract, eliminating regex backtracking risk and duplicate compiled automata.",
	},
	{
		role:               "whitespace_collapse_regex",
		kind:               "regex",
		consolidationNotes: "Replace all per-file `[ \\t\\r\\n]+` regexes with `strings.Join(strings.Fields(s), \" \")` or a single shared linear ASCII whitespace normalizer.",
	},
	{
		role:               "iso_and_slash_date_regex",
		kind:               "regex",
		consolidationNotes: "Consolidate duplicated ISO-8601 (`YYYY-MM-DD...`) and US slash-date (`M/D/YYYY`) regexes into one shared `parseNormalizedDate` primitive backing DSL `date-format`.",
	},
	{
		role:               "price_and_currency_regex",
		kind:               "regex",
		consolidationNotes: "Consolidate duplicated currency-prefixed price extractors and 3-letter ISO-4217 currency validators into one shared `currency-format` primitive.",
	},
	{
		role:               "html_table_and_link_regex",
		kind:               "regex",
		consolidationNotes: "Replace regex-based `<tr>`/`<td>`/`<a href>`/`<title>`/`<meta>`/`__NEXT_DATA__` scanners across wave3_*.go with the shared linear quote-aware DOM/hydration scanners in declarative_html.go and html_dom.go.",
	},
	{
		role:               "negative_shell_guard_func",
		kind:               "guard-func",
		consolidationNotes: "Unify all ~39 `wave*HasCommonNegativeShell` / `wave*HasNegativeHTMLShell` / `isSoftErrorOrBlockedHTML*` functions into one configurable `CheckNegativeHTMLShell(rawHTML, baseURL, opts)` engine backing the DSL `negative-shell-guard` primitive.",
	},
	{
		role:               "negative_url_guard_func",
		kind:               "guard-func",
		consolidationNotes: "Unify all `wave*IsNegativeURL` functions into a single URL path/query soft-404 & auth-redirect classifier (`/404`, `/error`, `/not-found`, `/maintenance`, `/login`, `/signin`, `error=`, `returnurl=`) with per-adapter path exemptions.",
	},
	{
		role:               "negative_title_guard_func",
		kind:               "guard-func",
		consolidationNotes: "Fold all `wave*IsNegativeTitle` wrappers directly into the unified `CheckNegativeHTMLShell` title inspector.",
	},
	{
		role:               "json_error_envelope_guard_func",
		kind:               "guard-func",
		consolidationNotes: "Unify all `wave*IsGenericJSONError` / `isWave2bJSONErrorObject` functions into a single declarative JSON error-envelope check (`status >= 400`, `success == false`, non-empty `error`/`errors`/`fault`/`exception`).",
	},
	{
		role:               "clean_text_helper_func",
		kind:               "guard-func",
		consolidationNotes: "Unify all `wave*CleanText` / `wave*StripTags` functions into a single entity-decoding, tag-stripping, invisible-char-sanitizing text normalizer.",
	},
}

// The files with legacy mode dispatchers and their page guards, by base name. The inventory counts them and looks for
// duplicated guards and helpers in them.
var extractModeFiles = map[string]bool{
	"communities.go": true, "community_platforms.go": true, "cycling_components.go": true,
	"cycling_oems.go": true, "dev.go": true, "dev_infra.go": true, "dsl_v2_adapter_dispatch.go": true,
	"econ.go": true, "edu.go": true, "finance.go": true, "finra_espn.go": true, "gov.go": true,
	"gtin_identity.go": true, "health_transport.go": true, "help_centers.go": true, "ip_archives.go": true,
	"jobs.go": true, "jobs_public.go": true, "law.go": true, "local.go": true, "media_lyrics.go": true,
	"media_video.go": true, "money.go": true, "page_guards.go": true, "prop_rest_ir.go": true,
	"regulators.go": true, "regulators_health.go": true, "resale.go": true, "retail.go": true,
	"schema_org_pages.go": true, "scholarly.go": true, "science.go": true, "search_reviews_locators.go": true,
	"security_intel.go": true, "social_creator.go": true, "sports_misc.go": true, "status_changelog_cms.go": true,
	"store_addons.go": true, "trade.go": true,
}

const (
	civicModeFile   = "civic_platforms.go"
	catalogModeFile = "commerce_modes.go"
)

func isModeFile(base string) bool {
	return extractModeFiles[base] || base == civicModeFile || base == catalogModeFile
}

func classifyGuardRegexRole(varName, pat string) string {
	low := strings.ToLower(varName)
	switch {
	case strings.Contains(low, "notfoundtitle"):
		return "not_found_title_regex"
	case strings.Contains(low, "mainttitle"):
		return "maintenance_title_regex"
	case strings.Contains(low, "errortitle"):
		return "error_title_regex"
	case strings.Contains(low, "generictitle") || strings.Contains(low, "generichead"):
		return "generic_title_regex"
	case strings.Contains(low, "logintitle") || strings.Contains(low, "loginheading"):
		return "login_title_regex"
	case strings.Contains(low, "htmltag") || strings.Contains(low, "tagstrip"):
		return "html_tag_strip_regex"
	case strings.Contains(low, "space"):
		return "whitespace_collapse_regex"
	case strings.Contains(low, "isodate") || strings.Contains(low, "slashdate") || strings.Contains(low, "ymddate") || strings.Contains(low, "compactymd") || strings.Contains(low, "compactdate"):
		return "iso_and_slash_date_regex"
	case strings.Contains(low, "pricenum") || strings.Contains(low, "currency") || strings.Contains(low, "isocurr"):
		return "price_and_currency_regex"
	case strings.Contains(low, "trow") || strings.Contains(low, "tcell") || strings.Contains(low, "rxhref") || strings.Contains(low, "titletag") || strings.Contains(low, "metatag") || strings.Contains(low, "nextdata"):
		return "html_table_and_link_regex"
	default:
		_ = pat
		return ""
	}
}

func classifyGuardFuncRole(fn *FuncInfo) string {
	base := filepathBase(fn.File)
	if !isModeFile(base) {
		return ""
	}
	low := strings.ToLower(fn.Name)
	switch {
	case (strings.Contains(low, "negativeshell") || strings.Contains(low, "negativehtmlshell") || strings.Contains(low, "softerrororblocked") || strings.Contains(low, "blockedhtml")) && !strings.HasPrefix(low, "test"):
		return "negative_shell_guard_func"
	case strings.Contains(low, "isnegativeurl") || strings.Contains(low, "isnegurl") || strings.Contains(low, "negativeurl"):
		return "negative_url_guard_func"
	case strings.Contains(low, "isnegativetitle") || strings.Contains(low, "negativetitle"):
		return "negative_title_guard_func"
	case strings.Contains(low, "jsonerror") || strings.Contains(low, "errorobject") || strings.Contains(low, "errorenvelope"):
		return "json_error_envelope_guard_func"
	case strings.HasSuffix(low, "cleantext") || strings.HasSuffix(low, "striptags") || strings.HasSuffix(low, "striptagslinear") || strings.HasSuffix(low, "cleanhtmltext"):
		return "clean_text_helper_func"
	default:
		return ""
	}
}

func filepathBase(slashPath string) string {
	if i := strings.LastIndexByte(slashPath, '/'); i >= 0 {
		return slashPath[i+1:]
	}
	return slashPath
}

// AnalyzeGuardAndRegexDiffs extracts every wave* guard regex & helper function, computes exact token deltas,
// and synthesizes the strictest safe Phase 1.4 union specification.
func AnalyzeGuardAndRegexDiffs(idx *CodebaseIndex) (diffs []GuardRoleDiff, totalCopies int, totalLOC int) {
	type rawItem struct {
		occurrence string
		sig        string
		loc        int
		tokens     []string
	}
	byRole := make(map[string][]rawItem)

	// 1. Collect all wave* regex vars.
	for _, v := range idx.SortedVars {
		base := filepathBase(v.File)
		if !isModeFile(base) {
			continue
		}
		if !v.IsRegex || v.RegexPat == "" {
			continue
		}
		role := classifyGuardRegexRole(v.Name, v.RegexPat)
		if role == "" {
			continue
		}
		toks := splitTopRegexAlternations(v.RegexPat)
		occ := fmt.Sprintf("%s:%d (%s)", v.File, v.StartLine, v.Name)
		byRole[role] = append(byRole[role], rawItem{
			occurrence: occ,
			sig:        v.RegexPat,
			loc:        maxInt(v.LOC, 1),
			tokens:     toks,
		})
	}

	// 2. Collect all wave* guard/clean helper functions.
	for _, fn := range idx.SortedFuncs {
		role := classifyGuardFuncRole(fn)
		if role == "" {
			continue
		}
		toks := extractFuncCheckTokens(idx, fn)
		sig := fmt.Sprintf("normHash:%s (tokens:%d)", normalizeFuncASTHash(idx, fn.Decl.Body)[:12], len(toks))
		occ := fmt.Sprintf("%s:%d-%d (%s, %d LOC)", fn.File, fn.StartLine, fn.EndLine, fn.DisplayName, fn.LOC)
		byRole[role] = append(byRole[role], rawItem{
			occurrence: occ,
			sig:        sig,
			loc:        fn.LOC,
			tokens:     toks,
		})
	}

	for _, spec := range guardRoleOrder {
		items := byRole[spec.role]
		if len(items) == 0 {
			continue
		}
		roleLOC := 0
		for _, it := range items {
			roleLOC += it.loc
		}
		totalCopies += len(items)
		totalLOC += roleLOC

		// Compute token frequencies across copies to find common core (present in >= 50% or all copies) and union.
		tokFreq := make(map[string]int)
		allTokSet := make(map[string]bool)
		for _, it := range items {
			seenInItem := make(map[string]bool)
			for _, t := range it.tokens {
				allTokSet[t] = true
				if !seenInItem[t] {
					seenInItem[t] = true
					tokFreq[t]++
				}
			}
		}

		var commonTokens []string
		var unionUniversal []string
		var adapterSpecific []string
		allTokensSorted := sortedBoolMapKeys(allTokSet)
		minCommonCount := len(items)
		if len(items) >= 5 {
			// Core tokens shared by >= 80% of copies (surviving single-file structural rewrites like wave2b_help_centers).
			minCommonCount = (len(items)*4 + 4) / 5
		}
		for _, t := range allTokensSorted {
			if tokFreq[t] >= minCommonCount {
				commonTokens = append(commonTokens, t)
			}
			if isAdapterSpecificGuardToken(spec.role, t) {
				adapterSpecific = append(adapterSpecific, t)
			} else {
				unionUniversal = append(unionUniversal, t)
			}
		}

		// Group items by exact signature/pattern into variants.
		type variantGroup struct {
			sig    string
			occs   []string
			tokens map[string]bool
		}
		vMap := make(map[string]*variantGroup)
		for _, it := range items {
			vg, ok := vMap[it.sig]
			if !ok {
				vg = &variantGroup{
					sig:    it.sig,
					tokens: make(map[string]bool),
				}
				vMap[it.sig] = vg
			}
			vg.occs = append(vg.occs, it.occurrence)
			for _, t := range it.tokens {
				vg.tokens[t] = true
			}
		}

		vList := make([]*variantGroup, 0, len(vMap))
		for _, vg := range vMap {
			sort.Strings(vg.occs)
			vList = append(vList, vg)
		}
		sort.Slice(vList, func(i, j int) bool {
			if len(vList[i].occs) != len(vList[j].occs) {
				return len(vList[i].occs) > len(vList[j].occs)
			}
			return vList[i].sig < vList[j].sig
		})

		commonSet := make(map[string]bool, len(commonTokens))
		for _, ct := range commonTokens {
			commonSet[ct] = true
		}

		var variants []GuardVariantDiff
		for vIdx, vg := range vList {
			var added []string
			for _, t := range sortedBoolMapKeys(vg.tokens) {
				if !commonSet[t] {
					added = append(added, t)
				}
			}
			var missing []string
			for _, ut := range unionUniversal {
				if !vg.tokens[ut] {
					missing = append(missing, ut)
				}
			}
			variants = append(variants, GuardVariantDiff{
				VariantID:    fmt.Sprintf("%s#v%d", spec.role, vIdx+1),
				Count:        len(vg.occs),
				PatternOrSig: vg.sig,
				AddedTokens:  added,
				MissingCore:  missing,
				Occurrences:  vg.occs,
			})
		}

		keepLOC := items[0].loc
		if spec.kind == "guard-func" {
			// Estimate one unified shared helper ~35 LOC replacing all copies.
			keepLOC = minIntGuard(roleLOC, 35)
		}
		removable := roleLOC - keepLOC
		if removable < 0 {
			removable = 0
		}

		diffs = append(diffs, GuardRoleDiff{
			Role:                  spec.role,
			Kind:                  spec.kind,
			CopyCount:             len(items),
			DistinctVariants:      len(variants),
			TotalLOC:              roleLOC,
			RemovableLOC:          removable,
			CommonTokens:          commonTokens,
			DeltaTokensByVariant:  variants,
			AdapterSpecificTokens: adapterSpecific,
			ProposedUnionSpec:     buildProposedUnionSpec(spec.role, unionUniversal),
			ConsolidationNotes:    spec.consolidationNotes,
		})
	}

	return diffs, totalCopies, totalLOC
}

func minIntGuard(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// splitTopRegexAlternations extracts the main alternation branches from a wave* regex pattern for readable diffing.
func splitTopRegexAlternations(pat string) []string {
	s := strings.TrimPrefix(pat, "(?i)")
	s = strings.TrimPrefix(s, "(?is)")
	s = strings.TrimPrefix(s, "^")
	s = strings.TrimSuffix(s, "$")
	s = strings.TrimSpace(s)

	// Unwrap outer `(?:^|\b)(?:...)(?:\b|$)` or `^\s*(?:...)\s*$` when present to expose actual phrase tokens.
	if idx := strings.Index(s, "(?:^|\\b)(?:"); idx == 0 {
		inner := s[len("(?:^|\\b)(?:"):]
		if end := strings.LastIndex(inner, ")(?:\\b|$)"); end > 0 {
			s = inner[:end]
		}
	} else if strings.HasPrefix(s, "\\s*(?:") {
		inner := strings.TrimPrefix(s, "\\s*(?:")
		for _, sfx := range []string{")\\s*[:.!]?\\s*", ")\\s*"} {
			if strings.HasSuffix(inner, sfx) {
				s = strings.TrimSuffix(inner, sfx)
				break
			}
		}
	} else if strings.HasPrefix(s, "(?:") && strings.HasSuffix(s, ")") {
		// Only unwrap if parens stay balanced across the interior.
		inner := s[3 : len(s)-1]
		if parensBalanced(inner) {
			s = inner
		}
	}

	var parts []string
	depth := 0
	inClass := false
	esc := false
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if ch == '\\' {
			esc = true
			continue
		}
		if inClass {
			if ch == ']' {
				inClass = false
			}
			continue
		}
		switch ch {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == 0 {
				tok := strings.TrimSpace(s[start:i])
				if tok != "" {
					parts = append(parts, tok)
				}
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	seen := make(map[string]bool, len(parts))
	var out []string
	for _, p := range parts {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func parensBalanced(s string) bool {
	depth := 0
	inClass := false
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if ch == '\\' {
			esc = true
			continue
		}
		if inClass {
			if ch == ']' {
				inClass = false
			}
			continue
		}
		if ch == '[' {
			inClass = true
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

var universalGenericTitleTokens = map[string]bool{
	`loading`:                  true,
	`loading\.{0,3}`:           true,
	`loading(?:\.\.\.)?`:       true,
	`please\s+wait\.{0,3}`:     true,
	`redirecting\.{0,3}`:       true,
	`just\s+a\s+moment\.{0,3}`: true,
	`home`:                     true,
	`welcome`:                  true,
	`search`:                   true,
	`index`:                    true,
	`untitled`:                 true,
	`sign\s+in`:                true,
	`log\s+in`:                 true,
	`log\s*in`:                 true,
	`login`:                    true,
	`sign\s+up`:                true,
	`menu`:                     true,
	`navigation`:               true,
}

func isAdapterSpecificGuardToken(role, tok string) bool {
	low := strings.ToLower(tok)
	if role == "generic_title_regex" {
		return !universalGenericTitleTokens[tok]
	}
	if role == "not_found_title_regex" {
		for _, kw := range []string{"aircraft", "deck", "requisition", "vacancy", "smithsonian", "ezsearch", "cname", "extension", "plugin", "module"} {
			if strings.Contains(low, kw) {
				return true
			}
		}
	}
	if role == "maintenance_title_regex" {
		if strings.Contains(low, "query\\s+workers") || strings.Contains(low, "over\\s+quota") {
			return true
		}
	}
	if role == "error_title_regex" {
		if strings.Contains(low, "opengov") || strings.Contains(low, "pqdc") || strings.Contains(low, "str_error_page_title") || strings.Contains(low, "louis\\s*fed") {
			return true
		}
	}
	return false
}

func extractFuncCheckTokens(idx *CodebaseIndex, fn *FuncInfo) []string {
	if fn == nil || fn.Decl == nil || fn.Decl.Body == nil {
		return nil
	}
	pp := idx.Packages[fn.PkgRelDir]
	tokSet := make(map[string]bool)
	ast.Inspect(fn.Decl.Body, func(n ast.Node) bool {
		expr, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		if lit, okL := evalStringConstOrLit(pp, expr); okL {
			trimmed := strings.TrimSpace(lit)
			if len(trimmed) >= 2 && len(trimmed) <= 80 {
				tokSet[trimmed] = true
			}
		}
		return true
	})
	return sortedBoolMapKeys(tokSet)
}

func buildProposedUnionSpec(role string, universalTokens []string) string {
	switch role {
	case "not_found_title_regex":
		return `(?i)(?:^|\b)(?:403|404|406|410|429|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|not\s+acceptable|error\s*40[34]|404\s+error\s+page|403\s+forbidden|403\s+error|forbidden|unauthorized|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked|unsuccessful)|could\s+not\s+be\s+satisfied|we\s+couldn'?t\s+find\s+that\s+page|we'?re\s+unable\s+to\s+find\s+the\s+page|missing\s+key|invalid\s+(?:api\s+)?key|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+(?:check|checkpoint)|vercel\s+security\s+checkpoint|verify\s+you\s+are\s+human|making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?|warning:\s*blocked|uh[- ]?oh!?)(?:\b|$)`
	case "maintenance_title_regex":
		return `(?i)(?:scheduled\s+maintenance|temporarily\s+(?:unavailable|down)|service\s+unavailable|site\s+(?:is\s+)?(?:under\s+)?maintenance|system\s+maintenance|under\s+maintenance|down\s+for\s+maintenance|502\s+bad\s+gateway|503\s+service)`
	case "error_title_regex":
		return `(?i)^(?:(?:(?:400|401|402|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|runtime\s+error|unexpected\s+error|error\s+page|404\s+error\s+page|(?:400|401|402|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|402|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`
	case "generic_title_regex":
		return `(?i)^\s*(?:loading(?:\.{0,3})?|please\s+wait(?:\.{0,3})?|redirecting(?:\.{0,3})?|just\s+a\s+moment(?:\.{0,3})?|home|welcome|search|index|untitled|sign\s*in|log\s*in|login)\s*[:.!]?\s*$  (+ per-adapter extraGenericTitles[])`
	case "login_title_regex":
		return `(?i)^(?:log\s*in|sign\s+in|login|member\s+login|account\s+login|web\s+login|sso\s+login|single\s+sign[- ]on|authentication\s+required)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`
	case "html_tag_strip_regex":
		return `Use linear stripTagsInlineLinear(s) / cleanPlainHTMLTextFullDocGo(s) (drop regex)`
	case "whitespace_collapse_regex":
		return `Use strings.Join(strings.Fields(s), " ") (drop regex)`
	case "iso_and_slash_date_regex":
		return `Shared parseNormalizedDate(s) supporting YYYY-MM-DD[THH:MM[:SS][Z|±HH:MM]], M/D/YYYY, and YYYYMMDD`
	case "price_and_currency_regex":
		return `Shared parseMoneyAmountAndISO4217(s) supporting symbol/ISO prefixes, comma thousands, and ^[A-Z]{3}$`
	case "html_table_and_link_regex":
		return `Shared ParseHTMLDoc / findAllOpenTagsLinearDeclHTML / extractJSONLDObjectsDeclHTML / extractNextDataJSON`
	default:
		if len(universalTokens) > 12 {
			universalTokens = universalTokens[:12]
		}
		return fmt.Sprintf("Unified helper covering %d canonical check tokens (e.g. %s)", len(universalTokens), strings.Join(universalTokens, ", "))
	}
}
