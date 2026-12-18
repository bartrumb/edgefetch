import { escapeHtml } from '../../../oauth';
import { EASYPRIVACY_LICENCE_URL, EASYPRIVACY_SOURCE_URL } from '../../../tracker-list';
import type { DashboardParams } from '../params';

export function renderFleetPane(params: DashboardParams): string {
  const targetOptions = params.allowedTargets
    .map((t) => {
      const label =
        t === 'auto'
          ? 'auto (any connected node, load-balanced)'
          : 'agent (connected nodes only; pin one with a site)';
      return `<option value="${escapeHtml(t)}"${t === params.defaultTarget ? ' selected' : ''}>${escapeHtml(label)}</option>`;
    })
    .join('');

  return `    <div class="pane" id="pane-fleet" role="tabpanel" aria-labelledby="tab-fleet" tabindex="-1" hidden>
    <section class="card">
      <h2>
        <span>Connected Remote Fleet (<span id="site-count">0</span>)</span>
        <span style="display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="muted" id="fleet-ip-summary">Public-IP load balanced</span>
          <button type="button" id="toggle-ip-btn" style="padding:4px 10px;font-size:0.76rem">Show Full IPs</button>
          <button type="button" class="primary" id="toggle-wizard-btn" style="padding:4px 11px;font-size:0.78rem">+ Connect Edge Node</button>
          <a class="btn-link" href="https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fbartrumb%2Fedgefetch" target="_blank" rel="noopener noreferrer" title="1-click add EdgeFetch repository to your Home Assistant OS instance">+ Add HAOS Add-on</a>
        </span>
      </h2>
      <div id="node-wizard" style="display:none;margin-bottom:14px;padding:14px;background:#0f172a;border:1px solid #3b82f6;border-radius:10px">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:10px">
          <div>
            <strong style="color:#f8fafc">Connect Any Machine (Zero Inbound Ports)</strong>
            <div class="muted">Multi-arch <code>amd64</code> + <code>arm64</code> images work on Linux, macOS, Windows, NAS, Raspberry Pi, or VPS.</div>
          </div>
          <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
            <label for="wiz-site" style="margin:0">Site ID:</label>
            <input id="wiz-site" type="text" value="node-1" style="width:140px;padding:5px 8px;font-size:0.8rem">
            <div class="tab-bar" id="wiz-tabs">
              <button type="button" class="tab active" data-wiz="docker">Docker (Fat)</button>
              <button type="button" class="tab" data-wiz="lite">Docker (Lite 9MB)</button>
              <button type="button" class="tab" data-wiz="compose">Compose</button>
              <button type="button" class="tab" data-wiz="go">Go CLI</button>
            </div>
            <button type="button" class="primary" id="copy-wiz-btn" style="padding:5px 11px;font-size:0.78rem">Copy Command</button>
          </div>
        </div>
        <pre class="out" id="wiz-code" style="margin:0;color:#7dd3fc"></pre>
      </div>
      <div id="fleet-grid" class="grid-3"><div class="muted">Loading connected agents...</div></div>
    </section>

    <section class="card" id="node-tokens-card" style="display:none">
      <h2>
        <span>Node Tokens (<span id="node-tokens-count">0</span>)</span>
        <button type="button" id="node-tokens-refresh-btn" style="padding:4px 11px;font-size:0.78rem">Refresh</button>
      </h2>
      <p class="muted" style="margin-top:0">A node token lets one worker node connect as one site ID. Put it in the node's <code>EDGEFETCH_AGENT_TOKEN</code> (or the Home Assistant add-on's <code>agent_token</code>) with the same site ID. Tokens in the <code>AGENT_TOKENS</code> secret keep working.</p>
      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:12px">
        <label for="node-token-site" style="margin:0">Site ID:</label>
        <input type="text" id="node-token-site" maxlength="32" placeholder="e.g. home" style="width:160px">
        <button type="button" class="primary" id="node-token-create-btn">Generate token</button>
        <span class="muted" id="node-tokens-status" aria-live="polite"></span>
      </div>
      <div id="node-token-new" style="display:none;margin-bottom:12px;padding:10px 12px;background:#052e16;border:1px solid #16a34a;border-radius:8px;color:#dcfce7;font-size:0.85rem">
        <div>Token for <code id="node-token-new-site"></code>. Copy it now; it is not shown again. The node must use both: set its <code>site_id</code> to <code id="node-token-new-site-hint"></code> and its <code>agent_token</code> to this token, then restart it. A token sent with any other site ID is refused.</div>
        <div style="display:flex;gap:8px;align-items:center;margin-top:6px;flex-wrap:wrap"><code id="node-token-new-value" style="word-break:break-all"></code><button type="button" id="node-token-copy-btn" style="padding:2px 8px;font-size:0.75rem">Copy</button><button type="button" id="node-token-hide-btn" style="padding:2px 8px;font-size:0.75rem">Done</button></div>
      </div>
      <table>
        <thead><tr><th>Site ID</th><th>Token</th><th>Created</th><th></th></tr></thead>
        <tbody id="node-tokens-tbody"><tr><td colspan="4" class="muted">Loading...</td></tr></tbody>
      </table>
    </section>

    <section class="card">
      <h2>
        <span>Remote Site 429 Cooldowns</span>
        <button type="button" id="clear-affinity-btn" style="padding:4px 10px;font-size:0.76rem">Clear Cooldowns</button>
      </h2>
      <table>
        <thead><tr><th>Origin Host</th><th>Cooled-Down Site</th><th>Cooldown Left</th></tr></thead>
        <tbody id="affinity-tbody"><tr><td colspan="3" class="muted">No active 429 site cooldowns</td></tr></tbody>
      </table>
    </section>

    <section class="card">
      <h2><span>Interactive Crawl &amp; Tuning Tester</span></h2>
      <form id="fetch-form">
        <div style="display:grid;grid-template-columns:1fr auto;gap:10px">
          <div>
            <label for="f-url">Public HTTPS URL</label>
            <input id="f-url" type="url" required value="${escapeHtml(params.sampleUrl)}" placeholder="https://example.com/feed.json">
          </div>
          <div style="align-self:end">
            <button type="submit" class="primary" id="run-fetch-btn" style="padding:8px 18px">Fetch URL</button>
          </div>
        </div>
        <div class="form-grid">
          <div>
            <label for="f-kind">Kind</label>
            <select id="f-kind">
              <option value="scrape" selected>scrape (Markdown + llms.txt)</option>
              <option value="render">render (Headless Chromium)</option>
              <option value="pdf">pdf (Poppler / Pure-Go)</option>
              <option value="page">page (Raw HTML)</option>
              <option value="feed">feed (JSON Products)</option>
            </select>
          </div>
          <div>
            <label for="f-target">Target Tier</label>
            <select id="f-target">${targetOptions}</select>
          </div>
          <div>
            <label for="f-site">Pin Remote Site (optional)</label>
            <select id="f-site"><option value="">Load-Balance All Remote Sites (LRU)</option></select>
          </div>
          <div>
            <label for="f-pause">pauseMs / pauseJitterMs</label>
            <div style="display:flex;gap:6px">
              <input id="f-pause" type="number" min="0" max="30000" value="1500">
              <input id="f-jitter" type="number" min="0" max="15000" value="750">
            </div>
          </div>
        </div>
        <div style="display:flex;gap:18px;margin-top:10px;font-size:0.84rem;color:#cbd5e1">
          <label style="display:inline-flex;align-items:center;gap:6px;margin:0"><input id="f-robots" type="checkbox" checked> Respect robots.txt</label>
          <label style="display:inline-flex;align-items:center;gap:6px;margin:0"><input id="f-body" type="checkbox" checked> Include body preview</label>
        </div>
      </form>
      <div id="fetch-result" style="display:none;margin-top:14px">
        <div id="fetch-summary" class="muted"></div>
        <div class="timing-bar" id="timing-bar"></div>
        <div id="timing-legend" class="muted" style="font-size:0.78rem"></div>
        <pre class="out" id="fetch-json"></pre>
      </div>
    </section>

    <section class="card" id="gap-radar-card" style="display:none">
      <h2>
        <span>Adapter Gap Radar (7d Browser Fallbacks &amp; Non-OK Hosts)</span>
        <span class="muted">Ranked by headless Chromium time via <code>GET /v1/hosts/gaps</code></span>
      </h2>
      <table>
        <thead><tr><th>Origin Host</th><th>Fetches (Browser %)</th><th>Browser Time</th><th>Adapter</th><th>Scaffold Command</th></tr></thead>
        <tbody id="gap-radar-tbody"><tr><td colspan="5" class="muted">No unadapted browser-heavy hosts recorded in the last 7 days.</td></tr></tbody>
      </table>
    </section>

    ${
      (params.principal?.role ?? 'owner') === 'owner'
        ? `<section class="card" id="tracker-list-card">
      <h2>
        <span>Headless Chromium Third-Party Tracker Blocking (EasyPrivacy)</span>
        <span style="display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="badge cat" id="tracker-list-badge">Pending daily fetch</span>
          <button type="button" id="tracker-refresh-btn" style="padding:5px 12px;font-size:0.78rem">Refresh Now</button>
        </span>
      </h2>
      <p class="muted" style="margin:0 0 8px">Hub-fetched once daily at runtime and distributed over <code>/agent/ws</code> to browser workers (set <code>EDGEFETCH_TRACKER_LIST=off</code> to disable; pass <code>blockTrackers: false</code> per <code>scrape</code>/<code>interact</code> request to bypass). Source: <a href="${escapeHtml(EASYPRIVACY_SOURCE_URL)}" target="_blank" rel="noopener noreferrer"><code>${escapeHtml(EASYPRIVACY_SOURCE_URL)}</code></a> &middot; <a href="${escapeHtml(EASYPRIVACY_LICENCE_URL)}" target="_blank" rel="noopener noreferrer">EasyPrivacy Licence</a>.</p>
      <div class="chips" style="margin-top:6px">
        <code class="chip" id="tracker-list-version">version: none</code>
        <code class="chip" id="tracker-list-count">hostCount: 0</code>
        <code class="chip" id="tracker-list-fetched">fetchedAt: never</code>
      </div>
    </section>`
        : ''
    }
    </div>`;
}
