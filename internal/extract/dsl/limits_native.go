//go:build !wasip1

package dsl

// MaxJSONSourceBytes caps one JSON source payload. Native builds (nodes, the self-hosted hub, the CLI) run in OS memory, so
// a site feed the edge build cannot hold is still parsed in full. Larger feeds go through CapJSONArraysStream first.
const MaxJSONSourceBytes = 32 << 20
