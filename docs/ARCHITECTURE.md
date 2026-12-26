# EdgeFetch Code Architecture Map

This document is the visual, code-level map of EdgeFetch: how the Go engine, the WASI WebAssembly module, the Cloudflare Worker hub, and the sandboxed worker nodes fit together, which package owns which invariant, and where security boundaries sit.

- For package-spanning invariants and "why does this look unusual?" notes, read [INTERNALS.md](INTERNALS.md).
- For the exact WebSocket and HTTP wire envelopes between Hub and Node, read [PROTOCOL.md](PROTOCOL.md).
- For the threat model and past audit findings, read [SECURITY.md](../SECURITY.md) and [SECURITY-LOG.md](SECURITY-LOG.md).

---

## 1. Build Targets, Runtime Modes & the WASI Boundary

EdgeFetch is written once in Go with a single external Go dependency (`github.com/coder/websocket`, `CGO_ENABLED=0`) and compiled into **two distinct targets** so parsing, sanitization, classification, and policy can never drift between the native binary and Cloudflare Workers.

```mermaid
flowchart TD
    subgraph Native["Native Static Binary (cmd/edgefetch)"]
        CLI["CLI Mode (cli.go): scrape, doctor, init, adapter-where"]
        STDIO["Stdio MCP Server (mcp_stdio.go): JSON-RPC on stdout"]
        SRV["HTTP Server (--mode=server): /fetch + /healthz"]
        NODE["Worker Node (--mode=agent): outbound wss://, zero inbound ports"]
        GOHUB["Self-Hosted Go Hub (--mode=hub): /v1/*, /mcp, /admin, OAuth 2.1"]
        NATONLY["Native-Only Packages: internal/fallbackroots, internal/priv, internal/browser, internal/crawl, internal/ws"]
    end

    subgraph SharedCore["Shared Pure-Go Engine (compiled into BOTH native and WASI)"]
        EXT["Extraction & Adapters (internal/extract, internal/extract/dsl, internal/docformat, internal/pdftext)"]
        CLS["Classification & Policy (internal/classify, internal/publichost, internal/hubrules, internal/callerinput)"]
        MCP["MCP, Vault Prep & Search (internal/mcpfed, internal/mcpserver, internal/artifactsearch, internal/websearch)"]
        DOM["Domain Engines (internal/jobs, internal/company, internal/catalog, internal/agentloop, internal/storagekeys)"]
    end

    subgraph Cloudflare["Cloudflare Worker Hub (hub/src/)"]
        TS["TypeScript Edge Gateway (hub/src/index.ts, hub/src/routes)"]
        BRIDGE["Linear-Memory RPC Bridge (hub/src/wasm-bridge.ts)"]
        WASM["WASI Reactor (cmd/edgefetch-wasm/reactor.go): 48 MiB heap cap, zero crypto/* or net/http"]
        CRYPTO["WebCrypto AES-GCM & Ed25519 (hub/src/mcp-vault.ts, hub/src/oauth.ts)"]
        DO["AgentHubDO + D1 + R2 + Workflows (hub/src/agent-hub-do.ts)"]
    end

    CLI --> SharedCore
    STDIO --> SharedCore
    SRV --> SharedCore
    NODE --> SharedCore
    GOHUB --> SharedCore
    Native --> NATONLY

    TS --> BRIDGE
    BRIDGE -->|"ef_in_ptr / ef_out_ptr (max 4 MiB in, evict >64 MiB)"| WASM
    WASM --> SharedCore
    TS --> CRYPTO
    TS --> DO
    DO <-->|"Outbound TLS 1.3 WebSocket (/agent/ws)"| NODE
```

