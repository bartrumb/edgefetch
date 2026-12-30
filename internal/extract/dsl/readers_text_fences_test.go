package dsl

import (
	"strings"
	"testing"
)

func TestNormalizeBlankLineBeforeFences(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"no fences", "a\nb", "a\nb"},
		{"fence after paragraph", "Run:\n```sh\nls\n```\nafter", "Run:\n\n```sh\nls\n```\nafter"},
		{"fence after heading", "# Install\n```html\n<script src=\"lodash.js\"></script>\n```", "# Install\n\n```html\n<script src=\"lodash.js\"></script>\n```"},
		{"jsx inside paragraph-preceded fence", "Example:\n```jsx\n<App />\n```", "Example:\n\n```jsx\n<App />\n```"},
		{"blockquote-preceded fence is not split", "> quote\n```html\n<script>x</script>\n```", "> quote\n```html\n<script>x</script>\n```"},
		{"already blank", "Run:\n\n```\nx\n```", "Run:\n\n```\nx\n```"},
		{"fence at start", "```\nx\n```", "```\nx\n```"},
		{"tilde fence", "Text\n~~~json\n{}\n~~~", "Text\n\n~~~json\n{}\n~~~"},
		{"fence-like lines inside a fence are untouched", "Doc:\n````md\ntext\n```\ninner\n```\n````", "Doc:\n\n````md\ntext\n```\ninner\n```\n````"},
		{"two fences", "A:\n```\n1\n```\nB:\n```\n2\n```", "A:\n\n```\n1\n```\nB:\n\n```\n2\n```"},
		{"four-space indent is not a fence", "Text\n    ```\ncode", "Text\n    ```\ncode"},
		{"backtick info with a backtick is not a fence", "Text\n``` a`b\nx", "Text\n``` a`b\nx"},
		{"inline triple backticks are not a fence", "Use ```x``` inline", "Use ```x``` inline"},
		{"CRLF", "Run:\r\n```\r\nx\r\n```", "Run:\n\n```\nx\n```"},
	}
	for _, tc := range cases {
		if got := NormalizeBlankLineBeforeFences(tc.in); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// Markdown text modes normalize paragraph-interrupting fences by default; non-Markdown code files stay untouched.
func TestTextSourceNormalizesMarkdownFencesByDefault(t *testing.T) {
	body := "# T\n\nRun:\n```html\n<script src=\"lodash.js\"></script>\n```\n"
	defDoc, ok := readTextSource(Input{Body: body}, &TextSourceSpec{}, EmitSpec{}, nil)
	if !ok || defDoc.directDoc == nil {
		t.Fatalf("default markdown read failed: %+v", defDoc)
	}
	want := "# T\n\nRun:\n\n```html\n<script src=\"lodash.js\"></script>\n```"
	if defDoc.directDoc.Markdown != want {
		t.Fatalf("default markdown read did not preserve fence:\n got: %q\nwant: %q", defDoc.directDoc.Markdown, want)
	}
	nilSpecDoc, ok := readTextSource(Input{Body: body}, nil, EmitSpec{}, nil)
	if !ok || nilSpecDoc.directDoc == nil || nilSpecDoc.directDoc.Markdown != defDoc.directDoc.Markdown {
		t.Fatalf("nil spec must match empty spec")
	}

	codeSrc := "package main\n// Example:\n// ```go\n// fmt.Println()\n// ```\n"
	codeDoc, ok := readTextSource(
		Input{Body: codeSrc, Params: map[string]string{"path": "main.go"}},
		&TextSourceSpec{Mode: "code_or_markdown_by_path", PathParam: "path"},
		EmitSpec{TitleTemplate: "{path}"},
		nil,
	)
	if !ok || codeDoc.directDoc == nil {
		t.Fatalf("code read failed: %+v", codeDoc)
	}
	if codeDoc.directDoc.Markdown != "# main.go\n\n```go\npackage main\n// Example:\n// ```go\n// fmt.Println()\n// ```\n```" &&
		!strings.Contains(codeDoc.directDoc.Markdown, "// Example:\n// ```go") {
		t.Fatalf("code file should not be altered: %q", codeDoc.directDoc.Markdown)
	}
}
