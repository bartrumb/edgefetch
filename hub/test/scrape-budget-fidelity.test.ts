import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

import { cutMarkdownToSanitizerBudget } from '../src/scrape-advanced';

import { hydrateReplyBodiesFromR2, INLINE_HYDRATION_BUDGET_BYTES } from '../src/artifact-hydrate';
import { writeArtifactToR2 } from '../src/storage';
import { MAX_WASM_INPUT_BYTES } from '../src/wasm-bridge';
import { NodeFsR2Bucket } from './stubs/cf-storage-mocks';

function tempBucket(dirs: string[]): NodeFsR2Bucket {
  const dir = mkdtempSync(join(tmpdir(), 'ef-budget-fidelity-'));
  dirs.push(dir);
  return new NodeFsR2Bucket(dir);
}

test('cutMarkdownToSanitizerBudget keeps long single-line documents instead of snapping back to an early line break', () => {
  // A short first line followed by multi-MiB minified content: the only `\n` is at offset 7.
  const minified = `# Data\n${'{"k":"v","n":1},'.repeat(400_000)}`;
  assert.ok(minified.length > MAX_WASM_INPUT_BYTES);
  const ascii = cutMarkdownToSanitizerBudget(minified);
  assert.equal(ascii.cut, true);
  assert.ok(ascii.text.length > 3 * 1024 * 1024, `ASCII cut kept only ${ascii.text.length} chars`);

  // Same with non-ASCII content (encodeInto path), including a surrogate pair at the boundary region.
  const wide = `# Données\n${'é😀'.repeat(1_200_000)}`;
  const cutWide = cutMarkdownToSanitizerBudget(wide);
  assert.equal(cutWide.cut, true);
  assert.ok(cutWide.text.length > 1024 * 1024, `non-ASCII cut kept only ${cutWide.text.length} chars`);
  const last = cutWide.text.charCodeAt(cutWide.text.length - 1);
  assert.equal(last >= 0xd800 && last <= 0xdbff, false, 'cut must not end on a lone high surrogate');
  assert.ok(new TextEncoder().encode(cutWide.text).byteLength <= MAX_WASM_INPUT_BYTES);

  // A nearby line break is still preferred.
  const lined = `${'line of prose\n'.repeat(400_000)}`;
  const cutLined = cutMarkdownToSanitizerBudget(lined);
  assert.equal(cutLined.text.endsWith('line of prose'), true);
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

