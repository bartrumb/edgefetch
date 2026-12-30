async function loadRobotsBypassCard() {
  if (!el('robots-bypass-card')) return;
  const { status, out } = await adminApi('GET', '/admin/settings/robots-bypass');
  if (status === 401) { location.reload(); return; }
  const envBox = el('robots-bypass-env-chips');
  const inp = el('robots-bypass-input');
  const cnt = el('robots-bypass-count');
  if (status === 403) { el('robots-bypass-card').style.display = 'none'; return; }
  if (status !== 200 || !out.ok) {
    envBox.innerHTML = '<span class="muted">' + esc(apiErr(status, out)) + '</span>';
    return;
  }
  const envHosts = Array.isArray(out.envHosts) ? out.envHosts : [];
  const adminHosts = Array.isArray(out.adminHosts) ? out.adminHosts : [];
  const effectiveHosts = Array.isArray(out.effectiveHosts) ? out.effectiveHosts : [];
  cnt.textContent = effectiveHosts.length + ' effective';
  envBox.innerHTML = envHosts.length
    ? envHosts.map((h) => '<span class="chip"><code>' + esc(h) + '</code> <span class="muted">Configured via environment / add-on</span></span>').join(' ')
    : '<span class="muted">None configured via environment / add-on.</span>';
  inp.value = adminHosts.join('\n');
  if (out.updatedAt) {
    el('robots-bypass-status').textContent = 'Last updated ' + relTime(out.updatedAt) + (out.updatedBy ? (' by ' + out.updatedBy) : '') + '.';
  }
}

if (el('robots-bypass-form')) {
  el('robots-bypass-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const raw = el('robots-bypass-input').value || '';
    const hosts = raw.split(/[\r\n,]+/).map((s) => s.trim()).filter(Boolean);
    const saveBtn = el('robots-bypass-save-btn');
    saveBtn.disabled = true;
    try {
      const { status, out } = await adminApi('PUT', '/admin/settings/robots-bypass', { hosts });
      if (status === 401) { location.reload(); return; }
      if (status >= 200 && status < 400 && out.ok) {
        el('robots-bypass-status').textContent = 'Saved (' + ((out.effectiveHosts || []).length) + ' effective host(s)).';
        await loadRobotsBypassCard();
      } else {
        el('robots-bypass-status').textContent = 'Error: ' + apiErr(status, out);
      }
    } finally {
      saveBtn.disabled = false;
    }
  });
}
if (el('robots-bypass-refresh-btn')) {
  el('robots-bypass-refresh-btn').addEventListener('click', () => loadRobotsBypassCard());
}
