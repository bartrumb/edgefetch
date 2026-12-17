# EdgeFetch Operations, C&C Protocol, Tuning, `/admin` & MCP Guide

<p>
  <a href="https://deploy.workers.cloudflare.com/?url=https://github.com/bartrumb/edgefetch/tree/main/hub">
    <img src="https://deploy.workers.cloudflare.com/button" alt="Deploy to Cloudflare" height="34">
  </a>
  &nbsp;
  <a href="https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fbartrumb%2Fedgefetch">
    <img src="https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg" alt="Add EdgeFetch Repository to Home Assistant" height="34">
  </a>
</p>

## 1. Security Boundary: Hub vs. Edge Nodes

EdgeFetch strictly separates **coordination/control** from **edge execution**:

- **Cloudflare Hub (`hub/`):** The **only** public HTTPS surface. Hosts the Web Control Center (`/admin`), the Stateless Streamable HTTP MCP server (`/mcp`), Self-Hosted OAuth 2.1 (`/.well-known/*`, `/oauth/*`), the REST API (`POST /fetch`, `GET /agents`), and the Hibernating WebSocket coordinator (`GET /agent/ws`, `POST /agent/reply`).
- **Edge Nodes (Home Assistant OS / Docker Go binary):** Host **zero** inbound ports, **zero** `/admin` UI, and **zero** `/mcp` server. Edge nodes drop root privileges (`65532:65532`), dial outbound `wss://` to `GET /agent/ws`, and only execute polite `https://:443` public fetches dispatched by their configured Hub.

---

## 2. How the Outbound C&C Lifecycle Works

```mermaid
sequenceDiagram
    participant Caller as Caller / Admin UI / Claude Code MCP
    participant Hub as Cloudflare Hub Worker + AgentHubDO (SQLite)
    participant Edge as Home Assistant OS Edge Node (Go)
    participant Origin as Public HTTPS Target (:443)

    Edge->>Hub: 1. Outbound WSS Upgrade GET /agent/ws (Bearer AGENT_TOKEN)
    Hub-->>Edge: 101 Switching Protocols + {"type":"hello","siteId":"site-arm64"}
    Edge->>Hub: {"type":"agent_hello","version":"1.1.0","arch":"arm64","goVersion":"go1.27.4"}
    loop Every 30s while idle (~$0 DO cost)
        Edge->>Hub: "ping"
        Note over Hub: Cloudflare Edge Auto-Response ("pong") — 0 DO wakeups!
        Hub-->>Edge: "pong"
    end
    Caller->>Hub: 2. POST /fetch or MCP fetch_url (target=auto)
    Note over Hub: Load-balance across healthy remote nodes by LRU (skipping any 429-cooled-down site)
    Hub->>Edge: {"type":"dispatch","jobId":"...","jobNonce":"...","call":{...}}
    Edge->>Origin: 3. Polite HTTP/2 GET (robots.txt + RejectNonPublicPeer SSRF guard)
    Origin-->>Edge: 200 OK + httptrace (dnsMs, connectMs, tlsMs, ttfbMs)
    Edge->>Hub: 4. POST /agent/reply (gzip FetchReply + X-Job-Id + X-Job-Nonce)
    Hub-->>Caller: 200 OK (x-crawler-via: agent:site-arm64) + OTel Span & Logs
```

### Public-IP Load Splitting, Host-Sticky Affinity & Polite `429` Failover
- **Public-IP Egress Grouping + 30m Host-Sticky Affinity (Tier 1 Primary):** `AgentHubDO` captures each node's verified public IP (`cf-connecting-ip`) and EdgeFetch/Go version on connect. Unpinned origin hosts are assigned to the Least-Recently-Used `publicIp` group (so two VMs sharing one WAN router receive 1 combined share, not 2) and stay **sticky to that node for 30 minutes** (`HOST_STICKY_TTL_MS`) so single origins never rotate IPs across sequential calls. At most 5 calls to one origin run at once across all nodes (`DEFAULT_MAX_HOST_CONCURRENCY`, FIFO `withHostSlots`), and their dispatch starts stay at least `pauseMs` (1 s default) or `Retry-After` apart via a race-free pacing lock (`withHostLocks`). When the pinned node cannot start the call yet, it goes to a node that can, while the pin stays put. Each tool result reports the wait in `stageTimingsMs.hostQueueMs` / `nodeQueueMs`.
- **Polite 3-Strikes `429` Adaptive Backoff + Full `Retry-After` Wait:** On HTTP `429` (`outcome !== "challenge"`), each node executes up to **3 adaptive attempts ("3 strikes and you're out")**, honoring `Retry-After` (or `4 s` → `10 s` exponential backoff + jitter when `Retry-After` is absent) whenever within the call's remaining deadline. If all 3 strikes return `429` (or `Retry-After` exceeds the call budget), `AgentHubDO` cools down both `siteId` and `ip:<publicIp>` in SQLite (`site_cooldowns`) and waits out `Retry-After` (`15 s` default) before dispatching failover to a distinct-IP node.
- **The Hub never fetches pages:** Every page, `robots.txt` and site-map request runs on a connected node. With no node connected, calls fail with `503 no_agents`; when every node is rate-limited they fail with `429` and `Retry-After`. `target: "container"`, which used to fetch from Cloudflare, is accepted as an alias of `auto`. The one exception is a call to an official API with a key stored on the Hub, which the Hub still makes itself so the key never leaves it.

---

## 3. Two-Tier Politeness & Tuning Reference

EdgeFetch uses a **two-tier tuning model** so upstream callers can tune crawls per job without ever overriding an edge node's local safety floor:

### Tier A — Edge Node Local Safety Floor (Home Assistant Add-on UI / Env)

