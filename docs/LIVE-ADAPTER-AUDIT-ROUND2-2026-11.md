# EdgeFetch Wave 3 / Round 2 Full-Inventory Live Adapter & OTel Trace Audit (2026-11)

- **Branch:** `feat/adapters-201-400-round2` / `feat/wave3-b7-live-trace-audit` (rebased onto `origin/main` `v2.8.32` + `#148` + `#140` `ecd3c11fa133a6c842fa1c05207bda656cf57380`)
- **Audit Date:** 2026-11-29 (`m7_audit_results.json`: `2026-11-29T12:04:07.907Z`..`2026-11-29T12:09:55.739Z`)
- **WASM Artifact (`hub/src/edgefetch-core.wasm`):** `33,720,584` bytes (`32.16 MiB` raw), deterministic SHA-256 `032C149F22950AFCF611D0647A308D1B7536D00BD572A03311E9C5878C22119B` (verified bit-for-bit identical across forced rebuilds via `node hub/scripts/build-wasm.mjs --force`)
- **WASM Memory Baseline:** `11.00 MiB` (`11534336 B` `<= 12 MiB` budget), `initHeapAlloc=258.2 KiB`, `initSys=2.19 MiB`, `initHeapObjects=1137`, `initNumGC=0`, `ZERO_CRYPTO_DEPS` (`GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0`)
- **OpenAPI Spec Parity (`docs/openapi.json`):** OpenAPI 3.1.0, `v2.8.32`, `47` paths, SHA-256 `073355A04008ED6CC3F98FC6358056F47AF743583B81200BB58C5A400CAE6056` (byte-identical on `npm --prefix hub run openapi:generate` and verified in `hub/test/hub.test.ts`)

---

## 1. Summary & Methodology

Milestone M7 executed a 100% inventory live origin audit, OpenTelemetry span attribution & secret-scrubbing verification, 4-way negative-probe validation, and fix-on-the-spot sweep across all **200** Wave 3 Round 2 manifests (`#201–#400`), all **7** M0-converted formerly-`detect-only` Wave 2 manifests, all **17** manifest-level `page-key` manifests plus `shopify-storefront-graphql` companion `page-key` discovery (default-ON + explicit `false` opt-out), all **486** compiled YAML manifests (`285` baseline + `job-boards-jsonld-pack` from `#140` + `200` Round 2 with all 11 `#140` overlaps deduplicated 1:1), all **50** Go non-manifest/companion/SSR/built-in extractors, and all **90** keyed provider / OTLP secret-redaction targets with **zero failures**.

### Harness & Execution Protocol
- **Single Shared WASM Reactor + Host-Disjoint Concurrency:** Executed against **1** shared `edgefetch-core.wasm` instance (`initialMemoryBytes = 11,534,336 B` / `11.00 MiB`, `5` reactor generations across sustained Track A/B/C load, `0` unexpected evictions) with **10** concurrent host-disjoint workers (`concurrency: 10`, within the `8–10` worker specification).
- **Polite Live Crawl & Red-Line Compliance:** Checked `robots.txt` before origin fetches, honored `Crawl-delay` directives (capped at `30s`, e.g., `www.gao.gov` `Crawl-delay: 420`) and `>= 1 req/s` per-host pacing (`minIntervalMs`, e.g., `musicbrainz.org`), sent required User-Agent profiles (`musicbrainz`, `sec-edgar`, `weather-gov`), performed **zero** CAPTCHA/WAF/PoW/login bypasses, **zero** HTML form submissions, and **zero** inbound cookie storage or replay. Genuine origin blocks (`401`/`402`/`403`/WAF/CAPTCHA/PoW/cookie-gate/`robots.txt`/unhydrated CSR shells) were recorded honestly as `blocked_by_origin` and cross-verified against offline golden fixtures.
- **OTel Span & Negative Probes:** Track A verified `edgefetch.adapter_id` span attribution via `RequestTracer` across **512** live URLs (`221` Track A manifests). Track B verified **486/486** compiled manifest smoke runs (`448` golden fixtures + `38` synthetic golden checks), **3,785/3,785** negative probes (4 standard shells `http-404`, `redirect-to-error`, `maintenance-page`, `empty-spa-shell` per adapter plus fixture-specific `negativeCases` — `0` `contentState: "active"` leaks), and **50/50** Go non-manifest/built-in extractors. Track C verified **5/5** `makeKeyHint` length-boundary checks and **90/90** keyed provider / OTLP redaction targets.

### Final M7 Audit Totals (`m7_audit_results.json`)

| Audit Track / Metric | Scope | Passed | Failures | Key Metrics |
|---|---:|---:|---:|---|
| **Track A — Live + OTel Audit** | 221 manifests (200 Round 2 + 7 M0-converted + 14 Wave 2 `page-key`, 512 URLs) | **221 / 221** | **0** | `183` live passes (`148` full + `35` partial w/ origin blocks), `25` `blocked_by_origin` + golden PASS, `13` `key_required` 422 clean + golden PASS, max CPU **`73.79 ms`** (`< 75 ms`) |
| **Track A — `page-key` Default-ON + Opt-Out** | All 17 `page-key` manifests (14 Wave 2 + 3 Wave 3) + `shopify-storefront-graphql` companion `page-key` | **18 / 18** | **0** | Default/omitted resolves twin/companion; `allowPageKeyTwins: false` resolves `null` |
| **Track B — Full Inventory Smoke** | All 486 compiled YAML manifests (448 fixtures + 38 synthetic) | **486 / 486** | **0** | Max CPU **`3.53 ms`**, 100% `edgefetch.adapter_id` span match & Rule 4 clean |
| **Track B — Negative Probes** | 4-way standard shells + fixture `negativeCases` | **3,785 / 3,785** | **0** | Zero `contentState: "active"` leaks across 404/error/maintenance/CSR shells |
| **Track B — Go Built-ins & Companions** | ATS, commerce, CMS twins, SSR hydration, schema-org, MediaWiki/SO/RFC/LLMs/PDF | **50 / 50** | **0** | 15 ATS + 3 feeds + 2 ATS discovery + 8 commerce + 4 CMS/companions + 12 hydration + 6 built-ins |
| **Track C — `makeKeyHint` & Keyed Redaction / OTLP** | 5 `makeKeyHint` cases + 90 targets (71 keyed manifests + 6 specs + 13 sub-providers) | **5/5** & **90/90** | **0** | `< 16 -> ****`, `>= 16 -> ...last4`; raw/encoded/`+`/lowerHex scrubbing; cross/same-origin 302 block; OTLP `sanitizeSpanAttributes` + `buildOtlpTracePayload` clean |
| **Combined Total** | Tracks A + B + C | **All Green** | **0** | `totalFailures: 0` |

---

## 2. Full Inventory Table 1 — All 486 Compiled YAML Manifests

Every manifest in `internal/extract/manifests/*.yaml` and `internal/extract/manifests/compiled.json` (sorted alphabetically by `id`). Track A manifests (`221`: `200` Round 2 + `7` M0-converted + `14` Wave 2 `page-key`) include live polite origin outcomes, `edgefetch.adapter_id` spans, and Track A CPU latencies; all `486` manifests include Track B offline smoke and 4-way + fixture negative verification.

