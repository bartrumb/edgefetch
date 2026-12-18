package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

// HandleExtract serves `POST /v1/extract`.
func (h *RouteHandler) HandleExtract(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, via, status := h.ExecuteExtract(r.Context(), payload, r.Header, p.EffectiveOwnerID())
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	writeJSON(w, status, out)
}

// ExecuteExtract returns the passages of 1..20 URLs that best match a query (BM25, internal/passages), as the
// Cloudflare hub's `POST /v1/extract` does. Without a query it returns each page's first passages. Structured JSON
// extraction with a schema is `POST /v1/agent`.
func (h *RouteHandler) ExecuteExtract(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (outBody map[string]any, outVia string, outStatus int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.extract", 1, nil)
	statusOut := http.StatusOK
	defer func() {
		activePackSeq := extract.ActiveAdapterPackSeq()
		if outBody != nil {
			if isPrivateResult(ownerID, strField(payload["visibility"]), payload["headers"]) {
				outBody["visibility"] = "private"
			}
			outBody["packSeq"] = activePackSeq
			if activePackSeq > 0 {
				curTrace, _ := outBody["trace"].([]crawl.TraceStep)
				outBody["trace"] = deduplicateAdapterPackTraceSteps(crawl.AppendAdapterPackTraceStep(curTrace, activePackSeq))
			}
		}
		span.SetAttribute("edgefetch.pack_seq", int64(activePackSeq))
		span.End(statusOut < 400, "")
	}()

	if payloadHasCallerCookies(payload) {
		statusOut = http.StatusBadRequest
		return sessionCookiesRefused(), "hub", statusOut
	}
	urls := stringSliceField(payload["urls"])
	if len(urls) == 0 {
		if single, ok := payload["url"].(string); ok && strings.TrimSpace(single) != "" {
			urls = []string{strings.TrimSpace(single)}
		}
	}
	if len(urls) == 0 || len(urls) > 20 {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "invalid_urls", "message": "urls must be an array of 1..20 public https:// URLs"}, "hub", statusOut
	}
	pageReq := extractPageRequest(payload)
	respectRobots := !(payload["respectRobots"] == false || payload["robots"] == false)
	if !respectRobots {
		effBypass := h.effectiveRobotsBypassHosts()
		for i, rawU := range urls {
			if reason, msg := validateTargetURL(rawU, h.allowURL); reason != "" {
				statusOut = http.StatusBadRequest
				return map[string]any{"ok": false, "error": "invalid_urls", "message": msg}, "hub", statusOut
			}
			if !IsRobotBypassedHost(rawU, effBypass) {
				statusOut = http.StatusBadRequest
				host := hostOfURL(rawU)
				msg := "request " + strconv.Itoa(i) + ": disabling robots.txt is not permitted for host \"" + host + "\""
				if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
					msg = "request " + strconv.Itoa(i) + ": disabling robots.txt is not permitted for strict-robots host \"" + host + "\""
				}
				return map[string]any{"ok": false, "error": "robots_required", "message": msg, "via": "hub"}, "hub", statusOut
			}
		}
	}
	query := strings.TrimSpace(strField(payload["query"]))
	chunksPerSource := intField(payload["chunksPerSource"], 3, 1, 10)
	wantRaw, _ := payload["includeRawContent"].(bool)
	if raw, ok := payload["include_raw_content"].(bool); ok && raw {
		wantRaw = true
	}
	colID := strings.TrimSpace(strField(payload["collectionId"]))
	queryTerms := passages.QueryTerms(query)

	pageReq.RespectRobots = crawl.Bool(respectRobots)

	results := []map[string]any{}
	failed := []map[string]any{}
	var allTrace []crawl.TraceStep
	via := ""
	for _, rawU := range urls {
		scOut, scVia, scSt := h.ExecuteScrape(ctx, pageReq.forURL(rawU), hdr, ownerID)
		if scTrace, ok := scOut["trace"].([]crawl.TraceStep); ok && len(scTrace) > 0 {
			allTrace = append(allTrace, scTrace...)
		}
		if okVal, _ := scOut["ok"].(bool); !okVal || scSt != http.StatusOK {
			item := map[string]any{"url": rawU, "status": firstPositive(intAny(scOut["status"]), scSt), "error": firstNonEmpty(strField(scOut["error"]), strField(scOut["outcome"]), "not_fetched")}
			if msg := firstNonEmpty(strField(scOut["message"]), strField(scOut["problem"])); msg != "" {
				item["message"] = msg
			}
			for _, k := range []string{"retryable", "waf", "blocked", "trace"} {
				if v, ok := scOut[k]; ok {
					item[k] = v
				}
			}
			failed = append(failed, item)
			continue
		}
		via = firstNonEmpty(via, scVia)
		md := strings.TrimSpace(strField(scOut["markdown"]))
		finalURL := firstNonEmpty(strField(scOut["finalUrl"]), rawU)
		title := strField(scOut["title"])
		if colID != "" && md != "" {
			scMeta, _ := scOut["metadata"].(map[string]any)
			h.ingestCollectionDoc(ctx, CollectionDocInput{
				CollectionID: colID, OwnerID: ownerID, Visibility: firstNonEmpty(strField(payload["visibility"]), "public"),
				DocumentID: "extract:" + sha256HexStr(ownerID + ":" + rawU)[:24], PageID: sha256HexStr(ownerID + ":" + rawU)[:24],
				URL: rawU, Title: firstNonEmpty(title, rawU), Description: strField(scMeta["description"]), Markdown: md, FetchedAtMs: time.Now().UnixMilli(),
			})
		}
		item := map[string]any{"url": rawU, "status": firstPositive(intAny(scOut["status"]), scSt), "cached": scOut["cached"] == true}
		if scTrace, ok := scOut["trace"].([]crawl.TraceStep); ok && len(scTrace) > 0 {
			item["trace"] = scTrace
		}
		if finalURL != rawU {
			item["finalUrl"] = finalURL
		}
		if title != "" {
			item["title"] = title
		}
		for _, k := range []string{"extractorId", "contentState", "contentSource", "renderedVia"} {
			if v := strField(scOut[k]); v != "" {
				item[k] = v
			}
		}
		all := passages.Split(md, passages.DefaultChunkChars, passages.DefaultChunkOverlap)
		matched := 0
		if query != "" && len(queryTerms) > 0 {
			present := map[string]bool{}
			for _, c := range all {
				for _, t := range passages.Tokens(c) {
					present[t] = true
				}
			}
			for _, q := range queryTerms {
				if present[q] {
					matched++
				}
			}
		}
		if query != "" && matched == 0 {
			item["matchedQueryTerms"] = 0
			item["noRelevantMatch"] = true
			item["score"] = 0
			item["note"] = "Zero query terms matched any extracted passage on this page."
			if wantRaw {
				item["rawContent"] = md
			}
			item["chunks"] = []passages.Chunk{}
			results = append(results, item)
			continue
		}
		var selected []passages.Chunk
		if query != "" {
			for _, c := range passages.Rank(all, query, chunksPerSource) {
				if c.Score > 0 {
					selected = append(selected, c)
				}
			}
			item["matchedQueryTerms"] = matched
			item["score"] = 0.0
			if len(selected) > 0 {
				item["score"] = selected[0].Score
			}
		} else {
			for _, c := range all[:min(chunksPerSource, len(all))] {
				c.Score = 1
				selected = append(selected, c)
			}
		}
		if selected == nil {
			selected = []passages.Chunk{}
		}
		if wantRaw {
			if query == "" {
				item["rawContent"] = md
			} else {
				ordered := append([]passages.Chunk(nil), selected...)
				sort.Slice(ordered, func(i, j int) bool { return ordered[i].Ordinal < ordered[j].Ordinal })
				parts := make([]string, 0, len(ordered))
				for _, c := range ordered {
					if c.Heading != "" && !reHeadingStart.MatchString(strings.TrimLeft(c.Text, " \t\r\n")) {
						parts = append(parts, "## "+c.Heading+"\n"+c.Text)
					} else {
						parts = append(parts, c.Text)
					}
				}
				item["rawContent"] = strings.Join(parts, "\n\n...\n\n")
			}
		}
		item["chunks"] = selected
		results = append(results, item)
	}
	out := map[string]any{"ok": true, "results": results, "failedResults": failed}
	if len(allTrace) > 0 {
		out["trace"] = allTrace
		if bypassHost := crawl.RobotsBypassHostFromTrace(allTrace); bypassHost != "" {
			span.SetAttribute("edgefetch.robots.bypassed", true)
			span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
		}
	}
	if query != "" {
		out["query"] = query
	}
	if colID != "" {
		out["collectionId"] = colID
	}
	return out, firstNonEmpty(via, "hub"), http.StatusOK
}

