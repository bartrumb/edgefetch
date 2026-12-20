package publichost

import (
	"net/netip"
	"strings"
	"testing"
)

func TestRateLimitKey(t *testing.T) {
	for raw, want := range map[string]string{
		"127.0.0.1":                              "127.0.0.1",
		"127.0.0.2":                              "127.0.0.2",
		"192.0.2.5":                              "192.0.2.5",
		"192.0.2.5:12345":                        "192.0.2.5",
		"::ffff:192.0.2.9":                       "192.0.2.9",
		"::ffff:c000:0201":                       "192.0.2.1",
		"::1":                                    "::1",
		"[::1]:8080":                             "::1",
		"0:0:0:0:0:0:0:1":                        "::1",
		"::":                                     "::",
		"2001:db8:1:2::5%eth0":                   "2001:db8:1:2::",
		"[2001:db8:1:2::9]:8443":                 "2001:db8:1:2::",
		"2001:db8:abcd:1234:9999:8888:7777:6666": "2001:db8:abcd:1234::",
		"2001:db8::192.0.2.1":                    "2001:db8::",
	} {
		addr, ok := ClientAddr(raw)
		got := RateLimitKey(addr)
		if !ok || got != want {
			t.Errorf("%q: got %q, %v, want %q", raw, got, ok, want)
		}
		if _, err := netip.ParseAddr(got); err != nil {
			t.Errorf("RateLimitKey(%q) = %q is not a valid netip.Addr: %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "not-an-ip", "256.0.0.1", "1:2:3", "2001::db8::1", "1:2:3:4:5:6:7:8:9", "::ffff:192.0.2.999", "1.2.3.4, 5.6.7.8"} {
		if addr, ok := ClientAddr(raw); ok {
			t.Errorf("%q read as %v", raw, addr)
		}
	}
}

func TestClientRateLimitKey(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                       "local",
		"   ":                                    "local",
		", 1.2.3.4":                              "local",
		"::1":                                    "127.0.0.1",
		"[::1]:8080":                             "127.0.0.1",
		"0:0:0:0:0:0:0:1":                        "127.0.0.1",
		"127.0.0.1":                              "127.0.0.1",
		"127.0.0.2":                              "127.0.0.2",
		"1.2.3.4:8080, 5.6.7.8":                  "1.2.3.4",
		"192.0.2.5:12345":                        "192.0.2.5",
		"::ffff:198.51.100.42":                   "198.51.100.42",
		"::ffff:c000:0201":                       "192.0.2.1",
		"2001:db8:abcd:1234:9999:8888:7777:6666": "2001:0db8:abcd:1234::/64",
		"2001:db8:1:2::5%eth0":                   "2001:0db8:0001:0002::/64",
		"[2001:db8:1:2::9]:8443":                 "2001:0db8:0001:0002::/64",
		"2001:db8::192.0.2.1":                    "2001:0db8:0000:0000::/64",
		"FE80::1":                                "fe80:0000:0000:0000::/64",
		"not-an-ip":                              "not-an-ip",
		"256.0.0.1":                              "256.0.0.1",
		"256.0.0.1:8080":                         "256.0.0.1",
		"::ffff:192.0.2.999":                     "::ffff:192.0.2.999",
		"2001:db8::999.0.2.1":                    "2001:db8::999.0.2.1",
		"2001::1::2":                             "2001::1::2",
		"1:2:3:4:5:6:7":                          "1:2:3:4:5:6:7",
		"1:2:3:4:5:6:7:8:9":                      "1:2:3:4:5:6:7:8:9",
		"not:an:ip:zzz":                          "not:an:ip:zzz",
		strings.Repeat("A", 80):                  strings.Repeat("a", 45),
	} {
		if got := ClientRateLimitKey(raw); got != want {
			t.Errorf("ClientRateLimitKey(%q) = %q, want %q", raw, got, want)
		}
	}
}
