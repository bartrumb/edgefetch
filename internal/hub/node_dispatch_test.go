package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/coder/websocket"
)

func (s *Server) hasConnectedCandidate(host, preferredSite string, needsBrowser bool) bool {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.agents {
		if preferredSite != "" && sess.siteID != preferredSite {
			continue
		}
		if needsBrowser && !sess.hasCapability("browser-v1") {
			continue
		}
		if preferredSite == "" && host != "" {
			until := s.cooldowns[coolingKey(sess.siteID, host)]
			if sess.publicIP != "" {
				until = later(until, s.cooldowns[coolingKey(nodecall.AddressKey(sess.publicIP), host)])
			}
			if now.Before(until) {
				continue
			}
		}
		return true
	}
	return false
}

func (s *Server) pickAgent(job agent.JobShape, host, preferredSite string, needsBrowser bool, exclude map[string]bool) (*agentSession, *agent.JobShape) {
	req := nodecall.Request{Host: host, NeedsBrowser: needsBrowser, MayRender: job.MayRender || needsBrowser}
	var tried [][]string
	if len(exclude) > 0 {
		tried = [][]string{slices.Collect(maps.Keys(exclude))}
	}
	plan := s.assignRound([]nodecall.Request{req}, []int{0}, tried, preferredSite, time.Time{}, nil, time.Time{}, 0)
	if len(plan.claimed) == 0 {
		return nil, nil
	}
	return plan.claimed[0].sess, plan.claimed[0].slot
}

func (s *Server) dispatchToSession(ctx context.Context, sess *agentSession, slot *agent.JobShape, call crawl.FetchCall, traceMap map[string]string) (crawl.FetchReply, error) {
	rep, _, err := s.dispatchToSessionRaw(ctx, sess, slot, call, traceMap)
	return rep, err
}

func (s *Server) allCoolingUntil(host string, needsBrowser bool) time.Time {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var first time.Time
	for _, sess := range s.agents {
		if needsBrowser && !sess.hasCapability("browser-v1") {
			continue
		}
		until := s.cooldowns[coolingKey(sess.siteID, host)]
		if sess.publicIP != "" {
			until = later(until, s.cooldowns[coolingKey(nodecall.AddressKey(sess.publicIP), host)])
		}
		if !now.Before(until) {
			return time.Time{}
		}
		if first.IsZero() || until.Before(first) {
			first = until
		}
	}
	return first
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
	h.Server.mu.Lock()
	h.affinities["news.example.com"] = affinityEntry{siteID: "one", expiresAt: h.clock().Add(time.Minute)}
	h.Server.mu.Unlock()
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
	if status != http.StatusTooManyRequests || dispatchErrorBody(err)["error"] != "all_agents_rate_limited" {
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
	if status != http.StatusTooManyRequests || dispatchErrorBody(err)["error"] != "all_agents_rate_limited" {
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
	// A 429 verdict or a transport/timeout failure must clear the host's pin on that node.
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
	// An empty-outcome 429 WAF challenge page must be classified as a challenge and never retried on another node.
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
	// Concurrent agent_hello capability updates must remain race-free with dispatch reads.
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
	// A node returning RetryAfterMs=295000 on a 180s call must stop OverBudget (no retry on node two)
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

	// A shorter 429 on explicit site="one" must not shorten an existing longer cooldown.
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

	// HTTP /fetch and /v1/scrape return 429 + all_agents_rate_limited + Retry-After header (no extra JSON retryAfter field on /v1/scrape).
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
	if _, hasExtra := scrapeBody["retryAfter"]; hasExtra {
		t.Errorf("/v1/scrape must not add extra retryAfter JSON field: %v", scrapeBody)
	}
	if ra, err := strconv.Atoi(scrapeRec.Header().Get("Retry-After")); err != nil || ra <= 0 {
		t.Errorf("/v1/scrape missing Retry-After header: %q (body=%v)", scrapeRec.Header().Get("Retry-After"), scrapeBody)
	}

	// target="container" with FallbackCrawler==nil must return 503, not 429.
	_, _, containerStatus, _ := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/c", Kind: classify.KindPage}},
	}, "container", "", nil)
	if containerStatus != http.StatusServiceUnavailable {
		t.Errorf("target=container with no local crawler: status=%d, want 503", containerStatus)
	}

	// via() preserves agent: after peer: or local-hub.
	dVia := &nodeDispatch{by: []string{"peer:hub2.example:8443", "agent:one", "agent:two"}}
	if got := dVia.via(); got != "peer:hub2.example:8443+agent:one+two" {
		t.Errorf("via() = %q, want peer:hub2.example:8443+agent:one+two", got)
	}

	// partFor() tightens MaxSeconds even when call.MaxSeconds == 0.
	dZero := newNodeDispatch(context.Background(), h.Server, crawl.FetchCall{
		Requests: []crawl.Request{{ID: "0", URL: "https://news.example.com/a", Kind: classify.KindPage}},
	}, "", nil, false)
	dZero.deadline = time.Now().Add(18 * time.Second)
	if got := dZero.partFor(dZero.pending).MaxSeconds; got <= 0 || got > 20 {
		t.Errorf("partFor().MaxSeconds for default-budget call = %d, want in (0, 20]", got)
	}

	// Multi-host batch splits across nodes: news goes to pinned node one while shop avoids cooled node one and goes to node two.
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
	if err != nil || viaMulti != "agent:one+two" {
		t.Errorf("multi-host batch split: via=%q err=%v, want agent:one+two", viaMulti, err)
	}
	if nodes := h.nodesThatAsked("shop.example.com/b"); !slices.Equal(nodes, []string{"two"}) {
		t.Errorf("cooled node one was asked for shop.example.com/b: %v", nodes)
	}
}

