package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const (
	// maxGuardedDocBytes skips the body check for documents too large to be an interstitial.
	maxGuardedDocBytes     = 1 << 20
	guardedDocBodyTimeout  = 10 * time.Second
	guardedDocReplyTimeout = 3 * time.Second
)

// blockedChallenge is a challenge page that arrived as the top-level document and was stopped before it ran.
type blockedChallenge struct {
	status  int
	headers http.Header
	url     string
	html    string
	summary string
}

// fetchPatterns returns the Fetch.enable patterns. Top-level and child Document responses are always paused, so a page
// that passes its own browser check (a proof of work, for example) is refused before its script can run; requests are
// paused only when origin-scoped headers or tracker blocking need them, and Document requests alone when they are
// signed (signDocs). Fetch.enable replaces the earlier patterns, so every call must list all of them.
func fetchPatterns(withRequests, signDocs bool) []map[string]any {
	doc := map[string]any{"urlPattern": "*", "resourceType": "Document", "requestStage": "Response"}
	if withRequests {
		return []map[string]any{{"urlPattern": "*"}, doc}
	}
	if signDocs {
		return []map[string]any{{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"}, doc}
	}
	return []map[string]any{doc}
}

// ensureChallengeGuard pauses Document responses on sessions that do not already intercept requests.
func (s *retainedSession) ensureChallengeGuard(ctx context.Context, cdp *cdpConn) error {
	s.startEventObserver(cdp)
	s.mu.Lock()
	on := s.fetchEnabled || s.challengeGuardOn
	s.challengeGuardOn = true
	cdpSID := s.cdpSessionID
	s.mu.Unlock()
	if on {
		return nil
	}
	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{"patterns": fetchPatterns(false, s.renderer.signsDocuments())}, nil); err != nil {
		s.mu.Lock()
		s.challengeGuardOn = false
		s.mu.Unlock()
		return fmt.Errorf("enable CDP challenge guard: %w", err)
	}
	return nil
}

// ensureActionDocumentRobotsGuard pauses Document requests during interactive actions so click/script navigations
// are checked against robots.txt and SSRF rules before Chromium sends the request over the wire.
func (s *retainedSession) ensureActionDocumentRobotsGuard(ctx context.Context, cdp *cdpConn) error {
	if s == nil || s.renderer == nil || s.renderer.CheckRobots == nil {
		return nil
	}
	s.startEventObserver(cdp)
	s.mu.Lock()
	already := s.fetchEnabled || s.docRequestGuardOn || s.renderer.signsDocuments()
	cdpSID := s.cdpSessionID
	s.mu.Unlock()
	if already {
		return nil
	}
	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{"patterns": fetchPatterns(false, true)}, nil); err != nil {
		return fmt.Errorf("enable CDP document robots guard: %w", err)
	}
	s.mu.Lock()
	s.docRequestGuardOn = true
	s.challengeGuardOn = true
	s.mu.Unlock()
	return nil
}

func (s *retainedSession) clearRobotsBlocked() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.robotsBlockedErr = nil
	s.mu.Unlock()
}

func (s *retainedSession) setRobotsBlocked(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	if s.robotsBlockedErr == nil {
		s.robotsBlockedErr = err
	}
	s.mu.Unlock()
}

func (s *retainedSession) robotsBlockedError() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.robotsBlockedErr
}

// checkPausedDocumentRequest enforces SSRF and robots.txt before a paused top-level Document request leaves Chromium.
func (s *retainedSession) checkPausedDocumentRequest(rawURL string) error {
	if s == nil || s.renderer == nil {
		return nil
	}
	cand := strings.TrimSpace(rawURL)
	if cand == "" || strings.EqualFold(cand, "about:blank") || strings.HasPrefix(strings.ToLower(cand), "chrome-error://") {
		return nil
	}
	u, err := url.Parse(cand)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if s.renderer.allow != nil {
		if aErr := s.renderer.allow(u); aErr != nil {
			wrapped := fmt.Errorf("rendered final URL blocked by SSRF policy (%s): %w", politeness.SanitizeURL(u.String()), aErr)
			s.setRobotsBlocked(wrapped)
			return wrapped
		}
	}
	if s.renderer.CheckRobots != nil && u.String() != s.getLastCheckedURL() {
		checkCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rErr := s.renderer.CheckRobots(checkCtx, u.String())
		cancel()
		if rErr != nil {
			wrapped := fmt.Errorf("rendered final URL disallowed by robots.txt: %w", rErr)
			s.setRobotsBlocked(wrapped)
			return wrapped
		}
		s.setLastCheckedURL(u.String())
	}
	return nil
}

