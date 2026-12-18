/** Session values, the section tabs, and the state and formatters the other parts use. */
import type { DashboardParams } from '../params';

/** JSON that is safe inside an inline `<script>`. */
export function safeJsonForInlineScript(val: unknown): string {
  return JSON.stringify(val)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

export function renderSetupScript(params: DashboardParams): string {
  return `    const CSRF = ${safeJsonForInlineScript(params.csrf)};
    const HUB_ORIGIN = ${safeJsonForInlineScript(params.origin)};
    const el = (id) => document.getElementById(id);

    // Section tabs. Cards keep their ids and scripts; a tab only decides which group is shown.
    const PANES = ['overview', 'fleet', 'connectors', 'access', 'settings'];
    const PANE_STORE = 'edgefetch.admin.pane';
    const paneTab = (name) => el('tab-' + name);
    const tabVisible = (name) => !paneTab(name).hidden;
    function showPane(name, opts) {
      if (!PANES.includes(name) || !tabVisible(name)) name = 'overview';
      for (const p of PANES) {
        const on = p === name;
        el('pane-' + p).hidden = !on;
        paneTab(p).setAttribute('aria-selected', on ? 'true' : 'false');
        paneTab(p).tabIndex = on ? 0 : -1;
      }
      if (opts && opts.focusTab) paneTab(name).focus();
      if (location.hash !== '#' + name) history.replaceState(null, '', '#' + name);
      try { localStorage.setItem(PANE_STORE, name); } catch (e) { /* storage unavailable */ }
    }
    function activePane() {
      return PANES.find((p) => paneTab(p).getAttribute('aria-selected') === 'true') || 'overview';
    }
    el('pane-tabs').addEventListener('click', (ev) => {
      const btn = ev.target.closest('[data-pane]');
      if (btn) showPane(btn.dataset.pane);
    });
    el('pane-tabs').addEventListener('keydown', (ev) => {
      const visible = PANES.filter(tabVisible);
      const i = visible.indexOf(activePane());
      let next = null;
      if (ev.key === 'ArrowRight') next = visible[(i + 1) % visible.length];
      else if (ev.key === 'ArrowLeft') next = visible[(i - 1 + visible.length) % visible.length];
      else if (ev.key === 'Home') next = visible[0];
      else if (ev.key === 'End') next = visible[visible.length - 1];
      if (next) { ev.preventDefault(); showPane(next, { focusTab: true }); }
    });
    window.addEventListener('hashchange', () => {
      const h = location.hash.slice(1);
      if (PANES.includes(h)) showPane(h);
    });
    // Hide a tab whose cards are all hidden for this role (e.g. owner-only cards), and keep the counts live.
    const countOf = (id) => { const n = el(id); const v = n ? parseInt(n.textContent, 10) : NaN; return Number.isFinite(v) && v > 0 ? String(v) : ''; };
    function syncPaneTabs() {
      // Role-gated cards start hidden until the first state poll; only judge tab visibility after it.
      for (const p of (lastStateData ? PANES : [])) {
        if (p === 'overview') continue;
        const cards = [...el('pane-' + p).children];
        paneTab(p).hidden = !cards.some((c) => c.style.display !== 'none');
      }
      if (!tabVisible(activePane())) showPane('overview');
      el('pane-count-overview').textContent = countOf('event-count');
      el('pane-count-fleet').textContent = countOf('site-count');
      el('pane-count-connectors').textContent = countOf('mcp-conn-count');
      el('pane-count-access').textContent = countOf('users-count');
    }
    {
      let initial = location.hash.slice(1);
      if (!PANES.includes(initial)) { try { initial = localStorage.getItem(PANE_STORE) || 'overview'; } catch (e) { initial = 'overview'; } }
      showPane(initial);
      setInterval(syncPaneTabs, 1000);
      setTimeout(syncPaneTabs, 0);
    }
    const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;' }[c]));
    let latestEvents = [];
    let lastStateData = null;
    let showFullIps = false;
    let activeCat = 'all';
    const openEventIds = new Set();

    const relTime = (ts) => {
      if (!ts) return 'never';
      const sec = Math.round((Date.now() - ts) / 1000);
      if (sec < 0) {
        const rem = Math.abs(sec);
        return rem < 60 ? rem + 's' : rem < 3600 ? Math.round(rem / 60) + 'm' : Math.round(rem / 3600) + 'd';
      }
      return sec < 60 ? sec + 's ago' : sec < 3600 ? Math.round(sec / 60) + 'm ago' : Math.round(sec / 3600) + 'h ago';
    };

    const fmtClock = (ts) => {
      const d = new Date(ts);
      return d.toLocaleTimeString([], { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0');
    };`;
}