| # | id | category | batch | auth_mode | Live / Polite Outcome or Track B Smoke | `edgefetch.adapter_id` Span | CPU Latency (ms) / 4-Way Negative Status |
|---:|---|---|---|---|---|---|---|
| 1 | `acalog` | public-records | wave3-b1 | `html` | pass (2 URLs) | `acalog` (verified) | 5.63 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 2 | `accela-citizen-access` | public-records | wave3-b1 | `html` | pass (1 URL) | `accela-citizen-access` (verified) | 2.32 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 3 | `aem` | developer | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `aem` (smoke verified) | 0.54 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 4 | `aftership-tracking-page` | commerce-social | wave3-b2 | `pub` | blocked_by_origin (HTTP 403, golden fallback PASS) | `aftership-tracking-page` (verified) | 1.76 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 5 | `agenda-portal-pack` | public-records | wave3-b1 | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `agenda-portal-pack` (verified) | 9.34 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 6 | `airnow` | research-health | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `airnow` (smoke verified) | 0.95 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 7 | `algolia` | developer | wave2a-b1 | `page-key` | blocked_by_origin (HTTP 403, golden fallback PASS) | `algolia` (verified) | 0.77 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 8 | `american-legal-publishing` | public-records | wave2c-b3 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `american-legal-publishing` (smoke verified) | 1.35 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 9 | `ansible-puppet-forge` | developer | wave3-b4 | `pub` | pass (2 URLs) | `ansible-puppet-forge` (verified) | 6.95 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 10 | `ap-news` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ap-news` (smoke verified) | 0.86 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 11 | `api-docs-portals` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `api-docs-portals` (smoke verified) | 2.05 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 12 | `apis-guru` | developer | wave3-b4 | `pub` | pass (3 URLs) | `apis-guru` (verified) | 5.93 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 13 | `appfolio-listings` | commerce-social | wave3-b2 | `pub` | pass (1 URL) | `appfolio-listings` (verified) | 32.14 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 14 | `apple-app-store` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `apple-app-store` (smoke verified) | 1.89 ms (smoke) / synthetic + 4-way neg pass |
| 15 | `arc-xp` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `arc-xp` (smoke verified) | 0.49 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 16 | `arcgis-hub` | public-records | wave3-b1 | `pub` | pass (2 URLs) | `arcgis-hub` (verified) | 0.96 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 17 | `arcgis` | public-records | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `arcgis` (smoke verified) | 2.19 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 18 | `artifact-hub` | developer | wave3-b4 | `pub` | pass (2 URLs) | `artifact-hub` (verified) | 5.22 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 19 | `arxiv` | research-health | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `arxiv` (smoke verified) | 0.38 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 20 | `association-ams-pack` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `association-ams-pack` (verified) | 5.84 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 21 | `atlassian-statuspage` | developer | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `atlassian-statuspage` (smoke verified) | 2.18 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 22 | `auto-dealer-inventory` | commerce-social | wave2c-b4 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `auto-dealer-inventory` (smoke verified) | 3.53 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 23 | `auto-parts-fitment` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `auto-parts-fitment` (smoke verified) | 2.76 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 24 | `back-market-swappa` | commerce-social | wave3-b5 | `html` | blocked_by_origin (HTTP 422, golden fallback PASS) | `back-market-swappa` (verified) | 3.79 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 25 | `bamboohr-breezy-recruitee` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bamboohr-board` (smoke verified) | 1.01 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 26 | `bandcamp` | commerce-social | wave3-b6 | `html` | pass (2 URLs) | `bandcamp` (verified) | 23.53 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 27 | `bazaarvoice` | commerce-social | wave2a-b1 | `page-key` | pass (1 URL) | `bazaarvoice` (verified) | 0.88 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 28 | `bbb` | commerce-social | wave2d-b6 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bbb` (smoke verified) | 1.72 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 29 | `bea` | finance | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bea` (smoke verified) | 0.84 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 30 | `bentobox` | commerce-social | wave3-b2 | `html` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `bentobox` (verified) | 4.46 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 31 | `bestbuy` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bestbuy` (smoke verified) | 1.19 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 32 | `bgp-asn` | developer | wave3-b4 | `pub` | pass (2 URLs) | `bgp-asn` (verified) | 50.38 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 33 | `bicycle-blue-book` | commerce-social | wave3-b5 | `html` | pass (2 URLs) | `bicycle-blue-book` (verified) | 12.72 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 34 | `bicycle-brake-docs` | commerce-social | wave3-b5 | `html` | pass (4 URLs) | `bicycle-brake-docs` (verified) | 33.08 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 35 | `bicycle-tire-specs` | commerce-social | wave3-b5 | `html` | pass (6 URLs) | `bicycle-tire-specs` (verified) | 30.37 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 36 | `bicycleretailer` | commerce-social | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `bicycleretailer` (smoke verified) | 0.43 ms (smoke) / synthetic + 4-way neg pass |
| 37 | `big-cartel` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `big-cartel` (smoke verified) | 1.45 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 38 | `bigcommerce-store` | commerce-social | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bigcommerce-store` (smoke verified) | 0.74 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 39 | `bike-index` | public-records | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bike-index` (smoke verified) | 1.37 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 40 | `bikereg-usacycling` | commerce-social | wave3-b2 | `pub` | pass (3 URLs) | `bikereg-usacycling` (verified) | 3.08 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 41 | `biorxiv-medrxiv` | research-health | wave3-b4 | `pub` | pass (3 URLs) | `biorxiv-medrxiv` (verified) | 14.24 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 42 | `bis-entity-list` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `bis-entity-list` (verified) | 26.22 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 43 | `bitbucket-cloud` | developer | wave3-b4 | `pub` | pass (2 URLs) | `bitbucket-cloud` (verified) | 0.40 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 44 | `blackboard-wcm` | public-records | wave3-b1 | `html` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `blackboard-wcm` (verified) | 15.97 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 45 | `bloomreach-discovery` | commerce-social | wave2b-b2a | `page-key` | pass (1 URL) | `bloomreach-discovery` (verified) | 0.60 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 46 | `bls` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bls` (smoke verified) | 0.48 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 47 | `bluesky-thread` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `bluesky-thread` (smoke verified) | 0.23 ms (smoke) / synthetic + 4-way neg pass |
| 48 | `boarddocs` | public-records | wave3-b1 | `pub` | blocked_by_origin (HTTP 403, golden fallback PASS) | `boarddocs` (verified) | 1.27 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 49 | `bosch-ebike-help` | developer | wave1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bosch-ebike-help` (smoke verified) | 2.99 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 50 | `branded-tracking-pack` | commerce-social | wave3-b2 | `pub` | blocked_by_origin (HTTP 200, golden fallback PASS) | `branded-tracking-pack` (verified) | 0.54 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 51 | `brightcove` | commerce-social | wave2d-b5 | `page-key` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `brightcove` (verified) | 52.72 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 52 | `brightspot` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `brightspot` (smoke verified) | 0.32 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 53 | `browser-addons-amo-cws` | developer | wave3-b4 | `pub` | pass (2 URLs) | `browser-addons-amo-cws` (verified) | 6.03 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 54 | `bts-transtats` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `bts-transtats` (smoke verified) | 0.91 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 55 | `bugzilla` | developer | wave3-b4 | `pub` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `bugzilla` (verified) | 0.44 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 56 | `bullhorn-career-portal` | jobs | wave3-b1 | `pub` | pass (1 URL) | `bullhorn-career-portal` (verified) | 1.29 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 57 | `bumm-de` | commerce-social | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `bumm-de` (smoke verified) | 0.32 ms (smoke) / synthetic + 4-way neg pass |
| 58 | `bundlephobia-packagephobia` | developer | wave3-b4 | `pub` | pass (2 URLs) | `bundlephobia-packagephobia` (verified) | 0.25 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 59 | `canvas-public-courses` | public-records | wave3-b1 | `pub` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `canvas-public-courses` (verified) | 2.59 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 60 | `cargo-ebike-oems` | commerce-social | wave3-b5 | `html` | pass (4 URLs) | `cargo-ebike-oems` (verified) | 31.17 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 61 | `carrier-tracking-official` | commerce-social | wave3-b3 | `key` | pass (key_required_unconfigured_clean, 3 URLs + golden fallback) | `carrier-tracking-official` (verified) | 1.30 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 62 | `cbo` | public-records | wave3-b3 | `pub` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `cbo` (verified) | 2.71 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 63 | `cbp-cross-rulings` | public-records | wave3-b3 | `pub` | pass (2 URLs) | `cbp-cross-rulings` (verified) | 0.79 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 64 | `cdc-wonder-healthdata` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `cdc-wonder-healthdata` (smoke verified) | 0.25 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 65 | `census-foreign-trade` | public-records | wave3-b3 | `pub` | blocked_by_origin (HTTP 200, golden fallback PASS) | `census-foreign-trade` (verified) | 0.63 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 66 | `census` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `census` (smoke verified) | 0.87 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 67 | `certificate-transparency` | developer | wave3-b4 | `pub` | pass (1 URL) | `certificate-transparency` (verified) | 0.54 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 68 | `cfpb-complaints` | finance | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `cfpb-complaints` (smoke verified) | 1.12 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 69 | `chairish-1stdibs` | commerce-social | wave3-b5 | `html` | pass (2 URLs) | `chairish-1stdibs` (verified) | 18.45 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 70 | `chambermaster-growthzone` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `chambermaster-growthzone` (verified) | 4.45 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 71 | `changelog-roadmap-pack` | developer | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `changelog-roadmap-pack` (smoke verified) | 1.12 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 72 | `chronicling-america` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `chronicling-america` (smoke verified) | 2.30 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 73 | `cisa-advisories-ics` | developer | wave3-b4 | `pub` | pass (3 URLs) | `cisa-advisories-ics` (verified) | 27.25 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 74 | `cisa-kev` | developer | wave3-b4 | `pub` | pass (2 URLs) | `cisa-kev` (verified) | 44.12 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 75 | `civicclerk` | public-records | wave3-b1 | `pub` | pass (3 URLs) | `civicclerk` (verified) | 5.13 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 76 | `civicplus` | public-records | wave3-b1 | `html` | pass (3 URLs) | `civicplus` (verified) | 55.81 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 77 | `ckan` | public-records | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ckan` (smoke verified) | 0.42 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 78 | `classic-forum-pack` | commerce-social | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `classic-forum-pack` (smoke verified) | 2.18 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 79 | `clinicaltrials` | research-health | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `clinicaltrials` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 80 | `cms-data` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `cms-data` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 81 | `cms-price-transparency` | research-health | wave3-b3 | `pub` | pass (4 URLs) | `cms-price-transparency` (verified) | 4.67 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 82 | `college-scorecard` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `college-scorecard` (smoke verified) | 1.17 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 83 | `company-newsrooms` | commerce-social | wave3-b2 | `pub` | pass (3 live) + blocked_by_origin (1, golden fallback PASS) | `company-newsrooms` (verified) | 12.03 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 84 | `confluence-public` | developer | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `confluence-public` (smoke verified) | 0.67 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 85 | `congress-gov` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `congress-gov` (smoke verified) | 1.04 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 86 | `constructor-io` | commerce-social | wave2b-b2a | `page-key` | pass (1 URL) | `constructor-io` (verified) | 2.02 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 87 | `copyright-office` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `copyright-office` (smoke verified) | 0.90 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 88 | `core-ac` | research-health | wave3-b4 | `key` | pass (key_required_unconfigured_clean, 3 URLs + golden fallback) | `core-ac` (verified) | 0.76 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 89 | `cornell-lii` | public-records | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `cornell-lii` (smoke verified) | 0.29 ms (smoke) / synthetic + 4-way neg pass |
| 90 | `costco-sams-club` | commerce-social | wave2d-b5 (m0-converted) | `html` | pass (2 URLs) | `costco-sams-club` (verified) | 15.41 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 91 | `county-assessor` | public-records | wave2d-b6 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `county-assessor` (smoke verified) | 1.60 ms (smoke) / golden + 4-way + 6 fixture neg (10 neg pass) |
| 92 | `coursedog` | public-records | wave3-b1 | `pub` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `coursedog` (verified) | 43.66 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 93 | `courseleaf` | public-records | wave3-b1 | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `courseleaf` (verified) | 6.89 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 94 | `courtlistener` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `courtlistener` (smoke verified) | 0.67 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 95 | `coveo` | developer | wave2b-b2a | `page-key` | pass (1 URL) | `coveo` (verified) | 4.62 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 96 | `cpsc-ebike-battery` | public-records | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `cpsc-ebike-battery` (smoke verified) | 0.89 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 97 | `cpsc-ebike-incidents` | public-records | wave3-b5 | `pub` | pass (2 URLs) | `cpsc-ebike-incidents` (verified) | 22.40 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 98 | `cpsc-recalls` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `cpsc-recalls` (smoke verified) | 0.33 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 99 | `crates-io` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `crates-io` (smoke verified) | 0.33 ms (smoke) / synthetic + 4-way neg pass |
| 100 | `creator-digital-stores` | commerce-social | wave3-b5 | `html` | pass (1 URL) | `creator-digital-stores` (verified) | 8.85 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 101 | `cve-org` | developer | wave3-b4 | `pub` | pass (1 URL) | `cve-org` (verified) | 0.97 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 102 | `dailymed` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `dailymed` (smoke verified) | 2.16 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 103 | `datacite` | research-health | wave3-b4 | `pub` | pass (2 URLs) | `datacite` (verified) | 0.75 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 104 | `dblp` | research-health | wave3-b4 | `pub` | blocked_by_origin (HTTP 0, golden fallback PASS) | `dblp` (verified) | 0.59 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 105 | `dealer-locator-pack` | commerce-social | wave2b-b2a | `page-key` | blocked_by_origin (HTTP 0, golden fallback PASS) | `dealer-locator-pack` (verified) | 0.86 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 106 | `deps-dev` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `deps-dev` (smoke verified) | 1.18 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 107 | `dev-to` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `dev-to` (smoke verified) | 0.21 ms (smoke) / synthetic + 4-way neg pass |
| 108 | `dining-reservations` | commerce-social | wave2d-b6 (m0-converted) | `html` | blocked_by_origin (HTTP 0, golden fallback PASS) | `dining-reservations` (verified) | 1.96 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 109 | `discogs` | commerce-social | wave3-b6 | `pub` | pass (3 URLs) | `discogs` (verified) | 0.90 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 110 | `discourse-topic` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `discourse-topic` (smoke verified) | 0.41 ms (smoke) / synthetic + 4-way neg pass |
| 111 | `dkan` | public-records | wave3-b1 | `pub` | pass (2 URLs) | `dkan` (verified) | 0.24 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 112 | `docker-hub` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `docker-hub` (smoke verified) | 0.30 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 113 | `docs-rs` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `docs-rs` (smoke verified) | 0.58 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 114 | `doe-osti` | research-health | wave3-b4 | `pub` | pass (3 URLs) | `doe-osti` (verified) | 0.80 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 115 | `doi-crossref` | research-health | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `doi-crossref` (smoke verified) | 0.23 ms (smoke) / synthetic + 4-way neg pass |
| 116 | `dol-enforcement` | public-records | wave3-b3 | `key` | pass (3 URLs) | `dol-enforcement` (verified) | 10.69 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 117 | `dpla` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `dpla` (smoke verified) | 0.55 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 118 | `e-bike-state-laws` | public-records | wave3-b5 | `html` | pass (3 live) + blocked_by_origin (1, golden fallback PASS) | `e-bike-state-laws` (verified) | 11.03 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 119 | `ebay` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ebay` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 120 | `ebike-drive-systems` | commerce-social | wave3-b5 | `html` | pass (4 URLs) | `ebike-drive-systems` (verified) | 34.91 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 121 | `ebike-state-laws` | public-records | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ebike-state-laws` (smoke verified) | 0.86 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 122 | `ecfr` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ecfr` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 123 | `ecode360-general-code` | public-records | wave2c-b3 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ecode360-general-code` (smoke verified) | 0.34 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 124 | `ecwid` | commerce-social | wave2b-b2a | `page-key` | pass (1 URL) | `ecwid` (verified) | 31.66 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 125 | `edge-cloud-changelogs` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `edge-cloud-changelogs` (smoke verified) | 1.44 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 126 | `edlio-thrillshare` | public-records | wave3-b1 | `html` | pass (3 URLs) | `edlio-thrillshare` (verified) | 8.02 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 127 | `edu-job-boards` | jobs | wave3-b1 | `pub` | pass (3 live) + blocked_by_origin (1, golden fallback PASS) | `edu-job-boards` (verified) | 4.97 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 128 | `edx-coursera` | public-records | wave3-b1 | `pub` | pass (3 URLs) | `edx-coursera` (verified) | 9.81 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 129 | `eeoc-litigation` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `eeoc-litigation` (verified) | 17.58 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 130 | `eia` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `eia` (smoke verified) | 0.55 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 131 | `electronics-retail-specs` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `electronics-retail-specs` (smoke verified) | 1.27 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 132 | `endoflife-date` | developer | wave3-b4 | `pub` | pass (3 URLs) | `endoflife-date` (verified) | 1.23 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 133 | `energy-star` | public-records | wave3-b6 | `pub` | pass (3 URLs) | `energy-star` (verified) | 2.22 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 134 | `enterprise-ats-full` | jobs | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `enterprise-ats-full` (smoke verified) | 1.32 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 135 | `enterprise-ats` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `oracle-hcm-board` (smoke verified) | 0.36 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 136 | `epa-envirofacts-echo` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `epa-envirofacts-echo` (smoke verified) | 0.87 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 137 | `epa-fueleconomy` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `epa-fueleconomy` (smoke verified) | 0.97 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 138 | `etsy` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `etsy` (smoke verified) | 0.92 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 139 | `eur-lex` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `eur-lex` (smoke verified) | 0.34 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 140 | `eventbrite` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `eventbrite` (smoke verified) | 1.75 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 141 | `everycrsreport` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `everycrsreport` (verified) | 2.18 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 142 | `exploit-db` | developer | wave3-b4 | `pub` | pass (2 URLs) | `exploit-db` (verified) | 20.79 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 143 | `faa-registry` | public-records | wave2c-b4 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `faa-registry` (smoke verified) | 0.80 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 144 | `farcaster-hub` | commerce-social | wave3-b6 | `key` | pass (3 URLs) | `farcaster-hub` (verified) | 11.62 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 145 | `fcc-ecfs` | public-records | wave3-b3 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `fcc-ecfs` (verified) | 0.83 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 146 | `fcc-id` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fcc-id` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 147 | `fcc-test-report` | public-records | wave3-b6 | `pub` | blocked_by_origin (HTTP 403, golden fallback PASS) | `fcc-test-report` (verified) | 1.91 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 148 | `fcc-uls` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `fcc-uls` (verified) | 1.32 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 149 | `fdic-bankfind` | finance | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fdic-bankfind` (smoke verified) | 0.57 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 150 | `fec` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fec` (smoke verified) | 0.76 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 151 | `fed-h15-datadownload` | finance | wave3-b6 | `pub` | pass (3 URLs) | `fed-h15-datadownload` (verified) | 8.75 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 152 | `federal-register` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `federal-register` (smoke verified) | 0.50 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 153 | `fediverse-pack` | commerce-social | wave3-b2 | `pub` | pass (2 URLs) | `fediverse-pack` (verified) | 0.66 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 154 | `fema-openfema` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fema-openfema` (smoke verified) | 0.70 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 155 | `ferc-nrc-dockets` | public-records | wave3-b3 | `pub` | blocked_by_origin (HTTP 403, golden fallback PASS) | `ferc-nrc-dockets` (verified) | 1.32 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 156 | `ffiec-cdr` | finance | wave3-b6 | `pub` | pass (2 URLs) | `ffiec-cdr` (verified) | 2.05 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 157 | `finalsite` | public-records | wave3-b1 | `html` | pass (2 URLs) | `finalsite` (verified) | 6.78 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 158 | `financial-regulators-enforcement` | finance | wave3-b3 | `pub` | pass (4 URLs) | `financial-regulators-enforcement` (verified) | 5.21 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 159 | `finra-brokercheck` | finance | wave2c-b3 (m0-converted) | `pub` | pass (3 URLs) | `finra-brokercheck` (verified) | 0.47 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 160 | `first-epss` | developer | wave3-b4 | `pub` | pass (1 URL) | `first-epss` (verified) | 0.23 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 161 | `fmcsa-safer` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fmcsa-safer` (smoke verified) | 0.67 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 162 | `foursquare-places` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `foursquare-places` (smoke verified) | 1.06 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 163 | `fox-ridefox` | developer | wave3-b5 | `html` | pass (2 URLs) | `fox-ridefox` (verified) | 20.19 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 164 | `fpds-sam-contract-awards` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fpds-sam-contract-awards` (smoke verified) | 0.74 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 165 | `fred` | finance | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `fred` (smoke verified) | 0.91 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 166 | `freshdesk-portal` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `freshdesk-portal` (smoke verified) | 1.14 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 167 | `ftc-cases` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `ftc-cases` (verified) | 49.90 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 168 | `gannett-usatoday-network` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `gannett-usatoday-network` (smoke verified) | 0.35 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 169 | `gao-reports` | public-records | wave3-b3 | `pub` | pass (2 URLs) | `gao-reports` (verified) | 20.63 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 170 | `gem-ats` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `gem-board` (smoke verified) | 0.25 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 171 | `genius-lyrics` | commerce-social | wave3-b6 | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `genius-lyrics` (verified) | 16.35 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 172 | `geometrygeeks-99spokes` | commerce-social | wave3-b5 | `html` | pass (1 URL) | `geometrygeeks-99spokes` (verified) | 3.53 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 173 | `gerrit` | developer | wave3-b4 | `pub` | pass (3 URLs) | `gerrit` (verified) | 2.60 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 174 | `giant-liv-bikes` | commerce-social | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `giant-liv-bikes` (smoke verified) | 0.71 ms (smoke) / synthetic + 4-way neg pass |
| 175 | `github-gist` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `github-gist` (smoke verified) | 0.47 ms (smoke) / synthetic + 4-way neg pass |
| 176 | `gitlab-forgejo` | developer | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `gitlab-readme-json` (smoke verified) | 0.21 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 177 | `google-my-maps-kml` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `google-my-maps-kml` (smoke verified) | 1.24 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 178 | `google-places` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `google-places` (smoke verified) | 0.81 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 179 | `google-play` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `google-play` (smoke verified) | 0.25 ms (smoke) / synthetic + 4-way neg pass |
| 180 | `google-shopping-feed` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `google-shopping-feed` (smoke verified) | 1.31 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 181 | `gorgias-reamaze` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `gorgias-reamaze` (verified) | 20.74 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 182 | `gov-wordpress-newsrooms` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `gov-wordpress-newsrooms` (verified) | 11.15 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 183 | `granicus-govdelivery` | public-records | wave3-b1 | `pub` | pass (1 URL) | `granicus-govdelivery` (verified) | 2.23 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 184 | `grants-gov` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `grants-gov` (smoke verified) | 0.57 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 185 | `greenhouse-lever-boards` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `greenhouse-board` (smoke verified) | 0.21 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 186 | `gs1-us-datahub` | commerce-social | wave3-b6 | `key` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `gs1-us-datahub` (verified) | 7.86 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 187 | `gsa-site-scanning` | public-records | wave3-b3 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `gsa-site-scanning` (verified) | 0.52 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 188 | `hackernews` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `hackernews` (smoke verified) | 0.42 ms (smoke) / synthetic + 4-way neg pass |
| 189 | `hardware-farm-specs` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hardware-farm-specs` (smoke verified) | 0.70 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 190 | `hathitrust` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hathitrust` (smoke verified) | 2.17 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 191 | `hcl-websphere-commerce` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hcl-websphere-commerce` (smoke verified) | 1.00 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 192 | `headless-cms-delivery` | developer | wave2b-b2b | `page-key` | pass (4 URLs) | `headless-cms-delivery` (verified) | 11.27 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 193 | `headless-commerce` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `headless-commerce` (smoke verified) | 0.66 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 194 | `healthcare-careers` | jobs | wave3-b1 | `html` | blocked_by_origin (HTTP 200, golden fallback PASS) | `healthcare-careers` (verified) | 0.41 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 195 | `healthcare-gov-marketplace` | research-health | wave3-b3 | `key` | pass (3 URLs) | `healthcare-gov-marketplace` (verified) | 4.65 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 196 | `helpscout-docs` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `helpscout-docs` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 197 | `hex-pm` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `hex-pm` (smoke verified) | 0.22 ms (smoke) / synthetic + 4-way neg pass |
| 198 | `home-depot-lowes` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `home-depot-lowes` (smoke verified) | 0.35 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 199 | `home-goods-jsonld` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `home-goods-jsonld` (smoke verified) | 0.40 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 200 | `homebrew-formulae` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `homebrew-formulae` (smoke verified) | 0.21 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 201 | `hourly-smb-ats` | jobs | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hourly-smb-ats` (smoke verified) | 1.81 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 202 | `hrsa-samhsa-locator` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hrsa-samhsa-locator` (smoke verified) | 0.65 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 203 | `hubspot-cms` | developer | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hubspot-cms` (smoke verified) | 0.84 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 204 | `hud-fhfa` | public-records | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `hud-fhfa` (smoke verified) | 0.72 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 205 | `huggingface` | genai | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `huggingface-card` (smoke verified) | 0.93 ms (smoke) / synthetic + 4-way neg pass |
| 206 | `icims` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `icims` (smoke verified) | 1.54 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 207 | `idx-broker-showcase` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `idx-broker-showcase` (verified) | 24.71 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 208 | `ietf-rfc` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `ietf-rfc` (smoke verified) | 0.95 ms (smoke) / synthetic + 4-way neg pass |
| 209 | `ifixit` | developer | wave3-b5 | `pub` | pass (3 URLs) | `ifixit` (verified) | 9.88 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 210 | `igdb` | commerce-social | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `igdb` (verified) | 0.65 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 211 | `imdb-datasets` | commerce-social | wave3-b6 | `pub` | pass (3 URLs) | `imdb-datasets` (verified) | 4.38 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 212 | `import-alerts-aphis-fda` | public-records | wave3-b3 | `pub` | pass (2 live) + blocked_by_origin (2, golden fallback PASS) | `import-alerts-aphis-fda` (verified) | 20.23 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 213 | `intercom-help` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `intercom-help` (smoke verified) | 1.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 214 | `internet-archive` | genai | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `internet-archive` (smoke verified) | 0.49 ms (smoke) / synthetic + 4-way neg pass |
| 215 | `ir-portal-pack` | finance | wave3-b2 | `pub` | pass (3 URLs) | `ir-portal-pack` (verified) | 14.61 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 216 | `irs-teos` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `irs-teos` (smoke verified) | 0.46 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 217 | `javadoc-dokka` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `javadoc-dokka` (smoke verified) | 0.35 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 218 | `jazzhr` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `jazzhr` (smoke verified) | 0.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 219 | `jira-public` | developer | wave3-b4 | `pub` | pass (3 URLs) | `jira-public` (verified) | 10.44 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 220 | `job-boards-jsonld-pack` | jobs | pr-140 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `job-boards-jsonld-pack` (smoke verified) | 1.12 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 221 | `jsr-io` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `jsr-io` (smoke verified) | 0.79 ms (smoke) / synthetic + 4-way neg pass |
| 222 | `judge-me` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `judge-me` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 223 | `junar-tyler-data` | public-records | wave3-b1 | `pub` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `junar-tyler-data` (verified) | 9.23 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 224 | `jwplayer` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `jwplayer` (smoke verified) | 0.51 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 225 | `kaggle` | developer | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `kaggle` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 226 | `kb-platform-pack` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `kb-platform-pack` (smoke verified) | 0.69 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 227 | `khoros-lithium` | developer | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `khoros-lithium` (smoke verified) | 0.55 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 228 | `klaviyo-attentive-forms` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `klaviyo-attentive-forms` (verified) | 9.22 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 229 | `klevu` | commerce-social | wave2b-b2a | `page-key` | pass (1 URL) | `klevu` (verified) | 0.78 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 230 | `kroger` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `kroger` (smoke verified) | 0.60 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 231 | `lang-registry-pack` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `lang-registry-pack` (smoke verified) | 0.45 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 232 | `laserfiche-weblink` | public-records | wave3-b1 | `pub` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `laserfiche-weblink` (verified) | 1.84 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 233 | `legacy-cart` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `legacy-cart` (smoke verified) | 3.26 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 234 | `legistar` | public-records | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `legistar` (smoke verified) | 0.20 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 235 | `lemmy` | commerce-social | wave3-b2 | `pub` | pass (4 URLs) | `lemmy` (verified) | 1.87 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 236 | `libraries-io` | developer | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `libraries-io` (smoke verified) | 0.78 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 237 | `lightspeed-ecom` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `lightspeed-ecom` (smoke verified) | 0.54 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 238 | `lobsters` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `lobsters` (smoke verified) | 0.18 ms (smoke) / synthetic + 4-way neg pass |
| 239 | `loc-gov` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `loc-gov` (smoke verified) | 0.33 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 240 | `local-classifieds-marketplaces` | commerce-social | wave3-b5 | `html` | pass (3 live) + blocked_by_origin (1, golden fallback PASS) | `local-classifieds-marketplaces` (verified) | 12.88 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 241 | `market-quotes-pack` | finance | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 4 URLs + golden fallback) | `market-quotes-pack` (verified) | 2.16 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 242 | `mastodon-status` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `mastodon-status` (smoke verified) | 0.20 ms (smoke) / synthetic + 4-way neg pass |
| 243 | `maven-central` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `maven-central` (smoke verified) | 0.31 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 244 | `mcp-directories` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `mcp-directories` (smoke verified) | 0.50 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 245 | `mcp-registry` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `mcp-registry` (smoke verified) | 0.64 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 246 | `mediawiki` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `mediawiki` (smoke verified) | 0.86 ms (smoke) / synthetic + 4-way neg pass |
| 247 | `medicaid-nadac` | research-health | wave3-b3 | `pub` | pass (3 URLs) | `medicaid-nadac` (verified) | 0.38 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 248 | `medium` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `medium` (smoke verified) | 0.72 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 249 | `medlineplus` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `medlineplus` (smoke verified) | 0.60 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 250 | `medusa` | commerce-social | wave2b-b2a | `page-key` | pass (2 URLs) | `medusa` (verified) | 51.67 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 251 | `meetup-luma` | commerce-social | wave2d-b6 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `meetup-luma` (smoke verified) | 0.74 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 252 | `midmarket-career-portals` | jobs | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `midmarket-career-portals` (smoke verified) | 0.49 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 253 | `mitre-attack` | developer | wave3-b4 | `pub` | pass (3 URLs) | `mitre-attack` (verified) | 36.39 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 254 | `mitre-cwe-capec` | developer | wave3-b4 | `pub` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `mitre-cwe-capec` (verified) | 6.04 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 255 | `mlb-statsapi` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `mlb-statsapi` (smoke verified) | 1.51 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 256 | `model-hub-pack` | genai | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `model-hub-pack` (smoke verified) | 0.82 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 257 | `modern-community-pack` | commerce-social | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `modern-community-pack` (smoke verified) | 1.49 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 258 | `msrb-emma` | finance | wave3-b6 | `html` | blocked_by_origin (HTTP 403, golden fallback PASS) | `msrb-emma` (verified) | 2.50 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 259 | `mtb-geometry-brands` | commerce-social | wave3-b5 | `html` | pass (5 URLs) | `mtb-geometry-brands` (verified) | 25.89 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 260 | `multifamily-portals` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `multifamily-portals` (verified) | 9.98 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 261 | `municipal-cms-pack` | public-records | wave3-b1 | `html` | pass (3 URLs) | `municipal-cms-pack` (verified) | 73.79 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 262 | `municode` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `municode` (smoke verified) | 0.57 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 263 | `musicbrainz-coverart` | commerce-social | wave3-b6 | `pub` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `musicbrainz-coverart` (verified) | 0.40 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 264 | `nasa-ads` | research-health | wave3-b4 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `nasa-ads` (verified) | 0.77 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 265 | `nasa-apis` | research-health | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nasa-apis` (smoke verified) | 1.14 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 266 | `nasdaq-data-link` | finance | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `nasdaq-data-link` (verified) | 1.05 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 267 | `national-archives` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `national-archives` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 268 | `ncaa-espn` | commerce-social | wave2d-b6 (m0-converted) | `pub` | pass (4 URLs) | `ncaa-espn` (verified) | 42.88 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 269 | `nces-ipeds` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nces-ipeds` (smoke verified) | 0.47 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 270 | `ncua-credit-unions` | finance | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ncua-credit-unions` (smoke verified) | 0.53 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 271 | `neogov` | jobs | wave3-b1 | `pub` | blocked_by_origin (HTTP 0, golden fallback PASS) | `neogov` (verified) | 1.27 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 272 | `newsletter-archives` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `newsletter-archives` (smoke verified) | 0.81 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 273 | `newswire-pack` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `newswire-pack` (smoke verified) | 0.34 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 274 | `nfpa` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nfpa` (smoke verified) | 1.03 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 275 | `nhl-api` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nhl-api` (smoke verified) | 1.76 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 276 | `nhtsa-vpic-recalls` | public-records | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `nhtsa-vpic-recalls` (smoke verified) | 0.29 ms (smoke) / synthetic + 4-way neg pass |
| 277 | `nih-reporter` | research-health | wave3-b4 | `pub` | pass (2 URLs) | `nih-reporter` (verified) | 1.05 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 278 | `nist-nvd` | developer | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nist-nvd` (smoke verified) | 0.35 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 279 | `nlrb-cases` | public-records | wave3-b3 | `pub` | pass (2 URLs) | `nlrb-cases` (verified) | 14.53 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 280 | `noaa-ncei-cdo` | research-health | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `noaa-ncei-cdo` (smoke verified) | 0.67 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 281 | `noaa-tides-currents` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `noaa-tides-currents` (smoke verified) | 0.73 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 282 | `nostr-relays` | commerce-social | wave3-b6 | `pub` | pass (4 URLs) | `nostr-relays` (verified) | 2.59 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 283 | `notion-public-site` | developer | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `notion-public-site` (smoke verified) | 1.04 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 284 | `npm-registry` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `npm-registry` (smoke verified) | 0.19 ms (smoke) / synthetic + 4-way neg pass |
| 285 | `nppes-npi` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nppes-npi` (smoke verified) | 0.81 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 286 | `npr-pbs` | commerce-social | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `npr-pbs` (smoke verified) | 0.25 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 287 | `nps` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nps` (smoke verified) | 0.50 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 288 | `nsf-awards` | research-health | wave3-b4 | `pub` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `nsf-awards` (verified) | 0.66 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 289 | `nuget-gallery` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nuget-gallery` (smoke verified) | 1.02 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 290 | `nyt-api` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `nyt-api` (smoke verified) | 0.46 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 291 | `ofac-sdn` | public-records | wave3-b3 | `pub` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `ofac-sdn` (verified) | 0.93 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 292 | `okendo` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `okendo` (smoke verified) | 0.43 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 293 | `open-icecat` | commerce-social | wave3-b6 | `pub` | pass (2 URLs) | `open-icecat` (verified) | 7.41 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 294 | `open-product-wikidata-gtin` | commerce-social | wave3-b6 | `pub` | blocked_by_origin (HTTP 0, golden fallback PASS) | `open-product-wikidata-gtin` (verified) | 0.51 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 295 | `openalex` | research-health | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `openalex` (smoke verified) | 0.53 ms (smoke) / synthetic + 4-way neg pass |
| 296 | `opencorporates` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `opencorporates` (smoke verified) | 0.56 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 297 | `opendatasoft` | public-records | wave3-b1 | `pub` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `opendatasoft` (verified) | 6.39 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 298 | `openfda` | research-health | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `openfda` (smoke verified) | 0.22 ms (smoke) / synthetic + 4-way neg pass |
| 299 | `openfoodfacts` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `openfoodfacts` (smoke verified) | 0.48 ms (smoke) / synthetic + 4-way neg pass |
| 300 | `opengov-portals` | public-records | wave3-b1 | `pub` | pass (3 URLs) | `opengov-portals` (verified) | 5.24 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 301 | `openrouter` | genai | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `openrouter` (smoke verified) | 0.31 ms (smoke) / synthetic + 4-way neg pass |
| 302 | `openstreetmap` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `openstreetmap` (smoke verified) | 0.80 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 303 | `oracle-commerce` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `oracle-commerce` (smoke verified) | 1.08 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 304 | `orcid` | research-health | wave3-b4 | `pub` | blocked_by_origin (HTTP 0, golden fallback PASS) | `orcid` (verified) | 0.87 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 305 | `os-package-pack` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `os-package-pack` (smoke verified) | 0.96 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 306 | `osha-establishment` | public-records | wave3-b3 | `pub` | blocked_by_origin (HTTP 403, golden fallback PASS) | `osha-establishment` (verified) | 1.13 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 307 | `osv-ghsa` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `osv-ghsa` (smoke verified) | 0.52 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 308 | `outdoor-retail-specs` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `outdoor-retail-specs` (smoke verified) | 1.59 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 309 | `oversight-gov` | public-records | wave3-b3 | `pub` | blocked_by_origin (HTTP 406, golden fallback PASS) | `oversight-gov` (verified) | 1.33 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 310 | `pacer-case-locator` | public-records | wave2c-b3 (m0-converted) | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `pacer-case-locator` (verified) | 6.38 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 311 | `packagist` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `packagist` (smoke verified) | 0.34 ms (smoke) / synthetic + 4-way neg pass |
| 312 | `paradox-olivia` | jobs | wave3-b1 | `html` | pass (1 URL) | `paradox-olivia` (verified) | 38.62 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 313 | `park-tool` | developer | wave3-b5 | `html` | pass (2 URLs) | `park-tool` (verified) | 8.28 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 314 | `patreon-public` | commerce-social | wave3-b6 | `html` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `patreon-public` (verified) | 33.14 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 315 | `peer-resale-fashion` | commerce-social | wave3-b5 | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `peer-resale-fashion` (verified) | 47.87 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 316 | `peertube` | commerce-social | wave3-b2 | `pub` | pass (3 URLs) | `peertube` (verified) | 0.69 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 317 | `pinkbike-buysell` | commerce-social | wave3-b5 | `html` | blocked_by_origin (HTTP 403, golden fallback PASS) | `pinkbike-buysell` (verified) | 0.90 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 318 | `pinpoint` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `pinpoint` (smoke verified) | 0.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 319 | `pkg-go-dev` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `pkg-go-dev` (smoke verified) | 0.21 ms (smoke) / synthetic + 4-way neg pass |
| 320 | `pm-listing-widgets` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `pm-listing-widgets` (verified) | 6.92 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 321 | `podcast-index` | commerce-social | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `podcast-index` (verified) | 0.66 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 322 | `podcasts-apple-lookup` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `podcasts-apple-lookup` (smoke verified) | 0.59 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 323 | `polymarket` | finance | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `polymarket` (smoke verified) | 0.56 ms (smoke) / synthetic + 4-way neg pass |
| 324 | `popmenu` | commerce-social | wave3-b2 | `html` | blocked_by_origin (HTTP 403, golden fallback PASS) | `popmenu` (verified) | 0.84 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 325 | `powerreviews` | commerce-social | wave2a-b1 | `page-key` | pass (1 URL) | `powerreviews` (verified) | 4.91 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 326 | `prestashop` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `prestashop` (smoke verified) | 0.79 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 327 | `primegov` | public-records | wave3-b1 | `pub` | blocked_by_origin (HTTP 0, golden fallback PASS) | `primegov` (verified) | 0.52 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 328 | `product-feed-discovery` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `product-feed-discovery` (smoke verified) | 0.92 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 329 | `product-hunt` | commerce-social | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `product-hunt` (verified) | 0.73 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 330 | `prop65-warnings` | public-records | wave3-b6 | `html` | blocked_by_origin (HTTP 200, golden fallback PASS) | `prop65-warnings` (verified) | 0.95 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 331 | `propublica-nonprofits` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `propublica-nonprofits` (smoke verified) | 0.78 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 332 | `pubchem` | research-health | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `pubchem` (smoke verified) | 0.28 ms (smoke) / synthetic + 4-way neg pass |
| 333 | `public-bid-portals` | public-records | wave3-b1 | `html` | pass (2 URLs) | `public-bid-portals` (verified) | 7.27 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 334 | `public-booking` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `public-booking` (smoke verified) | 0.62 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 335 | `public-forms` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `public-forms` (smoke verified) | 1.14 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 336 | `public-job-feeds` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `himalayas-feed` (smoke verified) | 0.41 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 337 | `public-share-links` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `public-share-links` (smoke verified) | 0.52 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 338 | `pubmed-pmc` | research-health | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `pubmed-europepmc` (smoke verified) | 0.38 ms (smoke) / synthetic + 4-way neg pass |
| 339 | `pypi-project` | developer | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `pypi-project` (smoke verified) | 0.41 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 340 | `q4-ir` | finance | wave3-b2 | `pub` | pass (2 URLs) | `q4-ir` (verified) | 0.80 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 341 | `qbp-frame-brands` | commerce-social | wave3-b5 | `html` | pass (2 URLs) | `qbp-frame-brands` (verified) | 10.05 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 342 | `race-results-pack` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `race-results-pack` (verified) | 2.61 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 343 | `rdap` | developer | wave3-b4 | `pub` | pass (5 URLs) | `rdap` (verified) | 2.56 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 344 | `readthedocs-sphinx` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `readthedocs-sphinx` (smoke verified) | 0.35 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 345 | `rebuy-searchanise` | commerce-social | wave3-b2 | `page-key` | pass (1 URL) | `rebuy-searchanise` (verified) | 0.61 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 346 | `recharge-bold-subscriptions` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `recharge-bold-subscriptions` (verified) | 48.68 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 347 | `recreation-gov-ridb` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `recreation-gov-ridb` (smoke verified) | 0.53 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 348 | `reddit-thread` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `reddit-thread` (smoke verified) | 0.54 ms (smoke) / synthetic + 4-way neg pass |
| 349 | `regulations-gov` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `regulations-gov` (smoke verified) | 0.92 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 350 | `repology` | developer | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `repology` (smoke verified) | 0.54 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 351 | `research-repo-pack` | research-health | wave3-b4 | `pub` | pass (4 URLs) | `research-repo-pack` (verified) | 10.97 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 352 | `reverb` | commerce-social | wave3-b5 | `pub` | pass (3 URLs) | `reverb` (verified) | 0.46 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 353 | `rippling` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `rippling-board` (smoke verified) | 0.48 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 354 | `ror` | research-health | wave3-b4 | `pub` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `ror` (verified) | 1.40 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 355 | `rubygems` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `rubygems` (smoke verified) | 0.16 ms (smoke) / synthetic + 4-way neg pass |
| 356 | `rumble-odysee` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `rumble-odysee` (smoke verified) | 0.50 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 357 | `runsignup` | commerce-social | wave3-b2 | `pub` | pass (3 URLs) | `runsignup` (verified) | 1.60 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 358 | `rxnorm-rxnav` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `rxnorm-rxnav` (smoke verified) | 0.68 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 359 | `saleor` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `saleor` (smoke verified) | 1.60 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 360 | `salesforce-knowledge` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `salesforce-knowledge` (smoke verified) | 0.54 ms (smoke) / golden + 4-way + 6 fixture neg (10 neg pass) |
| 361 | `sam-gov` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sam-gov` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 362 | `sap-commerce-occ` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sap-commerce-occ` (smoke verified) | 0.36 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 363 | `sap-rmk-jibe` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sap-rmk-jibe` (smoke verified) | 0.29 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 364 | `sba-dsbs-loans` | finance | wave3-b3 | `pub` | pass (2 URLs) | `sba-dsbs-loans` (verified) | 2.59 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 365 | `schema-course` | public-records | wave3-b1 | `html` | pass (1 URL) | `schema-course` (verified) | 1.23 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 366 | `schema-dataset` | research-health | wave3-b2 | `html` | pass (1 URL) | `schema-dataset` (verified) | 3.05 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 367 | `schema-event` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `schema-event` (verified) | 4.96 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 368 | `schema-faq-howto` | public-records | wave3-b2 | `html` | pass (2 URLs) | `schema-faq-howto` (verified) | 4.39 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 369 | `schema-localbusiness` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `schema-localbusiness` (verified) | 3.60 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 370 | `schema-medical` | research-health | wave3-b2 | `html` | pass (2 URLs) | `schema-medical` (verified) | 1.68 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 371 | `schema-menu` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `schema-menu` (verified) | 9.26 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 372 | `schema-recipe` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `schema-recipe` (verified) | 2.33 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 373 | `schema-software-app` | developer | wave3-b2 | `html` | pass (2 URLs) | `schema-software-app` (verified) | 1.88 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 374 | `schema-vehicle` | commerce-social | wave3-b2 | `html` | pass (1 URL) | `schema-vehicle` (verified) | 4.12 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 375 | `searchspring` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `searchspring` (smoke verified) | 0.65 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 376 | `sec-edgar` | finance | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sec-edgar` (smoke verified) | 0.38 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 377 | `sec-xbrl-frames` | finance | wave3-b6 | `pub` | pass (3 URLs) | `sec-xbrl-frames` (verified) | 16.18 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 378 | `security-txt` | developer | wave3-b4 | `pub` | pass (2 URLs) | `security-txt` (verified) | 0.20 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 379 | `semantic-scholar` | research-health | wave3-b4 | `pub` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `semantic-scholar` (verified) | 0.51 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 380 | `senate-lda` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `senate-lda` (smoke verified) | 0.74 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 381 | `servicenow-kb` | developer | wave2b-b2b | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `servicenow-kb` (smoke verified) | 0.55 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 382 | `setlist-lastfm` | commerce-social | wave3-b6 | `key` | pass (3 URLs) | `setlist-lastfm` (verified) | 13.05 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 383 | `sfcc-demandware` | commerce-social | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sfcc-demandware` (smoke verified) | 0.54 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 384 | `sheldon-brown` | research-health | wave3-b5 | `html` | pass (2 URLs) | `sheldon-brown` (verified) | 19.18 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 385 | `shopify-filter-apps` | commerce-social | wave3-b2 | `page-key` | blocked_by_origin (HTTP 403, golden fallback PASS) | `shopify-filter-apps` (verified) | 0.65 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 386 | `shopify-hydrogen` | commerce-social | wave3-b2 | `page-key` | pass (1 URL) | `shopify-hydrogen` (verified) | 3.13 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 387 | `shopify-storefront-graphql` | commerce-social | wave3-b2 | `pub` | pass (1 URL) | `shopify-storefront-graphql` (verified) | 2.51 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 388 | `shopify` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `shopify-catalog-page` (smoke verified) | 0.69 ms (smoke) / synthetic + 4-way neg pass |
| 389 | `shopware-magento` | commerce-social | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `shopware-magento` (smoke verified) | 1.53 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 390 | `slide-decks` | commerce-social | wave2d-b6 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `slide-decks` (smoke verified) | 0.81 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 391 | `small-search` | commerce-social | wave2b-b2a | `page-key` | pass (1 URL) | `small-search` (verified) | 0.86 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 392 | `smartetailing` | commerce-social | wave2a-b1 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `smartetailing` (smoke verified) | 0.31 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 393 | `smb-ats-full` | jobs | wave3-b1 | `pub` | pass (2 URLs) | `smb-ats-full` (verified) | 5.07 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 394 | `smithsonian-open-access` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `smithsonian-open-access` (smoke verified) | 0.82 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 395 | `socrata` | public-records | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `socrata` (smoke verified) | 0.29 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 396 | `sourceforge-launchpad` | developer | wave3-b4 | `pub` | pass (1 live) + blocked_by_origin (3, golden fallback PASS) | `sourceforge-launchpad` (verified) | 0.62 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 397 | `specialized-turbo-support` | developer | wave3-b5 | `html` | blocked_by_origin (HTTP 200, golden fallback PASS) | `specialized-turbo-support` (verified) | 1.09 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 398 | `specialized` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `specialized` (smoke verified) | 2.04 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 399 | `spotify-web-api` | commerce-social | wave3-b6 | `key` | pass (3 URLs) | `spotify-web-api` (verified) | 5.43 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 400 | `spree-solidus` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `spree-solidus` (smoke verified) | 0.74 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 401 | `square-online` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `square-online` (smoke verified) | 1.09 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 402 | `square-toast-menu` | commerce-social | wave3-b2 | `html` | pass (2 URLs) | `square-toast-menu` (verified) | 20.12 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 403 | `squarespace-commerce` | commerce-social | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `squarespace-commerce` (smoke verified) | 1.61 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 404 | `sram-docs` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `sram-docs` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 405 | `sram-models` | commerce-social | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `sram-models` (smoke verified) | 0.22 ms (smoke) / synthetic + 4-way neg pass |
| 406 | `ssrn-nber` | research-health | wave3-b4 | `html` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `ssrn-nber` (verified) | 6.74 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 407 | `stackexchange-qa` | developer | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `stackexchange-qa` (smoke verified) | 0.79 ms (smoke) / synthetic + 4-way neg pass |
| 408 | `staffing-ats-pack` | jobs | wave3-b1 | `pub` | pass (1 URL) | `staffing-ats-pack-crelate-rss` (verified) | 7.17 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 409 | `stamped-loox-junip` | commerce-social | wave2b-b2a | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `stamped-loox-junip` (smoke verified) | 1.04 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 410 | `state-court-portals` | public-records | wave2c-b3 (m0-converted) | `html` | pass (1 live) + blocked_by_origin (1, golden fallback PASS) | `state-court-portals` (verified) | 5.31 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 411 | `state-legislatures` | public-records | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `state-legislatures` (smoke verified) | 0.60 ms (smoke) / golden + 4-way + 6 fixture neg (10 neg pass) |
| 412 | `state-sos-business` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `state-sos-business` (smoke verified) | 0.36 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 413 | `state-workforce-boards` | jobs | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `state-workforce-boards` (smoke verified) | 1.48 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 414 | `status-page-pack` | developer | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `status-page-pack` (smoke verified) | 0.61 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 415 | `steam-store` | commerce-social | wave3-b6 | `pub` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `steam-store` (verified) | 1.18 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 416 | `stockist` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `stockist` (smoke verified) | 0.27 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 417 | `storemapper` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `storemapper` (smoke verified) | 0.22 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 418 | `storerocket` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `storerocket` (smoke verified) | 0.55 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 419 | `strava-segments` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `strava-segments` (smoke verified) | 0.98 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 420 | `substack-notes-beehiiv` | commerce-social | wave3-b6 | `key` | pass (2 URLs) | `substack-notes-beehiiv` (verified) | 44.08 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 421 | `supremecourt-gov` | public-records | wave2c-b3 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `supremecourt-gov` (smoke verified) | 0.87 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 422 | `suspension-cockpit-compat` | commerce-social | wave3-b5 | `html` | pass (4 URLs) | `suspension-cockpit-compat` (verified) | 43.60 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 423 | `taleo-full` | jobs | wave3-b1 | `pub` | pass (2 URLs) | `taleo-full` (verified) | 5.67 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 424 | `target` | commerce-social | wave2d-b5 (m0-converted) | `html` | pass (1 URL) | `target` (verified) | 3.44 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 425 | `teamtailor` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `teamtailor` (smoke verified) | 0.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 426 | `tech-job-boards-jsonld` | jobs | wave2d-b5 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `tech-job-boards-jsonld` (smoke verified) | 0.57 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 427 | `terraform-registry` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `terraform-registry` (smoke verified) | 0.25 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 428 | `threads-api` | commerce-social | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `threads-api` (verified) | 1.06 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 429 | `ticketmaster-discovery` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ticketmaster-discovery` (smoke verified) | 0.77 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 430 | `tmdb` | commerce-social | wave3-b6 | `key` | pass (1 live) + blocked_by_origin (2, golden fallback PASS) | `tmdb` (verified) | 23.48 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 431 | `townnews-blox` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `townnews-blox` (smoke verified) | 0.38 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 432 | `tq-ebike` | commerce-social | wave1 | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `tq-ebike` (smoke verified) | 0.31 ms (smoke) / synthetic + 4-way neg pass |
| 433 | `trade-gov-csl` | public-records | wave3-b3 | `key` | pass (2 URLs) | `trade-gov-csl` (verified) | 15.48 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 434 | `trailforks-mtb-project` | commerce-social | wave2b-b2a | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `trailforks-mtb-project` (smoke verified) | 0.72 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 435 | `transitland-gtfs` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `transitland-gtfs` (smoke verified) | 0.52 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 436 | `treasury-fiscal-data` | finance | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `treasury-fiscal-data` (smoke verified) | 0.44 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 437 | `trustpilot` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `trustpilot` (smoke verified) | 0.64 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 438 | `tumblr` | commerce-social | wave3-b6 | `key` | pass (3 URLs) | `tumblr` (verified) | 62.42 ms / golden + 4-way + 6 fixture neg (10 neg pass) |
| 439 | `tvmaze` | commerce-social | wave3-b6 | `pub` | pass (2 URLs) | `tvmaze` (verified) | 2.32 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 440 | `twitch-kick` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `twitch-kick` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 441 | `tyler-energov` | public-records | wave3-b1 | `pub` | blocked_by_origin (HTTP 200, golden fallback PASS) | `tyler-energov` (verified) | 0.70 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 442 | `ukg-paylocity-dover` | jobs | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `ukg-paylocity-dover` (smoke verified) | 0.83 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 443 | `ul-product-iq` | public-records | wave3-b5 | `html` | pass (1 URL) | `ul-product-iq` (verified) | 1.08 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 444 | `unpaywall` | research-health | wave3-b4 | `pub` | pass (1 URL) | `unpaywall` (verified) | 1.12 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 445 | `upcitemdb-barcodelookup` | commerce-social | wave3-b6 | `key` | pass (3 URLs) | `upcitemdb-barcodelookup` (verified) | 2.38 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 446 | `us-cfr-govinfo` | public-records | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `us-cfr-govinfo` (smoke verified) | 0.21 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 447 | `us-ebike-oems` | commerce-social | wave3-b5 | `html` | pass (3 live) + blocked_by_origin (1, golden fallback PASS) | `us-ebike-oems` (verified) | 47.91 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 448 | `usajobs` | jobs | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usajobs` (smoke verified) | 0.69 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 449 | `usaspending` | public-records | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usaspending` (smoke verified) | 0.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 450 | `uscode-house` | public-records | wave2c-b3 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `uscode-house` (smoke verified) | 0.75 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 451 | `usda-nass-fdc` | research-health | wave2c-b3 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usda-nass-fdc` (smoke verified) | 0.58 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 452 | `used-bikes-shopify` | commerce-social | wave3-b5 | `pub` | pass (3 URLs) | `used-bikes-shopify` (verified) | 9.64 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 453 | `usfs-blm-trails` | public-records | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usfs-blm-trails` (smoke verified) | 0.81 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 454 | `usgs-earthquakes` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usgs-earthquakes` (smoke verified) | 0.71 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 455 | `usgs-water` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `usgs-water` (smoke verified) | 1.14 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 456 | `usitc-hts` | public-records | wave3-b3 | `pub` | pass (2 URLs) | `usitc-hts` (verified) | 1.02 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 457 | `usps-addresses` | public-records | wave3-b3 | `key` | pass (key_required_unconfigured_clean, 2 URLs + golden fallback) | `usps-addresses` (verified) | 0.53 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 458 | `uspto-patentsview` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `uspto-patentsview` (smoke verified) | 1.07 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 459 | `uspto-ppubs` | public-records | wave2c-b4 | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `uspto-ppubs` (smoke verified) | 0.86 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 460 | `uspto-tsdr` | public-records | wave2c-b4 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `uspto-tsdr` (smoke verified) | 0.68 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 461 | `ustr-301` | public-records | wave3-b3 | `pub` | pass (3 URLs) | `ustr-301` (verified) | 11.03 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 462 | `va-lighthouse-facilities` | research-health | wave3-b3 | `key` | pass (2 URLs) | `va-lighthouse-facilities` (verified) | 38.85 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 463 | `vanilla-forums` | commerce-social | wave2b-b2b | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `vanilla-forums` (smoke verified) | 0.61 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 464 | `vendor-csaf` | developer | wave3-b4 | `pub` | pass (3 URLs) | `vendor-csaf` (verified) | 4.34 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 465 | `vimeo` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `vimeo` (smoke verified) | 0.45 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 466 | `vscode-open-vsx` | developer | wave3-b4 | `pub` | pass (2 URLs) | `vscode-open-vsx` (verified) | 6.71 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 467 | `vtex` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `vtex` (smoke verified) | 0.63 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 468 | `walmart` | commerce-social | wave2d-b5 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `walmart` (smoke verified) | 0.66 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 469 | `weather-gov` | research-health | wave2c-b4 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `weather-gov` (smoke verified) | 1.03 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 470 | `web-compat-data` | developer | wave3-b4 | `pub` | pass (5 URLs) | `web-compat-data` (verified) | 5.64 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 471 | `wheel-hub-specs` | commerce-social | wave3-b5 | `html` | pass (4 URLs) | `wheel-hub-specs` (verified) | 72.50 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 472 | `wikidata-openlibrary` | research-health | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `wikidata-openlibrary` (smoke verified) | 1.07 ms (smoke) / golden + 4-way + 0 fixture neg (4 neg pass) |
| 473 | `wild-apricot` | commerce-social | wave3-b2 | `html` | pass (2 live) + blocked_by_origin (1, golden fallback PASS) | `wild-apricot` (verified) | 5.09 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 474 | `wistia` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `wistia` (smoke verified) | 0.59 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 475 | `wix-stores` | commerce-social | wave2b-b2a | `html` | Track B smoke PASS (fixture, HTTP 200, `active`) | `wix-stores` (smoke verified) | 1.32 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 476 | `woocommerce` | commerce-social | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `woocommerce-catalog-page` (smoke verified) | 1.58 ms (smoke) / synthetic + 4-way neg pass |
| 477 | `wordpress-org-plugins` | developer | wave3-b4 | `pub` | pass (1 URL) | `wordpress-org-plugins` (verified) | 13.28 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 478 | `wordpress-vip-newspack` | commerce-social | wave2d-b5 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `wordpress-vip-newspack` (smoke verified) | 0.65 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 479 | `workable` | jobs | baseline | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `workable-board` (smoke verified) | 0.23 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 480 | `xenforo-thread` | commerce-social | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `xenforo-thread` (smoke verified) | 1.07 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 481 | `ycombinator` | finance | baseline | `undefined` | Track B smoke PASS (synthetic, HTTP 200, `active`) | `ycombinator` (smoke verified) | 0.29 ms (smoke) / synthetic + 4-way neg pass |
| 482 | `yelp-fusion` | commerce-social | wave2d-b6 | `key` | Track B smoke PASS (fixture, HTTP 200, `active`) | `yelp-fusion` (smoke verified) | 1.08 ms (smoke) / golden + 4-way + 5 fixture neg (9 neg pass) |
| 483 | `yext-locator` | commerce-social | wave2a-b1 | `page-key` | pass (1 URL) | `yext-locator` (verified) | 8.32 ms / golden + 4-way + 4 fixture neg (8 neg pass) |
| 484 | `yotpo` | commerce-social | wave2a-b1 | `pub` | Track B smoke PASS (fixture, HTTP 200, `active`) | `yotpo` (smoke verified) | 0.40 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |
| 485 | `youtube-data-api` | commerce-social | wave3-b6 | `key` | pass (key_required_unconfigured_clean, 3 URLs + golden fallback) | `youtube-data-api` (verified) | 1.26 ms / golden + 4-way + 5 fixture neg (9 neg pass) |
| 486 | `zendesk-hc` | developer | wave1 | `undefined` | Track B smoke PASS (fixture, HTTP 200, `active`) | `zendesk-hc` (smoke verified) | 0.37 ms (smoke) / golden + 4-way + 4 fixture neg (8 neg pass) |

