/** Adapter twins: fetches the API or feed behind a page and builds the reply from it. */

/** Hub dispatch statuses for a twin fetch that mean "try again", not "this endpoint has no data". */
export const TRANSIENT_TWIN_DISPATCH_STATUSES: ReadonlySet<number> = new Set([429, 502, 503, 504]);
