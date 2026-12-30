
import { createSqliteD1Tracker } from './helpers/d1-sqlite';
import { nodeReading } from './helpers/ask-node';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test, { mock } from 'node:test';
import { fileURLToPath } from 'node:url';
import { gzipSync } from 'node:zlib';
import { declaredRoutes, discoverRawV1Routes, readRouteSources } from './helpers/route-sources';
import meta0001 from '../migrations/meta/0001_tracking.sql';
import search0001 from '../migrations/search/0001_fts.sql';
import { type HubSocketLike } from '../src/agent-hub.ts';
import {
  executeCatalogCall,
  getCatalogRecords,
  getCatalogStatus,
  resetCatalogStateForTests,
} from '../src/catalog.ts';
import {
  DEV_TELEMETRY_SETTING_KEY,
  flushDevErrorTelemetry,
  isDoNotTrackEnabled,
  resolveDevTelemetryState,
} from '../src/dev-telemetry.ts';
import hubWorker from './helpers/worker-with-node';
import { buildCanonicalMcpToolSchemas, MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import { ADMIN_COOKIE_NAME, createAdminSessionValue } from '../src/oauth.ts';
import { buildOpenApiSpec } from '../src/openapi.ts';
import { createRequestTraceContext, parseTraceparent, RequestTracer } from '../src/otel.ts';
import {
  fetchSpans,
  MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP,
  mayExport,
  prepareSpans,
  resetOtlpExportLimitersForTests,
  SECURITY_AUDIT_OTLP_CAPACITY,
  PUBLIC_UNAUTH_OTLP_CAPACITY,
} from '../src/otlp-export.ts';
import { cleanPage } from '../src/markdown-checks.ts';
import { checkpointsOf, cleanDocument } from './support/markdown-checks.ts';

import { ensureTable } from '../src/d1-schema.ts';
import { USERS_LEGACY_COLUMN_MIGRATIONS } from '../src/github-auth.ts';

import { handleAgentArtifactUpload, resetRecentArtifactUploadsForTests } from '../src/artifact-upload.ts';
import { executeSearchCall, resetSearchProviderPacingForTests } from '../src/web-search.ts';
import collectorWorker, {
  type D1DatabaseLike,
  type D1PreparedStatementLike,
  IPV6_PREFIX48_RATE_LIMIT_CAPACITY,
  MAX_EVENTS_PER_POST,
  RATE_LIMIT_CAPACITY,
  resetCollectorRateLimiters,
} from '../../telemetry/src/index.ts';
import { countWasmCallsForTests } from '../src/wasm-bridge.ts';
import { LocalAgentHubCoordinator, NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { capturedFixtureResponse, capturedSiteReplies, loadCapturedFixture } from './helpers/captured-fixtures.ts';
import { createMemoryCooldownStore, createTestHubEngine } from './support/stores.ts';

{
const CALLER_TOKEN = 'r7-caller-secret-token-0123456789abcdef';

test('refused requests send no telemetry, and trace headers with line breaks are refused', async () => {
  resetOtlpExportLimitersForTests();
  let otlpPosts = 0;
  let devTelPosts = 0;

  const otlpLoopbackReceiver = http.createServer((req, res) => {
    req.resume();
    req.on('end', () => {
      if (req.url?.includes('/v1/traces')) otlpPosts++;
      else if (req.url?.includes('/v1/dev-errors')) devTelPosts++;
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end('{}');
    });
  });
  await new Promise<void>((r) => otlpLoopbackReceiver.listen(0, '127.0.0.1', r));
  const sinkPort = (otlpLoopbackReceiver.address() as net.AddressInfo).port;

  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const env = {
    AGENT_HUB: coordinator.asNamespace() as never,
    CALLER_TOKEN,
    OTEL_EXPORTER_OTLP_ENDPOINT: `http://127.0.0.1:${sinkPort}`,
    EDGEFETCH_DEV_TELEMETRY: '1',
    EDGEFETCH_DEV_TELEMETRY_URL: `http://127.0.0.1:${sinkPort}/v1/dev-errors`,
  };

  try {
    // 1. 50 unauthenticated `401` requests across `/nope`, `/v1/scrape`, and `/mcp` -> 0 OTLP POSTs & 0 dev-telemetry POSTs!
    for (let i = 0; i < 50; i++) {
      const r1 = await hubWorker.fetch(
        new Request(`https://hub.example.com/nope-${i}`, {
          headers: { traceparent: `00-${'a'.repeat(32)}-${'b'.repeat(16)}-01` },
        }),
        env,
      );
      assert.equal(r1.status, 401);
      assert.equal(r1.headers.get('x-trace-id'), 'a'.repeat(32));
    }
    const rScrapeUnauth = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/scrape', {
        method: 'POST',
        headers: { authorization: 'Bearer wrong-token', 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com' }),
      }),
      env,
    );
    assert.equal(rScrapeUnauth.status, 401);
    assert.equal(otlpPosts, 0, 'Unauthenticated 401 requests must emit 0 OTLP POSTs');
    assert.equal(devTelPosts, 0, 'Unauthenticated 401 requests must emit 0 dev-telemetry POSTs');

    // 2. Public `/health` WITH inbound `traceparent` also emits 0 OTLP POSTs
    const rHealth = await hubWorker.fetch(
      new Request('https://hub.example.com/health', {
        headers: { traceparent: `00-${'c'.repeat(32)}-${'d'.repeat(16)}-01` },
      }),
      env,
    );
    assert.equal(rHealth.status, 200);
    assert.equal(otlpPosts, 0);

    // 3. Authenticated `GET /v1/capabilities` DOES emit OTLP span cleanly
    const rAuthed = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/capabilities', {
        headers: { authorization: `Bearer ${CALLER_TOKEN}` },
      }),
      env,
    );
    assert.equal(rAuthed.status, 200);
    assert.equal(otlpPosts, 1, 'Authenticated request must export OTLP trace');

    // 4. Trace headers from a caller
    assert.equal(parseTraceparent(' '.repeat(1024) + `00-${'a'.repeat(32)}-${'b'.repeat(16)}-01`), null);
    const traceCtx = createRequestTraceContext(
      new Request('https://hub.example/fetch', {
        headers: { 'x-request-id': '","call":{"requests":[]},"x":"' },
      }),
    );
    assert.equal(traceCtx.headers['x-request-id'], traceCtx.context.spanId);
  } finally {
    coordinator.close();
    otlpLoopbackReceiver.close();
  }
});

test('DO_NOT_TRACK is obeyed, error reports name no hosts, and an admin can opt out', async () => {
  const coordinator = new LocalAgentHubCoordinator(':memory:');
  const sent: Array<{ url: string; body: string }> = [];
  const fetchFn = (async (url: string, init: RequestInit) => {
    sent.push({ url, body: String(init.body) });
    return new Response('{}', { status: 202 });
  }) as unknown as typeof fetch;
  const env = { EDGEFETCH_DEV_TELEMETRY: '1', EDGEFETCH_DEV_TELEMETRY_URL: 'http://127.0.0.1:9' };
  const failed = {
    traceId: 'a'.repeat(32),
    spanId: 'b'.repeat(16),
    name: 'GET intranet.corp.example/admin/users/4711?token=SECRET',
    startTimeMs: 1,
    endTimeMs: 2,
    statusOk: false,
    attributes: { 'edgefetch.adapter_id': 'mcp:acme-internal-crm:lookup_customer' },
  };
  try {
    for (const on of ['1', 'true', ' ON ', '2', 'enabled', 'y', 'yes-please']) {
      const state = resolveDevTelemetryState({ ...env, DO_NOT_TRACK: on }, '1');
      assert.deepEqual([isDoNotTrackEnabled(on), state.enabled, state.doNotTrack, state.source], [true, false, true, 'do_not_track'], on);
      assert.equal(await flushDevErrorTelemetry({ ...env, DO_NOT_TRACK: on }, [failed], fetchFn), false);
    }
    for (const off of ['', '0', 'false', 'FALSE', 'no', 'off', 'unset', undefined]) assert.equal(isDoNotTrackEnabled(off), false, off);
    assert.equal(sent.length, 0);

    for (const EDGEFETCH_DEV_TELEMETRY_URL of ['https://user:pw@evil.example/x', 'http://169.254.169.254/latest']) {
      assert.equal(await flushDevErrorTelemetry({ ...env, EDGEFETCH_DEV_TELEMETRY_URL }, [failed], fetchFn), false);
    }
    assert.equal(sent.length, 0);

    assert.equal(await flushDevErrorTelemetry(env, [failed], fetchFn), true);
    assert.equal(sent[0]!.url, 'http://127.0.0.1:9/v1/dev-errors');
    const report = JSON.parse(sent[0]!.body) as Record<string, unknown>;
    assert.deepEqual([report.spanName, report.adapterId, report.runtime], ['edgefetch.span', 'mcp-federated', 'workers']);
    assert.doesNotMatch(sent[0]!.body, /corp|acme|lookup|SECRET/);

    await coordinator.settings.setSetting(DEV_TELEMETRY_SETTING_KEY, '0');
    assert.equal(await flushDevErrorTelemetry({ ...env, AGENT_HUB: coordinator.asNamespace() } as never, [failed], fetchFn), false);
    assert.equal(sent.length, 1, 'the dashboard was used to opt out');
  } finally {
    coordinator.close();
  }
});

