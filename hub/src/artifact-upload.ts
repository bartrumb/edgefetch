/** `PUT /agent/artifacts/<sha256>`: a node stores a body it fetched, gzipped, under the hash of the gzip bytes. */
import {
  type ArtifactSetPartKind,
  type ArtifactSetSummary,
  checkArtifactSetIndex,
  MAX_ARTIFACT_SET_BLOCK_BYTES,
  MAX_ARTIFACT_SET_INDEX_BYTES,
  r2SetPartKey,
} from './artifact-set';
import { rememberDecodedArtifact, resetDecodedArtifactsForTests } from './artifact-hydrate';
import { gunzip, readCapped, sha256Hex, TooLarge } from './bytes';
import { SizeCappedCache } from './size-capped-cache';
import {
  type ArtifactRetention,
  isValidRetention,
  isValidSha256Hex,
  MAX_ARTIFACT_CONTENT_BYTES,
  r2ArtifactKey,
  STORED_RETENTION_MS,
  TRANSIENT_RETENTION_MS,
} from './storage';

const MAX_STORED_BYTES = 18 << 20;
const UPLOAD_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;
/** How recently a set part must have been written for an upload of the same object to skip the write. */
const SET_PART_REWRITE_MS = 10 * 60_000;

/** When each object was last stored. */
const recentUploads = new SizeCappedCache<number>(1_024);

export function resetRecentArtifactUploadsForTests(): void {
  recentUploads.clear();
  resetDecodedArtifactsForTests();
}

/** What the hub says about a part of an artifact set when it authorizes or confirms the upload. */
export interface ArtifactSetPartAuthorization {
  setPart?: ArtifactSetPartKind;
  /** Confirmed block: `<contentSha256>:<bytes>`, recorded on the job under its blob hash. */
  setContent?: string;
  /** Confirmed index: the job must have recorded every `[blob, "<contentSha256>:<bytes>"]` it lists. */
  setIndex?: { summary: ArtifactSetSummary; blocks: Array<[string, string]> };
}

interface UploadJob {
  jobId: string;
  jobNonce: string;
  requestId: string;
  retention: ArtifactRetention;
}

type AuthorizeArtifactUpload = (
  params: UploadJob & {
    siteId: string;
    blobSha256?: string;
    confirmOnly?: boolean;
    storedBytes: number;
    contentBytes: number;
  } & ArtifactSetPartAuthorization,
) => Promise<{ ok: true; setUserId?: string } | Refusal>;

type Refusal = { ok: false; status: number; error: string };
const refused = (status: number, error: string): Refusal => ({ ok: false, status, error });

/** What the node says it uploads. */
interface UploadClaim {
  ok: true;
  contentSha256: string;
  storedBytes: number;
  contentBytes: number;
  setPart?: ArtifactSetPartKind;
  job: UploadJob;
}

function readClaim(headers: Headers): UploadClaim | Refusal {
  const header = (name: string): string => (headers.get(name) ?? '').trim();
  // The stored bytes are gzip themselves, not the encoding of this request.
  if (header('content-encoding')) return refused(400, 'unexpected_content_encoding');
  const contentSha256 = header('x-content-sha256');
  if (!isValidSha256Hex(contentSha256)) return refused(400, 'invalid_content_sha256');

  if (!/^\d+$/.test(header('content-length'))) return refused(411, 'missing_content_length');
  const storedBytes = Number(header('content-length'));
  if (storedBytes > MAX_STORED_BYTES) return refused(413, 'invalid_stored_bytes');
  if (storedBytes === 0) return refused(400, 'invalid_stored_bytes');
  if (!/^\d+$/.test(header('x-content-bytes'))) return refused(400, 'invalid_content_bytes');
  const contentBytes = Number(header('x-content-bytes'));
  if (contentBytes > MAX_ARTIFACT_CONTENT_BYTES) return refused(413, 'content_bytes_exceeds_limit');

  const retention = header('x-artifact-retention');
  if (!isValidRetention(retention)) return refused(400, 'invalid_retention');
  const kind = header('x-artifact-kind');
  if (kind && kind !== 'set-block' && kind !== 'set-index') return refused(400, 'invalid_artifact_kind');
  const setPart = kind ? (kind as ArtifactSetPartKind) : undefined;
  if (setPart && contentBytes > (setPart === 'set-index' ? MAX_ARTIFACT_SET_INDEX_BYTES : MAX_ARTIFACT_SET_BLOCK_BYTES)) {
    return refused(413, 'content_bytes_exceeds_limit');
  }

  const job: UploadJob = { jobId: header('x-job-id'), jobNonce: header('x-job-nonce'), requestId: header('x-request-id'), retention };
  if (![job.jobId, job.jobNonce, job.requestId].every((id) => UPLOAD_ID_RE.test(id))) return refused(400, 'bad_job_or_request_headers');
  return { ok: true, contentSha256, storedBytes, contentBytes, ...(setPart ? { setPart } : {}), job };
}

