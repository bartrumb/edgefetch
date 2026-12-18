/** The consent page and the sealed state it posts back. */
import { sameBytes } from '../auth';
import { base64UrlEncode, escapeHtml, hmacSha256Base64Url } from './encoding';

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

export function renderAuthorizePage(params: {
  serviceName: string;
  clientName: string;
  redirectUri: string;
  scopes: string[];
  sealedState: string;
  csrf: string;
  alreadySignedIn: boolean;
  signedInLabel?: string;
  githubLoginUrl?: string;
  hasOwnerTokenAuth?: boolean;
  errorMessage?: string;
}): string {
  let redirectHost = params.redirectUri;
  try {
    redirectHost = new URL(params.redirectUri).host || params.redirectUri;
  } catch {
    // keep raw
  }
  const scopeBadges = params.scopes
    .map(
      (s) =>
        `<li><code>${escapeHtml(s)}</code> — ${
          s === 'mcp:call'
            ? '<strong>Invoke external tools</strong> on your connected federated MCP servers'
            : s === 'crawl:fetch'
              ? 'Trigger polite HTTPS fetches across container &amp; standby sites'
              : 'Inspect connected standby sites &amp; affinity pins'
        }</li>`,
    )
    .join('');

  const ghBtnHtml = params.githubLoginUrl
    ? `<a class="gh-btn" href="${escapeHtml(params.githubLoginUrl)}"><svg width="18" height="18" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8a8 8 0 0 0 5.47 7.59c.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.65 7.65 0 0 1 4 0c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z"/></svg>${params.alreadySignedIn ? 'Switch GitHub Account' : 'Sign in with GitHub'}</a>`
    : '';

  const hasTokenInput = params.hasOwnerTokenAuth !== false;
  const authField = params.alreadySignedIn
    ? `<p class="ok-banner">Authenticated via ${escapeHtml(params.signedInLabel ?? 'active Admin Portal session')}.</p>${ghBtnHtml}`
    : `${ghBtnHtml}${
        ghBtnHtml && hasTokenInput ? '<div class="divider"><span>or use owner token</span></div>' : ''
      }${
        hasTokenInput
          ? `<label for="owner_token">EdgeFetch Token (<code>MCP_TOKEN</code> or <code>CALLER_TOKEN</code>)</label>
       <input id="owner_token" name="owner_token" type="password" required autocomplete="current-password" placeholder="Paste your MCP_TOKEN to authorize">`
          : '<p class="muted-note">Sign in with GitHub above to authorize MCP access for your account.</p>'
      }`;

  const canApproveNow = params.alreadySignedIn || hasTokenInput;
  const errHtml = params.errorMessage ? `<div class="err">${escapeHtml(params.errorMessage)}</div>` : '';

  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Authorize MCP Access — ${escapeHtml(params.serviceName)}</title>
  <style>
    :root { color-scheme: light dark; }
    body { font: 15px/1.55 system-ui, -apple-system, sans-serif; margin: 0; padding: 32px 16px; background: #0f172a; color: #e2e8f0; }
    main { max-width: 520px; margin: 0 auto; background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 26px; box-shadow: 0 12px 32px rgba(0,0,0,.35); }
    h1 { font-size: 1.25rem; margin: 0 0 10px; color: #f8fafc; }
    p { margin: 8px 0; color: #cbd5e1; }
    code { background: #0f172a; color: #38bdf8; padding: 2px 6px; border-radius: 5px; word-break: break-all; font-size: 0.88em; }
    ul { margin: 10px 0 16px; padding-left: 20px; color: #cbd5e1; }
    li { margin-bottom: 6px; }
    label { display: block; font-weight: 600; font-size: 0.88rem; margin: 14px 0 6px; color: #f1f5f9; }
    input[type="password"] { width: 100%; box-sizing: border-box; padding: 10px 12px; border-radius: 8px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; font: inherit; }
    .meta { background: #0f172a; border: 1px solid #334155; border-radius: 8px; padding: 10px 12px; margin: 12px 0; font-size: 0.88rem; }
    .err { background: #450a0a; border: 1px solid #dc2626; color: #fecaca; padding: 10px 12px; border-radius: 8px; margin-bottom: 12px; font-size: 0.9rem; }
    .ok-banner { background: #052e16; border: 1px solid #16a34a; color: #bbf7d0; padding: 8px 12px; border-radius: 8px; font-size: 0.88rem; margin-bottom: 10px; }
    .gh-btn { display: flex; align-items: center; justify-content: center; gap: 8px; width: 100%; box-sizing: border-box; padding: 10px 16px; border-radius: 8px; border: 1px solid #475569; background: #24292f; color: #ffffff; text-decoration: none; font-weight: 600; margin: 10px 0; }
    .gh-btn:hover { background: #32383f; }
    .divider { display: flex; align-items: center; gap: 10px; color: #94a3b8; font-size: 0.8rem; margin: 12px 0; }
    .divider::before, .divider::after { content: ""; flex: 1; border-top: 1px solid #334155; }
    .muted-note { font-size: 0.86rem; color: #94a3b8; }
    .actions { display: flex; gap: 10px; margin-top: 20px; }
    button { font: inherit; font-weight: 600; padding: 10px 18px; border-radius: 8px; border: 1px solid #475569; background: #334155; color: #f8fafc; cursor: pointer; }
    button.approve { background: #2563eb; border-color: #3b82f6; color: #fff; flex: 1; }
    button.approve:hover { background: #1d4ed8; }
    button:disabled { opacity: 0.5; cursor: not-allowed; }
    @media (prefers-color-scheme: light) {
      body { background: #f1f5f9; color: #0f172a; }
      main { background: #ffffff; border-color: #cbd5e1; box-shadow: 0 8px 24px rgba(15,23,42,.08); }
      h1, label { color: #0f172a; }
      p, ul { color: #334155; }
      code, .meta, input[type="password"] { background: #f8fafc; color: #0f172a; border-color: #cbd5e1; }
      button { background: #f1f5f9; color: #0f172a; border-color: #cbd5e1; }
    }
  </style>
</head>
<body>
  <main>
    <h1>Connect MCP client to ${escapeHtml(params.serviceName)}?</h1>
    ${errHtml}
    <p>An MCP client is requesting scoped OAuth 2.1 access. Verify the callback destination before approving:</p>
    <div class="meta">
      <div><strong>Self-reported Client Name (unverified):</strong> <code>${escapeHtml(params.clientName)}</code></div>
      <div style="margin-top:4px"><strong>Callback Host:</strong> <code>${escapeHtml(redirectHost)}</code></div>
      <div style="margin-top:4px"><strong>Redirect URI:</strong> <code>${escapeHtml(params.redirectUri)}</code></div>
    </div>
    <p><strong>Requested permissions:</strong></p>
    <ul>${scopeBadges}</ul>
    <form method="post" action="/oauth/authorize">
      <input type="hidden" name="sealed" value="${escapeHtml(params.sealedState)}">
      <input type="hidden" name="csrf" value="${escapeHtml(params.csrf)}">
      ${authField}
      <div class="actions">
        <button class="approve" type="submit" name="decision" value="approve"${canApproveNow ? '' : ' disabled'}>Approve MCP Access</button>
        <button type="submit" name="decision" value="deny" formnovalidate>Deny</button>
      </div>
    </form>
  </main>
</body>
</html>`;
}

interface SealedConsentPayload {
  clientId: string;
  clientName: string;
  redirectUri: string;
  state: string;
  codeChallenge: string;
  scopes: string[];
  resource: string;
  csrf: string;
  exp: number;
}

export async function sealConsent(secret: string, payload: SealedConsentPayload): Promise<string> {
  const jsonB64 = base64UrlEncode(new TextEncoder().encode(JSON.stringify(payload)));
  const sig = await hmacSha256Base64Url(`oauth-consent:${secret}`, jsonB64);
  return `${jsonB64}.${sig}`;
}

export async function unsealConsent(secret: string, token: string, now: number): Promise<SealedConsentPayload | null> {
  const dot = token.indexOf('.');
  if (dot <= 0) return null;
  const jsonB64 = token.slice(0, dot);
  const sig = token.slice(dot + 1);
  const expected = await hmacSha256Base64Url(`oauth-consent:${secret}`, jsonB64);
  if (!sameBytes(sig, expected)) return null;
  try {
    const raw = atob(jsonB64.replace(/-/g, '+').replace(/_/g, '/'));
    const bytes = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
    const parsed = JSON.parse(new TextDecoder().decode(bytes)) as SealedConsentPayload;
    if (!parsed || typeof parsed.exp !== 'number' || parsed.exp <= now) return null;
    return parsed;
  } catch {
    return null;
  }
}
