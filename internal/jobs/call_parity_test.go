package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Jobs parity, Go side: every case of hub/test/fixtures/jobs-parity/corpus.json must give the answer, the page requests
// and the searches in golden.json, which the Cloudflare hub's former jobs code recorded (with three answers updated for
// fixed Go behavior: "same title in two cities", "option exclude", and "option remote false").

type parityAnswer struct {
	Query   *string        `json:"query"`
	Status  int            `json:"status"`
	Body    map[string]any `json:"body"`
	Throws  bool           `json:"throws"`
	DelayMs int            `json:"delayMs"`
}

type parityCase struct {
	Name   string          `json:"name"`
	Env    map[string]bool `json:"env"`
	Boards bool            `json:"boards"`
	Calls  []struct {
		Payload      map[string]any `json:"payload"`
		UserID       string         `json:"userId"`
		AuthTier     string         `json:"authTier"`
		WallBudgetMs int            `json:"wallBudgetMs"`
		CursorFrom   string         `json:"cursorFrom"`
	} `json:"calls"`
	Pages    map[string]json.RawMessage `json:"pages"`
	Searches []parityAnswer             `json:"searches"`
}

// parityStubs answers the pages and searches of one case and records what was asked.
type parityStubs struct {
	t        *testing.T
	c        parityCase
	mu       sync.Mutex
	asked    int
	orders   map[string][]int // by URL or query: the places of its unanswered requests in the call's order
	uses     map[string]int
	scrapes  []any
	searches []any
}

func (s *parityStubs) asking(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	s.orders[what] = append(s.orders[what], s.asked)
}

func (s *parityStubs) record(list *[]any, v any, what string) int {
	*list = append(*list, parityJSON(s.t, v))
	order := s.orders[what][0]
	s.orders[what] = s.orders[what][1:]
	return order
}

func (s *parityStubs) answer(a parityAnswer, order int) (int, map[string]any, error) {
	if a.DelayMs == 0 {
		a.DelayMs = 1
	}
	// Answers that are due together come in the order they were asked for.
	time.Sleep(time.Duration(a.DelayMs)*time.Millisecond + time.Duration(order))
	if a.Throws {
		return 0, nil, errors.New("stub failure")
	}
	if a.Status == 0 {
		a.Status = 200
	}
	return a.Status, a.Body, nil
}

func (s *parityStubs) scrape(_ context.Context, req PageRequest) (int, map[string]any, error) {
	s.mu.Lock()
	order, use := s.record(&s.scrapes, req, req.URL), s.uses[req.URL]
	s.uses[req.URL]++
	s.mu.Unlock()
	var list []parityAnswer
	if raw, ok := s.c.Pages[req.URL]; !ok {
		list = []parityAnswer{{Status: 404, Body: map[string]any{"ok": false, "status": 404.0}}}
	} else {
		if raw[0] != '[' {
			raw = slices.Concat([]byte("["), raw, []byte("]"))
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			s.t.Error(err)
		}
	}
	return s.answer(list[min(use, len(list)-1)], order)
}

func (s *parityStubs) search(_ context.Context, req WebSearchRequest) (WebSearchReply, error) {
	s.mu.Lock()
	order := s.record(&s.searches, req, req.Query)
	s.mu.Unlock()
	found := parityAnswer{Body: map[string]any{"ok": true}}
	if i := slices.IndexFunc(s.c.Searches, func(a parityAnswer) bool { return a.Query == nil || *a.Query == req.Query }); i >= 0 {
		found = s.c.Searches[i]
	}
	status, body, err := s.answer(found, order)
	reply := WebSearchReply{Status: status, Failed: body["ok"] == false}
	failed, _ := body["providerErrors"].([]any)
	reply.ProviderErrors = len(failed)
	decodeField(body["results"], &reply.Hits)
	return reply, err
}

func parityJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readParityFile(t *testing.T, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "hub", "test", "fixtures", "jobs-parity", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestCallParityWithCloudflareHub(t *testing.T) {
	var corpus struct {
		Now   time.Time    `json:"now"`
		Cases []parityCase `json:"cases"`
	}
	var golden map[string][]struct {
		Status   int   `json:"status"`
		Body     any   `json:"body"`
		Scrapes  []any `json:"scrapes"`
		Searches []any `json:"searches"`
	}
	readParityFile(t, "corpus.json", &corpus)
	readParityFile(t, "golden.json", &golden)
	if len(corpus.Cases) == 0 || len(corpus.Cases) != len(golden) {
		t.Fatalf("%d cases, %d recorded answers", len(corpus.Cases), len(golden))
	}
	for _, c := range corpus.Cases {
		t.Run(c.Name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(corpus.Now))
				want := golden[c.Name]
				if len(want) != len(c.Calls) {
					t.Fatalf("%d calls, %d recorded answers", len(c.Calls), len(want))
				}
				stubs := &parityStubs{t: t, c: c, uses: map[string]int{}, orders: map[string][]int{}}
				opts := CallOptions{
					Scrape: stubs.scrape, Search: stubs.search, Cache: NewPageCache(), asking: stubs.asking, SearchConfigured: c.Env["SERPER_API_KEY"] || c.Env["SEARCH"],
				}
				if c.Env["SERPER_API_KEY"] {
					opts.SearchMode = "serper"
				}
				if c.Boards {
					opts.Boards = NewMemoryBoardStore()
				}
				cursors := map[string]any{}
				for i, call := range c.Calls {
					opts.Payload, opts.UserID, opts.AuthTier = call.Payload, call.UserID, call.AuthTier
					opts.Budget = time.Duration(call.WallBudgetMs) * time.Millisecond
					if call.CursorFrom != "" {
						opts.Payload["cursor"] = cursors[call.CursorFrom]
					}
					stubs.scrapes, stubs.searches = nil, nil
					res := ExecuteCall(t.Context(), opts)
					for _, name := range []string{"continueCursor", "nextCursor"} {
						if v, ok := res.Body[name]; ok && cursors[name] == nil {
							cursors[name] = v
						}
					}
					if res.Status != want[i].Status {
						t.Errorf("call %d: status %d, want %d", i, res.Status, want[i].Status)
					}
					compareParity(t, "answer", want[i].Body, parityJSON(t, res.Body))
					compareParity(t, "page requests", paritySet(want[i].Scrapes), paritySet(stubs.scrapes))
					compareParity(t, "searches", paritySet(want[i].Searches), paritySet(stubs.searches))
				}
				time.Sleep(time.Minute) // pages the call stopped waiting for
			})
		})
	}
}

// paritySet counts requests, whose order says nothing.
func paritySet(list []any) map[string]any {
	out := map[string]any{}
	for _, v := range list {
		raw, _ := json.Marshal(v)
		n, _ := out[string(raw)].(int)
		out[string(raw)] = n + 1
	}
	return out
}

// compareParity reports the parts that differ.
func compareParity(t *testing.T, path string, want, got any) {
	t.Helper()
	if reflect.DeepEqual(want, got) {
		return
	}
	switch w := want.(type) {
	case map[string]any:
		if g, ok := got.(map[string]any); ok {
			for k, v := range w {
				if gv, has := g[k]; has {
					compareParity(t, path+"."+k, v, gv)
				} else {
					t.Errorf("%s.%s: missing, want %v", path, k, v)
				}
			}
			for k, v := range g {
				if _, has := w[k]; !has {
					t.Errorf("%s.%s: unexpected %v", path, k, v)
				}
			}
			return
		}
	case []any:
		if g, ok := got.([]any); ok && len(g) == len(w) {
			for i := range w {
				compareParity(t, path+"[]", w[i], g[i])
			}
			return
		}
	}
	t.Errorf("%s:\n got %v\nwant %v", path, got, want)
}

type slowSaveBoardStore struct{ BoardStore }

func (s slowSaveBoardStore) SaveBoard(ctx context.Context, key string, body []byte, fetchedAt time.Time) {
	time.Sleep(time.Millisecond)
	s.BoardStore.SaveBoard(ctx, key, body, fetchedAt)
}

func TestFetchPageFlightLeaderKeepsTurnOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &call{
			ctx:    t.Context(),
			cache:  NewPageCache(),
			caller: "owner",
			opts: CallOptions{
				Boards: slowSaveBoardStore{NewMemoryBoardStore()},
				Scrape: func(_ context.Context, _ PageRequest) (int, map[string]any, error) {
					time.Sleep(time.Millisecond)
					return 200, map[string]any{
						"ok": true, "status": 200.0, "outcome": "ok",
						"jobs": []any{map[string]any{"title": "Engineer", "url": "https://boards.greenhouse.io/synthco/jobs/1"}},
					}, nil
				},
			},
		}
		c.pages.deadline = time.Now().Add(time.Minute)
		c.pages.busyHosts = map[string]bool{}
		c.pages.misses = map[string]*PageReply{}
		req := PageRequest{URL: "https://boards.greenhouse.io/synthco", Formats: []string{"markdown"}}

		var order []int
		c.turn.enter()
		defer c.turn.leave()
		c.turn.all(2, func(i int) {
			_ = c.limitedPage(req)
			order = append(order, i)
		})
		if !slices.Equal(order, []int{0, 1}) {
			t.Fatalf("shared flight woke follower before leader regained turn: order=%v want=[0 1]", order)
		}
	})
}