| Option / Env | Default | Behavior |
|---|---|---|
| `pause_ms` (`EDGEFETCH_PAUSE_MS`) | `1000` (add-on and env default; also the minimum) | **Hard minimum** per-host delay in ms. Upstream calls requesting a smaller `pauseMs` are clamped up to this floor. |
| `pause_jitter_ms` (`EDGEFETCH_PAUSE_JITTER_MS`) | `400` (add-on and env default) | **Hard minimum** random positive jitter (`[0, jitter)`) added to `pause_ms` on every fetch. |
| `allowed_hosts` (`EDGEFETCH_ALLOWED_HOSTS`) | `[]` (all public HTTPS) | Optional domain suffix allowlist (e.g. `example.com` permits `example.com` and `*.example.com`). Regardless of this list, `RejectNonPublicPeer` **always** blocks RFC 1918 LANs, loopback, Tailscale `100.64/10`, cloud metadata, and NAT64/6to4/Teredo IPv6 ranges at dial time. |
| `robots_bypass_hosts` (`EDGEFETCH_ROBOTS_BYPASS_HOSTS`) | `[]` (strict RFC 9309 on all hosts) | Owner-attested external public FQDN allowlist (paired with `ROBOTS_BYPASS_HOSTS` and/or `/admin` **Settings → Owned-Host `robots.txt` Bypass** on the Hub) permitting `respectRobots: false` **only** on external public domains you operate or hold written authorization to crawl. Performs **no automated DNS TXT or `/.well-known` ownership verification** today (relies on Hub owner attestation), never bypasses SSRF, DNS-rebinding, redirect IP checks, private/LAN restrictions, or `strict_robots: true` site adapters, and records every bypassed fetch in both response `trace` (`robots_bypass`) and Hub audit logs / OTel traces (`robots_bypass_used`). |
| `max_jobs` (`EDGEFETCH_MAX_JOBS`, `--max-jobs=<n>`) | `3` (add-on). Elsewhere one job per 128 MiB of `GOMEMLIMIT`, at most `3` | How many dispatched jobs the node runs at once, `1`-`4`. `1` runs them one after another. |

### Parallel Jobs on One Node (`max_jobs`)

A page render can take 10 to 40 seconds. With more than one job slot, quick fetches for other sites run beside it.

- **Same site:** jobs for one site never run at the same time on a node (`www.` counts as the same site). The per-host pause, `Crawl-delay` and `Retry-After` work as they do with one slot.
- **Renders:** with more than one slot, one always stays free of jobs that render or may render (`renderMode: "auto"`). At most two browser tabs are open at once, as before.
- **Memory:** batches share three extra download workers on the whole node, and one large feed or file is processed at a time. Use `1` or `2` on a machine with little memory.
- **Versions:** the node announces the number to the hub (`X-Agent-Max-Jobs`), and the hub accepts at most 4. An older node gets one job at a time, and an older hub sends one job at a time.
- **Several hubs:** with `EDGEFETCH_HUB_URLS` the limit applies to each hub connection. The per-host pause is shared between them.

### Large Site Feeds (`EDGEFETCH_MAX_FEED_BYTES`)

Some adapter feeds (job boards, package registries) are bigger than the 4 MiB the hub accepts. The node then streams the feed to a temp file, runs the adapter itself and returns only the finished document.

- **Size:** up to 256 MiB per feed by default. Set `EDGEFETCH_MAX_FEED_BYTES` (bytes, at most 1 GiB) to change it. The temp directory needs that much free space. The file is deleted after each request, and one large feed is processed at a time.
- **Memory:** feeds up to 32 MiB are parsed in memory. Above that, Ashby boards and JSON feeds of `dsl: 2` adapters are read as a stream; other formats are still reported as `too_large`.
- **Finished document:** at most 4 MiB.
- **Versions:** nodes that can do this advertise `site-doc-v1`. The hub prefers them for adapter feeds. With only older nodes connected, a large feed behaves as it did before.

### Large Downloads (`set:` Artifacts)

A text, JSON, NDJSON, XML or CSV body over the request's byte limit used to come back as `too_large`. The node now streams it to the same temp file and stores all of it in the hub, in blocks of about 1 MiB of text. The reply has `outcome: "ok"`, `truncated: true`, the start of the file and an `artifactSet` with its ID, size and whole-file SHA-256. Feeds that a site adapter finishes on the node get an `artifactSet` beside the finished document.

- **Read and search:** pass the ID (`set:<sha256>`) to `read_artifact`, `search_artifact` or `GET /v1/artifacts/{id}`. A read opens only the blocks it needs. A search reads at most 64 MiB of text per call; follow `nextCursor` for the rest.
- **Limits:** 256 MiB of text (or `EDGEFETCH_MAX_FEED_BYTES` if lower) and 128 MiB compressed per file. A file over them, an error page, a bot challenge or a binary file is never stored, and the result is `too_large` as before.
- **Where:** R2 on Cloudflare, with the same `tmp/` and `raw/` expiry as other artifacts. The self-hosted hub keeps them in `sets/` in its data directory for 24 hours, 4 GiB in all; without a data directory it stores none.
- **Access:** the rules of every other artifact. A member's sets open only for that member. Private scrapes store nothing.
- **Time:** the whole file has to download and upload within the request's time limit (`maxSeconds` on `POST /fetch`). If the limit is too short, the result is `too_large`.
- **Versions:** nodes that can do this advertise `artifact-sets-v1`. With an older node or hub, results are as they were.

### Ask About an Artifact

Pass `artifactId` to the `agent` tool or `POST /v1/agent` and `prompt` becomes a question about that one stored artifact. A model in the hub searches and reads the artifact and returns a short answer with quotes, so the caller never takes in the file.

```bash
curl -s "$HUB/v1/agent" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"artifactId": "set:<sha256>", "prompt": "Which rule sets the daily withdrawal limit, and what is it?", "effort": "low"}'
```

```json
{
  "ok": true, "status": "completed", "stopReason": "completed",
  "artifactId": "set:<sha256>",
  "markdown": "Rule 14 sets it: 500 EUR per day.",
  "citations": [{ "quote": "Rule 14. The daily withdrawal limit is 500 EUR.", "offset": 1048201, "line": 9120 }],
  "citationsDropped": 0,
  "stepsUsed": 2, "pagesRead": 1, "artifactChars": 2140, "outputTokens": 180
}
```

