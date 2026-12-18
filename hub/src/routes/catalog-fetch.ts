/** The fetch function that the catalog pipeline pages through a shop with. */
import { normalizeFetchTarget } from '../agent-hub';
import type { CatalogHubFetchFn } from '../catalog';
import { getActiveRequestTracer } from '../otel';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { RouteContext } from './context';

export function makeCatalogHubFetch(c: RouteContext, sourceLabel: string): CatalogHubFetchFn {
  const { executeHubFetch } = c;
  const boundTracer = getActiveRequestTracer();
  return async ({ url: pageUrl, kind = 'json', accept = 'application/json', maxBytes, timeoutMs, target: rawTgt, site: rawSite, tracer }) => {
    const tgt = normalizeFetchTarget(rawTgt);
    const siteStr = typeof rawSite === 'string' && rawSite.trim() ? rawSite.trim() : undefined;
    const boundedMaxBytes =
      typeof maxBytes === 'number' && Number.isFinite(maxBytes) && maxBytes > 0 ? Math.floor(maxBytes) : undefined;
    const boundedTimeoutMs =
      typeof timeoutMs === 'number' && Number.isFinite(timeoutMs) && timeoutMs > 0 ? Math.floor(timeoutMs) : undefined;
    const maxSeconds =
      boundedTimeoutMs !== undefined ? Math.max(2, Math.min(30, Math.ceil(boundedTimeoutMs / 1_000))) : 30;
    const callTracer = getActiveRequestTracer(tracer) ?? boundTracer;
    const doFetch = () =>
      executeHubFetch(
        tgt,
        JSON.stringify({
          maxSeconds,
          options: {
            includeBody: true,
            respectRobots: true,
            // Go omits bodies over this cap (`bodyOmitted: true`) so a page that cannot fit the WASM evaluator never
            // materialises as a multi-MiB JS string; the omission is surfaced below as an explicit error.
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
            ...(boundedMaxBytes !== undefined ? { maxBytes: boundedMaxBytes } : {}),
            // `timeoutMs` lives on crawl.Options (Go `crawl.Request` has no such field): on the request it was
            // silently dropped by lenient decoders (30 s default) and rejected by the strict server decoder.
            ...(boundedTimeoutMs !== undefined ? { timeoutMs: boundedTimeoutMs } : {}),
          },
          requests: [
            {
              id: 'cat-1',
              url: pageUrl,
              kind,
              accept,
            },
          ],
        }),
        siteStr,
        sourceLabel,
        'off',
        true,
      );
    const hubOut = await (callTracer ? callTracer.run(doFetch) : doFetch());
    if (hubOut.status !== 200) {
      return {
        status: hubOut.status,
        outcome: hubOut.status === 429 ? 'rate_limited' : 'error',
        problem: hubOut.bodyText.slice(0, 240),
        headers: hubOut.retryAfter ? { 'retry-after': hubOut.retryAfter } : {},
        body: '',
      };
    }
    try {
      const parsedObj = JSON.parse(hubOut.bodyText) as { results?: Array<Record<string, unknown>> };
      const first = parsedObj.results?.[0];
      if (
        first &&
        typeof first.body !== 'string' &&
        (first.bodyOmitted === true || first.bodyBase64Omitted === true)
      ) {
        // An omitted body is NOT an empty page: parsing '' would end pagination early as if the catalog were done.
        return {
          status: typeof first.status === 'number' ? first.status : 200,
          outcome: 'error',
          problem: `page body exceeded the ${MAX_WASM_INPUT_BYTES}-byte inline/WASM input budget and was omitted`,
          bodyOmitted: true,
          ...(typeof first.finalUrl === 'string' ? { finalUrl: first.finalUrl } : {}),
          headers: {},
          body: '',
        };
      }
      if (first && typeof first.retryAfter === 'string' && first.retryAfter) {
        const existingHdrs =
          first.headers && typeof first.headers === 'object' && !Array.isArray(first.headers)
            ? (first.headers as Record<string, string>)
            : {};
        first.headers = { 'retry-after': first.retryAfter, ...existingHdrs };
      }
      return parsedObj;
    } catch {
      return { status: 502, outcome: 'error', problem: 'malformed hub reply', headers: {}, body: '' };
    }
  };
};
