# Using EdgeFetch

How to run EdgeFetch from the command line, connect it to an MCP client, and run your own hub and nodes. All settings
are in the [tables at the end](#settings).

EdgeFetch is one program with several roles:

- On its own, it is a command-line tool and a local MCP server. It needs no account, hub or configuration.
- A **node** fetches pages. It connects out to a hub, so it needs no open port.
- A **hub** takes requests over HTTP and MCP and hands them to nodes. There is a hub in the Go binary and one that runs
  on Cloudflare Workers.

| | Self-hosted hub (Go) | Cloudflare hub (Worker) |
|---|---|---|
| Fetches pages itself | Yes, when no node is available. Can be turned off. | No. Without a node, requests return `503`. |
| Storage | A data directory | Durable Object; R2 and D1 are optional |
| MCP tools | 20 | 20 |
| Named per-caller keys (`ef_`), dashboard node tokens (`efn_`), `/admin` provider-secret overrides, and MCP connector sharing UI | No (uses `CALLER_TOKEN`/`MCP_TOKEN`, `AGENT_TOKEN`/`AGENT_TOKENS`, and environment variables) | Yes |

## Command line

Install with `brew install bartrumb/tap/edgefetch`, with
`go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest`, or download a binary for Linux, macOS, Windows or
FreeBSD from the [latest release](https://github.com/bartrumb/edgefetch/releases/latest).

### Release retention

Every release published from launch onward, plus the latest patch of each minor version, is kept permanently on GitHub Releases and GHCR so pinned installs and container tags stay reproducible. Older pre-launch patch tags remain in git history even if their draft or intermediate release artifacts were pruned.

```bash
edgefetch example.com                               # the page as Markdown on stdout
edgefetch scrape --json --query="rate limits" https://example.com/docs
edgefetch map --search=pricing https://example.com
edgefetch crawl --limit=50 --out=./site https://example.com
```

| Command | What it does |
|---|---|
| `scrape <url>` | Reads one page as Markdown. A bare URL does the same. `http://` becomes `https://`. |
| `map <url>` | Lists a site's URLs from `/llms.txt`, `/sitemap.xml` and the links on the page. |
| `crawl <url>` | Reads pages of one host, following links. With `--out=<dir>` it writes one Markdown file per page. |
| `init` | Adds EdgeFetch to your MCP clients. `install-mcp` is the same command. |
| `mcp` | Runs the MCP server on stdin and stdout. MCP clients start this themselves. |
| `serve` | Runs the hub's HTTP API and MCP on `127.0.0.1:3002` without a token, for local development. |
| `desktop` | The same API on `127.0.0.1:8787`, with a setup page in the browser. |
| `install-service` | Starts `desktop --no-open` when you log in. `--dry-run` shows the file it would write. |
| `doctor` | Checks the private-address filter, Chromium, `pdftotext` and the hub settings. |
| `update` | Installs the latest release after checking its signature. `--check` only reports. |
| `adapter-where <url>` | Shows which site adapter handles a URL, and why. |
| `bug-report [<url>]` | Prints diagnostics to paste into an issue. Read them before you post. |
| `keygen-bot-auth` | Creates a key for [signed requests](#signed-requests). |
| `version` | Prints the version and what this build can do. |

`edgefetch help` lists every flag. `scrape`, `map` and `crawl` flags accept `--name=value` or `--name value`; `--browser=<name>`, `--proxy=<url>`, `--addr=<addr>` and `--max-jobs=<n>` require `=`. The common ones:

| Flag | Commands | Meaning |
|---|---|---|
| `--json` | most | JSON instead of text. |
| `--render` | `scrape`, `crawl` | Load pages in Chromium. Needs Chrome, Edge or another Chromium browser. |
| `--query=<text>` | `scrape` | Return only the passages that match best. |
| `--max-chars=<n>` | `scrape` | Cut the output at this many characters. |
| `--max-pages=<n>` | `scrape` | Read up to this many pages of a PDF. Default 60, at most 500. |
| `--timeout-ms=<n>` | `scrape` | Time limit for the page. Default 30000. |
| `--limit=<n>` | `map`, `crawl` | Number of URLs (default 100, at most 1000) or pages (default 20, at most 100). |
| `--max-depth=<n>` | `crawl` | Link depth. Default 2, at most 5. |
| `--proxy=<url>` | all that fetch | Send site traffic through a [SOCKS5 proxy](#nodes). |
| `--browser=<name>` | all that fetch | `auto`, `chrome`, `chromium`, `edge`, `brave`, `opera` or `vivaldi`. |

Exit codes:

| Code | Meaning |
|---|---|
| 0 | The command worked. |
| 1 | The work failed: the page could not be read, a `doctor` check failed, or a server could not start. |
| 2 | Wrong arguments or settings. |

`map` and `crawl` exit with 1 when they could read nothing.

When a page cannot be read, `scrape` prints the reason on stderr. EdgeFetch respects `robots.txt` and stops at bot
challenges and payment walls; no flag changes that.

## MCP clients

```bash
edgefetch init --dry-run       # show the entry that would be added
edgefetch init                 # make them
edgefetch init --agent=codex   # one client only
```

The names for `--agent` are `claude-desktop`, `cursor`, `claude-code`, `windsurf`, `gemini`, `codex` and `all`. Without
the flag, `init` changes the clients it finds, and always Claude Desktop and Cursor. It keeps a `.bak` copy of each file
and leaves your other servers alone. `--config=<file>` names another file. Restart the client afterwards.

For a client that `init` does not know, add this to its MCP configuration:

```json
{ "mcpServers": { "edgefetch": { "command": "edgefetch", "args": ["mcp"] } } }
```

This local server has eight tools: `scrape`, `extract`, `fetch_url`, `fetch_batch`, `map`, `read_artifact`, `search_artifact` and `doctor`. The other tools, such as
search, jobs and browser interaction, are served by a hub at `/mcp`:

```bash
claude mcp add --transport http edgefetch https://<your-hub>/mcp
```

The client opens your browser, where you sign in with the caller token and approve access. Clients that cannot do OAuth
can send `Authorization: Bearer <token>` with the caller token or `MCP_TOKEN`.

By default, OAuth clients may only return to a `localhost` address. For a client hosted elsewhere, list its host in
`OAUTH_REDIRECT_ALLOWLIST`.

## Running a hub

Two secrets matter. Both need at least 24 characters; `openssl rand -hex 24` makes a good one.

- The **caller token** (`CALLER_TOKEN`) lets apps use the API and lets you sign in at `/admin`.
- The **agent token** (`AGENT_TOKEN`, or `AGENT_TOKENS` with one per node) lets nodes connect.

Call any hub like this:

```bash
curl -s https://<your-hub>/v1/scrape \
  -H "Authorization: Bearer $CALLER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com"}'
```

### Docker

The all-in-one image runs a hub and one node with Chromium. The seccomp profile lets Chromium use its sandbox; without
it, the node runs but does not render pages.

```bash
curl -O https://raw.githubusercontent.com/bartrumb/edgefetch/main/deploy/seccomp/chromium-sandbox.json
docker run -d --name edgefetch -p 127.0.0.1:8787:8787 -v edgefetch-data:/data \
  --security-opt seccomp=./chromium-sandbox.json \
  -e CALLER_TOKEN="$CALLER_TOKEN" -e AGENT_TOKEN="$AGENT_TOKEN" \
  ghcr.io/bartrumb/edgefetch:latest
```

To build from source with a hub and two nodes, use the compose file in the repository:

```bash
export CALLER_TOKEN="$(openssl rand -hex 24)" AGENT_TOKEN="$(openssl rand -hex 24)"
docker compose up --build -d
```

Both listen on `127.0.0.1:8787` only. To reach the hub from elsewhere, put a reverse proxy with HTTPS in front of it, and
set `EDGEFETCH_PUBLIC_ORIGIN` to the public address and `EDGEFETCH_TRUST_PROXY=1`.

### The binary

```bash
CALLER_TOKEN=... AGENT_TOKEN=... EDGEFETCH_DATA_DIR=./data edgefetch --mode=hub --addr=127.0.0.1:8787
```

`--mode=hub,agent` also connects the same process to another hub as a node. Without `EDGEFETCH_DATA_DIR`, nothing
survives a restart. A server that has no token refuses to listen on anything but loopback.

### Cloudflare

The **Deploy to Cloudflare** button in the README copies the project into a GitHub repository of yours and deploys it
from there. The next section does it from your own machine. In both cases, use the Workers Paid plan: the free plan
allows 10 ms of CPU time per request, which is too little for many pages.

## Cloudflare without connecting GitHub

You need a Cloudflare account and a current Node.js version.

```bash
curl -LO https://github.com/bartrumb/edgefetch/releases/latest/download/edgefetch-hub.tar.gz
tar -xzf edgefetch-hub.tar.gz
cd hub
npm ci
npx wrangler login
npm run deploy
npx wrangler secret put CALLER_TOKEN
```

`npm run deploy` first downloads the matching WebAssembly engine from the release and checks its signature. Wrangler
then prints the address of the Worker. The last command asks for the token; until you set it, the hub refuses requests.

Open `https://<your-hub>/admin`, sign in with the caller token, and create a token for your first node under
**Fleet > Node Tokens**. Then [start a node](#running-nodes). The hub does not fetch pages without one.

To update, download the new archive and deploy again. Carry over your changes to `wrangler.toml`. Secrets stay. Releases older than `v2.9.14` were retired from GitHub Releases, so an older hub checkout cannot download its matching WebAssembly engine during `npm run deploy` — download the latest `edgefetch-hub.tar.gz` first.

The basic deployment stores its state in a Durable Object. Comments in
[`hub/wrangler.toml`](../hub/wrangler.toml) show how to add these:

| Binding | Type | What it adds |
|---|---|---|
| `ARTIFACTS` | R2 | Stored pages and large downloads, and the tracker list. Set lifecycle rules: `tmp/` 1 day, `raw/` 30 days. |
| `META` | D1 | Crawl and fetch records. Apply `migrations/meta`. |
| `SEARCH` | D1 | Full-text search of crawled pages. Apply `migrations/search`. |

## Running nodes

A node needs three settings: the hub's address, a token, and a site ID, which is a name of your choice for this node
(lowercase letters, digits, `-` and `_`, at most 32 characters). Every node needs its own site ID.

### Docker

```bash
curl -O https://raw.githubusercontent.com/bartrumb/edgefetch/main/deploy/seccomp/chromium-sandbox.json
docker run -d --name edgefetch-agent --restart unless-stopped \
  --security-opt seccomp=./chromium-sandbox.json --security-opt no-new-privileges:true \
  -e EDGEFETCH_HUB_URL=https://<your-hub> \
  -e EDGEFETCH_AGENT_TOKEN=<node token> \
  -e EDGEFETCH_SITE_ID=home-1 \
  ghcr.io/bartrumb/edgefetch-agent:latest
```

The repository's `deploy/docker/compose.agent.yaml` does the same. The `lite` tag is a much smaller image without Chromium. It starts
in another mode by default, so name the mode:

```bash
docker run -d --restart unless-stopped -e EDGEFETCH_HUB_URL=https://<your-hub> \
  -e EDGEFETCH_AGENT_TOKEN=<node token> -e EDGEFETCH_SITE_ID=lite-1 \
  ghcr.io/bartrumb/edgefetch-agent:lite --mode=agent
```

### The binary

```bash
EDGEFETCH_HUB_URL=https://<your-hub> EDGEFETCH_AGENT_TOKEN=... EDGEFETCH_SITE_ID=desk-1 edgefetch --mode=agent
```

It uses the Chromium browser it finds on the machine. Without one, it fetches pages but does not render them.

### Home Assistant

Add `https://github.com/bartrumb/edgefetch` as an add-on repository, install EdgeFetch, and fill in `hub_url`,
`agent_token` and `site_id`. The add-on can also be the hub: set `mode` to `hub` and choose a `caller_key`. That hub
listens only on Home Assistant's internal network. Rendering is off, because Home Assistant OS does not let Chromium use
its sandbox. `allow_no_sandbox_browser` turns it on without the sandbox.

### Kubernetes

[`deploy/k8s/agent-deployment.yaml`](../deploy/k8s/agent-deployment.yaml) runs two nodes and a network policy that
blocks private addresses. Create the secret `edgefetch-agent-secret` with the keys `hub-url` and `agent-token`, and check
the image tag before you apply it. Each pod uses its name as site ID, so it needs a shared `AGENT_TOKEN`; a token for one
site does not work here.

### Several nodes and hubs

A hub sends requests for one host to the same node for 30 minutes, and moves to another node when that host answers the
first one with `429`. Nodes keep one host's requests apart by at least a second.

`EDGEFETCH_HUB_URLS` connects a node to several hubs, separated by commas. They share the node's per-host delays.

A node has up to four job slots (`EDGEFETCH_MAX_JOBS`). It never runs two jobs for one site at the same time, and it
keeps one slot free of rendering. It opens at most two browser tabs.

## HTTP API and MCP tools

[`openapi.json`](openapi.json) describes every route and field, and each hub serves it at `/openapi.json`. Send the
caller token as `Authorization: Bearer` or `x-api-key`.

| Route | MCP tool | What it does |
|---|---|---|
| `POST /v1/scrape` | `scrape` | One page as Markdown, or as JSON for a schema. |
| `POST /v1/extract` | `extract` | The passages that match a query, from up to 20 URLs. |
| `POST /v1/search` | `search` | Web search, and search in your collections. |
| `POST /v1/map` | `map` | The URLs of a site. |
| `POST /v1/crawl`, `GET` and `DELETE /v1/crawl/{id}` | `crawl` | Crawls a site in the background. |
| `POST /v1/collections/{id}/search` | `search_collection` | Searches crawled pages. |
| `POST /v1/interact` | `interact` | Clicks, types, scrolls and takes screenshots in a browser. |
| `POST /v1/agent` | `agent` | Research in several steps with a language model, or a question about one artifact. |
| `GET /v1/artifacts/{id}` | `read_artifact` | Reads a stored page or file in parts. |
| `GET /v1/artifacts/{id}/search` | `search_artifact` | Finds text, a pattern or JSON records in a stored file. |
| `POST /v1/jobs` | `jobs` | Job postings. See [below](#jobs). |
| `POST /v1/catalog` | `catalog` | Product catalogs of Shopify and WooCommerce stores. |
| `POST /v1/company`, `POST /v1/salaries` | `company`, `salaries` | Company profiles and pay data. |
| `POST /fetch` | `fetch_url`, `fetch_batch` | The raw response with headers and timing. |
| `GET /agents` | `list_agents` | Connected nodes. |
| `GET /v1/mcp/registry`, `POST /v1/mcp/query` | `discover_mcps`, `query_mcp` | Finds and calls other MCP servers. |
| `GET /v1/extractors` | `find_extractors` | Searches the built-in site adapters. |

`/compat/firecrawl/v2/*` and `/compat/tavily/*` accept requests from existing Firecrawl and Tavily clients. `/health`
answers without a token. `/readyz` returns `503` on a self-hosted hub that has neither a node nor its own fetcher.

**Large results.** A result that is too long for one response is stored, and the response contains an `artifactId`. A
self-hosted hub keeps large downloads for 24 hours, up to 4 GiB in total.

**Questions about a file.** Send `artifactId` and a `prompt` to `/v1/agent`. The model sees only that file, and the hub
checks each quote in the answer against it. This needs a [language model](#search-and-language-models).

**Private data in a research run.** After a run has read one of your collections or stored files, it can no longer
search the web, call a connected MCP server, or open a page it had not seen before. After a connected MCP server has
answered, the run can still call that server, but no other one. A follow-up run on the same `threadId` keeps these
limits. To combine the data of two servers, use one run for each.

**Your own sites.** `respectRobots: false` is accepted only for hosts listed in `ROBOTS_BYPASS_HOSTS` on the hub or
under **Settings** in `/admin`; others get `400 robots_required`. `example.com` and `*.example.com` both cover the site
and all its subdomains (including adapters marked `strict_robots`; IP addresses and internal/LAN hosts remain blocked).
List only sites you own or have permission to crawl. EdgeFetch does not check this. The hub forwards authorized bypass
entries to connected worker nodes per job; standalone nodes can also set `EDGEFETCH_ROBOTS_BYPASS_HOSTS`.

**Keys per caller.** On the Cloudflare hub, create them in `/admin` under **Access**. Each key has scopes (`fetch`,
`mcp`, `admin-read`), shows when it was last used, and can be revoked without changing the others.

### Jobs

`jobs` reads public job boards such as Greenhouse, Ashby, Lever, Workday and SmartRecruiters.

```bash
curl -s https://<your-hub>/v1/jobs \
  -H "Authorization: Bearer $CALLER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"query":"solutions architect","company":"cloudflare","remote":true,"minBase":150000,"postedWithinDays":14}'
```

- `pay` contains `min`, `max`, `currency`, `period` and `basis`, which is `base`, `ote` or `total`.
- Postings that do not state pay stay in the results when `minBase` is set. `strictPay: true` removes them.
- `mode: "verify"` with a list of `urls` checks whether saved postings are still open.
- `blocked` names sites that could not be read, and why.

## Signed requests

Request signing is a hub-only feature. Create a key with `edgefetch keygen-bot-auth` and set `BOT_SIGNING_PRIVATE_KEY`
on the hub. Connected nodes receive it in memory over `/agent/ws` and sign outbound requests automatically. Local
standalone CLI and stdio MCP runs do not sign requests. [SIGNED-REQUESTS.md](SIGNED-REQUESTS.md) covers key generation,
`/bot` documentation, Cloudflare BotBase registration, and release checks.

## Troubleshooting

**A page comes back empty or incomplete.** Try `--render` or `renderMode: "always"`. If that works, the page builds its
content with JavaScript. `edgefetch doctor` shows whether a browser was found.

**Rendering does not work in Docker.** The container probably runs without the seccomp profile shown above. On Ubuntu
24.04+, `kernel.apparmor_restrict_unprivileged_userns=1` can also block Chromium's inner user-namespace sandbox inside
Docker even with `deploy/seccomp/chromium-sandbox.json` attached. If you control the host, allow unprivileged user
namespaces for that container via an AppArmor profile (or set `sysctl kernel.apparmor_restrict_unprivileged_userns=0` on
dedicated hosts). Only use `EDGEFETCH_ALLOW_NO_SANDBOX=1` when you accept shared-UID container confinement (Chromium
shares UID `65532` with the Go worker; see [SECURITY.md](../SECURITY.md)).

**`robots` or `challenge`.** The site does not want automated access to that page, and EdgeFetch stops there. Look for an
API, a feed, or permission from the site.

**`503 no_agents`, or no node connects.** The Cloudflare hub gives pages only to nodes on version 2.9.4 or later, and
pages that need a browser only to nodes that have one. If no node connects at all, look at `agent_startup` in the node's log. The address must use `https://` or
`wss://`. A node on a Docker network or on the same machine needs one of the settings for unencrypted hubs
[below](#nodes).

**The node gets `401`.** The token is wrong or belongs to another site ID. On the Cloudflare hub, set
`EDGEFETCH_AGENT_AUTH_LOG=1`; the Worker then logs the reason:

| Reason | Meaning |
|---|---|
| `unknown_token` | No token in `AGENT_TOKENS` or the dashboard matches. |
| `site_mismatch` | The token belongs to another site ID. |
| `shared_token_site_reserved` | The node sent the shared `AGENT_TOKEN`, but this site ID has its own token. |
| `no_token` | The node sent no token. |
| `secrets_malformed` | `AGENT_TOKENS` is not a JSON object. |

**An AI app fails OAuth sign-in (`invalid_redirect_uri`).** OAuth clients may redirect only to loopback addresses or
`https` hosts listed in `OAUTH_REDIRECT_ALLOWLIST` (see [AI-app OAuth callback hosts](#ai-app-oauth-callback-hosts)).
Set `EDGEFETCH_OAUTH_REGISTER_LOG=1` on either hub to log `edgefetch.oauth_register_rejected` with the refusal reason,
each redirect URI's host and path (query strings and credentials removed), `grant_types`, `response_types`,
`token_endpoint_auth_method` and `User-Agent`, without logging secrets or the request body.

**A site adapter returns nothing.** Start with `--adapter-diagnostics` or `EDGEFETCH_ADAPTER_DIAGNOSTICS=1`. The log then
shows `twin_rejected` (the site's API answer was refused), `guard_rejected` (the adapter refused the page and another
took it), `generic_fallback` (all adapters refused it) or `empty_records` (the adapter found no records). It names the
host, never the path or the content.

**`search` finds nothing on the web.** It needs a [provider](#search-and-language-models).

## Settings

Settings are environment variables. The Home Assistant add-on has options for some. On Cloudflare, add them as secrets (`npx wrangler secret put NAME`) or under `[vars]`
in `wrangler.toml`. Switches take `1`. The last column shows which hub reads a setting: **Go**, **CF** (Cloudflare) or
both.

### Hub

| Setting | Default | Meaning | Hub |
|---|---|---|---|
| `CALLER_TOKEN` | none | Token for the API and `/admin`. The Go hub also reads `EDGEFETCH_CALLER_TOKEN`. | both |
| `CALLER_TOKEN_PREVIOUS` | none | The old token, accepted while you change it. | CF |
| `MCP_TOKEN` | none | Scoped to `/mcp`, `/v1/mcp/*`, `/v2/*`, `/compat/*`, and `/oauth/authorize` on the Cloudflare hub; acts as a shared non-owner caller token across `/mcp`, `/v1/*`, `/v2/*`, and `/compat/*` on the self-hosted Go hub. | both |
| `AGENT_TOKENS` | none | Token per node: `{"home-1":"...","desk-1":"..."}`. | both |
| `AGENT_TOKEN` | none | One token for all nodes that have none of their own. | both |
| `SESSION_SECRET` | from the caller token | Signs `/admin` sessions, which last 8 hours (at least 24 characters when set). | both |
| `VAULT_MASTER_KEY` | none | Encrypts stored credentials via HKDF-SHA256 + AES-256-GCM. Use high-entropy random bytes (`openssl rand -hex 32`), never a passphrase; back it up separately from the DB. On CF, needed to enter provider keys in `/admin`. | both |
| `OAUTH_REDIRECT_ALLOWLIST` | localhost only | Hosts that OAuth clients may return to (exact host unless `*.domain` or `.domain`, optional `/path` prefix; see [AI-app OAuth callback hosts](#ai-app-oauth-callback-hosts)). | both |
| `ROBOTS_BYPASS_HOSTS` | none | External public domains or `*.domain` where `respectRobots: false` is permitted; logged per request. | both |
| `WEBHOOK_SECRET` | none | Legacy config key; webhooks are signed only with a per-webhook `webhook.secret` (HMAC-SHA256). | both |
| `BOT_CONTACT_URL` | this project | Contact for site owners, shown in `/.well-known/edgefetch-bot.json`. | both |
| `EDGEFETCH_DATA_DIR` | none; `/data/hub` in images | Where the hub keeps its data. Empty means memory only. | Go |
| `EDGEFETCH_BIND_ADDR`, `PORT` | `:8080` | Listen address, or only the port. `--addr=` wins over both. | Go |
| `EDGEFETCH_ALLOW_UNAUTHENTICATED` | off | Allows a public listen address without a token. | Go |
| `EDGEFETCH_PUBLIC_ORIGIN` | from the request | The hub's public address, for OAuth and `/openapi.json` behind a proxy. The Go hub does not start when the value is not an `http(s)` origin with a host name, an IPv4 address or `[::1]`. | both |
| `EDGEFETCH_TRUST_PROXY` | off | Takes the client address from `X-Forwarded-For`. Only behind your own proxy. | Go |
| `EDGEFETCH_DISABLE_FALLBACK_CRAWLER` | off | The hub does not fetch pages itself. | Go |
| `EDGEFETCH_DISABLE_LOCAL_AGENT` | off | The all-in-one image starts no node. | Go |
| `EDGEFETCH_PEERS`, `EDGEFETCH_PEER_TOKEN` | none | Other hubs to try when no node can do a job, and their token. | Go |
| `EDGEFETCH_MAX_TOTAL_SOCKETS` | `512` | Open connections in total. | Go |
| `EDGEFETCH_MAX_ESTABLISHED_SOCKETS_PER_IP` | `64` | Open connections per client address. | Go |
| `HUB_SHARDS` | `global` | Names of several Durable Objects, for nodes that connect with `?shard=<name>`. | CF |
| `SEC_CONTACT` | none | Your email address, for the public APIs that `company` calls. | both |
| `GOOGLE_MAPS_API_KEY` | none | Business locations in `company`. | both |
| `GLAMA_API_KEY` | none | Adds the Glama directory to `discover_mcps`. | both |

To let several people sign in with GitHub, create a GitHub OAuth app and set `GITHUB_CLIENT_ID` and
`GITHUB_CLIENT_SECRET`. Set `GITHUB_OWNER_ID` to your numeric GitHub user ID, and list others in `GITHUB_ALLOWED_USERS`
(`alice,@my-org`). `SIGNUP_MODE=open` admits anyone with a GitHub account; `SIGNUP_MODE=closed` admits only the owner even
when `GITHUB_ALLOWED_USERS` is set. Otherwise only the owner and the listed users get in.

#### AI-app OAuth callback hosts

List only the hosts of apps you connect to your hub in `OAUTH_REDIRECT_ALLOWLIST` (comma-separated). Bare hostnames
match that exact host; prefix with `*.` or `.` to include subdomains, and append `/path` to restrict redirects to that
path prefix. Loopback addresses (`http://127.0.0.1`, `http://localhost`, `http://[::1]`) are always allowed.

| App | Callback host(s) & notes |
|---|---|
| Claude | `claude.ai` (and `claude.com` if used) |
| ChatGPT / OpenAI | `chatgpt.com` (`/connector_platform_oauth_redirect`, and `/connector/oauth/{id}` when `iss` is omitted), `platform.openai.com` |
| Gemini | `oauth-redirect.googleusercontent.com`, `oauth-redirect-sandbox.googleusercontent.com`, `oauth-redirect-test.googleusercontent.com` — EdgeFetch restricts these three Google relay hosts to Gemini's `/(r\|a)/user_bound_custom-mcp-<id>` paths, and honors Gemini's `client_secret_post` Dynamic Client Registration and rotating OAuth refresh lifecycle automatically |
| Perplexity | `www.perplexity.ai`, `enterprise.perplexity.ai` (`/rest/connections/oauth_callback`) |
| Mistral Le Chat | `callback.mistral.ai` (`/v1/integrations_auth/oauth2_callback`) |
| Grok / xAI | `grok.com` (`/connectors-oauth-exchange-code/`, per community reports), `x.ai`, `console.x.ai` |
| VS Code | `vscode.dev` (`/redirect`, plus loopback port `33418`) |
| Cursor | Newer versions use loopback port `8787` (no allowlist entry needed); older `cursor://` custom-scheme callbacks are rejected |
| Microsoft Copilot Studio | `global.consent.azure-apim.net` (`/redirect/<connector>`); not allowed unless you add it |

### Nodes

| Setting | Default | Meaning |
|---|---|---|
| `EDGEFETCH_HUB_URL` | none | The hub's address. Add-on: `hub_url`. |
| `EDGEFETCH_HUB_URLS` | none | Several hubs, separated by commas. |
| `EDGEFETCH_AGENT_TOKEN` | none | The node's token, at least 24 characters. Add-on: `agent_token`. |
| `EDGEFETCH_SITE_ID` | none | The node's name. Add-on: `site_id`, default `site-ha-1`. |
| `EDGEFETCH_USER_AGENT` | `EdgeFetch (bot@edgefetch.dev)` | How the node names itself to sites. Add-on: `user_agent`. |
| `EDGEFETCH_PAUSE_MS` | `1000` | Shortest delay between requests to one host, 1000 to 60000 ms. Add-on: `pause_ms`. |
| `EDGEFETCH_PAUSE_JITTER_MS` | `400` | Random extra delay, up to 30000 ms. Add-on: `pause_jitter_ms`. |
| `EDGEFETCH_MAX_JOBS` | `3`, or fewer with little memory | Jobs at the same time, 1 to 4. Add-on: `max_jobs`. |
| `EDGEFETCH_ALLOWED_HOSTS` | all public hosts | Fetch only from these domains and their subdomains. Add-on: `allowed_hosts`. |
| `EDGEFETCH_ROBOTS_BYPASS_HOSTS` | none | External public hostnames (`example.com` and `*.example.com` are the same entry: the host and all its subdomains) where `respectRobots: false` is permitted on standalone nodes (logged per request). Add-on: `robots_bypass_hosts`. |
| `EDGEFETCH_MAX_FEED_BYTES` | 256 MiB | Largest feed or file to download, at most 1 GiB. Uses temporary disk space. |
| `EDGEFETCH_MAX_PDF_BYTES` | 64 MiB | Largest PDF, at most 256 MiB. |
| `EDGEFETCH_PROXY_URL` | none | SOCKS5 proxy for site traffic. `--proxy=` wins. |
| `EDGEFETCH_ALLOW_PRIVATE_ORIGIN` | off | Allows private network addresses, like `--allow-private`. Cloud metadata addresses stay blocked. |
| `EDGEFETCH_ALLOW_INSECURE_HUB` | off | Allows an unencrypted hub address on the same machine. |
| `EDGEFETCH_ALLOW_INSECURE_DOCKER_HUB` | off | The same for a hub on the Docker network. The host must be `hub`, `edgefetch-hub`, `edgefetch`, `host.docker.internal`, or the name in `EDGEFETCH_INSECURE_HUB_HOST`. |
| `EDGEFETCH_ORIGIN_HTTP2` | off | Opt-in HTTP/2 to origin sites (`1` or `true`); defaults to HTTP/1.1. |
| `EDGEFETCH_MODE` | `server` | Same as `--mode=`: `server`, `agent`, `hub`, `mcp` or `hub,agent`. |

With `socks5://` EdgeFetch looks up host names itself and checks that the address is public. With `socks5h://` the proxy
looks them up, so EdgeFetch cannot check the address; use it only with a proxy that blocks private networks. HTTP proxies
and `HTTP_PROXY` are not supported. The connection to the hub, traces and update checks do not use the proxy.

### Rendering

Browser settings (`EDGEFETCH_BROWSER`, `EDGEFETCH_CHROME_BIN`, sandbox and banner options) apply wherever pages are rendered:
nodes, the Go hub and the command line. External renderer, OCR and page-key settings (`CRAWL4AI_*`, `FIRECRAWL_*`,
`PDF_OCR_*`, `EDGEFETCH_ALLOW_PAGE_KEY_TWINS`) apply to hubs (`--mode=hub`, `serve`, `desktop`) and to nodes answering
relayed hub requests, not standalone `edgefetch scrape` or `edgefetch mcp`. A node that answers for a Cloudflare hub uses
its own settings, so set them there.

| Setting | Default | Meaning |
|---|---|---|
| `EDGEFETCH_BROWSER` | `auto` | Which installed browser to use. Same names as `--browser=`. |
| `EDGEFETCH_CHROME_BIN` | none | Path to a browser. Wins over the previous setting. |
| `EDGEFETCH_ALLOW_NO_SANDBOX` | off | Renders even when Chromium cannot use its sandbox. Use it only where the container itself is isolated. |
| `EDGEFETCH_REQUIRE_BROWSER_SANDBOX` | off | Never renders without the sandbox, whatever else is set. |
| `EDGEFETCH_DISABLE_INTERACT_JS` | off | Disables `executeJavascript` browser action steps when set to `1` or `true`. Add-on: `disable_interact_js`. |
| `EDGEFETCH_CONSENT_BANNERS` | `reject` | Rejects cookie banners, or removes them. `off` leaves them. |
| `CRAWL4AI_API_URL`, `CRAWL4AI_API_TOKEN` | none | A Crawl4AI server for pages that came back without content. |
| `FIRECRAWL_API_URL`, `FIRECRAWL_API_KEY` | none | The same with Firecrawl. |
| `PDF_OCR_URL`, `PDF_OCR_TOKEN` | none | An OCR service for scanned PDFs. |
| `EDGEFETCH_ALLOW_PAGE_KEY_TWINS` | off | `1` or `true` enables adapters that use the API key some sites put in their public pages. A request decides for itself with `allowPageKeyTwins`. |

The external renderers receive the address of the page. They are not used for pages that `robots.txt` or a challenge
blocks. A request can turn them off with `spaFallback: "off"`.

### Search and language models

Set these on the hub. On Cloudflare, most can also be entered in `/admin`. Search needs at least one provider.

| Setting | Meaning |
|---|---|
| `SERPER_API_KEY` | Google results through Serper. |
| `BRAVE_API_KEY` | Brave Search. With Serper also set, both are asked and the results merged. |
| `TAVILY_API_KEY` | Tavily, used when the others return too little. |
| `SEARXNG_URL` | Your SearXNG server with JSON output on. Separate replicas with `;`. Needs `https://`, except on localhost. |
| `CERAMIC_API_KEY` | Ceramic, used only when a request asks for it. |
| `CLOUDFLARE_ACCOUNT_ID`, `CLOUDFLARE_WEBSEARCH_API_TOKEN` | Cloudflare Web Search. |
| `CLOUDFLARE_WEBSEARCH_PROVIDER` | Its engine: `ceramic` (default), `exa` or `linkup`. |
| `SEARCH_DEFAULT_MODE` | `waterfall` asks one provider at a time and stops when there are enough results. |
| `SEARCH_DISABLE_BRAVE` | Turns Brave off without removing its key. |
| `SEARCH_BUDGET_<PROVIDER>_USD_MONTH` | Monthly limit per provider, for example `SEARCH_BUDGET_SERPER_USD_MONTH=20`. On Cloudflare this needs `META`. |
| `SEARCH_RERANK_MODEL` | Reorders results with a model on OpenRouter. Needs `OPENROUTER_API_KEY`. |
| `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY` | Language model for `agent` and for JSON by schema. |
| `OLLAMA_HOST` | A local Ollama server as language model. |
| `EDGEFETCH_LLM_PROVIDER`, `EDGEFETCH_LLM_MODEL` | Which provider and model to use when a request names none. |
| `EDGEFETCH_LLM_BASE_URL`, `EDGEFETCH_LLM_API_KEY` | Any server with an OpenAI-compatible API. |
| `EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE` | `true` lets a request name a model server on the hub's own machine. |

### Privacy and network calls

Apart from the sites you ask for and the services you configure, EdgeFetch makes these connections:

| Connection | When | How to stop it |
|---|---|---|
| `easylist.to`, for the EasyPrivacy list that blocks trackers in rendered pages | Self-hosted hubs, `serve` and `desktop`: 3 minutes after the start, then once a day. The Cloudflare hub: once a day, only with R2. Conditional, so an unchanged list is not downloaded again. Without a data directory, each start downloads it. | `EDGEFETCH_TRACKER_LIST=off` |
| `api.github.com`, for the latest version | When someone opens `/admin`. The answer is cached. | `EDGEFETCH_DISABLE_UPDATE_CHECK=1` |
| `api.github.com`, for the latest version | `edgefetch mcp`, at most daily, only with `EDGEFETCH_CHECK_UPDATES=1` | Off by default |
| `telemetry.edgefetch.dev`, for error reports | Only with `EDGEFETCH_DEV_TELEMETRY=1`, or if turned on in `init` or `/admin` | Off by default |

The plain commands and `edgefetch mcp` do not fetch the tracker list. A node does so once a Cloudflare hub sends it a
request.

Error reports contain the version, platform, mode, adapter name, HTTP status and kind of error. They contain no URLs,
host names or page content. `EDGEFETCH_DEV_TELEMETRY_URL` sends them to a server of yours instead.

`DO_NOT_TRACK=1` overrides the error reports, the `edgefetch mcp` update check, and the `/admin` release check, even if
they are turned on. Any value except `0`, `false`, `no`, `off` or `unset` counts. It does not affect the tracker list;
use `EDGEFETCH_TRACKER_LIST=off` for that.

### Tracing and logs

Both hubs and the nodes send OpenTelemetry traces over HTTP as JSON. A request has one trace across hub and node.

| Setting | Default | Meaning |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | Base address of a collector; `/v1/traces` is added. `stderr` prints traces instead (Go only). |
| `OTEL_EXPORTER_OTLP_HEADERS` | none | Headers for the collector, such as an API key: `name=value,name=value`. |
| `OTEL_SERVICE_NAME` | depends on the mode | Service name in the traces. |
| `OTEL_BSP_SCHEDULE_DELAY` | `1000` | Longest wait before sending, 10 to 60000 ms (Go only). |
| `EDGEFETCH_ADAPTER_DIAGNOSTICS` | off | Logs adapters that did not deliver. Add-on: `adapter_diagnostics`. |
| `EDGEFETCH_AGENT_AUTH_LOG` | off | Logs why a node was refused (Cloudflare hub). |
| `EDGEFETCH_OAUTH_REGISTER_LOG` | off | Logs why `/oauth/register` refused a client, without secrets or the request body (both hubs). |

The binary logs JSON lines to stdout (and `--adapter-diagnostics`, `OTEL_EXPORTER_OTLP_ENDPOINT=stderr` traces, and CLI
errors to stderr). The Cloudflare hub's logs and traces are also in the Cloudflare dashboard under **Observability**.

### Signing

| Setting | Where | Meaning |
|---|---|---|
| `BOT_SIGNING_PRIVATE_KEY` | Cloudflare hub, Go hub | The Ed25519 private key. Publishes the signed key directory and pushes signing config to connected nodes over `/agent/ws`. |
| `EDGEFETCH_BOT_SIGNING_KEY` | Go hub | Backwards-compatible alias for `BOT_SIGNING_PRIVATE_KEY`. Ignored on standalone CLI, stdio MCP, `--mode=server`, and `--mode=agent`. |
| `EDGEFETCH_BOT_DIRECTORY_URL` | Go hub | Optional key directory URL override. Default: `<EDGEFETCH_PUBLIC_ORIGIN>/.well-known/http-message-signatures-directory` (or the incoming request origin when `EDGEFETCH_PUBLIC_ORIGIN` is unset). |
