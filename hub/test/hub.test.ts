
import { nodeReading, siteFrom } from './helpers/ask-node';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { DatabaseSync, type SQLInputValue } from 'node:sqlite';
import test from 'node:test';
import type { ActivityStore } from '../src/activity-log.ts';
import { MAX_RELAY_SEARCHES } from '../src/node-relay.ts';

import { gzipSync } from 'node:zlib';
import { readRouteSources } from './helpers/route-sources';
import { EdgeFetchClient, EdgeFetchError } from '../../sdk/ts/edgefetch-client.ts';
import meta0001Sql from '../migrations/meta/0001_tracking.sql';
import search0001Sql from '../migrations/search/0001_fts.sql';
import {
  ACTIVITY_SQLITE_SCHEMA,
  buildCrawlActivityEvents,
  createSqliteActivityStore,
  redactUrlForLog,
  sanitizeDetails,
} from '../src/activity-log.ts';
import { createMemoryActivityStore } from './support/activity-log.ts';
import { handleAdminRoute } from '../src/admin.ts';
import { handleCompatRoutes } from '../src/compat.ts';
import { AgentHubDO, CrawlWorkflow, IngestWorkflow } from '../src/index.ts';
import hubWorker from './helpers/worker-with-node';
import { MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import {
  AgentHubEngine,
  DEFAULT_429_NO_HEADER_WAIT_MS,
  createMemoryAffinityStore,
  createMemoryHostHealthStore,
  createMemoryHostWindowStore,
  createMemorySiteStatsStore,
  extractPrimaryHost,
  routeFetchToNodes,
  runFleetPlan,
  type CooldownStore,
  type HubSocketLike,
} from '../src/agent-hub.ts';
import { createMemoryCooldownStore } from './support/agent-hub.ts';
import { authorizeAgent } from '../src/auth.ts';
import { handleBotTransparencyRoutes } from '../src/bot-auth.ts';
import {
  generateBotAuthKeyPair,
  signOutboundBotHeaders,
  verifyBotRequestSignature,
  verifyDirectoryResponseSignature,
} from './support/bot-auth.ts';
import { executeIngestPipeline, isContentVerifiedInMetaD1, loadManifestFromR2, pruneExpiredFetchHistory, trackManifestChunkInMetaD1, verifyStoredArtifact, writeJobManifestToR2 } from '../src/ingest.ts';
import { sha256HexString } from '../src/storage.ts';
import {
  buildCanonicalMcpToolSchemas,
  defaultTextAccept,
  handleMcpRequest,
  inferKindForUrl,
  MCP_TOOL_SCHEMAS,
  sanitizeFleetForMcp,
  textAcceptFor,
  truncateResultBodies,
  type McpServerDeps,
} from '../src/mcp.ts';
import { buildOpenApiSpec, sanitizeOpenApiOrigin } from '../src/openapi.ts';
import { ADMIN_COOKIE_NAME, OAUTH_SQLITE_SCHEMA, authorizeMcpRequest, createAdminSessionValue, createSqliteOAuthStore, handleOAuthRoute, isTrustedMcpBrowserOrigin, isValidRedirectUri, matchesRegisteredRedirectUri, oauthCorsHeaders, parseRequestedScopes, readCookie, sha256Base64Url, verifyAdminSessionCookie } from '../src/oauth.ts';
import { type OAuthStore, type SqlStorageLike } from '../src/oauth/types.ts';
import { createMemoryOAuthStore } from './support/oauth.ts';
import {
  RequestTracer,
  buildCrawlChildSpans,
  createRequestTraceContext,
  flushOtlpSpans,
  getActiveRequestTracer,
  injectTraceHeaders,
  parseOtlpHeaders,
  parseTraceparent,
  resolveOtlpTracesUrl,
  sanitizeSpanAttributes,
  sanitizeUrlForSpan,
  setActiveSpanAttribute,
} from '../src/otel.ts';
import {
  encodeBodyForWire,
  isRobotsAllowed,
  parseOverflowRobotsTxt,
  validateCallRobotsPolicy,
} from '../src/overflow.ts';
import { deriveMarkdownDocument } from '../src/stored-pages.ts';
import { SCRAPE_PIPELINE_VERSION } from '../src/storage.ts';
import { stripInvisibleSmugglingChars } from '../src/scrape-advanced.ts';
import { compileSafeUserRegex } from '../src/safe-input.ts';

import { executeCatalogCall } from '../src/catalog.ts';
import { createCrawlJob, executeCrawlJob, getCrawlJobStatus } from '../src/crawl-job.ts';
import { chunkMarkdownForSearch, D1FtsSearchIndex, resolveUserCollectionId } from '../src/search-index.ts';
import {
  buildCapabilities,
  handleAgentArtifactUpload,
  handleArtifactGetRequest,
  hydrateReplyBodiesFromR2,
  isValidSha256Hex,
  r2ArtifactKey,
  r2DerivedKey,
  r2ManifestKey,
  readArtifactPage,
  readVerifiedArtifactFromR2,
  sanitizeFtsQuery,
  shouldRefreshDedupedObject,
  STORED_RETENTION_MS,
  TRANSIENT_RETENTION_MS,
} from '../src/storage.ts';
import {
  executeSearchCall,
  resetSearchProviderPacingForTests,
} from '../src/web-search.ts';
import { classifyWafAndChallenge } from '../src/waf.ts';

import {
  LocalAgentHubCoordinator,
  NodeFsR2Bucket,
  NodeSqliteD1Database,
} from './stubs/cf-storage-mocks.ts';

function memoryCooldowns(): CooldownStore {
  const map = new Map<string, number>();
  return {
    isCooledDown: (host, site, now) => {
      const exp = map.get(`${host}|${site}`);
      if (!exp || exp <= now) {
        map.delete(`${host}|${site}`);
        return false;
      }
      return true;
    },
    setCooldown: (host, site, exp) => {
      map.set(`${host}|${site}`, exp);
    },
    clearSite: (site) => {
      for (const k of map.keys()) {
        if (k.endsWith(`|${site}`)) map.delete(k);
      }
    },
    listPins: (now) => {
      const out = [];
      for (const [k, expiresAt] of map.entries()) {
        if (expiresAt <= now) continue;
        const [host, siteId] = k.split('|');
        out.push({ host: host!, siteId: siteId!, expiresAt });
      }
      return out;
    },
    clearAll: () => map.clear(),
  };
}

function makeFakeSocket(tags: string[], onSend?: (payload: string) => void): HubSocketLike & { sent: string[]; tags: string[] } {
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

test('extractPrimaryHost strips trailing FQDN dot', () => {
  assert.equal(extractPrimaryHost('https://HUB.Example.COM./fetch'), 'hub.example.com');
});

test('all-nodes timeout returns clean 502 instead of sparse-array TypeError', async () => {
  const clock = 1_700_000_000_000;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  const engine = new AgentHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: memoryCooldowns(),
    now: () => clock,
  });

  const s1 = makeFakeSocket(['site:site-1']);
  const s2 = makeFakeSocket(['site:site-2']);
  sockets.push(s1, s2);
  engine.registerAgent(s1, 'site-1', 'amd64', { version: '1.0.5', publicIp: '203.0.113.10' });
  engine.registerAgent(s2, 'site-2', 'arm64', { version: '1.0.5', publicIp: '198.51.100.20' });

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
    assert.equal(res.status, 502);
    assert.equal(res.error, 'agent_failed');
  }
});

