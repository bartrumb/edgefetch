package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// routeDeps connects the route handlers to the server's stores and accounts. A dependency without its store stays nil,
// and the handlers then answer that it is unavailable.
func (w *hubWiring) routeDeps(bypassHosts []string) RouteDeps {
	s := w.s
	deps := NewServerRouteDeps(s)
	deps.OperatorClient = w.client
	deps.ForbidLoopbackMCP = !s.cfg.AllowLoopbackMCP
	deps.RequireOwnerForLoopbackMCP = true
	deps.Getenv = w.getenv
	deps.RobotsBypassHosts = bypassHosts
	deps.GetRobotsBypassHosts = s.effectiveRobotsBypassHosts
	deps.SessionSecret = firstNonEmpty(w.sessionSecret, s.cfg.CallerToken)
	deps.PublicOrigin = w.publicOrigin
	deps.RedirectAllowlist = w.redirectAllowlist()
	deps.VaultMasterKey = w.vaultKey
	deps.Capabilities = s.capabilitiesPayload
	deps.CatalogStore = newCatalogStore()

	if s.store != nil {
		deps.Salaries = hubstore.NewSalaryLog(s.store.DataDir())
		deps.LookupScrapeCache = s.lookupScrapeCache
		deps.StoreScrapeCache = s.storeScrapeCache
		deps.SwapLastVersion = s.store.SwapLastVersion
		deps.PersistMarkdownArtifact = s.persistMarkdownArtifact
		deps.PersistRawArtifact = s.persistRawArtifact
		deps.OpenArtifactSet = s.openArtifactSet
		if s.store.SetsEnabled() {
			deps.StoreText = s.storeText
		}
		deps.ReadArtifactPage = s.readArtifactPage
		deps.OpenArtifactText = s.openArtifactText
		deps.RecordHostTelemetry = s.recordHostTelemetry
		deps.ListHosts = s.listHosts
		deps.HostGaps = s.store.HostGaps
		deps.PutAsyncJob = s.putAsyncJob
		deps.GetAsyncJob = s.getAsyncJob
		deps.CancelAsyncJob = s.cancelAsyncJob
		deps.RecordEvent = func(ev hubevent.Event) { s.recordEvents(ev) }
	}
	if s.colIndex != nil {
		deps.IngestCollectionPage = s.ingestCollectionPage
		deps.CheckCollectionQuota = s.checkCollectionQuota
		deps.SearchCollection = s.searchCollection
	}
	// Web search works with or without a local collection index (a node answering forwarded requests has none).
	deps.ExecuteWebSearch = w.executeWebSearch
	if s.searchState != nil {
		deps.SearchSpend = s.searchState.Spend
	}
	if s.authMgr != nil {
		deps.SaveConnectedMcpTools = s.authMgr.SaveMcpServerTools
		deps.ListConnectedMcp = s.listConnectedMcp
	}
	return deps
}

func (s *Server) lookupScrapeCache(_ context.Context, rawURL, ownerID string, maxAgeMs int64, ifNoneMatch string) (ScrapeCacheLookup, error) {
	key := ownerID + "|" + rawURL
	payload, etag, notMod, hit := s.store.GetScrapeCache(key, maxAgeMs, ifNoneMatch)
	return ScrapeCacheLookup{Hit: hit, NotModified: notMod, ETag: etag, Payload: payload}, nil
}

func (s *Server) storeScrapeCache(_ context.Context, entry ScrapeCacheEntry) error {
	owner := firstNonEmpty(entry.OwnerID, "owner")
	etag := s.store.PutScrapeCache(owner+"|"+entry.URL, entry.Payload)
	if entry.Payload != nil {
		entry.Payload["_etag"] = etag
	}
	return nil
}

func (s *Server) persistMarkdownArtifact(_ context.Context, md, ownerID, visibility string) (string, error) {
	isPriv := visibility == "private" || (ownerID != "" && ownerID != "owner")
	id, _, _, err := s.store.PersistMarkdownArtifact(firstNonEmpty(ownerID, "owner"), "", "", md, isPriv)
	return id, err
}

func (s *Server) persistRawArtifact(_ context.Context, raw, ownerID, visibility string) (string, error) {
	isPriv := visibility == "private" || (ownerID != "" && ownerID != "owner")
	id, _, err := s.store.PersistRawArtifact(firstNonEmpty(ownerID, "owner"), "", "", raw, isPriv)
	return id, err
}

