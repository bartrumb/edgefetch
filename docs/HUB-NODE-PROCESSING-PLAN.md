# Plan: the hub stops processing pages; nodes do it

Status: phases 0 and 1 are built; phases 2 to 5 are proposals. First measured 2026-11-30 on `main` at v2.8.38; free-plan limits and engine costs updated 2026-12-01.

## Goal

**One hub**, with everything it has today:
- admin, caller keys, OAuth, access policies, hub secrets;
- MCP and its federation;
- R2/D1 storage, search, the Durable Object coordinator.

**Except** that it no longer fetches or processes pages itself. Callers still get scrape, crawl, extract, map, interact, search, jobs, catalog and agent. A connected node does that work and the hub keeps the results.

Why:
1. **Go first.** Processing then runs only in Go on the nodes, never in the hub's WASM copy of the engine.
2. **The Workers free plan.** The hub stays inside 10 ms CPU per request (see "Does it fit the free plan"). Size is no longer a limit.
3. **The most efficient hub possible:** it never fetches anything itself, and possibly needs no Workflows.

**Decided 2026-12-01:**
- **The Cloudflare hub does no fetching at all.** Pages, search providers, federated MCP servers and catalogs are all fetched by nodes. There is no Cloudflare-side fallback.
- **One engine build.** Size is no longer a constraint, so the hub keeps the same `edgefetch-core.wasm` built from the one Go codebase and simply stops calling its processing ops. No separate control-plane-only build.

## How it works today

- A node **fetches** and returns **raw HTML** (`kind:'scrape'`, scrape.ts). The **hub** then runs the heavy steps in WASM:
  - HTML to Markdown, `extract_html_full` (scrape.ts; search-index.ts; map-crawl.ts);
  - formatters, `format_payload`;
  - cleaning, `finalize_markdown` (about 40 call sites);
  - prompt-injection checks, `detect_prompt_injection`;
  - site adapters, twins, schema.org, commerce;
  - WAF and content-state classification;
  - search chunking and indexing.
- Nodes only extract pages **over 4 MiB** themselves (`offloadOverBudgetDocumentOnNode`, internal/crawl/llms_scrape.go:499; hub accepts it at scrape.ts). Even then, some formats (links, images, branding, JSON schema) still need the hub.
- Crawls are orchestrated by the hub: CrawlWorkflow → `executeCrawlJob` (map-crawl.ts), which extracts and indexes each page on the hub.
- The hub no longer requests sites: the `container` target and its `429` overflow are gone (`container` is an alias of `auto`). Some service calls still come **from the Worker itself**: official-API calls that use a stored key (twin-transport.ts), search providers (web-search.ts), federated MCP calls (mcp-federation.ts) and catalog pulls.
- Every node already contains a **complete Go hub**: `cmd/edgefetch/hub_relay.go` (`newLocalHubRelay` → `hub.NewServer`), which answers whole API requests relayed to the node.

## Design

### Processing requests go to a node's built-in Go hub

1. The Cloudflare hub authenticates the caller as today: tokens, caller keys and scopes, OAuth, access policies, rate limits.
2. For a processing route (`/v1/{scrape,extract,interact,map,crawl,batch/scrape,search,jobs,company,salaries,catalog,agent}`, the matching `/v2` and `/compat` routes, and the MCP processing tools), the hub sends the existing **`relay` message** to a node (`docs/PROTOCOL.md`). The message carries:
   - method, path, query, body;
   - from phase 3, **the authenticated caller:** principal, userId, role, visibility, and the caller-key prefix for logging. Until then only owner-level requests are forwarded.
3. The node answers with its built-in Go hub (the relay code path, `internal/agent/relay.go`) and uploads large outputs as artifacts through the existing `PUT /agent/artifacts/:sha` path (proof-of-possession already exists).
4. The hub **stores and serves**:
   - the artifacts land in R2;
   - the node returns search chunks, which the hub writes to D1;
   - the hub caches the response, records usage and returns it.

