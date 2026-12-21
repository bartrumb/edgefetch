package extract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// The golden files in testdata/adapter_goldens hold what every adapter returns for its recorded fixtures. A change to an
// adapter, or to the code they share, shows up as a diff in the golden files of each adapter it affects.
//
// To accept a change: UPDATE_ADAPTER_GOLDENS=1 go test ./internal/extract -run TestAdapterGoldens
// To see what a failing adapter returned: ADAPTER_GOLDEN_GOT_DIR=/tmp/got go test ./internal/extract -run TestAdapterGoldens

const (
	adapterGoldenDir = "testdata/adapter_goldens"
	// damagedVariants is how many damaged copies of each recorded page are run.
	damagedVariants = 60
)

// markdownCleanAdapters tidy the Markdown of a page that was already converted, so they have no page fixtures. Their tests
// are in dev_test.go and forum_docs_html_test.go.
var markdownCleanAdapters = map[string]bool{"jsr-io": true, "mediawiki": true}

type adapterGoldenCase struct {
	Fixture string                   `json:"fixture"`
	Case    string                   `json:"case"`
	OK      bool                     `json:"ok"`
	Doc     *DeclarativeFormattedDoc `json:"doc,omitempty"`
	// Damaged is a hash of the results for damaged copies of the page.
	Damaged string `json:"damaged,omitempty"`
}

type adapterFixtureCase struct {
	Name     string `json:"name"`
	InputURL string `json:"inputUrl"`
	FinalURL string `json:"finalUrl"`
	Payload  string `json:"payload"`
}

type adapterFixture struct {
	Mode              string               `json:"mode"`
	AllowPageKeyTwins *bool                `json:"allowPageKeyTwins"`
	InputURL          string               `json:"inputUrl"`
	ExpectedFetchURL  string               `json:"expectedFetchUrl"`
	MockPayload       string               `json:"mockPayload"`
	NegativeCases     []adapterFixtureCase `json:"negativeCases"`
	// The title and Markdown must hold these.
	ExpectTitleIncludes    string   `json:"expectTitleIncludes"`
	ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes"`
	// FormatterOnlyNegativeCases are pages the adapter must refuse although they look like live content. The hub's fixture
	// test needs every 2xx negative case to look inactive, so these are kept apart from NegativeCases.
	FormatterOnlyNegativeCases []adapterFixtureCase `json:"formatterOnlyNegativeCases"`
}