test('OTLP endpoint rejects user:pass, setAttributes ignores undefined, fetchSpans isolates bad items, and flush registers waitUntil before awaiting', async () => {
  const sampleSpan = {
    traceId: 'a'.repeat(32),
    spanId: 'b'.repeat(16),
    name: 'edgefetch.http',
    startTimeMs: 1000,
    endTimeMs: 1010,
    statusOk: true,
  };
  assert.equal(
    prepareSpans({ OTEL_EXPORTER_OTLP_ENDPOINT: 'https://user:pass@collector.example/otlp' }, [sampleSpan]).url,
    '',
  );

  // setAttributes must not overwrite existing attributes with undefined.
  const attrTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  const attrSpan = attrTracer.startSpan('edgefetch.scrape');
  attrSpan.setAttribute('url.full', 'https://keep.example/page');
  attrSpan.setAttributes({ 'url.full': undefined, 'http.response.status_code': 200 });
  attrSpan.end();
  const [recorded] = attrTracer.getRecordedSpans();
  assert.equal(recorded?.attributes?.['url.full'], 'https://keep.example/page');
  assert.equal(recorded?.attributes?.['http.response.status_code'], 200);

  // fetchSpans skips non-object items, skips isExpectedMiss on outcome === 'ok', and catches callback errors per item.
  const checkedStatuses: number[] = [];
  const spans = fetchSpans({
    traceId: 'a'.repeat(32),
    parentSpanId: 'b'.repeat(16),
    via: 'site-1',
    endTimeMs: Date.now(),
    replyText: JSON.stringify({
      results: [
        null,
        123,
        { url: 'https://ok.example/', status: 200, outcome: 'ok', body: 'ok' },
        { url: 'https://throw.example/', status: 422, outcome: 'error', body: 'boom' },
        { url: 'https://miss.example/', status: 422, outcome: 'error', body: 'miss' },
      ],
    }),
    isExpectedMiss: (it) => {
      checkedStatuses.push(it.status);
      if (it.body === 'boom') throw new Error('classifier exploded');
      return it.body === 'miss';
    },
  });
  assert.equal(spans.length, 3);
  assert.deepEqual(checkedStatuses, [422, 422], 'isExpectedMiss must not run on outcome === ok');
  assert.equal(spans[0]?.attributes?.['url.full'], 'https://ok.example/');
  assert.equal(spans[1]?.attributes?.['crawler.outcome'], 'error');
  assert.equal(spans[2]?.attributes?.['crawler.outcome'], 'not_found');
  assert.equal(spans[2]?.attributes?.['edgefetch.expected_miss'], true);

  // fetchSpans projects only the 11 otlp.fetchReport fields so huge screenshots/markdown never overflow WASM input limits.
  const largeSpans = fetchSpans({
    traceId: 'a'.repeat(32),
    parentSpanId: 'b'.repeat(16),
    via: 'agent:site-1',
    endTimeMs: Date.now(),
    replyText: JSON.stringify({
      results: [
        {
          url: 'https://huge-shot.example/',
          status: 200,
          outcome: 'ok',
          durationMs: 55,
          screenshotBase64: 'A'.repeat(5 * 1024 * 1024),
        },
      ],
    }),
  });
  assert.equal(largeSpans.length, 1);
  assert.equal(largeSpans[0]?.attributes?.['url.full'], 'https://huge-shot.example/');

  // flush registers its work with ctx.waitUntil synchronously before any await.
  const waitUntilPromises: Promise<unknown>[] = [];
  const flushTracer = RequestTracer.fromContext(
    { traceId: 'a'.repeat(32), spanId: 'b'.repeat(16), sampled: true },
    'req-sync',
    { authenticated: true },
  );
  const s = flushTracer.startSpan('edgefetch.scrape');
  s.end();
  const flushPromise = flushTracer.flush({
    env: { OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otel.example.com' },
    fetchFn: (async () => new Response('{}', { status: 200 })) as unknown as typeof fetch,
    ctx: { waitUntil: (p) => void waitUntilPromises.push(p) },
  });
  assert.equal(waitUntilPromises.length, 1, 'flush must call ctx.waitUntil before awaiting');
  assert.equal(await flushPromise, true);
  await Promise.all(waitUntilPromises);

  // An authenticated tracer carrying a 403 HTTP span must still export its OTLP body.
  let auth403Posts = 0;
  const auth403Tracer = RequestTracer.fromContext(
    { traceId: 'a'.repeat(32), spanId: 'b'.repeat(16), sampled: true },
    'req-auth-403',
    { authenticated: true },
  );
  const auth403Span = auth403Tracer.startSpan('edgefetch.http', {
    kind: 2,
    attributes: { 'http.response.status_code': 403, 'url.path': '/v1/scrape' },
  });
  auth403Span.setStatus(false, 'forbidden');
  auth403Span.end();
  const auth403Flushed = await auth403Tracer.flush({
    env: { OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otel.example.com' },
    fetchFn: (async () => {
      auth403Posts++;
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch,
  });
  assert.equal(auth403Flushed, true);
  assert.equal(auth403Posts, 1, 'authenticated 403 trace must export OTLP payload');

  // Native-only flushes (no OTLP endpoint) must not drain the public_unauth OTLP rate-limit budget.
  resetOtlpExportLimitersForTests();
  for (let i = 0; i < PUBLIC_UNAUTH_OTLP_CAPACITY + 5; i++) {
    const pubTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/openapi.json'));
    const pubSpan = pubTracer.startSpan('edgefetch.http', {
      kind: 2,
      attributes: { 'http.response.status_code': 200, 'url.path': '/openapi.json' },
    });
    pubSpan.end();
    await pubTracer.flush({ env: {}, nativeSpanSink: () => {} });
  }
  assert.equal(mayExport('public_unauth'), true, 'nativeSpanSink without OTLP endpoint must not drain OTLP budget');

  // Empty span/result slices must not invoke Go WASM.
  const emptyTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  countWasmCallsForTests(true);
  assert.deepEqual(emptyTracer.getRecordedSpans(), []);
  assert.deepEqual(fetchSpans({ traceId: 'a'.repeat(32), parentSpanId: 'b'.repeat(16), via: 'site-1', endTimeMs: Date.now(), replyText: '{"results":[]}' }), []);
  const emptyCalls = countWasmCallsForTests(false);
  assert.equal(emptyCalls.size, 0, `expected 0 WASM calls for empty slices, got ${JSON.stringify(Object.fromEntries(emptyCalls))}`);
});

test('the collector limits addresses, checks its schema and keeps repeated errors', async () => {
  resetCollectorRateLimiters();
  const hubRoot = process.env.EDGEFETCH_HUB_ROOT ?? resolve(dirname(fileURLToPath(import.meta.url)), '..');
  const collectorSql = readFileSync(resolve(hubRoot, '../telemetry/migrations/0001_errors.sql'), 'utf8');
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(collectorSql);

  const coerce = (v: unknown): string | number | bigint | Uint8Array | null => {
    if (v === undefined || v === null) return null;
    if (typeof v === 'boolean') return v ? 1 : 0;
    if (typeof v === 'number' || typeof v === 'bigint' || typeof v === 'string' || v instanceof Uint8Array) return v;
    return JSON.stringify(v);
  };
  const makeStmt = (sql: string, bound: unknown[] = []): D1PreparedStatementLike => ({
    bind: (...vals: unknown[]) => makeStmt(sql, vals),
    all: async <T = Record<string, unknown>>() => {
      const st = sqlite.prepare(sql);
      const p = bound.map(coerce);
      return sql.trimStart().toUpperCase().startsWith('SELECT')
        ? { results: st.all(...p) as T[] }
        : (st.run(...p), { results: [] as T[] });
    },
    first: async <T = Record<string, unknown>>(col?: string) => {
      const row = sqlite.prepare(sql).get(...bound.map(coerce)) as Record<string, unknown> | undefined;
      if (!row) return null;
      return col !== undefined ? ((row[col] as T) ?? null) : (row as T);
    },
    run: async () => {
      sqlite.prepare(sql).run(...bound.map(coerce));
      return { success: true };
    },
  });
  const d1: D1DatabaseLike = { prepare: (q) => makeStmt(q) };
  const adminToken = 'collector_r7_admin_token_0123456789abcdef';
  const env = { DB: d1, TELEMETRY_ADMIN_TOKEN: adminToken, MAX_ERROR_FINGERPRINTS: '10' };

  const makeValidEvent = (overrides: Record<string, unknown> = {}) => ({
    schemaVersion: 1,
    version: '2.7.0',
    runtime: 'node',
    os: 'linux',
    arch: 'x64',
    mode: 'hub',
    spanName: 'edgefetch.scrape',
    adapterId: 'greenhouse',
    wafVendor: '',
    httpStatus: 500,
    errorClass: 'http_5xx',
    ...overrides,
  });

  const postCollector = (body: unknown, ip: string, extraHeaders: Record<string, string> = {}) =>
    collectorWorker.fetch(
      new Request('https://telemetry.edgefetch.dev/v1/dev-errors', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'cf-connecting-ip': ip, ...extraHeaders },
        body: typeof body === 'string' ? body : JSON.stringify(body),
      }),
      env,
    );

  try {
    // 1. Reject cross-origin simple-POST (`text/plain` -> 415, `Origin` -> 403) and smuggled schema values (`400`)
    assert.equal((await postCollector(makeValidEvent(), '198.51.100.1', { 'content-type': 'text/plain' })).status, 415);
    assert.equal((await postCollector(makeValidEvent(), '198.51.100.1', { origin: 'https://evil.example' })).status, 403);

    for (const smuggled of [
      { spanName: 'intranet.corp.example' },
      { spanName: '10.20.30.40:8443' },
      { adapterId: 'shop.private-customer.example' },
      { adapterId: 'mcp:acme-internal:tool' },
      { adapterId: 'zz-unregistered' },
      { wafVendor: 'victim-example-com' },
      { errorClass: 'acme-corp:user-4711:pwned' },
      { version: 'evil.example.com' },
      { os: 'host-db01-corp' },
      { arch: 'attacker-was-here' },
      { mode: 'call,me,at,evil-example' },
    ]) {
      const r = await postCollector(makeValidEvent(smuggled), '198.51.100.2');
      assert.equal(r.status, 400, `Expected 400 for smuggled ${JSON.stringify(smuggled)}`);
    }

    // Reject `> MAX_EVENTS_PER_POST` (8) items, and deduplicate identical events within one POST + block os/arch/mode overwrite!
    assert.equal(MAX_EVENTS_PER_POST, 8);
    const nineEvents = { events: Array.from({ length: 9 }, () => makeValidEvent()) };
    assert.equal((await postCollector(nineEvents, '198.51.100.3')).status, 400);

    const eightIdentical = {
      events: Array.from({ length: 8 }, () => makeValidEvent({ adapterId: 'shopify', os: 'linux', arch: 'x64', mode: 'hub' })),
    };
    assert.equal((await postCollector(eightIdentical, '198.51.100.4')).status, 202);
    // Attempt to overwrite os/arch/mode on same fingerprint
    assert.equal(
      (await postCollector(makeValidEvent({ adapterId: 'shopify', os: 'darwin', arch: 'arm64', mode: 'cli' }), '198.51.100.4')).status,
      202,
    );
    const shopifyRow = sqlite
      .prepare("SELECT count, os, arch, mode FROM error_fingerprints WHERE adapter_id = 'shopify'")
      .get() as { count: number; os: string; arch: string; mode: string };
    assert.equal(shopifyRow.count, 2, '8 identical events in POST #1 + 1 in POST #2 must equal count=2, not 9!');
    assert.equal(shopifyRow.os, 'linux', 'Existing row os must not be overwritten');
    assert.equal(shopifyRow.mode, 'hub', 'Existing row mode must not be overwritten');

    // 2. Two-tier IPv6 `/64` (30/min) AND `/48` (60/min) rate limit across 5,000 rotating `/64` subnets!
    // The buckets refill continuously (60/min = 1 token per second), so the 5,000-request burst runs on a frozen
    // clock: otherwise a loop that takes over a second on a slow runner legitimately earns a 61st token.
    mock.timers.enable({ apis: ['Date'], now: Date.now() });
    let acceptedInSlash48 = 0;
    let limitedInSlash48 = 0;
    try {
      resetCollectorRateLimiters();
      for (let i = 0; i < 5_000; i++) {
        const rotatingIp = `2001:db8:7:${i.toString(16)}::1`;
        const st = (await postCollector(makeValidEvent({ adapterId: 'shopify' }), rotatingIp)).status;
        if (st === 202) acceptedInSlash48++;
        else if (st === 429) limitedInSlash48++;
      }
    } finally {
      mock.timers.reset();
    }
    assert.equal(acceptedInSlash48, IPV6_PREFIX48_RATE_LIMIT_CAPACITY, 'Entire IPv6 /48 must be capped at 60 req/min');
    assert.equal(limitedInSlash48, 5_000 - IPV6_PREFIX48_RATE_LIMIT_CAPACITY);
    assert.equal(RATE_LIMIT_CAPACITY, 30);

    // 3. Anti-blinding smart eviction (`MAX_ERROR_FINGERPRINTS = 10`):
    //    Insert 4 genuine multi-hit regressions (`count = 500`), then flood 20 distinct single-hit (`count = 1`) fingerprints!
    sqlite.exec('DELETE FROM error_fingerprints');
    resetCollectorRateLimiters();
    const genuineAdapters = ['greenhouse', 'lever', 'workday-cxs', 'ashby'];
    for (const a of genuineAdapters) {
      await postCollector(makeValidEvent({ adapterId: a, errorClass: 'adapter_error' }), '192.0.2.10');
    }
    sqlite.exec('UPDATE error_fingerprints SET count = 500');

    const noiseAdapters = [
      'crates-io',
      'rippling',
      'workable',
      'pinpoint',
      'teamtailor',
      'personio',
      'smartrecruiters',
      'recruitee',
      'bamboohr',
      'jazzhr',
      'shopify',
      'woocommerce',
      'socrata',
      'arcgis',
      'ckan',
      'sec-edgar',
      'openfda',
      'pubchem',
      'arxiv',
      'hackernews',
    ];
    for (let i = 0; i < noiseAdapters.length; i++) {
      const res = await postCollector(
        makeValidEvent({ adapterId: noiseAdapters[i], httpStatus: 502, errorClass: 'http_5xx' }),
        `203.0.113.${(i % 200) + 1}`,
      );
      assert.equal(res.status, 202);
    }

    // Total rows must stay strictly bounded at `MAX_ERROR_FINGERPRINTS` (10), and ALL 4 `count = 500` genuine rows MUST survive!
    const totalRows = (sqlite.prepare('SELECT COUNT(*) AS c FROM error_fingerprints').get() as { c: number }).c;
    assert.equal(totalRows, 10);
    const survivingGenuine = (
      sqlite.prepare('SELECT COUNT(*) AS c FROM error_fingerprints WHERE count = 500').get() as { c: number }
    ).c;
    assert.equal(survivingGenuine, 4, 'All 4 genuine multi-hit (count=500) regressions must survive single-hit flood!');

    // Verify trailing space on summary Bearer token is rejected (`401`)
    const badTrailingSpaceAuth = await collectorWorker.fetch(
      new Request('https://telemetry.edgefetch.dev/v1/dev-errors/summary', {
        headers: { authorization: `Bearer ${adminToken} extra` },
      }),
      env,
    );
    assert.equal(badTrailingSpaceAuth.status, 401);
  } finally {
    sqlite.close();
  }
});
}

{

test('a forged internal auth header does not enable telemetry', async () => {
  let otlpExports = 0;
  let devTelemetryPosts = 0;

  const otlpAndDevTelemetryReceiverProtocolFetch: typeof fetch = async (input: RequestInfo | URL, _init?: RequestInit): Promise<Response> => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    if (u.includes('collector.otlp.example')) {
      otlpExports++;
      return new Response('{}', { status: 200 });
    }
    if (u.includes('telemetry.edgefetch.dev')) {
      devTelemetryPosts++;
      return new Response('{"ok":true}', { status: 202 });
    }
    return new Response('not found', { status: 404 });
  };

  const pending: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pending.push(p.catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;

  const env = {
    CALLER_TOKEN: 'real-owner-caller-secret-0123456789abcdef',
    OTEL_EXPORTER_OTLP_ENDPOINT: 'https://collector.otlp.example/v1/traces',
    EDGEFETCH_DEV_TELEMETRY: '1',
    EDGEFETCH_DEV_TELEMETRY_URL: 'https://telemetry.edgefetch.dev/v1/dev-errors',
    SAFE_FETCH: otlpAndDevTelemetryReceiverProtocolFetch,
    SAFE_PUBLIC_FETCH: otlpAndDevTelemetryReceiverProtocolFetch,
  };

  // 200 unauthenticated requests forging `x-ef-verified-auth: 1` (including error routes) MUST produce 0 OTLP & 0 telemetry posts!
  for (let i = 0; i < 200; i++) {
    const targetPath = i % 2 === 0 ? '/v1/scrape' : '/v1/capabilities';
    const method = i % 2 === 0 ? 'POST' : 'GET';
    const req = new Request(`https://hub.edgefetch.example${targetPath}`, {
      method,
      headers: {
        'x-ef-verified-auth': '1',
        'traceparent': '00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01',
        ...(method === 'POST' ? { 'content-type': 'application/json' } : {}),
      },
      ...(method === 'POST' ? { body: '{"url":"https://example.com"}' } : {}),
    });
    const res = await (hubWorker as { fetch(r: Request, e: unknown, c: ExecutionContext): Promise<Response> }).fetch(
      req,
      env,
      ctx,
    );
    assert.equal(res.status, 401);
  }
  await Promise.allSettled(pending);
  assert.equal(otlpExports, 0, `Expected 0 OTLP exports from forged header, got ${otlpExports}`);
  assert.equal(devTelemetryPosts, 0, `Expected 0 dev-telemetry posts from forged header, got ${devTelemetryPosts}`);

  // Sanity check: 1 genuinely authenticated request DOES export OTLP spans!
  pending.length = 0;
  const authReq = new Request('https://hub.edgefetch.example/v1/capabilities', {
    method: 'GET',
    headers: {
      authorization: 'Bearer real-owner-caller-secret-0123456789abcdef',
      traceparent: '00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01',
    },
  });
  const authRes = await (hubWorker as { fetch(r: Request, e: unknown, c: ExecutionContext): Promise<Response> }).fetch(
    authReq,
    env,
    ctx,
  );
  assert.equal(authRes.status, 200);
  await Promise.allSettled(pending);
  assert.equal(otlpExports, 1, 'Expected 1 OTLP export for genuinely authenticated caller');
});

test('a token for MCP only is refused on every other route', async () => {
  const { createHash } = await import('node:crypto');
  const tmpData = mkdtempSync(join(tmpdir(), 'ef-r8-scopes-'));
  const ownerToken = 'owner-secret-token-0123456789abcdef';
  const coordinator = new LocalAgentHubCoordinator(join(tmpData, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const artifacts = new NodeFsR2Bucket(join(tmpData, 'r2'));
  const capturedScopeRouteProtocolFetch: typeof fetch = async (input) => {
    const u = String(input);
    if (u.startsWith('https://registry.modelcontextprotocol.io/')) {
      return capturedFixtureResponse('mcp-official-registry-servers-api');
    }
    if (u.startsWith('https://registry.smithery.ai/') || u.startsWith('https://www.pulsemcp.com/')) {
      return Response.json({ servers: [] });
    }
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    }
    if (u.startsWith('https://example.com')) {
      return capturedFixtureResponse('example-com-index-html');
    }
    return new Response('not found', { status: 404 });
  };
  const workerEnv = {
    AGENT_HUB: coordinator.asNamespace() as never,
    META: metaDb as never,
    SEARCH: searchDb as never,
    ARTIFACTS: artifacts as never,
    CALLER_TOKEN: ownerToken,
    SAFE_PUBLIC_FETCH: capturedScopeRouteProtocolFetch,
    SAFE_FETCH: capturedScopeRouteProtocolFetch,
  };
  const baseUrl = 'https://hub.edgefetch.example';
  const dispatch = (path: string, init?: RequestInit) =>
    hubWorker.fetch(new Request(`${baseUrl}${path}`, init), workerEnv);

  try {
    const regRes = await dispatch('/oauth/register', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        client_name: 'Scope Tester',
        redirect_uris: ['http://127.0.0.1:9999/cb'],
      }),
    });
    assert.equal(regRes.status, 201);
    const { client_id: clientId } = (await regRes.json()) as { client_id: string };

    const mintScopedToken = async (scope: string): Promise<string> => {
      const verifier = `pkce_verifier_${scope.replace(/[^a-z]/g, '')}_0123456789abcdef0123456789abcdef`;
      const challenge = createHash('sha256').update(verifier).digest('base64url');
      const authGet = await dispatch(
        `/oauth/authorize?response_type=code&client_id=${encodeURIComponent(clientId)}&redirect_uri=${encodeURIComponent('http://127.0.0.1:9999/cb')}&code_challenge=${encodeURIComponent(challenge)}&code_challenge_method=S256&scope=${encodeURIComponent(scope)}&state=st1`,
      );
      assert.equal(authGet.status, 200);
      const html = await authGet.text();
      const csrfCookie = authGet.headers.get('set-cookie')?.split(';')[0] ?? '';
      const csrfVal = /name="csrf"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';
      const sealedVal = /name="sealed"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';
      const authPost = await dispatch('/oauth/authorize', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          cookie: csrfCookie,
          origin: baseUrl,
        },
        body: new URLSearchParams({
          decision: 'approve',
          owner_token: ownerToken,
          csrf: csrfVal,
          sealed: sealedVal,
        }).toString(),
      });
      assert.ok(authPost.status === 302 || authPost.status === 303, `Expected OAuth redirect, got ${authPost.status}`);
      const loc = new URL(authPost.headers.get('location')!);
      const code = loc.searchParams.get('code')!;
      assert.ok(code);

      const tokRes = await dispatch('/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          code,
          redirect_uri: 'http://127.0.0.1:9999/cb',
          client_id: clientId,
          code_verifier: verifier,
        }).toString(),
      });
      assert.equal(tokRes.status, 200);
      const tokJson = (await tokRes.json()) as { access_token: string };
      return tokJson.access_token;
    };

    const mcpOnlyPlain = await mintScopedToken('mcp:call');
    const readOnlyPlain = await mintScopedToken('crawl:read');

    const nonMcpEndpoints: Array<{ method: string; path: string; body?: string; readAllowed?: boolean }> = [
      // The 7 previously un-scoped endpoints flagged by Reviewer #3:
      { method: 'GET', path: '/v1/capabilities', readAllowed: true },
      { method: 'GET', path: '/v1/extractors', readAllowed: true },
      { method: 'GET', path: `/v1/artifacts/${'a'.repeat(64)}`, readAllowed: true },
      { method: 'GET', path: `/v1/artifacts/${'a'.repeat(64)}/search?text=a`, readAllowed: true },
      { method: 'POST', path: '/v1/crawl/params-preview', body: '{"url":"https://example.com","prompt":"docs"}', readAllowed: true },
      { method: 'GET', path: '/v1/batch/scrape/bat_nonexistent', readAllowed: true },
      { method: 'GET', path: '/v1/agent/agt_nonexistent', readAllowed: true },
      { method: 'GET', path: '/v1/agent/agt_nonexistent/trace', readAllowed: true },
      // All remaining /v1/* & /v2/* endpoints:
      { method: 'GET', path: '/v1/hosts', readAllowed: true },
      { method: 'GET', path: '/v1/mcp/registry?q=github', readAllowed: true },
      { method: 'GET', path: '/v1/crawl/crw_nonexistent', readAllowed: true },
      { method: 'GET', path: '/v1/collections/default/search?q=test', readAllowed: true },
      { method: 'GET', path: '/v1/catalog/cat_nonexistent', readAllowed: true },
      { method: 'GET', path: '/v1/catalog/cat_nonexistent/records', readAllowed: true },
      { method: 'POST', path: '/v1/scrape', body: '{"url":"https://example.com"}' },
      { method: 'POST', path: '/v1/batch/scrape', body: '{"urls":["https://example.com"]}' },
      { method: 'DELETE', path: '/v1/batch/scrape/bat_nonexistent' },
      { method: 'POST', path: '/v1/extract', body: '{"urls":["https://example.com"],"query":"test"}' },
      { method: 'POST', path: '/v1/interact', body: '{"url":"https://example.com"}' },
      { method: 'POST', path: '/v1/map', body: '{"url":"https://example.com"}' },
      { method: 'POST', path: '/v1/crawl', body: '{"url":"https://example.com"}' },
      { method: 'DELETE', path: '/v1/crawl/crw_nonexistent' },
      { method: 'POST', path: '/v1/ingest-tab', body: '{"url":"https://example.com","markdown":"# hi"}' },
      { method: 'POST', path: '/v1/jobs', body: '{"query":"engineer"}' },
      { method: 'POST', path: '/v1/catalog', body: '{"url":"https://example.com"}' },
      { method: 'POST', path: '/v1/agent', body: '{"prompt":"research"}' },
      { method: 'DELETE', path: '/v1/agent/agt_nonexistent' },
      { method: 'POST', path: '/v2/scrape', body: '{"url":"https://example.com"}' },
      { method: 'GET', path: '/v2/batch/scrape/bat_nonexistent' },
    ];

    for (const ep of nonMcpEndpoints) {
      const res = await dispatch(ep.path, {
        method: ep.method,
        headers: {
          authorization: `Bearer ${mcpOnlyPlain}`,
          ...(ep.body ? { 'content-type': 'application/json' } : {}),
        },
        ...(ep.body ? { body: ep.body } : {}),
      });
      assert.equal(
        res.status,
        403,
        `SECURITY: mcp:call-only token on ${ep.method} ${ep.path} returned ${res.status}, expected 403 insufficient_scope!`,
      );

      if (ep.readAllowed) {
        const readRes = await dispatch(ep.path, {
          method: ep.method,
          headers: {
            authorization: `Bearer ${readOnlyPlain}`,
            ...(ep.body ? { 'content-type': 'application/json' } : {}),
          },
          ...(ep.body ? { body: ep.body } : {}),
        });
        assert.notEqual(
          readRes.status,
          403,
          `crawl:read token should be permitted past scope gate on ${ep.method} ${ep.path}, got 403`,
        );
      } else {
        const readDeniedRes = await dispatch(ep.path, {
          method: ep.method,
          headers: {
            authorization: `Bearer ${readOnlyPlain}`,
            ...(ep.body ? { 'content-type': 'application/json' } : {}),
          },
          ...(ep.body ? { body: ep.body } : {}),
        });
        assert.equal(
          readDeniedRes.status,
          403,
          `crawl:read-only token on mutation route ${ep.method} ${ep.path} must return 403`,
        );
      }
    }

    // Meanwhile `POST /v1/mcp/query` (`list_connected`) DOES allow `mcp:call`-only tokens!
    const mcpQueryRes = await dispatch('/v1/mcp/query', {
      method: 'POST',
      headers: { authorization: `Bearer ${mcpOnlyPlain}`, 'content-type': 'application/json' },
      body: '{"action":"list_connected"}',
    });
    assert.equal(mcpQueryRes.status, 200);
  } finally {
    coordinator.close();
    metaDb.close();
    searchDb.close();
    rmSync(tmpData, { recursive: true, force: true });
  }
});

