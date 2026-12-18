package hub

import (
	"slices"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
)

// Limits of the catalog store. A run is at most catalog.MaxCatalogInMemoryBytes.
const (
	maxCatalogBytes          = 32 << 20
	maxCatalogBytesPerUser   = 8 << 20 // the owner may use all of it
	maxCatalogRuns           = 256
	maxCatalogRunsPerUser    = 32
	maxActiveCatalogs        = 8
	maxActiveForMembers      = 6
	maxActivePerCaller       = 2
	maxCatalogShopCurrencies = 256
)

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
	mu             sync.Mutex
	runs           []*storedCatalogRun // oldest first
	activeByBucket map[string]int
	activeGlobal   int
	activeNonOwner int
	currencies     map[string]shopCurrency
}

type shopCurrency struct {
	currency  string
	expiresAt time.Time
}

// newCatalogStore returns an empty store.
func newCatalogStore() *catalogStore {
	return &catalogStore{activeByBucket: make(map[string]int), currencies: make(map[string]shopCurrency)}
}

// acquire admits a run, or reports false when too many are active. Two of the slots are only for the owner.
func (s *catalogStore) acquire(tenant catalog.CatalogTenantInfo) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bucket := tenant.ConcurrencyBucketKey
	if s.activeGlobal >= maxActiveCatalogs || s.activeByBucket[bucket] >= maxActivePerCaller ||
		(!tenant.IsOwner && s.activeNonOwner >= maxActiveForMembers) {
		return nil, false
	}
	count := func(n int) {
		s.activeGlobal += n
		if !tenant.IsOwner {
			s.activeNonOwner += n
		}
		if s.activeByBucket[bucket] += n; s.activeByBucket[bucket] == 0 {
			delete(s.activeByBucket, bucket)
		}
	}
	count(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			count(-1)
		})
	}, true
}

// remember keeps a run, or its newer state, and forgets old runs when there is no room. A run is forgotten as a
// whole: one without its products would look like an empty shop.
func (s *catalogStore) remember(entry storedCatalogRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = slices.DeleteFunc(s.runs, func(r *storedCatalogRun) bool { return r.Summary.CatalogID == entry.Summary.CatalogID })
	s.runs = append(s.runs, &entry)

	maxBytes := maxCatalogBytesPerUser
	if entry.UserID == "owner" {
		maxBytes = maxCatalogBytes
	}
	for {
		runs, bytes := s.heldBy(entry.UserID)
		if (runs <= maxCatalogRunsPerUser && bytes <= maxBytes) || !s.forgetOldest(entry.UserID, &entry) {
			break
		}
	}
	for {
		heaviest, total := "", 0
		most := -1
		for _, r := range s.runs {
			_, bytes := s.heldBy(r.UserID)
			if total += r.size(); bytes > most {
				heaviest, most = r.UserID, bytes
			}
		}
		if len(s.runs) <= maxCatalogRuns && total <= maxCatalogBytes {
			return
		}
		if !s.forgetOldest(heaviest, &entry) && !s.forgetOldest("", &entry) {
			return
		}
	}
}

func (s *catalogStore) heldBy(userID string) (runs, bytes int) {
	for _, r := range s.runs {
		if r.UserID == userID {
			runs++
			bytes += r.size()
		}
	}
	return runs, bytes
}

// forgetOldest drops a user's oldest run, or anyone's when userID is empty. It spares the run just stored.
func (s *catalogStore) forgetOldest(userID string, spare *storedCatalogRun) bool {
	i := slices.IndexFunc(s.runs, func(r *storedCatalogRun) bool { return r != spare && (userID == "" || r.UserID == userID) })
	if i < 0 {
		return false
	}
	s.runs = slices.Delete(s.runs, i, i+1)
	return true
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

// lastComplete returns the product count and hashes of the user's latest complete run of a shop. Private
// and public runs are never compared with each other, and a run that shrank suspiciously is no baseline.
func (s *catalogStore) lastComplete(userID, origin, collection, excludeCatalogID string, private bool) (int, *catalog.SnapshotHashBundle, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range slices.Backward(s.runs) {
		sum := r.Summary
		if r.UserID == userID && sum.CatalogID != excludeCatalogID && (sum.Visibility == "private") == private &&
			sum.Origin == origin && sum.Collection == collection && sum.Status == catalog.StatusComplete && sum.Warning != "shrink" {
			return sum.Products, r.Hashes, true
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