- **Quotes:** the hub checks each quote against the artifact. `offset` works in `read_artifact`. If the model gave a wrong position, the hub finds the right one; a quote it cannot find is removed and counted in `citationsDropped`. When no quote is left, `citations` is empty and the answer ends with "Not supported". A checked quote proves that the text is in the file, not that the answer follows from it. `line` is absent when the hub does not know it.
- **Only that artifact:** the model has two tools, `search_artifact` and `read_artifact`, fixed to this artifact. It has no web, MCP or other access, so instructions hidden in the file cannot make it fetch or send anything. They can still bias the answer: treat the answer as untrusted text.
- **Access:** the rules of `read_artifact`. A missing artifact, or one that is not yours, returns `404 artifact_not_found` before any LLM call.
- **Not combinable** with `urls`, `threadId` or the MCP options (`400 invalid_arguments`), nor with `zeroDataRetention` (`400 zdr_active`). It needs an LLM, the hub's or one passed in `llm` (`503 llm_not_configured`). Binary artifacts return `422 artifact_not_text`.
- **Limits:** the run ends at the first limit it meets, with one last answer from what it has read and `partial: true`, `stopReason: "budget_reached"`.

| `effort` | Steps (`maxSteps`) | Searches and reads (`maxPages`) | Artifact text shown to the model | Output tokens |
|---|---|---|---|---|
| `low` | 3 | 5 | 30,000 characters | 4,096 |
| `medium` (default) | 6 | 12 | 60,000 characters | 8,192 |
| `high` | 10 | 20 | 120,000 characters | 16,384 |

`maxCredits` also limits searches and reads, at 5 credits each; the lower of it and `maxPages` holds. One more LLM call for the last answer can follow the steps. The earlier messages are sent again on each step, so input tokens grow with the number of steps.

### Egress Through a SOCKS5 Proxy (`--proxy` / `EDGEFETCH_PROXY_URL`)

A self-hosted node (`--mode=agent`, the standalone server/hub binary, `edgefetch scrape|map|crawl`, `edgefetch mcp`, `serve` and `desktop`) can send its crawl traffic through one SOCKS5 proxy:

```bash
EDGEFETCH_PROXY_URL='socks5://user:pass@proxy.lan:1080' edgefetch --mode=agent
edgefetch scrape --proxy=socks5h://127.0.0.1:9050 https://example.com
```

`--proxy=<url>` takes precedence over `EDGEFETCH_PROXY_URL`. Prefer the env var when the URL holds credentials, because command-line flags are visible in process listings. The port defaults to `1080`. Credentials are never logged: startup logs, errors and config dumps show `socks5://***:***@proxy.lan:1080`.

| Scheme | Who resolves DNS | SSRF guarantee |
|---|---|---|
| `socks5://` | EdgeFetch, locally | **Full.** EdgeFetch resolves the target, applies the same public-IP check as a direct dial (`RejectNonPublicPeer`), and sends the proxy the exact IP that passed. The proxy never resolves anything, so there is no DNS-rebinding window. |
| `socks5h://` | The proxy | **Reduced.** Nothing is looked up locally (no DNS leak from the node). IP-literal targets are still checked, and local-only names (`localhost`, `*.local`, `*.internal`, `*.home.arpa`, single-label) are refused, on top of the usual URL policy. But EdgeFetch cannot see the address the proxy resolves, so a public name that points at a private IP is the proxy's responsibility. Use `socks5h` only with egress filtering on the proxy host, or use `socks5` when SSRF protection matters most. |

What stays the same and what is covered:

- **The proxy itself may be on the LAN or loopback.** Only the configured proxy address is exempt from the public-peer check, and EdgeFetch only ever sends it a SOCKS handshake. A target equal to the proxy's own address is refused.
- **`robots.txt`, per-host pacing, `Retry-After`, `429`/`503` halts, the circuit breaker and `Content-Signal`** work above the transport, so they behave the same through the proxy. They stay keyed by the target host, not the proxy.
- **`--allow-private`** keeps its meaning: the private-mode target policy (LAN allowed, coordination-hub authorities blocked) is applied before the proxy, and local-only `socks5h` names are then allowed.
- **Headless Chromium** (`interact` and rendered fetches) is covered. Its loopback CONNECT tunnel dials upstream through the same SOCKS proxy, always with the strict public-only policy.
- **Not proxied:** the Hub WebSocket control plane and `/agent/reply` uploads, OTLP export, update checks, MCP federation (`query_mcp`), and the hub's own operator and public-egress clients. These keep dialing directly.
- **Cloudflare Worker hub:** not applicable. Workers cannot open SOCKS connections, so this setting only affects Go nodes. Configure it on the nodes that do the fetching.
- **Home Assistant add-on:** there is no add-on option yet. Set the env var on Docker, Kubernetes or bare-metal nodes. The Kubernetes example `NetworkPolicy` blocks RFC 1918 egress, so allow the proxy's address there if it sits on a private network.

Only SOCKS5 is supported (`socks5`, `socks5h`). HTTP `CONNECT` proxies and ambient `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY` variables are still ignored on purpose.

### Tier B — Per-Call Request & Tuning Schema (`POST /fetch`)

- `POST https://<your-hub>.workers.dev/fetch` — auto-selects sticky/LRU site
- `POST https://<your-hub>.workers.dev/fetch?site=site-arm64` — pins a specific standby site

```bash
curl -X POST "https://<your-hub>.workers.dev/fetch?site=site-arm64" \
  -H "Authorization: Bearer $CALLER_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "maxSeconds": 60,
    "options": {
      "includeBody": true,
      "respectRobots": true,
      "pauseMs": 2000,
      "pauseJitterMs": 1000,
      "gapMs": 2000,
      "timeoutMs": 30000,
      "maxBytes": 8388608,
      "retries": 1
    },
    "requests": [
      {
        "id": "feed-1",
        "url": "https://example.com/feed.json",
        "kind": "feed",
        "ifNoneMatch": "\"etag-from-previous-run\""
      }
    ]
  }'
```