// run gives a page to the adapter the way production does, and returns nil when the adapter refuses it.
func (fx adapterFixture) run(pageURL, payload string) *DeclarativeFormattedDoc {
	if fx.Mode == "twin" {
		tm, ok := ResolveDeclarativeTwinWithOptions(pageURL, DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
		if !ok {
			return nil
		}
		doc, ok := tm.Format(payload)
		if !ok {
			return nil
		}
		return doc
	}
	res, ok := ApplyDeclarativeHTMLExtractor(payload, pageURL, "", nil)
	if !ok || res == nil {
		return nil
	}
	return &DeclarativeFormattedDoc{
		Title: res.Title, Description: res.Description, Author: res.Author, PublishedTime: res.PublishedTime,
		Markdown: res.Markdown, Links: res.Links, Records: res.Records, Total: res.Total,
		Returned: res.Returned, Truncated: res.Truncated, NextCursor: res.NextCursor,
	}
}

// damagePage returns a copy of a page with one to three faults of the kind seen in practice: a missing element, a page cut
// short, an empty or wrongly typed value, or markup inside a value.
func damagePage(rng *rand.Rand, page string) string {
	cut := func(s string, from, to int) string { return s[:from] + s[to:] }
	for n := 1 + rng.Intn(3); n > 0 && page != ""; n-- {
		at := rng.Intn(len(page))
		for at > 0 && !utf8.RuneStart(page[at]) {
			at--
		}
		switch rng.Intn(8) {
		case 0: // the page ends early
			if at > len(page)/2 {
				page = page[:at]
			}
		case 1: // an element or tag is missing
			if a := strings.IndexByte(page[at:], '<'); a >= 0 {
				if b := strings.IndexByte(page[at+a:], '>'); b >= 0 {
					page = cut(page, at+a, at+a+b+1)
				}
			}
		case 2: // a string value is empty
			if a := strings.Index(page[at:], `":"`); a >= 0 {
				start := at + a + 3
				if b := strings.IndexByte(page[start:], '"'); b >= 0 {
					page = cut(page, start, start+b)
				}
			}
		case 3: // a string value is null
			if a := strings.Index(page[at:], `":"`); a >= 0 {
				start := at + a + 2
				if b := strings.IndexByte(page[start+1:], '"'); b >= 0 {
					page = page[:start] + "null" + page[start+b+2:]
				}
			}
		case 4: // a key has another name
			if a := strings.Index(page[at:], `":`); a >= 0 {
				page = page[:at+a] + "_x" + page[at+a:]
			}
		case 5: // a value holds markup
			if a := strings.Index(page[at:], `":"`); a >= 0 {
				page = page[:at+a+3] + "<img src=x onerror=alert(1)>|`" + page[at+a+3:]
			}
		case 6: // an attribute or text value holds markup
			if a := strings.IndexByte(page[at:], '>'); a >= 0 {
				page = page[:at+a+1] + "&lt;script&gt; [a](javascript:x) | ```" + page[at+a+1:]
			}
		case 7: // a line is missing
			if a := strings.IndexByte(page[at:], '\n'); a >= 0 {
				if b := strings.IndexByte(page[at+a+1:], '\n'); b >= 0 {
					page = cut(page, at+a, at+a+1+b)
				}
			}
		}
	}
	return page
}

func adapterGoldenCases(t *testing.T, dir string) []adapterGoldenCase {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "fixtures", "*.json"))
	if len(files) == 0 {
		t.Fatalf("%s has no fixtures", dir)
	}
	sort.Strings(files)
	var out []adapterGoldenCase
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var fx adapterFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if fx.Mode == "twin" && fx.ExpectedFetchURL != "" {
			tm, ok := ResolveDeclarativeTwinWithOptions(fx.InputURL, DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
			if ok && tm.FetchURL != fx.ExpectedFetchURL {
				t.Errorf("%s: fetch URL = %q, want %q", file, tm.FetchURL, fx.ExpectedFetchURL)
			}
		}
		add := func(name, pageURL, payload string) {
			doc := fx.run(pageURL, payload)
			c := adapterGoldenCase{Fixture: filepath.Base(file), Case: name, OK: doc != nil, Doc: doc}
			if doc != nil {
				rng, sum := rand.New(rand.NewSource(int64(len(payload)))), sha256.New()
				for range damagedVariants {
					got, err := json.Marshal(fx.run(pageURL, damagePage(rng, payload)))
					if err != nil {
						t.Fatalf("%s %s: %v", file, name, err)
					}
					sum.Write(append(got, '\n'))
				}
				c.Damaged = hex.EncodeToString(sum.Sum(nil)[:8])
			}
			out = append(out, c)
		}
		add("positive", fx.InputURL, fx.MockPayload)
		if doc := out[len(out)-1].Doc; doc != nil {
			if !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Errorf("%s: title %q, want %q", file, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, want := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, want) {
					t.Errorf("%s: Markdown lacks %q", file, want)
				}
			}
		}
		for _, nc := range append(append([]adapterFixtureCase(nil), fx.NegativeCases...), fx.FormatterOnlyNegativeCases...) {
			pageURL := nc.InputURL
			if pageURL == "" {
				pageURL = fx.InputURL
			}
			add("negative:"+nc.Name, pageURL, nc.Payload)
		}
	}
	return out
}

func TestAdapterGoldens(t *testing.T) {
	manifests, err := filepath.Glob("adapters/*/*/adapter.yaml")
	if err != nil || len(manifests) < 400 {
		t.Fatalf("found %d adapters (%v)", len(manifests), err)
	}
	update := os.Getenv("UPDATE_ADAPTER_GOLDENS") != ""
	type adapterEntry struct {
		base string
		dir  string
		name string
	}
	known := map[string]bool{}
	var entries []adapterEntry
	for _, manifest := range manifests {
		dir := filepath.Dir(manifest)
		base := filepath.Base(dir)
		if markdownCleanAdapters[base] {
			continue
		}
		name := base + ".golden.json"
		if known[name] {
			t.Fatalf("two adapters are named %s", base)
		}
		known[name] = true
		entries = append(entries, adapterEntry{base: base, dir: dir, name: name})
	}
	files, _ := filepath.Glob(filepath.Join(adapterGoldenDir, "*.golden.json"))
	for _, f := range files {
		if !known[filepath.Base(f)] {
			t.Errorf("%s belongs to no adapter", f)
		}
	}
	// Warm the shared compiled manifest router once before parallel subtests start.
	_, _ = ResolveDeclarativeTwinWithOptions("https://example.com/", DeclarativeResolveOptions{})
	for _, entry := range entries {
		t.Run(entry.base, func(t *testing.T) {
			if !update {
				t.Parallel()
			}
			got, err := json.MarshalIndent(adapterGoldenCases(t, entry.dir), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			golden := filepath.Join(adapterGoldenDir, entry.name)
			if update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
				if out := os.Getenv("ADAPTER_GOLDEN_GOT_DIR"); out != "" {
					_ = os.WriteFile(filepath.Join(out, entry.name), got, 0o644)
				}
				t.Errorf("output differs from %s (see the top of this file)", golden)
			}
		})
	}
}
