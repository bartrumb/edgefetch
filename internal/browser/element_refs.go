package browser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ErrStaleRef is returned when an action names a `ref` that the current page no longer backs (navigation, frame
// reload, detached node, or a newer `observe`). It is recoverable: the caller should run `observe` again.
var ErrStaleRef = errors.New("stale_ref: call observe again")

// errNoTarget means the action named neither a selector nor a ref.
var errNoTarget = errors.New("requires selector or ref")

const actionObjectGroup = "ef-action"

// elementRef pins one `observe` number to a DOM node for the lifetime of its document.
type elementRef struct {
	backendNodeID       int64
	frameID             string
	cdpSessionID        string // non-empty for cross-origin OOPIF targets attached via Target.setAutoAttach
	iframeBackendNodeID int64  // hosting <iframe> backendNodeId in parent session when cdpSessionID != ""
}

type resolvedActionTarget struct {
	objectID            string
	cdpSessionID        string
	iframeBackendNodeID int64
	legacy              bool
}

func (s *retainedSession) dropElementRefsForFrameLocked(frameID string) {
	for k, v := range s.elementRefs {
		if v.frameID == frameID {
			delete(s.elementRefs, k)
		}
	}
}

func (s *retainedSession) dropElementRefsForCDPSessionLocked(cdpSID string) {
	if cdpSID == "" {
		return
	}
	for k, v := range s.elementRefs {
		if v.cdpSessionID == cdpSID {
			delete(s.elementRefs, k)
		}
	}
}

func (s *retainedSession) setElementRefs(refs map[int]elementRef) {
	s.mu.Lock()
	s.elementRefs = refs
	s.elementRefsEpoch++
	s.mu.Unlock()
}

func (s *retainedSession) lookupElementRef(ref int) (elementRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.elementRefsEpoch == 0 {
		return elementRef{}, fmt.Errorf("ref %d: no observe has run in this session: %w", ref, ErrStaleRef)
	}
	er, ok := s.elementRefs[ref]
	if !ok || er.backendNodeID == 0 {
		return elementRef{}, fmt.Errorf("ref %d: %w", ref, ErrStaleRef)
	}
	return er, nil
}

func releaseActionObjects(ctx context.Context, cdp *cdpConn, sessionID string) {
	if sessionID == "" {
		return
	}
	_ = cdp.call(ctx, sessionID, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": actionObjectGroup}, nil)
}

// resolveActionTarget returns a Runtime objectId and target CDP session for the action's target. For `ref` targets any
// failure is reported as ErrStaleRef (never a fallback to another element). For selector targets, legacy=true means the
// CDP DOM path was unavailable and the caller should use its Runtime.evaluate JS path instead.
func resolveActionTarget(ctx context.Context, cdp *cdpConn, sess *retainedSession, act InteractAction) (resolvedActionTarget, error) {
	sid := sess.cdpSessionID
	if act.Ref > 0 {
		er, lErr := sess.lookupElementRef(act.Ref)
		if lErr != nil {
			return resolvedActionTarget{}, lErr
		}
		targetSID := sid
		if er.cdpSessionID != "" {
			targetSID = er.cdpSessionID
		}
		var res struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		resolveParams := map[string]any{"backendNodeId": er.backendNodeID, "objectGroup": actionObjectGroup}
		if ctxID, wErr := sess.ensureIsolatedWorld(ctx, cdp, targetSID, er.frameID, false); wErr != nil {
			return resolvedActionTarget{}, wErr
		} else if ctxID > 0 {
			resolveParams["executionContextId"] = ctxID
		}
		if rErr := cdp.call(ctx, targetSID, "DOM.resolveNode", resolveParams, &res); rErr != nil || res.Object.ObjectID == "" {
			if ctx.Err() != nil {
				return resolvedActionTarget{}, ctx.Err()
			}
			return resolvedActionTarget{}, fmt.Errorf("ref %d: %w", act.Ref, ErrStaleRef)
		}
		conn, cErr := callObjectFunction(ctx, cdp, targetSID, res.Object.ObjectID, `function() { return this.isConnected === true; }`)
		if cErr != nil || conn != true {
			if ctx.Err() != nil {
				return resolvedActionTarget{}, ctx.Err()
			}
			return resolvedActionTarget{}, fmt.Errorf("ref %d: %w", act.Ref, ErrStaleRef)
		}
		return resolvedActionTarget{
			objectID:            res.Object.ObjectID,
			cdpSessionID:        targetSID,
			iframeBackendNodeID: er.iframeBackendNodeID,
		}, nil
	}
	sel := strings.TrimSpace(act.Selector)
	if sel == "" {
		kind := strings.ToLower(strings.TrimSpace(act.Type))
		wantText := strings.TrimSpace(act.Text)
		if (kind == "click" || kind == "hover") && wantText != "" {
			return resolveActionTargetByText(ctx, cdp, sess, sid, wantText)
		}
		return resolvedActionTarget{}, errNoTarget
	}
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := cdp.call(ctx, sid, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil || doc.Root.NodeID == 0 {
		return resolvedActionTarget{cdpSessionID: sid, legacy: true}, ctx.Err()
	}
	var q struct {
		NodeID int64 `json:"nodeId"`
	}
	if err := cdp.call(ctx, sid, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": act.Selector}, &q); err != nil {
		return resolvedActionTarget{cdpSessionID: sid, legacy: true}, ctx.Err()
	}
	if q.NodeID == 0 {
		return resolvedActionTarget{}, errors.New("selector_not_found")
	}
	var res struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	resolveParams := map[string]any{"nodeId": q.NodeID, "objectGroup": actionObjectGroup}
	if ctxID, wErr := sess.ensureIsolatedWorld(ctx, cdp, sid, "", false); wErr != nil {
		return resolvedActionTarget{}, wErr
	} else if ctxID > 0 {
		resolveParams["executionContextId"] = ctxID
	}
	if err := cdp.call(ctx, sid, "DOM.resolveNode", resolveParams, &res); err != nil || res.Object.ObjectID == "" {
		return resolvedActionTarget{cdpSessionID: sid, legacy: true}, ctx.Err()
	}
	return resolvedActionTarget{objectID: res.Object.ObjectID, cdpSessionID: sid}, nil
}

// callObjectFunction runs fn with `this` bound to objectID and returns the by-value result.
func callObjectFunction(ctx context.Context, cdp *cdpConn, sessionID, objectID, fn string, args ...any) (any, error) {
	callArgs := make([]map[string]any, 0, len(args))
	for _, a := range args {
		callArgs = append(callArgs, map[string]any{"value": a})
	}
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	params := map[string]any{
		"objectId":            objectID,
		"functionDeclaration": fn,
		"returnByValue":       true,
		"awaitPromise":        true,
	}
	if len(callArgs) > 0 {
		params["arguments"] = callArgs
	}
	if err := cdp.call(ctx, sessionID, "Runtime.callFunctionOn", params, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		return nil, errors.New("js exception: " + res.ExceptionDetails.Text)
	}
	return res.Result.Value, nil
}

// hitTestFn reports whether the topmost element at viewport point (x, y) is this element (or a descendant / label).
// For same-origin child iframes (where DOM.getContentQuads reports root-viewport coordinates), it walks the parent
// frameElement chain from window.top down, verifying each enclosing <iframe> is unoccluded in its parent document and
// translating (x, y) into the target frame's local viewport coordinates. For cross-origin OOPIFs, trustedMouseAt
// verifies the parent <iframe> in the root session and passes frame-local (x - frameX, y - frameY) directly.
const hitTestFn = `function(x, y) {
	let lx = x, ly = y;
	try {
		const win = this.ownerDocument && this.ownerDocument.defaultView;
		if (win && win !== win.top) {
			const chain = [];
			let cur = win;
			while (cur && cur !== cur.top && cur.frameElement) {
				chain.push(cur.frameElement);
				cur = cur.parent;
			}
			if (cur === cur.top) {
				for (let i = chain.length - 1; i >= 0; i--) {
					const fe = chain[i];
					const fDoc = fe.ownerDocument;
					const fHit = fDoc.elementFromPoint(lx, ly);
					if (!fHit || (fHit !== fe && !fe.contains(fHit))) return "occluded";
					const fr = fe.getBoundingClientRect();
					const cs = fDoc.defaultView ? fDoc.defaultView.getComputedStyle(fe) : null;
					const bl = cs ? (parseFloat(cs.borderLeftWidth) || 0) : 0;
					const bt = cs ? (parseFloat(cs.borderTopWidth) || 0) : 0;
					const pl = cs ? (parseFloat(cs.paddingLeft) || 0) : 0;
					const pt = cs ? (parseFloat(cs.paddingTop) || 0) : 0;
					lx -= fr.left + bl + pl;
					ly -= fr.top + bt + pt;
				}
			}
		}
	} catch (_) {
		// Cross-origin OOPIF realm: caller already checked parent iframe in root session and passed frame-local coords.
	}
	const root = this.getRootNode ? this.getRootNode() : document;
	const doc = (root && typeof root.elementFromPoint === "function") ? root : document;
	const hit = doc.elementFromPoint(lx, ly);
	if (!hit) return "occluded";
	if (hit === this || this.contains(hit)) return "hit";
	if (this.labels) { for (const l of this.labels) { if (l === hit || l.contains(hit)) return "hit"; } }
	return "occluded";
}`

const localRectFn = `function() {
	const r = this.getBoundingClientRect();
	return [r.left, r.top, r.width, r.height];
}`

func iframeContentBoxInMainViewport(ctx context.Context, cdp *cdpConn, parentSID string, iframeBackendNodeID int64) (x, y, w, h float64, ok bool) {
	_ = cdp.call(ctx, parentSID, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": iframeBackendNodeID}, nil)
	var bm struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := cdp.call(ctx, parentSID, "DOM.getBoxModel", map[string]any{"backendNodeId": iframeBackendNodeID}, &bm); err == nil && len(bm.Model.Content) >= 8 {
		q := bm.Model.Content
		minX, maxX := math.Min(math.Min(q[0], q[2]), math.Min(q[4], q[6])), math.Max(math.Max(q[0], q[2]), math.Max(q[4], q[6]))
		minY, maxY := math.Min(math.Min(q[1], q[3]), math.Min(q[5], q[7])), math.Max(math.Max(q[1], q[3]), math.Max(q[5], q[7]))
		if maxX-minX >= 1 && maxY-minY >= 1 {
			return minX, minY, maxX - minX, maxY - minY, true
		}
	}
	var qr struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := cdp.call(ctx, parentSID, "DOM.getContentQuads", map[string]any{"backendNodeId": iframeBackendNodeID}, &qr); err == nil && len(qr.Quads) > 0 && len(qr.Quads[0]) >= 8 {
		q := qr.Quads[0]
		minX, maxX := math.Min(math.Min(q[0], q[2]), math.Min(q[4], q[6])), math.Max(math.Max(q[0], q[2]), math.Max(q[4], q[6]))
		minY, maxY := math.Min(math.Min(q[1], q[3]), math.Min(q[5], q[7])), math.Max(math.Max(q[1], q[3]), math.Max(q[5], q[7]))
		if maxX-minX >= 1 && maxY-minY >= 1 {
			return minX, minY, maxX - minX, maxY - minY, true
		}
	}
	return 0, 0, 0, 0, false
}

// elementClickPoint scrolls the element into view and returns the centre of its first visible content quad in
// main-frame viewport coordinates (plus the child iframe's main-viewport origin when targeting an OOPIF), clipped to the viewport.
func elementClickPoint(ctx context.Context, cdp *cdpConn, sess *retainedSession, target resolvedActionTarget) (x, y, frameX, frameY float64, ok bool) {
	targetSID := target.cdpSessionID
	if targetSID == "" {
		targetSID = sess.cdpSessionID
	}
	sess.mu.Lock()
	vpW, vpH := float64(sess.viewportWidth), float64(sess.viewportHeight)
	sess.mu.Unlock()
	if vpW <= 0 {
		vpW = 1366
	}
	if vpH <= 0 {
		vpH = 900
	}

	if target.iframeBackendNodeID > 0 && targetSID != sess.cdpSessionID {
		ix, iy, iw, ih, iOK := iframeContentBoxInMainViewport(ctx, cdp, sess.cdpSessionID, target.iframeBackendNodeID)
		if !iOK {
			return 0, 0, 0, 0, false
		}
		_ = cdp.call(ctx, targetSID, "DOM.scrollIntoViewIfNeeded", map[string]any{"objectId": target.objectID}, nil)
		rawRect, rErr := callObjectFunction(ctx, cdp, targetSID, target.objectID, localRectFn)
		arr, okArr := rawRect.([]any)
		if rErr != nil || !okArr || len(arr) < 4 {
			return 0, 0, 0, 0, false
		}
		numAt := func(idx int) float64 {
			if f, ok := arr[idx].(float64); ok {
				return f
			}
			return 0
		}
		lx, ly, lw, lh := numAt(0), numAt(1), numAt(2), numAt(3)
		if lw < 1 || lh < 1 {
			return 0, 0, 0, 0, false
		}
		cl0, ct0 := math.Max(lx, 0), math.Max(ly, 0)
		cl1, ct1 := math.Min(lx+lw, iw), math.Min(ly+lh, ih)
		if cl1-cl0 < 1 || ct1-ct0 < 1 {
			return 0, 0, 0, 0, false
		}
		l := math.Max(ix+cl0, 0)
		t := math.Max(iy+ct0, 0)
		r := math.Min(ix+cl1, vpW)
		b := math.Min(iy+ct1, vpH)
		if r-l < 1 || b-t < 1 {
			return 0, 0, 0, 0, false
		}
		return (l + r) / 2, (t + b) / 2, ix, iy, true
	}

	if err := cdp.call(ctx, targetSID, "DOM.scrollIntoViewIfNeeded", map[string]any{"objectId": target.objectID}, nil); err != nil {
		return 0, 0, 0, 0, false
	}
	var qr struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := cdp.call(ctx, targetSID, "DOM.getContentQuads", map[string]any{"objectId": target.objectID}, &qr); err != nil {
		return 0, 0, 0, 0, false
	}
	for _, q := range qr.Quads {
		if len(q) != 8 {
			continue
		}
		area := 0.0
		minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for i := 0; i < 4; i++ {
			px, py := q[2*i], q[2*i+1]
			nx, ny := q[(2*i+2)%8], q[(2*i+3)%8]
			area += px*ny - nx*py
			minX, maxX = math.Min(minX, px), math.Max(maxX, px)
			minY, maxY = math.Min(minY, py), math.Max(maxY, py)
		}
		if math.Abs(area)/2 < 1 {
			continue
		}
		cx, cy := (q[0]+q[2]+q[4]+q[6])/4, (q[1]+q[3]+q[5]+q[7])/4
		// Clip to the viewport when the element is larger than it.
		l, t, r, b := math.Max(minX, 0), math.Max(minY, 0), math.Min(maxX, vpW), math.Min(maxY, vpH)
		if r-l < 1 || b-t < 1 {
			continue
		}
		if cx < l || cx > r || cy < t || cy > b {
			cx, cy = (l+r)/2, (t+b)/2
		}
		return cx, cy, 0, 0, true
	}
	return 0, 0, 0, 0, false
}

// trustedMouseAt moves the pointer over the element and, when click is true, presses/releases the left button there.
// Input.dispatchMouseEvent always targets the root page session (sess.cdpSessionID), which Chromium routes into any
// cross-origin OOPIF at (x, y) as a genuine trusted event.
func trustedMouseAt(ctx context.Context, cdp *cdpConn, sess *retainedSession, target resolvedActionTarget, click bool) (bool, error) {
	x, y, frameX, frameY, ok := elementClickPoint(ctx, cdp, sess, target)
	if !ok {
		return false, ctx.Err()
	}
	evalSID := target.cdpSessionID
	if evalSID == "" {
		evalSID = sess.cdpSessionID
	}
	if target.iframeBackendNodeID > 0 && evalSID != sess.cdpSessionID {
		// Verify the iframe itself is NOT occluded in the root document (prevents clickjacking via parent overlay),
		// AND verify the target element is topmost at frame-local coordinates (x - frameX, y - frameY).
		var iframeResolved struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		iframeResolveParams := map[string]any{
			"backendNodeId": target.iframeBackendNodeID,
			"objectGroup":   actionObjectGroup,
		}
		if ctxID, wErr := sess.ensureIsolatedWorld(ctx, cdp, sess.cdpSessionID, "", false); wErr != nil {
			return false, wErr
		} else if ctxID > 0 {
			iframeResolveParams["executionContextId"] = ctxID
		}
		if err := cdp.call(ctx, sess.cdpSessionID, "DOM.resolveNode", iframeResolveParams, &iframeResolved); err != nil || iframeResolved.Object.ObjectID == "" {
			return false, ctx.Err()
		}
		iframeHit, ihErr := callObjectFunction(ctx, cdp, sess.cdpSessionID, iframeResolved.Object.ObjectID, hitTestFn, x, y)
		if ihErr != nil || iframeHit != "hit" {
			return false, ctx.Err()
		}
		childHit, chErr := callObjectFunction(ctx, cdp, evalSID, target.objectID, hitTestFn, x-frameX, y-frameY)
		if chErr != nil || childHit != "hit" {
			return false, ctx.Err()
		}
	} else {
		hit, err := callObjectFunction(ctx, cdp, evalSID, target.objectID, hitTestFn, x, y)
		if err != nil || hit != "hit" {
			return false, ctx.Err()
		}
	}
	sid := sess.cdpSessionID
	if err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y, "button": "none"}, nil); err != nil {
		return false, ctx.Err()
	}
	if !click {
		return true, nil
	}
	if err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1}, nil); err != nil {
		return false, ctx.Err()
	}
	if err := cdp.call(ctx, sid, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "buttons": 0, "clickCount": 1}, nil); err != nil {
		// The button is already down: do not fall back to a second (synthetic) click.
		return true, fmt.Errorf("dispatch mouseReleased: %w", err)
	}
	return true, nil
}

