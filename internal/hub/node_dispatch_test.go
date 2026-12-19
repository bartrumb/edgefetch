package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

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
	hub.sleep = func(_ context.Context, d time.Duration) error { hub.waited += d; return nil }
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
	h.affinities[hostOfURL(call.Requests[0].URL)] = affinityEntry{siteID: "one", expiresAt: time.Now().Add(time.Minute)}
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
	if _, _, _, err := h.get(t, "", 30, "shop.example.com/b"); err != nil {
		t.Fatal(err)
	}
	_, _, status, err := h.get(t, "", 30, "shop.example.com/c")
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
