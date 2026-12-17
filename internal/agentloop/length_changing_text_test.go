package agentloop

import (
	"strings"
	"testing"
)

func TestModelReplyWithLengthChangingText(t *testing.T) {
	for _, odd := range []string{strings.Repeat("\xff", 90), strings.Repeat("\u0130", 90), strings.Repeat("\u212a", 90)} {
		if got := StripThinkBlocksLinear(odd + "<think>hidden</think>answer"); got != odd+"answer" {
			t.Errorf("think block: got %q", got)
		}
		calls := ParseFallbackTextToolCalls(odd+`<tool_call>{"name":"scrape","arguments":{"url":"https://example.com/"}}</tool_call>`, map[string]bool{"scrape": true})
		if len(calls) != 1 || calls[0].Arguments["url"] != "https://example.com/" {
			t.Errorf("tool call lost behind %q: %+v", odd[:4], calls)
		}
	}
}