func TestSharedHostWaitAcrossCalls(t *testing.T) {
	// Call 1 (10s budget) hits 429 Retry-After: 40 on node one and stops OverBudget;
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

func TestMultiHostBatchSplitsAndPreservesPerHostPins(t *testing.T) {
	// Node one cooling on shop.example.com and node two cooling on news.example.com:
	// a single call requesting both hosts splits via nodecall.Assign and succeeds.
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		return bikeShop(w)
	})
	now := h.clock()
	h.Server.mu.Lock()
	h.cooldowns[coolingKey("one", "shop.example.com")] = now.Add(5 * time.Minute)
	h.cooldowns[coolingKey("two", "news.example.com")] = now.Add(5 * time.Minute)
	h.Server.mu.Unlock()

	reply, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://news.example.com/a", Kind: classify.KindPage},
			{ID: "1", URL: "https://shop.example.com/b", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	if err != nil || status != http.StatusOK || via != "agent:one+two" {
		t.Fatalf("split multi-host batch: status=%d via=%q err=%v", status, via, err)
	}
	if reply.Results[0].Outcome != classify.OutcomeOK || reply.Results[1].Outcome != classify.OutcomeOK {
		t.Fatalf("unexpected split results: %+v", reply.Results)
	}
	if got := h.nodesThatAsked("news.example.com/a"); !slices.Equal(got, []string{"one"}) {
		t.Errorf("news asked by %v, want [one]", got)
	}
	if got := h.nodesThatAsked("shop.example.com/b"); !slices.Equal(got, []string{"two"}) {
		t.Errorf("shop asked by %v, want [two]", got)
	}

	// Per-host pins stay intact when hostA's pinned node (one) is busy and hostB's pinned node (two) is idle:
	// two handles both requests, yet hostA stays pinned to one and hostB stays pinned to two.
	h.Server.mu.Lock()
	clear(h.cooldowns)
	h.affinities["alpha.example.com"] = affinityEntry{siteID: "one", expiresAt: now.Add(10 * time.Minute)}
	h.affinities["beta.example.com"] = affinityEntry{siteID: "two", expiresAt: now.Add(10 * time.Minute)}
	busyJob := &agent.JobShape{Keys: []string{"site:alpha.example.com"}}
	h.agents["one"].mu.Lock()
	h.agents["one"].running = append(h.agents["one"].running, busyJob)
	h.agents["one"].mu.Unlock()
	h.Server.mu.Unlock()
	defer h.agents["one"].release(busyJob)

	_, viaBusy, statusBusy, errBusy := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://alpha.example.com/1", Kind: classify.KindPage},
			{ID: "1", URL: "https://beta.example.com/2", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	if errBusy != nil || statusBusy != http.StatusOK || viaBusy != "agent:two" {
		t.Fatalf("busy spillover: status=%d via=%q err=%v", statusBusy, viaBusy, errBusy)
	}
	h.Server.mu.Lock()
	pinA := h.affinities["alpha.example.com"].siteID
	pinB := h.affinities["beta.example.com"].siteID
	h.Server.mu.Unlock()
	if pinA != "one" || pinB != "two" {
		t.Fatalf("pins after spillover = (alpha:%q, beta:%q), want (one, two)", pinA, pinB)
	}
}

func TestHostWaitWakeupRecheckFastFailCancelAndCeiling(t *testing.T) {
	// 1. Wakeup re-check: hostWaits extended during sleep causes a second wait before dispatch.
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		return bikeShop(w)
	})
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var fakeNow time.Time = base
	var clockMu sync.Mutex
	h.Server.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	extended := false
	h.Server.sleep = func(_ context.Context, d time.Duration) error {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		cur := fakeNow
		clockMu.Unlock()
		h.mu.Lock()
		h.waited += d
		h.mu.Unlock()
		if !extended {
			extended = true
			h.Server.mu.Lock()
			h.hostWaits["shop.example.com"] = cur.Add(15 * time.Second)
			h.Server.mu.Unlock()
		}
		return nil
	}
	h.Server.mu.Lock()
	h.hostWaits["shop.example.com"] = base.Add(10 * time.Second)
	h.Server.mu.Unlock()

	reply, _, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 60,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/recheck", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if err != nil || status != http.StatusOK || reply.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("wakeup re-check failed: status=%d err=%v reply=%+v", status, err, reply)
	}
	if h.waited != 25*time.Second {
		t.Fatalf("expected 10s + 15s = 25s wait across extension, got %v", h.waited)
	}

	// 2. Over-budget hostWait fast-fails immediately (no 10s busy wait) with exact ceiling seconds (10s -> 10).
	clockMu.Lock()
	now := fakeNow
	clockMu.Unlock()
	h.Server.mu.Lock()
	h.hostWaits["exact.example.com"] = now.Add(10 * time.Second)
	h.Server.mu.Unlock()
	startReal := time.Now()
	_, _, statusExact, errExact := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 5,
		Requests:   []crawl.Request{{ID: "0", URL: "https://exact.example.com/a", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if elapsed := time.Since(startReal); elapsed > time.Second {
		t.Fatalf("over-budget hostWait took %v (should fast-fail)", elapsed)
	}
	if statusExact != http.StatusTooManyRequests || retryAfterSeconds(errExact) != 10 {
		t.Fatalf("exact 10s wait: status=%d retryAfter=%d err=%v (want 429, 10)", statusExact, retryAfterSeconds(errExact), errExact)
	}
	if wholeSeconds(10*time.Second+time.Millisecond) != 11 {
		t.Fatalf("wholeSeconds(10.001s) = %d, want 11", wholeSeconds(10*time.Second+time.Millisecond))
	}

	// 3. Context cancellation during hostWait returns 503, not 429.
	h.Server.sleep = sleepFor
	h.Server.mu.Lock()
	h.hostWaits["cancel.example.com"] = now.Add(10 * time.Second)
	h.Server.mu.Unlock()
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	_, _, statusCancel, _ := h.DispatchOrFallback(cancelCtx, crawl.FetchCall{
		MaxSeconds: 60,
		Requests:   []crawl.Request{{ID: "0", URL: "https://cancel.example.com/a", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if statusCancel != http.StatusServiceUnavailable {
		t.Fatalf("canceled during hostWait: status=%d, want 503", statusCancel)
	}

	// 4. Busy timeout when all nodes are occupied returns 503, not 429, and respects call deadline.
	busy1 := &agent.JobShape{Keys: []string{"site:free.example.com"}}
	busy2 := &agent.JobShape{Keys: []string{"site:free.example.com"}}
	h.agents["one"].mu.Lock()
	h.agents["one"].running = append(h.agents["one"].running, busy1)
	h.agents["one"].mu.Unlock()
	h.agents["two"].mu.Lock()
	h.agents["two"].running = append(h.agents["two"].running, busy2)
	h.agents["two"].mu.Unlock()
	defer func() {
		h.agents["one"].release(busy1)
		h.agents["two"].release(busy2)
	}()
	h.Server.now = nil // use real clock so deadline expires in 1s
	busyStart := time.Now()
	_, _, statusBusy, _ := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 1,
		Requests:   []crawl.Request{{ID: "0", URL: "https://free.example.com/a", Kind: classify.KindPage}},
	}, "agent", "", nil)
	if statusBusy != http.StatusServiceUnavailable {
		t.Fatalf("busy timeout: status=%d, want 503", statusBusy)
	}
	if elapsed := time.Since(busyStart); elapsed > 3*time.Second {
		t.Fatalf("busy timeout exceeded 1s call deadline: took %v", elapsed)
	}
}

func TestFallbackCrawlerHonorsHostWaits(t *testing.T) {
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	var hits int
	local := crawl.NewCrawler(hubRTFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, ".txt") {
			http.NotFound(w, r)
			return w.Result(), nil
		}
		hits++
		_ = bikeShop(w)
		return w.Result(), nil
	}), crawl.PublicHTTPS, crawl.DefaultUserAgent, silent)
	local.Sleep = func(context.Context, time.Duration) error { return nil }

	s := NewServer(Config{FallbackCrawler: local, Logger: silent})
	defer s.Close()
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fakeNow := base
	var waited time.Duration
	s.now = func() time.Time { return fakeNow }
	s.sleep = func(_ context.Context, d time.Duration) error {
		fakeNow = fakeNow.Add(d)
		waited += d
		return nil
	}

	// Over-budget hostWait blocks FallbackCrawler with 429 and zero origin hits.
	s.mu.Lock()
	s.hostWaits["shop.example.com"] = base.Add(120 * time.Second)
	s.mu.Unlock()
	_, _, status, err := s.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/a", Kind: classify.KindPage}},
	}, "auto", "", nil)
	if status != http.StatusTooManyRequests || retryAfterSeconds(err) != 120 || hits != 0 {
		t.Fatalf("over-budget fallback: status=%d retryAfter=%d hits=%d err=%v", status, retryAfterSeconds(err), hits, err)
	}

	// In-budget hostWait sleeps first, then succeeds via local-hub.
	s.mu.Lock()
	s.hostWaits["shop.example.com"] = base.Add(5 * time.Second)
	s.mu.Unlock()
	reply, via, status, err := s.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/b", Kind: classify.KindPage}},
	}, "auto", "", nil)
	if err != nil || status != http.StatusOK || via != "local-hub" || reply.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("in-budget fallback: status=%d via=%q err=%v reply=%+v", status, via, err, reply)
	}
	if waited != 5*time.Second || hits != 1 {
		t.Fatalf("expected 5s wait and 1 hit, got waited=%v hits=%d", waited, hits)
	}
}

