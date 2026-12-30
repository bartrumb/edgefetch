const callerKeysById = new Map();
const LEGACY_TOKEN_LABELS = { caller_token: 'CALLER_TOKEN', caller_token_previous: 'CALLER_TOKEN_PREVIOUS', mcp_token: 'MCP_TOKEN' };
async function loadCallerKeysCard() {
  const tbody = el('caller-keys-tbody');
  const { status, out } = await adminApi('GET', '/admin/api/caller-keys');
  if (status === 401) { location.reload(); return; }
  if (status === 403) { el('caller-keys-card').style.display = 'none'; return; }
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="8" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  const keys = Array.isArray(out.keys) ? out.keys : [];
  callerKeysById.clear();
  for (const k of keys) callerKeysById.set(k.id, k);
  el('caller-keys-count').textContent = String(keys.filter((k) => !k.revokedAt).length);
  tbody.innerHTML = keys.map((k) => {
    const st = k.revokedAt
      ? '<span class="badge lvl-warn">revoked</span> <span class="muted">' + esc(relTime(k.revokedAt)) + (k.revokedBy ? ' by ' + esc(k.revokedBy) : '') + '</span>'
      : '<span class="badge lvl-info">active</span>';
    const act = k.revokedAt ? '' :
      '<button type="button" data-caller-key-rename="' + esc(k.id) + '" style="padding:2px 8px;font-size:0.75rem">Rename</button> ' +
      '<button type="button" class="danger" data-caller-key-revoke="' + esc(k.id) + '" style="padding:2px 8px;font-size:0.75rem">Revoke</button>';
    const last = k.lastUsedAt
      ? esc(relTime(k.lastUsedAt)) + (k.lastUsedRoute ? ' <code class="muted">' + esc(k.lastUsedRoute) + '</code>' : '')
      : '<span class="muted">never</span>';
    return '<tr>' +
      '<td>' + esc(k.name) + '<div class="muted" title="The name of this key in the activity log"><code>key:' + esc(k.id) + '</code></div></td>' +
      '<td><code>ef_' + esc(k.prefix) + '_…</code></td>' +
      '<td>' + (k.scopes || []).map((sc) => '<code>' + esc(sc) + '</code>').join(' ') + '</td>' +
      '<td>' + esc(relTime(k.createdAt)) + ' <span class="muted">by ' + esc(k.createdBy) + '</span></td>' +
      '<td>' + last + '</td>' +
      '<td>' + esc(String(k.useCount || 0)) + '</td>' +
      '<td>' + st + '</td>' +
      '<td style="white-space:nowrap">' + act + '</td>' +
    '</tr>';
  }).join('') || '<tr><td colspan="8" class="muted">No caller keys yet. Callers use CALLER_TOKEN until you create some.</td></tr>';
  const legacy = Array.isArray(out.legacy) ? out.legacy : [];
  el('caller-tokens-legacy-tbody').innerHTML = legacy.map((u) =>
    '<tr>' +
      '<td><code>' + esc(LEGACY_TOKEN_LABELS[u.kind] || u.kind) + '</code></td>' +
      '<td>' + (u.lastUsedAt ? esc(relTime(u.lastUsedAt)) : '<span class="muted">never</span>') + '</td>' +
      '<td>' + (u.lastUsedRoute ? '<code>' + esc(u.lastUsedRoute) + '</code>' : '') + '</td>' +
      '<td>' + esc(String(u.useCount || 0)) + '</td>' +
    '</tr>').join('') || '<tr><td colspan="4" class="muted">No usage recorded.</td></tr>';
  if (el('caller-key-events').open) loadCallerKeyEvents();
}

