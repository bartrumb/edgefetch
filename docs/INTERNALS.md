# Internals

This file is for people who want to change EdgeFetch. It lists the rules that span packages, or that look like
accidents until you know the reason. Rules that concern one function are in comments next to that function. If you
change behaviour described here, change this file in the same commit.

Related documents: [ARCHITECTURE.md](ARCHITECTURE.md) for codebase SVG architecture diagrams and the package map, [PROTOCOL.md](PROTOCOL.md) for the hub and node wire format, [ADAPTERS.md](ADAPTERS.md) for
writing site adapters, [USAGE.md](USAGE.md) for configuration, and [SECURITY.md](../SECURITY.md) for the threat model.

## Layout

One Go binary (`cmd/edgefetch`) does everything outside Cloudflare. Depending on its mode it is a command-line tool, a
stdio MCP server, an HTTP server, a worker node, or a self-hosted hub. A hub accepts requests and hands them to nodes;
a node fetches pages and sends back results. Nodes connect out to the hub over a WebSocket, so they need no open port.

The second hub implementation is the Cloudflare Worker in `hub/`. It is TypeScript around a WebAssembly build of the
same Go packages (`cmd/edgefetch-wasm`).

- Parsing, sanitizing, classification and policy are written once, in Go. The Worker calls them through WASM. A
  TypeScript copy would drift, and for the sanitizer or the access policy, drift is a security bug.
- The Worker never reads a page. It checks who is asking and what they may do, then hands the request to a node, which
  answers with the Go hub it has inside (the relay in [PROTOCOL.md](PROTOCOL.md)). The Worker keeps what needs its storage
  or its secrets: pages, collections, crawls, keys and the language model. So it makes only keyed and control-plane calls:
  official APIs with a key, search providers, connected MCP servers, the language model, public MCP/OAuth metadata, daily
  EasyPrivacy refreshes (with R2), and optional /admin release checks.
- Without a node there is no fallback. A request that reads a page gets `503 no_agents`.
- On Cloudflare's free plan a request may use 10 ms of CPU time. Starting the WebAssembly build takes 30 to 50 ms, so the
  routes that only manage the hub must not call it. `hub/test/hub-policy-integration.test.ts` counts the calls.
- The only external Go module is `github.com/coder/websocket`, and cgo is off. That is what makes the static binaries
  and the WASM build possible.
- `internal/fallbackroots` embeds Mozilla's NSS TLS server-auth root bundle (honoring `CKA_NSS_SERVER_DISTRUST_AFTER`
  via `x509.CertPool.AddCertWithConstraint`) and registers it once at startup via `x509.SetFallbackRoots` so static
  Linux binaries work on minimal containers without `ca-certificates`, while still preferring host/enterprise roots
  when present. `cmd/edgefetch-wasm` must never import `internal/fallbackroots` or `crypto/x509`. Refresh with
  `node scripts/update-fallback-roots.mjs`.
- In stdio MCP mode, stdout carries JSON-RPC frames and nothing else. One stray log line breaks the client. Log to
  stderr. See `cmd/edgefetch/mcp_stdio.go`.

## Life of a request

`internal/crawl` runs a batch. It groups URLs by host, works through each host in order, and runs up to four hosts at
once. For each URL it checks the target policy, takes the host's lock, waits for its turn, checks `robots.txt`, sends
the request, classifies the answer, and extracts the content. When a site-specific HTML adapter claims the host and
matches the path (`extract.HasSiteHTMLAdapterRoute`, excluding generic `schema-*` extractors), EdgeFetch requests HTML
first and keeps the adapter's structured output; if the adapter returns nothing on `200 OK`, it falls back politely
(honoring the same host lock, pacing, `robots.txt`, and deadline) to companion or negotiated `text/markdown`, then to
generic HTML extraction. A blocked or non-OK first request stops immediately with no second request.

Redirects are followed by our code, not by `http.Client`. Each hop runs the whole sequence again: URL policy, host
lock, pacing and robots. If the standard client followed them, a public page could redirect into a private network or
to a path that `robots.txt` forbids. Two rules apply along the chain:

- Caller headers are dropped when the chain leaves the original origin, and they stay dropped if it comes back.
  Otherwise a redirect could collect an API key.
- A redirect from HTTPS to HTTP ends the fetch.

