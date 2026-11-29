/**
 * Shared Twin Transport, Keyed-API Dispatch, Wire-Body Decoding, and Redirect/WAF Glue (`hub/src/twin-transport.ts`).
 *
 * Centralizes transport helpers shared between single-URL `executeScrapeCall` (`hub/src/scrape.ts`) and multi-URL
 * `executeExtractCall` (`hub/src/search-index.ts`) so neither module duplicates keyed-API headers/secrets, Hub fetch
 * request descriptors, Go WASM twin-redirect validation, base64/gzip wire decoding, or error-item WAF/content-state prep.
 */

import { isValidUserAgentHeaderValue, resolveAdapterPolicyForUrl } from './adapter-policy';
import {
  fetchWithOfficialApiKey,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiExtraHeadersAsync,
  resolveOfficialApiExtraSecrets,
  resolveOfficialApiProviderSpecForUrl,
  scrubSecretFromText,
} from './api-keys';
import { findRegisteredAdapterById, type SiteExtractorTwin } from './extractors/registry';
import { decodeBase64TextWireBody, validatePublicHttpsTargetUrl } from './overflow';
import { classifyWafAndChallenge, type WafClassification } from './waf';
import { callCoreWasm, MAX_WASM_INPUT_BYTES } from './wasm-bridge';

function matchesAdapterDomainPattern(hostLower: string, patternRaw: string): boolean {
  let pat = patternRaw.trim().toLowerCase();
  while (pat.endsWith('.')) pat = pat.slice(0, -1);
  if (!pat) return false;
  if (pat.startsWith('*.')) {
    const suffix = pat.slice(1);
    return suffix.length > 1 && hostLower.length > suffix.length && hostLower.endsWith(suffix);
  }
  return hostLower === pat;
}

export function isTrustedTwinRedirectUrl(
  twinId: string | undefined,
  initialFetchUrl: string,
  item: Record<string, unknown>,
  selfHost?: string,
): boolean {
  const rawFinal =
    typeof item.finalUrl === 'string' && item.finalUrl.trim()
      ? item.finalUrl.trim()
      : typeof item.url === 'string' && item.url.trim()
        ? item.url.trim()
        : '';
  if (!rawFinal) return true;
  const checked = validatePublicHttpsTargetUrl(rawFinal, selfHost);
  if (!checked.ok) return false;
  let initParsed: URL;
  try {
    initParsed = new URL(initialFetchUrl);
  } catch {
    return false;
  }
  let finalHost = checked.url.hostname.toLowerCase();
  while (finalHost.endsWith('.')) finalHost = finalHost.slice(0, -1);
  let initHost = initParsed.hostname.toLowerCase();
  while (initHost.endsWith('.')) initHost = initHost.slice(0, -1);
  if (rawFinal === initialFetchUrl && finalHost === initHost) return true;
  const goCheck = callCoreWasm<{ trusted?: boolean; errorPage?: boolean }>('validate_twin_redirect', {
    ...(twinId ? { twinId } : {}),
    initialFetchUrl,
    finalUrl: checked.url.toString(),
    ...(selfHost ? { selfHost } : {}),
  });
  if (goCheck.trusted) return true;
  if (goCheck.errorPage || !twinId) return false;
  const adapterMeta = findRegisteredAdapterById(twinId);
  if (!adapterMeta || !Array.isArray(adapterMeta.domains)) return false;
  return (
    adapterMeta.domains.every((d) => !d.includes('*')) &&
    adapterMeta.domains.some((dom) => matchesAdapterDomainPattern(finalHost, dom))
  );
}

export function isTwinRedirectedToErrorPage(fetchUrl: string, item: Record<string, unknown> | undefined): boolean {
  const finalUrl = typeof item?.finalUrl === 'string' ? item.finalUrl.trim() : '';
  if (!finalUrl || finalUrl === fetchUrl) return false;
  return Boolean(
    callCoreWasm<{ errorPage?: boolean }>('validate_twin_redirect', {
      initialFetchUrl: fetchUrl,
      finalUrl,
    }).errorPage,
  );
}

export type TwinTransportDescriptor = Pick<
  SiteExtractorTwin,
  | 'id'
  | 'fetchUrl'
  | 'kind'
  | 'accept'
  | 'maxBytes'
  | 'method'
  | 'requestBody'
  | 'contentType'
  | 'headers'
  | 'userAgentProfile'
  | 'minIntervalMs'
> & {
  allowCrossOriginRedirects?: boolean;
  allowTruncatedStream?: boolean;
};

