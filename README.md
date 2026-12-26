<p align="center">
  <img src="docs/assets/edgefetch-raven-mark.png" alt="EdgeFetch logo" width="88">
</p>

<h1 align="center">EdgeFetch</h1>

<p align="center">
  <strong>Polite web extraction, search, and remote MCP hub for AI agents.</strong><br>
  Single Go binary · 1 external Go dependency · 491 declarative API adapters · Zero open inbound ports on worker nodes.
</p>

<p align="center">
  <a href="https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml"><img src="https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/bartrumb/edgefetch/releases/latest"><img src="https://img.shields.io/github/v/release/bartrumb/edgefetch" alt="Release"></a>
  <a href="https://edgefetch.dev"><img src="https://img.shields.io/badge/docs-edgefetch.dev-0ea5e9" alt="Docs"></a>
  <a href="https://pkg.go.dev/github.com/bartrumb/edgefetch/v2"><img src="https://pkg.go.dev/badge/github.com/bartrumb/edgefetch/v2.svg" alt="Go Reference"></a>
  <a href="https://registry.modelcontextprotocol.io"><img src="https://img.shields.io/badge/MCP_Registry-io.github.bartrumb%2Fedgefetch-10b981" alt="Official MCP Registry"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/engine-MIT-blue" alt="MIT License"></a>
  <a href="hub/LICENSE"><img src="https://img.shields.io/badge/hub-FSL--1.1--MIT-indigo" alt="FSL-1.1-MIT License"></a>
  <a href="https://github.com/bartrumb/edgefetch/stargazers"><img src="https://img.shields.io/github/stars/bartrumb/edgefetch?style=flat" alt="GitHub Stars"></a>
</p>

<p align="center">
  <a href="#why-edgefetch">Why EdgeFetch</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#install">Install &amp; MCP</a> ·
  <a href="#run-a-hub">Self-Hosted Hub</a> ·
  <a href="https://edgefetch.dev/adapters/playground/">Adapter Playground</a> ·
  <a href="bench/REAL-PAGES.md">Benchmarks</a> ·
  <a href="https://edgefetch.dev">Docs</a>
</p>

```bash
brew install bartrumb/tap/edgefetch
edgefetch scrape https://crates.io/crates/serde
```

<p align="center">
  <img src="docs/assets/demo.svg" alt="edgefetch turning a crates.io page into Markdown through the crates.io API" width="800">
</p>

---

## Why EdgeFetch

Most web-scraping tools jump straight to headless Chromium, burn tokens on HTML boilerplate, or require opening ports on your network. EdgeFetch takes a different approach:

