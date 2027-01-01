package extract

import (
	"net/url"
	"strings"
	"testing"
)

func TestTwinHostPlaceholderStaysUnderFixedDomain(t *testing.T) {
	page, err := url.Parse("https://tenant.portal.example.com/event/7")
	if err != nil {
		t.Fatal(err)
	}
	const template = "https://{tenant}.api.example.com/v1/Events/{eventId}"
	for _, tc := range []struct {
		name   string
		tenant string
		raw    bool
		want   string
	}{
		{name: "plain label", tenant: "maui", want: "https://maui.api.example.com/v1/Events/7"},
		{name: "dotted label stays under the fixed domain", tenant: "a.b", want: "https://a.b.api.example.com/v1/Events/7"},
		{name: "raw label", tenant: "maui", raw: true, want: "https://maui.api.example.com/v1/Events/7"},
		{name: "raw value with a slash", tenant: "other.example/collect", raw: true},
		{name: "value with a slash", tenant: "other.example/collect"},
		{name: "value with a query mark", tenant: "other.example?x="},
		{name: "value with userinfo", tenant: "user@other.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := DeclarativeRouteSpec{Twin: DeclarativeTwinSpec{FetchURL: template}}
			if tc.raw {
				route.Twin.RawPathParams = []string{"tenant"}
			}
			got, ok := buildResolvedTwinURL(route, page, page.Hostname(), map[string]string{"tenant": tc.tenant, "eventId": "7"})
			if tc.want == "" {
				if ok {
					t.Fatalf("resolved %q, want no twin URL", got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("resolved %q ok=%v, want %q", got, ok, tc.want)
			}
		})
	}
}

func TestTwinHostPlaceholderNeedsFixedDomainInTemplate(t *testing.T) {
	page, err := url.Parse("https://tenant.portal.example.com/event/7")
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{
		"https://api.{zone}/v1",
		"https://{tenant}/v1",
		"https://{tenant}.api.example.com:{port}/v1",
		"https://{tenant}example.com/v1",
	} {
		route := DeclarativeRouteSpec{Twin: DeclarativeTwinSpec{FetchURL: template}}
		params := map[string]string{"tenant": "maui", "zone": "example.com", "port": "443"}
		if got, ok := buildResolvedTwinURL(route, page, page.Hostname(), params); ok {
			t.Errorf("%s resolved to %q, want no twin URL", template, got)
		}
		twin := DeclarativeTwinSpec{FetchURL: template, Kind: "json"}
		if err := validateTemplatedFetchHosts("route 0", twin); err == nil || !strings.Contains(err.Error(), "fixed domain") {
			t.Errorf("%s: validate error = %v, want a fixed-domain error", template, err)
		}
	}
}

func TestTwinRawPathParamCannotFillHost(t *testing.T) {
	base := DeclarativeTwinSpec{
		FetchURL:      "https://{tenant}.api.example.com/v1/files/{filePath}",
		RawPathParams: []string{"filePath"},
		Kind:          "json",
	}
	if err := validateRouteTwin("route 0", base); err != nil {
		t.Fatalf("raw path param in the path: %v", err)
	}
	for name, twin := range map[string]DeclarativeTwinSpec{
		"fetchUrl": {FetchURL: base.FetchURL, RawPathParams: []string{"tenant"}, Kind: "json"},
		"fallbackFetchUrl": {
			FetchURL: "https://api.example.com/v1/{tenant}", FallbackFetchURL: "https://{tenant}.api.example.com/v1",
			RawPathParams: []string{"tenant"}, Kind: "json",
		},
		"companion.fetchUrl": {
			FetchURL: "https://api.example.com/v1/{tenant}", RawPathParams: []string{"tenant"}, Kind: "json",
			Companion: &DeclarativeTwinCompanionSpec{FetchURL: "https://{tenant}.api.example.com/readme", IntoField: "readme"},
		},
	} {
		if err := validateRouteTwin("route 0", twin); err == nil || !strings.Contains(err.Error(), "rawPathParams") {
			t.Errorf("%s: validate error = %v, want a rawPathParams error", name, err)
		}
	}
}

func TestHostTemplateOnlyForPlaceholdersOtherThanHost(t *testing.T) {
	for template, want := range map[string]string{
		"{requestUrl}":                          "",
		"{origin}/api/x":                        "",
		"https://{host}/api/{id}":               "",
		"https://api.example.com/v1/{id}":       "",
		"https://api.example.com/v1?u={host}":   "",
		"https://{tenant}.api.example.com/{id}": "{tenant}.api.example.com",
		"https://{a}.{b}.example.com?x=1":       "{a}.{b}.example.com",
	} {
		got, ok := templatedFetchHost(template)
		if got != want || ok != (want != "") {
			t.Errorf("templatedFetchHost(%q) = %q, %v; want %q", template, got, ok, want)
		}
	}
}