export function evaluateTwinResponseRedirect(params: {
  twin: Pick<SiteExtractorTwin, 'id' | 'fetchUrl'> & { allowCrossOriginRedirects?: boolean };
  requestedUrl: string;
  fetchUrl?: string;
  item: Record<string, unknown> | undefined;
  selfHost?: string;
}): { trusted: boolean; directUntrustedSoft404: boolean } {
  const fetchUrl = params.fetchUrl ?? params.twin.fetchUrl;
  const okItem = Boolean(params.item && params.item.outcome === 'ok');
  const trusted =
    okItem &&
    isTrustedTwinRedirectUrl(params.twin.id, fetchUrl, params.item!, params.selfHost) &&
    !isTwinRedirectedToErrorPage(fetchUrl, params.item);
  const directUntrustedSoft404 =
    okItem &&
    !trusted &&
    (params.twin.fetchUrl === params.requestedUrl ||
      params.twin.allowCrossOriginRedirects === true ||
      params.twin.id === 'workday-job' ||
      params.twin.id === 'workday-board');
  return { trusted, directUntrustedSoft404 };
}

export function buildTwinHubRequestSpec(params: {
  requestId: string;
  twin: TwinTransportDescriptor;
  fallbackUaProfile?: string;
  includeExplicitMaxBytes?: boolean;
}): Record<string, unknown> {
  const { requestId, twin, fallbackUaProfile, includeExplicitMaxBytes = false } = params;
  const twinPolicy = resolveAdapterPolicyForUrl(twin.fetchUrl);
  const twinUaProfile = twin.userAgentProfile ?? twinPolicy.userAgentProfile ?? fallbackUaProfile;
  const twinMinIntervalMs = Math.max(twin.minIntervalMs ?? 0, twinPolicy.minIntervalMs ?? 0);
  const blockCrossOrigin =
    twin.allowCrossOriginRedirects !== true && twin.id !== 'workday-job' && twin.id !== 'workday-board';
  return {
    id: requestId,
    url: twin.fetchUrl,
    kind: twin.kind,
    accept: twin.accept,
    ...(includeExplicitMaxBytes ? { maxBytes: twin.maxBytes ?? MAX_WASM_INPUT_BYTES } : {}),
    ...(blockCrossOrigin ? { blockCrossOriginRedirects: true } : {}),
    ...(twin.method ? { method: twin.method } : {}),
    ...(twin.requestBody ? { requestBody: twin.requestBody } : {}),
    ...(twin.contentType ? { contentType: twin.contentType } : {}),
    ...(twin.headers && Object.keys(twin.headers).length > 0 ? { headers: twin.headers } : {}),
    ...(twin.allowTruncatedStream ? { allowTruncatedStream: true } : {}),
    ...(twinUaProfile ? { userAgentProfile: twinUaProfile } : {}),
    ...(twinMinIntervalMs > 0 ? { minIntervalMs: twinMinIntervalMs } : {}),
  };
}

export type KeyedTwinOfficialFetchOutcome =
  | {
      ok: true;
      body: string;
      item: Record<string, unknown>;
    }
  | {
      ok: false;
      status: number;
      error: string;
      message: string;
      isDirectEndpointError: boolean;
    };

export async function executeKeyedTwinOfficialFetch(params: {
  twin: Pick<
    SiteExtractorTwin,
    'id' | 'fetchUrl' | 'method' | 'requestBody' | 'contentType' | 'accept' | 'headers' | 'maxBytes'
  >;
  requestedUrl: string;
  apiKey: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env: Record<string, unknown>;
  fetchFn?: typeof fetch;
  selfHost?: string;
  nowMs?: number;
}): Promise<KeyedTwinOfficialFetchOutcome> {
  const { twin, requestedUrl, apiKey, callerApiKeys, callerHeaders, env, fetchFn, selfHost, nowMs } = params;
  const keySpec = resolveOfficialApiProviderSpecForUrl(twin.id, twin.fetchUrl);
  const extraHeaders = await resolveOfficialApiExtraHeadersAsync({
    provider: twin.id,
    apiKey,
    targetUrl: twin.fetchUrl,
    callerApiKeys,
    callerHeaders,
    env,
    baseHeaders: twin.headers,
    nowMs,
  });
  const extraSecrets = resolveOfficialApiExtraSecrets({
    provider: twin.id,
    callerApiKeys,
    callerHeaders,
    env,
    extraHeaders,
  });
  const usajobsUaRaw = twin.id === 'usajobs' ? env.USAJOBS_USER_AGENT : undefined;
  const usajobsUa =
    typeof usajobsUaRaw === 'string' && isValidUserAgentHeaderValue(usajobsUaRaw) ? usajobsUaRaw.trim() : undefined;
  const keyFetchRes = await fetchWithOfficialApiKey({
    url: twin.fetchUrl,
    apiKey,
    injection: keySpec.defaultInjection ?? { kind: 'query', name: 'key' },
    ...(twin.method === 'GET' || twin.method === 'POST' ? { method: twin.method } : {}),
    ...(twin.requestBody ? { body: twin.requestBody } : {}),
    ...(twin.contentType ? { contentType: twin.contentType } : {}),
    accept: twin.accept,
    ...(extraHeaders ? { extraHeaders } : {}),
    ...(extraSecrets.length > 0 ? { extraSecrets } : {}),
    ...(usajobsUa ? { userAgent: usajobsUa } : {}),
    fetchFn,
    selfHost,
    maxBytes: twin.maxBytes ?? MAX_WASM_INPUT_BYTES,
    respectRobots: true,
  });
  if (!keyFetchRes.ok) {
    const scrubbedMsg = scrubSecretFromText(keyFetchRes.message, [apiKey, ...extraSecrets]);
    return {
      ok: false,
      status: keyFetchRes.status >= 400 && keyFetchRes.status < 500 ? keyFetchRes.status : 502,
      error: keyFetchRes.error,
      message: scrubbedMsg,
      isDirectEndpointError: isSameApiEndpointOriginAndPath(twin.fetchUrl, requestedUrl) || twin.id === 'walmart',
    };
  }
  return {
    ok: true,
    body: keyFetchRes.body,
    item: {
      outcome: 'ok',
      status: keyFetchRes.status,
      contentType: keyFetchRes.contentType,
      finalUrl: keyFetchRes.finalUrl,
      body: keyFetchRes.body,
      truncated: keyFetchRes.truncated,
    },
  };
}