Results are written to a slice that is allocated before the host goroutines start. Each goroutine owns its own
indexes, so no lock is needed. Do not append to it.

Bodies are read through a limit of `MaxBytes + 1`. The extra byte distinguishes a body that is exactly at the limit
from one that was cut. Reading a normal body to EOF also lets `net/http` reuse the connection.

A panic in a parser is recovered per request, so one bad page does not take the node down. The host lock is released
on the same path (`holdingHost`). If you take a host lock somewhere new, go through that helper; a lock lost in a
panic blocks the host until the process restarts.

`Set-Cookie` is never returned to the caller, and other response headers come from an allowlist. Replies are stored
and shared, so a session cookie in one would leak to other readers.

## Pacing and host state

`internal/politeness` keeps one record per host: the lock, the next allowed time, the robots cache and a failure count.

- The host lock is a channel of capacity one, not a `sync.Mutex`, because waiting for it must stop when the request's
  context ends. The mutex in the same struct guards only the fields. Never hold it during I/O.
- There are two timers. `nextAllowed` includes our own pause between requests. `penaltyUntil` is only what the site
  asked for, through `Retry-After` or a 429. Small metadata probes such as `/llms.txt` wait for the second one only,
  unless the site sets a `Crawl-delay`.
- A 429 is not a failure for the circuit breaker. The site is up and asking us to slow down. Five consecutive
  real failures within a minute stop requests to that host for 30 seconds.
- `Retry-After` is clamped to five minutes before it is converted to a duration. Converting first overflows on large
  values and gives a negative wait.
- The table holds 512 hosts. A record whose lock is held is never evicted, because a second record for the same host
  would mean two locks.

A 429 is retried inside the request only when the wait is at most 30 seconds and fits the deadline. Otherwise the
caller gets the answer and the hub records a cooldown for that node and host.

## robots.txt

Matching uses longest-rule precedence and breaks ties in favor of `Allow`. Because EdgeFetch reads pages that a person
asked for, pre-header timeouts do not refuse the fetch. The result of fetching `/robots.txt` matters as much as its
content:

| Answer for `/robots.txt` | Effect |
|---|---|
| 2xx | parsed, up to 1 MiB, and cached for up to 24 hours |
| 4xx other than 429 | everything allowed (cached for up to 24 hours) |
| more than five redirects | everything allowed (cached for up to 24 hours) |
| timeout or network error before headers | everything allowed; the file is asked for again after 60 seconds |
| 429, 5xx, or mid-stream read error | everything disallowed for 60 seconds (partial reads discarded) |
| 5 s slow-body deadline | complete lines already received count for 60 seconds |

- The fetch does not inherit the caller's cancellation (`context.WithoutCancel`), but it has its own five-second
  budget. Without this, a caller with a short deadline could cache a missing file for everybody else.
- Both the path as written and its normalized form are checked, and either can block. Servers disagree about `//`,
  dot segments and `;params`, so checking one form leaves a way around the rule.
- A matching call has a scan budget of 4 MiB. When it runs out the answer is "disallowed". Patterns come from the site,
  and matching must stay linear.
- `Content-Signal: ai-input=no` disallows the whole host for the group it applies to.
- A caller cannot turn robots off alone. The host must also be on the operator's bypass list (`ROBOTS_BYPASS_HOSTS` or
  `/admin` Settings), which also overrides `strict_robots` adapter hosts when listed. The bypass appears in the trace.
  See `shouldCheckRobots` in `internal/crawl/crawl.go` and `internal/mcpfed/robots_bypass.go`.
- A bypass entry is a hostname, and it covers that host and every subdomain of it. `example.com` and `*.example.com`
  are the same entry. Because of that, an entry is refused when its subdomains belong to other people: a public suffix
  (`com`, `github.io`), a name under a shared-hosting suffix of the Public Suffix List, a domain that such a suffix
  lies under (`amazonaws.com`, `windows.net`), and a short list of multi-tenant platforms the Public Suffix List does
  not name (`wordpress.com`, `googleusercontent.com`; `tenantPlatformHosts`). An entry that was stored before it was
  refused stops matching. The platform list is a backstop, not a complete one: the operator still vouches for every
  entry. The Worker has no rules of its own here; it calls the Go code through the `robots_bypass_*` WASM operations.