var reHeadingStart = regexp.MustCompile(`^#{1,6}\s`)

func deduplicateAdapterPackTraceSteps(steps []crawl.TraceStep) []crawl.TraceStep {
	if len(steps) <= 1 {
		return steps
	}
	out := make([]crawl.TraceStep, 0, len(steps))
	sawSeq := map[uint64]bool{}
	for _, st := range steps {
		if st.Step == "adapter_pack" {
			if sawSeq[st.PackSeq] {
				continue
			}
			sawSeq[st.PackSeq] = true
		}
		out = append(out, st)
	}
	return out
}

func intAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// HandleMap serves `POST /v1/map`.
func (h *RouteHandler) HandleMap(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, via, status := h.ExecuteMap(r.Context(), payload, r.Header)
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	if isPrivateResult(p.EffectiveOwnerID(), strField(payload["visibility"]), payload["headers"]) {
		out["visibility"] = "private"
	}
	writeJSON(w, status, out)
}

// HandleInteract serves `POST /v1/interact`.
func (h *RouteHandler) HandleInteract(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, via, status := h.ExecuteInteract(r.Context(), payload, r.Header, p.EffectiveOwnerID())
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	writeJSON(w, status, out)
}

// ExecuteInteract validates browser availability (`T2-A4`), HMAC-binds `sessionId`, and runs interactive browser actions.
func (h *RouteHandler) ExecuteInteract(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (outBody map[string]any, via string, status int) {
	if rawSlice, isSlice := payload["actions"].([]any); isSlice && len(rawSlice) > browser.MaxInteractActions {
		return map[string]any{"ok": false, "error": "too_many_actions", "message": fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions)}, "hub", http.StatusBadRequest
	}
	var actions []browser.InteractAction
	if rawActs, ok := payload["actions"]; ok {
		b, _ := json.Marshal(rawActs)
		_ = json.Unmarshal(b, &actions)
	}
	if len(actions) > browser.MaxInteractActions {
		return map[string]any{"ok": false, "error": "too_many_actions", "message": fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions)}, "hub", http.StatusBadRequest
	}
	private := isPrivateResult(ownerID, strField(payload["visibility"]), nil)
	defer func() {
		if private && outBody != nil {
			outBody["visibility"] = "private"
		}
	}()
	if payloadHasCallerCookies(payload) {
		return sessionCookiesRefused(), "hub", http.StatusBadRequest
	}
	rawSess := strings.TrimSpace(strField(payload["sessionId"]))
	if rawSess == "" && strings.TrimSpace(strField(payload["url"])) == "" {
		return map[string]any{"ok": false, "error": "missing_url_or_session", "message": "provide url (new session) or sessionId (resume/close session)"}, "hub", http.StatusBadRequest
	}
	sessHash := ""
	if rawSess != "" {
		sessHash = sha256HexStr(rawSess)[:16]
	}
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.interact", 1, map[string]any{
		"edgefetch.interact.action_count": len(actions),
		"edgefetch.interact.session_hash": sessHash,
	})
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	if !h.hasBrowser() {
		statusOut = http.StatusServiceUnavailable
		return map[string]any{
			"ok":      false,
			"error":   "browser_unavailable",
			"message": "No browser-capable worker node connected",
		}, "hub", statusOut
	}

	principalKey := interactPrincipalKey(ctx, ownerID)
	sessionID, okSess := h.verifyOrMintInteractSession(rawSess, principalKey)
	if !okSess {
		statusOut = http.StatusForbidden
		return map[string]any{"ok": false, "error": "invalid_session", "message": "Invalid or unauthorized sessionId"}, "hub", statusOut
	}
	span.SetAttribute("edgefetch.interact.session_hash", sha256HexStr(sessionID)[:16])

	closeReq := boolField(payload["close"]) || boolField(payload["closeSession"])
	keepReq := boolField(payload["keepSession"])
	includeShots := boolField(payload["includeScreenshots"])
	rawURL := strings.TrimSpace(strField(payload["url"]))
	now := time.Now()

	var existing interactSessionEntry
	if rawSess != "" {
		h.mem.mu.Lock()
		if ent, ok := h.mem.interactSessions[sessionID]; ok {
			if !ent.expiresAt.IsZero() && now.After(ent.expiresAt) {
				delete(h.mem.interactSessions, sessionID)
			} else {
				existing = ent
			}
		}
		h.mem.mu.Unlock()
	}

	// Never let caller payload["site"] override an established session's pinned worker site (prevents stranding close on wrong worker).
	pinnedSite := existing.siteID
	if pinnedSite == "" {
		pinnedSite = strings.TrimSpace(strField(payload["site"]))
	}

	if closeReq && rawURL == "" && len(actions) == 0 {
		h.mem.mu.Lock()
		delete(h.mem.interactSessions, sessionID)
		h.mem.mu.Unlock()
		if existing.backendSessionID != "" {
			_, _, _ = h.ExecuteScrape(ctx, ScrapeRequest{
				URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: pinnedSite,
				skipRouteSpan: true,
				interactSpec: &crawl.InteractSpec{
					SessionID:    existing.backendSessionID,
					CloseSession: true,
				},
			}, hdr, ownerID)
		}
		return map[string]any{"ok": true, "sessionId": sessionID, "closed": true}, "hub", http.StatusOK
	}

	scrapeURL := rawURL
	backendSID := ""
	if rawSess != "" {
		if existing.backendSessionID != "" {
			backendSID = existing.backendSessionID
		} else if scrapeURL == "" {
			scrapeURL = existing.url
		}
	}

	pageReq := interactPageRequest(payload).forURL(scrapeURL)
	sent := pageReq.settle(actions, scrapeURL == "")
	pageReq.Actions, pageReq.Site = sent, pinnedSite
	pageReq.interactSpec = &crawl.InteractSpec{
		SessionID:          backendSID,
		KeepSession:        keepReq && !closeReq,
		CloseSession:       closeReq,
		IncludeScreenshots: includeShots,
		Actions:            sent,
	}
	scOut, via, st := h.ExecuteScrape(ctx, pageReq, hdr, ownerID)
	if st != http.StatusOK && strField(scOut["outcome"]) != "challenge" && isYouTubeURL(rawURL) && len(actions) == 0 && rawSess == "" && !keepReq && !closeReq {
		// YouTube turns a headless browser away, but serves the watch page over plain HTTP. A bot challenge is final.
		plain := interactPageRequest(payload).forURL(rawURL)
		plain.RenderMode, plain.Site = "off", pinnedSite
		if pOut, pVia, pStatus := h.ExecuteScrape(ctx, plain, hdr, ownerID); pStatus == http.StatusOK {
			scOut, via, st = pOut, pVia, pStatus
		}
	}
	if results, ok := scOut["actionResults"].([]browser.ActionResult); ok && len(results) > len(actions) {
		scOut["actionResults"] = results[:len(actions)] // without the added wait
	}
	statusOut = st
	retBackendSID := strField(scOut["_backendSessionId"])
	delete(scOut, "_backendSessionId")

	actualSite := pinnedSite
	if actualSite == "" && strings.HasPrefix(via, "agent:") {
		parts := strings.Split(strings.TrimPrefix(via, "agent:"), "+")
		actualSite = parts[len(parts)-1]
	}

	// If ExecuteScrape returned non-200 (e.g. 402/451/422/502) after a new backend session was minted, close it immediately!
	if st != http.StatusOK && !closeReq && retBackendSID != "" && existing.backendSessionID == "" {
		closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _, _ = h.ExecuteScrape(closeCtx, ScrapeRequest{
			URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: actualSite,
			skipRouteSpan: true,
			interactSpec: &crawl.InteractSpec{
				SessionID:    retBackendSID,
				CloseSession: true,
			},
		}, hdr, ownerID)
		cancelClose()
		retBackendSID = ""
	}

	effURL := firstNonEmpty(strField(scOut["finalUrl"]), rawURL, existing.url)
	h.mem.mu.Lock()
	if closeReq || (st != http.StatusOK && existing.backendSessionID == "") {
		delete(h.mem.interactSessions, sessionID)
	} else if keepReq && (effURL != "" || retBackendSID != "" || backendSID != "") {
		const maxMemInteractSessions = 1024
		if _, already := h.mem.interactSessions[sessionID]; !already && len(h.mem.interactSessions) >= maxMemInteractSessions {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range h.mem.interactSessions {
				if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
					delete(h.mem.interactSessions, k)
					continue
				}
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.expiresAt
				}
			}
			if len(h.mem.interactSessions) >= maxMemInteractSessions && oldestKey != "" {
				delete(h.mem.interactSessions, oldestKey)
			}
		}
		h.mem.interactSessions[sessionID] = interactSessionEntry{
			url:              effURL,
			backendSessionID: firstNonEmpty(retBackendSID, backendSID),
			siteID:           actualSite,
			expiresAt:        now.Add(interactSessionTTL),
		}
	}
	h.mem.mu.Unlock()

	if ar, ok := scOut["actionResults"]; ok && scOut["actions"] == nil {
		scOut["actions"] = ar
	}
	scOut["sessionId"] = sessionID
	scOut["closed"] = closeReq
	return scOut, via, st
}

