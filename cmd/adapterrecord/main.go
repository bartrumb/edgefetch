// Command adapterrecord fetches one live page the way a node does, with robots.txt and pacing, and prints an adapter
// fixture for it. `npm run adapter:test -- <id> <url> --record` runs it, removes secrets and writes the file.
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/ws"
)

// maxRecordedBytes keeps fixtures small enough to review.
const maxRecordedBytes = 64 << 10

type fixture struct {
	AdapterID              string   `json:"adapterId"`
	Mode                   string   `json:"mode"`
	InputURL               string   `json:"inputUrl"`
	ExpectedFetchURL       string   `json:"expectedFetchUrl,omitempty"`
	MockPayload            string   `json:"mockPayload"`
	ExpectTitleIncludes    string   `json:"expectTitleIncludes,omitempty"`
	ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes,omitempty"`
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: adapterrecord <adapter-id> <https://page>")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tlsCfg := ws.ClassicTLSConfig()
	transport := &http.Transport{
		Proxy:             nil,
		DialContext:       (&net.Dialer{Timeout: 10 * time.Second, Control: politeness.RejectNonPublicPeer}).DialContext,
		TLSClientConfig:   tlsCfg,
		ForceAttemptHTTP2: false,
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("EDGEFETCH_ORIGIN_HTTP2"))) {
	case "1", "true", "yes", "on":
		transport.ForceAttemptHTTP2 = true
	default:
		tlsCfg.NextProtos = []string{"http/1.1"}
		transport.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	}
	fx, markdown, err := record(ctx, transport, os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "adapterrecord:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, markdown)
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(fx); err != nil {
		fmt.Fprintln(os.Stderr, "adapterrecord:", err)
		os.Exit(1)
	}
}

// record returns the fixture, and the Markdown that the adapter makes of the whole page.
func record(ctx context.Context, transport http.RoundTripper, id, pageURL string) (fixture, string, error) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(transport, crawl.PublicHTTPS, "", log)
	defer func() { _ = crawler.Close() }()

	fx := fixture{AdapterID: id, Mode: "html", InputURL: pageURL}
	req := crawl.Request{ID: "record", URL: pageURL, Kind: classify.KindPage}
	twin, isTwin := extract.ResolveDeclarativeTwin(pageURL)
	if isTwin {
		if twin.AuthMode == "key" {
			return fx, "", errors.New("this adapter's API needs a key; write its fixture by hand")
		}
		fx.Mode, fx.ExpectedFetchURL = "twin", twin.FetchURL
		req = crawl.Request{
			ID: "record", URL: twin.FetchURL, Kind: twin.Kind, Accept: twin.Accept, Method: twin.Method,
			RequestBody: twin.RequestBody, ContentType: twin.ContentType, Headers: twin.Headers,
			UserAgentProfile: twin.UserAgentProfile, MinIntervalMs: twin.MinIntervalMs,
		}
	}
	reply := crawl.ExecuteCall(ctx, crawler, crawl.FetchCall{
		Requests: []crawl.Request{req}, MaxSeconds: 60,
		Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
	}, log)
	if len(reply.Results) != 1 {
		return fx, "", errors.New("no answer")
	}
	res := reply.Results[0]
	if res.Outcome != classify.OutcomeOK {
		return fx, "", fmt.Errorf("%s answered %s (HTTP %d) %s", req.URL, res.Outcome, res.Status, res.Problem)
	}

	// read gives a page to the adapter: which one it was, the title and the Markdown.
	read := func(page string) (string, string, string, bool) {
		if isTwin {
			doc, ok := twin.Format(page)
			if !ok || doc == nil {
				return "", "", "", false
			}
			return twin.ID, doc.Title, doc.Markdown, true
		}
		doc, ok := extract.ApplyDeclarativeHTMLExtractorLazy(page, pageURL, "", nil, false, nil)
		if !ok || doc == nil {
			return "", "", "", false
		}
		return doc.ExtractorID, doc.Title, doc.Markdown, true
	}
	adapter, title, markdown, ok := read(res.Body)
	if !ok {
		return fx, "", fmt.Errorf("the adapter reads nothing in %s", req.URL)
	}
	if fx.AdapterID = adapter; adapter != id && !strings.HasPrefix(fx.AdapterID, id+"-") {
		return fx, "", fmt.Errorf("adapter %s reads this page, not %s", fx.AdapterID, id)
	}

	if fx.MockPayload = cut(res.Body, maxRecordedBytes); fx.MockPayload != res.Body {
		if _, _, _, ok := read(fx.MockPayload); !ok { // JSON that ends early, for example
			fx.MockPayload = res.Body
			fmt.Fprintf(os.Stderr, "The page has %d KiB. Trim the fixture to what the adapter reads.\n", len(res.Body)>>10)
		}
	}
	fx.ExpectTitleIncludes = cut(title, 40)
	for _, line := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(line, "# ") {
			fx.ExpectMarkdownIncludes = []string{cut(line, 60)}
			break
		}
	}
	return fx, markdown, nil
}

// cut shortens s to at most n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
