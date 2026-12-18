package crawl

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	nostrAdapterID = "nostr-relays"
	nostrTimeout   = 5 * time.Second
	maxNostrBytes  = 512 << 10
	maxNostrEvents = 20
)

// readNostrEvents answers a page address that asks a Nostr relay for events (such as ?kinds=1). about is the relay's
// description of itself, which the node has just fetched. It returns nil when the address asks for no events.
func (c *Crawler) readNostrEvents(ctx context.Context, r Request, about []byte) json.RawMessage {
	if r.SiteDoc == nil || r.SiteDoc.Source != "" {
		return nil
	}
	twin, ok := extract.ResolveDeclarativeTwinWithOptions(r.SiteDoc.PageURL, extract.DeclarativeResolveOptions{})
	if !ok || twin.ID != nostrAdapterID {
		return nil
	}
	plan := extract.PrepareNostrNIP01(r.SiteDoc.PageURL, "", "", maxNostrEvents)
	if !plan.Enabled || !plan.OK || !sameHTTPSHost(plan.NIP11URL, r.URL) {
		return nil
	}
	if r.MinIntervalMs > 0 && c.Sleep(ctx, time.Duration(r.MinIntervalMs)*time.Millisecond) != nil {
		return nil
	}
	doc, ok := extract.FormatNostrNIP01Frames(r.SiteDoc.PageURL, plan.NIP11URL, plan.SubID, string(about), c.nostrFrames(ctx, plan), plan.MaxEvents)
	if !ok || strings.TrimSpace(doc.Markdown) == "" {
		return nil
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil
	}
	return raw
}

// nostrFrames sends the question and returns the relay's messages up to its end-of-stored-events mark, or what came
// before a limit or an error.
func (c *Crawler) nostrFrames(ctx context.Context, plan extract.NostrNIP01Plan) []string {
	ctx, cancel := context.WithTimeout(ctx, nostrTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, plan.WSSURL, &websocket.DialOptions{ //nolint:bodyclose // the library closes it
		HTTPClient: c.upgradeClient(), HTTPHeader: http.Header{"User-Agent": {c.userAgent}}, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(maxNostrBytes)
	if conn.Write(ctx, websocket.MessageText, []byte(plan.ReqFrame)) != nil {
		return nil
	}
	var frames []string
	for room, events := maxNostrBytes, 0; events < plan.MaxEvents && len(frames) < 2*plan.MaxEvents; {
		_, msg, err := conn.Read(ctx)
		if room -= len(msg); err != nil || room < 0 {
			break
		}
		var head []json.RawMessage
		var kind, sub string
		if json.Unmarshal(msg, &head) != nil || len(head) < 2 || json.Unmarshal(head[0], &kind) != nil || json.Unmarshal(head[1], &sub) != nil || sub != plan.SubID {
			frames = append(frames, string(msg))
			continue
		}
		if kind == "EOSE" || kind == "CLOSED" {
			break
		}
		if kind == "EVENT" {
			events++
		}
		frames = append(frames, string(msg))
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte(plan.CloseFrame))
	_ = conn.Close(websocket.StatusNormalClosure, "")
	return frames
}

// upgradeClient is the crawler's HTTP client, with its address checks, limited to HTTP/1.1: a WebSocket cannot start
// on HTTP/2. It follows no redirects.
func (c *Crawler) upgradeClient() *http.Client {
	client := *c.client
	if tr, ok := c.client.Transport.(*http.Transport); ok {
		tr = tr.Clone()
		tr.ForceAttemptHTTP2, tr.DisableKeepAlives = false, true
		tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		if tr.TLSClientConfig != nil {
			tr.TLSClientConfig.NextProtos = []string{"http/1.1"}
		}
		client.Transport = tr
	}
	return &client
}
