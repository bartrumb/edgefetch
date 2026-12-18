import { ICON_LINK_TAGS } from '../favicon';
import { escapeHtml } from '../oauth';

export function renderLoginHtml(
  serviceName: string,
  errorMsg?: string,
  opts: { githubEnabled?: boolean; ownerTokenEnabled?: boolean } = {},
): string {
  const err = errorMsg ? `<div class="err">${escapeHtml(errorMsg)}</div>` : '';
  const githubEnabled = Boolean(opts.githubEnabled);
  const ownerTokenEnabled = opts.ownerTokenEnabled !== false;
  const ghBlock = githubEnabled
    ? `<a class="gh-btn" href="/admin/auth/github"><svg width="18" height="18" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8a8 8 0 0 0 5.47 7.59c.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.65 7.65 0 0 1 4 0c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z"/></svg>Sign in with GitHub</a>`
    : '';
  const divider = githubEnabled && ownerTokenEnabled ? `<div class="divider"><span>or use owner token</span></div>` : '';
  const tokenForm = ownerTokenEnabled
    ? `<form method="post" action="/admin/login">
      <label for="token">Caller Token</label>
      <input id="token" name="token" type="password" required${githubEnabled ? '' : ' autofocus'} autocomplete="current-password" placeholder="Paste bearer token...">
      <button type="submit">Open Control Center</button>
    </form>`
    : '';

  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  ${ICON_LINK_TAGS}
  <title>${escapeHtml(serviceName)} — Admin Sign In</title>
  <style>
    :root { color-scheme: dark light; }
    body { font: 15px/1.55 system-ui, -apple-system, sans-serif; margin: 0; min-height: 100vh; display: grid; place-items: center; background: #0b1120; color: #e2e8f0; padding: 16px; }
    main { width: 100%; max-width: 420px; background: #1e293b; border: 1px solid #334155; border-radius: 14px; padding: 28px; box-shadow: 0 16px 40px rgba(0,0,0,.45); }
    h1 { margin: 0 0 6px; font-size: 1.25rem; color: #f8fafc; }
    p { margin: 0 0 18px; color: #94a3b8; font-size: 0.92rem; }
    label { display: block; font-size: 0.85rem; font-weight: 600; margin-bottom: 6px; color: #cbd5e1; }
    input { width: 100%; box-sizing: border-box; padding: 10px 12px; border-radius: 8px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; font: inherit; margin-bottom: 16px; }
    button { width: 100%; padding: 10px 16px; border-radius: 8px; border: 1px solid #3b82f6; background: #2563eb; color: #fff; font: inherit; font-weight: 600; cursor: pointer; }
    button:hover { background: #1d4ed8; }
    .gh-btn { display: flex; align-items: center; justify-content: center; gap: 8px; width: 100%; box-sizing: border-box; padding: 10px 16px; border-radius: 8px; border: 1px solid #475569; background: #24292f; color: #fff; text-decoration: none; font-weight: 600; margin-bottom: 14px; }
    .gh-btn:hover { background: #32383f; }
    .divider { display: flex; align-items: center; gap: 10px; color: #94a3b8; font-size: 0.8rem; margin: 4px 0 14px; }
    .divider::before, .divider::after { content: ""; flex: 1; border-top: 1px solid #334155; }
    .err { background: #450a0a; border: 1px solid #dc2626; color: #fecaca; padding: 10px 12px; border-radius: 8px; margin-bottom: 14px; font-size: 0.88rem; }
  </style>
</head>
<body>
  <main>
    <h1>${escapeHtml(serviceName)}</h1>
    <p>${
      githubEnabled
        ? 'Sign in with GitHub or your hub caller token (<code>CALLER_TOKEN</code>) to manage MCP OAuth grants and view hub telemetry.'
        : 'Sign in with your hub caller token (<code>CALLER_TOKEN</code>) to view live crawl &amp; MCP logs, inspect remote sites, and manage OAuth grants.'
    }</p>
    ${err}
    ${ghBlock}
    ${divider}
    ${tokenForm}
  </main>
</body>
</html>`;
}
