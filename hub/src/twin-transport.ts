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
import { findRegisteredAdapterById, type SiteExtractorTwin, type TwinFormattedDoc } from './extractors/registry';
import { isSafePublicHttpsUrl } from './mcp-registry';
import {
  decodeBase64TextWireBody,
  getProcessHostLastFetchAt,
  recordProcessHostFetch,
  validatePublicHttpsTargetUrl,
} from './overflow';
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

/**
 * Asks the node to run the page's site adapter itself when the feed is over `maxBytes` (Go `crawl.SiteDocSpec`). The
 * node streams the feed to disk and returns the finished document; a node without the feature ignores the field.
 */
export type NodeSiteDocRequest = { pageUrl: string; source?: 'ats'; allowPageKeyTwins?: boolean };

/** The document a node built from an over-budget feed, or null unless it came from the adapter the hub resolved. */
export function readNodeSiteDoc<T extends { markdown: string }>(
  item: Record<string, unknown> | undefined,
  adapterId: string,
): T | null {
  if (!item || item.outcome !== 'ok' || item.siteDocAdapter !== adapterId) return null;
  const doc = item.siteDoc as T | null | undefined;
  return doc && typeof doc === 'object' && typeof doc.markdown === 'string' && doc.markdown.trim() ? doc : null;
}

