/**
 * The hub's copy of EasyPrivacy, the list of tracker hosts that nodes leave out when they render a page.
 *
 * The hub downloads the list (daily cron, the Durable Object's alarm, or /admin), keeps the last good copy in R2 and
 * sends it to the nodes, which never download it themselves. Go (`internal/trackerlist`) checks and reads it. A list
 * that fails a check changes nothing. The list is never part of this repository.
 */

import { bytesToBase64, gunzip, gzip, readCapped, sha256Hex } from './bytes';
import { MAX_WASM_INPUT_BYTES, callCoreWasm, callCoreWasmRaw } from './wasm-bridge';

export const EASYPRIVACY_SOURCE_URL = 'https://easylist.to/easylist/easyprivacy.txt';
export const EASYPRIVACY_LICENCE_URL = 'https://easylist.to/pages/licence.html';

const R2_TRACKER_META_KEY = 'system/tracker-list/meta.json';
const R2_TRACKER_ATTEMPT_KEY = 'system/tracker-list/attempt.json';
const R2_TRACKER_HOSTS_GZ_KEY = 'system/tracker-list/hosts.txt.gz';

export interface TrackerListMetadata {
  version: string;
  lastModified: string | null;
  etag: string | null;
  fetchedAt: number;
  hostCount: number;
  rawParsedHostCount: number;
  sha256: string;
  sourceUrl: string;
  licenseUrl: string;
}

export interface StoredTrackerList {
  meta: TrackerListMetadata;
  hostsGzipB64: string;
}

export interface TrackerListAdminStatus {
  enabled: boolean;
  version: string | null;
  lastModified: string | null;
  fetchedAt: number | null;
  hostCount: number;
  sha256: string | null;
  sourceUrl: string;
  licenseUrl: string;
}

interface AttemptRecord {
  lastAttemptAt: number;
}

export interface TrackerBucketLike {
  get(key: string): Promise<{
    arrayBuffer(): Promise<ArrayBuffer>;
    text(): Promise<string>;
  } | null>;
  put(key: string, value: Uint8Array | ArrayBuffer | string): Promise<unknown>;
}

const memoryCacheByBucket = new WeakMap<object, StoredTrackerList>();
const memoryAttemptByBucket = new WeakMap<object, number>();

export function isTrackerListDisabled(
  env?: { EDGEFETCH_TRACKER_LIST?: string },
  hubSettingValue?: string | null,
): boolean {
  const settings = [env?.EDGEFETCH_TRACKER_LIST, hubSettingValue].filter(Boolean);
  return settings.length > 0 && callCoreWasm<{ disabled: boolean }>('tracker_list_disabled', { settings }).disabled;
}

/** The messages that bring the list to a node. */
export function buildTrackerListWsFrames({ meta, hostsGzipB64 }: StoredTrackerList): string[] {
  const { version, sha256, hostCount, fetchedAt } = meta;
  return callCoreWasm<{ frames: string[] | null }>('tracker_list_frames', { version, sha256, hostCount, fetchedAt, hostsGzipB64 }).frames ?? [];
}

export async function loadStoredTrackerList(bucket?: TrackerBucketLike | null): Promise<StoredTrackerList | null> {
  if (!bucket) return null;
  const cached = memoryCacheByBucket.get(bucket);
  if (cached) return cached;

  try {
    const [metaObj, gzObj] = await Promise.all([
      bucket.get(R2_TRACKER_META_KEY),
      bucket.get(R2_TRACKER_HOSTS_GZ_KEY),
    ]);
    if (!metaObj || !gzObj) return null;
    const rawMeta = await metaObj.text();
    const gzBytes = new Uint8Array(await gzObj.arrayBuffer());
    const rawUtf8 = await readCapped(gunzip(gzBytes), 16 * 1024 * 1024);
    const actualSha = await sha256Hex(rawUtf8);
    const checked = callCoreWasmRaw<
      { ok: true; hostCount: number; meta?: TrackerListMetadata } | { ok: false; reason: string }
    >('validate_stored_tracker_list', { rawMeta, actualSha256: actualSha }, rawUtf8);
    if (!checked.ok || !checked.meta) {
      return null;
    }
    const loaded: StoredTrackerList = {
      meta: checked.meta,
      hostsGzipB64: bytesToBase64(gzBytes),
    };
    memoryCacheByBucket.set(bucket, loaded);
    return loaded;
  } catch {
    return null;
  }
}

async function readLastAttemptAt(bucket: TrackerBucketLike): Promise<number> {
  const mem = memoryAttemptByBucket.get(bucket);
  if (typeof mem === 'number' && mem > 0) return mem;
  try {
    const obj = await bucket.get(R2_TRACKER_ATTEMPT_KEY);
    if (!obj) return 0;
    const parsed = JSON.parse(await obj.text()) as Partial<AttemptRecord>;
    return typeof parsed.lastAttemptAt === 'number' && Number.isFinite(parsed.lastAttemptAt) ? parsed.lastAttemptAt : 0;
  } catch {
    return 0;
  }
}

