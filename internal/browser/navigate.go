package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func navigateAndWait(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	events <-chan cdpEvent,
	targetURL string,
	waitForMs int,
	waitSelector string,
) (int, http.Header, error) {
	sessionID := ""
	if sess != nil {
		sessionID = sess.cdpSessionID
	}
	var navOut struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId,omitempty"`
		ErrorText string `json:"errorText,omitempty"`
	}
	sess.expectHarnessNavigation(targetURL)
	defer sess.clearExpectedHarnessNavigation()
	if err := cdp.call(ctx, sessionID, "Page.navigate", map[string]any{"url": targetURL}, &navOut); err != nil {
		return 0, nil, err
	}
	if sess != nil && (navOut.FrameID != "" || navOut.LoaderID != "") {
		sess.mu.Lock()
		if sess.mainFrameID == "" && navOut.FrameID != "" {
			sess.mainFrameID = navOut.FrameID
		}
		if sess.awaitingHarnessCommit && sess.pendingNavLoaderID == "" && navOut.LoaderID != "" {
			sess.pendingNavLoaderID = navOut.LoaderID
		}
		sess.mu.Unlock()
	}
	if navOut.ErrorText != "" {
		return 0, nil, fmt.Errorf("navigation failed: %s", navOut.ErrorText)
	}

	status := 0
	hdrs := make(http.Header)
	hdrs.Set("Content-Type", "text/html; charset=utf-8")
	inFlight := make(map[string]time.Time)

	handleNetEvent := func(ev cdpEvent) (loadFired bool) {
		if ev.SessionID != sessionID {
			return false
		}
		switch ev.Method {
		case "Network.requestWillBeSent":
			var rw struct {
				RequestID string `json:"requestId"`
				Type      string `json:"type"`
			}
			if json.Unmarshal(ev.Params, &rw) == nil && rw.RequestID != "" {
				// Track SPA data & code requests; ignore long-lived streaming/beacon types (WebSocket, EventSource, Media, Ping).
				switch rw.Type {
				case "Document", "XHR", "Fetch", "Script":
					inFlight[rw.RequestID] = time.Now()
				}
			}
		case "Network.loadingFinished", "Network.loadingFailed":
			var lf struct {
				RequestID string `json:"requestId"`
			}
			if json.Unmarshal(ev.Params, &lf) == nil && lf.RequestID != "" {
				delete(inFlight, lf.RequestID)
			}
		case "Network.responseReceived":
			var rr struct {
				RequestID string `json:"requestId"`
				Type      string `json:"type"`
				FrameID   string `json:"frameId"`
				Response  struct {
					Status  int               `json:"status"`
					Headers map[string]string `json:"headers"`
				} `json:"response"`
			}
			if json.Unmarshal(ev.Params, &rr) == nil {
				if rr.Type == "Document" && (navOut.FrameID == "" || rr.FrameID == navOut.FrameID) && rr.Response.Status > 0 {
					status = rr.Response.Status
					for k, v := range rr.Response.Headers {
						hdrs.Set(k, v)
					}
				}
			}
		case "Page.loadEventFired":
			return true
		}
		return false
	}

	loadWait := time.NewTimer(navLoadTimeout)
	defer loadWait.Stop()
	guardTick := time.NewTicker(50 * time.Millisecond)
	defer guardTick.Stop()
	loaded := false
	for !loaded {
		select {
		case ev := <-events:
			if handleNetEvent(ev) {
				loaded = true
			}
		case <-guardTick.C:
			if rErr := sess.robotsBlockedError(); rErr != nil {
				return 0, nil, rErr
			}
			if sess.blockedByChallenge() != nil {
				return 0, nil, ErrChallengeDetected
			}
		case <-cdp.closeCh:
			return 0, nil, cdp.crashError("during Page.navigate")
		case <-loadWait.C:
			loaded = true
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
	if rErr := sess.robotsBlockedError(); rErr != nil {
		return 0, nil, rErr
	}

	if waitSelector != "" {
		_ = waitForCSSSelectorInSession(ctx, cdp, sess, sessionID, waitSelector, 8*time.Second)
	}

	// SPA Network-Idle + Lazy-Scroll + DOM Mutation Quiescence:
	// Trigger IntersectionObserver / lazy-loaded SPA sections and wait for active XHR/Fetch calls to drain.
	explicitWait := waitForMs > 0
	settle := waitForMs
	if settle <= 0 {
		settle = defaultRenderSettleMs
	}
	if settle > maxRenderSettleMs {
		settle = maxRenderSettleMs
	}

	maxIdleBudget := time.Duration(settle) * time.Millisecond
	if maxIdleBudget < minIdleBudget {
		maxIdleBudget = minIdleBudget
	}
	quietWindow := 400 * time.Millisecond
	if explicitWait && time.Duration(settle)*time.Millisecond < quietWindow {
		quietWindow = time.Duration(settle) * time.Millisecond
	}

	idleDeadline := time.Now().Add(maxIdleBudget)
	minFloor := time.Now().Add(time.Duration(settle) * time.Millisecond)
	if !explicitWait {
		minFloor = time.Now().Add(350 * time.Millisecond)
	}
	idleSince := time.Time{}
	if len(inFlight) == 0 {
		idleSince = time.Now()
	}

	pollTick := time.NewTicker(50 * time.Millisecond)
	for {
		now := time.Now()
		for id, started := range inFlight {
			if now.Sub(started) > staleInFlightTTL {
				delete(inFlight, id)
			}
		}
		if len(inFlight) == 0 {
			if idleSince.IsZero() {
				idleSince = now
			}
			if !now.Before(minFloor) && now.Sub(idleSince) >= quietWindow {
				break
			}
		} else {
			idleSince = time.Time{}
		}
		if !now.Before(idleDeadline) {
			break
		}
		select {
		case ev := <-events:
			_ = handleNetEvent(ev)
			if len(inFlight) > 0 {
				idleSince = time.Time{}
			}
		case <-pollTick.C:
			if rErr := sess.robotsBlockedError(); rErr != nil {
				pollTick.Stop()
				return 0, nil, rErr
			}
		case <-cdp.closeCh:
			pollTick.Stop()
			return 0, nil, cdp.crashError("during SPA network-idle wait")
		case <-ctx.Done():
			pollTick.Stop()
			return 0, nil, ctx.Err()
		}
	}
	pollTick.Stop()

	// Trigger lazy IntersectionObserver cards and wait briefly for client-side DOM hydration mutations to settle.
	if !explicitWait || waitForMs >= 250 {
		_ = waitForSPADOMQuiescenceInSession(ctx, cdp, sess, sessionID)
	}

	if rErr := sess.robotsBlockedError(); rErr != nil {
		return 0, nil, rErr
	}
	if status == 0 && navOut.LoaderID != "" {
		status = navigationTimingStatus(ctx, cdp, sess, sessionID)
	}
	return status, hdrs, nil
}

// navigationTimingStatus asks the browser for the HTTP status of the page's own load. Chrome's response event can be
// missed on a busy connection; its navigation timing entry keeps the status. The question is put in the isolated world,
// where the page's scripts cannot replace `performance`. 0 means the status is not known.
func navigationTimingStatus(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID string) int {
	if sess == nil {
		return 0
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ask := func(forceNewWorld bool) (int, error) {
		ctxID, err := sess.ensureIsolatedWorld(qctx, cdp, sessionID, "", forceNewWorld)
		if err != nil {
			return 0, nil
		}
		var out struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		if err := cdp.call(qctx, sessionID, "Runtime.evaluate", map[string]any{
			"expression":    `performance.getEntriesByType("navigation")[0]?.responseStatus ?? 0`,
			"returnByValue": true,
			"contextId":     ctxID,
		}, &out); err != nil {
			return 0, err
		}
		status := 0
		if json.Unmarshal(out.Result.Value, &status) != nil || status < 100 || status > 599 {
			return 0, nil
		}
		return status, nil
	}
	status, err := ask(false)
	if err != nil && (strings.Contains(err.Error(), "Cannot find context") || strings.Contains(err.Error(), "Execution context")) {
		// The world went with the document it was made for; the committed one gets a new world.
		status, _ = ask(true)
	}
	return status
}

func waitForCSSSelectorInSession(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID, selector string, maxWait time.Duration) error {
	selJSON, _ := json.Marshal(selector)
	// Light DOM first; then pierce open (native or LWC synthetic) shadow roots, since web-component content such as
	// Salesforce <c-hc-knowledge-article> sections is invisible to document.querySelector. The walk visits each
	// element once per poll and is capped, so it stays linear and bounded on untrusted pages.
	expr := fmt.Sprintf(`Boolean(document.querySelector(%[1]s)) || (() => {
		try {
			const sel = %[1]s;
			const stack = [document];
			let seen = 0;
			while (stack.length) {
				const scope = stack.pop();
				const els = scope.querySelectorAll("*");
				for (let i = 0; i < els.length; i++) {
					if (++seen > 50000) return false;
					const sr = els[i].shadowRoot;
					if (!sr) continue;
					if (sr.querySelector(sel)) return true;
					stack.push(sr);
				}
			}
		} catch {}
		return false;
	})()`, string(selJSON))
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		var (
			ok  bool
			err error
		)
		if sess != nil {
			var ctxID int64
			ctxID, err = sess.ensureIsolatedWorld(ctx, cdp, sessionID, "", false)
			if err == nil {
				ok, err = evalBoolInContext(ctx, cdp, sessionID, ctxID, expr)
			}
		} else {
			ok, err = evalBool(ctx, cdp, sessionID, expr)
		}
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		t := time.NewTimer(150 * time.Millisecond)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
	return fmt.Errorf("selector %q did not appear within %s", selector, maxWait)
}

func waitForSPADOMQuiescenceInSession(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID string) error {
	js := `new Promise((resolve) => {
		try {
			const h = window.innerHeight || 800;
			window.scrollTo(0, h);
			setTimeout(() => { try { window.scrollTo(0, h * 2); } catch {} }, 80);
			setTimeout(() => { try { window.scrollTo(0, 0); } catch {} }, 160);
			const wordCount = () => ((document.body && document.body.innerText) || "").trim().split(/\s+/).filter(Boolean).length;
			const isPlaceholder = () => /^(loading|please wait|just a moment)\b/i.test(((document.body && document.body.innerText) || "").trim());
			let lastMut = Date.now();
			const start = lastMut;
			const obs = new MutationObserver(() => { lastMut = Date.now(); });
			if (document.documentElement) {
				obs.observe(document.documentElement, { childList: true, subtree: true, characterData: true });
			}
			const check = () => {
				const now = Date.now();
				const elapsed = now - start;
				const quiet = now - lastMut;
				const words = wordCount();
				if (elapsed >= 2400 || (words >= 45 && !isPlaceholder() && quiet >= 260 && elapsed >= 180) || (quiet >= 600 && elapsed >= 220)) {
					obs.disconnect();
					resolve(true);
					return;
				}
				setTimeout(check, 90);
			};
			setTimeout(check, 180);
		} catch {
			resolve(true);
		}
	})`
	var res struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	params := map[string]any{
		"expression":    js,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	if sess != nil {
		ctxID, err := sess.ensureIsolatedWorld(qctx, cdp, sessionID, "", false)
		if err != nil {
			return err
		}
		params["contextId"] = ctxID
	}
	return cdp.call(qctx, sessionID, "Runtime.evaluate", params, &res)
}

func readSessionDocumentHTML(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID string) (htmlStr, finalURL string, err error) {
	// Serialize full DOM including open Web Component shadowRoot trees while pruning computed-hidden <body> subtrees
	// (display:none, visibility:hidden, aria-hidden="true", hidden, and zero-opacity pointer-events:none overlays),
	// preserving <head>, JSON-LD / framework state <script> blocks, <details> disclosures, and challenge markers.
	expr := `(() => {
		const docElGetter = Object.getOwnPropertyDescriptor(Document.prototype, "documentElement")?.get;
		const root = docElGetter ? docElGetter.call(document) : document.documentElement;
		const locHref = String(window.location && window.location.href || "");
		if (!root) return JSON.stringify({ url: locHref, html: "" });
		const outerHTMLGetter = Object.getOwnPropertyDescriptor(Element.prototype, "outerHTML")?.get;
		const readOuterHTML = (el) => outerHTMLGetter ? outerHTMLGetter.call(el) : String(el.outerHTML || "");
		let html = "";
		try {
			const nodeTypeGetter = Object.getOwnPropertyDescriptor(Node.prototype, "nodeType")?.get;
			const nodeValueGetter = Object.getOwnPropertyDescriptor(Node.prototype, "nodeValue")?.get;
			const childNodesGetter = Object.getOwnPropertyDescriptor(Node.prototype, "childNodes")?.get;
			const cloneNodeFn = Node.prototype.cloneNode;
			const implGetter = Object.getOwnPropertyDescriptor(Document.prototype, "implementation")?.get;
			const createHTMLDocFn = typeof DOMImplementation !== "undefined" ? DOMImplementation.prototype.createHTMLDocument : null;
			const importNodeFn = Document.prototype.importNode;
			const createElFn = Document.prototype.createElement;
			const createTextFn = Document.prototype.createTextNode;
			const impl = implGetter ? implGetter.call(document) : document.implementation;
			const inertDoc = (impl && createHTMLDocFn) ? createHTMLDocFn.call(impl, "") : null;
			const cloneShallow = (el) => (inertDoc && importNodeFn) ? importNodeFn.call(inertDoc, el, false) : cloneNodeFn.call(el, false);
			const cloneDeep = (el) => (inertDoc && importNodeFn) ? importNodeFn.call(inertDoc, el, true) : cloneNodeFn.call(el, true);
			const makeEl = (t) => (inertDoc && createElFn) ? createElFn.call(inertDoc, t) : document.createElement(t);
			const makeText = (s) => (inertDoc && createTextFn) ? createTextFn.call(inertDoc, s) : document.createTextNode(s);
			const appendChildFn = Node.prototype.appendChild;
			const tagNameGetter = Object.getOwnPropertyDescriptor(Element.prototype, "tagName")?.get;
			const elIdGetter = Object.getOwnPropertyDescriptor(Element.prototype, "id")?.get;
			const elClassGetter = Object.getOwnPropertyDescriptor(Element.prototype, "className")?.get;
			const shadowRootGetter = Object.getOwnPropertyDescriptor(Element.prototype, "shadowRoot")?.get;
			const hasAttrFn = Element.prototype.hasAttribute;
			const getAttrFn = Element.prototype.getAttribute;
			const setAttrFn = Element.prototype.setAttribute;
			const removeAttrFn = Element.prototype.removeAttribute;
			const querySelectorFn = Element.prototype.querySelector;
			const htmlHiddenGetter = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "hidden")?.get;
			const htmlStyleGetter = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "style")?.get;
			const inputCheckedGetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "checked")?.get;
			const inputTypeGetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "type")?.get;
			const optionSelectedGetter = Object.getOwnPropertyDescriptor(HTMLOptionElement.prototype, "selected")?.get;
			const CHALLENGE_DESC_SEL = '[id*="challenge" i], [id*="turnstile" i], [id*="captcha" i], .cf-turnstile, .h-captcha, .g-recaptcha, .px-captcha, [class*="awswaf" i], [data-sitekey], [data-turnstile-callback], [src*="turnstile" i], [src*="captcha" i], [src*="hcaptcha" i], [src*="recaptcha" i], [src*="awswaf" i], [src*="_incapsula_resource" i], [src*="challenge-platform" i], [src*="perimeterx" i]';

			const hasChallengeSrc = (srcVal) => {
				if (!srcVal) return false;
				return (
					srcVal.includes("turnstile") ||
					srcVal.includes("captcha") ||
					srcVal.includes("hcaptcha") ||
					srcVal.includes("recaptcha") ||
					srcVal.includes("awswaf") ||
					srcVal.includes("_incapsula_resource") ||
					srcVal.includes("challenge-platform") ||
					srcVal.includes("perimeterx")
				);
			};

			const isChallengeOrHasChallengeDescendant = (el) => {
				const id = String(elIdGetter ? elIdGetter.call(el) : "").toLowerCase();
				const rawCls = elClassGetter ? elClassGetter.call(el) : "";
				const cls = typeof rawCls === "string" ? rawCls.toLowerCase() : "";
				if (id.includes("challenge") || id.includes("turnstile") || id.includes("captcha")) return true;
				if (cls.includes("cf-turnstile") || cls.includes("h-captcha") || cls.includes("g-recaptcha") || cls.includes("px-captcha") || cls.includes("awswaf")) return true;
				if (hasAttrFn.call(el, "data-sitekey") || hasAttrFn.call(el, "data-turnstile-callback")) return true;
				const ownSrc = String(getAttrFn.call(el, "src") || "").toLowerCase();
				if (hasChallengeSrc(ownSrc)) return true;
				try {
					if (querySelectorFn && querySelectorFn.call(el, CHALLENGE_DESC_SEL) !== null) return true;
				} catch {}
				return false;
			};
			const isHiddenBodySubtree = (el, tag, insideClosedDetails) => {
				if (tag === "script" || tag === "style" || tag === "noscript" || tag === "details" || tag === "summary") return false;
				let hiddenCandidate = false;
				if (el instanceof HTMLElement && htmlHiddenGetter && htmlHiddenGetter.call(el) === true) hiddenCandidate = true;
				else if (getAttrFn.call(el, "aria-hidden") === "true") hiddenCandidate = true;
				else if (el instanceof HTMLElement && htmlStyleGetter) {
					const st = htmlStyleGetter.call(el);
					if (st && (st.display === "none" || st.visibility === "hidden")) hiddenCandidate = true;
				}
				if (!hiddenCandidate && !insideClosedDetails && typeof window.getComputedStyle === "function") {
					const cs = window.getComputedStyle(el);
					if (cs) {
						if (cs.display === "none" || cs.visibility === "hidden") hiddenCandidate = true;
						else if (cs.opacity === "0" && cs.pointerEvents === "none" && (cs.position === "fixed" || cs.position === "absolute")) hiddenCandidate = true;
					}
				}
				if (!hiddenCandidate) return false;
				return !isChallengeOrHasChallengeDescendant(el);
			};
			let visited = 0;
			let truncated = false;
			const cloneClean = (node, inBody, insideClosedDetails) => {
				if (truncated) return null;
				if (++visited > 25000) { truncated = true; return null; }
				const nt = nodeTypeGetter ? nodeTypeGetter.call(node) : node.nodeType;
				if (nt === 3) {
					const nv = nodeValueGetter ? nodeValueGetter.call(node) : "";
					return makeText(nv || "");
				}
				if (nt !== 1) return null;
				const rawTag = tagNameGetter ? tagNameGetter.call(node) : "";
				const tag = String(rawTag || "").toLowerCase();
				if (!tag) return null;
				if (tag === "script" || tag === "style") return cloneDeep(node);
				const nowInBody = inBody || tag === "body";
				if (inBody && isHiddenBodySubtree(node, tag, insideClosedDetails)) return null;
				const copy = cloneShallow(node);
				if (tag === "input" && inputCheckedGetter) {
					const itype = String(inputTypeGetter ? inputTypeGetter.call(node) : (getAttrFn.call(node, "type") || "")).toLowerCase();
					if (itype === "checkbox" || itype === "radio") {
						if (inputCheckedGetter.call(node)) setAttrFn.call(copy, "checked", "");
						else removeAttrFn.call(copy, "checked");
					}
				} else if (tag === "option" && optionSelectedGetter) {
					if (optionSelectedGetter.call(node)) setAttrFn.call(copy, "selected", "");
					else removeAttrFn.call(copy, "selected");
				}
				let childClosedDetails = insideClosedDetails;
				if (tag === "details") {
					if (!hasAttrFn.call(node, "open")) childClosedDetails = true;
					setAttrFn.call(copy, "open", "");
				}
				const sr = shadowRootGetter ? shadowRootGetter.call(node) : null;
				if (sr) {
					const wrapper = makeEl("div");
					setAttrFn.call(wrapper, "data-shadow-root", "open");
					let srKids = childNodesGetter ? childNodesGetter.call(sr) : [];
					// LWC synthetic shadow (Salesforce Experience Cloud / Aura) returns a DocumentFragment-backed
					// SyntheticShadowRoot whose real DOM is empty: its children are exposed only through the root's own
					// childNodes accessor (the Node.prototype getter reads the empty native fragment). Fall back to it
					// when the prototype getter yields nothing; shadow roots are not form-clobberable.
					if (!srKids || srKids.length === 0) {
						try {
							const own = sr.childNodes;
							if (own && typeof own.length === "number" && own.length > 0) srKids = own;
						} catch {}
					}
					for (let i = 0; i < srKids.length; i++) {
						const c = cloneClean(srKids[i], nowInBody, childClosedDetails);
						if (c) appendChildFn.call(wrapper, c);
					}
					appendChildFn.call(copy, wrapper);
				}
				const kids = childNodesGetter ? childNodesGetter.call(node) : [];
				for (let i = 0; i < kids.length; i++) {
					const c = cloneClean(kids[i], nowInBody, childClosedDetails);
					if (c) appendChildFn.call(copy, c);
				}
				return copy;
			};
			const cloned = cloneClean(root, false, false);
			html = cloned ? readOuterHTML(cloned) : readOuterHTML(root);
		} catch {
			html = readOuterHTML(root);
		}
		if (html && html.length > 16777216) {
			return JSON.stringify({ url: locHref, html: "", oversized: html.length });
		}
		return JSON.stringify({ url: locHref, html });
	})()`
	raw, err := sess.evalHarnessString(ctx, cdp, sessionID, expr)
	if err != nil {
		return "", "", err
	}
	var payload struct {
		URL       string `json:"url"`
		HTML      string `json:"html"`
		Oversized int    `json:"oversized,omitempty"`
	}
	if uErr := json.Unmarshal([]byte(raw), &payload); uErr != nil {
		authURL := sess.authoritativeMainFrameURL(ctx, cdp)
		return raw, authURL, nil
	}
	resolvedURL := resolveAuthoritativeURL(sess.authoritativeMainFrameURL(ctx, cdp), payload.URL, sess.getCommittedDocURL())
	if payload.Oversized > 0 || len(payload.HTML) > maxRenderedDOMChars {
		return "", resolvedURL, fmt.Errorf("rendered DOM exceeds %d byte safety cap", maxRenderedDOMChars)
	}
	return payload.HTML, resolvedURL, nil
}

func (r *Renderer) validateFinalURL(ctx context.Context, sess *retainedSession, finalURL, initialURL string) error {
	trimmed := strings.TrimSpace(finalURL)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "chrome-error://") {
		return errors.New("browser navigation blocked or failed (chrome-error)")
	}
	if strings.EqualFold(trimmed, "about:blank") {
		if initialURL != "" {
			return errors.New("browser remained on about:blank after navigation")
		}
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid rendered final URL: %w", err)
	}
	if r.allow != nil {
		if err := r.allow(u); err != nil {
			return fmt.Errorf("rendered final URL blocked by SSRF policy (%s): %w", u.Redacted(), err)
		}
	}
	prevChecked := sess.getLastCheckedURL()
	if r.CheckRobots != nil && trimmed != initialURL && trimmed != prevChecked {
		if err := r.CheckRobots(ctx, u.String()); err != nil {
			return fmt.Errorf("rendered final URL disallowed by robots.txt: %w", err)
		}
		sess.setLastCheckedURL(u.String())
	}
	return nil
}

func (s *retainedSession) getCommittedDocURL() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.committedDocURL
}

func (s *retainedSession) authoritativeMainFrameURL(ctx context.Context, cdp *cdpConn) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	committed := s.committedDocURL
	sid := s.cdpSessionID
	s.mu.Unlock()
	if cdp != nil {
		ftCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var out struct {
			FrameTree struct {
				Frame struct {
					ID  string `json:"id"`
					URL string `json:"url"`
				} `json:"frame"`
			} `json:"frameTree"`
		}
		err := cdp.call(ftCtx, sid, "Page.getFrameTree", nil, &out)
		cancel()
		if err == nil {
			if fid := strings.TrimSpace(out.FrameTree.Frame.ID); fid != "" {
				s.mu.Lock()
				if s.mainFrameID == "" {
					s.mainFrameID = fid
				}
				s.mu.Unlock()
			}
			if u := strings.TrimSpace(out.FrameTree.Frame.URL); u != "" && (!strings.EqualFold(u, "about:blank") || committed == "") {
				return u
			}
		}
	}
	return committed
}

