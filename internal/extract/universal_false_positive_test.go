package extract

import (
	"html"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestUniversalAdaptersDoNotHijackDirectoryOrGenericPages ensures no universalEngine HTML adapter
// misfires on unrelated pages — including a directory page that lists every adapter's id, name,
// description, domains, and example URLs alongside Organization JSON-LD.
func TestUniversalAdaptersDoNotHijackDirectoryOrGenericPages(t *testing.T) {
	all := ListAdapters("")
	if len(all) < 400 {
		t.Fatalf("expected >= 400 built-in adapters, got %d", len(all))
	}

	var dirBuf strings.Builder
	dirBuf.WriteString(`<!doctype html><html lang="en"><head><title>Site adapter directory | EdgeFetch</title>`)
	dirBuf.WriteString(`<meta property="og:site_name" content="EdgeFetch">`)
	dirBuf.WriteString(`<script type="application/ld+json">{"@context":"https://schema.org","@type":"Organization","name":"EdgeFetch","url":"https://edgefetch.dev"}</script>`)
	dirBuf.WriteString(`</head><body><main><h1>Site adapter directory</h1><p>Browse all built-in declarative adapters.</p>`)
	for _, a := range all {
		dirBuf.WriteString(`<article class="adapter-card"><h2>`)
		dirBuf.WriteString(html.EscapeString(a.Name))
		dirBuf.WriteString(`</h2><p>`)
		dirBuf.WriteString(html.EscapeString(a.Description))
		dirBuf.WriteString(`</p><p>Domains: `)
		dirBuf.WriteString(html.EscapeString(strings.Join(a.Domains, ", ")))
		dirBuf.WriteString(`</p>`)
		if len(a.ExampleURLs) > 0 {
			dirBuf.WriteString(`<p>Example: <a href="`)
			dirBuf.WriteString(html.EscapeString(a.ExampleURLs[0]))
			dirBuf.WriteString(`">`)
			dirBuf.WriteString(html.EscapeString(a.ExampleURLs[0]))
			dirBuf.WriteString(`</a></p>`)
		}
		dirBuf.WriteString(`</article>`)
	}
	dirBuf.WriteString(`</main></body></html>`)

	genericDocs := `<!doctype html><html lang="en"><head><title>Getting Started | Example Docs</title>` +
		`<script type="application/ld+json">{"@context":"https://schema.org","@type":"Organization","name":"Example Corp","url":"https://docs.example.org"}</script>` +
		`</head><body><main><h1>Getting Started</h1><p>Install the CLI and run your first command to inspect local files and public documentation pages.</p>` +
		`<h2>Configuration</h2><p>Pass environment variables or flags to configure host timeouts and output limits.</p></main></body></html>`

	genericBlog := `<!doctype html><html lang="en"><head><title>Engineering Notes | Example Blog</title>` +
		`<meta property="og:title" content="Engineering Notes"><meta property="og:site_name" content="Example Blog">` +
		`</head><body><article><h1>Engineering Notes</h1><p>Today we updated our HTTP transport defaults and measured tail latency across twenty-two public endpoints.</p></article></body></html>`

	cases := []struct {
		name string
		url  string
		html string
	}{
		{"adapter-directory", "https://edgefetch.dev/adapters/directory/", dirBuf.String()},
		{"generic-docs", "https://docs.example.org/guide/", genericDocs},
		{"generic-blog", "https://blog.example.org/2026/notes/", genericBlog},
	}
	if extraPath := strings.TrimSpace(os.Getenv("EDGEFETCH_EXTRA_CONTROL_HTML")); extraPath != "" {
		raw, err := os.ReadFile(extraPath)
		if err != nil {
			t.Fatalf("read EDGEFETCH_EXTRA_CONTROL_HTML=%s: %v", extraPath, err)
		}
		cases = append(cases, struct {
			name string
			url  string
			html string
		}{"extra-control-html", "https://edgefetch.dev/adapters/directory/", string(raw)})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if res, ok := ApplyDeclarativeHTMLExtractorLazy(tc.html, tc.url, "", nil, false, nil); ok && res != nil {
				t.Errorf("ApplyDeclarativeHTMLExtractorLazy: unrelated page %s was falsely claimed by adapter %q (title=%q)", tc.url, res.ExtractorID, res.Title)
			}
			for _, a := range all {
				if !a.UniversalEngine {
					continue
				}
				m := LookupBuiltInManifest(a.ID)
				if m == nil {
					continue
				}
				if res, ok := ExtractHTMLOnValidatedManifest(m, tc.html, tc.url, "", nil); ok && res != nil {
					t.Errorf("universalEngine adapter %q falsely claimed unrelated page %s (title=%q)", a.ID, tc.url, res.Title)
				}
			}
		})
	}
}

var reSuspiciousExampleKeyParam = regexp.MustCompile(`(?i)^(api[_-]?key|auth[_-]?key|passkey|access[_-]?token|client[_-]?secret|key)$`)
var reAllowedExamplePlaceholder = regexp.MustCompile(`^(YOUR_[A-Z0-9_]+|key_YOUR_[A-Z0-9_]+|DEMO_KEY|test|example|<[^>]+>|\{[^}]+\})$`)

// TestAdapterExampleURLsContainNoHardcodedKeys prevents third-party front-end API keys from being
// committed inside adapter.yaml exampleUrls.
func TestAdapterExampleURLsContainNoHardcodedKeys(t *testing.T) {
	root := filepath.Join("adapters")
	reExampleLine := regexp.MustCompile(`^\s+-\s*["']?(https://[^"'\s]+)["']?\s*$`)
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "adapter.yaml" {
			return err
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		inExamples := false
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(line, "exampleUrls:") {
				inExamples = true
				continue
			}
			if inExamples && len(line) > 0 && line[0] != ' ' && line[0] != '\t' && line[0] != '#' {
				inExamples = false
			}
			if !inExamples || trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			m := reExampleLine.FindStringSubmatch(line)
			if len(m) < 2 {
				continue
			}
			checked++
			u, perr := url.Parse(m[1])
			if perr != nil {
				continue
			}
			for k, vals := range u.Query() {
				if !reSuspiciousExampleKeyParam.MatchString(k) {
					continue
				}
				for _, v := range vals {
					if v == "" || reAllowedExamplePlaceholder.MatchString(v) {
						continue
					}
					t.Errorf("%s: exampleUrl query param %s=%q looks like a hardcoded key; use a YOUR_* placeholder", path, k, v)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk adapters: %v", err)
	}
	if checked < 400 {
		t.Fatalf("expected >= 400 exampleUrls checked, got %d", checked)
	}
}
