package agentloop

// CapToolResult applies the per-result caps. Results within both caps are returned byte-for-byte unchanged.
// Structured JSON results stay valid JSON (inner strings and arrays are shortened instead of slicing the text).
func CapToolResult(in ToolResultInput, b ToolResultBudget) string {
	b = b.normalized()
	return capToolResultTo(in, b.MaxChars, b.MaxLines)
}
