# EdgeFetch Adapter & Extractor Inventory

> **Generated deterministically by `go run ./cmd/adapterinv`** (verified in CI via `go run ./cmd/adapterinv --check`). Do not edit by hand.

> Line spans and LOC / byte / function-count metrics are omitted so unrelated Go edits do not churn this file; `go run ./cmd/adapterinv` also writes them to the git-ignored `docs/adapters/INVENTORY.full.{json,md}`.

## 1. Executive Summary Metrics

| Metric | Count | Share / Detail |
| --- | ---: | --- |
| Total Adapters (`compiled.json`) | 491 | 160 with `universalEngine: true` (32.59%) |
| Adapters — 100% Pure-Data Declarative DSL | 139 | 28.31% of adapters |
| Adapters — Invoking Go Extractor/Formatter | 352 | 71.69% of adapters |
| Twin `routes` — Total | 696 | 345 pure-data (49.57%) · 351 Go-backed (50.43%) |
| Post-Fetch `htmlRoutes` — Total | 425 | 116 pure-data (27.29%) · 309 Go-backed (72.71%) |
| **Combined Routes (`routes` + `htmlRoutes`)** | **1121** | **461 pure-data (41.12%) · 660 Go-backed (58.88%)** |
| Distinct Go Entry Points | 504 | `htmlMode`: 304 · `jsonMode`: 138 · `textMode`: 24 · `commerceMode`: 17 · `universalEngine`: 21 |
| Unique Go Extractor/Formatter Functions | 422 | Deduplicated across multi-mode entry points |
| `wave*` Guard/Regex Copies Audited | 16 | across 15 guard & regex roles |
| Duplicate Clusters Detected | 49 | 8 removable functions (AST clones + helper islands) |
| Adapter Fixture Files (`hub/test/fixtures/adapters`) | 839 | 845 positive fixture cases executed & verified |

## 2. Expressibility Classification Breakdown

### High-Level Buckets

| Bucket | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |
| --- | ---: | ---: | ---: | ---: |
| `already-expressible` (DSL v1 today) | 15 | 2.98% | 23 | 3.48% |
| `needs-primitive:*` (DSL v2 unlockable) | 445 | 88.29% | 599 | 90.76% |
| `needs-code:*` (irreducible procedural Go) | 44 | 8.73% | 38 | 5.76% |

### Detailed Breakdown by Expressibility Class

| Expressibility Class | Entry Points | Go-Backed Routes |
| --- | ---: | ---: |
| `needs-primitive:multi-shape-dispatch` | 111 | 221 |
| `needs-primitive:html-table-kv` | 108 | 109 |
| `needs-primitive:html-select-all` | 60 | 62 |
| `needs-primitive:hydration-balanced-json` | 49 | 49 |
| `needs-primitive:date-format` | 33 | 47 |
| `needs-code:complex-graph-or-state-machine` | 28 | 29 |
| `needs-primitive:negative-shell-guard` | 21 | 21 |
| `needs-primitive:currency-format` | 16 | 17 |
| `already-expressible` | 15 | 23 |
| `needs-primitive:xml-feed-namespaces` | 11 | 23 |
| `needs-code:custom-markup-parser` | 9 | 1 |
| `needs-primitive:csv-tsv-table` | 8 | 9 |
| `needs-primitive:array-dedupe-merge` | 6 | 8 |
| `needs-primitive:parse-json-in-string` | 6 | 14 |
| `needs-code:streaming-partial-json` | 5 | 7 |
| `needs-primitive:string-split-join` | 4 | 4 |
| `needs-primitive:array-filter` | 3 | 4 |
| `needs-primitive:kv-object-table` | 3 | 5 |
| `needs-primitive:array-sort` | 2 | 4 |
| `needs-primitive:unit-bytes-duration` | 2 | 0 |
| `needs-code:binary-or-pdf` | 1 | 0 |
| `needs-code:cryptographic-or-checksum` | 1 | 1 |
| `needs-primitive:lookup-switch` | 1 | 1 |
| `needs-primitive:number-format` | 1 | 1 |

### DSL v2 Migration Status

> DSL v2 (`dsl: 2`) already implements 21 of the 21 classifier primitives above (see `cmd/adapterinv/dslv2_coverage.go`). An entry point is `needs-migration` when every primitive it needs exists in DSL v2, and `needs-new-primitive` when it needs a capability DSL v2 lacks (an uncovered primitive, or a gap from `docs/dsl/PRIMITIVES-RFC.md` detected in its Go code).

| Migration Status | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |
| --- | ---: | ---: | ---: | ---: |
| `needs-migration` (expressible in DSL v2 today) | 330 | 65.48% | 398 | 60.30% |
| `needs-new-primitive` (DSL v2 lacks a capability) | 130 | 25.79% | 224 | 33.94% |
| `needs-code` (irreducible procedural Go) | 44 | 8.73% | 38 | 5.76% |

#### Top Migration Blockers (by Go-backed routes)

| Rank | Blocker | Kind | Entry Points | Routes | Description | Examples |
| ---: | --- | --- | ---: | ---: | --- | --- |
| 1 | `typed-record-fields` | new-primitive | 124 | 214 | Structured Records with number, bool, array, or object values; DSL v2 `recordFields` are string templates only (RFC P1) | `htmlMode:auto_dealer_html`, `htmlMode:auto_parts_fitment_html`, `htmlMode:bandcamp_html`, `htmlMode:bicycle_brake_docs_html` |
| 2 | `arithmetic-step` | new-primitive | 4 | 8 | Arithmetic between two computed numbers (ratios, differences, sums); DSL v2 formatters only scale by a constant (RFC P2 `math`) | `jsonMode:bestbuy_json`, `jsonMode:ebay_json`, `jsonMode:etsy_json`, `jsonMode:walmart_json` |
| 3 | `regex-capture-step` | new-primitive | 4 | 7 | Regex capture or replace on a JSON/text/XML value; DSL v2 `regexExtract` reads the raw HTML body only (RFC P2 `regex`) | `commerceMode:saleor_graphql`, `jsonMode:nps_json`, `jsonMode:vanilla_forums`, `jsonMode:youtube_data_api_json` |
| 4 | `needs-code:complex-graph-or-state-machine` | code | 28 | 29 | Recursive tree walks, schema-agnostic auto-renderers, or multi-pass state machines | `htmlMode:bosch_help_html`, `htmlMode:civitai_html`, `htmlMode:helpscout_docs_html`, `htmlMode:intercom_help_html` |
| 5 | `needs-code:streaming-partial-json` | code | 5 | 7 | Streaming JSON token decoding of bodies larger than the DSL JSON byte cap | `htmlMode:puppet_forge_html`, `jsonMode:cms_mrf_json`, `jsonMode:sec_xbrl_frames_json`, `textMode:apis_guru_list_bounded` |
| 6 | `needs-code:custom-markup-parser` | code | 9 | 1 | Hand-written line or markup-dialect parsers (security.txt, BBCode, KML) | `textMode:boarddocs_text`, `universalEngine:universal_delimited_csv_tsv`, `universalEngine:universal_git_patch`, `universalEngine:universal_icalendar` |
| 7 | `needs-code:cryptographic-or-checksum` | code | 1 | 1 | Check-digit or checksum math (GTIN/GS1); RFC P8 would cover the GTIN case | `htmlMode:used_bikes_shopify_html` |
| 8 | `needs-code:binary-or-pdf` | code | 1 | 0 | Binary formats (PDF, zip/gzip sniffing) decoded in Go | `universalEngine:universal_pdf_text` |

#### Top Migration Targets (expressible in DSL v2 today, by routes)

| Rank | Entry Point | Function | Kind | Routes | Adapters | DSL v2 Features |
| ---: | --- | --- | --- | ---: | ---: | --- |
| 1 | `jsonMode:headless_cms_doc` | `formatHeadlessCMSDoc` | jsonMode | 6 | 1 | `fallback`, `op:case`, `op:formatDate`, `op:slugToTitle`, `variants[].when` |
| 2 | `textMode:edge_cloud_changelog_xml` | `wave2dDevFormatChangelogFeedXML` | textMode | 6 | 1 | `op:case`, `op:formatDate`, `op:lookup`, `op:slugToTitle`, `op:when`, `source.xml.fields`, `source.xml.namespaces` |
| 3 | `jsonMode:lemmy_json` | `wave3CommFormatLemmyJSON` | jsonMode | 5 | 1 | `fallback`, `op:formatDate`, `variants[].when` |
| 4 | `textMode:newsletter_rss_xml` | `FormatWave2dMediaVideoTextDoc` | textMode | 5 | 1 | `fallback`, `op:case`, `op:formatDate`, `op:lookup`, `op:slugToTitle`, `op:when`, `source.xml.fields`, `source.xml.namespaces`, `variants[].when` |
| 5 | `jsonMode:ncaa_espn_json` | `wave2UpgradedFormatNcaaEspnJSON` | jsonMode | 4 | 1 | `fallback`, `op:formatCurrency`, `variants[].when` |
| 6 | `commerceMode:shopify_catalog_page` | `formatCommerceTwinGo[case:shopify_catalog_page]` | commerceMode | 3 | 2 | `op:formatDate` |
| 7 | `commerceMode:oracle_commerce_product` | `catalog.FormatOracleCommerceProductJSON` | commerceMode | 3 | 1 | `fallback`, `op:formatCurrency`, `variants[].when` |
| 8 | `commerceMode:sap_occ_product` | `catalog.FormatSAPOCCProductJSON` | commerceMode | 3 | 1 | `fallback`, `op:formatCurrency`, `variants[].when` |
| 9 | `commerceMode:vtex_product` | `catalog.FormatVTEXProductJSON` | commerceMode | 3 | 1 | `fallback`, `op:formatCurrency`, `variants[].when` |
| 10 | `jsonMode:census_json` | `wave2cEconFormatCensusJSON` | jsonMode | 3 | 1 | `emit.sections[].dedupeBy.keyPaths`, `emit.sections[].dedupeBy.mergeTextPaths`, `fallback`, `op:formatDate`, `op:lookup`, `op:when`, `variants[].when` |

## 3. Top 20 Missing Cross-Compatible DSL Primitives & Cumulative Unlock Curve

> Cumulative columns include the baseline pure-data DSL v1 routes (`461` routes) plus `already-expressible` Go entry points (`15` entry points / `23` routes), then unlock each `needs-primitive:*` entry point once **all** primitives in its `missingPrimitives` set have been added.

| Rank | Primitive | Formatters Requiring | Routes Requiring | Solo-Unlock Formatters | Solo-Unlock Routes | Cumulative Formatters Unlocked | Cumulative Routes Unlocked | Description |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 1 | `multi-shape-dispatch` | 174 | 297 | 24 | 45 | 39 (7.74%) | 529 (47.19%) | Conditional branching across multiple payload schemas on one route (e.g. detail object vs search-results array or multi-vendor pack) |
| 2 | `negative-shell-guard` | 260 | 266 | 21 | 21 | 63 (12.50%) | 553 (49.33%) | Declarative soft-404, maintenance, auth-wall, generic-title, and error-redirect shell rejection rules |
| 3 | `date-format` | 153 | 254 | 9 | 19 | 104 (20.63%) | 638 (56.91%) | Multi-layout date/timestamp parsing and ISO-8601 normalization (RFC1123, M/D/YYYY, compact YYYYMMDD, epoch) |
| 4 | `html-select-all` | 170 | 177 | 2 | 2 | 126 (25.00%) | 660 (58.88%) | Repeating CSS/tag element iteration in htmlRoutes emitting GFM table rows, lists, and structured Records |
| 5 | `html-table-kv` | 123 | 125 | 0 | 0 | 154 (30.56%) | 689 (61.46%) | HTML <table> (<tr>/<th>/<td>) and <dl> (<dt>/<dd>) key-value specification and data-grid extraction |
| 6 | `array-dedupe-merge` | 100 | 115 | 1 | 1 | 199 (39.48%) | 738 (65.83%) | Deduplicating and merging items across multiple candidate arrays or normalized ID/URL keys |
| 7 | `currency-format` | 81 | 109 | 7 | 8 | 244 (48.41%) | 798 (71.19%) | Multi-currency symbol/ISO-4217 parsing, minor-unit/cents scaling, and price-range formatting |
| 8 | `lookup-switch` | 54 | 79 | 1 | 1 | 252 (50.00%) | 809 (72.17%) | Multi-way enum/status-code lookup map and conditional value formatting beyond binary bool_map |
| 9 | `string-split-join` | 66 | 72 | 0 | 0 | 283 (56.15%) | 843 (75.20%) | Delimited string splitting, regex capture extraction, and non-empty tuple joining (e.g. city/state/zip, breadcrumbs) |
| 10 | `slug-case-format` | 42 | 71 | 0 | 0 | 303 (60.12%) | 874 (77.97%) | URL path slug humanization, title-casing, and fallback title derivation from request URL/host |
| 11 | `number-format` | 46 | 67 | 1 | 1 | 337 (66.87%) | 927 (82.69%) | Numeric rounding, comma grouping, percentages, ratios, and decimal precision formatting |
| 12 | `hydration-balanced-json` | 51 | 51 | 0 | 0 | 375 (74.40%) | 965 (86.08%) | Inline <script> hydration state (__NEXT_DATA__, __NUXT__, window.*={...}) & balanced JSON extraction with DOM/JSON-LD fallback |
| 13 | `array-filter` | 33 | 43 | 1 | 2 | 398 (78.97%) | 997 (88.94%) | Predicate filtering on array items (numeric bounds, multi-field boolean conditions, substring/prefix match) |
| 14 | `kv-object-table` | 28 | 31 | 1 | 1 | 419 (83.13%) | 1021 (91.08%) | Iterating dynamic keys of a JSON map/object into sorted key-value GFM rows or sections |
| 15 | `xml-feed-namespaces` | 12 | 24 | 0 | 0 | 429 (85.12%) | 1043 (93.04%) | Namespace-aware XML/Atom/RSS/SPL/KML nested element and attribute extraction beyond flat items_table |
| 16 | `parse-json-in-string` | 6 | 14 | 0 | 0 | 435 (86.31%) | 1057 (94.29%) | Secondary JSON decoding of stringified JSON fields, anti-XSSI prefixed responses, JSONP, or HTML data-* attributes |
| 17 | `csv-tsv-table` | 8 | 9 | 2 | 3 | 443 (87.90%) | 1066 (95.09%) | Bounded streaming CSV/TSV/pipe/RDB delimited text parsing with header projection into GFM tables and Records |
| 18 | `array-sort` | 5 | 9 | 0 | 0 | 448 (88.89%) | 1075 (95.90%) | Multi-key numeric, date, boolean, or priority-rank sorting of array rows prior to truncation |
| 19 | `array-group-by` | 5 | 5 | 0 | 0 | 453 (89.88%) | 1080 (96.34%) | Grouping flat array records by category/section/status key into bucketed headings or summary counts |
| 20 | `unit-bytes-duration` | 6 | 2 | 2 | 0 | 459 (91.07%) | 1082 (96.52%) | Physical and computing unit formatting (durations, distances, weights, ETRTO/ISO dimensions, byte sizes) |

