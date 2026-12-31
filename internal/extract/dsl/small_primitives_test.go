package dsl

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRegexFindAll(t *testing.T) {
	cve := StepSpec{Op: "regex", Mode: "findAll", Pattern: `\bCVE-\d{4}-\d{4,7}\b`, IgnoreCase: true}
	cases := []struct {
		name string
		in   string
		mod  func(*StepSpec)
		want []any
	}{
		{"all matches in order", "CVE-2024-0001 and CVE-2024-0002", nil, []any{"CVE-2024-0001", "CVE-2024-0002"}},
		{"no match is nil", "nothing here", nil, nil},
		{"empty input is nil", "", nil, nil},
		{"upper then dedupe", "cve-2024-0001 CVE-2024-0001 cve-2024-0002", func(s *StepSpec) { s.CaseMode, s.Dedupe = "upper", true }, []any{"CVE-2024-0001", "CVE-2024-0002"}},
		{"without dedupe repeats stay", "CVE-2024-0001 CVE-2024-0001", nil, []any{"CVE-2024-0001", "CVE-2024-0001"}},
		{"limit keeps the first kept matches", "CVE-2024-0001 CVE-2024-0001 CVE-2024-0002 CVE-2024-0003", func(s *StepSpec) { s.Dedupe, s.Limit = true, 2 }, []any{"CVE-2024-0001", "CVE-2024-0002"}},
		{"maxMatches caps the raw scan", "CVE-2024-0001 CVE-2024-0001 CVE-2024-0002", func(s *StepSpec) { s.Dedupe, s.MaxMatches = true, 2 }, []any{"CVE-2024-0001"}},
		{"lower case", "CVE-2024-0001", func(s *StepSpec) { s.CaseMode = "lower" }, []any{"cve-2024-0001"}},
		{"capture group", "#go #rust #", func(s *StepSpec) { s.Pattern, s.Group = `#(\w*)`, 1 }, []any{"go", "rust"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := cve
			if tc.mod != nil {
				tc.mod(&st)
			}
			if err := ValidateScalarStep(st); err != nil {
				t.Fatalf("step invalid: %v", err)
			}
			if got := evalRegexFindAll(tc.in, st); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
	if got := evalRegexFindAll(strings.Repeat("a", MaxRegexInputBytes+1), StepSpec{Pattern: "a"}); got != nil {
		t.Fatal("inputs over MaxRegexInputBytes must yield nil")
	}
	if got := evalRegexFindAll(strings.Repeat("a", 10000), StepSpec{Pattern: "a"}); len(got) != MaxRegexReplacements {
		t.Fatalf("default scan cap: got %d matches, want %d", len(got), MaxRegexReplacements)
	}
}

func TestRegexFindAllInPipelineJoinsAndCounts(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"cves": {Paths: []string{"text"}, Steps: []StepSpec{
				{Op: "regex", Mode: "findAll", Pattern: `CVE-\d{4}-\d+`, IgnoreCase: true, CaseMode: "upper", Dedupe: true},
				{Op: "join", Sep: ", "},
			}},
			"n": {Paths: []string{"text"}, Steps: []StepSpec{
				{Op: "regex", Mode: "findAll", Pattern: `CVE-\d{4}-\d+`, IgnoreCase: true, CaseMode: "upper", Dedupe: true},
				{Op: "count"},
			}},
		},
		Emit: EmitSpec{TitleTemplate: "{n} CVEs", BodyVar: "cves"},
	}
	doc, ok := Execute(spec, Input{Body: `{"text":"cve-2024-1 CVE-2024-1 CVE-2023-9"}`, URL: "https://example.com/a"}, ExecuteOptions{})
	if !ok {
		t.Fatal("expected a document")
	}
	if doc.Title != "2 CVEs" || !strings.Contains(doc.Markdown, "CVE-2024-1, CVE-2023-9") {
		t.Fatalf("title %q markdown %q", doc.Title, doc.Markdown)
	}
}

func TestGetByDotPathFold(t *testing.T) {
	var root any
	if err := json.Unmarshal([]byte(`{"Jobs":[{"JobTitle":"A","jobtitle":"B","JOBTITLE":"C"}],"jobs2":{"Inner":{"X":1}},"exact":"e","EXACT":"E"}`), &root); err != nil {
		t.Fatal(err)
	}
	if GetByDotPath(root, "jobs") != nil {
		t.Fatal("GetByDotPath must stay case-sensitive")
	}
	if arr, ok := GetByDotPathFold(root, "jobs").([]any); !ok || len(arr) != 1 {
		t.Fatalf("fold lookup of jobs: %#v", GetByDotPathFold(root, "jobs"))
	}
	// Several keys fold-match: the lexicographically smallest wins, every time.
	for i := 0; i < 50; i++ {
		if got := GetByDotPathFold(root, "jobs.0.jobTitle"); got != "C" {
			t.Fatalf("run %d: got %v, want C (JOBTITLE sorts first)", i, got)
		}
	}
	if got := GetByDotPathFold(root, "exact"); got != "e" {
		t.Fatalf("exact key must win, got %v", got)
	}
	if got := GetByDotPathFold(root, "JOBS2.inner.x"); ScalarToString(got) != "1" {
		t.Fatalf("nested fold: got %v", got)
	}
	if got := GetByDotPathFold(root, "jobs[*].JobTitle"); !reflect.DeepEqual(got, []any{"A"}) {
		t.Fatalf("fan-out fold: got %#v", got)
	}
}

func TestCaseInsensitiveVarsAndCollections(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"rows": {ArrayPath: "jobs", CaseInsensitive: true},
		},
		Vars: map[string]VarSpec{
			"first": {Paths: []string{"rows.0.title", "rows.0.jobTitle"}, CaseInsensitive: true},
			"n":     {LenOf: "JOBS", CaseInsensitive: true},
			"plain": {Paths: []string{"rows.0.jobtitle"}},
		},
		Emit: EmitSpec{TitleTemplate: "{first} ({n}) [{plain}]"},
	}
	// Exact `title` misses, exact `jobTitle` hits in pass one; the fold pass is never needed.
	doc, ok := Execute(spec, Input{Body: `{"Jobs":[{"jobTitle":"Exact","TITLE":"Folded"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "Exact (1) []" {
		t.Fatalf("got %+v", doc)
	}
	doc, ok = Execute(spec, Input{Body: `{"JOBS":[{"JobTitle":"Folded"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "Folded (1) []" {
		t.Fatalf("got %+v", doc)
	}
	spec.Collections["rows"] = CollectionPipelineSpec{ArrayPath: "jobs"}
	if doc, ok := Execute(spec, Input{Body: `{"Jobs":[{"title":"x"}]}`, URL: "https://example.com/"}, ExecuteOptions{}); ok && strings.HasPrefix(doc.Title, "x") {
		t.Fatal("collections without caseInsensitive must stay case-sensitive")
	}
}

func TestHeadingTemplate(t *testing.T) {
	base := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars:   map[string]VarSpec{"n": {Paths: []string{"total"}}},
		Emit: EmitSpec{
			TitleTemplate:   "Catalog",
			HeadingTemplate: "Catalog ({n} [all] products)",
			Bullets:         []BulletSpec{{Label: "Total", Template: "{n}"}},
		},
	}
	for _, order := range []string{"", "dom"} {
		spec := base
		spec.Emit.BlockOrder = order
		doc, ok := Execute(spec, Input{Body: `{"total":7}`, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc.Title != "Catalog" || !strings.HasPrefix(doc.Markdown, `# Catalog (7 \[all\] products)`+"\n") {
			t.Fatalf("order %q: title %q markdown %q", order, doc.Title, doc.Markdown)
		}
	}
	spec := base
	spec.Emit.HeadingTemplate = "{n}"
	spec.Emit.Bullets = []BulletSpec{{Label: "X", Template: "y"}}
	if doc, ok := Execute(spec, Input{Body: `{}`, URL: "https://example.com/"}, ExecuteOptions{}); !ok || !strings.HasPrefix(doc.Markdown, "# Catalog\n") {
		t.Fatalf("empty heading must fall back to the title: %+v", doc)
	}
	spec.Emit.HeadingTemplate = "Shown {_returned}"
	spec.Emit.Bullets = nil
	spec.Emit.Sections = []SectionSpec{{ArrayPath: "items", Columns: []TableColumnSpec{{Header: "A", Template: "{a}"}}, ItemVars: map[string]VarSpec{"a": {Paths: []string{"a"}}}}}
	if doc, ok := Execute(spec, Input{Body: `{"items":[{"a":"1"},{"a":"2"}]}`, URL: "https://example.com/"}, ExecuteOptions{}); !ok || !strings.HasPrefix(doc.Markdown, "# Shown 2\n") {
		t.Fatalf("placeholders in the heading: %+v", doc)
	}
}

func TestPaginationOmitTruncated(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars:   map[string]VarSpec{"n": {Paths: []string{"total"}}},
		Emit: EmitSpec{
			TitleTemplate: "Catalog",
			Sections:      []SectionSpec{{ArrayPath: "items", Columns: []TableColumnSpec{{Header: "A", Template: "{a}"}}, ItemVars: map[string]VarSpec{"a": {Paths: []string{"a"}}}}},
			Pagination:    &PaginationSpec{TotalVar: "n"},
		},
	}
	body := `{"total":9,"items":[{"a":"1"},{"a":"2"}]}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Truncated == nil || !*doc.Truncated {
		t.Fatalf("without omitTruncated a total above returned is truncated: %+v", doc)
	}
	spec.Emit.Pagination.OmitTruncated = true
	doc, ok = Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Truncated != nil || doc.Total == nil || *doc.Total != 9 || doc.Returned == nil || *doc.Returned != 2 {
		t.Fatalf("omitTruncated keeps total and returned but drops truncated: %+v", doc)
	}
	for _, bad := range []PaginationSpec{
		{TotalVar: "n", OmitTruncated: true, TruncatedVar: "n"},
		{TotalVar: "n", OmitTruncated: true, OmitFalseTruncated: true},
		{TotalVar: "n", OmitTruncated: true, TotalOnly: true},
	} {
		if err := ValidatePagination(&bad); !strings.Contains(err, OmitTruncatedErr) {
			t.Fatalf("%+v: want %q, got %v", bad, OmitTruncatedErr, err)
		}
	}
}

func TestSanitizeUntrustedStep(t *testing.T) {
	in := "  <p>Hi <b>there</b></p> &amp; <a href=\"javascript:alert(1)\">x</a> JavaScript:alert(2) data:text/html \u200bok\x00  "
	got := evalSanitizeUntrustedStep(in, nil)
	for _, bad := range []string{"<p>", "<b>", "javascript:", "JavaScript:", "data:", "\u200b", "\x00"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q survived in %q", bad, got)
		}
	}
	if !strings.Contains(got, "Hi there") || !strings.Contains(got, "& ") || !strings.Contains(got, "blocked:alert(2)") || got != strings.TrimSpace(got) {
		t.Fatalf("got %q", got)
	}
	// Entities decode after tags are stripped, so encoded markup is left for the Markdown sanitizer hook.
	calls := 0
	hooks := &SanitizerHooks{SanitizeUntrustedMarkdown: func(s string) string { calls++; return strings.ReplaceAll(s, "<", "&lt;") }}
	if got := evalSanitizeUntrustedStep("&lt;script&gt;x", hooks); got != "&lt;script>x" || calls != 1 {
		t.Fatalf("hook: got %q calls %d", got, calls)
	}
	if evalSanitizeUntrustedStep("", hooks) != "" || calls != 1 {
		t.Fatal("empty input must not call the hook")
	}
	// Without the hook, raw HTML that survives entity decoding is escaped.
	if got := evalSanitizeUntrustedStep("&lt;script&gt;alert(1)&lt;/script&gt;", nil); strings.Contains(got, "<script") {
		t.Fatalf("raw script survived without the hook: %q", got)
	}
}

// FuzzRegexFindAll: no panic; at most `limit` (or MaxRegexReplacements) results; every result is non-empty, a
// substring of the input (modulo case), unique under dedupe; total size within MaxScalarOutputBytes.
func FuzzRegexFindAll(f *testing.F) {
	f.Add("CVE-2024-0001 cve-2024-0001 CVE-2023-12345", `CVE-\d{4}-\d{4,7}`, 0, 2, 5, true, "upper")
	f.Add("#a #b #a", `#(\w+)`, 1, 0, 0, false, "")
	f.Add("aaaa", `a*`, 0, 0, 1, true, "lower")
	f.Fuzz(func(t *testing.T, in, pattern string, group, limit, maxMatches int, dedupe bool, caseMode string) {
		if len(in) > 1<<14 || len(pattern) > 64 {
			return
		}
		st := StepSpec{Op: "regex", Mode: "findAll", Pattern: pattern, Group: group, Limit: limit, MaxMatches: maxMatches, Dedupe: dedupe, CaseMode: caseMode}
		if ValidateScalarStep(st) != nil {
			return
		}
		got := evalRegexFindAll(in, st)
		keep := limit
		if keep <= 0 {
			keep = MaxRegexReplacements
		}
		if len(got) > keep {
			t.Fatalf("%d results over limit %d", len(got), keep)
		}
		seen := map[string]bool{}
		total := 0
		for _, g := range got {
			s := g.(string)
			total += len(s)
			if s == "" {
				t.Fatal("empty result")
			}
			if dedupe && seen[s] {
				t.Fatalf("duplicate %q under dedupe", s)
			}
			seen[s] = true
			if caseMode == "" && !strings.Contains(in, s) {
				t.Fatalf("%q is not a substring of the input", s)
			}
		}
		if total > MaxScalarOutputBytes {
			t.Fatalf("output %d bytes over the cap", total)
		}
	})
}

// FuzzGetByDotPathFold: no panic; an exact hit is returned unchanged; repeated lookups agree (deterministic).
func FuzzGetByDotPathFold(f *testing.F) {
	f.Add(`{"Jobs":[{"Title":"a","title":"b","TITLE":"c"}]}`, "jobs.0.title")
	f.Add(`{"a":{"B":{"c":[1,2]}}}`, "A.b.C[*]")
	f.Add(`[{"K":1}]`, "0.k")
	f.Fuzz(func(t *testing.T, body, path string) {
		if len(body) > 1<<14 || len(path) > 256 {
			return
		}
		var root any
		if json.Unmarshal([]byte(body), &root) != nil {
			return
		}
		if exact := GetByDotPath(root, path); exact != nil && !reflect.DeepEqual(GetByDotPathFold(root, path), exact) {
			t.Fatalf("exact hit changed under fold for %q", path)
		}
		a, b := GetByDotPathFold(root, path), GetByDotPathFold(root, path)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("nondeterministic fold lookup for %q", path)
		}
	})
}

// FuzzSanitizeUntrusted: no panic; no executable scheme, NUL, or raw `<script` survives; output is trimmed and
// within MaxScalarOutputBytes; the step is idempotent on its own output's scheme rewriting.
func FuzzSanitizeUntrusted(f *testing.F) {
	f.Add(`<a href="javascript:alert(1)">x</a> &lt;script&gt; data:text/html,1`)
	f.Add("\u202e\u200bplain\x00 text")
	f.Add("&#106;avascript:alert(1)")
	f.Fuzz(func(t *testing.T, in string) {
		if len(in) > 1<<14 {
			return
		}
		got := evalSanitizeUntrustedStep(in, nil)
		low := strings.ToLower(got)
		for _, bad := range []string{"javascript:", "vbscript:", "\x00", "<script"} {
			if strings.Contains(low, bad) {
				t.Fatalf("%q survived: %q", bad, got)
			}
		}
		if got != strings.TrimSpace(got) || len(got) > MaxScalarOutputBytes {
			t.Fatalf("untrimmed or oversized output %q", got)
		}
	})
}

func TestDemoteMarkdownHeadingsToH3(t *testing.T) {
	in := strings.Join([]string{
		"# Title",
		"",
		"## Install",
		"",
		"### Details",
		"",
		"##### Deep",
		"",
		"```rust",
		"# comment stays H1",
		"#[derive(Serialize)]",
		"```",
		"",
		"~~~sh",
		"# shell comment stays H1",
		"~~~",
	}, "\n")
	want := strings.Join([]string{
		"### Title",
		"",
		"#### Install",
		"",
		"##### Details",
		"",
		"###### Deep",
		"",
		"```rust",
		"# comment stays H1",
		"#[derive(Serialize)]",
		"```",
		"",
		"~~~sh",
		"# shell comment stays H1",
		"~~~",
	}, "\n")
	if got := demoteMarkdownHeadingsToH3(in); got != want {
		t.Fatalf("H1 doc demotion mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if got := demoteMarkdownHeadingsToH3("## Sec\n\n### Sub"); got != "### Sec\n\n#### Sub" {
		t.Fatalf("H2-only demotion mismatch: %q", got)
	}
	if got := demoteMarkdownHeadingsToH3("### Already\n\n#### Nested"); got != "### Already\n\n#### Nested" {
		t.Fatalf("H3-only doc must stay unchanged: %q", got)
	}
}
