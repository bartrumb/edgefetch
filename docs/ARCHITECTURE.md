# EdgeFetch Code Architecture Map

This document is the visual, code-level map of EdgeFetch: how the Go engine, the WASI WebAssembly module, the Cloudflare Worker hub, and the sandboxed worker nodes fit together, which package owns which invariant, and where security boundaries sit.

- For package-spanning invariants and "why does this look unusual?" notes, read [INTERNALS.md](INTERNALS.md).
- For the exact WebSocket and HTTP wire envelopes between Hub and Node, read [PROTOCOL.md](PROTOCOL.md).
- For the threat model and past review findings, read [SECURITY.md](../SECURITY.md) and [SECURITY-LOG.md](SECURITY-LOG.md).
- All 7 SVG diagrams are generated deterministically by [make-architecture-svgs.py](assets/make-architecture-svgs.py) (`python3 docs/assets/make-architecture-svgs.py`). They use a `1080px` viewBox with light/dark theme variables, pause animations by default, respect `prefers-reduced-motion`, and contain zero `<script>` tags.

---

## 1. Build Targets, Runtime Modes & the WASI Boundary

EdgeFetch is written once in Go with a single external Go dependency (`github.com/coder/websocket`, `CGO_ENABLED=0`) and compiled into **two distinct targets** so parsing, sanitization, classification, and policy can never drift between the native binary and Cloudflare Workers.

![01 · Build Targets, Runtime Modes & WASI Boundary](assets/arch/01-targets-wasm-boundary.svg)

