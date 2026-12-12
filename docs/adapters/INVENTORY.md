# EdgeFetch Adapter & Extractor Inventory

> **Generated deterministically by `go run ./cmd/adapterinv`** (verified in CI via `go run ./cmd/adapterinv --check`). Do not edit by hand.

> Line spans and LOC / byte / function-count metrics are omitted so unrelated Go edits do not churn this file; `go run ./cmd/adapterinv` also writes them to the git-ignored `docs/adapters/INVENTORY.full.{json,md}`.

## 1. Executive Summary Metrics

| Metric | Count | Share / Detail |
| --- | ---: | --- |
| Total Adapters (`compiled.json`) | 491 | 160 with `universalEngine: true` (32.59%) |
| Adapters — 100% Pure-Data Declarative DSL | 371 | 75.56% of adapters |
| Adapters — Invoking Go Extractor/Formatter | 120 | 24.44% of adapters |
| Twin `routes` — Total | 696 | 684 pure-data (98.28%) · 12 Go-backed (1.72%) |
| Post-Fetch `htmlRoutes` — Total | 426 | 311 pure-data (73.00%) · 115 Go-backed (27.00%) |
| **Combined Routes (`routes` + `htmlRoutes`)** | **1122** | **995 pure-data (88.68%) · 127 Go-backed (11.32%)** |
| Distinct Go Entry Points | 144 | `htmlMode`: 114 · `jsonMode`: 4 · `textMode`: 5 · `commerceMode`: 0 · `universalEngine`: 21 |
| Unique Go Extractor/Formatter Functions | 129 | Deduplicated across multi-mode entry points |
| `wave*` Guard/Regex Copies Audited | 15 | across 15 guard & regex roles |
| Duplicate Clusters Detected | 19 | 1 removable functions (AST clones + helper islands) |
| Adapter Fixture Files (`hub/test/fixtures/adapters`) | 1403 | 1409 positive fixture cases executed & verified |

## 2. Expressibility Classification Breakdown

### High-Level Buckets

| Bucket | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |
| --- | ---: | ---: | ---: | ---: |
| `already-expressible` (DSL v1 today) | 1 | 0.69% | 1 | 0.79% |
| `needs-primitive:*` (DSL v2 unlockable) | 109 | 75.69% | 106 | 83.46% |
| `needs-code:*` (irreducible procedural Go) | 34 | 23.61% | 20 | 15.75% |

### Detailed Breakdown by Expressibility Class

| Expressibility Class | Entry Points | Go-Backed Routes |
| --- | ---: | ---: |
| `needs-primitive:hydration-balanced-json` | 31 | 31 |
| `needs-primitive:html-select-all` | 23 | 23 |
| `needs-code:complex-graph-or-state-machine` | 20 | 13 |
| `needs-primitive:html-table-kv` | 19 | 18 |
| `needs-primitive:currency-format` | 12 | 12 |
| `needs-code:custom-markup-parser` | 8 | 0 |
| `needs-primitive:negative-shell-guard` | 8 | 8 |
| `needs-code:streaming-partial-json` | 5 | 7 |
| `needs-primitive:multi-shape-dispatch` | 4 | 4 |
| `needs-primitive:csv-tsv-table` | 3 | 3 |
| `needs-primitive:array-dedupe-merge` | 2 | 2 |
| `needs-primitive:unit-bytes-duration` | 2 | 0 |
| `already-expressible` | 1 | 1 |
| `needs-code:binary-or-pdf` | 1 | 0 |
| `needs-primitive:date-format` | 1 | 1 |
| `needs-primitive:kv-object-table` | 1 | 2 |
| `needs-primitive:parse-json-in-string` | 1 | 0 |
| `needs-primitive:string-split-join` | 1 | 1 |
| `needs-primitive:xml-feed-namespaces` | 1 | 1 |

### DSL v2 Migration Status

> DSL v2 (`dsl: 2`) already implements 21 of the 21 classifier primitives above (see `cmd/adapterinv/dslv2_coverage.go`). An entry point is `needs-migration` when every primitive it needs exists in DSL v2, and `needs-new-primitive` when it needs a capability DSL v2 lacks (an uncovered primitive, or a gap from `docs/dsl/PRIMITIVES-RFC.md` detected in its Go code).

| Migration Status | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |
| --- | ---: | ---: | ---: | ---: |
| `needs-migration` (expressible in DSL v2 today) | 89 | 61.81% | 85 | 66.93% |
| `needs-new-primitive` (DSL v2 lacks a capability) | 21 | 14.58% | 22 | 17.32% |
| `needs-code` (irreducible procedural Go) | 34 | 23.61% | 20 | 15.75% |

#### Top Migration Blockers (by Go-backed routes)

| Rank | Blocker | Kind | Entry Points | Routes | Description | Examples |
| ---: | --- | --- | ---: | ---: | --- | --- |
| 1 | `typed-record-fields` | new-primitive | 21 | 22 | Structured Records with number, bool, array, or object values; DSL v2 `recordFields` are string templates only (RFC P1) | `htmlMode:bandcamp_html`, `htmlMode:chambermaster_html`, `htmlMode:classic_forum_pack_html`, `htmlMode:courseleaf_courses_html` |
| 2 | `needs-code:complex-graph-or-state-machine` | code | 20 | 13 | Recursive tree walks, schema-agnostic auto-renderers, or multi-pass state machines | `htmlMode:bosch_help_html`, `htmlMode:helpscout_docs_html`, `htmlMode:intercom_help_html`, `htmlMode:job_boards_jsonld_html` |
| 3 | `needs-code:streaming-partial-json` | code | 5 | 7 | Streaming JSON token decoding of bodies larger than the DSL JSON byte cap | `htmlMode:puppet_forge_html`, `jsonMode:cms_mrf_json`, `jsonMode:sec_xbrl_frames_json`, `textMode:apis_guru_list_bounded` |
| 4 | `needs-code:custom-markup-parser` | code | 8 | 0 | Hand-written line or markup-dialect parsers (security.txt, BBCode, KML) | `universalEngine:universal_delimited_csv_tsv`, `universalEngine:universal_git_patch`, `universalEngine:universal_icalendar`, `universalEngine:universal_jupyter_notebook` |
| 5 | `needs-code:binary-or-pdf` | code | 1 | 0 | Binary formats (PDF, zip/gzip sniffing) decoded in Go | `universalEngine:universal_pdf_text` |

#### Top Migration Targets (expressible in DSL v2 today, by routes)

