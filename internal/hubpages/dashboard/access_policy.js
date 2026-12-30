async function loadPolicyCard() {
  const { status, out } = await adminApi('GET', '/admin/api/policies');
  if (status === 401) { location.reload(); return; }
  const tbody = el('policy-tbody');
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="5" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  const users = (lastStateData && Array.isArray(lastStateData.users)) ? lastStateData.users : [];
  const subjSel = el('pol-subject');
  const current = subjSel.value;
  subjSel.innerHTML = '<option value="*">* (everyone)</option>' + users.map((u) =>
    '<option value="' + esc(u.userId) + '">' + esc(u.githubLogin ? '@' + u.githubLogin + ' (' + u.userId + ')' : u.userId) + '</option>').join('');
  if (current) subjSel.value = current;
  const opts = [];
  (out.toolNames || []).forEach((t) => opts.push('tool:' + t));
  opts.push('tool:*');
  (out.routeHints || []).forEach((r) => opts.push('route:' + r));
  el('pol-resource-list').innerHTML = opts.map((o) => '<option value="' + esc(o) + '"></option>').join('');
  const rules = Array.isArray(out.rules) ? out.rules : [];
  el('policy-count').textContent = rules.length;
  tbody.innerHTML = rules.length ? rules.map((r) =>
    '<tr>' +
      '<td><code>' + esc(r.subject) + '</code></td>' +
      '<td><code>' + esc(r.resource) + '</code></td>' +
      '<td><span class="badge ' + (r.effect === 'deny' ? 'lvl-error' : 'lvl-info') + '">' + esc(r.effect) + '</span></td>' +
      '<td>' + esc(relTime(r.updatedAt)) + ' <span class="muted">by ' + esc(r.updatedBy) + '</span></td>' +
      '<td><button type="button" class="danger" data-policy-del-subject="' + esc(r.subject) + '" data-policy-del-resource="' + esc(r.resource) + '">Delete</button></td>' +
    '</tr>').join('') : '<tr><td colspan="5" class="muted">No rules: defaults apply.</td></tr>';
}

el('policy-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const { status, out } = await adminApi('POST', '/admin/api/policies', {
    subject: el('pol-subject').value,
    resource: el('pol-resource').value.trim(),
    effect: el('pol-effect').value,
  });
  if (status === 401) { location.reload(); return; }
  const ok = status >= 200 && status < 400 && out.ok;
  el('policy-status').textContent = ok ? 'Rule saved.' : ('Error: ' + apiErr(status, out));
  if (ok) el('pol-resource').value = '';
  loadPolicyCard();
});
el('policy-tbody').addEventListener('click', async (ev) => {
  const btn = ev.target.closest('[data-policy-del-subject]');
  if (!btn) return;
  const { status, out } = await adminApi('DELETE', '/admin/api/policies', {
    subject: btn.getAttribute('data-policy-del-subject'),
    resource: btn.getAttribute('data-policy-del-resource'),
  });
  if (status === 401) { location.reload(); return; }
  el('policy-status').textContent = (status >= 200 && status < 400 && out.ok) ? 'Rule deleted.' : ('Error: ' + apiErr(status, out));
  loadPolicyCard();
});
