// Package agent runs a worker node (`--mode=agent`) that connects out to a hub over a
// WebSocket and fetches web pages on the hub's behalf.
//
// Nodes open no inbound ports. Each node dials `wss://<hub>/agent/ws` with a bearer token of at
// least 24 characters and announces its capabilities (`browser-v1`, `pdf-v1`, `artifacts-v1`,
// `site-doc-v1`, `artifact-sets-v1`) in `X-Agent-*` headers and `agent_hello`. While idle it
// sends short `"ping"` text frames that Cloudflare's edge answers with `"pong"` without waking
// the Durable Object.
//
// Incoming jobs are handed off from the socket read loop to a bounded queue so keepalives stay
// responsive. A node runs one to four concurrent jobs (`CanJoin`), never two for the same site,
// and keeps one slot free of browser renders when it has more than one slot. Large response
// bodies are gzipped, hashed with SHA-256, and uploaded directly to
// `PUT /agent/artifacts/:blobSha256` before the metadata reply is posted to `POST /agent/reply`.
// On shutdown, active jobs get up to `ShutdownDrain` (default 25s) to finish and upload results.
package agent
