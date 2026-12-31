package publichost

import (
	"net/netip"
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
		"https://example.com/a":          "",
		"HTTPS://example.com:443/":       "",
		"http://example.com/":            Scheme,
		"https://user@example.com/":      Credentials,
		"https://example.com:8443/":      Port,
		"https://8.8.8.8/":               IPLiteral,
		"https://[::1]/":                 NotPublic,
		"https://127.1/":                 NotPublic,
		"https://nas.lan/":               NotPublic,
		"https://Hub.example.com./v1":    NotPublic,
		"https://sub.hub.example.com/v1": NotPublic,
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

func TestIsCloudMetadataAddr(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.170.2",
		"100.100.100.200",
		"168.63.129.16",
		"::ffff:169.254.169.254",
		"::ffff:100.100.100.200",
		"::ffff:168.63.129.16",
		"64:ff9b::169.254.169.254",
		"64:ff9b::a9fe:a9fe",
		"64:ff9b::6464:64c8",
		"64:ff9b::a83f:8110",
		"64:ff9b:1::169.254.169.254",
		"64:ff9b:1:a9fe:00a9:fe00::1",
		"2002:a9fe:a9fe::1",
		"2002:6464:64c8::1",
		"2002:a83f:8110::1",
		"::169.254.169.254",
		"::a9fe:a9fe",
		"::ffff:0:169.254.169.254",
		"0:0:0:0:ffff:0:a9fe:a9fe",
		"fd00:ec2::254",
		"fd00:ec2::23",
		"fd20:ce::254",
		"fe80::a9fe:a9fe",
		"fe80::a9fe:a9fe%eth0",
	}
	for _, s := range blocked {
		a := netip.MustParseAddr(s)
		if !IsCloudMetadataAddr(a) {
			t.Errorf("IsCloudMetadataAddr(%q) = false, want true", s)
		}
		if PublicAddr(a) {
			t.Errorf("PublicAddr(%q) = true, want false", s)
		}
	}

	allowed := []string{
		"127.0.0.1",
		"10.0.0.1",
		"192.168.1.10",
		"100.64.0.1",
		"8.8.8.8",
		"::1",
		"::",
		"fd12:3456::1",
		"fe80::1",
		"2606:4700:4700::1111",
		"64:ff9b::8.8.8.8",
		"2002:0808:0808::1",
		"::ffff:10.0.0.1",
	}
	for _, s := range allowed {
		a := netip.MustParseAddr(s)
		if IsCloudMetadataAddr(a) {
			t.Errorf("IsCloudMetadataAddr(%q) = true, want false", s)
		}
	}
	if IsCloudMetadataAddr(netip.Addr{}) {
		t.Error("IsCloudMetadataAddr(invalid) = true, want false")
	}
}

func TestIsCloudMetadataHost(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"[::ffff:169.254.169.254]",
		"[64:ff9b::169.254.169.254]",
		"[2002:a9fe:a9fe::1]",
		"[fd00:ec2::254]",
		"[fe80::a9fe:a9fe]",
		"2852039166",
		"0xa9fea9fe",
		"0251.0376.0251.0376",
		"169.254.43518",
		"metadata.google.internal",
		"METADATA.GOOGLE.INTERNAL.",
		"v1.metadata.google.internal",
		"metadata.goog",
		"sub.metadata.goog.",
		"instance-data",
		"instance-data.ec2.internal",
		"metadata.tencentyun.com",
		"metadata.azure.internal",
	}
	for _, h := range blocked {
		if !IsCloudMetadataHost(h) {
			t.Errorf("IsCloudMetadataHost(%q) = false, want true", h)
		}
	}

	allowed := []string{
		"",
		"example.com",
		"10.0.0.5",
		"127.0.0.1",
		"localhost",
		"printer.local",
		"metadata.example.com",
		"not-instance-data",
	}
	for _, h := range allowed {
		if IsCloudMetadataHost(h) {
			t.Errorf("IsCloudMetadataHost(%q) = true, want false", h)
		}
	}
}

func TestAddressClass(t *testing.T) {
	cases := []struct {
		host, self, want string
	}{
		{"127.0.0.1", "", "loopback"},
		{"[::1]", "", "loopback"},
		{"localhost", "", "loopback"},
		{"sub.localhost.", "", "loopback"},
		{"127.1", "", "loopback"},
		{"10.0.0.5", "", "private"},
		{"192.168.1.1", "", "private"},
		{"[fc00::1]", "", "private"},
		{"169.254.169.254", "", "link_local"},
		{"[fe80::1]", "", "link_local"},
		{"168.63.129.16", "", "link_local"},
		{"[fd00:ec2::254]", "", "link_local"},
		{"metadata.google.internal", "", "link_local"},
		{"100.64.0.1", "", "cgnat"},
		{"0.0.0.0", "", "unspecified"},
		{"::", "", "unspecified"},
		{"224.0.0.1", "", "multicast"},
		{"[ff02::1]", "", "multicast"},
		{"hub.example.com", "hub.example.com", "self"},
		{"HUB.EXAMPLE.COM.", "hub.example.com", "self"},
		{"sub.hub.example.com", "hub.example.com", "self"},
		{"printer.local", "", "non_public"},
		{"db.internal", "", "non_public"},
		{"203.0.113.7", "", "non_public"},
		{"2606:4700:4700::1111%eth0", "", "non_public"},
		{"[2606:4700:4700::1111%eth0]", "", "non_public"},
		{"fe80::1%eth0", "", "link_local"},
		{"[::1%eth0]", "", "loopback"},
		{"2606:4700:4700::1111", "", ""},
		{"example.com", "hub.example.com", ""},
		{"8.8.8.8", "", ""},
	}
	for _, tc := range cases {
		got := AddressClass(tc.host, tc.self)
		if got != tc.want {
			t.Errorf("AddressClass(%q, %q) = %q, want %q", tc.host, tc.self, got, tc.want)
		}
		if strings.ContainsAny(got, "0123456789") {
			t.Errorf("AddressClass(%q, %q) leaked digits: %q", tc.host, tc.self, got)
		}
	}
}

func TestParseAddrOrLegacy(t *testing.T) {
	valid := map[string]string{
		"127.0.0.1":          "127.0.0.1",
		"127.1":              "127.0.0.1",
		"0x7f000001":         "127.0.0.1",
		"0x7F.0.0.1":         "127.0.0.1",
		"0177.0.0.1":         "127.0.0.1",
		"2130706433":         "127.0.0.1",
		"[::ffff:127.0.0.1]": "127.0.0.1",
		"[::1]":              "::1",
		"fe80::1%eth0":       "fe80::1",
	}
	for raw, want := range valid {
		ip, ok := ParseAddrOrLegacy(raw)
		if !ok || ip.String() != want {
			t.Errorf("ParseAddrOrLegacy(%q) = (%v, %v), want (%s, true)", raw, ip, ok, want)
		}
	}
	for _, bad := range []string{"", "example.com", "localhost", "999.999.999.999", "127.0.0.1:1080"} {
		if ip, ok := ParseAddrOrLegacy(bad); ok {
			t.Errorf("ParseAddrOrLegacy(%q) = (%v, true), want false", bad, ip)
		}
	}
}
