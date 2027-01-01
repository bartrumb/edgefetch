package browser

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
)

// Rendered page loads carry the same RFC 9421 Web Bot Auth signature as the Go fetcher's requests, so sites that let
// verified bots through recognise the browser too. Every Document request (top-level navigations, their redirect hops,
// and frames) is paused at the request stage and continued with `Signature`, `Signature-Input`, and `Signature-Agent`.
// Subresources are not signed. The signature only identifies EdgeFetch; it is the same public assertion the Go
// fetcher makes, so it is added whatever the origin, unlike caller headers.

// SetBotSigner makes the renderer sign Document requests with s; nil stops signing. It applies to sessions whose
// interception is set up after the call.
func (r *Renderer) SetBotSigner(s *botauth.Signer) {
	if r == nil {
		return
	}
	r.botSigner.Store(s)
}

func (r *Renderer) signsDocuments() bool {
	return r != nil && r.botSigner.Load() != nil
}

// botSignatureHeaders returns the signature headers for one request, or nil when signing is off or fails.
func (r *Renderer) botSignatureHeaders(method, rawURL string) map[string]string {
	if r == nil {
		return nil
	}
	s := r.botSigner.Load()
	if s == nil {
		return nil
	}
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, rawURL, nil)
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil
	}
	if s.SignRequest(req, time.Now()) != nil {
		return nil
	}
	out := make(map[string]string, 3)
	for _, k := range []string{"Signature", "Signature-Input", "Signature-Agent"} {
		if v := req.Header.Get(k); v != "" {
			out[k] = v
		}
	}
	return out
}

// continueGuardedRequest answers a request-stage pause on a session that has no caller headers and blocks no trackers.
// Such a session pauses requests for two reasons only: to check them against the URL policy and robots.txt, and to sign
// Document requests. Every request is checked, whatever its type.
func (s *retainedSession) continueGuardedRequest(cdp *cdpConn, rawParams json.RawMessage) {
	var paused struct {
		RequestID    string `json:"requestId"`
		FrameID      string `json:"frameId"`
		ResourceType string `json:"resourceType"`
		Request      struct {
			URL     string         `json:"url"`
			Method  string         `json:"method"`
			Headers map[string]any `json:"headers"`
		} `json:"request"`
	}
	if json.Unmarshal(rawParams, &paused) != nil || paused.RequestID == "" {
		return
	}
	s.mu.Lock()
	cdpSID := s.cdpSessionID
	isChildFrame := paused.FrameID != "" && (s.childFrames[paused.FrameID] != "" || (s.mainFrameID != "" && paused.FrameID != s.mainFrameID))
	s.mu.Unlock()
	isDoc := strings.EqualFold(paused.ResourceType, "Document")
	isMainDoc := isDoc && !isChildFrame
	go func() {
		var err error
		if isDoc {
			err = s.checkPausedDocumentRequest(paused.Request.URL, isMainDoc)
		} else {
			err = s.checkPausedSubresourceRequest(paused.Request.URL)
		}
		if err != nil {
			replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{
				"requestId":   paused.RequestID,
				"errorReason": "BlockedByClient",
			})
			return
		}
		params := map[string]any{"requestId": paused.RequestID}
		if isDoc {
			if sig := s.renderer.botSignatureHeaders(paused.Request.Method, paused.Request.URL); len(sig) > 0 {
				params["headers"] = mergeCDPRequestHeaders(paused.Request.Headers, sig)
			}
		}
		replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", params)
	}()
}
