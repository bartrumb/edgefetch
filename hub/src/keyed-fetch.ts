/**
 * Sends a request with an API key. The key goes to the API's own origin only: a redirect is an error, and the key and
 * every other secret are removed from what comes back.
 */

import { isSafePublicHttpsUrl } from './mcp-registry';
import { redactUrl } from './otlp-export';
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
  /** The address of whoever the key belongs to. Only an API that wants it gets it. */
  keyOwner?: string;
  /** Optional operator-configured fallback User-Agent. */
  userAgent?: string;
  /** Optional original page URL whose robots.txt must also allow fetching before calling a keyed twin API. */
  robotsPageUrl?: string;
  maxBytes?: number;
  timeoutMs?: number;
}

/** `finalUrl` never holds the key. */
export type KeyedReply =
  | { ok: true; status: number; contentType: string; body: string; finalUrl: string; truncated: boolean }
  | { ok: false; status: number; error: string; message: string; blockedBy?: string };

const refuse = (status: number, error: string, message: string, blockedBy?: string): KeyedReply =>
  blockedBy ? { ok: false, status, error, message, blockedBy } : { ok: false, status, error, message };

/** Resolves the operator-configured fallback User-Agent from worker env bindings. */
export function resolveOperatorUserAgent(env: unknown): string | undefined {
  if (!env || typeof env !== 'object') return undefined;
  const rec = env as Record<string, unknown>;
  for (const key of ['USER_AGENT', 'EDGEFETCH_USER_AGENT'] as const) {
    const val = rec[key];
    if (typeof val === 'string' && val.trim()) return val.trim();
  }
  return undefined;
}

export async function fetchWithOfficialApiKey(params: KeyedRequest): Promise<KeyedReply> {
  const { secrets: secretHeaders } = callCoreWasm<{ secrets: string[] }>('official_api_sensitive_headers', { headers: params.extraHeaders });
  const secrets = [params.apiKey, ...secretHeaders, ...(params.extraSecrets ?? [])];

  const target = isSafePublicHttpsUrl(params.url, params.selfHost);
  if (!target.ok) return refuse(400, 'invalid_url', scrubSecretFromText(target.reason, secrets));
  const { url } = target;
  const rules = callCoreWasm<KeyedRules>('official_api_rules', {
    url: url.toString(),
    keyOwner: params.keyOwner,
    userAgent: params.userAgent,
    timeoutMs: params.timeoutMs,
    maxBytes: params.maxBytes,
  });
  const { timeoutMs } = rules;

  const release = await lockHost(rules.host);
  try {
    const fetchFn = params.fetchFn ?? fetch;
    const startedAt = Date.now();
    const robotsDeadline = startedAt + Math.min(timeoutMs, 5_000);
    if (params.robotsPageUrl) {
      const pageParsed = isSafePublicHttpsUrl(params.robotsPageUrl, params.selfHost);
      if (!pageParsed.ok) return refuse(400, 'invalid_url', scrubSecretFromText(pageParsed.reason, secrets));
      const pageRobots = await checkRobotsTxt(pageParsed.url, rules.userAgent, fetchFn, robotsDeadline, params.selfHost ?? '');
      if (!pageRobots.allowed) {
        return refuse(
          422,
          pageRobots.dnsNotFound ? 'dns_not_found' : 'robots_page_disallowed',
          scrubSecretFromText(pageRobots.reason, secrets),
          pageRobots.dnsNotFound ? undefined : 'robots_page',
        );
      }
    }
    const robots = await checkRobotsTxt(url, rules.userAgent, fetchFn, robotsDeadline, params.selfHost ?? '');
    if (!robots.allowed) {
      return refuse(422, robots.dnsNotFound ? 'dns_not_found' : 'robots_disallowed', scrubSecretFromText(robots.reason, secrets));
    }
    const remainingMs = timeoutMs - (Date.now() - startedAt);
    if (remainingMs <= 0) {
      return refuse(504, 'upstream_timeout', 'Official API request timed out during robots.txt check');
    }
    await waitForTurn(rules, params.sleepFn);

    const signal = AbortSignal.timeout(remainingMs);
    try {
      const reply = await send(url, params, rules.userAgent, fetchFn, signal);
      if (!reply) return callCoreWasm<KeyedReply>('official_api_error', { kind: 'origin_pin_mismatch' });
      if (reply.status >= 300 && reply.status < 400) return await refuseRedirect(reply, url);
      return await readReply(reply, url, rules.maxBytes, signal, secrets);
    } catch (e) {
      return refuse(502, 'upstream_fetch_failed', scrubSecretFromText(e instanceof Error ? e.message : String(e), secrets));
    } finally {
      recordKeyedFetch(rules.host, Date.now());
    }
  } finally {
    release();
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

/** Following a redirect could take the key to another server. */
async function refuseRedirect(reply: Response, url: URL): Promise<KeyedReply> {
  await reply.body?.cancel().catch(() => undefined);
  const { code, message } = callCoreWasm<{ code: string; message: string }>('official_api_redirect', {
    from: url.toString(), location: reply.headers.get('location') ?? '',
  });
  return refuse(403, code, message);
}

async function readReply(reply: Response, url: URL, maxBytes: number, signal: AbortSignal, secrets: string[]): Promise<KeyedReply> {
  const finalUrl = redactUrl(url.toString());
  const { text, truncated } = await readLimitedText(reply.body, maxBytes, signal);
  const { status } = reply;
  if (!reply.ok) {
    return callCoreWasm<KeyedReply>('official_api_error', { kind: 'upstream_http', status, finalUrl, secrets });
  }
  // Some APIs repeat the key in their reply, for example in the address of the next page.
  const body = redactSecretsInBody(text, secrets);
  return { ok: true, status, contentType: reply.headers.get('content-type') ?? 'application/json', body, finalUrl, truncated };
}

/** Reads up to `maxBytes`. A reply cut off by the signal is an error, not a shorter reply. */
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
    for (;;) {
      const { value, done } = await reader.read();
      signal.throwIfAborted();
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

/** `extract.KeyedRequestRules`. */
interface KeyedRules {
  host: string;
  userAgent: string;
  pauseMs: number;
  oneAtATime: boolean;
  timeoutMs: number;
  maxBytes: number;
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

async function waitForTurn(rules: KeyedRules, sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))): Promise<void> {
  const last = lastKeyedFetchAt.get(rules.host);
  const pauseMs = Math.max(1000, rules.pauseMs);
  if (last === undefined) return;
  const waitMs = last + pauseMs - Date.now();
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
  if (!body || secrets.length === 0) return body;
  const meta = { secrets };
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
  const input = text.length > REDACT_CHUNK_CHARS ? redactSecretsInBody(text, secrets).slice(0, REDACT_BOUNDARY_CHARS) : text;
  return callCoreWasmRawString('scrub_secrets_from_text', { secrets }, input);
}