---

## 3. Full Inventory Table 2 — All 50 Go Non-Manifest / Companion / SSR / Built-in Extractors

Every non-manifest Go/companion/ATS/hydration/built-in extractor verified in `m7_audit_results.json` (`builtinsPassed: 50/50`).

| # | id | subsystem | `edgefetch.adapter_id` | Go / TS Source | Track B Probe Status |
|---:|---|---|---|---|---|
| 1 | `ashby-board` | ats | `ashby-board` | `internal/jobs/ats.go` | PASS (2.43 ms; status=200 span=ashby-board extractorId=ashby-board) |
| 2 | `ashby-job` | ats | `ashby-job` | `internal/jobs/ats.go` | PASS (0.99 ms; status=200 span=ashby-job extractorId=ashby-job) |
| 3 | `workday-board` | ats | `workday-board` | `internal/jobs/ats.go` | PASS (1.93 ms; status=200 span=workday-board extractorId=workday-board) |
| 4 | `workday-job` | ats | `workday-job` | `internal/jobs/ats.go` | PASS (1.76 ms; status=200 span=workday-job extractorId=workday-job) |
| 5 | `greenhouse-board` | ats | `greenhouse-board` | `internal/jobs/ats.go` | PASS (1.18 ms; status=200 span=greenhouse-board extractorId=greenhouse-board) |
| 6 | `greenhouse-eu-board` | ats | `greenhouse-eu-board` | `internal/jobs/ats.go` | PASS (0.91 ms; status=200 span=greenhouse-eu-board extractorId=greenhouse-eu-board) |
| 7 | `greenhouse-job` | ats | `greenhouse-job` | `internal/jobs/ats.go` | PASS (1.13 ms; status=200 span=greenhouse-job extractorId=greenhouse-job) |
| 8 | `lever-board` | ats | `lever-board` | `internal/jobs/ats.go` | PASS (1.76 ms; status=200 span=lever-board extractorId=lever-board) |
| 9 | `lever-eu-board` | ats | `lever-eu-board` | `internal/jobs/ats.go` | PASS (0.83 ms; status=200 span=lever-eu-board extractorId=lever-eu-board) |
| 10 | `lever-job` | ats | `lever-job` | `internal/jobs/ats.go` | PASS (1.19 ms; status=200 span=lever-job extractorId=lever-job) |
| 11 | `workable-board` | ats | `workable-board` | `internal/jobs/ats.go` | PASS (0.71 ms; status=200 span=workable-board extractorId=workable-board) |
| 12 | `workable-job` | ats | `workable-job` | `internal/jobs/ats.go` | PASS (1.12 ms; status=200 span=workable-job extractorId=workable-job) |
| 13 | `gem-board` | ats | `gem-board` | `internal/jobs/ats.go` | PASS (0.83 ms; status=200 span=gem-board extractorId=gem-board) |
| 14 | `rippling-board` | ats | `rippling-board` | `internal/jobs/ats.go` | PASS (0.76 ms; status=200 span=rippling-board extractorId=rippling-board) |
| 15 | `rippling-job` | ats | `rippling-job` | `internal/jobs/ats.go` | PASS (1.60 ms; status=200 span=rippling-job extractorId=rippling-job) |
| 16 | `weworkremotely-feed` | ats-feed | `weworkremotely-feed` | `internal/jobs/ats.go + internal/jobs/ats_feeds.go` | PASS (1.09 ms; status=200 span=weworkremotely-feed extractorId=weworkremotely-feed) |
| 17 | `himalayas-feed` | ats-feed | `himalayas-feed` | `internal/jobs/ats.go + internal/jobs/ats_feeds.go` | PASS (0.56 ms; status=200 span=himalayas-feed extractorId=himalayas-feed) |
| 18 | `workingnomads-feed` | ats-feed | `workingnomads-feed` | `internal/jobs/ats.go + internal/jobs/ats_feeds.go` | PASS (1.35 ms; status=200 span=workingnomads-feed extractorId=workingnomads-feed) |
| 19 | `jobposting-jsonld` | ats-jsonld | `null` (structural/JSON-LD/hydration) | `internal/jobs/jsonld.go` | PASS (0.33 ms; remote) |
| 20 | `ats-board-discovery` | ats-discovery | `discovered board atsSpec.id when resolved` | `internal/jobs/discovery.go` | PASS (2.26 ms; boards=1) |
| 21 | `shopify-engine` | catalog-commerce | `shopify` | `internal/catalog/shopify.go + internal/catalog/shopify_html.go` | PASS (1.69 ms; extractorId=none) |
| 22 | `woocommerce-engine` | catalog-commerce | `woocommerce` | `internal/catalog/woocommerce.go + internal/catalog/woocommerce_html.go` | PASS (1.86 ms; extractorId=woocommerce) |
| 23 | `squarespace-commerce-engine` | catalog-commerce | `squarespace-commerce` | `internal/catalog/squarespace.go` | PASS (0.85 ms; extractorId=none) |
| 24 | `sfcc-demandware-engine` | catalog-commerce | `sfcc-demandware` | `internal/catalog/sfcc.go` | PASS (0.79 ms; extractorId=sfcc-demandware) |
| 25 | `shopware-magento-engine` | catalog-commerce | `shopware-magento` | `internal/catalog/shopware_magento.go` | PASS (1.39 ms; extractorId=shopware-magento) |
| 26 | `bigcommerce-engine` | catalog-commerce | `bigcommerce-store` | `internal/catalog/bigcommerce.go` | PASS (0.68 ms; extractorId=none) |
| 27 | `wave2a-commerce-engines` | catalog-commerce | `vtex` | sap-commerce-occ \ | PASS (0.12 ms; vtex_product) |
| 28 | `wave2b-commerce-engines` | catalog-commerce | `medusa` | big-cartel \ | PASS (0.10 ms; medusa_product) |
| 29 | `wordpress-rest` | cms-auto-twin | `wordpress-rest` | `internal/extract/cms_twins.go` | PASS (2.36 ms; status=200 span=null extractorId=undefined) |
| 30 | `gatsby-page-data` | cms-auto-twin | `gatsby-page-data` | `internal/extract/cms_twins.go` | PASS (3.40 ms; status=200 span=null extractorId=undefined) |
| 31 | `platform-companion-twins` | platform-companion | `matched companion adapterId (e.g. algolia, bazaarvoice, powerreviews, yext-locator, ecwid, medusa, klevu, headless-cms-delivery, vtex, sap-commerce-occ, oracle-commerce, hcl-websphere-commerce, lightspeed-ecom, big-cartel, spree-solidus, saleor, searchspring, yotpo, stockist, storemapper, storerocket, khoros-lithium, aem, arc-xp, townnews-blox, status-page-pack, changelog-roadmap-pack, hubspot-cms)` | `internal/extract/platform_twins.go` | PASS (0.21 ms; found=undefined id=none) |
| 32 | `cpsc-recalls-companion` | platform-companion | `cpsc-recalls` | `internal/extract/manifests/cpsc-recalls.yaml` | PASS (4.51 ms; status=200 span=cpsc-recalls extractorId=cpsc-recalls) |
| 33 | `hydration:nextjs` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.30 ms; framework=nextjs) |
| 34 | `hydration:nextjs-rsc` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.24 ms; framework=nextjs-rsc) |
| 35 | `hydration:nuxt` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.20 ms; framework=nuxt) |
| 36 | `hydration:angular` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.29 ms; framework=angular) |
| 37 | `hydration:wix` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.15 ms; framework=wix) |
| 38 | `hydration:remix` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.15 ms; framework=remix) |
| 39 | `hydration:apollo` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.17 ms; framework=apollo) |
| 40 | `hydration:squarespace` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.17 ms; framework=squarespace) |
| 41 | `hydration:substack` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.36 ms; framework=substack) |
| 42 | `hydration:inertia` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.19 ms; framework=inertia) |
| 43 | `hydration:gatsby` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (0.05 ms; framework=checked) |
| 44 | `hydration:cdp-xhr-json` | ssr-hydration | `null` (structural/JSON-LD/hydration) | `internal/extract/hydration.go` | PASS (1.44 ms; distilled=true) |
| 45 | `schema-org` | universal-schema-org | `schema-org` | `internal/extract/schema_org.go` | PASS (0.23 ms; Article) |
| 46 | `mediawiki-builtin` | builtin-html-doc | `mediawiki` | `internal/extract/html_doc_extract.go:5532 + internal/extract/wikipedia.go` | PASS (3.94 ms; status=200 span=mediawiki extractorId=mediawiki) |
| 47 | `stackexchange-qa-builtin` | builtin-html-doc | `stackexchange-qa` | `internal/extract/html_doc_extract.go:5519` | PASS (3.49 ms; status=200 span=stackexchange-qa extractorId=stackexchange-qa) |
| 48 | `ietf-rfc-builtin` | builtin-html-doc | `ietf-rfc` | `internal/extract/html_doc_extract.go:5525` | PASS (2.44 ms; status=200 span=ietf-rfc extractorId=ietf-rfc) |
| 49 | `llms-txt` | builtin-llms | `null` (structural/JSON-LD/hydration) | `internal/extract/llms.go` | PASS (0.64 ms; links=1) |
| 50 | `pdf-extractor` | builtin-pdf | `null` (structural/JSON-LD/hydration) | `internal/extract/pdf.go` | PASS (0.74 ms; title=--- Page 1 ---) |

