//go:build wasip1

package dsl

// MaxJSONSourceBytes caps one JSON source payload. The edge build shares a 128 MiB Worker isolate, so it stays at 4 MiB.
const MaxJSONSourceBytes = 4 << 20
