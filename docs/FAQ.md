# FAQ

## When should I use something else?

- **You need to get past bot checks, CAPTCHAs or logins.** EdgeFetch stops at them by design. Commercial scraping services
  handle that work and the legal questions that come with it.
- **You already have the HTML.** [Defuddle](https://github.com/kepano/defuddle) and
  [Trafilatura](https://github.com/adbar/trafilatura) are good libraries for turning it into text inside your own program.
- **You want somebody else to run it.** There is no hosted EdgeFetch. Firecrawl, Tavily and Jina Reader are services with
  an API key.
- **You write Python and want to script the crawl.** [Crawl4AI](https://github.com/unclecode/crawl4ai) is a Python library
  built around a browser.
- **You need data that is only sold**, such as company contacts or funding databases. Ask the vendor's API.

EdgeFetch fits when you want a tool on your own machine, with few parts, that an agent can use without supervision.

## Is it fair to the sites it reads?

EdgeFetch fetches a page because a person or their agent asked for it. It does not gather training data.

- `robots.txt` and `Content-Signal` are checked for the first URL, each redirect, each API address that an adapter uses, and
  every document navigation a browser makes (entry URL, redirects, click/script navigations, child iframes, and blocked popups), and the other `http(s)` requests of a rendered page, its frames and its workers (WebSocket connections are not checked). A caller cannot turn this off. The person who runs the hub or node can exempt external hosts
  via `ROBOTS_BYPASS_HOSTS` / `EDGEFETCH_ROBOTS_BYPASS_HOSTS` (an entry such as `example.com` also covers its subdomains), which is logged per request.
- Requests to one host are made one at a time on each node, and `Crawl-delay` and `Retry-After` are respected.
- A bot challenge ends the attempt. The result says so, and names an official API when the site has one.
- Requests can be [signed](https://datatracker.ietf.org/doc/draft-meunier-web-bot-auth-architecture/), so that a site can
  recognize an operator, and allow or block them.

## Whose IP address does it use?

Yours. Nodes connect only to your own hub. There is no shared proxy network, and nobody else's traffic passes through your
connection.

## Does it send anything home?

The command line and the MCP server make no calls except the ones you ask for, plus `robots.txt` (and, on `scrape`, same-origin `/llms.txt` and companion `.md` checks unless disabled with `discoverLlmsTxt: false` and `preferOriginMarkdown: false`). Error telemetry
(`EDGEFETCH_DEV_TELEMETRY`) and update checks (`EDGEFETCH_CHECK_UPDATES`) are off until you turn them on, and
`DO_NOT_TRACK=1` overrides those as well as the `/admin` release check. A running hub downloads a public
tracker blocklist once a day, which nodes use in the pages a browser opens; `EDGEFETCH_TRACKER_LIST=off` stops it.

## Do 442 adapters not break all the time?

Some do. An adapter that finds nothing it recognizes returns nothing, and the page goes through the general converter
instead. Nearly every adapter has a recorded response and a recorded result that the tests compare, which catches changes in our
code. A weekly automated GitHub Actions sweep (`.github/workflows/adapter-rot-monitor.yml`) also probes every adapter against
live sites and updates a rolling health issue in the repository when an upstream change breaks a route. Adapters are YAML and
cannot run code.

## What protects an agent from a malicious page?

EdgeFetch removes scripts, comments, hidden elements and invisible characters, and escapes raw HTML that would otherwise
survive into the Markdown. `/v1/scrape` runs passive prompt-injection scanning by default (`promptInjectionSuspected: true`
when text looks like instructions to a model), and passing `checkPromptInjection: true` blocks the response with HTTP 403.

This lowers the risk. It does not remove it: visible text can still try to mislead a model. Keep a person in the loop for
anything an agent does that cannot be undone.

## Does it use my browser profile?

No. When a page needs JavaScript, EdgeFetch starts Chrome, Edge or Chromium with a temporary profile, without your cookies,
logins or extensions, and deletes the profile afterwards. On Linux it does not start a browser whose sandbox is missing,
unless you set the option that allows it.

## Why are there two hubs?

The Go hub runs anywhere: it is the same binary. The Cloudflare hub came first. It sleeps when nobody uses it, so it costs
little, and it keeps node connections open at the edge. Parsing and conversion are written once in Go; the Cloudflare hub
runs that code as WebAssembly. [Internals](INTERNALS.md) has the details.

## Was it written by AI?

Mostly, under the direction of one maintainer. [How it was built](../README.md#how-it-was-built) says what we do about that,
and the [security log](SECURITY-LOG.md) lists the bugs we found.

## What license is EdgeFetch under?

The entire repository — CLI, worker nodes, Go hub, Cloudflare hub (`hub/`), SDKs, and site adapters — is open source under
the [MIT License](../LICENSE). The EdgeFetch name and raven logo are trademarks and are not covered by the license.
