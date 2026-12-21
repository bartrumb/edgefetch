package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/coder/websocket"
)

func (s *Server) hasConnectedCandidate(host, preferredSite string, needsBrowser bool) bool {
	return s.hasConnectedCandidateForHosts([]string{host}, preferredSite, needsBrowser)
}

func (s *Server) pickAgent(job agent.JobShape, host, preferredSite string, needsBrowser bool, exclude map[string]bool) (*agentSession, *agent.JobShape) {
	return s.pickAgentForHosts(job, []string{host}, preferredSite, needsBrowser, exclude)
}

func (s *Server) dispatchToSession(ctx context.Context, sess *agentSession, slot *agent.JobShape, call crawl.FetchCall, traceMap map[string]string) (crawl.FetchReply, error) {
	rep, _, err := s.dispatchToSessionRaw(ctx, sess, slot, call, traceMap)
	return rep, err
}

func (s *Server) allCoolingUntil(host string, needsBrowser bool) time.Time {
	return s.allCoolingUntilHosts([]string{host}, needsBrowser)
}

// twoNodes is a hub with the nodes "one" and "two". Both read with a real crawler from a web that the test describes.
type twoNodes struct {
	*Server
	mu     sync.Mutex
	asked  []string // "node address", without robots.txt and the like
	waited time.Duration
}

// web answers node's request, or fails like a broken connection.
type web func(node string, r *http.Request, w http.ResponseWriter) error

func startTwoNodes(t *testing.T, site web) *twoNodes {
	t.Helper()
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := &twoNodes{Server: NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: silent})}
	t.Cleanup(func() { _ = hub.Close() })
	hub.now = func() time.Time {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return time.Now().Add(hub.waited)
	}
	hub.sleep = func(_ context.Context, d time.Duration) error {
		hub.mu.Lock()
		hub.waited += d
		hub.mu.Unlock()
		return nil
	}
	ts := httptest.NewServer(hub)
	t.Cleanup(ts.Close)
	for address, name := range []string{"one", "two"} {
		c := crawl.NewCrawler(hubRTFunc(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			if strings.HasSuffix(r.URL.Path, ".txt") {
				http.NotFound(w, r)
				return w.Result(), nil
			}
			hub.mu.Lock()
			hub.asked = append(hub.asked, name+" "+r.URL.Host+r.URL.Path)
			hub.mu.Unlock()
			if err := site(name, r, w); err != nil {
				return nil, err
			}
			return w.Result(), nil
		}), crawl.PublicHTTPS, crawl.DefaultUserAgent, silent)
		c.Sleep = func(context.Context, time.Duration) error { return nil }
		connectNode(t, hub.Server, ts.URL, name, c)
		// Both connect from this machine. Nodes elsewhere have an address each.
		hub.setAddress(name, fmt.Sprintf("198.51.100.%d", address+1))
	}
	return hub
}

func (h *twoNodes) setAddress(node, ip string) {
	h.Server.mu.Lock()
	defer h.Server.mu.Unlock()
	h.agents[node].publicIP = ip
}

// get asks for addresses, the first of which belongs to node "one".
func (h *twoNodes) get(t *testing.T, site string, seconds int, addresses ...string) (crawl.FetchReply, string, int, error) {
	t.Helper()
	call := crawl.FetchCall{MaxSeconds: seconds, Options: crawl.Options{IncludeBody: true, PauseMs: 1}}
	for i, address := range addresses {
		call.Requests = append(call.Requests, crawl.Request{ID: fmt.Sprint(i), URL: "https://" + address, Kind: classify.KindPage})
	}
	h.Server.mu.Lock()
	h.affinities[hostOfURL(call.Requests[0].URL)] = affinityEntry{siteID: "one", expiresAt: h.clock().Add(time.Minute)}
	h.Server.mu.Unlock()
	return h.DispatchOrFallback(context.Background(), call, "agent", site, nil)
}

