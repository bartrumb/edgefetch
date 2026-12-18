# RFC: DSL v2 Remaining Primitives (`PRIMITIVES-RFC`)

- **Status:** Draft for review. Implementation PRs follow the ranked order in section 4, one primitive (or one small family) per PR.
- **Scope:** `internal/extract/dsl` (`dsl: 2`) only. `dsl: 1` stays frozen. No TypeScript port: the Worker keeps calling the Go WASM build.
- **Companion docs:** `docs/adapters/DSL-V2-RFC.md` (the engine), `docs/ADAPTERS.md` section 3 (authoring reference), `docs/adapters/INVENTORY.md` (generated counts).

---

## 1. Why another RFC

`DSL-V2-RFC` shipped the top 20 primitives from the `cmd/adapterinv` classifier. After that, migrations stalled at about 23% pure-data routes (262 of 1,120). The classifier still tags 757 Go-backed routes as `needs-primitive:*`, but most of the tags it uses (`multi-shape-dispatch`, `date-format`, `html-table-kv`, `currency-format`, ...) now exist in the engine. The tags are stale. They say *that* a route is blocked, not *what* blocks it.

This RFC replaces the tags with a direct survey of the Go code.

### 1.1 Method

- Read the Go source of **119 entry points** (about **300 Go-backed routes, ~35%** of the 858 Go-backed routes) across every category:

  | Category | Entry points read | Routes covered |
  | --- | ---: | ---: |
  | commerce-social | 27 | ~80 |
  | public-records | 29 | ~95 |
  | developer + jobs + finance + genai | 30 | ~70 |
  | research-health + `universalEngine` | 33 | ~55 |

  Each category sample took the top entry points by `routeCount` plus a spread across files and sizes. `fdic-bankfind`, `fred`, `endoflife-date`, `datacite` and `huggingface` were excluded (being changed in parallel).
- For each function, wrote down every behaviour that the current engine (29 step ops, 15 condition ops, 6 collection ops, 6 readers, `types.go`) cannot express, and whether it is a *generic* capability or *site-specific* logic.
- Clustered the generic gaps. Counts below are **sample counts** (functions / routes in the sample). The "est. routes" column scales the sample by 858 / 300 and is an estimate, not a measurement. The follow-up classifier work in `cmd/adapterinv` (owned separately) should replace these with exact numbers.

### 1.2 Engine facts the survey kept running into

Checked in the code, not inferred:

1. **Records are strings only.** `recordFields` is `map[string]string`, expanded through `expandPlainTemplate` (`emitter.go`, all four record sites). No number, bool or array can reach `Document.Records`, so any Go formatter that emits typed records can never be migrated byte-identically.
2. **Regex only reads the page.** `regexExtract` is a var *source* over cleaned HTML or document text. No step can run a regex on a value, and no condition can match one.
3. **Condition values are literals.** `ConditionSpec.Value` is never template-expanded, so one var cannot be compared with another (`msrp != price`, `updated != published`).
4. **Shape predicates are a fixed struct.** `ShapePredicate` has no NOT, OR, array-length or field-condition test. Guards have no general condition either.
5. **No arithmetic.** There is no min/max/add/div step. `total = max(meta.total, len(items))` appears in roughly 1 of 5 list formatters.
6. **No per-element mapping.** `subFieldsJoin` joins top-level keys per element. There is no per-element template, coalesce or format before a join.
7. **Collection sources are single-path.** `arrayPath` takes one path. There is no "first non-empty of several paths", no object-as-one-row coercion, no flatten of `a[].b[]` with parent fields, and no concat.
8. **Paths cannot fan out.** `GetByDotPath` has no `[*]` and no negative index (`[-1]` = last).
9. **Columns are static.** Every table column is declared. Data-driven headers (CSV/Sheets/Socrata/DKAN/Treasury/Census matrix) cannot be rendered.

Already present, so **not** proposed again: anti-XSSI prefix strip (`json.embeddedFrom: xssi`), `Spec.Fallback`, variant ordering for single-vs-list, `objectEntries`, `parallelArrays`, epoch auto-detect in `formatDate`, `count`/`sum`.

---

## 2. Design rules every primitive follows

1. **Generic or nothing.** A primitive must be useful on at least three unrelated sites in the sample. Anything named after a site, a vendor or a document type is rejected (section 5).
2. **One general op beats several specific ones.** A single `math` step, not `maxTotal` + `sumLengths` + `percent`. A single `ConditionSpec` everywhere, not a new predicate per call site.
3. **Composes with what exists.** New ops are `steps`, `ConditionSpec` ops, collection-pipeline stages or record-field forms. They read and write the same normalized values (`nil | bool | json.Number | float64 | string | []any | map[string]any`).
4. **Bounded and deterministic.**
   - No network, no clock, no randomness, no map-iteration order in output.
   - Every loop has a hard cap.
   - Every regex is RE2 (linear time, no backtracking), compiled lazily, and its pattern and input are size-capped.
5. **Stage 3 stays last and unconditional.** New values still leave only through the emitter and its sanitizer; typed record values get the same per-string backstop as today's string records.
6. **Schema and compiler agree.** Each PR updates `hub/scripts/adapter-schema-and-docs.mjs` (schema generation and compile-time key/op checks) and `internal/extract/dsl_v2_runtime.go` (`validateDSLV2*Go`) together, with a test that the op lists match.
7. **WASM budget.** `GOOS=wasip1 GOARCH=wasm` startup memory must stay at or below 16 MiB (warn above 14 MiB). Each PR reports its delta. (Raised from 12 MiB / 11.75 MiB: the DSL v2 migration embeds more adapter manifests, so startup memory grows per batch. This is a self-imposed startup budget, about 12% of the 128 MB Cloudflare isolate limit, and is separate from the 12 MiB per-isolate request-body byte semaphore.)

---

## 3. The proposed primitives

### P1. Typed record fields

> **Implemented** (as shipped). `recordFields` stays a `map[string]string` of templates. Types go in a sibling `recordTypes` map, so no existing manifest, the Hub TS loader, or the strict pack validator has to accept a union-typed `recordFields`. Reference: [DSL-V2-RFC §3.3.1](../adapters/DSL-V2-RFC.md).

**Shape:**

```yaml
recordFields:
  title: "{title}"                 # unchanged: string template
  stock: "{qty}"
recordTypes:
  stock: int                       # shorthand: coerce the recordFields template result to int64
  price: number
  onSale: { type: bool, path: on_sale }          # raw JSON value from the row / active object
  tags: { type: array, path: tags, keepEmpty: true }
  authors: { type: array, path: authorList, sep: "; " }   # string split on sep
```

**Semantics**
- Record keys are the union of `recordFields` and `recordTypes`.
  - With `path`, the raw value is read from the row (section records) or the active object (`emit`).
  - Without `path`, the key's `recordFields` template result is coerced.
- `type` is one of `string` (default), `int`, `number`, `bool`, `array` or `objects` (batch 14, see "P1 extension: `type: objects`" below).
  - `int` / `number` parse numeric strings and JSON numbers. `NaN`/`Inf` and out-of-range values count as invalid.
  - `bool` accepts JSON bools and the literal strings `true`/`false`.
  - `array` keeps scalar elements of a JSON array (objects, nested arrays and nulls dropped), or splits a string on `sep`, dropping empty parts.
- A value that cannot be coerced is omitted. It emits `null` instead with a per-field `keepEmpty`, or with scope-wide `keepEmptyRecordFields`. A per-field `omitEmpty: true` (added with P6) drops it even under scope-wide `keepEmptyRecordFields`, so one record can keep `""` for some untyped fields and omit others; `keepEmpty` and `omitEmpty` are mutually exclusive.
- `pagination.totalPath` may point at an array; its length becomes the total.
- YAML anchors and merge keys are rejected by the manifest compiler. Variants that share typed records can put them in P10 `defaults`.

**Evidence:** a fixture scan found 101 recorded fixtures across about 95 adapters whose legacy Go output has non-string record values. Several `justification:` lines named string-only records as the blocker.

**Composes with:** every existing var and itemVar; `keepEmptyRecordFields`; the Stage 3 record backstop.

**Unlocks (sample):** 48 functions / ~131 routes need it (~370 est.); it is the last blocker for at least 9 sampled functions. Examples: `wave2cLawFormatCongressJSON` (sponsors and laws arrays), `wave3DevFormatBundlephobiaJSON`, `wave2dSportsFormatTypeformJSON`, `formatSmallSearchJSON`, `wave3ScholarlyFormatSemanticScholarJSON`, `wave2cScienceFormatUsgsWaterJSON`, `wave2cMoneyFormatFECJSON`.

**Security bounds**
- `array` keeps at most 256 elements (`dsl.MaxRecordArrayItems`) and is never nested.
- Compiler limits: at most 64 `recordTypes` keys per scope, `path` at most 256 bytes, `sep` at most 16 bytes.
- `string` keeps the existing scalar caps.
- No object or raw passthrough, so no unbounded nested structures in records.
- Every string, including array elements, goes through the existing record sanitizer (control, bidi and smuggling runes; executable URI schemes).

**Deliberately does NOT:** emit arbitrary passthrough. Nested objects come only from `type: objects`, which needs an explicit sub-field spec (below).

#### P1 extension: `type: objects` (batch 14)

> **Implemented.** One more row in the P1 type table, not a new primitive. Go: `dsl.RecordTypes`, `dsl.ValidateRecordTypeSpec` and `coerceRecordObjects` (`internal/extract/dsl/records_typed.go`). Hub mirror: `DSL_V2_RECORD_TYPES`, `DSL_V2_RECORD_OBJECT_LIMITS` and `validateDslV2RecordTypes` (`hub/scripts/adapter-schema-and-docs.mjs`). The shared case table `internal/extract/dsl/testdata/record_objects_validation_cases.json` drives `TestDSLV2RecordObjectsValidation` (Go) and `hub/test/adapter-dsl-record-objects.test.ts`.

```yaml
recordTypes:
  variants:
    type: objects
    path: variants                 # an array of objects, or a lone object (one element)
    maxItems: 50                   # optional, 1..256 (0 or omitted = 256)
    fields:                        # 1..32 sub-fields, each read relative to the element
      sku: { type: string, path: sku }
      price: { type: number, path: price }
      qty: { type: int, path: inventory_quantity }
      available: { type: bool, path: available }
      tags: { type: array, path: tags, sep: "," }
      images:                      # one more level of objects
        type: objects
        path: images
        maxItems: 4
        fields: { src: { path: src, keepEmpty: true } }
```

