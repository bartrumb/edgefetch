import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';
import { executeIngestPipeline, sha256HexString, writeJobManifestToR2 } from '../src/ingest.ts';
import type { HubSocketLike } from '../src/agent-hub.ts';
import { executeScrapeCall, lookupRevalidationCandidate } from '../src/scrape.ts';
import { r2ArtifactKey, r2DerivedKey, SCRAPE_PIPELINE_VERSION } from '../src/storage.ts';
import { NodeFsR2Bucket, NodeSqliteD1Database } from './stubs/cf-storage-mocks.ts';
import { resolveAdapterFixturePath } from './helpers/adapter-layout.ts';

const sha256BytesHex = async (bytes: Uint8Array) =>
  Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');

async function gzip(bytes: Uint8Array): Promise<Uint8Array> {
  return new Uint8Array(await new Response(new Blob([bytes]).stream().pipeThrough(new CompressionStream('gzip'))).arrayBuffer());
}

/** Seeds a verified page with validators (ETag/Last-Modified) + its generic derived Markdown, like a past scrape. */
async function seedRevalidatablePage(r2Bucket: NodeFsR2Bucket, metaDb: NodeSqliteD1Database, url: string, html: string, now: number) {
  const bytes = new TextEncoder().encode(html);
  const gz = await gzip(bytes);
  const blobSha = await sha256BytesHex(gz);
  const contentSha = await sha256HexString(html);
  await r2Bucket.put(r2ArtifactKey('stored', blobSha), gz);
  const manifest = await writeJobManifestToR2({
    bucket: r2Bucket as unknown as R2Bucket,
    jobId: `job_seed_${contentSha.slice(0, 8)}`,
    via: 'agent:site-arm64',
    rawReplyText: JSON.stringify({
      results: [
        {
          id: '1',
          url,
          status: 200,
          outcome: 'ok',
          contentType: 'text/html; charset=utf-8',
          etag: '"etag-seed-v1"',
          lastModified: 'Wed, 18 Nov 2026 12:00:00 GMT',
          artifact: {
            blobSha256: blobSha,
            contentSha256: contentSha,
            contentBytes: bytes.byteLength,
            storedBytes: gz.byteLength,
            encoding: 'gzip',
            retention: 'stored',
          },
        },
      ],
    }),
    now,
  });
  assert.equal(manifest.ok, true);
  if (manifest.ok) {
    await executeIngestPipeline(
      { ARTIFACTS: r2Bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database },
      { manifestKey: manifest.manifestKey, jobId: `job_seed_${contentSha.slice(0, 8)}`, via: 'agent:site-arm64' },
      undefined,
      { now },
    );
  }
  return { contentSha };
}

function freshStores() {
  const dir = mkdtempSync(join(tmpdir(), 'ef-sweep-fixes-'));
  const metaDb = new NodeSqliteD1Database(':memory:', [resolve('migrations/meta/0001_tracking.sql')]);
  const r2Bucket = new NodeFsR2Bucket(join(dir, 'r2'));
  return {
    dir,
    metaDb,
    r2Bucket,
    cleanup: () => {
      try {
        rmSync(dir, { recursive: true, force: true });
      } catch {
        // Windows SQLite/R2 handle release lag
      }
    },
  };
}

test('SWEEP-1: a URL a host HTML adapter claims never takes the generic R5 304 shortcut (keeps extractorId and adapter output)', async () => {
  const fixture = JSON.parse(
    readFileSync(resolveAdapterFixturePath('hardware-farm-specs'), 'utf8'),
  ) as { inputUrl: string; mockPayload: string; expectMarkdownIncludes: string[] };
  const { metaDb, r2Bucket, cleanup } = freshStores();
  try {
    const url = fixture.inputUrl;
    const seededAt = 1_700_000_000_000;
    await seedRevalidatablePage(r2Bucket, metaDb, url, fixture.mockPayload, seededAt);

    const sentConditional: string[] = [];
    const res = await executeScrapeCall({
      payload: { url, maxAgeMs: 0, discoverLlmsTxt: false },
      env: { ARTIFACTS: r2Bucket as unknown as R2Bucket, META: metaDb as unknown as D1Database },
      now: seededAt + 120_000,
      executeHubFetch: async (_target, rawCall) => {
        const req = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string; ifNoneMatch?: string; ifModifiedSince?: string }> })
          .requests[0]!;
        // The origin really is unchanged: any conditional request is answered 304, exactly like production.
        if (req.ifNoneMatch || req.ifModifiedSince) {
          sentConditional.push(req.url);
          return {
            status: 200,
            via: 'agent:site-arm64',
            bodyText: JSON.stringify({ results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 304, outcome: 'ok' }] }),
          };
        }
        return {
          status: 200,
          via: 'agent:site-arm64',
          bodyText: JSON.stringify({
            results: [{ id: req.id, url: req.url, finalUrl: req.url, status: 200, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: fixture.mockPayload }],
          }),
        };
      },
    });
    assert.deepEqual(sentConditional, [], 'adapter-claimed URLs must not send If-None-Match / If-Modified-Since');
    assert.equal(res.status, 200);
    assert.notEqual(res.body.revalidated, true, 'must not be served from the generic 304 shortcut');
    assert.equal(res.body.extractorId, 'hardware-farm-specs');
    for (const needle of fixture.expectMarkdownIncludes) {
      assert.ok(String(res.body.markdown).includes(needle), `adapter output must include ${needle}`);
    }
  } finally {
    cleanup();
  }
});

