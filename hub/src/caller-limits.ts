/** How much one user may have running at once, per Worker instance. */
import { getActiveCallerAuthContext } from './oauth';

export interface UserLimit {
  max: number;
  message: string;
  running: Map<string, number>;
}

const limitTo = (max: number, what: string): UserLimit => ({
  max,
  message: `Per-user concurrent ${what} limit (${max}) exceeded.`,
  running: new Map(),
});

export const SCRAPE_LIMIT = limitTo(16, 'scrape');
export const INTERACT_LIMIT = limitTo(4, 'interact');
export const MAP_LIMIT = limitTo(4, 'map');
const EXTRACT_LIMIT = limitTo(4, 'extract');
const EXTRACT_URL_LIMIT = limitTo(16, 'extract URL');

/** Takes `cost` places of a limit and returns what gives them back, or null when too few are free. */
export function takePlaces(limit: UserLimit, userId: string | undefined, cost = 1): (() => void) | null {
  const key = userId?.trim() || 'owner';
  const taken = limit.running.get(key) ?? 0;
  if (taken + cost > limit.max) return null;
  limit.running.set(key, taken + cost);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const left = (limit.running.get(key) ?? cost) - cost;
    if (left <= 0) limit.running.delete(key);
    else limit.running.set(key, left);
  };
}

/**
 * An extract counts once as a call and once for each page it reads. One with no usable list of pages takes nothing: the
 * node refuses it.
 */
export function takeExtractPlaces(userId: string | undefined, payload: { urls?: unknown }): (() => void) | null {
  const { urls } = payload;
  if (!Array.isArray(urls) || urls.length === 0 || urls.length > 20) return () => undefined;
  const named = new Set(urls.filter((u) => typeof u === 'string' && u.trim()).map((u: string) => u.trim()));
  const releaseCall = takePlaces(EXTRACT_LIMIT, userId);
  const releaseUrls = releaseCall && takePlaces(EXTRACT_URL_LIMIT, userId, named.size || urls.length);
  if (!releaseUrls) releaseCall?.();
  return releaseUrls && (() => {
    releaseUrls();
    releaseCall?.();
  });
}

export const EXTRACT_REFUSAL = `Per-user concurrent extract limit (${EXTRACT_LIMIT.max} requests / ${EXTRACT_URL_LIMIT.max} URLs) exceeded.`;

/** Runs work in the places it took. When there were none, the answer is a 429 and the work does not start. */
export async function inPlaces<T>(release: (() => void) | null, refusal: string, run: () => Promise<T>) {
  if (!release) return { status: 429, body: { ok: false, error: 'user_quota_exceeded', message: refusal } };
  try {
    return await run();
  } finally {
    release();
  }
}

/** Whether a job counts against the limits for members. */
export function isMember(userId: string): boolean {
  const role = getActiveCallerAuthContext()?.role;
  return role === 'member' || (userId !== 'owner' && role !== 'owner');
}

const memberJobRateWindows = new Map<string, { count: number; resetAt: number }>();
const MAX_MEMBER_JOBS_PER_MINUTE = 20;

function pruneMemberJobRateWindows(now: number): void {
  for (const [k, v] of memberJobRateWindows.entries()) {
    if (v.resetAt <= now) memberJobRateWindows.delete(k);
  }
}

/** Reports whether a member already started too many crawls or batches in the current minute, without charging quota. */
export function isMemberJobRateOver(bucketKey: string, now: number): boolean {
  pruneMemberJobRateWindows(now);
  const cur = memberJobRateWindows.get(bucketKey);
  return Boolean(cur && cur.count >= MAX_MEMBER_JOBS_PER_MINUTE);
}

/** Charges one accepted crawl or batch start against the member's per-minute rate window. */
export function recordMemberJobStart(bucketKey: string, now: number): void {
  pruneMemberJobRateWindows(now);
  const cur = memberJobRateWindows.get(bucketKey);
  if (!cur) {
    memberJobRateWindows.set(bucketKey, { count: 1, resetAt: now + 60_000 });
    return;
  }
  cur.count++;
}
