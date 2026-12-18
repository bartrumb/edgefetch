/**
 * Web Framework & Platform Detector Bridge (`hub/src/framework-detect.ts`) — delegates to Go `internal/extract/framework_detect.go` via `edgefetch-core.wasm`.
 */



/** Go's `SafeResponseHeaderAllowlist` plus `CartCurrencyHeader`; test/safe-response-headers.test.ts keeps them equal. */
export const SAFE_RESPONSE_HEADER_ALLOWLIST: readonly string[] = [
  'server',
  'powered-by',
  'x-powered-by',
  'x-generator',
  'x-shopid',
  'x-shopify-stage',
  'x-wix-request-id',
  'x-drupal-cache',
  'x-drupal-dynamic-cache',
  'x-nextjs-cache',
  'x-remix-response',
  'x-vercel-id',
  'x-nf-request-id',
  'x-github-request-id',
  'x-hs-hub-id',
  'x-typo3-parsetime',
  'cf-ray',
  'cf-cache-status',
  'cf-mitigated',
  'via',
  'vary',
  'link',
  'x-robots-tag',
  'content-signal',
  'x-markdown-tokens',
  'cache-control',
  'content-language',
  // Added by the node (Go extract.CartCurrencyHeader): the currency a storefront priced this response in.
  'x-edgefetch-cart-currency',
] as const;

export function filterSafeResponseHeaders(
  rawHeaders: Record<string, string | undefined> | Headers | undefined,
): Record<string, string> | undefined {
  if (!rawHeaders) return undefined;
  const out: Record<string, string> = {};
  let count = 0;
  for (const key of SAFE_RESPONSE_HEADER_ALLOWLIST) {
    const val =
      typeof (rawHeaders as Headers).get === 'function'
        ? (rawHeaders as Headers).get(key)
        : (rawHeaders as Record<string, string | undefined>)[key] ??
          (rawHeaders as Record<string, string | undefined>)[key.toLowerCase()];
    if (typeof val === 'string' && val.trim()) {
      out[key] = val.trim().slice(0, 512);
      count++;
    }
  }
  return count > 0 ? out : undefined;
}
