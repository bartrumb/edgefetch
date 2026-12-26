package extract

import (
	"strings"
	"testing"
)

// TestDSLV2NSFAwardsFormatterOnlyRejects covers legacy rejections whose payloads still look like live
// data, so they cannot be fixture negativeCases (the hub harness also requires every 2xx negative to be
// non-active for the content classifier):
//   - any serviceNotification rejects even when awards are present (guard.rejectWhen lenGte);
//   - awards without a title are skipped, so a list of only untitled awards rejects (failIfEmptyRows).
func TestDSLV2NSFAwardsFormatterOnlyRejects(t *testing.T) {
	const u = "https://api.nsf.gov/services/v1/awards.json?keyword=synthetic"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no nsf-awards twin for %s", u)
	}
	award := `{"id":"2400101","title":"Synthetic Award","awardeeName":"Example University"}`
	if _, ok := tm.Format(`{"response":{"award":[` + award + `]}}`); !ok {
		t.Fatal("control: a plain award list must format")
	}
	for _, body := range []string{
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `]}}`,
		`{"response":{"serviceNotification":[{"notificationType":"ERROR"}],"award":[` + award + `,` + award + `]}}`,
		`{"response":{"award":[{"id":"2400103","agency":"NSF","title":"","awardeeName":"Skipped University"}]}}`,
		`{"response":{"award":[{"id":"2400103","title":""},{"id":"","title":"No Id"}]}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2ConfluencePublicFormatterOnlyRejects covers confluence-public rejections that still carry page
// data, so they cannot be hub fixture negativeCases: an error message beside a page, a trashed/deleted
// status (guard.rejectWhen), and a missing title or blank body (guard.requireVars). It also pins
// collectLinks: only https, deduplicated body links reach doc.Links.
func TestDSLV2ConfluencePublicFormatterOnlyRejects(t *testing.T) {
	const u = "https://ecosystem.atlassian.net/wiki/api/v2/pages/424242"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no confluence-public twin for %s", u)
	}
	page := func(extra string) string {
		return `{"id":"1","title":"Synthetic Page"` + extra + `,"body":{"view":{"value":"<p>Body <a href=\"https://docs.example.com/a\">a</a> <a href=\"http://x.example.com/\">b</a> <a href=\"https://docs.example.com/a\">c</a></p>"}}}`
	}
	doc, ok := tm.Format(page(""))
	if !ok {
		t.Fatal("control: a plain page must format")
	}
	if len(doc.Links) != 1 || doc.Links[0] != "https://docs.example.com/a" {
		t.Errorf("collectLinks: got %q, want one https link", doc.Links)
	}
	for _, body := range []string{
		page(`,"message":"NotFoundException: page"`),
		page(`,"message":"Forbidden"`),
		page(`,"message":"You cannot access Confluence content"`),
		page(`,"status":"TRASHED"`),
		page(`,"status":"deleted"`),
		`{"id":"1","title":"","body":{"view":{"value":"<p>Body</p>"}}}`,
		`{"id":"1","title":"Synthetic Page","body":{"view":{"value":"   "}}}`,
		`{"id":"1","title":"Synthetic Page"}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2PuppetForgeConditionRules pins the forgeapi.puppet.com twin's ConditionSpec rules: slug and name must
// be valid package identifiers (`matches`), a hyphen-free title becomes "<owner>-<name>" (`all` of `matches` and
// `truthy`), invalid versions are dropped, and a module with neither a valid slug nor a valid name is rejected.
func TestDSLV2PuppetForgeConditionRules(t *testing.T) {
	const u = "https://forgeapi.puppet.com/v3/modules/examplecorp-synthmod"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no ansible-puppet-forge twin for %s", u)
	}
	for _, tc := range []struct{ body, title, notIn string }{
		{`{"slug":"examplecorp-synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod","owner":{"username":"examplecorp"}}`, "examplecorp-synthmod", ""},
		{`{"slug":"synthmod","name":"synthmod"}`, "synthmod", ""},
		{`{"slug":"not valid","name":"tool","current_release":{"version":"1.x"}}`, "tool", "**Version**"},
		{`{"name":"tool","supported":"yes"}`, "tool", "**Supported**"},
	} {
		doc, ok := tm.Format(tc.body)
		if !ok {
			t.Errorf("must format %s", tc.body)
			continue
		}
		if doc.Title != tc.title {
			t.Errorf("title %q, want %q for %s", doc.Title, tc.title, tc.body)
		}
		if tc.notIn != "" && strings.Contains(doc.Markdown, tc.notIn) {
			t.Errorf("markdown must not contain %q for %s", tc.notIn, tc.body)
		}
	}
	for _, body := range []string{
		`{"slug":"bad slug","name":"bad name","owner":{"username":"examplecorp"}}`,
		`{"owner":{"username":"examplecorp"}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2YextLocatorFormatterOnlyRejects covers yext-locator rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: Answers modules whose results carry no
// `data` rows, and empty or missing module and entity lists.
func TestDSLV2YextLocatorFormatterOnlyRejects(t *testing.T) {
	const u = "https://liveapi.yext.com/v2/accounts/me/answers/query"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no yext-locator twin for %s", u)
	}
	if _, ok := tm.Format(`{"response":{"modules":[{"results":[{"data":{"id":"e1","name":"Sample Clinic"}}]}]}}`); !ok {
		t.Fatal("control: a module with one data row must format")
	}
	for _, body := range []string{
		`{"response":{"modules":[{"results":[{"highlightedFields":{}}]}]}}`,
		`{"response":{"modules":[]}}`,
		`{"response":{"entities":[]}}`,
		`{"response":{}}`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2OpenGovFormatterOnlyRejects covers opengov-portals JSON rejections whose 2xx payloads cannot be fixture
// negativeCases: empty envelopes, rows without a title or name, and error envelopes. A lone root object is only a
// row when no envelope array matched and it carries a title or name.
func TestDSLV2OpenGovFormatterOnlyRejects(t *testing.T) {
	const u = "https://exampleville.opengov.com/api/v1/reports"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no opengov-portals twin for %s", u)
	}
	if doc, ok := tm.Format(`{"reports":[{"id":"r1","name":"Sample Budget"}]}`); !ok || doc.Title != "OpenGov Transparency (exampleville.opengov.com)" {
		t.Fatalf("control: a named report must format, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"data":[]}`,
		`{"data":[{"id":"r1","description":"no title or name"}]}`,
		`{"status":"error","message":"Report not found"}`,
		`{"error":"not found"}`,
		`{"id":"r1"}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}

// TestDSLV2CoursedogFormatterOnlyRejects covers coursedog JSON rejections whose 2xx payloads the hub content
// classifier treats as active, so they cannot be fixture negativeCases: an in-body `statusCode >= 400` that still
// carries course rows, plus `error` envelopes and payloads without any course code or name.
func TestDSLV2CoursedogFormatterOnlyRejects(t *testing.T) {
	const u = "https://app.coursedog.com/api/v1/cm/demo/courses/search"
	tm, ok := ResolveDeclarativeTwinWithOptions(u, DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(true)})
	if !ok {
		t.Fatalf("no coursedog twin for %s", u)
	}
	if doc, ok := tm.Format(`{"items":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`); !ok || doc.Title != "SYN-101 — Synthetic Foundations" {
		t.Fatalf("control: one course must format with a code — name title, got ok=%v", ok)
	}
	for _, body := range []string{
		`{"statusCode":500,"data":[{"code":"SYN-101","name":"Synthetic Foundations"}]}`,
		`{"statusCode":404,"message":"Not Found"}`,
		`{"error":"Unauthorized","data":[{"code":"SYN-101"}]}`,
		`{"data":[{"description":"no code or name"}]}`,
		`{"results":[{"description":"No code and no name: skipped by both formatters."}]}`,
		`{"meta":{"page":1}}`,
		`[]`,
	} {
		if doc, ok := tm.Format(body); ok {
			t.Errorf("must reject, got title %q for %s", doc.Title, body)
		}
	}
}
