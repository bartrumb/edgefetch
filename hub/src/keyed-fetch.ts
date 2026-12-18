/**
 * Sends a request with an API key. The key goes to the API's own origin only: a redirect is an error, and the key and
 * every other secret are removed from what comes back.
 */

import { DEFAULT_EDGEFETCH_UA, isValidUserAgentHeaderValue, resolveAdapterPolicyForUrl, resolveUserAgentProfile } from './adapter-policy';
import { isSafePublicHttpsUrl } from './mcp-registry';
import { sanitizeErrorMessageForSpan, sanitizeUrlForSpan } from './otel';
import { checkRobotsTxt } from './robots';
import { callCoreWasm, callCoreWasmRawString } from './wasm-bridge';

/** Where a key goes in a request. */
export interface OfficialApiKeyInjection {
  kind: 'header' | 'query';
  name: string;
  prefix?: string;
}

export interface KeyedRequest {
  url: string;
  apiKey: string;
  injection: OfficialApiKeyInjection;
  method?: 'GET' | 'POST' | 'PUT';
  body?: string;
  contentType?: string;
  accept?: string;
  extraHeaders?: Record<string, string>;
  /** Secrets besides the key and the sensitive headers, to remove from the reply. */
  extraSecrets?: readonly string[];
  fetchFn?: typeof fetch;
  sleepFn?: (ms: number) => Promise<void>;
  selfHost?: string;
  userAgent?: string;
  maxBytes?: number;
  timeoutMs?: number;
}

/** `finalUrl` never holds the key. */
export type KeyedReply =
  | { ok: true; status: number; contentType: string; body: string; finalUrl: string; truncated: boolean }
  | { ok: false; status: number; error: string; message: string };

const refuse = (status: number, error: string, message: string): KeyedReply => ({ ok: false, status, error, message });

const clamp = (value: number, min: number, max: number) => Math.min(max, Math.max(min, Math.floor(value)));

export async function fetchWithOfficialApiKey(params: KeyedRequest): Promise<KeyedReply> {
  const timeoutMs = clamp(params.timeoutMs ?? 15_000, 500, 30_000);
  const { secrets: secretHeaders } = callCoreWasm<{ secrets: string[] }>('official_api_sensitive_headers', { headers: params.extraHeaders });
  const secrets = [params.apiKey, ...secretHeaders, ...(params.extraSecrets ?? [])];

  const target = isSafePublicHttpsUrl(params.url, params.selfHost);
  if (!target.ok) return refuse(400, 'invalid_url', scrubSecretFromText(target.reason, secrets));
  const { url } = target;
  const rules = hostRules(url, params.userAgent);

  const release = rules.oneAtATime ? await lockHost(rules.host) : undefined;
  try {
    const fetchFn = params.fetchFn ?? fetch;
    const robots = await checkRobotsTxt(url, rules.userAgent, fetchFn, Date.now() + Math.min(timeoutMs, 10_000), params.selfHost ?? '');
    if (!robots.allowed) {
      return refuse(422, robots.dnsNotFound ? 'dns_not_found' : 'robots_disallowed', scrubSecretFromText(robots.reason, secrets));
    }
    await waitForTurn(rules, params.sleepFn);

    const signal = AbortSignal.timeout(timeoutMs);
    let reply: Response | null;
    try {
      reply = await send(url, params, rules.userAgent, fetchFn, signal);
    } catch (e) {
      return refuse(502, 'upstream_fetch_failed', scrubSecretFromText(e instanceof Error ? e.message : String(e), secrets));
    } finally {
      if (rules.pauseMs > 0) recordKeyedFetch(rules.host, Date.now());
    }
    if (!reply) return refuse(403, 'origin_pin_mismatch', 'API key fetch origin mismatch');
    if (reply.status >= 300 && reply.status < 400) return await refuseRedirect(reply, url);
    return await readReply(reply, url, clamp(params.maxBytes ?? 2 * 1024 * 1024, 1024, 8 * 1024 * 1024), signal, secrets);
  } finally {
    release?.();
  }
}

/** Sends the request with the key in place, or returns null if that would leave the API's origin. */
async function send(url: URL, params: KeyedRequest, userAgent: string, fetchFn: typeof fetch, signal: AbortSignal): Promise<Response | null> {
  const { apiKey, injection, method = 'GET', contentType, accept, extraHeaders, body } = params;
  const request = callCoreWasm<{ ok: boolean; outboundUrl?: string; headers?: Record<string, string> }>('official_api_request', {
    url: url.toString(),
    pinnedOrigin: url.origin,
    apiKey,
    injection,
    method,
    contentType,
    accept,
    userAgent,
    extraHeaders,
  });
  if (!request.ok || !request.outboundUrl || !request.headers || new URL(request.outboundUrl).origin !== url.origin) return null;
  return fetchFn(request.outboundUrl, {
    method,
    headers: new Headers(request.headers),
    ...(method !== 'GET' && body !== undefined ? { body } : {}),
    redirect: 'manual',
    signal,
  });
}

/** Following a redirect could take the key, in a header or in the address, to another server. */
async function refuseRedirect(reply: Response, url: URL): Promise<KeyedReply> {
  await reply.body?.cancel().catch(() => undefined);
  const location = reply.headers.get('location')?.trim();
  const next = location ? URL.parse(location, url.toString()) : url;
  return next?.origin === url.origin
    ? refuse(403, 'redirect_blocked', 'Blocked 3xx redirect on authenticated official API request (origin-pinned).')
    : refuse(403, 'cross_origin_redirect_blocked', 'Blocked cross-origin 3xx redirect on authenticated official API request.');
}

