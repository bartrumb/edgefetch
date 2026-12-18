/**
 * Pre-fetch `detect-only` Official-API / User-Authorized MCP Guidance Registry (`hub/src/detect-only.ts`).
 *
 * Delegates canonical URL & adapter classification and JSON-LD fallback extraction to Go WASM
 * (`internal/classify/detect_only.go` & `internal/extract/schema_org.go`).
 */


import { callCoreWasm } from './wasm-bridge';

export interface DetectOnlyClassification {
  matched: true;
  adapter: string;
  status: 'detect_only';
  reason: string;
  guidance: string;
  officialApi: string;
  recommendedMcp: string;
  handoffAdapter?: string;
  allowJsonLdFallback: boolean;
}

interface DetectOnlyWasmResult {
  matched: boolean;
  id?: string;
  status?: string;
  reason?: string;
  guidance?: string;
  officialApi?: string;
  recommendedMcp?: string;
  handoffAdapter?: string;
  allowJsonLdFallback?: boolean;
}

export function classifyDetectOnly(urlStr: string, adapterId = ''): DetectOnlyClassification | null {
  const rawUrl = typeof urlStr === 'string' ? urlStr.trim() : '';
  const rawAdapter = typeof adapterId === 'string' ? adapterId.trim() : '';
  if (!rawUrl && !rawAdapter) return null;

  const res = callCoreWasm<DetectOnlyWasmResult>('classify_detect_only', {
    url: rawUrl,
    adapterId: rawAdapter,
  });
  if (!res.matched || !res.id) return null;

  const guidance =
    res.guidance && /use the official api or user-authorized mcp/i.test(res.guidance)
      ? res.guidance
      : `${res.guidance ? `${res.guidance} ` : ''}Use the official API or user-authorized MCP.`;

  return {
    matched: true,
    adapter: res.id,
    status: 'detect_only',
    reason: res.reason ?? `${res.id} disallows automated scraping.`,
    guidance,
    officialApi: res.officialApi ?? `${res.id} Official API`,
    recommendedMcp: res.recommendedMcp ?? res.id,
    ...(res.handoffAdapter ? { handoffAdapter: res.handoffAdapter } : {}),
    allowJsonLdFallback: Boolean(res.allowJsonLdFallback),
  };
}

export function buildDetectOnlyResponseBody(
  hit: DetectOnlyClassification,
  isPrivate = false,
): Record<string, unknown> {
  return {
    ok: false,
    success: false,
    outcome: 'detect_only',
    status: 'detect_only',
    error: 'detect_only',
    adapter: hit.adapter,
    guidance: hit.guidance,
    officialApi: hit.officialApi,
    recommendedMcp: hit.recommendedMcp,
    ...(hit.handoffAdapter ? { handoffAdapter: hit.handoffAdapter } : {}),
    allowJsonLdFallback: hit.allowJsonLdFallback,
    reason: hit.reason,
    message: hit.guidance,
    ...(isPrivate ? { visibility: 'private' as const } : {}),
  };
}
