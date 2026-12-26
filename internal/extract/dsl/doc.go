// Package dsl executes EdgeFetch's declarative YAML site adapters (`dsl: 2`) inside fixed time
// and memory bounds.
//
// Every route runs through three stages:
//
//  1. Source readers (`readers_*.go`): parse JSON (`MaxJSONSourceBytes`: 32 MiB native, 4 MiB in
//     WASM), HTML DOM / tables / definition lists / `<meta>` / JSON-LD (`MaxHTMLBytes`: 2 MiB),
//     SSR hydration JSON (`512 KiB`), XML/RSS/Atom/JATS (`1,000` items), or CSV/TSV (`2 MiB`,
//     `2,000` rows) into plain Go values, trying up to `MaxVariants` (8) shape branches.
//  2. Value and collection steps (`ops_*.go`, `collections.go`): evaluate guards, bounded
//     `parseJson`, linear string transforms without backtracking regexes, locale-independent
//     date/number/currency/byte/duration formatters, and row operations (`filter`, `preferWhere`,
//     `dedupeBy`, `sort`, `limit`, `groupBy`, `count`, `sum`) capped at `MaxCollectionItems`
//     (2,000 rows).
//  3. Emitter (`emitter.go`): renders Markdown sections, structured `Records`, `Links`, and
//     `PaginationMeta`. Every output passes through this stage, which sanitizes metadata fields,
//     table cells, raw HTML outside fenced code blocks, and unsafe URL schemes (`javascript:`,
//     `vbscript:`, `data:`, `file:`, `blob:`).
//
// This package never imports `crypto/*` and avoids compiling regular expressions at package init
// so `cmd/edgefetch-wasm` stays within the Cloudflare Worker memory budget.
package dsl