Node selection reuses the coordinator: per-host pacing, 429 cooldowns and host affinity already live in the Durable Object.

### What the hub keeps

| Area | Stays on the hub | Engine (WASM) needed |
|---|---|---|
| Tokens, caller keys, OAuth, sessions | yes | no |
| Access policies, MCP tool filtering for members | yes | yes (`access_policy_*`); cache results so it runs rarely |
| Hub secrets, MCP vault, MCP registry and federation management | yes | yes (small ops) |
| Admin page and APIs | yes | only the cards above |
| Durable Object coordination, `/fetch` dispatch | yes | `resolve_adapter_policy` and `classify_detect_only` (small, could move to nodes) |
| R2 artifacts, D1 search queries, `read_artifact`, `search_artifact` | yes | `sanitize_slice` for slices, `artifact_search_*` fed in 512 Ki-char chunks; cap sizes (see below) |
| Daily cron | D1 pruning only | the EasyPrivacy refresh moves to nodes, which use the list |

### What leaves the hub

- All the processing listed under "How it works today": extraction, formatters, cleaning, injection checks, adapters, classification and chunking. **The node's Go code already does all of it.**
- Worker-side fetching: the `container` target, search provider calls, federated MCP tool calls and catalog pulls. These run on a node, so provider keys must be configured on the nodes, or passed per call from hub secrets over the node's authenticated socket.
- Probably the CrawlWorkflow and IngestWorkflow. The node runs the crawl; the hub records progress and results.

### The Go hub on nodes must support caller identity

**Built for scrape, extract, map and interact.** (A kept browser session still goes through the hub, which signs its ID and knows its node.) The relay message names the caller the Cloudflare hub authenticated (`userId`), and the node's hub acts as that member: a cache per user, private results, no owner rights. Pages it would store go back with the reply, and the Cloudflare hub stores them for the caller it authenticated, so a node never decides who owns a page. Still open: collections, and API keys kept in the hub's vault, which a node does not have.

## Does it fit the free plan

