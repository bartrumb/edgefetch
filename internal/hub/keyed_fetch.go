package hub

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const maxTrackedKeyedHosts = 512

// stripInternalFields deletes all internal underscore-prefixed keys from a response map before serialization.
func stripInternalFields(m map[string]any) {
	for k := range m {
		if strings.HasPrefix(k, "_") {
			delete(m, k)
		}
	}
}

type keyedTwinResultKey struct{}

type keyedTwinEntry struct {
	fetchURL string
	result   crawl.Result
}

func withKeyedTwinResult(ctx context.Context, fetchURL string, res crawl.Result) context.Context {
	return context.WithValue(ctx, keyedTwinResultKey{}, keyedTwinEntry{fetchURL: fetchURL, result: res})
}

func hasKeyedTwinResult(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	ent, ok := ctx.Value(keyedTwinResultKey{}).(keyedTwinEntry)
	return ok && ent.fetchURL != ""
}

func keyedTwinResultOf(ctx context.Context, fetchURL string) (crawl.Result, bool) {
	if ctx == nil {
		return crawl.Result{}, false
	}
	ent, ok := ctx.Value(keyedTwinResultKey{}).(keyedTwinEntry)
	if !ok || ent.fetchURL != fetchURL {
		return crawl.Result{}, false
	}
	return ent.result, true
}

type keyedFetchParams struct {
	URL           string
	RobotsPageURL string
	APIKey        string
	Injection     extract.OfficialAPIKeyInjection
	Method        string
	Body          string
	ContentType   string
	Accept        string
	ExtraHeaders  map[string]string
	ExtraSecrets  []string
	KeyOwner      string
	UserAgent     string
	SelfHost      string
	MaxBytes      float64
	TimeoutMs     float64
}

type keyedFetchReply struct {
	OK          bool
	Status      int
	Error       string
	Message     string
	ContentType string
	Body        string
	FinalURL    string
	Truncated   bool
	BlockedBy   string
}

type keyedHostLock struct {
	mu   sync.Mutex
	refs int
}

func (h *RouteHandler) lockKeyedHost(host string) func() {
	h.keyedMu.Lock()
	if h.keyedHostLocks == nil {
		h.keyedHostLocks = make(map[string]*keyedHostLock)
	}
	entry := h.keyedHostLocks[host]
	if entry == nil {
		if len(h.keyedHostLocks) >= maxTrackedKeyedHosts {
			for k, cand := range h.keyedHostLocks {
				if cand.refs == 0 {
					delete(h.keyedHostLocks, k)
					break
				}
			}
		}
		entry = &keyedHostLock{}
		h.keyedHostLocks[host] = entry
	}
	entry.refs++
	h.keyedMu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			h.keyedMu.Lock()
			entry.refs--
			if entry.refs == 0 && len(h.keyedHostLocks) > maxTrackedKeyedHosts && h.keyedHostLocks[host] == entry {
				delete(h.keyedHostLocks, host)
			}
			h.keyedMu.Unlock()
		})
	}
}

