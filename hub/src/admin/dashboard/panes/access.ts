import { escapeHtml } from '../../../oauth';
import type { DashboardParams } from '../params';

export function renderAccessPane(params: DashboardParams): string {
  const mcpCmd = `claude mcp add --transport http ${params.mcpSlug} ${params.origin}/mcp`;

  return `    <div class="pane" id="pane-access" role="tabpanel" aria-labelledby="tab-access" tabindex="-1" hidden>
    <section class="card" id="caller-keys-card" style="display:none">
      <h2>
        <span>Caller API Keys (<span id="caller-keys-count">0</span> active)</span>
        <button type="button" id="caller-keys-refresh-btn" style="padding:4px 11px;font-size:0.78rem">Refresh</button>
      </h2>
      <p class="muted" style="margin:0 0 12px">Give each caller (an app, script or teammate) its own key, sent as <code>Authorization: Bearer &lt;key&gt;</code>. Scopes: <code>fetch</code> covers <code>POST /fetch</code>, <code>/fetch/batch</code>, <code>/v1/*</code> and <code>/compat/*</code>; <code>mcp</code> covers <code>/mcp</code>; <code>admin-read</code> covers <code>GET /agents</code>. A key is shown once when you create it and only its hash is stored, so you can see what each key does and revoke one without affecting the others. The shared <code>CALLER_TOKEN</code> keeps working as a fallback.</p>
      <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center;margin-bottom:12px">
        <input type="text" id="caller-key-name" maxlength="64" placeholder="Key name, e.g. benchmark runner" style="min-width:240px">
        <label style="display:flex;gap:4px;align-items:center"><input type="checkbox" data-caller-key-scope="fetch" checked> fetch</label>
        <label style="display:flex;gap:4px;align-items:center"><input type="checkbox" data-caller-key-scope="mcp"> mcp</label>
        <label style="display:flex;gap:4px;align-items:center"><input type="checkbox" data-caller-key-scope="admin-read"> admin-read</label>
        <button type="button" class="primary" id="caller-key-create-btn">Create key</button>
        <span class="muted" id="caller-keys-status" aria-live="polite"></span>
      </div>
      <div id="caller-key-new" style="display:none;margin-bottom:12px;padding:10px 12px;background:#052e16;border:1px solid #16a34a;border-radius:8px;color:#dcfce7;font-size:0.85rem">
        <strong>Copy this key now.</strong> It will not be shown again.
        <div style="display:flex;gap:8px;align-items:center;margin-top:6px;flex-wrap:wrap"><code id="caller-key-new-value" style="word-break:break-all"></code><button type="button" id="caller-key-copy-btn" style="padding:2px 8px;font-size:0.75rem">Copy</button><button type="button" id="caller-key-hide-btn" style="padding:2px 8px;font-size:0.75rem">Done</button></div>
      </div>
      <table>
        <thead><tr><th>Name</th><th>Prefix</th><th>Scopes</th><th>Created</th><th>Last used</th><th>Uses</th><th>Status</th><th></th></tr></thead>
        <tbody id="caller-keys-tbody"><tr><td colspan="8" class="muted">Loading...</td></tr></tbody>
      </table>
      <h3 style="margin:16px 0 6px;font-size:0.9rem">Shared tokens (legacy)</h3>
      <p class="muted" style="margin:0 0 8px">Use of the shared tokens, so you can tell when no caller sends them any more. Counts can lag by up to a minute.</p>
      <table>
        <thead><tr><th>Token</th><th>Last used</th><th>Route</th><th>Uses</th></tr></thead>
        <tbody id="caller-tokens-legacy-tbody"><tr><td colspan="4" class="muted">Loading...</td></tr></tbody>
      </table>
      <details id="caller-key-events" style="margin-top:14px">
        <summary style="cursor:pointer">Key events</summary>
        <table style="margin-top:8px">
          <thead><tr><th>When</th><th>Key</th><th>Event</th><th>By</th><th>Detail</th></tr></thead>
          <tbody id="caller-key-events-tbody"><tr><td colspan="5" class="muted">Open to load.</td></tr></tbody>
        </table>
      </details>
    </section>
    <section class="card" id="users-card" style="display:none">
      <h2>
        <span>Hub Users &amp; Stored OAuth Tokens (<span id="users-count">0</span> users &middot; <span id="users-total-tokens">0</span> stored token rows)</span>
      </h2>
      <table>
        <thead><tr><th>User</th><th>Role</th><th>Stored Token Rows (Active / Used)</th><th>Active Grants</th><th>Last Login</th></tr></thead>
        <tbody id="users-tbody"><tr><td colspan="5" class="muted">No users registered yet</td></tr></tbody>
      </table>
    </section>

    <section class="card">
      <h2>
        <span>MCP Clients &amp; OAuth 2.1 Grants</span>
        <span style="display:inline-flex;gap:6px;flex-wrap:wrap">
          <a class="btn-link" id="cursor-mcp-btn" href="#">+ Cursor MCP</a>
          <a class="btn-link" id="vscode-mcp-btn" href="#">+ VS Code MCP</a>
        </span>
      </h2>
      <div style="margin-bottom:10px">
        <div class="cmd-bar">
          <code id="mcp-cmd">${escapeHtml(mcpCmd)}</code>
          <button type="button" id="copy-mcp-btn">Copy</button>
        </div>
      </div>
      <table>
        <thead><tr><th>Active MCP Client</th><th>Auth</th><th>Calls</th><th>Last Method</th><th>Seen</th></tr></thead>
        <tbody id="mcp-clients-tbody"><tr><td colspan="5" class="muted">No MCP calls recorded yet</td></tr></tbody>
      </table>
      <h2 style="margin-top:14px;font-size:0.86rem;color:#cbd5e1"><span>Issued OAuth 2.1 Grants</span></h2>
      <table>
        <thead><tr><th>Client</th><th>Scopes</th><th>Expires</th><th></th></tr></thead>
        <tbody id="grants-tbody"><tr><td colspan="4" class="muted">No OAuth 2.1 grants issued yet</td></tr></tbody>
      </table>
    </section>

    <section class="card" id="policy-card" style="display:none">
      <h2><span>Access Policy (<span id="policy-count">0</span> rules)</span></h2>
      <p class="muted" style="margin:0 0 12px">Defaults: every MCP tool and <code>/v1</code> route is <strong>allowed</strong>; other users' MCP servers are <strong>denied</strong> unless shared. A rule for a specific user beats a global (<code>*</code>) rule, an exact resource beats a <code>*</code> prefix, and deny beats allow. Hub owners always bypass tool and route rules, so a rule can never lock the admin out.</p>
      <form id="policy-form" class="form-grid" style="margin-bottom:12px">
        <div>
          <label for="pol-subject">Subject</label>
          <select id="pol-subject"><option value="*">* (everyone)</option></select>
        </div>
        <div>
          <label for="pol-resource">Resource</label>
          <input id="pol-resource" type="text" list="pol-resource-list" required placeholder="tool:agent, route:/v1/agent*, mcp_server:gh_1/notes">
          <datalist id="pol-resource-list"></datalist>
        </div>
        <div>
          <label for="pol-effect">Effect</label>
          <select id="pol-effect"><option value="deny">deny</option><option value="allow">allow</option></select>
        </div>
        <div style="display:flex;align-items:flex-end;gap:8px">
          <button type="submit" class="primary" id="pol-add-btn">Add rule</button>
          <span id="policy-status" class="muted"></span>
        </div>
      </form>
      <table>
        <thead><tr><th>Subject</th><th>Resource</th><th>Effect</th><th>Updated</th><th>Actions</th></tr></thead>
        <tbody id="policy-tbody"><tr><td colspan="5" class="muted">No rules: defaults apply.</td></tr></tbody>
      </table>
    </section>
    </div>`;
}
