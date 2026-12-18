/** How much one user may have running at once, per Worker instance. */
export const MAX_CONCURRENT_MAPS_PER_USER = 4;
export const MAX_CONCURRENT_EXTRACTS_PER_USER = 4;
export const MAX_CONCURRENT_EXTRACT_URLS_PER_USER = 16;

const inFlightMapsByUser = new Map<string, number>();
const inFlightExtractsByUser = new Map<string, number>();
const inFlightExtractUrlsByUser = new Map<string, number>();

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

export function tryAcquireUserMapSlot(userId: string | undefined): (() => void) | null {
  const key = (userId ?? '').trim() || 'owner';
  const cur = inFlightMapsByUser.get(key) ?? 0;
  if (cur >= MAX_CONCURRENT_MAPS_PER_USER) return null;
  inFlightMapsByUser.set(key, cur + 1);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const next = (inFlightMapsByUser.get(key) ?? 1) - 1;
    if (next <= 0) inFlightMapsByUser.delete(key);
    else inFlightMapsByUser.set(key, next);
  };
}

export function tryAcquireUserExtractSlots(
  userId: string | undefined,
  urlFanout: number,
): (() => void) | null {
  const key = (userId ?? '').trim() || 'owner';
  const cost = Math.max(1, Math.floor(urlFanout));
  const curReqs = inFlightExtractsByUser.get(key) ?? 0;
  const curUrls = inFlightExtractUrlsByUser.get(key) ?? 0;
  if (curReqs >= MAX_CONCURRENT_EXTRACTS_PER_USER || curUrls + cost > MAX_CONCURRENT_EXTRACT_URLS_PER_USER) {
    return null;
  }
  inFlightExtractsByUser.set(key, curReqs + 1);
  inFlightExtractUrlsByUser.set(key, curUrls + cost);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const nextReqs = (inFlightExtractsByUser.get(key) ?? 1) - 1;
    if (nextReqs <= 0) inFlightExtractsByUser.delete(key);
    else inFlightExtractsByUser.set(key, nextReqs);
    const nextUrls = (inFlightExtractUrlsByUser.get(key) ?? cost) - cost;
    if (nextUrls <= 0) inFlightExtractUrlsByUser.delete(key);
    else inFlightExtractUrlsByUser.set(key, nextUrls);
  };
}

const memberJobRateWindows = new Map<string, { count: number; resetAt: number }>();
const MAX_MEMBER_JOBS_PER_MINUTE = 20;

/** Counts a crawl or batch that a member starts. False when they started too many in the last minute. */
export function checkMemberJobRateQuota(bucketKey: string, now: number): boolean {
  for (const [k, v] of memberJobRateWindows.entries()) {
    if (v.resetAt <= now) memberJobRateWindows.delete(k);
  }
  const cur = memberJobRateWindows.get(bucketKey);
  if (!cur) {
    memberJobRateWindows.set(bucketKey, { count: 1, resetAt: now + 60_000 });
    return true;
  }
  if (cur.count >= MAX_MEMBER_JOBS_PER_MINUTE) {
    return false;
  }
  cur.count++;
  return true;
}