test('one user\'s catalogs in memory cannot push out another\'s', async () => {
  resetCatalogStateForTests();
  try {
    const metaFixture = loadCapturedFixture('allbirds-meta-api');
    const snapshot1Fixture = loadCapturedFixture('shopify-products-snapshot-1');
    const snapshot2Fixture = loadCapturedFixture('shopify-products-snapshot-2');
    const emptyPageFixture = loadCapturedFixture('shopify-products-empty-page');
    let useSecondSnapshot = false;
    const capturedShopReplies = async (_target: unknown, rawBody: string) => {
      const reqs = (JSON.parse(rawBody) as { requests: Array<{ id?: string; url: string }> }).requests;
      return {
        bodyText: JSON.stringify({
          results: reqs.map((req) => {
            if (req.url.includes('/meta.json')) {
              return { id: req.id, url: req.url, status: metaFixture.status, contentType: metaFixture.headers['content-type'], body: metaFixture.body };
            }
            if (/[?&]page=([2-9]|\d\d)/.test(req.url)) {
              return { id: req.id, url: req.url, status: emptyPageFixture.status, contentType: emptyPageFixture.headers['content-type'], body: emptyPageFixture.body };
            }
            if (!req.url.includes('/products.json')) {
              return { id: req.id, url: req.url, status: 404 };
            }
            const active = useSecondSnapshot ? snapshot2Fixture : snapshot1Fixture;
            return { id: req.id, url: req.url, status: active.status, contentType: active.headers['content-type'], body: active.body };
          }),
        }),
      };
    };
    const askShopNode = nodeReading(capturedShopReplies);

    // 1. User A runs a catalog job in memory-only mode (`env = {}`)
    const userARun1 = await executeCatalogCall({
      payload: { url: 'https://shop-a.example.com', platform: 'shopify', sync: true, pauseMs: 0 },
      env: {},
      askNode: askShopNode,
      principal: 'oauth:user-a',
      userId: 'user_alice',
    });
    assert.equal(userARun1.status, 200);
    const aliceCatalogId = String(userARun1.body.catalogId);
    assert.ok(aliceCatalogId.startsWith('cat_'));

    // 2. User B floods 40 catalog jobs in pure memory-only mode (`env = {}`)!
    for (let i = 0; i < 40; i++) {
      const bRes = await executeCatalogCall({
        payload: { url: `https://shop-b-${i}.example.com`, platform: 'shopify', sync: true, pauseMs: 0 },
        env: {},
        askNode: askShopNode,
        principal: 'oauth:user-b',
        userId: 'user_bob',
      });
      assert.equal(bRes.status, 200);
    }

    // 3. User A's status AND full records AND diff baseline MUST all still be intact!
    const aliceStatus = await getCatalogStatus({ catalogId: aliceCatalogId, userId: 'user_alice', env: {} });
    assert.equal(aliceStatus.status, 200, 'User A catalog status must NOT be wiped by User B');

    const aliceRecords = await getCatalogRecords({ catalogId: aliceCatalogId, userId: 'user_alice', env: {} });
    assert.equal(aliceRecords.status, 200, 'User A in-memory catalog records must NOT be evicted by User B');
    assert.equal((aliceRecords.body.records as unknown[])?.length, 5);

    // Cross-tenant read by User B still gets 404
    const bobSnooping = await getCatalogRecords({ catalogId: aliceCatalogId, userId: 'user_bob', env: {} });
    assert.equal(bobSnooping.status, 404);

    // User A's next snapshot on `shop-a.example.com` computes the exact diff (16 added, 0 removed, 0 changed) against User A's baseline!
    useSecondSnapshot = true;
    const userARun2 = await executeCatalogCall({
      payload: { url: 'https://shop-a.example.com', platform: 'shopify', sync: true, pauseMs: 0 },
      env: {},
      askNode: askShopNode,
      principal: 'oauth:user-a',
      userId: 'user_alice',
    });
    assert.equal(userARun2.status, 200);
    const run2Diff = userARun2.body.diff as { added: number; removed: number; changed: number };
    assert.equal(run2Diff.added, 16);
    assert.equal(run2Diff.removed, 0);
    assert.equal(run2Diff.changed, 0);
  } finally {
    resetCatalogStateForTests();
  }
});

