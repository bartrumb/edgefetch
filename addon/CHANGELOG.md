# Changelog

All notable changes to EdgeFetch are documented in this file. This project adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [2.9.37] - 2027-01-02

### Changed
- check each release after it ships, run release-only checks on release pull requests, and script the cut and tag steps (#813)

## [2.9.36] - 2027-01-01

### Fixed
- **Markdown inline code-span pairing & page-slice escaping (`internal/extract/`, `internal/hub/`, `hub/src/`).** Keeps `<` raw inside inline code only where every Markdown renderer pairs the same code span (requiring each paragraph line and table cell to pair all of its own backticks in one linear pass and escaping every `<` when a paragraph has leftover backtick runs, backslashes before multi-backtick runs, or backticks adjacent to link syntax or overlapping `[label]` spans), escapes `<` across partial paragraphs returned by `read_artifact` slices on both hubs, strips `|` from code-fence opening lines, and verifies whole-document and sliced output against `commonmark` and `markdown-it` (#803).
- **Browser subresource `robots.txt` checks, worker targets & bypass-host boundaries (`internal/browser/`, `internal/mcpfed/robots_bypass.go`, `docs/`).** Checks every HTTP(S) page subresource (scripts, images, fetch, XHR, beacons, preloads) against `robots.txt` even when tracker blocking is off, pauses and checks cross-site iframes, service workers, and shared workers before requests run, avoids closing the shared DevTools connection on an expired service-worker command deadline, skips host pacing waits when cached `robots.txt` rules already allow a subresource, reads fallback render HTTP status in the isolated world, closes tabs and browser contexts reliably after caller cancellation, and rejects shared-hosting parent suffixes (such as `amazonaws.com`, `windows.net`, `wordpress.com`, `googleusercontent.com`, `eastus.cloudapp.azure.com`, `files.wordpress.com`, and `my.salesforce.com`) in `robots_bypass_hosts` while documenting subdomain matching and WebSocket limits (#804).
- **Node-fetched search pictures, R2 streaming & photo cache pacing (`internal/websearch/`, `internal/nodecall/`, `internal/hub/hubstore/photo_cache.go`, `hub/src/photo-cache.ts`, `hub/src/artifact-read.ts`, `hub/src/routes/artifacts.ts`, `hub/migrations/meta/0009_cached_photos_r2_key.sql`, `docs/openapi.json`).** Builds Cloudflare Hub search-picture requests in Go as binary node calls so connected nodes fetch and upload pictures instead of refusing them, inspects JPEGs whose frame header lies past 32 KiB of metadata, counts the 12-picture cap only across hits that carry an image URL with per-hit `photoSkipped` reasons (`no_node`, `over_limit`, `node_cannot_upload`, `not_image`), streams verified bytes straight into R2 under `photos/` with `GET /v1/artifacts/<sha256>?format=image` (`ETag`, conditional headers, and single-range `206` responses), removes rejected uploads and deletes unused R2 objects and Go Hub blobs during cleanup, serializes same-host Go Hub photo requests with shared `robots.txt` rules, and stops retrying node-refused `bad_request`/`bad_kind` calls across other nodes (#805).
- **Private-thread continuation limits, per-user browser session caps & member search quotas (`internal/agentloop/`, `internal/browser/`, `internal/hub/`, `internal/hub/hubstore/`, `hub/src/`).** Restores every private-data limit on follow-up `threadId` runs across both hubs (restricting calls to MCP servers already read—including `list_tools`—and disabling page-opening browser actions), counts the 4-session browser pool cap per user across keys and grants (evicting the caller's own idle session first and never an active session), and sums self-hosted member search-index quotas across all collections on scrape, crawl, and `ingest-tab` writes while counting `ingest-tab` requests before rendering (#806).
- **Adapter auto-heal field boundaries, twin host scoping, report escaping & fixture redaction (`scripts/adapter-auto-heal.mjs`, `scripts/adapter-rot-report.mjs`, `hub/scripts/fixture-secret-redactor.mjs`, `internal/extract/dsl/`, `.github/workflows/ci.yml`).** Restricts model-written adapter repairs to extraction fields on existing routes while keeping request, match, domain, `universalEngine`, politeness, and access settings unchanged, requires fixed trailing domains on parameterized twin fetch hosts and rejects `rawPathParams` on host captures, verifies auto-heal patches file by file before writing and before opening pull requests (failing closed if git cannot list staged changes), escapes printed fields and neutralizes mentions, links, and issue references in adapter health reports, expands value-shape token redaction across captured fixtures, and runs the repair validator, report escaping, and patch-guard tests in CI (#807).
- **Bounded Nuxt hydration, PDF font budget & titles, company `/about` pages & extraction parity (`internal/extract/`, `internal/extract/dsl/`, `internal/pdftext/`, `internal/company/`, `internal/extract/adapters/`).** Bounds Nuxt payload hydration (`200,000` values per payload, `256` keys per object) and drops oversized payloads cleanly, charges PDF font builds against the parse budget instead of rebuilding past 256 fonts, decodes direct and indirect PDF `/Title` values (UTF-16, UTF-8, PDFDocEncoding) cleanly, restores company `/about` fetching when homepage JSON-LD is incomplete (listing skipped pages in `skippedSources`), avoids silent `12,000`-character cuts in `newsletter-archives`, separates `coursedog` departments into `kind: department` records (with accurate truncation notes and stricter Coursedog page detection), preserves literal `*` in definition terms and link URLs, extracts Markdown titles only from top-level H1 lines outside code fences, sets `truncated: true` and accurate `returned` counts with deterministic key resolution when the record byte cap trims records, skips comments and non-body `</body>` occurrences in wrapperless `xml2rfc` HTML, and updates compiled adapter manifests (#808, #811).
- **OpenAPI origin parity, unified artifact `content`/`format` handling, SDK types & fixture evaluator (`internal/hub/openapi.go`, `internal/artifactpage/`, `internal/extract/site_page_text.go`, `cmd/edgefetch-wasm/`, `hub/src/`, `sdk/ts/`, `docs/openapi.json`, `docs/USAGE.md`).** Resolves Go Hub `/openapi.json` origins using the same proxy-trust rules as OAuth metadata (refusing non-http(s) `EDGEFETCH_PUBLIC_ORIGIN` at Go Hub startup and documenting that rule in `docs/USAGE.md`), parses `GET /v1/artifacts/{id}` `content` and `format` through `artifactpage.ReadContentChoice` on both hubs (`400 invalid_content` / `400 invalid_format`, consistent `ok` and `blobSha256` keys, and documented `format=image` streaming on the Cloudflare Hub), aligns TypeScript `InteractParams` and `CatalogParams` with hub handlers, and shares `extract.SiteMarkdownWithPageText` between scrapes and `eval_adapter_fixture` (#810).

### Changed
- **Cloudflare Hub picture artifact identifiers & real-pages benchmark (`hub/src/photo-cache.ts`, `hub/src/artifact-read.ts`, `docs/openapi.json`, `bench/REAL-PAGES.md`).** Uses the picture's SHA-256 as `artifactId` and `/v1/artifacts/<sha256>?format=image` as `artifactUrl` on the Cloudflare Hub (with `read_artifact` still returning native image blocks), and refreshes `bench/REAL-PAGES.md` on `2.9.36` with `@mozilla/readability` baseline numbers (#805).

## [2.9.35] - 2027-01-01

### Fixed
- **Image photo cache parity, strict structural validation & robots.txt handling (`internal/websearch/`, `internal/hub/hub_route_deps.go`, `internal/hub/hubstore/photo_cache.go`, `hub/src/photo-cache.ts`, `hub/src/robots.ts`).** Enforces structural header checks for PNG, JPEG, GIF, WebP, and AVIF photos (rejecting `text/html` origin responses and unverified brand claims), restricts photo fetches to HTTPS on port 443 with no scheme downgrades, aligns Go Hub photo caching with the Worker (`12` hits max, `24 h` TTL, total wall-clock budget, `noCache`/`maxAgeMs`, operator `User-Agent`, and per-hit skip reasons), and aligns Worker `/robots.txt` redirect and read-error behavior with Go (#792).
- **Browser subresource `robots.txt` checks, isolated DOM queries & explicit bypass hosts (`internal/browser/`, `internal/mcpfed/robots_bypass.go`).** Pauses all browser subresource requests with a bounded deadline to check `robots.txt` before bytes leave Chromium, moves interactive hit-testing and text target lookup into the isolated world, and requires explicit hostnames or `*.domain` patterns in `robots_bypass_hosts` (#793).
- **Hub session caps, OAuth registration bounds, ingest quotas & agent privacy (`internal/browser/`, `internal/agentloop/`, `internal/hub/`, `internal/hub/hubstore/`, `internal/hubrules/`, `hub/src/`).** Enforces per-caller `ingest-tab` rate limits and member search-index quotas on the Go Hub, aligns collection search limits to `50` across both hubs via `passages.ClampSearchLimit`, preserves per-owner kept-session isolation while evicting the oldest idle session across the pool, applies OAuth client registration bounds consistently, and keeps private `agentloop.Research` runs isolated from public web tools (#794).
- **Bounded PDF inline-image scanning and DSL reader limits (`internal/pdftext/`, `internal/extract/dsl/`).** Charges the PDF parse budget on `ID`/`EI` inline-image scans and advances cleanly when `EI` is absent, and enforces bounded DSL HTML/JSON parsing limits (#795).
- **Adapter auto-heal YAML AST validation, least-privilege rot-monitor jobs, report escaping & owner-gated MCP URL probes (`scripts/adapter-auto-heal.mjs`, `scripts/adapter-live-sweep.mjs`, `scripts/adapter-rot-report.mjs`, `.github/workflows/adapter-rot-monitor.yml`, `hub/scripts/fixture-secret-redactor.mjs`, `hub/src/admin/`, `internal/hub/hubauth/`).** Parses auto-heal candidates as YAML ASTs to verify host/domain/method/header invariants, skips non-`dsl: 2` adapters pre-model, refuses to overwrite existing fixtures, splits `.github/workflows/adapter-rot-monitor.yml` into least-privilege jobs with SHA-pinned artifact actions, classifies `/robots.txt` 5xx responses as `upstreamOutage` in live sweeps, neutralizes autolinks and issue references in health reports, adds six public-key patterns to the fixture redactor, and requires the `owner` role (`403 forbidden_role`) for `/admin/api/mcp/probe` and unsaved `remoteUrl` checks on `/admin/api/mcp/test` (#796).
- **Inline code-span `<` preservation, PDF `/Info` titles, company sources & `coursedog` Nuxt path hydration (`internal/extract/`, `internal/extract/dsl/`, `internal/pdftext/`, `internal/crawl/`, `internal/company/`, `internal/hub/`).** Preserves literal `<` inside balanced single-line CommonMark inline code spans via O(N) paragraph-level backtick pairing while failing closed on cross-line or unbalanced spans and sanitizing page-truncated slices before closing trailing backticks; reads PDF `/Info` `/Title` metadata and switches `pdftotext` to reading-order mode; removes the dead Wikipedia REST summary twin and reports deadline-skipped company sources in `Profile.SkippedSources`; adds `HTMLNuxtDataSpec.Path` and `MaxNuxtDataFlatArrayItems` to restore `coursedog` extraction; stops wrapperless xml2rfc HTML scanning at `</body>` and escapes literal `*` inside bold definition terms across `rfc_html.go` and `html_markdown_writer.go`; preserves multi-paragraph HTML-to-Markdown structure, blockquotes, and links in `newsletter-archives`; and aligns `jira-public`, `bis-entity-list`, and Stack Exchange protocol-relative links (#797, #800).
- **SDK raw artifact reads, Go OpenAPI origin resolution, fixture evaluator parity & docs (`sdk/ts/`, `sdk/py/`, `internal/hub/openapi.go`, `internal/extract/site_page_text.go`, `cmd/edgefetch-wasm/eval_fixture.go`, `cmd/edgefetch/mcp_stdio.go`, `bench/real-pages.mjs`, `docs/`).** Sends `?content=raw&format=json` from `readArtifact(..., 'raw')` / `read_artifact(..., fmt='raw')`, drops unused `mode`/`maxChars` from `ExtractParams`, makes `url` optional on Python `scrape()`/`catalog()`, respects configured `PublicOrigin` in Go `/openapi.json`, appends thin-site `## Page Text` and exposes `companionUrl` in `eval_adapter_fixture`, excludes `0`-token Readability failures from paired benchmark medians, updates `docs/ARCHITECTURE.md` and `cmd/edgefetch/architecture_doc_test.go` to cover all 64 Go packages recursively, and aligns `README.md`, `SECURITY.md`, `addon/DOCS.md`, `docs/PROTOCOL.md`, and `docs/mcp-tools.json` (#798).

## [2.9.34] - 2026-12-31

### Added
- **RRF image search, content-hashed photo cache & Firecrawl v2 mixed sources (`internal/websearch/`, `internal/hub/hubstore/photo_cache.go`, `internal/compat/compat.go`, `hub/src/photo-cache.ts`, `hub/src/web-search.ts`, `hub/src/compat.ts`, `cmd/edgefetch-wasm/reactor_search.go`, `docs/mcp-tools.json`, `docs/openapi.json`, `sdk/`).** Adds declarative `serper-images`, `brave-images`, and `searxng-images` search providers with reciprocal rank fusion (RRF), HTML fallback, and parallel multi-group search (`sources: ["web", "images", "news"]`); caches up to 12 verified PNG, JPEG, GIF, WebP, and AVIF hits per image search in content-addressed storage (`cached_photos` metadata with `RejectNonPublicPeer` and per-hop `robots.txt` checks, writing objects only when the content SHA-256 is new or changed and isolating private searches under `private:<user>/`); adds AVIF sniffing in `read_artifact`; and exposes `searchType`, `topic`, `sources`, and `cacheImages` across MCP, OpenAPI, Firecrawl v2 compatibility routes, and the TypeScript and Python SDKs (#789).

### Fixed
- **Bounded PDF object-stream, Type 1 font, and delimited table readers (`internal/pdftext/`, `internal/extract/`, `internal/extract/dsl/`, `internal/docformat/`).** Bounds decoded PDF `/ObjStm` bytes and total cross-reference entries, caps embedded Type 1 font encoding scans to header bytes, avoids quadratic rescanning over `%` comment runs, and enforces per-row cell and byte limits across CSV and TSV Markdown and DSL table formatters (#782, #783).
- **Headless browser download denial, isolated DOM harness evaluation & per-owner session eviction (`internal/browser/`, `internal/hub/`, `hub/src/node-processing.ts`).** Sets `Browser.setDownloadBehavior` to `deny` on browser sessions, evaluates interactive harness reads in an isolated world, scopes kept-session LRU eviction and `/v1/interact` dispatch to the authenticated caller principal, and strips control characters from logged URLs (#784, #786, #788).
- **Hub caller-key scopes, OAuth registration & eviction bounds, ingest quotas, and private-data isolation (`internal/hubrules/`, `internal/mcpfed/`, `internal/hub/`, `internal/crawljob/`, `internal/jobs/`, `internal/agentloop/`, `hub/src/`).** Maps named caller-key scopes (`fetch`, `mcp`, `admin-read`) onto OAuth scopes via `hubrules.CallerKeyOAuthScopes` and requires the `mcp` scope on `/v1/mcp*`; requires explicit server or tool naming before routing scrapes to another user's shared MCP connector; applies global OAuth registration limits after payload validation and preserves recent ungranted clients within `PendingClientProtectMs` up to the `4096`-client ceiling; tightens redirect and loopback extension origin checks; bounds per-caller `ingest-tab` rates, member search-index chunks, crawl step payloads, and hub body reads; validates `http`/`https` schemes on salary observations; and disables outbound web search or public fetch tools once an `agentloop.Research` run reads private data (#787, #788).
- **Adapter repair host invariants & health report escaping (`scripts/adapter-auto-heal.mjs`, `scripts/adapter-rot-report.mjs`).** Rejects automated adapter repairs that alter configured domains, example URLs, or fetch hosts, and escapes upstream text before rendering Markdown health reports (#785).

### Changed
- **Real-pages benchmark stamped on `v2.9.34` (`bench/REAL-PAGES.md`).** Re-runs all 22 benchmark pages on `2.9.34` with `@mozilla/readability` side-by-side comparison.

## [2.9.33] - 2026-12-31

### Fixed
- **Cloudflare Worker concurrency lease expiration (`hub/src/caller-limits.ts`, `hub/src/routes/caller-route.ts`).** Replaces the bare per-user concurrency counter with auto-expiring leases (`DEFAULT_LEASE_TTL_MS = 120_000`) and `request.signal` abort release so cancelled Worker requests cannot strand slots at `429 user_quota_exceeded`.
- **Markdown quality, PDF trimming, Wikipedia redlinks, intra-word inline tags & README heading demotion (`internal/extract/`, `internal/extract/dsl/`, `internal/adaptercompile/rules.go`, `internal/hub/twin_prefetch.go`).** Preserves MediaWiki redlink text, trims Poppler `pdftotext -layout` margin/column padding, ignores table rows and tag dumps in Shopify thin-card `## Page Text` fallback, keeps intra-word phrasing tags joined without spurious spaces, adds fence-aware `demoteHeadings` for embedded READMEs (`crates-io`, `packagist`), adds a `/api/v1/gems/{gem}.json` `Latest Version` companion on pinned `rubygems` routes, follows adapter-trusted companion redirects (`crates.io` -> `static.crates.io`), parses `>64 KiB` Packagist READMEs via DOM, adds `Retries: 1` on idempotent GET twin/companion fetches, and strips PostgreSQL version banners and MDN feedback footers.
- **Browser CDP `no-referrer` ordering race & navigation guards (`internal/browser/`).** Awaits `Network.requestWillBeSent` on Step 1 subresources when `networkId` is present before injecting caller headers, treats `noreferrer` and empty/omitted `Referer` headers in `Network.requestWillBeSent` as no-referrer, adds speculation-rules blocking, and measures Linux confinement at runtime.
- **Hub auth, tenant isolation, cross-runtime parity & deep audit fixes (`internal/hub/`, `hub/src/`, `internal/crawl/`, `internal/socks5/`, `internal/mcpfed/`, `cmd/edgefetch/`, `cmd/edgefetch-wasm/`, `hub/package.json`).** Enforces login lockout before token verification across both hubs, isolates private tenant/ephemeral storage keys, aligns three-runtime `/robots.txt` fail-closed and truncation behavior, enforces OAuth/multi-user authorization on compat routes, adds SOCKS5 self-tunnel guard, remediates 88 declarative site adapters, and updates `ws` in `hub/package-lock.json` (`0` audit vulnerabilities).

### Changed
- **Real-pages benchmark stamped on `v2.9.33` (`bench/REAL-PAGES.md`).** Re-runs all 22 benchmark pages on `2.9.33` with `@mozilla/readability` side-by-side comparison.

## [2.9.32] - 2026-12-29

### Fixed
- **Browser User-Agent parity, popup blocking & pre-request `robots.txt` enforcement (`internal/browser/`, `docs/INTERNALS.md`).** Launches Chromium with `--user-agent` set to EdgeFetch and `--block-new-web-contents`, installs browser-level CDP `Fetch.enable` (Document Request stage) and `Target.setDiscoverTargets` guards so cross-origin iframes (OOPIFs), child frames, initial-load script/meta-refresh redirects (even when tracker blocking is off), and `<a target="_blank">` popups are checked against SSRF rules and `robots.txt` before Chromium sends bytes on the wire (closing unsolicited popups and surfacing main-frame/popup refusals), and updates `docs/INTERNALS.md` to match.
- **End-to-end `>= 1000 ms` per-host pacing floor (`internal/nodecall/call.go`, `internal/fetchtool/raw.go`, `internal/crawl/server.go`, `internal/hub/node_dispatch.go`, `hub/src/fetch-dispatch.ts`).** Floors `pauseMs` at `1000 ms` in `nodecall.Read`, `fetchtool.callForURLs`, standalone `edgefetch serve` (`POST /fetch`), Go Hub `newNodeDispatch` / `partFor`, and Cloudflare Worker `FetchDispatch.send` so low caller values (`pauseMs: 1`) cannot bypass per-host pacing on remote nodes, local server, or local fallback.
- **Maven Central latest-stable selection, `npm-registry`, `jira-public`, `confluence-public` & `dealer-locator-pack` (`internal/extract/`).** Upgrades `maven-central` Route 2 to DSL v2 using `central.sonatype.com/solrsearch/select?...&rows=50&wt=json&sort=v+desc` with pre-release filtering so unversioned pages select the newest stable release (for example `log4j-core` `2.26.1` instead of unsorted legacy versions) and report exact `response.numFound` version counts; scopes `npm-registry` Route 2 `registry.npmjs.org` matching to `pathPrefix: "/@"` and adds versioned `registry.npmjs.org/{pkg}/{ver}` routing; adds `home.jira.mariadb.org` and `issues.apache.org` to `jira-public`; tightens `confluence-public` HTML probes to Confluence-only markers and excludes Jira `/browse/` paths; and switches `dealer-locator-pack`'s example URL off robots-disallowed `api.storepoint.co` to `ws.bullseyelocations.com`.
- **Go Hub `catalog` shrink-guard gating & schema parity (`internal/hub/catalog_run.go`, `internal/catalog/catalog_parse.go`, `docs/openapi.json`, `hub/openapi.json`, `docs/mcp-tools.json`).** Gates `catalog.EvaluateShrinkGuard` in `internal/hub/catalog_run.go` to `StatusComplete` runs so partial/aborted catalog runs never emit `warning: "shrink"`, updates the stale `1 s` comment in `catalog_parse.go`, and raises `catalog.pauseMs` schema `minimum` from `500` to `2000`.
- **PulseMCP HTML attribute stripping & Go Hub outbound `robots.txt` redirects/cache (`internal/mcpfed/registry.go`, `internal/hub/routes_agent_mcp.go`).** Replaces `<[^>]+>` in PulseMCP HTML parsing with linear-time quote-aware tag/anchor scanning (`htmlquote.OpensValue`) so `->` inside StimulusJS `data-action="..."` attributes never leaks into server titles, truncates long PulseMCP titles cleanly with `…`, and upgrades Go Hub `checkOutboundRobots` to follow up to 5 validated redirects with a bounded 512-entry TTL cache (`1 h` rules / `24 h` missing or `>5` redirects / `60 s` distressed).
- **Fixture secret redactor & extraction polish (`hub/scripts/fixture-secret-redactor.mjs`, `internal/extract/dsl/auto_columns.go`, `internal/extract/declarative_format.go`, `internal/extract/dsl/ops_format_collections.go`, `e-bike-state-laws`, `bts-transtats`, `cms-data`, `shopify`).** Extends `newrelic_browser_license_key` to match hyphenated `NRJS-...` keys, adds `sentry_public_dsn` redaction, scrubs captured fixtures (`bicycleretailer-article-html.json`, `planetscale-careers-html.json`), switches `autoColumns` `keys: "row"` record truncation to `autoColumnsCellPlain` (`…`), renders headerless `e-bike-state-laws` tables cleanly without fake `col0`/`col1` headers, replaces prose `sliceMax: 260` with `plainField` truncation in `bts-transtats`, `cms-data`, and `jira-public`, keeps cold `shopify` HTML JSON `records` free of Markdown backslash escapes, and fences 4-space Stack Exchange code blocks after standalone HTML comments or closing block tags in both v1 and DSL v2 formatters.

### Changed
- **Benchmark Shadow DOM stripping & rot-monitor methodology parity (`bench/real-pages.mjs`, `bench/REAL-PAGES.md`, `scripts/adapter-live-sweep.mjs`, `docs/adapters/live-status.json`, `AGENTS.md`).** Strips `<template>`, `<style>`, `<script>`, `<noscript>`, and `<svg>` blocks before `@mozilla/readability` parsing in `bench/real-pages.mjs` (preventing MDN Declarative Shadow DOM CSS from inflating Readability tokens) with an automated token-ratio guard, regenerates `bench/REAL-PAGES.md` on `v2.9.32`, aligns `passCriteria` text verbatim with `classify()` order, and strengthens `AGENTS.md` Rule 10 to require twin-runtime sweeps.

## [2.9.31] - 2026-12-28

### Fixed
- **Browser security & pre-request `robots.txt` enforcement (`internal/browser/`).** Drops `--enable-unsafe-swiftshader` / SwiftShader ANGLE flags whenever Chromium runs without its inner OS sandbox (`--no-sandbox` fallback, passing `--disable-gpu`, `--disable-gpu-compositing`, and `--disable-webgl`), and checks top-level Document navigations against SSRF rules and `robots.txt` at CDP `Fetch.requestPaused` before Chromium sends requests during interactive actions.
- **Per-host pacing floors, keyed-API serialization, Worker `/robots.txt` cache & OAuth CIMD SSRF guard (`internal/nodecall/call.go`, `internal/extract/keyed_request.go`, `hub/src/keyed-fetch.ts`, `hub/src/node-official-api.ts`, `hub/src/robots.ts`, `hub/src/oauth/client-metadata.ts`).** Floors `nodecall.EffectivePauseMs` and keyed official-API pacing at `1000 ms`, serializes keyed API requests per host while honoring operator-configured User-Agent headers, caches and coalesces Worker `/robots.txt` fetches (5 s timeout, 1 h rules / 24 h missing / 60 s distressed TTL), and routes OAuth CIMD metadata fetches through `safePublicFetch` + `isSafePublicHttpsUrl`.
- **`discover_mcps` trust boundaries, PulseMCP parsing & directory `robots.txt` checks (`internal/mcpfed/`, `internal/hub/routes_agent_mcp.go`, `hub/src/mcp-registry.ts`).** Reserves `trustTier: "official"` / `untrusted: false` for EdgeFetch's curated vendor catalog while marking self-published Official MCP Registry entries `trustTier: "registry"` / `untrusted: true`, removes the dead PulseMCP v0 API URL, strips StimulusJS action tokens from PulseMCP HTML cards, and enforces `robots.txt` on every MCP directory fetch (including Glama).
- **`catalog` 429 rate-limit reporting, shrink-guard gating, JSON batch 404s, `bot_document.go` & upstream 502 retryability (`internal/catalog/`, `internal/hub/catalog_run.go`, `internal/hub/origin_error.go`, `internal/mcpserver/finish.go`, `internal/classify/classify.go`, `internal/hubpages/bot_document.go`).** Reports catalog runs as `rate_limited` instead of `time_budget_exceeded` when a 429 `Retry-After` cooldown exceeds the remaining wall-clock deadline, gates `warning: "shrink"` to completed runs, raises Shopify's default catalog pause to `2000 ms`, classifies `KindJSON` 404/410 as `not_found`/`gone` so `fetch_batch` does not halt subsequent same-host URLs, marks non-challenge upstream `502`/`503`/`504` responses `retryable: true`, and derives `robotsToken` from custom User-Agent strings.
- **Extraction fidelity & Issue #761 adapter fixes (`e-bike-state-laws`, `maven-central`, `jira-public`, `nsf-awards`, `ietf-rfc`, `auto_columns.go`, `schema_org.go`, `plain_field.go`, `declarative_format.go`, `readers_html.go`).** Fixes headerless statute tables and Washington RCW content scoping in `e-bike-state-laws`, appends `…` when `plainField` or `autoColumns` truncates text, fences 4-space indented Stack Exchange code blocks before Markdown sanitization, avoids double-escaping/residual `</html>` in `ietf_rfc` Markdown fallback, switches `maven-central` Route 2 to `central.sonatype.com`, removes the navbar login false-positive in `jira-public`, and drops the robots-disallowed `www.nsf.gov/awardsearch/` example URL from `nsf-awards`.

### Changed
- **Rot-monitor classifier, fixture redactor, benchmark fairness & docs parity (`scripts/adapter-live-sweep.mjs`, `hub/scripts/fixture-secret-redactor.mjs`, `bench/real-pages.mjs`, `bench/REAL-PAGES.md`, `SECURITY.md`, `README.md`, `addon/CHANGELOG.md`).** Checks WAF/challenge and robots signals before both `works` and `needs_key` (catching Cloudflare 403s on key-gated adapters and block pages under adapter IDs), adds Honeybadger/New Relic/Affirm patterns to the fixture redactor, normalizes whitespace in the Readability benchmark and fixes even-length medians, updates `SECURITY.md` to match mid-stream `/robots.txt` fail-closed behavior, and removes a duplicate `2.8.38` entry in `addon/CHANGELOG.md`.

## [2.9.30] - 2026-12-28

### Fixed
- **Mid-stream `/robots.txt` read errors fail closed (`internal/crawl/robots.go`, `hub/src/robots.ts`).** Distinguishes genuine mid-stream body I/O errors (such as `io.ErrUnexpectedEOF` / TCP reset) from the 5 s tarpit deadline, discarding partial reads and caching `robots_unreachable` (`Distressed: true`) for 60 s instead of failing open.
- **Per-host pacing floor enforcement (`internal/fetchtool/plan.go`, `internal/hub/node_dispatch.go`, `internal/hub/map_sources.go`, `cmd/edgefetch/cli.go`).** Fixes `fetchtool.pacing()` returning `&asked` instead of clamped `&used`, applies `nodecall.EffectivePauseMs` (`>= 1000 ms`) on local Go Hub fallback dispatches, and raises `map` and CLI `crawl` pauses to `1000 ms` with jitter.
- **`/v1/company` skips disallowed `/w/api.php` hops, honors `SEC_CONTACT`, and clarifies name-only misses (`internal/company/build.go`, `internal/hub/routes_company.go`, `internal/extract/policy.go`).** Resolves Wikidata entities and labels directly through `robots.txt`-allowed Wikipedia articles and `Special:EntityData/<QID>.json`, passes sanitized operator contact emails (`SEC_CONTACT` and `EDGEFETCH_USER_AGENT`) into `sec-edgar`, `weather-gov`, `openstreetmap`, `usajobs`, and `musicbrainz` profiles, and returns a non-retryable `422 company_domain_required` hint when a name-only lookup cannot be disambiguated.
- **`discover_mcps` `version=latest` / `isLatest` filtering, unified User-Agent & `robots.txt` check (`internal/mcpfed/`, `internal/hub/routes_agent_mcp.go`, `hub/src/mcp-registry.ts`, `hub/src/google-places.ts`).** Queries the Official MCP Registry with `version=latest` and drops `isLatest: false` entries so multi-version servers return their current release, aligns outbound headers to `EdgeFetch (bot@edgefetch.dev)`, and checks `robots.txt` before scraping `www.pulsemcp.com/servers`.
- **Adapter fidelity, `association-ams-pack` false-positive fix & cache/budget safety (`socrata`, `shopify`, `npm-registry`, `e-bike-state-laws`, `association-ams-pack`, `job-boards-jsonld-pack`, `auto_columns.go`, `records_budget.go`, `json_twin_sections.go`, `scrape_options.go`).** Tightens `association-ams-pack` probes to structural markers, raises `e-bike-state-laws` table `cellMaxChars` to `1000` and appends `…` whenever `autoColumns` truncates a cell, converts Socrata descriptions via `html_to_md`, stops Markdown `\_` escapes from leaking into Shopify JSON `records`, adds `registry.npmjs.org` matching to `npm-registry`, includes `spaFallback` in the scrape cache key, protects URL fields from ellipsis truncation in `BudgetRecordsForMaxChars`, reports deep-reply truncation in `countComments`, and redacts Searchanise fixture `apiKey=` values.

### Changed
- **Stricter adapter rot-monitor, full retraction disclosures & benchmark fairness (`go.mod`, `docs/SECURITY-LOG.md`, `scripts/adapter-rot-report.mjs`, `scripts/adapter-live-sweep.mjs`, `.github/workflows/adapter-rot-monitor.yml`, `bench/real-pages.mjs`, `docs/mcp-tools.json`, `docs/openapi.json`).** Retracts the full `[v2.8.34, v2.8.39]` `.env` tag range in `go.mod` and updates `SECURITY-LOG.md` / `CHANGELOG.md` disclosures, flags any `works` -> non-`works` transition as a regression and lists blocked adapter IDs, classifies Radware/ShieldSquare HTTP 200 challenges as `blocked_by_site`, stops mapping `401` on `auth_mode: pub` to `needs_key`, probes user-facing HTML `exampleUrls` alongside API `exampleUrls[0]`, includes Readability `title` + `byline` and renders empty HTML parses (`crates-serde`) as `0/2 (0)`, and aligns `interact` tool descriptions with documented container confinement.

## [2.9.29] - 2026-12-28

### Added
- **Learned custom-domain Shopify 1-hop twins (`internal/extract`, `internal/hub`, `#756`).** Warm nodes and hubs remember confirmed custom-domain Shopify storefronts (bounded 2,048-host cache, 24h TTL) and resolve subsequent `/products/<handle>` and `/collections/<handle>` scrapes directly to `.js`/`.json` twins while stopping immediately on same-host HTTP 429s without fallback retries.

### Changed
- **Canonical `www.` sticky node affinity & Shopify pacing (`internal/noderequest`, `hub/`, `#756`).** Strips leading `www.` when deriving sticky host affinity across `/v1/scrape`, `/v1/extract`, `/v1/catalog`, `/v1/map`, and `/v1/crawl`, raises Shopify adapter pacing (`min_interval_ms` and `catalog.pauseMs`) to `2000 ms`, and separates `shopify` and `shopify-storefront-graphql` `exampleUrls` to prevent sweep collisions.
- **Real-pages benchmark stamped on `v2.9.29` with `@mozilla/readability` baseline (`bench/REAL-PAGES.md`, `bench/real-pages.mjs`, `#758`).** Populates side-by-side Readability recall and token counts across all HTML pages, strengthens multi-word phrase checks, and clarifies `n/a` methodology notes.
- **Module retractions & security-log disclosures (`go.mod`, `docs/SECURITY-LOG.md`, `#758`).** Retracts `v2.8.34` and `[v2.9.0, v2.9.1]` in `go.mod` and documents both historical events in `docs/SECURITY-LOG.md`.

### Fixed
- **Shopify Web Bot Auth `Signature-Agent` format (`internal/botauth`, `internal/crawl`, `docs/SIGNED-REQUESTS.md`, `#754`).** Signs requests to hosts identified by `Powered-By: Shopify` or `X-ShopId` headers using Shopify's dictionary `Signature-Agent` format (`sig1="https://<hub>/.well-known/http-message-signatures-directory"`) while keeping Cloudflare's string format on all other hosts.
- **`/v1/company` `robots.txt` enforcement & standard User-Agent (`internal/hub/routes_company.go`, `internal/company/`, `#758`).** Routes all public company API calls through `DispatchFetch` with `robots.txt` enforced under the standard `EdgeFetch (bot@edgefetch.dev)` User-Agent (and allowlisted `sec-edgar` profile on `*.sec.gov`), adding a `robots.txt`-compliant Wikipedia + Wikidata `Special:EntityData` fallback when `/w/api.php` is disallowed.
- **Adapter provenance & evergreen example URL (`e-bike-state-laws`, `lightspeed-ecom`, `#753`, `#758`).** Removes hard-coded external Cornell/LegiScan links from `e-bike-state-laws` and replaces the expired holiday `exampleUrl` on `lightspeed-ecom`.

## [2.9.28] - 2026-12-27

### Changed
- **Real-pages benchmark stamped on `v2.9.28` (`bench/REAL-PAGES.md`).** Re-runs all 22 live pages on `2.9.28`.

### Fixed
- **Release and add-on workflow `CPU_BUDGET_TESTS` sync (`.github/workflows/release.yml`, `.github/workflows/addon-ghcr.yml`).** Removes `TestJobsParadoxOliviaLatency` and updates the expected pass count from `41` to `40` to match `.github/workflows/ci.yml` after `paradox-olivia` was removed in `#742`, so release gate checks pass cleanly.

## [2.9.27] - 2026-12-27

### Added
- **CI zero-broken adapter gate (`internal/extract/adapter_live_status_test.go`).** Enforces `broken == 0`, `robots == 0`, and `blocked_by_site == 0` in `docs/adapters/live-status.json` so non-working or disallowed keyless adapters cannot merge back in (#742).
- **Explicit `liveTested` status flag (`scripts/adapter-live-sweep.mjs`, `docs/adapters/live-status.json`).** Records `liveTested: true` for the `375` live-verified keyless adapters and `liveTested: false` for the `67` `needs_key` adapters that are fixture-tested only and not live-tested against upstream APIs (#744).

### Changed
- **Removed 16 non-working, blocked, or robots-disallowed adapters (`internal/extract/adapters/`, `docs/adapters/removed-adapters.json`, `internal/extract/manifests/`).** Drops the catalog from `458` to `442` adapters, records all 16 removals in `docs/adapters/removed-adapters.json` (`50` total), prunes unused wildcard domain patterns and policies, updates CI CPU-budget test counts, and regenerates compiled manifests and READMEs (#742, #743).
- **Real-pages benchmark stamped on `v2.9.27` (`bench/REAL-PAGES.md`).** Re-runs all 22 live pages on `2.9.27`.

### Fixed
- **Corrected 3 `auth_mode: pub` adapter classifications and live sweep labels (`internal/extract/adapters/`, `README.md`, `cmd/edgefetch-wasm/testdata/`).** Promotes `https://catalog.pratt.edu/courses` as `coursedog`'s first example URL (`works`, `liveTested: true`), marks `discogs` and `stamped-loox-junip` as `auth_mode: key` (updating the two matching WASM `resolve_twin` goldens and regenerating manifests/READMEs), and updates `README.md` and `docs/adapters/live-status.json` to `375` verified keyless, `67` needs_key fixture-tested only, `0` blocked/robots/broken (#744, #745).
- **Replaced removed `ClinicalTrials` example references with `PubMed` (`docs/mcp-tools.json`, `docs/openapi.json`, `hub/openapi.json`, `internal/agentloop/agent_plan.go`).** Keeps tool docs and planner examples aligned with the shipped adapter catalog (#742).

## [2.9.26] - 2026-12-27

### Added
- **Removed-adapter domain registry (`docs/adapters/removed-adapters.json`, `internal/extract/adapter_live_status_test.go`).** Records all 34 deleted robots-disallowed and blocked keyless adapters with their normalized domains and adds `TestNoRemovedAdaptersOrDomainsReintroduced` so they are not re-added as keyless adapters (#738).
- **Opt-out for browser `interact` JavaScript evaluation (`internal/browser`, `internal/agent`, `cmd/edgefetch`).** Adds `EDGEFETCH_DISABLE_INTERACT_JS=1` / `CRAWLER_DISABLE_INTERACT_JS=1` / `--disable-interact-js` / `disable_interact_js` so operators can disable `executeJavascript` steps while keeping them on by default (#738).
- **Manual dispatch for adapter health monitor (`.github/workflows/adapter-rot-monitor.yml`).** Adds `workflow_dispatch:` so maintainers can run the live adapter sweep on demand (#738).

### Changed
- **Adapter cleanup and live keyless sweep (`internal/extract/adapters/`, `docs/adapters/live-status.json`, `README.md`).** Removes 34 keyless adapters blocked by `robots.txt` or anti-bot walls (`492 -> 458`), promotes 16 working secondary `exampleUrls`, tightens `paradox-olivia` filter-label exclusions, and updates `live-status.json` and `README.md` (`374 works`, `68 needs_key`, `1 blocked_by_site`, `0 robots`, `15 broken`) (#738, #739).
- **Consistent `/robots.txt` non-return and bot document schema (`internal/crawl/robots.go`, `internal/hubpages/bot_document.go`, `docs/`).** Applies complete lines already received on mid-stream `/robots.txt` cutoffs (re-checking after 60 s), keeps explicit `429`/`5xx` holds at 60 s, aligns `BotDocument` keys (`robotsToken`, `documentation`, `sourceRepository`, `policies.robotsTxtUnreachable`, `policies.http402`), and syncs `SECURITY.md`, `docs/SECURITY-LOG.md`, `docs/PROTOCOL.md`, `docs/USAGE.md`, `docs/INTERNALS.md`, `docs/FAQ.md`, and OpenAPI descriptions (#738).
- **Real-pages benchmark stamped on `v2.9.26` (`bench/REAL-PAGES.md`, `bench/real-pages.mjs`).** Fixes plain-fetch headers so `go.dev` returns HTTP 200, adds optional Readability baseline loading via `READABILITY_DIR`, and re-runs all 22 live pages on `2.9.26`.

### Fixed
- **Pre-fetch `robots.txt` check for API twins (`internal/crawl`, `internal/hub`).** Adds `RobotsPageURL` so the original page's `robots.txt` is checked before an API twin fetch runs (without holding two host locks simultaneously) and stops retrying `fallbackURL` when refused at `robots_page` (#738).
- **Tab Clipper loopback extension origin & stdio MCP polish (`internal/hubrules`, `internal/hub`, `hub/`, `extensions/browser-clipper`, `cmd/edgefetch`).** Allows `chrome-extension://` and `moz-extension://` origins on tokenless loopback `POST /v1/ingest-tab` only when `X-EdgeFetch-Clipper: 1` is sent (adding `http://[::1]/*` to the manifest), switches local stdio MCP `scrape`/`fetch_url` labels to HTTP/1.1, and teaches stdio `map` to follow `/robots.txt` `Sitemap:` directives (#738).

## [2.9.25] - 2026-12-27

### Added
- **Weekly automated adapter live health monitor (`.github/workflows/adapter-rot-monitor.yml`, `scripts/adapter-rot-report.mjs`).** Runs a scheduled weekly strict live sweep across all 492 adapters, diffs against `docs/adapters/live-status.json`, and maintains a single rolling GitHub issue whenever upstream changes break or recover a route (#735).
- **Universal-adapter false-positive & example-URL key tests (`internal/extract/universal_false_positive_test.go`, `cmd/edgefetch/mcp_stdio_docs_test.go`).** Verifies no `universalEngine` HTML adapter hijacks unrelated directory or docs pages, prevents hardcoded query keys in `exampleUrls`, and locks `README.md` and `docs/USAGE.md` to the exact tools returned by `edgefetch mcp` (#735).

### Changed
- **Strict keyless live adapter sweep (`scripts/adapter-live-sweep.mjs`, `docs/adapters/live-status.json`, `README.md`).** Tightens `works` to require `extractorId === adapter.id`, HTTP 2xx, and non-error Markdown under default keyless settings (`334 works`, `42 needs_key`, `58 blocked_by_site`, `22 robots`, `36 broken`) (#735).
- **Real-pages benchmark stamped on `v2.9.25` (`bench/REAL-PAGES.md`).** Re-runs all 22 live pages against the `2.9.25` binary before tagging.

### Fixed
- **Universal-engine false-positive guards & example key scrubbing (`internal/extract/adapters`).** Tightens DOM/asset markers across 12 `universalEngine` adapters (`bentobox`, `idx-broker-showcase`, `brightspot`, `company-newsrooms`, `q4-ir`, `bullhorn-career-portal`, `staffing-ats-pack`, `canvas-public-courses`, `coursedog`, `edlio-thrillshare`, `finalsite`, `cms-price-transparency`) so outbound `<a href>` links and directory prose never misfire, replaces third-party example query keys with `YOUR_*` placeholders in 4 commerce adapters, and regenerates compiled manifests (#735, #736).
- **Browser Tab Clipper remote HTTPS permissions (`extensions/browser-clipper/`).** Adds `optional_host_permissions: ["https://*/*"]` and requests host permission for configured HTTPS hubs via `chrome.permissions.request` inside the click handler (#735).
- **Documentation & metadata parity (`README.md`, `docs/`, `internal/hubpages/bot_document.go`, `internal/crawl/`, `internal/classify/`, `hub/`).** Reconciles the 8 local `edgefetch mcp` tools across `README.md` and `docs/USAGE.md`, updates crawler docs from HTTP/2 to HTTP/1.1 by default, and simplifies `robots.txt` descriptions across bot metadata and docs without changing runtime behavior (#735).

## [2.9.24] - 2026-12-26

### Added
- **GitHub repository, issue, PR, and release adapter (`internal/extract`, `internal/classify`).** Adds `github-repo` resolving `github.com/<owner>/<repo>` to raw README Markdown via `api.github.com/repos/{owner}/{repo}/readme` (falling back to HTML when absent or rate-limited) and `/issues/<n>`, `/pull/<n>`, and `/releases/tag/<tag>` to the public GitHub REST API; allows `application/vnd.github.raw+json` on `KindText` (#724, #731, #732).
- **Local stdio MCP parity (`cmd/edgefetch`, `server.json`).** Adds bounded 16 MiB in-memory artifact storage plus `extract`, `read_artifact`, and `search_artifact` to `edgefetch mcp` (8 local tools total) and switches `server.json` to the lightweight `:lite` image (#727).
- **Live adapter sweep runner & explicit `auth_mode` (`scripts/adapter-live-sweep.mjs`, `docs/adapters/live-status.json`, `internal/extract`).** Commits the reproducible sweep script, records methodology, backfills explicit top-level `auth_mode` across all 492 adapters, and adds `TestAdaptersDeclareAuthMode` (#727, #728).
- **Import-boundary CI check & change-gated CI fast paths (`cmd/edgefetch/architecture_doc_test.go`, `.github/workflows/ci.yml`).** Enforces core-engine and WASI import boundaries via `go list -deps`, adds `changes`-based job gating, drops duplicate `main`-push test sweeps, and enables BuildKit GHA caching across Docker builds (#729, #730).

### Changed
- **MIT license repo-wide (`hub/LICENSE`, `hub/package.json`, `docs/openapi.json`, `hub/openapi.json`, `README.md`, `docs/FAQ.md`, `.github/CONTRIBUTING.md`).** Relicenses `hub/` from `FSL-1.1-MIT` to pure OSI `MIT` so the entire repository shares a single license (#733).
- **Page-key adapters default OFF (`internal/hub`, `internal/crawl`, `internal/extract`, `hub/`).** Flips `allowPageKeyTwins` / `EDGEFETCH_ALLOW_PAGE_KEY_TWINS` to `false` by default (opt-in only) so embedded front-end key adapters no longer run automatically (#724).
- **Tab Clipper only (`extensions/browser-clipper/`).** Removes remote WebSocket Browser Node mode from the Chrome extension, keeping user-initiated Tab Clipper uploads to `/v1/ingest-tab` over HTTPS or loopback HTTP only (#726).
- **1080px light/dark paused architecture SVGs & docs polish (`docs/assets/arch/`, `docs/ARCHITECTURE.md`, `README.md`, `docs/USAGE.md`, `bench/REAL-PAGES.md`).** Rebuilds all 7 architecture SVGs with light/dark CSS variables, paused-by-default motion, and built-in collision checks (#730); tightens `README.md` with a single-wedge hero, live-verified `398 of 492` adapter count, 5-row comparison table, and 8-vs-20 MCP split; adds release retention policy and `hub/migrations/README.md`; splits `bench/REAL-PAGES.md` into Table A (HTML/PDF) and Table B (API-twin) refreshed at 22/22 key phrases matched (#733); rewrites 18 Go package headers and adds 12 plain-English file banners (#719).

### Fixed
- **Adapter correctness, key scrubbing & `FindExtractors` ranking (`internal/extract`).** Raises `hackernews` nested comment depth/limit with `<p>` separation and truncation notices, tightens `e-bike-state-laws` so non-bicycle statutes do not match, narrows `arc-xp` and `schema-software-app` guards on prose pages, scrubs committed third-party keys from `bazaarvoice`, `yext-locator`, and `fred` fixtures with a CI key lint, and improves `FindExtractors` ranking (#724, #725).
- **Mid-stream `/robots.txt` read errors & security docs (`internal/crawl/robots.go`, `SECURITY.md`, `docs/SECURITY-LOG.md`).** Returns `robots_read_error` on non-deadline `/robots.txt` read failures (preserving the 5 s tarpit deadline), documents `socks5h://`, Chromium confinement, `VAULT_MASTER_KEY` entropy, and TLS 1.2+ curve trade-offs, and updates `SECURITY-LOG.md` through `v2.9.23` (#726).
- **Screenshot `nextCall`, CLI `map` host filter & schema sync (`internal/hub`, `hub/`, `cmd/edgefetch/cli.go`, `docs/mcp-tools.json`).** Raises omitted-`format` `read_artifact` auto-image cap to 4 MiB and omits `format` from screenshot `nextCall` hints for stale cached MCP schemas; restricts CLI `edgefetch map` to same/subdomains by default (`--include-external` opt-in); syncs `mcp-tools.json` and `openapi.json` (#727).

## [2.9.23] - 2026-12-26

### Added
- **Hub-managed Web Bot Auth signing key sync (`internal/agent`, `internal/hub`, `internal/botauth`, `hub/`).** Request signing is now strictly hub-only: set `BOT_SIGNING_PRIVATE_KEY` on the Cloudflare Worker hub or Go hub (`EDGEFETCH_BOT_SIGNING_KEY` remains accepted as an alias on the Go hub) and connected worker nodes receive the Ed25519 key in memory over `/agent/ws` via `bot_auth` / `bot_auth_ack`, advertising `"bot-auth-v1"` in capabilities with zero node key configuration. Standalone local runs no longer sign requests, and the hub enforces TLS for non-loopback key delivery (#722).
- **Public HTML bot documentation page (`GET`/`HEAD /bot`) and BotBase guide (`internal/hubpages`, `cmd/edgefetch-wasm`, `internal/hub`, `hub/`, `docs/SIGNED-REQUESTS.md`).** Every hub now serves an unauthenticated, HTML-escaped `/bot` page alongside `/.well-known/edgefetch-bot.json` and `/.well-known/http-message-signatures-directory` with `X-Content-Type-Options: nosniff`, plus updated Cloudflare BotBase submission instructions (#722).

## [2.9.22] - 2026-12-26

### Fixed
- **HTTP/1.1 default for origin page fetches (`cmd/edgefetch`, `cmd/adapterrecord`, `scripts/all-in-one-entrypoint.sh`).** Pins origin crawl transports (`newCrawlTransport`, `newAgentPrivateTransportWithPool`, and `cmd/adapterrecord`) to HTTP/1.1 by default (`ForceAttemptHTTP2: false`, non-nil empty `TLSNextProto`, and TLS ALPN `http/1.1`) while keeping node-to-hub HTTP traffic (`newHubTransport`) on HTTP/2. Adds `EDGEFETCH_ORIGIN_HTTP2=1` to re-enable HTTP/2 on origin fetches without a rebuild (#720).
- **Refreshed stale adapter examples and HTML fallbacks (`internal/extract`).** Updates example URLs and HTML fallback guards across declarative adapters (including `substack-notes-beehiiv` and `orcid`) and regenerates the compiled adapter manifests (#713, #714).

### Added
- **Live adapter status manifest and cross-platform CI smoke checks (`docs/adapters/live-status.json`, `.github/workflows/ci.yml`).** Publishes the representative live adapter status summary and adds macOS Homebrew and Linux ARM64 binary smoke checks in CI (#715).
- **Pure-vector codebase architecture diagrams (`docs/ARCHITECTURE.md`, `docs/assets/arch/`, `cmd/edgefetch/architecture_doc_test.go`).** Adds seven filter-free SVG architecture diagrams covering runtime targets, package layers, hub/node relay, scrape pipeline, declarative adapters, browser confinement, and tenant storage with automated package-coverage checks (#716, #717, #718).

## [2.9.21] - 2026-12-25

### Fixed
- **Home Assistant add-on options scoping and `/data` root lockdown (`cmd/edgefetch`, `internal/priv`, `addon/Dockerfile`).** Scopes default `/data/options.json` discovery to the Home Assistant add-on runtime (`SUPERVISOR_TOKEN`, `HASSIO_TOKEN`, or `EDGEFETCH_HA_ADDON=1`) and skips `/data` directory ownership changes when no target options file exists under `/data` while keeping add-on secret lockdown intact (#709).
- **Bounded node relay queue, `robots.txt` cache memory budget, and JSON record chunking (`internal/agent`, `internal/politeness`, `internal/jobs`, `internal/docformat`).** Caps waiting `relay` dispatches per node with immediate `503 relay_node_busy` overflow responses, enforces a `24 MiB` total `Registry` cache budget for parsed `RobotsEntry` rules via idle-host LRU eviction (re-fetching `/robots.txt` on the next visit while preserving politeness delays), and bounds `jobs.ChunkJSONRecords` to `2 MiB` / `2,000` records via streaming JSON decoding with clean fallback formatting (#710).
- **Signed release-manifest verification on Hub deploy prep and outbound search hardening (`hub/`, `internal/hub`, `internal/fleet`, `internal/rerank`).** Verifies Ed25519-signed `release-manifest.json` tag and `checksumsSha256` bindings in `hub/scripts/prepare-deploy.mjs`, uses a per-process 32-byte random fallback session key when unconfigured, caps OAuth Client ID Metadata Document reads at `32 KiB`, restricts detailed MCP `list_agents` fleet views to `role == "owner"`, and disables automatic HTTP redirect following on keyed search provider and rerank calls (#711).

## [2.9.20] - 2026-12-25

### Added
- **Embedded Mozilla NSS fallback root certificates (`internal/fallbackroots`).** Registers Mozilla's server-auth CA roots via `x509.SetFallbackRoots` so standalone Linux binaries verify public HTTPS origins on minimal containers without system CA bundles, while leaving system trust stores and WASM builds unchanged (#700).

### Fixed
- **All-in-one Docker Hub seccomp startup (`deploy/seccomp/chromium-sandbox.json`).** Permits 64-bit `chown`, `fchown`, `fchownat`, and `lchown` required during `/data` startup privilege isolation while keeping Chromium's user-namespace sandbox enabled (#700).
- **Site HTML adapter priority and adapter guard fixes (`internal/extract`, `internal/crawl`, `internal/hub`).** Site-specific HTML adapters now run ahead of negotiated or companion site Markdown (falling back to polite site Markdown only when the site adapter returns nothing and honoring `Content-Signal: ai-input=no`), fixes `orcid` and hosted `pm-listing-widgets` adapter guards, regenerates compiled manifests, and bumps pipeline version to `53` (#701, #707).
- **MCP refusal envelopes, catalog status, artifact search aliases, and passage ranking.** Consistent `respectRobots`/`robots` refusal envelopes, `catalog` status fields, `search_artifact` parameter aliases, and improved passage ranking (#699).
- **Bounded PDF parsing and text extraction work (`internal/pdftext`).** Adds explicit work and output bounds across PDF object streams, trailer scans, font widths, CMap ranges, and decoded text extraction (#702).
- **Linear code-fence header and HTML tag chunk scans (`internal/extract`).** Bounds the newline lookahead in `replaceMdnLangHeadersLinear` to the 65-byte window inspected and avoids appending empty chunks when stripping adjacent removed HTML tags (#703).
- **Per-controller local-hub relay isolation (`cmd/edgefetch`, `internal/agent`).** Isolates relayed in-process hub cache state and internal bearer tokens per configured controller URL while continuing to share the node's crawler and politeness limits (#704).
- **Explicit opt-in for shared MCP connectors on scrape (`internal/mcpfed`, `hub/`).** Requires `preferMcp`, `allowedServerIds`, or `allowedMcpTools` before routing scrapes through a shared MCP server owned by another user while keeping automatic routing unchanged for a caller's own servers (#705).
- **Tokenless `--mode=server` request header validation (`internal/hubrules`, `internal/crawl`, `cmd/edgefetch`).** Shares `Host` (pinned to the bound loopback port), `Origin`, `Sec-Fetch-Site`, and JSON `Content-Type` validation with `internal/hub`, while permitting container service `Host` headers under `--allow-unauthenticated` and still refusing browser headers and non-JSON writes (#706).

## [2.9.19] - 2026-12-25

### Fixed
- **Per-host `429` and bot-challenge throttle isolation (`internal/crawl`).** Removed cross-domain `Crawler.bumpGlobalThrottle()` calls so a single rate-limited or challenged origin cannot stall unrelated multi-URL requests on shared worker nodes, while preserving strict per-host `Retry-After` and challenge cooldowns in `politeness.HostState` (#697).
- **Immediate relay failover on node socket disconnect or reconnect (`hub/src/agent-hub.ts`).** Aborts in-flight `pendingRelays` for disconnecting or superseded worker sockets with `502 relay_node_unreachable` so `relayToNode` fails over immediately via `fleet_relay_judge` instead of waiting for the 130 s relay timeout, and guards `recordSocketJob` so closed or `replaced: true` sockets never throw or lose their `replaced` marker (#697).
- **Clean changelog header and provider-safe Phase 2 eval prompts.** Removed the empty `## [Unreleased]` heading above the latest release in `CHANGELOG.md` and `addon/CHANGELOG.md` (#697), and hardened `bench/mcp-eval.mjs` Phase 2 prompts and per-runtime version scoping (#695).

## [2.9.18] - 2026-12-25

### Added
- **Dual-runtime full-feature MCP benchmark (`bench/mcp-eval.mjs` `--target cloud|go|both`).** Exercises direct Go CLI & stdio `edgefetch mcp`, all 20 canonical MCP tools across both the standalone Pure-Go Hub and Cloudflare Workers Hub (26 deterministic contract probes), and 5 multi-turn OpenRouter agentic tasks across Claude, GPT, Gemini, and Grok (#693).
- **Pure-Go Hub 20-tool MCP contract invariants (`internal/hub/mcp_contract_invariants_test.go`).** Verifies cross-provider schema portability, envelope fields, artifact clamping/fallback, collection indexing, and screenshot artifact privacy on the Go Hub (#693).

### Fixed
- **Unified MCP envelope normalization on both Hubs.** Cloudflare Hub (`hub/src/mcp.ts`) and Pure-Go Hub (`internal/hub/mcp_tools.go`) now strip internal `_*` keys and default missing `via` (`"hub"`) and numeric `durationMs` across all 20 MCP tools including `crawl`, `company`, `catalog`, `agent`, `discover_mcps`, `query_mcp`, multi-URL `scrape`, and SSRF refusals (#693).
- **Consistent `fetch_batch(includeBody: false)` `bodyOmitted` & Pure-Go `read_artifact` parity.** `fetch_batch` now emits `bodyOmitted: true` alongside `hasMore` and `nextCall` when bodies are omitted; Pure-Go Hub `read_artifact` serializes `hasMore`, `offsetClamped`, and `formatFallback: "raw_no_derived_markdown"` on `set:` artifacts (#693).
- **Pure-Go Hub screenshot artifact persistence, Windows NTFS private blobs, `scrape(collectionId)`, and standalone CLI/stdio parity.** Persists non-ephemeral/non-relayed screenshots as artifacts (private for `interact`), percent-encodes `:` in on-disk private blob namespaces for Windows NTFS compatibility, supports `scrape(collectionId)` BM25 indexing on Go Hub, formats RSS/data documents in standalone CLI/stdio `scrape`, and defaults stdio `fetch_batch` to `KindScrape` (#693).

## [2.9.17] - 2026-12-24

### Added
- **CI MCP contract & envelope invariants (`hub/test/mcp-contract-invariants.test.ts`).** Audits all 20 canonical MCP tools from `tools/list` for strict cross-provider JSON Schema portability and exercises all 20 tools via `tools/call`, asserting top-level `via`, `durationMs` floors, native MCP image block stripping, and zero leaked internal `_*` fields (#691).
- **Two-phase live MCP & multi-model OpenRouter benchmark harness (`bench/mcp-eval.mjs`).** Verifies deterministic `/mcp` contracts (including `1a -> 1b -> 1c -> 1d` companion cache isolation, artifact seam continuity, fused search cache, and browser `interact` click-by-text + native image blocks) and executes real multi-turn tool-calling tasks across Claude, GPT, Gemini, and Grok via OpenRouter, with hermetic unit tests in `bench/mcp-eval.test.mjs` (#691).

### Fixed
- **Isolated `discoverLlmsTxt: false` scrape cache & self-healing companion probes.** Scrapes with `discoverLlmsTxt: false` now read/write an isolated cache entry so they never overwrite cached `companion_markdown` scrapes or get shadowed by stale primary HTML entries, and pre-existing unprobed HTML cache entries self-heal when `preferOriginMarkdown: true` is requested (#690).
- **Accurate `durationMs` on scrape cache hits and `fetch_url` NXDOMAIN replies.** `maxAgeMs > 0` scrape cache hits now report numeric `durationMs`, and `fetch_url` / `fetch_batch` floor top-level `durationMs` to Hub elapsed time (`stageTimingsMs.totalHubMs` / wall clock) while preserving per-result `results[i].durationMs` across both the Cloudflare Worker and Go hubs (#690).

## [2.9.16] - 2026-12-24

### Added
- **Hub-local MCP telemetry parity.** `list_agents`, `find_extractors`, `search_artifact`, and `search_collection` now return top-level `via: "hub"` and numeric `durationMs` across both the Cloudflare Worker and Go hubs while preserving member fleet redaction (#688).

### Fixed
- **Dual-ETag `304 Not Modified` revalidation for `companion_markdown` scrapes.** Cached companion-Markdown scrapes now preserve `_originEtag` alongside the companion `.md` ETag, verify both ETags on `maxAgeMs: 0` revalidation via a positive fail-closed `CompanionVerified` confirmation (re-fetching unconditionally if the companion `.md` changed/disappeared, a `304` was non-OK, or an older node omitted verification), and honor `discoverLlmsTxt: false` without serving cached companion Markdown (#688).
- **Honest `via` attribution on warm fused `search` cache hits.** Warm post-rerank fused search hits now bracket `"edge-map"` inside `cache:<store>(edge-map+...)` while preserving per-hit `provider` provenance, making clear that zero live `edge-map` node calls occurred (#688).

## [2.9.15] - 2026-12-24

### Added
- **`interact` `click`/`hover` by visible `text`.** `interact` actions now accept `text` on `click` and `hover` to resolve visible interactive controls by normalized text (exact match first, then shortest substring with positive bounding rect) and dispatch trusted CDP mouse input (#685).
- **MCP `durationMs` and `via` timing parity.** Cloudflare Hub MCP handlers for `map`, `jobs`, `salaries`, and `read_artifact` now populate top-level `durationMs` (and `via`) consistently (#685).

### Fixed
- **Post-rerank fused search cache with default collection bound.** `search` now checks the post-rerank `__fused__` cache alongside implicit default collection lookups (`!CollectionsChosen`), serving warm repeats directly when the default collection has 0 hits without re-running live `edge-map` node discovery or rerank calls, while bypassing cleanly when collection hits match (#685).
- **`search` `limit` runtime alias and honest type errors.** `search` keeps its deduplicated `maxResults` MCP schema while accepting numeric or numeric-string `limit` (and other numeric options) at runtime and returning `400 invalid_argument` instead of `"search body must be a JSON object"` on wrong-type fields (#685).
- **Fast cold companion-Markdown scrapes.** Cold scrapes now honor `<link rel="alternate" type="text/markdown">` from `<head>` before guessing `<path>.md`, enforcing same-host HTTPS (including port and userinfo checks) and fetching companion Markdown without redundant artificial self-pauses while preserving SSRF, `robots.txt`, `Crawl-delay`, `429`/`Retry-After`, and circuit-breaker rules (#685).
- **Docs and test suite hygiene.** Updated `docs/ADAPTERS.md` for `compiled.json.gz` embedding, listed related repositories in docs, and renamed version-stamped test files and test names to describe what they test (#685, #686).

## [2.9.14] - 2026-12-24

### Added
- **`fetch_url` `maxChars` alias and paginated Markdown `syntheticFences` hint.** `fetch_url` now accepts `maxChars` as an
  alias for `maxBytes` across MCP schemas, OpenAPI, and Go/Cloudflare hubs. Paginated `scrape` and `read_artifact` Markdown
  responses set `syntheticFences: true` only when the sanitizer actually inserted closing/reopening fenced code block lines.
- **Container CJK fonts for Chromium screenshots.** `Dockerfile.agent`, `Dockerfile.all-in-one`, and `addon/Dockerfile` now
  install Alpine `font-wqy-zenhei` and refresh `fc-cache -f`, eliminating tofu boxes on CJK pages without bloating images.

### Changed
- **Post-rerank fused search cache (`<40 ms` warm hits).** Repeated `search` queries (including `site:` + reranked queries)
  now serve cached post-rerank fused results directly without re-running live `edge-map` node discovery or OpenRouter
  reranking, preserving per-tenant isolation, `target`/`site`/`liveFetch`, and `rerankUnhonored` metadata.
- **Lazy WASM adapter route unmarshaling (`24.50 MiB` first-hit linear memory).** Declarative adapter routes now unmarshal
  lazily on match via atomic `dsl.RawBytes` caching, cutting first-hit WASM linear memory from `29.00 MiB` to `24.50 MiB`
  (zero budget warnings) and speeding up Cloudflare Worker and browser playground cold loads.
- **Faster `304 Not Modified` scrapes.** Revalidated `304` scrapes now skip redundant auxiliary `/llms.txt` and companion
  `.md` fetches, removing unnecessary politeness waits on warm cache hits.

### Fixed
- **MCP contract & discovery edge cases.** `map` now reports `truncated: true`, `hasMore: true`, `discoveredTotal`, and
  `unexpandedSitemaps` when results exceed `limit`; `read_artifact` honors `format: "raw"` on `md:` artifacts for exact
  verbatim slices; `interact` plain `{ type: "observe" }` steps no longer capture unrequested screenshots when
  `includeScreenshots: true`, and click navigations (`urlChanged: true`) no longer report false `redirected: true`;
  single-URL `fetch_url` errors (such as `dns_not_found`) now hoist top-level `outcome`.
- **OAuth 2.1 hardening and README links.** Tightened RFC 7009 §2.1 confidential revocation auth (cross-client no-op),
  kept live-user revocation checks active during the 30-second confidential refresh grace window at `MaxRotations`, capped
  overlapped prior access tokens to one in the Go hub, gated DCR `efs_` secret minting via JSON-parsed
  `token_endpoint_auth_method`, and pointed README `#playground` links to `https://edgefetch.dev/adapters/playground/`.

## [2.9.13] - 2026-12-24

### Fixed
- **Confidential OAuth 2.1 client registration (`client_secret_post` / `client_secret_basic`) and RFC 7009 revocation auth.**
  `/.well-known/oauth-authorization-server` now advertises `["none", "client_secret_post", "client_secret_basic"]`,
  `POST /oauth/register` mints and returns `client_secret` (`efs_...`, `client_secret_expires_at: 0`, SHA-256 hash stored only)
  for confidential clients such as Gemini Web's custom MCP connector, `POST /oauth/token` verifies `client_secret` before
  consuming single-use authorization codes or rotating grants (returning `401 invalid_client` without burning the code or grant),
  and `POST /oauth/revoke` enforces matching `client_secret` when a confidential client authenticates.
- **60-second access-token rotation overlap and 30-second confidential-client concurrent refresh grace.** Refresh rotation now
  keeps the prior unexpired access token usable for up to 60 seconds (in the existing `<= 3` SQLite row budget via
  `prev_access_hash` / `prev_access_expires_at`) and serves deterministic idempotent `(access_token, refresh_token)` replies
  when an authenticated confidential client retries the immediately preceding refresh token within 30 seconds — eliminating
  false-positive replay revocation cascades under distributed OAuth refresh brokers while keeping 0 ms replay revocation for
  public (`"none"`) clients and out-of-window replays.
- **RFC 6750 `error="invalid_token"` challenge, `/mcp/` path-suffixed discovery, and DO `githubAuthEnv` wiring.** Rejected
  non-empty Bearer tokens now return `WWW-Authenticate: Bearer error="invalid_token", ..., resource_metadata=...` to trigger
  silent client refresh (while unauthenticated 401s omit `error=`), both hubs serve path-suffixed discovery metadata
  (`/.well-known/oauth-authorization-server/mcp`, `/.well-known/openid-configuration/mcp`,
  `/mcp/.well-known/openid-configuration`) and trailing-slash `/mcp/`, and `AgentHubDO` passes `env` into
  `createSqliteOAuthStore` so GitHub auth settings stay available across Durable Object RPC.
- **Secret-free token-endpoint rejection diagnostics.** When `EDGEFETCH_OAUTH_REGISTER_LOG` is enabled, refused `/oauth/token`
  calls emit structured `edgefetch.oauth_token_rejected` warnings with zero codes, tokens, secrets, or verifiers.

## [2.9.12] - 2026-12-24

### Fixed
- **Hoisted top-level `etag` and accurate `hasMore` pagination on `fetch_url`.** `fetchtool.Result` now reads `Result.ETag`
  and `Result.Bytes` directly so single `fetch_url` responses hoist top-level `etag` even when `"etag"` is not repeated in
  `headers`, and `includeBody: false` sets `hasMore: true` whenever stored response bytes exist alongside `offset: 0`,
  `nextOffset: 0`, and `nextCall` (while remaining `hasMore: false` on 0-byte responses).
- **OAuth tenant search caching through WASM and 0-hit RRF provider caching.** Removed the shadowing `userId` field in
  `cmd/edgefetch-wasm/reactor_search.go` so `SearchInput.UserID` reaches `websearch.StartSearch` across WASM and repeated
  OAuth `search` calls hit isolated `private:<userId>:` D1 cache entries instead of bypassing cache; also caches clean
  HTTP 200 0-hit provider lists for up to 10 minutes so repeated RRF queries incur `$0` repeat provider spend (`code: "hit"`).
- **Format-aware `scrape` truncation and verbatim raw HTML/JSON artifact storage.** `scrape` no longer persists or emits
  unrequested `markdownArtifactId` / Markdown `nextCall` when neither `"markdown"` nor `"text"` is in `formats`; truncated
  `html`, `rawHtml`, and `jsonText` artifacts are now stored verbatim as 64-hex raw artifacts (never passed through the
  Markdown sanitizer, eliminating `&lt;` HTML escaping) with `nextCall` pointing directly to the raw artifact and exact offset.
- **Sticky-host scrape cache affinity under concurrent fleet relays.** `AgentHubEngine.relayToNode` now keeps `stickyHost`
  pinned to the warm node while its in-flight relay + claimed job load is below `maxJobs`, preventing unrelated concurrent
  traffic from evicting warm `304 Not Modified` scrape revalidation onto cold nodes.

## [2.9.11] - 2026-12-24

### Added
- **Native MCP image content blocks and explicit fallback/clamp telemetry on `read_artifact`.** `read_artifact` now
  accepts `format: "image"` (up to 4 MiB) and auto-returns native MCP `{ type: "image", data, mimeType }` content blocks
  for PNG, JPEG, GIF, and WebP artifacts up to 2 MiB at offset 0 (without leaking base64 blobs across the WASM boundary
  or into the companion JSON metadata block), reports `requestedFormat` / `formatFallback: "raw_no_derived_markdown"` when
  markdown lookup falls back to raw bytes, and surfaces `requestedOffset` / `offsetClamped: true` when `offset > totalChars`.
- **Safe SSRF phase and RFC address-class diagnostics.** SSRF refusals in `crawl`, `fetch_url`, `fetch_batch`, and
  `scrape` now include safe `blocked.phase` (`"robots" | "redirect" | "target"`) and `blocked.addressClass`
  (`"private_rfc1918" | "cgnat" | "link_local" | "loopback" | "unspecified" | "unique_local_ipv6" | "multicast" | "non_public"`)
  with zero raw IP digits, and single `fetch_url` blocks return `httpStatus: 403` with machine-readable `error` and `retryable`.
- **Tenant-scoped search caching, sticky host affinity, and doc-twin deduplication.** Non-owner OAuth callers without
  explicit `visibility: "private"` now cache search results under isolated `private:<userId>:` keys (never reading or
  polluting the shared cache or other tenants); `Fuse` collapses `/path/` and `/path/index.md` / `/path.md` companion
  twins into the canonical HTML URL; `search` exposes top-level `durationMs` and `providerTimings`; and the Worker Hub
  pins single-host `/v1/scrape` and `/v1/extract` calls to warm nodes via 10-minute sticky host affinity.
- **Content-addressed `catalog` `artifactId`, inline sync page, `sku`, `matchedIn`, `queryFields`, and `emptyReason`.**
  `catalog` now stores NDJSON snapshots via the content-addressed artifact store and emits a 64-hex SHA-256 `artifactId`
  readable by `read_artifact` and `search_artifact` (never exposing internal R2 paths or caller IDs), returns the first
  25 projected `records` inline on synchronous runs with `hasMore` + `nextCall`, includes `sku` on `fields: "lean"`,
  ranks primary visible matches ahead of tag-only matches with `matchedIn` + optional `queryFields`, and reports
  `emptyReason` + `note` on empty 200 or unsupported storefronts.
- **Identifier-aware `extract` tokenization and `salaries`/`jobs` completeness telemetry.** `internal/passages` now
  splits camelCase, PascalCase, acronym boundaries, and `snake_case` before lowercasing and filters English filler
  stopwords before the 12-term cap (with all-stopword fallback); `extract` exposes top-level and per-item `durationMs`
  plus provenance (`sourceUsed`, `sourceUrl`, `originStatus`, `revalidated`, `etag`); `salaries` disambiguates bare
  `"Engineer, <specialty>"` titles (`qa engineer`, `mechanical engineer`, `machine learning engineer`, etc.) and emits a
  `counts` breakdown; and MCP `jobs` replies set `complete: false`, `payEnrichmentIncomplete: true`, and
  `coverage: "partial"` when `strictPay` encounters unverified postings (`payUnverifiedCount > 0`).

### Fixed
- **UTF-8 BOM offset seam between `fetch_url` and `read_artifact`.** Enabled `ignoreBOM: true` on `TextDecoder('utf-8')`
  in `hub/src/bytes.ts` so leading BOM characters are counted consistently across `fetch_url` inline previews and
  `read_artifact` paging, and ensured `fetch_url` with `kind: "feed"` on RSS/Atom/XML URLs routes to XML text decoding
  while `includeBody: false` emits `bodyOmitted: true`, `hasMore: false`, and `nextCall`.
- **`scrape` conditional revalidation, `discoverLlmsTxt: false`, multi-URL `via`, PDF `contentSha256`, and HTML `maxChars`.**
  Default `maxAgeMs == 0` now triggers `If-None-Match` conditional revalidation even when `maxAgeMs` is omitted;
  `discoverLlmsTxt: false` skips `/llms.txt` discovery and strips `llms`/`llmsTxt` from cached/revalidated hits; tight
  `maxChars <= 2000` caps `llms.relatedLinks`; explicit `maxChars` caps `html`/`rawHtml` with `htmlTruncated` +
  `htmlArtifactId`; PDF scrapes populate `contentSha256`; multi-URL `scrape` rewrites per-item `results[i].via` from
  `"local-hub"` to `"agent:<siteId>"`; and `focusOnQuery` drops zero-score chunks.
- **`interact` session persistence, failed action telemetry, live `.checked` sync, and CSS-styled checkboxes.**
  Recoverable in-page action failures now append error `ActionResult` entries and keep `keepSession: true` tabs alive;
  resuming a closed/expired `sessionId` without `url` returns HTTP 404 `session_not_found`; `readDocumentHTML` syncs
  live `.checked` and `.selected` properties onto cloned DOM nodes; and `observe` keeps `opacity: 0` checkboxes/radios
  visible and resolves associated `<label>` text and bounds.
- **SEC EDGAR `User-Agent`, `company` `googleMaps` status, and `hiring.locations` cleanliness.** Formatted `*.sec.gov`
  requests with `"EdgeFetch <SEC_CONTACT>"` (avoiding SEC Akamai WAF 403s on parenthesized URLs), gated `googleMaps: "used"`
  on an accepted `Profile.Place` after `Merge`, and filtered workplace-mode tokens (`Hybrid`, `Remote`, `On-site`) out
  of `hiring.locations`.
- **Uniform machine-readable `error` and `retryable` fields on failed MCP JSON tool responses.**

## [2.9.10] - 2026-12-23

### Added
- **Fallback-search diagnostics and loop prevention on `jobs`.** When `fallbackSearch: true` runs, `jobs` now echoes
  `fallbackSearch: true` and `fallbackRan: true`, reports discarded web-search hits via `leadsDropped` and
  `leadsDroppedReasons` (`redirect_url`, `company_token_missing`, `non_https_or_invalid`, `non_public_host`, `duplicate`),
  and never suggests retrying with `fallbackSearch:true` after fallback has already executed.
- **Matched-result pagination (`offset`, `cursor: "match:<n>"`) and explicit `boardOffset` on `jobs`.** `jobs` now
  supports paging matched results via `offset` or `cursor: "match:<n>"` (emitting `truncated: true`, `complete: false`,
  `matchedTotal`, and `nextCursor: "match:<n>"` while preserving `boardSource: "discovered"` and `discoveredBoards`),
  while keeping `boardOffset` and numeric `cursor` values for paging large raw ATS board feeds.
- **Explicit `basis` pay filter and `strictPay` exclusion breakdowns on `jobs`.** Added `basis` (`"base" | "total" | "ote" | "all"`)
  to `jobs`, explicit integer `payUnknownExcludedCount` (including `0`) on MCP `jobs` replies when `strictPay: true`,
  per-cause `payCurrencyExcludedCount` and `payBasisExcludedCount` counts, and sibling-dedup isolation so an earlier
  excluded non-USD sibling never blocks a later valid USD sibling or merges non-USD locations into it.
- **Viewport-prioritized `observe` cap and optional `selector` scoping on `interact`.** When a scrolled page has more
  than 300 visible interactive elements, `observe` now prioritizes elements in and near the current viewport before
  sorting the selected 300 back into document order, and accepts an optional `selector` on `{ type: "observe", selector }`
  to scope numbered refs to a container subtree.

### Fixed
- **Single unambiguous crawl cap on `crawl`.** Omitted the unconditional `pageLimit: 25` field from `crawl` status
  replies (emitting `resultPageSize` only when `hasMore: true`) and stripped legacy `pageLimit` from MCP `crawl` payloads
  so callers see only their configured `limit` and `maxDepth`.
- **Job location deduplication.** Collapsed redundant ATS location labels (e.g. `"Austin, TX"`, `"Austin, US"`, and
  `"Austin, TX, United States"` -> `"Austin, TX, United States"`) across Greenhouse, Ashby, and merged multi-location
  postings.
- **`acalog` universal adapter false positives.** Tightened `acalog`'s prefilter to require real Acalog URL patterns or
  HTML attributes (`<script|link ... acalog-clients>`, `acalog-navigation`, `course_preview_title`, `href="...catoid=..."`)
  rather than bare prose mentions of `*.acalog.com` or `preview_course_nopop.php`.
- **Resumed `interact` sessions, unrequested `records`, and `maxChars` budget fill.** Backfilled top-level `url` when
  resuming an `interact` `sessionId` with `url` omitted, suppressed unrequested Schema.org `records` (and empty
  `records: []` / `returned: 0` leaks under `maxChars`) on `interact`, and tightened `SliceMarkdown` snap thresholds
  (`0.85` paragraph / `0.75` line / `0.60` word) so sliced pages fill close to `maxChars`.
- **`<select><option>` rendering and adjacent inline label spacing.** Synced `<option selected>` attributes during
  browser `select` actions, rendered `<select>` controls as their selected/active option instead of gluing every `<option>`
  together, and added post-code-stash spacing for adjacent inline label boundaries (`</strong><span>`, `</a><span>`,
  `</button><a>`) while leaving syntax-highlighted `<pre><code><span>` tokens untouched.

## [2.9.9] - 2026-12-23

### Added
- **Provider-neutral MCP conformance and artifact-paging regression suites.** Added `internal/mcpserver/conformance_test.go`
  and `hub/test/mcp-provider-conformance.test.ts` validating output serialization invariants across all 20 canonical MCP tools
  and all supported protocol versions, including simulated ChatGPT MCP bridge unwrapping, `scrape(maxChars)` to `read_artifact`
  paging, `search_artifact` offset handoff, and `fetch_batch` raw JSON artifact retrieval.
- **Explicit `usedAdapters`, `candidateAdapters`, and `stepsSummary` diagnostics on `agent` responses.** `FormatPublicAgentResponse`
  now separates adapters/connectors that actually extracted cited sources (`usedAdapters`) from pre-fetch router candidates
  (`candidateAdapters`) alongside backward-compatible `routedAdapters`, and emits a concise secret-free `stepsSummary` even
  when `trace: true` is not requested.
- **Agent ergonomics across `scrape`, `jobs`, `salaries`, `map`, and `fetch_url`.** Truncated MCP `scrape` replies include a
  ready-to-use `nextCall` (`{ tool: "read_artifact", arguments: { artifactId, offset } }`); `jobs` accepts an explicit
  `boardUrl` override and adds a recovery `suggestion` when `coverage: "none"`; `salaries` exposes top-level `dedupedFrom`
  and `currencyNote` when multiple currencies appeared in raw postings; filtered `map` calls (`search` set) include per-entry
  relevance `score`; `fetch_url` adds a `hint` on `200 OK` HTML reminding callers to prefer `scrape`/`extract`; and `agent.llm`
  schemas include concrete OpenAI, Anthropic, and Ollama JSON examples.
- **Browser confinement documentation in `SECURITY.md`.** Documented what `browserConfinement: "container-mac+loopback-proxy"`
  means when `browserSandbox: "off"` on container and Home Assistant OS nodes, covering non-root MAC/AppArmor confinement,
  pipe-only CDP without a TCP port, scrubbed token-free process environments, ephemeral temporary profiles, and post-DNS
  loopback SSRF proxy validation.
- **`/admin` 12-hour AM/PM vs 24-hour clock toggle.** Added a persistent `Time: 24h` / `Time: 12h AM/PM` chip in the
  dashboard header (`ef_admin_clock` in `localStorage`) that switches poll timestamps, activity-log timestamps, and
  hover tooltips between 24-hour and 12-hour AM/PM formats.
- **Explicit `skippedSources` diagnostics on `company` and top-level `mode` on `search`.** When Wikidata resolves an SEC
  CIK but `SEC_CONTACT` is not configured (or an upstream SEC fetch fails), `company` now records `skippedSources`
  (`[{ source: "sec_edgar", reason: "sec_contact_not_configured" | "upstream_unavailable" }]`) and a matching warning;
  `search` responses now echo the resolved `mode` (`"rrf"`, `"fallback"`, etc.) at the top level and serialize
  `"hits": 0` in `trace` for zero-hit provider calls.
- **Lean MCP payloads for `company` and `salaries` with opt-in `includeMarkdown`.** MCP `company` and `salaries` now omit
  the duplicate rendered `markdown` summary by default while keeping all structured fields intact, and accept
  `includeMarkdown: true` when callers want the formatted Markdown included.

### Changed
- **Repository layout cleanup and `internal/extract` subsystem organization.** Moved community and release config files
  (`CODE_OF_CONDUCT.md`, `CONTRIBUTING.md`, `SUPPORT.md`, `goreleaser.yaml`) into `.github/`, Dockerfiles and
  `compose.agent.yaml` into `deploy/docker/`, and the shared wire-contract fixture into `internal/crawl/testdata/`;
  split the three largest files in `internal/extract/` (`sanitize.go`, `declarative.go`, `html_doc_extract.go`) into
  12 cohesive subsystem files and renamed legacy `*Go`-suffixed internal helpers; overhauled `README.md` with updated
  architecture and terminal visuals, truthful governance wording, and `v2.9.9` real-page benchmarks.
- **Faster parallel CI and deterministic recorded-fixture replay.** Rebalanced `go` and `go-extra` CI jobs (cutting
  pull-request CI time from ~20 min to ~11 min with all 9 required checks and 100% of tests preserved), added
  `RouteDeps.Now` clock injection so recorded `JobPosting` fixtures never fail on calendar rollover, and included
  `.html`/`.js`/`.css` inputs in `hub/scripts/build-wasm.mjs` staleness checks.

### Fixed
- **Responsive `<svg role="img">` diagrams and `aria-hidden="true"` paragraphs in HTML extraction.** Stripped
  `<p aria-hidden="true">` legend/decorative blocks so visual diagram legends no longer leak into Markdown prose, and
  preserved deduplicated accessible `role="img"` `<svg>` captions (`aria-label`) as plain descriptions.
- **`salaries` no longer tags unlabelled `$` ranges on exclusively non-US postings as `USD`.** When an ATS or free-text
  pay range lacks an explicit currency code and every job location is outside the United States (such as `"Canada - Remote"`),
  `SalaryObservationFromJob` skips the ambiguous assumed-`USD` observation rather than polluting USD percentiles.
- **MCP `read_artifact` no longer collides with `CallToolResult.content` in ChatGPT MCP clients.** MCP `read_artifact` now
  projects the slice payload from top-level `"content"` to `"text"` (matching `search_artifact`), always echoes `"ok": true`
  and `"artifactId"`, and omits top-level `"content"` and `"markdown"` keys on MCP while keeping REST `GET /v1/artifacts/{id}`
  and SDK contracts unchanged.
- **Stricter agent adapter routing eliminates false-positive keyword matches.** `FindRelevantAdapters` in `Routing` mode now
  uses whole-token and bounded-phrase matching, ignores generic documentation/extraction modifier words, and does not
  pre-route off-host site adapters (such as `klaviyo-attentive-forms`) when explicit seed URLs are provided on an unindexed
  host.
- **`crawl` status replies now echo the crawl's configured `limit` and `maxDepth`.** Previously `StatusReply` wrote the
  status pagination slice default (`25`) into `"limit"` and omitted `maxDepth`; responses now report the crawl's actual
  configured `limit` and `maxDepth` alongside `pageLimit` for status pagination.
- **`jobs` `fallbackSearch` quotes the company phrase, unwraps/drops search redirect wrappers, and drops off-company leads.**
  `PlanFallbackSearch` now builds `"<company>" <query> careers`, and `unverifiedLeads` unwraps valid public `https://`
  targets from search redirect wrappers (`google.com/goto`, `google.com/url`, `bing.com/ck/a`, `duckduckgo.com/l/`) while
  dropping opaque wrappers and unrelated generic job-directory hits.
- **`salaries` returns `null` percentile blocks when `matched` is 0 and exposes top-level `parsed` metadata.** Empty salary
  reports no longer emit zero-filled `p10`..`mean` objects or `basis: "all"`, and every `salaries` reply includes `parsed`
  (`rawTitle`, `titleFamily`, `seniority`, `senioritySource`, `refreshedBecause`) documenting title normalization and why a
  live jobs refresh ran.
- **`interact` returns `actions` only without duplicating `actionResults`.** Eliminates redundant payload doubling on
  multi-step interactive browser calls across both REST and MCP.
- **Compact search results (`detail: "compact"`) preserve `provider` provenance and omit `providers: null`.** Compact mode
  now trims snippet length without erasing which search provider produced the hit.

## [2.9.8] - 2026-12-23

### Fixed
- **Long JSON results in `/admin` scroll inside their box.** A result in the fetch tester or the connector test used to make
  the whole page as wide as its longest line.
- **A page that needs a browser reaches a node that has one (Cloudflare hub).** Such a page gave its real text or almost
  none, depending on which node was next in line, and a node without a browser wrongly said that no connected node has
  one. The hub now asks a node with a browser when the first one lacks it. This covers a scrape of one page; nodes of
  older versions work too. A scrape of several pages still returns what the first node read, with a warning that says so.
- **MCP Server Sharing in `/admin` follows the connectors.** A server is listed as soon as it is saved, and leaves the
  list when it is disconnected, without a reload.
- **Caller keys in `/admin` are labeled as caller keys.** The list of MCP clients called them "OAuth 2.1". The Caller API
  Keys table now also shows the `key:…` name that the activity log uses for each key.

## [2.9.7] - 2026-12-23

### Added
- **Conditional scrape revalidation reports `originStatus: 304`.** When `scrape` with `maxAgeMs: 0` revalidates a cached
  entry against the origin and receives `304 Not Modified`, the response now includes `"originStatus": 304` alongside
  `"cached": true` and `"revalidated": true`. Both `docs/mcp-tools.json` and `openapi.json` document conditional
  revalidation on `maxAgeMs` and `ScrapeResponse`.
- **RFC 6749 section 2.3.1 HTTP Basic `client_id` support on `POST /oauth/token`.** OAuth clients that send `client_id`
  via `Authorization: Basic` (including URL-encoded Client ID Metadata Document URLs) now exchange codes and rotate
  refresh tokens on both the Go hub and Cloudflare hub, while conflicting header/body `client_id` values are rejected.

### Changed
- **Multi-client MCP and OAuth browser compatibility for Claude, Gemini, OpenAI, and Grok.** Added `grok.com`, `x.ai`,
  `gemini.google.com`, `aistudio.google.com`, `perplexity.ai`, and `mistral.ai` to `trustedMCPHosts`, added
  `mcp-session-id` and `traceparent` to OAuth CORS allowed headers, forwarded `OAUTH_REDIRECT_ALLOWLIST` into Cloudflare
  `/mcp` origin checks to match the Go hub, and updated `docs/USAGE.md` with OpenAI Platform and xAI callback hosts.
- **OIDC discovery scopes tolerated during OAuth authorization.** `ParseScopes` now accepts and ignores standard OIDC
  discovery scopes (`openid`, `profile`, `email`) alongside `offline_access` so OIDC-aware MCP clients reading
  `/.well-known/openid-configuration` do not fail with `invalid_scope`, while unknown scopes remain rejected.
- **Portable tool schema and complete MCP `initialize` instructions.** Replaced the JSON Schema type array on
  `search.rerank` with `anyOf` (`boolean` or `string`) for broader client schema compatibility, updated MCP `initialize`
  instructions to cover all 20 tools (including `company`, `salaries`, multi-URL `scrape`, and conditional revalidation),
  and aligned Go hub `401 WWW-Authenticate` replies with RFC 9728 `resource_metadata` discovery.

## [2.9.6] - 2026-12-23

### Fixed
- **Standalone Cloudflare Hub archives bundle `hub/openapi.json` directly (#668).** `hub/src/openapi.ts` now imports a lockstep
  copy of `docs/openapi.json` stored at `hub/openapi.json`, so `edgefetch-hub.tar.gz` builds cleanly outside the monorepo.
- **Company profiles report `googleMaps: "skipped"` when `includePlaces: false`.** Disabling Google Places now skips the
  lookup on both the Go engine and Cloudflare hub without reporting `"no_result"` or `"not_connected"`.
- **Adapter lookup uses whole-token matching for 3-character tokens.** Queries such as `"SEC 10-K"` no longer pad results
  with substring matches like `"security"` or `"MenuSection"`.
- **Passage chunking keeps short standalone bold metric lead-ins with the following block.** Values such as `**200 ms**` or
  `**99.9%**` stay attached to the card text they introduce instead of being stranded at the tail of the previous chunk.
- **Job snippets preserve normal parentheses and trim at word boundaries.** `sanitizeATSMarkdownText` keeps regular `(...)`
  unescaped while still escaping `\](` against Markdown link injection, and `trimSnippetUTF16` stops mid-word clipping and
  strips dangling trailing bullet labels.
- **Salary aggregation filters `maxAgeDays` by `postedAt` when present and labels remote rows clearly.** Stale postings that
  were freshly scraped no longer pass a 180-day window when `postedAt` is older, and remote-bucketed samples preserve remote
  context (for example `"Remote (San Francisco)"` or `"Remote - US"`).

## [2.9.5] - 2026-12-23

### Fixed
- **Opt-in error telemetry eligibility and built-in adapter-ID scrubbing avoid cold manifest bundle loading.**
  `errorreport.MayReport` now checks only span status, outcome, WAF vendor, and HTTP status without compiling report
  regular expressions or decompressing the embedded adapter manifest bundle, and `adapterOf` short-circuits empty and
  built-in adapter IDs before loading manifest IDs. This avoids unnecessary cold-isolate WASM memory growth on the
  Cloudflare hub and prevents cold-start shutdown flush timeouts in `internal/otel` under heavy concurrency.
- **Release and Home Assistant add-on test workflows match pull-request CI's test split.** Both
  `.github/workflows/release.yml` and `.github/workflows/addon-ghcr.yml` now run the same 16 single-threaded catalog
  sweeps and 41 CPU-budget `-race` tests separately from the parallel race suite.

## [2.9.4] - 2026-12-23

### Changed
- **Google OAuth relay redirects are path-scoped, and rejected OAuth registrations can be logged on demand.** When
  `oauth-redirect*.googleusercontent.com` hosts are listed in `OAUTH_REDIRECT_ALLOWLIST`, EdgeFetch accepts only
  Gemini's `/(r|a)/user_bound_custom-mcp-<id>` paths (rejecting arbitrary Cloud project IDs, dot segments, encoded
  slashes, queries, and fragments). Set `EDGEFETCH_OAUTH_REGISTER_LOG=1` (off by default) on either hub to log
  secret-free diagnostics when `/oauth/register` refuses a client.
- **`robots_bypass_hosts` now accepts `*` for all external public domains**, and explicit entries or `*` also override
  `strict_robots` adapter hosts when a caller sends `respectRobots: false`. SSRF / private-network / IP-literal /
  internal-host checks and host pacing remain enforced.
- **Collections are searched the same way on both hubs.** The Go hub now cuts a page at its headings and sentences, with
  some overlap, like the Cloudflare hub. Pages that are already stored keep their old passages until they are saved again.
- **The command line works the way you first try it.** `edgefetch example.com` reads the page, a mistyped command names the
  one you probably meant, and `edgefetch` with no arguments or settings shows the help. These used to end in a JSON error
  about server security. When a site refuses a page, the message now says why and what to try.
  Flags take their value after a space too: `--query "text"` as well as `--query="text"`.
- **`edgefetch init --dry-run` shows only the entry it would add.** It used to print the whole settings file of each
  client, including the keys of other servers.
- **Nodes do all the reading; the Cloudflare hub no longer has a page reader of its own.** A node answers every `scrape`,
  `extract`, `map`, `interact`, `jobs`, `company`, `catalog`, crawl and batch request. The hub keeps accounts, quotas, API keys,
  stored pages and the language model. It asks keyed APIs and search providers itself and sends a node only their answers.
  **Before you deploy this hub:**
  - Update your nodes to 2.9.4 or later. Without one, these requests get a 503.
  - Move the settings for OCR, Firecrawl, Crawl4AI and page keys from the hub to your nodes. The hub's `/admin` no longer
    shows those keys, and the answers no longer have `pdfOcr`, `spaFallback` and `spaFallbacks`.
- **Signed adapter packs are gone.** They were never in use: no signing key was ever created, so every pack was refused.
  Adapters come with each release. Answers and `/health` no longer have `packSeq`, which was always 0.
- **Answers from nodes differ in a few ways.** A site's error on `scrape` is a 422. `interact` without a node that has a browser
  is a 503 (`no_agents`). A page over 4 MiB is read instead of refused. A site that asks not to be used as AI input
  (`Content-Signal`) is a 451. `changes` compares with your last request that asked for `changes`. Addresses such as
  `co.uk` and `github.io` are read like any other.
- **`scrape` on the self-hosted hub and in `edgefetch serve` answers in the same shape as the Cloudflare hub.** It reads
  shops, content systems, recalls, GitHub pages, job postings and schema.org data from the sources that the Cloudflare hub
  uses, opens a browser when a page has no text without one, and adds `author`, `publishedTime`, `modifiedTime`, `siteName`,
  `structured`, `jobPosting`, `redirected` and `contentSha256`. Check these if you parse the answers: `structured` replaces
  `hydration` and `schemaOrg`, `attributes` is `{ "items": [...] }`, PDFs have the content type `application/pdf`, and a file
  without text is a 422.
- **`jobs` on the self-hosted hub answers like the Cloudflare hub.** `sourcesUsed` and `discoveredBoards` replace `total`,
  `returned`, `boards`, `adapterId` and `singlePost`. `limit` is 50 at most (it was 100), `verify` takes 100 addresses (it was
  20), and a search without a search provider is a 503 (`search_backend_unavailable`).
- **`catalog` on the self-hosted hub** no longer repeats the products in the answer to a POST; read them from the run. It
  waits between pages, follows a shop's rate limit, and compares only runs that finished.
- **Plain output starts with the page title** when the page has no main heading of its own.
- **Both hubs check `includePaths` and `excludePaths` with the same code.** The Cloudflare hub used to refuse some valid
  patterns, such as `(a|b)+`, because it judged how long they could take. Every pattern now runs in linear time.
- **`agent` runs the same code on both hubs.** The self-hosted hub now reads several pages at once, uses the `threadId` of an
  earlier run, shows the model the parts of a page that matter for the question, ends with an answer when a run reaches
  its limits, and sends the same progress events. It keeps no pages of private runs.
- **Both hubs apply the same rules to tools of connected MCP servers.** A tool that does not say whether it only reads
  now needs your consent on either hub, and the self-hosted hub lists only the read-only tools of a vendor that is limited
  to reading.
- **The Strava, Trailforks and Garmin Connect tools show the arguments they take** and use all of them. `page`, `region`,
  `rows` and time ranges used to be dropped. A Garmin route ID that is not valid is now an error.
- **Adapter files describe a site with rules, not with names of built-in Go code.** `jsonMode`, `textMode`, `commerceMode`,
  `icimsPortal` and `pathParam` under `extract` are gone; a file of your own that has one is refused with the field's name.
- **Crawls and batch scrapes on the self-hosted hub run in the background.** `POST /v1/crawl` and
  `POST /v1/batch/scrape` answer at once with a status address, as on the Cloudflare hub; `"sync": true` waits for the
  result. A crawl now starts from the sitemap, follows `excludePaths`, `allowExternalLinks`, `sitemap` and `delay`, and
  sends signed webhooks. Cancelling a job stops its requests. Job results are kept for a day.
- **`fetch_url` and `fetch_batch` run the same code on both hubs.** `allowLarge` returns up to 16 MiB as documented; the
  Cloudflare hub stopped at 64 KiB. `fetch_batch` on the self-hosted hub shows bodies only when you ask for them, at most
  64 KiB each, and one refused address no longer fails the others.
- **`discover_mcps` runs the same code on both hubs.** The self-hosted hub now says which directories did not answer,
  asks Glama when `GLAMA_API_KEY` is set, and asks all directories at once. A directory whose answer cannot be read now
  counts as one that failed.

### Added
- **Multi-URL `scrape`, source provenance, and freshness headers.** `scrape` now accepts `urls` (up to 15 addresses in one call, with a shared inline character budget and per-URL `markdownArtifactId` spillover), reports top-level `sourceUsed` and `sourceUrl` (plus `originSha256`, `companionSha256`, and a warning in `warnings` when falling back to `origin_html` because an `.md` companion is older than the HTML page), and includes upstream `etag`, `lastModified`, and `upstreamCacheStatus` in `metadata`.
- **`company` and `salaries` on the self-hosted hub and in `edgefetch serve`.** They were only on the Cloudflare hub.
  Pay ranges come from the job boards that `jobs` searches read, and are kept in the data directory.
- **Crawls, batches, searches, collections and salaries follow one set of rules on both hubs.** Numbers may be sent as text.
  An unknown webhook event is a 400 that names the valid ones, `ignoreInvalidURLs` must be a boolean, and a malformed
  collection name is a 400. A collection name that starts with `private:` is refused.
- **The Go hub answers more like the Cloudflare hub.** A member's crawls and batches are private. A crawl that ran out of time
  with pages read is `completed`. `GET /v1/hosts/gaps` has the fields of the Cloudflare hub instead of its own. A malformed
  artifact ID is a 400, and a page of a stored text is 65,536 bytes unless you ask for another size. `search` can read several
  collections and says in `unhonoredOptions` what it could not do.

### Fixed
- **Scrape output, progressive disclosure, SVG auto-detection, and JSON-LD scoping:**
  - `scrape` no longer duplicates `rawHtml` when `formats` only requests `html`, and sets `rawHtmlSameAsHtml: true` instead of serializing identical strings twice when both are requested.
  - HTML-to-Markdown preserves `<details>` and `<summary>` progressive-disclosure state (`open` vs collapsed) instead of flattening hidden sections into prose.
  - `fetch_url` auto-detects `.svg`, `.vtt`, `.txt`, `.md`, `.yaml`, and `image/svg+xml` / `text/*` responses as `kind: "text"` with accurate skip hints.
  - Embedded `VideoObject`, `ImageObject`, and `AudioObject` JSON-LD entities no longer override page-level `metadata.publishedTime` or `siteName` on non-watch pages.
- **Self-hosted Go hub waits for a busy node slot when `target` is `"agent"`**, even when the local fallback crawler is enabled, instead of immediately returning `503 no_agents`.
- **Total upstream failures no longer return HTTP 200 or `ok: true` / `isError: false`.** On both hubs and stdio MCP:
  - MCP `agent` strips `stream: true` and returns the real execution outcome instead of discarding the SSE stream and fabricating `"SSE stream completed"`.
  - `/v1/salaries` checks that its live `/v1/jobs` refresh succeeded before setting `refreshed: true`.
  - Stdio MCP `map`, `doctor`, `fetch_url`, and `fetch_batch` now report `isError: true` (and `ok: false` for `map`) when every source or check fails.
  - Connected remote MCP `tools/call` rejects empty HTTP `202`/`204` responses to JSON-RPC requests (`502 remote_mcp_invalid_jsonrpc`) while continuing to accept them for notifications.
  - `/v1/search` returns `502`/`503` with `ok: false` and `error: "search_providers_failed"` (preserving `providerErrors`) when external search providers are configured, every attempted provider fails, and zero local hits exist.
  - Synchronous `POST /v1/crawl` (`sync: true`) and synchronous MCP `crawl` return `502`/`503` with `ok: false` and `error: "crawl_failed"` when zero pages are fetched.
  - `POST /v1/company` returns `502` `company_sources_unavailable` when no external source succeeds, instead of echoing caller input as `ok: true`.
  - Synchronous `POST /v1/catalog` (`sync !== false`) returns `502`/`503` when `ok: false` and `pagesRead === 0`, and MCP `tools/call` marks any tool reply with `ok: false` as `isError: true`.
  - Closing an active `/v1/interact` session propagates 5xx backend node errors instead of reporting `closed: true`.
- A Firecrawl-style crawl on the Cloudflare hub may ignore robots.txt on the sites that the owner listed in the dashboard, like any other crawl.
- On the Cloudflare hub, the sign-in link of a connector keeps the older SSE transport. Signing in to a connector at another address drops the tools of the old one, and the server counts as checked only once its tools were listed.
- When the Cloudflare hub cannot read the robots setting, it no longer uses an older copy of it. Only the hosts from the hub's configuration count then.
- Testing a connector on a Cloudflare hub without a vault key gives 503 `vault_master_key_unconfigured`, not 500.
- On the Cloudflare hub, a closed or community connector no longer supplies its API key for official APIs.
- The Cloudflare hub tells connected MCP servers its real version.
- The self-hosted hub checks connectors as the Cloudflare hub does: refusals have a message, directory metadata (`trustTier`, `untrusted`, `source`) is checked on connect, and `routeScrapeDomains` is accepted.
- On the self-hosted hub, a connected MCP server that times out gives 504 `remote_mcp_timeout`, and one that answers with an HTTP error gives `remote_mcp_http_error`.
- **The Go hub logs what the Cloudflare hub logs about access:** GitHub sign-ins and refused ones, issued OAuth tokens,
  refresh tokens used twice, revoked grants, the telemetry switch and tracker list updates.
- **A lockout says how long it lasts.** After too many wrong tokens, both hubs show the minutes that are left. They
  used to say 10 minutes, whatever was left.
- **On the Go hub, a stored owner whom the settings no longer allow** loses the role and every session at the next sign-in,
  as on the Cloudflare hub.
- On the self-hosted hub, a fetch that no node could take says why, with the same codes and texts as on the Cloudflare hub: `no_agents`, `browser_worker_required`, `all_agents_rate_limited` or `agent_failed`. It used to say `hub_unavailable`. If the nodes that tried it failed, the status is 502 and not 503.
- `POST /fetch` on the self-hosted hub refuses session cookies and enforces the hourly Wikipedia limit (returning 429 with `Retry-After`). A bad `site` gives `bad_target`, not `bad_site`.
- The activity log of the Cloudflare hub shortens long details. Before, an entry with long details showed none.
- The activity log of the self-hosted hub shows when a node reports ready.
- The Cloudflare hub reports a JPEG screenshot as JPEG, not as PNG.
- A batch scrape that has expired can no longer be cancelled on the Cloudflare hub; the answer is a 404.
- The webhook of a finished crawl names the collection as you named it on both hubs. The self-hosted hub sent its internal key.
- A Firecrawl-style crawl request with a collection name that is not allowed says what is wrong with it.
- A search provider no longer stays switched off after one failed trial call that was planned but never sent.
- Private searches on the Cloudflare hub count toward the monthly search budgets. Their queries are still not stored.
- Web search on the self-hosted hub waits between requests to a provider, honours a provider's request to slow down, marks results that try to instruct the model, and returns the same fields as the Cloudflare hub.
- Reranking search results respects the time limit of the search, and its cost counts together with that of the providers.
- A search that a node runs through the Cloudflare hub gets the text of each result again, so job searches on nodes can read it.
- **A question about a stored artifact runs the same way on both hubs.** `/v1/agent` with `artifactId` and a research run now share one driver in Go. The `agent.started` event of a question carries the same fields everywhere (status, artifact ID, effort, limits), its tool calls appear in the request trace, and a question that breaks off keeps the progress it had.
- On the Cloudflare hub, polling an agent run from another Worker instance shows when the run has ended. Before, the first "processing" answer could be repeated until the run expired.
- Cancelling an agent run holds when the run goes on in another Worker instance. Before, that instance could store it as running again.
- Cancelling a batch scrape that has already ended keeps its result.
- A crawl that runs out of time before it has read a page is `failed` on the Cloudflare hub, as on the self-hosted one, and not `completed` with no pages.
- If a database table could not be brought up to date, the hub tries again on the next request and not only after a restart.
- When an official API's reply stops halfway, the request fails and does not return half a reply.
- **`/v2/scrape` can use your connected MCP servers, like `/v1/scrape`.** On the Cloudflare hub it took the options for them and
  ignored them. Pages of a `/v2/batch/scrape` now count against the limit of scrapes at once, as in `/v1/batch/scrape`.
- **A fetch with a bad `collectionId` is refused.** The Cloudflare hub used to ignore the name, so the pages were fetched but
  never saved to a collection.
- **Sign-in, OAuth and `/admin` follow one set of rules on both hubs.** Where the hubs differed, the stricter answer won.
  **Check these before you update:**
  - A `SESSION_SECRET` shorter than 24 characters is an error. The hub used to sign with another secret without saying so.
  - `SIGNUP_MODE=closed` lets in only the owner, also when `GITHUB_ALLOWED_USERS` names others.
  - Members can use the hub only while `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` are set.
- **Safer OAuth.** Consent needs an explicit approval, a parameter sent twice is a 400, and a guessed old refresh token no
  longer ends a grant. An outage at GitHub refuses the request but keeps the sign-in. The Go hub now accepts access tokens
  only for its own address, sends `iss`, and limits how many grants one user can hold.
- **The Go hub accepts the browser MCP clients that the Cloudflare hub accepts,** such as `claude.ai`. It answered them with 403.
- **The owner token works from a locked address.** On the Go hub, failed guesses by others could lock out the owner.
- A malformed request to `/admin` is refused. It was read as empty, which could clear every cooldown or site affinity.
- **MCP works the same on both hubs.** The self-hosted hub now speaks MCP 2025-11-25 and the 2026 stateless version, serves
  MCP at `/` too, checks a token's scopes for each tool, and gives the Cloudflare hub's replies and error codes.
- **The Firecrawl and Tavily routes work the same on both hubs.** The self-hosted hub pages crawl status, runs agents in the
  background and streams them. On both, Firecrawl search results are grouped under `data.web` or `data.news`, and Tavily
  replies have `raw_content` and `response_time`.
- **Agent runs can go to the background on the self-hosted hub.** `async` answers at once, with at most four runs per user, and
  webhooks are sent. A run that failed is a 502.
- **A hub with an unusable signing key no longer says that it signs its key directory.** `/.well-known/edgefetch-bot.json` on
  the Cloudflare hub claimed so for any value of `BOT_SIGNING_PRIVATE_KEY`.
- **The self-hosted hub's activity log shows what happened.** Fetches and nodes that connect or leave now appear in it, and a
  busy hour of fetches no longer pushes out older warnings.
- **A trace lists only what the node did.** The hub used to add a robots.txt step of its own when a node sent none.
- **The tracker list is only downloaded from its own site.** A redirect to another site, or an answer that is not plain text,
  is refused on both hubs.
- **The self-hosted hub judges what its nodes answer like the Cloudflare hub.** A 403 is final and is no longer taken to
  another node or hub. After a 429 the hub waits as long as the site asks before another node tries, if the request has that
  much time, and keeps the first node away from the site for five more minutes. When only some pages of a batch failed, only
  those are read again. When every node has to leave a site alone, the answer is a 429 that says for how long, not a 503.
- **The self-hosted hub has the same dashboard as the Cloudflare hub.** It shows your nodes, MCP clients' setup, connectors and
  the robots.txt bypass list, and leaves out the cards for what that hub does not have. Times that lie ahead are shown in hours
  up to two days: a key that ends in 24 hours no longer says "24d".
- **A node can no longer name a private address in the result of a browser action.** The Cloudflare hub checked the final
  address of a page but not the addresses of each action.
- **Every `/v1` route of the Cloudflare hub shares one entry path and refusal helper.** Route refusals return
  `{ "ok": false, "error": "..." }` (with `"message"` when present), keeping existing status codes. `/v1/company` and
  `/v1/salaries` both answer empty or non-JSON bodies with `bad_json`.
- Trace spans and error reports: one redaction, in Go, for both hubs. The Cloudflare hub now also removes one-time tokens from URL paths (`/reset/<token>`); the Go hub now also removes `client_secret=`, `password=` and attributes named after secrets, drops unusable entries of `OTEL_EXPORTER_OTLP_HEADERS` instead of failing every export, and refuses a collector address with a password in it.
- `scrape` on the Go hub answers the formats `changes` and `changeTracking`. It used to ignore them.
- Private searches never enter the shared cache of search results on the Go hub.
- Login walls and missing pages are not added to collections on the Go hub.
- The limit for all bodies in one fetch reply of the Cloudflare hub counts bytes. It counted characters, so pages in other
  scripts could make a reply larger than promised.
- **A node that refuses an unencrypted hub address names the setting that allows it.** The message said that a local
  address is allowed while it refused one.
- **A list of links is not opened in a browser when its scripts cannot add any text.** Crawls of such sites, for example
  sqlite.org, waited for Chrome on every page.
- **An `agent` run that read nothing fails and says why.** Without a language model, it used to report success and repeat
  your question as the answer.
- **Crawls read the address that a site links to.** The slash at the end of an address was removed, so most pages of such a
  site cost a redirect, and servers that know only the address with the slash answered 404.
- **Text that `fetch_url` and `fetch_batch` leave out can be read on the self-hosted hub.** Their answers promised an
  `artifactId` for `read_artifact`, but had none, or one that could not be opened.
- **Rich text in dataset and changelog pages keeps all of its text.** A `<` in it used to swallow the words up to the next
  tag, nested lists lost their levels, and scripts could leave their code behind.
- **`edgefetch <url>` says when a page has no text without JavaScript.** It printed nothing and reported success. It now
  suggests `--render`.
- **Price files keep what follows their price list.** A hospital or insurer file that listed fewer than 25 prices or plans
  before its name lost the name.
- **A job that is open in two cities shows both.** `jobs` listed a title once per company and named only the first city.
- **The plain text of a page holds its code.** `text` showed internal marks such as `@@EFCODE_0@@` in the place of
  highlighted code, code in notes and the checkboxes of task lists.
- **A page cannot make its Markdown many times larger than itself.** Hidden marks could repeat one long code block
  thousands of times.
- **Pages with broken UTF-8 no longer crash two readers**, the one for Magento shop settings and the one for JSR.
- **Variants that state only a lowest price have that price.**
- **`read_artifact` and `search_artifact` say when they cannot show a whole document.** Stored Markdown over 4 MB was cut
  without a word. The answer now has `sourceTruncated: true`; the raw artifact is complete.
- **A catalog whose products cannot be read is an error, not an empty shop.** When storage failed, or when the hub had
  dropped the products to save memory, `catalog` answered with zero products. It now answers 503, or 404 when the run is
  gone.
- **Runs of very large shops are saved and compared.** Their hashes were too large for one database value and for one
  call to the Go module, so the run was lost or failed at its end.
- **Opt-in error reports say less, and the same for nodes and both hubs.** A node's report could hold the name of one of
  your MCP servers; now only EdgeFetch's own adapter names are sent. Nodes also obey every value of `DO_NOT_TRACK`
  except an explicit no, and no longer report missing pages. A collector on a private network address is refused.
- **`POST /fetch/batch` with `urls` works.** The hub left out a field that every node requires, so nodes refused the batch.
- **Nodes and the self-hosted hub read pages in old encodings**, such as Latin-1, Windows-1251, Shift_JIS, GBK, Big5 and
  EUC-KR. Their accents and characters used to come out broken. `fetch_url` still returns the original bytes.
- **A cancelled `agent` run stays cancelled on the self-hosted hub.** The run could finish later and overwrite that, and
  without a data directory it could not be cancelled at all.
- **Connected MCP servers.** Servers of vendors with long tool lists, such as Google Maps, can list their tools again: the
  higher size limit for them was not applied everywhere. When listing the tools failed right after a token was renewed, the
  old token was saved again. A server that someone shares with you no longer gets the recent answers of your own server with
  the same name, or the other way round. An expired sign-in that cannot be renewed is reported as `oauth_refresh_failed`
  when you list tools too.
- **Titles of links survive broken markup**, such as a missing end tag.
- **A `robots.txt` that does not arrive no longer blocks the page.** A timeout or a failed connection used to count as
  "everything disallowed" for a minute. Now the page is read, and only rules that did arrive count. A server that answers
  429 or 5xx for the file still stops the request.
- **The list of sites where `robots.txt` may be ignored takes wildcards.** The admin page refused `*.example.com`, which
  the environment setting accepted. It means the same as `example.com`: the site and all its subdomains.
- **A bot check sent with status 200 is reported as blocked**, not as the page's text.
- **A page larger than the 2 MiB that are read of it says so**, with a warning and `sourceTruncated`. `rawBase64` returns the
  whole file, up to about 9.7 MiB through the Cloudflare hub. `extract`, crawls, batches, the command line and the local
  MCP server say it too.
- **A page in the browser has the status the browser saw.** When Chrome's report was missed, the answer said 200, also for
  an error page. Now the status comes from the page itself, and a page without one is an error.
- **Switching off developer telemetry works on a hub with several shards.** The setting was read from a shard that did not
  hold it.
- **Safer addresses.** Private addresses that a page's script or redirect reports are dropped from answers. `extract` and an
  `interact` step refuse them. A site's API, and the Markdown copy of a page, may not redirect to another host;
  that is checked before the second request.
- **Requests with `ephemeral` leave no record** in the request history.
- **`Retry-After` of a site is passed on** in scrape answers, and a refusal is not followed by a second request.
- **Kept answers follow each site's terms**, such as a day for Yelp, and cost no request to an API with a key. An API that
  works only with a key is not asked without one.
- **A site adapter that cannot reach its source says so.** The answer used to be the bare page without a word. When the page
  has no text either, the answer is a 503 (`adapter_unavailable`) that can be retried, not an empty success.
- **Scrape options on the self-hosted hub.** It accepted `redactPii`, `includeTags`, `excludeTags`, `checkPromptInjection`,
  `headers`, `jsonFilter`, `waitSelector`, `blockTrackers`, `location`, `timeout`, `maxPages`, `discoverLlmsTxt`,
  `preferOriginMarkdown`, `noCache`, `ephemeral` and the `attributes` and `branding` formats without a word and ignored
  them. They now work as on the Cloudflare hub, and `extract` follows its page options too. **If you relied on `redactPii`
  there, stored pages may still contain personal data.**
- **`interact` options on the self-hosted hub.** `formats`, `maxChars`, `offset`, `waitForMs`, `waitSelector`,
  `blockTrackers`, `visibility` and the `transcript` format were ignored in the same way.
- **Long pages on the self-hosted hub end at a paragraph, line or word**, and a code block that is cut is closed.
- **The scrape cache of the self-hosted hub returns the page you asked for.** After a scrape with `maxChars` or `query`, a
  later request with `maxAge` got the shortened page, and one with other options got the first one's content.
- **`jobs` on the self-hosted hub reads large job boards.** Boards over 8 MiB, which many well-known employers have, were
  reported as unreadable. `domains` now also looks at a company's careers pages instead of only its homepage.
- **Pages start with their own content.** The logo link, breadcrumb and version menu that many sites print above the
  heading are dropped, Hacker News lists no longer include the menu bar, and a blog post keeps its own title where the
  site's name is also a top-level heading. The command line and the self-hosted hub keep the title of pages that a site
  serves as Markdown, as the Cloudflare hub already did.
- **`edgefetch crawl` reads more than ten pages of a level.** It dropped the others without a word, so `--limit=50` rarely
  reached 50. `crawl` and `map` now exit with 1 when they could read nothing, `init` names the clients it knows when
  `--agent` is wrong, and `serve` and `desktop` use `EDGEFETCH_USER_AGENT`.
- **`DO_NOT_TRACK=1` also stops the release check on the admin page**, on both hubs.
- **The Render blueprint works under any service name.** It had a fixed public address, which broke sign-in.
- **PDFs are readable without poppler.** A built-in reader now decodes the fonts, character maps and glyph positions of a
  PDF. Before, most papers came back as a few words run together or as an error. `pdftotext` is still used where it is
  installed.
- **A long PDF says when it was cut.** Reading stops after 60 pages by default, and the text used to end there without a
  word. It now ends with a note, and `edgefetch scrape --max-pages` reads up to 500 pages. Joined letters such as "ﬁ" are
  written out, so that searches find the words.
- **`fetch_url` and `fetch_batch` show the market currency and language again.** Nodes have reported the currency a
  Shopify store priced a response in (`x-edgefetch-cart-currency`) and `content-language` since 2.9.2, but the hub
  dropped both from the headers it returned. A test now keeps the hub's header list equal to the nodes'.

## [2.9.3] - 2026-12-17

### Added
- **Ask a question about one stored artifact.** `agent` takes `artifactId` and answers the prompt from that artifact
  alone, searching and reading it in place, so a large file never has to be loaded into the caller's context. Each
  quote in the answer is checked against the artifact and returned with its offsets. Searches share a fixed scan
  budget so a question about a very large artifact stays inside Worker CPU limits; once it is spent the answer is
  marked partial.

### Fixed
- **Shopify product pages are priced in the currency they were served in.** Product twins built from
  `/products/<handle>.js` and `.json` take the currency from the same response, as catalog pages do since 2.9.2.
  A WooCommerce catalog run whose pages change currency now stops with `currency_changed` too.
- **eCFR section pages return the regulation text, not only the heading.** The text comes from GovInfo's annual
  edition (paragraphs, tables and the hierarchy, with the edition date), which its `robots.txt` allows; eCFR's own
  full-text APIs are disallowed there.
- Tektro brake product pages are titled by the product name instead of the site name.

### Changed
- **Release tooling.** `scripts/release-preflight.sh` (`make release-preflight`) runs the release-only checks and the
  CI gates on the commit to be tagged. `release-version.mjs bump` no longer rewrites dependency pins that happen to
  equal the release version, and moves written `[Unreleased]` entries into the new section; both are tested in CI.
- **Bosch eBike help pages are read by a pure-data spec (DSL batch 55).** The spec gets one new option,
  `source.html.reactSuspense`: a page that React 18 streams has its late parts put back where they belong before it
  is read. The Go that did this for the old formatter now serves the option, and the formatter is gone. 1,108 of
  1,125 routes (98.5%) are pure data. One change in output: a streamed part whose place is missing from the page is
  no longer added below the article; a browser does not show it either.

## [2.9.2] - 2026-12-17

### Added
- **Rendered page loads are signed with Web Bot Auth.** When a node has a signing key, Chrome's top-level document
  requests (navigations, redirect hops and iframes) carry the same `Signature`, `Signature-Input` and
  `Signature-Agent` headers as plain fetches. Subresources such as CSS, scripts and images stay unsigned.
- **Cookie consent banners are closed with their reject control.** After a rendered page loads, a known consent
  banner (OneTrust, Didomi, Cookiebot, Usercentrics and similar) is dismissed with its "reject" or "necessary only"
  button, so the banner text no longer ends up in the Markdown. It never clicks "accept". Turn it off with
  `EDGEFETCH_CONSENT_BANNERS=off`.
- **`catalog` takes a `country` option** (ISO 3166-1 alpha-2, for example `"US"` or `"CA"`). For Shopify stores it
  pins the market with `?country=XX` on every page, so prices come back in that market's currency whatever country
  the node's traffic leaves from. A malformed code returns 400 `invalid_country`. WooCommerce ignores it.

### Fixed
- **Shopify catalog prices are stored with the currency they were served in.** Nodes now report the currency of
  each `products.json` response (taken from Shopify's `cart_currency` cookie; the cookie itself is never forwarded),
  and the run summary records it. A crawl whose pages switch currency stops with `currency_changed` instead of
  mixing prices. Older nodes keep the previous lookup. `content-language` is now among the forwarded response
  headers.
- **Web Bot Auth signatures match Cloudflare's format.** `Signature-Agent` is the key directory's origin, every
  signature carries a nonce, and the directory response is signed over `@authority`. See `docs/REGISTRATION.md`
  for registering the signing key with Cloudflare.
- NASA archive pages list the posts instead of the site header.
- BLS release pages read the release and skip the .gov site banner.

### Removed
- **Removed the opt-in anti-bot evasion feature.** The `EDGEFETCH_EVASION` settings, stealth scripts, identity and
  TLS-fingerprint rotation, egress proxy rotation, CAPTCHA solving, the add-on's `evasion` options and the Control
  Center toggle are gone. Bypassing anti-bot challenges, spoofing fingerprints, rotating proxies, or solving CAPTCHAs is permanently against project policy (and in testing it also made fetches fail more often). EdgeFetch again stops at the first
  CAPTCHA or bot challenge (`outcome: "challenge"`) and depends only on `github.com/coder/websocket`.

## [2.9.1] - 2026-12-17 [RETRACTED]

### Added
- **Ask a question about a stored artifact.** Pass `artifactId` (including `set:` IDs) to the `agent` tool or `POST /v1/agent`, and a model in the hub searches and reads that one artifact and returns a short answer with `citations` (`quote`, `offset`, `line`). The caller never takes in the file. The hub checks every quote against the artifact, corrects wrong positions, and drops and counts quotes that are not there. The run has no web, MCP or other artifact access, follows `read_artifact`'s access rules, and has limits on steps, artifact text and output tokens. Runs without `artifactId` are unchanged. See "Ask About an Artifact" in `docs/USAGE.md`.
- **Enable anti-bot evasion from the Home Assistant add-on and the Hub Control Center.** The add-on gains
  `evasion`, `evasion_proxies`, and `evasion_max_attempts` options (mapping to `EDGEFETCH_EVASION=1` and its
  companions), and the `/admin` Control Center gains an owner-only **Anti-Bot Evasion** toggle that applies
  to the hub's in-process rendering and persists across restarts. Still strictly opt-in and off by default;
  never weakens `robots.txt`, `Content-Signal`, HTTP 402, or SSRF target validation.

## [2.9.0] - 2026-12-17 [RETRACTED]

### Added
- Add opt-in browser rendering hardening and identity-aware retry behind `EDGEFETCH_EVASION=1` (off by default).

### Changed
- Dependency and build hardening.
- Bump the hub-dev-deps group in /hub with 3 updates (#535)
- Bump jose from 6.3.0 to 6.3.1 in /hub (#536)

## [2.8.70] - 2026-12-16

### Added
- **Choose the browser a node renders with.** `--browser=<name>` or `EDGEFETCH_BROWSER` picks an installed
  Chromium-based browser: `auto` (default, the existing search order), `chrome`, `chromium`, `edge`, `brave`, `opera`
  or `vivaldi`. A chosen browser that is not installed falls back to `auto` with a `render_browser_missing` warning,
  and `edgefetch doctor` reports it. `EDGEFETCH_CHROME_BIN=<path>` still overrides both. Firefox is not supported: the
  renderer uses the Chrome DevTools Protocol, which Firefox no longer provides.

### Fixed
- **Searchspring product links no longer point at the API host.** Searchspring returns store paths such as
  `/rockler-pro-lift-router-lift`, which were resolved against `api.searchspring.net`, so every product link was
  broken. Paths now resolve against the store in Searchspring's `domain` request parameter; without it only absolute
  URLs are kept.
- **Manatal boards are named after the board, not the first job's team.** The title used the first job's
  `organization_name`, which on boards that tag jobs by team is a department ("Marketing — Open Roles"). It is used
  only when every job shares it; otherwise the board's slug names it. Boards read from the `api.manatal.com` URL now
  also get each job's link.
- **HTML in model READMEs renders as Markdown instead of escaped text.** Hugging Face model cards showed badge rows
  and tables as `&lt;a ...` / `&lt;table>`. Known HTML tags in a card's Markdown body (outside code) are now converted
  to Markdown after scripts, styles and hidden blocks are removed; other `<...>` text stays escaped. Plain fields
  (such as a Replicate model description) strip markup that arrives entity-encoded instead of showing it.
- **Avature job pages list each field once.** The labelled fields (Location, Business Area, and so on) and the job
  title were printed again as plain paragraphs under the field list. The body now leaves out labelled field pairs
  and a first line that repeats the title; the description, including its links, stays.
- **Paylocity board pages no longer request the job feed first.** A board page `/Recruiting/Jobs/All/<guid>` was
  rewritten to the JSON feed under the same id, but the feed is keyed differently (HTTP 500 for the board's id), so
  every board scrape made a failed request and warned "could not read its source (twin_error)". The page already
  embeds every job, and is now read directly. Direct feed URLs still use the feed.
- **Fed H.15 data packages link to their downloads.** The Data Download Program page lists its preformatted packages
  as radio buttons, so the scrape showed only their names. A "Data Packages" list now links each package to its
  `Output.aspx` CSV (one record per package with `title` and `url`), and the "download all as ZIP" link joins the
  download links.
- **NBER working papers show their abstract, not the site's description.** NBER's `description` meta holds the
  site's boilerplate ("Founded in 1920, the NBER is ..."), and it was read before the page's own abstract block. The
  scholarly abstract metas and the abstract block now come first; the generic description metas only after them.
- **NCUA pages keep each heading with its text and link.** On pages such as Call Report Data, the paragraphs came
  first and the section headings later in a separate list, without their links. The article body is now read in
  order, so each heading sits over its description, and a Links list gives each section's dataset or tool URL.
- **RFC pages no longer show an empty "Table of Contents" heading.** The contents list was left out, but its heading
  was kept with nothing under it. The whole contents block is now skipped; the section headings remain.
- **Treasury Fiscal Data tables show the figures.** Tables take six columns from the dataset's labels in key order,
  so the record date's parts (calendar day, month, quarter, fiscal year) and the source line number filled them, and
  Debt to the Penny lost its Total Public Debt Outstanding column. Those metadata columns are now left out.
- **USGS Water collection records link to their collection.** Each record from the OGC collections list carried the
  API's root URL, the first link the service lists. It now carries the collection's own `self` link.
- **A bad TLS certificate is no longer reported as "retry shortly".** When a site's certificate does not verify, the
  `robots_unreachable` suggestion now says the fault is on the site and that retrying will not help.
- **The self-hosted Go hub sends a twin's full request.** It passed only the twin URL, kind and Accept to the node, so
  twins that need a method, POST body, content type, headers, UA profile or minimum interval did not work there. IMDb
  dataset files got no `Range` header, and a `206` reply was rejected. The Go hub now sends the same request fields as
  the Worker hub, accepts `206` when the twin asked for a byte range, and gunzips a gzip twin body to whole rows.

## [2.8.69] - 2026-12-15

### Fixed
- **Federal Register searches list their documents.** A `federalregister.gov/api/v1/documents.json` search came back
  as raw JSON. A new route lists each result's date, type, title, agencies and document number, with the match count
  and the next-page link.
- **College Scorecard school profiles name the school and point to its data.** A `collegescorecard.ed.gov/school/`
  page is a script shell: its figures load from the keyed College Scorecard API, so the page HTML holds only the
  government banner. The new `/school/` route reads the IPEDS unit ID and school name from the URL and links the API
  document (`api.data.gov`, key from the `api-data-gov` Vault provider) that has cost, admission and earnings data.
- **IMDb datasets read on the Cloudflare hub again.** The `imdb-datasets` twin asks for the first 256 KB of a
  `.tsv.gz` file. The Worker's `DecompressionStream` returns nothing for a gzip stream that is cut short, so every
  dataset came back empty and the scrape fell back to the whole multi-MB file. Go now gunzips the prefix
  (`extract.DecodeBoundedGzipText`, WASM op `twin_gunzip_text`) and keeps every whole row decoded before the cut.

## [2.8.68] - 2026-12-15

### Fixed
- **An unknown NEOGOV agency is reported as not found, not as the site's home page.** NEOGOV answers an invalid
  agency key (or a disabled feed) with a short HTTP 200 `<Error>` document. The feed spec read nothing, and the
  careers page, which redirects to the GovernmentJobs home page, came back as a successful scrape. `twin.notFoundText`
  now also matches a 200 error document of at most 1 KiB, which is reported like the 404 it stands for (`not_found`).

## [2.8.67] - 2026-12-15

### Fixed
- **Adapters no longer fail on documents just under their size limit.** A twin document that fits its adapter's
  `maxBytes` can still exceed the 4 MiB WASM input limit once escaped into a request (npm's `zod`: 4.18 MB became
  4.62 MB). The optional README step then threw, the adapter was reported as `twin_exception`, and the scrape fell back
  to the plain page. That step now keeps the document as served, so the adapter's result stands.

## [2.8.66] - 2026-12-15

### Added
- **Node sign-in diagnostics.** With the Worker variable `EDGEFETCH_AGENT_AUTH_LOG=1` (off by default), the Cloudflare
  hub logs why it refused a node: unknown token, token for another site, shared token for a reserved site, no token,
  or a malformed `AGENT_TOKENS` secret. The node's `agent_startup` log line now shows its token's dashboard prefix
  (`efn_` and 6 characters, or only the length for other tokens), so you can compare it with Fleet → Node Tokens. The
  dashboard's new-token box now says the node must use the same site ID.

### Fixed
- **`jobs` no longer claims full coverage it does not have.** A query search whose web search found no company job
  board now reports `coverage: "partial"` (or `"none"`) with the reason, including how many web results came back,
  instead of `"full"` from public feeds alone. A multi-word title with no job-board hits is searched once more without
  quotes. A source that could not be read (Built In, a public feed) is listed in `warnings` and keeps coverage from
  being `full`.
- **Built In is off by default in `jobs`.** Its robots.txt now forbids its job search pages for every crawler, so the
  default-on step failed silently on every call. `includeBuiltIn: true` still tries it and reports
  `builtin_unavailable: robots` when refused.
- **`remote: true` no longer returns postings marked hybrid or onsite** just because one of their locations says
  "Remote". Postings the job board marks remote still pass even when their only location is an office city.
  `includeHybrid: true` opts hybrid postings back in, and each posting says why it passed in `remoteBasis`.
- **Pay listed in another currency is no longer called unknown.** With `minBase`, such postings now carry
  `payCurrencyMismatch: true` instead of `payUnknown: true`. Greenhouse postings whose board listing shows no pay are
  now checked on their own page when `minBase` is set, as `extract` does.
- An Eightfold job page whose posting was taken down now returns "not found". Before, it returned "adapter unavailable,
  retry shortly", so callers retried a page that will not come back.
- A node now reports any request cut short by its own request timer as a timeout. Before, a source that had sent part
  of its answer could come back as "not JSON" or another read error, so the hub could still try a second node.

## [2.8.65] - 2026-12-15

### Added
- **Node tokens from the dashboard.** The Cloudflare hub's Fleet tab has a Node Tokens section: generate a token for a
  site ID, rotate it, or revoke it, without `wrangler secret put AGENT_TOKENS`. The token is shown once and stored only
  as a hash. Rotating or revoking disconnects that node at once. Tokens in the `AGENT_TOKENS` secret keep working, and
  the shared `AGENT_TOKEN` cannot claim a site that has a dashboard token.

## [2.8.64] - 2026-12-15

### Fixed
- The v2.8.63 fix that stops re-sending a timed-out extractor source to a second node now works. A node reported its
  own request timer on an extractor source as "context canceled", so the hub did not see a timeout and still waited on
  the second node (PubMed scrapes still took about 45 s while Europe PMC was slow). Nodes now report it as a timeout,
  and the hub also accepts the old wording from nodes that are not yet updated.

## [2.8.63] - 2026-12-15

### Fixed
- When a site's own extractor cannot read its source and the page itself is empty, `scrape` now answers `adapter_unavailable`
  (HTTP 503, `retryable: true`) instead of `ok: true` with no content. PubMed did this while Europe PMC was slow: the page
  answered HTTP 203 with an empty body. When the page does have content, a warning says the extractor's source failed.
- When an extractor's source API times out at the site, the hub no longer sends the same request to a second node. The
  other node waits on the same slow site, and `scrape` already falls back to the page itself. A slow Europe PMC answer
  used to make one PubMed scrape take 49 s; the second wait (about 14 s) is now gone.

## [2.8.62] - 2026-12-14

### Security

- **A self-hosted hub no longer runs without sign-in when its setup fails.** With a bad vault key or a damaged state file and only `MCP_TOKEN` set, the hub used to accept requests without a token. `edgefetch --mode=hub` now stops with an error.
- **Removing a GitHub user ends their access.** Sessions, access tokens and refresh tokens on a self-hosted hub now follow the current `GITHUB_ALLOWED_USERS`, `SIGNUP_MODE` and `GITHUB_OWNER_ID`. Organisation membership is checked with GitHub again after five minutes, as on the Cloudflare hub.
- **Connector tools must be listed before they are called.** A self-hosted hub now saves the list from `list_tools` and refuses a custom connector's tool that is not in it, so the tool allowlist and write consent always apply. Run `list_tools` once for connectors you added earlier.
- **Signed-in members no longer see the operator's nodes or host statistics** on a self-hosted hub.
- **Caller keys need the `mcp` scope for MCP at `/` too**, not only at `/mcp`.
- **Custom request headers stay off once a redirect leaves the requested origin.** They were sent again when the redirect chain came back, or went to another port or scheme of the same host.
- **Results no longer show the egress proxy's address** in `timing.remoteAddr` or in error messages.
- **`--allow-private` no longer reaches cloud metadata addresses** such as `169.254.169.254`. Home and office networks stay reachable.
- **Signed adapter packs have tighter limits.** A pack can no longer add an adapter that claims every host or uses an API key, or point such an adapter at a new domain or endpoint. Patterns that would be slow to run are refused, and a pack is valid for at most 180 days. Remote packs are off by default.

### Fixed
- A page with a `<` inside a script no longer comes back empty. Server-rendered Angular pages have such a script above
  the content, and everything after it was dropped.
- A result list no longer comes back as only its pager when the site wraps just the pager in `<article>`.
- `ftc-cases` shows the date of the case again. Since v2.8.50 it took the date of the newest press release in the site menu.
- `extract` asks for the HTML page when a site has its own extractor, as `scrape` does. Some stores answer with Markdown
  otherwise, which the extractor cannot read: a BigCommerce product came back as the store's sign-in form.
- `company-newsrooms` no longer lists the Share and Subscribe boxes of a Cision newsroom as press releases.
- `jobs` finds postings on Workable boards again. The live Workable API links a posting without the company name, so the
  company filter dropped every job and the answer was an empty list with full coverage.
- `extract` on a job board keeps the job code, link, place, employment type and date of Workable postings, and the
  location of Greenhouse postings.

## [2.8.61] - 2026-12-14

### Security
- A page with one very long line of link reference markers (`]:`) no longer keeps the extractor busy. The time grew with
  the square of the length: a 1 MB README took almost two minutes.

## [2.8.60] - 2026-12-14

### Fixed
- `bosch-ebike-help` answers `not_found` for an error code that does not exist. It opened and rendered the help page, which
  took about 20 seconds and returned a product menu as the result. An adapter can now name the text its endpoint writes in
  such a 404 answer (`twin.notFoundText`).
- `uscode-house` reads short sections of the US Code again. The site shows a notice on every page that some features are
  "temporarily unavailable", and the extractor took a short page with that notice for an outage page.
- Two site patterns added in v2.8.59 no longer run in full on every page.

## [2.8.59] - 2026-12-14

### Added
- **A node runs several jobs at once**, so a slow page render no longer holds up quick fetches for other sites. The
  default is 3 jobs, or one per 128 MiB of `GOMEMLIMIT` when that is less. Set it with the add-on option `max_jobs`,
  `EDGEFETCH_MAX_JOBS` or `--max-jobs=<n>` (1 to 4; 1 runs jobs one after another, as before).
  - Jobs for the same site still run one after another on a node, with the same pause, `Crawl-delay` and `Retry-After`.
  - One job slot always stays free for fetches that do not render.
  - Both hubs send new work to the node with the most free capacity. `GET /agents` shows each node's `maxJobs`.
  - Update the hub and the nodes in any order: an older node or an older hub keeps one job at a time.

### Fixed
- `api-docs-portals` reads a page only when it holds an API reference (Redoc, Stoplight Elements or Swagger UI). It took
  pages that only have a word such as "stoplight" in their text, and guides on documentation sites, and joined their
  headings and lists into one paragraph. It now also gives the address of the spec when the page has a relative link, and
  lists the operations of a Swagger UI page one per line.
- Extractors that recognise a website platform on any host no longer take an article that only names the platform or links
  to it. An article with a word such as "bullhorn", "blackboard" or "finalsite" lost its normal text to
  `bullhorn-career-portal`, `blackboard-wcm` or `finalsite`; 31 extractors, among them `hubspot-cms`, `municipal-cms-pack`
  and `newsletter-archives`, now look for the platform in the page's markup. `cms-price-transparency` asks for a link to a
  price file. A Javadoc page with a name such as `VfsResource` is no longer read as a Finalsite school page.
  `gorgias-reamaze` no longer takes an article that writes an address such as `assets.gorgias.help`.
- A page, job feed, calendar or model reply with letters such as "İ", or with bytes that are not valid UTF-8, could stop
  the program. The reader lowered the text, which changes its length, and then used positions from the copy.
- An unexpected crash while a node reads one response now fails only that request with `internal_error` and writes
  `crawl_request_panic` to the log. It used to end the node and all its other jobs.
- When a newer copy of a job replaced one that was still running, the end of the old one could remove the cancel
  function of the new one.
- `bicycle-brake-docs` and `bicycle-tire-specs` no longer claim home pages and product lists. They reported the sizes of
  many products as the specs of one product.
- Product lists from `big-cartel`, `ecwid`, `lightspeed-ecom`, `medusa`, `oracle-commerce`, `saleor`,
  `sap-commerce-occ`, `spree-solidus` and `vtex` show their links and product codes as links and code. They were printed
  as `\[Name\] \(https://...)`. Text written by the page is still escaped, and a code such as `AB_12` has no backslash.
- A long link in a table cell keeps its whole address; only its label is shortened. The address was cut, so the link did
  not work (`cpsc-ebike-incidents`, `fpds-sam-contract-awards`, job feeds and others).
- Job pages that store a list as text show `FULL_TIME` instead of `["FULL_TIME"]`.
- `medusa` no longer shows one product's code and price for a category page.
- A Square Online product page is read by `square-online`, not as a restaurant menu. Stock is left out when the page does
  not state it.
- `neogov`, `edu-job-boards`, `enterprise-ats-full` and `healthcare-careers` no longer read a site's home page as a job.
- `ecfr` no longer repeats a title's name ("Title 16—Commercial Practices — Commercial Practices").
- `oracle-commerce` names a search after the search term and reads prices written as text.
- RFC pages no longer show two colons after a label, and a page title is no longer taken from an icon.
- Product lists that a page fades in while scrolling are read. A bike list returned only its introduction.
- A menu that slides in on phones is no longer part of the page text.
- `bosch-ebike-help` pages show the heading once, without the "Back" and share buttons. Menu entries are no longer
  records.
- Records show `&` as `&`, not `&amp;`, in all extractors and in `catalog`. Vendor and type filters with `&` match.
- `courseleaf` reads the University of Texas catalog: full course numbers ("ACC 372T.13"), hours, descriptions and
  requirements for every course, and the department as the title.
- Status pages: Instatus pages list their components, a status.io feed is named after its host instead of an ID, and
  GitHub's "Visit www.githubstatus.com" line is not a component.
- `civicplus` reads the new CivicAlerts layout as a list with date, category, summary and link.
- `readthedocs-sphinx` keeps headings, lists, links and code blocks. The text was one long line.
- `klaviyo-attentive-forms` reads only home pages. It had claimed shop categories and help pages.
- The bicycle part extractors list only links to documents as manuals, not menu entries such as "Brakes".
- A `/sitemap.xml` address is requested once. `sap-rmk-jibe` asked for it a second time on every host.
- An author, date or phone number already shown by the extractor is not repeated above it.
- Smaller corrections: `freshdesk-portal` folders show when each article was updated, `agenda-portal-pack` names agenda
  links and their date, `enterprise-ats-full` no longer uses "Single Position" as a job title, `peer-resale-fashion` shows
  "Used" instead of "UsedCondition", and Google Sheets tables leave out the blank columns after the data.
- Smaller corrections: `arcgis-hub` dates, `ftc-cases` matter numbers, `fpds-sam-contract-awards` and
  `readthedocs-sphinx` titles, `runsignup` yes/no fields, and `musicbrainz-coverart` image links.

### Changed
- Stored Markdown is rebuilt on the next read (pipeline version 49), so cached pages get these fixes.
- **Changelog, Reddit, sports, Puppet Forge, Prop 65, job board, FAQ, lyrics, Patreon and MusicBrainz pages are read by
  pure-data specs (DSL batch 54).** 1,106 of 1,124 routes (98.4%) are pure data. This was the last batch. The output
  changes where the old one was wrong or incomplete:
  - `changelog-roadmap-pack`: boards and roadmaps of Canny are read, and all cards of a Productboard portal, with the
    name of their tab; only 25 were. Entries keep their whole text with links, lists and code, and a day no longer gets a
    time.
  - `reddit-thread`: a comment holds only its own text, not the replies below it, and keeps paragraphs, quotes, lists and
    code. Up to 200 comments are read instead of 25.
  - `ncaa-espn`: a scoreboard lists every game as a table; the limit was 25. A game that has not started has no score.
    Articles no longer end with share buttons and related stories.
  - `ansible-puppet-forge` shows the readme of a module, its home page, its source and whether it is deprecated.
  - `prop65-warnings` keeps the headings, lists and links of a page, and lists every row of a table of chemicals.
  - `job-boards-jsonld-pack`: a job keeps its whole description with headings and lists, and all its places. A list of
    jobs no longer takes the date and company of its first job, and a salary has no empty parts.
  - `schema-faq-howto`: answers and steps keep links, lists and line breaks, and up to 200 are read.
  - `genius-lyrics` no longer starts the text with the header of the page. The length limits are unchanged.
  - `patreon-public` lists the latest posts of a creator. The old list showed the benefits of the tiers as posts. Tiers
    have their price with the currency that the page gives, and the page of one post is read.
  - `musicbrainz-coverart` keeps the links, the headings and all columns of a page.
- JSON-LD with an unescaped quote or line break inside a text is read by all extractors.
- `townnews-blox` finds an article that is not the first item of the page's JSON-LD.
- **Forum, gist, parcel tracking, court and directory extractors are pure-data specs (DSL batch 53).** 1,096 of 1,124
  routes (97.5%) are pure data. The output changes where the old one was wrong or incomplete:
  - `xenforo-thread`, `vanilla-forums`, `classic-forum-pack` and `modern-community-pack`: quotes stand where the page has
    them, with the page's own "X said:" line, quoted code keeps its lines, and links in posts are kept. All posts of a page are read, up to 50 or
    more; the limit was 25. Replies on later pages have their number in the thread, and the first post there is no longer
    called the original post. Times without a time zone no longer get one.
  - `github-gist` keeps the indentation and empty lines of the code, and names the language.
  - `aftership-tracking-page` and `branded-tracking-pack` read ParcelPanel pages and no longer read pages of other
    services as tracking pages.
  - `gorgias-reamaze` uses the article links of the page. Links built from a name alone did not work.
  - `pacer-case-locator` and `state-court-portals` keep the links and the answers of a page, and show the heading once.
  - `imdb-datasets` lists the dataset files that a page describes. `bandcamp` shows all tags of an album.
  - `townnews-blox` shows author and date and leaves out teasers and donation requests.
  - `chambermaster-growthzone` shows the whole address, opening hours and all of the "About" text of a member.
- **Storefront, recipe, software and help center extractors are pure-data specs (DSL batch 52).** 1,081 of 1,124 routes
  (96.2%) are pure data. The output changes where the old one was wrong or incomplete:
  - `headless-commerce`, `legacy-cart` and `sfcc-demandware`: show availability, category, MPN, color, rating and
    variants. A price written only with `$` no longer gets a currency, and the product title is no longer used as the
    SKU. OpenCart and Volusion pages without structured data are read from the buy box.
  - `sfcc-demandware`: the price and stock come from the first offer that can be bought, and descriptions keep lists.
  - `costco-sams-club` and `target`: no currency is assumed at Costco, a stock state is shown only when the page gives a
    known one, and Target shows the brand.
  - `schema-recipe`: the parts of a recipe are headings with their own steps, and steps written as plain text inside a
    part are read. Times that are not valid durations and empty rating counts are left out.
  - `schema-software-app`: a rating scale is shown only when the page states it, ratings are no longer called reviews,
    a price written as a number is read, and links in the text are kept.
  - `intercom-help`: collections list the articles of their subcollections, and articles that exist only as page data
    keep their lists, code and quotes.
  - `freshdesk-portal`: folder pages name the portal and the path, portals on their own domain are read, and the update
    shows the day only, because the page gives no time zone.
  - `helpscout-docs`, `hubspot-cms` and `kb-platform-pack`: no second title or date line. HubSpot posts show the day they
    were published, not the last change; a site that only links a HubSpot file is no longer read as HubSpot. Helpjuice
    and KnowledgeOwl pages show their path and date.
  - Help center pages that only say that an article was not found are no longer returned as an article.

## [2.8.58] - 2026-12-13

### Fixed
- Links with names like `&section=` or `&region=` in their query stay whole on pages read by the built-in extractors;
  they were read as `§ion=` and `®ion=`.

### Changed
- Stored Markdown is rebuilt on the next read (pipeline version 48), so cached pages get these changes.
- **Cycling, status page, news and public catalog extractors are pure-data specs (DSL batch 51).** 1,066 of 1,124 routes
  (94.8%) are pure data. The output changes where the old one was wrong or incomplete:
  - `courseleaf`: catalogs that write a course title without periods ("CSCI 1300 (4) Title") are read. Up to 300 courses
    are listed instead of 100, "1.5 Credits" stays whole, and prerequisite lines no longer replace the description.
  - `status-page-pack`: the current Better Stack layout is read with its components and uptime. The title is the name of
    the page, not its state or "Past Incidents", and GitLab (status.io), Raycast and Cachet pages list each component.
  - `civicplus`: lists up to 200 meetings instead of 50, with packet links and the name of each board.
  - `sram-docs`: long manuals are complete (the old text stopped at 28 KB), and tool lists are shown.
  - `giant-liv-bikes`: the manual list shows every file, with its folder.
  - `trailforks-mtb-project` and `sram-docs`: the text keeps headings, lists and links.
  - `specialized` and `outdoor-retail-specs`: a price without a currency is no longer labelled USD, and "4.299,00" is
    read as 4299 instead of 4.29. Specifications keep their group and their spelling.
  - `stackexchange-qa`: only the accepted answer is marked as accepted, and up to 30 answers are considered.
  - `arc-xp`: an article read from Schema.org keeps its author and date next to the page text. A page without an article
    is read like any other page.
  - `cpsc-ebike-battery` and `ebike-state-laws`: show longer texts and list items.
  - Text that a page writes with encoded brackets (`&#91;a&#93;(b)`) no longer turns into a link.
  - Pages over 2 MiB lose embedded image data first, so their text is read.

## [2.8.57] - 2026-12-13

### Fixed
- `fediverse-pack` no longer claims ordinary blog posts. Some blog themes use the same class names as Mbin and Kbin, so
  a product review came back labelled "Platform: Mbin / Kbin". Real Mbin and Kbin threads are still read.
- A private `scrape` of a large text or data file keeps the file for its caller and returns a `set:` artifact ID. Only
  public scrapes did before; a private one of a 4 to 16 MiB file came back empty and a larger one failed.
- `apple-app-store` reads the version from the page's version label, not from a version named in the release notes.
- `e-bike-state-laws` no longer labels a national report that mentions "Washington, D.C." as Washington State.
- `neogov` lists an agency's open jobs for its careers page (`/careers/{agency}`), not only for the feed URL. Filtered
  and paged URLs still return the page, because the feed cannot filter.
- `sec-edgar` respects the filing type in a company URL (`type=10-K`) instead of listing the newest filings of every type.
- `usajobs` job pages show the location and the full pay range instead of only the lowest pay.
- Job pages without a salary no longer show company, location, type and date twice.
- `ecfr` names each appendix, figure and table of a part with its own citation and title instead of repeating the part,
  and lists up to 100 results instead of 25, so later sections of a part are no longer missing.

### Changed
- A page no longer loads the full spec of every extractor that applies to all sites. A small check that stays in memory
  turns most of them away first. An ordinary page now loads 17 specs instead of 64 or more; above 64, the cache
  overflowed and every page parsed all of them again.
- The built-in extractor specs are held in memory once instead of twice, which saves about 4 MiB in the Worker.
- Stored Markdown is rebuilt on the next read (pipeline version 47), so cached pages get these fixes.
- **More storefront extractors are pure-data specs (DSL batch 50).** 1,052 of 1,124 routes (93.6%) are pure data.
  The output changes where the old one was wrong or incomplete:
  - `shopify` and `batavus`: prices printed as decimals are read as amounts (12.5 was shown as 0.13); a page that names
    no currency is no longer labelled USD; pages with only the analytics object show the option names, availability,
    description, images and the full title; product images and product type are read from Schema.org too, also as
    Microdata; SKUs no longer carry Markdown escapes; limited availability counts as available; negative prices and
    made-up variant numbers are dropped. The link of a translated page (`/nl-nl/products/...`) keeps its language.
  - `woocommerce`: shows brand, GTIN, category, MPN, rating, variants, the specification table and all images, reads
    sale and range prices, and no longer prints the WordPress post number as SKU or USD for a missing currency.
  - `recharge-bold-subscriptions`: only a page that offers a subscription plan gets the subscription card; a page with
    an empty plan list is read by `shopify`. Plan names with "|" no longer split the table, availability is shown as
    text instead of a Schema.org address, and variants, GTIN, MPN, rating and specifications are shown.
  - `klaviyo-attentive-forms`: a longer class name is no longer cut short and shown as a form ID, and an ID in an inline
    script is found in every spelling.
  - `shopify-hydrogen`: menu entries are no longer listed as products, products keep the page's order instead of a
    random one, the page's own product keeps its price and vendor when a list on the page repeats it, and collections
    next to a product are listed.
  - `squarespace-commerce`: a product page gets the same card as the other shops, with brand, availability, images and
    GTIN, instead of a table of one row. A blog or portfolio grid without a price is no longer listed as products.
  - `wix-stores`: the page state also gives brand and GTIN from Schema.org, every picture and all options, and shows the
    old price of a sale. The stock, price and SKU of the first option are no longer printed as those of the product.
  - `prestashop`: the brand, category, stock, pictures, description, features and regular price in the page's own product
    data fill what Schema.org lacks, and the product reference is used as its ID.
  - `medusa` and `square-online`: show brand, category, MPN, rating, specifications and all images.
  - All of them: descriptions keep bold text and lists, and a page with the title "Loading" is not read as a product.
- **Ten more job boards are pure-data specs (DSL batch 49).** 1,041 of 1,124 routes (92.6%) are pure data.
  The output changes where the old one was wrong:
  - `ukg-paylocity-dover`: a job with a long link keeps it (the table cell was cut inside the link), a title with "|"
    no longer splits its row, and tags and entities in titles, locations and pay are shown as text.
  - `smb-ats-full`, `edu-job-boards`, `healthcare-careers`, `neogov`, `paradox-olivia`, `staffing-ats-pack` and
    `bullhorn-career-portal`: a description keeps the text after a "<" ("GFR <15 ml/min"), links with spaces or
    brackets are encoded instead of dropped, and page-state boards of more than 100 jobs report their real total.
  - A page with real job postings is read also when it carries a Cloudflare Turnstile widget.
  - Page state written as a JavaScript literal is read in time proportional to its size. A crafted script could keep
    the reader busy for minutes; such a literal is now refused.
- **Seventeen more site extractors are pure-data specs (DSL batch 48).** 1,031 of 1,124 routes (91.7%) are pure data.
  The output changes where the old one was wrong or incomplete:
  - Storefront product pages (`vtex`, `sap-commerce-occ`, `oracle-commerce`, `hcl-websphere-commerce`,
    `lightspeed-ecom`, `smartetailing`, `ecwid`, `big-cartel`, `spree-solidus`, `saleor`) show availability, category,
    MPN, color, material, rating, all images and a variant table. SKUs no longer carry Markdown escapes, prices in
    "R$" or "HK$" are no longer labelled USD, and a shop's own number is no longer printed as GTIN.
  - `smartetailing` shows the full description, the specification table and the part numbers.
  - `upcitemdb-barcodelookup` uses the product name as title, shows category, store prices and other names, and no
    longer prints the barcode as the model.
  - `open-icecat` product pages show brand, GTIN, product code and category.
  - `open-product-wikidata-gtin` reads the product entry of opengtindb.org instead of the page layout.
  - `fcc-id` reads every details table of fccid.io, with applicant, device, model and frequencies.
- Generated manifests, schema and inventory are regenerated.

## [2.8.56] - 2026-12-13

### Fixed
- `scrape` of a text or data file between 4 and 16 MiB that nothing can convert to Markdown (for example a large XML
  index) returned empty text, and for some users no artifact ID, while saying the file was stored. The node now keeps
  it like any larger file: the reply has its start and a `set:` artifact ID. Nodes need this version. The warning no
  longer claims a stored copy when there is none.
- A short adapter card followed by the page text keeps the facts that only the page's structured data names, such as a
  Zenodo record's license.
- A site whose `robots.txt` redirects to `http://` on the same host is read: the file is fetched over HTTPS instead. Where
  that is not possible the refusal now says `scheme_downgrade`, not that the address is private. Nodes need this version.
- **A stray quote in a tag no longer hides the rest of the page.** Markup such as `<svg role="img" ">` made the tag
  scanners skip ahead to the next quote. EUR-Lex regulations came back as about 100 words; they are now complete. A
  quote opens a value only after `=`, as in browsers.
- CPSC recall API links (`saferproducts.gov/RestWebServices/Recall`) filtered by title, manufacturer, date, hazard and
  the API's other filters were refused as unfiltered. They now work; only requests with no real filter are refused.
- `bosch-ebike-help`: error-code links of the form `/help-center/errorcodes/error/<code>` return the code's details.
- Traces record a path excluded by `robots.txt` as `robots_disallowed` instead of `error`.
- `acalog`: a catalog's "Javascript is currently not supported" notice is no longer part of the description.
- **A browser proof-of-work check is a final challenge.** Pages that ask the browser to compute a hash before they open
  (MusicBrainz "Verifying your browser", Fastly, Hashcash, Anubis) were reported as `ok` or temporarily unavailable and
  then rendered, and the browser solved the check. They now return outcome `challenge`. They are not rendered, retried
  on another node, or replaced by the SPA or Wayback fallback, also when an older node reports them as `ok`.
- The browser refuses a challenge page before its script can run, also with `renderMode: "always"`, after a click, and
  in a kept session.
- A challenge on a site's own API endpoint is final for the page too; the page itself is no longer fetched afterwards.
- `musicbrainz-coverart`: artist pages list their releases under "Discography" with the real columns, not as a
  tracklist. Release pages keep the tracklist.
- `edx-coursera` no longer cuts financial aid, credits, workload, language and similar course facts mid-word.
- Greenhouse job locations name each place once ("Dublin, IE", not "Dublin, IE, IE").

### Changed
- Stored Markdown is rebuilt on the next read (pipeline version 46), so cached pages get these fixes.
- **Twelve more site extractors are pure-data specs (DSL batch 47).** TMDB, Discogs, Podcast Index, IGDB, Spotify,
  setlist.fm and Last.fm, Threads, Farcaster, Product Hunt, Bugzilla, the VS Code Marketplace and the Chrome Web Store
  no longer need Go code. 1,014 of 1,124 routes (90.2%) are pure data. The output changes where the old one was wrong:
  - `spotify-web-api` shows the artist's name instead of the artist's URL.
  - `tmdb` shows the first air date of TV series.
  - `bugzilla` reads status, product, component and comments on bugzilla.mozilla.org, and no longer prints
    "(show other bugs)" in the component.
  - `vscode-open-vsx` shows item name, version, installs, rating and price, without the page banner in the text.
  - `browser-addons-amo-cws` shows Chrome Web Store user counts and ratings.
  - `setlist-lastfm` lists each song once.
  - `discogs` shows the artist, label, catalog number, format, country, year and genres of a release.
  - `igdb` game pages show release date, developer, publisher, platforms, genres and the long description.
  - `discogs`, `tmdb` and the other catalog sites no longer refuse items whose ID starts with 404.
- Generated manifests, schema and inventory are regenerated.

## [2.8.55] - 2026-12-12

### Added
- **Large text, JSON, XML and CSV downloads are kept instead of failing** (#479). A file over the hub's request limit used to return `too_large`, or only a finished site document. The node now streams it to disk and stores all of it in R2 (or the self-hosted hub's data directory), in blocks of about 1 MiB, up to 256 MiB. `fetch_url` and `scrape` return the start of the file and a `set:` artifact ID that `read_artifact`, `search_artifact` and `GET /v1/artifacts/{id}` accept. Reads and searches open only the blocks they need. Hub and node both need this version; with an older one, results are as before. See "Large Downloads" in `docs/USAGE.md`.

### Fixed
- Site adapters no longer use a logo or banner heading as the page title: `sheldon-brown`, `mitre-cwe-capec`,
  `bugzilla`, `bis-entity-list`, `bts-transtats`, `eia`, `fed-h15-datadownload`, `openstreetmap`, `finalsite` and
  `enterprise-ats-full` (Avature) now use the heading of the page itself (#480).
- `supremecourt-gov` lists every opinion of a term instead of the first table only (67 of 67 instead of 10 of 10).
- `eia` reads all three price tables of the Gasoline and Diesel Fuel Update, each under its own heading and with its
  real column names.
- `us-ebike-oems` shows the model specification tables of Benno pages as label and value pairs instead of empty rows.

### Changed
- Stored Markdown is rebuilt on the next read (pipeline version 45), so cached pages get these fixes (#480).
- Generated manifests, schema and inventory are regenerated.

## [2.8.54] - 2026-12-12

### Added
- **`search_artifact` finds things inside a stored artifact** (#476). Agents could page a large artifact with `read_artifact` but not search it. The new MCP tool, `GET /v1/artifacts/{id}/search` and the SDK methods take literal `text`, an RE2 `pattern` or a `jsonFilter`-style record `filter`, and return only the matching parts with their line and `offset` (which works in `read_artifact`). No LLM is involved, access rules are those of `read_artifact`, and replies stay under 40,000 characters with a `nextCursor`. One call does a bounded amount of work; `totalMatchesComplete: false` means the rest of the artifact is behind the cursor. `/v1/agent` runs can use it too.

### Changed
- Stored Markdown is rebuilt on the next read (pipeline version 44), so cached pages get these fixes (#477).
- Generated manifests, schema and inventory are regenerated.

### Fixed
- `GET /v1/artifacts/{id}` accepts a percent-encoded `md:` ID (`md%3A...`), which is what both SDKs send (#476).
- **Adapters read every link on long pages** (#475). 32 adapters looked at only the first 60 to 200 links and then kept the relevant ones, so a Finalsite calendar listed 1 event of 18. They now read up to 500.
- `ftc-cases` takes the date from the page's own date field, not from a promoted article (#475).
- npm pages for packages with a large registry file, such as `react`, include the README again. Since 2.8.53 a node finished that file itself and skipped the separate README read (#477).
- Page text added below an adapter's summary no longer repeats what the summary already has, and recipe and PyPI pages get none. A PyPI page had grown from 7,600 to 65,000 characters. Adapters opt out with `completeOutput: true` (#477).

## [2.8.53] - 2026-12-12

### Added
- **Large site feeds are read instead of failing** (#470). When a feed is over the hub's request limit, the node streams it to disk, runs the site adapter there and returns only the finished document. Feeds up to 256 MiB are accepted (`EDGEFETCH_MAX_FEED_BYTES` changes that). Nodes need 2.8.53 for this.

### Changed
- Five more Schema.org page adapters are pure-data `dsl: 2` (#471).
- Generated schema, adapter READMEs and inventory are regenerated.

### Fixed
- **Pages keep their text when an adapter returns only a summary** (#472). Adapters that build a short card from structured data used to replace the whole page with it, so `nhs.uk/conditions/asthma/` returned about 30 words. When the card holds less than half of the page's words, the page text now follows it under `## Page Text`.
- Shops that wrap only gallery images in `<article>` no longer lose the rest of the page (#472).
- Stored Markdown is rebuilt on the next read (pipeline version 43), so pages cached earlier get these fixes (#472).
- Adapters no longer refuse a good page because its heading is the site's name, or because its title contains an error code such as `429` inside a longer word or number (#473).
- Packages with more than 500 development branches listed first no longer report a branch as their latest version (#470).

## [2.8.52] - 2026-12-12

### Fixed
- **eCFR pages return the regulation they name** (#467). Every `/current/` URL used to search for the words "title N" and return unrelated rules. It now lists the section, part or title in the URL. Results are headings and dates, because eCFR refuses automated reads of the regulation text.
- `mtb-geometry-brands` keeps the page text beside spec and geometry tables (#466).
- `idx-broker-showcase` fills the brokerage phone number in its record (#466).

### Added
- `scanSegment.requirePrefix` lets an adapter route require a path segment such as `part-1512` at any depth (#467).

## [2.8.51] - 2026-12-12

### Changed
- **Breaking: the hub no longer requests sites itself** (#459). Every page, `robots.txt` and site-map request runs on a connected node. With no node connected, calls fail with `503 no_agents`; when every node is rate-limited, callers get the nodes' `429` and its `Retry-After`. `target: "container"` is still accepted and now means `auto`. Official-API calls that use a key stored on the hub, search providers and external browser services are still sent from the hub.
- **88.7% of adapter routes are now pure-data `dsl: 2`**, 995 of 1,122 (#454): all 33 remaining Wave 3 HTML modes are migrated and their Go is deleted.
- Job boards are read through nodes, and bot challenges are reported as such (#457).
- Generated manifests, schema, adapter READMEs and inventory are regenerated (#460, #464).

### Added
- **Adapter diagnostics startup switch** (#461): `--adapter-diagnostics`, `EDGEFETCH_ADAPTER_DIAGNOSTICS=1` or the add-on's `adapter_diagnostics` option logs when an adapter refuses a page, falls back to generic extraction or returns no records. Off by default. Entries hold the host name, never the path, query or page content.

### Fixed
- **Content that migrated adapters lost since 2.8.49**, found by comparing versions on altered fixtures and more than 300 live pages:
  - output that 2.8.50 lost on several migrated adapters (#458);
  - five adapters flattened articles into one line and let menu and cart text crowd them out (#462);
  - `metaKeys` missed `<meta>` tags after the first 120 KB of a page (#462);
  - `acalog`, `finalsite`, `blackboard-wcm` and `company-newsrooms` claimed unrelated pages (#462);
  - `fox-ridefox` dropped long product details (#462);
  - pages whose first `<h1>` is "Search" or "Menu" were refused as empty shells (#463);
  - `schema-menu`, `canvas-public-courses`, `idx-broker-showcase` and `google-my-maps-kml` lost content or reported a wrong total (#463).
- The NEOGOV feed route works again, and stale example URLs are refreshed (#456).
- `fediverse-pack` reads Misskey notes from page metadata when the API is blocked by robots.txt (#455).
- JSON fetches honor a vendor `+json` Accept header (#453).

## [2.8.50] - 2026-12-11

### Changed
- **86% of adapter routes are now pure-data `dsl: 2`**: 961 of 1,121 (85.73%), up from 566 (50.49%) in 2.8.49, across DSL v2 batches 23–44 (#421–#449). Each migration is byte-identical to the Go formatter or HTML extractor it replaces, proven by frozen-legacy parity tests with mutation fuzzing, and the Go is deleted. `commerceMode` Go entry points are retired to 0, and every Wave 2D HTML mode is migrated. The CI ratchet rises to 85.7%.
- Generated manifests, schema, adapter READMEs and inventory are regenerated (#450).
- Dependency updates: `github.com/coder/websocket` 1.8.16 (#428), Alpine 3.25 (#429, #430), `jose` 6.3.0 (#432), hub dev dependencies (#431), `actions/setup-node` (#433).

### Added
- **New general DSL v2 primitives** used by the migrations, each mirrored in the hub validator and documented in `docs/dsl/PRIMITIVES-RFC.md`:
  - list aggregation `max`/`min` (#421) and version/status sort ranking with `reverse`/`pinFirst` (#425);
  - `urlSlugTitle`, community date formats, `unnest.keepParent` and `preferWhere` (#423);
  - `SectionSpec.limitVar` (#427), `tupleRows`, `parseJsonFields` and raw TSV (#441), delimited headers, `skippedRows`, `listStyle`, `preserveNewlines` and `eachEntries` (#440);
  - `html_document`, `treeText`, inline map records and `ancestorFields` (#442), `recordTypes`, pagination extensions, `editorjs` and `escapeMarkdown` (#443);
  - shared `htmlRoutes`, WAF and title steps, and `selectAll.withinCss`/`excludeCss` (#445), HTML `allTables`/`slidingPairs` (#446);
  - a `claimsOnly` manifest-set check that keeps `validate_manifest_set` far under its 4 MiB budget (#448);
  - header-keyed table records, `minCols`, `rowHrefField`, `jsObjects` `maxOccurrences` and `guard.gateChallengePlatform` (#449).
- `validate_manifest` returns specs as authored (#422).

### Fixed
- npm scoped-package URL encoding now matches between Go and the hub (#424).

## [2.8.49] - 2026-12-06

### Added
- **P35 shared route spec** (#414): a top-level `dslV2` next to `routes[]` is inherited by every route that sets no `extract`, `dslV2` or `uses`. No new keys. The 2,048-byte signed-pack template-literal cap is unchanged but now counts bytes as authored (each distinct spec once, defaults once), so one shared spec no longer counts once per route.
- **P20 `rowNumberVar`** (#417): the 1-based number of the section rows actually kept, counted after `requireItemVar` and the limit, across `groupBy` groups. Readable from columns, templates and records (not from `itemVars`).

### Changed
- **Half of all adapter routes are now pure-data `dsl: 2`**: 566 of 1,121 (50.49%), up from 514 (45.9%) in 2.8.48 (#414, #415, #417). Each migration is byte-identical to the Go formatter it replaces, and the formatter is deleted. The CI ratchet rises to 50.4%. Migrated in this release:
  - research repositories (Zenodo, Dryad, OSF, Figshare), Discogs, NCAA/ESPN, Regulations.gov and the small-site search APIs (Nosto, Findify, Searchanise, Doofinder);
  - Congress.gov, CourtListener v4, Rumble/Odysee, Twitch/Kick, USITC HTS, the Steam store and Last.fm;
  - Bike Index, IGDB and setlist.fm.
- **The Go engine shrinks as adapters migrate**: deleting the replaced formatters removed about 69 KB of WASM code in batch 22 alone; the Worker upload is 8.91 MiB gzip.
- **Faster signed adapter-pack validation** (#416): the manifest validators allocate about 60% less (about 360 MB instead of 880 MB per full-bundle validation natively). Error labels are built only on failure, struct field tables are parsed once per type, and subtrees that cannot hold a condition or path field are skipped. The hub adapter-packs suite drops from 194 s to 113 s locally (140 s in CI, down from up to the 480 s limit). Checks, limits and error text are unchanged.

## [2.8.48] - 2026-12-06

### Added
- **SOCKS5 egress proxy for self-hosted nodes** (#411): `--proxy=<url>` or `EDGEFETCH_PROXY_URL` sends crawl fetches through a SOCKS5 proxy. It works in `--mode=agent`, the standalone server/hub binary, the one-shot CLI, `edgefetch mcp`, `serve` and `desktop`.
  - `socks5://` resolves DNS locally and keeps the full dial-time SSRF check: the proxy is only ever asked to reach a public IP that already passed `RejectNonPublicPeer`.
  - `socks5h://` lets the proxy resolve DNS. IP-literal and local-only hostnames are still refused, but the resolved address is the proxy's responsibility (see `docs/USAGE.md`).
  - Optional `user:pass@` authentication (RFC 1929). Credentials are redacted in logs, errors and config dumps.
  - Headless Chromium tunnels go through the same proxy. `robots.txt`, pacing and `Retry-After` are unchanged.
  - The SOCKS client is in-repo (`internal/socks5`); `go.mod` is unchanged. The Cloudflare Worker hub is not affected.
- **DSL v2 primitives P23–P34** (#394, #398, #400):
  - `autoColumns.from: headerRow` and `objectEntries.valueField` for government and portal tables;
  - page-state readers: `jsonLd`, `jsObjects`, `fallbackUnlessVars`, `eachVars`, `plainField`, `pathTypes`;
  - rich text and coercion: `cssRichText`, `selectAll.keepEmpty`, `regexSplit`, `toInt`.
- **DSL v2 primitive extensions:**
  - P1 `type: objects` (#403);
  - P3 `ConditionSpec.fieldTypes` and P5 section link fan-out (#404);
  - a `formatDate` layout table with `date.min`/`date.max` (#406) and `output: isoPassThrough` (#410);
  - P7 `autoColumns.order: document` and `records.keepEmpty`, and P11 `recordLimit` on `autoColumns` sections (#408).
- `docs/adapters/MIGRATION.md` (retired after the pure-data migration completed): the DSL v2 migration strategy, the byte-identical migration recipe, the extend-first primitive rule, and why pure-data adapters are easier to write and fix (#409).

### Changed
- **More adapters are pure-data `dsl: 2`.** Each migration produces byte-identical output to the Go formatter it replaces; the formatter is then deleted. The pure-data route share rose from 43.2% to 45.9% (514 of 1,121 routes) in batches 9–19 (#394, #397, #398, #400, #403, #404, #406, #407, #408, #410). Migrated in this release:
  - generic government and portal HTML routes;
  - USAJOBS, enterprise ATS full HTML, AUR, ORCID, the Spotify Web API, Open Icecat, Laserfiche WebLink, Opendatasoft records, Typeform, the MCP registry and Smithery;
  - six headless CMS delivery APIs (Contentful, Storyblok, Builder.io, Sanity, Prismic, Strapi).
- **Commerce twins:** the Go node and the Cloudflare Worker now return the same catalog output for Shopify and WooCommerce product routes (#403).
- **Worker:** manifest data is served lazily from the Go WASM engine, cutting the gzipped Worker upload from about 9.4 MiB to about 8.8 MiB. A bundle budget check now runs in CI (#401).
- The release gate runs CPU-budget tests apart from the race suite (#396).

### Fixed
- USAJOBS JSON-LD scalar fields are read with `pathTypes` (#402).

## [2.8.47] - 2026-12-05

### Added
- **DSL v2 primitives P14–P17** (#385): regex `mode: findAll` (P14), case-insensitive key lookup `caseInsensitive` on vars and collections (P15), `emit.headingTemplate` and `pagination.omitTruncated` (P16), and an `op: sanitizeUntrusted` step (P17).
- **DSL v2 primitives P19–P22** (#390): `caseInsensitive` on conditions (P19), section `limitAfterRequire` (P20), `pagination.pageSize` (P21), and a bounded `findArray` collection source that finds the first array of records anywhere in a response (P22).
- **`cssHtmlToMdExclude`:** a DSL v2 var option that drops elements matching up to 16 CSS selectors from the `cssHtmlToMd` container before the Markdown conversion. Adapters can keep a broad container such as `main` and still leave out in-page navigation and share bars (#391).

### Changed
- **DSL v2 migration batches 5–8:** 62 more routes move to pure-data `dsl: 2`. They cover:
  - the remaining batch-2 twins (#381);
  - wave2c money, elections and contracts twins (#384);
  - wave3 local-government portals (#389);
  - jobs ATS JSON routes for NEOGOV, Bullhorn, staffing ATS, Manatal, Paycom, ADP and Eightfold (#390);
  - the routes migrated alongside P14–P17 (#385).

  The pure-data share of combined routes rises to **41.1%** (461 / 1,121). CI enforces the ratchet.
- **`dns_not_found` answers HTTP 422 instead of 502** in both the Cloudflare hub and the self-hosted hub (#391):
  - This applies on `scrape`, `interact`, single-URL `fetch_url` over MCP, and keyed overflow fetches.
  - An unresolvable domain is a problem with the requested URL, not a hub or gateway fault.
  - The body is unchanged (`outcome`/`error: "dns_not_found"`, `retryable: false`), except that its `status` field is now 422.
- **WASM memory:** dslV2 specs are decoded lazily, and the embedded bundle is decoded in place. This cuts the Worker's memory on its first request from 39.5 to 23.5 MiB (#388). The startup budget now warns above 14 MiB and fails above 16 MiB (#387).

### Fixed
- **Large documents:** a 2xx response whose body is over the size cap is now reported as outcome `too_large`, with HTTP 413 and `retryable: false` (#391).
  - One example is a PDF over the 64 MiB streaming limit.
  - Before, these were a generic `error` with HTTP 422.
  - Crawler nodes log it as a warning, not an error.
  - Non-2xx responses over the cap are unchanged.
- **GAO reports:** product pages no longer start with the site-wide "Jump To" menu and the share bar (#391).
- **Universal-engine scoping:** the migrated ArcGIS Hub, Tyler EnerGov and Accela routes only claim their own portals, not any page with Dataset JSON-LD (#389).

### Security
- **CI reliability:** hub tests no longer exhaust runner memory. At most 4 builds run at once, and each test file runs in its own process with hang and low-memory guards (#386).

## [2.8.46] - 2026-12-05

### Added
- **DSL v2 primitives P7–P13:** data-driven table columns `autoColumns` (P7, #372), identifier check-digit validation `checkDigit` (P8, #370), version ordering with `sort.type: version`, `op: prerelease` and `pagination.totalOnly` (P9, #376), shared defaults across variants (P10, #329), line readers `text.mode: lines | keyValue` with CSV/TSV header projection (P11, #377), a bounded XML tree reader `source.xml.mode: tree` (P12, #378), and HTML selection over JSON-embedded fragments `htmlFragments` (P13, #375). These follow P1–P6 from earlier in this cycle: typed record fields (#320), scalar ops `regex`, `math`/`lenOf`, `joinNonEmpty`, `urlEncode` (#337), one `ConditionSpec` everywhere (#328), per-element mapping `each` (#334), path extensions `[-1]`, `[*]`, `*` (#365) and collection sources (#363).
- **`guard: { never: true }`** marks a route as deliberately unreachable, so companion HTML routes can be pure data (#380).
- **FRED and Hugging Face:** FRED series pages drop the waffle-menu chrome and name the recent-observations table columns (#318). Hugging Face READMEs keep a blank line before code fences (#351).
- **Table output:** `tableSeparator: compact` gives section tables a compact separator row (#340).

### Changed
- **DSL v2 migration batches 1–4:** 87 more routes move to pure-data `dsl: 2` (#345, #374, #379, #380), plus the routes migrated alongside each primitive. The pure-data share of combined routes rises to **35.6%** (399 / 1,121). CI enforces the ratchet.
- **Performance:** DSL v2 builds constant `strings.Replacer`s once instead of on every call (#355).

### Fixed
- **`jobs`:** never fails over on a deterministic 4xx and stops repeating Workday site guesses (#368). With `strictPay`, every posting with unknown pay is excluded and the response says how many (#356). An unverified, guessed board with few postings is never reported as full coverage (#354).
- **HTTP 429 classification:** a 429 from a node is reported as `rate_limited` for every request kind, and fetch spans carry `crawler.problem` (#369).
- **Wayback:** API twins are never derived on the Wayback Machine replay host (#367).
- **`scrape`:** a trimmed first record is kept instead of returning `records: []` with `total: 1` (#344).

### Security
- **CI and supply-chain hardening:** gitleaks scans every commit a PR or push adds (#346, #359). A guard fails changes that add maintainer-held private names (#347). Fixtures redact key-like values, including base64 Google keys (#350, #353). `regen-pr.sh` no longer runs a global `git worktree prune` (#362). The vulnerability reporting contact is at the top of `SECURITY.md` (#348).
- **CI reliability:** Go and hub jobs run in parallel and superseded PR runs are cancelled (#360). CI regenerates compiled manifests itself, so pull requests no longer commit them (#357). Timing-sensitive fuzz and wall-clock checks are less flaky (#341, #349, #352, #366).

## [2.8.45] - 2026-12-04

### BREAKING
- **`search_providers_not_configured` is renamed `search_backend_unavailable`** and is now marked retryable. The message no longer names environment variables. `jobs` returns the same code when it needs a search backend and none is reachable, instead of an empty `ok` result. Clients that matched the old code must match the new one (#299, #304).

### Added
- `jobs` reports `coverage: "none" | "partial" | "full"` and `complete`, so a count of 0 no longer looks like "no openings" when the board was not read (#296).
- `jobs` resolves `company:` through the careers page like `domains:` and reports `boardSource` (#298).
- `adapterinv` classifies every Go entry point against DSL v2 (`needs-migration`, `needs-new-primitive`, `needs-code`) (#321). `docs/dsl/PRIMITIVES-RFC.md` describes the remaining DSL v2 primitives (#313).
- `jobs` takes an opt-in `fallbackSearch: true`. When coverage is `none`, it runs one web search and returns the hits as `unverifiedLeads` (title, URL, snippet, `verified: false`); they are never counted as jobs. Without a search backend you get a `search_backend_unavailable` warning, not a failure (#339).
### Changed
- `jobs` with `strictPay` keeps matches that have no pay data and returns them with `payVerified: false`; it no longer drops them (#301).
- `salaries` pairs pay bands with locations by currency. When the currencies don't match, the location is `unknown` instead of a guess; ties prefer the region's currency (#295).
- `company` keeps its Phase 2 budget, reports real `openRoles`, and sends an SEC contact in its User-Agent. **Operators:** set the `SEC_CONTACT` variable (an email address) before deploying; SEC EDGAR asks every automated client to identify itself (#293).
- MCP tool output is capped at 40K characters inline unless the call sets `allowLarge`; larger output is stored as an artifact you can page with `read_artifact` (#300). `scrape` caps its `chunks` array to the same budget (#324).
- JSON stays JSON: raw artifacts, `scrape` with `format: "json"`, and `fetch_batch` artifacts keep the original JSON instead of Markdown (#308).
- The agent planner no longer advertises a fixed adapter count (#312). The OpenAPI document derives its keyless adapter count from `compiled.json` (#309).
- Six Go dispatch modes that no manifest selects are deleted (#335).

### Fixed
- `interact`: screenshot schema fields are documented, action screenshots are returned as refs, and the Go and TypeScript MCP schemas match (#302).
- An unknown MCP tool gets a JSON-RPC error that tells the client to re-initialize, on both hubs (#306).
- `robots_unreachable` after HTTP 429 says the site is rate-limiting, not that it returned a 5xx (#311).
- Homepage extraction keeps the body text and removes duplicate bullets from `SoftwareApplication` schema data (#303).
- Agent `budget_reached` is reported only when the loop wanted more steps; `routedAdapters` is quieter (#297).
- Rerank accepts the `voyage/` and `voyageai/` `rerank-2.5` aliases (#294).
- DSL v2 output keeps BMP emoji variation selectors, matching v1 (#314).
- Adapters: `fdic-bankfind` returns an `https://` website from a bare `WEBADDR` and plain thousands-of-dollars assets (#310); `endoflife-date` shows LTS as Yes/No (#331); `reverb` removes duplicate Make/Model rows and gains a marketplace search route (#307).
- Research adapter fixtures (crossref, openalex, pubmed, pmc) use synthetic author names (#338).
### Tests
- Fixtures for the developer, commerce-social, research, public-records and genai adapters, and coverage of every pure-data route (#315, #316, #325, #326, #330). Fuzz targets for the html, hydration, xml and delimited readers and the emitter (#327). Pack vectors are built on a frozen synthetic baseline, so adapter changes no longer break them (#322, #332). Wall-clock budgets on shared CI runners have more headroom (#305, #317, #323). The committed adapter INVENTORY no longer records line spans and sizes, so unrelated edits stop conflicting on it (#333).

## [2.8.44] - 2026-12-02

### Added
- **Declarative DSL v2 engine (`internal/extract/dsl`) and adapter tooling:** Adds a bounded, 3-stage declarative extraction pipeline (source reader -> variable/collection transforms -> unconditional Stage 3 Markdown, link, metadata and record URI sanitizer) alongside `dsl: 1` (`226`-case `v1`/`v2` equivalence suite, `30.6M`-execution fuzz suite across 6 targets, and template prompt-injection literal guards at compile and load time). Adds `cmd/adapterinv` (`docs/adapters/INVENTORY.{json,md}`), `edgefetch adapter-where`, `npm run adapter:dev` live WASM fixture watcher, and client-side Go WASM playground support (#244, #245, #248, #252, #254, #265, #272, #273, #274).
- **Home Assistant OS add-on `hub` mode and Supervisor discovery:** `addon/` now runs directly from `/edgefetch` (`mode: worker | hub`, default `worker`) with fail-closed `caller_key` enforcement (`>= 24` chars), Supervisor internal-network binding (`172.30.32.0/23`), `POST http://supervisor/discovery` auto-discovery, and dial-time SSRF refusal across `supervisor`, `homeassistant:8123`, `172.30.32.0/23`, RFC1918, loopback, link-local, IPv6 ULA, and `*.local` / `*.home.arpa` (#242, #243, #285).
- **`/v1/agent` `read_artifact` paging, retained browser sessions, annotated `observe` screenshots, and cross-origin OOPIF piercing:** Truncated agent tool outputs record an `artifactId` readable in slices via `read_artifact` without spending `maxPages` (#237); `interact_browser` retains one browser session across agent steps so `observe` element `ref` numbers carry into follow-up `click`/`fill`/`type`/`select` calls (#238); `observe` with `screenshot: true` draws numbered `ref` badges on bounded JPEGs in Go without mutating page DOM and pierces cross-origin out-of-process iframes via CDP target attachment with trusted root-session mouse dispatch (#241).
- **Short record field retention and 2-part job metadata splitting:** `formats: ["records"]` retains short labelled values (`< 25` chars such as colour names and city codes) and splits consistent `Department · Location` metadata lines across repeated cards (#240, #282).
- **Owner-controlled `robots_bypass_hosts` setting:** Owners can configure `robots_bypass_hosts` in `/admin` (never bypassing SSRF or private-network blocks), with IDNA/punycode canonicalization, fuzz tests, and explicit `robotsBypass: true` recording in scrape traces and OpenTelemetry spans (#249, #253).
- **Dark signed adapter pack verifier (`internal/packverify`, `cmd/adapterpack`):** Lands Ed25519 + SHA-256 `.pack` / `.sig.json` verification, narrow-only baseline policy checks, host match-capture guards, and 11 shared Go/WebCrypto test vectors **strictly dark** (`0` production keys, remote pack fetching disabled everywhere, no publish workflow) (#251, #276, #283).
- **Fixture secret redaction (`adapter:test --record` & CI check):** `npm run adapter:test <id> <url> --record` automatically redacts known API key, token, and JWT patterns (`AIza...`, `sk-...`, `ghp_`/`gho_`/`github_pat_...`, `AKIA...`, `xox[abpors]-...`, 3-part JWTs) with deterministic same-length placeholders, enforced on all fixtures in `npm run adapter:check` (#290).

### Changed
- **Fleet scheduling consolidated in Go (`internal/fleet`):** Public-IP LRU node ordering, monotonic `site_stats` folding, 512-host pruning, and FNV-1a crawl shard hashing live once in Go and run on the Cloudflare hub via WASM `fleet_plan` while keeping control-plane routes WASM-free (#236, #278, #282).
- **Unified 491-adapter directory layout and Phase 2.3 DSL v2 migrations (`23.4%` pure-data):** Moves all `491` adapter manifests, fixtures, and generated `README.md`s under `internal/extract/adapters/<category>/<id>/` (`0` match-order changes vs `v2.8.42` across `1,059` `exampleUrls`), deduplicates `wave*` guard/regex helpers and AST clone clusters (`-4,958` net Go lines in `internal/extract`, #250), and migrates fixtured routes across `genai`, `finance`, `developer`, `jobs`, `public-records`, `research-health`, and `commerce-social` to pure-data `dslV2`, raising pure-data routes from `136 / 1,120` (`12.1%`) to **`262 / 1,120` (`23.4%`)** across `97` pure-data adapters (enforced in CI via `--min-pure-data-pct=23.0`) (#255-#262, #264, #266, #267, #275, #277, #287).
- **WASM startup memory reduction and CI headroom warning:** Embeds deterministic gzipped `compiled.json.gz` in `cmd/edgefetch-wasm`, lowering cold WASM startup linear memory from `11.50 MiB` (`v2.8.42`) to **`11.25 MiB`** (`768 KiB` below the `12.00 MiB` hard cap) and adding `npm run wasm:check-budget` in CI to warn above `11.75 MiB` (#281, #288).

### Security
- **Stage 3 DSL v2 output & parser hardening:** Strips UTF-8 zero-width, bidi override/isolate, and Unicode Tag smuggling runes across metadata and `records[]` backstops (#263); neutralizes entity-padded and slashless link schemes (#268); drops executable URI schemes (`javascript:`, `vbscript:`, `data:text/html`) in `records[]` (#270); and bounds XML entity expansion, invalid UTF-8 scaling, map-key sorting (`O(N log N)`), and DOM selector caching (#284).
- **Interactive browser, session, and OOPIF hardening:** Never caches stateful `/v1/interact` or action scrapes (#286); binds Go hub session tokens to the full caller principal (#286); closes minted worker sessions on timeouts, errors, and policy rejections (#279, #286); caps `actionScreenshots` (`16` items / `8 MiB` total) and checks JPEG dimensions via `jpeg.DecodeConfig` before decoding (#280, #286); validates OOPIF URLs against SSRF and `robots.txt` rules (#286); and verifies parent-frame unocclusion + local coordinate translation before trusted mouse dispatch in both cross-origin OOPIFs and same-origin iframes (#286, #291).

### Fixed
- `ApplyDedupeBy` is idempotent when merging text/boolean fields and `ApplySort` preserves strict weak ordering on `NaN`/`+Inf` numeric strings (#269); `FormatCurrencyValue` round-trips multi-character currency prefixes (`CA$`, `A$`, `NZ$`, `HK$`, `S$`, `MX$`, `R$`, `₩`, `₹`) (#271).
- Home Assistant add-on `hub` mode fails closed when Supervisor interface detection finds no `172.30.32.0/23` address, validates secret permissions after privilege drop, persists `hubId`, and counts OpenRouter rerank cost against `budgetUsd` (#285).
- Contributor DCO & Vouch workflow runs under `pull_request` (`contents: read`, zero secrets) for compatibility with GitHub's public-repository `pull_request_target` policy (#289).

## [2.8.43] - 2026-12-01

### Fixed
- Per-node Fleet counters (`lastJobAt`, `jobsOk`, `jobsErr`) persist in `AgentHubDO` SQLite (`site_stats`) and Go Hub memory across WebSocket rollovers and Durable Object hibernation wakeups instead of resetting to `0`, keeping `/admin` Fleet telemetry accurate and preserving public-IP Least-Recently-Used load distribution across all connected nodes; `NODE_PROCESSING=on` (`relayToNode`) also uses durable public-IP LRU ordering and records Fleet job counters (#234).
- `schema-software-app` yields to normal article extraction on deep content pages (`>= 200` words in `<main>` or `<article>`) when a `SoftwareApplication` / `WebApplication` / `MobileApplication` JSON-LD block describes the site root or another URL rather than the page itself, preserving full documentation and article Markdown while keeping app cards on homepages, matching app/catalog URLs and thin download pages (#231).
- Tag-time release verification gates (`release.yml` and `addon-ghcr.yml`) use `/usr/bin/google-chrome` with a pre-test warm-up on `ubuntu-24.04`, matching `ci.yml` and avoiding snap Chromium startup flakes (#232).

## [2.8.42] - 2026-12-01

### Added
- `formats: ["records"]` on scrape extracts repeating items by shape (search results, product grids, job lists, comment threads, link aggregators) on static HTML pages that have no site adapter, returning title, URL, text, price, rating, score, counts, date, author, image, address, phone, labelled fields and nested children. Available on the Cloudflare hub, the self-hosted Go hub and Go worker nodes (#227, #229).
- Browser `interact` supports an `observe` action that returns numbered interactive element refs (`ref: 1`, `2`, ...), `ref` targeting on `click`/`type`/`fill`/`select`, and real trusted CDP mouse/keyboard events (#225).
- `/v1/agent` caps each tool result fed back to the model (15,000 characters or 200 lines per result, 60,000 characters per step) while keeping JSON outputs syntactically valid (#224).
- Five declarative YAML site adapters (491 total): `legislation-gov-uk` (#212), `litespeed` (#213), `batavus` (#214), `kalkhoff-bikes` (#215) and `goodreads` (#216).
- Per-question blind-graded search benchmark verdicts (`v2.8.40` and `v2.8.41` across no-rerank, Cohere and Voyage arms) in `bench/compare/search/published/`, plus `grade.py export` (#228).

### Changed
- Node-vs-Cloudflare hub parity (`NODE_PROCESSING` phase 2): a shared corpus compares the node's relayed Go hub (`newLocalHubRelay`, now accepting `/v2/*` and `/compat/*`) against the Cloudflare hub (#218). BM25 passage extraction (`internal/passages`, #223) and site `map` discovery, scoping and scoring (`internal/hub`, #226) now live in Go so the Go hub's `extract` and `map` match the Cloudflare hub's.
- Control-plane routes (`/health`, OAuth discovery, `/v1/capabilities`, `/agents`, `/admin`, `/openapi.json`, `/mcp` `tools/list`) never call the WASM engine on a warm isolate: vault-key validation is shared and skipped when no secret overrides are stored, and caller-id resolution is memoized per isolate (#210).

### Fixed
- Nodes render RSS/Atom feeds, JSON documents and other non-HTML bodies with `internal/docformat` instead of passing them to the HTML extractor, and keep inline images by default (#220).
- Go hub scrape answers carry the Cloudflare hub's envelope (`pipelineVersion`, `contentState`, `wordCount`, `favicon`, `contentType`, `metadata`) and project only the requested formats while keeping adapter `records` (#222, #229).
- Go hub error answers match the Cloudflare hub: `400 invalid_url` on rejected URLs, `422`/`429`/`403`/`502` structured error bodies when an origin fetch fails instead of returning error-page text as `200`, and `503 search_providers_not_configured` when web search has no configured provider (#221).

## [2.8.41] - 2026-12-01

### Added
- Search providers are YAML manifests in `internal/websearch/providers/` (endpoint, request template, result paths, list price, capabilities). Today: Serper, Brave, Tavily, SearXNG, Ceramic and Cloudflare Web Search. Adding an HTTP provider is a YAML file (#207).
- Search classifies each query (news, docs, academic, reference, general) and plans providers by class: news calls the freshest providers first and skips stale-index engines (#209).
- Provider health: a provider that fails five times in a row is skipped for 60 seconds, then probed once. A request can set `budgetUsd` and `timeoutMs`; operators can cap monthly spend per provider with `SEARCH_BUDGET_<PROVIDER>_USD_MONTH` (#209).
- Each provider's results are cached on their own for 1 hour (news), 24 hours (most queries) or 7 days (reference questions) (#209).
- `detail: "compact" | "standard" | "full"` on search; `full` shows each result's per-source score breakdown (#208, #209).
- Every search response carries a `trace` with a stable status code, time, hit count and list-price cost per provider; provider error text never reaches callers. Owners can read spend per provider per day at `GET /v1/search/spend` (#209).
- SearXNG accepts a list of replicas with failover and falls back to its HTML results page when JSON is turned off (#209).
- `docs/ADAPTER-AGENT-PROMPT.md`: a prompt that has a coding agent check robots.txt, pick the source, write a tested YAML adapter and open a pull request. It was tested on six sites (#211).

### Changed
- Web search lives once, in Go (`internal/websearch`). The Cloudflare hub calls it through the WASM engine and keeps only the network I/O, so both hubs plan, fuse, rerank and shape results the same way (#207).
- Fusion counts each source once per result, at its best rank (reciprocal-rank fusion, k = 60), merges results on a normalized URL, and lets at most two results per site lead the list (#208).
- The free-plan relay Worker is removed; the node relay used by `NODE_PROCESSING` stays (#206).

### Fixed
- The `rerank` search option is read in Go, accepts the string `"false"` from MCP clients, and is honoured on the Go hub (#205).
- The manifest compiler rejects `htmlRoutes[].sections` keys other than `heading` and `textVar`, which the Go engine would refuse at load time (#211).

## [2.8.40] - 2026-11-30

### Added
- Search can rerank its fused results with a hosted cross-encoder through OpenRouter's rerank API (Cohere `rerank-5`/`rerank-4`/`v3.5` and Voyage `rerank-2.5` models). It is off unless the operator sets `SEARCH_RERANK_MODEL` with an `OPENROUTER_API_KEY`, or a caller passes `rerank: true` or a model name; `rerank: false` turns it off for one request. The top 25 hits are scored and blended 70/30 with the fused order. Any error, timeout (2.5 s) or malformed reply keeps the fused order, and the response reports the model, latency and any fallback under `rerank`. Both hubs share the Go package; the Worker reaches it through the WASM engine (#203).
- npm package pages read the README from jsDelivr when the registry document has none (#198).
- Hash-routed Bosch eBike Help Center links (`#/...`) use the error-code JSON twin (#201).

### Fixed
- `/llms.txt` side fetches made while scraping a page no longer start their own llms discovery or wait out HTTP 429 retries, which made a single page take 45-80 s on some hosts (#202).
- A redirect that points back to a URL already requested in the same chain now stops at once with a redirect-loop problem (#200).
- The hub's 16 MiB body ceiling no longer cuts disk-streamed PDFs short (#199).
- llms.txt discovery probes skip the between-requests pause on a host's first visit (#197).

## [2.8.39] - 2026-11-30 [RETRACTED]

### Added
- Node processing, off by default. With `NODE_PROCESSING=on`, the hub hands an owner-level `POST /v1/scrape` that needs nothing hub-only to a connected node on 2.8.37 or later, which answers it with its built-in Go hub, instead of turning the page into Markdown on the hub itself. Replies arrive on a new `/agent/relay-reply` route and are accepted only from the node the job was sent to, with that job's nonce. Member callers, connected MCP servers, collections, private visibility, and every request while no eligible node is connected stay on the hub. This is the first step of `docs/HUB-NODE-PROCESSING-PLAN.md` (#193).

### Changed
- The hub's bundle carries the adapter list once instead of twice: the hub's JS shrinks from 679 to 537 KiB gzipped (#193).
- The hub no longer starts its WASM engine on every request to validate `VAULT_MASTER_KEY`; it is checked once per isolate (#193).

### Fixed
- HTML extraction no longer slows down quadratically on long tags with many quoted values (for example 100 KB of unterminated `<div class="x"` tags): the tag scanner remembers where the next `>` and quotes are instead of rescanning the page for every quoted value. Two checks that could not match on such pages (empty root-div shells, AZLyrics comments) no longer run their regexes over the whole page. On that input, the slowest HTML modes run 5-8x faster under WASM, which fixes an intermittent CI budget failure (#194).

## [2.8.38] - 2026-11-30 [RETRACTED]

### Added
- Named caller keys. Each app, script or teammate that calls a hub can have its own key instead of sharing `CALLER_TOKEN`, so you can see who is calling and revoke one caller without rotating the token for everyone. Create keys in the admin Access tab. A key (`ef_<prefix>_<secret>`) is shown once; the hub stores only its SHA-256 and finds it by its public prefix with a constant-time compare (#189, #190).
- Caller keys have scopes: `fetch` (the default) covers `POST /fetch`, `/fetch/batch`, `/v1/*` and `/compat/*`; `mcp` covers `/mcp`; `admin-read` covers `GET /agents`. A key used outside its scopes gets `403 insufficient_scope`, and `/admin` never accepts one. OAuth user tokens are still refused on raw `/fetch` (#190).
- The Access tab shows each key's prefix, scopes, last use (time and route), use count and status, with rename, revoke and a log of key events (created, renamed, revoked, first use). A shared-token table shows when `CALLER_TOKEN`, `CALLER_TOKEN_PREVIOUS` and `MCP_TOKEN` were last used, so you can tell when no caller sends them any more. Usage is written at most once a minute, so it adds no work to each request (#190).

### Changed
- A full caller key is never logged, listed or put in traces or audit events; only its public prefix is (#190).

## [2.8.37] - 2026-11-30 [RETRACTED]

### Added
- A relay hub for the Cloudflare Workers free plan. `npm run deploy:relay` deploys a 4 KB Worker that authenticates callers and forwards each API and MCP request to one of your worker nodes, which answers it with the full Go hub running inside the node. Nothing is processed on Cloudflare, so it fits the free plan's 3 MB and CPU limits. It needs at least one node on 2.8.37 or later. See `docs/RELAY.md` (#185, #186).
- Worker nodes (`edgefetch --mode=agent`) can answer whole hub API requests for a relay hub. Only the REST API, `/mcp` and `/openapi.json` are accepted, callers' `Authorization` headers are never forwarded, and request and response sizes are capped (#185).
- Releases publish the hub's prebuilt engine (`edgefetch-core.wasm`), its adapter list (`compiled.json`) and a ready-to-deploy `edgefetch-hub.tar.gz`, all covered by the Ed25519-signed checksums (#183).
- Wayback Machine snapshot links (`web.archive.org/web/<time>/<url>`) are read as the raw archived page instead of the script-heavy replay page, so they no longer need a browser. The Go hub, the Cloudflare hub, `edgefetch scrape` and the local MCP server all do this (#182).

### Changed
- The Deploy to Cloudflare button works. It cloned only `hub/` but tried to build Go code from outside it, and it deployed with the maintainer's database IDs. Deploys from a `hub/`-only copy now download the prebuilt engine and adapter list for the hub's version and check them against the release's signed checksums first. `npm run deploy` deploys the storage-optional config; the owner production deploy is `npm run deploy:production`. The README also explains the GitHub repository the button creates, the Workers Paid requirement, and a deploy route that needs no GitHub connection (#183).
- Product and collection pages of four Shopify stores the adapter gap radar flagged (aventon, heybike, ridealso, aipasbike) go straight to the stores' public product JSON, instead of first fetching a page that is often a bot challenge. Other Shopify stores are still detected after the page fetch (#182).
- Importing the extraction package no longer pulls in every HTML extractor. Built-in HTML modes now register on first use instead of at package load, which cuts a WASM build of the hub's own package from 6.4 MB to 2.2 MB compressed (#184).
- `/llms.txt` is never probed on `web.archive.org` (#182).

### Removed
- The "Deploy Hub on Cloudflare" button in the hub's own `/admin` page (#187).

## [2.8.36] - 2026-11-30 [RETRACTED]

### Added
- The standalone `edgefetch scrape` command and the local stdio `edgefetch mcp` server now use the site adapters, as a hub does. A page with an adapter is read from the site's official API or feed, through the same robots.txt checks and pacing, so `edgefetch scrape https://crates.io/crates/serde` returns the crate's record instead of empty Markdown. `--render` still fetches the page itself (#177).
- The hub's `/admin` page has an **i** button next to every key in Secrets & Provider Keys. It explains what the key does, what setting it adds, and where to get it. The same text is published as `docs/api-keys.json` and on edgefetch.dev (#176).
- Artifact uploads from worker nodes report where their time goes. The hub returns a per-step breakdown, and results carry it in `timing.artifactHub` next to `artifactUploadMs` (#178).

### Changed
- The npm adapter reads the full registry document again, so package pages include the README. Packages whose document is over 4 MiB (such as `react`, `typescript` and `next`) fall back to the per-version document, which has no README. Adapters can now declare this kind of fallback with `twin.fallbackFetchUrl` (#169).
- A scrape no longer tries `/llms.txt` on hosts whose robots.txt sets a `Crawl-delay` above 2 seconds, or on hosts with a site adapter, unless the request asks for it. Each probe waited out the host's delay first, which added about 20 seconds on a host with `Crawl-delay: 10` (#170).
- During an artifact upload, the hub's duplicate check now runs alongside the body checks instead of after them (#178).
- The prompt-injection scanner is faster on large pages. The rule added in 2.8.35 made a 2 MiB scan 62% slower; it now skips keyword scans that cannot match, which brings a 2 MiB scan from 28.7 ms to 22.3 ms with the same detections (#179).
- The README has a short "We use the front door" section, a Known limitations section, an animated demo and the current adapter count. The Docker quickstart passes `VAULT_MASTER_KEY` through and shows a first API call (#171).

### Fixed
- `edgefetch init --help` printed nothing useful and wrote MCP entries into your agent configs. `--help`, `-h` and `-help` on any subcommand now print usage and change nothing (#170).
- The Go hub now retries an adapter's fallback URL when the primary twin fetch fails, as the Cloudflare hub already did (#177).
- Three intermittent CI failures on unchanged code. A live Chromium session test waited a fixed time per step and now waits for the page's own signal, three hub adapter suites with 75 ms budgets run one at a time, and 14 Go tests with wall-clock budgets now run in the uninstrumented `-race` step their budgets were set for. No budget or assertion changed (#180).

## [2.8.35] - 2026-11-29 [RETRACTED]

### Added
- Search results carry prompt-injection flags. Every result's title, snippet and fetched page text goes through the Go detector (via WASM). A flagged result carries `promptInjection.triggers` and the response reports `promptInjection.flagged`. Set `checkPromptInjection: true` to drop flagged results instead, as `scrape` does. The option is in the MCP `search` schema and `docs/openapi.json` (#166).
- The prompt-injection detector has a new `model_addressed_directive` rule. It flags instructions written for an AI model reading the page, and leaves pages that only quote a system prompt unflagged (#166).
- `/v1/search` and `/v1/scrape` response bodies include `via`, as the MCP tools do. The `x-crawler-via` header is unchanged (#166).
- `bench/compare`: scripts that compare EdgeFetch with Tavily, Firecrawl and TinyFish on search and fetch quality. Search runs can be graded blind with Claude, and an EdgeFetch run that uses Serper alone can be compared with the default Brave and Serper setup (#161, #164).

### Changed
- Search snippets carry more context. Brave is asked for up to 5 extra excerpts per result, and the request is retried without them if the plan rejects that with a 400 or 422. Absolute publication dates from Serper and Brave are kept as a short prefix. When two engines return the same URL, their excerpts are merged, and a sentence both engines quote appears once. Each result's snippet is capped at 1,200 characters (#166).
- The hub admin page (`/admin`) is split into five tabs that group related controls: Overview (summary, live activity, observability), Fleet (nodes, 429 cooldowns, crawl tester, adapter gap radar, tracker blocking), Connectors (MCP registry and sharing), Access (users and tokens, MCP clients and OAuth grants, access policy) and Settings (secrets and provider keys, auto-updates and telemetry). The selected tab is kept in the URL (`/admin#fleet`) and remembered across reloads, arrow keys, Home and End move between tabs, and a tab whose cards are all hidden for the viewer's role is hidden as well. On narrow screens a wide table scrolls inside its own card instead of widening the page (#165).

### Fixed
- npm package pages for large packages such as `react`, `typescript` and `next` resolve again. The `npm-registry` twin fetched the full packument, which for these packages is 7–32 MB and over the 2 MiB JSON twin limit, so the scrape fell back to npmjs.com's bot challenge and returned 403. The twin now reads the per-version document (`/{pkg}/latest`, or `/{pkg}/{version}` for `/v/<version>` URLs), which is a few KB for any package. These documents have no README, so package pages no longer include the README text (#163).

## [2.8.34] - 2026-11-29 [RETRACTED]

### Fixed
- Small MCP crawls (`limit` of 5 or fewer) now wait up to 25 seconds and return the crawled pages directly, as the `crawl` tool has documented since 2.7.1. They used to return `{ status: "queued", crawlId }` straight away. Set `async: true` to get the crawl ID right away. A crawl still running after 25 seconds returns the queued response as before (#160).
- Wall-clock budget tests no longer fail CI on busy runners: the Go budget tests run in the uninstrumented `-race` step, each fuzz command runs only its own target, and the hub files with unscaled budgets run one at a time (#156, #158, #159).

## [2.8.33] - 2026-11-29

### Added
- About 200 new site and platform adapters:
  - US public-sector platforms: CivicPlus agendas, Laserfiche WebLink folders and documents, DKAN and Opendatasoft open-data catalogs, CourseLeaf course catalogs, Taleo job boards and ChamberMaster/GrowthZone member directories.
  - Schema.org Recipe, Event and LocalBusiness pages on any site.
  - Shopify Storefront products, through Shopify's documented tokenless access.
  - Further batches covering local government and education, public and staffing job boards, community and store add-ons, trade, tariff and regulator data, research, security and developer infrastructure, cycling, e-bike and resale sites, and GTIN, media, finance and social sources (#140, #156).
- The seven remaining blocked-scrape ("detect-only") Wave 2 entries are now real adapters: Costco/Sam's Club, dining reservations, FINRA BrokerCheck, NCAA/ESPN, PACER case locator, state court portals and Target (#149).

### Changed
- Page-key API twins are on by default. Set `allowPageKeyTwins: false` on a request, or `EDGEFETCH_ALLOW_PAGE_KEY_TWINS=0`, to turn them off (#149).
- Official API provider handling (endpoint routing, auth headers and secret redaction in upstream responses) now runs in the Go core, which the Worker calls through WASM. The adapter-ID allowlist for telemetry is generated from the compiled manifests instead of being maintained by hand (#149).
- The test harness for post-fetch HTML adapters now uses the same Go selection logic as production (#148).
- `SCRAPE_PIPELINE_VERSION` is now 42, so cached derived pages are rebuilt on first use (#156).

### Fixed
- Content-state classification no longer repeats whole-page scans for each new shell heuristic. On large or adversarial pages it is back to its previous speed (#156).

## [2.8.32] - 2026-11-29

### Fixed
- General-purpose adapters no longer take over pages on sites that have their own adapter. When a site's own adapter could not handle a page (for example when Packagist's API was unavailable), the page could be claimed by an unrelated general adapter: Packagist package pages came back from the status-page adapter as "Status: monolog / monolog". Such pages now get normal extraction (#146).
- The status-page adapter only recognises pages from real hosted status platforms (Instatus, Better Stack, Status.io, Cachet, Atlassian Statuspage), not any page that mentions or links one (#146).

### Added
- Scrape traces record the target hostname (`edgefetch.target_host`, never for private scrapes) and, when a site's API twin does not produce the result, why (`edgefetch.adapter_fallback`, for example `crates-io:twin_not_found`), so adapter coverage per domain can be read from traces (#146).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 41, so cached derived pages are rebuilt on first use (#146).

## [2.8.31] - 2026-11-29

### Fixed
- Browser renders keep content inside web components built with Salesforce LWC "synthetic shadow". The page saver read each shadow root through the browser's built-in `childNodes`, which such pages override, so the component came out empty. `salesforce-knowledge` now returns the full help article (description, resolution, steps, additional resources) instead of a cut-off summary, and `waitSelector` can now wait for content inside open shadow roots. This fix runs on worker nodes, so update them to 2.8.31 (#144).
- `hardware-farm-specs` on Harbor Freight:
  - Product pages extract the product's own specification list, not the competitor comparison table.
  - A retired product URL that redirects only inside the page's app data is reported as `soft_404` naming the new URL, instead of the header navigation being returned as the product.
  - Site navigation lists are no longer presented as page content on any site (#144).
- `bosch-ebike-help` returns Bosch eBike error codes (code, severity, component, description and remedy for each system generation) from the help center's public error-code endpoint, instead of the help center's landing text (#144).

### Added
- Both hubs (Cloudflare and `edgefetch --mode=hub`) serve the EdgeFetch raven icon at `/favicon.ico`, `/favicon.png` and `/apple-touch-icon.png`, the admin pages link it, and MCP `serverInfo` advertises it as an icon on protocol 2025-11-25 and later (#144).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 40, so cached derived pages are rebuilt on first use (#144).

## [2.8.30] - 2026-11-28

### Fixed
- Release builds work on 32-bit targets again. v2.8.29's GoReleaser build failed on linux/arm and linux/mipsle (a timestamp constant overflowed a 32-bit `int`), so no release archives or `edgefetch-agent:2.8.29` image were published. Timestamps now parse as 64-bit values, and CI vets the 32-bit targets before a tag (#141).
- Pages that a site adapter handles are no longer served generic content on a cache revalidation. A `304 Not Modified` replayed the stored generic version of the page, so the result had no `extractorId` and lost the adapter's output (for example medlineplus, prnewswire and Harbor Freight), and an empty stored page could be served as active. Adapter-handled URLs now always run their adapter, and an empty stored page is never replayed (#142).
- A scrape of an adapter's own API URL (for example a Searchspring search URL) that hits a quota or a busy node now returns a retryable `adapter_unavailable` error naming the adapter, instead of an unattributed raw JSON dump that looked like a success (#142).
- Adapter fixes from a live sweep of all 285 adapters (#142):
  - `medium`: JSON responses with Medium's anti-XSSI prefix are no longer rejected.
  - `spree-solidus`: page-data recovery no longer returns CSS and class-name strings as content, and no longer replaces a structured adapter result.
  - `salesforce-knowledge`: returns the full help article (description, resolution, additional resources), not a cut-off summary.
  - `ncaa-espn`: shows the story's own headline, byline and description instead of an embedded video's caption.
  - `squarespace-commerce`: product pages with large image galleries are recognised and return the product and price.
  - `tq-ebike`: content starts at the product instead of the navigation bar.
  - `hud-fhfa` is marked as needing `HUD_API_KEY` for its HUD route, and a new check keeps adapters marked public from listing key-only example URLs.
- Refreshed out-of-date example URLs for `ecode360-general-code`, `bosch-ebike-help`, `zendesk-hc` and `hrsa-samhsa-locator` (#142).
- Two Wave 2 end-to-end tests configured no `GLAMA_API_KEY` although Glama now needs one; they pass a test key, and CI now runs the Wave 2 end-to-end tiers (#141).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 39, so cached derived pages are rebuilt on first use (#142).
- The Hub deploy workflows compile the Go packages the Hub tests call before running them, so a cold Go build no longer starves the timing tests (#141).

## [2.8.29] - 2026-11-28

### Added
- 200 new site and API adapters, covering platform multipliers, commerce, search, reviews, store locators, help centers, community and status pages, CMSs, law, money and the economy, health, science, transport, IP and archives, retail, news, video, US jobs, developer tools, local services and sports (#138).
- `discover_mcps` now also searches the Smithery and PulseMCP registries alongside the official MCP registry (and Glama when `GLAMA_API_KEY` is set) (#138).
- Auth-site MCP federation with a curated catalog of 26 official vendor remote MCPs, and virtual OAuth MCPs for Strava, Trailforks and Garmin that call each vendor's REST API with the user's vaulted token (#138).
- Closed-API and community-blocked MCP targets are refused up front with a clear error (#138).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 38, so derived Markdown and scrape caches are rebuilt on first use (#138).

### Fixed
- `agent` no longer misses a relevant section of a long page. A section whose heading names what the user asked about (for example "New crypto/mldsa package" for a question about new Go 1.27 packages) is now included before the score ranking fills the rest of the view (#137).

### Security
- API keys injected into official-API requests are redacted from the upstream response body (raw, URL-encoded and form-encoded) before it reaches the caller or the cache (#138).
- Virtual OAuth MCP REST calls are always sent to the vendor's own API base, never to the server row's user-supplied URL, so a vaulted token can only reach the vendor (#138).
- Stored API key hints no longer reveal the last 4 characters of keys shorter than 16 characters (#138).

## [2.8.28] - 2026-11-28

### Fixed
- `agent` now sees every relevant part of a long page. When the model passed its own `query` to `scrape_url`, the page was cut down to `scrape`'s top 5 passages for that narrow query, so each run saw a different slice of a long page. Asked "What new packages does Go 1.27 add?", one run saw only `encoding/json/v2`, and another only `uuid` and `simd`. The agent now always fetches the whole page and focuses it on the model's query together with the user's request, within the same 6,500-character view. The ranking terms are cleaned first: question and filler words are dropped, and plurals also match their singular (`packages` → `package`) (#135).
- An `agent` run's trace now records the query the model passed to `scrape_url` (#135).

## [2.8.27] - 2026-11-28

### Changed
- `crawl` now runs on the worker nodes, through the same router as every other tool (per-origin pacing, the nodes' robots cache and IPs). Cloudflare egress is used only as the documented fallback, for 429 failover or when no node is connected. Before this change, the crawl Workflow sent every request over Cloudflare egress and bypassed the hub's per-origin pacing. Crawl pages are now about 1 s apart instead of 0.3–0.8 s (#133).
- `map` (and `crawl`, which seeds from it) remembers, per origin, discovery probes that answered a definitive 404 or 410: `/llms.txt`, a subpath `llms.txt`, `/sitemap.xml` and `/sitemap-index.xml`. For 6 hours it skips them, saving one paced request each on repeat runs. A skipped probe is still listed in `sources`, with `cached: true` (#132).
- `agent`: on a long page the model now sees the opening plus the passages most relevant to the request, rather than only the first 6,500 characters, so facts further down a page are no longer missed (#132).
- Shopify `catalog` waits 1 s between pages instead of 2 s, matching the hub's per-origin spacing and the nodes' default. `Retry-After` and 429 cooldowns still apply (#132).

### Fixed
- `discover_mcps` and the admin MCP registry search no longer report `Glama MCP Directory unavailable: HTTP 401`. Glama's API now requires a key. Set the new `GLAMA_API_KEY` hub secret to include Glama; without it Glama is skipped (`sourceStatus.glama: "disabled"`). As Glama's API Data License requires, Glama results carry their listing link (`glamaUrl`), a `sponsored` flag for boosted listings, and an `attribution` line (#131).
- Home Assistant no longer offers an add-on update before its image exists. The step that publishes `:X.Y.Z` from the release commit had failed on every release, because Actions runs step scripts with `bash -e` (#133).
- Cloudflare egress answers an explicit `/robots.txt` request from the robots check it already made, instead of downloading the file twice (#133).
- `compose.agent.yaml` passes `EDGEFETCH_PAUSE_JITTER_MS` to the agent (#133).

## [2.8.26] - 2026-11-28

### Fixed
- A call waiting for a busy worker node no longer blocks other calls to the same origin. Previously, the waiting call held the origin's 1 s pacing lock until its request was sent, which only happened after the node freed up. In a live sweep, three concurrent go.dev calls queued behind one busy node, and two of them waited 7–8 s for an idle node's turn. Calls now wait for their node without holding the lock, and take the lock only to wait out the pause and send. Dispatch starts to one origin still stay at least `pauseMs` apart (#129).
- When every eligible node is busy, a call now queues on the node with the fewest pending jobs instead of always stacking on the origin's pinned node. The pinned node still wins ties, and the pin does not move (#129).
- `agent` no longer returns answers cut off mid-sentence when it hits its step or page budget. The answer used to come from a generic page summary capped at 380 output tokens, which current models used up before finishing. A budget stop now makes one final turn over the whole conversation (the question and everything read) that asks for an answer with sources. The page-summary fallback cap rises to 1024 tokens (#129).

## [2.8.25] - 2026-11-28

### Changed
- Worker nodes now wait 1 s by default between requests to the same site (`pause_ms`), down from 3 s, matching the hub's 1 s gap between dispatches. The default random extra wait (`pause_jitter_ms`) drops from 1.5 s to 0.4 s. `Crawl-delay`, `Retry-After`, 429 cooldowns and adaptive pacing still apply. Existing installs keep the values saved in their options, so change `pause_ms` and `pause_jitter_ms` on each node to pick up the new defaults (#127).

### Fixed
- A request for a site's `/robots.txt` is now answered from the copy the node already fetched for its own robots check, instead of downloading it a second time and waiting its turn. `map`, which reads `robots.txt` to find sitemaps, makes one fewer paced request per site. These answers are marked `contentSource: "robots-cache"`. Conditional requests, requests with custom headers and any other path still go to the site (#127).

## [2.8.24] - 2026-11-28

### Changed
- Calls to the same origin no longer run strictly one at a time. Up to 5 calls per origin can now be in flight at once across all worker nodes (`DEFAULT_MAX_HOST_CONCURRENCY`). Dispatch starts to that origin stay at least `pauseMs` apart, and `Retry-After` is still honoured. When the node an origin is pinned to is busy, an overlapping call goes to an idle node and the pin stays where it is. Each node still runs one job at a time, so the real parallelism per origin is the smaller of 5 and the number of connected nodes. Before this change, four concurrent calls to one docs site queued behind each other for 17–32 s on one node while the other nodes sat idle (#125).
- The hub's default gap between dispatch starts to one origin is now 1 s, down from 2 s. A caller's `pauseMs` and each node's own `pause_ms` floor still apply (#125).

### Added
- Fetch-backed tool results now report queueing in `stageTimingsMs.hostQueueMs` (time spent waiting behind other calls to the same origin) and `stageTimingsMs.nodeQueueMs` (time spent waiting for the chosen worker node). The `edgefetch.dispatch` span carries the same values as `edgefetch.queue.host_ms` and `edgefetch.queue.node_ms`, so a call that queued can be told apart from a slow fetch (#125).
- MCP `tools/call` now warns about arguments that the tool's schema does not declare, instead of ignoring them silently. The call still runs, and the result gains a warning that suggests the closest valid name, for example `companies` → `company`. The `edgefetch.mcp.tool` span records these arguments as `mcp.unknown_arguments` (#125).

### Fixed
- `edgefetch.dispatch` appeared twice in Cloudflare tracing: once as the hub's own native span and once more from the v2.8.23 span bridge. The bridge now skips span names the hub already opens natively. The native span gains `edgefetch.trace_id`, `edgefetch.span_id` and `edgefetch.span.duration_ms`, so it still joins the rest of the trace (#125).

## [2.8.23] - 2026-11-27

### Added
- EdgeFetch's own tracer spans now reach Cloudflare Workers native tracing. That covers search providers, the search cache, the agent router, MCP federation and the rest. Until now only `edgefetch.dispatch` used `tracing.enterSpan`, so every other span was exported only over OTLP and was dropped when no endpoint was configured. Each flushed span is re-emitted under the same sampling and unauthenticated-rejection gates as OTLP, capped at 128 per request. Native spans start when they are emitted, so the real timing is in the `edgefetch.span.start_ms` and `edgefetch.span.duration_ms` attributes. Set `EDGEFETCH_CF_NATIVE_SPANS=off` to disable (#123).

### Changed
- Direct searches now default to `rrf` when both Serper and Brave are configured: the MCP `search` tool, `/v1/search`, and the Firecrawl and Tavily compat search endpoints. Both providers run in parallel and the rankings are fused. In live tests this beat either provider alone and recovered official pages that one provider had dropped. The agent loop and `jobs` keep the Serper-first waterfall, so they never queue behind Brave's 1 request per second pacing. An explicit `mode`, `providers` or `federate` still wins, and `SEARCH_DEFAULT_MODE=waterfall` restores the waterfall everywhere (#123).

## [2.8.22] - 2026-11-27

### Changed
- `search` waterfall order is now Serper, then Brave, and each later provider runs only when results are still thin. We compared providers head to head on recent, how-to, local and news queries. Ceramic's index was stale, and it returned confident off-topic results that the sparse-results waterfall never fell back from, so default search got worse after v2.8.18. Ceramic, and Cloudflare Web Search on its default Ceramic engine, now run only when named in `providers`. A Cloudflare engine an operator picked (`CLOUDFLARE_WEBSEARCH_PROVIDER=exa` or `linkup`) stays in the default chain after Brave (#121).

## [2.8.21] - 2026-11-27

### Fixed
- `agent` failed on every call with Claude Haiku 5.5 ("`temperature` is deprecated for this model."). Anthropic requests no longer send `temperature`, and neither do OpenAI-compatible requests for Claude model ids such as OpenRouter `anthropic/*`. Other models still send it (#119).
- The Google Maps MCP preset can now connect. Its `tools/list` exceeded the 16 KiB schema ceiling, so first-party preset origins (an exact `https://` origin match) now get 128 KiB. Every other remote MCP server keeps the 16 KiB limit, and descriptions and schemas are still sanitized (#119).

### Changed
- The `search` tool's `providers` enum now lists `cloudflare` and `ceramic` (#119).

## [2.8.20] - 2026-11-27

### Fixed
- LLM default models: the Anthropic default was the retired `claude-3-5-haiku-latest`, so every `agent` call failed when only `ANTHROPIC_API_KEY` was set. Anthropic now defaults to `claude-haiku-5-5`, and OpenRouter to `anthropic/claude-haiku-5.5`. Set `EDGEFETCH_LLM_MODEL` to override either (#117).
- `GOOGLE_MAPS_API_KEY` (admin-managed secret) now works. When the caller has no Google Maps MCP connected, `company` uses it to call Google Places API (New) Text Search for headquarters details. A connected Maps MCP still takes precedence (#117).

## [2.8.19] - 2026-11-27

### Added
- **`company` tool** and `POST /v1/company` (#114).
  - Builds a sourced company profile from: the company website (schema.org Organization, socials); Wikidata, accepted only when its official website matches the company domain; SEC EDGAR (legal name, SIC code, latest annual revenue); GitHub; the official ATS hiring board; and, when a Google Maps MCP is connected, Google Maps place details.
  - Every field carries its source.
- **`salaries` tool** and `POST /v1/salaries` (#114).
  - Every `jobs` search records the employer-posted pay ranges it returns.
  - Ranges are aggregated by title family, seniority, location and company: p10, p25, median, p75 and p90, with sample postings.
  - When data is thin, it tops up with a live jobs search.
- **Google Maps (official MCP):** Google's hosted Maps MCP (`mapstools.googleapis.com/mcp`, `X-Goog-Api-Key`) is a first-party preset in MCP discovery (#114).
- **New search providers** (#114):
  - **Cloudflare Web Search API:** Workers AI binding or REST; Ceramic by default, or Exa or Linkup.
  - **Ceramic.ai direct:** `CERAMIC_API_KEY`.
  - In waterfall mode both run before Serper, the cheapest first. Neither is used for `site:`-scoped or time-range queries.
- **Admin-managed secrets** (#114):
  - Provider keys can be set, rotated and cleared in the admin UI as vault-encrypted overrides on top of the deployed env.
  - Secret values are shown only as fingerprints. Bootstrap secrets stay deploy-only.
  - Overrides apply to requests and to the crawl and ingest workflows.
- **Access policy** (#114):
  - Global and per-user allow/deny rules for MCP tools and `/v1` routes, including the `/v2` and compat aliases.
  - Owners bypass tool and route policy, so the hub can't be locked out. Members fail closed if the policy store is unavailable.
- **MCP server sharing:** connected MCP servers can be shared with everyone or with named users. Credentials stay in the owner's vault, and members never see the URL or keys. New route: `GET /v1/mcp/shared` (#114).
- **Admin UI:** new cards for secrets and provider keys, access policy, and MCP server sharing (#114).

### Security
- `search` is a `crawl:read` tool, but its `site:` crawl, Wikipedia title guess and `include_raw_content` extraction fetched sites chosen by the caller. Those live fetches now require `crawl:fetch`, the same as `/v1/map`. A `crawl:read` token gets results from stored collections and search providers only, and the skipped options are listed in `unhonoredOptions` (#103).

## [2.8.18] - 2026-11-27

### Fixed
- Re-release of the 2.8.17 changes. The `v2.8.17` tag was pushed at the wrong commit, its release jobs were cancelled, and it has no binaries or images, so use 2.8.18 instead. Includes: `jobs` Lever boards are fetched in server-side pages (`skip`/`limit=100`), so large boards (one live board: 305 postings, 5.9 MB) return jobs instead of degrading to an HTML scrape (#112).

## [2.8.17] - 2026-11-27 (not released — superseded by 2.8.18)

### Fixed
- `jobs`: Lever boards are fetched in server-side pages (`skip`/`limit=100`). A large company's full postings list (one live board: 305 postings, 5.9 MB) exceeded the fetch body cap and silently degraded to an HTML scrape with no `jobs[]`, so direct-first company searches fell back to web search. Large boards now return jobs, with `N+` counts and a next cursor. The `scrape` twin requests the first 100 postings (#112).

## [2.8.16] - 2026-11-27

### Added
- `jobs`: direct-first company search. The company's Greenhouse, Ashby, Lever and SmartRecruiters boards are probed before any web search, and a board that lists jobs skips the search step (#110).
- `jobs`: known-boards index (META D1 `jobs_known_boards`). Boards that returned jobs for a company in an earlier search are probed first for 30 days, so Workday companies skip the web search after their first lookup (#110).
- `jobs`: ATS JSON APIs (Greenhouse, Lever, Ashby, SmartRecruiters, Workday) are fetched from the Cloudflare edge instead of home nodes. Up to 3 fetches run at once per ATS API host. A failed edge fetch retries once via the nodes, and `JOBS_EDGE_ATS_FETCH=off` disables edge fetching (#110).
- `jobs`: ATS board responses are cached for 10 minutes across calls (R2 behind a D1 index) (#110).
- Declarative adapters: new `preferWhere` option, which picks an array element by field value. Wikidata population and dates use the preferred-rank claim (#110).

### Fixed
- `jobs`: once a company search has read the board, posting detail fetches are capped at 2× the remaining result slots. The time-budget note no longer tells company-scoped callers to add `company` (#110).
- Titles and descriptions decode the full HTML5 named-entity set (`&Eacute;` → `É`) without unescaping `<` or `>` (#110).
- Favicons prefer `rel=icon`, ignore `apple-touch-icon href="/"` and other origin-root candidates, and resolve protocol-relative URLs (#110).
- A browser-rendered app shell with no main content is re-extracted full-page, with hidden subtrees stripped, instead of returning empty Markdown (#110).
- Inline `jobs[]` respects `maxChars`, the same as `records[]` (#110).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 37 (#110).

## [2.8.15] - 2026-11-27

### Added
- New content state `temporarily_unavailable` for maintenance and "try again later" pages: 2xx, under 250 words, a present-tense maintenance notice plus a retry phrase, and no rich JSON-LD. Such pages are returned with that label but are never cached or indexed. `jobs` verify reports them as `unknown`, and a jobs search skips them without marking the board closed (#108).

### Fixed
- Node and CLI scrapes use the full-document extractor, so `display:none` text and `<script>` content no longer leak into Markdown. The hub never falls back to node-supplied Markdown for HTML bodies. **Update your nodes** to get the node half of this fix (#108).
- Next.js RSC hydration: `T` rows are framed by their byte length, so a text row with no newline no longer swallows the rows after it. `TableSpecContents` spec tables (models and attributes) are now extracted, which fixes empty Shimano spec tables (#108).
- `<html lang>` accepts only BCP 47 shaped tags, so route parameters like `{lang}` no longer appear as the page language (#108).
- Registry-twin adapter output goes through the content-state classifier instead of always being reported as `active` (#108).
- Adapters (#108):
  - NuGet shows the newest stable version first, plus a "Latest Prerelease" bullet.
  - Maven's versioned route uses `central.sonatype.com`.
  - Wikidata has curated claims (instance of, gender, citizenship, occupation, birth, death, inception, website).
  - Open Library takes the author from `by_statement`, falling back to `contributions`.
  - iCIMS skips generic headings as job titles and has a company fallback.
  - Federal Register warns when the publication date doesn't match the date in the URL.

### Changed
- CLI and node Markdown now escape `<` inside inline code spans (`Promise&lt;void>`), the same as the hub's sanitizer (#108).
- `SCRAPE_PIPELINE_VERSION` is now 36, so cached scrapes that may contain leaked node Markdown are refreshed (#108).

## [2.8.14] - 2026-11-27

### Fixed
- Inline `records[]` (catalog, twin and adapter rows) now respect the `maxChars` budget. Whole records are kept, and the body reports `recordsTruncated`, `recordsReturned`, `recordsTotal` and `recordsHint` (#106).
- `jobs`: a 40 s wall-clock budget. Broad searches check at most 6 candidate boards per call and return a query-bound `continueCursor` plus `remainingCandidates` for the next chunk. The "configure SERPER_API_KEY" note appears only when no search provider is configured (#106).
- `gtin` is set only for plausible GTIN-8/12/13/14 codes, so store IDs no longer appear as `gtin` (#106).
- Hosts with a host-specific HTML adapter are fetched as `text/html`, so Markdown-for-agents responses no longer bypass the adapter (#106).
- Registry twins whose final URL is an error or 404 page on a different path are rejected (#106).
- Budgeted extract/search dispatches round the remaining budget to the nearest second. Flooring cut a 5 s budget to a 4 s batch after a few ms of setup.
- Adapter routes: sram-models service pages, tq-ebike `e-bike-system`, zendesk-hc on `support.sram.com`, and osv-ghsa severity labels (#106).

### Changed
- `SCRAPE_PIPELINE_VERSION` is now 35, so cached scrapes from earlier pipelines are refreshed (#106).

## [2.8.13] - 2026-11-27

### Added
- **Adapter expansion (85 declarative manifests: 29 new, 5 updated):**
  - Keyless twins: Zendesk help centers, Federal Register, CPSC recalls (bounded saferproducts.gov), eCFR via govinfo, EUR-Lex, Terraform Registry, Docker Hub, Maven Central, NuGet, Homebrew, OSV/GHSA, Wikidata/Open Library.
  - Commerce: Shopify collection and WooCommerce category upgrades, plus new Squarespace, BigCommerce, SFCC/Demandware and Shopware/Magento engines.
  - Forums and docs: XenForo threads, SRAM docs, Bosch eBike help (HTML/SSR only).
  - ATS and public APIs: Workday CXS and iCIMS hardening, UKG/Paylocity/Dover, NHTSA vPIC/recalls, FCC ID.
  - Log-mined adapters: NFPA (Sitecore JSS), Giant/Liv, bumm.de, Bicycle Retailer, Cornell LII, SRAM models, TQ eBike, a YouTube watch fast-path, and a Next.js RSC spec-table parser. Hosts behind robots rules, paywalls or WAFs fail closed and are documented in `docs/LOG-MINING-2026-11.md` (#104).
- **Go core:** microdata/spec-table product fallback for pages without JSON-LD, relative `product.url` resolution, bounded companion and HTML modes, and sanitizer hardening (#104).

### Fixed
- **L-01..L-05 audit follow-ups:**
  - the `jsonFilter` cache key;
  - `edgeBudgetExceeded`;
  - `>4 MiB` `rawBase64` / `parsers: []` inline hydration up to the wire budget, with an `artifactId` fallback;
  - product-record backfill;
  - `maxInlineBodyBytes` on renders.

  Robots, SSRF, `isTrustedTwinRedirectUrl` and `MAX_WASM_INPUT_BYTES` guards apply to every new adapter (#104).

## [2.8.12] - 2026-11-26

### Added
- **`/v1/*` 401s say why:** `authorizeMcpRequest` records a reason, and `/v1/*` 401 bodies add `reason` (`missing_token`, `token_rejected` or `grant_revoked`) and a `message`. `error: "unauthorized"` and the `WWW-Authenticate` challenge are unchanged. Each `token_rejected` or `grant_revoked` logs a warn-level `caller_auth_rejected` line with the path and a 10-character token-hash fingerprint (`tokenFp`, never the token), so repeated rejections of one caller's token can be alerted on (#101).
- **Caller-token rotation overlap:** an optional `CALLER_TOKEN_PREVIOUS` secret is accepted beside `CALLER_TOKEN` on `/v1/*`, `/fetch`, `/fetch/batch` and `/agents`. Each use logs `caller_token_previous_used`, so it can be removed once no caller sends it. It's a separate secret, not a list inside `CALLER_TOKEN`, because `CALLER_TOKEN` also serves as the fallback session HMAC key (#101).

## [2.8.11] - 2026-11-26

### Fixed
- **Cold scrapes logged false R2 errors:** every cold public scrape first did a blind `bucket.get()` on its options-cache key, and Workers Observability logs an R2 `NoSuchKey` as an error-level `r2_get` span. That was 147 of 148 error events in a 30-minute production window. Writing a cache entry now also upserts a `scrape_cache_index` row in META D1 (created lazily with `CREATE TABLE IF NOT EXISTS`), and lookups read that row first: no row or a stale row is a miss without touching R2, and a failed index query falls back to the R2 read. Existing entries are missed once and rewritten (#99).

## [2.8.10] - 2026-11-26

### Changed
- **`search` keeps each result's real URL:** result URLs were canonicalized without their trailing slash, which is a good dedupe key, but it was also the URL that search returned and fetched. Docs sites redirect `/page` to `/page/`, and the node waits a full same-host politeness pause before following it, so each such page cost 4.4-7.8 s against a ~20 ms first byte and enrichment kept hitting its 15 s budget. Results now return, and enrichment now fetches, the provider's own URL (with its slash). Fusion still dedupes on the slashless key (#97).

## [2.8.9] - 2026-11-26

### Changed
- **`search` enrichment spreads its budget across hosts:** nodes fetch same-host URLs one at a time behind the per-host politeness floor (about 2.5-4 s per page), so results clustered on one docs site used up the 15 s budget and still came back without `rawContent`. Extract gains an optional `maxFetchPerHost`, and `search` passes 2. Further same-host results are served from the 1 h scrape cache when fresh, and otherwise keep their search snippet (`failedResults` `error: "host_fetch_cap"`) (#95).

### Fixed
- **`fetch_batch` misread docs pages as JSON:** an `/api/` segment anywhere in the path inferred `kind: json`, so pages such as MDN's `/docs/Web/API/*` failed with `not JSON (text/html)` and stopped the rest of that host's batch. JSON is now inferred only for a leading `/api` segment or a versioned `/api/v<N>` (#95).

## [2.8.8] - 2026-11-26

### Fixed
- **Sign-ins logged false D1 errors:** the first GitHub sign-in on a cold Worker isolate ran seven `ALTER TABLE users ADD COLUMN` statements and ignored the expected `duplicate column name` failures, but Workers Observability recorded each failure as an error-level `d1_run` span. The hub now reads `PRAGMA table_info(users)` once, adds only the missing columns, and caches the result per isolate (#92).

### Changed
- **Faster `search` with `include_raw_content`:** page enrichment now runs under a 15 s wall-clock budget. Every node dispatch is capped to the time remaining, and optional follow-ups (HTML retry, Workday stub, browser-auto render, external SPA fallback) are skipped once too little is left. Before, a single search could take 11-79 s. Pages that miss the budget keep their search snippet and just omit `rawContent`. The standalone `extract` tool is unchanged (#93).

## [2.8.7] - 2026-11-26

### Fixed
- advertise listChanged: false and end subscriptions/listen gracefully (#90)

## [2.8.6] - 2026-11-26

### Fixed
- serve MCP Streamable HTTP at the site root as well as /mcp (#88)

## [2.8.5] - 2026-11-26

### Fixed
- accept GitHub RFC 9207 iss on OAuth callbacks (#86)

## [2.8.4] - 2026-11-26

### Fixed
- fetch_batch includeBody:false still returns artifactIds; label JSON auto-kind results as json (#84)

## [2.8.3] - 2026-11-26

### Fixed
- **Scrape cache ignored `jsonFilter` (L-01):** a `jsonFilter` scrape of a URL that was already cached could return the earlier unfiltered result, either as a cache hit or through `304` revalidation (`+cache:304`, including with `maxAgeMs: 0`). The filter now counts as a non-default cache option, so the plain META D1 lookup and `304` revalidation are skipped, and the trimmed filter is part of the options cache hash, so filtered and unfiltered results, and different filters, never share a cache entry. Requests without `jsonFilter` keep the same cache hash, so no existing cache entry is invalidated.

### Changed
- CI: publish the versioned add-on image from `main` when a new version lands (#82).

## [2.8.2] - 2026-11-25

### Fixed
- **Go-node extraction of >4 MiB pages (#79):** the primary agent path now applies the same acceptance rules as the offload path (non-empty in-budget markdown; flagged response otherwise); nodes apply `includeTags`/`excludeTags` and confirm with `contentScopingApplied`, so tag-scoped large pages succeed on updated nodes and can never leak excluded content from older ones; node-offloaded origin markdown is no longer empty; node `links`/`favicon`/`images` are sanitized; `jsonFilter` is applied on the node; JSON over 2 MiB keeps OpenAPI/notebook formatting.
- **Scrape fidelity (#79):** sanitizer output that grows past the budget is bounded and flagged (`truncated`, `sourceTruncated`, `sourceChars`); `totalChars`/`nextOffset`/`remainingChars` count the sanitized artifact that `read_artifact` serves; the sanitizer budget cut no longer discards long single-line documents (e.g. minified JSON after a short first line); `parsers: []` returns `artifactId` and a warning when `rawBase64` is too large to inline.
- **Batch & catalog (#79):** batch scrape retries `429 isolate_memory_busy` (bounded) and reports still-busy items as `retryable` with `retryAfter`; catalog fetches cap inline bodies and stop with `page_too_large_for_edge` instead of silently ending.
- **WASM bridge (#79):** an RE2 recompile failure after a reactor swap fails closed (crawl include/exclude filtering denies) instead of reporting "no match"; `parseHtmlDoc` retries once after an eviction during parsing, then errors instead of returning an empty document.

### Changed
- Release tooling (#78): `make release-bump BUMP=patch|minor|major` rewrites every version marker and drafts the changelog; `make release-check` runs on every PR. The hub deploy job now fails when `CLOUDFLARE_API_TOKEN` is missing instead of passing after a dry run.
- Hub deploy verification: the deploy job tags the Cloudflare Worker Version with the release tag and commit, then `hub/scripts/verify-deploy.mjs` fails the job unless the newest deployment serves exactly that version at 100%, it carries the tag, live `/openapi.json` reports the release version, and `/health` is ok.
- `hub/wrangler.toml` states `[env.production.observability]` explicitly (#79).

## [2.8.1] - 2026-11-25

### Fixed
- **Worker memory safety (#71, #73, #74):**
  - Fresh WASM reactor startup memory cut from 51 MiB to 7.25 MiB by moving vault crypto to host WebCrypto (byte-for-byte compatible with existing sealed secrets, including v1 / v2.7.0 legacy envelopes and downgrade blocking) and lazy-compiling package-level regexes.
  - Global 4 MiB WASM input budget measured in UTF-8 bytes across all raw/JSON/RE2 entry points, a fail-closed oversized-markdown sanitizer (cut at a line break, then sanitize once; linear TS fallback that escapes `&`, `<` and `>`), and a 12 MiB per-isolate byte semaphore (`429 isolate_memory_busy`).
  - Reactor eviction only after >8 MiB calls or >64 MiB total linear memory (no rebuild churn on ordinary 2 MB documents), no second retry instance for >8 MiB inputs, and RE2 / DOM handles bound to their reactor instance.
  - Greenhouse boards fetched in lite mode (`content=false`) in both search and verify modes, with capped per-posting enrichment for pay and snippets.
- **Go-node offload of >4 MiB documents (#73, #76):** requests using `includeTags`/`excludeTags` are no longer offloaded (excluded content could leak); node results are accepted only when they contain in-budget markdown (no more silent empty 200s for unformattable bodies such as sitemaps, and over-budget origin markdown is cut and sanitized at the edge); responses warn when `html`/`rawHtml`/`product`/`attributes`/`json`/`jsonFilter` are unavailable for a node-extracted page; the busy-isolate path applies the WAF, prompt-injection and content-state guards.
- **Extraction (#72, #76):** JSR `<pre>` blocks with copy buttons keep their code; product `sku` falls back to the primary Offer (Shopify), and `json` schema extraction sees custom-domain Shopify / adapter records.
- **Budgets & plumbing (#76):** base64 bodies count toward the batch body budget (`bodyBase64Omitted` + hub warning instead of exceeding the 20 MiB agent reply cap); secondary fetches (Workday stub, commerce twins, alternate markdown, `llms.txt`) omit bodies over the WASM budget; catalog probe `timeoutMs` is sent where the Go fetcher reads it; an explicit root tracer no longer hides the active child span.
- **Post-2.8.0 fixes (#66–#70):** multi-MiB ATS boards are streamed and catalog probes are bounded (#70); `fetchFn` is detached from its params object to avoid workerd `Illegal invocation` (#69); the declarative `ExtractHTMLDocumentFull` callback passes `IsFragment=true` (#68); a cold-R2 EasyPrivacy bootstrap with refresh API and pkg.go.dev toolbar-chrome cleanup (#66).

### Changed
- Single-pass Go WASM EasyPrivacy validator and fragment `defaultHTMLToMD` (#67).
- CI: shared retrying CPU-budget helper for linear-time regression tests and fixed OTLP span-count races (#75); the M4 adversarial-HTML check now retries against its unchanged 350 ms budget; hub dev dependencies bumped, including TypeScript 7 (#56).

## [2.8.0] - 2026-11-25

### Changed
- **Go-First Architecture Consolidation (2 Runtimes Down From 4):**
  - Consolidated all HTML-to-Markdown extraction, CommonMark `S1`–`S5` fence sanitization, `read_artifact` slice paging, Schema.org JSON-LD, framework state hydration, CMS auto-twins, Wikipedia linear cleaning, 56 declarative YAML manifests, ATS `jobs` + `x402`, Shopify/WooCommerce `catalog` diffing, BYO-LLM `/v1/agent` loop, and AES-256-GCM MCP federation/vault into Go (`internal/extract`, `internal/jobs`, `internal/catalog`, `internal/agentloop`, `internal/mcpfed`) compiled to embedded `edgefetch-core.wasm` for Cloudflare Workers.
  - Promoted Pure-Go `edgefetch --mode=hub` (`internal/hub`, `internal/hub/hubstore`, `internal/hub/hubauth`) to full 17-tool MCP, REST `/v1/*` + `/v2/*`, OAuth 2.1 PKCE `S256`, GitHub OAuth, `/admin`, and Tavily/Firecrawl compatibility parity, switched `Dockerfile.all-in-one` to `alpine:3.24` (`UID 1000` Hub + `UID 65532` Chromium worker, zero Node.js/Deno), and removed `hub/portable/*` (`portable-server.ts` and `deno-server.ts`), cutting `hub/package.json` runtime dependencies down to `jose` and `oauth4webapi` while keeping `go.mod` at `1` external dependency (`github.com/coder/websocket`).

### Security
- **Post-Consolidation Clean-Room Hardening:**
  - Enforced dial-time `politeness.RejectNonPublicPeer` (`Proxy: nil`, TLS 1.2+) across BYO-LLM and outbound 3rd-party MCP discovery/federation, pre-comparison per-IP / IPv6 `/64` brute-force lockouts on `/oauth/authorize` and `/oauth/register`, SHA-256 digest `constantTimeEqual`, RFC 6750 `WWW-Authenticate` scope step-up across `search` (`scrape: true`), REST, and MCP JSON-RPC batch requests, and OTLP pre-auth `401` suppression.

## [2.7.8] - 2026-11-23

### Added
- **Universal Web Extraction Funnel (`SCRAPE_PIPELINE_VERSION = 34`, `hub/src/extractors/schema-org.ts`, `hub/src/extractors/cms-twins.ts`, `hub/src/extractors/framework-hydration.ts`):**
  - Added linear `O(N)` universal Schema.org JSON-LD extraction (`FAQPage`, `QAPage`, `DiscussionForumPosting`, `ItemList`/`CollectionPage`/`SearchResultsPage`, `Article`/`NewsArticle`/`BlogPosting`/`TechArticle`/`ScholarlyArticle`, `Event`, `SoftwareApplication`, `Dataset`, `Recipe`, `LocalBusiness`) with quote-aware prompt-injection inspection and strict anti-false-zero semantics.
  - Added polite same-origin HTTPS auto-twins (`respectRobots: true`) for WordPress REST API (`<link rel="alternate" type="application/json" href=".../wp-json/wp/v2/(posts|pages)/<id>">`) and Gatsby `/page-data/<path>/page-data.json`.
  - Upgraded SSR Framework State Hydrator (`R6` v2) with a linear `O(N)` Next.js App Router RSC Flight scanner (`self.__next_f.push`), a bounded cycle-safe Nuxt 3 `devalue` flat-array dereferencer (`#__NUXT_DATA__`), Angular `#ng-state`, Wix `#wix-viewer-model`, Squarespace `Static.SQUARESPACE_CONTEXT`, Substack `window._preloads`, and homogeneous `records[]` + GFM table extraction.
- **Chromium CDP Hidden-DOM Pruning & Same-Origin JSON XHR Harvesting (`internal/browser/renderer.go`, `internal/crawl/crawl.go`, `internal/crawl/llms_scrape.go`):**
  - Pruned computed-hidden `<body>` subtrees (`display:none`, `visibility:hidden`, `aria-hidden="true"`, `hidden`, and zero-opacity `pointer-events:none` fixed/absolute overlays) in `readDocumentHTML` while preserving `<head>`, JSON-LD/state `<script>` blocks, `<details>` disclosures, open Shadow DOM, and challenge widgets.
  - Added bounded (`<= 6` responses, `<= 256 KiB` each, `<= 512 KiB` total) untainted main-frame same-origin `200 OK` `application/json` XHR/Fetch response harvesting (`capturedJson[]`) distilled by the Hub into sanitized `records[]` and `structured` metadata.
- **Telemetry-Driven Adapter Gap Radar & Offline Manifest Proposer (`hub/src/gap-radar.ts`, `hub/scripts/propose-manifest.mjs`, `hub/src/admin.ts`, `hub/src/index.ts`):**
  - Added `GET /v1/hosts/gaps` and `/admin` Adapter Gap Radar ranking origin hosts by `META` D1 headless browser fallback duration (`auto-render-1`) and non-OK rates, cross-referenced against registered site adapters.
  - Added `npm run adapter:propose -- <https-url>` offline declarative YAML manifest + test fixture generator with DNS-pinned SSRF checks, `robots.txt` verification, and `M2` PSL domain validation.
- **Optional Headless Chromium Third-Party Tracker Blocking (`hub/src/tracker-list.ts`, `hub/src/index.ts`, `hub/portable/portable-server.ts`, `hub/portable/deno-server.ts`, `internal/browser/renderer.go`, `internal/agent/agent.go`):**
  - Outbound network notice: when enabled (default on Cloudflare, Portable Node, and Deno Hubs), the Hub makes a once-daily conditional HTTP `GET` (`If-None-Match` / `If-Modified-Since`, minimum 6-hour retry interval, never during startup) to `https://easylist.to/easylist/easyprivacy.txt` ([EasyPrivacy Licence](https://easylist.to/pages/licence.html)) via the Hub's safe-fetch layer; set `EDGEFETCH_TRACKER_LIST=off` to disable this outbound request completely (`0` requests). Standalone `edgefetch scrape`, `edgefetch mcp`, `edgefetch --mode=hub`, and worker agents never fetch `easylist.to`.
  - Validated `||host^` rules (with bot-challenge/WAF and feature-flag allow-listing) are pushed over `/agent/ws` to browser workers, which abort third-party tracking subresources via CDP `Fetch.failRequest` (`BlockedByClient`), report `metadata.blockedTrackers` on `scrape` and `interact`, honor per-request `blockTrackers: false`, and expose `trackerListVersion` on `list_agents` and owner-only metadata on `/admin`.

### Fixed
- **ATS Parity & Wikipedia Linear ReDoS/URL Hardening (`hub/src/jobs.ts`, `hub/src/scrape.ts`, `hub/src/wikipedia.ts`, `internal/extract/manifests/icims.yaml`):**
  - Added `%20` Ashby board slug support (`isValidAshbySlug`), compact-slug fallback probing and explicit non-`live` `reason` codes in `jobs` `verify`, multi-page Workday CXS pagination (`cursor`/`offset`) preserving page-0 `total` across `offset > 0` pages, Markdown truncation footers on `scrape`, `detected.adapter` reporting, and iCIMS root `/` inner-portal twin resolution rejecting `#icims_content_iframe` wrapper shells.

## [2.7.7] - 2026-11-23

### Security
- **Blind Security Audit Hardening (`EF-BLIND-01`–`06`, `internal/browser/renderer.go`, `internal/politeness/redact.go`, `hub/src/storage.ts`, `hub/src/otel.ts`, `hub/src/scrape-advanced.ts`):**
  - Enforced mandatory post-rotation `Network.requestWillBeSent` `loaderId` proof (`stepRotated` + `needsAsyncLoaderProof`) on retained Chromium sessions in `internal/browser/renderer.go`, eliminating late `pagehide` `{keepalive: true}` header leaks across `referrerPolicy: "no-referrer"`, `referrerPolicy: "origin"` (including root `/` navigations), same-origin `RequestInit.referrer` spoofing, and same-URL re-navigations (`EF-BLIND-01`), and added `--bwsi` plus Optimization Guide / Privacy Sandbox feature disables (`EF-BLIND-06`).
  - Added streaming `DecompressionStream('gzip')` uncompressed byte-length and `SHA-256` verification in `handleAgentArtifactUpload` prior to deduplication or R2 writes and deduplicated `'transient'` uploads cleanly after `'stored'` promotion in `META.artifacts` (`EF-BLIND-02`).
  - Hardened schemeless `user:secret@host` terminator clamping (preserving IPv6 `@[::1]` literals while clamping outer `]`, `{`, `}`, `;`, `\`, `` ` ``, `|`, and UTF-8 `U+0085`/`U+2028`/`U+2029` line breaks) and HTAB-delimited inline auth redaction in Go (`EF-BLIND-03`) and unified `scrubFreeTextUrlsAndSecrets` across `sanitizeErrorMessageForSpan` and `sanitizeSpanAttributes` in Hub OTel (`EF-BLIND-04`).
  - Replaced scalar `activeListIndent` tracking in `computeMarkdownSliceCheckpoints` and `sanitizeMarkdownPageSlice` with a `listIndents` stack so nested-list dedents never invert CommonMark fence state (`EF-BLIND-05`).

### Fixed
- **Live MCP Observability, Jobs, Catalog Currency & Screenshot Artifacts (`hub/src/index.ts`, `hub/src/otel.ts`, `hub/src/jobs.ts`, `hub/src/catalog.ts`, `hub/src/scrape.ts`, `hub/src/mcp.ts`):**
  - Wired `metaDb: env.META` into `handleAgentArtifactUpload` (eliminating unnecessary `r2_head` spans on deduplicated uploads) and preserved caller W3C TraceContext `-00` unsampled flags on data-plane routes.
  - Added `screenshotArtifactId` (`private/<userId>/tmp/sha256/...` R2 storage) on `interact` and `scrape` screenshots while stripping 188K-char inline `screenshotBase64` payloads from MCP `tools/call` text responses so browser screenshots never overflow agent context windows.
  - Switched Shopify currency resolution to probe `/meta.json` (permitted by Shopify `robots.txt`) before `/cart.js` with bounded 256-origin positive/negative caching and `crawl:fetch`-gated lazy currency backfill on stored `catalogId` snapshots.
  - Tightened `jobs` query relevance to word-boundary token matching (so `"Engineer"` no longer matches `"Engineering Manager"`), added `minBaseMode: "overlap"`, promoted Workday board discovery + path-scoped SmartRecruiters search, extracted Lever multi-location NY salary ranges, and capped test runner concurrency via `os.availableParallelism()`.

## [2.7.6] - 2026-11-23

### Security
- **Browser `pagehide`/`keepalive` Unload Header Isolation & Byte-Table URL Query Scan (`P2`, `internal/browser/renderer.go`, `internal/politeness/redact.go`):**
  - Staged next-step `task.Headers` (`pendingStepHeaders`) until `Page.frameNavigated` commits on `mainFrameID`, retained prior `reqLoaderIDs`, and tracked retired `staleStepDocURLs` across `Referer`, `Initiator.URL`, and `Network.requestWillBeSent` `documentURL` so late `pagehide`/`unload` `{keepalive: true}` requests from a previous page can never receive newly bound step headers in live Chromium.
  - Replaced UTF-8 rune-by-rune `strings.IndexAny` query scanning and oversized `strings.Builder.Grow` allocation in `RedactEmbeddedURLs` with a 256-byte stop-table and exact output sizing so 1 MiB query redaction runs in `< 1 ms` even under Go `-fuzz` instrumentation.

## [2.7.5] - 2026-11-23

### Security
- **Fail-Closed Markdown `<` Escaping, Bounded Container Depth & Isolated SHA-256 Artifact Cache (`S1`–`S5`, `SCRAPE_PIPELINE_VERSION = 33`, `hub/src/scrape.ts`, `hub/src/scrape-advanced.ts`, `hub/src/storage.ts`, `internal/extract/sanitize.go`):**
  - Removed the inline-code `<`-restorer (`escapeResidualLtPreservingSafeCodeSpansLinear`) and restored unconditional escaping of every `<` to `&lt;` outside recognized CommonMark fenced code blocks across `sanitizeInlineHtmlInMarkdown`, `finalizeScrapedMarkdown`, `sanitizeFullMarkdownDocumentForArtifact`, and `sanitizeMarkdownPageSlice` (`SCRAPE_PIPELINE_VERSION = 33`), running 512 KiB single-line `` `<a>` `` payloads in linear time.
  - Capped `recognizeAndHardenMarkdownFences` container nesting at `32` (`MAX_MD_CONTAINER_DEPTH`) with O(1) container-flag bitmasks, replaced `.trim()` blank-line checks with strict CommonMark §2.1 ASCII space/tab checks (`0x20`/`0x09`), preserved newline boundaries across truncated unclosed `<script>`/`<style>`/`<textarea>`/`<title>`/`<xmp>`/hidden subtrees/comments before fences with a second fence-hardening pass, aligned CommonMark §2.2 4-column tab-stop fence openers/closers and lazy paragraph-continuation rules across TS and Go, and separated `safeOffset > 0` synthetic slice fence boundaries on contiguous page concatenation.
  - Split `readArtifactPage` sanitized-document caching into a dedicated public LRU pool (`32` entries / `16 MiB`) and isolated per-user private LRU pools (`64` users, `4` entries / `4 MiB` per user, `null` scope when `privateOnly` lacks `userId`), validated by full-document SHA-256 over R2 `arrayBuffer()` bytes.
- **64-Bit-Only Seccomp, Exact Connector IDs, Multi-User OAuth Rotation & Vault v2 AAD (`S6`–`S8`, `U1`–`U2`, `P1`–`P8`, `deploy/seccomp/chromium-sandbox.json`, `hub/src/*`, `hub/portable/*`, `internal/browser/renderer.go`, `internal/extract/*`, `internal/hub/hub.go`):**
  - Removed 32-bit `SCMP_ARCH_X86`, `SCMP_ARCH_X32`, and `SCMP_ARCH_ARM` from `chromium-sandbox.json` (blocking 32-bit `socketcall` bypasses), bound `renderer.go` `frameTainted` resets strictly to committed `Page.frameNavigated` events on `mainFrameID` with a `256`-frame cap, required trailing `/` on all `{host}`/`{origin}` manifest templates, wired `twin.ValidateRedirectTarget` in Go `hub.go`, and enforced non-destructive commerce field/timestamp escaping plus `https:`-only public commerce image URLs.
  - Restricted `/v1/agent` `mcpServers` matching and dispatch strictly to exact connector `id` or `slug`, recursively sanitized connector `structuredContent`, JSON-RPC errors, `discover_mcps`, `list_connected`, `list_tools`, and tool schema descriptions, returned raw `POST /fetch` and `/fetch/batch` strictly to `CALLER_TOKEN`, added `O(1)` `refresh_used` generation-counter replay detection + `6/60s` per-grant refresh rate limits + rotation quota checks (`0005_round10_vault_and_oauth.sql`), bound `v2.` vault HKDF/AAD to `(userId, id, slug, authType, remoteOrigin)` with downgrade-proof `secret_version >= 2`, guarded `admin_disable` atomically against concurrent `owner` promotion, and protected slow-first-byte (`bytesRead > 0`) and veteran keep-alive sockets in `portable-server.ts` / `deno-server.ts`.

### Fixed
- **Live MCP `jobs` Search, Expressive Code Lines & Cold-Isolate D1 Cleanups (`hub/src/jobs.ts`, `hub/src/agent-hub.ts`, `hub/src/scrape.ts`, `internal/extract/extract.go`, `internal/crawl/crawl.go`, `internal/politeness/redact.go`):**
  - Retired legacy `fat_agent_required` error codes in favor of `browser_worker_required` with Home Assistant OS `allow_no_sandbox_browser` guidance, fixed `jobs` `postedWithinDays <= 30` dropping Ashby/Greenhouse results via Serper `tbs=qdr:*` filters, added a 5-minute LRU board/job cache with single-flight coalescing and 4-way concurrency bulkheads (eliminating repeat Ashby board downloads and 6-way parallel `jobs` timeouts), added SmartRecruiters board discovery (`jobs.smartrecruiters.com/{Company}`) and Lever/Greenhouse/JSON-LD pay-transparency extraction, preserved empty lines in Starlight/Expressive Code `<div class="ec-line">` blocks across TS and Go, eliminated cold-isolate D1 `duplicate column name: user_id` OTel spans via `PRAGMA table_info(...)`, and made `update-psl.mjs --check` deterministic offline.

## [2.7.4] - 2026-11-23

### Security
- **CommonMark Fence Hardening, Unconditional Residual `<` Escaping & Linear Link/Paging Guards (`H1`, `H2`, `SCRAPE_PIPELINE_VERSION = 33`, `hub/src/scrape.ts`, `hub/src/scrape-advanced.ts`, `hub/src/storage.ts`, `internal/extract/sanitize.go`):**
  - Hardened full-document Markdown fence recognition in TypeScript (`recognizeAndHardenMarkdownFences`) and updated Go (`SanitizeMarkdown`) while tracking paged artifact slices via `16 KiB`-checkpointed slice fence state (`computeMarkdownSliceCheckpoints` / `sanitizeMarkdownPageSlice`), normalizing `U+2028`, `U+2029`, and `U+0085` upfront, enforcing ordered-list `1.` paragraph-interruption rules (`42.` after prose stays paragraph text), and re-hardening prose after comment/tag/entity stripping (`escapeSynthesizedBlockHazardsInProse`).
  - Escaped every residual `<` to `&lt;` outside recognized CommonMark fenced code blocks (including inside inline backtick code spans) while preserving linked image badges (`[![alt](img)](href)`).
  - Replaced repeated `.includes()` rescans in `isDisallowedMarkdownLinkDestination` with a running `sawDelim` flag + `4,096`-char cap (`H2`), clamped `readArtifactPage` to `SCRAPE_PIPELINE_VERSION = 33` with per-user/public SHA-256 cached `16 KiB`-checkpointed slices, sanitized scraped metadata fields (`title`, `description`), raised `detectPromptInjection` to `8 MiB` with obfuscated-token reconstruction and reduced `.sr-only` UI false positives, stripped trailing dots in `compile-manifests.mjs`, escaped commerce titles/SKUs, and enforced wildcard twin redirect target validation (`ValidateRedirectTarget`).
- **Federated MCP Linear Bounds & `/v1/agent` LLM Connector Isolation (`H3`, `H4`, `hub/src/mcp-federation.ts`, `hub/src/agent-runner.ts`, `hub/src/mcp-vault.ts`, `hub/src/mcp.ts`):**
  - Capped remote MCP content blocks (`<= 64`) and per-block text (`<= 64 KiB`) before linear link/style sanitization (`H3`), and wrapped untrusted MCP outputs in dynamic fence-safe envelopes (`formatFenceSafeUntrustedMcpEnvelope`).
  - Required explicit `mcpServers` allowlists on `/v1/agent` (`preferMcp: true` alone exposes zero connectors), resolved connectors via `vaultStore.getServer` before checking per-run `allowedConnectorIds` (removing bare `.endsWith()` domain matching), gated callable tools on cached `readOnlyHint === true && destructiveHint !== true` unless explicitly allowlisted with `mcp:call` scope, kept remote tool/property names strictly out of the `SYSTEM` message (`H4`), required `mcp:call` on `list_tools`, wired `confirmedAuthOrigin` across probe/start routes, and prefixed new vault/PKCE envelopes (`v2.` / `pkce2.`, `@deprecated Remove in v2.7.5` on `v1.` legacy fallback).
- **Atomic Conditional Multi-User Updates, Founder Recovery & Tenant Quotas (`H5`, `H6`, `hub/src/github-auth.ts`, `hub/src/oauth.ts`, `hub/src/admin.ts`, `hub/src/index.ts`, `hub/migrations/meta/0004_round9_founder_pinning.sql`):**
  - Replaced stale post-`await` user-row upserts across GitHub OAuth sign-in, `@org` re-verification, and token refresh with live re-reads and conditional `UPDATE ... WHERE COALESCE(disabled, 0) = 0 AND COALESCE(session_epoch, 1) = ?` guards so concurrent account disables, deletions, or demotions can never be undone by an in-flight request (`H5`).
  - Evaluated `GITHUB_OWNER_ID` founder identity first on login, added `promoted_by_owner_id` reconciliation (`enforcePinnedFounderOwners`) to demote non-founder-promoted `owner` rows on upgraded databases while enforcing allowlist/`@org` checks on secondary owners (`H6`), replaced global OAuth FIFO eviction with per-user grant caps (`MAX_OAUTH_GRANTS_PER_USER = 64`), isolated non-owner `fetch_url`/`fetch_batch`/`catalog` R2 artifacts under `private/<userId>/`, and enforced per-user `extract` (`4` runs / `16` URLs) and `map` (`4` runs) concurrency quotas.
- **Portable Hub Keep-Alive Eviction, OTel Audit Preservation, Browser Frame-Taint & Seccomp Hardening (`H7`, `H8`, `hub/portable/*`, `hub/src/otel.ts`, `internal/browser/renderer.go`, `deploy/seccomp/chromium-sandbox.json`, `cmd/edgefetch/update.go`, `internal/politeness/redact.go`):**
  - Added established keep-alive socket caps (`16` per IP, `128` global idle) with LRU-idle eviction, `2 MiB` slow-read pipelining backpressure, and a `32 MiB` Deno stream guard (`H7`), plus unsuppressible `security_audit` OTLP export when callers send `traceparent: ...-00`.
  - Replaced `frameCommitted` header fallbacks in `internal/browser/renderer.go` with per-frame `frameTainted` inheritance across all child frames, non-harness navigations (`reload`, `history`, `<form>`, `204`/`205`, downloads), and subresources requiring positive `Origin`/`Referer` same-origin proof (`H8`), blocked `setns`, `clone3` (`ENOSYS`), and `AF_PACKET`/`SOCK_RAW` in `deploy/seccomp/chromium-sandbox.json`, failed closed on unparseable/`dev` SemVer floors in `edgefetch update`, and expanded Go URL redaction and `jobs.ts` ATS slug verification.

### Fixed
- **Live MCP Reliability, Home Assistant OS Browser Opt-In & Tool Polish (`internal/browser`, `internal/crawl`, `addon/`, `hub/src/*`):**
  - Added an opt-in `allow_no_sandbox_browser` (`EDGEFETCH_ALLOW_NO_SANDBOX`) toggle in the Home Assistant add-on configuration (default `false`, fail-closed) to advertise `browser-v1` under HAOS AppArmor confinement, surfaced `warnings` when `renderMode: "auto"` hits a thin SPA without `browser-v1`, persisted `owner` crawl pages immediately so `crawl` never returns empty `data: []` before `IngestWorkflow` completes, retried `map` discovery via container overflow instead of returning `ok: true` when all sources are `not_tried`, returned structured JSON (`retryable: false`) on IP-literal/policy URL rejections, isolated per-item `fetch_batch` invalid URLs while echoing `effectivePauseMs`, separated `scheme_downgrade` redirects from synthetic `403` SSRF redirect blocks, projected lean `catalog` records with `/cart.js` Shopify currency detection and `ok: true, truncated: true` on caller `maxPages`, tightened `find_extractors` category boosts and `search` `via` attribution, and deduplicated animated slot-counter text.

## [2.7.3] - 2026-11-22

### Fixed
- **Deterministic 2-vCPU CI Release-Gate Parity (`hub/test/*`, `.github/workflows/*`, `hub/src/mcp-vault.ts`):** Eliminated a shared-runner wall-clock timing flake in `round8-sanitizer-paging-cpu.test.ts` when `npm test` ran 17 bundles in parallel without `NODE_V8_COVERAGE` on 2-vCPU GitHub Actions runners (blocking the `v2.7.2` tag test gate before signing/publish while preserving strict `8x` `256 KiB -> 2 MiB` linear scaling-ratio assertions), added uninstrumented `npm test` execution to `.github/workflows/ci.yml` alongside V8 coverage for 1:1 release-gate parity, aligned `psl:check` + `build:portable` across `release.yml`, `addon-ghcr.yml`, and `deploy-hub.yml`, bumped `deploy/winget/*.yaml` to `2.7.3`, and extended the legacy `v2.7.0` vault auto-reseal deprecation target to `v2.7.4`.

## [2.7.2] - 2026-11-22

### Security
- **Fail-Closed Markdown & Paged-Slice Sanitization + Single `SCRAPE_PIPELINE_VERSION = 31` (`H1`, `H2`, `H8`, `hub/src/storage.ts`, `hub/src/scrape.ts`, `hub/src/scrape-advanced.ts`, `internal/extract/sanitize.go`):**
  - Replaced paragraph-boundary heuristics with an unconditional fail-closed rule in both TypeScript and Go: outside recognized CommonMark fenced code blocks, every residual `<` is escaped to `&lt;` and every disallowed inline `](...)` link, `[id]: ...` reference definition, HTML `<a href>`/`<img src>` attribute, GFM task-list checkbox (including nested list markers), and bare protocol-relative `//host.tld` linkify target is neutralized — **inline backtick code spans included**.
  - Exported `SCRAPE_PIPELINE_VERSION = 31` from `hub/src/storage.ts` imported across `scrape.ts` and `index.ts`; removed legacy `< 31` derived-Markdown cache fallbacks in `readArtifactPage` and re-sanitized full documents and fence-aware slices (`sanitizeMarkdownPageSlice`) across `read_artifact`, `scrape`, and `interact`.
  - Ported dead-offset memoized WHATWG HTML5 comment stripping (`<!--...-->`, `--!>`, abrupt `<!-->`, `<!--->`) and cached last-backtick indices to Go `SanitizeMarkdown`.
- **Linear $O(N)$ Scanners & Unconditional Prompt-Injection Guard (`H3`, `hub/src/scrape.ts`, `hub/src/scrape-advanced.ts`, `internal/politeness/redact.go`):**
  - Replaced backtracking trailing-whitespace and underscore regexes with linear char-code loops (`trimAsciiWhitespaceLinear`, `.replace(/_+/g, ' ')`), indexed closing HTML tags in a single pass (`closeFirstByTag`/`closeMoreByTag`), and added a zero-allocation `schemelessSpanCache` in Go's `RedactEmbeddedURLs`.
  - Removed all input-class skip gates from `detectPromptInjection` (running `scanSpaced`, `scanWordStream`, and `scanStripped` unconditionally), preserved image `![alt]`, `[ref]: url "title"` titles, and hyphenated pipe-table domains during link unwrapping, scanned hidden CSS/DOM/`<template>`/`<noscript>` subtrees against all `INJECTION_PATTERNS`, and prevented attacker-supplied `[SCRUBBED]` strings from mimicking redaction markers.
- **Multi-User GitHub Auth, Org Revocation, Tenant Cache Isolation & MCP Vault Hardening (`H4`, `H5`, `hub/src/github-auth.ts`, `hub/src/map-crawl.ts`, `hub/src/mcp-vault.ts`, `hub/src/mcp-federation.ts`, `hub/src/agent-runner.ts`):**
  - Removed the `@org` session-revocation bypass in `github-auth.ts`, recorded `admitted_via` / `admitted_org` / `encrypted_gh_token` / `org_verified_at` (`0002_multiuser.sql`), re-verified live GitHub `/user/orgs` membership on token refresh and stale TTL, rejected bare-digit entries in `GITHUB_ALLOWED_USERS` (requiring explicit `id:` or `login:`), and required explicit `GITHUB_OWNER_ID` configuration without auto-deriving owner pins from mutable rows (blocking secondary owners from mutating owner accounts in `admin.ts`).
  - Isolated non-owner `crawl` runs, `redactPii` scrapes, and private PDF OCR temporary blobs strictly out of shared R2/D1 caches, enforced per-user concurrency quotas (`16` `scrape`, `4` `interact`, `4` `agent` -> `429 user_quota_exceeded`), enforced `crawl:read` / `crawl:fetch` OAuth scopes across all `/v1/*` and `/v2/*` routes, and isolated memory-only `catalog` LRU state per `userId`.
  - Enforced `mcp:call` scope on `scrape` MCP routing (`preferMcp`), required explicit connector opt-in on `/v1/agent`, validated remote MCP tool and property names against `SAFE_MCP_IDENTIFIER_RE = /^[A-Za-z0-9_.-]{1,64}$/`, required explicit `confirmedAuthOrigin` (`409 cross_origin_auth_confirmation_required`) when a downstream MCP OAuth Authorization Server origin differs from the connector origin, and auto-resealed legacy `v2.7.0` vault ciphertexts to `v2.7.1+` length-prefixed AAD on first decrypt (`@deprecated Remove in v2.7.4`).
- **Vendored Mozilla PSL, Simplified Manifest & Browser Tab-Taint Rules (`H7`, `hub/scripts/compile-manifests.mjs`, `hub/scripts/update-psl.mjs`, `internal/extract`, `internal/browser/renderer.go`):**
  - Vendored Mozilla's `public_suffix_list.dat` (`npm run psl:check`) across TypeScript (`hub/src/psl.ts`) and Go (`internal/extract/psl.go`), enforcing exact-domain uniqueness across all `56` declarative YAML manifests, allowlisted wildcards only, same-registrable-domain `twin.fetchUrl` targets (plus a frozen 5-pair public-archive map), redirect-target domain verification on TS twins, a strict `shopify | woocommerce` `catalog.platform` allowlist in `commerce-engine.ts`, and full manifest validation at startup in Go (`ValidateDeclarativeManifests`).
  - Simplified headless Chromium custom-header isolation in `internal/browser/renderer.go` to an auditable tab-taint invariant (`sawUninjectedSubdoc` + `redirectedCrossOrigin`, cleared only on explicit harness navigation, plus `Sec-Fetch-Site == "same-origin"`), shipped a structured architecture-gated `deploy/seccomp/chromium-sandbox.json` profile, and removed `EDGEFETCH_ALLOW_NO_SANDBOX=1` from `.github/workflows/ci.yml`.
- **Portable Hub Pre-Header Eviction, In-Process OTLP Gate, Anti-Pinning Collector, Jobs, Robots & OpenAPI (`H6`, `hub/portable/*`, `hub/src/otel.ts`, `telemetry/`, `hub/src/jobs.ts`, `hub/src/overflow.ts`):**
  - Replaced `x-ef-verified-auth` header checks with an in-process `WeakSet<Request>` (`markRequestVerifiedInProcess`), updated `portable-server.ts` global pre-header eviction to evict aged (`>= 250 ms`) stalled sockets first before falling back to the heaviest other multi-socket IP bucket (raising `MAX_PREHEADER_SOCKETS_PER_IP` to `32` with `>= 50 ms` shared-NAT squatter eviction and reserved public-discovery headroom), removed hardcoded `EDGEFETCH_PUBLIC_ORIGIN` from `fly.toml`, and added hourly per-IP/subnet fingerprint budgets + a 5-minute freshness tier in `telemetry/`.
  - Rebuilt `matchesAllowedCompanyOrDomain` in `jobs.ts` around dual domain/ATS-slug + subsidiary display-name provenance, implemented `1` polite `200 ms` retry on `502/503/504` primary fetches, treated `/robots.txt` redirects to DNS-failing hosts as `unreachable: true` across Go & TS with a shared cross-language `robots-parity-corpus.json` suite, bumped `deploy/winget/*.yaml` to `2.7.2`, and added an OpenAPI `3.1.0` contract validator (`42` paths).

### Changed
- **Home Assistant Add-on Clean Cutover (`addon/`, `slug: "edgefetch"`):** Renamed `edgefetch_fat/` to `addon/`, simplified the add-on slug to `edgefetch` (`ghcr.io/bartrumb/edgefetch-addon-{arch}`), updated the AppArmor profile (`profile edgefetch`), and removed legacy `"fat"` terminology across Go/Hub messages, OpenAPI schemas, and CI workflows while retaining backward-compatible AppArmor label detection and wire error codes.
- **Zero Default Phone-Home in `edgefetch mcp` (`cmd/edgefetch/cli.go`, `cmd/edgefetch/update.go`):** Made the 24h background GitHub release check in `edgefetch mcp` strictly opt-in behind `EDGEFETCH_CHECK_UPDATES=1` (default `OFF`, honoring `EDGEFETCH_DISABLE_UPDATE_CHECK=1` and `DO_NOT_TRACK=1`), while keeping on-demand Ed25519-verified `edgefetch update` and `edgefetch update --check` available anytime.

### Fixed
- **CI Runner Pinning & GitHub `release` Environment Gate (`.github/workflows/*`):** Pinned CI, release, deploy, and GHCR workflow runners to `ubuntu-24.04` and configured required-reviewer protection (`can_admins_bypass: false`) alongside the `v*` tag policy on the GitHub `release` environment.

## [2.7.1] - 2026-11-22

### Security
- **Round 7 Multi-User, GitHub OAuth & Shared Cache Hardening (`H1`, `H2`, `H4`–`H6`, `hub/migrations/meta/0003_round7_multiuser_hardening.sql`):**
  - **Session revocation & numeric GitHub ID pinning (`H1`, `H5`):** Added `session_epoch` and `disabled` columns to `users` with live Durable Object / D1 verification on every authenticated request, pinned founder/owner identity to immutable numeric `github_id` (preventing GitHub handle-rename takeover), enforced `__Host-` cookie prefixes on HTTPS origins, and immediately invalidated OAuth grants and sessions when an account is disabled or de-allowlisted.
  - **End-to-end tenant & shared-cache isolation (`H4`, `H6`):** Enforced `visibility: "private"` (`Cache-Control: private, no-store`, zero shared R2/D1 cache reads or writes) whenever a scrape carries custom headers, cookies, auth, `preferMcp`, or a non-owner tenant, and enforced strict `user_id` ownership across `crawl`, `batch/scrape`, `catalog`, and `/v1/hosts`.
- **MCP Vault, Downstream OAuth & Federated Tool Safety (`H2`, `H3`, `hub/src/mcp-vault.ts`, `hub/src/mcp-federation.ts`, `hub/src/mcp.ts`):**
  - Bound downstream MCP OAuth 2.1 `resource` and `iss` origins strictly to the registered connector origin, walked remote MCP JSON Schemas through a `16 KiB` depth-bounded structural allowlist before exposing them to LLMs, enforced explicit `mcp:call` OAuth scope on `query_mcp` (`action: "call_tool"`) and `POST /v1/mcp/query`, gated keyless unauthenticated auto-routing strictly on `readOnlyHint: true`, and hardened `llm.ts` redirect/origin checks.
- **Markdown Sanitizer, Linear Prompt-Injection Scanner & Declarative Adapter Guards (`H7`, `SCRAPE_PIPELINE_VERSION = 31`):**
  - Closed CommonMark/GFM code-fence, reference-link, HTML entity, and inline-backtick smuggling vectors across TypeScript (`hub/src/scrape.ts`) and Go (`internal/extract/sanitize.go`), and hardened the $O(N)$ prompt-injection scanner across Markdown and HTML evasion variants (stripping Khmer, Braille blank, musical format, variation selector, and NEL/bidi smuggling runes without input-class skip gates).
  - Enforced Public Suffix List (PSL) wildcard bounds and cross-manifest domain-collision rejection in `hub/scripts/compile-manifests.mjs`, deterministic sorted + lazy `itemVars` evaluation in Go & TS, strict public `https://` feed links, and schema-driven linear-time fuzz testing in `npm run adapter:test`.
- **Portable/Deno Hub Socket Headroom & Zero-Hostname Telemetry Hardening (`H8`, `H9`, `hub/portable/*`, `telemetry/`):**
  - Reserved dedicated loopback socket headroom with silent-socket idle eviction in `portable-server.ts` (`H8`), added single-DNS-resolution IP-pinned SSRF validation in `deno-server.ts` / `safe-fetch.ts` and cryptographic slot tokens, gated OTLP trace export strictly behind authenticated callers (`H9`), honored `DO_NOT_TRACK` in `/admin` Console UI, scrubbed SemVer `+buildmetadata` hostnames/slugs from opt-in dev error telemetry, and hardened the standalone `telemetry/` collector with `/48` + `/64` IPv6 rate-limiting and `count = 1` eviction indexing (`0002_eviction_idx.sql`).
- **Go Browser Sandbox, Windows Handle/Job Isolation, Politeness & Supply-Chain CI (`internal/browser`, `internal/politeness`, `cmd/edgefetch`, `.github/workflows/*`):**
  - Restricted `Fetch.requestPaused` bound-frame fallback strictly to non-Document subresources (`!isDocReq`) with `Page.frameDetached` tracking, scoped Windows Chromium handle inheritance via `STARTUPINFOEXW` `PROC_THREAD_ATTRIBUTE_HANDLE_LIST` + `CREATE_SUSPENDED` kill-on-close Job Object attachment, disabled Chromium Cast/mDNS (`:8009`), gated Linux `--no-sandbox` fail-closed behind `EDGEFETCH_ALLOW_NO_SANDBOX=1` while shipping `deploy/seccomp/chromium-sandbox.json`, hardened Go/TS `robots.txt` ASCII + ZWSP handling with a `10s` tarpit cap, added `edgefetch update` downgrade refusal (`--allow-downgrade`) + Windows `.old` crash recovery, and gated `release.yml` + `addon-ghcr.yml` on full test suites with Ed25519-signed `release-manifest.json` tag+commit+SHA-256 verification in `upstream-sync.yml` and `.github/`/`keys/` protection in `vouch.yml`.

### Fixed
- **Live MCP Audit Functional, Extraction & Tool-Surface Fixes (`internal/browser`, `internal/classify`, `hub/src/*`):**
  - **`interact` form submission, navigation awaiting & paging:** Mapped CDP virtual key codes (`Enter` `vk=13`, `text="\r"` + buttonless `<form>` `requestSubmit()` fallback), awaited triggered navigations (`Page.frameStartedLoading` / `Page.loadEventFired` + SSRF/`robots.txt` validation), added per-action `urlChanged` / `domChanged` / `no_effect` diagnostics, and added `maxChars` + `offset` + `remainingChars` paging metadata across `scrape` and `interact`.
  - **Distinct `dns_not_found` & error metadata:** Separated non-retryable DNS `NXDOMAIN` (`dns_not_found`) from transient `robots_unreachable` while scrubbing internal `:53` resolver socket addresses, separated HTTP `404` (`not_found`) from `410` (`gone`), surfaced structured `blocked: { reason: "ssrf", retryable: false }` on non-public/metadata targets, and standardized `artifact_not_found` (`404`) across `read_artifact`.
  - **Options-keyed scrape cache, `CrawlWorkflow` & extraction fidelity:** Keyed R2 scrape caches by output-affecting options (`onlyMainContent`, `renderMode`, `formats`, `includeTags`, `excludeTags`, `mobile`, `location`) with full response-shape fields (`wordCount`, `favicon`, `contentType`, `rendered`) and strict `H4` tenant/credential isolation, bound `CrawlWorkflow` (`CRAWL`) in production `wrangler.toml`, skipped Chromium `browser-auto` on scriptless static HTML while rescuing `<header><h1>`, stripped MediaWiki `.mw-editsection` chrome and RFC `¶` pilcrows, hardened heuristic JSON-schema extraction (`null` instead of hallucinated nav links), deduplicated `extract` `rawContent` / `search_collection` `snippet` with zero-match (`noRelevantMatch: true`) and real BM25 scores, and polished the `17` MCP tool schemas (`listChanged: true`, plain-English descriptions, `ToolSearch` batch-loading guidance, deduplicated `search` properties).

## [2.7.0] - 2026-11-22

### Added
- **Sign in with GitHub & Multi-User Tenant Isolation (`hub/src/github-auth.ts`, `hub/src/oauth.ts`, `hub/migrations/meta/0002_multiuser.sql`):**
  - Added standards-compliant GitHub OAuth 2.1 + PKCE (`S256`) login (`GET /admin/auth/github`, `GET /admin/auth/github/callback`, and `/oauth/authorize` consent flow) powered by `oauth4webapi@3.8.9` and `jose@6.2.18` (`HS256` `jti`-revocable `HttpOnly; SameSite=Lax` session cookies via `SESSION_SECRET`), while preserving zero-config headless `CALLER_TOKEN` (`owner`) compatibility.
  - Added `invite_only` (default, `GITHUB_ALLOWED_USERS` + `GITHUB_OWNER_LOGIN` / first-user owner bootstrap) and `open` (`SIGNUP_MODE=open`) onboarding modes with `owner` vs `member` RBAC (`POST /admin/api/users/role` and fleet/telemetry mutations strictly `owner`-only).
  - Enforced strict end-to-end `user_id` isolation across OAuth 2.1 grants, `visibility: "private"` R2 scrape caches (`cache:private-r2`), private R2 artifacts, `private:<userId>:<collectionId>` D1/SQLite `FTS5` search collections, `/v1/agent` runs/traces/threads, and retained `interact` browser session HMACs.
- **Dual-Source MCP Registry Discovery & Per-User `AES-256-GCM` Connector Vault (`hub/src/mcp-registry.ts`, `hub/src/mcp-vault.ts`, `hub/src/admin.ts`):**
  - Added live MCP discovery (`GET /v1/mcp/registry`, `/admin/api/mcp/registry`, and MCP `discover_mcps` tool) fusing Official MCP Registry (`registry.modelcontextprotocol.io/v0/servers`) and Glama MCP Directory (`glama.ai/api/mcp/v1/servers`) results with TTL caching, graceful partial-source fallback, SSRF URL filtering, prompt-injection scrubbing, and automatic domain/header inference.
  - Added a per-user `AES-256-GCM` credential vault (`user_mcp_servers` + `mcp_oauth_states` in SQLite/Durable Object storage) deriving unique per-user, per-origin keys via WebCrypto `HKDF-SHA256` (`VAULT_MASTER_KEY`, 96-bit random IV, `AAD = "${userId}|${remoteOrigin}"`, write-only secret storage) plus 1-click downstream OAuth 2.1 + PKCE (`RFC 9728` / `RFC 8414` + Dynamic Client Registration + automatic `refresh_token` rotation) and interactive **MCP Registry & Encrypted Connectors** UI in `/admin`.
- **Federated Agent-to-Agent MCP Routing (`hub/src/mcp-federation.ts`, `hub/src/agent-runner.ts`, `hub/src/mcp.ts`):**
  - Added federated `query_mcp` (`list_connected`, `list_tools`, `call_tool`) and `POST /v1/mcp/query` over Streamable HTTP JSON-RPC and SSE (`text/event-stream`), expanding EdgeFetch's canonical MCP surface to `17` tools with zero prompt-schema bloat.
  - Added Tier-1 MCP-First Domain Routing in `POST /v1/agent` (both BYO-LLM and deterministic zero-LLM modes) and `POST /v1/scrape` (`useConnectedMcp`), automatically invoking a user's authenticated official MCP connector for matching domains before falling back to keyless YAML adapters or HTML scraping, sanitizing remote MCP outputs (`stripInvisibleSmugglingChars` + `detectPromptInjection`), and enforcing `visibility: "private"` (`Cache-Control: private, no-store`, zero shared cache writes).
- **Universal Ed25519 Self-Updater & Fork Auto-Sync (`cmd/edgefetch/update.go`, `hub/src/update-check.ts`, `.github/workflows/upstream-sync.yml`):**
  - Added `edgefetch update` (`--check`, `--yes`) for Linux, macOS, and Windows binaries: verifies the GitHub release tag, downloads `checksums.txt` + `checksums.txt.sig`, verifies the raw Ed25519 signature against the compiled-in owner public key (`SPKI SHA-256: 2ed9e6f815d727738d51bc48c176f2b63d5176c92975f52943fefcf0afe03272`) BEFORE unpacking, verifies the archive SHA-256 digest, and atomically swaps the executable in place.
  - Added non-blocking 24h-cached background update notices in `edgefetch mcp` (`stderr` only, honoring `EDGEFETCH_DISABLE_UPDATE_CHECK=1`), a 1h-cached owner-only `/admin` version & outdated-worker status pill, scheduled fork upstream sync (`.github/workflows/upstream-sync.yml`), and safe `wrangler d1 migrations apply` steps in `.github/workflows/deploy-hub.yml`.
- **Strictly Opt-In, Zero-PII OTLP Structural Error Telemetry (`hub/src/dev-telemetry.ts`, `internal/otel/dev_telemetry.go`, `telemetry/`):**
  - Added default-`OFF` (`0` unattended network calls; `DO_NOT_TRACK=1` hard disable override) structural error telemetry across TypeScript Hubs (`EDGEFETCH_DEV_TELEMETRY=1` or owner-only `/admin` toggle) and Go binaries (`EDGEFETCH_DEV_TELEMETRY=1`), scrubbing `ERROR` spans down to an 11-key structural allowlist (`schemaVersion`, `version`, `runtime`, `os`, `arch`, `mode`, `spanName`, `adapterId`, `wafVendor`, `httpStatus`, `errorClass`) with zero URLs, zero hostnames, zero paths, zero content, and zero secrets.
  - Added standalone Cloudflare Collector Worker (`telemetry/src/index.ts` + `telemetry/migrations/0001_errors.sql`) enforcing an `8 KiB` body cap, IPv6 `/64` token-bucket rate limiting (`30 req/min`), `400` rejection of any payload containing `://` or unexpected keys, SHA-256 fingerprint deduplication in D1, and `TELEMETRY_ADMIN_TOKEN`-authenticated `GET /v1/dev-errors/summary`.

## [2.6.3] - 2026-11-21

### Security
- **Round 6 Security Closure (`R6-H1`..`R6-H6`, `R6-M1`..`R6-M12`, `SCRAPE_PIPELINE_VERSION = 30`):**
  - **Markdown & `/v1/extract` sanitizer closure (`R6-H1`, `R6-H2`, `R6-H3`):** Hardened `splitMarkdownByCodeFences` against indented (`> 3` spaces) and list-nested code-fence state smuggling (`R6-H1`), applied full Markdown/HTML/dangerous-URI sanitization after JSON-LD/meta rescue paths in `/v1/extract` (`R6-H2`), and inserted safe delimiter spacing before inline backticks immediately following bare GFM autolinks (`R6-H3`).
  - **Portable/Deno Hub raw TCP caps & proxy trust (`R6-H4`):** Enforced per-IP raw TCP and pre-header idle socket caps (`destroy()` on `429` before body reads), isolated `/health` and `/readyz` liveness probes, enforced malformed `Host` `400` + full security headers on Deno, and set explicit `EDGEFETCH_TRUST_PROXY` in cloud reverse-proxy blueprints.
  - **Single-compiler YAML IR, host-claim bounds & Go sanitizer (`R6-H5`, `R6-M2`, `R6-M6`..`R6-M8`):** Compiled all YAML manifests through a single checked compiler (`hub/scripts/compile-manifests.mjs`) rejecting anchors (`&`), aliases (`*`), merge keys (`<<`), explicit tags (`!`), non-ASCII keys, and broad TLD wildcards (`*.com`), verified exact case-sensitive ASCII struct keys in Go (`DisallowUnknownFields`), blocked cross-domain twin redirects, and added linear $O(N)$ `SanitizeScrapedMarkdown` / `SanitizeScrapedMeta` in Go.
  - **Ed25519 release-signing key rotation & tag-gated isolation (`R6-H6`, `R5-M7`):** Rotated the owner Ed25519 release-signing keypair (`SPKI SHA-256: 2ed9e6f815d727738d51bc48c176f2b63d5176c92975f52943fefcf0afe03272`), sealed `RELEASE_SIGNING_PRIVATE_KEY` exclusively inside the tag-gated `release` GitHub Actions environment, and enforced zero-bypass (`can_admins_bypass: false`) immutable `v*` tag rulesets.
  - **Zero-TCP direct pipe CDP, initiator-proven headers & runtime bounds (`R6-M1`, `R6-M3`, `R6-M9`..`R6-M12`):** Enabled zero-TCP direct OS pipe CDP transport across Linux, macOS, and Windows (`0` listening Chromium ports), required top-level document initiator provenance before attaching caller headers in `Fetch.requestPaused`, added bounded $O(N)$ CSS selector memoization (`ChainMemo` + depth/visit caps) in `parseHtmlDoc`, added an LRU cache + bounded-repetition guard around linear `re2js` NFA compilation, capped `catalog` `variantHashes` inside the `32 MiB` global LRU with a `120s` wall-clock ceiling and `<= 2` gunzip semaphore, and tightened TypeScript-Go `robots.txt` + `Content-Signal` alignment.

### Added
- **Declarative YAML Site Adapters (`internal/extract/manifests/*.yaml`, `compiled.json`):**
  - Converted remaining TypeScript provider files into `#`-commented, `MIT`-licensed declarative `.yaml` manifests (`56` manifests across 7 categories, `0` `.ts` files under `providers/`) compiled into `internal/extract/manifests/compiled.json` (`//go:embed`) with reusable storefront normalization in `hub/src/extractors/commerce-engine.ts`.
- **OpenAPI `3.1.0` Specification (`GET /openapi.json`, `docs/openapi.json`):**
  - Added unauthenticated `GET /openapi.json` (`application/json` and `application/openapi+json` content negotiation, strict `Host`/`Origin` sanitization) across Cloudflare Worker, Node.js Portable Hub, Deno Deploy, and pure-Go `--mode=hub`, sharing canonical JSON Schema 2020-12 definitions directly with `MCP_TOOL_SCHEMAS` (`15` tools) and guarded by automated `/v1/*` route contract tests.
- **Full-Stack OpenTelemetry (`OTLP/HTTP` + W3C `traceparent`) & E2E Audit Matrix:**
  - Wired request-scoped `AsyncLocalStorage` `RequestTracer` (`x-trace-id` + `traceparent` headers, `edgefetch.adapter_id` tags, zero-secret span attribute scrubbing) across Cloudflare/Node/Deno Hubs, Go `--mode=hub` / `--mode=mcp` / Chromium CDP renderer, and the official TypeScript (`sdk/ts`) & Python (`sdk/py`) `EdgeFetchClient` SDKs (`traceparent` + `lastTraceId`), backed by Miniflare `workerd`, Deno `v2.2.4`, cross-process OTLP + RFC 9421, and opaque-box E2E suites.
  - Automated Official MCP Registry (`registry.modelcontextprotocol.io`) `server.json` validation and GitHub OIDC publishing in `.github/workflows/release.yml`.

### Changed
- **Licensing & Governance Clarity (`LICENSE`, `hub/LICENSE`, `CONTRIBUTING.md`, `docs/ADAPTERS.md`):**
  - Unified documentation around *"open-source worker, SDKs, and adapters (`MIT`), fair-source hub (`FSL-1.1`, `MIT` after two years)"*, `Inbound = MIT + DCO` (`git commit -s`), and explicit `EdgeFetch™` trademark notice.

## [2.6.2] - 2026-11-21

### Security
- **Round 5 Hub, Catalog, Sanitizer & Portable Closure (`R5-H1`..`R5-H4`, `R5-M1`..`R5-M5`, `SCRAPE_PIPELINE_VERSION = 29`):**
  - **Bounded `catalog` memory, concurrency & pacing (`R5-H1`, `R5-M4`):** Wired `maxBytes: 16_777_216` through Hub fetch wrappers, enforced a `16 MiB` per-run in-memory retention cap (`32 MiB` global LRU across 8 runs, streaming full NDJSON to R2), capped concurrent async runs at `2` per caller, and bounded per-run pacing sleep budgets.
  - **Linear Shopify image deduplication & code-fence headers (`R5-H2`, `R5-H3`):** Replaced quadratic `allImageUrls.includes(u)` in `normalizeShopifyProductRecord` with a `Set` (`<= 250` images/product) and capped code-fence info-string header cleaning at `512` chars (`hub/src/extractors/providers/commerce-social/shopify.ts`, `hub/src/scrape.ts`).
  - **Multi-line CommonMark code-span, list-indented fence & residual `javascript:` sanitization (`R5-H4`, `R5-M2`, `R5-M3`):** Tracked cross-line unmatched backtick runs (`computeTickPoisonedLines`), closed indented fences on dedent in `splitMarkdownByCodeFences`, stripped residual nested-bracket/blockquote-reference `javascript:` destinations, stripped entry NUL bytes before sentinel stashing, and sanitized twin Markdown stored via `/v1/extract`.
  - **Google RE2 Thompson NFA regex engine + per-IP Portable Hub slot cap (`R5-M1`, `R5-M5`):** Swapped `compileSafeUserRegex` execution onto `re2js` (plus rejecting optional groups before `$` like `(a*aaa*)?$`), replaced hand-rolled RFC 6455 frame parsing with `ws`, and added per-IP in-flight request slot limits + `100 Continue` / `Content-Length` / `Host` hardening in `hub/portable/*`.
- **Round 5 Go Renderer, Crawler & CI Hardening (`R5-M6`..`R5-M8` + Lows):**
  - **Zero-TCP `--remote-debugging-pipe` Chromium & `302` header stripping (`R5-M6`):** Launched Linux/macOS Chromium over inherited OS pipes (`--remote-debugging-pipe`, `0` listening TCP sockets on Chromium, `0700` `userDataDir`), updated `initialOrigin` on resumed `navigate` actions, stripped custom caller headers after cross-origin `302` redirects, tightened `:fatal:` sandbox failure classification, and logged `browser_sandbox_fallback` warnings.
  - **Non-blocking session reconnect, quoted URL scrubbing & exact `1 MiB` `/robots.txt`:** Hoisted `dispatchCh` into `agent.Run` so WebSocket reconnects never block on slow in-flight jobs, scrubbed `strconv.Quote`'d URLs containing spaces/backslashes in `RedactEmbeddedURLs`, read `RobotsMaxBytes + 1` so exact-`1 MiB` `/robots.txt` files retain their final rule, and enforced a single `5s` non-retrying `/robots.txt` tarpit ceiling.
  - **Enforced Vouch + DCO ruleset & `release` environment gates (`R5-M7`, `R5-M8`):** Switched `vouch.yml` to safe `pull_request_target` (`permissions: contents: read`, zero untrusted code execution), added `Verify Vouched Contributor & DCO Sign-Off` to `main`'s required status checks, and gated release container tag jobs on `environment: release`.

### Added
- **Shared Go + TypeScript Declarative YAML Site Adapters (`internal/extract/manifests/*.yaml`, `internal/extract/yaml_subset.go`, `hub/src/extractors/declarative.ts`):**
  - Converted 10 pure API-twin site adapters (`rubygems`, `packagist`, `hex-pm`, `dev-to`, `huggingface`, `lobsters`, `doi-crossref`, `usaspending`, `polymarket`, `openrouter`) into `#`-commented YAML manifests (`maxAliasCount: 0` / `&` and `*` alias-bomb rejection).
  - Embedded `manifests/*.yaml` into `edgefetch --mode=hub` via `//go:embed` (`0` Go dependencies added) and wired `ResolveDeclarativeTwin`, `GET /v1/extractors`, and MCP `find_extractors` into `internal/hub/hub.go` so the standalone pure-Go Hub natively runs site adapters with zero TypeScript runtime.
- **Adapter Authoring Workbench & CSS-Selector HTML Engine (`hub/src/extractors/html-doc.ts`, `hub/scripts/test-adapter.mjs`, `hub/scripts/new-adapter.mjs`):**
  - Added `parseHtmlDoc()` (`htmlparser2` WHATWG HTML5 DOM + linear CSS selectors: `select`, `first`, `text`, `html`, `attr`, `dlMap`, `tableRows`) and `compileLinearRegex()` (`re2js`), refactoring `icims` and `openfoodfacts`.
  - Added `npm run adapter:test [<id>] [<https://url>] [--record]` for `robots.txt`-checked live previews, fixture recording, and linear-time bulkhead fuzz testing, plus `.yaml`-by-default scaffolding in `npm run adapter:new`.

### Changed
- **Open-Source Worker & Adapters / Fair-Source Hub Licensing (`LICENSE`, `hub/src/extractors/LICENSE`, `hub/LICENSE`):** Kept the Go worker, CLI, `stdio` MCP, SDKs, and **all** site adapters (`cmd/`, `internal/`, `sdk/`, `extensions/`, `internal/extract/manifests/`, `hub/src/extractors/`) open source under `MIT`, while licensing the rest of the Hub coordinator plane (`hub/`) as fair source under `FSL-1.1-MIT` (free to self-host personally or internally; prohibits competing third-party hosted SaaS; converts to `MIT` after two years). Inbound contributions remain `MIT` + DCO (`git commit -s`), with explicit `EdgeFetch™` trademark notice in `README.md`.

## [2.6.1] - 2026-11-21

### Security
- **Eliminated residual superlinear scanner & regex paths (`R4-H1`, `R4-H2`, `R4-H3`):**
  - Cached monotonic `nextNameBoundary` offsets inside `tryParseTagAt` (`hub/src/safe-input.ts`) so repeated `<x` pseudo-tags finish in linear $O(N)$ time (`< 5 ms` at 16K chars).
  - Anchored HTML attribute scanning with a `64 KiB` tag cap (`parseTagAttributes`), eliminated V8 ConsString rope flattening in `sanitizeAndResolveMarkdownProseLinksLinear`, cached `>` offsets per line in `extractMarkdownLinksAndImages`, and fixed an unanchored `.myshopify.com` detector pattern (`hub/src/scrape.ts`, `hub/src/extractors/providers/commerce-social/shopify.ts`).
  - Hardened `compileSafeUserRegex` (`hub/src/safe-input.ts`) so non-terminal optional/branch groups containing unbounded quantifiers (e.g. `a*(b)?aa*(b)?aa*$`) cannot reset ambiguity tracking unless followed by a disjoint mandatory barrier or true pattern end.
- **Markdown sanitization & inline-code stash preservation (`R4-M6`, `R4-M7`):**
  - Honored CommonMark backslash-escaped backticks (`\``) during inline code-span scanning so `` \`<img src=x onerror=...>` `` cannot smuggle raw HTML past tag stripping.
  - Hardened `hasDangerousUriScheme` against entity-encoded schemes (`javascript&colon;...`, numeric entities, and undecoded `&...;` before `/`/`?`/`#`) and stripped dangerous URI schemes on multi-line `[label\nlabel2](...)` links (`hub/src/scrape.ts`).
  - Preserved internal `\u0000EF...\u0000` inline-code stash sentinels across NUL-stripping passes (`hub/src/safe-input.ts`) so inline backtick spans survive `<svg>` removal (`SCRAPE_PIPELINE_VERSION = 28`).
- **Go worker, Chromium header scope, Portable Hub & Vouch Gate hardening (`R4-M*`, `D-L1`..`D-L4`):**
  - Scoped CDP `Fetch.requestPaused` caller headers to exact `(scheme, canonicalHost, effectivePort)`, restricted Linux `--no-sandbox` fallback strictly to Chromium sandbox-init diagnostics (`isSandboxStartupFailure`), bounded detached `/robots.txt` contexts + partial `1 MiB` trailing lines, and drained `runSession` worker goroutines unconditionally (`internal/browser`, `internal/crawl`, `internal/agent`, `internal/politeness`).
  - Hardened Portable Node/Deno Hub against `Host` header overrides in `safe-fetch.ts`, `1xx` response loops, unbounded origin streams (`32 MiB`), slowloris `POST` drips (`requestTimeout = 30s`), unmasked RFC 6455 client WebSocket frames (`1002`), and unvalidated `X-Forwarded-Host` issuer spoofing (`hub/portable/*`).
  - Fixed `.github/workflows/vouch.yml` to read `.github/VOUCHED.td` from `${BASE_SHA}` (preventing self-vouching in PR branches) and check DCO `Signed-off-by:` trailers across every non-merge commit in a multi-commit PR.
  - Removed destructive global `deduplicateClonedProseParagraphs` (`D-M1`, keeping scoped DOM carousel-clone class stripping), capped `salvageAshbyBoardFromTruncatedJson` at `5,000` jobs + verify concurrency `2` (`D-L1`), required `status === 200` on truncated ATS formatters (`D-L2`), restored `1h` OAuth access TTL alongside `90d` refresh TTL (`D-L3`), aligned MCP `capabilities.tools` (`D-L4`), and escaped `/admin` inline `<script>` backslashes/newlines.

### Fixed
- **ATS `jobs` search precision, Workday domain discovery & `similarOpenRoles` ranking (`hub/src/jobs.ts`, `hub/src/mcp.ts`):**
  - Replaced any-token `query` matching with phrase-first (`matchedOn: "phrase"`) and all-tokens (`matchedOn: "all_tokens"`) relevance filtering, ranking exact phrase matches first.
  - Added `minBaseMode: "floor" | "ceiling"` (default `"floor"`, checking `pay.min >= minBase`) and `strictPay` (default `false`, surfacing unlisted-pay roles with `payUnknown: true` and `payUnknownCount`).
  - Separated geographic `locations` filters from `"Remote"` workplace eligibility so `locations: ["United States", "Remote"]` enforces US geography instead of matching worldwide remote postings.
  - Added Workday CXS tenant/site probes (`wd5`/`wd1`) and search-assisted ATS discovery to `domains`, reported explicit `boardStatus: "not_found"` + `tried` when a domain has no ATS board, prevented cross-company bleed when `domains` or `company` is set, made `includePublicFeeds` strictly opt-in (`default: false`) with `sourcesUsed` telemetry, and restricted `verify` `similarOpenRoles` to distinctive title-token matches.

## [2.6.0] - 2026-11-20

### Added
- **Full-store `catalog` sync (`POST /v1/catalog` & MCP `catalog` tool):** Polite (`>= 2s` + jitter) whole-catalog pagination for Shopify (`/products.json` + custom-domain `.js` inventory enrichment) and WooCommerce Store API (`/wp-json/wc/store/v1/products`), NDJSON R2 snapshot streaming, `shrink` projection, `sinceArtifactId` diffing, and UCP `robots.txt` discovery (`SCRAPE_PIPELINE_VERSION = 26`..`27`).
- **ATS `jobs` reliability, `verify` mode & 16 MiB board support:** Added batch job-liveness `mode: "verify"` (`live`, `closed` + `similarOpenRoles`, `board_gone`, `unknown`), domain-to-ATS auto-discovery, `iCIMS` (`?ss=1&in_iframe=1`) and Workday (`onsite` + `?offset=` paging) enhancements, `16 MiB` Ashby board support with linear truncated-JSON salvaging, and Go `KindText` `Accept` allowlist alignment.
- **RFC 9309 full compliance, 3-strikes `429` backoff & 64 KiB linear framework detection:** Added 5-hop `/robots.txt` redirect handling, `Cache-Control: max-age` clamping (`[60s, 24h]`), `robots_unreachable` classification, `ROBOTS_BYPASS_HOSTS` operator override, 3-attempt adaptive `429` backoff, `detectSiteFrameworkLinear`, Inertia `data-page` SSR hydration unlock, fault-isolated `runAdapterSyncInBulkhead`, Chromium native OS sandbox probing, 4-way multi-domain agent concurrency, and `.github/VOUCHED.td` contributor gate.

### Security
- **Round 3 security re-audit fixes (`R3-H1`..`R3-H3`, `R3-M1`..`R3-M10`):** Replaced quadratic HTML/Markdown/provider regexes with linear scanners, prevented split-tag `<im<form></form>g>` reassembly, rejected stacked quantifiers in `compileSafeUserRegex`, pinned dial-time DNS resolutions in `safe-fetch.ts`, sanitized `origin-markdown` HTML/WAF/prompt-injection vectors, scoped CDP custom headers via `Fetch.requestPaused` + `taintedByHeaders` browser recycling, pinned `O_NOFOLLOW` descriptor `fchmod`/`fchown` in `internal/priv`, and tag-locked GitHub `release` environment secrets (`v*`).

## [2.5.5] - 2026-11-20

### Added
- **Agentic Web Standards (`G1`–`G3`):**
  - **Markdown for Agents (`G1`):** Page and default scrape requests negotiate `Accept: text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, */*;q=0.7` so origins with Cloudflare Markdown for Agents enabled return Markdown directly (`contentSource: "origin-markdown"`), skipping HTML tag stripping while preserving BM25 passage reranking and optional PII redaction.
  - **Cloudflare Content Signals in `/robots.txt` (`G2`):** `politeness.ParseRobotsTxt` and Hub overflow honor `Content-Signal: ai-input=yes|no` per RFC 9309 `User-agent` group specificity (`edgefetch` overrides `*`), halting retrieval with `disallowed by /robots.txt Content-Signal: ai-input=no` and advertising `"contentSignals": "honored (ai-input)"` in `/.well-known/edgefetch-bot.json`.
  - **HTTP `402 Payment Required` / `x402` (`G3`):** Classifies HTTP `402` responses as `outcome: "payment_required"` (`StopsHost == true`, never retried and never auto-paid) and surfaces parsed x402 payment requirements cleanly to calling agents.

### Security
- **Chromium WebRTC STUN UDP, session & custom-header hardening (`M2`, `Low`):** Added `--webrtc-ip-handling-policy=disable_non_proxied_udp` and `--enforce-webrtc-ip-permission-check` alongside `--force-webrtc-ip-handling-policy=disable_non_proxied_udp` (verified by a live loopback UDP listener check), disposed `keepSession` browser contexts when initial navigation/actions fail, and cleared `Network.setExtraHTTPHeaders` immediately after initial-host navigation completes so cross-origin JS requests never inherit caller headers.
- **Linux `PR_SET_DUMPABLE=0`, AppArmor `/proc` rules & All-in-One UID isolation (`H2`, `H3`, `M7`):** Applied `prctl(PR_SET_DUMPABLE, 0)` across all OS threads in `priv.DropRoot`, added `deny /proc/*/mem` and `deny /proc/*/environ` to `edgefetch_fat/apparmor.txt`, separated `Dockerfile.all-in-one` into `node:node` (`1000:1000`, `0700 /data/hub`) for the Hub and `65532:65532` (`su-exec` + `env -i` forwarding worker-scoped `EDGEFETCH_*` / `TZ` / `SSL_CERT_FILE`) for the Go worker + Chromium, and verified AppArmor/UID/`Dumpable: 0` invariants in `docker-multiarch` CI.
- **Embedded error URL scrubbing, PDF `maxBytes`, SDK TLS & supply-chain pins (`M2`, `M10`, `M11`):** Scrubbed query strings, `#fragments`, and `user:pass@` from embedded URLs inside `Result.Problem`, crawl logs, OTLP spans, and `edgefetch bug-report`; honored explicit `Options.MaxBytes` in streaming PDF fetches; rejected non-loopback cleartext `http://` Hub URLs by default in the Python and TypeScript SDKs; scoped `release.yml` job permissions with `needs: [release]` on `ghcr-release`; pinned Go 1.27-compatible `staticcheck@v0.8.2` / `govulncheck@v1.10.0` in CI and `:2.5.5` image tags across deployment manifests; and added an explicit 32-bit ARM source-build message in `install-termux-agent.sh`.

## [2.5.4] - 2026-11-20

### Fixed
- **Home Assistant OS Headless Chromium launch under AppArmor 3.x (`edgefetch_fat/apparmor.txt`, `internal/priv`):** Replaced the AppArmor 4.0-specific `mrCx -> &chromium` stacked subprofile transition (which returned `fork/exec /usr/lib/chromium/chromium: permission denied` on Home Assistant OS Buildroot AppArmor 3.1 after Supervisor `adjust_profile` slug rewriting) with portable VFS DAC lockdown (`priv.LockDownSecretPaths` enforcing `0700 /data` and `0600 /data/options.json` owned by `0:0` right before `priv.DropRoot()` drops all threads to `65532:65532`) paired with `/usr/lib/chromium/** mrix` and explicit `deny capability dac_override` / `dac_read_search`.
- **CI HAOS AppArmor slug simulation (`.github/workflows/ci.yml`):** Updated the live container smoke test to rewrite `profile edgefetch_fat` -> `profile c3b8e9a1_edgefetch_fat` (matching Home Assistant Supervisor `adjust_profile`) and verify both Chromium rendering and `UID 65532` `EACCES` denial on `/data/options.json`.

### Security
- **Resumed `interact` session `robots.txt` check (`internal/browser/renderer.go`):** Track `lastCheckedURL` per retained browser session so follow-up `interact` turns (`task.URL == ""`) that navigate via `click` or `executeJavascript` still enforce `CheckRobots` on the resulting `finalURL`.
- **Caller-bound `interact` session tokens (`hub/src/scrape.ts`, `hub/src/index.ts`):** Added HMAC-SHA256 principal binding (`<siteId>.<efsess_id>.<hmac32>`) on retained `interact` session IDs so one OAuth client cannot resume or close another caller's browser session on a shared Hub.

## [2.5.3] - 2026-11-20

### Security
- **Origin-locked operator LLM credentials (`C1`):** Bound `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY`, and `EDGEFETCH_LLM_API_KEY` to their canonical provider origin or `EDGEFETCH_LLM_BASE_URL` origin, enforced `redirect: "manual"` on LLM requests, and capped LLM JSON responses at `4 MiB`.
- **Chromium loopback, WebRTC & child-env hardening (`H1`, `M1`, `H9`):** Added `--proxy-bypass-list=<-loopback>` and `--force-webrtc-ip-handling-policy=disable_non_proxied_udp`, re-verified `FinalURL` against SSRF and `robots.txt` after render, preserved Chromium site isolation, scrubbed child-process `cmd.Env` for `chromium` and `pdftotext`, and stacked a child `edgefetch_fat//chromium` AppArmor subprofile denying `/data/**`.
- **Tokenless loopback & Portable Node Hub hardening (`H2`, `H3`, `H4`, `H5`, `H7`):**
  - Enforced `Host`, `Origin`, `Sec-Fetch-Site`, and `Content-Type: application/json` DNS-rebinding and CSRF checks in tokenless `desktop` and `serve` modes.
  - Guarded Portable Hub WebSocket `upgrade` and HTTP request parsing against malformed `Host` headers (`400 Bad Request`), stripped untrusted `CF-Connecting-IP` and `X-Forwarded-*` headers unless `EDGEFETCH_TRUST_PROXY=1`, added server-side `/admin/logout` session revocation, normalized IPv6 rate-limit keys to `/64`, enforced `options.sha256` in `S3ArtifactBucket.put`, and added dial-time `net.BlockList` DNS/IP verification (`hub/portable/safe-fetch.ts`).
- **Agent reply & artifact integrity (`H6`, `M3`, `M7`):** Enforced atomic single-winner `/agent/reply` claims, bound reply `id`/`url` to server-dispatched requests, required SHA-256 proof-of-possession before authorizing `blobSha256` references or R2 deduplication, preserved previously verified R2 blobs on mismatched claims, and clamped `Retry-After` cooldowns to `MAX_COOLDOWN_MS`.
- **Linear HTML scanners & safe user regexes (`M4`, `M5`, `M6`, `M8`):** Replaced backtracking HTML tag/comment regexes with linear `indexOf` scanners (`2 MiB` cap), rejected nested/quantified groups and backreferences in user crawl/JSON regexes, enforced streaming request-body caps across `/mcp` and `/v1/*`, and restricted `/v1/agent` `interact_browser` to a non-JS/non-navigate action allowlist.
- **Extension, container & release supply chain (`H8`, `M10`, `M11`):** Moved `https://*/*` to `optional_host_permissions` in the MV3 clipper extension, bound `docker-compose.yml` to `127.0.0.1:8787`, digest-pinned Alpine `3.24` / Node `24` / Go `1.27` / Distroless base images, added `io.modelcontextprotocol.server.name` OCI labels across all Dockerfiles, updated `server.json` to MCP Registry schema `2025-12-11` pinned to `:2.5.3`, enforced Ed25519 signing before GitHub Release creation in `release.yml`, verified signatures in install scripts, and stripped `Authorization` across cross-origin redirects in Go and the Python SDK.

### Added
- **`edgefetch bug-report [url]` & `EDGEFETCH_OTEL_STDOUT=1`:** CLI diagnostic command that emits a token-scrubbed Markdown bundle and sanitized OTLP/JSON trace spans for GitHub Issue reporting, paired with `SUPPORT.md` and updated issue templates.
- **Fuzz & security regression tests:** Added `FuzzExtractPDFPureGo`, `FuzzBotAuthVerifyRequest`, `FuzzValidateCustomHeaders`, `FuzzPublicHTTPS`, Go `hub_security_test.go` / `browser/security_audit_test.go`, and TypeScript `hub/test/security-audit.test.ts`.

## [2.5.2] - 2026-11-20

### Added
- **Release signing & provenance:** Added Ed25519 signature generation and verification (`checksums.txt.sig` + `keys/release-signing-pub.pem`) and GitHub Actions SLSA build-provenance attestations on GoReleaser archives and GHCR images.
- **Governance & RFC 9421 directory:** Added self-signed `draft-meunier-http-message-signatures-directory` headers (`Content-Digest`, `nbf`), `CODE_OF_CONDUCT.md`, `.github/CODEOWNERS`, `.github/dependabot.yml`, and `docs/REGISTRATION.md`.

### Fixed
- Switched GitLab adapter twins from `robots.txt`-disallowed `/-/raw/` paths to allowed `/-/blob/...?format=json&viewer=simple` endpoints, cleaned JSR navigation chrome, and deduplicated USWDS print-stylesheet link suffixes.

## [2.5.1] - 2026-11-20

### Fixed
- Scoped CDP response tracking to main-frame `Document` events so subresource `image/png` or `404` responses do not overwrite rendered page status/content-type.
- Added covering index on `hub_events(level, id DESC)` in Durable Object SQLite, enriched fast-path API twins with `summary` / `json` / `product` formats, and tightened `<80`-word JS proof-of-work WAF detection.

## [2.5.0] - 2026-11-20

### Added
- **Autonomous `/v1/agent`:** Added multi-step web research endpoint supporting BYO-LLM providers (Ollama, LM Studio, vLLM, Workers AI, OpenAI, Anthropic, Gemini, OpenRouter), SSE streaming, URL constraints, and zero-data-retention mode.
- **Public-API & ATS adapter plugin registry:** Refactored `hub/src/extractors/` into modular domain adapters with contributor JSON fixtures (`npm run adapter:new`) covering public research/government APIs and public ATS job boards.
- **CLI subcommands:** Added `edgefetch init`, `edgefetch map`, `edgefetch crawl`, and `edgefetch serve`, plus `/v2/*` Firecrawl-compatible routes.

## [2.4.1] - 2026-11-20

### Added
- Improved CDP `XHR`/`Fetch` network-idle settling, open Shadow-DOM serialization, Next.js App Router RSC hydration recovery, and optional operator-configured Crawl4AI / Firecrawl SPA fallback.

## [2.4.0] - 2026-11-20

### Added
- Fixed Go `/v2` module path (`github.com/bartrumb/edgefetch/v2`) for `go install`, added GoReleaser multi-OS archive workflow, RFC 9421 Web Bot Auth (`edgefetch keygen-bot-auth`), WAF signature classification with false-positive vetoes, `contentState` detection, conditional `304` `ETag` revalidation, adaptive host health tracking, and opt-in Wayback `5xx` fallback.

## [2.3.0] - 2026-11-19

### Added
- Added structured `POST /v1/jobs` and MCP `jobs` tool across public ATS endpoints and Schema.org `JobPosting` JSON-LD, plus TypeScript and Python SDK `jobs()` methods.

## [2.2.0] - 2026-11-19

### Added
- Added site extractor registry (`npm`, `crates.io`, PyPI, GitHub, Reddit, Stack Overflow, Hacker News, Wikipedia, arXiv, RFCs), offline synthetic benchmark (`bench/`), Portable Node 22+ Hub (`node:sqlite` FTS5 + S3 SigV4 / Turso HTTP adapters), `EDGEFETCH_PEERS` mesh failover, MV3 browser clipper, and `wasip1/wasm` extractor build.

## [2.1.0] - 2026-11-18

### Added
- Added local `edgefetch mcp` stdio server, `edgefetch desktop` launchpad, one-shot `scrape` / `doctor` CLI commands, vendor-agnostic OTLP/HTTP trace export, and multi-hub HA failover (`EDGEFETCH_HUB_URLS`).

## [2.0.0] - 2026-11-18

### Added
- Added SSRF-proxied Headless Chromium (`browser-v1` + `interact`), Poppler / pure-Go PDF extraction (`pdf-v1`), optional R2 + D1 (`META` + `SEARCH` FTS5) storage pipeline, OAuth 2.1 + PKCE remote `/mcp` server, and `/admin` control center on top of the Go HTTP/2 + Cloudflare Hibernating Durable Object architecture.
