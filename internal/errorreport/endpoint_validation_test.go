package errorreport

import "testing"

func TestEndpointBlocksNonPublicAndValidatesRuntime(t *testing.T) {
	blocked := []string{
		"http://0.0.0.0:8080/v1/dev-errors",
		"http://64:ff9b::10.0.0.1/v1/dev-errors",
		"http://[::ffff:169.254.169.254]/v1/dev-errors",
		"http://[fe80::1%25eth0]/v1/dev-errors",
		"http://metadata.google.internal/v1/dev-errors",
		"http://collector.internal/v1/dev-errors",
		"http://127.1/v1/dev-errors",
	}
	for _, raw := range blocked {
		if got := Endpoint(raw); got != "" {
			t.Errorf("Endpoint(%q) = %q, want empty", raw, got)
		}
	}
	if got := Endpoint("http://127.0.0.1:8787/v1/dev-errors"); got == "" {
		t.Error("Endpoint rejected explicit IPv4 loopback")
	}
	if got := Endpoint("https://telemetry.edgefetch.dev/v1/dev-errors"); got == "" {
		t.Error("Endpoint rejected public telemetry URL")
	}
	st := ResolveState("", "", "1", "http://169.254.169.254/latest", "")
	if st.Endpoint != "" || st.Enabled {
		t.Errorf("ResolveState must fail closed on invalid configured URL, got endpoint=%q enabled=%v", st.Endpoint, st.Enabled)
	}
	rep := Body([]Span{{Name: "edgefetch.fetch", StatusOK: false, Attributes: map[string]any{"http.response.status_code": 502}}}, Sender{Runtime: "invalid-rt"})
	if !stringContains(string(rep), `"runtime":"go"`) {
		t.Errorf("expected invalid runtime clamped to go, got %s", rep)
	}
}

func stringContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