// handleResponsePaused handles a Fetch.requestPaused event raised at the response stage and reports whether ev was one.
func (s *retainedSession) handleResponsePaused(cdp *cdpConn, rawParams json.RawMessage) bool {
	var paused struct {
		RequestID           string             `json:"requestId"`
		FrameID             string             `json:"frameId"`
		ResourceType        string             `json:"resourceType"`
		ResponseErrorReason string             `json:"responseErrorReason"`
		ResponseStatusCode  int                `json:"responseStatusCode"`
		ResponseHeaders     []fetchHeaderEntry `json:"responseHeaders"`
		Request             struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if json.Unmarshal(rawParams, &paused) != nil || paused.RequestID == "" ||
		(paused.ResponseStatusCode == 0 && paused.ResponseErrorReason == "") {
		return false
	}
	s.mu.Lock()
	cdpSID := s.cdpSessionID
	mainDoc := strings.EqualFold(paused.ResourceType, "Document") &&
		(paused.FrameID == "" || (s.childFrames[paused.FrameID] == "" && (s.mainFrameID == "" || paused.FrameID == s.mainFrameID)))
	s.mu.Unlock()

	go func() {
		if mainDoc && paused.ResponseErrorReason == "" && (paused.ResponseStatusCode < 300 || paused.ResponseStatusCode > 399) {
			hdrs := make(http.Header, len(paused.ResponseHeaders))
			for _, h := range paused.ResponseHeaders {
				hdrs.Add(h.Name, h.Value)
			}
			body := ""
			if guardedDocHasHTML(hdrs) {
				body = readPausedResponseBody(cdp, cdpSID, paused.RequestID)
			}
			if waf := classify.ClassifyWAF(paused.ResponseStatusCode, hdrs, []byte(body)); waf != nil {
				s.mu.Lock()
				s.challenge = &blockedChallenge{
					status: paused.ResponseStatusCode, headers: hdrs, url: paused.Request.URL, html: body, summary: waf.Summary,
				}
				s.mu.Unlock()
				replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{"requestId": paused.RequestID, "errorReason": "Aborted"})
				return
			}
		}
		replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", map[string]any{"requestId": paused.RequestID})
	}()
	return true
}

func guardedDocHasHTML(h http.Header) bool {
	if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("Content-Length")), 10, 64); err == nil && n > maxGuardedDocBytes {
		return false
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(h.Get("Content-Disposition"))), "attachment") {
		return false
	}
	ct := strings.ToLower(h.Get("Content-Type"))
	return ct == "" || strings.Contains(ct, "html")
}

func readPausedResponseBody(cdp *cdpConn, cdpSID, requestID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), guardedDocBodyTimeout)
	defer cancel()
	var out struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	if cdp.call(ctx, cdpSID, "Fetch.getResponseBody", map[string]any{"requestId": requestID}, &out) != nil {
		return ""
	}
	if !out.Base64Encoded {
		return out.Body
	}
	raw, err := base64.StdEncoding.DecodeString(out.Body)
	if err != nil {
		return ""
	}
	return string(raw)
}

func replyToPausedRequest(cdp *cdpConn, cdpSID, method string, params map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), guardedDocReplyTimeout)
	defer cancel()
	_ = cdp.call(ctx, cdpSID, method, params, nil)
}

func (s *retainedSession) blockedByChallenge() *blockedChallenge {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.challenge
}

// output is the result of a turn that a challenge page ended. It replaces whatever error the aborted navigation caused.
func (c *blockedChallenge) output(prev Output) (Output, error) {
	return Output{
		Status: c.status, Headers: c.headers.Clone(), FinalURL: c.url, HTML: c.html,
		ActionResults: prev.ActionResults, BlockedTrackers: prev.BlockedTrackers,
	}, fmt.Errorf("%w: %s", ErrChallengeDetected, c.summary)
}
