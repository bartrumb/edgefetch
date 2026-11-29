package classify

import (
	"os"
	"strings"
	"testing"
)

// Regression (production, v2.8.30): the hardware-farm-specs example URL (Harbor Freight 59420 "kit" page) now
// answers HTTP 200 with a generic site shell whose only JSON-LD is the header navigation ItemList; the real redirect
// (301 to the "tool only" 59420 URL) lives in `__APOLLO_STATE__`. That shell must not classify as active content.
func TestApolloRouteSoftRedirectHarborFreightShell(t *testing.T) {
	raw, err := os.ReadFile("../extract/testdata/harborfreight_59420_kit_redirect_shell.html")
	if err != nil {
		t.Fatal(err)
	}
	from, to, ok := ApolloRouteSoftRedirect(string(raw))
	if !ok {
		t.Fatalf("expected Apollo route soft redirect to be detected")
	}
	if from != "/20v-brushless-cordless-12-in-drilldriver-kit-with-20-ah-battery-and-charger-59420.html" ||
		to != "/20v-brushless-cordless-12-in-drilldriver-tool-only-59420.html" {
		t.Fatalf("unexpected redirect paths from=%q to=%q", from, to)
	}

	const kitURL = "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-kit-with-20-ah-battery-and-charger-59420.html"
	cs := ClassifyContentState(200, string(raw), "", kitURL, "Harbor Freight | Built for Tool People")
	if cs.State != "soft_404" {
		t.Fatalf("redirect shell classified %q (%s), want soft_404", cs.State, cs.Reason)
	}
	if !strings.Contains(cs.Reason, "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-tool-only-59420.html") {
		t.Fatalf("reason should name the redirect target, got %q", cs.Reason)
	}
	full := ClassifyContentStateFull(ContentStateInput{Status: 200, URL: kitURL, FinalURL: kitURL, RawHTML: string(raw)})
	if full.State != "soft_404" {
		t.Fatalf("ClassifyContentStateFull: got %q, want soft_404", full.State)
	}
}

func TestApolloRouteSoftRedirectLeavesLiveProductPageActive(t *testing.T) {
	raw, err := os.ReadFile("../extract/testdata/harborfreight_59420_tool_only.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ApolloRouteSoftRedirect(string(raw)); ok {
		t.Fatalf("live product page (redirect_code 0) must not be a soft redirect")
	}
	const toolURL = "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-tool-only-59420.html"
	md := "# 20V Brushless Cordless, 1/2 in. Drill/Driver - Tool Only\n\n" + strings.Repeat("Brushless drill driver with 1200 in-lbs of torque and a ratcheting chuck. ", 12)
	if cs := ClassifyContentState(200, string(raw), md, toolURL, ""); cs.State != "active" {
		t.Fatalf("live product page classified %q (%s), want active", cs.State, cs.Reason)
	}
}

func TestApolloRouteSoftRedirectEdgeCases(t *testing.T) {
	// Route keys carry the JSON unicode slash escape (backslash + "u002F"), exactly as Apollo serializes them.
	const pre = `<script>window.__APOLLO_STATE__ = {"ROOT_QUERY":{"route({\"url\":\"` + apolloJSONSlashEscapeCSGo + `a-1.html\"})":{"__ref":"SimpleProduct:1"}},`
	cases := []struct {
		name string
		html string
		want bool
	}{
		{"redirect-301", pre + `"SimpleProduct:1":{"relative_url":"b-1.html","redirect_code":301}};</script>`, true},
		{"redirect-302-slash-escaped", pre + `"SimpleProduct:1":{"relative_url":"\/b-1.html","redirect_code":302}};</script>`, true},
		{"no-redirect-code", pre + `"SimpleProduct:1":{"relative_url":"a-1.html","redirect_code":0}};</script>`, false},
		{"same-url-301", pre + `"SimpleProduct:1":{"relative_url":"a-1.html","redirect_code":301}};</script>`, false},
		{"code-in-other-entity", pre + `"SimpleProduct:1":{"relative_url":"b-1.html"},"SimpleProduct:2":{"redirect_code":301}};</script>`, false},
		{"no-apollo", `<script>var x = {"route({\"url\":\"/a-1.html\"})":{"__ref":"P:1"},"P:1":{"relative_url":"b.html","redirect_code":301}};</script>`, false},
		{"missing-entity", pre + `"Other:1":{}};</script>`, false},
		{"absolute-target-rejected", pre + `"SimpleProduct:1":{"relative_url":"https://evil.example/x","redirect_code":301}};</script>`, false},
	}
	for _, tc := range cases {
		if _, _, ok := ApolloRouteSoftRedirect(tc.html); ok != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, ok, tc.want)
		}
	}
}
