<p align="center">
  <img src="docs/assets/edgefetch-raven-mark.png" alt="EdgeFetch logo" width="88">
</p>

<h1 align="center">EdgeFetch</h1>

<p align="center">
  <strong>Turn any public URL into clean Markdown or JSON for AI agents.</strong><br>
  Single static Go binary · 1 external Go dependency · 361/442 site adapters verified keyless (2026-12-30 live sweep; 65 keyed, 16 WAF-challenged, 0 robots, 0 broken) · Local CLI &amp; stdio MCP (MIT).
</p>

<p align="center">
  <a href="https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml"><img src="https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/bartrumb/edgefetch/releases/latest"><img src="https://img.shields.io/github/v/release/bartrumb/edgefetch" alt="Release"></a>
  <a href="https://edgefetch.dev"><img src="https://img.shields.io/badge/docs-edgefetch.dev-0ea5e9" alt="Docs"></a>
  <a href="https://pkg.go.dev/github.com/bartrumb/edgefetch/v2"><img src="https://pkg.go.dev/badge/github.com/bartrumb/edgefetch/v2.svg" alt="Go Reference"></a>
  <a href="https://registry.modelcontextprotocol.io/v0.1/servers/io.github.bartrumb%2Fedgefetch/versions/latest"><img src="https://img.shields.io/badge/MCP_Registry-io.github.bartrumb%2Fedgefetch-10b981" alt="Official MCP Registry"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT License"></a>
  <a href="https://github.com/bartrumb/edgefetch/stargazers"><img src="https://img.shields.io/github/stars/bartrumb/edgefetch?style=flat" alt="GitHub Stars"></a>
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#why-edgefetch">Why EdgeFetch</a> ·
  <a href="#connect-an-mcp-client">MCP</a> ·
  <a href="#optional-scale-to-multiple-machines">Scale It</a> ·
  <a href="https://edgefetch.dev/adapters/playground/">Adapter Playground</a> ·
  <a href="bench/REAL-PAGES.md">Benchmarks</a> ·
  <a href="https://edgefetch.dev">Docs</a>
</p>

```bash
brew install bartrumb/tap/edgefetch                                  # macOS & Linux
go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest     # any platform (Go 1.26+)
edgefetch scrape https://crates.io/crates/serde                      # clean Markdown via crates.io API
```

<p align="center">
  <img src="docs/assets/demo.svg" alt="edgefetch turning a crates.io page into Markdown through the crates.io API" width="800">
</p>

---

## Install

```bash
brew install bartrumb/tap/edgefetch                                  # macOS & Linux
go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest     # Go 1.26+
```

