/**
 * `PUT /agent/artifacts/<sha256>`: a node stores a body it fetched, gzipped, under the hash of the gzip bytes. A picture
 * for a search result is unpacked on the way and kept as it came, under the hash of its own bytes.
 */
import {
  type ArtifactSetPartKind,
  type ArtifactSetSummary,
  checkArtifactSetIndex,
  r2SetPartKey,
} from './artifact-set';
import { rememberDecodedArtifact, resetDecodedArtifactsForTests } from './artifact-hydrate';
import { bytesToBase64, gunzip, readCapped, sha256Hex, TooLarge } from './bytes';
import { SizeCappedCache } from './size-capped-cache';
import {
  type ArtifactRetention,
  r2ArtifactKey,
  r2PhotoKey,
} from './storage';
import { callCoreWasm } from './wasm-bridge';

/** When each object was last stored, scoped per R2Bucket. */
let recentUploadsByBucket = new WeakMap<object, SizeCappedCache<number>>();

function recentUploadsFor(bucket: R2Bucket): SizeCappedCache<number> {
  let cache = recentUploadsByBucket.get(bucket);
  if (!cache) {
    cache = new SizeCappedCache<number>(1_024);
    recentUploadsByBucket.set(bucket, cache);
  }
  return cache;
}

export function resetRecentArtifactUploadsForTests(): void {
  recentUploadsByBucket = new WeakMap();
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
) => Promise<{ ok: true; setUserId?: string; photo?: { userId?: string } } | Refusal>;

type Refusal = { ok: false; status: number; error: string };
const refused = (status: number, error: string): Refusal => ({ ok: false, status, error });

/** What the node says it uploads, as Go read it (`internal/uploadclaim`). */
interface UploadClaim extends UploadJob {
  contentSha256: string;
  storedBytes: number;
  contentBytes: number;
  setPart?: ArtifactSetPartKind;
  setContent?: string;
  /** How old a stored copy of the same bytes may be, before they are written again. */
  rewriteAfterMs: Record<ArtifactRetention, number>;
}

const CLAIM_HEADERS = [
  'content-encoding', 'content-length', 'x-content-sha256', 'x-content-bytes', 'x-artifact-retention', 'x-artifact-kind',
  'x-job-id', 'x-job-nonce', 'x-request-id',
];