function decodeBase64Bytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

export function decodeBase64ArchiveMagicPrefix(rawBody: unknown, maxBytes = 64): string | null {
  if (typeof rawBody !== 'string') return null;
  const clean = rawBody.trim();
  if (!clean) return null;
  try {
    const maxB64Chars = Math.ceil(Math.max(4, Math.min(4096, maxBytes)) / 3) * 4;
    let slice = clean.slice(0, maxB64Chars);
    if (slice.length < clean.length) {
      slice = slice.slice(0, slice.length - (slice.length % 4));
    }
    if (!slice) return null;
    const bin = atob(slice);
    if (
      (bin.length >= 4 &&
        bin.charCodeAt(0) === 0x50 &&
        bin.charCodeAt(1) === 0x4b &&
        bin.charCodeAt(2) === 0x03 &&
        bin.charCodeAt(3) === 0x04) ||
      (bin.length >= 2 && bin.charCodeAt(0) === 0x1f && bin.charCodeAt(1) === 0x8b)
    ) {
      return bin;
    }
  } catch {
    return null;
  }
  return null;
}

export async function decodeBoundedGzipTsvFromBase64(
  rawBody: unknown,
  maxUncompressedBytes = 2 * 1024 * 1024,
): Promise<string | null> {
  if (typeof rawBody !== 'string') return null;
  const clean = rawBody.trim();
  if (!clean) return null;
  let bytes: Uint8Array;
  try {
    bytes = decodeBase64Bytes(clean);
  } catch {
    return null;
  }
  if (bytes.byteLength < 2 || bytes[0] !== 0x1f || bytes[1] !== 0x8b) {
    return null;
  }
  if (typeof DecompressionStream !== 'function') {
    return null;
  }

  const maxBytes = Math.max(1024, Math.min(2 * 1024 * 1024, Math.floor(maxUncompressedBytes)));
  const chunkSize = 16_384;
  let offset = 0;
  let cancelled = false;
  const source = new ReadableStream<Uint8Array>({
    pull(controller) {
      if (cancelled || offset >= bytes.byteLength) {
        if (!cancelled) {
          try {
            controller.close();
          } catch {
            // ignore
          }
        }
        return;
      }
      const end = Math.min(bytes.byteLength, offset + chunkSize);
      controller.enqueue(bytes.subarray(offset, end));
      offset = end;
    },
    cancel() {
      cancelled = true;
    },
  });
  const decompressed = source.pipeThrough(
    new DecompressionStream('gzip') as unknown as TransformStream<Uint8Array, Uint8Array>,
  );
  const reader = decompressed.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: false });
  const lines: string[] = [];
  let totalOutBytes = 0;
  let pending = '';
  let hitLimitOrTruncated = false;
  try {
    while (totalOutBytes < maxBytes) {
      const { value, done } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
      const remaining = maxBytes - totalOutBytes;
      const slice = value.byteLength > remaining ? value.subarray(0, remaining) : value;
      if (value.byteLength > remaining) {
        hitLimitOrTruncated = true;
      }
      totalOutBytes += slice.byteLength;
      pending += decoder.decode(slice, { stream: true });
      let nlIdx = pending.indexOf('\n');
      while (nlIdx >= 0) {
        lines.push(pending.slice(0, nlIdx));
        pending = pending.slice(nlIdx + 1);
        nlIdx = pending.indexOf('\n');
      }
      if (totalOutBytes >= maxBytes) {
        hitLimitOrTruncated = true;
        cancelled = true;
        await reader.cancel().catch(() => undefined);
        break;
      }
    }
  } catch {
    hitLimitOrTruncated = true;
  } finally {
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
  }
  pending += decoder.decode();
  if (!hitLimitOrTruncated && pending.length > 0) {
    lines.push(pending);
  }
  if (lines.length === 0) {
    return pending.trim().length > 0 ? pending : null;
  }
  return `${lines.join('\n')}\n`;
}