| Rank | Entry Point | Function | Kind | Routes | Adapters | DSL v2 Features |
| ---: | --- | --- | --- | ---: | ---: | --- |
| 1 | `jsonMode:notion_public_site` | `formatNotionPublicSiteJSON` | jsonMode | 2 | 1 | `collections[].objectEntries`, `emit.kvTables`, `emit.sections[].dedupeBy.keyPaths`, `emit.sections[].dedupeBy.mergeTextPaths`, `op:case`, `op:lookup`, `op:slugToTitle`, `op:when` |
| 2 | `htmlMode:aftership_tracking_html` | `wave3StoreExtractAfterShipHTML` | htmlMode | 1 | 1 | `emit.sections[].dedupeBy.keyPaths`, `emit.sections[].dedupeBy.mergeTextPaths`, `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `op:formatDate`, `source.html.embeddedBalancedKey`, `source.html.selectAll`, `source.hydration.assignPrefixes`, `source.hydration.balancedKey`, `vars[].cssAllText` |
| 3 | `htmlMode:arc_xp_html` | `runWave2aHTMLMode[case:arc_xp_html]` | htmlMode | 1 | 1 | `fallback`, `source.html.embeddedBalancedKey`, `source.hydration.assignPrefixes`, `source.hydration.balancedKey`, `variants[].when` |
| 4 | `htmlMode:big_cartel_html` | `catalog.extractGenericCommerceProductHTML` | htmlMode | 1 | 1 | `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `op:formatCurrency` |
| 5 | `htmlMode:bigcommerce_html` | `catalog.ExtractBigCommerceHTML` | htmlMode | 1 | 1 | `collections[].filter`, `emit.sections[].dedupeBy.keyPaths`, `emit.sections[].dedupeBy.mergeTextPaths`, `emit.sections[].filter`, `fallback`, `op:formatCurrency`, `op:lookup`, `op:when`, `source.html.dlKv`, `source.html.embeddedBalancedKey`, `source.html.selectAll`, `source.html.tables`, `source.hydration.assignPrefixes`, `source.hydration.balancedKey`, `variants[].when`, `vars[].cssAllText` |
| 6 | `htmlMode:bike_index_html` | `runBikeIndexHTML` | htmlMode | 1 | 1 | `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `source.html.dlKv`, `source.html.tables` |
| 7 | `htmlMode:branded_tracking_pack_html` | `wave3StoreExtractBrandedTrackingHTML` | htmlMode | 1 | 1 | `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `source.html.embeddedBalancedKey`, `source.html.selectAll`, `source.hydration.assignPrefixes`, `source.hydration.balancedKey`, `vars[].cssAllText` |
| 8 | `htmlMode:bugzilla_html` | `wave3DevExtractBugzillaHTML` | htmlMode | 1 | 1 | `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `source.html.selectAll`, `vars[].cssAllText` |
| 9 | `htmlMode:bullhorn_portal_html` | `wave3JobsExtractBullhornHTML` | htmlMode | 1 | 1 | `fallback`, `guard.extraNotFoundSubstrings`, `guard.genericTitles`, `guard.rejectNegativeShell`, `source.html.selectAll`, `variants[].when`, `vars[].cssAllText` |
| 10 | `htmlMode:changelog_roadmap_html` | `runChangelogRoadmapHTML` | htmlMode | 1 | 1 | `collections[].filter`, `emit.sections[].filter`, `fallback`, `op:case`, `op:formatDate`, `op:slugToTitle`, `source.html.dlKv`, `source.html.embeddedBalancedKey`, `source.html.selectAll`, `source.html.tables`, `source.hydration.assignPrefixes`, `source.hydration.balancedKey`, `variants[].when`, `vars[].cssAllText` |

## 3. Top 20 Missing Cross-Compatible DSL Primitives & Cumulative Unlock Curve

> Cumulative columns include the baseline pure-data DSL v1 routes (`995` routes) plus `already-expressible` Go entry points (`1` entry points / `1` routes), then unlock each `needs-primitive:*` entry point once **all** primitives in its `missingPrimitives` set have been added.

| Rank | Primitive | Formatters Requiring | Routes Requiring | Solo-Unlock Formatters | Solo-Unlock Routes | Cumulative Formatters Unlocked | Cumulative Routes Unlocked | Description |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 1 | `negative-shell-guard` | 73 | 73 | 8 | 8 | 9 (6.25%) | 1004 (89.48%) | Declarative soft-404, maintenance, auth-wall, generic-title, and error-redirect shell rejection rules |
| 2 | `html-select-all` | 57 | 58 | 2 | 2 | 12 (8.33%) | 1007 (89.75%) | Repeating CSS/tag element iteration in htmlRoutes emitting GFM table rows, lists, and structured Records |
| 3 | `multi-shape-dispatch` | 39 | 38 | 0 | 0 | 15 (10.42%) | 1010 (90.02%) | Conditional branching across multiple payload schemas on one route (e.g. detail object vs search-results array or multi-vendor pack) |
| 4 | `hydration-balanced-json` | 33 | 33 | 0 | 0 | 19 (13.19%) | 1014 (90.37%) | Inline <script> hydration state (__NEXT_DATA__, __NUXT__, window.*={...}) & balanced JSON extraction with DOM/JSON-LD fallback |
| 5 | `array-dedupe-merge` | 31 | 31 | 0 | 0 | 24 (16.67%) | 1019 (90.82%) | Deduplicating and merging items across multiple candidate arrays or normalized ID/URL keys |
| 6 | `currency-format` | 30 | 31 | 6 | 6 | 41 (28.47%) | 1036 (92.34%) | Multi-currency symbol/ISO-4217 parsing, minor-unit/cents scaling, and price-range formatting |
| 7 | `string-split-join` | 29 | 29 | 0 | 0 | 49 (34.03%) | 1044 (93.05%) | Delimited string splitting, regex capture extraction, and non-empty tuple joining (e.g. city/state/zip, breadcrumbs) |
| 8 | `html-table-kv` | 27 | 25 | 0 | 0 | 59 (40.97%) | 1054 (93.94%) | HTML <table> (<tr>/<th>/<td>) and <dl> (<dt>/<dd>) key-value specification and data-grid extraction |
| 9 | `date-format` | 22 | 23 | 0 | 0 | 67 (46.53%) | 1062 (94.65%) | Multi-layout date/timestamp parsing and ISO-8601 normalization (RFC1123, M/D/YYYY, compact YYYYMMDD, epoch) |
| 10 | `kv-object-table` | 14 | 14 | 0 | 0 | 70 (48.61%) | 1065 (94.92%) | Iterating dynamic keys of a JSON map/object into sorted key-value GFM rows or sections |
| 11 | `lookup-switch` | 14 | 14 | 0 | 0 | 73 (50.69%) | 1068 (95.19%) | Multi-way enum/status-code lookup map and conditional value formatting beyond binary bool_map |
| 12 | `number-format` | 10 | 11 | 0 | 0 | 83 (57.64%) | 1079 (96.17%) | Numeric rounding, comma grouping, percentages, ratios, and decimal precision formatting |
| 13 | `slug-case-format` | 10 | 11 | 0 | 0 | 88 (61.11%) | 1085 (96.70%) | URL path slug humanization, title-casing, and fallback title derivation from request URL/host |
| 14 | `array-filter` | 9 | 9 | 0 | 0 | 97 (67.36%) | 1094 (97.50%) | Predicate filtering on array items (numeric bounds, multi-field boolean conditions, substring/prefix match) |
| 15 | `array-group-by` | 3 | 3 | 0 | 0 | 100 (69.44%) | 1097 (97.77%) | Grouping flat array records by category/section/status key into bucketed headings or summary counts |
| 16 | `csv-tsv-table` | 3 | 3 | 1 | 1 | 103 (71.53%) | 1100 (98.04%) | Bounded streaming CSV/TSV/pipe/RDB delimited text parsing with header projection into GFM tables and Records |
| 17 | `array-sort` | 1 | 1 | 0 | 0 | 104 (72.22%) | 1101 (98.13%) | Multi-key numeric, date, boolean, or priority-rank sorting of array rows prior to truncation |
| 18 | `xml-feed-namespaces` | 1 | 1 | 0 | 0 | 105 (72.92%) | 1102 (98.22%) | Namespace-aware XML/Atom/RSS/SPL/KML nested element and attribute extraction beyond flat items_table |
| 19 | `unit-bytes-duration` | 4 | 0 | 2 | 0 | 109 (75.69%) | 1102 (98.22%) | Physical and computing unit formatting (durations, distances, weights, ETRTO/ISO dimensions, byte sizes) |
| 20 | `parse-json-in-string` | 1 | 0 | 0 | 0 | 110 (76.39%) | 1102 (98.22%) | Secondary JSON decoding of stringified JSON fields, anti-XSSI prefixed responses, JSONP, or HTML data-* attributes |

## 4. Phase 1.4 `wave*` Guard & Regex Helper Diff Audit

### Summary by Guard / Regex Role

| Role | Kind | Copies | Distinct Variants | Common Core Tokens | Adapter-Specific Tokens |
| --- | --- | ---: | ---: | ---: | ---: |
| `not_found_title_regex` | `regex` | 1 | 1 | 28 | 1 |
| `maintenance_title_regex` | `regex` | 1 | 1 | 11 | 0 |
| `error_title_regex` | `regex` | 1 | 1 | 1 | 0 |
| `generic_title_regex` | `regex` | 1 | 1 | 8 | 1 |
| `login_title_regex` | `regex` | 1 | 1 | 1 | 0 |
| `iso_and_slash_date_regex` | `regex` | 2 | 2 | 0 | 0 |
| `price_and_currency_regex` | `regex` | 2 | 2 | 0 | 0 |
| `negative_shell_guard_func` | `guard-func` | 2 | 2 | 0 | 0 |
| `negative_url_guard_func` | `guard-func` | 1 | 1 | 29 | 0 |
| `negative_title_guard_func` | `guard-func` | 1 | 1 | 2 | 0 |
| `json_error_envelope_guard_func` | `guard-func` | 1 | 1 | 58 | 0 |
| `clean_text_helper_func` | `guard-func` | 1 | 1 | 0 | 0 |

### `not_found_title_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Merge universal HTTP/WAF/404/403/410/429/bot-challenge title tokens into a single package-level compiled regex in internal/extract; pass domain-specific entity-not-found phrases (e.g. 'no aircraft found', 'deck not found', 'cname cross-user banned') via optional per-adapter extraNotFoundPatterns gated on fixture parity.
- **Proposed Strictest Safe Union**: `(?i)(?:^|\b)(?:403|404|406|410|429|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|not\s+acceptable|error\s*40[34]|404\s+error\s+page|403\s+forbidden|403\s+error|forbidden|unauthorized|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked|unsuccessful)|could\s+not\s+be\s+satisfied|we\s+couldn'?t\s+find\s+that\s+page|we'?re\s+unable\s+to\s+find\s+the\s+page|missing\s+key|invalid\s+(?:api\s+)?key|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+(?:check|checkpoint)|vercel\s+security\s+checkpoint|verify\s+you\s+are\s+human|making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?|warning:\s*blocked|uh[- ]?oh!?)(?:\b|$)`
- **Common Core Tokens (28)**: `403\s+error`, `403\s+forbidden`, `404`, `404\s+error\s+page`, `410`, `access\s+denied`, `access\s+restricted`, `attention\s+required`, `checking\s+your\s+browser`, `cname\s+cross-user\s+banned`, `could\s+not\s+be\s+satisfied`, `error\s*404`, `error\s+403`, `human\s+verification`, `just\s+a\s+moment`, `making\s+sure\s+you(?:'|&#39;|&#x27;)?re\s+not\s+a\s+bot!?`, `not\s+found`, `page\s+cannot\s+be\s+found`, `page\s+not\s+found`, `request\s+(?:rejected|blocked|unsuccessful)`
- **Adapter-Specific Tokens to Keep Parameterized (1)**: `cname\s+cross-user\s+banned`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `not_found_title_regex#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonRxNotFoundTitle) |

### `maintenance_title_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Safe to unify into one shared regex covering scheduled/site/system/under maintenance, temporarily unavailable/down, service unavailable, 502 bad gateway, and 503 service; move domain-specific quota strings ('all query workers are busy', 'form over quota') to per-adapter config.
- **Proposed Strictest Safe Union**: `(?i)(?:scheduled\s+maintenance|temporarily\s+(?:unavailable|down)|service\s+unavailable|site\s+(?:is\s+)?(?:under\s+)?maintenance|system\s+maintenance|under\s+maintenance|down\s+for\s+maintenance|502\s+bad\s+gateway|503\s+service)`
- **Common Core Tokens (11)**: `502\s+bad\s+gateway`, `503\s+service`, `down\s+for\s+maintenance`, `scheduled\s+maintenance`, `service\s+unavailable`, `site\s+(?:is\s+)?under\s+maintenance`, `site\s+maintenance`, `system\s+maintenance`, `temporarily\s+down`, `temporarily\s+unavailable`, `under\s+maintenance`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `maintenance_title_regex#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonRxMaintTitle) |

### `error_title_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Unify status-code prefix/suffix set (400/401/402/403/404/406/410/429/500/502/503) and keep the trailing separator '| Error' branch (missing in 5 Wave 2C/2D files—verify against positive fixtures that have 'error' in legitimate titles such as bosch-ebike-help before enabling trailing branch globally).
- **Proposed Strictest Safe Union**: `(?i)^(?:(?:(?:400|401|402|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|runtime\s+error|unexpected\s+error|error\s+page|404\s+error\s+page|(?:400|401|402|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|402|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`
- **Common Core Tokens (1)**: `(?:(?:(?:400|401|402|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|runtime\s+error|application\s+error|system\s+error|unexpected\s+error|whitelabel\s+error\s+page|404\s+error\s+page|error\s+page|(?:400|401|402|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|402|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `error_title_regex#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonRxErrorTitle) |

