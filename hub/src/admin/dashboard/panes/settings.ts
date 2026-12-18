import type { DashboardParams } from '../params';

export function renderSettingsPane(params: DashboardParams): string {
  return `    <div class="pane" id="pane-settings" role="tabpanel" aria-labelledby="tab-settings" tabindex="-1" hidden>
    <section class="card" id="secrets-card" style="display:none">
      <h2>
        <span>Secrets &amp; Provider Keys</span>
        <button type="button" id="secrets-refresh-btn" style="padding:4px 11px;font-size:0.78rem">Refresh</button>
      </h2>
      <div id="secrets-vault-banner" style="display:none;margin-bottom:12px;padding:10px 12px;background:#78350f;border:1px solid #d97706;border-radius:8px;color:#fde68a;font-size:0.85rem">VAULT_MASTER_KEY is not configured: overrides can't be saved or applied until it is set via deployment (<code>wrangler secret put VAULT_MASTER_KEY</code>).</div>
      <p class="muted" style="margin:0 0 12px">Overrides are sealed with <code>AES-256-GCM</code> (bound to each secret's name) and win over deployment env within ~30&nbsp;s. Secret values are never shown again, only a fingerprint (first 8 hex of SHA-256). Plain-config values (provider ids, base URLs, model names) are shown in full. Bootstrap secrets are read-only here; set them via deployment. Select <strong>i</strong> next to a name for what the key does and where to get it, or see <a href="https://edgefetch.dev/reference/api-keys/" target="_blank" rel="noopener noreferrer" style="color:#38bdf8">every key on edgefetch.dev</a>.</p>
      <table>
        <thead><tr><th>Name</th><th>Type</th><th>Source</th><th>Fingerprint / value</th><th>Updated</th><th>Set / rotate</th></tr></thead>
        <tbody id="secrets-tbody"><tr><td colspan="6" class="muted">Loading...</td></tr></tbody>
      </table>
      <div id="secrets-status" class="muted" style="margin-top:8px"></div>
    </section>

    ${
      (params.principal?.role ?? 'owner') === 'owner'
        ? `<section class="card" id="robots-bypass-card">
      <h2>
        <span>Owned-Host <code>robots.txt</code> Bypass (<code>robots_bypass_hosts</code>)</span>
        <span style="display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="badge cat" id="robots-bypass-count">0 effective</span>
          <button type="button" id="robots-bypass-refresh-btn" style="padding:4px 11px;font-size:0.78rem">Refresh</button>
        </span>
      </h2>
      <div style="margin-bottom:12px;padding:10px 12px;background:#78350f;border:1px solid #d97706;border-radius:8px;color:#fde68a;font-size:0.85rem">
        <strong>Warning (Owner Attestation — Unverified Domain Trust Boundary):</strong> Strictly for domains you own and operate (or hold explicit written authorization to crawl). EdgeFetch does <strong>not</strong> perform cryptographic or automated domain-ownership verification (such as DNS TXT or <code>/.well-known</code> challenges) today — adding a domain relies on Hub owner attestation. External public domains only — never bypasses SSRF or private/LAN network restrictions. Never bypasses DNS-rebinding or redirect IP checks, and never overrides <code>strict_robots: true</code> site adapters. Wildcards, IP literals, internal/LAN hosts, and public/shared-hosting suffixes are rejected. Every bypassed fetch is recorded in both the caller-visible response <code>trace</code> (<code>robots_bypass</code>) and Hub audit logs / OTel traces (<code>robots_bypass_used</code>).
      </div>
      <div style="margin-bottom:12px">
        <div class="muted" style="margin-bottom:6px">Configured via environment / add-on (read-only):</div>
        <div class="chips" id="robots-bypass-env-chips"><span class="muted">None configured via environment / add-on.</span></div>
      </div>
      <form id="robots-bypass-form">
        <label for="robots-bypass-input">Admin Console Owned Hosts (one hostname per line or comma-separated, max 64)</label>
        <textarea id="robots-bypass-input" rows="4" placeholder="staging.example.com&#10;internal-docs.example.com" style="width:100%;box-sizing:border-box;padding:9px 11px;border-radius:8px;border:1px solid #475569;background:#0f172a;color:#f8fafc;font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;resize:vertical"></textarea>
        <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:10px">
          <button type="submit" class="primary" id="robots-bypass-save-btn">Save Bypass Hosts</button>
          <span id="robots-bypass-status" class="muted" aria-live="polite"></span>
        </div>
      </form>
    </section>`
        : ''
    }

    <section class="card">
      <h2>
        <span>Auto-Updates &amp; Opt-In Dev Error Telemetry</span>
        <span style="display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="badge cat" id="telemetry-status-badge">OFF by default</span>
          <button type="button" id="telemetry-toggle-btn" style="padding:5px 12px;font-size:0.78rem">Enable Opt-In Error Telemetry</button>
        </span>
      </h2>
      <p class="muted" style="margin:0 0 8px" id="telemetry-desc">Unattended default is <strong>0 outbound telemetry</strong> (<code>DO_NOT_TRACK=1</code> acts as a hard disable override). When opted in, shares <strong>only</strong> structural adapter &amp; WAF error codes to help fix broken site extractors — <strong>zero URLs, zero hostnames, zero paths, zero content, zero tokens</strong>.</p>
      <div class="chips" style="margin-top:6px">
        <code class="chip">schemaVersion: 1</code>
        <code class="chip">version</code>
        <code class="chip">runtime</code>
        <code class="chip">os / arch</code>
        <code class="chip">spanName</code>
        <code class="chip">adapterId</code>
        <code class="chip">wafVendor</code>
        <code class="chip">httpStatus</code>
        <code class="chip">errorClass</code>
      </div>
      <div class="muted" id="update-fleet-hint" style="margin-top:8px;display:none"></div>
    </section>
    </div>`;
}
