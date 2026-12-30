package catalog

import "testing"

func TestRetryAfterClampJSONChallengeAndWooPauseFloor(t *testing.T) {
	huge := 1e30
	if got := ParseRetryAfterMs(&huge, nil, 1000, 0); got != 300_000 {
		t.Fatalf("ParseRetryAfterMs(1e30) = %d, want 300000", got)
	}
	if got := ParseRetryAfterMs(nil, map[string]string{"retry-after": "999999999999999999"}, 1000, 0); got != 300_000 {
		t.Fatalf("ParseRetryAfterMs(huge header) = %d, want 300000", got)
	}
	if !IsChallengePageResponse(403, "", "", map[string]string{"content-type": "application/json", "x-datadome": "protected"}, `{"url":"https://geo.captcha-delivery.com"}`) {
		t.Fatal("expected JSON 403 with x-datadome header detected as challenge")
	}
	if got := computeEffectiveCatalogPauseMs("woocommerce", 250, nil); got != 1000 {
		t.Fatalf("woocommerce floor = %d, want 1000", got)
	}
	cfg, err := ValidateDeclarativeCatalogConfig(DeclarativeCatalogConfig{Platform: "woocommerce", PauseMs: 250})
	if err != nil || cfg.PauseMs != 1000 {
		t.Fatalf("ValidateDeclarativeCatalogConfig woo = %+v err=%v, want PauseMs=1000", cfg, err)
	}
}
