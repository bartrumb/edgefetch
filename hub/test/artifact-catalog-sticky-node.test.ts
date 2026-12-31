import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { type HubSocketLike } from '../src/agent-hub';
import { canonicalAffinityHost } from '../src/agent-hub-stores';
import { readArtifactPage } from '../src/artifact-read';
import { encodeBodyForWire } from '../src/bytes';
import { executeCatalogCall, resetCatalogStateForTests } from '../src/catalog';
import { handleMcpRequest } from '../src/mcp';
import { type McpServerDeps } from '../src/mcp-call';
import { createAskNode } from '../src/node-processing';
import { writeArtifactToR2 } from '../src/storage';
import { NodeFsR2Bucket } from './stubs/cf-storage-mocks.ts';
import { createMemoryOAuthStore, createTestHubEngine } from './support/stores.ts';

async function withBucket(fn: (bucket: R2Bucket) => Promise<void>): Promise<void> {
  const dir = mkdtempSync(join(tmpdir(), 'ef-artifact-catalog-'));
  try {
    await fn(new NodeFsR2Bucket(dir) as unknown as R2Bucket);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test('encodeBodyForWire preserves leading UTF-8 BOM so fetch_url and read_artifact offsets match', () => {
  const raw = new Uint8Array([0xef, 0xbb, 0xbf, ...new TextEncoder().encode('RFC 9110')]);
  const out = encodeBodyForWire(raw);
  assert.equal(out.bodyEncoding, 'utf-8');
  assert.equal(out.body.length, 9);
  assert.equal(out.body.charCodeAt(0), 0xfeff);
  assert.equal(out.body.slice(1), 'RFC 9110');
});

test('read_artifact returns native MCP image block without leaking internal fields, plus offsetClamped and formatFallback', async () => {
  await withBucket(async (bucket) => {
    const pngBytes = new Uint8Array([
      0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
      0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
      0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
      0x08, 0x02,
    ]);
    const pngArt = await writeArtifactToR2({ bucket, rawBytes: pngBytes });
    const txtArt = await writeArtifactToR2({ bucket, rawBytes: new TextEncoder().encode('hello world') });

    // 1. Auto-detect image on MCP read_artifact (format omitted, offset 0, <= 4 MiB) & explicit format:"image"
    const deps: McpServerDeps = {
      serverName: 'edgefetch-test',
      serverVersion: '2.9.11',
      ownerSecret: 'test-owner-secret-token-1234567890',
      oauthStore: createMemoryOAuthStore(),
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: async () => ({ status: 503, via: 'hub', bodyText: '{}' }),
      readArtifact: async (params) => {
        const res = await readArtifactPage({ bucket, allowImageBlock: true, ...params });
        return res.ok ? { ok: true, page: res.page as unknown as Record<string, unknown> } : res;
      },
    };
    const callMcp = async (args: Record<string, unknown>) => {
      const req = new Request('https://hub.example/mcp', {
        method: 'POST',
        headers: {
          authorization: 'Bearer test-owner-secret-token-1234567890',
          'content-type': 'application/json',
          'mcp-protocol-version': '2025-11-25',
        },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'read_artifact', arguments: args } }),
      });
      const res = await handleMcpRequest(req, new URL(req.url), deps);
      assert.equal(res.status, 200);
      return (await res.json()) as { result: { isError?: boolean; content: Array<Record<string, unknown>> } };
    };

    const imgReply = await callMcp({ artifactId: pngArt.blobSha256, format: 'image' });
    assert.equal(imgReply.result.isError, undefined);
    assert.equal(imgReply.result.content.length, 2);
    const metaJson = JSON.parse(String(imgReply.result.content[0]!.text)) as Record<string, unknown>;
    assert.equal(metaJson.format, 'image');
    assert.equal(metaJson.mimeType, 'image/png');
    assert.equal('_mcpImageData' in metaJson, false);
    assert.equal(imgReply.result.content[1]!.type, 'image');
    assert.equal(imgReply.result.content[1]!.mimeType, 'image/png');
    assert.equal(typeof imgReply.result.content[1]!.data, 'string');

    // ASCII-valid GIF header/body must still emit base64 in _mcpImageData (never raw UTF-8 text).
    const asciiGif = new TextEncoder().encode('GIF89aABCDEF123456');
    const gifArt = await writeArtifactToR2({ bucket, rawBytes: asciiGif });
    const gifReply = await callMcp({ artifactId: gifArt.blobSha256, format: 'image' });
    assert.equal(gifReply.result.isError, undefined);
    assert.equal(gifReply.result.content[1]!.mimeType, 'image/gif');
    assert.equal(gifReply.result.content[1]!.data, Buffer.from(asciiGif).toString('base64'));

    // 2. formatFallback when markdown falls back to raw + offsetClamped when offset > totalChars
    const clamped = await readArtifactPage({ bucket, blobSha256: txtArt.blobSha256, format: 'markdown', offset: 9999, limit: 100 });
    assert.ok(clamped.ok);
    assert.equal(clamped.page.requestedFormat, 'markdown');
    assert.equal(clamped.page.formatFallback, 'raw_no_derived_markdown');
    assert.equal(clamped.page.offsetClamped, true);
    assert.equal(clamped.page.requestedOffset, 9999);
    assert.equal(clamped.page.offset, 11);
  });
});