- Browser renders and `interact` sessions check `robots.txt` before Chromium sends any Document request — covering entry
  URLs, initial-load script or meta-refresh redirects, click and script navigations, child iframes (including OOPIFs),
  and blocked popups (`target="_blank"` / `window.open`). Chromium is launched with `--user-agent` set to EdgeFetch,
  `--block-new-web-contents`, and `{"net":{"network_prediction_options":2}}` in `Default/Preferences` (disabling
  `<script type="speculationrules">` prefetch and prerender); operators can also disable `interact`'s
  `executeJavascript` action with `EDGEFETCH_DISABLE_INTERACT_JS=1`.
- The other requests of a page are checked too. Whenever robots checking is on, Chromium pauses every `http(s)`
  request (CDP `Fetch`) and the answer comes from `checkPausedSubresourceRequest`: scripts, styles, images, fonts,
  `fetch`, XHR, beacons, preloads and each redirect hop of them. This does not depend on tracker blocking or on caller
  headers. It covers the page, same-site and cross-site iframes, dedicated workers (Chromium pauses their requests on
  the frame that owns them), and service and shared workers. A page's own session does not see every worker, so the
  browser session also attaches to service and shared workers (`Target.setAutoAttach` with a type filter). Each frame
  and worker is held at its first statement until its requests are paused; one whose requests cannot be paused stays
  stopped. A request that robots.txt disallows fails in the page with `BlockedByClient`.
- The check for such a request reads the rules the crawler already holds and does not wait for the host's turn. Only
  a `robots.txt` that has yet to be fetched waits for it, like any request to the host.
- What the browser check does not cover: a WebSocket handshake (`ws:`, `wss:`). CDP cannot pause or refuse one, and
  RFC 9309 defines robots.txt for `http(s)` URLs only. The address check at dial time still applies to it. A Chromium
  that does not support the type filter of `Target.setAutoAttach` logs `browser_worker_guard_unavailable`; there, shared
  workers and service workers outside the page's scope are not checked. Requests that Chromium makes for itself
  (component updates, for example) are not a page's requests and are not checked.

## Keeping requests on the public internet

The caller chooses the URL and the site chooses the redirects, so every target is untrusted. There are two layers.

`crawl.PublicHTTPS` checks the URL: HTTPS on port 443, no credentials, no IP literals, no single-label names, no
known private suffixes. It gives early, clear errors. It is not the security boundary.

The boundary is `politeness.RejectNonPublicPeer`, a `net.Dialer.Control` hook. It sees the address the kernel is about
to connect to, after DNS. A lookup before the request is not a substitute: the name can resolve to something else a
moment later. Any new transport that fetches caller-supplied URLs needs this hook.

- IPv6 is an allowlist (`2000::/3`) with exceptions. IPv4-mapped addresses are unmapped first, and the transition
  ranges NAT64, 6to4 and Teredo are refused because they can carry a private IPv4 address. CGNAT is refused too, which
  covers Tailscale.
- Transports set `Proxy: nil`. With an ambient `HTTP_PROXY`, the hook would see only the proxy's address.
- A node refuses to fetch its own hub. Otherwise one request could loop through the fleet.
- `--allow-private` opens the local network, but the cloud metadata addresses and the hub stay blocked
  (`newAgentPrivateControl` in `cmd/edgefetch/main.go`). The Home Assistant add-on ignores the flag in hub mode.

With a SOCKS5 egress proxy, the peer is the proxy and the hook can no longer help. `internal/socks5` therefore checks
the target itself. With `socks5://` the name is resolved locally, checked, and sent as an IP address. With
`socks5h://` the proxy resolves the name, so we can only refuse IP literals and local names; the final address is the
proxy operator's responsibility. Proxy addresses and credentials must not appear in errors or logs, because those
errors reach callers.

## Challenges, payment walls and retries

EdgeFetch stops when a site asks for proof that the client is human. It does not solve, wait out or route around a
challenge. `internal/classify` decides what is one, and the rest of the code relies on these rules:

- A challenge is final. It is not retried on another node, a peer hub, a browser or an external rendering service.
  Trying a second address would be evasion, even when nobody intended it. See `internal/hub/challenge_final.go`.
- The browser refuses a challenge document at the response stage, before its script runs. Some challenges solve
  themselves in any real browser, so checking the finished page is too late
  (`internal/browser/challenge_guard.go`).
- Challenge markers also occur in ordinary pages: an article about Turnstile, a contact form with reCAPTCHA. The
  classifier has checks for real content that overrule a marker. A new marker needs a test with a page that merely
  mentions it.
