package errorreport

import (
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var node = Sender{Version: "v2.9.4", Runtime: "go", OS: "linux", Arch: "amd64", Mode: "agent"}

// reportsOf reads what would be sent.
func reportsOf(t *testing.T, spans ...Span) []Report {
	t.Helper()
	raw := Body(spans, node)
	if raw == nil {
		return nil
	}
	var many struct {
		Events []Report `json:"events"`
	}
	if err := json.Unmarshal(raw, &many); err != nil {
		t.Fatal(err)
	}
	if many.Events != nil {
		return many.Events
	}
	var one Report
	if err := json.Unmarshal(raw, &one); err != nil {
		t.Fatal(err)
	}
	return []Report{one}
}

func TestDoNotTrack(t *testing.T) {
	for _, on := range []string{"1", "true", " ON ", "2", "enabled", "y", "yes-please"} {
		if !DoNotTrack(on) {
			t.Errorf("DO_NOT_TRACK=%q is not obeyed", on)
		}
	}
	for _, off := range []string{"", " ", "0", "false", "FALSE", "no", "off", "unset"} {
		if DoNotTrack(off) {
			t.Errorf("DO_NOT_TRACK=%q must not count", off)
		}
	}
}

func TestEndpoint(t *testing.T) {
	for configured, want := range map[string]string{
		"":                                DefaultURL,
		"https://errors.example":          "https://errors.example/v1/dev-errors",
		"https://errors.example/in/?k=v":  "https://errors.example/in",
		"http://127.0.0.1:9999":           "http://127.0.0.1:9999/v1/dev-errors",
		"http://[::1]:9999/x":             "http://[::1]:9999/x",
		"https://user:pw@errors.example":  "",
		"http://169.254.169.254/latest":   "",
		"http://10.0.0.8/x":               "",
		"http://100.64.1.1/x":             "",
		"http://[::ffff:192.168.1.1]/x":   "",
		"http://[fd00::1]/x":              "",
		"ftp://errors.example/x":          "",
		"errors.example":                  "",
		"https://errors.example/x#secret": "",
	} {
		if got := Endpoint(configured); got != want {
			t.Errorf("Endpoint(%q) = %q, want %q", configured, got, want)
		}
	}
}

func TestAReportNamesNobody(t *testing.T) {
	const address = "https://user:hunter2@intranet.customer.example/private?api_key=SECRET#top"
	for _, adapter := range []string{"shop.customer.example", "mcp:customer-crm:lookup_customer", address, "greenhouse, customer"} {
		raw := string(Body([]Span{{
			Name:         "GET " + address,
			ErrorMessage: "cannot read " + address,
			Attributes: map[string]any{
				"url.full": address, "authorization": "Bearer SECRET", "edgefetch.adapter_id": adapter, "edgefetch.waf.vendor": "Customer-Example",
				"crawler.outcome": address, "http.response.status_code": 500.0,
			},
		}}, Sender{Version: "v2.9.4+host.customer.example", Runtime: "go", OS: "customer", Arch: "customer", Mode: "customer"}))
		for _, private := range []string{"customer", "SECRET", "hunter2", "://", "private"} {
			if strings.Contains(raw, private) {
				t.Errorf("adapter %q: the report holds %q: %s", adapter, private, raw)
			}
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(raw), &fields); err != nil || len(fields) != 11 {
			t.Errorf("a report has 11 fields, got %d (%v)", len(fields), err)
		}
	}
}

func TestWhatIsReported(t *testing.T) {
	attrs := func(kv ...any) map[string]any {
		out := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	const status, outcome, vendor = "http.response.status_code", "crawler.outcome", "edgefetch.waf.vendor"
	for _, c := range []struct {
		what  string
		span  Span
		class string // "" when nothing is sent
	}{
		{"a page that was read", Span{Name: "edgefetch.fetch", StatusOK: true, Attributes: attrs(status, 200)}, ""},
		{"a missing page", Span{Name: "edgefetch.fetch", Attributes: attrs(status, 404, outcome, "not_found")}, ""},
		{"a page that is gone", Span{Name: "edgefetch.fetch", Attributes: attrs(status, "410")}, ""},
		{"a page robots.txt excludes", Span{Name: "edgefetch.fetch", Attributes: attrs(outcome, "skip")}, ""},
		{"a refused address", Span{Name: "edgefetch.fetch", Attributes: attrs(outcome, "blocked")}, ""},
		{"a tool call that failed", Span{Name: "edgefetch.mcp.tool", ErrorMessage: "mcp_tool_error"}, ""},
		{"an unknown vendor on a good page", Span{Name: "edgefetch.scrape", StatusOK: true, Attributes: attrs(vendor, "Customer")}, ""},
		{"a tool call that met a broken server", Span{Name: "edgefetch.mcp.tool", ErrorMessage: "mcp_tool_error", Attributes: attrs(status, int64(502))}, "http_5xx"},
		{"a challenge", Span{Name: "edgefetch.fetch", StatusOK: true, Attributes: attrs(outcome, "challenge")}, "waf_challenge"},
		{"a vendor's refusal of a missing page", Span{Name: "edgefetch.fetch", Attributes: attrs(status, 404, vendor, "akamai")}, "waf_challenge"},
		{"a vendor's block", Span{Name: "edgefetch.fetch", Attributes: attrs(outcome, "blocked", vendor, "akamai")}, "waf_block"},
		{"a vendor's rate limit", Span{Name: "edgefetch.fetch", Attributes: attrs(status, 429, vendor, "akamai")}, "rate_limited"},
		{"a lookup that failed", Span{Name: "edgefetch.fetch", ErrorMessage: "dial tcp: no such host"}, "dns_error"},
		{"a slow site", Span{Name: "edgefetch.fetch", ErrorMessage: "context deadline exceeded"}, "timeout"},
		{"a refused sign-in", Span{Name: "edgefetch.fetch", Attributes: attrs(status, 401)}, "http_401"},
		{"a bad request", Span{Name: "edgefetch.fetch", Attributes: attrs(status, 422)}, "http_4xx"},
		{"no reason given", Span{Name: "edgefetch.fetch"}, "internal_error"},
	} {
		got := ""
		if reports := reportsOf(t, c.span); len(reports) > 0 {
			got = reports[0].ErrorClass
		}
		if got != c.class {
			t.Errorf("%s: got %q, want %q", c.what, got, c.class)
		}
	}
}

func TestReportsAreFewAndDifferent(t *testing.T) {
	var spans []Span
	for status := 500; status < 520; status++ {
		for range 3 {
			spans = append(spans, Span{Name: "edgefetch.fetch", Attributes: map[string]any{"http.response.status_code": status, "edgefetch.adapter_id": "Greenhouse,lever"}})
		}
	}
	reports := reportsOf(t, spans...)
	if len(reports) != maxPerRequest || reports[7].HTTPStatus != 507 || reports[0].AdapterID != "greenhouse" {
		t.Fatalf("got %+v", reports)
	}
	if one := reportsOf(t, spans[:3]...); len(one) != 1 || one[0].Version != "2.9.4" || one[0].Mode != "agent" {
		t.Fatalf("got %+v", one)
	}
}

// One report that the collector does not know costs every report sent with it.
func TestTheCollectorKnowsEveryWord(t *testing.T) {
	raw, err := os.ReadFile("../../telemetry/src/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	collector := string(raw)
	for _, word := range slices.Concat(operatingSystems, architectures, modes, wafVendors, otherAdapters) {
		if !strings.Contains(collector, "'"+word+"'") {
			t.Errorf("the collector does not know %q", word)
		}
	}
	for _, c := range classOfMessage {
		if !strings.Contains(collector, "'"+c.class+"'") {
			t.Errorf("the collector does not know %q", c.class)
		}
	}
	if !strings.Contains(collector, "/"+spanNamePattern().String()+"/") {
		t.Error("the collector takes other span names")
	}
}

func TestMayReport(t *testing.T) {
	cases := []struct {
		name  string
		spans []Span
		want  bool
	}{
		{
			name:  "waf vendor on statusOk true",
			spans: []Span{{Name: "edgefetch.fetch", StatusOK: true, Attributes: map[string]any{"waf.vendor": "cloudflare"}}},
			want:  true,
		},
		{
			name:  "edgefetch outcome challenge on statusOk true",
			spans: []Span{{Name: "edgefetch.scrape", StatusOK: true, Attributes: map[string]any{"edgefetch.outcome": "challenge"}}},
			want:  true,
		},
		{
			name:  "failed 502 span",
			spans: []Span{{Name: "edgefetch.fetch", StatusOK: false, Attributes: map[string]any{"http.response.status_code": 502}}},
			want:  true,
		},
		{
			name:  "clean ok span",
			spans: []Span{{Name: "edgefetch.fetch", StatusOK: true, Attributes: map[string]any{"crawler.outcome": "ok"}}},
			want:  false,
		},
		{
			name:  "expected 404 without waf",
			spans: []Span{{Name: "edgefetch.fetch", StatusOK: false, Attributes: map[string]any{"http.response.status_code": 404}}},
			want:  false,
		},
	}
	for _, tc := range cases {
		if got := MayReport(tc.spans); got != tc.want {
			t.Errorf("%s: MayReport = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMayReportAndBuiltinAdaptersAvoidColdManifestLoad(t *testing.T) {
	if os.Getenv("ERRORREPORT_COLD_SUBPROC") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestMayReportAndBuiltinAdaptersAvoidColdManifestLoad$")
		cmd.Env = append(os.Environ(), "ERRORREPORT_COLD_SUBPROC=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cold subprocess failed: %v\n%s", err, out)
		}
		return
	}

	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)

	if !MayReport([]Span{{Name: "edgefetch.fetch", StatusOK: false, Attributes: map[string]any{"edgefetch.adapter_id": "crates-io", "http.response.status_code": 502}}}) {
		t.Fatal("expected MayReport=true for failed 502 span")
	}
	if MayReport([]Span{{Name: "edgefetch.fetch", StatusOK: false, Attributes: map[string]any{"http.response.status_code": 404}}}) {
		t.Fatal("expected MayReport=false for expected-miss 404 span")
	}
	for _, tc := range []struct {
		adapter string
		want    string
	}{
		{"", ""},
		{"Greenhouse,lever", "greenhouse"},
		{"mcp:crm:lookup", "mcp-federated"},
	} {
		reports := reportsOf(t, Span{
			Name:       "edgefetch.fetch",
			StatusOK:   false,
			Attributes: map[string]any{"edgefetch.adapter_id": tc.adapter, "http.response.status_code": 502},
		})
		if len(reports) != 1 || reports[0].AdapterID != tc.want {
			t.Fatalf("adapter %q: got %+v, want AdapterID=%q", tc.adapter, reports, tc.want)
		}
	}

	runtime.ReadMemStats(&m1)
	if allocDelta := m1.TotalAlloc - m0.TotalAlloc; allocDelta >= 512*1024 {
		t.Fatalf("cold MayReport + non-manifest Body allocated %d bytes (>= 512 KiB); embedded manifest bundle was loaded unnecessarily", allocDelta)
	}

	// Manifest-backed adapter allowlisting must still work end-to-end when an unknown/manifest adapter ID is checked.
	for _, tc := range []struct {
		adapter string
		want    string
	}{
		{"crates-io", "crates-io"},
		{"private.customer.example", ""},
	} {
		reports := reportsOf(t, Span{
			Name:       "edgefetch.fetch",
			StatusOK:   false,
			Attributes: map[string]any{"edgefetch.adapter_id": tc.adapter, "http.response.status_code": 502},
		})
		if len(reports) != 1 || reports[0].AdapterID != tc.want {
			t.Fatalf("manifest adapter %q: got %+v, want AdapterID=%q", tc.adapter, reports, tc.want)
		}
	}
}
