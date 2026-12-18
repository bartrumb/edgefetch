# RFC: Cross-Compatible Bounded Adapter DSL v2 (`DSL-V2-RFC`)

- **Status:** Approved and being implemented. As of batch 30 (December 2026), **647 of 1,121 routes (57.72%)** are pure data and Go entry points are down from 734 to 404. The strategy, migration recipe and developer-experience case are in [MIGRATION.md](MIGRATION.md); primitives are specified in [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md). The figures below are the baseline the RFC was written against.
- **Data Source:** Grounded in `docs/adapters/INVENTORY.json` (`cmd/adapterinv`, PR #244; 20-sample manual classifier audit accuracy `19/20 = 95.0%`).

---

## 1. Empirical Ceiling & Why Unifying the DSL Unlocks 95.36% of Routes

Today, EdgeFetch's `compiled.json` (`491` adapters, `1,120` combined routes) has **`136` pure-data routes (`12.14%`)** and **`984` Go-backed routes (`87.86%`)** across `734` Go entry points.

Inspection of the `734` Go entry points (`INVENTORY.json`) shows why authors repeatedly dropped into Go:
1. **Three Diverged v1 Mini-DSLs:** `varSpec` (JSON twin), `htmlVar` (HTML DOM / JSON-LD / embedded JSON), and `xmlItemVar` (XML/RSS/JATS) do not share transforms, array operators, or guards. An HTML or XML route that needed `preferWhere`, `lookup`, `dedupeBy`, `currency`, or `date` formatting had to write a custom `wave3_*.go` function.
2. **Missing Composable Primitives:** Out of `734` Go entry points:
   - **`52` entry points (`69` routes)** are **`already-expressible`** in `dsl: 1` right now (lifting pure-data share from `12.14%` -> **`18.30%`** with zero new engine code).
   - **`627` entry points (`864` routes)** are **`needs-primitive:*`** — pure bounded data transformations with no network paging, crypto, or custom stateful parsers.
   - Only **`55` entry points (`51` routes = `4.55%` of all `1,120` routes)** are **`needs-code:*`** (`33` complex graph/state-machine universal engines, `12` custom wiki/markup parsers, `6` streaming multi-MB SEC/JSON scanners, `3` checksum/crypto validators, `1` binary/PDF).

### Measured Top 20 Primitives Unlock Curve (`INVENTORY.json`)

| Rank | Primitive ID | Formatters Requiring | Routes Requiring | Cumulative Formatters Unlocked (of 734) | Cumulative Pure-Data Routes (of 1,120) |
|---:|---|---:|---:|---:|---:|
| 0 | *(Baseline `dsl: 1` + `already-expressible`)* | — | — | `52` (`7.08%`) | `205` (`18.30%`) |
| 1 | `multi-shape-dispatch` | 241 | 419 | `98` (`13.35%`) | `293` (`26.16%`) |
| 2 | `date-format` | 239 | 393 | `163` (`22.21%`) | `427` (`38.13%`) |
| 3 | `negative-shell-guard` | 315 | 321 | `225` (`30.65%`) | `489` (`43.66%`) |
| 4 | `html-select-all` | 187 | 194 | `251` (`34.20%`) | `515` (`45.98%`) |
| 5 | `currency-format` | 105 | 147 | `299` (`40.74%`) | `592` (`52.86%`) |
| 6 | `html-table-kv` | 128 | 130 | `341` (`46.46%`) | `634` (`56.61%`) |
| 7 | `array-dedupe-merge` | 109 | 124 | `386` (`52.59%`) | `684` (`61.07%`) |
| 8 | `string-split-join` | 102 | 122 | `423` (`57.63%`) | `728` (`65.00%`) |
| 9 | `slug-case-format` | 64 | 98 | `458` (`62.40%`) | `778` (`69.46%`) |
| 10 | `lookup-switch` | 54 | 76 | `474` (`64.58%`) | **`799` (`71.34%`)** *(crosses 70% target)* |
| 11 | `number-format` | 51 | 70 | `516` (`70.30%`) | `857` (`76.52%`) |
| 12 | `hydration-balanced-json` | 59 | 59 | `563` (`76.70%`) | `904` (`80.71%`) |
| 13 | `array-filter` | 42 | 56 | `593` (`80.79%`) | `945` (`84.38%`) |
| 14 | `kv-object-table` | 29 | 37 | `618` (`84.20%`) | `978` (`87.32%`) |
| 15 | `xml-feed-namespaces` | 22 | 35 | `638` (`86.92%`) | `1,011` (`90.27%`) |
| 16 | `unit-bytes-duration` | 13 | 16 | `651` (`88.69%`) | `1,027` (`91.70%`) |
| 17 | `parse-json-in-string` | 7 | 15 | `658` (`89.65%`) | `1,042` (`93.04%`) |
| 18 | `csv-tsv-table` | 11 | 12 | `669` (`91.14%`) | `1,054` (`94.11%`) |
| 19 | `array-sort` | 6 | 11 | `675` (`91.96%`) | `1,065` (`95.09%`) |
| 20 | `array-group-by` | 3 | 3 | **`678` (`92.37%`)** | **`1,068` (`95.36%`)** |

---

## 2. Core Architecture: Versioned 3-Stage Cross-Compatible Pipeline (`internal/extract/dsl/`)

1. **`dsl: 1` Stays Frozen & Unchanged:** Existing manifests without `dsl: 2` continue executing through `declarative.go` and `declarative_html.go` with zero code edits to v1 semantics.
2. **`dsl: 2` Unifies Twin, HTML, Hydration, XML, and CSV Routes:** Every `dsl: 2` route executes through a single 3-stage Go package (`internal/extract/dsl/`, zero `crypto/*` imports, `O(n)` bounded execution):

```text
Stage 1: Bounded Source Readers  ──►  Stage 2: Shared Value & Array Ops  ──►  Stage 3: Sanitized Document & Record Emitter
(JSON, HTML DOM/Tables, JSON-LD,      (Guards, parseJson, Text, Format,       (GFM Markdown, Records[], Links[],
 Hydration JSON, XML/NS, CSV/TSV)      Switch/Coalesce, Array Ops, Shapes)     UNCONDITIONAL Markdown/Link Sanitizer)
```

Because **Stage 2** operates on normalized bounded values (`null | bool | number | string | []Value | map[string]Value`), **every transform, formatter, condition, and array operator works identically regardless of whether Stage 1 read JSON, HTML DOM, JSON-LD, `__NEXT_DATA__`, XML, or CSV.**

---

## 3. Specification of the Primitives (Mapped 1-to-1 to the Top 20 Data)

### 3.1 Stage 1 — Source Readers & Shape Dispatch
| Primitive | YAML Key(s) | Hard Bounds & Behavior |
|---|---|---|
| **Multi-shape dispatch** (`#1`, 419 routes) | `variants: [{ when: ..., extract: ... }]` | Evaluates ordered shape predicates (`hasPath`, `isArray`, `jsonLdType`, `cssExists`, `urlMatches`) so a single adapter route handles detail-vs-list payloads (e.g., single item object vs search results array) without Go `switch` wrappers. Max `8` variants. |
| **HTML bounded `selectAll`** (`#4`, 194 routes) | `selectAll: { css, maxItems, fields }` | Linear HTML scanner returning `[]map[string]Value` (`maxItems <= 500`) where each item extracts child `cssText`, `cssAttr`, or `cssHtmlToMd`. |
| **HTML `<table>` & `<dl>` KV/rows** (`#6`, 130 routes) | `htmlTable: { css, mode: rows\|kv }` / `htmlDlKv: { css }` | Parses spec `<dl>/<dt>/<dd>` pairs and 2-column KV or headered data `<table>` elements into structured objects/arrays (`maxRows <= 500`, `maxCols <= 32`) using linear tag scanning (zero `<tr.*?>` regexes). |
| **Balanced SSR hydration JSON** (`#12`, 59 routes) | `hydrationJson: { scriptId?, assignPrefix?, maxBytes }` | Extracts `#__NEXT_DATA__`, `__NUXT_DATA__`, or `window.__INITIAL_STATE__ = {...}` via linear brace-balanced JSON slicing (`maxBytes <= 512 KiB`, `maxDepth <= 24`). |
| **Namespaced XML / RSS / Atom / JATS** (`#15`, 35 routes) | `xmlFeed: { itemTags, namespaces, fields }` | Prefix-aware tag & attribute reader (`dc:creator`, `atom:link@href`, `media:content@url`, JATS `<sec>/<p>`) producing the same `[]map[string]Value` rows for Stage 2. |
| **Bounded CSV / TSV reader** (`#18`, 12 routes) | `delimited: { sep: ","\|"\t", header: true, maxRows }` | RFC 4180 streaming row reader (`maxRows <= 2000`, `maxBytes <= 2 MiB`) feeding Stage 2 array/table ops. Header projection, `where` and partial-line options: §3.1.3. |
| **Line readers** ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P11) | `text: { mode: lines\|keyValue, lines: {...} }` | Line-classified rows and `key: value` directives with skipped regions, allow-listed keys and blank-line blocks (`<= 5,000` lines). §3.1.3. |
| **HTML inside a JSON string field** ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P13) | `json: { htmlFragments: [{ path, maxBytes, selectAll, tables, dlKv }] }` | Runs the HTML source's bounded `selectAll` / `tables` / `dlKv` over HTML stored in a JSON string and writes each named result into the root object (§3.1.2). At most 4 fragments, 16 outputs each, 2 MiB parsed per spec. |
| **XML as a JSON-like tree** ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P12) | `xml: { mode: tree, tree: { foldCase, namespaces, alwaysArray, mixedText, keyAttr, select } }` | Bounded XML-to-JSON (`@attr`, `#text`, repeated elements as arrays) so every JSON feature applies (§3.1.4). No DTDs (DOCTYPE rejects), no entity expansion; ≤ 4 MiB, depth ≤ 32, ≤ 50,000 elements. |

#### 3.1.1 Path expressions (`[-1]`, `[*]`, `*`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P5)