export function buildTwinHubRequestSpec(params: {
  requestId: string;
  twin: TwinTransportDescriptor;
  fallbackUaProfile?: string;
  includeExplicitMaxBytes?: boolean;
  siteDoc?: NodeSiteDocRequest;
}): Record<string, unknown> {
  const { requestId, twin, fallbackUaProfile, includeExplicitMaxBytes = false, siteDoc } = params;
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
    ...(siteDoc ? { siteDoc } : {}),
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

/** Whether a node's item is a bot challenge, including one an older node reported under another outcome. */
export function isChallengeWireItem(item: Record<string, unknown> | undefined, rawBody?: string): boolean {
  if (!item) return false;
  if (item.outcome === 'challenge' || (item.waf && typeof item.waf === 'object')) return true;
  const body = rawBody ?? (typeof item.body === 'string' ? item.body : '');
  if (item.outcome === 'ok' && !/^\s*</.test(body)) return false; // a successful API document, not an HTML page
  return Boolean(classifyWireErrorItemWaf(rawBody === undefined ? item : { ...item, body: rawBody, bodyEncoding: 'utf-8' }).errWaf);
}

/**
 * Whether an adapter endpoint said that the entry does not exist (decided in Go). The page itself is then not fetched.
 * A 200 error document that Go counts as such an answer is rewritten on `item` to the status and outcome Go reports.
 */
export function isTwinNotFoundAnswer(
  item: Record<string, unknown> | undefined,
  twin: Pick<SiteExtractorTwin, 'notFoundText'>,
  rawBody: string,
): boolean {
  if (!twin.notFoundText || !item || typeof item.status !== 'number') return false;
  const verdict = callCoreWasm<{ final?: boolean; status?: number; outcome?: string }>('twin_not_found_answer', {
    status: item.status,
    body: rawBody,
    notFoundText: twin.notFoundText,
  });
  if (verdict.final !== true) return false;
  if (typeof verdict.status === 'number') item.status = verdict.status;
  if (typeof verdict.outcome === 'string') item.outcome = verdict.outcome;
  return true;
}

/**
 * A bot challenge is final. When a page's adapter endpoint is on the page's own host (ignoring `www.`), its challenge
 * also covers the page, so the page itself is not fetched or rendered afterwards.
 */
export function isFinalTwinChallenge(
  item: Record<string, unknown> | undefined,
  fetchUrl: string,
  pageUrl: string,
  rawBody?: string,
): boolean {
  const hostOf = (u: string): string => {
    try {
      return new URL(u).hostname.toLowerCase().replace(/^www\./, '');
    } catch {
      return '';
    }
  };
  const host = hostOf(fetchUrl);
  return host !== '' && host === hostOf(pageUrl) && isChallengeWireItem(item, rawBody);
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

export async function fetchNostrRelayNip01Events(params: {
  url: string;
  selfHost?: string;
  timeoutMs?: number;
  maxBytes?: number;
  maxEvents?: number;
  webSocketFactory?: (wssUrl: string) => WebSocket;
}): Promise<
  | { ok: true; wssUrl: string; subId: string; frames: string[]; events: unknown[] }
  | { ok: false; reason: string; events: [] }
> {
  const safe = isSafePublicHttpsUrl(params.url, params.selfHost);
  if (!safe.ok) {
    return { ok: false, reason: safe.reason, events: [] };
  }
  const timeoutMs = Math.min(5_000, Math.max(100, Math.floor(params.timeoutMs ?? 5_000)));
  const maxBytes = Math.min(512 * 1024, Math.max(1024, Math.floor(params.maxBytes ?? 512 * 1024)));
  const maxEvents = Math.min(20, Math.max(1, Math.floor(params.maxEvents ?? 20)));
  const subId = `ef-${crypto.randomUUID().slice(0, 12)}`;
  const plan = callCoreWasm<{
    ok: boolean;
    reason?: string;
    wssUrl?: string;
    reqFrame?: string;
    closeFrame?: string;
  }>('nostr_prepare_nip01', {
    url: params.url,
    ...(params.selfHost ? { selfHost: params.selfHost } : {}),
    subId,
    maxEvents,
  });
  if (!plan.ok || !plan.wssUrl || !plan.reqFrame || !plan.closeFrame) {
    return { ok: false, reason: plan.reason || 'invalid_nostr_url', events: [] };
  }

  let ws: WebSocket | null = null;
  try {
    ws = params.webSocketFactory
      ? params.webSocketFactory(plan.wssUrl)
      : typeof globalThis.WebSocket === 'function'
        ? new globalThis.WebSocket(plan.wssUrl)
        : null;
  } catch {
    ws = null;
  }
  if (!ws) {
    return { ok: false, reason: 'websocket_unavailable', events: [] };
  }

  const encoder = new TextEncoder();
  const frames: string[] = [];
  let eventFramesSeen = 0;
  let totalBytes = 0;
  const eosePrefix = `["EOSE","${subId}"`;
  const closedPrefix = `["CLOSED","${subId}"`;
  const eventPrefix = `["EVENT","${subId}"`;

  await new Promise<void>((resolve) => {
    let settled = false;
    let sentClose = false;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (!sentClose && ws && ws.readyState === 1) {
        sentClose = true;
        try {
          ws.send(plan.closeFrame!);
        } catch {
          // ignore
        }
      }
      if (ws && (ws.readyState === 0 || ws.readyState === 1)) {
        try {
          ws.close(1000);
        } catch {
          // ignore
        }
      }
      resolve();
    };
    const timer = setTimeout(finish, timeoutMs);

    const onOpen = () => {
      if (settled || !ws) return;
      try {
        ws.send(plan.reqFrame!);
      } catch {
        finish();
      }
    };
    const onMessage = (ev: { data?: unknown }) => {
      if (settled) return;
      const data = ev?.data;
      let msgBytes = 0;
      let text = '';
      if (typeof data === 'string') {
        msgBytes = encoder.encode(data).byteLength;
        text = data;
      } else if (data instanceof ArrayBuffer) {
        msgBytes = data.byteLength;
        text = new TextDecoder().decode(data);
      } else if (ArrayBuffer.isView(data)) {
        msgBytes = data.byteLength;
        text = new TextDecoder().decode(data);
      }
      totalBytes += msgBytes;
      if (totalBytes > maxBytes) {
        finish();
        return;
      }
      if (!text) return;
      const compact = text.replace(/\s+/g, '');
      if (compact.startsWith(eosePrefix)) {
        finish();
        return;
      }
      if (compact.startsWith(closedPrefix)) {
        sentClose = true;
        finish();
        return;
      }
      if (frames.length < maxEvents * 2 + 8) {
        frames.push(text);
        if (compact.startsWith(eventPrefix)) {
          eventFramesSeen++;
          if (eventFramesSeen >= maxEvents) {
            finish();
          }
        }
      } else {
        finish();
      }
    };

    if (typeof ws.addEventListener === 'function') {
      ws.addEventListener('open', onOpen);
      ws.addEventListener('message', onMessage as EventListener);
      ws.addEventListener('error', finish);
      ws.addEventListener('close', finish);
    } else {
      ws.onopen = onOpen;
      ws.onmessage = onMessage as (ev: MessageEvent) => void;
      ws.onerror = finish;
      ws.onclose = finish;
    }
    if (ws.readyState === 1) {
      onOpen();
    }
  });

  const parsedEvents =
    frames.length > 0
      ? (callCoreWasm<{ events?: unknown[] }>('nostr_format_nip01', { subId, frames, maxEvents }).events ?? [])
      : [];
  return { ok: true, wssUrl: plan.wssUrl, subId, frames, events: parsedEvents };
}

export async function runNostrNip11AndNip01AfterHubFetch(params: {
  normalizedUrl: string;
  nip11Url: string;
  nostrHost: string;
  twinId: string;
  twinItem: Record<string, unknown> | undefined;
  twinMinIntervalMs: number;
  selfHost?: string;
  sleepFn: (ms: number) => Promise<void>;
  webSocketFactory?: (wssUrl: string) => WebSocket;
}): Promise<{ trusted: boolean; formatted: TwinFormattedDoc | null }> {
  const { normalizedUrl, nip11Url, nostrHost, twinId, twinItem, twinMinIntervalMs, selfHost, sleepFn, webSocketFactory } = params;
  const nip11Raw =
    typeof twinItem?.body === 'string' && twinItem.bodyEncoding !== 'base64' ? twinItem.body : '';
  const trusted =
    Boolean(twinItem && twinItem.outcome === 'ok') &&
    isTrustedTwinRedirectUrl(twinId, nip11Url, twinItem!, selfHost) &&
    !isTwinRedirectedToErrorPage(nip11Url, twinItem);
  if (!twinItem || twinItem.outcome !== 'ok' || !trusted) {
    return { trusted, formatted: null };
  }
  if (twinMinIntervalMs > 0) {
    const prevDone = getProcessHostLastFetchAt(nostrHost);
    if (prevDone !== undefined) {
      const wait = prevDone + twinMinIntervalMs - Date.now();
      if (wait > 0) {
        await sleepFn(wait);
      }
    }
  }
  const wsRes = await fetchNostrRelayNip01Events({
    url: normalizedUrl,
    selfHost,
    timeoutMs: 5_000,
    maxBytes: 512 * 1024,
    maxEvents: 20,
    webSocketFactory,
  });
  if (twinMinIntervalMs > 0 && getProcessHostLastFetchAt(nostrHost) !== undefined) {
    recordProcessHostFetch(nostrHost, Date.now());
  }
  const fmtRes = callCoreWasm<{ ok: boolean; doc?: TwinFormattedDoc }>('nostr_format_nip01', {
    origUrl: normalizedUrl,
    relayUrl: nip11Url,
    subId: wsRes.ok ? wsRes.subId : '',
    nip11Raw,
    frames: wsRes.ok ? wsRes.frames : [],
    maxEvents: 20,
  });
  return { trusted: true, formatted: fmtRes.ok && fmtRes.doc ? fmtRes.doc : null };
}
