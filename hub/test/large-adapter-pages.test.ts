// Pages of many megabytes, compressed data files and pages built to be slow. The time limits need the one-at-a-time pass.

import assert from 'node:assert/strict';
import test from 'node:test';

import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../src/adapter-policy';

test('MusicBrainz is asked one request at a time, a second apart, under its own name', () => {
  const mbPol = resolveAdapterPolicyForUrl('https://musicbrainz.org/ws/2/artist/5b11f4ce-a62d-471e-81fc-a69a8278c7da?fmt=json');
  assert.equal(mbPol.adapterId, 'musicbrainz-coverart');
  assert.equal(mbPol.userAgentProfile, 'musicbrainz');
  assert.equal(mbPol.maxConcurrent, 1);
  assert.ok((mbPol.minIntervalMs ?? 0) >= 1000);
  assert.equal(resolveUserAgentProfile('musicbrainz'), 'EdgeFetch (bot@edgefetch.dev; musicbrainz-client)');
});