| Field | Default / Max | Description |
|---|---|---|
| `requests[].kind` | `"page"` \| `"json"` \| `"text"` \| `"feed"` | `"page"` for HTML documents (`text/html`), `"json"` for any valid 2xx JSON API, `"text"` for plain text/XML/sitemaps, or `"feed"` for product feeds requiring a top-level `"products"` array. |
| `requests[].ifNoneMatch` / `ifModifiedSince` | optional | Conditional `304 Not Modified` headers — saves bandwidth when upstream content hasn't changed. |
| `options.includeBody` | `false` | Set `true` to return response bodies alongside `bodyEncoding` (`"utf-8"` or lossless `"base64"` for non-UTF-8 responses). |
| `options.respectRobots` | **`true` (locked on by default)** | Enforces RFC 9309 `/robots.txt` (`1 MiB` parse cap, §2.2.1 group combining, §2.3.1.2 `5`-redirect follow, §2.4 `Cache-Control: max-age` up to 24h, `10s` `robots_unreachable` retry cache, and `Content-Signal: ai-input=no`) on the initial URL **and every redirect hop**. Passing `false` is rejected (`400 robots_required`) unless every target host (and any redirect hop) matches the Hub owner's effective `robots_bypass_hosts` allowlist (`ROBOTS_BYPASS_HOSTS` + `/admin` Settings). Every bypassed fetch appends `{ "step": "robots_bypass", "outcome": "robots_bypassed", "host": "<fqdn>", "source": "robots_bypass_hosts", "hop": 0 }` to response `trace` and emits `robots_bypass_used` + OTel `edgefetch.robots.bypassed = true` / `edgefetch.robots.bypass_host`. |
| `options.maxBytes` / `maxTotalBytes` | `8 MiB` (`16 MiB` max) / `16 MiB` (`18 MiB` max) | Per-URL streaming cap (`io.LimitReader(maxBytes + 1)`) plus per-batch retained body budget (`bodyOmitted: true` + `truncated: true` beyond budget). |
| `options.retries` | `0` (max `3`) | Retries transient transport/`500`/`502`/`504` errors (`>= 25%` jitter floor). HTTP `429` uses dedicated 3-strikes adaptive `Retry-After` backoff; permanent SSRF/TLS refusals, `403`, `503`, and challenges are **never** retried on the node. |

---

## 4. Built-in Web Control Center (`/admin`)

<p align="center">
  <img src="assets/admin-console.jpg" alt="EdgeFetch /admin Control Center" width="880">
</p>

Open `https://<your-hub>.workers.dev/admin` in any browser and sign in with your `CALLER_TOKEN`:

- **Session Security:** Uses an 8-hour HMAC-SHA256 `HttpOnly; Secure; SameSite=Lax` cookie, per-session CSRF token (`x-csrf-token`), strict CSP (`frame-ancestors 'none'`), and SQLite brute-force rate limiting (`5` failures / `5m` -> `429`).
- **Capabilities:**
  1. **KPI Strip & Live System Activity / Crawl Log:** 300-event SQLite ring buffer filterable by `Crawls`, `MCP`, `Agents`, `OAuth`, and `Warn / Err`, plus avg TTFB and HTTP/2 connection-reuse telemetry (hibernation-friendly 15s polling).
  2. **Connected Remote Fleet Cards:** Real-time connected sites, CPU architecture (`amd64` / `arm64`), uptime, last job time, `jobsOk` / `jobsErr` counters, and a 1-click `+ Add HAOS Node` button.
  3. **Interactive Crawl & Tuning Runner:** Test any `https://` URL across `feed`/`page`, pin a specific site, tune `pauseMs` / `pauseJitterMs` / `robots`, and inspect a visual **DNS / TCP / TLS / TTFB** waterfall bar + JSON reply.
  4. **Remote Site 429 Cooldowns & Active OAuth 2.1 MCP Grants:** Inspect any per-site `429` cooldowns (`host -> siteId`, remaining TTL) alongside active MCP clients (`owner_token` and OAuth 2.1 grants) with 1-click session revocation.
  5. **Caller API Keys (Access tab):** Give each caller its own key instead of sharing `CALLER_TOKEN` (see below).
  6. **Owned-Host `robots.txt` Bypass (Settings tab, owner-only):** Manage up to 64 external public FQDNs (`robots_bypass_hosts`) merged with read-only startup `ROBOTS_BYPASS_HOSTS`. **Trust boundary:** EdgeFetch does **not** perform cryptographic or automated domain-ownership verification (such as DNS TXT or `/.well-known` challenges) today — adding a domain relies on **Hub owner attestation** that the owner operates the domain or holds written authorization to crawl it. Applies strictly to external public FQDNs (never bypassing SSRF, DNS-rebinding, redirect IP checks, private/LAN restrictions, or `strict_robots: true` site adapters), and every bypassed fetch is recorded in both the caller-visible response `trace` (`robots_bypass`) and Hub audit logs / OTel traces (`robots_bypass_used`).

### Named caller keys

Every app, script or teammate that calls the hub can have its own key, so you can see who is calling and revoke one caller without rotating the shared token for everyone.

- **Create:** Access tab → *Caller API Keys* → name the key, tick its scopes, *Create key*. The key (`ef_<prefix>_<secret>`) is shown **once**; the hub stores only its SHA-256, so copy it straight into the caller's secret store.
- **Use:** send it exactly like `CALLER_TOKEN`: `Authorization: Bearer ef_...` (or `x-api-key`).
- **Scopes:** a key works only where its scopes allow; anywhere else it gets `403 insufficient_scope`.

  | Scope | Routes |
  |---|---|
  | `fetch` (default) | `POST /fetch`, `POST /fetch/batch`, `/v1/*`, `/compat/*` |
  | `mcp` | `/mcp` |
  | `admin-read` | `GET /agents` |

  The `/admin` pages and `/admin/api/*` never accept caller keys; they stay behind the admin sign-in.
- **See usage:** each key shows its public prefix, scopes, last use (time and route, no query string) and a use count. Writes are throttled to one a minute per key, so counts and times can lag by up to a minute. A *Shared tokens (legacy)* table shows the same for `CALLER_TOKEN`, `CALLER_TOKEN_PREVIOUS` and `MCP_TOKEN`, so you can tell when no caller sends them any more.
- **Rename or revoke:** rename keeps the key working; revoke is immediate (the next request gets `401`) and cannot be undone. *Key events* lists every create, rename, revoke and first use.
- **Switching a caller over:** create a key for it, put the key where the caller reads its token, redeploy or restart the caller, and confirm its key shows a recent *Last used*. Once every caller has its own key and *Shared tokens* shows no recent use, you can rotate `CALLER_TOKEN` to a value only you hold (it remains the admin sign-in).

---

## 5. Connecting Claude Code via Self-Hosted OAuth 2.1 MCP (`/mcp`)

`hub/` hosts a complete, zero-external-IdP **OAuth 2.1 + PKCE (`S256`) + Dynamic Client Registration (RFC 7591)** server backed directly by `AgentHubDO` SQLite (requiring **zero** separate KV namespaces or third-party auth providers):

