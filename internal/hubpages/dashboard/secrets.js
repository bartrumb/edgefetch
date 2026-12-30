async function loadSecretsCard() {
  const { status, out } = await adminApi('GET', '/admin/api/secrets');
  if (status === 401) { location.reload(); return; }
  const tbody = el('secrets-tbody');
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="6" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  el('secrets-vault-banner').style.display = out.vaultConfigured ? 'none' : 'block';
  const rows = Array.isArray(out.secrets) ? out.secrets : [];
  tbody.innerHTML = rows.map((s) => {
    const kind = !s.managed ? 'bootstrap' : (s.secret ? 'secret' : 'plain config');
    const kindCls = !s.managed ? 'lvl-warn' : (s.secret ? 'lvl-info' : 'cat');
    const shown = s.secret ? (s.fingerprint ? '<code>' + esc(s.fingerprint) + '</code>' : '<span class="muted">—</span>') : (s.value ? '<code>' + esc(s.value) + '</code>' : '<span class="muted">—</span>');
    const updated = s.updatedAt ? esc(relTime(s.updatedAt)) + (s.updatedBy ? ' <span class="muted">by ' + esc(s.updatedBy) + '</span>' : '') : '<span class="muted">—</span>';
    let action = '<span class="muted">set via deployment</span>';
    if (s.managed) {
      action = '<div style="display:flex;gap:6px;flex-wrap:wrap;align-items:center">' +
        '<input type="' + (s.secret ? 'password' : 'text') + '" autocomplete="new-password" data-secret-input="' + esc(s.name) + '" placeholder="' + (s.source === 'unset' ? 'Set value' : 'New value') + '" style="min-width:180px">' +
        '<button type="button" class="primary" data-secret-save="' + esc(s.name) + '" style="padding:4px 8px;font-size:0.75rem"' + (out.vaultConfigured ? '' : ' disabled') + '>Save</button>' +
        (s.source === 'override' ? '<button type="button" class="danger" data-secret-clear="' + esc(s.name) + '"' + (out.vaultConfigured ? '' : ' disabled') + '>Clear override</button>' : '') +
        '</div>';
    }
    return '<tr>' +
      '<td><code>' + esc(s.name) + '</code>' + keyInfoHtml(s) + '</td>' +
      '<td><span class="badge ' + kindCls + '">' + esc(kind) + '</span></td>' +
      '<td>' + esc(s.source) + '</td>' +
      '<td>' + shown + '</td>' +
      '<td>' + updated + '</td>' +
      '<td>' + action + '</td>' +
    '</tr>';
  }).join('') || '<tr><td colspan="6" class="muted">No secrets reported.</td></tr>';
}

el('secrets-tbody').addEventListener('click', async (ev) => {
  const saveBtn = ev.target.closest('[data-secret-save]');
  const clearBtn = ev.target.closest('[data-secret-clear]');
  if (saveBtn) {
    const name = saveBtn.getAttribute('data-secret-save');
    const inp = document.querySelector('[data-secret-input="' + CSS.escape(name) + '"]');
    const value = inp ? inp.value : '';
    if (!value.trim()) { el('secrets-status').textContent = 'Enter a value for ' + name + ' first.'; return; }
    const { status, out } = await adminApi('POST', '/admin/api/secrets', { name, value });
    if (status === 401) { location.reload(); return; }
    if (inp) inp.value = '';
    el('secrets-status').textContent = (status >= 200 && status < 400 && out.ok) ? (name + ' saved (fingerprint ' + out.fingerprint + ').') : ('Error: ' + apiErr(status, out));
    loadSecretsCard();
  } else if (clearBtn) {
    const name = clearBtn.getAttribute('data-secret-clear');
    if (!confirm('Clear the override for ' + name + '? The deployment env value (if any) applies again.')) return;
    const { status, out } = await adminApi('DELETE', '/admin/api/secrets/' + encodeURIComponent(name));
    if (status === 401) { location.reload(); return; }
    el('secrets-status').textContent = (status >= 200 && status < 400 && out.ok) ? (name + ' override cleared.') : ('Error: ' + apiErr(status, out));
    loadSecretsCard();
  }
});
el('secrets-refresh-btn').addEventListener('click', () => loadSecretsCard());