**Semantics**
- Each object element of the value at `path` becomes an object of `fields`. Each sub-field reads its own `path` relative to the element and is coerced exactly like a top-level typed field, so every scalar type and `array` work inside it. A P5 fan-out `path` keeps the whole list.
- Non-object elements are skipped. An element none of whose sub-fields has a value is dropped. A sub-field with no valid value is omitted, or is `null` with `keepEmpty`. A `type: objects` value with no surviving element is omitted (or `null` under the entry's `keepEmpty`), like any other typed field.
- Sub-fields are visited in sorted key order, so output and budget spending are deterministic.
- The Stage 3 record backstop recurses into objects (`sanitizeRecordObject`). Strings are cleaned and emptied ones dropped, arrays are re-sanitized, and an object left with only `null`s is dropped.

**Validation** (Go and the hub, the same messages)
- `objects` needs `path` and 1–32 `fields`; `sep` is not allowed; `maxItems` is 0–256.
- Sub-field keys are 1–64 bytes. Every sub-field needs a `path` (so the bare type-string shorthand is not a sub-field), and `omitEmpty` is not allowed on sub-fields.
- `fields` and `maxItems` are rejected on every other type.
- `objects` nests at most 2 levels (a top-level objects field may hold objects sub-fields; those may not).
- The JSON Schema `DslV2RecordType` gains `fields` (`maxProperties: 32`, recursive `$ref`) and `maxItems` (0–256). The bare string enum leaves out `objects`, because it always needs a path.

**Extension points**
- *A new record type* is one entry in `dsl.RecordTypes` (and `DSL_V2_RECORD_TYPES`) plus one case in `coerceRecordValue`. It is then usable as an objects sub-field with no other change. `TestDSLV2RecordTypesSchemaAndCompilerAgree` and the hub bounds test pin the two lists together.
- *A new sub-field option* goes on `RecordTypeSpec` and in `DSL_V2_SCHEMA_KEYS.recordType`. Per-depth rules belong in `ValidateRecordTypeSpec(ts, depth)` and its mirror `validateDslV2RecordTypeSpec`, with a row in the shared case table.
- *Deeper nesting* is a change to `MaxRecordObjectDepth` (and `DSL_V2_RECORD_OBJECT_LIMITS.maxDepth`). The cell budget keeps total output bounded whatever the depth.

**Security bounds (hard)**
- At most 256 objects per value, 32 sub-fields per object, 2 levels, and 64-byte keys.
- A per-record budget of 4096 cells (`MaxRecordObjectCells`) is shared by all `objects` fields of the record. Each sub-field visit spends one cell, and each `array` sub-field element spends one more. An array that would overspend is cut to the cells left, and the walk stops when the budget is spent. So a record's object output is bounded whatever the input size, and the work is one pass over the elements actually read.
- `FuzzDSLRecordObjects` checks, for arbitrary bodies, paths and `maxItems`: no panic, deterministic output, all of the caps above, finite numbers, Stage 3-clean strings and an execution time bound. `FuzzDSLRecordTypes` still covers the scalar and `array` types.

**Extend-first justification.** All of P1–P34 were checked before adding anything:
- P4 `each` and P28 `eachVars` map elements to *strings* joined into one var.
- P6 collections, P22 `findArray` and P24 `objectEntries` produce *rows* for sections or Markdown, not record values.
- P30 `pathTypes` only filters scalar types.

None can put a structured value into a record. P1 already owns typed record values and their sanitizer, so a sixth row in its type table, recursing into the same coercion, is the smallest change. It adds no new step, var source or emitter path.

---

### P2. Scalar step family: `regex`, `math`, `joinNonEmpty`, `urlEncode`

> **Implemented** (as shipped). Reference: [DSL-V2-RFC §3.2.1](../adapters/DSL-V2-RFC.md). Differences from the proposal below:
> - `regex` defaults to `mode: match` and `group: 0`; `replace` rewrites at most 4096 matches and `to` is capped at 256 bytes.
> - `math` treats the current value (`"."`, or no `args`) as the subject: a non-numeric subject yields empty instead of being skipped. Fixed `decimals` output is identical to `fmt` `%.Nf`, so migrated `Sprintf("%.2f")` formatters stay byte-identical.
> - `urlDecode` also yields empty when the decoded bytes are not valid UTF-8.
> - `pagination.totalVar` was added so a computed total (`math max` over `lenOf` and a meta count) can drive `total` / `truncated` / `nextCursor`.
> - Migrated: `nyt-api` (3 routes, `nyt_api_json`), byte-identical to the deleted Go formatter on its fixtures. `first-epss` follows once P1 `recordTypes` lands (its records carry numeric `epss` / `percentile`).

Four small step ops that share one PR because they share validation and fuzz plumbing.

#### `regex`: RE2 match, capture or replace on the current value

```yaml
- op: regex
  pattern: '^10\.\d{4,9}/\S+$'   # RE2, <= 512 bytes
  mode: match        # match: keep the value if it matches, else empty
                     # capture: keep group N
                     # replace: replaceAll with `to` ($1..$9 expansion)
  group: 1           # capture only
  to: "$1"           # replace only
  ignoreCase: true
```

- Input capped at 64 KiB.
- `replace` output capped at the scalar cap.
- Patterns are compiled once per spec and cached, and validated at compile time.

**Unlocks:** 25 functions / ~60 routes (~170 est.). Examples: DOI, ORCID, ROR, NPI, FEC and TSDR ID validation; GAO report-id capture; `cleanJobTitle` suffix strip (all jobs formatters); YouTube id.

#### `math`: arithmetic over the current value, vars and literals

```yaml
- op: math
  fn: max            # max | min | add | sub | mul | div | round | abs
  args: ["{total}", "{itemsLen}", "0"]   # templates; empty or non-numeric args are skipped
                                         # itemsLen: { lenOf: items }
  decimals: 0
```

- At most 8 args.
- `div` by zero yields empty.
- Output is formatted with `strconv.FormatFloat(-1)`, or with fixed `decimals` (0..6).

**Unlocks:** 30 functions / ~70 routes (~200 est.). Examples: `total = max(meta, len)` in Paycom, Smithery, HubDB, NYT, SAM, NIH, Treasury and FINRA; the sum of nested lengths in BLS, RxNorm and NeoWs; `len(a) + len(b)` in HathiTrust.

Needs a `len` source, added in the same PR: a var option `lenOf: <path>` returns the element count of an array, or the key count of an object, at that path.

#### `joinNonEmpty`: join templates, skipping empty parts

```yaml
- op: joinNonEmpty
  values: ["{city}", "{state}", "{zip}"]
  sep: ", "
```

- At most 16 values.
- Replaces n-way `whenVars` / `fallbackVar` chains.

**Unlocks:** 12 functions / ~30 routes. Examples: carrier tracking location, NPPES and FINRA names, ADP and Manatal location, weather.gov wind.

#### `urlEncode` / `urlDecode`

```yaml
- op: urlEncode
  mode: path   # path (url.PathEscape) | query (url.QueryEscape)
```

**Unlocks:** 14 functions / ~33 routes. Examples: SAM opp URLs, PatentsView, TSDR, ODS, RIDB, NSF, NASA ADS, Eightfold, Manatal, deps.dev (decode).

##### Extension points (`urlEncode`, DSL v2 batch 16)

- `mode: path` is exactly `url.PathEscape`; batch 16's AUR package links (`https://aur.archlinux.org/packages/{nameEsc}`) use it unchanged, so no new URL primitive was added for "PathEscape-exact" URLs.
- A new escaping rule is a new `mode` value on this step (Go switch in the step runner, hub `urlEncode` mode enum, JSON Schema enum, shared validation case), never a separate op. Any mode must stay a pure `net/url` call with no allocation beyond the 64 KiB scalar cap.

**Family security bounds:**
- All four are pure `strings` / `strconv` / `net/url` / RE2.
- No step can loop over its own output.
- The 16-step pipeline cap and the 64 KiB scalar cap still apply.

**Deliberately does NOT:**
- support lookaround or backreferences (RE2 has neither);
- offer a general expression language, string formatting verbs or locale-aware arithmetic.

---

### P3. One `ConditionSpec` everywhere

> **Implemented** as specified. `matches` ships with its own bounded RE2 cache (pattern ≤ 512 B, subject ≤ 64 KiB) so P2 can reuse it. Reference: [DSL-V2-RFC §3.2.1](../adapters/DSL-V2-RFC.md). Route migrations land separately (the `nyt-api` twin routes that use `guard.rejectWhen` ship with P2, #337).
>
> **Migrated with P3**. Legacy goldens were captured first and outputs are byte-identical:
> - **`nsf-awards`:** `rejectWhen` on `serviceNotification` with `lenGte`; the single/list layout is chosen with `lenEq`. Deviation: the single/list choice counts raw `award` entries, not entries after the untitled ones are filtered out.
> - **`confluence-public`** (all 3 twin routes): `rejectWhen` uses `any` message-contains rules plus `status in [trashed, deleted]`; `version.number` must match an integer pattern. Two general emitter options were added for this route (see [DSL-V2-RFC §3.3](../adapters/DSL-V2-RFC.md)): `collectLinks` and `bulletsAsBlocks`. Deviations:
>   - The ancestor path is capped at 10 raw ancestors, with no per-title truncation at 120 characters.
>   - Non-ISO `updated` dates are dropped; legacy re-formatted them.
>   - Bodies with no HTML tags go through the shared Markdown body sanitizer rather than `SanitizeSchemaPlainField(8000)`.
> - **`ansible-puppet-forge`** (the `forgeapi.puppet.com` twin route): `matches` conditions validate slug, name and version, and select the owner-name title (`all` of `matches` and `truthy`). `supported` must be `true` or `false`. The `puppet_forge_json` jsonMode is removed; the HTML route still uses the Go formatter. Deviations:
>   - The summary decodes every HTML entity (via `stripTags`), where legacy decoded only numeric entities plus `nbsp`, `amp`, `lt`, `gt` and `quot`. Decoded `<` and `>` are escaped by Stage 3 rather than re-encoded as entities.
>   - A `supported` string of `"true"` or `"false"` is shown; legacy showed only JSON booleans.
>
> Rejections that still look like live data, and rules that the fixtures cannot express, are tested in Go (`TestDSLV2*FormatterOnlyRejects`, `TestDSLV2PuppetForgeConditionRules`), not as hub fixture negatives, because the hub harness requires every 2xx negative to be non-active for the content classifier.

**Changes**

1. **New fields and ops on `ConditionSpec`:**
   - `valueVar: <name>`, to compare against another var.
   - `op: matches` (RE2, same caps as P2).
   - `op: lenEq | lenGte | lenLte` (array length, object key count or string rune count).
   - `not: true`.
   - Nesting through `all: [...]` / `any: [...]`, at most depth 3 and 16 leaves.
2. **`variants[].when.condition`:** a `ConditionSpec` evaluated against the parsed root, alongside the existing shape fields (all must hold).
3. **`guard.rejectWhen` and `guard.requireWhen`:** `ConditionSpec` lists, evaluated after Stage 1.

**Unlocks:** 38 functions / ~92 routes (~260 est.). Examples:
- single vs list by `len == 1`: NSF, NIH, ADS, DOE OSTI, NPPES, YouTube, Twitch, MLB;
- var vs var: Congress (`desc != purpose`), LegiScan, ECFR, Vanilla Forums, marketplace (`msrp != price`), RDAP;
- error envelopes: Confluence (`message contains ...`), ADP (`messageTypeCode == ERROR`), weather.gov (`type contains /problems/`), headless CMS (`sys.type notIn [Error, Array]`).

**Security bounds:**
- Evaluation is O(leaves × value size).
- Depth and leaf caps are enforced at compile time.
- `matches` shares P2's RE2 cache and caps.

**Deliberately does NOT:** add a boolean expression string syntax (`"a > b && c"`). Conditions stay structured YAML, so the schema can validate them.

#### Extension: `fieldTypes` (DSL v2 batch 15)

- **Shape:** `{ field: error, op: matches, value: '\S', fieldTypes: [ string ] }`. The list uses the P30 `pathTypes` type names (`string`, `number`, `bool`, `array`, `object`).
- **Behaviour:** a `field` leaf holds only when the raw JSON value at `field` is one of the listed types. A value of any other type, `null`, or a missing field fails the leaf before `op` runs. `not` still negates the whole leaf.
- **Why an option, not a new primitive:** the legacy wave JSON error checks (`waveCommonIsJSONError`) are type-aware. A non-blank string, a non-empty array or object, or `true` under `error`/`fault`/... rejects the page; a number does not, except a non-zero `errorCode`. `op` alone compares the stringified value, so `error: 42` looked truthy. The closest primitive is P30 `pathTypes`, which already filters var reads by JSON type. Reusing its type table on a condition leaf covers every wave error profile with existing ops (`matches`, `lenGte`, `equals`, `gt`/`lt`). A dedicated "wave error profile" guard would have hard-coded one Go helper's key list into the DSL.
- **Validation (Go `dsl.ValidateConditionFieldTypes`, hub `validateConditionFieldTypesV2`, shared cases in `page_state_primitives_validation_cases.json`):**
  - It needs `field`; it is rejected with `var`.
  - At most 5 entries, each a known type name, with no repeats. The P30 list check is shared (`validateJSONTypeList`).
  - It cannot be set on an `all`/`any` group.
- **Bounds:** one type switch per leaf, so evaluation stays O(leaves × value size). Leaf and depth caps are unchanged. `FuzzDSLConditions` asserts that a typed leaf never holds for an unlisted type, and that the validator never accepts more than 5 types.

**Migrated with `fieldTypes` (batch 15):** `mcp-registry` (`registry.modelcontextprotocol.io` `/v0/` and `/v0.1/`) and the three `mcp-directories` Smithery twin routes. Legacy goldens were captured first (`91926a1d`), and outputs are byte-identical on every fixture. The `mcp_registry_json` and `smithery_registry_json` mode names stay compiled in and dispatch to these routes. Both Go formatters are deleted.

A throwaway differential ran 20,000 synthetic payloads per entry point: 239 mismatches for `mcp_registry_json` and 161 for `smithery_registry_json`. All fall into three deliberate classes:

- **Escaped `>` in table cells.** A table cell keeps `>` escaped as `&gt;`. Legacy ran the full scraped-Markdown sanitizer over the table and decoded it. Both render identically.
- **Dangerous-scheme values.** A title or record field that is a `javascript:` (or other dangerous-scheme) string is dropped by the Stage 3 record and meta invariants. Legacy kept it as text. When the only title is such a string, the page fails instead of rendering.
- **Clamped totals.** `metadata.count` / `pagination.totalCount` above 2^31-1 clamps to 2147483647 (the pagination engine bound). Legacy passed the raw integer through.

#### Extension points

- `fieldTypes` is a leaf option, so any later leaf `op` composes with it unchanged.
- Further type-aware needs (for example, "a number other than 0") should be expressed as `fieldTypes` plus an existing `op`. Add a new type name only if the P30 table itself grows; both lists share one validator.
- Leaf options are added on `ConditionSpec` and mirrored in the hub `condition` key set, the group-exclusion list, the JSON Schema `DslV2Condition`, and the shared case table.

---

### P4. Per-element mapping: `each`

> **Implemented** as specified, plus: a lone non-array value is a one-element list; element keys shadow outer vars of the same name; `limit` counts kept items (after blank-drop and dedupe). Reference: [DSL-V2-RFC §3.2.2](../adapters/DSL-V2-RFC.md). First migrations: `cpsc-ebike-incidents` (2 twin routes) and `sourceforge-launchpad` (2 twin routes).

**Shape**

```yaml
labels:
  paths: [labels]
  each:                          # VarSpec evaluated once per element, element = active object
    template: "{name} ({catno})"
    whenVars: [name]
  join: "; "
  limit: 8
  dedupe: { ignoreCase: true }
```

**Semantics**
- If the selected value is an array, run the nested `VarSpec` with each element as the active object.
- Drop empty results, then apply the existing `limit` / `join` / `itemWrap`, plus a new `dedupe`.
- A scalar element is exposed as `{_value}`.
- Nesting is allowed up to depth 2 (an `each` inside an `each`).

**Composes with:** every existing var feature inside the element scope (paths, coalesce, steps, formatters, P2 ops).

**Replaces over time:** `subFieldsJoin`, `nestedSubValues`, `domObjectScalar`. They stay as-is for compatibility.

**Unlocks:** 32 functions / ~68 routes (~190 est.). Examples: Discogs labels, Shopify options summary, ROR external IDs and locations, NIH PI names, FINRA "X (CRD Y)", HubDB `k: v` pairs, USITC footnotes, JSON-LD creators that are a string, an object or an array.

**Security bounds:**
- Elements are capped at `MaxCollectionItems` (2,000) per level, and total element evaluations per var at 4,000.
- The element scope cannot write vars back.

**Deliberately does NOT:** create collections (that is P6) or emit records directly (P1 reads the joined or array result).

---

### P5. Path extensions: last element and fan-out

> **Implemented** as specified. Reference: [DSL-V2-RFC §3.1.1](../adapters/DSL-V2-RFC.md).
>
> - **Consumers:** "first non-empty" also applies to table column `paths` and scalar `recordTypes`. "Whole list" also covers P4 `each`, `lenOf`, and a first step of `count` / `sum` (and, since batch 23, `max` / `min`). In `linksVars`, a var that `join`s a fan-out contributes each item as its own link.
> - **Validation:** both validators check every path-ish field (`path`, `paths`, `lenOf`, `*Path`, `*Paths`) and share one case table.
> - **Engine:** `*` picks the smallest key without sorting, so no allocation.
>
> **Migrations:** 4 twin routes, byte-identical against legacy goldens captured first.
>
> - **`usgs-water` NWIS IV** (`/nwis/` and `monitoring-location/{siteNo}`): latest reading via `values[0].value[-1]`.
> - **`steam-store` appdetails** (`/api/appdetails` and `/app/{appId}`): `*.data.*` unwraps the app-id key; `genres[*].description` with `each` handles dedupe, limit 8 and join.
>
> Both legacy mode names stay compiled in (P10). `usgs_water_json` keeps the OGC API shapes on Go and dispatches NWIS payloads to the dslV2 route. `steam_store_json` keeps appreviews and ISteamNews on Go and dispatches appdetails. The Go appdetails and NWIS branches are deleted.
>
> **Deliberate differences on payloads the fixtures do not exercise:**
>
> - **USGS:**
>   - The title's site code comes from the first *named* series (legacy: the same, but only among series before the 25th emitted row).
>   - Non-ISO `dateTime` values pass through unnormalized (legacy rewrote `MM/DD/YYYY`).
>   - `"1,234"` readings are not comma-stripped before the `-999990` sentinel test.
>   - `rejectJsonError` also rejects `status` / `code` 4xx–5xx envelopes.
> - **Steam:**
>   - `success: "true"` (a string) is accepted.
>   - A developer or genre name containing `", "` splits into two record array items.
>
> **`smithery_registry_json`** (`connections[*].deploymentUrl`) was migrated in batch 15 (see the P3 `fieldTypes` extension). Its records keep the typed `untrusted: true` and `remotes[]` invariants that discover_mcps and the Vault guard rely on.

- **`[-1]` / `.-1`:** negative indices count from the end.
- **`[*]`:** fans out over every element and flattens one level, with at most 2,000 results. In `paths`, a fan-out yields the first non-empty result. In `join`, `linksVars` and P1 `type: array`, it yields the whole list.
- **`*` as a map key segment:** yields the first value in sorted key order. Used to unwrap `{"620": {...}}`-style dynamic keys deterministically.

**Unlocks:** 9 functions / ~23 routes (~65 est.). Examples: USGS water latest reading, Steam app-id wrapper, CSAF `scores[*].cvss_v3.baseScore`, Smithery `connections[*].deploymentUrl`.

**Bounds:** at most one `[*]` per path segment chain, at most 2 fan-outs per path, results capped at 2,000.

**Deliberately does NOT:** add JSONPath filters (`[?(@.x)]`). Filtering stays in collections and P3.

#### Extension: section `collectLinkVars` fan-out (DSL v2 batch 15)

- **Behaviour:** a section `collectLinkVars` item var that `join`s an `each` (P4) or a `[*]` fan-out contributes each joined item as its own link. This is the rule `linksVars` already applied to top-level vars. Every other item var is still pushed whole, through the same https / whitespace / dedupe / `MaxEmittedLinks` gate. A joined multi-URL value used to fail the whitespace check and drop every URL. Example: the MCP registry's per-server `remotes[].url`, or Smithery's `connections[].deploymentUrl`.
- **Why an extension:** it applies an existing P5 consumer rule in one more place. There is no new field and no schema change. Existing routes are unaffected: no shipped section listed a joined fan-out var in `collectLinkVars`, and the full golden and equivalence suites are unchanged.
- **Bounds:** at most the `each` / fan-out element cap (2,000) splits per var. Emitted links stay capped by `MaxEmittedLinks`. Covered by `TestSectionCollectLinkVarsSplitsJoinedFanOut`.

#### Extension points

- Any future link source that yields a list should declare `join` together with `each` or `[*]`. Both `linksVars` and section `collectLinkVars` then split it without a new option.
- A per-var link canonicalizer (legacy `SanitizeSchemaHTTPSURL` adds a trailing `/` to a bare host) is not added. Routes use a P2 `regex` replace (`'^(https://[^/?#]+)$' -> '${1}/'`) on a link-only var, as `lang-registry-pack` already does.

---

### P6. Collection sources: `arrayPaths`, `asArray`, `unnest`, `concat`, `emptyRecord`

**Shape**

```yaml
collections:
  rows:
    arrayPaths: [results, items, data]    # first non-empty array wins
    asArray: true                         # a lone object becomes one row
    unnest:                               # a[].b[] -> rows carrying parent fields
      childPath: data
      parentFields: { seriesId: seriesID }
    concat: [ otherCollection ]           # append rows of earlier collections
sections:
  - arrayPath: rows
    emptyRecordFields: { status: "no results" }   # one fallback record when rows are empty
```

- `unnest` also accepts a map of arrays (`{date: [...]}`) or of objects (`{id: {...}}`, batch 54), and injects the key as `keyField`.
- The stages compose in a fixed order: source → unnest → concat → filter → dedupe → sort → limit.

**Unlocks:** 28 functions / ~65 routes (~185 est.). Examples: USITC (`results|items|hts|data`), FCC ULS (object-or-array `License`), CivicClerk, RIDB, Paycom, HubDB, BLS `series[].data[]`, ORCID, RxNorm `conceptGroup[].conceptProperties[]`, ESPN and MLB standings, NeoWs, HathiTrust (records + items), the Chronicling and USFS fallback records.

**Bounds:** every stage keeps `MaxCollectionItems` (2,000); `unnest` is depth 1 per stage, at most 2 stages; `concat` references only earlier-declared collections (checked acyclic at compile time).

**Deliberately does NOT:** walk trees recursively. `flattenTree` (ECFR, AEM, BCD) is a separate, later decision (section 4, P12).

**Status: implemented** (`internal/extract/dsl/collections.go`; compiler `validateCollectionsV2` / `validateSectionEmptyRecordV2` in `hub/scripts/adapter-schema-and-docs.mjs`). As built, it differs from the sketch above in four ways:

- **`unnest` is a list of stages**, at most 2 (`MaxUnnestStages`). Each stage has `childPath`, optional `parentFields` (at most 16; written last, so they win over child keys) and optional `keyField`. With `keyField`, a child map of arrays becomes rows in sorted key order, carrying the key. Without it, a child object is one row.
- **`arrayPaths`:** the first path that yields at least one object row wins (empty arrays fall through). There are at most 8 paths, and `arrayPath` and `arrayPaths` are mutually exclusive.
- **Collections may read other collections:** through `concat`, or through the first segment of `arrayPath(s)`. Evaluation therefore follows dependency order (deps first, then name order), not plain name order. The compiler and Go reject self-references, unknown `concat` names and cycles (`collections form a cycle: a -> b -> a`).
- **`emptyRecordFields` is a section key:** its templates are rendered against the top-level vars, and blank fields are dropped. It emits exactly one record when the section ran but emitted no rows. It is not emitted when the section is skipped by `whenVar`, a variant or a guard. It is mutually exclusive with `failIfEmptyRows` and with `subsectionsArrayPath`, and allows at most 32 keys.

Go and the compiler share one case table (`internal/extract/dsl/testdata/collection_validation_cases.json`), so both return identical messages. The fuzz target is `FuzzDSLCollectionSources`.

The `yext-locator` twin is migrated. The `yext_locator` jsonMode name stays compiled in and runs the same `dslV2` spec (`formatAdapterDSLV2CompanionJSON`), so its Wave 2A platform companion twin and older packs keep working. The `stockist`, `storemapper` and `storerocket` locators moved to dslV2 with P10 (#329).

Two more twins are migrated byte-identically. Their goldens were captured from the legacy Go formatter on synthetic fixtures before the switch. Their mode names (`opengov_json`, `coursedog_json`) stay compiled in and dispatch to the dslV2 route (P10 policy):

- **`opengov-portals` (`/api/v1|v2/`, `/transparency/api/`):** `arrayPaths: [data, results, items, reports, datasets]`, then a second collection `arrayPaths: [listRows, "."]` with `asArray`. That collection is the root object when no envelope array matched. A filter keeps rows with a `title` or `name`. The total counts every source row (`math max`), so dropped rows still make the page `truncated`, as in legacy.
- **`coursedog` (`app.coursedog.com/api/v1/`):** `wrapRootArrayAs: data`, the same envelope-then-root pattern, and a count var with a `lookup` step feeding `titleWhenVar`. One course gives `code — name`; several give `Coursedog Catalog (N courses)`, without P3 conditions.
  - Legacy records keep `code`/`name` as `""` but omit empty `credits`/`description`. To express that, this PR adds `recordTypes[*].omitEmpty: true`, which drops a typed field when it has no value even under scope-wide `keepEmptyRecordFields`.

Deliberate differences, which only show up off the fixtures:

- **Non-object array elements:** they no longer count toward the OpenGov total.
- **Empty earlier envelope keys:** an empty earlier key (`"data": []` next to a non-empty `results`) falls through to the next candidate. Legacy stopped at the first array key and rejected the page.
- **Coursedog table cells:** a `|` in a name is now escaped. Legacy wrote it raw and broke the row.

`bls` was evaluated and left on Go. Its per-series catalog lines are bullets with data-driven labels inside the fixed bullet list, which the emitter cannot express byte-identically.

---

### P7. Data-driven columns: `autoColumns`

> **Implemented**, narrower than the sketch below. Reference: [DSL-V2-RFC §3.3.3](../adapters/DSL-V2-RFC.md). Code: `internal/extract/dsl/auto_columns.go`; compiler `validateSectionAutoColumnsV2` in `hub/scripts/adapter-schema-and-docs.mjs`.
>
> - **Key sources:** `firstRowKeys`, `unionKeysFirstN` (`firstN` ≤ 50, default 5) and `labels`, which takes the keys of the `labelsPath` map that the first row has. A one-level `fallback` key source runs when the primary yields no keys. `labelsPath` also names headers for every source.
> - **Order:** sorted, not source order. JSON objects decode to Go maps, so source key order does not survive decoding; sorting keeps output deterministic. `unionKeysFirstN` is first-seen order, with each row's keys visited sorted. `pinFirst` then moves keys to the front. Batch 18 added `order: document` for `firstRowKeys`, which reads source order from the raw body (see "P7 extension: `autoColumns.order: document`").
> - **`exclude`:** `prefixes` and `keys` (≤ 16 each).
> - **Caps:** `maxCols` ≤ 32 (default 8), `headerMaxChars` / `cellMaxChars` ≤ 1000 (defaults 64 / 160), `emptyValue` (default `-`). At most 512 keys are read per row.
> - **`records`:** an object, not `true`. `keys: columns` keys each record by the column keys. `keys: row` uses every row key after `exclude`, sorted, up to `maxFields` (≤ 32) non-empty values. `maxChars` truncates values.
> - **Enabling addition, `pagination.returnedVar`:** a var whose number becomes `{_returned}` and the page's `returned`. The CMS metastore detail page reports one record without a row section.
> - **`from: headerRow`:** implemented as P23 (below), with `headerFallback` and `skipEmptyRows`.
> - **Deferred:** the `headerRowMatrix` JSON source option (Census, Nasdaq Data Link). No migrated route needs it yet.
> - **Agreement:** Go and the compiler share `internal/extract/dsl/testdata/auto_columns_validation_cases.json`, down to the message. The hub test also pins the limits to the Go constants. The fuzz target is `FuzzDSLAutoColumns`.
>
> **Migrations:** 4 twin routes, byte-identical against legacy goldens captured first on synthetic fixtures.
>
> - **`treasury-fiscal-data`** (`/services/api/fiscal_service/` and `/datasets/debt-to-the-penny`):
>   - `from: labels` over `meta.labels`, pinning `record_date`, with a `firstRowKeys` fallback, 6 columns and `records: { keys: columns }`.
>   - The dataset title from the URL slug is P2 `regex` steps plus a `lookup`.
>   - The canonical `title`/`summary` shape is a second variant.
> - **`cms-data`** (`/provider-data/api/`, `/data-api/v1/` and `/provider-data/dataset/{id}`):
>   - `unionKeysFirstN` over the first 5 rows, excluding `:@` keys, 6 columns, 100-char cells and `records: { keys: row, maxFields: 12 }`.
>   - The metastore item uses a fixed Distributions table and `pagination.returnedVar`.
>
> Both legacy mode names (`treasury_fiscal_json`, `cms_data_json`) stay compiled in and dispatch every shape to the dslV2 route. The Go formatters are deleted.
>
> **Deliberate differences on payloads the fixtures do not exercise:**
>
> - **Text:**
>   - Cells and headers escape Markdown brackets.
>   - Plain-text conversion is the DSL's (`stripTagsInlineLinear` plus the Stage 3 sanitizer), not `SanitizeSchemaPlainField`.
>   - The metastore description strips tags inline instead of removing dangerous subtrees first.
> - **Columns:**
>   - When the first array element is not an object, the first *object* row supplies the keys. Legacy rejected the page.
>   - Non-object elements do not count toward the 5-row union scan or the first-10 distributions.
>   - A first row that is an empty object falls back or renders. Legacy Treasury rejected it.
> - **Totals:** `meta.total-count` / `count` are rounded, not truncated.
> - **Treasury title:** only the last URL path segment is tried for the dataset slug. Legacy walked back through earlier segments. The slug is not percent-decoded twice, and the host is the fallback title source.
> - **Guard:** `rejectJsonError` replaces legacy's JSON-error check, so it also rejects `status` / `code` 4xx–5xx envelopes.

**Shape (original sketch)**

```yaml
sections:
  - arrayPath: rows
    autoColumns:
      from: firstRowKeys        # firstRowKeys | unionKeysFirstN | headerRow | labelsPath
      firstN: 5
      labelsPath: meta.labels   # optional key -> header label map
      exclude: { prefixes: [":", "_", "geo_"] }
      pinFirst: [record_date]
      maxCols: 8
      records: true             # emit each row as a record keyed by column key (P1 string type)
```

- A JSON source option `headerRowMatrix: true` turns `[[h1, h2], [v1, v2], ...]` into objects. This covers the Census and Nasdaq Data Link matrices.

**Unlocks:** 12 functions / ~23 routes (~65 est.). Examples: Medicaid DKAN, CMS Data, Socrata, Treasury Fiscal, Fed H.15, Nasdaq Data Link, Census, public-share CSV.

**Bounds:** `maxCols` ≤ 32; key order is deterministic (source order for `firstRowKeys`, sorted for unions); headers are sanitized as table cells.

**Deliberately does NOT:** auto-render arbitrary nested JSON (Inertia-style `autoTree`). That stays in Go (section 5).

---

### P8. Identifier check-digit validation: `checkDigit`

> **Implemented** as specified, in the P2 scalar step family. `isbn13` also requires the 978/979 prefix; spaces and hyphens are stripped before validation; raw input is capped at 72 bytes. Reference: [DSL-V2-RFC §3.2.1](../adapters/DSL-V2-RFC.md). The "Unlocks" estimate below assumed the Go formatters verify check digits. They only check shape (`NormalizeStrictGTIN` and the regex validators), which P2 `regex` already expresses, so moving a route to `checkDigit` deliberately tightens its output and is not a byte-identical migration.

```yaml
- op: checkDigit
  scheme: gtin      # gtin (8/12/13/14, mod-10) | isbn10 | isbn13 | issn | luhn
  normalize: gtin14 # optional zero-pad output
```

- Returns the value on a valid check digit, else empty.
- These are published checksum algorithms, not site logic.

**Unlocks:** 6 functions / ~17 routes (~50 est.). Examples: VTEX, Ecwid, the marketplace formatter (Walmart, Etsy, eBay, Best Buy), Shopify HTML, opengtindb, HathiTrust ISBN/ISSN.

**Bounds:** digits only; at most 18 digits after normalization.

---

### P9. Version ordering: `sort.type: version` and `op: prerelease`

> **Implemented**, plus two enabling options. Reference: [DSL-V2-RFC §3.3.4](../adapters/DSL-V2-RFC.md). Code: `internal/extract/dsl/version.go`; compiler `validateSortKeysV2` / `validatePaginationV2` in `hub/scripts/adapter-schema-and-docs.mjs`.
>
> - **Grammar:** `[v|V] core [sep tag] [+build]`. The core is 1–16 numeric dot segments (≤ 64 digits each). The tag follows one optional `-`, `.` or `_` and splits into identifiers on separators and letter/digit boundaries (≤ 16). The build after `+` only breaks the final tie. Input over 256 bytes does not parse. This accepts semver, dotted numeric, PEP 440 (`2.2.0rc1`, `3.2.post1`) and Maven (`5.0-M2`, `1.0-SNAPSHOT`) forms.
> - **Pre-release:** any tag identifier in a fixed keyword list (`alpha`, `a`, `beta`, `b`, `rc`, `dev`, `snapshot`, `m`, `preview`, `nightly`, ... see DSL-V2-RFC §3.3.4). Other tags are post-release qualifiers and rank above the bare release.
> - **Order:** core numerically, then pre-release < release < post-release, then tag identifiers (numeric before alphanumeric, `rc.2` < `rc.10`), then the trimmed string bytewise. The order is total on parseable strings, so a sort never depends on input order. Unparseable values sort after every version in both directions and keep input order, like `type: num`.
> - **`op: prerelease`:** true for a parseable version with a pre-release tag; `not: true` gives "stable". It takes no operand.
> - **Enabling option `scalarRows`:** a collection over an array of strings yields `{ _value }` rows, so `sort` and `filter` can work on bare version lists. A lone scalar at the path becomes one row, so `concat` can add a `latest_version` field to the candidates.
> - **Enabling option `pagination.totalOnly`:** a page reports `total` without `returned` or `truncated` (APIs.guru provider pages). It is modelled on P7's `returnedVar` and rejects contradictory combinations.
> - **Bounds:** the four version limits above, `sort` ≤ 8 keys (now validated for collections and sections; `dir` and `type` are checked by both compilers). Parsing is linear; sorting is `O(n log n)` with each value parsed once.
> - **Agreement:** Go and the compiler share `internal/extract/dsl/testdata/version_validation_cases.json`, down to the message. The hub test pins the limits to the Go constants. The fuzz target is `FuzzDSLVersionOrder`.
>
> **Migrations:** 5 twin routes, byte-identical against legacy goldens captured first on synthetic fixtures.
>
> - **`lang-registry-pack`** Anaconda (`api.anaconda.org/package/...` and the `anaconda.org` page twin): candidates are `versions[]` (first 50 truthy) plus `latest_version`, filtered by length and a version shape; the stable pick falls back to the newest of any kind, then to `latest_version`.
> - **`os-package-pack`** winget (`api.winget.run` and the `winget.run` page twin): the first 100 `Versions[]` strings. One `defaults` spec serves the `Package` envelope and the root object, picked by a variant.
> - **`apis-guru`** `/v2/*.json`: metrics counters as a variant; provider pages as an `objectEntries` table of the first 25 APIs with `pagination: { totalVar, totalOnly: true }`.
>
> The legacy mode names (`anaconda_json`, `winget_json`, `apis_guru_json`) stay compiled in and dispatch to the dslV2 route for their API host. The Go formatters are deleted; the shared version helpers stay for the routes below.
>
> **Not migrated** (each needs more than version ordering):
>
> - **deps.dev:** reverse source order, pinning the default version first, and dedupe by version. These need P3 sort by an itemVar plus `reverse` / `pinFirst`.
> - **Libraries.io, Repology:** multi-shape dispatch, grouping by repository and lookups across sibling arrays. (Libraries.io is migrated in batch 23 with the `max` / `min` list aggregation extension.)
> - **NuGet registration:** paged leaf fetches.
> - **Snapcraft, Chocolatey:** channel rank before version.
>
> **Deliberate differences on payloads the fixtures do not exercise:**
>
> - **Version semantics:**
>   - PEP 440 and Maven forms parse and are classified. Legacy treated `2.2.0rc1` and `135.0a1` as unparseable "stable" values.
>   - Pre-release detection is the keyword list: `-M1`, `a1`, `b1` and `-prerelease` are pre-releases.
>   - Tags on the same core order numerically (`rc.10` > `rc.2`); legacy compared strings.
>   - Post-release qualifiers rank above the release; up to 16 core segments (legacy 6); `_` is a tag separator.
> - **Values:** numbers and booleans in a versions array become candidates. Values are capped by the DSL's `sliceMax`, not `SanitizeSchemaPlainField`.
> - **Dates:** winget `UpdatedAt` values that are not ISO dates are dropped, not reformatted. Impossible calendar dates such as `2026-02-30` are kept.
> - **Links:** only a bare-origin URL gains the trailing `/`; other `SanitizeSchemaHTTPSURL` normalizations are not applied. The APIs.guru `swaggerUrl` uses `resolveUrl`.
> - **Guards:** `rejectJsonError` replaces legacy's JSON-error check (and runs on the `Package` object for winget). An APIs.guru `numSpecs` that is an empty string no longer selects the metrics shape.
> - **Caps:** the versions cap counts truthy elements; legacy counted non-empty sanitized strings.

**Original sketch**

- Semver-ish ordering (numeric dot segments; a pre-release sorts below its release; non-versions sort last).
- A `prerelease` condition op.

**Unlocks:** 3 functions / ~8 routes (~25 est.): deps.dev, Libraries.io, Repology. It also needs P3 (`sort` by an itemVar, `reverse`, `pinFirst`).

**Bounds:** at most 16 segments, each segment at most 64 bytes.

---

### P10. Shared definitions across variants: `defaults`

> **Implemented** (as shipped). Reference: [DSL-V2-RFC §3.3.2](../adapters/DSL-V2-RFC.md).

**Shape:** `defaults: { guard, source, collections, vars, emit, section }` at spec level.
- `section` is merged into every `emit.sections[]` entry, so variants that only differ in `arrayPath` share one row shape.
- `defaults` is inherited by every `variants[].extract`, by `fallback`, and by the spec's own body. The own body inherits only when it has its own `source` or has no variants.

**Precedence:** the branch always wins.
- Blocks merge per key. Named maps (`vars`, `collections`, `recordFields`, `recordTypes`, `itemVars`) merge per entry.
- Lists and nested blocks are replaced whole.
- A nested `defaults` beats its parent's.
- A branch cannot delete an inherited key.

**Bounds:**
- Resolved at decode time in Go (loader and WASM). No runtime merge cost.
- Every validator bound applies to the merged branches.
- The expanded spec is capped at 1 MiB.

**Migrated:** `stockist` (2 routes), `storemapper`, `storerocket`. Each is one spec: `defaults` holds the shared store-locator row, and variants dispatch on its envelope (`locations` / `stores` / `results.locations` / root array).
- Goldens are byte-identical to the legacy Go output.
- `formatLocatorEnvelopeJSON` and `formatStoreRocketLocationsJSON` are deleted.
- The platform-companion modes now run the adapter's `dslV2` spec.

**Original sizing:**
- No new capability: it removes the copy-pasted vars and emit blocks (Congress repeats one var chain 7 times).
- Sample: 11 functions / ~51 routes would shrink their YAML by 40–70%.

---

### P11. Line readers: `text.mode: keyValue | lines`

> **Implemented**, with the CSV/TSV table reader (`needs-primitive:csv-tsv-table`) folded in as options on the existing `delimited` source. Reference: [DSL-V2-RFC §3.1.3](../adapters/DSL-V2-RFC.md). Code: `internal/extract/dsl/line_readers.go`; compiler `validateLineReaderSourceV2` / `validateSectionRecordLimitV2` in `hub/scripts/adapter-schema-and-docs.mjs`.
>
> - **`delimited`** (`encoding/csv`): `headerCase: lower`, `requireHeaders` / `requireAnyHeaders`, `minColumns`, `comment`, `skipRows`, `strictQuotes`, `fixedFields`, `dropPartialLastLine` and a P3 `where` row filter. The root adds `matchedRows` (every row that passed `where`, counted past `maxRows`), `partialLastLine`, `scanTruncated` and `bodyBytes`. `maxRows` rises to 2,000 (= `MaxCollectionItems`).
> - **`lines`:** `set` (prefix → root field), `sticky` (prefix → field carried onto later rows), `commentPrefixes`, `stripPrefixes`, `skipBlocks`, `rejectChars`, `maxLineBytes`, `maxLines`.
> - **`keyValue`:** `sep`, `keyCase: lower`, `allowKeys`, `blocks: blank`, `newBlockOnRepeat`, plus the shared line options. Repeated keys become arrays under `fields`; `entries` keep document order with a `keyIndex` for first-appearance grouping.
> - **PGP armor** is `skipBlocks` (`start` through `end`, or through the next blank line), so the security.txt row in section 5 moves too.
> - **Enabling additions:** `guard.rejectAnyProbe` (64 KiB probe deny-list), `pagination.truncatedVar` (force `truncated` on a Range-cut prefix) and section `recordLimit` (a 50-row table with 25 records).
> - **Deferred:** `BEGIN:X`/`END:X` blocks as entries, RFC 5545 line unfolding and `;param` stripping (vCard, iCal). No adapter route needs them; the iCalendar engine stays in Go.
> - **Bounds:** 2 MiB, 5,000 lines, 2,000 rows, 1,000 blocks, 256 values per key, 100,000 scanned CSV rows; option lists ≤ 16 entries of ≤ 64 bytes.
> - **Agreement:** Go and the compiler share `internal/extract/dsl/testdata/line_readers_validation_cases.json`, down to the message. The hub test pins `DSL_V2_LINE_READER_LIMITS` to the Go constants. The fuzz target is `FuzzDSLLineReaders`.
>
> **Migrations:** 7 twin routes, byte-identical against legacy goldens captured first on synthetic fixtures. Every legacy mode name stays compiled in and dispatches to the dslV2 route; the Go formatters are deleted.
>
> - **`cisa-kev`** (`cisa_kev_csv`): lower-cased header projection, `where` on a CVE-shaped `cveid`, `?cve=` filtering through a collection, `matchedRows` as the total.
> - **`exploit-db`** (`exploit_db_csv`): `dropPartialLastLine` on the 2 MiB Range prefix; `truncatedVar` when the body was cut or reached 2,000,000 bytes.
> - **`everycrsreport`** (`everycrs_csv`, `/reports.csv`): `requireAnyHeaders: [number, title]`; always a prefix, so `truncatedVar` without a total.
> - **`security-txt`** (`security_txt_text`): `keyValue` with PGP `skipBlocks`, dash-unescaping, RFC 9116 `allowKeys`, a Contact-scheme collection guard and array records from `fields.*`.
> - **`javadoc-dokka`** (`javadoc_element_list_text`): `lines` with `set` for `$dokka.format:` and `sticky` for `module:`.
> - **`cms-price-transparency`** (`cms_hpt_txt`, `/cms-hpt.txt`): `keyValue` blocks split on blank lines and on a repeated `location-name`; WAF markers in `rejectAnyProbe`; 50 rows with `recordLimit: 25`.
> - **`open-product-wikidata-gtin`** (`opengtindb_text`): `keyValue` with `sep: "="`; `error=0` required; GTIN shape by P2 `regex` (legacy checks shape only, see P8).
>
> **Not migrated (reason):**
>
> - `cms_mrf_csv`: binary magic-byte sniffing (section 5).
> - `imdb_datasets_tsv`, `usgs_water_rdb`, `public_share_csv`: the table columns are the file's header in file order (P7 `from: headerRow`, deferred). IMDb and RDB also split on raw tabs without quote handling, so `encoding/csv` would change titles that contain `"`.
> - `fed_h15_csv`: transposed metadata rows (Series Description, Unit, Multiplier, Unique Identifier) before the observations; the series are columns.
> - `fhfa_hpi_csv`: chooses headered or 4-column headerless parsing from the first cell, and any malformed record fails the whole page.
> - `boarddocs_text`: sniffs JSON, XML or HTML; not line-based.
> - `ukg_pro_html`, `paylocity_html`: tagged `csv-tsv-table` but they are HTML hydration extractors.
> - `ParseLlmsTxt` (section 5), robots.txt (no adapter route), the iCalendar and delimited universal engines (no adapter route).
>
> **Deliberate differences on payloads the fixtures do not exercise:** summarized here; the PR lists them per route.
>
> - **Text:** values go through `stripTags` plus the Stage 3 sanitizer instead of `SanitizeSchemaPlainField`; truncation is in UTF-16 units; `{host}` is lower-cased.
> - **Probes:** HTML/WAF checks use the 64 KiB probe (legacy: 2–8 KiB).
> - **URLs:** links and URL cells use `resolveUrl`, which also drops private and non-public hosts. security.txt pre-encodes only spaces and brackets before resolving.
> - **CSV:** header checks match exact lower-cased keys instead of a header-line prefix; `matchedRows` stops at 100,000 scanned rows; legacy CISA KEV filter totals were exact over the whole catalog, the DSL's over the 2,000 kept rows.
> - **Dates:** the ISO date prefix is taken by `regex` rather than `waveCommonFindISODateInText`.
> - **opengtindb:** the first `error=` line wins (legacy: the last); `?ean` / `?gtin` query keys are matched case-sensitively.

- **`keyValue`:** `sep`, block delimiter (blank line or `BEGIN:X`/`END:X`), RFC 5545 line unfolding, `;param` stripping, repeated keys become arrays, `allowKeys`.
- **`lines`:** classifies each line by literal prefix into rows, with a sticky "current heading" field.

**Unlocks:** 6 functions / ~5 routes plus 3 `universalEngine` entry points. Examples: opengtindb, CMS HPT txt, security.txt (minus PGP armor), vCard, iCal.

**Bounds:** 2 MiB input, 5,000 lines, 1,000 blocks.

---

### P12. XML tree mode and tree flatten (lowest priority)

> **Implemented: `xml.mode: tree`** (as shipped). Reference: [DSL-V2-RFC §3.1.4](../adapters/DSL-V2-RFC.md). Code: `internal/extract/dsl/xml_tree.go`; compiler `validateXmlTreeV2` in `hub/scripts/adapter-schema-and-docs.mjs`. `flattenTree` is not implemented: no migrated route needed it.

The proposal:

- **`xml.mode: tree`:** bounded XML-to-JSON (`@attr`, `#text`, `#tag`, repeated elements become arrays, depth ≤ 24) so every JSON feature applies.
- **`flattenTree {childrenPath, maxDepth ≤ 4, depthField}`:** flattens nested children into rows with a depth field.

**Unlocks:** DailyMed SPL, MedlinePlus, DBLP, ECFR; possibly AEM later. About 4–7 routes in the sample.

**As shipped:**

```yaml
source:
  kind: xml
  xml:
    mode: tree
    requireAnyTags: [ nlmSearchResult ]
    tree:
      foldCase: true                 # lower-case element and attribute keys
      namespaces: { dc: "http://purl.org/dc/elements/1.1/" }   # bound prefix -> `dc:creator`; others use the local name
      alwaysArray: [ document ]      # keys that are arrays even when single
      mixedText: { content: "" }     # flatten all descendant text, joined with the separator
      keyAttr: { content: name }     # <content name="title"> is keyed `title`
      select:
        docs: { tags: [ document ], maxItems: 1000 }   # outermost matches in document order, with `#tag`
      maxBytes: 2097152              # also maxDepth, maxNodes, maxAttrs
```

- **Mapping:** the document element is written under its own key. A leaf without attributes is its text (untrimmed). An element with attributes or children is an object: `@attr` keys, `#text` for direct text that is not whitespace-only, and child keys. Repeated siblings become arrays in document order.
- **Additions to the proposal**, each needed by a migrated route and generic beyond it:
  - `keyAttr`: name/value vocabularies key elements by an attribute (MedlinePlus `<content name="FullSummary">`, Solr `<str name="id">`, property lists `<entry key="...">`).
  - `select`: polymorphic record lists (DBLP `article` / `inproceedings` / `phdthesis` / ...) become one list of objects with `#tag`, read by sections with `arrayPath`.
  - `mixedText`: inline markup inside a text field (`<title>A <i>b</i></title>`, highlighted search snippets) becomes one string.
- **Security bounds:**
  - `encoding/xml` with no entity map: the five predefined entities and character references decode; any other reference stays literal.
  - A DOCTYPE, or any other `<!...>` declaration, rejects the document. No DTD is read, so there is no external entity resolution (XXE) and no entity expansion (billion laughs).
  - A non-UTF-8 encoding declaration stops the parse. A syntax error keeps what was read before it, like the legacy token loops.
  - `maxBytes` ≤ 4 MiB (default 2 MiB, larger bodies rejected); `maxDepth` ≤ 32 (default 24, deeper subtrees skipped); `maxNodes` ≤ 50,000 (default 20,000, parsing stops); `maxAttrs` ≤ 64 per element (default 32); names ≤ 128 bytes; ≤ 64 names per list or map; ≤ 16 namespaces; ≤ 8 selects, `maxItems` ≤ 1,000 (default 500); separators ≤ 8 bytes.
  - Conversion is iterative over the depth-bounded tree, so no recursion depth depends on input.
- **Agreement:** Go and the compiler share `internal/extract/dsl/testdata/xml_tree_validation_cases.json`, down to the message. The hub test pins the limits to the Go constants. The fuzz target is `FuzzDSLXMLTree`.

> **Migrations:** 2 twin routes, byte-identical against legacy goldens captured first on synthetic fixtures. Both legacy mode names (`medlineplus_xml`, `dblp_xml`) stay compiled in and dispatch to the dslV2 routes. Their Go formatters are deleted.
>
> - **`medlineplus`** (`wsearch.nlm.nih.gov/ws/query`): `keyAttr` + `mixedText` turn each `<document>` into `{title, organizationname, fullsummary, snippet, @url}`; a `collection` keeps the first 25 documents with a title or full summary; total is `math max` of `<count>` and the kept length.
> - **`dblp`** (`/rec/*.xml`): `select` lists the publication records of every kind; P4 `each` builds the author list, P1 `recordTypes` keeps it an array.
>
> **Not migrated (reason):** the other `xml-feed-namespaces` entry points cannot be byte-identical yet.
>
> - `cbo_rss_xml`, `gao_rss_xml`: legacy scans up to 200 `<item>`/`<entry>` blocks as text, counts every raw block ("Feed Items") and collects links from all 200, but emits 25 rows. The DSL has no separate uncapped count and link list.
> - `cisa_advisories_rss`, `exploit_db_rss`: the CVE list is every regex match in title and raw description (≤ 10), upper-cased and deduped into an array. `regex` has no find-all-to-array mode. `NextCursor` depends on another `<item` after the 25-row cap.
> - `chocolatey_xml`: ranks entries by `isLatestVersion`, then stable before prerelease, then version. P9 `sort.type: version` covers only the last key; the rank-then-version order is an open gap (also needed by snapcraft).
> - `edge_cloud_changelog_xml`, `medium_rss_xml`, `newsletter_rss_xml`, `newswire_rss_xml`, `npr_pbs_rss_xml`: each field takes whichever candidate tag (`pubDate` / `published` / `updated` / ...) comes first in document order; `coalesce` uses a fixed priority. The feed total also counts titled items past the 25-row cap.
> - `dailymed_spl_xml`: section bodies are cut at 2,400 raw bytes of text runs before whitespace collapse and the 1,200-character cap; the DSL cuts after cleanup.
> - `fpds_atom_xml`: PIID, signed date, amount and agency are the first descendant with that local name at any depth (award and IDV records nest differently); paths have no recursive descent. Any XML error fails the whole document.
> - `google_shopping_feed_xml`: parses `g:price` / `g:sale_price` into an amount plus a currency from the code or symbol, with the sale price inheriting the currency; matches the literal `g:` prefix, not the namespace.
> - `kml_placemarks`: stays in Go (section 5): its own tokenizer that skips heavy geometry, Folder ancestry and lat/lon reordering.
> - `ofac_sdn_xml`: keeps only complete `<sdnEntry>` blocks of a Range-cut file and reports the cut tail; the tree closes a partial last entry and keeps it.
> - `bigcommerce_sitemap` (catalog): returns typed catalog records, handles `urlset` vs `sitemapindex`, and needs `parse-json-in-string`.
>
> **Deliberate differences on payloads the fixtures do not exercise:**
>
> - **Both:**
>   - A DOCTYPE (or other `<!...>` declaration) rejects the payload. The legacy decoders skipped it.
>   - Text cleanup is the DSL's (`stripTags` plus the Stage 3 sanitizer), not `SanitizeSchemaPlainField`: `<` and `>` in text are not re-escaped as `&lt;` / `&gt;`, and unsafe Markdown links are not neutralized first in table cells. MedlinePlus strips `<script>` / `<style>` blocks with a `regex` step; other dangerous subtrees (`iframe`, `object`, ...) lose only their tags.
>   - Field filters test the raw values: an element whose text is only markup (`&lt;b&gt;&lt;/b&gt;`) counts as present.
>   - Over-long element names (> 128 bytes), more than 64 attributes, more than 20,000 elements or nesting deeper than 24 are cut by the tree bounds.
> - **MedlinePlus:** a `<content>` element with attributes other than `name`, or a second non-empty title, is read through `[*]` (first non-empty raw value), not the legacy first non-empty *cleaned* value. A `<count>` above 2,147,483,647 is capped there. Text split across many runs is not cut at 3,000 bytes before cleaning.
> - **DBLP:**
>   - The author list is `author` elements, or `editor` elements when there is no author; legacy merged both in document order.
>   - The venue is the first of `booktitle`, `journal`, `school`, `publisher` in that order; legacy took whichever came first in the document.
>   - A record title that is only dots is dropped; legacy kept the remainder after removing one trailing dot.
>   - Elements nested inside fields (other than inline markup in a title, which both drop) are not read as fields. Legacy read the most recently opened element at any depth inside a record.

---

### P13. HTML selection over a JSON string field: `source.json.htmlFragments`

> **Implemented.** Reference: [DSL-V2-RFC §3.1.2](../adapters/DSL-V2-RFC.md). Code: `internal/extract/dsl/html_fragments.go`; compiler `validateJsonHtmlFragmentsV2` in `hub/scripts/adapter-schema-and-docs.mjs`.

It is the reverse of `json.embeddedFrom`. `embeddedFrom` finds JSON inside an HTML page. A fragment entry finds HTML inside a JSON response: a string field such as a review widget's `{"html": "<div class='jdgm-rev'>..."}`.

```yaml
source:
  kind: json
  json:
    htmlFragments:
      - path: html               # dot-path to the string field; no [*]
        maxBytes: 524288          # optional; default 512 KiB, max 2 MiB
        selectAll:
          revs:
            css: .jdgm-rev
            maxItems: 200
            fields:
              id: { cssAttr: { selector: ":scope", attr: data-review-id } }
              title: { cssText: [ .jdgm-rev__title ] }
        tables: { specs: { css: table, mode: kv } }
        dlKv: { facts: { css: dl } }
```

- **Readers:** the HTML source's own `selectAll`, `tables` and `dlKv`, with the same field reads (`cssText`, `cssAttr`, `cssAllText`, `cssHtmlToMd`, `stripTags`) and the same caps.
- **DOM:** the fragment goes through the HTML source's bounded parser (`parseHTMLDoc`): NUL and zero-entity strip, UTF-8-safe cut at `maxBytes`, and node, depth and visit budgets. `script`, `style` and similar subtrees never reach text reads.
- **Outputs:** each named result is written into the root object under its name, after root shaping (`wrapRootArrayAs`, `rootPath`, `findInArray`, `parallelArrays`). Sections (`arrayPath: revs`), vars (`widget.0.avg`, `revs[*].title`, `lenOf: revs`) and guards read it like any JSON field. `kv` tables and `dlKv` keep document order for `kvTables`.
- **No effect when absent:** a path that is missing, not a string, or blank writes nothing. The caller's parsed root, which the variant cache shares, is never modified.
- **Bounds:**
  - at most 4 fragments per spec;
  - at most 16 outputs per fragment, with output names that are identifiers of at most 64 chars and unique across the spec;
  - `path` ≤ 256 chars;
  - `maxBytes` 0..2 MiB per fragment, and at most 2 MiB parsed across all fragments of one spec (later fragments write nothing once the budget is spent);
  - `selectAll.maxItems` ≤ 500, `tables.maxRows` ≤ 500, `tables.maxCols` ≤ 32.
- **Agreement:** Go and the compiler share `internal/extract/dsl/testdata/html_fragments_validation_cases.json`, down to the message. The hub test pins the limits to the Go constants. The fuzz target is `FuzzDSLHTMLFragments`.

> **Migrations:** 3 twin routes, byte-identical against legacy goldens captured first on synthetic fixtures.
>
> - **`judge-me`** (`/reviews/reviews_for_widget`, `/api/v1/widgets/product_review`, `/api/v1/reviews`): one `defaults` review layout with two variants.
>   - JSON `reviews[]`.
>   - HTML-in-JSON: `htmlFragments` turns `.jdgm-rev` nodes into `revs` rows with the JSON shape's field names, and the widget summary into `widget`.
>   - Ratings, dates (validated ISO kept as written, RFC 1123/822 to UTC RFC 3339, `YYYY/MM/DD` to `YYYY-MM-DD`) and totals are P2 `regex` / `math` / `formatDate` steps.
> - **`mitre-cwe-capec`** twin routes 0 and 1 (`cwe-api.mitre.org/api/v1/...` and `cwe.mitre.org/data/definitions/{id}.html`):
>   - A root-array variant renders the ID | Type | Name list.
>   - A `fallback` holds the object branches (P10 `defaults` plus `Weaknesses` / `Categories` / `Views` variants) with P7 `pagination.returnedVar`.
>
> Both legacy mode names (`judgeme_reviews`, `mitre_cwe_json`) stay compiled in and dispatch to the dslV2 routes. Their Go formatters are deleted. `formatReviewsCommon` stays because other review formatters use it.
>
> **Not migrated:** `stamped-loox-junip`. Its JSON formatter reads plain JSON only (Stamped `data[]`, Junip and Loox lists) and parses no HTML, so this primitive does not apply. What blocks it is the missing tenant-keyed live fixtures for the Junip and Loox routes.
>
> **Deliberate differences on payloads the fixtures do not exercise:**
>
> - **Text (both):**
>   - Plain-text conversion is the DSL's (`stripTags` plus the Stage 3 sanitizer), not `SanitizeSchemaPlainField`.
>   - Entities decode in full, and `<` / `>` are left to the Stage 3 sanitizer instead of being re-escaped as `&lt;` / `&gt;`.
>   - Review text, titles and authors escape Markdown brackets the legacy way, but unsafe links are not neutralized first. The brackets are escaped, so no link renders.
> - **Field fallbacks (both):** a chain such as `product.title` → `productName`, or `body` → `text`, takes the first non-empty *raw* value. A value that sanitizes to empty (`"<b></b>"`) no longer falls through to the next field.
> - **Judge.me rows:**
>   - Rows are filtered on raw field presence, capped at 25, and then dropped when every normalized value is empty. A review whose fields are all invalid (for example only `rating: 9`) uses one of the 25 slots. Legacy skipped it without using a slot.
>   - `returned` counts rendered review blocks. A review with only an id or a date is a record but no longer counts toward `returned`.
>   - `truncated` is `total > returned`. Legacy also set it when more than 25 reviews were present but `total_count` was lower.
>   - The product title is searched across every review or node, not only up to the 26th accepted review.
>   - A page with no product title whose reviews all have raw but invalid fields renders a URL-titled page without a Reviews section. Legacy rejected it.
> - **Judge.me error envelope:** `guard.rejectWhen` mirrors the legacy keys: error keys, status-like fields ≥ 400, `meta.responseCode` ≥ 400, `success: false` and `code: rest_*`. Two cases now also reject: a string `"false"` in `success`, and a non-zero number in an error key other than `errorCode`.
> - **MITRE root array:** `total` is the array length and `returned` the rendered rows. When some entries lack an `ID`, or there are more than 25, `truncated: true` is now reported. Legacy omitted it.
> - **MITRE object:**
>   - The first entry comes from a collection (`limit: 1`), so a non-object first entry is skipped in favour of the first object. Legacy rejected the page.
>   - A mitigation whose `Description` sanitizes to empty uses one of the 12 slots.
>   - `Phase` elements are trimmed before the 48-unit cut, so a cut that lands on a space keeps it.
>   - The legacy "negative message on an envelope with at most 4 keys" check is not mirrored. It only matters for an error envelope that also carries a non-empty `Weaknesses`, `Categories` or `Views` list.

**Unlocks:** review widgets and CMS APIs that ship rendered HTML in JSON. Examples: Judge.me widgets, Shopify section rendering, Drupal and WordPress `rendered` fields, Discourse `cooked`.

### P14–P17. Small primitives: `findAll`, `caseInsensitive`, `headingTemplate`, `sanitizeUntrusted`

Four small, independent gaps that each blocked a handful of routes. Shared validation messages live in `internal/extract/dsl/small_primitives.go`. Go (`TestDSLV2SmallPrimitivesValidation`) and the hub (`hub/test/adapter-dsl-small-primitives.test.ts`) run the same case table, `internal/extract/dsl/testdata/small_primitives_validation_cases.json`. The hub test also pins the messages and bounds to the Go constants.

#### P14. `regex` `mode: findAll`

```yaml
cves:
  paths: [ desc ]
  steps:
    - { op: regex, mode: findAll, pattern: '\bCVE-\d{4}-\d{4,7}\b', ignoreCase: true, case: upper, dedupe: true, limit: 10, maxMatches: 30 }
    - { op: join, sep: ", " }
```

- **Output:** a list of every match, or of capture `group` N, of the current value. Empty matches are skipped. `case: lower | upper` folds each match, `dedupe` keeps the first of equal matches, and `limit` keeps the first N. No match gives `""`, so `whenVars` and `omitEmpty` behave as for any empty var.
- **Bounds:** the input is at most 64 KiB, as for every regex mode. At most `maxMatches` matches are scanned (default and cap 4096). `limit` is 0–4096. The joined output is capped at the scalar output limit. RE2 keeps every scan linear.
- **Validation:** `dedupe`, `maxMatches` and `case` are only valid on `findAll`, and `dedupe` / `maxMatches` are rejected on other ops. `group` must exist in the pattern.
- **Migrated:** the CISA and Exploit-DB RSS routes (`cisa_advisories_rss`, `exploit_db_rss`), whose CVE column is "every CVE id in the description, uppercased, de-duplicated, at most 10".

#### P15. `caseInsensitive` key lookup

```yaml
collections:
  rows: { arrayPath: jobs, caseInsensitive: true }
vars:
  title: { paths: [ title, JobTitle ], caseInsensitive: true }
  total: { lenOf: jobs, caseInsensitive: true }
```

- **Lookup:** each path is first tried with exact keys. Only when no path resolves is it retried with every object key matched by Unicode case folding (`strings.EqualFold`). When several keys fold to the same segment, the lexicographically smallest key wins, so the result never depends on map order.
- **Scope:** vars with `paths` or `lenOf`, item vars, and collections with `arrayPath` / `arrayPaths`. Anywhere else it is rejected.
- **Bounds:** a fold costs one scan of that object's keys per path segment. Paths keep their existing segment and fan-out limits.
- **Migrated:** the Paylocity job feed (`paylocity_feed`). Its `{"Jobs": [...]}` key and field names arrive in any case.

#### P16. `emit.headingTemplate` and `pagination.omitTruncated`

```yaml
emit:
  titleTemplate: "Shopify Filter Catalog"
  headingTemplate: "Shopify Filter Catalog ({total} products)"
  pagination: { totalVar: total, omitTruncated: true }
```

- **`headingTemplate`:** the Markdown H1 differs from `title`. It expands like `titleTemplate` (vars, route params, `{_returned}`, `{_total}`), goes through the same meta-field sanitizer, and has its brackets escaped. An empty expansion falls back to the title. At most 512 bytes.
- **`pagination.omitTruncated`:** reports `total` and `returned` but never `truncated` or the derived cursor. It is for legacy documents that never carried a truncation flag. It cannot be combined with `truncatedVar`, `omitFalseTruncated`, `cursorMode` or `totalOnly`.
- **Migrated:** the Shopify filter apps and Rebuy / Searchanise JSON routes (`shopify_filter_apps_json`, `rebuy_searchanise_json`).

#### P17. `sanitizeUntrusted` step

```yaml
text: { paths: [ text ], steps: [ { op: sanitizeUntrusted } ], sliceMax: 600 }
```

- **What it does, in order:**
  1. Strips invisible and smuggling characters.
  2. Strips tags with the linear tag stripper.
  3. Decodes entities.
  4. Rewrites the script-capable schemes `javascript:`, `vbscript:`, `data:`, `file:` and `blob:` (any case) to `blocked:`.
  5. Runs the existing scraped-Markdown sanitizer (`SanitizeScrapedMarkdown`), which the runtime injects through `SanitizerHooks`.
  6. Trims the result.

  Without the hook (bare `dsl` package), it falls back to escaping dangerous raw HTML outside code fences.
- **Bounds:** every pass is linear, and the output is capped at the scalar output limit.
- **Not migrated with it:** `threads_api_json` and `beehiiv_api_json`. The step reproduces their text, but their list records keep the post text's newlines. The Stage 3 record sanitizer (`enforceStandaloneRecordStringInvariants`) flattens newlines in every DSL record string on purpose, and weakening that invariant for two routes is not worth it. Both stay in Go until records gain a reviewed multi-line text type.

#### P18 (considered, skipped): FFIEC

The FFIEC route builds data-driven columns from a payload that is not an array of objects. P7 `autoColumns` derives columns only from arrays of objects. Extending it would need a new collection shape or a second `autoColumns` mode for a single route, which breaks the "general, bounded primitive" rule (section 2). The route stays in Go until a second route needs the same shape.

### P19–P22. Listing primitives: `caseInsensitive` conditions, `limitAfterRequire`, `pageSize`, `findArray`

Four gaps shared by the jobs listing formatters (wave2d / wave3). They are numbered after P18, which was considered and skipped. Shared validation messages live in `internal/extract/dsl/listing_primitives.go` and `find_array.go`. Go (`TestDSLV2ListingPrimitivesValidation`) and the hub (`hub/test/adapter-dsl-listing-primitives.test.ts`) run the same case table, `internal/extract/dsl/testdata/listing_primitives_validation_cases.json`. The hub test also pins the messages and bounds to the Go constants.

#### P19. `caseInsensitive` on a condition's `field`

```yaml
guard:
  rejectWhen:
    - { field: errorMessage, op: exists, caseInsensitive: true }
    - { field: status, op: gte, num: 400, caseInsensitive: true }
```

- **Lookup:** the exact path is tried first. Only when it resolves to nothing is it retried with P15's fold lookup (`GetByDotPathFold`), so the lexicographically smallest folding key wins.
- **Scope:** condition leaves with `field`, in guards, variant `when.condition`, `when` steps and filters. It is rejected on a leaf without `field` and on an `all` / `any` group.
- **Why:** the shared legacy JSON error check reads its error and status keys in any case. P15 covered vars and collections but not conditions.

#### P20. Section `limitAfterRequire`

```yaml
sections:
  - { arrayPath: rows, limit: 25, limitAfterRequire: true, requireItemVar: title, columns: [ ... ] }
```

- **Behaviour:** every row is evaluated, and `limit` caps the rows that pass `requireItemVar` instead of the raw rows. The section's pre-limit count (`{_total}`, `pagination.totalFromCollection`) becomes the number of rows that passed.
- **Validation:** needs `requireItemVar` and `columns`, and cannot be combined with `groupBy`, `autoColumns` or `recordLimit`.
- **Bounds:** rows are still bounded by the collection cap (2000).
- **Why:** listing formatters collect every valid row and then keep the first 25. Slicing raw rows first drops valid rows that sit behind invalid ones.

#### P21. `pagination.pageSize`

```yaml
pagination: { totalVar: metaTotal, totalFromCollection: true, pageSize: 25, cursorMode: offset }
```

- **Behaviour:** `truncated` becomes `total > pageSize || returned > pageSize` (or `truncatedVar` is set) instead of `total > returned`. The cursor rules are unchanged.
- **Validation:** 1–2000, and cannot be combined with `omitTruncated` or `totalOnly`.
- **Why:** listing formatters report "truncated" only when the total does not fit one page of 25, even when fewer rows were valid.

#### P22. `findArray` collection source

```yaml
collections:
  rows:
    caseInsensitive: true
    findArray:
      keys: [ rootJobs, jobs, results, data, postings ]
      descend: [ props, pageProps, initialState, data ]
      itemKeys: [ title, position_name, name ]
      maxDepth: 8
```

- **Walk:** at an object, each `keys` entry is tried in order. An array is a candidate, and an object is searched in turn. Then each `descend` entry whose value is an object is searched. The first array with at least one object that has a non-empty `itemKeys` value wins (item keys fold when the collection sets `caseInsensitive`). A root array is reached through `source.json.wrapRootArrayAs`.
- **Bounds:** at most `maxDepth` levels (default and cap 8) and 16 entries in each key list. Keys are single object keys, not paths. Each node is visited at most once, so the walk is linear.
- **Validation:** `keys` and `itemKeys` are required, and `findArray` cannot be combined with another collection source.
- **Why:** staffing and SMB ATS APIs nest the same row array under different envelopes.

**Migrated with P19–P22:** `neogov_json`, `bullhorn_joborder_json`, `staffing_ats_json`, `manatal_jobs_json` (2 routes) and `smb_ats_json`. The wave2d jobs JSON routes (`paycom_json` ×2, `adp_wfn_json`, `eightfold_job_json` ×2, `eightfold_board_json` ×3) moved in the same batch with existing primitives. `usajobs_html` and `enterprise_ats_full_html` needed JobPosting JSON-LD normalization (including `baseSalary` formatting), SPA-shell checks and a balanced JavaScript-object reader for Phenom's `phApp.ddo`. `usajobs_html` moved with P25–P30, and `enterprise_ats_full_html` with P31–P34.

### P23–P24. Generic government and portal HTML: `autoColumns.from: headerRow`, `objectEntries.valueField`

Two gaps shared by the generic wave2c HTML fallbacks (science, health/transport and money portals). Go (`TestDSLV2AutoColumnsValidation`, `TestDSLV2ObjectEntriesValidation`) and the hub (`adapter-dsl-auto-columns.test.ts`, `adapter-dsl-object-entries.test.ts`) run the same case tables, `internal/extract/dsl/testdata/auto_columns_validation_cases.json` and `object_entries_validation_cases.json`.

#### P23. `autoColumns.from: headerRow`, `headerFallback`, `skipEmptyRows`

```yaml
source: { kind: html, html: { tables: { grid: { css: table, hasHeader: false } } } }
emit:
  sections:
    - arrayPath: grid
      limit: 25
      autoColumns: { from: headerRow, maxCols: 6, headerMaxChars: 80, cellMaxChars: 140, headerFallback: "Col {n}", skipEmptyRows: true }
```

- **Behaviour:** the first row of a positional table (`col0..colN`, as `tables` produces with `hasHeader: false`) supplies the column labels, and the remaining rows render. Columns are `col0` up to `maxCols`, in index order.
- **`headerFallback`:** the label for a blank header cell. `{n}` is the 1-based column number. Without it a blank header shows the column key.
- **`skipEmptyRows`:** drops rows whose rendered cells are all empty *before* `limit` and the section total count them. It also applies to the other `from` sources.
- **Validation:** `headerRow` is a primary source only. It cannot be combined with `fallback`, `labelsPath`, `pinFirst` or `exclude`, and it cannot be a `fallback.from`. `headerFallback` applies only to `headerRow` and is at most 64 chars.
- **Why:** portal pages put the header in an ordinary first `<tr>` (often `<td>`), so `hasHeader` cannot name the columns, and legacy skipped blank spacer rows.
- **Fuzz:** `FuzzDSLAutoColumns` has headerRow / skipEmptyRows seeds.

#### P24. `objectEntries.valueField`

```yaml
source: { kind: html, html: { dlKv: { dl: { css: dl } } } }
emit:
  sections:
    - objectEntries: { paths: [dl], valueField: value }
      limit: 20
      itemTemplate: "**{key}**: {value}"
```

- **Behaviour:** a scalar map entry (string, number, boolean) becomes a `{keyField: key, valueField: value}` row. Without `valueField`, only object entries become rows (unchanged). Arrays and nulls are still skipped. Rows stay in sorted key order.
- **Validation:** no leading or trailing spaces, at most 64 chars, and different from `keyField` (default `key`).
- **Why:** `dlKv` and many JSON envelopes are flat `label -> value` maps. Before P24 they could not become list items.
- **Fuzz:** `FuzzDSLObjectEntriesValueField`.

**Migrated with P23–P24:** 23 wave2c generic HTML routes. Science (`airnow`, `noaa-ncei-cdo`, `noaa-tides-currents`, `epa-envirofacts-echo`, `nps`, `openstreetmap`) and health/transport (`cdc-wonder-healthdata`, `cms-data`, `nppes-npi`, `transitland-gtfs`, `hrsa-samhsa-locator`, `bts-transtats`) use P23. Money (`irs-teos`, `fec`, `senate-lda`, `sam-gov`, `grants-gov`, `fpds-sam-contract-awards`, `treasury-fiscal-data`, `fdic-bankfind`, `cfpb-complaints`, `ncua-credit-unions`, `propublica-nonprofits`) uses P24. Legacy mode names stay compiled in and dispatch to the dslV2 routes.

**Migrated without a new primitive (batch 10):** the 7 wave2c econ generic HTML routes (`bls`, `bea`, `eia`, `census`, `usda-nass-fdc`, `college-scorecard`, `nces-ipeds`). They reuse P23 for the table and existing steps for the rest:

- **Composite titles:** `regex` replace splits a title on its separators into lines, trims and blanks generic segments, then rejoins the kept lines with " — " (a `when` step keeps the original title when nothing was dropped).
- **Paragraphs:** two filtered collections (`<main>`/`<article>` paragraphs, then every `<p>`) are chained with `arrayPaths`.
- **census JSON-LD fallback:** `whenVar` / `unlessVar` sections choose between the generic page and the JSON-LD name, description and URL.
- **Shell checks:** `probeContains` variants carry the SPA-shell guards, and a `requestUrl` `when` var carries the negative-URL check. The routes do not use `rejectNegativeShell`, because its generic-title check rejects pages titled "Home" or "Welcome", which the legacy title picker skips.

### P25–P30. Page state and typed element reads: `jsonLd`, `jsObjects`, `fallbackUnlessVars`, `eachVars`, `plainField`, `pathTypes`

These primitives cover the gaps of the wave2d jobs HTML formatters: named JSON-LD node lists, balanced JavaScript state objects, mid-chain fallbacks, per-element derived values, the legacy plain-field sanitizer, and JSON type tests. Go (`TestDSLV2PageStatePrimitivesValidation`) and the hub (`adapter-dsl-page-state-primitives.test.ts`) run the same case table, `internal/extract/dsl/testdata/page_state_primitives_validation_cases.json`. Runtime and adversarial tests are in `page_state_primitives_test.go`.

#### P25. `source.html.jsonLd`

```yaml
source: { kind: html, html: { jsonLd: { postings: { types: [jobposting], scriptContains: jobposting, expandItemLists: true, maxNodes: 60 } } } }
vars: { title: { paths: [postings.0.title], caseInsensitive: true } }
```

- **Behaviour:** `postings` is the list of JSON-LD nodes whose `@type` contains one of `types` (case-insensitive), in document order. `@graph` is always expanded. `expandItemLists` also expands `itemListElement[]` and its `item`. `scriptContains` keeps only scripts whose text contains the token (case-insensitive). No match gives an empty list, so `lenOf` reads `0`.
- **`exactTypes: true` (batch 46):** compares whole type names, with or without the schema.org URL prefix, so `Car` does not match `CarWash`. `types` becomes a priority list for nodes with several types, `"*"` matches every node, each node gets its matched name as `_type`, and a `@graph` that holds one object is read too. Two more options need it. `nested: true` also matches objects inside the nodes (depth ≤ 6, ≤ 500 objects, sorted keys). `resolveRefs: [location, offers.seller]` (≤ 12 dotted paths of ≤ 4 segments) replaces each bare `{"@id": X}` on those paths, also inside lists, with the page's node X. References copy at most 100,000 keys per entry. It cannot be combined with `expandItemLists`.
- **`microdata: true` (batch 48):** when no JSON-LD node matches, reads the page's Microdata items (`itemscope` with a matching `itemtype`) instead. An item becomes the node JSON-LD would give: `@type`, one key per `itemprop`, nested items as objects, repeated properties as lists. The value comes from `content`, `datetime`, `href`, `src`, `value` or the text, as the HTML standard says. At most 20 items, 400 values per page and 4 levels are read. It cannot be combined with `expandItemLists`, `nested` or `resolveRefs`.
- **Bounds:** at most 4 entries per source and 8 `types` each. Tokens are 1–64 printable ASCII characters with no surrounding whitespace. `maxNodes` is 0–100 (default 60) nodes visited per entry. Names are 1–64 characters with no `$` prefix, dots, brackets, `*` or spaces, and cannot repeat a `jsObjects` or `selectAll` name.
- **Fuzz:** `FuzzDSLJSONLdNamed`.

#### P26. `source.html.jsObjects`

```yaml
source:
  kind: html
  html:
    jsObjects:
      ddo: { locate: [ { anchor: phApp.ddo, assign: true, maxBytes: 250000 }, { anchor: '"ddo"', maxBytes: 120000 } ], maxDepth: 32 }
```

- **Behaviour:** each locator finds the **first** occurrence of the literal `anchor`. It is never a regex.
  - With `assign`, only whitespace, `=` or `:`, whitespace and then `{` may follow the anchor.
  - Without `assign`, the first `{` after the anchor is used.
  - The object ends at the matching `}`. The brace count tracks double-quoted strings and backslash escapes, so `}` or `</script>` inside a string never closes it.
  - The text is decoded as strict JSON with `UseNumber`. Single quotes, bare keys and trailing commas fail.
  - `jsLiteral: true` on a locator (batch 49) reads the object as a JavaScript literal: single quotes, bare keys, comments and trailing commas are rewritten to strict JSON first. It needs `assign` and does not work with `allowArray`. Script is never run; a value that is not a literal is dropped or fails the object.
  - `scriptTag: true` on a locator (batch 50) searches the opening tags of `<script>` elements for the anchor, ASCII case-insensitive, and decodes the whole element as JSON. Only elements without a `type`, or with `application/json` or `text/json`, count. `maxOccurrences` counts matching elements. Not with `assign` or `allowArray`.
  - `attribute: true` on a locator (batch 50) takes the anchor as an attribute name, ASCII case-insensitive, and decodes that attribute's quoted value, HTML entities first, as JSON. `maxOccurrences` counts such attributes. Not with `assign`, `scriptTag` or `allowArray`.
  - `requirePaths` (batch 50, at most 4) skips an object where no listed dot-path holds a non-blank scalar, a non-empty array or a non-empty object. Not with `allowArray`.
  - The first locator that yields an object wins. If none does, the name is absent.
- **Security:**
  - The scan is one linear forward pass and stops at `maxBytes` (0–1500000, default 250000; raised from 524288 in batch 49). An unclosed object costs at most that scan.
  - Depth (0–64, default 32), key count and array length are checked in one linear pass before decoding. 100k nested braces cost one pass and then a bounded failure.
  - The body is read up to `MaxHTMLBytes`.
  - Anchors are 1–128 bytes with no surrounding whitespace, braces, newlines or NUL. There are at most 4 locators and 4 entries.
- **Parity:** this mirrors `wave2dJobsExtractBalancedJSObjectAfterMarker` and `extractBalancedJSONAfterKeyLinearDeclHTML`. The DSL is stricter: its depth and array caps reject objects that legacy would decode.
- **Fuzz:** `FuzzDSLJSObjects`, with seeds for unclosed objects, 2k–100k nesting, quotes and `</script>` in strings, and NUL bytes. `TestReadJSObjectAdversarialIsLinear` bounds each adversarial body to a single pass.

#### P27. `guard.fallbackUnlessVars`

```yaml
guard: { requireVars: [urlChk, titleChk], fallbackUnlessVars: [title] }
fallback: { … }
```

- **Behaviour:** after vars are evaluated and `requireVars` pass, a blank var in `fallbackUnlessVars` runs `fallback` (or yields nothing when there is none). `requireVars` still fails the whole chain, so the shell checks on level 1 cover every fallback level.
- **Validation:** needs a `fallback`. At most 16 names, all declared vars (including `defaults.vars`), with no repeats.
- **Why:** legacy formatters try a structured source, then a DOM view, then a second DOM view. The decision between them depends on derived values (a cleaned title), not raw paths.

#### P28. `eachVars`

```yaml
locs:
  paths: [postings.0.jobLocation]
  each: { coalesceVars: [lStr, lAddr, lName] }
  eachVars:
    lStr: { paths: [_value], pathTypes: [string], steps: [ { op: plainField, maxChars: 120 } ] }
    lAddr: { template: "", steps: [ { op: joinNonEmpty, values: ["{l1}", "{l2}", "{l3}"], sep: ", " } ] }
  dedupe: {}
  join: "; "
```

- **Behaviour:** element-local vars, evaluated lazily against each element and memoized per element. A cycle reads `""`. Inside the element they shadow the element's own keys and the outer vars, which stay read-only.
- **Validation:** needs `each`. At most 16 entries. Names cannot be `_value` or contain `{}.[]*` or whitespace. An entry cannot use `each`, `eachVars`, `dedupe`, `collectLinks` or page-scoped selectors (`cssText`, `regexExtract`, …).
- **Fuzz:** `FuzzDSLElementVars`.

#### P29. `plainField`, `htmlToMd.noImages`, `cssHtmlToMdNoImages`, `regexExtract.source: probe | raw | markup`

- **`plainField` step** (`maxChars` 1–32000): the schema plain-field sanitizer (tag strip, entity decode, invisible-character strip, whitespace collapse, rune cap). In Go it is `SanitizeSchemaPlainField`; without the hook it falls back to the DSL's own tag strip.
- **`htmlToMd` with `noImages: true`** and **`cssHtmlToMdNoImages: true`:** convert without images and pass the result through the scraped-Markdown sanitizer, as the legacy rich-text helper does. `noImages` is valid only on `htmlToMd`. `cssHtmlToMdNoImages` needs `cssHtmlToMd`.
- **`regexExtract.source`:**
  - `probe` reads the raw body's first 64 KiB, which is what the guards see.
  - `raw` reads the whole raw body, bounded by `MaxHTMLBytes`.
  - Both include scripts and attributes. The scan uses RE2, so it is linear.
  - `markup` reads the part of the raw body that shows what the page is built with: start tags and their attributes, comments, scripts and styles. It leaves out visible text, JSON-LD, text attributes (`alt`, `title`, meta descriptions) and links, pictures and players that point to another site. Use it for the marker of a route without hosts: an article that names the platform, or links to it, does not match. The pattern is tried on the raw body first, so a page without the marker costs no more than with `raw`.

#### P30. `pathTypes`

```yaml
empStr: { paths: [postings.0.employmentType], pathTypes: [string] }
hasAddr: { lenOf: address, pathTypes: [object] }
```

- **Behaviour:** a `paths` hit is kept only when its raw JSON type is listed (`string`, `number`, `bool`, `array` or `object`). Any other hit counts as a miss, so the next path is tried. On `lenOf`, a value of an unlisted type gives `""`.
- **Validation:** needs `paths` or `lenOf`. At most 5 entries, from the five names, with no repeats.
- **Why:** legacy Go switches on the decoded type. For example, a numeric `employmentType` is ignored while the string `"12345"` is kept. String-based reads cannot tell the two apart.

#### P20 extension: `limitAfterRequire` on `itemBlockTemplate` sections

`limitAfterRequire` now also applies to `itemBlockTemplate` sections. A block whose template renders blank still collects `recordFields` and `collectLinkVars`. Together these allow a records-only section, where `limit` counts the rows that pass `requireItemVar`.

**Migrated with P25–P30:** `usajobs_html`. Its three-level chain is: JobPosting JSON-LD, then search cards, then the `#duties` / `<main>` view. The legacy mode name stays compiled in. `Wave2dJobsRunHTML` keeps the structural preamble (a markup body that is not JSON) and dispatches to the route.

Parity was checked two ways:
- **Golden fixtures:** byte-identical on all of them.
- **Differential test:** 60,000 synthetic pages, with randomized JSON-LD shapes, value types, dates, salaries, cards, SPA shells, error titles and non-ASCII text. There were no mismatches.

The route reproduces legacy behaviour in a few places:
- **Legacy `len()` checks:** these count UTF-8 bytes. The route counts bytes by widening each multi-byte rune with three bounded regex replaces before `lenLte` / `lenGte`.
- **`#duties` and the title anchor:** these are chosen when they exist, even if blank. An always-present attribute (`id`, `class`) acts as an existence flag.

Remaining differences (the DSL is stricter, or the case is negligible):
- When a `#duties` / `<main>` conversion is empty, legacy falls back to stripped plain text. The route yields nothing.
- The description tag probe looks only at the first 60,000 characters.
- The `JobPosting` token check folds case with RE2 `(?i)`, so it also matches `ſ` (U+017F).

### P31–P34. Rich text, page-title splitting and integer coercion: `cssRichText`, `keepEmpty`, `regexSplit`, `toInt`

These close the last gaps of `enterprise_ats_full_html`. Go (`TestDSLV2RichTextSplitPrimitivesValidation`) and the hub (`adapter-dsl-rich-text-split-primitives.test.ts`) run the same case table, `internal/extract/dsl/testdata/rich_text_split_primitives_validation_cases.json`. Runtime and adversarial tests are in `rich_text_split_primitives_test.go`; fuzz targets in `fuzz_rich_text_split_test.go`.

#### P31. `cssRichText` field reader

```yaml
selectAll:
  arts: { css: "article.article--details, main, article", maxItems: 4, fields: { b: { cssRichText: { maxChars: 16000 } } } }
```

- **Behaviour:** reads one element's inner HTML, trimmed. With `selector` `""` or `:scope` that is the matched element; otherwise it is the first matching descendant. When the HTML holds a tag (`<` followed by an ASCII letter, `!` or `/`), the result is the no-images HTML-to-Markdown conversion: the P29 converter with the scraped-Markdown sanitizer, cut at `maxChars` UTF-16 code units. When there is no tag, or the Markdown is blank, the result is the `plainField` text capped at `maxChars` runes. This is legacy `wave2dJobsRichText` applied per candidate element. A selector group in document order can therefore pick "the first candidate whose rich text is at least N bytes" with an ordinary `each` over the list.
- **Bounds:**
  - `maxChars` is 1–32000.
  - A `selectAll` entry with a `cssRichText` field needs `maxItems` 1–8, so one selector group costs at most 8 conversions.
  - The inner HTML is cut at 512 KiB (on a UTF-8 boundary) before conversion.
  - `selector` is at most 256 characters, with no surrounding whitespace.
  - The field cannot also use `cssText`, `cssAttr`, `cssAllText`, `cssHtmlToMd` or `stripTags`.
- **Fuzz:** `FuzzDSLRichText` checks for no panic, deterministic output, every value within `maxChars`, converter input within 512 KiB, at most `maxItems` conversions, and a 10 s hard bound per read. `TestCSSRichTextInputCapAndLinearTime` feeds two 1.4 MB articles.

#### P32. `selectAll.keepEmpty`

- **Behaviour:** a matched element whose fields all read empty is kept, as an object of empty strings, instead of dropped. `lenOf` then counts every match. Legacy `doc.First("main")` picks the first `<main>` even when it is empty, and then fails; without `keepEmpty`, the DSL would skip to the next non-empty one.
- **Validation:** a boolean. It never adds elements beyond `maxItems` (fuzzed together with P31).

#### P33. `regexSplit`

```yaml
ptSplit:
  regexSplit: { template: "{ptOk}", pattern: '\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+', limit: 6 }
  each: { coalesceVars: [ pOk ] }
  eachVars: { p: { paths: [ _value ], steps: [ { op: trim } ] } }
```

- **Behaviour:** expands `template` and splits it on the RE2 separator `pattern`, exactly as Go's `regexp.Split(s, limit)` does: the last part keeps the unsplit rest. The parts become the element list of `each`, with each part as `_value`. With no `join`, `each` returns the first non-empty element. That reproduces legacy `wave2dJobsCleanPageTitle`: the first of at most 6 separator-split parts that is not blank, generic or a job-board brand.
- **Bounds:**
  - `template` is non-blank and at most 512 bytes.
  - The expanded input is at most 64 KiB; a longer one splits into nothing.
  - `pattern` is 1–512 bytes, compiles as RE2 and must not match the empty string.
  - `limit` is 1–64.
  - It requires `each`, and cannot be combined with `paths`, `embeddedPaths`, `jsonLdPaths`, `template`, `literal`, `lenOf` or `coalesceVars`.
  - RE2 is linear, so one split is O(input).
- **Fuzz:** `FuzzDSLRegexSplit` checks that rejected patterns never run, that there are at most `min(limit, 64)` parts, that every part is a substring of the input and the first is a prefix, and a 5 s hard bound.

#### P34. `toInt` step

- **Behaviour:**
  - `mode: strict` (the default) is `strconv.ParseInt(trimmed, 10, 64)`: an optional sign and ASCII digits.
  - `mode: truncate` also accepts a finite float inside the int64 range and truncates it toward zero.
  - Anything else reads `""`.
  - Legacy `wave2dJobsIntFromAny` reads a JSON number through `Int64` then `Float64` (truncate), and a string through `Atoi` (strict). The route therefore reads `totalHits` with `pathTypes: [number]` + `truncate` and with `pathTypes: [string]` + `strict`.
- **Bounds:** inputs over 4096 bytes read `""`. `ParseFloat` also reads Go numeric-literal forms (`1_000`, `0x1p4`), which a JSON number never holds.
- **Fuzz:** `FuzzDSLToInt` checks that the output is `""` or canonical base-10, that a strict result equals the truncate result, and that a truncate result stays within 1 of the parsed float.

#### Generic-title blanking (no new primitive)

When the page title is unusable, legacy builds a listing titled "Open Positions", and `Wave2dJobsRunHTML` then blanks any generic result title. The route expresses both with existing pieces:
- The Markdown heading uses `ltH: { coalesceVars: [lt, ltDef] }`, where `ltDef` is the literal.
- `emit.titleTemplate: "{lt}"` with `allowEmptyTitle: true` leaves the result title empty.
- The generic check is the usual P2/P3 `when` pair: `matches` for the loading-style titles and `in` over the generic list.

#### Hub nesting cap

The hub manifest compiler allowed `fallback` / `variants` nesting only to depth 2, while the Go validator (`validateDSLV2SpecGo`) and executor allow depth 4. The hub now also allows 4 (`DSL_V2_MAX_NESTING_DEPTH`), and the shared test checks that value against the Go error message.

**Migrated with P31–P34:** `enterprise_ats_full_html`. Its four-level chain is:
1. JobPosting JSON-LD (the `usajobs` level-1 rules), else the Phenom `phApp.ddo` jobDetail. Both build the same posting, so they share one level. Every rendered field is a `coalesceVars` of two values: a JSON-LD value gated on a usable JSON-LD title, and a ddo value gated on its absence.
2. The `phApp.ddo` eagerLoadRefineSearch board, with `toInt` totals and offset pagination (`pageSize: 25`).
3. On a non-SPA page, the Avature JobDetail: title plus fields, or a `cssRichText` body of at least 50 bytes. Failing that, the Cornerstone / generic first usable heading over the first `<main>` (else `<article>`).
4. The Avature board anchors.

The legacy mode name stays compiled in. `Wave2dJobsRunHTML` keeps its structural preamble and dispatches to the route. Two engine limits shaped the YAML:
- The Go YAML parser's nesting cap: the SPA condition is split into helper vars.
- The pack scanner's 2048-byte literal budget per manifest, shared with the Eightfold API routes: single-placeholder alias vars are written as `coalesceVars: [x]` rather than `template: "{x}"`. At runtime the two behave the same.

Parity was checked two ways:
- **Golden fixtures:** byte-identical on all 19 (13 HTML).
- **Differential test:** 60,000 synthetic pages covering JSON-LD, ddo detail and board shapes, typed and string totals, dates, Avature fields, anchors, SPA shells, error titles, brands and non-ASCII text. A second run used 20,000 pages that always carry both JSON-LD and a ddo jobDetail. Each run had one mismatch, and both are the first remaining difference below.

Remaining differences (in each case the DSL is stricter, or the effect is negligible):
- **Interior Unicode spaces in error titles:** legacy collapses only ASCII whitespace before its error-title regexes, and RE2 `\s` is ASCII-only. So `Error – Engineer` is not an error title there. The DSL's DOM text reader collapses Unicode spaces first, so the route rejects such a page. The `usajobs` route behaves the same way.
- **Document size:** legacy parses at most 512 KiB of the document and cuts the raw body at 2 MiB; the route reads up to `MaxHTMLBytes`.
- **Large totals:** pagination caps totals at 2³¹−1. `toInt` reads `""` for a float outside the int64 range, where legacy's `int(f)` is implementation-defined; both then fall back to the jobs count.
- **`jsObjects` caps:** the depth and array caps reject objects legacy would decode (P26).
- **Case folding:** RE2 `(?i)` also folds `ſ` (U+017F) and `K` (U+212A) in the brand and generic checks.
- **Entities:** hrefs with double-encoded entities (`&amp;amp;`) can decode differently.
- **Conversion count:** level 3 may run up to 6 rich-text conversions where legacy runs 1–5. This affects cost only; the output is the same.

Follow-up (done in batch 13): the `usajobs` level-1 JSON-LD vars lacked scalar `pathTypes`, so the DSL read an array-valued `title` or `name` where legacy read `""`. This route added `pathTypes: [string, number, bool]` to its copy. Batch 13 adds the same `pathTypes` to the `usajobs` copy (title, name, organization name, location parts, remote flag, salary fields, employment-type elements, dates, URL and description), pinned by `TestUSAJobsJSONLDScalarPathTypes`. The goldens are unchanged because no fixture carries a non-scalar value there.

### Batch 13 survey: the Shopify / WooCommerce commerce cluster (not migrated)

Batch 13 targeted the five `commerceMode` twins (`shopify_catalog_page`, `woocommerce_catalog_page`, `shopify_product`, `shopify_product_js`, `woocommerce_product`) and the `shopify_html` / `woocommerce_html` HTML routes. None of them moved. No primitive was added, because a byte-identical migration would change production output.

**Blocker: two Go formatters serve the same manifest routes.**

- The Go node formats these twins with `formatCommerceTwinGo` (`internal/extract/declarative.go`). It renders a thin table (catalog: Product / Vendor / Type / Updated; WooCommerce list: Product / SKU) and emits no records.
- The hub formats the same routes with the `internal/catalog` formatters through WASM (`commerce_format_shopify_feed`, `commerce_format_wc_list`, `commerce_format_wc_product`, `commerce_enrich_shopify_json`). The hub's `formatCommerceTwinDoc` picks them whenever `resolve_twin` reports a `commerceMode`. Their output has SKUs, prices, pagination bullets and typed `CatalogRecord` records with variant objects.
- A `dsl: 2` route removes the `commerceMode`, so the hub would run the DSL spec instead. A spec that is byte-identical to the Go goldens (`TestDSLV2MigrationGolden` runs `formatCommerceTwinGo`) would drop the hub's records, SKUs and prices. Hub tests such as e2e-expansion `F02.1`–`F02.5` and `F03.*` pin that hub output. A spec that matches the hub instead is not byte-identical to the Go goldens, and it needs record values that are arrays of objects (the deferred P1 `type: objects`).

Someone has to choose the canonical output first: the `internal/catalog` formatters, or `formatCommerceTwinGo`. The same URL can give different Markdown today, depending on whether a worker node or the Worker formats it. After that choice, the Go side can drop the other formatter, and the migration can follow. The HTML routes also emit `variants` / `options` object arrays in their records (`enrichShopifyProductFromObjectDeclHTML`, `extractWooCommerceProductHTMLDeclHTML`), so they need P1 `type: objects` as well.

**The classifier tags for these entry points are stale.** Read against `formatCommerceTwinGo`, each tag maps to something narrower:

| Tag | What the Go code does | Expressible with |
| --- | --- | --- |
| `date-format` | `sanitizeCommerceDateGo` escapes the raw `published_at` / `updated_at` / `date_created` text (64 runes); no date is parsed or reformatted. | Inline Markdown escaping (below). |
| `lookup-switch` | The character `switch` in `escapeCommerceTextGo` / `formatCommerceSKUSpanGo`. | Inline Markdown escaping and a code-span writer (below). |
| `array-dedupe-merge` | `collectSafeCommerceImagesGo` dedupes images, but only the first safe image is rendered. | P4 `each` without `join` (first non-empty). |
| `string-split-join` | Comma-separated `tags` strings, at most 30 kept, joined with `", "`. | P33 `regexSplit` + P4 `each`, except that `regexSplit.limit` stops at 64 parts. |
| `currency-format` | `fmt.Sprintf("$%.2f", f)` for `f >= 0` (`.js` prices divided by 100). There are no currency codes and no grouping. | P2 `math` (`div`, `decimals: 2`) plus a `when` step; `formatCurrency` parses `"$1"` strings, which legacy rejects. |

What a byte-identical twin migration would still need beyond existing primitives:

- An inline Markdown escape step with `escapeCommerceTextGo` semantics. It strips invisible characters, optionally decodes entities, collapses only the ASCII and line-separator whitespace runes, and neutralizes links. It caps at N UTF-16 units, escapes `<` `[` `]` `` ` `` and position-dependent `#` / `>` / `-*+=`, and escapes bare `//` URLs. The closest existing step is P29 `plainField`, which strips tags and decodes entities unconditionally. The natural design is a table of `plainField` profiles (`schema`, `markdownInline`, `markdownInlineHTML`, `codeSpan`) behind the existing `SanitizePlainField` hook pattern.
- A CommonMark code-span writer for SKUs: a fence one longer than the longest backtick run, padded when the value starts or ends with a backtick or space. Today's column `code: true` rewrites backticks to `'` instead.
- An H1 that keeps pre-escaped text. The emitter always runs `escapeMarkdownBrackets` on the heading, which would turn an escaped `\[` into `\\[`. An opt-in `emit.headingEscape: inline` could expand the heading like bullet templates, so `markdownFormatted` vars stay verbatim.
- An empty-table placeholder line ("No products returned on this page.").
- Raw-index caps that count non-object elements (`i >= 120`, `i >= 60`), which section `limit` does not.

The Shopify catalog-page `fetchURL` check (section 5) turns out to be static per route. Route 4 (`/collections/<handle>` → `products.json?limit=50`) always rejects an empty `products` list, and route 1 never does. A `guard.rejectWhen` with `lenEq: 0` on route 4 expresses it, and a legacy-mode dispatcher can keep the check as a thin Go preamble.

### Batch 14: commerce twin parity fix, P1 `type: objects` (still not migrated)

**Canonical output chosen: the `internal/catalog` formatters.** They are what production serves (the Worker), and they carry the records, SKUs, prices and pagination that clients rely on.

- `formatCommerceTwinGo` is now only a dispatcher over the `RegisterExternalCommerceMode` registry. Its Go-only formatter (`escapeCommerceTextGo`, `formatCommerceSKUSpanGo`, `sanitizeCommerceDateGo`, `collectSafeCommerceImagesGo` and the rest) is deleted. `internal/catalog` registers the five Shopify/WooCommerce modes next to the wave modes it already registered.
- `DeclarativeTwinMatch.Format` checks `CommerceMode` before the text/JSON split, so text-kind commerce twins (`bigcommerce_sitemap`) reach their formatter on the Go node too.
- `DeclarativeFormattedDoc` gains `pagination`, so the catalog formatters' page state reaches the Go node.
- The hub's resolved-twin `formatTwin` always calls the WASM op `manifest_format_twin`. `formatCommerceTwinDoc`, `sanitizeMetaWasm` and the per-mode WASM composition in `hub/src/extractors/declarative.ts` are deleted. The Worker now runs the same Go function as the Go node, through the same metadata sanitizer, Markdown sanitizer and twin link filter.
- **The Go-node output changes on purpose** for every commerce twin (thin table → the catalog Markdown and typed `CatalogRecord` records). It now matches production.
- Proof:
  - `cmd/edgefetch-wasm/commerce_twin_parity_test.go` runs every `commerceMode` fixture of every adapter, curated edge cases, and a randomized generator (300 iterations × 6 modes) through the Go-node path (`ResolveDeclarativeTwin` + `Format`) and the Worker path (`manifest_format_twin` over the raw WASM RPC). The two must be byte-identical.
  - The same test replays the old Worker composition, and the new output must match those catalog formatters (records and pagination exactly, Markdown after the shared sanitizer).
  - `internal/catalog/commerce_twin_golden_test.go` pins the Shopify, WooCommerce and used-bikes-shopify fixtures, including the new synthetic `commerce-social/shopify` and `woocommerce` fixtures, as goldens.

**Routes migrated: none.** With the formatter split gone, the blocker moves to expressiveness. A byte-identical `dsl: 2` copy of the catalog formatters would also need:

- HTML-to-Markdown conversion of `body_html` / `description` inside an inline field, plus `SanitizeCommerceField` escaping;
- min/max price aggregation across variants, and the "N/M in stock" count;
- image-ID-to-variant maps, and the `.js` ajax merge (`EnrichShopifyProductFromJSON` with `IsAjaxJS`);
- the money heuristics (cents vs units by source).

P1 `type: objects` (above) closes the record half (`variants`, `options`, `images`). The Markdown half would still need new aggregation primitives. Per the fallback plan, batch 14 ships the parity fix and `type: objects`, so those primitives can be designed against one canonical formatter.

**Finding: merchant description HTML renders as live Markdown.** The catalog formatters convert `body_html` to Markdown, so a heading or a link inside a merchant description survives as a real heading or link in the `## Product Details` part. The structured fields (title, vendor, SKU, tags, options, dates) are escaped. Production has always worked this way. The deleted Go formatter escaped descriptions to inert text, so the Go node used to be stricter. `internal/catalog/commerce_twin_security_test.go` pins both behaviours: no raw `<`, no script content, no forbidden image URLs in Markdown or records, inert structured fields, and live description Markdown. Tightening it is a product decision for a later batch.

**Gap noted, not changed:** the Go hub's `PreFetchTwinDoc` path returns Markdown and metadata but not `records` / `pagination` for twins, so self-hosted-hub clients do not see the catalog records that the Go node and the Worker now emit.


### Batch 16: the date family (`formatDate.layouts`, `min`, `max`)

**Closest existing primitive: `formatDate` (`DateFormatSpec`). It was extended, not replaced.** `formatDate` already owned epoch auto-detect, `inputLayouts`, `output` and `onInvalid`, and ~254 routes already format dates through it or through Go helpers it can replace. A second "parseDate" op would have split one concept across two steps with two validators. What it lacked was (a) a way to say *which* families of input to accept, in order, without pasting Go reference layouts into YAML, and (b) a validity window.

- **Shape:**
  ```yaml
  - op: formatDate
    date:
      layouts: [epoch, rfc3339, mdy]   # ordered names from the layout table; first that parses wins
      output: isoDateTime              # unchanged output names
      min: "2000-01-01"                # inclusive UTC bound, YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ
      max: "2100-01-01"
      onInvalid: keep                  # unchanged; also applies to out-of-range dates
  ```
- **Layout table (`dsl.DateLayoutTable`, mirrored as `DSL_V2_DATE_LAYOUTS`):** `epoch` (seconds, auto-switching to milliseconds at ≥ 1e11), `epochSeconds`, `epochMillis`, `rfc3339`, `rfc1123` (with `Z`/zone name and one-digit day variants), `rfc822`, `isoDate`, `isoDateTimeLocal`, `mdy` (`M/D/YYYY`, zero-padded or not), `yyyymmdd` (string or number), `humanDate` (`Jan 2, 2006`, `January 2, 2006`), `dayMonthYear` (`2 Jan 2006`). Each row is either an epoch unit or a list of Go reference layouts. **Adding a layout is a data row** plus its name in the hub list; a hub test pins the two lists equal by parsing `date_layouts.go`.
- **Behaviour:**
  - With `layouts`, only the listed rows run, in order; the built-in fallback list and `inputLayouts` are not tried. Without `layouts`, parsing is unchanged.
  - Epoch rows accept JSON numbers and trimmed numeric strings (`strconv.ParseFloat`, NaN/Inf rejected) and reuse the existing `epochFloatToUTC` (positive values only, capped at 9999-12-31).
  - Layout rows accept strings and numbers (so `20240301` as a JSON number reads as `yyyymmdd`), trimmed, at most 256 bytes.
  - `min`/`max` compare whole UTC seconds, inclusive, and also apply to the built-in parser and to `output: isoDateKeepTime`. Out of range means invalid: empty, or the raw value under `onInvalid: keep`.
- **Validation (Go `dsl.ValidateDateFormatSpec` from `validateDSLV2VarBodyGo`; hub `validateDateFormatV2`; shared cases in `internal/extract/dsl/testdata/date_layouts_validation_cases.json`, 27 cases run by `TestDSLV2DateLayoutsValidation` and `hub/test/adapter-dsl-date-layouts.test.ts`):**
  - at most 8 layouts, each a known name, no repeats;
  - `layouts` cannot be combined with `inputLayouts` or `epochUnit` (one way to say it);
  - bounds must be exactly `YYYY-MM-DD` or `YYYY-MM-DDTHH:MM:SSZ` and a real calendar time (no offsets, fractions, lowercase `z`, Feb 29 in non-leap years, hour 24, second 60); `min` must not be after `max`;
  - the JSON Schema `date` object is `additionalProperties: false`, with an enum `layouts` array (`maxItems`, `uniqueItems`) and a bound pattern.
- **Bounds:** at most 8 rows × at most 4 Go layouts each = 32 `time.Parse` calls per value, over at most 256 bytes. No regex, no loops over output. `FuzzDSLDateLayouts` asserts no panic, determinism, a 2 s per-call ceiling, that the validator never accepts > 8 / unknown / repeated names or `min > max`, that values over 256 bytes never parse through a layout, and that every `isoDateTime` result re-parses as RFC 3339 inside `[min, max]` (12.8M execs locally, clean). `TestFormatDateLayoutsTable` covers every row, order sensitivity, bound edges and `onInvalid: keep`.

#### Extension points

- **New input format:** add a `DateLayoutTable` row (name + Go layouts, or name + epoch unit) and the same name in `DSL_V2_DATE_LAYOUTS`. No engine code. Keep each row's Go layout list ≤ 4 so the 32-parse bound holds, or raise the bound here.
- **New output format:** unchanged path: a new `output` name in `FormatDateValue` and the hub enum.
- **Relative bounds** ("not after today") are deliberately absent: output must not depend on the wall clock, or goldens and the twin parity tests stop being deterministic. If one is ever needed, it must take the clock from the request context, not `time.Now`.
- **Time zones** stay UTC-only. A `zone` option would be a new key validated against a fixed IANA allowlist, never a free string passed to `time.LoadLocation` (the Worker's WASM build has no tzdata).

**Migrated (batch 16): `aur_json`.** Both `developer/os-package-pack` AUR routes (`aur.archlinux.org/rpc/v5/info` and `/packages/{pkg}`) are pure-data `dsl: 2`. Legacy goldens came from batch 15 (`91926a1d`); `TestDSLV2MigrationGolden` is byte-identical on both fixtures (single- and multi-result). The legacy mode name stays compiled in and dispatches to the route; `wave2dDevFormatAURJSON` and `wave2dDevUnixToISO` are deleted. Distinct Go entry points: 470 → 469; pure-data share 44.51% of 1,121 routes (ratchet 44.3 → 44.5).

- `LastModified` → `formatDate {layouts: [epoch], output: isoDateTime, min: 2000-01-01, max: 2100-01-01}`, which is exactly the legacy seconds/milliseconds detection and window.
- Package URLs → `urlEncode mode: path`.
- Single vs multi layout without a new primitive: a top-level `each` over `results` (`limit: 25`, `join`) counts kept rows; `whenVar` / `unlessVar` on two sections pick the table or the single block, and `template` vars gated by `whenVars` carry the single-result bullets.

Throwaway differential (not committed), 20,000 synthetic payloads per entry point (`aur-rpc`, `aur-pkg`). On the full generator: 4,640 mismatches, all in deliberate classes. With dangerous schemes and 2^63-size vote counts removed from the generator: 27 per entry point, all class (c):

- **(a) Dangerous-scheme values** (3,292): stricter `javascript:` dropping by the Stage 3 invariants (batch 15 class).
- **(b) Vote counts ≥ 2^63** (1,344): the record field is omitted. Legacy converted the float with `int(...)`, which is implementation-defined in Go and printed `-9223372036854775808`.
- **(c) A table cell containing `](` followed by a later `&` in the same row** (≈0.1%, 4–27 per run): the Stage 3 link neutralizer rewrites the rest of the row to `](#)`. Legacy left the text raw. Cell-level escaping to avoid it raised mismatches elsewhere, so it is accepted as a safety-direction difference.

### Batch 17: remaining batch-15 JSON targets

Batch 17 works through the JSON twins batch 15 left on Go, one route family per commit. The GTIN-identity routes that call `NormalizeStrictGTIN` (`wikidata_gtin_sparql_json`, `upcitemdb_json`, `barcodelookup_json`) are out of scope: GTIN validators stay shape-only, so they are not rewritten onto `checkDigit`.

**Migrated: `orcid_json`.** Both `research-health/orcid` twin routes (`pub.orcid.org/v3.0/{id}/record|person` and `orcid.org/{id}`) run one pure-data `dsl: 2` spec, duplicated per route. No primitive was added or extended. Legacy goldens were committed first (four synthetic fixtures: rich record, given/family name with more than 10 employments and 15 works, a root-level `/person` payload, an identifier-only record); `TestDSLV2MigrationGolden` is byte-identical on all four. The legacy mode name stays compiled in and dispatches to the route; `wave3ScholarlyFormatORCIDJSON` is deleted. Distinct Go entry points: 469 → 468; pure-data share 44.69% of 1,121 routes (ratchet 44.5 → 44.6).

How the legacy logic maps onto existing primitives:

- **ORCID normalization** (`https://orcid.org/` prefix, slashes, upper case, `0000-dddd-dddd-dddX` shape) is a `regex` replace chain plus a `when … matches … else ""` step. The host prefix is written with explicit case classes (`[iI\x{130}]`) so it folds exactly like Go `strings.ToLower`.
- **"`person` if it is an object, else the root if it has a `name`"** is two selector vars (`P3` `fieldTypes: [object]` with `not`), and every name/biography var reads both paths and picks with `when var … then … else`.
- **Employment rows** are a collection that unnests `affiliation-group[].summaries[]` and keeps the parent `summaries` value, so a group whose `summaries` is not an array is dropped as legacy did.
- **Counts** (`Employments`, `Works Listed`) come from capped `each` vars (`limit: 10` / `15`) split and counted, so they agree with the table rows.
- **Description** is the biography cut at 260 UTF-16 units (`sliceMax`) with `...` appended only when it was cut.
- **Researcher URLs** are `[*]` fan-out vars so `linksVars` splits them; numbers and booleans are stringified (`raw_scalar`) because legacy did.

Throwaway differential (not committed): 20,000 synthetic payloads across the three entry points (record, `orcid.org`, `/person`), with dangerous schemes, entities, brackets, pipes, astral and confusable characters, non-object `person` / `summaries`, scalar URL values and over-long fields. 614 mismatches (3.1%), all in these classes:

- **(a) Dangerous-scheme values** (≈260): a `javascript:` name or biography is dropped by the Stage 3 invariants (the whole document when it is the title). Batch 15 class.
- **(b) Entity in the H1** (350): legacy wrote `# ` + the plain-field name, which keeps `>` escaped as `&gt;`; the DSL heading is the sanitized title, which decodes it. Both render as `>`. This is the "escaped `>`" class noted earlier for table cells, applied to the heading.
- **(c) Employment cap granularity** (not hit by the generator; pinned by a hand case): legacy checks its 10-row cap per affiliation group, so a group with several summaries crossing the cap can emit up to 9 + group-size rows. The DSL emits exactly 10. Real ORCID groups almost always hold one summary.
- Residual link canonicalization (`SanitizeSchemaHTTPSURL` lower-cases hosts and percent-encodes) and UTF-16 vs rune truncation of astral characters in cells are the batch 15 classes; the generator did not produce a case.

**Migrated: `spotify_api_json`.** The `commerce-social/spotify-web-api` `api.spotify.com/v1/` twin route is pure-data `dsl: 2` (the `/oembed` route already was). No primitive was added or extended. Goldens come from three synthetic fixtures (track with deduped and capped artists, show with a long Markdown-looking description, episode with a `"3,725,500"` string duration and a `javascript:` URL); `TestDSLV2MigrationGolden` is byte-identical. The legacy mode name dispatches to the route by host; `wave3MediaFormatSpotifyAPIJSON` is deleted. Distinct Go entry points: 468 → 467; pure-data share 44.78% (ratchet 44.6 → 44.7).

- **Error guard:** `guard.rejectWhen` mirrors `wave3MediaJSONErrOpts`: the shared error keys (numbers count when non-zero), status codes ≥ 400, `success` false or numerically 0, `status` false or `"false"` (EqualFold, so `ſ` folds to `s`), TMDB `status_code` 6 / 7 / 34 after `int()` truncation (`[6, 8)` or `[34, 35)`), and `rest_` codes. The "short envelope whose message says *not found*" check reads `message` / `status_message` / `detail` / `description` through `plainField` (240), as legacy did. Guards cannot read vars, so two `when` vars hold the result (`lenLte 5` on the root plus 14 `contains` leaves each) and `requireVars` rejects when either is blank.
- **Artists** are a P4 `each` over string elements or objects' `name` (`dedupe`, `limit: 8`). The joined value feeds a `recordTypes` `array` (`sep: "\n"`) and, re-joined with `", "`, the bullet and the author fallback.
- **Duration** reproduces `fmt.Sprintf("%d:%02d", sec/60, sec%60)` of `int(ms / 1000)` with existing steps: legacy's number parsing (`$` and `,` stripped) is two `regex` replaces; `math div`, a regex truncation to whole seconds, and `math div` / `mul` / `sub` give minutes and the remainder; a regex zero-pads it. No `formatDuration` change was needed: its `clock` style rounds and splits hours, which legacy does not.

Throwaway differential: 20,000 synthetic payloads (all three paths, scalar / array / object field shapes, string and float durations, guard keys with numbers, `"false"`, `falſe`, entity-encoded messages). 862 mismatches (4.3%) on the full generator, all in these classes:

- **(a) Dangerous-scheme values**: as above (title, author, publisher, artists, description).
- **(b) Entity in the H1**: as above.
- **(c) URLs with interior spaces** (196 when the generator includes them): legacy percent-encodes `https://open.spotify.com/a b` to `a%20b`; `resolveUrl` drops the URL. Stricter direction; the Spotify API never returns such URLs. Upper-case hosts likewise stay upper-case in the DSL where legacy lower-cased them (no generator case after the fixture was made lower-case).
- **(d) Durations of 10^15 seconds or more** (45 with the dangerous inputs removed, the only class left): the DSL omits the bullet where legacy's `int()` overflowed into a negative `M:SS`. This is the int-overflow omission class.

**Migrated: `open_icecat_json`.** The `commerce-social/open-icecat` `live.icecat.biz/api` twin route is pure-data `dsl: 2`. No primitive was added or extended. Goldens: the recorded `default.json` plus three synthetic fixtures (a rich product with a GTIN array, more than 25 candidate spec rows and `` ` `` / `|` in the MPN; an `icecat_id` request whose GTIN comes from the `gtin` query param; a titled product whose short description doubles as the summary). `TestDSLV2MigrationGolden` is byte-identical on all four. The legacy mode name dispatches to the route with the route params; `wave3GTINFormatOpenIcecatJSON` is deleted. Distinct Go entry points: 467 → 466; pure-data share 44.87% (ratchet 44.7 → 44.8).

- **GTINs stay shape-only.** Legacy called `NormalizeStrictGTIN`, which checks length (8 or 12–14 digits) and nothing else, after allowing spaces and hyphens in a trimmed value of at most 32 bytes. The spec does the same with `regex` and `when … matches` steps, per value, over the field (scalar or array), the route's `gtin` param and the `GTIN` / `gtin` query param; a `regexSplit` + `each` with `dedupe` keeps the first spelling. No `checkDigit` step is used, matching the standing rule that GTIN validators are shape checks.
- **`StatusCode`** is parsed like legacy (`,` removed, trimmed, one leading `$` dropped; NaN / Inf count as non-zero) in a var, and `requireVars` rejects any non-zero value. `msg` must be blank or `OK` (EqualFold, so `K` U+212A folds); numbers and booleans always reject. The shared error keys and the short-envelope message check (≤ 4 keys, with the extra `access denied` substring) come from the common guard.
- **Specifications** unnest `FeaturesGroups[].Features[]` with the group name as a parent field (`-` when blank) and keep the first 25 rows that have both a name and a value. Inline-code bullets (`Icecat ID`, `Part Code (MPN)`) replace `` ` `` with `'` and `|` with `&#124;`, as `sanitizeDeclInlineCodeVal` did.

Throwaway differential: 20,000 synthetic payloads across four request shapes (GTIN, `icecat_id` with and without `gtin`, 8-digit GTIN), with scalar / array / object fields, GTIN lists mixing valid, short, long, full-width and hyphenated codes, `StatusCode` strings (`$1`, `1,000`, `NaN`, ` 0 `), `msg` variants and error keys. 1,051 mismatches (5.3%), all in classes (a) dangerous-scheme values and (b) entity in the H1. With those two inputs removed from the generator: **0 mismatches**. Remaining known edges, not produced by the generator: legacy matched the GTIN query key case-insensitively (any spelling) and took the first value even when blank, from Go's randomized map order; the DSL reads `GTIN` then `gtin`, first non-blank value.

**No primitive touched.** All three routes use existing primitives unchanged, so batch 17 adds no "Extension points" subsection. One pattern recurs: guards cannot read vars, so a check that needs a transformed value (Spotify's plain-field messages, Icecat's `StatusCode` parsing) lives in a `when` var that yields `"1"` or `""`, plus `requireVars`. Write it as `when: { not: true, … }, then: "1", else: ""`. A `then: ""` is read as "no replacement" and keeps the current value.

**Not migrated in batch 17 (left for the next batch):**

- `typeform_json` (`commerce-social/public-forms`, 3 routes, universalEngine). `wave2dSportsFormatTypeformJSON` is also called by the `typeform_html` extractor on the page's `rendererData.form`, so the Go formatter cannot be deleted until that HTML path dispatches to the DSL route as well. The output switches between a per-field table with typed records (`required` bool, `choices` array, `id` omitted when blank) and a single form record whose `id` is kept even when blank; that needs either two gated variants or a records-when-no-rows emit option. Total, returned, truncated and next-cursor follow the kept-field count. It also needs gating variants that reproduce the mode prefilter, so the universal engine cannot claim other JSON.
- `laserfiche_doc_json` and `opendatasoft_records_json` (round-2 universalEngine twins). Not started. Opendatasoft's ordered object keys should become an option on `objectEntries` (P24) or P1 `objects`, not a new primitive, as planned.

### Batch 18: the universalEngine twins batch 17 left on Go

Batch 18 takes the three universalEngine JSON twins batch 17 deferred, one commit per route. The GTIN-identity routes (`wikidata_gtin_sparql_json`, `upcitemdb_json`, `barcodelookup_json`) stay out of scope, for the same reason as batch 17.

**Migrated: `laserfiche_doc_json`.** The `public-records/laserfiche-weblink` DocView twin route (`DocumentService.aspx/GetBasicDocumentInfo`) is pure-data `dsl: 2`. No primitive was added or extended. Goldens were committed first, from three synthetic fixtures:

- a rich document: 38 metadata fields mixing scalar, array and object `values`, plus null-shell, no-metadata and no-data negatives;
- a minimal entry with a blank id and empty metadata;
- string-typed ids with a fractional `pageCount` and a non-zero `parentId`.

`TestDSLV2MigrationGolden` is byte-identical on all three. The legacy mode name dispatches to the route with the route params; `round2FormatLaserficheDoc` is deleted. The folder-listing route (`laserfiche_folder_json`) stays on Go. Distinct Go entry points: 466 → 465. Pure-data share is 44.96% (ratchet 44.8 → 44.9).

How the legacy logic maps onto existing primitives:

- **Mode prefilter and gate.** Legacy accepted at most 4 MiB, trimmed a BOM, required a `{` / `[` root and an object `data` with a non-blank `name` and an object `metadata`.
  - The JSON source has the same 4 MiB bound and BOM handling.
  - The guard does the rest: `requireVars: [name]` plus `requireWhen` on `data.metadata` with `fieldTypes: [object]`. An array root, a scalar root and WebLink's all-null shell all fail it.
  - One output shape needs no `variants`.
  - Stricter direction: payloads nested more than 32 levels (`dsl.MaxJSONDepth`) now reject, where legacy decoded them.
- **Links.** Legacy built `DocView.aspx` / `Browse.aspx` links only when the virtual directory was known, and path-escaped it.
  - A `vdirP` var (`urlEncode mode: path`) is in both links' `whenVars`. So the kept mode name, called without route params, renders no links, as before.
  - `parentId` `0` is blanked with a `when … equals "0"` step.
- **Metadata fields.** Each field renders as `name: value`, at most 30 of them.
  - Legacy's `round2Text` picked the value from `values` (a scalar, the first array element, or an object's `name` / `@value` / `value` / `data` / `text`), else from `value`. The spec reproduces this as an `each` over `fInfo` with bracket-index `eachVars` (`"values[0]"`, `"values[0].@value"`, …) and a `coalesceVars` in that order. That stays within the 16-var `eachVars` cap.
  - The joined lines are re-split with `regexSplit` so each item gets legacy's bullet escaping.
- **Bracket escaping.** Bullet text and metadata items escape `[` / `]` unless an odd backslash run already escaped them, then turn `](` into `]\(` (legacy `escapeUnescapedMarkdownBracketsGo`). A marker-free regex does this:
  - `(^|[^\\])((?:\\\\)*)([\[\]])` → `${1}${2}\${3}`, applied twice so adjacent brackets are both reached.
  - The hub compiler rejects control runes in `to`, so the NUL-marker form is not an option.
  - Values that need it are `markdownFormatted` vars, so the emitter does not escape them again.
- **`pageCount`** is `toInt mode: truncate`. A string `"3.9"` gives 3, as legacy's float truncation did.

Throwaway differential: 21,000 synthetic payloads over three WebLink hosts and virtual directories. The generator covers:

- scalar, array and nested `values`;
- missing, null, empty and array `metadata`;
- string, number and boolean ids;
- `parentId` spellings (`0`, `"0"`, `0.0`, `"00"`);
- root arrays and BOM / whitespace prefixes.

With the dangerous-scheme, entity and link inputs removed from the generator: 831 mismatches, in three classes.

- **(a) `pageCount` ≥ 2^63:** the int-overflow class. The DSL prints 0; legacy's `int(float)` printed `-9223372036854775808`.
- **(b) A document name that already contains backslash-escaped brackets** (new class, safety direction): the emitter always escapes the H1 heading, so `\[x\]` gains a second escape. A heading option would be the place to change it if a real portal ever needs it. WebLink names are folder and file names, so none has turned up.
- **(c) `values` nested two or more levels deep** (new class): arrays of arrays, objects inside objects, an object whose value is an array. Legacy's recursive `round2Text` walked these; the spec reads one level. Real WebLink responses send `values` as a flat string array.

With the full generator: 4,108 mismatches. Every extra one falls in an accepted class:

- dangerous-scheme rejects, and the `fields` record dropped for `javascript:`;
- kept `&gt;` (476 bullet lines: Created, Template, Modified, Folder Path);
- the `](` / `]:` link neutralizer.

**Migrated: `opendatasoft_records_json`.** The `public-records/opendatasoft` records route (Explore API v2.1 `/records`) is pure-data `dsl: 2`. Goldens came first, from four synthetic fixtures:

- `records-ordered.json`: rows whose keys are deliberately out of alphabetical order, with `_`-prefixed, `geo_` and `geometry` keys;
- `records-many.json`: more than 50 rows and more than 8 columns, so the row cap, the record cap of 25 and the column cap all bite;
- `records-empty.json`: `results: []`;
- `records-geo-only.json`: a first row with only excluded keys.

`TestDSLV2MigrationGolden` is byte-identical on all four. The legacy mode name dispatches to the route with the route params; `round2FormatODSRecords` is deleted (`round2RowsDoc` stays, for DKAN). Distinct Go entry points: 465 → 464. Pure-data share is 505 / 1,121 = 45.05% (ratchet 44.9 → 45.0).

The spec:

- **Gate:**
  - The guard requires an array `results`.
  - It rejects an `errors` or `error_code` key of any type.
  - It also rejects an object with a non-empty string `message` and at most 3 keys, which is legacy's error-envelope test.
- **Header:** title `{datasetId} — Opendatasoft records`, falling back to `Opendatasoft records`; `Portal` and `Rows: {total} total (showing {shown})` bullets.
  - `total` is `max(total_count, len(results))`, with `toInt mode: truncate`.
  - `shown` is `min(len(results), 50)`.
- **Two variants:**
  - Non-empty `results`: an `autoColumns` table (`firstRowKeys`, `order: document`, excluding `_*`, `geo_*` and `geometry`, with a sorted `firstRowKeys` fallback, 8 columns, 200-char cells) and `records: { keys: columns, maxChars: 200, keepEmpty: true }` under `recordLimit: 25`.
  - Empty `results`: the "No rows matched this query." line, with `pagination.omitTruncated`.

The route needed three extensions to existing primitives. No new primitive was added.

#### P7 extension: `autoColumns.order: document` (batch 18)

Legacy Opendatasoft took its columns from the first row's keys **in source order**. P7 always sorted them, because JSON objects decode to Go maps. That is the one thing the route could not express.

- **Shape:** `order: document` on the `autoColumns` spec or on its `fallback` key source. It is valid only with `from: firstRowKeys`. Any other value, or `order` with another `from`, is a validation error.
- **Behavior:**
  - The emitter traces the first rendered row back to its source array element. It uses map identity, so a row that `filter` or `sort` moved still traces.
  - It then reads that element's keys in source order from the raw body. The reader is the same bounded token walk `kvTable` uses for key order: at most 500 keys, a duplicate key keeps its first position.
  - `exclude` and `pinFirst` then apply as before.
  - When the trace fails (no raw body, a decode mismatch), the keys fall back to sorted order, so output never depends on map iteration.
- **Paths:** `order: document` requires a plain `arrayPath` or `singleObjectPath`. A `[*]` fan-out or `[n]` index is rejected at validation, because its element index does not name one source object.
- **Bounds:**
  - 500 raw keys per traced object; at most `MaxAutoColumnsRowKeys` (512) keys returned, deduplicated;
  - the row trace scans at most `MaxCollectionItems` elements;
  - `maxCols` ≤ 32 is unchanged.
  - The fuzz invariant (`FuzzDSLAutoColumns`): document keys are always a duplicate-free subset of the row's own keys, within the cap.

**Why P7 and not P24 or P1.** Batch 17 planned this as an option on `objectEntries` (P24) or P1 `type: objects`. Both build the *rows*. Here the rows are already right and only the *column order* is wrong, and column choice belongs to `autoColumns`. Putting it on P24 would have meant re-expressing the table as key/value entries and losing `exclude`, `pinFirst`, the caps and `records`. The raw key-order reader is not new either: it is the `orderedKeysFor` walk `kvTable` already uses.

#### P7 extension: `autoColumns.records.keepEmpty` (batch 18)

`records` skipped a row whose column values were all empty. Legacy Opendatasoft emitted `{}` for it, keeping records aligned one-to-one with table rows; 58% of differential payloads had at least one such row.

- **Shape:** `records.keepEmpty: true` (boolean). It works with `keys: columns` and `keys: row`.
- **Behavior:** a rendered row with no non-empty value emits `{}`, and it counts toward `recordLimit`.
- **Bounds:** none new. A kept record is empty, and the record count is still bounded by the section `limit` and `recordLimit`.

#### P11 extension: `recordLimit` on `autoColumns` sections (batch 18)

`recordLimit` caps records below the rendered row count. It used to need `columns` with `recordFields` / `recordTypes`. Legacy Opendatasoft rendered 50 rows but emitted 25 records.

- **Shape:** `recordLimit` is also valid on a section whose `autoColumns` has `records`.
  - Validation message, shared by Go and the hub: `recordLimit requires columns with recordFields or recordTypes, or autoColumns with records`.
- **Behavior:** only the first `recordLimit` rendered rows emit records. Every row up to `limit` still renders.
- **Bounds:** same as before (`recordLimit` ≤ `limit`).

#### Extension points

- **`order`** is an enum with one value, so later orders slot in without a new key. `order: document` on `unionKeysFirstN` (first-seen order across rows) is the obvious next one. It is rejected today because no route needs it.
- The row trace is generic over any `arrayPath` / `singleObjectPath`. Fan-out paths could be traced later by carrying the source path through `[*]`.
- **`keepEmpty`** sits on `records`, so a future per-row record option belongs beside it.
- **P11 `recordLimit`** now keys off "the section emits records". Any new record-emitting table mode only has to join that check.

**Agreement and tests.** All three changes run through the shared validation tables, which Go and the hub compiler both load, down to the message:

- `auto_columns_validation_cases.json`: 9 new cases, 44 in total;
- `line_readers_validation_cases.json`: 2 new cases and 2 updated messages, 52 in total.

The hub mirror is in `validateSectionAutoColumnsV2`, `validateAutoColumnsKeySourceV2` and `validateSectionRecordLimitV2`, plus the schema `order` enum and `keepEmpty`. Go unit tests are in `auto_columns_order_test.go`. `FuzzDSLAutoColumns` gained 6 seeds and the document-keys invariant (9.5M executions, clean).

**Differential.** 21,000 synthetic payloads covering:

- shuffled and duplicate keys;
- `_` / `geo_` / `geometry` keys;
- non-object and empty-object rows;
- empty, null, nested and long values;
- error envelopes, `total_count` spellings, and BOM / whitespace prefixes.

The full generator produced 12,093 mismatches. With duplicate keys removed: 9,969. With every class below removed: 54, all `errors: null`.

New classes:

- **Duplicate keys in the first row:**
  - Legacy repeated the column; the DSL keeps the first position with the decoded (last) value.
  - This can also change which keys fill the 8-column cap.
- **First element not an object, or `{}`:** legacy rendered a zero-column `|  |` table. The DSL takes keys from the first object row, or, when no row has a key, omits the table. This is the same direction as P7's Treasury / CMS note above.
- **Cells over 180 characters:** the DSL table cap gives 179 characters plus `…` (legacy cut at 200). Records still keep 200.
- **Values with already-backslash-escaped brackets** gain a second escape. This is the same as laserfiche class (b).
- **`errors: null` / `error_code: null`:** legacy rejected on key presence; the DSL accepts, since a null error field is not an error.

Accepted classes: entities (including `&gt;` vs `>` in records), `javascript:` drops, the `](` / `]:` neutralizer.

**Migrated: `typeform_json` (and the `typeform_html` `rendererData` path).** All three `commerce-social/public-forms` twin routes run one pure-data `dsl: 2` spec, duplicated per route because the compiler forbids YAML anchors:

- `{org}.typeform.com/to/{id}`;
- `www.typeform.com/to/{id}`;
- `api.typeform.com/forms/{id}`.

No primitive was added or extended. Goldens came first, from synthetic fixtures. Twin fixtures:

- the recorded `default.json`;
- more than 25 kept fields mixing non-object, titleless, numeric-id, HTML and bracketed values;
- only titleless fields, which gives the single-record shape;
- no `fields` key, with 16 Go-only formatter rejects (generic titles, error envelopes, a root array).

HTML fixtures: `rendererData` with fields, `rendererData` without usable fields, and the meta fallback.

`TestDSLV2MigrationGolden` is byte-identical on all of them, including the HTML pages.

- The `typeform_html` extractor now re-marshals the page's `rendererData.form` and calls the route's spec. Its meta-tag fallback and the negative-shell checks stay Go. This is the Paycom `configsFromHost` precedent.
- The legacy `typeform_json` mode name dispatches to the spec.
- `wave2dSportsFormatTypeformJSON` is deleted.
- Distinct Go entry points: 464 → 463. Pure-data share is 508 / 1,121 = 45.32% (ratchet 45.0 → 45.3).

How the legacy logic maps onto existing primitives:

- **Table or form record, with no variants.**
  - Legacy rendered a per-field table with typed records. When no field survived its filter (an object with a non-blank plain-field title), it emitted one form record instead, whose `id` is kept even when blank.
  - Variant predicates only see the payload, so they cannot tell a titleless field from a usable one after `plainField`.
  - The emitter already has the needed rule: doc-level `emit.recordFields` are emitted only when no section produced a record (P6-era behavior). So the Fields section carries the per-field `recordFields` / `recordTypes` (`required: bool`, `id` omitted when blank, `choices: array`), and `emit.recordFields` with `keepEmptyRecordFields` carries the form record.
  - Batch 17 suggested a "records when no rows" option; it was not needed.
- **Totals.**
  - Legacy's total was every `fields` element when the table rendered, titleless and non-object ones included, so a form with one unusable field reports `truncated` with a next cursor. Otherwise the total was 1.
  - A `hasRows` var reproduces this: an `each` with `limit: 1` over the plain titles. `total` is `lenOf fields`, or 1 when `hasRows` is blank, and feeds `pagination.totalVar` with `cursorMode: offset`.
  - The section uses `limitAfterRequire` (P20), so the 25-row cap counts kept fields, as legacy's loop did.
- **Gate.**
  - The guard mirrors `waveCommonIsJSONError` with the wave2d options, in the Spotify layout:
    - error keys by type (strings non-blank; arrays and objects non-empty; numbers only for `errorCode` / `error-code`);
    - seven status keys ≥ 400;
    - `success: false`;
    - `messageNumber` of any type;
    - `rest_` codes.
  - The generic-title check is a `when` var plus `requireVars`, the batch 17 pattern: the `waveCommonRxGenericTitle` regex with `ignoreCase`, or an `in` over the wave2d generic list.
  - The legacy `code`-without-title reject needs no rule: a missing title already fails `requireVars`.
  - **Mode prefilter.** The JSON source has the same size bound, BOM trim and `{` / `[` root check, and the guard is the gate. So the universal engine cannot claim other JSON, and the batch 17 note's gating variants are not needed.
  - WAF / challenge markers do not apply to a JSON twin. The HTML path keeps its Go negative-shell check.
- **Escaping.**
  - Legacy wrote bullet values and table cells as raw plain fields, unescaped. Those vars are `markdownFormatted`, so the emitter does not add bracket escapes; the H1 is still escaped, as in legacy.
  - Scalars use the default format, not `raw_scalar`: `ScalarToString` normalizes `1e2` → `100` and `0.0` → `0` exactly like legacy `jsonScalarToString`.

Throwaway differential:

- **Twin route:** 21,000 synthetic payloads over the three route shapes. The generator covers:
  - scalar, array and object values in every field;
  - generic and near-generic titles;
  - error keys with null, empty, zero and 4xx values;
  - `required` as bool, string and number;
  - non-array `choices`, more than 25 fields, and BOM / whitespace / array-root prefixes.
- **HTML:** 6,000 pages embedding the same forms as `rendererData`, checked against legacy's HTML finalize.

With dangerous-scheme, entity and link inputs and null error keys removed: **0 mismatches** on both.

The full generator gave 2,297 twin and 346 HTML mismatches, in these classes:

- **Dangerous schemes:**
  - a `javascript:` title rejects the document (176 twin);
  - on the HTML path, the page then falls back to the meta-tag extractor (45);
  - `javascript:` record values are dropped (640 twin, 296 HTML).
- **Kept `&gt;` in table cells** where legacy decoded it (the batch 15 entity class).
- **The `](` neutralizer:** on the HTML path, the second sanitizer pass can now swallow the rest of a table row that starts with `](`.
- **`messageNumber: null`** (new class, 9): legacy rejected on key presence. The DSL reads a JSON `null` as absent, so it accepts. Real Typeform envelopes never send a null `messageNumber`.

### Batch 19: multi-route jsonMode entry points (`formatDate` `output: isoPassThrough`)

Batch 19 targets routes, not primitives: the jsonMode entry points with the most twin routes go first. Two blockers recur across them, `multi-shape-dispatch` and `date-format`.

- **Multi-shape dispatch needs no new primitive.** `variants` (first match wins) with a `when.condition` built from P3 `fieldTypes`, plus P10 `defaults` for the shared vars and emit, already express a Go shape cascade. Each variant names its own one-row collections (`arrayPaths` + `asArray`) for the shape's fields and metadata objects, so the shared vars read fixed paths (`F.0.title`). P27 `fallbackUnlessVars` and P28 `eachVars` were checked and are not needed for a cascade.
- **The date blocker is one Go helper, `normalizeISODateWave2a`**, used 45 times across `wave2c_law` and the CMS formatters. It does not reformat ISO values; it validates them and keeps them byte for byte. Only non-ISO inputs are parsed (RFC 3339 / 1123 / 822) and rendered as UTC RFC 3339.

**Closest existing primitive: `formatDate` with `output: isoDateKeepTime` and `layouts`. It was extended with one output name, not replaced.** Neither existing form fits:

- `isoDateKeepTime` re-renders the value. `2024-01-15T10:20:30+0530` and `2024-01-15 10:20` would come back normalized, not as the input bytes.
- `layouts` picks input families but always formats the result through `output`. It has no rule that says "ISO in, same bytes out; anything else, RFC 3339 out", and no way to reject an ISO-prefixed value that fails every ISO layout instead of falling through to the RFC rows.

A separate op would split one concept across two validators. So `isoPassThrough` is an `output` value inside the existing `DateFormatSpec`:

- **Shape:** `- { op: formatDate, date: { output: isoPassThrough } }`, usually after `plainField 64`, which is exactly `normalizeISODateWave2a`.
- **Behaviour (`dsl/date_passthrough.go`):**
  - A value with an ISO calendar-date prefix is kept byte for byte when the date is a real calendar day and the whole value parses with one of eight ISO layouts (RFC 3339 / Nano, numeric zones with or without a colon, `T` or space times with or without seconds). Otherwise it is invalid; it never falls back to the RFC layouts.
  - Any other value is parsed as RFC 3339 / 1123 / 1123Z / 822 / 822Z and rendered as UTC RFC 3339.
  - `onInvalid: keep` keeps the trimmed raw value.
- **Validation (Go `validateISOPassThrough` from `ValidateDateFormatSpec`; hub `validateDateFormatV2`; 7 new shared cases in `date_layouts_validation_cases.json`, 34 in all):** `isoPassThrough` cannot be combined with `layouts`, `inputLayouts`, `epochUnit`, `min` or `max`. Each would be silently ignored, so each is an error.
- **Bounds:** at most `MaxDateInputBytes` of input, one anchored RE2 match, at most 8 + 6 `time.Parse` calls. `FuzzFormatDateISOPassThroughParity` compares `plainField 64` + `isoPassThrough` against the legacy helper on any input up to 512 bytes, and asserts valid UTF-8, at most 64 bytes, and no line breaks (3.2M execs locally, clean). `TestFormatDateISOPassThroughMatchesWave2a` pins every branch.

#### Extension points

- **Another pass-through ISO shape** (for example week dates) is a row in `isoPassThroughLayouts` plus the prefix regex. Keep the regex anchored and the list ≤ 8 so the parse bound holds.
- **Another non-ISO input** is a row in `isoPassThroughRFCLayouts`. If a route needs a different fallback set, it should use `layouts` with an explicit `output` instead of growing this list.
- **Bounds (`min` / `max`)** are rejected today because the legacy helper had none. If a route needs them, they would apply to the parsed instant and leave the kept bytes unchanged, under the batch 16 rules.

**Migrated (batch 19): `headless_cms_doc`, 6 routes.** All six `developer/headless-cms-delivery` twin routes (Contentful, Storyblok, Builder.io, Sanity, Prismic, Strapi) carry the same pure-data `dsl: 2` spec, repeated per route because YAML anchors are not allowed. Goldens were captured first (`c9bae626`, eight fixtures with negatives). `TestDSLV2MigrationGolden` is byte-identical. The legacy mode name stays compiled in and dispatches to the spec; the platform twin's `json:headless_cms_doc` format mode uses it too. `formatHeadlessCMSDoc` and `buildSingleHeadlessCMSDoc` are deleted. Distinct Go entry points: 463 → 462. Pure-data share: 514 / 1,121 = 45.85% (ratchet 45.3 → 45.8).

How the legacy logic maps onto existing primitives:

- **Shape cascade:** six variants in legacy order.
  - Contentful `sys` (Error / Array / `items` reject).
  - Storyblok `story` (a `stories` list rejects).
  - Prismic (exactly one result object with a marker).
  - Sanity `result` (one object, or a one-object list).
  - Builder.io (root `id` plus one of `modelId` / `published` / `lastUpdated` / `name`).
  - Strapi (v4 and v5 in one variant).
    - Legacy accepted v4 on `attributes && idVal` and v5 on `hasDocID || (idVal && hasV5Meta)`, where `idVal` is the sanitized id. Together that is `hasDocID || (idVal && (attributes || hasV5Meta))`.
    - Variant predicates only see the payload. So the guard holds "documentId, `attributes` or v5 metadata", and `requireVars` holds "documentId or `plainField 64` id". Together they are exactly that rule.
    - `F` prefers a non-empty `attributes` object over `data`.
  - Variant guards use `requireWhen`, so the shared `rejectWhen` error envelope from `defaults` is inherited, not replaced.
- **Signed-pack literal budget.** The 2,048-byte per-manifest template-literal cap (`MaxPackManifestLiteralBytes`) applies here in two ways:
  - `defaults` are expanded into every variant, and each of the six routes carries its own copy, so the bullet labels count 36 times.
  - The scanner also re-counts a pure-static template var (a `template` with no `paths`, such as `"{requestUrl}"`) on every repeated `{ref}`.

  A seven-variant draft with `urlOk` as a template var used 441 bytes per route (2,646 in all) and failed the pack tests. The final spec uses 246 bytes per route (1,476 in all). To get there, the Strapi variants were merged, and `urlOk` reads `{requestUrl}` through `coalesceVars`, which the scanner does not treat as a template reference. A future multi-route migration with many variants should budget for this. A way for routes to share one spec would remove the multiplier.
- **Fields vs metadata:** `F` = `arrayPaths: [<fields path>, <metadata path>]` with `asArray` reproduces "fields, else metadata". Title candidates are read from `F` and then `M`.
- **Title:** six keys × four forms (string, `.current`, `.text`, `[0].text`), each a `plainField 260` var, coalesced in legacy order. Then the URL slug, then the lowercased host.
  - `ExtractSlugTitleFromURL` is `regexSplit` on the decoded path with per-segment `eachVars`: trim, decode, strip the extension, blacklist, apply the length and letter checks, map `-` / `_` to spaces, and `plainField 160`. The segments are joined with newlines and the last one is kept.
  - The slug and the host are used only when the path and fragment have no bad `%`-escape, because legacy returned no title when `url.Parse` failed.
- **Body:** the first string field with non-blank text. If it contains `<`, it goes through `htmlToMd` with `collectLinks`; otherwise `plainField 8000`.
- **Dates:** a trimmed first-non-empty coalesce, then `plainField 64` + `formatDate isoPassThrough`.
- **Escaping:** bullet values are `markdownFormatted`, as legacy wrote them raw; the H1 is escaped.

Throwaway differential (not committed), run against a copy of the deleted formatter. It used 30,000 synthetic payloads across the legacy shapes and random URLs on the generic Strapi route, so the slug and host title paths were covered. The URLs included ports, mixed-case hosts with a trailing dot, and bad `%`-escapes in the path, query and fragment. Legacy and DSL got the same URL. 12,105 payloads formatted under legacy. Mismatches:

- **Accepted classes:**
  - the `](` neutralizer in the H1 (431);
  - kept `&gt;` / `&lt;` / `&amp;` in the title (413);
  - stricter `javascript:` dropping: 196 documents whose only title was `javascript:…` reject, and 192 record ids are dropped;
  - URLs with spaces dropped from `links` (51).
- **New classes:**
  - **A JSON `null` envelope key reads as absent** (19): `results_size: null` or `uid: null` no longer marks a Prismic document, so the payload rejects. Legacy tested key presence. Real Prismic search responses always carry a numeric `results_size`.
  - **A fields container that is an array of objects, or an empty object** (42): `asArray` reads the array's first object, or skips `{}` and falls back to the metadata object. Legacy ignored arrays and used `{}`. Only the body differs. No CMS API in scope returns either shape.
  - **Strapi `attributes` with a `documentId` and an id that sanitizes to empty** (50): for example `"id": "<div></div>"` or a missing id. Legacy's v4 test failed on the sanitized id, so it fell through to v5 and read `data`. The merged variant reads `attributes`, so the title and body come from `attributes`. A real Strapi v4 response always has a numeric `id`, and v5 has no `attributes`.
  - **URL paths with more than 64 segments** (4): `regexSplit`'s limit stops before the last segments, so the slug title comes from a different segment.

### P35. Shared route spec: one top-level `dslV2` inherited by `routes[]`

> **Implemented** (batch 20). Go: `internal/extract/shared_route_spec.go`, `scanLazySpecOnce` in `pack_loader.go`, `dsl.DecodeAuthoredSpec`. Hub: `manifestSharesRouteDslV2` / `routeInheritsSharedDslV2` in `compile-manifests.mjs`, schema in `adapter-schema-and-docs.mjs`.

**Problem.** Batch 19 hit the signed-pack template-literal cap (`MaxPackManifestLiteralBytes`, 2,048 bytes per manifest). The cap counted three copies that are not real bytes:

- every route carried its own copy of the same `dslV2` spec;
- P10 `defaults` were counted after being merged into every variant;
- a pure-static var was re-counted on every `{ref}`, across all those copies.

`congress_gov_json` (9 routes, 7 shapes) needed about 3.6 KiB that way. The cap is a security control, so it stays at 2,048. What changed is what it counts, and how routes share a spec.

**Shape.** No new key. A manifest that has `routes[]` and a top-level `dslV2`, and none of the single-route `match`, `twin`, `extract`, `uses`, `params` or `justification`, holds its routes' shared spec:

```yaml
dsl: 2
dslV2:            # one definition; may use defaults + variants as usual
  defaults: { ... }
  variants: [ ... ]
routes:
  - match: { ... }
    twin: { ... }   # no extract / dslV2 / uses: inherits the top-level dslV2
  - match: { ... }
    twin: { ... }
    uses: legacy/some_mode   # keeps its own implementation
```

- A route that sets none of `extract`, `dslV2` or `uses` inherits the spec whole. A route that sets one keeps it; nothing is merged field by field.
- The shared spec needs `dsl: 2`, and at least one route must inherit it (a dead spec is an error).
- A route that inherits cannot carry `params` or `justification` (they still require `uses`).

**Closest primitive: P10 `defaults`.** P10 lets the branches of one spec inherit what they do not set. P35 applies the same rule one level up, so the routes of one manifest inherit the spec they do not set. It reuses a key that already exists (the single-route shorthand's top-level `dslV2`) and the shorthand's meaning is unchanged. Alternatives considered:

- **A named spec map plus a route reference** (`dslV2Specs` + `dslV2Ref`): new syntax, and references would need resolution, recursion and fan-out bounds. One shared spec per manifest has been enough: when routes need different shapes, `variants` with `urlPathPrefix` or payload predicates dispatch inside the one spec. A map stays an extension point.
- **Only fixing the count** (dedupe identical copies): the copies would stay in YAML and `compiled.json` (`headless-cms-delivery` carries six identical copies), and a one-byte edit to one copy would double the count. The count does dedupe identical copies as well, so packs that inline them are not penalised.
- **YAML anchors:** disabled on purpose (`maxAliasCount: 0`, no merge keys) in both the hub parser and `ParseDeclarativeYAMLManifest`.
- **A manifest-level `defaults`:** routes would still repeat their `variants`, which hold most of a multi-shape spec.

**Counting (`ValidatePackTemplates`, `PACKS-RFC` §2.3).** The cap is unchanged. Bytes are counted on the spec as authored:

- Each distinct `dslV2` definition in a manifest is scanned once. The key is its authored JSON, so inherited routes (same pointer) and identical copies count once. Routes with different specs still add up.
- The spec is decoded with `dsl.DecodeAuthoredSpec`, which keeps its `defaults` block unmerged. The block's literals count once, and its vars are in scope for every branch, so repeated `{ref}`s to them still count.
- The merged spec (what the runtime runs) is then scanned again with counting off. That keeps every injection check on each branch, including a phrase split across a `defaults` var and a branch var.
- A nested spec with its own `defaults` is still merged before counting, so it is over-counted, never under-counted.

On the current bundle the largest drops are `headless-cms-delivery` (1,549 → 154 bytes), `college-scorecard` (1,606 → 290), `enterprise-ats-full` (1,985 → 777) and `uspto-tsdr` (2,024 → 977; it was 24 bytes under the cap).

**Where it runs.**

- **Go parser and validator:** `validateManifestRulesGo` checks the rules and points every inheriting route at the shared `*dsl.LazySpec`. `registerManifestInRegistry` does the same for the embedded bundle, which is registered without validation. Resolution is idempotent and copies `routes` before the first write, so it never writes through to a caller's slice. The shared spec is validated once, not once per route.
- **Hub compiler and schema:** `compile-manifests.mjs` mirrors the rules with the same messages (`SHARED_ROUTE_DSLV2_ERRORS`). In `adapter.schema.json`, `RouteSpec` gains a fourth `oneOf` branch (no implementation), and the manifest requires `dslV2` + `dsl: 2` when a route has no implementation, and at least one such route when `dslV2` sits next to `routes`. Generated READMEs mark inheriting routes "shared `dslV2`". `adapterinv` labels them `dsl_v2`. The Worker passes manifests to WASM, so it needs no change. The WASM `validate_manifest` op returns the manifest with inheriting routes unresolved (`SharedRouteDSLV2AsAuthored`). Otherwise each route would carry a marshalled copy of the shared spec, and the `validate_manifest_set` round trip over the full bundle would exceed the 4 MiB edge WASM input budget.
- **Pack verifier:** `ValidatePackTemplates` runs before `ValidateDeclarativeManifests`, on unresolved routes. It scans the top-level `dslV2` once, whether it is the shorthand's or the shared spec.

**Validation and tests.**

- `internal/extract/testdata/shared_route_spec_validation_cases.json` (7 cases) drives both `TestSharedRouteSpecValidationCases` and `hub/test/adapter-shared-route-spec.test.ts`. The hub test also checks its messages against the Go constants.
- Regression (`TestPackTemplateLiteralCapCountsAuthoredBytes`): a 9-route, 7-variant shared spec with 1,598 authored bytes (25,074 when expanded) passes. 2,118 authored bytes fail. Two different specs whose sum is over the cap fail. Static-var amplification from a `defaults` block still fails. A split injection across a defaults var and a branch var still fails.
- Pack verifier: `TestSharedRouteSpecPackCountsAuthoredLiterals` (Go `BuildUnsignedPack` → sign → `VerifyAndLoadAdapterPack`, then format through two inheriting routes) and the hub test `adapter-packs.test.ts` (WebCrypto + WASM) activate the same 1,598-byte pack and reject the 2,118-byte one.

**Bounds.**

- Inheritance is one pointer assignment per route, done once. A spec cannot refer to another spec or to a route, so there is nothing to recurse into, and the fan-out is the route count. Routes share one `LazySpec`, so there is one decoded copy in memory, not one per route.
- `DecodeAuthoredSpec` only reads what is written and never expands its input. The merged decode keeps its 1 MiB `MaxDefaultsExpandedBytes` cap.
- `FuzzSharedRouteSpecLiteralCap` (1–32 routes, 1–8 variants, literals up to 256 bytes) checks three things. The count is exactly the authored bytes. It is the same for 1 route, N inheriting routes and N identical copies. Resolution only ever assigns the manifest's own spec and is idempotent. `FuzzDecodeAuthoredSpec` checks that the authored decode never panics or grows, and equals the runtime decode when there is no `defaults`. Locally: `FuzzSharedRouteSpecLiteralCap` ran for 60 s and `FuzzDecodeAuthoredSpec` for 8.5M execs, both clean.

#### Extension points

- **Several shared specs in one manifest:** a `dslV2Specs` map with a route-level reference. A reference must name a map entry, never another reference, so it cannot recurse. Count each entry once with the same authored key.
- **`htmlRoutes`:** they do not inherit today (each needs `mode: dsl_v2` and its own `dslV2`). The same rule could apply to `mode: dsl_v2` routes without a spec. The counter already dedupes identical HTML specs.
- **Re-marshalled manifests:** `LazySpec.MarshalJSON` emits the merged spec (pinned by `lazy_test.go`). A pack built by re-marshalling decoded manifests would carry merged `defaults` and be counted that way. Packs are built from `compiled.json` bytes (`cmd/adapterpack`), so this does not arise today. Emitting `AuthoredJSON` instead is the fix if it ever does.
- **Nested `defaults`:** counted after merging (over-counts). `DecodeAuthoredSpec` could recurse into branches if a spec ever needs it.

### Batch 20: route-dense jsonMode entry points on P35

> **Implemented** (batch 20). Five entry points, 22 twin routes; no primitive was added beyond P35. Distinct Go entry points 462 → 457; combined pure-data routes 514 → 536 of 1,121 (45.85% → 47.81%; CI `--min-pure-data-pct=47.8`).

Every route of each manifest below now carries only `match` + `twin` and inherits one top-level `dslV2` (P35). The HTML routes keep their legacy modes. For each entry point, legacy goldens were committed first, then `TestDSLV2MigrationGolden` was made byte-identical. Each legacy mode name still dispatches to the spec through `formatAdapterDSLV2CompanionJSON` and has a row in `TestMigratedLegacyModeNamesStayCompiledIn`. Each legacy formatter is deleted. `TestAllPureDataRoutesV1ToV2ByteIdentical` (`twinRoutesLikeInventory`) now resolves inherited routes the way `cmd/adapterinv` and the registry do.

- **`research_repo_pack_json`** (5 routes: Zenodo, api.figshare.com, figshare.com, Dryad, OSF).
  - Six variants for five shapes, in legacy order. Zenodo and Dryad each have a `urlContains` form and a payload-key form.
  - OSF matches `data.type` "nodes" after whitespace, `\p{Cf}` and tags.
  - P10 `defaults` hold:
    - the wave3 scholarly error guard;
    - the DOI normaliser: a prefix strip, then a match on `^10\.\d{4,9}/\S+$`;
    - the date normaliser: eight anchored month/day-range replaces plus a leading ISO capture, with no `formatDate`;
    - a 260-character description `sliceMax`, bullets and record.
  - `defaults` declares every per-variant var empty. Otherwise an undeclared var name falls back to the root payload key of the same name.
- **`discogs_json`** (5 routes: api.discogs.com and the www release / master / artist / label pages).
  - Two variants: a `results` array (search table; `failIfEmptyRows`; `keepEmptyRecordFields`), else the entity page.
  - Artists, genres, styles and labels use P4 `each` with `dedupe`/`limit`. Labels use `joinNonEmpty`.
  - Legacy `wave3MediaPlain` decoded entities once more before the plain-field pass, so the spec uses `stripTags` + `plainField`. `plainField` alone keeps `&lt;x&gt;`.
- **`ncaa_espn_json`** (4 routes: ESPN core / site APIs, data.ncaa.com).
  - An error-envelope variant with `guard: {never: true}`.
  - A scoreboard variant: P20 `limitAfterRequire`, `failIfEmptyRows`, `pagination.totalPath`.
  - A standings variant: P6 `unnest` with `parentFields`. It hands off to the entity fallback through P27 `guard.fallbackUnlessVars`.
  - An entity fallback. `format: raw_scalar` keeps the JSON number spelling.
- **`regulations_gov_json`** (4 routes: API v4 and the web document / docket / comment pages).
  - Three variants on `data`: object, empty array, non-empty array.
  - `defaults` hold the wave2c error guard, the `meta.totalElements` total and the pagination.
  - The list uses `limit: 25` + `limitAfterRequire` + `requireItemVar`. Attachments use `each` for the markdown and a `[*]` fan-out for links.
- **`small_search`** (4 routes: Searchanise, Doofinder v5/v6, Findify, Nosto).
  - Six first-match variants pick only the hit collection, an engine tag and the totals. One row builder in `defaults` serves every engine through `when` steps gated on the tag.
  - Prices use P34 `toInt mode: truncate`, P29 `plainField` and `math`. Slugs use P33 `regexSplit`.

**Differentials** (throwaway, ≥ 20,000 payloads per entry point, never committed). Payloads per entry point: research 24,000; discogs 25,000; ncaa 25,000 + 25,000 realistic; regulations 25,000; small_search 30,000.

Every mismatch fell into a class. The accepted classes were:

- stricter `javascript:` dropping;
- kept `&gt;` in the H1;
- the `](` neutralizer;
- URLs with spaces dropped;
- int clamp / overflow omission;
- JSON `null` read as absent;
- host case canonicalization (batch 15);
- paths over 64 segments (batch 19);
- the Stage 3 record and cell sanitizers (escaped `<`, collapsed whitespace, invisible characters, the 180-rune cell cap).

New classes, all from synthetic inputs and none from production traces:

- **URLs with unsafe characters dropped** (research 80, discogs 580). This extends the spaces class to `( ) [ ] < >`, backtick, CR/LF and protocol-relative URLs (regulations 105). Legacy percent-encoded or upgraded these; `resolveUrl` drops them. Research then uses the repository URL template as the record link.
- **Host / port canonicalization** (research 16, regulations 124, small_search 144). Legacy lowercased the host and stripped `:443`; `resolveUrl` keeps the URL as written.
- **Backtick in a code-span id or DOI** (research 5). The DSL writes `'`; legacy broke the span.
- **Empty-string object key in `genres` / `styles`** (discogs 545). Legacy read an object element's `""` key; the DSL reads string elements only. The real API returns string arrays.
- **Array-valued `fileUrl`** (regulations 44). The `[*]` fan-out flattens it and gates each element through the https and `resolveUrl` checks. Legacy ignored it.
- **Truncated flag at the 25-item cap.** Regulations: legacy set `truncated` at the cap even when the total was ≤ 25; the DSL sets it only when total > returned. Small_search: 1 case of null-only overflow rows.
- **`small_search` prices.** "-0" is normalized to "0.00" (121). A numeral over the 64-byte `math` operand cap shows "-" in the cell, though the record price is kept (115). Duplicate item URLs are deduped in `links` (31).

**Left in Go.**
- `lemmy_json`: comment records keep raw multi-line Markdown, and every record string passes the single-line Stage 3 invariant. It joins `threads_api_json` and `beehiiv_api_json` in waiting for a reviewed multi-line record text type.
- `congress_gov_json` (9 routes): not migrated in this batch.

### Batch 21: P35 shared specs and host-route companions, no new primitive

> **Implemented** (batch 21). Seven entry points, 24 twin routes; no primitive was added. Distinct Go entry points 457 → 450; combined pure-data routes 536 → 560 of 1,121 (47.81% → 49.96%; CI `--min-pure-data-pct=49.9`). The batch stops one route short of 50%: see "Not migrated" below.

The order differs from the planned list (3-route entries first, then 2-route commerce entries). Congress (9 routes) and the 3-route media / law / trade entries were taken first because they could be expressed with existing primitives. Several planned 3-route entries were not: farcaster's epoch offset and state legislatures' layout count would each need more than one batch's review.

Per entry point:
- legacy goldens were committed first;
- `TestDSLV2MigrationGolden` was made byte-identical;
- the legacy mode name still dispatches to the spec;
- a row was added to `TestMigratedLegacyModeNamesStayCompiledIn`;
- the legacy formatter was deleted.

- **`congress_gov_json`** (9 routes, P35 top-level spec, the wave2c law error guard in `defaults`).
- **`courtlistener_v4_json`** (3 routes, P35).
- **`rumble_odysee_json`** (3 routes, P35: the Odysee oEmbed, claim page and `claim_search` proxy).
- **`twitch_kick_json`** (3 routes, P35). Channel links are built from the login or slug when the payload has no URL.
- **`usitc_hts_json`** (3 routes, P35: search, `exportList` and chapter list). `wave3_trade_test.go` now asserts that these routes carry no `dslV2` of their own.
- **`steam_store_json`** (2 of the 4 steam-store routes, P35). This entry uses the discogs pattern: the wave3 media error check in `defaults.guard.rejectWhen`, and every variant guard adds `requireVars`. There are three variants:
  - `appnews`;
  - `query_summary`, with a summary-only fallback;
  - `appdetails`.

  The routes dispatch through `formatAdapterDSLV2HostRouteJSON("steam-store", "api.steampowered.com", …)`.
- **`lastfm_json`** (1 route, route-level `dslV2` on ws.audioscrobbler.com). Artist, track and album variants. The route dispatches through `formatAdapterDSLV2HostRouteJSON("setlist-lastfm", …)`.

**Spec-writing findings** (no runtime change):
- **Fallbacks do not inherit `defaults`.** A `fallback` spec does not inherit `defaults.source`, `defaults.guard` or `defaults.vars`; variants do. A failed post-parse guard runs `fallback`, so a fallback that must still reject error payloads carries the guard itself.
- **Scalar elements are wrapped.** In `each` and section rows, a scalar element is wrapped as `{_value: x}`. `object_keys` on such an element therefore yields `_value`, which steam's "all reviews empty" check has to strip.
- **Sections skip nested arrays.** Section rows (`rowsFromArrayWithScalars`) keep only object and scalar elements, so arrays of tuples cannot become rows. Examples are the RDAP bootstrap `services` (`[[keys], [urls]]`) pairs. `parallelArrays` zips columns under one object, not tuple elements. A future "tuple rows" collection source would cover them.
- **Inventory resolver fix (961878f6).** `cmd/adapterinv` now attributes family-branch modes to their own formatter instead of `formatJSONBytesTwin`.

**Differentials** (throwaway, ≥ 20,000 payloads per entry point, never committed). Payloads: congress 25,000; courtlistener, rumble, twitch, usitc, steam and lastfm 21,000 each (7,000 per sample URL). None left an unclassified mismatch. Besides the batch 18–20 classes, mismatches fell into the accepted classes: stricter `javascript:` dropping, kept entities in the H1, the `](` neutralizer and int clamp. The batch 20 classes that recurred were unsafe-character URLs dropped, host/port canonicalization, backtick in a code span, and links dedupe / 25-row truncation.

New classes, all from synthetic inputs and none from production traces:

- **Courtlistener.**
  - Fragment-only and relative query/colon refs (185) are dropped by `resolveUrl`; legacy kept them.
  - `http://` hrefs (18) were upgraded to https by legacy; `resolveUrl` drops them.
  - A relative href inside HTML with a `<base>` (34) is resolved differently.
- **Twitch / Kick.**
  - Channel links built from the login or slug differ in encoding (2,331).
  - `user: null` as the only Kick marker (9) is no longer read as a Kick channel.
- **USITC.** Footnote column labels are joined before plain-sanitizing (2,184); legacy sanitized each label before joining.
- **Steam.**
  - A blank `appid` leaves a double space in the heading, or an empty summary block (about 380–400 per URL, plus multi-class cases).
  - `reviews` holding only empty objects falls back to the summary record (8). Legacy rendered a `- | - | -` row.
- **Last.fm.** An empty bullets block (65 / 45 / 66 per URL). Legacy emitted four newlines; the DSL omits the block.
- **Congress.** No new class. Of 25,000 payloads, 19,810 were identical; the rest were unsafe-URL drop, host/port canonicalization, int clamp, kept entities and stricter `javascript:` dropping.

**Not migrated (why 560, not 561).** One more route was needed for 50%. The candidates checked after lastfm were:
- **`rdap_bootstrap_json`** (1 route) needs tuple rows (see above). Its legacy goldens stay committed for a later batch.
- **`setlist_fm_json`** (1 route) numbers songs across `sets.set[].song[]`, counting only songs that are kept. The DSL has no row-ordinal var, and P6 `unnest` flattens the rows without numbering them.
- **`usgs_water_json`** (OGC route) is classified `already-expressible`. It has four layouts: features, collections, single collection, and NWIS-on-OGC-host. Its generic error check also differs from `rejectJsonError`: no `< 600` bound, `errorCode` instead of `fault`/`exception`/`ok`, and any `status ≥ 400`. It needs an exact `rejectWhen` rewrite and was out of scope for the remaining time.
- **`bike_index_json`** (3 routes) and **`igdb_json`** (per-item guard plus single-vs-multi layout) are next in line.

### Batch 22: kept-row ordinals (`rowNumberVar`, a P20 extension)

> **Implemented** (batch 22). Three entry points, 6 twin routes, and one primitive extension. Distinct Go entry points 450 → 447. Combined pure-data routes 560 → 566 of 1,121 (49.96% → 50.49%); CI `--min-pure-data-pct=50.4`. The target was 570; see "Not migrated" below for why the batch stops at 566.

The recipe is the same as batch 21:
- legacy goldens committed first;
- `TestDSLV2MigrationGolden` byte-identical;
- the legacy mode name still dispatches;
- a `TestMigratedLegacyModeNamesStayCompiledIn` row;
- the legacy formatter deleted in the same batch.

The batch exists to shrink the Go/WASM legacy surface, so each formatter deletion is part of the change, not a follow-up.

- **`bike_index_json`** (3 routes, P35 top-level spec). A single `bike` record, else the `bikes` search table, else the empty-result note. `formatBikeIndexJSON` and its helpers (`formatBikeIndexBikeRecord`, `normalizeBikeIndexUnixTimestamp`, `extractQueryFromOrigURLWave2b`) are deleted from `wave2b_cycling.go`.
- **`igdb_json`** (2 routes, P35). A root array, or a lone root object (`asArray`), becomes the `allRows` collection. The `games` collection keeps named, non-error objects, at most 25. Its filter is the wave3 media JSON error check read per element:
  - error keys;
  - status codes;
  - `success` / `status` false;
  - the short-envelope message phrases.

  Exactly one kept game renders the detail layout; two or more render the "IGDB Games" table. `wave3MediaFormatIGDBJSON` is deleted.
- **`setlist_fm_json`** (1 route, route-level `dslV2` on api.setlist.fm, next to batch 21's lastfm route).
  - The guard reuses the lastfm route's wave3 media error vars.
  - A `setlist` array is the search table (`limitAfterRequire`, an artist or venue required).
  - Otherwise one setlist is rendered. Its songs come from a two-stage P6 collection: `sets.set` rows whose `song` is an array, then unnested with the set name as a parent field. Songs are numbered by the new `rowNumberVar`.
  - The route dispatches through `formatAdapterDSLV2HostRouteJSON("setlist-lastfm", "api.setlist.fm", …)`, and `wave3MediaFormatSetlistFmJSON` is deleted. The `setlist_lastfm_html` extractor stays on Go.

#### `rowNumberVar`: the 1-based ordinal of kept section rows

Legacy setlist numbered the songs it kept: a song with no name took no number, and numbering ran across sets. Section rows already had `index1`, but that is the source position, so a skipped song left a gap.

**Closest primitive: P20 `limitAfterRequire`.** P20 already decides which rows are kept (rows that pass `requireItemVar`, up to `limit`). The ordinal is a count of exactly those rows, so it extends P20's row loop rather than being a new primitive:
- `rowNumberVar: n` on a section sets `n` after `requireItemVar` and the P20 limit pass;
- it counts across `groupBy` groups;
- it covers table rows, the `groupBy` item list, `itemBlockTemplate` and `itemTemplate`.

It is set after `itemVars` are evaluated, so columns, templates and `recordFields` can read it, but `itemVars` cannot. That keeps it a pure output of the keep decision, not an input to it.

A new P6 "numbered unnest" was rejected. Numbering at the collection stage would count source rows before the section's keep rule, which is the gap legacy avoided.

- **Bounds:**
  - The name is 1..`MaxRowNumberVarLen` (64) letters, digits or underscores, not starting with a digit.
  - It cannot be `index1`, the section's `requireItemVar`, or an `itemVars` key.
  - It requires `columns`, `itemTemplate` or `itemBlockTemplate`, and is rejected with `autoColumns`.
  - The ordinal never exceeds the kept-row count, which is bounded by `MaxCollectionItems`.
- **Validation:**
  - Go: `dsl.ValidateRowNumberVar`, called from `dsl_v2_runtime.go`.
  - Hub: `validateRowNumberVarV2`, plus the schema property pattern `^[A-Za-z_][A-Za-z0-9_]{0,63}$`.
  - Both share `RowNumberVarErrName` / `RowNumberVarErrRender` and ten cases in `listing_primitives_validation_cases.json`. `adapter-dsl-listing-primitives.test.ts` pins the two error strings and `MaxRowNumberVarLen`.
- **Tests:**
  - `TestRowNumberVarCountsKeptRows` and `TestRowNumberVarTemplates`.
  - `FuzzDSLRowNumberVar`, over arbitrary JSON, limits and `limitAfterRequire`. Every generated section must validate, record `i` must carry ordinal `i+1` (no gaps, no duplicates), and records stay within the collection cap (46 s locally, clean).

#### Extension points

- **A different start or step** (0-based, or counting down) would be a `rowNumberStart` / `rowNumberStep` pair on the same section. Prefer `math` on `{n}` in the template unless a route needs the value in records.
- **Per-group ordinals** (restart at each `groupBy` group) would be a `rowNumberScope: group` option. Today the count runs across groups because the only consumer (setlist) numbers across sets.
- **Ordinals visible to `itemVars`** would need the keep decision to move before item-var evaluation, which changes P20's contract. Do not do this without a route that needs it.

**Spec-writing findings** (no runtime change):
- **Collections are stored into the root object.** A spec reading the root as `"."` (for example the wave3 short-envelope check `{ field: ".", op: lenLte, num: 5 }`) sees one extra key per collection. IGDB's lone-object variant allows 6 keys when `allRows` is present. Setlist's single-setlist variant re-declares the lastfm envelope vars with `lenLte 7` for its `setRows` / `songs` collections. Without that, a 5-key error envelope with collections slipped through (1 payload in the differential).
- **Empty record fields.** `keepEmptyRecordFields: true` plus per-field `recordTypes … omitEmpty: true` reproduces legacy records that always carry some keys (`id`, `artist`) and omit others when empty.
- **Script-scheme values are cleared at emit time, after templating.** A title template that begins with a `javascript:` artist (`"{artist} at {venue}"`) is cleared as a whole, so the document has no title and rejects. This belongs to the accepted "stricter `javascript:`" class.

**Differentials** (throwaway, ≥ 20,000 payloads per entry point, never committed; the old tree was a pre-migration archive of this branch).
- **bike_index_json:** 24,000 payloads, 15,913 identical.
- **igdb_json:** 24,000 payloads, 16,870 identical.
- **setlist_fm_json:** 22,000 payloads, 17,697 identical.

None left an unclassified mismatch. Accepted classes:
- stricter `javascript:` dropping (igdb 3,595; setlist 1,117 plus 132 whole-title clears);
- URL canonicalization and unsafe-URL drops (igdb 3,202; setlist 705);
- kept entities in the H1;
- the `](` neutralizer;
- the batch 21 empty bullets block (bike 7, igdb 120).

New classes, all from synthetic inputs:
- **IGDB:**
  - names that are empty only after entity decoding (part of the 205 entity cases);
  - the per-item message check reads the raw string, so a phrase split by markup, or past 240 characters, is still caught (5).
- **Setlist:**
  - **Empty-artist setlist** (1,505): legacy emitted an empty `# ` H1 when there was no artist and no venue; the DSL has no title and rejects.
  - **Artist-less venue title** (844): legacy wrote `#  at X` with a double space, the DSL writes `# at X`. The `title` field was already trimmed in both.

A probe of numeric error-key values (`"errorMessages": 1` and similar) matched legacy for igdb and setlist. It found that batch 21's `lastfm_json` route accepts numeric `errorMessages`, `developer-message` or `exception` values, which legacy rejected. This predates batch 22 and is left for a follow-up.

**Not migrated (why 566, not 570).**
- **`libraries_io_json`** (3 routes) needs a per-row version pick. Each search row chooses the newest stable among that row's `versions[].number`, but P9 sorting exists only on collections; neither `itemVars` nor `each` can sort. Closest primitive: P9 `sort.type: version`. Extension: `sort` / `limit` on an `each` var. Its single-package branch also needs wave2d's same-core pre-release tie-break: bytewise in legacy, tag precedence in P9 (`v8.0.0-alpha.12` vs `8.0.0-beta.1`), which would be a documented class. *Migrated in batch 23 with a `max` / `min` list aggregation (`type: semverCore`) instead of `sort` on `each`, with no documented class; see below.*
- **`changelog_roadmap_json`** (1 route) uses `normalizeCommunityDate`. That is about 30 Go layouts behind ISO, help-center, ordinal and timezone-abbreviation rewrites. `formatDate.inputLayouts` falls back to the built-in layouts, so it accepts more than legacy. An exact mirror needs regex-gated shapes per layout family.
- **`vanilla_forums`, `state_legislatures_json`, `hud_user_json`** fan out to two to six sub-formatters each, with HTML-to-Markdown bodies, and are out of scope for one batch.
- **`deps_dev_json`, `epa_envirofacts_json`, `semantic_scholar_json`** were not attempted. They are 208–290-line multi-endpoint formatters, and the libraries.io finding (per-row sorting) applies to deps.dev's version lists too.

### Batch 23: per-row version pick (`max` / `min` list aggregation, a P9 extension)

> **Implemented** (batch 23). One entry point, 3 twin routes, and one primitive extension. Distinct Go entry points 447 → 446. Combined pure-data routes 566 → 569 of 1,121 (50.49% → 50.76%); CI `--min-pure-data-pct=50.7`.

The recipe is batch 22's: legacy goldens committed first (six new twin fixtures plus seven Go-only negatives), `TestDSLV2MigrationGolden` byte-identical, the `libraries_io_json` mode name still dispatching (now to the spec), a `TestMigratedLegacyModeNamesStayCompiledIn` row, and the legacy formatter deleted in the same batch.

- **`libraries_io_json`** (3 routes, P35 top-level spec). Two variants on existing P3 `fieldTypes` shape dispatch: a root array (`wrapRootArrayAs: items`) is the "Libraries.io Search Results" table, at most 25 named, non-error rows (`limitAfterRequire`, `failIfEmptyRows`); a root object is the package page. The search-row error filter is the wave2d JSON error check written as per-row `when` steps; the page guard is the same check in P10 `defaults`. `wave2dDevFormatLibrariesIOJSON`, `wave2dDevSelectLibrariesIOVersion` and `wave2dDevPickNewestStableVersion` (whose only caller was libraries.io) are deleted from `wave2d_dev.go`. The shared `wave2dDevCompareVersions` / `wave2dDevIsPrerelease` helpers stay for deps.dev, Snapcraft, Chocolatey and Repology.

#### `max` / `min`: list aggregation steps

The version pick reduces a list to one element: the newest stable among `latest_stable_release_number`, `versions[].number` and `latest_release_number`, else the newest of any kind, with the stable `latest_stable_release_number` winning outright. Batch 22 proposed `sort` / `limit` on `each`. A reduction is smaller: it needs no ordering of the list, only its extreme.

**Closest primitives: `count` / `sum` (list aggregations) and P9 (version order).** `max` and `min` are steps in the `count` / `sum` family, reading their list the same way, and their `type` reuses the existing orders (`sort`'s `str` / `num` / `date` and P9 `version`). One order is new: `semverCore`, the order the wave2d formatters used. P9 `sort.type: version` is unchanged.

- **Syntax:** `{op: max, type: T}` / `{op: min, type: T}`; `type` is `str` (default), `num`, `date`, `version` or `semverCore`, and is rejected on any other op.
- **Input list:**
  - as a var's first step with `paths`: the raw value (an array, or a `[*]` fan-out kept whole);
  - as the first step of an `each` var: the element results, after element `steps` (so an element `when` filters, e.g. "stable only") and before any join. `limit` still counts kept results; without it the list is bounded by `MaxAggregateItems` (2,000), not `MaxEachItems`. `join` / `itemWrap` on such a var is rejected;
  - at a later step: the current value, e.g. the list from `split` or `regex mode: findAll`;
  - a scalar is a one-element list.
- **Elements:** scalars, trimmed. Blanks, objects, arrays and `null` are skipped; `num`, `date` and `version` also skip values that do not parse. At most `MaxAggregateItems` elements are read. The result is the chosen element's trimmed text, or `""`. Ties keep the first element.
- **`semverCore` order:** the core is the text after one optional `v` / `V`, up to the first `-` or `+`, of 1–6 all-digit `.` segments that fit an int64. Parsed cores rank above unparsed ones and compare numerically (a missing segment is 0); then stable ranks above pre-release (`dsl.SemverCorePrereleasePattern()`, the wave2d keyword pattern); then bytewise. It is a total order, so `max` does not depend on element order. It is not P9: it compares tags bytewise (`rc.10` < `rc.2`), treats `2.6.0rc1` as an unparsed stable value, and caps the core at 6 segments. Use it to reproduce output defined by that order; prefer `version` for new specs.
- **Cost:** each element is parsed once and the reduction is one pass: O(total element bytes).
- **Validation:** Go `dsl.ValidateAggregateStep` / `ValidateAggregateVar` from `dsl_v2_runtime.go`; hub `validateAggregateStepV2` / `validateAggregateVarV2`, the `type` schema enum and `DSL_V2_AGGREGATE_TYPES` / `DSL_V2_AGGREGATE_ERRORS`. Nine shared cases in `version_validation_cases.json`; `TestDSLV2AggregateSchemaAndCompilerAgree` pins the JS types and messages to the Go constants.

**The route spec** combines `max` with existing steps: the stable candidates are an `each` over `versions` with a `when` / `matches` (not the pre-release pattern) element step, then `max type: semverCore`; `latest_*` values are joined in with `template` + `split`; the pick is `coalesceVars: [stableLatest, bestStable, bestAny]`. Dates use the batch 19 `formatDate isoPassThrough` behind an ISO-prefix regex gate (legacy kept a valid ISO prefix byte for byte, trailing text included). Version, date and URL vars read numbers with the default format, not `raw_scalar`, because legacy rendered `2.0` as `2` (`jsonScalarToString`). `doc.Links` use link-only vars with the bare-origin `/` replace (the batch 16 / P9 convention); records keep URLs as given.

- **Tests:**
  - `TestEvalAggregate` (every type, ties, skips, scalars), `TestEvalAggregateBound`, `TestSemverCoreParse`, `TestValidateAggregate`, `TestAggregateStepsInSpec` (paths, `[*]`, `each` with an element filter, `split`, the coalesce pick, through `Execute`).
  - Property: `TestAggregateProperties`, 300 random lists per type: the result is a qualifying input bounding every other, and `str` / `semverCore` results are permutation-invariant (`num` / `date` / `version` up to ties).
  - Fuzz: `FuzzDSLAggregate`: `semverCore` is antisymmetric, transitive and ties only on equal text, and every type returns an input independent of order (30 s locally, ~390k execs, clean).
  - Parity with frozen copies of the deleted Go: `TestBatch23SemverCoreMatchesLegacyCompare` (40,000 generated pairs, ≥ 20,000 shape-valid; sign of `CompareSemverCore` equals `wave2dDevCompareVersions`, pre-release flags equal), `TestBatch23AggregateMatchesLegacyPick` (20,000 candidate lists vs `wave2dDevPickNewestStableVersion`), `TestBatch23RouteVersionMatchesLegacySelect` (3,000 pages and search payloads through the route vs `wave2dDevSelectLibrariesIOVersion`). Generated edge cases: `v` / `V` prefixes, 1–8 segments, leading zeros, pre-release and build tags (`-rc.10` vs `-rc.2`, `.beta2`, `_rc1`, `rc1`, `-Final`, `-post1`), non-versions, numeric JSON values (`2.0`, `1e2`), and ties (`v1.2.0` / `1.2.0` / `1.2.0.0`).

**Differential** (throwaway, never committed): 50,000 synthetic payloads (40% search arrays, 60% package pages) through a frozen copy of the legacy formatter and the route: 40,212 accepted by legacy (17,952 with two or more rows), **0 mismatches**, including rejects. The generator mixed every version form above, date forms (RFC 1123, ISO with junk suffixes, impossible days, epoch numbers), unsafe and bare-origin URLs, license strings and arrays, numeric counters, and every wave2d error-key shape.

Differences on input the route cannot produce (its values are plain-field trimmed and pass the version-shape regex first): legacy stripped `v` then `V` before trimming (`vV1.0` parsed; ` v1.0` did not), `semverCore` trims then strips one `v` / `V`. The `each` read of `versions` is capped at 2,000 elements; legacy read all of them.

#### Extension points

- **Other formatters that can now use it** (all call `wave2dDevCompareVersions`):
  - **`deps_dev_json`**: the chosen version is default → newest non-deprecated stable → newest non-deprecated → newest; that is `coalesceVars` over `each` + `max type: semverCore` with `isDeprecated` / pre-release element filters. Its reverse-order table still needs `reverse` / `pinFirst`.
  - **`snapcraft_json`**: the chosen channel is the highest risk rank, then the newest version; one `max` per risk rank combined by `coalesceVars`.
  - **`chocolatey_xml`**: the lead entry is `isLatestVersion`, then stable, then newest; the same coalesce over filtered `max` vars.
- **Arg-max** (return another field of the winning element, e.g. the date of the newest version) would be a `field` option naming the element sub-path to return. Add it when a route needs it, not before.
- **More `type`s** go in `aggregateTypes` and `compareAggregateCandidates`, with the hub enum and a shared validation case.

### Batch 24: transitland REST API, no new primitive

> **Implemented** (batch 24). One entry point, 1 twin route, no primitive change. Distinct Go entry points 446 → 445. Combined pure-data routes 569 → 570 of 1,121 (50.76% → 50.85%); CI `--min-pure-data-pct=50.8`. Developed alongside batch 23 without its `max` / `min` steps, then merged after it.

The recipe is batch 22's: legacy goldens first, then the spec, then the Go deletion and a `TestMigratedLegacyModeNamesStayCompiledIn` row.

- **`transitland_json`** (1 route: the `transit.land` `/api/v2/rest/` route inherits a P35 top-level spec; the existing www feed-page route keeps its own `dslV2`).
  - **Defaults (P10):**
    - the wave2c guard (`rejectJsonError` plus the `Errors` key and the status fail words);
    - a `named` collection over `tlRows` whose filter keeps rows with a visible name, onestop id, sha1 or id;
    - the single-row title vars;
    - the table section (25 rows, `limitAfterRequire`, `failIfEmptyRows`);
    - the `Static GTFS` line.
  - **Six first-match variants** (`feeds`, `operators`, `routes`, `stops`, `agencies`, `feed_versions`), one per payload array. Each sets that array as `tlRows`, the `kind` text, the list title, and offset pagination on that array.
  - Exactly one named row titles the page with its name; otherwise the page gets the list title.
  - The `transitland_json` mode name stays compiled in and dispatches through `formatAdapterDSLV2CompanionJSON("transitland-gtfs", …)`, because the API route is the adapter's first `dslV2` route. `wave2cHTFormatTransitlandJSON` is deleted from `wave2c_health_transport.go`.
- **Goldens:** six new fixtures (one per payload array, including a single stop with nine Go-only negative cases) next to the existing three. All nine are byte-identical.
- **`validate_manifest` hands specs back as authored** (no spec-language change).
  - The hub's full-bundle `validate_manifest_set` request was 4,153,054 bytes on main, 41 KB under the 4 MiB WASM input budget. With this spec it was 4,213,791 bytes, and R8-H7-2 in `telemetry-openapi-traces` failed.
  - Cause: decoding a spec merges P10 `defaults` into every `variants[].extract`, and `validate_manifest` re-encoded the decoded spec. So the 10 KB six-variant spec came back as 62 KB.
  - Fix: `dsl.LazySpec.AsAuthored` gives a copy that marshals its recorded JSON. `SharedRouteDSLV2AsAuthored`, the `validate_manifest` reply, now applies it to the top-level, route and HTML-route specs. Decoding resolves the same `defaults`, so the round trip is exact (`TestSharedRouteDSLV2AsAuthoredKeepsRouteDefaults`, `TestLazySpecAsAuthored`).
  - Every other encoder keeps the decoded form, notably pack signing: re-encoding raw bytes there changes `internal/packverify` cross-language vectors. This also shrinks the hand-back of every existing defaults-plus-variants spec, which restores headroom under the budget.
- **Spec-writing finding:** plain vars must not set `format: raw_scalar`. The default `ScalarToString` already equals legacy `jsonScalarToString` (`3.0` → `3`, `1e3` → `1000`). `raw_scalar` keeps the source spelling and differed from legacy on every non-integer number.

**Differential** (throwaway, never committed). 21,000 payloads over three API URLs; 11,336 identical. The rest fall in the accepted classes:
- stricter `javascript:` dropping, including 69 whole-title clears where the only row's name is a script URL;
- unsafe-character and protocol-relative URL drops;
- host / port canonicalization;
- kept `&gt;` entities;
- the `](` neutralizer.

Two synthetic `static_current` cases (about 26 payloads) belong to the existing `resolveUrl` behaviour, which the www route of this adapter already has:
- a backslash-led relative value (`\escaped\`) resolves to a percent-encoded path, where legacy dropped it;
- a zero-width space inside a relative value is percent-encoded, where legacy stripped it.

About 20 payloads hit the batch 22 IGDB class: names that are empty only after entity decoding (`&#8203;`). The DSL row filter counts such a row, so the page takes the list title where legacy kept one row and used its name.

**Not migrated.** Every remaining candidate checked needs a new primitive (the survey predates batch 23's `max` / `min`, which removes only the USGS total blocker):
- **`khoros_message`** (2 routes). The list title is `ExtractSlugTitleFromURL(origURL)`: the last path segment that is not a stop word (`api`, `v1`–`v3`, `search`, `all`, …), extension-stripped, hyphen-to-space, else the hostname. Five other wave2a / wave2b formatters share it. This would be a new scalar step (`urlSlugTitle`) with the stop-word list as data, not a variant.
- **`fediverse_pack_json`** (3 routes) and **`lemmy_json`** (5 routes):
  - Dates use `wave3CommNormalizeDate`, which accepts ASP.NET `/Date(ms±hhmm)/`, ISO prefixes and US slash dates with an optional time. It has the same exact-mirror problem as `changelog_roadmap_json`.
  - Misskey and Lemmy insert raw user Markdown as body sections.
  - Lemmy comment records keep multi-line Markdown (see batch 21).
- **`usgs_water_json`** (OGC route). The features total is `max(len(features), numberMatched)`, which batch 23's `max` step now covers. Collection rows also read their first resolvable `links[].href` as the record URL while deduping all hrefs into the document links. A per-row "first non-empty of a fan-out" item var does not exist.
- **`fmcsa_safer_json`** (2 routes). Each `content[]` element is its `carrier` object when that is a non-empty object, else the element itself. P6 `unnest` drops elements without the child, so mixed arrays would reorder. This needs an `unnest` option that keeps the parent row when the child is missing (`keepParent: true`). The physical address also keeps inner empty parts (`a, , CA`) under an outer `Trim(", ")`.
- **`nppes_npi_json`** (2 routes). The primary taxonomy and the practice address are "the first element with `primary: true` (or purpose `LOCATION`), else element 0". Legacy takes all of that element's fields, even empty ones. An item-level coalesce falls back per field instead. This needs a per-item `pick` over a nested array (first match, else index 0).
- **`medium_xssi_json`** (3 routes) and **`notion_public_site`** (2 routes) were not attempted. The inventory classifier lists parse-json-in-string and a key/value object table as their blockers.

### Batch 25: `urlSlugTitle`, community date formats, `unnest.keepParent` and `preferWhere` `when` / `fallbackFirst`

> **Implemented** (batch 25). Six entry points, 11 twin routes, one new scalar step (`urlSlugTitle`) and three extensions to existing primitives (`formatDate`, `unnest`, `preferWhere`). Distinct Go entry points 445 → 439. Combined pure-data routes 570 → 581 of 1,121 (50.85% → 51.83%); CI `--min-pure-data-pct=51.8`.

The recipe is batch 22's: legacy goldens committed first (12 synthetic twin fixtures plus formatter-only negatives across all six adapters), `TestDSLV2MigrationGolden` byte-identical, every legacy mode name kept compiled in and verified in `TestMigratedLegacyModeNamesStayCompiledIn`, and ~1,095 lines of Go deleted across `wave2a_extractors.go`, `wave3_community.go`, `wave2c_health_transport.go` and `wave2c_science.go`.

#### Primitives added / extended

1. **`urlSlugTitle` scalar step (`internal/extract/dsl/url_slug_title.go`).**
   - Walks a URL's path segments right to left (capped at `MaxURLSlugInputBytes = 4096` and `MaxURLSlugSegments = 64`), URL-decodes each segment, strips one `.html` / `.htm` / `.json` / `.xml` suffix case-insensitively, skips segments shorter than 3 bytes, segments without ASCII letters, and stop-words (`DefaultURLSlugStopWords`, 21 generic REST/store segments, plus up to `MaxURLSlugExtraStopWords = 32` extra entries in `step.values`), replaces `-` and `_` with spaces, and runs `plainField` (`maxChars` 1..`MaxPlainFieldChars`, default `160`). Falls back to the lowercase hostname when no segment qualifies.
   - Reused by `khoros_message` and `townnews_blox_json` in this batch, and directly covers the remaining `ExtractSlugTitleFromURL` callers (`statuspage_v2`, `store_locator_generic`, etc.).
   - Validated in Go (`dsl.ValidateURLSlugTitleStep`) and Hub (`validateUrlSlugTitleStepV2`, `DSL_V2_URL_SLUG_STOP_WORDS`), pinned by `adapter-dsl-small-primitives.test.ts` and `small_primitives_validation_cases.json`; fuzzed (`FuzzDSLURLSlugTitle`) and parity-checked over 10,000 generated URLs (`TestBatch25URLSlugTitleMatchesLegacy`).
2. **`formatDate` community formats (`date_layouts.go`, `date_passthrough.go`).**
   - Two layout-table rows: `aspNetDate` (`/Date(ms[±HHMM])/`, `HH <= 14`, `MM <= 59`) and `mdyTime` (`1/2/2006 15:04`, `1/2/2006 15:04:05`).
   - One pass-through output mode: `output: communityPassThrough`, mirroring `wave3CommNormalizeDate` (ASP.NET `/Date(ms[±HHMM])/` in local year 1970..2035 rendered as `YYYY-MM-DD` at local midnight or `RFC3339` preserving the offset; ISO `YYYY-MM-DD` calendar prefix; US `M/D/YYYY` with optional `H:MM`).
   - Pinned across Go and Hub via `date_layouts_validation_cases.json`, fuzzed (`FuzzBatch25CommunityDateParity`) and parity-checked over 20,000 generated dates (`TestBatch25CommunityDateMatchesLegacy`).
3. **`unnest.keepParent` (`collections.go`).**
   - `keepParent: true` on an `UnnestSpec` keeps a shallow copy of a non-empty parent row (plus `parentFields`) in source order when `childPath` yields zero child rows, so mixed envelope/flat arrays (`[{"carrier": {...}}, {"dotNumber": "..."}]`) unwrap without dropping or reordering flat rows.
4. **`preferWhere` `when` + `fallbackFirst` (`prefer_where.go`, `ops_format_collections.go`).**
   - `when: <ConditionSpec>` lets `preferWhere` select the first array element matching any P3 condition tree (`fieldTypes: [bool]`, regex, case-insensitive checks), with a non-nil sentinel scope for `nil` / scalar elements so `field` conditions never inspect the scalar itself.
   - `fallbackFirst: true` falls back to `arr[0]` when no element matches `when` (or `path`/`equals`), selecting all `subField` projections from that same winning element. `preferWhere` also keeps whole `[*]` fan-out lists (`varKeepsFanOutList`), and top-level `emit.linksVars` now splits `each` + `join` link lists symmetrically with section `collectLinkVars`.

#### Routes migrated

- **`khoros_message`** (`developer/khoros-lithium`, 2 twin routes, P35 top-level spec): `items[]` list table titled via `urlSlugTitle` and single-message detail (`body` / `summary` HTML-to-Markdown). `formatKhorosMessageJSON` deleted.
- **`townnews_blox_json`** (`commerce-social/townnews-blox`, 1 twin route, P35 top-level spec): `assets[]` list table titled via `urlSlugTitle` and `asset` / root article detail. `formatTownNewsBloxJSON` deleted.
- **`fediverse_pack_json`** (`commerce-social/fediverse-pack`, 3 twin routes, P35 top-level spec): ActivityPub JSON-LD (`@context` + `type`, `attachment[].href` bullets and links) and Misskey `/api/notes/show` (with `renote.text` fallback and `communityPassThrough` dates). `wave3CommFormatFediversePackJSON` deleted.
- **`fmcsa_safer_json`** (`public-records/fmcsa-safer`, 2 twin routes, P35 top-level spec): `content` array unwrapped via `unnest: [{childPath: carrier, keepParent: true}]` and `content` object variants, preserving inner-empty physical address commas and typed `int` `powerUnits` / `drivers` records. `wave2cHTFormatFMCSASaferJSON` deleted.
- **`nppes_npi_json`** (`research-health/nppes-npi`, 2 twin routes, P35 top-level spec): 10-digit NPI filter, `preferWhere` (`when` + `fallbackFirst`) for primary taxonomy and practice `LOCATION` address, single-provider detail vs `Providers` table. `wave2cHTFormatNPPESJSON` and `wave2cHTValidateNPI` deleted.
- **`usgs_water_json` OGC route** (`research-health/usgs-water`, 1 twin route + P35 lift of the duplicated NWIS spec): GeoJSON `features` (with `max(len(features), numberMatched)`), `collections` table (deduped `allHrefs` into `links` plus per-row first `url`), and single-collection metadata (`each` link bullets capped at 12 kept items). `wave2cScienceFormatUsgsWaterJSON` and `wave2cScienceUsgsIsNWISPayload` deleted.

**Left in Go:** `lemmy_json` (5 routes) emits raw multi-line Markdown in `records[].content`, which Stage 3's single-line string record invariant flattens; it stays grouped with `threads_api_json` and `beehiiv_api_json` for the reviewed multi-line record field type batch.

### Batch 26: `sort` ranking extensions (`semverCore`, `order`, `paths`, `when`, `pattern`, `plainMaxChars`), `reverse` and `pinFirst`

> **Implemented** (batch 26). Four entry points, 8 twin routes, zero new standalone step ops — all capabilities compose as extensions to `sort` (`SortKeySpec`) and `collections` (`CollectionPipelineSpec` / `SectionSpec`). Distinct Go entry points 439 → 435. Combined pure-data routes 581 → 589 of 1,121 (51.83% → 52.54%); CI `--min-pure-data-pct=52.5`.

With all four remaining callers migrated, `wave2dDevFormatDepsDevJSON`, `wave2dDevFormatSnapcraftJSON`, `wave2dDevFormatChocolateyODataXML`, `wave2dDevFormatRepologyJSON`, `wave2dDevDecodePkgName`, `wave2dDevCompareVersions`, `wave2dDevParseSemverCore`, `wave2dDevIsPrerelease` and `wave2dDevRxPrerelease` (~788 lines of Go) are deleted from `internal/extract/wave2d_dev.go`.

#### Primitives extended

1. **`SortKeySpec` (`internal/extract/dsl/version.go`, `ops_format_collections.go`, mirrored in `hub/scripts/adapter-schema-and-docs.mjs`).**
   - **`type: semverCore`**: brings batch 23's 1..6 numeric-segment + pre-release + lexical tie-break comparator (`parseSemverCore` / `compareSemverCoreKeys`) to `sort`, precomputed once per row.
   - **`paths: [...]`** (`1..MaxSortKeyPaths = 8`, mutually exclusive with `field` and `when`): evaluates candidate dot-paths in order and picks the first non-empty scalar (for example `[properties.version.#text, properties.version, version.#text, version]` on P12 XML trees).
   - **`order: [...]`** (`1..MaxSortOrderValues = 32`, each `<= MaxSortOrderValueLen = 64` bytes, valid on `str` keys): explicit case-insensitive rank table (`[stable, candidate, beta, edge]`, `[newest, unique, outdated, legacy, devel]`). Unmatched values sort after listed values in `asc` and before in `desc`; ties preserve input order.
   - **`when: <ConditionSpec>`** (mutually exclusive with `field`, `paths`, `type`, `order`, `pattern` and `plainMaxChars`): boolean predicate sort key (`desc` puts matching rows first; `asc` puts non-matching rows first).
   - **`pattern: <re2>`** (`<= MaxConditionRegexBytes = 512`, valid on `str`, `version` and `semverCore` keys): precompiled RE2 guard normalizing non-matching trimmed values to `""` before key parsing so shape-rejected versions tie and keep input order.
   - **`plainMaxChars: <int>`** (`1..MaxPlainFieldChars = 32,000`, valid on `str`, `version` and `semverCore` keys): runs P29 `plainField` normalization before `pattern` / `order` / `version` / `semverCore` / `str` key parsing so sort order agrees with `plainField`-sanitized item vars even on entity- or tag-bearing inputs.
2. **`CollectionPipelineSpec` `reverse` + `pinFirst` (`collections.go`, `ops_format_collections.go`, plus `SectionSpec.reverse`).**
   - **`reverse: true`**: reverses the collection slice in `O(n)` after `sort` and before `pinFirst` / `limit` (for APIs like `deps.dev` that list versions oldest-first).
   - **`pinFirst: { when: <ConditionSpec> }`** or **`{ fromCollection: <col>, keyField: <path> }`**: either moves the first row matching `when` to index 0 in-place, or places row 0 of `fromCollection` at index 0 while skipping rows with the same trimmed `keyField` value. `fromCollection` participates in `CollectionDependencies` cycle and topological-order checks.
3. **Validation, fuzzing & differential mutation testing.**
   - Shared validation tables extended (`version_validation_cases.json` +12 cases, `collection_validation_cases.json` +8 cases) and pinned across Go and Hub (`adapter-dsl-version-order.test.ts`, `adapter-dsl-collections.test.ts`).
   - Added unit, 200-trial stability/idempotence property tests and `FuzzDSLSortBatch26` (`batch26_sort_collections_test.go`), plus reusable fixture-seeded differential JSON/XML mutation testing (`dsl_v2_diff_fuzz_helper_test.go`, `dsl_v2_batch26_parity_test.go`: 9,000 mutated trials across all four adapters against frozen copies of the deleted Go formatters).

#### Routes migrated

- **`deps_dev_json`** (`developer/deps-dev`, 3 twin routes, P35 top-level spec): single-version (`versionKey`) and package (`packageKey` + `versions[]`) variants; selects default → newest non-deprecated stable → newest non-deprecated → last valid version and pins it ahead of `revVers` via `pinFirst: { fromCollection: chosenCol, keyField: versionKey.version }`.
- **`snapcraft_json`** (`developer/os-package-pack`, 2 twin routes inheriting P35 top-level spec while sibling Flathub/AUR/Winget/Chocolatey routes keep their own route-level `dslV2`): `channel-map[]` ranked by `channel.risk` `order: [stable, candidate, beta, edge]` then `version` `semverCore` desc, with empty-channels fallback record.
- **`chocolatey_xml`** (`developer/os-package-pack`, 1 twin route): OData Atom `<feed>` / `<entry>` parsed via P12 `source.xml.mode: tree` (`foldCase: true`, `select.entries`), ranked by `IsLatestVersion` (`when`), pre-release (`when`), and shape-guarded `version` (`paths` + `pattern` + `plainMaxChars` + `type: semverCore`).
- **`repology_json`** (`developer/repology`, 2 twin routes, P35 top-level spec): root repository array wrapped via `wrapRootArrayAs: items`, ranked by `status` `order: [newest, unique, outdated, legacy, devel]` then `version` `semverCore` desc, with `/project/{slug}` + `urlSlugTitle` project-name resolution.

### Batch 27: Pure-data P12 XML feed, Kaggle, Ghost newsletter and Medium XSSI/RSS migrations (zero new primitives)

> **Implemented** (batch 27). Eight entry points (plus legacy `medium_json` dispatch), 21 twin routes across 6 adapters, zero new DSL primitives — validating that P12 (`source.xml.mode: tree`), P20 (`embeddedFrom: xssi`, `DynamicKeyPath`, `subsectionsArrayPath`), P29 (`htmlToMd` / `stripTags` / `plainField`) and P35 (mixed top-level + route-level `dslV2` inheritance) generalize cleanly across developer and media feed/API families. Distinct Go entry points 435 → 427. Combined pure-data routes 589 → 610 of 1,121 (52.54% → 54.42%); CI `--min-pure-data-pct=54.4`.

With all callers migrated, `wave2dDevFormatKaggleJSON`, `wave2dDevFormatChangelogFeedXML` and `wave2dDevMaxXMLTokens` are deleted from `internal/extract/wave2d_dev.go`, and `wave2dFormatMediumJSON`, `wave2dFormatNewsletterGhostJSON`, `wave2dFormatFeedXML`, `wave2dStripMediumAntiXSSI`, `wave2dUnixToISO`, `wave2dHTMLFragmentToPlain`, `wave2dFeedItem`, `wave2dMaxXMLTokens`, `wave2dMediaJSONErrorOpts` and `wave2dMediaFinalizeOpts` are deleted from `internal/extract/wave2d_media_video.go` (~965 net lines of Go deleted, emptying `wave2d_media_video.go` of all Go JSON/XML twin formatters).

#### Engine wiring & verification

1. **Mixed top-level + route-level P35 resolution (`internal/extract/wave2a_extractors.go`).**
   - Added `effectiveRouteDSLV2Spec(m, i)` (`m.Routes[i].DSLV2.Spec()`, else `m.DSLV2.Spec()` when `m.Routes[i].Uses == ""`) across `formatAdapterDSLV2XMLRoute`, `formatAdapterDSLV2HostRouteJSON`, `formatAdapterDSLV2CompanionJSONParams` and `formatAdapterDSLV2CompanionText` so adapters that mix a shared top-level `dslV2` spec (for example `medium` routes `0..2` XSSI JSON) with a route-level override (`medium` route `3` RSS XML, `newsletter-archives` route `0` Ghost JSON) resolve each route's own effective spec.
2. **Differential mutation fuzzing (`internal/extract/dsl_v2_batch27_parity_test.go`).**
   - 13,500 fixture-seeded mutated JSON/XML trials across all 6 adapters (`TestBatch27KaggleDiffFuzzParity`, `TestBatch27NewsletterGhostDiffFuzzParity`, `TestBatch27MediumXSSIDiffFuzzParity`, `TestBatch27ChangelogXMLDiffFuzzParity`, `TestBatch27MediaFeedsXMLDiffFuzzParity`) against frozen copies of the 5 deleted Go formatters, plus 17 new route-coverage fixtures and 229-adapter migration golden parity (`TestDSLV2MigrationGolden`).

#### Routes migrated

- **`edge_cloud_changelog_xml`** (`developer/edge-cloud-changelogs`, 6 twin routes, P35 top-level XML tree spec): RSS `<channel><item>` and Atom `<feed><entry>` changelog feeds with conditional `htmlToMd` (`noImages: true`) + `plainField` excerpt synthesis.
- **`kaggle_json`** (`developer/kaggle`, 2 twin routes, P35 top-level JSON spec): root-array competition/dataset listing table (`wrapRootArrayAs: items`) and single-object detail variants with type-aware `fieldTypes` JSON/gRPC error filtering.
- **`newsletter_ghost_json` + `newsletter_rss_xml`** (`commerce-social/newsletter-archives`, 1 Ghost JSON route + 5 RSS/Atom XML routes inheriting P35 top-level XML tree spec): single-post full HTML-to-Markdown detail vs multi-post table on Ghost Content API, plus Substack/Beehiiv/Buttondown/Kit/Ghost feed routes.
- **`npr_pbs_rss_xml`** (`commerce-social/npr-pbs`, 2 twin routes, P35 top-level XML tree spec) and **`newswire_rss_xml`** (`commerce-social/newswire-pack`, 1 twin route, P35 top-level XML tree spec).
- **`medium_xssi_json` + `medium_rss_xml`** (`commerce-social/medium`, 3 XSSI JSON twin routes inheriting P35 top-level spec + 1 route-level RSS XML twin route, plus legacy `medium_json` dispatch): `embeddedFrom: xssi` across 6 Medium payload envelopes, `DynamicKeyPath` author lookup (`references.User[creatorId].name`), and `subsectionsArrayPath` paragraph rendering across types `3, 13, 4, 8, 9, 10` with leading-title deduplication.

### Batch 28: `SectionSpec.limitVar` cross-section row caps plus status-page, review-widget and forum twins

> **Implemented** (batch 28). One small P20 extension (`SectionSpec.limitVar`), four entry points, 9 twin routes across 4 adapters (`stamped-loox-junip` becomes 100% pure-data, raising pure-data-only adapters from 166 to 167, and `formatReviewsCommon` is deleted altogether). Distinct Go entry points 427 → 423. Combined pure-data routes 610 → 619 of 1,121 (54.42% → 55.22%); CI `--min-pure-data-pct=55.2`.

With all callers migrated, `formatStatuspageV2JSON` and `formatReviewsCommon` are deleted from `internal/extract/wave2a_extractors.go`, `formatStatusPagePackJSON`, `formatInstatusJSON`, `formatBetterStackStatusJSON`, `formatStatusIOJSON`, `formatCachetStatusSummaryJSON` and `formatCachetListJSON` are deleted from `internal/extract/wave2b_status_changelog_cms.go`, `formatStampedLooxJunipJSON`, `normalizeJunipStoreURLWave2b` and `formatJunipDisplaySettingsJSON` are deleted from `internal/extract/wave2b_search_reviews_locators.go`, and `formatWave2bCommunityJSONMode`, `formatVanillaForumsJSON`, `formatVanillaForumsSingleDiscussion` and `formatVanillaForumsDiscussionList` are deleted from `internal/extract/wave2b_communities.go` (~1,379 net lines of Go deleted).

#### Primitive extension: `SectionSpec.limitVar`

Multi-section status-page endpoints (`atlassian-statuspage`, `status-page-pack` across Better Stack, Status.io and Instatus) share one 25-record budget across two sections (for example `compCap = max(10, 25 - min(15, len(orderedIncs)))` followed by `incBudget = 25 - shownComps`, or `incBudget = 25 - min(25, len(validComps))`). Previously `SectionSpec.limit` accepted only a compile-time positive integer literal.

- **Grammar (`internal/extract/dsl/types.go`, `hub/scripts/adapter-schema-and-docs.mjs`):** `limitVar: <varIdent>` on `emit.sections[]`.
- **Validation (`ValidateLimitVar` in `internal/extract/dsl/listing_primitives.go`, mirrored in `validateLimitVarV2` in `hub/scripts/adapter-schema-and-docs.mjs`):**
  - `limitVar` must satisfy `isValidVarIdent` (`"section limitVar must be a valid variable identifier"`).
  - `limitVar` is mutually exclusive with `limit > 0` (`"section limitVar cannot be combined with limit"`).
  - `limitAfterRequire: true` is valid with either `limit > 0` or `limitVar != ""`.
  - `keyValue` and `textVar` sections reject `limitVar` alongside `limit`.
- **Runtime semantics (`parseSectionLimitVar` in `internal/extract/dsl/emitter.go`):**
  - Resolves `lookup(sec.LimitVar)` at Stage 3 emit time, trims whitespace, parses integer or finite float (truncating toward zero, overflow-safe on 32-bit `GOARCH=386`/`wasm`), and clamps into `[0, MaxCollectionItems]` (`0..500`); non-numeric, empty, `NaN`, or negative strings clamp to `0` (suppressing the section cleanly without failing `failIfEmptyRows`).
  - Composes identically with `limitAfterRequire: true` across GFM `columns` tables, `groupBy` tables, `itemBlockTemplate` blocks, and `itemTemplate` bullet lists.
- **Verification:** 8 shared Go/Hub validator cases (`listing_primitives_validation_cases.json`), `TestSectionLimitVar` unit + shared-budget property tests (`0 <= len(records) <= 25` across arbitrary two-section splits), and `FuzzSectionLimitVar` (>113k fuzz executions).

#### Routes migrated

- **`statuspage_v2`** (`developer/atlassian-statuspage`, 1 twin route): prioritizes active incidents ahead of `resolved|postmortem|completed` (`sort` `when` key) while sharing a 25-row budget across `Components` (`limitVar: compCap`, min 10 slots) and `Incidents` (`limitVar: incBudget`, up to 15 reserved slots expanding to `25 - shownComps`).
- **`status_page_pack`** (`developer/status-page-pack`, 2 twin routes + `json:status_page_pack` platform twin, P35 top-level spec across 5 vendor schemas): Better Stack JSON:API (`/index.json` interleaved 25-item `included[]` slice across `Resources` and `Status Reports`), Cachet `/api/v1/status` summary, Status.io (`/1.0/status/{id}` with `limitVar: incBudget`), Instatus (`/summary.json`, `/v2/components.json`, `/v2/incidents.json` with `limitVar: incBudget` and zero-row `status_summary` fallback record), and Cachet `/api/v1/components` + `/api/v1/incidents` lists.
- **`stamped_loox_junip_reviews`** (`commerce-social/stamped-loox-junip`, 3 twin routes, P35 top-level spec across 6 schemas — adapter is now 100% pure-data): Stamped (`data[]`), Junip (`product_reviews[]`, `product{}` summary, and `display_settings` / `store` with bare-domain `https://` promotion and nested-store inheritance), and Loox (`reviews[]` + `bottomline`), preserving explicit API `total` alongside 25-item overflow `truncatedVar`.
- **`vanilla_forums`** (`commerce-social/vanilla-forums`, 3 twin routes, P35 top-level spec): root-array / `discussions[]` / `data[]` discussion lists (`wrapRootArrayAs: _rootItems` scoped to the list variant) and single-discussion detail objects (`markdown`/`text` `plainField: 12000` vs HTML `htmlToMd` with `collectLinks`, community negative-title guard, and `Updated != Published` suppression).
- **Differential mutation fuzzing (`internal/extract/dsl_v2_batch28_parity_test.go`):** 6,000 fixture-seeded JSON mutation trials across all 4 adapters (`TestBatch28AtlassianStatuspageDiffFuzzParity`, `TestBatch28StatusPagePackDiffFuzzParity`, `TestBatch28StampedLooxJunipDiffFuzzParity`, `TestBatch28VanillaForumsDiffFuzzParity`) against frozen copies of the deleted Go formatters, plus 14 new route-coverage fixtures and 233-adapter golden parity (`TestDSLV2MigrationGolden`).

### Batch 29: Wave 2A/2B/2D locators, places, events, sports, trails, changelog & ANS news twins (zero new primitives)

Batch 29 migrates **12 twin routes** across **9 Go entry points** (retiring **1,659 gross / 1,619 net Go lines** across `wave2a_extractors.go`, `wave2b_status_changelog_cms.go`, `wave2b_search_reviews_locators.go`, `wave2b_cycling.go`, `wave2d_sports_misc.go`, and `wave2d_local.go`, and making **6 more adapters 100% pure-data**: `dealer-locator-pack`, `strava-segments`, `eventbrite`, `google-places`, `foursquare-places`, and `yelp-fusion`) using existing P1–P35 primitives with **zero new engine code**:

- **`changelog_roadmap_json`** (`developer/changelog-roadmap-pack`, 1 twin route): root-array and `releases`/`updates`/`entries`/`items`/`changelogEntries`/`posts` envelopes with `isoPassThrough` + community date normalization and `urlSlugTitle` fallback.
- **`dealer_locator_pack`** (`commerce-social/dealer-locator-pack`, 1 twin route + `json:dealer_locator_pack` platform twin — adapter is now 100% pure-data): Bullseye (`ResultList` + `TotalResults`), Storepoint (`data.locations`), MetaLocator (root array / `Locations`), and Where2GetIt (`response.collection` / `collection` / `results.locations` / `results` / `locations`) with multi-casing coordinate key precedence (`lat` -> `latitude` -> `Latitude`, `lng` -> `lon` -> `longitude` -> `Longitude`), `(0, 0)` origin rejection, and 25-row offset pagination.
- **`trailforks_api_json`** (`commerce-social/trailforks-mtb-project`, 2 twin routes, retiring `formatWave2bCyclingJSONMode` and `normalizeRating1To5Wave2b`): `return` object, `data` object, and `data[]` array envelopes with `fallbackUnlessVars: [ isMulti ]` single-trail detail fallback for 1-element `data` arrays.
- **`arc_xp_ans`** (`commerce-social/arc-xp`, 1 twin route + `json:arc_xp_ans` platform twin + `arc_xp_html` `Fusion.globalContent` inline bridge): direct ANS documents and `globalContent`-wrapped envelopes with `header`, `quote`, `list`, and HTML `content_elements` rendering and `collectLinks` link harvesting.
- **`strava_segments_json`** (`commerce-social/strava-segments`, 1 twin route — adapter is now 100% pure-data): Strava API v3 segment metadata (`distance` `km (m)` scaling, grade/elevation formatting, generic-title rejection, and `rfc3339` / `isoDateTimeLocal` date normalization).
- **`eventbrite_json`** (`commerce-social/eventbrite`, 2 twin routes — adapter is now 100% pure-data): Eventbrite API v3 `events[]` search/organization lists (`pagination.object_count`) and single-event detail envelopes with `text` / `htmlToMd` name & description fallback and `is_free` `Free`/`Paid` lookup.
- **`google_places_json`** (`commerce-social/google-places`, 2 twin routes — adapter is now 100% pure-data): Google Places API (New) `places[]` search lists and `/v1/places/{id}` details with `places/` resource-name ID fallback and `regularOpeningHours.weekdayDescriptions` `Opening Hours` bullet block.
- **`foursquare_places_json`** (`commerce-social/foursquare-places`, 1 twin route — adapter is now 100% pure-data): Foursquare Places API v3 root-array place tips, `results[]` search lists, and `/v3/places/{id}` details (`0..10` rating scale and `distanceMeters`).
- **`yelp_fusion_json`** (`commerce-social/yelp-fusion`, 1 twin route — adapter is now 100% pure-data): Yelp Fusion API v3 `businesses[]` search, `reviews[]` list, and `/v3/businesses/{id}` profile (`location.display_address` array join with `address1, city, state, zip_code` fallback and `is_closed` `Closed`/`Open` status).
- **Differential mutation fuzzing (`internal/extract/dsl_v2_batch29_parity_test.go`):** 13,500 fixture-seeded JSON mutation trials across all 9 adapters against frozen copies of the deleted Go formatters, plus 16 new route-coverage fixtures and 242-adapter golden parity (`TestDSLV2MigrationGolden`).

### Batch 30: Wave 2D & Wave 2C housing, sports, labor, nutrition, clinical, fuel-economy, oceanographic & parks twins (zero new primitives)

Batch 30 migrates **16 twin routes** across **10 Go entry points** in **9 adapters** (retiring **2,091 gross / 2,062 net Go lines** across `wave2d_local.go`, `wave2d_sports_misc.go`, `wave2c_econ.go`, `wave2c_health_transport.go`, and `wave2c_science.go`, and making **6 more adapters 100% pure-data**: `bls`, `usda-nass-fdc`, `rxnorm-rxnav`, `epa-fueleconomy`, `noaa-tides-currents`, and `nps`, lifting pure-data-only adapters from 173 to 179 and twin pure-data share to **499 / 696 = 71.70%**; combined pure-data routes **631 → 647 / 1,121 = 57.72%**, Go entry points **414 → 404**) using existing P1–P35 primitives with **zero new engine code**:

- **`ticketmaster_json`** (`commerce-social/ticketmaster-discovery`, 2 twin routes): ordered `_embedded.events` / `_embedded.venues` / `_embedded.attractions` sub-variant dispatch with nested `defaults` section sharing, `page.totalElements` offset pagination, multi-currency price range normalization, and single-event detail fallback.
- **`hud_user_json` & `fhfa_hpi_json`** (`public-records/hud-fhfa`, 2 twin routes): HUD User `listStates` root array, `data.basicdata[]` / `data[]` Fair Market Rent county/metro tables (`unnest` parent-area title fallback), single-area FMR `Efficiency`/`fmr_0`..`Four-Bedroom`/`fmr_4` summaries, and FHFA House Price Index root-array / `data[]` observations (`indexNsa`, `indexSa`).
- **`mlb_statsapi_json`** (`commerce-social/mlb-statsapi`, 1 twin route, 5 API shapes): MLB Stats API v1 `dates[].games[]` schedules (`unnest` parent `date` fallback), `teams[]` directory, `innings[]` + `teams.away`/`home` game linescores, `records[].teamRecords[]` division standings (`unnest` parent `division.name`), and `people[]` player rosters.
- **`bls_json`** (`public-records/bls`, 2 twin routes — adapter is now 100% pure-data): BLS Public Data API v1 & v2 `Results.series[].data[]` multi-series flattening (`unnest` with `keepParent` `seriesID`), `each` series-ID backtick summary and catalog metadata bullets, and `latest: true` typed boolean records.
- **`usda_fdc_json`** (`research-health/usda-nass-fdc`, 2 twin routes — adapter is now 100% pure-data): USDA FoodData Central `/fdc/v1/foods/list` root array, `/fdc/v1/foods/search` `foods[]` (`totalHits` + `query`/`q` parameter title), and `/fdc/v1/food/{fdcId}` nutrient breakdowns with zero-nutrient single-food summary fallback.
- **`rxnorm_json`** (`research-health/rxnorm-rxnav`, 1 twin route — adapter is now 100% pure-data): NLM RxNav `/REST/rxcui/{id}/properties.json`, `idGroup.rxnormId[]` scalar concept lookups (`scalarRows`), `drugGroup.conceptGroup[].conceptProperties[]` (`unnest` parent `tty` fallback and 25-link cap), and `approximateGroup.candidate[]` matches.
- **`fueleconomy_json`** (`public-records/epa-fueleconomy`, 1 twin route — adapter is now 100% pure-data): DOE/EPA FuelEconomy.gov `menuItem` single-object-or-array menu options (`asArray: true`) and `/ws/rest/vehicle/{id}` MPG/MPGe, range, and tailpipe CO2 profiles (`1950..2030` year validation and integer rounding).
- **`noaa_tides_json`** (`research-health/noaa-tides-currents`, 3 twin routes — adapter is now 100% pure-data): NOAA CO-OPS Metadata API `stations[]` (4-decimal `lat, lon` pair validation) and DataGetter `data[]` water levels vs `predictions[]` tide predictions.
- **`nps_json`** (`public-records/nps`, 2 twin routes — adapter is now 100% pure-data): National Park Service v1 `data[]` parks/alerts/campgrounds with `<= 3`-item record description gate, `== 1`-item `## Description` markdown section, and `latitude`/`longitude` + `latLong` regex coordinate pair fallback.
- **Differential mutation fuzzing (`internal/extract/dsl_v2_batch30_parity_test.go`):** 15,000 fixture-seeded JSON mutation trials across all 10 migrated modes against frozen copies of the deleted Go formatters, plus 23 new route/shape fixtures and 247-case golden parity (`TestDSLV2MigrationGolden`).

### Batch 35: Delimited header order & `skippedRows`, `listStyle`, `preserveNewlines`, and `eachEntries`

Batch 35 extends four existing primitives with minimal, data-driven options (locked across Go `internal/extract/dsl`, `internal/extract/dsl_v2_runtime.go`, and the hub compiler `hub/scripts/adapter-schema-and-docs.mjs` via shared validation case tables, unit/property tests, and `FuzzBatch35MultilineRecordStringInvariants`), lifts 10 pre-P35 duplicate multi-route manifests to top-level `dslV2` to reclaim ~235 KB of `R8-H7-2` manifest-set budget, and migrates **21 twin routes** across **12 Go entry points** (`fpds_atom_xml`, `public_share_csv`, `usgs_water_rdb`, `fhfa_hpi_csv`, `dailymed_spl_xml`, `ifixit_json`, `threads_api_json`, `lemmy_json`, `openstreetmap_json`, `weather_gov_json`, `nhl_api_json`, and `shopify_storefront_graphql_json`):

- **`source.delimited` header column order & `skippedRows` (P7 + P11):** `readDelimitedSource` records the CSV/TSV header column order on `stage1Result` so `autoColumns: { from: firstRowKeys, order: document }` and `kvTable` preserve CSV/TSV header order even after `filter`/`sort`/`dedupe`, and exposes `skippedRows` (`[]any` of joined `skipRows` lines) on the root object so post-header format-specifier rows (such as USGS RDB `5s\t15s`) can be validated by `guard` / `vars`.
- **`SectionSpec.listStyle` (`""` | `"bullet"` | `"ordered"` | `"none"`, P20):** requires `itemTemplate` (shared table `listing_primitives_validation_cases.json`). `""` preserves legacy `## Heading\n- item`; `"bullet"` renders `- item`, `"ordered"` renders `1. item` (1-based emitted ordinal, reset per `groupBy` group), and `"none"` omits the list marker prefix, all with CommonMark `## Heading\n\n` spacing when `heading` is set.
- **`RecordTypeSpec.preserveNewlines` (`bool`, P1):** valid on `string` `recordTypes` entries (top-level or `type: objects` sub-fields; shared table `record_objects_validation_cases.json`). Preserves `\n` line breaks through Stage 3 while still enforcing `MaxScalarOutputBytes`, UTF-8 validity, invisible-character stripping, `<` escaping, executable-URI rejection, and unsafe Markdown link neutralization (`enforceMultilineRecordStringInvariants`).
- **`VarSpec.eachEntries` (`bool`, P4):** requires `each`. Iterates sorted keys of a selected JSON object (`<= MaxCollectionItems`) as `{ _key, _value }` elements (unlocking sorted `key=value` map summaries such as OpenStreetMap Overpass `tags` maps).
- **Differential mutation fuzzing (`internal/extract/dsl_v2_batch35_parity_test.go`):** 18,000 differential JSON, CSV/RDB, and XML mutation trials across all 12 migrated modes against frozen copies of the deleted Go formatters, plus 21 new route/shape fixtures and golden parity (`TestDSLV2MigrationGolden`). Remaining intentional `public_share_csv` cleanups: `dslV2` single-escapes `|` in Markdown tables and keeps raw `|` in JSON records (fixing legacy double-escaping) and uses P11's standard `col<0-based>` unnamed CSV header fallback.

### Batch 36: `parseJsonFields`, `tupleRows`, delimited `disableQuotes`/`nullValues`, `autoColumns.labelField`, and `recordTypes` `paths`/`steps`/`unwrapField`/`unlessField`

Batch 36 extends five existing Stage 1–3 primitives with general, bounded data-driven options (mirrored 1-for-1 across Go `internal/extract/dsl`, `internal/extract/dsl_v2_runtime.go`, and `hub/scripts/adapter-schema-and-docs.mjs`, pinned by unit/property/fuzz and shared validator parity tests), lifts 15 pre-P35 duplicate multi-route `dslV2` manifests to top-level `dsl: 2` + `dslV2:` to reclaim ~101 KB of `R8-H7-2` manifest-set budget, and migrates **22 twin routes** across **13 Go entry points** (`dkan_datastore_json`, `dkan_metastore_json`, `rdap_json`, `rdap_bootstrap_json`, `census_json`, `nasdaq_data_link_json`, `laserfiche_folder_json`, `finra_brokercheck_json`, `imdb_datasets_tsv`, `state_legislatures_json`, `hathitrust_json`, `runsignup_json`, and `bikereg_json`):

- **`source.json.parseJsonFields` (`[]ParseJSONFieldSpec`, `<= 4`):** decodes bounded JSON-in-string fields (`<= 256 KiB`, depth `<= 16`, keys `<= 4,096`) at plain root dot-paths into named `intoField` slots on the Stage 1 root object (unlocking double-encoded search envelopes such as FINRA BrokerCheck `_source.content`).
- **`source.delimited` raw-TSV options (`disableQuotes`, `skipShortRows`, `nullValues`, P11):** `disableQuotes: true` reads physical lines split on `sep` without RFC 4180 quote state (for bulk TSVs like IMDb `title.basics.tsv` containing literal unescaped `"`), `skipShortRows: true` skips rows shorter than the header, and `nullValues` (`1..8` tokens of `1..16` bytes, e.g. `\N`) blanks sentinel values after blank-row filtering.
- **`collections.*.tupleRows` (`*TupleRowsSpec`, P6 + P7):** projects 2D positional tuple arrays (`[[v0, v1, ...], ...]`) into row objects keyed by `col0`/`col1` (RDAP bootstrap), by row 0 (`headerFromFirstRow: true`, US Census API), or by `columnsPath` (Nasdaq Data Link `dataset.column_names` / `datatable.columns[*].name`), propagating tuple column order into `autoColumns: { from: firstRowKeys, order: document }`; or zips an object row's positional `tupleField` array against `columnsPath` into `intoField` (Laserfiche `data.results[*].data` + `data.colTypes[*].name`).
- **`autoColumns.labelField` & `records.keepEmptyValues` (P7):** `labelField` reads a plain sub-field (such as `description`) from object entries of a `labelsPath` map (with wildcard `.*.` map merge across sibling schema objects, unlocking DKAN datastore `schema.*.fields`); `keepEmptyValues: true` keeps `""` on keys present in a row while omitting keys absent from a ragged row.
- **`RecordTypeSpec` `paths`, `steps`, `unwrapField`, and `unlessField` (P1):** `paths` (`<= 8`) tries fallback dot-paths in order; `steps` (`<= 8`, scalar fields only) runs bounded Stage 2 scalar pipelines before coercion; `unwrapField` (`type: objects`) unwraps `el[unwrapField]` object envelopes (DKAN `distribution[*].data`); `unlessField` (`type: objects` sub-fields) omits a fallback sub-field when a preferred sibling sub-field already coerced to a value.

### Batch 37: `unnest.includeParent`, `stopWhere`, `keepLast`, `recordTypes` `type: map` (`inline`), `op: treeText`, XML `ancestorFields`, delimited preamble headers, and `cleanPreset: html_document`

Batch 37 extends six Stage 1–3 primitives with general, bounded data-driven options (mirrored 1-for-1 across Go `internal/extract/dsl`, `internal/extract/dsl_v2_runtime.go`, and `hub/scripts/adapter-schema-and-docs.mjs`, pinned by `batch37_validation_cases.json` plus unit/fuzz tests), lifts 27 pre-P35 duplicate multi-route `dslV2` manifests to top-level `dsl: 2` + `dslV2:` (~136 KB saved), and migrates **23 twin routes** across **12 Go entry points** (`html_document`, `jira_public_json`, `hubspot_hubdb_json`, `ffiec_cdr_json`, `boarddocs_text`, `nostr_relay_json`, `ecfr_api_json`, `loc_gov_json`, `chronicling_america_json`, `nuget_registration`, `kml_placemarks`, and `fed_h15_csv`):

- **`collections.*.unnest[*].includeParent`, `collections.*.stopWhere` & `collections.*.keepLast` (P6):** `includeParent: true` emits a shallow copy of each parent row (with `childPath` omitted) before its unnested child rows for bounded pre-order DFS tree flattening (eCFR title/chapter/part/section hierarchies); `stopWhere` (`*ConditionSpec`) slices rows strictly before the first matching row (NuGet prereleases newer than the selected stable leaf); `keepLast: true` (requires `limit > 0`) keeps the trailing `limit` rows in original order (chronological CSV series).
- **`RecordTypeSpec` `type: "map"` & `inline` (P1):** coerces dynamic key-value maps (object or `keyField` entry-object array, `mergePaths`, `valuePaths`, `excludeKeys`, `maxItems` `1..64`, per-value `steps`, recursive Stage 3 sanitization), with top-level `inline: true` merging coerced keys directly into the emitted record (HubDB `values`, KML `extendedData`, FFIEC dynamic records, and multi-series Fed H.15 observations).
- **`op: "treeText"` scalar step:** bounded recursive rich-text AST text flattener (`textKey` default `"text"`, `childrenKey` default `"content"`, `sep` default `" "`, `maxDepth` `1..12` default `8`, capped at `512` visited nodes; Jira v3 ADF + plain string pass-through).
- **`source.xml.tree.select.<name>.ancestorFields` (P12):** copies up to `4` `{ tag, field }` scalar values from nearest enclosing `tag` ancestors onto selected XML tree nodes (KML `<Folder><name>` inheritance).
- **`source.delimited` preamble headers & `minNonEmptyCells` (`headerFirstCell`, `preambleField`, `headerFallbackKeys`, `minNonEmptyCells`, P11):** scans up to `16` preamble metadata rows before the data header row, capturing key-column vectors into `rootObj[preambleField]`, resolving blank column headers from `headerFallbackKeys`, and skipping sparse rows with fewer than `minNonEmptyCells` (`0..64`) non-empty trimmed cells (Federal Reserve H.15 CSV).
- **`source.html.cleanPreset: "html_document"`:** wires main-content HTML twin document extraction (`ExtractHTMLDocumentFull`) with `emit.titleTemplate` fallback (`eur-lex`, `ietf-rfc`, `us-cfr-govinfo`).

### Batch 38: `{origin}` built-in var, `recordTypes` `template`/`defaultEmpty`/`firstOnly`/`whenVar`/`itemVars`, `pagination.nextCursorVar` & `pageInfo`, `treeText` `mode: "editorjs"`, and `plainField` `mode: "escapeMarkdown"`

Batch 38 extends five existing Stage 2–3 primitives with general, bounded data-driven options (mirrored 1-for-1 across Go `internal/extract/dsl`, `internal/extract/dsl_v2_runtime.go`, and `hub/scripts/adapter-schema-and-docs.mjs`, pinned by `batch38_validation_cases.json` plus unit and fuzz tests), lifts 3 remaining pre-P35 duplicate multi-route `dslV2` manifests (`stockist`, `ukg-paylocity-dover`, `cpsc-ebike-incidents`) to top-level `dsl: 2` + `dslV2:`, and migrates **21 `commerceMode` twin routes** across **11 Go entry points** (`bigcommerce_sitemap`, `hcl_wcs_product`, `vtex_product`, `sap_occ_product`, `oracle_commerce_product`, `lightspeed_ecom_json`, `ecwid_v3_json`, `big_cartel_json`, `medusa_product`, `saleor_graphql`, and `prestashop_quickview`):

- **`{origin}` built-in template variable:** `dsl.Execute` binds lowercased `scheme://host` from `Input.URL` alongside `{requestUrl}` and `{host}` when not shadowed by an explicit route param or Stage 2 var.
- **`RecordTypeSpec` `template`, `defaultEmpty`, `firstOnly`, `whenVar`, and `itemVars` (P1):**
  - `template` (`<= 256` bytes, scalar/array fields): expands a plain `{var}` template as the sole source or fallback after `path`/`paths` miss (including inside `type: objects` sub-fields, where element keys and `itemVars` shadow outer vars).
  - `defaultEmpty: true` (`string` | `array` | `objects` | `map`, mutually exclusive with `keepEmpty`, `omitEmpty`, `preserveNewlines`, and `inline`): emits the type's empty JSON value (`""`, `[]`, `{}`) when no valid value survives coercion or Stage 3 sanitization.
  - `firstOnly: true` (`type: objects` sub-fields only): evaluates the sub-field only on the first kept object element (`idx == 0`, e.g., primary product thumbnail fallback on `variants[0].image`).
  - `whenVar` & `itemVars` (`type: objects` only, `<= 16` element-local Stage 2 vars): evaluates element-local vars lazily per object element (using the same page-scope and `each` depth bounds as P28 `eachVars`), skips object elements where `whenVar` resolves empty, and exposes element-local vars to sub-field `template`s and steps.
- **`pagination.nextCursorVar` & `pagination.pageInfo` (`*PagePaginationSpec`):** `nextCursorVar` (`1..64` chars, mutually exclusive with `nextCursorPath`) sets `doc.NextCursor` from a Stage 2 var (and binds `{_nextCursor}` for `footerItalicTemplate`) when `doc.Truncated` is true; `pageInfo` (`pageVar`, `limit` `0..2000` or `limitVar`, `nextUrlVar`, `onlyWhenTruncated`, disallowed with `totalOnly`/`omitTruncated`) emits `doc.Pagination` (`{ page, returned, limit?, hasMore, nextUrl? }`) sanitized through `isSafePublicHTTPSURL`.
- **`op: "treeText"` `mode: "editorjs"`:** flattens Editor.js `{"blocks":[{"type":"paragraph"|"list","data":{"text":...,"items":[...]}}]}` JSON strings or objects into newline-joined paragraphs and `- item` bullets (`<= 512` visited nodes, sanitized via `plainField` `escapeMarkdown`), falling back to `HTMLToMarkdown` on HTML strings or `plainField` `escapeMarkdown` (`2000`) on plain text (Saleor GraphQL descriptions).
- **`op: "plainField"` `mode: "escapeMarkdown"` (P29):** non-destructively sanitizes single-line untrusted text (strips ANSI CSI + invisible runes, collapses whitespace, slices to `maxChars` `1..32000` UTF-16 code units, HTML-escapes `&`/`<`/`>`, neutralizes dangerous inline link schemes, and backslash-escapes unescaped `[`, `]`, `*`, `_`, `~`, `` ` ``, `#`) and marks the var composed so Stage 3 templates preserve the escaped characters without double-escaping.

### Batch 39: `{twinFetchUrl}` & `op: "urlQuery"`, `guard.rejectStrictJsonError`, `source.json.resolveRefs`, `collections[].treeWalk` & `join`, `selectAll` `dlKv`/`cssAllAttr`, and `htmlToMd.publicHttpsImagesOnly`

Batch 39 adds the final general Stage 1–2 relational, URL-query, recursive-tree, and scoped-DOM primitives needed to complete 100% of migratable Twin/API routes (`684 / 696` = `98.28%` pure-data twin routes, retiring `commerceMode` completely to `0` remaining Go entry points across `shopify`, `used-bikes-shopify`, `woocommerce`, `spree-solidus`, `web-compat-data`, `aem`, and `icims`), and reclaims ~200 KiB of `validate_manifest_set` JSON AST budget by replacing duplicated 35-line REST error-envelope `rejectWhen` blocks with `guard.rejectStrictJsonError: true`:

- **`{twinFetchUrl}` built-in template variable, `op: "urlQuery"` (`mode: "get" | "set" | "delete"`) & `urlEncode` `mode: "component"`:** `dsl.Input.FetchURL` binds `{twinFetchUrl}` when a twin route upgrades or rewrites the request URL (`shopify_catalog_page`, `woocommerce_catalog_page`); `urlQuery` reads (`mode: "get"`, `key`, `default`), sets (`mode: "set"`, `map` `1..16` template values, optional `ifAbsent: true`), or deletes (`mode: "delete"`, `values` `1..16` keys) URL query parameters via `net/url`; and `urlEncode`/`urlDecode` adds `mode: "component"` (ECMA-262 `encodeURIComponent`).
- **`guard.rejectStrictJsonError: true`:** O(1) strict REST API error-envelope guard (`success == false`, truthy/non-empty `error`/`errors`/`errorMessages`/`error_message`/`errorMessage`/`errorCode`/`error-code`/`error_description`/`developer-message`/`fault`/`exception`, numeric status/code `>= 400`, or `code` starting with `rest_`) that rejects even when sibling payload fields exist.
- **`source.json.resolveRefs` (`<= 4` `ResolveRefSpec` entries):** Stage 1 foreign-key hydration indexing an object pool at `poolPath` (root) or `poolField` (per `scopePaths` object, optional `poolWhere` filter) by `poolKeyFields` (`1..4` scalar paths) or reverse array `poolArrayKeyField` (e.g. `variant_ids[]`), writing matched pool entries either into `scopeObj[intoField]` (`spree-solidus` JSON:API `included[]`) or onto each ref object at `refObj[targetIntoField]` (`shopify` variant images).
- **`collections[].treeWalk` & `collections[].join`:** `treeWalk` flattens bounded recursive JSON object trees (`rootPaths`, `maxDepth <= 16` default `12`, `maxNodes <= 2000` default `250`, `includeRoot`, `childrenKey`, `orderKey`, `walkObjectFields`, `skipKeys`, `skipKeyPrefixes`, `requireKey`) into rows annotated with `_key`, `_path`, and `_depth` (`aem_model` Sling `:items`/`:itemsOrder`/`.infinity.json` and MDN `@mdn/browser-compat-data` `__compat`); `join` left-joins a collection against another declared `fromCollection` (participating in `CollectionDependencies` topological order and cycle checks) by `keyField` / `foreignField` with optional RE2 `keyPattern` capture into `intoField` (`icims` anchor-to-card join).
- **`selectAll.fields[*].dlKv` & `cssAllAttr`, and `htmlToMd.publicHttpsImagesOnly`:** `dlKv` parses `<dl>/<dt>/<dd>` pairs scoped to each `selectAll` element into a `map[string]any`; `cssAllAttr` extracts an attribute across up to `500` matching descendants as a `[]any` list (or `join`-separated string); `publicHttpsImagesOnly: true` on `op: "htmlToMd"` (mutually exclusive with `noImages`) strips non-public-HTTPS Markdown image tags while keeping public `https://` / `//` assets.

### Batch 40: P35 `htmlRoutes[]` shared-spec inheritance, `guard.rejectWafProbe`, `op: "rejectNegativeTitle"` & `op: "cleanCompositeTitle"`, `selectAll.excludeCss` / `withinCss`, and wildcard `jsonLd`

Batch 40 transitions the migration into the `htmlRoutes` cohort (`22` `htmlMode` entry points across `icims` + `wave2c_ip_archives.go`, `wave2c_law.go`, `wave2c_money.go`, and `wave2c_econ.go`) while reclaiming >250 KiB of `validate_manifest_set` JSON AST budget:

- **P35 `htmlRoutes[]` inheritance (`internal/extract/shared_route_spec.go`, `hub/scripts/compile-manifests.mjs`):** `manifestSharesRouteDSLV2` now covers `routes[]` and/or `htmlRoutes[]`; any `htmlRoutes[]` entry with `mode: "dsl_v2"` and omitted `dslV2` inherits top-level `dslV2` (`htmlRouteInheritsSharedDSLV2`), validates once, and round-trips unresolved via `SharedRouteDSLV2AsAuthored`.
- **`guard.rejectWafProbe: true`, `op: "rejectNegativeTitle"` & `op: "cleanCompositeTitle"` (`internal/extract/dsl/batch40_primitives.go`):** `rejectWafProbe` checks the 18-needle Cloudflare/Akamai/Incapsula/maintenance 64 KiB lowercased probe in O(n); `rejectNegativeTitle` blanks titles matching standard HTTP error, challenge, maintenance, error-separator, or optional `values` (`<= 32` entries of `<= 128` B) generic titles; `cleanCompositeTitle` splits composite page titles (` : `, ` | `, ` - `/` – `/` — `), drops bare generic shell words + optional `values`, and rejoins surviving segments with `" — "` (`maxChars` default `256`).
- **`source.html.selectAll.<name>.excludeCss` & `withinCss`, `source.html.jsonLd.<name>.types: ["*"]` & dotted `humanDate`:** `withinCss` (`1..256` B CSS selector) scopes `selectAll` to the first matching container element; `excludeCss` (`1..16` CSS selectors of `1..256` B) prunes site-chrome subtrees during `selectAll` before `maxItems` counting; `types: ["*"]` matches every visited JSON-LD object node; and `DateLayoutTable.humanDate` accepts `"Jan. 2, 2006"`.

### Batch 41: `source.html.tables.<name>.allTables` & `slidingPairs` for multi-table and spacer-cell KV HTML pages

Batch 41 migrates `23` `htmlMode` entry points retiring `4` entire Wave 2C / Wave 2D Go extractor files (`wave2c_health_transport.go`, `wave2c_science.go`, `wave2d_media_video.go`, `wave2d_local.go`):

- **`source.html.tables.<name>.allTables` & `slidingPairs` (`internal/extract/dsl/batch41_primitives.go`, `readers_html.go`):** `allTables: true` walks up to `100` matching `<table>` elements in document order up to `maxRows` total rows instead of stopping at `doc.first(css)`; `slidingPairs: true` (restricted to `mode: "kv"`) advances `c++` across row cells instead of `c += 2`, matching key-value pairs separated or preceded by empty spacer cells (`fmcsa-safer`, `county-assessor`, and multi-table government portals). Also supported identically on `source.json.htmlFragments[].tables.<name>`.

- **`withinFirst`, `minRows`, `nth` on `source.html.tables.<name>`:** `withinFirst` (at most `12` selectors) limits the search to the first container that exists, in list order. Use it instead of `css: "main table, table"`, which means "either, in document order" and lets a layout table above `<main>` win. `minRows` (`0..10`) skips layout stubs, and `nth` (`1..10`, not with `allTables`) reads the Nth remaining table, so a page with several spec tables gets one section per table. With `allTables`, `minCols` drops narrow rows one by one.
- **`vars.<name>.mainContentMd: true`:** the page's main content as Markdown without images, through the same main-content extraction the generic path uses. Use it instead of `cssHtmlToMd: [main, article, body]`, whose `body` fallback keeps the menus of pages that have neither `<main>` nor `<article>`.
- **`format: plain_text` with `sections[].textVar`:** keeps line breaks (so `join: "\n\n"` yields separate paragraphs) and escapes each line. Without it, a plain section text is flattened to one line.
- **`guard.rejectWafProbe` on content pages:** on pages of `16` KiB or more, maintenance wording counts only inside `<title>`, and Imperva's embedded script doesn't count at all. A banner about one unavailable feature must not reject the page.

### Batch 42: `recordTypes[*]` `type: object`, `source.html.jsObjects.<name>.allowArray`, `collections[].treeWalk.walkArrays`, and `collections[].splitSep`

Batch 42 migrates all `28` remaining Wave 2D `htmlMode` entry points, retiring `100%` of Wave 2C and Wave 2D across the repo (`wave2d_dev.go`, `wave2d_sports_misc.go`, `wave2d_retail.go`, `wave2d_jobs.go`):

- **`recordTypes[*]` `type: "object"` (`internal/extract/dsl/records_typed.go`):** singular counterpart to P1 `type: "objects"`, coercing an object (or first kept object element of an array, or `path: "."` on the active row/root scope) into a single sanitized `map[string]any` sub-object typed by `fields` (`1..32` sub-fields, depth `<= 2`, supporting `unwrapField`, `whenVar`, `itemVars`, `defaultEmpty`, and `keepEmpty`; `maxItems` and `sep` are rejected).
- **`source.html.jsObjects.<name>.allowArray: true` (`internal/extract/dsl/script_state.go`):** extends P26 `jsObjects` so a locator accepts bracket-balanced JSON arrays `[...]` (`[]any`) as well as brace-balanced objects `{...}` (`map[string]any`), bounded by `maxBytes <= 1,500,000` and `maxDepth <= 64` (`JotForm.paymentExtrasOnTheFly([...])` and embedded JS widget call-argument arrays).
- **`collections[].treeWalk.walkArrays: true` (`internal/extract/dsl/batch39_primitives.go`):** requires `walkObjectFields: true`; descends through array-valued properties (and nested arrays / array-valued `rootPaths`) under the same `maxDepth` and `maxNodes` bounds, visiting embedded object nodes at `path[i]` (Next.js / tRPC / React Query dehydrated state arrays).
- **`collections[].splitSep` (`internal/extract/dsl/collections.go`):** extends P9 `scalarRows: true` (`1..16` bytes) so a delimited string scalar at `arrayPath` / `arrayPaths` (such as `\n`-separated slide transcripts) splits into non-blank `{"_value": part}` rows (`<= MaxCollectionItems`) while array values continue through `rowsFromArrayWithScalars`.
- **`ConditionSpec.fields` (`internal/extract/dsl/conditions.go`):** extends P3 `ConditionSpec` with a `1..16`-path multi-field OR shorthand (`fields: [...]`, mutually exclusive with `field` and `var`), eliminating repetitive multi-leaf `any` blocks across `rejectWhen`, `filter`, and variant predicates.

### Batch 44: `autoColumns.records.keys: "headers" | "headersSnake"` + `col0Key`, `source.html.tables.<name>.minCols` & `rowHrefField`, `jsObjects.locate[].maxOccurrences`, and `guard.gateChallengePlatform`

Batch 44 migrates `26` Wave 3 `htmlMode` entry points (`27` `htmlRoutes`) across `wave3_regulators.go`, `wave3_gov.go`, `wave3_finance.go`, and `wave3_security_intel.go`, retiring `100%` of Go HTML extractors from all four files:

- **`autoColumns.records.keys: "headers" | "headersSnake"` & `col0Key` (`internal/extract/dsl/auto_columns.go`):** extends P7 `AutoColumnsRecordsSpec` so `from: "headerRow"` (and labeled `autoColumns`) sections can key emitted records by resolved plain column headers (`keys: "headers"`, used by Federal Reserve H.15, MSRB EMMA, FFIEC CDR) or normalized lowercase underscore header identifiers with `col1..colN` fallback (`keys: "headersSnake"`, used by OSHA, NLRB, FCC ECFS/ULS, FERC/NRC, Oversight.gov). Optional `col0Key` (`1..64`-char ASCII identifier, restricted to `keys: "headers" | "headersSnake"`) names column 0's record key (e.g. `"instrument"`).
- **`source.html.tables.<name>.minCols` & `rowHrefField` (`internal/extract/dsl/readers_html.go`, `batch41_primitives.go`):** `minCols` (`0..32`, `mode != "kv"`) skips 1-column layout tables whose first/header row has fewer than `minCols` cells; `rowHrefField` (`1..64`-char ASCII identifier, `mode != "kv"`) captures the first non-anchor `<a href>` with non-empty text inside each `<tr>` onto `rowMap[rowHrefField]` so `section.itemVars` can resolve it with `op: "resolveUrl"` into `recordFields` and `collectLinkVars`. Also supported identically on `source.json.htmlFragments[].tables.<name>`.
- **`sections[].tableSeparator: "compactTrailingSpace"` (`internal/extract/dsl/emitter.go`):** renders `|---|---| ` table divider rows matching legacy Wave 3 compact separator output where required for byte parity.
- **`source.html.jsObjects.<name>.locate[].maxOccurrences` (`internal/extract/dsl/script_state.go`):** extends P26 `JSObjectLocator` (`0..8`, `0..32` since batch 54, default `1`) so pages that guard-initialize a global before populating it (e.g. `window.gon = window.gon || {}; window.gon.k = "x"; window.gon = {...}`) can scan up to `maxOccurrences` anchor hits, preferring the first non-empty object/array over an empty `{}`/`[]` initializer while preserving default single-occurrence P26 semantics when omitted.
- **`guard.gateChallengePlatform` (`internal/extract/dsl/batch40_primitives.go`):** opt-in boolean paired with `guard.rejectWafProbe` that exempts passive `/cdn-cgi/challenge-platform/` script embeds on `>= 16 KiB` content pages (matching `waveCommonHasNegativeShell`'s `GateChallengePlatform`) while keeping default `rejectWafProbe` strict at all sizes.

### Batch 45: `source.html.selectAll.<name>.parentHeading`, `source.html.nuxtData`, `sections[].groupBy.compactHeading`, and `autoColumns.defaultFirstHeader`

Batch 45 migrates `33` Wave 3 `htmlMode` entry points (`33` `htmlRoutes`) across `wave3_resale.go`, `wave3_prop_rest_ir.go`, `wave3_cycling_oems.go`, `wave3_edu.go`, and `wave3_cycling_components.go`, retiring `100%` of Go HTML extractors from all five files:

- **`guard.rejectShellProbe` (`internal/extract/dsl/batch40_primitives.go`):** a list of 64 KiB-probe needles that reject only when the probe also has no rich-body marker (`ProbeHasRichBody`: JSON-LD, `<h1`, `<article`, `<table`, `__next_data__`, `__nuxt`). It is the conditional empty app-shell check that legacy `waveNegativeShellOpts.ExtraSPAShellMarkers` performed (e.g. a bare `salesforce/aura` Experience Cloud shell), where the unconditional `rejectAnyProbe` would also reject real content pages that embed the same marker.
- **`source.html.selectAll.<name>.parentHeading` (`internal/extract/dsl/readers_html.go`, `batch40_primitives.go`):** `{ parentCss, headingCss, intoField }` pre-selects up to `MaxSelectAllItems` (`500`) container elements matching `parentCss` (`1..256` B), reads each container's trimmed `headingCss` (`1..256` B) text, and walks each matched item's DOM ancestor chain to attach the nearest matching ancestor's heading under `intoField` (`1..64`-char ASCII identifier, disjoint from `fields`). Also supported identically on `source.json.htmlFragments[].selectAll.<name>`.
  - Without `parentCss` (batch 51) the heading is the last `headingCss` element before the item in document order, found in one walk of the tree.
- **`source.html.selectAll.<name>.labelField` (batch 51, `internal/extract/dsl/readers_html.go`):** matched elements with the same parent are taken two at a time. The first one's trimmed text goes into this field (`1..64`-char ASCII identifier, disjoint from `fields` and `intoField`), the item is the second one, an element without a partner is dropped.
- **`source.html.nuxtData.<name>` (`internal/extract/dsl/script_state.go`, `readers_html.go`):** `{ scriptId?, maxBytes?, maxObjects? }` (`<= 4` named entries, `scriptId` default `"__NUXT_DATA__"`, `maxBytes <= 1,500,000`, `maxObjects` `0..200` default `60`) decodes Nuxt 3 / `devalue` flat-indexed JSON arrays inside `<script id="...">` alongside HTML DOM/meta/JSON-LD in a single `source.kind: "html"` pass, unwrapping `["Reactive"|"ShallowReactive"|"Ref"|"ShallowRef"|"EmptyRef", idx]` tuples and resolving object/array integer reference indices up to depth `4` without re-dereferencing resolved numeric primitives.
- **`sections[].groupBy.compactHeading: true` (`internal/extract/dsl/emitter.go`):** separates `### <group>` headings and grouped items by `\n` instead of `\n\n` (and omits `### ` when the resolved group label is empty).
- **`autoColumns.defaultFirstHeader` (`internal/extract/dsl/auto_columns.go`):** (`<= 32` chars, `from: "headerRow"` only, matching `tupleRows.defaultFirstHeader`) labels column 0 when its header cell is blank (e.g. `<th>&nbsp;</th>` -> `"Metric"`), while `headerFallback` continues to label blank columns `1..N`. `CheckWAFProbeOpts(..., true)` also mirrors `waveCommonHasNegativeShell`'s `hasRealBody` check (`application/ld+json`, `<h1`, `<article`, `<table`, `__next_data__`, `__nuxt`) for `< 16 KiB` pages carrying passive Cloudflare script tags.
- **`valuesVar` on `op: "rejectNegativeTitle"` / `op: "cleanCompositeTitle"` (`internal/extract/dsl/batch40_primitives.go`):** names a var (`1..64`-char ASCII identifier) whose non-blank, trimmed lines (`<= 128` B each) are appended to the step's `values`, capped at `32` entries in all. Several title candidates (`<title>`, `og:title`, `<h1>`) can then share one generic-title list, typically a `defaults` `literal` var, instead of repeating it per step; signed packs count that list once per branch rather than once per step (used-bikes-shopify). Rejected on any other op.

### Batch 46: `jsonLd` `exactTypes` / `nested` / `resolveRefs`, `guard.rejectSmallPage`, `resolveUrl` `mode: encode`, and `plainField` `mode: richMarkdown`

Batch 46 migrates five universal Schema.org HTML modes (`schema_vehicle_html`, `schema_dataset_html`, `schema_medical_html`, `schema_event_html`, `schema_localbusiness_html`) from `wave3_schema.go` and `round2_platforms_schema.go`:

- **`source.html.jsonLd.<name>` `exactTypes`, `nested`, `resolveRefs` (`internal/extract/dsl/jsonld_graph.go`):** see P25.
- **`guard.rejectSmallPage` (`internal/extract/dsl/small_page_guard.go`):** up to 4 rules `{ maxBytes, anyOf, unlessAny? }` (`maxBytes` `1..65536`, ≤ 16 ASCII texts of ≤ 128 chars per list). A page under `maxBytes` with an `anyOf` text and no `unlessAny` text is refused. Outage wording marks a short page, but is ordinary prose in a long article.
- **`op: resolveUrl` `mode: encode`:** percent-encodes spaces, parentheses and brackets, and returns an `http` link to the page's own host (no port) as `https`. The result still passes the public-URL gate.
- **`op: plainField` `mode: richMarkdown`:** the multi-line form of `plainField`. HTML becomes Markdown and line breaks stay; raw HTML and unsafe links are neutralized.
- **`sections[].columns[].keepLink: true`:** accepted but no longer needed. The 180-character cell limit counts a link by its label in every cell, so a long target is never cut into a broken link.

`internal/extract/dsl_v2_batch46_parity_test.go` compares the specs with a frozen copy of the Go: every stress value in every field, each challenge marker and size limit, and random edits. The intended differences are listed at the top of `dsl_v2_batch46_frozen_test.go`.

Two schema.org modes stayed in Go until batch 52: `schema_recipe_html` and `schema_software_app_html`. `schema_faq_howto_html` moved in batch 54.

### Batch 47: `guard.allowMountShell`

Batch 47 migrates twelve HTML modes of media, social and developer sites: `tmdb_html`, `discogs_html`, `podcast_index_html`, `igdb_html`, `spotify_html` and `setlist_lastfm_html` (`wave3_media_lyrics.go`), `threads_html`, `farcaster_html` and `product_hunt_html` (`wave3_social_creator.go`), and `bugzilla_html`, `vscode_marketplace_html` and `chrome_web_store_html` (`wave3_dev_infra.go`).

- **`guard.allowMountShell: true` (`internal/extract/dsl/ops_guards_text.go`):** `rejectNegativeShell` refuses a page whose body is only an empty app mount such as `<div id="root"></div>`. Threads, Farcaster and Product Hunt send such pages with the whole card in the head. The option skips that one check; titles, headings and URLs are still checked. It needs `rejectNegativeShell` and `requireVars`, so a page without the named vars is still refused.

`internal/extract/dsl_v2_batch47_parity_test.go` compares the specs with a frozen copy of the Go: every stress value in every field, random edits, and refusal wording, titles and paths. The intended differences are listed at the top of `dsl_v2_batch47_frozen_test.go` and in `TestDSLV2Batch47Shells`.

`musicbrainz_html` stayed in Go until batch 54. It prints every release table of an artist under the table's own heading, with the columns that table has and one row limit across all tables, and no primitive expresses a variable set of tables.

### Batch 48: `jsonLd.microdata` and `emit.replaceLinks`

Batch 48 migrates seventeen HTML modes. Ten are storefront product pages that shared one Go formatter (`internal/catalog`): `vtex_html`, `sap_occ_html`, `oracle_commerce_html`, `hcl_wcs_html`, `lightspeed_ecom_html`, `smartetailing_html`, `ecwid_html`, `big_cartel_html`, `spree_solidus_html` and `saleor_html`. Seven are product and equipment identity pages (`wave3_gtin_identity.go`): `gs1_us_html`, `open_icecat_html`, `upcitemdb_barcodelookup_html`, `open_product_wikidata_html`, `energy_star_html`, `fcc_test_report_html` and `fcc_id_html`.

- **`source.html.jsonLd.<name>.microdata: true` (`internal/extract/dsl/microdata.go`):** see P25. The storefront Go read JSON-LD first and Microdata second; with this option the spec has one set of paths for both.
- **`emit.replaceLinks: true` (`internal/extract/dsl/emitter.go`):** returns only the links the spec collects. FCC pages carry hundreds of navigation links beside the exhibits.

`dsl_v2_batch48_parity_test.go` in `internal/catalog` and `internal/extract` compares the specs with frozen copies of the Go: every stress value in every field, random edits, and refusal pages. The intended differences are listed at the top of each `dsl_v2_batch48_frozen_test.go`.

These modes of the same families stay in Go:

- `prestashop_html` falls back to the product JSON in a `data-product` attribute and merges it into the JSON-LD product.
- `headless_commerce_html` and `legacy_cart_html` (moved in batch 52).
- `wix_stores_html`, `square_online_html` and `medusa_html` read app state (Wix warm-up data, Square bootstrap state, React Server Component chunks) with their own price units.
- `prop65_warnings_html` (moved in batch 54).

### Batch 49: `jsObjects` `jsLiteral`, `plainField` `mode: textLines`, and the heading of an untitled document

Batch 49 migrates ten HTML modes of job boards: `neogov_html`, `bullhorn_portal_html`, `paradox_olivia_html`, `staffing_ats_pack_html`, `smb_ats_full_html`, `edu_job_boards_html` and `healthcare_careers_html` (`wave3_jobs_public.go`), and `ukg_pro_html`, `paylocity_html` and `dover_html` (`m4_extractors.go`).

- **`source.html.jsObjects.<name>.locate[].jsLiteral: true` (`internal/extract/dsl/script_state.go`):** see P26. UKG Pro and Paylocity write their page state as JavaScript, not JSON. The engine calls the existing linear literal reader through `ExecuteOptions.JSLiteralToJSON`; without that hook the locator takes strict JSON only. The rewritten JSON may be at most twice `maxBytes` and keeps to `maxDepth`.
- **`jsObjects` and `nuxtData` `maxBytes` up to 1,500,000:** the limit the Go used for page state. The default stays 250,000.
- **`op: plainField` `mode: "textLines"` (`internal/extract/dsl/text_lines.go`):** an HTML fragment, also one that is entity-encoded as a whole, becomes plain text that keeps its lines: block tags start a paragraph, `<br>` a line, `<li>` a `- ` line. Script, style, noscript and svg content is dropped. A `<` that does not start a tag stays text. The default mode puts everything on one line, and `richMarkdown` keeps links and emphasis.
- **`emit.headingTemplate` with `allowEmptyTitle`:** a document whose title is empty still gets the heading.
- **`guard.requireVars` on the page address:** a var that is `{host}` or `{requestUrl}` followed by one `regex` `match` step is now judged before the page is parsed, as raw-body regexes already were, and also in a spec with a `fallback` when no post-parse guard can hand the page over.

**Extension points.** Another text rule for HTML fragments is a new `plainField` `mode`. Another script syntax is a new boolean on the locator beside `jsLiteral`, with its converter behind an `ExecuteOptions` hook.

`dsl_v2_batch49_parity_test.go` compares the specs with frozen copies of the Go: every stress value in every field, random edits, fixtures, and refusal pages. New residual classes, all of them intended:

- **Links with a space, brackets or parentheses** are percent-encoded; the Go dropped them.
- **Text after `&lt;`** in a description is kept; the Go took it for a tag and lost the rest.
- **A long linked table cell** keeps its link; the Go cut the cell at 180 characters, inside the link.
- **`|` in a cell** is escaped once; the Go escaped it twice, which split the row.
- **Tags and entities in a UKG, Paylocity or Dover field** are read as text, with a space between blocks.
- **A blank first alias** (`"ApplyUrl": "  "`, `"Title": ""`) falls through to the next alias.
- **A listing longer than 100 rows** in `__NEXT_DATA__` reports its real total.
- **A challenge widget beside real postings** does not refuse the page, as in batch 47. A "not found" `<h1>` after the first 64 KiB does, and so does a call without a page address.
- **Spaces left by a cut** at the end of `postedAt` are removed.

`taleo_full_html` stays in Go. Taleo's `api.fillList(...)` is a flat list of percent-encoded, single-quoted tokens. The Go finds each job by comparing neighbouring tokens in overlapping windows, and no primitive reads positional tokens that way.

### Batch 52: `unnest.scalarRows` and the links of a chosen body

Batch 52 migrates fifteen HTML modes: the storefronts `headless_commerce_html`, `legacy_cart_html`, `sfcc_html`, `costco_sams_club_html` and `target_html`, the Schema.org modes `schema_recipe_html` and `schema_software_app_html`, and the help centers `freshdesk_portal_html`, `helpscout_docs_html`, `intercom_help_html`, `kb_platform_pack_html`, `confluence_public_html`, `hubspot_cms_html`, `servicenow_kb_html` and `salesforce_knowledge_html`.

- **`collections.*.unnest[].scalarRows: true` (`internal/extract/dsl/collections.go`):** a string, number or bool in the child list becomes a `{"_value": child}` row, and so does a child that is one of them itself. It is the `scalarRows` of a collection for its children. A `HowToSection` may hold its steps as plain strings. Null and nested arrays are skipped. Without the option they are dropped, as before.
- **`emit.preserveBodyLinksFromVar` with `coalesceVars` (`internal/extract/dsl/ops_format_collections.go`):** a var that picks one of several bodies has the links of the body it picks. Before, only the var that converted the HTML had them.

Two storefront modes stay in Go:

- `bigcommerce_html` reads the option groups of a product form. Groups can hold nested option containers, labels belong to a radio button by `for`, by wrapping it or by standing after it, and each choice consumes its label. That is a state machine over the document order.
- `shopware_magento_html` joins Magento's swatch configuration by product id: the choices of each attribute list the ids of their variants, and code, price and pictures are separate maps keyed by the same ids. No primitive joins collections by such a list. The same mode serves Shopware 6, so moving only that half would keep the Go.

`dsl_v2_batch52_parity_test.go` in `internal/catalog` and `internal/extract` compares the specs with frozen copies of the Go; the functions named `b52…Allow` there describe each intended difference.

### Batch 53: quotes, code files and the links of a list

Batch 53 migrates fifteen HTML modes: the forums `xenforo_html`, `vanilla_forums_html`, `classic_forum_pack_html` and `modern_community_pack_html`, `gist_files`, the parcel pages `aftership_tracking_html` and `branded_tracking_pack_html`, `gorgias_reamaze_html`, the court pages `pacer_case_locator_html` and `state_court_portals_html`, `imdb_datasets_html`, `bandcamp_html`, `laserfiche_missing_repo_html`, `townnews_blox_html` and `chambermaster_html`. It extends existing primitives:

- **`cssHtmlToMdExclude` on a `selectAll` field (`internal/extract/dsl/html_exclude.go`):** the option of a var, for the fields of a row. Forum posts hold signatures and buttons inside the text.
- **`cssHtmlToMdQuotes` on a `selectAll` field (`internal/extract/dsl/html_quotes.go`):** the converter writes a `<blockquote>` as one line. With this option each quote is converted on its own and put back where it stood, up to 24 quotes for a field and four levels. The text of such a field is typed by members, so `[a](https://...)` typed as text is escaped. Each line of code in a quote becomes a code span, because the sanitizer trusts a fence only outside quotes.
- **`cssAllText.codeFile` on a `selectAll` field (`internal/extract/dsl/html_code_file.go`):** a gist writes a file as one table row for each line. Text collapsed to single spaces loses the indentation.
- **`emit.preserveBodyLinksFromVar` with a `selectAll`:** the links of all converted posts.

CSS `:not()`, `:nth-child()` and `:nth-of-type()` are not supported and match nothing. Use `excludeCss` or a collection `filter`.

These HTML modes were left for batch 54: `changelog_roadmap_html`, `puppet_forge_html`, `prop65_warnings_html`, `schema_faq_howto_html`, `job_boards_jsonld_html`, `patreon_public_html` and `musicbrainz_html`.

These stay in Go: `sitecore_jss_html` walks a component tree of any depth, `notion_public_site_html` renders nested blocks, `taleo_full_html` decodes a positional format, and the formatters for OFAC, CMS and SEC files read a cut-off or very large file as a stream. The universal engines (WordPress, Discourse, GitBook, llms.txt and others) serve many sites with one set of heuristics.

`dsl_v2_batch53_parity_test.go` compares the specs with frozen copies of the Go; the functions named `b53…Allow` there describe each intended difference.

### Batch 54: objects keyed by id, Next.js page data and blocks in list items

Batch 54 migrates ten HTML modes: `changelog_roadmap_html`, `reddit_shreddit`, `ncaa_espn_html`, `puppet_forge_html`, `prop65_warnings_html`, `job_boards_jsonld_html`, `schema_faq_howto_html`, `genius_lyrics_html`, `patreon_public_html` and `musicbrainz_html`. It is the last batch of this migration. One new option, the rest extends what was there:

- **`source.html.jsObjects.<name>.nextFlight: true` (`internal/extract/dsl/next_flight.go`):** a Next.js App Router page writes its data as strings in `self.__next_f.push([1,"..."])`. One value can be cut across two pushes, and a long text is a row of its own that the object names as `$d6`. The option joins the strings first, looks for the anchors in the result and puts up to 200 such texts back. Any other `$` reference becomes null. Not with `scriptTag` or `attribute`.
- **`jsObjects` `assign: true` reads `JSON.parse('...')`:** the string argument is decoded and read like an object that stands there. Genius writes its state this way.
- **`jsObjects` `maxOccurrences` up to 32:** a page can hold many objects under the same key.
- **`collections.<name>.unnest[].keyField` reads an object of objects:** `{"dark-mode": {...}}` gives a row for each object, with the key in `keyField`. Before, only arrays below the keys gave rows. An object that stands beside arrays still gives none. Canny keeps its posts in this form.
- **Markdown blocks in list items (`internal/extract/dsl/emitter.go`):** when the `requireItemVar` of a list section is `markdownFormatted`, its paragraphs, lists, quotes and tables stay below the item instead of on one line. This holds for `indentField` sections and for `groupBy`. Fenced code becomes a code span for each line, because the sanitizer trusts a fence only outside lists.
- **JSON-LD with bare quotes or line breaks inside a text:** `jsonLd` repairs and reads it. Before, only some Go modes did. It applies to every adapter and runs only after strict decoding failed.
- **`cssHtmlToMdQuotes`:** a line such as `# Title` that a person typed also stays text.

`prop65_warnings_html` and `musicbrainz_html` did not need a primitive for a free set of tables: the page content is converted as Markdown, and only tables with a column for the CAS number give records.

The Prop 65 sites, MusicBrainz, Reddit, Headway and Musixmatch refuse automated reads, so these specs were compared with fixtures only.

`dsl_v2_batch54_parity_test.go` compares the specs with a frozen copy of the Go; the functions named `b54…Allow` there describe each intended difference. `dsl_v2_batch54_declines_test.go` holds pages that a spec must leave alone and pages with Markdown in every name.

### Batch 55: React streaming slots

Batch 55 migrates `bosch_help_html`, the HTML route of `bosch-ebike-help`. It had the most traffic of the Go-backed HTML routes in production traces. One new option:

- **`source.html.reactSuspense: true` (`internal/extract/react_suspense.go`, through `ExecuteOptions.RescueReactSuspense`):** React 18 streaming sends a Suspense boundary's content late, as `<div hidden id="S:n">` at the end of the body, and a `$RC("B:n","S:n")` call moves it into the `<template id="B:n">` placeholder. The option makes that move before the page is read, and marks each slot `data-ef-suspense="1"`. A slot without a placeholder stays where it is, with the same mark. Every reader of the source sees the rewritten page; the guards and variant probes see the page as sent, and the rewritten page is not kept in the variant cache. Not with `cleanPreset`. The rewrite is the Go that the old mode used, moved and renamed, so there is one implementation.

The spec reuses what `sram-docs` uses for the same technical-document layout (breadcrumb groups, model marks, PDF links). The design-system chrome is left out with `selectAll.excludeCss` for the heading and `cssHtmlToMdExclude` for the body. The old rule that a container needs 20 characters of text is a `when` step with `lenGte` on each container, in order, and a page with no such container reads every top-level slot (a `selectAll` of slots whose nested slots are excluded).

One intended difference: the old Go added slots without a placeholder to a body that it had already found. React's `$RC` removes such a slot, so a browser never shows it, and on the live pages the slots outside `<main>` are the site header and footer. The spec leaves them out.

`dsl_v2_batch55_parity_test.go` compares the spec with a frozen copy of the Go on seven fixtures and changed copies of them. `dsl_v2_batch55_declines_test.go` holds the static shell, a render caught while loading, the internal 404 page and a heading-only page, which old and new both leave alone, and pages with Markdown in every name. On seven live pages (two articles, two static shells, two internal-404 pages and one page with only a heading), the old Go and the spec gave the same result, apart from a non-breaking space that the spec keeps.

---

## 4. Ranking (routes unlocked per unit of complexity)

Complexity is a 1–5 estimate of engine code plus validation, schema and fuzz surface. "Requiring" counts routes whose formatter needs the primitive. Unlocking a route needs **all** of its gaps closed: in the sample, P1 through P6 together make about 80% of the sampled Go formatters fully expressible.

| Rank | Primitive | Sample fn / routes requiring | Est. routes requiring (of 858) | Complexity | Routes ÷ complexity | Example routes |
| ---: | --- | ---: | ---: | ---: | ---: | --- |
| 1 | **P1** typed record fields | 48 / 131 | ~370 | 2 | 185 | congress-gov, bundlephobia, typeform, semantic-scholar, usgs-water, fec |
| 2 | **P2** `regex` · `math` · `joinNonEmpty` · `urlEncode` | 55 / ~150 | ~420 | 3 | 140 | sam-gov, nyt, paycom, crossref/doi normalizers, carrier tracking |
| 3 | **P3** `ConditionSpec` everywhere | 38 / 92 | ~260 | 3 | 87 | nsf-awards, nih-reporter, confluence, vanilla, walmart/etsy/ebay |
| 4 | **P4** `each` per-element mapping | 32 / 68 | ~190 | 3 | 63 | discogs, ror, finra, hubspot-hubdb, usitc-hts |
| 5 | **P6** collection sources | 28 / 65 | ~185 | 3 | 62 | bls, rxnorm, fcc-uls, espn standings, civicclerk |
| 6 | **P5** path `[-1]` / `[*]` / `*` | 9 / 23 | ~65 | 2 | 33 | usgs-water, steam, csaf feeds, smithery |
| 7 | **P8** `checkDigit` | 6 / 17 | ~50 | 2 | 25 | vtex, ecwid, walmart/bestbuy, opengtindb |
| 8 | **P7** `autoColumns` | 12 / 23 | ~65 | 3 | 22 | dkan, socrata, treasury-fiscal, census, nasdaq-data-link |
| 9 | **P9** version ordering | 3 / 8 | ~25 | 2 | 12 | deps-dev, libraries-io, repology |
| 10 | **P11** line readers | 6 / ~5 | ~15 (+3 engines) | 3 | 5 | opengtindb, cms-hpt, security.txt |
| 11 | **P12** XML tree + `flattenTree` | 4 / ~7 | ~20 | 4 | 5 | dailymed, medlineplus, dblp, ecfr |
| — | **P10** `defaults` (ergonomic only) | 11 / 51 | — | 2 | n/a | congress-gov, state legislatures, census |

### Rollout

- **Order:** P1 first, because without it no formatter that emits typed records can migrate byte-identically, whatever else lands.
- **Proof in every implementation PR:** 3–5 real routes that use the new primitive are migrated. Their legacy Go output on the recorded fixtures is captured as golden JSON (markdown and records) *before* the switch, and asserted byte-identical *after* it.

---

## 5. Stays in Go (with reason)

| Entry point / route | Reason |
| --- | --- |
| `FormatGitPatchToMarkdown` | Multi-regex format detection, header/diff split, diff fence emission. |
| `ParseLlmsTxt` | Returns an `LlmsDocument` used by companion lookup, not a scrape `Document`. |
| `FormatInertiaPagePropsToMarkdown` | Schema-agnostic recursive auto-renderer with key-name heuristics. A universal engine, not an adapter. |
| `wave3K2FormatCMSArchiveDoc` | Binary magic-byte sniffing (zip/gzip, including mangled UTF-8 forms). |
| `FormatWordPressRestPostJSON`: prompt-injection side channel only | Security plumbing outside extraction. |

### Rejected as site-specific primitives in disguise

- `cleanJobTitle`: covered by P2 `regex` replace plus a P3 `notIn` reject list in YAML.
- `formatReviewsCommon`, `marketplaceRow`: covered by P10 `defaults`.
- Per-vendor seller-selection chains (VTEX): covered by P3 + P6 (`filter` then `limit: 1`).
- `jCard` positional-tuple lookup (RDAP): covered by P3 on `field: "0"` + P4.