func (h *twoNodes) nodesThatAsked(address string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var nodes []string
	for _, line := range h.asked {
		if node, asked, _ := strings.Cut(line, " "); asked == address && !slices.Contains(nodes, node) {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

func bikeShop(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "text/html")
	_, err := io.WriteString(w, "<h1>Bikes</h1><p>We sell bikes.</p>")
	return err
}

func TestARefusalIsNotTakenToAnotherNode(t *testing.T) {
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return nil
	})
	reply, via, _, err := h.get(t, "", 30, "shop.example.com/a")
	if err != nil || via != "agent:one" || reply.Results[0].Status != http.StatusForbidden {
		t.Fatalf("via=%q err=%v reply=%+v", via, err, reply)
	}
	if nodes := h.nodesThatAsked("shop.example.com/a"); !slices.Equal(nodes, []string{"one"}) {
		t.Errorf("asked by %v, want only the first node", nodes)
	}
}

func TestANodeWithoutAConnectionIsReplaced(t *testing.T) {
	h := startTwoNodes(t, func(node string, _ *http.Request, w http.ResponseWriter) error {
		if node == "one" {
			return errors.New("dial tcp: network is unreachable")
		}
		return bikeShop(w)
	})
	reply, via, _, err := h.get(t, "", 60, "shop.example.com/a")
	if err != nil || via != "agent:two" || reply.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("via=%q err=%v reply=%+v", via, err, reply)
	}
	if h.waited != 0 {
		t.Errorf("waited %v for a host that nobody reached", h.waited)
	}
}

func TestARateLimitIsWaitedOut(t *testing.T) {
	h := startTwoNodes(t, func(node string, r *http.Request, w http.ResponseWriter) error {
		if node == "one" && r.URL.Host == "shop.example.com" {
			w.Header().Set("Retry-After", "40")
			http.Error(w, "Slow down", http.StatusTooManyRequests)
			return nil
		}
		return bikeShop(w)
	})
	reply, via, _, err := h.get(t, "", 120, "shop.example.com/a", "news.example.com/b")
	if err != nil || via != "agent:two+one" || reply.Results[0].Outcome != classify.OutcomeOK || reply.Results[1].Outcome != classify.OutcomeOK {
		t.Fatalf("via=%q err=%v reply=%+v", via, err, reply)
	}
	if h.waited < 35*time.Second || h.waited > 41*time.Second {
		t.Errorf("waited %v, the site asked for 40 s", h.waited)
	}
	if nodes := h.nodesThatAsked("news.example.com/b"); !slices.Equal(nodes, []string{"one"}) {
		t.Errorf("a page that was read was read again by %v", nodes)
	}
	if reply.Summary.Total != 2 {
		t.Errorf("summary = %+v", reply.Summary)
	}

	// The first node keeps away from the shop for five more minutes, but not when the caller asks for it.
	if _, via, _, err := h.get(t, "", 30, "shop.example.com/c"); err != nil || via != "agent:two" {
		t.Errorf("next call: via=%q err=%v", via, err)
	}
	if _, via, _, err := h.get(t, "one", 30, "shop.example.com/d"); err != nil || via != "agent:one" {
		t.Errorf("chosen node: via=%q err=%v", via, err)
	}
}

func TestARateLimitLongerThanTheCall(t *testing.T) {
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		w.Header().Set("Retry-After", "300")
		http.Error(w, "Slow down", http.StatusTooManyRequests)
		return nil
	})
	reply, via, _, err := h.get(t, "", 30, "shop.example.com/a")
	if err != nil || via != "agent:one" || reply.Results[0].Outcome != classify.OutcomeRateLimited || h.waited != 0 {
		t.Fatalf("via=%q err=%v waited=%v reply=%+v", via, err, h.waited, reply)
	}
	// A second 30s call during the 300s host wait must not hit node two early.
	_, _, status, err := h.get(t, "", 30, "shop.example.com/b")
	if status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "shop.example.com") {
		t.Errorf("host wait keeps second call away: status=%d err=%v", status, err)
	}
	if nodes := h.nodesThatAsked("shop.example.com/b"); len(nodes) != 0 {
		t.Errorf("second call hit %v during 300s host wait", nodes)
	}
	// Cooling the second node explicitly (and clearing the host wait) still returns 429 when all nodes are cooling.
	if _, _, _, err := h.get(t, "two", 30, "shop.example.com/b2"); err != nil {
		t.Fatal(err)
	}
	h.Server.mu.Lock()
	delete(h.hostWaits, "shop.example.com")
	h.Server.mu.Unlock()
	_, _, status, err = h.get(t, "", 30, "shop.example.com/c")
	if status != http.StatusTooManyRequests || err == nil || !strings.Contains(err.Error(), "shop.example.com") {
		t.Errorf("both nodes keep away: status=%d err=%v", status, err)
	}
}

