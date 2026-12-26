// Package mcpfed handles remote MCP server federation, access policy checks, robots-bypass host
// matching, and encrypted credential envelopes shared between the Go hub and the Cloudflare
// Worker.
//
// It rebuilds remote tool schemas from allowlists, cleans and marks remote tool outputs as
// untrusted before a model sees them, parses Streamable HTTP SSE JSON-RPC replies, merges MCP
// registry search results, evaluates per-user and global access rules (`access_policy.go`), and
// matches operator robots-bypass host rules (`robots_bypass.go`).
//
// Secret envelopes (`vault_envelope.go`) bind ciphertext to the user, row, and origin through
// AES-256-GCM associated data (AAD) while checking earlier envelope formats against downgrades.
// Native encryption lives in `vault_crypto.go` behind a `!wasip1` build tag and matches the
// Cloudflare Worker's WebCrypto bytes; the rest of the package imports neither `net/http` nor
// `crypto/*` so `cmd/edgefetch-wasm` stays small.
package mcpfed