func (s *Server) storeText(ctx context.Context, ownerID, contentType, text string) (string, error) {
	set, _, err := s.store.StoreSet(ctx, firstNonEmpty(ownerID, "owner"), contentType, strings.NewReader(text))
	if err != nil {
		return "", err
	}
	return set.ID, nil
}

func (s *Server) openArtifactSet(_ context.Context, req ArtifactSliceRequest, sha string) (*hubstore.ArtifactSet, bool) {
	return s.store.OpenSet(firstNonEmpty(req.OwnerID, "owner"), req.CallerIsOwner, req.Visibility == "private", sha)
}

func (s *Server) readArtifactPage(_ context.Context, req ArtifactSliceRequest) (*ArtifactSlicePage, int, string, error) {
	pg, st, code := s.store.ReadArtifactPageWithFormat(firstNonEmpty(req.OwnerID, "owner"), req.CallerIsOwner, req.ArtifactID, req.Format, req.Offset, req.Limit)
	if st != http.StatusOK || pg == nil {
		return nil, st, code, nil
	}
	content, _ := pg["content"].(string)
	totalChars, _ := pg["totalChars"].(int)
	hasMore, _ := pg["hasMore"].(bool)
	offVal, _ := pg["offset"].(int)
	syntheticFences, _ := pg["syntheticFences"].(bool)
	offsetClamped, _ := pg["offsetClamped"].(bool)
	var reqOffPtr *int
	if reqOff, ok := pg["requestedOffset"].(int); ok {
		v := reqOff
		reqOffPtr = &v
	}
	var nextPtr *int
	if hasMore {
		if nxt, ok := pg["nextOffset"].(int); ok {
			n := nxt
			nextPtr = &n
		}
	}
	storedFormat, _ := pg["format"].(string)
	fmtOut := firstNonEmpty(req.Format, storedFormat, "markdown")
	var reqFmt, fmtFallback string
	if storedFormat == "raw" {
		fmtOut = "raw"
		if req.Format == "markdown" {
			reqFmt = "markdown"
			fmtFallback = "raw_no_derived_markdown"
		}
	}
	bodyEncoding, _ := pg["bodyEncoding"].(string)
	totalBytes, _ := pg["totalBytes"].(int)
	return &ArtifactSlicePage{
		ArtifactID:      req.ArtifactID,
		Content:         content,
		Format:          fmtOut,
		RequestedFormat: reqFmt,
		FormatFallback:  fmtFallback,
		TotalChars:      totalChars,
		ReturnedChars:   len(content),
		Offset:          offVal,
		RequestedOffset: reqOffPtr,
		OffsetClamped:   offsetClamped,
		SyntheticFences: syntheticFences,
		Truncated:       hasMore,
		HasMore:         hasMore,
		NextOffset:      nextPtr,
		BodyEncoding:    bodyEncoding,
		TotalBytes:      totalBytes,
	}, http.StatusOK, "", nil
}

func (s *Server) openArtifactText(_ context.Context, req ArtifactSliceRequest) (*ArtifactDocument, int, string) {
	art, st, code := s.store.OpenArtifactText(firstNonEmpty(req.OwnerID, "owner"), req.CallerIsOwner, req.ArtifactID)
	if art == nil {
		return nil, st, code
	}
	return &ArtifactDocument{Text: art.Text, Raw: art.Raw, Slice: art.Slice}, st, ""
}

func (s *Server) recordHostTelemetry(_ context.Context, ev HostTelemetryEvent) {
	s.store.RecordHostTelemetry(ev.Host, ev.Outcome, ev.Status, "", "", ev.AdapterID, ev.DurationMs)
}

func (s *Server) listHosts(_ context.Context, limit int) ([]map[string]any, error) {
	return s.store.ListHosts(limit), nil
}

func (s *Server) putAsyncJob(_ context.Context, rec AsyncJobRecord) error {
	b, _ := json.Marshal(rec)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	s.store.PutJob(rec.Kind, rec.ID, firstNonEmpty(rec.OwnerID, "owner"), m)
	return nil
}

func (s *Server) getAsyncJob(_ context.Context, kind, id, ownerID string) (*AsyncJobRecord, bool) {
	m, ok := s.store.GetJob(kind, id, firstNonEmpty(ownerID, "owner"))
	if !ok {
		return nil, false
	}
	b, _ := json.Marshal(m)
	var rec AsyncJobRecord
	if json.Unmarshal(b, &rec) != nil {
		return nil, false
	}
	return &rec, true
}

