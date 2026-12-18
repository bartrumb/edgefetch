package extract

import (
	"encoding/json"
	"html"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var hostileText = []string{
	`<script>alert(1)</script> [click](javascript:alert(1)) [tab](java&Tab;script:alert(1))`,
	"```\ncode\n```~\n<img src=x onerror=alert(1)>",
	`[v](vbscript:msgbox(1)) [f](file:///etc/passwd) [b](blob:https://evil.example/1) <!-- comment -->`,
	"Para `open\n2. `<img src=x onerror=alert(1)>`\u202e and ~`<svg onload=alert(1)>`",
	strings.Repeat("[x](javascript:a", 200),
}

var hostileAddresses = []string{"javascript:alert(1)", "data:text/html,<script>alert(1)</script>", "http://127.0.0.1/feed", "https://localhost/x", "https://169.254.169.254/latest/meta-data/"}

// plantHostile adds hostile text and addresses to about a quarter of a page's values.
func plantHostile(rng *rand.Rand, page string) string {
	pick := func(list []string) string { return list[rng.Intn(len(list))] }
	var doc any
	if json.Unmarshal([]byte(page), &doc) == nil {
		var plant func(v any) any
		plant = func(v any) any {
			switch v := v.(type) {
			case map[string]any:
				for k := range v {
					v[k] = plant(v[k])
				}
			case []any:
				for i := range v {
					v[i] = plant(v[i])
				}
			case string:
				switch {
				case rng.Intn(4) != 0:
				case strings.HasPrefix(v, "http"):
					return pick(hostileAddresses)
				default:
					return v + " " + pick(hostileText)
				}
			}
			return v
		}
		out, err := json.Marshal(plant(doc))
		if err != nil {
			return page
		}
		return string(out)
	}
	var b strings.Builder
	for page != "" {
		next := strings.IndexByte(page, '>')
		if next < 0 {
			break
		}
		tag := page[:next+1]
		if at := strings.Index(tag, `href="`); at >= 0 && rng.Intn(4) == 0 {
			if end := strings.IndexByte(tag[at+6:], '"'); end >= 0 {
				tag = tag[:at+6] + html.EscapeString(pick(hostileAddresses)) + tag[at+6+end:]
			}
		}
		b.WriteString(tag)
		if rng.Intn(4) == 0 {
			b.WriteString(html.EscapeString(pick(hostileText)))
		}
		page = page[next+1:]
	}
	return b.String() + page
}

// forEachAdapterFixture calls do with every recorded page.
func forEachAdapterFixture(t *testing.T, do func(t *testing.T, fx adapterFixture)) {
	files, err := filepath.Glob("adapters/*/*/fixtures/*.json")
	if err != nil || len(files) < 400 {
		t.Fatalf("%d fixtures, %v", len(files), err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var fx adapterFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		t.Run(filepath.Base(filepath.Dir(filepath.Dir(file)))+"/"+filepath.Base(file), func(t *testing.T) { do(t, fx) })
	}
}

func TestAdaptersPassOnNothingHostile(t *testing.T) {
	read := 0
	forEachAdapterFixture(t, func(t *testing.T, fx adapterFixture) {
		rng := rand.New(rand.NewSource(int64(len(fx.MockPayload))))
		for range 12 {
			page := plantHostile(rng, fx.MockPayload)
			doc := fx.run(fx.InputURL, page)
			if doc == nil {
				continue
			}
			read++
			// Every caller cleans the finished text. A link with an escaped bracket is text that somebody typed, not a link.
			md := strings.ReplaceAll(SanitizeScrapedMarkdown(doc.Markdown), `\](`, `\] (`)
			assertMarkdownSafe(t, "page", "", md)
			for _, link := range doc.Links {
				u, err := url.Parse(link)
				if err != nil || u.Scheme != "https" || u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "169.254.169.254" {
					t.Fatalf("link %q", link)
				}
			}
		}
	})
	if read < 5000 {
		t.Errorf("adapters read only %d of the pages", read)
	}
}

// slowPages are pages that a careless loop or parser needs much longer for as they grow.
var slowPages = map[string]func(n int) string{
	"unclosed tags":       func(n int) string { return "<p>ok</p>" + strings.Repeat("<x", 500*n) },
	"a long attribute":    func(n int) string { return "<div " + strings.Repeat("a", 500*n) + ">text</div>" },
	"deep elements":       func(n int) string { return strings.Repeat("<div>", 50*n) + "leaf" + strings.Repeat("</div>", 50*n) },
	"a list of colons":    func(n int) string { return "<dl><dt>Key" + strings.Repeat(":", 500*n) + "   </dt><dd>Val</dd></dl>" },
	"unclosed comments":   func(n int) string { return strings.Repeat("<!--", 300*n) },
	"unclosed JSON lists": func(n int) string { return `{"data":` + strings.Repeat("[", 40*n) },
	"JSON lists": func(n int) string {
		item := `{"id":"1","name":"a <b","title":"Role ::::","handle":"p","location":{"name":"Remote"},"url":"https://example.com/1"},`
		list := "[" + strings.TrimSuffix(strings.Repeat(item, 6*n), ",") + "]"
		return `{"total":1,"jobs":` + list + `,"items":` + list + `,"products":` + list + `}`
	},
}

func TestAdaptersTakeTimeInLineWithThePage(t *testing.T) {
	seen := map[string]bool{}
	forEachAdapterFixture(t, func(t *testing.T, fx adapterFixture) {
		dir := strings.Split(t.Name(), "/")[1]
		if seen[dir+fx.Mode] {
			return // one page of each kind shows how the adapter reads
		}
		seen[dir+fx.Mode] = true
		spent := func(page string) time.Duration {
			start := time.Now()
			fx.run(fx.InputURL, page)
			return time.Since(start)
		}
		for name, page := range slowPages {
			if spent(page(100)) < 100*time.Millisecond {
				continue
			}
			// A busy machine slows both sizes alike: 4 times the page takes about 4 times as long, or 16 times when the
			// work grows with the square of the size.
			small, large := time.Hour, time.Hour
			for range 5 {
				small, large = min(small, spent(page(25))), min(large, spent(page(100)))
			}
			if large > 8*max(small, 2*time.Millisecond) {
				t.Errorf("%s: %v for a quarter of the page, %v for all of it", name, small, large)
			}
		}
	})
}
