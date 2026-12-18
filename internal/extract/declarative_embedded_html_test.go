package extract

import (
	"strings"
	"testing"
)

// README Markdown often embeds raw HTML blocks (badge rows, centered logos, tables). The twin Markdown pass must
// convert them to Markdown instead of escaping them into `&lt;a ...>` tag soup, while fenced code, indented code
// and inline code keep their literal text and dangerous content stays stripped.

// readmeTwinMarkdown is the Markdown-body path: convert embedded HTML, then the twin pass escapes what is left.
func readmeTwinMarkdown(md string) string {
	return SanitizeDeclarativeTwinMarkdown(ConvertEmbeddedHTMLInMarkdownDoc(md))
}

func TestEmbeddedHTMLReadmeBadgeRowConvertsToMarkdown(t *testing.T) {
	readme := "---\nlicense: apache-2.0\n---\n\n# Qwen2.5-Coder-32B-Instruct\n" +
		"<a href=\"https://chat.qwenlm.ai/\" target=\"_blank\" style=\"margin: 2px;\">\n" +
		"    <img alt=\"Chat\" src=\"https://img.shields.io/badge/%F0%9F%92%9C%EF%B8%8F%20Qwen%20Chat%20-536af5\" style=\"display: inline-block; vertical-align: middle;\"/>\n" +
		"</a>\n\n<div align=\"center\">\n<p>A <strong>coder</strong> model. See <a href=\"https://qwenlm.github.io/blog/\">the blog</a>.</p>\n</div>\n\n## Introduction\n"
	card, ok := formatTwin("huggingface", readme, nil, "https://huggingface.co/Qwen/Qwen2.5-Coder-32B-Instruct")
	if !ok {
		t.Fatal("no model card")
	}
	md := card.Markdown
	for _, want := range []string{
		"[![Chat](https://img.shields.io/badge/%F0%9F%92%9C%EF%B8%8F%20Qwen%20Chat%20-536af5)](https://chat.qwenlm.ai/)",
		"A **coder** model. See [the blog](https://qwenlm.github.io/blog/).",
		"## Introduction",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	if strings.Contains(md, "&lt;") || strings.Contains(md, "<a") || strings.Contains(md, "<div") || strings.Contains(md, "style=") {
		t.Errorf("escaped or raw HTML left in:\n%s", md)
	}
}

// A file on the Hub is fenced in its own language; a Markdown file is read as a card.
func TestHuggingFaceFileIsFencedInItsLanguage(t *testing.T) {
	page := "https://huggingface.co/acme/demo/blob/main/src/run.py"
	twin, ok := ResolveDeclarativeTwin(page)
	if !ok {
		t.Fatalf("no twin for %s", page)
	}
	doc, ok := twin.Format("print('hi')\n")
	if !ok || doc.Title != "acme/demo/src/run.py" || !strings.Contains(doc.Markdown, "```python") {
		t.Fatalf("ok=%v doc=%+v", ok, doc)
	}
}

func TestEmbeddedHTMLReadmeTableConvertsToGFM(t *testing.T) {
	md := readmeTwinMarkdown("# Model\n\n<table>\n<tr><th>Category</th><th>Description</th></tr>\n" +
		"<tr><td><strong>Training Data</strong></td><td rowspan=”2”>A new mix of publicly available data</td></tr>\n</table>\n\nAfter.")
	for _, want := range []string{
		"| Category | Description |",
		"| --- | --- |",
		"| Training Data | A new mix of publicly available data |",
		"After.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	if strings.Contains(md, "&lt;") || strings.Contains(md, "<t") || strings.Contains(md, "rowspan") {
		t.Errorf("escaped or raw HTML left in:\n%s", md)
	}
}

func TestEmbeddedHTMLCodeStaysLiteral(t *testing.T) {
	in := "Intro <b>bold</b> and `<div>` inline.\n\n```html\n<div class=\"x\"><a href=\"https://example.com\">keep</a></div>\n```\n\n" +
		"Para.\n\n    <div>indented code</div>\n\nTail <br> text."
	md := readmeTwinMarkdown(in)
	for _, want := range []string{
		"Intro **bold** and `<div>` inline.",
		"```html\n<div class=\"x\"><a href=\"https://example.com\">keep</a></div>\n```",
		// Indented code is never converted; it keeps the pre-existing plain escape.
		"    &lt;div>indented code&lt;/div>",
		"Tail \n text.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
}

func TestEmbeddedHTMLDangerousContentStaysStripped(t *testing.T) {
	in := "Start\n<script>alert(1)</script>\n<style>body{}</style>\n<iframe src=\"https://example.com\"></iframe>\n" +
		"<a href=\"javascript:alert(1)\" onclick=\"x()\">click</a>\n<img src=\"https://example.com/a.png\" onerror=\"x()\" alt=\"pic\">\n" +
		"<a href=\"https://ok.example/\">[ok](javascript:alert(2))</a>\nEnd"
	md := readmeTwinMarkdown(in)
	// A javascript: destination may survive only as escaped label text (`\[ok\](javascript:...)`), never as a link.
	lower := strings.ToLower(strings.ReplaceAll(md, `\](javascript:`, ""))
	for _, bad := range []string{"alert(1)", "body{}", "<script", "<style", "<iframe", "javascript:", "onclick", "onerror", "<a ", "<img"} {
		if strings.Contains(lower, bad) {
			t.Errorf("dangerous %q survived in:\n%s", bad, md)
		}
	}
	if !strings.Contains(md, "Start") || !strings.Contains(md, "click") || !strings.Contains(md, "End") {
		t.Errorf("safe text lost in:\n%s", md)
	}
}

func TestEmbeddedHTMLNonHTMLAngleTextStaysEscaped(t *testing.T) {
	// Generic types, comparisons and autolinks are not HTML elements: they keep the escape (never stripped as MDX).
	md := readmeTwinMarkdown("Returns Vec<String> when a < b, see <https://example.com>.\n\n<p>para</p>")
	for _, want := range []string{"Vec&lt;String>", "a &lt; b", "&lt;https://example.com>", "para"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	if strings.Contains(md, "<p>") || strings.Contains(md, "&lt;p>") {
		t.Errorf("paragraph tag left in:\n%s", md)
	}
	// Runs without any convertible HTML are passed through the plain escape unchanged.
	if got := readmeTwinMarkdown("Use Option<T> here."); got != "Use Option&lt;T> here." {
		t.Errorf("non-HTML run changed: %q", got)
	}
}

func TestEmbeddedHTMLHuggingFaceTwinRoute(t *testing.T) {
	twin, ok := ResolveDeclarativeTwin("https://huggingface.co/Qwen/Qwen2.5-Coder-32B-Instruct")
	if !ok {
		t.Fatal("huggingface twin did not resolve")
	}
	doc, ok := twin.Format("---\nlicense: apache-2.0\n---\n\n# Qwen2.5-Coder\n<p align=\"center\">\n  <a href=\"https://huggingface.co/Qwen\"><img alt=\"HF\" src=\"https://img.shields.io/badge/HF-Qwen-yellow\"></a>\n</p>\n\nBody.")
	if !ok {
		t.Fatal("format failed")
	}
	if !strings.Contains(doc.Markdown, "[![HF](https://img.shields.io/badge/HF-Qwen-yellow)](https://huggingface.co/Qwen)") || strings.Contains(doc.Markdown, "&lt;") {
		t.Errorf("unexpected markdown:\n%s", doc.Markdown)
	}
}

func TestEmbeddedHTMLFieldValuesKeepPlainEscape(t *testing.T) {
	// The twin pass alone (JSON/HTML field values) is unchanged: raw tags are escaped, not converted.
	if got := SanitizeDeclarativeTwinMarkdown("Name <b>bold</b>"); got != "Name &lt;b>bold&lt;/b>" {
		t.Errorf("twin pass changed: %q", got)
	}
}

func TestSchemaPlainFieldStripsEntityEncodedMarkup(t *testing.T) {
	got := SanitizeSchemaPlainField("Llama 3. &lt;table&gt;&lt;tr&gt;&lt;td&gt;&lt;strong&gt;Training Data&lt;/strong&gt;&lt;/td&gt;&lt;td rowspan=\u201d2\u201d&gt;Params&lt;/td&gt;&lt;/tr&gt;&lt;/table&gt; a &lt; b", 400)
	if got != "Llama 3. Training Data Params a &lt; b" {
		t.Errorf("unexpected plain field: %q", got)
	}
}

// A run of tags whose quotes pair across tags reads as one long unconverted tag: every `<` in it is escaped in one
// pass (resuming one byte past each `<` rescanned the span from every `<`, which was quadratic).
func TestConvertEmbeddedHTMLUnclosedQuotedTagsEscapedOnce(t *testing.T) {
	in := "<p>" + strings.Repeat(`<tag "unclosed `, 3000) + "</p>"
	got := ConvertEmbeddedHTMLInMarkdownDoc(in)
	if strings.Contains(got, `<tag`) {
		t.Fatalf("an unconverted <tag was left raw: %.120q", got)
	}
	if n := strings.Count(got, `&lt;tag "unclosed`); n != 3000 {
		t.Fatalf("expected 3000 escaped tags, got %d", n)
	}
}