/** Reads the body into one buffer of the size the node declared. */
async function receive(body: ReadableStream<Uint8Array>, storedBytes: number): Promise<{ ok: true; gzip: Uint8Array } | Refusal> {
  const reader = body.getReader();
  const gzip = new Uint8Array(storedBytes);
  let received = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (received + value.byteLength > storedBytes) {
        await reader.cancel().catch(() => undefined);
        return refused(413, 'stored_bytes_mismatch');
      }
      gzip.set(value, received);
      received += value.byteLength;
    }
  } catch {
    await reader.cancel().catch(() => undefined);
    return refused(400, 'upload_stream_error');
  }
  return received === storedBytes ? { ok: true, gzip } : refused(400, 'content_length_mismatch');
}

/** Checks both hashes and the size against the bytes themselves, and returns the unpacked body. */
async function verify(gzip: Uint8Array, blobSha256: string, claim: UploadClaim): Promise<{ ok: true; content: Uint8Array } | Refusal> {
  if ((await sha256Hex(gzip)) !== blobSha256) return refused(400, 'blob_sha256_mismatch');
  let content: Uint8Array;
  try {
    content = await readCapped(gunzip(gzip), claim.contentBytes);
  } catch (err) {
    return refused(400, err instanceof TooLarge ? 'content_bytes_mismatch' : 'corrupt_gzip');
  }
  if (content.byteLength !== claim.contentBytes) return refused(400, 'content_bytes_mismatch');
  if ((await sha256Hex(content)) !== claim.contentSha256) return refused(400, 'content_sha256_mismatch');
  return { ok: true, content };
}

/**
 * Objects expire a fixed time after their upload, so one that is past half its lifetime is written again when a node
 * brings the same bytes.
 */
function isAging(uploadedAtMs: number, retention: ArtifactRetention, now: number): boolean {
  return now - uploadedAtMs >= (retention === 'stored' ? STORED_RETENTION_MS : TRANSIENT_RETENTION_MS) / 2;
}

/** `head` for an object that may well be missing. A failed `head` is an error in the Worker's traces, a `list` is not. */
async function headQuietly(bucket: R2Bucket, key: string): Promise<R2Object | null> {
  const listed = typeof bucket.list === 'function' ? await bucket.list({ prefix: key, limit: 4 }).catch(() => null) : null;
  if (Array.isArray(listed?.objects)) return listed.objects.find((o) => o.key === key) ?? null;
  return bucket.head(key).catch(() => null);
}

type ArtifactRow = { retention?: string | null; last_seen_at: number | null } | null;

/** The artifact's row in META. Undefined when the hub has no META, so nothing is known. */
async function findRow(metaDb: D1Database | undefined, blobSha256: string): Promise<ArtifactRow | undefined> {
  return metaDb
    ?.prepare('SELECT retention, last_seen_at FROM artifacts WHERE blob_sha256 = ? LIMIT 1')
    .bind(blobSha256)
    .first<NonNullable<ArtifactRow>>()
    .catch(() => null);
}

interface StoredCopy {
  key: string;
  retention: ArtifactRetention;
  uploadedAt?: number;
}