Signed binaries for Linux, macOS, Windows, and FreeBSD (amd64, arm64, armv7, mipsle) are on [GitHub Releases](https://github.com/bartrumb/edgefetch/releases/latest) with Ed25519 checksum signatures and [SLSA build attestations](https://github.com/bartrumb/edgefetch/attestations).

```bash
edgefetch scrape https://go.dev/doc/effective_go               # Clean Markdown
edgefetch scrape --json --query="channels" <url>               # JSON with relevant passages
edgefetch doctor                                               # Check Chrome, adapters & environment
```

---

## Why EdgeFetch

EdgeFetch is a single static Go binary (`edgefetch scrape` and local `edgefetch mcp`) that checks official site APIs first via declarative YAML adapters, falls back to polite HTTP/1.1 extraction or local Chrome when needed, and enforces `robots.txt` plus post-DNS IP checks on every hop.

**1. API-first with live-verified adapters.** In the 2026-12-30 live sweep ([`docs/adapters/live-status.json`](docs/adapters/live-status.json)), **361 of 442** declarative YAML adapters fired directly keyless out of the box (`extractorId` matching `adapter.id` or a declared route ID, HTTP 2xx, non-error output; **65** required a user-supplied API key or opt-in page-key setting and are fixture-tested only; **16** returned upstream anti-bot/WAF challenges or rate limits; **0** robots-disallowed; **0** broken). Across weekly live monitor runs (which probe the primary `exampleUrl`, plus the first HTML `exampleUrl` for the adapters whose `exampleUrls[0]` is a raw API or feed endpoint), the `2026-12-28` run recorded **352 of 442** working keyless (**~350–365** typical across runs, while **~15–20** Cloudflare/WAF-fronted sites intermittently return anti-bot challenges or rate limits — tracked openly in [Issue #761](https://github.com/bartrumb/edgefetch/issues/761) and the [rolling `adapter-health` issue](https://github.com/bartrumb/edgefetch/issues?q=label%3Aadapter-health)). Previously removed `robots.txt`-disallowed, anti-bot-blocked, and broken adapters are tracked in [`docs/adapters/removed-adapters.json`](docs/adapters/removed-adapters.json) so they are not re-added. A weekly automated workflow ([`.github/workflows/adapter-rot-monitor.yml`](.github/workflows/adapter-rot-monitor.yml)) re-probes every adapter and updates the rolling health issue when upstream sites change. Adapters are data manifests (no user-supplied scripts; a few built-in Go parsers handle complex binary/feed formats). Try them live in the [browser WASM playground](https://edgefetch.dev/adapters/playground/).

| You ask for | EdgeFetch reads |
|---|---|
| `github.com/<owner>/<repo>` | GitHub REST API README (`api.github.com/repos/.../readme`) |
| `stackoverflow.com/questions/<id>/...` | Stack Exchange API |
| `crates.io/crates/<name>` | `crates.io/api/v1/crates/<name>` |
| `npmjs.com/package/<name>` | npm registry |
| `news.ycombinator.com/item?id=<id>` | Hacker News Algolia API |
| `boards.greenhouse.io/<org>/...` | Greenhouse public job-board API |

When no adapter matches, EdgeFetch fetches over HTTP/1.1 by default (opt in to HTTP/2 with `EDGEFETCH_ORIGIN_HTTP2=1`), strips boilerplate into clean Markdown, and invokes your local Chrome/Chromium only when a thin JS shell needs rendering.

**2. Polite by default.** Every request and redirect checks `robots.txt` and `Content-Signal`, honors `Crawl-delay` and `Retry-After`, tries site-specific adapters first then `llms.txt` / companion or negotiated Markdown when offered, and stops cleanly at logins, CAPTCHAs, or WAF challenges instead of rotating IPs or solving challenges. Callers cannot turn off `robots.txt`; operators running a hub or node can exempt specific external domains via `ROBOTS_BYPASS_HOSTS` / `EDGEFETCH_ROBOTS_BYPASS_HOSTS` (an entry such as `example.com` also covers every subdomain of it), and every bypass is logged per request. In a browser render the check covers the page's documents and the `http(s)` requests its frames and workers make; WebSocket connections are not checked.

**3. Treats URLs and page bodies as hostile.** Destinations are checked after DNS resolution at `connect()` time (blocking loopback, RFC 1918, CGNAT/Tailscale, and cloud metadata IPs across redirects and Chromium sub-requests; when using an operator-configured `socks5h://` proxy, DNS resolves on the proxy, so the proxy must enforce its own egress rules). Hidden text, zero-width characters, and unsafe link schemes are stripped before Markdown reaches your model, and suspected prompt injections are flagged.

**4. Zero telemetry by default, minimal dependencies.** The CLI and local MCP server send no telemetry and make no update checks unless you opt in (`EDGEFETCH_DEV_TELEMETRY=1`, `EDGEFETCH_CHECK_UPDATES=1`; `DO_NOT_TRACK=1` disables both). The Go engine depends on one external Go module (`github.com/coder/websocket`) and shares its code with the optional WASI WebAssembly build used by the Cloudflare hub.

### How this compares (and when to use something else)

| Tool | Best fit | Trade-off vs. EdgeFetch |
|---|---|---|
| **`curl` + Readability / Trafilatura** | You already have HTML or want a library inside your app | No `robots.txt` pacing, post-DNS IP guard, site API adapters, PDF text, or browser fallback |
| **Jina Reader** | You want a hosted URL-to-Markdown API with zero local install | Sends URLs through a third-party service; free tier is rate-limited, paid usage bills per token |
| **Crawl4AI** | You write Python and want to script complex browser crawls | Python + Playwright footprint; browser-first rather than API-first |
| **Playwright** | You need full scripted browser testing or interactive web apps | Heavy runtime to maintain yourself; no built-in site API adapters or Markdown sanitizer |
| **Firecrawl** | You want a managed SaaS scraper/crawler with anti-bot handling | Hosted service or multi-container stack; EdgeFetch stops at bot walls instead of bypassing them |

---

## Connect an MCP Client

EdgeFetch exposes two MCP surfaces — choose the one that fits your setup:

- **Local stdio (`edgefetch mcp` — 8 tools, zero config):** `scrape`, `extract`, `fetch_url`, `fetch_batch`, `map`, `read_artifact`, `search_artifact`, `doctor` (bounded 16 MiB in-memory artifact store). Register automatically with:

  ```bash
  edgefetch init --dry-run    # Preview config changes
  edgefetch init              # Register `edgefetch mcp` in Claude Code, Cursor, Codex, etc.
  ```

- **Optional Hub (`/mcp` — 20 tools, OAuth 2.1 + PKCE):** Adds multi-machine dispatch, remote web clients (Claude, ChatGPT, Gemini, Grok), search providers, background crawls, interactive browser sessions, and domain tools:

  | Category | Tools |
  |---|---|
  | **Read & Extract** | `scrape`, `extract`, `fetch_url`, `fetch_batch` |
  | **Discover & Search** | `map`, `crawl`, `search`, `search_collection` |
  | **Browser & Agent** | `interact` (click/type/observe refs), `agent` (multi-step research + JSON Schema) |
  | **Structured Domains** | `company`, `jobs`, `salaries`, `catalog` |
  | **Large Artifacts** | `read_artifact`, `search_artifact` (40 KB inline cap with offset paging) |
  | **Fleet & Federation** | `find_extractors`, `list_agents`, `discover_mcps`, `query_mcp` |

---

## Optional: Scale to multiple machines

You do not need a hub, Docker, or Cloudflare to use EdgeFetch locally. If you want shared search, persistent artifacts, OAuth 2.1 remote MCP, or running worker nodes on your own machines with **zero open inbound ports** (no third-party proxy pools or IP rotation), run a hub and connect outbound worker nodes:

<p align="center">
  <img src="docs/assets/architecture.svg" alt="EdgeFetch architecture diagram showing AI MCP clients, optional hub, outbound-only worker nodes, and API adapters plus sandboxed Chromium fallback" width="880">
</p>

- **Self-hosted Go Hub (`edgefetch --mode=hub`)** — single-binary HTTP API, OAuth 2.1 `/mcp`, `/admin` console, BM25 collections, and multi-node fleet over outbound WebSockets.
- **Cloudflare Worker Hub (`hub/`)** — runs the same Go engine compiled to WASI WebAssembly on Cloudflare Workers + D1/R2/Durable Objects, dispatching fetches out to your nodes.

Start the local Docker stack (Go Hub + 2 confined worker nodes, bound strictly to `127.0.0.1:8787`; see `SECURITY.md` for OS user-namespace sandbox vs runtime-measured host confinement + loopback CONNECT proxy on Ubuntu 24.04+):

```bash
git clone https://github.com/bartrumb/edgefetch.git && cd edgefetch
export CALLER_TOKEN="$(openssl rand -hex 24)" AGENT_TOKEN="$(openssl rand -hex 24)" VAULT_MASTER_KEY="$(openssl rand -hex 32)"
docker compose up --build -d

curl -s -H "Authorization: Bearer $CALLER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com"}' http://127.0.0.1:8787/v1/scrape
```

Open `http://127.0.0.1:8787/admin` and sign in with `$CALLER_TOKEN`.

| Deployment option | Command / Guide |
|---|---|
| **Single binary (no Docker)** | `edgefetch --mode=hub` ([docs/USAGE.md](docs/USAGE.md)) |
| **Add a remote worker node** | `docker compose -f deploy/docker/compose.agent.yaml up -d` or `ghcr.io/bartrumb/edgefetch-agent:latest` (`:lite` omits Chromium) |
| **Cloudflare Workers** | [Deploy button](https://deploy.workers.cloudflare.com/?url=https://github.com/bartrumb/edgefetch/tree/main/hub) or [CLI deploy without GitHub](docs/USAGE.md#cloudflare-without-connecting-github) — requires Workers Paid ($5/mo; free plan 10 ms CPU limit is too low for WASM) |
| **Home Assistant OS** | [Add-on and integration guide](https://edgefetch.dev/guides/home-assistant/) |

<p align="center">
  <img src="docs/assets/admin-console.png" alt="EdgeFetch Hub /admin console showing connected worker nodes, fleet health, and recent activity" width="880">
</p>

For code-level SVG architecture diagrams and the package-by-package map of `cmd/`, `internal/`, and `hub/src/`, see [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

---

## Repository Layout

```text
cmd/
  edgefetch/          Single binary CLI, stdio MCP server, Go Hub, and worker node
  edgefetch-wasm/     WASI WebAssembly build of the Go engine used by hub/
internal/
  extract/            442 YAML adapters, DSL v2 engine, HTML-to-Markdown, sanitizer
  crawl/              HTTP/1.1 origin crawler, robots.txt, llms.txt, post-DNS SSRF dialer
  browser/            Headless Chrome/Chromium renderer, seccomp & loopback proxy
  hub/                Self-hosted pure-Go Hub (/mcp, /v1/*, /admin, OAuth 2.1, BM25)
  classify/           WAF, CAPTCHA, login-wall, and content-state detection
  jobs/               ATS job-board discovery, salary aggregation & normalization
hub/                  Cloudflare Workers TypeScript glue + D1/R2/Durable Object bindings
addon/                Home Assistant OS add-on (standard + browser-enabled)
sdk/                  Zero-dependency TypeScript and Python client SDKs
deploy/               Dockerfiles, compose.agent.yaml, and Chromium seccomp profile
bench/                22-page live benchmark harness and real-page results
docs/                 Architecture, protocol, adapter DSL, security log, and OpenAPI
```

### Related repositories

| Repository | What it is |
|---|---|
| [edgefetch-homeassistant](https://github.com/bartrumb/edgefetch-homeassistant) | Home Assistant integration, installed through HACS |
| [homebrew-tap](https://github.com/bartrumb/homebrew-tap) | Homebrew formula for `brew install bartrumb/tap/edgefetch` |
| [edgefetch-site](https://github.com/bartrumb/edgefetch-site) | Source of [edgefetch.dev](https://edgefetch.dev) |

---

## Limits

- Pages behind a login, CAPTCHA, or bot challenge return `blocked` (with an API suggestion when one exists).
- `search` requires a configured search provider (Serper, Brave, Tavily, self-hosted SearXNG, etc.); without one, only single-site search, Wikipedia, and your saved collections work.
- Sites with long `Crawl-delay` values are intentionally slow to crawl because EdgeFetch honors them.
- Scanned image-only PDFs have no embedded text; EdgeFetch has no built-in OCR, though you can point `PDF_OCR_URL` at an OCR service you run.

---

## How it was built

EdgeFetch was written with AI coding agents and is maintained by one person. Automated review rounds also tested it for vulnerabilities; each confirmed bug and fix is documented in [docs/SECURITY-LOG.md](docs/SECURITY-LOG.md). There has been **no independent third-party security audit** yet.

Because GitHub does not let a solo maintainer self-approve pull requests, branch protection relies on automated checks in [`.github/workflows/ci.yml`](.github/workflows/ci.yml) rather than mandatory human review, and the maintainer can bypass rules. Releases are signed in CI with a key restricted to version tags, and published version tags cannot be moved or deleted.

Bug reports, broken-page reports, adapter requests, and private security reports are welcome; see [CONTRIBUTING.md](.github/CONTRIBUTING.md) and [SECURITY.md](SECURITY.md).

---

## Documentation

- [Documentation site](https://edgefetch.dev) — guides, MCP setup, and interactive adapter playground
- [Usage and settings](docs/USAGE.md)
- [FAQ](docs/FAQ.md) — including when to use something else
- [Writing a site adapter](docs/ADAPTERS.md) & [DSL v2 reference](docs/adapters/DSL.md)
- [Code architecture & diagrams](docs/ARCHITECTURE.md) — SVG system diagrams and package map (`cmd/`, `internal/`, `hub/src/`)
- [Internals](docs/INTERNALS.md) & [hub/node protocol](docs/PROTOCOL.md)
- [Security policy](SECURITY.md) & [security log](docs/SECURITY-LOG.md)
- [Benchmarks](bench/README.md) & [22-page live results](bench/REAL-PAGES.md)

## License & Trademarks

The entire repository — CLI, worker nodes, Go hub, Cloudflare hub (`hub/`), SDKs, and site adapters — is open source under the [MIT License](LICENSE).

EdgeFetch and its raven logo are trademarks of Brett Bartrum. The license does not cover the name or the logo.
