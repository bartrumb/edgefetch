package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/artifactpage"
	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/charset"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hostgaps"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

type ScrapeCacheLookup struct {
	Hit         bool           `json:"hit"`
	NotModified bool           `json:"notModified"`
	ETag        string         `json:"etag,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
}

type ScrapeCacheEntry struct {
	URL        string         `json:"url"`
	OwnerID    string         `json:"ownerId,omitempty"`
	Visibility string         `json:"visibility,omitempty"`
	ETag       string         `json:"etag,omitempty"`
	Payload    map[string]any `json:"payload"`
	StoredAtMs int64          `json:"storedAtMs"`
}

type ArtifactSliceRequest struct {
	ArtifactID    string `json:"artifactId"`
	OwnerID       string `json:"ownerId,omitempty"`
	Visibility    string `json:"visibility,omitempty"`
	CallerIsOwner bool   `json:"-"`
	Retention     string `json:"retention,omitempty"`
	Format        string `json:"format,omitempty"`
	Offset        int    `json:"offset"`
	Limit         int    `json:"limit"`
}

type ArtifactSlicePage struct {
	ArtifactID      string `json:"artifactId"`
	Content         string `json:"content,omitempty"`
	Format          string `json:"format"`
	RequestedFormat string `json:"requestedFormat,omitempty"`
	FormatFallback  string `json:"formatFallback,omitempty"`
	TotalChars      int    `json:"totalChars"`
	ReturnedChars   int    `json:"returnedChars"`
	Offset          int    `json:"offset"`
	RequestedOffset *int   `json:"requestedOffset,omitempty"`
	OffsetClamped   bool   `json:"offsetClamped,omitempty"`
	SyntheticFences bool   `json:"syntheticFences,omitempty"`
	Truncated       bool   `json:"truncated"`
	HasMore         bool   `json:"hasMore"`
	NextOffset      *int   `json:"nextOffset,omitempty"`
	MimeType        string `json:"mimeType,omitempty"`
	BodyEncoding    string `json:"bodyEncoding,omitempty"`
	TotalBytes      int    `json:"totalBytes,omitempty"`
	Note            string `json:"note,omitempty"`
}

// ArtifactDocument is a whole artifact opened for one caller. Slice returns the bytes [start, end) as read_artifact
// would serve them (sanitized when the store sanitizes slices).
type ArtifactDocument struct {
	Text  string
	Raw   bool
	Slice func(start, end int) string
}

type HostTelemetryEvent struct {
	Host        string `json:"host"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	Outcome     string `json:"outcome"`
	Via         string `json:"via"`
	AdapterID   string `json:"adapterId,omitempty"`
	DurationMs  int64  `json:"durationMs"`
	TimestampMs int64  `json:"timestampMs"`
}

type AsyncJobRecord struct {
	Kind         string            `json:"kind"`
	ID           string            `json:"id"`
	OwnerID      string            `json:"ownerId"`
	Status       string            `json:"status"`
	Total        int               `json:"total"`
	Completed    int               `json:"completed"`
	Failed       int               `json:"failed,omitempty"`
	RootURL      string            `json:"rootUrl,omitempty"`
	Visibility   string            `json:"visibility,omitempty"`
	CollectionID string            `json:"collectionId,omitempty"`
	Limit        int               `json:"limit,omitempty"`
	MaxDepth     *int              `json:"maxDepth,omitempty"`
	Data         []map[string]any  `json:"data,omitempty"`
	Errors       []map[string]any  `json:"errors,omitempty"`
	Trace        []crawl.TraceStep `json:"trace,omitempty"`
	Payload      map[string]any    `json:"payload,omitempty"`
	CreatedAtMs  int64             `json:"createdAtMs"`
	UpdatedAtMs  int64             `json:"updatedAtMs"`
}

type CollectionDocInput struct {
	CollectionID string `json:"collectionId"`
	OwnerID      string `json:"ownerId"`
	Visibility   string `json:"visibility"`
	DocumentID   string `json:"documentId"`
	PageID       string `json:"pageId"`
	URL          string `json:"url"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	Markdown     string `json:"markdown"`
	ContentState string `json:"contentState,omitempty"`
	FetchedAtMs  int64  `json:"fetchedAtMs"`
}

type CollectionSearchHit struct {
	CollectionID string  `json:"collectionId"`
	DocumentID   string  `json:"documentId,omitempty"`
	PageID       string  `json:"pageId,omitempty"`
	URL          string  `json:"url"`
	Title        string  `json:"title"`
	Snippet      string  `json:"snippet"`
	Score        float64 `json:"score"`
}

type WebSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
	// Collections are the names of the collections to read, and CollectionsChosen is set when the caller gave them.
	Collections       []string `json:"collections,omitempty"`
	CollectionsChosen bool     `json:"-"`
	// Private keeps the search out of the cache all users share. A member's searches always are private.
	Private        bool     `json:"-"`
	Ephemeral      bool     `json:"-"`
	CanFetchPhotos bool     `json:"-"`
	RequestHost    string   `json:"-"`
	Sources        []string `json:"sources,omitempty"`
	Scrape         bool     `json:"scrape,omitempty"`
	MaxChars       int      `json:"maxChars,omitempty"`
	OwnerID        string   `json:"ownerId,omitempty"`
	Visibility     string   `json:"visibility,omitempty"`
	// Payload is the caller's full search body (mode, providers, time range, domains, rerank, …), planned in Go
	// (package websearch) exactly as on the Cloudflare hub.
	Payload map[string]any `json:"-"`
}

type WebSearchHit struct {
	websearch.Result
	// Description and Snippet repeat Content under its older names.
	Description string `json:"description,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
	Markdown    string `json:"markdown,omitempty"`
}

