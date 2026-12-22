package hubrules

import (
	"reflect"
	"testing"
)

func TestCallerConcurrencyLimitsAndRouteScopes(t *testing.T) {
	cfg := CallerConcurrencyLimits()
	if cfg.Scrape.Max != 16 || cfg.Interact.Max != 4 || cfg.Map.Max != 4 || cfg.Extract.Max != 4 || cfg.ExtractURL.Max != 16 {
		t.Fatalf("unexpected concurrency limits: %+v", cfg)
	}
	if cfg.MaxExtractURLs != 20 || cfg.MaxMemberJobsPerMinute != 20 || cfg.MemberJobWindowMs != 60_000 {
		t.Fatalf("unexpected rate/url limits: %+v", cfg)
	}
	if cfg.ExtractRefusal != "Per-user concurrent extract limit (4 requests / 16 URLs) exceeded." {
		t.Fatalf("ExtractRefusal = %q", cfg.ExtractRefusal)
	}
	if !reflect.DeepEqual(RouteScopes["connector"], []string{"crawl:read", "crawl:fetch", "mcp:call"}) {
		t.Fatalf("RouteScopes[connector] = %#v", RouteScopes["connector"])
	}
}

func TestExtractSlotCost(t *testing.T) {
	if take, cost := ExtractSlotCost(nil); take || cost != 0 {
		t.Fatalf("nil urls: got (%v, %d), want (false, 0)", take, cost)
	}
	tooMany := make([]any, 21)
	for i := range tooMany {
		tooMany[i] = "https://example.com"
	}
	if take, cost := ExtractSlotCost(tooMany); take || cost != 0 {
		t.Fatalf("21 urls: got (%v, %d), want (false, 0)", take, cost)
	}
	take, cost := ExtractSlotCost([]any{" https://a.example ", "https://a.example", "https://b.example"})
	if !take || cost != 2 {
		t.Fatalf("deduped urls: got (%v, %d), want (true, 2)", take, cost)
	}
	take, cost = ExtractSlotCost([]any{"   ", 42, nil})
	if !take || cost != 3 {
		t.Fatalf("non-string fallback: got (%v, %d), want (true, 3)", take, cost)
	}
}

func TestIsMemberCallerAndPayloadTooLargeMessage(t *testing.T) {
	if IsMemberCaller(TokenOwner, "owner") {
		t.Fatal("owner should not be member")
	}
	if IsMemberCaller("u1", "owner") {
		t.Fatal("role=owner should not be member")
	}
	if !IsMemberCaller("u1", "member") {
		t.Fatal("role=member must be member")
	}
	if !IsMemberCaller("u1", "") {
		t.Fatal("non-owner user with empty role must be member")
	}
	if IsMemberCaller(TokenOwner, "") {
		t.Fatal("TokenOwner with empty role should not be member")
	}

	if got := PayloadTooLargeMessage(1 << 20); got != "The body may have at most 1 MiB." {
		t.Fatalf("1 MiB message = %q", got)
	}
	if got := PayloadTooLargeMessage(256 << 10); got != "The body may have at most 256 KiB." {
		t.Fatalf("256 KiB message = %q", got)
	}
}

func TestReadInfoQuery(t *testing.T) {
	if d := ReadInfoQuery("hosts", "member", true, nil, "50"); !d.OK || !d.Empty {
		t.Fatalf("hosts member = %+v, want ok+empty", d)
	}
	if d := ReadInfoQuery("hosts", "owner", true, nil, "9999"); !d.OK || d.Empty || d.Limit != 500 {
		t.Fatalf("hosts owner clamp = %+v, want limit=500", d)
	}
	if d := ReadInfoQuery("search_spend", "member", true, "7", nil); d.OK || d.Status != 403 || d.Code != "owner_only" {
		t.Fatalf("search_spend member = %+v", d)
	}
	if d := ReadInfoQuery("search_spend", "owner", false, "7", nil); d.OK || d.Status != 503 || d.Code != "meta_not_bound" {
		t.Fatalf("search_spend no meta = %+v", d)
	}
	if d := ReadInfoQuery("search_spend", "owner", true, "999", nil); !d.OK || d.Days != 400 {
		t.Fatalf("search_spend owner clamp = %+v, want days=400", d)
	}
}