func (s *Server) cancelAsyncJob(_ context.Context, kind, id, ownerID string) bool {
	_, ok := s.store.DeleteOrCancelJob(kind, id, firstNonEmpty(ownerID, "owner"))
	return ok
}

func (s *Server) ingestCollectionPage(_ context.Context, doc CollectionDocInput) (int, error) {
	isOwner := doc.OwnerID == "" || doc.OwnerID == "owner"
	stKey, disp := hubstore.ResolveCollectionKey(doc.OwnerID, isOwner, doc.CollectionID)
	n, _ := s.colIndex.ReplacePageChunks(stKey, disp, doc.URL, doc.Title, doc.Markdown)
	return n, nil
}

func (s *Server) checkCollectionQuota(ownerID, collectionID string, addChunks int, addBytes int64) bool {
	isOwner := ownerID == "" || ownerID == "owner"
	stKey, _ := hubstore.ResolveCollectionKey(ownerID, isOwner, collectionID)
	return s.colIndex.CheckMemberQuota(stKey, addChunks, addBytes)
}

func (s *Server) searchCollection(_ context.Context, collectionID, query, ownerID string, limit int) ([]CollectionSearchHit, error) {
	isOwner := ownerID == "" || ownerID == "owner"
	stKey, disp := hubstore.ResolveCollectionKey(ownerID, isOwner, collectionID)
	hits := s.colIndex.Search(stKey, query, limit, "")
	out := make([]CollectionSearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, CollectionSearchHit{
			CollectionID: disp,
			URL:          h.URL,
			Title:        h.Title,
			Snippet:      h.Snippet,
			Score:        h.Score,
		})
	}
	return out, nil
}

func (s *Server) listConnectedMcp(_ context.Context, ownerID string) ([]ConnectedMcpConfig, error) {
	srvList, err := s.authMgr.ListDecryptedMcpServers(ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectedMcpConfig, 0, len(srvList))
	for _, srv := range srvList {
		hdrs := make(map[string]string, len(srv.Headers))
		for k, v := range srv.Headers {
			hdrs[k] = v
		}
		if srv.OAuth != nil && srv.OAuth.AccessToken != "" {
			hdrs["Authorization"] = "Bearer " + srv.OAuth.AccessToken
		}
		var toolsCache []map[string]any
		if b, mErr := json.Marshal(srv.Tools); mErr == nil {
			_ = json.Unmarshal(b, &toolsCache)
		}
		out = append(out, ConnectedMcpConfig{
			ID:              srv.ID,
			UserID:          srv.UserID,
			Slug:            srv.Slug,
			Name:            srv.Name,
			EndpointURL:     srv.RemoteURL,
			Transport:       srv.Transport,
			AuthType:        srv.AuthType,
			Enabled:         true,
			AutoRouteScrape: srv.AutoRouteScrape,
			DomainPatterns:  srv.Domains,
			ToolsCache:      toolsCache,
			PlainHeaders:    hdrs,
		})
	}
	return out, nil
}

// searchConfig reads the search providers' settings. Each search reads them again, so a change applies at once.
func (w *hubWiring) searchConfig() hubstore.SearchConfig {
	disableBrave := strings.ToLower(strings.TrimSpace(w.getenv("SEARCH_DISABLE_BRAVE")))
	return hubstore.SearchConfig{
		SearxngURL:          w.getenv("SEARXNG_URL"),
		SerperAPIKey:        w.getenv("SERPER_API_KEY"),
		BraveAPIKey:         w.getenv("BRAVE_API_KEY"),
		TavilyAPIKey:        w.getenv("TAVILY_API_KEY"),
		CeramicAPIKey:       w.getenv("CERAMIC_API_KEY"),
		CloudflareAccountID: w.getenv("CLOUDFLARE_ACCOUNT_ID"),
		CloudflareAPIToken:  w.getenv("CLOUDFLARE_WEBSEARCH_API_TOKEN"),
		CloudflareEngine:    w.getenv("CLOUDFLARE_WEBSEARCH_PROVIDER"),
		CloudflareGatewayID: w.getenv("CLOUDFLARE_AI_GATEWAY_ID"),
		CloudflareBYOKAlias: w.getenv("CLOUDFLARE_WEBSEARCH_BYOK_ALIAS"),
		CollectionIndex:     w.s.colIndex,
		OperatorClient:      w.client,
		OtelExporter:        w.s.cfg.OtelExporter,
		DefaultMode:         "rrf",
		EnvDefaultMode:      w.getenv("SEARCH_DEFAULT_MODE"),
		BraveDisabled:       disableBrave == "1" || disableBrave == "true",
		OpenRouterAPIKey:    w.getenv("OPENROUTER_API_KEY"),
		RerankModel:         w.getenv("SEARCH_RERANK_MODEL"),
		MonthCaps:           searchMonthCaps(w.getenv),
		DataDir:             w.dataDir,
		State:               w.s.searchState,
	}
}