test('SWEEP-2: a stored document with empty Markdown is never offered as a revalidation candidate', async () => {
  const { metaDb, r2Bucket, cleanup } = freshStores();
  try {
    const url = 'https://handbook.example.com/empty-shell';
    const { contentSha } = await seedRevalidatablePage(
      r2Bucket,
      metaDb,
      url,
      '<html><head><title>Handbook</title></head><body><main><h1>Handbook</h1><p>Real verified prose for the stored derivation.</p></main></body></html>',
      1_700_000_000_000,
    );
    const before = await lookupRevalidationCandidate({ bucket: r2Bucket as unknown as R2Bucket, metaDb: metaDb as unknown as D1Database, url });
    assert.ok(before, 'precondition: the seeded page is a revalidation candidate');
    // The derivation became empty (an unhydrated shell): it must no longer be replayed as an active 304 hit.
    await r2Bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', contentSha), '  \n');
    const after = await lookupRevalidationCandidate({ bucket: r2Bucket as unknown as R2Bucket, metaDb: metaDb as unknown as D1Database, url });
    assert.equal(after, null);
  } finally {
    cleanup();
  }
});

test('SWEEP-3: a self-twin API URL whose dispatch fails transiently returns a retryable adapter error, not a generic dump', async () => {
  const url = 'https://api.searchspring.net/api/search/search.json?siteId=rn129l&q=router&resultsFormat=native';
  for (const dispatchStatus of [429, 503, 504]) {
    let calls = 0;
    const res = await executeScrapeCall({
      payload: { url, maxAgeMs: 0, discoverLlmsTxt: false },
      env: {},
      executeHubFetch: async () => {
        calls++;
        return { status: dispatchStatus, via: 'hub', bodyText: JSON.stringify({ error: 'busy' }) };
      },
    });
    assert.equal(calls, 1, `HTTP ${dispatchStatus}: the same endpoint must not be re-fetched through the generic path`);
    assert.equal(res.status, dispatchStatus === 429 ? 429 : 503);
    assert.equal(res.body.ok, false);
    assert.equal(res.body.error, 'adapter_unavailable');
    assert.equal(res.body.adapter, 'searchspring');
    assert.equal(res.body.retryable, true);
    assert.equal(res.body.upstreamStatus, dispatchStatus);
  }

  // A healthy dispatch still formats through the adapter.
  const ok = await executeScrapeCall({
    payload: { url, maxAgeMs: 0, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: async (_t, rawCall) => {
      const req = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
      return {
        status: 200,
        via: 'agent:site-x86',
        bodyText: JSON.stringify({
          results: [
            {
              id: req.id,
              url: req.url,
              finalUrl: req.url,
              status: 200,
              outcome: 'ok',
              contentType: 'application/json',
              body: JSON.stringify({ pagination: { totalResults: 1 }, results: [{ name: 'Router Lift', sku: 'GRP41034', brand: 'Rockler', price: '399.99' }] }),
            },
          ],
        }),
      };
    },
  });
  assert.equal(ok.status, 200);
  assert.equal(ok.body.extractorId, 'searchspring');
});

test('SWEEP-4: scrape spans record the target host and why a registry twin fell back to generic (never the host on private scrapes)', async () => {
  const { RequestTracer } = await import('../src/otel.ts');
  const crateJson = JSON.stringify({
    crate: { id: 'serde', name: 'serde', description: 'A generic serialization/deserialization framework', max_version: '1.0.229', downloads: 1 },
    versions: [{ num: '1.0.229', license: 'MIT OR Apache-2.0', features: {} }],
  });
  const fetchWith = (twinOutcome: 'ok' | 'not_found') => async (_t: unknown, rawCall: string) => {
    const req = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    const isApi = req.url.includes('/api/v1/crates/');
    const ok = !isApi || twinOutcome === 'ok';
    return {
      status: 200,
      via: 'agent:site-x86',
      bodyText: JSON.stringify({
        results: [
          {
            id: req.id,
            url: req.url,
            finalUrl: req.url,
            status: ok ? 200 : 404,
            outcome: ok ? 'ok' : 'not_found',
            contentType: isApi ? 'application/json' : 'text/html; charset=utf-8',
            body: isApi ? (ok ? crateJson : '{"errors":[{"detail":"Not Found"}]}') : '<html><head><title>serde</title></head><body><main><h1>serde</h1><p>Generic page text for the crate.</p></main></body></html>',
          },
        ],
      }),
    };
  };
  const run = async (twinOutcome: 'ok' | 'not_found', userId?: string) => {
    const t = RequestTracer.fromRequest(new Request('https://hub.example.com/v1/scrape'));
    await t.withSpan('edgefetch.scrape', async () => {
      await executeScrapeCall({
        payload: { url: 'https://crates.io/crates/serde', maxAgeMs: 0, discoverLlmsTxt: false },
        env: {},
        ...(userId ? { userId } : {}),
        executeHubFetch: fetchWith(twinOutcome),
        selfHost: 'hub.example.com',
      });
    });
    return t.getRecordedSpans().find((s) => s.name === 'edgefetch.scrape')?.attributes ?? {};
  };

  const fellBack = await run('not_found');
  assert.equal(fellBack['edgefetch.target_host'], 'crates.io');
  assert.equal(fellBack['edgefetch.adapter_fallback'], 'crates-io:twin_not_found');

  const twinOk = await run('ok');
  assert.equal(twinOk['edgefetch.target_host'], 'crates.io');
  assert.equal(twinOk['edgefetch.adapter_id'], 'crates-io');
  assert.equal(twinOk['edgefetch.adapter_fallback'], undefined, 'a successful twin records no fallback reason');

  const privateRun = await run('ok', 'alice');
  assert.equal(privateRun['edgefetch.target_host'], undefined, 'private scrapes never record the target host');
});

test('SWEEP-5: when an adapter source fails and the page fallback is empty, scrape reports adapter_unavailable instead of an empty success', async () => {
  // Live v2.8.62 check: Europe PMC was slow (twin error) and PubMed answered HTTP 203 with an empty body.
  const url = 'https://pubmed.ncbi.nlm.nih.gov/31452104/';
  const fetchWith = (pageStatus: number, pageBody: string) => async (_t: unknown, rawCall: string) => {
    const req = (JSON.parse(rawCall) as { requests: Array<{ id: string; url: string }> }).requests[0]!;
    const isApi = req.url.includes('europepmc');
    return {
      status: 200,
      via: 'agent:site-x86',
      bodyText: JSON.stringify({
        results: [
          isApi
            ? { id: req.id, url: req.url, outcome: 'error', problem: 'context deadline exceeded' }
            : { id: req.id, url: req.url, finalUrl: req.url, status: pageStatus, outcome: 'ok', contentType: 'text/html; charset=utf-8', body: pageBody },
        ],
      }),
    };
  };

  const empty = await executeScrapeCall({ payload: { url, maxAgeMs: 0, discoverLlmsTxt: false }, env: {}, executeHubFetch: fetchWith(203, '') });
  assert.equal(empty.status, 503);
  assert.equal(empty.body.ok, false);
  assert.equal(empty.body.error, 'adapter_unavailable');
  assert.equal(empty.body.adapter, 'pubmed-europepmc');
  assert.equal(empty.body.retryable, true);
  assert.match(String(empty.body.message), /twin_error/);

  const page = await executeScrapeCall({
    payload: { url, maxAgeMs: 0, discoverLlmsTxt: false },
    env: {},
    executeHubFetch: fetchWith(200, '<html><head><title>Molegro Virtual Docker for Docking</title></head><body><main><h1>Molegro Virtual Docker for Docking</h1><p>Molegro Virtual Docker is a protein-ligand docking simulation program.</p></main></body></html>'),
  });
  assert.equal(page.status, 200);
  assert.equal(page.body.ok, true);
  assert.ok(String(page.body.markdown).includes('protein-ligand docking'));
  assert.ok(
    (page.body.warnings as string[] | undefined)?.some((w) => w.includes('pubmed-europepmc') && w.includes('twin_error')),
    'a page fallback with content says the adapter source failed',
  );
});

test('SWEEP-6: an adapter source that timed out at the site is not re-sent to another node; other failures still are', async () => {
  const { AgentHubEngine, isAdapterSourceTimeout } = await import('../src/agent-hub.ts');
  const { createMemoryCooldownStore } = await import('./support/agent-hub.ts');
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pmc-europepmc' }, 'context deadline exceeded'), true);
  // Production: a node's per-request timer on a site feed comes back as "context canceled" (nodes up to 2.8.63).
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pubmed-europepmc' }, 'context canceled'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-pubmed-europepmc' }, 'Get "https://www.ebi.ac.uk/x": context canceled'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'context deadline exceeded (no answer within the 30s request timeout)'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'scrape-1' }, 'context canceled'), false);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'Get "https://a.example/": net/http: request canceled (Client.Timeout exceeded)'), true);
  assert.equal(isAdapterSourceTimeout({ id: 'twin-x' }, 'connection reset'), false);
  assert.equal(isAdapterSourceTimeout({ id: 'scrape-1' }, 'context deadline exceeded'), false);

  let now = 1_700_000_000_000;
  let n = 0;
  const sockets: HubSocketLike[] = [];
  const engine = new AgentHubEngine({ getSockets: () => sockets, cooldowns: createMemoryCooldownStore(), now: () => now, uuid: () => `s6-${++n}` });
  const jobsBySite: Record<string, number> = { first: 0, second: 0 };
  let firstProblem = 'context deadline exceeded';
  const makeWs = (site: string) => {
    let att: unknown;
    return {
      send(msg: string) {
        const frame = JSON.parse(msg) as Record<string, unknown>;
        if (!frame.jobId) return;
        jobsBySite[site]++;
        queueMicrotask(() => {
          const result = site === 'first' ? { status: 0, outcome: 'error', problem: firstProblem } : { status: 200, outcome: 'ok' };
          engine.completeJob(String(frame.jobId), String(frame.jobNonce), site, JSON.stringify({ results: [result] }));
        });
      },
      close() {},
      serializeAttachment(v: unknown) {
        att = v;
      },
      deserializeAttachment() {
        return att;
      },
    };
  };
  const wsFirst = makeWs('first') as unknown as HubSocketLike;
  const wsSecond = makeWs('second') as unknown as HubSocketLike;
  engine.registerAgent(wsFirst, 'first', 'amd64', { publicIp: '198.51.100.61' });
  now += 10;
  engine.registerAgent(wsSecond, 'second', 'amd64', { publicIp: '198.51.100.62' });
  sockets.push(wsFirst, wsSecond);
  const makeFirstLru = () => {
    wsFirst.serializeAttachment({ ...(wsFirst.deserializeAttachment() as object), lastJobAt: 0 });
    wsSecond.serializeAttachment({ ...(wsSecond.deserializeAttachment() as object), lastJobAt: now + 50 });
  };

  makeFirstLru();
  const twinOut = await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'twin-pmc-europepmc', url: 'https://www.ebi.ac.uk/europepmc/webservices/rest/PMC1/fullTextXML', kind: 'text' }] }));
  assert.deepEqual(jobsBySite, { first: 1, second: 0 });
  assert.match(twinOut.bodyText, /context deadline exceeded/);

  // A page request that timed out, and a twin that failed for another reason, still move to the other node.
  makeFirstLru();
  await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'scrape-1', url: 'https://slow-page.example/' }] }));
  assert.deepEqual(jobsBySite, { first: 2, second: 1 });
  makeFirstLru();
  firstProblem = 'connection reset';
  await engine.dispatchFetch(JSON.stringify({ maxSeconds: 45, requests: [{ id: 'twin-x', url: 'https://api.example/x.json', kind: 'json' }] }));
  assert.deepEqual(jobsBySite, { first: 3, second: 2 });
});
