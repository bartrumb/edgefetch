package extract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSharedRouteSpecValidationCases runs the case table the hub compiler also runs
// (hub/test/adapter-shared-route-spec.test.ts), so both sides accept and reject the same manifests with the
// same message, and pins which routes inherit the shared spec.
func TestSharedRouteSpecValidationCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "shared_route_spec_validation_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name          string          `json:"name"`
		Valid         bool            `json:"valid"`
		Error         string          `json:"error"`
		Inherited     []int           `json:"inherited"`
		InheritedHTML []int           `json:"inheritedHtml"`
		Manifest      json.RawMessage `json:"manifest"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 7 {
		t.Fatalf("expected the shared case table, got %d cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			m, err := ParseDeclarativeManifest(tc.Manifest)
			if !tc.Valid {
				if err == nil || !strings.HasSuffix(err.Error(), tc.Error) {
					t.Fatalf("want error ending %q, got %v", tc.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("want valid, got %v", err)
			}
			var got, gotHTML []int
			if manifestSharesRouteDSLV2(m) {
				for i, r := range m.Routes {
					if r.DSLV2 == m.DSLV2 {
						got = append(got, i)
					}
				}
				for i, hr := range m.HTMLRoutes {
					if hr.DSLV2 == m.DSLV2 {
						gotHTML = append(gotHTML, i)
					}
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(nilIfEmpty(tc.Inherited)) {
				t.Fatalf("inherited routes %v, want %v", got, tc.Inherited)
			}
			if fmt.Sprint(gotHTML) != fmt.Sprint(nilIfEmpty(tc.InheritedHTML)) {
				t.Fatalf("inherited htmlRoutes %v, want %v", gotHTML, tc.InheritedHTML)
			}
		})
	}
}

func nilIfEmpty(v []int) []int {
	if len(v) == 0 {
		return nil
	}
	return v
}

// TestSharedRouteSpecRunsOnEveryInheritingRoute resolves and formats through each route of a shared-spec manifest:
// the inheriting routes run the shared spec, and a route with its own dslV2 keeps it.
func TestSharedRouteSpecRunsOnEveryInheritingRoute(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "shared_route_spec_validation_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string          `json:"name"`
		Manifest json.RawMessage `json:"manifest"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	var m *DeclarativeAdapterManifest
	for _, tc := range cases {
		if tc.Name == "a route with its own dslV2 keeps it, the other inherits" {
			if m, err = ParseDeclarativeManifest(tc.Manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	if m == nil {
		t.Fatal("case not found")
	}
	body := `{"title":"Shared Title","name":"Own Name"}`
	for _, tc := range []struct{ url, title string }{
		{"https://api.shared-spec.example/v1/people/7", "Shared Title"},
		{"https://api.shared-spec.example/v1/items/7", "Own Name"},
	} {
		tm, ok := ResolveTwinOnManifest(m, tc.url)
		if !ok {
			t.Fatalf("no twin for %s", tc.url)
		}
		doc, ok := tm.Format(body)
		if !ok || doc.Title != tc.title {
			t.Fatalf("%s: got %v %+v, want title %q", tc.url, ok, doc, tc.title)
		}
	}
	// Resolution is idempotent and never writes through to the caller's routes.
	cp := *m
	cp.Routes = append([]DeclarativeRouteSpec(nil), m.Routes...)
	cp.Routes[1].DSLV2 = nil
	if n := resolveSharedRouteDSLV2(&cp); n != 1 || cp.Routes[1].DSLV2 != cp.DSLV2 || m.Routes[1].DSLV2 != m.DSLV2 {
		t.Fatalf("resolve: n=%d", n)
	}
	if n := resolveSharedRouteDSLV2(&cp); n != 1 {
		t.Fatalf("resolve is not idempotent: n=%d", n)
	}
}
