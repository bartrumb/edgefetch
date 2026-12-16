package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/captcha"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// captchaSolveTimeout bounds the whole detect -> solve -> inject -> re-harvest cycle.
const captchaSolveTimeout = 120 * time.Second

// detectedCaptcha describes an interactive CAPTCHA found in the DOM.
type detectedCaptcha struct {
	Type    string `json:"type"`
	SiteKey string `json:"sitekey"`
}

// SetCaptchaSolver attaches the opt-in interactive-CAPTCHA solver. A nil solver disables solving.
// Solving is only consulted when the operator has configured a solver (and only for interactive
// CAPTCHAs after the silent-challenge wait fails); it never overrides robots.txt/Content-Signal/SSRF.
func (r *Renderer) SetCaptchaSolver(s *captcha.Solver) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.captcha = s
	r.mu.Unlock()
}

func (r *Renderer) captchaSolver() *captcha.Solver {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.captcha
}

// solveCaptchaIfConfigured resolves an interactive CAPTCHA through the configured solver: detect the
// sitekey, solve for a token, inject it into the widget, then re-harvest the DOM. It returns the new
// HTML/finalURL and ok=true on success, or ok=false (the caller falls back to ErrChallengeDetected).
// It is a no-op when no solver is configured or the CAPTCHA exposes no usable sitekey.
func (r *Renderer) solveCaptchaIfConfigured(ctx context.Context, cdp *cdpConn, sess *retainedSession, taskURL string) (string, string, bool) {
	solver := r.captchaSolver()
	if solver == nil {
		return "", "", false
	}
	sctx, cancel := context.WithTimeout(ctx, captchaSolveTimeout)
	defer cancel()

	dc, err := detectCaptcha(sctx, cdp, sess.cdpSessionID)
	if err != nil || dc.SiteKey == "" {
		return "", "", false
	}
	tt := captchaTaskType(dc.Type)
	if tt == "" {
		return "", "", false
	}
	res, err := solver.Solve(sctx, captcha.Task{Type: tt, WebsiteURL: taskURL, WebsiteKey: dc.SiteKey})
	if err != nil || res.Token == "" {
		return "", "", false
	}
	if err := injectCaptchaToken(sctx, cdp, sess.cdpSessionID, res.Token); err != nil {
		return "", "", false
	}
	// Allow the form/callback to process the injected token, then re-harvest.
	select {
	case <-sctx.Done():
		return "", "", false
	case <-time.After(3 * time.Second):
	}
	html, finalURL, err := readDocumentHTML(sctx, cdp, sess.cdpSessionID)
	if err == nil && extract.DetectRenderedChallenge(html) == "" {
		return html, finalURL, true
	}
	return "", "", false
}

func captchaTaskType(s string) captcha.TaskType {
	switch s {
	case "turnstile":
		return captcha.Turnstile
	case "hcaptcha":
		return captcha.HCaptcha
	case "recaptcha_v3":
		return captcha.RecaptchaV3
	case "recaptcha_v2":
		return captcha.RecaptchaV2
	default:
		return ""
	}
}

const detectCaptchaJS = `(() => {
  let type = "", sitekey = "";
  const key = (el) => el ? (el.getAttribute('data-sitekey') || el.getAttribute('data-key') || el.getAttribute('data-site-key') || '') : '';
  if (document.querySelector('.cf-turnstile')) { type = 'turnstile'; sitekey = key(document.querySelector('.cf-turnstile')); }
  else if (document.querySelector('.h-captcha')) { type = 'hcaptcha'; sitekey = key(document.querySelector('.h-captcha')); }
  else if (document.querySelector('.g-recaptcha')) { type = 'recaptcha_v2'; sitekey = key(document.querySelector('.g-recaptcha')); }
  else { const el = document.querySelector('[data-sitekey]'); if (el) { type = 'recaptcha_v2'; sitekey = key(el); } }
  return JSON.stringify({ type, sitekey });
})()`

func detectCaptcha(ctx context.Context, cdp *cdpConn, sessionID string) (detectedCaptcha, error) {
	raw, err := evalString(ctx, cdp, sessionID, detectCaptchaJS)
	if err != nil {
		return detectedCaptcha{}, err
	}
	var dc detectedCaptcha
	if err := json.Unmarshal([]byte(raw), &dc); err != nil {
		return detectedCaptcha{}, fmt.Errorf("decode detectCaptcha result %q: %w", raw, err)
	}
	return dc, nil
}

func injectCaptchaToken(ctx context.Context, cdp *cdpConn, sessionID, token string) error {
	js := fmt.Sprintf(`(() => {
  const token = %s;
  const setVal = (sel) => { const e = document.querySelector(sel); if (e) { e.value = token; e.dispatchEvent(new Event('change', {bubbles:true})); } };
  setVal('#g-recaptcha-response');
  setVal('textarea[name="h-captcha-response"]');
  setVal('input[name="cf-turnstile-response"]');
  setVal('textarea[name="g-recaptcha-response"]');
  try {
    if (window.___grecaptcha_cfg && window.___grecaptcha_cfg.clients) {
      for (const id in window.___grecaptcha_cfg.clients) {
        const c = window.___grecaptcha_cfg.clients[id];
        if (c && typeof c.callback === 'function') c.callback(token);
      }
    }
  } catch (e) {}
  return 'ok';
})()`, jsString(token))
	_, err := evalString(ctx, cdp, sessionID, js)
	return err
}
