# Relay hub on the Cloudflare Workers free plan

The full EdgeFetch hub on Cloudflare bundles the Go extraction engine as WebAssembly, about 9 MB compressed, so it
needs the Workers Paid plan (the free plan allows 3 MB). The **relay hub** is a second, much smaller Worker
(about 4 KB compressed) that fits the free plan:

- It authenticates your API and MCP callers, keeps your worker nodes' outbound connections in one Durable Object,
  and forwards each request (`/v1/*`, `/mcp`, `/openapi.json`) to a connected node.
- The node answers with the full Go hub running in-process, so scraping, adapters, search, crawl, jobs and the MCP
  tools behave as they do on a self-hosted Go hub. Nothing is processed on Cloudflare.

**You need at least one worker node** (`edgefetch --mode=agent`, v2.8.37 or later) running on your own hardware.
With no node connected, the relay answers `503 no_nodes_connected`.

## Deploy

```bash
cd hub
npm ci
npx wrangler login
npm run deploy:relay
npx wrangler secret put CALLER_TOKEN -c wrangler.relay.toml   # 24+ random characters, e.g. openssl rand -hex 24
npx wrangler secret put AGENT_TOKEN  -c wrangler.relay.toml   # 24+ random characters
```

Then start a node pointed at it:

```bash
EDGEFETCH_HUB_URL=wss://edgefetch-relay.<your-subdomain>.workers.dev/agent/ws \
EDGEFETCH_AGENT_TOKEN=<AGENT_TOKEN> EDGEFETCH_SITE_ID=home \
edgefetch --mode=agent
```

Callers use `CALLER_TOKEN` as a Bearer token (or `X-API-Key`):

```bash
curl -s -H "Authorization: Bearer $CALLER_TOKEN" -H 'content-type: application/json' \
  -d '{"url":"https://crates.io/crates/serde"}' https://edgefetch-relay.<your-subdomain>.workers.dev/v1/scrape
```

MCP clients that support a header token connect to `https://edgefetch-relay.<your-subdomain>.workers.dev/mcp` with
`Authorization: Bearer <CALLER_TOKEN>`.

## What the relay does not have

- No `/admin` page, GitHub sign-in or MCP OAuth: callers authenticate with `CALLER_TOKEN` / `MCP_TOKEN`.
- No R2, D1 or Workflows on Cloudflare: artifacts, collections and crawls live on the node that served the request.
  With several nodes, requests are spread round-robin, so pin one node if you rely on stored collections.
- Requests are limited to 4 MiB in and 16 MiB out, and each must finish within about two minutes.

If you want those features, use the full hub (Workers Paid) or run the Go hub yourself (`edgefetch --mode=hub`).
