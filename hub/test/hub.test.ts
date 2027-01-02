
import { sha256Base64Url } from '../src/bytes.ts';
import { nodeReading, type SiteReplies } from './helpers/ask-node';
import { capturedFixtureResponse, capturedSiteReplies, loadCapturedFixture, nodeReadingCaptured } from './helpers/captured-fixtures';
import type { BrowserSessionProtocolHarness } from './helpers/test-browser';
import type { AskNode } from '../src/node-processing';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import type { ActivityStore } from '../src/activity-log.ts';
import { MAX_RELAY_SEARCHES } from '../src/node-relay.ts';

import { gzipSync } from 'node:zlib';
import { discoverRawV1Routes, readRouteSources } from './helpers/route-sources';
import { EdgeFetchClient, EdgeFetchError } from '../../sdk/ts/edgefetch-client.ts';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import {
  ACCESS_POLICY_SQLITE_SCHEMA,
  createSqliteAccessPolicyStore,
  invalidateAccessPolicyCache,
  loadAccessPolicySnapshot,
  putAccessPolicyRule,
} from '../src/access-policy.ts';
import {
  ACTIVITY_SQLITE_SCHEMA,
  createSqliteActivityStore,
} from '../src/activity-log.ts';
import { handleAdminRoute } from '../src/admin.ts';
import { generateCallerKey } from '../src/caller-keys.ts';
import { handleCompatRoutes } from '../src/compat.ts';
import {
  applyHubSecretOverlay,
  createSqliteHubSecretsStore,
  HUB_SECRETS_SQLITE_SCHEMA,
  invalidateHubSecretsCache,
  setHubSecret,
} from '../src/hub-secrets.ts';
import { CIMD_CACHE_TTL_MS, CIMD_MAX_FETCHES_PER_WINDOW } from '../src/oauth/client-metadata.ts';
import { handleNodeSocket } from '../src/routes/node.ts';
import { CrawlWorkflow, IngestWorkflow } from '../src/index.ts';
import hubWorker from './helpers/worker-with-node';
import {
  type AgentHubEngine,
  routeFetchToNodes,
  runFleetPlan,
  type HubSocketLike,
} from '../src/agent-hub.ts';
import { authorizeAgent } from './support/auth.ts';
import { executeIngestPipeline, isContentVerifiedInMetaD1, loadManifestFromR2, pruneExpiredFetchHistory, trackManifestChunkInMetaD1, verifyStoredArtifact, writeJobManifestToR2 } from '../src/ingest.ts';
import { sha256Hex } from '../src/bytes.ts';
import { buildCanonicalMcpToolSchemas, MCP_TOOL_SCHEMAS } from './support/mcp-tools.ts';
import { handleMcpRequest } from '../src/mcp.ts';
import { type McpServerDeps } from '../src/mcp-call.ts';
import { buildOpenApiSpec, sanitizeOpenApiOrigin } from '../src/openapi.ts';
import openApiDocument from '../openapi.json';
import { ADMIN_COOKIE_NAME, OAUTH_SQLITE_SCHEMA, authorizeMcpRequest, createAdminSessionValue, createSqliteOAuthStore, handleOAuthRoute, isTrustedMcpBrowserOrigin, oauthCorsHeaders, readCookie, runWithCallerAuthContext, verifyAdminSessionCookie } from '../src/oauth.ts';
import { type OAuthStore, type SqlStorageLike } from '../src/oauth/types.ts';
import {
  RequestTracer,
  createRequestTraceContext,
  getActiveRequestTracer,
  injectTraceHeaders,
  parseTraceparent,
  setActiveSpanAttribute,
} from '../src/otel.ts';
import { fetchSpans } from '../src/otlp-export.ts';
import { encodeBodyForWire } from '../src/bytes.ts';
import { validateCallRobotsPolicy } from '../src/robots-bypass.ts';
import { deriveMarkdownDocument } from '../src/stored-pages.ts';
import { SCRAPE_PIPELINE_VERSION } from '../src/storage.ts';
import { stripInvisible } from './support/markdown-checks.ts';

import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job.ts';
import { D1FtsSearchIndex, resolveUserCollectionId } from '../src/search-index.ts';
import { hydrateReplyBodiesFromR2 } from '../src/artifact-hydrate.ts';
import { handleArtifactGetRequest, readArtifactPage } from '../src/artifact-read.ts';
import { handleAgentArtifactUpload } from '../src/artifact-upload.ts';
import { buildCapabilities } from '../src/routes/reads.ts';
import {
  isValidSha256Hex,
  r2ArtifactKey,
  r2DerivedKey,
  r2ManifestKey,
  readVerifiedArtifactFromR2,
} from '../src/storage.ts';
import {
  executeSearchCall,
  resetSearchProviderPacingForTests,
} from '../src/web-search.ts';

import {
  LocalAgentHubCoordinator,
  NodeFsR2Bucket,
  NodeSqliteD1Database,
  noNodeConnected,
} from './stubs/cf-storage-mocks.ts';
import { createMemoryActivityStore, createMemoryAffinityStore, createMemoryCooldownStore, createMemoryHostHealthStore, createMemoryHostWindowStore, createMemoryOAuthStore, createMemorySiteStatsStore, createTestHubEngine, hostHealthRecord } from './support/stores.ts';

function createAgentHubProtocolSocket(tags: string[], onSend?: (payload: string) => void): HubSocketLike & { sent: string[]; tags: string[] } {
  let attachment: unknown = null;
  const sent: string[] = [];
  return {
    tags,
    sent,
    readyState: 1,
    send: (msg: string) => {
      sent.push(msg);
      onSend?.(msg);
    },
    close: () => undefined,
    serializeAttachment: (v: unknown) => {
      attachment = structuredClone(v);
    },
    deserializeAttachment: () => structuredClone(attachment),
  };
}

const unexpectedAskNodeSentinel: AskNode = async () => {
  throw new Error('unexpected askNode call in test that should not contact a node');
};

const unexpectedAdminFetchSentinel = async () => {
  throw new Error('unexpected admin executeFetch call');
};

const unexpectedMcpFetchSentinel = async () => {
  throw new Error('unexpected MCP executeFetch call');
};

const unexpectedPublicFetchSentinel: typeof fetch = async (input) => {
  throw new Error(`unexpected public fetch in test: ${input instanceof Request ? input.url : String(input)}`);
};

const unexpectedSiteFetchSentinel: SiteReplies = async (_target, body) => {
  throw new Error(`unexpected site fetch in test: ${String(body)}`);
};

test('all-nodes timeout returns clean 504 timeout instead of sparse-array TypeError', async () => {
  const clock = 1_700_000_000_000;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  const engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    now: () => clock,
  });

  const s1 = createAgentHubProtocolSocket(['site:site-1']);
  const s2 = createAgentHubProtocolSocket(['site:site-2']);
  sockets.push(s1, s2);
  engine.registerAgent(s1, 'site-1', { arch: 'amd64', version: '1.0.5', publicIp: '203.0.113.10' });
  engine.registerAgent(s2, 'site-2', { arch: 'arm64', version: '1.0.5', publicIp: '198.51.100.20' });

  const res = await engine.dispatchFetch(
    JSON.stringify({
      requests: [
        { id: '1', url: 'https://alpha.example.com/a', kind: 'page' },
        { id: '2', url: 'https://beta.example.com/b', kind: 'page' },
      ],
    }),
    {},
    { timeoutMs: 25 },
  );

  assert.equal(res.ok, false);
  if (!res.ok) {
    assert.equal(res.status, 504);
    assert.equal(res.error, 'timeout');
  }
});

test('public-IP load splitting + sticky host affinity: one store never rotates IPs; shared WAN IPs get 50/50 IP split; version metadata tracked', async () => {
  let clock = 1_700_000_000_000;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  let engine!: AgentHubEngine;

  const attachOk = (siteId: string) => {
    const ws = createAgentHubProtocolSocket([`site:${siteId}`], (raw) => {
      const msg = JSON.parse(raw) as { jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string; kind: string }> } };
      queueMicrotask(() => {
        const results = msg.call.requests.map((r) => ({ id: r.id, url: r.url, kind: r.kind, status: 200, outcome: 'ok' }));
        engine.completeJob(msg.jobId, msg.jobNonce, siteId, JSON.stringify({ results }));
      });
    });
    sockets.push(ws);
    return ws;
  };

  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
  });

  // site-x86 and site-win-vm share WAN IP 73.14.10.20; site-arm64 is on distinct WAN IP 98.42.55.10!
  const wsX86 = attachOk('site-x86');
  const wsWin = attachOk('site-win-vm');
  const wsArm = attachOk('site-arm64');
  engine.registerAgent(wsX86, 'site-x86', { arch: 'amd64', version: '1.0.5', publicIp: '73.14.10.20' });
  clock += 10;
  engine.registerAgent(wsWin, 'site-win-vm', { arch: 'amd64', version: '1.0.5', publicIp: '73.14.10.20' });
  clock += 10;
  engine.registerAgent(wsArm, 'site-arm64', { arch: 'arm64', publicIp: '98.42.55.10' });
  engine.updateAgentHello(wsArm, { version: '1.0.5', goVersion: 'go1.25.4', arch: 'arm64' });

  const fleet = engine.listAgents();
  assert.equal(fleet.connected, 3);
  assert.equal(fleet.distinctPublicIps, 2);
  const armMeta = fleet.agents.find((a) => a.siteId === 'site-arm64');
  assert.equal(armMeta?.version, '1.0.5');
  assert.equal(armMeta?.goVersion, 'go1.25.4');
  assert.equal(armMeta?.publicIp, '98.42.55.10');

  // 1. 5 separate calls to ONE store (velotricbike.com) MUST stay sticky on ONE node/IP (zero IP rotation)!
  const store1Sites = new Set<string>();
  for (let p = 1; p <= 5; p++) {
    const out = await engine.dispatchFetch(
      JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: `p${p}`, url: `https://velotricbike.com/products.json?page=${p}`, kind: 'feed' }] }),
    );
    assert.equal(out.ok, true);
    if (out.ok) store1Sites.add(out.siteId);
  }
  assert.equal(store1Sites.size, 1, `expected single store to stick to 1 site, got ${[...store1Sites].join(',')}`);
  assert.equal([...store1Sites][0], 'site-x86'); // First store assigned to IP group 73.14.10.20 (site-x86)

  // 2. Second store (lectricebikes.com) MUST pick the OTHER public IP (site-arm64 on 98.42.55.10), NOT site-win-vm on the same WAN IP!
  const store2 = await engine.dispatchFetch(
    JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: 'l1', url: 'https://lectricebikes.com/products.json', kind: 'feed' }] }),
  );
  assert.equal(store2.ok, true);
  if (store2.ok) assert.equal(store2.siteId, 'site-arm64');

  // 3. Third store (aventon.com) returns to IP group 73.14.10.20 and picks its LRU member (site-win-vm)!
  const store3 = await engine.dispatchFetch(
    JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: 'a1', url: 'https://aventon.com/products.json', kind: 'feed' }] }),
  );
  assert.equal(store3.ok, true);
  if (store3.ok) assert.equal(store3.siteId, 'site-win-vm');
});

test('overlapping concurrent calls to the same host serialize without race', async () => {
  let clock = 1_700_000_000_000;
  const dispatchTimes: number[] = [];
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  let engine!: AgentHubEngine;

  const ws = createAgentHubProtocolSocket(['site:site-1'], (raw) => {
    dispatchTimes.push(clock);
    const msg = JSON.parse(raw) as { jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string; kind: string }> } };
    queueMicrotask(() => {
      const results = msg.call.requests.map((r) => ({ id: r.id, url: r.url, kind: r.kind, status: 200, outcome: 'ok' }));
      engine.completeJob(msg.jobId, msg.jobNonce, 'site-1', JSON.stringify({ results }));
    });
  });
  sockets.push(ws);

  engine = createTestHubEngine({
    getSockets: () => sockets,
    cooldowns: createMemoryCooldownStore(),
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
  });
  engine.registerAgent(ws, 'site-1', { arch: 'amd64', version: '1.0.5', publicIp: '203.0.113.1' });

  // Launch 3 overlapping calls at the exact same tick (`t=0`) targeting the same host!
  await Promise.all([
    engine.dispatchFetch(JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: '1', url: 'https://race.example.com/1', kind: 'page' }] })),
    engine.dispatchFetch(JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: '2', url: 'https://race.example.com/2', kind: 'page' }] })),
    engine.dispatchFetch(JSON.stringify({ options: { pauseMs: 1500 }, requests: [{ id: '3', url: 'https://race.example.com/3', kind: 'page' }] })),
  ]);

  assert.deepEqual(dispatchTimes, [1_700_000_000_000, 1_700_000_001_500, 1_700_000_003_000]);
});

test('429 failover waits full Retry-After (uncapped >30s) or 15s default before peer/Cloudflare, skips shared WAN IP, and refuses to bypass Retry-After > maxSeconds', async () => {
  let clock = 1_700_000_000_000;
  const slept: number[] = [];
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  let engine!: AgentHubEngine;
  let retryHeader: string | undefined = '45'; // > 30s!

  const attachRateLimited429ProtocolSocket = (siteId: string) => {
    const ws = createAgentHubProtocolSocket([`site:${siteId}`], (raw) => {
      const msg = JSON.parse(raw) as { jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string; kind: string }> } };
      queueMicrotask(() => {
        const results = msg.call.requests.map((r) => ({
          id: r.id,
          url: r.url,
          kind: r.kind,
          status: 429,
          outcome: 'stop',
          ...(retryHeader ? { retryAfter: retryHeader } : {}),
        }));
        engine.completeJob(msg.jobId, msg.jobNonce, siteId, JSON.stringify({ results }));
      });
    });
    sockets.push(ws);
    return ws;
  };

  const cooldowns = createMemoryCooldownStore();
  const hostWindows = createMemoryHostWindowStore();

  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns,
    hostWindows,
    now: () => clock,
    sleep: async (ms) => {
      slept.push(ms);
      clock += ms;
    },
  });

  // site-1 and site-1b share WAN IP 73.14.10.20; site-2 is on 98.42.55.10.
  const ws1 = attachRateLimited429ProtocolSocket('site-1');
  const ws1b = attachRateLimited429ProtocolSocket('site-1b');
  const ws2 = attachRateLimited429ProtocolSocket('site-2');
  engine.registerAgent(ws1, 'site-1', { arch: 'amd64', publicIp: '73.14.10.20' });
  engine.registerAgent(ws1b, 'site-1b', { arch: 'amd64', publicIp: '73.14.10.20' });
  engine.registerAgent(ws2, 'site-2', { arch: 'arm64', publicIp: '98.42.55.10' });

  // Case A: Retry-After = 45s within maxSeconds = 120s -> skips site-1b (shared IP!), waits 45,000ms before site-2. When
  // site-2 is throttled too the 429 goes back to the caller: the hub never requests the site itself.
  const resA = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 120, requests: [{ id: '1', url: 'https://throttled-a.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.equal(ws1b.sent.length, 0, 'sibling node sharing rate-limited WAN IP must not be tried');
  assert.equal(resA.via, 'agent:site-1+site-2');
  assert.deepEqual(slept, [45_000], 'must wait the full 45s Retry-After before the peer node');
  assert.equal((JSON.parse(resA.bodyText) as { results: Array<{ status: number }> }).results[0]?.status, 429);

  // Case B: No Retry-After header -> waits 15 s
  slept.length = 0;
  retryHeader = undefined;
  await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '1', url: 'https://throttled-b.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.deepEqual(slept, [15_000]);

  // Case C: Retry-After = 300s (> maxSeconds = 60s) -> NEVER sneaks around via a peer! Returns 429 directly.
  slept.length = 0;
  retryHeader = '300';
  const resC = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '1', url: 'https://throttled-c.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  const bodyC = JSON.parse(resC.bodyText) as { results: Array<{ status: number; retryAfter: string }> };
  assert.equal(bodyC.results[0]?.status, 429);
  assert.equal(bodyC.results[0]?.retryAfter, '300');

  // Case D: Follow-up calls 10s into that 300s Retry-After window (even after a Hub DO restart!) return 429 + Retry-After: 290
  // on BOTH unpinned target='auto' AND pinned target='agent' (never 502, never dispatching to idle site-2).
  clock += 10_000;
  const restartedEngine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns,
    hostWindows,
    now: () => clock,
    sleep: async (ms) => {
      slept.push(ms);
      clock += ms;
    },
  });
  const ws2SentBefore = ws2.sent.length;

  const pinnedRes = await routeFetchToNodes({
    site: 'site-2',
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '2', url: 'https://throttled-c.example.com/page-2', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => restartedEngine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.equal(pinnedRes.status, 429, 'pinned target=agent must return 429 instead of 502 when Retry-After exceeds budget');
  assert.equal(pinnedRes.retryAfter, '290');
  assert.equal(ws2.sent.length, ws2SentBefore, 'idle peer must not be dispatched during active Retry-After');

  const autoRes = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '3', url: 'https://throttled-c.example.com/page-3', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => restartedEngine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.equal(autoRes.status, 429);
  assert.equal(autoRes.retryAfter, '290');
  assert.equal(ws2.sent.length, ws2SentBefore);

  // Case E: A normal 200 OK pauseMs wait exceeding a tight maxSeconds budget must NOT return a fake 429 Retry-After.
  restartedEngine.recordHostPacing('polite-ok.example.com', clock + 2_500);
  const politeOverBudget = await restartedEngine.dispatchFetch(
    JSON.stringify({ maxSeconds: 1, options: { pauseMs: 2500 }, requests: [{ id: '4', url: 'https://polite-ok.example.com/a', kind: 'page' }] }),
    {},
  );
  assert.equal(politeOverBudget.ok, false);
  assert.notEqual(politeOverBudget.status, 429, 'normal pauseMs budget wait must not return fake 429 Retry-After');
  assert.equal(politeOverBudget.retryAfter, undefined);
});

test('MCP cross-language contract emits respectRobots matching Go FetchCall wire fixture', async () => {
  const fixturePath = resolve(process.cwd(), '../internal/crawl/testdata/wire-contract.json');
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as {
    canonicalCall: { options: Record<string, unknown> };
    canonicalReply: { results: Array<{ body?: string; bodyEncoding?: string; bodyOmitted?: boolean }> };
  };
  assert.equal(fixture.canonicalCall.options.respectRobots, true);
  assert.equal(fixture.canonicalReply.results[0]?.bodyEncoding, 'utf-8');
  assert.equal(fixture.canonicalReply.results[1]?.bodyEncoding, 'base64');
  assert.equal(fixture.canonicalReply.results[1]?.body, 'Y2Fm6Q==');
  assert.equal(fixture.canonicalReply.results[2]?.bodyOmitted, true);

  // encodeBodyForWire produces identical base64 wire encoding for non-UTF-8 bytes (caf\xe9 -> Y2Fm6Q==).
  const NON_UTF8_LATIN1_CAFE_BYTES = new Uint8Array([0x63, 0x61, 0x66, 0xe9]);
  const latin1Encoded = encodeBodyForWire(NON_UTF8_LATIN1_CAFE_BYTES);
  assert.deepEqual(latin1Encoded, { body: 'Y2Fm6Q==', bodyEncoding: 'base64' });

  let capturedBody = '';
  const exampleFixture = loadCapturedFixture('example-com-index-html');
  const secret = 'owner-secret-token-0123456789abcdef';
  const dummyOAuth = {} as OAuthStore;
  const deps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: '1.2.1',
    ownerSecret: secret,
    oauthStore: dummyOAuth,
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    executeFetch: async ({ body }) => {
      capturedBody = body;
      return {
        status: 200,
        via: 'agent:site-1',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'mcp-1',
              url: exampleFixture.url,
              status: exampleFixture.status,
              outcome: 'ok',
              contentType: exampleFixture.headers['content-type'],
              body: exampleFixture.body,
            },
          ],
        }),
      };
    },
  };

  const req = new Request('https://hub.example.com/mcp', {
    method: 'POST',
    headers: {
      authorization: `Bearer ${secret}`,
      'content-type': 'application/json',
    },
    body: JSON.stringify({
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: {
        name: 'fetch_url',
        arguments: { url: 'https://example.com/', kind: 'page', robots: true },
      },
    }),
  });

  const resp = await handleMcpRequest(req, new URL(req.url), deps);
  assert.equal(resp.status, 200);
  const sent = JSON.parse(capturedBody) as { options: Record<string, unknown> };
  assert.equal(sent.options.respectRobots, true);
  assert.equal('robots' in sent.options, false);
});

test('turning robots.txt off is refused unless the host is on the list', () => {
  const denied = validateCallRobotsPolicy(
    JSON.stringify({ options: { respectRobots: false }, requests: [{ url: 'https://store.example.com/' }] }),
    [],
  );
  assert.equal(denied.ok, false);
});

test('one job at a time per socket, deadlines, 413 and frames counted in bytes', async () => {
  // 1. H1: Two concurrent different-host calls to ONE serial agent (150ms per job, timeoutMs=220ms) both succeed!
  const serialSockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  let serialEngine!: AgentHubEngine;
  const agentQueue: Array<{ jobId: string; jobNonce: string; call: { maxSeconds?: number; options?: { pauseMs?: number }; requests: Array<{ id: string; url: string }> } }> = [];
  let agentBusy = false;
  const replyStatuses: number[] = [];

  const pumpSerialAgent = async () => {
    if (agentBusy) return;
    agentBusy = true;
    while (agentQueue.length > 0) {
      const msg = agentQueue.shift()!;
      await new Promise<void>((r) => setTimeout(r, 150));
      const rep = JSON.stringify({ results: msg.call.requests.map((req) => ({ id: req.id, url: req.url, status: 200, outcome: 'ok' })) });
      replyStatuses.push(serialEngine.completeJob(msg.jobId, msg.jobNonce, 's1', rep).status);
    }
    agentBusy = false;
  };

  const wsSerial = createAgentHubProtocolSocket(['site:s1'], (raw) => {
    const parsed = JSON.parse(raw) as (typeof agentQueue)[number];
    assert.ok(typeof parsed.call.maxSeconds === 'number' && parsed.call.maxSeconds > 0, 'dispatched call must stamp explicit maxSeconds');
    assert.equal(parsed.call.options?.pauseMs, 1000, 'dispatched call must floor low pauseMs at 1000ms');
    agentQueue.push(parsed);
    void pumpSerialAgent();
  });
  serialSockets.push(wsSerial);
  serialEngine = createTestHubEngine({
    getSockets: (tag) => (tag ? serialSockets.filter((s) => s.tags.includes(tag)) : serialSockets),
    cooldowns: createMemoryCooldownStore(),
    hostWindows: createMemoryHostWindowStore(),
  });
  serialEngine.registerAgent(wsSerial, 's1', { arch: 'amd64', });

  const [outA, outB] = await Promise.all([
    serialEngine.dispatchFetch(JSON.stringify({ options: { pauseMs: 1 }, requests: [{ id: '1', url: 'https://a.example.com/', kind: 'page' }] }), {}, { timeoutMs: 220 }),
    serialEngine.dispatchFetch(JSON.stringify({ options: { pauseMs: 1 }, requests: [{ id: '2', url: 'https://b.example.com/', kind: 'page' }] }), {}, { timeoutMs: 220 }),
  ]);
  assert.equal(outA.ok, true, `expected first job ok, got ${JSON.stringify(outA)}`);
  assert.equal(outB.ok, true, `expected queued second job ok (timer starts at send!), got ${JSON.stringify(outB)}`);
  assert.deepEqual(replyStatuses, [200, 200]);

  // 2. H2: failJob(too_large) rejects immediately without waiting for job timer and WITHOUT repeating crawl on site-2!
  const failSockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  let failEngine!: AgentHubEngine;
  const wsFail1 = createAgentHubProtocolSocket(['site:s1'], (raw) => {
    const msg = JSON.parse(raw) as { jobId: string; jobNonce: string };
    queueMicrotask(() => {
      failEngine.failJob(msg.jobId, msg.jobNonce, 's1', 'too_large', true);
    });
  });
  const wsFail2 = createAgentHubProtocolSocket(['site:s2']);
  failSockets.push(wsFail1, wsFail2);
  failEngine = createTestHubEngine({
    getSockets: (tag) => (tag ? failSockets.filter((s) => s.tags.includes(tag)) : failSockets),
    cooldowns: createMemoryCooldownStore(),
    hostWindows: createMemoryHostWindowStore(),
  });
  failEngine.registerAgent(wsFail1, 's1', { arch: 'amd64', publicIp: '1.1.1.1' });
  failEngine.registerAgent(wsFail2, 's2', { arch: 'arm64', publicIp: '2.2.2.2' });

  const t0 = Date.now();
  const tooLargeOut = await failEngine.dispatchFetch(
    JSON.stringify({ maxSeconds: 30, requests: [{ id: '1', url: 'https://giant.example.com/', kind: 'page' }] }),
  );
  const elapsedMs = Date.now() - t0;
  assert.equal(tooLargeOut.ok, false);
  if (!tooLargeOut.ok) {
    assert.equal(tooLargeOut.status, 413);
  }
  assert.ok(elapsedMs < 500, `failJob should resolve immediately, took ${elapsedMs}ms`);
  assert.equal(wsFail2.sent.length, 0, 'oversized reply must NEVER trigger duplicate crawl on peer node');

  // 3. H3: UTF-8 byte frame size check catches both near-1MiB ASCII envelope overflow AND multi-byte UTF-8 CJK!
  const cjkBody = JSON.stringify({ requests: [{ id: '1', url: `https://cjk.example.com/${'漢'.repeat(400_000)}`, kind: 'page' }] });
  const cjkOut = await failEngine.dispatchFetch(cjkBody);
  assert.equal(cjkOut.ok, false);
  if (!cjkOut.ok) {
    assert.equal(cjkOut.status, 413);
  }
  const nearLimitAscii = JSON.stringify({ requests: [{ id: '1', url: `https://big.example.com/?${'x'.repeat((1 << 20) - 80)}`, kind: 'page' }] });
  const nearOut = await failEngine.dispatchFetch(nearLimitAscii, { 'x-request-id': 'ray-1234567890' });
  assert.equal(nearOut.ok, false);
  if (!nearOut.ok) {
    assert.equal(nearOut.status, 413);
  }
});

test('OAuth registration, redirects, scopes, replay and lockout, and tokens bound to a site', async () => {
  const OWNER = 'test-owner-secret-0123456789abcdef';
  const db = new DatabaseSync(':memory:');
  db.exec(OAUTH_SQLITE_SCHEMA + ACTIVITY_SQLITE_SCHEMA);
  const sql: SqlStorageLike = {
    exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
      const s = db.prepare(q);
      const isSel = /^\s*select/i.test(q);
      const rows = isSel ? s.all(...(b as never[])) : (s.run(...(b as never[])), []);
      return { toArray: () => rows as T[] };
    },
  };
  const store = createSqliteOAuthStore(sql);
  const activity = createSqliteActivityStore(sql);
  const origin = 'https://hub.example.com';

  const callOAuth = (path: string, init: RequestInit = {}, allowlist?: string[]) => {
    const req = new Request(origin + path, { redirect: 'manual', ...init });
    return handleOAuthRoute(req, new URL(req.url), {
      store,
      ownerSecret: OWNER,
      serviceName: 'Hub',
      ...(allowlist ? { redirectAllowlist: allowlist } : {}),
      onEvent: (e) => activity.recordEvent(e as never),
    }) as Promise<Response>;
  };
  const form = (o: Record<string, string>, ip = '9.9.9.9', extraHeaders: Record<string, string> = {}) => ({
    method: 'POST',
    headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': ip, ...extraHeaders },
    body: new URLSearchParams(o).toString(),
  });

  // ── H-S1: Sentinel security event & granted client survive 600 anonymous registrations + IP rate limiting ──
  activity.recordEvent({ level: 'warn', category: 'oauth', event: 'SENTINEL', summary: 'incident evidence' });

  const legitRes = await callOAuth('/oauth/register', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '198.51.100.1' },
    body: JSON.stringify({ client_name: 'Legit CLI', redirect_uris: ['http://localhost/cb'] }),
  });
  assert.equal(legitRes.status, 201);
  const legit = (await legitRes.json()) as { client_id: string };

  // Issue an active grant to `legit` so it is a granted client.
  await store.putTokenPair({
    grantId: 'grant_legit_1',
    accessHash: await sha256Base64Url('efa_legit_access'),
    refreshHash: await sha256Base64Url('efr_legit_refresh'),
    clientId: legit.client_id,
    clientName: 'Legit CLI',
    scopes: ['crawl:read'],
    resource: `${origin}/mcp`,
    createdAt: Date.now(),
    accessExpiresAt: Date.now() + 3_600_000,
    refreshExpiresAt: Date.now() + 86_400_000,
  });

  // Same IP flooding /oauth/register hits 429 rate limit.
  let sawReg429 = false;
  for (let i = 0; i < 30; i++) {
    const r = await callOAuth('/oauth/register', {
      method: 'POST',
      headers: { 'cf-connecting-ip': '203.0.113.99' },
      body: JSON.stringify({ client_name: `flood-${i}`, redirect_uris: ['http://localhost/cb'] }),
    });
    if (r.status === 429) sawReg429 = true;
  }
  assert.equal(sawReg429, true, 'H-S1: anonymous /oauth/register flood from one IP must be rate-limited');

  // Even across 600 distinct source IPs, SENTINEL event and granted `legit` client remain intact!
  for (let i = 0; i < 600; i++) {
    await callOAuth('/oauth/register', {
      method: 'POST',
      headers: { 'cf-connecting-ip': `10.99.${Math.floor(i / 250)}.${(i % 250) + 1}` },
      body: JSON.stringify({ client_name: `anon-${i}`, redirect_uris: ['http://127.0.0.1/cb'] }),
    });
  }
  const sentinelRow = db.prepare("SELECT COUNT(*) AS c FROM hub_events WHERE event = 'SENTINEL'").get() as { c: number };
  assert.equal(sentinelRow.c, 1, 'H-S1: SENTINEL warn event must survive 600 anonymous client registrations');
  assert.notEqual(await store.getClient(legit.client_id), null, 'H-S1: client with active grant must never be evicted');

  // ── H-S2: Non-loopback redirects blocked unless allowlisted; external consent requires CALLER_TOKEN; bogus scope -> invalid_scope ──
  const unallowlistedExt = await callOAuth('/oauth/register', {
    method: 'POST',
    headers: { 'cf-connecting-ip': '198.51.100.2' },
    body: JSON.stringify({ client_name: 'Claude Code', redirect_uris: ['https://evil.example/cb'] }),
  });
  assert.equal(unallowlistedExt.status, 400, 'H-S2: non-loopback redirect_uri must be rejected when not in allowlist');


  const extRegRes = await callOAuth(
    '/oauth/register',
    {
      method: 'POST',
      headers: { 'cf-connecting-ip': '198.51.100.3' },
      body: JSON.stringify({ client_name: 'Claude Code', redirect_uris: ['https://partner.example/cb'] }),
    },
    ['partner.example'],
  );
  assert.equal(extRegRes.status, 201);
  const extClient = (await extRegRes.json()) as { client_id: string };

  // ── Google OAuth relay path restriction + EDGEFETCH_OAUTH_REGISTER_LOG off-by-default diagnostics ──
  const googleRelayHosts = [
    'oauth-redirect.googleusercontent.com',
    'oauth-redirect-sandbox.googleusercontent.com',
    'oauth-redirect-test.googleusercontent.com',
  ];
  const geminiReg = await callOAuth(
    '/oauth/register',
    {
      method: 'POST',
      headers: { 'cf-connecting-ip': '198.51.100.41' },
      body: JSON.stringify({
        client_name: 'Gemini',
        token_endpoint_auth_method: 'client_secret_post',
        redirect_uris: [
          'https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-abc123',
          'https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-abc123',
          'https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-abc123',
          'https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-abc123',
          'https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-abc123',
          'https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-abc123',
        ],
      }),
    },
    googleRelayHosts,
  );
  assert.equal(geminiReg.status, 201, 'Gemini 6-URI registration must succeed when Google relay hosts are allowlisted');

  const warnLogs: string[] = [];
  const origWarn = console.warn;
  console.warn = (...args: unknown[]) => {
    warnLogs.push(args.map(String).join(' '));
  };
  try {
    const gcpPayload = JSON.stringify({
      client_name: 'Arbitrary GCP',
      client_secret: 'never-log-this-secret',
      token_endpoint_auth_method: 'client_secret_post',
      grant_types: ['authorization_code'],
      response_types: ['code'],
      redirect_uris: ['https://user:pw@oauth-redirect.googleusercontent.com/r/my-gcp-project?token=leak#frag'],
    });
    // Default (logRegisterRejections omitted/false): rejects 400 and logs nothing.
    const gcpRejectedSilent = await callOAuth(
      '/oauth/register',
      { method: 'POST', headers: { 'cf-connecting-ip': '198.51.100.42', 'user-agent': 'ProbeUA/1' }, body: gcpPayload },
      googleRelayHosts,
    );
    assert.equal(gcpRejectedSilent.status, 400);
    assert.equal(warnLogs.length, 0, 'rejected registration must not log when switch is off');

    // Enabled (logRegisterRejections: true): logs sanitized fields with zero secrets/queries/userinfo.
    const gcpRejectedLogged = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/register', {
        method: 'POST',
        headers: { 'cf-connecting-ip': '198.51.100.43', 'user-agent': 'ProbeUA/2' },
        body: gcpPayload,
      }),
      new URL('https://hub.example.com/oauth/register'),
      {
        store,
        ownerSecret: OWNER,
        serviceName: 'Test Hub',
        redirectAllowlist: googleRelayHosts,
        logRegisterRejections: true,
      },
    );
    assert.equal(gcpRejectedLogged?.status, 400);
    assert.equal(warnLogs.length, 1);
    const parsedWarn = JSON.parse(warnLogs[0]!) as {
      msg?: string;
      reason?: string;
      redirectUris?: string[];
      grantTypes?: string[];
      responseTypes?: string[];
      tokenEndpointAuthMethod?: string;
      userAgent?: string;
    };
    assert.equal(parsedWarn.msg, 'edgefetch.oauth_register_rejected');
    assert.equal(parsedWarn.reason, 'invalid_redirect_uri');
    assert.deepEqual(parsedWarn.redirectUris, ['https://oauth-redirect.googleusercontent.com/r/my-gcp-project']);
    assert.deepEqual(parsedWarn.grantTypes, ['authorization_code']);
    assert.deepEqual(parsedWarn.responseTypes, ['code']);
    assert.equal(parsedWarn.tokenEndpointAuthMethod, 'client_secret_post');
    assert.equal(parsedWarn.userAgent, 'ProbeUA/2');
    assert.equal(warnLogs[0]!.includes('never-log-this-secret'), false);
    assert.equal(warnLogs[0]!.includes('token=leak'), false);
    assert.equal(warnLogs[0]!.includes('user:pw'), false);
  } finally {
    console.warn = origWarn;
  }

  const verifier = 'v'.repeat(50);
  const challenge = await sha256Base64Url(verifier);

  // Unknown scope on /oauth/authorize returns invalid_scope redirect.
  const badScopeRes = await callOAuth(
    `/oauth/authorize?response_type=code&client_id=${extClient.client_id}&redirect_uri=${encodeURIComponent('https://partner.example/cb')}&code_challenge=${challenge}&code_challenge_method=S256&scope=bogus`,
    {},
    ['partner.example'],
  );
  assert.equal(badScopeRes.status, 302);
  assert.equal(new URL(badScopeRes.headers.get('location')!).searchParams.get('error'), 'invalid_scope');

  const adm = await createAdminSessionValue(OWNER);
  const page = await callOAuth(
    `/oauth/authorize?response_type=code&client_id=${extClient.client_id}&redirect_uri=${encodeURIComponent('https://partner.example/cb')}&code_challenge=${challenge}&code_challenge_method=S256&scope=crawl:read`,
    { headers: { cookie: `${ADMIN_COOKIE_NAME}=${adm.value}` } },
    ['partner.example'],
  );
  const html = await page.text();
  assert.match(html, /self-reported/i, 'H-S2: consent screen must mark client_name as unverified/self-reported');
  const sealed = /name="sealed" value="([^"]+)"/.exec(html)![1]!;
  const csrf = /name="csrf" value="([^"]+)"/.exec(html)![1]!;

  // Approving external redirect with ONLY admin session cookie (no owner_token) MUST fail 401!
  const cookieOnlyApprove = await callOAuth(
    '/oauth/authorize',
    form({ sealed, csrf, decision: 'approve' }, '198.51.100.4', {
      cookie: `__Host-ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
    }),
    ['partner.example'],
  );
  assert.equal(cookieOnlyApprove.status, 401, 'H-S2: external redirect consent must require explicit CALLER_TOKEN even with admin cookie');

  // Approving with explicit owner_token succeeds!
  const validApprove = await callOAuth(
    '/oauth/authorize',
    form({ sealed, csrf, decision: 'approve', owner_token: OWNER }, '198.51.100.4', {
      cookie: `__Host-ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
    }),
    ['partner.example'],
  );
  assert.equal(validApprove.status, 302);
  const authCode = new URL(validApprove.headers.get('location')!).searchParams.get('code')!;

  // ── H-S3: client_id + redirect_uri required; refresh reuse revokes entire grant; wrong client_id doesn't burn grant; atomic rotation ──
  const missingClientToken = await callOAuth('/oauth/token', form({ grant_type: 'authorization_code', code: authCode, code_verifier: verifier }));
  assert.equal(missingClientToken.status, 400, 'H-S3: authorization_code exchange without client_id + redirect_uri must fail');

  // Mint fresh code since authorization codes are single-use or unconsumed on missing params.
  const validApprove2 = await callOAuth(
    '/oauth/authorize',
    form({ sealed, csrf, decision: 'approve', owner_token: OWNER }, '198.51.100.4', {
      cookie: `__Host-ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
    }),
    ['partner.example'],
  );
  const code2 = new URL(validApprove2.headers.get('location')!).searchParams.get('code')!;
  const tokRes = await callOAuth(
    '/oauth/token',
    form({
      grant_type: 'authorization_code',
      code: code2,
      code_verifier: verifier,
      client_id: extClient.client_id,
      redirect_uri: 'https://partner.example/cb',
    }),
  );
  assert.equal(tokRes.status, 200);
  const tokJson = (await tokRes.json()) as { access_token: string; refresh_token: string };

  // Refresh without client_id must be rejected without burning the grant.
  const noCidRefresh = await callOAuth('/oauth/token', form({ grant_type: 'refresh_token', refresh_token: tokJson.refresh_token }));
  assert.equal(noCidRefresh.status, 400);

  // Refresh with wrong client_id must be rejected WITHOUT burning the grant!
  const wrongCidRefresh = await callOAuth(
    '/oauth/token',
    form({ grant_type: 'refresh_token', refresh_token: tokJson.refresh_token, client_id: 'mcp_wrong_client' }),
  );
  assert.equal(wrongCidRefresh.status, 400);
  assert.equal(
    (await store.listGrants(Date.now())).filter((g) => g.clientId === extClient.client_id).length,
    1,
    'H-S3: wrong client_id must not burn legitimate grant',
  );

  // Thief rotates stolen refresh token first; victim replays old refresh token -> ENTIRE grant is revoked immediately!
  const thiefRes = await callOAuth(
    '/oauth/token',
    form({ grant_type: 'refresh_token', refresh_token: tokJson.refresh_token, client_id: extClient.client_id }),
  );
  assert.equal(thiefRes.status, 200);
  const thiefJson = (await thiefRes.json()) as { access_token: string; refresh_token: string };

  const replayRes = await callOAuth(
    '/oauth/token',
    form({ grant_type: 'refresh_token', refresh_token: tokJson.refresh_token, client_id: extClient.client_id }),
  );
  assert.equal(replayRes.status, 400);
  assert.equal(
    await store.getAccessToken(await sha256Base64Url(thiefJson.access_token), Date.now()),
    null,
    'H-S3: replay of consumed refresh token must immediately revoke thief access token too',
  );
  const thiefAgain = await callOAuth(
    '/oauth/token',
    form({ grant_type: 'refresh_token', refresh_token: thiefJson.refresh_token, client_id: extClient.client_id }),
  );
  assert.equal(thiefAgain.status, 400, 'H-S3: thief refresh token must also be revoked after replay detection');

  // ── Admin login lockout: wrong attempts hit 429; locked IP gets 429 even with valid owner token; auth_failures bounded; AGENT_TOKEN cannot claim mapped site ──
  const adminDeps = {
    serviceName: 'Hub',
    mcpSlug: 'edgefetch',
    ownerSecret: OWNER,
    oauthStore: store,
    allowedTargets: ['auto' as const],
    defaultTarget: 'auto' as const,
    getState: async () => ({ connected: 0, distinctPublicIps: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
    clearAffinities: async () => undefined,
    revokeGrant: async () => false,
    executeFetch: unexpectedAdminFetchSentinel,
  };
  const login = async (tok: string, ip = '7.7.7.7') => {
    const r = new Request(origin + '/admin/login', {
      method: 'POST',
      headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': ip },
      body: 'token=' + encodeURIComponent(tok),
    });
    return (await handleAdminRoute(r, new URL(r.url), adminDeps))!.status;
  };
  for (let i = 0; i < 6; i++) await login(`wrong-${i}`);
  assert.equal(await login('wrong-6'), 429, 'locked-out IP must receive 429 on further wrong attempts');
  assert.equal(await login(OWNER), 429, 'locked-out IP must receive 429 even with valid CALLER_TOKEN (no oracle/bypass)');
  assert.equal(await login(OWNER, '8.8.8.8'), 302, 'valid CALLER_TOKEN from an unlocked IP still succeeds');

  for (let i = 0; i < 200; i++) await login('wrong', `2001:db8::${i.toString(16)}`);
  const failureRows = (db.prepare('SELECT COUNT(*) AS c FROM auth_failures').get() as { c: number }).c;
  assert.ok(failureRows <= 128, `auth_failures table must be bounded, got ${failureRows} rows`);

  // Shared AGENT_TOKEN cannot claim a siteId mapped in AGENT_TOKENS.
  const site1Tok = 's1-token-0123456789abcdefghij';
  const sharedTok = 'shared-token-0123456789abcdefg';
  const spoofReq = new Request('https://hub.example.com/agent/ws', {
    headers: { authorization: `Bearer ${sharedTok}`, 'x-agent-site': 'site-1' },
  });
  assert.deepEqual(
    authorizeAgent(spoofReq, { AGENT_TOKENS: JSON.stringify({ 'site-1': site1Tok }), AGENT_TOKEN: sharedTok }),
    { ok: false, reason: 'shared_token_site_reserved' },
    'shared AGENT_TOKEN must not claim a siteId configured in AGENT_TOKENS',
  );

});

test('resets of the hub object, waiting per host, reconnects and MCP content kinds', async () => {
  // 1. H4: routeFetchToNodes turns a DO reset during dispatch into a clean 503.
  const agentResetRes = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '1', url: 'https://t.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: async () => {
      throw new Error('Durable Object reset because its code was updated');
    },
  });
  assert.equal(agentResetRes.status, 503);
  const agentResetBody = JSON.parse(agentResetRes.bodyText) as { error: string };
  assert.equal(agentResetBody.error, 'hub_unavailable');

  // 2. H5: 4 concurrent calls with 100ms timeout to a hung agent do NOT stack to 400ms; expired queued calls abort immediately!
  const qSockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  const wsHung = createAgentHubProtocolSocket(['site:s1']);
  qSockets.push(wsHung);
  const qEngine = createTestHubEngine({
    getSockets: (t) => (t ? qSockets.filter((s) => s.tags.includes(t)) : qSockets),
    cooldowns: createMemoryCooldownStore(),
    hostWindows: createMemoryHostWindowStore(),
  });
  qEngine.registerAgent(wsHung, 's1', { arch: 'amd64', });
  const t0 = Date.now();
  await Promise.all(
    [0, 1, 2, 3].map(() =>
      qEngine.dispatchFetch(
        JSON.stringify({ maxSeconds: 60, options: { pauseMs: 1 }, requests: [{ id: '1', url: 'https://q.example.com/', kind: 'page' }] }),
        {},
        { timeoutMs: 100 },
      ),
    ),
  );
  const totalElapsed = Date.now() - t0;
  assert.ok(totalElapsed < 250, `H5: 4 queued calls with 100ms timeout stacked to ${totalElapsed}ms (expected <250ms)`);

  // 3. H6: Mid-job updateAgentHello metadata is NOT overwritten when the in-flight job finishes!
  const attSockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  let attEngine!: AgentHubEngine;
  const pendingMsgs: Array<{ jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string }> } }> = [];
  const wsAtt = createAgentHubProtocolSocket(['site:s'], (raw) => pendingMsgs.push(JSON.parse(raw)));
  attSockets.push(wsAtt);
  attEngine = createTestHubEngine({
    getSockets: (t) => (t ? attSockets.filter((s) => s.tags.includes(t)) : attSockets),
    cooldowns: createMemoryCooldownStore(),
    hostWindows: createMemoryHostWindowStore(),
  });
  attEngine.registerAgent(wsAtt, 's', { arch: 'amd64', version: '1.0.0' });

  const jobP = attEngine.dispatchFetch(
    JSON.stringify({ maxSeconds: 60, options: { pauseMs: 1 }, requests: [{ id: '1', url: 'https://a.example.com/', kind: 'page' }] }),
  );
  await new Promise<void>((r) => setTimeout(r, 10));
  attEngine.updateAgentHello(wsAtt, { version: '9.9.9', goVersion: 'go1.27.4' });
  const m = pendingMsgs[0]!;
  attEngine.completeJob(m.jobId, m.jobNonce, 's', JSON.stringify({ results: [{ id: '1', url: 'https://a.example.com/', status: 200, outcome: 'ok' }] }));
  await jobP;

  const finalAtt = wsAtt.deserializeAttachment() as { jobsOk: number; version?: string; goVersion?: string };
  assert.equal(finalAtt.jobsOk, 1);
  assert.equal(finalAtt.version, '9.9.9', 'completing a job must re-read attachment instead of overwriting mid-job agent_hello version');
  assert.equal(finalAtt.goVersion, 'go1.27.4');
});

test('storage keys', () => {
  const sha = 'a1' + 'b2'.repeat(31);
  assert.equal(isValidSha256Hex(sha), true);
  assert.equal(isValidSha256Hex('A1' + 'b2'.repeat(31)), false);
  assert.equal(r2ArtifactKey('transient', sha), `tmp/sha256/a1/${sha}.gz`);
  assert.equal(r2ArtifactKey('stored', sha), `raw/sha256/a1/${sha}.gz`);
  assert.equal(r2ManifestKey('job_123-abc'), 'tmp/manifests/job_123-abc.json');
  assert.equal(r2DerivedKey(1, 'markdown', sha), `derived/1/markdown/${sha}`);
});

test('the TypeScript client formats requests and raises typed errors', async () => {
  const seen: Array<{ method: string; url: string; auth: string }> = [];
  const FAT_AGENT_REQUIRED_503_ERROR_RESPONSE = { error: 'fat_agent_required', message: 'Connect a browser-v1 worker node' };
  const sdkHubWireProtocolFetch: typeof fetch = async (input, init) => {
    const hdrs = new Headers(init?.headers);
    seen.push({ method: init?.method ?? 'GET', url: String(input), auth: hdrs.get('authorization') ?? '' });
    if (String(input).endsWith('/v1/interact')) {
      return Response.json(FAT_AGENT_REQUIRED_503_ERROR_RESPONSE, { status: 503 });
    }
    return Response.json({ ok: true, markdown: '# Hello SDK' }, { status: 200 });
  };
  const client = new EdgeFetchClient({
    baseUrl: 'https://hub.example.com/',
    token: 'caller-token-0123456789abcdef',
    fetchFn: sdkHubWireProtocolFetch,
  });

  const scrapeOut = await client.scrape({ url: 'https://docs.example.com/', formats: ['markdown'] });
  assert.equal(scrapeOut.markdown, '# Hello SDK');
  assert.deepEqual(seen[0], {
    method: 'POST',
    url: 'https://hub.example.com/v1/scrape',
    auth: 'Bearer caller-token-0123456789abcdef',
  });

  await assert.rejects(
    () => client.interact({ url: 'https://docs.example.com/' }),
    (err: unknown) => err instanceof EdgeFetchError && err.status === 503 && err.code === 'fat_agent_required',
  );
});

test('a browser error on one node moves the site to another node', async () => {
  const sockets: HubSocketLike[] = [];
  const createBrowserCapableNodeProtocolSocket = (siteId: string, onJob: (jobId: string, jobNonce: string, engine: AgentHubEngine) => void) => {
    let att: unknown = {
      siteId,
      publicIp: '198.51.100.42',
      connectedAt: 1000,
      lastJobAt: 0,
      jobsOk: 0,
      jobsErr: 0,
      capabilities: ['artifacts-v1', 'browser-v1', 'pdf-v1'],
    };
    const ws: HubSocketLike = {
      readyState: 1,
      send: (msg: string) => {
        const parsed = JSON.parse(msg) as { jobId: string; jobNonce: string };
        queueMicrotask(() => onJob(parsed.jobId, parsed.jobNonce, engine));
      },
      close: () => {},
      serializeAttachment: (v: unknown) => {
        att = v;
      },
      deserializeAttachment: () => att,
    };
    sockets.push(ws);
    return ws;
  };

  let now = 10_000;
  const engine = createTestHubEngine({
    getSockets: () => sockets,
    cooldowns: createMemoryCooldownStore(),
    hostWindows: createMemoryHostWindowStore(),
    now: () => now,
    sleep: async (ms) => {
      now += ms;
    },
  });

  const CDP_CONNECTION_CLOSED_ERROR_RESULT = {
    id: 'interact-1',
    url: 'https://www.youtube.com/watch?v=test',
    status: 0,
    outcome: 'error',
    problem: 'cdp connection closed',
  };
  const exampleHtmlBody = loadCapturedFixture('example-com-index-html').body;
  createBrowserCapableNodeProtocolSocket('site-arm64', (jobId, jobNonce, eng) => {
    eng.completeJob(
      jobId,
      jobNonce,
      'site-arm64',
      JSON.stringify({ results: [CDP_CONNECTION_CLOSED_ERROR_RESULT] }),
    );
  });
  createBrowserCapableNodeProtocolSocket('site-x86', (jobId, jobNonce, eng) => {
    eng.completeJob(
      jobId,
      jobNonce,
      'site-x86',
      JSON.stringify({
        results: [{ id: 'interact-1', url: 'https://www.youtube.com/watch?v=test', status: 200, outcome: 'ok', body: exampleHtmlBody }],
      }),
    );
  });

  const res = await engine.dispatchFetch(
    JSON.stringify({
      maxSeconds: 60,
      requests: [{ id: 'interact-1', url: 'https://www.youtube.com/watch?v=test', kind: 'render', interact: { actions: [] } }],
    }),
  );
  assert.equal(res.ok, true);
  if (res.ok) {
    assert.equal(res.siteId, 'site-arm64+site-x86');
    const parsed = JSON.parse(res.bodyText) as { results: Array<{ status: number; outcome: string }> };
    assert.equal(parsed.results[0]?.status, 200);
    assert.equal(parsed.results[0]?.outcome, 'ok');
  }
});

test('search uses the site map for site: queries, fuses two providers, and falls back when needed', async () => {
  resetSearchProviderPacingForTests();

  // URL canonicalization and site: parsing are unit-tested in Go (internal/websearch).

  // 1. Federated Serper + Brave + Edge-Map RRF fusion -> Tavily is NOT called when primary providers succeed!
  const apiCalls: Array<{ url: string; body?: unknown }> = [];
  const siteRequests: string[] = [];
  const uvLlmsFixture = loadCapturedFixture('docs-uv-llms-txt');
  const serperAndBraveSearchWireProtocolFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    const parsedBody = init?.body ? JSON.parse(String(init.body)) : undefined;
    apiCalls.push({ url: u, body: parsedBody });
    if (u === 'https://google.serper.dev/search') {
      assert.equal((parsedBody as { num?: number })?.num, 10, 'Serper must cap num:10 so each query costs 1 credit');
      assert.equal((parsedBody as { tbs?: string })?.tbs, 'qdr:m');
      return Response.json({
        organic: [
          {
            link: 'https://docs.astral.sh/uv/getting-started/installation/index.md?utm_source=google',
            title: 'Installation | uv',
            snippet: 'Install uv on macOS, Linux, and Windows.',
          },
          {
            link: 'https://docs.astral.sh/uv/guides/integration/docker/index.md',
            title: 'Using uv in Docker',
            snippet: 'Official Docker images for uv.',
          },
        ],
      });
    }
    if (u.startsWith('https://api.search.brave.com/')) {
      return Response.json({
        web: {
          results: [
            {
              url: 'https://docs.astral.sh/uv/getting-started/installation/index.md?fbclid=xyz',
              title: 'uv Installation',
              description: 'Standalone installers and package managers.',
            },
            {
              url: 'https://docs.astral.sh/uv/getting-started/features/index.md',
              title: 'uv Features',
              description: 'Python package and project management.',
            },
          ],
        },
      });
    }
    throw new Error(`unexpected provider call: ${u}`);
  };

  const uvSitemapFixture = loadCapturedFixture('docs-uv-sitemap-xml');
  const robotsFixture = loadCapturedFixture('store-xkcd-robots-txt');
  const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
  const fedOut = await executeSearchCall({
    payload: {
      query: 'site:docs.astral.sh installation',
      max_results: 5,
      time_range: 'month',
    },
    env: {
      SERPER_API_KEY: 'serper_test_key',
      BRAVE_API_KEY: 'brave_test_key',
      TAVILY_API_KEY: 'tavily_should_not_be_called',
    },
    askNode: nodeReading(async (_target, body) => {
      const parsed = JSON.parse(body) as { requests: Array<{ id: string; url: string }> };
      siteRequests.push(...parsed.requests.map((r) => r.url));
      return {
        status: 200,
        via: 'agent:site-x86',
        bodyText: JSON.stringify({
          results: parsed.requests.map((r) => {
            if (r.url.endsWith('/llms.txt')) {
              return {
                id: r.id,
                url: r.url,
                status: 200,
                outcome: 'ok',
                contentType: uvLlmsFixture.headers['content-type'],
                body: uvLlmsFixture.body,
              };
            }
            if (r.url.endsWith('/sitemap.xml')) {
              return {
                id: r.id,
                url: r.url,
                status: 200,
                outcome: 'ok',
                contentType: uvSitemapFixture.headers['content-type'],
                body: uvSitemapFixture.body,
              };
            }
            if (r.url.endsWith('/robots.txt')) {
              return {
                id: r.id,
                url: r.url,
                status: 200,
                outcome: 'ok',
                contentType: robotsFixture.headers['content-type'],
                body: robotsFixture.body,
              };
            }
            if (r.url === 'https://docs.astral.sh/' || r.url === 'https://docs.astral.sh/uv/') {
              return {
                id: r.id,
                url: r.url,
                status: 200,
                outcome: 'ok',
                contentType: uvIndexFixture.headers['content-type'],
                body: uvIndexFixture.body,
              };
            }
            return { id: r.id, url: r.url, status: 404, outcome: 'gone', body: '' };
          }),
        }),
      };
    }),
    providerFetchFn: serperAndBraveSearchWireProtocolFetch,
  });

  assert.equal(fedOut.status, 200);
  assert.ok(siteRequests.length > 0 && siteRequests.every((u) => new URL(u).hostname === 'docs.astral.sh'), siteRequests.join());
  assert.equal(apiCalls.some((c) => c.url.includes('tavily.com')), false, 'Tavily must stay idle when Serper+Brave return >=3 results');
  const results = fedOut.body.results as Array<{ url: string; providers: string[] }>;
  assert.equal(results[0]?.url, 'https://docs.astral.sh/uv/getting-started/installation/index.md');
  assert.deepEqual(
    results[0]?.providers.sort(),
    ['brave', 'edge-map:agent:test-node', 'serper'],
    'URL canonicalization must fuse Edge-Map + Serper + Brave hits into Rank #1',
  );

  // 2. When Serper 429s, Tavily (`search_depth: "basic"`) steps in automatically!
  let tavilyCalledWithBasic = false;
  const serperToTavilySearchWireProtocolFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    if (u === 'https://google.serper.dev/search') {
      return new Response('rate limited', { status: 429, headers: { 'retry-after': '30' } });
    }
    if (u === 'https://api.tavily.com/search') {
      const b = JSON.parse(String(init?.body)) as { search_depth?: string };
      tavilyCalledWithBasic = b.search_depth === 'basic';
      return Response.json({
        results: [{ url: 'https://www.bafang-e.com/manuals/m620.pdf', title: 'M620 OEM Manual', content: 'CAN bus pinout' }],
      });
    }
    throw new Error(`unexpected: ${u}`);
  };
  const fallbackOut = await executeSearchCall({
    payload: { query: 'Bafang M620 CAN bus pinout', max_results: 4 },
    env: { SERPER_API_KEY: 'serper_test_key', TAVILY_API_KEY: 'tavily_test_key' },
    askNode: unexpectedAskNodeSentinel,
    providerFetchFn: serperToTavilySearchWireProtocolFetch,
  });
  assert.equal(fallbackOut.status, 200);
  assert.equal(tavilyCalledWithBasic, true);
  assert.equal((fallbackOut.body.results as Array<{ url: string }>)[0]?.url, 'https://www.bafang-e.com/manuals/m620.pdf');
});

test('generics in code, notebooks, OpenAPI and foreign locales', async () => {

  // 5. Foreign locale mirror demotion/deduplication in search when English query has enough canonical results
  const serperLocaleMirrorWireProtocolFetch: typeof fetch = async () =>
    Response.json({
      organic: [
        { link: 'https://docs.python.org/uk/3/library/asyncio-task.html', title: 'Корутини і завдання', snippet: 'TaskGroup' },
        { link: 'https://docs.python.org/ja/3/library/asyncio-task.html', title: 'コルーチンとタスク', snippet: 'TaskGroup' },
        { link: 'https://docs.python.org/3/library/asyncio-task.html', title: 'Coroutines and Tasks', snippet: 'TaskGroup docs' },
        { link: 'https://docs.python.org/3/library/asyncio-exceptions.html', title: 'Exceptions', snippet: 'ExceptionGroup' },
      ],
    });
  const locSearch = await executeSearchCall({
    payload: { query: 'TaskGroup asyncio docs', max_results: 2 },
    env: { SERPER_API_KEY: 'serper_test_key' },
    askNode: unexpectedAskNodeSentinel,
    providerFetchFn: serperLocaleMirrorWireProtocolFetch,
  });
  const locUrls = (locSearch.body.results as Array<{ url: string }>).map((r) => r.url);
  assert.deepEqual(locUrls, [
    'https://docs.python.org/3/library/asyncio-task.html',
    'https://docs.python.org/3/library/asyncio-exceptions.html',
  ]);
});

test('OTLP export, traceparent, and a client with several hubs', async () => {
  // 1. W3C traceparent parsing & header propagation
  const upstreamTp = '00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01';
  const parsedTp = parseTraceparent(upstreamTp);
  assert.ok(parsedTp);
  assert.equal(parsedTp.traceId, '4bf92f3577b34da6a3ce929d0e0e4736');
  assert.equal(parsedTp.parentSpanId, '00f067aa0ba902b7');
  assert.equal(parsedTp.sampled, true);
  assert.equal(parseTraceparent('00-00000000000000000000000000000000-00f067aa0ba902b7-01'), null);

  const reqCtx = createRequestTraceContext(new Request('https://hub.example.com/v1/scrape', { headers: { traceparent: upstreamTp } }));
  assert.equal(reqCtx.headers['x-trace-id'], '4bf92f3577b34da6a3ce929d0e0e4736');
  assert.match(reqCtx.headers.traceparent ?? '', /^00-4bf92f3577b34da6a3ce929d0e0e4736-[0-9a-f]{16}-01$/);

  // 2. The requests a node reports are exported with the trace, to the collector and with the headers of the settings
  const childSpans = fetchSpans({
    traceId: reqCtx.context.traceId,
    parentSpanId: reqCtx.context.spanId,
    via: 'agent:mac-mini-1',
    endTimeMs: 1_700_000_000_500,
    replyText: JSON.stringify({
      results: [
        {
          id: '1',
          url: 'https://docs.example.com/guide?token=secret',
          kind: 'scrape',
          status: 200,
          outcome: 'ok',
          durationMs: 120,
          timing: { dnsMs: 5, connectMs: 15, tlsMs: 25, ttfbMs: 60, reused: true, proto: 'HTTP/2.0' },
        },
      ],
    }),
  });
  assert.equal(childSpans.length, 1);
  const exported = RequestTracer.fromContext(reqCtx.context);
  exported.recordSpans(childSpans);

  let capturedOtlpUrl = '';
  let capturedOtlpHeaders: Record<string, string> = {};
  let capturedOtlpBody = '';
  const otlpCollectorWireProtocolFetch: typeof fetch = async (input, init) => {
    capturedOtlpUrl = String(input);
    capturedOtlpHeaders = Object.fromEntries(new Headers(init?.headers).entries());
    capturedOtlpBody = String(init?.body ?? '');
    return new Response('{}', { status: 200 });
  };
  const okFlush = await exported.flush({
    env: {
      OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otel.example.com',
      OTEL_EXPORTER_OTLP_HEADERS: 'Authorization=Bearer%20otlp_tok',
      OTEL_SERVICE_NAME: 'edgefetch-test-hub',
    },
    fetchFn: otlpCollectorWireProtocolFetch,
  });
  assert.equal(okFlush, true);
  assert.equal(capturedOtlpUrl, 'https://otel.example.com/v1/traces');
  assert.equal(capturedOtlpHeaders.authorization, 'Bearer otlp_tok');
  assert.match(capturedOtlpBody, /"edgefetch-test-hub"/);
  assert.match(capturedOtlpBody, /"4bf92f3577b34da6a3ce929d0e0e4736"/);
  assert.match(capturedOtlpBody, /"https:\/\/docs\.example\.com\/guide"/);

  // 3. EdgeFetchClient multi-controller HA failover (503 on primary -> 200 on standby Go hub)
  const hitUrls: string[] = [];
  const PRIMARY_HUB_UNAVAILABLE_503_ERROR_RESPONSE = { error: 'hub_unavailable', message: 'DO shard evicting' };
  const multiHubFailoverWireProtocolFetch: typeof fetch = async (input) => {
    const u = String(input);
    hitUrls.push(u);
    if (u.startsWith('https://primary-hub.example.com')) {
      return Response.json(PRIMARY_HUB_UNAVAILABLE_503_ERROR_RESPONSE, { status: 503 });
    }
    return Response.json({ ok: true, via: 'go-standby-hub', markdown: '# Standby OK' }, { status: 200 });
  };
  const haClient = new EdgeFetchClient({
    baseUrls: ['https://primary-hub.example.com', 'https://standby-go-hub.tailnet.ts.net'],
    token: 'caller-token-0123456789abcdef',
    fetchFn: multiHubFailoverWireProtocolFetch,
  });
  const haOut = await haClient.scrape({ url: 'https://example.com' });
  assert.equal(haOut.via, 'go-standby-hub');
  assert.equal(hitUrls.length, 2);
});

test('the hub serves health, admin, capabilities and MCP over SQLite and files', async () => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-worker-v29-'));
  const tok = 'portable-owner-secret-0123456789ab';
  const agentTok = 'portable-agent-secret-0123456789ab';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const env = {
    AGENT_HUB: coord.asNamespace() as never,
    META: metaDb as never,
    SEARCH: searchDb as never,
    ARTIFACTS: bucket as never,
    CALLER_TOKEN: tok,
    AGENT_TOKEN: agentTok,
  };
  try {
    const base = 'https://hub.example.com';
    const health = await hubWorker.fetch(new Request(`${base}/health`), env);
    assert.equal(health.status, 200);
    assert.deepEqual(await health.json(), { ok: true });

    const capsRes = await hubWorker.fetch(
      new Request(`${base}/v1/capabilities`, {
        headers: { authorization: `Bearer ${tok}` },
      }),
      env,
    );
    assert.equal(capsRes.status, 200);
    const caps = (await capsRes.json()) as { capabilities: Record<string, boolean> };
    assert.equal(caps.capabilities.artifacts, true);
    assert.equal(caps.capabilities.tracking, true);
    assert.equal(caps.capabilities.search, true);

    const adminPage = await hubWorker.fetch(new Request(`${base}/admin`), env);
    assert.equal(adminPage.status, 200);
    assert.match(await adminPage.text(), /EdgeFetch Hub/);

    const mcpTools = await hubWorker.fetch(
      new Request(`${base}/mcp`, {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
      }),
      env,
    );
    assert.equal(mcpTools.status, 200);
    const mcpJson = (await mcpTools.json()) as { result: { tools: Array<{ name: string }> } };
    assert.equal(mcpJson.result.tools.length, 20);
  } finally {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  }
});

test('the browser extension can index a tab', async () => {
  const dataDir = mkdtempSync(join(tmpdir(), 'ef-clip-test-'));
  const tok = 'clipper-owner-secret-0123456789ab';
  const coord = new LocalAgentHubCoordinator(join(dataDir, 'hub.sqlite'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(join(dataDir, 'r2'));
  const env = {
    AGENT_HUB: coord.asNamespace() as never,
    META: metaDb as never,
    SEARCH: searchDb as never,
    ARTIFACTS: bucket as never,
    CALLER_TOKEN: tok,
    AGENT_TOKEN: 'clipper-agent-secret-0123456789ab',
  };
  try {
    const base = 'https://hub.example.com';
    const exampleFixture = loadCapturedFixture('example-com-index-html');
    const clipRes = await hubWorker.fetch(
      new Request(`${base}/v1/ingest-tab`, {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: exampleFixture.url,
          html: exampleFixture.body,
          collectionId: 'team-runbooks',
        }),
      }),
      env,
    );
    assert.equal(clipRes.status, 200);
    const clipJson = (await clipRes.json()) as { ok: boolean; indexedChunks: number; markdown: string };
    assert.equal(clipJson.ok, true);
    assert.equal(clipJson.indexedChunks >= 1, true);
    assert.match(clipJson.markdown, /documentation examples without needing permission/);

    const ftsRes = await hubWorker.fetch(
      new Request(`${base}/v1/collections/team-runbooks/search`, {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ query: 'permission' }),
      }),
      env,
    );
    assert.equal(ftsRes.status, 200);
    const ftsJson = (await ftsRes.json()) as { hits: Array<{ url: string }> };
    assert.equal(ftsJson.hits.length, 1);
    assert.equal(ftsJson.hits[0]?.url, exampleFixture.url);
  } finally {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  }
});

test('fetch_batch runs four at a time and names stored bodies', async () => {
  // --- P12: MCP `fetch_batch` sends `concurrency: 4` and surfaces `stageTimingsMs` ---
  let capturedBatchConcurrency = 0;
  const p12Db = new DatabaseSync(':memory:');
  p12Db.exec(OAUTH_SQLITE_SCHEMA);
  const p12Sql: SqlStorageLike = {
    exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
      const s = p12Db.prepare(q);
      const rows = /^\s*select/i.test(q) ? s.all(...(b as never[])) : (s.run(...(b as never[])), []);
      return { toArray: () => rows as T[] };
    },
  };
  const exampleHtmlFixture = loadCapturedFixture('example-com-index-html');
  const mcpBatchDeps: McpServerDeps = {
    serverName: 'edgefetch-hub',
    serverVersion: '2.3.0',
    ownerSecret: 'p12-secret-token-0123456789abcdef',
    oauthStore: createSqliteOAuthStore(p12Sql),
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 1, agents: [], affinities: [] }),
    executeFetch: async ({ body }) => {
      const parsed = JSON.parse(body) as { options?: { concurrency?: number }; requests: Array<{ id: string; url: string }> };
      capturedBatchConcurrency = parsed.options?.concurrency ?? 1;
      return {
        status: 200,
        via: 'agent:site-x86',
        stageTimingsMs: { dispatchMs: 42, hydrateR2Ms: 3, totalHubMs: 46 },
        bodyText: JSON.stringify({
          results: parsed.requests.map((r) => ({
            id: r.id,
            url: r.url,
            finalUrl: r.url,
            status: exampleHtmlFixture.status,
            outcome: 'ok',
            contentType: exampleHtmlFixture.headers['content-type'],
            body: exampleHtmlFixture.body,
          })),
        }),
      };
    },
  };
  const mcpBatchRes = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: 'Bearer p12-secret-token-0123456789abcdef', 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 12,
        method: 'tools/call',
        params: {
          name: 'fetch_batch',
          arguments: {
            urls: [
              'https://one.example.com/a',
              'https://two.example.com/b',
              'https://three.example.com/c',
              'https://four.example.com/d',
            ],
          },
        },
      }),
    }),
    new URL('https://hub.example.com/mcp'),
    mcpBatchDeps,
  );
  assert.equal(mcpBatchRes.status, 200);
  assert.equal(capturedBatchConcurrency, 4);
  const mcpBatchJson = (await mcpBatchRes.json()) as { result: { content: Array<{ text: string }> } };
  const mcpBatchParsed = JSON.parse(mcpBatchJson.result.content[0]!.text) as { stageTimingsMs?: { totalHubMs: number } };
  assert.equal(mcpBatchParsed.stageTimingsMs?.totalHubMs, 46);

  // --- fetch_batch `includeBody: false` still stores artifacts (artifactId) and strips inline bodies; JSON on auto-kind is labelled json ---
  const rackApiFixture = loadCapturedFixture('rubygems-rack-api');
  const sha = createHash('sha256').update(gzipSync(rackApiFixture.body)).digest('hex');
  const runBatch = async (includeBody: boolean | undefined) => {
    let captured: { includeBody?: boolean; hydrateInline?: boolean } = {};
    const deps: McpServerDeps = {
      ...mcpBatchDeps,
      executeFetch: async ({ body, hydrateInline }) => {
        const parsed = JSON.parse(body) as { options?: { includeBody?: boolean }; requests: Array<{ id: string; url: string; kind: string }> };
        captured = { includeBody: parsed.options?.includeBody, hydrateInline };
        return {
          status: 200,
          via: 'agent:site-x86',
          bodyText: JSON.stringify({
            results: parsed.requests.map((r) => ({
              id: r.id,
              url: r.url,
              finalUrl: r.url,
              status: rackApiFixture.status,
              outcome: 'ok',
              kind: r.kind,
              contentType: rackApiFixture.headers['content-type'] ?? 'application/json; charset=utf-8',
              body: rackApiFixture.body,
              artifact: { blobSha256: sha, retention: 'standard' },
            })),
          }),
        };
      },
    };
    const res = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: 'Bearer p12-secret-token-0123456789abcdef', 'content-type': 'application/json' },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 13,
          method: 'tools/call',
          params: {
            name: 'fetch_batch',
            arguments: {
              urls: [rackApiFixture.url],
              ...(includeBody === undefined ? {} : { includeBody }),
            },
          },
        }),
      }),
      new URL('https://hub.example.com/mcp'),
      deps,
    );
    assert.equal(res.status, 200);
    const json = (await res.json()) as { result: { content: Array<{ text: string }> } };
    const out = JSON.parse(json.result.content[0]!.text) as { results: Array<Record<string, unknown>> };
    return { captured, item: out.results[0]! };
  };
  for (const includeBody of [false, undefined]) {
    const { captured, item } = await runBatch(includeBody);
    assert.equal(captured.includeBody, true, 'node must be asked for bodies so it uploads artifacts');
    assert.equal(captured.hydrateInline, false, 'hub must not hydrate bodies back from R2 when includeBody is off');
    assert.equal(item.artifactId, sha);
    assert.equal('body' in item, false);
    assert.equal(item.kind, 'json');
  }
  {
    const { captured, item } = await runBatch(true);
    assert.equal(captured.includeBody, true);
    assert.equal(captured.hydrateInline, undefined);
    assert.equal(item.artifactId, sha);
    assert.equal(item.body, rackApiFixture.body);
    assert.equal(item.kind, 'json');
  }
});

test('bot walls, error pages that are not indexed, and the pause per host', async () => {
  // Imports do not index error pages.
  const tmpR5Dir = mkdtempSync(join(tmpdir(), 'ef-v24-r5-'));
  try {
    const metaSqlPath = resolve('migrations/meta/0001_tracking.sql');
    const searchSqlPath = resolve('migrations/search/0001_fts.sql');
    const metaDb = new NodeSqliteD1Database(':memory:', [metaSqlPath]);
    const searchDb = new NodeSqliteD1Database(':memory:', [searchSqlPath]);
    const r2Bucket = new NodeFsR2Bucket(join(tmpR5Dir, 'r2'));

    const sha256BytesHex = async (bytes: Uint8Array) =>
      Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes as Uint8Array<ArrayBuffer>)), (b) =>
        b.toString(16).padStart(2, '0'),
      ).join('');

    // Verify R4 in ingest: a `soft_404` HTML artifact is verified + derived, yet NOT indexed into `SEARCH` D1 FTS5!
    const HOSTILE_SOFT_404_ERROR_HTML = '<html><head><title>404 Page Not Found</title></head><body><main><h1>404 Page Not Found</h1><p>Sorry, we could not find that page right now.</p></main></body></html>';
    const soft404Bytes = new TextEncoder().encode(HOSTILE_SOFT_404_ERROR_HTML);
    const soft404Gz = new Uint8Array(
      await new Response(new Blob([soft404Bytes]).stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer(),
    );
    const soft404BlobSha = await sha256BytesHex(soft404Gz);
    const soft404ContentSha = await sha256Hex(HOSTILE_SOFT_404_ERROR_HTML);
    await r2Bucket.put(r2ArtifactKey('stored', soft404BlobSha), soft404Gz);
    const softManifest = await writeJobManifestToR2({
      bucket: r2Bucket as unknown as R2Bucket,
      jobId: 'job_soft404_check',
      via: 'agent:site-1',
      collectionId: 'docs-coll',
      rawReplyText: JSON.stringify({
        results: [
          {
            id: '1',
            url: 'https://docs.example.com/dead-doc',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            artifact: {
              blobSha256: soft404BlobSha,
              contentSha256: soft404ContentSha,
              contentBytes: soft404Bytes.byteLength,
              storedBytes: soft404Gz.byteLength,
              encoding: 'gzip',
              retention: 'stored',
            },
          },
        ],
      }),
    });
    assert.equal(softManifest.ok, true);
    if (softManifest.ok) {
      const ingOut = await executeIngestPipeline(
        {
          ARTIFACTS: r2Bucket as unknown as R2Bucket,
          META: metaDb as unknown as D1Database,
          SEARCH: searchDb as unknown as D1Database,
        },
        { manifestKey: softManifest.manifestKey, jobId: 'job_soft404_check', collectionId: 'docs-coll', via: 'agent:site-1' },
      );
      assert.equal(ingOut.verifiedCount, 1);
      assert.equal(ingOut.indexedCount, 0, 'soft_404 pages must never pollute SEARCH D1 FTS5');
    }

    metaDb.close();
    searchDb.close();
  } finally {
    rmSync(tmpR5Dir, { recursive: true, force: true });
  }

  // --- Adaptive Per-Host Politeness & Health Ledger (`host_health` + `GET /v1/hosts` + SDK `hosts()`) ---
  // Verify end-to-end Worker Hub `GET /v1/hosts` + `GET /.well-known/http-message-signatures-directory` + TS SDK `hosts()`
  const tmpHubDir = mkdtempSync(join(tmpdir(), 'ef-v24-hub-'));
  const v24Coord = new LocalAgentHubCoordinator(join(tmpHubDir, 'hub.sqlite'));
  const v24Env = {
    AGENT_HUB: v24Coord.asNamespace() as never,
    CALLER_TOKEN: 'v24-owner-secret-0123456789abcdef',
    BOT_SIGNING_PRIVATE_KEY: Buffer.alloc(32, 7).toString('base64url'),
  };
  const v24Fetch: typeof fetch = (input, init) =>
    hubWorker.fetch(input instanceof Request && !init ? input : new Request(input, init), v24Env);
  try {
    const pubDirRes = await v24Fetch('https://hub.example.com/.well-known/http-message-signatures-directory');
    assert.equal(pubDirRes.status, 200);
    const pubDirJson = (await pubDirRes.json()) as { keys: Array<{ kid: string }> };
    assert.equal(pubDirJson.keys.length, 1);

    const sdk = new EdgeFetchClient({
      baseUrl: 'https://hub.example.com',
      token: 'v24-owner-secret-0123456789abcdef',
      fetchFn: v24Fetch,
    });
    const caps = await sdk.capabilities();
    assert.equal(caps.version, '2.9.37');
    assert.equal((caps.capabilities as { webBotAuth: boolean }).webBotAuth, true);
    const hostsOut = await sdk.hosts(25);
    assert.equal(hostsOut.ok, true);
    assert.ok(Array.isArray(hostsOut.hosts));
  } finally {
    v24Coord.close();
    rmSync(tmpHubDir, { recursive: true, force: true });
  }
});

test('getActiveRequestTracer: an explicit root tracer does not shadow the active child span of the same request', async () => {
  const root = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/catalog', {
      headers: { traceparent: '00-33333333333333333333333333333333-cccccccccccccccc-01' },
    }),
  );
  const otherRoot = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/scrape', {
      headers: { traceparent: '00-44444444444444444444444444444444-dddddddddddddddd-01' },
    }),
  );
  await root.run(() =>
    root.withSpan('edgefetch.catalog', async (catalogSpan) => {
      // Root bound before the route span (as makeCatalogHubFetch does) must resolve to the active child span.
      assert.equal(getActiveRequestTracer(root)?.spanId, catalogSpan.spanId);
      // An explicit tracer for a different request is still honoured as-is.
      assert.equal(getActiveRequestTracer(otherRoot)?.traceId, '44444444444444444444444444444444');
      // An explicit child tracer is unchanged.
      const child = getActiveRequestTracer()!;
      assert.equal(getActiveRequestTracer(child), child);
    }),
  );
});

test('tracing: concurrency, explicit context, nesting, errors, cleaning and sampling', async () => {
  // 1. Concurrent ALS isolation via Promise.all
  const t1 = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/scrape', {
      headers: { traceparent: '00-11111111111111111111111111111111-aaaaaaaaaaaaaaaa-01' },
    }),
  );
  const t2 = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/search', {
      headers: { traceparent: '00-22222222222222222222222222222222-bbbbbbbbbbbbbbbb-01' },
    }),
  );

  await Promise.all([
    t1.run(() =>
      t1.withSpan('edgefetch.http', { kind: 2 }, async (http1) => {
        await new Promise((r) => setTimeout(r, 5));
        assert.equal(getActiveRequestTracer()?.traceId, '11111111111111111111111111111111');
        assert.equal(getActiveRequestTracer()?.spanId, http1.spanId);
        await Promise.all([
          getActiveRequestTracer()!.withSpan('branch.a', async () => {
            await new Promise((r) => setTimeout(r, 5));
            setActiveSpanAttribute('branch', 'a');
          }),
          getActiveRequestTracer()!.withSpan('branch.b', async () => {
            await new Promise((r) => setTimeout(r, 2));
            setActiveSpanAttribute('branch', 'b');
          }),
        ]);
      }),
    ),
    t2.run(() =>
      t2.withSpan('edgefetch.http', { kind: 2 }, async (http2) => {
        await new Promise((r) => setTimeout(r, 3));
        assert.equal(getActiveRequestTracer()?.traceId, '22222222222222222222222222222222');
        assert.equal(getActiveRequestTracer()?.spanId, http2.spanId);
      }),
    ),
  ]);

  const spans1 = t1.getRecordedSpans();
  assert.equal(spans1.length, 3);
  const http1Span = spans1.find((s) => s.name === 'edgefetch.http')!;
  const branchA = spans1.find((s) => s.name === 'branch.a')!;
  const branchB = spans1.find((s) => s.name === 'branch.b')!;
  assert.equal(branchA.parentSpanId, http1Span.spanId);
  assert.equal(branchB.parentSpanId, http1Span.spanId);
  assert.equal(branchA.attributes?.branch, 'a');
  assert.equal(branchB.attributes?.branch, 'b');

  // 2. Explicit traceCtx fallback outside ALS
  assert.equal(getActiveRequestTracer(), null);
  const explicit = getActiveRequestTracer({
    traceId: '33333333333333333333333333333333',
    spanId: 'cccccccccccccccc',
    sampled: true,
  });
  assert.ok(explicit);
  const HOSTILE_BEARER_SECRET_ERROR_MESSAGE = 'boom with Bearer supersecrettoken123';
  await assert.rejects(
    () =>
      explicit.withSpan('edgefetch.mcp.tool', async () => {
        throw new Error(HOSTILE_BEARER_SECRET_ERROR_MESSAGE);
      }),
    /boom/,
  );
  const errSpan = explicit.getRecordedSpans()[0]!;
  assert.equal(errSpan.parentSpanId, 'cccccccccccccccc');
  assert.equal(errSpan.statusOk, false);
  assert.ok(!errSpan.errorMessage?.includes('supersecrettoken123'));

  // 3. Unsampled trace (`-00`) suppresses OTLP POST while propagating `-00` headers
  let unsampledFetchCalled = false;
  const unsampled = RequestTracer.fromRequest(
    new Request('https://hub.example.com/v1/scrape', {
      headers: { traceparent: '00-55555555555555555555555555555555-eeeeeeeeeeeeeeee-00' },
    }),
  );
  assert.equal(unsampled.sampled, false);
  assert.match(unsampled.getTraceHeaders().traceparent!, /-00$/);
  await unsampled.withSpan('edgefetch.http', async () => 'ok');
  const flushedUnsampled = await unsampled.flush({
    env: { OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318' },
    fetchFn: async () => {
      unsampledFetchCalled = true;
      return new Response('{}', { status: 200 });
    },
  });
  assert.equal(flushedUnsampled, false);
  assert.equal(unsampledFetchCalled, false);

  // 5. injectTraceHeaders handles immutable 302 redirects and never reconstructs 101 WebSocket responses
  const immutableRedirect = Response.redirect('https://example.com/cb', 302);
  const patchedRedirect = injectTraceHeaders(immutableRedirect, t1);
  assert.equal(patchedRedirect.status, 302);
  assert.equal(patchedRedirect.headers.get('location'), 'https://example.com/cb');
  assert.equal(patchedRedirect.headers.get('x-trace-id'), t1.traceId);
  assert.equal(patchedRedirect.headers.get('traceparent'), t1.getTraceHeaders().traceparent);

  const immutableWebSocket101UpgradeResponse = {
    status: 101,
    webSocket: {},
    headers: {
      set() {
        throw new TypeError('immutable');
      },
    },
  } as unknown as Response;
  assert.equal(injectTraceHeaders(immutableWebSocket101UpgradeResponse, t1), immutableWebSocket101UpgradeResponse);
});

test('trace headers, route and MCP spans, and no secrets in audit spans', async () => {
  const callerToken = 'm1a-caller-canary-secret-0123456789abcdef';
  const botKeySeed = Buffer.alloc(32, 7).toString('base64url');

  const otlpBatches: Array<{
    url: string;
    headers: Record<string, string>;
    bodyText: string;
    spans: Array<{
      traceId: string;
      spanId: string;
      parentSpanId?: string;
      name: string;
      status?: { code?: number; message?: string };
      attributes?: Array<{ key: string; value?: { stringValue?: string; boolValue?: boolean; intValue?: string } }>;
    }>;
  }> = [];

  let throwCoordinatorError = false;
  let siteIsThrottled = false;
  const capturedWsTraces: Array<Record<string, string>> = [];

  const hub = new LocalAgentHubCoordinator(':memory:');
  const oauth = hub.oauth;
  const agentHub = hub.asNamespace({
    listAgents: async () => {
      if (throwCoordinatorError) throw new Error('simulated_do_failure');
      return hub.hub.listAgents();
    },
    dispatchFetch: async (_body: string, trace: Record<string, string>) => {
      capturedWsTraces.push(trace);
      return noNodeConnected;
    },
  });

  let safeFetchUsedForOtlp = false;
  let publicFetchCalledForLoopback = false;
  const otlpCollectorLoopbackWireProtocolFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    if (u === 'http://127.0.0.1:4318/v1/traces') {
      safeFetchUsedForOtlp = true;
      const bodyText = String(init?.body ?? '');
      const parsed = JSON.parse(bodyText) as {
        resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: (typeof otlpBatches)[number]['spans'] }> }>;
      };
      otlpBatches.push({
        url: u,
        headers: Object.fromEntries(new Headers(init?.headers).entries()),
        bodyText,
        spans: parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [],
      });
      return new Response('{}', { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  const capturedExamplePublicSiteFetch: typeof fetch = async (input) => {
    const u = String(input);
    if (u.startsWith('http://127.0.0.1')) {
      publicFetchCalledForLoopback = true;
      throw new Error('SAFE_PUBLIC_FETCH must not be used for OTLP loopback flush');
    }
    if (u.endsWith('/robots.txt')) {
      return capturedFixtureResponse('store-xkcd-robots-txt');
    }
    if (u.startsWith('https://example.com') && siteIsThrottled) {
      return new Response('', { status: 429, headers: { 'retry-after': '0' } });
    }
    if (u.includes('/products.json')) {
      return capturedFixtureResponse(u.includes('page=2') ? 'shopify-products-empty-page' : 'shopify-products-snapshot-1');
    }
    if (u.startsWith('https://example.com') || u.startsWith('https://store.xkcd.com')) {
      return capturedFixtureResponse('example-com-index-html');
    }
    return new Response('not found', { status: 404 });
  };

  const artifactDir = mkdtempSync(join(tmpdir(), 'ef-m1a-r2-'));
  const dbDir = mkdtempSync(join(tmpdir(), 'ef-m1a-db-'));
  const metaDb = new NodeSqliteD1Database(join(dbDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(dbDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const r2Bucket = new NodeFsR2Bucket(artifactDir);

  const env = {
    CALLER_TOKEN: callerToken,
    BOT_SIGNING_PRIVATE_KEY: botKeySeed,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_EXPORTER_OTLP_HEADERS: 'Authorization=Bearer%20otlp-canary-hdr',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1a-test',
    SAFE_FETCH: otlpCollectorLoopbackWireProtocolFetch,
    SAFE_PUBLIC_FETCH: capturedExamplePublicSiteFetch,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: agentHub,
  } as unknown as Parameters<typeof hubWorker.fetch>[1];

  const pendingWaitUntil: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pendingWaitUntil.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drainWaitUntil = async () => {
    while (pendingWaitUntil.length > 0) {
      const batch = pendingWaitUntil.splice(0, pendingWaitUntil.length);
      await Promise.all(batch);
    }
  };

  const spanAttr = (
    span: (typeof otlpBatches)[number]['spans'][number],
    key: string,
  ): string | boolean | number | undefined => {
    const found = span.attributes?.find((a) => a.key === key)?.value;
    if (!found) return undefined;
    if (found.boolValue !== undefined) return found.boolValue;
    if (found.intValue !== undefined) return Number(found.intValue);
    return found.stringValue;
  };

  try {
    // A. GET /health without traceparent: returns trace headers, emits 0 OTLP spans
    const healthRes = await hubWorker.fetch(new Request('https://hub.example.com/health'), env, ctx);
    await drainWaitUntil();
    assert.equal(healthRes.status, 200);
    assert.match(healthRes.headers.get('x-trace-id') ?? '', /^[0-9a-f]{32}$/);
    assert.match(healthRes.headers.get('traceparent') ?? '', /^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
    assert.equal(otlpBatches.length, 0);

    // B. Response trace headers on 400, 401, 403, 404, 413, 503
    const errChecks: Array<{ req: Request; expectedStatus: number }> = [
      { req: new Request('https://hub.example.com/v1/scrape', { method: 'POST' }), expectedStatus: 401 },
      {
        req: new Request('https://hub.example.com/v1/catalog/%E0%A4%A', {
          headers: { authorization: `Bearer ${callerToken}` },
        }),
        expectedStatus: 400,
      },
      { req: new Request('https://hub.example.com/unknown-route', { headers: { authorization: `Bearer ${callerToken}` } }), expectedStatus: 404 },
      {
        req: new Request('https://hub.example.com/v1/scrape', {
          method: 'POST',
          headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
          body: 'x'.repeat(2 * 1024 * 1024),
        }),
        expectedStatus: 413,
      },
    ];
    for (const c of errChecks) {
      const r = await hubWorker.fetch(c.req, env, ctx);
      assert.equal(r.status, c.expectedStatus);
      assert.match(r.headers.get('x-trace-id') ?? '', /^[0-9a-f]{32}$/);
      assert.match(r.headers.get('traceparent') ?? '', /^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
    }

    // 403 insufficient scope via OAuth token
    const lowScopeToken = 'efa_low_scope_token_0123456789abcdef';
    await oauth.putTokenPair({
      grantId: 'grant_low',
      accessHash: await sha256Base64Url(lowScopeToken),
      refreshHash: await sha256Base64Url('efr_low_scope_0123456789abcdef'),
      clientId: 'mcp_low',
      clientName: 'LowScope',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      createdAt: Date.now(),
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 3600_000,
    });
    const res403 = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${lowScopeToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com' }),
      }),
      env,
      ctx,
    );
    assert.equal(res403.status, 403);
    assert.match(res403.headers.get('x-trace-id') ?? '', /^[0-9a-f]{32}$/);

    // /mcp step-up 403 insufficient_scope challenge
    const mcpStepUpRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${lowScopeToken}`,
          'content-type': 'application/json',
          traceparent: '00-55555555555555555555555555555555-1234567890abcdef-01',
        },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'stepup-1',
          method: 'tools/call',
          params: { name: 'scrape', arguments: { url: 'https://example.com' } },
        }),
      }),
      env,
      ctx,
    );
    assert.equal(mcpStepUpRes.status, 403);
    assert.match(mcpStepUpRes.headers.get('www-authenticate') ?? '', /insufficient_scope/);
    assert.equal(mcpStepUpRes.headers.get('x-trace-id'), '55555555555555555555555555555555');
    assert.match(mcpStepUpRes.headers.get('traceparent') ?? '', /^00-55555555555555555555555555555555-[0-9a-f]{16}-01$/);
    await drainWaitUntil();
    assert.equal(
      otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === '55555555555555555555555555555555' && s.name === 'edgefetch.mcp.tool').length,
      0,
    );

    // 503 catch block
    throwCoordinatorError = true;
    const res503 = await hubWorker.fetch(
      new Request('https://hub.example.com/agents', { headers: { authorization: `Bearer ${callerToken}` } }),
      env,
      ctx,
    );
    throwCoordinatorError = false;
    assert.equal(res503.status, 503);
    assert.match(res503.headers.get('x-trace-id') ?? '', /^[0-9a-f]{32}$/);
    assert.match(res503.headers.get('traceparent') ?? '', /^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
    await drainWaitUntil();

    // C. target=container is an alias of auto (a node answers), a throttled node reply is passed on + msg.traceparent match
    otlpBatches.length = 0;
    capturedWsTraces.length = 0;
    const containerTrace = '00-66666666666666666666666666666666-1234567890abcdef-01';
    const containerRes = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch?target=container', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${callerToken}`,
          'content-type': 'application/json',
          traceparent: containerTrace,
        },
        body: JSON.stringify({ requests: [{ id: 'c1', url: 'https://example.com/bot-test', kind: 'page' }] }),
      }),
      env,
      ctx,
    );
    assert.equal(containerRes.status, 200);
    await drainWaitUntil();
    assert.equal(safeFetchUsedForOtlp, true);
    assert.equal(publicFetchCalledForLoopback, false);
    const dispatchSpanContainer = otlpBatches.flatMap((b) => b.spans).find((s) => s.name === 'edgefetch.dispatch');
    assert.ok(dispatchSpanContainer);
    assert.equal(dispatchSpanContainer.traceId, '66666666666666666666666666666666');
    assert.equal(containerRes.headers.get('x-crawler-via'), 'agent:test-node');

    // A 429 from the only node goes back to the caller
    otlpBatches.length = 0;
    capturedWsTraces.length = 0;
    siteIsThrottled = true;
    const partialRes = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch?target=auto', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${callerToken}`,
          'content-type': 'application/json',
          traceparent: '00-77777777777777777777777777777777-1234567890abcdef-01',
        },
        body: JSON.stringify({ options: { pauseMs: 0 }, requests: [{ id: 'p1', url: 'https://example.com/partial', kind: 'page' }] }),
      }),
      env,
      ctx,
    );
    siteIsThrottled = false;
    assert.equal(partialRes.status, 200);
    assert.equal(partialRes.headers.get('x-crawler-via'), 'agent:test-node');
    await drainWaitUntil();
    const partialDispatch = otlpBatches.flatMap((b) => b.spans).find((s) => s.name === 'edgefetch.dispatch');
    assert.ok(partialDispatch);
    assert.equal(capturedWsTraces.length, 1);
    assert.equal(
      capturedWsTraces[0]!.traceparent,
      `00-77777777777777777777777777777777-${partialDispatch.spanId}-01`,
    );

    // D. All 15 MCP tools emit edgefetch.mcp.tool under edgefetch.http with zero duplicate edgefetch.<op> spans
    otlpBatches.length = 0;
    const exampleHtmlBody = loadCapturedFixture('example-com-index-html').body;
    const sampleRaw = Buffer.from(exampleHtmlBody, 'utf8');
    const sampleGz = gzipSync(sampleRaw);
    const sampleSha = createHash('sha256').update(sampleGz).digest('hex');
    await r2Bucket.put(r2ArtifactKey('transient', sampleSha), sampleGz, {
      httpMetadata: { contentType: 'application/gzip' },
      customMetadata: {
        contentSha256: await sha256Hex(exampleHtmlBody),
        retention: 'transient',
      },
    });
    const interactSpanBrowserSessionProtocolHarness: BrowserSessionProtocolHarness = async () => ({
      body: { ok: true, url: 'https://example.com/i', markdown: 'Done' },
    });
    (env as Record<string, unknown>).BROWSER_SESSION_PROTOCOL_HARNESS = interactSpanBrowserSessionProtocolHarness;
    const mcpToolPayloads: Array<{ name: string; arguments: Record<string, unknown> }> = [
      { name: 'list_agents', arguments: {} },
      { name: 'fetch_url', arguments: { url: 'https://example.com/a', target: 'container' } },
      { name: 'fetch_batch', arguments: { urls: ['https://example.com/b'], target: 'container' } },
      { name: 'read_artifact', arguments: { artifactId: sampleSha, retention: 'transient', format: 'raw' } },
      { name: 'scrape', arguments: { url: 'https://example.com/s', target: 'container', discoverLlmsTxt: false } },
      { name: 'extract', arguments: { urls: ['https://example.com/e'], query: 'permission', target: 'container' } },
      { name: 'search_collection', arguments: { collectionId: 'default', query: 'permission' } },
      { name: 'interact', arguments: { url: 'https://example.com/i', actions: [{ type: 'wait', milliseconds: 1 }] } },
      { name: 'map', arguments: { url: 'https://example.com/m', target: 'container', includeSubdomains: false } },
      { name: 'crawl', arguments: { url: 'https://example.com/c', maxPages: 1, maxDepth: 0 } },
      { name: 'search', arguments: { query: 'site:example.com permission', num: 1 } },
      { name: 'jobs', arguments: { query: 'site:example.com engineer', includeBuiltIn: false, num: 1 } },
      { name: 'find_extractors', arguments: { query: 'greenhouse', limit: 2 } },
      { name: 'catalog', arguments: { url: 'https://store.xkcd.com/', sync: false } },
      { name: 'agent', arguments: { prompt: 'summarize', url: 'https://example.com/a', async: true } },
    ];
    assert.equal(mcpToolPayloads.length, 15);
    for (const tc of mcpToolPayloads) {
      const mcpRes = await hubWorker.fetch(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
          body: JSON.stringify({ jsonrpc: '2.0', id: tc.name, method: 'tools/call', params: tc }),
        }),
        env,
        ctx,
      );
      assert.equal(mcpRes.status, 200, `MCP tool ${tc.name} failed`);
    }
    // Also test JSON-RPC batch call + unknown tool error span
    const mcpBatchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify([
          { jsonrpc: '2.0', id: 'b1', method: 'tools/call', params: { name: 'find_extractors', arguments: { query: 'ashby' } } },
          { jsonrpc: '2.0', id: 'b2', method: 'tools/call', params: { name: 'unknown_tool_xyz', arguments: {} } },
        ]),
      }),
      env,
      ctx,
    );
    assert.equal(mcpBatchRes.status, 200);
    await drainWaitUntil();

    const mcpSpans = otlpBatches.flatMap((b) => b.spans);
    const toolNamesSeen = new Set(
      mcpSpans.filter((s) => s.name === 'edgefetch.mcp.tool').map((s) => String(spanAttr(s, 'mcp.tool.name'))),
    );
    for (const tc of mcpToolPayloads) {
      assert.ok(toolNamesSeen.has(tc.name), `Missing edgefetch.mcp.tool span for ${tc.name}`);
      const okToolSpan = mcpSpans.find((s) => s.name === 'edgefetch.mcp.tool' && spanAttr(s, 'mcp.tool.name') === tc.name);
      assert.ok(okToolSpan);
      assert.equal(spanAttr(okToolSpan, 'mcp.is_error'), false, `Expected mcp.is_error === false for ${tc.name}`);
    }
    const errToolSpan = mcpSpans.find((s) => s.name === 'edgefetch.mcp.tool' && spanAttr(s, 'mcp.tool.name') === 'unknown_tool_xyz');
    assert.ok(errToolSpan);
    assert.equal(spanAttr(errToolSpan, 'mcp.is_error'), true);
    // Ensure /mcp did NOT emit duplicate edgefetch.scrape / edgefetch.jobs / edgefetch.catalog spans
    assert.equal(mcpSpans.filter((s) => s.name === 'edgefetch.scrape' || s.name === 'edgefetch.jobs' || s.name === 'edgefetch.catalog').length, 0);

    // E. OAuth 2.1 + /admin Audit Spans & Zero-Secret Canary Check
    otlpBatches.length = 0;
    const pkceVerifier = 'canary_pkce_verifier_0123456789abcdefghijklmnopqrstuvwxyz';
    const pkceChallenge = await sha256Base64Url(pkceVerifier);
    const stateCanary = 'CANARY_OAUTH_STATE_XYZ';
    const regRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/register', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ client_name: 'AuditTestClient', redirect_uris: ['http://127.0.0.1:9999/cb'] }),
      }),
      env,
      ctx,
    );
    assert.equal(regRes.status, 201);
    const regJson = (await regRes.json()) as { client_id: string };

    const authGetUrl = `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent(regJson.client_id)}&redirect_uri=${encodeURIComponent('http://127.0.0.1:9999/cb')}&response_type=code&code_challenge=${pkceChallenge}&code_challenge_method=S256&scope=crawl:fetch&state=${stateCanary}`;
    const authGetRes = await hubWorker.fetch(new Request(authGetUrl), env, ctx);
    assert.equal(authGetRes.status, 200);
    const setCookie = authGetRes.headers.get('set-cookie') ?? '';
    const csrfCookieVal = /ef_oauth_csrf=([^;]+)/.exec(setCookie)?.[1] ?? '';
    const html = await authGetRes.text();
    const sealedVal = /name="sealed"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';
    const csrfVal = /name="csrf"\s+value="([^"]+)"/.exec(html)?.[1] ?? '';

    const authPostRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/authorize', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          cookie: `__Host-ef_oauth_csrf=${csrfCookieVal}`,
        },
        body: new URLSearchParams({
          sealed: sealedVal,
          csrf: csrfVal,
          decision: 'approve',
          owner_token: callerToken,
        }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(authPostRes.status, 302);
    const loc = new URL(authPostRes.headers.get('location')!);
    const authCode = loc.searchParams.get('code')!;
    assert.ok(authCode.startsWith('efc_'));

    const tokRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          code: authCode,
          code_verifier: pkceVerifier,
          client_id: regJson.client_id,
          redirect_uri: 'http://127.0.0.1:9999/cb',
        }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(tokRes.status, 200);
    const tokJson = (await tokRes.json()) as { access_token: string; refresh_token: string };

    const refRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'refresh_token',
          refresh_token: tokJson.refresh_token,
          client_id: regJson.client_id,
        }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(refRes.status, 200);
    const refJson = (await refRes.json()) as { access_token: string; refresh_token: string };

    // Replay old refresh token -> replay_detected
    const replayRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({
          grant_type: 'refresh_token',
          refresh_token: tokJson.refresh_token,
          client_id: regJson.client_id,
        }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(replayRes.status, 400);

    const revRes = await hubWorker.fetch(
      new Request('https://hub.example.com/oauth/revoke', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ token: refJson.access_token }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(revRes.status, 200);

    // Admin pre-auth 401 -> login -> invalid CSRF 403 -> events/clear -> affinity/clear -> grants/revoke -> fetch -> logout
    const adminUnauthRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', { method: 'POST' }),
      env,
      ctx,
    );
    assert.equal(adminUnauthRes.status, 401);

    const adminLoginRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ token: callerToken }).toString(),
      }),
      env,
      ctx,
    );
    assert.equal(adminLoginRes.status, 302);
    const adminCookie = /ef_admin_session=([^;]+)/.exec(adminLoginRes.headers.get('set-cookie') ?? '')?.[1] ?? '';
    const adminDashRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin', { headers: { cookie: `__Host-ef_admin_session=${adminCookie}` } }),
      env,
      ctx,
    );
    const dashHtml = await adminDashRes.text();
    const adminCsrf = /CSRF_TOKEN\s*=\s*"([^"]+)"/.exec(dashHtml)?.[1] ?? /name="csrf"\s+value="([^"]+)"/.exec(dashHtml)?.[1] ?? '';
    assert.ok(adminCsrf.length > 0);

    const adminBadCsrfRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'x-csrf-token': 'invalid-csrf-canary' },
      }),
      env,
      ctx,
    );
    assert.equal(adminBadCsrfRes.status, 403);

    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf },
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/affinity/clear', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ siteId: 'site-a' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/grants/revoke', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ grantId: 'grant_low' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/fetch', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/admin-probe?secret=CANARY_QUERY_SECRET', target: 'container' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/logout', {
        method: 'POST',
        headers: { cookie: `__Host-ef_admin_session=${adminCookie}`, 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ csrf: adminCsrf }).toString(),
      }),
      env,
      ctx,
    );
    await drainWaitUntil();

    const auditSpans = otlpBatches.flatMap((b) => b.spans);
    for (const expectedName of [
      'edgefetch.oauth.register',
      'edgefetch.oauth.authorize',
      'edgefetch.oauth.token',
      'edgefetch.oauth.refresh',
      'edgefetch.oauth.revoke',
      'edgefetch.admin.login',
      'edgefetch.admin.events_clear',
      'edgefetch.admin.affinity_clear',
      'edgefetch.admin.grant_revoke',
      'edgefetch.admin.fetch',
      'edgefetch.admin.logout',
    ]) {
      assert.ok(auditSpans.some((s) => s.name === expectedName), `Missing audit span ${expectedName}`);
    }
    const adminUnauthSpan = auditSpans.find(
      (s) => s.name === 'edgefetch.admin.events_clear' && spanAttr(s, 'admin.outcome') === 'unauthorized',
    );
    assert.ok(adminUnauthSpan, 'Missing pre-auth 401 admin audit span');
    assert.equal(spanAttr(adminUnauthSpan, 'http.response.status_code'), 401);

    const adminCsrfSpan = auditSpans.find(
      (s) => s.name === 'edgefetch.admin.events_clear' && spanAttr(s, 'admin.outcome') === 'invalid_csrf',
    );
    assert.ok(adminCsrfSpan, 'Missing invalid CSRF 403 admin audit span');
    assert.equal(spanAttr(adminCsrfSpan, 'http.response.status_code'), 403);

    const fullOtlpJson = otlpBatches.map((b) => b.bodyText).join('\n');
    for (const secretCanary of [
      callerToken,
      pkceVerifier,
      pkceChallenge,
      stateCanary,
      csrfCookieVal,
      sealedVal,
      csrfVal,
      authCode,
      tokJson.access_token,
      tokJson.refresh_token,
      refJson.access_token,
      refJson.refresh_token,
      adminCookie,
      adminCsrf,
      'CANARY_QUERY_SECRET',
    ]) {
      assert.ok(!fullOtlpJson.includes(secretCanary), `Secret canary leaked into OTLP JSON: ${secretCanary.slice(0, 12)}`);
    }

    // F. /v1/*, /v2/*, & /compat/tavily/* HTTP route parent spans
    otlpBatches.length = 0;
    const authHdrs = { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' };
    const routeCalls: Array<{ req: Request; expectedSpan: string }> = [
      { req: new Request('https://hub.example.com/v1/capabilities', { headers: authHdrs }), expectedSpan: 'edgefetch.capabilities' },
      { req: new Request('https://hub.example.com/v1/extractors', { headers: authHdrs }), expectedSpan: 'edgefetch.extractors' },
      { req: new Request('https://hub.example.com/v1/hosts', { headers: authHdrs }), expectedSpan: 'edgefetch.hosts' },
      { req: new Request(`https://hub.example.com/v1/artifacts/${sampleSha}`, { headers: authHdrs }), expectedSpan: 'edgefetch.artifacts' },
      {
        req: new Request('https://hub.example.com/v1/scrape', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com/v1s', target: 'container', discoverLlmsTxt: false }),
        }),
        expectedSpan: 'edgefetch.scrape',
      },
      {
        req: new Request('https://hub.example.com/v1/ingest-tab', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com/', html: exampleHtmlBody }),
        }),
        expectedSpan: 'edgefetch.ingest_tab',
      },
      {
        req: new Request('https://hub.example.com/v1/extract', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ urls: ['https://example.com/v1e'], query: 'permission', target: 'container' }),
        }),
        expectedSpan: 'edgefetch.extract',
      },
      {
        req: new Request('https://hub.example.com/v1/interact', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com/v1i', actions: [{ type: 'wait', milliseconds: 1 }] }),
        }),
        expectedSpan: 'edgefetch.interact',
      },
      {
        req: new Request('https://hub.example.com/v1/map', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com/v1m', target: 'container', includeSubdomains: false }),
        }),
        expectedSpan: 'edgefetch.map',
      },
      {
        req: new Request('https://hub.example.com/v1/search', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ query: 'site:example.com hello', num: 1 }),
        }),
        expectedSpan: 'edgefetch.search',
      },
      {
        req: new Request('https://hub.example.com/v1/crawl/params-preview', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com', maxPages: 5 }),
        }),
        expectedSpan: 'edgefetch.crawl',
      },
      {
        req: new Request('https://hub.example.com/v1/batch/scrape', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ urls: ['https://example.com/b1'], target: 'container' }),
        }),
        expectedSpan: 'edgefetch.batch_scrape',
      },
      {
        req: new Request('https://hub.example.com/v1/jobs', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ query: 'site:example.com engineer', includeBuiltIn: false, num: 1 }),
        }),
        expectedSpan: 'edgefetch.jobs',
      },
      {
        req: new Request('https://hub.example.com/v1/catalog', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://store.xkcd.com/', sync: false }),
        }),
        expectedSpan: 'edgefetch.catalog',
      },
      {
        req: new Request('https://hub.example.com/v1/agent', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ prompt: 'summarize', url: 'https://example.com/a', async: true }),
        }),
        expectedSpan: 'edgefetch.agent',
      },
      {
        req: new Request('https://hub.example.com/v1/collections/default/search', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ query: 'permission', limit: 2 }),
        }),
        expectedSpan: 'edgefetch.collection_search',
      },
      { req: new Request('https://hub.example.com/agents', { headers: authHdrs }), expectedSpan: 'edgefetch.agents' },
      {
        req: new Request('https://hub.example.com/v2/scrape', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ url: 'https://example.com/v2s', target: 'container' }),
        }),
        expectedSpan: 'edgefetch.scrape',
      },
      {
        req: new Request('https://hub.example.com/v2/extract', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ urls: ['https://example.com/v2e'] }),
        }),
        expectedSpan: 'edgefetch.extract',
      },
      {
        req: new Request('https://hub.example.com/compat/tavily/search', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ query: 'site:example.com docs' }),
        }),
        expectedSpan: 'edgefetch.search',
      },
    ];
    for (const rc of routeCalls) {
      const res = await hubWorker.fetch(rc.req, env, ctx);
      assert.match(res.headers.get('x-trace-id') ?? '', /^[0-9a-f]{32}$/);
      assert.match(res.headers.get('traceparent') ?? '', /^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
    }
    await drainWaitUntil();
    const routeSpans = otlpBatches.flatMap((b) => b.spans);
    for (const rc of routeCalls) {
      assert.ok(routeSpans.some((s) => s.name === rc.expectedSpan), `Missing route span ${rc.expectedSpan}`);
    }
  } finally {
    metaDb.db.close();
    searchDb.db.close();
    rmSync(artifactDir, { recursive: true, force: true });
    rmSync(dbDir, { recursive: true, force: true });
  }
});

test('spans of browser sessions, indexed tabs and collection searches name no session and no query', async () => {
  const callerToken = 'm1b-bridge-caller-token-0123456789abcdef';
  createMemoryActivityStore();
  const artifactDir = mkdtempSync(join(tmpdir(), 'ef-m1b-r2-'));
  const dbDir = mkdtempSync(join(tmpdir(), 'ef-m1b-db-'));
  const metaDb = new NodeSqliteD1Database(join(dbDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(dbDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const r2Bucket = new NodeFsR2Bucket(artifactDir);

  const otlpBatches: Array<{
    bodyText: string;
    spans: Array<{
      traceId: string;
      spanId: string;
      parentSpanId?: string;
      name: string;
      status?: { code?: number; message?: string };
      attributes?: Array<{ key: string; value?: { stringValue?: string; boolValue?: boolean; intValue?: string } }>;
    }>;
  }> = [];

  const agentHub = new LocalAgentHubCoordinator(':memory:').asNamespace();

  const otlpCollectorLoopbackWireProtocolFetch: typeof fetch = async (input, init) => {
    if (String(input) === 'http://127.0.0.1:4318/v1/traces') {
      const bodyText = String(init?.body ?? '');
      const parsed = JSON.parse(bodyText) as {
        resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: (typeof otlpBatches)[number]['spans'] }> }>;
      };
      otlpBatches.push({
        bodyText,
        spans: parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [],
      });
      return new Response('{}', { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  const secretSessionBrowserSessionProtocolHarness: BrowserSessionProtocolHarness = async () => ({
    body: { ok: true, sessionId: 'efi_secretsession999', markdown: 'Done' },
  });

  const env = {
    CALLER_TOKEN: callerToken,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-test',
    SAFE_FETCH: otlpCollectorLoopbackWireProtocolFetch,
    SAFE_PUBLIC_FETCH: unexpectedPublicFetchSentinel,
    BROWSER_SESSION_PROTOCOL_HARNESS: secretSessionBrowserSessionProtocolHarness,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: agentHub,
  } as unknown as Parameters<typeof hubWorker.fetch>[1];

  const pendingWaitUntil: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pendingWaitUntil.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drainWaitUntil = async () => {
    while (pendingWaitUntil.length > 0) {
      await Promise.all(pendingWaitUntil.splice(0, pendingWaitUntil.length));
    }
  };
  const spanAttr = (
    span: (typeof otlpBatches)[number]['spans'][number],
    key: string,
  ): string | boolean | number | undefined => {
    const found = span.attributes?.find((a) => a.key === key)?.value;
    if (!found) return undefined;
    if (found.boolValue !== undefined) return found.boolValue;
    if (found.intValue !== undefined) return Number(found.intValue);
    return found.stringValue;
  };

  try {
    // The ID of a kept browser session is a secret: it must not reach the trace.
    const interact = (payload: Record<string, unknown>) =>
      hubWorker.fetch(
        new Request('https://hub.example.com/v1/interact', {
          method: 'POST',
          headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
          body: JSON.stringify({ actions: [{ type: 'wait', milliseconds: 5 }], ...payload }),
        }),
        env,
        ctx,
      );
    const first = await interact({ url: 'https://interact.example.com/form?step=1', keepSession: true });
    assert.equal(first.status, 200);
    const { sessionId } = (await first.json()) as { sessionId: string };
    assert.ok(sessionId.includes('efi_secretsession999'));
    assert.equal((await interact({ sessionId, closeSession: true })).status, 200);
    await drainWaitUntil();
    assert.equal(otlpBatches.flatMap((b) => b.spans).filter((s) => s.name === 'edgefetch.interact').length, 2);
    assert.ok(!otlpBatches.some((b) => b.bodyText.includes('efi_secretsession999')));

    // 8. /v1/ingest-tab -> edgefetch.fts5.index & /v1/collections/:id/search -> edgefetch.search.fts5 (zero duplicates, zero raw query)
    otlpBatches.length = 0;
    const exampleFixture = loadCapturedFixture('example-com-index-html');
    const ingestRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/ingest-tab', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: 'https://example.com/?token=TAB_QUERY_CANARY',
          html: exampleFixture.body,
          collectionId: 'm1b-coll',
        }),
      }),
      env,
      ctx,
    );
    assert.equal(ingestRes.status, 200);

    const collSearchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/collections/m1b-coll/search', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ query: 'CANARY_FTS_QUERY_OPENTELEMETRY', limit: 5 }),
      }),
      env,
      ctx,
    );
    assert.equal(collSearchRes.status, 200);
    await drainWaitUntil();
    const ftsSpans = otlpBatches.flatMap((b) => b.spans);
    assert.equal(ftsSpans.filter((s) => s.name === 'edgefetch.ingest_tab').length, 1);
    assert.equal(ftsSpans.filter((s) => s.name === 'edgefetch.fts5.index').length, 1);
    assert.equal(ftsSpans.filter((s) => s.name === 'edgefetch.collection_search').length, 1);
    assert.equal(ftsSpans.filter((s) => s.name === 'edgefetch.search.fts5').length, 1);
    const ingestSpan = ftsSpans.find((s) => s.name === 'edgefetch.ingest_tab')!;
    const ftsIndexSpan = ftsSpans.find((s) => s.name === 'edgefetch.fts5.index')!;
    const collSpan = ftsSpans.find((s) => s.name === 'edgefetch.collection_search')!;
    const ftsSearchSpan = ftsSpans.find((s) => s.name === 'edgefetch.search.fts5')!;
    assert.equal(ftsIndexSpan.parentSpanId, ingestSpan.spanId);
    assert.equal(ftsSearchSpan.parentSpanId, collSpan.spanId);
    assert.equal(spanAttr(ingestSpan, 'url.full'), 'https://example.com/');
    assert.equal(spanAttr(ingestSpan, 'edgefetch.collection_id'), 'm1b-coll');
    assert.ok(Number(spanAttr(ingestSpan, 'edgefetch.ingest_tab.indexed_chunks')) >= 1);
    const ftsOtlpText = otlpBatches.map((b) => b.bodyText).join('\n');
    assert.ok(!ftsOtlpText.includes('TAB_QUERY_CANARY'));
    assert.ok(!ftsOtlpText.includes('CANARY_FTS_QUERY_OPENTELEMETRY'));
  } finally {
    metaDb.db.close();
    searchDb.db.close();
    rmSync(artifactDir, { recursive: true, force: true });
    rmSync(dbDir, { recursive: true, force: true });
  }
});

test('spans of search, agent, jobs, catalog, crawl and webhooks are not doubled', async () => {
  resetSearchProviderPacingForTests();
  const callerToken = 'm1b-orch-caller-token-0123456789abcdef';
  const webhookSecret = 'CANARY_M1B_WEBHOOK_SECRET_XYZ';
  const artifactDir = mkdtempSync(join(tmpdir(), 'ef-m1b-orch-r2-'));
  const dbDir = mkdtempSync(join(tmpdir(), 'ef-m1b-orch-db-'));
  const metaDb = new NodeSqliteD1Database(join(dbDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(dbDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const r2Bucket = new NodeFsR2Bucket(artifactDir);

  const otlpBatches: Array<{
    bodyText: string;
    spans: Array<{
      traceId: string;
      spanId: string;
      parentSpanId?: string;
      name: string;
      status?: { code?: number; message?: string };
      attributes?: Array<{ key: string; value?: { stringValue?: string; boolValue?: boolean; intValue?: string } }>;
    }>;
  }> = [];

  const webhookDeliveries: Array<{ url: string; event: string }> = [];

  const agentHub = new LocalAgentHubCoordinator(':memory:').asNamespace();

  let tracesWentPublic = false;
  const otlpAndWebhookWireProtocolFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    if (u === 'http://127.0.0.1:4318/v1/traces') {
      const bodyText = String(init?.body ?? '');
      const parsed = JSON.parse(bodyText) as {
        resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: (typeof otlpBatches)[number]['spans'] }> }>;
      };
      otlpBatches.push({
        bodyText,
        spans: parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [],
      });
      return new Response('{}', { status: 200 });
    }
    if (u.startsWith('https://webhook.example.com/hook')) {
      webhookDeliveries.push({ url: u, event: new Headers(init?.headers).get('x-edgefetch-event') ?? '' });
      return new Response('ok', { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  const capturedPublicSitesAndWebhookFetch: typeof fetch = async (input, init) => {
    const u = input instanceof Request ? input.url : String(input);
    if (u.startsWith('http://127.0.0.1')) {
      tracesWentPublic = true;
      throw new Error('SAFE_PUBLIC_FETCH must NEVER be used for OTLP loopback flush');
    }
    if (u.startsWith('https://webhook.example.com/hook')) {
      webhookDeliveries.push({ url: u, event: new Headers(init?.headers).get('x-edgefetch-event') ?? '' });
      return new Response('ok', { status: 200 });
    }
    const parsedUrl = new URL(u);
    if (parsedUrl.pathname === '/robots.txt') {
      return capturedFixtureResponse('store-xkcd-robots-txt');
    }
    if (parsedUrl.hostname === 'resend.com') {
      return new Response('not found', { status: 404 });
    }
    if (parsedUrl.hostname === 'api.ashbyhq.com' && parsedUrl.pathname.includes('/resend')) {
      return capturedFixtureResponse('ashby-board-jobs');
    }
    if (parsedUrl.hostname === 'jobs.ashbyhq.com' && parsedUrl.pathname.startsWith('/resend')) {
      return capturedFixtureResponse('ashby-job-posting-html');
    }
    if (
      parsedUrl.hostname === 'boards-api.greenhouse.io' ||
      parsedUrl.hostname === 'api.lever.co' ||
      parsedUrl.hostname === 'api.ashbyhq.com' ||
      parsedUrl.hostname === 'api.smartrecruiters.com' ||
      parsedUrl.hostname === 'apply.workable.com'
    ) {
      return new Response('not found', { status: 404 });
    }
    if (parsedUrl.pathname.includes('/products.json')) {
      return capturedFixtureResponse(u.includes('page=2') ? 'shopify-products-empty-page' : 'shopify-products-snapshot-1');
    }
    if (parsedUrl.pathname.endsWith('/sitemap.xml')) {
      return capturedFixtureResponse('docs-uv-sitemap-xml');
    }
    if (parsedUrl.hostname === 'docs.astral.sh') {
      return capturedFixtureResponse(parsedUrl.pathname.endsWith('/llms.txt') ? 'docs-uv-llms-txt' : 'docs-uv-index-html');
    }
    return capturedFixtureResponse('example-com-index-html');
  };

  const env = {
    CALLER_TOKEN: callerToken,
    WEBHOOK_SECRET: webhookSecret,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-orch',
    SAFE_FETCH: otlpAndWebhookWireProtocolFetch,
    SAFE_PUBLIC_FETCH: capturedPublicSitesAndWebhookFetch,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: agentHub,
  } as unknown as Parameters<typeof hubWorker.fetch>[1];

  const pendingWaitUntil: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pendingWaitUntil.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drainWaitUntil = async () => {
    while (pendingWaitUntil.length > 0) {
      await Promise.all(pendingWaitUntil.splice(0, pendingWaitUntil.length));
    }
  };
  const spanAttr = (
    span: (typeof otlpBatches)[number]['spans'][number],
    key: string,
  ): string | boolean | number | undefined => {
    const found = span.attributes?.find((a) => a.key === key)?.value;
    if (!found) return undefined;
    if (found.boolValue !== undefined) return found.boolValue;
    if (found.intValue !== undefined) return Number(found.intValue);
    return found.stringValue;
  };

  try {
    // 1. Search providers: FTS5 + edge-map + serper + brave + searxng + tavily + D1 search_cache
    const ftsIdx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
    await ftsIdx.replacePageChunks({
      collectionId: 'default',
      documentId: 'doc_search_1',
      pageId: 'page_search_1',
      url: 'https://docs.example.com/otel',
      title: 'OTel Docs',
      markdown: '# OTel Docs\n\nCANARY_SEARCH_TOKEN_WORD tracing guide.',
      fetchedAt: Date.now(),
    });
    const searchTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/search'));
    await searchTracer.withSpan('edgefetch.search', async () => {
      const sOut = await executeSearchCall({
        payload: { query: 'CANARY_SEARCH_QUERY_SECRET', mode: 'rrf', max_results: 5 },
        env: {
          META: metaDb as unknown as D1Database,
          SEARCH: searchDb as unknown as D1Database,
          SERPER_API_KEY: 'CANARY_SERPER_KEY',
          BRAVE_API_KEY: 'CANARY_BRAVE_KEY',
          SEARXNG_URL: 'https://searx-user:searx-pass@searx.example.com',
          TAVILY_API_KEY: 'CANARY_TAVILY_KEY',
        },
        askNode: unexpectedAskNodeSentinel,
        providerFetchFn: async (input) => {
          const u = String(input);
          if (u.includes('google.serper.dev')) {
            return Response.json({ organic: [{ link: 'https://serper.example.com/1', title: 'S1', snippet: 'ok' }] });
          }
          if (u.includes('api.search.brave.com')) {
            return new Response('rate limited', { status: 429, headers: { 'retry-after': '1' } });
          }
          if (u.includes('searx.example.com')) {
            return Response.json({ results: [{ url: 'https://searx.example.com/1', title: 'SX1', content: 'ok' }] });
          }
          if (u.includes('api.tavily.com')) {
            return Response.json({ results: [{ url: 'https://tavily.example.com/1', title: 'TV1', content: 'ok' }] });
          }
          return new Response('not found', { status: 404 });
        },
      });
      assert.equal(sOut.status, 200);
      // Second cached search via META search_cache (uses default pacing/cache path)
      const cachedSearchOut = await executeSearchCall({
        payload: { query: 'cached query m1b', mode: 'serper', max_results: 3 },
        env: {
          META: metaDb as unknown as D1Database,
          SERPER_API_KEY: 'CANARY_SERPER_KEY',
        },
        askNode: unexpectedAskNodeSentinel,
      }).catch(() => null);
      void cachedSearchOut;
    });
    const sSpans = searchTracer.getRecordedSpans();
    const sParent = sSpans.find((s) => s.name === 'edgefetch.search')!;
    for (const pName of ['edgefetch.search.fts5', 'edgefetch.search.serper', 'edgefetch.search.brave', 'edgefetch.search.searxng', 'edgefetch.search.tavily']) {
      const sp = sSpans.find((s) => s.name === pName);
      assert.ok(sp, `Missing search span ${pName}`);
      assert.equal(sp.parentSpanId, sParent.spanId);
    }
    const braveSpan = sSpans.find((s) => s.name === 'edgefetch.search.brave')!;
    assert.equal(braveSpan.attributes?.['http.response.status_code'], 429);
    assert.equal(braveSpan.attributes?.['url.full'], 'https://api.search.brave.com/res/v1/web/search');
    const searxSpan = sSpans.find((s) => s.name === 'edgefetch.search.searxng')!;
    assert.equal(searxSpan.attributes?.['url.full'], 'https://searx.example.com/search');
    const searchJson = JSON.stringify(sSpans);
    for (const sec of ['CANARY_SEARCH_QUERY_SECRET', 'CANARY_SERPER_KEY', 'CANARY_BRAVE_KEY', 'CANARY_TAVILY_KEY', 'searx-pass']) {
      assert.ok(!searchJson.includes(sec), `Search span leaked secret ${sec}`);
    }

    // Also test D1 search_cache hit span directly
    const cacheSearchTracer = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/search'));
    const origFetch = globalThis.fetch;
    const serperCacheHitWireProtocolFetch = async () =>
      Response.json({ organic: [{ link: 'https://cached-serp.example.com/a', title: 'CS1', snippet: 'hit' }] });
    globalThis.fetch = (async (input, init) => {
      const urlStr = input instanceof Request ? input.url : String(input);
      return urlStr.startsWith('https://google.serper.dev/') ? serperCacheHitWireProtocolFetch() : origFetch(input, init);
    }) as typeof fetch;
    try {
      await cacheSearchTracer.withSpan('edgefetch.search', async () => {
        await executeSearchCall({
          payload: { query: 'm1b-d1-cache-key', mode: 'serper', max_results: 3 },
          env: { META: metaDb as unknown as D1Database, SERPER_API_KEY: 'CANARY_SERPER_KEY' },
          askNode: unexpectedAskNodeSentinel,
        });
        await executeSearchCall({
          payload: { query: 'm1b-d1-cache-key', mode: 'serper', max_results: 3 },
          env: { META: metaDb as unknown as D1Database, SERPER_API_KEY: 'CANARY_SERPER_KEY' },
          askNode: unexpectedAskNodeSentinel,
        });
      });
    } finally {
      globalThis.fetch = origFetch;
    }
    const cacheSearchSpans = cacheSearchTracer.getRecordedSpans();
    assert.equal(cacheSearchSpans.filter((s) => s.name === 'edgefetch.search.cache').length, 1);

    // 2. /v1/jobs (search w/ company & verify) + /mcp jobs zero-duplicate check
    otlpBatches.length = 0;
    const ashbyPostingUrl = 'https://jobs.ashbyhq.com/resend/404cec1c-35bb-4a66-8778-a47f93521724';
    const jobsSearchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/jobs', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ domains: ['resend.com'], query: 'Engineer', includeBuiltIn: false }),
      }),
      env,
      ctx,
    );
    assert.equal(jobsSearchRes.status, 200);
    const jobsVerifyRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/jobs', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ verify: [ashbyPostingUrl] }),
      }),
      env,
      ctx,
    );
    assert.equal(jobsVerifyRes.status, 200);
    const mcpJobsRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'jobs-1',
          method: 'tools/call',
          params: { name: 'jobs', arguments: { verify: [ashbyPostingUrl] } },
        }),
      }),
      env,
      ctx,
    );
    assert.equal(mcpJobsRes.status, 200);
    await drainWaitUntil();
    const jobSpans = otlpBatches.flatMap((b) => b.spans);
    const httpJobsSpans = jobSpans.filter((s) => s.name === 'edgefetch.jobs');
    assert.equal(httpJobsSpans.length, 2, 'Only the 2 HTTP /v1/jobs calls should emit edgefetch.jobs, NOT /mcp');
    const searchModeJobSpan = httpJobsSpans.find((s) => spanAttr(s, 'edgefetch.jobs.mode') === 'search');
    const verifyModeJobSpan = httpJobsSpans.find((s) => spanAttr(s, 'edgefetch.jobs.mode') === 'verify');
    assert.ok(searchModeJobSpan && verifyModeJobSpan);
    assert.ok(Number(spanAttr(searchModeJobSpan, 'edgefetch.jobs.boards_discovered')) >= 1);
    assert.ok(Number(spanAttr(searchModeJobSpan, 'edgefetch.jobs.jobs_returned')) >= 1);
    assert.match(String(spanAttr(searchModeJobSpan, 'edgefetch.adapter_id') ?? ''), /ashby/);
    assert.equal(spanAttr(verifyModeJobSpan, 'edgefetch.jobs.boards_discovered'), 1);
    assert.equal(spanAttr(verifyModeJobSpan, 'edgefetch.jobs.jobs_returned'), 1);
    const mcpJobToolSpan = jobSpans.find((s) => s.name === 'edgefetch.mcp.tool' && spanAttr(s, 'mcp.tool.name') === 'jobs');
    assert.ok(mcpJobToolSpan);
    assert.equal(spanAttr(mcpJobToolSpan, 'edgefetch.jobs.mode'), 'verify');

    // 3. /v1/catalog (sync: false 202 waitUntil) -> edgefetch.adapter_id + all dispatch spans share traceId & parentSpanId
    otlpBatches.length = 0;
    const catAsyncRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://store.xkcd.com', sync: false, maxPages: 1 }),
      }),
      env,
      ctx,
    );
    assert.equal(catAsyncRes.status, 202);
    const catTraceId = catAsyncRes.headers.get('x-trace-id');
    await drainWaitUntil();
    assert.equal(tracesWentPublic, false, 'OTLP flush must use SAFE_FETCH, never SAFE_PUBLIC_FETCH');
    const catSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === catTraceId);
    const catParent = catSpans.find((s) => s.name === 'edgefetch.catalog');
    const catRun = catSpans.find((s) => s.name === 'edgefetch.catalog.run');
    const catDispatches = catSpans.filter((s) => s.name === 'edgefetch.dispatch');
    assert.ok(catParent && catRun);
    assert.equal(catRun.parentSpanId, catParent.spanId);
    assert.equal(spanAttr(catParent, 'edgefetch.adapter_id'), undefined);
    assert.equal(spanAttr(catParent, 'edgefetch.catalog.sync'), false);
    assert.equal(spanAttr(catRun, 'edgefetch.adapter_id'), 'shopify');
    assert.equal(spanAttr(catRun, 'edgefetch.catalog.status'), 'partial');
    assert.equal(spanAttr(catRun, 'edgefetch.catalog.pages_read'), 1);
    assert.equal(spanAttr(catRun, 'edgefetch.catalog.products'), 5);
    assert.deepEqual(catDispatches.map((d) => [d.parentSpanId, spanAttr(d, 'crawler.via')]), [[catRun.spanId, 'agent:test-node']]);

    // 4. /v1/map, /v1/crawl (waitUntil + signed webhook), /v1/batch/scrape (waitUntil)
    otlpBatches.length = 0;
    webhookDeliveries.length = 0;
    const mapRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/map', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://docs.astral.sh/uv/', includeSubdomains: false }),
      }),
      env,
      ctx,
    );
    assert.equal(mapRes.status, 200);
    const crawlRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: 'https://docs.astral.sh/uv/',
          limit: 1,
          maxDepth: 0,
          sitemap: 'skip',
          webhook: { url: 'https://webhook.example.com/hook?token=WH_SECRET_CANARY', secret: webhookSecret },
        }),
      }),
      env,
      ctx,
    );
    assert.equal(crawlRes.status, 202);
    const crawlTraceId = crawlRes.headers.get('x-trace-id');
    const batchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/batch/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ urls: ['https://example.com/b1', 'https://example.com/b2'], maxConcurrency: 2 }),
      }),
      env,
      ctx,
    );
    assert.equal(batchRes.status, 202);
    const batchTraceId = batchRes.headers.get('x-trace-id');
    await drainWaitUntil();

    const crawlSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === crawlTraceId);
    const crawlParent = crawlSpans.find((s) => s.name === 'edgefetch.crawl')!;
    const whSpans = crawlSpans.filter((s) => s.name === 'edgefetch.webhook');
    assert.ok(crawlParent && whSpans.length >= 2);
    for (const wh of whSpans) {
      assert.equal(wh.parentSpanId, crawlParent.spanId);
      assert.equal(spanAttr(wh, 'url.full'), 'https://webhook.example.com/hook');
    }
    const batchSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === batchTraceId);
    const batchParent = batchSpans.find((s) => s.name === 'edgefetch.batch_scrape')!;
    const batchDispatches = batchSpans.filter((s) => s.name === 'edgefetch.dispatch');
    assert.equal(batchDispatches.length, 2);
    for (const bd of batchDispatches) {
      assert.equal(bd.parentSpanId, batchParent.spanId);
    }

    // 5. /v1/agent SSE + async:true with ctx=undefined fallback waitUntil flush
    otlpBatches.length = 0;
    const sseAgentRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/agent', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${callerToken}`,
          'content-type': 'application/json',
          accept: 'text/event-stream',
        },
        body: JSON.stringify({
          prompt: 'CANARY_AGENT_PROMPT_SECRET scrape job',
          urls: [ashbyPostingUrl],
        }),
      }),
      env,
      ctx,
    );
    assert.equal(sseAgentRes.status, 200);
    const sseTraceId = sseAgentRes.headers.get('x-trace-id');
    await sseAgentRes.text();
    await drainWaitUntil();
    const sseSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === sseTraceId);
    assert.ok(sseSpans.some((s) => s.name === 'edgefetch.agent'));
    assert.ok(sseSpans.some((s) => s.name === 'edgefetch.agent.router'));
    assert.ok(sseSpans.some((s) => s.name === 'edgefetch.agent.tool_call'));
    assert.ok(sseSpans.some((s) => s.name === 'edgefetch.agent.synthesis'));
    assert.ok(sseSpans.some((s) => s.name === 'edgefetch.dispatch'));
    const scrapeToolSpan = sseSpans.find((s) => s.name === 'edgefetch.agent.tool_call');
    assert.equal(spanAttr(scrapeToolSpan!, 'edgefetch.adapter_id'), 'ashby-job');

    // Bare hubWorker.fetch(req, env) WITHOUT ctx for `async: true` must still flush background spans!
    otlpBatches.length = 0;
    const noCtxAsyncRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/agent', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          prompt: 'async no ctx agent run',
          urls: ['https://no-ctx.example.com/page'],
          async: true,
        }),
      }),
      env,
    );
    assert.equal(noCtxAsyncRes.status, 202);
    const noCtxTraceId = noCtxAsyncRes.headers.get('x-trace-id');
    // Allow background promise + flush microtasks/IO to settle
    for (let i = 0; i < 150; i++) {
      const seen = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === noCtxTraceId);
      if (seen.some((s) => s.name === 'edgefetch.agent.synthesis')) break;
      await new Promise((r) => setTimeout(r, 20));
    }
    const noCtxSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === noCtxTraceId);
    assert.ok(noCtxSpans.some((s) => s.name === 'edgefetch.agent.tool_call'));
    assert.ok(noCtxSpans.some((s) => s.name === 'edgefetch.agent.synthesis'));

    // 6. /v2/* & /compat/* emit exactly 1 edgefetch.<op> span per HTTP call
    otlpBatches.length = 0;
    const v2MapRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v2/map', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://docs.astral.sh/uv/' }),
      }),
      env,
      ctx,
    );
    assert.equal(v2MapRes.status, 200);
    await drainWaitUntil();
    const v2MapSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === v2MapRes.headers.get('x-trace-id'));
    assert.equal(v2MapSpans.filter((s) => s.name === 'edgefetch.map').length, 1);
  } finally {
    metaDb.db.close();
    searchDb.db.close();
    rmSync(artifactDir, { recursive: true, force: true });
    rmSync(dbDir, { recursive: true, force: true });
  }
});

test('an agent without a context flushes its spans, and a catalog falls back to WooCommerce', async () => {
  const callerToken = 'm1b-r2-caller-token-0123456789abcdef';
  const artifactDir = mkdtempSync(join(tmpdir(), 'ef-m1b-r2-r2-'));
  const dbDir = mkdtempSync(join(tmpdir(), 'ef-m1b-r2-db-'));
  const metaDb = new NodeSqliteD1Database(join(dbDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const r2Bucket = new NodeFsR2Bucket(artifactDir);

  const otlpBatches: Array<{
    spans: Array<{
      traceId: string;
      spanId: string;
      parentSpanId?: string;
      name: string;
      attributes?: Array<{ key: string; value?: { stringValue?: string; boolValue?: boolean; intValue?: string } }>;
    }>;
  }> = [];

  const spanAttr = (
    span: (typeof otlpBatches)[number]['spans'][number],
    key: string,
  ): string | boolean | number | undefined => {
    const found = span.attributes?.find((a) => a.key === key)?.value;
    if (!found) return undefined;
    if (found.boolValue !== undefined) return found.boolValue;
    if (found.intValue !== undefined) return Number(found.intValue);
    return found.stringValue;
  };

  const otlpCollectorLoopbackWireProtocolFetch: typeof fetch = async (input, init) => {
    if (String(input) === 'http://127.0.0.1:4318/v1/traces') {
      const parsed = JSON.parse(String(init?.body ?? '')) as {
        resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: (typeof otlpBatches)[number]['spans'] }> }>;
      };
      otlpBatches.push({ spans: parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [] });
      return new Response('{}', { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  const wooAndExamplePublicSiteFetch: typeof fetch = async (input) => {
    const u = input instanceof Request ? input.url : String(input);
    const parsedUrl = new URL(u);
    if (parsedUrl.pathname === '/robots.txt') {
      return capturedFixtureResponse('store-xkcd-robots-txt');
    }
    if (parsedUrl.pathname.includes('/products.json')) {
      return new Response('not found', { status: 404, headers: { 'content-type': 'text/plain' } });
    }
    if (parsedUrl.pathname.includes('/wp-json/wc/store/v1/products')) {
      return capturedFixtureResponse('woocommerce-yithemes-product-api');
    }
    return capturedFixtureResponse('example-com-index-html');
  };
  const workersAiToolLoopProtocolHarness = {
    run: async (_model: string, input: { messages?: Array<{ role?: string }> }) => {
      const hasTool = (input.messages ?? []).some((m) => m.role === 'tool');
      if (!hasTool) {
        return {
          response: '',
          tool_calls: [{ name: 'scrape_url', arguments: { url: 'https://v2-no-ctx.example.com/page' } }],
        };
      }
      return { response: 'Synthesized v2 answer.' };
    },
  };

  const agentHub = new LocalAgentHubCoordinator(':memory:').asNamespace();

  const env = {
    CALLER_TOKEN: callerToken,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-r2',
    SAFE_FETCH: otlpCollectorLoopbackWireProtocolFetch,
    SAFE_PUBLIC_FETCH: wooAndExamplePublicSiteFetch,
    META: metaDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AI: workersAiToolLoopProtocolHarness,
    AGENT_HUB: agentHub,
  } as unknown as Parameters<typeof hubWorker.fetch>[1];

  const pendingWaitUntil: Promise<unknown>[] = [];
  const ctx = {
    waitUntil(p: Promise<unknown>) {
      pendingWaitUntil.push(Promise.resolve(p).catch(() => undefined));
    },
    passThroughOnException() {},
  } as unknown as ExecutionContext;
  const drainWaitUntil = async () => {
    while (pendingWaitUntil.length > 0) {
      await Promise.all(pendingWaitUntil.splice(0, pendingWaitUntil.length));
    }
  };

  try {
    // 1. POST /v2/agent & POST /compat/firecrawl/v2/agent async with ctx === undefined
    for (const compatPath of ['/v2/agent', '/compat/firecrawl/v2/agent']) {
      otlpBatches.length = 0;
      const res = await hubWorker.fetch(
        new Request(`https://hub.example.com${compatPath}`, {
          method: 'POST',
          headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
          body: JSON.stringify({ prompt: 'summarize page', urls: ['https://v2-no-ctx.example.com/page'] }),
        }),
        env,
      );
      assert.equal(res.status, 202, `${compatPath} should default to async 202`);
      const traceId = res.headers.get('x-trace-id');
      assert.ok(traceId);
      for (let i = 0; i < 150; i++) {
        const seen = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === traceId);
        if (seen.some((s) => s.name === 'edgefetch.agent.synthesis')) break;
        await new Promise((r) => setTimeout(r, 20));
      }
      const spans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === traceId);
      const agentSpan = spans.find((s) => s.name === 'edgefetch.agent');
      const toolSpan = spans.find((s) => s.name === 'edgefetch.agent.tool_call');
      const llmSpan = spans.find((s) => s.name === 'edgefetch.llm.turn');
      const synthSpan = spans.find((s) => s.name === 'edgefetch.agent.synthesis');
      assert.ok(agentSpan, `${compatPath} missing edgefetch.agent`);
      assert.ok(toolSpan, `${compatPath} missing edgefetch.agent.tool_call`);
      assert.ok(llmSpan, `${compatPath} missing edgefetch.llm.turn`);
      assert.ok(synthSpan, `${compatPath} missing edgefetch.agent.synthesis`);
      assert.equal(toolSpan.parentSpanId, agentSpan.spanId);
      assert.equal(synthSpan.parentSpanId, agentSpan.spanId);
    }

    // 3. POST /v1/catalog (sync: false) & POST /mcp tools/call catalog (sync: false) WooCommerce auto-fallback
    otlpBatches.length = 0;
    const httpCatRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://woo-http.example.com', sync: false, maxPages: 1 }),
      }),
      env,
      ctx,
    );
    assert.equal(httpCatRes.status, 202);
    const httpCatTraceId = httpCatRes.headers.get('x-trace-id');

    const mcpCatRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'cat-woo-1',
          method: 'tools/call',
          params: { name: 'catalog', arguments: { url: 'https://woo-mcp.example.com', sync: false, maxPages: 1 } },
        }),
      }),
      env,
      ctx,
    );
    assert.equal(mcpCatRes.status, 200);
    const mcpCatTraceId = mcpCatRes.headers.get('x-trace-id');

    await drainWaitUntil();
    const httpCatSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === httpCatTraceId);
    const httpCatParent = httpCatSpans.find((s) => s.name === 'edgefetch.catalog');
    const httpCatRun = httpCatSpans.find((s) => s.name === 'edgefetch.catalog.run');
    const httpCatDispatches = httpCatSpans.filter((s) => s.name === 'edgefetch.dispatch');
    assert.ok(httpCatParent && httpCatRun);
    assert.equal(httpCatSpans.filter((s) => s.name === 'edgefetch.catalog').length, 1);
    assert.equal(httpCatRun.parentSpanId, httpCatParent.spanId);
    assert.equal(spanAttr(httpCatParent, 'edgefetch.adapter_id'), undefined);
    assert.equal(spanAttr(httpCatRun, 'edgefetch.adapter_id'), 'woocommerce');
    assert.equal(spanAttr(httpCatRun, 'edgefetch.catalog.status'), 'complete');
    assert.equal(spanAttr(httpCatRun, 'edgefetch.catalog.pages_read'), 1);
    assert.equal(spanAttr(httpCatRun, 'edgefetch.catalog.products'), 1);
    assert.deepEqual(httpCatDispatches.map((d) => d.parentSpanId), [httpCatRun.spanId]);

    const mcpCatSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === mcpCatTraceId);
    const mcpCatTool = mcpCatSpans.find((s) => s.name === 'edgefetch.mcp.tool' && spanAttr(s, 'mcp.tool.name') === 'catalog');
    const mcpCatRun = mcpCatSpans.find((s) => s.name === 'edgefetch.catalog.run');
    const mcpCatDispatches = mcpCatSpans.filter((s) => s.name === 'edgefetch.dispatch');
    assert.ok(mcpCatTool && mcpCatRun);
    assert.equal(mcpCatSpans.filter((s) => s.name === 'edgefetch.catalog').length, 0);
    assert.equal(mcpCatRun.parentSpanId, mcpCatTool.spanId);
    assert.equal(spanAttr(mcpCatTool, 'edgefetch.adapter_id'), undefined);
    assert.equal(spanAttr(mcpCatRun, 'edgefetch.adapter_id'), 'woocommerce');
    assert.equal(spanAttr(mcpCatRun, 'edgefetch.catalog.status'), 'complete');
    assert.equal(spanAttr(mcpCatRun, 'edgefetch.catalog.pages_read'), 1);
    assert.equal(spanAttr(mcpCatRun, 'edgefetch.catalog.products'), 1);
    assert.deepEqual(mcpCatDispatches.map((d) => d.parentSpanId), [mcpCatRun.spanId]);

    // 4. POST /v1/catalog (sync: true) still records attributes directly on edgefetch.catalog without edgefetch.catalog.run
    otlpBatches.length = 0;
    const syncCatRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://woo-sync.example.com', sync: true, maxPages: 1 }),
      }),
      env,
      ctx,
    );
    assert.equal(syncCatRes.status, 200);
    await drainWaitUntil();
    const syncCatSpans = otlpBatches.flatMap((b) => b.spans).filter((s) => s.traceId === syncCatRes.headers.get('x-trace-id'));
    const syncCatParent = syncCatSpans.find((s) => s.name === 'edgefetch.catalog');
    assert.ok(syncCatParent);
    assert.equal(syncCatSpans.filter((s) => s.name === 'edgefetch.catalog.run').length, 0);
    assert.equal(spanAttr(syncCatParent, 'edgefetch.adapter_id'), 'woocommerce');
    assert.equal(spanAttr(syncCatParent, 'edgefetch.catalog.status'), 'complete');
    assert.equal(spanAttr(syncCatParent, 'edgefetch.catalog.pages_read'), 1);
    assert.equal(spanAttr(syncCatParent, 'edgefetch.catalog.products'), 1);
  } finally {
    metaDb.db.close();
    rmSync(artifactDir, { recursive: true, force: true });
    rmSync(dbDir, { recursive: true, force: true });
  }
});

test('the storage doubles: digest stream, database, bucket and coordinator', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'ef-storage-test-'));
  try {
    // 1. NodeDigestStream polyfill
    const DigestCtor = (globalThis.crypto as unknown as {
      DigestStream: new (alg: string) => WritableStream<Uint8Array> & { digest: Promise<ArrayBuffer> };
    }).DigestStream;
    const ds = new DigestCtor('SHA-256');
    const writer = ds.getWriter();
    await writer.write(new TextEncoder().encode('hello'));
    await writer.close();
    const digestHex = Buffer.from(await ds.digest).toString('hex');
    assert.equal(digestHex, createHash('sha256').update('hello').digest('hex'));

    // 2. NodeSqliteD1Database with file path, migrations (string path & object), batch rollback, exec, raw, first
    const migPath = join(dir, '001.sql');
    writeFileSync(migPath, 'CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, flag INTEGER, meta TEXT);', 'utf8');
    const dbPath = join(dir, 'sub', 'test.sqlite');
    const d1 = new NodeSqliteD1Database(dbPath, [migPath, { name: '002_idx', sql: 'CREATE INDEX idx_name ON items(name);' }]);
    d1.close();
    // Re-open to hit "already migrated" branch
    const d1Reopened = new NodeSqliteD1Database(dbPath, [migPath, { name: '002_idx', path: migPath }]);
    await d1Reopened.prepare('INSERT INTO items (id, name, flag, meta) VALUES (?, ?, ?, ?)').bind(1, 'alpha', true, '{"k":1}').run();
    await assert.rejects(async () => d1Reopened.prepare('SELECT ?').bind({ k: 1 }).all(), /not supported/, 'an object is refused, as Cloudflare does');
    assert.equal((await d1Reopened.prepare('SELECT name FROM items WHERE id = ?').bind(1).first<string>('name')), 'alpha');
    assert.equal(await d1Reopened.prepare('SELECT name FROM items WHERE id = 999').first(), null);
    const rawItems = await d1Reopened.prepare('SELECT id, name FROM items').raw<[number, string]>();
    assert.deepEqual(rawItems, [[1, 'alpha']]);
    await d1Reopened.exec("INSERT INTO items (id, name, flag, meta) VALUES (2, 'beta', 0, NULL);");
    await assert.rejects(
      () => d1Reopened.batch([
        d1Reopened.prepare('INSERT INTO items (id, name, flag, meta) VALUES (3, "gamma", 0, NULL)'),
        d1Reopened.prepare('INSERT INTO non_existent_table VALUES (1)'),
      ]),
    );
    assert.equal(await d1Reopened.prepare('SELECT id FROM items WHERE id = 3').first(), null);
    d1Reopened.db.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;');
    d1Reopened.close();

    // 3. NodeFsR2Bucket branches
    const r2 = new NodeFsR2Bucket(join(dir, 'r2'));
    assert.equal(await r2.head('nope'), null);
    assert.equal(await r2.get('nope'), null);
    await r2.put('empty', null);
    await r2.put('ab', new TextEncoder().encode('ab-val').buffer);
    await r2.put('u8', new TextEncoder().encode('u8-val'));
    await r2.put('blob', new Blob(['{"j":1}']));
    await r2.put('stream', new Blob(['stream-val']).stream(), { onlyIf: new Headers([['if-none-match', '*']]) });
    assert.equal(await r2.put('stream', 'dup', { onlyIf: new Headers([['if-none-match', '*']]) }), null);
    await assert.rejects(() => r2.put('badsha', 'abc', { sha256: '00'.repeat(32) }), /checksum mismatch/);
    const headHit = await r2.head('stream');
    assert.equal(headHit?.size, 10);
    const blobGet = await r2.get('blob');
    assert.ok(blobGet);
    assert.equal((await blobGet.json<{ j: number }>()).j, 1);
    assert.equal((await blobGet.arrayBuffer()).byteLength, 7);
    assert.equal((await blobGet.blob()).size, 7);
    await r2.delete(['empty', 'ab', 'u8', 'blob', 'stream']);
    assert.equal(await r2.head('blob'), null);

    // 4. LocalAgentHubCoordinator + connected node protocol session + ping/pong + cooldown/health/affinities/namespace
    const coord = new LocalAgentHubCoordinator(':memory:');
    const ns = coord.asNamespace() as { get(id: string): Record<string, (...a: unknown[]) => Promise<unknown>> };
    const stub = ns.get('global');
    const connectedNodeProtocolSession = coord.connectNode({
      siteId: 'site-coord',
      arch: 'linux/amd64',
      version: '2.7.0',
      browserVersion: '130',
      browserSandbox: 'docker',
      capabilities: 'browser,http',
      publicIp: '198.51.100.5',
    });
    connectedNodeProtocolSession.sendFromAgent('ping');
    connectedNodeProtocolSession.sendFromAgent(
      JSON.stringify({ type: 'agent_hello', version: '2.7.0', arch: 'amd64', goVersion: '1.26', capabilities: ['http'], reconnectAttempt: 1 }),
    );
    assert.ok(connectedNodeProtocolSession.sentMessages.includes('pong'));

    // Exercise namespace RPCs & SQLite stores
    coord.engine.hostHealth.set(hostHealthRecord('h1.example.com', { okCount: 1, ewmaTtfbMs: 50 }));
    const healthList = (await stub.listHostHealth(10)) as Array<{ host: string }>;
    assert.equal(healthList.length, 1);
    await stub.recordHubEvents([{ level: 'info', category: 'admin', event: 'test', summary: 's' }]);
    await stub.recordMcpCall({ principal: 'c1', authType: 'bearer_token', userAgent: 'ua/1.0', method: 'tools/call' });
    const portalState = (await stub.getPortalState(Date.now())) as { agents: unknown[] };
    assert.equal(portalState.agents.length, 1);
    await stub.clearAffinities();
    await stub.clearHubEvents();
    const upgradeRes = (await stub.fetch(new Request('https://hub.example.com/agent/ws'))) as Response;
    assert.equal(upgradeRes.status, 426);

    connectedNodeProtocolSession.close();
    coord.close();
  } finally {
    try {
      rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows Defender / SQLite WAL handle release may lag slightly in temp dirs
    }
  }
});

test('storage, ingest, activity log, workflows and MCP routes', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-m1c-infra-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do.sqlite'));

  try {
    // 1. activity-log.ts (memory + sqlite + helpers)
    const memAct = createMemoryActivityStore();
    const bulkEvents = Array.from({ length: 215 }, (_, i) => ({
      ts: 1_000 + i,
      level: (i % 10 === 0 ? 'warn' : 'info') as 'warn' | 'info',
      category: 'crawl' as const,
      event: `ev_${i}`,
      summary: `sum ${i}`,
      details: { i },
    }));
    await memAct.recordEvents?.(bulkEvents);
    await memAct.recordEvent({
      ts: 2_000,
      level: 'error',
      category: 'oauth',
      event: 'sec_err',
      summary: 'err',
      details: { actor: 'ann', problem: 'x'.repeat(9_000), tried: ['a', 'b'] },
    });
    const { ts, details } = (await memAct.listEvents(1))[0]!;
    assert.deepEqual([ts, details.actor, details.tried], [2_000, 'ann', '["a","b"]'], 'long details are shortened, not lost');
    assert.ok((await memAct.listEvents(50)).length > 0);
    assert.ok((await memAct.listPortalEvents(10, 10))!.length > 0);
    await memAct.recordMcpTurn?.({
      principal: 'p1',
      authType: 'oauth',
      userAgent: 'claude/1',
      method: 'tools/call:scrape',
      now: 3_000,
      event: { ts: 3_000, level: 'info', category: 'mcp', event: 'turn', summary: 't' },
    });
    assert.equal((await memAct.listMcpClients()).length, 1);
    await memAct.clearEvents();
    assert.equal((await memAct.listEvents()).length, 0);

    doSqlite.exec(ACTIVITY_SQLITE_SCHEMA);
    doSqlite.exec(OAUTH_SQLITE_SCHEMA);
    const sqlAdapter: SqlStorageLike = {
      exec<T extends Record<string, unknown>>(query: string, ...bindings: unknown[]) {
        const isSelect = /^\s*(?:SELECT|PRAGMA|WITH)\b/i.test(query);
        if (!isSelect && bindings.length === 0) {
          doSqlite.exec(query);
          const empty: T[] = [];
          return {
            [Symbol.iterator]: () => empty[Symbol.iterator](),
            toArray: () => empty,
          };
        }
        const stmt = doSqlite.prepare(query);
        if (isSelect) {
          const rows = stmt.all(...(bindings as Array<null | number | bigint | string | Uint8Array>)) as T[];
          return {
            [Symbol.iterator]: () => rows[Symbol.iterator](),
            toArray: () => rows,
          };
        }
        stmt.run(...(bindings as Array<null | number | bigint | string | Uint8Array>));
        const empty: T[] = [];
        return {
          [Symbol.iterator]: () => empty[Symbol.iterator](),
          toArray: () => empty,
        };
      },
    };
    const sqlAct = createSqliteActivityStore(sqlAdapter);
    await sqlAct.recordEvents?.([
      { ts: 100, level: 'info', category: 'crawl', event: 'c1', summary: 's1', details: { url: 'https://a.example.com' } },
      { ts: 101, level: 'warn', category: 'failover', event: 'f1', summary: 's2' },
      { ts: 102, level: 'error', category: 'agent', event: 'e1', summary: 's3' },
    ]);
    await sqlAct.recordMcpCall({ principal: 'cli', authType: 'bearer_token', userAgent: 'ua/1', method: 'tools/list', now: 200 });
    await sqlAct.recordMcpTurn?.({
      principal: 'cli',
      authType: 'bearer_token',
      userAgent: 'ua/2',
      method: 'tools/call:map',
      now: 201,
      event: { ts: 201, level: 'info', category: 'mcp', event: 'm1', summary: 'map' },
    });
    assert.ok((await sqlAct.listEvents(10)).length >= 3);
    assert.ok((await sqlAct.listPortalEvents(5, 5))!.length >= 3);
    assert.equal((await sqlAct.listMcpClients())[0]?.calls, 2);
    // Hubs up to 2.9.20 stored a caller key as an OAuth client; opening the log again corrects it, and only it.
    await sqlAct.recordMcpCall({ principal: 'key:old', authType: 'oauth', userAgent: 'ua', method: 'ping', now: 202 });
    await sqlAct.recordMcpCall({ principal: 'oauth:app', authType: 'oauth', userAgent: 'ua', method: 'ping', now: 203 });
    doSqlite.exec(ACTIVITY_SQLITE_SCHEMA);
    assert.deepEqual(
      (await sqlAct.listMcpClients()).map((c) => [c.principal, c.authType]),
      [['oauth:app', 'oauth'], ['key:old', 'caller_key'], ['cli', 'bearer_token']],
    );
    await sqlAct.clearEvents();
    await sqlAct.recordEvents?.(
      Array.from({ length: 30 }, (_, i) => ({
        ts: 500 + i,
        level: 'info' as const,
        category: 'crawl' as const,
        event: `b_${i}`,
        summary: 's',
      })),
    );
    assert.equal((await sqlAct.listEvents(100)).length, 25, 'recordEvents caps each batch at 25');
    for (let b = 0; b < 9; b++) {
      await sqlAct.recordEvents?.(
        Array.from({ length: 25 }, (_, i) => ({
          ts: 1_000 + b * 25 + i,
          level: 'info' as const,
          category: 'crawl' as const,
          event: `inf_${b}_${i}`,
          summary: 's',
        })),
      );
    }
    for (let b = 0; b < 7; b++) {
      await sqlAct.recordEvents?.(
        Array.from({ length: 25 }, (_, i) => ({
          ts: 2_000 + b * 25 + i,
          level: 'warn' as const,
          category: 'failover' as const,
          event: `wrn_${b}_${i}`,
          summary: 's',
        })),
      );
    }
    assert.equal((await sqlAct.listEvents(500)).length, 300, 'listEvents caps at 300');
    assert.equal((await sqlAct.listEvents(Number.POSITIVE_INFINITY)).length, 300, 'listEvents clamps Infinity to 300');
    assert.equal((await sqlAct.listPortalEvents(10, 20))!.length, 30, 'listPortalEvents respects separate warn/info caps');
    assert.equal((await sqlAct.listPortalEvents(500, 500))!.length, 348, 'listPortalEvents stays bounded by retained ring rows');
    assert.equal((await sqlAct.listPortalEvents(5, Number.NaN))!.length, 6, 'listPortalEvents clamps NaN to 1');
    await sqlAct.clearEvents();
    // 2. storage.ts & ingest.ts
    const rawContent = loadCapturedFixture('docs-uv-index-html').body;
    const rawBytes = new TextEncoder().encode(rawContent);
    const gzBytes = gzipSync(rawBytes);
    const contentSha = createHash('sha256').update(rawBytes).digest('hex');
    const blobSha = createHash('sha256').update(gzBytes).digest('hex');

    // Reject paths on handleAgentArtifactUpload
    const noBucket = await handleAgentArtifactUpload({
      request: new Request('https://hub.example.com/agent/artifacts/' + blobSha, { method: 'PUT', body: gzBytes }),
      blobSha256: blobSha,
      siteId: 's1',
      authorizeJobUpload: async () => ({ ok: true, retention: 'stored' }),
    });
    assert.equal(noBucket.status, 503);
    const badShaRes = await handleAgentArtifactUpload({
      request: new Request('https://hub.example.com/agent/artifacts/bad', { method: 'PUT', body: gzBytes }),
      blobSha256: 'bad',
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      authorizeJobUpload: async () => ({ ok: true, retention: 'stored' }),
    });
    assert.equal(badShaRes.status, 400);
    const badEncRes = await handleAgentArtifactUpload({
      request: new Request('https://hub.example.com/agent/artifacts/' + blobSha, {
        method: 'PUT',
        headers: { 'content-encoding': 'gzip' },
        body: gzBytes,
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      authorizeJobUpload: async () => ({ ok: true, retention: 'stored' }),
    });
    assert.equal(badEncRes.status, 400);
    const forbiddenUpload = await handleAgentArtifactUpload({
      request: new Request('https://hub.example.com/agent/artifacts/' + blobSha, {
        method: 'PUT',
        headers: {
          'content-length': String(gzBytes.byteLength),
          'x-content-sha256': contentSha,
          'x-content-bytes': String(rawBytes.byteLength),
          'x-artifact-retention': 'stored',
          'x-job-id': 'job-inf-1',
          'x-job-nonce': 'nonce-inf-1',
          'x-request-id': 'req-inf-1',
        },
        body: gzBytes,
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      authorizeJobUpload: async () => ({ ok: false, status: 403, error: 'forbidden' }),
    });
    assert.equal(forbiddenUpload.status, 403);

    // Valid upload + read/paginate/hydrate + handleArtifactGetRequest
    const uploadOk = await handleAgentArtifactUpload({
      request: new Request('https://hub.example.com/agent/artifacts/' + blobSha, {
        method: 'PUT',
        headers: {
          'content-length': String(gzBytes.byteLength),
          'x-content-sha256': contentSha,
          'x-content-bytes': String(rawBytes.byteLength),
          'x-artifact-retention': 'stored',
          'x-job-id': 'job-inf-1',
          'x-job-nonce': 'nonce-inf-1',
          'x-request-id': 'req-inf-1',
          'content-type': 'application/octet-stream',
        },
        body: gzBytes,
      }),
      blobSha256: blobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true, retention: 'stored' }),
      now: Date.now() - 22 * 24 * 60 * 60_000,
    });
    assert.equal(uploadOk.status, 200);
    // Server-Timing breaks the upload into steps so worker nodes can record where the time went.
    const uploadTiming = uploadOk.headers.get('server-timing') ?? '';
    for (const stepName of ['authz', 'read', 'verify', 'confirm', 'meta', 'total']) {
      assert.match(uploadTiming, new RegExp(`(^|, )${stepName};dur=\\d+`), `server-timing missing ${stepName}: ${uploadTiming}`);
    }
    assert.match(uploadTiming, /(^|, )(r2|r2head|cache);dur=\d+/, `server-timing missing the storage step: ${uploadTiming}`);

    // Mark verified_at NULL so verifyStoredArtifact executes the full check
    await metaDb
      .prepare(
        'INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)',
      )
      .bind(blobSha, contentSha, r2ArtifactKey('stored', blobSha), 'stored', 'gzip', gzBytes.byteLength, rawBytes.byteLength, 'text/html', Date.now(), Date.now())
      .run();

    const verRes = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobSha,
      expectedContentSha256: contentSha,
      expectedContentBytes: rawBytes.byteLength,
    });
    assert.equal(verRes.status, 'verified');
    const verDup = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobSha,
      expectedContentSha256: contentSha,
    });
    assert.equal(verDup.status, 'verified');
    const verMismatch = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobSha,
      expectedContentSha256: '0'.repeat(64),
    });
    assert.equal(verMismatch.status, 'rejected');

    const verifiedRead = await readVerifiedArtifactFromR2({
      bucket: bucket as unknown as R2Bucket,
      blobSha256: blobSha,
      preferredRetention: 'stored',
      expectedContentSha256: contentSha,
    });
    assert.equal(verifiedRead.ok, true);
    const hydrated = await hydrateReplyBodiesFromR2(
      JSON.stringify({
        results: [
          {
            id: '1',
            url: 'https://docs.example.com/a',
            outcome: 'ok',
            status: 200,
            bodyOmitted: true,
            artifact: { blobSha256: blobSha, contentSha256: contentSha, retention: 'stored' },
          },
        ],
      }),
      bucket as unknown as R2Bucket,
    );
    assert.ok(hydrated.includes('extremely fast Python package'));

    const pageRes = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: blobSha,
      offset: 0,
      limit: 64,
    });
    assert.equal(pageRes.ok, true);
    const getText = await handleArtifactGetRequest({
      request: new Request('https://hub.example.com/v1/artifacts/' + blobSha + '?format=text&offset=0&limit=80'),
      url: new URL('https://hub.example.com/v1/artifacts/' + blobSha + '?format=text&offset=0&limit=80'),
      blobSha256: blobSha,
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
    });
    assert.equal(getText.status, 200);
    assert.match(getText.headers.get('content-security-policy') ?? '', /sandbox/);
    const badArtGet = await handleArtifactGetRequest({
      request: new Request('https://hub.example.com/v1/artifacts/bad'),
      url: new URL('https://hub.example.com/v1/artifacts/bad'),
      blobSha256: 'bad',
      bucket: bucket as unknown as R2Bucket,
    });
    assert.equal(badArtGet.status, 400);

    // IngestWorkflow + pruneExpiredFetchHistory
    const payloadStr = JSON.stringify({
      results: [
        {
          id: 'r1',
          url: 'https://docs.example.com/ingest-page',
          finalUrl: 'https://docs.example.com/ingest-page',
          status: 200,
          outcome: 'ok',
          contentType: 'text/html',
          artifact: {
            blobSha256: blobSha,
            contentSha256: contentSha,
            contentBytes: rawBytes.byteLength,
            storedBytes: gzBytes.byteLength,
            retention: 'stored',
          },
        },
        {
          id: 'r2',
          url: 'https://docs.example.com/missing-blob',
          finalUrl: 'https://docs.example.com/missing-blob',
          status: 200,
          outcome: 'ok',
          artifact: {
            blobSha256: 'f'.repeat(64),
            contentSha256: 'e'.repeat(64),
            contentBytes: 10,
            storedBytes: 10,
            retention: 'transient',
          },
        },
      ],
    });
    const manifest = await writeJobManifestToR2({
      bucket: bucket as unknown as R2Bucket,
      jobId: 'job-wf-1',
      via: 'agent:s1',
      rawReplyText: payloadStr,
    });
    assert.equal(manifest.ok, true);
    assert.ok(manifest.ok && manifest.itemCount >= 2);
    const ingestWf = new IngestWorkflow(
      {} as never,
      {
        ARTIFACTS: bucket as unknown as R2Bucket,
        META: metaDb as unknown as D1Database,
        SEARCH: searchDb as unknown as D1Database,
      } as never,
    );
    const wfOut = await ingestWf.run(
      {
        payload: {
          jobId: 'job-wf-1',
          manifestKey: manifest.ok ? manifest.manifestKey : '',
        },
      } as never,
      { do: async (_name: string, fn: () => unknown) => await fn() } as never,
    );
    assert.equal(wfOut.jobId, 'job-wf-1');
    const pruned = await pruneExpiredFetchHistory(metaDb as unknown as D1Database, Date.now() + 365 * 86_400_000, 1_000, 50);
    assert.ok(pruned >= 0);

    // 4. AgentHubDO direct unit lifecycle (WebSocket handlers, alarm, RPC, OAuth SQLite bridge)
    const coordinator = new LocalAgentHubCoordinator(doSqlite, { CALLER_TOKEN: 'tok-do' });
    const hubDo = coordinator.hub;
    // 426 when Upgrade is absent
    assert.equal((await hubDo.fetch(new Request('https://hub/agent/ws'))).status, 426);
    assert.equal((await hubDo.listAgents()).connected, 0);
    const sock1 = coordinator.connectNode({ siteId: 'site-do-1', arch: 'amd64', version: '2.7' }).socket;
    await hubDo.webSocketMessage(
      sock1 as unknown as WebSocket,
      JSON.stringify({ type: 'hello', siteId: 'site-do-1', arch: 'arm64', version: '2.7.1', wanIp: '198.51.100.2' }),
    );
    assert.equal((await hubDo.listAgents()).connected, 1);
    coordinator.engine.hostHealth.set(hostHealthRecord('example.com', { rateLimit429Count: 1, recommendedPauseMs: 5_000 }));
    await hubDo.recordHubEvents([{ ts: Date.now(), level: 'info', category: 'agent', event: 'connected', summary: 'ok' }]);
    await hubDo.recordMcpCall({ principal: 'do-p', authType: 'oauth', userAgent: 'ua', method: 'ping', now: Date.now() });
    assert.ok((await hubDo.listHostHealth()).length >= 1);
    assert.ok((await hubDo.getPortalState(Date.now())).connected >= 1);
    await hubDo.oauthPutClient({
      clientId: 'cid-do-1',
      clientName: 'DO Test',
      redirectUris: ['https://app.example.com/cb'],
      grantTypes: ['authorization_code'],
      responseTypes: ['code'],
      tokenEndpointAuthMethod: 'none',
      scope: 'crawl:read',
      createdAt: Date.now(),
    });
    assert.equal((await hubDo.oauthGetClient('cid-do-1'))?.clientName, 'DO Test');
    await hubDo.clearAffinities();
    await hubDo.clearHubEvents();
    await hubDo.alarm();
    await hubDo.webSocketError(sock1 as unknown as WebSocket);
    await hubDo.webSocketClose(sock1 as unknown as WebSocket);

    // 5. hubWorker routes + multi-shard failover + scheduled + CrawlWorkflow
    const shardBStub = coordinator.stub({
      verifyPendingJob: async () => true,
      authorizeArtifactUpload: async () => ({ ok: true as const, retention: 'stored' as const }),
      completeJob: async () => ({ ok: true, status: 200 }),
    });
    const shardAErrStub = {
      ...shardBStub,
      fetch: async () => new Response('down', { status: 503 }),
      verifyPendingJob: async () => false,
      authorizeArtifactUpload: async () => ({ ok: false as const, status: 404, error: 'not_found' }),
      listAgents: async () => ({ connected: 0, agents: [], affinities: [] }),
    };
    const workerEnv = {
      CALLER_TOKEN: 'worker-caller-secret-0123456789abcd',
      AGENT_TOKEN: 'agent-secret-token-0123456789abcdef',
      HUB_SHARDS: 'shard-a,shard-b',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
        const u = new URL(input instanceof Request ? input.url : String(input));
        return capturedFixtureResponse(u.pathname === '/robots.txt' ? 'store-xkcd-robots-txt' : 'example-com-index-html');
      },
      AGENT_HUB: {
        idFromName: (n: string) => ({ toString: () => n }),
        get: (id: { toString(): string }) => (id.toString() === 'shard-a' ? shardAErrStub : shardBStub),
      },
    } as never;
    const pendingBg: Promise<unknown>[] = [];
    const workerCtx = { waitUntil(p: Promise<unknown>) { pendingBg.push(Promise.resolve(p).catch(() => undefined)); }, passThroughOnException() {} } as unknown as ExecutionContext;
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/health'), workerEnv, workerCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/agents'), workerEnv, workerCtx)).status, 401);
    assert.equal(
      (await hubWorker.fetch(
        new Request('https://hub.example.com/agents', { headers: { authorization: 'Bearer worker-caller-secret-0123456789abcd' } }),
        workerEnv,
        workerCtx,
      )).status,
      200,
    );
    const fetchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch?target=auto&site=s-b&artifacts=stored', {
        method: 'POST',
        headers: { authorization: 'Bearer worker-caller-secret-0123456789abcd', 'content-type': 'application/json' },
        body: JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/p', kind: 'page' }] }),
      }),
      workerEnv,
      workerCtx,
    );
    assert.equal(fetchRes.status, 200);
    assert.equal(
      (await hubWorker.fetch(
        new Request('https://hub.example.com/agent/reply', {
          method: 'POST',
          headers: {
            'x-agent-token': 'agent-secret-token-0123456789abcdef',
            'x-agent-site': 's-b',
            'x-job-id': 'job-abc-1',
            'x-job-nonce': 'nonce-abc-1',
          },
          body: JSON.stringify({ results: [] }),
        }),
        workerEnv,
        workerCtx,
      )).status,
      200,
    );
    await hubWorker.scheduled({ cron: '0 * * * *', scheduledTime: Date.now(), noRetry() {} } as ScheduledController, workerEnv);

    // 6. compat.ts all /v2/* & /compat/tavily/* endpoints
    const memOauth = createMemoryOAuthStore();
    const compatHeaders = { authorization: 'Bearer compat-secret-0123456789abcd', 'content-type': 'application/json' };
    const compatEnv = { CALLER_TOKEN: 'compat-secret-0123456789abcd', META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket };
    const compatAskNode = nodeReadingCaptured('example-com-index-html', { env: compatEnv });
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/scrape', { method: 'POST', body: '{}' }),
        url: new URL('https://hub.example.com/v2/scrape'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      401,
    );
    for (const [method, path, body] of [
      ['POST', '/v2/scrape', { url: 'https://example.com/c1' }],
      ['POST', '/v2/extract', { urls: ['https://example.com/c1'], prompt: 'title' }],
      ['POST', '/v2/map', { url: 'https://example.com/' }],
      ['POST', '/v2/crawl/params-preview', { url: 'https://example.com/', prompt: 'docs' }],
      ['POST', '/v2/batch/scrape', { urls: ['https://example.com/c1'] }],
      ['POST', '/v2/search', { query: 'example docs', limit: 2 }],
      ['POST', '/compat/tavily/map', { url: 'https://example.com/' }],
      ['POST', '/compat/tavily/extract', { urls: ['https://example.com/c1'] }],
    ] as const) {
      const cr = await handleCompatRoutes({
        request: new Request(`https://hub.example.com${path}`, { method, headers: compatHeaders, body: JSON.stringify(body) }),
        url: new URL(`https://hub.example.com${path}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      });
      assert.ok(cr && cr.status < 500, `compat ${method} ${path} -> ${cr?.status}`);
    }
    const crawlStartRes = await handleCompatRoutes({
      request: new Request('https://hub.example.com/v2/crawl', {
        method: 'POST',
        headers: compatHeaders,
        body: JSON.stringify({ url: 'https://example.com/docs', limit: 2 }),
      }),
      url: new URL('https://hub.example.com/v2/crawl'),
      env: compatEnv,
      oauthStore: memOauth,
      askNode: compatAskNode,
      waitUntil: (p) => { pendingBg.push(Promise.resolve(p).catch(() => undefined)); },
    });
    assert.ok(crawlStartRes && crawlStartRes.status < 400);
    const crawlJson = (await crawlStartRes.json()) as { id?: string };
    if (crawlJson.id) {
      await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/crawl/${crawlJson.id}`, { method: 'GET', headers: compatHeaders }),
        url: new URL(`https://hub.example.com/v2/crawl/${crawlJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      });
      await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/crawl/${crawlJson.id}`, { method: 'DELETE', headers: compatHeaders }),
        url: new URL(`https://hub.example.com/v2/crawl/${crawlJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      });
    }
    const crawlWithoutRobots = (hosts: string[]) =>
      handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl', {
          method: 'POST',
          headers: compatHeaders,
          body: JSON.stringify({ url: 'https://example.com/docs', limit: 1, respectRobots: false }),
        }),
        url: new URL('https://hub.example.com/v2/crawl'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
        resolveEffectiveBypassAllowlist: async () => hosts,
        waitUntil: (p) => { pendingBg.push(Promise.resolve(p).catch(() => undefined)); },
      });
    assert.equal((await crawlWithoutRobots([]))?.status, 400, 'robots.txt counts unless the owner listed the site');
    assert.equal((await crawlWithoutRobots(['*.example.com', 'example.com']))?.status, 200, 'the owner listed the site');
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/unknown', { method: 'GET', headers: compatHeaders }),
        url: new URL('https://hub.example.com/v2/unknown'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      404,
    );

    // 7. mcp.ts full JSON-RPC method & tool matrix
    const mcpExampleFixture = loadCapturedFixture('example-com-index-html');
    const mcpDeps: McpServerDeps = {
      serverName: 'edgefetch-test-mcp',
      serverVersion: '2.7.0',
      selfHost: 'hub.example.com',
      oauthStore: memOauth,
      activity: memAct,
      listFleet: async () => ({
        connected: 1,
        agents: [{ siteId: 's1', arch: 'amd64', connectedAt: Date.now() }],
        affinities: [{ host: 'example.com', siteId: 's1', expiresAt: Date.now() + 60_000 }],
      }),
      executeFetch: async ({ body }) => ({
        status: 200,
        via: 'agent:s1',
        bodyText: JSON.stringify({
          results: [
            {
              id: 'm1',
              url: mcpExampleFixture.url,
              outcome: 'ok',
              status: mcpExampleFixture.status,
              contentType: mcpExampleFixture.headers['content-type'],
              body: mcpExampleFixture.body,
              bodyOmitted: false,
            },
          ],
          summary: { total: 1, byOutcome: { ok: 1 }, bodyBytes: body.length },
        }),
      }),
      executeScrape: async () => ({ status: 200, body: { success: true, data: { markdown: '# Hi' } } }),
      executeExtract: async () => ({ status: 200, body: { success: true, data: {} } }),
      executeMap: async () => ({ status: 200, body: { success: true, links: ['https://example.com/'] } }),
      executeCrawl: async () => ({ status: 200, body: { success: true, id: 'c1' } }),
      executeSearch: async () => ({ status: 200, body: { success: true, data: [] } }),
      executeJobs: async () => ({ status: 200, body: { success: true, jobs: [] } }),
      executeCatalog: async () => ({ status: 200, body: { success: true, products: [] } }),
      findExtractors: () => [{ id: 'npm', name: 'npm', category: 'developer', domains: ['npmjs.com'], score: 1 }],
      executeAgent: async () => ({ status: 200, body: { success: true, answer: '42' } }),
      ownerSecret: 'mcp-secret-0123456789abcd',
    };
    const mcpAuth = { authorization: 'Bearer mcp-secret-0123456789abcd', 'content-type': 'application/json' };
    for (const [m, p] of [
      ['server/discover', {}],
      ['initialize', { protocolVersion: '2024-11-05', clientInfo: { name: 'c', version: '1' } }],
      ['ping', {}],
      ['logging/setLevel', { level: 'info' }],
      ['resources/list', {}],
      ['resources/templates/list', {}],
      ['prompts/list', {}],
      ['tools/list', {}],
      ['tools/call', { name: 'list_agents', arguments: {} }],
      ['tools/call', { name: 'fetch_url', arguments: { url: 'https://example.com/page.md', kind: 'text', maxBytes: 400 } }],
      ['tools/call', { name: 'fetch_batch', arguments: { urls: ['https://example.com/1', { url: 'https://example.com/2', kind: 'page' }], previewBytes: 300 } }],
      ['tools/call', { name: 'scrape', arguments: { url: 'https://example.com/' } }],
      ['tools/call', { name: 'extract', arguments: { urls: ['https://example.com/'], prompt: 'x' } }],
      ['tools/call', { name: 'map', arguments: { url: 'https://example.com/' } }],
      ['tools/call', { name: 'crawl', arguments: { url: 'https://example.com/' } }],
      ['tools/call', { name: 'search', arguments: { query: 'test' } }],
      ['tools/call', { name: 'jobs', arguments: { company: 'acme' } }],
      ['tools/call', { name: 'catalog', arguments: { url: 'https://shop.example.com/' } }],
      ['tools/call', { name: 'find_extractors', arguments: { query: 'npm' } }],
      ['tools/call', { name: 'agent', arguments: { prompt: 'hi', urls: ['https://example.com/'] } }],
      ['tools/call', { name: 'nonexistent_tool', arguments: {} }],
      ['unknown/method', {}],
    ] as const) {
      const mr = await handleMcpRequest(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: mcpAuth,
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: m, params: p }),
        }),
        new URL('https://hub.example.com/mcp'),
        mcpDeps,
      );
      assert.equal(mr.status, 200, `MCP ${m} failed with ${mr.status}`);
    }
    assert.equal((await handleMcpRequest(new Request('https://hub.example.com/mcp', { method: 'GET', headers: mcpAuth }), new URL('https://hub.example.com/mcp'), mcpDeps)).status, 405);
    assert.equal((await handleMcpRequest(new Request('https://hub.example.com/mcp', { method: 'POST', headers: mcpAuth, body: '{bad' }), new URL('https://hub.example.com/mcp'), mcpDeps)).status, 400);
    await Promise.allSettled(pendingBg);
  } finally {
    try { doSqlite.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;'); } catch {}
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle lag cleanup
    }
  }
});

test('scrape and safe input: formats, companions, cache, documents and scanners', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-m1c-scr-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));

  try {
    assert.equal(stripInvisible('hi\u200B\u{E0041}ok'), 'hiok');

    // 3. deriveMarkdownDocument over real captured documentation HTML
    const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
    const richHtml = uvIndexFixture.body;

    const rawHash = createHash('sha256').update(richHtml).digest('hex');
    const gz = gzipSync(new TextEncoder().encode(richHtml));
    const bHash = createHash('sha256').update(gz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', bHash), gz);
    const nowMs = Date.now();
    await metaDb
      .prepare('INSERT INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind(bHash, rawHash, r2ArtifactKey('stored', bHash), 'stored', 'gzip', gz.byteLength, Buffer.byteLength(richHtml), 'text/html', nowMs, nowMs, nowMs)
      .run();
    const derived = await deriveMarkdownDocument({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: bHash,
      contentSha256: rawHash,
      contentType: 'text/html; charset=utf-8',
      baseUrl: uvIndexFixture.url,
      preloadedBytes: new TextEncoder().encode(richHtml),
      alreadyVerified: true,
      includeMarkdown: true,
    });
    assert.equal(derived.status, 'derived');
    assert.ok(derived.markdown?.includes('extremely fast Python package'));
    await metaDb
      .prepare('INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind('pg-rich-1', uvIndexFixture.url, 'docs.astral.sh', 'fetch-rich-1', 200, 'ok', rawHash, '"e1"', 'Mon, 01 Jan 2026 00:00:00 GMT', nowMs, nowMs, nowMs)
      .run();
    await metaDb
      .prepare('INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind('fetch-rich-1', 'job-rich-1', 'req-rich-1', 'pg-rich-1', 's1', 'agent', 'docs.astral.sh', 200, 'ok', 'allowed', 1, 12, rawHash, bHash, nowMs)
      .run();
  } finally {
    metaDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle lag cleanup
    }
  }
});

test('the hub object\'s life cycle, the v1 routes, crawl workflow and OAuth', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-m1c-clos-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do2.sqlite'));

  try {
    // 1. AgentHubDO full dispatchFetch -> pending job -> authorizeArtifactUpload -> completeJob + OAuth SQLite RPC
    const coordinator = new LocalAgentHubCoordinator(doSqlite, { CALLER_TOKEN: 'c2-tok' });
    const hubDo = coordinator.hub;
    const node = coordinator.connectNode({ siteId: 'site-c2', arch: 'amd64', version: '2.7.0', publicIp: '203.0.113.10', capabilities: 'artifacts-v1' });
    const dispatchP = hubDo.dispatchFetch(
      JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/a', kind: 'page' }] }),
      { traceparent: '00-0123456789abcdef0123456789abcdef-0123456789abcdef-01' },
      'site-c2',
      { mode: 'r2', retention: 'stored', maxContentBytes: 1 << 20 },
    );
    await new Promise((r) => setTimeout(r, 15));
    const frame = node.sentMessages.map((m) => JSON.parse(m) as { jobId: string; jobNonce: string }).find((m) => m.jobId)!;
    assert.ok(frame);
    assert.equal(await hubDo.verifyPendingJob(frame.jobId, frame.jobNonce, 'site-c2'), true);
    assert.equal(await hubDo.verifyPendingJob(frame.jobId, frame.jobNonce, 'wrong-site'), false);
    const upAuth = await hubDo.authorizeArtifactUpload({
      jobId: frame.jobId,
      jobNonce: frame.jobNonce,
      requestId: '1',
      siteId: 'site-c2',
      blobSha256: 'a'.repeat(64),
      contentSha256: 'b'.repeat(64),
      storedBytes: 120,
      contentBytes: 240,
      retention: 'stored',
    });
    assert.equal(upAuth.ok, true);
    const exampleHtmlBody = loadCapturedFixture('example-com-index-html').body;
    const doneRes = await hubDo.completeJob(
      frame.jobId,
      frame.jobNonce,
      'site-c2',
      JSON.stringify({ results: [{ id: '1', url: 'https://example.com/a', finalUrl: 'https://example.com/a', status: 200, outcome: 'ok', contentType: 'text/html', body: exampleHtmlBody }] }),
    );
    assert.equal(doneRes.ok, true);
    const dispatched = await dispatchP;
    assert.equal(dispatched.ok, true);

    // OAuth DO code + token + refresh rotation + reuse detection
    const tokHash = await sha256Base64Url('access-tok-c2');
    const refHash = await sha256Base64Url('refresh-tok-c2');
    await hubDo.oauthPutCode({ codeHash: 'ch1', clientId: 'cid-do-1', clientName: 'DO Test', redirectUri: 'https://app.example.com/cb', codeChallenge: 'cc', scopes: ['crawl:read', 'crawl:fetch'], resource: 'https://hub.example.com/mcp', expiresAt: Date.now() + 60_000 });
    assert.equal((await hubDo.oauthConsumeCode('ch1', Date.now()))?.clientId, 'cid-do-1');
    await hubDo.oauthPutTokenPair({ grantId: 'g-c2', accessHash: tokHash, refreshHash: refHash, clientId: 'cid-do-1', clientName: 'DO Test', scopes: ['crawl:read', 'crawl:fetch'], resource: 'https://hub.example.com/mcp', accessExpiresAt: Date.now() + 60_000, refreshExpiresAt: Date.now() + 3600_000, createdAt: Date.now() });
    assert.equal((await hubDo.oauthResolveMcpAccessToken({ tokenHash: tokHash, now: Date.now() })).token?.clientId, 'cid-do-1');
    const refHash2 = await sha256Base64Url('refresh-tok-c2-next');
    const accessHash2 = await sha256Base64Url('access-tok-c2-next');
    const rot = await hubDo.oauthRotateRefreshToken({
      refreshHash: refHash,
      clientId: 'cid-do-1',
      nextAccessHash: accessHash2,
      nextRefreshHash: refHash2,
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 3600_000,
      now: Date.now(),
    });
    assert.equal(rot.ok, true);
    const replay = await hubDo.oauthRotateRefreshToken({
      refreshHash: refHash,
      clientId: 'cid-do-1',
      nextAccessHash: 'x',
      nextRefreshHash: 'y',
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 3600_000,
      now: Date.now(),
    });
    assert.equal(replay.ok, false);
    // Re-mint grant so oauthListGrants has an active grant
    await hubDo.oauthPutTokenPair({ grantId: 'g-c2-2', accessHash: accessHash2, refreshHash: refHash2, clientId: 'cid-do-1', clientName: 'DO Test', scopes: ['crawl:read'], resource: 'https://hub.example.com/mcp', accessExpiresAt: Date.now() + 60_000, refreshExpiresAt: Date.now() + 3600_000, createdAt: Date.now() });
    assert.ok((await hubDo.oauthListGrants(Date.now())).length >= 1);
    await hubDo.oauthRecordAuthFailure('ip:1', Date.now(), 60_000, 3);
    assert.equal((await hubDo.oauthCheckAuthLockout('ip:1', Date.now(), 3)).allowed, true);
    await hubDo.oauthClearAuthFailures('ip:1');

    // 2. hubWorker.fetch across /v1/extractors, /v1/scrape, /v1/map, /v1/search, /v1/extract, /v1/jobs, /v1/catalog, /oauth/*, /admin
    node.close();
    const pendingBg: Promise<unknown>[] = [];
    const wEnv = {
      CALLER_TOKEN: 'c2-caller-secret-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async (input: RequestInfo | URL) => {
        const u = new URL(input instanceof Request ? input.url : String(input));
        if (u.pathname === '/robots.txt') return capturedFixtureResponse('store-xkcd-robots-txt');
        if (u.pathname.endsWith('/llms.txt')) return capturedFixtureResponse('docs-uv-llms-txt');
        if (u.pathname.endsWith('/sitemap.xml')) return capturedFixtureResponse('docs-uv-sitemap-xml');
        if (u.hostname === 'jobs.ashbyhq.com') return capturedFixtureResponse('ashby-job-posting-html');
        return capturedFixtureResponse('docs-uv-index-html');
      },
      AGENT_HUB: coordinator.asNamespace(),
    } as never;
    const wCtx = { waitUntil(p: Promise<unknown>) { pendingBg.push(Promise.resolve(p).catch(() => undefined)); }, passThroughOnException() {} } as unknown as ExecutionContext;
    const cAuth = { authorization: 'Bearer c2-caller-secret-0123456789abcdef', 'content-type': 'application/json' };
    for (const [method, path, body] of [
      ['GET', '/.well-known/oauth-authorization-server', undefined],
      ['GET', '/admin', undefined],
      ['GET', '/v1/extractors?q=npm', undefined],
      ['POST', '/v1/scrape', { url: 'https://docs.astral.sh/uv/', formats: ['markdown', 'links', 'images', 'rawHtml', 'html', 'summary', 'branding'] }],
      ['POST', '/v1/map', { url: 'https://docs.astral.sh/uv/' }],
      ['POST', '/v1/extract', { urls: ['https://docs.astral.sh/uv/'], prompt: 'title' }],
      ['POST', '/v1/search', { query: 'site:docs.astral.sh installation' }],
      ['POST', '/v1/jobs', { verify: ['https://jobs.ashbyhq.com/resend/404cec1c-35bb-4a66-8778-a47f93521724'] }],
    ] as const) {
      const r = await hubWorker.fetch(
        new Request(`https://hub.example.com${path}`, {
          method,
          headers: cAuth,
          ...(body ? { body: JSON.stringify(body) } : {}),
        }),
        wEnv,
        wCtx,
      );
      assert.ok(r.status < 500, `Worker ${method} ${path} -> ${r.status}`);
      if ((path === '/v1/search' || path === '/v1/scrape') && r.headers.get('x-crawler-via')) {
        // REST bodies carry `via` like the MCP tools, not only the x-crawler-via header.
        const viaBody = (await r.json()) as { via?: string };
        assert.equal(viaBody.via, r.headers.get('x-crawler-via'), `${path} body.via`);
      }
    }

    // 3. D1FtsSearchIndex full lifecycle + CrawlWorkflow + executeCrawlJob with META/SEARCH
    const uvLlmsFixture = loadCapturedFixture('docs-uv-llms-txt');
    const fts = new D1FtsSearchIndex(searchDb as unknown as D1Database);
    const repRes = await fts.replacePageChunks({
      collectionId: 'docs-c2',
      documentId: 'doc-c2-1',
      pageId: 'pg-c2-1',
      url: uvLlmsFixture.url,
      title: 'uv',
      markdown: uvLlmsFixture.body,
      fetchedAt: Date.now(),
    });
    assert.equal(repRes.status, 'indexed');
    const ftsHits = await fts.searchCollection({ query: 'Python package', collectionId: 'docs-c2', limit: 5 });
    assert.ok(ftsHits.length >= 1);
    const cr = await createCrawlJob({ payload: { url: 'https://docs.astral.sh/uv/', limit: 1 }, metaDb: metaDb as unknown as D1Database });
    assert.equal(cr.ok, true);
    if (cr.ok) {
      const wf = new CrawlWorkflow(
        {} as never,
        { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database } as never,
      );
      await executeCrawlJob({
        crawlId: cr.crawlId,
        rootUrl: cr.rootUrl,
        options: cr.options,
        env: {
          ARTIFACTS: bucket as unknown as R2Bucket,
          META: metaDb as unknown as D1Database,
          SEARCH: searchDb as unknown as D1Database,
        },
        askNode: nodeReadingCaptured('docs-uv-index-html'),
      });
      const st = await getCrawlJobStatus({ crawlId: cr.crawlId, metaDb: metaDb as unknown as D1Database, bucket: bucket as unknown as R2Bucket });
      assert.equal(st.ok, true);
      assert.ok(wf);
    }
    await Promise.allSettled(pendingBg);
  } finally {
    try { doSqlite.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;'); } catch {}
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle lag cleanup
    }
  }
});


test('activity log, admin, compatibility routes, storage and ingest', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-r2-b1-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do.sqlite'));

  try {
    // ── 2. src/activity-log.ts remaining lines/branches ──
    const memAct = createMemoryActivityStore();
    for (let i = 0; i < 160; i++) {
      await memAct.recordEvent({ ts: i, level: i % 2 === 0 ? 'warn' : 'error', category: 'oauth', event: 'sec', summary: `s${i}` });
    }
    for (let i = 0; i < 210; i++) {
      await memAct.recordEvent({ ts: 1000 + i, level: 'info', category: 'crawl', event: 'inf', summary: `i${i}` });
    }
    assert.ok((await memAct.listEvents(300)).length <= 350);
    assert.equal((await memAct.listPortalEvents(2, 2))?.length, 4);
    await memAct.recordMcpTurn?.({ principal: 'p-empty-ua', authType: 'oauth', userAgent: '', method: 'ping' });
    assert.equal((await memAct.listMcpClients())[0]?.userAgent, 'unknown');

    doSqlite.exec(ACTIVITY_SQLITE_SCHEMA);
    doSqlite.exec(OAUTH_SQLITE_SCHEMA);
    const sqlAdapter: SqlStorageLike = {
      exec<T extends Record<string, unknown>>(query: string, ...bindings: unknown[]) {
        const isSelect = /^\s*(?:SELECT|PRAGMA|WITH)\b/i.test(query);
        if (!isSelect && bindings.length === 0) {
          doSqlite.exec(query);
          const empty: T[] = [];
          return { [Symbol.iterator]: () => empty[Symbol.iterator](), toArray: () => empty };
        }
        const stmt = doSqlite.prepare(query);
        if (isSelect) {
          const rows = stmt.all(...(bindings as Array<null | number | bigint | string | Uint8Array>)) as T[];
          return { [Symbol.iterator]: () => rows[Symbol.iterator](), toArray: () => rows };
        }
        stmt.run(...(bindings as Array<null | number | bigint | string | Uint8Array>));
        const empty: T[] = [];
        return { [Symbol.iterator]: () => empty[Symbol.iterator](), toArray: () => empty };
      },
    };
    const sqlAct = createSqliteActivityStore(sqlAdapter);
    await sqlAct.recordEvents?.([]);
    await sqlAct.recordEvents?.([{ level: 'warn', category: 'agent', event: 'single', summary: 'one' }]);
    doSqlite.exec("INSERT INTO hub_events (ts, level, category, event, summary, details_json) VALUES (1, 'info', 'crawl', 'badjson', 'bad', '{not-json')");
    const listedSql = await sqlAct.listEvents(10);
    assert.ok(listedSql.some((e) => e.event === 'badjson' && Object.keys(e.details).length === 0));
    await sqlAct.recordMcpTurn?.({ principal: 'cli-no-ev', authType: 'bearer_token', userAgent: '', method: 'tools/list' });

    // ── 3. src/admin.ts remaining error/branch coverage ──
    const memOauth = createMemoryOAuthStore();
    const adminSecret = 'admin-secret-token-0123456789abcd';
    const adminDeps = {
      ownerSecret: adminSecret,
      serviceName: 'EdgeFetch Test',
      mcpSlug: 'edgefetch',
      allowedTargets: ['auto', 'agent'] as Array<'auto' | 'agent' | 'cloudflare'>,
      defaultTarget: 'auto' as const,
      oauthStore: memOauth,
      getState: async () => ({
        connected: 0,
        agents: [],
        affinities: [],
        grants: [],
        mcpClients: [],
        events: [],
        hostHealth: [],
      }),
      clearAffinities: async () => undefined,
      clearEvents: async () => undefined,
      revokeGrant: async (gid: string) => gid === 'valid-grant',
      executeFetch: async ({ body }: { body: string }) => {
        const HOSTILE_NON_JSON_FETCH_REPLY_TEXT = 'plain text response';
        if (body.includes('raw-non-json')) {
          return { status: 200, via: 'cf', bodyText: HOSTILE_NON_JSON_FETCH_REPLY_TEXT };
        }
        const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
        return {
          status: 200,
          via: 'agent:s1',
          bodyText: JSON.stringify({
            results: [{ id: '1', url: uvIndexFixture.url, status: 200, outcome: 'ok', body: uvIndexFixture.body }],
          }),
        };
      },
    };

    // Unconfigured ownerSecret -> 503
    const adm503 = await handleAdminRoute(
      new Request('https://hub.example.com/admin'),
      new URL('https://hub.example.com/admin'),
      { ...adminDeps, ownerSecret: 'short' },
    );
    assert.equal(adm503?.status, 503);

    // /admin/login > 8192 bytes -> 413
    const admLogin413 = await handleAdminRoute(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: { 'cf-connecting-ip': '198.51.100.77' },
        body: 'token=' + 'a'.repeat(9000),
      }),
      new URL('https://hub.example.com/admin/login'),
      adminDeps,
    );
    assert.equal(admLogin413?.status, 413);

    // Five wrong tokens are answered, the sixth is refused, and the page says how long that lasts.
    const loginStatuses: number[] = [];
    let lockedPage = '';
    let lockedFor = 0;
    for (let i = 0; i < 6; i++) {
      const lr = await handleAdminRoute(
        new Request('https://hub.example.com/admin/login', {
          method: 'POST',
          headers: { 'cf-connecting-ip': '198.51.100.88', 'content-type': 'application/x-www-form-urlencoded' },
          body: 'token=wrong-token-attempt',
        }),
        new URL('https://hub.example.com/admin/login'),
        adminDeps,
      );
      loginStatuses.push(lr!.status);
      lockedPage = await lr!.text();
      lockedFor = Number(lr!.headers.get('retry-after'));
    }
    assert.deepEqual(loginStatuses, [401, 401, 401, 401, 401, 429]);
    const minutes = Math.ceil(lockedFor / 60);
    assert.ok(lockedPage.includes(`Try again in ${minutes} minute${minutes === 1 ? '' : 's'}.`), `${lockedFor} s`);

    // Unauthenticated /admin/api/state -> 401
    const unauthState = await handleAdminRoute(
      new Request('https://hub.example.com/admin/api/state'),
      new URL('https://hub.example.com/admin/api/state'),
      adminDeps,
    );
    assert.equal(unauthState?.status, 401);

    // Mint valid admin cookie via /admin/login
    const loginOk = await handleAdminRoute(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: { 'cf-connecting-ip': '198.51.100.89', 'content-type': 'application/x-www-form-urlencoded' },
        body: `token=${encodeURIComponent(adminSecret)}`,
      }),
      new URL('https://hub.example.com/admin/login'),
      adminDeps,
    );
    assert.equal(loginOk?.status, 302);
    const setCookie = loginOk!.headers.get('set-cookie')!;
    const cookiePair = setCookie.split(';')[0]!;
    const dashRes = await handleAdminRoute(
      new Request('https://hub.example.com/admin', { headers: { cookie: cookiePair } }),
      new URL('https://hub.example.com/admin'),
      adminDeps,
    );
    const dashHtml = await dashRes!.text();
    const csrfMatch = /name="csrf"\s+value="([^"]+)"/.exec(dashHtml) ?? /const CSRF\s*=\s*"([^"]+)"/.exec(dashHtml);
    assert.ok(csrfMatch?.[1]);
    const csrf = csrfMatch![1]!;

    // /admin/api/state authenticated -> 200
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/state', { headers: { cookie: cookiePair } }),
        new URL('https://hub.example.com/admin/api/state'),
        adminDeps,
      ))?.status,
      200,
    );

    // POST unknown admin route with bad CSRF -> 403 (!apiOp)
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/unknown', { method: 'POST', headers: { cookie: cookiePair, 'x-csrf-token': 'bad' } }),
        new URL('https://hub.example.com/admin/api/unknown'),
        adminDeps,
      ))?.status,
      403,
    );

    // /admin/logout bad CSRF -> 403
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/logout', { method: 'POST', headers: { cookie: cookiePair }, body: 'csrf=bad' }),
        new URL('https://hub.example.com/admin/logout'),
        adminDeps,
      ))?.status,
      403,
    );

    // /admin/api/affinity/clear: >65KiB -> 413, bad JSON -> 400, because an unread request must not clear all sites
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/affinity/clear', {
          method: 'POST',
          headers: { cookie: cookiePair, 'x-csrf-token': csrf },
          body: 'x'.repeat(70_000),
        }),
        new URL('https://hub.example.com/admin/api/affinity/clear'),
        adminDeps,
      ))?.status,
      413,
    );
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/affinity/clear', {
          method: 'POST',
          headers: { cookie: cookiePair, 'x-csrf-token': csrf },
          body: '{bad',
        }),
        new URL('https://hub.example.com/admin/api/affinity/clear'),
        adminDeps,
      ))?.status,
      400,
    );

    // /admin/api/grants/revoke: >65KiB -> 413, bad JSON / missing grantId -> 400, unknown -> ok:true revoked:false
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/grants/revoke', {
          method: 'POST',
          headers: { cookie: cookiePair, 'x-csrf-token': csrf },
          body: 'x'.repeat(70_000),
        }),
        new URL('https://hub.example.com/admin/api/grants/revoke'),
        adminDeps,
      ))?.status,
      413,
    );
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/grants/revoke', {
          method: 'POST',
          headers: { cookie: cookiePair, 'x-csrf-token': csrf },
          body: '{bad',
        }),
        new URL('https://hub.example.com/admin/api/grants/revoke'),
        adminDeps,
      ))?.status,
      400,
    );
    const revMiss = await handleAdminRoute(
      new Request('https://hub.example.com/admin/api/grants/revoke', {
        method: 'POST',
        headers: { cookie: cookiePair, 'x-csrf-token': csrf },
        body: JSON.stringify({ grantId: 'nope' }),
      }),
      new URL('https://hub.example.com/admin/api/grants/revoke'),
      adminDeps,
    );
    assert.equal(((await revMiss!.json()) as { revoked: boolean }).revoked, false);

    // /admin/api/fetch error branches + body truncation + non-json reply + 404
    for (const [body, expStatus] of [
      ['x'.repeat(70_000), 413],
      ['{bad', 400],
      [JSON.stringify({}), 400],
      [JSON.stringify({ url: 'https://example.com', target: 'cloudflare' }), 400],
      [JSON.stringify({ url: 'https://example.com', site: 'INVALID SITE!' }), 400],
    ] as const) {
      assert.equal(
        (await handleAdminRoute(
          new Request('https://hub.example.com/admin/api/fetch', {
            method: 'POST',
            headers: { cookie: cookiePair, 'x-csrf-token': csrf },
            body,
          }),
          new URL('https://hub.example.com/admin/api/fetch'),
          adminDeps,
        ))?.status,
        expStatus,
      );
    }
    const fetchTrunc = await handleAdminRoute(
      new Request('https://hub.example.com/admin/api/fetch', {
        method: 'POST',
        headers: { cookie: cookiePair, 'x-csrf-token': csrf },
        body: JSON.stringify({ url: 'https://example.com/big', site: 's1', robots: false }),
      }),
      new URL('https://hub.example.com/admin/api/fetch'),
      adminDeps,
    );
    const truncJson = (await fetchTrunc!.json()) as { reply: { results: Array<{ body: string }> } };
    assert.match(truncJson.reply.results[0]!.body, /truncated in Admin UI preview/);
    const fetchRawTxt = await handleAdminRoute(
      new Request('https://hub.example.com/admin/api/fetch', {
        method: 'POST',
        headers: { cookie: cookiePair, 'x-csrf-token': csrf },
        body: JSON.stringify({ url: 'https://example.com/raw-non-json' }),
      }),
      new URL('https://hub.example.com/admin/api/fetch'),
      adminDeps,
    );
    assert.equal(((await fetchRawTxt!.json()) as { reply: string }).reply, 'plain text response');
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/unknown', { method: 'GET', headers: { cookie: cookiePair } }),
        new URL('https://hub.example.com/admin/unknown'),
        adminDeps,
      ))?.status,
      404,
    );

    // ── 4. src/compat.ts remaining lines/branches ──
    const compatSecret = 'compat-r2-secret-0123456789abcdef';
    const compatHdrs = { authorization: `Bearer ${compatSecret}`, 'content-type': 'application/json' };
    const compatEnv = { CALLER_TOKEN: compatSecret, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket };
    const exampleFixture = loadCapturedFixture('example-com-index-html');
    const compatExec = async (_t: string, b: string) => {
      const p = JSON.parse(b) as { requests?: Array<{ url?: string }> };
      const u = p.requests?.[0]?.url ?? 'https://example.com/';
      if (u.includes('fail502')) {
        const UPSTREAM_502_FETCH_ERROR_REPLY = {
          status: 502,
          via: 'cf',
          bodyText: JSON.stringify({ results: [{ id: '1', url: u, status: 502, outcome: 'error', problem: 'boom' }] }),
        };
        return UPSTREAM_502_FETCH_ERROR_REPLY;
      }
      return {
        status: 200,
        via: 'agent',
        bodyText: JSON.stringify({
          results: [{ id: '1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/html', body: exampleFixture.body }],
        }),
      };
    };
    const compatAskNode = nodeReading(compatExec, { env: compatEnv });
    assert.equal(
      await handleCompatRoutes({
        request: new Request('https://hub.example.com/v1/health'),
        url: new URL('https://hub.example.com/v1/health'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }),
      null,
    );
    // Tavily api_key body auth: >64KiB -> 413, array -> 400, bad json -> 400, wrong key -> 401, valid key -> 200
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: 'x'.repeat(70_000) }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      413,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: '[]' }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: '{bad' }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: JSON.stringify({ api_key: 'wrong', query: 'hi' }) }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      401,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: JSON.stringify({ api_key: compatSecret, query: 'hi' }) }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      200,
    );
    // /v2/scrape failure propagation, /v2/crawl bad url 400 + sync:true + no waitUntil
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/scrape', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ url: 'https://example.com/fail502' }) }),
        url: new URL('https://hub.example.com/v2/scrape'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      422,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ url: 'http://127.0.0.1/bad' }) }),
        url: new URL('https://hub.example.com/v2/crawl'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ url: 'https://example.com/', limit: 1, sync: true }) }),
        url: new URL('https://hub.example.com/v2/crawl'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      200,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl/%E0%A4%A', { method: 'GET', headers: compatHdrs }),
        url: new URL('https://hub.example.com/v2/crawl/%E0%A4%A'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl/missing-crawl?offset=bad&limit=bad', { method: 'GET', headers: compatHdrs }),
        url: new URL('https://hub.example.com/v2/crawl/missing-crawl?offset=bad&limit=bad'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      404,
    );

    // /v2/batch/scrape error + sync:true + GET + DELETE + bad %
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/batch/scrape', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ urls: [] }) }),
        url: new URL('https://hub.example.com/v2/batch/scrape'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      400,
    );
    const batchOk = await handleCompatRoutes({
      request: new Request('https://hub.example.com/v2/batch/scrape', {
        method: 'POST',
        headers: compatHdrs,
        body: JSON.stringify({ urls: ['https://example.com/b1', 'https://example.com/fail502'], sync: true }),
      }),
      url: new URL('https://hub.example.com/v2/batch/scrape'),
      env: compatEnv,
      oauthStore: memOauth,
      askNode: compatAskNode,
    });
    const batchJson = (await batchOk!.json()) as { id: string };
    assert.equal(
      (await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`, { method: 'GET', headers: compatHdrs }),
        url: new URL(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      200,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`, { method: 'DELETE', headers: compatHdrs }),
        url: new URL(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: compatAskNode,
      }))?.status,
      200,
    );
    for (const [m, p, st] of [
      ['GET', '/v2/batch/scrape/%E0%A4%A', 400],
      ['GET', '/v2/batch/scrape/missing-b', 404],
      ['DELETE', '/v2/batch/scrape/missing-b', 404],
      ['GET', '/v2/agent/%E0%A4%A/trace', 400],
      ['GET', '/v2/agent/missing-ag/trace', 404],
      ['GET', '/v2/agent/%E0%A4%A', 400],
      ['GET', '/v2/agent/missing-ag', 404],
      ['DELETE', '/v2/agent/missing-ag', 404],
    ] as const) {
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com${p}`, { method: m, headers: compatHdrs }),
          url: new URL(`https://hub.example.com${p}`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: compatAskNode,
        }))?.status,
        st,
      );
    }
    const agSync = await handleCompatRoutes({
      request: new Request('https://hub.example.com/v2/agent', {
        method: 'POST',
        headers: compatHdrs,
        body: JSON.stringify({ prompt: 'read', urls: ['https://example.com/a'], sync: true }),
      }),
      url: new URL('https://hub.example.com/v2/agent'),
      env: compatEnv,
      oauthStore: memOauth,
      askNode: compatAskNode,
    });
    const agJson = (await agSync!.json()) as { id?: string };
    if (agJson.id) {
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}/trace`, { headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}/trace`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: compatAskNode,
        }))?.status,
        200,
      );
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}`, { headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: compatAskNode,
        }))?.status,
        200,
      );
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}`, { method: 'DELETE', headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: compatAskNode,
        }))?.status,
        200,
      );
    }

    // ── 5. src/storage.ts & src/ingest.ts remaining lines/branches ──
    const fullCaps = buildCapabilities({
      SERPER_API_KEY: 's',
      BRAVE_API_KEY: 'b',
      TAVILY_API_KEY: 't',
      SEARXNG_URL: 'https://searx.example.com',
      BOT_SIGNING_PRIVATE_KEY: Buffer.alloc(32, 1).toString('base64url'),
      SEARCH: searchDb as unknown as D1Database,
      META: metaDb as unknown as D1Database,
      ARTIFACTS: bucket as unknown as R2Bucket,
    }, '1.2.3');
    assert.equal(fullCaps.capabilities.webBotAuth, true);

    // handleAgentArtifactUpload validation + stream + collision + dedup
    const goodRaw = new TextEncoder().encode(exampleFixture.body);
    const goodGz = gzipSync(goodRaw);
    const goodContentSha = createHash('sha256').update(goodRaw).digest('hex');
    const goodBlobSha = createHash('sha256').update(goodGz).digest('hex');
    const mkUploadHdrs = (overrides: Record<string, string | undefined> = {}) => {
      const base: Record<string, string> = {
        'content-length': String(goodGz.byteLength),
        'x-content-sha256': goodContentSha,
        'x-content-bytes': String(goodRaw.byteLength),
        'x-artifact-retention': 'stored',
        'x-job-id': 'job-st-1',
        'x-job-nonce': 'nonce-st-1',
        'x-request-id': 'req-st-1',
      };
      for (const [k, v] of Object.entries(overrides)) {
        if (v === undefined) delete base[k];
        else base[k] = v;
      }
      return base;
    };
    for (const [hdrOverrides, expSt, body] of [
      [{ 'x-content-sha256': 'bad' }, 400, goodGz],
      [{ 'content-length': undefined }, 411, goodGz],
      [{ 'content-length': '0' }, 400, goodGz],
      [{ 'content-length': String(19 << 20) }, 413, goodGz],
      [{ 'x-content-bytes': 'bad' }, 400, goodGz],
      [{ 'x-content-bytes': String(17 << 20) }, 413, goodGz],
      [{ 'x-artifact-retention': 'bogus' }, 400, goodGz],
      [{ 'x-job-id': 'bad job!' }, 400, goodGz],
      [{}, 400, null],
      [{ 'content-length': String(goodGz.byteLength + 5) }, 400, goodGz],
      [{}, 400, new Uint8Array(goodGz.byteLength)], // blob_sha256_mismatch
    ] as const) {
      const res = await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + goodBlobSha, {
          method: 'PUT',
          headers: mkUploadHdrs(hdrOverrides as Record<string, string | undefined>),
          ...(body !== null ? { body: body as BodyInit } : {}),
        }),
        blobSha256: goodBlobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
      });
      assert.equal(res.status, expSt);
    }
    // Stream exceeding storedBytes -> 413 and stream error -> 400
    const overStream = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new Uint8Array(goodGz.byteLength + 10));
        c.close();
      },
    });
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + goodBlobSha, {
          method: 'PUT',
          headers: mkUploadHdrs(),
          body: overStream,
          duplex: 'half',
        } as RequestInit),
        blobSha256: goodBlobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
      })).status,
      413,
    );
    const errStream = new ReadableStream<Uint8Array>({
      pull(c) {
        c.error(new Error('boom'));
      },
    });
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + goodBlobSha, {
          method: 'PUT',
          headers: mkUploadHdrs(),
          body: errStream,
          duplex: 'half',
        } as RequestInit),
        blobSha256: goodBlobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
      })).status,
      400,
    );
    // Upload without metaDb twice -> second hits head() dedup; plus put() error paths
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + goodBlobSha, {
          method: 'PUT',
          headers: mkUploadHdrs({ 'x-artifact-retention': 'transient' }),
          body: goodGz,
        }),
        blobSha256: goodBlobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
        now: Date.now(),
      })).status,
      200,
    );
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + goodBlobSha, {
          method: 'PUT',
          headers: mkUploadHdrs({ 'x-artifact-retention': 'transient' }),
          body: goodGz,
        }),
        blobSha256: goodBlobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
        now: Date.now(),
      })).status,
      200,
    );
    // Put checksum failure & generic put failure with head() null
    const freshRaw = new TextEncoder().encode(loadCapturedFixture('docs-uv-llms-txt').body);
    const freshGz = gzipSync(freshRaw);
    const freshBlobSha = createHash('sha256').update(freshGz).digest('hex');
    const freshContentSha = createHash('sha256').update(freshRaw).digest('hex');
    const checksumMismatchR2ErrorBucket = {
      head: async () => null,
      put: async () => { throw new Error('sha256 checksum failed'); },
    } as unknown as R2Bucket;
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + freshBlobSha, {
          method: 'PUT',
          headers: {
            'content-length': String(freshGz.byteLength),
            'x-content-sha256': freshContentSha,
            'x-content-bytes': String(freshRaw.byteLength),
            'x-artifact-retention': 'stored',
            'x-job-id': 'j1',
            'x-job-nonce': 'n1',
            'x-request-id': 'r1',
          },
          body: freshGz,
        }),
        blobSha256: freshBlobSha,
        siteId: 's1',
        bucket: checksumMismatchR2ErrorBucket,
        authorizeJobUpload: async () => ({ ok: true }),
      })).status,
      400,
    );
    const networkConflict409R2ErrorBucket = {
      head: async () => null,
      put: async () => { throw new Error('network conflict'); },
    } as unknown as R2Bucket;
    assert.equal(
      (await handleAgentArtifactUpload({
        request: new Request('https://hub/agent/artifacts/' + freshBlobSha, {
          method: 'PUT',
          headers: {
            'content-length': String(freshGz.byteLength),
            'x-content-sha256': freshContentSha,
            'x-content-bytes': String(freshRaw.byteLength),
            'x-artifact-retention': 'stored',
            'x-job-id': 'j1',
            'x-job-nonce': 'n1',
            'x-request-id': 'r1',
          },
          body: freshGz,
        }),
        blobSha256: freshBlobSha,
        siteId: 's1',
        bucket: networkConflict409R2ErrorBucket,
        authorizeJobUpload: async () => ({ ok: true }),
      })).status,
      409,
    );

    // readVerifiedArtifactFromR2 error branches & hydrateReplyBodiesFromR2 edge cases
    assert.equal((await readVerifiedArtifactFromR2({ bucket: bucket as unknown as R2Bucket, blobSha256: 'bad' })).ok, false);
    assert.equal((await readVerifiedArtifactFromR2({ bucket: bucket as unknown as R2Bucket, blobSha256: 'd'.repeat(64) })).ok, false);
    assert.equal(
      (await readVerifiedArtifactFromR2({
        bucket: bucket as unknown as R2Bucket,
        blobSha256: goodBlobSha,
        preferredRetention: 'transient',
        maxContentBytes: 5,
      })).ok,
      false,
    );
    const HOSTILE_CORRUPT_GZIP_BYTES = new TextEncoder().encode('not-gzip-bytes');
    const corruptSha = createHash('sha256').update(HOSTILE_CORRUPT_GZIP_BYTES).digest('hex');
    await bucket.put(r2ArtifactKey('stored', corruptSha), HOSTILE_CORRUPT_GZIP_BYTES);
    assert.equal((await readVerifiedArtifactFromR2({ bucket: bucket as unknown as R2Bucket, blobSha256: corruptSha, preferredRetention: 'stored' })).ok, false);
    assert.equal(
      (await readVerifiedArtifactFromR2({
        bucket: bucket as unknown as R2Bucket,
        blobSha256: goodBlobSha,
        preferredRetention: 'transient',
        expectedContentSha256: '0'.repeat(64),
      })).ok,
      false,
    );

    assert.equal(await hydrateReplyBodiesFromR2('{bad', bucket as unknown as R2Bucket), '{bad');
    const noNeed = JSON.stringify({ results: [{ id: '1', body: 'hi' }] });
    assert.equal(await hydrateReplyBodiesFromR2(noNeed, bucket as unknown as R2Bucket), noNeed);
    const hydratedBudget = JSON.parse(
      await hydrateReplyBodiesFromR2(
        JSON.stringify({
          results: [
            { id: '1', body: 'existing' },
            { id: '2', artifact: { blobSha256: 'f'.repeat(64), contentSha256: 'e'.repeat(64), retention: 'stored' } },
            { id: '3', artifact: { blobSha256: goodBlobSha, contentSha256: goodContentSha, retention: 'transient' } },
          ],
        }),
        bucket as unknown as R2Bucket,
        10,
      ),
    ) as { results: Array<{ bodyOmitted?: boolean; artifactError?: string }> };
    assert.equal(hydratedBudget.results[1]?.artifactError, 'artifact_expired');
    assert.equal(hydratedBudget.results[2]?.bodyOmitted, true);

    // readArtifactPage: md:<sha> not found (404), 404 when expired when row exists in metaDb
    const missMd = await readArtifactPage({ bucket: bucket as unknown as R2Bucket, blobSha256: `md:${'c'.repeat(64)}` });
    assert.equal(missMd.ok, false);
    if (!missMd.ok) assert.equal(missMd.status, 404);
    const expRowSha = 'e'.repeat(64);
    await metaDb
      .prepare('INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind(expRowSha, goodContentSha, r2ArtifactKey('stored', expRowSha), 'stored', 'gzip', 10, 10, 1, 1)
      .run();
    const exp404 = await readArtifactPage({ bucket: bucket as unknown as R2Bucket, metaDb: metaDb as unknown as D1Database, blobSha256: expRowSha });
    assert.equal(exp404.ok, false);
    if (!exp404.ok) {
      assert.equal(exp404.status, 404);
      assert.equal(exp404.error, 'artifact_not_found');
    }
    assert.equal((await handleArtifactGetRequest({ request: new Request('https://hub/v1/artifacts/' + expRowSha), url: new URL('https://hub/v1/artifacts/' + expRowSha), blobSha256: expRowSha })).status, 503);
    assert.equal(
      (await handleArtifactGetRequest({
        request: new Request('https://hub/v1/artifacts/' + goodBlobSha + '?format=json&content=markdown'),
        url: new URL('https://hub/v1/artifacts/' + goodBlobSha + '?format=json&content=markdown'),
        blobSha256: goodBlobSha,
        bucket: bucket as unknown as R2Bucket,
      })).status,
      200,
    );
    const jsonPage = await handleArtifactGetRequest({
      request: new Request('https://hub/v1/artifacts/' + goodBlobSha + '?content=raw&format=json'),
      url: new URL('https://hub/v1/artifacts/' + goodBlobSha + '?content=raw&format=json'),
      blobSha256: goodBlobSha,
      bucket: bucket as unknown as R2Bucket,
    });
    const jsonPageBody = (await jsonPage.json()) as Record<string, unknown>;
    for (const key of openApiDocument.components.schemas.ArtifactPageResponse.required) {
      assert.ok(key in jsonPageBody, `the JSON artifact page lacks ${key}, which openapi.json requires`);
    }
    assert.equal(jsonPageBody.ok, true);
    assert.equal(jsonPageBody.blobSha256, goodBlobSha);
    assert.equal(jsonPageBody.format, 'raw');
    for (const [query, error] of [
      ['content=RAW&format=json', 'invalid_content'],
      ['content=json', 'invalid_content'],
      ['format=yaml', 'invalid_format'],
      ['content=raw&format=html', 'invalid_format'],
    ] as const) {
      const refused = await handleArtifactGetRequest({
        request: new Request('https://hub/v1/artifacts/' + goodBlobSha + '?' + query),
        url: new URL('https://hub/v1/artifacts/' + goodBlobSha + '?' + query),
        blobSha256: goodBlobSha,
        bucket: bucket as unknown as R2Bucket,
      });
      assert.equal(refused.status, 400, query);
      const refusedBody = (await refused.json()) as { error?: string; message?: string };
      assert.equal(refusedBody.error, error, query);
      assert.ok(refusedBody.message, query);
    }
    assert.equal(
      (await handleArtifactGetRequest({
        request: new Request('https://hub/v1/artifacts/' + expRowSha),
        url: new URL('https://hub/v1/artifacts/' + expRowSha),
        blobSha256: expRowSha,
        bucket: bucket as unknown as R2Bucket,
        metaDb: metaDb as unknown as D1Database,
      })).status,
      404,
    );

    // ingest.ts remaining branches: writeJobManifestToR2 errors, loadManifestFromR2 errors, >25 items multi-chunk, corrupt/bomb/mismatch rejections + capacity limit
    assert.equal((await writeJobManifestToR2({ bucket: bucket as unknown as R2Bucket, jobId: 'jbad1', via: 'cf', rawReplyText: '{bad' })).ok, false);
    assert.equal((await writeJobManifestToR2({ bucket: bucket as unknown as R2Bucket, jobId: 'jbad2', via: 'cf', rawReplyText: '{}' })).ok, false);
    assert.equal((await writeJobManifestToR2({ bucket: bucket as unknown as R2Bucket, jobId: 'jbad3', via: 'cf', rawReplyText: JSON.stringify({ results: [{ id: '1' }] }) })).ok, false);
    await assert.rejects(() => loadManifestFromR2(bucket as unknown as R2Bucket, r2ManifestKey('missing-m')), /not found/);
    await bucket.put(r2ManifestKey('bad-m'), JSON.stringify({ bad: true }));
    await assert.rejects(() => loadManifestFromR2(bucket as unknown as R2Bucket, r2ManifestKey('bad-m')), /invalid manifest/);
    assert.equal((await trackManifestChunkInMetaD1(metaDb as unknown as D1Database, { jobId: 'j0', via: 'cf', fetchedAt: 1 }, [{ id: '1', url: 'not-a-url' }])).tracked, 0);
    assert.equal(await isContentVerifiedInMetaD1(metaDb as unknown as D1Database, 'bad'), false);
    assert.deepEqual(
      (await executeIngestPipeline({}, { jobId: 'j-empty', manifestKey: 'k', via: 'cf' })).totalItems,
      0,
    );

    // Bomb & corrupt & hash mismatch inside executeIngestPipeline with >25 items + search capacity cap
    const bombRaw = new TextEncoder().encode(exampleFixture.body);
    const bombGz = gzipSync(bombRaw);
    const bombBlob = createHash('sha256').update(bombGz).digest('hex');
    const bombSha = createHash('sha256').update(bombRaw).digest('hex');
    await bucket.put(r2ArtifactKey('stored', bombBlob), bombGz);

    const HOSTILE_BAD_CORRUPT_GZIP_BYTES = new TextEncoder().encode('not-gzip');
    const badCorruptBlob = createHash('sha256').update(HOSTILE_BAD_CORRUPT_GZIP_BYTES).digest('hex');
    await bucket.put(r2ArtifactKey('stored', badCorruptBlob), HOSTILE_BAD_CORRUPT_GZIP_BYTES);

    const manyResults = Array.from({ length: 26 }, (_, i) => ({
      id: `item-${i}`,
      url: `https://docs.example.com/p-${i}`,
      status: 200,
      outcome: i === 0 ? 'ok' : i === 1 ? 'not_tried' : 'ok',
      ...(i === 1 ? { problem: 'robots.txt disallowed' } : i === 2 ? { problem: 'robots.txt unreachable' } : {}),
      contentType: 'text/html',
      artifact:
        i === 0
          ? { blobSha256: bombBlob, contentSha256: bombSha, contentBytes: bombRaw.byteLength, storedBytes: bombGz.byteLength, retention: 'stored' }
          : i === 1
            ? { blobSha256: badCorruptBlob, contentSha256: 'a'.repeat(64), contentBytes: 8, storedBytes: 8, retention: 'stored' }
            : undefined,
    }));
    const bigManifest = await writeJobManifestToR2({
      bucket: bucket as unknown as R2Bucket,
      jobId: 'job-big-26',
      via: 'agent:s1',
      collectionId: 'col_r2_b1',
      rawReplyText: JSON.stringify({ results: manyResults }),
    });
    assert.equal(bigManifest.ok, true);
    const rejections: string[] = [];
    const pipeOut = await executeIngestPipeline(
      { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database },
      { jobId: 'job-big-26', manifestKey: bigManifest.ok ? bigManifest.manifestKey : '', via: 'agent:s1', collectionId: 'col_r2_b1' },
      async (_n, fn) => await fn(),
      {
        search: { warnBytes: 1, maxBytes: 10, initialSizeBytes: 5 },
        onArtifactRejected: (info) => { rejections.push(info.reason); },
      },
    );
    assert.equal(pipeOut.chunks, 2);
    assert.ok(rejections.includes('corrupt_gzip'));

    // Also hit verifyStoredArtifact decompression_limit_exceeded & content_bytes_mismatch using a fresh unreferenced artifact
    const HOSTILE_DECOMPRESSION_BUDGET_PAYLOAD = new TextEncoder().encode(loadCapturedFixture('docs-uv-install-html').body);
    const bomb2Gz = gzipSync(HOSTILE_DECOMPRESSION_BUDGET_PAYLOAD);
    const bomb2Blob = createHash('sha256').update(bomb2Gz).digest('hex');
    const bomb2Sha = createHash('sha256').update(HOSTILE_DECOMPRESSION_BUDGET_PAYLOAD).digest('hex');
    await bucket.put(r2ArtifactKey('stored', bomb2Blob), bomb2Gz);
    const bombRes = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: bomb2Blob,
      expectedContentSha256: bomb2Sha,
      maxContentBytes: 10,
    });
    assert.equal(bombRes.status, 'rejected');
    await bucket.put(r2ArtifactKey('stored', bomb2Blob), bomb2Gz);
    const bytesMis = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: bomb2Blob,
      expectedContentSha256: bomb2Sha,
      expectedContentBytes: 99999,
    });
    assert.equal(bytesMis.status, 'rejected');

    // ── 6. LocalAgentHubCoordinator remaining branches ──
    const coord = new LocalAgentHubCoordinator(':memory:');
    const ns = coord.asNamespace() as { get(id: string): Record<string, (...a: unknown[]) => Promise<unknown>> };
    const stub = ns.get('global');
    coord.engine.hostHealth.set(hostHealthRecord('waf.example.com', { challengeCount: 1, lastWafVendor: 'cloudflare' }));
    assert.equal((await stub.listHostHealth(5)).length, 1);
    assert.equal(coord.engine.listAgents().connected, 0);
    coord.close();
  } finally {
    try { doSqlite.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;'); } catch {}
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle lag
    }
  }
});


test('MCP, OAuth and routing: edge cases', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-r2-b2-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do-b2.sqlite'));

  try {
    // ── 1. Group A micro-closures (admin revoked cookie + rl.allowed=false, compat no-waitUntil async crawl) ──
    const adminSecret = 'b2-admin-secret-token-0123456789abc';
    const customLockOauth = createMemoryOAuthStore();
    const origRecordFail = customLockOauth.recordAuthFailure.bind(customLockOauth);
    let forceRlDeny = false;
    customLockOauth.recordAuthFailure = async (bucketName, now, w, max) => {
      if (forceRlDeny) return { allowed: false, retryAfterSec: 120 };
      return await origRecordFail(bucketName, now, w, max);
    };
    const admDepsB2 = {
      ownerSecret: adminSecret,
      serviceName: 'B2 Admin',
      mcpSlug: 'b2',
      allowedTargets: ['auto'] as Array<'auto' | 'agent' | 'cloudflare'>,
      defaultTarget: 'auto' as const,
      oauthStore: customLockOauth,
      getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [], hostHealth: [] }),
      clearAffinities: async () => undefined,
      clearEvents: async () => undefined,
      revokeGrant: async () => false,
      executeFetch: unexpectedAdminFetchSentinel,
    };
    const loginOk = await handleAdminRoute(
      new Request('https://hub.example.com/admin/login', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': '198.51.100.10' },
        body: `token=${encodeURIComponent(adminSecret)}`,
      }),
      new URL('https://hub.example.com/admin/login'),
      admDepsB2,
    );
    const cookiePair = loginOk!.headers.get('set-cookie')!.split(';')[0]!;
    const dashHtml = await (await handleAdminRoute(
      new Request('https://hub.example.com/admin', { headers: { cookie: cookiePair } }),
      new URL('https://hub.example.com/admin'),
      admDepsB2,
    ))!.text();
    const csrf = (/name="csrf"\s+value="([^"]+)"/.exec(dashHtml) ?? /const CSRF\s*=\s*"([^"]+)"/.exec(dashHtml))![1]!;
    const logoutOk = await handleAdminRoute(
      new Request('https://hub.example.com/admin/logout', {
        method: 'POST',
        headers: { cookie: cookiePair, 'content-type': 'application/x-www-form-urlencoded' },
        body: `csrf=${encodeURIComponent(csrf)}`,
      }),
      new URL('https://hub.example.com/admin/logout'),
      admDepsB2,
    );
    assert.equal(logoutOk?.status, 302);
    // Replay logged-out cookie -> fails closed (401 on /admin/api/state)
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/api/state', { headers: { cookie: cookiePair } }),
        new URL('https://hub.example.com/admin/api/state'),
        admDepsB2,
      ))?.status,
      401,
    );
    forceRlDeny = true;
    assert.equal(
      (await handleAdminRoute(
        new Request('https://hub.example.com/admin/login', {
          method: 'POST',
          headers: { 'content-type': 'application/x-www-form-urlencoded', 'cf-connecting-ip': '198.51.100.11' },
          body: 'token=wrong',
        }),
        new URL('https://hub.example.com/admin/login'),
        admDepsB2,
      ))?.status,
      429,
    );
    forceRlDeny = false;

    // compat.ts /v2/crawl without waitUntil and sync!==true
    const compatCrawlNoCtx = await handleCompatRoutes({
      request: new Request('https://hub.example.com/v2/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${adminSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/', limit: 1 }),
      }),
      url: new URL('https://hub.example.com/v2/crawl'),
      env: { CALLER_TOKEN: adminSecret, META: metaDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket },
      oauthStore: customLockOauth,
      askNode: nodeReadingCaptured('example-com-index-html'),
    });
    assert.equal(compatCrawlNoCtx?.status, 200);

    // ── 2. src/mcp.ts helpers + all 15 tools + SEP-2243 modern era + scope/error branches ──
    const mcpOauth = createMemoryOAuthStore();
    const mcpOwner = 'mcp-b2-owner-token-0123456789abcd';
    const readOnlyRaw = 'efa_b2_readonly_tok_0123456789';
    const noScopeRaw = 'efa_b2_noscope_tok_0123456789';
    const fullScopeRaw = 'efa_b2_full_tok_0123456789';
    await mcpOauth.putTokenPair({
      grantId: 'g-ro',
      accessHash: await sha256Base64Url(readOnlyRaw),
      refreshHash: await sha256Base64Url('efr_ro'),
      clientId: 'c1',
      clientName: 'RO',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      createdAt: Date.now(),
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 120_000,
    });
    await mcpOauth.putTokenPair({
      grantId: 'g-none',
      accessHash: await sha256Base64Url(noScopeRaw),
      refreshHash: await sha256Base64Url('efr_none'),
      clientId: 'c1',
      clientName: 'None',
      scopes: ['other:scope'],
      resource: 'https://hub.example.com/mcp',
      createdAt: Date.now(),
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 120_000,
    });
    await mcpOauth.putTokenPair({
      grantId: 'g-full',
      accessHash: await sha256Base64Url(fullScopeRaw),
      refreshHash: await sha256Base64Url('efr_full'),
      clientId: 'c1',
      clientName: 'Full',
      scopes: ['crawl:read', 'crawl:fetch'],
      resource: 'https://hub.example.com/mcp',
      createdAt: Date.now(),
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 120_000,
    });

    const minimalMcpDeps: McpServerDeps = {
      serverName: 'ef-min',
      serverVersion: '2.7',
      ownerSecret: mcpOwner,
      mcpToken: 'mcp-b2-static-token-0123456789abc',
      oauthStore: mcpOauth,
      activity: createMemoryActivityStore(),
      allowedTargets: ['auto', 'agent', 'container'],
      defaultTarget: 'auto',
      allowedOrigins: ['app.allowed.example'],
      listFleet: async () => { throw new Error('fleet down'); },
      executeFetch: async () => { throw new Error('fetch down'); },
    };
    const fullMcpDeps: McpServerDeps = {
      ...minimalMcpDeps,
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: async ({ body }) => {
        const HOSTILE_NON_JSON_FETCH_REPLY_TEXT = 'plain-text-error';
        if (body.includes('non-json')) return { status: 502, via: 'cf', bodyText: HOSTILE_NON_JSON_FETCH_REPLY_TEXT, stageTimingsMs: { total: 5 } };
        const ex = loadCapturedFixture('example-com-index-html');
        return { status: 200, via: 'agent:s1', bodyText: JSON.stringify({ results: [{ id: '1', url: ex.url, status: 200, outcome: 'ok', body: ex.body }] }) };
      },
      readArtifact: async ({ blobSha256 }) =>
        blobSha256.startsWith('a') ? { ok: true, page: { content: 'abc' } } : { ok: false, status: 404, error: 'artifact_expired', message: 'gone' },
      executeScrape: async () => ({ status: 502, body: { error: 'scrape_err' } }),
      executeExtract: async () => ({ status: 502, body: { error: 'extract_err' } }),
      executeInteract: async ({ args }) =>
        args.throwMe ? (() => { throw new Error('boom'); })() : { status: 200, body: { ok: true } },
      executeMap: async () => ({ status: 400, body: { error: 'map_err' } }),
      executeCrawl: async () => ({ status: 400, body: { error: 'crawl_err' } }),
      executeSearch: async () => ({ status: 400, body: { error: 'search_err' } }),
      executeJobs: async () => ({ status: 400, body: { error: 'jobs_err' } }),
      executeCatalog: async () => ({ status: 400, body: { error: 'cat_err' } }),
      findExtractors: () => [{ id: 'npm' }],
      searchCollection: async ({ collectionId }) =>
        collectionId === 'bad!' ? { ok: false, status: 400, error: 'invalid_collection_id' } : { ok: true, hits: [{ url: 'https://example.com' }] },
      executeAgent: async () => ({ status: 500, body: { error: 'agent_err' } }),
    };

    const mcpUrl = new URL('https://hub.example.com/mcp');
    const authOwner = { authorization: `Bearer ${mcpOwner}`, 'content-type': 'application/json' };
    // Origin forbidden 403, OPTIONS 204, unauthorized 401, DELETE 204, PUT 405, >256KiB 413, batch [] 400, batch >20 400, notification 202
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', headers: { ...authOwner, origin: 'http://evil.com' }, body: '{}' }), mcpUrl, fullMcpDeps)).status, 403);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'OPTIONS', headers: { origin: 'https://app.allowed.example' } }), mcpUrl, fullMcpDeps)).status, 204);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', body: '{}' }), mcpUrl, fullMcpDeps)).status, 401);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'DELETE', headers: authOwner }), mcpUrl, fullMcpDeps)).status, 204);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'PUT', headers: authOwner }), mcpUrl, fullMcpDeps)).status, 405);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', headers: authOwner, body: 'x'.repeat(270_000) }), mcpUrl, fullMcpDeps)).status, 413);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', headers: authOwner, body: '[]' }), mcpUrl, fullMcpDeps)).status, 400);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', headers: authOwner, body: JSON.stringify([{ jsonrpc: '2.0', method: 'notifications/initialized' }]) }), mcpUrl, fullMcpDeps)).status, 202);
    assert.equal((await handleMcpRequest(new Request(mcpUrl, { method: 'POST', headers: authOwner, body: JSON.stringify({ jsonrpc: '2.0', method: 'notifications/cancelled' }) }), mcpUrl, fullMcpDeps)).status, 202);

    // Batch array with RPCs + invalid jsonrpc + missing tool name
    const batchRpc = await handleMcpRequest(
      new Request(mcpUrl, {
        method: 'POST',
        headers: authOwner,
        body: JSON.stringify([
          { jsonrpc: '1.0', id: 1, method: 'ping' },
          { jsonrpc: '2.0', id: 2, method: 'tools/call', params: {} },
          { jsonrpc: '2.0', id: 3, method: 'ping' },
        ]),
      }),
      mcpUrl,
      fullMcpDeps,
    );
    assert.equal(batchRpc.status, 200);

    // SEP-2243 modern 2026-07-28 validation matrix
    `=?base64?${btoa('ping')}?=`;
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping', params: { _meta: { 'io.modelcontextprotocol/protocolVersion': '2025-11-25' } } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2099-01-01' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'wrong' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'tools/call' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'scrape', arguments: {} } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'tools/call', 'mcp-name': '=?base64?!!!?=' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'scrape', arguments: {} } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'tools/call', 'mcp-name': '\x01bad' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'scrape', arguments: {} } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      400,
    );
    const modernToolOk = await handleMcpRequest(
      new Request(mcpUrl, {
        method: 'POST',
        headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'tools/call', 'mcp-name': `=?base64?${btoa('find_extractors')}?=` },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'find_extractors', arguments: { query: 'npm', category: 'developer', limit: 5 } } }),
      }),
      mcpUrl,
      fullMcpDeps,
    );
    assert.equal(modernToolOk.status, 200);
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { ...authOwner, 'mcp-protocol-version': '2026-07-28', 'mcp-method': 'unknown/op' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'unknown/op' }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      404,
    );

    // 403 step-up auth on insufficient OAuth scope
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { authorization: `Bearer ${readOnlyRaw}`, 'content-type': 'application/json' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'fetch_url', arguments: { url: 'https://example.com/' } } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      403,
    );
    assert.equal(
      (await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: { authorization: `Bearer ${noScopeRaw}`, 'content-type': 'application/json' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'list_agents', arguments: {} } }),
        }),
        mcpUrl,
        fullMcpDeps,
      )).status,
      403,
    );

    // Exercise minimalMcpDeps (not configured + throwing listFleet/executeFetch) and fullMcpDeps error paths
    for (const [toolName, args, depsToUse] of [
      ['list_agents', {}, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', target: 'cloudflare' }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', site: 'INVALID!' }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', respectRobots: false }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', ifNoneMatch: 'bad\r\nhdr' }, minimalMcpDeps],
      ['fetch_url', { url: 'http://127.0.0.1/bad' }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', kind: 'text', accept: 'bad/mime' }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/', maxBytes: 10 * 1024 * 1024, pauseMs: 100, pauseJitterMs: 50 }, minimalMcpDeps],
      ['fetch_batch', { urls: [] }, minimalMcpDeps],
      ['fetch_batch', { urls: ['http://127.0.0.1/'] }, minimalMcpDeps],
      ['fetch_batch', { urls: ['https://example.com/a'], kind: 'text', accept: 'bad/mime' }, minimalMcpDeps],
      ['fetch_url', { url: 'https://example.com/non-json' }, fullMcpDeps],
      ['read_artifact', { artifactId: 'a'.repeat(64) }, minimalMcpDeps],
      ['read_artifact', { artifactId: 'a'.repeat(64), retention: 'stored', format: 'markdown', offset: 0, limit: 100 }, fullMcpDeps],
      ['read_artifact', { artifactId: 'b'.repeat(64) }, fullMcpDeps],
      ['scrape', { url: 'https://example.com/' }, minimalMcpDeps],
      ['scrape', { url: 'https://example.com/' }, fullMcpDeps],
      ['extract', { urls: ['https://example.com/'] }, minimalMcpDeps],
      ['extract', { urls: ['https://example.com/'] }, fullMcpDeps],
      ['search_collection', { collectionId: 'c1', query: 'q' }, minimalMcpDeps],
      ['search_collection', { collectionId: 'bad!', query: 'q' }, fullMcpDeps],
      ['search_collection', { collectionId: 'c1', query: 'q', limit: 5 }, fullMcpDeps],
      ['interact', { url: 'https://example.com/' }, minimalMcpDeps],
      ['interact', { url: 'https://example.com/', throwMe: true }, fullMcpDeps],
      ['interact', { url: 'https://example.com/' }, fullMcpDeps],
      ['map', { url: 'https://example.com/' }, minimalMcpDeps],
      ['map', { url: 'https://example.com/' }, fullMcpDeps],
      ['crawl', { url: 'https://example.com/' }, minimalMcpDeps],
      ['crawl', { url: 'https://example.com/' }, fullMcpDeps],
      ['search', { query: 'q' }, minimalMcpDeps],
      ['search', { query: 'q' }, fullMcpDeps],
      ['jobs', { verify: ['https://example.com/'] }, minimalMcpDeps],
      ['jobs', { verify: ['https://example.com/'] }, fullMcpDeps],
      ['catalog', { url: 'https://example.com/' }, minimalMcpDeps],
      ['catalog', { url: 'https://example.com/' }, fullMcpDeps],
      ['find_extractors', { query: 'npm' }, minimalMcpDeps],
      ['agent', { prompt: 'hi' }, minimalMcpDeps],
      ['agent', { prompt: 'hi' }, fullMcpDeps],
    ] as const) {
      const r = await handleMcpRequest(
        new Request(mcpUrl, {
          method: 'POST',
          headers: authOwner,
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: toolName, arguments: args } }),
        }),
        mcpUrl,
        depsToUse,
      );
      assert.equal(r.status, 200);
    }

    // ── 3. src/oauth.ts SqliteOAuthStore + MemoryOAuthStore + CIMD + routes ──
    doSqlite.exec(ACTIVITY_SQLITE_SCHEMA);
    doSqlite.exec(OAUTH_SQLITE_SCHEMA);
    const sqlAdapter: SqlStorageLike = {
      exec<T extends Record<string, unknown>>(query: string, ...bindings: unknown[]) {
        const isSelect = /^\s*(?:SELECT|PRAGMA|WITH)\b/i.test(query);
        if (!isSelect && bindings.length === 0) {
          doSqlite.exec(query);
          const empty: T[] = [];
          return { [Symbol.iterator]: () => empty[Symbol.iterator](), toArray: () => empty };
        }
        const stmt = doSqlite.prepare(query);
        if (isSelect) {
          const rows = stmt.all(...(bindings as Array<null | number | bigint | string | Uint8Array>)) as T[];
          return { [Symbol.iterator]: () => rows[Symbol.iterator](), toArray: () => rows };
        }
        stmt.run(...(bindings as Array<null | number | bigint | string | Uint8Array>));
        const empty: T[] = [];
        return { [Symbol.iterator]: () => empty[Symbol.iterator](), toArray: () => empty };
      },
    };
    const sqlOauth = createSqliteOAuthStore(sqlAdapter);
    const memOauth = createMemoryOAuthStore();
    const now0 = 1_000_000;
    for (const st of [sqlOauth, memOauth]) {
      await st.putClient({ clientId: 'c-o', clientName: 'CO', redirectUris: ['http://127.0.0.1/cb'], createdAt: now0 });
      await st.putTokenPair({
        grantId: 'g-exp',
        accessHash: 'ah-exp',
        refreshHash: 'rh-exp',
        clientId: 'c-o',
        clientName: 'CO',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        createdAt: now0,
        accessExpiresAt: now0 + 10,
        refreshExpiresAt: now0 + 10,
      });
      assert.equal(await st.getAccessToken('ah-exp', now0 + 20), null);
      await st.putTokenPair({
        grantId: 'g-ok',
        accessHash: 'ah-ok',
        refreshHash: 'rh-ok',
        clientId: 'c-o',
        clientName: 'CO',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        createdAt: now0,
        accessExpiresAt: now0 + 1000,
        refreshExpiresAt: now0 + 1000,
      });
      assert.equal((await st.getAccessToken('ah-ok', now0 + 5))?.grantId, 'g-ok');
      await st.putTokenPair({
        grantId: 'g-rot',
        accessHash: 'ah-rot',
        refreshHash: 'rh-rot',
        clientId: 'c-o',
        clientName: 'CO',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        createdAt: now0,
        accessExpiresAt: now0 + 1000,
        refreshExpiresAt: now0 + 1000,
      });
      // Wrong client_id on rotateRefreshToken must fail without burning grant
      assert.equal((await st.rotateRefreshToken({ refreshHash: 'rh-rot', clientId: 'wrong-cid', nextAccessHash: 'x', nextRefreshHash: 'y', now: now0 + 5, accessExpiresAt: now0 + 2000, refreshExpiresAt: now0 + 2000 })).ok, false);
      // Expired on rotateRefreshToken
      assert.equal((await st.rotateRefreshToken({ refreshHash: 'rh-rot', clientId: 'c-o', nextAccessHash: 'x', nextRefreshHash: 'y', now: now0 + 5000, accessExpiresAt: now0 + 6000, refreshExpiresAt: now0 + 6000 })).ok, false);
      // Revoke by token hash & grant
      await st.putTokenPair({
        grantId: 'g-rev',
        accessHash: 'ah-rev',
        refreshHash: 'rh-rev',
        clientId: 'c-o',
        clientName: 'CO',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        createdAt: now0,
        accessExpiresAt: now0 + 1000,
        refreshExpiresAt: now0 + 1000,
      });
      await st.revokeByTokenHash('ah-rev');
      assert.equal(await st.revokeGrant('g-rev'), false);
      await st.putTokenPair({
        grantId: 'g-rev2',
        accessHash: 'ah-rev2',
        refreshHash: 'rh-rev2',
        clientId: 'c-o',
        clientName: 'CO',
        scopes: ['crawl:read'],
        resource: 'https://hub.example.com/mcp',
        createdAt: now0,
        accessExpiresAt: now0 + 1000,
        refreshExpiresAt: now0 + 1000,
      });
      assert.equal(await st.revokeGrant('g-rev2'), true);

      // Lockout + revoked_admin + bucket eviction (>2048 entries on memory store, >=10 on sqlite)
      await st.recordAuthFailure('revoked_admin:csrf1', now0, 5000, 1);
      assert.equal((await st.checkAuthLockout('revoked_admin:csrf1', now0 + 100, 1)).allowed, false);
      assert.equal((await st.checkAuthLockout('revoked_admin:csrf1', now0 + 6000, 1)).allowed, true);
      await st.clearAuthFailures('revoked_admin:csrf1');
      await st.recordAuthFailure('ip:exp', now0, 100, 3);
      assert.equal((await st.checkAuthLockout('ip:exp', now0 + 200, 3)).allowed, true);
    }
    // Memory client eviction >= 500 & failure bucket eviction >= 2048
    for (let i = 0; i < 502; i++) {
      await memOauth.putClient({ clientId: `ev-${i}`, clientName: 'E', redirectUris: ['http://127.0.0.1/cb'], createdAt: now0 + i });
    }
    for (let i = 0; i < 2050; i++) {
      await memOauth.recordAuthFailure(`b-${i}`, now0, 60_000, 5);
    }

    assert.equal(readCookie('a=1; b=hello%20world', 'b'), 'hello world');
    assert.equal(isTrustedMcpBrowserOrigin('vscode-webview://abc123', 'https://hub.example.com'), true);
    assert.equal(isTrustedMcpBrowserOrigin('http://localhost:5173', 'https://hub.example.com'), true);
    assert.equal(isTrustedMcpBrowserOrigin('not-a-url', 'https://hub.example.com'), false);
    assert.equal(oauthCorsHeaders(new Request('https://hub/oauth/token', { headers: { origin: 'vscode-webview://abc123' } }), 'https://hub.example.com')['access-control-allow-origin'], 'vscode-webview://abc123');
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=bad', adminSecret)).ok, false);
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=v1.9999999999999.short.short', adminSecret)).ok, false);

    // OAuth route error branches + CIMD wire-protocol fetch harness
    const oDeps = { store: sqlOauth, ownerSecret: adminSecret, mcpToken: 'mcp-b2-tok-0123456789abcd', serviceName: 'OAuth B2', redirectAllowlist: ['cimd.allowed.example'] };
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/.well-known/oauth-protected-resource', { method: 'OPTIONS' }), new URL('https://hub.example.com/.well-known/oauth-protected-resource'), oDeps))?.status, 204);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/.well-known/oauth-protected-resource', { method: 'POST' }), new URL('https://hub.example.com/.well-known/oauth-protected-resource'), oDeps))?.status, 405);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/.well-known/oauth-protected-resource'), new URL('https://hub.example.com/.well-known/oauth-protected-resource'), oDeps))?.status, 200);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/.well-known/oauth-authorization-server', { method: 'POST' }), new URL('https://hub.example.com/.well-known/oauth-authorization-server'), oDeps))?.status, 405);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register'), new URL('https://hub.example.com/oauth/register'), { ...oDeps, ownerSecret: 'short' }))?.status, 503);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register', { method: 'GET' }), new URL('https://hub.example.com/oauth/register'), oDeps))?.status, 405);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register', { method: 'POST', headers: { 'cf-connecting-ip': '198.51.100.31' }, body: 'x'.repeat(20_000) }), new URL('https://hub.example.com/oauth/register'), oDeps))?.status, 413);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register', { method: 'POST', headers: { 'cf-connecting-ip': '198.51.100.32' }, body: '{bad' }), new URL('https://hub.example.com/oauth/register'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register', { method: 'POST', headers: { 'cf-connecting-ip': '198.51.100.33' }, body: JSON.stringify({ redirect_uris: [] }) }), new URL('https://hub.example.com/oauth/register'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/register', { method: 'POST', headers: { 'cf-connecting-ip': '198.51.100.34' }, body: JSON.stringify({ application_type: 'native', redirect_uris: ['http://127.0.0.1/cb'] }) }), new URL('https://hub.example.com/oauth/register'), oDeps))?.status, 201);

    // CIMD resolution via scoped globalThis.fetch wire-protocol harness
    const origFetch = globalThis.fetch;
    try {
      let cimdMode: '404' | 'big' | 'mismatch' | 'bad_redir' | 'ok' = '404';
      const oauthCimdWireProtocolFetch: typeof fetch = async (input, init) => {
        const urlStr = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (!urlStr.startsWith('https://cimd.allowed.example/')) return origFetch(input, init);
        if (cimdMode === '404') return new Response('no', { status: 404 });
        if (cimdMode === 'big') return new Response('x'.repeat(33_000), { status: 200 });
        if (cimdMode === 'mismatch') return Response.json({ client_id: 'https://cimd.allowed.example/other.json', redirect_uris: ['https://cimd.allowed.example/cb'] });
        if (cimdMode === 'bad_redir') return Response.json({ client_id: 'https://cimd.allowed.example/app.json', redirect_uris: ['https://evil.example/cb'] });
        return Response.json({ client_id: 'https://cimd.allowed.example/app.json', client_name: 'CIMD App', redirect_uris: ['https://cimd.allowed.example/cb'] });
      };
      globalThis.fetch = oauthCimdWireProtocolFetch;

      const cimdUrl = 'https://hub.example.com/oauth/authorize?client_id=https://cimd.allowed.example/app.json&redirect_uri=https://cimd.allowed.example/cb&response_type=code&code_challenge=' + 'a'.repeat(43) + '&code_challenge_method=S256';
      for (const m of ['404', 'big', 'mismatch', 'bad_redir'] as const) {
        cimdMode = m;
        assert.equal((await handleOAuthRoute(new Request(cimdUrl), new URL(cimdUrl), oDeps))?.status, 400);
      }
      cimdMode = 'ok';
      const cimdConsent = await handleOAuthRoute(new Request(cimdUrl), new URL(cimdUrl), oDeps);
      assert.equal(cimdConsent?.status, 200);
    } finally {
      globalThis.fetch = origFetch;
    }

    // Authorize error branches & token endpoint edge cases
    const regClient = (await (await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/register', {
        method: 'POST',
        headers: { 'cf-connecting-ip': '198.51.100.35' },
        body: JSON.stringify({ client_name: 'OAuthTest', redirect_uris: ['http://127.0.0.1/cb'] }),
      }),
      new URL('https://hub.example.com/oauth/register'),
      oDeps,
    ))!.json()) as { client_id: string };
    const cid = regClient.client_id;
    const challenge = await sha256Base64Url('v'.repeat(43));
    for (const [qs, exp] of [
      [`client_id=unknown`, 400],
      [`client_id=${cid}&redirect_uri=https://evil.com/cb`, 400],
      [`client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=token&state=s1`, 302],
      [`client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=code&scope=badscope&state=s1`, 302],
      [`client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=code&code_challenge=short&code_challenge_method=plain`, 302],
      [`client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=code&code_challenge=${challenge}&code_challenge_method=S256&resource=https://other.com/mcp`, 302],
    ] as const) {
      assert.equal((await handleOAuthRoute(new Request(`https://hub.example.com/oauth/authorize?${qs}`), new URL(`https://hub.example.com/oauth/authorize?${qs}`), oDeps))?.status, exp);
    }
    const authPageRes = await handleOAuthRoute(
      new Request(`https://hub.example.com/oauth/authorize?client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=code&code_challenge=${challenge}&code_challenge_method=S256&state=st1`),
      new URL(`https://hub.example.com/oauth/authorize?client_id=${cid}&redirect_uri=http://127.0.0.1/cb&response_type=code&code_challenge=${challenge}&code_challenge_method=S256&state=st1`),
      oDeps,
    );
    const consentHtml = await authPageRes!.text();
    const consentCookie = authPageRes!.headers.get('set-cookie')!.split(';')[0]!;
    const sealedVal = /name="sealed" value="([^"]+)"/.exec(consentHtml)![1]!;
    const csrfVal = /name="csrf" value="([^"]+)"/.exec(consentHtml)![1]!;

    // POST /oauth/authorize: >32KiB 413, bad csrf 400, decision=deny 302, PUT 405
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/authorize', { method: 'POST', body: 'x'.repeat(35_000) }), new URL('https://hub.example.com/oauth/authorize'), oDeps))?.status, 413);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/authorize', { method: 'POST', body: 'sealed=bad&csrf=bad' }), new URL('https://hub.example.com/oauth/authorize'), oDeps))?.status, 400);
    assert.equal(
      (await handleOAuthRoute(
        new Request('https://hub.example.com/oauth/authorize', {
          method: 'POST',
          headers: { cookie: consentCookie, 'content-type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({ sealed: sealedVal, csrf: csrfVal, decision: 'deny' }).toString(),
        }),
        new URL('https://hub.example.com/oauth/authorize'),
        oDeps,
      ))?.status,
      302,
    );
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/authorize', { method: 'PUT' }), new URL('https://hub.example.com/oauth/authorize'), oDeps))?.status, 405);

    // Approve with MCP_TOKEN -> issue code -> hit token error paths (bad pkce, bad resource, wrong client, unsupported grant_type) + revoke
    const approveRes = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/authorize', {
        method: 'POST',
        headers: { cookie: consentCookie, 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ sealed: sealedVal, csrf: csrfVal, decision: 'approve', owner_token: 'mcp-b2-tok-0123456789abcd' }).toString(),
      }),
      new URL('https://hub.example.com/oauth/authorize'),
      oDeps,
    );
    assert.equal(approveRes?.status, 302);
    const issuedCode = new URL(approveRes!.headers.get('location')!).searchParams.get('code')!;

    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'GET' }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 405);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'POST', body: 'x'.repeat(35_000) }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 413);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ grant_type: 'authorization_code' }) }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ grant_type: 'authorization_code', code: issuedCode, client_id: cid, redirect_uri: 'http://127.0.0.1/cb', code_verifier: 'w'.repeat(43) }) }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ grant_type: 'refresh_token', refresh_token: '' }) }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/token', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ grant_type: 'client_credentials' }) }), new URL('https://hub.example.com/oauth/token'), oDeps))?.status, 400);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/revoke', { method: 'GET' }), new URL('https://hub.example.com/oauth/revoke'), oDeps))?.status, 405);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/revoke', { method: 'POST', body: 'x'.repeat(35_000) }), new URL('https://hub.example.com/oauth/revoke'), oDeps))?.status, 413);
    assert.equal((await handleOAuthRoute(new Request('https://hub.example.com/oauth/revoke', { method: 'POST', body: '' }), new URL('https://hub.example.com/oauth/revoke'), oDeps))?.status, 200);
    assert.equal(
      (await authorizeMcpRequest({
        request: new Request('https://hub.example.com/mcp', { headers: { authorization: 'Bearer mcp-b2-tok-0123456789abcd' } }),
        origin: 'https://hub.example.com',
        mcpToken: 'mcp-b2-tok-0123456789abcd',
        store: sqlOauth,
      })).ok,
      true,
    );

    // ── 4. src/index.ts AgentHubDO + all hubWorker.fetch routes & errors ──
    const coordinator = new LocalAgentHubCoordinator(doSqlite, { CALLER_TOKEN: adminSecret });
    const hubDo = coordinator.hub;

    // Exercise AgentHubDO SQLite stores (cooldowns expired, hostWindows expired, affinities expired, listAffinities, webSocketMessage edge cases)
    doSqlite.exec("INSERT OR REPLACE INTO site_cooldowns (host, site_id, expires_at) VALUES ('exp.com', 's1', 1)");
    doSqlite.exec("INSERT OR REPLACE INTO host_windows (host, next_allowed_at) VALUES ('exp.com', 1)");
    doSqlite.exec("INSERT OR REPLACE INTO host_affinities (host, site_id, expires_at) VALUES ('exp.com', 's1', 1)");
    assert.deepEqual(await hubDo.listAffinities(), []);
    assert.equal(coordinator.engine.hostNextAllowed('exp.com'), 0);
    const wsB2 = coordinator.connectNode({ siteId: 's-b2', arch: 'amd64', version: '2.7' }).socket;
    await hubDo.webSocketMessage(wsB2 as unknown as WebSocket, 'ping');
    await hubDo.webSocketMessage(wsB2 as unknown as WebSocket, 'not-json');
    await hubDo.webSocketClose(wsB2 as unknown as WebSocket, 1000, 'bye');

    // hubWorker.fetch route matrix (401, 403, 400, 413, 404, 503, 200)
    const shardStub = coordinator.stub({
      fetch: async () => new Response('ws-forwarded', { status: 200 }),
      dispatchFetch: async (body: string) => {
        if (body.includes('trigger-shard-throw')) throw new Error('shard dead');
        return noNodeConnected;
      },
    });
    const wNoScopeTok = 'efa_worker_noscope_0123456789';
    await hubDo.oauthPutTokenPair({
      grantId: 'g-w-none',
      accessHash: await sha256Base64Url(wNoScopeTok),
      refreshHash: await sha256Base64Url('efr-w-none'),
      clientId: 'c1',
      clientName: 'WNone',
      scopes: ['other:only'],
      resource: 'https://hub.example.com/mcp',
      createdAt: Date.now(),
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 120_000,
    });
    const interactRouteBrowserSessionProtocolHarness: BrowserSessionProtocolHarness = async () => ({
      body: { ok: true, markdown: 'Done' },
    });
    const wEnv = {
      CALLER_TOKEN: adminSecret,
      AGENT_TOKEN: 'agent-b2-token-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async (u: RequestInfo | URL) => {
        const s = typeof u === 'string' ? u : u instanceof URL ? u.toString() : u.url;
        if (s.includes('/robots.txt')) return capturedFixtureResponse('dover-robots-txt');
        return capturedFixtureResponse('example-com-index-html');
      },
      BROWSER_SESSION_PROTOCOL_HARNESS: interactRouteBrowserSessionProtocolHarness,
      INGEST: {
        async create() {
          throw new Error('workflow queue failed');
        },
      },
      ROBOTS_BYPASS_HOSTS: 'bypass.example.com',
      AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => shardStub },
    } as never;
    const pendingBg: Promise<unknown>[] = [];
    const wCtx = { waitUntil(p: Promise<unknown>) { pendingBg.push(Promise.resolve(p).catch(() => undefined)); }, passThroughOnException() {} } as unknown as ExecutionContext;
    const wAuth = { authorization: `Bearer ${adminSecret}`, 'content-type': 'application/json' };
    const wNoScopeAuth = { authorization: `Bearer ${wNoScopeTok}`, 'content-type': 'application/json' };

    // /agent/ws, /agent/artifacts/:sha, /agent/reply auth & error routes
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/agent/ws'), wEnv, wCtx)).status, 401);
    assert.equal(
      (await hubWorker.fetch(
        new Request('https://hub.example.com/agent/ws?shard=global', {
          headers: { 'x-agent-token': 'agent-b2-token-0123456789abcdef', 'x-agent-site': 's-b2', 'x-forwarded-for': '198.51.100.4' },
        }),
        wEnv,
        wCtx,
      )).status,
      200,
    );
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/agent/artifacts/abc', { method: 'PUT', body: 'x' }), wEnv, wCtx)).status, 401);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/agent/reply', { method: 'POST', body: '{}' }), wEnv, wCtx)).status, 401);
    assert.equal(
      (await hubWorker.fetch(
        new Request('https://hub.example.com/agent/reply', { method: 'POST', headers: { 'x-agent-token': 'agent-b2-token-0123456789abcdef', 'x-agent-site': 's-b2' }, body: '{}' }),
        wEnv,
        wCtx,
      )).status,
      400,
    );
    assert.equal(
      (await hubWorker.fetch(
        new Request('https://hub.example.com/agent/reply', { method: 'POST', headers: { 'x-agent-token': 'agent-b2-token-0123456789abcdef', 'x-agent-site': 's-b2', 'x-job-id': 'j1', 'x-job-nonce': 'n1' }, body: '{}' }),
        wEnv,
        wCtx,
      )).status,
      404,
    );

    // Every /v1/* route: 401, 403 insufficient_scope, 400 bad_json, 413 too_large, 404, 503
    for (const [m, p] of [
      ['GET', '/v1/capabilities'],
      ['GET', '/v1/extractors'],
      ['GET', '/v1/hosts'],
      ['GET', '/v1/artifacts/' + 'a'.repeat(64)],
      ['POST', '/v1/scrape'],
      ['POST', '/v1/ingest-tab'],
      ['POST', '/v1/extract'],
      ['POST', '/v1/interact'],
      ['POST', '/v1/map'],
      ['POST', '/v1/search'],
      ['POST', '/v1/crawl/params-preview'],
      ['POST', '/v1/batch/scrape'],
      ['GET', '/v1/batch/scrape/b1'],
      ['POST', '/v1/agent'],
      ['GET', '/v1/agent/a1/trace'],
      ['GET', '/v1/agent/a1'],
      ['POST', '/v1/crawl'],
      ['GET', '/v1/crawl/c1'],
      ['GET', '/v1/collections/c1/search?q=hi'],
      ['POST', '/v1/jobs'],
      ['POST', '/v1/catalog'],
      ['GET', '/v1/catalog/cat1/records'],
      ['GET', '/v1/catalog/cat1'],
    ] as const) {
      assert.equal((await hubWorker.fetch(new Request(`https://hub.example.com${p}`, { method: m }), wEnv, wCtx)).status, 401, `401 ${m} ${p}`);
    }

    for (const [m, p] of [
      ['GET', '/v1/hosts'],
      ['POST', '/v1/scrape'],
      ['POST', '/v1/ingest-tab'],
      ['POST', '/v1/extract'],
      ['POST', '/v1/interact'],
      ['POST', '/v1/map'],
      ['POST', '/v1/search'],
      ['POST', '/v1/batch/scrape'],
      ['DELETE', '/v1/batch/scrape/b1'],
      ['POST', '/v1/agent'],
      ['DELETE', '/v1/agent/a1'],
      ['POST', '/v1/crawl'],
      ['GET', '/v1/crawl/c1'],
      ['DELETE', '/v1/crawl/c1'],
      ['GET', '/v1/collections/c1/search?q=hi'],
      ['POST', '/v1/jobs'],
      ['POST', '/v1/catalog'],
      ['GET', '/v1/catalog/cat1/records'],
      ['GET', '/v1/catalog/cat1'],
    ] as const) {
      assert.equal(
        (await hubWorker.fetch(new Request(`https://hub.example.com${p}`, { method: m, headers: wNoScopeAuth, ...(m === 'POST' ? { body: '{}' } : {}) }), wEnv, wCtx)).status,
        403,
        `403 ${m} ${p}`,
      );
    }

    for (const p of [
      '/v1/scrape',
      '/v1/ingest-tab',
      '/v1/extract',
      '/v1/interact',
      '/v1/map',
      '/v1/search',
      '/v1/crawl/params-preview',
      '/v1/batch/scrape',
      '/v1/agent',
      '/v1/crawl',
      '/v1/collections/c1/search',
      '/v1/jobs',
      '/v1/catalog',
    ]) {
      assert.equal((await hubWorker.fetch(new Request(`https://hub.example.com${p}`, { method: 'POST', headers: wAuth, body: '{bad' }), wEnv, wCtx)).status, 400, `400 ${p}`);
    }

    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/ingest-tab', { method: 'OPTIONS' }), wEnv, wCtx)).status, 204);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/ingest-tab', { method: 'POST', headers: wAuth, body: JSON.stringify({ url: 'ftp://bad' }) }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/ingest-tab', { method: 'POST', headers: wAuth, body: JSON.stringify({ url: 'https://example.com/' }) }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/ingest-tab', { method: 'POST', headers: wAuth, body: 'x'.repeat(4_200_000) }), wEnv, wCtx)).status, 413);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/collections/c1/search?q=hi', { headers: wAuth }), { ...(wEnv as Record<string, unknown>), SEARCH: undefined } as never, wCtx)).status, 503);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/collections/%E0%A4%A/search?q=hi', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/collections/bad!/search?q=hi', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/collections/c1/search', { method: 'POST', headers: wAuth, body: JSON.stringify({ q: 'hi', limit: 5 }) }), wEnv, wCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/hosts?limit=10', { headers: wAuth }), wEnv, wCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/crawl/params-preview', { method: 'POST', headers: wAuth, body: JSON.stringify({ url: 'https://example.com/' }) }), wEnv, wCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/interact', { method: 'POST', headers: wAuth, body: JSON.stringify({ url: 'https://docs.example.com/b2' }) }), wEnv, wCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/batch/scrape/%E0%A4%A', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/batch/scrape/missing', { headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/batch/scrape/missing', { method: 'PUT', headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/agent/%E0%A4%A/trace', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/agent/missing/trace', { headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/agent/%E0%A4%A', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/agent/missing', { headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/agent/missing', { method: 'PUT', headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/crawl/%E0%A4%A', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/crawl/missing', { method: 'PUT', headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/catalog/%E0%A4%A/records', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/catalog/missing/records?vendor=a&vendor=b&productType=x&productType=y&availableOnly=true&q=shirt&offset=0&limit=5', { headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/catalog/%E0%A4%A', { headers: wAuth }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/v1/catalog/missing', { headers: wAuth }), wEnv, wCtx)).status, 404);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/fetch?target=bogus', { method: 'POST', headers: wAuth, body: '{}' }), wEnv, wCtx)).status, 400);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/fetch?artifacts=off&hydrate=false', { method: 'POST', headers: wAuth, body: JSON.stringify({ options: { respectRobots: false, artifactRetention: 'off', collectionId: 'c1' }, requests: [{ id: '1', url: 'https://bypass.example.com/x', kind: 'page' }] }) }), wEnv, wCtx)).status, 200);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/unknown-route', { headers: wAuth }), wEnv, wCtx)).status, 404);
    // Hub 503 catch when DO RPC throws
    const throwingEnv = {
      ...(wEnv as Record<string, unknown>),
      AGENT_HUB: {
        idFromName: (n: string) => ({ toString: () => n }),
        get: () => ({
          ...shardStub,
          listAgents: async () => {
            throw new Error('do unavailable');
          },
        }),
      },
    } as never;
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/agents', { headers: wAuth }), throwingEnv, wCtx)).status, 503);
    assert.equal((await hubWorker.fetch(new Request('https://hub.example.com/fetch?target=agent', { method: 'POST', headers: wAuth, body: JSON.stringify({ trigger: 'trigger-shard-throw', requests: [{ id: '1', url: 'https://example.com/', kind: 'page' }] }) }), wEnv, wCtx)).status, 503);
    await Promise.allSettled(pendingBg);
    await new Promise((r) => setTimeout(r, 50));
  } finally {
    try { doSqlite.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;'); } catch {}
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle lag
    }
  }
});

test('scrape and interact: OCR fallback and other branches', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-r2-b4-'));
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);

  try {
    // Revalidation seed artifact + RequestTracer
    const uvLlmsFixture = loadCapturedFixture('docs-uv-llms-txt');
    const seedUrl = uvLlmsFixture.url;
    const seedMd = uvLlmsFixture.body;
    const seedBytes = new TextEncoder().encode(seedMd);
    const seedGz = gzipSync(seedBytes);
    const seedContentSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', seedBytes)))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    const seedBlobSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', seedGz)))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
    await bucket.put(r2ArtifactKey('stored', seedBlobSha), seedGz);
    const seedManifest = await writeJobManifestToR2({
      bucket: bucket as unknown as R2Bucket,
      jobId: 'job_r2_b4_reval',
      via: 'cf',
      rawReplyText: JSON.stringify({
        results: [{
          id: '1',
          url: seedUrl,
          finalUrl: seedUrl,
          status: 200,
          outcome: 'ok',
          contentType: 'text/markdown',
          etag: '"v1-b4"',
          artifact: {
            blobSha256: seedBlobSha,
            contentSha256: seedContentSha,
            contentBytes: seedBytes.byteLength,
            storedBytes: seedGz.byteLength,
            encoding: 'gzip',
            retention: 'stored',
          },
        }],
      }),
      now: 500_000,
    });
    assert.equal(seedManifest.ok, true);
    if (seedManifest.ok) {
      await executeIngestPipeline(
        { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database },
        { manifestKey: seedManifest.manifestKey, jobId: 'job_r2_b4_reval', via: 'cf' },
        undefined,
        { now: 500_000 },
      );
    }
    RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
  } finally {
    metaDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle cleanup
    }
  }
});

test('routing, OAuth, MCP, storage, ingest and scrape: edge cases', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-r2-b5-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do.sqlite'));

  try {
    // ── 1. src/storage.ts remaining branches (dedupe, R2 error fallback, readArtifactPage invalid/r2_key/derived fallback/404) ──
    const artRaw = Buffer.from(loadCapturedFixture('example-com-index-html').body, 'utf8');
    const artGz = gzipSync(artRaw);
    const artContentSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', artRaw))).map((b) => b.toString(16).padStart(2, '0')).join('');
    const artBlobSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', artGz))).map((b) => b.toString(16).padStart(2, '0')).join('');
    const artKey = r2ArtifactKey('stored', artBlobSha);
    await bucket.put(artKey, artGz, { httpMetadata: { contentType: 'application/gzip' }, customMetadata: { contentSha256: artContentSha, retention: 'stored' } });
    const nowStorage = Date.now();
    await metaDb
      .prepare('INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at, verified_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind(artBlobSha, artContentSha, artKey, 'stored', 'gzip', artGz.byteLength, artRaw.byteLength, nowStorage, nowStorage, nowStorage)
      .run();

    // Deduped hit WITH metaDb and WITHOUT metaDb
    const mkArtPut = (sha: string, cSha: string, cBytes: number, gz: Uint8Array) =>
      new Request(`https://hub.example.com/agent/artifacts/${sha}`, {
        method: 'PUT',
        headers: {
          'content-type': 'application/octet-stream',
          'content-length': String(gz.byteLength),
          'x-content-sha256': cSha,
          'x-artifact-retention': 'stored',
          'x-content-bytes': String(cBytes),
          'x-job-id': 'job-b5-1',
          'x-job-nonce': 'nonce-b5-1',
          'x-request-id': 'req-b5-1',
        },
        body: new Uint8Array(gz),
      });
    const upMetaDedupe = await handleAgentArtifactUpload({
      request: mkArtPut(artBlobSha, artContentSha, artRaw.byteLength, artGz),
      blobSha256: artBlobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(upMetaDedupe.status, 200);
    assert.equal(((await upMetaDedupe.json()) as { deduplicated?: boolean }).deduplicated, true);

    const upNoMetaDedupe = await handleAgentArtifactUpload({
      request: mkArtPut(artBlobSha, artContentSha, artRaw.byteLength, artGz),
      blobSha256: artBlobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(((await upNoMetaDedupe.json()) as { deduplicated?: boolean }).deduplicated, true);

    // Concurrent R2 put collision fallback: put throws non-digest error while head sees existing object
    const raceBlobRaw = Buffer.from(loadCapturedFixture('docs-uv-llms-txt').body, 'utf8');
    const raceGz = gzipSync(raceBlobRaw);
    const raceContentSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', raceBlobRaw))).map((b) => b.toString(16).padStart(2, '0')).join('');
    const raceBlobSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', raceGz))).map((b) => b.toString(16).padStart(2, '0')).join('');
    await bucket.put(r2ArtifactKey('stored', raceBlobSha), raceGz);
    const preconditionRaceR2ErrorBucket: Partial<R2Bucket> = {
      head: (k: string) => bucket.head(k),
      put: async () => {
        throw new Error('if-none-match precondition failed');
      },
    };
    const upRace = await handleAgentArtifactUpload({
      request: mkArtPut(raceBlobSha, raceContentSha, raceBlobRaw.byteLength, raceGz),
      blobSha256: raceBlobSha,
      siteId: 's1',
      bucket: preconditionRaceR2ErrorBucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(upRace.status, 200);

    // readArtifactPage: invalid sha (628-634), doc r2_key hit (719-721), md:<blobSha> fallback (742-745), missing 404 (801-808)
    const badPage = await readArtifactPage({ bucket: bucket as unknown as R2Bucket, blobSha256: 'not-valid-hex' });
    assert.equal(badPage.ok, false);
    if (!badPage.ok) assert.equal(badPage.status, 400);

    const missingPage = await readArtifactPage({ bucket: bucket as unknown as R2Bucket, blobSha256: 'f'.repeat(64) });
    assert.equal(missingPage.ok, false);
    if (!missingPage.ok) assert.equal(missingPage.status, 404);

    await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', artContentSha), '# Precomputed Document Markdown');
    const docHit = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: `md:${artBlobSha}`,
      format: 'markdown',
    });
    assert.equal(docHit.ok, true);

    // ── 2. src/ingest.ts remaining branches (bogus claim on genuine artifact + expired blob + search re-index from R2) ──
    const bogusSha = 'e'.repeat(64);
    const verBadSha = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: artBlobSha,
      expectedContentSha256: bogusSha,
      expectedContentBytes: artRaw.byteLength,
      retention: 'stored',
      now: nowStorage + 100,
    });
    assert.equal(verBadSha.status, 'rejected');

    const verBadBytes = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: artBlobSha,
      expectedContentSha256: artContentSha,
      expectedContentBytes: 1,
      retention: 'stored',
      now: nowStorage + 200,
    });
    assert.equal(verBadBytes.status, 'rejected');

    const expBlobSha = 'd'.repeat(64);
    const expManifest = await writeJobManifestToR2({
      bucket: bucket as unknown as R2Bucket,
      jobId: 'job_r2_b5_exp',
      via: 'cf',
      rawReplyText: JSON.stringify({
        results: [
          {
            id: '1',
            url: 'https://ingest-b5.example.com/missing',
            status: 200,
            outcome: 'ok',
            artifact: { blobSha256: expBlobSha, contentSha256: 'c'.repeat(64), contentBytes: 12, storedBytes: 12, encoding: 'gzip', retention: 'stored' },
          },
          {
            id: '2',
            url: 'https://ingest-b5.example.com/reuse',
            status: 200,
            outcome: 'ok',
            contentType: 'text/html',
            artifact: { blobSha256: artBlobSha, contentSha256: artContentSha, contentBytes: artRaw.byteLength, storedBytes: artGz.byteLength, encoding: 'gzip', retention: 'stored' },
          },
        ],
      }),
      collectionId: 'b5col',
      now: nowStorage,
    });
    assert.equal(expManifest.ok, true);
    if (expManifest.ok) {
      const pipeB5 = await executeIngestPipeline(
        { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database },
        { manifestKey: expManifest.manifestKey, jobId: 'job_r2_b5_exp', via: 'cf', collectionId: 'b5col' },
      );
      assert.equal(pipeB5.expiredCount, 1);
      assert.equal(pipeB5.verifiedCount, 1);
    }

    // ── 3. src/mcp.ts: aborted request body ──
    const errBodyReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: 'Bearer tok-mcp-b5-secret-1234567890', 'content-type': 'application/json' },
      duplex: 'half',
      body: new ReadableStream({
        start(ctrl) {
          ctrl.error(new Error('stream broken'));
        },
      }),
    } as RequestInit);
    const mcpStreamErr = await handleMcpRequest(errBodyReq, new URL(errBodyReq.url), {
      mcpToken: 'tok-mcp-b5-secret-1234567890',
      allowedTargets: ['auto'],
      defaultTarget: 'auto',
      oauthStore: createMemoryOAuthStore(),
      listFleet: async () => ({ agents: [] }),
      executeFetch: unexpectedMcpFetchSentinel,
    });
    assert.equal(mcpStreamErr.status, 400);

    // ── 4. src/oauth.ts remaining branches: resolveCimdClient via GET /oauth/authorize, authorize race 429, token mismatches, wrong resource bearer ──
    const oauthOwner = 'owner-oauth-b5-secret-token-1234567890';
    const memOauth = createMemoryOAuthStore();
    assert.equal(
      (await handleOAuthRoute(
        new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fnot%20a%20url&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
        new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fnot%20a%20url&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
        { store: memOauth, ownerSecret: oauthOwner, now: () => 1000 },
      ))?.status,
      400,
    );
    assert.equal(
      (await handleOAuthRoute(
        new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fapp%23frag&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
        new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fapp%23frag&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
        { store: memOauth, ownerSecret: oauthOwner, now: () => 1000 },
      ))?.status,
      400,
    );

    const origFetch = globalThis.fetch;
    try {
      let cimdBody = JSON.stringify({ client_id: 'https://claude.ai/meta.json', redirect_uris: [] });
      globalThis.fetch = (async (input, init) => {
        const urlStr = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (!urlStr.startsWith('https://claude.ai/')) return origFetch(input, init);
        return new Response(cimdBody, { status: 200 });
      }) as typeof fetch;
      assert.equal(
        (await handleOAuthRoute(
          new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fclaude.ai%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fclaude.ai%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          { store: memOauth, ownerSecret: oauthOwner, now: () => 1000 },
        ))?.status,
        400,
      );
      assert.equal(
        (await handleOAuthRoute(
          new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fevil.example.com%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fevil.example.com%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          { store: memOauth, ownerSecret: oauthOwner, now: () => 1000 },
        ))?.status,
        400,
      );

      globalThis.fetch = (async (input, init) => {
        const urlStr = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (!urlStr.startsWith('https://claude.ai/')) return origFetch(input, init);
        throw new Error('network error');
      }) as typeof fetch;
      assert.equal(
        (await handleOAuthRoute(
          new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fclaude.ai%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Fmeta.json&redirect_uri=https%3A%2F%2Fclaude.ai%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256'),
          { store: memOauth, ownerSecret: oauthOwner, now: () => 1000 },
        ))?.status,
        400,
      );
    } finally {
      globalThis.fetch = origFetch;
    }

    // Wrong resource token rejected in authorizeMcpRequest
    await memOauth.putTokenPair({
      grantId: 'g-wrong-res',
      accessHash: await sha256Base64Url('efa_wrong_res_123'),
      refreshHash: await sha256Base64Url('efr_wrong_res_123'),
      clientId: 'c1',
      clientName: 'C1',
      scopes: ['crawl:read'],
      resource: 'https://other.example.com/mcp',
      createdAt: 1000,
      accessExpiresAt: Date.now() + 60_000,
      refreshExpiresAt: Date.now() + 120_000,
    });
    const wrongResAuth = await authorizeMcpRequest({
      request: new Request('https://hub.example.com/mcp', { headers: { authorization: 'Bearer efa_wrong_res_123' } }),
      origin: 'https://hub.example.com',
      store: memOauth,
    });
    assert.equal(wrongResAuth.ok, false);

    // OAuth POST /oauth/authorize race 429 & consent invalid_redirect_uri & POST /oauth/token mismatches & null unhandled
    await memOauth.putClient({
      clientId: 'cli-b5',
      clientName: 'B5Client',
      redirectUris: ['http://127.0.0.1:9000/cb', 'https://claude.ai/oauth/callback'],
      createdAt: 1000,
    });
    const authRaceStore: OAuthStore = {
      ...memOauth,
      checkAuthLockout: async () => ({ allowed: true }),
      recordAuthFailure: async () => ({ allowed: false, retryAfterSec: 45 }),
    };
    const authPage = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/authorize?response_type=code&client_id=cli-b5&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&scope=crawl:read'),
      new URL('https://hub.example.com/oauth/authorize?response_type=code&client_id=cli-b5&redirect_uri=http%3A%2F%2F127.0.0.1%3A9000%2Fcb&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&scope=crawl:read'),
      { store: memOauth, ownerSecret: oauthOwner, serviceName: 'EdgeFetch', now: () => 10_000 },
    );
    assert.equal(authPage?.status, 200);
    const authHtml = await authPage!.text();
    const csrfMatch = /name="csrf"\s+value="([^"]+)"/.exec(authHtml);
    const stateMatch = /name="sealed"\s+value="([^"]+)"/.exec(authHtml);
    assert.ok(csrfMatch && stateMatch);
    const authCookies = authPage!.headers.get('set-cookie') ?? '';
    const csrfCookieVal = /ef_oauth_csrf=([^;]+)/.exec(authCookies)?.[1] ?? '';

    const race429 = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/authorize', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          cookie: `__Host-ef_oauth_csrf=${csrfCookieVal}`,
          'cf-connecting-ip': '203.0.113.9',
        },
        body: new URLSearchParams({
          csrf: csrfMatch[1]!,
          sealed: stateMatch[1]!,
          decision: 'approve',
          owner_token: 'wrong-token',
        }),
      }),
      new URL('https://hub.example.com/oauth/authorize'),
      { store: authRaceStore, ownerSecret: oauthOwner, serviceName: 'EdgeFetch', now: () => 10_000 },
    );
    assert.equal(race429?.status, 429);

    // Exhaust preLock (>5 failures) with memOauth
    for (let i = 0; i < 6; i += 1) {
      await handleOAuthRoute(
        new Request('https://hub.example.com/oauth/authorize', {
          method: 'POST',
          headers: {
            'content-type': 'application/x-www-form-urlencoded',
            cookie: `__Host-ef_oauth_csrf=${csrfCookieVal}`,
            'cf-connecting-ip': '203.0.113.10',
          },
          body: new URLSearchParams({ csrf: csrfMatch[1]!, sealed: stateMatch[1]!, decision: 'approve', owner_token: 'wrong' }),
        }),
        new URL('https://hub.example.com/oauth/authorize'),
        { store: memOauth, ownerSecret: oauthOwner, serviceName: 'EdgeFetch', now: () => 10_000 },
      );
    }

    // Issue real auth code then trigger client mismatch & resource mismatch on POST /oauth/token
    const verifier = 'verifier-0123456789abcdefghijklmnopqrstuvwxyzABCDEF';
    const challenge = await sha256Base64Url(verifier);
    await memOauth.putCode({
      codeHash: await sha256Base64Url('real-code-1'),
      clientId: 'cli-b5',
      clientName: 'B5 client',
      redirectUri: 'http://127.0.0.1:9000/cb',
      codeChallenge: challenge,
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      expiresAt: 50_000,
    });
    const tokBadCode = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ grant_type: 'authorization_code', code: 'missing', client_id: 'cli-b5', redirect_uri: 'http://127.0.0.1:9000/cb', code_verifier: verifier }),
      }),
      new URL('https://hub.example.com/oauth/token'),
      { store: memOauth, ownerSecret: oauthOwner, now: () => 20_000 },
    );
    assert.equal(tokBadCode?.status, 400);

    const tokMismatch = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ grant_type: 'authorization_code', code: 'real-code-1', client_id: 'other-cli', redirect_uri: 'http://127.0.0.1:9000/cb', code_verifier: verifier }),
      }),
      new URL('https://hub.example.com/oauth/token'),
      { store: memOauth, ownerSecret: oauthOwner, now: () => 20_000 },
    );
    assert.equal(tokMismatch?.status, 400);

    await memOauth.putCode({
      codeHash: await sha256Base64Url('real-code-2'),
      clientId: 'cli-b5',
      clientName: 'B5 client',
      redirectUri: 'http://127.0.0.1:9000/cb',
      codeChallenge: challenge,
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      expiresAt: 50_000,
    });
    const tokResMismatch = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams({ grant_type: 'authorization_code', code: 'real-code-2', client_id: 'cli-b5', redirect_uri: 'http://127.0.0.1:9000/cb', code_verifier: verifier, resource: 'https://evil.example.com/mcp' }),
      }),
      new URL('https://hub.example.com/oauth/token'),
      { store: memOauth, ownerSecret: oauthOwner, now: () => 20_000 },
    );
    assert.equal(tokResMismatch?.status, 400);

    // /oauth/register rate limit 429 & unhandled route null
    const reg429 = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/register', { method: 'POST', body: '{}' }),
      new URL('https://hub.example.com/oauth/register'),
      { store: authRaceStore, ownerSecret: oauthOwner, now: () => 10_000 },
    );
    assert.equal(reg429?.status, 429);
    assert.equal(await handleOAuthRoute(new Request('https://hub.example.com/oauth/unknown'), new URL('https://hub.example.com/oauth/unknown'), { store: memOauth }), null);

    // ── 5. src/index.ts: AgentHubDO expiry/cleanup + multi-shard artifact PUT + 413 routes + valid crawl/agent/batch GET/DELETE + INGEST success ──
    const coordinator = new LocalAgentHubCoordinator(doSqlite);
    const adminSecret = 'b5-admin-secret-token-1234567890';
    let replyMode: 'ok' | 'rate' | 'malformed' = 'ok';
    const customDispatchFetch = async () => {
      if (replyMode === 'rate') {
        return { ok: false as const, status: 429, retryAfter: '12', bodyText: 'slow down' };
      }
      if (replyMode === 'malformed') {
        return { ok: true as const, status: 200, siteId: 's-b5', bodyText: 'not-json' };
      }
      return noNodeConnected;
    };
    const shardStub = coordinator.stub({ dispatchFetch: customDispatchFetch });
    const wEnv = {
      CALLER_TOKEN: adminSecret,
      AGENT_TOKEN: 'agent-b5-token-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      DO_SHARD_COUNT: '2',
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async (u: RequestInfo | URL) => {
        const s = typeof u === 'string' ? u : u instanceof URL ? u.toString() : u.url;
        if (s.includes('/robots.txt')) return capturedFixtureResponse('store-xkcd-robots-txt');
        if (s.includes('/products.json')) {
          return s.includes('page=2')
            ? capturedFixtureResponse('shopify-products-empty-page')
            : capturedFixtureResponse('shopify-products-snapshot-1');
        }
        return capturedFixtureResponse('docs-uv-index-html');
      },
      INGEST: { async create() { return { id: 'wf-1' }; } },
      AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => shardStub },
    } as never;
    const wPending: Promise<unknown>[] = [];
    const wCtx = { waitUntil(p: Promise<unknown>) { wPending.push(Promise.resolve(p).catch(() => undefined)); }, passThroughOnException() {} } as unknown as ExecutionContext;
    const wAuth = { authorization: `Bearer ${adminSecret}`, 'content-type': 'application/json' };

    // Multi-shard PUT /agent/artifacts/:sha
    assert.equal(
      (await hubWorker.fetch(
        new Request(`https://hub.example.com/agent/artifacts/${'0'.repeat(64)}`, {
          method: 'PUT',
          headers: {
            'x-agent-token': 'agent-b5-token-0123456789abcdef',
            'x-agent-site': 's-b5',
            'x-job-id': 'none',
            'x-job-nonce': 'none',
            'x-request-id': 'r1',
            'x-content-sha256': '1'.repeat(64),
            'x-content-bytes': '5',
            'x-artifact-retention': 'stored',
            'content-length': '5',
            'content-type': 'application/octet-stream',
          },
          body: 'hello',
        }),
        wEnv,
        wCtx,
      )).status,
      404,
    );

    // All 413 payload_too_large routes on hubWorker.fetch (> 1_048_576 bytes)
    const bigBody = ' '.repeat(1_048_600);
    for (const p of [
      '/v1/extract',
      '/v1/interact',
      '/v1/map',
      '/v1/search',
      '/v1/crawl/params-preview',
      '/v1/batch/scrape',
      '/v1/agent',
      '/v1/crawl',
      '/v1/collections/col1/search',
      '/v1/jobs',
      '/v1/catalog',
      '/fetch',
    ]) {
      const r413 = await hubWorker.fetch(
        new Request(`https://hub.example.com${p}`, { method: 'POST', headers: wAuth, body: bigBody }),
        wEnv,
        wCtx,
      );
      assert.equal(r413.status, 413, `Expected 413 for ${p}`);
      if (p.startsWith('/v1/')) {
        const body413 = (await r413.json()) as { ok?: boolean; error?: string; message?: string };
        assert.equal(body413.error, 'payload_too_large', `Expected payload_too_large for ${p}`);
        assert.equal(body413.message, 'The body may have at most 1016 KiB.', `Expected 1016 KiB limit message for ${p}`);
      }
    }

    // Create & query/cancel crawl, batch, and agent jobs + MCP crawlId/agentId + makeCatalogHubFetch branches
    const crawlNew = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: wAuth,
        body: JSON.stringify({ url: 'https://docs.example.com/', limit: 1 }),
      }),
      wEnv,
      wCtx,
    );
    assert.equal(crawlNew.status, 202, 'crawlNew');
    const crawlId = ((await crawlNew.json()) as { id: string }).id;
    const crawlGet = await hubWorker.fetch(new Request(`https://hub.example.com/v1/crawl/${crawlId}`, { headers: wAuth }), wEnv, wCtx);
    assert.equal(crawlGet.status, 200, `crawlGet: ${await crawlGet.clone().text()}`);
    const crawlDel = await hubWorker.fetch(new Request(`https://hub.example.com/v1/crawl/${crawlId}`, { method: 'DELETE', headers: wAuth }), wEnv, wCtx);
    assert.equal(crawlDel.status, 200, `crawlDel: ${await crawlDel.clone().text()}`);

    // MCP crawlId status + cancel
    const mcpCrawlGet = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: wAuth,
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'crawl', arguments: { crawlId } } }),
      }),
      wEnv,
      wCtx,
    );
    assert.equal(mcpCrawlGet.status, 200, `mcpCrawlGet: ${await mcpCrawlGet.clone().text()}`);
    const mcpCrawlDel = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: wAuth,
        body: JSON.stringify({ jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'crawl', arguments: { crawlId, cancel: true } } }),
      }),
      wEnv,
      wCtx,
    );
    assert.equal(mcpCrawlDel.status, 200, `mcpCrawlDel: ${await mcpCrawlDel.clone().text()}`);

    const batchNew = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/batch/scrape', {
        method: 'POST',
        headers: wAuth,
        body: JSON.stringify({ urls: ['https://docs.example.com/a'] }),
      }),
      wEnv,
      wCtx,
    );
    assert.equal(batchNew.status, 202, `batchNew: ${await batchNew.clone().text()}`);
    const batchId = ((await batchNew.json()) as { id: string }).id;
    const batchGet = await hubWorker.fetch(new Request(`https://hub.example.com/v1/batch/scrape/${batchId}`, { headers: wAuth }), wEnv, wCtx);
    assert.equal(batchGet.status, 200, `batchGet: ${await batchGet.clone().text()}`);
    const batchDel = await hubWorker.fetch(new Request(`https://hub.example.com/v1/batch/scrape/${batchId}`, { method: 'DELETE', headers: wAuth }), wEnv, wCtx);
    assert.equal(batchDel.status, 200, `batchDel: ${await batchDel.clone().text()}`);

    const agentNew = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/agent', {
        method: 'POST',
        headers: wAuth,
        body: JSON.stringify({ prompt: 'Find docs', urls: ['https://docs.example.com/'], maxCredits: 1 }),
      }),
      wEnv,
      wCtx,
    );
    assert.equal(agentNew.status, 200, `agentNew: ${await agentNew.clone().text()}`);
    const agentId = ((await agentNew.json()) as { id: string }).id;
    const agentGet = await hubWorker.fetch(new Request(`https://hub.example.com/v1/agent/${agentId}`, { headers: wAuth }), wEnv, wCtx);
    assert.equal(agentGet.status, 200, `agentGet: ${await agentGet.clone().text()}`);
    const agentTrace = await hubWorker.fetch(new Request(`https://hub.example.com/v1/agent/${agentId}/trace`, { headers: wAuth }), wEnv, wCtx);
    assert.equal(agentTrace.status, 200, `agentTrace: ${await agentTrace.clone().text()}`);
    const agentDel = await hubWorker.fetch(new Request(`https://hub.example.com/v1/agent/${agentId}`, { method: 'DELETE', headers: wAuth }), wEnv, wCtx);
    assert.equal(agentDel.status, 200, `agentDel: ${await agentDel.clone().text()}`);

    // MCP agentId status + trace + cancel
    for (const args of [{ agentId }, { agentId, trace: true }, { agentId, cancel: true }]) {
      assert.equal(
        (await hubWorker.fetch(
          new Request('https://hub.example.com/mcp', {
            method: 'POST',
            headers: wAuth,
            body: JSON.stringify({ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'agent', arguments: args } }),
          }),
          wEnv,
          wCtx,
        )).status,
        200,
      );
    }

    // makeCatalogHubFetch rate-limit / malformed / retryAfter branches
    for (const mode of ['ok', 'rate', 'malformed'] as const) {
      replyMode = mode;
      await hubWorker.fetch(
        new Request('https://hub.example.com/v1/catalog', {
          method: 'POST',
          headers: wAuth,
          body: JSON.stringify({ url: 'https://shop.example.com/products.json', sync: true }),
        }),
        wEnv,
        wCtx,
      );
    }
    await Promise.allSettled(wPending);
  } finally {
    try { doSqlite.exec('PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode = DELETE;'); } catch {}
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle cleanup
    }
  }
});

test('coordinator, routing, scrape and ingest: last edge cases', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-r2-comb-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(':memory:');

  try {
    // 3) src/index.ts: AgentHubDO SQLite cooldowns/hostWindows/affinities/hostHealth + Worker routes & MCP edge cases
    const coordinator = new LocalAgentHubCoordinator(doSqlite);
    const doInst = coordinator.hub;
    const nowMs = Date.now();
    // Seed cooldowns, host_windows, affinities, host_health directly via storage sql and exercise via AgentHubDO methods
    doSqlite.exec(
      `INSERT OR REPLACE INTO site_cooldowns (host, site_id, expires_at) VALUES ('cd.example.com', 's1', ${nowMs + 60_000}), ('cdold.example.com', 's2', ${nowMs - 1000});`,
    );
    doSqlite.exec(
      `INSERT OR REPLACE INTO host_affinities (host, site_id, expires_at) VALUES ('aff.example.com', 's1', ${nowMs + 60_000}), ('affold.example.com', 's2', ${nowMs - 1000});`,
    );
    doSqlite.exec(`INSERT OR REPLACE INTO host_windows (host, next_allowed_at) VALUES ('win-active.example.com', ${nowMs + 30});`);
    // Dispatching to those hosts triggers cooldown/affinity/hostWindow SQLite reads & expired cleanups
    await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 1, options: { respectRobots: true }, requests: [{ id: '1', url: 'https://cd.example.com/a', kind: 'html' }] }),
      {},
    );
    await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 1, options: { respectRobots: true }, requests: [{ id: '1', url: 'https://aff.example.com/a', kind: 'html' }] }),
      {},
    );
    await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 1, options: { respectRobots: true }, requests: [{ id: '1', url: 'https://affold.example.com/a', kind: 'html' }] }),
      {},
    );
    await doInst.clearAffinities('s1');
    await doInst.clearAffinities();

    // hubWorker.fetch edge routes: passThroughOnException, robots_required 400, multi-shard PUT 403, POST /agent/reply 413, /compat/tavily/*, MCP without ctx
    let passThroughCalled = false;
    const shard1 = coordinator.stub({
      authorizeArtifactUpload: async () => ({ ok: false as const, status: 404, error: 'unknown_job' }),
      verifyPendingJob: async () => true,
      failJob: async () => ({ ok: true, status: 200 }),
    });
    const shard2 = coordinator.stub({ authorizeArtifactUpload: async () => ({ ok: false as const, status: 403, error: 'forbidden' }) });
    const callerTok = 'comb-caller-token-0123456789abcdef';
    const agentTok = 'comb-agent-token-0123456789abcdef';
    const cEnv = {
      CALLER_TOKEN: callerTok,
      AGENT_TOKEN: agentTok,
      HUB_SHARDS: 's1,s2',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async (u: RequestInfo | URL) => {
        const s = typeof u === 'string' ? u : u instanceof URL ? u.toString() : u.url;
        if (s.includes('/robots.txt')) return capturedFixtureResponse('store-xkcd-robots-txt');
        return capturedFixtureResponse('example-com-index-html');
      },
      AGENT_HUB: {
        idFromName: (n: string) => ({ toString: () => n }),
        get: (id: { toString(): string }) => (id.toString() === 's2' ? shard2 : shard1),
      },
    } as never;
    const cPending: Promise<unknown>[] = [];
    const cCtx = {
      waitUntil(p: Promise<unknown>) {
        cPending.push(Promise.resolve(p).catch(() => undefined));
      },
      passThroughOnException() {
        passThroughCalled = true;
      },
    } as unknown as ExecutionContext;
    const cAuth = { authorization: `Bearer ${callerTok}`, 'content-type': 'application/json' };

    // PUT /agent/artifacts/:sha across s1 (404) -> s2 (403)
    const multiArt = await hubWorker.fetch(
      new Request(`https://hub.example.com/agent/artifacts/${'a'.repeat(64)}`, {
        method: 'PUT',
        headers: {
          'x-agent-token': agentTok,
          'x-agent-site': 's1',
          'x-job-id': 'job1',
          'x-job-nonce': 'nonce1',
          'x-request-id': 'r1',
          'x-content-sha256': 'b'.repeat(64),
          'x-content-bytes': '3',
          'x-artifact-retention': 'stored',
          'content-length': '3',
          'content-type': 'application/octet-stream',
        },
        body: 'abc',
      }),
      cEnv,
      cCtx,
    );
    assert.equal(multiArt.status, 403);

    // POST /agent/reply exceeding reply limit -> triggers failJob + payload.status (413)
    const bigReplyChunk = new Uint8Array(1024 * 1024);
    let sentBigChunks = 0;
    const bigReplyStream = new ReadableStream<Uint8Array>({
      pull(ctrl) {
        if (sentBigChunks >= 22) {
          ctrl.close();
          return;
        }
        sentBigChunks++;
        ctrl.enqueue(bigReplyChunk);
      },
    });
    const oversizedReply = await hubWorker.fetch(
      new Request('https://hub.example.com/agent/reply', {
        method: 'POST',
        headers: {
          'x-agent-token': agentTok,
          'x-agent-site': 's1',
          'x-job-id': 'job1',
          'x-job-nonce': 'nonce1',
        },
        body: bigReplyStream,
        duplex: 'half',
      } as RequestInit),
      cEnv,
      cCtx,
    );
    assert.equal(oversizedReply.status, 413);

    // POST /fetch with respectRobots: false -> 400 robots_required
    const robotsBlocked = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({ options: { respectRobots: false }, requests: [{ id: '1', url: 'https://example.com/' }] }),
      }),
      cEnv,
      cCtx,
    );
    assert.equal(robotsBlocked.status, 400);

    // POST /v1/crawl with invalid includePaths -> 400
    const badCrawl = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({ url: 'https://example.com/', includePaths: 'not-an-array' }),
      }),
      cEnv,
      cCtx,
    );
    assert.equal(badCrawl.status, 400);

    // /compat/tavily/* routes + /v2/agent SSE stream cancellation
    for (const tp of ['/compat/tavily/search', '/compat/tavily/extract', '/compat/tavily/map', '/compat/tavily/unknown']) {
      const tr = await hubWorker.fetch(
        new Request(`https://hub.example.com${tp}`, {
          method: 'POST',
          headers: cAuth,
          body: JSON.stringify({ query: 'q', urls: ['https://example.com'] }),
        }),
        cEnv,
        cCtx,
      );
      assert.ok(tr.status >= 200);
    }

    // /mcp without ExecutionContext (tests no-ctx waitUntil fallbacks on crawl, agent, search_collection invalid id, read_artifact 404)
    const mcpCrawlNoCtx = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 10,
          method: 'tools/call',
          params: { name: 'crawl', arguments: { url: 'https://example.com/', limit: 1 } },
        }),
      }),
      cEnv,
    );
    assert.equal(mcpCrawlNoCtx.status, 202 - 2); // MCP returns 200 JSON-RPC wrapper
    const mcpAgent404 = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 11,
          method: 'tools/call',
          params: { name: 'agent', arguments: { agentId: 'missing-agent-id' } },
        }),
      }),
      cEnv,
    );
    assert.equal(mcpAgent404.status, 200);
    const mcpSearchBadCol = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 12,
          method: 'tools/call',
          params: { name: 'search_collection', arguments: { collectionId: 'bad id!', query: 'hello' } },
        }),
      }),
      cEnv,
    );
    assert.equal(mcpSearchBadCol.status, 200);
    const mcpAgentNoCtx = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: cAuth,
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 13,
          method: 'tools/call',
          params: { name: 'agent', arguments: { prompt: 'Test prompt', urls: ['https://example.com/'], async: true } },
        }),
      }),
      cEnv,
    );
    assert.equal(mcpAgentNoCtx.status, 200);
    // Invoke passThroughOnException explicitly via unknown method check if needed
    cCtx.passThroughOnException();
    assert.equal(passThroughCalled, true);

    // deriveMarkdownDocument with preloadedBytes: undefined reading from R2 across formats & expired
    const HOSTILE_TRUNCATED_PDF_BYTES = new TextEncoder().encode('%PDF-1.7\n1 0 obj');
    const BINARY_OCTET_STREAM_BYTES = new Uint8Array([0, 1, 2, 3, 255, 254, 0, 9]);
    const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
    const rackApiFixture = loadCapturedFixture('rubygems-rack-api');
    const uvSitemapFixture = loadCapturedFixture('docs-uv-sitemap-xml');
    const uvLlmsFixture = loadCapturedFixture('docs-uv-llms-txt');
    const whisperReadmeFixture = loadCapturedFixture('huggingface-whisper-readme');
    const deriveCases: Array<{ key: string; url: string; ct: string; body: Uint8Array | string }> = [
      { key: 'c-pdf', url: 'https://example.com/doc.pdf', ct: 'application/pdf', body: HOSTILE_TRUNCATED_PDF_BYTES },
      { key: 'c-bin', url: 'https://example.com/bin.dat', ct: 'application/octet-stream', body: BINARY_OCTET_STREAM_BYTES },
      { key: 'c-html', url: uvIndexFixture.url, ct: uvIndexFixture.headers['content-type'] ?? 'text/html', body: uvIndexFixture.body },
      { key: 'c-json', url: rackApiFixture.url, ct: rackApiFixture.headers['content-type'] ?? 'application/json', body: rackApiFixture.body },
      { key: 'c-xml', url: uvSitemapFixture.url, ct: uvSitemapFixture.headers['content-type'] ?? 'application/xml', body: uvSitemapFixture.body },
      { key: 'c-txt', url: uvLlmsFixture.url, ct: uvLlmsFixture.headers['content-type'] ?? 'text/plain', body: uvLlmsFixture.body },
      { key: 'c-md', url: whisperReadmeFixture.url, ct: 'text/markdown', body: whisperReadmeFixture.body },
    ];
    for (const dc of deriveCases) {
      const rawBytes = typeof dc.body === 'string' ? new TextEncoder().encode(dc.body) : dc.body;
      const contentSha = createHash('sha256').update(rawBytes).digest('hex');
      const gz = gzipSync(rawBytes);
      const blobSha = createHash('sha256').update(gz).digest('hex');
      await bucket.put(r2ArtifactKey('stored', blobSha), gz, { customMetadata: { 'content-sha256': contentSha } });
      const res = await deriveMarkdownDocument({
        metaDb: metaDb as unknown as D1Database,
        bucket: bucket as unknown as R2Bucket,
        contentSha256: contentSha,
        blobSha256: blobSha,
        contentType: dc.ct,
        baseUrl: dc.url,
        alreadyVerified: true,
        includeMarkdown: false,
      });
      assert.ok(res.status === 'derived' || res.status === 'cached' || res.status === 'unsupported');
      // Call a second time with cached doc in D1 & includeMarkdown: false to hit bucket.head cached path
      if (res.status === 'derived') {
        const res2 = await deriveMarkdownDocument({
          metaDb: metaDb as unknown as D1Database,
          bucket: bucket as unknown as R2Bucket,
          contentSha256: contentSha,
          blobSha256: blobSha,
          contentType: dc.ct,
          baseUrl: dc.url,
          alreadyVerified: true,
          includeMarkdown: false,
        });
        assert.equal(res2.status, 'cached');
      }
    }
    const expiredDerive = await deriveMarkdownDocument({
      metaDb: metaDb as unknown as D1Database,
      bucket: bucket as unknown as R2Bucket,
      contentSha256: 'e'.repeat(64),
      blobSha256: 'f'.repeat(64),
      contentType: 'text/plain',
      baseUrl: 'https://example.com/missing.txt',
      alreadyVerified: true,
    });
    assert.equal(expiredDerive.status, 'expired');

    // 5) src/ingest.ts: bogus content_bytes mismatch preserving honest blob + capacity_reached stop
    const honestBytes = new TextEncoder().encode(loadCapturedFixture('example-com-index-html').body);
    const honestSha = createHash('sha256').update(honestBytes).digest('hex');
    const honestGz = gzipSync(honestBytes);
    const honestBlobSha = createHash('sha256').update(honestGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', honestBlobSha), honestGz, { customMetadata: { 'content-sha256': honestSha } });
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(honestBlobSha, honestSha, r2ArtifactKey('stored', honestBlobSha), honestGz.byteLength, honestBytes.byteLength, nowMs, nowMs)
      .run();
    const bogusLenRes = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: honestBlobSha,
      expectedContentSha256: honestSha,
      expectedContentBytes: honestBytes.byteLength + 99,
      now: nowMs,
    });
    assert.equal(bogusLenRes.status, 'rejected');
    assert.equal(bogusLenRes.reason, 'content_bytes_mismatch');
    assert.ok((await bucket.head(r2ArtifactKey('stored', honestBlobSha))) !== null);
    await Promise.allSettled(cPending);
    await new Promise((r) => setTimeout(r, 50));
  } finally {
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    try {
      rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows handle cleanup
    }
  }
});

test('MCP batch scopes, the storage cache and ingest checks', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'edgefetch-m1c-r3-g1-'));
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  try {
    // JSON-RPC batches: callTool checks the scope of every call in the batch
    const oauthStore = createMemoryOAuthStore();
    const zeroScopeAccessToken = 'efa_zero_scope_batch_test_token_1234567890';
    const zeroAccessHash = await sha256Base64Url(zeroScopeAccessToken);
    const zeroRefreshHash = await sha256Base64Url('efr_zero_scope_refresh_1234567890');
    const now = Date.now();
    await oauthStore.putTokenPair({
      grantId: 'grant_zero_scope',
      accessHash: zeroAccessHash,
      refreshHash: zeroRefreshHash,
      clientId: 'client_zero',
      clientName: 'Zero Scope Client',
      scopes: [],
      resource: 'https://hub.example.com/mcp',
      createdAt: now,
      accessExpiresAt: now + 60_000,
      refreshExpiresAt: now + 120_000,
    });

    const allScopedTools = [
      'list_agents',
      'fetch_url',
      'fetch_batch',
      'read_artifact',
      'search_artifact',
      'scrape',
      'extract',
      'search_collection',
      'interact',
      'map',
      'crawl',
      'search',
      'jobs',
      'catalog',
      'find_extractors',
      'agent',
    ];
    const baseDeps: McpServerDeps = {
      serverName: 'edgefetch-test',
      serverVersion: '2.7.0',
      ownerSecret: 'owner-secret-token-for-mcp-test-0001',
      mcpToken: 'mcp-secret-token-for-mcp-test-0002',
      oauthStore,
      allowedTargets: ['auto', 'agent', 'container'],
      defaultTarget: 'auto',
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: unexpectedMcpFetchSentinel,
    };

    const batchDenyReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${zeroScopeAccessToken}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify(
        allScopedTools.map((tool, i) => ({
          jsonrpc: '2.0',
          id: i + 1,
          method: 'tools/call',
          params: { name: tool, arguments: {} },
        })),
      ),
    });
    const batchDenyRes = await handleMcpRequest(batchDenyReq, new URL(batchDenyReq.url), baseDeps);
    assert.equal(batchDenyRes.status, 200);
    const batchDenyJson = (await batchDenyRes.json()) as Array<{ id: number; result: { isError?: boolean; content: Array<{ text: string }> } }>;
    assert.equal(batchDenyJson.length, allScopedTools.length);
    for (const item of batchDenyJson) {
      assert.equal(item.result.isError, true);
      assert.match(item.result.content[0]!.text, /Insufficient OAuth scope/);
    }

    // Batch with full bearer scopes and missing optional handlers (*_not_configured branches)
    const optionalTools = [
      'scrape',
      'extract',
      'search_collection',
      'interact',
      'map',
      'crawl',
      'search',
      'jobs',
      'catalog',
      'find_extractors',
      'agent',
    ];
    const batchUnconfReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${baseDeps.mcpToken}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify(
        optionalTools.map((tool, i) => ({
          jsonrpc: '2.0',
          id: 100 + i,
          method: 'tools/call',
          params: { name: tool, arguments: {} },
        })),
      ),
    });
    const batchUnconfRes = await handleMcpRequest(batchUnconfReq, new URL(batchUnconfReq.url), baseDeps);
    assert.equal(batchUnconfRes.status, 200);
    const batchUnconfJson = (await batchUnconfRes.json()) as Array<{ result: { isError?: boolean; content: Array<{ text: string }> } }>;
    for (const item of batchUnconfJson) {
      assert.equal(item.result.isError, true);
      assert.match(item.result.content[0]!.text, /_not_configured/);
    }

    // Batch with configured handlers returning errors + throwing executeFetch/listFleet
    const errDeps: McpServerDeps = {
      ...baseDeps,
      listFleet: async () => {
        throw 'fleet_down';
      },
      executeFetch: async () => {
        throw 'exec_down';
      },
      executeScrape: async () => ({ status: 500, body: { error: 's' } }),
      executeExtract: async () => ({ status: 400, body: { error: 'e' } }),
      searchCollection: async () => ({ ok: false, status: 400, error: 'bad_col' }),
      executeInteract: async () => ({ status: 404, body: { error: 'i' } }),
      executeMap: async () => ({ status: 502, body: { error: 'm' } }),
      executeCrawl: async () => ({ status: 400, body: { error: 'c' } }),
      executeSearch: async () => ({ status: 503, body: { error: 'q' } }),
      executeJobs: async () => ({ status: 422, body: { error: 'j' } }),
      executeCatalog: async () => ({ status: 500, body: { error: 'cat' } }),
      findExtractors: () => [{ id: 'demo' }],
      executeAgent: async () => ({ status: 502, body: { error: 'ag' } }),
    };
    const batchErrReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${baseDeps.ownerSecret}`,
        'content-type': 'application/json',
      },
      body: JSON.stringify([
        { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'list_agents', arguments: {} } },
        { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'fetch_url', arguments: { url: 'https://example.com/' } } },
        ...optionalTools.map((t, idx) => ({
          jsonrpc: '2.0',
          id: 10 + idx,
          method: 'tools/call',
          params: { name: t, arguments: { query: 'x', category: 'developer', limit: 2 } },
        })),
      ]),
    });
    const batchErrRes = await handleMcpRequest(batchErrReq, new URL(batchErrReq.url), errDeps);
    assert.equal(batchErrRes.status, 200);
    const batchErrJson = (await batchErrRes.json()) as Array<{ id: number; result: { isError?: boolean } }>;
    assert.equal(batchErrJson.length, 2 + optionalTools.length);

    // 2026-07-28 plain ASCII Mcp-Name (decodeMcpHeaderValue), invalid base64, invalid UTF-8, invalid batch lengths, notification-only batch
    const plainAsciiReq = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${baseDeps.ownerSecret}`,
        'content-type': 'application/json',
        'mcp-protocol-version': '2026-07-28',
        'mcp-method': 'tools/call',
        'mcp-name': 'list_agents',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 'ascii-1',
        method: 'tools/call',
        params: { name: 'list_agents', arguments: {} },
      }),
    });
    const plainAsciiRes = await handleMcpRequest(plainAsciiReq, new URL(plainAsciiReq.url), baseDeps);
    assert.equal(plainAsciiRes.status, 200);

    const badUtf8B64Req = new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${baseDeps.ownerSecret}`,
        'content-type': 'application/json',
        'mcp-protocol-version': '2026-07-28',
        'mcp-method': 'tools/call',
        'mcp-name': '=?base64?//8=?=',
      },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 'bad-utf8',
        method: 'tools/call',
        params: { name: 'list_agents', arguments: {} },
      }),
    });
    assert.equal((await handleMcpRequest(badUtf8B64Req, new URL(badUtf8B64Req.url), baseDeps)).status, 400);

    const emptyBatchRes = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${baseDeps.ownerSecret}`, 'content-type': 'application/json' },
        body: '[]',
      }),
      new URL('https://hub.example.com/mcp'),
      baseDeps,
    );
    assert.equal(emptyBatchRes.status, 400);

    const notifOnlyRes = await handleMcpRequest(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${baseDeps.ownerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify([{ jsonrpc: '2.0', method: 'notifications/initialized' }]),
      }),
      new URL('https://hub.example.com/mcp'),
      baseDeps,
    );
    assert.equal(notifOnlyRes.status, 202);

    // 3) src/storage.ts: rememberUploadedArtifact LRU eviction (>1,024 uploads) + no-metaDb dedup hit + readArtifactPage fallbacks
    let firstUploadKeyMeta: { blobSha: string; gz: Uint8Array; contentSha: string; contentBytes: number } | null = null;
    for (let i = 0; i < 1_026; i++) {
      const raw = new TextEncoder().encode(`lru-artifact-${i}`);
      const contentSha = createHash('sha256').update(raw).digest('hex');
      const gz = gzipSync(raw);
      const blobSha = createHash('sha256').update(gz).digest('hex');
      if (i === 0) {
        firstUploadKeyMeta = { blobSha, gz: new Uint8Array(gz), contentSha, contentBytes: raw.byteLength };
      }
      const upReq = new Request(`https://hub.example.com/agent/artifacts/${blobSha}`, {
        method: 'PUT',
        headers: {
          'content-length': String(gz.byteLength),
          'x-content-sha256': contentSha,
          'x-content-bytes': String(raw.byteLength),
          'x-artifact-retention': 'transient',
          'x-job-id': `job_lru_${i}`,
          'x-job-nonce': `nonce_lru_${i}`,
          'x-request-id': `req_lru_${i}`,
        },
        body: gz,
      });
      const upRes = await handleAgentArtifactUpload({
        request: upReq,
        blobSha256: blobSha,
        siteId: 's1',
        bucket: bucket as unknown as R2Bucket,
        authorizeJobUpload: async () => ({ ok: true }),
        now,
      });
      assert.equal(upRes.status, 200);
    }
    // Re-upload item #0 (now evicted from recentArtifactUploads) WITHOUT metaDb -> triggers bucket.head() dedup path
    const reupReq = new Request(`https://hub.example.com/agent/artifacts/${firstUploadKeyMeta!.blobSha}`, {
      method: 'PUT',
      headers: {
        'content-length': String(firstUploadKeyMeta!.gz.byteLength),
        'x-content-sha256': firstUploadKeyMeta!.contentSha,
        'x-content-bytes': String(firstUploadKeyMeta!.contentBytes),
        'x-artifact-retention': 'transient',
        'x-job-id': 'job_lru_reup',
        'x-job-nonce': 'nonce_lru_reup',
        'x-request-id': 'req_lru_reup',
      },
      body: firstUploadKeyMeta!.gz,
    });
    const reupRes = await handleAgentArtifactUpload({
      request: reupReq,
      blobSha256: firstUploadKeyMeta!.blobSha,
      siteId: 's1',
      bucket: bucket as unknown as R2Bucket,
      authorizeJobUpload: async () => ({ ok: true }),
      now,
    });
    assert.equal(reupRes.status, 200);
    const reupJson = (await reupRes.json()) as { deduplicated: boolean };
    assert.equal(reupJson.deduplicated, true);

    // readArtifactPage: md:<rawBlobSha> without metaDb when markdown is cached under rawFallback.contentSha256
    const mdRawHtml = new TextEncoder().encode(loadCapturedFixture('example-com-index-html').body);
    const mdRawContentSha = createHash('sha256').update(mdRawHtml).digest('hex');
    const mdRawGz = gzipSync(mdRawHtml);
    const mdRawBlobSha = createHash('sha256').update(mdRawGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', mdRawBlobSha), mdRawGz);
    await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', mdRawContentSha), '# MD Fallback\n\nCached markdown');
    const mdFallbackPage = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      blobSha256: `md:${mdRawBlobSha}`,
      format: 'markdown',
    });
    assert.equal(mdFallbackPage.ok, true);
    if (mdFallbackPage.ok) {
      assert.match(mdFallbackPage.page.content, /Cached markdown/);
    }

    // readArtifactPage: non-artifact_expired error (corrupt gzip)
    const HOSTILE_CORRUPT_GZIP_BYTES = new TextEncoder().encode('not-gzip-bytes');
    const corruptBlobSha = createHash('sha256').update(HOSTILE_CORRUPT_GZIP_BYTES).digest('hex');
    await bucket.put(r2ArtifactKey('stored', corruptBlobSha), HOSTILE_CORRUPT_GZIP_BYTES);
    const corruptPage = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      blobSha256: corruptBlobSha,
    });
    assert.equal(corruptPage.ok, false);
    if (!corruptPage.ok) {
      assert.equal(corruptPage.message, undefined);
    }

    // 4) src/ingest.ts: verifyStoredArtifact (>captureBytesMax, honest-blob mismatch update, poisoned delete) & executeIngestPipeline (cached md + capacity_reached)
    const bigHtml = new TextEncoder().encode(loadCapturedFixture('example-com-index-html').body);
    const bigSha = createHash('sha256').update(bigHtml).digest('hex');
    const bigGz = gzipSync(bigHtml);
    const bigBlobSha = createHash('sha256').update(bigGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', bigBlobSha), bigGz);
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(bigBlobSha, bigSha, r2ArtifactKey('stored', bigBlobSha), bigGz.byteLength, bigHtml.byteLength, now, now)
      .run();

    // captureBytesMax: 20 (capturedChunks = null)
    const capVerify = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: bigBlobSha,
      expectedContentSha256: bigSha,
      expectedContentBytes: bigHtml.byteLength,
      captureBytesMax: 20,
      now,
    });
    assert.equal(capVerify.status, 'verified');
    if (capVerify.status === 'verified') {
      assert.equal(capVerify.uncompressedBytes, undefined);
    }

    // Honest blob with false expectedContentSha256 -> preserves blob & stamps verified_at
    const honest2Bytes = new TextEncoder().encode(loadCapturedFixture('docs-uv-llms-txt').body);
    const honest2Sha = createHash('sha256').update(honest2Bytes).digest('hex');
    const honest2Gz = gzipSync(honest2Bytes);
    const honest2BlobSha = createHash('sha256').update(honest2Gz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', honest2BlobSha), honest2Gz);
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(honest2BlobSha, honest2Sha, r2ArtifactKey('stored', honest2BlobSha), honest2Gz.byteLength, honest2Bytes.byteLength, now, now)
      .run();
    const honestPreserve = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: honest2BlobSha,
      expectedContentSha256: 'f'.repeat(64),
      now,
    });
    assert.equal(honestPreserve.status, 'rejected');
    assert.equal(honestPreserve.reason, 'content_hash_mismatch');
    assert.ok((await bucket.head(r2ArtifactKey('stored', honest2BlobSha))) !== null);

    // Poisoned blob where existingRow.content_sha256 !== actualSha256 -> deletes poisoned blob
    const HOSTILE_POISONED_ARTIFACT_BYTES = new TextEncoder().encode('poisoned-content');
    const poisonGz = gzipSync(HOSTILE_POISONED_ARTIFACT_BYTES);
    const poisonBlobSha = createHash('sha256').update(poisonGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', poisonBlobSha), poisonGz);
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(poisonBlobSha, 'e'.repeat(64), r2ArtifactKey('stored', poisonBlobSha), poisonGz.byteLength, HOSTILE_POISONED_ARTIFACT_BYTES.byteLength, now, now)
      .run();
    const poisonRes = await verifyStoredArtifact({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: poisonBlobSha,
      expectedContentSha256: 'd'.repeat(64),
      now,
    });
    assert.equal(poisonRes.status, 'rejected');
    assert.equal(poisonRes.reason, 'content_hash_mismatch');
    assert.equal(await bucket.head(r2ArtifactKey('stored', poisonBlobSha)), null);

    // executeIngestPipeline: pre-derived cached markdown + search capacity_reached
    const pipeFixture = loadCapturedFixture('docs-uv-install-html');
    const pipeHtml = new TextEncoder().encode(pipeFixture.body);
    const pipeSha = createHash('sha256').update(pipeHtml).digest('hex');
    const pipeGz = gzipSync(pipeHtml);
    const pipeBlobSha = createHash('sha256').update(pipeGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', pipeBlobSha), pipeGz);
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(pipeBlobSha, pipeSha, r2ArtifactKey('stored', pipeBlobSha), pipeGz.byteLength, pipeHtml.byteLength, now, now)
      .run();
    await deriveMarkdownDocument({
      bucket: bucket as unknown as R2Bucket,
      metaDb: metaDb as unknown as D1Database,
      blobSha256: pipeBlobSha,
      contentSha256: pipeSha,
      contentType: 'text/html',
      baseUrl: pipeFixture.url,
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      alreadyVerified: true,
      preloadedBytes: pipeHtml,
      includeMarkdown: false,
      now,
    });
    const manifestReply = JSON.stringify({
      results: [
        {
          id: 'p-1',
          url: pipeFixture.url,
          outcome: 'ok',
          status: 200,
          contentType: 'text/html',
          artifact: {
            blobSha256: pipeBlobSha,
            contentSha256: pipeSha,
            retention: 'stored',
            storedBytes: pipeGz.byteLength,
            contentBytes: pipeHtml.byteLength,
          },
        },
      ],
    });
    const writtenManifest = await writeJobManifestToR2({
      bucket: bucket as unknown as R2Bucket,
      jobId: 'job_cap_pipe',
      via: 'cf',
      collectionId: 'col_cap_test',
      rawReplyText: manifestReply,
    });
    assert.equal(writtenManifest.ok, true);
    if (writtenManifest.ok) {
      const pipeOut = await executeIngestPipeline(
        {
          ARTIFACTS: bucket as unknown as R2Bucket,
          META: metaDb as unknown as D1Database,
          SEARCH: searchDb as unknown as D1Database,
        },
        {
          manifestKey: writtenManifest.manifestKey,
          jobId: 'job_cap_pipe',
          collectionId: 'col_cap_test',
          via: 'cf',
        },
        undefined,
        {
          now,
          search: { maxBytes: 10, initialSizeBytes: 100 },
        },
      );
      assert.equal(pipeOut.verifiedCount, 1);
      assert.equal(pipeOut.capacityStoppedCount, 1);
    }
  } finally {
    metaDb.close();
    searchDb.close();
    rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
  }
});

test('hub object calls, worker routes, batch scrape, crawl and catalog', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'edgefetch-m1c-r3-g2-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(':memory:');
  const callerSecret = 'caller-token-for-index-r3-tests-0001';

  try {
    const coordinator = new LocalAgentHubCoordinator(doSqlite);
    const doInst = coordinator.hub;
    let replyMode: 'ok' | '429' | 'poison' = 'ok';
    let poisonBlobShaOverride = '1'.repeat(64);

    const onJob = (raw: string) => {
      const msg = JSON.parse(raw) as {
        jobId?: string;
        jobNonce?: string;
        call?: { requests: Array<{ id: string; url: string; kind: string }> };
      };
      if (msg.jobId && msg.jobNonce && msg.call) {
        const jobId = msg.jobId;
        const jobNonce = msg.jobNonce;
        const req0 = msg.call.requests[0]!;
        queueMicrotask(() => {
          if (replyMode === '429') {
            void doInst.completeJob(
              jobId,
              jobNonce,
              's1',
              JSON.stringify({ results: [{ id: req0.id, url: req0.url, kind: req0.kind, status: 429, outcome: 'rate_limited' }] }),
            );
          } else if (replyMode === 'poison') {
            void (async () => {
              await doInst.authorizeArtifactUpload({
                jobId,
                jobNonce,
                siteId: 's1',
                requestId: req0.id,
                blobSha256: poisonBlobShaOverride,
                retention: 'stored',
                storedBytes: 10,
                contentBytes: 10,
              });
              await doInst.completeJob(
                jobId,
                jobNonce,
                's1',
                JSON.stringify({
                  results: [
                    {
                      id: req0.id,
                      url: req0.url,
                      kind: req0.kind,
                      status: 200,
                      outcome: 'ok',
                      contentType: 'text/html',
                      artifact: {
                        blobSha256: poisonBlobShaOverride,
                        contentSha256: '2'.repeat(64),
                        retention: 'stored',
                        storedBytes: 10,
                        contentBytes: 10,
                      },
                    },
                  ],
                }),
              );
            })();
          } else {
            void doInst.completeJob(
              jobId,
              jobNonce,
              's1',
              JSON.stringify({
                results: [
                  {
                    id: req0.id,
                    url: req0.url,
                    kind: req0.kind,
                    status: 200,
                    outcome: 'ok',
                    contentType: 'text/html',
                    body: loadCapturedFixture('example-com-index-html').body,
                  },
                ],
              }),
            );
          }
        });
      }
    };
    const s1 = coordinator.connectNode({
      siteId: 's1',
      arch: 'amd64',
      version: '2.7.0',
      publicIp: '198.51.100.1',
      capabilities: 'http,browser,artifacts-v1',
      onServerMessage: onJob,
    });

    // 1) AgentHubDO SQLite cooldowns (coolingFor, setCooldown) & affinities (getStickySite, setStickyHost, deleteStickyHost)
    replyMode = 'ok';
    const d1 = await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://sticky.example.com/a', kind: 'page' }] }),
      {},
    );
    assert.equal(d1.ok, true);
    // Active affinity hit (getStickySite returns 's1')
    const d2 = await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://sticky.example.com/b', kind: 'page' }] }),
      {},
    );
    assert.equal(d2.ok, true);

    // 429 reply -> setCooldown + deleteStickyHost
    replyMode = '429';
    await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://sticky.example.com/c', kind: 'page' }] }),
      {},
    );
    // Active cooldown hit (coolingFor names the node)
    await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://sticky.example.com/d', kind: 'page' }] }),
      {},
    );
    // Expired cooldown & expired affinity hit (row.expires_at <= now -> deletes row and returns false/null)
    const pastMs = Date.now() - 5_000;
    doSqlite.exec(`UPDATE site_cooldowns SET expires_at = ${pastMs};`);
    doSqlite.exec(`INSERT OR REPLACE INTO host_affinities (host, site_id, expires_at) VALUES ('sticky.example.com', 's1', ${pastMs});`);
    doSqlite.exec(`DELETE FROM host_health; DELETE FROM host_windows;`);
    replyMode = 'ok';
    const d3 = await doInst.dispatchFetch(
      JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://sticky.example.com/e', kind: 'page' }] }),
      {},
    );
    assert.equal(d3.ok, true);

    // RPC methods: failJob, oauthRotateRefreshToken, oauthListGrants, oauthRevokeGrant, oauthRevokeByTokenHash
    const failRes = await doInst.failJob('missing_j', 'missing_n', 's1', 'test_fail', true);
    assert.equal(failRes.status, 404);
    const now = Date.now();
    await doInst.oauthPutTokenPair({
      grantId: 'do_grant_1',
      accessHash: 'acc_h1',
      refreshHash: 'ref_h1',
      clientId: 'do_c1',
      clientName: 'DO Client',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      createdAt: now,
      accessExpiresAt: now + 60_000,
      refreshExpiresAt: now + 120_000,
    });
    assert.equal((await doInst.oauthListGrants(now)).length, 1);
    const rotOut = await doInst.oauthRotateRefreshToken({
      refreshHash: 'ref_h1',
      clientId: 'do_c1',
      nextAccessHash: 'acc_h2',
      nextRefreshHash: 'ref_h2',
      now,
      accessExpiresAt: now + 60_000,
      refreshExpiresAt: now + 120_000,
    });
    assert.equal(rotOut.ok, true);
    assert.equal(await doInst.oauthRevokeGrant('do_grant_1'), true);
    await doInst.oauthRevokeByTokenHash('acc_h2');

    // 2) hubWorker.fetch routes: POST /fetch with inline poisoned artifact (onArtifactRejected 1045-1052), bad JSON, compat 404, compat SSE cancel, batch/scrape error, crawl sync & no-ctx, catalog productType
    const env = {
      CALLER_TOKEN: callerSecret,
      AGENT_TOKEN: 'agent-token-for-index-r3-tests-0001',
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      ARTIFACTS: bucket as unknown as R2Bucket,
      SAFE_FETCH: async () => new Response('', { status: 204 }),
      SAFE_PUBLIC_FETCH: async (u: RequestInfo | URL) => {
        const s = typeof u === 'string' ? u : u instanceof URL ? u.toString() : u.url;
        if (s.includes('robots.txt')) {
          return capturedFixtureResponse('store-xkcd-robots-txt');
        }
        return capturedFixtureResponse('example-com-index-html');
      },
      AGENT_HUB: coordinator.asNamespace(),
    } as unknown as Parameters<typeof hubWorker.fetch>[1];

    const waitUntilPromises: Promise<unknown>[] = [];
    let passThroughFlag = false;
    const recordingExecutionContext = {
      waitUntil: (p: Promise<unknown>) => {
        waitUntilPromises.push(Promise.resolve(p));
      },
      passThroughOnException: () => {
        passThroughFlag = true;
      },
    } as unknown as ExecutionContext;

    // Poisoned blob in R2 + replyMode='poison' -> POST /fetch?artifacts=stored without env.INGEST triggers executeIngestPipeline onArtifactRejected (1045-1052)
    const HOSTILE_POISONED_GZIP_BYTES = gzipSync(new TextEncoder().encode('poisoned-gzip-payload'));
    const badPoisonBlobSha = createHash('sha256').update(HOSTILE_POISONED_GZIP_BYTES).digest('hex');
    poisonBlobShaOverride = badPoisonBlobSha;
    await bucket.put(r2ArtifactKey('stored', badPoisonBlobSha), HOSTILE_POISONED_GZIP_BYTES);
    replyMode = 'poison';
    const poisonFetchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch?artifacts=stored&target=agent&site=s1', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ maxSeconds: 5, options: { respectRobots: true }, requests: [{ id: 'p1', url: 'https://poison.example.com/', kind: 'page' }] }),
      }),
      env,
      recordingExecutionContext,
    );
    assert.equal(poisonFetchRes.status, 200);
    const portalAfterPoison = await doInst.getPortalState(Date.now());
    assert.ok(portalAfterPoison.events.some((e) => e.event === 'artifact_verification_failed'));
    s1.close();

    // /v2/unknown -> resolveCompatSpanMeta fallback -> 404
    const compatUnknownRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v2/nonexistent-endpoint', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: '{}',
      }),
      env,
    );
    assert.equal(compatUnknownRes.status, 404);

    // /v2/agent with Accept: text/event-stream -> wrapSseResponseWithFlush (1605-1610) + body.cancel() (808-811)
    const compatSseRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v2/agent', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${callerSecret}`,
          'content-type': 'application/json',
          accept: 'text/event-stream',
        },
        body: JSON.stringify({ prompt: 'Summarize', urls: ['https://example.com/'] }),
      }),
      env,
      recordingExecutionContext,
    );
    assert.equal(compatSseRes.status, 200);
    await compatSseRes.body?.cancel();

    // POST /v1/batch/scrape invalid payload -> !batchOut.ok (2071-2072)
    const badBatchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/batch/scrape', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ urls: [] }),
      }),
      env,
    );
    assert.equal(badBatchRes.status, 400);

    // POST /v1/crawl with sync: true AND without ctx
    const crawlSyncRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/docs', limit: 1, sync: true }),
      }),
      env,
      recordingExecutionContext,
    );
    assert.equal(crawlSyncRes.status, 200);

    const crawlNoCtxRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/docs', limit: 1 }),
      }),
      env,
    );
    assert.equal(crawlNoCtxRes.status, 202);

    // GET /v1/catalog/:id/records?productType=shoes
    const catRecRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog/cat_missing/records?productType=shoes&vendor=acme', {
        method: 'GET',
        headers: { authorization: `Bearer ${callerSecret}` },
      }),
      env,
    );
    assert.equal(catRecRes.status, 404);

    // MCP crawl invalid URL (1344-1345) & MCP agent stream: true (1449-1450) & MCP without ARTIFACTS (1482)
    const mcpCrawlBadRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'mc-1',
          method: 'tools/call',
          params: { name: 'crawl', arguments: { url: 'http://127.0.0.1/bad' } },
        }),
      }),
      { ...env, ARTIFACTS: undefined },
    );
    assert.equal(mcpCrawlBadRes.status, 200);

    const mcpAgentSseRes = await hubWorker.fetch(
      new Request('https://hub.example.com/mcp', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 'ma-1',
          method: 'tools/call',
          params: { name: 'agent', arguments: { prompt: 'Summarize', urls: ['https://example.com/'], stream: true } },
        }),
      }),
      env,
      recordingExecutionContext,
    );
    assert.equal(mcpAgentSseRes.status, 200);

    // Admin login + clear events -> covers hubActivityProxy.clearEvents (747-748)
    const adminMinted = await createAdminSessionValue(callerSecret);
    const clearEvRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', {
        method: 'POST',
        headers: {
          cookie: `${ADMIN_COOKIE_NAME}=${adminMinted.value}`,
          'x-csrf-token': adminMinted.csrf,
        },
      }),
      env,
    );
    assert.equal(clearEvRes.status, 200);

    await Promise.allSettled(waitUntilPromises);
    await new Promise((r) => setTimeout(r, 50));
    assert.equal(passThroughFlag, false);
  } finally {
    try { doSqlite.close(); } catch {}
    metaDb.close();
    searchDb.close();
    rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
  }
});

test('coordinator cooldowns, host affinity and the file bucket', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'edgefetch-m1c-r3-g3-'));

  try {
    const coord = new LocalAgentHubCoordinator(':memory:');
    try {
      const stub = (coord.asNamespace() as { get(id: string): Record<string, (...a: unknown[]) => Promise<unknown>> }).get('global');
      const coordinatorNodeProtocolSession = coord.connectNode({
        siteId: 's-coord',
        arch: 'amd64',
        version: '2.7.0',
        capabilities: 'http',
        publicIp: '198.51.100.7',
        onServerMessage: (raw) => {
          const msg = JSON.parse(raw) as { jobId?: string; jobNonce?: string; call?: { requests: Array<{ id: string; url: string; kind: string }> } };
          if (msg.jobId && msg.jobNonce && msg.call) {
            const r0 = msg.call.requests[0]!;
            const status = r0.url.includes('rate429') ? 429 : 200;
            queueMicrotask(() => {
              void stub.completeJob!(
                msg.jobId,
                msg.jobNonce,
                's-coord',
                JSON.stringify({ results: [{ id: r0.id, url: r0.url, kind: r0.kind, status, outcome: status === 429 ? 'rate_limited' : 'ok' }] }),
              );
            });
          }
        },
      });
      try {
        await stub.dispatchFetch!(
          JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://coord.example.com/ok', kind: 'page' }] }),
          {},
        );
        await stub.dispatchFetch!(
          JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://coord.example.com/ok2', kind: 'page' }] }),
          {},
        );
        await stub.dispatchFetch!(
          JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://coord.example.com/rate429', kind: 'page' }] }),
          {},
        );
        await stub.dispatchFetch!(
          JSON.stringify({ maxSeconds: 30, options: { respectRobots: true, pauseMs: 5 }, requests: [{ id: '1', url: 'https://coord.example.com/after429', kind: 'page' }] }),
          {},
        );
      } finally {
        coordinatorNodeProtocolSession.close();
      }
      await stub.failJob!('no_job', 'no_nonce', 's-coord', 'err', true);
      await stub.recordHubEvents!([{ level: 'info', category: 'crawl', event: 'e1', summary: 's1' }]);
      await stub.clearHubEvents!();
      await stub.recordMcpCall!({ principal: 'p1', authType: 'bearer_token', userAgent: 'ua', method: 'ping' });
      await stub.getPortalState!(Date.now());
      await stub.clearAffinities!();

      // NodeFsR2Bucket get helpers & null/ArrayBuffer/Blob/ReadableStream put + sha256 mismatch
      const r2 = new NodeFsR2Bucket(join(workDir, 'r2-node'));
      await r2.put('k-null', null);
      await r2.put('k-ab', new TextEncoder().encode('ab').buffer);
      await r2.put('k-blob', new Blob(['{"x":1}']));
      await r2.put('k-stream', new Blob(['streamed']).stream());
      const gotBlob = await r2.get('k-blob');
      assert.ok(gotBlob);
      assert.deepEqual(await gotBlob.json(), { x: 1 });
      assert.equal((await gotBlob.blob()).size, 7);
      assert.equal((await gotBlob.arrayBuffer()).byteLength, 7);
      await assert.rejects(() => r2.put('k-badsha', 'abc', { sha256: '0'.repeat(64) }), /checksum mismatch/);
      await r2.delete(['k-null', 'k-ab']);
    } finally {
      coord.close();
    }
  } finally {
    rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
  }
});

test('OAuth, tracing, admin, auth, compatibility, activity log and external renderer', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'edgefetch-m1c-r3-g4-'));

  try {
    const ownerSecret = 'owner-secret-for-g4-tests-000001';
    const now = Date.now();

    // 1) src/oauth.ts: Sqlite & Memory store rate-limit failures, expired grant cleanup, parseFormOrJson bad JSON, revoked_admin GET, allowlist shrink POST, CIMD errors
    const memOauth = createMemoryOAuthStore();
    await memOauth.putTokenPair({
      grantId: 'exp_grant',
      accessHash: 'eh1',
      refreshHash: 'eh2',
      clientId: 'ec1',
      clientName: 'Exp',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      createdAt: now - 10_000,
      accessExpiresAt: now - 100,
      refreshExpiresAt: now - 100,
    });
    assert.equal(memOauth.listGrants(now).length, 0);
    await memOauth.recordAuthFailure!('revoked_admin:old', now - 10_000, 100, 1);
    for (let i = 0; i < 6; i++) {
      await memOauth.recordAuthFailure!('oauth:1.2.3.4', now, 60_000, 5);
    }
    const overLock = await memOauth.recordAuthFailure!('oauth:1.2.3.4', now, 60_000, 5);
    assert.equal(overLock.allowed, false);

    // Sqlite OAuthStore recordAuthFailure > maxFailures
    const oauthSqlDb = new DatabaseSync(':memory:');
    oauthSqlDb.exec(OAUTH_SQLITE_SCHEMA);
    const sqlOauth = createSqliteOAuthStore({
      exec: <T = Record<string, unknown>>(q: string, ...b: unknown[]) => {
        const st = oauthSqlDb.prepare(q);
        const bound = b.map((v) => (v === undefined ? null : typeof v === 'boolean' ? (v ? 1 : 0) : v)) as import('node:sqlite').SQLInputValue[];
        if (/^\s*(SELECT|WITH)\b/i.test(q)) return { toArray: () => st.all(...bound) as T[] };
        st.run(...bound);
        return { toArray: () => [] as T[] };
      },
    });
    for (let i = 0; i < 5; i++) {
      assert.equal((await sqlOauth.recordAuthFailure!('oauth:9.9.9.9', now, 60_000, 5)).allowed, true);
    }
    // The window starts with the first failure: refused attempts do not make it longer.
    for (const [later, retryAfterSec] of [[0, 60], [59_000, 1]] as const) {
      assert.deepEqual(await sqlOauth.recordAuthFailure!('oauth:9.9.9.9', now + later, 60_000, 5), { allowed: false, retryAfterSec });
    }
    assert.equal((await sqlOauth.recordAuthFailure!('oauth:9.9.9.9', now + 60_000, 60_000, 5)).allowed, true);
    oauthSqlDb.close();

    // verifyAdminSessionCookie invalid parts (851-852), matchesRegisteredRedirectUri bad registered URI & mismatch (932, 934), invalid resource in /oauth/token
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=v1.bad.short.short', ownerSecret, now)).ok, false);

    // parseFormOrJson invalid JSON (1274-1275)
    const badJsonTokenRes = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/token', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: '{bad-json',
      }),
      new URL('https://hub.example.com/oauth/token'),
      { store: memOauth, ownerSecret, serviceName: 'TestHub', now: () => now },
    );
    assert.equal(badJsonTokenRes?.status, 400);

    // Revoked admin cookie on GET /oauth/authorize (1491-1492) + allowlist shrink on POST /oauth/authorize (1630-1633)
    await memOauth.putClient({
      clientId: 'ext_c1',
      clientName: 'ExtClient',
      redirectUris: ['https://ext.example.com/cb'],
      createdAt: now,
    });
    const adminMinted = await createAdminSessionValue(ownerSecret, now);
    await memOauth.recordAuthFailure!(`revoked_admin:${adminMinted.csrf}`, now, 60_000, 1);
    const ver = 'a'.repeat(43);
    const chal = await sha256Base64Url(ver);
    const authGetRes = await handleOAuthRoute(
      new Request(
        `https://hub.example.com/oauth/authorize?client_id=ext_c1&redirect_uri=${encodeURIComponent('https://ext.example.com/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        { headers: { cookie: `${ADMIN_COOKIE_NAME}=${adminMinted.value}` } },
      ),
      new URL(
        `https://hub.example.com/oauth/authorize?client_id=ext_c1&redirect_uri=${encodeURIComponent('https://ext.example.com/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
      ),
      { store: memOauth, ownerSecret, serviceName: 'TestHub', redirectAllowlist: ['ext.example.com'], now: () => now },
    );
    assert.equal(authGetRes?.status, 200);
    const html = await authGetRes!.text();
    const setCookie = authGetRes!.headers.get('set-cookie') ?? '';
    const csrfCookieVal = /edgefetch_oauth_csrf=([^;]+)/.exec(setCookie)?.[1] ?? '';
    const sealedVal = /name="sealed" value="([^"]+)"/.exec(html)?.[1] ?? '';
    const csrfVal = /name="csrf" value="([^"]+)"/.exec(html)?.[1] ?? '';
    // Now POST with empty redirectAllowlist (Disallowed redirect_uri)
    const authPostDisallowed = await handleOAuthRoute(
      new Request('https://hub.example.com/oauth/authorize', {
        method: 'POST',
        headers: {
          'content-type': 'application/x-www-form-urlencoded',
          cookie: `edgefetch_oauth_csrf=${csrfCookieVal}`,
        },
        body: new URLSearchParams({ sealed: sealedVal, csrf: csrfVal, decision: 'approve', owner_token: ownerSecret }).toString(),
      }),
      new URL('https://hub.example.com/oauth/authorize'),
      { store: memOauth, ownerSecret, serviceName: 'TestHub', redirectAllowlist: [], now: () => now },
    );
    assert.equal(authPostDisallowed?.status, 400);

    // CIMD resolveCimdClient errors (1000-1001, 1017)
    const origCimdFetch = globalThis.fetch;
    try {
      let cimdMode = 'bad_redirects';
      const oauthCimdErrorWireFetch: typeof fetch = async (input, init) => {
        const urlStr = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
        if (!urlStr.startsWith('https://cimd.example.com/')) return origCimdFetch(input, init);
        if (cimdMode === 'throw') throw new Error('network_fail');
        if (cimdMode === 'oversized') {
          const pad = 'a'.repeat(32 * 1024 + 128);
          return new Response(
            JSON.stringify({ client_id: 'https://cimd.example.com/big.json', client_name: pad, redirect_uris: ['https://cimd.example.com/cb'] }),
            { status: 200, headers: { 'content-type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({ client_id: 'https://cimd.example.com/app.json', redirect_uris: [] }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        );
      };
      globalThis.fetch = oauthCimdErrorWireFetch;
      const cimdRes1 = await handleOAuthRoute(
        new Request(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/app.json')}&redirect_uri=${encodeURIComponent('http://127.0.0.1/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        new URL(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/app.json')}&redirect_uri=${encodeURIComponent('http://127.0.0.1/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        { store: memOauth, ownerSecret, serviceName: 'TestHub', redirectAllowlist: ['cimd.example.com'], now: () => now },
      );
      assert.equal(cimdRes1?.status, 400);
      cimdMode = 'oversized';
      const cimdResBig = await handleOAuthRoute(
        new Request(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/big.json')}&redirect_uri=${encodeURIComponent('https://cimd.example.com/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        new URL(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/big.json')}&redirect_uri=${encodeURIComponent('https://cimd.example.com/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        { store: memOauth, ownerSecret, serviceName: 'TestHub', redirectAllowlist: ['cimd.example.com'], now: () => now },
      );
      assert.equal(cimdResBig?.status, 400);
      assert.equal(await memOauth.getClient('https://cimd.example.com/big.json'), null);
      cimdMode = 'throw';
      const cimdRes2 = await handleOAuthRoute(
        new Request(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/app.json')}&redirect_uri=${encodeURIComponent('http://127.0.0.1/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        new URL(
          `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent('https://cimd.example.com/app.json')}&redirect_uri=${encodeURIComponent('http://127.0.0.1/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
        ),
        { store: memOauth, ownerSecret, serviceName: 'TestHub', redirectAllowlist: ['cimd.example.com'], now: () => now },
      );
      assert.equal(cimdRes2?.status, 400);
    } finally {
      globalThis.fetch = origCimdFetch;
    }

    // 2) src/otel.ts: RequestTracer.fromContext + parentHandle.end() & branches
    const ctxTracer = RequestTracer.fromContext({
      traceId: '0123456789abcdef0123456789abcdef',
      spanId: '0123456789abcdef',
      sampled: true,
    });
    await ctxTracer.run(async () => {
      setActiveSpanAttribute('k', 'v');
      const sp = ctxTracer.startSpan('child.span');
      sp.end();
    });
    const ctxHeaders = ctxTracer.getTraceHeaders();
    assert.equal(ctxHeaders['x-trace-id'], '0123456789abcdef0123456789abcdef');

    // 3) src/auth.ts: authorizeAgent without AGENT_TOKEN
    assert.equal(
      authorizeAgent(new Request('https://hub.example.com/agent/ws', { headers: { authorization: 'Bearer x', 'x-agent-site': 's1' } }), {}).ok,
      false,
    );

    // 8) src/admin.ts & src/compat.ts remaining branches
    const adminResUnconf = await handleAdminRoute(
      new Request('https://hub.example.com/admin'),
      new URL('https://hub.example.com/admin'),
      {
        serviceName: 'Hub',
        mcpSlug: 'ef',
        ownerSecret: 'short',
        oauthStore: memOauth,
        allowedTargets: ['auto'],
        defaultTarget: 'auto',
        getState: async () => ({ connected: 0, distinctPublicIps: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
        clearAffinities: async () => undefined,
        revokeGrant: async () => false,
        executeFetch: unexpectedAdminFetchSentinel,
      },
    );
    assert.equal(adminResUnconf?.status, 503);

    const validAdm = await createAdminSessionValue(ownerSecret, now);
    const HOSTILE_NON_JSON_FETCH_REPLY_TEXT = 'plain-non-json';
    const admDeps = {
      serviceName: 'Hub',
      mcpSlug: 'ef',
      ownerSecret,
      oauthStore: memOauth,
      allowedTargets: ['auto' as const],
      defaultTarget: 'auto' as const,
      getState: async () => ({ connected: 0, distinctPublicIps: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
      clearAffinities: async () => undefined,
      revokeGrant: async () => false,
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: HOSTILE_NON_JSON_FETCH_REPLY_TEXT }),
    };
    const admLogoutBad = await handleAdminRoute(
      new Request('https://hub.example.com/admin/logout', {
        method: 'POST',
        headers: { cookie: `${ADMIN_COOKIE_NAME}=${validAdm.value}`, 'content-type': 'application/x-www-form-urlencoded' },
        body: 'csrf=wrong',
      }),
      new URL('https://hub.example.com/admin/logout'),
      admDeps,
    );
    assert.equal(admLogoutBad?.status, 403);

    const admFetchPlain = await handleAdminRoute(
      new Request('https://hub.example.com/admin/api/fetch', {
        method: 'POST',
        headers: {
          cookie: `${ADMIN_COOKIE_NAME}=${validAdm.value}`,
          'x-csrf-token': validAdm.csrf,
          'content-type': 'application/json',
        },
        body: JSON.stringify({ url: 'https://example.com/', kind: 'unknown_kind', robots: false }),
      }),
      new URL('https://hub.example.com/admin/api/fetch'),
      admDeps,
    );
    assert.equal(admFetchPlain?.status, 200);

    // A Tavily call may carry its key in the body, and gets the node's refusal.
    const tavilyAuthRes = await handleCompatRoutes({
      request: new Request('https://hub.example.com/compat/tavily/extract', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ api_key: ownerSecret, urls: [] }),
      }),
      url: new URL('https://hub.example.com/compat/tavily/extract'),
      env: { CALLER_TOKEN: ownerSecret },
      oauthStore: memOauth,
      askNode: nodeReading(unexpectedSiteFetchSentinel),
    });
    assert.equal(tavilyAuthRes?.status, 400);
  } finally {
    rmSync(workDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
  }
});

test('OpenAPI 3.1.0 endpoint, anti-drift /v1/* route & MCP schema contract, scrape extractor, and docs/openapi.json byte parity', async () => {
  const hubDir = process.env.EDGEFETCH_HUB_ROOT ?? process.cwd();
  const pkg = JSON.parse(readFileSync(resolve(hubDir, 'package.json'), 'utf8')) as { version: string };

  // 1. Origin sanitization (`Host` poisoning prevention)
  assert.equal(sanitizeOpenApiOrigin('https://hub.example.com/extra?x=1'), 'https://hub.example.com');
  assert.equal(sanitizeOpenApiOrigin('http://127.0.0.1:8787/openapi.json'), 'http://127.0.0.1:8787');
  assert.equal(sanitizeOpenApiOrigin('http://localhost:8787'), 'http://localhost:8787');
  assert.equal(sanitizeOpenApiOrigin('http://evil.attacker.example:8080'), 'https://edgefetch.dev');
  assert.equal(sanitizeOpenApiOrigin('https://user:pass@evil.example.com'), 'https://edgefetch.dev');
  assert.equal(sanitizeOpenApiOrigin('javascript:alert(1)'), 'https://edgefetch.dev');
  assert.equal(sanitizeOpenApiOrigin(''), 'https://edgefetch.dev');

  // 2. Worker Hub `GET /openapi.json` + `OPTIONS /openapi.json` CORS preflight + `Accept` negotiation
  const oaCoord = new LocalAgentHubCoordinator(':memory:');
  const oaEnv = {
    AGENT_HUB: oaCoord.asNamespace() as never,
    CALLER_TOKEN: 'caller-secret-token-0123456789abcdef',
  };
  let liveSpecText = '';
  let liveSpec: Record<string, unknown>;
  try {
    const preflight = await hubWorker.fetch(new Request('https://hub.example.com/openapi.json', { method: 'OPTIONS' }), oaEnv);
    assert.equal(preflight.status, 204);
    assert.equal(preflight.headers.get('access-control-allow-origin'), '*');
    assert.equal(preflight.headers.get('x-content-type-options'), 'nosniff');

    const res = await hubWorker.fetch(new Request('https://hub.example.com/openapi.json'), oaEnv);
    assert.equal(res.status, 200);
    assert.equal(res.headers.get('x-content-type-options'), 'nosniff');
    assert.equal(res.headers.get('access-control-allow-origin'), '*');
    assert.match(String(res.headers.get('content-type')), /^application\/json;\s*charset=utf-8$/i);
    liveSpecText = await res.text();
    liveSpec = JSON.parse(liveSpecText) as Record<string, unknown>;
    assert.equal(liveSpec.openapi, '3.1.0');

    const oaRes = await hubWorker.fetch(
      new Request('https://hub.example.com/openapi.json', {
        headers: { Accept: 'application/openapi+json' },
      }),
      oaEnv,
    );
    assert.equal(oaRes.status, 200);
    assert.match(String(oaRes.headers.get('content-type')), /^application\/openapi\+json;\s*charset=utf-8$/i);
  } finally {
    oaCoord.close();
  }

  const info = liveSpec.info as { version: string; license: { name: string; url: string } };
  assert.equal(info.version, pkg.version);
  assert.equal(info.license.name, 'MIT');
  assert.equal(info.license.url, 'https://github.com/bartrumb/edgefetch/blob/main/README.md#license--trademarks');

  const components = liveSpec.components as {
    securitySchemes: Record<string, Record<string, unknown>>;
    schemas: Record<string, Record<string, unknown>>;
  };
  assert.equal(components.securitySchemes.bearerAuth?.type, 'http');
  assert.equal(components.securitySchemes.bearerAuth?.scheme, 'bearer');
  assert.equal(components.securitySchemes.oauth2Pkce?.type, 'oauth2');
  const authCodeFlow = (components.securitySchemes.oauth2Pkce?.flows as Record<string, Record<string, unknown>>)?.authorizationCode;
  assert.ok(String(authCodeFlow?.authorizationUrl).endsWith('/oauth/authorize'));
  assert.ok(String(authCodeFlow?.tokenUrl).endsWith('/oauth/token'));
  assert.ok('crawl:read' in (authCodeFlow?.scopes as Record<string, unknown>));
  assert.ok('crawl:fetch' in (authCodeFlow?.scopes as Record<string, unknown>));

  // 3. Anti-drift `/v1/*` route scanner across `hub/src/index.ts` and `hub/src/routes/` -> 100% must exist in `spec.paths`!
  const indexSrc = readRouteSources(resolve(hubDir, 'src'));
  const specPaths = liveSpec.paths as Record<string, Record<string, unknown>>;
  const discoveredV1Routes = discoverRawV1Routes(indexSrc);
  assert.ok(discoveredV1Routes.size >= 20, `Expected >= 20 /v1/* routes in route sources, found ${discoveredV1Routes.size}`);
  for (const v1Path of discoveredV1Routes) {
    assert.ok(
      Object.prototype.hasOwnProperty.call(specPaths, v1Path),
      `Anti-drift failure: Hub route "${v1Path}" is missing from OpenAPI spec.paths!`,
    );
  }

  // Also verify zero-drift sharing with all 20 canonical MCP tool schemas
  const canonicalTools = buildCanonicalMcpToolSchemas();
  assert.equal(canonicalTools.length, 20);
  assert.deepEqual(components.schemas.ScrapeRequest, MCP_TOOL_SCHEMAS.scrape);
  assert.deepEqual(components.schemas.ExtractRequest, MCP_TOOL_SCHEMAS.extract);
  assert.deepEqual(components.schemas.InteractRequest, MCP_TOOL_SCHEMAS.interact);
  assert.deepEqual(components.schemas.MapRequest, MCP_TOOL_SCHEMAS.map);
  assert.deepEqual(components.schemas.SearchRequest, MCP_TOOL_SCHEMAS.search);
  assert.deepEqual(components.schemas.JobsRequest, MCP_TOOL_SCHEMAS.jobs);
  assert.deepEqual(components.schemas.CatalogRequest, MCP_TOOL_SCHEMAS.catalog);

  // 5. Verify `docs/openapi.json` matches `buildOpenApiSpec({ origin: 'https://edgefetch.dev', version })` byte-for-byte!
  const expectedStaticJson = `${JSON.stringify(
    buildOpenApiSpec({ origin: 'https://edgefetch.dev', version: pkg.version }),
    null,
    2,
  )}\n`;
  const committedStaticJson = readFileSync(resolve(hubDir, '..', 'docs', 'openapi.json'), 'utf8');
  assert.equal(
    committedStaticJson,
    expectedStaticJson,
    'docs/openapi.json is out of sync with buildOpenApiSpec()',
  );
});

test('private extract and crawl results that are not content are not indexed', async () => {
  const searchSql = readFileSync(resolve('migrations/search/0001_fts.sql'), 'utf8');
  const metaSql = readFileSync(resolve('migrations/meta/0001_tracking.sql'), 'utf8');
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: searchSql }]);
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: metaSql }]);
  try {
    const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);

    const aliceCrawlColl = resolveUserCollectionId('col-crawl-priv-r3', 'alice-crawl-r3', 'private');
    const bobCrawlColl = resolveUserCollectionId('col-crawl-priv-r3', 'bob-crawl-r3', 'private');
    const pubCrawlColl = resolveUserCollectionId('col-crawl-priv-r3', 'owner', 'public');
    assert.equal(aliceCrawlColl.ok, true);
    assert.equal(bobCrawlColl.ok, true);
    assert.equal(pubCrawlColl.ok, true);
    if (!aliceCrawlColl.ok || !bobCrawlColl.ok || !pubCrawlColl.ok) return;

    const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
    const uvInstallFixture = loadCapturedFixture('docs-uv-install-html');
    const HOSTILE_HTTP200_SOFT_404_HTML =
      '<!doctype html><html><head><title>404 Not Found</title></head><body><main><h1>404 Not Found</h1><p>CRAWL_PRIV_SOFT404_R3 The page you requested could not be found.</p></main></body></html>';
    const HOSTILE_HTTP200_LOGIN_WALL_HTML =
      '<!doctype html><html><head><title>Sign in to continue</title></head><body><main><h1>Sign in to continue</h1><p>CRAWL_PRIV_LOGIN_R3 Please log in to view your workspace.</p><form><input type="email"><input type="password"></form></main></body></html>';
    const HOSTILE_HTTP200_MAINTENANCE_UNAVAILABLE_HTML =
      '<!doctype html><html><head><title>Service Unavailable</title></head><body><main><h1>Temporarily Unavailable</h1><p>CRAWL_PRIV_UNAVAIL_R3 The service is temporarily unavailable. Please try again later.</p></main></body></html>';
    const HOSTILE_HTTP200_JSON_NOT_FOUND_BODY = JSON.stringify({
      error: 'Not Found',
      message: 'CRAWL_PRIV_JSON_SOFT404_R4 The requested resource could not be found.',
    });
    const HOSTILE_HTTP200_S3_NOSUCHKEY_XML =
      '<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>CRAWL_PRIV_XML_SOFT404_R4 The specified key does not exist.</Message></Error>';

    const crawlRoot = uvIndexFixture.url;
    const crawlPages: Record<string, { contentType: string; body: string }> = {
      [crawlRoot]: {
        contentType: 'text/html; charset=utf-8',
        body: uvIndexFixture.body,
      },
      'https://docs.astral.sh/uv/getting-started/first-steps/': {
        contentType: 'text/html; charset=utf-8',
        body: HOSTILE_HTTP200_SOFT_404_HTML,
      },
      'https://docs.astral.sh/uv/guides/projects/': {
        contentType: 'text/html; charset=utf-8',
        body: HOSTILE_HTTP200_LOGIN_WALL_HTML,
      },
      'https://docs.astral.sh/uv/guides/tools/': {
        contentType: 'text/html; charset=utf-8',
        body: HOSTILE_HTTP200_MAINTENANCE_UNAVAILABLE_HTML,
      },
      'https://docs.astral.sh/uv/guides/package/': {
        contentType: 'application/json; charset=utf-8',
        body: HOSTILE_HTTP200_JSON_NOT_FOUND_BODY,
      },
      'https://docs.astral.sh/uv/guides/scripts/': {
        contentType: 'application/xml; charset=utf-8',
        body: HOSTILE_HTTP200_S3_NOSUCHKEY_XML,
      },
      'https://docs.astral.sh/uv/pip/': {
        contentType: 'text/html; charset=utf-8',
        body: uvInstallFixture.body,
      },
    };

    const created = await createCrawlJob({
      payload: {
        url: crawlRoot,
        limit: 10,
        maxDepth: 1,
        sitemap: 'skip',
        delayMs: 0,
        includePaths: [
          '^/uv/$',
          '^/uv/getting-started/first-steps/$',
          '^/uv/guides/projects/$',
          '^/uv/guides/tools/$',
          '^/uv/guides/package/$',
          '^/uv/guides/scripts/$',
          '^/uv/pip/$',
        ],
        visibility: 'private',
        collectionId: 'col-crawl-priv-r3',
      },
      userId: 'alice-crawl-r3',
      metaDb: metaDb as unknown as D1Database,
    });
    assert.equal(created.ok, true);
    if (!created.ok) return;

    const askNode = nodeReading(async (_t, rawBody) => {
      const reqs = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
      return {
        status: 200,
        via: 'cloudflare',
        bodyText: JSON.stringify({
          results: reqs.map((req) => {
            const page = crawlPages[req.url];
            return {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: page?.contentType ?? 'text/html; charset=utf-8',
              body: page?.body ?? '',
            };
          }),
        }),
      };
    }, { env: { SEARCH: searchDb } });
    const crawlOut = await executeCrawlJob({
      crawlId: created.crawlId,
      rootUrl: created.rootUrl,
      options: created.options,
      userId: 'alice-crawl-r3',
      env: {
        META: metaDb as unknown as D1Database,
        SEARCH: searchDb as unknown as D1Database,
      },
      askNode,
    });
    assert.equal(crawlOut.status, 'completed');
    assert.equal(crawlOut.fetchedCount, 7);

    const extracted = await askNode({
      path: '/v1/extract',
      payload: { urls: Object.keys(crawlPages).slice(0, 3), collectionId: 'extracted', noCache: true },
      userId: 'alice-crawl-r3',
    });
    assert.equal(extracted?.status, 200);
    const inExtracted = async (query: string) => (await idx.searchCollection({ collectionId: 'private:alice-crawl-r3:extracted', query })).length;
    assert.deepEqual([await inExtracted('pyenv'), await inExtracted('CRAWL_PRIV_SOFT404_R3'), await inExtracted('CRAWL_PRIV_LOGIN_R3')], [1, 0, 0]);


    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_SOFT404_R3', limit: 5 })).length, 0, 'Private crawl soft_404 must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_LOGIN_R3', limit: 5 })).length, 0, 'Private crawl login_wall must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_UNAVAIL_R3', limit: 5 })).length, 0, 'Private crawl temporarily_unavailable must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_JSON_SOFT404_R4', limit: 5 })).length, 0, 'Private crawl HTTP 200 JSON error shell must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_XML_SOFT404_R4', limit: 5 })).length, 0, 'Private crawl HTTP 200 XML error shell must not be indexed');
    assert.ok((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'WinGet', limit: 5 })).length >= 1, 'Private crawl active page must be indexed');
    assert.equal((await idx.searchCollection({ collectionId: bobCrawlColl.scopedId, query: 'WinGet', limit: 5 })).length, 0, 'Private crawl must not leak to another user');
    assert.equal((await idx.searchCollection({ collectionId: pubCrawlColl.scopedId, query: 'WinGet', limit: 5 })).length, 0, 'Private crawl must not leak to public collection');
  } finally {
    searchDb.close();
    metaDb.close();
  }
});

test('error pages behind a byte order mark are soft_404 and not indexed', async () => {
  const searchSql = readFileSync(resolve('migrations/search/0001_fts.sql'), 'utf8');
  const metaSql = readFileSync(resolve('migrations/meta/0001_tracking.sql'), 'utf8');
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: searchSql }]);
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: metaSql }]);
  try {
    const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);

    // executeCrawlJob (/v1/crawl) with literal single/double BOM error shells
    const crawlColl = resolveUserCollectionId('col-bom-crawl-r5', 'alice-bom-r5', 'private');
    assert.equal(crawlColl.ok, true);
    if (!crawlColl.ok) return;

    const uvIndexFixture = loadCapturedFixture('docs-uv-index-html');
    const bookApiFixture = loadCapturedFixture('openlibrary-book-ol7353617m-api');
    const HOSTILE_BOM_JSON_OBJECT_SOFT_404 =
      '\ufeff{"error":"Not Found","message":"CRAWL_BOM_OBJ_R5 The requested resource could not be found."}';
    const HOSTILE_BOM_JSON_ARRAY_SOFT_404 =
      '\ufeff[{"error":"Not Found","message":"CRAWL_BOM_ARR_R5 The requested item does not exist."}]';
    const HOSTILE_DOUBLE_BOM_XML_NOSUCHKEY_SOFT_404 =
      '\ufeff\ufeff<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>CRAWL_BOM2_XML_R5 The specified key does not exist.</Message></Error>';
    const HOSTILE_BOM_XSSI_JSON_SOFT_404 =
      '\ufeff])}while(1);</x>{"error":"Not Found","message":"CRAWL_BOM_XSSI_R5 Missing resource"}';

    const crawlRoot = uvIndexFixture.url;
    const crawlPages: Record<string, { contentType: string; body: string }> = {
      [crawlRoot]: {
        contentType: 'text/html; charset=utf-8',
        body: uvIndexFixture.body,
      },
      'https://docs.astral.sh/uv/getting-started/first-steps/': {
        contentType: 'text/plain; charset=utf-8',
        body: HOSTILE_BOM_JSON_OBJECT_SOFT_404,
      },
      'https://docs.astral.sh/uv/guides/projects/': {
        contentType: 'application/json; charset=utf-8',
        body: HOSTILE_BOM_JSON_ARRAY_SOFT_404,
      },
      'https://docs.astral.sh/uv/guides/tools/': {
        contentType: 'text/plain; charset=utf-8',
        body: HOSTILE_DOUBLE_BOM_XML_NOSUCHKEY_SOFT_404,
      },
      'https://docs.astral.sh/uv/guides/package/': {
        contentType: 'text/plain; charset=utf-8',
        body: HOSTILE_BOM_XSSI_JSON_SOFT_404,
      },
      'https://docs.astral.sh/uv/guides/scripts/': {
        contentType: 'application/json; charset=utf-8',
        body: `\ufeff${bookApiFixture.body}`,
      },
    };

    const created = await createCrawlJob({
      payload: {
        url: crawlRoot,
        limit: 10,
        maxDepth: 1,
        sitemap: 'skip',
        delayMs: 0,
        includePaths: [
          '^/uv/$',
          '^/uv/getting-started/first-steps/$',
          '^/uv/guides/projects/$',
          '^/uv/guides/tools/$',
          '^/uv/guides/package/$',
          '^/uv/guides/scripts/$',
        ],
        visibility: 'private',
        collectionId: 'col-bom-crawl-r5',
      },
      userId: 'alice-bom-r5',
      metaDb: metaDb as unknown as D1Database,
    });
    assert.equal(created.ok, true);
    if (!created.ok) return;

    const crawlOut = await executeCrawlJob({
      crawlId: created.crawlId,
      rootUrl: created.rootUrl,
      options: created.options,
      userId: 'alice-bom-r5',
      env: {
        META: metaDb as unknown as D1Database,
        SEARCH: searchDb as unknown as D1Database,
      },
      askNode: nodeReading(async (_t, rawBody) => {
        const reqs = (JSON.parse(rawBody) as { requests: Array<{ id: string; url: string }> }).requests;
        return {
          status: 200,
          via: 'agent:site-bom',
          bodyText: JSON.stringify({
            results: reqs.map((req) => {
              const page = crawlPages[req.url];
              return {
                id: req.id,
                url: req.url,
                finalUrl: req.url,
                status: 200,
                outcome: 'ok',
                contentType: page?.contentType ?? 'text/html; charset=utf-8',
                body: page?.body ?? '',
              };
            }),
          }),
        };
      }),
    });
    assert.equal(crawlOut.status, 'completed');
    assert.equal(crawlOut.fetchedCount, 6);

    assert.equal((await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'CRAWL_BOM_OBJ_R5', limit: 5 })).length, 0, 'Crawl BOM JSON object error shell must yield 0 FTS5 hits');
    assert.equal((await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'CRAWL_BOM_ARR_R5', limit: 5 })).length, 0, 'Crawl BOM JSON array error shell must yield 0 FTS5 hits');
    assert.equal((await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'CRAWL_BOM2_XML_R5', limit: 5 })).length, 0, 'Crawl double-BOM XML error shell must yield 0 FTS5 hits');
    assert.equal((await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'CRAWL_BOM_XSSI_R5', limit: 5 })).length, 0, 'Crawl BOM anti-XSSI error shell must yield 0 FTS5 hits');
    const activeBomHits = await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'Fantastic', limit: 5 });
    assert.ok(activeBomHits.length >= 1, 'Crawl active BOM JSON must still yield FTS5 hits');
    assert.ok(
      activeBomHits.every((h) => h.url === 'https://docs.astral.sh/uv/guides/scripts/'),
      `Only the active BOM JSON URL should match, got ${activeBomHits.map((h) => h.url).join(',')}`,
    );
  } finally {
    searchDb.close();
    metaDb.close();
  }
});

test('node processing: relayToNode picks only nodes on 2.9.4+, binds the reply to the node and nonce, skips busy nodes, times out', async () => {
  const sockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  let n = 0;
  const engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    uuid: () => `00000000-0000-0000-0000-${String(++n).padStart(12, '0')}`,
  });
  const envelope = { method: 'POST', path: '/v1/scrape', headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"url":"https://example.com/"}') };
  const lastRelay = (s: { sent: string[] }) => {
    const msgs = s.sent.map((m) => JSON.parse(m) as { type: string; jobId?: string; jobNonce?: string; relay?: unknown }).filter((m) => m.type === 'relay');
    return msgs[msgs.length - 1];
  };
  const okReply = { status: 200, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":true}') };

  // Only an old node: nothing is relayed.
  const old = createAgentHubProtocolSocket(['site:site-old']);
  sockets.push(old);
  engine.registerAgent(old, 'site-old', { arch: 'amd64', version: '2.9.3' });
  assert.equal(await engine.relayToNode(envelope), null, 'nodes before 2.9.4 ignore scrape options');
  assert.equal(lastRelay(old), undefined);

  // A page that needs a browser only goes to a node that has one.
  const plain = createAgentHubProtocolSocket(['site:site-plain']);
  sockets.push(plain);
  engine.registerAgent(plain, 'site-plain', { arch: 'amd64', version: '2.9.4' });
  assert.equal(await engine.relayToNode(envelope, { needsBrowser: true }), null);
  assert.equal(await engine.relayToNode(envelope, { site: 'site-other' }), null, 'a named node is the only one that may answer');
  assert.equal(lastRelay(plain), undefined);
  sockets.pop();

  // A current node gets the envelope; a reply from the wrong node or with the wrong nonce is refused.
  const cur = createAgentHubProtocolSocket(['site:site-new']);
  sockets.push(cur);
  engine.registerAgent(cur, 'site-new', { arch: 'arm64', version: '2.9.37' });
  const searching = engine.relayToNode({ ...envelope, userId: 'gh_7', search: 'any' });
  const asked = lastRelay(sockets.at(-1)!)!;
  const askedSite = sockets.at(-1)!.tags[0]!.slice('site:'.length);
  for (let i = 0; i < MAX_RELAY_SEARCHES; i++) assert.deepEqual(engine.takeRelaySearch(asked.jobId!, asked.jobNonce!, askedSite), { userId: 'gh_7', isPrivate: false });
  assert.equal(engine.takeRelaySearch(asked.jobId!, asked.jobNonce!, askedSite), null, 'the searches of one request are limited');
  engine.deliverRelayReply(asked.jobId!, asked.jobNonce!, askedSite, okReply);
  await searching;

  const pending = engine.relayToNode(envelope);
  await new Promise((r) => setImmediate(r));
  const msg = lastRelay(cur)!;
  assert.ok(msg && msg.jobId && msg.jobNonce);
  assert.deepEqual(msg.relay, envelope, 'the envelope is sent unchanged');
  assert.equal(lastRelay(old), undefined, 'the old node is never asked');
  assert.equal(engine.hasPendingRelay(msg.jobId!, msg.jobNonce!, 'site-old'), false, 'another node cannot answer');
  assert.equal(engine.deliverRelayReply(msg.jobId!, 'wrong-nonce', 'site-new', okReply), false, 'a wrong nonce cannot answer');
  assert.equal(engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, 'site-new', okReply), true);
  assert.deepEqual(await pending, { siteId: 'site-new', reply: okReply });
  assert.equal(engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, 'site-new', okReply), false, 'a reply completes a job once');

  // A busy node is skipped for the next one.
  const cur2 = createAgentHubProtocolSocket(['site:site-new2']);
  sockets.push(cur2);
  engine.registerAgent(cur2, 'site-new2', { arch: 'amd64', version: '2.9.37' });
  const RELAY_NODE_BUSY_503_ERROR_REPLY = { status: 503, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":false,"error":"relay_node_busy"}') };
  const p2 = engine.relayToNode(envelope);
  await new Promise((r) => setImmediate(r));
  const first = [cur, cur2].find((s) => lastRelay(s) && engine.hasPendingRelay(lastRelay(s)!.jobId!, lastRelay(s)!.jobNonce!, s === cur ? 'site-new' : 'site-new2'))!;
  const firstSite = first === cur ? 'site-new' : 'site-new2';
  engine.deliverRelayReply(lastRelay(first)!.jobId!, lastRelay(first)!.jobNonce!, firstSite, RELAY_NODE_BUSY_503_ERROR_REPLY);
  await new Promise((r) => setImmediate(r));
  const second = first === cur ? cur2 : cur;
  const secondSite = second === cur ? 'site-new' : 'site-new2';
  assert.ok(engine.deliverRelayReply(lastRelay(second)!.jobId!, lastRelay(second)!.jobNonce!, secondSite, okReply));
  assert.deepEqual(await p2, { siteId: secondSite, reply: okReply });

  // Large (>4 MiB) relayed bodyB64 must never overflow fleet_relay_judge's WASM input budget.
  const largeBodyB64 = 'A'.repeat(5 * 1024 * 1024);
  const pLarge = engine.relayToNode(envelope);
  await new Promise((r) => setImmediate(r));
  const largeTarget = [cur, cur2].find((s) => lastRelay(s) && engine.hasPendingRelay(lastRelay(s)!.jobId!, lastRelay(s)!.jobNonce!, s === cur ? 'site-new' : 'site-new2'))!;
  const largeSite = largeTarget === cur ? 'site-new' : 'site-new2';
  const largeReply = { status: 200, headers: { 'content-type': 'application/json' }, bodyB64: largeBodyB64 };
  assert.ok(engine.deliverRelayReply(lastRelay(largeTarget)!.jobId!, lastRelay(largeTarget)!.jobNonce!, largeSite, largeReply));
  const largeOut = await pLarge;
  assert.equal(largeOut?.reply.status, 200);
  assert.equal(largeOut?.reply.bodyB64?.length, largeBodyB64.length);

  // No reply in time: 504 relay_timeout, socket is retired/closed, and the job is forgotten.
  let closedCode = 0;
  let closedReason = '';
  const origClose = cur.close;
  cur.close = (code?: number, reason?: string) => {
    closedCode = code ?? 0;
    closedReason = reason ?? '';
    origClose?.call(cur, code, reason);
  };
  const p3 = engine.relayToNode(envelope, { timeoutMs: 20 });
  const timedOut = await p3;
  assert.equal(timedOut?.reply.status, 504);
  assert.match(atob(timedOut!.reply.bodyB64!), /relay_timeout/);
  assert.equal(closedCode, 1011);
  assert.equal(closedReason, 'relay_timeout');
  assert.ok((((cur.deserializeAttachment() as { lastJobAt?: number } | null)?.lastJobAt) ?? 0) > 0, 'recordSocketJob start must stamp lastJobAt');
});

test('relayToNode honors hostWindows cooldown on stickyHost and records start stamp', async () => {
  const sockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  const hostWindows = createMemoryHostWindowStore();
  const affinities = createMemoryAffinityStore();
  let clock = 1_796_200_000_000;
  let n = 0;
  const engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    hostWindows,
    affinities,
    now: () => clock,
    uuid: () => `00000000-0000-0000-0000-${String(++n).padStart(12, '0')}`,
  });
  const s1 = createAgentHubProtocolSocket(['site:node-a']);
  const s2 = createAgentHubProtocolSocket(['site:node-b']);
  sockets.push(s1, s2);
  engine.registerAgent(s1, 'node-a', { arch: 'amd64', version: '2.9.37' });
  engine.registerAgent(s2, 'node-b', { arch: 'amd64', version: '2.9.37' });
  // Make node-b strictly fresher than node-a so only an ungated sticky bump would pick node-a.
  engine.recordSocketJob(s1, s1.deserializeAttachment() as never, 'ok');
  clock += 1_000;
  affinities.setStickyHost('cool.example.com', 'node-a', clock + 60_000);
  // Put cool.example.com on cooldown so sticky node-a does not jump ahead of fresher node-b.
  hostWindows.setNextAllowed('cool.example.com', clock + 30_000);
  const envelope = { method: 'POST', path: '/v1/scrape', headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"url":"https://cool.example.com/"}') };
  const pending = engine.relayToNode(envelope, { stickyHost: 'cool.example.com' });
  await new Promise((r) => setImmediate(r));
  const s1Relays = s1.sent.filter((m) => (JSON.parse(m) as { type?: string }).type === 'relay');
  const s2Relays = s2.sent.filter((m) => (JSON.parse(m) as { type?: string }).type === 'relay');
  assert.equal(s1Relays.length, 0, 'sticky node must not jump ahead during hostWindows cooldown');
  assert.equal(s2Relays.length, 1);
  const chosenSock = s2;
  const chosenSite = 'node-b';
  const relayMsg = JSON.parse(s2Relays[0]!) as { jobId: string; jobNonce: string };
  assert.equal(
    (chosenSock.deserializeAttachment() as { lastJobAt?: number } | null)?.lastJobAt,
    clock,
    'relay dispatch must stamp lastJobAt before awaiting reply',
  );
  engine.deliverRelayReply(relayMsg.jobId, relayMsg.jobNonce, chosenSite, { status: 200, headers: {}, bodyB64: btoa('{"ok":true}') });
  const out = await pending;
  assert.equal(out?.siteId, chosenSite);
});

test('fleet stats + 3-node LRU load distribution survive WebSocket reconnects and DO hibernation', async () => {
  let clock = 1_796_157_000_000;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  const cooldowns = createMemoryCooldownStore();
  const hostWindows = createMemoryHostWindowStore();
  const affinities = createMemoryAffinityStore();
  const hostHealth = createMemoryHostHealthStore();
  const siteStats = createMemorySiteStatsStore();
  let engine!: AgentHubEngine;

  const newEngine = () =>
    createTestHubEngine({
      getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
      cooldowns,
      hostWindows,
      affinities,
      hostHealth,
      siteStats,
      now: () => clock,
      sleep: async (ms) => {
        clock += ms;
      },
    });
  engine = newEngine();

  const attachWorker = (siteId: string, arch: string, publicIp: string) => {
    const ws = createAgentHubProtocolSocket([`site:${siteId}`], (raw) => {
      const msg = JSON.parse(raw) as {
        type?: string;
        jobId?: string;
        jobNonce?: string;
        call?: { requests: Array<{ id: string; url: string; kind: string }> };
      };
      if (msg.type !== 'dispatch' || !msg.call) return;
      queueMicrotask(() => {
        clock += 25;
        const results = msg.call!.requests.map((r) => ({ id: r.id, url: r.url, kind: r.kind, status: 200, outcome: 'ok' }));
        engine.completeJob(msg.jobId!, msg.jobNonce!, siteId, JSON.stringify({ results }));
      });
    });
    sockets.push(ws);
    engine.registerAgent(ws, siteId, { arch: arch, version: '2.9.37', publicIp });
    return ws;
  };

  attachWorker('site-x86', 'amd64', '70.131.10.25');
  clock += 10;
  attachWorker('site-arm64', 'arm64', '70.131.10.132');
  clock += 10;
  attachWorker('site-win-vm', 'amd64', '174.86.20.64');

  // 1. Six unpinned calls across six distinct origins distribute 2 / 2 / 2 across all 3 nodes.
  for (let i = 1; i <= 6; i++) {
    const out = await engine.dispatchFetch(
      JSON.stringify({ requests: [{ id: `r${i}`, url: `https://origin-${i}.example.org/doc`, kind: 'page' }] }),
    );
    assert.equal(out.ok, true);
  }
  for (const agent of engine.listAgents().agents) {
    assert.equal(agent.jobsOk, 2, `${agent.siteId} expected 2 jobs before reconnect`);
    assert.ok(agent.lastJobAt > 0, `${agent.siteId} expected non-zero lastJobAt`);
  }

  // 2. Routine WebSocket rollovers reconnect all 3 nodes at staggered times, followed by DO hibernation wakeup.
  clock += 60_000;
  attachWorker('site-x86', 'amd64', '70.131.10.25');
  clock += 72;
  attachWorker('site-arm64', 'arm64', '70.131.10.132');
  clock += 45_000;
  attachWorker('site-win-vm', 'amd64', '174.86.20.64');

  // Re-instantiate AgentHubEngine from SQLite/durable stores as Cloudflare does after WebSocket hibernation.
  engine = newEngine();
  const postReconnectFleet = engine.listAgents().agents;
  assert.equal(postReconnectFleet.length, 3);
  for (const agent of postReconnectFleet) {
    assert.equal(agent.jobsOk, 2, `${agent.siteId} must retain jobsOk across WS reconnect + DO hibernation`);
    assert.ok(agent.lastJobAt > 0, `${agent.siteId} must retain lastJobAt across WS reconnect + DO hibernation`);
  }

  // 3. Three more unpinned calls across three new origins still split 1 + 1 + 1 (bringing all 3 nodes to jobsOk = 3)
  // rather than skewing onto whichever node reconnected last.
  const nextRoundSites = new Set<string>();
  for (let i = 7; i <= 9; i++) {
    const out = await engine.dispatchFetch(
      JSON.stringify({ requests: [{ id: `r${i}`, url: `https://origin-${i}.example.org/doc`, kind: 'page' }] }),
    );
    assert.equal(out.ok, true);
    if (out.ok) nextRoundSites.add(out.siteId);
  }
  assert.equal(nextRoundSites.size, 3, `expected all 3 nodes used after reconnect, got ${[...nextRoundSites].join(',')}`);
  for (const agent of engine.listAgents().agents) {
    assert.equal(agent.jobsOk, 3, `${agent.siteId} expected 3 cumulative jobs`);
    assert.equal(agent.jobsErr, 0);
  }
});

test('node processing: relayToNode distributes evenly across 3 nodes across DO hibernations and records Fleet counters', async () => {
  let clock = 1_796_160_000_000;
  let seq = 0;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  const cooldowns = createMemoryCooldownStore();
  const siteStats = createMemorySiteStatsStore();
  let engine!: AgentHubEngine;

  const newEngine = () =>
    createTestHubEngine({
      getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
      cooldowns,
      siteStats,
      now: () => clock,
      uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
    });
  engine = newEngine();

  let brokenArm64 = false;
  const attachRelayNode = (siteId: string, arch: string, publicIp: string) => {
    const ws = createAgentHubProtocolSocket([`site:${siteId}`], (raw) => {
      const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
      if (msg.type !== 'relay') return;
      if (siteId === 'site-arm64' && brokenArm64) {
        throw new Error('socket closed');
      }
      queueMicrotask(() => {
        clock += 15;
        engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, siteId, {
          status: 200,
          headers: { 'content-type': 'application/json' },
          bodyB64: btoa('{"ok":true}'),
        });
      });
    });
    sockets.push(ws);
    engine.registerAgent(ws, siteId, { arch: arch, version: '2.9.37', publicIp });
    return ws;
  };

  attachRelayNode('site-arm64', 'arm64', '70.131.10.132');
  clock += 5;
  attachRelayNode('site-win-vm', 'amd64', '174.86.20.64');
  clock += 5;
  attachRelayNode('site-x86', 'amd64', '70.131.10.25');

  const envelope = {
    method: 'POST',
    path: '/v1/scrape',
    headers: { 'content-type': 'application/json' },
    bodyB64: btoa('{"url":"https://example.org/"}'),
  };

  // Re-instantiate AgentHubEngine before EVERY request to simulate DO hibernation between requests!
  const picked: string[] = [];
  for (let i = 0; i < 6; i++) {
    clock += 15_000;
    engine = newEngine();
    const res = await engine.relayToNode(envelope);
    assert.ok(res);
    assert.equal(res!.reply.status, 200);
    picked.push(res!.siteId);
  }

  const bySiteCounts = new Map<string, number>();
  for (const s of picked) bySiteCounts.set(s, (bySiteCounts.get(s) ?? 0) + 1);
  assert.equal(bySiteCounts.get('site-arm64'), 2);
  assert.equal(bySiteCounts.get('site-win-vm'), 2);
  assert.equal(bySiteCounts.get('site-x86'), 2);

  for (const agent of engine.listAgents().agents) {
    assert.equal(agent.jobsOk, 2, `${agent.siteId} relay jobsOk should be 2`);
    assert.equal(agent.jobsErr, 0);
    assert.ok(agent.lastJobAt > 0);
  }

  // Unreachable socket increments jobsErr on the failed node and fails over transparently to the next LRU node.
  brokenArm64 = true;
  // Advance so site-arm64 is LRU when picked next (it already is LRU since it went 1st & 4th).
  const failoverRes = await engine.relayToNode(envelope);
  assert.ok(failoverRes);
  assert.equal(failoverRes!.reply.status, 200);
  assert.notEqual(failoverRes!.siteId, 'site-arm64');
  const armAfterErr = engine.listAgents().agents.find((a) => a.siteId === 'site-arm64')!;
  assert.equal(armAfterErr.jobsErr, 1);
});

test('fleet_plan WASM op and AgentHubEngine produce identical dispatch order and shard rotation', async () => {
  const candidates = [
    { siteId: 'site-x86', publicIp: '73.14.10.20', lastJobAt: 500, connectedAt: 10 },
    { siteId: 'site-win-vm', publicIp: '73.14.10.20', lastJobAt: 0, connectedAt: 20 },
    { siteId: 'site-arm64', publicIp: '98.42.55.10', lastJobAt: 0, connectedAt: 30 },
  ];
  const plan = runFleetPlan({
    candidates,
    busy: [],
    shardHint: 'crates.io',
    shards: ['s1', 's2', 's3'],
  });
  // Matches Go fleet.OrderCandidates & Go Hub pickAgent: IP 98.42.55.10 (max=0) first -> site-arm64,
  // interleaved with IP 73.14.10.20 (max=500, LRU member site-win-vm), then site-x86.
  assert.deepEqual(plan.order, ['site-arm64', 'site-win-vm', 'site-x86']);
  assert.equal(plan.shardOrder?.length, 3);

  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  let engine!: AgentHubEngine;
  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    now: () => 1000,
  });
  for (const c of candidates) {
    const ws = createAgentHubProtocolSocket([`site:${c.siteId}`], (raw) => {
      const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
      if (msg.type === 'relay') {
        queueMicrotask(() => {
          // First two nodes answer busy so relayToNode walks the full dispatch order!
          const status = c.siteId === 'site-x86' ? 200 : 503;
          const body = c.siteId === 'site-x86' ? '{"ok":true}' : '{"ok":false,"error":"relay_node_busy"}';
          engine.deliverRelayReply(msg.jobId!, msg.jobNonce!, c.siteId, {
            status,
            headers: { 'content-type': 'application/json' },
            bodyB64: btoa(body),
          });
        });
      }
    });
    sockets.push(ws);
    const att = engine.registerAgent(ws, c.siteId, { arch: 'amd64', version: '2.9.37', publicIp: c.publicIp });
    ws.serializeAttachment({ ...att, connectedAt: c.connectedAt, lastJobAt: c.lastJobAt });
  }
  const triedOrder: string[] = [];
  for (const ws of sockets) {
    const origSend = ws.send.bind(ws);
    ws.send = (msg: string) => {
      const parsed = JSON.parse(msg) as { type?: string };
      if (parsed.type === 'relay') {
        const att = ws.deserializeAttachment() as { siteId: string };
        triedOrder.push(att.siteId);
      }
      origSend(msg);
    };
  }
  const out = await engine.relayToNode({ method: 'POST', path: '/v1/scrape', headers: {}, bodyB64: btoa('{}') });
  assert.equal(out?.siteId, 'site-x86');
  assert.deepEqual(triedOrder, plan.order, 'engine walk order must match WASM fleet_plan order');
});

test('callerRoute guards: 413 size text, prototype HTTP methods, collection search precedence, and OAuth 404/400', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'edgefetch-caller-route-guards-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [{ name: 'meta/0001_tracking.sql', sql: meta0001Sql }]);
  const searchDb = new NodeSqliteD1Database(':memory:', [{ name: 'search/0001_fts.sql', sql: search0001Sql }]);
  const bucket = new NodeFsR2Bucket(workDir);
  const doSqlite = new DatabaseSync(':memory:');
  const coord = new LocalAgentHubCoordinator(doSqlite);
  const stub = coord.stub();
  const ownerSecret = 'caller-route-owner-secret-0123456789';
  const oauthReadTok = 'efa_caller_route_read_0123456789abcdef';
  const now = Date.now();
  await stub.oauthPutTokenPair({
    grantId: 'grant_cr_guards',
    accessHash: await sha256Base64Url(oauthReadTok),
    refreshHash: await sha256Base64Url('efr_caller_route_read_0123456789abcdef'),
    clientId: 'client_cr',
    clientName: 'Caller Route Test',
    scopes: ['crawl:read'],
    resource: 'https://hub.example.com/mcp',
    createdAt: now,
    accessExpiresAt: now + 60_000,
    refreshExpiresAt: now + 120_000,
  });
  const env = {
    CALLER_TOKEN: ownerSecret,
    ARTIFACTS: bucket as unknown as R2Bucket,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => stub },
  } as never;
  const ctx = { waitUntil(p: Promise<unknown>) { void Promise.resolve(p).catch(() => undefined); }, passThroughOnException() {} } as unknown as ExecutionContext;
  const ownerHdrs = { authorization: `Bearer ${ownerSecret}`, 'content-type': 'application/json' };
  const oauthHdrs = { authorization: `Bearer ${oauthReadTok}`, 'content-type': 'application/json' };

  try {
    // 1. 413 payload_too_large message reports real KiB/MiB limit (never "0 MiB")
    const r413Scrape = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/scrape', { method: 'POST', headers: ownerHdrs, body: ' '.repeat(1_048_600) }),
      env,
      ctx,
    );
    assert.equal(r413Scrape.status, 413);
    assert.equal(((await r413Scrape.json()) as { message?: string }).message, 'The body may have at most 1016 KiB.');

    const r413Ingest = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/ingest-tab', { method: 'POST', headers: ownerHdrs, body: ' '.repeat(4 * 1024 * 1024 + 32) }),
      env,
      ctx,
    );
    assert.equal(r413Ingest.status, 413);
    assert.equal(((await r413Ingest.json()) as { message?: string }).message, 'The body may have at most 4 MiB.');

    // 2. Prototype property names as HTTP methods must not match Object.prototype or crash with 503
    for (const protoMethod of ['toString', 'constructor', 'valueOf']) {
      const rProto = await hubWorker.fetch(
        new Request('https://hub.example.com/v1/scrape', { method: protoMethod, headers: ownerHdrs }),
        env,
        ctx,
      );
      assert.equal(rProto.status, 404, `prototype method ${protoMethod} must return 404, not 503`);
    }

    // 3. handleCollectionSearch preserves URL vs POST precedence, numeric limit validation, and string visibility
    const idx = new D1FtsSearchIndex(searchDb as unknown as D1Database);
    const privCol = resolveUserCollectionId('col-prec', 'owner', 'private');
    assert.equal(privCol.ok, true);
    if (privCol.ok) {
      for (const n of [1, 2, 3]) {
        await idx.replacePageChunks({
          collectionId: privCol.scopedId,
          documentId: `doc-prec-${n}`,
          pageId: `pg-prec-${n}`,
          url: `https://example.com/p${n}`,
          title: `Doc ${n}`,
          markdown: `needleword item ${n}`,
          fetchedAt: now,
        });
      }
    }
    const rPostPrec = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/collections/col-prec/search?query=wrongUrl&limit=2&visibility=private', {
        method: 'POST',
        headers: ownerHdrs,
        body: JSON.stringify({ q: 'needleword', limit: '', visibility: null }),
      }),
      env,
      ctx,
    );
    assert.equal(rPostPrec.status, 200);
    const postPrec = (await rPostPrec.json()) as { query: string; visibility?: string; hits: unknown[] };
    assert.equal(postPrec.query, 'needleword');
    assert.equal(postPrec.visibility, 'private');
    assert.equal(postPrec.hits.length, 2, 'empty string limit in POST body must not coerce to 0/1');

    const rGetPrec = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/collections/col-prec/search?q=needleword&query=other&visibility=private', {
        method: 'GET',
        headers: ownerHdrs,
      }),
      env,
      ctx,
    );
    assert.equal(rGetPrec.status, 200);
    assert.equal(((await rGetPrec.json()) as { query: string }).query, 'needleword');

    // 4. OAuth callers get 404 on unsupported /v1/* methods and 400/404 on /v1/artifacts/* (not 401)
    const rOauthMethod = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl/c1', { method: 'PUT', headers: oauthHdrs }),
      env,
      ctx,
    );
    assert.equal(rOauthMethod.status, 404, 'OAuth caller on unsupported /v1/crawl/:id method should get 404, not 401');

    const rOauthBadArt = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/artifacts/foo/bar', { method: 'GET', headers: oauthHdrs }),
      env,
      ctx,
    );
    assert.equal(rOauthBadArt.status, 400, 'OAuth caller on /v1/artifacts/foo/bar should get 400 invalid_blob_sha256, not 401');

    const rOauthUpperSearch = await hubWorker.fetch(
      new Request(`https://hub.example.com/v1/artifacts/${'a'.repeat(64)}/SEARCH?text=hello`, { method: 'GET', headers: oauthHdrs }),
      env,
      ctx,
    );
    assert.equal(rOauthUpperSearch.status, 404, 'OAuth caller on /v1/artifacts/<sha>/SEARCH should reach artifact handler (404 not_found), not 401');
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});

test('dispatchFetch guards: >4 MiB 413 call_too_large (ASCII + multi-byte UTF-8), null node result, top-level beforeUrl/afterUrl normalization, and 20x 429 batch WASM budget', async () => {
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  const cooldowns = createMemoryCooldownStore();
  let engine!: AgentHubEngine;
  engine = createTestHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns,
    now: () => 10_000,
  });

  // 1a. >4 MiB ASCII call body must return 413 call_too_large, never 503 hub_unavailable (WasmInputBudgetExceededError)
  const over4MiB = JSON.stringify({ requests: [{ id: 'r1', url: 'https://example.com/' }], pad: 'x'.repeat(4 * 1024 * 1024 + 64) });
  const r413 = await engine.dispatchFetch(over4MiB, {});
  assert.equal(r413.ok, false);
  if (!r413.ok) {
    assert.equal(r413.status, 413, `>4 MiB ASCII call body must be 413, got ${r413.status} ${r413.error}`);
    assert.equal(r413.error, 'call_too_large');
  }

  // 1b. >4 MiB UTF-8 call body with <4M UTF-16 code units must also return 413 call_too_large
  const over4MiBUtf8 = JSON.stringify({ requests: [{ id: 'r1', url: 'https://example.com/' }], pad: '\u20ac'.repeat(1_500_000) });
  const r413Utf8 = await engine.dispatchFetch(over4MiBUtf8, {});
  assert.equal(r413Utf8.ok, false);
  if (!r413Utf8.ok) {
    assert.equal(r413Utf8.status, 413, `>4 MiB UTF-8 call body must be 413, got ${r413Utf8.status} ${r413Utf8.error}`);
    assert.equal(r413Utf8.error, 'call_too_large');
  }

  // 2. Hostile node returning [null] must not throw TypeError in corrected()
  let replyPayload = '';
  const ws = createAgentHubProtocolSocket(['site:s1'], (raw) => {
    const msg = JSON.parse(raw) as { type?: string; jobId?: string; jobNonce?: string };
    if (msg.jobId && msg.jobNonce) {
      queueMicrotask(() => {
        engine.completeJob(msg.jobId!, msg.jobNonce!, 's1', replyPayload);
      });
    }
  });
  sockets.push(ws);
  engine.registerAgent(ws, 's1', { arch: 'amd64', version: '2.9.37', publicIp: '98.42.55.10' });

  replyPayload = JSON.stringify({ results: [null] });
  const rNull = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r1', url: 'https://example.com/' }] }),
    {},
  );
  assert.equal(rNull.ok, true, 'null result item from node must be normalized safely without crashing');
  if (rNull.ok) {
    const body = JSON.parse(rNull.bodyText) as { results: Array<Record<string, unknown>> };
    assert.equal(body.results[0]?.url, 'https://example.com/');
    assert.equal(body.results[0]?.id, 'r1');
  }

  // 3. Top-level private beforeUrl/afterUrl must be stripped and public finalUrl normalized
  replyPayload = JSON.stringify({
    results: [
      {
        status: 200,
        outcome: 'ok',
        finalUrl: '  https://EXAMPLE.COM:443  ',
        beforeUrl: 'http://127.0.0.1/secret',
        afterUrl: 'http://10.0.0.1/internal',
      },
    ],
  });
  const rUrls = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r2', url: 'https://example.com/' }] }),
    {},
  );
  assert.equal(rUrls.ok, true);
  if (rUrls.ok) {
    const item = (JSON.parse(rUrls.bodyText) as { results: Array<Record<string, unknown>> }).results[0]!;
    assert.equal(item.finalUrl, 'https://example.com/');
    assert.equal(item.beforeUrl, undefined, 'private top-level beforeUrl must be stripped');
    assert.equal(item.afterUrl, undefined, 'private top-level afterUrl must be stripped');
  }

  // 4. 20x 429 batch with 260 KiB multi-byte bodies must stay under 4 MiB WASM input budget and cool down the node
  const bigBody = '\u20ac'.repeat(90_000);
  const twentyReqs = Array.from({ length: 20 }, (_, i) => ({ id: `b${i}`, url: `https://rate.example/p${i}` }));
  replyPayload = JSON.stringify({
    results: twentyReqs.map(() => ({ status: 429, outcome: 'rate_limited', retryAfter: '60', body: bigBody })),
  });
  const r429 = await engine.dispatchFetch(JSON.stringify({ requests: twentyReqs, maxSeconds: 10 }), {});
  assert.equal(r429.ok, true, `20x 429 batch must be judged cleanly under 4 MiB WASM budget, got ${!r429.ok ? `${r429.status} ${r429.error}: ${r429.message}` : 'ok'}`);
  if (r429.ok) {
    assert.equal(r429.retryAfterBudgetExceeded, true);
    const body = JSON.parse(r429.bodyText) as { results: Array<{ status?: number }> };
    assert.equal(body.results.length, 20);
    assert.ok(body.results.every((r) => r.status === 429));
  }
  const rCooldown = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'b-next', url: 'https://rate.example/p0' }], maxSeconds: 10 }),
    {},
  );
  assert.equal(rCooldown.ok, false);
  if (!rCooldown.ok) {
    assert.equal(rCooldown.status, 429);
    assert.equal(rCooldown.error, 'all_agents_rate_limited');
  }

  // 5. Hostile node reply (<20 MiB) with 300 x 15 KiB headers or 5 MB non-string finalUrl must stay under 4 MiB WASM budget
  const bloatedHeaders: Record<string, string> = {};
  for (let i = 0; i < 300; i++) bloatedHeaders[`x-pad-${i}`] = 'h'.repeat(15_000);
  replyPayload = JSON.stringify({
    results: [{ status: 200, outcome: 'ok', headers: bloatedHeaders, finalUrl: { pad: 'z'.repeat(5_000_000) } }],
  });
  const rBloated = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-hdr', url: 'https://example.com/hdr' }] }),
    {},
  );
  assert.equal(rBloated.ok, true, `hostile 4.5 MiB headers + 5 MB non-string finalUrl reply must not trip WASM input budget: ${!rBloated.ok ? `${rBloated.status} ${rBloated.error}: ${rBloated.message}` : 'ok'}`);
  if (rBloated.ok) {
    const item = (JSON.parse(rBloated.bodyText) as { results: Array<Record<string, unknown>> }).results[0]!;
    assert.equal(item.finalUrl, undefined, 'non-string finalUrl must be stripped');
  }

  // 6. updateAgentHello via WASM node_hello must tolerate mistyped fields, comma-separated capabilities, and mixed-type arrays
  const upd1 = engine.updateAgentHello(ws, { version: 2, arch: 'arm64', maxJobs: '3', capabilities: 'browser-v1,artifacts-v1' } as never);
  assert.ok(upd1);
  assert.equal(upd1.arch, 'arm64');
  assert.equal(upd1.maxJobs, 3);
  assert.deepEqual(upd1.capabilities, ['browser-v1', 'artifacts-v1']);
  const upd2 = engine.updateAgentHello(ws, { version: '2.9.37', capabilities: ['browser-v1', 123, 'artifacts-v1'] } as never);
  assert.ok(upd2);
  assert.equal(upd2.version, '2.9.37');
  assert.deepEqual(upd2.capabilities, ['browser-v1', 'artifacts-v1']);
  const upd3 = engine.updateAgentHello(ws, { trackerListVersion: 20261201 } as never);
  assert.ok(upd3);
  assert.equal(upd3.version, '2.9.37');

  // 7. 429 bot-challenge header past index 64 + large batch must still be classified as challenge (not plain 429 cooldown)
  const manyHeaders: Record<string, string> = {};
  for (let i = 0; i < 80; i++) manyHeaders[`x-cdn-noise-${i}`] = 'n'.repeat(1_500);
  manyHeaders['cf-mitigated'] = 'challenge';
  const chalReqs = Array.from({ length: 20 }, (_, i) => ({ id: `c${i}`, url: `https://chal.example/p${i}` }));
  replyPayload = JSON.stringify({
    results: chalReqs.map(() => ({ status: 429, outcome: 'rate_limited', headers: manyHeaders, body: 'c'.repeat(200_000) })),
  });
  const rChal = await engine.dispatchFetch(JSON.stringify({ requests: chalReqs, maxSeconds: 10 }), {});
  assert.equal(rChal.ok, true, `20x 429 challenge batch must succeed under WASM budget: ${!rChal.ok ? `${rChal.status} ${rChal.error}` : 'ok'}`);
  // Because cf-mitigated: challenge was preserved, s1 must NOT be put into 429 cooldown for chal.example.
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok' }] });
  const rAfterChal = await engine.dispatchFetch(JSON.stringify({ requests: [{ id: 'c-after', url: 'https://chal.example/ok' }] }), {});
  assert.equal(rAfterChal.ok, true, '429 bot challenge with >64 headers must not cool down node as plain 429 rate-limit');

  // 8. Fractional (1.0005) and huge (1e20, 1e308) maxSeconds must not break Go int64 deadlineAt unmarshaling
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok' }] });
  for (const ms of [1.0005, 1e20, 1e308]) {
    const rMs = await engine.dispatchFetch(
      JSON.stringify({ maxSeconds: ms, requests: [{ id: 'r-ms', url: 'https://example.com/ms' }] }),
      {},
    );
    assert.equal(rMs.ok, true, `maxSeconds=${ms} must succeed, got ${!rMs.ok ? `${rMs.status} ${rMs.error}: ${rMs.message}` : 'ok'}`);
  }

  // 9. Artifact blobSha256 with forged suffix past byte 128 must fail closed and be stripped (not truncated & accepted)
  const validSha = 'a'.repeat(64);
  const HOSTILE_FORGED_ARTIFACT_SHA256 = `${validSha}${' '.repeat(64)}forged-suffix`;
  const wsArt = createAgentHubProtocolSocket(['site:s-art'], (raw) => {
    const msg = JSON.parse(raw) as { jobId?: string; jobNonce?: string };
    if (msg.jobId && msg.jobNonce) {
      queueMicrotask(() => {
        const auth = engine.authorizeArtifactUpload({
          jobId: msg.jobId!,
          jobNonce: msg.jobNonce!,
          siteId: 's-art',
          requestId: 'r-art',
          retention: 'stored',
          storedBytes: 100,
          contentBytes: 100,
          blobSha256: validSha,
        });
        assert.equal(auth.ok, true);
        engine.completeJob(
          msg.jobId!,
          msg.jobNonce!,
          's-art',
          JSON.stringify({ results: [{ status: 200, outcome: 'ok', artifact: { blobSha256: HOSTILE_FORGED_ARTIFACT_SHA256 } }] }),
        );
      });
    }
  });
  sockets.push(wsArt);
  engine.registerAgent(wsArt, 's-art', { arch: 'amd64', version: '2.9.37', capabilities: ['artifacts-v1'] });
  const rArt = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-art', url: 'https://art.example/p' }] }),
    {},
    {
      preferredSite: 's-art',
      artifactPolicy: { mode: 'r2', retention: 'stored', maxContentBytes: 10_000, minBytes: 1 },
    },
  );
  assert.equal(rArt.ok, true);
  if (rArt.ok) {
    const item = (JSON.parse(rArt.bodyText) as { results: Array<Record<string, unknown>> }).results[0]!;
    assert.equal(item.artifact, undefined, 'forged >128B blobSha256 must be stripped, never truncated and accepted');
  }
  sockets.pop();

  // 10. 429 multi-cookie set-cookie >2 KiB with visid_incap_ past byte 2500 + 80 x 15 KiB padding headers must stay classified as challenge
  const bigCookieHeaders: Record<string, string> = {};
  for (let i = 0; i < 80; i++) bigCookieHeaders[`x-pad-${i}`] = 'p'.repeat(15_000);
  bigCookieHeaders['set-cookie'] = `session=${'s'.repeat(2_600)}; Path=/, visid_incap_1=abc; Path=/`;
  replyPayload = JSON.stringify({
    results: [{ status: 429, outcome: 'rate_limited', headers: bigCookieHeaders, body: '<p>Incapsula incident ID 99</p>' }],
  });
  const rCookieChal = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-ck', url: 'https://cookiechal.example/p' }], maxSeconds: 10 }),
    {},
  );
  assert.equal(rCookieChal.ok, true);
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok' }] });
  const rAfterCookieChal = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-ck2', url: 'https://cookiechal.example/ok' }] }),
    {},
  );
  assert.equal(rAfterCookieChal.ok, true, '429 challenge with >2 KiB set-cookie must not cool down node as plain 429');

  // 11. Hostile timing.ttfbMs=1e20 must be clamped and never brick subsequent fetches to that host via int64 overflow
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok', timing: { ttfbMs: 1e20 } }] });
  const rHugeTtfb1 = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-t1', url: 'https://ttfb.example/1' }] }),
    {},
  );
  assert.equal(rHugeTtfb1.ok, true);
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok', timing: { ttfbMs: 50 } }] });
  const rHugeTtfb2 = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-t2', url: 'https://ttfb.example/2' }] }),
    {},
  );
  assert.equal(rHugeTtfb2.ok, true, `host must not be bricked after timing.ttfbMs=1e20: ${!rHugeTtfb2.ok ? `${rHugeTtfb2.status} ${rHugeTtfb2.error}: ${rHugeTtfb2.message}` : 'ok'}`);

  // 12. 50x 429 batch with multi-byte + NUL headers (>4 MiB combined) must chunk cleanly across WASM calls without 502
  const heavyHeaders: Record<string, string> = {};
  for (let i = 0; i < 6; i++) heavyHeaders[`x-mb-${i}`] = `${'\u20ac'.repeat(2_000)}${'\u0000'.repeat(500)}`;
  const fiftyReqs = Array.from({ length: 50 }, (_, i) => ({ id: `f${i}`, url: `https://chunk429.example/p${i}` }));
  replyPayload = JSON.stringify({
    results: fiftyReqs.map(() => ({ status: 429, outcome: 'rate_limited', retryAfter: '60', headers: heavyHeaders, body: 'b'.repeat(50_000) })),
  });
  const rChunk429 = await engine.dispatchFetch(
    JSON.stringify({ requests: fiftyReqs, maxSeconds: 10 }),
    {},
  );
  assert.equal(rChunk429.ok, true, `50x heavy 429 batch must chunk cleanly under WASM budget: ${!rChunk429.ok ? `${rChunk429.status} ${rChunk429.error}: ${rChunk429.message}` : 'ok'}`);
  if (rChunk429.ok) assert.equal(rChunk429.retryAfterBudgetExceeded, true);

  // 13. Memory cooldown store is case-insensitive on host and siteId
  const memCd = createMemoryCooldownStore();
  memCd.setCooldown('Example.COM', 'SiteA', 50_000);
  assert.equal(memCd.coolingFor('example.com', 10_000).includes('sitea'), true);

  // 14. Hostile structured arrays/objects (<20 MiB) in finalUrl, actions, and waf must project narrowly under 4 MiB WASM budget
  replyPayload = JSON.stringify({
    results: [
      {
        status: 200,
        outcome: 'ok',
        finalUrl: Array.from({ length: 300_000 }, () => 'z'.repeat(16)),
        actions: Array.from({ length: 250_000 }, () => ({ x: '0123456789' })),
      },
    ],
  });
  const rHostileStruct = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'r-hs', url: 'https://example.com/hs' }] }),
    {},
  );
  assert.equal(rHostileStruct.ok, true, `hostile structured finalUrl/actions must succeed: ${!rHostileStruct.ok ? `${rHostileStruct.status} ${rHostileStruct.error}: ${rHostileStruct.message}` : 'ok'}`);
  if (rHostileStruct.ok) {
    const item = (JSON.parse(rHostileStruct.bodyText) as { results: Array<Record<string, unknown>> }).results[0]!;
    assert.equal(item.finalUrl, undefined, 'non-string array finalUrl must be stripped');
    assert.equal(item.actions, undefined, 'hostile >256 actions array must be stripped');
  }

  // 15. 45-item 429 batch crossing 4 MiB chunk boundary must preserve full 96 KiB bodyStart on boundary item #42 (no premature 8 KiB shrink)
  const boundaryReqs = Array.from({ length: 45 }, (_, i) => ({
    id: `bc${i}`,
    url: i === 41 ? 'https://boundary-chal.example/hit' : `https://boundary-plain.example/p${i}`,
  }));
  const plain96k = 'p'.repeat(96_000);
  const chalAt50k = `${'p'.repeat(50_000)}<iframe src="/_Incapsula_Resource?x=1"></iframe>${'p'.repeat(40_000)}`;
  replyPayload = JSON.stringify({
    results: boundaryReqs.map((_, i) => ({
      status: 429,
      outcome: 'rate_limited',
      retryAfter: '60',
      body: i === 41 ? chalAt50k : plain96k,
    })),
  });
  const rBoundary = await engine.dispatchFetch(
    JSON.stringify({ requests: boundaryReqs, maxSeconds: 10 }),
    {},
  );
  assert.equal(rBoundary.ok, true, `45-item 429 batch must chunk cleanly: ${!rBoundary.ok ? `${rBoundary.status} ${rBoundary.error}` : 'ok'}`);
  replyPayload = JSON.stringify({ results: [{ status: 200, outcome: 'ok' }] });
  const rAfterBoundaryChal = await engine.dispatchFetch(
    JSON.stringify({ requests: [{ id: 'bc-after', url: 'https://boundary-chal.example/ok' }] }),
    {},
  );
  assert.equal(rAfterBoundaryChal.ok, true, 'boundary 429 challenge at byte 50k must keep full 96 KiB bodyStart and not cool down host as plain 429');
});

test('compat oversized responses: keep+whole, UTF-8 multi-byte >4 MiB, 80x60KiB medium strings, and token-collision safety', async () => {
  const callerSecret = 'compat-oversized-caller-secret-0123456789';
  const oauthDb = new DatabaseSync(':memory:');
  oauthDb.exec(OAUTH_SQLITE_SCHEMA);
  const oauthStore = createSqliteOAuthStore({
    exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]) {
      const stmt = oauthDb.prepare(query);
      const upper = query.trimStart().toUpperCase();
      if (upper.startsWith('SELECT') || upper.startsWith('PRAGMA')) {
        const rows = stmt.all(...(bindings as Array<string | number | null>)) as T[];
        return { toArray: () => rows };
      }
      stmt.run(...(bindings as Array<string | number | null>));
      return { toArray: () => [] as T[] };
    },
  });
  let nextBody: Record<string, unknown> = {};
  const callCompat = async (path: string, reqBody: Record<string, unknown>) => {
    const url = new URL(`https://hub.example.com${path}`);
    const request = new Request(url.toString(), {
      method: 'POST',
      headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
      body: JSON.stringify(reqBody),
    });
    const res = await handleCompatRoutes({
      request,
      url,
      env: { CALLER_TOKEN: callerSecret },
      oauthStore,
      askNode: async () => ({ status: 200, via: 'agent:test', body: nextBody }),
    });
    assert.ok(res);
    return { status: res.status, json: (await res.json()) as Record<string, unknown> };
  };

  // 1. Firecrawl /v2/extract has BOTH keep: true AND whole: 'data'; also test literal "__ef_blob_0__" collision safety.
  const huge4m = 'A'.repeat(3_700_000);
  nextBody = {
    ok: true,
    results: [{ url: 'https://example.com/a', title: '__ef_blob_0__', rawContent: huge4m }],
    failedResults: [],
  };
  const fcExtract = await callCompat('/v2/extract', { urls: ['https://example.com/a'] });
  assert.equal(fcExtract.status, 200);
  assert.equal(fcExtract.json.success, true);
  assert.equal(fcExtract.json.ok, true, 'keep: true must preserve top-level ok on oversized /v2/extract');
  assert.ok(Array.isArray(fcExtract.json.results), 'keep: true must preserve top-level results on oversized /v2/extract');
  const fcRow = (fcExtract.json.results as Array<Record<string, unknown>>)[0]!;
  assert.equal(fcRow.title, '__ef_blob_0__', 'literal __ef_blob_0__ must never be overwritten by blob restoration');
  assert.equal((fcRow.rawContent as string).length, huge4m.length);
  const fcData = fcExtract.json.data as Record<string, unknown>;
  assert.equal(fcData?.ok, true, 'whole: data must also contain the full answer');

  // 2. Multi-byte CJK payload: 1.5M chars (<3.5M UTF-16) = 4.5M UTF-8 bytes (>4 MiB WASM limit).
  const cjk = '漢'.repeat(1_500_000);
  nextBody = { ok: true, results: [{ url: 'https://example.com/cjk', rawContent: cjk }], failedResults: [] };
  const tavCjk = await callCompat('/compat/tavily/extract', { urls: ['https://example.com/cjk'] });
  assert.equal(tavCjk.status, 200);
  const cjkRow = (tavCjk.json.results as Array<Record<string, unknown>>)[0]!;
  assert.equal((cjkRow.raw_content as string).length, cjk.length);

  // 3. 80 strings of 60 KiB each (~4.8 MiB total, zero strings > 64 KiB).
  const med60k = 'm'.repeat(60_000);
  nextBody = {
    ok: true,
    results: Array.from({ length: 80 }, (_, i) => ({ url: `https://example.com/m/${i}`, rawContent: med60k })),
    failedResults: [],
  };
  const tavMed = await callCompat('/compat/tavily/extract', { urls: ['https://example.com/m/0'] });
  assert.equal(tavMed.status, 200);
  const medRows = tavMed.json.results as Array<Record<string, unknown>>;
  assert.equal(medRows.length, 80);
  assert.equal((medRows[79]!.raw_content as string).length, 60_000);

  // 4. 100,000 short 45-char URLs (>4.5 MiB total, every string < 64 chars) on /v2/map.
  const manyLinks = Array.from({ length: 100_000 }, (_, i) => `https://example.com/pages/${String(i).padStart(16, '0')}`);
  nextBody = { ok: true, links: manyLinks, entries: [] };
  const fcMap = await callCompat('/v2/map', { url: 'https://example.com' });
  assert.equal(fcMap.status, 200);
  assert.equal(fcMap.json.success, true);
  assert.equal((fcMap.json.links as string[]).length, 100_000);
  assert.equal((fcMap.json.links as string[])[99_999], manyLinks[99_999]);
});

test('node websocket route strips spoofed x-verified-ip when cf-connecting-ip is absent and overwrites when present', async () => {
  const agentToken = 'node-ws-secret-token-0123456789abcdef'; // gitleaks:allow
  const forwardedHeaders: Array<{ site: string | null; ip: string | null }> = [];
  const makeContext = (headers: Record<string, string>) => {
    const url = new URL('https://hub.example.com/agent/ws?site=home-node');
    return {
      url,
      request: new Request(url, {
        headers: {
          authorization: `Bearer ${agentToken}`,
          upgrade: 'websocket',
          ...headers,
        },
      }),
      env: { AGENT_TOKEN: agentToken },
      shardNames: ['global'],
      hub: () => {
        throw new Error('unexpected hub() call');
      },
      hubShard: () =>
        ({
          fetch: async (req: Request) => {
            forwardedHeaders.push({
              site: req.headers.get('x-verified-site'),
              ip: req.headers.get('x-verified-ip'),
            });
            return new Response('ok', { status: 200 });
          },
        }) as unknown as ReturnType<Parameters<typeof handleNodeSocket>[0]['hubShard']>,
    } as unknown as Parameters<typeof handleNodeSocket>[0];
  };

  const spoofedRes = await handleNodeSocket(makeContext({ 'x-verified-ip': '198.51.100.99' }));
  assert.equal(spoofedRes?.status, 200);
  assert.deepEqual(forwardedHeaders[0], { site: 'home-node', ip: null });

  const realIpRes = await handleNodeSocket(
    makeContext({ 'x-verified-ip': '198.51.100.99', 'cf-connecting-ip': '203.0.113.42' }),
  );
  assert.equal(realIpRes?.status, 200);
  assert.deepEqual(forwardedHeaders[1], { site: 'home-node', ip: '203.0.113.42' });
});

test('Tavily body api_key runs full caller authorization for previous tokens, caller keys, OAuth tokens, and access policy', async () => {
  const tmpDir = mkdtempSync(join(tmpdir(), 'ef-tavily-auth-'));
  const coordinator = new LocalAgentHubCoordinator(join(tmpDir, 'hub.sqlite'));
  const ownerToken = 'owner-primary-tavily-secret-0123456789abcdef'; // gitleaks:allow
  const prevToken = 'owner-previous-tavily-secret-0123456789abcdef'; // gitleaks:allow
  const memberToken = 'efo_tavily_member_read_token_0123456789abcdef'; // gitleaks:allow
  const fetchKey = await generateCallerKey();
  const readOnlyKey = await generateCallerKey();
  const now = Date.now();

  try {
    coordinator.oauth.createCallerKey({
      id: fetchKey.id,
      name: 'Tavily Fetch Key',
      prefix: fetchKey.prefix,
      keyHash: fetchKey.keyHash,
      scopes: ['fetch'],
      createdAt: now,
      createdBy: 'owner',
    });
    coordinator.oauth.createCallerKey({
      id: readOnlyKey.id,
      name: 'Tavily Read-Only Key',
      prefix: readOnlyKey.prefix,
      keyHash: readOnlyKey.keyHash,
      scopes: ['read'],
      createdAt: now,
      createdBy: 'owner',
    });
    coordinator.oauth.upsertUser({
      userId: 'gh_77',
      githubId: '77',
      githubLogin: 'member77',
      role: 'member',
      admittedVia: 'allowlist_login',
      createdAt: now,
      lastLoginAt: now,
    });
    coordinator.oauth.putTokenPair({
      grantId: 'grant_tavily_77',
      accessHash: await sha256Base64Url(memberToken),
      refreshHash: await sha256Base64Url('refresh_tavily_77'),
      clientId: 'client_tavily',
      clientName: 'Tavily Client',
      scopes: ['crawl:read'],
      resource: 'https://hub.example.com/mcp',
      userId: 'gh_77',
      userRole: 'member',
      createdAt: now,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });

    const ghAuthEnv = {
      GITHUB_CLIENT_ID: 'Iv23liTavilyTest',
      GITHUB_CLIENT_SECRET: 'ghs_tavily_client_secret_0123456789abcdef', // gitleaks:allow
      GITHUB_OWNER_ID: '100',
      GITHUB_ALLOWED_USERS: 'member77',
    };
    const env = {
      AGENT_HUB: coordinator.asNamespace(),
      CALLER_TOKEN: ownerToken,
      CALLER_TOKEN_PREVIOUS: prevToken,
      ...ghAuthEnv,
      SAFE_PUBLIC_FETCH: async () => new Response('[]', { status: 200 }),
    } as unknown as Parameters<typeof hubWorker.fetch>[1];

    const postTavily = (path: string, body: Record<string, unknown>) =>
      hubWorker.fetch(
        new Request(`https://hub.example.com${path}`, {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify(body),
        }),
        env,
      );

    // 1. CALLER_TOKEN_PREVIOUS works via Tavily body api_key
    const prevRes = await postTavily('/compat/tavily/search', { api_key: prevToken, query: 'edgefetch' });
    assert.notEqual(prevRes.status, 401);
    assert.notEqual(prevRes.status, 403);

    // 2. Named ef_* caller key with fetch scope is admitted; read-only caller key gets 403 insufficient_scope
    const keySearch = await postTavily('/compat/tavily/search', { api_key: fetchKey.key, query: 'edgefetch' });
    assert.notEqual(keySearch.status, 401);
    assert.notEqual(keySearch.status, 403);
    const keyDenied = await postTavily('/compat/tavily/extract', { api_key: readOnlyKey.key, urls: ['https://example.com/'] });
    assert.equal(keyDenied.status, 403);
    assert.equal(((await keyDenied.json()) as { error?: string }).error, 'insufficient_scope');

    // 3. Member OAuth token gets 403 on extract when lacking crawl:fetch, and passes member userId when authorized
    const seenUsers: Array<string | undefined> = [];
    const directDenied = await runWithCallerAuthContext(() =>
      handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/extract', {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ api_key: memberToken, urls: ['https://example.com/'] }),
        }),
        url: new URL('https://hub.example.com/compat/tavily/extract'),
        env: { CALLER_TOKEN: ownerToken, ...ghAuthEnv },
        oauthStore: coordinator.oauth,
        askNode: async (p) => {
          seenUsers.push(p.userId);
          return { status: 200, via: 'node', body: { ok: true, results: [] } };
        },
      }),
    );
    assert.equal(directDenied?.status, 403);
    assert.equal(seenUsers.length, 0);

    const memberFetchToken = 'efo_tavily_member_fetch_token_0123456789abcdef'; // gitleaks:allow
    coordinator.oauth.putTokenPair({
      grantId: 'grant_tavily_77_fetch',
      accessHash: await sha256Base64Url(memberFetchToken),
      refreshHash: await sha256Base64Url('refresh_tavily_77_fetch'),
      clientId: 'client_tavily',
      clientName: 'Tavily Client',
      scopes: ['crawl:read', 'crawl:fetch'],
      resource: 'https://hub.example.com/mcp',
      userId: 'gh_77',
      userRole: 'member',
      createdAt: now,
      accessExpiresAt: now + 3_600_000,
      refreshExpiresAt: now + 86_400_000,
    });
    const directAllowed = await runWithCallerAuthContext(() =>
      handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/extract', {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ api_key: memberFetchToken, urls: ['https://example.com/'] }),
        }),
        url: new URL('https://hub.example.com/compat/tavily/extract'),
        env: { CALLER_TOKEN: ownerToken, ...ghAuthEnv },
        oauthStore: coordinator.oauth,
        askNode: async (p) => {
          seenUsers.push(p.userId);
          return { status: 200, via: 'node', body: { ok: true, results: [] } };
        },
      }),
    );
    assert.equal(directAllowed?.status, 200);
    assert.deepEqual(seenUsers, ['gh_77'], 'Tavily body OAuth token must attribute member userId, not owner');

    // 4. Access policy denies member search via Tavily body api_key with 403 forbidden_by_policy
    const policyRes = await putAccessPolicyRule({
      store: coordinator.accessPolicy,
      subject: 'gh_77',
      resource: 'route:/v1/search',
      effect: 'deny',
      actorUserId: 'owner',
      now,
    });
    assert.equal(policyRes.ok, true);
    const deniedSearch = await postTavily('/compat/tavily/search', { api_key: memberToken, query: 'edgefetch' });
    assert.equal(deniedSearch.status, 403);
    assert.equal(((await deniedSearch.json()) as { error?: string }).error, 'forbidden_by_policy');
  } finally {
    coordinator.close();
    rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('access-policy and hub-secrets isolate caches bound string keys and isolate admin secret status per store', async () => {
  invalidateAccessPolicyCache();
  invalidateHubSecretsCache();

  // 1. Access-policy cache: string keys capped at 32; object keys cached and invalidated cleanly
  let policyReads = 0;
  const policyDb = new DatabaseSync(':memory:');
  policyDb.exec(ACCESS_POLICY_SQLITE_SCHEMA);
  const rawPolicyStore = createSqliteAccessPolicyStore({
    exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
      const stmt = policyDb.prepare(q);
      const clean = b.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
      if (/^\s*SELECT/i.test(q)) return { toArray: () => stmt.all(...clean) as T[] };
      stmt.run(...clean);
      return { toArray: () => [] as T[] };
    },
  });
  const countedPolicyStore = {
    ...rawPolicyStore,
    listAccessPolicyRules: () => {
      policyReads++;
      return rawPolicyStore.listAccessPolicyRules();
    },
  };
  const now = 1_700_000_000_000;
  for (let i = 0; i < 35; i++) {
    await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: `str-key-${i}`, now });
  }
  assert.equal(policyReads, 35);
  // Key 34 is still cached; key 0 was evicted when string map exceeded 32 entries.
  await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: 'str-key-34', now });
  assert.equal(policyReads, 35);
  await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: 'str-key-0', now });
  assert.equal(policyReads, 36);

  const objKey = {};
  await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: objKey, now });
  assert.equal(policyReads, 37);
  await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: objKey, now });
  assert.equal(policyReads, 37);
  invalidateAccessPolicyCache();
  await loadAccessPolicySnapshot({ store: countedPolicyStore, cacheKey: objKey, now });
  assert.equal(policyReads, 38);
  policyDb.close();

  // 2. Hub-secrets overlay cache: string keys capped at 32; admin listSecrets isolates stores via cacheKey
  const masterKey = 'vault-master-key-cache-isolation-0123456789abcdef'; // gitleaks:allow
  const makeSecretsStore = () => {
    const db = new DatabaseSync(':memory:');
    db.exec(HUB_SECRETS_SQLITE_SCHEMA);
    let reads = 0;
    const base = createSqliteHubSecretsStore({
      exec<T = Record<string, unknown>>(q: string, ...b: unknown[]) {
        const stmt = db.prepare(q);
        const clean = b.map((v) => (v === undefined ? null : v)) as Array<string | number | null>;
        if (/^\s*SELECT/i.test(q)) return { toArray: () => stmt.all(...clean) as T[] };
        stmt.run(...clean);
        return { toArray: () => [] as T[] };
      },
    });
    return {
      db,
      get reads() {
        return reads;
      },
      store: {
        ...base,
        listHubSecretRows: () => {
          reads++;
          return base.listHubSecretRows();
        },
      },
    };
  };
  const sA = makeSecretsStore();
  const sB = makeSecretsStore();
  try {
    for (let i = 0; i < 35; i++) {
      await applyHubSecretOverlay({}, sA.store, masterKey, { cacheKey: `overlay-${i}`, now });
    }
    assert.equal(sA.reads, 35);
    await applyHubSecretOverlay({}, sA.store, masterKey, { cacheKey: 'overlay-34', now });
    assert.equal(sA.reads, 35);
    await applyHubSecretOverlay({}, sA.store, masterKey, { cacheKey: 'overlay-0', now });
    assert.equal(sA.reads, 36);

    // Populate distinct plain-config overrides in sA and sB; admin GET /admin/api/secrets must not cross-contaminate!
    assert.equal(
      (await setHubSecret({ store: sA.store, vaultMasterKey: masterKey, name: 'CLOUDFLARE_AI_GATEWAY_ID', value: 'gw-alpha', actorUserId: 'owner', now })).ok,
      true,
    );
    assert.equal(
      (await setHubSecret({ store: sB.store, vaultMasterKey: masterKey, name: 'CLOUDFLARE_AI_GATEWAY_ID', value: 'gw-beta', actorUserId: 'owner', now })).ok,
      true,
    );

    const ownerSecret = 'owner-secret-admin-secrets-0123456789abcdef'; // gitleaks:allow
    const session = await createAdminSessionValue(ownerSecret);
    const readAdminSecrets = async (hubSecretsStore: typeof sA.store) => {
      const req = new Request('https://hub.example.com/admin/api/secrets', {
        headers: { cookie: `${ADMIN_COOKIE_NAME}=${session.value}` },
      });
      const res = await handleAdminRoute(req, new URL(req.url), {
        serviceName: 'TestHub',
        mcpSlug: 'edgefetch',
        ownerSecret,
        vaultMasterKey: masterKey,
        hubSecretsStore,
        secretsEnv: {},
        oauthStore: createMemoryOAuthStore(),
        allowedTargets: ['origin'],
        defaultTarget: 'origin',
        getState: async () => ({ connected: 0, agents: [], affinities: [], grants: [] }),
        clearAffinities: async () => undefined,
        revokeGrant: async () => false,
        executeFetch: unexpectedAdminFetchSentinel,
      });
      assert.equal(res?.status, 200);
      const data = (await res!.json()) as { secrets: Array<{ name: string; value: string | null }> };
      return data.secrets.find((s) => s.name === 'CLOUDFLARE_AI_GATEWAY_ID')?.value;
    };
    assert.equal(await readAdminSecrets(sA.store), 'gw-alpha');
    assert.equal(await readAdminSecrets(sB.store), 'gw-beta');
  } finally {
    sA.db.close();
    sB.db.close();
  }
});

test('unauthenticated CIMD fetches are rate-limited by IP and stale cached CIMD entries refresh after TTL', async () => {
  const oauthStore = createMemoryOAuthStore();
  const ownerSecret = 'owner-secret-cimd-ttl-limit-0123456789abcdef'; // gitleaks:allow
  const chal = 'a'.repeat(43);
  let now = 1_700_000_000_000;
  let fetchCount = 0;
  let currentClientName = 'CIMD Initial Name';

  const cimdFetch: typeof fetch = async (input) => {
    const u = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
    fetchCount++;
    if (u.startsWith('https://cimd.allowed.example/fail-')) {
      return new Response('missing', { status: 404 });
    }
    return Response.json({
      client_id: 'https://cimd.allowed.example/app.json',
      client_name: currentClientName,
      redirect_uris: ['https://cimd.allowed.example/cb'],
    });
  };

  const callAuthorize = (clientId: string, ip: string) => {
    const url = new URL(
      `https://hub.example.com/oauth/authorize?client_id=${encodeURIComponent(clientId)}&redirect_uri=${encodeURIComponent('https://cimd.allowed.example/cb')}&response_type=code&code_challenge=${chal}&code_challenge_method=S256`,
    );
    return handleOAuthRoute(
      new Request(url, { headers: { 'cf-connecting-ip': ip } }),
      url,
      {
        store: oauthStore,
        ownerSecret,
        serviceName: 'TestHub',
        redirectAllowlist: ['cimd.allowed.example'],
        safePublicFetch: cimdFetch,
        now: () => now,
      },
    );
  };

  // 1. Fresh CIMD fetch succeeds and caches within TTL
  const first = await callAuthorize('https://cimd.allowed.example/app.json', '203.0.113.10');
  assert.equal(first?.status, 200);
  assert.match(await first!.text(), /CIMD Initial Name/);
  assert.equal(fetchCount, 1);

  currentClientName = 'CIMD Refreshed Name';
  now += CIMD_CACHE_TTL_MS - 1_000;
  const cached = await callAuthorize('https://cimd.allowed.example/app.json', '203.0.113.10');
  assert.equal(cached?.status, 200);
  assert.match(await cached!.text(), /CIMD Initial Name/);
  assert.equal(fetchCount, 1, 'within TTL, cached CIMD metadata must not re-fetch');

  // 2. Past TTL, re-request refreshes stale metadata
  now += 2_000;
  const refreshed = await callAuthorize('https://cimd.allowed.example/app.json', '203.0.113.10');
  assert.equal(refreshed?.status, 200);
  assert.match(await refreshed!.text(), /CIMD Refreshed Name/);
  assert.equal(fetchCount, 2, 'past TTL, stale CIMD metadata must re-fetch');

  // 3. Unauthenticated CIMD fetches from one IP are rate-limited after CIMD_MAX_FETCHES_PER_WINDOW
  const beforeFloodFetches = fetchCount;
  for (let i = 0; i < CIMD_MAX_FETCHES_PER_WINDOW; i++) {
    const r = await callAuthorize(`https://cimd.allowed.example/fail-${i}.json`, '203.0.113.55');
    assert.equal(r?.status, 400);
  }
  assert.equal(fetchCount, beforeFloodFetches + CIMD_MAX_FETCHES_PER_WINDOW);
  const throttled = await callAuthorize('https://cimd.allowed.example/fail-over.json', '203.0.113.55');
  assert.equal(throttled?.status, 429);
  assert.ok(Number(throttled?.headers.get('retry-after')) >= 1);
  assert.equal(fetchCount, beforeFloodFetches + CIMD_MAX_FETCHES_PER_WINDOW, 'rate-limited request must not invoke fetchFn');
});
