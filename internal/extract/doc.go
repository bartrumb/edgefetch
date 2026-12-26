// Package extract turns untrusted HTML, JSON, feeds, and PDFs into clean GitHub-Flavored
// Markdown, plain text, links, branding metadata, structured records, and query-ranked passages.
//
// Everything this package reads may come from a hostile page, and its output ends up in a
// language model's context or a Markdown renderer. All parsers and sanitizers scan input in
// linear time within fixed byte caps.
//
//   - Metadata and content: pulls title, OpenGraph, canonical URL, favicon, and CSS colors, then
//     strips navigation, footers, scripts, and styles while preserving `<pre><code>`, generic
//     type brackets (`Promise<void>`), and GFM tables.
//   - Site adapters: runs compiled declarative YAML adapters (`internal/extract/adapters` and
//     `internal/extract/dsl`) and falls back to Schema.org JSON-LD (`schema_org.go`) or non-HTML
//     formatters (`formatters.go`) before general HTML conversion.
//   - Output safety: sanitizes whole documents and page slices (`SanitizeMarkdownPageSlice` keeps
//     fence state across offsets so a slice starting inside a code block never turns inert text
//     into live HTML), checks for prompt-injection directives, and optionally redacts PII
//     ([RedactPII]).
//   - PDFs: reads PDFs via Poppler `pdftotext -layout` when installed and falls back to the
//     built-in Go reader (`internal/pdftext`) through [ReadPDF].
package extract
