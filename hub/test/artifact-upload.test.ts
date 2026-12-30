// What happens when nodes upload the same bytes again: a fresh copy is left alone, and one that would expire soon is renewed.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import { hydrateReplyBodiesFromR2, storeReplyBodies } from '../src/artifact-hydrate';
import { handleAgentArtifactUpload, resetRecentArtifactUploadsForTests } from '../src/artifact-upload';
import { type ArtifactRetention, r2ArtifactKey } from '../src/storage';
import { createSqliteD1Tracker } from './helpers/d1-sqlite';

/** How long the bucket keeps an object (the lifecycle rules of R2). */
const TRANSIENT_RETENTION_MS = 24 * 60 * 60_000;
const STORED_RETENTION_MS = 30 * 24 * 60 * 60_000;

const sha256 = (data: Uint8Array) => createHash('sha256').update(data).digest('hex');
const content = new TextEncoder().encode('<p>The same page as before</p>');
const gzip = gzipSync(content);
const blobSha256 = sha256(gzip);

/** A bucket on a clock: each object remembers when it was written, and `if-none-match: *` is honoured. */
function hub(withMeta = false) {
  resetRecentArtifactUploadsForTests();
  const clock = { now: 1_700_000_000_000 };
  const objects = new Map<string, { bytes: Uint8Array; uploaded: Date }>();
  const bucket = {
    list: async ({ prefix }: { prefix: string }) => ({
      objects: [...objects].filter(([key]) => key.startsWith(prefix)).map(([key, o]) => ({ key, uploaded: o.uploaded })),
    }),
    get: async (key: string) => {
      const found = objects.get(key);
      return found ? { body: new Blob([found.bytes as BlobPart]).stream() } : null;
    },
    put: async (key: string, bytes: Uint8Array, options: R2PutOptions) => {
      if (options.onlyIf && objects.has(key)) return null;
      objects.set(key, { bytes, uploaded: new Date(clock.now) });
      return {};
    },
  } as unknown as R2Bucket;
  const sqlite = new DatabaseSync(':memory:');
  sqlite.exec('CREATE TABLE artifacts (blob_sha256 TEXT PRIMARY KEY, retention TEXT, last_seen_at INTEGER)');
  const record = (retention: ArtifactRetention) =>
    sqlite.prepare('INSERT OR REPLACE INTO artifacts VALUES (?, ?, ?)').run(blobSha256, retention, clock.now);
  const metaDb = withMeta ? (createSqliteD1Tracker(sqlite).db as unknown as D1Database) : undefined;

  const upload = async (retention: ArtifactRetention) => {
    const res = await handleAgentArtifactUpload({
      request: new Request(`https://hub.example.com/agent/artifacts/${blobSha256}`, {
        method: 'PUT',
        headers: {
          'content-length': String(gzip.byteLength), 'x-content-sha256': sha256(content), 'x-content-bytes': String(content.byteLength),
          'x-artifact-retention': retention, 'x-job-id': 'j', 'x-job-nonce': 'n', 'x-request-id': 'r',
        },
        body: new Uint8Array(gzip),
      }),
      blobSha256, siteId: 's', bucket, now: clock.now, ...(metaDb ? { metaDb } : {}),
      authorizeJobUpload: async () => ({ ok: true }),
    });
    assert.equal(res.status, 200);
    return (await res.json()) as { stored: boolean; key: string };
  };
  return { bucket, clock, objects, record, upload };
}

test('an object is renewed once half its lifetime has passed', async () => {
  for (const withMeta of [false, true]) {
    for (const [retention, lifetime] of [['transient', TRANSIENT_RETENTION_MS], ['stored', STORED_RETENTION_MS]] as const) {
      for (const isolateRestarts of [false, true]) {
        const { clock, record, upload } = hub(withMeta);
        assert.equal((await upload(retention)).stored, true);
        record(retention);
        clock.now += lifetime / 2 - 1;
        if (isolateRestarts) resetRecentArtifactUploadsForTests();
        assert.equal((await upload(retention)).stored, false, `${retention} is fresh`);
        clock.now += 1;
        if (isolateRestarts) resetRecentArtifactUploadsForTests();
        assert.equal((await upload(retention)).stored, true, `${retention} is renewed`);
      }
    }
  }
});