func TestFeed429CooldownUnpinsAndPeerHTTP429CoolsPeer(t *testing.T) {
	// 1. KindFeed 429 cools node, sets hostWait, and unpins host.
	h := startTwoNodes(t, func(node string, _ *http.Request, w http.ResponseWriter) error {
		if node == "one" {
			w.Header().Set("Retry-After", "90")
			http.Error(w, "Slow down", http.StatusTooManyRequests)
			return nil
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, `{"products":[]}`)
		return err
	})
	h.Server.mu.Lock()
	h.affinities["shop.example.com"] = affinityEntry{siteID: "one", expiresAt: h.clock().Add(time.Minute)}
	h.Server.mu.Unlock()
	reply, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/products.json?page=2", Kind: classify.KindFeed}},
	}, "agent", "", nil)
	if err != nil || status != http.StatusOK || via != "agent:one" || reply.Results[0].Status != http.StatusTooManyRequests {
		t.Fatalf("feed 429: status=%d via=%q err=%v reply=%+v", status, via, err, reply)
	}
	h.Server.mu.Lock()
	pin, pinned := h.affinities["shop.example.com"]
	coolUntil := h.cooldowns[coolingKey("one", "shop.example.com")]
	waitUntil := h.hostWaits["shop.example.com"]
	h.Server.mu.Unlock()
	if pinned && pin.siteID == "one" {
		t.Fatalf("feed 429 left node one pinned: %+v", pin)
	}
	if time.Until(coolUntil) < 5*time.Minute || time.Until(waitUntil) < 80*time.Second {
		t.Fatalf("feed 429 missing cooldown/hostWait: cool=%v wait=%v", time.Until(coolUntil), time.Until(waitUntil))
	}

	// 2. Peer hub returning HTTP 429 cools that peer so subsequent calls skip it.
	var peerHits int
	peer429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		peerHits++
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer peer429.Close()

	s := NewServer(Config{PeerURLs: []string{peer429.URL}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()
	_, _, _, _ = s.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 5,
		Requests:   []crawl.Request{{ID: "0", URL: "https://peer429.example.com/a", Kind: classify.KindPage}},
	}, "auto", "", nil)
	if peerHits != 1 {
		t.Fatalf("expected 1 hit to 429 peer, got %d", peerHits)
	}
	if time.Until(s.peerCoolingUntil("peer:"+peer429.URL, "peer429.example.com")) < 5*time.Minute {
		t.Fatalf("peer HTTP 429 did not cool peer: %v", s.cooldowns)
	}
	_, _, _, _ = s.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 5,
		Requests:   []crawl.Request{{ID: "0", URL: "https://peer429.example.com/b", Kind: classify.KindPage}},
	}, "auto", "", nil)
	if peerHits != 1 {
		t.Fatalf("cooled 429 peer was hit again: hits=%d", peerHits)
	}
}