func (h *RouteHandler) waitKeyedTurn(ctx context.Context, host string, pauseMs int) error {
	if pauseMs < extract.DefaultKeyedPauseMs {
		pauseMs = extract.DefaultKeyedPauseMs
	}
	h.keyedMu.Lock()
	last, seen := h.keyedLastFetch[host]
	h.keyedMu.Unlock()
	if !seen {
		return nil
	}
	wait := time.Duration(pauseMs)*time.Millisecond - h.now().Sub(last)
	if wait <= 0 {
		return nil
	}
	if h.keyedSleep != nil {
		return h.keyedSleep(ctx, wait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *RouteHandler) recordKeyedFetch(host string, at time.Time) {
	h.keyedMu.Lock()
	defer h.keyedMu.Unlock()
	if h.keyedLastFetch == nil {
		h.keyedLastFetch = make(map[string]time.Time)
	}
	if _, exists := h.keyedLastFetch[host]; !exists && len(h.keyedLastFetch) >= maxTrackedKeyedHosts {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range h.keyedLastFetch {
			if oldestKey == "" || v.Before(oldestAt) {
				oldestKey, oldestAt = k, v
			}
		}
		if oldestKey != "" {
			delete(h.keyedLastFetch, oldestKey)
		}
	}
	h.keyedLastFetch[host] = at
}

// fetchWithOfficialAPIKey sends an origin-pinned, robots-checked, paced official API request with secret scrubbing.
func (h *RouteHandler) fetchWithOfficialAPIKey(ctx context.Context, params keyedFetchParams) keyedFetchReply {
	secretHeaders := extract.ExtractSensitiveHeaderSecrets(params.ExtraHeaders)
	secrets := make([]string, 0, 1+len(secretHeaders)+len(params.ExtraSecrets))
	if params.APIKey != "" {
		secrets = append(secrets, params.APIKey)
	}
	secrets = append(secrets, secretHeaders...)
	secrets = append(secrets, params.ExtraSecrets...)

	scrub := func(s string) string {
		return extract.ScrubSecretsFromText(s, secrets, nil)
	}
	refuse := func(status int, code, msg string) keyedFetchReply {
		return keyedFetchReply{OK: false, Status: status, Error: code, Message: scrub(msg)}
	}

	targetURL, err := url.Parse(strings.TrimSpace(params.URL))
	if err != nil || targetURL.Scheme == "" || targetURL.Host == "" {
		return refuse(http.StatusBadRequest, "invalid_url", "Invalid official API URL.")
	}
	if err := h.allowURL(targetURL); err != nil {
		return refuse(http.StatusBadRequest, "invalid_url", err.Error())
	}

	rules := extract.RulesForKeyedRequest(targetURL.String(), params.KeyOwner, params.UserAgent, params.TimeoutMs, params.MaxBytes)
	unlock := h.lockKeyedHost(rules.Host)
	defer unlock()

	if strings.TrimSpace(params.RobotsPageURL) != "" {
		pageURL, pErr := url.Parse(strings.TrimSpace(params.RobotsPageURL))
		if pErr != nil || pageURL.Scheme == "" || pageURL.Host == "" {
			return refuse(http.StatusBadRequest, "invalid_url", "Invalid robots page URL.")
		}
		if aErr := h.allowURL(pageURL); aErr != nil {
			return refuse(http.StatusBadRequest, "invalid_url", aErr.Error())
		}
		if rErr := h.checkOutboundRobots(ctx, pageURL, rules.UserAgent); rErr != nil {
			code := "robots_page_disallowed"
			if classify.IsDNSNotFound("", rErr.Error()) {
				code = "dns_not_found"
			}
			rep := refuse(http.StatusUnprocessableEntity, code, rErr.Error())
			if code != "dns_not_found" {
				rep.BlockedBy = "robots_page"
			}
			return rep
		}
	}
	if rErr := h.checkOutboundRobots(ctx, targetURL, rules.UserAgent); rErr != nil {
		code := "robots_disallowed"
		if classify.IsDNSNotFound("", rErr.Error()) {
			code = "dns_not_found"
		}
		return refuse(http.StatusUnprocessableEntity, code, rErr.Error())
	}

	if err := h.waitKeyedTurn(ctx, rules.Host, rules.PauseMs); err != nil {
		return refuse(http.StatusBadGateway, "upstream_fetch_failed", err.Error())
	}

	method := strings.ToUpper(strings.TrimSpace(params.Method))
	if method == "" {
		method = http.MethodGet
	}
	pinnedOrigin := strings.ToLower(targetURL.Scheme + "://" + targetURL.Host)
	built := extract.BuildOfficialAPIOutboundRequest(extract.OfficialAPIOutboundInput{
		URL:          targetURL.String(),
		PinnedOrigin: pinnedOrigin,
		APIKey:       params.APIKey,
		Injection:    params.Injection,
		Method:       method,
		ContentType:  params.ContentType,
		Accept:       params.Accept,
		UserAgent:    rules.UserAgent,
		ExtraHeaders: params.ExtraHeaders,
	})
	if !built.OK || built.OutboundURL == "" {
		kerr := extract.FormatKeyedFetchError("origin_pin_mismatch", 0, "", secrets, nil)
		return keyedFetchReply{OK: false, Status: kerr.Status, Error: kerr.Error, Message: kerr.Message}
	}
	outURL, uErr := url.Parse(built.OutboundURL)
	if uErr != nil || strings.ToLower(outURL.Scheme+"://"+outURL.Host) != pinnedOrigin {
		kerr := extract.FormatKeyedFetchError("origin_pin_mismatch", 0, "", secrets, nil)
		return keyedFetchReply{OK: false, Status: kerr.Status, Error: kerr.Error, Message: kerr.Message}
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(rules.TimeoutMs)*time.Millisecond)
	defer cancel()

	var bodyReader io.Reader
	if method != http.MethodGet && params.Body != "" {
		bodyReader = strings.NewReader(params.Body)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, method, built.OutboundURL, bodyReader)
	if err != nil {
		return refuse(http.StatusBadRequest, "invalid_url", err.Error())
	}
	for k, v := range built.Headers {
		httpReq.Header.Set(k, v)
	}

	defer func() {
		h.recordKeyedFetch(rules.Host, h.now())
	}()

	resp, err := noRedirectClient(h.safeOutboundClientFor(outURL, !h.deps.ForbidLoopbackMCP)).Do(httpReq)
	if err != nil {
		return refuse(http.StatusBadGateway, "upstream_fetch_failed", err.Error())
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		code, msg := extract.RefuseKeyedRedirect(targetURL.String(), resp.Header.Get("Location"))
		return refuse(http.StatusForbidden, code, msg)
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(rules.MaxBytes)+1))
	if readErr != nil {
		return refuse(http.StatusBadGateway, "upstream_fetch_failed", readErr.Error())
	}
	truncated := len(raw) > rules.MaxBytes
	if truncated {
		raw = raw[:rules.MaxBytes]
	}

	finalURL := extract.ScrubTwinURLSecrets(targetURL.String())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kerr := extract.FormatKeyedFetchError("upstream_http", resp.StatusCode, finalURL, secrets, nil)
		return keyedFetchReply{OK: false, Status: kerr.Status, Error: kerr.Error, Message: kerr.Message}
	}

	cleanBody := extract.RedactSecretsInBody(string(raw), secrets)
	return keyedFetchReply{
		OK:          true,
		Status:      resp.StatusCode,
		ContentType: firstNonEmpty(resp.Header.Get("Content-Type"), "application/json"),
		Body:        cleanBody,
		FinalURL:    finalURL,
		Truncated:   truncated,
	}
}

