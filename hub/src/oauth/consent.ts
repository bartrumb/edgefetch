/** The consent page's headers and the sealed state it posts back. */
import { seal, unseal } from './encoding';
import type { Consent } from './rules';

export const CONSENT_CSRF_COOKIE = 'ef_oauth_csrf';

// Note: `form-action` is intentionally omitted from CSP because Chromium applies `form-action` to `302` redirects after
// form submission (`POST /oauth/authorize` redirects to the MCP client's `http://localhost:<port>/callback` URI).
export const CONSENT_PAGE_HEADERS: Record<string, string> = {
  'content-type': 'text/html; charset=utf-8',
  'cache-control': 'no-store',
  'content-security-policy': "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'",
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
};

const consentKey = (secret: string) => `oauth-consent:${secret}`;

export const sealConsent = (secret: string, consent: Consent): Promise<string> => seal(consentKey(secret), consent);

export const unsealConsent = (secret: string, token: string, now: number): Promise<Consent | null> =>
  unseal<Consent>(consentKey(secret), token, now);
