/**
 * SSR Framework State Hydration Bridge (`hub/src/extractors/framework-hydration.ts`) — delegates to Go `internal/extract/hydration.go` via `edgefetch-core.wasm`.
 */

import { callCoreWasm, callCoreWasmRaw } from '../wasm-bridge';
import type { HtmlFragmentConverter } from './types';

export interface HydratedFrameworkStateResult {
  title?: string;
  description?: string;
  markdown: string;
  framework: string;
  records?: Array<Record<string, unknown>>;
  structured?: Record<string, unknown>;
  total?: number;
  returned?: number;
  truncated?: boolean;
  nextCursor?: string;
  rawDecodedStringsForPiCheck?: string;
}

export interface CapturedJsonPayloadInput {
  url?: string;
  method?: string;
  status?: number;
  body: string;
}

export function dereferenceNuxtDevaluePayload(flat: unknown[], maxNodes = 4_000): unknown {
  const res = callCoreWasm<{ ok: boolean; value?: unknown }>('deref_nuxt_devalue', { flat, maxNodes });
  return res.ok ? res.value : null;
}

export function distillStructuredRecordsFromJsonTree(
  root: unknown,
  baseUrl?: string,
  maxRecords = 200,
): {
  records: Array<Record<string, unknown>>;
  markdown: string;
  returned: number;
  total?: number;
  truncated?: boolean;
  nextCursor?: string;
} | null {
  if (!root || typeof root !== 'object') return null;
  return (
    callCoreWasm<{
      result: {
        records: Array<Record<string, unknown>>;
        markdown: string;
        returned: number;
        total?: number;
        truncated?: boolean;
        nextCursor?: string;
      } | null;
    }>('distill_json_records', {
      root,
      baseUrl: baseUrl ?? '',
      maxRecords,
    }).result ?? null
  );
}

export function extractNextRscFlightLinear(
  rawHtml: string,
  baseUrl?: string,
  _htmlToMd?: HtmlFragmentConverter,
): HydratedFrameworkStateResult | null {
  return callCoreWasmRaw<{ result: HydratedFrameworkStateResult | null }>(
    'extract_next_rsc',
    { baseUrl: baseUrl ?? '' },
    String(rawHtml ?? ''),
  ).result;
}

export function recoverSsrHydrationContent(
  rawHtml: string,
  baseUrl?: string,
  _htmlToMd?: HtmlFragmentConverter,
): HydratedFrameworkStateResult | null {
  return callCoreWasmRaw<{ result: HydratedFrameworkStateResult | null }>(
    'recover_ssr_hydration',
    { baseUrl: baseUrl ?? '' },
    String(rawHtml ?? ''),
  ).result;
}

export function distillCapturedJsonResponses(
  inputs: readonly CapturedJsonPayloadInput[],
  baseUrl?: string,
  _htmlToMd?: HtmlFragmentConverter,
): HydratedFrameworkStateResult | null {
  return callCoreWasm<{ result: HydratedFrameworkStateResult | null }>('distill_captured_json', {
    inputs,
    baseUrl: baseUrl ?? '',
  }).result;
}