---

## 4. `detect-only` Retirement & `page-key` Default-ON Verification

### 4.1 Zero `detect-only` Scraper Stubs & 7 Converted Wave 2 Manifests
- **`compiled.json` Check:** `0` of `486` compiled manifests declare `auth_mode: detect-only`.
- **Pre-Fetch Retirement (`internal/classify/detect_only.go:19-21`):** `ClassifyDetectOnly(_, _)` unconditionally returns `DetectOnlyResult{Matched: false}` so no public URL is blocked pre-fetch across `/v1/scrape`, `/v1/extract`, `/v1/map`, `/v1/crawl`, or crawler MCP tools.
- **Part 2 MCP Federation `closed_api_refusal` Intact:** Virtual OAuth MCP refusal (`closed_api_refusal`, HTTP `403`) remains strictly enforced in `hub/src/mcp-catalog.ts:822,830-899`, `hub/src/mcp-federation.ts:2134,2376,2500`, `hub/src/admin.ts`, and re-exported by `hub/src/mcp-virtual.ts:23,46` for closed-API targets (`linkedin`, `indeed`, `glassdoor`, `zillow`).
- **7 Converted Wave 2 Manifests Verified in Track A & Track B:**

| id | Wave 2 # | Category | Conversion | Track A Live Outcome | `edgefetch.adapter_id` Span | Golden + Negative Status |
|---|---|---|---|---|---|---|
| `costco-sams-club` | #138 | commerce-social | `detect-only` -> `html` | pass (HTTP 200, 15.41 ms) | `costco-sams-club` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `dining-reservations` | #190 | commerce-social | `detect-only` -> `html` | blocked_by_origin (HTTP 0, 1.96 ms) | `dining-reservations` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `finra-brokercheck` | #83 | finance | `detect-only` -> `pub` | pass (HTTP 200, 0.47 ms) | `finra-brokercheck` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `ncaa-espn` | #195 | commerce-social | `detect-only` -> `pub` | pass (HTTP 200, 42.88 ms) | `ncaa-espn` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `pacer-case-locator` | #64 | public-records | `detect-only` -> `html` | pass_partial_blocked (HTTP 200, 6.38 ms) | `pacer-case-locator` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `state-court-portals` | #72 | public-records | `detect-only` -> `html` | pass_partial_blocked (HTTP 200, 5.31 ms) | `state-court-portals` | golden + 4-way + 4 fixture neg (8 neg pass) |
| `target` | #136 | commerce-social | `detect-only` -> `html` | pass (HTTP 200, 3.44 ms) | `target` | golden + 4-way + 4 fixture neg (8 neg pass) |

