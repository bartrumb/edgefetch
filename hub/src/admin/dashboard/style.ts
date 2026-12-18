export const DASHBOARD_STYLE = `    :root { color-scheme: dark; }
    * { box-sizing: border-box; }
    body { font: 14px/1.5 system-ui, -apple-system, sans-serif; margin: 0; background: #0b1120; color: #e2e8f0; }
    header { background: #111827; border-bottom: 1px solid #1f2937; padding: 14px 24px; display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
    header h1 { font-size: 1.1rem; margin: 0; display: flex; align-items: center; gap: 10px; color: #f8fafc; flex-wrap: wrap; }
    .pill { font-size: 0.75rem; padding: 2px 8px; border-radius: 999px; background: #064e3b; color: #6ee7b7; border: 1px solid #059669; font-weight: 600; text-decoration: none; }
    .pill-warn { background: #78350f; color: #fde68a; border-color: #d97706; }
    .pill-muted { background: #1e293b; color: #94a3b8; border-color: #475569; }
    .wrap { max-width: 1240px; margin: 0 auto; padding: 20px; display: grid; gap: 18px; }
    .panes { position: sticky; top: 0; z-index: 20; background: rgba(11, 17, 32, 0.94); border-bottom: 1px solid #1f2937; backdrop-filter: blur(6px); }
    .panes-inner { max-width: 1240px; margin: 0 auto; padding: 0 20px; display: flex; gap: 4px; overflow-x: auto; scrollbar-width: none; }
    .panes-inner::-webkit-scrollbar { display: none; }
    .pane-tab { background: none; border: 0; border-bottom: 2px solid transparent; border-radius: 0; padding: 13px 14px 11px; color: #94a3b8; font-size: 0.88rem; font-weight: 600; white-space: nowrap; display: inline-flex; align-items: center; gap: 7px; }
    .pane-tab:hover { background: none; color: #e2e8f0; }
    .pane-tab[aria-selected="true"] { color: #f8fafc; border-bottom-color: #38bdf8; }
    .pane-tab:focus-visible { outline: 2px solid #38bdf8; outline-offset: -4px; border-radius: 6px; }
    .pane-tab[hidden] { display: none; }
    .pane-count { font-size: 0.72rem; font-weight: 700; color: #cbd5e1; background: #1e293b; border: 1px solid #334155; border-radius: 6px; padding: 0 6px; min-width: 1.6em; text-align: center; font-variant-numeric: tabular-nums; }
    .pane-count:empty { display: none; }
    .pane-tab[aria-selected="true"] .pane-count { color: #0b1120; background: #38bdf8; border-color: #38bdf8; }
    .pane { display: grid; gap: 18px; }
    .pane[hidden] { display: none; }
    .pane:focus { outline: none; }
    @media (max-width: 720px) {
      .wrap { padding: 14px; }
      .pane > .card { overflow-x: auto; }
    }
    .kpi-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px; }
    .kpi { background: #1e293b; border: 1px solid #334155; border-radius: 10px; padding: 14px 16px; }
    .kpi .k-label { font-size: 0.76rem; color: #94a3b8; text-transform: uppercase; letter-spacing: .04em; font-weight: 600; }
    .kpi .k-val { font-size: 1.35rem; font-weight: 700; color: #f8fafc; margin-top: 4px; }
    .kpi .k-sub { font-size: 0.78rem; color: #64748b; margin-top: 2px; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 18px 20px; }
    .card h2 { margin: 0 0 12px; font-size: 0.98rem; color: #f8fafc; display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
    .muted { color: #94a3b8; font-size: 0.84rem; }
    .grid-3 { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 12px; }
    .site-card { background: #0f172a; border: 1px solid #334155; border-radius: 10px; padding: 14px; }
    .site-top { display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px; }
    .site-name { font-weight: 700; font-size: 0.95rem; color: #38bdf8; }
    .arch { font-size: 0.74rem; background: #1e293b; border: 1px solid #475569; padding: 1px 7px; border-radius: 6px; color: #cbd5e1; }
    .ver { font-size: 0.74rem; background: #064e3b; border: 1px solid #059669; padding: 1px 7px; border-radius: 6px; color: #6ee7b7; font-weight: 600; }
    .ver-legacy { background: #78350f; border-color: #d97706; color: #fde68a; }
    .kv { display: flex; justify-content: space-between; font-size: 0.82rem; color: #94a3b8; margin-top: 4px; }
    .kv strong { color: #e2e8f0; }
    code, pre { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.82rem; }
    .cmd-bar { display: flex; gap: 8px; align-items: center; background: #0f172a; border: 1px solid #334155; border-radius: 8px; padding: 8px 12px; overflow-x: auto; }
    .cmd-bar code { color: #38bdf8; white-space: nowrap; flex: 1; }
    button { font: inherit; font-size: 0.82rem; font-weight: 600; padding: 6px 12px; border-radius: 7px; border: 1px solid #475569; background: #334155; color: #f8fafc; cursor: pointer; }
    button:hover { background: #475569; }
    button.primary { background: #2563eb; border-color: #3b82f6; color: #fff; }
    button.primary:hover { background: #1d4ed8; }
    button.danger { background: #7f1d1d; border-color: #b91c1c; color: #fecaca; padding: 4px 10px; font-size: 0.76rem; }
    a.btn-link { display: inline-flex; align-items: center; gap: 6px; text-decoration: none; font-size: 0.78rem; font-weight: 600; padding: 5px 11px; border-radius: 7px; border: 1px solid #0284c7; background: #0369a1; color: #f0f9ff; }
    a.btn-link:hover { background: #0284c7; }
    .tab-bar { display: flex; gap: 6px; flex-wrap: wrap; align-items: center; }
    .tab { padding: 4px 10px; font-size: 0.78rem; border-radius: 999px; background: #0f172a; border: 1px solid #334155; color: #94a3b8; cursor: pointer; }
    .tab.active { background: #1d4ed8; border-color: #3b82f6; color: #fff; }
    .log-box { background: #090d16; border: 1px solid #334155; border-radius: 9px; max-height: 360px; overflow-y: auto; margin-top: 10px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.79rem; }
    .log-row { padding: 7px 12px; border-bottom: 1px solid #1e293b; cursor: pointer; }
    .log-row:hover { background: #111827; }
    .log-line { display: flex; gap: 8px; align-items: baseline; flex-wrap: wrap; }
    .log-ts { color: #64748b; white-space: nowrap; }
    .badge { font-size: 0.7rem; padding: 1px 6px; border-radius: 4px; font-weight: 700; text-transform: uppercase; }
    .key-info { position: relative; display: inline-block; vertical-align: middle; margin-left: 4px; }
    .key-info > button { display: inline-block; width: auto; padding: 0 6px; font-size: 0.72rem; line-height: 1.4; border-radius: 999px; background: #0f172a; border-color: #475569; color: #7dd3fc; }
    .key-info .key-pop { display: none; position: absolute; left: 0; top: calc(100% + 6px); z-index: 20; width: min(360px, 80vw); background: #0f172a; border: 1px solid #3b82f6; border-radius: 8px; padding: 10px 12px; font-size: 0.78rem; line-height: 1.45; color: #e2e8f0; box-shadow: 0 8px 24px rgba(0,0,0,0.5); white-space: normal; }
    .key-info:hover .key-pop, .key-info:focus-within .key-pop, .key-info.open .key-pop { display: block; }
    .key-pop dt { color: #7dd3fc; font-weight: 700; font-size: 0.72rem; text-transform: uppercase; margin-top: 6px; }
    .key-pop dt:first-child { margin-top: 0; }
    .key-pop dd { margin: 2px 0 0; }
    .key-pop a { color: #38bdf8; }
    @media (max-width: 720px) { .key-info { display: block; margin: 4px 0 0; } .key-info .key-pop { position: static; width: auto; margin-top: 6px; box-shadow: none; } }
    .lvl-info { background: #0c4a6e; color: #7dd3fc; }
    .lvl-warn { background: #78350f; color: #fcd34d; }
    .lvl-error { background: #7f1d1d; color: #fca5a5; }
    .cat { background: #1e293b; color: #cbd5e1; border: 1px solid #334155; }
    .tier-fat { font-size: 0.68rem; padding: 1px 6px; border-radius: 4px; font-weight: 700; background: #14532d; color: #86efac; border: 1px solid #166534; }
    .tier-lite { font-size: 0.68rem; padding: 1px 6px; border-radius: 4px; font-weight: 700; background: #1e293b; color: #94a3b8; border: 1px solid #334155; }
    .log-detail { display: none; margin: 6px 0 2px; padding: 8px 10px; background: #0f172a; border: 1px solid #334155; border-radius: 6px; color: #93c5fd; white-space: pre-wrap; word-break: break-all; }
    .log-row.open .log-detail { display: block; }
    .form-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 10px; margin-top: 10px; }
    label { display: block; font-size: 0.78rem; font-weight: 600; color: #cbd5e1; margin-bottom: 4px; }
    input[type="text"], input[type="url"], input[type="number"], input[type="password"], select { width: 100%; padding: 8px 10px; border-radius: 7px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; font: inherit; }
    table { width: 100%; border-collapse: collapse; font-size: 0.82rem; }
    th, td { text-align: left; padding: 7px 9px; border-bottom: 1px solid #334155; }
    th { color: #94a3b8; font-weight: 600; font-size: 0.75rem; text-transform: uppercase; letter-spacing: .03em; }
    .timing-bar { display: flex; height: 10px; border-radius: 6px; overflow: hidden; background: #0f172a; margin: 10px 0 6px; }
    .seg-dns { background: #a855f7; }
    .seg-tcp { background: #f59e0b; }
    .seg-tls { background: #ec4899; }
    .seg-ttfb { background: #22c55e; }
    pre.out { background: #0f172a; border: 1px solid #334155; border-radius: 8px; padding: 12px; max-height: 320px; overflow: auto; margin: 10px 0 0; color: #cbd5e1; }
    .chips { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
    .chip { background: #0f172a; border: 1px solid #334155; border-radius: 6px; padding: 4px 9px; color: #93c5fd; }`;
