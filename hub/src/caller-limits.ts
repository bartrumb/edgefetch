/** How much one user may have running at once, per Worker instance. */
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

export function countExtractPayloadUrls(payload: unknown): number {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return 1;
  const obj = payload as { urls?: unknown; url?: unknown };
  if (Array.isArray(obj.urls)) {
    const seen = new Set<string>();
    for (const u of obj.urls) {
      if (typeof u === 'string' && u.trim()) {
        seen.add(u.trim());
      }
    }
    return Math.max(1, seen.size || obj.urls.length);
  }
  return 1;
}

export const EXTRACT_REFUSAL = `Per-user concurrent extract limit (${EXTRACT_LIMIT.max} requests / ${EXTRACT_URL_LIMIT.max} URLs) exceeded.`;

/** An extract counts once as a call and once for each page it reads. */
export function tryAcquireUserExtractSlots(userId: string | undefined, urlFanout: number): (() => void) | null {
  const releaseCall = takePlaces(EXTRACT_LIMIT, userId);
  if (!releaseCall) return null;
  const releaseUrls = takePlaces(EXTRACT_URL_LIMIT, userId, Math.max(1, Math.floor(urlFanout)));
  if (!releaseUrls) {
    releaseCall();
    return null;
  }
  return () => {
    releaseUrls();
    releaseCall();
  };
}

// The names that the MCP tools and the compatibility routes use.
export const MAX_CONCURRENT_MAPS_PER_USER = MAP_LIMIT.max;
export const MAX_CONCURRENT_EXTRACTS_PER_USER = EXTRACT_LIMIT.max;
export const MAX_CONCURRENT_EXTRACT_URLS_PER_USER = EXTRACT_URL_LIMIT.max;
export const tryAcquireUserMapSlot = (userId: string | undefined) => takePlaces(MAP_LIMIT, userId);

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
