package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

func appendBoundedActionScrape(dst *[]ActionScrapeSnapshot, snap ActionScrapeSnapshot) {
	if dst == nil || len(*dst) >= MaxActionScrapes || len(snap.HTML) > MaxTotalActionScrapesBytes {
		return
	}
	totalBytes := 0
	for _, existing := range *dst {
		totalBytes += len(existing.HTML) + len(existing.URL)
	}
	if totalBytes+len(snap.HTML)+len(snap.URL) > MaxTotalActionScrapesBytes {
		return
	}
	*dst = append(*dst, snap)
}

func encodedActionJSReturnBytes(ret ActionJSReturn) int {
	b, err := json.Marshal(ret)
	if err != nil {
		return MaxSingleActionJSReturnBytes + 1
	}
	return len(b)
}

func appendBoundedActionJSReturn(dst *[]ActionJSReturn, ret ActionJSReturn) bool {
	if dst == nil {
		return false
	}
	retBytes := encodedActionJSReturnBytes(ret)
	if retBytes > MaxSingleActionJSReturnBytes {
		return false
	}
	totalBytes := 0
	for _, existing := range *dst {
		totalBytes += encodedActionJSReturnBytes(existing)
	}
	if totalBytes+retBytes > MaxTotalActionJSReturnBytes {
		return false
	}
	*dst = append(*dst, ret)
	return true
}

// InteractAction describes a single deterministic browser interaction step (`firecrawl_interact` & `/scrape` inline `actions` parity).
type InteractAction struct {
	Type         string `json:"type"`                   // "click", "fill", "type", "write", "press", "wait", "scroll", "select", "hover", "observe", "navigate", "screenshot", "scrape", "executeJavascript", "pdf"
	Selector     string `json:"selector,omitempty"`     // CSS selector for click/fill/type/select/scroll/wait/hover
	Ref          int    `json:"ref,omitempty"`          // Element number from the last `observe` (alternative to Selector for click/fill/type/select/write/press/hover/scroll)
	All          bool   `json:"all,omitempty"`          // Click every element matching Selector when true
	Value        string `json:"value,omitempty"`        // Input value for fill/type/select/write
	Text         string `json:"text,omitempty"`         // Alias for Value on write/type
	Key          string `json:"key,omitempty"`          // Key name for press (e.g. "Enter", "Tab", "Escape")
	Direction    string `json:"direction,omitempty"`    // "down" (default) or "up" for scroll
	Script       string `json:"script,omitempty"`       // JS snippet for executeJavascript
	FullPage     bool   `json:"fullPage,omitempty"`     // Full-page capture for screenshot action
	Screenshot   bool   `json:"screenshot,omitempty"`   // Capture annotated JPEG screenshot on `observe` action
	URL          string `json:"url,omitempty"`          // HTTPS target for navigate
	WaitMs       int    `json:"waitMs,omitempty"`       // Milliseconds to pause after or during "wait"
	Milliseconds int    `json:"milliseconds,omitempty"` // Firecrawl alias for WaitMs
}

// ActionScrapeSnapshot records a mid-sequence DOM snapshot captured by a `{ "type": "scrape" }` action.
type ActionScrapeSnapshot struct {
	URL  string `json:"url"`
	HTML string `json:"html"`
}

// ActionJSReturn records the return value of an `{ "type": "executeJavascript" }` action.
type ActionJSReturn struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// ActionResult records per-step outcome diagnostics for browser `interact` actions.
type ActionResult struct {
	Index      int    `json:"index"`
	Type       string `json:"type"`
	Status     string `json:"status"` // "ok" or "no_effect"
	URLChanged bool   `json:"urlChanged"`
	DOMChanged bool   `json:"domChanged"`
	FinalURL   string `json:"finalUrl,omitempty"`
	Warning    string `json:"warning,omitempty"`
	// Dispatch reports how a single-element click/hover reached the page: "trusted" (CDP Input.dispatchMouseEvent at
	// the element's content-quad centre) or "synthetic" (DOM el.click() fallback).
	Dispatch string `json:"dispatch,omitempty"`
	// Elements is the numbered interactive-element list produced by `observe` (`[12] button "Add to cart"`).
	Elements string `json:"elements,omitempty"`
	// ElementCount is the number of visible interactive elements `observe` found (may exceed the listed cap).
	ElementCount int `json:"elementCount,omitempty"`
}

