// Package packverify implements native Go Ed25519 signature generation/verification,
// SHA-256 payload digest checks, streaming 8 MiB gzip decompression, and dark-gated
// remote pack loading for signed EdgeFetch adapter packs (`docs/adapters/PACKS-RFC.md`).
//
// Architectural boundary: `cmd/edgefetch-wasm` (`GOOS=wasip1 GOARCH=wasm`) MUST NEVER import
// `internal/packverify` so zero Go stdlib `crypto/*` packages enter the WASM linear memory image.
// On Cloudflare Workers, `hub/src/pack-verify.ts` performs the identical Ed25519 + SHA-256 + 8 MiB
// streaming gzip verification in WebCrypto before passing verified JSON bytes into `internal/extract`.
package packverify
