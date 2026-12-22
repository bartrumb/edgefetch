// search_artifact on the Worker: offsets are read_artifact's UTF-16 offsets, text is what read_artifact would serve,
// and a 16 MB document goes through WASM in chunks. Matching itself is tested in internal/artifactsearch (Go).
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { NodeFsR2Bucket } from './stubs/cf-storage-mocks.ts';
import { handleMcpRequest } from '../src/mcp';
import { type McpServerDeps } from '../src/mcp-call';
import { SCRAPE_PIPELINE_VERSION } from '../src/storage';
import { handleArtifactGetRequest, readArtifactPage, searchArtifact } from '../src/artifact-read';
import { isValidSha256Hex, r2DerivedKey, writeArtifactToR2 } from '../src/storage';
import { countWasmCallsForTests } from '../src/wasm-bridge';
import { createMemoryOAuthStore } from './support/stores.ts';

interface Found {
  matches: Array<{ offset: number; line: number; length: number; text: string; textOffset: number; textTruncated?: boolean }>;
  totalMatches: number;
  totalMatchesComplete: boolean;
  nextCursor: string | null;
  totalChars: number;
  totalRecords?: number;
}

const enc = new TextEncoder();

async function withBucket(fn: (bucket: R2Bucket) => Promise<void>): Promise<void> {
  const dir = mkdtempSync(join(tmpdir(), 'ef-artifact-search-'));
  try {
    await fn(new NodeFsR2Bucket(dir) as unknown as R2Bucket);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

async function search(bucket: R2Bucket, blobSha256: string, args: Record<string, unknown>, format?: 'raw' | 'markdown'): Promise<Found> {
  const out = await searchArtifact({ bucket, blobSha256, args, ...(format ? { format } : {}) });
  assert.ok(out.ok, JSON.stringify(out));
  return out.result as unknown as Found;
}

/** Each match reads back through read_artifact at its own offset, and text is the read_artifact slice. */
async function assertReadsBack(bucket: R2Bucket, id: string, doc: string, found: Found, format?: 'raw' | 'markdown'): Promise<void> {
  for (const m of found.matches) {
    const at = await readArtifactPage({ bucket, blobSha256: id, offset: m.offset, limit: Math.max(2, m.length), ...(format ? { format } : {}) });
    assert.ok(at.ok);
    assert.equal(at.page.offset, m.offset, 'offset must not land inside a surrogate pair');
    assert.equal(m.line, doc.slice(0, m.offset).split('\n').length);
  }
}

test('offsets are UTF-16 and work in read_artifact with emoji and CJK text, across feed chunks', async () => {
  await withBucket(async (bucket) => {
    // An astral character at an odd offset makes the 512 Ki-char chunk edge fall inside a surrogate pair, and the
    // needle straddles the next edge.
    const edge = 512 * 1024;
    let doc = 'a' + '😀'.repeat(edge / 2);
    doc += '\n格' + '文'.repeat(2 * edge - doc.length - 6) + '価格は😀NEEDLE円\nend NEEDLE';
    const { blobSha256 } = await writeArtifactToR2({ bucket, rawBytes: enc.encode(doc) });
    for (const args of [{ text: 'needle', context: 4 }, { pattern: '\\p{Han}は.NEEDLE|NEEDLE$', context: 4 }]) {
      const found = await search(bucket, blobSha256, args);
      assert.equal(found.totalMatches, 2);
      assert.equal(found.totalChars, doc.length);
      for (const m of found.matches) {
        assert.equal(doc.slice(m.textOffset, m.textOffset + m.text.length), m.text);
        assert.ok(doc.slice(m.offset, m.offset + m.length).endsWith('NEEDLE'));
      }
      await assertReadsBack(bucket, blobSha256, doc, found);
    }
    const emoji = await search(bucket, blobSha256, { text: '😀', limit: 1 });
    assert.equal(emoji.totalMatches, edge / 2 + 1);
    const next = await search(bucket, blobSha256, { text: '😀', limit: 3, cursor: emoji.nextCursor });
    assert.deepEqual(next.matches.map((m) => m.offset), [3, 5, 7]);
    assert.equal(next.totalMatches, emoji.totalMatches);
  });
});

test('Markdown match text is exactly the sanitized read_artifact slice', async () => {
  await withBucket(async (bucket) => {
    const sha = 'ab'.repeat(32);
    const md = `# Doc\n\n${'Plain prose 日本.\n\n'.repeat(1500)}\`\`\`html\n<b>needle in code</b>\n\`\`\`\n\nneedle in prose\n`;
    await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', sha), md, {
      customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
    });
    const id = `md:${sha}`;
    const found = await search(bucket, id, { text: 'needle', context: 5 });
    assert.equal(found.totalMatches, 2);
    await assertReadsBack(bucket, id, md, found);
    for (const m of found.matches) {
      const from = m.offset - m.textOffset;
      const limit = from + m.length + 5;
      const page = await readArtifactPage({ bucket, blobSha256: id, offset: m.textOffset, limit });
      assert.ok(page.ok);
      assert.equal(m.text, page.page.content);
    }
    assert.match(found.matches[0]!.text, /```/, 'a slice inside a fence is served fenced');
  });
});

test('REST and MCP share read_artifact errors; a bad query is 400 and no match is ok', async () => {
  await withBucket(async (bucket) => {
    const priv = await writeArtifactToR2({ bucket, rawBytes: enc.encode('{"id":1}\n{"id":2}\n'), userId: 'gh_1', privateOnly: true });
    const bin = await writeArtifactToR2({ bucket, rawBytes: new Uint8Array([0xff, 0xfe, 0x00, 0x81]) });
    const get = async (id: string, query: string, userId = 'gh_1') => {
      const url = new URL(`https://hub.example.com/v1/artifacts/${id}/search?${query}`);
      const res = await handleArtifactGetRequest({ request: new Request(url), url, blobSha256: id, bucket, userId, search: true });
      return { res, body: (await res.json()) as Record<string, unknown> };
    };
    const ok = await get(priv.blobSha256, 'filter=id%3D2&limit=1');
    assert.equal(ok.res.status, 200);
    assert.equal(ok.res.headers.get('cache-control'), 'private, no-store');
    assert.equal(ok.body.visibility, 'private');
    assert.equal((ok.body as unknown as Found).matches[0]!.text, '{"id":2}');
    assert.equal((ok.body as unknown as Found).totalRecords, 2);

    const other = await get(priv.blobSha256, 'text=id', 'gh_2');
    const missing = await get('0'.repeat(64), 'text=id', 'gh_2');
    assert.equal(other.res.status, 404);
    assert.deepEqual(other.body, missing.body, 'another user sees the same answer as for an unknown artifact');
    const readMissing = await readArtifactPage({ bucket, blobSha256: '0'.repeat(64), userId: 'gh_2' });
    assert.ok(!readMissing.ok);
    assert.equal(missing.body.error, readMissing.error);

    assert.equal((await get(priv.blobSha256, 'pattern=%28')).body.error, 'invalid_pattern');
    assert.equal((await get(priv.blobSha256, 'pattern=%28')).res.status, 400);
    assert.equal((await get(priv.blobSha256, '')).res.status, 400);
    const none = await get(priv.blobSha256, 'text=absent');
    assert.equal(none.res.status, 200);
    assert.deepEqual((none.body as unknown as Found).matches, []);
    assert.equal((await get(bin.blobSha256, 'text=a', 'owner')).body.error, 'artifact_not_text');

    const secret = 'owner-secret-token-for-search-artifact-test-12';
    const big = `[${Array.from({ length: 4000 }, (_, i) => JSON.stringify({ id: i, kind: i % 2 ? 'a' : 'b', html: '<p>"x"</p>'.repeat(20) })).join(',')}]`;
    const pub = await writeArtifactToR2({ bucket, rawBytes: enc.encode(big) });
    const deps: McpServerDeps = {
      serverName: 't',
      serverVersion: '0',
      ownerSecret: secret,
      oauthStore: createMemoryOAuthStore(),
      allowedTargets: ['auto'],
      defaultTarget: 'auto',
      listFleet: async () => ({ connected: 0, agents: [], affinities: [] }),
      executeFetch: async () => ({ status: 200, via: 'cf', bodyText: '{"results":[]}' }),
      searchArtifact: (p) => searchArtifact({ bucket, ...p }),
    };
    const call = async (args: Record<string, unknown>) => {
      const res = await handleMcpRequest(
        new Request('https://hub.example.com/mcp', {
          method: 'POST',
          headers: { authorization: `Bearer ${secret}`, 'content-type': 'application/json' },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'search_artifact', arguments: args } }),
        }),
        new URL('https://hub.example.com/mcp'),
        deps,
      );
      return ((await res.json()) as { result: { isError?: boolean; content: Array<{ text: string }> } }).result;
    };
    let cursor: string | null = null;
    let seen = 0;
    do {
      const out = await call({ artifactId: pub.blobSha256, filter: 'kind=a', limit: 100, ...(cursor ? { cursor } : {}) });
      assert.notEqual(out.isError, true, out.content[0]!.text);
      assert.ok(out.content[0]!.text.length <= 40_000, `reply is ${out.content[0]!.text.length} chars`);
      const page = JSON.parse(out.content[0]!.text) as Found;
      assert.equal(page.totalMatches, 2000);
      assert.ok(page.matches.every((m) => (JSON.parse(m.text) as { kind: string }).kind === 'a'));
      seen += page.matches.length;
      cursor = seen < 300 ? page.nextCursor : null;
    } while (cursor);
    assert.ok(seen >= 300);
    const bad = await call({ artifactId: pub.blobSha256, text: 'a', pattern: 'b' });
    assert.equal(bad.isError, true);
    assert.equal((JSON.parse(bad.content[0]!.text) as { status: number }).status, 400);
  });
});