Every path-ish field (`path`, `paths`, `lenOf`, and any key ending in `Path` / `Paths`) is resolved by `dsl.GetByDotPath`. Dot segments and bracket indices are interchangeable (`items.0.title` = `items[0].title`), and a key that itself contains `.` still resolves by direct lookup.

| Syntax | Meaning |
|---|---|
| `[-1]` / `.-1` | Negative indices count from the end: `values[0].value[-1].value` is the latest reading. Out of range yields nothing. |
| `[*]` | Fans out over every array element, resolves the rest of the path per element and flattens one level (an element result that is itself an array contributes its elements). Missing results are dropped, the list is capped at 2,000, and an empty fan-out yields nothing. |
| `*` (map segment) | The value of the first key in sorted order, so `{"620": {...}}`-style dynamic keys unwrap deterministically (`*.data.name`). A literal `"*"` key wins. `*` does not match array elements; use `[*]`. |

Who gets the whole fan-out list:

- **Whole list:** a var with `join`, `each` (P4), `preferWhere` (PRIMITIVES-RFC batch 25), or a first step of `count` / `sum` / `max` / `min`; `lenOf`; `recordTypes` with `type: array`; and `linksVars`, where a var that joins an `each` or a fan-out contributes each joined item as its own link.
- **First non-empty element:** every other consumer, i.e. plain var `paths`, table column `paths`, and scalar `recordTypes`. "Non-empty" means a non-blank scalar or a non-empty object or array.

Bounds, enforced by the compiler (`validateDslV2PathExpr`) and the Go validator (`dsl.ValidatePathExpr`), which share one case table (`internal/extract/dsl/testdata/path_validation_cases.json`):

- at most 2 `[*]` per path, with a deeper fan-out yielding nothing at runtime too;
- no `[*][*]` (one fan-out per segment);
- no JSONPath filters. Filtering stays in collections and P3 conditions.

#### 3.1.2 HTML inside a JSON string field (`source.json.htmlFragments`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P13)

Some JSON APIs return their content as rendered HTML in a string field, for example a review widget's `{"html": "<div class='jdgm-rev'>...", "total_count": 31}`. `json.embeddedFrom` covers the opposite case (JSON inside an HTML page). A fragment entry parses the string and selects from it with the HTML source's own readers:

```yaml
dslV2:
  source:
    kind: json
    json:
      htmlFragments:
        - path: html                     # dot-path to a string field (no [*]); missing / non-string / blank = no output
          maxBytes: 524288               # prefix parsed; default 512 KiB, max 2 MiB
          selectAll:
            revs:                        # rows -> root.revs (a []object, like any JSON array)
              css: .jdgm-rev
              maxItems: 200
              fields:
                id: { cssAttr: { selector: ":scope", attr: data-review-id } }
                title: { cssText: [ .jdgm-rev__title ] }
            widget: { css: .jdgm-rev-widg, maxItems: 1, fields: { avg: { cssAttr: { selector: ":scope", attr: data-average-rating } } } }
  vars:
    avgRating: { paths: [ widget.0.avg ] }
    count: { lenOf: revs }
  emit:
    sections:
      - { heading: Reviews, arrayPath: revs, itemTemplate: "{title}" }
```

- **Stage:** Stage 1, after root shaping (`wrapRootArrayAs`, `rootPath`, `findInArray`, `parallelArrays`) and before guards, so guards, collections, vars and sections all read the outputs.
- **Parser:** the same bounded DOM as `source.kind: html` (`parseHTMLDoc`), cut to `maxBytes` on a UTF-8 boundary. Field reads are the same as `source.html.selectAll`; `cssHtmlToMd` uses the host's HTML-to-Markdown hook with the request URL as base.
- **Outputs:** names must be identifiers (≤ 64 chars), unique across the spec, and at most 16 per fragment. `kv` tables and `dlKv` keep document order for `kvTables`. The parsed root shared by variant predicates is copied, never written.
- **Budget:** at most 4 fragments and 2 MiB parsed per spec. A fragment that would exceed the remaining budget is cut to it, and later fragments write nothing.
- **Validation:** `dsl.ValidateHTMLFragments` (Go) and `validateJsonHtmlFragmentsV2` (compiler) return the same messages and share `internal/extract/dsl/testdata/html_fragments_validation_cases.json`.

#### 3.1.3 Line readers: CSV/TSV projection, `lines` and `keyValue` ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P11)

All three readers strip a UTF-8 BOM, cut the body at a UTF-8 boundary and read it line by line in one pass. Their bounds are shared by the Go validator (`dsl.ValidateLineReaderSource`) and the compiler (`validateLineReaderSourceV2`), which return the same messages from one case table (`internal/extract/dsl/testdata/line_readers_validation_cases.json`).

**`source.delimited`** (CSV/TSV, `encoding/csv`):

| Key | Meaning | Bounds / default |
| --- | --- | --- |
| `sep` | Field separator. | `,` (default), `\t`, `;`, `\|` |
| `header` / `columns` | Use the first row as keys, or name the columns explicitly. | `columns` ≤ 64 |
| `headerCase: lower` | Lower-case header keys. | |
| `requireHeaders` / `requireAnyHeaders` | Every / at least one of these keys must be in the header, else the page fails. | ≤ 16 each, 1..64 bytes |
| `minColumns` | The header row must have at least this many cells. | 0..64 |
| `comment` | One printable ASCII comment character (not `"` or the separator). | |
| `skipRows` | Rows skipped after the header (e.g. an RDB format row). | 0..16 |
| `strictQuotes` | RFC 4180 quoting; a bare `"` ends the read. Default is lazy quotes. | |
| `fixedFields` | Every record must have the header's field count; a mismatch ends the read. | |
| `dropPartialLastLine` | Drops an unterminated last line (a Range-cut body), keeping the header. | |
| `where` | A P3 condition on each row (no `var` / `valueVar`). Only matching rows are kept. | |
| `maxRows` / `maxBytes` | Rows kept / bytes read. | ≤ 2,000 / ≤ 2 MiB |
| `intoField` | Root key for the rows. | default `rows` |

- **Root:** `rows`, `headers`, `skippedRows` (the `skipRows` lines dropped right after the header, joined by `sep`), `rowCount` (kept), `matchedRows` (all rows that passed `where`, counted past `maxRows` up to 100,000 scanned rows), `partialLastLine`, `scanTruncated` and `bodyBytes`. Direct row objects also carry their CSV/TSV header column order for `autoColumns.order: document` and `kvTable`.
- **Errors:** a malformed record ends the read; the page fails only if no row was kept. Blank rows are skipped. Values are trimmed.

**`source.text.mode: lines`**: each kept line becomes `{ text, line }` under `lines` (or `intoField`).

| Key | Meaning |
| --- | --- |
| `set: [{ prefix, field }]` | A line with this prefix sets a root field (last wins) and is not a row. |
| `sticky: [{ prefix, field }]` | A line with this prefix sets a field copied onto every following row (e.g. `module:`). |
| `commentPrefixes` / `stripPrefixes` | Lines with a comment prefix are dropped; a strip prefix is removed first (e.g. `- ` dash-escaping). |
| `skipBlocks: [{ start, end }]` | Skips from a `start`-prefixed line through an `end`-prefixed line, or through the next blank line when `end` is empty (PGP armor). |
| `rejectChars` / `maxLineBytes` | Drops lines that contain any of these bytes or are longer. |
| `maxLines` | Lines read (`linesTruncated` reports the cut). |

Root: the rows, `rowCount` (every kept line, including those past the 2,000-row cap) and the `set` fields. A body with no kept line fails.

**`source.text.mode: keyValue`**: `key<sep>value` lines (first `sep`, default `:`), with the same `skipBlocks`, `stripPrefixes`, `commentPrefixes`, `rejectChars` and `maxLines`.

| Key | Meaning |
| --- | --- |
| `sep` | Separator, no surrounding whitespace (e.g. `=`). |
| `keyCase: lower` | Lower-case keys. |
| `allowKeys` | Only these keys are kept (≤ 64). |
| `blocks: blank` | Groups entries into blocks split by blank lines (`blocks`, `blockCount`); a block is a `{ key: value }` map, last value wins. |
| `newBlockOnRepeat` | Starts a new block when one of these keys repeats inside the open block. Requires `blocks: blank`. |

- **Root:** `entries` (`{ key, value, line, keyIndex }`, `keyIndex` = order of first appearance), `fields` (`key → [values]`, ≤ 256 values per key), `keys`, `entryCount` and `linesTruncated`.
- Lines with an empty key or value are skipped. A body with no entry fails.

**Emitter additions:**

- `guard.rejectAnyProbe`: rejects the page when any needle occurs in the 64 KiB ASCII-lowercased probe (HTML shells and WAF pages served where a text file is expected).
- `pagination.truncatedVar`: a non-empty var forces `truncated: true` even when `total <= returned` (a Range-cut prefix).
- Section `recordLimit` (≤ 500): caps the records a `columns` table emits while rows keep rendering up to `limit`.

`FuzzDSLLineReaders` runs all three readers with every option on arbitrary bodies and checks the document invariants.

#### 3.1.4 XML as a JSON-like tree (`source.xml.mode: tree`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P12)

The feed modes (`items`, `items_table`, `jats_article`) read fixed item and field tags. Tree mode turns the whole document into the same values the JSON source produces (`map[string]any`, `[]any`, `string`), so paths, `each`, collections, conditions and sections read XML exactly like JSON:

```yaml
dslV2:
  source:
    kind: xml
    xml:
      mode: tree
      requireAnyTags: [ nlmSearchResult ]   # optional 64 KiB "<tag" probe, as in the other modes
      tree:
        foldCase: true                      # lower-case element and attribute keys
        keyAttr: { content: name }          # <content name="title">..</content> is written as "title"
        mixedText: { content: "" }          # flatten descendants' text, joined with the separator
        alwaysArray: [ title, author ]      # these keys are arrays even when they occur once
        namespaces: { dc: "http://purl.org/dc/elements/1.1/" }   # bound prefixes stay in keys: dc:creator
        select:
          docs: { tags: [ document ], maxItems: 1000 }          # outermost matches, in document order -> root.docs
  collections:
    kept: { arrayPath: docs, limit: 25 }
  emit:
    sections:
      - { heading: Topics, arrayPath: kept, columns: [ { header: Topic, template: "{title}" } ] }
```

