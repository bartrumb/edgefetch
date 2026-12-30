package dsl

import (
	"strings"
	"testing"
)

func TestCleanStackExchangeMarkdownDSLParityFencesIndentedCode(t *testing.T) {
	input := "Intro:\n\n    first();\n\n<!-- language: lang-go -->\n    second();\n<br/>\n    third();\n"
	got := cleanStackExchangeMarkdown(input)
	if strings.Contains(got, "<!-- language:") {
		t.Fatalf("DSL cleanStackExchangeMarkdown left raw language hint comment in:\n%s", got)
	}
	for _, want := range []string{
		"```\nfirst();\n```",
		"\n\n```go\nsecond();\n```",
		"<br/>\n\n```\nthird();\n```",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("DSL cleanStackExchangeMarkdown missing %q in:\n%s", want, got)
		}
	}
}
