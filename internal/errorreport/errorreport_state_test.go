package errorreport

import "testing"

func TestResolveStatePrecedenceAndEndpoint(t *testing.T) {
	cases := []struct {
		name      string
		dnt       string
		setting   string
		env       string
		url       string
		endpoint  string
		wantEn    bool
		wantSrc   string
		wantDNT   bool
		wantEndpt string
	}{
		{"default off", "", "", "", "", "", false, "default_off", false, DefaultURL},
		{"dnt beats admin opt-in", "1", "true", "true", "https://custom.example/err", "", false, "do_not_track", true, "https://custom.example/err"},
		{"admin opt-in beats env", "0", "on", "false", "", "https://ep.example/v1", true, "admin_opt_in", false, "https://ep.example/v1"},
		{"admin opt-out beats env", "false", "off", "true", "", "", false, "admin_opt_out", false, DefaultURL},
		{"env enables", "", "", "yes", "", "", true, "env", false, DefaultURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveState(tc.dnt, tc.setting, tc.env, tc.url, tc.endpoint)
			if got.Enabled != tc.wantEn || got.Source != tc.wantSrc || got.DoNotTrack != tc.wantDNT || got.Endpoint != tc.wantEndpt {
				t.Fatalf("ResolveState() = %+v, want enabled=%v source=%q dnt=%v endpoint=%q", got, tc.wantEn, tc.wantSrc, tc.wantDNT, tc.wantEndpt)
			}
		})
	}
}