## 4. Phase 1.4 `wave*` Guard & Regex Helper Diff Audit

### Summary by Guard / Regex Role

| Role | Kind | Copies | Distinct Variants | Common Core Tokens | Adapter-Specific Tokens |
| --- | --- | ---: | ---: | ---: | ---: |
| `not_found_title_regex` | `regex` | 1 | 1 | 28 | 1 |
| `maintenance_title_regex` | `regex` | 1 | 1 | 11 | 0 |
| `error_title_regex` | `regex` | 1 | 1 | 1 | 0 |
| `generic_title_regex` | `regex` | 1 | 1 | 8 | 1 |
| `login_title_regex` | `regex` | 1 | 1 | 1 | 0 |
| `html_tag_strip_regex` | `regex` | 1 | 1 | 1 | 0 |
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

### `html_tag_strip_regex` (1 copies, 1 variants)

- **Phase 1.4 Guidance**: Replace all ~20 per-file `<[^>]+>` regexes with the allocation-free linear tag stripper (`stripTagsInlineLinear` / `cleanPlainHTMLTextFullDocGo`) already in internal/extract, eliminating regex backtracking risk and duplicate compiled automata.
- **Proposed Strictest Safe Union**: `Use linear stripTagsInlineLinear(s) / cleanPlainHTMLTextFullDocGo(s) (drop regex)`
- **Common Core Tokens (1)**: `<[^>]{1,400}>`

| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |
| --- | ---: | --- | --- | --- |
| `html_tag_strip_regex#v1` | 1 | - | - | internal/catalog/wave2b_commerce.go (reWave2bHTMLTagStrip) |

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
- **Manual Source-Code Agreement**: **19 / 20 (95.00%)**

