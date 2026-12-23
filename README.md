# EdgeFetch

[![CI](https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml/badge.svg)](https://github.com/bartrumb/edgefetch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/bartrumb/edgefetch)](https://github.com/bartrumb/edgefetch/releases/latest)

EdgeFetch reads web pages for AI agents. Give it a URL and it returns clean Markdown or JSON. It runs on your own machine
as a command-line tool or a local MCP server, and it is one Go binary with one dependency.

```bash
brew install bartrumb/tap/edgefetch
edgefetch scrape https://go.dev/doc/effective_go
```

<p align="center">
  <img src="docs/assets/demo.svg" alt="edgefetch turning a crates.io page into Markdown through the crates.io API" width="760">
</p>

## What it does differently

**It uses a site's API when there is one.** Many sites that block scrapers publish the same data through an official API
or feed. EdgeFetch has nearly 500 adapters, written as [YAML files](internal/extract/adapters), that turn a page URL into
that request:

| You ask for | EdgeFetch reads |
|---|---|
| `stackoverflow.com/questions/<id>/...` | the Stack Exchange API |
| `crates.io/crates/<name>` | `crates.io/api/v1/crates/<name>` |
| `npmjs.com/package/<name>` | the npm registry |
| `news.ycombinator.com/item?id=<id>` | the Hacker News API |

Other pages are fetched as HTML, stripped of menus and scripts, and converted.

**It follows the site's rules.** The crawler checks `robots.txt` and `Content-Signal` for every page and every redirect,
waits between requests, and stops at a CAPTCHA or bot challenge. It does not try to get past one, and it will not retry
from another address. You can exempt sites you own. (The optional [browser extension](extensions/browser-clipper) node is
the exception: it does not read `robots.txt`.)

**It treats both the URL and the page as hostile.** The address is checked after DNS, at the moment of connecting, so a
page cannot redirect an agent into your network. Chromium's own traffic goes through the same check. Hidden text,
scripts and invisible characters are removed before the Markdown reaches a model.

**It does not phone home.** The command line and the MCP server send no telemetry and do not check for updates unless you
turn that on.

## Install

```bash
brew install bartrumb/tap/edgefetch                                  # macOS, Linux
go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest     # any platform, Go 1.26 or later
```

Windows, macOS, Linux and FreeBSD archives are on the [releases page](https://github.com/bartrumb/edgefetch/releases/latest),
with signed checksums.

```bash
edgefetch scrape https://example.com                  # Markdown
edgefetch scrape --json --query="channels" <url>      # JSON, with the passages that match
edgefetch doctor                                      # what works on this machine
```

### With Claude Code, Cursor, Codex and other MCP clients

```bash
edgefetch init --dry-run    # shows the config files it would change
edgefetch init
```

The client then starts `edgefetch mcp` itself. Nothing listens on a port.

Pages that need JavaScript are rendered with the Chrome, Edge or Chromium you already have, in a temporary profile.

## Run a server

A hub adds an HTTP API, a remote MCP endpoint, users, search collections and an admin page. It hands the fetching to nodes,
which connect outward, so a node at home needs no open port.

```bash
git clone https://github.com/bartrumb/edgefetch.git && cd edgefetch
export CALLER_TOKEN="$(openssl rand -hex 24)" AGENT_TOKEN="$(openssl rand -hex 24)" VAULT_MASTER_KEY="$(openssl rand -hex 24)"
docker compose up --build -d

curl -s -H "Authorization: Bearer $CALLER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com"}' http://127.0.0.1:8787/v1/scrape
```

The admin page is at `http://127.0.0.1:8787/admin`; sign in with `$CALLER_TOKEN`.

| Other ways to run it | |
|---|---|
| Without Docker | `edgefetch --mode=hub` ([settings](docs/USAGE.md)) |
| Another node | `docker run ghcr.io/bartrumb/edgefetch-agent` with `EDGEFETCH_HUB_URL`, `EDGEFETCH_AGENT_TOKEN` and `EDGEFETCH_SITE_ID`; the `lite` tag has no browser ([details](docs/USAGE.md)) |
| Cloudflare Workers | [Deploy button](https://deploy.workers.cloudflare.com/?url=https://github.com/bartrumb/edgefetch/tree/main/hub), or [without connecting GitHub](docs/USAGE.md#cloudflare-without-connecting-github). Needs the paid Workers plan ($5 a month): the free plan's CPU limit is too low. |
| Home Assistant | [Add-on and integration guide](https://edgefetch.dev/guides/home-assistant/) |

<p align="center">
  <img src="docs/assets/admin-console.jpg" alt="The EdgeFetch admin page" width="880">
</p>

## Limits

- Pages behind a login, a CAPTCHA or a bot challenge come back as `blocked`, with a suggestion when the site has an API.
- `search` needs a search engine you choose: Serper, Brave, Tavily, your own SearXNG and others. Without one, only
  searches within one site, Wikipedia and your saved collections work.
- A site with a long `Crawl-delay` is slow to read, because the delay is respected.
- Scanned PDFs have no text to read. There is no built-in OCR, but EdgeFetch can use an OCR service you run
  (`PDF_OCR_URL`).

## How it was built

EdgeFetch was written with AI coding agents and is maintained by one person. Agents also attacked it: several
review rounds looked for exploits, and each bug they proved is described in the [security log](docs/SECURITY-LOG.md),
with its fix. Adapters are data and cannot run code. Most changes were written and merged by agents under the maintainer's
CI gates; main now requires maintainer review of pull requests from an unprivileged agent account, and releases require
human approval before they are signed.

Bug reports and adapter requests are welcome. Code contributions are by invitation; [CONTRIBUTING.md](CONTRIBUTING.md)
explains why.

## Documentation

- [Usage and settings](docs/USAGE.md)
- [FAQ](docs/FAQ.md), including when to use something else
- [Writing a site adapter](docs/ADAPTERS.md)
- [Internals](docs/INTERNALS.md) and the [hub and node protocol](docs/PROTOCOL.md)
- [Security policy](SECURITY.md)
- [Benchmarks](bench/README.md), with the pages it got wrong

## License & Trademarks

The command line, nodes, SDKs and adapters are [MIT](LICENSE). The hub (`hub/`) is
[FSL-1.1-MIT](hub/LICENSE): you can read, change and run it yourself or inside your organization, but not sell it as a
competing service. Each release becomes MIT two years after it ships.

EdgeFetch and its raven logo are trademarks of Brett Bartrum. The licenses do not cover the name or the logo.