func (h *RouteHandler) officialAPIEnvMap(spec extract.OfficialAPIKeyProviderSpec) map[string]string {
	env := map[string]string{}
	add := func(name string) {
		if name == "" {
			return
		}
		if v := strings.TrimSpace(h.getenv(name)); v != "" {
			env[name] = v
		}
	}
	add(spec.EnvKeyName)
	for _, a := range spec.Aliases {
		add(a)
	}
	for _, extra := range []string{"PODCASTINDEX_API_SECRET", "TWITCH_CLIENT_ID", "USAJOBS_USER_AGENT", "USER_AGENT", "EDGEFETCH_USER_AGENT"} {
		add(extra)
	}
	return env
}

func (h *RouteHandler) officialAPICaller(r scrapeRun, spec extract.OfficialAPIKeyProviderSpec) extract.OfficialAPICaller {
	var rawAPIKeys json.RawMessage
	if r.req.APIKeys != nil {
		if b, err := json.Marshal(r.req.APIKeys); err == nil {
			rawAPIKeys = b
		}
	}
	mergedHeaders := map[string]string{}
	for k, v := range r.opts.headers {
		mergedHeaders[k] = v
	}
	if r.hdr != nil {
		for _, hk := range []string{"X-Data-Gov-Api-Key", "X-Edgefetch-Api-Keys", "X-Goog-FieldMask", "transId", "transactionSrc"} {
			if v := strings.TrimSpace(r.hdr.Get(hk)); v != "" {
				if _, exists := mergedHeaders[hk]; !exists {
					mergedHeaders[hk] = v
				}
			}
		}
	}
	var rawHeaders json.RawMessage
	if len(mergedHeaders) > 0 {
		if b, err := json.Marshal(mergedHeaders); err == nil {
			rawHeaders = b
		}
	}
	return extract.OfficialAPICaller{
		APIKeys: rawAPIKeys,
		Headers: rawHeaders,
		Env:     h.officialAPIEnvMap(spec),
	}
}