// actionStep is one interact action while it runs.
type actionStep struct {
	r      *Renderer
	cdp    *cdpConn
	sess   *retainedSession
	events <-chan cdpEvent

	act    InteractAction
	kind   string // act.Type, trimmed and in lower case
	value  string // act.Value, or its alias act.Text
	waitMs int    // act.WaitMs, or its alias act.Milliseconds
	before actionDOMSnapshot
	result ActionResult

	// Where the caller collects output of all actions; each may be nil.
	screenshots *[]string
	scrapes     *[]ActionScrapeSnapshot
	jsReturns   *[]ActionJSReturn
	pdfBase64   *string

	// held lists the CDP sessions in which this step resolved elements to remote objects.
	held []string
}

// runActionStep runs one action, waits for the page to settle and reports what changed. An error ends the turn.
func (r *Renderer) runActionStep(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	events <-chan cdpEvent,
	index int,
	act InteractAction,
	actionScreenshots *[]string,
	actionScrapes *[]ActionScrapeSnapshot,
	jsReturns *[]ActionJSReturn,
	pdfBase64 *string,
) (ActionResult, error) {
	st := &actionStep{
		r: r, cdp: cdp, sess: sess, events: events,
		act: act, kind: strings.ToLower(strings.TrimSpace(act.Type)), value: act.Value, waitMs: act.WaitMs,
		screenshots: actionScreenshots, scrapes: actionScrapes, jsReturns: jsReturns, pdfBase64: pdfBase64,
	}
	if st.value == "" {
		st.value = act.Text
	}
	if st.waitMs <= 0 && act.Milliseconds > 0 {
		st.waitMs = act.Milliseconds
	}
	st.result = ActionResult{Index: index, Type: st.kind, Status: "ok"}

	if st.kind == "click" || st.kind == "press" {
		st.before = captureSessionActionDOMState(ctx, cdp, sess, sess.cdpSessionID)
	}
	if act.Ref > 0 {
		st.held = append(st.held, sess.cdpSessionID)
	}
	defer st.releaseObjects(context.WithoutCancel(ctx))

	// These two wait by themselves and know their outcome, so they skip the pause and the comparison below.
	switch st.kind {
	case "wait":
		return st.finish(st.wait(ctx))
	case "navigate":
		return st.finish(st.navigate(ctx))
	}
	if err := st.perform(ctx); err != nil {
		return ActionResult{}, err
	}
	if err := st.settle(ctx); err != nil {
		return ActionResult{}, err
	}
	return st.finish(st.compare(ctx))
}

func (st *actionStep) finish(err error) (ActionResult, error) {
	if err != nil {
		return ActionResult{}, err
	}
	return st.result, nil
}

func (st *actionStep) perform(ctx context.Context) error {
	switch st.kind {
	case "click":
		return st.click(ctx)
	case "hover":
		return st.hover(ctx)
	case "observe":
		return st.observe(ctx)
	case "write":
		return st.write(ctx)
	case "fill", "type", "select":
		return st.fill(ctx)
	case "press":
		return st.press(ctx)
	case "scroll":
		return st.scroll(ctx)
	case "screenshot":
		return st.screenshot(ctx)
	case "scrape":
		return st.scrape(ctx)
	case "executejavascript":
		return st.executeJavascript(ctx)
	case "pdf":
		return st.pdf(ctx)
	default:
		return fmt.Errorf("unsupported interact action type %q", st.act.Type)
	}
}