test('a stored copy serves a transient upload, and not the other way round', async () => {
  const { clock, objects, record, upload } = hub(true);
  await upload('stored');
  record('stored');
  resetRecentArtifactUploadsForTests();
  for (let n = 0; n < 2; n++) {
    assert.deepEqual(await upload('transient'), { ok: true, stored: false, deduplicated: true, key: r2ArtifactKey('stored', blobSha256) });
  }
  // A stored copy that will expire soon does not: the transient one is written next to it.
  clock.now += STORED_RETENTION_MS / 2;
  assert.equal((await upload('transient')).stored, true);

  objects.clear();
  resetRecentArtifactUploadsForTests();
  await upload('transient');
  record('transient');
  assert.equal((await upload('stored')).stored, true);
  assert.equal(objects.size, 2);
});

test('a reply without artifacts gets them, with their real size, and reads back', async () => {
  const { bucket, objects } = hub();
  const reply = { results: [{ id: '1', outcome: 'ok', body: 'Grüße' }, { id: '2', outcome: 'ok', body: '/wA=', bodyEncoding: 'base64' }, { id: '3', outcome: 'error', body: 'no' }] };
  const stored = JSON.parse(await storeReplyBodies(JSON.stringify(reply), bucket, { retention: 'transient' }));
  for (const r of stored.results.slice(0, 2)) {
    assert.equal(r.artifact.storedBytes, objects.get(r2ArtifactKey('transient', r.artifact.blobSha256))!.bytes.byteLength);
    delete r.body;
  }
  assert.equal(stored.results[2].artifact, undefined);
  const filled = JSON.parse(await hydrateReplyBodiesFromR2(JSON.stringify(stored), bucket));
  assert.deepEqual(filled.results.map((r: { body: string }) => r.body), ['Grüße', '/wA=', 'no']);
});

test('a member\'s bodies go to their own place, and can be left out of the reply', async () => {
  const { bucket, objects } = hub();
  const reply = JSON.stringify({ results: [{ id: '1', outcome: 'ok', body: 'mine' }] });
  const out = JSON.parse(await storeReplyBodies(reply, bucket, { retention: 'transient', tenant: { userId: 'gh_1', keepBodies: false } }));
  assert.equal(out.results[0].artifact.visibility, 'private');
  assert.equal(out.results[0].bodyOmitted, true);
  assert.equal(out.results[0].body, undefined);
  assert.deepEqual([...objects.keys()].map((key) => key.startsWith('private/gh_1/tmp/')), [true]);
});

test('ordinary upload checks confirm() result and skips confirm() on failed R2 put', async () => {
  const { bucket } = hub();
  const makeReq = () =>
    new Request(`https://hub.example.com/agent/artifacts/${blobSha256}`, {
      method: 'PUT',
      headers: {
        'content-length': String(gzip.byteLength), 'x-content-sha256': sha256(content), 'x-content-bytes': String(content.byteLength),
        'x-artifact-retention': 'transient', 'x-job-id': 'j', 'x-job-nonce': 'n', 'x-request-id': 'r',
      },
      body: new Uint8Array(gzip),
    });

  // Confirm failure after R2 put must return the refusal status, never 200.
  resetRecentArtifactUploadsForTests();
  const deniedConfirm = await handleAgentArtifactUpload({
    request: makeReq(), blobSha256, siteId: 's', bucket,
    authorizeJobUpload: async (a) => (a.confirmOnly ? { ok: false, status: 409, error: 'job_finished' } : { ok: true }),
  });
  assert.equal(deniedConfirm.status, 409);
  assert.equal(((await deniedConfirm.json()) as { error: string }).error, 'job_finished');

  // R2 put failure must never call confirm().
  resetRecentArtifactUploadsForTests();
  let confirmCalls = 0;
  const failingBucket = {
    list: async () => ({ objects: [] }),
    head: async () => null,
    put: async () => {
      throw new Error('r2 down');
    },
  } as unknown as R2Bucket;
  const failedPut = await handleAgentArtifactUpload({
    request: makeReq(), blobSha256, siteId: 's', bucket: failingBucket,
    authorizeJobUpload: async (a) => {
      if (a.confirmOnly) confirmCalls++;
      return { ok: true };
    },
  });
  assert.equal(failedPut.status, 409);
  assert.equal(((await failedPut.json()) as { error: string }).error, 'r2_upload_failed');
  assert.equal(confirmCalls, 0);
});
