package extract

// MCPSafeInlineChars is the largest inline text payload (scrape Markdown, read_artifact slices, fetch_url /
// fetch_batch body previews) an MCP tool returns by default. MCP clients cap a single tool result at roughly 25K
// tokens; 40,000 characters stays under that with room for the JSON envelope. Callers that can take more pass
// allowLarge:true.
const MCPSafeInlineChars = 40_000

// ClampMCPInlineChars resolves the inline character budget for one MCP tool result.
//
// requested <= 0 means the caller did not set a size, so fallback is used. The result is bounded to [1, hardMax].
// Unless allowLarge is true it is also bounded to MCPSafeInlineChars; clamped reports whether that safe cap
// lowered the value, so the caller can tell the client to page with nextOffset (or pass allowLarge:true).
func ClampMCPInlineChars(requested, fallback, hardMax int, allowLarge bool) (chars int, clamped bool) {
	chars = requested
	if chars <= 0 {
		chars = fallback
	}
	if hardMax > 0 {
		chars = min(chars, hardMax)
	}
	chars = max(1, chars)
	if !allowLarge && chars > MCPSafeInlineChars {
		return MCPSafeInlineChars, true
	}
	return chars, false
}

// CapInlineChunks resolves how many leading chunks of a scrape response fit the same inline character budget the
// Markdown got (the already-clamped maxChars), so the chunks array cannot carry a second, uncapped copy of the page
// past the MCP inline cap.
//
// lengths holds each chunk's inline size in characters, in response order. budget <= 0 means no budget: every chunk
// is kept. Otherwise chunks are kept whole and in order until the next one would push the running total over budget;
// a later, smaller chunk is never pulled forward, so the kept set is always a prefix the caller can resume from.
// truncated reports whether any chunk was dropped.
func CapInlineChunks(lengths []int, budget int) (keep int, truncated bool) {
	if budget <= 0 {
		return len(lengths), false
	}
	used := 0
	for i, n := range lengths {
		n = max(0, n)
		if n > budget-used {
			return i, true
		}
		used += n
	}
	return len(lengths), false
}
