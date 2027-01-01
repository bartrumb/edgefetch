package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/ingest"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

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
	if callerinput.IsPrivate(payload, p.EffectiveOwnerID()) {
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

// ExecuteInteract validates browser availability, HMAC-binds `sessionId`, and runs interactive browser actions.
func (h *RouteHandler) ExecuteInteract(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (outBody map[string]any, via string, status int) {
	if rawSlice, isSlice := payload["actions"].([]any); isSlice && len(rawSlice) > browser.MaxInteractActions {
		return map[string]any{"ok": false, "error": "too_many_actions", "message": fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions)}, "hub", http.StatusBadRequest
	}
	var actions []browser.InteractAction
	if rawActs, ok := payload["actions"]; ok && rawActs != nil {
		b, err := json.Marshal(rawActs)
		if err != nil {
			return map[string]any{"ok": false, "error": "invalid_actions", "message": err.Error()}, "hub", http.StatusBadRequest
		}
		if err := json.Unmarshal(b, &actions); err != nil {
			return map[string]any{"ok": false, "error": "invalid_actions", "message": err.Error()}, "hub", http.StatusBadRequest
		}
	}
	if len(actions) > browser.MaxInteractActions {
		return map[string]any{"ok": false, "error": "too_many_actions", "message": fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions)}, "hub", http.StatusBadRequest
	}
	private := callerinput.IsPrivate(payload, ownerID)
	defer func() {
		if private && outBody != nil {
			outBody["visibility"] = "private"
		}
	}()
	if callerinput.HasCookies(payload) {
		return callerinput.CookiesRefused(true), "hub", http.StatusBadRequest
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

	if boolField(payload["ephemeral"]) {
		ctx = withSuppressHistory(ctx)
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
	if rawSess != "" && !closeReq && payload["keepSession"] == nil {
		keepReq = true
	}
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
		if !closeReq && existing.backendSessionID == "" && existing.url == "" && rawURL == "" {
			statusOut = http.StatusNotFound
			return map[string]any{
				"ok":        false,
				"sessionId": sessionID,
				"closed":    true,
				"error":     "session_not_found",
				"retryable": false,
				"message":   "Interact session is closed or expired; pass url to start a new session.",
			}, "hub", statusOut
		}
	}

	// Never let caller payload["site"] override an established session's pinned worker site (prevents stranding close on wrong worker).
	pinnedSite := existing.siteID
	if pinnedSite == "" {
		pinnedSite = strings.TrimSpace(strField(payload["site"]))
	}

	if closeReq && rawURL == "" && len(actions) == 0 {
		if existing.backendSessionID != "" {
			closeOut, closeVia, closeSt := h.ExecuteScrape(ctx, ScrapeRequest{
				URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: pinnedSite,
				skipRouteSpan: true,
				interactSpec: &crawl.InteractSpec{
					SessionID:    existing.backendSessionID,
					OwnerKey:     principalKey,
					CloseSession: true,
				},
			}, hdr, ownerID)
			if closeSt >= http.StatusInternalServerError {
				statusOut = closeSt
				return map[string]any{
					"ok":        false,
					"sessionId": sessionID,
					"closed":    false,
					"error":     firstNonEmpty(strField(closeOut["error"]), "session_close_failed"),
				}, closeVia, closeSt
			}
		}
		h.mem.mu.Lock()
		delete(h.mem.interactSessions, sessionID)
		h.mem.mu.Unlock()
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
		OwnerKey:           principalKey,
		QuotaKey:           ownerID,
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

	// If ExecuteScrape returned a policy/challenge/fatal non-200 (or keepSession is false) after a new backend session was minted, close it immediately.
	hasActionFailure := strField(scOut["outcome"]) == "error" &&
		(scOut["actionResults"] != nil || scOut["actions"] != nil) &&
		strings.HasPrefix(strField(scOut["problem"]), "interact action ")
	fatalInitialErr := !keepReq ||
		st == http.StatusPaymentRequired ||
		st == http.StatusUnavailableForLegalReasons ||
		st == http.StatusForbidden ||
		(st == http.StatusUnprocessableEntity && !hasActionFailure) ||
		strField(scOut["outcome"]) == "challenge"
	if st != http.StatusOK && !closeReq && retBackendSID != "" && existing.backendSessionID == "" && fatalInitialErr {
		closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _, _ = h.ExecuteScrape(closeCtx, ScrapeRequest{
			URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: actualSite,
			skipRouteSpan: true,
			interactSpec: &crawl.InteractSpec{
				SessionID:    retBackendSID,
				OwnerKey:     principalKey,
				CloseSession: true,
			},
		}, hdr, ownerID)
		cancelClose()
		retBackendSID = ""
	}

	effURL := firstNonEmpty(strField(scOut["finalUrl"]), rawURL, existing.url)
	if strField(scOut["url"]) == "" && effURL != "" {
		scOut["url"] = effURL
	}
	sessionAlive := false
	var evictedToClose []interactSessionEntry
	h.mem.mu.Lock()
	if closeReq || (st != http.StatusOK && existing.backendSessionID == "" && retBackendSID == "") {
		delete(h.mem.interactSessions, sessionID)
	} else if keepReq && (effURL != "" || retBackendSID != "" || backendSID != "") {
		const (
			maxMemInteractSessions         = 1024
			maxPerOwnerMemInteractSessions = 32
		)
		evictOldest := func(matchQuotaOwner string) bool {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range h.mem.interactSessions {
				if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
					if v.backendSessionID != "" {
						evictedToClose = append(evictedToClose, v)
					}
					delete(h.mem.interactSessions, k)
					continue
				}
				if matchQuotaOwner != "" && v.quotaOwnerKey != matchQuotaOwner {
					continue
				}
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.expiresAt
				}
			}
			if oldestKey == "" {
				return false
			}
			if ev := h.mem.interactSessions[oldestKey]; ev.backendSessionID != "" {
				evictedToClose = append(evictedToClose, ev)
			}
			delete(h.mem.interactSessions, oldestKey)
			return true
		}
		_, already := h.mem.interactSessions[sessionID]
		canStore := true
		if !already {
			for k, v := range h.mem.interactSessions {
				if !v.expiresAt.IsZero() && now.After(v.expiresAt) {
					if v.backendSessionID != "" {
						evictedToClose = append(evictedToClose, v)
					}
					delete(h.mem.interactSessions, k)
				}
			}
			ownerCount := 0
			for _, v := range h.mem.interactSessions {
				if v.quotaOwnerKey == ownerID {
					ownerCount++
				}
			}
			for ownerCount >= maxPerOwnerMemInteractSessions && evictOldest(ownerID) {
				ownerCount--
			}
			if len(h.mem.interactSessions) >= maxMemInteractSessions && !evictOldest(ownerID) && !evictOldest("") {
				canStore = false
			}
		}
		if canStore {
			h.mem.interactSessions[sessionID] = interactSessionEntry{
				url:              effURL,
				backendSessionID: firstNonEmpty(retBackendSID, backendSID),
				siteID:           actualSite,
				principalKey:     principalKey,
				quotaOwnerKey:    ownerID,
				expiresAt:        now.Add(interactSessionTTL),
			}
			sessionAlive = true
		}
	} else {
		delete(h.mem.interactSessions, sessionID)
	}
	h.mem.mu.Unlock()
	for _, ev := range evictedToClose {
		closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _, _ = h.ExecuteScrape(closeCtx, ScrapeRequest{
			URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: ev.siteID,
			skipRouteSpan: true,
			interactSpec: &crawl.InteractSpec{
				SessionID:    ev.backendSessionID,
				OwnerKey:     ev.principalKey,
				CloseSession: true,
			},
		}, hdr, firstNonEmpty(ev.quotaOwnerKey, ownerID))
		cancelClose()
	}
	if keepReq && !sessionAlive && !closeReq && existing.backendSessionID == "" && retBackendSID != "" {
		closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, _, _ = h.ExecuteScrape(closeCtx, ScrapeRequest{
			URL: "", RenderMode: "always", Target: strField(payload["target"]), Site: actualSite,
			skipRouteSpan: true,
			interactSpec: &crawl.InteractSpec{
				SessionID:    retBackendSID,
				OwnerKey:     principalKey,
				CloseSession: true,
			},
		}, hdr, ownerID)
		cancelClose()
	}

	if ar, ok := scOut["actionResults"]; ok {
		if scOut["actions"] == nil {
			scOut["actions"] = ar
		}
		delete(scOut, "actionResults")
	}
	if st == http.StatusOK || sessionAlive || closeReq || rawSess != "" {
		scOut["sessionId"] = sessionID
	}
	scOut["closed"] = closeReq || !sessionAlive
	stripInternalFields(scOut)
	return scOut, via, st
}