func TestWaitForIdleRoundMixedClaimedAndHostWaitDoesNotLeakSlot(t *testing.T) {
	// If waitForIdleRound returns a plan with both a claimed batch and a host wait on another batch,
	// askNodes must dispatch the claimed batch instead of sleeping and leaking its slot.
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		return bikeShop(w)
	})
	h.Server.sleep = sleepFor
	h.Server.now = nil

	busy1 := &agent.JobShape{Keys: []string{"site:alpha.example.com", "site:beta.example.com"}}
	busy2 := &agent.JobShape{Keys: []string{"site:alpha.example.com", "site:beta.example.com"}}
	h.Server.mu.Lock()
	sess1 := h.agents["one"]
	sess2 := h.agents["two"]
	h.affinities["alpha.example.com"] = affinityEntry{siteID: "one", expiresAt: time.Now().Add(time.Minute)}
	h.affinities["beta.example.com"] = affinityEntry{siteID: "two", expiresAt: time.Now().Add(time.Minute)}
	sess1.mu.Lock()
	sess1.running = append(sess1.running, busy1)
	sess1.mu.Unlock()
	sess2.mu.Lock()
	sess2.running = append(sess2.running, busy2)
	sess2.mu.Unlock()
	h.Server.mu.Unlock()

	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(60 * time.Millisecond)
		h.Server.mu.Lock()
		h.hostWaits["beta.example.com"] = time.Now().Add(200 * time.Millisecond)
		h.Server.mu.Unlock()
		sess1.release(busy1)
		sess2.release(busy2)
	}()

	started := time.Now()
	reply, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://alpha.example.com/1", Kind: classify.KindPage},
			{ID: "1", URL: "https://beta.example.com/2", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	<-released
	if err != nil || status != http.StatusOK || len(reply.Results) != 2 || via != "agent:one+two" {
		t.Fatalf("mixed waitForIdleRound dispatch failed: status=%d via=%q err=%v reply=%+v", status, via, err, reply)
	}
	if elapsed := time.Since(started); elapsed < 180*time.Millisecond {
		t.Fatalf("expected >= 180ms waiting for busy release + beta hostWait, took %v", elapsed)
	}
	for _, sess := range []*agentSession{sess1, sess2} {
		sess.mu.Lock()
		leaked := len(sess.running)
		sess.mu.Unlock()
		if leaked != 0 {
			t.Fatalf("node %s leaked %d running slot(s) after mixed waitForIdleRound", sess.siteID, leaked)
		}
	}
}