async function loadCallerKeyEvents() {
  const tbody = el('caller-key-events-tbody');
  const { status, out } = await adminApi('GET', '/admin/api/caller-keys/events?limit=100');
  if (status === 401) { location.reload(); return; }
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="5" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  const events = Array.isArray(out.events) ? out.events : [];
  tbody.innerHTML = events.map((e) => {
    const k = callerKeysById.get(e.keyId);
    return '<tr>' +
      '<td>' + esc(relTime(e.at)) + '</td>' +
      '<td>' + (k ? esc(k.name) + ' ' : '') + '<code class="muted">ef_' + esc(e.prefix) + '_…</code></td>' +
      '<td>' + esc(String(e.event).replace('_', ' ')) + '</td>' +
      '<td>' + esc(e.actor || '') + '</td>' +
      '<td>' + esc(e.detail || '') + '</td>' +
    '</tr>';
  }).join('') || '<tr><td colspan="5" class="muted">No events yet.</td></tr>';
}

el('caller-key-events').addEventListener('toggle', () => { if (el('caller-key-events').open) loadCallerKeyEvents(); });
el('caller-key-create-btn').addEventListener('click', async () => {
  const name = el('caller-key-name').value.trim();
  if (!name) { el('caller-keys-status').textContent = 'Give the key a name first.'; return; }
  const scopes = Array.from(document.querySelectorAll('[data-caller-key-scope]')).filter((c) => c.checked).map((c) => c.getAttribute('data-caller-key-scope'));
  if (scopes.length === 0) { el('caller-keys-status').textContent = 'Pick at least one scope.'; return; }
  const { status, out } = await adminApi('POST', '/admin/api/caller-keys', { name, scopes });
  if (status === 401) { location.reload(); return; }
  if (status < 200 || status >= 400 || !out.ok) { el('caller-keys-status').textContent = 'Error: ' + apiErr(status, out); return; }
  el('caller-key-name').value = '';
  el('caller-key-new-value').textContent = out.key;
  el('caller-key-new').style.display = 'block';
  el('caller-keys-status').textContent = 'Created "' + out.name + '" (ef_' + out.prefix + '_…).';
  loadCallerKeysCard();
});
el('caller-key-copy-btn').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText(el('caller-key-new-value').textContent || ''); el('caller-keys-status').textContent = 'Key copied.'; } catch { el('caller-keys-status').textContent = 'Copy failed; select the key and copy it.'; }
});
el('caller-key-hide-btn').addEventListener('click', () => {
  // Drop the only copy of the key from the page once the owner has saved it.
  el('caller-key-new-value').textContent = '';
  el('caller-key-new').style.display = 'none';
});
el('caller-keys-tbody').addEventListener('click', async (ev) => {
  const renameBtn = ev.target.closest('[data-caller-key-rename]');
  if (renameBtn) {
    const id = renameBtn.getAttribute('data-caller-key-rename');
    const cur = callerKeysById.get(id);
    const name = prompt('New name for "' + (cur ? cur.name : id) + '":', cur ? cur.name : '');
    if (name === null || !name.trim()) return;
    const { status, out } = await adminApi('PATCH', '/admin/api/caller-keys/' + encodeURIComponent(id), { name: name.trim() });
    if (status === 401) { location.reload(); return; }
    el('caller-keys-status').textContent = (status >= 200 && status < 400 && out.ok) ? ('Renamed to "' + out.name + '".') : ('Error: ' + apiErr(status, out));
    loadCallerKeysCard();
    return;
  }
  const btn = ev.target.closest('[data-caller-key-revoke]');
  if (!btn) return;
  const id = btn.getAttribute('data-caller-key-revoke');
  const cur = callerKeysById.get(id);
  const name = cur ? cur.name : id;
  if (!confirm('Revoke "' + name + '"? Callers using it get 401 right away. This cannot be undone.')) return;
  const { status, out } = await adminApi('DELETE', '/admin/api/caller-keys/' + encodeURIComponent(id));
  if (status === 401) { location.reload(); return; }
  el('caller-keys-status').textContent = (status >= 200 && status < 400 && out.ok) ? ('Revoked "' + name + '".') : ('Error: ' + apiErr(status, out));
  el('caller-key-new-value').textContent = '';
  el('caller-key-new').style.display = 'none';
  loadCallerKeysCard();
});
el('caller-keys-refresh-btn').addEventListener('click', () => loadCallerKeysCard());