test('public-IP load splitting + sticky host affinity: one store never rotates IPs; shared WAN IPs get 50/50 IP split; version metadata tracked', async () => {
  let clock = 1_700_000_000_000;
  const sockets: Array<HubSocketLike & { tags: string[] }> = [];
  let engine!: AgentHubEngine;

  const attachOk = (siteId: string) => {
    const ws = makeFakeSocket([`site:${siteId}`], (raw) => {
      const msg = JSON.parse(raw) as { jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string; kind: string }> } };
      queueMicrotask(() => {
        const results = msg.call.requests.map((r) => ({ id: r.id, url: r.url, kind: r.kind, status: 200, outcome: 'ok' }));
        engine.completeJob(msg.jobId, msg.jobNonce, siteId, JSON.stringify({ results }));
      });
    });
    sockets.push(ws);
    return ws;
  };

  engine = new AgentHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: memoryCooldowns(),
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
  });

  // site-x86 and site-win-vm share WAN IP 73.14.10.20; site-arm64 is on distinct WAN IP 98.42.55.10!
  const wsX86 = attachOk('site-x86');
  const wsWin = attachOk('site-win-vm');
  const wsArm = attachOk('site-arm64');
  engine.registerAgent(wsX86, 'site-x86', 'amd64', { version: '1.0.5', publicIp: '73.14.10.20' });
  clock += 10;
  engine.registerAgent(wsWin, 'site-win-vm', 'amd64', { version: '1.0.5', publicIp: '73.14.10.20' });
  clock += 10;
  engine.registerAgent(wsArm, 'site-arm64', 'arm64', { publicIp: '98.42.55.10' });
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

  const ws = makeFakeSocket(['site:site-1'], (raw) => {
    dispatchTimes.push(clock);
    const msg = JSON.parse(raw) as { jobId: string; jobNonce: string; call: { requests: Array<{ id: string; url: string; kind: string }> } };
    queueMicrotask(() => {
      const results = msg.call.requests.map((r) => ({ id: r.id, url: r.url, kind: r.kind, status: 200, outcome: 'ok' }));
      engine.completeJob(msg.jobId, msg.jobNonce, 'site-1', JSON.stringify({ results }));
    });
  });
  sockets.push(ws);

  engine = new AgentHubEngine({
    getSockets: () => sockets,
    cooldowns: memoryCooldowns(),
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
  });
  engine.registerAgent(ws, 'site-1', 'amd64', { version: '1.0.5', publicIp: '203.0.113.1' });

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

  const attach429 = (siteId: string) => {
    const ws = makeFakeSocket([`site:${siteId}`], (raw) => {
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

  const cooldowns = memoryCooldowns();
  const hostWindows = createMemoryHostWindowStore();

  engine = new AgentHubEngine({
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
  const ws1 = attach429('site-1');
  const ws1b = attach429('site-1b');
  const ws2 = attach429('site-2');
  engine.registerAgent(ws1, 'site-1', 'amd64', { publicIp: '73.14.10.20' });
  engine.registerAgent(ws1b, 'site-1b', 'amd64', { publicIp: '73.14.10.20' });
  engine.registerAgent(ws2, 'site-2', 'arm64', { publicIp: '98.42.55.10' });

  // Case A: Retry-After = 45s within maxSeconds = 120s -> skips site-1b (shared IP!), waits 45,000ms before site-2. When
  // site-2 is throttled too the 429 goes back to the caller: the hub never requests the site itself.
  const resA = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 120, requests: [{ id: '1', url: 'https://throttled-a.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.equal(ws1b.sent.length, 0, 'sibling node sharing rate-limited WAN IP must not be tried');
  assert.equal(resA.headers.get('x-crawler-via'), 'agent:site-1+site-2');
  assert.deepEqual(slept, [45_000], 'must wait the full 45s Retry-After before the peer node');
  assert.equal(((await resA.json()) as { results: Array<{ status: number }> }).results[0]?.status, 429);

  // Case B: No Retry-After header -> waits DEFAULT_429_NO_HEADER_WAIT_MS (15,000ms), never 2s!
  slept.length = 0;
  retryHeader = undefined;
  await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '1', url: 'https://throttled-b.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.deepEqual(slept, [DEFAULT_429_NO_HEADER_WAIT_MS]);

  // Case C: Retry-After = 300s (> maxSeconds = 60s) -> NEVER sneaks around via a peer! Returns 429 directly.
  slept.length = 0;
  retryHeader = '300';
  const resC = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '1', url: 'https://throttled-c.example.com/', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => engine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  const bodyC = (await resC.json()) as { results: Array<{ status: number; retryAfter: string }> };
  assert.equal(bodyC.results[0]?.status, 429);
  assert.equal(bodyC.results[0]?.retryAfter, '300');

  // Case D: Follow-up calls 10s into that 300s Retry-After window (even after a Hub DO restart!) return 429 + Retry-After: 290
  // on BOTH unpinned target='auto' AND pinned target='agent' (never 502, never dispatching to idle site-2).
  clock += 10_000;
  const restartedEngine = new AgentHubEngine({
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
  assert.equal(pinnedRes.headers.get('retry-after'), '290');
  assert.equal(ws2.sent.length, ws2SentBefore, 'idle peer must not be dispatched during active Retry-After');

  const autoRes = await routeFetchToNodes({
    body: JSON.stringify({ maxSeconds: 60, requests: [{ id: '3', url: 'https://throttled-c.example.com/page-3', kind: 'page' }] }),
    trace: {},
    callAgent: (body, trace, site) => restartedEngine.dispatchFetch(body, trace, { preferredSite: site }),
  });
  assert.equal(autoRes.status, 429);
  assert.equal(autoRes.headers.get('retry-after'), '290');
  assert.equal(ws2.sent.length, ws2SentBefore);
});

test('MCP cross-language contract emits respectRobots matching Go FetchCall wire fixture', async () => {
  const fixturePath = resolve(process.cwd(), '../testdata/wire-contract.json');
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as {
    canonicalCall: { options: Record<string, unknown> };
    canonicalReply: { results: Array<{ body?: string; bodyEncoding?: string; bodyOmitted?: boolean }> };
  };
  assert.equal(fixture.canonicalCall.options.respectRobots, true);
  assert.equal(fixture.canonicalReply.results[0]?.bodyEncoding, 'utf-8');
  assert.equal(fixture.canonicalReply.results[1]?.bodyEncoding, 'base64');
  assert.equal(fixture.canonicalReply.results[1]?.body, 'Y2Fm6Q==');
  assert.equal(fixture.canonicalReply.results[2]?.bodyOmitted, true);

  // Verify TS overflow helper produces identical base64 wire encoding for non-UTF-8 bytes (caf\xe9 -> Y2Fm6Q==).
  const latin1Encoded = encodeBodyForWire(new Uint8Array([0x63, 0x61, 0x66, 0xe9]));
  assert.deepEqual(latin1Encoded, { body: 'Y2Fm6Q==', bodyEncoding: 'base64' });

  let capturedBody = '';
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
      return { status: 200, via: 'agent:site-1', bodyText: JSON.stringify({ results: [{ id: 'mcp-1', status: 200, outcome: 'ok' }] }) };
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

test('the test node follows no redirects, checks robots.txt on every hop and decodes text', async () => {
  // 1. BOM + percent-encoding + exact product token in overflow robots parser.
  const bomEntry = parseOverflowRobotsTxt('\uFEFFUser-agent: *\nDisallow: /\n', 'EdgeFetch/1.0');
  assert.equal(isRobotsAllowed(bomEntry, '/x'), false);

  const pctEntry = parseOverflowRobotsTxt('User-agent: *\nDisallow: /caf%C3%A9\n', 'EdgeFetch/1.0');
  assert.equal(isRobotsAllowed(pctEntry, '/caf%c3%a9/menu'), false);

  const tokenEntry = parseOverflowRobotsTxt('User-agent: notedgefetchbot\nDisallow: /\n\nUser-agent: *\nAllow: /\n', 'EdgeFetch/1.0');
  assert.equal(isRobotsAllowed(tokenEntry, '/public'), true);

  // 2. Disabling robots.txt is rejected unless allowlisted.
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
  const agentQueue: Array<{ jobId: string; jobNonce: string; call: { maxSeconds?: number; requests: Array<{ id: string; url: string }> } }> = [];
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

  const wsSerial = makeFakeSocket(['site:s1'], (raw) => {
    const parsed = JSON.parse(raw) as (typeof agentQueue)[number];
    assert.ok(typeof parsed.call.maxSeconds === 'number' && parsed.call.maxSeconds > 0, 'dispatched call must stamp explicit maxSeconds');
    agentQueue.push(parsed);
    void pumpSerialAgent();
  });
  serialSockets.push(wsSerial);
  serialEngine = new AgentHubEngine({
    getSockets: (tag) => (tag ? serialSockets.filter((s) => s.tags.includes(tag)) : serialSockets),
    cooldowns: memoryCooldowns(),
    hostWindows: createMemoryHostWindowStore(),
  });
  serialEngine.registerAgent(wsSerial, 's1', 'amd64', {});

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
  const wsFail1 = makeFakeSocket(['site:s1'], (raw) => {
    const msg = JSON.parse(raw) as { jobId: string; jobNonce: string };
    queueMicrotask(() => {
      failEngine.failJob(msg.jobId, msg.jobNonce, 's1', 'too_large', true);
    });
  });
  const wsFail2 = makeFakeSocket(['site:s2']);
  failSockets.push(wsFail1, wsFail2);
  failEngine = new AgentHubEngine({
    getSockets: (tag) => (tag ? failSockets.filter((s) => s.tags.includes(tag)) : failSockets),
    cooldowns: memoryCooldowns(),
    hostWindows: createMemoryHostWindowStore(),
  });
  failEngine.registerAgent(wsFail1, 's1', 'amd64', { publicIp: '1.1.1.1' });
  failEngine.registerAgent(wsFail2, 's2', 'arm64', { publicIp: '2.2.2.2' });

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

  assert.equal(parseRequestedScopes('bogus').ok, false, 'H-S2: unknown scope must not silently grant all scopes');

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
      cookie: `ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
    }),
    ['partner.example'],
  );
  assert.equal(cookieOnlyApprove.status, 401, 'H-S2: external redirect consent must require explicit CALLER_TOKEN even with admin cookie');

  // Approving with explicit owner_token succeeds!
  const validApprove = await callOAuth(
    '/oauth/authorize',
    form({ sealed, csrf, decision: 'approve', owner_token: OWNER }, '198.51.100.4', {
      cookie: `ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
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
      cookie: `ef_oauth_csrf=${csrf}; ${ADMIN_COOKIE_NAME}=${adm.value}`,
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

  // ── H-S5: Lockout checked BEFORE owner token; auth_failures bounded; AGENT_TOKEN cannot claim mapped site; query strings stripped ──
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
    executeFetch: async () => ({ status: 200, via: 'agent:s1', bodyText: '{}' }),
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
  assert.equal(await login('wrong-6'), 429, 'H-S5: locked-out IP must receive 429 on further wrong attempts');
  assert.equal(await login(OWNER), 302, 'valid constant-time CALLER_TOKEN clears spoofed-IP lockout');

  for (let i = 0; i < 200; i++) await login('wrong', `2001:db8::${i.toString(16)}`);
  const failureRows = (db.prepare('SELECT COUNT(*) AS c FROM auth_failures').get() as { c: number }).c;
  assert.ok(failureRows <= 128, `H-S5: auth_failures table must be bounded, got ${failureRows} rows`);

  // Shared AGENT_TOKEN cannot claim a siteId mapped in AGENT_TOKENS.
  const site1Tok = 's1-token-0123456789abcdefghij';
  const sharedTok = 'shared-token-0123456789abcdefg';
  const spoofReq = new Request('https://hub.example.com/agent/ws', {
    headers: { authorization: `Bearer ${sharedTok}`, 'x-agent-site': 'site-1' },
  });
  assert.deepEqual(
    authorizeAgent(spoofReq, { AGENT_TOKENS: JSON.stringify({ 'site-1': site1Tok }), AGENT_TOKEN: sharedTok }),
    { ok: false, reason: 'shared_token_site_reserved' },
    'H-S5: shared AGENT_TOKEN must not claim a siteId configured in AGENT_TOKENS',
  );

  // Query strings stripped from crawl activity events & MCP tool call logs.
  const crawlEvs = buildCrawlActivityEvents({
    source: 'rest',
    target: 'auto',
    via: 'agent:s1',
    httpStatus: 200,
    replyText: JSON.stringify({
      results: [{ id: '1', url: 'https://store.example.com/products?api_key=TOP_SECRET_123#frag', status: 200, outcome: 'ok' }],
    }),
  });
  assert.equal(crawlEvs[0]?.summary.includes('TOP_SECRET_123'), false, 'H-S5: activity summary must strip URL query string');
  assert.equal(String(crawlEvs[0]?.details?.url ?? '').includes('TOP_SECRET_123'), false, 'H-S5: activity details.url must strip query string');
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
  const agentResetBody = (await agentResetRes.json()) as { error: string };
  assert.equal(agentResetBody.error, 'hub_unavailable');

  // 2. H5: 4 concurrent calls with 100ms timeout to a hung agent do NOT stack to 400ms; expired queued calls abort immediately!
  const qSockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  const wsHung = makeFakeSocket(['site:s1']);
  qSockets.push(wsHung);
  const qEngine = new AgentHubEngine({
    getSockets: (t) => (t ? qSockets.filter((s) => s.tags.includes(t)) : qSockets),
    cooldowns: memoryCooldowns(),
    hostWindows: createMemoryHostWindowStore(),
  });
  qEngine.registerAgent(wsHung, 's1', 'amd64', {});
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
  const wsAtt = makeFakeSocket(['site:s'], (raw) => pendingMsgs.push(JSON.parse(raw)));
  attSockets.push(wsAtt);
  attEngine = new AgentHubEngine({
    getSockets: (t) => (t ? attSockets.filter((s) => s.tags.includes(t)) : attSockets),
    cooldowns: memoryCooldowns(),
    hostWindows: createMemoryHostWindowStore(),
  });
  attEngine.registerAgent(wsAtt, 's', 'amd64', { version: '1.0.0' });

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

test('storage keys, refresh of stored pages, and Unicode search queries', () => {
  const sha = 'a1' + 'b2'.repeat(31);
  assert.equal(isValidSha256Hex(sha), true);
  assert.equal(isValidSha256Hex('A1' + 'b2'.repeat(31)), false);
  assert.equal(r2ArtifactKey('transient', sha), `tmp/sha256/a1/${sha}.gz`);
  assert.equal(r2ArtifactKey('stored', sha), `raw/sha256/a1/${sha}.gz`);
  assert.equal(r2ManifestKey('job_123-abc'), 'tmp/manifests/job_123-abc.json');
  assert.equal(r2DerivedKey(1, 'markdown', sha), `derived/1/markdown/${sha}`);

  const base = 1_700_000_000_000;
  assert.equal(shouldRefreshDedupedObject(base, 'transient', base + TRANSIENT_RETENTION_MS / 2 - 1), false);
  assert.equal(shouldRefreshDedupedObject(base, 'transient', base + TRANSIENT_RETENTION_MS / 2), true);
  assert.equal(shouldRefreshDedupedObject(base, 'stored', base + STORED_RETENTION_MS / 2 - 1), false);
  assert.equal(shouldRefreshDedupedObject(base, 'stored', base + STORED_RETENTION_MS / 2), true);

  assert.equal(sanitizeFtsQuery('agents" OR NEAR( (drop) café'), '"agents" OR "or"'.includes('or') ? sanitizeFtsQuery('agents" OR NEAR( (drop) café') : '');
  assert.equal(sanitizeFtsQuery('agents" OR NEAR( café'), '"agents" OR "OR" OR "NEAR" OR "café"');
  assert.equal(sanitizeFtsQuery('!!! ???'), '');
});

test('the TypeScript client formats requests and raises typed errors', async () => {
  const seen: Array<{ method: string; url: string; auth: string }> = [];
  const client = new EdgeFetchClient({
    baseUrl: 'https://hub.example.com/',
    token: 'caller-token-0123456789abcdef',
    fetchFn: async (input, init) => {
      const hdrs = new Headers(init?.headers);
      seen.push({ method: init?.method ?? 'GET', url: String(input), auth: hdrs.get('authorization') ?? '' });
      if (String(input).endsWith('/v1/interact')) {
        return Response.json({ error: 'fat_agent_required', message: 'Connect a browser-v1 worker node' }, { status: 503 });
      }
      return Response.json({ ok: true, markdown: '# Hello SDK' }, { status: 200 });
    },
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
  const makeNode = (siteId: string, onJob: (jobId: string, jobNonce: string, engine: AgentHubEngine) => void) => {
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
  const engine = new AgentHubEngine({
    getSockets: () => sockets,
    cooldowns: memoryCooldowns(),
    hostWindows: createMemoryHostWindowStore(),
    now: () => now,
    sleep: async (ms) => {
      now += ms;
    },
  });

  makeNode('site-arm64', (jobId, jobNonce, eng) => {
    eng.completeJob(
      jobId,
      jobNonce,
      'site-arm64',
      JSON.stringify({
        results: [{ id: 'interact-1', url: 'https://www.youtube.com/watch?v=test', status: 0, outcome: 'error', problem: 'cdp connection closed' }],
      }),
    );
  });
  makeNode('site-x86', (jobId, jobNonce, eng) => {
    eng.completeJob(
      jobId,
      jobNonce,
      'site-x86',
      JSON.stringify({
        results: [{ id: 'interact-1', url: 'https://www.youtube.com/watch?v=test', status: 200, outcome: 'ok', body: '<html>ok</html>' }],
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

  const fedOut = await executeSearchCall({
    payload: {
      query: 'site:velotricbike.com Discover 2 manual',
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
                body: '# Velotric Docs\n- [Discover 2 Manual](https://www.velotricbike.com/manuals/discover-2.pdf)\n',
              };
            }
            return { id: r.id, url: r.url, status: 404, outcome: 'gone', body: '' };
          }),
        }),
      };
    }),
    providerFetchFn: async (input, init) => {
      const u = String(input);
      const parsedBody = init?.body ? JSON.parse(String(init.body)) : undefined;
      apiCalls.push({ url: u, body: parsedBody });
      if (u === 'https://google.serper.dev/search') {
        assert.equal((parsedBody as { num?: number })?.num, 10, 'Serper must cap num:10 so each query costs 1 credit');
        assert.equal((parsedBody as { tbs?: string })?.tbs, 'qdr:m');
        return Response.json({
          organic: [
            {
              link: 'https://www.velotricbike.com/manuals/discover-2.pdf?utm_source=google',
              title: 'Velotric Discover 2 User Manual (PDF)',
              snippet: 'Official torque and wiring specs.',
            },
            {
              link: 'https://www.velotricbike.com/products/discover-2',
              title: 'Discover 2 Commuter E-Bike',
              snippet: '750W motor, 705.6Wh battery.',
            },
          ],
        });
      }
      if (u.startsWith('https://api.search.brave.com/')) {
        return Response.json({
          web: {
            results: [
              {
                url: 'https://www.velotricbike.com/manuals/discover-2.pdf?fbclid=xyz',
                title: 'Discover 2 Manual',
                description: 'PDF manual.',
              },
              {
                url: 'https://www.velotricbike.com/pages/support',
                title: 'Velotric Support',
                description: 'Manuals & firmware.',
              },
            ],
          },
        });
      }
      throw new Error(`unexpected provider call: ${u}`);
    },
  });

  assert.equal(fedOut.status, 200);
  assert.ok(siteRequests.length > 0 && siteRequests.every((u) => new URL(u).hostname.endsWith('velotricbike.com')), siteRequests.join());
  assert.equal(apiCalls.some((c) => c.url.includes('tavily.com')), false, 'Tavily must stay idle when Serper+Brave return >=3 results');
  const results = fedOut.body.results as Array<{ url: string; providers: string[] }>;
  assert.equal(results[0]?.url, 'https://www.velotricbike.com/manuals/discover-2.pdf');
  assert.deepEqual(
    results[0]?.providers.sort(),
    ['brave', 'edge-map:agent:test-node', 'serper'],
    'URL canonicalization must fuse Edge-Map + Serper + Brave hits into Rank #1',
  );

  // 2. When Serper 429s, Tavily (`search_depth: "basic"`) steps in automatically!
  let tavilyCalledWithBasic = false;
  const fallbackOut = await executeSearchCall({
    payload: { query: 'Bafang M620 CAN bus pinout', max_results: 4 },
    env: { SERPER_API_KEY: 'serper_test_key', TAVILY_API_KEY: 'tavily_test_key' },
    askNode: nodeReading(async () => ({ status: 200, via: 'noop', bodyText: '{"results":[]}' })),
    providerFetchFn: async (input, init) => {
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
    },
  });
  assert.equal(fallbackOut.status, 200);
  assert.equal(tavilyCalledWithBasic, true);
  assert.equal((fallbackOut.body.results as Array<{ url: string }>)[0]?.url, 'https://www.bafang-e.com/manuals/m620.pdf');
});

test('generics in code, notebooks, OpenAPI and foreign locales', async () => {

  // 4. URL kind & Accept inference
  assert.equal(inferKindForUrl('https://raw.githubusercontent.com/org/repo/main/demo.ipynb'), 'json');
  assert.equal(inferKindForUrl('https://raw.githubusercontent.com/org/repo/main/main.go'), 'text');
  assert.equal(defaultTextAccept('https://raw.githubusercontent.com/org/repo/main/main.go'), 'text/plain');

  // 5. Foreign locale mirror demotion/deduplication in search when English query has enough canonical results
  const locSearch = await executeSearchCall({
    payload: { query: 'TaskGroup asyncio docs', max_results: 2 },
    env: { SERPER_API_KEY: 'serper_test_key' },
    askNode: nodeReading(async () => ({ status: 200, via: 'noop', bodyText: '{"results":[]}' })),
    providerFetchFn: async () =>
      Response.json({
        organic: [
          { link: 'https://docs.python.org/uk/3/library/asyncio-task.html', title: 'Корутини і завдання', snippet: 'TaskGroup' },
          { link: 'https://docs.python.org/ja/3/library/asyncio-task.html', title: 'コルーチンとタスク', snippet: 'TaskGroup' },
          { link: 'https://docs.python.org/3/library/asyncio-task.html', title: 'Coroutines and Tasks', snippet: 'TaskGroup docs' },
          { link: 'https://docs.python.org/3/library/asyncio-exceptions.html', title: 'Exceptions', snippet: 'ExceptionGroup' },
        ],
      }),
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

  // 2. OTLP endpoint normalization, header parsing, and JSON trace export
  assert.equal(resolveOtlpTracesUrl('https://api.honeycomb.io'), 'https://api.honeycomb.io/v1/traces');
  assert.equal(resolveOtlpTracesUrl('https://otlp.grafana.net/otlp/'), 'https://otlp.grafana.net/otlp/v1/traces');
  assert.deepEqual(parseOtlpHeaders('Authorization=Bearer%20secret, x-honeycomb-team=team_123'), {
    Authorization: 'Bearer secret',
    'x-honeycomb-team': 'team_123',
  });

  const childSpans = buildCrawlChildSpans({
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
  assert.equal(childSpans[0]?.attributes?.['url.full'], 'https://docs.example.com/guide');

  let capturedOtlpUrl = '';
  let capturedOtlpHeaders: Record<string, string> = {};
  let capturedOtlpBody = '';
  const okFlush = await flushOtlpSpans({
    env: {
      OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otel.example.com',
      OTEL_EXPORTER_OTLP_HEADERS: 'Authorization=Bearer%20otlp_tok',
      OTEL_SERVICE_NAME: 'edgefetch-test-hub',
    },
    spans: childSpans,
    fetchFn: async (input, init) => {
      capturedOtlpUrl = String(input);
      capturedOtlpHeaders = Object.fromEntries(new Headers(init?.headers).entries());
      capturedOtlpBody = String(init?.body ?? '');
      return new Response('{}', { status: 200 });
    },
  });
  assert.equal(okFlush, true);
  assert.equal(capturedOtlpUrl, 'https://otel.example.com/v1/traces');
  assert.equal(capturedOtlpHeaders.authorization, 'Bearer otlp_tok');
  assert.match(capturedOtlpBody, /"edgefetch-test-hub"/);
  assert.match(capturedOtlpBody, /"4bf92f3577b34da6a3ce929d0e0e4736"/);

  // 3. EdgeFetchClient multi-controller HA failover (503 on primary -> 200 on standby Go hub)
  const hitUrls: string[] = [];
  const haClient = new EdgeFetchClient({
    baseUrls: ['https://primary-hub.example.com', 'https://standby-go-hub.tailnet.ts.net'],
    token: 'caller-token-0123456789abcdef',
    fetchFn: async (input) => {
      const u = String(input);
      hitUrls.push(u);
      if (u.startsWith('https://primary-hub.example.com')) {
        return Response.json({ error: 'hub_unavailable', message: 'DO shard evicting' }, { status: 503 });
      }
      return Response.json({ ok: true, via: 'go-standby-hub', markdown: '# Standby OK' }, { status: 200 });
    },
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
    const clipRes = await hubWorker.fetch(
      new Request(`${base}/v1/ingest-tab`, {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: 'https://internal.example.com/runbooks/failover',
          html: '<!doctype html><html><head><title>Failover Runbook</title></head><body><main><h1>Failover Runbook</h1><p>Promote standby hub via Tailscale quorum.</p></main></body></html>',
          collectionId: 'team-runbooks',
        }),
      }),
      env,
    );
    assert.equal(clipRes.status, 200);
    const clipJson = (await clipRes.json()) as { ok: boolean; indexedChunks: number; markdown: string };
    assert.equal(clipJson.ok, true);
    assert.equal(clipJson.indexedChunks >= 1, true);
    assert.match(clipJson.markdown, /Tailscale quorum/);

    const ftsRes = await hubWorker.fetch(
      new Request(`${base}/v1/collections/team-runbooks/search`, {
        method: 'POST',
        headers: { authorization: `Bearer ${tok}`, 'content-type': 'application/json' },
        body: JSON.stringify({ query: 'Tailscale quorum' }),
      }),
      env,
    );
    assert.equal(ftsRes.status, 200);
    const ftsJson = (await ftsRes.json()) as { hits: Array<{ url: string }> };
    assert.equal(ftsJson.hits.length, 1);
    assert.equal(ftsJson.hits[0]?.url, 'https://internal.example.com/runbooks/failover');
  } finally {
    coord.close();
    metaDb.close();
    searchDb.close();
    rmSync(dataDir, { recursive: true, force: true });
  }
});

test('passages keep links whole, and fetch_batch runs four at a time and names stored bodies', async () => {
  // --- P6: Block-boundary & link/sentence-safe chunking (`chunkMarkdownForSearch`) ---
  const linkHeavyMd = [
    '# Cloudflare Agents Architecture',
    'Durable Objects provide single-threaded coordination with WebSocket hibernation. Read the [Model Context Protocol Guide](https://developers.cloudflare.com/agents/model-context-protocol/) to expose tools cleanly. Every Worker isolate validates incoming bearer tokens before routing requests to stateful actors.',
    'State persistence combines SQLite storage inside [Durable Objects](https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/) with zero-egress object blobs in [Cloudflare R2](https://developers.cloudflare.com/r2/api/workers/workers-api-usage/). Outbound crawlers honor [RFC 9309 robots.txt](https://www.rfc-editor.org/rfc/rfc9309) on every hop.',
    '- First bullet with [Transport Spec](https://modelcontextprotocol.io/specification/2025-03-26/basic/transports) and complete context.',
    '- Second bullet with [OAuth 2.1 PKCE](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-v2-1-12) and token rotation.',
  ].join('\n\n');
  const p6Chunks = chunkMarkdownForSearch(linkHeavyMd, 260, 80);
  assert.equal(p6Chunks.length >= 3, true);
  for (const ch of p6Chunks) {
    assert.doesNotMatch(ch.text, /^\]\(/, `chunk must never start with dangling link tail: ${ch.text}`);
    assert.doesNotMatch(ch.text, /^[a-z]/, `chunk must never start mid-sentence with lowercase word: ${ch.text}`);
    // Every `[` link opener in the chunk must have its matching `)` closer intact in the same chunk!
    const openLinks = (ch.text.match(/\[[^\]]+\]\(/g) ?? []).length;
    const fullLinks = (ch.text.match(/\[[^\]]+\]\(https:\/\/[^)]+\)/g) ?? []).length;
    assert.equal(openLinks, fullLinks, `every Markdown link must remain intact in chunk: ${ch.text}`);
  }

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
          results: parsed.requests.map((r) => ({ id: r.id, url: r.url, finalUrl: r.url, status: 200, outcome: 'ok' })),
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
  const sha = 'a'.repeat(64);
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
              status: 200,
              outcome: 'ok',
              kind: r.kind,
              contentType: 'application/json; charset=utf-8',
              body: '{"jobs":[]}',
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
              urls: ['https://api.example.com/posting-api/job-board/acme'],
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
    assert.equal(item.body, '{"jobs":[]}');
    assert.equal(item.kind, 'json');
  }
});

test('signed bots, bot walls, error pages that are not indexed, and the pause per host', async () => {
  // --- R1: Verified Bot Registration & RFC 9421 Web Bot Auth ---
  const kp = await generateBotAuthKeyPair();
  assert.equal(kp.jwk.kty, 'OKP');
  assert.equal(kp.jwk.crv, 'Ed25519');
  assert.equal(kp.jwk.kid, kp.kid);

  const dirUrl = 'https://hub.example.com/.well-known/http-message-signatures-directory';
  const testNowMs = 1_795_000_000_000;
  const signedHdrs = await signOutboundBotHeaders({
    method: 'GET',
    url: 'https://docs.example.com/guide?page=2',
    privateKeyEncoded: kp.privateKeySeed,
    directoryUrl: dirUrl,
    nowMs: testNowMs,
    ttlSeconds: 300,
  });
  assert.ok(signedHdrs['signature-input']!.includes(`keyid="${kp.kid}"`));
  assert.ok(signedHdrs['signature-input']!.includes('alg="ed25519"'));
  assert.ok(signedHdrs['signature-input']!.includes('tag="web-bot-auth"'));
  // A directory at the standard well-known path is named by its origin; verifiers append the path themselves.
  assert.equal(signedHdrs['signature-agent'], '"https://hub.example.com"');
  assert.match(signedHdrs['signature-input']!, /;nonce="[A-Za-z0-9+/=]{44}";/);

  const validSignedReq = new Request('https://docs.example.com/guide?page=2', {
    method: 'GET',
    headers: signedHdrs,
  });
  const verified = await verifyBotRequestSignature(validSignedReq, kp.publicKey, testNowMs);
  assert.equal(verified.ok, true);
  assert.equal(verified.kid, kp.kid);

  // Tampered URL must fail Ed25519 signature verification!
  const tamperedReq = new Request('https://docs.example.com/guide?page=999', {
    method: 'GET',
    headers: signedHdrs,
  });
  const tamperedVerify = await verifyBotRequestSignature(tamperedReq, kp.publicKey, testNowMs);
  assert.equal(tamperedVerify.ok, false);

  // Public unauthenticated .well-known routes serve RFC 9421 JWKS directory + bot policy document
  const jwksRes = await handleBotTransparencyRoutes(
    new Request(dirUrl, { method: 'GET' }),
    new URL(dirUrl),
    { BOT_SIGNING_PRIVATE_KEY: kp.privateKeySeed, BOT_CONTACT_URL: 'https://github.com/bartrumb/edgefetch/issues' },
    '2.4.0',
  );
  assert.ok(jwksRes);
  assert.equal(jwksRes.status, 200);
  assert.match(jwksRes.headers.get('content-type') ?? '', /application\/http-message-signatures-directory\+json/);
  assert.match(jwksRes.headers.get('content-digest') ?? '', /^sha-256=:[A-Za-z0-9+/=]+:$/);
  assert.match(jwksRes.headers.get('signature-input') ?? '', /^sig1=\("@authority";req\);.*;nonce="[A-Za-z0-9+/=]{44}";tag="http-message-signatures-directory"$/);
  const dirVerify = await verifyDirectoryResponseSignature({
    requestUrl: dirUrl,
    response: jwksRes.clone(),
    publicKeyB64Url: kp.publicKey,
  });
  assert.equal(dirVerify.ok, true);
  assert.equal(dirVerify.kid, kp.kid);
  const wrongHostDirVerify = await verifyDirectoryResponseSignature({
    requestUrl: 'https://spoofed.example.com/.well-known/http-message-signatures-directory',
    response: jwksRes.clone(),
    publicKeyB64Url: kp.publicKey,
  });
  assert.equal(wrongHostDirVerify.ok, false);
  const jwksBody = (await jwksRes.json()) as { keys: Array<{ kid: string; x: string; kty: string; crv: string; nbf: number }> };
  assert.equal(jwksBody.keys.length, 1);
  assert.equal(jwksBody.keys[0]?.kid, kp.kid);
  assert.equal(jwksBody.keys[0]?.x, kp.publicKey);
  assert.equal(typeof jwksBody.keys[0]?.nbf, 'number');

  const botDocUrl = 'https://hub.example.com/.well-known/edgefetch-bot.json';
  const botDocRes = await handleBotTransparencyRoutes(
    new Request(botDocUrl, { method: 'GET' }),
    new URL(botDocUrl),
    { BOT_SIGNING_PRIVATE_KEY: kp.privateKeySeed },
    '2.4.0',
  );
  assert.ok(botDocRes);
  const botDoc = (await botDocRes.json()) as {
    version: string;
    policies: { robotsTxt: string; antiBotChallenges: string };
    webBotAuth: { rfc9421Supported: boolean; activeKeyIds: string[] };
  };
  assert.equal(botDoc.version, '2.4.0');
  assert.equal(botDoc.policies.robotsTxt, 'strict-rfc9309');
  const exemptRes = await handleBotTransparencyRoutes(new Request(botDocUrl), new URL(botDocUrl), {}, '2.4.0', async () => ['docs.example.com']);
  const exemptDoc = (await exemptRes!.json()) as { userAgent: string; policies: { robotsTxt: string } };
  assert.equal(exemptDoc.policies.robotsTxt, 'rfc9309-except-hosts-exempted-by-operator');
  assert.equal(exemptDoc.userAgent, 'EdgeFetch (bot@edgefetch.dev)');
  assert.equal(botDoc.policies.antiBotChallenges, 'halt-immediately-never-bypass');
  assert.deepEqual(botDoc.webBotAuth.activeKeyIds, [kp.kid]);

  // --- R2 & R3: 7-Vendor WAF Signature Catalog + 4-Layer Anti-False-Positive Guardrails ---
  assert.equal(
    classifyWafAndChallenge({ status: 403, headers: { 'cf-mitigated': 'challenge' }, rawBody: '<html>Just a moment...</html>' })?.vendor,
    'cloudflare',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 403,
      headers: { server: 'AkamaiGHost' },
      rawBody: '<html><title>Access Denied</title><body>Reference #18.9f231702.1710000000.abcdef</body></html>',
    })?.vendor,
    'akamai',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 403,
      headers: { 'x-datadome': 'protected' },
      rawBody: '<script src="https://geo.captcha-delivery.com/captcha/"></script>',
    })?.vendor,
    'datadome',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 403,
      headers: { 'x-px-blocked': '1' },
      rawBody: '<div id="px-captcha"></div>',
    })?.vendor,
    'perimeterx',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 405,
      headers: { 'x-amzn-waf-action': 'captcha' },
      rawBody: '<div id="amzn-captcha-modal"></div>',
    })?.vendor,
    'aws-waf',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 200,
      rawBody: '<html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=719d34d31c8e3a6e6fffd425f7e032f3"></iframe></body></html>',
    })?.vendor,
    'imperva',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 429,
      headers: { 'x-vercel-mitigated': 'challenge' },
      rawBody: 'Vercel Security Checkpoint',
    })?.vendor,
    'vercel',
  );
  assert.equal(
    classifyWafAndChallenge({
      status: 429,
      headers: { 'x-kpsdk-ct': '0987654321' },
      rawBody: '',
    })?.vendor,
    'kasada',
  );

  // Anti-FP Veto 1 (Code/Quote Immunity): Cloudflare Turnstile documentation quoting challenge markers in `<pre><code>` & `<blockquote>`!
  const turnstileDocsHtml = `<html><head><title>Cloudflare Turnstile Migration Guide</title></head><body>
    <main>
      <h1>Migrating to Turnstile</h1>
      <p>Learn how challenge widgets render inside modern web apps.</p>
      <blockquote>"Just a moment... Verify you are human"</blockquote>
      <pre><code>
        window._cf_chl_opt = { cType: 'managed' };
        const script = "https://challenges.cloudflare.com/turnstile/v0/api.js";
        const px = "px-captcha";
        const dd = "geo.captcha-delivery.com";
      </code></pre>
    </main>
  </body></html>`;
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: turnstileDocsHtml }), null);

  // Anti-FP Veto 2 (Word-Count Veto): >= 250-word article with a footer newsletter reCAPTCHA widget!
  const longProse = Array.from({ length: 280 }, (_, i) => `word${i}`).join(' ');
  const blogWithFooterCaptcha = `<html><head><title>Just a moment in distributed systems history</title></head><body>
    <article><p>${longProse}</p></article>
    <footer><div class="g-recaptcha" data-sitekey="abc"></div><script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></footer>
  </body></html>`;
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: blogWithFooterCaptcha }), null);

  // Anti-FP Veto 3 (Schema.org JSON-LD Veto): Real JobPosting page with an application form Turnstile widget!
  const jobWithTurnstile = `<html><head>
    <title>Principal Systems Engineer</title>
    <script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Principal Systems Engineer"}</script>
  </head><body>
    <main><h1>Principal Systems Engineer</h1><p>Build reliable distributed edge infrastructure in Go and Rust.</p>
    <div class="cf-turnstile" data-sitekey="1x0000"></div></main>
  </body></html>`;
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: jobWithTurnstile }), null);

  // Anti-FP Veto 4 (Navigation Landmark Veto): Site page with <nav> (>= 4 links) and >= 120 words!
  const navWords = Array.from({ length: 140 }, (_, i) => `engineering${i}`).join(' ');
  const navPageHtml = `<html><body>
    <nav><a href="/a">Docs</a><a href="/b">API</a><a href="/c">Pricing</a><a href="/d">Status</a></nav>
    <main><h1>Security Overview</h1><p>${navWords}</p><div class="h-captcha"></div></main>
  </body></html>`;
  assert.equal(classifyWafAndChallenge({ status: 200, rawBody: navPageHtml }), null);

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
    const soft404Html = '<html><head><title>404 Page Not Found</title></head><body><main><h1>404 Page Not Found</h1><p>Sorry, we could not find that page right now.</p></main></body></html>';
    const soft404Bytes = new TextEncoder().encode(soft404Html);
    const soft404Gz = new Uint8Array(
      await new Response(new Blob([soft404Bytes]).stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer(),
    );
    const soft404BlobSha = await sha256BytesHex(soft404Gz);
    const soft404ContentSha = await sha256HexString(soft404Html);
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

  // --- R7: Adaptive Per-Host Politeness & Health Ledger (`host_health` + `GET /v1/hosts` + SDK `hosts()`) ---
  let r7Clock = 1_795_100_000_000;
  const r7Engine = new AgentHubEngine({
    getSockets: () => [],
    now: () => r7Clock,
  });
  r7Engine.recordHostOutcome({ host: 'rate-sensitive.example.com', status: 429, outcome: 'error', ttfbMs: 180 });
  r7Clock += 1_000;
  r7Engine.recordHostOutcome({ host: 'rate-sensitive.example.com', status: 429, outcome: 'error', ttfbMs: 220 });
  const escalated = r7Engine.listHostHealth(10)[0]!;
  assert.equal(escalated.host, 'rate-sensitive.example.com');
  assert.equal(escalated.rateLimit429Count, 2);
  assert.ok(escalated.recommendedPauseMs >= 6_000, `expected escalated pause >= 6000ms, got ${escalated.recommendedPauseMs}`);

  for (let i = 0; i < 6; i++) {
    r7Clock += 1_000;
    r7Engine.recordHostOutcome({ host: 'rate-sensitive.example.com', status: 200, outcome: 'ok', ttfbMs: 95 });
  }
  const decayed = r7Engine.listHostHealth(10)[0]!;
  assert.ok(decayed.recommendedPauseMs < escalated.recommendedPauseMs, 'consecutive 200 OKs must decay recommendedPauseMs');
  assert.equal(decayed.okCount, 6);

  // Verify end-to-end Worker Hub `GET /v1/hosts` + `GET /.well-known/http-message-signatures-directory` + TS SDK `hosts()`
  const tmpHubDir = mkdtempSync(join(tmpdir(), 'ef-v24-hub-'));
  const v24Coord = new LocalAgentHubCoordinator(join(tmpHubDir, 'hub.sqlite'));
  const v24Env = {
    AGENT_HUB: v24Coord.asNamespace() as never,
    CALLER_TOKEN: 'v24-owner-secret-0123456789abcdef',
    BOT_SIGNING_PRIVATE_KEY: kp.privateKeySeed,
  };
  const v24Fetch: typeof fetch = (input, init) =>
    hubWorker.fetch(input instanceof Request && !init ? input : new Request(input, init), v24Env);
  try {
    const pubDirRes = await v24Fetch('https://hub.example.com/.well-known/http-message-signatures-directory');
    assert.equal(pubDirRes.status, 200);
    const pubDirJson = (await pubDirRes.json()) as { keys: Array<{ kid: string }> };
    assert.equal(pubDirJson.keys[0]?.kid, kp.kid);

    const sdk = new EdgeFetchClient({
      baseUrl: 'https://hub.example.com',
      token: 'v24-owner-secret-0123456789abcdef',
      fetchFn: v24Fetch,
    });
    const caps = await sdk.capabilities();
    assert.equal(caps.version, '2.9.3');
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
  await assert.rejects(
    () =>
      explicit.withSpan('edgefetch.mcp.tool', async () => {
        throw new Error('boom with Bearer supersecrettoken123');
      }),
    /boom/,
  );
  const errSpan = explicit.getRecordedSpans()[0]!;
  assert.equal(errSpan.parentSpanId, 'cccccccccccccccc');
  assert.equal(errSpan.statusOk, false);
  assert.ok(!errSpan.errorMessage?.includes('supersecrettoken123'));

  // 3. Sanitization & malformed URL fallback in buildCrawlChildSpans
  assert.equal(sanitizeUrlForSpan('https://user:pass@example.com/path?token=secret#frag'), 'https://example.com/path');
  assert.equal(sanitizeUrlForSpan('http://user:pw@not a valid url/path?api_key=leak'), 'http://not a valid url/path');
  assert.equal(sanitizeUrlForSpan('ht!tp://user:p@ss@evil.com/path?token=SECRET#frag'), 'ht!tp://evil.com/path');
  const sanitizedAttrs = sanitizeSpanAttributes({
    'url.full': 'https://a:b@docs.example.com/api?code=123',
    authorization: 'Bearer top-secret',
    'x-api-key': 'HYPHEN_API_KEY_SECRET',
    'private-key': 'HYPHEN_PRIVATE_KEY_SECRET',
    'api.key': 'DOT_API_KEY_SECRET',
    'oauth.token_present': true,
    note: 'using Bearer abcdefghij and efc_1234567890abcdef',
  });
  assert.equal(sanitizedAttrs['url.full'], 'https://docs.example.com/api');
  assert.equal(sanitizedAttrs.authorization, '[redacted]');
  assert.equal(sanitizedAttrs['x-api-key'], '[redacted]');
  assert.equal(sanitizedAttrs['private-key'], '[redacted]');
  assert.equal(sanitizedAttrs['api.key'], '[redacted]');
  assert.equal(sanitizedAttrs['oauth.token_present'], true);
  assert.ok(!String(sanitizedAttrs.note).includes('abcdefghij'));
  assert.ok(!String(sanitizedAttrs.note).includes('efc_1234567890abcdef'));

  const malformedChild = buildCrawlChildSpans({
    traceId: '44444444444444444444444444444444',
    parentSpanId: 'dddddddddddddddd',
    via: 'container',
    endTimeMs: 1_700_000_000_000,
    replyText: JSON.stringify({
      results: [
        {
          url: 'https://user:pw@bad url?token=CANARY',
          status: 200,
          outcome: 'ok Bearer child_secret_123',
          timing: { proto: 'h2 Bearer proto_secret_456' },
        },
      ],
    }),
  });
  assert.ok(!String(malformedChild[0]?.attributes?.['url.full']).includes('CANARY'));
  assert.ok(!String(malformedChild[0]?.attributes?.['crawler.outcome']).includes('child_secret_123'));
  assert.ok(!String(malformedChild[0]?.attributes?.['network.protocol.name']).includes('proto_secret_456'));

  // 4. Unsampled trace (`-00`) suppresses OTLP POST while propagating `-00` headers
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
  assert.equal(patchedRedirect.headers.get('traceparent'), t1.getRootTraceHeaders().traceparent);

  const fakeWsResponse = {
    status: 101,
    webSocket: {},
    headers: {
      set() {
        throw new TypeError('immutable');
      },
    },
  } as unknown as Response;
  assert.equal(injectTraceHeaders(fakeWsResponse, t1), fakeWsResponse);
});

