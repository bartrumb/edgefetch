/** Whether an answer is a bot challenge or a firewall block. Decided in Go (internal/classify). */
import { callCoreWasmRaw } from './wasm-bridge';

export type WafVendor =
  | 'cloudflare'
  | 'akamai'
  | 'datadome'
  | 'perimeterx'
  | 'aws-waf'
  | 'imperva'
  | 'vercel'
  | 'fastly'
  | 'kasada'
  | 'generic';

export type WafCategory = 'challenge' | 'waf_block' | 'rate_limit';

export interface WafClassification {
  vendor: WafVendor;
  category: WafCategory;
  confidence: number;
  signals: string[];
  summary: string;
}

function headersToRecord(headers: Headers | Record<string, string | undefined> | undefined): Record<string, string> {
  if (!headers) return {};
  const out: Record<string, string> = {};
  if (typeof (headers as Headers).forEach === 'function') {
    (headers as Headers).forEach((val, key) => {
      out[key] = val;
    });
    return out;
  }
  for (const [k, v] of Object.entries(headers as Record<string, string | undefined>)) {
    if (typeof v === 'string') out[k] = v;
  }
  return out;
}

const MAX_WAF_HTML_SCAN_CHARS = 2 * 1024 * 1024;

function sliceSurrogateSafe(raw: string, maxChars: number): string {
  if (raw.length <= maxChars) return raw;
  let end = maxChars;
  if (end > 0) {
    const tail = raw.charCodeAt(end - 1);
    if (tail >= 0xd800 && tail <= 0xdbff) end--;
  }
  return raw.slice(0, end);
}

export function classifyWafAndChallenge(params: {
  status: number;
  headers?: Headers | Record<string, string | undefined>;
  rawBody?: string;
}): WafClassification | null {
  const res = callCoreWasmRaw<{ match: WafClassification | null }>(
    'classify_waf',
    {
      status: params.status,
      headers: headersToRecord(params.headers),
    },
    sliceSurrogateSafe(String(params.rawBody ?? ''), MAX_WAF_HTML_SCAN_CHARS),
  );
  return res.match ?? null;
}

/** Whether a node's item is a bot challenge, including one an older node reported under another outcome. */
export function isChallengeItem(item: Record<string, unknown>): boolean {
  if (item.outcome === 'challenge' || (item.waf && typeof item.waf === 'object')) return true;
  const body = typeof item.body === 'string' ? item.body : '';
  if (item.outcome === 'ok' && !/^\s*</.test(body)) return false; // a successful API document, not an HTML page
  const headers = item.headers && typeof item.headers === 'object' && !Array.isArray(item.headers) ? item.headers : {};
  return Boolean(
    classifyWafAndChallenge({
      status: typeof item.status === 'number' ? item.status : 0,
      headers: headers as Record<string, string | undefined>,
      rawBody: item.bodyEncoding === 'base64' ? '' : body,
    }),
  );
}