func interactPrincipalKey(ctx context.Context, ownerID string) string {
	p := PrincipalFromContext(ctx)
	if !p.Authenticated {
		return ownerID
	}
	return ownerID + "|" + p.Kind + "|" + p.ClientID + "|" + p.GrantID
}

func (h *RouteHandler) verifyOrMintInteractSession(rawSess, ownerID string) (string, bool) {
	sign := func(id string) string {
		mac := hmac.New(sha256.New, []byte(h.sessionSecret()))
		_, _ = mac.Write([]byte(ownerID + ":" + id))
		return hex.EncodeToString(mac.Sum(nil))[:32]
	}
	if rawSess == "" {
		id := randomHex(12)
		return "efi_" + id + "." + sign(id), true
	}
	if !strings.HasPrefix(rawSess, "efi_") {
		return "", false
	}
	id, gotMAC, ok := strings.Cut(strings.TrimPrefix(rawSess, "efi_"), ".")
	if !ok || id == "" || gotMAC == "" {
		return "", false
	}
	return rawSess, constantTimeEquals(gotMAC, sign(id))
}

// HandleIngestTab serves `OPTIONS / POST /v1/ingest-tab` (`T2-A6`).
func (h *RouteHandler) HandleIngestTab(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, Traceparent")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	ctx, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.ingest_tab", 1, nil)
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	buf, tooLarge, err := ReadBoundedBody(w, r, maxIngestTabBodyBytes)
	if tooLarge {
		statusOut = http.StatusRequestEntityTooLarge
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "payload_too_large"})
		return
	}
	if err != nil {
		statusOut = http.StatusBadRequest
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "bad_json"})
		return
	}
	var clip struct {
		URL             string `json:"url"`
		Title           string `json:"title"`
		HTML            string `json:"html"`
		Markdown        string `json:"markdown"`
		CollectionID    string `json:"collectionId"`
		OnlyMainContent *bool  `json:"onlyMainContent"`
		Visibility      string `json:"visibility"`
	}
	if json.Unmarshal(buf, &clip) != nil {
		statusOut = http.StatusBadRequest
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "bad_json"})
		return
	}
	pu, uErr := url.Parse(strings.TrimSpace(clip.URL))
	if uErr != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https") {
		statusOut = http.StatusBadRequest
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "invalid_url"})
		return
	}
	pu.Fragment = ""
	cleanURL := pu.String()
	span.SetAttribute("url.full", otel.SanitizeURL(cleanURL))

	md := strings.TrimSpace(extract.SanitizeScrapedMarkdown(clip.Markdown))
	title := strings.TrimSpace(extract.SanitizeScrapedMeta(clip.Title))
	if md == "" && strings.TrimSpace(clip.HTML) != "" {
		onlyMain := clip.OnlyMainContent == nil || *clip.OnlyMainContent
		doc := extract.ExtractHTMLDocumentFull(clip.HTML, extract.FullExtractOptions{BaseURL: cleanURL, OnlyMainContent: onlyMain})
		md = strings.TrimSpace(extract.SanitizeScrapedMarkdown(doc.Markdown))
		if title == "" {
			title = extract.SanitizeScrapedMeta(doc.Title)
		}
	}
	if md == "" {
		statusOut = http.StatusBadRequest
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "empty_content"})
		return
	}
	colID := firstNonEmpty(clip.CollectionID, "browser-clips")
	vis := firstNonEmpty(clip.Visibility, "public")
	ownerID := p.EffectiveOwnerID()
	artID := h.persistArtifact(ctx, md, ownerID, vis)
	chunks := h.ingestCollectionDoc(ctx, CollectionDocInput{
		CollectionID: colID, OwnerID: ownerID, Visibility: vis,
		DocumentID: "clip:" + artID[:32], PageID: sha256HexStr(ownerID + ":" + cleanURL)[:32],
		URL: cleanURL, Title: firstNonEmpty(title, cleanURL), Markdown: md, FetchedAtMs: time.Now().UnixMilli(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "url": cleanURL, "title": firstNonEmpty(title, cleanURL),
		"collectionId": colID, "indexedChunks": chunks, "contentSha256": artID, "markdown": md,
	})
}