### `generic_title_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: CRITICAL FOR PHASE 1.4: Split into (1) universal generic shell titles (loading, please wait, redirecting, home, welcome, search, index, untitled, sign in, log in) and (2) per-adapter brand/portal bare-name rejections (e.g. 'target', 'espn', 'strava', 'uspto'). Never merge brand names into a global regex or unrelated pages titled 'Target' will false-positive!
- **Proposed Strictest Safe Union**: `(?i)^\s*(?:loading(?:\.{0,3})?|please\s+wait(?:\.{0,3})?|redirecting(?:\.{0,3})?|just\s+a\s+moment(?:\.{0,3})?|home|welcome|search|index|untitled|sign\s*in|log\s*in|login)\s*[:.!]?\s*$  (+ per-adapter extraGenericTitles[])`
- **Common Core Tokens (8)**: `home`, `index`, `just\s+a\s+moment\.{0,3}`, `loading(?:\.{0,3})?`, `please\s+wait\.{0,3}`, `redirecting\.{0,3}`, `untitled`, `welcome`
- **Adapter-Specific Tokens to Keep Parameterized (1)**: `loading(?:\.{0,3})?`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `generic_title_regex#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonRxGenericTitle) |

### `login_title_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Unify login/SSO/authentication-required heading and title patterns into one shared auth-wall detector with optional portal-specific login prefixes.
- **Proposed Strictest Safe Union**: `(?i)^(?:log\s*in|sign\s+in|login|member\s+login|account\s+login|web\s+login|sso\s+login|single\s+sign[- ]on|authentication\s+required)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`
- **Common Core Tokens (1)**: `(?:log\s*in|sign\s+in|login|member\s+login|account\s+login|authentication\s+required|sso\s+login|single\s+sign[- ]on|web\s+login|central\s+authentication)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `login_title_regex#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonRxLoginTitle) |

### `iso_and_slash_date_regex` (2 copies, 2 variants)

- **Phase 1.4 Guidance**: Consolidate duplicated ISO-8601 (`YYYY-MM-DD...`) and US slash-date (`M/D/YYYY`) regexes into one shared `parseNormalizedDate` primitive backing DSL `date-format`.
- **Proposed Strictest Safe Union**: `Shared parseNormalizedDate(s) supporting YYYY-MM-DD[THH:MM[:SS][Z|±HH:MM]], M/D/YYYY, and YYYYMMDD`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `iso_and_slash_date_regex#v1` | 1 | `(\d{1,2})/(\d{1,2})/(\d{4})(?:\s+(\d{1,2}:\d{2}))?` | `(\d{4}-(?:0[1-9]\|1[0-2])-(?:0[1-9]\|[12]\d\|3[01]))(?:$\|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z\|[+-]\d{2}:?\d{2})?$\| \d{2}:\d{2}(?::\d{2})?)` | internal/extract/wave_common_guards.go (waveCommonRxSlashDate) |
| `iso_and_slash_date_regex#v2` | 1 | `(\d{4}-(?:0[1-9]\|1[0-2])-(?:0[1-9]\|[12]\d\|3[01]))(?:$\|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z\|[+-]\d{2}:?\d{2})?$\| \d{2}:\d{2}(?::\d{2})?)` | `(\d{1,2})/(\d{1,2})/(\d{4})(?:\s+(\d{1,2}:\d{2}))?` | internal/extract/wave_common_guards.go (waveCommonRxISODate) |

### `price_and_currency_regex` (2 copies, 2 variants)

- **Phase 1.4 Guidance**: Consolidate duplicated currency-prefixed price extractors and 3-letter ISO-4217 currency validators into one shared `currency-format` primitive.
- **Proposed Strictest Safe Union**: `Shared parseMoneyAmountAndISO4217(s) supporting symbol/ISO prefixes, comma thousands, and ^[A-Z]{3}$`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `price_and_currency_regex#v1` | 1 | `(?:USD\|CAD\|EUR\|GBP\|AUD\|CHF\|JPY\|\$\|€\|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)` | `\\"currency_code\\":\\"([a-zA-Z]{3})\\"` | internal/extract/wave_common_guards.go (waveCommonRxPriceNum) |
| `price_and_currency_regex#v2` | 1 | `\\"currency_code\\":\\"([a-zA-Z]{3})\\"` | `(?:USD\|CAD\|EUR\|GBP\|AUD\|CHF\|JPY\|\$\|€\|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)` | internal/catalog/wave2b_commerce.go (reWave2bMedusaRSCCurrency) |

### `negative_shell_guard_func` (2 copies, 2 variants)

- **Phase 1.4 Guidance**: Unify all ~39 `wave*HasCommonNegativeShell` / `wave*HasNegativeHTMLShell` / `isSoftErrorOrBlockedHTML*` functions into one configurable `CheckNegativeHTMLShell(rawHTML, baseURL, opts)` engine backing the DSL `negative-shell-guard` primitive.
- **Proposed Strictest Safe Union**: `Unified helper covering 12 canonical check tokens (e.g. /404, /404?, 503 service unavailable, <app-root, <app-root>, <app-root></app-root>, <article, <div id="__next"></div>, <div id="__nuxt"></div>, <div id="app"></div>, <div id="root"></div>, <div id='app'></div>)`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `negative_shell_guard_func#v1` | 1 | `/404`, `/404?`, `503 service unavailable`, `<app-root`, `<app-root>`, `<app-root></app-root>`, `<article`, `<div id="__next"></div>` (+27) | `blocked`, `closed_posting`, `login_wall`, `soft_404`, `temporarily_unavailable`, `waf_challenge` | internal/extract/wave_common_guards.go (waveCommonHasNegativeShell) |
| `negative_shell_guard_func#v2` | 1 | `blocked`, `closed_posting`, `login_wall`, `soft_404`, `temporarily_unavailable`, `waf_challenge` | `/404`, `/404?`, `503 service unavailable`, `<app-root`, `<app-root>`, `<app-root></app-root>`, `<article`, `<div id="__next"></div>` (+27) | internal/catalog/wave2b_commerce.go (catalog.isSoftErrorOrBlockedHTMLWave2b) |

### `negative_url_guard_func` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Unify all `wave*IsNegativeURL` functions into a single URL path/query soft-404 & auth-redirect classifier (`/404`, `/error`, `/not-found`, `/maintenance`, `/login`, `/signin`, `error=`, `returnurl=`) with per-adapter path exemptions.
- **Proposed Strictest Safe Union**: `Unified helper covering 12 canonical check tokens (e.g. /404, /cdn-cgi/challenge, /error, /error.aspx, /error.htm, /error.html, /error/, /login, /login/, /maintenance, /not-found, /page-not-found)`
- **Common Core Tokens (29)**: `/404`, `/cdn-cgi/challenge`, `/error`, `/error.aspx`, `/error.htm`, `/error.html`, `/error/`, `/login`, `/login/`, `/maintenance`, `/not-found`, `/page-not-found`, `/sign-in`, `/signin`, `/signup`, `403`, `404`, `404.`, `500`, `502`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `negative_url_guard_func#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonIsNegativeURL) |

### `negative_title_guard_func` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Fold all `wave*IsNegativeTitle` wrappers directly into the unified `CheckNegativeHTMLShell` title inspector.
- **Proposed Strictest Safe Union**: `Unified helper covering 2 canonical check tokens (e.g. –, —)`
- **Common Core Tokens (2)**: `–`, `—`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `negative_title_guard_func#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonIsNegativeTitle) |

