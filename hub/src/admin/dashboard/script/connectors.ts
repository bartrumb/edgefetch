/** MCP connectors: the table, the connect form and the registry search. */
export const CONNECTORS_SCRIPT = `    let lastRegistryResults = [];
    let currentManifestHeaders = [];

    function renderMcpConnectors(servers, vaultConfigured) {
      el('mcp-conn-count').textContent = servers.length;
      const pill = el('vault-status-pill');
      pill.textContent = vaultConfigured ? 'AES-256-GCM Ready' : 'VAULT_MASTER_KEY Unset';
      pill.style.background = vaultConfigured ? '#064e3b' : '#78350f';
      pill.style.borderColor = vaultConfigured ? '#059669' : '#d97706';
      pill.style.color = vaultConfigured ? '#6ee7b7' : '#fde68a';

      const tbody = el('mcp-conn-tbody');
      if (!servers.length) {
        tbody.innerHTML = '<tr><td colspan="6" class="muted">No downstream MCP connectors configured yet. Search the Registry below to add auth.</td></tr>';
        return;
      }
      tbody.innerHTML = servers.map((s) => {
        const badge = s.authSummary?.maskedBadge || s.authType;
        const doms = (s.domains || []).map((d) => '<code>' + esc(d) + '</code>').join(', ') || '—';
        return '<tr>' +
          '<td><strong>' + esc(s.name) + '</strong><div class="muted"><code>' + esc(s.slug) + '</code> &middot; ' + esc(s.remoteOrigin) + '</div></td>' +
          '<td><span class="badge lvl-info">' + esc(badge) + '</span></td>' +
          '<td>' + doms + '</td>' +
          '<td><strong>' + Number(s.toolCount || 0) + '</strong> tools</td>' +
          '<td>' + esc(s.lastVerifiedAt ? relTime(s.lastVerifiedAt) : 'unverified') + '</td>' +
          '<td style="display:flex;gap:6px;flex-wrap:wrap">' +
            '<button type="button" data-mcp-retest="' + esc(s.slug) + '" style="padding:4px 8px;font-size:0.75rem">Test tools/list</button>' +
            '<button type="button" data-mcp-rotate="' + esc(s.slug) + '" style="padding:4px 8px;font-size:0.75rem">Rotate Auth</button>' +
            '<button type="button" class="danger" data-mcp-disconnect="' + esc(s.slug) + '">Disconnect</button>' +
          '</td>' +
        '</tr>';
      }).join('');
    }

    function openConnectPanel(opts) {
      el('mcp-connect-panel').style.display = 'block';
      el('mcp-form-title').textContent = opts.rotate ? ('Rotate Auth — ' + (opts.title || opts.slug)) : ('Connect / Add Auth — ' + (opts.title || 'Custom HTTPS MCP'));
      el('mc-name').value = opts.title || '';
      el('mc-slug').value = opts.slug || '';
      el('mc-url').value = opts.remoteUrl || '';
      el('mc-transport').value = opts.transport || 'streamable-http';
      el('mc-domains').value = (opts.domains || []).join(', ');
      el('mc-bearer').value = '';
      el('mc-hdr-name').value = '';
      el('mc-hdr-val').value = '';
      el('mc-status').textContent = '';
      el('mc-test-out').style.display = 'none';
      el('mcp-oauth-banner').style.display = 'none';

      currentManifestHeaders = Array.isArray(opts.headers) ? opts.headers : [];
      const container = el('mc-manifest-headers');
      if (currentManifestHeaders.length) {
        container.innerHTML = '<div class="muted" style="margin-bottom:6px">Manifest-required authentication headers (write-only):</div>' +
          '<div class="form-grid">' +
          currentManifestHeaders.map((h, i) =>
            '<div><label>' + esc(h.name) + (h.isRequired ? ' *' : '') + '</label>' +
            '<input type="' + (h.isSecret === false ? 'text' : 'password') + '" data-manifest-hdr="' + i + '" autocomplete="new-password" placeholder="' + esc(h.placeholder || h.description || h.name) + '">' +
            '</div>'
          ).join('') + '</div>';
      } else {
        container.innerHTML = '';
      }

      if (opts.remoteUrl) {
        fetch('/admin/api/mcp/probe', {
          method: 'POST',
          headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
          body: JSON.stringify({ remoteUrl: opts.remoteUrl }),
        }).then((r) => r.json()).then((probe) => {
          if (probe && probe.supported) {
            el('mcp-oauth-banner').style.display = 'flex';
          }
        }).catch(() => {});
      }
    }

    function collectSecretHeadersFromForm() {
      const headers = {};
      document.querySelectorAll('[data-manifest-hdr]').forEach((inp) => {
        const idx = Number(inp.getAttribute('data-manifest-hdr'));
        const spec = currentManifestHeaders[idx];
        if (spec && inp.value.trim()) headers[spec.name] = inp.value.trim();
      });
      const customName = el('mc-hdr-name').value.trim();
      const customVal = el('mc-hdr-val').value.trim();
      if (customName && customVal) headers[customName] = customVal;
      return headers;
    }

    el('custom-mcp-btn').addEventListener('click', () => openConnectPanel({}));
    el('mcp-form-close-btn').addEventListener('click', () => { el('mcp-connect-panel').style.display = 'none'; });

    el('mcp-oauth-start-btn').addEventListener('click', async () => {
      el('mc-status').textContent = 'Starting OAuth 2.1 PKCE...';
      const res = await fetch('/admin/mcp/oauth/start', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
        body: JSON.stringify({
          remoteUrl: el('mc-url').value.trim(),
          slug: el('mc-slug').value.trim(),
          name: el('mc-name').value.trim(),
          transport: el('mc-transport').value,
          domains: el('mc-domains').value.split(',').map((s) => s.trim()).filter(Boolean),
        }),
      });
      const out = await res.json();
      if (out.ok && out.authorizationUrl) {
        location.href = out.authorizationUrl;
      } else {
        el('mc-status').textContent = out.message || out.error || 'OAuth start failed';
      }
    });

    el('mc-test-btn').addEventListener('click', async () => {
      el('mc-status').textContent = 'Testing initialize + tools/list...';
      const res = await fetch('/admin/api/mcp/test', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
        body: JSON.stringify({
          remoteUrl: el('mc-url').value.trim(),
          transport: el('mc-transport').value,
          bearerToken: el('mc-bearer').value.trim() || undefined,
          headers: collectSecretHeadersFromForm(),
        }),
      });
      const out = await res.json();
      el('mc-test-out').style.display = 'block';
      el('mc-test-out').textContent = JSON.stringify(out, null, 2);
      el('mc-status').textContent = out.ok ? ('Verified ' + out.toolCount + ' tools!') : ('Error: ' + (out.message || out.error));
    });

    el('mcp-connect-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      el('mc-status').textContent = 'Encrypting & verifying...';
      const res = await fetch('/admin/api/mcp/connect', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
        body: JSON.stringify({
          name: el('mc-name').value.trim(),
          slug: el('mc-slug').value.trim(),
          remoteUrl: el('mc-url').value.trim(),
          transport: el('mc-transport').value,
          domains: el('mc-domains').value.split(',').map((s) => s.trim()).filter(Boolean),
          bearerToken: el('mc-bearer').value.trim() || undefined,
          headers: collectSecretHeadersFromForm(),
        }),
      });
      const out = await res.json();
      if (out.ok) {
        el('mc-bearer').value = '';
        el('mc-hdr-val').value = '';
        el('mcp-connect-panel').style.display = 'none';
        await loadState();
      } else {
        el('mc-status').textContent = out.message || out.error || 'Failed to save connector';
      }
    });

    el('mcp-conn-tbody').addEventListener('click', async (ev) => {
      const disc = ev.target.closest('[data-mcp-disconnect]');
      if (disc) {
        await fetch('/admin/api/mcp/disconnect', {
          method: 'POST',
          headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
          body: JSON.stringify({ slug: disc.getAttribute('data-mcp-disconnect') }),
        });
        await loadState();
        return;
      }
      const retest = ev.target.closest('[data-mcp-retest]');
      if (retest) {
        await fetch('/admin/api/mcp/test', {
          method: 'POST',
          headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
          body: JSON.stringify({ slug: retest.getAttribute('data-mcp-retest') }),
        });
        await loadState();
        return;
      }
      const rot = ev.target.closest('[data-mcp-rotate]');
      if (rot) {
        const slug = rot.getAttribute('data-mcp-rotate');
        const srv = (lastStateData?.mcpServers || []).find((s) => s.slug === slug);
        if (srv) {
          openConnectPanel({
            rotate: true,
            title: srv.name,
            slug: srv.slug,
            remoteUrl: srv.remoteUrl,
            transport: srv.transport,
            domains: srv.domains,
          });
        }
      }
    });

    async function searchMcpRegistry() {
      const q = el('mcp-reg-q').value.trim();
      const remOnly = el('mcp-reg-remote').checked;
      const grid = el('mcp-reg-grid');
      grid.innerHTML = '<div class="muted">Searching Official MCP Registry &amp; Glama...</div>';
      const res = await fetch('/admin/api/mcp/registry?q=' + encodeURIComponent(q) + '&remoteOnly=' + (remOnly ? 'true' : 'false'));
      const out = await res.json();
      lastRegistryResults = out.servers || [];
      const glamaNote = out.sourceStatus && out.sourceStatus.glama === 'disabled'
        ? '<div class="muted" style="grid-column:1/-1;font-size:0.76rem">Glama directory not searched: set the GLAMA_API_KEY secret to include it.</div>'
        : '';
      const attribution = out.attribution
        ? '<div class="muted" style="grid-column:1/-1;font-size:0.76rem">MCP server data from <a href="https://glama.ai/mcp/servers" target="_blank" rel="noopener noreferrer">Glama</a>.</div>'
        : '';
      if (!lastRegistryResults.length) {
        grid.innerHTML = '<div class="muted">' + esc(out.error ? ('Registry error: ' + out.error) : 'No matching MCP servers found.') + '</div>' + glamaNote;
        return;
      }
      grid.innerHTML = lastRegistryResults.map((srv, idx) => {
        const rem = (srv.remotes || [])[0];
        const srcBadges = (srv.sources || []).map((s) => '<span class="arch">' + esc(s) + '</span>').join(' ') +
          (srv.sponsored ? ' <span class="arch" title="Promoted Glama listing">Sponsored</span>' : '');
        const glamaLink = typeof srv.glamaUrl === 'string' && srv.glamaUrl.indexOf('https://glama.ai/') === 0
          ? '<a href="' + esc(srv.glamaUrl) + '" target="_blank" rel="noopener noreferrer" style="font-size:0.75rem;margin-right:auto">View on Glama</a>'
          : '';
        const domText = (srv.domains || []).slice(0, 3).join(', ') || 'general';
        return '<div class="site-card">' +
          '<div class="site-top"><span class="site-name">' + esc(srv.title || srv.name) + '</span><span>' + srcBadges + '</span></div>' +
          '<div class="muted" style="margin-bottom:8px;font-size:0.8rem">' + esc((srv.description || '').slice(0, 140)) + '</div>' +
          '<div class="kv"><span>Domains</span><strong><code>' + esc(domText) + '</code></strong></div>' +
          '<div class="kv"><span>Transport</span><strong>' + esc(rem ? rem.type : 'local-package') + '</strong></div>' +
          '<div style="margin-top:10px;display:flex;justify-content:flex-end;align-items:center;gap:8px">' + glamaLink +
            (rem
              ? '<button type="button" class="primary" data-reg-connect="' + idx + '" style="padding:4px 10px;font-size:0.76rem">Connect / Add Auth</button>'
              : '<span class="muted" style="font-size:0.75rem">Stdio package only</span>') +
          '</div>' +
        '</div>';
      }).join('') + attribution + glamaNote;
    }

    el('mcp-reg-search-btn').addEventListener('click', searchMcpRegistry);
    el('mcp-reg-q').addEventListener('keydown', (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); searchMcpRegistry(); } });
    el('mcp-reg-grid').addEventListener('click', (ev) => {
      const btn = ev.target.closest('[data-reg-connect]');
      if (!btn) return;
      const srv = lastRegistryResults[Number(btn.getAttribute('data-reg-connect'))];
      if (!srv) return;
      const rem = (srv.remotes || [])[0];
      openConnectPanel({
        title: srv.title || srv.name,
        slug: srv.slug,
        remoteUrl: rem ? rem.url : '',
        transport: rem ? rem.type : 'streamable-http',
        domains: srv.domains || [],
        headers: rem ? rem.headers : [],
      });
    });`;