- **Mapping:**
  - the document element is written under its own key (`<rss>` -> `rss`);
  - a leaf element without attributes is its text, entity-decoded and untrimmed;
  - an element with attributes or children is an object: attributes are `@name`, direct text that is not whitespace-only is `#text`, children are keys;
  - repeated sibling keys become an array in document order (`alwaysArray` forces it for single children);
  - an element key is its local name, or `prefix:local` when `namespaces` binds the prefix to the element's namespace URI; `xmlns` declarations are dropped.
- **`keyAttr`** keys an element by one of its attributes, for name/value vocabularies (`<content name="...">`, Solr `<str name="...">`). The attribute is dropped. A value that is not a valid key keeps the element name and the attribute. `mixedText` and `select.tags` match the element name; `alwaysArray` matches the resulting key.
- **`select`** writes the outermost descendants whose name is in `tags` into the root under the output name, each as an object carrying `#tag` (a text leaf becomes `{"#tag", "#text"}`). It flattens polymorphic record lists (DBLP `article` / `inproceedings` / `phdthesis`) into one list.
- **Safety:** `encoding/xml` with no entity map: only the five predefined entities and character references decode, and other references stay literal (`&foo;`). A DOCTYPE or any other `<!...>` declaration rejects the document, so no DTD is read: no external entities, no entity expansion. A non-UTF-8 encoding declaration stops the parse. A syntax error keeps what was read before it.
- **Bounds:** `maxBytes` (default 2 MiB, max 4 MiB; larger bodies are rejected), `maxDepth` (default 24, max 32; deeper subtrees are skipped), `maxNodes` (default 20,000, max 50,000; parsing stops), `maxAttrs` (default 32, max 64 per element), names ≤ 128 bytes, ≤ 64 entries in `alwaysArray` / `mixedText` / `keyAttr` / each `select.tags`, ≤ 16 namespaces, ≤ 8 selects with `maxItems` ≤ 1,000 (default 500), separators ≤ 8 bytes. Conversion is iterative.
- **Validation:** `dsl.ValidateXMLTree` (Go) and `validateXmlTreeV2` (compiler) return the same messages and share `internal/extract/dsl/testdata/xml_tree_validation_cases.json`. Tree mode takes only `requireAnyTags` and `tree`; the feed-mode keys are rejected with it. The fuzz target is `FuzzDSLXMLTree`.

### 3.2 Stage 2 — Guards, Scalar Ops, Formatters & Collection Ops
| Group | Primitives | Hard Bounds & Behavior |
|---|---|---|
| **Prefilter & Negative-Shell Guard** (`#3`, 321 routes) | `guard: { requireAnyProbe, rejectNegativeShell, genericTitles, rejectJsonError }`; `guard: { never: true }` for a route that never emits (§3.2.3) | Runs 64 KiB ASCII-lowercase probe substring check first, then shared `CheckNegativeHTMLShell` (404/403/410/429/WAF/maintenance + adapter-local `genericTitles: [...]` — never global brand names) or JSON `{ error, errors }` envelope check. |
| **Embedded JSON in String** (`#17`, 15 routes) | `parseJson: { maxBytes: 262144, maxDepth: 16 }` | Decodes JSON stored inside a string scalar or HTML `data-*` attribute (e.g., Kalkhoff's `vue` price blob) with strict byte (`<= 256 KiB`), depth (`<= 16`), and key-count (`<= 4096`) caps; yields `null` on invalid JSON. |
| **Zero-Regex Text Ops** (`#8`, `#9`, 220 routes) | `split`, `join`, `replaceLiteral`, `trimPrefix`, `trimSuffix`, `truncate`, `case` (`lower`\|`upper`\|`title`), `slugToTitle`, `urlSlugTitle` (PRIMITIVES-RFC batch 25) | Pure linear-time `strings` operations with no regular expressions (`maxOutputBytes <= 64 KiB` per scalar, max `16` chained steps per pipeline). |
| **Logic & Lookup** (`#10`, 76 routes) | `coalesce`, `lookup` (`map` + `default`), `when` (`equals`, `in`, `contains`, `gt`, `lt`, `exists`) | Replaces hardcoded status-code / enum-to-label Go `switch` blocks with declarative lookup tables (`<= 256` entries) and typed comparisons. |
| **Typed Formatters** (`#2`, `#5`, `#11`, `#16`, 626 routes) | `formatDate` (explicit layout list incl. `aspNetDate`, `mdyTime` -> `isoDate` / `isoDateTime` / `isoPassThrough` / `communityPassThrough` / `MMM D, YYYY`), `formatCurrency` (`currencyPath` or symbol -> `$1,299.00` / ISO), `formatNumber` (`decimals`, `thousandsSep`, `scale`), `formatBytes`, `formatDuration`, `formatUnit` | Deterministic locale-independent Go formatters; invalid numbers/dates fall back cleanly to raw trimmed text or empty per `onInvalid: keep\|empty`. |
| **Collection / Array Ops** (`#7`, `#13`, `#19`, `#20`, 194 routes) | `filter`, `unnest` (+ `keepParent`), `dedupeBy` (key paths + `mergeFields` / `orBoolFields`), `sort` (`field`, `dir: asc\|desc`, `type: str\|num\|date\|bool\|version`, ≤ 8 keys; `version` in §3.3.4), `limit`, `groupBy` (`field`, `maxGroups <= 50`), `count`, `sum`, `max` / `min` (`type: str\|num\|date\|version\|semverCore`; PRIMITIVES-RFC batch 23) | Bounded to `maxInputItems = 2000` (`O(n log n)` max for `sort`, `O(n)` for `filter` / `dedupeBy` / `groupBy` / `count` / `sum` / `max` / `min`). |
| **Scalar step family** ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P2) | `regex`, `math`, `joinNonEmpty`, `urlEncode` / `urlDecode`, `checkDigit` (P8); var `lenOf`; `pagination.totalVar` | See §3.2.1. RE2 only, every input, output and argument list is capped. |

#### 3.2.1 Scalar step family (`regex`, `math`, `joinNonEmpty`, `urlEncode`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P2)

Four step ops that work on the current scalar value and compose with every other step:

```yaml
vars:
  itemsLen: { lenOf: results }                     # element count of an array, key count of an object, else ""
  total:                                           # total = max(len(results), num_results)
    lenOf: results
    steps: [ { op: math, fn: max, args: [ ".", "{numResults}" ] } ]
  doi: { paths: [ doi ], steps: [ { op: regex, pattern: '^10\.\d{4,9}/\S+$' } ] }          # match (default)
  day: { paths: [ date ], steps: [ { op: regex, pattern: '\d{4}-\d{2}-\d{2}', mode: capture } ] }
  pct: { paths: [ score ], steps: [ { op: math, fn: mul, args: [ ".", "100" ], decimals: 2 } ] }
  where: { steps: [ { op: joinNonEmpty, values: [ "{city}", "{state}", "{zip}" ], sep: ", " } ] }
  q: { paths: [ name ], steps: [ { op: urlEncode, mode: query } ] }
emit:
  pagination: { totalVar: total, cursorMode: offset }
```