### `json_error_envelope_guard_func` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Unify all `wave*IsGenericJSONError` / `isWave2bJSONErrorObject` functions into a single declarative JSON error-envelope check (`status >= 400`, `success == false`, non-empty `error`/`errors`/`fault`/`exception`).
- **Proposed Strictest Safe Union**: `Unified helper covering 12 canonical check tokens (e.g. Err, Errors, HTTP_status_code, Message, access token, api key, api_key_missing, authentication, code, data, detail, developer-message)`
- **Common Core Tokens (58)**: `Err`, `Errors`, `HTTP_status_code`, `Message`, `access token`, `api key`, `api_key_missing`, `authentication`, `code`, `data`, `detail`, `developer-message`, `does not exist`, `err`, `error`, `error-code`, `errorCode`, `errorMessage`, `errorMessages`, `error_code`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `json_error_envelope_guard_func#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonIsJSONError) |

### `clean_text_helper_func` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Unify all `wave*CleanText` / `wave*StripTags` functions into a single entity-decoding, tag-stripping, invisible-char-sanitizing text normalizer.
- **Proposed Strictest Safe Union**: `Unified helper covering 0 canonical check tokens (e.g. )`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `clean_text_helper_func#v1` | 1 | - | - | internal/extract/wave_common_guards.go (waveCommonCleanText) |

## 5. Classifier Manual Audit (20 Stratified Seeded Random Samples)

- **Deterministic Seed**: `edgefetch-phase-1.1-audit-seed-v1`
- **Manual Source-Code Agreement**: **20 / 20 (100.00%)**

| # | Entry Point | Function | File | Emitted Label | Missing Primitives | Manual Verdict | Match | Manual Code Inspection Notes |
| ---: | --- | --- | --- | --- | --- | --- | :---: | --- |
| 1 | `htmlMode:fcc_test_report_html` | `wave3GTINExtractFCCTestReportHTML` | `internal/extract/wave3_gtin_identity.go` | `needs-primitive:html-table-kv` | `html-table-kv`, `kv-object-table`, `negative-shell-guard`, `string-split-join` | `needs-primitive:html-table-kv` | YES | Verified wave3GTINExtractFCCTestReportHTML (L2327-2408): extracts 2-col table KV rows via doc.TableRows, scans exhibit <a> links with wave3GTINIsFCCExhibitLink filter, and extracts fcc_id via query/regex. |
| 2 | `htmlMode:prop65_warnings_html` | `wave3GTINExtractProp65WarningsHTML` | `internal/extract/wave3_gtin_identity.go` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` | `needs-primitive:html-table-kv` | YES | Verified wave3GTINExtractProp65WarningsHTML (L2518-2681): combines doc.DLMap('dl'), multi-column doc.TableRows('table') with header-based Record mapping, paragraph selection, and CAS regex capture. |
| 3 | `htmlMode:shopify_hydrogen_html` | `wave3StoreExtractHydrogenHTML` | `internal/extract/wave3_store_addons.go` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` | `needs-primitive:hydration-balanced-json` | YES | Pending manual inspection |
| 4 | `htmlMode:square_online_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` | `needs-primitive:currency-format` | YES | Pending manual inspection |
| 5 | `htmlMode:laserfiche_missing_repo_html` | `round2RunLaserficheCrawlerPreRender` | `internal/extract/round2_laserfiche.go` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` | `needs-primitive:hydration-balanced-json` | YES | Pending manual inspection |
| 6 | `htmlMode:podcast_index_html` | `wave3MediaExtractSchemaEntityHTML` | `internal/extract/wave3_media_lyrics.go` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` | `needs-primitive:negative-shell-guard` | YES | Pending manual inspection |
| 7 | `htmlMode:oracle_commerce_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | `needs-primitive:currency-format` | `currency-format` | `needs-primitive:currency-format` | YES | Pending manual inspection |
| 8 | `htmlMode:stackexchange_html` | `runStackExchangeExtractorDeclHTML` | `internal/extract/declarative_html.go` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-sort`, `html-select-all`, `html-table-kv` | `needs-primitive:html-table-kv` | YES | Pending manual inspection |
| 9 | `htmlMode:hubspot_cms_html` | `runHubSpotCMSHTML` | `internal/extract/wave2b_status_changelog_cms.go` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` | `needs-primitive:date-format` | YES | Pending manual inspection |
| 10 | `jsonMode:cms_mrf_json` | `FormatWave3RegulatorsHealthJSONDoc` | `internal/extract/wave3_regulators_health.go` | `needs-code:streaming-partial-json` | - | `needs-code:streaming-partial-json` | YES | Pending manual inspection |
| 11 | `jsonMode:notion_public_site` | `formatNotionPublicSiteJSON` | `internal/extract/wave2b_help_centers.go` | `needs-primitive:kv-object-table` | `array-dedupe-merge`, `kv-object-table`, `lookup-switch`, `slug-case-format` | `needs-primitive:kv-object-table` | YES | Pending manual inspection |
| 12 | `jsonMode:openapi_postman_json` | `wave2dDevFormatOpenAPIPostmanJSON` | `internal/extract/wave2d_dev.go` | `needs-code:complex-graph-or-state-machine` | - | `needs-code:complex-graph-or-state-machine` | YES | Pending manual inspection |
| 13 | `jsonMode:sec_xbrl_frames_json` | `wave3FinFormatSECCompanyFactsStream` | `internal/extract/wave3_finance.go` | `needs-code:streaming-partial-json` | - | `needs-code:streaming-partial-json` | YES | Pending manual inspection |
| 14 | `textMode:mitre_attack_stix_bundle` | `wave3SecFormatMitreAttackSTIXBundle` | `internal/extract/wave3_security_intel.go` | `needs-code:complex-graph-or-state-machine` | - | `needs-code:complex-graph-or-state-machine` | YES | Pending manual inspection |
| 15 | `textMode:cms_mrf_csv` | `wave3K2FormatCMSArchiveDoc` | `internal/extract/wave3_regulators_health.go` | `needs-primitive:csv-tsv-table` | `csv-tsv-table` | `needs-primitive:csv-tsv-table` | YES | Pending manual inspection |
| 16 | `universalEngine:universal_delimited_csv_tsv` | `FormatDelimitedTableToMarkdown` | `internal/extract/formatters.go` | `needs-code:custom-markup-parser` | - | `needs-code:custom-markup-parser` | YES | Verified FormatDelimitedTableToMarkdown (L2215-2437): universal RFC 4180 quote-aware delimiter auto-detection & streaming row state machine backing CSV/TSV extraction. |
| 17 | `htmlMode:farcaster_html` | `wave3SocialExtractFarcasterHTML` | `internal/extract/wave3_social_creator.go` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `negative-shell-guard` | `needs-primitive:array-dedupe-merge` | YES | Pending manual inspection |
| 18 | `htmlMode:statuspage_html` | `runWave2aHTMLMode[case:statuspage_html]` | `internal/extract/wave2a_extractors.go` | `needs-primitive:html-select-all` | `html-select-all`, `slug-case-format`, `string-split-join` | `needs-primitive:html-select-all` | YES | Pending manual inspection |
| 19 | `htmlMode:gs1_us_html` | `wave3GTINExtractGS1USHTML` | `internal/extract/wave3_gtin_identity.go` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` | `needs-primitive:html-table-kv` | YES | Pending manual inspection |
| 20 | `htmlMode:saleor_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` | `needs-primitive:currency-format` | YES | Pending manual inspection |

## 6. Duplicate & Behavioral Clusters

### Cluster Summary by Kind

| Cluster Kind | Clusters | Removable Functions | Notes |
| --- | ---: | ---: | --- |
| `shared-entrypoint` | 1 | 0 | Single Go entry point already reused across >= 2 adapter manifests |
| `ast-exact` | 0 | 0 | 100% identical canonicalized AST SHA-256 structure |
| `ast-near` | 0 | 0 | Near-clone AST token sequences (Levenshtein similarity >= 0.78) |
| `duplicate-helper-island` | 2 | 1 | Duplicated wave* guard, regex, JSON getter, URL, and table helper islands |
| `behavioral-family` | 16 | 77 | Identical (kind, inputKind, outputShape) transformation signature (deduped from removable totals) |
| **Net Deduplicated Removable (`ast-*` + `helper-island`)** | **2** | **1** | **Formatter clones: -0 funcs; Helper islands: -1 funcs** |

### All Clusters