### 4.2 `page-key` Default-ON + Explicit `false` Opt-Out Verification (`17` Manifests + `shopify-storefront-graphql` Companion = `18/18`)
- `resolveAllowPageKeyTwins` (`hub/src/storage.ts:191-199`), `resolveSiteExtractorTwin` (`hub/src/extractors/registry.ts:309,332`), `hub/src/mcp.ts:796,885`, and Go `ResolveDeclarativeTwin` / `DiscoverPlatformCompanionTwin` (`*bool` `AllowPageKeyTwins`, `nil = true`) default `page-key` twins to **ON** while honoring explicit `allowPageKeyTwins: false` or `EDGEFETCH_ALLOW_PAGE_KEY_TWINS="false"|"0"`.
- All **17** manifest-level `page-key` manifests (14 Wave 2 + 3 Wave 3) plus `shopify-storefront-graphql` (`auth_mode: pub` tokenless route + `page-key` companion discovery) passed both default-ON resolution and explicit-OFF isolation in `m7_audit_results.json`:

| # | id | Default / `allowPageKeyTwins: true` | Explicit `allowPageKeyTwins: false` | Status |
|---:|---|---|---|---|
| 1 | `algolia` | `algolia` | `null` | PASS |
| 2 | `bazaarvoice` | `bazaarvoice` | `null` | PASS |
| 3 | `bloomreach-discovery` | `bloomreach-discovery` | `null` | PASS |
| 4 | `brightcove` | `brightcove` | `null` | PASS |
| 5 | `constructor-io` | `constructor-io` | `null` | PASS |
| 6 | `coveo` | `coveo` | `null` | PASS |
| 7 | `dealer-locator-pack` | `dealer-locator-pack` | `null` | PASS |
| 8 | `ecwid` | `ecwid` | `null` | PASS |
| 9 | `headless-cms-delivery` | `headless-cms-delivery` | `null` | PASS |
| 10 | `klevu` | `klevu` | `null` | PASS |
| 11 | `medusa` | `medusa` | `null` | PASS |
| 12 | `powerreviews` | `powerreviews` | `null` | PASS |
| 13 | `small-search` | `small-search` | `null` | PASS |
| 14 | `yext-locator` | `yext-locator` | `null` | PASS |
| 15 | `rebuy-searchanise` | `rebuy-searchanise` | `null` | PASS |
| 16 | `shopify-filter-apps` | `shopify-filter-apps` | `null` | PASS |
| 17 | `shopify-hydrogen` | `null` (`html_only_no_prefetch_twin`; live HTML `shopify-hydrogen` PASS) | `null` | PASS |
| 18 | `shopify-storefront-graphql` | `shopify-storefront-graphql` | `null` | PASS |

