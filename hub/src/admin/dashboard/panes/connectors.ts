export const CONNECTORS_PANE = `    <div class="pane" id="pane-connectors" role="tabpanel" aria-labelledby="tab-connectors" tabindex="-1" hidden>
    <section class="card" id="mcp-connectors">
      <h2>
        <span>MCP Registry &amp; Encrypted Connectors (<span id="mcp-conn-count">0</span> connected)</span>
        <span style="display:inline-flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="pill" id="vault-status-pill" title="AES-256-GCM HKDF Vault Status">AES-256-GCM Vault</span>
          <button type="button" class="primary" id="custom-mcp-btn" style="padding:4px 11px;font-size:0.78rem">+ Connect Custom HTTPS MCP</button>
        </span>
      </h2>
      <p class="muted" style="margin:0 0 8px" id="mcp-gmaps-hint">Tip: search the registry for <strong>google maps</strong> to connect Google's hosted Maps MCP (preset slug <code>google-maps</code>). Paste your Google Maps Platform key into the <code>X-Goog-Api-Key</code> field; the <code>company</code> tool then adds place details. Share it below so members can use it without seeing the key.</p>
      <p class="muted" style="margin:0 0 12px">Connect downstream Streamable HTTP / SSE MCP servers once in your per-user <code>AES-256-GCM</code> vault. EdgeFetch routes matching domains and <code>query_mcp</code> calls agent-to-agent with zero prompt schema bloat.</p>

      <div style="margin-bottom:14px">
        <table>
          <thead><tr><th>Connector</th><th>Auth Vault</th><th>Domains</th><th>Tools</th><th>Verified</th><th>Actions</th></tr></thead>
          <tbody id="mcp-conn-tbody"><tr><td colspan="6" class="muted">No downstream MCP connectors configured yet. Search the Registry below to add auth.</td></tr></tbody>
        </table>
      </div>

      <div id="mcp-connect-panel" style="display:none;margin-bottom:16px;padding:16px;background:#0f172a;border:1px solid #3b82f6;border-radius:10px">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-bottom:10px">
          <strong id="mcp-form-title" style="color:#f8fafc">Connect Remote MCP Server</strong>
          <button type="button" id="mcp-form-close-btn" style="padding:3px 9px;font-size:0.76rem">Close</button>
        </div>
        <div id="mcp-oauth-banner" style="display:none;margin-bottom:12px;padding:10px 12px;background:#064e3b;border:1px solid #059669;border-radius:8px;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap">
          <span style="font-size:0.83rem;color:#ecfdf5">OAuth 2.1 PKCE metadata detected on this remote MCP endpoint!</span>
          <button type="button" class="primary" id="mcp-oauth-start-btn">1-Click Connect with OAuth 2.1 (PKCE)</button>
        </div>
        <form id="mcp-connect-form">
          <div class="form-grid">
            <div>
              <label for="mc-name">Display Name</label>
              <input id="mc-name" type="text" required placeholder="Linear MCP">
            </div>
            <div>
              <label for="mc-slug">Connector Slug</label>
              <input id="mc-slug" type="text" required placeholder="linear">
            </div>
            <div>
              <label for="mc-transport">Transport</label>
              <select id="mc-transport">
                <option value="streamable-http" selected>streamable-http (JSON-RPC / SSE)</option>
                <option value="sse">sse</option>
              </select>
            </div>
          </div>
          <div style="margin-top:10px">
            <label for="mc-url">Remote HTTPS MCP Endpoint URL (port 443)</label>
            <input id="mc-url" type="url" required placeholder="https://mcp.linear.app/mcp">
          </div>
          <div style="margin-top:10px">
            <label for="mc-domains">Associated Domains (comma-separated, routed MCP-first in /v1/agent)</label>
            <input id="mc-domains" type="text" placeholder="linear.app">
          </div>
          <div id="mc-manifest-headers" style="margin-top:10px"></div>
          <div class="form-grid" style="margin-top:10px">
            <div>
              <label for="mc-bearer">Bearer Token (write-only, optional)</label>
              <input id="mc-bearer" type="password" autocomplete="new-password" placeholder="Paste API / OAuth token...">
            </div>
            <div>
              <label for="mc-hdr-name">Custom Header Name (optional)</label>
              <input id="mc-hdr-name" type="text" placeholder="X-Api-Key">
            </div>
            <div>
              <label for="mc-hdr-val">Custom Header Secret (write-only)</label>
              <input id="mc-hdr-val" type="password" autocomplete="new-password" placeholder="Paste header secret...">
            </div>
          </div>
          <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:14px">
            <button type="button" id="mc-test-btn">Test Connection (tools/list)</button>
            <button type="submit" class="primary" id="mc-save-btn">Save to Encrypted Vault</button>
            <span id="mc-status" class="muted"></span>
          </div>
        </form>
        <pre class="out" id="mc-test-out" style="display:none"></pre>
      </div>

      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:12px">
        <input id="mcp-reg-q" type="text" placeholder="Search Official MCP Registry + Glama (e.g. linear, notion, github, sentry, stripe)..." style="flex:1;min-width:240px">
        <label style="display:inline-flex;align-items:center;gap:6px;margin:0;font-size:0.82rem"><input id="mcp-reg-remote" type="checkbox" checked> Remote HTTP/SSE only</label>
        <button type="button" class="primary" id="mcp-reg-search-btn">Search Registry</button>
      </div>
      <div id="mcp-reg-grid" class="grid-3"><div class="muted">Click "Search Registry" to browse live remote MCP connectors from registry.modelcontextprotocol.io and glama.ai.</div></div>
    </section>

    <section class="card" id="sharing-card">
      <h2><span>MCP Server Sharing</span></h2>
      <p class="muted" style="margin:0 0 12px">Share your connected MCP servers with everyone or specific hub users. Credentials stay sealed in your vault: others see only the server's name, slug, and tools, and call it through the hub as <code>&lt;yourUserId&gt;/&lt;slug&gt;</code>.</p>
      <table>
        <thead><tr><th>Your server</th><th>Shared with</th><th>Share</th></tr></thead>
        <tbody id="sharing-tbody"><tr><td colspan="3" class="muted">No connected servers to share.</td></tr></tbody>
      </table>
      <div id="sharing-all-wrap" style="display:none;margin-top:12px">
        <div class="muted" style="margin-bottom:6px">All shares on this hub (owner view):</div>
        <table>
          <thead><tr><th>Owner</th><th>Server</th><th>Subject</th><th>Actions</th></tr></thead>
          <tbody id="sharing-all-tbody"></tbody>
        </table>
      </div>
      <div id="sharing-status" class="muted" style="margin-top:8px"></div>
    </section>
    </div>`;
