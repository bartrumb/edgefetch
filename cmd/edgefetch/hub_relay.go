package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// relayGetenv restricts the in-process relay hub to the node's optional PDF OCR sidecar settings.
func relayGetenv(key string) string {
	switch key {
	case "PDF_OCR_URL", "PDF_OCR_TOKEN":
		return os.Getenv(key)
	default:
		return ""
	}
}

// newLocalHubRelay answers requests relayed by a hub with a full Go hub running in-process on this node, using the node's
// own crawler and URL policy. Each configured controller hub gets its own in-process hub instance and random per-controller
// token that never leaves this process, so cached state is isolated per controller while sharing the node's crawler and
// politeness limits. It acts for the caller the request names, and returns the pages it would have stored, because the
// forwarding hub serves them later.
func newLocalHubRelay(crawler *crawl.Crawler, allow func(*url.URL) error, log *slog.Logger) agent.HubRelayFunc {
	type controllerHub struct {
		srv   *hub.Server
		token string
	}
	var (
		mu   sync.Mutex
		hubs = make(map[string]*controllerHub)
	)
	getHub := func(controllerURL string) *controllerHub {
		key := strings.TrimRight(strings.TrimSpace(controllerURL), "/")
		mu.Lock()
		defer mu.Unlock()
		if inst, ok := hubs[key]; ok {
			return inst
		}
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		tok := hex.EncodeToString(b)
		inst := &controllerHub{
			token: tok,
			srv: hub.NewServer(hub.Config{
				CallerToken:     tok,
				FallbackCrawler: crawler,
				Allow:           allow,
				Logger:          log,
				// Collections live on the Cloudflare hub that forwards the request, never on the node.
				NoLocalCollections: true,
				// Only expose the node's optional OCR sidecar; never inherit search, model, or other hub settings.
				Getenv: relayGetenv,
			}),
		}
		hubs[key] = inst
		return inst
	}
	return func(ctx context.Context, req agent.RelayRequest) agent.RelayResponse {
		inst := getHub(req.ControllerURL)
		body, err := base64.StdEncoding.DecodeString(req.BodyB64)
		if err != nil {
			return relayJSONError(http.StatusBadRequest, "relay_body_not_base64")
		}
		target := "http://relay.invalid" + req.Path
		if req.RawQuery != "" {
			target += "?" + req.RawQuery
		}
		var pages relayPages
		caller := hub.RelayCaller{UserID: req.UserID, Principal: req.Principal, OfficialAPIs: officialAPIResults(req.OfficialAPIs), OnlyCached: req.OnlyCached}
		if !req.KeepNothing {
			caller.StoreArtifact = pages.add
			caller.StoreRawArtifact = pages.addRaw
		}
		if req.WantPages {
			caller.KeepPage = pages.keep
		}
		if req.SearchHub != nil {
			caller.Search = func(ctx context.Context, q jobs.WebSearchRequest) (jobs.WebSearchReply, error) {
				return searchForRelay(ctx, req.SearchHub, q)
			}
			if req.Search == "serper" {
				caller.SearchMode = req.Search
			}
		}
		caller.KeepSalaries, caller.KeepCatalog, caller.Describe = pages.keepSalaries, pages.keepCatalog, pages.describe
		if req.Company != nil {
			caller.MapsPlaces, caller.SECContact = req.Company.Places, req.Company.SECContact
		}
		if req.Crawl != nil {
			caller.CrawlStep = &hub.CrawlStep{State: req.Crawl.State, Seconds: req.Crawl.Seconds}
		}
		if len(req.RobotsBypassHosts) > 0 {
			caller.RobotsBypassHosts = mcpfed.SanitizeDispatchedRobotsBypassHosts(req.RobotsBypassHosts, false)
			ctx = crawl.WithJobRobotsBypassHosts(ctx, caller.RobotsBypassHosts)
		}
		ctx = crawl.WithSetStore(ctx, req.SetStore)
		ctx = crawl.WithReporter(hub.WithRelayCaller(ctx, caller), pages.report)
		hr, err := http.NewRequestWithContext(ctx, req.Method, target, bytes.NewReader(body))
		if err != nil {
			return relayJSONError(http.StatusBadRequest, "relay_bad_request")
		}
		for k, v := range req.Headers {
			hr.Header.Set(k, v)
		}
		hr.Header.Set("Authorization", "Bearer "+inst.token)
		hr.RemoteAddr = "127.0.0.1:0"

		rec := newCappedRecorder(agent.MaxRelayResponseBytes)
		inst.srv.ServeHTTP(rec, hr)
		if rec.overflow {
			return relayJSONError(http.StatusBadGateway, "relay_response_too_large")
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		// A company's jobs search can outlive its answer, so read everything it may still add to under the lock.
		pages.mu.Lock()
		defer pages.mu.Unlock()
		return agent.RelayResponse{
			Status:    status,
			Headers:   agent.FilterRelayResponseHeaders(rec.header),
			BodyB64:   base64.StdEncoding.EncodeToString(rec.buf.Bytes()),
			Artifacts: slices.Clone(pages.pages),
			Pages:     slices.Clone(pages.whole),
			Salaries:  pages.salaries,
			Catalog:   pages.catalog,
			Fetches:   slices.Clone(pages.fetches),
			Trace:     maps.Clone(pages.trace),
		}
	}
}

// officialAPIResults are the API answers the forwarding hub sent along, as if this node had fetched them.
func officialAPIResults(answers []agent.RelayOfficialAPI) map[string]crawl.Result {
	out := make(map[string]crawl.Result, len(answers))
	for _, a := range answers {
		outcome := classify.OutcomeOK
		if a.Truncated {
			outcome = classify.OutcomeTooLarge
		}
		out[a.URL] = crawl.Result{
			ID: "twin-1", URL: a.URL, FinalURL: a.URL, Outcome: outcome, Status: a.Status, ContentType: a.ContentType,
			Body: a.Body, Bytes: len(a.Body), Truncated: a.Truncated,
		}
	}
	return out
}

func searchForRelay(
	ctx context.Context, searchHub func(context.Context, agent.RelaySearch) (agent.RelaySearchReply, error), q jobs.WebSearchRequest,
) (jobs.WebSearchReply, error) {
	res, err := searchHub(ctx, agent.RelaySearch{Query: q.Query, MaxResults: q.MaxResults, Mode: q.Mode})
	if err != nil {
		return jobs.WebSearchReply{}, err
	}
	out := jobs.WebSearchReply{Status: res.Status, ProviderErrors: res.FailedProviders}
	for _, r := range res.Results {
		out.Hits = append(out.Hits, jobs.FallbackSearchHit{Title: r.Title, URL: r.URL, Description: r.Description, Snippet: r.Snippet})
	}
	return out, nil
}

// relayPages collects what one relayed request leaves for the forwarding hub to store.
type relayPages struct {
	mu    sync.Mutex
	pages []agent.RelayArtifact
	seen  map[string]int
	size  int
	whole []agent.RelayPage
	// salaries holds []jobs.SalaryObservation, or nil so that the reply leaves it out.
	salaries any
	catalog  *agent.RelayCatalog
	fetches  []crawl.FetchReport
	trace    map[string]any
}

func (p *relayPages) describe(attributes map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.trace == nil {
		p.trace = map[string]any{}
	}
	maps.Copy(p.trace, attributes)
}

func (p *relayPages) report(f crawl.FetchReport) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.fetches) < agent.MaxRelayFetches {
		p.fetches = append(p.fetches, f)
	}
}