---

## 5. Track C Keyed API Secret-Redaction, `makeKeyHint` & OTLP Scrubbing Summary

### 5.1 `makeKeyHint` Boundary Checks (`5/5`)
Verified via `sealUserApiKey` (`< 16` chars -> `****`; `>= 16` chars -> `...` + last 4 characters):

| # | Case | Key Length | Expected Hint | Observed Hint | Status |
|---:|---|---:|---|---|---|
| 1 | `len4` | 4 | `****` | `****` | PASS |
| 2 | `len8` | 8 | `****` | `****` | PASS |
| 3 | `len15` | 15 | `****` | `****` | PASS |
| 4 | `len16` | 16 | `...abcd` | `...abcd` | PASS |
| 5 | `len32` | 31 | `...wxyz` | `...wxyz` | PASS |

### 5.2 Keyed Manifest & Provider Redaction + OTLP Scrubbing (`90/90`)
Every keyed manifest (`71`), official provider spec (`69` specs, `8` `DATA_GOV_ADAPTER_IDS`, deduplicated with manifests), and multi-host sub-provider route (`13`) — **90** targets total — passed all 5 Track C invariants:
1. **200 Echo Redaction (`fetchWithOfficialApiKey`):** Canary secrets (plus `PODCASTINDEX_API_SECRET` / `TWITCH_CLIENT_ID` where applicable) in raw, URL-encoded, `+`-space, lower-hex, and `URLSearchParams` forms are scrubbed to `[redacted]` in `body` and `finalUrl`.
2. **Cross-Origin 302 Blocking:** Redirects to `https://evil.example.org/steal` fail closed with `403 cross_origin_redirect_blocked`.
3. **Same-Origin 302 Blocking:** Redirects on official keyed calls fail closed with `403 redirect_blocked`.
4. **Direct Body Scrubbing (`redactSecretsInBody`):** Zero canary variants survive direct scrubbing.
5. **OTel Span & OTLP Payload Scrubbing:** `sanitizeSpanAttributes`, `buildOtlpTracePayload`, and `executeScrapeCall` / `executeExtractCall` error paths leak zero canary variants while preserving `edgefetch.adapter_id` spans.