type WebSearchResponse struct {
	Provider string         `json:"provider"`
	Query    string         `json:"query"`
	Results  []WebSearchHit `json:"results"`
	// Status is the HTTP status returned by the search engine (0 or 200 on success; 502/503 when all external providers failed).
	Status int `json:"-"`
	// FailedProviders counts the search providers that were asked and failed.
	FailedProviders int `json:"-"`
	// Details are the other fields of the reply, such as `via`, `providerErrors` and `trace`.
	Details map[string]any `json:"-"`
}

type ConnectedMcpConfig struct {
	ID               string            `json:"id"`
	UserID           string            `json:"userId,omitempty"`
	Slug             string            `json:"slug,omitempty"`
	Name             string            `json:"name"`
	EndpointURL      string            `json:"endpointUrl"`
	Transport        string            `json:"transport"`
	AuthType         string            `json:"authType"`
	Enabled          bool              `json:"enabled"`
	AutoRouteScrape  bool              `json:"autoRouteScrape,omitempty"`
	DomainPatterns   []string          `json:"domainPatterns,omitempty"`
	Description      string            `json:"description,omitempty"`
	ToolsCache       []map[string]any  `json:"toolsCache,omitempty"`
	SealedAuth       string            `json:"sealedAuth,omitempty"`
	PlainHeaders     map[string]string `json:"plainHeaders,omitempty"`
	OAuthAccessToken string            `json:"-"`
	TrustTier        string            `json:"trustTier,omitempty"`
	Untrusted        bool              `json:"untrusted,omitempty"`
	Source           string            `json:"source,omitempty"`
	UpdatedAtMs      int64             `json:"updatedAtMs,omitempty"`
}