async function writeLastAttemptAt(bucket: TrackerBucketLike, ts: number): Promise<void> {
  if (ts > 0) memoryAttemptByBucket.set(bucket, ts);
  else memoryAttemptByBucket.delete(bucket);
  await bucket.put(R2_TRACKER_ATTEMPT_KEY, JSON.stringify({ lastAttemptAt: ts })).catch(() => undefined);
}

async function readCappedBodyBytes(
  res: Response,
  maxBytes: number,
): Promise<{ ok: true; bytes: Uint8Array } | { ok: false; reason: string }> {
  const declared = Number(res.headers.get('content-length') ?? 0);
  if (declared > maxBytes) {
    await res.body?.cancel().catch(() => undefined);
    return { ok: false, reason: `content-length (${declared}) exceeds ${maxBytes} bytes` };
  }
  if (!res.body) return { ok: false, reason: 'empty response body' };
  try {
    return { ok: true, bytes: await readCapped(res.body, maxBytes) };
  } catch (err) {
    return { ok: false, reason: err instanceof Error ? err.message : String(err) };
  }
}

export interface RefreshTrackerListParams {
  bucket?: TrackerBucketLike | null;
  fetchFn: typeof fetch;
  env?: { EDGEFETCH_TRACKER_LIST?: string };
  hubSettingValue?: string | null;
  selfHost?: string;
  publicOrigin?: string;
  now?: number;
  fetchTimeoutMs?: number;
}

export interface RefreshTrackerListOutcome {
  ok: boolean;
  disabled?: boolean;
  rateLimited?: boolean;
  notModified?: boolean;
  updated: boolean;
  reason?: string;
  current: StoredTrackerList | null;
}

interface TrackerPollPlan {
  due: boolean;
  sourceUrl: string;
  licenseUrl: string;
  userAgent: string;
  defaultTimeoutMs: number;
}

/** What the download gave: the list, the news that it has not changed, or why there is none. */
type TrackerDownload =
  | { bytes: Uint8Array; etag: string | null; lastModified: string | null }
  | { notModified: true }
  | { reason: string };

/** Fetches the list. Go decides which redirects to follow and whether the answer can be the list. */
async function fetchFromEasyList(
  fetchFn: typeof fetch,
  sourceUrl: string,
  headers: Headers,
  hasCached: boolean,
  signal: AbortSignal,
): Promise<Response | { notModified: true } | string> {
  let asked = sourceUrl;
  for (let redirects = 0; ; redirects++) {
    const res = await fetchFn(asked, { method: 'GET', headers, redirect: 'manual', signal });
    const { next, notModified, problem } = callCoreWasm<{ next?: string; notModified?: boolean; problem?: string }>(
      'tracker_list_next',
      {
        asked,
        redirects,
        status: res.status,
        location: res.headers.get('location') ?? '',
        contentType: res.headers.get('content-type') ?? '',
        hasCached,
      },
    );
    if (notModified) {
      await res.body?.cancel().catch(() => undefined);
      return { notModified: true };
    }
    if (!next && !problem) return res;
    await res.body?.cancel().catch(() => undefined);
    if (problem) return problem;
    asked = next!;
  }
}

async function downloadTrackerList(
  params: RefreshTrackerListParams,
  plan: TrackerPollPlan,
  existing: StoredTrackerList | null,
): Promise<TrackerDownload> {
  const headers = new Headers({ 'user-agent': plan.userAgent, accept: 'text/plain' });
  if (existing?.meta.etag) headers.set('if-none-match', existing.meta.etag);
  if (existing?.meta.lastModified) headers.set('if-modified-since', existing.meta.lastModified);

  const abort = new AbortController();
  const timer = setTimeout(
    () => abort.abort(new Error('tracker_list_fetch_timeout')),
    params.fetchTimeoutMs ?? plan.defaultTimeoutMs,
  );
  try {
    const res = await fetchFromEasyList(params.fetchFn, plan.sourceUrl, headers, Boolean(existing), abort.signal);
    if (typeof res === 'string') return { reason: res };
    if ('notModified' in res) return res;

    const body = await readCappedBodyBytes(res, MAX_WASM_INPUT_BYTES);
    if (!body.ok) return { reason: body.reason };
    return {
      bytes: body.bytes,
      etag: res.headers.get('etag')?.trim() || null,
      lastModified: res.headers.get('last-modified')?.trim() || null,
    };
  } catch (err) {
    return { reason: err instanceof Error ? err.message : String(err) };
  } finally {
    clearTimeout(timer);
  }
}