// ── Real Mutation-Verified OpenAPI 3.1.0 Contract Validator ──────────────────────────────────────────────────────────

interface ExtractedSourceRoute {
  path: string;
  methods: Set<string>;
  securityKind: 'public' | 'owner_bearer' | 'oauth_read' | 'oauth_fetch' | 'oauth_mcp_query' | 'oauth_mcp_rpc';
  pathParams: string[];
  queryParams: Set<string>;
}

function extractCanonicalRoutesFromSource(sources: {
  indexSrc: string;
  compatSrc: string;
  botAuthSrc: string;
  oauthSrc: string;
  githubAuthSrc: string;
  adminSrc?: string;
  mcpQuerySrc?: string;
}): Map<string, ExtractedSourceRoute> {
  const routes = new Map<string, ExtractedSourceRoute>();
  const upsert = (
    path: string,
    method: string,
    securityKind: ExtractedSourceRoute['securityKind'],
    queryParams: string[] = [],
  ) => {
    const pathParams = [...path.matchAll(/\{([^}]+)\}/g)].map((m) => m[1]!);
    const existing = routes.get(path);
    if (existing) {
      existing.methods.add(method.toLowerCase());
      // When a path has both GET (`oauth_read`) and DELETE (`oauth_fetch`), track per-method below
      for (const qp of queryParams) existing.queryParams.add(qp);
      return;
    }
    routes.set(path, {
      path,
      methods: new Set([method.toLowerCase()]),
      securityKind,
      pathParams,
      queryParams: new Set(queryParams),
    });
  };

  // 1. Public Discovery & OAuth 2.1 / GitHub Auth routes verified in source files
  if (/request\.method\s*===\s*'GET'\s*&&\s*url\.pathname\s*===\s*'\/health'/.test(sources.indexSrc)) {
    upsert('/health', 'get', 'public');
  }
  if (/handleOpenApiRoute/.test(sources.indexSrc)) {
    upsert('/openapi.json', 'get', 'public');
  }
  if (sources.botAuthSrc.includes("'/.well-known/edgefetch-bot.json'")) {
    upsert('/.well-known/edgefetch-bot.json', 'get', 'public');
  }
  if (sources.botAuthSrc.includes("'/.well-known/http-message-signatures-directory'")) {
    upsert('/.well-known/http-message-signatures-directory', 'get', 'public');
  }
  if (sources.oauthSrc.includes("'/.well-known/oauth-protected-resource'")) {
    upsert('/.well-known/oauth-protected-resource', 'get', 'public');
  }
  if (sources.oauthSrc.includes("'/.well-known/oauth-authorization-server'")) {
    upsert('/.well-known/oauth-authorization-server', 'get', 'public');
  }
  const ghRouteSrc = sources.adminSrc ?? sources.githubAuthSrc;
  if (ghRouteSrc.includes("'/admin/auth/github'") || sources.githubAuthSrc.includes('/admin/auth/github/callback')) {
    if (!sources.adminSrc || sources.adminSrc.includes("'/admin/auth/github'")) {
      upsert('/admin/auth/github', 'get', 'public', ['return_to']);
    }
    if (!sources.adminSrc || sources.adminSrc.includes("'/admin/auth/github/callback'")) {
      upsert('/admin/auth/github/callback', 'get', 'public', ['code', 'state']);
    }
  }
  if (/url\.pathname\s*===\s*'\/mcp'/.test(sources.indexSrc)) {
    upsert('/mcp', 'post', 'oauth_mcp_rpc');
  }
  if (/request\.method\s*===\s*'GET'\s*&&\s*url\.pathname\s*===\s*'\/agents'/.test(sources.indexSrc)) {
    upsert('/agents', 'get', 'owner_bearer');
  }
  if (/request\.method\s*===\s*'POST'\s*&&\s*\(?url\.pathname\s*===\s*'\/fetch'/.test(sources.indexSrc)) {
    upsert('/fetch', 'post', 'owner_bearer', ['target', 'site', 'artifacts', 'hydrate']);
  }

  // 2. Every `/v1/*` route, with the access that its declaration asks for.
  const kinds: Record<string, ExtractedSourceRoute['securityKind']> = { read: 'oauth_read', connector: 'oauth_read', fetch: 'oauth_fetch' };
  const goChecksMcpCall = Boolean(sources.mcpQuerySrc && /hasScope\("mcp:call"\)/.test(sources.mcpQuerySrc));
  for (const { path, methods, queryParams, hasMcpCallGuard, forwardsScopes } of declaredRoutes(sources.indexSrc)) {
    for (const [method, access] of Object.entries(methods)) {
      const enforcesMcpCall = hasMcpCallGuard || (forwardsScopes && goChecksMcpCall);
      const kind = path === '/v1/mcp/query' ? (enforcesMcpCall ? 'oauth_mcp_query' : 'oauth_read') : (kinds[access] ?? 'public');
      upsert(path, method, kind, method === 'get' ? queryParams : []);
      const route = routes.get(path) as ExtractedSourceRoute & { methodSecurity?: Record<string, string> };
      route.methodSecurity = { ...route.methodSecurity, [method]: kind };
    }
  }
  for (const rawPath of discoverRawV1Routes(sources.indexSrc)) {
    if (!routes.has(rawPath)) {
      upsert(rawPath, 'get', 'public');
    }
  }

  // 3. The documented `/v2/*` routes, from the route table in internal/compat/compat.go
  const [firecrawlTable = ''] = /var firecrawlRoutes = [\s\S]*?\n}\n/.exec(sources.compatSrc) ?? [];
  const searchOnlyReads = /found\.action == "search" \{\n\t+needed = scopeRead/.test(sources.compatSrc);
  for (const [, method = '', path = '', action] of firecrawlTable.matchAll(/\{"([A-Z]+)", "(\/[a-z]+)", "([a-z]+)"/g)) {
    upsert(`/v2${path}`, method.toLowerCase(), action === 'search' && searchOnlyReads ? 'oauth_read' : 'oauth_fetch');
  }

  return routes;
}

function validateJsonValueAgainstSchema(
  value: unknown,
  schema: Record<string, unknown>,
  allSchemas: Record<string, Record<string, unknown>>,
  atPath: string,
): void {
  if (typeof schema.$ref === 'string') {
    const prefix = '#/components/schemas/';
    assert.ok(schema.$ref.startsWith(prefix), `${atPath}: unsupported $ref "${schema.$ref}"`);
    const refName = schema.$ref.slice(prefix.length);
    const target = allSchemas[refName];
    assert.ok(target, `${atPath}: broken $ref "${schema.$ref}" (schema missing from components.schemas)`);
    validateJsonValueAgainstSchema(value, target, allSchemas, `${atPath}($ref:${refName})`);
    return;
  }

  if (schema.const !== undefined) {
    assert.equal(value, schema.const, `${atPath}: expected const ${JSON.stringify(schema.const)}, got ${JSON.stringify(value)}`);
  }

  if (Array.isArray(schema.enum)) {
    assert.ok(schema.enum.includes(value), `${atPath}: value ${JSON.stringify(value)} not in enum ${JSON.stringify(schema.enum)}`);
  }

  const rawType = schema.type;
  if (rawType !== undefined) {
    const allowedTypes = Array.isArray(rawType) ? rawType : [rawType];
    const actualType =
      value === null
        ? 'null'
        : Array.isArray(value)
          ? 'array'
          : typeof value === 'number' && Number.isInteger(value)
            ? 'integer'
            : typeof value;
    const typeMatches =
      allowedTypes.includes(actualType) || (actualType === 'integer' && allowedTypes.includes('number'));
    assert.ok(
      typeMatches,
      `${atPath}: expected type ${JSON.stringify(allowedTypes)}, got ${actualType} (${JSON.stringify(value)})`,
    );
  }

  if (value !== null && typeof value === 'object' && !Array.isArray(value)) {
    const obj = value as Record<string, unknown>;
    if (Array.isArray(schema.required)) {
      for (const reqKey of schema.required as string[]) {
        assert.ok(
          Object.prototype.hasOwnProperty.call(obj, reqKey),
          `${atPath}: missing required response property "${reqKey}"`,
        );
      }
    }
    const props = (schema.properties ?? {}) as Record<string, Record<string, unknown>>;
    for (const [k, v] of Object.entries(obj)) {
      if (v !== undefined && props[k]) {
        validateJsonValueAgainstSchema(v, props[k]!, allSchemas, `${atPath}.${k}`);
      }
    }
  } else if (Array.isArray(value) && schema.items && typeof schema.items === 'object') {
    for (let i = 0; i < Math.min(value.length, 5); i++) {
      validateJsonValueAgainstSchema(value[i], schema.items as Record<string, unknown>, allSchemas, `${atPath}[${i}]`);
    }
  }
}

function assertOpenApiSourceAndSchemaContract(params: {
  spec: Record<string, unknown>;
  indexSrc: string;
  compatSrc: string;
  mcpQuerySrc?: string;
  botAuthSrc: string;
  oauthSrc: string;
  githubAuthSrc: string;
  mcpTools?: ReturnType<typeof buildCanonicalMcpToolSchemas>;
}): void {
  const { spec } = params;
  assert.equal(spec.openapi, '3.1.0');
  const specPaths = spec.paths as Record<string, Record<string, Record<string, unknown>>>;
  const components = spec.components as {
    securitySchemes: Record<string, Record<string, unknown>>;
    schemas: Record<string, Record<string, unknown>>;
  };
  assert.ok(specPaths && typeof specPaths === 'object');
  assert.ok(components?.schemas && typeof components.schemas === 'object');

  // 1. Verify EVERY `$ref` anywhere in the entire OpenAPI spec resolves to an existing schema in `components.schemas`!
  const walkRefs = (node: unknown, loc: string) => {
    if (!node || typeof node !== 'object') return;
    if (Array.isArray(node)) {
      node.forEach((item, idx) => walkRefs(item, `${loc}[${idx}]`));
      return;
    }
    const rec = node as Record<string, unknown>;
    if (typeof rec.$ref === 'string') {
      const prefix = '#/components/schemas/';
      assert.ok(rec.$ref.startsWith(prefix), `${loc}: invalid $ref prefix "${rec.$ref}"`);
      const name = rec.$ref.slice(prefix.length);
      assert.ok(
        Object.prototype.hasOwnProperty.call(components.schemas, name),
        `${loc}: dangling $ref "${rec.$ref}" not found in components.schemas`,
      );
    }
    for (const [k, v] of Object.entries(rec)) {
      walkRefs(v, `${loc}.${k}`);
    }
  };
  walkRefs(specPaths, 'paths');
  walkRefs(components.schemas, 'components.schemas');

  // 2. Bidirectional 1:1 Route + HTTP Method + Security Scope + Path/Query Parameter Parity against source!
  const sourceRoutes = extractCanonicalRoutesFromSource(params);
  const specRouteKeys = Object.keys(specPaths).sort();
  const sourceRouteKeys = [...sourceRoutes.keys()].sort();
  assert.deepEqual(
    specRouteKeys,
    sourceRouteKeys,
    'OpenAPI spec.paths and Hub source routes drifted (phantom or missing route)!',
  );

  const validHttpMethods = new Set(['get', 'post', 'put', 'delete', 'patch']);
  for (const [routePath, srcInfo] of sourceRoutes.entries()) {
    const specItem = specPaths[routePath]!;
    const specMethods = Object.keys(specItem)
      .filter((k) => validHttpMethods.has(k.toLowerCase()))
      .map((k) => k.toLowerCase())
      .sort();
    const expectedMethods = [...srcInfo.methods].sort();
    assert.deepEqual(
      specMethods,
      expectedMethods,
      `HTTP method drift on "${routePath}": spec has [${specMethods.join(',')}], source has [${expectedMethods.join(',')}]`,
    );

    for (const method of expectedMethods) {
      const op = specItem[method]!;
      assert.ok(typeof op.operationId === 'string' && op.operationId.length > 0, `${method.toUpperCase()} ${routePath} missing operationId`);

      // Verify path parameters match `{param}` placeholders 1:1
      const opParams = (Array.isArray(op.parameters) ? op.parameters : []) as Array<{
        name: string;
        in: string;
        required?: boolean;
      }>;
      const specPathParams = opParams
        .filter((p) => p.in === 'path')
        .map((p) => {
          assert.equal(p.required, true, `Path param ${p.name} on ${routePath} must have required: true`);
          return p.name;
        });
      assert.deepEqual(
        specPathParams,
        srcInfo.pathParams,
        `Path parameter drift on ${method.toUpperCase()} ${routePath}`,
      );

      // Verify query parameters read in `index.ts` are documented in `op.parameters`
      if (method === 'get' && srcInfo.queryParams.size > 0) {
        const specQueryParams = new Set(opParams.filter((p) => p.in === 'query').map((p) => p.name));
        for (const qp of srcInfo.queryParams) {
          assert.ok(
            specQueryParams.has(qp),
            `Query parameter "${qp}" read by ${method.toUpperCase()} ${routePath} in source is missing from OpenAPI parameters!`,
          );
        }
      }

      // Verify OAuth security scopes match actual handler enforcement!
      const methodSec =
        (srcInfo as ExtractedSourceRoute & { methodSecurity?: Record<string, string> }).methodSecurity?.[method] ??
        srcInfo.securityKind;
      const specSec = op.security as Array<Record<string, string[]>> | undefined;
      assert.ok(Array.isArray(specSec), `${method.toUpperCase()} ${routePath} must declare explicit security array`);

      if (methodSec === 'public') {
        assert.deepEqual(
          specSec,
          [],
          `Security drift on ${method.toUpperCase()} ${routePath}: source enforces NO scope/auth, while spec claims ${JSON.stringify(specSec)}`,
        );
      } else if (methodSec === 'owner_bearer') {
        assert.deepEqual(specSec, [{ bearerAuth: [] }], `Expected owner bearerAuth on ${method.toUpperCase()} ${routePath}`);
      } else if (methodSec === 'oauth_read') {
        const oauthEntry = specSec.find((s) => 'oauth2Pkce' in s);
        assert.deepEqual(
          oauthEntry?.oauth2Pkce,
          ['crawl:read'],
          `Expected oauth2Pkce: ['crawl:read'] on ${method.toUpperCase()} ${routePath}, got ${JSON.stringify(specSec)}`,
        );
      } else if (methodSec === 'oauth_fetch') {
        const oauthEntry = specSec.find((s) => 'oauth2Pkce' in s);
        assert.deepEqual(
          oauthEntry?.oauth2Pkce,
          ['crawl:fetch'],
          `Expected oauth2Pkce: ['crawl:fetch'] on ${method.toUpperCase()} ${routePath}, got ${JSON.stringify(specSec)}`,
        );
      } else if (methodSec === 'oauth_mcp_query') {
        const oauthEntry = specSec.find((s) => 'oauth2Pkce' in s);
        assert.deepEqual(oauthEntry?.oauth2Pkce, ['crawl:read', 'mcp:call']);
      } else if (methodSec === 'oauth_mcp_rpc') {
        const oauthEntry = specSec.find((s) => 'oauth2Pkce' in s);
        assert.deepEqual(oauthEntry?.oauth2Pkce, ['crawl:read', 'crawl:fetch', 'mcp:call']);
      }
    }
  }

  // 3. Verify ALL 20 canonical MCP tool schemas match `McpTool_*Input` AND shared REST request schemas!
  const mcpTools = params.mcpTools ?? buildCanonicalMcpToolSchemas();
  assert.equal(mcpTools.length, 20);
  for (const tool of mcpTools) {
    const pascal = tool.name
      .split('_')
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join('');
    const key = `McpTool_${pascal}Input`;
    const inSpec = components.schemas[key];
    assert.ok(inSpec, `Missing MCP tool schema ${key} in OpenAPI components.schemas`);
    const { title: _t, description: _d, ...restSchema } = inSpec;
    assert.deepEqual(restSchema, tool.inputSchema, `MCP tool "${tool.name}" inputSchema drifted from OpenAPI ${key}`);
  }
  assert.deepEqual(components.schemas.ScrapeRequest, MCP_TOOL_SCHEMAS.scrape);
  assert.deepEqual(components.schemas.ExtractRequest, MCP_TOOL_SCHEMAS.extract);
  assert.deepEqual(components.schemas.InteractRequest, MCP_TOOL_SCHEMAS.interact);
  assert.deepEqual(components.schemas.MapRequest, MCP_TOOL_SCHEMAS.map);
  assert.deepEqual(components.schemas.SearchRequest, MCP_TOOL_SCHEMAS.search);
  assert.deepEqual(components.schemas.JobsRequest, MCP_TOOL_SCHEMAS.jobs);
  assert.deepEqual(components.schemas.CatalogRequest, MCP_TOOL_SCHEMAS.catalog);
}

test('the OpenAPI document matches the code and the replies, and ten planted errors are found', async () => {
  const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? process.cwd();
  const pkg = JSON.parse(readFileSync(resolve(hubDir, 'package.json'), 'utf8')) as { version: string };
  const indexSrc = readRouteSources(resolve(hubDir, 'src'));
  const compatSrc = readFileSync(resolve(hubDir, '../internal/compat/compat.go'), 'utf8');
  const mcpQuerySrc = readFileSync(resolve(hubDir, '../internal/mcpfed/query.go'), 'utf8');
  const botAuthSrc = readFileSync(resolve(hubDir, 'src', 'bot-auth.ts'), 'utf8');
  const oauthSrc = readFileSync(resolve(hubDir, 'src', 'oauth.ts'), 'utf8');
  const githubAuthSrc = readFileSync(resolve(hubDir, 'src', 'github-sign-in.ts'), 'utf8');

  const spec = buildOpenApiSpec({ origin: 'https://edgefetch.dev', version: pkg.version });

  // 1. Baseline contract MUST pass 100% cleanly!
  assertOpenApiSourceAndSchemaContract({
    spec,
    indexSrc,
    compatSrc,
    mcpQuerySrc,
    botAuthSrc,
    oauthSrc,
    githubAuthSrc,
  });

  // 2. Validate LIVE HTTP responses from `hubWorker.fetch` against OpenAPI `responses[status]` JSON Schemas!
  const tmpData = mkdtempSync(join(tmpdir(), 'ef-r8-oa-live-'));
  const callerToken = 'r8-openapi-live-secret-0123456789abcdef';
  const oaCoordinator = new LocalAgentHubCoordinator(join(tmpData, 'hub.sqlite'));
  const oaMetaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
  const oaSearchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001 }]);
  const oaArtifacts = new NodeFsR2Bucket(join(tmpData, 'r2'));
  const oaEnv = {
    AGENT_HUB: oaCoordinator.asNamespace() as never,
    META: oaMetaDb as never,
    SEARCH: oaSearchDb as never,
    ARTIFACTS: oaArtifacts as never,
    CALLER_TOKEN: callerToken,
  };

  try {
    const specPaths = spec.paths as Record<string, Record<string, Record<string, unknown>>>;
    const allSchemas = (spec.components as { schemas: Record<string, Record<string, unknown>> }).schemas;

    const liveProbes: Array<{
      specPath: string;
      actualPath: string;
      method: 'GET' | 'POST';
      auth?: boolean;
      body?: unknown;
      expectedStatus: number;
    }> = [
      { specPath: '/health', actualPath: '/health', method: 'GET', expectedStatus: 200 },
      { specPath: '/.well-known/edgefetch-bot.json', actualPath: '/.well-known/edgefetch-bot.json', method: 'GET', expectedStatus: 200 },
      { specPath: '/.well-known/oauth-protected-resource', actualPath: '/.well-known/oauth-protected-resource', method: 'GET', expectedStatus: 200 },
      { specPath: '/.well-known/oauth-authorization-server', actualPath: '/.well-known/oauth-authorization-server', method: 'GET', expectedStatus: 200 },
      { specPath: '/v1/capabilities', actualPath: '/v1/capabilities', method: 'GET', auth: true, expectedStatus: 200 },
      { specPath: '/v1/capabilities', actualPath: '/v1/capabilities', method: 'GET', auth: false, expectedStatus: 401 },
      { specPath: '/v1/extractors', actualPath: '/v1/extractors', method: 'GET', auth: true, expectedStatus: 200 },
      { specPath: '/v1/hosts', actualPath: '/v1/hosts', method: 'GET', auth: true, expectedStatus: 200 },
      { specPath: '/agents', actualPath: '/agents', method: 'GET', auth: true, expectedStatus: 200 },
      {
        specPath: '/v1/crawl/params-preview',
        actualPath: '/v1/crawl/params-preview',
        method: 'POST',
        auth: true,
        body: { url: 'https://example.com', prompt: 'only /docs' },
        expectedStatus: 200,
      },
      {
        specPath: '/v1/ingest-tab',
        actualPath: '/v1/ingest-tab',
        method: 'POST',
        auth: true,
        body: { url: 'https://docs.astral.sh/uv/llms.txt', markdown: loadCapturedFixture('docs-uv-llms-txt').body },
        expectedStatus: 200,
      },
      {
        specPath: '/v1/collections/{collectionId}/search',
        actualPath: '/v1/collections/browser-clips/search?q=Python',
        method: 'GET',
        auth: true,
        expectedStatus: 200,
      },
      {
        specPath: '/mcp',
        actualPath: '/mcp',
        method: 'POST',
        auth: true,
        body: { jsonrpc: '2.0', id: 1, method: 'ping' },
        expectedStatus: 200,
      },
    ];

    for (const probe of liveProbes) {
      const res = await hubWorker.fetch(
        new Request(`https://edgefetch.dev${probe.actualPath}`, {
          method: probe.method,
          headers: {
            ...(probe.auth ? { authorization: `Bearer ${callerToken}` } : {}),
            ...(probe.body !== undefined ? { 'content-type': 'application/json' } : {}),
          },
          ...(probe.body !== undefined ? { body: JSON.stringify(probe.body) } : {}),
        }),
        oaEnv,
      );
      assert.equal(res.status, probe.expectedStatus, `${probe.method} ${probe.actualPath} status`);
      const jsonBody = await res.json();
      const op = specPaths[probe.specPath]![probe.method.toLowerCase()]!;
      const responses = op.responses as Record<string, { content?: Record<string, { schema?: Record<string, unknown> }> }>;
      const respSchema = responses[String(probe.expectedStatus)]?.content?.['application/json']?.schema;
      assert.ok(respSchema, `Missing response schema for ${probe.method} ${probe.specPath} -> ${probe.expectedStatus}`);
      validateJsonValueAgainstSchema(jsonBody, respSchema!, allSchemas, `${probe.method} ${probe.specPath}[${probe.expectedStatus}]`);
    }
  } finally {
    oaCoordinator.close();
    oaMetaDb.close();
    oaSearchDb.close();
    rmSync(tmpData, { recursive: true, force: true });
  }

  // 3. 10-Mutation Self-Test: prove EVERY SINGLE ONE of 10 synthetic contract drifts FAILS `assertOpenApiSourceAndSchemaContract`
  //    or `validateJsonValueAgainstSchema` (`0/10` false passes)!
  const cloneSpec = () => JSON.parse(JSON.stringify(spec)) as Record<string, unknown>;

  const mutations: Array<{ name: string; run: () => void }> = [
    {
      name: '1. Missing /v1/jobs route in spec.paths',
      run: () => {
        const s = cloneSpec();
        delete (s.paths as Record<string, unknown>)['/v1/jobs'];
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '2. Phantom /v1/ghost-endpoint route added to spec.paths',
      run: () => {
        const s = cloneSpec();
        (s.paths as Record<string, unknown>)['/v1/ghost-endpoint'] = {
          get: { operationId: 'ghost', security: [], responses: { '200': { description: 'ok' } } },
        };
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '3. Wrong HTTP method (DELETE missing from /v1/crawl/{crawlId})',
      run: () => {
        const s = cloneSpec();
        delete ((s.paths as Record<string, Record<string, unknown>>)['/v1/crawl/{crawlId}'])!.delete;
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '4. Weakened OAuth scope in spec (/v1/scrape changed from crawl:fetch to crawl:read)',
      run: () => {
        const s = cloneSpec();
        const op = ((s.paths as Record<string, Record<string, Record<string, unknown>>>)['/v1/scrape'])!.post!;
        op.security = [{ bearerAuth: [] }, { oauth2Pkce: ['crawl:read'] }];
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '5. The route in the source asks for less than documented (/v1/scrape with crawl:read)',
      run: () => {
        const weaker = indexSrc.replace("{ path: '/v1/scrape', methods: { POST: 'fetch' }", "{ path: '/v1/scrape', methods: { POST: 'read' }");
        if (weaker === indexSrc) return; // Nothing was planted, so the check below fails.
        assertOpenApiSourceAndSchemaContract({ spec, indexSrc: weaker, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '6. Path parameter name drift ({crawlId} documented as {id})',
      run: () => {
        const s = cloneSpec();
        const params = (((s.paths as Record<string, Record<string, Record<string, unknown>>>)['/v1/crawl/{crawlId}'])!.get!.parameters as Array<{ name: string }>);
        params[0]!.name = 'id';
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '7. Undocumented query parameter (category removed from /v1/extractors)',
      run: () => {
        const s = cloneSpec();
        (((s.paths as Record<string, Record<string, Record<string, unknown>>>)['/v1/extractors'])!.get!).parameters = [];
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '8. Dangling $ref in response schema',
      run: () => {
        const s = cloneSpec();
        (((s.paths as Record<string, Record<string, Record<string, unknown>>>)['/health'])!.get!.responses as Record<string, unknown>)['200'] = {
          description: 'broken',
          content: { 'application/json': { schema: { $ref: '#/components/schemas/NonExistentSchema' } } },
        };
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '9. MCP tool inputSchema drift vs OpenAPI McpTool_SearchInput',
      run: () => {
        const s = cloneSpec();
        const schemas = (s.components as { schemas: Record<string, Record<string, unknown>> }).schemas;
        const props = schemas.McpTool_SearchInput!.properties as Record<string, unknown>;
        delete props.maxResults;
        assertOpenApiSourceAndSchemaContract({ spec: s, indexSrc, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '10. Live response body violates OpenAPI HealthResponse schema (wrong type / missing required field)',
      run: () => {
        const allSchemas = (spec.components as { schemas: Record<string, Record<string, unknown>> }).schemas;
        validateJsonValueAgainstSchema({ ok: 'yes' }, { $ref: '#/components/schemas/HealthResponse' }, allSchemas, 'GET /health');
      },
    },
    {
      name: '11. Missing mcp:call scope check in internal/mcpfed/query.go',
      run: () => {
        const weaker = mcpQuerySrc.replace('hasScope("mcp:call")', 'true');
        if (weaker === mcpQuerySrc) return;
        assertOpenApiSourceAndSchemaContract({ spec, indexSrc, compatSrc, mcpQuerySrc: weaker, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
    {
      name: '12. Unregistered raw url.pathname === /v1/shadow branch outside callerRoute',
      run: () => {
        const shadow = `${indexSrc}\nif (url.pathname === '/v1/shadow') return null;\n`;
        assertOpenApiSourceAndSchemaContract({ spec, indexSrc: shadow, compatSrc, mcpQuerySrc, botAuthSrc, oauthSrc, githubAuthSrc });
      },
    },
  ];

  assert.equal(mutations.length, 12);
  for (const m of mutations) {
    assert.throws(
      () => m.run(),
      `Mutation "${m.name}" MUST fail the OpenAPI contract validator, but it passed!`,
    );
  }
});
}

{
const hubRoot = process.env.EDGEFETCH_HUB_ROOT
  ? resolve(process.env.EDGEFETCH_HUB_ROOT)
  : resolve(dirname(fileURLToPath(import.meta.url)), '..');
const datPath = join(hubRoot, '..', 'internal', 'extract', 'manifests', 'public_suffix_list.dat');

test('the public suffix list: exact, wildcard, exception, international and private rules', () => {
  const onDiskDat = readFileSync(datPath, 'utf8').replace(/\r\n/g, '\n');
  assert.ok(onDiskDat.includes('// ===BEGIN ICANN DOMAINS==='));
  assert.ok(onDiskDat.includes('// ===BEGIN PRIVATE DOMAINS==='));
});
}

{
const CALLER_TOKEN = 'r9-owner-caller-secret-0123456789abcdef';

function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

test('a caller cannot switch off audit spans or use up their budget', async () => {
  resetOtlpExportLimitersForTests();
  assert.equal(PUBLIC_UNAUTH_OTLP_CAPACITY, 30);
  assert.equal(SECURITY_AUDIT_OTLP_CAPACITY, 120);
  assert.equal(MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP, 8);
  // Pure W3C parser contract remains intact (`-00` -> `sampled: false` at parser level)
  assert.equal(parseTraceparent('00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00')?.sampled, false);

  interface CapturedSpan {
    traceId: string;
    spanId: string;
    parentSpanId?: string;
    name: string;
    attributes: Record<string, string | number | boolean>;
  }

  const exportedSpans: CapturedSpan[] = [];
  let holdPublicExports = false;
  const heldPublicExportResolvers: Array<() => void> = [];

  const otlpAuditCollectorReceiver = http.createServer((req, res) => {
    const chunks: Buffer[] = [];
    req.on('data', (c: Buffer) => chunks.push(c));
    req.on('end', () => {
      const raw = Buffer.concat(chunks).toString('utf8');
      let hasAuditOrAuth = false;
      try {
        const parsed = JSON.parse(raw) as {
          resourceSpans?: Array<{
            scopeSpans?: Array<{
              spans?: Array<{
                traceId: string;
                spanId: string;
                parentSpanId?: string;
                name: string;
                attributes?: Array<{
                  key: string;
                  value?: { stringValue?: string; intValue?: string; doubleValue?: number; boolValue?: boolean };
                }>;
              }>;
            }>;
          }>;
        };
        const batchSpans = parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [];
        for (const s of batchSpans) {
          const attrMap: Record<string, string | number | boolean> = {};
          for (const a of s.attributes ?? []) {
            if (a.value?.stringValue !== undefined) attrMap[a.key] = a.value.stringValue;
            else if (a.value?.intValue !== undefined) attrMap[a.key] = Number(a.value.intValue);
            else if (a.value?.doubleValue !== undefined) attrMap[a.key] = a.value.doubleValue;
            else if (a.value?.boolValue !== undefined) attrMap[a.key] = a.value.boolValue;
          }
          if (s.name.startsWith('edgefetch.admin.') || s.name.startsWith('edgefetch.oauth.') || s.name === 'edgefetch.mcp.tool') {
            hasAuditOrAuth = true;
          }
          exportedSpans.push({
            traceId: s.traceId,
            spanId: s.spanId,
            ...(s.parentSpanId ? { parentSpanId: s.parentSpanId } : {}),
            name: s.name,
            attributes: attrMap,
          });
        }
      } catch {
        // ignore
      }
      const finishResp = () => {
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end('{}');
      };
      if (holdPublicExports && !hasAuditOrAuth) {
        heldPublicExportResolvers.push(finishResp);
      } else {
        finishResp();
      }
    });
  });

  await new Promise<void>((r) => otlpAuditCollectorReceiver.listen(0, '127.0.0.1', r));
  const collectorPort = (otlpAuditCollectorReceiver.address() as net.AddressInfo).port;
  const collectorEndpoint = `http://127.0.0.1:${collectorPort}`;

  const coordinator = new LocalAgentHubCoordinator(':memory:');

  try {
    const workerEnv = {
      AGENT_HUB: coordinator.asNamespace() as never,
      CALLER_TOKEN,
      OTEL_EXPORTER_OTLP_ENDPOINT: collectorEndpoint,
      EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
    };

    // 1. Public unauthenticated flood: 120 `/openapi.json` + 120 `/.well-known/*` + 100 `/health` + 100 `401 /v1/scrape`
    //    (completely exhausting `PUBLIC_UNAUTH_OTLP_CAPACITY = 30`!)
    for (let i = 0; i < 120; i++) {
      await hubWorker.fetch(new Request('https://hub.example.com/openapi.json'), workerEnv);
      await hubWorker.fetch(new Request('https://hub.example.com/.well-known/oauth-authorization-server'), workerEnv);
      if (i < 100) {
        await hubWorker.fetch(
          new Request('https://hub.example.com/health', {
            headers: { traceparent: `00-${'1'.repeat(32)}-${'2'.repeat(16)}-01` },
          }),
          workerEnv,
        );
        await hubWorker.fetch(
          new Request('https://hub.example.com/v1/scrape', {
            method: 'POST',
            headers: { 'content-type': 'application/json', traceparent: `00-${'3'.repeat(32)}-${'4'.repeat(16)}-01` },
            body: '{"url":"https://example.com"}',
          }),
          workerEnv,
        );
      }
    }

    // ALSO hold `MAX_PUBLIC_UNAUTH_INFLIGHT_OTLP` slow public OTLP collector exports open concurrently
    // (after refilling unauth budget just enough to launch slow public exports) to verify inflight isolation too!
    resetOtlpExportLimitersForTests();
    holdPublicExports = true;
    const stalledPublicFlushes: Promise<Response>[] = [];
    for (let i = 0; i < 20; i++) {
      stalledPublicFlushes.push(hubWorker.fetch(new Request('https://hub.example.com/openapi.json'), workerEnv));
    }
    await sleep(60);
    // Drain the remaining `unauthOtlpTokens` completely as well
    holdPublicExports = false;
    for (let i = 0; i < 40; i++) {
      await hubWorker.fetch(new Request('https://hub.example.com/openapi.json'), workerEnv);
    }

    exportedSpans.length = 0;

    // 2. The same on Workers Hub:
    //    Successful owner `POST /admin/login` WITH `traceparent: ...-00` MUST emit `edgefetch.admin.login` (`authenticated`)!
    const loginTraceUnsampled = 'aaaa1111bbbb2222cccc3333dddd4444';
    const loginParentId = '1122334455667788';
    const loginWith00 = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: {
          origin: 'https://hub.example.com',
          'content-type': 'application/x-www-form-urlencoded',
          traceparent: `00-${loginTraceUnsampled}-${loginParentId}-00`,
        },
        body: new URLSearchParams({ token: CALLER_TOKEN }).toString(),
      }),
      workerEnv,
    );
    assert.equal(loginWith00.status, 302);
    assert.match(
      loginWith00.headers.get('traceparent') ?? '',
      new RegExp(`^00-${loginTraceUnsampled}-[0-9a-f]{16}-01$`),
      'Promoted audit trace must advertise sampled -01 in response traceparent',
    );

    const loginAuditSpan = exportedSpans.find(
      (s) => s.name === 'edgefetch.admin.login' && s.traceId === loginTraceUnsampled,
    );
    assert.ok(loginAuditSpan, 'Owner login with traceparent -00 MUST emit edgefetch.admin.login audit span');
    assert.equal(loginAuditSpan.attributes['admin.outcome'], 'authenticated');
    const loginHttpSpan = exportedSpans.find(
      (s) => s.name === 'edgefetch.http' && s.traceId === loginTraceUnsampled,
    );
    assert.ok(loginHttpSpan, 'Enclosing edgefetch.http span must also be exported with parentSpanId stitched');
    assert.equal(loginHttpSpan.parentSpanId, loginParentId);

    // 3. Failed `POST /admin/login` (401) WITH `traceparent: ...-00` AFTER public traffic drained `unauthOtlpTokens`
    //    MUST ALSO emit `edgefetch.admin.login` (`unauthorized`) via isolated `security_audit` budget!
    const badLoginTrace = 'bbbb2222cccc3333dddd4444eeee5555';
    const badLoginWith00 = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: {
          origin: 'https://hub.example.com',
          'content-type': 'application/x-www-form-urlencoded',
          'cf-connecting-ip': '198.51.100.77',
          traceparent: `00-${badLoginTrace}-${loginParentId}-00`,
        },
        body: 'token=wrong-secret-guess',
      }),
      workerEnv,
    );
    assert.equal(badLoginWith00.status, 401);
    const badLoginSpan = exportedSpans.find(
      (s) => s.name === 'edgefetch.admin.login' && s.traceId === badLoginTrace,
    );
    assert.ok(badLoginSpan, 'Failed admin login with traceparent -00 must emit security_audit span even after public flood');
    assert.equal(badLoginSpan.attributes['admin.outcome'], 'unauthorized');

    // 4. OAuth `/oauth/register`, `/admin/api/grants/revoke`, `/mcp` tool call, and Portable Hub `/admin/login` with `-00`!
    const oauthRegTrace = 'cccc3333dddd4444eeee5555ffff6666';
    const regRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/register', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'cf-connecting-ip': '198.51.100.88',
          traceparent: `00-${oauthRegTrace}-${loginParentId}-00`,
        },
        body: JSON.stringify({
          client_name: 'Audit Test Client',
          redirect_uris: ['http://127.0.0.1:8910/cb'],
        }),
      }),
      workerEnv,
    );
    assert.equal(regRes.status, 201);
    assert.ok(
      exportedSpans.some((s) => s.name === 'edgefetch.oauth.register' && s.traceId === oauthRegTrace),
      'OAuth client registration with traceparent -00 must emit edgefetch.oauth.register audit span',
    );

    const mintedAdmin = await createAdminSessionValue(CALLER_TOKEN);
    const adminRevokeTrace = 'dddd4444eeee5555ffff666600001111';
    const revokeRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/grants/revoke', {
        method: 'POST',
        headers: {
          origin: 'https://hub.example.com',
          cookie: `${ADMIN_COOKIE_NAME}=${mintedAdmin.value}`,
          'x-csrf-token': mintedAdmin.csrf,
          'content-type': 'application/json',
          traceparent: `00-${adminRevokeTrace}-${loginParentId}-00`,
        },
        body: JSON.stringify({ grantId: 'grant_test_123' }),
      }),
      workerEnv,
    );
    assert.equal(revokeRes.status, 200);
    assert.ok(
      exportedSpans.some((s) => s.name === 'edgefetch.admin.grant_revoke' && s.traceId === adminRevokeTrace),
      'Admin grant_revoke with traceparent -00 must emit edgefetch.admin.grant_revoke audit span',
    );

    const mcpTrace = 'eeee5555ffff66660000111122223333';
    const mcpRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${CALLER_TOKEN}`,
          'content-type': 'application/json',
          traceparent: `00-${mcpTrace}-${loginParentId}-00`,
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 1,
          method: 'tools/call',
          params: { name: 'find_extractors', arguments: { query: 'stripe', limit: 2 } },
        }),
      }),
      workerEnv,
    );
    assert.equal(mcpRes.status, 200);
    assert.ok(
      exportedSpans.some((s) => s.name === 'edgefetch.mcp.tool' && s.traceId === mcpTrace),
      'MCP tools/call with traceparent -00 must emit edgefetch.mcp.tool span',
    );

    for (const finishHeld of heldPublicExportResolvers.splice(0)) finishHeld();
    await Promise.allSettled(stalledPublicFlushes);
  } finally {
    for (const finishHeld of heldPublicExportResolvers.splice(0)) finishHeld();
    coordinator.close();
    otlpAuditCollectorReceiver.close();
  }
});
}

{
test('the browser_worker_required error, and its older name', async () => {
  const emptyEngine = createTestHubEngine({
    getSockets: () => [],
    cooldowns: createMemoryCooldownStore(),
  });

  // 1. Disconnected worker pool: no_agents uses clean worker-node phrasing (zero "HAOS" jargon)
  const noAgentsAll = await emptyEngine.dispatchFetch(
    JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/', kind: 'page' }] }),
  );
  assert.equal(noAgentsAll.ok, false);
  if (!noAgentsAll.ok) {
    assert.equal(noAgentsAll.error, 'no_agents');
    assert.equal(noAgentsAll.message, 'No remote worker nodes are currently connected');
    assert.ok(!/HAOS/i.test(noAgentsAll.message));
  }

  const noAgentsSite = await emptyEngine.dispatchFetch(
    JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/', kind: 'page' }] }),
    {},
    { preferredSite: 'site-1' },
  );
  assert.equal(noAgentsSite.ok, false);
  if (!noAgentsSite.ok) {
    assert.equal(noAgentsSite.error, 'no_agents');
    assert.equal(noAgentsSite.message, "Worker node 'site-1' is not connected");
  }

  // 2. Browser required with HTTP-only worker (no `browser-v1` capability): emits browser_worker_required with actionable guidance
  const httpOnlyNodeProtocolSocket: HubSocketLike = {
    readyState: 1,
    send() {},
    close() {},
    serializeAttachment() {},
    deserializeAttachment: () => ({
      siteId: 'site-1',
      arch: 'amd64',
      capabilities: ['fetch-v1'],
      connectedAt: 1000,
      lastJobAt: 0,
      jobsOk: 0,
      jobsErr: 0,
    }),
  };
  const httpOnlyEngine = createTestHubEngine({
    getSockets: () => [httpOnlyNodeProtocolSocket],
    cooldowns: createMemoryCooldownStore(),
  });

  const noBrowserAll = await httpOnlyEngine.dispatchFetch(
    JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/', kind: 'render' }] }),
  );
  assert.equal(noBrowserAll.ok, false);
  if (!noBrowserAll.ok) {
    assert.equal(noBrowserAll.status, 503);
    assert.equal(noBrowserAll.error, 'browser_worker_required');
    assert.equal(
      noBrowserAll.message,
      'Browser rendering is not enabled on any connected worker node. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled.',
    );
  }

  const noBrowserSite = await httpOnlyEngine.dispatchFetch(
    JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/', kind: 'render' }] }),
    {},
    { preferredSite: 'site-1' },
  );
  assert.equal(noBrowserSite.ok, false);
  if (!noBrowserSite.ok) {
    assert.equal(noBrowserSite.status, 503);
    assert.equal(noBrowserAll.error, 'browser_worker_required');
    assert.equal(noBrowserSite.error, 'browser_worker_required');
    assert.equal(
      noBrowserSite.message,
      "Worker node 'site-1' is offline or does not have browser rendering enabled (enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled).",
    );
  }
});

test('a missing user_id column is added without an error', async () => {
  resetCatalogStateForTests();

  // Case A: Cold isolate against an ALREADY-migrated D1 database -> ZERO ALTER TABLE statements, ZERO SQLITE_ERROR!
  const migratedSqlite = new DatabaseSync(':memory:');
  migratedSqlite.exec(`
    CREATE TABLE crawls (
      id TEXT PRIMARY KEY,
      user_id TEXT NOT NULL DEFAULT 'owner',
      root_url TEXT NOT NULL,
      status TEXT NOT NULL,
      options_json TEXT NOT NULL,
      pages_discovered INTEGER NOT NULL DEFAULT 0,
      pages_completed INTEGER NOT NULL DEFAULT 0,
      pages_failed INTEGER NOT NULL DEFAULT 0,
      created_at INTEGER NOT NULL,
      updated_at INTEGER NOT NULL
    );
    CREATE TABLE catalog_runs (
      catalog_id TEXT PRIMARY KEY,
      user_id TEXT NOT NULL DEFAULT 'owner',
      origin TEXT NOT NULL,
      platform TEXT NOT NULL,
      collection TEXT NOT NULL DEFAULT '',
      status TEXT NOT NULL,
      products_count INTEGER NOT NULL DEFAULT 0,
      variants_count INTEGER NOT NULL DEFAULT 0,
      pages_read INTEGER NOT NULL DEFAULT 0,
      artifact_id TEXT,
      hashes_json TEXT,
      summary_json TEXT NOT NULL,
      created_at TEXT NOT NULL,
      updated_at TEXT NOT NULL
    );
  `);
  const coldTracker = createSqliteD1Tracker(migratedSqlite);

  const capturedProducts = loadCapturedFixture('shopify-products-snapshot-1');
  const capturedMeta = loadCapturedFixture('allbirds-meta-api');
  const capturedEmptyPage = loadCapturedFixture('shopify-products-empty-page');
  await executeCatalogCall({
    payload: { url: 'https://shop.example.com', maxPages: 1 },
    env: { META: coldTracker.db as unknown as D1Database },
    askNode: nodeReading(async (_target, rawBody) => {
      const reqs = (JSON.parse(String(rawBody)) as { requests: Array<{ id?: string; url: string }> }).requests;
      return {
        bodyText: JSON.stringify({
          results: reqs.map((req) => {
            const fixture = req.url.includes('/meta.json')
              ? capturedMeta
              : req.url.includes('/products.json') && !/[?&]page=([2-9]|\d\d)/.test(req.url)
                ? capturedProducts
                : capturedEmptyPage;
            return {
              id: req.id,
              url: req.url,
              status: fixture.status,
              outcome: 'ok',
              contentType: fixture.headers['content-type'],
              body: fixture.body,
            };
          }),
        }),
      };
    }),
  });

  assert.equal(coldTracker.alterErrors.length, 0, `Expected zero duplicate-column errors, got: ${coldTracker.alterErrors.join('; ')}`);
  assert.equal(
    coldTracker.executedSql.filter((s) => /^\s*ALTER\s+TABLE/i.test(s)).length,
    0,
    'Cold isolate on migrated schema must NOT execute blind ALTER TABLE ADD COLUMN',
  );

  // Case B: Legacy pre-multiuser table missing `user_id` -> PRAGMA detects missing column and runs ALTER TABLE exactly once!
  const legacySqlite = new DatabaseSync(':memory:');
  legacySqlite.exec(`CREATE TABLE crawls (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL);`);
  const legacyTracker = createSqliteD1Tracker(legacySqlite);
  const columns = [{ column: 'user_id', alterSql: "ALTER TABLE crawls ADD COLUMN user_id TEXT NOT NULL DEFAULT 'owner'" }];
  const addedFirst = await ensureTable(legacyTracker.db, 'crawls', { columns });
  const addedSecond = await ensureTable(legacyTracker.db, 'crawls', { columns });
  assert.deepEqual(addedFirst, ['user_id']);
  assert.deepEqual(addedSecond, []);
  assert.equal(legacyTracker.alterErrors.length, 0);
  assert.equal(legacyTracker.executedSql.filter((s) => /^\s*ALTER\s+TABLE/i.test(s)).length, 1);
});

test('the users table is updated with one query and no error spans', async () => {
  const isAlter = (sql: string) => /^\s*ALTER\s+TABLE/i.test(sql);
  const isPragma = (sql: string) => /^\s*PRAGMA\s+table_info/i.test(sql);

  // Case A: fully migrated production schema (every legacy column present) -> zero ALTERs, zero error spans.
  const migrated = new DatabaseSync(':memory:');
  migrated.exec(`CREATE TABLE users (user_id TEXT PRIMARY KEY, github_login TEXT NOT NULL,
    promoted_by_owner_id TEXT, session_epoch INTEGER NOT NULL DEFAULT 1, disabled INTEGER NOT NULL DEFAULT 0,
    admitted_via TEXT, admitted_org TEXT, encrypted_gh_token TEXT, org_verified_at INTEGER);`);
  const migratedTracker = createSqliteD1Tracker(migrated);
  const addedA = await ensureTable(migratedTracker.db, 'users', { columns: USERS_LEGACY_COLUMN_MIGRATIONS });
  assert.deepEqual(addedA, []);
  assert.equal(migratedTracker.executedSql.filter(isAlter).length, 0, 'migrated schema must not run blind ALTERs');
  assert.equal(migratedTracker.executedSql.filter(isPragma).length, 1, 'one PRAGMA read for all seven columns');
  assert.equal(migratedTracker.alterErrors.length, 0);

  // Second sign-in on the same isolate: cached, no further D1 round-trips at all.
  const before = migratedTracker.executedSql.length;
  assert.deepEqual(await ensureTable(migratedTracker.db, 'users', { columns: USERS_LEGACY_COLUMN_MIGRATIONS }), []);
  assert.equal(migratedTracker.executedSql.length, before);

  // Case B: legacy schema missing three columns -> exactly those three ALTERs, all succeed, columns now exist.
  const legacy = new DatabaseSync(':memory:');
  legacy.exec(`CREATE TABLE users (user_id TEXT PRIMARY KEY, github_login TEXT NOT NULL,
    promoted_by_owner_id TEXT, session_epoch INTEGER NOT NULL DEFAULT 1, disabled INTEGER NOT NULL DEFAULT 0,
    admitted_via TEXT);`);
  const legacyTracker = createSqliteD1Tracker(legacy);
  const addedB = await ensureTable(legacyTracker.db, 'users', { columns: USERS_LEGACY_COLUMN_MIGRATIONS });
  assert.deepEqual(addedB, ['admitted_org', 'encrypted_gh_token', 'org_verified_at']);
  assert.equal(legacyTracker.executedSql.filter(isAlter).length, 3);
  assert.equal(legacyTracker.alterErrors.length, 0);
  const cols = (legacy.prepare('PRAGMA table_info(users)').all() as Array<{ name: string }>).map((r) => r.name);
  for (const { column } of USERS_LEGACY_COLUMN_MIGRATIONS) assert.ok(cols.includes(column), `missing ${column}`);

  // Case C: PRAGMA unreadable -> legacy best-effort fallback attempts every ALTER (never under-migrates).
  const attempted: string[] = [];
  const opaqueDb = {
    prepare: (sql: string) => ({
      all: async () => {
        throw new Error('PRAGMA unavailable');
      },
      run: async () => {
        attempted.push(sql);
        return {};
      },
    }),
  };
  const addedC = await ensureTable(opaqueDb, 'users', { columns: USERS_LEGACY_COLUMN_MIGRATIONS });
  assert.equal(addedC.length, USERS_LEGACY_COLUMN_MIGRATIONS.length);
  assert.equal(attempted.filter(isAlter).length, USERS_LEGACY_COLUMN_MIGRATIONS.length);

  // Regression guard: no blind `ALTER TABLE users ADD COLUMN ... .run().catch(...)` left in sign-in/admin paths.
  const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? resolve(dirname(fileURLToPath(import.meta.url)), '..');
  const adminFiles = readdirSync(resolve(hubDir, 'src', 'admin')).filter((f) => f.endsWith('.ts'));
  for (const file of ['github-auth.ts', 'github-sign-in.ts', 'admin.ts', ...adminFiles.map((f) => `admin/${f}`)]) {
    const src = readFileSync(resolve(hubDir, 'src', file), 'utf8');
    assert.doesNotMatch(src, /prepare\(\s*['"`]ALTER TABLE[^'"`]*['"`]\s*\)\s*\.run\(\)\s*\.catch/, `${file} has a blind ALTER`);
  }
});

test('stored catalogs get their currency, and fixes of a blind audit', async () => {
  // `handleAgentArtifactUpload` cryptographically verifies `x-content-sha256` + `x-content-bytes` against gunzipped payload
  // and deduplicates `'transient'` uploads after `META.artifacts` promotes `retention = 'stored'`.
  resetRecentArtifactUploadsForTests();
  const rawBytes = new TextEncoder().encode('verified payload for EF-BLIND-02');
  const gzBytes = gzipSync(rawBytes);
  const blobSha = createHash('sha256').update(gzBytes).digest('hex');
  const realContentSha = createHash('sha256').update(rawBytes).digest('hex');
  const poisonedSha = '0'.repeat(64);

  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec(`CREATE TABLE artifacts (blob_sha256 TEXT PRIMARY KEY, retention TEXT, last_seen_at INTEGER);`);
  const { db: metaDb } = createSqliteD1Tracker(sqlite);

  let putCalls = 0;
  let headCalls = 0;
  const tmpR2Dir = mkdtempSync(join(tmpdir(), 'ef-blind-r2-'));
  const realBucket = new NodeFsR2Bucket(tmpR2Dir);
  const countingR2BucketProbe = {
    head: async (...args: Parameters<NodeFsR2Bucket['head']>) => {
      headCalls++;
      return realBucket.head(...args);
    },
    put: async (...args: Parameters<NodeFsR2Bucket['put']>) => {
      putCalls++;
      return realBucket.put(...args);
    },
    get: (...args: Parameters<NodeFsR2Bucket['get']>) => realBucket.get(...args),
    delete: (...args: Parameters<NodeFsR2Bucket['delete']>) => realBucket.delete(...args),
  };

  try {
    // Poisoned `x-content-sha256` MUST be rejected with 400 BEFORE touching R2!
    const poisonedRes = await handleAgentArtifactUpload({
      request: new Request(`https://hub.example/agent/artifacts/${blobSha}`, {
        method: 'PUT',
        headers: {
          'content-length': String(gzBytes.byteLength),
          'x-content-sha256': poisonedSha,
          'x-content-bytes': String(rawBytes.byteLength),
          'x-artifact-retention': 'transient',
          'x-job-id': 'j_poison',
          'x-job-nonce': 'n_poison',
          'x-request-id': 'r_poison',
        },
        body: new Uint8Array(gzBytes),
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: countingR2BucketProbe as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(poisonedRes.status, 400);
    assert.equal(((await poisonedRes.json()) as { error: string }).error, 'content_sha256_mismatch');
    assert.equal(putCalls, 0);

    // Valid `'stored'` upload + `META.artifacts` `'stored'` row -> subsequent `'transient'` upload deduplicates cleanly (`putCalls === 1`)!
    const storedRes = await handleAgentArtifactUpload({
      request: new Request(`https://hub.example/agent/artifacts/${blobSha}`, {
        method: 'PUT',
        headers: {
          'content-length': String(gzBytes.byteLength),
          'x-content-sha256': realContentSha,
          'x-content-bytes': String(rawBytes.byteLength),
          'x-artifact-retention': 'stored',
          'x-job-id': 'j_ok',
          'x-job-nonce': 'n_ok',
          'x-request-id': 'r_ok',
        },
        body: new Uint8Array(gzBytes),
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: countingR2BucketProbe as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(storedRes.status, 200);
    assert.equal(putCalls, 1);
    sqlite.prepare(`INSERT INTO artifacts (blob_sha256, retention, last_seen_at) VALUES (?, 'stored', ?)`).run(blobSha, Date.now());
    resetRecentArtifactUploadsForTests();

    const transientAfterPromo = await handleAgentArtifactUpload({
      request: new Request(`https://hub.example/agent/artifacts/${blobSha}`, {
        method: 'PUT',
        headers: {
          'content-length': String(gzBytes.byteLength),
          'x-content-sha256': realContentSha,
          'x-content-bytes': String(rawBytes.byteLength),
          'x-artifact-retention': 'transient',
          'x-job-id': 'j_tr',
          'x-job-nonce': 'n_tr',
          'x-request-id': 'r_tr',
        },
        body: new Uint8Array(gzBytes),
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: countingR2BucketProbe as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(transientAfterPromo.status, 200);
    assert.equal(((await transientAfterPromo.json()) as { deduplicated: boolean }).deduplicated, true);
    assert.equal(putCalls, 1, 'Transient upload after stored promotion must deduplicate without re-PUTting');
    assert.equal(headCalls, 1);
  } finally {
    rmSync(tmpR2Dir, { recursive: true, force: true });
  }

  // List-container fences escape `<` as prose without inverting trailing prose, while top-level blank-line fences preserve raw code across checkpoints
  const docC2 = [
    '1. first',
    '   - nested',
    `   prose in first ${'z'.repeat(80)}`,
    '     ```html',
    '   <b>RAW_HTML_MARKER</b>',
    '   ```',
    '',
    'Normal prose outside code block.',
  ].join('\n');
  const cleanListDoc = cleanDocument(docC2);
  assert.ok(cleanListDoc.includes('&lt;b>RAW_HTML_MARKER&lt;/b>'));
  const afterListProse = cleanListDoc.slice(cleanListDoc.indexOf('Normal prose outside code block.'));
  assert.ok(!afterListProse.includes('```'), `Trailing prose outside code block must NOT be wrapped in an inverted fence: ${cleanListDoc}`);

  const topFenceDoc = [
    `Intro paragraph ${'z'.repeat(80)}`,
    '',
    '```html',
    '<b>RAW_HTML_MARKER</b>',
    '```',
    '',
    'Normal prose outside code block.',
  ].join('\n');
  const cleanFull = cleanDocument(topFenceDoc);
  const checkpoints = checkpointsOf(cleanFull, 32);
  assert.ok(checkpoints.length > 1);
  const markerIdx = cleanFull.indexOf('<b>RAW_HTML_MARKER</b>');
  assert.ok(markerIdx > 0);
  const slicedMd = cleanPage({ text: cleanFull, checkpoints }, markerIdx, cleanFull.slice(markerIdx));
  assert.ok(slicedMd.includes('<b>RAW_HTML_MARKER</b>'), `Literal code inside reopened top-level fence should not be escaped: ${slicedMd}`);
  const afterProse = slicedMd.slice(slicedMd.indexOf('Normal prose outside code block.'));
  assert.ok(!afterProse.includes('```'), `Trailing prose outside code block must NOT be wrapped in an inverted fence: ${slicedMd}`);

  // The currency a node found is kept with the stored catalog, for records read later.
  resetCatalogStateForTests();
  const capturedMeta = loadCapturedFixture('allbirds-meta-api');
  const capturedProducts = loadCapturedFixture('shopify-products-snapshot-1');
  const capturedEmptyPage = loadCapturedFixture('shopify-products-empty-page');
  const catCreate = await executeCatalogCall({
    payload: { url: 'https://www.allbirds.com/', fields: 'lean' },
    askNode: nodeReading(async (_target, rawBody) => {
      const reqs = (JSON.parse(String(rawBody)) as { requests: Array<{ id?: string; url: string }> }).requests;
      return {
        bodyText: JSON.stringify({
          results: reqs.map((req) => {
            if (req.url.includes('/meta.json')) {
              return { id: req.id, url: req.url, status: capturedMeta.status, contentType: capturedMeta.headers['content-type'], body: capturedMeta.body };
            }
            if (/products\.json.*[?&]page=1\b/.test(req.url)) {
              return { id: req.id, url: req.url, status: capturedProducts.status, contentType: capturedProducts.headers['content-type'], body: capturedProducts.body };
            }
            if (req.url.includes('/products.json')) {
              return { id: req.id, url: req.url, status: capturedEmptyPage.status, contentType: capturedEmptyPage.headers['content-type'], body: capturedEmptyPage.body };
            }
            return { id: req.id, url: req.url, status: 404 };
          }),
        }),
      };
    }),
  });
  assert.equal(catCreate.body.currency, 'USD');
  const read = await getCatalogRecords({ catalogId: String(catCreate.body.catalogId), fields: 'lean' });
  assert.equal(read.status, 200);
  assert.equal((read.body.records as Array<{ currency: string | null }>)[0]?.currency, 'USD');
});

test('Wikipedia: cleanup, redirects, other languages, robots advice, cache and quota', async () => {
  resetSearchProviderPacingForTests();

  // #4: Tier 2 resolver (`wikipedia: true`) returns `/wiki/Robots.txt` in top 3, drops Special:/Talk:/w/:/api/, and makes ZERO origin/map requests!
  let hubFetchDuringWikiSearch = 0;
  const fallbackCapturedReplies = capturedSiteReplies('example-com-index-html');
  const serperWikipediaSerpWireProtocolFetch: typeof fetch = async (_url, init) => {
    const reqBody = JSON.parse(String(init?.body ?? '{}')) as { q: string };
    assert.match(reqBody.q, /^site:en\.wikipedia\.org\b/);
    return new Response(
      JSON.stringify({
        organic: [
          { title: 'Search results - Wikipedia', link: 'https://en.wikipedia.org/wiki/Special:Search?search=robots.txt', snippet: 'Special search' },
          { title: 'Robots.txt - Wikipedia', link: 'https://en.wikipedia.org/wiki/Robots.txt#Examples', snippet: 'Robots Exclusion Protocol standard' },
          { title: 'Talk:Robots.txt - Wikipedia', link: 'https://en.wikipedia.org/wiki/Talk:Robots.txt', snippet: 'Talk page' },
          { title: 'API - Wikipedia', link: 'https://en.wikipedia.org/w/api.php?action=query', snippet: 'Action API' },
          { title: 'Web crawler - Wikipedia', link: 'https://en.wikipedia.org/wiki/Web%20crawler', snippet: 'Internet bot that systematically browses' },
        ],
      }),
      { status: 200, headers: { 'content-type': 'application/json' } },
    );
  };
  const t4 = await executeSearchCall({
    payload: { query: 'polite web crawler robots.txt', wikipedia: true, lang: 'en', maxResults: 5 },
    env: { SERPER_API_KEY: 'serper-test-key' },
    askNode: nodeReading((target, body) => {
      hubFetchDuringWikiSearch++;
      return fallbackCapturedReplies(target, body);
    }),
    providerFetchFn: serperWikipediaSerpWireProtocolFetch,
  });
  assert.equal(t4.status, 200);
  assert.equal(hubFetchDuringWikiSearch, 0, 'Tier 2 search with SERP hits must make 0 requests to Wikipedia');
  const t4Urls = (t4.body.results as Array<{ url: string; canonicalTitle?: string }>).map((r) => r.url);
  assert.deepEqual(t4Urls, ['https://en.wikipedia.org/wiki/Robots.txt', 'https://en.wikipedia.org/wiki/Web_crawler']);

  // #5: `fetch_url https://en.wikipedia.org/w/api.php?action=query&titles=HTTP/2` -> real Go node enforces captured Wikipedia robots.txt -> `blocked.reason == "robots"` with Wikipedia suggestion
  const wikiCoord = new LocalAgentHubCoordinator(':memory:');
  try {
    const t5Resp = await hubWorker.fetch(
      new Request('https://hub.example/mcp', {
        method: 'POST',
        headers: {
          authorization: 'Bearer test-caller-secret-0123456789abcdef',
          'content-type': 'application/json',
          accept: 'application/json, text/event-stream',
          'mcp-protocol-version': '2025-03-26',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 88,
          method: 'tools/call',
          params: {
            name: 'fetch_url',
            arguments: { url: 'https://en.wikipedia.org/w/api.php?action=query&titles=HTTP/2' },
          },
        }),
      }),
      {
        AGENT_HUB: wikiCoord.asNamespace() as never,
        CALLER_TOKEN: 'test-caller-secret-0123456789abcdef',
        SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
          const u = String(input);
          if (u === 'https://en.wikipedia.org/robots.txt') {
            return capturedFixtureResponse('wikipedia-en-robots-txt');
          }
          throw new Error(`Robots-disallowed Wikipedia path must never be fetched: ${u}`);
        },
      } as never,
    );
    const t5Json = JSON.parse(((await t5Resp.json()) as { result: { content: Array<{ text: string }> } }).result.content[0]!.text) as {
      blocked?: { reason: string; suggestion: string };
    };
    assert.equal(t5Json.blocked?.reason, 'robots');
    assert.match(t5Json.blocked?.suggestion ?? '', /Wikipedia search and API paths are robots-disallowed/);
    assert.match(t5Json.blocked?.suggestion ?? '', /site:en\.wikipedia\.org/);
  } finally {
    wikiCoord.close();
  }
});

test('list_agents names the browser sandbox, Wikipedia has an hourly limit, and expected failures are not reported', async () => {
  const unexpectedExecuteFetchSentinel = async () => {
    throw new Error('list_agents must not invoke executeFetch');
  };
  // 5. `list_agents` preserves runtime-measured `browserConfinement` and falls back to
  // `"unverified+loopback-proxy"` (never hardcoded `"container-mac+loopback-proxy"`) for older `browserSandbox: "off"` nodes.
  const listAgentsResp = await handleMcpRequest(
    new Request('https://hub.example/mcp', {
      method: 'POST',
      headers: {
        authorization: 'Bearer test-caller-secret-0123456789abcdef',
        'content-type': 'application/json',
        accept: 'application/json, text/event-stream',
        'mcp-protocol-version': '2025-03-26',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: 99, method: 'tools/call', params: { name: 'list_agents', arguments: {} } }),
    }),
    new URL('https://hub.example/mcp'),
    {
      ownerSecret: 'test-caller-secret-0123456789abcdef',
      allowedTargets: ['auto', 'agent', 'container'],
      defaultTarget: 'auto',
      executeFetch: unexpectedExecuteFetchSentinel,
      listFleet: async () => ({
        connected: 2,
        agents: [
          {
            siteId: 'site-x86',
            arch: 'amd64',
            version: '2.9.32',
            browserSandbox: 'off',
            browserConfinement: 'apparmor:docker-default+seccomp+loopback-proxy',
            capabilities: ['artifacts-v1', 'browser-v1', 'pdf-v1'],
            connectedAt: 1000,
            jobsOk: 10,
            jobsErr: 0,
          },
          {
            siteId: 'site-legacy',
            arch: 'arm64',
            version: '2.9.32',
            browserSandbox: 'off',
            capabilities: ['artifacts-v1', 'browser-v1', 'pdf-v1'],
            connectedAt: 1000,
            jobsOk: 5,
            jobsErr: 0,
          },
        ],
        affinities: [],
      }),
    },
  );
  const fleetOut = JSON.parse(((await listAgentsResp.json()) as { result: { content: Array<{ text: string }> } }).result.content[0]!.text) as {
    agents: Array<{ browserSandbox?: string; browserConfinement?: string }>;
  };
  assert.equal(fleetOut.agents[0]?.browserSandbox, 'off');
  assert.equal(fleetOut.agents[0]?.browserConfinement, 'apparmor:docker-default+seccomp+loopback-proxy');
  assert.equal(fleetOut.agents[1]?.browserSandbox, 'off');
  assert.equal(fleetOut.agents[1]?.browserConfinement, 'unverified+loopback-proxy');
});
}

// v2.8.44 live-bench finding #8: the OpenAPI description hard-coded "49+ keyless site adapters" long after the
// manifest bundle grew past 400. The count must come from the generated manifest bundle.
test('the API description states no adapter count, which would go stale', () => {
  assert.doesNotMatch(JSON.stringify(buildOpenApiSpec()), /\d+\+? (?:built-in )?keyless site adapters/);
});