func TestPartialMultiHostBatchWaitsForBusyNodeInRoundTwo(t *testing.T) {
	// Round 1 dispatches beta on idle node two while node one (the only non-cooling node for alpha) is busy.
	// Round 2 must still enter waitForIdleRound for unanswered alpha even though beta was already tried.
	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		return bikeShop(w)
	})
	h.Server.sleep = sleepFor
	h.Server.now = nil

	busy := &agent.JobShape{Keys: []string{"site:alpha.example.com"}}
	h.Server.mu.Lock()
	sess1 := h.agents["one"]
	h.cooldowns[coolingKey("two", "alpha.example.com")] = time.Now().Add(5 * time.Minute)
	sess1.mu.Lock()
	sess1.running = append(sess1.running, busy)
	sess1.mu.Unlock()
	h.Server.mu.Unlock()

	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(60 * time.Millisecond)
		sess1.release(busy)
	}()

	reply, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://alpha.example.com/1", Kind: classify.KindPage},
			{ID: "1", URL: "https://beta.example.com/2", Kind: classify.KindPage},
		},
	}, "agent", "", nil)
	<-released
	if err != nil || status != http.StatusOK || via != "agent:one+two" || len(reply.Results) != 2 {
		t.Fatalf("partial batch round-2 wait failed: status=%d via=%q err=%v reply=%+v", status, via, err, reply)
	}
}

