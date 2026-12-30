package hubauth

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type cimdRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cimdRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFindClientCIMDValidatesWithPublicHostCheckURL(t *testing.T) {
	var outboundHits atomic.Int32
	mgr, err := NewManager(Config{
		PublicOrigin: "https://hub.example.com",
		RedirectAllowlist: []string{
			"client.example.com",
			"printer.local",
			"svc.internal",
			"metadata.google.internal",
			"100.64.0.1",
			"hub.example.com",
			"127.0.0.1",
			"10.0.0.1",
		},
		CIMDHTTPClient: &http.Client{
			Transport: cimdRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				outboundHits.Add(1)
				body := `{"client_id":"` + r.URL.String() + `","client_name":"Public Client","redirect_uris":["https://client.example.com/cb"]}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    r,
				}, nil
			}),
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	blocked := []string{
		"https://printer.local/client.json",
		"https://svc.internal/client.json",
		"https://metadata.google.internal/client.json",
		"https://100.64.0.1/client.json",
		"https://hub.example.com/client.json",
		"https://HUB.EXAMPLE.COM./client.json",
		"https://127.0.0.1/client.json",
		"https://10.0.0.1/client.json",
		"https://client.example.com:8443/client.json",
	}
	for _, cid := range blocked {
		if got := mgr.findClient(context.Background(), cid, "https://hub.example.com"); got != nil {
			t.Errorf("findClient(%q) = %+v, want nil", cid, got)
		}
	}
	if hits := outboundHits.Load(); hits != 0 {
		t.Fatalf("expected zero outbound CIMD requests for non-public/self-host URLs, got %d", hits)
	}

	// Valid public HTTPS client_id on port 443 succeeds.
	validID := "https://client.example.com/oauth/client.json"
	got := mgr.findClient(context.Background(), validID, "https://hub.example.com")
	if got == nil || got.ClientID != validID {
		t.Fatalf("expected valid public CIMD client, got %+v", got)
	}
	if hits := outboundHits.Load(); hits != 1 {
		t.Fatalf("expected 1 outbound CIMD request for valid public client, got %d", hits)
	}
}
