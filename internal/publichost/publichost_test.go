package publichost

import (
	"net/url"
	"strings"
	"testing"
)

func TestName(t *testing.T) {
	for _, host := range []string{
		"example.com", "EXAMPLE.com.", "a-b.example.co.uk", "my_shop.example.com", "xn--mnchen-3ya.de", "münchen.de",
		"пример.рф", "github.io", "homer.example", "lan.example.com", "nip.io.example.com", strings.Repeat("a", 63) + ".example.com",
	} {
		if !Name(host) {
			t.Errorf("Name(%q) = false, want true", host)
		}
	}
	for _, host := range []string{
		"", ".", "localhost", "intranet", "example", "example.com..", "a..example.com", ".example.com",
		"-a.example.com", "a-.example.com", strings.Repeat("a", 64) + ".example.com", strings.Repeat("a.", 130) + "com",
		// Local networks and metadata services.
		"a.localhost", "localhost.localdomain", "host.localdomain", "printer.local", "home.arpa", "nas.home.arpa", "1.0.0.10.in-addr.arpa",
		"db.internal", "wiki.intranet", "wiki.corp", "nas.lan", "router.home", "x.onion",
		"metadata.goog", "metadata.google.internal", "instance-data.ec2.internal",
		// Names that resolve to the address written in them.
		"nip.io", "10.0.0.1.nip.io", "10-0-0-1.sslip.io", "a.xip.io", "localtest.me", "a.lvh.me", "a.vcap.me", "a.traefik.me",
		"make-127.0.0.1-rebind.1u.ms", "a.rebind.network",
		// Addresses in every notation.
		"8.8.8.8", "127.0.0.1", "127.1", "0177.0.0.1", "0x7f.0.0.1", "0x7f.1", "a.0x7f000001", "::1", "[::1]", "2606:4700:4700::1111",
		// Characters that have no place in a name, or that DNS would replace.
		"a b.com", "a\nb.com", "a%2e.com", "a/b.com", `a\b.com`, "a@b.com", "a:80.com", "a\u200bb.com", "a\ufe0fb.com", "１２７.0.0.1",
		"ｌocalhost.com", "example。com", "example．com", "a.ⓛan", "\xff.com",
	} {
		if Name(host) {
			t.Errorf("Name(%q) = true, want false", host)
		}
	}
}

func TestAddress(t *testing.T) {
	for _, c := range []struct {
		host            string
		public, address bool
	}{
		{"8.8.8.8", true, true},
		{"[2606:4700:4700::1111]", true, true},
		{"::ffff:8.8.8.8", true, true},
		{"::ffff:127.0.0.1", false, true},
		{"::ffff:7f00:1", false, true},
		{"64:ff9b::7f00:1", false, true},
		{"fe80::1%eth0", false, true},
		{"169.254.169.254", false, true},
		{"100.64.0.1", false, true},
		{"203.0.113.7", false, true},
		{"2130706433", false, true},
		{"0x7f000001", false, true},
		{"127.1", false, true},
		{"999.1.1.1", false, true},
		{"not:an:address", false, true},
		{"", false, false},
		{"0x", false, false},
		{"example.com", false, false},
		{"face.example", false, false},
	} {
		if public, address := Address(c.host); public != c.public || address != c.address {
			t.Errorf("Address(%q) = %v, %v, want %v, %v", c.host, public, address, c.public, c.address)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.com/a":       "",
		"HTTPS://example.com:443/":    "",
		"http://example.com/":         Scheme,
		"https://user@example.com/":   Credentials,
		"https://example.com:8443/":   Port,
		"https://8.8.8.8/":            IPLiteral,
		"https://[::1]/":              NotPublic,
		"https://127.1/":              NotPublic,
		"https://nas.lan/":            NotPublic,
		"https://Hub.example.com./v1": NotPublic,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		reason, message := CheckURL(u, "hub.example.com")
		if reason != want || (reason == "") != (message == "") {
			t.Errorf("CheckURL(%q) = %q, %q, want reason %q", raw, reason, message, want)
		}
	}
}