**Key boundary rules:**
- `cmd/edgefetch-wasm` **never** imports `crypto/*`, `net/http`, `crypto/x509`, or `internal/fallbackroots` (Go's FIPS DRBG alone reserves ~32 MiB of static memory). Where crypto is needed on both sides, Go uses a `!wasip1` build tag (e.g., `internal/mcpfed/vault_crypto.go`) while the Worker executes WebCrypto on inputs prepared by Go.
- On Cloudflare's 128 MiB isolate ceiling, `cmd/edgefetch-wasm/reactor.go` caps Go heap via `debug.SetMemoryLimit(48 << 20)` and `hub/src/wasm-bridge.ts` recycles the WASI instance if linear memory exceeds `64 MiB` or a reply exceeds `8 MiB`.
- Lightweight management routes on the Worker avoid instantiating WASM so control-plane latency stays minimal.

---

## 2. Functional Go Package Map (4 `cmd/` + 60 `internal/`)

Every package in `cmd/` and `internal/` belongs to one of seven functional groups (with domain workflows shown above `crawl` and `extract`). Core-engine and WASI import boundaries are enforced via `go list` in `cmd/edgefetch/architecture_doc_test.go`.

![02 · Functional Go Package Map (64 Packages)](assets/arch/02-package-layers.svg)

---

## 3. Cloudflare Hub ↔ `AgentHubDO` ↔ Go Node Split (`relay` & `dispatch`)

The Cloudflare Worker **never fetches third-party web pages**. It authenticates callers, enforces scopes/quotas/access policies, holds secrets and storage (D1/R2/Workflows), and delegates page work to connected Go nodes over outbound WebSockets using two complementary protocols. That holds for the pictures of image-search results too (`hub/src/photo-cache.ts`): a node fetches each picture, with its own `robots.txt` check, per-host pause and dial-time address check, and uploads it to the Worker, which checks that the bytes are a picture with the declared SHA-256 and size, stores them in R2 under that hash, and serves them from R2 as a stream (`GET /v1/artifacts/<sha256>?format=image`). With no node connected, a result gets `photoSkipped: "no_node"` instead of a picture. The self-hosted Go hub is itself a fetcher and fetches pictures directly (`internal/hub/hubstore/photo_cache.go`). The two protocols:

1. **High-level `relay` (`hub/src/node-relay.ts` ↔ `internal/agent/relay.go`):** Used for `/v1/scrape`, `/v1/extract`, `/v1/map`, `/v1/jobs`, `/v1/company`, `/v1/catalog`, `/v1/interact`, and `/v1/crawl` (`/mcp` runs directly on the Worker and delegates tool calls via `relay` or `dispatch`). The node runs the request through its embedded Go hub (`cmd/edgefetch/hub_relay.go`) while secrets stay strictly on the Cloudflare Hub.
2. **Low-level `dispatch` (`hub/src/fetch-dispatch.ts` ↔ `internal/agent/agent.go`):** Used for raw `/fetch` batches, direct artifact uploads (`PUT /agent/artifacts/:blobSha256`), and large chunked `artifact-sets-v1` downloads (up to 256 MiB in 1 MiB blocks).

![03 · Cloudflare Hub ↔ AgentHubDO ↔ Go Node (relay & dispatch)](assets/arch/03-hub-node-relay-dispatch.svg)

---

## 4. Life of a Scrape Request & Adapter-First Decision Pipeline

Inside `internal/crawl/crawl.go` and `internal/extract`, every URL follows a strict, fail-closed pipeline. Redirects are handled manually hop-by-hop rather than by `net/http.Client` so every hop re-runs URL validation, `robots.txt`, pacing, and post-DNS peer checks.

![04 · Life of a Scrape Request & Adapter-First Decision Pipeline](assets/arch/04-scrape-decision-pipeline.svg)

---

## 5. Declarative YAML Adapter Pipeline (`internal/extract` + `internal/extract/dsl`)

EdgeFetch ships 442 declarative adapters under `internal/extract/adapters`. Adapters are pure data (YAML anchors, aliases, merge keys, and tags are rejected) and execute inside linear time and memory bounds.

![05 · Declarative YAML Adapter Pipeline](assets/arch/05-declarative-adapter-engine.svg)

---

## 6. Sandboxed Chromium & OS Privilege-Drop Confinement

On worker nodes and containers, untrusted web pages and headless Chromium are isolated behind multiple defense-in-depth boundaries (`internal/priv`, `internal/browser`, `deploy/seccomp/chromium-sandbox.json`, `scripts/all-in-one-entrypoint.sh`).

![06 · Sandboxed Chromium & OS Privilege-Drop Confinement](assets/arch/06-chromium-privilege-confinement.svg)

---

## 7. Storage, Tenant Isolation & Vault AAD Cryptography

Both the Cloudflare Hub (`hub/src/storage.ts`, D1, R2, Workflows) and the pure-Go self-hosted Hub (`internal/hub/hubstore`) enforce the same visibility partitioning and per-tenant AES-256-GCM secret storage (AAD binds user ID, row ID, and origin).

![07 · Storage, Tenant Isolation & Vault AAD Cryptography](assets/arch/07-storage-tenant-vault.svg)

---

## 8. Complete Codebase Directory Index

### `cmd/` — Binaries & Build Targets (4)

| Path | Role |
|---|---|
| `cmd/edgefetch` | Unified native binary: CLI (`cli.go`), stdio MCP (`mcp_stdio.go`), HTTP `/fetch` server (`main.go`), worker node (`--mode=agent`), self-hosted Go hub (`--mode=hub`), and relay adapter (`hub_relay.go`). |
| `cmd/edgefetch-wasm` | WASI WebAssembly reactor (`reactor.go`) exporting linear-memory JSON and raw-text RPC handlers consumed by `hub/src/wasm-bridge.ts`. Zero `crypto/*` or `net/http` imports. |
| `cmd/adaptercompile` | Native Go CLI entrypoint for compiling and validating declarative YAML adapters (`internal/adaptercompile`). |
| `cmd/adapterrecord` | Developer fixture-recording helper for capturing real adapter test payloads and redacting sensitive fields. |

### `internal/` — Go Packages (60)

| Layer | Package | Responsibility |
|---|---|---|
| **Control Plane & Auth** | `internal/hub` | Self-hosted pure-Go Hub HTTP/MCP server (`/v1/*`, `/mcp`, `/admin`, `/oauth/*`), batch scrape, crawl, challenge-finality (`challenge_final.go`), scrape envelope (`scrape_envelope.go`), plus sub-packages `internal/hub/hubauth` and `internal/hub/hubstore`. |
| **Control Plane & Auth** | `internal/hubrules` | Shared Hub policy, caller keys, caller limits, admin ops, capabilities, and lineage rules shared with WASM. |
| **Control Plane & Auth** | `internal/hubpages` | Hub-rendered public status, landing, and bot-documentation HTML/JSON pages. |
| **Control Plane & Auth** | `internal/hubevent` | Bounded audit trail and node telemetry event formatting. |
| **Control Plane & Auth** | `internal/mcpserver` | Core MCP JSON-RPC protocol framing, tool definitions, and session lifecycle. |
| **Control Plane & Auth** | `internal/mcpfed` | Remote MCP server federation, access policy (`access_policy.go`), API key & connector vault envelopes (`vault_envelope.go`, `!wasip1` `vault_crypto.go`), schema sanitization, and `robots_bypass.go`. |
| **Control Plane & Auth** | `internal/compat` | Compatibility shims and response translation for legacy/third-party API shapes. |
| **Control Plane & Auth** | `internal/tenant` | Multi-tenant principal resolution, owner vs. member scoping, and isolation helpers. |
| **Control Plane & Auth** | `internal/callerinput` | Single source of truth (`IsPrivate`) deciding when caller inputs force private storage isolation. |
| **Fleet & Transport** | `internal/agent` | Outbound standby worker node (`agent.go`), job slot rules (`slots.go`), dispatch queue, artifact-set chunk uploader, and high-level relay handler (`relay.go`). |
| **Fleet & Transport** | `internal/fleet` | Fleet registry, node health views, capability filtering, and sticky-host node selection shared with WASM. |
| **Fleet & Transport** | `internal/nodecall` | Job assignment, reply validation, and unanswered-job bookkeeping between hub and nodes. |
| **Fleet & Transport** | `internal/noderequest` | Request shaping and scrape payload translation from hub routes to node jobs. |
| **Fleet & Transport** | `internal/ws` | Hardened WebSocket dialer (`client.go`) pinning HTTP/1.1 ALPN, classic TLS curves, disabled permessage-deflate, and 1 MiB frame caps. |
| **Fleet & Transport** | `internal/uploadclaim` | Authorization checks for node artifact upload claims and content-hash binding. |
| **Crawl & Network** | `internal/crawl` | Core HTTP/1.1-by-default batch crawler (`crawl.go`, opt-in HTTP/2), manual hop-by-hop redirect loop, `llms.txt` & companion Markdown discovery, and Nostr helper. |
| **Crawl & Network** | `internal/crawljob` | Multi-page crawl state machine, frontier batching, preview, progress tracking, and webhook notifications. |
| **Crawl & Network** | `internal/fetchtool` | High-level `fetch_url` / `fetch_batch` planning, content-kind auto-detection, and response assembly. |
| **Crawl & Network** | `internal/politeness` | Per-host channel locks, `nextAllowed`/`penaltyUntil` pacing, circuit breaker, `robots.txt` + `Content-Signal` engine, and post-DNS `RejectNonPublicPeer` dial hook (`politeness.go`). |
| **Crawl & Network** | `internal/publichost` | Public IP/IPv6 classification (`2000::/3` allowlist, RFC 1918/CGNAT/metadata/NAT64/6to4/Teredo rejection) and client address extraction. |
| **Crawl & Network** | `internal/socks5` | Optional SOCKS5/SOCKS5h egress dialer with SSRF checks, redacted error reporting, and test server helper `internal/socks5/socks5test`. |
| **Crawl & Network** | `internal/botauth` | Optional RFC 9421 HTTP Message Signatures (`Signature` / `Signature-Input`) for verifiable crawler identity, with key generation/directory helpers in `internal/botauth/botkeys`. |
| **Crawl & Network** | `internal/weburl` | URL canonicalization, normalization, and origin/host helpers. |
| **Crawl & Network** | `internal/pathpattern` | Bounded linear URL path-pattern matching used by adapters and crawl filters. |
| **Crawl & Network** | `internal/hostgaps` | Gap-radar tracking for hosts that repeatedly fail or lack dedicated adapter coverage. |
| **Crawl & Network** | `internal/fallbackroots` | Embedded Mozilla NSS root CA bundle (`fallbackroots.go`) registered via `x509.SetFallbackRoots` for minimal containers without `ca-certificates` (native only). |
| **Browser & Classify** | `internal/browser` | Headless Chrome/Chromium CDP controller, `interact` ref/observe/action runner, loopback CONNECT proxy (`proxy.go`), and pre-script challenge guard (`challenge_guard.go`). |
| **Browser & Classify** | `internal/trackerlist` | EasyPrivacy tracker host list parsing and transfer for blocking tracking subresources in Chromium. |
| **Browser & Classify** | `internal/classify` | WAF, CAPTCHA, login-wall, 402 payment-wall, thin-JS shell detection (`browser_check.go`), and node failover rules (`failover.go`). |
| **Adapters & Extract** | `internal/extract` | 442 declarative YAML adapters (`internal/extract/adapters`), compiled bundle (`internal/extract/manifests`), HTML-to-Markdown, Markdown/slice sanitizer, and `internal/extract/dsl` bounded v2 execution engine (`lazy.go`, `lazy_screen.go`). |
| **Adapters & Extract** | `internal/adaptercompile` | Go-side YAML adapter parser, JSON Schema agreement verifier, route ordering, and compilation logic. |
| **Adapters & Extract** | `internal/pdftext` | Bounded pure-Go PDF text and table extractor (with optional `poppler-pdftotext` integration on nodes). |
| **Adapters & Extract** | `internal/docformat` | Non-HTML document formatters (RSS/Atom feeds, OpenAPI specs, Jupyter notebooks, CSV/JSON/XML). |
| **Adapters & Extract** | `internal/charset` | Character-encoding sniffing and bounded UTF-8 decoding for legacy HTML/text responses. |
| **Adapters & Extract** | `internal/htmlquote` | Safe HTML/Markdown escaping and unquoting primitives shared with the DSL emitter. |
| **Adapters & Extract** | `internal/inlinebody` | Inline preview truncation and `nextOffset` / `remainingChars` pagination envelopes. |
| **Adapters & Extract** | `internal/passages` | Query-focused passage chunking and BM25/term relevance scoring for `extract`. |
| **Adapters & Extract** | `internal/pagechange` | Structured diffing and change-tracking across scrape snapshots. |
| **Adapters & Extract** | `internal/ingest` | Document chunk preparation for full-text search collection ingestion. |
| **Domain Workflows** | `internal/agentloop` | Multi-step LLM research loop (`agent` tool), tool call mediation, JSON Schema validation, and isolated LLM API key routing (`llm_config.go`). |
| **Domain Workflows** | `internal/websearch` | Multi-provider search fan-out (Serper, Brave, Tavily, SearXNG, Wikipedia, site-map) and Reciprocal Rank Fusion. |
| **Domain Workflows** | `internal/rerank` | Optional Cohere / cross-encoder reranking client and trigger policy. |
| **Domain Workflows** | `internal/jobs` | ATS job-board discovery (Greenhouse, Lever, Ashby, Workday, Gem, etc.), pay normalization, and salary aggregation. |
| **Domain Workflows** | `internal/company` | Multi-source company profile synthesis (homepage, JSON-LD, Wikidata, GitHub, SEC EDGAR, ATS roles, Google Places). |
| **Domain Workflows** | `internal/catalog` | E-commerce store catalog crawling, product/variant normalization (Shopify, WooCommerce, BigCommerce, etc.), and catalog diffing. |
| **Storage, Priv & OTel** | `internal/storagekeys` | Deterministic content-addressed R2/D1/disk key generation enforcing public vs. `private/<userId>/` separation. |
| **Storage, Priv & OTel** | `internal/artifactpage` | Offset/limit paging over raw and derived Markdown artifacts (byte vs. UTF-16 offset aware). |
| **Storage, Priv & OTel** | `internal/artifactsearch` | Linear-time regex/substring artifact scanner with resumable cursor tokens. |
| **Storage, Priv & OTel** | `internal/artifactset` | Chunked 1 MiB block + `set-index` manifest validation for large downloads up to 256 MiB, with block storage helpers in `internal/artifactset/blocks`. |
| **Storage, Priv & OTel** | `internal/priv` | Linux root-to-UID-65532 privilege drop, `/data` secret lockdown, `PR_SET_NO_NEW_PRIVS`, and `PR_SET_DUMPABLE=0` (`priv_linux.go`). |
| **Storage, Priv & OTel** | `internal/release` | Pinned Ed25519 release-manifest signature verification for `edgefetch update` (`release.go`). |
| **Storage, Priv & OTel** | `internal/otel` | Trace context propagation, span lifecycle, and opt-in developer telemetry helpers. |
| **Storage, Priv & OTel** | `internal/otlp` | OTLP/HTTP trace exporter with secret redaction and audience filtering. |
| **Storage, Priv & OTel** | `internal/errorreport` | Structured opt-in error reporting payload builder (disabled by default and under `DO_NOT_TRACK=1`). |

### `hub/src/` — Cloudflare Worker Hub Subsystems

| Path | Responsibility |
|---|---|
| `hub/src/index.ts` & `hub/src/routes` | Worker `fetch()` entrypoint, `/admin` secret overlay, and ordered route dispatch (`NODE_ROUTES` → `ROUTES` → fallback auth). |
| `hub/src/wasm-bridge.ts` | Singleton WASI reactor loader, linear-memory marshaling, and 64 MiB / 8 MiB eviction guard. |
| `hub/src/agent-hub-do.ts`, `hub/src/agent-hub.ts`, `hub/src/job-queue.ts` | Hibernating WebSocket Durable Object (`AgentHubDO`), per-host sorted locking, 30-minute sticky affinity, and slot/cooldown scheduling. |
| `hub/src/node-relay.ts` & `hub/src/fetch-dispatch.ts` | High-level `relay` envelope and low-level `dispatch` batch protocol over WebSocket + HTTP callbacks. |
| `hub/src/storage.ts` | D1 (`META`, `SEARCH`) + R2 (`ARTIFACTS`) persistence, `SCRAPE_PIPELINE_VERSION` cache keying, and SHA-256 upload verification. |
| `hub/src/oauth.ts`, `hub/src/oauth`, `hub/src/caller-keys.ts`, `hub/src/hub-secrets.ts` | OAuth 2.1 + PKCE dynamic client registration, rotating refresh tokens, scoped caller keys, and encrypted runtime secret overrides. |
| `hub/src/admin` | `/admin` console APIs and UI (fleet health, node tokens, caller keys, OAuth clients, connector vault, access policies, logs). |
| `hub/src/mcp.ts`, `hub/src/mcp-federation.ts`, `hub/src/mcp-vault.ts` | Streamable HTTP `/mcp` server (20 tools), remote MCP federation, and WebCrypto AAD-bound vault storage. |
| `hub/src/web-search.ts`, `hub/src/crawl-job.ts`, `hub/src/ingest.ts` | Hub-side keyed search fan-out + rerank, background `CrawlWorkflow`, and `IngestWorkflow`. |

### `extensions/` — Browser Extensions

| Path | Responsibility |
|---|---|
| `extensions/browser-clipper` | User-initiated Tab Clipper extension that posts the active tab DOM to `/v1/ingest-tab` over HTTPS or loopback HTTP. |
