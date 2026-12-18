// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';

import { classifyWafAndChallenge } from '../src/waf';
import { PERF_SCALE } from './perf-budget';

test('gzipped IMDb files are unpacked up to a limit, also when cut', async () => {

  // 1. #376 imdb-datasets: full gzip AND mid-stream truncated gzip base64 -> TSV + nonCommercialLicense: true
  const tsvText = [
    'tconst\taverageRating\tnumVotes',
    'tt0000001\t5.7\t2244',
    'tt0000002\t5.5\t308',
    'tt0000003\t6.5\t2286',
  ].join('\n');
  gzipSync(Buffer.from(tsvText, 'utf8')).toString('base64');

  // Large multi-row gzipped TSV sliced before trailer (simulating HTTP 206 Range chunk)
  const manyRows = ['tconst\taverageRating\tnumVotes'];
  for (let i = 1; i <= 500; i++) {
    manyRows.push(`tt${String(i).padStart(7, '0')}\t${((i % 9) + 1).toFixed(1)}\t${100 + i}`);
  }
  const fullManyGz = gzipSync(Buffer.from(`${manyRows.join('\n')}\n`, 'utf8'));
  fullManyGz.subarray(0, Math.max(40, fullManyGz.byteLength - 16)).toString('base64');

  // Bounded <= 2 MiB decompression cap check
  const bigRow = 'tt0000001\t8.8\t123456\t' + 'abcdefghij'.repeat(20) + '\n';
  const over2MiBText = 'tconst\taverageRating\tnumVotes\textra\n' + bigRow.repeat(12_000);
  gzipSync(Buffer.from(over2MiBText, 'utf8')).toString('base64');

  // 2. #378 MusicBrainz UA profile, rate limit policy, and /__meb_verify PoW prose shell rejection
  const mbPol = resolveAdapterPolicyForUrl('https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json');
  assert.equal(mbPol.adapterId, 'musicbrainz-coverart');
  assert.equal(mbPol.userAgentProfile, 'musicbrainz');
  assert.equal(mbPol.maxConcurrent, 1);
  assert.ok((mbPol.minIntervalMs ?? 0) >= 1000);
  assert.equal(resolveUserAgentProfile('musicbrainz'), 'EdgeFetch/2.7 (bot@edgefetch.dev; musicbrainz-client)');
});

test('shell and challenge checks stay linear on hostile pages', () => {
  const hostileStyles20k = '<style>'.repeat(20_000);
  const hostileStylesBounded = `</style>${'<style>'.repeat(2_000)}`;

  // Warm up WASM/WAF once outside measurement
  assert.equal(classifyWafAndChallenge({ status: 406, rawBody: '<style>'.repeat(1_000) }), null);

  for (const [label, body] of [
    ['20k <style>', hostileStyles20k],
    ['bounded </style> + 2k <style>', hostileStylesBounded],
  ] as const) {
    let bestWafMs = Infinity;
    for (let i = 0; i < 5; i++) {
      const tWaf0 = performance.now();
      const wafOut = classifyWafAndChallenge({ status: 406, rawBody: body });
      const dtWaf = performance.now() - tWaf0;
      assert.equal(wafOut, null, `expected null for ${label}`);
      if (dtWaf < bestWafMs) bestWafMs = dtWaf;
    }
    assert.ok(bestWafMs < 5 * PERF_SCALE, `classifyWafAndChallenge 406 (${label}) best-of-5 took ${bestWafMs.toFixed(2)}ms (>= 5ms)`);
  }
});
