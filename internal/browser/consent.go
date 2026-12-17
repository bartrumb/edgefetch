package browser

import (
	"context"
	"os"
	"strings"
	"time"
)

// Cookie consent banners cover rendered pages and put their own text into the extracted Markdown. After a page
// loads, the renderer closes them the privacy-preserving way: it presses a "reject" or "necessary only" control of a
// known consent tool, or a generic one inside a cookie/consent container, and never an "accept" control. If no
// reject control exists, it removes the banner's container from the page, which gives no consent either.
//
// EDGEFETCH_CONSENT_BANNERS=off turns this off at startup; the default is "reject".

// consentModeFromEnv reports whether consent banner dismissal is on for this process.
func consentModeFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("EDGEFETCH_CONSENT_BANNERS"))) {
	case "off", "0", "false", "no", "keep":
		return false
	}
	return true
}

// consentSettleDelay is how long to let the page react after a reject control is pressed.
const consentSettleDelay = 600 * time.Millisecond

// consentDismissScript returns "" when no banner was found, else "<tool>:<action>" (action "reject" or "removed").
const consentDismissScript = `(() => {
  const visible = (el) => {
    if (!el || !el.isConnected) return false;
    const s = getComputedStyle(el);
    if (s.display === 'none' || s.visibility === 'hidden' || Number(s.opacity) === 0) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };
  const q = (root, sel) => { try { return root.querySelector(sel); } catch (_) { return null; } };
  const press = (node) => { try { node.click(); return true; } catch (_) { return false; } };
  // Known consent tools: [name, reject control, banner container].
  const tools = [
    ['onetrust', '#onetrust-reject-all-handler, .ot-pc-refuse-all-handler', '#onetrust-consent-sdk'],
    ['cookiebot', '#CybotCookiebotDialogBodyButtonDecline, #CybotCookiebotDialogBodyLevelButtonLevelOptinDeclineAll', '#CybotCookiebotDialog'],
    ['didomi', '#didomi-notice-disagree-button, .didomi-continue-without-agreeing', '#didomi-host'],
    ['quantcast', '.qc-cmp2-summary-buttons button[mode="secondary"]', '.qc-cmp2-container'],
    ['trustarc', '#truste-consent-required', '#truste-consent-track'],
    ['google-fc', '.fc-cta-do-not-consent', '.fc-consent-root'],
    ['osano', '.osano-cm-denyAll', '.osano-cm-window'],
    ['cookieyes', '.cky-btn-reject', '.cky-consent-container'],
    ['complianz', '.cmplz-deny', '#cmplz-cookiebanner-container'],
    ['cookie-notice', '#cn-refuse-cookie', '#cookie-notice'],
    ['iubenda', '.iubenda-cs-reject-btn', '#iubenda-cs-banner'],
    ['klaro', '.cm-btn-decline', '.klaro'],
    ['shopify', '#shopify-pc__banner__btn-decline', '#shopify-pc__banner'],
    ['cookie-law-info', '#cookie_action_close_header_reject, .cli_action_button[data-cli_action="reject"]', '#cookie-law-info-bar'],
    ['consentmanager', '.cmpboxbtnno', '#cmpbox'],
    ['termly', '[data-tid="banner-decline"]', '#termly-code-snippet-support'],
    ['sourcepoint', '', '[id^="sp_message_container"]'],
    ['cookieconsent', '.cc-deny', '.cc-window'],
  ];
  for (const [name, reject, box] of tools) {
    const btn = reject ? q(document, reject) : null;
    if (btn && visible(btn) && press(btn)) return name + ':reject';
    const c = q(document, box);
    if (c && visible(c)) { c.remove(); return name + ':removed'; }
  }
  // Usercentrics renders inside an open shadow root.
  const uc = document.getElementById('usercentrics-root') || document.getElementById('usercentrics-cmp-ui');
  if (uc && uc.shadowRoot) {
    const btn = q(uc.shadowRoot, '[data-testid="uc-deny-all-button"]');
    if (btn && press(btn)) return 'usercentrics:reject';
    uc.remove();
    return 'usercentrics:removed';
  }
  // Generic: a visible container whose id, class, or label names cookies or consent, holding a reject control.
  const rejectText = /^(reject( all)?( cookies)?|decline( all)?( cookies)?|deny( all)?|refuse( all)?|(use )?(only )?(strictly )?(necessary|essential|required)( cookies)?( only)?|continue without (accepting|agreeing)|do not (consent|accept)|no,? thanks|alle ablehnen|ablehnen|nur notwendige( cookies)?|tout refuser|refuser|rechazar( todo)?|rifiuta( tutto)?|weigeren|alles weigeren)$/i;
  const boxes = document.querySelectorAll('[id*="cookie" i], [class*="cookie" i], [id*="consent" i], [class*="consent" i], [id*="gdpr" i], [class*="gdpr" i], [aria-label*="cookie" i], [aria-label*="consent" i]');
  for (const b of boxes) {
    if (b === document.body || b === document.documentElement || !visible(b)) continue;
    for (const el of b.querySelectorAll('button, a[role="button"], [role="button"], input[type="button"], input[type="submit"]')) {
      const t = (el.innerText || el.value || el.getAttribute('aria-label') || '').replace(/\s+/g, ' ').trim();
      if (t.length <= 40 && rejectText.test(t) && visible(el) && press(el)) return 'generic:reject';
    }
  }
  return '';
})()`

// dismissConsentBanner runs consentDismissScript in the page and, after a reject control was pressed, waits briefly
// so the page can close the banner. It returns the script's result ("" when there was no banner or it is turned off).
func (r *Renderer) dismissConsentBanner(ctx context.Context, cdp *cdpConn, sessionID string) string {
	if r == nil || !r.consentDismiss {
		return ""
	}
	evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	res, err := evalString(evalCtx, cdp, sessionID, consentDismissScript)
	if err != nil {
		return ""
	}
	res = strings.Trim(strings.TrimSpace(res), `"`)
	if strings.HasSuffix(res, ":reject") {
		t := time.NewTimer(consentSettleDelay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	if res != "" && r.log != nil {
		r.log.Debug("consent_banner_dismissed", "result", res)
	}
	return res
}