// RouteDeps decouples `/v1/*`, `/v2/*`, `/compat/*`, and `/mcp` handlers from storage/auth concrete types.
type RouteDeps struct {
	DispatchFetch              func(ctx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (reply crawl.FetchReply, via string, status int, err error)
	HasBrowserCapability       func() bool
	AllowURL                   func(*url.URL) error
	OperatorClient             *http.Client
	ForbidLoopbackMCP          bool
	RequireOwnerForLoopbackMCP bool
	OtelExporter               *otel.Exporter
	Getenv                     func(string) string
	RobotsBypassHosts          []string
	GetRobotsBypassHosts       func() []string
	SessionSecret              string
	PublicOrigin               string
	RedirectAllowlist          []string
	VaultMasterKey             string
	ListAgents                 func() map[string]any
	Capabilities               func() map[string]any

	LookupScrapeCache func(ctx context.Context, rawURL, ownerID string, maxAgeMs int64, ifNoneMatch string) (ScrapeCacheLookup, error)
	// SwapLastVersion keeps a page for the next comparison and returns the version kept before, or nil.
	SwapLastVersion         func(ownerID string, private bool, pageURL, markdown string) (previous *string)
	StoreScrapeCache        func(ctx context.Context, entry ScrapeCacheEntry) error
	PersistMarkdownArtifact func(ctx context.Context, markdown, ownerID, visibility string) (artifactID string, err error)
	PersistRawArtifact      func(ctx context.Context, raw, ownerID, visibility string) (artifactID string, err error)
	ReadArtifactPage        func(ctx context.Context, req ArtifactSliceRequest) (*ArtifactSlicePage, int, string, error)
	// StoreText keeps a fetched text as it is and returns its `set:` ID.
	StoreText func(ctx context.Context, ownerID, contentType, text string) (artifactID string, err error)
	// OpenArtifactSet opens a large download by the hash in its `set:` ID, under the same access rules.
	OpenArtifactSet func(ctx context.Context, req ArtifactSliceRequest, sha string) (*hubstore.ArtifactSet, bool)
	// OpenArtifactText backs search_artifact with the same access rules as ReadArtifactPage.
	OpenArtifactText     func(ctx context.Context, req ArtifactSliceRequest) (*ArtifactDocument, int, string)
	RecordHostTelemetry  func(ctx context.Context, ev HostTelemetryEvent)
	RecordEvent          func(ev hubevent.Event)
	ListHosts            func(ctx context.Context, limit int) ([]map[string]any, error)
	HostGaps             func(sinceMs int64) []hostgaps.Host
	PutAsyncJob          func(ctx context.Context, rec AsyncJobRecord) error
	GetAsyncJob          func(ctx context.Context, kind, id, ownerID string) (*AsyncJobRecord, bool)
	CancelAsyncJob       func(ctx context.Context, kind, id, ownerID string) bool
	IngestCollectionPage func(ctx context.Context, doc CollectionDocInput) (indexedChunks int, err error)
	CheckCollectionQuota func(ownerID, collectionID string, addChunks int, addBytes int64) bool
	SearchCollection     func(ctx context.Context, collectionID, query, ownerID string, limit int) ([]CollectionSearchHit, error)
	ExecuteWebSearch     func(ctx context.Context, req WebSearchRequest) (*WebSearchResponse, error)
	SearchSpend          func(days int, now time.Time) []hubstore.SearchSpendDay
	CatalogStore         *catalogStore
	// Salaries keeps the pay ranges that jobs searches return. Nil keeps them in memory.
	Salaries         *hubstore.SalaryLog
	ListConnectedMcp func(ctx context.Context, ownerID string) ([]ConnectedMcpConfig, error)
	// SaveConnectedMcpTools stores the sanitised tool list of a connector, which call_tool is later checked against.
	SaveConnectedMcpTools func(ownerID, serverID, remoteURL string, tools []mcpfed.CachedMCPToolSchema)
	// Now returns the current time for content-state expiry checks; nil uses time.Now.
	Now func() time.Time
}

const interactSessionTTL = 3 * time.Minute

type interactSessionEntry struct {
	url              string
	backendSessionID string
	principalKey     string
	quotaOwnerKey    string
	siteID           string
	expiresAt        time.Time
}

type ingestTabRateWindow struct {
	count   int
	resetAt time.Time
}

type memoryArtifactEntry struct {
	content    string
	ownerID    string
	visibility string
	raw        bool
}

type MemoryRouteStore struct {
	mu               sync.RWMutex
	scrapeCache      map[string]ScrapeCacheEntry
	artifacts        map[string]memoryArtifactEntry
	jobs             map[string]AsyncJobRecord
	collections      map[string][]CollectionDocInput
	interactSessions map[string]interactSessionEntry
	ingestTabRates   map[string]ingestTabRateWindow
}

func NewMemoryRouteStore() *MemoryRouteStore {
	return &MemoryRouteStore{
		scrapeCache:      make(map[string]ScrapeCacheEntry),
		artifacts:        make(map[string]memoryArtifactEntry),
		jobs:             make(map[string]AsyncJobRecord),
		collections:      make(map[string][]CollectionDocInput),
		interactSessions: make(map[string]interactSessionEntry),
		ingestTabRates:   make(map[string]ingestTabRateWindow),
	}
}

type RouteHandler struct {
	deps   RouteDeps
	mem    *MemoryRouteStore
	catSt  *catalogStore
	opCli  *http.Client
	pubCli *http.Client

	salaries *hubstore.SalaryLog
	jobs     *backgroundJobs
	agents   agentRuns

	jobPages  *jobs.PageCache
	jobBoards *jobs.MemoryBoardStore
	shopHosts *shopifyHostCache

	robotsMu       sync.Mutex
	robotsCache    map[string]outboundRobotsEntry
	robotsInFlight map[string]chan struct{}

	mcpCallsMu     sync.Mutex
	mcpCallsByUser map[string]int

	keyedMu        sync.Mutex
	keyedHostLocks map[string]*keyedHostLock
	keyedLastFetch map[string]time.Time
	keyedSleep     func(context.Context, time.Duration) error
}

func newPublicEgressClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   politeness.RejectNonPublicPeer,
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 25 * time.Second,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       60 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func NewRouteHandler(deps RouteDeps) *RouteHandler {
	catSt := deps.CatalogStore
	if catSt == nil {
		catSt = newCatalogStore()
	}
	pubCli := newPublicEgressClient()
	opCli := deps.OperatorClient
	if opCli == nil {
		opCli = pubCli
	}
	salaries := deps.Salaries
	if salaries == nil {
		salaries = hubstore.NewSalaryLog("")
	}
	h := &RouteHandler{
		deps: deps, mem: NewMemoryRouteStore(), catSt: catSt, opCli: opCli, pubCli: pubCli, salaries: salaries, jobs: newBackgroundJobs(),
		jobPages: jobs.NewPageCache(), jobBoards: jobs.NewMemoryBoardStore(), shopHosts: newShopifyHostCache(),
		robotsCache: make(map[string]outboundRobotsEntry), robotsInFlight: make(map[string]chan struct{}),
		mcpCallsByUser: make(map[string]int), keyedHostLocks: make(map[string]*keyedHostLock), keyedLastFetch: make(map[string]time.Time),
	}
	h.deps.DispatchFetch = h.withSafeAddresses(deps.DispatchFetch)
	return h
}

func (h *RouteHandler) mayUseLoopbackMCP(rowOwner, host string) bool {
	return isLoopbackHostnameOnly(host) &&
		h.deps.OperatorClient != nil &&
		!h.deps.ForbidLoopbackMCP &&
		(!h.deps.RequireOwnerForLoopbackMCP || rowOwner == "" || rowOwner == "owner")
}

func (h *RouteHandler) safeOutboundClientFor(u *url.URL, allowLoopback bool) *http.Client {
	if allowLoopback && u != nil && isLoopbackHostnameOnly(u.Hostname()) && h.deps.OperatorClient != nil {
		return h.opCli
	}
	return h.pubCli
}

func NewServerRouteDeps(s *Server) RouteDeps {
	return RouteDeps{
		DispatchFetch: s.DispatchOrFallback,
		HasBrowserCapability: func() bool {
			s.mu.Lock()
			for _, sess := range s.agents {
				if sess.hasCapability("browser-v1") {
					s.mu.Unlock()
					return true
				}
			}
			s.mu.Unlock()
			hasAgentAuth := s.cfg.AgentToken != "" || len(s.cfg.AgentTokens) > 0
			if !hasAgentAuth && s.cfg.FallbackCrawler != nil {
				for _, c := range s.cfg.FallbackCrawler.Capabilities() {
					if c == "browser-v1" {
						return true
					}
				}
			}
			return false
		},
		AllowURL:      s.allow,
		OtelExporter:  s.cfg.OtelExporter,
		Getenv:        os.Getenv,
		SessionSecret: s.cfg.CallerToken,
		ListAgents:    s.ListAgents,
		CatalogStore:  newCatalogStore(),
	}
}

func (h *RouteHandler) allowURL(u *url.URL) error {
	if h.deps.AllowURL != nil {
		return h.deps.AllowURL(u)
	}
	return crawl.PublicHTTPS(u)
}

func (h *RouteHandler) getenv(key string) string {
	if h.deps.Getenv != nil {
		return h.deps.Getenv(key)
	}
	return ""
}

func (h *RouteHandler) now() time.Time {
	if h != nil && h.deps.Now != nil {
		return h.deps.Now()
	}
	return time.Now()
}

// effectiveRobotsBypassHosts are the sites whose robots.txt a request may ask to ignore: those this hub's owner listed or,
// for a relayed request, those the other hub's owner did.
func (h *RouteHandler) effectiveRobotsBypassHosts(ctx context.Context) []string {
	if c, relayed := relayCallerOf(ctx); relayed {
		return c.RobotsBypassHosts
	}
	if h.deps.GetRobotsBypassHosts != nil {
		return h.deps.GetRobotsBypassHosts()
	}
	return h.deps.RobotsBypassHosts
}

func (h *RouteHandler) llmEnvConfig() agentloop.LLMEnvConfig {
	return agentloop.LLMEnvConfig{
		EdgeFetchLLMProvider:        h.getenv("EDGEFETCH_LLM_PROVIDER"),
		EdgeFetchLLMBaseURL:         firstNonEmpty(h.getenv("EDGEFETCH_LLM_BASE_URL"), h.getenv("LLM_BASE_URL")),
		EdgeFetchLLMAPIKey:          h.getenv("EDGEFETCH_LLM_API_KEY"),
		EdgeFetchLLMModel:           firstNonEmpty(h.getenv("EDGEFETCH_LLM_MODEL"), h.getenv("LLM_MODEL")),
		EdgeFetchAllowLocalOverride: h.getenv("EDGEFETCH_ALLOW_LOCAL_LLM_OVERRIDE"),
		OllamaHost:                  h.getenv("OLLAMA_HOST"),
		OpenAIAPIKey:                h.getenv("OPENAI_API_KEY"),
		OpenRouterAPIKey:            h.getenv("OPENROUTER_API_KEY"),
		AnthropicAPIKey:             h.getenv("ANTHROPIC_API_KEY"),
		GeminiAPIKey:                h.getenv("GEMINI_API_KEY"),
	}
}

func (h *RouteHandler) hasBrowser() bool {
	return h.deps.HasBrowserCapability != nil && h.deps.HasBrowserCapability()
}

func (h *RouteHandler) principalOf(r *http.Request) AuthPrincipal {
	p := PrincipalFromContext(r.Context())
	if p.Authenticated {
		return p
	}
	return AuthPrincipal{Authenticated: true, Kind: "owner", UserID: "owner", Role: "owner", Scopes: []string{"crawl:read", "crawl:fetch", "mcp:call"}, IsOwner: true}
}

var ephemeralSessionSecret = sync.OnceValue(func() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("edgefetch: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
})

func (h *RouteHandler) sessionSecret() string {
	if s := firstNonEmpty(h.deps.SessionSecret, h.getenv("EDGEFETCH_SESSION_SECRET"), h.getenv("EDGEFETCH_CALLER_TOKEN")); s != "" {
		return s
	}
	return ephemeralSessionSecret()
}

func (h *RouteHandler) publicOriginOf(r *http.Request) string {
	if r != nil {
		if orig := hubauth.OriginFromContext(r.Context()); orig != "" {
			return orig
		}
	}
	if orig := strings.TrimRight(h.deps.PublicOrigin, "/"); orig != "" {
		return orig
	}
	if orig, _, _ := hubrules.ParsePublicOrigin(h.getenv("EDGEFETCH_PUBLIC_ORIGIN")); orig != "" {
		return orig
	}
	if r == nil {
		return "http://127.0.0.1"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if r.Host != "" {
		if parsed, _, _ := hubrules.ParsePublicOrigin(scheme + "://" + r.Host); parsed != "" {
			if u, err := url.Parse(parsed); err == nil && isLoopbackHostnameOnly(u.Hostname()) {
				return parsed
			}
		}
	}
	return scheme + "://127.0.0.1"
}

func (h *RouteHandler) listAgents() map[string]any {
	if h.deps.ListAgents != nil {
		return h.deps.ListAgents()
	}
	return map[string]any{"connected": 0, "agents": []AgentInfo{}}
}

func sha256HexStr(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (h *RouteHandler) persistArtifact(ctx context.Context, md, ownerID, visibility string) string {
	if caller, ok := relayCallerOf(ctx); ok {
		return caller.store(md, visibility)
	}
	if h.deps.PersistMarkdownArtifact != nil {
		if id, err := h.deps.PersistMarkdownArtifact(ctx, md, ownerID, visibility); err == nil && id != "" {
			return id
		}
	}
	id := sha256HexStr(md)
	vis := strings.ToLower(strings.TrimSpace(visibility))
	if vis == "" {
		vis = "public"
	}
	owner := firstNonEmpty(strings.TrimSpace(ownerID), "owner")
	h.mem.mu.Lock()
	h.mem.artifacts[id] = memoryArtifactEntry{content: md, ownerID: owner, visibility: vis}
	h.mem.mu.Unlock()
	return id
}

func (h *RouteHandler) persistRawArtifact(ctx context.Context, raw, ownerID, visibility string) string {
	if caller, ok := relayCallerOf(ctx); ok {
		return caller.storeRaw(raw, visibility)
	}
	if h.deps.PersistRawArtifact != nil {
		if id, err := h.deps.PersistRawArtifact(ctx, raw, ownerID, visibility); err == nil && id != "" {
			return id
		}
	}
	id := sha256HexStr(raw)
	vis := strings.ToLower(strings.TrimSpace(visibility))
	if vis == "" {
		vis = "public"
	}
	owner := firstNonEmpty(strings.TrimSpace(ownerID), "owner")
	h.mem.mu.Lock()
	h.mem.artifacts[id] = memoryArtifactEntry{content: raw, ownerID: owner, visibility: vis, raw: true}
	h.mem.mu.Unlock()
	return id
}

func (h *RouteHandler) readArtifact(ctx context.Context, req ArtifactSliceRequest) (*ArtifactSlicePage, int, string) {
	if _, _, ok := artifactpage.ReadID(req.ArtifactID); !ok {
		return nil, artifactpage.InvalidID.Status, artifactpage.InvalidID.Code
	}
	// Only the form of text is kept, so that the page is labelled with what was served and never with what was asked.
	req.Format = artifactpage.StoredForm(req.Format)
	if set, isSet := h.openSet(ctx, req); isSet {
		if set == nil {
			return nil, http.StatusNotFound, "artifact_not_found"
		}
		text, start, ok := set.Page(req.Offset, req.Limit)
		if !ok {
			return nil, http.StatusNotFound, "artifact_not_found"
		}
		pg := &ArtifactSlicePage{ArtifactID: set.ID, Content: text, Format: "raw", TotalChars: set.Index.Bytes, ReturnedChars: len(text), Offset: start}
		if req.Format == "markdown" {
			pg.RequestedFormat = "markdown"
			pg.FormatFallback = "raw_no_derived_markdown"
		}
		if req.Offset > set.Index.Bytes || req.Offset < 0 {
			reqOff := req.Offset
			pg.RequestedOffset, pg.OffsetClamped = &reqOff, true
		}
		if end := start + len(text); end < set.Index.Bytes {
			pg.Truncated, pg.HasMore, pg.NextOffset = true, true, &end
		}
		return pg, http.StatusOK, ""
	}
	if h.deps.ReadArtifactPage != nil {
		pg, st, code, _ := h.deps.ReadArtifactPage(ctx, req)
		if pg != nil && req.Offset > pg.TotalChars && !pg.OffsetClamped {
			reqOff := req.Offset
			pg.RequestedOffset, pg.OffsetClamped = &reqOff, true
		}
		return pg, st, code
	}
	ent, st, code := h.memoryArtifactEntry(req)
	if st != http.StatusOK {
		return nil, st, code
	}
	md := ent.content
	cut := artifactpage.Cut(len(md), req.Offset, artifactpage.Limit(req.Limit), func(i int) bool { return !utf8.RuneStart(md[i]) })
	fmtOut := "markdown"
	var outReqFmt, fmtFallback string
	if ent.raw {
		fmtOut = "raw"
		if req.Format == "markdown" {
			outReqFmt = "markdown"
			fmtFallback = "raw_no_derived_markdown"
		}
	} else if req.Format == "raw" {
		fmtOut = "raw"
	}
	rawSlice := md[cut.Start:cut.End]
	sliceText := rawSlice
	syntheticFences := false
	if fmtOut != "raw" {
		sliceText = extract.SanitizeMarkdownPageSlice(md, cut.Start, rawSlice, false, nil)
		syntheticFences = extract.HasSyntheticFences(rawSlice, sliceText)
	}
	pg := &ArtifactSlicePage{
		ArtifactID: req.ArtifactID, Content: sliceText, Format: fmtOut, RequestedFormat: outReqFmt, FormatFallback: fmtFallback, TotalChars: len(md),
		ReturnedChars: len(sliceText), Offset: cut.Start, Truncated: cut.Next != nil, HasMore: cut.Next != nil, NextOffset: cut.Next, SyntheticFences: syntheticFences,
	}
	if req.Offset > len(md) {
		reqOff := req.Offset
		pg.RequestedOffset, pg.OffsetClamped = &reqOff, true
	}
	return pg, http.StatusOK, ""
}

// openSet resolves a `set:` ID. isSet is false for any other ID; set is nil when the caller cannot have it.
func (h *RouteHandler) openSet(ctx context.Context, req ArtifactSliceRequest) (set *hubstore.ArtifactSet, isSet bool) {
	id := strings.ToLower(strings.TrimSpace(req.ArtifactID))
	if !strings.HasPrefix(id, artifactset.IDPrefix) {
		return nil, false
	}
	if sha, ok := artifactset.SHAFromID(id); ok && h.deps.OpenArtifactSet != nil {
		if found, ok := h.deps.OpenArtifactSet(ctx, req, sha); ok {
			return found, true
		}
	}
	return nil, true
}

// memoryArtifactEntry looks an artifact up in the process-local store used when no disk store is configured.
func (h *RouteHandler) memoryArtifactEntry(req ArtifactSliceRequest) (ent memoryArtifactEntry, status int, errCode string) {
	cleanID := strings.ToLower(strings.TrimSpace(req.ArtifactID))
	h.mem.mu.RLock()
	ent, ok := h.mem.artifacts[cleanID]
	if !ok && strings.HasPrefix(cleanID, "md:") {
		ent, ok = h.mem.artifacts[cleanID[3:]]
	}
	h.mem.mu.RUnlock()
	if !ok {
		return memoryArtifactEntry{}, http.StatusNotFound, "artifact_not_found"
	}
	reqOwner := firstNonEmpty(strings.TrimSpace(req.OwnerID), "owner")
	if !req.CallerIsOwner && ent.ownerID != reqOwner && (ent.visibility == "private" || req.Visibility == "private") {
		return memoryArtifactEntry{}, http.StatusNotFound, "artifact_not_found"
	}
	return ent, http.StatusOK, ""
}

// searchArtifact runs search_artifact (internal/artifactsearch) over an artifact opened with read_artifact's access
// rules, keeping the reply within maxChars. Offsets are bytes, the unit readArtifact pages in.
func (h *RouteHandler) searchArtifact(ctx context.Context, req ArtifactSliceRequest, args map[string]any, maxChars int) (*artifactsearch.Result, *artifactsearch.Error) {
	cleanID := strings.ToLower(strings.TrimSpace(req.ArtifactID))
	if set, isSet := h.openSet(ctx, req); isSet {
		q, qErr := artifactsearch.ParseQuery(args, cleanID+"|raw")
		if qErr != nil {
			return nil, qErr
		}
		if set == nil {
			return nil, &artifactsearch.Error{Status: http.StatusNotFound, Code: "artifact_not_found", Message: "Artifact was not found or has expired."}
		}
		return set.Search(q, set.ID, maxChars)
	}
	var doc *ArtifactDocument
	var st int
	var code string
	switch {
	case h.deps.OpenArtifactText != nil:
		doc, st, code = h.deps.OpenArtifactText(ctx, req)
	case h.deps.ReadArtifactPage == nil:
		var ent memoryArtifactEntry
		if ent, st, code = h.memoryArtifactEntry(req); st == http.StatusOK {
			text := ent.content
			doc = &ArtifactDocument{Text: text, Raw: ent.raw, Slice: func(start, end int) string { return text[start:end] }}
		}
	default:
		return nil, &artifactsearch.Error{Status: http.StatusNotImplemented, Code: "search_not_supported", Message: "This artifact store cannot be searched."}
	}
	format := firstNonEmpty(req.Format, "markdown")
	if doc != nil && doc.Raw {
		format = "raw"
	}
	q, qErr := artifactsearch.ParseQuery(args, cleanID+"|"+format)
	if qErr != nil {
		return nil, qErr
	}
	if doc == nil {
		return nil, &artifactsearch.Error{Status: st, Code: firstNonEmpty(code, "artifact_not_found"), Message: "Artifact was not found or has expired."}
	}
	return artifactsearch.Run(q, false, doc.Text, req.ArtifactID, format, maxChars, func(w artifactsearch.Window) string {
		return doc.Slice(w.Offset, w.Offset+w.Length)
	})
}

func (h *RouteHandler) putJob(ctx context.Context, rec AsyncJobRecord) {
	if h.deps.PutAsyncJob != nil {
		_ = h.deps.PutAsyncJob(ctx, rec)
		return
	}
	h.mem.mu.Lock()
	k := rec.Kind + ":" + rec.ID
	if existing, ok := h.mem.jobs[k]; ok && existing.Status == jobCancelled && rec.Status != jobCancelled {
		h.mem.mu.Unlock()
		return
	}
	h.mem.jobs[k] = rec
	dropOldJobs(h.mem.jobs, time.Now())
	h.mem.mu.Unlock()
}

func (h *RouteHandler) storedJob(ctx context.Context, kind, id, ownerID string) (*AsyncJobRecord, bool) {
	if h.deps.GetAsyncJob != nil {
		return h.deps.GetAsyncJob(ctx, kind, id, ownerID)
	}
	h.mem.mu.RLock()
	rec, ok := h.mem.jobs[kind+":"+id]
	h.mem.mu.RUnlock()
	if !ok || !mayAccessJob(rec.OwnerID, ownerID) {
		return nil, false
	}
	cp := rec
	return &cp, true
}

func (h *RouteHandler) cancelStoredJob(ctx context.Context, kind, id, ownerID string) bool {
	if h.deps.CancelAsyncJob != nil {
		return h.deps.CancelAsyncJob(ctx, kind, id, ownerID)
	}
	h.mem.mu.Lock()
	defer h.mem.mu.Unlock()
	k := kind + ":" + id
	rec, ok := h.mem.jobs[k]
	if !ok || !mayAccessJob(rec.OwnerID, ownerID) {
		return false
	}
	if jobIsActive(rec.Status) {
		rec.Status = jobCancelled
		if rec.Payload != nil {
			cp := cloneMap(rec.Payload)
			cp["status"] = jobCancelled
			rec.Payload = cp
		}
		rec.UpdatedAtMs = time.Now().UnixMilli()
		h.mem.jobs[k] = rec
	}
	return true
}

func (h *RouteHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.TryServeRoute(w, r) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
	}
}

// HandleArtifactByID serves `GET /v1/artifacts/:id` with checkpoint-safe slice paging and tenant isolation, and
// `GET /v1/artifacts/:id/search` (search_artifact) under the same scope and access rules.
func (h *RouteHandler) HandleArtifactByID(w http.ResponseWriter, r *http.Request, artifactID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.artifacts", 1, nil)
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	artifactID, search := strings.CutSuffix(strings.TrimSpace(artifactID), "/search")
	q := r.URL.Query()
	offset, _ := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	limit, _ := strconv.Atoi(strings.TrimSpace(firstNonEmpty(q.Get("maxChars"), q.Get("limit"))))
	vis := "public"
	if !p.IsTrueOwner() && p.EffectiveOwnerID() != "owner" {
		vis = "private"
	}
	choice, refusal := artifactpage.ReadContentChoice(q.Get("content"), q.Get("format"))
	if refusal != nil {
		statusOut = refusal.Status
		writeJSON(w, refusal.Status, map[string]any{"ok": false, "error": refusal.Code, "message": refusal.Message})
		return
	}
	req := ArtifactSliceRequest{
		ArtifactID:    strings.TrimSpace(artifactID),
		OwnerID:       p.EffectiveOwnerID(),
		Visibility:    vis,
		CallerIsOwner: p.IsTrueOwner(),
		Format:        choice.Form,
		Offset:        offset,
		Limit:         limit,
	}
	if search {
		args := make(map[string]any, len(q))
		for k := range q {
			args[k] = q.Get(k)
		}
		res, sErr := h.searchArtifact(r.Context(), req, args, extract.MCPSafeInlineChars)
		if sErr != nil {
			statusOut = sErr.Status
			writeJSON(w, sErr.Status, artifactSearchErrorBody(sErr))
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	pg, st, errCode := h.readArtifact(r.Context(), req)
	statusOut = st
	if st != http.StatusOK || pg == nil {
		if errCode == "" {
			errCode = "not_found"
		}
		out := map[string]any{"ok": false, "error": errCode}
		if errCode == artifactpage.InvalidID.Code {
			out["message"] = artifactpage.InvalidID.Message
		}
		writeJSON(w, st, out)
		return
	}
	resp := map[string]any{
		"ok":            true,
		"id":            pg.ArtifactID,
		"artifactId":    pg.ArtifactID,
		"blobSha256":    pg.ArtifactID,
		"content":       pg.Content,
		"format":        pg.Format,
		"offset":        pg.Offset,
		"totalChars":    pg.TotalChars,
		"returnedChars": pg.ReturnedChars,
		"truncated":     pg.Truncated,
		"hasMore":       pg.Truncated,
		"nextOffset":    pg.NextOffset,
	}
	if pg.Format != "raw" {
		resp["markdown"] = pg.Content
	}
	if pg.BodyEncoding != "" {
		resp["bodyEncoding"] = pg.BodyEncoding
	}
	if pg.TotalBytes > 0 {
		resp["totalBytes"] = pg.TotalBytes
	}
	if pg.RequestedFormat != "" {
		resp["requestedFormat"] = pg.RequestedFormat
	}
	if pg.FormatFallback != "" {
		resp["formatFallback"] = pg.FormatFallback
	}
	if pg.RequestedOffset != nil {
		resp["requestedOffset"] = *pg.RequestedOffset
	}
	if pg.OffsetClamped {
		resp["offsetClamped"] = true
	}
	if pg.SyntheticFences {
		resp["syntheticFences"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

func artifactSearchErrorBody(e *artifactsearch.Error) map[string]any {
	return map[string]any{"ok": false, "status": e.Status, "error": e.Code, "message": e.Message}
}

func (h *RouteHandler) TryServeRoute(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/mcp":
		h.HandleMCP(w, r)
	case h.HandleCompat(w, r):
	case p == "/v1/scrape" && r.Method == http.MethodPost:
		h.HandleScrape(w, r)
	case p == "/v1/extract" && r.Method == http.MethodPost:
		h.HandleExtract(w, r)
	case p == "/v1/map" && r.Method == http.MethodPost:
		h.HandleMap(w, r)
	case p == "/v1/interact" && r.Method == http.MethodPost:
		h.HandleInteract(w, r)
	case p == "/v1/ingest-tab" && (r.Method == http.MethodPost || r.Method == http.MethodOptions):
		h.HandleIngestTab(w, r)
	case strings.HasPrefix(p, "/v1/collections/") && strings.HasSuffix(p, "/search") && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		h.HandleCollectionSearch(w, r, strings.TrimSuffix(strings.TrimPrefix(p, "/v1/collections/"), "/search"))
	case p == "/v1/search" && r.Method == http.MethodPost:
		h.HandleSearch(w, r)
	case p == "/v1/search/spend" && r.Method == http.MethodGet:
		h.HandleSearchSpend(w, r)
	case p == "/v1/hosts" && r.Method == http.MethodGet:
		h.HandleHosts(w, r, false)
	case p == "/v1/hosts/gaps" && r.Method == http.MethodGet:
		h.HandleHosts(w, r, true)
	case p == "/v1/jobs" && r.Method == http.MethodPost:
		h.HandleJobs(w, r)
	case p == "/v1/company" && r.Method == http.MethodPost:
		h.HandleCompany(w, r)
	case p == "/v1/salaries" && r.Method == http.MethodPost:
		h.HandleSalaries(w, r)
	case p == "/v1/catalog" && r.Method == http.MethodPost:
		h.HandleCatalog(w, r)
	case strings.HasPrefix(p, "/v1/catalog/") && strings.HasSuffix(p, "/records") && r.Method == http.MethodGet:
		h.HandleCatalogRecords(w, r, strings.TrimSuffix(strings.TrimPrefix(p, "/v1/catalog/"), "/records"))
	case strings.HasPrefix(p, "/v1/catalog/") && r.Method == http.MethodGet:
		h.HandleCatalogStatus(w, r, strings.TrimPrefix(p, "/v1/catalog/"))
	case p == "/v1/batch/scrape" && r.Method == http.MethodPost:
		h.HandleBatchScrape(w, r)
	case strings.HasPrefix(p, "/v1/batch/scrape/"):
		h.HandleBatchScrapeByID(w, r, strings.TrimPrefix(p, "/v1/batch/scrape/"))
	case p == "/v1/crawl/params-preview" && r.Method == http.MethodPost:
		h.HandleCrawlParamsPreview(w, r)
	case p == "/v1/crawl" && r.Method == http.MethodPost:
		h.HandleCrawl(w, r)
	case strings.HasPrefix(p, "/v1/crawl/"):
		h.HandleCrawlByID(w, r, strings.TrimPrefix(p, "/v1/crawl/"))
	case p == "/v1/agent" && r.Method == http.MethodPost:
		h.HandleAgent(w, r)
	case strings.HasPrefix(p, "/v1/agent/") && strings.HasSuffix(p, "/trace") && r.Method == http.MethodGet:
		h.HandleAgentTrace(w, r, strings.TrimSuffix(strings.TrimPrefix(p, "/v1/agent/"), "/trace"))
	case strings.HasPrefix(p, "/v1/agent/"):
		h.HandleAgentByID(w, r, strings.TrimPrefix(p, "/v1/agent/"))
	case strings.HasPrefix(p, "/v1/artifacts/") && r.Method == http.MethodGet:
		h.HandleArtifactByID(w, r, strings.TrimPrefix(p, "/v1/artifacts/"))
	case p == "/v1/mcp/registry" && r.Method == http.MethodGet:
		h.HandleMCPRegistry(w, r)
	case p == "/v1/mcp/query" && r.Method == http.MethodPost:
		h.HandleMCPQuery(w, r)
	default:
		return false
	}
	return true
}

// decodeReplyBodyString returns the body as text in UTF-8, or its bytes when it is not text.
func decodeReplyBodyString(res crawl.Result) string {
	if b, err := res.DecodeBody(); err == nil && len(b) > 0 {
		return charset.Text(b, res.ContentType)
	}
	return res.Body
}

func hasContentSignalDisallowed(res crawl.Result) bool {
	if res.Outcome == classify.Outcome("content_signal_disallowed") || res.BlockedReason == "content-signal" || res.BlockedReason == "content_signal_disallowed" {
		return true
	}
	probLower := strings.ToLower(res.Problem)
	if strings.Contains(probLower, "content-signal") || strings.Contains(probLower, "ai-input=no") {
		return true
	}
	for k, v := range res.ResponseHeaders {
		if strings.EqualFold(k, "content-signal") && politeness.HasContentSignalDisallowed(v) {
			return true
		}
	}
	return false
}
