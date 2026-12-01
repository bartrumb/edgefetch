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
	backendNodeID int64
	frameID       string
}

func (s *retainedSession) dropElementRefsForFrameLocked(frameID string) {
	for k, v := range s.elementRefs {
		if v.frameID == frameID {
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
	_ = cdp.call(ctx, sessionID, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": actionObjectGroup}, nil)
}

// resolveActionObject returns a Runtime objectId for the action's target. For `ref` targets any failure is reported as
// ErrStaleRef (never a fallback to another element). For selector targets, legacy=true means the CDP DOM path was
// unavailable and the caller should use its Runtime.evaluate JS path instead.
func resolveActionObject(ctx context.Context, cdp *cdpConn, sess *retainedSession, act InteractAction) (objectID string, legacy bool, err error) {
	sid := sess.cdpSessionID
	if act.Ref > 0 {
		er, lErr := sess.lookupElementRef(act.Ref)
		if lErr != nil {
			return "", false, lErr
		}
		var res struct {
			Object struct {
				ObjectID string `json:"objectId"`
			} `json:"object"`
		}
		if rErr := cdp.call(ctx, sid, "DOM.resolveNode", map[string]any{"backendNodeId": er.backendNodeID, "objectGroup": actionObjectGroup}, &res); rErr != nil || res.Object.ObjectID == "" {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			return "", false, fmt.Errorf("ref %d: %w", act.Ref, ErrStaleRef)
		}
		conn, cErr := callObjectFunction(ctx, cdp, sid, res.Object.ObjectID, `function() { return this.isConnected === true; }`)
		if cErr != nil || conn != true {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			return "", false, fmt.Errorf("ref %d: %w", act.Ref, ErrStaleRef)
		}
		return res.Object.ObjectID, false, nil
	}
	sel := strings.TrimSpace(act.Selector)
	if sel == "" {
		return "", false, errNoTarget
	}
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := cdp.call(ctx, sid, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil || doc.Root.NodeID == 0 {
		return "", true, ctx.Err()
	}
	var q struct {
		NodeID int64 `json:"nodeId"`
	}
	if err := cdp.call(ctx, sid, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": act.Selector}, &q); err != nil {
		return "", true, ctx.Err()
	}
	if q.NodeID == 0 {
		return "", false, errors.New("selector_not_found")
	}
	var res struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := cdp.call(ctx, sid, "DOM.resolveNode", map[string]any{"nodeId": q.NodeID, "objectGroup": actionObjectGroup}, &res); err != nil || res.Object.ObjectID == "" {
		return "", true, ctx.Err()
	}
	return res.Object.ObjectID, false, nil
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
// Elements inside child frames are reported as "frame" because their realm cannot see root-frame coordinates.
const hitTestFn = `function(x, y) {
	if (window.top !== window) return "frame";
	const root = this.getRootNode ? this.getRootNode() : document;
	const doc = (root && typeof root.elementFromPoint === "function") ? root : document;
	const hit = doc.elementFromPoint(x, y);
	if (!hit) return "occluded";
	if (hit === this || this.contains(hit)) return "hit";
	if (this.labels) { for (const l of this.labels) { if (l === hit || l.contains(hit)) return "hit"; } }
	return "occluded";
}`

// elementClickPoint scrolls the element into view and returns the centre of its first visible content quad, clipped
// to the viewport. ok=false means no usable quad (hidden, zero-size, off-screen) or a CDP error.
func elementClickPoint(ctx context.Context, cdp *cdpConn, sess *retainedSession, objectID string) (x, y float64, ok bool) {
	sid := sess.cdpSessionID
	if err := cdp.call(ctx, sid, "DOM.scrollIntoViewIfNeeded", map[string]any{"objectId": objectID}, nil); err != nil {
		return 0, 0, false
	}
	var qr struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := cdp.call(ctx, sid, "DOM.getContentQuads", map[string]any{"objectId": objectID}, &qr); err != nil {
		return 0, 0, false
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
		return cx, cy, true
	}
	return 0, 0, false
}

// trustedMouseAt moves the pointer over the element and, when click is true, presses/releases the left button there.
// It returns dispatched=false (with nil error) when the caller should fall back to a synthetic DOM event.
func trustedMouseAt(ctx context.Context, cdp *cdpConn, sess *retainedSession, objectID string, click bool) (bool, error) {
	x, y, ok := elementClickPoint(ctx, cdp, sess, objectID)
	if !ok {
		return false, ctx.Err()
	}
	hit, err := callObjectFunction(ctx, cdp, sess.cdpSessionID, objectID, hitTestFn, x, y)
	if err != nil || (hit != "hit" && hit != "frame") {
		return false, ctx.Err()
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
	this.dispatchEvent(new Event("input", { bubbles: true }));
	this.dispatchEvent(new Event("change", { bubbles: true }));
	return "ok";
}`

// pointerOnObject performs a trusted click/hover on objectID, falling back to the synthetic DOM path.
func pointerOnObject(ctx context.Context, cdp *cdpConn, sess *retainedSession, objectID string, click bool) (string, error) {
	dispatched, err := trustedMouseAt(ctx, cdp, sess, objectID, click)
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
	if _, err := callObjectFunction(ctx, cdp, sess.cdpSessionID, objectID, fn); err != nil {
		return "", err
	}
	return "synthetic", nil
}

func targetLabel(act InteractAction) string {
	if act.Ref > 0 {
		return fmt.Sprintf("ref %d", act.Ref)
	}
	return act.Selector
}
