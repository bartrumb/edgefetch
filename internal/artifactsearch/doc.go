// Package artifactsearch finds literal text, RE2 matches or JSON records inside one stored artifact without an LLM.
//
// It is the single implementation behind the `search_artifact` MCP tool and `GET /v1/artifacts/{id}/search`: the Go
// hub calls Run, and the Cloudflare Worker drives the same Scanner through `cmd/edgefetch-wasm`, feeding the document
// in chunks because one WASM call takes at most 4 MiB.
//
// The Scanner is incremental. Feed may be called with any split of the document (even inside a UTF-8 sequence) and
// the result is identical; carried state is bounded and JSON-serializable, so a caller can hold it between calls.
// Offsets are reported in the unit the calling hub's read_artifact uses: bytes on the Go hub, UTF-16 code units on
// the Worker.
package artifactsearch