func (w *hubWiring) executeWebSearch(ctx context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
	isOwner := req.OwnerID == "" || req.OwnerID == "owner"
	isPrivate := req.Private || callerinput.IsPrivate(req.Payload, req.OwnerID)
	var groups []string
	if req.Payload != nil {
		groups = websearch.RequestedSourceGroups(req.Payload["sources"])
	}
	if len(groups) == 0 && len(req.Sources) > 0 {
		groups = websearch.RequestedSourceGroups(req.Sources)
	}
	if len(groups) > 1 {
		return w.executeMultiGroupSearch(ctx, req, groups, isOwner, isPrivate)
	}
	params := hubstore.SearchParams{
		Query: req.Query, Limit: req.Limit, Sources: req.Sources, CollectionsChosen: req.CollectionsChosen,
		Private: isPrivate,
		UserID:  req.OwnerID,
	}
	for _, name := range req.Collections {
		key, _ := hubstore.ResolveCollectionKey(req.OwnerID, isOwner, name)
		params.Collections = append(params.Collections, websearch.StoredCollection{Key: key, Name: name})
	}
	if req.Payload != nil {
		body := maps.Clone(req.Payload)
		body["query"] = req.Query
		body["maxResults"] = req.Limit
		if b, mErr := json.Marshal(body); mErr == nil {
			params.Payload = b
		}
	}
	found, err := hubstore.ExecuteWebSearch(ctx, w.searchConfig(), params)
	if err != nil {
		return nil, err
	}
	if found.Body["searchType"] == "images" && shouldCacheSearchPhotos(req) && w.s.store != nil {
		if rs, ok := found.Body["results"].([]websearch.Result); ok && len(rs) > 0 {
			cached := hubstore.CacheSearchPhotos(ctx, rs, w.photoCacheOptions(req, isPrivate))
			found.Body["results"] = cached
			found.Body["images"] = cached
		}
	}
	out := &WebSearchResponse{Provider: cmp.Or(strings.Join(found.Sources, ","), "collections"), Query: req.Query, Status: found.Status, Details: map[string]any{"via": found.Via}}
	for field, v := range found.Body {
		switch v := v.(type) {
		case []websearch.Result:
			if field == "results" {
				for _, r := range v {
					out.Results = append(out.Results, WebSearchHit{Result: r, Description: r.Content, Snippet: r.Content})
				}
			} else {
				out.Details[field] = v
			}
		case []websearch.ProviderError:
			out.FailedProviders = len(v)
			out.Details[field] = v
		default:
			out.Details[field] = v
		}
	}
	return out, nil
}

func shouldCacheImages(payload map[string]any) bool {
	if payload == nil {
		return true
	}
	if v, ok := payload["cacheImages"].(bool); ok {
		return v
	}
	if v, ok := payload["cache_images"].(bool); ok {
		return v
	}
	return true
}

func shouldCacheSearchPhotos(req WebSearchRequest) bool {
	if req.Ephemeral || !shouldCacheImages(req.Payload) {
		return false
	}
	if req.Payload != nil && !req.CanFetchPhotos {
		return false
	}
	return true
}

func (w *hubWiring) photoCacheOptions(req WebSearchRequest, isPrivate bool) hubstore.PhotoCacheOptions {
	opts := hubstore.PhotoCacheOptions{
		Store:        w.s.store,
		PublicOrigin: w.publicOrigin,
		SelfHost:     req.RequestHost,
		OwnerID:      req.OwnerID,
		Private:      isPrivate,
		TTL:          hubstore.DefaultPhotoCacheTTL,
		MaxItems:     hubstore.DefaultPhotoMaxItems,
		TotalBudget:  hubstore.DefaultPhotoTotalBudget,
		UserAgent:    firstNonEmpty(w.s.cfg.UserAgent, w.getenv("USER_AGENT"), w.getenv("EDGEFETCH_USER_AGENT")),
	}
	if req.Payload != nil {
		if nc, ok := req.Payload["noCache"].(bool); ok && nc {
			opts.NoCache = true
		} else if nc, ok := req.Payload["no_cache"].(bool); ok && nc {
			opts.NoCache = true
		}
		if rawAge, ok := firstNonEmptyAny(req.Payload["maxAgeMs"], req.Payload["max_age_ms"]).(float64); ok && rawAge >= 0 {
			opts.HasMaxAge = true
			opts.MaxAge = time.Duration(rawAge) * time.Millisecond
		}
	}
	return opts
}

