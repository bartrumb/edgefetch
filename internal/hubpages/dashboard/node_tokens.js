const NODE_SITE_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/;
function hideNewNodeToken() {
  el('node-token-new-value').textContent = '';
  el('node-token-new').style.display = 'none';
}
async function loadNodeTokensCard() {
  const tbody = el('node-tokens-tbody');
  const { status, out } = await adminApi('GET', '/admin/api/node-tokens');
  if (status === 401) { location.reload(); return; }
  if (status === 403) { el('node-tokens-card').style.display = 'none'; return; }
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="4" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  const tokens = Array.isArray(out.tokens) ? out.tokens : [];
  el('node-tokens-count').textContent = String(tokens.length);
  tbody.innerHTML = tokens.map((t) =>
    '<tr>' +
      '<td><code>' + esc(t.siteId) + '</code></td>' +
      '<td><code>' + esc(t.prefix) + '…</code></td>' +
      '<td>' + esc(relTime(t.createdAt)) + ' <span class="muted">by ' + esc(t.createdBy) + '</span></td>' +
      '<td style="white-space:nowrap">' +
        '<button type="button" data-node-token-rotate="' + esc(t.siteId) + '" style="padding:2px 8px;font-size:0.75rem">Rotate</button> ' +
        '<button type="button" class="danger" data-node-token-revoke="' + esc(t.siteId) + '" style="padding:2px 8px;font-size:0.75rem">Revoke</button>' +
      '</td>' +
    '</tr>').join('') || '<tr><td colspan="4" class="muted">No dashboard tokens yet. Nodes use the AGENT_TOKENS secret until you generate some.</td></tr>';
}
async function issueNodeToken(siteId, rotating) {
  if (!NODE_SITE_RE.test(siteId)) {
    el('node-tokens-status').textContent = 'Site ID: lowercase letters, digits, "-" or "_", up to 32 characters.';
    return;
  }
  if (rotating && !confirm('Rotate the token for "' + siteId + '"? The node is disconnected and must be given the new token.')) return;
  const { status, out } = await adminApi('POST', '/admin/api/node-tokens', { siteId });
  if (status === 401) { location.reload(); return; }
  if (status < 200 || status >= 400 || !out.ok) { el('node-tokens-status').textContent = 'Error: ' + apiErr(status, out); return; }
  el('node-token-new-site').textContent = out.siteId;
  el('node-token-new-site-hint').textContent = out.siteId;
  el('node-token-new-value').textContent = out.token;
  el('node-token-new').style.display = 'block';
  el('node-tokens-status').textContent = (out.rotated ? 'Rotated' : 'Created') + ' the token for "' + out.siteId + '".';
  el('node-token-site').value = '';
  loadNodeTokensCard();
}
el('node-token-create-btn').addEventListener('click', () => {
  const siteId = el('node-token-site').value.trim().toLowerCase();
  issueNodeToken(siteId, false);
});
el('node-token-copy-btn').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText(el('node-token-new-value').textContent || ''); el('node-tokens-status').textContent = 'Token copied.'; } catch { el('node-tokens-status').textContent = 'Copy failed; select the token and copy it.'; }
});
// Drop the only copy of the token from the page once the owner has saved it.
el('node-token-hide-btn').addEventListener('click', () => hideNewNodeToken());
el('node-tokens-tbody').addEventListener('click', async (ev) => {
  const rot = ev.target.closest('[data-node-token-rotate]');
  if (rot) { hideNewNodeToken(); issueNodeToken(rot.getAttribute('data-node-token-rotate'), true); return; }
  const btn = ev.target.closest('[data-node-token-revoke]');
  if (!btn) return;
  const siteId = btn.getAttribute('data-node-token-revoke');
  if (!confirm('Revoke the token for "' + siteId + '"? The node is disconnected right away and cannot reconnect with it.')) return;
  const { status, out } = await adminApi('DELETE', '/admin/api/node-tokens/' + encodeURIComponent(siteId));
  if (status === 401) { location.reload(); return; }
  el('node-tokens-status').textContent = (status >= 200 && status < 400 && out.ok) ? ('Revoked the token for "' + siteId + '".') : ('Error: ' + apiErr(status, out));
  hideNewNodeToken();
  loadNodeTokensCard();
});
el('node-tokens-refresh-btn').addEventListener('click', () => loadNodeTokensCard());
