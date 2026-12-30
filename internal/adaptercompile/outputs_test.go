package adaptercompile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestReadme(t *testing.T) {
	f, err := readFormatters(repo)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change kv
		want   []string
	}{
		"pure data": {
			nil,
			[]string{"# Sample (`sample`)", "**Pure Data (YAML DSL)**", "Pure Data (`DSL v2`, `json` twin)", "- `https://sample.example.com/items/1`"},
		},
		"Go": {
			kv{"dslV2": nil, "uses": "legacy/sec_xbrl_frames_json", "justification": "It sums frames."},
			[]string{"**Go-Backed**", "`legacy/sec_xbrl_frames_json` ([formatSECXBRL](../../../finance.go))", "| It sums frames. |"},
		},
	} {
		m := sample()
		for path, v := range c.change {
			set(m, path, v)
		}
		tree, err := decodeTree(file(m).Manifest)
		if err != nil {
			t.Fatal(err)
		}
		got := renderReadme(repo, tree.(*object), f)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in\n%s", name, want, got)
			}
		}
	}
}

func TestCheckFindsStaleFiles(t *testing.T) {
	root := t.TempDir()
	f := file(sample())
	f.Category, f.ID = "developer", "sample"
	f.Path = "internal/extract/adapters/developer/sample/adapter.yaml"
	outputs, err := Compile(root, repo, Input{Adapters: []File{f}})
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(root, outputs); err == nil || !strings.Contains(err.Error(), "README.md is out of date. Run: npm run adapter:compile") {
		t.Errorf("before the first compile: %v", err)
	}
	if err := Write(root, outputs); err != nil {
		t.Fatal(err)
	}
	if err := Check(root, outputs); err != nil {
		t.Errorf("after a compile: %v", err)
	}

	readme := filepath.Join(root, "internal/extract/adapters/developer/sample/README.md")
	text, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readme, []byte(strings.ReplaceAll(string(text), "\n", "\r\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Check(root, outputs); err != nil {
		t.Errorf("a checkout with Windows line ends: %v", err)
	}
	if err := os.WriteFile(readme, append(text, "edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Check(root, outputs); err == nil || err.Error() != "internal/extract/adapters/developer/sample/README.md is out of date. Run: npm run adapter:compile" {
		t.Errorf("after an edit by hand: %v", err)
	}
}

func TestFilesNamedByUses(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "internal/extract/adapters/developer/sample")
	for _, dir := range []string{filepath.Join(root, "internal/extract/formatters/shared-demo"), home} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	problemOf := func(uses string) string {
		m := sample()
		set(m, "uses", uses)
		set(m, "justification", "It must be Go.")
		tree, err := decodeTree(file(m).Manifest)
		if err != nil {
			t.Fatal(err)
		}
		p := &problems{}
		p.checkUses(root, "", formatters{}, "twin", tree.(*object), tree.(*object))
		return strings.Join(p.lines(), "\n")
	}
	for _, uses := range []string{"shared/other", "engines/other", "self/parse"} {
		if got := problemOf(uses); !strings.Contains(got, "does not exist on disk") {
			t.Errorf("%s: got %q", uses, got)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "formatter.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, uses := range []string{"shared/shared-demo", "engines/schema-org", "self/parse"} {
		if got := problemOf(uses); got != "" {
			t.Errorf("%s: got %q", uses, got)
		}
	}
}

func TestManifestsCannotClaimTheSame(t *testing.T) {
	compile := func(change kv) string {
		other := sample()
		for path, v := range (kv{"id": "other", "domains": []any{"other.example.com"}, "twin.fetchUrl": "https://other.example.com/x.json"}) {
			set(other, path, v)
		}
		for path, v := range change {
			set(other, path, v)
		}
		if _, err := Compile(repo, repo, Input{Adapters: []File{file(sample()), file(other)}, ValidateOnly: true}); err != nil {
			return err.Error()
		}
		return ""
	}
	if got := compile(nil); got != "" {
		t.Errorf("two different manifests: %s", got)
	}
	for _, c := range []struct {
		change kv
		want   string
	}{
		{kv{"id": "sample"}, `manifest id "sample"`},
		{kv{"twin.id": "sample"}, `duplicate twin id "sample"`},
		{kv{"domains": []any{"other.example.com", "sample.example.com"}}, `duplicate domain "sample.example.com"`},
	} {
		if got := compile(c.change); !strings.Contains(got, c.want) {
			t.Errorf("%v: got %q", c.change, got)
		}
	}
}

func TestProviderRules(t *testing.T) {
	for _, c := range []struct {
		name   string
		change kv
		want   string // empty when the manifest is valid
	}{
		{"unchanged", nil, ""},
		{"unknown key", kv{"request.methd": "GET"}, `"methd" in request (did you mean "method"?)`},
		{"file name", kv{"id": "other"}, "file name must be other.yaml"},
		{"secret without auth", kv{"auth": nil}, "secret and auth need each other"},
		{"secret name", kv{"secret": "PASSWORD"}, "secret"},
		{"line break in a header", kv{"auth.prefix": "a\r\nb"}, "single-line"},
		{"http", kv{"request.url": "http://api.example.com/"}, "request.url"},
		{"query in the URL", kv{"request.url": "https://api.example.com/{query}"}, "may only use {var.*}"},
		{"undeclared var", kv{"request.url": "https://{var.host}/"}, "undeclared var"},
		{"unknown placeholder", kv{"request.params": []any{kv{"name": "q", "value": "{qury}"}}}, `(did you mean "query"?)`},
		{"duplicate param", kv{"request.params": []any{kv{"name": "q", "value": "a"}, kv{"name": "q", "value": "b"}}}, `duplicate param "q"`},
		{"nested value in GET", kv{"request.params": []any{kv{"name": "q", "value": kv{"a": "b"}}}}, "GET params must be scalar"},
		{"open pattern", kv{"request.vars": kv{"host": kv{"pattern": "[a-z]+"}}}, "must be anchored"},
		{"count", kv{"request.count": kv{"min": 5, "max": 2}}, "min <= max"},
		{"price", kv{"cost.usdPerRequest": 2}, "0..1"},
		{"price without a source", kv{"cost.basis": " "}, "cost.basis is required"},
		{"time range", kv{"capabilities.timeRange": true}, "must match whether request.timeRange is set"},
		{"non-ASCII", kv{"name": "Süche"}, "non-ASCII"},
	} {
		m := kv{
			"id": "sample", "name": "Sample", "secret": "SAMPLE_API_KEY", "auth": kv{"header": "x-api-key"},
			"request": kv{"method": "GET", "url": "https://api.example.com/search", "timeoutMs": 5000, "minGapMs": 0,
				"params": []any{kv{"name": "q", "value": "{query}"}}},
			"response":     kv{"lists": []any{kv{"path": "results", "url": "url"}}},
			"cost":         kv{"usdPerRequest": 0.001, "basis": "Price list"},
			"capabilities": kv{"domainFilter": "none", "timeRange": false, "freshness": "low"},
		}
		for path, v := range c.change {
			set(m, path, v)
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		p := &problems{file: File{Label: "sample.yaml", Manifest: raw}}
		p.checkProvider()
		got := strings.Join(p.lines(), "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDescribeHost(t *testing.T) {
	if h := DescribeHost("jobs.example.co.uk"); h.Registrable != "example.co.uk" || h.SharedHosting || len(h.Wildcards) != 0 {
		t.Errorf("jobs.example.co.uk: %+v", h)
	}
	if h := DescribeHost("co.uk"); h.Registrable != "" {
		t.Errorf("co.uk: %+v", h)
	}
	if h := DescribeHost("tenant.github.io"); !h.SharedHosting {
		t.Errorf("tenant.github.io: %+v", h)
	}
	if h := DescribeHost("en.wikipedia.org"); strings.Join(h.Wildcards, " ") != "*.wikipedia.org" {
		t.Errorf("en.wikipedia.org: %+v", h)
	}
	if h := DescribeHost("acme.wd5.myworkdayjobs.com"); strings.Join(h.Wildcards, " ") != "*.myworkdayjobs.com" {
		t.Errorf("acme.wd5.myworkdayjobs.com: %+v", h)
	}
	for host, wantAdapter := range map[string]string{
		"rubygems.org":               "rubygems",
		"en.wikipedia.org":           "mediawiki",
		"jobs.ashbyhq.com":           "ashby",
		"acme.wd5.myworkdayjobs.com": "workday-cxs",
	} {
		if got := extract.AdapterOfHost(host); got != wantAdapter {
			t.Errorf("AdapterOfHost(%q) = %q, want %q", host, got, wantAdapter)
		}
	}
	for _, tc := range []struct {
		id, domain, twinHost string
	}{
		{"doi-crossref", "doi.org", "api.crossref.org"},
		{"hackernews", "news.ycombinator.com", "hn.algolia.com"},
		{"npm-registry", "www.npmjs.com", "registry.npmjs.org"},
		{"greenhouse-lever-boards", "boards.greenhouse.io", "boards-api.greenhouse.io"},
	} {
		var allow extract.ManifestClaims
		legit := &extract.DeclarativeAdapterManifest{
			ID:      tc.id,
			Domains: []string{tc.domain},
			Match:   &extract.DeclarativeMatchSpec{},
			Twin:    &extract.DeclarativeTwinSpec{FetchURL: "https://" + tc.twinHost + "/v1/item"},
		}
		if err := allow.Add(legit); err != nil {
			t.Errorf("expected approved twin host %q for %q, got %v", tc.twinHost, tc.id, err)
		}
		var deny extract.ManifestClaims
		unapproved := &extract.DeclarativeAdapterManifest{
			ID:      "unapproved-claim-test",
			Domains: []string{"unclaimed.example.com"},
			Match:   &extract.DeclarativeMatchSpec{},
			Twin:    &extract.DeclarativeTwinSpec{FetchURL: "https://" + tc.twinHost + "/v1/item"},
		}
		if err := deny.Add(unapproved); err == nil || !strings.Contains(err.Error(), "cross-domain twin host") {
			t.Errorf("expected ManifestClaims to reject unapproved cross-domain twin host %q, got %v", tc.twinHost, err)
		}
	}

	// Built-in ATS adapters own boards.greenhouse.io / boards-api.greenhouse.io and reserve core ATS domains.
	if got := extract.AdapterOfHost("boards.greenhouse.io"); got != "greenhouse-lever-boards" {
		t.Errorf("AdapterOfHost(boards.greenhouse.io) = %q, want greenhouse-lever-boards", got)
	}
	// Use distinct initHost and finalHost so ValidateTwinRedirectFull exercises nonDeclarativeATSTrustedHostsGo.
	if trusted, errPage := extract.ValidateTwinRedirectFull(
		"greenhouse-job",
		"https://boards.greenhouse.io/acme/jobs/1",
		"https://boards-api.greenhouse.io/v1/boards/acme/jobs/1",
		"hub.example.com",
	); !trusted || errPage {
		t.Errorf("expected boards-api.greenhouse.io trusted for built-in greenhouse-job, got trusted=%v errPage=%v", trusted, errPage)
	}
	if trusted, _ := extract.ValidateTwinRedirectFull(
		"greenhouse-job",
		"https://boards.greenhouse.io/acme/jobs/1",
		"https://evil.example.com/v1/boards/acme/jobs/1",
		"hub.example.com",
	); trusted {
		t.Errorf("expected untrusted redirect host evil.example.com rejected for greenhouse-job")
	}
	if trusted, _ := extract.ValidateTwinRedirectFull(
		"unapproved-claim-test",
		"https://boards.greenhouse.io/acme/jobs/1",
		"https://boards-api.greenhouse.io/v1/boards/acme/jobs/1",
		"hub.example.com",
	); trusted {
		t.Errorf("expected unapproved twin id rejected for cross-host redirect to boards-api.greenhouse.io")
	}
	var atsClaims extract.ManifestClaims
	if err := atsClaims.Add(&extract.DeclarativeAdapterManifest{
		ID:      "unapproved-ats-domain",
		Domains: []string{"jobs.ashbyhq.com"},
	}); err == nil || !strings.Contains(err.Error(), "reserved core ATS domain") {
		t.Errorf("expected reserved core ATS domain rejection for jobs.ashbyhq.com, got %v", err)
	}
}
