package extract

import (
	"strings"
	"testing"
)

func TestCleanStackExchangeMarkdownFencesCodeAfterHTMLCommentsAndClosingTags(t *testing.T) {
	input := "Here is an example:\n<!-- language: lang-c++ -->\n    int sum = 0;\n    for (int i = 0; i < 10; ++i) sum += i;\n</p>\n    return sum;\n"
	got := cleanStackExchangeMarkdown(input)
	if strings.Contains(got, "<!-- language:") {
		t.Fatalf("expected HTML language hint comment to be consumed into fence info string, got:\n%s", got)
	}
	if !strings.Contains(got, "\n\n```cpp\nint sum = 0;\nfor (int i = 0; i < 10; ++i) sum += i;\n```") {
		t.Fatalf("expected 4-space code block after HTML comment to be fenced with cpp info string and leading blank line, got:\n%s", got)
	}
	if !strings.Contains(got, "</p>\n\n```\nreturn sum;\n```") {
		t.Fatalf("expected 4-space code block after closing </p> tag to be fenced with leading blank line, got:\n%s", got)
	}
}
