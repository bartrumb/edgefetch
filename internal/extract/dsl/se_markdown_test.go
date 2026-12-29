package dsl

import (
	"strings"
	"testing"
)

func TestCleanStackExchangeMarkdownDSLParityFencesIndentedCode(t *testing.T) {
	input := "Intro:\n\n    first();\n\n<!-- language: lang-go -->\n    second();\n<br/>\n    third();\n"
	got := cleanStackExchangeMarkdown(input)
	for _, want := range []string{
		"```\nfirst();\n```",
		"<!-- language: lang-go -->\n```\nsecond();\n```",
		"<br/>\n```\nthird();\n```",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("DSL cleanStackExchangeMarkdown missing %q in:\n%s", want, got)
		}
	}
}
