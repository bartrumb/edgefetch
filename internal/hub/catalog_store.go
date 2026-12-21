package hub

import (
	"slices"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

const maxCatalogShopCurrencies = 256

// storedCatalogRun is one run that catalogStore keeps.
type storedCatalogRun struct {
	UserID  string
	Summary catalog.CatalogStatusSummary
	Hashes  *catalog.SnapshotHashBundle // nil until the run has ended
	Records []catalog.CatalogRecord     // nil until the run has ended
	Bytes   int                         // the size of Records
}

func (r *storedCatalogRun) size() int { return r.Bytes + catalog.ApproxHashBundleBytes(r.Hashes) }

// catalogStore keeps catalog runs in memory, and limits how many run at once.
type catalogStore struct {
	mu         sync.Mutex
	runs       []*storedCatalogRun // oldest first
	active     []catalog.ActiveRun
	currencies map[string]shopCurrency
}

type shopCurrency struct {
	currency  string
	expiresAt time.Time
}

// newCatalogStore returns an empty store.
func newCatalogStore() *catalogStore {
	return &catalogStore{currencies: make(map[string]shopCurrency)}
}

// acquire admits a run, or reports false when too many are active.
func (s *catalogStore) acquire(tenant catalog.CatalogTenantInfo) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := catalog.ActiveRun{Bucket: tenant.ConcurrencyBucketKey, IsOwner: tenant.IsOwner}
	if !catalog.HasRoom(s.active, run) {
		return nil, false
	}
	s.active = append(s.active, run)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			i := slices.Index(s.active, run)
			s.active = slices.Delete(s.active, i, i+1)
		})
	}, true
}

// remember keeps a run, or its newer state, and forgets old runs when there is no room.
func (s *catalogStore) remember(entry storedCatalogRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = slices.DeleteFunc(s.runs, func(r *storedCatalogRun) bool { return r.Summary.CatalogID == entry.Summary.CatalogID })
	s.runs = append(s.runs, &entry)
	held := make([]catalog.HeldRun, len(s.runs))
	for i, r := range s.runs {
		held[i] = catalog.HeldRun{UserID: r.UserID, Size: r.size()}
	}
	for _, i := range catalog.RunsToForget(held) {
		s.runs[i] = nil
	}
	s.runs = slices.DeleteFunc(s.runs, func(r *storedCatalogRun) bool { return r == nil })
}

// find finds one of the user's runs.
func (s *catalogStore) find(catalogID, ownerKey string) (*storedCatalogRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.Summary.CatalogID == catalogID && r.UserID == ownerKey {
			found := *r
			return &found, true
		}
	}
	return nil, false
}

// lastComplete returns the product count and hashes of the run that a run of this user is compared with.
func (s *catalogStore) lastComplete(userID string, run catalog.CatalogStatusSummary) (int, *catalog.SnapshotHashBundle, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range slices.Backward(s.runs) {
		if r.UserID == userID && r.Summary.IsBaselineFor(run) {
			return r.Summary.Products, r.Hashes, true
		}
	}
	return 0, nil, false
}

// currencyOf returns a shop's currency if it was looked up recently.
func (s *catalogStore) currencyOf(origin string, now time.Time) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ent, ok := s.currencies[origin]
	if !ok || !now.Before(ent.expiresAt) {
		delete(s.currencies, origin)
		return "", false
	}
	return ent.currency, true
}

// setCurrency remembers a shop's currency. Old ones make room for new ones.
func (s *catalogStore) setCurrency(origin, currency string, ttl time.Duration, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.currencies[origin]; !exists && len(s.currencies) >= maxCatalogShopCurrencies {
		for k := range s.currencies {
			delete(s.currencies, k)
			break
		}
	}
	s.currencies[origin] = shopCurrency{currency: currency, expiresAt: now.Add(ttl)}
}