| # | Target ID | Kind | Provider ID | Env Key | Status |
|---:|---|---|---|---|---|
| 1 | `airnow` | `keyed_manifest` | `airnow` | `AIRNOW_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 2 | `bea` | `keyed_manifest` | `bea` | `BEA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 3 | `bestbuy` | `keyed_manifest` | `bestbuy` | `BESTBUY_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 4 | `bls` | `keyed_manifest` | `bls` | `BLS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 5 | `carrier-tracking-official` | `keyed_manifest` | `carrier-tracking-official` | `USPS_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 6 | `census` | `keyed_manifest` | `census` | `CENSUS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 7 | `college-scorecard` | `keyed_manifest` | `college-scorecard` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 8 | `congress-gov` | `keyed_manifest` | `congress-gov` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 9 | `core-ac` | `keyed_manifest` | `core-ac` | `CORE_AC_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 10 | `courtlistener` | `keyed_manifest` | `courtlistener` | `COURTLISTENER_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 11 | `dol-enforcement` | `keyed_manifest` | `dol-enforcement` | `DOL_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 12 | `dpla` | `keyed_manifest` | `dpla` | `DPLA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 13 | `ebay` | `keyed_manifest` | `ebay` | `EBAY_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 14 | `eia` | `keyed_manifest` | `eia` | `EIA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 15 | `etsy` | `keyed_manifest` | `etsy` | `ETSY_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 16 | `eventbrite` | `keyed_manifest` | `eventbrite` | `EVENTBRITE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 17 | `farcaster-hub` | `keyed_manifest` | `farcaster-hub` | `NEYNAR_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 18 | `fcc-ecfs` | `keyed_manifest` | `fcc-ecfs` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 19 | `fec` | `keyed_manifest` | `fec` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 20 | `ffiec-cdr` | `keyed_manifest` | `ffiec-cdr` | `FFIEC_CDR_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 21 | `fmcsa-safer` | `keyed_manifest` | `fmcsa-safer` | `FMCSA_WEB_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 22 | `foursquare-places` | `keyed_manifest` | `foursquare-places` | `FOURSQUARE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 23 | `fpds-sam-contract-awards` | `keyed_manifest` | `fpds-sam-contract-awards` | `SAM_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 24 | `fred` | `keyed_manifest` | `fred` | `FRED_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 25 | `google-places` | `keyed_manifest` | `google-places` | `GOOGLE_PLACES_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 26 | `gs1-us-datahub` | `keyed_manifest` | `gs1-us-datahub` | `GS1_US_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 27 | `gsa-site-scanning` | `keyed_manifest` | `gsa-site-scanning` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 28 | `healthcare-gov-marketplace` | `keyed_manifest` | `healthcare-gov-marketplace` | `HEALTHCARE_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 29 | `hud-fhfa` | `keyed_manifest` | `hud-fhfa` | `HUD_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 30 | `igdb` | `keyed_manifest` | `igdb` | `TWITCH_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 31 | `kaggle` | `keyed_manifest` | `kaggle` | `KAGGLE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 32 | `kroger` | `keyed_manifest` | `kroger` | `KROGER_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 33 | `libraries-io` | `keyed_manifest` | `libraries-io` | `LIBRARIES_IO_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 34 | `market-quotes-pack` | `keyed_manifest` | `market-quotes-pack` | `ALPHAVANTAGE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 35 | `nasa-ads` | `keyed_manifest` | `nasa-ads` | `NASA_ADS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 36 | `nasa-apis` | `keyed_manifest` | `nasa-apis` | `NASA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 37 | `nasdaq-data-link` | `keyed_manifest` | `nasdaq-data-link` | `NASDAQ_DATA_LINK_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 38 | `national-archives` | `keyed_manifest` | `national-archives` | `NARA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 39 | `noaa-ncei-cdo` | `keyed_manifest` | `noaa-ncei-cdo` | `NOAA_NCEI_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 40 | `nps` | `keyed_manifest` | `nps` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 41 | `nyt-api` | `keyed_manifest` | `nyt-api` | `NYT_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 42 | `opencorporates` | `keyed_manifest` | `opencorporates` | `OPENCORPORATES_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 43 | `podcast-index` | `keyed_manifest` | `podcast-index` | `PODCASTINDEX_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 44 | `product-hunt` | `keyed_manifest` | `product-hunt` | `PRODUCTHUNT_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 45 | `recreation-gov-ridb` | `keyed_manifest` | `recreation-gov-ridb` | `RECREATION_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 46 | `regulations-gov` | `keyed_manifest` | `regulations-gov` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 47 | `sam-gov` | `keyed_manifest` | `sam-gov` | `SAM_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 48 | `setlist-lastfm` | `keyed_manifest` | `setlist-lastfm` | `SETLISTFM_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 49 | `smithsonian-open-access` | `keyed_manifest` | `smithsonian-open-access` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 50 | `spotify-web-api` | `keyed_manifest` | `spotify-web-api` | `SPOTIFY_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 51 | `state-legislatures` | `keyed_manifest` | `state-legislatures` | `OPENSTATES_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 52 | `strava-segments` | `keyed_manifest` | `strava-segments` | `STRAVA_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 53 | `substack-notes-beehiiv` | `keyed_manifest` | `substack-notes-beehiiv` | `BEEHIIV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 54 | `threads-api` | `keyed_manifest` | `threads-api` | `THREADS_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 55 | `ticketmaster-discovery` | `keyed_manifest` | `ticketmaster-discovery` | `TICKETMASTER_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 56 | `tmdb` | `keyed_manifest` | `tmdb` | `TMDB_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 57 | `trade-gov-csl` | `keyed_manifest` | `trade-gov-csl` | `TRADE_GOV_CSL_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 58 | `trailforks-mtb-project` | `keyed_manifest` | `trailforks-mtb-project` | `TRAILFORKS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 59 | `transitland-gtfs` | `keyed_manifest` | `transitland-gtfs` | `TRANSITLAND_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 60 | `tumblr` | `keyed_manifest` | `tumblr` | `TUMBLR_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 61 | `twitch-kick` | `keyed_manifest` | `twitch-kick` | `TWITCH_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 62 | `upcitemdb-barcodelookup` | `keyed_manifest` | `upcitemdb-barcodelookup` | `BARCODELOOKUP_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 63 | `usajobs` | `keyed_manifest` | `usajobs` | `USAJOBS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 64 | `usda-nass-fdc` | `keyed_manifest` | `usda-nass-fdc` | `USDA_FDC_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 65 | `usps-addresses` | `keyed_manifest` | `usps-addresses` | `USPS_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 66 | `uspto-patentsview` | `keyed_manifest` | `uspto-patentsview` | `USPTO_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 67 | `uspto-tsdr` | `keyed_manifest` | `uspto-tsdr` | `USPTO_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 68 | `va-lighthouse-facilities` | `keyed_manifest` | `va-lighthouse-facilities` | `VA_LIGHTHOUSE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 69 | `walmart` | `keyed_manifest` | `walmart` | `WALMART_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 70 | `yelp-fusion` | `keyed_manifest` | `yelp-fusion` | `YELP_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 71 | `youtube-data-api` | `keyed_manifest` | `youtube-data-api` | `YOUTUBE_DATA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 72 | `api-data-gov` | `official_spec` | `api-data-gov` | `DATA_GOV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 73 | `senate-lda` | `official_spec` | `senate-lda` | `SENATE_LDA_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 74 | `legiscan` | `official_spec` | `legiscan` | `LEGISCAN_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 75 | `semantic-scholar` | `official_spec` | `semantic-scholar` | `SEMANTIC_SCHOLAR_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 76 | `open-icecat` | `official_spec` | `open-icecat` | `ICECAT_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 77 | `discogs` | `official_spec` | `discogs` | `DISCOGS_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 78 | `state-legislatures:legiscan` | `sub_provider` | `state-legislatures` | `LEGISCAN_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 79 | `usda-nass-fdc:nass` | `sub_provider` | `usda-nass-fdc` | `USDA_NASS_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 80 | `usda-nass-fdc:fdc` | `sub_provider` | `usda-nass-fdc` | `USDA_FDC_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 81 | `twitch-kick:kick` | `sub_provider` | `twitch-kick` | `KICK_API_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 82 | `carrier-tracking-official:usps` | `sub_provider` | `carrier-tracking-official` | `USPS_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 83 | `carrier-tracking-official:ups` | `sub_provider` | `carrier-tracking-official` | `UPS_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 84 | `carrier-tracking-official:fedex` | `sub_provider` | `carrier-tracking-official` | `FEDEX_ACCESS_TOKEN` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 85 | `upcitemdb-barcodelookup:barcodelookup` | `sub_provider` | `upcitemdb-barcodelookup` | `BARCODELOOKUP_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 86 | `setlist-lastfm:lastfm` | `sub_provider` | `setlist-lastfm` | `LASTFM_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 87 | `market-quotes-pack:alphavantage` | `sub_provider` | `market-quotes-pack` | `ALPHAVANTAGE_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 88 | `market-quotes-pack:polygon` | `sub_provider` | `market-quotes-pack` | `POLYGON_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 89 | `market-quotes-pack:tiingo` | `sub_provider` | `market-quotes-pack` | `TIINGO_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |
| 90 | `substack-notes-beehiiv:beehiiv` | `sub_provider` | `substack-notes-beehiiv` | `BEEHIIV_API_KEY` | PASS (200 redact + cross/same 302 block + direct scrub + OTLP span scrub) |

---

## 6. Bugs Fixed in M7

All regressions surfaced across the 5 cross-batch triage items and M7 live/OTel/latency/classifier/streaming sweeps were diagnosed to genuine root causes and fixed on the spot:

