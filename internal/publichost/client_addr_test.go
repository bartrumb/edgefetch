package publichost

import "testing"

func TestRateLimitKey(t *testing.T) {
	for raw, want := range map[string]string{
		"192.0.2.5":               "192.0.2.5",
		"192.0.2.5:12345":         "192.0.2.5",
		"::ffff:192.0.2.9":        "192.0.2.9",
		"::ffff:c000:0201":        "192.0.2.1",
		"[::1]:8080":              "::1",
		"0:0:0:0:0:0:0:1":         "::1",
		"2001:db8:1:2::5%eth0":    "2001:db8:1:2::",
		"[2001:db8:1:2::9]:8443":  "2001:db8:1:2::",
		"2001:db8:1:2:9999:8:7:6": "2001:db8:1:2::",
		"2001:db8::192.0.2.1":     "2001:db8::",
	} {
		addr, ok := ClientAddr(raw)
		if !ok || RateLimitKey(addr) != want {
			t.Errorf("%q: got %q, %v, want %q", raw, RateLimitKey(addr), ok, want)
		}
	}
	for _, raw := range []string{"", "not-an-ip", "256.0.0.1", "1:2:3", "2001::db8::1", "1:2:3:4:5:6:7:8:9", "::ffff:192.0.2.999", "1.2.3.4, 5.6.7.8"} {
		if addr, ok := ClientAddr(raw); ok {
			t.Errorf("%q read as %v", raw, addr)
		}
	}
}
