package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestKeptSessionsOfOneUserShareAQuotaKeyAcrossGrants(t *testing.T) {
	var opened []crawl.InteractSpec
	h := NewRouteHandler(RouteDeps{
		HasBrowserCapability: func() bool { return true },
		SessionSecret:        "test_session_secret_0123456789abcdef",
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			rq := call.Requests[0]
			if rq.Interact != nil && !rq.Interact.CloseSession {
				opened = append(opened, *rq.Interact)
			}
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, SessionID: "bsid_" + rq.ID,
				Body: "<html><body>ok</body></html>",
			}}}, "agent:site-1", 200, nil
		},
	})
	for _, grant := range []string{"grant_a", "grant_b"} {
		ctx := WithPrincipal(context.Background(), AuthPrincipal{
			Authenticated: true, Kind: "oauth", UserID: "gh_7", ClientID: "client_" + grant, GrantID: grant, Scopes: []string{"crawl:fetch"},
		})
		if _, _, status := h.ExecuteInteract(ctx, map[string]any{"url": "https://example.com/", "keepSession": true}, nil, "gh_7"); status != http.StatusOK {
			t.Fatalf("interact with %s: %d", grant, status)
		}
	}
	if len(opened) != 2 {
		t.Fatalf("want two opened sessions, got %d", len(opened))
	}
	if opened[0].QuotaKey != "gh_7" || opened[1].QuotaKey != "gh_7" {
		t.Fatalf("the node must count both sessions for the same user: %q, %q", opened[0].QuotaKey, opened[1].QuotaKey)
	}
	if opened[0].OwnerKey == opened[1].OwnerKey {
		t.Fatalf("each grant must still have its own key for resuming a session: %q", opened[0].OwnerKey)
	}
}