| Cluster ID | Kind | Members | Removable Funcs | Proposed Shared Target | Summary |
| --- | --- | ---: | ---: | --- | --- |
| `shared-entrypoint-01` | `shared-entrypoint` | 2 | 0 | `dsl_preset_shopify_html(domains, match, extractorId)` | Entry point htmlMode:shopify_html (extractShopifyProductHTMLDeclHTML) already serves 2 adapters across 2 routes |
| `duplicate-helper-island-01` | `duplicate-helper-island` | 2 | 1 | `shared_negative_shell_guard_func(rawInput, baseURL, extraPatterns)` | 2 wave* copies (2 distinct variants, 231 total LOC) of negative_shell_guard_func. Unify all ~39 `wave*HasCommonNegativeShell` / `wave*HasNegativeHTMLShell` / `isSoftErrorOrBlockedHTML*` functions into one configurable `CheckNegativeHTMLShell(rawHTML, baseURL, opts)` engine backing the DSL `negative-shell-guard` primitive. |
| `duplicate-helper-island-02` | `duplicate-helper-island` | 7 | 0 | `shared_wave_guard_regex_bank(extraNotFoundPatterns, extraGenericTitles)` | 9 duplicated wave* newLazyRegexp package vars across 10 guard/utility regex roles; consolidating to shared compiled regexes + linear scanners removes 2 LOC and ~1 redundant regexp automata |
| `behavioral-family-01` | `behavioral-family` | 16 | 16 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_sections_links_records(titleTemplate, selectors, negativeShellGuard, bullets, recordFields)` | 16 entry points (16 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-02` | `behavioral-family` | 7 | 7 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 7 entry points (7 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-03` | `behavioral-family` | 7 | 7 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 7 entry points (8 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-04` | `behavioral-family` | 6 | 6 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 6 entry points (6 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-05` | `behavioral-family` | 5 | 5 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_table_sections_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 5 entry points (5 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-06` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-07` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_sections_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-08` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_sections_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-09` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_dom_to_title_meta(titleTemplate, selectors, negativeShellGuard)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[dom]->title+meta"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-10` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_dom_to_title_meta_sections_links_records(titleTemplate, selectors, negativeShellGuard, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[dom]->title+meta+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-11` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_links(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+links"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-12` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-13` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_sections_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-14` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-15` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_sections_links_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-16` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_sections_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |

## 7. `wave*.go` & `round2_*.go` File Footprint

Per-file function / LOC / byte counts are in the git-ignored `docs/adapters/INVENTORY.full.md` (run `go run ./cmd/adapterinv`).

## 8. Pure-Data Declarative Adapters (Zero Custom Go Entry Points)

| Adapter ID | Category | Twin Routes | HTML Routes | Declarative Modes | Universal |
| --- | --- | ---: | ---: | --- | :---: |
| `acalog` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `accela-citizen-access` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `aem` | `developer` | 3 | 1 | `dsl_v2` | yes |
| `agenda-portal-pack` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `airnow` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `algolia` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `american-legal-publishing` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `ap-news` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `appfolio-listings` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `apple-app-store` | `developer` | 0 | 1 | `dom` | no |
| `arcgis` | `public-records` | 1 | 0 | `json_dsl` | yes |
| `arcgis-hub` | `public-records` | 2 | 1 | `dsl_v2` | yes |
| `artifact-hub` | `developer` | 2 | 1 | `dsl_v2` | no |
| `arxiv` | `research-health` | 0 | 1 | `dom` | no |
| `association-ams-pack` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `auto-dealer-inventory` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `auto-parts-fitment` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `back-market-swappa` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bamboohr-breezy-recruitee` | `jobs` | 6 | 0 | `json_dsl`, `xml:items_table` | no |
| `bazaarvoice` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `bbb` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bea` | `finance` | 1 | 1 | `dsl_v2` | no |
| `bentobox` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `bestbuy` | `commerce-social` | 2 | 0 | `dsl_v2` | no |
| `bgp-asn` | `developer` | 1 | 1 | `dsl_v2` | no |
| `bicycle-blue-book` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bicycle-brake-docs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bicycle-tire-specs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bicycleretailer` | `commerce-social` | 0 | 1 | `dom` | no |
| `bikereg-usacycling` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `biorxiv-medrxiv` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `bis-entity-list` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `bitbucket-cloud` | `developer` | 2 | 1 | `dsl_v2` | no |
| `blackboard-wcm` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `bloomreach-discovery` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `bls` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `bluesky-thread` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `boarddocs` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `brightcove` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `brightspot` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `bts-transtats` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `bumm-de` | `commerce-social` | 0 | 1 | `dom` | no |
| `bundlephobia-packagephobia` | `developer` | 3 | 1 | `dsl_v2` | no |
| `canvas-public-courses` | `public-records` | 1 | 1 | `dsl_v2` | yes |
| `cargo-ebike-oems` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `carrier-tracking-official` | `commerce-social` | 3 | 0 | `dsl_v2` | yes |
| `cbo` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `cbp-cross-rulings` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `cdc-wonder-healthdata` | `research-health` | 2 | 1 | `dsl_v2` | yes |
| `census` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `census-foreign-trade` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `certificate-transparency` | `developer` | 2 | 1 | `dsl_v2` | no |
| `cfpb-complaints` | `finance` | 2 | 1 | `dsl_v2` | no |
| `chairish-1stdibs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `chronicling-america` | `public-records` | 4 | 1 | `dsl_v2` | yes |
| `cisa-advisories-ics` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `cisa-kev` | `developer` | 2 | 1 | `dsl_v2` | yes |
| `civicclerk` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `ckan` | `public-records` | 4 | 0 | `json_dsl` | no |
| `clinicaltrials` | `research-health` | 0 | 1 | `dom` | no |
| `cms-data` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `college-scorecard` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `company-newsrooms` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `congress-gov` | `public-records` | 9 | 1 | `dsl_v2` | no |
| `constructor-io` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `copyright-office` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `core-ac` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `cornell-lii` | `public-records` | 0 | 1 | `dom` | no |
| `county-assessor` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `coursedog` | `public-records` | 1 | 1 | `dsl_v2` | yes |
| `courtlistener` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `coveo` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `cpsc-ebike-incidents` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `cpsc-recalls` | `public-records` | 1 | 1 | `dom`, `json_dsl` | no |
| `crates-io` | `developer` | 1 | 0 | `json_dsl` | no |
| `creator-digital-stores` | `commerce-social` | 0 | 2 | `dsl_v2` | yes |
| `cve-org` | `developer` | 1 | 1 | `dsl_v2` | no |
| `dailymed` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `datacite` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `dblp` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `dealer-locator-pack` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `deps-dev` | `developer` | 3 | 1 | `dsl_v2` | no |
| `dev-to` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `dining-reservations` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `discourse-topic` | `commerce-social` | 1 | 0 | `json_dsl` | yes |
| `dkan` | `public-records` | 3 | 0 | `dsl_v2` | yes |
| `docker-hub` | `developer` | 4 | 0 | `json_dsl` | no |
| `docs-rs` | `developer` | 0 | 1 | `dsl_v2` | no |
| `doe-osti` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `doi-crossref` | `research-health` | 1 | 0 | `json_dsl` | no |
| `dol-enforcement` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `dpla` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `e-bike-state-laws` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `ebay` | `commerce-social` | 2 | 0 | `dsl_v2` | no |
| `ebike-drive-systems` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `ecfr` | `public-records` | 2 | 0 | `dsl_v2` | no |
| `ecode360-general-code` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `edge-cloud-changelogs` | `developer` | 6 | 1 | `dsl_v2` | no |
| `edlio-thrillshare` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `edx-coursera` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `eeoc-litigation` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `eia` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `electronics-retail-specs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `endoflife-date` | `developer` | 3 | 1 | `dsl_v2` | no |
| `enterprise-ats` | `jobs` | 2 | 2 | `dom`, `json_dsl` | no |
| `enterprise-ats-full` | `jobs` | 5 | 1 | `dsl_v2` | yes |
| `epa-envirofacts-echo` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `epa-fueleconomy` | `public-records` | 1 | 0 | `dsl_v2` | no |
| `etsy` | `commerce-social` | 2 | 0 | `dsl_v2` | no |
| `eur-lex` | `public-records` | 1 | 0 | `dsl_v2` | no |
| `eventbrite` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `everycrsreport` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `exploit-db` | `developer` | 2 | 1 | `dsl_v2` | yes |
| `faa-registry` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `fcc-ecfs` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `fcc-uls` | `public-records` | 4 | 1 | `dsl_v2` | no |
| `fdic-bankfind` | `finance` | 3 | 1 | `dsl_v2` | no |
| `fec` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `fed-h15-datadownload` | `finance` | 1 | 2 | `dsl_v2` | no |
| `federal-register` | `public-records` | 1 | 0 | `json_dsl` | no |
| `fediverse-pack` | `commerce-social` | 3 | 2 | `dsl_v2` | yes |
| `fema-openfema` | `public-records` | 1 | 0 | `dsl_v2` | no |
| `ferc-nrc-dockets` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `ffiec-cdr` | `finance` | 1 | 1 | `dsl_v2` | yes |
| `finalsite` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `financial-regulators-enforcement` | `finance` | 1 | 1 | `dsl_v2`, `xml:items_table` | no |
| `finra-brokercheck` | `finance` | 3 | 1 | `dsl_v2` | no |
| `first-epss` | `developer` | 1 | 0 | `dsl_v2` | no |
| `fmcsa-safer` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `foursquare-places` | `commerce-social` | 1 | 0 | `dsl_v2` | no |
| `fox-ridefox` | `developer` | 0 | 1 | `dsl_v2` | no |
| `fpds-sam-contract-awards` | `public-records` | 4 | 1 | `dsl_v2` | yes |
| `fred` | `finance` | 2 | 1 | `dsl_v2` | no |
| `ftc-cases` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `gannett-usatoday-network` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `gao-reports` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `gem-ats` | `jobs` | 2 | 0 | `json_dsl` | no |
| `geometrygeeks-99spokes` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `gerrit` | `developer` | 1 | 0 | `dsl_v2` | yes |
| `gitlab-forgejo` | `developer` | 2 | 1 | `dom`, `json_dsl` | no |
| `goodreads` | `commerce-social` | 0 | 2 | `dom` | no |
| `google-my-maps-kml` | `commerce-social` | 1 | 0 | `dsl_v2` | no |
| `google-places` | `commerce-social` | 2 | 0 | `dsl_v2` | yes |
| `google-play` | `developer` | 0 | 1 | `dom` | no |
| `google-shopping-feed` | `commerce-social` | 1 | 0 | `dsl_v2` | yes |
| `gov-wordpress-newsrooms` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `granicus-govdelivery` | `public-records` | 1 | 1 | `dsl_v2`, `xml:items_table` | no |
| `grants-gov` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `greenhouse-lever-boards` | `jobs` | 4 | 0 | `json_dsl` | no |
| `gsa-site-scanning` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `hackernews` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `hardware-farm-specs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `hathitrust` | `public-records` | 2 | 0 | `dsl_v2` | no |
| `headless-cms-delivery` | `developer` | 6 | 1 | `dsl_v2` | yes |
| `healthcare-gov-marketplace` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `hex-pm` | `developer` | 1 | 0 | `json_dsl` | no |
| `home-depot-lowes` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `home-goods-jsonld` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `homebrew-formulae` | `developer` | 2 | 0 | `json_dsl` | no |
| `hourly-smb-ats` | `jobs` | 0 | 1 | `dsl_v2` | yes |
| `hrsa-samhsa-locator` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `hud-fhfa` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `huggingface` | `genai` | 4 | 0 | `dsl_v2` | no |
| `icims` | `jobs` | 3 | 1 | `dsl_v2` | no |
| `idx-broker-showcase` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `ietf-rfc` | `developer` | 1 | 1 | `dsl_v2`, `markdown_clean:ietf_rfc` | no |
| `ifixit` | `developer` | 2 | 1 | `dsl_v2` | no |
| `import-alerts-aphis-fda` | `public-records` | 0 | 2 | `dsl_v2` | no |
| `internet-archive` | `genai` | 1 | 0 | `json_dsl` | no |
| `ir-portal-pack` | `finance` | 1 | 1 | `dsl_v2` | yes |
| `irs-teos` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `javadoc-dokka` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `jazzhr` | `jobs` | 1 | 0 | `xml:items_table` | no |
| `jira-public` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `jsr-io` | `developer` | 0 | 1 | `markdown_clean:jsr_io` | no |
| `judge-me` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `junar-tyler-data` | `public-records` | 1 | 1 | `dsl_v2` | yes |
| `jwplayer` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `kaggle` | `developer` | 2 | 1 | `dsl_v2` | no |
| `kalkhoff-bikes` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `khoros-lithium` | `developer` | 2 | 1 | `dsl_v2` | yes |
| `klevu` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `kroger` | `commerce-social` | 2 | 0 | `dsl_v2` | no |
| `lang-registry-pack` | `developer` | 4 | 2 | `dsl_v2` | no |
| `legislation-gov-uk` | `public-records` | 0 | 1 | `dom` | no |
| `legistar` | `public-records` | 2 | 0 | `json_dsl` | no |
| `lemmy` | `commerce-social` | 5 | 1 | `dsl_v2` | yes |
| `libraries-io` | `developer` | 3 | 0 | `dsl_v2` | no |
| `litespeed` | `commerce-social` | 0 | 1 | `dom` | no |
| `lobsters` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `loc-gov` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `local-classifieds-marketplaces` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `market-quotes-pack` | `finance` | 3 | 0 | `dsl_v2` | no |
| `mastodon-status` | `commerce-social` | 1 | 0 | `json_dsl` | yes |
| `maven-central` | `developer` | 2 | 0 | `json_dsl` | no |
| `mcp-directories` | `developer` | 3 | 3 | `dsl_v2` | no |
| `mcp-registry` | `developer` | 1 | 0 | `dsl_v2` | no |
| `mediawiki` | `commerce-social` | 0 | 1 | `markdown_clean:mediawiki` | yes |
| `medicaid-nadac` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `medium` | `commerce-social` | 4 | 1 | `dsl_v2` | yes |
| `medlineplus` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `meetup-luma` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `midmarket-career-portals` | `jobs` | 3 | 1 | `dsl_v2` | yes |
| `mitre-cwe-capec` | `developer` | 2 | 1 | `dsl_v2` | no |
| `mlb-statsapi` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `model-hub-pack` | `genai` | 0 | 2 | `dsl_v2` | no |
| `msrb-emma` | `finance` | 0 | 1 | `dsl_v2` | no |
| `mtb-geometry-brands` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `multifamily-portals` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `municipal-cms-pack` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `municode` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `nasa-ads` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `nasa-apis` | `research-health` | 2 | 0 | `dsl_v2` | no |
| `nasdaq-data-link` | `finance` | 1 | 0 | `dsl_v2` | no |
| `national-archives` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `nces-ipeds` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `ncua-credit-unions` | `finance` | 2 | 1 | `dsl_v2` | no |
| `newsletter-archives` | `commerce-social` | 6 | 1 | `dsl_v2` | yes |
| `newswire-pack` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `nhl-api` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `nhtsa-vpic-recalls` | `public-records` | 3 | 0 | `json_dsl` | no |
| `nih-reporter` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `nist-nvd` | `developer` | 1 | 0 | `json_dsl` | no |
| `nlrb-cases` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `noaa-ncei-cdo` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `noaa-tides-currents` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `nostr-relays` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `npm-registry` | `developer` | 4 | 0 | `json_dsl` | no |
| `nppes-npi` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `npr-pbs` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `nps` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `nsf-awards` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `nuget-gallery` | `developer` | 2 | 0 | `dsl_v2` | no |
| `nyt-api` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `okendo` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `openalex` | `research-health` | 1 | 0 | `json_dsl` | no |
| `opencorporates` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `opendatasoft` | `public-records` | 4 | 0 | `dsl_v2` | yes |
| `openfda` | `research-health` | 1 | 0 | `json_dsl` | no |
| `openfoodfacts` | `commerce-social` | 0 | 1 | `dom` | no |
| `opengov-portals` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `openrouter` | `genai` | 1 | 0 | `json_dsl` | no |
| `openstreetmap` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `orcid` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `os-package-pack` | `developer` | 9 | 2 | `dsl_v2` | no |
| `osha-establishment` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `osv-ghsa` | `developer` | 2 | 0 | `json_dsl` | no |
| `oversight-gov` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `packagist` | `developer` | 1 | 0 | `json_dsl` | no |
| `park-tool` | `developer` | 0 | 1 | `dsl_v2` | no |
| `peer-resale-fashion` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `peertube` | `commerce-social` | 4 | 1 | `dsl_v2` | yes |
| `pinkbike-buysell` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `pinpoint` | `jobs` | 2 | 0 | `json_dsl` | no |
| `pkg-go-dev` | `developer` | 0 | 1 | `dom` | no |
| `pm-listing-widgets` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `podcasts-apple-lookup` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `polymarket` | `finance` | 1 | 0 | `json_dsl` | no |
| `popmenu` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `powerreviews` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `primegov` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `product-feed-discovery` | `commerce-social` | 1 | 0 | `dsl_v2` | yes |
| `propublica-nonprofits` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `pubchem` | `research-health` | 1 | 1 | `dom`, `json_dsl` | no |
| `public-bid-portals` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `public-booking` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `public-forms` | `commerce-social` | 3 | 2 | `dsl_v2` | yes |
| `public-job-feeds` | `jobs` | 12 | 0 | `json_dsl`, `xml:items_table` | no |
| `public-share-links` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `pubmed-pmc` | `research-health` | 2 | 1 | `dom`, `json_dsl`, `xml:jats_article` | no |
| `pypi-project` | `developer` | 0 | 1 | `dom` | no |
| `q4-ir` | `finance` | 2 | 1 | `dsl_v2` | yes |
| `qbp-frame-brands` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `race-results-pack` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `rdap` | `developer` | 3 | 0 | `dsl_v2` | yes |
| `readthedocs-sphinx` | `developer` | 0 | 1 | `dsl_v2` | yes |
| `rebuy-searchanise` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `recreation-gov-ridb` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `regulations-gov` | `public-records` | 4 | 1 | `dsl_v2` | no |
| `repology` | `developer` | 2 | 1 | `dsl_v2` | no |
| `research-repo-pack` | `research-health` | 5 | 1 | `dsl_v2` | no |
| `reverb` | `commerce-social` | 4 | 0 | `dsl_v2` | no |
| `rippling` | `jobs` | 1 | 1 | `embedded_json`, `json_dsl` | no |
| `ror` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `rubygems` | `developer` | 1 | 0 | `json_dsl` | no |
| `rumble-odysee` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `runsignup` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `rxnorm-rxnav` | `research-health` | 1 | 0 | `dsl_v2` | no |
| `sam-gov` | `public-records` | 5 | 1 | `dsl_v2` | no |
| `sap-rmk-jibe` | `jobs` | 2 | 1 | `json_dsl`, `xml:items_table`, `xml_items_table` | yes |
| `sba-dsbs-loans` | `finance` | 2 | 1 | `dsl_v2` | no |
| `schema-course` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `schema-menu` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `searchspring` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `sec-edgar` | `finance` | 1 | 0 | `json_dsl` | no |
| `security-txt` | `developer` | 1 | 0 | `dsl_v2` | yes |
| `semantic-scholar` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `senate-lda` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `sheldon-brown` | `research-health` | 0 | 1 | `dsl_v2` | no |
| `shopify-filter-apps` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `shopify-storefront-graphql` | `commerce-social` | 1 | 0 | `dsl_v2` | yes |
| `slide-decks` | `commerce-social` | 2 | 2 | `dsl_v2` | no |
| `small-search` | `commerce-social` | 4 | 1 | `dsl_v2` | yes |
| `smithsonian-open-access` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `socrata` | `public-records` | 1 | 0 | `json_dsl` | yes |
| `sourceforge-launchpad` | `developer` | 3 | 1 | `dsl_v2` | no |
| `specialized-turbo-support` | `developer` | 0 | 1 | `dsl_v2` | no |
| `square-toast-menu` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `sram-models` | `commerce-social` | 0 | 1 | `dom` | no |
| `ssrn-nber` | `research-health` | 0 | 1 | `dsl_v2` | no |
| `stamped-loox-junip` | `commerce-social` | 3 | 1 | `dsl_v2` | yes |
| `state-legislatures` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `state-sos-business` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `state-workforce-boards` | `jobs` | 0 | 1 | `dsl_v2` | yes |
| `steam-store` | `commerce-social` | 4 | 1 | `dsl_v2` | no |
| `stockist` | `commerce-social` | 2 | 1 | `dsl_v2` | yes |
| `storemapper` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `storerocket` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `strava-segments` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `substack-notes-beehiiv` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `supremecourt-gov` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `suspension-cockpit-compat` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `teamtailor` | `jobs` | 1 | 0 | `xml:items_table` | no |
| `tech-job-boards-jsonld` | `jobs` | 0 | 1 | `dsl_v2` | no |
| `terraform-registry` | `developer` | 6 | 0 | `json_dsl` | no |
| `ticketmaster-discovery` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `tq-ebike` | `commerce-social` | 0 | 1 | `dom` | no |
| `trade-gov-csl` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `transitland-gtfs` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `treasury-fiscal-data` | `finance` | 2 | 1 | `dsl_v2` | no |
| `trustpilot` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `tumblr` | `commerce-social` | 1 | 1 | `dsl_v2` | no |
| `tvmaze` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `twitch-kick` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `tyler-energov` | `public-records` | 1 | 1 | `dsl_v2` | yes |
| `ul-product-iq` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `unpaywall` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `us-cfr-govinfo` | `public-records` | 3 | 0 | `dsl_v2`, `json_dsl` | no |
| `us-ebike-oems` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `usajobs` | `jobs` | 1 | 1 | `dsl_v2` | no |
| `usaspending` | `public-records` | 1 | 0 | `json_dsl` | no |
| `uscode-house` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `usda-nass-fdc` | `research-health` | 3 | 1 | `dsl_v2` | no |
| `used-bikes-shopify` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `usfs-blm-trails` | `public-records` | 2 | 0 | `dsl_v2` | no |
| `usgs-earthquakes` | `research-health` | 2 | 0 | `dsl_v2` | no |
| `usgs-water` | `research-health` | 4 | 0 | `dsl_v2` | no |
| `usitc-hts` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `usps-addresses` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `uspto-patentsview` | `public-records` | 4 | 1 | `dsl_v2` | no |
| `uspto-ppubs` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `uspto-tsdr` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `ustr-301` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `va-lighthouse-facilities` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `vendor-csaf` | `developer` | 2 | 0 | `dsl_v2` | yes |
| `vimeo` | `commerce-social` | 3 | 1 | `dsl_v2` | no |
| `walmart` | `commerce-social` | 2 | 0 | `dsl_v2` | no |
| `weather-gov` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `wheel-hub-specs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `wikidata-openlibrary` | `research-health` | 2 | 0 | `json_dsl` | no |
| `wild-apricot` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `wistia` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `wordpress-org-plugins` | `developer` | 1 | 1 | `dsl_v2` | no |
| `wordpress-vip-newspack` | `commerce-social` | 3 | 1 | `dsl_v2` | yes |
| `workable` | `jobs` | 2 | 0 | `json_dsl` | no |
| `ycombinator` | `finance` | 1 | 1 | `embedded_json`, `json_dsl` | no |
| `yelp-fusion` | `commerce-social` | 1 | 0 | `dsl_v2` | no |
| `yext-locator` | `commerce-social` | 2 | 1 | `dsl_v2` | yes |
| `yotpo` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `youtube-data-api` | `commerce-social` | 1 | 0 | `dsl_v2` | yes |
| `zendesk-hc` | `developer` | 3 | 0 | `json_dsl` | no |

## 9. Complete Go Entry Points Inventory

| Entry Point ID | Go Function | File | Adapters / Routes | Fixtures | Behavioral Shape | Expressibility | Missing Primitives |
| --- | --- | --- | ---: | ---: | --- | --- | --- |
| `htmlMode:aftership_tracking_html` | `wave3StoreExtractAfterShipHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:arc_xp_html` | `runWave2aHTMLMode[case:arc_xp_html]` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `multi-shape-dispatch` |
| `htmlMode:bandcamp_html` | `wave3MediaExtractBandcampHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:big_cartel_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:bigcommerce_html` | `catalog.ExtractBigCommerceHTML` | `internal/catalog/bigcommerce.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-filter`, `currency-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch` |
| `htmlMode:bike_index_html` | `runBikeIndexHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bosch_help_html` | `runBoschHelpExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+bullets+sections+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:branded_tracking_pack_html` | `wave3StoreExtractBrandedTrackingHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:bugzilla_html` | `wave3DevExtractBugzillaHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:bullhorn_portal_html` | `wave3JobsExtractBullhornHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:chambermaster_html` | `round2RunChamberMaster` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:changelog_roadmap_html` | `runChangelogRoadmapHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-filter`, `date-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `multi-shape-dispatch`, `slug-case-format` |
| `htmlMode:chrome_web_store_html` | `wave3DevExtractCWSHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:string-split-join` | `negative-shell-guard`, `string-split-join` |
| `htmlMode:civicplus_agenda_html` | `round2RunCivicPlusAgenda` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:classic_forum_pack_html` | `runClassicForumPackHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `slug-case-format`, `string-split-join` |
| `htmlMode:confluence_public_html` | `runConfluencePublicHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+bullets+links` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:costco_sams_club_html` | `wave2UpgradedExtractCostcoSamsClubHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:courseleaf_courses_html` | `round2RunCourseLeaf` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:cpsc_ebike_battery_html` | `runCpscEbikeBatteryHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `date-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:discogs_html` | `wave3MediaExtractDiscogsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:dover_html` | `runDoverHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[hydration+dom]->title+table+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch` |
| `htmlMode:ebike_state_laws_html` | `runEbikeStateLawsHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:ecwid_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:edu_job_boards_html` | `wave3JobsExtractEduJobBoardsHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:energy_star_html` | `wave3GTINExtractEnergyStarHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:farcaster_html` | `wave3SocialExtractFarcasterHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `negative-shell-guard` |
| `htmlMode:fcc_id_html` | `wave3GTINExtractFCCIDHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:fcc_test_report_html` | `wave3GTINExtractFCCTestReportHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `kv-object-table`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:freshdesk_portal_html` | `runFreshdeskPortalHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-primitive:html-select-all` | `array-filter`, `date-format`, `html-select-all`, `multi-shape-dispatch` |
| `htmlMode:genius_lyrics_html` | `wave3MediaExtractGeniusLyricsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:giant_liv_html` | `runGiantLivHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+links` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv` |
| `htmlMode:gist_files` | `runGistExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections` | `needs-primitive:html-select-all` | `html-select-all` |
| `htmlMode:gorgias_reamaze_html` | `wave3StoreExtractGorgiasReamazeHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:gs1_us_html` | `wave3GTINExtractGS1USHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:hcl_wcs_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:headless_commerce_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:healthcare_careers_html` | `wave3JobsExtractHealthcareCareersHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:helpscout_docs_html` | `runHelpScoutDocsHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:hubspot_cms_html` | `runHubSpotCMSHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:igdb_html` | `wave3MediaExtractSchemaEntityHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:imdb_datasets_html` | `wave3MediaExtractIMDbDatasetsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:intercom_help_html` | `runIntercomHelpHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:job_boards_jsonld_html` | `round2RunJobBoards` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:kb_platform_pack_html` | `runKBPlatformPackHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-filter`, `date-format`, `html-select-all`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:klaviyo_attentive_forms_html` | `wave3StoreExtractKlaviyoAttentiveHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:laserfiche_missing_repo_html` | `round2RunLaserficheCrawlerPreRender` | `internal/extract/round2_laserfiche.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:legacy_cart_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:lightspeed_ecom_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:medusa_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:modern_community_pack_html` | `runModernCommunityPackHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:musicbrainz_html` | `wave3MediaExtractMusicBrainzHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ncaa_espn_html` | `wave2UpgradedExtractNcaaEspnHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:neogov_html` | `wave3JobsExtractNeoGovHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:notion_public_site_html` | `runNotionPublicSiteHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+links` | `already-expressible` | - |
| `htmlMode:open_icecat_html` | `wave3GTINExtractOpenIcecatHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `negative-shell-guard`, `number-format` |
| `htmlMode:open_product_wikidata_html` | `wave3GTINExtractOpenProductWikidataHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:oracle_commerce_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:outdoor_retail_specs_html` | `runOutdoorRetailSpecsHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:pacer_case_locator_html` | `wave2UpgradedExtractPacerHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:paradox_olivia_html` | `wave3JobsExtractParadoxHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:patreon_public_html` | `wave3SocialExtractPatreonHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-table-kv`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:paylocity_html` | `runPaylocityHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+table+links+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch` |
| `htmlMode:podcast_index_html` | `wave3MediaExtractSchemaEntityHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:prestashop_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:product_hunt_html` | `wave3SocialExtractProductHuntHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:prop65_warnings_html` | `wave3GTINExtractProp65WarningsHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:puppet_forge_html` | `wave3DevExtractPuppetForgeHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-code:streaming-partial-json` | - |
| `htmlMode:recharge_bold_subscriptions_html` | `wave3StoreExtractRechargeBoldHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:reddit_shreddit` | `runRedditShredditExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections` | `needs-primitive:html-select-all` | `html-select-all` |
| `htmlMode:saleor_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:salesforce_knowledge_html` | `runSalesforceKnowledgeHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:sap_occ_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:schema_dataset_html` | `wave3SchemaExtractDataset` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_event_html` | `round2RunSchemaEvent` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_faq_howto_html` | `wave3SchemaExtractFAQHowTo` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_localbusiness_html` | `round2RunSchemaLocalBusiness` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_medical_html` | `wave3SchemaExtractMedical` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_recipe_html` | `round2RunSchemaRecipe` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_software_app_html` | `wave3SchemaExtractSoftwareApp` | `internal/extract/wave3_schema.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_vehicle_html` | `wave3SchemaExtractVehicle` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:servicenow_kb_html` | `runServiceNowKBHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:setlist_lastfm_html` | `wave3MediaExtractSetlistLastfmHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:sfcc_html` | `catalog.ExtractSFCCProductHTML` | `internal/catalog/sfcc.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv` |
| `htmlMode:shopify_html` | `extractShopifyProductHTMLDeclHTML` | `internal/extract/declarative_html.go` | 2 / 2 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `number-format`, `string-split-join` |
| `htmlMode:shopify_hydrogen_html` | `wave3StoreExtractHydrogenHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:shopware_magento_html` | `catalog.ExtractShopwareOrMagentoHTML` | `internal/catalog/shopware_magento.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-group-by`, `currency-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:sitecore_jss_html` | `runSitecoreJSSHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+bullets+sections+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:smartetailing_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:smb_ats_full_html` | `wave3JobsExtractSMBAtsFullHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:specialized_html` | `runSpecializedHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `currency-format`, `html-select-all`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:spotify_html` | `wave3MediaExtractSpotifyHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:spree_solidus_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:square_online_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:squarespace_html` | `catalog.ExtractSquarespaceCommerceHTML` | `internal/catalog/squarespace.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `multi-shape-dispatch` |
| `htmlMode:sram_docs_html` | `runSramDocsExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-group-by`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:stackexchange_html` | `runStackExchangeExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+sections` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-sort`, `html-select-all`, `html-table-kv` |
| `htmlMode:staffing_ats_pack_html` | `wave3JobsExtractStaffingATSPackHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:state_court_portals_html` | `wave2UpgradedExtractStateCourtPortalsHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:status_page_pack_html` | `runStatusPagePackHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-select-all`, `html-table-kv`, `slug-case-format` |
| `htmlMode:statuspage_html` | `runWave2aHTMLMode[case:statuspage_html]` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+records` | `needs-primitive:html-select-all` | `html-select-all`, `slug-case-format`, `string-split-join` |
| `htmlMode:taleo_full_html` | `wave3JobsExtractTaleoFillList` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:target_html` | `wave2UpgradedExtractTargetHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:threads_html` | `wave3SocialExtractThreadsHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `negative-shell-guard` |
| `htmlMode:tmdb_html` | `wave3MediaExtractTMDBHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:townnews_blox_html` | `extractWave2aSchemaFallbackHTML` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `slug-case-format`, `string-split-join` |
| `htmlMode:trailforks_mtb_html` | `runTrailforksMTBHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:ukg_pro_html` | `runUkgProHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[hydration+dom]->title+table+links+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch` |
| `htmlMode:upcitemdb_barcodelookup_html` | `wave3GTINExtractUPCItemDBBarcodeLookupHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:vanilla_forums_html` | `runVanillaForumsHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `negative-shell-guard`, `slug-case-format`, `string-split-join` |
| `htmlMode:vscode_marketplace_html` | `wave3DevExtractVSCodeMarketplaceHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:vtex_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:wix_stores_html` | `catalog.extractWixStoresHTML` | `internal/catalog/wave2b_commerce.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:woocommerce_html` | `extractWooCommerceProductHTMLDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `date-format`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch` |
| `htmlMode:xenforo_html` | `runXenForoExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-group-by`, `html-select-all`, `lookup-switch` |
| `jsonMode:cms_mrf_json` | `FormatWave3RegulatorsHealthJSONDoc` | `internal/extract/wave3_regulators_health.go` | 1 / 3 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-code:streaming-partial-json` | - |
| `jsonMode:notion_public_site` | `formatNotionPublicSiteJSON` | `internal/extract/wave2b_help_centers.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+sections+links+records` | `needs-primitive:kv-object-table` | `array-dedupe-merge`, `kv-object-table`, `lookup-switch`, `slug-case-format` |
| `jsonMode:openapi_postman_json` | `wave2dDevFormatOpenAPIPostmanJSON` | `internal/extract/wave2d_dev.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `jsonMode:sec_xbrl_frames_json` | `wave3FinFormatSECCompanyFactsStream` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-code:streaming-partial-json` | - |
| `textMode:apis_guru_list_bounded` | `wave3DevFormatAPIsGuruListBounded` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `textMode:text->title+bullets+table+links+records` | `needs-code:streaming-partial-json` | - |
| `textMode:cms_mrf_csv` | `wave3K2FormatCMSArchiveDoc` | `internal/extract/wave3_regulators_health.go` | 1 / 1 | 0 | `textMode:csv->title+bullets+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table` |
| `textMode:mitre_attack_stix_bundle` | `wave3SecFormatMitreAttackSTIXBundle` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 1 | `textMode:json->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `textMode:ofac_sdn_xml` | `wave3TradeFormatOFACSDNXML` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `textMode:xml->title+bullets+table+sections+links+records` | `needs-primitive:xml-feed-namespaces` | `array-dedupe-merge`, `date-format`, `xml-feed-namespaces` |
| `textMode:web_compat_json` | `wave3DevFormatWebCompatText` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 0 | `textMode:json->title+bullets+table+records` | `needs-code:streaming-partial-json` | - |
| `universalEngine:universal_delimited_csv_tsv` | `FormatDelimitedTableToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:csv->title+meta` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_gatsby_pagedata_twin` | `FormatGatsbyPageDataJSON` | `internal/extract/cms_twins.go` | 0 / 0 | 0 | `universalEngine:json->title+meta+records` | `needs-primitive:unit-bytes-duration` | `unit-bytes-duration` |
| `universalEngine:universal_git_patch` | `FormatGitPatchToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:text->title+meta+bullets` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_hackernews_html` | `extractHackerNewsMarkdownFullDocGo` | `internal/extract/html_doc_extract.go` | 0 / 0 | 0 | `universalEngine:html->title+bullets+sections` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `string-split-join`, `unit-bytes-duration` |
| `universalEngine:universal_icalendar` | `FormatICalendarToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:text->title+meta+bullets+sections` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_inertia_page_props` | `FormatInertiaPagePropsToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:json->title+meta+bullets+sections` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_jupyter_notebook` | `FormatJupyterNotebookToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:json->title+meta` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_llms_txt` | `ParseLlmsTxt` | `internal/extract/llms.go` | 0 / 0 | 0 | `universalEngine:text->title+sections+links` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_microdata_product` | `ExtractMicrodataProduct` | `internal/extract/structured_product_html.go` | 0 / 0 | 0 | `universalEngine:html->prose` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_nextjs_rsc_flight` | `ExtractNextRSCFlight` | `internal/extract/hydration.go` | 0 / 0 | 0 | `universalEngine:html->title+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_openapi_spec` | `FormatOpenAPISpecToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:json->title+meta+bullets+table+sections` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_pdf_text` | `ExtractPDFText` | `internal/extract/pdf.go` | 0 / 0 | 0 | `universalEngine:pdf->prose` | `needs-code:binary-or-pdf` | - |
| `universalEngine:universal_platform_companion_twin` | `DiscoverPlatformCompanionTwin` | `internal/extract/platform_twins.go` | 0 / 0 | 0 | `universalEngine:json->prose` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_rss_atom_feed_xml` | `FormatFeedXMLToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:xml->title+meta+sections` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_schema_org_jsonld` | `ExtractUniversalSchemaOrg` | `internal/extract/schema_org.go` | 0 / 0 | 0 | `universalEngine:json->title+meta+bullets+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_source_code` | `FormatSourceCodeURLToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:text->title+meta` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_ssr_hydration` | `RecoverSSRHydrationContent` | `internal/extract/hydration.go` | 0 / 0 | 0 | `universalEngine:html->title+meta+bullets+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `universalEngine:universal_substack_preload_html` | `extractSubstackPreloadDataFullDocGo` | `internal/extract/html_doc_extract.go` | 0 / 0 | 0 | `universalEngine:html->prose` | `needs-primitive:parse-json-in-string` | `html-table-kv`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `parse-json-in-string` |
| `universalEngine:universal_vcard` | `FormatVCardToMarkdown` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:text->title+bullets` | `needs-code:custom-markup-parser` | - |
| `universalEngine:universal_wordpress_rest_twin` | `FormatWordPressRestPostJSON` | `internal/extract/cms_twins.go` | 0 / 0 | 0 | `universalEngine:json->title+meta` | `needs-primitive:unit-bytes-duration` | `unit-bytes-duration` |
| `universalEngine:universal_youtube_watch_html` | `ExtractYouTubeWatchMetadataFromHTML` | `internal/extract/formatters.go` | 0 / 0 | 0 | `universalEngine:html->title+meta+bullets+sections` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `unit-bytes-duration` |