func TestRequestsOfSiteDocPrefersSiteDocCapableNode(t *testing.T) {
	reqs := agent.RequestsOf(crawl.FetchCall{
		Requests: []crawl.Request{
			{ID: "0", URL: "https://feed.example.com/a.json", Kind: classify.KindJSON, SiteDoc: &crawl.SiteDocSpec{PageURL: "https://feed.example.com/"}},
			{ID: "1", URL: "https://feed.example.com/b.json", Kind: classify.KindJSON},
		},
	})
	if !reqs[0].SiteDoc || reqs[1].SiteDoc {
		t.Fatalf("RequestsOf SiteDoc = [%v, %v], want [true, false]", reqs[0].SiteDoc, reqs[1].SiteDoc)
	}

	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, `{"ok":true}`)
		return err
	})
	h.Server.mu.Lock()
	sess1, sess2 := h.agents["one"], h.agents["two"]
	sess1.mu.Lock()
	sess1.capabilities = []string{"http2"}
	sess1.lastJobAt = time.Now().Add(-10 * time.Minute)
	sess1.mu.Unlock()
	sess2.mu.Lock()
	sess2.capabilities = []string{"http2", "site-doc-v1"}
	sess2.lastJobAt = time.Now().Add(-1 * time.Minute)
	sess2.mu.Unlock()
	h.Server.mu.Unlock()

	_, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests: []crawl.Request{
			{ID: "0", URL: "https://feed.example.com/a.json", Kind: classify.KindJSON, SiteDoc: &crawl.SiteDocSpec{PageURL: "https://feed.example.com/"}},
		},
	}, "agent", "", nil)
	if err != nil || status != http.StatusOK || via != "agent:two" {
		t.Fatalf("SiteDoc request routed to %q (status=%d err=%v), want agent:two", via, status, err)
	}
}

func TestHandleCallerFetchReadRaw429SendsRetryAfterAndSubMsCooling(t *testing.T) {
	s := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer s.Close()

	// Part 1: POST /fetch hitting ReadRaw's Wikipedia hourly limit inside requests[] must return 429 with Retry-After: 60.
	reqs := make([]map[string]any, extract.DefaultWikipediaHourlyArticleLimit+1)
	for i := range reqs {
		reqs[i] = map[string]any{"id": strconv.Itoa(i), "url": "https://xh.wikipedia.org/wiki/Bicycle", "kind": "page"}
	}
	payload, _ := json.Marshal(map[string]any{"maxSeconds": 10, "requests": reqs})
	req := httptest.NewRequest(http.MethodPost, "/fetch?target=agent", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+setOwnerTok)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("/fetch Wikipedia limit status = %d, want 429 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("/fetch ReadRaw 429 Retry-After = %q, want 60", got)
	}

	// Part 2: Sub-millisecond cooling wait must still yield RetryAfterSec >= 1 on 429.
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }
	d := &nodeDispatch{
		s:            s,
		askedNodes:   true,
		allCooling:   true,
		coolingUntil: now.Add(500 * time.Microsecond),
	}
	_, _, status, err := d.noNode()
	var refusal *nodecall.Refusal
	if status != http.StatusTooManyRequests || !errors.As(err, &refusal) || refusal.RetryAfterSec < 1 {
		t.Fatalf("sub-ms cooling noNode() = status %d err %v refusal %+v, want 429 with RetryAfterSec >= 1", status, err, refusal)
	}
}