test('catalog emits 64-hex content-addressed artifactId readable by read_artifact, inline records, and emptyReason', async () => {
  await withBucket(async (bucket) => {
    resetCatalogStateForTests();
    const ndjson =
      JSON.stringify({
        platform: 'shopify',
        origin: 'https://shop.example',
        productId: 'p1',
        handle: 'trail-boot',
        url: 'https://shop.example/products/trail-boot',
        title: 'Trail Boot',
        vendor: 'TrailCo',
        productType: 'Footwear',
        tags: ['outdoor'],
        options: [],
        variants: [{ variantId: 'v1', sku: 'BOOT-01', title: '10', options: ['10'], price: 120, available: true }],
      }) + '\n';

    const res = await executeCatalogCall({
      payload: { url: 'https://shop.example', fields: 'lean' },
      env: { ARTIFACTS: bucket },
      userId: 'gh_17114576',
      askNode: async () => ({
        status: 200,
        via: 'agent:node-1',
        body: {
          ok: true,
          status: 'complete',
          platform: 'shopify',
          origin: 'https://shop.example',
          products: 1,
          variants: 1,
          pages: 1,
          pagesRead: 1,
          pauseMs: 2000,
          durationMs: 50,
        },
        catalog: { products: ndjson, hashes: { products: { p1: 'h1' }, variants: { 'p1::v1': 'hv1' } } },
      }),
    });
    assert.equal(res.status, 200);
    const aid = String(res.body.artifactId ?? '');
    assert.match(aid, /^[0-9a-f]{64}$/, `artifactId must be a 64-hex SHA-256, got ${aid}`);
    assert.equal(aid.includes('gh_17114576'), false);
    assert.ok(Array.isArray(res.body.records) && res.body.records.length === 1);
    assert.equal((res.body.records[0] as Record<string, unknown>).sku, 'BOOT-01');

    // artifactId must be readable via readArtifactPage by the same user
    const pg = await readArtifactPage({ bucket, blobSha256: aid, userId: 'gh_17114576', visibility: 'private' });
    assert.ok(pg.ok, JSON.stringify(pg));
    assert.ok((pg.page.content ?? '').includes('Trail Boot'));

    // Empty 200 storefront emits emptyReason + note
    const emptyRes = await executeCatalogCall({
      payload: { url: 'https://empty.example' },
      env: { ARTIFACTS: bucket },
      askNode: async () => ({
        status: 200,
        via: 'agent:node-1',
        body: {
          ok: true,
          status: 'complete',
          platform: 'shopify',
          origin: 'https://empty.example',
          products: 0,
          variants: 0,
          pages: 1,
          pagesRead: 1,
          pauseMs: 2000,
          durationMs: 20,
        },
        catalog: { products: '', hashes: { products: {}, variants: {} } },
      }),
    });
    assert.equal(emptyRes.status, 200);
    assert.equal(emptyRes.body.emptyReason, 'endpoint_returned_empty_array');
    assert.equal(typeof emptyRes.body.note, 'string');
  });
});

test('AgentHubEngine stickyHost pins consecutive scrapes to warm node and rewrites multi-URL results[i].via', async () => {
  let now = 1_700_000_000_000;
  const sentTo: string[] = [];
  const makeSocket = (siteId: string, connectedAt: number): HubSocketLike => {
    let att: unknown = {
      siteId,
      connectedAt,
      lastJobAt: 0,
      jobsOk: 0,
      jobsErr: 0,
      version: '2.9.11',
      capabilities: ['artifacts-v1'],
    };
    const sock: HubSocketLike = {
      readyState: 1,
      send(raw: string) {
        const msg = JSON.parse(raw) as { jobId: string; jobNonce: string };
        sentTo.push(siteId);
        const body = JSON.stringify({
          ok: true,
          via: 'local-hub',
          results: [{ ok: true, url: 'https://docs.example.com/a', via: 'local-hub' }],
        });
        queueMicrotask(() => {
          engine.deliverRelayReply(msg.jobId, msg.jobNonce, siteId, {
            status: 200,
            headers: { 'content-type': 'application/json', 'x-crawler-via': 'local-hub' },
            bodyB64: btoa(body),
          });
        });
      },
      close() {},
      deserializeAttachment: () => att,
      serializeAttachment: (v) => {
        att = v;
      },
    };
    return sock;
  };

  const socks = [makeSocket('node-a', now - 2000), makeSocket('node-b', now - 1000)];
  const engine = createTestHubEngine({ getSockets: () => socks, now: () => now });
  const askNode = createAskNode({
    env: {},
    shardsFor: () => [engine],
    robotsBypassHosts: async () => [],
  });

  const r1 = await askNode({ path: '/v1/scrape', payload: { url: 'https://www.docs.example.com/a' }, userId: 'owner', source: 'test' });
  assert.equal(r1.status, 200);
  const firstSite = sentTo[0]!;
  now += 1000;
  const r2 = await askNode({ path: '/v1/scrape', payload: { url: 'https://docs.example.com/b' }, userId: 'owner', source: 'test' });
  assert.equal(r2.status, 200);
  assert.equal(sentTo[1], firstSite, 'apex scrape must stick to the same warm node as www. scrape');
  now += 1000;
  const r3 = await askNode({ path: '/v1/catalog', payload: { url: 'https://www.docs.example.com/' }, userId: 'owner', source: 'test' });
  assert.equal(r3.status, 200);
  assert.equal(sentTo[2], firstSite, '/v1/catalog must share sticky host affinity with scrapes');
  assert.equal(canonicalAffinityHost('WWW.HenryRose.com.'), 'henryrose.com');
  assert.equal(canonicalAffinityHost('www.com'), 'www.com');
  const results = r1.body.results as Array<Record<string, unknown>>;
  assert.equal(results[0]!.via, `agent:${firstSite}`, 'results[i].via must not stay local-hub');
});