**Key boundary rules:**
- `cmd/edgefetch-wasm` **never** imports `crypto/*`, `net/http`, `crypto/x509`, or `internal/fallbackroots` (Go's FIPS DRBG alone reserves ~32 MiB of static memory). Where crypto is needed on both sides, Go uses a `!wasip1` build tag (e.g., `internal/mcpfed/vault_crypto.go`) while the Worker executes WebCrypto on inputs prepared by Go.
- On Cloudflare's 128 MiB isolate ceiling, `cmd/edgefetch-wasm/reactor.go` caps Go heap via `debug.SetMemoryLimit(48 << 20)` and `hub/src/wasm-bridge.ts` recycles the WASI instance if linear memory exceeds `64 MiB` or a reply exceeds `8 MiB`.
- Lightweight management routes on the Worker avoid instantiating WASM so control-plane latency stays minimal.

---

## 2. Layered Go Package Map (4 `cmd/` + 54 `internal/`)

Every package in `cmd/` and `internal/` belongs to one of seven architectural layers. Dependency arrows flow downward; lower layers never depend on hub or agent orchestration.

```mermaid
flowchart TD
    L1["Layer 1: Entrypoints & Build Tools (cmd/edgefetch, cmd/edgefetch-wasm, cmd/adaptercompile, cmd/adapterrecord)"]
    L2["Layer 2: Hub Control Plane, Auth & MCP (hub, hubrules, hubpages, hubevent, mcpserver, mcpfed, compat, tenant, callerinput)"]
    L3["Layer 3: Fleet Scheduling & Node Wire Transport (agent, fleet, nodecall, noderequest, ws, uploadclaim)"]
    L4["Layer 4: Crawl, Politeness & Network Security (crawl, crawljob, fetchtool, politeness, publichost, socks5, botauth, weburl, pathpattern, hostgaps, fallbackroots)"]
    L5["Layer 5: Headless Browser Sandbox & Classifiers (browser, trackerlist, classify)"]
    L6["Layer 6: Declarative Adapters & Extraction Engine (extract, extract/dsl, adaptercompile, pdftext, docformat, charset, htmlquote, inlinebody, passages, pagechange, ingest)"]
    L7["Layer 7: Domain Workflows, Artifacts, OS Priv & Telemetry (agentloop, websearch, rerank, jobs, company, catalog, storagekeys, artifactpage, artifactsearch, artifactset, priv, release, otel, otlp, errorreport)"]

    L1 --> L2
    L1 --> L3
    L2 --> L3
    L2 --> L7
    L3 --> L4
    L4 --> L5
    L4 --> L6
    L5 --> L6
    L7 --> L4
    L7 --> L6
```

---

## 3. Cloudflare Hub ↔ `AgentHubDO` ↔ Go Node Split (`relay` & `dispatch`)

The Cloudflare Worker **never fetches third-party web pages**. It authenticates callers, enforces scopes/quotas/access policies, holds secrets and storage (D1/R2/Workflows), and delegates page work to connected Go nodes over outbound WebSockets using two complementary protocols:

1. **High-level `relay` (`hub/src/node-relay.ts` ↔ `internal/agent/relay.go`):** Used for `/v1/scrape`, `/v1/extract`, `/v1/map`, `/v1/jobs`, `/v1/company`, `/v1/catalog`, `/v1/interact`, and `/mcp`. The node runs the request through its embedded Go hub (`cmd/edgefetch/hub_relay.go`) while secrets stay strictly on the Cloudflare Hub.
2. **Low-level `dispatch` (`hub/src/fetch-dispatch.ts` ↔ `internal/agent/agent.go`):** Used for raw `/fetch` batches, direct artifact uploads (`PUT /agent/artifacts/:blobSha256`), and large chunked `artifact-sets-v1` downloads (up to 256 MiB in 1 MiB blocks).

```mermaid
sequenceDiagram
    participant Caller as AI Client / Caller
    participant Worker as Cloudflare Worker (hub/src/index.ts)
    participant DO as AgentHubDO (Hibernating WS DO)
    participant R2D1 as Cloudflare R2 + D1
    participant Node as Go Worker Node (internal/agent)
    participant Site as Public Website

    Note over Node,DO: Startup: Node dials outbound wss://hub/agent/ws (ALPN http/1.1, classic TLS curves)
    Node->>Worker: GET /agent/ws (Bearer token, X-Agent-Site, Capabilities, Max-Jobs)
    Worker->>DO: Upgrade & serializeAttachment(agent_hello)
    Note over Node,Worker: Idle keepalive: ping/pong answered at edge ($0 DO wake)

    Caller->>Worker: POST /mcp or /v1/scrape (OAuth 2.1 / Bearer / Caller Key)
    Worker->>Worker: Auth + Access Policy + Quota + Cache Lookup (D1/R2)

    rect rgb(30, 48, 70)
        Note over Worker,Site: Path A: High-Level Relay (hub/src/node-relay.ts -> internal/agent/relay.go)
        opt Keyed Official API or Google Maps Places needed
            Worker->>Site: Keyed API call from Hub (keys never leave Hub)
        end
        Worker->>DO: Pick node (stickyHost 30m + slot check + capability filter)
        DO->>Node: WS frame {"type":"relay","jobId","jobNonce","userId","officialApis",...}
        Node->>Site: Robots + Pacing + RejectNonPublicPeer + HTTP/2 or Chromium
        opt Node needs web search during jobs/company/map
            Node->>Worker: POST /agent/relay-search (X-Job-Id, X-Job-Nonce, max 40/job)
            Worker-->>Node: Provider search results (Hub search keys stay on Hub)
        end
        Node->>Worker: POST /agent/relay-reply (gzip envelope <=24 MiB + artifacts + trace)
        Worker->>DO: Constant-time verify (site, jobId, jobNonce)
        Worker->>R2D1: Hash-verify & store md:<sha256> / raw artifacts (public or private/<user>)
    end

    rect rgb(38, 56, 42)
        Note over Worker,Site: Path B: Low-Level Batch Dispatch (hub/src/fetch-dispatch.ts -> internal/agent/agent.go)
        DO->>Node: WS frame {"type":"dispatch","jobId","jobNonce","artifacts":{"mode":"r2"}}
        Node->>Site: Fetch batch (up to 4 hosts concurrently, <=16 MiB body)
        opt Large body or artifact-sets-v1 (<=256 MiB in 1 MiB blocks)
            Node->>Worker: PUT /agent/artifacts/:blobSha256 (gzip, X-Job-Id, X-Job-Nonce)
            Worker->>R2D1: Conditional R2 PUT + SHA-256 verification (verified_at)
        end
        Node->>Worker: POST /agent/reply (gzip FetchReply + 429 cooldowns)
    end

    Worker-->>Caller: Sanitized Markdown / JSON + artifactId / nextCall (<=40 KB inline)
```

---

## 4. Life of a Scrape Request & Adapter-First Decision Pipeline

Inside `internal/crawl/crawl.go` and `internal/extract`, every URL follows a strict, fail-closed pipeline. Redirects are handled manually hop-by-hop rather than by `net/http.Client` so every hop re-runs URL validation, `robots.txt`, pacing, and post-DNS peer checks.

```mermaid
flowchart TD
    REQ["Incoming Scrape Request (URL, formats, maxChars, renderMode)"]
    CACHE{"Fresh Cache Hit? (SCRAPE_PIPELINE_VERSION + public/private key)"}
    CACHE_HIT["Return Cached / 304 Revalidated Response"]
    URLCHK["Pre-Check URL (crawl.PublicHTTPS: HTTPS:443, no IP literals, no userinfo)"]
    LOCK["Take Per-Host Lock (holdingHost channel cap 1) + Dual Timers (nextAllowed / penaltyUntil)"]
    ROBOTS["Check RFC 9309 robots.txt & Content-Signal (raw + normalized paths, 4 MiB linear budget)"]
    ROB_STOP["Stop: outcome=stop (robots_disallowed)"]
    TWIN{"Official API / Feed Twin Adapter Matches?"}
    HTMLADAPT{"Site-Specific HTML Adapter Claims Host + Path? (HasSiteHTMLAdapterRoute)"}
    FETCH["HTTP/2 Fetch with Post-DNS Dial Hook (politeness.RejectNonPublicPeer at connect())"]
    REDIR{"3xx Redirect?"}
    REDIR_CHK["Strip Cross-Origin Caller Headers; Block HTTPS->HTTP; Loop Back to URLCHK"]
    CLASSIFY{"Classify Response (internal/classify)"}
    CHAL_STOP["FINAL Stop: CAPTCHA / WAF / 402 (challenge_final.go - never retry across nodes)"]
    RUN_ADAPT["Run Adapter (DSL v2 / Go Formatter) -> Structured Markdown + Records"]
    FALLBACK_MD{"Adapter Empty on 200 OK? Try Companion / Negotiated text/markdown"}
    THIN{"Thin JS Shell & renderMode allows browser?"}
    CHROME["Render in Sandboxed Chromium (internal/browser)"]
    GEN["Generic Extractors (HTML->MD, pdftext/poppler, RSS/Atom, OpenAPI, ipynb)"]
    SAN["SanitizeMarkdown + Prompt-Injection Check + 40 KB Inline Cap + Artifact Paging"]

    REQ --> CACHE
    CACHE -->|Yes| CACHE_HIT
    CACHE -->|No| URLCHK
    URLCHK --> LOCK
    LOCK --> ROBOTS
    ROBOTS -->|Disallowed| ROB_STOP
    ROBOTS -->|Allowed| TWIN
    TWIN -->|Yes| FETCH
    TWIN -->|No| HTMLADAPT
    HTMLADAPT -->|Yes: request HTML first| FETCH
    HTMLADAPT -->|No: negotiate Markdown if enabled| FETCH
    FETCH --> REDIR
    REDIR -->|Yes| REDIR_CHK
    REDIR_CHK --> URLCHK
    REDIR -->|No| CLASSIFY
    CLASSIFY -->|Challenge or 402| CHAL_STOP
    CLASSIFY -->|200 OK| RUN_ADAPT
    RUN_ADAPT -->|Extracted| SAN
    RUN_ADAPT -->|Empty| FALLBACK_MD
    FALLBACK_MD -->|Found| SAN
    FALLBACK_MD -->|None| THIN
    THIN -->|Yes| CHROME
    CHROME --> GEN
    THIN -->|No| GEN
    GEN --> SAN
```

---

## 5. Declarative YAML Adapter Pipeline (`internal/extract` + `internal/extract/dsl`)

EdgeFetch ships 491 declarative adapters under `internal/extract/adapters`. Adapters are pure data (YAML anchors, aliases, merge keys, and tags are rejected) and execute inside linear time and memory bounds.

```mermaid
flowchart LR
    subgraph BuildTime["Build / Regen Time (scripts/generate.sh)"]
        YAML["491 adapter.yaml + fixtures (internal/extract/adapters)"]
        COMP["Compiler & Validator (hub/scripts/compile-adapters.mjs, internal/adaptercompile)"]
        GZ["Embedded Bundle (internal/extract/manifests/compiled.json.gz)"]
    end

    subgraph Runtime["Runtime Dispatch & Lazy Decode (internal/extract + internal/extract/dsl)"]
        MATCH["Host & Path Matcher (universalEngine vs site-specific)"]
        SCREEN["64 KiB Fast Probe Screen (dsl/lazy_screen.go: probeContains)"]
        LRU["64-Entry Lazy LRU Spec Decoder (dsl/lazy.go)"]
    end

    subgraph DSL["3-Stage Bounded Linear Execution (dsl.Execute)"]
        S1["Stage 1 Readers: JSON stream / HTML DOM / 512 KiB Hydration / XML / CSV / Text"]
        S2["Stage 2 Bounded Ops: vars, collections, variants, fallback"]
        S3["Stage 3 Sanitized Emitter: Markdown + structured records + links"]
    end

    YAML --> COMP --> GZ
    GZ --> MATCH --> SCREEN --> LRU --> S1 --> S2 --> S3
```

---

## 6. Sandboxed Chromium & OS Privilege-Drop Confinement

On worker nodes and containers, untrusted web pages and headless Chromium are isolated behind multiple defense-in-depth boundaries (`internal/priv`, `internal/browser`, `deploy/seccomp/chromium-sandbox.json`, `scripts/all-in-one-entrypoint.sh`).

```mermaid
flowchart LR
    subgraph Startup["Linux / Docker / HAOS Startup (internal/priv)"]
        ROOT["Start as UID 0 (only when needed for /data/options.json)"]
        LOCKSEC["Read config & chmod 0700/0600 secret paths"]
        DROP["PR_SET_NO_NEW_PRIVS -> setgid/setuid 65532 -> PR_SET_DUMPABLE=0"]
        AIO["All-in-One Docker: Hub UID 1000 spawns Worker via env -i as UID 65532"]
    end

    subgraph Browser["Headless Chromium Confinement (internal/browser)"]
        PIPES["DevTools over Inherited Stdio Pipes (zero TCP debug ports)"]
        ENV["Allowlisted Child Env (no hub/agent tokens)"]
        SECCOMP["OS Namespace Sandbox + deploy/seccomp/chromium-sandbox.json"]
        GUARD["Response-Stage Challenge Abort (challenge_guard.go) + EasyPrivacy Tracker Block"]
        NOLEAK["Flags: Disable DNS, QUIC, Unproxied WebRTC, Proxy Bypass"]
    end

    subgraph Egress["Loopback CONNECT Proxy (internal/browser/proxy.go)"]
        PROXY["127.0.0.1 CONNECT Proxy"]
        DIAL["crawl.PublicHTTPS + politeness.RejectNonPublicPeer (blocks RFC 1918, loopback, CGNAT, metadata, Hub)"]
        NET["Public Internet"]
    end

    ROOT --> LOCKSEC --> DROP
    AIO --> DROP
    DROP --> PIPES
    PIPES --> ENV --> SECCOMP --> GUARD --> NOLEAK
    NOLEAK -->|"All sub-requests forced through loopback"| PROXY
    PROXY --> DIAL --> NET
```

---

## 7. Storage, Tenant Isolation & Vault AAD Cryptography

Both the Cloudflare Hub (`hub/src/storage.ts`, D1, R2, Workflows) and the pure-Go self-hosted Hub (`internal/hub/hubstore`) enforce identical visibility partitioning and tamper-resistant secret storage.

```mermaid
flowchart TD
    IN["Authenticated Request (Caller Token / Named Key / OAuth 2.1 PKCE)"]
    PRIV{"callerinput.IsPrivate? (caller headers, cookies, API keys, MCP server, or non-owner)"}
    PUBKEY["Public Storage Namespace (raw/, tmp/, shared cache)"]
    PRIVKEY["Tenant-Isolated Namespace (private/<userId>/, 404 on cross-tenant reads)"]

    subgraph CFStore["Cloudflare Hub Storage (hub/src/storage.ts)"]
        R2["R2 ARTIFACTS: gzipped blobs, md:<sha256>, set:<index> blocks"]
        D1M["D1 META: fetch_cache, verified_at SHA-256 gate, users, OAuth, caller_keys, vault"]
        D1S["D1 SEARCH: FTS5 quoted-word full-text collections (atomic batch replace)"]
        WF["Cloudflare Workflows: CrawlWorkflow (crawl-job.ts) & IngestWorkflow (ingest.ts)"]
    end

    subgraph GoStore["Self-Hosted Go Hub Storage (internal/hub/hubstore)"]
        DISK["Pure-Go Data Directory: content-addressed artifacts + BM25 index (no SQLite)"]
    end

    subgraph Vault["Vault & Admin Secret Overrides (internal/mcpfed/vault_envelope.go)"]
        AAD["AES-GCM Envelope bound to AAD: (userId, rowId, origin or secretName)"]
        NOGRAFT["Cross-row or cross-tenant ciphertext transplant fails decryption; downgrade checks enforced"]
    end

    IN --> PRIV
    PRIV -->|No| PUBKEY
    PRIV -->|Yes| PRIVKEY
    PUBKEY --> CFStore
    PRIVKEY --> CFStore
    PUBKEY --> GoStore
    PRIVKEY --> GoStore
    IN --> Vault
    Vault --> D1M
    Vault --> DISK
```

---

## 8. Complete Codebase Directory Index

### `cmd/` — Binaries & Build Targets (4)

| Path | Role |
|---|---|
| `cmd/edgefetch` | Unified native binary: CLI (`cli.go`), stdio MCP (`mcp_stdio.go`), HTTP `/fetch` server (`main.go`), worker node (`--mode=agent`), self-hosted Go hub (`--mode=hub`), and relay adapter (`hub_relay.go`). |
| `cmd/edgefetch-wasm` | WASI WebAssembly reactor (`reactor.go`) exporting linear-memory JSON and raw-text RPC handlers consumed by `hub/src/wasm-bridge.ts`. Zero `crypto/*` or `net/http` imports. |
| `cmd/adaptercompile` | Native Go CLI entrypoint for compiling and validating declarative YAML adapters (`internal/adaptercompile`). |
| `cmd/adapterrecord` | Developer fixture-recording helper for capturing real adapter test payloads and redacting sensitive fields. |

### `internal/` — Go Packages (54)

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
| **Crawl & Network** | `internal/crawl` | Core HTTP/2 batch crawler (`crawl.go`), manual hop-by-hop redirect loop, `llms.txt` & companion Markdown discovery, and Nostr helper. |
| **Crawl & Network** | `internal/crawljob` | Multi-page crawl state machine, frontier batching, preview, progress tracking, and webhook notifications. |
| **Crawl & Network** | `internal/fetchtool` | High-level `fetch_url` / `fetch_batch` planning, content-kind auto-detection, and response assembly. |
| **Crawl & Network** | `internal/politeness` | Per-host channel locks, `nextAllowed`/`penaltyUntil` pacing, circuit breaker, RFC 9309 `robots.txt` + `Content-Signal` engine, and post-DNS `RejectNonPublicPeer` dial hook (`politeness.go`). |
| **Crawl & Network** | `internal/publichost` | Public IP/IPv6 classification (`2000::/3` allowlist, RFC 1918/CGNAT/metadata/NAT64/6to4/Teredo rejection) and client address extraction. |
| **Crawl & Network** | `internal/socks5` | Optional SOCKS5/SOCKS5h egress dialer with SSRF checks and redacted error reporting. |
| **Crawl & Network** | `internal/botauth` | Optional RFC 9421 HTTP Message Signatures (`Signature` / `Signature-Input`) for verifiable crawler identity. |
| **Crawl & Network** | `internal/weburl` | URL canonicalization, normalization, and origin/host helpers. |
| **Crawl & Network** | `internal/pathpattern` | Bounded linear URL path-pattern matching used by adapters and crawl filters. |
| **Crawl & Network** | `internal/hostgaps` | Gap-radar tracking for hosts that repeatedly fail or lack dedicated adapter coverage. |
| **Crawl & Network** | `internal/fallbackroots` | Embedded Mozilla NSS root CA bundle (`fallbackroots.go`) registered via `x509.SetFallbackRoots` for minimal containers without `ca-certificates` (native only). |
| **Browser & Classify** | `internal/browser` | Headless Chrome/Chromium CDP controller, `interact` ref/observe/action runner, loopback CONNECT proxy (`proxy.go`), and pre-script challenge guard (`challenge_guard.go`). |
| **Browser & Classify** | `internal/trackerlist` | EasyPrivacy tracker host list parsing and transfer for blocking tracking subresources in Chromium. |
| **Browser & Classify** | `internal/classify` | WAF, CAPTCHA, login-wall, 402 payment-wall, thin-JS shell detection (`browser_check.go`), and node failover rules (`failover.go`). |
| **Adapters & Extract** | `internal/extract` | 491 declarative YAML adapters (`internal/extract/adapters`), compiled bundle (`internal/extract/manifests`), HTML-to-Markdown, Markdown/slice sanitizer, and `internal/extract/dsl` bounded v2 execution engine (`lazy.go`, `lazy_screen.go`). |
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
| **Storage, Priv & OTel** | `internal/artifactset` | Chunked 1 MiB block + `set-index` manifest validation for large downloads up to 256 MiB. |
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
| `hub/src/mcp.ts`, `hub/src/mcp-federation.ts`, `hub/src/mcp-vault.ts` | Streamable HTTP `/mcp` server (20 canonical tools), remote MCP federation, and WebCrypto AAD-bound vault storage. |
| `hub/src/web-search.ts`, `hub/src/crawl-job.ts`, `hub/src/ingest.ts` | Hub-side keyed search fan-out + rerank, background `CrawlWorkflow`, and `IngestWorkflow`. |
| `extensions/browser-clipper` | Optional browser-extension node (no `robots.txt` or post-DNS SSRF dialer; never handles browser-render jobs). |