const syntheticClickFn = `function() { this.scrollIntoView({ block: "center" }); this.click(); return "ok"; }`

const syntheticHoverFn = `function() {
	this.scrollIntoView({ block: "center" });
	const r = this.getBoundingClientRect();
	const init = { bubbles: true, cancelable: true, view: window, clientX: r.left + r.width / 2, clientY: r.top + r.height / 2 };
	this.dispatchEvent(new MouseEvent("mouseover", init));
	this.dispatchEvent(new MouseEvent("mouseenter", Object.assign({}, init, { bubbles: false })));
	this.dispatchEvent(new MouseEvent("mousemove", init));
	return "ok";
}`

const fillObjectFn = `function(val) {
	this.focus();
	const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(this), "value")?.set;
	if (setter) setter.call(this, val); else this.value = val;
	if (this.tagName === "SELECT" && this.options) {
		for (const o of this.options) o.toggleAttribute("selected", o.selected);
	}
	this.dispatchEvent(new Event("input", { bubbles: true }));
	this.dispatchEvent(new Event("change", { bubbles: true }));
	return "ok";
}`

// pointerOnObject performs a trusted click/hover on target, falling back to the synthetic DOM path on target.cdpSessionID.
func pointerOnObject(ctx context.Context, cdp *cdpConn, sess *retainedSession, target resolvedActionTarget, click bool) (string, error) {
	dispatched, err := trustedMouseAt(ctx, cdp, sess, target, click)
	if err != nil {
		return "", err
	}
	if dispatched {
		return "trusted", nil
	}
	fn := syntheticHoverFn
	if click {
		fn = syntheticClickFn
	}
	evalSID := target.cdpSessionID
	if evalSID == "" {
		evalSID = sess.cdpSessionID
	}
	if _, err := callObjectFunction(ctx, cdp, evalSID, target.objectID, fn); err != nil {
		return "", err
	}
	return "synthetic", nil
}