/** Looks for a copy that makes storing the same bytes again unnecessary. */
async function findCopy(
  bucket: R2Bucket,
  row: ArtifactRow | undefined,
  blobSha256: string,
  retention: ArtifactRetention,
  now: number,
): Promise<{ fresh?: StoredCopy; overwrite: boolean }> {
  if (row === null) return { overwrite: true }; // never seen, so there is nothing to look up
  // A stored copy outlives a transient one, so it serves both.
  const rowRetention = row?.retention === 'stored' ? 'stored' : retention;
  const rowServes = row?.retention === retention || rowRetention !== retention;
  const seenLately = rowServes && row?.last_seen_at && !isAging(row.last_seen_at, rowRetention, now);
  const copyRetention = seenLately ? rowRetention : retention;
  const key = r2ArtifactKey(copyRetention, blobSha256);
  const uploadedAt = (await headQuietly(bucket, key))?.uploaded.getTime();
  if (uploadedAt !== undefined && !isAging(uploadedAt, copyRetention, now)) {
    return { fresh: { key, retention: copyRetention, uploadedAt }, overwrite: false };
  }
  return { overwrite: uploadedAt !== undefined && copyRetention === retention };
}

/** Wall-clock time of each step, for the `Server-Timing` header, from which nodes record where upload time goes. */
class StepTimes {
  private readonly start = Date.now();
  private mark = this.start;
  private readonly steps: string[] = [];

  done(name: string): void {
    const now = Date.now();
    this.steps.push(`${name};dur=${now - this.mark}`);
    this.mark = now;
  }

  addTo(response: Response): Response {
    response.headers.set('server-timing', [...this.steps, `total;dur=${Date.now() - this.start}`].join(', '));
    return response;
  }
}

export async function handleAgentArtifactUpload(params: {
  request: Request;
  blobSha256: string;
  siteId: string;
  bucket?: R2Bucket;
  metaDb?: D1Database;
  authorizeJobUpload: AuthorizeArtifactUpload;
  now?: number;
}): Promise<Response> {
  const { request, blobSha256, siteId, bucket, metaDb, authorizeJobUpload, now = Date.now() } = params;
  const times = new StepTimes();
  const refuse = async ({ status, error }: Refusal): Promise<Response> => {
    if (!request.body?.locked) await request.body?.cancel().catch(() => undefined);
    return Response.json({ error }, { status });
  };

  if (!bucket) return refuse(refused(503, 'artifacts_not_configured'));
  if (!isValidSha256Hex(blobSha256)) return refuse(refused(400, 'invalid_blob_sha256'));
  const claim = readClaim(request.headers);
  if (!claim.ok) return refuse(claim);
  if (!request.body) return refuse(refused(400, 'empty_body'));
  const { job, setPart, contentSha256, contentBytes, storedBytes } = claim;
  const { retention } = job;

  // The job is checked before the body is read, so that an upload without one costs nothing.
  const allowed = await authorizeJobUpload({ ...job, siteId, storedBytes, contentBytes, ...(setPart ? { setPart } : {}) });
  if (!allowed.ok) return refuse(allowed);
  times.done('authz');

  // Needs only the hash, so it runs while the body arrives. It is not used before the node has shown it has the bytes:
  // otherwise a node could claim an artifact it knows only by name.
  const rowLookup = setPart ? undefined : findRow(metaDb, blobSha256);
  const received = await receive(request.body, storedBytes);
  if (!received.ok) return refuse(received);
  const { gzip } = received;
  times.done('read');
  const verified = await verify(gzip, blobSha256, claim);
  if (!verified.ok) return refuse(verified);
  const { content } = verified;
  times.done('verify');

  const confirm = (part: ArtifactSetPartAuthorization = {}) =>
    authorizeJobUpload({ ...job, siteId, blobSha256, confirmOnly: true, storedBytes: 0, contentBytes: 0, ...part });

  if (setPart) {
    const res = await storeSetPart({ bucket, kind: setPart, blobSha256, claim, gzip, content, userId: allowed.setUserId, confirm, now });
    times.done('r2');
    return times.addTo(res);
  }
  await confirm();
  times.done('confirm');

  const key = r2ArtifactKey(retention, blobSha256);
  const stored = (copy: StoredCopy, step: string, isNew = false): Response => {
    if (copy.uploadedAt !== undefined) recentUploads.set(key, copy.uploadedAt);
    rememberDecodedArtifact(bucket, { retention: copy.retention, blobSha256, contentSha256, bytes: content }, now);
    times.done(step);
    return times.addTo(Response.json({ ok: true, stored: isNew, deduplicated: !isNew, key: copy.key }));
  };

  const uploadedAt = recentUploads.get(key);
  if (uploadedAt !== undefined && !isAging(uploadedAt, retention, now)) return stored({ key, retention, uploadedAt }, 'cache');
  const row = await rowLookup;
  if (metaDb) times.done('meta');
  const copy = await findCopy(bucket, row, blobSha256, retention, now);
  if (copy.fresh) return stored(copy.fresh, 'r2head');

  try {
    const put = await bucket.put(key, gzip, {
      sha256: blobSha256,
      ...(copy.overwrite ? {} : { onlyIf: new Headers({ 'if-none-match': '*' }) }),
      httpMetadata: { contentType: 'application/gzip' },
      customMetadata: { contentSha256, contentBytes: String(contentBytes), retention },
    });
    // Null: the object was there after all, of unknown age.
    return stored({ key, retention, ...(put ? { uploadedAt: now } : {}) }, 'r2', put !== null);
  } catch (e) {
    const message = (e instanceof Error ? e.message : String(e)).slice(0, 180);
    if (/sha-?256|checksum|digest/i.test(message)) return Response.json({ error: 'blob_sha256_mismatch', message }, { status: 400 });
    // Two nodes may write the same object at once. If one of them managed, both are done.
    const other = await headQuietly(bucket, key);
    if (other) return stored({ key, retention, uploadedAt: other.uploaded.getTime() }, 'r2head');
    return Response.json({ error: 'r2_upload_failed', message }, { status: 409 });
  }
}

