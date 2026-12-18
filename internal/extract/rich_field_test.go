package extract

import (
	"strings"
	"testing"
)

// Rich text in a field of a site adapter goes through the same reader as a page.
func TestRichFieldKeepsWhatThePageReaderKeeps(t *testing.T) {
	for _, c := range []struct{ name, html, want string }{
		{"less-than sign", `<p>Price 5 < 6</p><p>end</p>`, "Price 5 &lt; 6\n\nend"},
		{"nested list", `<ol><li>One<ul><li>In</li></ul></li><li>Two</li></ol>`, "- One\n  - In\n- Two"},
		{"script", `<p>x</p><script>alert(1)</script><p>y</p>`, "x\n\ny"},
		{"quote", `<blockquote>one<br>two</blockquote>`, "> one two"},
	} {
		if got := strings.TrimSpace(dslRichFieldHookGo(c.html, "https://example.com/", 4000)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