function readClaim(blobSha256: string, headers: Headers): { claim: UploadClaim; refusal: Omit<Refusal, 'ok'> | null } {
  return callCoreWasm('upload_claim', {
    blobSha256,
    headers: Object.fromEntries(CLAIM_HEADERS.map((name) => [name, headers.get(name) ?? ''])),
  });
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

/** Looks for a copy that makes storing the same bytes again unnecessary. Go owns the retention/age policy (`internal/uploadclaim`). */
async function findCopy(
  bucket: R2Bucket,
  row: ArtifactRow | undefined,
  blobSha256: string,
  { retention, rewriteAfterMs }: UploadClaim,
  now: number,
): Promise<{ fresh?: StoredCopy; overwrite: boolean }> {
  const input = {
    hasRow: row !== null,
    rowRetention: row?.retention ?? '',
    rowLastSeenAt: row?.last_seen_at ?? null,
    blobSha256,
    retention,
    rewriteAfterMs,
    now,
  };
  const plan = callCoreWasm<{ lookup: boolean; copyRetention?: ArtifactRetention; key?: string; fresh: boolean; overwrite: boolean }>(
    'upload_copy_plan',
    input,
  );
  if (!plan.lookup || !plan.key || !plan.copyRetention) return { overwrite: plan.overwrite };
  const uploadedAt = (await headQuietly(bucket, plan.key))?.uploaded.getTime();
  if (uploadedAt === undefined) return { overwrite: false };
  const judged = callCoreWasm<{ fresh: boolean; overwrite: boolean }>('upload_copy_plan', { ...input, uploadedAt });
  if (judged.fresh) return { fresh: { key: plan.key, retention: plan.copyRetention, uploadedAt }, overwrite: false };
  return { overwrite: judged.overwrite };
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
  const { claim, refusal } = readClaim(blobSha256, request.headers);
  if (refusal) return refuse({ ok: false, ...refusal });
  if (!request.body) return refuse(refused(400, 'empty_body'));
  const { setPart, contentSha256, contentBytes, storedBytes, retention, jobId, jobNonce, requestId } = claim;
  const job: UploadJob = { jobId, jobNonce, requestId, retention };

  // The job is checked before the body is read, so that an upload without one costs nothing.
  const allowed = await authorizeJobUpload({ ...job, siteId, storedBytes, contentBytes, ...(setPart ? { setPart } : {}) });
  if (!allowed.ok) return refuse(allowed);
  times.done('authz');

  const confirm = (part: ArtifactSetPartAuthorization = {}) =>
    authorizeJobUpload({ ...job, siteId, blobSha256, confirmOnly: true, storedBytes: 0, contentBytes: 0, ...part });

  if (allowed.photo && !setPart) {
    const res = await storePhoto({ bucket, body: request.body, claim, userId: allowed.photo.userId, confirm });
    times.done('photo');
    return times.addTo(res);
  }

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

  if (setPart) {
    const res = await storeSetPart({ bucket, kind: setPart, blobSha256, claim, gzip, content, userId: allowed.setUserId, confirm, now });
    times.done('r2');
    return times.addTo(res);
  }

  const uploads = recentUploadsFor(bucket);
  const key = r2ArtifactKey(retention, blobSha256);
  // Confirm with the job DO only after R2 dedupe/put succeeds, and always honor its refusal so failed puts never record state.
  const finishStored = async (copy: StoredCopy, step: string, isNew = false): Promise<Response> => {
    times.done(step);
    const confirmed = await confirm();
    times.done('confirm');
    if (!confirmed.ok) return refuse(confirmed);
    if (copy.uploadedAt !== undefined) uploads.set(copy.key, copy.uploadedAt);
    rememberDecodedArtifact(bucket, { retention: copy.retention, blobSha256, contentSha256, bytes: content }, now);
    return times.addTo(Response.json({ ok: true, stored: isNew, deduplicated: !isNew, key: copy.key }));
  };

  const uploadedAt = uploads.get(key);
  if (uploadedAt !== undefined && now - uploadedAt < claim.rewriteAfterMs[retention]) return finishStored({ key, retention, uploadedAt }, 'cache');
  const row = await rowLookup;
  if (metaDb) times.done('meta');
  const copy = await findCopy(bucket, row, blobSha256, claim, now);
  if (copy.fresh) return finishStored(copy.fresh, 'r2head');

  try {
    const put = await bucket.put(key, gzip, {
      sha256: blobSha256,
      ...(copy.overwrite ? {} : { onlyIf: new Headers({ 'if-none-match': '*' }) }),
      httpMetadata: { contentType: 'application/gzip' },
      customMetadata: { contentSha256, contentBytes: String(contentBytes), retention },
    });
    // Null: the object was there after all, of unknown age.
    return finishStored({ key, retention, ...(put ? { uploadedAt: now } : {}) }, 'r2', put !== null);
  } catch (e) {
    const putErr = callCoreWasm<{ checksumMismatch: boolean; status: number; code: string; message: string }>('upload_put_error', {
      message: (e instanceof Error ? e.message : String(e)).slice(0, 1024),
    });
    if (putErr.checksumMismatch) return Response.json({ error: putErr.code, message: putErr.message }, { status: putErr.status });
    // Two nodes may write the same object at once. If one of them managed, both are done.
    const other = await headQuietly(bucket, key);
    if (other) return finishStored({ key, retention, uploadedAt: other.uploaded.getTime() }, 'r2head');
    return Response.json({ error: putErr.code, message: putErr.message }, { status: putErr.status });
  }
}

/** What Go says about the start of a picture (`websearch.InspectPhotoResponse`), and how much of one to look at. */
interface PhotoInfo {
  valid: boolean;
  mimeType?: string;
  format?: string;
  width: number;
  height: number;
  more?: boolean;
}

/** Go's limits for pictures (`internal/websearch`), and the prefix of their names in the bucket. */
interface PhotoLimits {
  maxBytes: number;
  sniffBytes: number;
  sniffMaxBytes: number;
  prefix: string;
}

let cachedPhotoLimits: PhotoLimits | undefined;

export function photoLimits(): PhotoLimits {
  cachedPhotoLimits ??= callCoreWasm<PhotoLimits>('photo_inspect', { mode: 'limits' });
  return cachedPhotoLimits;
}

/**
 * Stores a picture as the site sent it. Only its start is held in memory, to see that it is an image before anything
 * is written; the rest goes from the node's request to the bucket as it arrives. The bucket checks the bytes against
 * the hash the node declared and refuses the object otherwise, so the gzip wrapping needs no hash check of its own.
 */
async function storePhoto(p: {
  bucket: R2Bucket;
  body: ReadableStream<Uint8Array>;
  claim: UploadClaim;
  userId: string | undefined;
  confirm: () => ReturnType<AuthorizeArtifactUpload>;
}): Promise<Response> {
  const { bucket } = p;
  const { contentSha256, contentBytes } = p.claim;
  const limits = photoLimits();
  const reader = gunzip(p.body).getReader();
  const refuse = async (status: number, error: string): Promise<Response> => {
    await reader.cancel().catch(() => undefined);
    return Response.json({ error }, { status });
  };
  if (contentBytes <= 0 || contentBytes > limits.maxBytes) return refuse(413, 'content_bytes_exceeds_limit');
  const key = r2PhotoKey(contentSha256, p.userId);
  const confirmed = async (deduplicated: boolean): Promise<Response> => {
    // As for any artifact: the job hears of the object only once the bucket holds it.
    const answer = await p.confirm();
    if (!answer.ok) return Response.json({ error: answer.error }, { status: answer.status });
    return Response.json({ ok: true, stored: !deduplicated, deduplicated, key });
  };
  // The same picture, from another address or an earlier search: it was checked when it was stored.
  if ((await bucket.head(key)) !== null) {
    await reader.cancel().catch(() => undefined);
    return confirmed(true);
  }

  const head = new Uint8Array(Math.min(contentBytes, limits.sniffMaxBytes));
  let have = 0;
  /** What the last chunk held beyond `head`. */
  let beyond: Uint8Array | undefined;
  let ended = false;
  let info: PhotoInfo = { valid: false, width: 0, height: 0 };
  try {
    for (let want = Math.min(head.length, limits.sniffBytes); ; want = Math.min(head.length, want * 2)) {
      while (have < want && !ended) {
        const { done, value } = await reader.read();
        if (done) {
          ended = true;
        } else {
          const fits = value.subarray(0, head.length - have);
          head.set(fits, have);
          have += fits.byteLength;
          if (fits.byteLength < value.byteLength) beyond = value.subarray(fits.byteLength);
        }
      }
      info = callCoreWasm<PhotoInfo>('photo_inspect', { mode: 'bytes', headBase64: bytesToBase64(head.subarray(0, have)) });
      // A JPEG's size can lie behind more metadata than was read, so more of it is read: up to `sniffMaxBytes`.
      if (info.valid || !info.more || ended || have >= head.length) break;
    }
  } catch {
    return refuse(400, 'corrupt_gzip');
  }
  if (!info.valid || !info.mimeType) return refuse(422, 'not_image');

  let sent = have + (beyond?.byteLength ?? 0);
  let problem = sent > contentBytes ? 'content_bytes_mismatch' : '';
  const rest = new ReadableStream<Uint8Array>({
    start(controller) {
      if (problem) return controller.error(new Error(problem));
      controller.enqueue(head.subarray(0, have));
      if (beyond) controller.enqueue(beyond);
      if (!ended) return;
      if (sent !== contentBytes) return controller.error(new Error((problem = 'content_bytes_mismatch')));
      controller.close();
    },
    async pull(controller) {
      try {
        const { done, value } = await reader.read();
        if (!done) sent += value.byteLength;
        if (done ? sent !== contentBytes : sent > contentBytes) throw new Error((problem = 'content_bytes_mismatch'));
        if (done) return controller.close();
        controller.enqueue(value);
      } catch (err) {
        problem ||= 'corrupt_gzip';
        await reader.cancel().catch(() => undefined);
        controller.error(err);
      }
    },
    cancel: (reason) => reader.cancel(reason),
  });
  // R2 takes a stream only when its length is known. Outside workerd (unit tests) there is no such stream.
  const sized = typeof FixedLengthStream === 'function' ? new FixedLengthStream(contentBytes) : undefined;
  const piped = sized ? rest.pipeTo(sized.writable).catch(() => undefined) : undefined;
  try {
    await bucket.put(key, sized ? sized.readable : rest, {
      sha256: contentSha256,
      httpMetadata: { contentType: info.mimeType },
      customMetadata: { format: info.format ?? '', width: String(info.width), height: String(info.height) },
    });
    await piped;
  } catch (e) {
    if (problem) return refuse(400, problem);
    const putErr = callCoreWasm<{ checksumMismatch: boolean; status: number; code: string; message: string }>('upload_put_error', {
      message: (e instanceof Error ? e.message : String(e)).slice(0, 1024),
    });
    await reader.cancel().catch(() => undefined);
    return Response.json({ error: putErr.checksumMismatch ? 'content_sha256_mismatch' : putErr.code, message: putErr.message }, { status: putErr.status });
  }
  return confirmed(false);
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
  const { contentSha256, retention, rewriteAfterMs, setContent } = p.claim;
  let part: ArtifactSetPartAuthorization = setContent ? { setContent } : {};
  if (kind === 'set-index') {
    const index = checkArtifactSetIndex(new TextDecoder().decode(content), blobSha256, retention);
    if (!index.ok) return Response.json({ error: index.error, message: index.message }, { status: index.status });
    part = { setIndex: { summary: index.summary, blocks: index.blockTuples } };
  }
  const uploads = recentUploadsFor(bucket);
  const key = r2SetPartKey(kind, retention, blobSha256, p.userId);
  // Its own entry: for an ordinary artifact the time is when it was last seen, not when it was last written.
  const writtenKey = `set-part:${key}`;
  const writtenAt = uploads.get(writtenKey);
  const fresh = writtenAt !== undefined && now - writtenAt < rewriteAfterMs[retention];
  if (!fresh) {
    try {
      await bucket.put(key, p.gzip, {
        sha256: blobSha256,
        httpMetadata: { contentType: 'application/gzip' },
        customMetadata: { contentSha256, contentBytes: String(content.byteLength), retention },
      });
    } catch {
      return Response.json({ error: 'r2_put_failed' }, { status: 503 });
    }
    uploads.set(writtenKey, now);
  }
  // Confirm with the job DO only after R2 holds the object, so a failed put never registers missing blocks/sets.
  const confirmed = await p.confirm({ setPart: kind, ...part });
  if (!confirmed.ok) return Response.json({ error: confirmed.error }, { status: confirmed.status });
  return Response.json({ ok: true, stored: !fresh, deduplicated: fresh });
}
