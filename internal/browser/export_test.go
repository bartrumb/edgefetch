package browser

import "context"

// buildObservation turns a DOM snapshot plus AX info into numbered lines and the ref map. It is pure (no CDP) so it
// can be unit-tested directly.
func buildObservation(snap *domSnapshot, ax map[int64]axInfo, vpW, vpH float64) (lines string, refs map[int]elementRef, total int) {
	lines, refs, _, total = buildObservationWithOptions(snap, ax, nil, vpW, vpH, "", nil, false)
	return lines, refs, total
}

func (r *Renderer) runAction(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	events <-chan cdpEvent,
	act InteractAction,
	actionScreenshots *[]string,
	actionScrapes *[]ActionScrapeSnapshot,
	jsReturns *[]ActionJSReturn,
	pdfBase64 *string,
) error {
	_, err := r.runActionStep(ctx, cdp, sess, events, 0, act, actionScreenshots, actionScrapes, jsReturns, pdfBase64)
	return err
}

func buildChromiumLaunchArgs(proxyAddr, userDir string) []string {
	return buildChromiumLaunchArgsWithSandbox(proxyAddr, userDir, true)
}