async function readReply(reply: Response, url: URL, maxBytes: number, signal: AbortSignal, secrets: string[]): Promise<KeyedReply> {
  const finalUrl = sanitizeUrlForSpan(url.toString());
  const { text, truncated } = await readLimitedText(reply.body, maxBytes, signal);
  const { status } = reply;
  if (!reply.ok) {
    return refuse(status, `upstream_http_${status}`, scrubSecretFromText(`Official API returned HTTP ${status} for ${finalUrl}`, secrets));
  }
  // Some APIs repeat the key in their reply, for example in the address of the next page.
  const body = redactSecretsInBody(text, secrets);
  return { ok: true, status, contentType: reply.headers.get('content-type') ?? 'application/json', body, finalUrl, truncated };
}

/** Reads up to `maxBytes`, or what arrived before the signal aborted. */
async function readLimitedText(
  body: ReadableStream<Uint8Array> | null,
  maxBytes: number,
  signal: AbortSignal,
): Promise<{ text: string; truncated: boolean }> {
  if (!body) return { text: '', truncated: false };
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let text = '';
  let left = maxBytes;
  try {
    while (!signal.aborted) {
      const { value, done } = await reader.read();
      if (done) break;
      text += decoder.decode(value.subarray(0, left), { stream: true });
      left -= value.byteLength;
      if (left < 0) {
        await reader.cancel().catch(() => undefined);
        break;
      }
    }
  } finally {
    reader.releaseLock();
  }
  return { text: text + decoder.decode(), truncated: left < 0 };
}

// One keyed request at a time, with a pause between them, for hosts whose policy asks for it.

interface HostRules {
  host: string;
  userAgent: string;
  pauseMs: number;
  oneAtATime: boolean;
}

function hostRules(url: URL, userAgent: string | undefined): HostRules {
  const policy = resolveAdapterPolicyForUrl(url.toString());
  const pauseMs = Math.max(0, policy.minIntervalMs ?? 0);
  // USAJOBS wants the address of the key's owner as the user agent.
  const isOwnersAddress = (policy.adapterId === 'usajobs' || policy.userAgentProfile === 'usajobs') && isValidUserAgentHeaderValue(userAgent ?? '');
  return {
    host: url.hostname.toLowerCase().replace(/\.+$/, ''),
    userAgent: isOwnersAddress && userAgent ? userAgent.trim() : resolveUserAgentProfile(policy.userAgentProfile, userAgent ?? DEFAULT_EDGEFETCH_UA),
    pauseMs,
    oneAtATime: policy.maxConcurrent === 1 || pauseMs > 0,
  };
}

const MAX_TRACKED_HOSTS = 512;
const lastKeyedFetchAt = new Map<string, number>();
const hostLocks = new Map<string, Promise<void>>();

async function lockHost(host: string): Promise<() => void> {
  const previous = hostLocks.get(host);
  let resolve!: () => void;
  const promise = new Promise<void>((r) => {
    resolve = r;
  });
  hostLocks.set(host, promise);
  await previous;
  return () => {
    resolve();
    if (hostLocks.get(host) === promise) hostLocks.delete(host);
  };
}

async function waitForTurn(rules: HostRules, sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))): Promise<void> {
  const last = lastKeyedFetchAt.get(rules.host);
  if (rules.pauseMs === 0 || last === undefined) return;
  const waitMs = last + rules.pauseMs - Date.now();
  if (waitMs > 0) await sleep(waitMs);
}

function recordKeyedFetch(host: string, atMs: number): void {
  if (lastKeyedFetchAt.size >= MAX_TRACKED_HOSTS && !lastKeyedFetchAt.has(host)) {
    const oldest = lastKeyedFetchAt.keys().next().value;
    if (oldest !== undefined) lastKeyedFetchAt.delete(oldest);
  }
  lastKeyedFetchAt.set(host, atMs);
}

const REDACT_CHUNK_CHARS = 1_000_000;
const REDACT_BOUNDARY_CHARS = 6_144;

/**
 * Replaces every secret in a reply with `[redacted]`, also where it is URL-encoded. Go takes a limited amount of text at
 * a time, so a long body goes in chunks, and the text around each cut is checked for a secret that the cut would split.
 */
export function redactSecretsInBody(body: string, secrets: readonly string[]): string {
  const meta = { secrets: secrets.filter((s) => s && s.length >= 4) };
  if (!body || meta.secrets.length === 0) return body;
  const redact = (text: string) => callCoreWasmRawString('redact_secrets_in_body', meta, text);
  let out = '';
  let pos = 0;
  while (pos < body.length) {
    let end = Math.min(body.length, pos + REDACT_CHUNK_CHARS);
    if (end < body.length) {
      const last = body.charCodeAt(end - 1);
      if (last >= 0xd800 && last <= 0xdbff) end--;
      const from = Math.max(pos, end - REDACT_BOUNDARY_CHARS);
      const to = Math.min(body.length, end + REDACT_BOUNDARY_CHARS);
      const around = body.slice(from, to);
      const redacted = redact(around);
      if (redacted !== around) {
        if (from > pos) out += redact(body.slice(pos, from));
        out += redacted;
        pos = to;
        continue;
      }
    }
    out += redact(body.slice(pos, end));
    pos = end;
  }
  return out;
}

export function scrubSecretFromText(text: string, secrets: readonly string[]): string {
  return redactSecretsInBody(sanitizeErrorMessageForSpan(redactSecretsInBody(text, secrets)), secrets);
}
