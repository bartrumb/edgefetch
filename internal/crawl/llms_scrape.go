package crawl

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/charset"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// isOpenAPIOrNotebookJSON reports whether raw is a JSON object with a top-level `openapi`, `swagger` or `nbformat`
// key (the documents the Hub formats as API specs / notebooks instead of record chunks). It streams top-level
// tokens and skips nested values without building the document.
func isOpenAPIOrNotebookJSON(raw string) bool {
	trimmed := strings.TrimLeft(raw, " \t\r\n\ufeff")
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false
		}
		key, _ := keyTok.(string)
		switch key {
		case "openapi", "swagger", "nbformat":
			return true
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return false
		}
	}
	return false
}

const (
	maxCustomHeaders      = 16
	maxCustomHeadersBytes = 2048
	llmsCacheTTL          = 1 * time.Hour
	maxCachedLlmsHosts    = 512
	llmsMaxBytes          = 512 << 10 // 512 KiB ceiling on /llms.txt index files
	// llmsProbeMaxCrawlDelay skips speculative `/llms.txt` probes on hosts whose robots.txt asks for a longer
	// Crawl-delay: each probe would wait out that delay before the page result returns (10s Crawl-delay = ~20s).
	llmsProbeMaxCrawlDelay = 2 * time.Second
)

var validHeaderNameRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_` + "`" + `|~-]{1,64}$`)

// ValidateCustomHeaders enforces strict header-injection and hop-by-hop/auth header guards on caller-supplied headers.
// Safe domain headers pass; `Host`, `Authorization`, `Cookie`, `Proxy-*`, `CF-*`, `X-Forwarded-*`, and control bytes fail closed.
func ValidateCustomHeaders(hdrs map[string]string) error {
	if len(hdrs) == 0 {
		return nil
	}
	if len(hdrs) > maxCustomHeaders {
		return fmt.Errorf("too many custom headers (%d > %d)", len(hdrs), maxCustomHeaders)
	}
	totalBytes := 0
	for k, v := range hdrs {
		if !validHeaderNameRe.MatchString(k) {
			return fmt.Errorf("invalid header name %q", k)
		}
		lower := strings.ToLower(k)
		if isForbiddenCustomHeader(lower) {
			return fmt.Errorf("header %q is not permitted", k)
		}
		for i := 0; i < len(v); i++ {
			if v[i] < 0x20 || v[i] > 0x7E {
				return fmt.Errorf("header %q contains non-printable ASCII byte 0x%02x", k, v[i])
			}
		}
		totalBytes += len(k) + len(v)
		if totalBytes > maxCustomHeadersBytes {
			return fmt.Errorf("custom headers exceed %d bytes", maxCustomHeadersBytes)
		}
	}
	return nil
}

func isForbiddenCustomHeader(lower string) bool {
	switch lower {
	case "host", "user-agent", "authorization", "cookie", "cookie2", "set-cookie",
		"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection",
		"te", "trailer", "transfer-encoding", "upgrade", "content-length", "via", "forwarded",
		"signature", "signature-input", "signature-agent":
		return true
	}
	return strings.HasPrefix(lower, "proxy-") ||
		strings.HasPrefix(lower, "sec-") ||
		strings.HasPrefix(lower, "cf-") ||
		strings.HasPrefix(lower, "x-forwarded-") ||
		strings.HasPrefix(lower, "x-real-ip")
}

type cachedLlmsEntry struct {
	doc       *extract.LlmsDocument // nil when host returned 404 or non-llms content
	expiresAt time.Time
}

type llmsCache struct {
	mu      sync.Mutex
	entries map[string]cachedLlmsEntry
}

func newLlmsCache() *llmsCache {
	return &llmsCache{entries: make(map[string]cachedLlmsEntry)}
}

func (lc *llmsCache) get(host string, now time.Time) (cachedLlmsEntry, bool) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	e, ok := lc.entries[host]
	if !ok {
		return cachedLlmsEntry{}, false
	}
	if !now.Before(e.expiresAt) {
		delete(lc.entries, host)
		return cachedLlmsEntry{}, false
	}
	return e, true
}

func (lc *llmsCache) set(host string, doc *extract.LlmsDocument, expiresAt time.Time) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if len(lc.entries) >= maxCachedLlmsHosts {
		for k := range lc.entries {
			delete(lc.entries, k)
			break
		}
	}
	lc.entries[host] = cachedLlmsEntry{doc: doc, expiresAt: expiresAt}
}

func hasFormat(formats []string, want string) bool {
	for _, f := range formats {
		if strings.EqualFold(strings.TrimSpace(f), want) {
			return true
		}
	}
	return false
}

func shouldDiscoverLlms(r Request, opts Options) bool {
	if r.DiscoverLlms != nil {
		return *r.DiscoverLlms
	}
	if opts.DiscoverLlms != nil {
		return *opts.DiscoverLlms
	}
	return r.Kind == classify.KindScrape || r.Kind == classify.KindRender
}

// runAuxiliaryFetchProbe executes a polite secondary GET (`/llms.txt` or companion `.md`) through
// `runRequestWithRedirects` so URL policy (`c.allow`), per-host locks, `robots.txt`, and manual redirect hops
// are strictly enforced. When metadataProbe is true, it skips the between-requests pause (as the `/robots.txt`
// check does) and does not extend it for the next request, while still honouring origin-requested penalties,
// robots.txt, the circuit breaker and any declared Crawl-delay.
func (c *Crawler) runAuxiliaryFetchProbe(ctx context.Context, targetURL, accept string, maxBytes int, opts Options, metadataProbe bool, redirectsTo string) (Result, []byte, bool) {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return Result{}, nil, false
	}
	if c.allow != nil {
		if err := c.allow(parsed); err != nil {
			return Result{}, nil, false
		}
	}
	// An origin penalty (429 / Retry-After / throttle) is active for this host: an optional auxiliary file is not worth
	// waiting it out, so skip it rather than stall the page it enriches. The page fetch itself already honoured it.
	if c.hostStateFor(hostOf(targetURL)).PenaltyDelay(c.Now()) > 0 {
		return Result{}, nil, false
	}
	auxOpts := opts
	auxOpts.IncludeBody = true
	if maxBytes > 0 && maxBytes < auxOpts.MaxBytes {
		auxOpts.MaxBytes = maxBytes
	}
	if auxOpts.TimeoutMs > 8_000 {
		auxOpts.TimeoutMs = 8_000
	}
	auxOpts.Retries = 0

	minPause := time.Duration(opts.PauseMs) * time.Millisecond
	maxJitter := time.Duration(opts.PauseJitterMs) * time.Millisecond
	if metadataProbe {
		// Do not push the host's next-allowed time out by a full pause after a tiny probe.
		minPause, maxJitter = 0, 0
	}
	gap := time.Duration(opts.GapMs) * time.Millisecond
	silentLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	res, cancelled := c.runRequestWithRedirects(
		ctx,
		Request{
			ID:     "aux",
			URL:    targetURL,
			Kind:   classify.KindText,
			Accept: accept,
			// An auxiliary fetch never runs llms discovery itself: auxOpts inherits the caller's DiscoverLlms, and a
			// redirected /llms.txt (e.g. to /de_de/llms.txt) would otherwise re-probe /llms.txt before the cache is set.
			DiscoverLlms:  Bool(false),
			metadataProbe: metadataProbe,
			auxiliary:     true,
			RedirectsTo:   redirectsTo,
		},
		auxOpts,
		true,
		minPause,
		maxJitter,
		gap,
		silentLog,
	)
	if cancelled || res.Outcome != classify.OutcomeOK || res.Status < 200 || res.Status >= 300 {
		return res, nil, false
	}
	raw, err := res.DecodeBody()
	if err != nil {
		return res, nil, false
	}
	return res, raw, true
}

