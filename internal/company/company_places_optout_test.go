package company

import (
	"context"
	"testing"
)

func TestPlacesRequestForOptOutAndNonBool(t *testing.T) {
	if req := PlacesRequestFor(PlanInput{Domain: "cloudflare.com", IncludePlaces: false}); req != nil {
		t.Fatalf("expected nil PlacesRequest when IncludePlaces is false, got %+v", req)
	}
	if req := PlacesRequestFor(PlanInput{Domain: "cloudflare.com"}); req == nil || req.Query == "" {
		t.Fatalf("expected non-nil PlacesRequest by default, got %+v", req)
	}
	if req := PlacesRequestFor(PlanInput{Domain: "cloudflare.com", IncludePlaces: "false"}); req == nil {
		t.Fatalf("expected non-bool IncludePlaces string to fall through like JS === false")
	}
	if req := PlacesRequestFor(PlanInput{Domain: "cloudflare.com", IncludePlaces: true}); req == nil {
		t.Fatalf("expected non-nil PlacesRequest when IncludePlaces is true")
	}
}

func TestBuildIncludePlacesFalseReportsSkipped(t *testing.T) {
	includePlaces := false
	home := func(_ context.Context, url string) *HomepageInput {
		return &HomepageInput{URL: url, Title: "Examplecorp", HTML: "<html><body><h1>Examplecorp</h1></body></html>"}
	}
	for _, tc := range []struct {
		name   string
		places func(context.Context, string) string
	}{
		{
			name: "with places fetcher configured",
			places: func(context.Context, string) string {
				t.Fatal("Places must not be called when IncludePlaces is false")
				return ""
			},
		},
		{
			name:   "with nil places fetcher",
			places: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Build(context.Background(), Request{
				Domain:        "examplecorp.com",
				IncludePlaces: &includePlaces,
			}, Fetchers{
				Page:   home,
				Places: tc.places,
			})
			if err != nil {
				t.Fatalf("Build returned error: %v", err)
			}
			if out.GoogleMaps != "skipped" {
				t.Fatalf("GoogleMaps = %q, want %q", out.GoogleMaps, "skipped")
			}
		})
	}
}