// add keeps a page and returns its ID on the forwarding hub, or "" when the reply has no room for it.
func (p *relayPages) add(markdown, visibility string) string {
	sum := sha256.Sum256([]byte(markdown))
	id := "md:" + hex.EncodeToString(sum[:])
	p.mu.Lock()
	defer p.mu.Unlock()
	if i, ok := p.seen[id]; ok {
		p.pages[i].Private = p.pages[i].Private || visibility == "private"
		return id
	}
	if p.size+len(markdown) > agent.MaxRelayArtifactBytes {
		return ""
	}
	if p.seen == nil {
		p.seen = map[string]int{}
	}
	p.seen[id] = len(p.pages)
	p.size += len(markdown)
	p.pages = append(p.pages, agent.RelayArtifact{Markdown: markdown, Private: visibility == "private"})
	return id
}

// addRaw gzips raw UTF-8 text (HTML/JSON) and records it as a 64-hex raw artifact so the forwarding hub serves it
// verbatim without Markdown sanitization.
func (p *relayPages) addRaw(raw, visibility string) string {
	rawBytes := []byte(raw)
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write(rawBytes); err != nil {
		return ""
	}
	if err := zw.Close(); err != nil {
		return ""
	}
	gzBytes := gzBuf.Bytes()
	blobSum := sha256.Sum256(gzBytes)
	id := hex.EncodeToString(blobSum[:])
	contentSum := sha256.Sum256(rawBytes)
	contentSHA := hex.EncodeToString(contentSum[:])

	p.mu.Lock()
	defer p.mu.Unlock()
	if i, ok := p.seen[id]; ok {
		p.pages[i].Private = p.pages[i].Private || visibility == "private"
		return id
	}
	if p.size+len(gzBytes) > agent.MaxRelayArtifactBytes {
		return ""
	}
	if p.seen == nil {
		p.seen = map[string]int{}
	}
	p.seen[id] = len(p.pages)
	p.size += len(gzBytes)
	p.pages = append(p.pages, agent.RelayArtifact{
		RawGzipB64:    base64.StdEncoding.EncodeToString(gzBytes),
		BlobSHA256:    id,
		ContentSHA256: contentSHA,
		ContentBytes:  len(rawBytes),
		Private:       visibility == "private",
	})
	return id
}

// keep takes a whole page that was read, unless the reply has no room for it.
func (p *relayPages) keep(page hub.ReadPage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.size+len(page.Markdown) <= agent.MaxRelayArtifactBytes {
		p.size += len(page.Markdown)
		p.whole = append(p.whole, agent.RelayPage(page))
	}
}

func (p *relayPages) keepSalaries(seen []jobs.SalaryObservation) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.salaries = seen
}

func (p *relayPages) keepCatalog(products string, hashes catalog.SnapshotHashBundle) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.catalog = &agent.RelayCatalog{Products: products, Hashes: hashes}
}

func relayJSONError(status int, code string) agent.RelayResponse {
	return agent.RelayResponse{
		Status:  status,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":false,"error":"` + code + `"}`)),
	}
}

// cappedRecorder is a minimal http.ResponseWriter that buffers up to max bytes and flags anything larger.
type cappedRecorder struct {
	header   http.Header
	buf      bytes.Buffer
	status   int
	max      int
	overflow bool
}

func newCappedRecorder(max int) *cappedRecorder {
	return &cappedRecorder{header: http.Header{}, max: max}
}

func (r *cappedRecorder) Header() http.Header { return r.header }

func (r *cappedRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *cappedRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.buf.Len()+len(p) > r.max {
		r.overflow = true
		return len(p), nil
	}
	return r.buf.Write(p)
}

// Flush satisfies http.Flusher for streaming handlers; the whole response is returned at once.
func (r *cappedRecorder) Flush() {}