// probeCompanionNotModified checks whether a cached companion Markdown file is still unchanged (304 Not Modified)
// using a conditional metadata probe (no artificial self-pause, while still enforcing URL policy, robots.txt,
// Crawl-delay, PenaltyDelay, circuit breakers, and same-host redirects).
func (c *Crawler) probeCompanionNotModified(ctx context.Context, targetURL, ifNoneMatch string, opts Options) bool {
	if strings.TrimSpace(targetURL) == "" || strings.TrimSpace(ifNoneMatch) == "" {
		return false
	}
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return false
	}
	if c.allow != nil {
		if err := c.allow(parsed); err != nil {
			return false
		}
	}
	if c.hostStateFor(hostOf(targetURL)).PenaltyDelay(c.Now()) > 0 {
		return false
	}
	auxOpts := opts
	auxOpts.IncludeBody = false
	auxOpts.MaxBytes = companionMaxBytes(auxOpts.MaxBytes)
	if auxOpts.TimeoutMs > 8_000 {
		auxOpts.TimeoutMs = 8_000
	}
	auxOpts.Retries = 0
	gap := time.Duration(opts.GapMs) * time.Millisecond
	silentLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	res, cancelled := c.runRequestWithRedirects(
		ctx,
		Request{
			ID:            "aux-reval",
			URL:           targetURL,
			Kind:          classify.KindText,
			Accept:        "text/markdown",
			IfNoneMatch:   ifNoneMatch,
			DiscoverLlms:  Bool(false),
			metadataProbe: true,
			auxiliary:     true,
			RedirectsTo:   SameHost,
		},
		auxOpts,
		true,
		0,
		0,
		gap,
		silentLog,
	)
	return !cancelled && res.Outcome == classify.OutcomeOK && res.Status == http.StatusNotModified && res.CfMitigated == ""
}

func llmsOriginKey(u *url.URL) string {
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := politeness.CanonicalHost(u.Hostname())
	port := strings.TrimSpace(u.Port())
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	return scheme + "://" + host
}

func (c *Crawler) discoverHostLlms(ctx context.Context, pageURL string, opts Options) *extract.LlmsDiscovery {
	u, err := url.Parse(pageURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil
	}
	lp := strings.ToLower(u.Path)
	if lp == "/llms.txt" || lp == "/llms-full.txt" || lp == "/.well-known/llms.txt" {
		return nil
	}

	host := politeness.CanonicalHost(u.Hostname())
	originKey := llmsOriginKey(u)
	now := c.Now()
	c.hostsMu.Lock()
	if c.llms == nil {
		c.llms = newLlmsCache()
	}
	lc := c.llms
	c.hostsMu.Unlock()

	entry, cached := lc.get(originKey, now)
	if !cached && c.hostStateFor(host).CrawlDelay(now) > llmsProbeMaxCrawlDelay {
		// Not cached as a skip, so a later request still probes once the robots entry expires or the delay drops.
		return &extract.LlmsDiscovery{Found: false}
	}
	if !cached {
		doc, cacheable := c.fetchLlmsIndex(ctx, u, opts)
		if cacheable && opts.RobotsEnabled() {
			lc.set(originKey, doc, c.Now().Add(llmsCacheTTL))
		}
		entry = cachedLlmsEntry{doc: doc}
	}
	if entry.doc == nil {
		return &extract.LlmsDiscovery{Found: false}
	}

	matched, companionURL, related := entry.doc.MatchPage(pageURL)
	return &extract.LlmsDiscovery{
		Found:          true,
		LlmsTxtURL:     entry.doc.SourceURL,
		LlmsFullTxtURL: entry.doc.FullTxtURL,
		CompanionMdURL: companionURL,
		SiteTitle:      entry.doc.Title,
		SiteSummary:    entry.doc.Summary,
		MatchedEntry:   matched,
		RelatedLinks:   related,
	}
}

func (c *Crawler) fetchLlmsIndex(ctx context.Context, target *url.URL, opts Options) (*extract.LlmsDocument, bool) {
	allDefinitive := true
	for _, candidatePath := range []string{"/llms.txt", "/.well-known/llms.txt"} {
		if ctx.Err() != nil {
			allDefinitive = false
			break
		}
		llmsURL := (&url.URL{Scheme: target.Scheme, Host: target.Host, Path: candidatePath}).String()
		res, raw, ok := c.runAuxiliaryFetchProbe(ctx, llmsURL, "text/markdown", llmsMaxBytes, opts, true, SameHost)
		if ok {
			if doc, valid := extract.ParseLlmsTxt(string(raw), llmsURL); valid {
				return doc, true
			}
			// Definitive 2xx response whose body is not an llms.txt document.
			continue
		}
		isDefinitiveMiss := ctx.Err() == nil &&
			res.CfMitigated == "" &&
			res.WAF == nil &&
			res.Outcome != classify.OutcomeChallenge &&
			(res.Status == http.StatusNotFound || res.Status == http.StatusGone)
		if !isDefinitiveMiss {
			allDefinitive = false
		}
	}
	return nil, allDefinitive && ctx.Err() == nil
}

type companionMarkdownFetch struct {
	body         string
	contentType  string
	etag         string
	lastModified string
	cacheControl string
	cacheStatus  string
	age          string
	sha256       string
}

