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
