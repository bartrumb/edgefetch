import { nodeReading } from './helpers/ask-node';
import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import meta0001 from '../migrations/meta/0001_tracking.sql';
import type { TestBrowser } from './helpers/test-browser';
import worker from './helpers/worker-with-node';
import { buildOpenApiSpec } from '../src/openapi';
import { MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';
import { NodeFsR2Bucket, NodeSqliteD1Database, LocalAgentHubCoordinator } from './stubs/cf-storage-mocks';
import {
  EASYPRIVACY_SOURCE_URL,
  EASYPRIVACY_LICENCE_URL,
  refreshHubTrackerList,
  loadStoredTrackerList,
  buildTrackerListWsFrames,
  type StoredTrackerList,
} from '../src/tracker-list';
import type { HubSocketLike } from '../src/agent-hub';
import { base64ToBytes, gunzip, gzip, sha256Hex } from '../src/bytes';
import { replyEvents } from '../src/activity-log';
import { bypassedHosts } from '../src/robots-bypass';
import { recordBypass } from '../src/routes/hub-fetch-reply';

import { executeCatalogCall, getCatalogRecords, resetCatalogStateForTests } from '../src/catalog';
import { createTestHubEngine } from './support/stores.ts';

const OWNER_TOKEN = 'ef_owner_tracker_test_secret_token_0123456789';
const AGENT_TOKEN = 'ef_agent_tracker_test_secret_token_0123456789';

/** The hosts that a node would get. */
async function hostsOf(list: StoredTrackerList): Promise<Set<string>> {
  return new Set((await new Response(gunzip(base64ToBytes(list.hostsGzipB64))).text()).split('\n'));
}

/**
 * Generates a deterministic offline EasyPrivacy fixture (>= 200 KB and >= 5,000 plain `||host^` rules by default)
 * with realistic ignored syntax (paths, `$` options, `@@` exceptions, wildcards, cosmetic rules, IP literals, dotless hosts).
 */
function buildEasyPrivacyFixture(opts: {
  version?: string;
  lastModified?: string;
  titleLine?: string;
  includeVersionLine?: boolean;
  hostCount?: number;
  extraHosts?: string[];
  padCommentBytes?: number;
} = {}): string {
  const {
    version = '2026112401',
    lastModified = '24 Nov 2026 04:00 UTC',
    titleLine = '! Title: EasyPrivacy',
    includeVersionLine = true,
    hostCount = 6_500,
    extraHosts = [],
    padCommentBytes = 120_000,
  } = opts;

  const lines: string[] = ['[Adblock Plus 2.0]'];
  if (titleLine) lines.push(titleLine);
  if (includeVersionLine) lines.push(`! Version: ${version}`);
  if (lastModified) lines.push(`! Last modified: ${lastModified}`);
  lines.push('! Expires: 4 days (update frequency)');
  lines.push('! Homepage: https://easylist.to/');
  lines.push(`! Licence: ${EASYPRIVACY_LICENCE_URL}`);

  // Ignored syntax lines that MUST be skipped by the strict `^\|\|[a-z0-9.-]+\^$` parser:
  lines.push('||tracker-with-path.example.com/collect.js^');
  lines.push('||tracker-with-opt.example.com^$third-party,script');
  lines.push('@@||exception-host.example.com^');
  lines.push('||wildcard-*.example.com^');
  lines.push('example.com##.ad-beacon');
  lines.push('/collect?tid=*');
  lines.push('||198.51.100.42^');
  lines.push('||127.0.0.1^');
  lines.push('||localhost^');
  lines.push('||dotlesshost^');
  lines.push('||-badlabel.example.com^');
  lines.push('||badlabel-.example.com^');
  lines.push('||com^');
  lines.push('||co.uk^');
  lines.push('||github.io^');

  for (let i = 0; i < hostCount; i++) {
    lines.push(`||trk-${String(i).padStart(5, '0')}.analytics-fixture.net^`);
  }
  lines.push('||TrailingDot.Tracker-Fixture.org.^');
  for (const h of extraHosts) {
    lines.push(`||${h}^`);
  }

  let body = lines.join('\n') + '\n';
  if (body.length < padCommentBytes + 220_000) {
    const needed = 230_000 - body.length;
    if (needed > 0) {
      const chunk = '! ' + 'x'.repeat(96) + '\n';
      body += chunk.repeat(Math.ceil(needed / chunk.length));
    }
  }
  return body;
}

test('Valid EasyPrivacy fixture loads + 304 ETag no-op + 6h poll guard; invalid fixtures rejected keeping previous list', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'ef-tracker-acc12-'));
  try {
    const bucket = new NodeFsR2Bucket(join(tmp, 'r2'));
    let fetchCalls = 0;
    let lastReqHeaders: Headers | null = null;
    let responder: (req: Request) => Response | Promise<Response> = () =>
      new Response('unexpected', { status: 500 });

    const fetchStub: typeof fetch = async (input, init) => {
      fetchCalls++;
      const req = input instanceof Request ? input : new Request(String(input), init);
      lastReqHeaders = new Headers(req.headers);
      return responder(req);
    };

    // --- With NO previous good list, every invalid fixture is rejected and blocking stays off ---
    const invalidFixtures: Array<{ name: string; makeResponse: () => Response }> = [
      {
        name: 'HTML instead of text/plain',
        makeResponse: () =>
          new Response('<!doctype html><html><body>Captive Portal</body></html>'.repeat(5_000), {
            status: 200,
            headers: { 'content-type': 'text/html; charset=utf-8' },
          }),
      },
      {
        name: 'Truncated (< 200 KB and < 5,000 hosts)',
        makeResponse: () =>
          new Response(
            '[Adblock Plus 2.0]\n! Title: EasyPrivacy\n! Version: 2026112400\n||tiny.tracker.net^\n',
            { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } },
          ),
      },
      {
        name: 'Oversized (> 10 MB)',
        makeResponse: () =>
          new Response(
            '[Adblock Plus 2.0]\n! Title: EasyPrivacy\n! Version: 2026112400\n' + 'x'.repeat(10 * 1024 * 1024 + 4096),
            { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } },
          ),
      },
      {
        name: 'Missing ! Title: EasyPrivacy header',
        makeResponse: () =>
          new Response(
            buildEasyPrivacyFixture({ titleLine: '! Title: WrongList', version: '2026112400' }),
            { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } },
          ),
      },
      {
        name: 'Missing ! Version: header',
        makeResponse: () =>
          new Response(
            buildEasyPrivacyFixture({ includeVersionLine: false }),
            { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } },
          ),
      },
    ];

    let virtualNow = 1_760_000_000_000;
    for (const inv of invalidFixtures) {
      responder = inv.makeResponse;
      const res = await refreshHubTrackerList({
        bucket,
        fetchFn: fetchStub,
        now: virtualNow,
      });
      assert.equal(res.updated, false, `Expected invalid fixture (${inv.name}) to be rejected`);
      assert.equal(res.current, null, `With no previous list, active list must stay null after ${inv.name}`);
      const storedNull = await loadStoredTrackerList(bucket);
      assert.equal(storedNull, null);
      // Advance virtual clock by > 6h so the 6-hour retry guard allows the next fixture test
      virtualNow += 6 * 60 * 60_000 + 1_000;
    }

    // --- Valid fixture loads; hostCount and version are recorded; 304 ETag makes no state change ---
    const validBodyV1 = buildEasyPrivacyFixture({
      version: '2026112401',
      lastModified: '24 Nov 2026 04:00 UTC',
      hostCount: 6_500,
    });
    assert.ok(Buffer.byteLength(validBodyV1, 'utf8') >= 200 * 1024);

    responder = () =>
      new Response(validBodyV1, {
        status: 200,
        headers: {
          'content-type': 'text/plain; charset=utf-8',
          etag: '"ep-v1-etag"',
          'last-modified': 'Tue, 24 Nov 2026 04:00:00 GMT',
        },
      });

    const loadedV1 = await refreshHubTrackerList({
      bucket,
      fetchFn: fetchStub,
      now: virtualNow,
    });
    assert.equal(loadedV1.updated, true);
    assert.ok(loadedV1.current);
    assert.equal(loadedV1.current.meta.version, '2026112401');
    // 6,500 generated + 1 trailing-dot normalized host = 6,501 valid hosts (all path/$/@@/*/cosmetic/IP/dotless/bare-PSL skipped)
    assert.equal(loadedV1.current.meta.hostCount, 6_501);
    const hostsV1 = await hostsOf(loadedV1.current);
    assert.ok(hostsV1.has('trailingdot.tracker-fixture.org'));
    assert.ok(!hostsV1.has('tracker-with-path.example.com'));
    assert.ok(!hostsV1.has('tracker-with-opt.example.com'));
    assert.ok(!hostsV1.has('exception-host.example.com'));
    assert.equal(lastReqHeaders?.get('user-agent'), 'EdgeFetch');

    // Polling again within < 6 hours must NOT make any outbound HTTP request!
    const callsBeforeRateLimitCheck = fetchCalls;
    const skippedEarly = await refreshHubTrackerList({
      bucket,
      fetchFn: fetchStub,
      now: virtualNow + 2 * 60 * 60_000,
    });
    assert.equal(fetchCalls, callsBeforeRateLimitCheck, 'Must never poll more often than every 6 hours');
    assert.equal(skippedEarly.updated, false);
    assert.equal(skippedEarly.current?.meta.version, '2026112401');

    // Second fetch after >= 6h with matching ETag -> conditional request sends If-None-Match & If-Modified-Since -> 304 Not Modified -> no state change!
    virtualNow += 24 * 60 * 60_000;
    responder = (req) => {
      assert.equal(req.headers.get('if-none-match'), '"ep-v1-etag"');
      assert.equal(req.headers.get('if-modified-since'), 'Tue, 24 Nov 2026 04:00:00 GMT');
      return new Response(null, { status: 304, headers: { etag: '"ep-v1-etag"' } });
    };
    const res304 = await refreshHubTrackerList({
      bucket,
      fetchFn: fetchStub,
      now: virtualNow,
    });
    assert.equal(res304.notModified, true);
    assert.equal(res304.updated, false);
    assert.equal(res304.current?.meta.version, '2026112401');
    assert.equal(res304.current?.meta.hostCount, 6_501);
    assert.equal(res304.current?.meta.sha256, loadedV1.current.meta.sha256);
    assert.equal(res304.current?.meta.fetchedAt, loadedV1.current.meta.fetchedAt);

    // --- Each invalid fixture (including a 50% host-count change!) is rejected and previous good list stays active ---
    const delta50Body = buildEasyPrivacyFixture({
      version: '2026112501',
      hostCount: 9_800, // +50.7% jump vs 6,501 (> 20% threshold)
    });
    const postValidInvalidCases: Array<{ name: string; makeResponse: () => Response }> = [
      ...invalidFixtures,
      {
        name: '50% host-count jump (> 20% delta)',
        makeResponse: () =>
          new Response(delta50Body, {
            status: 200,
            headers: { 'content-type': 'text/plain; charset=utf-8' },
          }),
      },
      {
        name: '50% host-count drop (> 20% delta)',
        makeResponse: () =>
          new Response(
            buildEasyPrivacyFixture({ version: '2026112502', hostCount: 5_050 }), // -22.3% drop vs 6,501 (> 20% threshold)
            { status: 200, headers: { 'content-type': 'text/plain; charset=utf-8' } },
          ),
      },
    ];

    for (const bad of postValidInvalidCases) {
      virtualNow += 6 * 60 * 60_000 + 5_000;
      responder = bad.makeResponse;
      const attempt = await refreshHubTrackerList({
        bucket,
        fetchFn: fetchStub,
        now: virtualNow,
      });
      assert.equal(attempt.updated, false, `Expected ${bad.name} to be rejected`);
      assert.equal(attempt.current?.meta.version, '2026112401', `Previous good list must stay active after ${bad.name}`);
      assert.equal(attempt.current?.meta.hostCount, 6_501);

      // Even after a failed fetch, retry must NOT poll again within 6 hours!
      const callsAfterFail = fetchCalls;
      await refreshHubTrackerList({
        bucket,
        fetchFn: fetchStub,
        now: virtualNow + 60_000,
      });
      assert.equal(fetchCalls, callsAfterFail, `Retry after ${bad.name} must respect 6h minimum interval`);
    }
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('Never-block allow-list strips bot-challenge/WAF, feature-flag/A-B SDKs, hub selfHost, and EDGEFETCH_PUBLIC_ORIGIN hosts', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'ef-tracker-acc4-'));
  try {
    const bucket = new NodeFsR2Bucket(join(tmp, 'r2'));
    const mustNeverBlock = [
      'challenges.cloudflare.com',
      'geo.captcha-delivery.com',
      'api-js.datadome.co',
      'client.perimeterx.net',
      'collector.px-cloud.net',
      'sensor.humansecurity.com',
      's.go-mpulse.net',
      'ds.akamaihd.net',
      'client-api.arkoselabs.com',
      'cdn.funcaptcha.com',
      'www.recaptcha.net',
      'js.hcaptcha.com',
      'newassets.hcaptcha.com',
      'app.launchdarkly.com',
      'cdn.optimizely.com',
      'api.statsig.com',
      'featureassets.org',
      'sdk.split.io',
      'cdn.growthbook.io',
      'my-hub.internal.example.com',
      'public-hub.edgefetch.example.org',
      'sub.public-hub.edgefetch.example.org',
    ];

    const raw = buildEasyPrivacyFixture({
      version: '2026112499',
      hostCount: 6_000,
      extraHosts: [...mustNeverBlock, 'real-session-replay.evil-tracker.com'],
    });

    const loaded = await refreshHubTrackerList({
      bucket,
      selfHost: 'my-hub.internal.example.com',
      publicOrigin: 'https://public-hub.edgefetch.example.org',
      fetchFn: async () =>
        new Response(raw, {
          status: 200,
          headers: { 'content-type': 'text/plain; charset=utf-8' },
        }),
      now: 1_760_000_000_000,
    });

    assert.equal(loaded.updated, true);
    assert.ok(loaded.current);
    const set = await hostsOf(loaded.current);
    assert.ok(set.has('real-session-replay.evil-tracker.com'));
    for (const protectedHost of mustNeverBlock) {
      assert.equal(set.has(protectedHost), false, `Never-block host ${protectedHost} must be stripped from tracker list`);
    }
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('EDGEFETCH_TRACKER_LIST=off makes zero requests; startup never fetches; WS connect/reconnect + update pushes version; blockTrackers:false, /admin owner-only & list_agents wired', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'ef-tracker-acc567-'));
  try {
    // --- Schema checks: MCP tools & OpenAPI 3.1.0 expose `blockTrackers` on `scrape` and `interact` ---
    assert.equal(MCP_TOOL_SCHEMAS.scrape?.properties?.blockTrackers?.type, 'boolean');
    assert.equal(MCP_TOOL_SCHEMAS.interact?.properties?.blockTrackers?.type, 'boolean');
    const spec = buildOpenApiSpec({ origin: 'https://hub.example.com' }) as {
      components: { schemas: Record<string, { properties?: Record<string, unknown> }> };
    };
    assert.ok(spec.components.schemas.ScrapeRequest?.properties?.blockTrackers);
    assert.ok(spec.components.schemas.InteractRequest?.properties?.blockTrackers);

    // --- With daily fetch disabled (`EDGEFETCH_TRACKER_LIST=off`), Cloudflare scheduled(), Portable Hub, and Deno Hub make ZERO requests ---
    let disabledFetchCalls = 0;
    const disabledFetchStub: typeof fetch = async () => {
      disabledFetchCalls++;
      return new Response('should never be called', { status: 500 });
    };

    const cfBucket = new NodeFsR2Bucket(join(tmp, 'cf-off'));
    const cfCoordinator = new LocalAgentHubCoordinator(join(tmp, 'cf-off.sqlite'));
    const waitUntilPromises: Promise<unknown>[] = [];
    await worker.scheduled!(
      { cron: '0 4 * * *', scheduledTime: Date.now(), noRetry() {} } as ScheduledController,
      {
        AGENT_HUB: cfCoordinator.asNamespace() as unknown as DurableObjectNamespace,
        ARTIFACTS: cfBucket as unknown as R2Bucket,
        SAFE_PUBLIC_FETCH: disabledFetchStub,
        EDGEFETCH_TRACKER_LIST: 'off',
      } as never,
      {
        waitUntil(p: Promise<unknown>) {
          waitUntilPromises.push(p);
        },
        passThroughOnException() {},
      } as unknown as ExecutionContext,
    );
    await Promise.all(waitUntilPromises);
    assert.equal(disabledFetchCalls, 0, 'Cloudflare scheduled() with EDGEFETCH_TRACKER_LIST=off must make 0 requests');
    cfCoordinator.close();

    // --- Worker Hub: verify ZERO fetch calls before scheduled(), then test live agent connect/reconnect + version update + /admin + scrape/interact ---
    let listFetchCalls = 0;
    let currentFixtureVersion = '2026112401';
    const liveBucket = new NodeFsR2Bucket(join(tmp, 'worker-live-r2'));
    const liveMetaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
    const liveCoordinator = new LocalAgentHubCoordinator(join(tmp, 'worker-live.sqlite'));
    const baseUrl = 'https://hub.example.com';
    const liveEnv = {
      AGENT_HUB: liveCoordinator.asNamespace() as unknown as DurableObjectNamespace,
      ARTIFACTS: liveBucket as unknown as R2Bucket,
      META: liveMetaDb as unknown as D1Database,
      CALLER_TOKEN: OWNER_TOKEN,
      AGENT_TOKEN,
      EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (u === EASYPRIVACY_SOURCE_URL) {
          listFetchCalls++;
          return new Response(
            buildEasyPrivacyFixture({ version: currentFixtureVersion, hostCount: 6_100 }),
            {
              status: 200,
              headers: {
                'content-type': 'text/plain; charset=utf-8',
                etag: `"etag-${currentFixtureVersion}"`,
              },
            },
          );
        }
        return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      }) as typeof fetch,
      TEST_BROWSER: (async (payload) => ({
        body: { ok: true, url: payload.url, markdown: '# Clean Content', metadata: { blockedTrackers: payload.blockTrackers === false ? 0 : 3 } },
      })) as TestBrowser,
    };
    const dispatchWorker = (path: string, init?: RequestInit) =>
      worker.fetch(new Request(`${baseUrl}${path}`, init), liveEnv as never);

    try {
      assert.equal(listFetchCalls, 0, 'Worker Hub must NEVER fetch EasyPrivacy before scheduled()');

      // Trigger first scheduled refresh on the Worker Hub
      await worker.scheduled!(
        { cron: '0 4 * * *', scheduledTime: Date.now(), noRetry() {} } as ScheduledController,
        liveEnv as never,
      );
      assert.equal(listFetchCalls, 1);

      // Connect a simulated agent -> must immediately receive `tracker_list` v1 (`2026112401`)!
      const connectNode = () => {
        const receivedTrackerVersions: string[] = [];
        const handle = liveCoordinator.connectNode({
          siteId: 'node-test-1',
          arch: 'amd64',
          version: '2.7.8',
          capabilities: 'http2,browser-v1,interact-v1',
          publicIp: '198.51.100.10',
          onServerMessage: (raw) => {
            const msg = JSON.parse(String(raw)) as Record<string, unknown>;
            if (msg.type === 'tracker_list' && typeof msg.version === 'string') {
              receivedTrackerVersions.push(msg.version);
              queueMicrotask(() => {
                handle.sendFromAgent(JSON.stringify({ type: 'tracker_list_ack', version: msg.version }));
              });
            }
          },
        });
        handle.sendFromAgent(
          JSON.stringify({
            type: 'agent_hello',
            version: '2.7.8',
            arch: 'amd64',
            goVersion: 'go1.27',
            capabilities: ['http2', 'browser-v1', 'interact-v1'],
          }),
        );

        const waitForVersion = async (want: string) => {
          for (let i = 0; i < 60; i++) {
            if (receivedTrackerVersions.includes(want)) return;
            await new Promise((r) => setTimeout(r, 10));
          }
          assert.fail(`Timed out waiting for agent to receive tracker_list ${want}; got ${JSON.stringify(receivedTrackerVersions)}`);
        };

        return { handle, waitForVersion };
      };

      const agent1 = connectNode();
      await agent1.waitForVersion('2026112401');

      // Verify `GET /agents` and MCP `list_agents` expose `trackerListVersion: "2026112401"`
      const agentsRes = await dispatchWorker('/agents', {
        headers: { authorization: `Bearer ${OWNER_TOKEN}` },
      });
      assert.equal(agentsRes.status, 200);
      const agentsJson = (await agentsRes.json()) as {
        trackerListVersion?: string | null;
        agents: Array<{ siteId: string; trackerListVersion?: string | null }>;
      };
      assert.equal(agentsJson.trackerListVersion, '2026112401');
      assert.equal(agentsJson.agents[0]?.trackerListVersion, '2026112401');

      const mcpListRes = await dispatchWorker('/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${OWNER_TOKEN}`,
          'content-type': 'application/json',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 1,
          method: 'tools/call',
          params: { name: 'list_agents', arguments: {} },
        }),
      });
      assert.equal(mcpListRes.status, 200);
      const mcpListJson = (await mcpListRes.json()) as {
        result: { content: Array<{ text: string }> };
      };
      const mcpFleet = JSON.parse(mcpListJson.result.content[0]!.text) as {
        trackerListVersion?: string | null;
      };
      assert.equal(mcpFleet.trackerListVersion, '2026112401');

      // `blockTrackers: false` reaches the browser for that request only, and its count comes back
      const scrapeDefaultRes = await dispatchWorker('/v1/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://spa1.example.com/app', renderMode: 'always', noCache: true }),
      });
      assert.equal(scrapeDefaultRes.status, 200);
      const scrapeDefaultBody = (await scrapeDefaultRes.json()) as { metadata?: { blockedTrackers?: number } };
      assert.equal(scrapeDefaultBody.metadata?.blockedTrackers, 3);

      const scrapeOptOutRes = await dispatchWorker('/v1/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: 'https://spa2.example.com/app',
          renderMode: 'always',
          blockTrackers: false,
          noCache: true,
        }),
      });
      assert.equal(scrapeOptOutRes.status, 200);
      const scrapeOptOutBody = (await scrapeOptOutRes.json()) as { metadata?: { blockedTrackers?: number } };
      assert.equal(scrapeOptOutBody.metadata?.blockedTrackers, 0);

      // Same per-request check on `/v1/interact`
      const interactOptOutRes = await dispatchWorker('/v1/interact', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://spa3.example.com/app', blockTrackers: false }),
      });
      assert.equal(interactOptOutRes.status, 200);
      const interactOptOutBody = (await interactOptOutRes.json()) as { metadata?: { blockedTrackers?: number } };
      assert.equal(interactOptOutBody.metadata?.blockedTrackers, 0);

      const interactDefaultRes = await dispatchWorker('/v1/interact', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://spa4.example.com/app' }),
      });
      assert.equal(interactDefaultRes.status, 200);
      const interactDefaultBody = (await interactDefaultRes.json()) as { metadata?: { blockedTrackers?: number } };
      assert.equal(interactDefaultBody.metadata?.blockedTrackers, 3);

      // Update list version on Hub -> connected agent receives new version `2026112501` live, AND reconnecting agent receives `2026112501`!
      currentFixtureVersion = '2026112501';
      const updatedOutcome = await refreshHubTrackerList({
        bucket: liveBucket,
        fetchFn: liveEnv.SAFE_PUBLIC_FETCH,
        now: Date.now() + 7 * 60 * 60_000,
      });
      assert.equal(updatedOutcome.updated, true);
      liveCoordinator.syncTrackerList(
        updatedOutcome.current!.meta.version,
        buildTrackerListWsFrames(updatedOutcome.current!),
      );
      await agent1.waitForVersion('2026112501');

      agent1.handle.close();

      const agentReconnected = connectNode();
      await agentReconnected.waitForVersion('2026112501');

      // `/admin` owner session sees `trackerList` metadata (`version`, `fetchedAt`, `hostCount`, `sourceUrl`, `licenseUrl`) AND dashboard HTML links EasyPrivacy licence!
      const loginRes = await dispatchWorker('/admin/login', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          origin: baseUrl,
        },
        body: new URLSearchParams({ token: OWNER_TOKEN }).toString(),
      });
      assert.equal(loginRes.status, 302);
      const cookie = loginRes.headers.get('set-cookie')?.split(';')[0] ?? '';
      assert.ok(cookie.length > 10);

      const adminHtmlRes = await dispatchWorker('/admin', { headers: { cookie } });
      assert.equal(adminHtmlRes.status, 200);
      const adminHtml = await adminHtmlRes.text();
      assert.ok(adminHtml.includes(EASYPRIVACY_LICENCE_URL), 'Admin UI must link EasyPrivacy licence');
      assert.ok(adminHtml.includes(EASYPRIVACY_SOURCE_URL), 'Admin UI must show EasyPrivacy source URL');

      const stateRes = await dispatchWorker('/admin/api/state', { headers: { cookie } });
      assert.equal(stateRes.status, 200);
      const stateJson = (await stateRes.json()) as {
        trackerList?: {
          version: string | null;
          fetchedAt: number | null;
          hostCount: number;
          sourceUrl: string;
          licenseUrl: string;
        };
      };
      assert.ok(stateJson.trackerList);
      assert.equal(stateJson.trackerList.version, '2026112501');
      assert.equal(stateJson.trackerList.hostCount, 6_101);
      assert.equal(typeof stateJson.trackerList.fetchedAt, 'number');
      assert.equal(stateJson.trackerList.sourceUrl, EASYPRIVACY_SOURCE_URL);
      assert.equal(stateJson.trackerList.licenseUrl, EASYPRIVACY_LICENCE_URL);

      agentReconnected.handle.close();
    } finally {
      liveCoordinator.close();
      liveMetaDb.close();
    }
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('Hardening & Perf Regressions: redirects, gunzip caps, multi-chunk WS, hibernation dedup, scrape/extract cache isolation & OTel/activity traces', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'ef-tracker-hardening-'));
  const unhandled: unknown[] = [];
  const onUnhandled = (reason: unknown) => {
    unhandled.push(reason);
  };
  process.on('unhandledRejection', onUnhandled);

  try {
    // 1. Corrupt gzip, decompression cap, sha256 mismatch, and <5,000 lines on cold buckets -> null with ZERO unhandled rejections
    const corruptBucket = new NodeFsR2Bucket(join(tmp, 'r2-corrupt'));
    await corruptBucket.put(
      'system/tracker-list/meta.json',
      JSON.stringify({
        version: '2026112401',
        lastModified: null,
        etag: null,
        fetchedAt: Date.now(),
        hostCount: 6000,
        rawParsedHostCount: 6000,
        sha256: 'a'.repeat(64),
        sourceUrl: EASYPRIVACY_SOURCE_URL,
        licenseUrl: EASYPRIVACY_LICENCE_URL,
      }),
    );
    await corruptBucket.put('system/tracker-list/hosts.txt.gz', new Uint8Array([0x1f, 0x8b, 0x08, 0x00, 0xff, 0x00]));
    assert.equal(await loadStoredTrackerList(corruptBucket), null);

    // Oversized decompression (> 16 MiB zeros gzipped) -> capped without unhandled rejection
    const bigZeroCs = new CompressionStream('gzip');
    const bigZeroWriter = bigZeroCs.writable.getWriter();
    const zeroChunk = new Uint8Array(1024 * 1024);
    void (async () => {
      for (let i = 0; i < 18; i++) {
        await bigZeroWriter.write(zeroChunk);
      }
      await bigZeroWriter.close();
    })().catch(() => undefined);
    const bigZeroGz = new Uint8Array(await new Response(bigZeroCs.readable).arrayBuffer());
    const bombBucket = new NodeFsR2Bucket(join(tmp, 'r2-bomb'));
    await bombBucket.put(
      'system/tracker-list/meta.json',
      JSON.stringify({
        version: '2026112401',
        lastModified: null,
        etag: null,
        fetchedAt: Date.now(),
        hostCount: 6000,
        rawParsedHostCount: 6000,
        sha256: 'b'.repeat(64),
        sourceUrl: EASYPRIVACY_SOURCE_URL,
        licenseUrl: EASYPRIVACY_LICENCE_URL,
      }),
    );
    await bombBucket.put('system/tracker-list/hosts.txt.gz', bigZeroGz);
    assert.equal(await loadStoredTrackerList(bombBucket), null);
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(unhandled.length, 0, `Expected 0 unhandled rejections, got ${unhandled.length}`);

    // 2. Redirect pinning (`redirect: 'manual'`), Content-Length cap, 304 without prior list, and fetchTimeoutMs abort
    let virtualNow = 1_760_500_000_000;
    const redirectBucket = new NodeFsR2Bucket(join(tmp, 'r2-redir'));

    // 304 without cached list -> rejected
    const resUnexpected304 = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchFn: async () => new Response(null, { status: 304 }),
    });
    assert.equal(resUnexpected304.ok, false);
    assert.equal(resUnexpected304.current, null);

    // 302 redirect to foreign host -> rejected
    virtualNow += 7 * 60 * 60_000;
    const resForeignRedir = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchFn: async () =>
        new Response(null, {
          status: 302,
          headers: { location: 'https://evil.example.com/easyprivacy.txt' },
        }),
    });
    assert.equal(resForeignRedir.ok, false);
    assert.match(resForeignRedir.reason ?? '', /disallowed redirect/);

    // 302 redirect to http:// scheme downgrade -> rejected
    virtualNow += 7 * 60 * 60_000;
    const resHttpRedir = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchFn: async () =>
        new Response(null, {
          status: 301,
          headers: { location: 'http://easylist.to/easylist/easyprivacy.txt' },
        }),
    });
    assert.equal(resHttpRedir.ok, false);
    assert.match(resHttpRedir.reason ?? '', /disallowed redirect/);

    // Content-Length > 10 MiB header -> rejected immediately
    virtualNow += 7 * 60 * 60_000;
    const resOversizeCl = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchFn: async () =>
        new Response('small', {
          status: 200,
          headers: {
            'content-type': 'text/plain',
            'content-length': String(12 * 1024 * 1024),
          },
        }),
    });
    assert.equal(resOversizeCl.ok, false);
    assert.match(resOversizeCl.reason ?? '', /content-length/);

    // Slow-loris stream aborted cleanly via fetchTimeoutMs
    virtualNow += 7 * 60 * 60_000;
    const resTimeout = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchTimeoutMs: 40,
      fetchFn: async (_input, init) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => {
            reject(new Error('aborted_by_timeout'));
          });
        }),
    });
    assert.equal(resTimeout.ok, false);
    assert.match(resTimeout.reason ?? '', /aborted_by_timeout/);

    // Same-host https://easylist.to redirect succeeds, and cold bucket reload avoids retaining 45k strings in heap cache
    virtualNow += 7 * 60 * 60_000;
    const validFixture = buildEasyPrivacyFixture({ version: '2026112405', hostCount: 5_500 });
    const resSameHostRedir = await refreshHubTrackerList({
      bucket: redirectBucket,
      now: virtualNow,
      fetchFn: async (input) => {
        const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (u === EASYPRIVACY_SOURCE_URL) {
          return new Response(null, {
            status: 302,
            headers: { location: 'https://easylist.to/mirror/easyprivacy.txt' },
          });
        }
        assert.equal(u, 'https://easylist.to/mirror/easyprivacy.txt');
        return new Response(validFixture, {
          status: 200,
          headers: { 'content-type': 'text/plain; charset=utf-8' },
        });
      },
    });
    assert.equal(resSameHostRedir.ok, true);
    assert.equal(resSameHostRedir.updated, true);

    const coldReloadBucket = new NodeFsR2Bucket(join(tmp, 'r2-redir'));
    const coldLoaded = await loadStoredTrackerList(coldReloadBucket);
    assert.ok(coldLoaded);
    assert.equal(coldLoaded.meta.version, '2026112405');
    assert.equal(coldLoaded.meta.hostCount, 5_501);
    assert.equal((await hostsOf(coldLoaded)).size, 5_501);

    // 3. Multi-chunk `buildTrackerListWsFrames` when `hostsGzipB64.length > 700_000`
    const syntheticLarge = {
      meta: coldLoaded.meta,
      hostsGzipB64: 'A'.repeat(920_000),
    };
    const multiFrames = buildTrackerListWsFrames(syntheticLarge);
    assert.equal(multiFrames.length, 3);
    const f0 = JSON.parse(multiFrames[0]!) as Record<string, unknown>;
    const f2 = JSON.parse(multiFrames[2]!) as Record<string, unknown>;
    assert.equal(f0.type, 'tracker_list_chunk');
    assert.equal(f0.chunkIndex, 0);
    assert.equal(f0.totalChunks, 3);
    assert.equal(f2.chunkIndex, 2);

    // 4. DO hibernation wakeup dedup: `AgentHubEngine.setTrackerListBroadcast` skips sockets already on `cleanVer`
    let socketAlreadySyncedSends = 0;
    let socketStaleSends = 0;
    let att1: unknown = null;
    let att2: unknown = null;
    const mockWsSynced = {
      readyState: 1,
      send() {
        socketAlreadySyncedSends++;
      },
      close() {},
      serializeAttachment(v: unknown) {
        att1 = v;
      },
      deserializeAttachment() {
        return att1;
      },
    };
    const mockWsStale = {
      readyState: 1,
      send() {
        socketStaleSends++;
      },
      close() {},
      serializeAttachment(v: unknown) {
        att2 = v;
      },
      deserializeAttachment() {
        return att2;
      },
    };
    const engine = createTestHubEngine({
      getSockets: (tag) =>
        !tag
          ? [mockWsSynced, mockWsStale]
          : tag === 'site:site-a'
            ? [mockWsSynced]
            : tag === 'site:site-b'
              ? [mockWsStale]
              : [],
    });
    engine.registerAgent(mockWsSynced, 'site-a', { arch: 'amd64', version: '2.7.8', capabilities: ['browser-v1'] });
    engine.registerAgent(mockWsStale, 'site-b', { arch: 'amd64', version: '2.7.8', capabilities: ['browser-v1'] });
    engine.updateAgentHello(mockWsSynced, { trackerListVersion: '2026112405' });
    engine.setTrackerListBroadcast('2026112405', [JSON.stringify({ type: 'tracker_list', version: '2026112405' })]);
    assert.equal(socketAlreadySyncedSends, 0, 'Hibernated socket already on version must NOT receive duplicate 300KB broadcast');
    assert.equal(socketStaleSends, 1, 'Unsynced socket must receive broadcast');

    // 5. Owner-only `POST /admin/api/tracker-list/refresh` hydrates cold R2, broadcasts over WS, and respects 6h floor
    const adminRefreshBucket = new NodeFsR2Bucket(join(tmp, 'worker-admin-refresh-r2'));
    const adminRefreshMetaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001 }]);
    const adminRefreshCoord = new LocalAgentHubCoordinator(join(tmp, 'worker-admin-refresh.sqlite'));
    let adminRefreshCalls = 0;
    const adminRefreshEnv = {
      AGENT_HUB: adminRefreshCoord.asNamespace() as unknown as DurableObjectNamespace,
      ARTIFACTS: adminRefreshBucket as unknown as R2Bucket,
      META: adminRefreshMetaDb as unknown as D1Database,
      CALLER_TOKEN: OWNER_TOKEN,
      AGENT_TOKEN,
      EDGEFETCH_DISABLE_UPDATE_CHECK: '1',
      SAFE_PUBLIC_FETCH: (async (input: RequestInfo | URL) => {
        if (String(input) === EASYPRIVACY_SOURCE_URL) {
          adminRefreshCalls++;
          return new Response(buildEasyPrivacyFixture({ version: '2026112501', hostCount: 6_200 }), {
            status: 200,
            headers: { 'content-type': 'text/plain; charset=utf-8', etag: '"etag-2026112501"' },
          });
        }
        return new Response('User-agent: *\nAllow: /\n', { status: 200 });
      }) as typeof fetch,
    };
    const dispatchRefreshWorker = (path: string, init?: RequestInit) =>
      worker.fetch(new Request(`https://hub.example.com${path}`, init), adminRefreshEnv as never);

    try {
      const wsVersions: string[] = [];
      const wsAgent = adminRefreshCoord.connectNode({
        siteId: 'node-refresh-1',
        arch: 'amd64',
        version: '2.8.0',
        capabilities: 'http2,browser-v1,interact-v1',
        publicIp: '198.51.100.12',
        onServerMessage: (raw) => {
          const msg = JSON.parse(String(raw)) as Record<string, unknown>;
          if (msg.type === 'tracker_list' && typeof msg.version === 'string') {
            wsVersions.push(msg.version);
          }
        },
      });

      assert.equal(adminRefreshCalls, 0);
      const unauthRes = await dispatchRefreshWorker('/admin/api/tracker-list/refresh', { method: 'POST' });
      assert.equal(unauthRes.status, 401);
      assert.equal(adminRefreshCalls, 0);

      const wrongTokRes = await dispatchRefreshWorker('/admin/api/tracker-list/refresh', {
        method: 'POST',
        headers: { authorization: 'Bearer wrong-token-value-1234567890' },
      });
      assert.equal(wrongTokRes.status, 401);
      assert.equal(adminRefreshCalls, 0);

      const okRes = await dispatchRefreshWorker('/admin/api/tracker-list/refresh', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}` },
      });
      assert.equal(okRes.status, 200);
      const okJson = (await okRes.json()) as {
        ok: boolean;
        updated: boolean;
        trackerList: { version: string | null; hostCount: number };
      };
      assert.equal(okJson.ok, true);
      assert.equal(okJson.updated, true);
      assert.equal(okJson.trackerList.version, '2026112501');
      assert.ok(okJson.trackerList.hostCount >= 5_000);
      assert.equal(adminRefreshCalls, 1);
      assert.deepEqual(wsVersions, ['2026112501']);

      // Immediate second call within 6h floor must be rate-limited without hitting EasyPrivacy origin
      const secondRes = await dispatchRefreshWorker('/admin/api/tracker-list/refresh', {
        method: 'POST',
        headers: { authorization: `Bearer ${OWNER_TOKEN}` },
      });
      assert.equal(secondRes.status, 200);
      const secondJson = (await secondRes.json()) as { ok: boolean; updated: boolean; rateLimited?: boolean };
      assert.equal(secondJson.ok, true);
      assert.equal(secondJson.updated, false);
      assert.equal(secondJson.rateLimited, true);
      assert.equal(adminRefreshCalls, 1);

      // Production-scale 45,000-host EasyPrivacy list parses in a single Go WASM call well within Worker CPU limits (< 500ms)
      const fullScaleBody = buildEasyPrivacyFixture({ version: '2026112599', hostCount: 45_000 });
      const fullScaleBucket = new NodeFsR2Bucket(join(tmp, 'worker-45k-r2'));
      const t45k = performance.now();
      const strictWorkerdFetch = async function (this: unknown) {
        if (this !== undefined && this !== globalThis) {
          throw new TypeError('Illegal invocation: function called with incorrect `this` reference.');
        }
        return new Response(fullScaleBody, {
          status: 200,
          headers: { 'content-type': 'text/plain; charset=utf-8' },
        });
      } as unknown as typeof fetch;
      const fullScaleOut = await refreshHubTrackerList({
        bucket: fullScaleBucket,
        fetchFn: strictWorkerdFetch,
      });
      const elapsed45k = performance.now() - t45k;
      assert.equal(fullScaleOut.ok, true);
      assert.equal(fullScaleOut.updated, true);
      assert.equal(fullScaleOut.current?.meta.hostCount, 45_001);
      // 3x headroom over the ~1 s this takes on a loaded CI runner (1,178 ms seen on #322). A quadratic rebuild of a
      // 45k-host list (45k^2 = ~2e9 operations) costs far more than 3 s, so the regression is still caught.
      assert.ok(elapsed45k < 3_000, `Expected 45k EasyPrivacy list refresh in < 3000ms, took ${elapsed45k.toFixed(1)}ms`);

      // A shop is asked for its currency once, and its catalog's records keep it
      resetCatalogStateForTests();
      let metaCalls = 0;
      const shopReply = (u: string) => {
        if (u.includes('/products.json')) {
          return {
            status: 200,
            body: JSON.stringify({
              products: [
                {
                  id: 777,
                  title: 'Wool Runner NZ',
                  handle: 'wool-runner-nz',
                  vendor: 'Allbirds',
                  product_type: 'Shoes',
                  variants: [{ id: 888, title: '10', price: '112.00', available: true }],
                },
              ],
            }),
          };
        }
        if (u.endsWith('/meta.json')) {
          metaCalls++;
          return { status: 200, body: JSON.stringify({ currency: 'USD' }) };
        }
        if (u.endsWith('/robots.txt')) {
          return { status: 200, body: 'User-agent: *\nDisallow: /cart.js\n# /.well-known/ucp\n' };
        }
        return { status: 404, body: '' };
      };
      const mockCatalogFetch = async (_target: string, callBody: string) => {
        const { url } = (JSON.parse(callBody) as { requests: Array<{ url: string }> }).requests[0]!;
        return { bodyText: JSON.stringify({ results: [shopReply(url)] }) };
      };
      const catFirst = await executeCatalogCall({
        payload: { url: 'https://www.allbirds-cache-test.example.com', maxPages: 1, fields: 'lean' },
        askNode: nodeReading(mockCatalogFetch),
      });
      assert.equal(catFirst.status, 200);
      assert.equal(metaCalls, 1);
      assert.equal((catFirst.body.ucp as { advertised?: boolean })?.advertised, true);

      const catFirstRecs = await getCatalogRecords({
        catalogId: String(catFirst.body.catalogId),
        fields: 'lean',
        askNode: nodeReading(mockCatalogFetch),
      });
      assert.equal((catFirstRecs.body.records as Array<{ currency: string }>)[0]?.currency, 'USD');
      assert.equal(metaCalls, 1, 'getCatalogRecords must reuse backfilled/cached currency with zero extra /meta.json calls');

      const catSecond = await executeCatalogCall({
        payload: { url: 'https://www.allbirds-cache-test.example.com', maxPages: 1, fields: 'lean' },
        askNode: nodeReading(mockCatalogFetch),
      });
      assert.equal(catSecond.status, 200);
      assert.equal(metaCalls, 1, 'a second catalog of a shop remembers its currency');

      wsAgent.close();
    } finally {
      adminRefreshCoord.close();
      adminRefreshMetaDb.close();
    }
  } finally {
    process.off('unhandledRejection', onUnhandled);
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('stored tracker bounds, empty frame array, malformed replyEvents, and redirected recordBypass', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'ef-tracker-stored-'));
  try {
    // 1. Corrupt R2 blob with valid SHA-256 but fewer than 5,000 hosts must be rejected on cold load.
    const bucket = new NodeFsR2Bucket(join(tmp, 'r2'));
    const tiny = new TextEncoder().encode('a.tracker.example\nb.tracker.example\n');
    await bucket.put('system/tracker-list/hosts.txt.gz', await gzip(tiny));
    await bucket.put(
      'system/tracker-list/meta.json',
      JSON.stringify({
        version: '202612210001',
        lastModified: null,
        etag: null,
        fetchedAt: Date.now(),
        hostCount: 5500,
        rawParsedHostCount: 5500,
        sha256: await sha256Hex(tiny),
        sourceUrl: EASYPRIVACY_SOURCE_URL,
        licenseUrl: EASYPRIVACY_LICENCE_URL,
      }),
    );
    assert.equal(await loadStoredTrackerList(bucket), null, 'stored tracker list below MinHosts must be rejected');

    // 2. Empty version or hostsGzipB64 returns [] (not null).
    const emptyFrames = buildTrackerListWsFrames({
      meta: {
        version: '',
        lastModified: null,
        etag: null,
        fetchedAt: 0,
        hostCount: 0,
        rawParsedHostCount: 0,
        sha256: '',
        sourceUrl: EASYPRIVACY_SOURCE_URL,
        licenseUrl: EASYPRIVACY_LICENCE_URL,
      },
      hostsGzipB64: '',
    });
    assert.ok(Array.isArray(emptyFrames) && emptyFrames.length === 0);

    // 3. replyEvents must not throw TypeError when JSON results is non-array, and projects valid replies cleanly.
    for (const badBody of ['{"results":{}}', '{"results":"failed"}', '{"results":0}', '{"results":false}']) {
      const evs = replyEvents({ source: 'fetch', target: 'agent', via: 'hub', httpStatus: 500 }, badBody);
      assert.equal(evs.length, 1);
      assert.equal(evs[0]?.level, 'error');
    }
    const validEvs = replyEvents(
      { source: 'scrape', target: 'auto', via: 'agent:one', httpStatus: 200 },
      JSON.stringify({
        results: [
          {
            id: 'r1',
            url: 'https://owned.example.com/p',
            kind: 'page',
            status: 200,
            outcome: 'ok',
            durationMs: 25,
            blockedTrackers: 5,
            timing: { ttfbMs: 4, reused: true, proto: 'h2' },
            trace: [{ step: 'robots_bypass', host: 'owned.example.com' }],
          },
        ],
      }),
    );
    assert.equal(validEvs.length, 2);
    assert.equal(validEvs[0]?.event, 'robots_bypass_used');
    assert.equal(validEvs[1]?.details?.blockedTrackers, 5);

    // 4. recordBypass captures redirected robots_bypass hosts from reply trace on 200 and ignores 500.
    const makeSpan = () => {
      const attrs: Record<string, unknown> = {};
      return { attrs, setAttribute: (k: string, v: unknown) => { attrs[k] = v; } };
    };
    const spanOk = makeSpan();
    const replyWithRedirect = JSON.stringify({
      results: [
        {
          trace: [
            { step: 'robots_bypass', host: 'staging.owned.example.com' },
            { step: 'robots_bypass', host: 'docs.staging.owned.example.com' },
          ],
        },
      ],
    });
    recordBypass(200, replyWithRedirect, { span: spanOk, dispatchSpan: makeSpan(), activeParent: undefined } as never);
    assert.equal(spanOk.attrs['edgefetch.robots.bypassed'], true);
    assert.equal(spanOk.attrs['edgefetch.robots.bypass_host'], 'staging.owned.example.com,docs.staging.owned.example.com');

    const spanErr = makeSpan();
    recordBypass(500, replyWithRedirect, { span: spanErr, dispatchSpan: makeSpan(), activeParent: undefined } as never);
    assert.equal(spanErr.attrs['edgefetch.robots.bypassed'], undefined);

    // 5. Malformed or mixed-type trace entries must not throw in bypassedHosts or recordBypass.
    const malformedTrace = ['bad', 42, null, { step: 123 }, { step: 'robots_bypass', host: 99 }, { step: 'robots_bypass', host: 'owned.example.com', extra: 'x'.repeat(256) }];
    assert.deepEqual(bypassedHosts(malformedTrace), ['owned.example.com']);
    const spanMalformed = makeSpan();
    recordBypass(200, JSON.stringify({ results: [{ trace: malformedTrace }] }), { span: spanMalformed, dispatchSpan: makeSpan(), activeParent: undefined } as never);
    assert.equal(spanMalformed.attrs['edgefetch.robots.bypassed'], true);
    assert.equal(spanMalformed.attrs['edgefetch.robots.bypass_host'], 'owned.example.com');

    // 6. Multi-URL dispatch aggregates results[].trace into top-level trace on Cloudflare hub.
    const sockets: HubSocketLike[] = [];
    const engine = createTestHubEngine({ getSockets: () => sockets });
    const traceA = { step: 'robots_bypass', outcome: 'robots_bypassed', host: 'alpha.owned.example.com', hop: 0 };
    const traceB = { step: 'robots_bypass', outcome: 'robots_bypassed', host: 'beta.owned.example.com', hop: 0 };
    let att: unknown;
    const ws = {
      send(raw: string) {
        const msg = JSON.parse(raw) as { type: string; jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string }> } };
        if (msg.type === 'dispatch') {
          queueMicrotask(() => {
            engine.completeJob(
              String(msg.jobId),
              String(msg.jobNonce),
              'trace-node',
              JSON.stringify({
                results: msg.call.requests.map((r) => ({
                  id: r.id,
                  url: r.url,
                  status: 200,
                  outcome: 'ok',
                  trace: [r.url.includes('alpha') ? traceA : traceB],
                })),
              }),
            );
          });
        }
      },
      close() {},
      deserializeAttachment() {
        return att;
      },
      serializeAttachment(v: unknown) {
        att = v;
      },
    } as unknown as HubSocketLike;
    engine.registerAgent(ws, 'trace-node', { arch: 'amd64', publicIp: '198.51.100.9' });
    sockets.push(ws);
    const batchRes = await engine.dispatchFetch(
      JSON.stringify({
        maxSeconds: 30,
        requests: [
          { id: '0', url: 'https://alpha.owned.example.com/1', kind: 'page' },
          { id: '1', url: 'https://beta.owned.example.com/2', kind: 'page' },
        ],
      }),
    );
    assert.equal(batchRes.ok, true);
    const parsedBatch = JSON.parse((batchRes as { ok: true; bodyText: string }).bodyText) as { trace?: unknown[] };
    assert.deepEqual(parsedBatch.trace, [traceA, traceB]);
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});
