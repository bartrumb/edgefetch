// Package agentloop runs the multi-step research loop behind the `agent` tool and `/v1/agent`.
//
// It encodes requests and parses responses for supported model providers (OpenAI-compatible,
// Anthropic, Gemini, Ollama, and Workers AI), validates final answers against a caller's JSON
// Schema, routes adapter queries, cleans tool schemas and results returned by remote MCP
// servers, and drives tool calls through callbacks supplied by the caller.
//
// Operator API keys are sent only to a provider's official origin or the base URL configured by
// the operator (`resolveIsolatedAPIKey`). A caller who overrides `baseUrl` must supply their own
// key. The package imports neither `net/http` nor `crypto/tls`, so it compiles into both the
// native binary and `cmd/edgefetch-wasm`.
package agentloop
