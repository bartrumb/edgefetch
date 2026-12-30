package jobs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	boardStoreTTL         = 10 * time.Minute
	boardStoreMaxBytes    = 3 << 20
	knownBoardMaxAge      = 30 * 24 * time.Hour
	knownBoardsPerCompany = 3
)

// KnownBoard is a job board that a company was seen to use.
type KnownBoard struct {
	URL      string
	Platform string
}

// BoardStore remembers public job boards between jobs calls. It is optional, it is shared by all callers, and a
// failure inside it counts as "nothing stored". Boards fetched through a chosen node are never put in it.
type BoardStore interface {
	// Board returns a stored board and when it was fetched; ok is false when there is none.
	Board(ctx context.Context, key string) (body []byte, fetchedAt time.Time, ok bool)
	SaveBoard(ctx context.Context, key string, body []byte, fetchedAt time.Time)
	// KnownBoards returns the company's board URLs last read after since, the most often read first.
	KnownBoards(ctx context.Context, company string, since time.Time, limit int) []string
	SaveKnownBoards(ctx context.Context, company string, boards []KnownBoard, at time.Time)
}

func (c *call) storedBoard(key string) *PageReply {
	if c.opts.Boards == nil || key == "" {
		return nil
	}
	body, fetchedAt, ok := c.opts.Boards.Board(c.ctx, key)
	if !ok || time.Since(fetchedAt) > boardStoreTTL {
		return nil
	}
	reply := &PageReply{}
	if json.Unmarshal(body, reply) != nil || !reply.OK {
		return nil
	}
	reply.Status, reply.fromBoardStore = 200, true
	return reply
}

func (c *call) storeBoard(key string, reply *PageReply) {
	if c.opts.Boards == nil || key == "" || !reply.good() || reply.fromBoardStore || reply.Jobs == nil {
		return
	}
	if body, err := json.Marshal(reply); err == nil && len(body) <= boardStoreMaxBytes {
		c.opts.Boards.SaveBoard(c.ctx, key, body, time.Now())
	}
}

var reNotSlugChars = newLazyRegexp(`[^a-z0-9]+`)

// knownBoardCompany is the key a company's boards are kept under ("Example Corp Inc." and "examplecorpinc" agree).
func knownBoardCompany(company string) string {
	return sliceUTF16Max(reNotSlugChars.ReplaceAllString(strings.ToLower(NormalizeDottedCorporateAbbreviations(company)), ""), 80)
}

func (c *call) knownBoards(company string) []string {
	key := knownBoardCompany(company)
	if c.opts.Boards == nil || key == "" {
		return nil
	}
	var out []string
	for _, u := range c.opts.Boards.KnownBoards(c.ctx, key, time.Now().Add(-knownBoardMaxAge), knownBoardsPerCompany) {
		if strings.HasPrefix(u, "https://") && onKnownATSHost(u) {
			out = append(out, u)
		}
	}
	return out
}

func (c *call) saveKnownBoards(company string, boards []KnownBoard) {
	key := knownBoardCompany(company)
	if c.opts.Boards == nil || key == "" || len(boards) == 0 {
		return
	}
	c.opts.Boards.SaveKnownBoards(c.ctx, key, boards[:min(len(boards), knownBoardsPerCompany)], time.Now())
}

func onKnownATSHost(raw string) bool {
	host := strings.TrimRight(urlHost(raw), ".")
	return host != "" && IsKnownMultiTenantATSHost(host)
}

const (
	memoryBoardMaxEntries   = 64
	memoryBoardMaxCompanies = 2000
)

// MemoryBoardStore is a BoardStore that lasts as long as the process.
type MemoryBoardStore struct {
	mu        sync.Mutex
	boards    map[string]memoryBoard
	companies map[string][]memoryKnownBoard
}

type memoryBoard struct {
	body      []byte
	fetchedAt time.Time
}

type memoryKnownBoard struct {
	url  string
	hits int
	last time.Time
}

func NewMemoryBoardStore() *MemoryBoardStore {
	return &MemoryBoardStore{boards: map[string]memoryBoard{}, companies: map[string][]memoryKnownBoard{}}
}

func (s *MemoryBoardStore) Board(_ context.Context, key string) ([]byte, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.boards[key]
	return b.body, b.fetchedAt, ok
}

func (s *MemoryBoardStore) SaveBoard(_ context.Context, key string, body []byte, fetchedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boards[key] = memoryBoard{body: body, fetchedAt: fetchedAt}
	for k, b := range s.boards {
		if fetchedAt.Sub(b.fetchedAt) > boardStoreTTL {
			delete(s.boards, k)
		}
	}
	for len(s.boards) > memoryBoardMaxEntries {
		dropOldest(s.boards, func(b memoryBoard) time.Time { return b.fetchedAt })
	}
}

func (s *MemoryBoardStore) KnownBoards(_ context.Context, company string, since time.Time, limit int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := slices.Clone(s.companies[company])
	slices.SortStableFunc(rows, func(a, b memoryKnownBoard) int {
		if a.hits != b.hits {
			return b.hits - a.hits
		}
		return b.last.Compare(a.last)
	})
	var out []string
	for _, r := range rows {
		if !r.last.Before(since) && len(out) < limit {
			out = append(out, r.url)
		}
	}
	return out
}

func (s *MemoryBoardStore) SaveKnownBoards(_ context.Context, company string, boards []KnownBoard, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.companies[company]
	for _, b := range boards {
		i := slices.IndexFunc(rows, func(r memoryKnownBoard) bool { return r.url == b.URL })
		if i < 0 {
			rows = append(rows, memoryKnownBoard{url: b.URL})
			i = len(rows) - 1
		}
		rows[i].hits++
		rows[i].last = at
	}
	s.companies[company] = rows
	for len(s.companies) > memoryBoardMaxCompanies {
		dropOldest(s.companies, func(rows []memoryKnownBoard) time.Time {
			var latest time.Time
			for _, r := range rows {
				if r.last.After(latest) {
					latest = r.last
				}
			}
			return latest
		})
	}
}

func dropOldest[V any](m map[string]V, when func(V) time.Time) {
	oldest, first := "", true
	for k, v := range m {
		if first || when(v).Before(when(m[oldest])) {
			oldest, first = k, false
		}
	}
	delete(m, oldest)
}
