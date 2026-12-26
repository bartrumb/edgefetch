// Package hub runs the self-hosted Go hub (`--mode=hub` and `--mode=hub,agent`), serving the
// HTTP API (`/v1/*`, `/fetch`), the Streamable HTTP MCP server (`/mcp`), the admin console
// (`/admin`), OAuth 2.1, and the worker-node coordinator from one binary.
//
// Worker nodes connect out to `GET /agent/ws` using `EDGEFETCH_AGENT_TOKEN` or per-site tokens,
// upload gzipped artifacts to `PUT /agent/artifacts/{sha}`, and post completed jobs to
// `POST /agent/reply`. The hub routes requests across connected nodes using sticky host
// affinity, least-recently-used fairness, capability checks (`browser-v1`), and per-host `429`
// cooldowns. If no remote node is available, it falls back to the local `*crawl.Crawler` unless
// local fetching is disabled.
//
// In `--mode=hub,agent` mode with `EDGEFETCH_HUB_URLS`, a hub can also forward jobs to peer hubs
// while tagging forwarded requests so two hubs cannot loop. Policy, extraction, and fleet rules
// come from the same Go packages compiled into the Cloudflare Worker.
package hub
