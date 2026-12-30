package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestGetMCPDirectoryPulseMCPRequestsHTMLFirst(t *testing.T) {
	var got crawl.Request
	h := NewRouteHandler(RouteDeps{
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			if len(call.Requests) > 0 {
				got = call.Requests[0]
			}
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          "mcp-dir-html",
					URL:         call.Requests[0].URL,
					Status:      http.StatusOK,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/html; charset=utf-8",
					Body:        `<a href="/servers/prisma-postgres"><h3>Prisma Postgres</h3><p>prisma.io</p><p>Integrates with Prisma Postgres.</p></a>`,
				}},
			}, "node-1", http.StatusOK, nil
		},
	})

	body, status, err := h.getMCPDirectory(context.Background(), mcpfed.PulseMCPWebDirectoryURL+"?q=postgres", map[string]string{"accept": "text/html"})
	if err != nil || status != http.StatusOK {
		t.Fatalf("getMCPDirectory failed: status=%d err=%v body=%q", status, err, body)
	}
	if got.Accept != classify.DefaultHTMLFirstAccept {
		t.Fatalf("Accept = %q, want %q (so AcceptFor does not downgrade to markdown-first)", got.Accept, classify.DefaultHTMLFirstAccept)
	}
	if got.PreferLlmsMarkdown == nil || *got.PreferLlmsMarkdown {
		t.Fatalf("PreferLlmsMarkdown = %v, want false", got.PreferLlmsMarkdown)
	}
	entries, perr := mcpfed.ParsePulseMCPRegistryPayload(body, "")
	if perr != nil || len(entries) != 1 || entries[0].Title != "Prisma Postgres" || entries[0].Description != "Integrates with Prisma Postgres." {
		t.Fatalf("unexpected parsed PulseMCP entries: err=%v entries=%+v", perr, entries)
	}
}