func TestTargetAgentWaitsForBusyNodeWhenFallbackCrawlerConfigured(t *testing.T) {
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	var fallbackHits atomic.Int32
	local := crawl.NewCrawler(hubRTFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, ".txt") {
			http.NotFound(w, r)
			return w.Result(), nil
		}
		fallbackHits.Add(1)
		_ = bikeShop(w)
		return w.Result(), nil
	}), crawl.PublicHTTPS, crawl.DefaultUserAgent, silent)
	local.Sleep = func(context.Context, time.Duration) error { return nil }

	h := startTwoNodes(t, func(_ string, _ *http.Request, w http.ResponseWriter) error {
		return bikeShop(w)
	})
	h.Server.cfg.FallbackCrawler = local
	h.Server.sleep = sleepFor
	h.Server.now = nil

	// Occupy both nodes for shop.example.com (overlapping site key makes both nodes busy regardless of maxJobs).
	busy1 := &agent.JobShape{Keys: []string{"site:shop.example.com"}}
	busy2 := &agent.JobShape{Keys: []string{"site:shop.example.com"}}
	h.Server.mu.Lock()
	sess1, sess2 := h.agents["one"], h.agents["two"]
	sess1.mu.Lock()
	sess1.running = append(sess1.running, busy1)
	sess1.mu.Unlock()
	sess2.mu.Lock()
	sess2.running = append(sess2.running, busy2)
	sess2.mu.Unlock()
	h.Server.mu.Unlock()
	defer sess2.release(busy2)

	// Sub-case A: target="agent" must wait for a busy node to free up even when FallbackCrawler is configured,
	// and must never invoke FallbackCrawler.
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(60 * time.Millisecond)
		sess1.release(busy1)
	}()

	reply, via, status, err := h.DispatchOrFallback(context.Background(), crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/agent-wait", Kind: classify.KindPage}},
	}, "agent", "", nil)
	<-released
	if err != nil || status != http.StatusOK || via != "agent:one" || len(reply.Results) != 1 || reply.Results[0].Outcome != classify.OutcomeOK || fallbackHits.Load() != 0 {
		t.Fatalf("target=agent with FallbackCrawler: status=%d via=%q fallbackHits=%d err=%v reply=%+v", status, via, fallbackHits.Load(), err, reply)
	}

	// Sub-case B: target="auto" with FallbackCrawler configured still spills over immediately to local-hub when all nodes are busy.
	// A 3s context timeout with MaxSeconds=10 allows the 1s cross-call politeness pause from Sub-case A while ensuring any
	// accidental 10s busy-wait expires autoCtx before local runs.
	sess1.mu.Lock()
	sess1.running = append(sess1.running, busy1)
	sess1.mu.Unlock()
	defer sess1.release(busy1)

	autoCtx, cancelAuto := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelAuto()
	replyAuto, viaAuto, statusAuto, errAuto := h.DispatchOrFallback(autoCtx, crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/auto-spill", Kind: classify.KindPage}},
	}, "auto", "", nil)
	if errAuto != nil || statusAuto != http.StatusOK || viaAuto != "local-hub" || len(replyAuto.Results) != 1 || replyAuto.Results[0].Outcome != classify.OutcomeOK || fallbackHits.Load() != 1 {
		t.Fatalf("target=auto with busy nodes and FallbackCrawler: status=%d via=%q fallbackHits=%d err=%v reply=%+v", statusAuto, viaAuto, fallbackHits.Load(), errAuto, replyAuto)
	}
}

func TestNodeDispatchFloorsPauseMsAtDefault(t *testing.T) {
	srv := &Server{}
	d := newNodeDispatch(context.Background(), srv, crawl.FetchCall{
		MaxSeconds: 10,
		Options:    crawl.Options{IncludeBody: true, PauseMs: 1},
		Requests:   []crawl.Request{{ID: "0", URL: "https://shop.example.com/a", Kind: classify.KindPage}},
	}, "", nil, false)
	if d.call.Options.PauseMs != int(nodecall.DefaultPauseMs) {
		t.Fatalf("newNodeDispatch PauseMs = %d, want %d", d.call.Options.PauseMs, nodecall.DefaultPauseMs)
	}
	part := d.partFor([]int{0})
	if part.Options.PauseMs != int(nodecall.DefaultPauseMs) {
		t.Fatalf("partFor PauseMs = %d, want %d", part.Options.PauseMs, nodecall.DefaultPauseMs)
	}
}

