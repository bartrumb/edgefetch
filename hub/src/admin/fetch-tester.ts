import type { FetchTarget } from '../agent-hub';
import { callCoreWasm, callCoreWasmRaw, WasmInputBudgetExceededError } from '../wasm-bridge';
import type { AdminSessionContext } from './context';
import { type AdminAuditSpan, done, readAdminJsonObject, refuseAdmin } from './http';

const PREVIEW_WASM_PRE_SLICE_CHARS = 65_536;
const PREVIEW_FALLBACK_RUNES = 32_768;

interface TestFetch {
  url: string;
  kind: string;
  target: FetchTarget;
  site?: string;
}

/** The dashboard's crawl tester. Owner only. */
export async function testFetch({ request, deps }: AdminSessionContext, span: AdminAuditSpan): Promise<Response> {
  const body = await readAdminJsonObject(request, 65_536);
  if (!body.ok) return refuseAdmin(span, body);
  const { request: test, problem, callBody } = callCoreWasm<{ request: TestFetch; problem: string; callBody?: string }>('read_test_fetch', {
    fields: body.value,
    defaultTarget: deps.defaultTarget,
    targets: deps.allowedTargets,
  });
  const { url, kind, target, site } = test;
  if (url) span.setAttribute('url.full', url);
  if (problem) return refuseAdmin(span, { status: 400, error: problem });
  span.setAttributes({ 'crawler.target': target, 'crawler.kind': kind });
  const { status, via, bodyText } = await deps.executeFetch({ target, ...(site ? { site } : {}), body: callBody! });
  span.setAttribute('crawler.via', via);
  return done(span, previewReply(status, via, bodyText));
}

/** Slices a JS string to at most maxRunes Unicode code points without splitting surrogate pairs. */
function sliceRunes(s: string, maxRunes: number): string {
  let runes = 0;
  let i = 0;
  while (i < s.length) {
    if (runes >= maxRunes) return s.slice(0, i);
    const cp = s.codePointAt(i)!;
    i += cp > 0xffff ? 2 : 1;
    runes += 1;
  }
  return s;
}

/** Keeps payloads above the 4 MiB WASM input ceiling safe while letting Go own the preview truncation rule. */
function windowOversizedForPreview(bodyText: string): string {
  if (bodyText.length <= 1_000_000) return bodyText;
  try {
    const parsed = JSON.parse(bodyText) as { results?: unknown[] } | null;
    if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.results)) return bodyText;
    for (const item of parsed.results) {
      if (item && typeof item === 'object' && typeof (item as { body?: unknown }).body === 'string') {
        const body = (item as { body: string }).body;
        if (body.length > PREVIEW_WASM_PRE_SLICE_CHARS) {
          (item as { body: string }).body = sliceRunes(body, PREVIEW_WASM_PRE_SLICE_CHARS);
        }
      }
    }
    return JSON.stringify(parsed);
  } catch {
    return bodyText;
  }
}

function previewFallbackOverWasmCap(status: number, via: string, bodyText: string): Record<string, unknown> {
  try {
    const parsed = JSON.parse(bodyText) as { results?: unknown[] } | null;
    if (parsed && typeof parsed === 'object' && Array.isArray(parsed.results)) {
      for (const item of parsed.results) {
        if (item && typeof item === 'object' && typeof (item as { body?: unknown }).body === 'string') {
          const body = (item as { body: string }).body;
          const sliced = sliceRunes(body, PREVIEW_FALLBACK_RUNES);
          if (sliced.length < body.length) {
            (item as { body: string }).body = `${sliced}\n... [truncated in Admin UI preview]`;
          }
        }
      }
    }
    return { status, via, reply: parsed };
  } catch {
    return { status, via, reply: bodyText };
  }
}

function previewReply(status: number, via: string, bodyText: string): Record<string, unknown> {
  try {
    return callCoreWasmRaw<Record<string, unknown>>('preview_test_fetch', { status, via }, windowOversizedForPreview(bodyText));
  } catch (err) {
    if (err instanceof WasmInputBudgetExceededError) return previewFallbackOverWasmCap(status, via, bodyText);
    throw err;
  }
}
