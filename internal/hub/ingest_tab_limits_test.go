package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

func TestIngestTabCountsARequestBeforeItRendersThePage(t *testing.T) {
	rte := newRouteTestEnv(t, http.DefaultClient)
	member := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "gh_2", Role: "member", Scopes: []string{"crawl:fetch"}}
	limit := hubrules.CallerConcurrencyLimits().MaxIngestTabsPerMinute
	for i := range limit {
		// Nothing is left of this page after rendering, so only the order of the checks decides what it costs.
		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{"url": "https://example.com/a", "html": "<p> </p>"}, nil, member)
		if rec.Code != http.StatusBadRequest || body["error"] != "empty_content" {
			t.Fatalf("request %d: %d %v, want 400 empty_content", i, rec.Code, body)
		}
	}
	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{"url": "https://example.com/a", "html": "<p> </p>"}, nil, member)
	if rec.Code != http.StatusTooManyRequests || body["error"] != "user_quota_exceeded" || rec.Header().Get("Retry-After") == "" {
		t.Errorf("request over the limit: %d %v, want 429 user_quota_exceeded with Retry-After", rec.Code, body)
	}
	// A request that names no usable page is refused before it counts.
	other := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "gh_3", Role: "member", Scopes: []string{"crawl:fetch"}}
	for i := range limit + 5 {
		if rec, body := doJSONReq(t, rte.handler, "POST", "/v1/ingest-tab", map[string]any{"url": "javascript:alert(1)", "markdown": "hi"}, nil, other); rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d with an unusable URL: %d %v, want 400", i, rec.Code, body)
		}
	}
}

func TestCollectionsKeptInMemoryShareOneMemberQuota(t *testing.T) {
	rte := newRouteTestEnv(t, http.DefaultClient)
	h := rte.handler
	if h.deps.IngestCollectionPage != nil {
		t.Skip("this hub has a collection index; its quota is tested in hubstore")
	}
	limits := hubrules.CallerConcurrencyLimits()
	page := strings.Repeat("word ", 1024*1024/5) // counts as about 1024 passages
	perPage := max(1, (len(page)+1023)/1024)
	stored := 0
	for i := range 2 * limits.MaxMemberSearchChunks / perPage {
		doc := CollectionDocInput{CollectionID: fmt.Sprintf("c%d", i%3), OwnerID: "gh_2", URL: fmt.Sprintf("https://example.com/p/%d", i), Markdown: page}
		if h.ingestCollectionDoc(t.Context(), doc) == 0 {
			break
		}
		stored += perPage
	}
	if stored > limits.MaxMemberSearchChunks || stored+perPage <= limits.MaxMemberSearchChunks {
		t.Fatalf("the member stored %d passages in three collections, limit %d", stored, limits.MaxMemberSearchChunks)
	}
	if h.checkMemberSearchQuota("gh_2", "another", page) {
		t.Error("a new collection of the full member has room")
	}
	if !h.checkMemberSearchQuota("gh_3", "c0", page) {
		t.Error("another member has no room")
	}
	if h.ingestCollectionDoc(t.Context(), CollectionDocInput{CollectionID: "c0", OwnerID: "gh_2", URL: "https://example.com/p/0", Markdown: page}) == 0 {
		t.Error("a page the member already stored could not be stored again")
	}
}