func TestAssignRoundRecordsDispatchPacingAndClearsOnUnreached(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	h := &Server{
		agents:       map[string]*agentSession{},
		cooldowns:    map[string]time.Time{},
		hostWaits:    map[string]time.Time{},
		hostPaceOnly: map[string]time.Time{},
		affinities:   map[string]affinityEntry{},
		siteStats:    map[string]fleet.Stats{},
		now:          func() time.Time { return now },
	}
	sess := &agentSession{siteID: "one", maxJobs: 4}
	h.agents["one"] = sess

	reqs := []nodecall.Request{{Host: "shop.example.com"}}
	plan1 := h.assignRound(reqs, []int{0}, nil, "", now.Add(10*time.Second), nil, now, 0)
	if len(plan1.claimed) != 1 {
		t.Fatalf("first assignRound claimed %d batches, want 1", len(plan1.claimed))
	}
	// Release slot so plan2 proves dispatch-time hostWaits (not slot busyness) paces the second request.
	sess.release(plan1.claimed[0].slot)
	// Dispatch-time pacing must block a second concurrent request to the same host even before the first replies.
	plan2 := h.assignRound(reqs, []int{0}, nil, "", now.Add(10*time.Second), nil, now, 0)
	if len(plan2.claimed) != 0 || plan2.waitUntil.IsZero() || !plan2.waitUntil.After(now) {
		t.Fatalf("second concurrent assignRound should wait on hostWaits, got claimed=%d waitUntil=%v", len(plan2.claimed), plan2.waitUntil)
	}
	// A dial/transport failure (Status == 0, never reached the origin) must clear the dispatch-time polite-only pause.
	h.rememberVerdicts(sess, reqs, []int{0}, []crawl.Result{{Status: 0, Outcome: classify.OutcomeError}}, []nodecall.Judged{{Verdict: nodecall.Verdict{Unpin: true}}})
	planAfter := h.assignRound(reqs, []int{0}, nil, "", now.Add(10*time.Second), nil, now, 0)
	if len(planAfter.claimed) != 1 {
		t.Fatalf("assignRound after unreached Status=0 failure should proceed immediately, got claimed=%d waitUntil=%v", len(planAfter.claimed), planAfter.waitUntil)
	}
}

func TestAssignRoundStickyAffinitySharedAcrossWWWAndRespectsPauseMs(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	h := &Server{
		agents:       map[string]*agentSession{},
		cooldowns:    map[string]time.Time{},
		hostWaits:    map[string]time.Time{},
		hostPaceOnly: map[string]time.Time{},
		affinities:   map[string]affinityEntry{},
		siteStats:    map[string]fleet.Stats{},
		now:          func() time.Time { return now },
	}
	h.agents["node-a"] = &agentSession{siteID: "node-a", maxJobs: 4, publicIP: "198.51.100.1"}
	h.agents["node-b"] = &agentSession{siteID: "node-b", maxJobs: 4, publicIP: "198.51.100.2"}

	// First request to www.shop.example.com with pauseMs=3000 must populate canonical apex affinity and record 3s hostWaits.
	plan1 := h.assignRound([]nodecall.Request{{Host: "www.shop.example.com"}}, []int{0}, nil, "", now.Add(10*time.Second), nil, now, 3000)
	if len(plan1.claimed) != 1 {
		t.Fatalf("first assignRound claimed %d batches, want 1", len(plan1.claimed))
	}
	pinnedSite := plan1.claimed[0].sess.siteID
	if got := h.affinities["shop.example.com"].siteID; got != pinnedSite {
		t.Fatalf("affinities[shop.example.com] = %q, want %q", got, pinnedSite)
	}
	if gotWait := h.hostWaits["www.shop.example.com"].Sub(now); gotWait != 3*time.Second {
		t.Fatalf("hostWaits[www.shop.example.com] = %v, want 3s", gotWait)
	}
	plan1.claimed[0].sess.release(plan1.claimed[0].slot)

	// Mark pinnedSite as more recently used so without sticky affinity the other node would be picked.
	h.siteStats[pinnedSite] = fleet.Stats{LastJobAt: now.Add(time.Minute).UnixMilli()}
	plan2 := h.assignRound([]nodecall.Request{{Host: "shop.example.com"}}, []int{0}, nil, "", now.Add(10*time.Second), nil, now, 0)
	if len(plan2.claimed) != 1 {
		t.Fatalf("second assignRound claimed %d batches, want 1", len(plan2.claimed))
	}
	if got := plan2.claimed[0].sess.siteID; got != pinnedSite {
		t.Fatalf("apex shop.example.com routed to %q, want sticky pinned node %q", got, pinnedSite)
	}
}