// settle pauses after an action so the page can react to it.
func (st *actionStep) settle(ctx context.Context) error {
	pause := st.waitMs
	if pause <= 0 && st.kind != "observe" {
		pause = 250
	}
	if pause <= 0 {
		return nil
	}
	return sleepCtx(ctx, time.Duration(min(pause, 5_000))*time.Millisecond)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// compare records what the action changed on the page.
func (st *actionStep) compare(ctx context.Context) error {
	switch st.kind {
	case "fill", "type", "select":
		st.result.DOMChanged = true
		return nil
	case "write":
		st.result.DOMChanged = st.value != ""
		return nil
	case "click", "press":
	default:
		return nil
	}

	after := captureSessionActionDOMState(ctx, st.cdp, st.sess, st.sess.cdpSessionID)
	if after.ok {
		st.result.FinalURL = after.url
	}
	if !after.ok || !st.before.ok {
		st.result.DOMChanged = true
		return nil
	}
	st.result.URLChanged = after.url != st.before.url
	st.result.DOMChanged = after.digest != st.before.digest
	if st.result.URLChanged && after.url != "" {
		if err := st.r.validateFinalURL(ctx, st.sess, after.url, st.before.url); err != nil {
			return err
		}
	}
	if !st.result.URLChanged && !st.result.DOMChanged {
		st.result.Status = "no_effect"
		st.result.Warning = "action completed without changing URL or visible DOM"
	}
	return nil
}

// hold keeps the target's remote object alive until the step ends.
func (st *actionStep) hold(tgt resolvedActionTarget) {
	if st.act.Ref <= 0 || tgt.cdpSessionID != st.sess.cdpSessionID {
		st.held = append(st.held, tgt.cdpSessionID)
	}
}

func (st *actionStep) releaseObjects(ctx context.Context) {
	for _, cdpSessionID := range slices.Backward(st.held) {
		releaseActionObjects(ctx, st.cdp, cdpSessionID)
	}
}

// refTarget resolves the numbered element that the action names.
func (st *actionStep) refTarget(ctx context.Context) (resolvedActionTarget, error) {
	tgt, err := resolveActionTarget(ctx, st.cdp, st.sess, st.act)
	if err != nil {
		return tgt, fmt.Errorf("%s %s: %w", st.kind, targetLabel(st.act), err)
	}
	st.hold(tgt)
	return tgt, nil
}

// onElement calls a JavaScript function with the element as `this`.
func (st *actionStep) onElement(ctx context.Context, tgt resolvedActionTarget, function string, args ...any) error {
	_, err := callObjectFunction(ctx, st.cdp, tgt.cdpSessionID, tgt.objectID, function, args...)
	return err
}

// eval runs a script in the page's top frame.
func (st *actionStep) eval(ctx context.Context, script string) (string, error) {
	return evalString(ctx, st.cdp, st.sess.cdpSessionID, script)
}

func (st *actionStep) namesNoElement() bool {
	return strings.TrimSpace(st.act.Selector) == "" && st.act.Ref <= 0
}

func (st *actionStep) namesNoPointerTarget() bool {
	return st.namesNoElement() && strings.TrimSpace(st.act.Text) == ""
}

// jsString quotes s as a JavaScript string literal.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

const focusElementFn = `function() { this.focus(); return "ok"; }`

func (st *actionStep) wait(ctx context.Context) error {
	ms := st.waitMs
	if ms <= 0 {
		ms = 500
	}
	d := time.Duration(min(ms, maxRenderSettleMs)) * time.Millisecond
	if st.act.Selector == "" {
		return sleepCtx(ctx, d)
	}
	st.result.DOMChanged = true
	return waitForCSSSelectorInSession(ctx, st.cdp, st.sess, st.sess.cdpSessionID, st.act.Selector, d)
}

func (st *actionStep) navigate(ctx context.Context) error {
	prevURL := st.sess.getLastCheckedURL()
	u, err := url.Parse(strings.TrimSpace(st.act.URL))
	if err != nil {
		return err
	}
	if err := st.r.checkNavigationTarget(ctx, u); err != nil {
		return err
	}
	target := u.String()
	st.sess.setLastCheckedURL(target)
	st.sess.noteStepTarget(target)
	status, hdrs, err := navigateAndWait(ctx, st.cdp, st.sess, st.events, target, st.waitMs, st.act.Selector)
	if err != nil {
		return err
	}
	st.sess.setResponseMeta(status, hdrs)
	st.result.URLChanged = target != prevURL
	st.result.DOMChanged = true
	st.result.FinalURL = target
	return nil
}

// noteStepTarget records the page a navigate action is about to open.
func (s *retainedSession) noteStepTarget(target string) {
	origin := canonicalURLOrigin(target)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stepTargetURL = target
	if s.initialOrigin == "" {
		s.initialOrigin = origin
	}
	if s.initialOrigin != "" && origin != s.initialOrigin {
		s.redirectedCrossOrigin = true
	}
}

func (st *actionStep) click(ctx context.Context) error {
	if st.namesNoPointerTarget() {
		return errors.New("click action requires selector, ref, or text")
	}
	tracker := newActionNavTracker(st.sess)
	checked := 0
	if err := st.dispatchClick(ctx); err != nil {
		return err
	}
	if err := st.r.watchActionEventsWindow(ctx, st.cdp, st.sess, st.events, tracker, &checked, actionNavWatchWindow); err != nil {
		return err
	}
	return st.r.finishActionNavigationIfStarted(ctx, st.cdp, st.sess, st.events, tracker, &checked)
}

// dispatchClick clicks with a real mouse event, or from JavaScript for `all` and where the DOM domain does not answer.
func (st *actionStep) dispatchClick(ctx context.Context) error {
	if st.act.All && st.act.Ref <= 0 && strings.TrimSpace(st.act.Selector) != "" {
		return st.clickFromJS(ctx, `(() => {
			const els = document.querySelectorAll(%s);
			if (!els || els.length === 0) return "selector_not_found";
			els.forEach((el) => { try { el.scrollIntoView({ block: "center" }); el.click(); } catch {} });
			return "ok";
		})()`)
	}
	tgt, err := resolveActionTarget(ctx, st.cdp, st.sess, st.act)
	if err != nil {
		return fmt.Errorf("click %s: %w", targetLabel(st.act), err)
	}
	if tgt.legacy {
		if err := st.clickFromJS(ctx, `(() => {
			const el = document.querySelector(%s);
			if (!el) return "selector_not_found";
			el.scrollIntoView({ block: "center" });
			el.click();
			return "ok";
		})()`); err != nil {
			return err
		}
		st.result.Dispatch = "synthetic"
		return nil
	}
	st.hold(tgt)
	mode, err := pointerOnObject(ctx, st.cdp, st.sess, tgt, true)
	if err != nil {
		return fmt.Errorf("click %s: %w", targetLabel(st.act), err)
	}
	st.result.Dispatch = mode
	return nil
}

// clickFromJS runs a click script that has one %s for the selector.
func (st *actionStep) clickFromJS(ctx context.Context, script string) error {
	res, err := st.eval(ctx, fmt.Sprintf(script, jsString(st.act.Selector)))
	if err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("click %s: %s", st.act.Selector, res)
	}
	return nil
}