func targetLabel(act InteractAction) string {
	if act.Ref > 0 {
		return fmt.Sprintf("ref %d", act.Ref)
	}
	if strings.TrimSpace(act.Selector) == "" && strings.TrimSpace(act.Text) != "" {
		return fmt.Sprintf("text %q", strings.TrimSpace(act.Text))
	}
	return act.Selector
}

// resolveActionTargetByText finds the first visible interactive element matching wantText
// (exact case-insensitive match first, then shortest normalized substring match).
func resolveActionTargetByText(ctx context.Context, cdp *cdpConn, sess *retainedSession, sid, wantText string) (resolvedActionTarget, error) {
	const findByTextExpr = `((needle) => {
		const norm = (s) => String(s || "").replace(/\s+/g, " ").trim().toLowerCase();
		const target = norm(needle);
		if (!target) return null;
		const isVisible = (el) => {
			if (!el || !el.getBoundingClientRect) return false;
			const cs = window.getComputedStyle ? window.getComputedStyle(el) : null;
			if (cs && (cs.display === "none" || cs.visibility === "hidden" || cs.pointerEvents === "none")) return false;
			const rects = el.getClientRects ? el.getClientRects() : [];
			for (const r of rects) {
				if (r.width > 0 || r.height > 0) return true;
			}
			return el.offsetWidth > 0 || el.offsetHeight > 0;
		};
		const selector = 'a[href],button,summary,input[type="submit"],input[type="button"],input[type="reset"],[role="button"],[role="link"],[role="tab"],[role="menuitem"],[onclick]';
		const els = document.querySelectorAll ? document.querySelectorAll(selector) : [];
		let bestPartial = null;
		let bestPartialLen = Infinity;
		for (const el of els) {
			if (!isVisible(el)) continue;
			const labels = [
				el.innerText,
				el.textContent,
				el.getAttribute ? el.getAttribute("aria-label") : "",
				el.getAttribute ? el.getAttribute("title") : "",
				el.tagName === "INPUT" ? el.value : ""
			];
			for (const raw of labels) {
				const txt = norm(raw);
				if (!txt) continue;
				if (txt === target) return el;
				if (txt.includes(target) && txt.length < bestPartialLen) {
					bestPartial = el;
					bestPartialLen = txt.length;
				}
			}
		}
		return bestPartial;
	})(%s)`
	var evalRes struct {
		Result struct {
			Type     string `json:"type"`
			Subtype  string `json:"subtype"`
			ObjectID string `json:"objectId"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	evalParams := map[string]any{
		"expression":    fmt.Sprintf(findByTextExpr, jsString(wantText)),
		"objectGroup":   actionObjectGroup,
		"returnByValue": false,
		"awaitPromise":  false,
	}
	if sess != nil {
		ctxID, wErr := sess.ensureIsolatedWorld(ctx, cdp, sid, "", false)
		if wErr != nil {
			return resolvedActionTarget{}, wErr
		}
		evalParams["contextId"] = ctxID
	}
	if err := cdp.call(ctx, sid, "Runtime.evaluate", evalParams, &evalRes); err != nil {
		return resolvedActionTarget{}, err
	}
	if evalRes.ExceptionDetails != nil {
		return resolvedActionTarget{}, errors.New("js exception: " + evalRes.ExceptionDetails.Text)
	}
	if evalRes.Result.ObjectID == "" || evalRes.Result.Subtype == "null" {
		return resolvedActionTarget{}, errors.New("text_not_found")
	}
	return resolvedActionTarget{objectID: evalRes.Result.ObjectID, cdpSessionID: sid}, nil
}
