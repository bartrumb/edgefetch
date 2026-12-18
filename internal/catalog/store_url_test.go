package catalog

import "testing"

func TestStoreAddressMustBeAPublicHTTPSSite(t *testing.T) {
	for _, bad := range []string{
		"", "not a valid url", "http://shop.example.com", "https://user:pass@shop.example.com", "https://shop.example.com:8443",
		"https://localhost", "https://store.localhost/", "https://store.internal/", "https://127.0.0.1/", "https://[::1]/",
		"https://169.254.169.254/latest/meta-data/", "https://shop.example.com./", `https://shop.example.com\@evil.example.org/`,
		"https://hub.example.net/",
	} {
		if u, ok := IsSafeHTTPSStoreURL(bad, "hub.example.net"); ok {
			t.Errorf("%q was accepted as %s", bad, u)
		}
	}
	u, ok := IsSafeHTTPSStoreURL(" HTTPS://Shop.Example.com:443 ", "hub.example.net")
	if !ok || u.String() != "https://shop.example.com/" {
		t.Errorf("got %v, %v", u, ok)
	}
}
