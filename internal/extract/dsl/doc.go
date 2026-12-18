// Package dsl implements EdgeFetch's Cross-Compatible Bounded Adapter DSL v2 (`dsl: 2`).
//
// # Architecture (`docs/adapters/DSL.md`)
//
// Every `dsl: 2` route executes through a single 3-stage bounded pipeline:
//
//  1. Stage 1 — Bounded Source Readers (`readers_*.go`):
//     Reads JSON (`32 MiB` max in native builds, `4 MiB` in WASM), HTML DOM / `<table>` / `<dl>` / `<meta>` / JSON-LD (`2 MiB` max),
//     SSR hydration JSON (`#__NEXT_DATA__` or brace-balanced JS assignments, `512 KiB` max),
//     namespaced XML / RSS / Atom / JATS (`1,000` items max), or RFC 4180 CSV / TSV (`2 MiB`, `2,000` rows max),
//     with multi-shape `variants` dispatch (`<= 8` branches) into normalized Go values
//     (`nil | bool | json.Number | float64 | string | []any | map[string]any`).
//
//  2. Stage 2 — Shared Pure Value & Collection Pipeline (`ops_*.go`):
//     Evaluates prefilter & negative-shell / JSON-error guards, bounded `parseJson` (`<= 256 KiB`, depth `<= 16`,
//     keys `<= 4,096`), zero-regex `O(n)` scalar text pipelines (`<= 16` steps, `<= 64 KiB` output),
//     declarative `coalesce` / `lookup` (`<= 256` entries) / `when` switches, deterministic locale-independent
//     typed formatters (`formatDate`, `formatCurrency`, `formatNumber`, `formatBytes`, `formatDuration`, `formatUnit`),
//     and bounded collection operators (`filter`, `preferWhere`, `dedupeBy`, `sort`, `limit`, `groupBy`, `count`, `sum`,
//     capped at `2,000` items and `50` groups).
//
//  3. Stage 3 — Unconditionally Sanitized Shared Emitter (`emitter.go`):
//     Renders GFM Markdown (`Title`, `MetaLine`, `Blockquote`, `Intro`, `Bullets`, `KVTable`, `Body`,
//     `Sections`, `Subsections`, `TreeComments`, `FooterItalic`), structured `Records[]`, `Links[]`,
//     and `PaginationMeta`. Stage 3 is the sole output exit of the package and unconditionally sanitizes
//     all metadata fields, GFM table cells, raw HTML outside fenced code blocks, and dangerous URL schemes
//     (`javascript:`, `vbscript:`, `data:`, `file:`, `blob:`).
//
// # WASM & Bulkhead Guarantees
//
//   - Zero `crypto` or `crypto/*` imports (safe for `GOOS=wasip1 GOARCH=wasm` without Go 1.26 FIPS DRBG BSS).
//   - Zero backtracking regular expressions; all text ops use pure `strings` primitives and any date/number
//     helper regexes use lazy `sync.OnceValue` RE2 automata.
package dsl