- The markers for self-solving pages are listed once, in `internal/classify/browser_check.go`.
- A 402 response is reported with its payment terms. Nothing in the code pays.

`RetryOnAnotherExecutor` in `internal/classify/failover.go` is the single rule for trying another node. Network errors,
5xx, 408, 425 and 429 may move on. Other 4xx answers, robots refusals, missing DNS names and SSRF blocks may not,
because another node would get the same answer and the site would get another request.

## Rendering

`internal/browser` drives a headless Chromium over the DevTools protocol. A page's JavaScript can open connections of
its own, so the browser gets no direct network access.

Chromium's DNS is disabled and all traffic goes through a small CONNECT proxy on loopback (`internal/browser/proxy.go`).
The proxy applies the URL policy and the dial hook described above. The launch flags that disable QUIC, unproxied
WebRTC and the loopback proxy bypass belong to the same design: each closes a path around the proxy. Do not
remove one because a page works without it. `SetUpstreamDial` replaces the guarded dialer, so whatever is passed to it
must do its own address check.

- DevTools runs over inherited pipes. There is no debugging port that another local process could connect to.
- The OS sandbox is on by default. When Linux blocks it, rendering is unavailable unless the operator set
  `EDGEFETCH_ALLOW_NO_SANDBOX` or the add-on option. `EDGEFETCH_REQUIRE_BROWSER_SANDBOX` overrides both. The single
  relaunch after an early crash keeps the same sandbox mode.
- Chromium starts with an environment built from a short allowlist, so it does not inherit tokens.
- After navigation, the final URL goes through the URL policy and robots again. Client-side redirects do not pass
  through the crawler's redirect loop.
- A browser that has handled custom request headers is restarted once idle, because service workers and caches
  could carry them into another request.
- `Fetch.enable` replaces the previous patterns. Every call must list all the patterns that are needed, or
  interception for the missing ones stops without an error.
- The DOM is capped at 16 MiB, below the 24 MiB message limit. An oversized message closes the DevTools connection, and
  every tab shares that connection.
- A node keeps at most 8 browser sessions open, and 4 per user, counted over all of that user's keys and grants
  (`makeRoomLocked` in `internal/browser/session_lifecycle.go`). A user at a limit loses their own oldest idle session.
  Only a user with no session at all may take the place of the pool's oldest idle one. A session in use is never
  closed, so nobody can push others out by keeping sessions busy.
- `interact` can address elements by the number `observe` gave them. If the page has changed, the action fails with
  `ErrStaleRef`. It never falls back to a similar element, because the wrong element could be a "buy" button.

## Extraction and adapters

`internal/extract` turns HTML, JSON, feeds and PDFs into Markdown. Everything it reads is hostile by assumption, and its
output ends up in a language model's context or in somebody's Markdown renderer.

- Work must be linear in the size of the input. No nested scans, no "find the closing tag" loop that restarts from
  each opening tag. Fuzz tests have found quadratic cases in code that looked harmless.
- The Markdown sanitizer runs on whole documents and again on page slices. A slice can begin inside a code fence,
  where text that was inert becomes live HTML. Read slices through `SanitizeMarkdownPageSlice`; do not cut the string
  yourself. In Markdown format, raw `<` is escaped as `&lt;` outside fenced code blocks. Inside an inline code span it
  stays raw only where every Markdown renderer finds the same span: each line, and each table cell of a line, of the
  paragraph pairs all of its own backtick runs, no backslash stands before a run of two or more, and no backtick can
  belong to a link destination, title, label or definition; a span that ends inside `[...]` counts as part of a label.
  Otherwise every `<` in the paragraph is escaped, as it is in a paragraph that a page slice cuts. The first line of a
  code fence keeps no `|`, because a renderer that looks for tables first would read the code as Markdown. Renderers
  are the judge of these rules, not the sanitizer's own model: the hub test `sanitized-markdown-rendering` renders the
  output with three of them. Callers needing unescaped text can read artifacts with `format: "raw"`.

Adapters are YAML files that say how to read one site, usually by mapping a page URL to the site's public JSON. They
live in `internal/extract/adapters/`, one directory each.

- Adapters are data. They get a URL and the fetched text, and never a secret, a storage handle or a network client.
  The YAML parser rejects anchors, aliases, merge keys and tags.
