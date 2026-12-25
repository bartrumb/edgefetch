package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// Hub relay: the Cloudflare hub forwards whole API requests to a connected node, which answers them with the full Go hub
// running in-process. That hub checks the caller, keeps the results and never reads a page itself.

const (
	// MaxRelayRequestBytes caps a relayed request body (decoded).
	MaxRelayRequestBytes = 4 << 20
	// MaxRelayResponseBytes caps a relayed response body; larger responses fail with 502 relay_response_too_large.
	MaxRelayResponseBytes = 16 << 20
	// MaxRelayArtifactBytes caps the pages sent along with one response. A page over the cap is cut without a stored
	// copy. Together with the largest response it stays below what the hub reads of a reply.
	MaxRelayArtifactBytes = 8 << 20
	// MaxRelayFetches caps how many fetches one response reports.
	MaxRelayFetches = 500
	// maxRelayReplyBytes is the hub's limit for the whole reply (MAX_RELAY_REPLY_BYTES in hub/src/node-relay.ts).
	maxRelayReplyBytes = 24 << 20
	// maxConcurrentRelays bounds in-flight relayed requests per node. Up to maxQueuedRelays additional requests wait
	// relayQueueWait for a turn; anything beyond that is refused immediately as busy.
	maxConcurrentRelays = 8
	maxQueuedRelays     = maxConcurrentRelays * 2
	relayTimeout        = 120 * time.Second
	relayQueueWait      = 20 * time.Second
	relaySearchTimeout  = 20 * time.Second
	maxRelaySearchReply = 1 << 20
)

// RelayRequest is one hub HTTP request forwarded to this node.
type RelayRequest struct {
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	RawQuery string            `json:"rawQuery,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	BodyB64  string            `json:"bodyB64,omitempty"`
	// UserID is the caller the hub authenticated. Empty or "owner" is the hub's owner.
	UserID string `json:"userId,omitempty"`
	// KeepNothing tells the node to return no page to store, and to name none in its answer.
	KeepNothing bool `json:"keepNothing,omitempty"`
	// Principal is the client the caller used. A browser session belongs to the caller and the client that opened it.
	Principal string `json:"principal,omitempty"`
	// WantPages asks for each whole page that was read, for what only the hub can do with it.
	WantPages bool `json:"wantPages,omitempty"`
	// Search says that the hub runs web searches for this request, with its own provider keys: "serper" when it has
	// that provider, else "any".
	Search string `json:"search,omitempty"`
	// Company is what the hub adds to a company request.
	Company *RelayCompany `json:"company,omitempty"`
	// OfficialAPIs are the answers of site APIs that need a key. The hub asked them, so no key leaves it.
	OfficialAPIs []RelayOfficialAPI `json:"officialApis,omitempty"`
	// OnlyCached asks for an answer this node has kept, and for the error `not_cached` when it has none. The hub asks before
	// it spends a call to an API with a key.
	OnlyCached bool `json:"onlyCached,omitempty"`
	// Crawl asks for one part of a crawl that the hub runs and stores.
	Crawl *RelayCrawl `json:"crawl,omitempty"`
	// RobotsBypassHosts are the sites whose robots.txt the hub's owner lets this request ignore. Set only when the request
	// asks to ignore it.
	RobotsBypassHosts []string `json:"robotsBypassHosts,omitempty"`
	// LargeFiles allows the node to keep text files over its byte cap on the hub.
	LargeFiles *artifactSetPolicy `json:"largeFiles,omitempty"`
	// SetStore uploads such a file. It is set on this node, and only when LargeFiles is.
	SetStore crawl.SetStore `json:"-"`
	// SearchHub runs one of those searches. It is set on this node, and only when Search is.
	SearchHub func(ctx context.Context, q RelaySearch) (RelaySearchReply, error) `json:"-"`
	// ControllerURL identifies which configured hub connection sent this request. It is always set locally on the node.
	ControllerURL string `json:"-"`
}

// RelayCompany is what a company profile needs from the hub, which has the Google Maps access and the operator's details.
type RelayCompany struct {
	// Places is the Google Maps answer: nil when the caller has no Maps access, "" when the search found nothing.
	Places *string `json:"places,omitempty"`
	// SECContact is the contact that SEC EDGAR asks every client to name.
	SECContact string `json:"secContact,omitempty"`
}

// RelayCrawl is one step of a crawl. State is what the step before returned in its answer, and empty for the first one.
type RelayCrawl struct {
	State   json.RawMessage `json:"state,omitempty"`
	Seconds int             `json:"seconds,omitempty"`
}

// RelayOfficialAPI is what a site's official API answered the hub. URL is the one the site's adapter asks, without the key.
type RelayOfficialAPI struct {
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Body        string `json:"body"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// RelaySearch is a web search that a node asks the hub to run while it answers a request.
type RelaySearch struct {
	Query      string `json:"query"`
	MaxResults int    `json:"maxResults,omitempty"`
	Mode       string `json:"mode,omitempty"`
}

// RelaySearchReply is the hub's answer to a RelaySearch.
type RelaySearchReply struct {
	// Status is what the search itself answered; 503 means that no provider could.
	Status  int              `json:"status"`
	Results []RelaySearchHit `json:"results"`
	// FailedProviders counts the providers that were asked and failed.
	FailedProviders int `json:"failedProviders"`
}

type RelaySearchHit struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
}