// HandleCollectionSearch serves `GET / POST /v1/collections/:id/search`.
func (h *RouteHandler) HandleCollectionSearch(w http.ResponseWriter, r *http.Request, collectionID string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	ctx, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.collection_search", 1, map[string]any{"edgefetch.collection_id": collectionID})
	defer span.End(true, "")

	query := firstNonEmpty(r.URL.Query().Get("q"), r.URL.Query().Get("query"))
	limit := intField(r.URL.Query().Get("limit"), 10, 1, 100)
	if r.Method == http.MethodPost {
		buf, tooLarge, err := ReadBoundedBody(w, r, maxScrapeBodyBytes)
		if tooLarge {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "payload_too_large"})
			return
		}
		if err == nil && len(buf) > 0 {
			var body map[string]any
			if json.Unmarshal(buf, &body) == nil {
				query = firstNonEmpty(strField(body["query"]), strField(body["q"]), query)
				limit = intField(body["limit"], limit, 1, 100)
			}
		}
	}
	hits := h.searchCollectionDocs(ctx, firstNonEmpty(collectionID, "default"), query, p.EffectiveOwnerID(), limit)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "collectionId": collectionID, "query": query, "hits": hits})
}

func (h *RouteHandler) ingestCollectionDoc(ctx context.Context, doc CollectionDocInput) int {
	if h.deps.IngestCollectionPage != nil {
		if n, err := h.deps.IngestCollectionPage(ctx, doc); err == nil {
			return n
		}
	}
	h.mem.mu.Lock()
	key := doc.OwnerID + ":" + doc.CollectionID
	existing := h.mem.collections[key]
	replaced := false
	for i := range existing {
		if existing[i].URL == doc.URL {
			existing[i] = doc
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, doc)
	}
	h.mem.collections[key] = existing
	h.mem.mu.Unlock()
	return max(1, (len(doc.Markdown)+1023)/1024)
}

