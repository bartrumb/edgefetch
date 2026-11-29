/**
 * Golden-fixture harness entry for post-fetch site extraction (`hub/test/*.test.ts`, `npm run adapter:test`).
 *
 * Calls the Go WASM `post_extract_html` RPC (`cmd/edgefetch-wasm` -> `extract.ApplyDeclarativeHTMLExtractor` ->
 * `applyDeclarativeHTMLExtractorLazy`), the same candidate selection (exact host -> wildcards -> universal engines,
 * host guards, oversized-script slimming) that production runs inside `extract_html_full` (`extractHtmlDocument`) on
 * the Worker and `ExtractHTMLDocumentFull` on Go nodes. There is deliberately no TypeScript candidate loop: fixtures
 * must prove what production selects, not what a parallel implementation selects.
 */

import { resolveAdapterPolicyForUrl } from '../src/adapter-policy';
import type { PostFetchSiteResult } from '../src/extractors/types';
import { callCoreWasmRawMetaPair } from '../src/wasm-bridge';

/** Runs Go post-fetch htmlRoute selection for `baseUrl`; returns the first non-empty extraction or `null`. */
export function postExtractHtml(rawHtml: string, baseUrl: string | undefined, currentMd = ''): PostFetchSiteResult | null {
  if (!baseUrl) return null;
  let html = String(rawHtml ?? '');
  if (html.length > 1_048_576) {
    const pol = resolveAdapterPolicyForUrl(baseUrl);
    if (pol.maxFetchBytes && pol.maxFetchBytes > 0 && html.length > pol.maxFetchBytes) {
      let end = pol.maxFetchBytes;
      const last = html.charCodeAt(end - 1);
      if (last >= 0xd800 && last <= 0xdbff) end--;
      html = html.slice(0, end);
    }
  }
  const res = callCoreWasmRawMetaPair<{ ok: boolean; result?: PostFetchSiteResult }>(
    'post_extract_html',
    { baseUrl },
    html,
    String(currentMd ?? ''),
  );
  return res.ok && res.result && res.result.markdown.trim() ? res.result : null;
}
