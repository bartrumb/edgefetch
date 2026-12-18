/**
 * The dashboard page. The script parts share one inline `<script>` scope and run in this order, so a later part may
 * use what an earlier one declares.
 */
import { ICON_LINK_TAGS } from '../../favicon';
import { escapeHtml } from '../../oauth';
import { renderAccessPane } from './panes/access';
import { CONNECTORS_PANE } from './panes/connectors';
import { renderFleetPane } from './panes/fleet';
import { OVERVIEW_PANE } from './panes/overview';
import { renderSettingsPane } from './panes/settings';
import type { DashboardParams } from './params';
import { renderActionsScript } from './script/actions';
import { CONNECTORS_SCRIPT } from './script/connectors';
import { KEYS_SCRIPT } from './script/keys';
import { SETTINGS_SCRIPT } from './script/settings';
import { renderSetupScript } from './script/setup';
import { STATE_SCRIPT } from './script/state';
import { DASHBOARD_STYLE } from './style';

export function renderDashboardHtml(params: DashboardParams): string {
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  ${ICON_LINK_TAGS}
  <title>${escapeHtml(params.serviceName)} — Control Center</title>
  <style>
${DASHBOARD_STYLE}
  </style>
</head>
<body>
  <header>
    <h1>${escapeHtml(params.serviceName)} <span class="pill" id="conn-pill">Loading...</span> <a class="pill" id="update-pill" href="https://github.com/bartrumb/edgefetch/releases" target="_blank" rel="noopener noreferrer" style="display:none"></a></h1>
    <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
      <span class="chip" id="viewer-pill">${escapeHtml(params.principal?.githubLogin ? `@${params.principal.githubLogin} (${params.principal.role})` : `${params.principal?.userId ?? 'owner'} (${params.principal?.role ?? 'owner'})`)}</span>
      <span class="chip" title="Cloudflare Content Signals in robots.txt">Content Signals: honored (ai-input)</span>
      <span class="muted" id="last-poll">Live (15s)</span>
      <button type="button" id="refresh-btn">Refresh</button>
      <form method="post" action="/admin/logout" style="margin:0">
        <input type="hidden" name="csrf" value="${escapeHtml(params.csrf)}">
        <button type="submit">Sign Out</button>
      </form>
    </div>
  </header>

  <nav class="panes" aria-label="Control center sections">
    <div class="panes-inner" role="tablist" id="pane-tabs">
      <button type="button" class="pane-tab" role="tab" id="tab-overview" aria-controls="pane-overview" aria-selected="true" data-pane="overview">Overview <span class="pane-count" id="pane-count-overview"></span></button>
      <button type="button" class="pane-tab" role="tab" id="tab-fleet" aria-controls="pane-fleet" aria-selected="false" tabindex="-1" data-pane="fleet">Fleet <span class="pane-count" id="pane-count-fleet"></span></button>
      <button type="button" class="pane-tab" role="tab" id="tab-connectors" aria-controls="pane-connectors" aria-selected="false" tabindex="-1" data-pane="connectors">Connectors <span class="pane-count" id="pane-count-connectors"></span></button>
      <button type="button" class="pane-tab" role="tab" id="tab-access" aria-controls="pane-access" aria-selected="false" tabindex="-1" data-pane="access">Access <span class="pane-count" id="pane-count-access"></span></button>
      <button type="button" class="pane-tab" role="tab" id="tab-settings" aria-controls="pane-settings" aria-selected="false" tabindex="-1" data-pane="settings">Settings <span class="pane-count" id="pane-count-settings"></span></button>
    </div>
  </nav>

  <div class="wrap">
${OVERVIEW_PANE}

${renderFleetPane(params)}

${CONNECTORS_PANE}

${renderAccessPane(params)}

${renderSettingsPane(params)}
  </div>

  <script>
${renderSetupScript(params)}

${STATE_SCRIPT}

${CONNECTORS_SCRIPT}

${KEYS_SCRIPT}

${SETTINGS_SCRIPT}

${renderActionsScript(params)}
  </script>
</body>
</html>`;
}
