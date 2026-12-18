import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';
import { executeIngestPipeline, writeJobManifestToR2 } from '../src/ingest.ts';
import { sha256HexString } from '../src/storage.ts';
import type { HubSocketLike } from '../src/agent-hub.ts';

import { r2ArtifactKey } from '../src/storage.ts';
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
  const dir = mkdtempSync(join(tmpdir(), 'ef-source-failures-'));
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

test('an API call that timed out is not sent to another node, and other failures are', async () => {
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