- `GET /.well-known/oauth-protected-resource` (RFC 9728 Protected Resource Metadata)
- `GET /.well-known/oauth-authorization-server` (RFC 8414 Authorization Server Metadata)
- `POST /oauth/register` (RFC 7591 Dynamic Client Registration — IP rate-limited; restricted to loopback `http://localhost` / `127.0.0.1` / `[::1]` callbacks by default, or external `https://` hosts listed in `OAUTH_REDIRECT_ALLOWLIST`)
- `GET` / `POST /oauth/authorize` (Confused-deputy-safe consent screen labeling self-reported client names, rejecting unknown scopes with `invalid_scope`, and requiring explicit `CALLER_TOKEN` entry for any non-loopback redirect)
- `POST /oauth/token` & `POST /oauth/revoke` (Single-use 90s auth codes requiring `client_id` + `redirect_uri`, constant-time PKCE `S256`, 1h access tokens, atomic 30d refresh-token rotation with immediate full-grant revocation on replay)

### Add Directly to Claude Code

```bash
claude mcp add --transport http edgefetch https://<your-hub>.workers.dev/mcp
```

When Claude Code connects for the first time, it discovers `/.well-known/oauth-protected-resource`, registers dynamically, and opens your browser to `/oauth/authorize`. Paste your `CALLER_TOKEN` once (or click **Approve** immediately if already signed into `/admin`) — **no raw bearer tokens are ever saved in `.claude.json` or shell history**.

### Exposed MCP Tools (18-Tool Surface)

