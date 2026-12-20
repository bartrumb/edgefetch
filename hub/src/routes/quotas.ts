/** The scrape and interact limits under the names that the MCP tools use. */
import { INTERACT_LIMIT, SCRAPE_LIMIT, takePlaces } from '../caller-limits';

export const MAX_CONCURRENT_SCRAPES_PER_USER = SCRAPE_LIMIT.max;
export const MAX_CONCURRENT_INTERACTS_PER_USER = INTERACT_LIMIT.max;
export const inFlightScrapesByUser = SCRAPE_LIMIT;
export const inFlightInteractsByUser = INTERACT_LIMIT;
export const tryAcquireUserConcurrencySlot = (limit: typeof SCRAPE_LIMIT, userId: string | undefined, _max?: number) => takePlaces(limit, userId);

export function userQuotaExceededResponse(message: string, isPrivate = false): Response {
  return Response.json(
    { ok: false, success: false, error: 'user_quota_exceeded', message, ...(isPrivate ? { visibility: 'private' } : {}) },
    { status: 429, headers: { 'cache-control': isPrivate ? 'private, no-store' : 'no-store', 'retry-after': '2' } },
  );
}
