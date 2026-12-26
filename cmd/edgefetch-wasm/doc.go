// Command edgefetch-wasm builds the WASI WebAssembly reactor (`GOOS=wasip1 GOARCH=wasm`)
// loaded by the Cloudflare Worker (`hub/src/wasm-bridge.ts`) and the browser adapter playground.
//
// It exports EdgeFetch's shared Go extraction, Markdown sanitization, response classification,
// fleet planning, incremental artifact search, and policy checks over linear-memory RPC so both
// hubs run the same rules without drifting.
//
// Packages reachable from this command must not import `crypto/*`, `net/http`, or `crypto/x509`,
// because Go's FIPS random generator reserves ~32 MiB of static memory inside a 128 MiB Worker
// isolate. At startup `reactor.go` caps the Go heap at 48 MiB (`debug.SetMemoryLimit`), caps
// each call input at 4 MiB plus RPC metadata, and relies on `wasm-bridge.ts` to replace the
// instance if linear memory exceeds 64 MiB or a reply exceeds 8 MiB.
package main
