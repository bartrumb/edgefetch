# classify

## Overview
Package `classify` maps HTTP status codes, response headers, and payload bytes into deterministic crawl `Outcome` values, outbound `Accept` headers, host short-circuit decisions, and multi-vendor WAF/anti-bot challenge detections before upstream extractors run.

## Interface
- `[classify.go:Kind]`: String enum with constants `[classify.go:KindFeed]` (`"feed"`), `[classify.go:KindJSON]` (`"json"`), `[classify.go:KindPage]` (`"page"`), `[classify.go:KindText]` (`"text"`), `[classify.go:KindCatalog]` (`"catalog"`), `[classify.go:KindScrape]` (`"scrape"`), `[classify.go:KindRender]` (`"render"`), `[classify.go:KindPDF]` (`"pdf"`), and `[classify.go:KindBinary]` (`"binary"`).
- `[classify.go:Outcome]`: String enum with constants `[classify.go:OutcomeOK]` (`"ok"`), `[classify.go:OutcomeChallenge]` (`"challenge"`), `[classify.go:OutcomePaymentRequired]` (`"payment_required"`), `[classify.go:OutcomeRateLimited]` (`"rate_limited"`), `[classify.go:OutcomeStop]` (`"stop"`), `[classify.go:OutcomeGone]` (`"gone"`), `[classify.go:OutcomeSkip]` (`"skip"`), `[classify.go:OutcomeError]` (`"error"`), and `[classify.go:OutcomeNotTried]` (`"not_tried"`).
- `[classify.go:DefaultAgentPageAccept]`: Outbound `Accept` header preferring Markdown for Agents (`"text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, */*;q=0.7"`).
- `[classify.go:Classify]`: `func Classify(kind Kind, status int, header http.Header, body []byte) (Outcome, string)`.
- `[classify.go:ClassifyAuto]`, `[classify.go:IsAutoPageContentType]`: `func ClassifyAuto(kind Kind, kindAuto bool, status int, header http.Header, body []byte) (Outcome, string)` and `func IsAutoPageContentType(contentType string) bool` — promote structured/text `2xx` MIME types (`application/json`, `application/*+json`, `application/rss+xml`, `application/atom+xml`, `application/xml`, `text/xml`, `text/plain`, `text/markdown`) to `OutcomeOK` when `kindAuto` is `true` (or `kind == ""`).
- `[classify.go:StopsHost]`: `func StopsHost(kind Kind, o Outcome) bool`.
- `[classify.go:AcceptFor]`: `func AcceptFor(kind Kind, requested string) (string, error)`.
- `[waf.go:WAFMatch]`: `type WAFMatch struct { Vendor, Category string; Confidence float64; Signals []string; Summary string }`.
- `[waf.go:ClassifyWAF]`: `func ClassifyWAF(status int, header http.Header, body []byte) *WAFMatch`.
- `[failover.go:IsDeterministicClientError]`, `[failover.go:RetryOnAnotherExecutor]`: `func IsDeterministicClientError(status int) bool` and `func RetryOnAnotherExecutor(status int, outcome string) bool` — the single failover policy the hub (via WASM `jobs_probe_policy`) applies before re-sending a failed fetch through another executor.

## Invariants
- `[classify.go:Classify]`, `[waf.go:ClassifyWAF]`: Evaluates `ClassifyWAF` first (`OutcomeChallenge`), followed immediately by HTTP `402` (`OutcomePaymentRequired`, `"http 402 payment required"`).
- `[browser_check.go:detectBrowserCheckPage]`: The one detector for pages whose script computes a proof of work (Fastly, MetaBrainz, Hashcash, Anubis). `ClassifyWAF`, `ClassifyWAFAndChallengeFull` and `ClassifyContentState` all use it, so a page is never a challenge to one and `ok` to another.
- `[classify.go:Classify]`: Non-WAF HTTP `429` yields `OutcomeRateLimited` (problem `HTTP 429`) for EVERY kind (matching the in-Worker container path); non-WAF `403`/`503` yields `OutcomeStop` for `KindText`, `KindPage`, `KindScrape`, `KindRender`, `KindPDF`, and `KindBinary`, whereas `KindCatalog`, `KindJSON`, and `KindFeed` yield `OutcomeError` on any other non-2xx status; HTTP `404`/`410` yields `OutcomeGone` for `KindPage`, `KindScrape`, `KindRender`, `KindPDF`, and `KindBinary`.
- `[classify.go:Classify]`, `[classify.go:ClassifyAuto]`: On HTTP `200..299`, `KindPage` accepts `text/html`, `text/markdown`, or `text/x-markdown` in `Content-Type` (else `OutcomeSkip`, unless `kindAuto` promotes structured JSON/XML/RSS/Atom/plain text to `OutcomeOK`); `KindJSON` requires `json.Valid(body)`; `KindPDF` requires `"pdf"` in `Content-Type` or `"%PDF-"` in the first 1,024 bytes; `KindFeed` requires a JSON object containing a `"products"` array.
- `[classify.go:StopsHost]`: Returns `true` iff `o` is `OutcomeChallenge`, `OutcomePaymentRequired`, `OutcomeRateLimited`, or `OutcomeStop`, or `o == OutcomeError` with `kind` in `{KindFeed, KindJSON, KindCatalog}`.
- `[classify.go:AcceptFor]`: Sends `DefaultAgentPageAccept` (`text/markdown` first) for `KindPage` and default `KindScrape`, honors caller `requested` overrides on `KindScrape` and `KindBinary`, restricts `KindText` to an explicit MIME allowlist (including `text/markdown` and `text/x-markdown`), and errors on unknown `Kind`.
- `[waf.go:ClassifyWAF]`, `[waf.go:hasStructuralContentVeto]`: Authoritative mitigation headers (`cf-mitigated`, `x-amzn-waf-action`, `x-vercel-mitigated`, `x-datadome`, `x-dd-b`, `x-kpsdk-ct`, `x-px-blocked`) yield `Confidence: 1.0`; DOM body inspection skips HTTP `2xx` bodies `> 48 KiB` or `>= 120` visible words, caps inspection at `96 KiB`, vetoes rich Schema.org / `<main>` / `<article>` / heading / `<nav>` documents on `2xx`, and strips `<script>`, `<pre>`, `<code>`, `<blockquote>`, `<textarea>`, `<svg>`, and `<style>` blocks before matching vendor signatures.

- `[failover.go:RetryOnAnotherExecutor]`: Never fails over on a definitive answer: `2xx`/`3xx`, HTTP `402`, any `4xx` except `408`/`425`/`429`, or outcome `ok`/`not_found`/`gone`/`challenge`/`payment_required`/`dns_not_found`/`blocked_ssrf`/`blocked`/`robots_disallowed`/`content_signal_disallowed`. Transport failures (`status 0`), `5xx`, `408`, `425` and `429` stay eligible (callers still apply budget and Retry-After checks).

## Side Effects
- None (`[classify.go:Classify]`, `[waf.go:ClassifyWAF]` are pure in-memory functions).

## Verification
- Run: `go test ./internal/classify`