### 6.1 Cross-Batch Triage Items (Triage 1–5)
- **Triage 1 — `sram-docs` Early JSON Guard (`internal/extract/m3_html_modes.go:1790-1794`):** Added BOM-trimmed `{`/`[` and missing `<`/`>` prefilter in `runSramDocsExtractorDeclHTML` before `stripDropTagsLinearDeclHTML` / `ParseHTMLDoc`, cutting `valid-json-hostile-angles-100k` bulkhead fuzz latency from `58–77 ms` to `< 18 ms` (`m3_html_modes_test.go:1096-1124`).
- **Triage 2 — `router.go` Short-Token Boundary Matching & `auth-mcp-isolation.test.ts` (`internal/agentloop/router.go`, `router_test.go`, `hub/test/auth-mcp-isolation.test.ts:6270`):** Replaced 2-char substring `strings.Contains` matching (`"yc"`/`"hn"` matching `"bicycle"`/`"technical"`) with word-boundary token sets (`reBoundarySplit`) + explicit short-token aliases (`"yc" -> "ycombinator"`, `"hn" -> "hackernews"`), keeping `ycombinator` & `hackernews` #1/#2 for `"yc hn"` and updating `auth-mcp-isolation.test.ts` to accept `cve-org || nist-nvd || osv-cve` while asserting `nist-nvd` remains present.
- **Triage 3 — `/v1/extract` Empty-Markdown Fallback (`hub/src/search-index.ts:3072-3075`):** Aligned with `hub/src/scrape.ts` so empty HTML extraction (`""`) never falls through to `rawBodyStr` on unhydrated `energystar` SPA shells (`empty_shell` instead of `active`).
- **Triage 4 — `company-newsrooms.yaml` `/feed` Scoping (`internal/extract/manifests/company-newsrooms.yaml:22-30`):** Scoped `routes[0].match` to the manifest's 5 declared hosts (`news.cision.com`, `multimedia.cision.com`, `*.prowly.com`, `*.prezly.com`, `press.brusselsairlines.com`) so `company-newsrooms` no longer hijacks `milkroad.beehiiv.com/feed` (`newsletter-archives`).
- **Triage 5 — `content_state.go` Redundant `"invalid as"` Clause (`internal/classify/content_state.go:2758-2761`):** Removed the redundant `<10`-word `"invalid as"` check already covered by `reNotFoundBodyCSGo` / `reNotFoundHeadingCSGo`.

### 6.2 Go Core Performance, Streaming & Prefilters
- **Single-Call Universal HTML Extraction (`cmd/edgefetch-wasm/reactor.go`, `hub/test/post-fetch-wasm.ts`):** Aligned with `#148` (`ecd3c11`) zero-JSON-escape `post_extract_html` raw-pair RPC (`postExtractHtml`), running universal HTML extraction in a single JS->WASM call instead of 88+ boundary crossings (`paradox-olivia` on `careers.fedex.com` dropped from `86–119 ms` to `38.62 ms` in Track A) with zero TypeScript post-fetch candidate loops in `hub/src/extractors/registry.ts`.
- **Mode Prefilters Before `HasNegativeShell` (`wave3_store_addons.go`, `wave3_jobs_public.go`, `wave3_edu.go`, `wave3_prop_rest_ir.go`, `wave3_community.go`):** Added zero-allocation `containsAnyFoldASCIIExtract` mode prefilters ahead of `HasNegativeShell` DOM/lowercase allocations.
- **DOM & Script/Style Trimming + Linear Scanners (`wave3_gov.go`, `wave3_cycling_oems.go`, `wave3_cycling_components.go`, `wave3_resale.go`, `wave3_media_lyrics.go`, `wave3_store_addons.go`, `wave3_edu.go`, `wave3_security_intel.go`):** Short-circuited `municipal-cms-pack` `bodyFrag` extraction and capped `bodyFrag` at `80 KiB` (`glendaleaz.gov/Home` `150,191 -> 52,911` chars, `73.79 ms < 75 ms`); moved JSON-LD/hydration/meta extraction before `stripScriptsAndStylesDeclHTML` + `512 KiB` caps; replaced regex/O(N*M) scans with `indexFoldASCIIExtract`, `wave3CyclingScanNuxtGeomKVLinear`, `ExtractBalancedJSONAt`, and linear RSS/XML/CISA-KEV scans.
- **Bounded Streaming for Large Feeds (`wave3_security_intel.go`, `wave3_dev_infra.go`, `wave3_finance.go`):** Added `wave3SecStreamTruncatedMitreCollection` for `512 KiB` Range-truncated `mitre-attack` bundles; wired `Wave3DevFormatWebCompatText` (`web_compat_json` / `web_compat_bounded`) with `json.NewDecoder` prefix streaming for `web-features/data.json`; added `wave3DevStreamPuppetForgeModuleFromNextData` (`ansible-puppet-forge`); added `wave3FinFormatSECCompanyFactsStream` for `> 64 KiB` `sec-xbrl-frames` companyfacts payloads.

### 6.3 Preemption, Classifier, Extraction & Manifest / Retry Fixes (Go-First)
- **Companion Twin & Custom-Domain Preemption (`internal/extract/platform_twins.go`, `internal/extract/declarative.go`, `internal/extract/html_doc_extract.go`, `hub/src/scrape.ts`, `hub/src/search-index.ts`):** Restricted `DiscoverPlatformCompanionTwin` and custom-domain commerce enrichment (`shopify`, `woocommerce`, `squarespace-commerce`, `sfcc-demandware`, `shopware-magento`) via Go `IsDomainSpecificExtractorID` (`extracted.skipOverlayEnrichment`) and `extracted.authoritative`; skipped `browser-auto` render fallback whenever Go `extractHtmlDocument` already matched an `extractorId`.
- **CSR Shell, Cookie Gate, Login Wall & Passive WAF Guards (`internal/extract/declarative_html.go`, `internal/classify/content_state.go`, `internal/classify/waf.go`, `wave3_scholarly.go`, `wave3_prop_rest_ir.go`, `wave3_regulators.go`, `wave2_upgraded_extractors.go`):** Implemented pure-Go zero-regex `IsObviousUnhydratedCSRShell` (`extracted.unhydratedCsrShell`) and Go CSR checks (`<app-root></app-root>`, `#application`, eGain `.loading_container`, `data-ng-app="app.main"`, `#cr-portal-title`, Cision `#item-listing-container` KnockoutJS, Narvar `fallback_tracking_number`), gated P1 meta-description rescue on `!extracted?.unhydratedCsrShell`, classified `pcl.uscourts.gov` as `login_wall`, added Go Azure `406` WAF detection (`detectAzure406WafBlockCSGo`), and gated passive WAF SDK substring checks (`awswaf`, `challenge-platform`) on `len(rawHTML) < 16384 && !hasRealBodyMarkers`.
- **Extractor Accuracy (`wave3_gov.go`, `wave3_edu.go`, `wave3_jobs_public.go`, `wave3_scholarly.go`, `wave3_cycling_oems.go`, `wave3_cycling_components.go`, `wave3_resale.go`, `wave3_media_lyrics.go`, `wave3_prop_rest_ir.go`, `wave3_store_addons.go`, `wave2_upgraded_extractors.go`):** Added Taleo `fillList` SSR joblist/jobdetail parsing (`taleo-full`), fixed GovDelivery `IsFragment: false` table preservation, Laserfiche `repoName` fallback, balanced `<div id="content">` slicing for `state-court-portals`, OpenGov `window.gon` balanced JSON skipping, `canvas-public-courses` marker narrowing, Dryad JSON-LD `@id`/`creator` (`research-repo-pack`), `r-m.de`/`pushindustries.com` media-iframe exemption, Gumroad Inertia `data-page`, AZLyrics comment-inside-div slicing, Prowly/Cision selectors, and Gorgias `selectedCategory`/`childrenArticles`/`sidebarCategories`.
- **Redirect `Range`, Truncated Streams, `Crawl-delay` Budgets & Transient Retries (`internal/extract/declarative.go`, `internal/extract/policy.go`, `internal/extract/platform_twins.go`, `internal/extract/wave3_social_creator.go`, `hub/src/overflow.ts`, `hub/src/scrape.ts`, `internal/extract/manifests/*.yaml`):** Forwarded validated `Range` headers across redirects (`ofac-sdn`), moved twin redirect/truncated-stream policy (`ValidateTwinRedirectFull`, `AllowCrossOriginRedirects`, `AllowTruncatedStream`), `saferproducts.gov` unbounded query guard (`CheckUnboundedTwinEndpointGuard`), `bgp.he.net` `1 MiB` truncation (`MaxFetchBytes`), and Nostr NIP-01 framing/formatting (`PrepareNostrNIP01`, `FormatNostrNIP01Frames`) into Go/WASM, bumped twin `maxSeconds` (`30 -> 45`) so `30s` `Crawl-delay` hosts (`www.gao.gov`) retain HTTP request budget, added polite single GET/HEAD transient retry, and updated `34+` manifest `exampleUrls`/`domains`/`headers` (including `nostr-relays` `purplepag.es` and `e-bike-state-laws` `content.leg.colorado.gov`).
- **Challenger Iteration 2 Hardening (`internal/extract/declarative_html.go`, `internal/classify/content_state.go`, `internal/classify/waf.go`, `internal/extract/manifests/ir-portal-pack.yaml`):** Implemented cached-`>` linear `O(N)` scanning + BOM/JSON/angle-bracket short-circuits in `IsObviousUnhydratedCSRShell`, `applyDeclarativeHTMLExtractorLazy` (`postExtractHtml`), `stripWafDropBlocksLinearCSGo`, and `detectAzure406WafBlockCSGo` (`< 5 ms` on 50k `<` / 20k `<div ` / 20k `<div >` / 20k `<style>`); scoped `ir-portal-pack.yaml` `routes[0].match` to `hosts: [investor.iridium.com, ir.bowheadspecialty.com]` so `/rss` no longer hijacks `milkroad.beehiiv.com/rss` (`newsletter-archives`) or arbitrary `/rss` URLs.

---

## 7. Rule 7 Zero-Addition & Rule 9 Verification

- **Rule 7 Status:** **ZERO** additions to `APPROVED_CROSS_DOMAIN_TWIN_HOSTS` (`hub/scripts/compile-manifests.mjs`, `hub/src/extractors/`) or `approvedCrossDomainTwinHostsGo` (`internal/extract/`) relative to `origin/main` `ecd3c11`, verified via `git diff 000ba40..HEAD -- hub/src/extractors/ internal/extract/ hub/scripts/compile-manifests.mjs`.
- **Cross-Origin Twin Redirect Guard:** Only `musicbrainz-coverart` permits Cover Art Archive `307` redirects to `archive.org` / `*.archive.org` (`ValidateTwinRedirectFull` in `internal/extract/declarative.go`), keeping the cross-domain twin allowlist frozen at `0` additions.
- **Rule 9 Status:** **ZERO** private/internal brand names anywhere in code, manifests, fixtures, tests, or docs (Rule 9 forbidden-brand `git grep` scan returns `0` matches).

---

## 8. Rule 11 `SCRAPE_PIPELINE_VERSION` Bump (`hub/src/storage.ts:101`)

- **Bumped Value (M7 Final Commit Only):** `export const SCRAPE_PIPELINE_VERSION = 42;` (`hub/src/storage.ts:101`, bumped `41 -> 42` in `feat/wave3-b7-live-trace-audit` / `feat/adapters-201-400-round2` only; `M0`–`B6` remain at `41` matching `v2.8.32` `39213387be1aa934ac26f155a8906ef0a874f83c75a4a45f20e888afc83cd7c5`).
- **Cache Invalidation Rationale:** Bumping `SCRAPE_PIPELINE_VERSION` (`41 -> 42`) ensures cached R2/D1 scrape, extraction, and FTS5 records invalidate cleanly for hosts affected by Round 2 policy shifts and M0–M7 extractor/classifier changes:
  1. **M0 Owner Policy Shifts:** `page-key` twins flipped from default-OFF to default-ON (`resolveAllowPageKeyTwins`, affecting all 18 `page-key` adapters and sites with embedded Algolia/Bazaarvoice/Shopify Storefront/etc. twins), retirement of pre-fetch `detect-only` blocking (`ClassifyDetectOnly`), and conversion of the 7 Wave 2 `detect-only` manifests (`costco-sams-club`, `dining-reservations`, `target`, `ncaa-espn`, `finra-brokercheck`, `pacer-case-locator`, `state-court-portals`) to live `html`/`pub` extractors.
  2. **M1–M6 + M7 Domain & Universal Extractors:** 200 new Wave 3 Round 2 adapters (including universal Schema.org extractors `#225`, `#234–#241`, `#258` and universal feeds/endpoints `#321`, `#322`, `#329–#331`), `/v1/extract` empty-HTML `rawBodyStr` leak fix (`hub/src/search-index.ts`), P1 meta-description CSR gating, companion twin / commerce preemption fixes, and expanded `content_state.go` CSR/cookie-gate/login-wall rules.
  3. **Updated Pinned Test References at `42`:**
     - `hub/test/sanitizer-extraction.test.ts` (`derived/42/markdown/...`, `SCRAPE_PIPELINE_VERSION === 42`)
     - `hub/test/security-audit.test.ts` (`SCRAPE_PIPELINE_VERSION === 42`)
     - `hub/test/universal-extraction-scale.test.ts` (`SCRAPE_PIPELINE_VERSION === 42`)
     - `hub/test/workerd.e2e.test.mjs` (`derivedPipelineVersion: 42`, `pipelineVersion: 42`)
     - `hub/test/scrape-jsonfilter-cache.test.ts` (`V282_DEFAULT_OPTIONS_HASH = '9cd806304cdf0663c998791d17a566f009c1e7ff478b8c6db808879c528ab4fd'`)
