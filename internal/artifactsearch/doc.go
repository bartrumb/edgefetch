// Package artifactsearch finds literal text, RE2 matches, or JSON records inside a stored
// artifact without calling a language model.
//
// It is the single implementation behind the `search_artifact` MCP tool and
// `GET /v1/artifacts/{id}/search`. The Go hub calls `Run`, and the Cloudflare Worker drives the
// same `Scanner` through `cmd/edgefetch-wasm`, feeding the document in chunks because one WASM
// call takes at most 4 MiB.
//
// `Scanner` is incremental: `Feed` may split the document at any byte boundary (even inside a
// UTF-8 sequence) and still return identical matches. Carried state is bounded and encodes as
// plain JSON so a caller can resume across chunks. Offsets match the calling hub's
// `read_artifact` units: bytes on the Go hub, UTF-16 code units on the Cloudflare Worker.
package artifactsearch
