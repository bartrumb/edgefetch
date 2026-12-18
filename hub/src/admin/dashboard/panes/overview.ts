export const OVERVIEW_PANE = `    <div class="pane" id="pane-overview" role="tabpanel" aria-labelledby="tab-overview" tabindex="-1">
    <div class="kpi-grid">
      <div class="kpi">
        <div class="k-label">Remote Fleet Online</div>
        <div class="k-val" id="kpi-sites">0</div>
        <div class="k-sub" id="kpi-sites-sub">LRU load-balanced primary</div>
      </div>
      <div class="kpi">
        <div class="k-label">Remote Jobs (OK / Err)</div>
        <div class="k-val" id="kpi-jobs">0 / 0</div>
        <div class="k-sub" id="kpi-cooldowns">0 active 429 cooldowns</div>
      </div>
      <div class="kpi">
        <div class="k-label">Recent Crawl Latency</div>
        <div class="k-val" id="kpi-ttfb">—</div>
        <div class="k-sub" id="kpi-reuse">Click any log row for phase timing</div>
      </div>
      <div class="kpi">
        <div class="k-label">MCP Clients &amp; Calls</div>
        <div class="k-val" id="kpi-mcp">0 clients</div>
        <div class="k-sub" id="kpi-grants">0 OAuth 2.1 grants</div>
      </div>
    </div>

    <section class="card">
      <h2>
        <span>Live System Activity &amp; Crawl Log (<span id="event-count">0</span>)</span>
        <div class="tab-bar">
          <button type="button" class="tab active" data-cat="all">All</button>
          <button type="button" class="tab" data-cat="crawl">Crawls</button>
          <button type="button" class="tab" data-cat="mcp">MCP</button>
          <button type="button" class="tab" data-cat="agent">Agents</button>
          <button type="button" class="tab" data-cat="oauth">OAuth</button>
          <button type="button" class="tab" data-cat="warn">Warn / Err</button>
          <input id="log-search" type="text" placeholder="Filter URL, site, client..." style="width:185px;padding:4px 9px;font-size:0.78rem">
          <button type="button" id="clear-events-btn" style="padding:4px 10px;font-size:0.76rem">Clear Log</button>
        </div>
      </h2>
      <div class="log-box" id="log-box"><div class="log-row muted">Waiting for crawl, MCP, or agent events...</div></div>
    </section>

    <section class="card">
      <h2><span>Cloudflare Workers Observability — Single Pane of Glass Filters</span></h2>
      <p class="muted" style="margin:0">Open <strong>Cloudflare Dashboard -&gt; Workers &amp; Pages -&gt; Observability (Traces &amp; Logs)</strong> for long-term retention &amp; OTel waterfall traces:</p>
      <div class="chips">
        <code class="chip">crawler.via</code>
        <code class="chip">net.ttfb_ms &gt; 500</code>
        <code class="chip">net.conn_reused = true</code>
        <code class="chip">event = "agent_ready"</code>
        <code class="chip">event = "agent_failover"</code>
        <code class="chip">crawler.outcome = "ok"</code>
      </div>
    </section>
    </div>`;
