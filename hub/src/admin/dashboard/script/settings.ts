/** Secrets, robots.txt bypass, access policy and sharing cards. */
export const SETTINGS_SCRIPT = `    async function loadSecretsCard() {
      const { status, out } = await adminApi('GET', '/admin/api/secrets');
      const tbody = el('secrets-tbody');
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="6" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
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
        const { out } = await adminApi('POST', '/admin/api/secrets', { name, value });
        if (inp) inp.value = '';
        el('secrets-status').textContent = out.ok ? (name + ' saved (fingerprint ' + out.fingerprint + ').') : ('Error: ' + (out.message || out.error));
        loadSecretsCard();
      } else if (clearBtn) {
        const name = clearBtn.getAttribute('data-secret-clear');
        if (!confirm('Clear the override for ' + name + '? The deployment env value (if any) applies again.')) return;
        const { out } = await adminApi('DELETE', '/admin/api/secrets/' + encodeURIComponent(name));
        el('secrets-status').textContent = out.ok ? (name + ' override cleared.') : ('Error: ' + (out.message || out.error));
        loadSecretsCard();
      }
    });
    el('secrets-refresh-btn').addEventListener('click', () => loadSecretsCard());

    async function loadRobotsBypassCard() {
      if (!el('robots-bypass-card')) return;
      const { status, out } = await adminApi('GET', '/admin/settings/robots-bypass');
      const envBox = el('robots-bypass-env-chips');
      const inp = el('robots-bypass-input');
      const cnt = el('robots-bypass-count');
      if (status === 403) { el('robots-bypass-card').style.display = 'none'; return; }
      if (status !== 200 || !out.ok) {
        envBox.innerHTML = '<span class="muted">' + esc(out.message || out.error || ('HTTP ' + status)) + '</span>';
        return;
      }
      const envHosts = Array.isArray(out.envHosts) ? out.envHosts : [];
      const adminHosts = Array.isArray(out.adminHosts) ? out.adminHosts : [];
      const effectiveHosts = Array.isArray(out.effectiveHosts) ? out.effectiveHosts : [];
      cnt.textContent = effectiveHosts.length + ' effective';
      envBox.innerHTML = envHosts.length
        ? envHosts.map((h) => '<span class="chip"><code>' + esc(h) + '</code> <span class="muted">Configured via environment / add-on</span></span>').join(' ')
        : '<span class="muted">None configured via environment / add-on.</span>';
      inp.value = adminHosts.join('\\n');
      if (out.updatedAt) {
        el('robots-bypass-status').textContent = 'Last updated ' + relTime(out.updatedAt) + (out.updatedBy ? (' by ' + out.updatedBy) : '') + '.';
      }
    }

    if (el('robots-bypass-form')) {
      el('robots-bypass-form').addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const raw = el('robots-bypass-input').value || '';
        const hosts = raw.split(/[\\r\\n,]+/).map((s) => s.trim()).filter(Boolean);
        const saveBtn = el('robots-bypass-save-btn');
        saveBtn.disabled = true;
        try {
          const { out } = await adminApi('PUT', '/admin/settings/robots-bypass', { hosts });
          if (out.ok) {
            el('robots-bypass-status').textContent = 'Saved (' + ((out.effectiveHosts || []).length) + ' effective host(s)).';
            await loadRobotsBypassCard();
          } else {
            el('robots-bypass-status').textContent = 'Error: ' + (out.message || out.error || 'validation failed');
          }
        } finally {
          saveBtn.disabled = false;
        }
      });
    }
    if (el('robots-bypass-refresh-btn')) {
      el('robots-bypass-refresh-btn').addEventListener('click', () => loadRobotsBypassCard());
    }

    async function loadPolicyCard() {
      const { status, out } = await adminApi('GET', '/admin/api/policies');
      const tbody = el('policy-tbody');
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="5" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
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
      const { out } = await adminApi('POST', '/admin/api/policies', {
        subject: el('pol-subject').value,
        resource: el('pol-resource').value.trim(),
        effect: el('pol-effect').value,
      });
      el('policy-status').textContent = out.ok ? 'Rule saved.' : ('Error: ' + (out.message || out.error));
      if (out.ok) el('pol-resource').value = '';
      loadPolicyCard();
    });
    el('policy-tbody').addEventListener('click', async (ev) => {
      const btn = ev.target.closest('[data-policy-del-subject]');
      if (!btn) return;
      const { out } = await adminApi('DELETE', '/admin/api/policies', {
        subject: btn.getAttribute('data-policy-del-subject'),
        resource: btn.getAttribute('data-policy-del-resource'),
      });
      el('policy-status').textContent = out.ok ? 'Rule deleted.' : ('Error: ' + (out.message || out.error));
      loadPolicyCard();
    });

    async function loadSharingCard() {
      const { status, out } = await adminApi('GET', '/admin/api/mcp/shares');
      const tbody = el('sharing-tbody');
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="3" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
        return;
      }
      const servers = Array.isArray(out.servers) ? out.servers : [];
      const shares = Array.isArray(out.shares) ? out.shares : [];
      tbody.innerHTML = servers.length ? servers.map((srv) => {
        const mine = shares.filter((sh) => sh.slug === srv.slug);
        const chips = mine.length ? mine.map((sh) =>
          '<span class="chip"><code>' + esc(sh.subject === '*' ? 'everyone' : sh.subject) + '</code> ' +
          '<button type="button" class="danger" data-share-del-slug="' + esc(srv.slug) + '" data-share-del-subject="' + esc(sh.subject) + '" style="padding:1px 6px;font-size:0.7rem">Unshare</button></span>').join(' ') : '<span class="muted">not shared</span>';
        return '<tr>' +
          '<td><strong>' + esc(srv.name) + '</strong> <span class="muted"><code>' + esc(srv.slug) + '</code></span></td>' +
          '<td>' + chips + '</td>' +
          '<td style="display:flex;gap:6px;flex-wrap:wrap;align-items:center">' +
            '<button type="button" data-share-everyone="' + esc(srv.slug) + '" style="padding:4px 8px;font-size:0.75rem">Share with everyone</button>' +
            '<input type="text" data-share-user-input="' + esc(srv.slug) + '" placeholder="user id (e.g. gh_123)" style="min-width:140px">' +
            '<button type="button" class="primary" data-share-user="' + esc(srv.slug) + '" style="padding:4px 8px;font-size:0.75rem">Share</button>' +
          '</td>' +
        '</tr>';
      }).join('') : '<tr><td colspan="3" class="muted">No connected servers to share.</td></tr>';
      const allWrap = el('sharing-all-wrap');
      if (Array.isArray(out.allShares)) {
        allWrap.style.display = 'block';
        el('sharing-all-tbody').innerHTML = out.allShares.length ? out.allShares.map((sh) =>
          '<tr><td><code>' + esc(sh.ownerUserId) + '</code></td><td><code>' + esc(sh.slug) + '</code></td><td><code>' + esc(sh.subject) + '</code></td>' +
          '<td><button type="button" class="danger" data-share-del-owner="' + esc(sh.ownerUserId) + '" data-share-del-slug="' + esc(sh.slug) + '" data-share-del-subject="' + esc(sh.subject) + '">Remove</button></td></tr>').join('')
          : '<tr><td colspan="4" class="muted">No shares yet.</td></tr>';
      } else {
        allWrap.style.display = 'none';
      }
    }

    async function onSharingClick(ev) {
      const everyone = ev.target.closest('[data-share-everyone]');
      const userBtn = ev.target.closest('[data-share-user]');
      const delBtn = ev.target.closest('[data-share-del-slug]');
      let res = null;
      if (everyone) {
        res = await adminApi('POST', '/admin/api/mcp/shares', { slug: everyone.getAttribute('data-share-everyone'), subject: '*' });
      } else if (userBtn) {
        const slug = userBtn.getAttribute('data-share-user');
        const inp = document.querySelector('[data-share-user-input="' + CSS.escape(slug) + '"]');
        const subject = inp ? inp.value.trim() : '';
        if (!subject) { el('sharing-status').textContent = 'Enter a user id to share with.'; return; }
        res = await adminApi('POST', '/admin/api/mcp/shares', { slug, subject });
      } else if (delBtn) {
        const body = { slug: delBtn.getAttribute('data-share-del-slug'), subject: delBtn.getAttribute('data-share-del-subject') };
        const owner = delBtn.getAttribute('data-share-del-owner');
        if (owner) body.ownerUserId = owner;
        res = await adminApi('DELETE', '/admin/api/mcp/shares', body);
      }
      if (!res) return;
      el('sharing-status').textContent = res.out.ok ? 'Sharing updated.' : ('Error: ' + (res.out.message || res.out.error));
      loadSharingCard();
    }
    el('sharing-tbody').addEventListener('click', onSharingClick);
    el('sharing-all-tbody').addEventListener('click', onSharingClick);

    function loadPolicyCards(data) {
      if (policyCardsLoaded) return;
      policyCardsLoaded = true;
      const isOwner = Boolean(data && data.viewer && data.viewer.role === 'owner');
      el('secrets-card').style.display = isOwner ? 'block' : 'none';
      if (el('robots-bypass-card')) el('robots-bypass-card').style.display = isOwner ? 'block' : 'none';
      el('policy-card').style.display = isOwner ? 'block' : 'none';
      el('caller-keys-card').style.display = isOwner ? 'block' : 'none';
      el('node-tokens-card').style.display = isOwner ? 'block' : 'none';
      if (isOwner) {
        loadCallerKeysCard();
        loadNodeTokensCard();
        loadSecretsCard();
        loadRobotsBypassCard();
        loadPolicyCard();
      }
      loadSharingCard();
    }`;
