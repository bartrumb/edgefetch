# EdgeFetch Hub ↔ Go Agent Wire Protocol

This document specifies the control-plane and out-of-band artifact streaming protocol between the **Cloudflare Hub** (`AgentHubDO` Hibernating WebSocket Durable Object + Worker R2 gateway) and **EdgeFetch Go Standby Nodes** (`internal/agent` + `internal/ws`). For end-to-end codebase diagrams (including `relay`, WASI boundaries, and package ownership), see [ARCHITECTURE.md](ARCHITECTURE.md).

---

## 1. Design Goals

1. **Zero Inbound Ports on Edge Nodes:** Workers behind residential NAT, CGNAT, Tailscale, VPS firewalls, or Home Assistant OS initiate outbound-only `TLS 1.3` connections (`wss://<hub>/agent/ws`).
2. **$0 Idle Hibernation:** Cloudflare's `ctx.acceptWebSocket` + `setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping", "pong"))` answers keepalives at the edge without waking the Durable Object JS isolate.
3. **Zero Large Bodies in Durable Object RAM:** Multi-megabyte HTML/PDF responses bypass `AgentHubDO` via direct content-addressed `PUT /agent/artifacts/:blobSha256` uploads into Cloudflare R2.
4. **Job-Scoped Cryptographic Capability (`jobId` + `jobNonce`):** Every dispatched job carries a fresh CSPRNG `jobNonce` verified in constant time on both artifact `PUT`s and final `POST /agent/reply` completion.

---

## 2. Sequence Diagram

```mermaid
sequenceDiagram
    participant Caller as MCP / REST Caller
    participant Worker as Hub Worker (Edge)
    participant DO as AgentHubDO (Hibernating)
    participant R2 as Cloudflare R2
    participant Agent as Go Agent (65532:65532)

    Agent->>Worker: GET /agent/ws (Upgrade: websocket, Bearer AGENT_TOKEN, X-Agent-*)
    Worker->>DO: Forward authenticated WebSocket upgrade
    DO-->>Agent: 101 Switching Protocols + {"type":"hello","site":"..."}
    Agent->>DO: {"type":"agent_hello","version":"<release>","capabilities":[...]}

    loop Every 30s while idle ($0 DO duration)
        Agent->>Worker: WebSocket text frame "ping"
        Worker-->>Agent: Auto-response text frame "pong" (DO remains hibernated)
    end

    Caller->>Worker: POST /mcp (scrape / render / pdf / interact)
    Worker->>DO: POST /dispatch (FetchCall + capabilities filter)
    DO->>Agent: WebSocket JSON {"type":"dispatch","jobId":"...","jobNonce":"...","artifacts":{"mode":"r2"},...}

    Agent->>Agent: Check /robots.txt + SSRF net.Dialer.Control + HTTP/1.1 (opt-in HTTP/2) or Chromium CDP

    opt artifacts.mode == "r2" and body present
        Agent->>Worker: PUT /agent/artifacts/:blobSha256 (gzip, X-Job-Id, X-Job-Nonce)
        Worker->>DO: Verify (site, jobId, jobNonce) active lease
        Worker->>R2: Conditional PUT objects/<blobSha256>.gz (onlyIf etagDoesNotMatch "*")
        Worker-->>Agent: 200 OK
    end

    Agent->>Worker: POST /agent/reply (Content-Encoding: gzip, X-Job-Id, X-Job-Nonce)
    Worker->>DO: Resolve pending job promise & record host 429 Retry-After cooldowns
    DO-->>Worker: FetchReply metadata + ArtifactRef
    Worker->>R2: Stream artifact bytes (if needed for extraction/caching)
    Worker-->>Caller: Clean Markdown / JSON / Structured MCP Response
```

---

## 3. WebSocket Handshake (`GET /agent/ws`)

### Request Headers (Agent → Hub)