// ParseHTTPOrRFC3339Time parses an HTTP-date (RFC 1123/850/ANSIC) or RFC 3339 timestamp.
func ParseHTTPOrRFC3339Time(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := http.ParseTime(s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func headerFoldValue(hdrs map[string]string, name string) string {
	for k, v := range hdrs {
		if strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func companionMaxBytes(optMax int) int {
	const maxCompanionBytes = 2 << 20
	if optMax > 0 && optMax < maxCompanionBytes {
		return optMax
	}
	return maxCompanionBytes
}

func sameHostHTTPS(candURL, pageURL string) bool {
	cu, err1 := url.Parse(strings.TrimSpace(candURL))
	pu, err2 := url.Parse(strings.TrimSpace(pageURL))
	if err1 != nil || err2 != nil || cu.Scheme != "https" || cu.User != nil || cu.Host == "" || pu.Host == "" {
		return false
	}
	return cu.Port() == pu.Port() && strings.EqualFold(politeness.CanonicalHost(cu.Hostname()), politeness.CanonicalHost(pu.Hostname()))
}

func (c *Crawler) tryFetchCompanionMarkdown(ctx context.Context, mdURL string, opts Options) (companionMarkdownFetch, bool) {
	if mdURL == "" {
		return companionMarkdownFetch{}, false
	}
	// Companion `.md` enrichment runs on behalf of the page that was just fetched; like `/llms.txt`,
	// treat it as a metadata probe so it honours SSRF, robots.txt, Crawl-delay, 429/Retry-After,
	// and circuit-breaker penalties without adding an artificial ~2s self-pause after its own HTML fetch.
	res, raw, ok := c.runAuxiliaryFetchProbe(ctx, mdURL, "text/markdown", companionMaxBytes(opts.MaxBytes), opts, true, SameHost)
	if !ok || res.Status != 200 {
		return companionMarkdownFetch{}, false
	}
	ct := strings.ToLower(res.ContentType)
	text := strings.TrimSpace(string(raw))
	if len(text) < 32 {
		return companionMarkdownFetch{}, false
	}
	prefixLen := len(text)
	if prefixLen > 256 {
		prefixLen = 256
	}
	lowerPrefix := strings.ToLower(text[:prefixLen])
	if strings.Contains(ct, "text/html") || strings.HasPrefix(lowerPrefix, "<!doctype") ||
		strings.HasPrefix(lowerPrefix, "<html") || strings.HasPrefix(lowerPrefix, "<head") ||
		strings.HasPrefix(lowerPrefix, "<body") || strings.HasPrefix(lowerPrefix, "<div") ||
		strings.HasPrefix(lowerPrefix, "<script") || strings.HasPrefix(lowerPrefix, "<style") ||
		strings.HasPrefix(lowerPrefix, "<meta") || strings.HasPrefix(lowerPrefix, "<title") ||
		strings.HasPrefix(lowerPrefix, "<link") {
		return companionMarkdownFetch{}, false
	}
	sum := sha256.Sum256(raw)
	etag := res.ETag
	if etag == "" {
		etag = headerFoldValue(res.ResponseHeaders, "etag")
	}
	lastMod := res.LastModified
	if lastMod == "" {
		lastMod = headerFoldValue(res.ResponseHeaders, "last-modified")
	}
	compCT := strings.TrimSpace(res.ContentType)
	if compCT == "" {
		compCT = "text/markdown; charset=utf-8"
	}
	cacheControl := headerFoldValue(res.ResponseHeaders, "cache-control")
	cacheStatus := ""
	for _, h := range []string{"cf-cache-status", "x-vercel-cache", "x-nextjs-cache", "x-fastly-cache-status", "x-cache", "x-cache-status"} {
		if v := headerFoldValue(res.ResponseHeaders, h); v != "" {
			cacheStatus = v
			break
		}
	}
	age := headerFoldValue(res.ResponseHeaders, "age")
	return companionMarkdownFetch{
		body:         text,
		contentType:  compCT,
		etag:         etag,
		lastModified: lastMod,
		cacheControl: cacheControl,
		cacheStatus:  cacheStatus,
		age:          age,
		sha256:       hex.EncodeToString(sum[:]),
	}, true
}

func hasContentSignalDisallowedHeader(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "content-signal") && politeness.HasContentSignalDisallowed(v) {
			return true
		}
	}
	return false
}

// tryFetchNegotiatedMarkdown politely requests site-offered Markdown (`Accept: text/markdown,...`) for targetURL
// after a site-specific HTML adapter returned nothing on a 200 OK HTML page. It goes through the full Crawler
// pipeline (host lock, per-host pause/Crawl-delay/PenaltyDelay, robots.txt, SSRF dialer, and request deadline).
func (c *Crawler) tryFetchNegotiatedMarkdown(ctx context.Context, targetURL string, parent Request, opts Options) (Result, []byte, bool) {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return Result{}, nil, false
	}
	if c.allow != nil {
		if err := c.allow(parsed); err != nil {
			return Result{}, nil, false
		}
	}
	if c.hostStateFor(hostOf(targetURL)).PenaltyDelay(c.Now()) > 0 {
		return Result{}, nil, false
	}
	auxOpts := opts
	auxOpts.IncludeBody = true
	if maxB := companionMaxBytes(auxOpts.MaxBytes); maxB > 0 && maxB < auxOpts.MaxBytes {
		auxOpts.MaxBytes = maxB
	}
	if auxOpts.TimeoutMs > 8_000 {
		auxOpts.TimeoutMs = 8_000
	}
	auxOpts.Retries = 0
	minPause := time.Duration(opts.PauseMs) * time.Millisecond
	maxJitter := time.Duration(opts.PauseJitterMs) * time.Millisecond
	gap := time.Duration(opts.GapMs) * time.Millisecond
	silentLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	negRes, cancelled := c.runRequestWithRedirects(
		ctx,
		Request{
			ID:                 "aux-negotiated-md",
			URL:                targetURL,
			Kind:               classify.KindPage,
			Accept:             classify.NegotiatedMarkdownFallbackAccept,
			MinIntervalMs:      parent.MinIntervalMs,
			UserAgentProfile:   parent.UserAgentProfile,
			DiscoverLlms:       Bool(false),
			PreferLlmsMarkdown: Bool(false),
			metadataProbe:      false,
			auxiliary:          true,
			RedirectsTo:        SameHost,
		},
		auxOpts,
		true,
		minPause,
		maxJitter,
		gap,
		silentLog,
	)
	if cancelled || negRes.Outcome != classify.OutcomeOK || negRes.Status < 200 || negRes.Status >= 300 || negRes.CfMitigated != "" {
		return negRes, nil, false
	}
	ct := strings.ToLower(negRes.ContentType)
	if !strings.Contains(ct, "text/markdown") && !strings.Contains(ct, "text/x-markdown") {
		return negRes, nil, false
	}
	raw, err := negRes.DecodeBody()
	if err != nil || len(raw) == 0 {
		return negRes, nil, false
	}
	if !utf8.Valid(raw) {
		raw = []byte(charset.Text(raw, negRes.ContentType))
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || looksLikeHTMLPrefix(trimmed) {
		return negRes, nil, false
	}
	return negRes, raw, true
}

func (c *Crawler) enrichResult(ctx context.Context, r Request, opts Options, rawBody []byte, res *Result) {
	wantMarkdown := hasFormat(r.Formats, "markdown") || r.Kind == classify.KindScrape || r.Kind == classify.KindRender || r.Kind == classify.KindPDF
	wantText := hasFormat(r.Formats, "text")
	wantLinks := hasFormat(r.Formats, "links")
	wantImages := hasFormat(r.Formats, "images")
	wantBranding := hasFormat(r.Formats, "branding")
	wantRecords := hasFormat(r.Formats, "records")
	wantBase64 := hasFormat(r.Formats, "base64") || hasFormat(r.Formats, "rawBase64") || r.Kind == classify.KindBinary
	wantRawHTML := hasFormat(r.Formats, "rawHtml") || hasFormat(r.Formats, "html")
	onlyMain := true
	if r.OnlyMainContent != nil {
		onlyMain = *r.OnlyMainContent
	}
	inlineImages := r.IncludeImages == nil || *r.IncludeImages

	if res.Outcome == classify.OutcomeOK && len(rawBody) > 0 {
		sum := sha256.Sum256(rawBody)
		if wantBase64 || r.Kind == classify.KindPDF {
			res.SHA256 = hex.EncodeToString(sum[:])
		}
		if wantBase64 {
			res.BodyBase64 = base64.StdEncoding.EncodeToString(rawBody)
		}
	}

	ct := strings.ToLower(res.ContentType)
	isOriginMarkdown := strings.Contains(ct, "text/markdown") || strings.Contains(ct, "text/x-markdown")
	targetURL := res.FinalURL
	if targetURL == "" {
		targetURL = r.URL
	}
	// When a site-specific HTML adapter claims targetURL's host and matches the path, run the HTML adapter first
	// and only fall back to companion or negotiated Markdown if the adapter returns nothing on 200 OK.
	siteHTMLMatched := !r.auxiliary &&
		(r.Kind == classify.KindPage || r.Kind == classify.KindScrape) &&
		onlyMain && len(r.IncludeTags) == 0 && len(r.ExcludeTags) == 0 &&
		extract.HasSiteHTMLAdapterRoute(targetURL)
	if siteHTMLMatched {
		res.HTMLAdapterAttempted = true
	}
	siteHTMLFirst := siteHTMLMatched && !isOriginMarkdown
	var deferredCompanionCandidate string
	var deferredDisc *extract.LlmsDiscovery

	if res.PDFEngine == "" && shouldDiscoverLlms(r, opts) && res.Outcome == classify.OutcomeOK && r.URL != "" {
		if res.Status == http.StatusNotModified {
			if r.CompanionURL != "" && r.CompanionIfNoneMatch != "" {
				refURL := res.FinalURL
				if refURL == "" {
					refURL = r.URL
				}
				if sameHostHTTPS(r.CompanionURL, refURL) && c.probeCompanionNotModified(ctx, r.CompanionURL, r.CompanionIfNoneMatch, opts) {
					res.CompanionVerified = true
				}
			}
		} else {
			targetForLlms := targetURL
			disc := c.discoverHostLlms(ctx, targetForLlms, opts)
			preferMd := !isOriginMarkdown && (r.PreferLlmsMarkdown == nil || *r.PreferLlmsMarkdown)
			htmlAlt := ""
			if preferMd && len(rawBody) > 0 && !extract.IsPDFBytes(rawBody) {
				headPrefix := rawBody[:min(len(rawBody), 64<<10)]
				if alt := extract.ExtractHTMLMarkdownAlternateURL(string(headPrefix), targetForLlms); sameHostHTTPS(alt, targetForLlms) {
					htmlAlt = alt
				}
			}
			candidate := ""
			if disc != nil {
				candidate = disc.CompanionMdURL
			}
			if candidate == "" && htmlAlt != "" {
				candidate = htmlAlt
			}
			if candidate == "" && preferMd && disc != nil && disc.Found {
				candidate = extract.CandidateCompanionMarkdownURL(targetForLlms)
			}
			if siteHTMLFirst {
				if preferMd && candidate != "" {
					deferredCompanionCandidate = candidate
					deferredDisc = disc
				}
			} else if preferMd && candidate != "" {
				if comp, ok := c.tryFetchCompanionMarkdown(ctx, candidate, opts); ok {
					if disc == nil {
						disc = &extract.LlmsDiscovery{Found: false}
					}
					disc.CompanionMdURL = candidate
					disc.CompanionContentType = comp.contentType
					disc.CompanionETag = comp.etag
					disc.CompanionLastModified = comp.lastModified
					disc.CompanionCacheControl = comp.cacheControl
					disc.CompanionCacheStatus = comp.cacheStatus
					disc.CompanionAge = comp.age
					disc.CompanionSHA256 = comp.sha256
					originLastMod := res.LastModified
					if originLastMod == "" {
						originLastMod = headerFoldValue(res.ResponseHeaders, "last-modified")
					}
					originT, okOrigin := ParseHTTPOrRFC3339Time(originLastMod)
					compT, okComp := ParseHTTPOrRFC3339Time(comp.lastModified)
					if okOrigin && okComp && originT.After(compT) {
						disc.CompanionStale = true
					} else {
						disc.UsedCompanionMd = true
						mdBody := comp.body
						if r.Query != "" {
							mdBody = extract.RerankPassages(mdBody, r.Query, 24_000)
						}
						if r.RedactPII {
							mdBody = extract.RedactPII(mdBody)
						}
						res.Markdown = mdBody
					}
				}
			}
			if disc != nil {
				res.Llms = disc
			}
		}
	}

	if res.Outcome != classify.OutcomeOK || len(rawBody) == 0 {
		return
	}

	isPDF := r.Kind == classify.KindPDF || strings.Contains(ct, "application/pdf") || extract.IsPDFBytes(rawBody)
	if isPDF && (wantMarkdown || wantText) {
		pdfTxt, usedPoppler, err := extract.ReadPDF(ctx, rawBody, r.pdfReadOptions())
		if err == nil {
			if r.Query != "" {
				pdfTxt = extract.RerankPassages(pdfTxt, r.Query, 24_000)
			}
			if r.RedactPII {
				pdfTxt = extract.RedactPII(pdfTxt)
			}
			if res.Title == "" {
				res.Title = extract.PDFInfoTitle(ctx, rawBody)
			}
			if wantMarkdown {
				res.Markdown = pdfTxt
			}
			if wantText {
				res.Text = pdfTxt
			}
			res.PDFEngine = "pure-go"
			if usedPoppler {
				res.PDFEngine = "poppler-pdftotext"
			}
		} else if r.Kind == classify.KindPDF {
			res.Problem = err.Error()
		}
		if !opts.IncludeBody && !wantRawHTML {
			res.Body = ""
			res.BodyEncoding = ""
		}
		return
	}

	if !utf8.Valid(rawBody) {
		rawBody = []byte(charset.Text(rawBody, res.ContentType))
	}

	if isOriginMarkdown {
		res.ContentSource = "origin-markdown"
	}

	// Step 2: When the caller sets `opts.MaxInlineBodyBytes` (e.g. Hub's 4 MiB WASM input budget) and `rawBody`
	// exceeds that inline limit, run full native Go extraction in OS memory here on the Go node so the Worker
	// isolate never receives or parses the >4 MiB raw body (while R2 sink still uploads the raw artifact).
	if opts.MaxInlineBodyBytes > 0 && len(rawBody) > opts.MaxInlineBodyBytes && !wantBase64 {
		c.offloadOverBudgetDocumentOnNode(r, opts, rawBody, onlyMain, wantMarkdown, wantText, wantLinks, wantImages, wantBranding, wantRecords, isOriginMarkdown, res)
		return
	}

	// Non-HTML documents (feeds, JSON, CSV, calendars, patches, source files...) get their own formatter, chosen
	// exactly as the hub chooses it. Without this, a scrape sent every body to the HTML extractor below: a feed came
	// out as run-together text and a JSON document as nothing.
	if !isOriginMarkdown && (wantMarkdown || wantText || wantLinks) && utf8.Valid(rawBody) && !docformat.LooksLikeHTML(string(rawBody), res.ContentType) {
		baseURL := res.FinalURL
		if baseURL == "" {
			baseURL = r.URL
		}
		if doc := docformat.Render(docformat.Input{
			Body: string(rawBody), ContentType: res.ContentType, URL: baseURL, ChunkRecords: true, JSONFilter: r.JSONFilter,
		}); doc != nil {
			applyFormattedDoc(r, doc, string(rawBody), wantMarkdown, wantText, wantLinks, res)
			if !opts.IncludeBody && !wantRawHTML {
				res.Body = ""
				res.BodyEncoding = ""
			}
			return
		}
	}

	isMarkdownOrPlain := isOriginMarkdown || strings.Contains(ct, "text/plain")
	if isMarkdownOrPlain && (wantMarkdown || wantText) {
		txt := string(rawBody)
		if r.Query != "" {
			txt = extract.RerankPassages(txt, r.Query, 24_000)
		}
		if r.RedactPII {
			txt = extract.RedactPII(txt)
		}
		if wantMarkdown && res.Markdown == "" {
			res.Markdown = txt
		}
		if wantText {
			res.Text = txt
		}
		if !opts.IncludeBody && !wantRawHTML {
			res.Body = ""
			res.BodyEncoding = ""
		}
		return
	}

	isHTML := strings.Contains(ct, "html") || r.Kind == classify.KindPage || r.Kind == classify.KindRender || r.Kind == classify.KindScrape || r.Kind == classify.KindCatalog
	if isHTML && (wantMarkdown || wantText || wantLinks || wantImages || wantBranding || wantRecords) {
		baseURL := res.FinalURL
		if baseURL == "" {
			baseURL = r.URL
		}
		// Full-fidelity extractor (same as the Hub/WASM path): drops `<script>`/`<style>` and hidden
		// (`display:none`, `hidden`, `aria-hidden`) subtrees before main-content selection, so inline
		// JS and visually hidden text never leak into node Markdown.
		res.SourceTruncated = len(rawBody) > extract.MaxHTMLBytes && (strings.Contains(ct, "html") || looksLikeHTMLPrefix(string(rawBody)))
		ext := extract.ExtractHTMLDocumentFull(string(rawBody), extract.FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: onlyMain,
			IncludeImages:   inlineImages,
			RedactPII:       r.RedactPII,
			IncludeTags:     r.IncludeTags,
			ExcludeTags:     r.ExcludeTags,
		})
		res.ContentScopingApplied = len(r.IncludeTags) > 0 || len(r.ExcludeTags) > 0
		if ext.ExtractorID != "" && res.ExtractorID == "" {
			res.ExtractorID = ext.ExtractorID
		}
		siteAdapterSucceeded := extract.IsSiteSpecificExtractorID(ext.ExtractorID) && strings.TrimSpace(ext.Markdown) != ""
		// If a site-specific HTML adapter matched the URL before fetch but returned nothing on 200 OK HTML
		// (and the site did not disallow AI input via Content-Signal: ai-input=no), politely fall back to
		// site-offered Markdown (companion .md first, then negotiated Accept: text/markdown), before generic HTML.
		if siteHTMLFirst && !siteAdapterSucceeded && res.Status >= 200 && res.Status < 300 &&
			!hasContentSignalDisallowedHeader(res.ResponseHeaders) &&
			(r.PreferLlmsMarkdown == nil || *r.PreferLlmsMarkdown) && !wantRawHTML && r.Accept == "" {
			usedFallbackMd := false
			if deferredCompanionCandidate != "" {
				if comp, ok := c.tryFetchCompanionMarkdown(ctx, deferredCompanionCandidate, opts); ok {
					disc := deferredDisc
					if disc == nil {
						disc = &extract.LlmsDiscovery{Found: false}
					}
					disc.CompanionMdURL = deferredCompanionCandidate
					disc.CompanionContentType = comp.contentType
					disc.CompanionETag = comp.etag
					disc.CompanionLastModified = comp.lastModified
					disc.CompanionCacheControl = comp.cacheControl
					disc.CompanionCacheStatus = comp.cacheStatus
					disc.CompanionAge = comp.age
					disc.CompanionSHA256 = comp.sha256
					originLastMod := res.LastModified
					if originLastMod == "" {
						originLastMod = headerFoldValue(res.ResponseHeaders, "last-modified")
					}
					originT, okOrigin := ParseHTTPOrRFC3339Time(originLastMod)
					compT, okComp := ParseHTTPOrRFC3339Time(comp.lastModified)
					if okOrigin && okComp && originT.After(compT) {
						disc.CompanionStale = true
					} else {
						disc.UsedCompanionMd = true
						mdBody := comp.body
						if r.Query != "" {
							mdBody = extract.RerankPassages(mdBody, r.Query, 24_000)
						}
						if r.RedactPII {
							mdBody = extract.RedactPII(mdBody)
						}
						res.Markdown = mdBody
						usedFallbackMd = true
					}
					res.Llms = disc
				}
			}
			if !usedFallbackMd {
				if negRes, negRaw, ok := c.tryFetchNegotiatedMarkdown(ctx, baseURL, r, opts); ok {
					txt := string(negRaw)
					if r.Query != "" {
						txt = extract.RerankPassages(txt, r.Query, 24_000)
					}
					if r.RedactPII {
						txt = extract.RedactPII(txt)
					}
					res.ContentSource = "origin-markdown"
					res.ContentType = negRes.ContentType
					res.ETag = negRes.ETag
					res.LastModified = negRes.LastModified
					res.ResponseHeaders = negRes.ResponseHeaders
					res.Bytes = len(negRaw)
					res.SourceTruncated = false
					res.ExtractorID = ""
					if negRes.FinalURL != "" {
						res.FinalURL = negRes.FinalURL
					}
					if opts.IncludeBody {
						res.Body = string(negRaw)
						res.BodyEncoding = "utf-8"
					} else {
						res.Body = ""
						res.BodyEncoding = ""
					}
					if wantMarkdown {
						res.Markdown = txt
					}
					if wantText {
						res.Text = txt
					}
					return
				}
			}
		}
		md, text := ext.Markdown, ext.Text
		if strings.TrimSpace(r.Query) != "" {
			md = extract.RerankPassages(md, r.Query, 16_000)
			text = extract.RerankPassages(text, r.Query, 16_000)
			if r.RedactPII {
				md = extract.RedactPII(md)
				text = extract.RedactPII(text)
			}
		}
		res.Title = ext.Title
		res.Description = ext.Description
		res.Favicon = ext.Favicon
		res.Language = ext.Language
		res.CanonicalURL = ext.CanonicalURL
		res.Author, res.PublishedTime, res.ModifiedTime, res.SiteName = ext.Author, ext.PublishedTime, ext.ModifiedTime, ext.SiteName
		if len(ext.Records) > 0 && len(res.Records) == 0 {
			res.Records = ext.Records
		}
		if wantRecords && len(res.Records) == 0 && !extract.IsSiteSpecificExtractorID(ext.ExtractorID) {
			if recs := extract.ListRecordsToMaps(extract.ExtractListRecords(string(rawBody), baseURL)); len(recs) > 0 {
				res.Records = recs
			}
		}
		if wantMarkdown && res.Markdown == "" {
			res.Markdown = md
		}
		if wantText {
			res.Text = text
		}
		if wantLinks {
			res.Links = ext.Links
		}
		if wantImages {
			res.Images = ext.Images
		}
		if wantBranding {
			bCopy := ext.Branding
			res.Branding = &bCopy
		}
		if !opts.IncludeBody && !wantRawHTML {
			res.Body = ""
			res.BodyEncoding = ""
		}
	}
}

// applyFormattedDoc fills res from a document docformat.Render formatted.
func applyFormattedDoc(r Request, doc *docformat.Doc, rawStr string, wantMarkdown, wantText, wantLinks bool, res *Result) {
	md := doc.Markdown
	// Like the hub: text is the formatted Markdown for feeds, contact cards, calendars and record arrays, and the
	// original body for JSON documents, tables, patches and source files.
	text := md
	switch doc.Kind {
	case docformat.KindJSON, docformat.KindCSV, docformat.KindPatch, docformat.KindSource:
		text = rawStr
	}
	if r.Query != "" {
		md = extract.RerankPassages(md, r.Query, 24_000)
	}
	if r.RedactPII {
		md = extract.RedactPII(md)
		text = extract.RedactPII(text)
	}
	res.Title = doc.Title
	res.Description = doc.Description
	if wantMarkdown && res.Markdown == "" {
		res.Markdown = md
	}
	if wantText {
		res.Text = text
	}
	if wantLinks && len(doc.Links) > 0 {
		res.Links = doc.Links
	}
}

func looksLikeHTMLPrefix(raw string) bool {
	trimmed := strings.TrimLeft(raw, " \t\r\n")
	if len(trimmed) > 256 {
		trimmed = trimmed[:256]
	}
	low := strings.ToLower(trimmed)
	return strings.HasPrefix(low, "<!doctype html") ||
		strings.HasPrefix(low, "<html") ||
		strings.Contains(low, "<head") ||
		strings.Contains(low, "<body") ||
		strings.Contains(low, "<main") ||
		strings.Contains(low, "<article")
}

func (c *Crawler) offloadOverBudgetDocumentOnNode(
	r Request,
	opts Options,
	rawBody []byte,
	onlyMain, wantMarkdown, wantText, wantLinks, wantImages, wantBranding, wantRecords, isOriginMarkdown bool,
	res *Result,
) {
	if !utf8.Valid(rawBody) {
		return
	}
	rawStr := string(rawBody)
	baseURL := res.FinalURL
	if baseURL == "" {
		baseURL = r.URL
	}
	ct := strings.ToLower(res.ContentType)

	// `ExtractedOnNode` is set only once a formatter actually matched (inside applyNodeMd). An unformattable body
	// (e.g. a >4 MiB `<urlset>` sitemap, which no node formatter handles) must not claim node extraction, or the Hub
	// would accept an empty result as a successful scrape.
	applyNodeMd := func(md, text string) {
		res.ExtractedOnNode = true
		// Tag scoping is honoured: the HTML branch passes IncludeTags/ExcludeTags to the extractor, and the non-HTML
		// formatters (JSON, feeds, CSV, ...) are unaffected by tags on the edge path too.
		if len(r.IncludeTags) > 0 || len(r.ExcludeTags) > 0 {
			res.ContentScopingApplied = true
		}
		if r.Query != "" && md != "" {
			md = extract.RerankPassages(md, r.Query, 24_000)
			if text != "" {
				text = md
			}
		}
		if r.RedactPII {
			if md != "" {
				md = extract.RedactPII(md)
			}
			if text != "" {
				text = extract.RedactPII(text)
			}
		}
		// Never truncate Markdown mid-document/mid-fence before the Hub's authoritative sanitizer pass.
		// If the extracted Markdown itself exceeds `opts.MaxInlineBodyBytes`, omit it cleanly and set
		// `MarkdownOverBudget = true` so the Hub returns a clear warning with the stored R2 artifact.
		if opts.MaxInlineBodyBytes > 0 && len(md) > opts.MaxInlineBodyBytes {
			res.Markdown = ""
			res.Text = ""
			res.MarkdownOverBudget = true
			return
		}
		if wantMarkdown && res.Markdown == "" {
			res.Markdown = md
		}
		if wantText {
			if text != "" && (opts.MaxInlineBodyBytes <= 0 || len(text) <= opts.MaxInlineBodyBytes) {
				res.Text = text
			} else if res.Markdown != "" {
				res.Text = res.Markdown
			}
		}
	}

	if isOriginMarkdown || extract.IsRawMarkdownTextReply(baseURL, res.ContentType) {
		title, description, body := extract.OriginMarkdown(rawStr)
		if res.Title == "" {
			res.Title = title
		}
		if res.Title == "" {
			res.Title = extract.FirstMarkdownH1Title(body)
		}
		if res.Description == "" {
			res.Description = description
		}
		applyNodeMd(body, body)
		return
	}

	isHTML := !isOriginMarkdown && (strings.Contains(ct, "html") || looksLikeHTMLPrefix(rawStr))
	if isHTML {
		res.SourceTruncated = len(rawStr) > extract.MaxHTMLBytes
		full := extract.ExtractHTMLDocumentFull(rawStr, extract.FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: onlyMain,
			IncludeImages:   r.IncludeImages == nil || *r.IncludeImages,
			RedactPII:       r.RedactPII,
			IncludeTags:     r.IncludeTags,
			ExcludeTags:     r.ExcludeTags,
		})
		res.Title = full.Title
		res.Description = full.Description
		res.Favicon = full.Favicon
		res.Language = full.Language
		res.CanonicalURL = full.CanonicalURL
		res.Author, res.PublishedTime, res.ModifiedTime, res.SiteName = full.Author, full.PublishedTime, full.ModifiedTime, full.SiteName
		res.ExtractorID = full.ExtractorID
		if len(full.Records) > 0 {
			res.Records = full.Records
		}
		if wantRecords && len(res.Records) == 0 && !extract.IsSiteSpecificExtractorID(full.ExtractorID) {
			if recs := extract.ListRecordsToMaps(extract.ExtractListRecords(rawStr, baseURL)); len(recs) > 0 {
				res.Records = recs
			}
		}
		if wantLinks && len(full.Links) > 0 {
			res.Links = full.Links
		}
		if wantImages && len(full.Images) > 0 {
			res.Images = full.Images
		}
		if wantBranding {
			bCopy := full.Branding
			res.Branding = &bCopy
		}
		applyNodeMd(full.Markdown, full.Text)
		return
	}

	if doc, ok := extract.FormatDeclarativeTwinByURL(baseURL, rawStr, baseURL); ok && doc != nil && strings.TrimSpace(doc.Markdown) != "" {
		res.Title = doc.Title
		res.Description = doc.Description
		if wantLinks && len(doc.Links) > 0 {
			res.Links = doc.Links
		}
		if len(doc.Records) > 0 {
			res.Records = doc.Records
		}
		applyNodeMd(doc.Markdown, doc.Markdown)
		return
	}
	if feedDoc, feedLinks := extract.FormatFeedXMLToMarkdown(rawStr, baseURL); feedDoc != nil && strings.TrimSpace(feedDoc.Markdown) != "" {
		res.Title = feedDoc.Title
		res.Description = feedDoc.Description
		if wantLinks && len(feedLinks) > 0 {
			res.Links = feedLinks
		}
		applyNodeMd(feedDoc.Markdown, feedDoc.Markdown)
		return
	}
	if vcDoc := extract.FormatVCardToMarkdown(rawStr); vcDoc != nil && strings.TrimSpace(vcDoc.Markdown) != "" {
		res.Title = vcDoc.Title
		applyNodeMd(vcDoc.Markdown, vcDoc.Markdown)
		return
	}
	if icsDoc := extract.FormatICalendarToMarkdown(rawStr); icsDoc != nil && strings.TrimSpace(icsDoc.Markdown) != "" {
		res.Title = icsDoc.Title
		applyNodeMd(icsDoc.Markdown, icsDoc.Markdown)
		return
	}
	// `jsonFilter`: same per-record chunker + filter the Hub runs at the edge (`chunkJsonRecords` ->
	// `jobs_chunk_json_records`), so an over-budget JSON record array honors the filter instead of returning every
	// record. OpenAPI / notebook documents keep their dedicated formatter (the edge skips record chunking for them).
	structuredJSON := isOpenAPIOrNotebookJSON(rawStr)
	if structuredJSON {
		// The generic JSON formatter only previews documents over its 2 MiB DOM cap (a WASM-memory limit). The node
		// runs in OS memory, so over-budget OpenAPI specs / notebooks get their dedicated formatters in full.
		doc := extract.FormatJupyterNotebookToMarkdown(rawStr, baseURL)
		if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			doc = extract.FormatOpenAPISpecToMarkdown(rawStr, baseURL)
		}
		if doc != nil && strings.TrimSpace(doc.Markdown) != "" {
			res.Title = doc.Title
			res.Description = doc.Description
			applyNodeMd(doc.Markdown, "")
			return
		}
	}
	if r.JSONFilter != "" && !structuredJSON {
		if chunked := jobs.ChunkJSONRecords(jobs.ChunkJSONRecordsParams{
			RawBody:     rawStr,
			ContentType: res.ContentType,
			URL:         baseURL,
			JSONFilter:  r.JSONFilter,
		}); chunked != nil {
			res.Title = chunked.Title
			md := chunked.Markdown
			if strings.TrimSpace(md) == "" {
				md = fmt.Sprintf("No records matched jsonFilter (0 of %d records).", chunked.TotalRecords)
			}
			applyNodeMd(md, md)
			return
		}
	}
	if jsonDoc := extract.TryParseJSONPayloadForScrape(rawStr, baseURL); jsonDoc != nil && strings.TrimSpace(jsonDoc.Markdown) != "" {
		res.Title = jsonDoc.Title
		res.Description = jsonDoc.Description
		applyNodeMd(jsonDoc.Markdown, "")
		return
	}
	if csvDoc := extract.FormatDelimitedTableToMarkdown(rawStr, res.ContentType, baseURL); csvDoc != nil && strings.TrimSpace(csvDoc.Markdown) != "" {
		res.Title = csvDoc.Title
		applyNodeMd(csvDoc.Markdown, "")
		return
	}
	if patchDoc := extract.FormatGitPatchToMarkdown(rawStr, baseURL); patchDoc != nil && strings.TrimSpace(patchDoc.Markdown) != "" {
		res.Title = patchDoc.Title
		applyNodeMd(patchDoc.Markdown, "")
		return
	}
	if srcDoc := extract.FormatSourceCodeURLToMarkdown(rawStr, baseURL, res.ContentType); srcDoc != nil && strings.TrimSpace(srcDoc.Markdown) != "" {
		res.Title = srcDoc.Title
		applyNodeMd(srcDoc.Markdown, "")
		return
	}
	if strings.Contains(ct, "text/plain") {
		applyNodeMd(rawStr, rawStr)
	}
}