func (h *RouteHandler) keyFromConnectedConnector(ctx context.Context, ownerID string, plan extract.OfficialAPIKeyPlan) string {
	if h.deps.ListConnectedMcp == nil || len(plan.ConnectorSlugs) == 0 {
		return ""
	}
	servers, err := h.deps.ListConnectedMcp(ctx, ownerID)
	if err != nil || len(servers) == 0 {
		return ""
	}
	for _, slug := range plan.ConnectorSlugs {
		for _, srv := range servers {
			if !srv.Enabled {
				continue
			}
			rowOwner := firstNonEmpty(srv.UserID, ownerID)
			if rowOwner != ownerID {
				continue
			}
			if !strings.EqualFold(srv.Slug, slug) && !strings.EqualFold(srv.ID, slug) {
				continue
			}
			origin := ""
			if u, uErr := url.Parse(strings.TrimSpace(srv.EndpointURL)); uErr == nil && u.Host != "" {
				origin = strings.ToLower(u.Scheme + "://" + u.Host)
			}
			secret, fail := h.resolveMcpSecret(srv, rowOwner, origin)
			if fail != nil || secret == nil {
				continue
			}
			accessTok := ""
			if secret.Kind == "oauth2" && secret.OAuth != nil {
				accessTok = secret.OAuth.AccessToken
			}
			hdrs := map[string]string{}
			if secret.Kind == "headers" {
				for _, e := range secret.Headers {
					if v, ok := e.Value.(string); ok {
						hdrs[e.Key] = v
					}
				}
			}
			if key := extract.OfficialAPIKeyFromConnector(accessTok, hdrs, plan.Prefix); key != "" {
				return key
			}
		}
	}
	return ""
}