func (st *actionStep) hover(ctx context.Context) error {
	if st.namesNoPointerTarget() {
		return errors.New("hover action requires selector, ref, or text")
	}
	tgt, err := resolveActionTarget(ctx, st.cdp, st.sess, st.act)
	if err == nil && tgt.legacy {
		err = errors.New("element could not be resolved")
	}
	if err != nil {
		return fmt.Errorf("hover %s: %w", targetLabel(st.act), err)
	}
	st.hold(tgt)
	mode, err := pointerOnObject(ctx, st.cdp, st.sess, tgt, false)
	if err != nil {
		return fmt.Errorf("hover %s: %w", targetLabel(st.act), err)
	}
	st.result.Dispatch = mode
	return nil
}

func (st *actionStep) observe(ctx context.Context) error {
	lines, boxes, total, err := observePage(ctx, st.cdp, st.sess, st.act.Selector)
	if err != nil {
		return err
	}
	st.result.Elements, st.result.ElementCount = lines, total
	if !st.act.Screenshot || !canAppendActionScreenshot(st.screenshots) {
		return nil
	}
	rawJPEG, err := captureBoundedScreenshot(ctx, st.cdp, st.sess, false, 80)
	if err != nil {
		return fmt.Errorf("capture observe screenshot: %w", err)
	}
	if rawJPEG == "" {
		return nil
	}
	st.sess.mu.Lock()
	vpW, vpH := float64(st.sess.viewportWidth), float64(st.sess.viewportHeight)
	st.sess.mu.Unlock()
	if vpW <= 0 {
		vpW = 1366
	}
	if vpH <= 0 {
		vpH = 900
	}
	annotated, err := annotateObserveScreenshotJPEG(rawJPEG, boxes, vpW, vpH)
	if err != nil {
		return err
	}
	appendBoundedActionScreenshot(st.screenshots, annotated)
	return nil
}

func (st *actionStep) write(ctx context.Context) error {
	if st.act.Ref > 0 {
		tgt, err := st.refTarget(ctx)
		if err != nil {
			return err
		}
		if err := st.onElement(ctx, tgt, focusElementFn); err != nil {
			return fmt.Errorf("write %s: %w", targetLabel(st.act), err)
		}
	}
	if st.value == "" {
		return nil
	}
	return st.cdp.call(ctx, st.sess.cdpSessionID, "Input.insertText", map[string]any{"text": st.value}, nil)
}