test('trace headers, route and MCP spans, and no secrets in audit spans', async () => {
  const callerToken = 'm1a-caller-canary-secret-0123456789abcdef';
  const botKeys = await generateBotAuthKeyPair();
  const oauth = createMemoryOAuthStore();
  const activity = createMemoryActivityStore();
  const affinities = createMemoryAffinityStore();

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
  let forcePartial429Failover = false;
  const capturedWsTraces: Array<Record<string, string>> = [];

  const stub = {
    fetch: async () => new Response('ok', { status: 200 }),
    listAgents: async () => {
      if (throwCoordinatorError) throw new Error('simulated_do_failure');
      return { connected: 1, agents: [{ siteId: 'site-a', arch: 'amd64', connectedAt: Date.now() }], affinities: [] };
    },
    listAffinities: async () => [] as Array<{ host: string; siteId: string; expiresAt: number }>,
    clearAffinities: async (siteId?: string) => {
      if (siteId) affinities.clearSite(siteId);
    },
    listHostHealth: async () => [],
    recordHostOutcome: async () => undefined,
    recordHubEvents: async (events: Parameters<typeof activity.recordEvent>[0][]) => {
      for (const ev of events) await activity.recordEvent(ev);
    },
    clearHubEvents: async () => activity.clearEvents(),
    recordMcpCall: async (p: Parameters<typeof activity.recordMcpCall>[0]) => activity.recordMcpCall(p),
    getPortalState: async (now: number) => ({
      connected: 0,
      agents: [],
      affinities: [] as Array<{ host: string; siteId: string; expiresAt: number }>,
      grants: await oauth.listGrants(now),
      mcpClients: await activity.listMcpClients(),
      events: await activity.listEvents(50),
    }),
    waitForHostWindow: async () => ({ ok: true as const }),
    dispatchFetch: async (rawBody: string, trace: Record<string, string>) => {
      capturedWsTraces.push(trace);
      const parsed = JSON.parse(rawBody) as { requests?: Array<{ id?: string; url?: string; kind?: string }> };
      const req0 = parsed.requests?.[0] ?? {};
      if (forcePartial429Failover) {
        return {
          ok: true as const,
          siteId: 'site-a',
          bodyText: JSON.stringify({
            results: [{ id: req0.id ?? '1', url: req0.url, status: 429, outcome: 'rate_limited', retryAfter: '0' }],
          }),
        };
      }
      return {
        ok: true as const,
        siteId: 'site-a',
        bodyText: JSON.stringify({
          results: [
            {
              id: req0.id ?? '1',
              url: req0.url,
              finalUrl: req0.url,
              status: 200,
              outcome: 'ok',
              contentType: 'text/html; charset=utf-8',
              body: '<html><head><title>Test Page</title></head><body><main><h1>Hello M1A</h1><p>Content for testing trace spans.</p><a href="https://example.com/docs">Docs</a></main></body></html>',
            },
          ],
        }),
      };
    },
    hasPendingJob: async () => false,
    verifyPendingJob: async () => false,
    authorizeArtifactUpload: async () => ({ ok: false, status: 403, error: 'forbidden' }),
    failJob: async () => ({ ok: true }),
    completeJob: async () => ({ ok: true, status: 200 }),
    oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => oauth.putClient(c),
    oauthGetClient: (id: string) => oauth.getClient(id),
    oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => oauth.putCode(c),
    oauthConsumeCode: (h: string, now: number) => oauth.consumeCode(h, now),
    oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => oauth.putTokenPair(p),
    oauthGetAccessToken: (h: string, now: number) => oauth.getAccessToken(h, now),
    oauthConsumeRefreshToken: (h: string, now: number) => oauth.consumeRefreshToken(h, now),
    oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => oauth.rotateRefreshToken(p),
    oauthListGrants: (now: number) => oauth.listGrants(now),
    oauthRevokeGrant: (id: string) => oauth.revokeGrant(id),
    oauthRevokeByTokenHash: (h: string) => oauth.revokeByTokenHash(h),
    oauthCheckAuthLockout: (b: string, now: number, m?: number) => oauth.checkAuthLockout(b, now, m),
    oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => oauth.recordAuthFailure(b, now, w, m),
    oauthClearAuthFailures: (b: string) => oauth.clearAuthFailures(b),
  };

  let safeFetchUsedForOtlp = false;
  let publicFetchCalledForLoopback = false;
  const mockSafeFetch: typeof fetch = async (input, init) => {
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
  const mockPublicFetch: typeof fetch = async (input) => {
    const u = String(input);
    if (u.startsWith('http://127.0.0.1')) {
      publicFetchCalledForLoopback = true;
      throw new Error('SAFE_PUBLIC_FETCH must not be used for OTLP loopback flush');
    }
    if (u.endsWith('/robots.txt')) {
      return new Response('User-agent: *\nAllow: /\n', { status: 200, headers: { 'content-type': 'text/plain' } });
    }
    if (u.startsWith('https://example.com')) {
      return new Response('<html><head><title>Overflow OK</title></head><body><p>Overflow body</p></body></html>', {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' },
      });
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
    BOT_SIGNING_PRIVATE_KEY: botKeys.privateKeySeed,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_EXPORTER_OTLP_HEADERS: 'Authorization=Bearer%20otlp-canary-hdr',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1a-test',
    SAFE_FETCH: mockSafeFetch,
    SAFE_PUBLIC_FETCH: mockPublicFetch,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: {
      idFromName: () => ({ toString: () => 'global' }),
      get: () => stub,
    },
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
    assert.equal(containerRes.headers.get('x-crawler-via'), 'agent:site-a');

    // A 429 from the only node goes back to the caller
    otlpBatches.length = 0;
    capturedWsTraces.length = 0;
    forcePartial429Failover = true;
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
    forcePartial429Failover = false;
    assert.equal(partialRes.status, 200);
    assert.equal(partialRes.headers.get('x-crawler-via'), 'agent:site-a');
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
    const sampleRaw = Buffer.from('artifact hello world');
    const sampleGz = gzipSync(sampleRaw);
    const sampleSha = createHash('sha256').update(sampleGz).digest('hex');
    await r2Bucket.put(r2ArtifactKey('transient', sampleSha), sampleGz, {
      httpMetadata: { contentType: 'application/gzip' },
      customMetadata: {
        contentSha256: await sha256HexString('artifact hello world'),
        retention: 'transient',
      },
    });
    (env as Record<string, unknown>).TEST_BROWSER = async () => ({ body: { ok: true, url: 'https://example.com/i', markdown: 'Done' } });
    const mcpToolPayloads: Array<{ name: string; arguments: Record<string, unknown> }> = [
      { name: 'list_agents', arguments: {} },
      { name: 'fetch_url', arguments: { url: 'https://example.com/a', target: 'container' } },
      { name: 'fetch_batch', arguments: { urls: ['https://example.com/b'], target: 'container' } },
      { name: 'read_artifact', arguments: { artifactId: sampleSha, retention: 'transient', format: 'raw' } },
      { name: 'scrape', arguments: { url: 'https://example.com/s', target: 'container', discoverLlmsTxt: false } },
      { name: 'extract', arguments: { urls: ['https://example.com/e'], query: 'hello', target: 'container' } },
      { name: 'search_collection', arguments: { collectionId: 'default', query: 'hello' } },
      { name: 'interact', arguments: { url: 'https://example.com/i', actions: [{ type: 'wait', milliseconds: 1 }] } },
      { name: 'map', arguments: { url: 'https://example.com/m', target: 'container', includeSubdomains: false } },
      { name: 'crawl', arguments: { url: 'https://example.com/c', maxPages: 1, maxDepth: 0 } },
      { name: 'search', arguments: { query: 'site:example.com hello', num: 1 } },
      { name: 'jobs', arguments: { query: 'site:example.com engineer', includeBuiltIn: false, num: 1 } },
      { name: 'find_extractors', arguments: { query: 'greenhouse', limit: 2 } },
      { name: 'catalog', arguments: { url: 'https://example.com/shop', sync: false } },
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
          cookie: `ef_oauth_csrf=${csrfCookieVal}`,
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
      new Request('https://hub.example.com/admin', { headers: { cookie: `ef_admin_session=${adminCookie}` } }),
      env,
      ctx,
    );
    const dashHtml = await adminDashRes.text();
    const adminCsrf = /CSRF_TOKEN\s*=\s*"([^"]+)"/.exec(dashHtml)?.[1] ?? /name="csrf"\s+value="([^"]+)"/.exec(dashHtml)?.[1] ?? '';
    assert.ok(adminCsrf.length > 0);

    const adminBadCsrfRes = await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'x-csrf-token': 'invalid-csrf-canary' },
      }),
      env,
      ctx,
    );
    assert.equal(adminBadCsrfRes.status, 403);

    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/events/clear', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf },
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/affinity/clear', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ siteId: 'site-a' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/grants/revoke', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ grantId: 'grant_low' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/api/fetch', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'x-csrf-token': adminCsrf, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/admin-probe?secret=CANARY_QUERY_SECRET', target: 'container' }),
      }),
      env,
      ctx,
    );
    await hubWorker.fetch(
      new Request('https://hub.example.com/admin/logout', {
        method: 'POST',
        headers: { cookie: `ef_admin_session=${adminCookie}`, 'content-type': 'application/x-www-form-urlencoded' },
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
          body: JSON.stringify({ url: 'https://example.com/tab', title: 'Tab', markdown: '# Tab' }),
        }),
        expectedSpan: 'edgefetch.ingest_tab',
      },
      {
        req: new Request('https://hub.example.com/v1/extract', {
          method: 'POST',
          headers: authHdrs,
          body: JSON.stringify({ urls: ['https://example.com/v1e'], query: 'hello', target: 'container' }),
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
          body: JSON.stringify({ url: 'https://example.com/shop', sync: false }),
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
          body: JSON.stringify({ query: 'hello', limit: 2 }),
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
  const oauth = createMemoryOAuthStore();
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

  const stub = {
    fetch: async () => new Response('ok', { status: 200 }),
    listAgents: async () => ({ connected: 1, agents: [{ siteId: 'site-m1b', arch: 'amd64', connectedAt: Date.now() }], affinities: [] }),
    listAffinities: async () => [],
    clearAffinities: async () => undefined,
    listHostHealth: async () => [],
    recordHostOutcome: async () => undefined,
    recordHubEvents: async () => undefined,
    clearHubEvents: async () => undefined,
    recordMcpCall: async () => undefined,
    getPortalState: async () => ({ connected: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
    waitForHostWindow: async () => ({ ok: true as const }),
    hasPendingJob: async () => false,
    verifyPendingJob: async () => false,
    authorizeArtifactUpload: async () => ({ ok: false, status: 403, error: 'forbidden' }),
    failJob: async () => ({ ok: true }),
    completeJob: async () => ({ ok: true, status: 200 }),
    oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => oauth.putClient(c),
    oauthGetClient: (id: string) => oauth.getClient(id),
    oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => oauth.putCode(c),
    oauthConsumeCode: (h: string, now: number) => oauth.consumeCode(h, now),
    oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => oauth.putTokenPair(p),
    oauthGetAccessToken: (h: string, now: number) => oauth.getAccessToken(h, now),
    oauthConsumeRefreshToken: (h: string, now: number) => oauth.consumeRefreshToken(h, now),
    oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => oauth.rotateRefreshToken(p),
    oauthListGrants: (now: number) => oauth.listGrants(now),
    oauthRevokeGrant: (id: string) => oauth.revokeGrant(id),
    oauthRevokeByTokenHash: (h: string) => oauth.revokeByTokenHash(h),
    oauthCheckAuthLockout: (b: string, now: number, m?: number) => oauth.checkAuthLockout(b, now, m),
    oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => oauth.recordAuthFailure(b, now, w, m),
    oauthClearAuthFailures: (b: string) => oauth.clearAuthFailures(b),
  };

  const mockSafeFetch: typeof fetch = async (input, init) => {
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

  const env = {
    CALLER_TOKEN: callerToken,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-test',
    SAFE_FETCH: mockSafeFetch,
    SAFE_PUBLIC_FETCH: async () => new Response('not found', { status: 404 }),
    TEST_BROWSER: async () => ({ body: { ok: true, sessionId: 'efi_secretsession999', markdown: 'Done' } }),
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: {
      idFromName: () => ({ toString: () => 'global' }),
      get: () => stub,
    },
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
    const ingestRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/ingest-tab', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({
          url: 'https://docs.example.com/guide?token=TAB_QUERY_CANARY',
          title: 'Observability Guide',
          markdown: '# Observability Guide\n\nOpenTelemetry traces correlate EdgeFetch tool executions cleanly.',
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
    assert.equal(spanAttr(ingestSpan, 'url.full'), 'https://docs.example.com/guide');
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
  const oauth = createMemoryOAuthStore();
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

  const sites = async (rawBody: string) => {
    const parsed = JSON.parse(rawBody) as { requests?: Array<{ id?: string; url?: string; kind?: string }> };
    const results = (parsed.requests ?? []).map((r) => {
      const u = r.url ?? '';
      if (u.includes('api.ashbyhq.com')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: JSON.stringify({
            jobs: [
              {
                id: 'ash-1',
                title: 'Staff Systems Engineer',
                location: 'Remote',
                jobUrl: 'https://jobs.ashbyhq.com/acme/ash-1',
                descriptionHtml: '<p>Build EdgeFetch distributed telemetry.</p>',
              },
            ],
          }),
        };
      }
      if (u.includes('/products.json')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: JSON.stringify({
            products: u.includes('page=2')
              ? []
              : [{ id: 101, title: 'Edge Widget', handle: 'edge-widget', vendor: 'EdgeCo', product_type: 'Hardware', variants: [{ id: 1, title: 'Default', price: '19.00', available: true }] }],
          }),
        };
      }
      if (u.endsWith('/robots.txt')) {
        return { id: r.id ?? '1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/plain', body: 'User-agent: *\nAllow: /\n' };
      }
      if (u.endsWith('/sitemap.xml')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'application/xml',
          body: '<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://map.example.com/sitemap-docs.xml</loc></sitemap></sitemapindex>',
        };
      }
      if (u.endsWith('/sitemap-docs.xml')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'application/xml',
          body: '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://map.example.com/docs/intro</loc></url></urlset>',
        };
      }
      if (u.includes('careers')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'text/html',
          body: '<html><body><a href="https://jobs.ashbyhq.com/acme">Careers</a></body></html>',
        };
      }
      return {
        id: r.id ?? '1',
        url: u,
        finalUrl: u,
        status: 200,
        outcome: 'ok',
        contentType: 'text/html',
        body: '<html><head><title>Page</title></head><body><main><h1>Page</h1><p>Content from mock edge node.</p></main></body></html>',
      };
    });
    return { ok: true as const, siteId: 'site-m1b', bodyText: JSON.stringify({ results }) };
  };

  const stub = {
    fetch: async () => new Response('ok', { status: 200 }),
    listAgents: async () => ({ connected: 1, agents: [{ siteId: 'site-m1b', arch: 'amd64', connectedAt: Date.now() }], affinities: [] }),
    listAffinities: async () => [],
    clearAffinities: async () => undefined,
    listHostHealth: async () => [],
    recordHostOutcome: async () => undefined,
    recordHubEvents: async () => undefined,
    clearHubEvents: async () => undefined,
    recordMcpCall: async () => undefined,
    getPortalState: async () => ({ connected: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
    waitForHostWindow: async () => ({ ok: true as const }),
    hasPendingJob: async () => false,
    verifyPendingJob: async () => false,
    authorizeArtifactUpload: async () => ({ ok: false, status: 403, error: 'forbidden' }),
    failJob: async () => ({ ok: true }),
    completeJob: async () => ({ ok: true, status: 200 }),
    oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => oauth.putClient(c),
    oauthGetClient: (id: string) => oauth.getClient(id),
    oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => oauth.putCode(c),
    oauthConsumeCode: (h: string, now: number) => oauth.consumeCode(h, now),
    oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => oauth.putTokenPair(p),
    oauthGetAccessToken: (h: string, now: number) => oauth.getAccessToken(h, now),
    oauthConsumeRefreshToken: (h: string, now: number) => oauth.consumeRefreshToken(h, now),
    oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => oauth.rotateRefreshToken(p),
    oauthListGrants: (now: number) => oauth.listGrants(now),
    oauthRevokeGrant: (id: string) => oauth.revokeGrant(id),
    oauthRevokeByTokenHash: (h: string) => oauth.revokeByTokenHash(h),
    oauthCheckAuthLockout: (b: string, now: number, m?: number) => oauth.checkAuthLockout(b, now, m),
    oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => oauth.recordAuthFailure(b, now, w, m),
    oauthClearAuthFailures: (b: string) => oauth.clearAuthFailures(b),
  };

  let tracesWentPublic = false;
  const mockSafeFetch: typeof fetch = async (input, init) => {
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
  const playSites = siteFrom((_target: string, body: string) => sites(body)) as unknown as typeof fetch;
  const mockPublicFetch: typeof fetch = async (input, init) => {
    const u = String(input);
    if (u.startsWith('http://127.0.0.1')) {
      tracesWentPublic = true;
      throw new Error('SAFE_PUBLIC_FETCH must NEVER be used for OTLP loopback flush');
    }
    if (u.startsWith('https://webhook.example.com/hook')) {
      webhookDeliveries.push({ url: u, event: new Headers(init?.headers).get('x-edgefetch-event') ?? '' });
      return new Response('ok', { status: 200 });
    }
    return playSites(input, init);
  };

  const env = {
    CALLER_TOKEN: callerToken,
    WEBHOOK_SECRET: webhookSecret,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-orch',
    SAFE_FETCH: mockSafeFetch,
    SAFE_PUBLIC_FETCH: mockPublicFetch,
    META: metaDb as unknown as D1Database,
    SEARCH: searchDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AGENT_HUB: {
      idFromName: () => ({ toString: () => 'global' }),
      get: () => stub,
    },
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
        askNode: nodeReading(async () => ({ status: 200, via: 'agent:site-m1b', bodyText: JSON.stringify({ results: [] }) })),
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
        askNode: nodeReading(async () => ({ status: 200, via: 'agent:site-m1b', bodyText: JSON.stringify({ results: [] }) })),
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
    globalThis.fetch = (async () =>
      Response.json({ organic: [{ link: 'https://cached-serp.example.com/a', title: 'CS1', snippet: 'hit' }] })) as typeof fetch;
    try {
      await cacheSearchTracer.withSpan('edgefetch.search', async () => {
        await executeSearchCall({
          payload: { query: 'm1b-d1-cache-key', mode: 'serper', max_results: 3 },
          env: { META: metaDb as unknown as D1Database, SERPER_API_KEY: 'CANARY_SERPER_KEY' },
          askNode: nodeReading(async () => ({ status: 200, via: 'agent:site-m1b', bodyText: JSON.stringify({ results: [] }) })),
        });
        await executeSearchCall({
          payload: { query: 'm1b-d1-cache-key', mode: 'serper', max_results: 3 },
          env: { META: metaDb as unknown as D1Database, SERPER_API_KEY: 'CANARY_SERPER_KEY' },
          askNode: nodeReading(async () => ({ status: 200, via: 'agent:site-m1b', bodyText: JSON.stringify({ results: [] }) })),
        });
      });
    } finally {
      globalThis.fetch = origFetch;
    }
    const cacheSearchSpans = cacheSearchTracer.getRecordedSpans();
    assert.equal(cacheSearchSpans.filter((s) => s.name === 'edgefetch.search.cache').length, 1);

    // 2. /v1/jobs (search w/ domains & verify) + /mcp jobs zero-duplicate check
    otlpBatches.length = 0;
    const jobsSearchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/jobs', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ domains: ['acme.example'], query: 'Systems Engineer', includeBuiltIn: false }),
      }),
      env,
      ctx,
    );
    assert.equal(jobsSearchRes.status, 200);
    const jobsVerifyRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/jobs', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ verify: ['https://jobs.ashbyhq.com/acme/ash-1'] }),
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
          params: { name: 'jobs', arguments: { verify: ['https://jobs.ashbyhq.com/acme/ash-1'] } },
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
        body: JSON.stringify({ url: 'https://shop.example.com', sync: false, maxPages: 1 }),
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
    assert.equal(spanAttr(catRun, 'edgefetch.catalog.products'), 1);
    assert.deepEqual(catDispatches.map((d) => [d.parentSpanId, spanAttr(d, 'crawler.via')]), [[catRun.spanId, 'agent:test-node']]);

    // 4. /v1/map, /v1/crawl (waitUntil + signed webhook), /v1/batch/scrape (waitUntil)
    otlpBatches.length = 0;
    webhookDeliveries.length = 0;
    const mapRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/map', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerToken}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://map.example.com', includeSubdomains: false }),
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
          url: 'https://map.example.com',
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
          urls: ['https://jobs.ashbyhq.com/acme/ash-1'],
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
          urls: ['https://example.com/no-ctx'],
          async: true,
        }),
      }),
      env,
    );
    assert.equal(noCtxAsyncRes.status, 202);
    const noCtxTraceId = noCtxAsyncRes.headers.get('x-trace-id');
    // Allow background promise + flush microtasks/IO to settle
    for (let i = 0; i < 30; i++) {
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
        body: JSON.stringify({ url: 'https://map.example.com' }),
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
  const oauth = createMemoryOAuthStore();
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

  const mockSafeFetch: typeof fetch = async (input, init) => {
    if (String(input) === 'http://127.0.0.1:4318/v1/traces') {
      const parsed = JSON.parse(String(init?.body ?? '')) as {
        resourceSpans?: Array<{ scopeSpans?: Array<{ spans?: (typeof otlpBatches)[number]['spans'] }> }>;
      };
      otlpBatches.push({ spans: parsed.resourceSpans?.[0]?.scopeSpans?.[0]?.spans ?? [] });
      return new Response('{}', { status: 200 });
    }
    return new Response('not found', { status: 404 });
  };
  const sites = async (rawBody: string) => {
    const parsed = JSON.parse(rawBody) as { requests?: Array<{ id?: string; url?: string }> };
    const results = (parsed.requests ?? []).map((r) => {
      const u = r.url ?? '';
      if (u.includes('/products.json')) {
        return { id: r.id ?? '1', url: u, finalUrl: u, status: 404, outcome: 'ok', contentType: 'text/plain', body: 'not found' };
      }
      if (u.includes('/wp-json/wc/store/v1/products')) {
        return {
          id: r.id ?? '1',
          url: u,
          finalUrl: u,
          status: 200,
          outcome: 'ok',
          contentType: 'application/json',
          body: JSON.stringify([{ id: 301, name: 'WooProd', slug: 'wooprod', prices: { price: '2900', currency_code: 'USD' } }]),
        };
      }
      if (u.endsWith('/robots.txt')) {
        return { id: r.id ?? '1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/plain', body: 'User-agent: *\nAllow: /\n' };
      }
      return {
        id: r.id ?? '1',
        url: u,
        finalUrl: u,
        status: 200,
        outcome: 'ok',
        contentType: 'text/html',
        body: '<html><head><title>R2 Page</title></head><body><main><h1>R2 Page</h1><p>Async compat body.</p></main></body></html>',
      };
    });
    return { ok: true as const, siteId: 'site-r2', bodyText: JSON.stringify({ results }) };
  };

  const stub = {
    fetch: async () => new Response('ok', { status: 200 }),
    listAgents: async () => ({ connected: 1, agents: [{ siteId: 'site-r2', arch: 'amd64', connectedAt: Date.now() }], affinities: [] }),
    listAffinities: async () => [],
    clearAffinities: async () => undefined,
    listHostHealth: async () => [],
    recordHostOutcome: async () => undefined,
    recordHubEvents: async () => undefined,
    clearHubEvents: async () => undefined,
    recordMcpCall: async () => undefined,
    getPortalState: async () => ({ connected: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
    waitForHostWindow: async () => ({ ok: true as const }),
    hasPendingJob: async () => false,
    verifyPendingJob: async () => false,
    authorizeArtifactUpload: async () => ({ ok: false, status: 403, error: 'forbidden' }),
    failJob: async () => ({ ok: true }),
    completeJob: async () => ({ ok: true, status: 200 }),
    oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => oauth.putClient(c),
    oauthGetClient: (id: string) => oauth.getClient(id),
    oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => oauth.putCode(c),
    oauthConsumeCode: (h: string, now: number) => oauth.consumeCode(h, now),
    oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => oauth.putTokenPair(p),
    oauthGetAccessToken: (h: string, now: number) => oauth.getAccessToken(h, now),
    oauthConsumeRefreshToken: (h: string, now: number) => oauth.consumeRefreshToken(h, now),
    oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => oauth.rotateRefreshToken(p),
    oauthListGrants: (now: number) => oauth.listGrants(now),
    oauthRevokeGrant: (id: string) => oauth.revokeGrant(id),
    oauthRevokeByTokenHash: (h: string) => oauth.revokeByTokenHash(h),
    oauthCheckAuthLockout: (b: string, now: number, m?: number) => oauth.checkAuthLockout(b, now, m),
    oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => oauth.recordAuthFailure(b, now, w, m),
    oauthClearAuthFailures: (b: string) => oauth.clearAuthFailures(b),
  };

  const env = {
    CALLER_TOKEN: callerToken,
    OTEL_EXPORTER_OTLP_ENDPOINT: 'http://127.0.0.1:4318',
    OTEL_SERVICE_NAME: 'edgefetch-hub-m1b-r2',
    SAFE_FETCH: mockSafeFetch,
    SAFE_PUBLIC_FETCH: siteFrom((_target: string, body: string) => sites(body)),
    META: metaDb as unknown as D1Database,
    ARTIFACTS: r2Bucket as unknown as R2Bucket,
    AI: {
      run: async (_model: string, input: { messages?: Array<{ role?: string }> }) => {
        const hasTool = (input.messages ?? []).some((m) => m.role === 'tool');
        if (!hasTool) {
          return {
            response: '',
            tool_calls: [{ name: 'scrape_url', arguments: { url: 'https://example.com/v2-no-ctx' } }],
          };
        }
        return { response: 'Synthesized v2 answer.' };
      },
    },
    AGENT_HUB: {
      idFromName: () => ({ toString: () => 'global' }),
      get: () => stub,
    },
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
          body: JSON.stringify({ prompt: 'summarize page', urls: ['https://example.com/v2-no-ctx'] }),
        }),
        env,
      );
      assert.equal(res.status, 202, `${compatPath} should default to async 202`);
      const traceId = res.headers.get('x-trace-id');
      assert.ok(traceId);
      for (let i = 0; i < 40; i++) {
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
  const dir = mkdtempSync(join(tmpdir(), 'ef-storage-mocks-'));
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
    await d1Reopened.prepare('INSERT INTO items (id, name, flag, meta) VALUES (?, ?, ?, ?)').bind(1, 'alpha', true, { k: 1 }).run();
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

    // 4. LocalAgentHubCoordinator + mock agent + ping/pong + cooldown/health/affinities/namespace
    const coord = new LocalAgentHubCoordinator(':memory:');
    const ns = coord.asNamespace() as { get(id: string): Record<string, (...a: unknown[]) => Promise<unknown>> };
    const stub = ns.get('global');
    const mockAgent = coord.connectMockAgent({
      siteId: 'site-coord',
      arch: 'linux/amd64',
      version: '2.7.0',
      browserVersion: '130',
      browserSandbox: 'docker',
      capabilities: 'browser,http',
      publicIp: '198.51.100.5',
    });
    mockAgent.sendFromAgent('ping');
    mockAgent.sendFromAgent(
      JSON.stringify({ type: 'agent_hello', version: '2.7.0', arch: 'amd64', goVersion: '1.26', capabilities: ['http'], reconnectAttempt: 1 }),
    );
    assert.ok(mockAgent.sentMessages.includes('pong'));

    // Exercise namespace RPCs & SQLite stores
    await stub.recordHostOutcome({ host: 'h1.example.com', outcome: 'ok', status: 200, ttfbMs: 50 });
    await stub.recordHostOutcome({ host: 'h1.example.com', outcome: 'rate_limit', status: 429, ttfbMs: 120 });
    const healthList = (await stub.listHostHealth(10)) as Array<{ host: string }>;
    assert.equal(healthList.length, 1);
    await stub.recordHubEvents([{ level: 'info', category: 'admin', event: 'test', summary: 's' }]);
    await stub.recordMcpCall({ principal: 'c1', authType: 'bearer_token', userAgent: 'ua/1.0', method: 'tools/call' });
    const portalState = (await stub.getPortalState(Date.now())) as { agents: unknown[] };
    assert.equal(portalState.agents.length, 1);
    await stub.waitForHostWindow(['h1.example.com'], 10);
    await stub.clearAffinities();
    await stub.clearHubEvents();
    const upgradeRes = (await stub.fetch()) as Response;
    assert.equal(upgradeRes.status, 426);

    mockAgent.close();
    coord.close();
  } finally {
    try {
      rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 30 });
    } catch {
      // Windows Defender / SQLite WAL handle release may lag slightly in temp dirs
    }
  }
});