- An adapter's fetch is an ordinary fetch. Robots, pacing and the address checks still apply.
- A spec is kept as raw JSON and decoded on first use, with at most 64 decoded at a time
  (`internal/extract/dsl/lazy.go`). Decoding them all raised the Worker's memory use above its budget. As a result,
  decoding errors appear late, so code that loads an untrusted manifest must call `MaterializeDSLV2Specs` at once.
- Adapters that match on page content and not on a host are tried against many pages. A marker that is too broad
  claims articles that only mention the product, and each such adapter takes space in that 64-entry cache. Test with
  a neutral article.
- Compiled manifests, the schema and adapter READMEs are generated. Pull requests should not contain
  them; CI regenerates them. `bash scripts/generate.sh --list` prints the paths.

If the output of a scrape changes for the same input, raise `SCRAPE_PIPELINE_VERSION` in `hub/src/storage.ts` and
`scrapePipelineVersion` in `internal/hub/scrape_envelope.go` together. The number is part of cache and derived-object
keys. Without the bump, users keep getting the old result and the fix looks broken.

## The WASM boundary

The Worker loads one Go module, built as a WASI reactor and reused for the life of the isolate. The bridge is
`hub/src/wasm-bridge.ts`, and the Go side is `cmd/edgefetch-wasm/reactor.go`. An isolate has 128 MiB in total, and WASM
memory grows but never shrinks. Most rules here follow from that.

- Packages reachable from `cmd/edgefetch-wasm` must not import `crypto/*`, `net/http` or other networking packages.
  Go's FIPS random generator alone reserves 32 MiB of static memory. The build script fails on a `crypto` import. Where
  a package needs both, the crypto half has a `!wasip1` build tag, as in `internal/mcpfed/vault_crypto.go`. The Worker
  then does the encryption with WebCrypto, using inputs prepared by Go.
- Do not compile regular expressions in package variables in these packages. Use the lazy helpers; each compiled
  expression costs memory at startup.
- One call takes at most 4 MiB of input, and calls run one after the other. The instance is replaced when its memory
  passes 64 MiB or a reply passes 8 MiB. State kept in Go globals can therefore disappear between calls.
- CI enforces budgets for startup memory, memory after the first adapter lookup, and upload size
  (`hub/scripts/check-*.mjs`). Cloudflare refuses an upload above 10 MiB compressed, and we fail at 9.9.
- Text offsets are bytes in the Go hub and UTF-16 code units in the Worker. Code shared by both must be told
  which one it is using, as `internal/artifactsearch` is.

## Hub and nodes

A hub sends a job to a node with an ID and a random nonce. The node uploads large bodies as artifacts, then posts one
reply. Both hubs treat nodes as only partly trusted: a node can lie about what a page said, but it must not be able to
affect another node's job.

- An upload or reply must match the job ID, the nonce and the site ID of the node that received the job. The
  reply's URLs and request IDs are taken from the hub's own record of the job, not from the reply.
- A reply can reference only artifacts that were uploaded during the same job. The hub hashes the uploaded bytes
  itself.
- The shared `AGENT_TOKEN` cannot claim a site ID that has its own token. Otherwise its holder could impersonate that
  node.
- Tokens need at least 24 characters, and an unset token lets nobody in. Compare secrets with the constant-time
  helpers.