func (st *actionStep) fill(ctx context.Context) error {
	if st.act.Ref > 0 {
		tgt, err := st.refTarget(ctx)
		if err != nil {
			return err
		}
		if err := st.onElement(ctx, tgt, fillObjectFn, st.value); err != nil {
			return fmt.Errorf("%s %s: %w", st.kind, targetLabel(st.act), err)
		}
		return nil
	}
	if strings.TrimSpace(st.act.Selector) == "" {
		return fmt.Errorf("%s action requires selector or ref", st.kind)
	}
	res, err := st.eval(ctx, fmt.Sprintf(`(() => {
		const el = document.querySelector(%s);
		if (!el) return "selector_not_found";
		el.focus();
		const val = %s;
		const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")?.set;
		if (setter) setter.call(el, val); else el.value = val;
		if (el.tagName === "SELECT" && el.options) {
			for (const o of el.options) o.toggleAttribute("selected", o.selected);
		}
		el.dispatchEvent(new Event("input", { bubbles: true }));
		el.dispatchEvent(new Event("change", { bubbles: true }));
		return "ok";
	})()`, jsString(st.act.Selector), jsString(st.value)))
	if err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("%s %s: %s", st.kind, st.act.Selector, res)
	}
	return nil
}

func (st *actionStep) scroll(ctx context.Context) error {
	switch {
	case st.act.Ref > 0:
		tgt, err := st.refTarget(ctx)
		if err != nil {
			return err
		}
		_ = st.onElement(ctx, tgt, `function() { this.scrollIntoView({ behavior: "instant", block: "center" }); return "ok"; }`)
	case strings.TrimSpace(st.act.Selector) != "":
		_, _ = st.eval(ctx, fmt.Sprintf(`(() => { document.querySelector(%s)?.scrollIntoView({ behavior: "instant", block: "center" }); return "ok"; })()`, jsString(st.act.Selector)))
	default:
		sign := 1
		if strings.EqualFold(strings.TrimSpace(st.act.Direction), "up") {
			sign = -1
		}
		_, _ = st.eval(ctx, fmt.Sprintf(`(() => { window.scrollBy(0, %d * (window.innerHeight || 800)); return "ok"; })()`, sign))
	}
	return nil
}

func (st *actionStep) screenshot(ctx context.Context) error {
	if !canAppendActionScreenshot(st.screenshots) {
		return nil
	}
	shot, err := captureBoundedScreenshot(ctx, st.cdp, st.sess, st.act.FullPage, 0)
	if err != nil {
		return fmt.Errorf("capture screenshot: %w", err)
	}
	appendBoundedActionScreenshot(st.screenshots, shot)
	return nil
}

func (st *actionStep) scrape(ctx context.Context) error {
	snapHTML, snapURL, err := readSessionDocumentHTML(ctx, st.cdp, st.sess, st.sess.cdpSessionID)
	if err != nil {
		return err
	}
	appendBoundedActionScrape(st.scrapes, ActionScrapeSnapshot{URL: snapURL, HTML: snapHTML})
	return nil
}

func (st *actionStep) executeJavascript(ctx context.Context) error {
	if st.r != nil && st.r.disableInteractJS.Load() {
		return errors.New("executeJavascript is disabled on this node (EDGEFETCH_DISABLE_INTERACT_JS)")
	}
	script := strings.TrimSpace(st.act.Script)
	if script == "" {
		script = strings.TrimSpace(st.value)
	}
	if script == "" {
		return errors.New("executeJavascript action requires script")
	}
	var evalRes struct {
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	if err := st.cdp.call(ctx, st.sess.cdpSessionID, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &evalRes); err != nil {
		return err
	}
	if evalRes.ExceptionDetails != nil {
		return fmt.Errorf("js exception: %s", evalRes.ExceptionDetails.Text)
	}
	if st.jsReturns != nil {
		if !appendBoundedActionJSReturn(st.jsReturns, ActionJSReturn{Type: evalRes.Result.Type, Value: evalRes.Result.Value}) {
			st.result.Warning = fmt.Sprintf("executeJavascript return omitted (exceeds %d KiB per-return or %d MiB total cap)", MaxSingleActionJSReturnBytes>>10, MaxTotalActionJSReturnBytes>>20)
		}
	}
	return nil
}

func (st *actionStep) pdf(ctx context.Context) error {
	var pdfOut struct {
		Data string `json:"data"`
	}
	if err := st.cdp.call(ctx, st.sess.cdpSessionID, "Page.printToPDF", map[string]any{"printBackground": true}, &pdfOut); err != nil {
		return err
	}
	if st.pdfBase64 != nil && pdfOut.Data != "" {
		*st.pdfBase64 = pdfOut.Data
	}
	return nil
}