export async function decodeWireItemBodyText(
  item: Record<string, unknown> | undefined,
  twinId?: string,
): Promise<{ rawBodyStr: string; decodedFromBase64: boolean }> {
  if (!item) return { rawBodyStr: '', decodedFromBase64: false };
  if (item.bodyEncoding === 'base64') {
    const special =
      twinId === 'imdb-datasets'
        ? await decodeBoundedGzipTsvFromBase64(item.body)
        : twinId === 'cms-price-transparency'
          ? decodeBase64ArchiveMagicPrefix(item.body)
          : null;
    const decoded = special ?? decodeBase64TextWireBody(item.body, item.contentType);
    if (decoded !== null) {
      return { rawBodyStr: decoded, decodedFromBase64: true };
    }
    return { rawBodyStr: '', decodedFromBase64: false };
  }
  return {
    rawBodyStr: typeof item.body === 'string' ? item.body : '',
    decodedFromBase64: false,
  };
}

export function classifyWireErrorItemWaf(
  item: Record<string, unknown> | undefined,
  options?: { skipPaymentRequired?: boolean },
): { rawErrBody: string; errWaf: WafClassification | null } {
  const rawErrBody = typeof item?.body === 'string' && item.bodyEncoding !== 'base64' ? item.body : '';
  if (options?.skipPaymentRequired && (item?.status === 402 || item?.outcome === 'payment_required')) {
    return { rawErrBody, errWaf: null };
  }
  const errItemHeaders =
    item?.headers && typeof item.headers === 'object' && !Array.isArray(item.headers)
      ? (item.headers as Record<string, string | undefined>)
      : undefined;
  const errWaf =
    (item?.waf && typeof item.waf === 'object' ? (item.waf as WafClassification) : null) ??
    classifyWafAndChallenge({
      status: typeof item?.status === 'number' ? item.status : 0,
      ...(errItemHeaders ? { headers: errItemHeaders } : {}),
      rawBody: rawErrBody,
    });
  return { rawErrBody, errWaf };
}

export function selectRawBodyForContentState(params: {
  rawBodyStr: string;
  contentType?: unknown;
  status: number;
  isHtml: boolean;
  isPdf: boolean;
  isOriginMarkdown?: boolean;
  isAuthoritativeAdapter?: boolean;
}): string | undefined {
  const { rawBodyStr, contentType, status, isHtml, isPdf, isOriginMarkdown = false, isAuthoritativeAdapter = false } = params;
  if (isAuthoritativeAdapter && status >= 200 && status < 300) {
    return undefined;
  }
  let withoutBom = rawBodyStr;
  while (withoutBom.startsWith('\ufeff')) {
    withoutBom = withoutBom.slice(1);
  }
  if (isHtml) return withoutBom;
  if (isPdf || isOriginMarkdown || rawBodyStr.length === 0) return undefined;
  const rawCtLower = typeof contentType === 'string' ? contentType.toLowerCase() : '';
  const trimmed = withoutBom.trimStart();
  const prefix = trimmed.slice(0, 1);
  const isJsonOrXml =
    rawCtLower.includes('json') ||
    rawCtLower.includes('xml') ||
    prefix === '{' ||
    prefix === '[' ||
    prefix === '<' ||
    trimmed.startsWith('])}while(1);') ||
    trimmed.startsWith(")]}'");
  return isJsonOrXml ? trimmed.slice(0, 65_536) : undefined;
}

export function sliceToPolicyMaxFetchBytes(raw: string, maxFetchBytes?: number): string {
  if (!maxFetchBytes || maxFetchBytes <= 0 || raw.length <= maxFetchBytes) return raw;
  let end = maxFetchBytes;
  const last = raw.charCodeAt(end - 1);
  if (last >= 0xd800 && last <= 0xdbff) end--;
  return raw.slice(0, end);
}
