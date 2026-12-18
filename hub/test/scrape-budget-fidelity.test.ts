import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { hydrateReplyBodiesFromR2, INLINE_HYDRATION_BUDGET_BYTES } from '../src/artifact-hydrate';
import { readArtifactPage } from '../src/artifact-read';
import { fitOneCall } from '../src/markdown-checks';
import { sha256Hex } from '../src/bytes';
import { r2DerivedKey, SCRAPE_PIPELINE_VERSION, writeArtifactToR2 } from '../src/storage';
import { MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import { NodeFsR2Bucket } from './stubs/cf-storage-mocks';

function tempBucket(dirs: string[]): NodeFsR2Bucket {
  const dir = mkdtempSync(join(tmpdir(), 'ef-budget-fidelity-'));
  dirs.push(dir);
  return new NodeFsR2Bucket(dir);
}

test('a text over the limit is cut near the limit, at a line break or between characters', () => {
  // The only line break is at the start, so the cut must not move back to it.
  const oneLine = fitOneCall(`# Data\n${'{"k":"v","n":1},'.repeat(400_000)}`);
  assert.equal(oneLine.length, MAX_WASM_INPUT_BYTES - 16_384);

  const wide = fitOneCall(`# Données\n${'é😀'.repeat(1_200_000)}`);
  const bytes = new TextEncoder().encode(wide).byteLength;
  assert.ok(bytes <= MAX_WASM_INPUT_BYTES - 16_384 && bytes > MAX_WASM_INPUT_BYTES - 16_400, `${bytes} bytes`);
  assert.equal(wide.isWellFormed(), true, 'no half of an emoji at the end');

  assert.ok(fitOneCall('line of prose\n'.repeat(400_000)).endsWith('line of prose'));
  const fits = 'line of prose\n'.repeat(200_000);
  assert.equal(fitOneCall(fits), fits);
});

test('stored Markdown over 4 MB says that only its start can be read', async (t) => {
  const dirs: string[] = [];
  t.after(() => dirs.forEach((d) => rmSync(d, { recursive: true, force: true })));
  const bucket = tempBucket(dirs) as unknown as R2Bucket;
  const read = async (markdown: string) => {
    const sha = await sha256Hex(markdown);
    await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', sha), markdown);
    const out = await readArtifactPage({ bucket, blobSha256: `md:${sha}`, limit: 100 });
    assert.ok(out.ok);
    return out.page;
  };
  const long = await read('line of prose\n'.repeat(400_000));
  assert.equal(long.sourceTruncated, true);
  assert.ok(long.totalChars > 4_000_000 && long.totalChars < 5_600_000);
  assert.equal('sourceTruncated' in (await read('line of prose\n'.repeat(1_000))), false);
});

test('rawBase64 reads files over 4 MiB up to the inline limit', async (t) => {
  const dirs: string[] = [];
  t.after(() => {
    for (const d of dirs) rmSync(d, { recursive: true, force: true });
  });
  const bucket = tempBucket(dirs) as unknown as R2Bucket;

  // Store a 6 MiB payload and a 15 MiB payload in R2.
  const sixMibBytes = new Uint8Array(6 * 1024 * 1024);
  sixMibBytes.fill(0x41);
  const sixArt = await writeArtifactToR2({ bucket, rawBytes: sixMibBytes, retention: 'transient' });

  const fifteenMibBytes = new Uint8Array(15 * 1024 * 1024);
  fifteenMibBytes.fill(0x42);
  const fifteenArt = await writeArtifactToR2({ bucket, rawBytes: fifteenMibBytes, retention: 'transient' });

  const mixedReply = JSON.stringify({
    results: [
      {
        id: 'bin-1',
        kind: 'binary',
        url: 'https://files.example.com/6mb.pdf',
        status: 200,
        outcome: 'ok',
        bodyOmitted: true,
        artifact: { blobSha256: sixArt.blobSha256, contentSha256: sixArt.contentSha256, contentBytes: sixMibBytes.byteLength, retention: 'transient' },
      },
      {
        id: 'b64-2',
        kind: 'scrape',
        url: 'https://files.example.com/6mb.html',
        status: 200,
        outcome: 'ok',
        bodyOmitted: true,
        artifact: { blobSha256: sixArt.blobSha256, contentSha256: sixArt.contentSha256, contentBytes: sixMibBytes.byteLength, retention: 'transient' },
      },
      {
        id: 'normal-3',
        kind: 'scrape',
        url: 'https://files.example.com/normal-6mb.html',
        status: 200,
        outcome: 'ok',
        artifact: { blobSha256: sixArt.blobSha256, contentSha256: sixArt.contentSha256, contentBytes: sixMibBytes.byteLength, retention: 'transient' },
      },
      {
        id: 'too-big-4',
        kind: 'binary',
        url: 'https://files.example.com/15mb.pdf',
        status: 200,
        outcome: 'ok',
        artifact: { blobSha256: fifteenArt.blobSha256, contentSha256: fifteenArt.contentSha256, contentBytes: fifteenMibBytes.byteLength, retention: 'transient' },
      },
    ],
  });

  const hydratedStr = await hydrateReplyBodiesFromR2(
    mixedReply,
    bucket,
    INLINE_HYDRATION_BUDGET_BYTES,
    MAX_WASM_INPUT_BYTES,
    new Set(['b64-2']),
  );
  const hydrated = JSON.parse(hydratedStr) as { results: Array<Record<string, unknown>> };
  assert.equal(typeof hydrated.results[0]!.body, 'string', 'kind=binary 6 MiB must hydrate');
  assert.equal(hydrated.results[0]!.bodyOmitted, undefined);
  assert.equal(typeof hydrated.results[1]!.body, 'string', 'allowAbovePerItemCapIds 6 MiB must hydrate');
  assert.equal(hydrated.results[1]!.bodyOmitted, undefined);
  assert.equal(hydrated.results[2]!.body, undefined, 'normal 6 MiB scrape must still be omitted');
  assert.equal(hydrated.results[2]!.bodyOmitted, true);
  assert.equal(hydrated.results[3]!.body, undefined, '15 MiB binary (~20 MiB base64) must omit under 18 MiB wire budget');
  assert.equal(hydrated.results[3]!.bodyOmitted, true);
});

