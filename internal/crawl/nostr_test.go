package crawl

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// relayCrawler returns a crawler whose every connection goes to a stand-in relay, and the questions the relay got.
func relayCrawler(t *testing.T) (*Crawler, *[]string) {
	t.Helper()
	asked := &[]string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Upgrade") == "" {
			w.Header().Set("Content-Type", "application/nostr+json")
			_, _ = io.WriteString(w, `{"name":"Example Relay","description":"A relay for tests","supported_nips":[1,11]}`)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, msg, err := conn.Read(ctx)
		if err != nil {
			return
		}
		*asked = append(*asked, string(msg))
		for _, frame := range []string{
			`["EVENT","ef-nostr",{"id":"` + strings.Repeat("a", 64) + `","pubkey":"` + strings.Repeat("b", 64) + `","created_at":1760000000,"kind":1,"tags":[],"content":"Hello from the relay","sig":""}]`,
			`["EOSE","ef-nostr"]`,
		} {
			_ = conn.Write(ctx, websocket.MessageText, []byte(frame))
		}
		_, _, _ = conn.Read(ctx) // the CLOSE message
	}))
	t.Cleanup(srv.Close)
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // a local test server
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	c := NewCrawler(tr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { _ = c.Close() })
	return c, asked
}

func askRelay(c *Crawler, page string) Result {
	return c.Run(context.Background(), []Request{{
		ID: "1", URL: page, Kind: classify.KindJSON, Accept: "application/nostr+json", SiteDoc: &SiteDocSpec{PageURL: page},
	}}, Options{IncludeBody: true})[0]
}

func TestNodeReadsEventsOfANostrRelay(t *testing.T) {
	c, asked := relayCrawler(t)
	res := askRelay(c, "https://nos.lol/?kinds=1&limit=5")
	var doc extract.DeclarativeFormattedDoc
	if res.Outcome != classify.OutcomeOK || res.SiteDocAdapter != nostrAdapterID || json.Unmarshal(res.SiteDoc, &doc) != nil {
		t.Fatalf("no document from the relay: %+v", res)
	}
	if !strings.Contains(doc.Markdown, "Hello from the relay") {
		t.Fatalf("the event is not in the document: %s", doc.Markdown)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0], `"limit":5`) {
		t.Fatalf("the relay was asked %q", *asked)
	}
}

func TestNodeOpensNoSocketForTheRelayPageItself(t *testing.T) {
	c, asked := relayCrawler(t)
	if res := askRelay(c, "https://nos.lol/"); res.Outcome != classify.OutcomeOK || res.SiteDoc != nil || len(*asked) != 0 {
		t.Fatalf("asked %q, result %+v", *asked, res)
	}
}
