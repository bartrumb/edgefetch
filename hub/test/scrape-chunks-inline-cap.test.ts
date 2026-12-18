// K1 follow-up: the scrape `chunks` array honours the MCP inline cap.
//
// K1 (R7) capped inline MCP output at 40,000 chars unless `allowLarge:true` (Go `extract.ClampMCPInlineChars`), but a
// JSON record array still returned every record chunk next to the capped Markdown, so an unfiltered ~65K+ array got
// around the cap. The chunk budget is Go `extract.CapInlineChunks` (WASM `mcp_cap_inline_chunks`): whole chunks, in
// order, within the same effective maxChars the Markdown gets, with chunksTruncated/chunksReturned/chunksTotal and a
// read_artifact pointer when chunks are dropped.
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { handleMcpRequest, type McpServerDeps } from '../src/mcp.ts';
import { createMemoryOAuthStore } from './support/oauth.ts';
import { executeScrapeCall } from '../src/scrape.ts';
import { HUB_VERSION } from '../src/update-check.ts';
import { NodeFsR2Bucket } from './stubs/cf-storage-mocks.ts';

const JSON_URL = 'https://api.example.com/catalog/items.json';
const SECRET = 'owner-secret-token-for-scrape-chunk-cap-test-5678';
// 150 synthetic records of ~500 chars each: ~75K chars of chunk text, past the 40K MCP inline cap but under the
// 100K allowLarge default, so allowLarge returns every chunk.
const RECORDS = Array.from({ length: 150 }, (_, i) => ({
  id: `item-${String(i).padStart(3, '0')}`,
  title: `Synthetic Catalog Item ${i}`,
  description: `Synthetic description ${i}. ` + 'Placeholder filler text for the chunk budget test. '.repeat(8),
}));
const JSON_BODY = JSON.stringify(RECORDS);

function originStub() {
  return async (_target: string, rawCall: string) => {
    const parsed = JSON.parse(rawCall) as { requests: Array<{ id?: string }> };
    const id = parsed.requests[0]?.id ?? 'scrape-1';
    return {
      status: 200,
      via: 'agent:chunk-cap',
      bodyText: JSON.stringify({
        results: [
          {
            id,
            url: JSON_URL,
            finalUrl: JSON_URL,
            status: 200,
            outcome: 'ok',
            contentType: 'application/json',
            body: JSON_BODY,
            bodyEncoding: 'utf-8',
          },
        ],
      }),
    };
  };
}

function makeDeps(bucket: R2Bucket): McpServerDeps {
  return {
    serverName: 'edgefetch-mcp',
    serverVersion: HUB_VERSION,
    ownerSecret: SECRET,
    oauthStore: createMemoryOAuthStore(),
    allowedTargets: ['auto', 'agent', 'container'],
    defaultTarget: 'auto',
    listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
    executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
    executeScrape: async ({ args }) =>
      executeScrapeCall({
        payload: { ...(args as Record<string, unknown>), discoverLlmsTxt: false },
        env: { ARTIFACTS: bucket },
        now: 1_800_000_000_000,
        executeHubFetch: originStub(),
      }),
  };
}

async function mcpScrape(deps: McpServerDeps, args: Record<string, unknown>): Promise<Record<string, unknown>> {
  const res = await handleMcpRequest(
    new Request('https://hub.example.com/mcp', {
      method: 'POST',
      headers: { authorization: `Bearer ${SECRET}`, 'content-type': 'application/json' },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'scrape', arguments: args } }),
    }),
    new URL('https://hub.example.com/mcp'),
    deps,
  );
  const rpc = (await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } };
  assert.notEqual(rpc.result.isError, true, rpc.result.content[0]?.text);
  return JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>;
}

type Chunk = { ordinal: number; heading: string; text: string };
const chunkChars = (chunks: Chunk[]) => chunks.reduce((n, c) => n + c.heading.length + c.text.length, 0);

test('K1 follow-up: MCP scrape of a large JSON record array caps chunks at 40000 chars unless allowLarge', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'ef-chunk-cap-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const deps = makeDeps(new NodeFsR2Bucket(dir) as unknown as R2Bucket);

  const capped = await mcpScrape(deps, { url: JSON_URL });
  const cappedChunks = capped.chunks as Chunk[];
  assert.ok(Array.isArray(cappedChunks), `chunks missing: ${JSON.stringify(capped).slice(0, 400)}`);
  assert.ok(chunkChars(cappedChunks) <= 40_000, `expected <= 40000 chunk chars, got ${chunkChars(cappedChunks)}`);
  assert.ok(cappedChunks.length > 0, 'a 40K budget still returns the leading chunks');
  assert.equal(capped.chunksTruncated, true);
  assert.equal(capped.chunksReturned, cappedChunks.length);
  assert.equal(capped.chunksTotal, RECORDS.length);
  // Whole chunks, in order: the kept set is the leading prefix.
  assert.deepEqual(
    cappedChunks.map((c) => c.ordinal),
    cappedChunks.map((_, i) => cappedChunks[0]!.ordinal + i),
  );
  // Counts describe the whole array, not just what was inlined.
  assert.equal(capped.recordCount, RECORDS.length);
  assert.equal(capped.totalRecords, RECORDS.length);
  // No silent loss: a read_artifact pointer for the full content.
  const pointer = (capped.markdownArtifactId ?? capped.artifactId) as string | undefined;
  assert.ok(pointer, 'expected markdownArtifactId or artifactId to page the full content');
  const hint = String(capped.chunksHint ?? '');
  assert.ok(hint.includes('read_artifact') && hint.includes(pointer), `expected a read_artifact hint naming ${pointer}: ${hint}`);

  const large = await mcpScrape(deps, { url: JSON_URL, allowLarge: true });
  const largeChunks = large.chunks as Chunk[];
  assert.equal(largeChunks.length, RECORDS.length);
  assert.ok(chunkChars(largeChunks) > 40_000, `fixture must exceed the cap, got ${chunkChars(largeChunks)}`);
  assert.equal(large.chunksTruncated, undefined);
  assert.equal(large.chunksHint, undefined);
  assert.equal(large.recordCount, RECORDS.length);
  assert.equal(large.totalRecords, RECORDS.length);
});