func (h *RouteHandler) searchCollectionDocs(ctx context.Context, collectionID, query, ownerID string, limit int) []CollectionSearchHit {
	if h.deps.SearchCollection != nil {
		if hits, err := h.deps.SearchCollection(ctx, collectionID, query, ownerID, limit); err == nil {
			if hits == nil {
				return []CollectionSearchHit{}
			}
			return hits
		}
	}
	qLow := strings.ToLower(strings.TrimSpace(query))
	tokens := strings.Fields(qLow)
	h.mem.mu.RLock()
	docs := append([]CollectionDocInput(nil), h.mem.collections[ownerID+":"+collectionID]...)
	if ownerID != "owner" && len(docs) == 0 {
		docs = append(docs, h.mem.collections["owner:"+collectionID]...)
	}
	h.mem.mu.RUnlock()

	hits := make([]CollectionSearchHit, 0, min(limit, len(docs)))
	for _, d := range docs {
		hay := strings.ToLower(d.Title + "\n" + d.Markdown)
		score := 0.0
		if qLow == "" {
			score = 1.0
		} else {
			for _, tok := range tokens {
				if strings.Contains(hay, tok) {
					score += 1.0
				}
			}
		}
		if score <= 0 {
			continue
		}
		snip := d.Markdown
		if len(snip) > 280 {
			snip = snip[:280]
		}
		hits = append(hits, CollectionSearchHit{
			CollectionID: collectionID, DocumentID: d.DocumentID, PageID: d.PageID,
			URL: d.URL, Title: d.Title, Snippet: snip, Score: score,
		})
		if len(hits) >= limit {
			break
		}
	}
	return hits
}