// RelayResponse is the node's answer to a RelayRequest.
type RelayResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"bodyB64,omitempty"`
	// Artifacts are the pages the hub must store, so that it can serve the IDs named in the body.
	Artifacts []RelayArtifact `json:"artifacts,omitempty"`
	// Pages are the whole pages that were read, when the request asked for them and they fit.
	Pages []RelayPage `json:"pages,omitempty"`
	// Salaries are the pay ranges a jobs search read, for the hub's salaries tool.
	Salaries any `json:"salaries,omitempty"`
	// Catalog is what a catalog request read, for the hub to keep.
	Catalog *RelayCatalog `json:"catalog,omitempty"`
	// Fetches say how each request to a site went, for the hub's activity log and traces.
	Fetches []crawl.FetchReport `json:"fetches,omitempty"`
	// Trace says which adapter answered and what it found, for the hub's own trace of the request.
	Trace map[string]any `json:"trace,omitempty"`
}

// RelayCatalog holds a shop's products, one JSON object on each line, and the hashes that tell the next run what changed.
type RelayCatalog struct {
	Products string `json:"products"`
	Hashes   any    `json:"hashes"`
}

// RelayPage is a page as it was read: after redaction, before the query and maxChars. URL is the one that was asked for.
type RelayPage struct {
	URL          string `json:"url"`
	Title        string `json:"title,omitempty"`
	Markdown     string `json:"markdown"`
	ContentState string `json:"contentState,omitempty"`
}

// RelayArtifact is one stored artifact returned by a node for the forwarding hub to persist.
// Markdown artifacts carry Markdown (ID = "md:" + SHA-256 of Markdown); raw artifacts (e.g. truncated HTML or JSON)
// carry RawGzipB64 + BlobSHA256 + ContentSHA256 + ContentBytes (ID = 64-hex BlobSHA256, stored verbatim without Markdown
// sanitization). The hub decides who owns it.
type RelayArtifact struct {
	Markdown      string `json:"markdown,omitempty"`
	RawGzipB64    string `json:"rawGzipB64,omitempty"`
	BlobSHA256    string `json:"blobSha256,omitempty"`
	ContentSHA256 string `json:"contentSha256,omitempty"`
	ContentBytes  int    `json:"contentBytes,omitempty"`
	Private       bool   `json:"private,omitempty"`
}

// HubRelayFunc answers a validated RelayRequest (cmd/edgefetch wires it to an in-process Go hub).
type HubRelayFunc func(ctx context.Context, req RelayRequest) RelayResponse

// relayRequestHeaders are the only request headers forwarded; Authorization is never forwarded (the in-process hub
// authenticates with its own per-process token).
var relayRequestHeaders = map[string]bool{
	"accept":               true,
	"content-type":         true,
	"mcp-protocol-version": true,
	"mcp-session-id":       true,
	"traceparent":          true,
	"tracestate":           true,
}

// relayResponseHeaders are the only response headers returned to the hub.
var relayResponseHeaders = map[string]bool{
	"content-type":      true,
	"mcp-session-id":    true,
	"retry-after":       true,
	"x-crawler-via":     true,
	"x-edgefetch-cache": true,
	"x-request-id":      true,
	"cache-control":     true,
}

// IsRelayablePath reports whether path is part of the API surface the hub may forward: the REST API (/v1/... and
// its Firecrawl-shaped /v2/... aliases), the Firecrawl and Tavily compatibility routes (/compat/...), the MCP endpoint
// and the OpenAPI document. Admin, agent, OAuth and every other hub-internal route are refused.
func IsRelayablePath(path string) bool {
	if path == "" || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	switch {
	case strings.HasPrefix(path, "/v1/"), strings.HasPrefix(path, "/v2/"), strings.HasPrefix(path, "/compat/"):
		return true
	case path == "/mcp" || path == "/mcp/":
		return true
	case path == "/openapi.json":
		return true
	}
	return false
}

// ValidateRelayRequest normalizes req and reports a client-facing error when it must not be executed.
func ValidateRelayRequest(req *RelayRequest) (int, string) {
	req.Method = strings.ToUpper(strings.TrimSpace(req.Method))
	switch req.Method {
	case http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodHead:
	default:
		return http.StatusMethodNotAllowed, "relay_method_not_allowed"
	}
	if !IsRelayablePath(req.Path) {
		return http.StatusForbidden, "relay_path_not_allowed"
	}
	if len(req.BodyB64) > base64.StdEncoding.EncodedLen(MaxRelayRequestBytes) {
		return http.StatusRequestEntityTooLarge, "relay_request_too_large"
	}
	clean := make(map[string]string, len(req.Headers))
	for k, v := range req.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if relayRequestHeaders[lk] && !strings.ContainsAny(v, "\r\n") && len(v) <= 1024 {
			clean[lk] = v
		}
	}
	req.Headers = clean
	return 0, ""
}

// FilterRelayResponseHeaders keeps only the response headers the hub may pass back to callers.
func FilterRelayResponseHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, vs := range h {
		lk := strings.ToLower(k)
		if relayResponseHeaders[lk] && len(vs) > 0 {
			out[lk] = vs[0]
		}
	}
	return out
}

func relayError(status int, code string) RelayResponse {
	body, _ := json.Marshal(map[string]any{"ok": false, "error": code})
	return RelayResponse{
		Status:  status,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(body),
	}
}

// executeRelay validates and runs one relayed request.
func executeRelay(ctx context.Context, relay HubRelayFunc, req *RelayRequest) RelayResponse {
	if req == nil {
		return relayError(http.StatusBadRequest, "relay_request_missing")
	}
	if relay == nil {
		return relayError(http.StatusNotImplemented, "relay_not_supported_by_node")
	}
	if status, code := ValidateRelayRequest(req); status != 0 {
		return relayError(status, code)
	}
	resp := relay(ctx, *req)
	if base64.StdEncoding.DecodedLen(len(resp.BodyB64)) > MaxRelayResponseBytes {
		return relayError(http.StatusBadGateway, "relay_response_too_large")
	}
	if len(resp.Artifacts) > 0 || resp.Catalog != nil {
		if raw, err := json.Marshal(resp); err != nil || len(raw) > maxRelayReplyBytes {
			return relayError(http.StatusBadGateway, "relay_response_too_large")
		}
	}
	return resp
}

// uploadRelayReply POSTs a gzip JSON RelayResponse to the hub's /agent/relay-reply, bound to the job ID and nonce.
func uploadRelayReply(ctx context.Context, client *http.Client, cfg Config, jobID, jobNonce string, resp RelayResponse) error {
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if err := json.NewEncoder(gz).Encode(resp); err != nil {
		_ = gz.Close()
		return fmt.Errorf("encode relay reply: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("gzip close: %w", err)
	}
	payload := gzBuf.Bytes()
	endpoint := cfg.HubURL + "/agent/relay-reply"
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := crawl.SleepCtx(ctx, time.Duration(attempt)*500*time.Millisecond); err != nil {
				return err
			}
		}
		req, err := newRelayPost(ctx, cfg, endpoint, jobID, jobNonce, payload)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Encoding", "gzip")
		res, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		_ = res.Body.Close()
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return nil
		}
		lastErr = fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
		if res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			return lastErr
		}
	}
	return lastErr
}

// newRelayPost is a request about one relayed job: this node's token says who asks, the nonce says for which job.
func newRelayPost(ctx context.Context, cfg Config, endpoint, jobID, jobNonce string, payload []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
	req.Header.Set("User-Agent", cfg.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Agent-Site", cfg.SiteID)
	req.Header.Set("X-Job-Id", jobID)
	req.Header.Set("X-Job-Nonce", jobNonce)
	return req, nil
}

// searchOnHub asks the hub to run a web search for the job this node is answering. The provider keys stay on the hub.
func searchOnHub(ctx context.Context, client *http.Client, cfg Config, jobID, jobNonce string, q RelaySearch) (RelaySearchReply, error) {
	ctx, cancel := context.WithTimeout(ctx, relaySearchTimeout)
	defer cancel()
	payload, err := json.Marshal(q)
	if err != nil {
		return RelaySearchReply{}, err
	}
	req, err := newRelayPost(ctx, cfg, cfg.HubURL+"/agent/relay-search", jobID, jobNonce, payload)
	if err != nil {
		return RelaySearchReply{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return RelaySearchReply{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return RelaySearchReply{}, fmt.Errorf("the hub answered a search with HTTP %d", res.StatusCode)
	}
	var out RelaySearchReply
	if err := json.NewDecoder(io.LimitReader(res.Body, maxRelaySearchReply)).Decode(&out); err != nil {
		return RelaySearchReply{}, fmt.Errorf("read the hub's search reply: %w", err)
	}
	return out, nil
}
