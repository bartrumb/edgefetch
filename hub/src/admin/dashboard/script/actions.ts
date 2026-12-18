/** State polling, buttons, the crawl tester and the node wizard. */
import type { DashboardParams } from '../params';
import { safeJsonForInlineScript } from './setup';

export function renderActionsScript(params: DashboardParams): string {
  return `    async function loadState() {
      const res = await fetch('/admin/api/state', { headers: { 'accept': 'application/json' } });
      if (res.status === 401) { location.reload(); return; }
      renderState(await res.json());
    }

    el('toggle-ip-btn').addEventListener('click', () => {
      showFullIps = !showFullIps;
      el('toggle-ip-btn').textContent = showFullIps ? 'Mask IPs' : 'Show Full IPs';
      if (lastStateData) renderState(lastStateData);
    });

    document.querySelectorAll('.tab[data-cat]').forEach((btn) => {
      btn.addEventListener('click', () => {
        document.querySelectorAll('.tab[data-cat]').forEach((b) => b.classList.remove('active'));
        btn.classList.add('active');
        activeCat = btn.getAttribute('data-cat');
        renderLogs();
      });
    });

    el('log-search').addEventListener('input', renderLogs);

    el('log-box').addEventListener('click', (ev) => {
      const row = ev.target.closest('.log-row[data-ev-id]');
      if (!row) return;
      const id = Number(row.getAttribute('data-ev-id'));
      if (openEventIds.has(id)) openEventIds.delete(id);
      else openEventIds.add(id);
      row.classList.toggle('open');
    });

    el('clear-events-btn').addEventListener('click', async () => {
      await fetch('/admin/api/events/clear', { method: 'POST', headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF }, body: '{}' });
      openEventIds.clear();
      await loadState();
    });

    el('copy-mcp-btn').addEventListener('click', async () => {
      await navigator.clipboard.writeText(el('mcp-cmd').textContent);
      el('copy-mcp-btn').textContent = 'Copied!';
      setTimeout(() => { el('copy-mcp-btn').textContent = 'Copy'; }, 1500);
    });

    el('refresh-btn').addEventListener('click', loadState);

    if (el('tracker-refresh-btn')) {
      el('tracker-refresh-btn').addEventListener('click', async () => {
        const btn = el('tracker-refresh-btn');
        if (!btn || btn.disabled) return;
        const prevText = btn.textContent;
        btn.disabled = true;
        btn.textContent = 'Refreshing...';
        try {
          await fetch('/admin/api/tracker-list/refresh', {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
            body: '{}',
          });
          await loadState();
        } finally {
          btn.disabled = false;
          btn.textContent = prevText;
        }
      });
    }

    el('telemetry-toggle-btn').addEventListener('click', async () => {
      const btn = el('telemetry-toggle-btn');
      if (btn.disabled) return;
      const nextEnabled = btn.getAttribute('data-next-enabled') === 'true';
      btn.disabled = true;
      try {
        await fetch('/admin/api/telemetry', {
          method: 'POST',
          headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
          body: JSON.stringify({ enabled: nextEnabled }),
        });
        await loadState();
      } finally {
        btn.disabled = false;
      }
    });

    el('clear-affinity-btn').addEventListener('click', async () => {
      await fetch('/admin/api/affinity/clear', { method: 'POST', headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF }, body: '{}' });
      await loadState();
    });

    el('grants-tbody').addEventListener('click', async (ev) => {
      const btn = ev.target.closest('[data-revoke]');
      if (!btn) return;
      await fetch('/admin/api/grants/revoke', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
        body: JSON.stringify({ grantId: btn.getAttribute('data-revoke') }),
      });
      await loadState();
    });

    el('fetch-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const btn = el('run-fetch-btn');
      btn.disabled = true;
      btn.textContent = 'Fetching...';
      try {
        const res = await fetch('/admin/api/fetch', {
          method: 'POST',
          headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
          body: JSON.stringify({
            url: el('f-url').value,
            kind: el('f-kind').value,
            target: el('f-target').value,
            site: el('f-site').value || undefined,
            pauseMs: Number(el('f-pause').value || 1500),
            pauseJitterMs: Number(el('f-jitter').value || 750),
            respectRobots: el('f-robots').checked,
            includeBody: el('f-body').checked,
          }),
        });
        const out = await res.json();
        el('fetch-result').style.display = 'block';
        const r = out.reply?.results?.[0];
        const t = r?.timing || {};
        const total = Math.max(1, (t.dnsMs || 0) + (t.connectMs || 0) + (t.tlsMs || 0) + (t.ttfbMs || 0));
        el('fetch-summary').innerHTML =
          'Via: <code>' + esc(out.via) + '</code> &middot; HTTP Status: <strong>' + esc(r?.status ?? out.status) + '</strong> &middot; Outcome: <strong>' + esc(r?.outcome ?? 'n/a') + '</strong> &middot; Duration: <strong>' + esc(r?.durationMs ?? out.reply?.durationMs ?? 0) + ' ms</strong>';
        el('timing-bar').innerHTML =
          '<div class="seg-dns" style="width:' + ((t.dnsMs || 0) / total * 100) + '%"></div>' +
          '<div class="seg-tcp" style="width:' + ((t.connectMs || 0) / total * 100) + '%"></div>' +
          '<div class="seg-tls" style="width:' + ((t.tlsMs || 0) / total * 100) + '%"></div>' +
          '<div class="seg-ttfb" style="width:' + ((t.ttfbMs || 0) / total * 100) + '%"></div>';
        el('timing-legend').textContent =
          'DNS: ' + (t.dnsMs || 0) + 'ms | TCP: ' + (t.connectMs || 0) + 'ms | TLS: ' + (t.tlsMs || 0) + 'ms | TTFB: ' + (t.ttfbMs || 0) + 'ms | Reused: ' + Boolean(t.reused) + ' | Proto: ' + (t.proto || 'n/a');
        el('fetch-json').textContent = JSON.stringify(out, null, 2);
        await loadState();
      } finally {
        btn.disabled = false;
        btn.textContent = 'Fetch URL';
      }
    });

    let activeWiz = 'docker';
    function renderWizardSnippet() {
      const site = (el('wiz-site').value || 'node-1').trim().toLowerCase().replace(/[^a-z0-9_-]/g, '') || 'node-1';
      const snippets = {
        docker: [
          'docker run -d --name edgefetch-agent --restart=unless-stopped \\\\',
          '  --security-opt no-new-privileges:true \\\\',
          '  -e EDGEFETCH_HUB_URL=' + HUB_ORIGIN + ' \\\\',
          '  -e EDGEFETCH_AGENT_TOKEN="<YOUR_AGENT_TOKEN>" \\\\',
          '  -e EDGEFETCH_SITE_ID="' + site + '" \\\\',
          '  ghcr.io/bartrumb/edgefetch-agent:latest',
        ].join('\\n'),
        lite: [
          'docker run -d --name edgefetch-lite --restart=unless-stopped --read-only \\\\',
          '  -e EDGEFETCH_HUB_URL=' + HUB_ORIGIN + ' \\\\',
          '  -e EDGEFETCH_AGENT_TOKEN="<YOUR_AGENT_TOKEN>" \\\\',
          '  -e EDGEFETCH_SITE_ID="' + site + '" \\\\',
          '  ghcr.io/bartrumb/edgefetch-agent:lite --mode=agent',
        ].join('\\n'),
        compose: [
          '# Save .env with EDGEFETCH_HUB_URL, EDGEFETCH_AGENT_TOKEN, EDGEFETCH_SITE_ID=' + site,
          'curl -fsSLO https://raw.githubusercontent.com/bartrumb/edgefetch/main/compose.agent.yaml',
          'EDGEFETCH_HUB_URL=' + HUB_ORIGIN + ' EDGEFETCH_SITE_ID=' + site + ' EDGEFETCH_AGENT_TOKEN="<YOUR_AGENT_TOKEN>" \\\\',
          '  docker compose -f compose.agent.yaml up -d',
        ].join('\\n'),
        go: [
          'go install github.com/bartrumb/edgefetch/v2/cmd/edgefetch@latest',
          'EDGEFETCH_HUB_URL=' + HUB_ORIGIN + ' EDGEFETCH_SITE_ID=' + site + ' EDGEFETCH_AGENT_TOKEN="<YOUR_AGENT_TOKEN>" \\\\',
          '  edgefetch --mode=agent',
        ].join('\\n'),
      };
      el('wiz-code').textContent = snippets[activeWiz] || snippets.docker;
    }
    el('toggle-wizard-btn').addEventListener('click', () => {
      const box = el('node-wizard');
      box.style.display = box.style.display === 'none' ? 'block' : 'none';
      renderWizardSnippet();
    });
    el('wiz-site').addEventListener('input', renderWizardSnippet);
    el('wiz-tabs').addEventListener('click', (ev) => {
      const tab = ev.target.closest('[data-wiz]');
      if (!tab) return;
      activeWiz = tab.getAttribute('data-wiz');
      for (const b of el('wiz-tabs').querySelectorAll('.tab')) b.classList.toggle('active', b === tab);
      renderWizardSnippet();
    });
    el('copy-wiz-btn').addEventListener('click', async () => {
      await navigator.clipboard.writeText(el('wiz-code').textContent || '');
      const b = el('copy-wiz-btn');
      b.textContent = 'Copied!';
      setTimeout(() => { b.textContent = 'Copy Command'; }, 1500);
    });
    const mcpEndpoint = HUB_ORIGIN + '/mcp';
    el('cursor-mcp-btn').href = 'cursor://anysphere.cursor-deeplink/mcp/install?name=${encodeURIComponent(params.mcpSlug)}&config=' + encodeURIComponent(btoa(JSON.stringify({ url: mcpEndpoint })));
    el('vscode-mcp-btn').href = 'vscode:mcp/install?' + encodeURIComponent(JSON.stringify({ name: ${safeJsonForInlineScript(params.mcpSlug)}, type: 'http', url: mcpEndpoint }));

    loadState();
    setInterval(() => {
      if (!document.hidden) loadState();
    }, 15000);`;
}
