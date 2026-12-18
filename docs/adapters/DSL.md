# Adapter DSL reference

A site adapter is a YAML file that tells EdgeFetch how to turn one site's pages, or the public API behind them, into
Markdown and typed records. This document describes the `dsl: 2` format. For the workflow around it (scaffolding,
recording, generated files, pull requests) see [ADAPTERS.md](../ADAPTERS.md).

An adapter contains no code. The Go engine in `internal/extract/dsl` interprets it, natively in the node and as
WebAssembly in the Cloudflare hub. The engine makes no network requests, and every loop, table and string in it has a
limit. When the spec does not fit the page, it returns nothing and the page goes through normal HTML extraction.

Three places define the format, and they win over this document if they differ from it:

- the structs in `internal/extract/dsl/types.go` and the files next to it;
- the validation in `internal/extract/dsl_v2_runtime.go`, mirrored in `hub/scripts/adapter-schema-and-docs.mjs`;
- `docs/adapters/adapter.schema.json`, which is generated and gives editors completion and inline errors.

Contents: [Example](#a-complete-example), [Life of a spec](#life-of-a-spec), [Manifest](#manifest), [Match](#match),
[Request](#request-twin), [Spec](#spec), [Guards](#guards), [Sources](#sources), [Paths](#paths),
[Conditions](#conditions), [Collections](#collections), [Variables](#variables), [Steps](#steps),
[Output](#output-emit), [Sections](#sections), [Records](#records), [Pagination](#pagination),
[Signed packs](#signed-adapter-packs), [Testing](#testing), [Converting old adapters](#converting-an-old-adapter).

## A complete example

This is `internal/extract/adapters/developer/first-epss/adapter.yaml`. It handles FIRST's exploit prediction API, which
returns JSON such as `{"status":"OK","total":1,"data":[{"cve":"CVE-2024-3094","epss":"0.942100000", ...}]}`.

```yaml
# yaml-language-server: $schema=../../../../../docs/adapters/adapter.schema.json
# Shared Go + TypeScript Declarative Site Adapter: FIRST EPSS (#316)
id: first-epss
name: FIRST Exploit Prediction Scoring System (EPSS)
category: developer
description: "Extracts CVE exploit probability scores, percentiles, and scoring dates from FIRST EPSS v1 JSON API."
domains:
  - api.first.org
auth_mode: pub
exampleUrls:
  - "https://api.first.org/data/v1/epss?cve=CVE-2024-3094"

routes:
  - match:
      hosts:
        - api.first.org
      exactSegments: false
      pathPrefix: /data/v1/epss
    twin:
      fetchUrl: "{requestUrl}"
      kind: json
      accept: application/json
      maxBytes: 2097152
    dslV2:
      guard:
        rejectJsonError: true
        rejectWhen:
          - all:
              - { field: status, op: truthy }
              - { field: status, op: notEquals, value: OK, ignoreCase: true }
        requireWhen:
          - { field: data, op: lenGte, num: 1 }
      source: { kind: json }
      collections:
        scores:
          arrayPath: data
          filter:
            all:
              - { field: cve, op: matches, value: '\S' }
          limit: 25
      vars:
        total:
          lenOf: data
          steps: [ { op: math, fn: max, args: [ ".", "{metaTotal}" ], decimals: 0 } ]
        metaTotal: { paths: [ total ] }
        scoreCount: { lenOf: scores }
        firstCVE: { paths: [ scores.0.cve ], sliceMax: 32, trim: true, upper: true }
        firstDate:
          paths: [ scores ]
          each:
            paths: [ date ]
            sliceMax: 48
            trim: true
            steps:
              - { op: regex, mode: replace, pattern: '^(.{4}-.{2}-.{2})(?s:.*)$', to: "$1" }
          limit: 1
        modelVer: { paths: [ model_version ], sliceMax: 48, trim: true }
        title:
          coalesceVars: [ scoreCount ]
          steps:
            - op: when
              when: { op: equals, value: "1" }
              then: "FIRST EPSS — {firstCVE}"
              else: "FIRST EPSS Exploit Prediction Scores"
      emit:
        titleTemplate: "{title}"
        publishedTimeVar: firstDate
        bullets:
          - { label: Model Version, template: "`{modelVer}`", whenVar: modelVer }
          - { label: Score Date, template: "{firstDate}", whenVar: firstDate }
        sections:
          - arrayPath: scores
            itemVars:
              cve: { paths: [ cve ], sliceMax: 32, trim: true, upper: true }
              epss5:
                paths: [ epss ]
                steps: [ { op: math, fn: max, decimals: 5 } ]
              epssPct:
                paths: [ epss ]
                steps: [ { op: math, fn: mul, args: [ ".", "100" ], decimals: 2 } ]
              pctPct:
                paths: [ percentile ]
                steps: [ { op: math, fn: mul, args: [ ".", "100" ], decimals: 2 } ]
              epssRaw: { paths: [ epss ], steps: [ { op: math, fn: max } ] }
              pctRaw: { paths: [ percentile ], steps: [ { op: math, fn: max } ] }
              epssDisp: { template: "{epss5} ({epssPct}%)", whenVars: [ epss5 ], default: "-" }
              pctDisp: { template: "{pctPct}%", whenVars: [ pctPct ], default: "-" }
              date:
                paths: [ date ]
                sliceMax: 48
                trim: true
                steps:
                  - { op: regex, mode: replace, pattern: '^(.{4}-.{2}-.{2})(?s:.*)$', to: "$1" }
              dateCell: { coalesceVars: [ date ], default: "-" }
            columns:
              - { header: CVE, template: "{cve}", code: true }
              - { header: EPSS Score, template: "{epssDisp}" }
              - { header: Percentile, template: "{pctDisp}" }
              - { header: Date, template: "{dateCell}" }
            keepEmptyRecordFields: true
            recordFields:
              cve: "{cve}"
              date: "{date}"
              epss: "{epssRaw}"
              percentile: "{pctRaw}"
            recordTypes:
              epss: { type: number, omitEmpty: true }
              percentile: { type: number, omitEmpty: true }
        pagination: { totalVar: total }
```

For `https://api.first.org/data/v1/epss?cve=CVE-2024-3094` it produces the title "FIRST EPSS — CVE-2024-3094", a bullet
with the score date, a table with one row, and one record:

```json
{ "cve": "CVE-2024-3094", "date": "2026-11-28", "epss": 0.9421, "percentile": 0.9995 }
```

How it works, from top to bottom (shorter examples below also come from real adapters, some cut to fit):

- `match` decides which URLs the route accepts. `twin` says what to fetch; here it is the requested URL itself.
- `guard` refuses error answers and empty results, so an unknown CVE does not become a page with no data.
- `collections` builds a cleaned list of rows. `vars` computes named text values from the document.
- `emit` places those values in a title, bullets, a table and records. `{name}` inserts a variable.

## Life of a spec

1. Match. The host selects candidate adapters through `domains`. An exact host is tried before a wildcard, and a
   `universalEngine` adapter is tried last. Within an adapter the first route whose `match` accepts the URL wins.
2. Request. A route in `routes` has a `twin`: EdgeFetch fetches that URL in place of the page. The request is an ordinary
   one, so robots rules, pacing and address checks apply to it. A route in `htmlRoutes` has no request of its own and
   reads the page that was already fetched.
3. Variant. If the spec has `variants`, the first one whose `when` holds is run in place of the main body. If none holds,
   the main body runs when it sets `source.kind`, and otherwise `fallback` runs.
4. Source. Checks that need only raw text run first. Then the reader parses the body into one object, the root.
5. Guards. The remaining checks run on the root.
6. Transform. Collections are built in dependency order and added to the root. Variables are evaluated
   after that, each one after those it refers to. A variable that refers to itself, directly or not, is empty.
7. Output. `emit` assembles Markdown, records, links and pagination. All of it leaves through one sanitizer.

Not every failure leads to the same place:

| What happened | Result |
|---|---|
| A raw-text guard fails (`requireAnyProbe`, `rejectAnyProbe`, `rejectSmallPage`, ...) | No output |
| The body does not parse | No output |
| `source.json.findInArray` finds no element | `fallback` runs |
| A guard on the parsed document fails | `fallback` runs |
| A `requireVars` variable is blank | No output |
| A `fallbackUnlessVars` variable is blank | `fallback` runs |
| The title is empty, unless `allowEmptyTitle` is set | No output |
| A section with `failIfEmptyRows` has no rows | No output |

A variant that matched and then failed does not hand over to the next variant. No output means the route did not handle
the page: another route or the normal HTML extraction takes it.

Text in `{braces}` resolves in this order: a variable, then a scalar field of the root, then a value captured from the URL.
The URL always provides `{requestUrl}`, `{twinFetchUrl}`, `{host}` and `{origin}` as well.

## Manifest

A manifest is YAML 1.2 without anchors, aliases or merge keys. Keys are ASCII and unique. An unknown key is an error that
names the file, line and column and suggests the nearest valid key.

| Field | Meaning and limits |
|---|---|
| `id` | Lowercase letters, digits, `-`, `_`; at most 64 characters. Same as the directory name. |
| `name`, `description` | Shown in listings. At least 2 and 10 characters. |
| `category` | `developer`, `genai`, `jobs`, `finance`, `public-records`, `research-health` or `commerce-social`. Same as the parent directory. |
| `dsl` | `2`. Required when routes share a top-level `dslV2`; set it in every new adapter. |
| `domains` | Exact hosts. A wildcard such as `*.example.com` must be listed in `APPROVED_WILDCARD_DOMAIN_PATTERNS` in `hub/scripts/compile-manifests.mjs`. Two adapters cannot claim the same host. |
| `exampleUrls` | One or more `https` URLs that the adapter handles. |
| `universalEngine` | The adapter applies to any host, after the host-specific ones. Its guards must then recognise the platform strictly. |
| `hashRoutes` | Match on the `#fragment` for single-page apps that route with it. |
| `completeOutput` | The output stands for the whole page. Without it, EdgeFetch adds the page text below an output that holds less than half of the page's words. |
| `auth_mode` | `pub`, `html`, `page-key` or `key`. |
| `requires_page_key_opt_in` | The route uses a key that the page itself publishes, and runs only when the operator allows that. |
| `min_interval_ms`, `max_concurrent` | Extra pacing for the host: 0 to 604800000, and 0 to 100. |
| `strict_robots` | The operator's robots bypass list does not apply. |
| `max_cache_ttl_ms` | Longest time a result may be cached: 0 to 604800000. |
| `user_agent_profile` | Name of a user agent profile, at most 128 characters. |
| `catalog` | `{ platform: shopify }` or `{ platform: woocommerce }`, for storefront catalog support. |

Routes take one of three forms:

- one route, with `match`, `twin` and `dslV2` at the top level;
- `routes`, a list in which each entry has a `match`, a `twin` and a `dslV2`;
- `htmlRoutes`, a list for pages that were already fetched. Each entry has an `id`, a `match`, `mode: dsl_v2` and a
  `dslV2`. A manifest can have both lists.

When a top-level `dslV2` stands next to `routes` or `htmlRoutes`, every route that names no implementation of its own uses
it. A route takes the shared spec whole or not at all; fields are not merged. An HTML route still sets `mode: dsl_v2`.
`bigcommerce-store` and `yext-locator` are small examples.

## Match

All fields that are present must hold. Path segments are compared without the leading slash.

| Field | Accepts the URL when |
|---|---|
| `anyOf` | One of the listed match blocks accepts it. |
| `hosts`, `excludeHosts` | The host is, or is not, in the list. |
| `hostSubdomain` | The host ends in `suffix`. The part before it goes into `param`, unless it is in `reserved`. |
| `hostMap` | The host maps to a value (`exact`, `suffixSubdomain`, `stripWww`), stored in `param`. |
| `pathSegments` | The segments match in order. An entry is a literal or a capture, see below. |
| `exactSegments` | There are no segments beyond those listed. |
| `minSegments`, `maxSegments` | The number of segments is in range. |
| `pathEquals`, `pathPrefix`, `pathSuffix`, `pathContainsSegment` | The path compares as the name says. |
| `queryParams` | Each listed parameter is present and valid, or `optional`. |
| `reservedFirstSegment`, `excludeSegmentSuffixes` | The first segment, or a segment ending, is not in the list. |
| `allSegmentsCharset` | Every segment uses the character set. |
| `optionalLeadingLocale` | As the other fields say, after an optional `/en` or `/en-us` is skipped. |
| `scanSegment`, `splitOnSegment` | A value is found at a variable position, or the path is cut at a delimiter segment. |
| `socrataHost`, `arcgisRestLayer` | The URL has the shape of a Socrata dataset or an ArcGIS REST layer. |

`defaults` gives captures a value when the URL has none. `derivedParams` computes a new one from another:
`{ name: { fromParam, transform } }`.

A capture has a `param` name and a `charset`, and can have `minLen`, `maxLen`, `allowValues`, `reserved`, `stripPrefix`,
`stripSuffix`, `optional`, `greedy` (takes the rest of the path) and `transform`. Query parameters use the same fields and
add `name` or `names` and `default`.

Common character sets are `alnum`, `alnum_dash`, `slug`, `pkg`, `digits`, `hex`, `url_seg` and `safe_subpath`. There are
special ones for identifiers such as `cve_id`, `arxiv_id` and `npm_pkg`; the schema lists them all. Use the narrowest one
that fits. Transforms are `lower`, `upper`, `pad10_zero`, `strip_leading_zeros`, `leading_digits`, `strip_dashes`,
`notion_uuid` and `after_first_dot`.

From `public-records/eur-lex`:

```yaml
match:
  exactSegments: true
  pathSegments:
    - legal-content
    - { param: lang, charset: alnum, minLen: 2, maxLen: 3, transform: upper }
    - TXT
  queryParams:
    - { name: uri, param: uri, charset: safe_subpath, minLen: 3, maxLen: 200 }
```

## Request (`twin`)

| Field | Meaning and limits |
|---|---|
| `fetchUrl` | `https` URL with `{param}` captures. `{requestUrl}`, `https://{host}/...` and `{origin}/...` are also valid. Port 443 only. |
| `kind`, `accept` | `json` or `text`, and the `Accept` header. |
| `maxBytes` | Largest body: 16384 to 4194304. |
| `setQueryParams`, `defaultQueryParams`, `forwardQueryParams` | Fixed parameters, parameters used when the URL has none, and names copied from the URL. |
| `overridePathIf` | Replaces the path with `newPath` when it is in `matchPaths`. |
| `rawPathParams` | Captures inserted without percent-encoding of `/`. |
| `method`, `requestBody`, `contentType` | `GET` or `POST`; body at most 16384 bytes. |
| `headers` | At most 8, 2048 bytes in all. Credentials, cookies, `Host`, `User-Agent` and proxy headers are refused. |
| `fallbackFetchUrl` | Second URL on the same host, fetched when the first yields nothing, for example because it exceeds `maxBytes`. |
| `notFoundText` | Text of 1 to 128 bytes that marks a not-found answer. |
| `companion` | One extra document for a `json` twin: `fetchUrl`, `intoField`, `accept`, `maxBytes` (4096 to 1048576). |
| `id`, `auth_mode`, `requires_page_key_opt_in` | Per-route values of the manifest fields. |

The target must share a registrable domain with an entry of `domains`. Another host, such as a package registry's CDN,
must be listed in `APPROVED_CROSS_DOMAIN_TWIN_HOSTS` in `hub/scripts/compile-manifests.mjs` and in
`approvedCrossDomainTwinHostsGo` in `internal/extract/declarative.go`. A spec cannot follow links or make more requests.

From `developer/npm-registry`, where the readme comes from a CDN and is stored in the `readme` field of the document:

```yaml
companion:
  fetchUrl: "https://cdn.jsdelivr.net/npm/{pkg}@{requestedVer}/README.md"
  intoField: readme
  accept: text/markdown
```

## Spec

| Field | Meaning |
|---|---|
| `defaults` | Values shared by every branch. |
| `guard` | Conditions for running at all. |
| `variants` | Up to 8 alternatives, each with `when` and `extract`. |
| `source` | How to parse the body. |
| `collections` | Named lists of rows. |
| `vars` | Named text values. |
| `emit` | The output. |
| `fallback` | A spec to run when this one does not apply, see [Life of a spec](#life-of-a-spec). |

A spec can contain others through `extract` and `fallback`, up to 4 levels.

`when` accepts `condition` (see [Conditions](#conditions)) and these shorter tests: `hasPath`, `hasAnyPath`,
`nonEmptyObjectPaths`, `nonEmptyArray`, `isArray`, `checkRootArray`, `pathEquals: { path, value }`, `jsonLdType`,
`cssExists`, `probeContains`, `urlPathPrefix`, `urlContains` and `paramEquals`. All that are present must hold.
`probeContains` searches the first 64 KiB without regard to case.

`defaults` can hold `guard`, `source`, `collections`, `vars`, `emit` and `section`. They are merged into each variant, the
fallback and, when it has a source of its own or there are no variants, the main body. The branch wins. Objects merge one
level deep, collections and variables merge by name, and lists are replaced. A branch cannot remove an inherited key.
`section` supplies defaults for every entry of `emit.sections`. The spec can be at most 1 MiB after merging.

From `developer/docs-rs`, shortened: two page layouts share everything except the body selector.

```yaml
dslV2:
  defaults:
    vars:
      title: { cssText: [h1], metaKeys: ["og:title", title], sliceMax: 280 }
    guard: { rejectNegativeShell: true, requireVars: [title] }
    emit: { titleTemplate: "{title}", sections: [ { textVar: body } ] }
  variants:
    - when: { probeContains: [rustdoc-main] }
      extract:
        source: { kind: html }
        vars:
          body: { cssText: [.docblock, "section#main-content", main], sliceMax: 6000 }
  fallback:
    source: { kind: html }
    vars:
      body: { cssText: [.package-details, .crate-details, main], sliceMax: 6000 }
```

## Guards

A guard protects readers from error pages, login walls and empty shells that arrive with status 200.

| Field | Meaning |
|---|---|
| `requireAnyProbe`, `rejectAnyProbe` | One of the strings must, or must not, occur in the first 64 KiB. Case is ignored. |
| `rejectShellProbe` | Like `rejectAnyProbe`, but only for a page without signs of content such as `<h1` or JSON-LD. |
| `rejectSmallPage` | Up to 4 rules `{ maxBytes, anyOf, unlessAny }` for short error pages. `maxBytes` at most 65536. |
| `rejectWafProbe`, `gateChallengePlatform` | Refuses bot-protection pages. |
| `rejectNegativeShell` | Refuses not-found and login pages by title and text. Tuned by `genericTitles`, `extraNotFoundSubstrings`, `pathExemptions` and `allowMountShell`. |
| `rejectJsonError`, `rejectStrictJsonError` | Refuses JSON error objects. |
| `rejectIfFieldTruthy`, `rejectIfAnyFieldTruthy` | Refuses when a field is set. |
| `requireFields` | Each path must be a non-empty string or a number. An object, array or boolean does not count. |
| `requireAnyFields` | One path must be truthy or a non-empty array. |
| `requireFieldEquals`, `requireArrayItemField` | A field has a given value; array items have a given field. An empty array passes the second. |
| `requireWhen`, `rejectWhen` | Lists of conditions that must all hold, or of which none may hold. |
| `requireVars`, `requireBulletsOrVars` | Output must include these variables, or at least one bullet or variable. |
| `fallbackUnlessVars` | Runs `fallback` when one of the variables is blank. |
| `never` | The route never produces output, so the page goes to the next extractor. |

Conditions in a guard or a variant's `when` cannot use `var`, because variables do not exist yet. Prefer `requireVars` on
the one value that proves the page is right: a title, a key, or a row count.

## Sources

`source.kind` selects one reader, and the field of the same name configures it. The root is always an object.

| Kind | Reads | Main limits |
|---|---|---|
| `json` | A JSON body, or JSON embedded in HTML | 32 MiB in the node, 4 MiB in the hub; depth 32 |
| `html` | CSS selections, tables, JSON-LD, script state | 2 MiB; 40000 nodes; depth 128 |
| `hydration` | One state object in a script | 512 KiB; depth 24 |
| `xml` | Feeds, sitemaps, article XML, any XML as a tree | 2 MiB by default, 4 MiB at most for a tree |
| `delimited` | CSV, TSV and similar | 2 MiB; 2000 rows kept of 100000 scanned; 64 columns |
| `text` | Plain text, Markdown, `key: value` files | 2 MiB; 5000 lines in the line modes |

`twin.maxBytes` (at most 4 MiB) normally stops a body before the JSON limit does.

### `json`

| Field | Meaning |
|---|---|
| `embeddedFrom` | Where the JSON is: empty for the body, `script_id` (with `scriptId`), `data_attr` (with `dataAttr`), `inertia_data_page`, or `xssi` for a body with an anti-hijacking prefix such as `)]}'`. |
| `rootPath` | Use this part of the document as the root. |
| `wrapRootArrayAs` | Store a top-level array under this name. |
| `unwrapFirstArrayElement` | Use the first element of a top-level array as the root. |
| `findInArray` | Use one element of `arrayPath` as the root. `matchField` or `matchFields` is compared with `matchTemplate`; `endsWithField` and `endsWithTemplate` compare endings; `ignoreCase`. |
| `parallelArrays` | Turn `{ a: [..], b: [..] }` into rows, stored in `intoField`. |
| `parseJsonFields` | Up to 4 fields whose string value is itself JSON. 256 KiB, depth 16. |
| `htmlFragments` | Up to 4 fields that hold HTML, read with the `html` field readers. 512 KiB by default, 2 MiB at most. |
| `resolveRefs` | Up to 4 rules that replace identifiers with the objects they refer to. |

`developer/gerrit` uses `json: { embeddedFrom: xssi, wrapRootArrayAs: changes }`.

### `html`

Each field below writes a named value into the root. Variables can also read the page directly, see [Variables](#variables).

| Field | Meaning and limits |
|---|---|
| `selectAll` | Rows, one per element that matches `css`, with a reader per field. `maxItems` at most 500. `excludeCss`, `withinCss`, `keepEmpty`, `parentHeading`, `labelField`. |
| `tables` | A table as rows (`mode: rows`) or as an object (`mode: kv`). `hasHeader`, `headers`, `normalizeKeys` (labels become `snake_case` keys), `nth`, `minRows`, `allTables`, `rowHrefField`. At most 500 rows and 32 columns. |
| `dlKv` | A `<dl>` as an object. |
| `jsonLd` | Up to 4 named arrays of JSON-LD nodes by `types`. `exactTypes`, `nested`, `resolveRefs`, `expandItemLists`, `microdata`. 60 nodes by default, 100 at most. |
| `jsonLdTypes` | Short form: the first node of these types, read with `jsonLdPaths`. |
| `jsObjects` | Up to 4 objects from inline scripts. `locate` lists up to 4 anchors. 250000 bytes by default, 1500000 at most. `nextFlight` reads Next.js flight data. |
| `nuxtData` | Up to 4 objects from a Nuxt payload. |
| `embeddedBalancedKey` | The JSON object that follows this key in the page source. |
| `cleanPreset` | Converts the page as a document: `html_document`, `mediawiki`, `ietf_rfc`, `jsr_io`. Collections, variables and sections do not apply. |
| `reactSuspense` | Moves streamed React fragments into place before reading. |

Readers for `selectAll.fields`:

| Reader | Result |
|---|---|
| `cssText`, `cssAttr` | Text of the first match, or an attribute of it. |
| `cssAllText`, `cssAllAttr` | All matches. `cssAllText` takes `selector`, `limit`, `dedupe` and `join`. |
| `cssHtmlToMd` | Markdown of the first container that matches. `cssHtmlToMdExclude` removes parts of it. |
| `cssRichText` | Sanitized rich text, `maxChars` at most 32000. |
| `dlKv` | An object from a definition list. |

The selector `""` or `:scope` means the row element. A selector can have 256 characters, 16 comma-separated groups and 8
combinators.

From `developer/github-gist`, which reads each file of a gist:

```yaml
source:
  kind: html
  html:
    selectAll:
      files:
        css: div.file
        maxItems: 20
        fields:
          name: { cssText: [ strong.gist-blob-name ] }
          md: { cssHtmlToMd: [ article.markdown-body ] }
          code: { cssAllText: { selector: td.blob-code-inner, limit: 2000, codeFile: strong.gist-blob-name } }
```

### `hydration`

Finds the object by `scriptId`, by `assignPrefixes` (such as `window.__STATE__ =`) or by `balancedKey`, and then applies
`rootPath` and `wrapRootArrayAs`. Use `html.jsObjects` when the object is larger or the page also needs selectors.
`commerce-social/trustpilot` uses `hydration: { scriptId: __NEXT_DATA__, rootPath: props.pageProps }`.

### `xml`

| Mode | Result |
|---|---|
| `items`, `items_table` | One row per element in `itemTags`, stored in `intoField` (default `items`). `fields` maps a name to `tags`, with `all`, `join`, `stripTags`, `sliceMax` and `default`. `maxItems` is 500 by default, 1000 at most. `requireAnyTags` rejects other documents. |
| `tree` | The document as nested objects. Attributes are `@name` and text is `#text`. |
| `jats_article` | A converted JATS article. Collections, variables and sections do not apply. |

`tree` has limits of its own: `maxBytes` 2 MiB (4 MiB at most), `maxDepth` 24 (32), `maxNodes` 20000 (50000), `maxAttrs`
32 (64). An element that occurs once is an object and one that repeats is an array; list it in `alwaysArray` to always get
an array. `select` collects up to 8 named lists of elements at any depth. `foldCase`, `namespaces`, `mixedText` and
`keyAttr` adjust names and shape.

From `commerce-social/bigcommerce-store`, shortened:

```yaml
source:
  kind: xml
  xml:
    mode: tree
    tree:
      foldCase: true
      alwaysArray: [sitemap, url, image]
      select: { urls: { tags: [url], maxItems: 500 } }
```

### `delimited`

| Field | Meaning |
|---|---|
| `sep`, `header`, `columns` | The separator; whether the first row holds names; names when it does not. |
| `maxRows`, `maxBytes`, `intoField` | `intoField` is `rows` by default. |
| `headerCase`, `headerFirstCell`, `headerFallbackKeys`, `preambleField` | Normalizing and finding the header row. |
| `requireHeaders`, `requireAnyHeaders` | Reject a file without these columns. |
| `minColumns`, `minNonEmptyCells`, `skipShortRows`, `fixedFields` | Handling of short and malformed rows. |
| `comment`, `skipRows`, `nullValues` | Lines to ignore and values that mean empty. |
| `strictQuotes`, `disableQuotes` | How quotes are read. |
| `where` | A filter applied while reading, before `maxRows`. |
| `dropPartialLastLine` | For a body cut at `maxBytes`. |

`commerce-social/imdb-datasets` uses `delimited: { sep: "\t", header: true, minColumns: 2, maxRows: 25, disableQuotes: true }`.

### `text`

| Mode | Result |
|---|---|
| `plain` | The text as the document body, sanitized as Markdown. |
| `lines` | Rows in `lines`. |
| `keyValue` | Rows in `entries`, each with `key`, `value` and `keyIndex`, and all values by key in `fields`. |
| `yaml_frontmatter_card` | A Markdown file with YAML front matter, such as a model card. |
| `code_or_markdown_by_path` | Source code in a fence, or Markdown as it is, by the extension in `pathParam`. |

The modes other than `lines` and `keyValue` write the document themselves, with the title from `titleTemplate`;
collections, variables and sections do not apply. `rejectHtmlSoft404`, on by default, refuses an HTML page.

`lines` configures the line modes: `maxLines`, `commentPrefixes`, `stripPrefixes`, `skipBlocks` (at most 8), `sep`, `keyCase`,
`allowKeys` (at most 64), `blocks: blank` (an empty line ends a record), `newBlockOnRepeat`, `set` and `sticky`.

From `developer/security-txt`:

```yaml
source:
  kind: text
  text:
    mode: keyValue
    lines:
      skipBlocks:
        - { start: "-----BEGIN PGP SIGNED MESSAGE-----", end: "" }
        - { start: "-----BEGIN PGP SIGNATURE-----", end: "-----END PGP SIGNATURE-----" }
      stripPrefixes: [ "- " ]
      commentPrefixes: [ "#" ]
      keyCase: lower
      allowKeys: [ contact, expires, encryption, acknowledgments, preferred-languages, canonical, policy, hiring, csaf ]
```

## Paths

A path names a value in the root, or in the current row inside a collection or section.

| Form | Meaning |
|---|---|
| `a.b.c` | Nested objects. A key that contains a dot is tried as well. |
| `a[0].b`, `a.0.b` | An array element. |
| `a[-1]` | The last element. |
| `a[*].b` | `b` of every element, as one flat list. At most 2 per path and 2000 values. |
| `a.*.b` | The first key of an object in sorted order, for maps whose key is unknown. |
| `_value`, `_key` | In a list of scalars or an `each` map, the element and its key. |

`paths` takes the first path with a usable value. A missing path is empty, not an error. `caseInsensitive` tries again
without regard to the case of keys.

## Conditions

The same condition object is used in `guard`, `when`, `filter`, `stopWhere` and the `when` step.

| Field | Meaning |
|---|---|
| `field`, `fields`, `var` | What to test. `fields` takes the first of up to 16 paths that has a value. |
| `op` | See below. |
| `value`, `values`, `num`, `valueVar` | What to compare with. |
| `ignoreCase` | Compare text without regard to case. |
| `caseInsensitive` | Look `field` up without regard to the case of keys. |
| `fieldTypes` | The raw value must be a `string`, `number`, `bool`, `array` or `object`. |
| `not` | Negates the condition or group. |
| `all`, `any` | Groups of conditions, at most 3 deep with 16 conditions in all. |

Operators are `equals`, `notEquals`, `in`, `notIn`, `contains`, `prefix`, `notPrefix`, `suffix`, `notSuffix`, `gt`, `gte`,
`lt`, `lte`, `exists`, `truthy`, `matches`, `lenEq`, `lenGte`, `lenLte` and `prerelease`. `matches` takes an RE2 pattern of at
most 512 characters. RE2 has no backreferences or lookaround and runs in linear time.

## Collections

A collection is a named list of rows, at most 2000. Collections can read each other.

| Field, in the order it applies | Meaning |
|---|---|
| `arrayPath`, `arrayPaths` | The array, or the first of up to 8 that has rows. `asArray` accepts a single object. |
| `scalarRows`, `splitSep`, `tupleRows` | Make rows from plain values, from delimited text, or from arrays of cells. |
| `objectEntries` | Rows from the entries of an object. `keyField` and `valueField` name the two parts. |
| `parallelArrays`, `findArray`, `treeWalk` | Rows from column arrays, from the first array whose objects have certain keys, or from a nested tree. |
| `unnest` | Up to 2 stages that replace each row by its children in `childPath`. `parentFields` copies up to 16 fields down. |
| `concat` | Adds the rows of up to 8 other collections. |
| `join` | Adds fields from a row of `fromCollection` where `keyField` equals `foreignField`. |
| `stopWhere` | Drops the first matching row and everything after it. |
| `filter` | `all`, `any`, `requireField`, `excludeFieldPrefix`, `excludeFieldSuffixes`, `tagFilterParam`. |
| `dedupeBy` | Keeps one row per key in `keyPaths`. |
| `sort` | Up to 8 keys with `field`, `paths` or `when`, plus `dir` and `type`: `str`, `num`, `date`, `bool`, `version`, `semverCore`. `order` gives an explicit order. |
| `reverse`, `pinFirst` | Final order. |
| `limit`, `keepLast` | Number of rows to keep. |

From `commerce-social/yext-locator`, which accepts three answer shapes:

```yaml
collections:
  moduleRows:
    arrayPath: response.modules
    unnest:
      - { childPath: results }
      - { childPath: data }
  locations:
    arrayPaths: [ response.entities, moduleRows, locations ]
    filter: { all: [ { field: name, op: truthy } ] }
```

## Variables

A variable is one text value of at most 64 KiB. `vars` holds those of the whole document, `itemVars` those of one row. An
element of `each` uses the same fields.

Where the value comes from:

| Field | Meaning |
|---|---|
| `paths` | First usable path in the root or row. `pathTypes` limits the JSON types accepted. |
| `cssText`, `cssAttr`, `cssAllText`, `cssHtmlToMd`, `mainContentMd` | Read from the page. `mainContentMd` is the article that normal extraction would find. |
| `metaKeys`, `allMetaKey` | `<meta>` values by name or property. |
| `jsonLdPaths`, `embeddedPaths` | Paths in the node of `jsonLdTypes` or in the object of `embeddedBalancedKey`. |
| `queryParams`, `urlPathSegment` | Parts of the requested URL. |
| `regexExtract` | A `pattern` and `group` applied to `source`: `raw`, `probe`, `markup` or `doc_text_and_img_alts`. |
| `lenOf` | The length of an array. |
| `literal` | Fixed text. |
| `template` | Text with `{names}`. |
| `coalesceVars` | The first of these variables that is not blank. |

How it is shaped:

| Field | Meaning |
|---|---|
| `whenVars`, `whenAnyVars` | The value is empty unless all, or any, of these are set. |
| `fallbackVar`, `fallbackTemplate`, `default` | Used when the value is empty. |
| `subField`, `itemWrap`, `join`, `limit` | For a list of values. |
| `steps` | Up to 16 operations, see [Steps](#steps). |
| `trim`, `upper`, `lower`, `stripPrefix`, `stripSuffix`, `replaceFrom`, `replaceTo` | Simple edits. |
| `sliceMax`, `minLen` | Cut at a length; drop when shorter. |
| `excludeEquals`, `requireHttps`, `requireHttpPrefix` | Drop unwanted values. |
| `format` | A named format such as `int_comma`, `epoch_sec_date` or `html_to_md`. The steps are more precise; use them in new adapters. |
| `markdownFormatted` | The value is already Markdown and is not escaped when inserted. It is still sanitized. |
| `collectLinks` | Adds the links found by an `htmlToMd` step to the document's links. Top-level variables only. |

`each` maps a list. It is evaluated once per element with paths relative to that element. Empty results are dropped, and
then `dedupe`, `limit`, `itemWrap` and `join` apply. `eachEntries` iterates over the entries of an object, `eachVars` defines
up to 16 helpers per element, and `regexSplit` makes the list by splitting a text into at most 64 parts. `each` can be nested
once; a variable evaluates at most 4000 elements.

From `developer/servicenow-kb`:

```yaml
author:
  paths: [ 'picked[0].author' ]
  each: { paths: [ _value, name ], pathTypes: [ string ], steps: [ { op: plainField, maxChars: 120 } ] }
  limit: 5
  dedupe: {}
  join: ', '
```

## Steps

Steps run in order, each on the result of the previous one.

| Operation | Options and meaning |
|---|---|
| `trim`, `stripTags`, `stripFrontmatter`, `stripLeadingH1`, `demoteH1` | Text cleanup. |
| `case` | `case`: `lower`, `upper` or `title`. |
| `truncate` | `maxChars`, `ellipsis`. |
| `replaceLiteral` | `from`, `to`. |
| `trimPrefix`, `trimSuffix` | `prefix` or `suffix`, `ignoreCase`. |
| `split`, `join` | `sep`; `split` also takes `limit` and an `index`, which can be negative. |
| `joinNonEmpty` | Joins up to 16 `values` with `sep` and skips blanks. |
| `regex` | `pattern` and `mode`: `match`, `capture` (`group`), `replace` (`to`) or `findAll` (`dedupe`, `limit`). |
| `coalesce` | First of `values` when the value is blank. |
| `lookup` | `map` with up to 256 entries, `default`, `ignoreCase`. |
| `boolMap` | `trueValue`, `falseValue`. |
| `when` | `when` condition, `then`, `else`. Without `then` a true condition keeps the value. Without `else` a false one empties it. |
| `math` | `fn` (`max`, `min`, `add`, `sub`, `mul`, `div`, `round`, `abs`), up to 8 `args` where `.` is the current value, `decimals` 0 to 6. |
| `toInt` | `mode`: `strict` or `truncate`. |
| `count`, `sum`, `max`, `min` | Of a list. `max` and `min` take `type`. |
| `parseJson`, `path` | Read inside a JSON string. |
| `treeText` | Text of a nested rich-text tree (`textKey`, `childrenKey`). `mode: editorjs` reads Editor.js blocks. |
| `formatDate` | See below. |
| `formatNumber`, `formatCurrency`, `formatBytes`, `formatDuration`, `formatUnit` | Options under `number`, `currency`, `bytes`, `duration` and `unit`. |
| `checkDigit` | Keeps a valid `gtin`, `isbn10`, `isbn13`, `issn` or `luhn` number, named in `scheme`. |
| `resolveUrl` | Absolute `https` URL relative to the page, or empty. |
| `urlEncode`, `urlDecode` | `mode`: `query`, `path` or `component`. |
| `urlQuery` | `mode`: `get`, `set` or `delete` a query parameter of a URL. |
| `slugToTitle`, `urlSlugTitle` | A readable title from a slug or from the last URL segment. |
| `rejectNegativeTitle`, `cleanCompositeTitle` | Drop titles such as "Page not found"; remove a site name. `values`, `valuesVar`. |
| `plainField` | One clean line from text or HTML. `maxChars` 1 to 32000. `mode` can be `textLines`, `escapeMarkdown` or `richMarkdown`. |
| `htmlToMd` | Markdown from HTML. `noImages`, `publicHttpsImagesOnly`. |
| `sanitizeUntrusted` | The sanitizer for scraped Markdown, for text written by site users. |

`formatDate` takes its options under `date`: `output` (`isoDate`, `isoDateTime`, `humanDate`, `monthYear`, `isoPassThrough` or
a Go layout), `layouts` (up to 8 input formats, such as `rfc3339`, `mdy`, `epochSeconds`), `min`, `max`, and `onInvalid`
(`keep` or `empty`).

The opening example uses `math`, `regex` and `when`.

## Output (`emit`)

| Field | Meaning |
|---|---|
| `titleTemplate` | Document title. `titleWhenVar` with `titleFallbackTemplate` selects an alternative. `{_returned}` and `{_total}` insert row counts. |
| `headingTemplate` | Text of the `#` heading when it differs from the title. |
| `descriptionVar`, `authorVar`, `publishedTimeVar` | Metadata. The first two have a `...Template` form. |
| `metaLine`, `metaItalicTemplate` | A line of short facts under the title. |
| `blockquoteTemplate`, `introVar` | Lead text. |
| `bullets` | `- **label**: value`, with `label`, `template`, `whenVar`, `unlessVar`. |
| `objectLinksPath` | A bullet per entry of an object of links. |
| `kvTables` | An object as a two-column table: `path`, `heading`, `allowKeys`, `labels`, `includeRest`. |
| `bodyVar` | The main text. `bodyFallbackHeading` adds a heading when it has none. |
| `sections` | Tables, lists and text blocks, see [Sections](#sections). |
| `footerItalicTemplate` | A closing note. |
| `appendCurrentMdDelta` | With `blockOrder: dom`, adds the normal extraction when it is longer than `baseVar` by `minExtraChars`. |
| `codeByPath` | Puts a variable in a code fence chosen by file extension. |
| `linksVars`, `linkTemplates`, `preserveBodyLinksFromVar` | Links to return with the document. `replaceLinks` drops the page's own. |
| `recordFields`, `recordTypes`, `pagination` | Structured output, see below. |

The order is title, metadata line, quote, intro, bullets, tables, body, footer, sections. `blockOrder: dom` puts the quote
before the metadata line and the footer after the sections.

The engine escapes values that it inserts into a template, including inside link targets and code spans. The whole document
then passes through the Markdown sanitizer. Links must be absolute `https` URLs to public hosts; others are dropped, and
at most 2000 are kept. A spec cannot turn this off.

## Sections

A section has an optional `heading` or `headingTemplate`, can depend on `whenVar` or `unlessVar`, and has one source:
`textVar`, `kvTable`, `treeComments` (a nested comment thread), or rows.

Rows usually come from `arrayPath`, which can name a collection. `singleObjectPath`, `objectEntries`, `parallelArrays`,
`listArrayPath` and `subsectionsArrayPath` cover other shapes.

| Field | Meaning |
|---|---|
| `itemVars` | Variables of one row. |
| `requireItemVar` | Skip rows where this variable is blank. |
| `columns` | A table. Each has a `header` and a `template` or `paths`, and can have `code`, `sliceMax` and `emptyValue`. |
| `autoColumns` | A table whose columns come from the data. |
| `itemTemplate`, `listStyle` | A list; `bullet`, `ordered` or `none`. |
| `itemBlockTemplate` | A block of Markdown per row. |
| `filter`, `dedupeBy`, `sort`, `reverse` | As in a collection. |
| `groupBy` | Splits rows by `field` into at most 50 groups, each with a `headingTemplate`. |
| `limit`, `limitVar`, `limitAfterRequire`, `minItems` | At most 2000 rows. The limit counts source rows unless `limitAfterRequire` is set. |
| `emptyText`, `failIfEmptyRows` | Text for an empty section, or no output at all. |
| `rowNumberVar` | Name of a variable with the row's number. |
| `collectLinkVars` | Row variables that hold links to return. |
| `recordFields`, `recordTypes`, `recordLimit`, `emptyRecordFields` | Records, see below. `recordLimit` at most 500. |

`autoColumns.from` is `firstRowKeys`, `unionKeysFirstN` (with `firstN`, at most 50), `labels` (with `labelsPath`) or
`headerRow`. `pinFirst` and `exclude` arrange the columns and `fallback` gives a second method. There are 8 columns by
default and 32 at most; `cellMaxChars` is 160 by default and 1000 at most.

`public-records/prop65-warnings` uses `autoColumns: { from: headerRow, headerFallback: 'Col {n}', maxCols: 12 }`.

## Records

Records are the typed data returned next to the Markdown. A section emits one per row, and `emit.recordFields` adds one for
the document. Their strings are cleaned of HTML and unsafe links like the Markdown.

`recordFields` maps a key to a template and gives strings. `recordTypes` sets a type, either as a name (`price: number`) or as
an object:

| Field | Meaning |
|---|---|
| `type` | `string`, `int`, `number`, `bool`, `array`, `objects`, `object` or `map`. |
| `path`, `paths`, `template`, `steps` | Where the value comes from when it is not in `recordFields`. At most 8 paths and 8 steps. |
| `sep` | Splits a text into an `array`. |
| `fields` | The fields of `objects` and `object`, each with its own type. At most 32, two levels deep. |
| `maxItems` | Length of an array, at most 256. |
| `keyField`, `valuePaths`, `excludeKeys`, `mergePaths` | For `map`, at most 64 keys. |
| `omitEmpty`, `keepEmpty`, `defaultEmpty` | An empty value is left out, is `null`, or is the empty value of its type (`""`, `[]`, `{}`). |

A value that does not parse as its type is treated as empty; it is never passed through as text. Empty strings are left
out unless `keepEmptyRecordFields` is set. From `developer/security-txt`:

```yaml
recordFields: { host: "{host}", expires: "{expires}" }
recordTypes:
  contacts: { type: array, path: fields.contact }
  policy: { type: array, path: fields.policy }
```

## Pagination

`emit.pagination` fills `total`, `returned`, `truncated` and `nextCursor`, so that a caller knows whether rows are missing.

| Field | Meaning |
|---|---|
| `totalPath`, `totalVar`, `totalFromCollection`, `defaultTotal` | The total: a number or array in the document, a variable, the rows before `limit`, or a constant. |
| `returnedVar`, `truncatedVar` | Override the row count; mark the result as cut. |
| `pageSize` | Truncated then means that the total exceeds the page size. 1 to 2000. |
| `nextCursorPath`, `nextCursorVar` | The source's own cursor. |
| `cursorMode` | Derives a cursor: `offset`, `id` (with `idField`) or `path`. |
| `pageInfo` | Page number, limit and next URL. |
| `totalOnly`, `omitTruncated`, `omitFalseTruncated`, `onlyWhenTruncated` | Leave out what the source cannot say. |

`yext-locator` uses `pagination: { totalFromCollection: true, omitFalseTruncated: true, cursorMode: offset }`.

## Signed adapter packs

The compiled adapters are embedded in every build. A signed pack is a complete replacement for that file, meant for
shipping adapter fixes without a release. The format, the checks and the tool exist. The feature is off, and no production
key has been created: the key lists in `internal/extract/pack_keys.go` and `hub/src/pack-keys.ts` are empty, so every
pack is refused today.

A pack is two files, written by `go run ./cmd/adapterpack build`:

- `pack-<seq>-<hash>.json.gz`, a `compiled.json` of at most 8 MiB before and after decompression;
- the envelope `.sig.json`, at most 64 KiB, with the sequence number, version, issue and expiry times, minimum engine
  version, highest DSL version, required Go formatters, approved host changes, and the size and SHA-256 of the payload.

`adapterpack sign` adds an Ed25519 signature. It covers a fixed text, `edgefetch-adapter-pack-v1` followed by one
`name:value` line per envelope field, so the JSON formatting does not matter. `adapterpack verify` runs every check below,
and `adapterpack diff-hosts` lists hosts that would move to another adapter.

### Verification

Go does this in `internal/packverify`. The Worker does it in `hub/src/pack-verify.ts` with WebCrypto, which keeps the
cryptography packages out of the WebAssembly build. Both run the same test vectors
(`internal/packverify/testdata/pack_vectors.json`). The order matters, because unverified bytes are never parsed as JSON:

1. The envelope is decoded strictly. Unknown and repeated fields are errors.
2. One signature must be valid for a known key that is not revoked and that covers this sequence number.
3. The payload is decompressed up to the limit, and its size and SHA-256 are compared.

`LoadVerifiedAdapterPackJSON` in `internal/extract/pack_loader.go` then checks the content, for both platforms:

1. The pack is in its validity period, which can be at most 180 days. A clock difference of 5 minutes is accepted.
2. Its sequence number is higher than any this process has accepted, so an old pack cannot be replayed.
3. The engine is new enough and has every Go formatter that the pack names.
4. Literal text in templates is at most 256 bytes per piece and 2048 bytes per manifest. Invisible characters and phrases
   that look like instructions to a language model are refused.
5. Every manifest passes the validation that a build applies. Each regular expression compiles to at most 5000 instructions.
6. Nothing becomes more permissive than in the embedded adapters: pacing, robots, `auth_mode` and the page-key opt-in can
   stay equal or become stricter. A pack cannot add a `universalEngine` adapter or one that uses an operator's API key.
7. No host moves to another adapter unless the envelope lists the change in `approvedHostMatchChanges`.

The new set then replaces the old one in one atomic step. A refused pack changes nothing. A pack that expires while active
stays in use and is reported as expired; an expired pack is never activated.

### Loading

`EDGEFETCH_ENABLE_REMOTE_PACKS=true` turns loading on. `EDGEFETCH_DISABLE_REMOTE_PACKS=1` wins over it and returns to the
embedded adapters at once. When loading is on, the Worker's scheduled job reads `packs/v1/latest.json` from the
`PACKS_BUCKET` binding, or the URL in `EDGEFETCH_REMOTE_PACK_POINTER_URL`. That pointer names the two files, and must agree
with the signed envelope. The Go function for the same job is `packverify.SyncRemoteAdapterPack`. No command calls it yet,
so the native binary always uses its embedded adapters.

## Testing

Fixtures are JSON files in the adapter's `fixtures/` directory. Keep `default.json` for the normal page and add a file per
further page shape.

| Field | Meaning |
|---|---|
| `adapterId` | The route's `id`, which is the adapter's `id` when it has one route. |
| `mode` | `twin` or `html`. |
| `inputUrl`, `expectedFetchUrl` | The page URL, and the URL that the twin must request. |
| `mockPayload` | The recorded body. Remove personal data and anything the spec does not read. |
| `allowPageKeyTwins` | For routes that need the page-key opt-in. |
| `expectTitleIncludes`, `expectMarkdownIncludes` | Text that the output must contain. |
| `negativeCases` | Pages that must give no output: `name`, `payload`, and optionally `status`, `inputUrl` and `finalUrl`. |

Include a not-found answer, an empty result and an error page with status 200. Run from `hub/`:

```bash
npm run adapter:dev -- <id>                     # re-run the fixtures on every save
npm run adapter:test -- <id>                    # validate, then run recorded, damaged and hostile pages
npm run adapter:test -- <id> <url> --record     # fetch a live page politely and write a fixture
npm run adapter:check                           # check the compiled file and scan fixtures for secrets
```

`TestAdapterGoldens` compares the whole output of every adapter with a recorded file in
`internal/extract/testdata/adapter_goldens`. It also runs damaged copies of each page, so that a change in how broken input
is handled shows up. When a difference is intended, accept it and review the diff of the golden files:

```bash
UPDATE_ADAPTER_GOLDENS=1 go test ./internal/extract -run TestAdapterGoldens
```

The validator has tests of its own. The case tables in `internal/extract/dsl/testdata/*_validation_cases.json` run
against both the Go and the JavaScript implementation. A new field needs the Go struct, both validators and a case there.

## Converting an old adapter

Two older forms still work. New adapters should not use them.

A route with an `extract:` block uses the first version of the format. Its fields have the same names and move as follows:

| `extract:` | `dslV2:` |
|---|---|
| `requireFields`, `requireVars`, `rejectJsonError` and other checks | `guard` |
| `xml`, `scriptId`, `jsonLdTypes` and other reader options | `source`, under the matching kind |
| `vars` | `vars` |
| `titleTemplate`, `bullets`, `sections` and other output | `emit` |

HTML routes with a `mode` other than `dsl_v2` (`dom`, `embedded_json`, `xml_items_table`) convert in the same way.

A route with `uses: legacy/<name>` calls a Go function. About a dozen adapters still have one, for documents that the DSL
does not cover, such as hospital price files and STIX bundles. `uses` excludes `extract` and `dslV2`.
[INVENTORY.md](INVENTORY.md) lists them with the Go function behind each.

To convert either form:

1. Add fixtures for every page shape the old route handles, including pages that it refuses, and record the golden files.
2. Write the `dslV2` spec and set `dsl: 2`.
3. Run `TestAdapterGoldens` without updating. Explain each difference or remove it.
4. Compare both versions on live pages. Fixtures rarely cover every shape a site serves.
5. Delete the Go function when no manifest uses it. Keep its mode name registered, so that an older signed pack that
   declares it is still accepted.