type ParsedTrackerList =
  | { ok: true; version: string; lastModified: string; hostCount: number; parsedHostCount: number; hosts: string }
  | { ok: false; reason: string };

async function storeTrackerList(
  bucket: TrackerBucketLike,
  list: Extract<ParsedTrackerList, { ok: true }>,
  download: { etag: string | null; lastModified: string | null },
  fetchedAt: number,
  existing: StoredTrackerList | null,
): Promise<{ stored: StoredTrackerList; updated: boolean }> {
  const hosts = new TextEncoder().encode(list.hosts);
  const [gzBytes, sha256] = await Promise.all([gzip(hosts), sha256Hex(hosts)]);
  const { meta, updated } = callCoreWasm<{ meta: TrackerListMetadata; updated: boolean }>('tracker_list_finalize', {
    version: list.version,
    headerLastModified: download.lastModified ?? '',
    listLastModified: list.lastModified ?? '',
    etag: download.etag ?? '',
    sha256,
    fetchedAt,
    hostCount: list.hostCount,
    rawParsedHostCount: list.parsedHostCount,
    previousVersion: existing?.meta.version ?? '',
    previousSha256: existing?.meta.sha256 ?? '',
  });
  // Write hosts payload BEFORE meta pointer so concurrent readers never observe meta pointing at a missing/old gzip object.
  await bucket.put(R2_TRACKER_HOSTS_GZ_KEY, gzBytes);
  await bucket.put(R2_TRACKER_META_KEY, JSON.stringify(meta));
  const stored = { meta, hostsGzipB64: bytesToBase64(gzBytes) };
  memoryCacheByBucket.set(bucket, stored);
  return { stored, updated };
}

/** Downloads the list if it is due. A list that cannot be used leaves the last good one in place. */
export async function refreshHubTrackerList(params: RefreshTrackerListParams): Promise<RefreshTrackerListOutcome> {
  const { bucket } = params;
  const now = params.now ?? Date.now();
  if (isTrackerListDisabled(params.env, params.hubSettingValue)) {
    return { ok: true, disabled: true, updated: false, current: null };
  }
  if (!bucket) {
    return { ok: false, updated: false, reason: 'storage_bucket_unconfigured', current: null };
  }

  const existing = await loadStoredTrackerList(bucket);
  const lastAttempt = await readLastAttemptAt(bucket);
  const plan = callCoreWasm<TrackerPollPlan>('tracker_list_poll_plan', { lastAttemptAt: lastAttempt, nowMs: now });
  if (!plan.due) {
    return { ok: true, rateLimited: true, updated: false, current: existing };
  }
  // Written before the download, so that a failed one counts too.
  await writeLastAttemptAt(bucket, now);

  const reject = (reason: string): RefreshTrackerListOutcome => {
    console.warn(JSON.stringify({ event: 'tracker_list_rejected', reason }));
    return { ok: false, updated: false, reason, current: existing };
  };
  const download = await downloadTrackerList(params, plan, existing);
  if ('reason' in download) return reject(download.reason);
  if ('notModified' in download) return { ok: true, notModified: true, updated: false, current: existing };

  const list = callCoreWasmRaw<ParsedTrackerList>(
    'parse_tracker_list',
    {
      previousHostCount: existing?.meta.hostCount ?? 0,
      ownOrigins: [params.selfHost ?? '', params.publicOrigin ?? ''],
    },
    download.bytes,
  );
  if (!list.ok) return reject(list.reason);

  try {
    const { stored: current, updated } = await storeTrackerList(bucket, list, download, now, existing);
    return { ok: true, updated, notModified: false, current };
  } catch (err) {
    // R2 write failed: release the attempt lock so the next scheduled/admin refresh can retry without a 6-hour lockout.
    await writeLastAttemptAt(bucket, lastAttempt);
    return reject(err instanceof Error ? err.message : String(err));
  }
}

export async function getTrackerListAdminStatus(params: {
  bucket?: TrackerBucketLike | null;
  env?: { EDGEFETCH_TRACKER_LIST?: string };
  hubSettingValue?: string | null;
}): Promise<TrackerListAdminStatus> {
  const disabled = isTrackerListDisabled(params.env, params.hubSettingValue);
  const stored = disabled ? null : await loadStoredTrackerList(params.bucket);
  return {
    enabled: !disabled,
    version: stored?.meta.version ?? null,
    lastModified: stored?.meta.lastModified ?? null,
    fetchedAt: stored?.meta.fetchedAt ?? null,
    hostCount: stored?.meta.hostCount ?? 0,
    sha256: stored?.meta.sha256 ?? null,
    sourceUrl: EASYPRIVACY_SOURCE_URL,
    licenseUrl: EASYPRIVACY_LICENCE_URL,
  };
}
