package crawl

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// The hub forwards raw POST /fetch bodies unchecked, so this is where their addresses are refused.
func TestCallsToPrivateAddressesAreRefused(t *testing.T) {
	for _, target := range []string{
		"", "ftp://example.com/", "http://example.com/", "https://127.0.0.1/", "https://[::1]/", "https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/", "https://localhost/", "https://user:pass@example.com/", "https://example.com:8443/",
	} {
		ok := Request{ID: "ok", URL: "https://example.com/", Kind: classify.KindPage}
		page := Request{ID: "1", URL: target, Kind: classify.KindPage}
		navigate := Request{ID: "1", URL: "https://example.com/", Kind: classify.KindRender, Interact: &InteractSpec{
			Actions: []browser.InteractAction{{Type: "click"}, {Type: " Navigate ", URL: target}},
		}}
		resumed := navigate
		resumed.URL = ""
		resumed.Interact = &InteractSpec{SessionID: "s1", Actions: navigate.Interact.Actions}
		for name, req := range map[string]Request{"page": page, "navigate": navigate, "resumed session": resumed} {
			if code, _, valid := ValidateCall(FetchCall{Requests: []Request{ok, req}}, PublicHTTPS); valid || code != "bad_url" {
				t.Errorf("%s to %q: code %q, valid %v; want bad_url", name, target, code, valid)
			}
		}
	}
}
