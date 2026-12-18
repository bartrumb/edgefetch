/** Limits on how many scrapes and interacts one user may have running in this isolate. */
export const MAX_CONCURRENT_SCRAPES_PER_USER = 16;
export const MAX_CONCURRENT_INTERACTS_PER_USER = 4;

export const inFlightScrapesByUser = new Map<string, number>();
export const inFlightInteractsByUser = new Map<string, number>();

export function tryAcquireUserConcurrencySlot(
  buckets: Map<string, number>,
  userId: string | undefined,
  maxConcurrent: number,
): (() => void) | null {
  const key = (userId ?? '').trim() || 'owner';
  const cur = buckets.get(key) ?? 0;
  if (cur >= maxConcurrent) return null;
  buckets.set(key, cur + 1);
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const next = (buckets.get(key) ?? 1) - 1;
    if (next <= 0) buckets.delete(key);
    else buckets.set(key, next);
  };
}

export function userQuotaExceededResponse(message: string, isPrivate = false): Response {
  return Response.json(
    { ok: false, success: false, error: 'user_quota_exceeded', message, ...(isPrivate ? { visibility: 'private' } : {}) },
    { status: 429, headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store', 'retry-after': '2' } },
  );
}
