/** Draws the log and everything the `/admin/api/state` poll returns. */
export const STATE_SCRIPT = `    function renderLogs() {
      const q = (el('log-search').value || '').trim().toLowerCase();
      const filtered = latestEvents.filter((ev) => {
        if (activeCat === 'warn' && ev.level === 'info') return false;
        if (activeCat !== 'all' && activeCat !== 'warn' && ev.category !== activeCat) return false;
        if (q) {
          const hay = (ev.summary + ' ' + ev.event + ' ' + JSON.stringify(ev.details || {})).toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      });

      el('event-count').textContent = filtered.length;
      const box = el('log-box');
      if (!filtered.length) {
        box.innerHTML = '<div class="log-row muted">No matching events in buffer. Trigger a fetch or MCP tool call to watch live telemetry.</div>';
        return;
      }
      box.innerHTML = filtered.map((ev) => {
        const isOpen = openEventIds.has(ev.id) ? ' open' : '';
        const safeLvl = ev.level === 'warn' || ev.level === 'error' ? ev.level : 'info';
        return '<div class="log-row' + isOpen + '" data-ev-id="' + Number(ev.id) + '">' +
          '<div class="log-line">' +
            '<span class="log-ts">' + esc(fmtClock(ev.ts)) + '</span>' +
            '<span class="badge lvl-' + safeLvl + '">' + esc(ev.level) + '</span>' +
            '<span class="badge cat">' + esc(ev.category) + '</span>' +
            '<span>' + esc(ev.summary) + '</span>' +
          '</div>' +
          '<div class="log-detail">' + esc(JSON.stringify(ev.details || {}, null, 2)) + '</div>' +
        '</div>';
      }).join('');
    }

    function renderState(data) {
      lastStateData = data;
      const agents = data.agents || [];
      const affinities = data.affinities || [];
      const grants = data.grants || [];
      const mcpClients = data.mcpClients || [];
      latestEvents = data.events || [];

      el('last-poll').textContent = 'Updated ' + new Date().toLocaleTimeString([], { hour12: false });
      el('site-count').textContent = data.connected;
      el('conn-pill').textContent = data.connected + ' site' + (data.connected === 1 ? '' : 's') + ' online';

      const upd = data.updateStatus;
      const updPill = el('update-pill');
      const updHint = el('update-fleet-hint');
      if (upd && upd.pillLabel) {
        updPill.style.display = 'inline-block';
        updPill.textContent = upd.pillLabel;
        updPill.href = upd.releaseUrl || 'https://github.com/bartrumb/edgefetch/releases';
        updPill.className =
          upd.pillStatus === 'update_available'
            ? 'pill pill-warn'
            : upd.pillStatus === 'up_to_date'
              ? 'pill'
              : 'pill pill-muted';
        const outdatedNodes = Array.isArray(upd.outdatedAgents) ? upd.outdatedAgents : [];
        if (upd.pillStatus === 'update_available') {
          const parts = [];
          if (upd.hubUpdateAvailable) parts.push('Hub ' + upd.currentVersion + ' -> ' + (upd.latestTag || upd.latestVersion));
          if (outdatedNodes.length) {
            parts.push('Run edgefetch update on: ' + outdatedNodes.map((n) => n.siteId + ' (' + n.version + ')').join(', '));
          }
          updPill.title = parts.join(' · ') || 'Signed GitHub Release available';
          if (updHint) {
            updHint.style.display = 'block';
            updHint.textContent = parts.join(' · ');
          }
        } else {
          updPill.title = 'Signed GitHub Release verified (' + (upd.currentVersion || '') + ')';
          if (updHint) updHint.style.display = 'none';
        }
      } else {
        updPill.style.display = 'none';
        if (updHint) updHint.style.display = 'none';
      }

      const trk = data.trackerList;
      const trkCard = el('tracker-list-card');
      if (trkCard && data.viewer && data.viewer.role === 'owner' && trk) {
        const trkBadge = el('tracker-list-badge');
        const trkBtn = el('tracker-refresh-btn');
        const trkVer = el('tracker-list-version');
        const trkCnt = el('tracker-list-count');
        const trkFet = el('tracker-list-fetched');
        if (trkBadge) {
          if (!trk.enabled) {
            trkBadge.className = 'badge lvl-warn';
            trkBadge.textContent = 'OFF (EDGEFETCH_TRACKER_LIST=off)';
          } else if (trk.version) {
            trkBadge.className = 'badge lvl-info';
            trkBadge.textContent = 'ACTIVE (v' + trk.version + ')';
          } else {
            trkBadge.className = 'badge cat';
            trkBadge.textContent = 'Awaiting daily fetch';
          }
        }
        if (trkBtn) {
          trkBtn.disabled = !trk.enabled;
        }
        if (trkVer) trkVer.textContent = 'version: ' + (trk.version || 'none');
        if (trkCnt) trkCnt.textContent = 'hostCount: ' + Number(trk.hostCount || 0);
        if (trkFet) trkFet.textContent = 'fetchedAt: ' + (trk.fetchedAt ? new Date(trk.fetchedAt).toISOString() : 'never');
      } else if (trkCard && (!data.viewer || data.viewer.role !== 'owner')) {
        trkCard.style.display = 'none';
      }

      const tel = data.devTelemetry;
      const telBadge = el('telemetry-status-badge');
      const telBtn = el('telemetry-toggle-btn');
      if (tel && telBadge && telBtn) {
        if (tel.doNotTrack) {
          telBadge.className = 'badge lvl-warn';
          telBadge.textContent = 'LOCKED OFF (DO_NOT_TRACK=1)';
          telBtn.disabled = true;
          telBtn.className = '';
          telBtn.textContent = 'Disabled by DO_NOT_TRACK=1';
        } else if (tel.enabled) {
          telBadge.className = 'badge lvl-info';
          telBadge.textContent = 'ON (' + (tel.source === 'env' ? 'ENV OPT-IN' : 'ADMIN OPT-IN') + ')';
          telBtn.disabled = false;
          telBtn.className = '';
          telBtn.textContent = 'Disable Dev Error Telemetry';
          telBtn.setAttribute('data-next-enabled', 'false');
        } else {
          telBadge.className = 'badge cat';
          telBadge.textContent = 'OFF (' + (tel.source === 'admin_opt_out' ? 'OPTED OUT' : 'DEFAULT 0 TELEMETRY') + ')';
          telBtn.disabled = false;
          telBtn.className = 'primary';
          telBtn.textContent = 'Enable Opt-In Error Telemetry';
          telBtn.setAttribute('data-next-enabled', 'true');
        }
      }

      const totalOk = agents.reduce((s, a) => s + Number(a.jobsOk || 0), 0);
      const totalErr = agents.reduce((s, a) => s + Number(a.jobsErr || 0), 0);
      const ipCounts = {};
      agents.forEach((a) => {
        if (a.publicIp) ipCounts[a.publicIp] = (ipCounts[a.publicIp] || 0) + 1;
      });
      const distinctIps = data.distinctPublicIps ?? (Object.keys(ipCounts).length || agents.length);
      el('kpi-sites').textContent = data.connected + ' online';
      el('kpi-sites-sub').textContent = agents.length
        ? distinctIps + ' egress IP' + (distinctIps === 1 ? '' : 's') + ' · ' + agents.map((a) => a.siteId + (a.version ? ' v' + a.version : '')).join(', ')
        : 'Waiting for a node to connect';
      el('fleet-ip-summary').textContent = agents.length
        ? distinctIps + ' distinct public IP' + (distinctIps === 1 ? '' : 's') + ' · 15s poll'
        : 'Hibernation-friendly 15s poll';
      el('kpi-jobs').textContent = totalOk + ' / ' + totalErr;
      el('kpi-cooldowns').textContent = affinities.length + ' active 429 cooldown' + (affinities.length === 1 ? '' : 's');

      const crawlEvs = latestEvents.filter((e) => e.category === 'crawl' && e.details && typeof e.details.ttfbMs === 'number' && e.details.ttfbMs > 0);
      if (crawlEvs.length) {
        const avgTtfb = Math.round(crawlEvs.reduce((s, e) => s + Number(e.details.ttfbMs || 0), 0) / crawlEvs.length);
        const reusedCount = crawlEvs.filter((e) => e.details.reused).length;
        el('kpi-ttfb').textContent = avgTtfb + ' ms avg TTFB';
        el('kpi-reuse').textContent = reusedCount + '/' + crawlEvs.length + ' recent fetches reused HTTP/2';
      }

      const totalMcpCalls = mcpClients.reduce((s, c) => s + Number(c.calls || 0), 0);
      el('kpi-mcp').textContent = mcpClients.length + ' client' + (mcpClients.length === 1 ? '' : 's') + ' (' + totalMcpCalls + ' calls)';
      el('kpi-grants').textContent = grants.length + ' active OAuth 2.1 grant' + (grants.length === 1 ? '' : 's');

      const grid = el('fleet-grid');
      const siteSelect = el('f-site');
      const prevSelected = siteSelect.value;
      siteSelect.innerHTML = '<option value="">Auto (Public-IP split + 30m host-sticky)</option>' +
        agents.map((a) => '<option value="' + esc(a.siteId) + '">' + esc(a.siteId) + ' (' + esc(a.version ? 'v' + a.version + ', ' : '') + esc(a.arch) + ')</option>').join('');
      siteSelect.value = prevSelected;

      const fmtIp = (ip) => {
        if (!ip) return 'pending reconnect';
        if (showFullIps) return ip;
        if (ip.includes('.')) {
          const p = ip.split('.');
          return p.length === 4 ? p[0] + '.' + p[1] + '.xxx.' + p[3] : ip;
        }
        const h = ip.split(':');
        return h.slice(0, 2).join(':') + ':xxxx::';
      };

      grid.innerHTML = agents.length
        ? agents.map((a) => {
            const verBadge = a.version
              ? '<span class="ver">v' + esc(a.version) + '</span>'
              : '<span class="ver ver-legacy" title="Update add-on to report release version">pre-1.0.5</span>';
            const caps = Array.isArray(a.capabilities) ? a.capabilities : [];
            const isFat = caps.includes('browser-v1');
            const tierBadge = isFat
              ? '<span class="tier-fat" title="Headless Chromium + Poppler PDF">FAT</span>'
              : '<span class="tier-lite" title="Distroless HTTP/2 Lite">LITE</span>';
            const verDetail = (a.version ? 'v' + a.version : 'legacy') + (a.goVersion ? ' · ' + a.goVersion : '');
            const capsDetail = caps.length ? caps.join(', ') : 'http2-lite';
            const sharedCount = a.publicIp ? (ipCounts[a.publicIp] || 1) : 1;
            const ipNote = sharedCount > 1 ? ' (shared x' + sharedCount + ')' : '';
            return '<div class="site-card">' +
              '<div class="site-top"><span class="site-name">' + esc(a.siteId) + '</span><span style="display:inline-flex;gap:5px;align-items:center">' + tierBadge + verBadge + '<span class="arch">' + esc(a.arch) + '</span></span></div>' +
              '<div class="kv"><span>Version</span><strong>' + esc(verDetail) + '</strong></div>' +
              '<div class="kv"><span>Capabilities</span><strong><code>' + esc(capsDetail) + '</code></strong></div>' +
              '<div class="kv"><span>Public IP</span><strong><code>' + esc(fmtIp(a.publicIp)) + '</code>' + esc(ipNote) + '</strong></div>' +
              '<div class="kv"><span>Connected</span><strong>' + esc(relTime(a.connectedAt)) + '</strong></div>' +
              '<div class="kv"><span>Last Job</span><strong>' + esc(relTime(a.lastJobAt)) + '</strong></div>' +
              '<div class="kv"><span>Jobs OK / Err</span><strong>' + Number(a.jobsOk) + ' / ' + Number(a.jobsErr) + '</strong></div>' +
            '</div>';
          }).join('')
        : '<div class="muted">No remote agents currently connected over WebSocket.</div>';

      el('affinity-tbody').innerHTML = affinities.length
        ? affinities.map((p) => '<tr><td><code>' + esc(p.host) + '</code></td><td>' + esc(p.siteId) + '</td><td>' + esc(relTime(p.expiresAt)) + '</td></tr>').join('')
        : '<tr><td colspan="3" class="muted">No active 429 site cooldowns</td></tr>';

      el('mcp-clients-tbody').innerHTML = mcpClients.length
        ? mcpClients.map((c) =>
            '<tr><td><strong>' + esc(c.principal) + '</strong></td>' +
            '<td><span class="badge ' + (c.authType === 'oauth' ? 'lvl-info' : 'cat') + '">' + esc(c.authType === 'oauth' ? 'OAuth 2.1' : 'Owner Token') + '</span></td>' +
            '<td>' + Number(c.calls) + '</td>' +
            '<td><code>' + esc(c.lastMethod) + '</code></td>' +
            '<td>' + esc(relTime(c.lastSeenAt)) + '</td></tr>'
          ).join('')
        : '<tr><td colspan="5" class="muted">No MCP calls recorded yet</td></tr>';

      el('grants-tbody').innerHTML = grants.length
        ? grants.map((g) =>
            '<tr><td><strong>' + esc(g.clientName) + '</strong>' + (g.userId ? ' <span class="muted">(' + esc(g.userId) + ')</span>' : '') + '</td><td><code>' + esc(g.scopes.join(' ')) + '</code></td><td>' + esc(relTime(g.expiresAt)) + '</td>' +
            '<td><button type="button" class="danger" data-revoke="' + esc(g.grantId) + '">Revoke</button></td></tr>'
          ).join('')
        : '<tr><td colspan="4" class="muted">No OAuth 2.1 grants issued yet</td></tr>';

      const gapCard = el('gap-radar-card');
      const gapList = Array.isArray(data.hostGaps) ? data.hostGaps : [];
      if (gapCard && data.viewer && data.viewer.role === 'owner' && gapList.length > 0) {
        gapCard.style.display = 'block';
        el('gap-radar-tbody').innerHTML = gapList.map((g) => {
          const adBadge = g.hasAdapter
            ? '<span class="badge lvl-info">' + esc(g.matchedAdapterId || 'adapted') + '</span>'
            : '<span class="badge lvl-warn">unadapted</span>';
          const cmd = g.proposeCommand ? '<code>' + esc(g.proposeCommand) + '</code>' : '<span class="muted">—</span>';
          return '<tr>' +
            '<td><code>' + esc(g.host) + '</code></td>' +
            '<td><strong>' + Number(g.totalFetches || 0) + '</strong> <span class="muted">(' + Number(g.browserFallbacks || 0) + ' render / ' + Number(g.browserSharePct || 0) + '%)</span></td>' +
            '<td>' + Math.round(Number(g.browserMsTotal || 0) / 100) / 10 + 's</td>' +
            '<td>' + adBadge + '</td>' +
            '<td>' + cmd + '</td>' +
          '</tr>';
        }).join('');
      } else if (gapCard) {
        gapCard.style.display = 'none';
      }

      const usersCard = el('users-card');
      const usersList = Array.isArray(data.users) ? data.users : [];
      if (usersCard && data.viewer && data.viewer.role === 'owner') {
        usersCard.style.display = 'block';
        el('users-count').textContent = usersList.length;
        const sumStoredTokens =
          typeof data.totalStoredTokens === 'number'
            ? data.totalStoredTokens
            : usersList.reduce((acc, u) => acc + Number(u.storedTokenCount ?? u.tokenCount ?? 0), 0);
        el('users-total-tokens').textContent = sumStoredTokens;
        el('users-tbody').innerHTML = usersList.length
          ? usersList.map((u) => {
              const totalTok = Number(u.storedTokenCount ?? u.tokenCount ?? 0);
              const activeTok = Number(u.activeTokenCount ?? 0);
              const usedTok = Number(u.usedTokenCount ?? 0);
              const gCount = Number(u.grantCount ?? 0);
              return '<tr>' +
                '<td><strong>' + esc(u.githubLogin ? '@' + u.githubLogin : u.userId) + '</strong> <span class="muted">(<code>' + esc(u.userId) + '</code>)</span></td>' +
                '<td><span class="badge ' + (u.role === 'owner' ? 'lvl-info' : 'cat') + '">' + esc(u.role) + '</span></td>' +
                '<td><strong>' + totalTok + '</strong> <span class="muted">(' + activeTok + ' active / ' + usedTok + ' used)</span></td>' +
                '<td>' + gCount + '</td>' +
                '<td>' + esc(relTime(u.lastLoginAt)) + '</td>' +
              '</tr>';
            }).join('')
          : '<tr><td colspan="5" class="muted">No GitHub users registered yet</td></tr>';
      } else if (usersCard) {
        usersCard.style.display = 'none';
      }

      renderMcpConnectors(data.mcpServers || [], Boolean(data.vaultConfigured));
      loadPolicyCards(data);
      renderLogs();
    }`;