| # | Entry Point | Function | File | Emitted Label | Missing Primitives | Manual Verdict | Match | Manual Code Inspection Notes |
| ---: | --- | --- | --- | --- | --- | --- | :---: | --- |
| 1 | `htmlMode:cisa_kev_html` | `wave3SecExtractCISAKEVHTML` | `internal/extract/wave3_security_intel.go` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` | `needs-primitive:array-filter` | NO | Edge case in wave3SecExtractCISAKEVHTML (L1075-1146): Markdown body only needs dom + negative-shell-guard, but L1120-1124 also priority-filters mainDoc.Links by 'known_exploited_vulnerabilities'/'cisa.gov' without a loop continue statement. |
| 2 | `htmlMode:dol_enforcement_html` | `wave3K1ExtractDOLHTML` | `internal/extract/wave3_regulators.go` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` | `needs-primitive:html-select-all` | YES | Verified wave3K1ExtractDOLHTML (L1126-1174): rejects empty data.dol.gov React shell + negative/generic titles, extracts main prose, and loops wave3K1ExtractLinks to emit filtered dataset Records. |
| 3 | `htmlMode:fcc_test_report_html` | `wave3GTINExtractFCCTestReportHTML` | `internal/extract/wave3_gtin_identity.go` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard`, `string-split-join` | `needs-primitive:html-table-kv` | YES | Verified wave3GTINExtractFCCTestReportHTML (L2327-2408): extracts 2-col table KV rows via doc.TableRows, scans exhibit <a> links with wave3GTINIsFCCExhibitLink filter, and extracts fcc_id via query/regex. |
| 4 | `htmlMode:prop65_warnings_html` | `wave3GTINExtractProp65WarningsHTML` | `internal/extract/wave3_gtin_identity.go` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` | `needs-primitive:html-table-kv` | YES | Verified wave3GTINExtractProp65WarningsHTML (L2518-2681): combines doc.DLMap('dl'), multi-column doc.TableRows('table') with header-based Record mapping, paragraph selection, and CAS regex capture. |
| 5 | `htmlMode:ecode360_html` | `wave2cLawExtractMunicipalCodeHTML` | `internal/extract/wave2c_law.go` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` | `needs-primitive:html-select-all` | YES | Verified wave2cLawRunEcode360HTML -> wave2cLawExtractMunicipalCodeHTML (L3424-3535): runs negative-shell guard and iterates doc.Select('div.section, div.code-section') into GFM section table + Records. |
| 6 | `htmlMode:deps_dev_html` | `wave2dDevRunDepsDevHTML` | `internal/extract/wave2d_dev.go` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` | `needs-primitive:negative-shell-guard` | YES | Verified wave2dDevRunDepsDevHTML (L904-926): enforces >=180-char bodyText CSR-shell guard + wave2dDevRxGenericTitle check, then formats h1/og:title + body text. |
| 7 | `htmlMode:state_legislatures_html` | `wave2cLawRunGenericLawPortalHTML` | `internal/extract/wave2c_law.go` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` | `needs-primitive:html-table-kv` | YES | Pending manual inspection |
| 8 | `htmlMode:blackboard_wcm_html` | `wave3EduExtractBlackboardWCMHTML` | `internal/extract/wave3_edu.go` | `needs-primitive:array-filter` | `array-filter`, `date-format`, `negative-shell-guard` | `needs-primitive:array-filter` | YES | Pending manual inspection |
| 9 | `htmlMode:shopify_hydrogen_html` | `wave3StoreExtractHydrogenHTML` | `internal/extract/wave3_store_addons.go` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` | `needs-primitive:hydration-balanced-json` | YES | Pending manual inspection |
| 10 | `jsonMode:typeform_json` | `wave2dSportsFormatTypeformJSON` | `internal/extract/wave2d_sports_misc.go` | `already-expressible` | - | `already-expressible` | YES | Verified wave2dSportsFormatTypeformJSON (L2385-2512): reads top-level form scalars + flat fields[] table with bool_map on validations.required and subField 'label' join on properties.choices—100% supported by DSL v1. |
| 11 | `jsonMode:transitland_json` | `wave2cHTFormatTransitlandJSON` | `internal/extract/wave2c_health_transport.go` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` | `needs-primitive:multi-shape-dispatch` | YES | Verified wave2cHTFormatTransitlandJSON (L2228-2326): loops over 6 GTFS endpoint envelope keys (feeds/operators/routes/stops/agencies/feed_versions) with dynamic title and single-vs-list rendering. |
| 12 | `jsonMode:yelp_fusion_json` | `wave2dLocalFormatYelpFusionJSON` | `internal/extract/wave2d_local.go` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` | `needs-primitive:multi-shape-dispatch` | YES | Verified wave2dLocalFormatYelpFusionJSON (L618-805): dispatches across 3 distinct Yelp Fusion JSON shapes (businesses[] search table, reviews[] table with wave2dLocalNormalizeDate and 1-decimal rating format, and single-business profile bullets). |
| 13 | `jsonMode:foursquare_places_json` | `wave2dLocalFormatFoursquarePlacesJSON` | `internal/extract/wave2d_local.go` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` | `needs-primitive:multi-shape-dispatch` | YES | Pending manual inspection |
| 14 | `jsonMode:fmcsa_safer_json` | `wave2cHTFormatFMCSASaferJSON` | `internal/extract/wave2c_health_transport.go` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` | `needs-primitive:multi-shape-dispatch` | YES | Pending manual inspection |
| 15 | `jsonMode:state_legislatures_json` | `wave2cLawFormatStateLegislaturesJSON` | `internal/extract/wave2c_law.go` | `needs-primitive:multi-shape-dispatch` | `array-sort`, `date-format`, `multi-shape-dispatch` | `needs-primitive:multi-shape-dispatch` | YES | Pending manual inspection |
| 16 | `jsonMode:small_search` | `formatSmallSearchJSON` | `internal/extract/wave2b_search_reviews_locators.go` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `slug-case-format` | `needs-primitive:multi-shape-dispatch` | YES | Pending manual inspection |
| 17 | `textMode:public_share_csv` | `wave2dSportsFormatPublicShareCSV` | `internal/extract/wave2d_sports_misc.go` | `needs-primitive:csv-tsv-table` | `csv-tsv-table` | `needs-primitive:csv-tsv-table` | YES | Pending manual inspection |
| 18 | `textMode:dailymed_spl_xml` | `wave2cHTFormatDailyMedSPLXML` | `internal/extract/wave2c_health_transport.go` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `xml-feed-namespaces` | `needs-primitive:xml-feed-namespaces` | YES | Pending manual inspection |
| 19 | `commerceMode:big_cartel_json` | `catalog.FormatBigCartelJSON` | `internal/catalog/wave2b_commerce.go` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` | `needs-primitive:multi-shape-dispatch` | YES | Verified catalog.FormatBigCartelJSON (L672-894): dispatches root []any catalog list, {products: []any} envelope, and single-product variant table with ISO-4217 currency formatting. |
| 20 | `universalEngine:universal_delimited_csv_tsv` | `FormatDelimitedTableToMarkdown` | `internal/extract/formatters.go` | `needs-code:custom-markup-parser` | - | `needs-code:custom-markup-parser` | YES | Verified FormatDelimitedTableToMarkdown (L2215-2437): universal RFC 4180 quote-aware delimiter auto-detection & streaming row state machine backing CSV/TSV extraction. |

## 6. Duplicate & Behavioral Clusters

### Cluster Summary by Kind

| Cluster Kind | Clusters | Removable Functions | Notes |
| --- | ---: | ---: | --- |
| `shared-entrypoint` | 5 | 0 | Single Go entry point already reused across >= 2 adapter manifests |
| `ast-exact` | 0 | 0 | 100% identical canonicalized AST SHA-256 structure |
| `ast-near` | 0 | 0 | Near-clone AST token sequences (Levenshtein similarity >= 0.78) |
| `duplicate-helper-island` | 3 | 8 | Duplicated wave* guard, regex, JSON getter, URL, and table helper islands |
| `behavioral-family` | 41 | 399 | Identical (kind, inputKind, outputShape) transformation signature (deduped from removable totals) |
| **Net Deduplicated Removable (`ast-*` + `helper-island`)** | **3** | **8** | **Formatter clones: -0 funcs; Helper islands: -8 funcs** |

### All Clusters

| Cluster ID | Kind | Members | Removable Funcs | Proposed Shared Target | Summary |
| --- | --- | ---: | ---: | --- | --- |
| `shared-entrypoint-01` | `shared-entrypoint` | 3 | 0 | `dsl_preset_html_document(domains, match, extractorId)` | Entry point textMode:html_document ((DeclarativeTwinMatch).formatTextTwinWithExt[case:html_document]) already serves 3 adapters across 4 routes |
| `shared-entrypoint-02` | `shared-entrypoint` | 2 | 0 | `dsl_preset_shopify_catalog_page(domains, match, extractorId)` | Entry point commerceMode:shopify_catalog_page (formatCommerceTwinGo[case:shopify_catalog_page]) already serves 2 adapters across 3 routes |
| `shared-entrypoint-03` | `shared-entrypoint` | 2 | 0 | `dsl_preset_shopify_product(domains, match, extractorId)` | Entry point commerceMode:shopify_product (formatCommerceTwinGo[case:shopify_product]) already serves 2 adapters across 2 routes |
| `shared-entrypoint-04` | `shared-entrypoint` | 2 | 0 | `dsl_preset_shopify_product_js(domains, match, extractorId)` | Entry point commerceMode:shopify_product_js (formatCommerceTwinGo[case:shopify_product_js]) already serves 2 adapters across 2 routes |
| `shared-entrypoint-05` | `shared-entrypoint` | 2 | 0 | `dsl_preset_shopify_html(domains, match, extractorId)` | Entry point htmlMode:shopify_html (extractShopifyProductHTMLDeclHTML) already serves 2 adapters across 2 routes |
| `duplicate-helper-island-01` | `duplicate-helper-island` | 2 | 1 | `shared_negative_shell_guard_func(rawInput, baseURL, extraPatterns)` | 2 wave* copies (2 distinct variants, 231 total LOC) of negative_shell_guard_func. Unify all ~39 `wave*HasCommonNegativeShell` / `wave*HasNegativeHTMLShell` / `isSoftErrorOrBlockedHTML*` functions into one configurable `CheckNegativeHTMLShell(rawHTML, baseURL, opts)` engine backing the DSL `negative-shell-guard` primitive. |
| `duplicate-helper-island-02` | `duplicate-helper-island` | 8 | 7 | `wave_html_meta_jsonld_nextdata_scanners(rawHTML, keyOrType)` | 8 helper functions: Duplicated <title>, <meta>, JSON-LD, and __NEXT_DATA__ extraction helpers across wave*.go |
| `duplicate-helper-island-03` | `duplicate-helper-island` | 8 | 0 | `shared_wave_guard_regex_bank(extraNotFoundPatterns, extraGenericTitles)` | 10 duplicated wave* newLazyRegexp package vars across 10 guard/utility regex roles; consolidating to shared compiled regexes + linear scanners removes 2 LOC and ~2 redundant regexp automata |
| `behavioral-family-01` | `behavioral-family` | 50 | 50 | `dsl_v2_jsonMode_json_to_title_meta_bullets_table_sections_links_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 50 entry points (107 routes) share behavioral signature "jsonMode:json->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-02` | `behavioral-family` | 32 | 32 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_sections_links_records(titleTemplate, selectors, negativeShellGuard, bullets, recordFields)` | 32 entry points (32 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-03` | `behavioral-family` | 30 | 30 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_links_records(titleTemplate, selectors, negativeShellGuard, bullets, recordFields)` | 30 entry points (30 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-04` | `behavioral-family` | 28 | 28 | `dsl_v2_htmlMode_html_dom_to_title_meta_links_records(titleTemplate, selectors, negativeShellGuard, recordFields)` | 28 entry points (28 routes) share behavioral signature "htmlMode:html[dom]->title+meta+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-05` | `behavioral-family` | 22 | 22 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 22 entry points (23 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-06` | `behavioral-family` | 21 | 21 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 21 entry points (21 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-07` | `behavioral-family` | 19 | 19 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 19 entry points (20 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-08` | `behavioral-family` | 18 | 18 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_sections_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 18 entry points (18 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-09` | `behavioral-family` | 17 | 17 | `dsl_v2_jsonMode_json_to_title_meta_bullets_table_links_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 17 entry points (34 routes) share behavioral signature "jsonMode:json->title+meta+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-10` | `behavioral-family` | 13 | 13 | `dsl_v2_jsonMode_json_to_title_bullets_table_sections_links_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 13 entry points (27 routes) share behavioral signature "jsonMode:json->title+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-11` | `behavioral-family` | 11 | 11 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 11 entry points (11 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-12` | `behavioral-family` | 9 | 9 | `dsl_v2_jsonMode_json_to_title_bullets_table_links_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 9 entry points (11 routes) share behavioral signature "jsonMode:json->title+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-13` | `behavioral-family` | 9 | 9 | `dsl_v2_jsonMode_json_to_title_bullets_table_sections_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 9 entry points (18 routes) share behavioral signature "jsonMode:json->title+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-14` | `behavioral-family` | 8 | 8 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_table_sections_links_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 8 entry points (8 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-15` | `behavioral-family` | 7 | 7 | `dsl_v2_jsonMode_json_to_title_meta_bullets_sections_links_records(titleTemplate, rootPath, fieldPaths, bullets, recordFields)` | 7 entry points (18 routes) share behavioral signature "jsonMode:json->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-16` | `behavioral-family` | 7 | 7 | `dsl_v2_jsonMode_json_to_title_meta_bullets_table_sections_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 7 entry points (11 routes) share behavioral signature "jsonMode:json->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-17` | `behavioral-family` | 6 | 6 | `dsl_v2_htmlMode_html_dom_to_title_bullets_links_records(titleTemplate, selectors, negativeShellGuard, bullets, recordFields)` | 6 entry points (6 routes) share behavioral signature "htmlMode:html[dom]->title+bullets+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-18` | `behavioral-family` | 6 | 6 | `dsl_v2_htmlMode_html_dom_to_title_meta_table_sections_links_records(titleTemplate, selectors, negativeShellGuard, arrayOrRowSelector, columns, recordFields)` | 6 entry points (6 routes) share behavioral signature "htmlMode:html[dom]->title+meta+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-19` | `behavioral-family` | 6 | 6 | `dsl_v2_jsonMode_json_to_title_table_links_records(titleTemplate, rootPath, fieldPaths, arrayOrRowSelector, columns, recordFields)` | 6 entry points (10 routes) share behavioral signature "jsonMode:json->title+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-20` | `behavioral-family` | 5 | 5 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_table_sections_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 5 entry points (5 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-21` | `behavioral-family` | 5 | 5 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_sections_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, recordFields)` | 5 entry points (5 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-22` | `behavioral-family` | 5 | 5 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_sections_links_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, recordFields)` | 5 entry points (5 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-23` | `behavioral-family` | 5 | 5 | `dsl_v2_textMode_xml_to_title_meta_table_links_records(titleTemplate, arrayOrRowSelector, columns, recordFields)` | 5 entry points (15 routes) share behavioral signature "textMode:xml->title+meta+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-24` | `behavioral-family` | 4 | 4 | `dsl_v2_commerceMode_json_to_title_meta_bullets_table_sections_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 4 entry points (9 routes) share behavioral signature "commerceMode:json->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-25` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_dom_to_title_bullets_table_sections_links_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 4 entry points (5 routes) share behavioral signature "htmlMode:html[dom]->title+bullets+table+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-26` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_dom_to_title_meta(titleTemplate, selectors, negativeShellGuard)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[dom]->title+meta"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-27` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_dom_to_title_meta_sections_links_records(titleTemplate, selectors, negativeShellGuard, recordFields)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[dom]->title+meta+sections+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-28` | `behavioral-family` | 4 | 4 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 4 entry points (4 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-29` | `behavioral-family` | 4 | 4 | `dsl_v2_jsonMode_json_to_title_bullets_table_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 4 entry points (8 routes) share behavioral signature "jsonMode:json->title+bullets+table+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-30` | `behavioral-family` | 3 | 3 | `dsl_v2_commerceMode_json_to_title_bullets_table_links_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (5 routes) share behavioral signature "commerceMode:json->title+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-31` | `behavioral-family` | 3 | 3 | `dsl_v2_commerceMode_json_to_title_meta_bullets_table_sections(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns)` | 3 entry points (5 routes) share behavioral signature "commerceMode:json->title+meta+bullets+table+sections"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-32` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_sections(titleTemplate, selectors, negativeShellGuard, bullets)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+sections"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-33` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_sections_records(titleTemplate, selectors, negativeShellGuard, bullets, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-34` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_dom_to_title_meta_bullets_table_links_records(titleTemplate, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (5 routes) share behavioral signature "htmlMode:html[dom]->title+meta+bullets+table+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-35` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_links(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+links"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-36` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_bullets_table_sections_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-37` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_links_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+links+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-38` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_dom_to_title_meta_records(titleTemplate, jsonLdTypes, selectors, negativeShellGuard, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+dom]->title+meta+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-39` | `behavioral-family` | 3 | 3 | `dsl_v2_htmlMode_html_jsonld_hydration_dom_to_title_meta_bullets_sections_records(titleTemplate, jsonLdTypes, hydrationKey, selectors, negativeShellGuard, bullets, recordFields)` | 3 entry points (3 routes) share behavioral signature "htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-40` | `behavioral-family` | 3 | 3 | `dsl_v2_jsonMode_json_to_title_meta_bullets_table_records(titleTemplate, rootPath, fieldPaths, bullets, arrayOrRowSelector, columns, recordFields)` | 3 entry points (4 routes) share behavioral signature "jsonMode:json->title+meta+bullets+table+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |
| `behavioral-family-41` | `behavioral-family` | 3 | 3 | `dsl_v2_jsonMode_json_to_title_records(titleTemplate, rootPath, fieldPaths, recordFields)` | 3 entry points (4 routes) share behavioral signature "jsonMode:json->title+records"; expressible via declarative DSL v2 template + per-adapter field/selector mappings |

## 7. `wave*.go` & `round2_*.go` File Footprint

Per-file function / LOC / byte counts are in the git-ignored `docs/adapters/INVENTORY.full.md` (run `go run ./cmd/adapterinv`).

## 8. Pure-Data Declarative Adapters (Zero Custom Go Entry Points)

| Adapter ID | Category | Twin Routes | HTML Routes | Declarative Modes | Universal |
| --- | --- | ---: | ---: | --- | :---: |
| `accela-citizen-access` | `public-records` | 0 | 1 | `dsl_v2` | yes |
| `agenda-portal-pack` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `algolia` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `ap-news` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `appfolio-listings` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `apple-app-store` | `developer` | 0 | 1 | `dom` | no |
| `arcgis` | `public-records` | 1 | 0 | `json_dsl` | yes |
| `arcgis-hub` | `public-records` | 2 | 1 | `dsl_v2` | yes |
| `artifact-hub` | `developer` | 2 | 1 | `dsl_v2` | no |
| `arxiv` | `research-health` | 0 | 1 | `dom` | no |
| `back-market-swappa` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bamboohr-breezy-recruitee` | `jobs` | 6 | 0 | `json_dsl`, `xml:items_table` | no |
| `bazaarvoice` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `bbb` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bicycle-blue-book` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `bicycleretailer` | `commerce-social` | 0 | 1 | `dom` | no |
| `bitbucket-cloud` | `developer` | 2 | 1 | `dsl_v2` | no |
| `bloomreach-discovery` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `bluesky-thread` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `bumm-de` | `commerce-social` | 0 | 1 | `dom` | no |
| `bundlephobia-packagephobia` | `developer` | 3 | 1 | `dsl_v2` | no |
| `cargo-ebike-oems` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `carrier-tracking-official` | `commerce-social` | 3 | 0 | `dsl_v2` | yes |
| `cbo` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `chairish-1stdibs` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `civicclerk` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `ckan` | `public-records` | 4 | 0 | `json_dsl` | no |
| `clinicaltrials` | `research-health` | 0 | 1 | `dom` | no |
| `constructor-io` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `cornell-lii` | `public-records` | 0 | 1 | `dom` | no |
| `coveo` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `cpsc-recalls` | `public-records` | 1 | 1 | `dom`, `json_dsl` | no |
| `crates-io` | `developer` | 1 | 0 | `json_dsl` | no |
| `creator-digital-stores` | `commerce-social` | 0 | 2 | `dsl_v2` | yes |
| `dev-to` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `dining-reservations` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `discourse-topic` | `commerce-social` | 1 | 0 | `json_dsl` | yes |
| `docker-hub` | `developer` | 4 | 0 | `json_dsl` | no |
| `docs-rs` | `developer` | 0 | 1 | `dsl_v2` | no |
| `doi-crossref` | `research-health` | 1 | 0 | `json_dsl` | no |
| `endoflife-date` | `developer` | 3 | 1 | `dsl_v2` | no |
| `enterprise-ats` | `jobs` | 2 | 2 | `dom`, `json_dsl` | no |
| `everycrsreport` | `public-records` | 3 | 1 | `dsl_v2` | no |
| `faa-registry` | `public-records` | 0 | 1 | `dsl_v2` | no |
| `federal-register` | `public-records` | 1 | 0 | `json_dsl` | no |
| `first-epss` | `developer` | 1 | 0 | `dsl_v2` | no |
| `gannett-usatoday-network` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `gao-reports` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `gem-ats` | `jobs` | 2 | 0 | `json_dsl` | no |
| `gerrit` | `developer` | 1 | 0 | `dsl_v2` | yes |
| `gitlab-forgejo` | `developer` | 2 | 1 | `dom`, `json_dsl` | no |
| `goodreads` | `commerce-social` | 0 | 2 | `dom` | no |
| `google-play` | `developer` | 0 | 1 | `dom` | no |
| `gov-wordpress-newsrooms` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `greenhouse-lever-boards` | `jobs` | 4 | 0 | `json_dsl` | no |
| `gsa-site-scanning` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `hackernews` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `healthcare-gov-marketplace` | `research-health` | 2 | 1 | `dsl_v2` | no |
| `hex-pm` | `developer` | 1 | 0 | `json_dsl` | no |
| `homebrew-formulae` | `developer` | 2 | 0 | `json_dsl` | no |
| `huggingface` | `genai` | 4 | 0 | `dsl_v2` | no |
| `internet-archive` | `genai` | 1 | 0 | `json_dsl` | no |
| `javadoc-dokka` | `developer` | 1 | 1 | `dsl_v2` | yes |
| `jazzhr` | `jobs` | 1 | 0 | `xml:items_table` | no |
| `jsr-io` | `developer` | 0 | 1 | `markdown_clean:jsr_io` | no |
| `judge-me` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `kalkhoff-bikes` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `klevu` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `legislation-gov-uk` | `public-records` | 0 | 1 | `dom` | no |
| `legistar` | `public-records` | 2 | 0 | `json_dsl` | no |
| `litespeed` | `commerce-social` | 0 | 1 | `dom` | no |
| `lobsters` | `commerce-social` | 1 | 0 | `json_dsl` | no |
| `local-classifieds-marketplaces` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `market-quotes-pack` | `finance` | 3 | 0 | `dsl_v2` | no |
| `mastodon-status` | `commerce-social` | 1 | 0 | `json_dsl` | yes |
| `maven-central` | `developer` | 2 | 0 | `json_dsl` | no |
| `mediawiki` | `commerce-social` | 0 | 1 | `markdown_clean:mediawiki` | yes |
| `meetup-luma` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `nhtsa-vpic-recalls` | `public-records` | 3 | 0 | `json_dsl` | no |
| `nist-nvd` | `developer` | 1 | 0 | `json_dsl` | no |
| `npm-registry` | `developer` | 4 | 0 | `json_dsl` | no |
| `okendo` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `openalex` | `research-health` | 1 | 0 | `json_dsl` | no |
| `openfda` | `research-health` | 1 | 0 | `json_dsl` | no |
| `openfoodfacts` | `commerce-social` | 0 | 1 | `dom` | no |
| `openrouter` | `genai` | 1 | 0 | `json_dsl` | no |
| `osv-ghsa` | `developer` | 2 | 0 | `json_dsl` | no |
| `packagist` | `developer` | 1 | 0 | `json_dsl` | no |
| `peer-resale-fashion` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `peertube` | `commerce-social` | 4 | 1 | `dsl_v2` | yes |
| `pinkbike-buysell` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `pinpoint` | `jobs` | 2 | 0 | `json_dsl` | no |
| `pkg-go-dev` | `developer` | 0 | 1 | `dom` | no |
| `pm-listing-widgets` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `polymarket` | `finance` | 1 | 0 | `json_dsl` | no |
| `popmenu` | `commerce-social` | 0 | 1 | `dsl_v2` | yes |
| `powerreviews` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `primegov` | `public-records` | 2 | 1 | `dsl_v2` | no |
| `product-feed-discovery` | `commerce-social` | 1 | 0 | `dsl_v2` | yes |
| `pubchem` | `research-health` | 1 | 1 | `dom`, `json_dsl` | no |
| `public-booking` | `commerce-social` | 2 | 1 | `dsl_v2` | no |
| `public-job-feeds` | `jobs` | 12 | 0 | `json_dsl`, `xml:items_table` | no |
| `pubmed-pmc` | `research-health` | 2 | 1 | `dom`, `json_dsl`, `xml:jats_article` | no |
| `pypi-project` | `developer` | 0 | 1 | `dom` | no |
| `race-results-pack` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `readthedocs-sphinx` | `developer` | 0 | 1 | `dsl_v2` | yes |
| `rebuy-searchanise` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `reverb` | `commerce-social` | 4 | 0 | `dsl_v2` | no |
| `rippling` | `jobs` | 1 | 1 | `embedded_json`, `json_dsl` | no |
| `rubygems` | `developer` | 1 | 0 | `json_dsl` | no |
| `sap-rmk-jibe` | `jobs` | 2 | 1 | `json_dsl`, `xml:items_table`, `xml_items_table` | yes |
| `searchspring` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `sec-edgar` | `finance` | 1 | 0 | `json_dsl` | no |
| `security-txt` | `developer` | 1 | 0 | `dsl_v2` | yes |
| `shopify-filter-apps` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `socrata` | `public-records` | 1 | 0 | `json_dsl` | yes |
| `sourceforge-launchpad` | `developer` | 3 | 1 | `dsl_v2` | no |
| `sram-models` | `commerce-social` | 0 | 1 | `dom` | no |
| `ssrn-nber` | `research-health` | 0 | 1 | `dsl_v2` | no |
| `stockist` | `commerce-social` | 2 | 1 | `dsl_v2` | yes |
| `storemapper` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `storerocket` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `teamtailor` | `jobs` | 1 | 0 | `xml:items_table` | no |
| `terraform-registry` | `developer` | 6 | 0 | `json_dsl` | no |
| `tq-ebike` | `commerce-social` | 0 | 1 | `dom` | no |
| `trustpilot` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `tyler-energov` | `public-records` | 1 | 1 | `dsl_v2` | yes |
| `us-ebike-oems` | `commerce-social` | 0 | 1 | `dsl_v2` | no |
| `usaspending` | `public-records` | 1 | 0 | `json_dsl` | no |
| `usgs-earthquakes` | `research-health` | 2 | 0 | `dsl_v2` | no |
| `usps-addresses` | `public-records` | 1 | 1 | `dsl_v2` | no |
| `va-lighthouse-facilities` | `research-health` | 1 | 1 | `dsl_v2` | no |
| `wikidata-openlibrary` | `research-health` | 2 | 0 | `json_dsl` | no |
| `wordpress-org-plugins` | `developer` | 1 | 1 | `dsl_v2` | no |
| `workable` | `jobs` | 2 | 0 | `json_dsl` | no |
| `ycombinator` | `finance` | 1 | 1 | `embedded_json`, `json_dsl` | no |
| `yext-locator` | `commerce-social` | 2 | 1 | `dsl_v2` | yes |
| `yotpo` | `commerce-social` | 1 | 1 | `dsl_v2` | yes |
| `zendesk-hc` | `developer` | 3 | 0 | `json_dsl` | no |

## 9. Complete Go Entry Points Inventory

| Entry Point ID | Go Function | File | Adapters / Routes | Fixtures | Behavioral Shape | Expressibility | Missing Primitives |
| --- | --- | --- | ---: | ---: | --- | --- | --- |
| `commerceMode:big_cartel_json` | `catalog.FormatBigCartelJSON` | `internal/catalog/wave2b_commerce.go` | 1 / 2 | 1 | `commerceMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:bigcommerce_sitemap` | `catalog.FormatBigCommerceXMLSitemap` | `internal/catalog/bigcommerce.go` | 1 / 1 | 0 | `commerceMode:xml->title+table+links+records` | `needs-primitive:parse-json-in-string` | `date-format`, `multi-shape-dispatch`, `parse-json-in-string`, `xml-feed-namespaces` |
| `commerceMode:ecwid_v3_json` | `catalog.FormatEcwidV3JSON` | `internal/catalog/wave2b_commerce.go` | 1 / 2 | 1 | `commerceMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:hcl_wcs_product` | `catalog.FormatHCLWCSProductJSON` | `internal/catalog/wave2a_commerce.go` | 1 / 2 | 0 | `commerceMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:currency-format` | `currency-format` |
| `commerceMode:lightspeed_ecom_json` | `catalog.FormatLightspeedEcomJSON` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `commerceMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:medusa_product` | `catalog.FormatMedusaProductJSON` | `internal/catalog/wave2b_commerce.go` | 1 / 2 | 1 | `commerceMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `number-format` |
| `commerceMode:oracle_commerce_product` | `catalog.FormatOracleCommerceProductJSON` | `internal/catalog/wave2a_commerce.go` | 1 / 3 | 1 | `commerceMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:prestashop_quickview` | `catalog.FormatPrestaShopQuickviewJSON` | `internal/catalog/wave2b_commerce.go` | 1 / 1 | 0 | `commerceMode:json->title` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:saleor_graphql` | `catalog.FormatSaleorGraphQLJSON` | `internal/catalog/wave2b_commerce.go` | 1 / 1 | 1 | `commerceMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:sap_occ_product` | `catalog.FormatSAPOCCProductJSON` | `internal/catalog/wave2a_commerce.go` | 1 / 3 | 0 | `commerceMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:shopify_catalog_page` | `formatCommerceTwinGo[case:shopify_catalog_page]` | `internal/extract/declarative.go` | 2 / 3 | 0 | `commerceMode:json->title+table` | `needs-primitive:date-format` | `date-format` |
| `commerceMode:shopify_product` | `formatCommerceTwinGo[case:shopify_product]` | `internal/extract/declarative.go` | 2 / 2 | 0 | `commerceMode:json->title+meta+bullets+table+sections` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `currency-format`, `date-format`, `lookup-switch`, `string-split-join` |
| `commerceMode:shopify_product_js` | `formatCommerceTwinGo[case:shopify_product_js]` | `internal/extract/declarative.go` | 2 / 2 | 1 | `commerceMode:json->title+meta+bullets+table+sections` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `currency-format`, `date-format`, `lookup-switch`, `string-split-join` |
| `commerceMode:spree_solidus_json` | `catalog.FormatSpreeSolidusJSON` | `internal/catalog/wave2b_commerce.go` | 1 / 2 | 0 | `commerceMode:json->title` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `date-format`, `multi-shape-dispatch` |
| `commerceMode:vtex_product` | `catalog.FormatVTEXProductJSON` | `internal/catalog/wave2a_commerce.go` | 1 / 3 | 1 | `commerceMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `commerceMode:woocommerce_catalog_page` | `formatCommerceTwinGo[case:woocommerce_catalog_page]` | `internal/extract/declarative.go` | 1 / 1 | 0 | `commerceMode:json->title+table` | `needs-primitive:lookup-switch` | `lookup-switch` |
| `commerceMode:woocommerce_product` | `formatCommerceTwinGo[case:woocommerce_product]` | `internal/extract/declarative.go` | 1 / 1 | 0 | `commerceMode:json->title+meta+bullets+table+sections` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `date-format`, `lookup-switch`, `string-split-join` |
| `htmlMode:acalog_html` | `wave3EduExtractAcalogHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+bullets+sections+links+records` | `needs-primitive:string-split-join` | `negative-shell-guard`, `string-split-join` |
| `htmlMode:aftership_tracking_html` | `wave3StoreExtractAfterShipHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:airnow_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:amlegal_html` | `wave2cLawExtractMunicipalCodeHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:api_docs_portal_html` | `wave2dDevRunAPIDocsPortalHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:arc_xp_html` | `runWave2aHTMLMode[case:arc_xp_html]` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `multi-shape-dispatch` |
| `htmlMode:association_ams_html` | `wave3CommExtractAssociationAMSHTML` | `internal/extract/wave3_community.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `lookup-switch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:auto_dealer_html` | `wave2cHTExtractAutoDealerHTML` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `date-format`, `html-select-all`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:auto_parts_fitment_html` | `wave2dRetailRunAutoPartsFitmentHTML` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-filter`, `html-table-kv`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:bandcamp_html` | `wave3MediaExtractBandcampHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:bea_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bentobox_html` | `wave3PRIRExtractBentoBoxHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:bgp_he_html` | `wave3SecExtractBGPHEHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bicycle_brake_docs_html` | `wave3CycExtractComponentSpecHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-group-by`, `html-table-kv`, `kv-object-table`, `negative-shell-guard` |
| `htmlMode:bicycle_tire_specs_html` | `wave3CycExtractBicycleTireSpecsHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join`, `unit-bytes-duration` |
| `htmlMode:big_cartel_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:bigcommerce_html` | `catalog.ExtractBigCommerceHTML` | `internal/catalog/bigcommerce.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-filter`, `currency-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch` |
| `htmlMode:bike_index_html` | `runBikeIndexHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bikereg_usacycling_html` | `wave3CommExtractSportsEventJSONLD` | `internal/extract/wave3_community.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:biorxiv_medrxiv_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:bis_entity_list_html` | `wave3TradeExtractBISEntityListHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:blackboard_wcm_html` | `wave3EduExtractBlackboardWCMHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:array-filter` | `array-filter`, `date-format`, `negative-shell-guard` |
| `htmlMode:bls_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bosch_help_html` | `runBoschHelpExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+bullets+sections+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:branded_tracking_pack_html` | `wave3StoreExtractBrandedTrackingHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:brightcove_html` | `wave2dRunVideoHTMLWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:brightspot_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:bts_transtats_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:bugzilla_html` | `wave3DevExtractBugzillaHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:bullhorn_portal_html` | `wave3JobsExtractBullhornHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:canvas_public_html` | `wave3EduExtractCanvasPublicHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:cbp_cross_html` | `wave3TradeExtractCBPCrossHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cdc_wonder_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:census_foreign_trade_html` | `wave3TradeExtractCensusForeignTradeHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:census_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cert_transparency_html` | `wave3SecExtractCertTransparencyHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cfpb_complaints_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:chambermaster_html` | `round2RunChamberMaster` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:changelog_roadmap_html` | `runChangelogRoadmapHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-filter`, `date-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `multi-shape-dispatch`, `slug-case-format` |
| `htmlMode:chocolatey_html` | `wave2dDevRunChocolateyHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:string-split-join` | `negative-shell-guard`, `string-split-join` |
| `htmlMode:chrome_web_store_html` | `wave3DevExtractCWSHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:string-split-join` | `negative-shell-guard`, `string-split-join` |
| `htmlMode:chronicling_america_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cisa_advisories_html` | `wave3SecExtractCISAAdvisoriesHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `negative-shell-guard` |
| `htmlMode:cisa_kev_html` | `wave3SecExtractCISAKEVHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:civicplus_agenda_html` | `round2RunCivicPlusAgenda` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:civitai_html` | `wave2dDevRunCivitaiHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[hydration+dom]->title+meta+bullets+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:classic_forum_pack_html` | `runClassicForumPackHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `slug-case-format`, `string-split-join` |
| `htmlMode:cms_data_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cocoapods_html` | `wave2dDevRunCocoaPodsHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:string-split-join` | `negative-shell-guard`, `string-split-join` |
| `htmlMode:college_scorecard_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:company_newsrooms_html` | `wave3PRIRExtractCompanyNewsroomsHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:confluence_public_html` | `runConfluencePublicHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+bullets+links` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:congress_gov_html` | `wave2cLawRunGenericLawPortalHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:copyright_office_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:core_ac_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:costco_sams_club_html` | `wave2UpgradedExtractCostcoSamsClubHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:county_assessor_html` | `wave2dLocalRunCountyAssessorHTMLWithPlatforms` | `internal/extract/wave2d_local.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `date-format`, `html-select-all`, `html-table-kv`, `kv-object-table`, `negative-shell-guard`, `number-format` |
| `htmlMode:coursedog_html` | `wave3EduExtractCoursedogHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:courseleaf_courses_html` | `round2RunCourseLeaf` | `internal/extract/round2_platforms_html.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:courtlistener_html` | `wave2cLawRunGenericLawPortalHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cpsc_ebike_battery_html` | `runCpscEbikeBatteryHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `date-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:cpsc_ebike_incidents_html` | `wave3CyclingExtractCPSCPublicSearchHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cran_html` | `wave2dDevRunCranHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:cve_org_html` | `wave3SecExtractCVEOrgHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:dailymed_html` | `wave2cHTExtractDailyMedHTML` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:datacite_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:dblp_html` | `wave3ScholarlyExtractDBLPHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:deps_dev_html` | `wave2dDevRunDepsDevHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:discogs_html` | `wave3MediaExtractDiscogsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:doe_osti_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:dol_enforcement_html` | `wave3K1ExtractDOLHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:dover_html` | `runDoverHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[hydration+dom]->title+table+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch` |
| `htmlMode:dpla_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:e_bike_state_laws_html` | `wave3CyclingExtractEBikeStateLawsHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `lookup-switch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:ebike_drive_systems_html` | `wave3CycExtractEBikeDriveHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ebike_state_laws_html` | `runEbikeStateLawsHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:ecode360_html` | `wave2cLawExtractMunicipalCodeHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:ecwid_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:edge_cloud_changelog_html` | `wave2dDevRunChangelogHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:edlio_thrillshare_html` | `wave3EduExtractEdlioThrillshareHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:array-filter` | `array-filter`, `negative-shell-guard` |
| `htmlMode:edu_job_boards_html` | `wave3JobsExtractEduJobBoardsHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:edx_coursera_html` | `wave3EduExtractCourseJSONLDCore` | `internal/extract/wave3_edu.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:eeoc_litigation_html` | `wave3K1ExtractEEOCHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:eia_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:electronics_retail_specs_html` | `wave2dRetailRunElectronicsSpecsHTML` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-filter`, `html-select-all`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:energy_star_html` | `wave3GTINExtractEnergyStarHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:enterprise_ats_full_html` | `wave2dJobsExtractEnterpriseATSHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 6 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:epa_echo_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:exploit_db_html` | `wave3SecExtractExploitDBHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+records` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:farcaster_html` | `wave3SocialExtractFarcasterHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:fcc_ecfs_html` | `wave3K1ExtractFCCECFSHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fcc_id_html` | `wave3GTINExtractFCCIDHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:fcc_test_report_html` | `wave3GTINExtractFCCTestReportHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:fcc_uls_html` | `wave3K1ExtractFCCULSHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fdic_bankfind_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fec_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fed_h15_html` | `wave3FinExtractFedH15HTML` | `internal/extract/wave3_finance.go` | 1 / 2 | 0 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fediverse_pack_html` | `wave3CommExtractFediversePackHTML` | `internal/extract/wave3_community.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `lookup-switch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:ferc_nrc_dockets_html` | `wave3K1ExtractFERCNRCHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ffiec_cdr_html` | `wave3FinExtractFFIECCDRHTML` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `date-format`, `html-select-all`, `html-table-kv`, `lookup-switch`, `negative-shell-guard` |
| `htmlMode:finalsite_html` | `wave3EduExtractFinalsiteHTML` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:financial_regulators_html` | `wave3K1ExtractFinRegHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:fmcsa_safer_html` | `wave2cHTExtractFMCSASaferHTML` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-table-kv` | `date-format`, `html-select-all`, `html-table-kv`, `lookup-switch`, `negative-shell-guard` |
| `htmlMode:fox_ridefox_html` | `wave3CycExtractFoxRidefoxHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:fpds_sam_awards_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:fred_html` | `wave2cEconExtractFredHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-filter`, `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:freshdesk_portal_html` | `runFreshdeskPortalHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-primitive:html-select-all` | `array-filter`, `date-format`, `html-select-all`, `multi-shape-dispatch` |
| `htmlMode:ftc_cases_html` | `wave3K1ExtractFTCHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:genius_lyrics_html` | `wave3MediaExtractGeniusLyricsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:geometrygeeks_99spokes_html` | `wave3CyclingExtractGeometryGeeks99SpokesHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:giant_liv_html` | `runGiantLivHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+links` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv` |
| `htmlMode:gist_files` | `runGistExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections` | `needs-primitive:html-select-all` | `html-select-all` |
| `htmlMode:gorgias_reamaze_html` | `wave3StoreExtractGorgiasReamazeHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:govdelivery_html` | `wave3GovExtractGovDeliveryHTML` | `internal/extract/wave3_gov.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:grants_gov_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:gs1_us_html` | `wave3GTINExtractGS1USHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:hardware_farm_specs_html` | `wave2dRetailRunHardwareFarmSpecsHTML` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-filter`, `currency-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:hcl_wcs_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:headless_commerce_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:healthcare_careers_html` | `wave3JobsExtractHealthcareCareersHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:helpscout_docs_html` | `runHelpScoutDocsHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:home_depot_lowes_html` | `wave2dRetailRunHomeDepotLowesHTML` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:home_goods_jsonld_html` | `wave2dRetailRunHomeGoodsJSONLDHTML` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:hourly_smb_ats_html` | `wave2dJobsExtractHourlySMBHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:hrsa_samhsa_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:hubspot_cms_html` | `runHubSpotCMSHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:hud_fhfa_html` | `wave2dLocalRunHUDFHFAHTML` | `internal/extract/wave2d_local.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:icims_portal` | `parseIcimsPortalHTMLDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:idx_broker_showcase_html` | `wave3PRIRExtractIDXShowcaseHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:ifixit_html` | `wave3CycExtractIFixitHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:igdb_html` | `wave3MediaExtractSchemaEntityHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:imdb_datasets_html` | `wave3MediaExtractIMDbDatasetsHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:import_alerts_fda_aphis_html` | `wave3TradeExtractImportAlertsHTML` | `internal/extract/wave3_trade.go` | 1 / 2 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-filter`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:intercom_help_html` | `runIntercomHelpHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:ir_portal_pack_html` | `wave3PRIRExtractIRPortalPackHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:irs_teos_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:job_boards_jsonld_html` | `round2RunJobBoards` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:jotform_html` | `wave2dSportsExtractJotformHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `negative-shell-guard` |
| `htmlMode:junar_tyler_html` | `wave3GovExtractJunarTylerHTML` | `internal/extract/wave3_gov.go` | 1 / 1 | 5 | `htmlMode:html[dom]->title+meta+bullets+table+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:jwplayer_html` | `wave2dRunVideoHTMLWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:kaggle_html` | `wave2dDevRunKaggleHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:kb_platform_pack_html` | `runKBPlatformPackHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-filter`, `date-format`, `html-select-all`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:klaviyo_attentive_forms_html` | `wave3StoreExtractKlaviyoAttentiveHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:laserfiche_missing_repo_html` | `round2RunLaserficheCrawlerPreRender` | `internal/extract/round2_laserfiche.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:legacy_cart_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:lemmy_html` | `wave3CommExtractLemmyHTML` | `internal/extract/wave3_community.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `lookup-switch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:lightspeed_ecom_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:loc_gov_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:mcp_directory_html` | `wave2dDevRunMCPDirectoryHTML` | `internal/extract/wave2d_dev.go` | 1 / 3 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:medium_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:medlineplus_html` | `wave2cHTExtractMedlinePlusHTML` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:medusa_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:midmarket_career_html` | `wave2dJobsExtractMidmarketHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:mitre_attack_html` | `wave3SecExtractMitreAttackHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:mitre_cwe_capec_html` | `wave3SecExtractMitreCWECAPECHTML` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:mlb_statsapi_html` | `wave2dSportsExtractGenericNewsSportsHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:modern_community_pack_html` | `runModernCommunityPackHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:msrb_emma_html` | `wave3FinExtractMSRBEmmaHTML` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:mtb_geometry_brands_html` | `wave3CyclingExtractMTBGeometryHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:multifamily_portals_html` | `wave3PRIRExtractMultifamilyHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `currency-format`, `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:municipal_cms_html` | `wave3GovExtractMunicipalCMSHTML` | `internal/extract/wave3_gov.go` | 1 / 1 | 4 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `number-format` |
| `htmlMode:municode_html` | `wave2cLawExtractMunicipalCodeHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:musicbrainz_html` | `wave3MediaExtractMusicBrainzHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:nasa_ads_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:national_archives_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ncaa_espn_html` | `wave2UpgradedExtractNcaaEspnHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:nces_ipeds_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ncua_html` | `wave2cMoneyRunNCUAHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:neogov_html` | `wave3JobsExtractNeoGovHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:newsletter_archives_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:newswire_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:nhl_api_html` | `wave2dSportsExtractGenericNewsSportsHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:nih_reporter_html` | `wave3ScholarlyExtractGrantAwardHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:nlrb_cases_html` | `wave3K1ExtractNLRBHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:noaa_ncei_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:noaa_tides_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:notion_public_site_html` | `runNotionPublicSiteHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+links` | `already-expressible` | - |
| `htmlMode:nppes_npi_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:npr_pbs_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:nps_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:nsf_awards_html` | `wave3ScholarlyExtractGrantAwardHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:nyt_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:ofac_html` | `wave3TradeExtractScreeningPortalHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:open_icecat_html` | `wave3GTINExtractOpenIcecatHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:open_product_wikidata_html` | `wave3GTINExtractOpenProductWikidataHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:opencorporates_html` | `wave2cMoneyRunOpenCorporatesHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `date-format`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:opengov_html` | `wave3GovExtractOpenGovHTML` | `internal/extract/wave3_gov.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `negative-shell-guard`, `number-format` |
| `htmlMode:openstreetmap_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:oracle_commerce_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:orcid_html` | `wave3ScholarlyExtractORCIDHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:osha_establishment_html` | `wave3K1ExtractOSHAHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:outdoor_retail_specs_html` | `runOutdoorRetailSpecsHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:oversight_gov_html` | `wave3K1ExtractOversightHTML` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:pacer_case_locator_html` | `wave2UpgradedExtractPacerHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:paradox_olivia_html` | `wave3JobsExtractParadoxHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:park_tool_html` | `wave3CycExtractParkToolHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:patreon_public_html` | `wave3SocialExtractPatreonHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-table-kv`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:paylocity_html` | `runPaylocityHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+table+links+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch` |
| `htmlMode:podcast_index_html` | `wave3MediaExtractSchemaEntityHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:podcasts_apple_html` | `wave2dRunApplePodcastsHTML` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:prestashop_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `negative-shell-guard` |
| `htmlMode:product_hunt_html` | `wave3SocialExtractProductHuntHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:prop65_warnings_html` | `wave3GTINExtractProp65WarningsHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:propublica_nonprofit_html` | `wave2cMoneyRunProPublicaHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->prose` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:public_bid_html` | `wave3GovExtractPublicBidHTML` | `internal/extract/wave3_gov.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:public_share_html` | `wave2dSportsExtractPublicShareHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:puppet_forge_html` | `wave3DevExtractPuppetForgeHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-code:streaming-partial-json` | - |
| `htmlMode:q4_ir_html` | `wave3PRIRExtractQ4IRHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:qbp_frame_brands_html` | `wave3CyclingExtractQBPFrameHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:recharge_bold_subscriptions_html` | `wave3StoreExtractRechargeBoldHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:recreation_gov_html` | `wave2cScienceExtractRecreationGovHTML` | `internal/extract/wave2c_science.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `number-format` |
| `htmlMode:reddit_shreddit` | `runRedditShredditExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections` | `needs-primitive:html-select-all` | `html-select-all` |
| `htmlMode:regulations_gov_html` | `wave2cLawRunGenericLawPortalHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:replicate_html` | `wave2dDevRunReplicateHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:repology_html` | `wave2dDevRunRepologyHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+table+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:research_repo_pack_html` | `wave3ScholarlyExtractRepoPackHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:ror_html` | `wave3ScholarlyExtractRORHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:rumble_odysee_html` | `wave2dRunRumbleOdyseeHTML` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->prose` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:saleor_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:salesforce_knowledge_html` | `runSalesforceKnowledgeHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:sam_gov_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:sap_occ_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:schema_course_html` | `wave3EduExtractCourseJSONLDCore` | `internal/extract/wave3_edu.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_dataset_html` | `wave3SchemaExtractDataset` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_event_html` | `round2RunSchemaEvent` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_faq_howto_html` | `wave3SchemaExtractFAQHowTo` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_localbusiness_html` | `round2RunSchemaLocalBusiness` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_medical_html` | `wave3SchemaExtractMedical` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_menu_html` | `wave3PRIRExtractSchemaMenuHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_recipe_html` | `round2RunSchemaRecipe` | `internal/extract/round2_platforms_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:schema_software_app_html` | `wave3SchemaExtractSoftwareApp` | `internal/extract/wave3_schema.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:schema_vehicle_html` | `wave3SchemaExtractVehicle` | `internal/extract/wave3_schema.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+hydration+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:semantic_scholar_html` | `wave3ScholarlyExtractAcademicMetaHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard` |
| `htmlMode:senate_lda_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:servicenow_kb_html` | `runServiceNowKBHTML` | `internal/extract/wave2b_help_centers.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:setlist_lastfm_html` | `wave3MediaExtractSetlistLastfmHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:sfcc_html` | `catalog.ExtractSFCCProductHTML` | `internal/catalog/sfcc.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv` |
| `htmlMode:sheldon_brown_html` | `wave3CyclingExtractSheldonBrownHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `kv-object-table`, `negative-shell-guard` |
| `htmlMode:shopify_html` | `extractShopifyProductHTMLDeclHTML` | `internal/extract/declarative_html.go` | 2 / 2 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `number-format`, `string-split-join` |
| `htmlMode:shopify_hydrogen_html` | `wave3StoreExtractHydrogenHTML` | `internal/extract/wave3_store_addons.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `currency-format`, `date-format`, `html-select-all`, `hydration-balanced-json`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:shopware_magento_html` | `catalog.ExtractShopwareOrMagentoHTML` | `internal/catalog/shopware_magento.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-group-by`, `currency-format`, `html-select-all`, `html-table-kv`, `hydration-balanced-json`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:sitecore_jss_html` | `runSitecoreJSSHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+bullets+sections+links` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:slideshare_html` | `wave2dSportsExtractSlideShareHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:smartetailing_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:smb_ats_full_html` | `wave3JobsExtractSMBAtsFullHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:smithsonian_open_access_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:snapcraft_html` | `wave2dDevRunSnapcraftHTML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:speakerdeck_html` | `wave2dSportsExtractSpeakerDeckHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:specialized_html` | `runSpecializedHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `currency-format`, `html-select-all`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:specialized_turbo_support_html` | `wave3CycExtractSpecializedTurboSupportHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard`, `nested-sections` |
| `htmlMode:spotify_html` | `wave3MediaExtractSpotifyHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:spree_solidus_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:square_online_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `negative-shell-guard` |
| `htmlMode:square_toast_menu_html` | `wave3PRIRExtractSquareToastMenuHTML` | `internal/extract/wave3_prop_rest_ir.go` | 1 / 1 | 1 | `htmlMode:html[hydration+dom]->title+meta+bullets+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `htmlMode:squarespace_html` | `catalog.ExtractSquarespaceCommerceHTML` | `internal/catalog/squarespace.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+table+sections+links+records` | `needs-primitive:html-select-all` | `currency-format`, `html-select-all`, `multi-shape-dispatch` |
| `htmlMode:sram_docs_html` | `runSramDocsExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links` | `needs-primitive:hydration-balanced-json` | `array-dedupe-merge`, `array-group-by`, `html-select-all`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `string-split-join` |
| `htmlMode:stackexchange_html` | `runStackExchangeExtractorDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+sections` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `array-sort`, `html-select-all`, `html-table-kv` |
| `htmlMode:staffing_ats_pack_html` | `wave3JobsExtractStaffingATSPackHTML` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `date-format`, `html-select-all`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:state_court_portals_html` | `wave2UpgradedExtractStateCourtPortalsHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:state_legislatures_html` | `wave2cLawRunGenericLawPortalHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:state_sos_html` | `wave2cMoneyRunStateSOSHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:state_workforce_boards_html` | `wave2dJobsExtractStateWorkforceHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `date-format`, `html-select-all`, `html-table-kv`, `kv-object-table`, `multi-shape-dispatch`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:status_page_pack_html` | `runStatusPagePackHTML` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+bullets+sections+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-select-all`, `html-table-kv`, `slug-case-format` |
| `htmlMode:statuspage_html` | `runWave2aHTMLMode[case:statuspage_html]` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+records` | `needs-primitive:html-select-all` | `html-select-all`, `slug-case-format` |
| `htmlMode:supremecourt_html` | `wave2cLawRunSupremecourtHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-select-all`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:suspension_cockpit_compat_html` | `wave3CycExtractSuspensionCockpitHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:hydration-balanced-json` | `html-table-kv`, `hydration-balanced-json`, `negative-shell-guard` |
| `htmlMode:taleo_full_html` | `wave3JobsExtractTaleoFillList` | `internal/extract/wave3_jobs_public.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:target_html` | `wave2UpgradedExtractTargetHTML` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 1 | 2 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format`, `string-split-join` |
| `htmlMode:tech_job_boards_jsonld_html` | `wave2dJobsExtractTechBoardsJSONLDHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:threads_html` | `wave3SocialExtractThreadsHTML` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:ticketmaster_html` | `wave2dLocalRunEventHTML` | `internal/extract/wave2d_local.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `date-format`, `hydration-balanced-json`, `multi-shape-dispatch`, `negative-shell-guard`, `number-format` |
| `htmlMode:tmdb_html` | `wave3MediaExtractTMDBHTML` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:townnews_blox_html` | `extractWave2aSchemaFallbackHTML` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `htmlMode:trade_gov_csl_html` | `wave3TradeExtractScreeningPortalHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:trailforks_mtb_html` | `runTrailforksMTBHTML` | `internal/extract/wave2b_cycling.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:negative-shell-guard` | `negative-shell-guard` |
| `htmlMode:transitland_html` | `waveCommonExtractGenericPortalHTML` | `internal/extract/wave_common_guards.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:treasury_fiscal_html` | `wave2cMoneyRunGenericGovHTML` | `internal/extract/wave2c_money.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `currency-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:twitch_kick_html` | `wave2dRunVideoHTMLWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:typeform_html` | `wave2dSportsExtractTypeformHTML` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:ukg_pro_html` | `runUkgProHTMLExtractorDeclHTML` | `internal/extract/m4_extractors.go` | 1 / 1 | 0 | `htmlMode:html[hydration+dom]->title+table+links+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table`, `html-table-kv`, `hydration-balanced-json`, `kv-object-table`, `lookup-switch` |
| `htmlMode:ul_product_iq_html` | `wave3CyclingExtractULProductIQHTML` | `internal/extract/wave3_cycling_oems.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:unpaywall_html` | `wave3ScholarlyExtractInfoPageHTML` | `internal/extract/wave3_scholarly.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `negative-shell-guard` |
| `htmlMode:upcitemdb_barcodelookup_html` | `wave3GTINExtractUPCItemDBBarcodeLookupHTML` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+records` | `needs-primitive:html-table-kv` | `array-filter`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:usajobs_html` | `wave2dJobsExtractUSAJOBSHTML` | `internal/extract/wave2d_jobs.go` | 1 / 1 | 3 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:uscode_house_html` | `wave2cLawRunUscodeHouseHTML` | `internal/extract/wave2c_law.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `html-select-all`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:usda_fdc_html` | `wave2cEconExtractGenericGovHTML` | `internal/extract/wave2c_econ.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:used_bikes_shopify_html` | `wave3ResaleExtractUsedBikesHTML` | `internal/extract/wave3_resale.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-code:cryptographic-or-checksum` | - |
| `htmlMode:usitc_hts_html` | `wave3TradeExtractUSITCHTSHTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-table-kv` | `html-table-kv`, `negative-shell-guard` |
| `htmlMode:uspto_patentsview_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:uspto_ppubs_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:uspto_tsdr_html` | `wave2cIpExtractSpaGuardedGovHTML` | `internal/extract/wave2c_ip_archives.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `date-format`, `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:ustr_301_html` | `wave3TradeExtractUSTR301HTML` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `htmlMode:html[dom]->title+meta+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:vanilla_forums_html` | `runVanillaForumsHTML` | `internal/extract/wave2b_communities.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-dedupe-merge`, `array-filter`, `date-format`, `html-select-all`, `kv-object-table`, `negative-shell-guard`, `slug-case-format`, `string-split-join` |
| `htmlMode:vimeo_html` | `wave2dRunVideoHTMLWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+links+records` | `needs-primitive:date-format` | `date-format`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:vscode_marketplace_html` | `wave3DevExtractVSCodeMarketplaceHTML` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+records` | `needs-primitive:hydration-balanced-json` | `hydration-balanced-json`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:vtex_html` | `catalog.extractGenericCommerceProductHTML` | `internal/catalog/wave2a_commerce.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+sections+links+records` | `needs-primitive:currency-format` | `currency-format` |
| `htmlMode:weather_gov_html` | `wave2cScienceExtractWeatherGovHTML` | `internal/extract/wave2c_science.go` | 1 / 1 | 0 | `htmlMode:html[dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `html-select-all`, `html-table-kv`, `negative-shell-guard` |
| `htmlMode:wheel_hub_specs_html` | `wave3CycExtractComponentSpecHTML` | `internal/extract/wave3_cycling_components.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+table+sections+links+records` | `needs-primitive:html-table-kv` | `array-group-by`, `html-table-kv`, `kv-object-table`, `negative-shell-guard` |
| `htmlMode:wild_apricot_html` | `wave3CommExtractWildApricotHTML` | `internal/extract/wave3_community.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:html-table-kv` | `array-dedupe-merge`, `html-table-kv`, `lookup-switch`, `negative-shell-guard`, `string-split-join` |
| `htmlMode:wistia_html` | `wave2dRunWistiaHTML` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->prose` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:wix_stores_html` | `catalog.extractWixStoresHTML` | `internal/catalog/wave2b_commerce.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `negative-shell-guard` |
| `htmlMode:woocommerce_html` | `extractWooCommerceProductHTMLDeclHTML` | `internal/extract/declarative_html.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+sections+links+records` | `needs-primitive:hydration-balanced-json` | `currency-format`, `date-format`, `hydration-balanced-json`, `lookup-switch`, `multi-shape-dispatch` |
| `htmlMode:wp_vip_newspack_html` | `wave2dBuildArticleHTMLResultWithDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `htmlMode:html[jsonld+dom]->title+meta+bullets+records` | `needs-primitive:html-select-all` | `date-format`, `html-select-all`, `negative-shell-guard`, `slug-case-format` |
| `htmlMode:xenforo_html` | `runXenForoExtractorDeclHTML` | `internal/extract/m3_html_modes.go` | 1 / 1 | 1 | `htmlMode:html[jsonld+dom]->title+meta+sections+links+records` | `needs-primitive:html-select-all` | `array-group-by`, `html-select-all`, `lookup-switch` |
| `jsonMode:aem_model` | `formatAEMModelJSON` | `internal/extract/wave2a_extractors.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `jsonMode:arc_xp_ans` | `formatArcXPANSJSON` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format`, `lookup-switch` |
| `jsonMode:aur_json` | `wave2dDevFormatAURJSON` | `internal/extract/wave2d_dev.go` | 1 / 2 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `already-expressible` | - |
| `jsonMode:barcodelookup_json` | `wave3GTINFormatBarcodeLookupJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `already-expressible` | - |
| `jsonMode:beehiiv_api_json` | `wave3SocialFormatBeehiivJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 2 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:bestbuy_json` | `wave2dRetailFormatMarketplaceJSON` | `internal/extract/wave2d_retail.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `lookup-switch`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:bike_index_json` | `formatBikeIndexJSON` | `internal/extract/wave2b_cycling.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:bikereg_json` | `wave3CommFormatBikeRegJSON` | `internal/extract/wave3_community.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:currency-format` | `currency-format`, `date-format` |
| `jsonMode:bls_json` | `wave2cEconFormatBlsJSON` | `internal/extract/wave2c_econ.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:array-filter` | `array-filter` |
| `jsonMode:bosch_ebike_error_code_json` | `FormatBoschEbikeErrorCodeJSONDoc` | `internal/extract/bosch_ebike_error_code.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:bts_transtats_json` | `wave2cHTFormatSocrataHealthTransportJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:cbp_cross_json` | `wave3TradeFormatCBPCrossJSON` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:cdc_healthdata_json` | `wave2cHTFormatSocrataHealthTransportJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:census_json` | `wave2cEconFormatCensusJSON` | `internal/extract/wave2c_econ.go` | 1 / 3 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `lookup-switch`, `multi-shape-dispatch` |
| `jsonMode:changelog_roadmap_json` | `formatChangelogRoadmapJSON` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 1 | 0 | `jsonMode:json->title+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:chronicling_america_json` | `wave2cIpFormatLocOrChroniclingSlim` | `internal/extract/wave2c_ip_archives.go` | 1 / 4 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:parse-json-in-string` | `date-format`, `multi-shape-dispatch`, `parse-json-in-string` |
| `jsonMode:cms_mrf_json` | `FormatWave3RegulatorsHealthJSONDoc` | `internal/extract/wave3_regulators_health.go` | 1 / 3 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-code:streaming-partial-json` | - |
| `jsonMode:congress_gov_json` | `wave2cLawFormatCongressJSON` | `internal/extract/wave2c_law.go` | 1 / 9 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:core_ac_json` | `wave3ScholarlyFormatCoreACJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:courtlistener_v4_json` | `wave2cLawFormatCourtListenerJSON` | `internal/extract/wave2c_law.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:cve_org_json` | `wave3SecFormatCVEOrgJSON` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:dealer_locator_pack` | `formatDealerLocatorPackJSON` | `internal/extract/wave2b_search_reviews_locators.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `number-format`, `slug-case-format` |
| `jsonMode:deps_dev_json` | `wave2dDevFormatDepsDevJSON` | `internal/extract/wave2d_dev.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:discogs_json` | `wave3MediaFormatDiscogsJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 5 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:dkan_datastore_json` | `round2FormatDKANDatastore` | `internal/extract/round2_platforms_json.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+records` | `needs-primitive:kv-object-table` | `kv-object-table` |
| `jsonMode:dkan_metastore_json` | `round2FormatDKANMetastore` | `internal/extract/round2_platforms_json.go` | 1 / 2 | 0 | `jsonMode:json->title+meta+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch` |
| `jsonMode:doe_osti_json` | `wave3ScholarlyFormatDOEOSTIJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 2 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:dol_enforcement_json` | `wave3K1FormatDOLJSON` | `internal/extract/wave3_regulators.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+records` | `needs-primitive:date-format` | `date-format`, `number-format` |
| `jsonMode:ebay_json` | `wave2dRetailFormatMarketplaceJSON` | `internal/extract/wave2d_retail.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `lookup-switch`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:ecfr_api_json` | `wave2cLawFormatECFRJSON` | `internal/extract/wave2c_law.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-code:complex-graph-or-state-machine` | - |
| `jsonMode:eia_json` | `wave2cEconFormatEiaJSON` | `internal/extract/wave2c_econ.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `kv-object-table`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:epa_envirofacts_json` | `wave2cScienceFormatEpaEnvirofactsJSON` | `internal/extract/wave2c_science.go` | 1 / 3 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:etsy_json` | `wave2dRetailFormatMarketplaceJSON` | `internal/extract/wave2d_retail.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `lookup-switch`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:eventbrite_json` | `wave2dLocalFormatEventbriteJSON` | `internal/extract/wave2d_local.go` | 1 / 2 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:farcaster_hub_json` | `wave3SocialFormatFarcasterJSON` | `internal/extract/wave3_social_creator.go` | 1 / 3 | 1 | `jsonMode:json->title+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:fcc_test_report_json` | `wave3GTINFormatFCCTestReportJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `jsonMode:json->title+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:fcc_uls_json` | `wave3K1FormatFCCULSJSON` | `internal/extract/wave3_regulators.go` | 1 / 3 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:date-format` | `date-format`, `number-format` |
| `jsonMode:fediverse_pack_json` | `wave3CommFormatFediversePackJSON` | `internal/extract/wave3_community.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:fema_openfema_json` | `wave2cScienceFormatFemaOpenFemaJSON` | `internal/extract/wave2c_science.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:ffiec_cdr_json` | `wave3FinFormatFFIECCDRJSON` | `internal/extract/wave3_finance.go` | 1 / 1 | 0 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `number-format` |
| `jsonMode:fhfa_hpi_json` | `wave2dLocalFormatFHFAHPIJSON` | `internal/extract/wave2d_local.go` | 1 / 1 | 0 | `jsonMode:json->title+table+links+records` | `needs-primitive:number-format` | `number-format` |
| `jsonMode:finra_brokercheck_json` | `wave2UpgradedFormatFinraJSON` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `jsonMode:fmcsa_safer_json` | `wave2cHTFormatFMCSASaferJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:foursquare_places_json` | `wave2dLocalFormatFoursquarePlacesJSON` | `internal/extract/wave2d_local.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:fueleconomy_json` | `wave2cHTFormatFuelEconomyJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:google_places_json` | `wave2dLocalFormatGooglePlacesJSON` | `internal/extract/wave2d_local.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `number-format` |
| `jsonMode:gs1_us_json` | `wave3GTINFormatGS1USJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:hathitrust_json` | `wave2cIpFormatHathiTrustJSON` | `internal/extract/wave2c_ip_archives.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:headless_cms_doc` | `formatHeadlessCMSDoc` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 6 | 1 | `jsonMode:json->title+meta+bullets+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:hubspot_hubdb_json` | `formatHubSpotHubDBJSON` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 2 | 0 | `jsonMode:json->title+records` | `needs-primitive:kv-object-table` | `array-filter`, `date-format`, `kv-object-table`, `slug-case-format` |
| `jsonMode:hud_user_json` | `wave2dLocalFormatHUDUserJSON` | `internal/extract/wave2d_local.go` | 1 / 1 | 0 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:ifixit_json` | `wave3CycFormatIFixitJSON` | `internal/extract/wave3_cycling_components.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:igdb_json` | `wave3MediaFormatIGDBJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:jira_public_json` | `wave3DevFormatJiraJSON` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:kaggle_json` | `wave2dDevFormatKaggleJSON` | `internal/extract/wave2d_dev.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:khoros_message` | `formatKhorosMessageJSON` | `internal/extract/wave2a_extractors.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:kroger_json` | `wave2dRetailFormatKrogerJSON` | `internal/extract/wave2d_retail.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `jsonMode:laserfiche_doc_json` | `round2FormatLaserficheDoc` | `internal/extract/round2_laserfiche.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+sections+links+records` | `already-expressible` | - |
| `jsonMode:laserfiche_folder_json` | `round2FormatLaserficheFolder` | `internal/extract/round2_laserfiche.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `kv-object-table`, `multi-shape-dispatch` |
| `jsonMode:lastfm_json` | `wave3MediaFormatLastfmJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+sections+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:lemmy_json` | `wave3CommFormatLemmyJSON` | `internal/extract/wave3_community.go` | 1 / 5 | 1 | `jsonMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:libraries_io_json` | `wave2dDevFormatLibrariesIOJSON` | `internal/extract/wave2d_dev.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:loc_gov_json` | `wave2cIpFormatLocOrChroniclingSlim` | `internal/extract/wave2c_ip_archives.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:parse-json-in-string` | `date-format`, `multi-shape-dispatch`, `parse-json-in-string` |
| `jsonMode:mcp_registry_json` | `wave2dDevFormatMCPRegistryJSON` | `internal/extract/wave2d_dev.go` | 1 / 1 | 1 | `jsonMode:json->title+table+links+records` | `already-expressible` | - |
| `jsonMode:medicaid_nadac_json` | `wave3K2FormatMedicaidDKANJSON` | `internal/extract/wave3_regulators_health.go` | 1 / 3 | 3 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:mlb_statsapi_json` | `wave2dSportsFormatMLBJSON` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `kv-object-table`, `multi-shape-dispatch` |
| `jsonMode:musicbrainz_json` | `wave3MediaFormatMusicBrainzJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:nasa_ads_json` | `wave3ScholarlyFormatNASAADSJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:nasa_apis_json` | `wave2cScienceFormatNasaApisJSON` | `internal/extract/wave2c_science.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:nasdaq_data_link_json` | `wave3FinFormatNasdaqDataLinkJSON` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `number-format`, `string-split-join` |
| `jsonMode:ncaa_espn_json` | `wave2UpgradedFormatNcaaEspnJSON` | `internal/extract/wave2_upgraded_extractors.go` | 1 / 4 | 1 | `jsonMode:json->title+bullets+table+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch` |
| `jsonMode:newsletter_ghost_json` | `wave2dFormatNewsletterGhostJSON` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:nhl_api_json` | `wave2dSportsFormatNHLJSON` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `kv-object-table`, `multi-shape-dispatch` |
| `jsonMode:nih_reporter_json` | `wave3ScholarlyFormatNIHReporterJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 2 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:noaa_tides_json` | `wave2cScienceFormatNoaaTidesJSON` | `internal/extract/wave2c_science.go` | 1 / 3 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:nostr_relay_json` | `wave3SocialFormatNostrJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:notion_public_site` | `formatNotionPublicSiteJSON` | `internal/extract/wave2b_help_centers.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+sections+links+records` | `needs-primitive:kv-object-table` | `array-dedupe-merge`, `kv-object-table`, `lookup-switch`, `slug-case-format` |
| `jsonMode:nppes_npi_json` | `wave2cHTFormatNPPESJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:nps_json` | `wave2cScienceFormatNpsJSON` | `internal/extract/wave2c_science.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format`, `string-split-join` |
| `jsonMode:nuget_registration` | `formatNuGetRegistrationJSONGo` | `internal/extract/nuget.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `number-format` |
| `jsonMode:open_icecat_json` | `wave3GTINFormatOpenIcecatJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `already-expressible` | - |
| `jsonMode:openapi_postman_json` | `wave2dDevFormatOpenAPIPostmanJSON` | `internal/extract/wave2d_dev.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `jsonMode:opendatasoft_dataset_json` | `round2FormatODSDataset` | `internal/extract/round2_platforms_json.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:opendatasoft_records_json` | `round2FormatODSRecords` | `internal/extract/round2_platforms_json.go` | 1 / 1 | 0 | `jsonMode:json->title+records` | `already-expressible` | - |
| `jsonMode:openstreetmap_json` | `wave2cScienceFormatOpenStreetMapJSON` | `internal/extract/wave2c_science.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:orcid_json` | `wave3ScholarlyFormatORCIDJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `already-expressible` | - |
| `jsonMode:podcast_index_json` | `wave3MediaFormatPodcastIndexJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:product_hunt_json` | `wave3SocialFormatProductHuntJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:rdap_bootstrap_json` | `wave3SecFormatRDAPBootstrapJSON` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:rdap_json` | `wave3SecFormatRDAPJSON` | `internal/extract/wave3_security_intel.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:date-format` | `date-format`, `lookup-switch` |
| `jsonMode:regulations_gov_json` | `wave2cLawFormatRegulationsJSON` | `internal/extract/wave2c_law.go` | 1 / 4 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:repology_json` | `wave2dDevFormatRepologyJSON` | `internal/extract/wave2d_dev.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+records` | `needs-primitive:array-sort` | `array-sort`, `lookup-switch`, `slug-case-format`, `string-split-join` |
| `jsonMode:research_repo_pack_json` | `wave3ScholarlyFormatRepoPackJSON` | `internal/extract/wave3_scholarly.go` | 1 / 5 | 1 | `jsonMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:ridb_json` | `wave2cScienceFormatRidbJSON` | `internal/extract/wave2c_science.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:ror_json` | `wave3ScholarlyFormatRORJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 2 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:rumble_odysee_json` | `wave2dFormatRumbleOdyseeJSON` | `internal/extract/wave2d_media_video.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:runsignup_json` | `wave3CommFormatRunSignupJSON` | `internal/extract/wave3_community.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format` |
| `jsonMode:rxnorm_json` | `wave2cHTFormatRxNormJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `multi-shape-dispatch` |
| `jsonMode:sba_dkan_json` | `wave3K2FormatMedicaidDKANJSON` | `internal/extract/wave3_regulators_health.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:sec_xbrl_frames_json` | `wave3FinFormatSECCompanyFactsStream` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-code:streaming-partial-json` | - |
| `jsonMode:semantic_scholar_json` | `wave3ScholarlyFormatSemanticScholarJSON` | `internal/extract/wave3_scholarly.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:setlist_fm_json` | `wave3MediaFormatSetlistFmJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:shopify_storefront_graphql_json` | `round2FormatShopifyStorefront` | `internal/extract/round2_platforms_json.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `currency-format`, `multi-shape-dispatch` |
| `jsonMode:small_search` | `formatSmallSearchJSON` | `internal/extract/wave2b_search_reviews_locators.go` | 1 / 4 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:smithery_registry_json` | `wave2dDevFormatSmitheryRegistryJSON` | `internal/extract/wave2d_dev.go` | 1 / 3 | 1 | `jsonMode:json->title+table+links+records` | `already-expressible` | - |
| `jsonMode:snapcraft_json` | `wave2dDevFormatSnapcraftJSON` | `internal/extract/wave2d_dev.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:array-sort` | `array-sort`, `date-format`, `lookup-switch` |
| `jsonMode:spotify_api_json` | `wave3MediaFormatSpotifyAPIJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+sections+links+records` | `already-expressible` | - |
| `jsonMode:stamped_loox_junip_reviews` | `formatStampedLooxJunipJSON` | `internal/extract/wave2b_search_reviews_locators.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format`, `slug-case-format` |
| `jsonMode:state_legislatures_json` | `wave2cLawFormatStateLegislaturesJSON` | `internal/extract/wave2c_law.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-sort`, `date-format`, `multi-shape-dispatch` |
| `jsonMode:status_page_pack` | `formatStatusPagePackJSON` | `internal/extract/wave2b_status_changelog_cms.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `array-filter`, `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:statuspage_v2` | `formatStatuspageV2JSON` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:date-format` | `date-format`, `slug-case-format` |
| `jsonMode:steam_store_json` | `formatAdapterDSLV2CompanionJSONParams` | `internal/extract/wave2a_extractors.go` | 1 / 2 | 0 | `jsonMode:json->prose` | `already-expressible` | - |
| `jsonMode:strava_segments_json` | `wave2dSportsFormatStravaJSON` | `internal/extract/wave2d_sports_misc.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+records` | `needs-primitive:date-format` | `date-format`, `number-format` |
| `jsonMode:threads_api_json` | `wave3SocialFormatThreadsJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 3 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:ticketmaster_json` | `wave2dLocalFormatTicketmasterJSON` | `internal/extract/wave2d_local.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:tmdb_json` | `wave3MediaFormatTMDBJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:townnews_blox_json` | `formatTownNewsBloxJSON` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:trade_gov_csl_json` | `wave3TradeFormatTradeGovCSLJSON` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `needs-primitive:array-dedupe-merge` | `array-dedupe-merge` |
| `jsonMode:trailforks_api_json` | `formatTrailforksAPIJSON` | `internal/extract/wave2b_cycling.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `multi-shape-dispatch` |
| `jsonMode:transitland_json` | `wave2cHTFormatTransitlandJSON` | `internal/extract/wave2c_health_transport.go` | 1 / 1 | 0 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:tumblr_api_json` | `wave3SocialFormatTumblrJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 0 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:tvmaze_json` | `wave3MediaFormatTVmazeJSON` | `internal/extract/wave3_media_lyrics.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:twitch_kick_json` | `wave2dFormatTwitchKickJSON` | `internal/extract/wave2d_media_video.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:typeform_json` | `wave2dSportsFormatTypeformJSON` | `internal/extract/wave2d_sports_misc.go` | 1 / 3 | 1 | `jsonMode:json->title+bullets+table+sections+links+records` | `already-expressible` | - |
| `jsonMode:unpaywall_json` | `wave3ScholarlyFormatUnpaywallJSON` | `internal/extract/wave3_scholarly.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:upcitemdb_json` | `wave3GTINFormatUPCItemDBJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `already-expressible` | - |
| `jsonMode:usda_fdc_json` | `wave2cEconFormatUsdaFdcJSON` | `internal/extract/wave2c_econ.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:usfs_blm_trails_json` | `wave2cScienceFormatUsfsBlmTrailsJSON` | `internal/extract/wave2c_science.go` | 1 / 2 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:usgs_water_json` | `formatAdapterDSLV2HostRouteJSON` | `internal/extract/wave2a_extractors.go` | 1 / 1 | 0 | `jsonMode:json->prose` | `already-expressible` | - |
| `jsonMode:usitc_hts_json` | `wave3TradeFormatUSITCHTSJSON` | `internal/extract/wave3_trade.go` | 1 / 3 | 1 | `jsonMode:json->title+bullets+table+sections+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch` |
| `jsonMode:vanilla_forums` | `formatVanillaForumsJSON` | `internal/extract/wave2b_communities.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+links+records` | `needs-primitive:multi-shape-dispatch` | `array-dedupe-merge`, `array-filter`, `date-format`, `multi-shape-dispatch`, `slug-case-format` |
| `jsonMode:vendor_csaf_json` | `wave3SecFormatVendorCSAFJSON` | `internal/extract/wave3_security_intel.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:walmart_json` | `wave2dRetailFormatMarketplaceJSON` | `internal/extract/wave2d_retail.go` | 1 / 2 | 1 | `jsonMode:json->title+meta+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `currency-format`, `lookup-switch`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:weather_gov_json` | `wave2cScienceFormatWeatherGovJSON` | `internal/extract/wave2c_science.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch` |
| `jsonMode:web_compat_json` | `wave3DevFormatWebCompatJSON` | `internal/extract/wave3_dev_infra.go` | 1 / 3 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `jsonMode:wikidata_gtin_sparql_json` | `wave3GTINFormatWikidataSPARQLJSON` | `internal/extract/wave3_gtin_identity.go` | 1 / 1 | 0 | `jsonMode:json->title+table+links+records` | `already-expressible` | - |
| `jsonMode:yelp_fusion_json` | `wave2dLocalFormatYelpFusionJSON` | `internal/extract/wave2d_local.go` | 1 / 1 | 1 | `jsonMode:json->title+bullets+table+links+records` | `needs-primitive:multi-shape-dispatch` | `date-format`, `multi-shape-dispatch`, `number-format` |
| `jsonMode:youtube_data_api_json` | `wave3SocialFormatYouTubeJSON` | `internal/extract/wave3_social_creator.go` | 1 / 1 | 1 | `jsonMode:json->title+meta+bullets+table+sections+links+records` | `needs-primitive:multi-shape-dispatch` | `multi-shape-dispatch`, `string-split-join`, `unit-bytes-duration` |
| `textMode:apis_guru_list_bounded` | `wave3DevFormatAPIsGuruListBounded` | `internal/extract/wave3_dev_infra.go` | 1 / 1 | 1 | `textMode:text->title+bullets+table+links+records` | `needs-code:streaming-partial-json` | - |
| `textMode:boarddocs_text` | `wave3GovFormatBoardDocsText` | `internal/extract/wave3_gov.go` | 1 / 1 | 0 | `textMode:text->title+table+links+records` | `needs-code:custom-markup-parser` | - |
| `textMode:chocolatey_xml` | `wave2dDevFormatChocolateyODataXML` | `internal/extract/wave2d_dev.go` | 1 / 1 | 0 | `textMode:xml->title+meta+bullets+table+links+records` | `needs-primitive:xml-feed-namespaces` | `array-sort`, `date-format`, `lookup-switch`, `xml-feed-namespaces` |
| `textMode:cms_mrf_csv` | `wave3K2FormatCMSArchiveDoc` | `internal/extract/wave3_regulators_health.go` | 1 / 1 | 0 | `textMode:csv->title+bullets+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table` |
| `textMode:dailymed_spl_xml` | `wave2cHTFormatDailyMedSPLXML` | `internal/extract/wave2c_health_transport.go` | 1 / 2 | 1 | `textMode:xml->title+meta+bullets+sections+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `xml-feed-namespaces` |
| `textMode:edge_cloud_changelog_xml` | `wave2dDevFormatChangelogFeedXML` | `internal/extract/wave2d_dev.go` | 1 / 6 | 1 | `textMode:xml->title+meta+table+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `slug-case-format`, `xml-feed-namespaces` |
| `textMode:fed_h15_csv` | `FormatWave3FinanceTextDoc` | `internal/extract/wave3_finance.go` | 1 / 1 | 1 | `textMode:csv->title+meta+bullets+table+sections+links+records` | `needs-primitive:csv-tsv-table` | `array-filter`, `csv-tsv-table`, `date-format`, `lookup-switch` |
| `textMode:fhfa_hpi_csv` | `FormatWave2dLocalTextDoc` | `internal/extract/wave2d_local.go` | 1 / 1 | 1 | `textMode:csv->title+table+links+records` | `needs-primitive:csv-tsv-table` | `array-filter`, `csv-tsv-table`, `number-format` |
| `textMode:fpds_atom_xml` | `FormatWave2cMoneyTextDoc` | `internal/extract/wave2c_money.go` | 1 / 2 | 0 | `textMode:xml->title+bullets+table+sections+links+records` | `needs-primitive:xml-feed-namespaces` | `currency-format`, `date-format`, `lookup-switch`, `number-format`, `xml-feed-namespaces` |
| `textMode:google_shopping_feed_xml` | `FormatWave2dRetailTextDoc` | `internal/extract/wave2d_retail.go` | 1 / 1 | 1 | `textMode:xml->title+bullets+table+links+records` | `needs-primitive:xml-feed-namespaces` | `currency-format`, `negative-shell-guard`, `xml-feed-namespaces` |
| `textMode:html_document` | `(DeclarativeTwinMatch).formatTextTwinWithExt[case:html_document]` | `internal/extract/declarative.go` | 3 / 4 | 2 | `textMode:html->title+meta+links` | `needs-code:complex-graph-or-state-machine` | - |
| `textMode:icimsPortal` | `parseIcimsPortalHTMLDeclHTML` | `internal/extract/declarative_html.go` | 1 / 3 | 1 | `textMode:html->title+meta+bullets+table+links+records` | `needs-primitive:parse-json-in-string` | `array-dedupe-merge`, `html-select-all`, `html-table-kv`, `multi-shape-dispatch`, `negative-shell-guard`, `parse-json-in-string`, `string-split-join` |
| `textMode:imdb_datasets_tsv` | `FormatWave3MediaLyricsTextDoc` | `internal/extract/wave3_media_lyrics.go` | 1 / 1 | 1 | `textMode:csv->title+meta+bullets+table+records` | `needs-primitive:csv-tsv-table` | `array-filter`, `csv-tsv-table`, `string-split-join` |
| `textMode:kml_placemarks` | `formatKMLPlacemarksGo` | `internal/extract/wave2b_search_reviews_locators.go` | 1 / 1 | 1 | `textMode:xml->title+meta+bullets+table+sections+links+records` | `needs-primitive:xml-feed-namespaces` | `array-filter`, `lookup-switch`, `number-format`, `slug-case-format`, `string-split-join`, `xml-feed-namespaces` |
| `textMode:medium_rss_xml` | `FormatWave2dMediaVideoTextDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 0 | `textMode:xml->title+meta+table+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `multi-shape-dispatch`, `slug-case-format`, `xml-feed-namespaces` |
| `textMode:medium_xssi_json` | `FormatWave2dMediaVideoJSONDoc` | `internal/extract/wave2d_media_video.go` | 1 / 3 | 1 | `textMode:json->title+meta+bullets+sections+links+records` | `needs-primitive:parse-json-in-string` | `date-format`, `kv-object-table`, `lookup-switch`, `multi-shape-dispatch`, `parse-json-in-string` |
| `textMode:mitre_attack_stix_bundle` | `wave3SecFormatMitreAttackSTIXBundle` | `internal/extract/wave3_security_intel.go` | 1 / 1 | 1 | `textMode:json->title+meta+bullets+table+links+records` | `needs-code:complex-graph-or-state-machine` | - |
| `textMode:newsletter_rss_xml` | `FormatWave2dMediaVideoTextDoc` | `internal/extract/wave2d_media_video.go` | 1 / 5 | 1 | `textMode:xml->title+meta+table+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `multi-shape-dispatch`, `slug-case-format`, `xml-feed-namespaces` |
| `textMode:newswire_rss_xml` | `FormatWave2dMediaVideoTextDoc` | `internal/extract/wave2d_media_video.go` | 1 / 1 | 1 | `textMode:xml->title+meta+table+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `multi-shape-dispatch`, `slug-case-format`, `xml-feed-namespaces` |
| `textMode:npr_pbs_rss_xml` | `FormatWave2dMediaVideoTextDoc` | `internal/extract/wave2d_media_video.go` | 1 / 2 | 1 | `textMode:xml->title+meta+table+links+records` | `needs-primitive:xml-feed-namespaces` | `date-format`, `lookup-switch`, `multi-shape-dispatch`, `slug-case-format`, `xml-feed-namespaces` |
| `textMode:ofac_sdn_xml` | `wave3TradeFormatOFACSDNXML` | `internal/extract/wave3_trade.go` | 1 / 1 | 1 | `textMode:xml->title+bullets+table+sections+links+records` | `needs-primitive:xml-feed-namespaces` | `array-dedupe-merge`, `date-format`, `xml-feed-namespaces` |
| `textMode:public_share_csv` | `wave2dSportsFormatPublicShareCSV` | `internal/extract/wave2d_sports_misc.go` | 1 / 2 | 1 | `textMode:csv->title+table+links+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table` |
| `textMode:usgs_water_rdb` | `FormatWave2cScienceTextDoc` | `internal/extract/wave2c_science.go` | 1 / 1 | 0 | `textMode:csv->title+bullets+table+sections+records` | `needs-primitive:csv-tsv-table` | `csv-tsv-table`, `string-split-join` |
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