func interactPrincipalKey(ctx context.Context, ownerID string) string {
	if c, ok := relayCallerOf(ctx); ok {
		return ownerID + "|relay|" + c.Principal
	}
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

// takeIngestTabRateSlot enforces per-caller /v1/ingest-tab rate limits matching hubrules.CallerConcurrencyLimits.
func (h *RouteHandler) takeIngestTabRateSlot(ownerID string, now time.Time) bool {
	limits := hubrules.CallerConcurrencyLimits()
	window := time.Duration(limits.IngestTabWindowMs) * time.Millisecond
	h.mem.mu.Lock()
	defer h.mem.mu.Unlock()
	if h.mem.ingestTabRates == nil {
		h.mem.ingestTabRates = make(map[string]ingestTabRateWindow)
	}
	if len(h.mem.ingestTabRates) > 64 {
		for k, v := range h.mem.ingestTabRates {
			if !now.Before(v.resetAt) {
				delete(h.mem.ingestTabRates, k)
			}
		}
	}
	cur, ok := h.mem.ingestTabRates[ownerID]
	if !ok || !now.Before(cur.resetAt) {
		h.mem.ingestTabRates[ownerID] = ingestTabRateWindow{count: 1, resetAt: now.Add(window)}
		return true
	}
	if cur.count >= limits.MaxIngestTabsPerMinute {
		return false
	}
	cur.count++
	h.mem.ingestTabRates[ownerID] = cur
	return true
}

func (h *RouteHandler) checkMemberSearchQuota(ownerID, colID, markdown string) bool {
	estChunks := max(1, (len(markdown)+1023)/1024)
	estBytes := int64(len(markdown))
	if h.deps.CheckCollectionQuota != nil {
		return h.deps.CheckCollectionQuota(ownerID, colID, estChunks, estBytes)
	}
	h.mem.mu.RLock()
	defer h.mem.mu.RUnlock()
	return h.memCollectionsHaveRoomLocked(ownerID, colID, "", estChunks, estBytes)
}

// memCollectionsHaveRoomLocked is the quota of the collections kept in memory, which a hub without a collection index
// uses. Like the index (hubstore.CheckMemberQuota), it counts all collections of a member together and one collection
// of the owner, and leaves out the page that is stored again.
func (h *RouteHandler) memCollectionsHaveRoomLocked(ownerID, colID, exceptURL string, addChunks int, addBytes int64) bool {
	limits := hubrules.CallerConcurrencyLimits()
	isOwner := ownerID == "" || ownerID == "owner"
	var totalChunks int
	var totalBytes int64
	for key, docs := range h.mem.collections {
		if isOwner && key != ownerID+":"+colID || !isOwner && !strings.HasPrefix(key, ownerID+":") {
			continue
		}
		for _, doc := range docs {
			if exceptURL != "" && doc.URL == exceptURL && key == ownerID+":"+colID {
				continue
			}
			totalChunks += max(1, (len(doc.Markdown)+1023)/1024)
			totalBytes += int64(len(doc.Markdown))
		}
	}
	return totalChunks+addChunks <= limits.MaxMemberSearchChunks && totalBytes+addBytes <= limits.MaxMemberSearchBytes
}

// HandleIngestTab serves `OPTIONS / POST /v1/ingest-tab`.
func (h *RouteHandler) HandleIngestTab(w http.ResponseWriter, r *http.Request) {
	for k, v := range hubrules.IngestTabCORSHeaders(r.Header.Get("Origin"), h.getenv("EDGEFETCH_CLIPPER_EXTENSION_IDS")) {
		w.Header().Set(k, v)
	}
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
	colID, ownerID := firstNonEmpty(strings.TrimSpace(clip.CollectionID), ingest.DefaultTabCollection), p.EffectiveOwnerID()
	if refusal := checkCollectionName(colID, ownerID); refusal != nil {
		statusOut = refusal.Status
		writeJSON(w, statusOut, refusal.Body())
		return
	}
	cleanURL, okURL := ingest.NormalizeTabURL(clip.URL)
	if !okURL {
		statusOut = http.StatusBadRequest
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "invalid_url"})
		return
	}
	span.SetAttribute("url.full", cleanURL)

	// Before the page is rendered, so that a refused request costs little.
	if !h.takeIngestTabRateSlot(ownerID, time.Now()) {
		statusOut = http.StatusTooManyRequests
		w.Header().Set("Retry-After", hubrules.CallerConcurrencyLimits().DefaultRetryAfterSec)
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "user_quota_exceeded", "message": "Too many tab ingests this minute; please retry shortly."})
		return
	}

	md := ""
	title := strings.TrimSpace(extract.SanitizeScrapedMeta(clip.Title))
	if strings.TrimSpace(clip.Markdown) != "" {
		if stored := docformat.RenderStored(docformat.StoredInput{
			Body:        clip.Markdown,
			ContentType: "text/markdown; charset=utf-8",
			URL:         cleanURL,
			Title:       title,
		}); stored != nil {
			md = strings.TrimSpace(stored.Markdown)
			if title == "" {
				title = extract.SanitizeScrapedMeta(stored.Title)
			}
		}
	}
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
	if !h.checkMemberSearchQuota(ownerID, colID, md) {
		statusOut = http.StatusTooManyRequests
		w.Header().Set("Retry-After", hubrules.CallerConcurrencyLimits().DefaultRetryAfterSec)
		writeJSON(w, statusOut, map[string]any{"ok": false, "error": "user_quota_exceeded", "message": "Member search storage quota reached."})
		return
	}
	vis := firstNonEmpty(clip.Visibility, "public")
	artID := h.persistArtifact(ctx, md, ownerID, vis)
	chunks := h.ingestCollectionDoc(ctx, CollectionDocInput{
		CollectionID: colID, OwnerID: ownerID, Visibility: vis,
		DocumentID: ingest.TabDocumentID(artID), PageID: sha256HexStr(ownerID + ":" + cleanURL)[:32],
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
	collectionID = firstNonEmpty(strings.TrimSpace(collectionID), "default")
	if refusal := checkCollectionName(collectionID, p.EffectiveOwnerID()); refusal != nil {
		writeJSON(w, refusal.Status, refusal.Body())
		return
	}

	query := firstNonEmpty(r.URL.Query().Get("q"), r.URL.Query().Get("query"))
	limit := intField(r.URL.Query().Get("limit"), 10, 1, 50)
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
				limit = intField(body["limit"], limit, 1, 50)
			}
		}
	}
	limitF := float64(limit)
	limit = passages.ClampSearchLimit(&limitF)
	hits := h.searchCollectionDocs(ctx, collectionID, query, p.EffectiveOwnerID(), limit)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "collectionId": collectionID, "query": query, "hits": hits})
}

func (h *RouteHandler) ingestCollectionDoc(ctx context.Context, doc CollectionDocInput) int {
	if !classify.IsPage(doc.ContentState) {
		return 0
	}
	if h.deps.IngestCollectionPage != nil {
		if n, err := h.deps.IngestCollectionPage(ctx, doc); err == nil {
			return n
		}
	}
	h.mem.mu.Lock()
	key := doc.OwnerID + ":" + doc.CollectionID
	if isMember := doc.OwnerID != "" && doc.OwnerID != "owner"; isMember &&
		!h.memCollectionsHaveRoomLocked(doc.OwnerID, doc.CollectionID, doc.URL, max(1, (len(doc.Markdown)+1023)/1024), int64(len(doc.Markdown))) {
		h.mem.mu.Unlock()
		return 0
	}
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