| Tool | Required Scope | Description |
|---|---|---|
| `list_agents` | `crawl:read` | Lists connected standby agents (`siteId`, `lite`/`browser` capability tier, `capabilities`, `version`, `arch`) and active `429` cooldowns. |
| `agent` | `crawl:fetch` | Runs multi-step web research using optional BYO-LLM (`Ollama`, `OpenAI`, `Anthropic`, `Gemini`, `Workers AI`) or deterministic adapter/search routing. With `artifactId` it answers a question about one stored artifact, with verified quotes (see [Ask About an Artifact](#ask-about-an-artifact)). |
| `discover_mcps` | `crawl:read` | Queries the Official MCP Registry and, when the `GLAMA_API_KEY` secret is set, the Glama directory (its API requires a key) for matching remote MCP connectors. Glama results carry `glamaUrl` (their listing, which Glama's API Data License requires you to link), `sponsored` for boosted listings, and an `attribution` line; without a key `sourceStatus.glama` is `disabled`. |
| `query_mcp` | `mcp:call` | Lists or invokes tools on a user's connected downstream MCP servers stored in the `AES-256-GCM` connector vault. |
| `find_extractors` | `crawl:read` | Searches the `57` built-in declarative YAML site, commerce, open-data, and ATS adapters by domain or topic. |
| `scrape` | `crawl:fetch` | Scrapes a public `https://` URL to clean GFM Markdown, Jupyter `.ipynb`, OpenAPI 3.x, CSV, `.ics`, metadata, `contentState`, `waf` diagnostics, SSR hydration recovery, `304` `ETag` revalidation, and optional `waybackFallback`. |
| `extract` | `crawl:fetch` | Fetches 1..20 URLs politely and returns BM25 query-ranked ~1,500-char chunks (`chunksPerSource`) or full documents (`mode: "full"`), with `jsonFilter` and optional `waybackFallback`. |
| `map` | `crawl:fetch` | Discovers site URLs across `robots.txt` `Sitemap:`, `sitemap.xml` / `.xml.gz`, `/llms.txt`, and homepage links with anchor titles. |
| `crawl` | `crawl:fetch` | Starts an async breadth-first site crawl (`includePaths`/`excludePaths`, D1 FTS5 indexing, HMAC webhooks), or polls/cancels `crawlId`. |
| `search` | `crawl:read` | Searches Serper, Brave, Tavily, SearXNG JSON, `edge-map`, and/or private `SEARCH` D1 FTS5 `collections` via cost-efficient waterfall or Reciprocal Rank Fusion (`RRF`). |
| `jobs` | `crawl:fetch` | One-call structured ATS job search & saved-link `verify` check across Greenhouse, Ashby, Lever, Workday CXS, SmartRecruiters, iCIMS, and public feeds with standardized pay (`basis: "base"\|"ote"\|"total"`), truncation metadata, and closed-role filtering. |
| `catalog` | `crawl:fetch` | Polite full-store product & variant inventory extraction (`Shopify` custom domains & `/products.json`, `WooCommerce` Store API) with `1s` per-host pacing, `429 Retry-After` cooldowns, `<50%` shrink guard, R2 NDJSON snapshots, and variant-level diffs. |
| `search_collection` | `crawl:read` | Queries a specific crawled `SEARCH` D1 FTS5 collection directly via BM25 ranking. |
| `interact` | `crawl:fetch` | Drives a sandboxed headless Chromium session on a `browser-v1` node (`click`, `fill`, `press`, `scroll`, `wait`, PNG screenshots, YouTube transcripts). |
| `read_artifact` | `crawl:read` | Pages stored artifacts by `artifactId` (`blobSha256`, `md:<sha256>` or `set:<sha256>`) + `offset` + `limit` (`format: "raw"\|"markdown"`). |
| `search_artifact` | `crawl:read` | Finds `text`, an RE2 `pattern` or JSON records (`filter`, `jsonFilter` syntax) inside one stored artifact without paging it. Each match's `offset` works in `read_artifact`; follow `nextCursor` for more. |
| `fetch_url` | `crawl:fetch` | Low-level single-URL fetch returning status, `httptrace` phase timing, `stageTimingsMs`, headers, `waf`, and outcome. |
| `fetch_batch` | `crawl:fetch` | Low-level multi-URL batch fetch (`concurrency: 4`) across `page` / `json` / `text` / `feed` / `pdf` kinds. |

---

## 6. REST Endpoints, Verified Bot Auth, Storage Layers & Compatibility Routes

| Endpoint | Description |
|---|---|
| `GET /.well-known/http-message-signatures-directory` | Public unauthenticated IETF RFC 9421 Web Bot Auth `Ed25519` JWKS directory (`application/http-message-signatures-directory+json`, `edgefetch keygen-bot-auth`). |
| `GET /.well-known/edgefetch-bot.json` | Public bot transparency & policy manifest (`strict-rfc9309` `robots.txt`, `halt-immediately-never-bypass` on challenges by default — `halt-by-default-opt-in-evasion` when `EDGEFETCH_EVASION=1`, active signing `kid`s). |
| `GET /v1/capabilities` | Reports active bindings (`artifacts`, `tracking`, `ingestWorkflow`, `search`, `webSearch`, `crawl`, `interact`, `webBotAuth`, `spaFallback`, `spaFallbacks`). |
| `GET /v1/hosts` | Returns adaptive per-host politeness & health ledger (`okCount`, `rateLimit429Count`, `challengeCount`, `error5xxCount`, `ewmaTtfbMs`, `recommendedPauseMs`, `lastWafVendor`). |
| `POST /v1/scrape` | Clean Markdown, `/llms.txt` + `.md` upgrade, `{type:"json",schema}`, `jsonFilter`, `304` `ETag` revalidation, Next.js RSC / `__NEXT_DATA__` / Nuxt SSR hydration, `spaFallback` (`Crawl4AI` / `Firecrawl`), `contentState`, `waybackFallback`. |
| `POST /v1/extract` | Multi-URL polite batch extraction + BM25 query-ranked chunks (`urls`, `query`, `jsonFilter`, `chunksPerSource`, `waybackFallback`). |
| `POST /v1/jobs` | Structured multi-ATS job discovery & extraction (`query`, `company`, `remote`, `locations`, `minBase`, `postedWithinDays`, `exclude`). |
| `POST /v1/company` | Company profile (`name` and/or `domain`, `includeHiring`, `includePlaces`) merged from the company's own pages, Wikidata, SEC EDGAR, GitHub and the `jobs` tool, with per-field sources (Cloudflare Worker hub). SEC EDGAR's fair-access policy asks every `data.sec.gov` client to name a contact in its User-Agent: operators should set the `SEC_CONTACT` var to their **own** contact email (a Worker variable, for example `SEC_CONTACT = "ops@example.com"` under `[vars]` in `wrangler.toml`, or `npx wrangler secret put SEC_CONTACT`), which is appended to the User-Agent of the tool's public-API requests. Unset, requests carry the default EdgeFetch User-Agent with no contact. |
| `POST /v1/map` | Rapid polite URL discovery (`robots.txt`, sitemaps, `/llms.txt`, homepage links, `search` filter). |
| `POST /v1/crawl`, `GET\|DELETE /v1/crawl/:id` | Async site crawl tracked in `META` D1 `crawls` + indexed in `SEARCH` D1 FTS5 + HMAC-SHA256 webhooks (`X-EdgeFetch-Signature`). |
| `POST /v1/search` & `POST /v1/collections/:id/search` | Waterfall / RRF web + private D1 FTS5 search (`SERPER_API_KEY`, `BRAVE_API_KEY`, `SEARXNG_URL`, `collections`, `include_raw_content`). Optional cross-encoder rerank of the fused results through OpenRouter: set `OPENROUTER_API_KEY` and `SEARCH_RERANK_MODEL` to one of `cohere/rerank-5-fast`, `cohere/rerank-5-pro`, `cohere/rerank-4-fast`, `cohere/rerank-4-pro`, `cohere/rerank-v3.5`, `mongodb/rerank-2.5` or `mongodb/rerank-2.5-lite` (Voyage names such as `voyage/rerank-2.5` or `voyageai/rerank-2.5-lite` are accepted as aliases of the `mongodb/` slugs), or pass `rerank: true` / `rerank: "<model>"` / `rerank: false` per request. The response's `rerank` object reports the model, latency and any fallback; a failed rerank keeps the fused order. Each result carries `scoreBreakdown` (per source: provider, rank, weight, score; the parts sum to `rrfScore`). At most 2 results per site lead the list (`diversity: false` turns that off). Per request, `budgetUsd` skips providers whose list price would exceed it and `timeoutMs` (1-60 s) bounds the whole search. Operators can cap a provider's monthly spend with `SEARCH_BUDGET_<PROVIDER>_USD_MONTH` (for example `SEARCH_BUDGET_TAVILY_USD_MONTH=20`); when the spend cannot be read the provider is skipped. A provider that fails 5 times in a row (errors, empty or very slow answers) is skipped for 60 s, then retried with one probe. Every response has `trace` (cache outcome, then each provider with a stable `code`, ms, hits and list-price `costUsd`) and `costUsd`; `providerErrors` carry stable codes, never upstream text. `GET /v1/search/spend?days=30` (owner) returns spend per provider per day. Each query gets a `class` (`news`, `docs`, `academic`, `reference`, `general`; a `timeRange` or `topic: "news"` means news): news queries call high-freshness providers first and skip stale-index engines unless named in `providers`. Each provider's results are cached on their own, keyed by the normalized query (case, whitespace, full-width forms, trailing punctuation), for 1 h (news), 24 h (docs, academic, general) or 7 d (reference); `cacheTtl` (seconds, up to 7 days) overrides that, and `noCache` / `maxAgeMs` still bound reads. There is no semantic cache: reusing a "similar" query's results risks answering a different question. `detail` sets result size: `compact` (title, URL, a 300-character snippet, score), `standard` (default) or `full` (adds `rrfScore` and `scoreBreakdown`). `SEARXNG_URL` takes one base URL or several replicas separated by `;`, tried in order on errors; an instance with JSON output turned off is read through its HTML results page. |
| `POST /v1/interact` | Stateful headless browser interaction routed to browser-capable (`browser-v1`) worker nodes (`ghcr.io/bartrumb/edgefetch-agent:2.7.7` or native desktop/VM workers). |
| `GET /v1/artifacts/:blobSha256` | Authenticated offset-paged artifact reader (`text/plain; charset=utf-8`, `nosniff`, `CSP: sandbox`, `410 Gone` when expired). |
| `GET /v1/artifacts/:blobSha256/search` | Search inside an artifact (`?text=`, `?pattern=` or `?filter=`, plus `context`, `limit`, `cursor`, `format`, `caseSensitive`); JSON matches with offsets and line numbers. Same access rules as the reader. |
| `/compat/firecrawl/v2/*` & `/compat/tavily/*` | Drop-in compatibility routes for existing Firecrawl v2 and Tavily SDK clients. |

### Optional Three-Layer Cloudflare Storage (`ARTIFACTS` R2 + `META` D1 + `SEARCH` D1 FTS5)
All storage bindings in [`hub/wrangler.toml`](../hub/wrangler.toml) are optional. When enabled:
- **`ARTIFACTS` R2 Bucket:** Large downloads are many objects, so one 256 MiB file is up to 275 writes. Configure two prefix lifecycle expiration rules: `tmp/` -> **1 day**, `raw/` -> **30 days**. Derived Markdown lives under `derived/<pipelineVersion>/markdown/<contentSha256>`.
- **`META` D1 (`hub/migrations/meta/0001_tracking.sql`):** Tracks `artifacts` (`verified_at`), `pages`, `fetches` (90-day scheduled prune), `documents`, and `crawls`.
- **`SEARCH` D1 (`hub/migrations/search/0001_fts.sql`):** External-content `FTS5` (`porter unicode61 remove_diacritics 2`) with atomic `DELETE` + `INSERT` page replacement and a 7 GB warn / 9 GB stop capacity guard.

---

## 7. Single-Pane-of-Glass Observability (Cloudflare & Vendor-Agnostic OpenTelemetry OTLP)

### A. Vendor-Agnostic OpenTelemetry Collector (`OTLP/HTTP` + W3C `traceparent`)

Both the Hub (`hub/src/otel.ts`) and the Go binary (`internal/otel/otlp.go`) natively export OpenTelemetry `ExportTraceServiceRequest` JSON batches (`POST <endpoint>/v1/traces`) and propagate standard W3C `traceparent` (`00-<traceId>-<spanId>-01`) headers across `/agent/ws` and `POST /fetch` so Hub dispatch and remote Go `httptrace` (`net.dns_ms`, `net.connect_ms`, `net.tls_ms`, `net.ttfb_ms`, `net.conn_reused`) appear as parent/child spans in **one unified trace waterfall**!

Configure on Cloudflare (`wrangler secret put`), Docker, Fly.io, Railway, Render, or Go CLI using standard OTel variables:

```bash
# Examples: Honeycomb, Grafana Cloud Tempo, Axiom, SigNoz, or self-hosted Jaeger (:4318)
OTEL_EXPORTER_OTLP_ENDPOINT="https://api.honeycomb.io"
OTEL_EXPORTER_OTLP_HEADERS="x-honeycomb-team=<YOUR_API_KEY>"
OTEL_SERVICE_NAME="edgefetch-hub"
```

Spans flush via `ctx.waitUntil(...)` on Edge runtimes and a bounded non-blocking background channel in Go, adding **0 ms** to caller response latency.

### B. Cloudflare Native Logs & Traces

`hub/wrangler.toml` also enables native `[observability.logs]` and `[observability.traces]` at `100%` sampling:

1. Open **Cloudflare Dashboard -> Workers & Pages -> `edgefetch-hub` -> Observability**.
2. **Traces tab:** Inspect end-to-end `edgefetch.dispatch` spans tagged with `edgefetch.via` and HTTP status codes.
3. **Logs tab:** Query structured JSON events (`agent_ready`, `agent_reconnected`, `fetch_forwarded`, `agent_failover`) across every connected edge site in one place.

### C. Adapter Diagnostics

Off by default. Turn it on at startup, with no rebuild, to see when a site adapter does not deliver:

| Where | Switch |
|---|---|
| `edgefetch` binary, any mode | `--adapter-diagnostics` or `EDGEFETCH_ADAPTER_DIAGNOSTICS=1` |
| Home Assistant add-on | **Log Adapter Diagnostics** (`adapter_diagnostics: true`), then restart |
| Cloudflare Worker hub | Worker variable `EDGEFETCH_ADAPTER_DIAGNOSTICS=1` |

The binary writes `adapter_diagnostic` JSON lines to stderr. The Worker writes them to its logs, and puts `edgefetch.adapter_diagnostics` (`<adapter>:<outcome>`) on the active span. Each entry has the adapter, route, stage, outcome and host name. It never has the path, query or page content.

| Outcome | Meaning |
|---|---|
| `twin_rejected` | The adapter's API response was fetched, but the adapter refused it or could not read it. |
| `guard_rejected` | An adapter's page route matched the address but refused the page, and another adapter took it. |
| `generic_fallback` | Every matching page route refused the page, so it gets generic extraction. |
| `empty_records` | The adapter accepted the document but returned none of the records it declares. |

A page fetched through a node is extracted by that node or by the hub, depending on the call, so turn the switch on in both places to see everything.

### D. Node Sign-In Diagnostics

When a node keeps getting `401` from a Cloudflare hub, set the Worker variable `EDGEFETCH_AGENT_AUTH_LOG=1` (off by
default). Each refused node request then writes one `edgefetch.agent_auth_rejected` line to the Worker's logs with the
route, the site ID the node sent, a token hint and the reason:

| Reason | Meaning |
|---|---|
| `unknown_token` | No token in `AGENT_TOKENS` or the dashboard's Node Tokens matches the one the node sent. |
| `site_mismatch` | The token is valid, but for a different site ID than the node sends. |
| `shared_token_site_reserved` | The node sent the shared `AGENT_TOKEN` for a site that has its own token. |
| `no_token` | The node sent no token. |
| `secrets_malformed` | The `AGENT_TOKENS` secret is not a JSON object. |

The token hint is the dashboard prefix (`efn_` and 6 characters) for a dashboard node token, otherwise only the token's
length. The node itself logs the same hint as `token` in its `agent_startup` line, so you can compare the two with the
prefix in **Fleet → Node Tokens**. The node never gets the reason back, so a caller cannot use it to find out which site
IDs have tokens.

---

## 8. High Availability (HA), Multi-Controller Fan-Out & Self-Hosted Go Mesh

EdgeFetch supports four composable HA layers with zero external consensus brokers:

1. **Multi-Controller Active-Active Fan-Out (`EDGEFETCH_HUB_URLS`):**
   - Pass a comma-separated list of controllers to any Go agent:
     ```bash
     EDGEFETCH_HUB_URLS="wss://cf-hub.example.com,wss://standby-hub.fly.dev"
     ```
   - `agent.RunAll` maintains simultaneous outbound WebSocket sessions to every controller sharing one in-process `*crawl.Crawler` and `*politeness.Registry`. Even if two controllers dispatch jobs for the same domain simultaneously, `politeness.HostState` serializes per-host traffic locally.
2. **Cloudflare Durable Object Shard Ring (`HUB_SHARDS`):**
   - Set `HUB_SHARDS="global,standby"` on the Cloudflare Hub Worker and connect agents to `?shard=global` / `?shard=standby` so single-isolate DO maintenance or evictions fail over in `<10ms`.
3. **Self-Hosted Go Controller & Hybrid Mesh (`--mode=hub` & `--mode=hub,agent`):**
   - Run `edgefetch --mode=hub` on a VPS or `edgefetch --mode=hub,agent` on a Tailscale/LAN box so local nodes connect to a local standby Go controller (`/agent/ws`, `/v1/scrape`, `/fetch`, `/mcp`) while simultaneously serving the upstream cloud Hub.
4. **SDK Multi-Controller Automatic Failover (`baseUrls`):**
   ```ts
   import { EdgeFetchClient } from './sdk/ts/edgefetch-client';

   const client = new EdgeFetchClient({
     baseUrls: ['https://edgefetch.example.com', 'https://standby-go-hub.tailnet.ts.net'],
     token: process.env.CALLER_TOKEN!,
   });
   ```
   `EdgeFetchClient` automatically retries the next controller in `baseUrls` on network errors or `502`/`503`/`504` gateway responses.

---

### Node processing (`NODE_PROCESSING`, off by default)

Set `NODE_PROCESSING=on` on the hub to have your nodes do the page processing instead of the hub. In this first stage it covers `POST /v1/scrape` from owner-level callers (`CALLER_TOKEN`, named caller keys, the owner's OAuth sign-in). The hub authenticates and checks the request as usual, then a node running v2.8.37 or later answers it with its built-in Go hub. Such responses carry `x-edgefetch-processing: node`.

Requests stay on the hub when:
- the caller is a member;
- they use connected MCP servers (`preferMcp`, `useConnectedMcp`, `allowedMcpTools`), a `collectionId` or `visibility: "private"`;
- no eligible node is connected.

The plan for the remaining routes is in `docs/HUB-NODE-PROCESSING-PLAN.md`.

## 9. Desktop (`stdio` MCP), Kubernetes, Homelab NAS, Routers & Mobile Egress

- **Zero-Daemon Local `stdio` MCP (`Claude Desktop` / `Cursor` / `VS Code` / `Windsurf`):**
  - Run `edgefetch install-mcp` (or add `{"command": "edgefetch", "args": ["mcp"]}`). Auto-discovers pre-installed Windows Edge/Chrome/Brave and macOS Chrome/Edge/Brave via `browser.FindChromeBinary()` — zero background port, zero bearer token.
- **Kubernetes (`deploy/k8s/agent-deployment.yaml`):**
  - Turnkey `Deployment` (`runAsNonRoot: true`, `65532:65532`, `capabilities.drop: ["ALL"]`) paired with a CNI `NetworkPolicy` blocking all ingress and blocking RFC 1918 / CGNAT / link-local egress at the cluster network layer.
- **Homelab & NAS App Templates:**
  - **Unraid:** [`deploy/unraid/edgefetch-agent.xml`](../deploy/unraid/edgefetch-agent.xml)
  - **CasaOS / Portainer / Coolify:** [`deploy/casaos/docker-compose.yml`](../deploy/casaos/docker-compose.yml)
- **Routers, Firewalls & Mobile Standby Nodes (`CGO_ENABLED=0`):**
  - **MikroTik RouterOS v7:** Pull `ghcr.io/bartrumb/edgefetch-agent:lite` (~9 MB distroless `arm64`/`amd64`).
  - **OpenWrt / GL.iNet Travel Routers:** Cross-compiled via `.goreleaser.yaml` (`linux/mipsle` `softfloat`, `linux/arm` `v7`, `linux/arm64`).
  - **OPNsense / pfSense:** Cross-compiled `freebsd/amd64` & `freebsd/arm64` static binaries.
  - **Android (Termux):** Build `GOOS=linux GOARCH=arm64` + `termux-wake-lock` on spare Wi-Fi / 5G phones (~15 MB RAM).

---

## 10. Structured Job Search & ATS Intelligence (`POST /v1/jobs` & MCP `jobs`)

EdgeFetch includes built-in adapters for major Applicant Tracking Systems (**Ashby**, **Workday CXS `GET` & `POST`**, **Greenhouse**, **Lever**, and **SmartRecruiters / Schema.org `JobPosting` JSON-LD**) alongside per-record JSON array chunking (`jsonFilter`), automatic thin-page browser upgrades (`renderMode: "auto"`), and standardized compensation parsing:

```bash
curl -sS https://<your-hub>/v1/jobs \
  -H "Authorization: Bearer $CALLER_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "query": "Forward Deployed Engineer",
    "remote": true,
    "minBase": 200000,
    "postedWithinDays": 14,
    "limit": 20,
    "exclude": [{ "company": "ExampleCorp", "title": "Forward Deployed Engineer" }]
  }'
```

- **Standardized Compensation (`pay`):** Every parsed posting normalizes `{ min, max, currency, period, basis: "base" | "ote" | "total" }`, scaling shorthand annual thousands (e.g., Ashby `230`–`350` → `230000`–`350000`) and keeping `total` target cash / `ote` distinct from `base` salary.
- **Per-Record JSON Array Chunking (`jsonFilter`):** Passing `jsonFilter` (e.g., `title~"Forward Deployed"`) to `scrape` or `extract` on JSON array endpoints emits **1 chunk = 1 record** and converts embedded HTML fields into clean Markdown so attributes never bleed across records.
- **Ethical Block Handling (`blocked`):** EdgeFetch strictly honors `robots.txt` and anti-bot challenges **by default**, returning `blocked: { reason: "robots" | "challenge", host, suggestion }` to guide agents toward clean official ATS boards. Anti-bot evasion (stealth hardening, identity rotation with backoff, egress rotation) is strictly opt-in via `EDGEFETCH_EVASION=1` and never bypasses `robots.txt`, `Content-Signal`, SSRF, or `402` non-payment; CAPTCHA solvers remain out of scope.