func resolveAuthoritativeURL(authURL, payloadURL, committedDocURL string) string {
	if authURL == "" || (strings.EqualFold(authURL, "about:blank") && payloadURL != "" && !strings.EqualFold(payloadURL, "about:blank") && committedDocURL == "") {
		return payloadURL
	}
	if payloadURL != "" && sameNavigationURL(payloadURL, authURL) {
		return payloadURL
	}
	return authURL
}

func (s *retainedSession) clearIsolatedWorldLocked(cdpSID, frameID string) {
	if s == nil || len(s.isolatedWorlds) == 0 {
		return
	}
	if cdpSID == "" && frameID == "" {
		clear(s.isolatedWorlds)
		return
	}
	for k := range s.isolatedWorlds {
		ksid, kfid, ok := strings.Cut(k, "|")
		if !ok {
			delete(s.isolatedWorlds, k)
			continue
		}
		if (cdpSID == "" || ksid == cdpSID) && (frameID == "" || kfid == frameID) {
			delete(s.isolatedWorlds, k)
		}
	}
}

func (s *retainedSession) ensureIsolatedWorld(ctx context.Context, cdp *cdpConn, sessionID, frameID string, forceNew bool) (int64, error) {
	if s == nil {
		return 0, errors.New("isolated world requires session")
	}
	if cdp == nil {
		return 0, errors.New("isolated world requires cdp connection")
	}
	s.mu.Lock()
	if frameID == "" && sessionID == s.cdpSessionID {
		frameID = s.mainFrameID
	}
	key := sessionID + "|" + frameID
	worldID := s.isolatedWorlds[key]
	s.mu.Unlock()
	if frameID == "" {
		ftCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var out struct {
			FrameTree struct {
				Frame struct {
					ID  string `json:"id"`
					URL string `json:"url"`
				} `json:"frame"`
			} `json:"frameTree"`
		}
		if cdp.call(ftCtx, sessionID, "Page.getFrameTree", nil, &out) == nil {
			if fid := strings.TrimSpace(out.FrameTree.Frame.ID); fid != "" {
				frameID = fid
				key = sessionID + "|" + frameID
				s.mu.Lock()
				if sessionID == s.cdpSessionID && s.mainFrameID == "" {
					s.mainFrameID = fid
				}
				if sessionID == s.cdpSessionID && s.committedDocURL == "" && out.FrameTree.Frame.URL != "" {
					s.committedDocURL = stripURLFragment(out.FrameTree.Frame.URL)
				}
				worldID = s.isolatedWorlds[key]
				s.mu.Unlock()
			}
		}
		cancel()
	}
	if !forceNew && worldID > 0 && frameID != "" {
		return worldID, nil
	}
	if frameID == "" {
		return 0, errors.New("cannot create isolated world without frameId")
	}
	wCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wOut struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	if err := cdp.call(wCtx, sessionID, "Page.createIsolatedWorld", map[string]any{
		"frameId":   frameID,
		"worldName": "edgefetch_dom",
	}, &wOut); err != nil {
		return 0, fmt.Errorf("create isolated world: %w", err)
	}
	if wOut.ExecutionContextID <= 0 {
		return 0, errors.New("create isolated world returned empty executionContextId")
	}
	s.mu.Lock()
	if s.isolatedWorlds == nil {
		s.isolatedWorlds = make(map[string]int64)
	}
	s.isolatedWorlds[key] = wOut.ExecutionContextID
	s.mu.Unlock()
	return wOut.ExecutionContextID, nil
}

