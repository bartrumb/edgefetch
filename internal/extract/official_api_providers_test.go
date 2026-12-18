package extract

import (
	"strings"
	"testing"
)

func TestRedactSecretsInBodyEncodings(t *testing.T) {
	secret := "tok_a/b+c d=9!xyz"
	body := strings.Join([]string{
		"raw=" + secret,
		"encUpper=tok_a%2Fb%2Bc%20d%3D9!xyz",
		"encLower=tok_a%2fb%2bc%20d%3d9!xyz",
		"encPlus=tok_a%2fb%2bc+d%3d9!xyz",
		"uspLower=tok_a%2fb%2bc+d%3d9%21xyz",
		"uspPct20=tok_a%2Fb%2Bc%20d%3D9%21xyz",
		"short=abc",
	}, " | ")
	got := RedactSecretsInBody(body, []string{secret, "abc"})
	if strings.Contains(got, "tok_a") || strings.Contains(got, "xyz") {
		t.Fatalf("expected all encoded forms redacted, got %q", got)
	}
	if !strings.Contains(got, "short=abc") {
		t.Fatalf("expected <4-char secret to remain untouched, got %q", got)
	}
	if strings.Count(got, "[redacted]") != 6 {
		t.Fatalf("expected 6 redactions, got %d in %q", strings.Count(got, "[redacted]"), got)
	}
}

func TestOfficialAPIProviderSpecsAndHelpers(t *testing.T) {
	if !dataGovAdapterIDSet["congress-gov"] || dataGovAdapterIDSet["unknown-adapter"] {
		t.Fatalf("unexpected DataGovAdapterIDs membership: %v", DataGovAdapterIDs())
	}

	spec := ResolveOfficialAPIProviderSpec("congress-gov")
	if spec.Provider != "api-data-gov" || spec.EnvKeyName != "DATA_GOV_API_KEY" {
		t.Fatalf("unexpected congress-gov spec: %+v", spec)
	}

	legiscan := ResolveOfficialAPIProviderSpecForURL("state-legislatures", "https://api.legiscan.com/?op=getBill&id=1")
	if legiscan.Provider != "legiscan" || legiscan.DefaultInjection == nil || legiscan.DefaultInjection.Name != "key" {
		t.Fatalf("unexpected legiscan host spec: %+v", legiscan)
	}

	fdc := ResolveOfficialAPIProviderSpecForURL("usda-nass-fdc", "https://api.nal.usda.gov/fdc/v1/food/123")
	if fdc.EnvKeyName != "USDA_FDC_API_KEY" || fdc.DefaultInjection == nil || fdc.DefaultInjection.Name != "api_key" {
		t.Fatalf("unexpected usda-fdc host spec: %+v", fdc)
	}

	hdrs := ResolveOfficialAPIExtraHeaders(OfficialAPIExtraInput{
		Provider:      "google-places",
		TargetURL:     "https://places.googleapis.com/v1/places/abc",
		CallerHeaders: map[string]string{"x-goog-fieldmask": "id,displayName"},
	})
	if hdrs["X-Goog-FieldMask"] != "id,displayName" {
		t.Fatalf("expected X-Goog-FieldMask header, got %+v", hdrs)
	}

	if MakeAPIKeyHint("shortkey12345") != "****" {
		t.Fatalf("expected **** for <16 chars")
	}
	if got := MakeAPIKeyHint("0123456789abcdefWXYZ"); got != "...WXYZ" {
		t.Fatalf("expected ...WXYZ, got %q", got)
	}

	if !IsSameAPIEndpointOriginAndPath(
		"https://api.example.com:443/v1/items/a%7Cb?api_key=1&limit=10",
		"https://api.example.com/v1/items/a|b?limit=10",
	) {
		t.Fatalf("expected same API endpoint origin & decoded path")
	}
	if IsSameAPIEndpointOriginAndPath("https://api.example.com/v1/items", "https://evil.example.com/v1/items") {
		t.Fatalf("expected cross-origin endpoint to return false")
	}

	out := BuildOfficialAPIOutboundRequest(OfficialAPIOutboundInput{
		URL:          "https://api.stlouisfed.org/fred/series?series_id=GNPCA",
		PinnedOrigin: "https://api.stlouisfed.org",
		APIKey:       "fred_secret_12345678",
		Injection:    OfficialAPIKeyInjection{Kind: "query", Name: "api_key"},
		Method:       "GET",
		UserAgent:    "EdgeFetch-Test/1.0",
		ExtraHeaders: map[string]string{"cookie": "bad=1", "X-Custom": "ok"},
	})
	if !out.OK || !strings.Contains(out.OutboundURL, "api_key=fred_secret_12345678") {
		t.Fatalf("unexpected outbound request: %+v", out)
	}
	if _, hasCookie := out.Headers["cookie"]; hasCookie {
		t.Fatalf("expected cookie header stripped: %+v", out.Headers)
	}
	if out.Headers["X-Custom"] != "ok" {
		t.Fatalf("expected X-Custom header preserved: %+v", out.Headers)
	}
}
