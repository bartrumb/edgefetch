package hub

import (
	"fmt"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

func TestCatalogSlotsKeepRoomForTheOwner(t *testing.T) {
	store := newCatalogStore()
	member := func(i int) catalog.CatalogTenantInfo {
		return catalog.CatalogTenantInfo{ConcurrencyBucketKey: fmt.Sprint("member", i)}
	}
	var releases []func()
	for i := range maxActiveForMembers {
		release, ok := store.acquire(member(i / maxActivePerCaller))
		if !ok {
			t.Fatalf("run %d was refused", i)
		}
		releases = append(releases, release)
	}
	if _, ok := store.acquire(member(99)); ok {
		t.Error("members took the owner's room")
	}
	owner := catalog.CatalogTenantInfo{ConcurrencyBucketKey: "owner", IsOwner: true}
	if _, ok := store.acquire(owner); !ok {
		t.Error("the owner was refused")
	}
	releases[0]()
	releases[0]() // counts once
	if _, ok := store.acquire(member(0)); !ok {
		t.Error("a free slot was refused")
	}
	if _, ok := store.acquire(member(1)); ok {
		t.Error("a caller got a third run")
	}
}

func storedTestRun(user string, n, bytes int) storedCatalogRun {
	return storedCatalogRun{UserID: user, Bytes: bytes, Records: []catalog.CatalogRecord{{ProductID: "1"}}, Summary: catalog.CatalogStatusSummary{
		CatalogID: fmt.Sprint("cat_", user, n), Origin: testShop, Status: catalog.StatusComplete, Products: 1,
	}}
}

// A run is kept with its products or not at all, and one user's runs do not push out another's.
func TestCatalogStoreForgetsWholeRuns(t *testing.T) {
	store := newCatalogStore()
	store.remember(storedTestRun("alice", 0, 1<<20))
	for i := range 40 {
		store.remember(storedTestRun("bob", i, 3<<20))
	}
	if runs, bytes := store.heldBy("bob"); runs != 2 || bytes != 6<<20 {
		t.Errorf("bob has %d runs of %d bytes", runs, bytes)
	}
	for i := range 40 {
		if run, ok := store.find(fmt.Sprint("cat_bob", i), "bob"); ok != (i >= 38) || (ok && len(run.Records) != 1) {
			t.Errorf("run %d: %v %+v", i, ok, run)
		}
	}
	if _, ok := store.find("cat_alice0", "alice"); !ok {
		t.Error("bob pushed out alice's run")
	}
	if _, ok := store.find("cat_alice0", "bob"); ok {
		t.Error("bob reads alice's run")
	}
	for i := range 6 { // together over the limit for all
		store.remember(storedTestRun(fmt.Sprint("user", i), 0, 7<<20))
	}
	total := 0
	for _, r := range store.runs {
		total += r.size()
	}
	if total > maxCatalogBytes {
		t.Errorf("%d bytes kept", total)
	}
	store.remember(storedTestRun("big", 0, maxCatalogBytes+1))
	if _, ok := store.find("cat_big0", "big"); !ok || len(store.runs) != 1 {
		t.Errorf("the newest run stays, whatever its size: %v, %d runs", ok, len(store.runs))
	}
}

func TestCatalogBaselineIsTheLastTrustedRun(t *testing.T) {
	store := newCatalogStore()
	for i, change := range []func(*catalog.CatalogStatusSummary){
		func(s *catalog.CatalogStatusSummary) { s.Products = 10 },
		func(s *catalog.CatalogStatusSummary) { s.Products, s.Warning = 3, "shrink" },
		func(s *catalog.CatalogStatusSummary) { s.Products, s.Status = 4, catalog.StatusPartial },
		func(s *catalog.CatalogStatusSummary) { s.Products, s.Visibility = 5, "private" },
		func(s *catalog.CatalogStatusSummary) { s.Products, s.Collection = 6, "shoes" },
	} {
		run := storedTestRun("owner", i, 1)
		change(&run.Summary)
		store.remember(run)
	}
	if products, _, ok := store.lastComplete("owner", testShop, "", "cat_new", false); !ok || products != 10 {
		t.Errorf("%d %v", products, ok)
	}
	if _, _, ok := store.lastComplete("owner", testShop, "", "cat_owner0", false); ok {
		t.Error("a run was compared with itself")
	}
}

func TestCatalogStoreRemembersCurrencies(t *testing.T) {
	store, now := newCatalogStore(), time.Now()
	store.setCurrency(testShop, "GBP", 10*time.Minute, now)
	if cur, ok := store.currencyOf(testShop, now.Add(5*time.Minute)); !ok || cur != "GBP" {
		t.Errorf("%q %v", cur, ok)
	}
	if _, ok := store.currencyOf(testShop, now.Add(15*time.Minute)); ok {
		t.Error("an old currency is still used")
	}
}
