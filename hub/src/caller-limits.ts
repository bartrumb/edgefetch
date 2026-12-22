/** How much one user may have running at once, per Worker instance. Ceilings and wording live in Go (`internal/hubrules`). */
import { getActiveCallerAuthContext } from './oauth';
import { askOnce, oauthLimits, type CallerLimitsConfig } from './oauth/rules';
import { callCoreWasm } from './wasm-bridge';

export interface UserLimit {
  readonly max: number;
  readonly message: string;
  running: Map<string, number>;
}

type LimitKey = 'scrape' | 'interact' | 'map' | 'extract' | 'extractUrl';

const limitTo = (key: LimitKey): UserLimit => ({
  get max() {
    return oauthLimits().callerLimits[key].max;
  },
  get message() {
    return oauthLimits().callerLimits[key].message;
  },
  running: new Map(),
});

export const SCRAPE_LIMIT = limitTo('scrape');
export const INTERACT_LIMIT = limitTo('interact');
export const MAP_LIMIT = limitTo('map');
const EXTRACT_LIMIT = limitTo('extract');
const EXTRACT_URL_LIMIT = limitTo('extractUrl');

const limits = (): CallerLimitsConfig => oauthLimits().callerLimits;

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
  if (!Array.isArray(urls)) return () => undefined;
  const bounded = urls.slice(0, limits().maxExtractUrls + 1).map((u) => (typeof u === 'string' ? u.slice(0, 2048) : null));
  const { take, urlCost } = callCoreWasm<{ take: boolean; urlCost: number }>('extract_slot_cost', { urls: bounded });
  if (!take) return () => undefined;
  const releaseCall = takePlaces(EXTRACT_LIMIT, userId);
  const releaseUrls = releaseCall && takePlaces(EXTRACT_URL_LIMIT, userId, urlCost);
  if (!releaseUrls) releaseCall?.();
  return releaseUrls && (() => {
    releaseUrls();
    releaseCall?.();
  });
}

export const extractRefusal = (): string => limits().extractRefusal;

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
  const role = getActiveCallerAuthContext()?.role ?? '';
  return askOnce<{ isMember: boolean }>('caller_is_member', { userId, role }).isMember;
}

const memberJobRateWindows = new Map<string, { count: number; resetAt: number }>();

function pruneMemberJobRateWindows(now: number): void {
  for (const [k, v] of memberJobRateWindows.entries()) {
    if (v.resetAt <= now) memberJobRateWindows.delete(k);
  }
}

/** Reports whether a member already started too many crawls or batches in the current minute, without charging quota. */
export function isMemberJobRateOver(bucketKey: string, now: number): boolean {
  pruneMemberJobRateWindows(now);
  const cur = memberJobRateWindows.get(bucketKey);
  return Boolean(cur && cur.count >= limits().maxMemberJobsPerMinute);
}

/** Charges one accepted crawl or batch start against the member's per-minute rate window. */
export function recordMemberJobStart(bucketKey: string, now: number): void {
  pruneMemberJobRateWindows(now);
  const cur = memberJobRateWindows.get(bucketKey);
  if (!cur) {
    memberJobRateWindows.set(bucketKey, { count: 1, resetAt: now + limits().memberJobWindowMs });
    return;
  }
  cur.count++;
}