| Header | Required | Example | Description |
| :--- | :---: | :--- | :--- |
| `Authorization` | Yes | `Bearer <token>` | Must match `AGENT_TOKEN` (or the site's entry in `AGENT_TOKENS`) via constant-time SHA-256 comparison (`>= 24` chars). |
| `X-Agent-Site` | Yes | `mac-mini-arm64` | Lowercase node ID matching `^[a-z0-9][a-z0-9_-]{0,31}$`. Only 1 active socket per `site`; reconnects evict stale sockets cleanly. |
| `X-Agent-Arch` | Yes | `arm64` / `amd64` | Go `runtime.GOARCH`. |
| `X-Agent-Version` | Yes | `<release>` | Binary version reported in `/admin` fleet telemetry. |
| `X-Agent-Capabilities` | Yes | `artifacts-v1,site-doc-v1,artifact-sets-v1,browser-v1,pdf-v1` | Comma-separated capability tokens used by `AgentHubDO` to route `kind: "render"` / `interact` jobs exclusively to Chromium-capable nodes (plus `bot-auth-v1` when request signing is active). |
| `X-Agent-Max-Jobs` | No | `3` | Jobs the node runs at once. The hub clamps it to `1`-`4`; a missing or invalid value means `1`. |

### TLS & Framing Invariants (`internal/ws`)
* **ALPN:** Strictly `http/1.1` (RFC 6455 `Upgrade: websocket`).
* **TLS Curves:** Classic `X25519`, `P-256`, `P-384` (`ws.ClassicTLSConfig()`) to avoid residential middlebox drops on oversized post-quantum `ClientHello` packets.
* **Compression:** `permessage-deflate` disabled (`CompressionDisabled`) to bound memory per idle socket and prevent decompression bombs.
* **Max Frame Size:** `1 MiB` (`maxControlMessageBytes`).

### Post-Connect `agent_hello` Frame (Agent → Hub)
Immediately after receiving `101 Switching Protocols`, the Go agent transmits a JSON text frame persisted via `ws.serializeAttachment(...)` so node metadata survives Durable Object hibernation cycles:

```json
{
  "type": "agent_hello",
  "version": "<release>",
  "arch": "arm64",
  "goVersion": "go1.26.2",
  "capabilities": ["artifacts-v1", "site-doc-v1", "artifact-sets-v1", "browser-v1", "pdf-v1"],
  "maxJobs": 3,
  "reconnectAttempt": 0,
  "lastError": ""
}
```

---

## 4. Job Dispatch Envelope (`Hub → Agent`)

When `AgentHubDO` selects a non-cooled-down node with a free job slot matching the job's required capabilities (preferring domain affinity + round-robin fairness), it sends a `"dispatch"` text frame:

```json
{
  "type": "dispatch",
  "jobId": "job_0195f2c8e4a07b12",
  "jobNonce": "9d81c4f0a2b7e13489c01f2d3e4a5b6c7d8e9f0011223344",
  "trace": {
    "X-Request-Id": "req_88a12f"
  },
  "artifacts": {
    "mode": "r2",
    "retention": "stored",
    "maxContentBytes": 16777216
  },
  "call": {
    "maxSeconds": 45,
    "options": {
      "concurrency": 1,
      "pauseMs": 1000,
      "pauseJitterMs": 400,
      "timeoutMs": 30000,
      "includeBody": true,
      "respectRobots": true
    },
    "requests": [
      {
        "id": "r1",
        "url": "https://example.com/docs",
        "kind": "scrape",
        "formats": ["markdown", "links"]
      }
    ]
  }
}
```

**Agent-Enforced Pacing Floor:** Regardless of `call.options.pauseMs` sent by the Hub, the Go agent clamps `Concurrency = 1` and enforces `PauseMs >= cfg.PauseMs` (minimum `1000ms`), `RespectRobots` (unless explicitly bypassed by host operator config), and `WithBlockedHost(hubHost)` (preventing recursive fetches of the Hub itself).

---

## 5. Out-of-Band R2 Artifact Upload (`PUT /agent/artifacts/:blobSha256`)

When `artifacts.mode == "r2"` and `call.options.includeBody == true`, the Go agent compresses each raw response body with `gzip`, computes both `contentSha256` (uncompressed) and `blobSha256` (compressed), clears `Result.Body` from memory, and uploads the gzipped bytes directly to the Hub Worker:

* **Endpoint:** `PUT /agent/artifacts/<blobSha256>`
* **Headers:**
  * `Authorization: Bearer <agent_token>`
  * `Content-Type: application/gzip`
  * `X-Agent-Site: <site_id>`
  * `X-Job-Id: <jobId>`
  * `X-Job-Nonce: <jobNonce>`
  * `X-Request-Id: <request.id>`
  * `X-Content-Sha256: <64-hex>`
  * `X-Content-Bytes: <uncompressed-byte-length>`
  * `X-Artifact-Retention: stored | transient`
* **Deduplication:** Hub writes to R2 using conditional `onlyIf: { etagDoesNotMatch: "*" }` and verifies the SHA-256 digest on stream completion, returning an `ArtifactRef` attached to `Result.Artifact`.

### Artifact Sets (Large Downloads)

With `"storeLarge": true` on a request and `"sets": {"maxBytes": 268435456}` in `artifacts`, a node that advertises `artifact-sets-v1` stores a text body over `maxBytes` whole. The hub sends both only to such nodes. `artifacts.mode` is `"sets"` when the job takes nothing else (a private tenant).

1. The node streams the body to disk and cuts it into blocks of at most 1 MiB that end after a newline where possible and never inside a UTF-8 character.
2. Each block is a `PUT /agent/artifacts/<blobSha256>` as above plus `X-Artifact-Kind: set-block`. At most 4 run at once.
3. Last comes the index, with `X-Artifact-Kind: set-index`: JSON `{"type":"edgefetch-artifact-set","v":1,"contentType","sha256","bytes","chars","lines","blocks":[{"blob","content","bytes","chars","lines"}]}`. The hub checks version, block count, sizes, hash format and totals (`422 invalid_artifact_set`) and that this job uploaded every listed block with that content (`422 artifact_set_block_missing`).
4. The result carries `"artifactSet": {"id": "set:<blobSha256 of the index>", ...}`. The hub keeps only IDs it recorded for this job and replaces the numbers with its own.

Parts use the job's normal quotas: 400 objects, 128 MiB stored, 512 MiB of content. The largest set is 256 MiB of text in 274 blocks plus the index. An index is stored under `tmp|raw/sets/`, apart from other artifacts, so an artifact with index-like content never opens as `set:`. Sets of private tenants, blocks included, are under `private/<user>/`. A repeat upload renews blocks and index together. Every block is checked against its hash and the index when it is read.

If any part fails, the node returns what it would have without storage: `too_large`, or the finished site document alone.

---

## 6. Job Completion (`POST /agent/reply`)

Once the batch completes (or drains under `SIGTERM`), the Go agent uploads the gzipped JSON `crawl.FetchReply` envelope:

* **Endpoint:** `POST /agent/reply`
* **Headers:**
  * `Authorization: Bearer <agent_token>`
  * `Content-Type: application/json`
  * `Content-Encoding: gzip`
  * `X-Agent-Site: <site_id>`
  * `X-Job-Id: <jobId>`
  * `X-Job-Nonce: <jobNonce>`
* **Cooldown Propagation:** If any `Result` in `FetchReply.Results` reports HTTP `429` (or `retryAfterMs > 0` on a rate-limit response), `AgentHubDO` marks `(site, hostname)` cooled down so subsequent requests for that origin fail over to another healthy node. Bot challenges (`outcome: "challenge"`) and `robots.txt` / policy blocks (`outcome: "stop"`) are final and never retried on another node or IP.

---

## Node processing: `relay` messages from the Cloudflare hub

The Cloudflare hub reads no page itself. It hands each request that needs one to a node, whole, in a `relay` message, which the node answers with its built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`).

* **Hub → node (WebSocket):** `{"type":"relay","jobId":"rly_…","jobNonce":"…","relay":{"method","path","rawQuery","headers","bodyB64","userId"}}`. `userId` is the caller the hub authenticated; the node keeps that caller's pages and cache apart from everyone else's. Only `accept`, `content-type`, `mcp-protocol-version`, `mcp-session-id`, `traceparent` and `tracestate` are forwarded. The caller's `Authorization`, `x-api-key` and cookies never reach the node.
* **Paths:** a node answers relayed `/v1/*`, `/mcp` and `/openapi.json` requests. Nodes released after v2.8.40 also answer `/v2/*` and `/compat/*`, so the hub must forward those only to nodes on such a release. Anything else gets `403 relay_path_not_allowed`.
* **Node → hub:** `POST /agent/relay-reply` with the node's agent token, `X-Agent-Site`, `X-Job-Id`, `X-Job-Nonce` and a gzip JSON body `{"status","headers","bodyB64","artifacts"}`. `artifacts` holds the pages to store (`{"markdown","private"}`, up to 8 MiB together), so that the hub can serve the `md:<sha256>` IDs the body names. The hub computes each ID itself and stores the page for the caller it authenticated. The hub reads the body only after a shard confirms it is waiting for that job from that node, with that nonce (constant-time compare); anything else gets `404 unknown_job`.
* **Keys stay on the hub:** for a company profile the hub asks Google Maps itself and sends the answer as `company.places`. For a site whose API needs a key (the caller's, their vault's or the hub's) the hub asks that API and sends the answer as `officialApis` (`{"url","status","contentType","body","truncated"}`), which the node formats. When the caller accepts a kept answer (`maxAge`), the hub first sends the request with `onlyCached: true`; the node then answers from its cache or with `404 not_cached`, and only then is the API asked. Web searches go through `/agent/relay-search` below.
* **Large files:** with `largeFiles: {"maxBytes"}`, the node keeps a text file over its byte cap on the hub as an artifact set (section 5), under the relay's `jobId` and `jobNonce`. The hub decides whose file it is.
* **Traces:** the reply's `trace` names the adapter that answered, the outcome and, for a jobs search, its counts. The hub copies those onto its own span and ignores every other name.
* **robots.txt:** when a request asks to ignore robots.txt, `robotsBypassHosts` names the sites for which the hub's owner allows that. The node refuses every other site, and its own list does not count.
* **Catalogs:** the reply to `/v1/catalog` also carries `catalog: {"products", "hashes"}`, with one product in JSON on each line. The hub keeps the run, names it, and compares it with the caller's last complete run. A node keeps nothing of it.
* **Node → hub:** `POST /agent/relay-search` with the same headers and a JSON body `{"query", "maxResults", "mode"}`, when the request carried `search`. The hub runs the web search with its own provider keys, for the caller of that request, and answers `{"status", "results", "failedProviders"}`. It works only for the node that is answering the request, until it has answered, and at most 40 times.
* **Limits:** a 4 MiB request body, a 16 MiB response body (24 MiB as a reply envelope), and 120 s on the node (130 s on the hub, then `504 relay_timeout`). A node answers 8 relays at once. One more waits up to 20 s, then the node answers `503 relay_node_busy`, and the hub tries the next node.
* **Which requests:** `POST /v1/scrape`, `/v1/extract`, `/v1/map`, `/v1/jobs`, `/v1/company`, `/v1/catalog` and `/v1/interact`, from the owner and from members, after the hub's own checks (scopes, quotas, caller cookies). What needs the hub's storage or language model (a collection, `changes`, `llm`) is taken out of the request, and done on the whole `pages` the node sends back when `wantPages` is set.
* **Crawls:** the hub runs and stores a crawl, and asks for it in steps: a relayed `/v1/crawl` with `crawl: {"state","seconds"}`. The node reads pages for up to `seconds` (45 at most) and answers `{"done","state","total","data","errors"}`. The hub sends that `state` with the next step, to any node, so a crawl goes on when a node leaves.
* **Browser sessions:** a kept session lives on one node, so the hub puts that node's site ID in front of the session ID. The node signs its ID for `userId` and `principal` (the client the caller used) and refuses anyone else.
* **Which nodes:** only nodes reporting v2.9.4 or later, which follow every scrape option the hub forwards. With none connected, the hub answers `503 no_agents`.