func TestNodesWithOneAddressShareARateLimit(t *testing.T) {
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "Slow down", http.StatusTooManyRequests)
		return nil
	})
	h.setAddress("two", "198.51.100.1")
	reply, via, _, err := h.get(t, "", 60, "shop.example.com/a")
	if err != nil || via != "agent:one" || reply.Results[0].Outcome != classify.OutcomeRateLimited {
		t.Fatalf("via=%q err=%v reply=%+v", via, err, reply)
	}
	if nodes := h.nodesThatAsked("shop.example.com/a"); !slices.Equal(nodes, []string{"one"}) {
		t.Errorf("asked by %v: the site sees both nodes as one visitor", nodes)
	}
}

func TestRateLimitAndTransportErrorsUnpinHost(t *testing.T) {
	// Finding #5 & #9: 429 unpins without h.get re-seeding affinities, and transport/timeout failure also unpins.
	h := startTwoNodes(t, func(node string, _ *http.Request, w http.ResponseWriter) error {
		if node == "one" {
			w.Header().Set("Retry-After", "300")
			http.Error(w, "Slow down", http.StatusTooManyRequests)
			return nil
		}
		return bikeShop(w)
	})
	h.Server.mu.Lock()
	h.affinities["shop.example.com"] = affinityEntry{siteID: "one", expiresAt: time.Now().Add(time.Minute)}
	h.Server.mu.Unlock()
	call := crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/a", Kind: classify.KindPage}},
	}
	if _, _, _, err := h.DispatchOrFallback(context.Background(), call, "agent", "", nil); err != nil {
		t.Fatal(err)
	}
	h.Server.mu.Lock()
	pinAfter429, pinnedAfter429 := h.affinities["shop.example.com"]
	h.Server.mu.Unlock()
	if pinnedAfter429 && pinAfter429.siteID == "one" {
		t.Fatalf("429 left node one pinned: %+v", pinAfter429)
	}

	// Transport/write failure when no second node succeeds must unpin the failed node.
	s := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()
	ts := httptest.NewServer(s)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + setAgentTok}, "X-Agent-Site": {"broken-node"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	// Keep the socket open without replying so pickAgent selects broken-node and dispatchToSession times out.
	s.cfg.DispatchTimeout = 100 * time.Millisecond
	s.mu.Lock()
	s.affinities["fail.example.com"] = affinityEntry{siteID: "broken-node", expiresAt: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	_, _, _, _ = s.DispatchOrFallback(ctx, crawl.FetchCall{
		MaxSeconds: 1,
		Requests:   []crawl.Request{{ID: "0", URL: "https://fail.example.com/a", Kind: classify.KindPage}},
	}, "agent", "", nil)
	s.mu.Lock()
	pinAfterErr, stillPinned := s.affinities["fail.example.com"]
	s.mu.Unlock()
	if stillPinned && pinAfterErr.siteID == "broken-node" {
		t.Fatalf("transport/timeout failure left broken-node pinned: %+v", pinAfterErr)
	}
}

func TestEmptyOutcome429ChallengeAndMixedBatchDoNotFailOver(t *testing.T) {
	// Finding #3b & #9: empty-outcome 429 WAF challenge page must be classified as challenge and not retried.
	rep := crawl.FetchReply{Results: []crawl.Result{{
		ID: "r0", URL: "https://shop.example.com/a", Status: http.StatusTooManyRequests, Outcome: "",
		ContentType: "text/html", Body: browserCheckPage,
	}}}
	markChallengeResults(&rep)
	if rep.Results[0].Outcome != classify.OutcomeChallenge {
		t.Fatalf("empty-outcome 429 challenge not marked as challenge: %+v", rep.Results[0])
	}

	// Two-node batch where node one returns [429, challenge, not_tried] on the same host must not fail over to node two.
	s := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()
	s.sleep = func(context.Context, time.Duration) error { return nil }
	ts := httptest.NewServer(s)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var twoCalls sync.Mutex
	twoHits := 0
	dial := func(site string, handle func(jobID, jobNonce string)) *websocket.Conn {
		c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + setAgentTok}, "X-Agent-Site": {site}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				_, data, err := c.Read(ctx)
				if err != nil {
					return
				}
				var msg struct {
					Type, JobID, JobNonce string
				}
				if json.Unmarshal(data, &msg) == nil && msg.Type == "dispatch" {
					handle(msg.JobID, msg.JobNonce)
				}
			}
		}()
		return c
	}
	post := func(site, jid, jn string, reply crawl.FetchReply) {
		b, _ := json.Marshal(reply)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/agent/reply", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+setAgentTok)
		req.Header.Set("X-Agent-Site", site)
		req.Header.Set("X-Job-Id", jid)
		req.Header.Set("X-Job-Nonce", jn)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}
	c1 := dial("one", func(jid, jn string) {
		post("one", jid, jn, crawl.FetchReply{Results: []crawl.Result{
			{ID: "0", URL: "https://shop.example.com/a", Status: 429, Outcome: classify.OutcomeRateLimited, RetryAfter: "5"},
			{ID: "1", URL: "https://shop.example.com/b", Status: 429, Outcome: "", ContentType: "text/html", Body: browserCheckPage},
			{ID: "2", URL: "https://shop.example.com/c", Outcome: classify.OutcomeNotTried},
		}})
	})
	defer func() { _ = c1.CloseNow() }()
	c2 := dial("two", func(jid, jn string) {
		twoCalls.Lock()
		twoHits++
		twoCalls.Unlock()
		post("two", jid, jn, crawl.FetchReply{Results: []crawl.Result{
			{ID: "0", URL: "https://shop.example.com/a", Status: 200, Outcome: classify.OutcomeOK, Body: "ok"},
		}})
	})
	defer func() { _ = c2.CloseNow() }()
	s.mu.Lock()
	s.affinities["shop.example.com"] = affinityEntry{siteID: "one", expiresAt: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	reply, via, _, err := s.DispatchOrFallback(ctx, crawl.FetchCall{
		MaxSeconds: 60,
		Requests: []crawl.Request{
			{ID: "0", URL: "https://shop.example.com/a", Kind: classify.KindPage},
			{ID: "1", URL: "https://shop.example.com/b", Kind: classify.KindPage},
			{ID: "2", URL: "https://shop.example.com/c", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	if err != nil || via != "agent:one" || twoHits != 0 || reply.Results[1].Outcome != classify.OutcomeChallenge {
		t.Fatalf("mixed 429+challenge batch failed over: via=%q twoHits=%d err=%v results=%+v", via, twoHits, err, reply.Results)
	}
}

func TestCapabilitiesReadRaceFreeUnderAgentHello(t *testing.T) {
	// Finding #4: concurrent agent_hello updates vs allCoolingUntil & hasConnectedCandidate under -race.
	s := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()
	ts := httptest.NewServer(s)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + setAgentTok}, "X-Agent-Site": {"race-node"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"agent_hello","version":"2.9.4","capabilities":["browser-v1"]}`))
		}
	}()
	for range 100 {
		_ = s.allCoolingUntil("shop.example.com", true)
		_ = s.hasConnectedCandidate("shop.example.com", "", true)
	}
	<-done
}

func TestUnclampedRetryAfterMsHonorsOverBudget(t *testing.T) {
	// Finding #6: node returning RetryAfterMs=295000 on a 180s call must stop OverBudget (no retry on node two)
	// while still capping outgoing Result.RetryAfterMs at 120000.
	s := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()
	var waited time.Duration
	s.sleep = func(_ context.Context, d time.Duration) error { waited += d; return nil }
	ts := httptest.NewServer(s)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var twoAsked sync.Mutex
	twoCount := 0
	dial := func(site string, handle func(jobID, jobNonce string)) *websocket.Conn {
		c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + setAgentTok}, "X-Agent-Site": {site}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				_, data, err := c.Read(ctx)
				if err != nil {
					return
				}
				var msg struct {
					Type, JobID, JobNonce string
				}
				if json.Unmarshal(data, &msg) == nil && msg.Type == "dispatch" {
					handle(msg.JobID, msg.JobNonce)
				}
			}
		}()
		return c
	}
	postReply := func(site, jid, jn string, rep crawl.FetchReply) {
		b, _ := json.Marshal(rep)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/agent/reply", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+setAgentTok)
		req.Header.Set("X-Agent-Site", site)
		req.Header.Set("X-Job-Id", jid)
		req.Header.Set("X-Job-Nonce", jn)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}
	c1 := dial("one", func(jid, jn string) {
		postReply("one", jid, jn, crawl.FetchReply{Results: []crawl.Result{{
			ID: "0", URL: "https://shop.example.com/a", Status: 429, Outcome: classify.OutcomeRateLimited, RetryAfterMs: 295_000,
		}}})
	})
	defer func() { _ = c1.CloseNow() }()
	c2 := dial("two", func(jid, jn string) {
		twoAsked.Lock()
		twoCount++
		twoAsked.Unlock()
		postReply("two", jid, jn, crawl.FetchReply{Results: []crawl.Result{{
			ID: "0", URL: "https://shop.example.com/a", Status: 200, Outcome: classify.OutcomeOK, Body: "ok",
		}}})
	})
	defer func() { _ = c2.CloseNow() }()

	s.mu.Lock()
	s.affinities["shop.example.com"] = affinityEntry{siteID: "one", expiresAt: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	rep, via, _, err := s.DispatchOrFallback(ctx, crawl.FetchCall{
		MaxSeconds: 180,
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/a", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if err != nil || via != "agent:one" || waited != 0 || twoCount != 0 {
		t.Fatalf("295s RetryAfterMs retried early: via=%q waited=%v twoCount=%d err=%v", via, waited, twoCount, err)
	}
	if rep.Results[0].RetryAfterMs != 120_000 {
		t.Fatalf("wire RetryAfterMs = %d, want 120000", rep.Results[0].RetryAfterMs)
	}
}

func TestRateLimited429HeadersAndContainerTargetAndHelpers(t *testing.T) {
	// Finding #7, #10, #11, #12, #13, #14.
	h := startTwoNodes(t, func(node string, r *http.Request, w http.ResponseWriter) error {
		if r.URL.Host == "shop.example.com" {
			if node == "one" && r.URL.Path == "/short" {
				w.Header().Set("Retry-After", "5")
				http.Error(w, "Slow down", http.StatusTooManyRequests)
				return nil
			}
			w.Header().Set("Retry-After", "300")
			http.Error(w, "Slow down", http.StatusTooManyRequests)
			return nil
		}
		return bikeShop(w)
	})
	// Cool both nodes on shop.example.com (use explicit site="two" on second call so shared host wait doesn't short-circuit it).
	if _, _, _, err := h.get(t, "", 30, "shop.example.com/a"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.get(t, "two", 30, "shop.example.com/b"); err != nil {
		t.Fatal(err)
	}

	// Finding #11: shorter 429 on explicit site="one" must NOT shorten existing 300s+5m cooldown.
	h.Server.mu.Lock()
	beforeUntil := h.cooldowns[coolingKey("one", "shop.example.com")]
	h.Server.mu.Unlock()
	if _, _, _, err := h.get(t, "one", 30, "shop.example.com/short"); err != nil {
		t.Fatal(err)
	}
	h.Server.mu.Lock()
	afterUntil := h.cooldowns[coolingKey("one", "shop.example.com")]
	h.Server.mu.Unlock()
	if afterUntil.Before(beforeUntil) {
		t.Errorf("shorter 429 shortened cooldown from %v to %v", beforeUntil, afterUntil)
	}

	// Finding #7: HTTP /fetch and /v1/scrape return 429 + all_agents_rate_limited + Retry-After header.
	fetchReq := httptest.NewRequest(http.MethodPost, "/fetch?target=agent", strings.NewReader(`{"maxSeconds":30,"requests":[{"id":"0","url":"https://shop.example.com/c","kind":"page"}]}`))
	fetchReq.Header.Set("Authorization", "Bearer "+setOwnerTok)
	fetchRec := httptest.NewRecorder()
	h.ServeHTTP(fetchRec, fetchReq)
	if fetchRec.Code != http.StatusTooManyRequests {
		t.Fatalf("/fetch 429: status=%d body=%s", fetchRec.Code, fetchRec.Body.String())
	}
	if ra, err := strconv.Atoi(fetchRec.Header().Get("Retry-After")); err != nil || ra <= 0 {
		t.Errorf("/fetch missing Retry-After header: %q", fetchRec.Header().Get("Retry-After"))
	}

	scrapeReq := httptest.NewRequest(http.MethodPost, "/v1/scrape", strings.NewReader(`{"url":"https://shop.example.com/c","target":"agent"}`))
	scrapeReq.Header.Set("Authorization", "Bearer "+setOwnerTok)
	scrapeRec := httptest.NewRecorder()
	h.ServeHTTP(scrapeRec, scrapeReq)
	var scrapeBody map[string]any
	_ = json.Unmarshal(scrapeRec.Body.Bytes(), &scrapeBody)
	if scrapeRec.Code != http.StatusTooManyRequests || scrapeBody["error"] != "all_agents_rate_limited" {
		t.Fatalf("/v1/scrape 429: status=%d body=%v", scrapeRec.Code, scrapeBody)
	}
	if ra, err := strconv.Atoi(scrapeRec.Header().Get("Retry-After")); err != nil || ra <= 0 {
		t.Errorf("/v1/scrape missing Retry-After header: %q (body=%v)", scrapeRec.Header().Get("Retry-After"), scrapeBody)
	}

	// Finding #12: target="container" with FallbackCrawler==nil must return 503, not 429.
	_, _, containerStatus, _ := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/c", Kind: classify.KindPage}},
	}, "container", "", nil)
	if containerStatus != http.StatusServiceUnavailable {
		t.Errorf("target=container with no local crawler: status=%d, want 503", containerStatus)
	}

	// Finding #10: via() preserves agent: after peer: or local-hub.
	dVia := &nodeDispatch{by: []string{"peer:hub2.example:8443", "agent:one", "agent:two"}}
	if got := dVia.via(); got != "peer:hub2.example:8443+agent:one+two" {
		t.Errorf("via() = %q, want peer:hub2.example:8443+agent:one+two", got)
	}

	// Finding #13: part() tightens MaxSeconds even when call.MaxSeconds == 0.
	dZero := newNodeDispatch(context.Background(), h.Server, crawl.FetchCall{
		Requests: []crawl.Request{{ID: "0", URL: "https://news.example.com/a", Kind: classify.KindPage}},
	}, "", nil, false)
	dZero.deadline = time.Now().Add(18 * time.Second)
	if got := dZero.part().MaxSeconds; got <= 0 || got > 20 {
		t.Errorf("part().MaxSeconds for default-budget call = %d, want in (0, 20]", got)
	}

	// Finding #14: multi-host batch skips node one when node one is cooling on the second host.
	h.Server.mu.Lock()
	delete(h.cooldowns, coolingKey("two", "shop.example.com"))
	delete(h.cooldowns, coolingKey(nodecall.AddressKey("198.51.100.2"), "shop.example.com"))
	delete(h.hostWaits, "shop.example.com")
	h.affinities["news.example.com"] = affinityEntry{siteID: "one", expiresAt: h.clock().Add(time.Minute)}
	h.Server.mu.Unlock()
	_, viaMulti, _, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://news.example.com/a", Kind: classify.KindPage},
			{ID: "1", URL: "https://shop.example.com/b", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	if err != nil || viaMulti != "agent:two" {
		t.Errorf("multi-host batch dispatched to cooled node one: via=%q err=%v", viaMulti, err)
	}
}

func TestSharedHostWaitAcrossCalls(t *testing.T) {
	// Finding #8: Call 1 (10s budget) hits 429 Retry-After: 40 on node one and stops OverBudget;
	// Call 2 (60s budget) arriving immediately must wait out the ~40s host wait before asking node two.
	h := startTwoNodes(t, func(node string, _ *http.Request, w http.ResponseWriter) error {
		if node == "one" {
			w.Header().Set("Retry-After", "40")
			http.Error(w, "Slow down", http.StatusTooManyRequests)
			return nil
		}
		return bikeShop(w)
	})
	if _, via, _, err := h.get(t, "", 10, "shop.example.com/a"); err != nil || via != "agent:one" || h.waited != 0 {
		t.Fatalf("call 1: via=%q waited=%v err=%v", via, h.waited, err)
	}
	reply, via, _, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 60,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/b", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if err != nil || via != "agent:two" || reply.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("call 2: via=%q err=%v reply=%+v", via, err, reply)
	}
	if h.waited < 35*time.Second || h.waited > 41*time.Second {
		t.Errorf("call 2 did not wait out shared host rate limit: waited=%v", h.waited)
	}
}
