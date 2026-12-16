package mcpfed

import "testing"

func TestStoredHubSecretsRoundTrip(t *testing.T) {
	m := StoredHubSecrets{
		"CAPTCHA_TWOCAPTCHA_API_KEY": {Sealed: "hs1.abc", Fingerprint: "deadbeef", UpdatedAt: 123, UpdatedBy: "owner"},
		"CAPTCHA_CAPSOLVER_API_KEY":  {Sealed: "hs1.def", Fingerprint: "cafebabe", UpdatedAt: 124, UpdatedBy: "owner"},
	}
	back := ParseStoredHubSecrets(m.Marshal())
	if back["CAPTCHA_TWOCAPTCHA_API_KEY"].Fingerprint != "deadbeef" || back["CAPTCHA_CAPSOLVER_API_KEY"].Fingerprint != "cafebabe" {
		t.Fatalf("round trip mismatch: %+v", back)
	}
	if v, ok := back.SealedValue("CAPTCHA_TWOCAPTCHA_API_KEY"); !ok || v != "hs1.abc" {
		t.Fatalf("SealedValue mismatch: %q %v", v, ok)
	}
	if _, ok := back.SealedValue("NOPE"); ok {
		t.Fatal("expected missing SealedValue")
	}
	metas := back.OverrideMetas()
	if len(metas) != 2 {
		t.Fatalf("expected 2 override metas, got %+v", metas)
	}
	if metas[0].Name > metas[1].Name {
		t.Fatalf("OverrideMetas must be sorted by name: %+v", metas)
	}
	var empty StoredHubSecrets
	if empty.Marshal() != "" {
		t.Fatal("empty map should marshal to empty string")
	}
	if got := ParseStoredHubSecrets("{not json"); len(got) != 0 {
		t.Fatalf("malformed input should fail open, got %+v", got)
	}
	if got := ParseStoredHubSecrets(""); len(got) != 0 {
		t.Fatalf("empty input should yield empty map, got %+v", got)
	}
}
