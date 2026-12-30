package nodecall

import (
	"strings"
	"testing"
)

func TestPlanStorage(t *testing.T) {
	const page, large = `{"requests":[{"id":"a"}],"options":{"includeBody":true}}`, `{"requests":[{"storeLarge":true}],"options":{"includeBody":true}}`
	owner := StorageAsk{UserID: "owner", HasStore: true, HasIndex: true}
	with := func(ask StorageAsk, change func(*StorageAsk)) StorageAsk { change(&ask); return ask }
	member := with(owner, func(a *StorageAsk) { a.UserID, a.IsMember = "gh_7", true })
	for _, tc := range []struct {
		name, body string
		ask        StorageAsk
		kept       string
		policy     string // mode, retention, whose sets, and "+sets" if sets are allowed
	}{
		{"bodies are kept for a while", page, owner, Transient, "r2 transient "},
		{"nothing is asked for", `{"requests":[{"id":"a"}]}`, owner, "", ""},
		{"no storage", page, with(owner, func(a *StorageAsk) { a.HasStore = false }), "", ""},
		{"the call turns it off", `{"requests":[{}],"options":{"includeBody":true,"artifactRetention":"off"}}`, owner, "", ""},
		{"an unknown retention counts as none", `{"requests":[{}],"options":{"includeBody":true,"artifactRetention":"ever"}}`, owner, Transient, "r2 transient "},
		{"the route wins", page, with(owner, func(a *StorageAsk) { a.Retention = Stored }), Stored, "r2 stored "},
		{"a collection keeps its pages", `{"requests":[{}],"options":{"collectionId":"docs"}}`, owner, Stored, "r2 stored "},
		{"kept bodies may be large", page, with(owner, func(a *StorageAsk) { a.KeepsBodies = true }), Transient, "r2 transient +sets"},
		{"a member stores no single bodies", page, member, Transient, ""},
		{"a member stores sets as their own", large, member, Transient, "sets transient gh_7+sets"},
		{"a private scrape keeps a large file for its caller", large, with(owner, func(a *StorageAsk) { a.Retention = KeepNone }), "", "sets transient owner+sets"},
		{"not JSON", `{`, owner, "", ""},
	} {
		plan, refusal := PlanStorage(tc.body, tc.ask)
		got := ""
		if p := plan.Policy; p != nil {
			got = p.Mode + " " + p.Retention + " " + p.SetUserID
			if p.Sets != nil {
				got += "+sets"
			}
		}
		if refusal != nil || plan.Kept != tc.kept || got != tc.policy {
			t.Errorf("%s: kept %q, policy %q, refusal %v", tc.name, plan.Kept, got, refusal)
		}
	}
}

func TestPlanStorageReadsTheCall(t *testing.T) {
	ask := StorageAsk{UserID: "gh_7", IsMember: true, HasStore: true, HasIndex: true, KeepsBodies: true}
	plan, refusal := PlanStorage(`{"big":12345678901234567890,"requests":[{"id":"a","url":"https://example.com/?a=1&b=<2>","kind":"binary"},{"id":"b","formats":["base64"]},{"id":"c"},null],
		"options":{"includeBody":true,"maxInlineBodyBytes":99.5,"collectionId":" docs "}}`, ask)
	if refusal != nil || plan.CollectionKey != "private:gh_7:docs" || plan.MaxInlineBodyBytes != 99 || strings.Join(plan.RawRequests, ",") != "a,b" {
		t.Errorf("plan %+v, refusal %v", plan, refusal)
	}
	for _, kept := range []string{"12345678901234567890", "?a=1&b=<2>", `"storeLarge":true`} {
		if !strings.Contains(plan.Body, kept) {
			t.Errorf("the changed call lost %s: %s", kept, plan.Body)
		}
	}
	if plan, _ := PlanStorage(`{"requests":[{"siteDoc":{}}]}`, StorageAsk{HasStore: true}); !strings.Contains(plan.Body, `"storeLarge":true`) {
		t.Errorf("the source of a document must be stored when it is large, got %q", plan.Body)
	}
	for name, status := range map[string]int{"private:gh_8:docs": 403, "a b": 400} {
		if _, refusal := PlanStorage(`{"requests":[{}],"options":{"collectionId":"`+name+`"}}`, ask); refusal == nil || refusal.Status != status {
			t.Errorf("collection %q: refusal %v, want %d", name, refusal, status)
		}
	}
	// RawUserID, DeferPersist, and TraceSource truncation (64 chars).
	longSrc := strings.Repeat("s", 80)
	plan2, refusal2 := PlanStorage(`{"requests":[{}],"options":{"includeBody":true}}`, StorageAsk{
		RawUserID: "gh:user/9",
		HasStore:  true,
		HasIngest: true,
		Source:    longSrc,
	})
	if refusal2 != nil || plan2.TenantUserID != "gh_user_9_3688de7ce3c89ed7" || !plan2.IsPrivateTenant || !plan2.DeferPersist || len(plan2.TraceSource) != 64 {
		t.Fatalf("unexpected RawUserID/DeferPersist/TraceSource plan: %+v, err=%v", plan2, refusal2)
	}
	planCrawl, _ := PlanStorage(`{"requests":[{}],"options":{"includeBody":true}}`, StorageAsk{
		HasStore: true, HasIngest: true, CrawlID: "crawl_1",
	})
	if planCrawl.TenantUserID != "owner" || planCrawl.IsPrivateTenant || planCrawl.DeferPersist {
		t.Fatalf("crawl with ingest must not defer persist: %+v", planCrawl)
	}
}
