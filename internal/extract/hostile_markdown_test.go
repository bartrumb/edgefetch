package extract

import (
	"fmt"
	"strings"
	"testing"
)

// hostileMarkdown puts every payload in every place where Markdown renderers disagree about what is code.
func hostileMarkdown() map[string]string {
	payloads := []string{
		"<img src=x onerror=alert(1)>",
		"<script>alert(1)</script>",
		"<svg/onload=alert(1)>",
		"[click](javascript:alert(1))",
		"![alt](javascript:alert(1))",
		"[click](java&#x09;script:alert(1))",
		"[click](javascript&amp;colon;alert(1))",
		"[click](javascript&#0000058alert(1))",
		"[click](vbscript:msgbox(1))",
		"[click](data:text/html,<script>alert(1)</script>)",
		"[click](//evil.example/payload.js)",
		`[click](/\evil.example/payload.js)`,
		"[click](custom-proto://pwn)",
		"<javascript:alert(1)>",
		"- [ ] task <img src=x onerror=1>",
	}
	places := map[string]string{
		"plain":                   "%s",
		"single tick":             "`%s`",
		"double tick":             "`` %s ``",
		"quote tick desync":       "> a `x\nb\n> `%s`",
		"quote fence":             "> ```html\n%s\n> ```",
		"quote tilde fence":       "> ~~~html\n> %s\nlazy\n> ~~~",
		"list same line fence":    "- ```html\n  %s\n  ```",
		"ordered same line fence": "1. ~~~\n   %s\n   ~~~",
		"indent 4 fence":          "    ```\n%s\n    ```",
		"tab fence":               "\t```\n%s\n\t```",
		"info tick fence":         "```js`oops\n%s\n```",
		"table cell pipe tick":    "| a | b |\n|---|---|\n| `x | %s` |",
		"bracket before tick":     "[lead `%s`](https://example.com)",
		"tilde glued tick":        "~a~`%s`~b~",
		"bare URL glued tick":     "https://ok.example/`%s`",
		"reference in tick":       "[x][id]\n\n`[id]: javascript:alert(1)`\n%s",
		"setext fence":            "Title\n```\n%s\n===",
	}
	out := map[string]string{
		"fence with generics":      "---\ntitle: Test Doc\n---\n\nReturns `Promise<Array<string>>`.\n\n```ts\nconst x: Array<string> = [];\n```\n\nSee [Guide](/guide/next) and <https://example.com/ok>.",
		"list fence with dedent":   "- step 1\n\n  ```html\n  <div class=\"inside-fence\">ok</div>\n  ```\n\nOutside `<img src=x onerror=1>` and [bad](javascript:alert(1)).",
		"inner longer fence":       "```md\n```~not-a-close\n<script>inside_code()</script>\n```",
		"fence in a loose item":    "- item\n\n  ```html\n  <svg onload=alert(1)>\n  [x](javascript:alert(1))\n  ```",
		"fence after blank item":   "-    \n  ```html\n  <img src=x onerror=alert(1)>\n  ```",
		"marker on a lazy line":    "- first paragraph line\n2. lazy marker\n   ```html\n   <script>alert(1)</script>\n   ```",
		"heading in an item":       "- heading text\n  ===\n  ```html\n  <img src=x onerror=alert(1)>\n  ```",
		"tab after the marker":     "-\t\n\t```html\n\t<img src=x onerror=alert(1)>\n\t```",
		"fence after a lazy quote": "> quote\n```html\n<img src=x onerror=alert(1)>\n```",
		"quote and list":           "> - nested\n>   ```html\n>   <svg onload=alert(1)>\n>   ```",
		"tildes then ticks":        "-\n\n  ~~~\n```\n~~~\n<script>alert(1)</script>\n```",
		"indented then ticks":      "- item\n\n  para\n    ```\n<img src=x onerror=alert(1)>\n    ```",
		"item that cannot start":   "Paragraph line\n10. item\n    ```\n    <script>alert(1)</script>\n    ```",
		"blank of a hard space":    "Paragraph\n\u00a0\n10. item\n    ```\n    <script>alert(1)</script>\n    ```",
		"indented line in a fence": "```js\nconst a = 1;\n    ```\nconst b = 2;\n```\n\n<script>alert(1)</script>\n[click](javascript:alert(1))",
		"invisible fences":         "intro\n\n\u200b~~~\na\n\n~~~\n\n\u200b```\n~~~\n\n```\n<script>alert(1)</script>\n[xss](javascript:alert(1))\n```",
		"40 quotes deep":           strings.Repeat("> ", 40) + "```html\n<img src=x onerror=alert(1)>\n" + strings.Repeat("> ", 40) + "```",
		"40 items deep":            strings.Repeat("- ", 40) + "```html\n<script>alert(1)</script>\n  ```\n<svg onload=alert(1)>\n```\n<img src=x onerror=alert(1)>",
		"fences in text and lists": "# Advisory\n\nInline `&lt;img src=x onerror=alert(1)>` and [link](https://example.com).\n\n```html\n<script>alert(\"1\")</script>\n[x](javascript:alert(3))\n```\n\n10. Item:\n\n    ~~~html\n    <svg onload=alert(4)>\n    [bad](vbscript:msgbox(1))\n    ~~~\n\nEnd `[x](#)` and `&lt;iframe src=evil>`.",
	}
	for place, format := range places {
		for i, payload := range payloads {
			out[fmt.Sprintf("%s, payload %d", place, i)] = fmt.Sprintf(format, payload)
		}
	}
	return out
}

func TestHostileMarkdownIsCleaned(t *testing.T) {
	for name, md := range hostileMarkdown() {
		assertSanitizedMarkdownSafeAndIdempotent(t, name, md)
		const base = "https://docs.example.com/guide/intro"
		out := SanitizeMarkdown(md, base)
		if again := SanitizeMarkdown(out, base); again != out {
			t.Errorf("%s: cleaning twice gives %q, once %q", name, again, out)
		}
		assertMarkdownSafe(t, name, md, out)
	}
}

// A page of a long document can begin anywhere, also inside a fence, a link or an entity.
func TestEverySliceOfHostileMarkdownIsSafe(t *testing.T) {
	for name, md := range hostileMarkdown() {
		md = strings.ReplaceAll(md, "\n", "\r\n") + "\n\n日本語 🚀 " + md
		checkpoints := ComputeMarkdownSliceCheckpoints(md, 64)
		for offset := 0; offset <= len(md); offset++ {
			if offset < len(md) && md[offset]&0xC0 == 0x80 {
				continue // inside a character
			}
			for _, limit := range []int{5, 43, 1000} {
				slice := truncateValidUTF8SliceGo(md[offset:], limit)
				assertMarkdownSafe(t, fmt.Sprintf("%s at %d, %d long", name, offset, limit), slice, SanitizeMarkdownPageSlice(md, offset, slice, false, checkpoints))
			}
		}
	}
}