- A node refuses a hub URL without TLS, except on loopback (and Docker's bridge names) when explicitly enabled. The
  HTTP client for replies does not follow redirects. Both protect the bearer token.

On the node, jobs are queued away from the socket's read loop. If a job blocked that loop, keepalive replies would not
be read and the hub would drop a healthy node. A node runs one to four jobs. It never runs two for the same site, because
a render gives up the host lock before the page loads. When it has more than one slot, it keeps one free of renders.
`CanJoin` in `internal/agent/slots.go` defines this; `canJoinNode` in `hub/src/job-queue.ts` mirrors it.

In the Durable Object, a request that touches several hosts takes their locks in sorted order. Any other order can
deadlock two overlapping batches. A host keeps going to the same node for 30 minutes, so a site does not see its
visitor jump between addresses.

When a self-hosted hub forwards a job to a peer hub it adds a header, and a job that already has the header is not
forwarded again. Two hubs configured as each other's peer would otherwise loop.

The node's WebSocket dialer pins ALPN to HTTP/1.1, because the upgrade does not work over HTTP/2. It also pins the
classic key-exchange curves: a post-quantum ClientHello does not fit one packet, and some home routers and tunnels
lose the second one. See `internal/ws/client.go`.

Origin page-fetch transports (`newCrawlTransport`, `newAgentPrivateTransportWithPool`, and `cmd/adapterrecord`) also pin
`http.Transport` and TLS ALPN to HTTP/1.1 by default, because some storefronts and CDNs answer automated Go HTTP/2
clients with HTTP 429 while serving HTTP/1.1 requests with the same User-Agent normally. Node-to-hub HTTP traffic
(`newHubTransport`) stays on HTTP/2. Setting `EDGEFETCH_ORIGIN_HTTP2=1` re-enables HTTP/2 on origin fetches without a
rebuild.

## Storage

Fetched bodies and derived Markdown are stored by content hash: in R2 with D1 tables on Cloudflare, on disk in
`internal/hub/hubstore` for the Go hub.

- Public and private content live under different keys. A request with caller headers, cookies, API keys, a connected
  MCP server or a non-owner user is always private, even if it asks to be public (`IsPrivate` in
  `internal/callerinput`). Add new per-user inputs to that function, or one user's page can be served to another
  from the cache.
- Reading another user's private artifact gives the same 404 as a missing one. Paging and searching use the same
  lookup in the Go hub, so that they cannot differ.
- An artifact's claimed content hash comes from a node. The Worker does not index content or reuse it for extraction
  until it has decompressed and hashed it (`verified_at` in D1).
- A wrong claim about a blob that is already verified is rejected, and the blob stays. Deleting it would let any node
  remove another caller's content.
- Files over the single-artifact limit are stored as a set of blocks plus an index. The hub accepts an index only if the
  same job uploaded every block it lists. Go hubs keep sets only when they have a data directory.
- Search terms never go into an FTS5 `MATCH` expression as typed. They are reduced to quoted words first, because
  `MATCH` has its own query language.
- Replacing a page in the search index is one D1 batch. Triggers update the FTS table, so a delete and insert in
  separate batches can leave old hits behind.
- A member's search quota (`MaxMemberSearchChunks`, `MaxMemberSearchBytes`) is one for all the member's collections,
  and it holds where a page is written: `ReplacePageChunks` in the Go hub, `replace` in `hub/src/search-index.ts`. A
  check in one route, or a count per collection, lets a new collection name or another route start from zero.
- The URL query is removed before a URL is written to the activity log or fetch history. Queries contain tokens.

## Users, keys and OAuth

Callers authenticate with a static token, a named key, or OAuth 2.1 with PKCE. The Go hub's version is in
`internal/hub/hubauth`, the Worker's is in `hub/src/oauth.ts` and `hub/src/caller-keys.ts`.

- Only hashes of named keys and refresh tokens are stored. A named key used outside its scopes gets 403. It never
  falls back to owner access.
- Refresh tokens rotate. Use of an old one revokes the whole grant, since two parties now hold it. The client ID is
  checked first, so a request with the wrong client ID cannot revoke somebody's grant.
- Changes made from the admin page need a CSRF token and a same-origin request.
- The login limit is per client address. `X-Forwarded-For` counts only when the operator enabled proxy trust, and then
  the last entry is used, because the client can write the others.
- A server on a non-loopback address refuses to start without a token unless told otherwise. A hub without a token on
  loopback still checks `Host`, `Origin` and `Sec-Fetch-Site`, because any web page can send requests to
  `localhost`.

Access policy (`internal/mcpfed/access_policy.go`) decides which tools, routes and shared MCP servers a user may use. A
rule for one user beats a rule for everyone, then the more specific resource wins, then deny beats allow. Tools and
routes are allowed by default, shared servers denied. The owner skips tool and route rules, so a bad rule cannot lock
them out, but does not get access to other users' servers.

## Connected MCP servers and language models

Users can connect remote MCP servers, with credentials kept in an encrypted vault. Agent runs can use a
language model supplied by the operator or the caller. In both cases a secret travels near text that an attacker can
write.

- Vault entries are encrypted with associated data that includes the user, the row and the origin. Moving a ciphertext
  to another row makes decryption fail. Old envelope formats are still read, with checks against downgrades. Keep those
  checks when you touch `internal/mcpfed/vault_envelope.go`.
- Secrets overridden in the admin page are bound to their name in the same way. Authentication tokens and
  `VAULT_MASTER_KEY` cannot be overridden there, since that key encrypts the overrides.
- The operator's model API key is sent only to the provider's official URL or to the base URL the operator configured,
  compared by origin and path prefix. A caller who changes `baseUrl` has to bring a key (`resolveIsolatedAPIKey` in
  `internal/agentloop/llm_config.go`).
- Tool schemas and results from remote servers are rebuilt from allowlists, cleaned, and marked as untrusted before
  a model sees them. Do not pass a remote string through because it looks like a label.
- `mcpServers` selects by exact ID or slug. Prefix matching would let someone register a similar name and receive
  calls.
- Once an agent run holds private data, what it may still send out is fixed (`planWithMode` in
  `internal/agentloop/research_tools.go`). After a collection or a stored artifact was read: no web search, no connected
  server, and only the pages the run knew before. After a connected server answered: the same, except that this server
  stays callable. Another server is refused, even one the request enabled, because text from the first could tell the
  model to pass its data on. Servers asked in the same round, before any of them answered, all stay callable. In a
  browser session the run may open a page it knew before and read it, and nothing else: a page can observe every pointer
  move, scroll and pause.
- The record of a run says what private data its findings hold (`privateRead`, `privateMcpServers`), and a follow-up
  run on the thread starts with those limits. A private record that does not say is treated as holding a collection.
- Tool results are cut to fit the model's context. `search_artifact` is given a smaller limit than the general cap. If
  it were not, the cut could remove matches that the next-page cursor already counts as delivered.

## Processes and secrets

On Linux the binary may start as root, because Home Assistant mounts its options file readable by root only. The order is
fixed: read the configuration, lock the secret files, drop to UID 65532, then check that the files can no longer be read.
A hub also binds its port before the drop. Inside `internal/priv` the order matters as well. `no_new_privs` and the
group changes come before `setuid`, and the process is marked non-dumpable last because changing credentials
resets that flag.

The all-in-one container runs the hub and the node under different UIDs and starts the node with `env -i`
(`scripts/all-in-one-entrypoint.sh`). The node runs Chromium, so it must not be able to read the hub's environment or
data. A new setting for the bundled node has to be added to the list in that script.

Release archives are verified against an Ed25519 public key before they are installed. The key is pinned in
more places than `keys/`: `internal/release/release.go`, `hub/keys/release-signing-pub.pem` and
`.github/workflows/upstream-sync.yml`.
Replace it in all of them at once.

- The outbound node WebSocket (`internal/ws/client.go`) enforces `MinVersion: tls.VersionTLS12` and pins classic ECDHE
  curves (`X25519`, `P-256`, `P-384`) so post-quantum hybrid `ClientHello` shares do not exceed PPPoE, WireGuard, or VM
  NAT bridge MTU limits.

## Limits worth knowing

Most constants are easy to find. These depend on each other:

| Limit | Value | Where | Constraint |
|---|---|---|---|
| Body, default and maximum | 8 and 16 MiB | `internal/crawl/crawl.go` | the batch total must fit the reply |
| Batch total, maximum | 18 MiB | `internal/crawl/crawl.go` | below the reply limit |
| Decoded reply | 20 MiB | `hub/src/agent-hub.ts` | a larger reply is refused and the work is lost |
| PDF streamed to disk | 64 MiB | `internal/crawl/crawl.go` | never held in memory, so not tied to the above |
| WebSocket frame | 1 MiB | `internal/ws/client.go`, `hub/src/fetch-dispatch.ts` | bodies travel over HTTP instead |
| Jobs per node | 4 | `internal/agent/slots.go`, `hub/src/job-queue.ts` | equal on both sides |
| Queue per host | 16 | `hub/src/job-queue.ts` | above it, callers get 503 |
| Go heap per job | 128 MiB | `internal/agent/slots.go` | decides the default number of jobs |

## The browser extension

The extension in `extensions/browser-clipper` is a user-initiated Tab Clipper only. When you click **Clip Active Tab**, it
reads the current tab DOM via `activeTab` + `scripting` and POSTs it to `/v1/ingest-tab` on a configured HTTPS hub (or
loopback `http://127.0.0.1`, `http://localhost`, or `http://[::1]`). Remote browser-node WebSocket mode is not included.
