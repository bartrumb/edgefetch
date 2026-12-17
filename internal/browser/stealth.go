package browser

import (
	"fmt"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
)

// stealthJS is the opt-in browser-hardening script injected via Page.addScriptToEvaluateOnNewDocument
// before any page script (including WAF challenge scripts) runs. It is deterministic per identity so
// the same identity produces the same fingerprint across sessions — never randomized per page.
//
// It is a hand-rolled baseline, not a native-level patch: it closes the cheap JS-injection-level
// checks (navigator.webdriver, window.chrome, screen metrics, WebGL vendor/renderer, plugins length,
// and deterministic canvas/font noise). It is NOT a CAPTCHA solver and it does not bypass robots.txt,
// Content-Signal, or SSRF validation. It is only injected when the operator has opted in to evasion.
const stealthJS = `(() => {
  const SEED = %s;
  const PLATFORM = %s;
  const SCREEN_W = %d;
  const SCREEN_H = %d;

  // Deterministic PRNG from seed so a given identity yields a stable fingerprint.
  function hash(s) {
    let h = 2166136261;
    for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 16777619); }
    return h >>> 0;
  }
  let state = hash(SEED);
  function rnd() {
    state ^= state << 13; state ^= state >>> 17; state ^= state << 5;
    return ((state >>> 0) %% 1000) / 1000;
  }

  // Headless / automation marker scrub.
  try {
    Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
  } catch (e) {}
  try {
    delete window.cdc_adoQpoasnfa76pfcZLmcfl_Array;
    delete window.cdc_adoQpoasnfa76pfcZLmcfl_Promise;
    delete window.cdc_adoQpoasnfa76pfcZLmcfl_Symbol;
  } catch (e) {}
  if (!window.chrome) {
    window.chrome = { runtime: {}, loadTimes: function(){}, csi: function(){}, app: {} };
  }
  try {
    Object.defineProperty(window.chrome, 'runtime', { get: () => ({}) });
  } catch (e) {}

  // Screen metrics consistent with the identity viewport.
  try {
    Object.defineProperty(screen, 'width',  { get: () => SCREEN_W });
    Object.defineProperty(screen, 'height', { get: () => SCREEN_H });
    Object.defineProperty(screen, 'availWidth',  { get: () => SCREEN_W });
    Object.defineProperty(screen, 'availHeight', { get: () => SCREEN_H });
    Object.defineProperty(screen, 'colorDepth', { get: () => 24 });
    Object.defineProperty(screen, 'pixelDepth', { get: () => 24 });
  } catch (e) {}

  // Platform / hardware consistency.
  try {
    Object.defineProperty(navigator, 'platform', { get: () => PLATFORM });
    Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => 8 });
    Object.defineProperty(navigator, 'deviceMemory', { get: () => 8 });
  } catch (e) {}

  // WebGL vendor/renderer consistent with the platform.
  try {
    const unVendor = 37445, unRenderer = 37446;
    const vendor = PLATFORM.indexOf('Mac') === 0 ? 'Apple Inc.' : 'Google Inc. (Intel)';
    const renderer = PLATFORM.indexOf('Mac') === 0 ? 'Apple GPU' : 'ANGLE (Intel, Intel(R) UHD Graphics 620, OpenGL 4.5)';
    const patch = (proto) => {
      const orig = proto.getParameter;
      proto.getParameter = function(p) {
        if (p === unVendor) return vendor;
        if (p === unRenderer) return renderer;
        return orig.call(this, p);
      };
    };
    if (typeof WebGLRenderingContext !== 'undefined') patch(WebGLRenderingContext.prototype);
    if (typeof WebGL2RenderingContext !== 'undefined') patch(WebGL2RenderingContext.prototype);
  } catch (e) {}

  // Deterministic canvas readback noise (small, stable, non-visual).
  try {
    const origGetImageData = CanvasRenderingContext2D.prototype.getImageData;
    CanvasRenderingContext2D.prototype.getImageData = function(x, y, w, h) {
      const data = origGetImageData.apply(this, arguments);
      if (w > 0 && h > 0 && data && data.data && data.data.length >= 16) {
        const d = 1 + Math.floor(rnd() * 3);
        data.data[0] = Math.max(0, Math.min(255, data.data[0] + d));
        data.data[1] = Math.max(0, Math.min(255, data.data[1] - d));
        data.data[2] = Math.max(0, Math.min(255, data.data[2] + (d %% 2 ? 1 : -1)));
      }
      return data;
    };
  } catch (e) {}

  // Deterministic font-measurement width noise.
  try {
    const origMeasureText = CanvasRenderingContext2D.prototype.measureText;
    CanvasRenderingContext2D.prototype.measureText = function(text) {
      const m = origMeasureText.apply(this, arguments);
      const delta = (rnd() - 0.5) * 0.3;
      try {
        Object.defineProperty(m, 'width', { get: () => origMeasureText.call(this, text).width + delta, configurable: true });
      } catch (e) {}
      return m;
    };
  } catch (e) {}
})();`

// StealthScript renders the deterministic stealth injection for a single identity. It returns an
// empty string when the identity is empty (callers should then skip injection).
func StealthScript(id identity.Identity) string {
	id = id.Defaults()
	if id.Name == "" && id.UserAgent == "" {
		return ""
	}
	return fmt.Sprintf(stealthJS,
		jsString(id.CanvasSeed),
		jsString(id.Platform),
		id.ViewportWidth,
		id.ViewportHeight,
	)
}

// jsString renders s as a safe double-quoted JavaScript string literal. Seeds and platforms are
// operator-controlled configuration, but we quote defensively anyway so a stray quote, backslash, or
// control character can never break out of the injected script.
func jsString(s string) string {
	if s == "" {
		return `""`
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			b.WriteString(`\u`)
			b.WriteString(fmt.Sprintf("%04x", r))
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
