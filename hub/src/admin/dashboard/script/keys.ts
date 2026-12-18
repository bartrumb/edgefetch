/** The admin API helper, caller keys and node tokens. */
export const KEYS_SCRIPT = `    let policyCardsLoaded = false;
    async function adminApi(method, path, body) {
      const init = { method, headers: { 'accept': 'application/json' } };
      if (method !== 'GET') {
        init.headers['content-type'] = 'application/json';
        init.headers['x-csrf-token'] = CSRF;
        init.body = JSON.stringify(body || {});
      }
      const res = await fetch(path, init);
      let out = {};
      try { out = await res.json(); } catch {}
      return { status: res.status, out };
    }

    function keyInfoHtml(s) {
      const i = s && s.info;
      if (!i) return '';
      const id = 'key-pop-' + String(s.name).replace(/[^A-Za-z0-9_]/g, '');
      const link = (typeof i.url === 'string' && i.url.indexOf('https://') === 0)
        ? ' <a href="' + esc(i.url) + '" target="_blank" rel="noopener noreferrer">' + esc(i.url.replace(/^https:[/][/]/, '')) + '</a>'
        : '';
      return '<span class="key-info"><button type="button" data-key-info aria-expanded="false" aria-controls="' + id + '" aria-label="About ' + esc(s.name) + '">i</button>' +
        '<span class="key-pop" id="' + id + '" role="tooltip"><dl>' +
        '<dt>What it does</dt><dd>' + esc(i.what) + '</dd>' +
        '<dt>Benefit</dt><dd>' + esc(i.benefit) + '</dd>' +
        '<dt>Where to get it</dt><dd>' + esc(i.obtain) + link + '</dd>' +
        '</dl></span></span>';
    }

    document.addEventListener('click', (ev) => {
      const btn = ev.target.closest ? ev.target.closest('[data-key-info]') : null;
      document.querySelectorAll('.key-info.open').forEach((n) => {
        if (!btn || n !== btn.parentElement) { n.classList.remove('open'); const b = n.querySelector('[data-key-info]'); if (b) b.setAttribute('aria-expanded', 'false'); }
      });
      if (btn) {
        const wrap = btn.parentElement;
        const open = wrap.classList.toggle('open');
        btn.setAttribute('aria-expanded', open ? 'true' : 'false');
      }
    });
    document.addEventListener('keydown', (ev) => {
      if (ev.key === 'Escape') document.querySelectorAll('.key-info.open').forEach((n) => n.classList.remove('open'));
    });

    const callerKeysById = new Map();
    const LEGACY_TOKEN_LABELS = { caller_token: 'CALLER_TOKEN', caller_token_previous: 'CALLER_TOKEN_PREVIOUS', mcp_token: 'MCP_TOKEN' };
    async function loadCallerKeysCard() {
      const tbody = el('caller-keys-tbody');
      const { status, out } = await adminApi('GET', '/admin/api/caller-keys');
      if (status === 403) { el('caller-keys-card').style.display = 'none'; return; }
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="8" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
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
          '<td>' + esc(k.name) + '</td>' +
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
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="5" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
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
      const { out } = await adminApi('POST', '/admin/api/caller-keys', { name, scopes });
      if (!out.ok) { el('caller-keys-status').textContent = 'Error: ' + (out.message || out.error); return; }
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
        const { out } = await adminApi('PATCH', '/admin/api/caller-keys/' + encodeURIComponent(id), { name: name.trim() });
        el('caller-keys-status').textContent = out.ok ? ('Renamed to "' + out.name + '".') : ('Error: ' + (out.message || out.error));
        loadCallerKeysCard();
        return;
      }
      const btn = ev.target.closest('[data-caller-key-revoke]');
      if (!btn) return;
      const id = btn.getAttribute('data-caller-key-revoke');
      const cur = callerKeysById.get(id);
      const name = cur ? cur.name : id;
      if (!confirm('Revoke "' + name + '"? Callers using it get 401 right away. This cannot be undone.')) return;
      const { out } = await adminApi('DELETE', '/admin/api/caller-keys/' + encodeURIComponent(id));
      el('caller-keys-status').textContent = out.ok ? ('Revoked "' + name + '".') : ('Error: ' + (out.message || out.error));
      el('caller-key-new-value').textContent = '';
      el('caller-key-new').style.display = 'none';
      loadCallerKeysCard();
    });
    el('caller-keys-refresh-btn').addEventListener('click', () => loadCallerKeysCard());

    const NODE_SITE_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/;
    function hideNewNodeToken() {
      el('node-token-new-value').textContent = '';
      el('node-token-new').style.display = 'none';
    }
    async function loadNodeTokensCard() {
      const tbody = el('node-tokens-tbody');
      const { status, out } = await adminApi('GET', '/admin/api/node-tokens');
      if (status === 403) { el('node-tokens-card').style.display = 'none'; return; }
      if (status !== 200 || !out.ok) {
        tbody.innerHTML = '<tr><td colspan="4" class="muted">' + esc(out.error || ('HTTP ' + status)) + '</td></tr>';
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
      const { out } = await adminApi('POST', '/admin/api/node-tokens', { siteId });
      if (!out.ok) { el('node-tokens-status').textContent = 'Error: ' + (out.message || out.error); return; }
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
      const { out } = await adminApi('DELETE', '/admin/api/node-tokens/' + encodeURIComponent(siteId));
      el('node-tokens-status').textContent = out.ok ? ('Revoked the token for "' + siteId + '".') : ('Error: ' + (out.message || out.error));
      hideNewNodeToken();
      loadNodeTokensCard();
    });
    el('node-tokens-refresh-btn').addEventListener('click', () => loadNodeTokensCard());`;