test('a 16 MB artifact is searched whole, in bounded WASM calls', async (t) => {
  await withBucket(async (bucket) => {
    const row = (i: number) => `{"id":${i},"name":"item ${i}","note":"the quick brown fox jumps over the lazy dog","price":${i % 900}}`;
    const rows: string[] = [];
    for (let n = 0, i = 0; n < 15.9 * 1024 * 1024; i++) {
      rows.push(row(i));
      n += rows[i]!.length + 1;
    }
    for (const [shape, doc] of [
      ['ndjson', rows.join('\n')],
      ['one line', `[${rows.join(',')}]`],
    ] as const) {
      const { blobSha256 } = await writeArtifactToR2({ bucket, rawBytes: enc.encode(doc) });
      const load = performance.now();
      await readArtifactPage({ bucket, blobSha256, limit: 1 });
      const loadMs = performance.now() - load;
      for (const [args, want] of [
        [{ text: 'PRICE":899' }, 187],
        [{ pattern: '"price":89[89]\\b' }, 374],
        [{ pattern: '(?i)\\w+ dog.{0,20}:(898|899)\\}' }, 374],
        [{ filter: 'price=899' }, 187],
      ] as const) {
        const label = `${shape} ${JSON.stringify(args)}`;
        const seen = new Set<number>();
        let cursor: string | null = null;
        let pages = 0;
        let last: Found;
        do {
          countWasmCallsForTests(true);
          const started = performance.now();
          last = await search(bucket, blobSha256, { ...args, limit: 100, ...(cursor ? { cursor } : {}) });
          const ms = performance.now() - started;
          const calls = countWasmCallsForTests(false).get('artifact_search_feed') ?? 0;
          if (++pages === 1) {
            t.diagnostic(`${label}: ${ms.toFixed(0)} ms (${loadMs.toFixed(0)} ms of it loading), ${calls} calls, complete ${last.totalMatchesComplete}`);
          }
          assert.ok(calls <= Math.ceil(doc.length / (512 * 1024)), label);
          assert.ok(last.matches.every((m) => m.text.length < 1000), label);
          for (const m of last.matches) seen.add(m.offset);
          cursor = last.nextCursor;
        } while (cursor && pages < 20);
        assert.equal(seen.size, want, label);
        assert.equal(last.totalMatches, want, label);
        assert.equal(last.totalMatchesComplete, true, label);
      }
    }
  });
});

test('searchArtifact refuses empty or missing artifactId with 400 and isValidSha256Hex handles >4 MiB strings safely', async () => {
  assert.equal(isValidSha256Hex('a'.repeat(5 << 20)), false);
  await withBucket(async (bucket) => {
    const empty = await searchArtifact({ bucket, blobSha256: '', args: { text: 'hello' } });
    assert.equal(empty.ok, false);
    if (!empty.ok) {
      assert.equal(empty.status, 400);
      assert.equal(empty.error, 'invalid_artifact_id');
    }
    const undef = await searchArtifact({ bucket, blobSha256: undefined as unknown as string, args: { text: 'hello' } });
    assert.equal(undef.ok, false);
    if (!undef.ok) {
      assert.equal(undef.status, 400);
      assert.equal(undef.error, 'invalid_artifact_id');
    }
  });
});
