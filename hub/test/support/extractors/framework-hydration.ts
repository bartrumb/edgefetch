// Test support: not part of the Worker.
import { type HydratedFrameworkStateResult } from '../../../src/extractors/framework-hydration.ts';
import { type HtmlFragmentConverter } from '../../../src/extractors/types';
import { callCoreWasm, callCoreWasmRaw } from '../../../src/wasm-bridge';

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