**1. API-first via 491 pure-data YAML adapters.** Many sites that block generic HTML scrapers publish the same data through official JSON, XML, RSS, or CSV endpoints. EdgeFetch ships [491 declarative adapters](internal/extract/adapters) (zero executable code — try them live in the [browser WASM playground](https://edgefetch.dev/adapters/playground/)) that resolve a page URL straight to the site's official API:

| You ask for | EdgeFetch reads |
|---|---|
| `stackoverflow.com/questions/<id>/...` | Stack Exchange API |
| `crates.io/crates/<name>` | `crates.io/api/v1/crates/<name>` |
| `npmjs.com/package/<name>` | npm registry |
| `news.ycombinator.com/item?id=<id>` | Hacker News Algolia API |
| `boards.greenhouse.io/<org>/...` | Greenhouse public job-board API |

Pages without a matching adapter are fetched over HTTP/2, stripped of navigation/chrome, and converted to clean Markdown — falling back to your local Chrome/Chromium only when a thin JS shell needs rendering.

In the 2026-12-25 live sweep ([`docs/adapters/live-status.json`](docs/adapters/live-status.json)), **398 of 492** adapters worked out of the box, **46** required a user-supplied API key, **25** were refused by site anti-bot checks, **11** were disallowed by `robots.txt` (including Reddit, Trustpilot, and Lobsters, which are not bypassed), and **12** had no public demo output or awaited route updates.

**2. Polite by default.** Every request and redirect checks `robots.txt` and `Content-Signal`, honors `Crawl-delay` and `Retry-After`, uses a site-specific adapter first when one matches and falls back to `llms.txt` / companion or negotiated Markdown when offered, and stops cleanly at a login wall, CAPTCHA, or WAF challenge instead of rotating identities or solving challenges. Callers cannot turn off `robots.txt`; hub and node operators can exempt specific domains (or `*` for all external public domains, including adapters marked `strict_robots`) via `ROBOTS_BYPASS_HOSTS` / `EDGEFETCH_ROBOTS_BYPASS_HOSTS`, and every bypass is logged per request.

**3. Treats both URLs and page bodies as hostile.** Destinations are validated after DNS resolution at `connect()` time (blocking loopback, RFC 1918, CGNAT/Tailscale, and cloud metadata IPs across redirects and Chromium sub-requests; when using an operator-configured `socks5h://` proxy, DNS resolution happens on the proxy and the proxy must enforce its own egress rules). Hidden text, zero-width smuggling characters, and unsafe link schemes are sanitized before Markdown reaches your model, and suspected prompt injections are flagged.

**4. Zero telemetry, minimal dependencies.** The CLI and MCP server do not phone home or check for updates unless you opt in (`DO_NOT_TRACK=1` disables both). The Go engine depends on a single external module (`github.com/coder/websocket`) and compiles to one static binary — plus a WASI WebAssembly module shared verbatim by the optional Cloudflare Worker hub.

---

## Architecture

<p align="center">
  <img src="docs/assets/architecture.svg" alt="EdgeFetch architecture diagram showing AI MCP clients, optional hub, outbound-only worker nodes, and 491 API adapters plus sandboxed Chromium fallback" width="880">
</p>

Run EdgeFetch at whichever scale fits:
- **Local CLI / stdio MCP (`edgefetch scrape`, `edgefetch mcp`)** — zero servers, zero open ports.
- **Self-hosted Go Hub (`edgefetch --mode=hub`)** — full HTTP API, remote OAuth 2.1 MCP server, `/admin` dashboard, BM25 collections, and multi-node fleet over outbound WebSockets.
- **Cloudflare Worker Hub (`hub/`)** — runs the exact same Go engine compiled to WASI WebAssembly on Cloudflare Workers + D1/R2/Durable Objects, dispatching fetches out to your home, office, or Home Assistant worker nodes with **zero inbound ports**.

For code-level SVG architecture diagrams and a complete package-by-package map of `cmd/`, `internal/`, and `hub/src/`, see [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

---

## Install

```bash
brew install bartrumb/tap/edgefetch                                  # macOS & Linux
go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest     # any platform (Go 1.26+)
```

Signed binaries for Linux, macOS, Windows, and FreeBSD (amd64, arm64, armv7, mipsle) are published on [GitHub Releases](https://github.com/bartrumb/edgefetch/releases/latest) with Ed25519 checksum signatures and SLSA build attestations.

```bash
edgefetch scrape https://go.dev/doc/effective_go               # Clean Markdown
edgefetch scrape --json --query="channels" <url>               # JSON with relevant passages
edgefetch doctor                                               # Check Chrome, adapters & environment
```

### Connect to Claude Code, Cursor, Codex, ChatGPT, Gemini & Grok

For local stdio MCP clients (Claude Code, Cursor, Codex, Windsurf, VS Code):

```bash
edgefetch init --dry-run    # Preview config changes
edgefetch init              # Register `edgefetch mcp` automatically
```

For remote web clients (Claude, ChatGPT, Gemini, Grok), point them at your Hub's `/mcp` endpoint (OAuth 2.1 + PKCE dynamic client registration built in). The Hub exposes **20 canonical MCP tools**:

| Category | Tools |
|---|---|
| **Read & Extract** | `scrape`, `extract`, `fetch_url`, `fetch_batch` |
| **Discover & Search** | `map`, `crawl`, `search`, `search_collection` |
| **Browser & Agent** | `interact` (click/type/observe refs), `agent` (multi-step research + JSON Schema) |
| **Structured Domains** | `company`, `jobs`, `salaries`, `catalog` |
| **Large Artifacts** | `read_artifact`, `search_artifact` (40 KB inline cap with offset paging) |
| **Fleet & Federation** | `find_extractors`, `list_agents`, `discover_mcps`, `query_mcp` |

---

## Run a Hub

Launch the zero-cloud local stack (Go Hub + 2 sandboxed worker nodes, bound strictly to `127.0.0.1:8787`):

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

---

## Repository Layout

```text
cmd/
  edgefetch/          Single binary CLI, stdio MCP server, Go Hub, and worker node
  edgefetch-wasm/     WASI WebAssembly build of the Go engine used by hub/
internal/
  extract/            491 YAML adapters, DSL v2 engine, HTML-to-Markdown, sanitizer
  crawl/              HTTP/2 crawler, robots.txt, llms.txt, post-DNS SSRF dialer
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

EdgeFetch was written with AI coding agents and is maintained by one person. Agents also attacked it: several review rounds looked for exploits, and each bug they proved is described in the [security log](docs/SECURITY-LOG.md), with its fix. Adapters are data and cannot run code. Most changes were written and merged by agents. Pull requests to main must pass nine automated checks, but no human review is required, and the maintainer can bypass the rules. Releases are signed in CI with a key that only jobs running from a version tag can use, and published version tags cannot be moved or deleted.

Bug reports and adapter requests are welcome. Code contributions are by invitation; [CONTRIBUTING.md](.github/CONTRIBUTING.md) explains why.

---

## Documentation

- [Documentation site](https://edgefetch.dev) — guides, MCP setup, and interactive adapter playground
- [Usage and settings](docs/USAGE.md)
- [FAQ](docs/FAQ.md) — including when to use something else
- [Writing a site adapter](docs/ADAPTERS.md) & [DSL v2 reference](docs/adapters/DSL.md)
- [Code architecture & diagrams](docs/ARCHITECTURE.md) — SVG system diagrams and package map (`cmd/`, `internal/`, `hub/src/`)
- [Internals](docs/INTERNALS.md) & [hub/node protocol](docs/PROTOCOL.md)
- [Security policy](SECURITY.md) & [security audit log](docs/SECURITY-LOG.md)
- [Benchmarks](bench/README.md) & [22-page live results](bench/REAL-PAGES.md)

## License & Trademarks

The command line, worker nodes, SDKs, and adapters are [MIT](LICENSE). The Cloudflare hub (`hub/`) is [FSL-1.1-MIT](hub/LICENSE): you can read, modify, and run it yourself or inside your organization, but not offer it as a competing commercial service. Each release converts to MIT two years after publication.

EdgeFetch and its raven logo are trademarks of Brett Bartrum. The licenses do not cover the name or the logo.

## Star History

<a href="https://www.star-history.com/#bartrumb/edgefetch&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=bartrumb/edgefetch&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=bartrumb/edgefetch&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=bartrumb/edgefetch&type=Date" width="760" />
 </picture>
</a>