func readV1JSON(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	buf, tooLarge, err := ReadBoundedBody(w, r, maxScrapeBodyBytes)
	if tooLarge {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "payload_too_large"})
		return nil, false
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad_json"})
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(buf, &m); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad_json"})
		return nil, false
	}
	return m, true
}

func normalizeScrapeFormats(raw []any) ([]string, bool) {
	var out []string
	wantShot := false
	for _, f := range raw {
		switch v := f.(type) {
		case string:
			if v == "screenshot" {
				wantShot = true
			}
			out = append(out, v)
		case map[string]any:
			if t, ok := v["type"].(string); ok && t != "" {
				if t == "screenshot" {
					wantShot = true
				}
				out = append(out, t)
			}
		}
	}
	if len(out) == 0 {
		out = []string{"markdown"} // like the Cloudflare hub
	}
	return out, wantShot
}

func firstPositiveStatus(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return http.StatusInternalServerError
}

func cloneMap(in map[string]any) map[string]any {
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func structToMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func extractSpaFallbackMarkdown(parsed map[string]any) (string, string) {
	if parsed == nil {
		return "", ""
	}
	if results, ok := parsed["results"].([]any); ok && len(results) > 0 {
		if r0, ok := results[0].(map[string]any); ok {
			if mdObj, ok := r0["markdown"].(map[string]any); ok {
				return firstNonEmpty(strField(mdObj["fit_markdown"]), strField(mdObj["raw_markdown"])), strField(r0["title"])
			}
			return strField(r0["markdown"]), strField(r0["title"])
		}
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		meta, _ := data["metadata"].(map[string]any)
		return strField(data["markdown"]), strField(meta["title"])
	}
	return strField(parsed["markdown"]), strField(parsed["title"])
}
