package company

import "testing"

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
