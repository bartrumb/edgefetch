package company

import (
	"context"
	"slices"
	"testing"
)

func TestV2911GoogleMapsNoResultWhenPlaceRejected(t *testing.T) {
	built, err := Build(context.Background(), Request{Name: "Cloudflare", Domain: "cloudflare.com"}, Fetchers{
		Page: func(context.Context, string) *HomepageInput {
			return &HomepageInput{
				URL:      "https://cloudflare.com/",
				FinalURL: "https://www.cloudflare.com/",
				Title:    "Cloudflare",
				HTML:     `<html><head><title>Cloudflare</title></head><body>Cloudflare</body></html>`,
			}
		},
		Places: func(context.Context, string) string {
			// Non-empty Places response for an unrelated business whose website/name fails PickPlace.
			return `{"places":[{"id":"p1","displayName":{"text":"Unrelated Coffee Shop"},"formattedAddress":"1 Main St","websiteUri":"https://coffee.example.org/"}]}`
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if built.Profile.Place != nil {
		t.Fatalf("expected unrelated place to be rejected, got %+v", built.Profile.Place)
	}
	if built.GoogleMaps != "no_result" {
		t.Fatalf("expected googleMaps=no_result when PickPlace rejects places payload, got %q", built.GoogleMaps)
	}
	if !slices.Contains(built.Profile.Warnings, "places_no_match") {
		t.Fatalf("expected places_no_match warning, got %v", built.Profile.Warnings)
	}
}