func (s *retainedSession) evalHarnessString(ctx context.Context, cdp *cdpConn, sessionID, expr string) (string, error) {
	if s == nil || cdp == nil {
		return evalStringInContext(ctx, cdp, sessionID, 0, expr)
	}
	ctxID, err := s.ensureIsolatedWorld(ctx, cdp, sessionID, "", false)
	if err != nil {
		return "", err
	}
	raw, err := evalStringInContext(ctx, cdp, sessionID, ctxID, expr)
	if err != nil && (strings.Contains(err.Error(), "Cannot find context") || strings.Contains(err.Error(), "Execution context")) {
		ctxID, wErr := s.ensureIsolatedWorld(ctx, cdp, sessionID, "", true)
		if wErr != nil {
			return "", wErr
		}
		return evalStringInContext(ctx, cdp, sessionID, ctxID, expr)
	}
	return raw, err
}

func evalString(ctx context.Context, cdp *cdpConn, sessionID, expr string) (string, error) {
	return evalStringInContext(ctx, cdp, sessionID, 0, expr)
}

func evalStringInContext(ctx context.Context, cdp *cdpConn, sessionID string, contextID int64, expr string) (string, error) {
	var res struct {
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	params := map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	if contextID > 0 {
		params["contextId"] = contextID
	}
	if err := cdp.call(ctx, sessionID, "Runtime.evaluate", params, &res); err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", errors.New("js exception: " + res.ExceptionDetails.Text)
	}
	if s, ok := res.Result.Value.(string); ok {
		return s, nil
	}
	b, _ := json.Marshal(res.Result.Value)
	return string(b), nil
}

func evalBool(ctx context.Context, cdp *cdpConn, sessionID, expr string) (bool, error) {
	return evalBoolInContext(ctx, cdp, sessionID, 0, expr)
}

func evalBoolInContext(ctx context.Context, cdp *cdpConn, sessionID string, contextID int64, expr string) (bool, error) {
	var res struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	params := map[string]any{
		"expression":    expr,
		"returnByValue": true,
	}
	if contextID > 0 {
		params["contextId"] = contextID
	}
	if err := cdp.call(ctx, sessionID, "Runtime.evaluate", params, &res); err != nil {
		return false, err
	}
	return res.Result.Value, nil
}
