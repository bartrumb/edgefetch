package extract

import "testing"

func TestIsSafePublicHostname(t *testing.T) {
	for host, want := range map[string]bool{
		"shop.example.com":    true,
		"Shop.Example.com.":   true,
		"my_shop.example.com": true,
		"co.uk":               false,
		"github.io":           false,
		"shop.example.com..":  false,
		"my_shop.local":       false,
		"10.0.0.1":            false,
	} {
		if got := IsSafePublicHostname(host); got != want {
			t.Errorf("IsSafePublicHostname(%q) = %v, want %v", host, got, want)
		}
	}
}