func (c *Crawler) runBrowserStep(ctx context.Context, r Request, opts Options, started time.Time) Result {
	res := Result{
		ID:       r.ID,
		URL:      r.URL,
		Kind:     r.Kind,
		Attempts: 1,
	}
	if c.renderer == nil || !c.renderer.Available() {
		res.Outcome = classify.OutcomeError
		res.Problem = browser.ErrBrowserUnavailable.Error()
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		return res
	}

	rctx, cancel := context.WithTimeout(withRobotsEnabled(ctx, opts.RobotsEnabled()), time.Duration(opts.TimeoutMs)*time.Millisecond)
	defer cancel()

	task := browser.Task{
		URL:                r.URL,
		UserAgent:          c.userAgent,
		AcceptLanguage:     r.AcceptLanguage,
		Headers:            r.Headers,
		Mobile:             r.Mobile,
		ViewportWidth:      r.ViewportWidth,
		ViewportHeight:     r.ViewportHeight,
		WaitForMs:          r.WaitForMs,
		WaitSelector:       r.WaitSelector,
		Screenshot:         hasFormat(r.Formats, "screenshot"),
		ScreenshotFullPage: r.ScreenshotFullPage,
		ScreenshotQuality:  r.ScreenshotQuality,
		BlockTrackers:      r.BlockTrackers,
	}
	if r.Interact != nil {
		task.SessionID = r.Interact.SessionID
		task.OwnerKey = r.Interact.OwnerKey
		task.QuotaKey = r.Interact.QuotaKey
		task.KeepSession = r.Interact.KeepSession
		task.CloseSession = r.Interact.CloseSession
		task.IncludeActionScreenshots = r.Interact.IncludeScreenshots
		task.Actions = r.Interact.Actions
	}

	out, err := c.renderer.Execute(rctx, task)
	blockedCount := out.BlockedTrackers
	res.BlockedTrackers = &blockedCount
	if err != nil {
		res.Status = out.Status
		res.SessionID = out.SessionID
		res.ActionResults = out.ActionResults
		switch {
		case errors.Is(err, browser.ErrChallengeDetected):
			res.FinalURL = out.FinalURL
			res.Outcome = classify.OutcomeChallenge
			res.WAF = classify.ClassifyWAF(out.Status, out.Headers, []byte(out.HTML))
			res.Problem = RedactEmbeddedURLs(err.Error())
		case isSSRFBlockError(err):
			res.Status = 0
			res.Outcome = classify.OutcomeBlockedSSRF
			res.BlockedReason = "ssrf"
			res.Problem = "blocked by SSRF policy: non-public target address"
		case isDNSNotFoundError(err) || strings.Contains(strings.ToUpper(err.Error()), "ERR_NAME_NOT_RESOLVED"):
			res.Status = 0
			res.Outcome = classify.OutcomeDNSNotFound
			res.Problem = "domain does not exist (DNS NXDOMAIN)"
		default:
			res.Outcome = classify.OutcomeError
			res.Problem = RedactEmbeddedURLs(err.Error())
		}
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		return res
	}

	if task.URL == "" && task.CloseSession && len(task.Actions) == 0 { // a closed session, and no page
		res.SessionID, res.Outcome = out.SessionID, classify.OutcomeOK
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		return res
	}

	closeMintedSessionOnReject := func() {
		if out.SessionID != "" && task.SessionID == "" {
			_ = c.renderer.CloseSession(context.WithoutCancel(ctx), out.SessionID)
		}
	}

	if out.FinalURL != "" && c.allow != nil {
		if finalParsed, pErr := url.Parse(out.FinalURL); pErr != nil {
			closeMintedSessionOnReject()
			res.Outcome = classify.OutcomeError
			res.Problem = "invalid rendered finalUrl"
			res.DurationMs = c.Now().Sub(started).Milliseconds()
			return res
		} else if aErr := c.allow(finalParsed); aErr != nil {
			closeMintedSessionOnReject()
			res.Outcome = classify.OutcomeBlockedSSRF
			res.BlockedReason = "ssrf"
			res.Problem = ssrfProblemFromAllowErr(aErr)
			res.DurationMs = c.Now().Sub(started).Milliseconds()
			return res
		}
	}

	rawBody := []byte(out.HTML)
	if len(rawBody) > opts.MaxBytes {
		closeMintedSessionOnReject()
		res.Status = out.Status
		res.Bytes = opts.MaxBytes
		res.Truncated = true
		res.Outcome = classify.OutcomeError
		res.Problem = fmt.Sprintf("rendered DOM over %d bytes", opts.MaxBytes)
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		return res
	}

	if out.Status == 0 {
		closeMintedSessionOnReject()
		res.Outcome = classify.OutcomeError
		res.Problem = "the browser reported no HTTP status for the page"
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		return res
	}
	res.Status = out.Status
	res.Bytes = len(rawBody)
	if len(rawBody) > 0 {
		res.ContentType = "text/html; charset=utf-8"
	} else {
		res.ContentType = out.Headers.Get("content-type")
		if res.ContentType == "" {
			res.ContentType = "text/html; charset=utf-8"
		}
	}
	res.FinalURL = out.FinalURL
	res.Rendered = true
	res.SessionID = out.SessionID
	res.ScreenshotBase64 = out.ScreenshotBase64
	res.ActionScreenshots = out.ActionScreenshots
	res.ActionScrapes = out.ActionScrapes
	res.JavascriptReturns = out.JavascriptReturns
	res.ActionResults = out.ActionResults
	res.CapturedJSON = out.CapturedJSON
	res.PDFBase64 = out.PDFBase64
	res.WAF = classify.ClassifyWAF(res.Status, out.Headers, rawBody)
	res.Outcome, res.Problem = classify.Classify(classify.KindRender, res.Status, out.Headers, rawBody)

	if opts.IncludeBody && len(rawBody) > 0 {
		if utf8.Valid(rawBody) {
			res.Body = string(rawBody)
			res.BodyEncoding = "utf-8"
		} else {
			res.Body = base64.StdEncoding.EncodeToString(rawBody)
			res.BodyEncoding = "base64"
		}
	}
	c.enrichResult(ctx, r, opts, rawBody, &res)
	res.DurationMs = c.Now().Sub(started).Milliseconds()
	return res
}
