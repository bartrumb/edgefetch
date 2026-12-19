package hub

import (
	"fmt"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

func TestCatalogSlotsAreGivenBackOnce(t *testing.T) {
	store := newCatalogStore()
	caller := catalog.CatalogTenantInfo{ConcurrencyBucketKey: "alice"}
	release, _ := store.acquire(caller)
	if _, ok := store.acquire(caller); !ok {
		t.Fatal("the second run was refused")
	}
	if _, ok := store.acquire(caller); ok {
		t.Error("a caller got a third run")
	}
	release()
	release()
	if _, ok := store.acquire(caller); !ok {
		t.Error("a free slot was refused")
	}
	if _, ok := store.acquire(caller); ok {
		t.Error("a slot was given back twice")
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
	store.remember(storedTestRun("big", 0, 33<<20))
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
	asked := catalog.CatalogStatusSummary{CatalogID: "cat_new", Origin: testShop}
	if products, _, ok := store.lastComplete("owner", asked); !ok || products != 10 {
		t.Errorf("%d %v", products, ok)
	}
	asked.CatalogID = "cat_owner0"
	if _, _, ok := store.lastComplete("owner", asked); ok {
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