/**
 * Stores one verified part of an artifact set. Unlike ordinary artifacts, a part that already exists is written again
 * unless it is minutes old: the blocks and the index of a set must expire together.
 */
async function storeSetPart(p: {
  bucket: R2Bucket;
  kind: ArtifactSetPartKind;
  blobSha256: string;
  claim: UploadClaim;
  gzip: Uint8Array;
  content: Uint8Array;
  userId: string | undefined;
  confirm: (part: ArtifactSetPartAuthorization) => ReturnType<AuthorizeArtifactUpload>;
  now: number;
}): Promise<Response> {
  const { bucket, kind, blobSha256, content, now } = p;
  const { contentSha256, job: { retention } } = p.claim;
  let part: ArtifactSetPartAuthorization = { setContent: `${contentSha256}:${content.byteLength}` };
  if (kind === 'set-index') {
    const index = checkArtifactSetIndex(new TextDecoder().decode(content), blobSha256, retention);
    if (!index.ok) return Response.json({ error: index.error, message: index.message }, { status: index.status });
    part = { setIndex: { summary: index.summary, blocks: index.blocks.map((b) => [b.blob, `${b.content}:${b.bytes}`]) } };
  }
  // The job records a block before it can be listed, and accepts an index only when it recorded every block in it.
  const confirmed = await p.confirm({ setPart: kind, ...part });
  if (!confirmed.ok) return Response.json({ error: confirmed.error }, { status: confirmed.status });

  const key = r2SetPartKey(kind, retention, blobSha256, p.userId);
  // Its own entry: for an ordinary artifact the time is when it was last seen, not when it was last written.
  const writtenKey = `set-part:${key}`;
  const writtenAt = recentUploads.get(writtenKey);
  if (writtenAt !== undefined && now - writtenAt < SET_PART_REWRITE_MS) {
    return Response.json({ ok: true, stored: false, deduplicated: true });
  }
  try {
    await bucket.put(key, p.gzip, {
      sha256: blobSha256,
      httpMetadata: { contentType: 'application/gzip' },
      customMetadata: { contentSha256, contentBytes: String(content.byteLength), retention },
    });
  } catch {
    return Response.json({ error: 'r2_put_failed' }, { status: 503 });
  }
  recentUploads.set(writtenKey, now);
  return Response.json({ ok: true, stored: true, deduplicated: false });
}