| Op | Keys | Behavior and bounds |
| --- | --- | --- |
| `regex` | `pattern`, `mode` (`match` default, `capture`, `replace`), `group` (capture, default 0), `to` (replace, `$1` / `${name}` expansion), `ignoreCase` | RE2 only (linear time; no lookaround or backreferences, rejected at compile time). Pattern 1..512 bytes; `to` <= 256 bytes; input over 64 KiB yields `""`; `replace` rewrites at most 4096 matches; output capped at 64 KiB. `match` keeps the value or yields `""`; `capture` yields `""` without a match. `group` is checked against the pattern's group count at compile time. |
| `math` | `fn` (`max`, `min`, `add`, `sub`, `mul`, `div`, `round`, `abs`), `args` (<= 8 templates, `"."` is the current value), `decimals` (0..6) | Folds left over the numeric operands; with no `args` the current value is the only operand. The current value is the subject: when it is not numeric the step yields `""`, so `mul(".", 100)` never turns a missing field into `100`. Other empty or non-numeric args are skipped. NaN and Inf are never accepted or emitted, overflow and `div` by zero yield `""`, `-0` becomes `0`. `round` is half away from zero at `decimals`. Output is `strconv.FormatFloat(v, 'f', -1)`, or exactly `decimals` fraction digits (identical to `fmt` `%.Nf`). |
| `joinNonEmpty` | `values` (1..16 templates), `sep` (<= 16 bytes, default `" "`) | Joins the trimmed, non-empty expanded values. |
| `urlEncode` / `urlDecode` | `mode` (`query` default: `url.QueryEscape`; `path`: `url.PathEscape`) | Invalid escapes, and escapes that decode to invalid UTF-8, decode to `""`. |
| `checkDigit` ([PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P8) | `scheme` (`gtin`: GS1 mod-10 over 8/12/13/14 digits; `isbn13`: 978/979 prefix + mod-10; `isbn10`, `issn`: mod-11 with a trailing `X` = 10; `luhn`: 2+ digits), `normalize` (`gtin14`, gtin only) | Spaces and hyphens are stripped; any other non-digit (or a misplaced `X`) rejects. A valid value is returned compact (`X` upper-cased) or left-padded to 14 digits with `gtin14`; an invalid value yields `""`. Input over 72 bytes, or over 18 digits after stripping, yields `""`. |

- **`lenOf: <path>`** is a var source like `paths`; it cannot be combined with `paths`, `literal`, `template` or `coalesceVars`, and its `steps` run on the count.
- **`{origin}`** is bound automatically alongside `{requestUrl}` and `{host}` (`scheme://host` lowercased from `Input.URL`, unless shadowed by a route param or Stage 2 var).
- **`plainField` (`mode: "escapeMarkdown"` optional):** default mode strips tags, decodes entities, and caps at `maxChars` (`1..32000`) runes; `mode: "escapeMarkdown"` non-destructively HTML-escapes `&`/`<`/`>`, neutralizes dangerous inline links, and backslash-escapes unescaped `[`, `]`, `*`, `_`, `~`, `` ` ``, `#` up to `maxChars` UTF-16 code units.
- **`treeText` (`mode: "editorjs"` optional):** flattens recursive rich-text ASTs (`textKey`, `childrenKey`, `sep`, `maxDepth <= 12`, `<= 512` nodes) or, with `mode: "editorjs"`, Editor.js `blocks[]` JSON strings/objects (`paragraph` text and `- ` `list` items, falling back to `HTMLToMarkdown` on HTML or `plainField` `escapeMarkdown` on plain strings).
- **`pagination.totalVar: <var>`**, **`pagination.nextCursorVar: <var>`**, and **`pagination.pageInfo: { pageVar, limit, limitVar, nextUrlVar, onlyWhenTruncated }`**: `totalVar` (mutually exclusive with `totalPath`) reads the total from a computed var; `nextCursorVar` (mutually exclusive with `nextCursorPath`) sets `nextCursor` (and `{_nextCursor}`) when `truncated` is true; `pageInfo` emits `pagination: { page, returned, limit?, hasMore, nextUrl? }` (with `nextUrl` gated by `isSafePublicHTTPSURL`).
- **Agreement:** `dsl.ValidateScalarStep` is the single Go validator; the JS schema generator mirrors it, and `TestDSLV2ScalarOpsSchemaAndCompilerAgree` pins the op list, modes, functions, limits and key sets together. `FuzzDSLScalarOps` checks bounds, finiteness, `decimals` width, capture/match shape, `joinNonEmpty` output and encode/decode round-trips.

#### 3.2.2 Per-element mapping: `each` (PRIMITIVES-RFC P4)

A var can map a nested var over the elements of the value it selects:

```yaml
labels:
  paths: [ labels ]              # also embeddedPaths / jsonLdPaths
  each:                          # a VarSpec, evaluated once per element
    template: "{name} ({catno})"
    whenVars: [ name ]
  dedupe: { ignoreCase: true }   # optional; `dedupe: {}` is exact-case
  limit: 8
  join: "; "
```

- **Elements.** An array is mapped element by element. With **`eachEntries: true`**, a selected JSON object is iterated in sorted key order as `{ _key, _value }` entries (up to `MaxCollectionItems`); without `eachEntries`, a lone value (object, string, number, bool) is a one-element list, and `null` / missing yields nothing. The first entry of `paths` that produces a non-empty result wins, as for any other var.
- **Element scope.** An object element is the active object for `paths`, `steps`, etc. A scalar element is exposed as `{_value}`. In `template`, `whenVars`, `coalesceVars` and `fallbackVar`, a key present on the element shadows the outer var of the same name; other names read the outer vars. The element scope never writes vars back.
- **Order of operations.** Blank results are dropped, then `dedupe` (first spelling wins), then `limit` counts the kept items, then `itemWrap` and `join`. With no `join`, `defaultArrayJoin` is used; with neither, the first kept result is returned. Var-level post-processing (`fallbackVar`, `default`, `trim`, `sliceMax`, scalar `steps`, …) then applies to the joined string.
- **Bounds.** Nesting depth 2 (an `each` inside an `each`); 2,000 elements per level; 4,000 element evaluations per var across all levels; at most 500 joined items. Each element result goes through the same 64 KiB scalar cap and invisible-character strip as any var, and the joined output still leaves only through the Stage 3 sanitizer.
- **Compile-time rules** (`dsl.ValidateEachSpec` in Go, `validateEachSpecV2` in the hub compiler, kept in step by `TestDSLV2EachSchemaAndCompilerAgree`): `each` needs `paths`, `embeddedPaths` or `jsonLdPaths`; it cannot be combined with `subField`, `subFieldsJoin`, `domObjectScalar`, `preferWhere`, `firstNonMatchingKey`, `nestedSubValues`, a value-selecting `format` (`array_len`, `object_keys`, `int_comma`, …) or a raw first step (`parseJson`, `count`, `sum`, `path`); page-scoped selectors (CSS, meta, JSON-LD, `regexExtract`, `queryParams`, `urlPathSegment`, `tocHeading`) are rejected inside an element scope; `dedupe` requires `each`.

`{_returned}` / `{_total}` in `titleTemplate` are now kept as placeholders until pagination is resolved (previously they expanded to empty strings).

#### 3.2.3 Routes that never emit (`guard: { never: true }`)

Some routes exist only so a page on the adapter's host falls through to the twin upgrades and the primary extractors (the companion storefront and site-search adapters). `never` says so directly, instead of a probe that both requires and rejects the same needle:

```yaml
htmlRoutes:
  - id: aem
    mode: dsl_v2
    dslV2:
      guard: { never: true }
      source: { kind: html }
      emit: { titleTemplate: "" }
```

- **Runtime.** `dsl.Execute` returns no document for a spec whose own guard has `never: true`. It does this before it reads the body, evaluates `variants` or tries the `fallback`, so the cost is constant and the body is never parsed.
- **In a variant.** A variant branch with `never: true` is chosen by its `when` like any other branch and then emits nothing. Later variants are not tried, so a `never` branch placed first rejects a known negative shape (a WAF or captcha page) for the whole route.
- **`never: false`** is the same as leaving the key out.
- **Compile-time rules** (`dsl.ValidateNeverGuard` in Go, `validateNeverGuardV2` in the hub compiler, shared case table `internal/extract/dsl/testdata/never_guard_validation_cases.json`):
  - `never: true` excludes every other guard key. A key counts as set unless it is absent, `null`, `false` or `""`; an empty list is set.
  - The spec that holds it cannot have `variants` or a `fallback` (they could never run).
  - It is not allowed in `defaults.guard`; put it on the branch. Because `defaults` merges into every branch and a branch cannot remove an inherited key, a spec with a `never` variant must keep its shared guard out of `defaults` and repeat it on each emitting branch.
  - `source` and `emit` are still required, as for any spec.
- `FuzzDSLNeverGuard` runs `never` specs with arbitrary sources and emit blocks over arbitrary bodies and checks that nothing is emitted.

### 3.3 Stage 3 — Shared Document & Record Emitter (Mandatory Sanitization)
- **Presentation blocks:** `title`, `subtitle` / `blockquote`, `metaLine`, `bullets`, **`kvTable`** (`#14`, 37 routes: renders an object as a 2-column `| Field | Value |` GFM table using an explicit ordered `allowKeys` + `labels` map), **nested `sections`** (`##` -> `###` via `groupBy` or `subsections`, prose, `itemTemplate` lists with optional **`listStyle`** `bullet` / `ordered` / `none`, or GFM `columns` sub-tables), `records` (`RecordFields` mapping), `links`, and `pagination`.
- **Non-Negotiable Sanitizer Gate:** Stage 3 is the **sole output exit** of `internal/extract/dsl/`. Every emitted document unconditionally passes through:
  1. `SanitizeScrapedMeta` on `Title`, `Description`, `Author`, and `PublishedTime`;
  2. GFM table-cell pipe/newline/control-character escaping on every table header and cell;
  3. `escapeDangerousRawHTMLOutsideFences` and dangerous URL scheme stripping (`javascript:`, `vbscript:`, `data:`, `file:`, `blob:`) on all Markdown and `Links[]`.
  No adapter or primitive can opt out of Stage 3 sanitization.
- **Links from converted HTML (`vars.<name>.collectLinks: true`):** a top-level var that converts HTML (`format: html_to_md` or an `htmlToMd` step) can also emit the hyperlinks found during that conversion into `doc.Links`. The links come from the same `ExtractHTMLDocumentFull` pass the legacy Go formatters used, so they are resolved against the page URL in the same way. Each link then passes the shared link gate: https only, no whitespace, deduplicated, capped at `MaxEmittedLinks`. Links from a conversion that produced empty Markdown are dropped. Collected links come after `preserveBodyLinksFromVar` and before `linksVars`; several collecting vars contribute in sorted var-name order. Both compilers reject `collectLinks` without an HTML conversion, and on `itemVars`. A shared case table (`dsl/testdata/collect_links_validation_cases.json`) is checked by Go and by the hub compiler.
- **`emit.bulletsAsBlocks: true`:** joins bullet lines with a blank line instead of a newline, so each `**Label**: value` line is its own Markdown paragraph. Legacy formatters that built `mdParts` joined with `"\n\n"` produce this layout.

#### 3.2.1 Structured conditions everywhere (`ConditionSpec`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P3)

One `ConditionSpec` shape is used by `when` steps, collection/section `filter.all|any`, `guard.rejectWhen` / `guard.requireWhen` and `variants[].when.condition`.

```yaml
guard:
  rejectJsonError: true
  rejectWhen:                        # reject when ANY condition holds
    - { field: status, op: equals, value: ERROR, ignoreCase: true }
  requireWhen:                       # reject unless EVERY condition holds
    - { field: features, op: lenGte, num: 1 }
variants:
  - when:
      hasPath: results
      condition: { field: results, op: lenEq, num: 1 }   # single-item layout
    extract: { ... }
vars:
  purposeLine:
    coalesceVars: [ purpose ]
    steps:
      - op: when
        when:
          all:
            - { var: purpose, op: truthy }
            - { var: purpose, op: notEquals, valueVar: desc }   # compare two vars
          not: false
        then: "{purpose}"
        else: ""
```

- **Leaf:** `field` (dot-path) or `var` (Stage 2 var) or the current value, compared with `op` against `value`, `values`, `num` or `valueVar`.
- **New ops:** `matches` (RE2, pattern ≤ 512 bytes, subject capped at 64 KiB, `ignoreCase` adds `(?i)`); `lenEq` / `lenGte` / `lenLte` (array length, object key count, or string rune count; missing is 0); `prerelease` (no operand: the value parses as a P9 version with a pre-release tag, §3.3.4).
- **Groups:** `all: [...]` and/or `any: [...]` with no `op`. Every `all` child must hold; if `any` is set, at least one `any` child must hold. `not: true` negates a leaf or a group.
- **Bounds:** group depth ≤ 3 and ≤ 16 leaves per tree, enforced by both compilers (`dsl.ValidateConditionTree`, `validateConditionV2`) and pinned by `TestDSLV2ConditionOpsSchemaAndCompilerAgree`. Evaluation past depth 3 fails closed.
- **Guards and variants** run before Stage 2 vars exist, so `var` and `valueVar` are rejected there. Their `field` paths resolve against the parsed root (which may be an array: `0.id`).

#### 3.3.1 Typed record fields (`recordTypes`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P1)

`recordFields` values are string templates. `recordTypes` is an optional sibling map, on `emit` and on every section. It gives a record key a JSON type:

```yaml
recordFields:
  name: "{name}"
  stars: "{stars}"
recordTypes:
  stars: int                       # shorthand for {type: int}; coerces the template result
  archived: bool
  topics: {type: array, path: topics, keepEmpty: true}   # raw JSON value at a row/root dot-path
  labels: {type: array, path: labelCsv, sep: ","}        # split a string on sep
```

| `type` | Accepts | Emits |
| --- | --- | --- |
| `string` (default) | any scalar | trimmed string; empty is invalid |
| `int` | numbers or numeric strings within int64 | JSON integer |
| `number` | numbers or numeric strings; NaN/Inf are invalid | JSON number |
| `bool` | native bool, or `"true"`/`"false"` (case-insensitive) | JSON boolean |
| `array` | JSON array (scalar elements kept; objects, nested arrays and nulls dropped), or a string split on `sep` | flat JSON array, at most 256 elements; an empty array is invalid |

- The record's keys are the union of `recordFields` and `recordTypes`. A typed key with no `path`/`paths` reads its `template` (if set on the `recordTypes` entry, `<= 256` bytes) or its `recordFields` template; when `path`/`paths` miss, `template` acts as fallback (including inside `type: objects` sub-fields, where `firstOnly: true` restricts evaluation to element `0`, `itemVars` evaluates up to `16` element-local Stage 2 vars per object element, and `whenVar` filters elements before `maxItems`). A typed key with neither is skipped.
- An invalid value is omitted. It becomes JSON `null` instead when the field has `keepEmpty: true` or the scope has `keepEmptyRecordFields: true`, or the type's empty JSON value (`""` for `string`, `[]` for `array`/`objects`, `{}` for `map`) when `defaultEmpty: true` is set (`defaultEmpty` cannot be combined with `keepEmpty`, `omitEmpty`, `preserveNewlines`, or `inline`). `omitEmpty: true` on a field always omits it, even under `keepEmptyRecordFields` (it cannot be combined with `keepEmpty`).
- Stage 3 still applies. Record strings and string array elements get the standalone record string sanitizer (`preserveNewlines: true` on a `string` `recordTypes` entry keeps `\n` line breaks while still stripping smuggling characters, escaping `<`, dropping executable URI schemes, and neutralizing unsafe Markdown link destinations). An element emptied by sanitization is dropped, and an array left empty is removed.
- Compiler bounds: at most 64 keys per map, `path` at most 256 bytes, `sep` at most 16 bytes. The Go validator (`validateDSLV2SpecGo`) and the JSON schema (`DSL_V2_RECORD_TYPES`) are pinned together by `TestDSLV2RecordTypesSchemaAndCompilerAgree`.
- `pagination.totalPath` may now point at an array; its length becomes the total.

#### 3.3.2 Shared blocks across variants (`defaults`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P10)

The manifest compiler bans YAML anchors and merge keys. A spec can therefore declare one `defaults` block, which its variants, its own body and its `fallback` inherit:

```yaml
dslV2:
  defaults:
    source: { kind: json }
    vars: { title: { paths: [ locations.0.name ] } }
    emit: { titleTemplate: "{title}", sections: [ { arrayPath: locations } ] }
    section:                     # merged into every emit.sections[] entry of each branch
      heading: Locations
      limit: 25
      itemVars: { name: { paths: [ name ] } }
      columns: [ { header: Name, template: "{name}" } ]
  variants:
    - when: { isArray: locations }
      extract: {}                # inherits everything
    - when: { isArray: stores }
      extract:
        vars: { title: { paths: [ stores.0.name ] } }   # replaces one vars entry
        emit: { sections: [ { arrayPath: stores } ] }   # replaces the sections list; `section` still fills each entry
    - when: { checkRootArray: true }
      extract:
        source: { json: { wrapRootArrayAs: locations } } # `kind` is still inherited
```

Allowed keys: `guard`, `source`, `collections`, `vars`, `emit`, `section`. Any other key is a compile error.

**Precedence (the branch always wins):**

| Key | Merge |
| --- | --- |
| `guard`, `source`, `emit`, `section` | Per key. A key the branch sets replaces the default's value whole: `emit.pagination`, `source.json` and similar nested blocks are not deep-merged. `false`/`0` set by the branch still win. |
| `vars`, `collections`, `emit.recordFields`, `emit.recordTypes`, `section.itemVars`, `section.recordFields`, `section.recordTypes` | Per entry. A branch entry replaces the default entry of the same name whole. |
| Lists (`emit.sections`, `bullets`, `columns`, `paths`, ...) | Replaced, never concatenated. |
| Nested `defaults` (a variant that has its own `defaults` or `variants`) | The parent's block is merged under the nested one, so the nearer `defaults` wins and its own variants receive the result. |

- **Who inherits:** every `variants[].extract`, the `fallback`, and the spec's own body. The own body inherits only when it has its own `source` or has no variants. A dispatch-only spec (variants and no `source`) therefore never gains a runnable body by accident: a payload no variant matches still fails.
- **No deletion:** a branch cannot remove an inherited key. Factor the key out of `defaults` instead.
- **Resolution:** `defaults` is resolved when the spec is decoded from JSON, in both the Go loader and the WASM module. The decoded `dsl.Spec` always has `Defaults == nil`, and `validateDSLV2SpecGo` rejects an unresolved block. Every bound is checked on the merged branches, so a bad value that arrives only through `defaults` is still rejected. The expanded spec is capped at 1 MiB (`dsl.MaxDefaultsExpandedBytes`).
- **Agreement:** the JS schema generator's `defaults` key set and `dsl.DefaultsSpec` are pinned together by `TestDSLV2DefaultsSchemaAndCompilerAgree`. `FuzzDSLDefaults` checks that resolution is idempotent, bounded and panic-free.

#### 3.3.3 Data-driven table columns (`autoColumns`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P7)

A collection-backed section can take its table columns from the data instead of a fixed `columns` list:

```yaml
sections:
  - heading: Dataset Records
    arrayPath: data
    autoColumns:
      from: labels                 # firstRowKeys | unionKeysFirstN | labels
      labelsPath: meta.labels      # optional { key: label } map; also names the headers
      pinFirst: [ record_date ]
      exclude: { prefixes: [ ":@" ], keys: [ id ] }
      fallback: { from: firstRowKeys }   # tried when the primary source yields no keys
      maxCols: 6
      cellMaxChars: 160
      records: { keys: columns }   # or { keys: row, maxFields: 12 }
```

| Key | Meaning | Bounds / default |
| --- | --- | --- |
| `from` | `firstRowKeys`: the first row's keys. `unionKeysFirstN`: keys of the first `firstN` rows, in first-seen order. `labels`: keys of the `labelsPath` map that the first row has. | required |
| `firstN` | Rows scanned by `unionKeysFirstN` (only valid there). | 1..50, default 5 |
| `exclude.prefixes` / `exclude.keys` | Keys dropped before ordering (and from `records.keys: row`). | ≤ 16 non-empty entries each |
| `pinFirst` | Candidate keys moved to the front, in this order. Keys that are not candidates are ignored. | ≤ 16 |
| `fallback` | One more key source (`from`, `firstN`, `exclude`, `pinFirst`; no nesting). | |
| `labelsPath` | Root-relative plain path (no `[*]`, wildcard `.*.` map merge allowed) to a `{ key: label }` map. Required by `from: labels`. | ≤ 256 chars |
| `labelField` | Optional plain sub-field (no `[*]`) read from object entries of the `labelsPath` map (e.g. `description` on DKAN `schema.*.fields`). | ≤ 64 chars |
| `maxCols` | Column cap, applied after `pinFirst`. | 1..32, default 8 |
| `headerMaxChars` / `cellMaxChars` | Truncation, in UTF-16 units. | ≤ 1000, defaults 64 / 160 |
| `emptyValue` | Cell text for a missing, null, object, array or blank value. | ≤ 64 chars, default `-` |
| `records` | Emit each rendered row as a record. `keys: columns` (default) uses the column keys; `keys: headers` uses the resolved plain column headers; `keys: headersSnake` uses lowercase underscore header identifiers (`col1..colN` fallback); `col0Key` (`1..64`-char ASCII identifier on `headers` / `headersSnake`) overrides column 0's record key; `keys: row` uses every row key after `exclude`, sorted, up to `maxFields` non-empty values (`keepEmptyValues: true` keeps empty strings for keys present on the row while omitting absent keys). `maxChars` truncates values. Auto fields are written after `recordFields` / `recordTypes`, so a data key of the same name wins. | `maxFields` ≤ 32, `maxChars` ≤ 1000 |

- **Order:** each row's keys are visited in sorted order, so the result never depends on map iteration (JSON objects decode to Go maps, so source key order is not available).
- **Rows:** keys come from the section's rows after `filter`, `dedupe` and `sort`, before `limit`; non-object elements are skipped. With no keys, or no row passing `requireItemVar`, the section is skipped, or fails the page with `failIfEmptyRows`.
- **Cells and headers:** plain text. Tags are stripped, entities decoded, invisible characters dropped, whitespace collapsed and Markdown brackets escaped. A header uses the label when the labels map names the key, else the key.
- **Exclusive with:** `columns`, `itemTemplate`, `itemBlockTemplate`, `groupBy`, `subsectionsArrayPath`, `listArrayPath`, `textVar`, `treeComments` and `kvTable`.
- **Work:** at most 512 keys are read from one row and at most 50 rows are scanned, so key resolution is linear in the bounded input.
- **Agreement:** `dsl.ValidateSectionAutoColumns` and the compiler's `validateSectionAutoColumnsV2` return the same messages from one case table (`internal/extract/dsl/testdata/auto_columns_validation_cases.json`). `hub/test/adapter-dsl-auto-columns.test.ts` also pins `DSL_V2_AUTO_COLUMNS_LIMITS` to the Go constants. `FuzzDSLAutoColumns` checks that output is deterministic, valid UTF-8 and never wider than `maxCols`.
- **`pagination.returnedVar`:** a var whose number becomes `{_returned}` and the page's `returned` count, for a detail page that renders one record but no row section.

#### 3.3.4 Version ordering (`sort.type: version`, `op: prerelease`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P9)

Picks "the newest stable version" from a list of version strings without Go. Code: `internal/extract/dsl/version.go`.

```yaml
collections:
  verAll:    { arrayPath: versions, scalarRows: true }        # ["1.2.0", "1.10.0rc1", ...] -> [{_value: "1.2.0"}, ...]
  verStable:
    arrayPath: verAll
    filter: { all: [ { field: _value, op: prerelease, not: true } ] }
    sort: [ { field: _value, dir: desc, type: version } ]
    limit: 1
vars:
  ver: { paths: [ verStable.0._value, latest_version ] }
```

- **Grammar** (after trimming): `[v|V] core [sep tag] [+build]`.
  - `core`: 1–16 numeric segments joined by `.`, each at most 64 digits. A `.` not followed by a digit ends the core.
  - `tag`: one optional `-`, `.` or `_`, then `[0-9A-Za-z._-]`. It is split into identifiers on `.`, `-` and `_` and at every letter/digit boundary (`rc10` → `rc`, `10`), then lowercased. At most 16 identifiers; an empty identifier does not parse.
  - `build`: after `+`, `[0-9A-Za-z.-]+`. It only breaks the final tie.
  - Anything else does not parse: empty, more than 256 bytes, no leading digit, or other characters.
- **Pre-release:** a tag with any identifier in `a, alpha, b, beta, c, rc, cr, pre, prerelease, preview, dev, snapshot, nightly, canary, m, milestone, ea, insiders, next, experimental, unstable`. Any other tag is a post-release qualifier (`1.0.0-1`, `3.2.post1`, `4.0.0.RELEASE`).
- **Order:** core segments numerically (missing segments are 0); then pre-release < no tag < post-release; then tag identifiers (numbers numerically, words lexically, a number below a word, a prefix below a longer tag, so `rc` < `rc.2` < `rc.10`); then the trimmed string bytewise, so distinct strings never tie. The order is total on parseable values. In a sort, parseable values come first in both directions, and values that do not parse keep their input order.
- **`op: prerelease`:** true when the value parses and has a pre-release tag. It takes no `value`, `values`, `valueVar` or `num`. Combine with `not: true` for "stable".
- **`scalarRows: true`** (collections with `arrayPath`/`arrayPaths`): string, number and boolean elements become `{ _value: <element> }` rows instead of being skipped, and a lone scalar at the path becomes one row. `null` and nested arrays are skipped; objects stay rows.
- **`pagination.totalOnly: true`:** the page reports `total` alone. `returned`, `truncated` and the derived cursor stay unset. It needs a total source (`totalPath`, `totalVar`, `totalFromCollection` or `defaultTotal`) and cannot be combined with `returnedVar`, `omitFalseTruncated`, `cursorMode` or `idField`.
- **Sort & collection ranking extensions (batch 26):** `sort` keys also accept `type: semverCore` (matching the 1..6 numeric-segment `max`/`min` order from batch 23), `paths: [...]` (1..8 fallback dot-paths, mutually exclusive with `field` and `when`), `when: <ConditionSpec>` (boolean predicate sort key, mutually exclusive with `field`/`paths`/`type`/`order`/`pattern`/`plainMaxChars`), `order: [...]` (1..32 case-insensitive rank strings on `str` keys; unmatched sort after listed values in `asc` and before in `desc`), `pattern` (RE2 guard ≤ 512 bytes on `str`/`version`/`semverCore` keys; non-matching trimmed values normalize to `""`), and `plainMaxChars` (1..32,000 P29 `plainField` pre-normalization on `str`/`version`/`semverCore` keys). Collections (and sections) also accept `reverse: true` (after `sort`, before `pinFirst`/`limit`) and collections accept `pinFirst: { when } | { fromCollection, keyField }` (pinning the first matching row in-place or placing row 0 of `fromCollection` at index 0 while deduplicating matching `keyField` rows).
- **Validation:** `sort` lists (collections and sections) allow at most 8 keys, each with a `field` (or `paths` or `when`), `dir` of `asc`/`desc` and `type` of `str`, `num`, `date`, `bool`, `version` or `semverCore`. `dsl.ValidateSortKeys` / `dsl.ValidatePagination` and the compiler's `validateSortKeysV2` / `validatePaginationV2` return the same messages from one case table (`internal/extract/dsl/testdata/version_validation_cases.json`); `hub/test/adapter-dsl-version-order.test.ts` pins `DSL_V2_VERSION_LIMITS` to the Go constants. `FuzzDSLVersionOrder` and `FuzzDSLSortBatch26` check the parse bounds, antisymmetry/transitivity, stability, and idempotence.

#### 3.3.5 Small primitives (`findAll`, `caseInsensitive`, `headingTemplate`, `sanitizeUntrusted`, [PRIMITIVES-RFC](../dsl/PRIMITIVES-RFC.md) P14–P17)

- **`regex` `mode: findAll`** (P14) returns every match, or capture `group`, as a list. Options: `case: lower | upper`, `dedupe`, `limit` (0–4096), and `maxMatches` (scan cap, default and maximum 4096). No match gives `""`.
- **`caseInsensitive: true`** (P15) on vars with `paths` or `lenOf`, and on collections with `arrayPath` / `arrayPaths`. Exact keys are tried first. Only if none resolves is each segment matched by case folding, and the smallest folding key wins.
- **`emit.headingTemplate`** (P16) sets a Markdown H1 that differs from `title`. It expands with vars, params, `{_returned}` and `{_total}`, is sanitized and bracket-escaped, falls back to the title when empty, and is at most 512 bytes. **`pagination.omitTruncated`** reports `total` and `returned` without `truncated`.
- **`op: sanitizeUntrusted`** (P17) is for third-party text, in this order: strip smuggling characters and tags, decode entities, rewrite `javascript:` / `vbscript:` / `data:` / `file:` / `blob:` to `blocked:`, then run the Go scraped-Markdown sanitizer, which is injected through `SanitizerHooks`.
- **Validation:** `dsl` and the compiler return the same messages from one case table (`internal/extract/dsl/testdata/small_primitives_validation_cases.json`). The fuzz targets are `FuzzRegexFindAll`, `FuzzGetByDotPathFold` and `FuzzSanitizeUntrusted`.

#### 3.3.6 Positional tuples, JSON-in-JSON fields, unquoted TSV & typed-record sub-field options (batch 36)

- **`source.json.parseJsonFields`** (`<= 4` `{ path, intoField }` entries): decodes a bounded JSON string (`<= 256 KiB`, depth `<= 16`, keys `<= 4,096`) at a plain root `path` (no `[*]`) into `intoField` on the Stage 1 root object so downstream `collections`, `vars`, and `emit` read nested JSON-in-string envelopes natively.
- **`source.delimited` raw-TSV options (`disableQuotes`, `skipShortRows`, `nullValues`):** `disableQuotes: true` (mutually exclusive with `strictQuotes`) splits physical lines directly on `sep` without RFC 4180 quote parsing (for bulk TSVs containing literal `"` characters); `skipShortRows: true` drops data rows with fewer fields than the header; `nullValues: [...]` (`1..8` tokens of `1..16` bytes, e.g. `\N`) blanks sentinel cells after blank-row detection.
- **`collections.*.tupleRows`** (on `arrayPath`/`arrayPaths`, mutually exclusive with `asArray` and `scalarRows`): projects 2D positional tuple arrays (`[[v0, v1, ...], ...]`) into row objects keyed by `col0`/`col1` (default), by row 0 (`headerFromFirstRow: true`), or by `columnsPath` (with `emptyHeaderFallback`, `defaultFirstHeader`, `defaultHeaderFallback`, `maxCols <= 32`, `headerMaxChars <= 1000`, `minLength <= 32`), and records the resolved header order for `autoColumns: { from: firstRowKeys, order: document }`. With `tupleField` + `columnsPath`, zips each object row's positional array at `tupleField` into `intoField` (default `_tuple`).
- **`recordTypes[*]` extensions (`paths`, `steps`, `unwrapField`, `unlessField`):** `paths` (`<= 8`, mutually exclusive with `path`) tries candidate dot-paths in order; `steps` (`<= 8`, scalar fields only) runs Stage 2 scalar steps before coercion; `unwrapField` (`type: objects` only) unwraps `el[unwrapField]` when it is an object before reading sub-fields; `unlessField` (`type: objects` sub-fields only, non-chained sibling reference) skips the sub-field when the named sibling already coerced to a value.

#### 3.3.7 Tree flattening, dynamic maps, rich-text ASTs, XML ancestor inheritance & CSV preamble headers (batch 37)

- **`collections.*.unnest[*].includeParent`, `collections.*.stopWhere` & `collections.*.keepLast`:** `includeParent: true` (mutually exclusive with `keepParent`) emits a shallow copy of each parent row (with `childPath` omitted) immediately before its unnested child rows, producing bounded pre-order DFS tree flattening when chained across stages; `stopWhere` (`ConditionSpec`, evaluated right before `filter`) truncates the collection strictly before the first matching row; `keepLast: true` (requires `limit > 0`) slices the trailing `limit` rows in original order instead of the leading `limit` rows (for oldest-first chronological time-series).
- **`recordTypes[*]` `type: map` (`inline`):** coerces a JSON object (or an array of `{ keyField, ... }` entry objects when `keyField` is set) at `path` / `paths` (`"."` reads the active row/object itself; `mergePaths: true` merges across multiple `paths`) into a sanitized `map[string]any` of string values in sorted key order, bounded by `maxItems` (`1..64`, default `32`), optional `valuePaths` (`<= 8`, `""` or `"."` for scalar self), optional `excludeKeys` (`<= 8`, case-insensitive), per-value `steps` (`<= 8`), and optional top-level `inline: true` (merges coerced keys directly into the emitted record without overwriting explicit `recordFields`).
- **`op: treeText` scalar step:** flattens bounded recursive rich-text ASTs (Atlassian ADF, ProseMirror, Lexical, EditorJS; `textKey` default `"text"`, `childrenKey` default `"content"`, `sep` default `" "`, `maxDepth` `1..12` default `8`, capped at `512` visited nodes) while passing plain strings straight through.
- **`source.xml.tree.select.<name>.ancestorFields`:** copies up to `4` `{ tag, field }` scalar values from the nearest enclosing `tag` ancestor's preceding `field` child onto each selected XML tree node (e.g. KML `<Folder><name>` onto nested `<Placemark>` descendants).
- **`source.delimited` preamble headers & `minNonEmptyCells` (`headerFirstCell`, `preambleField`, `headerFallbackKeys`, `minNonEmptyCells`):** scans up to `16` non-empty preamble rows until column 0 (trimmed, trailing `:` stripped) matches an entry in `headerFirstCell` (`1..8` tokens, case-insensitive), optionally captures preceding key rows into `rootObj[preambleField]` (`lower(col0) -> col[1:]`), falls back to `headerFallbackKeys` (`1..4` preamble keys) when the matched header row's columns `1..N` are blank, and skips data rows with fewer than `minNonEmptyCells` (`0..64`) non-empty trimmed cells.
- **`source.html.cleanPreset: "html_document"`:** runs main-content HTML-to-Markdown extraction (`OnlyMainContent`, `IncludeImages`) on static HTML twin documents, falling back to `emit.titleTemplate` when `<title>` is absent.

#### 3.3.8 Commerce & relational twin primitives (batches 38–39)

- **Built-in URL context variables (`{origin}`, `{twinFetchUrl}`), `op: urlQuery` & `urlEncode` `mode: component`:** `{origin}` binds lowercased `scheme://host` from `Input.URL`, and `{twinFetchUrl}` binds `Input.FetchURL` on twin upgrades; `urlQuery` (`mode: get | set | delete`, `key`, `map`, `ifAbsent`, `values`, `default`) reads, sets, or deletes URL query parameters deterministically; and `urlEncode`/`urlDecode` adds `mode: component` (ECMA-262 `encodeURIComponent`).
- **`guard.rejectStrictJsonError: true`:** strict REST error-envelope guard rejecting `success == false`, truthy/non-empty error keys, numeric status/code `>= 400`, or `code` prefixed by `rest_` regardless of sibling payload keys.
- **`source.json.resolveRefs` (`<= 4` entries):** Stage 1 relational foreign-key hydration against `poolPath` or per-scope `poolField` (optional `poolWhere`) indexed by `poolKeyFields` or `poolArrayKeyField`, writing resolved pool objects to `intoField` on the scope object or `targetIntoField` on each reference object.
- **`collections.*.treeWalk` & `collections.*.join`:** `treeWalk` flattens bounded recursive JSON object trees (`rootPaths`, `maxDepth <= 16`, `maxNodes <= 2000`, `includeRoot`, `childrenKey`, `orderKey`, `walkObjectFields`, `skipKeys`, `skipKeyPrefixes`, `requireKey`) with `_key`, `_path`, and `_depth`; `join` left-joins against another declared `fromCollection` by `keyField` / `foreignField` (optional RE2 `keyPattern`) into `intoField`.
- **Typed commerce records, page-level pagination, Editor.js/Markdown-escape steps & scoped DOM readers:** `recordTypes` adds `template`, `defaultEmpty`, `firstOnly`, `whenVar`, and `itemVars`; `pagination` adds `nextCursorVar` and `pageInfo` (`pageVar`, `limit`/`limitVar`, `nextUrlVar`, `onlyWhenTruncated`); `treeText` adds `mode: editorjs`; `plainField` adds `mode: escapeMarkdown`; `htmlToMd` adds `publicHttpsImagesOnly: true`; and `selectAll.fields[*]` adds scoped `dlKv` and `cssAllAttr`.

#### 3.3.9 HTML shared route specs, WAF/title hygiene & `selectAll` `excludeCss` / `withinCss` (batch 40)

- **P35 top-level `dslV2` inheritance for `htmlRoutes[]`:** an `htmlRoutes[]` entry with `mode: "dsl_v2"` and omitted `dslV2` inherits the manifest's shared top-level `dslV2` spec (allowing `routes[]` and `htmlRoutes[]`, or multiple `htmlRoutes[]`, to share one spec and serialize once in `SharedRouteDSLV2AsAuthored`).
- **`guard.rejectWafProbe: true`, `op: rejectNegativeTitle` & `op: cleanCompositeTitle`:** `rejectWafProbe: true` runs the 18-needle Cloudflare/Akamai/Incapsula/maintenance 64 KiB probe guard in O(n); `rejectNegativeTitle` blanks strings whose lines match standard HTTP error, challenge, maintenance, error-separator, or optional `values` (`<= 32` entries) titles; `cleanCompositeTitle` splits composite page titles on ` : ` / ` | ` / ` - `, drops bare generic shell words and optional `values` tokens, and rejoins surviving segments with `" — "`.
- **`source.html.selectAll.<name>.excludeCss` & `withinCss`, `source.html.jsonLd.<name>.types: ["*"]` & dotted `humanDate`:** `withinCss` (`1..256` B CSS selector) scopes `selectAll` to the first matching container element; `excludeCss` (`1..16` CSS selectors) skips matched subtrees during `selectAll` before counting `maxItems`; `types: ["*"]` matches all visited JSON-LD object nodes regardless of `@type`; and `humanDate` parses dotted month abbreviations (`"Jan. 2, 2006"`).

#### 3.3.10 Multi-table & spacer-tolerant KV HTML table readers (batch 41)

- **`source.html.tables.<name>.allTables` & `slidingPairs` (also on `source.json.htmlFragments[].tables.<name>`):** `allTables: true` scans up to `100` matching `<table>` elements in document order (bounded by `maxRows <= 500` total rows) instead of stopping after `doc.first(css)`, handling government and county-assessor pages that split key-value summaries across multiple layout/datalet tables; `slidingPairs: true` (valid only when `mode: "kv"`) inspects every adjacent `(col[i], col[i+1])` cell pair in each row instead of fixed even pairs `(col[0], col[1])`, `(col[2], col[3])`, tolerating leading or middle layout spacer cells (`<td>&nbsp;</td>`).

#### 3.3.11 Singular typed record sub-objects, bracket-balanced JS arrays, array-descending `treeWalk` & scalar `splitSep` (batch 42)

- **`recordTypes[*]` `type: object`:** coerces a JSON object (or the first kept object element of an array, or `.` on the active row/root scope) into a single sanitized `map[string]any` sub-object typed by `fields` (`1..32` sub-fields, nesting up to `MaxRecordObjectDepth = 2`, sharing `unwrapField`, `whenVar`, `itemVars`, `defaultEmpty`, `keepEmpty`, `unlessField`, `firstOnly`, and the `MaxRecordObjectCells` per-record budget with `type: objects`; `maxItems` and `sep` are rejected).
- **`source.html.jsObjects.<name>.allowArray: true` (P26):** extends the linear quote/escape-aware balanced JS literal reader to accept either `{...}` (`map[string]any`) or `[...]` (`[]any`), selecting whichever delimiter opens first (or immediately after `=` / `:` when `assign: true`) and decoding under the same `maxBytes` (`<= 1,500,000`) and `maxDepth` (`<= 64`) bounds.
- **`collections.*.treeWalk.walkArrays: true`:** when `walkObjectFields: true`, also descends into array-valued fields (and nested arrays or array-valued `rootPaths`) up to `maxDepth` and `maxNodes`, visiting object elements at `path[i]` (for Next.js / React Query / tRPC dehydrated query arrays).
- **`collections.*.splitSep` (`1..16` bytes, requires `scalarRows: true`):** splits a string scalar at `arrayPath` / `arrayPaths` on `splitSep` into non-blank `{"_value": part}` rows (`<= MaxCollectionItems`) while leaving array values on the standard `scalarRows` path.
- **`ConditionSpec.fields` (`1..16` non-empty dot-paths of `<= 256` bytes, mutually exclusive with `field` and `var`):** multi-field OR shorthand on condition leaves (`guard.rejectWhen`, `requireWhen`, `filter`, `preferWhere`, `stopWhere`, `variants[].when.condition`, `steps[].when`); holds when any listed field satisfies `op` / `fieldTypes` / `caseInsensitive` (before `not` negation).

#### 3.3.12 Header-keyed table records, ancestor headings & Nuxt flat-array script state (batches 44–45)

- **`autoColumns.records.keys: "headers" | "headersSnake"` + `col0Key` & `autoColumns.defaultFirstHeader`:** keys `from: "headerRow"` (or labeled `autoColumns`) records by resolved plain column headers or snake_case header identifiers (with optional `col0Key` override for column 0), and labels blank column-0 header cells via `defaultFirstHeader` (`<= 32` chars).
- **`source.html.tables.<name>.minCols` & `rowHrefField`, and `sections[].tableSeparator: "compactTrailingSpace"`:** `minCols` (`0..32`) skips narrow layout tables; `rowHrefField` captures the first non-anchor `<a href>` per row; and `"compactTrailingSpace"` emits `|---|---| ` table dividers.
- **`source.html.jsObjects.<name>.locate[].maxOccurrences`, `source.html.nuxtData.<name>` & `guard.gateChallengePlatform`:** `maxOccurrences` (`0..32`, default `1`) retries multi-occurrence global assignments past empty `{}`/`[]` initializers; `nuxtData` (`<= 4` entries, `maxBytes <= 1,500,000`, `maxObjects <= 200`, depth `<= 4`) hydrates Nuxt 3 / `devalue` flat-indexed `<script id="__NUXT_DATA__">` arrays on `source.html`; and `gateChallengePlatform` exempts passive Cloudflare script tags on `>= 16 KiB` or rich-body content pages.
- **`guard.rejectShellProbe`:** probe needles that reject only when the page has no rich-body marker (JSON-LD, `<h1`, `<article`, `<table`, Next/Nuxt state): the conditional empty app-shell check, unlike the unconditional `rejectAnyProbe`.
- **`source.html.selectAll.<name>.parentHeading` & `sections[].groupBy.compactHeading`:** `parentHeading: { parentCss, headingCss, intoField }` attaches the nearest matching ancestor's heading text to each `selectAll` item (also in `htmlFragments`); `compactHeading: true` renders single-newline `### <group>\n` list/table group headers.

#### 3.3.13 Exact JSON-LD types, references & small-page guard (batch 46)

- **`source.html.jsonLd.<name>` `exactTypes`, `nested` & `resolveRefs`:** whole type names in priority order with the match in `_type`, objects nested inside the nodes, and `{"@id"}` references replaced along listed field paths.
- **`guard.rejectSmallPage`:** `[{ maxBytes, anyOf, unlessAny }]` refuses short pages that carry outage or empty-shell wording, and keeps long pages that only mention it.
- **`op: resolveUrl` `mode: encode` & `op: plainField` `mode: richMarkdown`:** Schema.org link and rich-text rules as steps.
- **`sections[].columns[].keepLink`:** accepted but no longer needed. Every table cell counts a link by its label and keeps the link target whole when the cell is cut.

#### 3.3.14 Empty app mounts with the card in the head (batch 47)

- **`guard.allowMountShell`:** keeps a page whose body is only an empty app mount when `requireVars` finds the card in the head. Needs `rejectNegativeShell` and `requireVars`.

#### 3.3.15 Microdata and replaced links (batch 48)

- **`source.html.jsonLd.<name>.microdata: true`:** when no JSON-LD node matches `types`, reads the page's Microdata items of those types as nodes of the same shape, so one spec covers both markups.
- **`emit.replaceLinks: true`:** the result holds only the links the spec collects (`linksVars`, `linkTemplates`, `collectLinkVars`). Without it the page's other links follow them. Needs `source.kind` `html` or `hydration`.

#### 3.3.16 JavaScript literals and text with lines (batch 49)

- **`source.html.jsObjects.<name>.locate[].jsLiteral: true`:** reads page state written as JavaScript (single quotes, bare keys, comments, trailing commas). Needs `assign`; not with `allowArray`. `maxBytes` goes up to 1,500,000 here and for `nuxtData`.
- **`op: plainField` `mode: textLines`:** plain text of an HTML fragment that keeps paragraphs and list lines.
- **`emit.headingTemplate` with `allowEmptyTitle`:** prints the heading also when the document has no title.

#### 3.3.17 JSON in marked script elements (batch 50)

- **`source.html.jsObjects.<name>.locate[].scriptTag: true`:** looks for the anchor in the opening tags of `<script>` elements that hold JSON and reads the element's whole body (`<script data-product-json>{...}</script>`). Not with `assign` or `allowArray`.
- **`source.html.jsObjects.<name>.locate[].attribute: true`:** takes the anchor as an attribute name and reads the JSON object in its quoted value (`<div data-product="{&quot;id&quot;:1}">`). Not with `assign`, `scriptTag` or `allowArray`.
- **`source.html.jsObjects.<name>.requirePaths`:** up to 4 dot-paths; an object where none of them has a value is skipped and the search goes on. Not with `allowArray`.

#### 3.3.18 Label pairs and headings outside a container (batch 51)

- **`source.html.selectAll.<name>.labelField`:** reads unmarked label and value siblings (`<div><p>Fork</p><p>Carbon</p></div>`). Matched elements with the same parent are taken two at a time: the first one's text goes into this field, the item is the second one. An element without a partner is dropped.
- **`source.html.selectAll.<name>.parentHeading` without `parentCss`:** the heading is the last `headingCss` element before the item in document order, for pages whose headings do not share a container with their items.
- **`cssHtmlToMd` on a `<table>`:** gives a Markdown table. Before batch 51 the rows lost their cells, because only the inner HTML was converted.
- **Text in converted HTML fragments:** a bracket the page wrote as an entity (`&#93;`) stays text. Before a `(` it could turn into a link.
- **Attribute values:** an entity name without `;` is decoded only when no letter, digit or `=` follows, as in browsers. `?v=1&section=2` was read as `?v=1§ion=2` before.
- **Pages over 2 MiB:** inline `data:` images are taken out before the 2 MiB read limit applies.

#### 3.3.19 Plain values in an unnested list (batch 52)

- **`collections.*.unnest[].scalarRows: true`:** a string, number or bool child becomes a `{"_value": child}` row with the stage's `parentFields`, as the collection option of the same name does for the source list. The option is off by default.
- **`emit.preserveBodyLinksFromVar`:** also takes a var that chooses its body by `coalesceVars`; the links are those of the chosen body.

#### 3.3.20 Posts, quotes and code files (batch 53)

Three options of a `selectAll` field, and one of `emit`. All are off by default.

- **`cssHtmlToMdExclude`:** leaves elements out of the conversion, as the var option of the same name does. Needs `cssHtmlToMd`.
- **`cssHtmlToMdQuotes: true`:** each `<blockquote>` becomes `> ` lines in its place, with its own paragraphs and the quotes inside it. Link syntax that a member typed as text stays text. Needs `cssHtmlToMd`.
- **`cssAllText.codeFile: <selector>`:** the matches are the lines of a code file. They are written as one code fence that keeps indentation and empty lines, with the language of the file name that the selector finds. `limit` is at most 2,000 lines; `join` and `dedupe` are not allowed with it.
- **`emit.preserveBodyLinksFromVar`:** also takes the name of a `selectAll`; the links are those of its converted fields.

#### 3.3.21 Next.js page data and objects keyed by id (batch 54)

- **`source.html.jsObjects.<name>.nextFlight: true`:** looks for the anchors in the joined `self.__next_f.push` strings of a Next.js App Router page, and puts text rows back where the object refers to them. Not with `scriptTag` or `attribute`.
- **`jsObjects` with `assign: true`:** also reads a state that the page writes as `JSON.parse('...')`.
- **`collections.*.unnest[].keyField`:** also reads an object of objects; each object is a row with its key.
- **List sections whose `requireItemVar` is `markdownFormatted`:** keep the paragraphs, lists and quotes of an item below the item.

#### 3.3.22 React streaming slots (batch 55)

- **`source.html.reactSuspense: true`:** before the page is read, each `<div hidden id="S:n">` that a `$RC("B:n","S:n")` call names is put where its `<template id="B:n">` placeholder stands, as `<div id="S:n" data-ef-suspense="1">`. A slot without a placeholder stays where it is, with the same mark. The guards see the page as sent. Not with `cleanPreset`.

---

## 4. Verification, Equivalence & Rollout Plan

1. **Small Grouped Primitive PRs (Phase 2.2):**
   - Batch A: Core `internal/extract/dsl/` pipeline + Stage 3 sanitized emitter + **mandatory `dsl: 1` <-> `dsl: 2` shared-primitive equivalence test suite** (translates all `136` existing pure-data routes across every shared primitive and runs both `dsl: 1` and `dsl: 2` against their recorded fixtures, asserting **100% byte-identical output**).
   - Batch B: Guards (`negative-shell-guard`), `multi-shape-dispatch`, zero-regex text ops, and `lookup-switch` / `coalesce`.
   - Batch C: Typed formatters (`date-format`, `currency-format`, `number-format`, `unit-bytes-duration`) + `parseJson`.
   - Batch D: Collection ops (`filter`, `dedupeBy`, `sort`, `groupBy`, `count`, `sum`) + `kvTable` + nested sections.
   - Batch E: Stage 1 HTML/XML/CSV readers (`selectAll`, `htmlTable` / `htmlDlKv`, `hydrationJson`, `xmlFeed`, `delimited`) + JSON Schema & compiler Levenshtein key-suggestion errors.
2. **Adversarial Input & Budget Tests on Every Batch:**
   - `2 MiB` adversarial payloads (10,000-element arrays, 100-deep nested JSON strings in `parseJson`, unclosed `<div>`/`<table>` tags, pathological UTF-8) asserting `< 50 ms` bulkhead execution and `<= 16.00 MiB` WASM startup memory.
3. **Byte-Identical Migration Batches (Phase 2.3, 10–25 Formatters/PR):**
   - Migrate the `52` `already-expressible` entry points first, then category batches as primitives land.
   - Every migrated formatter must produce **byte-identical output** on all recorded fixtures before its Go function is deleted; any unavoidable whitespace/formatting improvement is listed explicitly for user approval rather than changed silently.
   - CI enforces a ratcheting `--min-pure-data-pct` floor via `cmd/adapterinv --check`.

---

## 5. Decisions Requested from User (Approve or Adjust Before Phase 2.2 Execution)

1. **3-Stage `dsl: 2` Architecture & Top-20 Primitive Set (Sections 2 & 3):** Approve building `internal/extract/dsl/` (`dsl: 2`) with the 20 ranked cross-compatible primitives above while keeping `dsl: 1` untouched and tested for shared-primitive equivalence?
2. **Implementation Batching (Section 4.1):** Approve the 5 small primitive PR batches (Batches A–E) followed by 10–25 formatter/PR category migrations targeting **`>= 70%` pure-data routes** (with an empirical ceiling up to `95.36%`)?
3. **New Go Formatter Policy:** Approve requiring a 1-line `justification:` field in `adapter.yaml` whenever any new Go formatter (`uses: self/...` or `uses: shared/...`) is introduced once `dsl: 2` lands?