func (w *hubWiring) executeMultiGroupSearch(ctx context.Context, req WebSearchRequest, groups []string, isOwner, isPrivate bool) (*WebSearchResponse, error) {
	type groupResult struct {
		group string
		reply *websearch.SearchReply
		err   error
	}
	results := make([]groupResult, len(groups))
	cfg := w.searchConfig()
	cachePhotos := shouldCacheSearchPhotos(req)
	var wg sync.WaitGroup
	for i, g := range groups {
		wg.Add(1)
		go func(idx int, group string) {
			defer wg.Done()
			body := map[string]any{}
			if req.Payload != nil {
				maps.Copy(body, req.Payload)
			}
			body["query"] = req.Query
			body["maxResults"] = req.Limit
			body["sources"] = []string{group}
			delete(body, "providers")
			switch group {
			case "images":
				body["searchType"] = "images"
				delete(body, "topic")
			case "news":
				body["topic"] = "news"
				delete(body, "searchType")
				delete(body, "search_type")
			default:
				delete(body, "searchType")
				delete(body, "search_type")
				if body["topic"] == "images" || body["topic"] == "image" || body["topic"] == "news" {
					delete(body, "topic")
				}
			}
			raw, _ := json.Marshal(body)
			params := hubstore.SearchParams{
				Query: req.Query, Limit: req.Limit, Sources: []string{group}, CollectionsChosen: req.CollectionsChosen,
				Private: isPrivate, UserID: req.OwnerID, Payload: raw,
			}
			if group == "web" {
				for _, name := range req.Collections {
					key, _ := hubstore.ResolveCollectionKey(req.OwnerID, isOwner, name)
					params.Collections = append(params.Collections, websearch.StoredCollection{Key: key, Name: name})
				}
			}
			reply, err := hubstore.ExecuteWebSearch(ctx, cfg, params)
			if err == nil && reply != nil && group == "images" && cachePhotos && w.s.store != nil {
				if rs, ok := reply.Body["results"].([]websearch.Result); ok && len(rs) > 0 {
					cached := hubstore.CacheSearchPhotos(ctx, rs, w.photoCacheOptions(req, isPrivate))
					reply.Body["results"] = cached
					reply.Body["images"] = cached
				}
			}
			results[idx] = groupResult{group: group, reply: reply, err: err}
		}(i, g)
	}
	wg.Wait()

	var (
		sources   []string
		vias      []string
		firstErr  error
		failedAll = true
		details   = map[string]any{}
		topHits   []WebSearchHit
	)
	for _, gr := range results {
		if gr.err != nil || gr.reply == nil {
			if firstErr == nil {
				firstErr = gr.err
			}
			details[gr.group] = []websearch.Result{}
			continue
		}
		failedAll = false
		sources = append(sources, gr.reply.Sources...)
		if gr.reply.Via != "" {
			vias = append(vias, gr.reply.Via)
		}
		rs, _ := gr.reply.Body["results"].([]websearch.Result)
		if rs == nil {
			rs = []websearch.Result{}
		}
		details[gr.group] = rs
		for _, r := range rs {
			topHits = append(topHits, WebSearchHit{Result: r, Description: r.Content, Snippet: r.Content})
		}
	}
	if failedAll && firstErr != nil {
		return nil, firstErr
	}
	details["via"] = cmp.Or(strings.Join(vias, "+"), "search")
	return &WebSearchResponse{
		Provider: cmp.Or(strings.Join(sources, ","), "collections"),
		Query:    req.Query,
		Results:  topHits,
		Status:   http.StatusOK,
		Details:  details,
	}, nil
}

// searchMonthCaps returns the SEARCH_BUDGET_<PROVIDER>_USD_MONTH settings of the known search providers.
func searchMonthCaps(getenv func(string) string) map[string]string {
	out := map[string]string{}
	for _, id := range websearch.IDs() {
		if raw := getenv("SEARCH_BUDGET_" + strings.ToUpper(id) + "_USD_MONTH"); raw != "" {
			out[id] = raw
		}
	}
	return out
}
