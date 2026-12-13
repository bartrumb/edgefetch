package dsl

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBatch49TextLines(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		"plain  text":                   "plain text",
		"<p>One</p><p>Two<br>Three</p>": "One\n\nTwo\nThree",
		"&lt;p&gt;Care.&lt;/p&gt;&lt;ul&gt;&lt;li&gt;Day &amp;amp; night&lt;/li&gt;&lt;li&gt;Leave&lt;/li&gt;&lt;/ul&gt;": "Care.\n\n- Day & night\n\n- Leave",
		"<p>GFR &lt;15 ml/min</p>":                      "GFR &lt;15 ml/min",
		"<p>a < b</p>":                                  "a &lt; b",
		"<p>x</p><script>alert('<p>')</script><p>y</p>": "x\n\ny",
		"<p>x</p><script>never closed":                  "x\n\nnever closed",
		`<p title="a>b">quoted</p>`:                     "quoted",
		"<p>cut</p><a href=":                            "cut",
		"<H2>About</H2>Text":                            "About\n\nText",
	} {
		if got := evalTextLinesPlainField(in, 1000, nil); got != want {
			t.Errorf("textLines(%q) = %q, want %q", in, got, want)
		}
	}
	if got := evalTextLinesPlainField("<p>"+strings.Repeat("é", 50)+"</p>", 10, nil); got != strings.Repeat("é", 10) {
		t.Errorf("cut = %q", got)
	}
	step := StepSpec{Op: "plainField", Mode: "textLines", MaxChars: 100}
	if msg := ValidateTextSanitizeStep(step); msg != "" {
		t.Error(msg)
	}
	if got := ScalarToString(runStepPipeline("<p>a</p><p>b</p>", []StepSpec{step}, nil, nil, "", ExecuteOptions{})); got != "a\n\nb" {
		t.Errorf("step = %q", got)
	}
}

func TestBatch49TextLinesIsLinear(t *testing.T) {
	start := time.Now()
	for _, unit := range []string{"<script>", "<script></", "<a b='", "<", "<svg><p>", "</script>", "&lt;style&gt;"} {
		evalTextLinesPlainField(strings.Repeat(unit, 1_000_000/len(unit)), MaxPlainFieldChars, nil)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("7 MB of unclosed markup took %v", d)
	}
}

func TestBatch49HeadingOfUntitledDocument(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars:   map[string]VarSpec{"name": {Paths: []string{"name"}}, "text": {Paths: []string{"text"}}},
		Emit:   EmitSpec{TitleTemplate: "{name}", AllowEmptyTitle: true, HeadingTemplate: "Open positions", BodyVar: "text"},
	}
	doc, ok := Execute(spec, Input{Body: `{"text":"Two jobs"}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "" || doc.Markdown != "# Open positions\n\nTwo jobs" {
		t.Errorf("ok=%v doc=%+v", ok, doc)
	}
}

func TestBatch49JSLiteralLocator(t *testing.T) {
	page := `<script>window.state = {a: 1}; window.state = {"a": 2};</script>`
	spec := func(literal bool) HTMLJSObjectSpec {
		return HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "window.state", Assign: true, JSLiteral: literal, MaxOccurrences: 4}}}
	}
	hook := func(src string) (string, bool) {
		if strings.HasPrefix(src, "{a: 1}") {
			return `{"a":1}`, true
		}
		return "", false
	}
	a := func(v any) string {
		m, _ := v.(map[string]any)
		return ScalarToString(m["a"])
	}
	if got := a(readJSValueWith(page, spec(true), hook)); got != "1" {
		t.Errorf("jsLiteral with a hook = %q, want the first assignment", got)
	}
	// Without the option, or without a hook, the reader takes strict JSON only.
	if got := a(readJSValueWith(page, spec(false), hook)); got != "2" {
		t.Errorf("strict = %q", got)
	}
	if got := a(readJSValueWith(page, spec(true), nil)); got != "2" {
		t.Errorf("jsLiteral without a hook = %q", got)
	}
	deep := func(string) (string, bool) { return strings.Repeat(`{"a":`, 80) + "1" + strings.Repeat("}", 80), true }
	if got := readJSValueWith(page, spec(true), deep); got != nil {
		t.Error("the decoded literal must keep to maxDepth")
	}
	long := func(string) (string, bool) {
		return `{"a":"` + strings.Repeat("x", 2*DefaultJSObjectBytes) + `"}`, true
	}
	if got := readJSValueWith(page, spec(true), long); got != nil {
		t.Error("the decoded literal must keep to twice maxBytes")
	}
}

func FuzzBatch49TextLines(f *testing.F) {
	f.Add("<p>One</p><ul><li>a &lt;b</li></ul>", 40)
	f.Add("&lt;script&gt;x&lt;/script&gt;<svg", 5)
	f.Fuzz(func(t *testing.T, in string, n int) {
		if len(in) > 64*1024 {
			return
		}
		got := evalTextLinesPlainField(in, n, nil)
		if limit := min(max(n, 0), MaxPlainFieldChars); limit > 0 && utf8.RuneCountInString(got) > limit {
			t.Fatalf("%d characters, want at most %d", utf8.RuneCountInString(got), limit)
		}
	})
}

// A stray quote in a tag is not the start of a value: it hid the rest of a job description.
func TestTextLinesStrayQuoteInTag(t *testing.T) {
	for in, want := range map[string]string{
		`<p class="a" ">First.</p><p>Second.</p>`:             "First.\n\nSecond.",
		`<p title='a > b' '>First.</p><p id="x">Second.</p>`: "First.\n\nSecond.",
		`<p title = "a > b">First.</p>`:                       "First.",
	} {
		if got := evalTextLinesPlainField(in, 500, nil); got != want {
			t.Errorf("%s = %q, want %q", in, got, want)
		}
	}
}