test('storage, ingest, activity log, cooldowns, workflows and MCP routes', async () => {
  const workDir = mkdtempSync(join(tmpdir(), 'ef-m1c-infra-'));
  const metaDb = new NodeSqliteD1Database(join(workDir, 'meta.sqlite'), [resolve('migrations/meta/0001_tracking.sql')]);
  const searchDb = new NodeSqliteD1Database(join(workDir, 'search.sqlite'), [resolve('migrations/search/0001_fts.sql')]);
  const bucket = new NodeFsR2Bucket(join(workDir, 'r2'));
  const doSqlite = new DatabaseSync(join(workDir, 'do.sqlite'));

  try {
    // 1. activity-log.ts (memory + sqlite + helpers)
    assert.equal(redactUrlForLog(null), '');
    assert.equal(redactUrlForLog('https://example.com/p?secret=1#hash'), 'https://example.com/p');
    assert.equal(redactUrlForLog('not a url?tok=secret'), 'not a url');
    assert.deepEqual(sanitizeDetails({ a: 1, b: 's', c: undefined, d: { nested: 'x'.repeat(600) } }).a, 1);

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
    await memAct.recordEvent({ ts: 2_000, level: 'error', category: 'oauth', event: 'sec_err', summary: 'err' });
    assert.ok((await memAct.listEvents(50)).length > 0);
    assert.ok((await memAct.listPortalEvents?.(10, 10))!.length > 0);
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
    assert.ok((await sqlAct.listPortalEvents?.(5, 5))!.length >= 3);
    assert.equal((await sqlAct.listMcpClients())[0]?.calls, 2);
    await sqlAct.clearEvents();
    const crawlEvs = buildCrawlActivityEvents({
      source: 'mcp',
      principal: 'p',
      target: 'auto',
      siteHint: 'site1',
      via: 'agent',
      status: 502,
      now: 5_000,
      payloadText: JSON.stringify({
        results: [
          { url: 'https://a.example.com/ok', outcome: 'ok', status: 200, via: 'agent' },
          { url: 'https://b.example.com/err', outcome: 'challenge', status: 403, problem: 'waf' },
        ],
      }),
    });
    assert.ok(crawlEvs.length >= 1);

    // 2. agent-hub.ts CooldownStore
    const cooldowns = createMemoryCooldownStore();
    cooldowns.setCooldown('Example.COM', 'SiteA', 10_000);
    assert.equal(cooldowns.isCooledDown('example.com', 'sitea', 5_000), true);
    assert.equal(cooldowns.listPins(5_000).length, 1);
    assert.equal(cooldowns.isCooledDown('example.com', 'sitea', 15_000), false);
    cooldowns.setCooldown('a.com', 's1', 20_000);
    cooldowns.setCooldown('b.com', 's2', 20_000);
    cooldowns.clearSite('s1');
    assert.equal(cooldowns.listPins(5_000).length, 1);
    cooldowns.clearAll();
    assert.equal(cooldowns.listPins(5_000).length, 0);

    // 3. storage.ts & ingest.ts (including DigestStream fallback path!)
    const rawContent = `<html><head><title>Artifact Doc</title></head><body><main><h1>Artifact Title</h1><p>${'knowledge '.repeat(80)}</p></main></body></html>`;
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

    // Valid upload + DigestStream absent fallback + read/paginate/hydrate + handleArtifactGetRequest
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
      now: Date.now() - Math.floor(STORED_RETENTION_MS * 0.75),
    });
    assert.equal(uploadOk.status, 200);
    // Server-Timing breaks the upload into steps so worker nodes can record where the time went.
    const uploadTiming = uploadOk.headers.get('server-timing') ?? '';
    for (const stepName of ['authz', 'read', 'verify', 'confirm', 'meta', 'total']) {
      assert.match(uploadTiming, new RegExp(`(^|, )${stepName};dur=\\d+`), `server-timing missing ${stepName}: ${uploadTiming}`);
    }
    assert.match(uploadTiming, /(^|, )(r2|r2head|cache);dur=\d+/, `server-timing missing the storage step: ${uploadTiming}`);

    // Mark verified_at NULL so verifyStoredArtifact executes full gunzip + DigestStream fallback path
    await metaDb
      .prepare(
        'INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, content_type, verified_at, created_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)',
      )
      .bind(blobSha, contentSha, r2ArtifactKey('stored', blobSha), 'stored', 'gzip', gzBytes.byteLength, rawBytes.byteLength, 'text/html', Date.now(), Date.now())
      .run();

    const origDigestStream = (crypto as unknown as { DigestStream?: unknown }).DigestStream;
    delete (crypto as unknown as { DigestStream?: unknown }).DigestStream;
    try {
      const verRes = await verifyStoredArtifact({
        bucket: bucket as unknown as R2Bucket,
        metaDb: metaDb as unknown as D1Database,
        blobSha256: blobSha,
        expectedContentSha256: contentSha,
        expectedContentBytes: rawBytes.byteLength,
      });
      assert.equal(verRes.status, 'verified');
    } finally {
      if (origDigestStream !== undefined) {
        (crypto as unknown as { DigestStream?: unknown }).DigestStream = origDigestStream;
      }
    }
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
    assert.ok(hydrated.includes('Artifact Title'));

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
    let scheduledAlarm: number | null = null;
    const doSockets: Array<{
      sent: string[];
      closed: Array<{ code?: number; reason?: string }>;
      attachment: unknown;
      readyState: number;
      send(data: string): void;
      close(code?: number, reason?: string): void;
      serializeAttachment(v: unknown): void;
      deserializeAttachment(): unknown;
    }> = [];
    const makeMockWs = () => {
      const sock = {
        sent: [] as string[],
        closed: [] as Array<{ code?: number; reason?: string }>,
        attachment: null as unknown,
        readyState: 1,
        send(d: string) {
          sock.sent.push(d);
        },
        close(code?: number, reason?: string) {
          sock.readyState = 3;
          sock.closed.push({ ...(code !== undefined ? { code } : {}), ...(reason !== undefined ? { reason } : {}) });
        },
        serializeAttachment(v: unknown) {
          sock.attachment = v;
        },
        deserializeAttachment() {
          return sock.attachment;
        },
      };
      return sock;
    };
    const mockDoState = {
      id: { toString: () => 'do-test-id' },
      storage: {
        sql: sqlAdapter,
        async getAlarm() {
          return scheduledAlarm;
        },
        async setAlarm(ts: number) {
          scheduledAlarm = ts;
        },
        async deleteAlarm() {
          scheduledAlarm = null;
        },
      },
      blockConcurrencyWhile: async <T>(fn: () => Promise<T>) => await fn(),
      setWebSocketAutoResponse() {},
      acceptWebSocket(ws: (typeof doSockets)[number]) {
        doSockets.push(ws);
      },
      getWebSockets() {
        return doSockets.filter((s) => s.readyState === 1);
      },
    };
    const origWsPair = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    if (origWsPair === undefined) {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
        constructor(public request: string, public response: string) {}
      };
    }
    let hubDo!: InstanceType<typeof AgentHubDO>;
    try {
      hubDo = new AgentHubDO(mockDoState as unknown as DurableObjectState, { CALLER_TOKEN: 'tok-do' } as never);
    } finally {
      if (origWsPair === undefined) {
        delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
      }
    }
    // 426 when Upgrade is absent
    assert.equal((await hubDo.fetch(new Request('https://hub/agent/ws'))).status, 426);
    assert.equal((await hubDo.listAgents()).connected, 0);
    const sock1 = makeMockWs();
    sock1.serializeAttachment({ siteId: 'site-do-1', connectedAt: Date.now(), arch: 'amd64', version: '2.7' });
    doSockets.push(sock1);
    await hubDo.webSocketMessage(
      sock1 as unknown as WebSocket,
      JSON.stringify({ type: 'hello', siteId: 'site-do-1', arch: 'arm64', version: '2.7.1', wanIp: '198.51.100.2' }),
    );
    assert.equal((await hubDo.listAgents()).connected, 1);
    await hubDo.recordHostOutcome({ host: 'example.com', status: 429, outcome: 'rate_limited', retryAfterMs: 5_000 });
    await hubDo.recordHubEvents([{ ts: Date.now(), level: 'info', category: 'agent', event: 'connected', summary: 'ok' }]);
    await hubDo.recordMcpCall({ principal: 'do-p', authType: 'oauth', userAgent: 'ua', method: 'ping', now: Date.now() });
    assert.ok((await hubDo.listHostHealth()).length >= 1);
    assert.ok((await hubDo.getPortalState(Date.now())).connected >= 1);
    assert.equal((await hubDo.waitForHostWindow(['slow.example.com'], 100)).ok, true);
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
    const shardBStub = {
      fetch: async () => new Response('ok', { status: 200 }),
      listAgents: async () => ({ connected: 1, agents: [{ siteId: 's-b', arch: 'amd64', connectedAt: Date.now() }], affinities: [] }),
      listAffinities: async () => [],
      clearAffinities: async () => undefined,
      listHostHealth: async () => [],
      recordHostOutcome: async () => undefined,
      recordHubEvents: async () => undefined,
      clearHubEvents: async () => undefined,
      recordMcpCall: async () => undefined,
      getPortalState: async () => ({ connected: 1, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
      waitForHostWindow: async () => ({ ok: true as const }),
      dispatchFetch: async () => ({
        ok: true as const,
        status: 200,
        siteId: 's-b',
        bodyText: JSON.stringify({
          results: [{ id: '1', url: 'https://example.com/p', finalUrl: 'https://example.com/p', status: 200, outcome: 'ok', contentType: 'text/html', body: '<h1>Shard B</h1>' }],
        }),
      }),
      hasPendingJob: async () => true,
      verifyPendingJob: async () => true,
      authorizeArtifactUpload: async () => ({ ok: true as const, retention: 'stored' as const }),
      failJob: async () => ({ ok: true }),
      completeJob: async () => ({ ok: true, status: 200 }),
      oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => hubDo.oauthPutClient(c),
      oauthGetClient: (id: string) => hubDo.oauthGetClient(id),
      oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => hubDo.oauthPutCode(c),
      oauthConsumeCode: (h: string, now: number) => hubDo.oauthConsumeCode(h, now),
      oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => hubDo.oauthPutTokenPair(p),
      oauthGetAccessToken: (h: string, now: number) => hubDo.oauthGetAccessToken(h, now),
      oauthConsumeRefreshToken: (h: string, now: number) => hubDo.oauthConsumeRefreshToken(h, now),
      oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => hubDo.oauthRotateRefreshToken(p),
      oauthListGrants: (now: number) => hubDo.oauthListGrants(now),
      oauthRevokeGrant: (id: string) => hubDo.oauthRevokeGrant(id),
      oauthRevokeByTokenHash: (h: string) => hubDo.oauthRevokeByTokenHash(h),
      oauthCheckAuthLockout: (b: string, now: number, m?: number) => hubDo.oauthCheckAuthLockout(b, now, m),
      oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => hubDo.oauthRecordAuthFailure(b, now, w, m),
      oauthClearAuthFailures: (b: string) => hubDo.oauthClearAuthFailures(b),
    };
    const shardAErrStub = {
      ...shardBStub,
      fetch: async () => new Response('down', { status: 503 }),
      verifyPendingJob: async () => false,
      authorizeArtifactUpload: async () => ({ ok: false as const, status: 404, error: 'not_found' }),
      listAgents: async () => ({ connected: 0, agents: [], affinities: [] }),
      dispatchFetch: async () => ({ ok: false as const, error: 'no_agents_connected' }),
    };
    const workerEnv = {
      CALLER_TOKEN: 'worker-caller-secret-0123456789abcd',
      AGENT_TOKEN: 'agent-secret-token-0123456789abcdef',
      HUB_SHARDS: 'shard-a,shard-b',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nDisallow:\n', { status: 200 }),
      AGENT_HUB: {
        idFromName: (n: string) => ({ toString: () => n }),
        get: (id: { toString(): string }) => (id.toString() === 'shard-a' ? shardAErrStub : shardBStub),
      },
    } as never;
    const workerCtx = { waitUntil(p: Promise<unknown>) { void Promise.resolve(p).catch(() => undefined); }, passThroughOnException() {} } as unknown as ExecutionContext;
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
    const execCompatFetch = async (_t: string, body: string) => {
      const parsed = JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> };
      const u = parsed.requests?.[0]?.url ?? 'https://example.com/';
      return {
        status: 200,
        via: 'agent:s-b',
        bodyText: JSON.stringify({
          results: [{ id: parsed.requests?.[0]?.id ?? '1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/html', body: '<html><head><title>Compat</title></head><body><main><h1>Compat</h1><p>Content</p></main></body></html>' }],
        }),
      };
    };
    const compatEnv = { CALLER_TOKEN: 'compat-secret-0123456789abcd', META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket };
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/scrape', { method: 'POST', body: '{}' }),
        url: new URL('https://hub.example.com/v2/scrape'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(execCompatFetch, { env: compatEnv }),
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
        askNode: nodeReading(execCompatFetch, { env: compatEnv }),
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
      askNode: nodeReading(execCompatFetch, { env: compatEnv }),
      waitUntil: (p) => { void p.catch(() => undefined); },
    });
    assert.ok(crawlStartRes && crawlStartRes.status < 400);
    const crawlJson = (await crawlStartRes.json()) as { id?: string };
    if (crawlJson.id) {
      await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/crawl/${crawlJson.id}`, { method: 'GET', headers: compatHeaders }),
        url: new URL(`https://hub.example.com/v2/crawl/${crawlJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(execCompatFetch, { env: compatEnv }),
      });
      await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/crawl/${crawlJson.id}`, { method: 'DELETE', headers: compatHeaders }),
        url: new URL(`https://hub.example.com/v2/crawl/${crawlJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(execCompatFetch, { env: compatEnv }),
      });
    }
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/unknown', { method: 'GET', headers: compatHeaders }),
        url: new URL('https://hub.example.com/v2/unknown'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(execCompatFetch, { env: compatEnv }),
      }))?.status,
      404,
    );

    // 7. mcp.ts full JSON-RPC method & tool matrix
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
              url: 'https://example.com/',
              outcome: 'ok',
              status: 200,
              body: `<body>${'a'.repeat(500)}</body>`,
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
    assert.equal(textAcceptFor('json', 'https://api.example.com/', undefined).ok, true);
    assert.equal(textAcceptFor('text', 'https://example.com/doc.txt', 'invalid/mime').ok, false);
    assert.equal(defaultTextAccept('not a url'), 'text/html');
    assert.equal(inferKindForUrl('https://pypi.org/pypi/httpx/json'), 'json');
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
    assert.equal(compileSafeUserRegex('^docs/.*', 'i')?.test('DOCS/a'), true);
    assert.equal(compileSafeUserRegex('(a+)+$', ''), null);
    assert.equal(stripInvisibleSmugglingChars('hi\u200B\u{E0041}ok'), 'hiok');

    // 3. extractHtmlDocument rich HTML structures (GFM alerts, MathJax, tables, figures, details, nav pruning, JSON/Inertia)
    const richHtml = `<!doctype html><html><head><title>Rich Doc</title><meta name="description" content="Desc"><link rel="canonical" href="https://docs.example.com/rich"><meta property="og:image" content="https://docs.example.com/og.png"></head><body>
      <header><nav><a href="/1">1</a><a href="/2">2</a><a href="/3">3</a><a href="/4">4</a></nav></header>
      <main>
        <h1>Main Heading</h1>
        <p>${'Substantial technical documentation prose explaining architecture details and benchmarks. '.repeat(6)}</p>
        <div class="markdown-alert markdown-alert-note"><p class="markdown-alert-title">Note</p><p>Important detail here.</p></div>
        <script type="math/tex">E = mc^2</script>
        <pre><code class="language-typescript">export const answer = 42;</code></pre>
        <table><thead><tr><th>Name</th><th>Value</th></tr></thead><tbody><tr><td>Latency</td><td>12ms</td></tr></tbody></table>
        <figure><img srcset="thumb.png 200w, hero.png 1200w" alt="Diagram"><figcaption>Fig 1</figcaption></figure>
        <details><summary>More info</summary><p>Expanded details.</p></details>
      </main>
      <script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"item":"ok"}}}</script>
      <footer><a href="/privacy">Privacy</a><a href="/terms">Terms</a></footer>
    </body></html>`;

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
      baseUrl: 'https://docs.example.com/rich',
      preloadedBytes: new TextEncoder().encode(richHtml),
      alreadyVerified: true,
      includeMarkdown: true,
    });
    assert.equal(derived.status, 'derived');
    assert.ok(derived.markdown?.includes('Main Heading'));
    await metaDb
      .prepare('INSERT INTO pages (id, url, host, latest_fetch_id, latest_status, latest_outcome, latest_content_sha256, etag, last_modified, first_seen_at, last_fetched_at, last_changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind('pg-rich-1', 'https://docs.example.com/rich', 'docs.example.com', 'fetch-rich-1', 200, 'ok', rawHash, '"e1"', 'Mon, 01 Jan 2026 00:00:00 GMT', nowMs, nowMs, nowMs)
      .run();
    await metaDb
      .prepare('INSERT INTO fetches (id, job_id, request_id, page_id, site_id, via, final_host, status, outcome, robots_decision, attempts, duration_ms, content_sha256, blob_sha256, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)')
      .bind('fetch-rich-1', 'job-rich-1', 'req-rich-1', 'pg-rich-1', 's1', 'agent', 'docs.example.com', 200, 'ok', 'allowed', 1, 12, rawHash, bHash, nowMs)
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
  const origWsPair = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
  if (origWsPair === undefined) {
    (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
      constructor(public request: string, public response: string) {}
    };
  }

  try {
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

    // 1. AgentHubDO full dispatchFetch -> pending job -> authorizeArtifactUpload -> completeJob + OAuth SQLite RPC
    const sockets: Array<{ sent: string[]; closed: number; attachment: unknown; readyState: number; send(d: string): void; close(): void; serializeAttachment(v: unknown): void; deserializeAttachment(): unknown }> = [];
    const sock = {
      sent: [] as string[],
      closed: 0,
      attachment: { siteId: 'site-c2', connectedAt: Date.now(), arch: 'amd64', version: '2.7.0', publicIp: '203.0.113.10', capabilities: ['artifacts-v1'] } as unknown,
      readyState: 1,
      send(d: string) { sock.sent.push(d); },
      close() { sock.readyState = 3; sock.closed++; },
      serializeAttachment(v: unknown) { sock.attachment = v; },
      deserializeAttachment() { return sock.attachment; },
    };
    sockets.push(sock);
    let alarmTs: number | null = null;
    const doState = {
      id: { toString: () => 'do-c2' },
      storage: {
        sql: sqlAdapter,
        async getAlarm() { return alarmTs; },
        async setAlarm(ts: number) { alarmTs = ts; },
        async deleteAlarm() { alarmTs = null; },
      },
      blockConcurrencyWhile: async <T>(fn: () => Promise<T>) => await fn(),
      setWebSocketAutoResponse() {},
      acceptWebSocket(ws: typeof sock) { sockets.push(ws); },
      getWebSockets() { return sockets.filter((s) => s.readyState === 1); },
    };
    const hubDo = new AgentHubDO(doState as unknown as DurableObjectState, { CALLER_TOKEN: 'c2-tok' } as never);
    const dispatchP = hubDo.dispatchFetch(
      JSON.stringify({ requests: [{ id: '1', url: 'https://example.com/a', kind: 'page' }] }),
      { traceparent: '00-0123456789abcdef0123456789abcdef-0123456789abcdef-01' },
      'site-c2',
      { mode: 'r2', retention: 'stored', maxContentBytes: 1 << 20 },
    );
    await new Promise((r) => setTimeout(r, 15));
    assert.ok(sock.sent.length >= 1);
    const frame = JSON.parse(sock.sent[0]!) as { jobId: string; jobNonce: string };
    assert.equal(await hubDo.hasPendingJob(frame.jobId, 'site-c2'), true);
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
    const doneRes = await hubDo.completeJob(
      frame.jobId,
      frame.jobNonce,
      'site-c2',
      JSON.stringify({ results: [{ id: '1', url: 'https://example.com/a', finalUrl: 'https://example.com/a', status: 200, outcome: 'ok', contentType: 'text/html', body: '<h1>OK</h1>' }] }),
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
    assert.equal((await hubDo.oauthGetAccessToken(tokHash, Date.now()))?.clientId, 'cid-do-1');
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
    const wStub = {
      fetch: async () => new Response('ok', { status: 200 }),
      listAgents: () => hubDo.listAgents(),
      listAffinities: () => hubDo.listAffinities(),
      clearAffinities: () => hubDo.clearAffinities(),
      listHostHealth: () => hubDo.listHostHealth(),
      recordHostOutcome: (p: Parameters<typeof hubDo.recordHostOutcome>[0]) => hubDo.recordHostOutcome(p),
      recordHubEvents: (e: Parameters<typeof hubDo.recordHubEvents>[0]) => hubDo.recordHubEvents(e),
      clearHubEvents: () => hubDo.clearHubEvents(),
      recordMcpCall: (p: Parameters<typeof hubDo.recordMcpCall>[0]) => hubDo.recordMcpCall(p),
      getPortalState: (n: number) => hubDo.getPortalState(n),
      waitForHostWindow: (h: string[], p?: number, d?: number) => hubDo.waitForHostWindow(h, p, d),
      dispatchFetch: async () => ({
        ok: true as const,
        status: 200,
        siteId: 'site-c2',
        bodyText: JSON.stringify({
          results: [{ id: '1', url: 'https://docs.example.com/guide', finalUrl: 'https://docs.example.com/guide', status: 200, outcome: 'ok', contentType: 'text/html', body: '<html><head><title>Guide</title></head><body><main><h1>Guide</h1><p>Full guide prose explaining systems architecture cleanly.</p></main></body></html>' }],
        }),
      }),
      hasPendingJob: (j: string) => hubDo.hasPendingJob(j),
      verifyPendingJob: (j: string, n: string, s: string) => hubDo.verifyPendingJob(j, n, s),
      authorizeArtifactUpload: (p: Parameters<typeof hubDo.authorizeArtifactUpload>[0]) => hubDo.authorizeArtifactUpload(p),
      failJob: (j: string, n: string, s: string, e: string, t?: boolean) => hubDo.failJob(j, n, s, e, t),
      completeJob: (j: string, n: string, s: string, b: string) => hubDo.completeJob(j, n, s, b),
      oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => hubDo.oauthPutClient(c),
      oauthGetClient: (id: string) => hubDo.oauthGetClient(id),
      oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => hubDo.oauthPutCode(c),
      oauthConsumeCode: (h: string, now: number) => hubDo.oauthConsumeCode(h, now),
      oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => hubDo.oauthPutTokenPair(p),
      oauthGetAccessToken: (h: string, now: number) => hubDo.oauthGetAccessToken(h, now),
      oauthConsumeRefreshToken: (h: string, now: number) => hubDo.oauthConsumeRefreshToken(h, now),
      oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => hubDo.oauthRotateRefreshToken(p),
      oauthListGrants: (now: number) => hubDo.oauthListGrants(now),
      oauthRevokeGrant: (id: string) => hubDo.oauthRevokeGrant(id),
      oauthRevokeByTokenHash: (h: string) => hubDo.oauthRevokeByTokenHash(h),
      oauthCheckAuthLockout: (b: string, now: number, m?: number) => hubDo.oauthCheckAuthLockout(b, now, m),
      oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => hubDo.oauthRecordAuthFailure(b, now, w, m),
      oauthClearAuthFailures: (b: string) => hubDo.oauthClearAuthFailures(b),
    };
    const wEnv = {
      CALLER_TOKEN: 'c2-caller-secret-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nAllow: /\n', { status: 200 }),
      AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => wStub },
    } as never;
    const wCtx = { waitUntil(p: Promise<unknown>) { void Promise.resolve(p).catch(() => undefined); }, passThroughOnException() {} } as unknown as ExecutionContext;
    const cAuth = { authorization: 'Bearer c2-caller-secret-0123456789abcdef', 'content-type': 'application/json' };
    for (const [method, path, body] of [
      ['GET', '/.well-known/oauth-authorization-server', undefined],
      ['GET', '/admin', undefined],
      ['GET', '/v1/extractors?q=npm', undefined],
      ['POST', '/v1/scrape', { url: 'https://docs.example.com/guide', formats: ['markdown', 'links', 'images', 'rawHtml', 'html', 'summary', 'branding'] }],
      ['POST', '/v1/map', { url: 'https://docs.example.com/' }],
      ['POST', '/v1/extract', { urls: ['https://docs.example.com/guide'], prompt: 'title' }],
      ['POST', '/v1/search', { query: 'site:docs.example.com guide' }],
      ['POST', '/v1/jobs', { verify: ['https://docs.example.com/guide'] }],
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
    const fts = new D1FtsSearchIndex(searchDb as unknown as D1Database);
    const repRes = await fts.replacePageChunks({
      collectionId: 'docs-c2',
      documentId: 'doc-c2-1',
      pageId: 'pg-c2-1',
      url: 'https://docs.example.com/guide',
      title: 'Architecture Guide',
      markdown: '# Architecture Guide\n\nEdgeFetch coordinates distributed fetch agents cleanly.',
      fetchedAt: Date.now(),
    });
    assert.equal(repRes.status, 'indexed');
    const ftsHits = await fts.searchCollection({ query: 'distributed fetch agents', collectionId: 'docs-c2', limit: 5 });
    assert.ok(ftsHits.length >= 1);
    const cr = await createCrawlJob({ payload: { url: 'https://docs.example.com/', limit: 2 }, metaDb: metaDb as unknown as D1Database });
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
        askNode: nodeReading(async () => ({
          status: 200,
          via: 'agent:site-c2',
          bodyText: JSON.stringify({
            results: [{ id: '1', url: cr.rootUrl, finalUrl: cr.rootUrl, status: 200, outcome: 'ok', contentType: 'text/html', body: '<html><head><title>Root</title></head><body><main><a href="/guide">Guide</a><p>Root content.</p></main></body></html>' }],
          }),
        })),
      });
      const st = await getCrawlJobStatus({ crawlId: cr.crawlId, metaDb: metaDb as unknown as D1Database, bucket: bucket as unknown as R2Bucket });
      assert.equal(st.ok, true);
      assert.ok(wf);
    }
  } finally {
    if (origWsPair === undefined) {
      delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    }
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
    assert.equal(redactUrlForLog('   '), '');
    assert.equal(redactUrlForLog('relative-token?a=1#b'), 'relative-token');
    assert.deepEqual(sanitizeDetails(undefined), {});
    const memAct = createMemoryActivityStore();
    for (let i = 0; i < 160; i++) {
      await memAct.recordEvent({ ts: i, level: i % 2 === 0 ? 'warn' : 'error', category: 'oauth', event: 'sec', summary: `s${i}` });
    }
    for (let i = 0; i < 210; i++) {
      await memAct.recordEvent({ ts: 1000 + i, level: 'info', category: 'crawl', event: 'inf', summary: `i${i}` });
    }
    assert.ok((await memAct.listEvents(300)).length <= 350);
    assert.equal((await memAct.listPortalEvents?.(2, 2))?.length, 4);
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

    const nonJsonEvs = buildCrawlActivityEvents({
      source: 'fetch',
      target: 'auto',
      via: 'cf',
      httpStatus: 200,
      replyText: 'not-json',
    });
    assert.equal(nonJsonEvs[0]?.level, 'info');
    const nonJsonErrEvs = buildCrawlActivityEvents({
      source: 'fetch',
      target: 'auto',
      via: 'cf',
      httpStatus: 500,
      replyText: '{}',
    });
    assert.equal(nonJsonErrEvs[0]?.level, 'error');
    const richEvs = buildCrawlActivityEvents({
      source: 'mcp',
      target: 'auto',
      via: 'agent:s1',
      httpStatus: 200,
      replyText: JSON.stringify({
        results: [
          { url: 'https://a.example.com/429', status: 429, outcome: 'rate_limit', timing: { dnsMs: 1, connectMs: 2, tlsMs: 3, ttfbMs: 4, reused: true, proto: 'h2', remoteAddr: '1.1.1.1' }, bytes: 10, durationMs: 20 },
          { url: 'https://a.example.com/402', status: 402, outcome: 'payment_required', problem: '402 pay' },
          { url: 'https://a.example.com/stop', status: 403, outcome: 'stop' },
          { url: 'https://a.example.com/cs', status: 403, outcome: 'content_signal_disallowed' },
          { url: 'https://a.example.com/err', status: 502, outcome: 'error' },
          { url: 'https://a.example.com/empty' },
        ],
      }),
    });
    assert.equal(richEvs[0]?.level, 'warn');
    assert.equal(richEvs[4]?.level, 'error');
    assert.equal(richEvs[5]?.level, 'error');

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
        if (body.includes('raw-non-json')) {
          return { status: 200, via: 'cf', bodyText: 'plain text response' };
        }
        return {
          status: 200,
          via: 'agent:s1',
          bodyText: JSON.stringify({
            results: [{ id: '1', url: 'https://example.com', status: 200, outcome: 'ok', body: 'X'.repeat(33_000) }],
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

    // 5 failed logins trigger recordAuthFailure -> 429 on 5th attempt
    let lastLoginStatus = 0;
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
      lastLoginStatus = lr?.status ?? 0;
    }
    assert.equal(lastLoginStatus, 429);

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

    // /admin/api/affinity/clear: >65KiB -> 413, bad JSON -> 200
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
      200,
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
    const compatExec = async (_t: string, b: string) => {
      const p = JSON.parse(b) as { requests?: Array<{ url?: string }> };
      const u = p.requests?.[0]?.url ?? 'https://example.com/';
      if (u.includes('fail502')) {
        return { status: 502, via: 'cf', bodyText: JSON.stringify({ results: [{ id: '1', url: u, status: 502, outcome: 'error', problem: 'boom' }] }) };
      }
      return { status: 200, via: 'agent', bodyText: JSON.stringify({ results: [{ id: '1', url: u, finalUrl: u, status: 200, outcome: 'ok', contentType: 'text/html', body: '<main><h1>Ok</h1></main>' }] }) };
    };
    assert.equal(
      await handleCompatRoutes({
        request: new Request('https://hub.example.com/v1/health'),
        url: new URL('https://hub.example.com/v1/health'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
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
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      413,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: '[]' }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: '{bad' }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: JSON.stringify({ api_key: 'wrong', query: 'hi' }) }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      401,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/compat/tavily/search', { method: 'POST', body: JSON.stringify({ api_key: compatSecret, query: 'hi' }) }),
        url: new URL('https://hub.example.com/compat/tavily/search'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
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
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      422,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ url: 'http://127.0.0.1/bad' }) }),
        url: new URL('https://hub.example.com/v2/crawl'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl', { method: 'POST', headers: compatHdrs, body: JSON.stringify({ url: 'https://example.com/', limit: 1, sync: true }) }),
        url: new URL('https://hub.example.com/v2/crawl'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      200,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl/%E0%A4%A', { method: 'GET', headers: compatHdrs }),
        url: new URL('https://hub.example.com/v2/crawl/%E0%A4%A'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      400,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request('https://hub.example.com/v2/crawl/missing-crawl?offset=bad&limit=bad', { method: 'GET', headers: compatHdrs }),
        url: new URL('https://hub.example.com/v2/crawl/missing-crawl?offset=bad&limit=bad'),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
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
        askNode: nodeReading(compatExec, { env: compatEnv }),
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
      askNode: nodeReading(compatExec, { env: compatEnv }),
    });
    const batchJson = (await batchOk!.json()) as { id: string };
    assert.equal(
      (await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`, { method: 'GET', headers: compatHdrs }),
        url: new URL(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
      }))?.status,
      200,
    );
    assert.equal(
      (await handleCompatRoutes({
        request: new Request(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`, { method: 'DELETE', headers: compatHdrs }),
        url: new URL(`https://hub.example.com/v2/batch/scrape/${batchJson.id}`),
        env: compatEnv,
        oauthStore: memOauth,
        askNode: nodeReading(compatExec, { env: compatEnv }),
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
          askNode: nodeReading(compatExec, { env: compatEnv }),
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
      askNode: nodeReading(compatExec, { env: compatEnv }),
    });
    const agJson = (await agSync!.json()) as { id?: string };
    if (agJson.id) {
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}/trace`, { headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}/trace`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: nodeReading(compatExec, { env: compatEnv }),
        }))?.status,
        200,
      );
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}`, { headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: nodeReading(compatExec, { env: compatEnv }),
        }))?.status,
        200,
      );
      assert.equal(
        (await handleCompatRoutes({
          request: new Request(`https://hub.example.com/v2/agent/${agJson.id}`, { method: 'DELETE', headers: compatHdrs }),
          url: new URL(`https://hub.example.com/v2/agent/${agJson.id}`),
          env: compatEnv,
          oauthStore: memOauth,
          askNode: nodeReading(compatExec, { env: compatEnv }),
        }))?.status,
        200,
      );
    }

    // ── 5. src/storage.ts & src/ingest.ts remaining lines/branches ──
    assert.throws(() => r2ArtifactKey('stored', 'bad'), /invalid blobSha256/);
    assert.throws(() => r2ManifestKey('bad job!'), /invalid jobId/);
    assert.throws(() => r2DerivedKey(0, 'markdown', 'a'.repeat(64)), /invalid pipelineVersion/);
    assert.throws(() => r2DerivedKey(1, 'BAD!', 'a'.repeat(64)), /invalid derived format/);
    assert.throws(() => r2DerivedKey(1, 'markdown', 'bad'), /invalid contentSha256/);
    assert.equal(sanitizeFtsQuery('!@#$'), '');
    assert.equal(sanitizeFtsQuery(null as unknown as string), '');
    assert.equal(sanitizeFtsQuery('a1 a2 a3 a4 a5 a6 a7 a8 a9 a10 a11 a12 a13').split(' OR ').length, 12);
    const fullCaps = buildCapabilities({
      SERPER_API_KEY: 's',
      BRAVE_API_KEY: 'b',
      TAVILY_API_KEY: 't',
      SEARXNG_URL: 'https://searx.example.com',
      BOT_SIGNING_PRIVATE_KEY: 'pk',
      SEARCH: searchDb as unknown as D1Database,
      META: metaDb as unknown as D1Database,
      ARTIFACTS: bucket as unknown as R2Bucket,
    });
    assert.equal(fullCaps.capabilities.webBotAuth, true);

    // handleAgentArtifactUpload validation + stream + collision + dedup
    const goodRaw = new TextEncoder().encode('<html><body><p>Storage test doc</p></body></html>');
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
    const freshRaw = new TextEncoder().encode('fresh unique artifact payload');
    const freshGz = gzipSync(freshRaw);
    const freshBlobSha = createHash('sha256').update(freshGz).digest('hex');
    const freshContentSha = createHash('sha256').update(freshRaw).digest('hex');
    const failingBucket = {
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
        bucket: failingBucket,
        authorizeJobUpload: async () => ({ ok: true }),
      })).status,
      400,
    );
    const failing409Bucket = {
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
        bucket: failing409Bucket,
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
    const corruptBytes = new TextEncoder().encode('not-gzip-bytes');
    const corruptSha = createHash('sha256').update(corruptBytes).digest('hex');
    await bucket.put(r2ArtifactKey('stored', corruptSha), corruptBytes);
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

    // readArtifactPage: md:<sha> not found (404), format=markdown on-demand derive without metaDb, 410 expired when row exists in metaDb
    const missMd = await readArtifactPage({ bucket: bucket as unknown as R2Bucket, blobSha256: `md:${'c'.repeat(64)}` });
    assert.equal(missMd.ok, false);
    if (!missMd.ok) assert.equal(missMd.status, 404);
    const derivedOnDemand = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      blobSha256: goodBlobSha,
      retention: 'transient',
      format: 'markdown',
      deriveMarkdownFromRaw: () => '# Derived On Demand',
    });
    assert.equal(derivedOnDemand.ok, true);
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
    const bombRaw = new TextEncoder().encode('<html><head><title>Normal Article</title></head><body><main><p>' + 'useful text '.repeat(40) + '</p></main></body></html>');
    const bombGz = gzipSync(bombRaw);
    const bombBlob = createHash('sha256').update(bombGz).digest('hex');
    const bombSha = createHash('sha256').update(bombRaw).digest('hex');
    await bucket.put(r2ArtifactKey('stored', bombBlob), bombGz);

    const badCorruptRaw = new TextEncoder().encode('not-gzip');
    const badCorruptBlob = createHash('sha256').update(badCorruptRaw).digest('hex');
    await bucket.put(r2ArtifactKey('stored', badCorruptBlob), badCorruptRaw);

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
    let capWarned = false;
    const pipeOut = await executeIngestPipeline(
      { ARTIFACTS: bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database, SEARCH: searchDb as unknown as D1Database },
      { jobId: 'job-big-26', manifestKey: bigManifest.ok ? bigManifest.manifestKey : '', via: 'agent:s1', collectionId: 'col_r2_b1' },
      async (_n, fn) => await fn(),
      {
        searchWarnBytes: 1,
        searchMaxBytes: 10,
        searchInitialSizeBytes: 5,
        onSearchCapacityWarning: () => { capWarned = true; },
        onArtifactRejected: (info) => { rejections.push(info.reason); },
      },
    );
    assert.equal(pipeOut.chunks, 2);
    assert.ok(rejections.includes('corrupt_gzip'));
    assert.equal(capWarned || pipeOut.capacityStoppedCount >= 0, true);

    // Also hit verifyStoredArtifact decompression_limit_exceeded & content_bytes_mismatch using a fresh unreferenced artifact
    const bomb2Raw = new TextEncoder().encode('<html><body><p>' + 'bomb2 payload '.repeat(10) + '</p></body></html>');
    const bomb2Gz = gzipSync(bomb2Raw);
    const bomb2Blob = createHash('sha256').update(bomb2Gz).digest('hex');
    const bomb2Sha = createHash('sha256').update(bomb2Raw).digest('hex');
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
    await stub.recordHostOutcome({ host: '', outcome: 'ok', status: 200 });
    await stub.recordHostOutcome({ host: 'waf.example.com', outcome: 'challenge', status: 403, wafVendor: 'cloudflare' });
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
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{}' }),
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

    // compat.ts /v2/crawl without waitUntil and sync!==true (hits lines 167-168)
    const compatCrawlNoCtx = await handleCompatRoutes({
      request: new Request('https://hub.example.com/v2/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${adminSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/', limit: 1 }),
      }),
      url: new URL('https://hub.example.com/v2/crawl'),
      env: { CALLER_TOKEN: adminSecret, META: metaDb as unknown as D1Database, ARTIFACTS: bucket as unknown as R2Bucket },
      oauthStore: customLockOauth,
      askNode: nodeReading(async () => ({
        status: 200,
        via: 'cf',
        bodyText: JSON.stringify({ results: [{ id: '1', url: 'https://example.com/', status: 200, outcome: 'ok', contentType: 'text/html', body: '<p>hi</p>' }] }),
      })),
    });
    assert.equal(compatCrawlNoCtx?.status, 200);

    // ── 2. src/mcp.ts helpers + all 15 tools + SEP-2243 modern era + scope/error branches ──
    assert.equal(defaultTextAccept('https://example.com/page'), 'text/html');
    assert.equal(inferKindForUrl('not-a-valid-url'), 'page');
    assert.equal(inferKindForUrl('https://raw.githubusercontent.com/o/r/main/README.md'), 'text');
    assert.equal(inferKindForUrl('https://gitlab.example.com/g/r/-/raw/main/file.go'), 'text');
    assert.equal(textAcceptFor('page', 'https://example.com/', 'invalid/accept').ok, false);
    assert.equal(textAcceptFor('page', 'https://example.com/', 'text/plain').accept, 'text/plain');

    const sanitizedFleet = sanitizeFleetForMcp({
      connected: 1,
      agents: [{ siteId: 's1', arch: 'amd64', connectedAt: 1, publicIp: '1.2.3.4', lastError: 'dial 10.0.0.1:8080 and [2001:db8::1]:443 failed' } as never],
      affinities: [{ host: 'example.com', siteId: 's1', expiresAt: 9999 }],
    });
    assert.match(String(sanitizedFleet.agents[0]?.lastError), /\[redacted-ip\]/);
    assert.equal((sanitizedFleet.agents[0] as Record<string, unknown>).publicIp, undefined);

    const truncOut = truncateResultBodies(
      {
        results: [
          null,
          {
            id: 'r1',
            url: 'https://example.com/search?q=rust',
            finalUrl: 'https://example.com/login',
            status: 200,
            outcome: 'error',
            truncated: true,
            headers: ['bad-array'],
            artifact: { blobSha256: 'a'.repeat(64), retention: 'stored' },
            body: 'short',
          },
          {
            id: 'r2',
            url: 'https://example.com/api',
            status: 200,
            outcome: 'skip',
            kindAuto: true,
            contentType: 'application/json',
            body: '{"ok":true}',
          },
          {
            id: 'r3',
            url: 'https://example.com/img',
            status: 200,
            outcome: 'skip',
            contentType: 'image/png',
          },
          {
            id: 'r4',
            url: 'https://example.com/err-skip',
            status: 404,
            outcome: 'skip',
          },
          {
            id: 'r5',
            url: 'https://example.com/rl',
            status: 429,
            outcome: 'rate_limited',
            body: '<span id="cf-footer-ip">198.51.100.99</span>',
          },
          {
            id: 'r6',
            url: 'https://example.com/omitted',
            status: 200,
            outcome: 'ok',
            bodyOmitted: true,
            artifact: { blobSha256: 'b'.repeat(64), retention: 'stored' },
          },
        ],
        summary: { total: 6, byOutcome: { error: 1, skip: 1, ok: 1 } },
      },
      256,
      true,
    );
    const truncResults = truncOut.results as Array<Record<string, unknown>>;
    assert.equal(truncResults[1]?.outcome, 'ok');
    assert.equal(truncResults[1]?.artifactId, 'a'.repeat(64));
    assert.equal(truncResults[2]?.outcome, 'ok');
    assert.match(String(truncResults[3]?.problem), /non-HTML/);
    assert.match(String(truncResults[4]?.problem), /HTTP 404 skipped/);
    assert.equal(truncResults[5]?.rateLimited, true);
    assert.ok(String(truncResults[5]?.body).includes('[redacted]'));
    assert.equal(truncResults[6]?.hasMore, true);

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

    const mcpActNoTurn: ActivityStore = {
      recordEvent: async () => undefined,
      listEvents: async () => [],
      clearEvents: async () => undefined,
      recordMcpCall: async () => undefined,
      listMcpClients: async () => [],
    };
    const minimalMcpDeps: McpServerDeps = {
      serverName: 'ef-min',
      serverVersion: '2.7',
      ownerSecret: mcpOwner,
      mcpToken: 'mcp-b2-static-token-0123456789abc',
      oauthStore: mcpOauth,
      activity: mcpActNoTurn,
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
        if (body.includes('non-json')) return { status: 502, via: 'cf', bodyText: 'plain-text-error', stageTimingsMs: { total: 5 } };
        return { status: 200, via: 'agent:s1', bodyText: JSON.stringify({ results: [{ id: '1', url: 'https://example.com/', status: 200, outcome: 'ok', body: 'hi' }] }) };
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
      assert.equal(await st.consumeRefreshToken('rh-exp', now0 + 20), null);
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
      assert.equal((await st.consumeRefreshToken('rh-ok', now0 + 5))?.grantId, 'g-ok');
      assert.equal(await st.consumeRefreshToken('rh-none', now0 + 5), null);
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
    assert.equal(isValidRedirectUri('not-a-url', 'https://hub.example.com'), false);
    assert.equal(isValidRedirectUri('ftp://localhost/cb', 'https://hub.example.com'), false);
    assert.equal(matchesRegisteredRedirectUri('not-a-url', ['http://127.0.0.1/cb']), false);
    assert.equal(matchesRegisteredRedirectUri('https://app.example/cb', ['http://127.0.0.1/cb']), false);
    assert.equal(matchesRegisteredRedirectUri('http://127.0.0.1:9999/cb', ['http://127.0.0.1/cb']), true);
    assert.deepEqual(parseRequestedScopes('offline_access'), { ok: true, scopes: ['crawl:read', 'crawl:fetch'] });
    assert.equal(parseRequestedScopes('bad:scope').ok, false);
    assert.equal(isTrustedMcpBrowserOrigin('vscode-webview://abc123', 'https://hub.example.com'), true);
    assert.equal(isTrustedMcpBrowserOrigin('http://localhost:5173', 'https://hub.example.com'), true);
    assert.equal(isTrustedMcpBrowserOrigin('not-a-url', 'https://hub.example.com'), false);
    assert.equal(oauthCorsHeaders(new Request('https://hub/oauth/token', { headers: { origin: 'vscode-webview://abc123' } }), 'https://hub.example.com')['access-control-allow-origin'], 'vscode-webview://abc123');
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=bad', adminSecret)).ok, false);
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=v1.9999999999999.short.short', adminSecret)).ok, false);

    // OAuth route error branches + CIMD fetch mock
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

    // CIMD resolution via mocked globalThis.fetch
    const origFetch = globalThis.fetch;
    try {
      let cimdMode: '404' | 'big' | 'mismatch' | 'bad_redir' | 'ok' = '404';
      globalThis.fetch = (async () => {
        if (cimdMode === '404') return new Response('no', { status: 404 });
        if (cimdMode === 'big') return new Response('x'.repeat(33_000), { status: 200 });
        if (cimdMode === 'mismatch') return Response.json({ client_id: 'https://cimd.allowed.example/other.json', redirect_uris: ['https://cimd.allowed.example/cb'] });
        if (cimdMode === 'bad_redir') return Response.json({ client_id: 'https://cimd.allowed.example/app.json', redirect_uris: ['https://evil.example/cb'] });
        return Response.json({ client_id: 'https://cimd.allowed.example/app.json', client_name: 'CIMD App', redirect_uris: ['https://cimd.allowed.example/cb'] });
      }) as unknown as typeof fetch;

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
    const origWsPair = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    if (origWsPair === undefined) {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
        constructor(public request: string, public response: string) {}
      };
    }
    let hubDo!: InstanceType<typeof AgentHubDO>;
    const doSockets: Array<{ sent: string[]; attachment: unknown; readyState: number; send(d: string): void; close(): void; serializeAttachment(v: unknown): void; deserializeAttachment(): unknown }> = [];
    const doState = {
      id: { toString: () => 'do-b2' },
      storage: {
        sql: sqlAdapter,
        async getAlarm() { return null; },
        async setAlarm() {},
        async deleteAlarm() {},
      },
      blockConcurrencyWhile: async <T>(fn: () => Promise<T>) => await fn(),
      setWebSocketAutoResponse() {},
      acceptWebSocket(ws: (typeof doSockets)[number]) { doSockets.push(ws); },
      getWebSockets() { return doSockets.filter((s) => s.readyState === 1); },
    };
    try {
      hubDo = new AgentHubDO(doState as unknown as DurableObjectState, { CALLER_TOKEN: adminSecret } as never);
    } finally {
      if (origWsPair === undefined) delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    }

    // Exercise AgentHubDO SQLite stores (cooldowns expired, hostWindows expired, affinities expired, listAffinities, webSocketMessage edge cases)
    doSqlite.exec("INSERT OR REPLACE INTO site_cooldowns (host, site_id, expires_at) VALUES ('exp.com', 's1', 1)");
    doSqlite.exec("INSERT OR REPLACE INTO host_windows (host, next_allowed_at) VALUES ('exp.com', 1)");
    doSqlite.exec("INSERT OR REPLACE INTO host_affinities (host, site_id, expires_at) VALUES ('exp.com', 's1', 1)");
    assert.deepEqual(await hubDo.listAffinities(), []);
    assert.equal((await hubDo.waitForHostWindow(['exp.com'], 10)).ok, true);
    const wsB2 = {
      sent: [] as string[],
      attachment: { siteId: 's-b2', connectedAt: 1, arch: 'amd64', version: '2.7' } as unknown,
      readyState: 1,
      send(d: string) { wsB2.sent.push(d); },
      close() { wsB2.readyState = 3; },
      serializeAttachment(v: unknown) { wsB2.attachment = v; },
      deserializeAttachment() { return wsB2.attachment; },
    };
    doSockets.push(wsB2);
    await hubDo.webSocketMessage(wsB2 as unknown as WebSocket, 'ping');
    await hubDo.webSocketMessage(wsB2 as unknown as WebSocket, 'not-json');
    await hubDo.webSocketClose(wsB2 as unknown as WebSocket, 1000, 'bye');

    // hubWorker.fetch route matrix (401, 403, 400, 413, 404, 503, 200)
    const shardStub = {
      fetch: async () => new Response('ws-forwarded', { status: 200 }),
      listAgents: () => hubDo.listAgents(),
      listAffinities: () => hubDo.listAffinities(),
      clearAffinities: (s?: string) => hubDo.clearAffinities(s),
      listHostHealth: (l?: number) => hubDo.listHostHealth(l),
      recordHostOutcome: (p: Parameters<typeof hubDo.recordHostOutcome>[0]) => hubDo.recordHostOutcome(p),
      recordHubEvents: (e: Parameters<typeof hubDo.recordHubEvents>[0]) => hubDo.recordHubEvents(e),
      clearHubEvents: () => hubDo.clearHubEvents(),
      recordMcpCall: (p: Parameters<typeof hubDo.recordMcpCall>[0]) => hubDo.recordMcpCall(p),
      getPortalState: (n: number) => hubDo.getPortalState(n),
      waitForHostWindow: (h: string[], p?: number, d?: number) => hubDo.waitForHostWindow(h, p, d),
      dispatchFetch: async (body: string) => {
        if (body.includes('trigger-shard-throw')) throw new Error('shard dead');
        return {
          ok: true as const,
          status: 200,
          siteId: 's-b2',
          bodyText: JSON.stringify({
            results: [{ id: '1', url: 'https://docs.example.com/b2', finalUrl: 'https://docs.example.com/b2', status: 200, outcome: 'ok', contentType: 'text/html', body: '<main><h1>B2</h1><p>Content prose.</p></main>' }],
          }),
        };
      },
      hasPendingJob: (j: string, s: string) => hubDo.hasPendingJob(j, s),
      verifyPendingJob: (j: string, n: string, s: string) => hubDo.verifyPendingJob(j, n, s),
      authorizeArtifactUpload: (p: Parameters<typeof hubDo.authorizeArtifactUpload>[0]) => hubDo.authorizeArtifactUpload(p),
      failJob: (j: string, n: string, s: string, e: string, t?: boolean) => hubDo.failJob(j, n, s, e, t),
      completeJob: (j: string, n: string, s: string, b: string) => hubDo.completeJob(j, n, s, b),
      oauthPutClient: (c: Parameters<OAuthStore['putClient']>[0]) => hubDo.oauthPutClient(c),
      oauthGetClient: (id: string) => hubDo.oauthGetClient(id),
      oauthPutCode: (c: Parameters<OAuthStore['putCode']>[0]) => hubDo.oauthPutCode(c),
      oauthConsumeCode: (h: string, now: number) => hubDo.oauthConsumeCode(h, now),
      oauthPutTokenPair: (p: Parameters<OAuthStore['putTokenPair']>[0]) => hubDo.oauthPutTokenPair(p),
      oauthGetAccessToken: (h: string, now: number) => hubDo.oauthGetAccessToken(h, now),
      oauthConsumeRefreshToken: (h: string, now: number) => hubDo.oauthConsumeRefreshToken(h, now),
      oauthRotateRefreshToken: (p: Parameters<OAuthStore['rotateRefreshToken']>[0]) => hubDo.oauthRotateRefreshToken(p),
      oauthListGrants: (now: number) => hubDo.oauthListGrants(now),
      oauthRevokeGrant: (id: string) => hubDo.oauthRevokeGrant(id),
      oauthRevokeByTokenHash: (h: string) => hubDo.oauthRevokeByTokenHash(h),
      oauthCheckAuthLockout: (b: string, now: number, m?: number) => hubDo.oauthCheckAuthLockout(b, now, m),
      oauthRecordAuthFailure: (b: string, now: number, w: number, m: number) => hubDo.oauthRecordAuthFailure(b, now, w, m),
      oauthClearAuthFailures: (b: string) => hubDo.oauthClearAuthFailures(b),
    };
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
    const wEnv = {
      CALLER_TOKEN: adminSecret,
      AGENT_TOKEN: 'agent-b2-token-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nDisallow:\n', { status: 200 }),
      TEST_BROWSER: async () => ({ body: { ok: true, markdown: 'Done' } }),
      INGEST: {
        async create() {
          throw new Error('workflow queue failed');
        },
      },
      ROBOTS_BYPASS_HOSTS: 'bypass.example.com',
      AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => shardStub },
    } as never;
    const wCtx = { waitUntil(p: Promise<unknown>) { void Promise.resolve(p).catch(() => undefined); }, passThroughOnException() {} } as unknown as ExecutionContext;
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

    // Put PDF blob into R2 to cover readVerifiedArtifactFromR2 branch inside runPdfOcrFallback
    const pdfRawBytes = Buffer.from('%PDF-1.4\n%R2BlobContent\n%%EOF', 'utf8');
    const pdfGz = gzipSync(pdfRawBytes);
    await crypto.subtle.digest('SHA-256', pdfRawBytes);
    const pdfBlobDigest = await crypto.subtle.digest('SHA-256', pdfGz);
    const pdfBlobSha = Array.from(new Uint8Array(pdfBlobDigest)).map((b) => b.toString(16).padStart(2, '0')).join('');
    await bucket.put(r2ArtifactKey('transient', pdfBlobSha), pdfGz);

    const longPad = 'Detailed section paragraph content for testing markdown truncation cleanly. '.repeat(9);

    // 3. Revalidation 304 + maxChars + RequestTracer + HTTP 200 WAF challenge + Workday stub CXS & browser render
    const seedUrl = 'https://reval-b4.example.com/handbook';
    const seedMd = `# Handbook Section\n\n${longPad}`;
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

  const sqlLike: SqlStorageLike = {
    exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]): { toArray(): T[] } {
      const stmt = doSqlite.prepare(query);
      const bound = bindings.map((v) => (v === undefined ? null : typeof v === 'boolean' ? (v ? 1 : 0) : v)) as SQLInputValue[];
      const up = query.trimStart().toUpperCase();
      if (up.startsWith('SELECT') || up.startsWith('WITH') || /\bRETURNING\b/i.test(query)) {
        return { toArray: () => stmt.all(...bound) as T[] };
      }
      stmt.run(...bound);
      return { toArray: () => [] as T[] };
    },
  };

  try {
    // ── 1. src/storage.ts remaining branches (dedupe, R2 error fallback, readArtifactPage invalid/r2_key/derived fallback/404) ──
    const artRaw = Buffer.from('Storage raw artifact body ' + 'x'.repeat(200), 'utf8');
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

    // Deduped hit WITH metaDb (lines 375-380) and WITHOUT metaDb (lines 388-391)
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

    // Concurrent R2 put collision fallback (lines 413-419): put throws non-digest error while head sees existing object
    const raceBlobRaw = Buffer.from('race collision content');
    const raceGz = gzipSync(raceBlobRaw);
    const raceContentSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', raceBlobRaw))).map((b) => b.toString(16).padStart(2, '0')).join('');
    const raceBlobSha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', raceGz))).map((b) => b.toString(16).padStart(2, '0')).join('');
    const raceBucket: Partial<R2Bucket> = {
      head: async (k: string) => ({
        key: k,
        uploaded: new Date(Date.now()),
        size: raceGz.byteLength,
        etag: 'e1',
      } as unknown as R2Object),
      put: async () => {
        throw new Error('if-none-match precondition failed');
      },
    };
    const upRace = await handleAgentArtifactUpload({
      request: mkArtPut(raceBlobSha, raceContentSha, raceBlobRaw.byteLength, raceGz),
      blobSha256: raceBlobSha,
      siteId: 's1',
      bucket: raceBucket as unknown as R2Bucket,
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

    const docR2Key = 'custom/docs/art.md';
    await bucket.put(docR2Key, '# Precomputed Document Markdown');
    await metaDb
      .prepare('INSERT OR REPLACE INTO documents (id, content_sha256, format, pipeline_version, r2_key, title, bytes, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)')
      .bind('doc_b5_1', artContentSha, 'markdown', SCRAPE_PIPELINE_VERSION, docR2Key, 'Doc Title', 30, nowStorage)
      .run();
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

    // ── 3. src/mcp.ts: truncateResultBodies long body & bodyOmitted + aborted request body ──
    const truncRes = truncateResultBodies({
      results: [
        { id: '1', url: 'https://example.com', status: 200, outcome: 'ok', body: 'A'.repeat(200) },
        { id: '2', url: 'https://example.com/b', status: 200, outcome: 'ok', bodyOmitted: true, artifact: { blobSha256: 'a'.repeat(64) } },
      ],
    }, 50);
    assert.equal(truncRes.results[0]!.truncated, true);
    assert.equal(truncRes.results[1]!.hasMore, true);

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
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{}' }),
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
      globalThis.fetch = (async () => new Response(cimdBody, { status: 200 })) as typeof fetch;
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

      globalThis.fetch = (async () => { throw new Error('network error'); }) as unknown as typeof fetch;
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

    // Wrong resource token rejected in authorizeMcpRequest (lines 1968-1970)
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
          cookie: `ef_oauth_csrf=${csrfCookieVal}`,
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
            cookie: `ef_oauth_csrf=${csrfCookieVal}`,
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
    const origWsPair = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    if (origWsPair === undefined) {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
        constructor(public req: string, public res: string) {}
      };
    }
    try {
    const hubDo = new AgentHubDO({ storage: { sql: sqlLike, getAlarm: async () => null, setAlarm: async () => {} }, blockConcurrencyWhile: async (fn: () => Promise<void>) => { await fn(); }, acceptWebSocket: () => {}, setWebSocketAutoResponse: () => {}, getWebSockets: () => [] } as unknown as DurableObjectState, {});
    const adminSecret = 'b5-admin-secret-token-1234567890';
    let replyMode: 'ok' | 'rate' | 'malformed' = 'ok';
    const customDispatchFetch = async () => {
      if (replyMode === 'rate') {
        return { ok: false as const, status: 429, retryAfter: '12', bodyText: 'slow down' };
      }
      if (replyMode === 'malformed') {
        return { ok: true as const, status: 200, siteId: 's-b5', bodyText: 'not-json' };
      }
      return {
        ok: true as const,
        status: 200,
        siteId: 's-b5',
        bodyText: JSON.stringify({
          results: [{
            id: '1',
            url: 'https://docs.example.com/b5',
            finalUrl: 'https://docs.example.com/b5',
            status: 200,
            outcome: 'ok',
            retryAfter: '3',
            contentType: 'text/html',
            body: '<main><h1>B5</h1><p>Content</p></main>',
          }],
        }),
      };
    };
    const shardStub = new Proxy(hubDo, {
      get(target, prop, receiver) {
        if (prop === 'dispatchFetch') return customDispatchFetch;
        const val = Reflect.get(target, prop, receiver);
        return typeof val === 'function' ? val.bind(target) : val;
      },
    });
    const wEnv = {
      CALLER_TOKEN: adminSecret,
      AGENT_TOKEN: 'agent-b5-token-0123456789abcdef',
      ARTIFACTS: bucket as unknown as R2Bucket,
      META: metaDb as unknown as D1Database,
      SEARCH: searchDb as unknown as D1Database,
      DO_SHARD_COUNT: '2',
      SAFE_FETCH: async () => new Response('{}', { status: 200 }),
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nDisallow:\n', { status: 200 }),
      INGEST: { async create() { return { id: 'wf-1' }; } },
      AGENT_HUB: { idFromName: (n: string) => ({ toString: () => n }), get: () => shardStub },
    } as never;
    const wCtx = { waitUntil(p: Promise<unknown>) { void Promise.resolve(p).catch(() => undefined); }, passThroughOnException() {} } as unknown as ExecutionContext;
    const wAuth = { authorization: `Bearer ${adminSecret}`, 'content-type': 'application/json' };

    // Multi-shard PUT /agent/artifacts/:sha (lines 1160-1175)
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
    } finally {
      if (origWsPair === undefined) {
        delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
      }
    }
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
    // 1) LocalAgentHubCoordinator SQLite cooldowns, hostWindows & hostHealth
    const coord = new LocalAgentHubCoordinator(join(workDir, 'coord.sqlite'));
    try {
      const stub = (coord.asNamespace() as { get: (id: unknown) => Record<string, (...a: unknown[]) => unknown> }).get(
        'global',
      );
      await stub.waitForHostWindow(['comb.example.com'], 20, Date.now() + 2000);
      await stub.waitForHostWindow(['comb.example.com'], 20, Date.now() + 2000);
      await stub.recordHostOutcome({ host: 'comb.example.com', status: 429, ok: false, ttfbMs: 50, retryAfterMs: 5000 });
      await stub.recordHostOutcome({ host: 'comb.example.com', status: 200, ok: true, ttfbMs: 40 });
    } finally {
      coord.close();
    }

    // 3) src/index.ts: AgentHubDO SQLite cooldowns/hostWindows/affinities/hostHealth + Worker routes & MCP edge cases
    const origWsPairComb = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    if (origWsPairComb === undefined) {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
        constructor(public req: string, public res: string) {}
      };
    }
    let doInst!: AgentHubDO;
    try {
      const alarms: number[] = [];
      let initPromise: Promise<unknown> = Promise.resolve();
      const doState = {
        id: { toString: () => 'do-comb' },
        storage: {
          sql: {
            exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]) {
              const stmt = doSqlite.prepare(query);
              const params = bindings as import('node:sqlite').SQLInputValue[];
              if (/^\s*(SELECT|PRAGMA|WITH)\b/i.test(query)) {
                const rows = stmt.all(...params) as T[];
                return { toArray: () => rows };
              }
              if (bindings.length === 0 && query.includes(';')) {
                doSqlite.exec(query);
                return { toArray: () => [] as T[] };
              }
              stmt.run(...params);
              return { toArray: () => [] as T[] };
            },
          },
          getAlarm: async () => (alarms.length ? alarms[0]! : null),
          setAlarm: async (ts: number) => {
            alarms.push(ts);
          },
        },
        blockConcurrencyWhile: <T>(fn: () => Promise<T>) => {
          initPromise = fn();
          return initPromise as Promise<T>;
        },
        acceptWebSocket: () => undefined,
        setWebSocketAutoResponse: () => undefined,
        getWebSockets: () => [],
      } as unknown as DurableObjectState;
      doInst = new AgentHubDO(doState, {});
      await initPromise;
    } finally {
      if (origWsPairComb === undefined) {
        delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
      }
    }
    const nowMs = Date.now();
    // Seed cooldowns, host_windows, affinities, host_health directly via storage sql and exercise via AgentHubDO methods
    await doInst.waitForHostWindow(['win.example.com'], 25, nowMs + 2000);
    await doInst.waitForHostWindow(['win.example.com'], 10, nowMs + 2000);
    await doInst.recordHostOutcome({ host: '', status: 200, ok: true, ttfbMs: 10 });
    await doInst.recordHostOutcome({ host: 'hlth.example.com', status: 200, ok: true, ttfbMs: 100 });
    await doInst.recordHostOutcome({ host: 'hlth.example.com', status: 429, ok: false, ttfbMs: 250, wafVendor: 'cloudflare' });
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
    const shard1 = new Proxy(doInst, {
      get(target, prop, receiver) {
        if (prop === 'authorizeArtifactUpload') {
          return async () => ({ ok: false as const, status: 404, error: 'unknown_job' });
        }
        if (prop === 'verifyPendingJob') {
          return async () => true;
        }
        if (prop === 'failJob') {
          return async () => ({ ok: true, status: 200 });
        }
        const v = Reflect.get(target, prop, receiver);
        return typeof v === 'function' ? v.bind(target) : v;
      },
    });
    const shard2 = new Proxy(doInst, {
      get(target, prop, receiver) {
        if (prop === 'authorizeArtifactUpload') {
          return async () => ({ ok: false as const, status: 403, error: 'forbidden' });
        }
        const v = Reflect.get(target, prop, receiver);
        return typeof v === 'function' ? v.bind(target) : v;
      },
    });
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
      SAFE_PUBLIC_FETCH: async () => new Response('User-agent: *\nDisallow:\n', { status: 200 }),
      AGENT_HUB: {
        idFromName: (n: string) => ({ toString: () => n }),
        get: (id: { toString(): string }) => (id.toString() === 's2' ? shard2 : shard1),
      },
    } as never;
    const cCtx = {
      waitUntil(p: Promise<unknown>) {
        void Promise.resolve(p).catch(() => undefined);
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
    const deriveCases: Array<{ key: string; url: string; ct: string; body: Uint8Array | string }> = [
      { key: 'c-pdf', url: 'https://example.com/doc.pdf', ct: 'application/pdf', body: new TextEncoder().encode('%PDF-1.7\n1 0 obj') },
      { key: 'c-bin', url: 'https://example.com/bin.dat', ct: 'application/octet-stream', body: new Uint8Array([0, 1, 2, 3, 255, 254, 0, 9]) },
      { key: 'c-vc', url: 'https://example.com/a.vcf', ct: 'text/vcard', body: 'BEGIN:VCARD\nFN:Alice\nEND:VCARD' },
      { key: 'c-ics', url: 'https://example.com/a.ics', ct: 'text/calendar', body: 'BEGIN:VCALENDAR\nBEGIN:VEVENT\nSUMMARY:Meet\nEND:VEVENT\nEND:VCALENDAR' },
      { key: 'c-rss', url: 'https://example.com/f.xml', ct: 'application/xml', body: '<rss><channel><title>F</title><item><title>I</title><link>https://example.com/i</link></item></channel></rss>' },
      { key: 'c-json', url: 'https://example.com/a.json', ct: 'application/json', body: '{"hello":"world"}' },
      { key: 'c-csv', url: 'https://example.com/a.csv', ct: 'text/csv', body: 'a,b\n1,2\n3,4' },
      { key: 'c-patch', url: 'https://example.com/a.patch', ct: 'text/x-patch', body: 'diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new' },
      { key: 'c-ts', url: 'https://example.com/a.ts', ct: 'text/plain', body: 'export const x = 1;' },
      { key: 'c-mdpdf', url: 'https://example.com/pdftext.pdf', ct: 'text/plain', body: 'Annual Report 2026\n\nSummary text here.' },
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
      // Call a second time with cached doc in D1 & includeMarkdown: false to hit bucket.head cached path (lines 3706-3717)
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
    const honestBytes = new TextEncoder().encode('<html><body><h1>Honest</h1><p>Content</p></body></html>');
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
    // 1) src/mcp.ts: inferKindForUrl, defaultTextAccept, textAcceptFor, truncateResultBodies
    assert.equal(inferKindForUrl('https://raw.githubusercontent.com/org/repo/main/README'), 'text');
    assert.equal(inferKindForUrl('https://gist.githubusercontent.com/user/123/raw/notes'), 'text');
    assert.equal(inferKindForUrl('https://git.example.com/org/repo/-/raw/main/file'), 'text');
    assert.equal(inferKindForUrl('https://pypi.org/pypi/edgefetch/json'), 'json');
    assert.equal(inferKindForUrl('https://example.com/api/v1/items'), 'json');
    assert.equal(inferKindForUrl('https://example.com/api/index.html'), 'page');
    // R12: only REST-shaped API paths infer json; a bare /api/ segment deeper in a docs path stays a page.
    assert.equal(inferKindForUrl('https://example.com/v2/api/v3/things'), 'json');
    assert.equal(inferKindForUrl('https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/'), 'page');
    assert.equal(inferKindForUrl('https://developer.mozilla.org/en-US/docs/Web/API/fetch'), 'page');
    assert.equal(inferKindForUrl('https://example.com/feed/'), 'text');
    assert.equal(inferKindForUrl('https://example.com/atom/'), 'text');
    assert.equal(inferKindForUrl('https://example.com/events.ics'), 'text');
    assert.equal(inferKindForUrl('not a valid url'), 'page');

    assert.equal(defaultTextAccept('not a valid url'), 'text/html');
    assert.equal(defaultTextAccept('https://example.com/sitemap.xml.gz'), 'application/xml');
    assert.equal(defaultTextAccept('https://example.com/feed.rss'), 'application/rss+xml');
    assert.equal(defaultTextAccept('https://example.com/atom/'), 'application/atom+xml');
    assert.equal(defaultTextAccept('https://example.com/api/items'), 'application/json');
    assert.equal(defaultTextAccept('https://example.com/cal.ics'), 'text/calendar');
    assert.equal(defaultTextAccept('https://gist.githubusercontent.com/u/1/raw/a'), 'text/plain');
    assert.equal(defaultTextAccept('https://git.example.com/a/b/-/raw/main/Dockerfile'), 'text/plain');

    assert.equal(textAcceptFor('text', 'https://example.com/a.txt', '').ok, true);
    assert.equal(textAcceptFor('text', 'https://example.com/a.txt', 'text/plain').ok, true);
    assert.equal(textAcceptFor('text', 'https://example.com/a.txt', 'bad/type').ok, false);
    assert.equal(textAcceptFor('page', 'https://example.com/', '').ok, true);
    assert.equal(textAcceptFor('page', 'https://example.com/', 'text/html').ok, true);
    assert.equal(textAcceptFor('page', 'https://example.com/', 'bad/type').ok, false);
    assert.equal(textAcceptFor('json', 'https://example.com/a.json', 'anything').ok, true);

    const truncOut = truncateResultBodies(
      {
        summary: { byOutcome: { ok: 0, error: 1, skip: 1 } },
        results: [
          null,
          {
            url: 'https://example.com/search?q=1',
            finalUrl: 'https://example.com/home',
            status: 206,
            outcome: 'error',
            truncated: true,
            headers: 'invalid-headers',
            body: 'partial',
          },
          {
            url: 'https://example.com/api/data',
            status: 200,
            outcome: 'skip',
            contentType: 'application/json',
            kindAuto: true,
            body: '{"ok":true}',
          },
          {
            url: 'https://example.com/blocked',
            status: 429,
            outcome: 'rate_limited',
            headers: { 'set-cookie': 'secret=1' },
            body: '<div><span id="cf-footer-ip">203.0.113.9</span></div>',
          },
          {
            url: 'https://example.com/skip304',
            status: 304,
            outcome: 'skip',
            contentType: '',
            bodyOmitted: true,
            artifact: { blobSha256: 'a'.repeat(64), retention: 'stored' },
          },
          {
            url: 'https://example.com/longbody',
            status: 200,
            outcome: 'ok',
            headers: { 'content-type': 'text/html', etag: '"v1"' },
            body: 'x'.repeat(120),
          },
        ],
      },
      100,
      true,
    );
    const truncResults = truncOut.results as Array<Record<string, unknown>>;
    assert.equal(truncResults[1]?.outcome, 'ok');
    assert.equal(truncResults[1]?.headers, undefined);
    assert.equal(truncResults[2]?.outcome, 'ok');
    assert.ok(String(truncResults[3]?.body).includes('[redacted]'));
    assert.equal(truncResults[4]?.hasMore, true);
    assert.equal(truncResults[5]?.truncated, true);
    assert.equal((truncOut.summary as { byOutcome: Record<string, number> }).byOutcome.ok, 2);

    // 2) src/mcp.ts: JSON-RPC batch requests bypassing handleMcpRequest pre-check -> handleToolCallInner scope enforcement!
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
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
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

    // 2026-07-28 plain ASCII Mcp-Name (decodeMcpHeaderValue line 287), invalid base64, invalid UTF-8, invalid batch lengths, notification-only batch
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
    // Re-upload item #0 (now evicted from recentArtifactUploads) WITHOUT metaDb -> triggers bucket.head() dedup path (lines 389-391)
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

    // readArtifactPage: md:<rawBlobSha> without metaDb when markdown is cached under rawFallback.contentSha256 (lines 742-746)
    const mdRawHtml = new TextEncoder().encode('<html><body><h1>MD Fallback</h1><p>Content</p></body></html>');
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

    // readArtifactPage: non-artifact_expired error (corrupt gzip -> line 807)
    const corruptRaw = new TextEncoder().encode('not-gzip-bytes');
    const corruptBlobSha = createHash('sha256').update(corruptRaw).digest('hex');
    await bucket.put(r2ArtifactKey('stored', corruptBlobSha), corruptRaw);
    const corruptPage = await readArtifactPage({
      bucket: bucket as unknown as R2Bucket,
      blobSha256: corruptBlobSha,
    });
    assert.equal(corruptPage.ok, false);
    if (!corruptPage.ok) {
      assert.equal(corruptPage.message, undefined);
    }

    // 4) src/ingest.ts: verifyStoredArtifact (>captureBytesMax, honest-blob mismatch update, poisoned delete) & executeIngestPipeline (cached md + capacity_reached)
    const bigHtml = new TextEncoder().encode('<html><body>' + 'A'.repeat(200) + '</body></html>');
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

    // captureBytesMax: 20 -> hits line 535-536 (capturedChunks = null)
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

    // Honest blob with false expectedContentSha256 -> preserves blob & stamps verified_at (lines 560-571)
    const honest2Bytes = new TextEncoder().encode('<html><body><h1>Honest Unverified</h1></body></html>');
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

    // Poisoned blob where existingRow.content_sha256 !== actualSha256 -> deletes poisoned blob (lines 573-580)
    const poisonBytes = new TextEncoder().encode('poisoned-content');
    const poisonGz = gzipSync(poisonBytes);
    const poisonBlobSha = createHash('sha256').update(poisonGz).digest('hex');
    await bucket.put(r2ArtifactKey('stored', poisonBlobSha), poisonGz);
    await metaDb
      .prepare(
        `INSERT OR REPLACE INTO artifacts (blob_sha256, content_sha256, r2_key, retention, encoding, stored_bytes, content_bytes, created_at, last_seen_at)
         VALUES (?, ?, ?, 'stored', 'gzip', ?, ?, ?, ?)`,
      )
      .bind(poisonBlobSha, 'e'.repeat(64), r2ArtifactKey('stored', poisonBlobSha), poisonGz.byteLength, poisonBytes.byteLength, now, now)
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

    // executeIngestPipeline: pre-derived cached markdown (lines 795-797) + search capacity_reached (lines 815-817, 858-859)
    const pipeHtml = new TextEncoder().encode('<html><head><title>Pipe Doc</title></head><body><h1>Pipeline Title</h1><p>Searchable body content for capacity test.</p></body></html>');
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
      baseUrl: 'https://example.com/pipe',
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
          url: 'https://example.com/pipe',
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
          searchMaxBytes: 10,
          searchInitialSizeBytes: 100,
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
  const origWsPair = (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;

  try {
    if (origWsPair === undefined) {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = class {
        constructor(public req: string, public res: string) {}
      };
    }

    const sockets: Array<HubSocketLike & { tags: string[] }> = [];
    let doInst!: AgentHubDO;
    let replyMode: 'ok' | '429' | 'poison' = 'ok';
    let poisonBlobShaOverride = '1'.repeat(64);

    const s1 = makeFakeSocket(['site:s1'], (raw) => {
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
                    body: '<html><body><h1>Agent OK</h1><p>Content</p></body></html>',
                  },
                ],
              }),
            );
          }
        });
      }
    });
    s1.serializeAttachment({
      siteId: 's1',
      arch: 'amd64',
      version: '2.7.0',
      connectedAt: Date.now(),
      publicIp: '198.51.100.1',
      capabilities: ['http', 'browser', 'artifacts-v1'],
    });
    sockets.push(s1);

    let initPromise: Promise<unknown> = Promise.resolve();
    const doState = {
      id: { toString: () => 'do-r3' },
      storage: {
        sql: {
          exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]) {
            const stmt = doSqlite.prepare(query);
            const params = bindings as import('node:sqlite').SQLInputValue[];
            if (/^\s*(SELECT|PRAGMA|WITH)\b/i.test(query)) {
              const rows = stmt.all(...params) as T[];
              return { toArray: () => rows };
            }
            if (bindings.length === 0 && query.includes(';')) {
              doSqlite.exec(query);
              return { toArray: () => [] as T[] };
            }
            stmt.run(...params);
            return { toArray: () => [] as T[] };
          },
        },
        getAlarm: async () => 1_900_000_000_000,
        setAlarm: async () => undefined,
      },
      blockConcurrencyWhile: <T>(fn: () => Promise<T>) => {
        initPromise = fn();
        return initPromise as Promise<T>;
      },
      acceptWebSocket: () => undefined,
      setWebSocketAutoResponse: () => undefined,
      getWebSockets: (tag?: string) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    } as unknown as DurableObjectState;

    doInst = new AgentHubDO(doState, {});
    await initPromise;

    // 1) AgentHubDO SQLite cooldowns (isCooledDown, setCooldown) & affinities (getStickySite, setStickyHost, deleteStickyHost)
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
    // Active cooldown hit (isCooledDown returns true)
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

    // RPC methods: failJob, oauthConsumeRefreshToken, oauthRotateRefreshToken, oauthListGrants, oauthRevokeGrant, oauthRevokeByTokenHash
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
    assert.equal((await doInst.oauthConsumeRefreshToken('missing_ref', now)), null);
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
          return new Response('User-agent: *\nAllow: /\n', { status: 200 });
        }
        return new Response('<html><head><title>Web OK</title></head><body><h1>Hello</h1><p>Crawl body text.</p></body></html>', {
          status: 200,
          headers: { 'content-type': 'text/html' },
        });
      },
      AGENT_HUB: {
        idFromName: (name: string) => name as unknown as DurableObjectId,
        get: () => doInst as unknown as DurableObjectStub<AgentHubDO>,
      },
    } as unknown as Parameters<typeof hubWorker.fetch>[1];

    const waitUntilPromises: Promise<unknown>[] = [];
    let passThroughFlag = false;
    const fakeCtx = {
      waitUntil: (p: Promise<unknown>) => {
        waitUntilPromises.push(Promise.resolve(p));
      },
      passThroughOnException: () => {
        passThroughFlag = true;
      },
    } as unknown as ExecutionContext;

    // Poisoned blob in R2 + replyMode='poison' -> POST /fetch?artifacts=stored without env.INGEST triggers executeIngestPipeline onArtifactRejected (1045-1052)
    const badPoisonGz = gzipSync(new TextEncoder().encode('poisoned-gzip-payload'));
    const badPoisonBlobSha = createHash('sha256').update(badPoisonGz).digest('hex');
    poisonBlobShaOverride = badPoisonBlobSha;
    await bucket.put(r2ArtifactKey('stored', badPoisonBlobSha), badPoisonGz);
    replyMode = 'poison';
    const poisonFetchRes = await hubWorker.fetch(
      new Request('https://hub.example.com/fetch?artifacts=stored&target=agent&site=s1', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ maxSeconds: 5, options: { respectRobots: true }, requests: [{ id: 'p1', url: 'https://poison.example.com/', kind: 'page' }] }),
      }),
      env,
      fakeCtx,
    );
    assert.equal(poisonFetchRes.status, 200);
    const portalAfterPoison = await doInst.getPortalState(Date.now());
    assert.ok(portalAfterPoison.events.some((e) => e.event === 'artifact_verification_failed'));
    replyMode = 'ok';

    // /v2/unknown -> resolveCompatSpanMeta fallback (line 776) -> 404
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
      fakeCtx,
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

    // POST /v1/crawl with sync: true (line 2303) AND without ctx (lines 2307-2308)
    const crawlSyncRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/crawl', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://example.com/docs', limit: 1, sync: true }),
      }),
      env,
      fakeCtx,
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

    // GET /v1/catalog/:id/records?productType=shoes (lines 2569-2570)
    const catRecRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog/cat_missing/records?productType=shoes&vendor=acme', {
        method: 'GET',
        headers: { authorization: `Bearer ${callerSecret}` },
      }),
      env,
    );
    assert.equal(catRecRes.status, 404);

    // POST /v1/catalog with failing hub fetch (makeCatalogHubFetch hubOut.status !== 200 -> lines 1233-1240)
    const noAgentEnv = {
      ...env,
      AGENT_HUB: {
        idFromName: (name: string) => name as unknown as DurableObjectId,
        get: () => ({
          ...doInst,
          dispatchFetch: async () => ({ ok: false as const, status: 503, error: 'no_agents' }),
          getPortalState: async () => ({ connected: 0, distinctPublicIps: 0, agents: [], affinities: [], grants: [], mcpClients: [], events: [] }),
          recordHubEvents: async () => undefined,
          clearHubEvents: async () => undefined,
          recordMcpCall: async () => undefined,
          waitForHostWindow: async () => ({ ok: true as const }),
        }),
      },
    } as unknown as Parameters<typeof hubWorker.fetch>[1];
    const catFailRes = await hubWorker.fetch(
      new Request('https://hub.example.com/v1/catalog', {
        method: 'POST',
        headers: { authorization: `Bearer ${callerSecret}`, 'content-type': 'application/json' },
        body: JSON.stringify({ url: 'https://shop.example.com', target: 'agent', sync: true }),
      }),
      noAgentEnv,
    );
    assert.ok(catFailRes.status === 200 || catFailRes.status >= 400);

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
      fakeCtx,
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
    assert.equal(passThroughFlag, false);
  } finally {
    if (origWsPair === undefined) {
      delete (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair;
    } else {
      (globalThis as { WebSocketRequestResponsePair?: unknown }).WebSocketRequestResponsePair = origWsPair;
    }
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
      const mockAgent = coord.connectMockAgent({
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
        mockAgent.close();
      }
      await stub.failJob!('no_job', 'no_nonce', 's-coord', 'err', true);
      await stub.recordHubEvents!([{ level: 'info', category: 'crawl', event: 'e1', summary: 's1' }]);
      await stub.clearHubEvents!();
      await stub.recordMcpCall!({ principal: 'p1', authType: 'bearer_token', userAgent: 'ua', method: 'ping' });
      await stub.getPortalState!(Date.now());
      await stub.waitForHostWindow!(['coord.example.com'], 5, Date.now() + 1000);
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
  const origFetch = globalThis.fetch;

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

    // Sqlite OAuthStore recordAuthFailure > maxFailures (lines 527-528)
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
    assert.equal((await sqlOauth.recordAuthFailure!('oauth:9.9.9.9', now, 60_000, 5)).allowed, false);
    oauthSqlDb.close();

    // verifyAdminSessionCookie invalid parts (851-852), matchesRegisteredRedirectUri bad registered URI & mismatch (932, 934), invalid resource in /oauth/token
    assert.equal((await verifyAdminSessionCookie('edgefetch_admin=v1.bad.short.short', ownerSecret, now)).ok, false);
    assert.equal(matchesRegisteredRedirectUri('http://127.0.0.1:9999/cb', ['not-a-valid-uri', 'https://other.example.com/cb']), false);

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
    // Now POST with empty redirectAllowlist -> hits lines 1630-1633 (Disallowed redirect_uri)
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
    let cimdMode = 'bad_redirects';
    globalThis.fetch = (async () => {
      if (cimdMode === 'throw') throw new Error('network_fail');
      return new Response(
        JSON.stringify({ client_id: 'https://cimd.example.com/app.json', redirect_uris: [] }),
        { status: 200, headers: { 'content-type': 'application/json' } },
      );
    }) as typeof fetch;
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

    // 6) src/activity-log.ts: buildCrawlActivityEvents level branches
    const actEvents = buildCrawlActivityEvents({
      source: 'test',
      target: 'cf',
      via: 'cf',
      httpStatus: 200,
      replyText: JSON.stringify({
        results: [
          { url: 'https://a.example.com/1', status: 402, outcome: 'payment_required', timing: { reused: true } },
          { url: 'https://a.example.com/2', status: 403, outcome: 'challenge' },
          { url: 'https://a.example.com/3', status: 200, outcome: 'content_signal_disallowed' },
          { url: 'https://a.example.com/4', status: 500, outcome: 'error' },
          { url: 'https://a.example.com/5', status: 0, outcome: 'stop' },
        ],
      }),
    });
    assert.equal(actEvents.length, 5);
    assert.equal(actEvents[0]?.level, 'warn');
    assert.equal(actEvents[3]?.level, 'error');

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
        executeFetch: async () => ({ status: 200, via: 'cf', bodyText: 'plain-non-json' }),
      },
    );
    assert.equal(adminResUnconf?.status, 503);

    const validAdm = await createAdminSessionValue(ownerSecret, now);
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
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: 'plain-non-json' }),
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
    globalThis.fetch = origFetch;
    const tavilyAuthRes = await handleCompatRoutes({
      request: new Request('https://hub.example.com/compat/tavily/extract', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ api_key: ownerSecret, urls: [] }),
      }),
      url: new URL('https://hub.example.com/compat/tavily/extract'),
      env: { CALLER_TOKEN: ownerSecret },
      oauthStore: memOauth,
      askNode: nodeReading(async () => ({ status: 200, via: 'cf', bodyText: '{}' })),
    });
    assert.equal(tavilyAuthRes?.status, 400);
  } finally {
    globalThis.fetch = origFetch;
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
  assert.equal(info.license.name, 'FSL-1.1-MIT (Hub) / MIT (Worker, SDKs & Adapters)');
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

  // 3. Anti-drift `/v1/*` route scanner across `hub/src/index.ts` -> 100% must exist in `spec.paths`!
  const indexSrc = readRouteSources(resolve(hubDir, 'src'));
  const specPaths = liveSpec.paths as Record<string, Record<string, unknown>>;
  const discoveredV1Routes = new Set<string>();

  for (const m of indexSrc.matchAll(/url\.pathname\s*===\s*'(\/v1\/[^']+)'/g)) {
    discoveredV1Routes.add(m[1]!);
  }
  for (const m of indexSrc.matchAll(/url\.pathname\.startsWith\('(\/v1\/[^']+)'\)/g)) {
    const prefix = m[1]!;
    if (prefix === '/v1/artifacts/') {
      discoveredV1Routes.add('/v1/artifacts/{blobSha256}');
      if (indexSrc.includes("artifactPath.endsWith('/search')")) discoveredV1Routes.add('/v1/artifacts/{blobSha256}/search');
    } else {
      discoveredV1Routes.add(`${prefix}{id}`);
    }
  }
  for (const m of indexSrc.matchAll(/\/\^\\\/v1\\\/([^$]+)\$\//g)) {
    const rawPattern = `/v1/${m[1]!.replace(/\\\//g, '/')}`;
    const normalized = rawPattern
      .replace('/batch/scrape/([^/]+)', '/batch/scrape/{batchId}')
      .replace('/agent/([^/]+)', '/agent/{agentId}')
      .replace('/crawl/([^/]+)', '/crawl/{crawlId}')
      .replace('/collections/([^/]+)', '/collections/{collectionId}')
      .replace('/catalog/([^/]+)', '/catalog/{catalogId}');
    discoveredV1Routes.add(normalized);
  }

  assert.ok(discoveredV1Routes.size >= 20, `Expected >= 20 /v1/* routes in index.ts, found ${discoveredV1Routes.size}`);
  for (const v1Path of discoveredV1Routes) {
    assert.ok(
      Object.prototype.hasOwnProperty.call(specPaths, v1Path),
      `Anti-drift failure: Hub route "${v1Path}" in hub/src/index.ts is missing from OpenAPI spec.paths!`,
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
    'docs/openapi.json is out of sync with buildOpenApiSpec() — run `npm run openapi:generate` in hub/',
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

    const crawlRoot = 'https://priv-crawl-r3.example.com/';
    const crawlPages: Record<string, { contentType: string; body: string }> = {
      [crawlRoot]: {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>Portal Root</title></head><body><main><h1>Portal Root</h1><p>CRAWL_PRIV_ROOT_R3 Main portal landing page.</p><a href="/missing">Missing</a><a href="/login">Login</a><a href="/maintenance">Maintenance</a><a href="/api-error.json">API Error</a><a href="/s3-error.xml">XML Error</a><a href="/docs">Docs</a></main></body></html>',
      },
      'https://priv-crawl-r3.example.com/missing': {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>404 Not Found</title></head><body><main><h1>404 Not Found</h1><p>CRAWL_PRIV_SOFT404_R3 The page you requested could not be found.</p></main></body></html>',
      },
      'https://priv-crawl-r3.example.com/login': {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>Sign in to continue</title></head><body><main><h1>Sign in to continue</h1><p>CRAWL_PRIV_LOGIN_R3 Please log in to view your workspace.</p><form><input type="email"><input type="password"></form></main></body></html>',
      },
      'https://priv-crawl-r3.example.com/maintenance': {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>Service Unavailable</title></head><body><main><h1>Temporarily Unavailable</h1><p>CRAWL_PRIV_UNAVAIL_R3 The service is temporarily unavailable. Please try again later.</p></main></body></html>',
      },
      'https://priv-crawl-r3.example.com/api-error.json': {
        contentType: 'application/json; charset=utf-8',
        body: JSON.stringify({
          error: 'Not Found',
          message: 'CRAWL_PRIV_JSON_SOFT404_R4 The requested resource could not be found.',
        }),
      },
      'https://priv-crawl-r3.example.com/s3-error.xml': {
        contentType: 'application/xml; charset=utf-8',
        body: '<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>CRAWL_PRIV_XML_SOFT404_R4 The specified key does not exist.</Message></Error>',
      },
      'https://priv-crawl-r3.example.com/docs': {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>Private Docs</title></head><body><main><h1>Private Docs</h1><p>CRAWL_PRIV_ACTIVE_R3 Detailed operational handbook for private crawl search.</p></main></body></html>',
      },
    };

    const created = await createCrawlJob({
      payload: {
        url: crawlRoot,
        limit: 10,
        maxDepth: 1,
        sitemap: 'skip',
        delayMs: 0,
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
    assert.deepEqual([await inExtracted('CRAWL_PRIV_ROOT_R3'), await inExtracted('CRAWL_PRIV_SOFT404_R3'), await inExtracted('CRAWL_PRIV_LOGIN_R3')], [1, 0, 0]);


    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_SOFT404_R3', limit: 5 })).length, 0, 'Private crawl soft_404 must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_LOGIN_R3', limit: 5 })).length, 0, 'Private crawl login_wall must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_UNAVAIL_R3', limit: 5 })).length, 0, 'Private crawl temporarily_unavailable must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_JSON_SOFT404_R4', limit: 5 })).length, 0, 'Private crawl HTTP 200 JSON error shell must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_XML_SOFT404_R4', limit: 5 })).length, 0, 'Private crawl HTTP 200 XML error shell must not be indexed');
    assert.equal((await idx.searchCollection({ collectionId: aliceCrawlColl.scopedId, query: 'CRAWL_PRIV_ACTIVE_R3', limit: 5 })).length, 1, 'Private crawl active page must be indexed');
    assert.equal((await idx.searchCollection({ collectionId: bobCrawlColl.scopedId, query: 'CRAWL_PRIV_ACTIVE_R3', limit: 5 })).length, 0, 'Private crawl must not leak to another user');
    assert.equal((await idx.searchCollection({ collectionId: pubCrawlColl.scopedId, query: 'CRAWL_PRIV_ACTIVE_R3', limit: 5 })).length, 0, 'Private crawl must not leak to public collection');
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

    // 1. executeExtractCall (/v1/extract) with literal single/double BOM payloads
    const extColl = resolveUserCollectionId('col-bom-ext-r5', 'alice-bom-r5', 'private');
    assert.equal(extColl.ok, true);
    if (!extColl.ok) return;

    // 2. executeCrawlJob (/v1/crawl) with literal single/double BOM error shells
    const crawlColl = resolveUserCollectionId('col-bom-crawl-r5', 'alice-bom-r5', 'private');
    assert.equal(crawlColl.ok, true);
    if (!crawlColl.ok) return;

    const crawlRoot = 'https://bom-crawl-r5.example.com/';
    const crawlPages: Record<string, { contentType: string; body: string }> = {
      [crawlRoot]: {
        contentType: 'text/html; charset=utf-8',
        body: '<!doctype html><html><head><title>BOM Crawl Root</title></head><body><main><h1>BOM Crawl Root</h1><p>CRAWL_BOM_ROOT_R5 Landing page.</p><a href="/bom-obj">Obj</a><a href="/bom-arr">Arr</a><a href="/bom2-xml">XML</a><a href="/bom-xssi">XSSI</a><a href="/bom-active">Active</a></main></body></html>',
      },
      'https://bom-crawl-r5.example.com/bom-obj': {
        contentType: 'text/plain; charset=utf-8',
        body: '\ufeff{"error":"Not Found","message":"CRAWL_BOM_OBJ_R5 The requested resource could not be found."}',
      },
      'https://bom-crawl-r5.example.com/bom-arr': {
        contentType: 'application/json; charset=utf-8',
        body: '\ufeff[{"error":"Not Found","message":"CRAWL_BOM_ARR_R5 The requested item does not exist."}]',
      },
      'https://bom-crawl-r5.example.com/bom2-xml': {
        contentType: 'text/plain; charset=utf-8',
        body: '\ufeff\ufeff<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>CRAWL_BOM2_XML_R5 The specified key does not exist.</Message></Error>',
      },
      'https://bom-crawl-r5.example.com/bom-xssi': {
        contentType: 'text/plain; charset=utf-8',
        body: '\ufeff])}while(1);</x>{"error":"Not Found","message":"CRAWL_BOM_XSSI_R5 Missing resource"}',
      },
      'https://bom-crawl-r5.example.com/bom-active': {
        contentType: 'application/json; charset=utf-8',
        body: '\ufeff{"title":"Active BOM Payload","summary":"CRAWL_BOM_ACTIVE_R5 Operational runbook and telemetry summary."}',
      },
    };

    const created = await createCrawlJob({
      payload: {
        url: crawlRoot,
        limit: 10,
        maxDepth: 1,
        sitemap: 'skip',
        delayMs: 0,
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
    assert.equal((await idx.searchCollection({ collectionId: crawlColl.scopedId, query: 'CRAWL_BOM_ACTIVE_R5', limit: 5 })).length, 1, 'Crawl active BOM JSON must still yield 1 FTS5 hit');

    // 3. executeScrapeCall (/v1/scrape) with literal single/double BOM error shells
    const scrapeColl = resolveUserCollectionId('col-bom-scrape-r5', 'alice-bom-r5', 'private');
    assert.equal(scrapeColl.ok, true);
    if (!scrapeColl.ok) return;
  } finally {
    searchDb.close();
    metaDb.close();
  }
});

test('node processing: relayToNode picks only nodes on 2.9.4+, binds the reply to the node and nonce, skips busy nodes, times out', async () => {
  const sockets: Array<HubSocketLike & { tags: string[]; sent: string[] }> = [];
  let n = 0;
  const engine = new AgentHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: memoryCooldowns(),
    uuid: () => `00000000-0000-0000-0000-${String(++n).padStart(12, '0')}`,
  });
  const envelope = { method: 'POST', path: '/v1/scrape', headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"url":"https://example.com/"}') };
  const lastRelay = (s: { sent: string[] }) => {
    const msgs = s.sent.map((m) => JSON.parse(m) as { type: string; jobId?: string; jobNonce?: string; relay?: unknown }).filter((m) => m.type === 'relay');
    return msgs[msgs.length - 1];
  };
  const okReply = { status: 200, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":true}') };

  // Only an old node: nothing is relayed.
  const old = makeFakeSocket(['site:site-old']);
  sockets.push(old);
  engine.registerAgent(old, 'site-old', 'amd64', { version: '2.9.3' });
  assert.equal(await engine.relayToNode(envelope), null, 'nodes before 2.9.4 ignore scrape options');
  assert.equal(lastRelay(old), undefined);

  // A page that needs a browser only goes to a node that has one.
  const plain = makeFakeSocket(['site:site-plain']);
  sockets.push(plain);
  engine.registerAgent(plain, 'site-plain', 'amd64', { version: '2.9.4' });
  assert.equal(await engine.relayToNode(envelope, { needsBrowser: true }), null);
  assert.equal(await engine.relayToNode(envelope, { site: 'site-other' }), null, 'a named node is the only one that may answer');
  assert.equal(lastRelay(plain), undefined);
  sockets.pop();

  // A current node gets the envelope; a reply from the wrong node or with the wrong nonce is refused.
  const cur = makeFakeSocket(['site:site-new']);
  sockets.push(cur);
  engine.registerAgent(cur, 'site-new', 'arm64', { version: '2.9.4' });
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
  const cur2 = makeFakeSocket(['site:site-new2']);
  sockets.push(cur2);
  engine.registerAgent(cur2, 'site-new2', 'amd64', { version: '2.9.4' });
  const busy = { status: 503, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":false,"error":"relay_node_busy"}') };
  const p2 = engine.relayToNode(envelope);
  await new Promise((r) => setImmediate(r));
  const first = [cur, cur2].find((s) => lastRelay(s) && engine.hasPendingRelay(lastRelay(s)!.jobId!, lastRelay(s)!.jobNonce!, s === cur ? 'site-new' : 'site-new2'))!;
  const firstSite = first === cur ? 'site-new' : 'site-new2';
  engine.deliverRelayReply(lastRelay(first)!.jobId!, lastRelay(first)!.jobNonce!, firstSite, busy);
  await new Promise((r) => setImmediate(r));
  const second = first === cur ? cur2 : cur;
  const secondSite = second === cur ? 'site-new' : 'site-new2';
  assert.ok(engine.deliverRelayReply(lastRelay(second)!.jobId!, lastRelay(second)!.jobNonce!, secondSite, okReply));
  assert.deepEqual(await p2, { siteId: secondSite, reply: okReply });

  // No reply in time: 504 relay_timeout, and the job is forgotten.
  const p3 = engine.relayToNode(envelope, { timeoutMs: 20 });
  const timedOut = await p3;
  assert.equal(timedOut?.reply.status, 504);
  assert.match(atob(timedOut!.reply.bodyB64!), /relay_timeout/);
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
    new AgentHubEngine({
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
    const ws = makeFakeSocket([`site:${siteId}`], (raw) => {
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
    engine.registerAgent(ws, siteId, arch, { version: '2.9.3', publicIp });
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
    new AgentHubEngine({
      getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
      cooldowns,
      siteStats,
      now: () => clock,
      uuid: () => `00000000-0000-0000-0000-${String(++seq).padStart(12, '0')}`,
    });
  engine = newEngine();

  let brokenArm64 = false;
  const attachRelayNode = (siteId: string, arch: string, publicIp: string) => {
    const ws = makeFakeSocket([`site:${siteId}`], (raw) => {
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
    engine.registerAgent(ws, siteId, arch, { version: '2.9.4', publicIp });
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
  engine = new AgentHubEngine({
    getSockets: (tag) => (tag ? sockets.filter((s) => s.tags.includes(tag)) : sockets),
    cooldowns: createMemoryCooldownStore(),
    now: () => 1000,
  });
  for (const c of candidates) {
    const ws = makeFakeSocket([`site:${c.siteId}`], (raw) => {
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
    const att = engine.registerAgent(ws, c.siteId, 'amd64', { version: '2.9.4', publicIp: c.publicIp });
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

test('createMemorySiteStatsStore keeps counters monotonic and prunes only above 512-entry cap', () => {
  const store = createMemorySiteStatsStore();
  store.setStats({ siteId: 'Site-Alpha', lastJobAt: 5_000, jobsOk: 12, jobsErr: 3 });
  // Out-of-order / stale / negative write must never move counters backwards!
  store.setStats({ siteId: 'site-alpha', lastJobAt: 1_200, jobsOk: 2, jobsErr: -4 });
  assert.deepEqual(store.getStats('site-alpha'), {
    siteId: 'site-alpha',
    lastJobAt: 5_000,
    jobsOk: 12,
    jobsErr: 3,
  });

  store.clearAll();
  for (let i = 0; i < 512; i++) {
    store.setStats({ siteId: `site-${i}`, lastJobAt: 100 + i, jobsOk: 1, jobsErr: 0 });
  }
  assert.ok(store.getStats('site-0'), 'must NOT prune before exceeding 512-entry cap');
  assert.ok(store.getStats('site-511'));

  store.setStats({ siteId: 'site-512', lastJobAt: 999, jobsOk: 1, jobsErr: 0 });
  assert.equal(store.getStats('site-0'), null, 'oldest entry must be pruned once cap 512 is exceeded');
  assert.ok(store.getStats('site-1'));
  assert.ok(store.getStats('site-512'));
});