Limits (Workers Free, checked 2026-12-01):
- **10 ms CPU per request.** This is the limit that matters.
- **The same 10 ms in Durable Objects and in each Workflow step.** The Durable Objects limits page says Workers limits apply to them, and the Workflows pricing page lists 10 ms per step on the free plan. Moving work into the coordinator or a Workflow does not buy CPU on the free plan; only nodes do.
- 100k requests a day, 50 external subrequests per request, 5 cron triggers.
- **Size is no longer a limit.** On 2026-09-04 Cloudflare removed the compressed-size caps (3 MB free, 10 MB paid). Both plans now allow 64 MiB uncompressed ([changelog](https://developers.cloudflare.com/changelog/post/2026-09-04-increased-worker-size-limit/)). The hub is about 35 MB uncompressed (32.2 MB engine plus about 3 MB of JS), so it fits as it is.

### What the engine costs in CPU (2026-12-01)

Measured in Node 26 (the V8 engine workerd uses) against the release engine, `edgefetch-core.wasm` at 32.2 MB:

| Step | CPU |
|---|---|
| Compile the module | 39-55 ms (part of isolate startup, limit 1 s) |
| Start the Go runtime (`_initialize`), first engine call in an isolate | **31-46 ms** |
| First `extract_html_full` in a fresh isolate, 36 KB page | **222-272 ms** |
| Warm `extract_html_full`, same page | **about 28 ms** |

So on the free plan, any request that calls the engine goes over 10 ms: on a fresh isolate because of the runtime start, and on a warm one as soon as it extracts a page. **The rule for a free-plan hub is that normal requests never call the engine.** Processing must run on nodes, and the control-plane routes the hub keeps must stay engine-free.

**Size work is no longer needed.** The size breakdown measured on 2026-11-30 (`internal/extract` is 16.2 MB of the engine's 25.9 MB of code) and the rejected `wasm-opt` passes no longer drive any decision. A control-plane-only engine (phase 5) still helps only if it starts faster than the full one; measure that before building it.

**CPU per request on routes the hub keeps** (integration harness, real Worker code with SQLite Durable Object storage in the same process, warm, 200 requests per route):

| Route | avg CPU |
|---|---|
| GET /.well-known/oauth-protected-resource | 0.08 ms |
| GET /v1/capabilities (CALLER_TOKEN / caller key) | 0.31 / 0.47 ms |
| GET /agents (caller key) | 0.31 ms |
| POST /mcp tools/list (CALLER_TOKEN / OAuth member) | 0.47 / 0.63 ms |
| GET /admin page | 0.47 ms |
| GET /admin/api/caller-keys | 0.70 ms |
| GET /admin/api/state | 1.25 ms |
| GET /openapi.json | 1.56 ms |

**Everything the hub keeps is under 1.6 ms, more than 6x under the limit.**

**Engine calls on those routes** (2026-12-01, enforced by the `engine-free routes` test in `hub/test/hub-policy-integration.test.ts`, which counts every way into the engine):
- **Warm isolate: none**, on every route above and on `/health`.
- **Fresh isolate: none** on `/health`, discovery, `/v1/capabilities`, `/agents`, the admin page and `/openapi.json`. The first MCP or admin request resolves its caller's id once (`mcp_vault_resolve_user_id`), and `/admin/api/state` validates the vault key once (`mcp_vault_validate_master_key`). Both answers are then memoized for the isolate.

### Not proven yet (gates before calling it free-plan ready)

1. **Engine cold start in workerd.** Measured in Node at 31-46 ms (see above); confirm in workerd. The routes the hub keeps no longer call the engine on a warm isolate, and `/health` never does. The once-per-isolate calls on the first MCP or admin request remain; Cloudflare tolerates an isolate going over occasionally, so measure whether that is enough on a free account.
2. **Done: the vault-key check no longer runs on every request.** #193 memoized it per isolate. Phase 0 (2026-12-01) made one memo serve both the overlay and the admin pages, and made the overlay ask for the key only when overrides are stored, so a hub with none never starts the engine for it. It also memoized `mcp_vault_resolve_user_id`, which ran on every MCP and admin request.
3. **Large artifacts.** Reading an artifact unzips it and verifies SHA-256, and CPU grows with size up to 16 MiB. Fix: verify once when it is stored, serve verified artifacts without re-hashing, and cap slice sizes.
4. **Requests per day.** Each processing request is a hub request plus a node reply, so 2 of the 100k.

## Phases

| Phase | Work | Done when |
|---|---|---|
| **0. Quick wins** (built) | #193: import `compiled.json` once; memoize the vault-key check per isolate. 2026-12-01: one shared vault-key memo; the overlay validates the key only when overrides are stored; caller-id resolution memoized; the test hook counts every engine entry point; the `engine-free routes` test guards the control-plane routes. | No engine call on a warm isolate for the routes the hub keeps, and none ever on `/health` (test passes) |
| **1. Hand-off for the owner's scrape, extract and map** (built) | No Go change was needed: every node since v2.8.37 already answers `relay` messages with its built-in Go hub, acting as the owner. Hub side: the `NODE_PROCESSING` switch (default off); `AgentHubEngine.relayToNode` (nodes on 2.9.4+, busy nodes skipped, 130 s timeout); the `POST /agent/relay-reply` route (reply bound to node and nonce); `/v1/scrape`, `/v1/extract` and `/v1/map` forwarded for owner-level callers with no hub-only fields. Protocol notes in `docs/PROTOCOL.md`. | These routes work end to end through a node with the switch on |
| **2. Parity** (started) | A shared corpus runs on both hubs: the Cloudflare hub records its answers, and the node's relay path (`newLocalHubRelay`) is compared with them (see "Phase 2: the parity harness"). Close every gap in **Go** (the node's hub), never in TypeScript. Nodes accept relayed `/v2` and `/compat` requests from the next release. | `hub/test/fixtures/hub-parity/gaps.json` is empty |
| **3. Storage and identity** (started: scrape, extract and map) | Node artifacts to R2; search chunks to D1; crawl, batch and agent status from node progress; per-user ownership in the node's Go hub. | Member and private-visibility tests pass with the switch on |
| **4. Switch production** | Turn `NODE_PROCESSING` on for your hub; watch errors, latency and node load. | A week clean |
| **5. Remove the hub's processing** | Delete the processing code paths and every Worker-side fetch: the `container` target, search provider calls, federated MCP calls and catalog pulls. Keep the one engine build. Drop unused Workflows. Measure warm CPU and workerd cold start. Add CI gates: per-route CPU over 5 ms fails; the `engine-free routes` test covers every route the hub keeps; a test fails if hub code fetches anything other than its own bindings. | Gates pass; free-plan deploy tested on a fresh account |

## Phase 2: the parity harness

Started 2026-12-01. The plan said to rerun the existing hub suites with the switch on, but those suites fake the node and assert on the raw HTML it returns, so they cannot run against a real one. Instead, one corpus drives both hubs:

- `hub/test/fixtures/hub-parity/corpus.json`: fixture sites (HTML pages, a sitemap, JSON, RSS, plain text, a 404) and 31 requests across `/v1`, `/v2`, `/compat`, MCP and `/openapi.json`, including error cases.
- `hub/test/hub-parity.test.ts` sends each request to the Cloudflare hub with node processing off and checks the answers against `golden.json`.
- `cmd/edgefetch/hub_parity_test.go` sends the same requests through `newLocalHubRelay`, the code a node runs for a forwarded request, with the node's own URL policy (`crawl.PublicHTTPS`), and diffs each answer with `golden.json`.
- Every difference is pinned in `gaps.json`. The Go test fails on a new difference and on a pinned one that went away, so the list only shrinks on purpose. **Phase 2 is done when `gaps.json` is empty.**
- Ids, timestamps, timings and `via` are masked before comparing. OpenAPI is compared as its list of operations, MCP `tools/list` as its tool names, and MCP tool calls by their parsed result.
- After an intended change, regenerate with `EDGEFETCH_PARITY_UPDATE=1`: first the hub test (golden), then the Go test (gaps). `EDGEFETCH_PARITY_DUMP=<file>` writes the node's full answers for comparison by eye.

**What it found** (all 31 cases differ). Each line is a separate piece of work, to be fixed in Go:

| Gap | Cloudflare hub | Node (Go hub) | Status |
|---|---|---|---|
| Relay path allowlist | serves `/v2/*` and `/compat/*` | refused them with `403 relay_path_not_allowed` | **fixed** in this phase: nodes now accept them (`internal/agent/relay.go`); the hub must forward them only to nodes on the release that carries this |
| Document rendering | renders RSS/Atom feeds and JSON documents as Markdown, and keeps inline images | flattens a feed into run-together text, returns a JSON document as its raw string, and drops inline images | **fixed** on the node: `internal/docformat.Render` chooses the formatter the way the hub does, and the node's scrape path uses it for every non-HTML body instead of sending it to the HTML extractor. The node also honors `includeImages` (default true), so inline images stay. The hub's TypeScript copy of the choice is not switched over: phase 5 deletes it, and this test keeps the two in step until then |
| Scrape envelope | `pipelineVersion`, `contentState`, `wordCount`, `favicon`, `contentType`, `metadata.{canonicalUrl,language,wordCount,favicon,contentType}` | lacks those; adds `description`, `framework`, `images: null`, `outcome`, `problem`, `text`, `timing`, `metadata.sourceURL` | **fixed**: `scrapeEnvelope` in the Go hub builds the hub's envelope, and every answer (fresh, cached or adapter twin) keeps only the formats asked for; the default is `markdown`, `html` or `rawHtml` returns both, and the node now honors them (it used to ignore them). Nodes report the page's language and canonical URL. Go-only `hydration` and `schemaOrg` remain; the hub's equivalent is `structured` |
| URL errors | `400 invalid_url` for a missing, non-https or loopback URL | `400 missing_url` / `bad_url`, different messages | **fixed**: the Go hub gives `invalid_url` with the hub's message for each rejection (empty, unparsable, scheme, credentials, port, IP literal, non-public IP, disallowed host) |
| Origin error pages | a failed fetch gives `422` (`429` rate limit, `403` challenge or SSRF block, `413` body over the size cap; a DNS failure is also `422`, outcome `dns_not_found`) and a compact `{ok, url, outcome, status, problem}` body with `waf`, `hint` and `blocked` details | `200`, with the error page's text as content | **fixed**: `originErrorResponse` in the Go hub, built on the same Go WAF and blocked-info classifiers the hub calls. One pinned difference stays: with no problem text from the fetcher, the hub says `Origin scrape did not return HTTP 2xx`. Only the hub's own `container` fetch omits it; a node says `HTTP 404`, which is what callers will see once nodes do all fetching. Still open: the `Retry-After` header on a 429 |
| Extract | query-ranked `chunks`, `score`, `title`, `matchedQueryTerms` per result, `failedResults` | schema-style `data`, `matchedFields`, `unfilledFields` | **fixed**: the hub's chunker and BM25 ranker now live in Go (`internal/passages`), and the Go hub's extract returns the hub's passages on `/v1`, `/v2`, Tavily and MCP, scores included. Schema extraction is `/v1/agent`. The hub's TypeScript copy goes in phase 5; the Go hub's collections can switch to the same chunker |
| Map | `entries` with titles and sources, `sources`; keeps the trailing slash on the base URL | links only, in discovery order, from any host | **fixed**: the hub's map now lives in Go (`internal/hub/map_execute.go`, `map_discovery.go`): discovery sources, host scoping, sitemaps and their children, path patterns, search scoring, ordering, `entries` and `sources`. Two pinned differences stay, both from the hub's own `container` fetcher, which the hub stops using: it labels a 404 probe `not_found`, while a node labels it `skip` (as the hub reports whenever a node fetches) |
| Batch scrape | `202`, `status: scraping`, a status URL on the hub's public origin | the same, with the status URL on `relay.invalid` | open; the status URL and shared job records come with phase 3 |
| Search with no provider configured | `503 search_backend_unavailable` (was `search_providers_not_configured`) | `200 ok` | **fixed**: the node keeps no collection index (`NoLocalCollections`; collections live on the hub), so the shared search plan answers `503` as on the hub, and the Go routes pass the error body through (`/v1`, `/v2`, Tavily). Web search no longer needs a collection index to work at all |
| MCP tools | does not list `read_artifact`, `search_artifact` and `search_collection` when storage is off | lists them | **fixed**: `company` and `salaries` now run in Go (`internal/company/build.go`, `internal/hub/routes_company.go`), and `TestMCPToolSchemaParity` holds every Go tool's input properties to `MCP_TOOL_SCHEMAS`. The three extra tools stay pinned: the corpus runs the Cloudflare hub without storage |
| OpenAPI | full operation list | leaves out `/v1/mcp/catalog` and `/v1/mcp/shared`, which only the Cloudflare hub serves | **fixed**: both hubs serve `docs/openapi.json` and `docs/mcp-tools.json`, and a test checks that the Go hub serves every operation it describes |

Also seen: the node fetches `/llms.txt` and `/.well-known/llms.txt` on every scrape; the Cloudflare hub does not. The corpus does not pin request counts yet.

## Trade-offs

- **No node, no processing.** Today the hub can fall back to fetching from Cloudflare (the `container` target). After the change there is no fallback (decided 2026-12-01): processing routes return `503 no_nodes` when no node is connected. Admin, auth and stored results keep working.
- **The node's Go hub must match the Cloudflare hub's features.** Phase 2 finds every gap. Fixes go into Go, which is where the logic should live anyway.
- **Latency should improve.** Nodes send back processed Markdown instead of raw HTML, so less data travels.
- **Provider keys** (search APIs and others) must be available to the nodes.