// prepareKeyedOfficialAPI resolves and executes `auth_mode: key` Official API adapters directly on Go Hub.
// It returns an enriched context carrying the fetched twin result, an optional final refusal answer, and whether
// caller/vault credentials were used (requiring private visibility).
func (h *RouteHandler) prepareKeyedOfficialAPI(ctx context.Context, r scrapeRun) (context.Context, *scrapeAnswer, bool) {
	twin, ok := extract.ResolveDeclarativeTwinWithOptions(r.u, extract.DeclarativeResolveOptions{AllowPageKeyTwins: r.opts.pageKeyTwins})
	if !ok || twin == nil || twin.AuthMode != "key" {
		return ctx, nil, false
	}
	if c, _ := relayCallerOf(ctx); c.OfficialAPIs[twin.FetchURL].Status != 0 {
		return ctx, nil, false
	}

	adapterID := firstNonEmpty(twin.ID, twin.AdapterID)
	spec := extract.ResolveOfficialAPIProviderSpecForURL(adapterID, twin.FetchURL)
	caller := h.officialAPICaller(r, spec)
	plan := extract.PlanOfficialAPIKey(adapterID, twin.FetchURL, caller)

	keyAns := plan.WithoutStored
	if connKey := h.keyFromConnectedConnector(ctx, r.ownerID, plan); connKey != "" {
		if plan.WithStored.OK {
			keyAns = plan.WithStored
			keyAns.APIKey = connKey
		} else {
			keyAns = plan.WithStored
		}
	}

	isPrivate := strings.EqualFold(strings.TrimSpace(r.req.Visibility), "private")
	if !keyAns.OK {
		extra := structToMap(keyAns)
		delete(extra, "ok")
		delete(extra, "status")
		decAdapterID := adapterID
		if keyAns.Outcome == "vault_error" && keyAns.Adapter != "" {
			decAdapterID = keyAns.Adapter
		}
		dec := extract.DecideOfficialAPIOutcome(extract.OfficialAPIDecisionInput{
			Phase:     "key",
			AdapterID: decAdapterID,
			APIURL:    twin.FetchURL,
			PageURL:   r.u,
			IsPrivate: isPrivate,
			Status:    keyAns.Status,
			Outcome:   keyAns.Outcome,
			Error:     keyAns.Error,
			Provider:  keyAns.Provider,
			Message:   keyAns.Message,
			Extra:     extra,
		})
		if dec.Refuse {
			body := dec.Body
			if body == nil {
				body = map[string]any{"ok": false, "error": keyAns.Error, "message": keyAns.Message}
			}
			body["via"] = "hub:official-api"
			if isPrivate {
				body["visibility"] = "private"
			}
			return ctx, &scrapeAnswer{
				body:      body,
				via:       "hub:official-api",
				status:    dec.Status,
				problem:   keyAns.Error,
				outcome:   keyAns.Outcome,
				adapterID: adapterID,
			}, false
		}
		return ctx, nil, false
	}

	usedPrivate := keyAns.RequiresPrivateVisibility
	if usedPrivate {
		isPrivate = true
	}

	comp := extract.ResolveOfficialAPICompanions(extract.OfficialAPICompanionInput{
		Provider:    adapterID,
		TargetURL:   twin.FetchURL,
		Caller:      caller,
		BaseHeaders: twin.Headers,
		RandomNonce: randomHex(6),
		APIKey:      keyAns.APIKey,
		NowMs:       h.now().UnixMilli(),
	})
	if comp.SignText != "" {
		sum := sha1.Sum([]byte(comp.SignText))
		if comp.Headers == nil {
			comp.Headers = map[string]string{}
		}
		comp.Headers["Authorization"] = hex.EncodeToString(sum[:])
	}

	inj := extract.OfficialAPIKeyInjection{Kind: "query", Name: "key"}
	if keyAns.Injection != nil {
		inj = *keyAns.Injection
	}

	reply := h.fetchWithOfficialAPIKey(ctx, keyedFetchParams{
		URL:           twin.FetchURL,
		RobotsPageURL: r.u,
		APIKey:        keyAns.APIKey,
		Injection:     inj,
		Method:        twin.Method,
		Body:          twin.RequestBody,
		ContentType:   twin.ContentType,
		Accept:        twin.Accept,
		ExtraHeaders:  comp.Headers,
		ExtraSecrets:  comp.Secrets,
		KeyOwner:      h.getenv("USAJOBS_USER_AGENT"),
		UserAgent:     firstNonEmpty(h.getenv("USER_AGENT"), h.getenv("EDGEFETCH_USER_AGENT")),
		SelfHost:      hostOfURL(h.publicOriginOf(nil)),
	})
	if !reply.OK {
		dec := extract.DecideOfficialAPIOutcome(extract.OfficialAPIDecisionInput{
			Phase:     "fetch",
			AdapterID: adapterID,
			APIURL:    twin.FetchURL,
			PageURL:   r.u,
			IsPrivate: isPrivate,
			Status:    reply.Status,
			Error:     reply.Error,
			Message:   reply.Message,
			BlockedBy: reply.BlockedBy,
		})
		if dec.Refuse {
			body := dec.Body
			if body == nil {
				body = map[string]any{"ok": false, "error": reply.Error, "message": reply.Message}
			}
			body["via"] = "hub:official-api"
			if isPrivate {
				body["visibility"] = "private"
			}
			return ctx, &scrapeAnswer{
				body:      body,
				via:       "hub:official-api",
				status:    dec.Status,
				problem:   reply.Error,
				outcome:   reply.Error,
				adapterID: adapterID,
			}, usedPrivate
		}
		return ctx, nil, usedPrivate
	}

	res := crawl.Result{
		ID:           "twin-1",
		URL:          twin.FetchURL,
		FinalURL:     reply.FinalURL,
		Status:       reply.Status,
		Outcome:      classify.OutcomeOK,
		ContentType:  reply.ContentType,
		Body:         reply.Body,
		BodyEncoding: "utf-8",
		Truncated:    reply.Truncated,
	}
	return withKeyedTwinResult(ctx, twin.FetchURL, res), nil, usedPrivate
}
