/**
 * Test-only stand-in for a connected crawler node.
 *
 * The hub never requests a site itself: every page goes to a node. Suites that drive the whole hub pipeline without a
 * real node use this fetch executor, which answers a fetch call the way a node does (robots.txt, redirects, limits)
 * over a stubbed `fetchFn`. Nothing under `src/` may import it.
 */
import { resolveAdapterPolicyForUrl, resolveUserAgentProfile } from '../../src/adapter-policy';
import { parseExactRetryAfterMs, recomputeSummary, type CrawlResultItem } from '../../src/agent-hub';
import { signOutboundBotHeaders } from '../support/bot-auth.ts';
import { filterSafeResponseHeaders } from '../../src/framework-detect';
import { getActiveRequestTracer } from '../../src/otel';
import {
  DNS_NOT_FOUND_MESSAGE,
  MARKDOWN_FOR_AGENTS_ACCEPT,
  MAX_REDIRECT_HOPS,
  ROBOTS_UNREACHABLE_CACHE_MAX_MS,
  SCHEME_DOWNGRADE_BLOCKED_INFO,
  SSRF_BLOCKED_INFO,
  acquireOverflowHostLock,
  encodeBodyForWire,
  fetchOverflowRobots,
  getProcessHostLastFetchAt,
  hasBinaryControlBytes,
  isDisallowedOverflowUrl,
  isDnsNotFoundError,
  isHostInAllowlist,
  isRobotsAllowed,
  isSafePublicHostname,
  isSchemeDowngradeError,
  isSsrfBlockedError,
  readBoundedBytes,
  recordProcessHostFetch,
  resetHostPacingForTests,
  scrubResolverIpFromError,
  validateCallRobotsPolicy,
  type ParsedRobots,
} from '../../src/overflow';
import { isPrintableAsciiHeaderValue } from '../support/overflow.ts';
import { appendAdapterPackTrace, getActiveAdapterPackSeq } from '../../src/pack-verify';
import { extractRobotsBypassHostsFromTrace } from '../../src/robots-bypass';
import { type RobotsBypassTraceStep } from '../support/robots-bypass.ts';
import { classifyWafAndChallenge } from '../../src/waf';
import { callCoreWasm } from '../../src/wasm-bridge';

const ROBOTS_CACHE_MIN_MS = 60_000;
const ROBOTS_CACHE_MAX_MS = 86_400_000;
const ROBOTS_CACHE_DEFAULT_MS = 3_600_000;
const PER_REQ_TIMEOUT_MS = 30_000;

const robotsCacheToken = (userAgent: string): string => userAgent.trim().toLowerCase().split(/[/ \t]/)[0]!;

const MAX_ROBOTS_CACHE_ENTRIES = 512;

const TRANSIENT_SOCKET_OR_TIMEOUT_RE =
  /fetch failed|the operation was aborted due to timeout|\btimed out\b|\btimeout\b|\beconnreset\b|\betimedout\b|\beconnrefused\b|\bepipe\b|\behostunreach\b|\benetunreach\b|socket hang up|connection reset|premature close|other side closed|\bund_err_/i;

function isRetryableTransientFetchError(err: unknown, scrubbedMsg: string): boolean {
  const errObj = err && typeof err === 'object' ? (err as { name?: unknown; code?: unknown; cause?: unknown }) : null;
  const causeObj =
    errObj?.cause && typeof errObj.cause === 'object'
      ? (errObj.cause as { code?: unknown; message?: unknown })
      : null;
  const errCode = typeof errObj?.code === 'string' ? errObj.code : '';
  const causeCode = typeof causeObj?.code === 'string' ? causeObj.code : '';
  const causeMsg = typeof causeObj?.message === 'string' ? scrubResolverIpFromError(causeObj.message) : '';
  const diag = [scrubbedMsg, errCode, causeCode, causeMsg].filter(Boolean).join(' ');
  if (
    isDnsNotFoundError(undefined, diag) ||
    isSsrfBlockedError(undefined, diag) ||
    isSchemeDowngradeError(undefined, diag) ||
    /maxseconds budget exhausted|robots\.txt|content-signal|disallowed/i.test(diag)
  ) {
    return false;
  }
  const errName = typeof errObj?.name === 'string' ? errObj.name : '';
  if (errName === 'TimeoutError' || errName === 'AbortError') {
    return true;
  }
  return TRANSIENT_SOCKET_OR_TIMEOUT_RE.test(diag);
}

function overflowBytesToHex(buf: ArrayBuffer | Uint8Array): string {
  const view = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  let out = '';
  for (let i = 0; i < view.length; i++) out += view[i]!.toString(16).padStart(2, '0');
  return out;
}

function trimTrailingIncompleteUtf8(bytes: Uint8Array): Uint8Array {
  const n = bytes.byteLength;
  if (n === 0) return bytes;
  let i = n - 1;
  while (i >= 0 && n - i <= 3 && (bytes[i]! & 0xc0) === 0x80) {
    i--;
  }
  if (i < 0) return bytes;
  const b = bytes[i]!;
  let expectedLen = 1;
  if ((b & 0xe0) === 0xc0) expectedLen = 2;
  else if ((b & 0xf0) === 0xe0) expectedLen = 3;
  else if ((b & 0xf8) === 0xf0) expectedLen = 4;
  if (expectedLen > 1 && n - i < expectedLen) {
    return bytes.subarray(0, i);
  }
  return bytes;
}

const hubRobotsTtlCache = new Map<string, { entry: ParsedRobots; expiresAt: number }>();

function readCachedHubRobots(cacheKey: string, now: number): ParsedRobots | undefined {
  const hit = hubRobotsTtlCache.get(cacheKey);
  if (!hit) return undefined;
  if (now >= hit.expiresAt) {
    hubRobotsTtlCache.delete(cacheKey);
    return undefined;
  }
  return hit.entry;
}

function storeCachedHubRobots(cacheKey: string, entry: ParsedRobots, now: number): void {
  if (entry.doNotCacheShared) return;
  if (entry.unreachable && (entry.cacheTtlMs ?? ROBOTS_UNREACHABLE_CACHE_MAX_MS) <= 0) return;
  const clampedTtl = entry.unreachable
    ? Math.min(ROBOTS_UNREACHABLE_CACHE_MAX_MS, Math.max(1_000, entry.cacheTtlMs ?? ROBOTS_UNREACHABLE_CACHE_MAX_MS))
    : Math.min(ROBOTS_CACHE_MAX_MS, Math.max(ROBOTS_CACHE_MIN_MS, entry.cacheTtlMs ?? ROBOTS_CACHE_DEFAULT_MS));
  hubRobotsTtlCache.delete(cacheKey);
  hubRobotsTtlCache.set(cacheKey, { entry, expiresAt: now + clampedTtl });
  while (hubRobotsTtlCache.size > MAX_ROBOTS_CACHE_ENTRIES) {
    const oldest = hubRobotsTtlCache.keys().next().value;
    if (oldest === undefined) break;
    hubRobotsTtlCache.delete(oldest);
  }
}

const AUTO_KIND_ACCEPTABLE_CT_RE =
  /^(?:text\/[a-z0-9.+-]+|application\/(?:[a-z0-9.+-]*\+)?(?:json|xml)|application\/(?:xhtml\+xml|rss\+xml|atom\+xml|x-ndjson|yaml|x-yaml|csv|javascript|ecmascript))(?:[;\s]|$)/i;

const OVERFLOW_VALID_HEADER_NAME_RE = /^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$/;

const OVERFLOW_FORBIDDEN_EXACT_HEADERS = new Set([
  'host',
  'user-agent',
  'authorization',
  'cookie',
  'cookie2',
  'set-cookie',
  'connection',
  'keep-alive',
  'proxy-authenticate',
  'proxy-authorization',
  'proxy-connection',
  'te',
  'trailer',
  'transfer-encoding',
  'upgrade',
  'content-length',
  'via',
  'forwarded',
  'signature',
  'signature-input',
  'signature-agent',
]);

function isForbiddenOverflowCustomHeader(lower: string): boolean {
  if (OVERFLOW_FORBIDDEN_EXACT_HEADERS.has(lower)) return true;
  return (
    lower.startsWith('proxy-') ||
    lower.startsWith('sec-') ||
    lower.startsWith('cf-') ||
    lower.startsWith('x-forwarded-') ||
    lower.startsWith('x-real-ip')
  );
}

function readCallerHeaderCaseInsensitive(
  hdrs: Record<string, unknown> | undefined,
  targetNameLower: string,
): string | undefined {
  if (!hdrs || typeof hdrs !== 'object' || Array.isArray(hdrs)) return undefined;
  for (const [k, v] of Object.entries(hdrs)) {
    if (k.toLowerCase() === targetNameLower && isPrintableAsciiHeaderValue(v)) {
      return v.trim();
    }
  }
  return undefined;
}

export const MAX_OVERFLOW_BATCH_BYTES = 18 * 1024 * 1024; // 18 MiB aggregate batch cap across all requests (`Low`)

export function resetOverflowRobotsCacheForTests(): void {
  hubRobotsTtlCache.clear();
  resetHostPacingForTests();
}

export interface FakeNodeDeps {
  fetchFn?: typeof fetch;
  useSharedRobotsCache?: boolean;
  sleepFn?: (ms: number) => Promise<void>;
  bypassAllowlist?: string[];
  trace?: Record<string, string>;
  onBotAuthSigned?: () => void;
  botAuth?: {
    privateKey: string;
    directoryUrl?: string;
  };
}

export async function fakeNodeFetch(
  rawBody: string,
  userAgent: string,
  selfHost: string,
  deps: FakeNodeDeps = {},
): Promise<Response> {
  const fetchFn = deps.fetchFn ?? fetch;
  const useSharedRobotsCache = deps.useSharedRobotsCache ?? (deps.fetchFn === undefined);
  const sleepFn = deps.sleepFn ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const bypassAllowlist = deps.bypassAllowlist ?? [];
  let reportedBotAuthSigned = false;

  const started = Date.now();
  let call: {
    maxSeconds?: number;
    requests?: Array<{
      id?: string;
      url?: string;
      method?: string;
      requestBody?: string;
      contentType?: string;
      kind?: string;
      kindAuto?: boolean;
      accept?: string;
      acceptLanguage?: string;
      headers?: Record<string, unknown>;
      ifNoneMatch?: string;
      ifModifiedSince?: string;
      maxBytes?: number;
      allowTruncatedStream?: boolean;
      userAgentProfile?: string;
      minIntervalMs?: number;
      blockCrossOriginRedirects?: boolean;
    }>;
    options?: { includeBody?: boolean; maxBytes?: number; pauseMs?: number; timeoutMs?: number; respectRobots?: boolean; robots?: boolean };
  };
  try {
    call = JSON.parse(rawBody) as typeof call;
  } catch {
    return Response.json({ error: 'bad_json' }, { status: 400 });
  }

  const policy = validateCallRobotsPolicy(rawBody, bypassAllowlist);
  if (!policy.ok) {
    return Response.json({ error: policy.error, message: policy.message }, { status: 400 });
  }

  const maxSeconds = Math.min(300, Math.max(1, call.maxSeconds && call.maxSeconds > 0 ? call.maxSeconds : 60));
  const budgetDeadlineAt = started + maxSeconds * 1000;
  const perReqCapMs = Math.min(PER_REQ_TIMEOUT_MS, Math.max(500, call.options?.timeoutMs ?? PER_REQ_TIMEOUT_MS));

  const reqs = Array.isArray(call.requests) ? call.requests : [];
  const rawOptMaxBytes = call.options?.maxBytes;
  const maxBytes =
    typeof rawOptMaxBytes === 'number' && Number.isFinite(rawOptMaxBytes) && rawOptMaxBytes > 0
      ? Math.min(16 << 20, Math.max(1024, Math.floor(rawOptMaxBytes)))
      : 8 << 20;
  const includeBody = Boolean(call.options?.includeBody);
  const pauseMs = Math.min(30_000, Math.max(0, Math.floor(call.options?.pauseMs ?? 2000)));
  const callerWantsRobots = call.options?.respectRobots ?? call.options?.robots ?? true;
  const canonicalSelf = selfHost.toLowerCase().replace(/\.+$/, '');
  const uaCacheToken = robotsCacheToken(userAgent);

  const results: CrawlResultItem[] = [];
  const hostLastDone = new Map<string, number>();
  const robotsCache = new Map<string, ParsedRobots>();

  let aggregateBatchBytes = 0;
  for (const r of reqs) {
    const reqStart = Date.now();
    if (Date.now() >= budgetDeadlineAt) {
      results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'not_tried', problem: 'maxSeconds budget exhausted' });
      continue;
    }
    if (aggregateBatchBytes >= MAX_OVERFLOW_BATCH_BYTES) {
      results.push({
        id: r.id,
        url: r.url,
        kind: r.kind,
        status: 0,
        outcome: 'not_tried',
        problem: 'batch byte budget (18 MiB) exhausted',
      });
      continue;
    }

    const reqStartIdx = results.length;
    const reqTrace: RobotsBypassTraceStep[] = [];
    let curUrlStr = r.url ?? '';
    let finished = false;
    let transientRetried = false;

    for (let hop = 0; hop <= MAX_REDIRECT_HOPS; hop++) {
      let parsedUrl: URL;
      try {
        parsedUrl = new URL(curUrlStr);
      } catch {
        results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'bad_url' });
        finished = true;
        break;
      }

      if (isDisallowedOverflowUrl(parsedUrl, canonicalSelf)) {
        const isRedirectSchemeDowngrade =
          hop > 0 &&
          parsedUrl.protocol === 'http:' &&
          !parsedUrl.username &&
          !parsedUrl.password &&
          (!parsedUrl.port || parsedUrl.port === '80') &&
          isSafePublicHostname(parsedUrl.hostname, canonicalSelf);
        results.push({
          id: r.id,
          url: r.url,
          kind: r.kind,
          status: 0,
          outcome: 'error',
          problem: isRedirectSchemeDowngrade ? SCHEME_DOWNGRADE_BLOCKED_INFO.message : 'disallowed_url',
          ...(hop > 0
            ? {
                blockedReason: isRedirectSchemeDowngrade ? 'scheme_downgrade' : 'ssrf',
                blocked: isRedirectSchemeDowngrade ? { ...SCHEME_DOWNGRADE_BLOCKED_INFO } : { ...SSRF_BLOCKED_INFO },
              }
            : {}),
        });
        finished = true;
        break;
      }

      const host = parsedUrl.hostname.toLowerCase().replace(/\.+$/, '');
      const hostPolicy = resolveAdapterPolicyForUrl(parsedUrl.toString());
      const effectiveUa = resolveUserAgentProfile(
        (hop === 0 ? r.userAgentProfile : undefined) ?? hostPolicy.userAgentProfile,
        userAgent,
      );
      const effectiveUaToken = robotsCacheToken(effectiveUa) || uaCacheToken;
      const reqMinIntervalMs =
        hop === 0 && typeof r.minIntervalMs === 'number' && Number.isFinite(r.minIntervalMs)
          ? Math.max(0, Math.floor(r.minIntervalMs))
          : 0;
      const policyMinIntervalMs = Math.max(hostPolicy.minIntervalMs ?? 0, reqMinIntervalMs);
      const enforceRobotsOnHop =
        Boolean(hostPolicy.strictRobots) || callerWantsRobots || !isHostInAllowlist(host, bypassAllowlist);
      const serializeHost = hostPolicy.maxConcurrent === 1 || policyMinIntervalMs > 0;

      let releaseHostLock: (() => void) | undefined;
      try {
        if (serializeHost) {
          releaseHostLock = await acquireOverflowHostLock(host);
        }

        let robotsEntry: ParsedRobots | undefined;
      if (enforceRobotsOnHop) {
        const batchRobotsKey = `${host}|${effectiveUaToken}`;
        robotsEntry = robotsCache.get(batchRobotsKey);
        if (!robotsEntry && useSharedRobotsCache) {
          robotsEntry = readCachedHubRobots(`${parsedUrl.origin.toLowerCase()}|${effectiveUaToken}`, Date.now());
          if (robotsEntry) robotsCache.set(batchRobotsKey, robotsEntry);
        }
        if (!robotsEntry) {
          robotsEntry = await fetchOverflowRobots(parsedUrl.origin, effectiveUa, fetchFn, budgetDeadlineAt, canonicalSelf);
          robotsCache.set(batchRobotsKey, robotsEntry);
          if (useSharedRobotsCache) {
            storeCachedHubRobots(`${parsedUrl.origin.toLowerCase()}|${effectiveUaToken}`, robotsEntry, Date.now());
          }
        }
        if (robotsEntry.dnsNotFound) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'dns_not_found',
            error: 'dns_not_found',
            retryable: false,
            message: DNS_NOT_FOUND_MESSAGE,
            problem: DNS_NOT_FOUND_MESSAGE,
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
        const pathAndQuery = `${parsedUrl.pathname || '/'}${parsedUrl.search || ''}`;
        if (!isRobotsAllowed(robotsEntry, pathAndQuery)) {
          const outcome = robotsEntry.unreachable
            ? 'stop'
            : robotsEntry.disallowAiInput
              ? 'content_signal_disallowed'
              : r.kind === 'page' || r.kind === 'text'
                ? 'skip'
                : 'error';
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome,
            problem: robotsEntry.reason ?? `robots.txt disallowed ${parsedUrl.pathname || '/'}`,
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
      } else {
        reqTrace.push({
          step: 'robots_bypass',
          outcome: 'robots_bypassed',
          host,
          source: 'robots_bypass_hosts',
          hop,
        });
      }

      // A plain GET for `/robots.txt` that this call already fetched for its own robots check is answered from that
      // response: no second request reaches the origin, so no pacing slot is spent on it.
      if (
        hop === 0 &&
        robotsEntry?.rawStatus !== undefined &&
        parsedUrl.pathname === '/robots.txt' &&
        !parsedUrl.search &&
        !(typeof r.method === 'string' && r.method.trim().toUpperCase() !== 'GET') &&
        !r.ifNoneMatch &&
        !r.ifModifiedSince &&
        !(r.headers && Object.keys(r.headers).length > 0)
      ) {
        const st = robotsEntry.rawStatus;
        const rawBytes = new TextEncoder().encode(robotsEntry.rawBody ?? '');
        const ok = st >= 200 && st < 300;
        const encoded = ok && includeBody ? encodeBodyForWire(rawBytes) : undefined;
        results.push({
          id: r.id,
          url: r.url,
          kind: r.kind,
          ...(r.kindAuto === true ? { kindAuto: true } : {}),
          status: st,
          outcome: ok ? 'ok' : st === 404 ? 'not_found' : st === 410 ? 'gone' : 'error',
          contentSource: 'robots-cache',
          bytes: ok ? rawBytes.byteLength : 0,
          truncated: false,
          durationMs: Date.now() - reqStart,
          ...(ok ? { contentType: 'text/plain; charset=utf-8' } : {}),
          ...(encoded ? { body: encoded.body, bodyEncoding: encoded.bodyEncoding } : {}),
        });
        finished = true;
        break;
      }

      const effectivePause = Math.max(pauseMs, robotsEntry?.crawlDelayMs ?? 0, policyMinIntervalMs);
      const batchPrevDone = hostLastDone.get(host);
      const procPrevDone = policyMinIntervalMs > 0 ? getProcessHostLastFetchAt(host) : undefined;
      const prevDone =
        batchPrevDone !== undefined && procPrevDone !== undefined
          ? Math.max(batchPrevDone, procPrevDone)
          : (batchPrevDone ?? procPrevDone);
      if (prevDone !== undefined && effectivePause > 0) {
        const wait = prevDone + effectivePause - Date.now();
        if (wait > 0) {
          if (Date.now() + wait > budgetDeadlineAt) {
            results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'not_tried', problem: 'maxSeconds budget exhausted' });
            finished = true;
            break;
          }
          await sleepFn(wait);
        }
      }

      const remainingBudget = budgetDeadlineAt - Date.now();
      if (remainingBudget <= 0) {
        results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'maxSeconds budget exhausted' });
        finished = true;
        break;
      }

      try {
        const callerExplicitAccept =
          (isPrintableAsciiHeaderValue(r.accept) ? r.accept.trim() : undefined) ??
          readCallerHeaderCaseInsensitive(r.headers, 'accept');
        const acceptHeader = callerExplicitAccept
          ? callerExplicitAccept
          : r.kindAuto === true
            ? 'text/markdown, text/html;q=0.9, application/xhtml+xml;q=0.8, application/json;q=0.8, application/xml;q=0.8, text/xml;q=0.8, text/plain;q=0.8, */*;q=0.7'
            : r.kind === 'feed' || r.kind === 'json'
              ? 'application/json'
              : MARKDOWN_FOR_AGENTS_ACCEPT;
        const callerAcceptLang =
          (isPrintableAsciiHeaderValue(r.acceptLanguage) ? r.acceptLanguage.trim() : undefined) ??
          readCallerHeaderCaseInsensitive(r.headers, 'accept-language');
        const callerIfNoneMatch = isPrintableAsciiHeaderValue(r.ifNoneMatch) ? r.ifNoneMatch.trim() : undefined;
        const callerIfModifiedSince = isPrintableAsciiHeaderValue(r.ifModifiedSince)
          ? r.ifModifiedSince.trim()
          : undefined;
        const callerContentType = isPrintableAsciiHeaderValue(r.contentType) ? r.contentType.trim() : undefined;
        const callerRange = readCallerHeaderCaseInsensitive(r.headers, 'range');
        const safeRedirectRange =
          callerRange && /^bytes=\d*-\d*(?:,\s*\d*-\d*)*$/i.test(callerRange) ? callerRange : undefined;

        let reqMethod = 'GET';
        let reqBody: string | undefined;
        if (hop === 0 && typeof r.method === 'string' && r.method.trim().toUpperCase() === 'POST') {
          reqMethod = 'POST';
          reqBody = typeof r.requestBody === 'string' ? r.requestBody : '';
        }

        let resp!: Response;
        let activeSignal!: AbortSignal;
        let cfMitigated: string | undefined;

        // 3-strikes adaptive backoff on non-challenge HTTP 429 responses + polite single transient GET/HEAD retry.
        let strike429 = 0;
        for (let attempt = 1; attempt <= 4; attempt++) {
          const strikeRemainingMs = budgetDeadlineAt - Date.now();
          if (strikeRemainingMs <= 0) {
            throw new Error('maxSeconds budget exhausted');
          }
          activeSignal = AbortSignal.timeout(Math.min(perReqCapMs, strikeRemainingMs));
          const headers = new Headers({
            'user-agent': effectiveUa,
            accept: acceptHeader,
          });
          // Defense-in-depth: never accept or forward session cookies on outbound crawler requests.
          headers.delete('cookie');
          headers.delete('cookie2');
          headers.delete('set-cookie');
          if (callerAcceptLang) {
            headers.set('accept-language', callerAcceptLang);
          }
          if (hop > 0 && safeRedirectRange) {
            headers.set('range', safeRedirectRange);
          }
          if (hop === 0) {
            if (callerIfNoneMatch) headers.set('if-none-match', callerIfNoneMatch);
            if (callerIfModifiedSince) headers.set('if-modified-since', callerIfModifiedSince);
            if (reqMethod === 'POST') {
              headers.set('content-type', callerContentType || 'application/json');
            }
            if (r.headers && typeof r.headers === 'object' && !Array.isArray(r.headers)) {
              let customCount = 0;
              let customBytes = 0;
              for (const [hk, hv] of Object.entries(r.headers)) {
                if (customCount >= 16) break;
                if (typeof hv !== 'string' || !OVERFLOW_VALID_HEADER_NAME_RE.test(hk)) continue;
                const lk = hk.toLowerCase();
                if (
                  lk === 'accept' ||
                  lk === 'accept-language' ||
                  lk === 'if-none-match' ||
                  lk === 'if-modified-since' ||
                  (lk === 'content-type' && reqMethod === 'POST') ||
                  isForbiddenOverflowCustomHeader(lk)
                ) {
                  continue;
                }
                let printable = true;
                for (let ci = 0; ci < hv.length; ci++) {
                  const code = hv.charCodeAt(ci);
                  if (code < 0x20 || code > 0x7e) {
                    printable = false;
                    break;
                  }
                }
                if (!printable) continue;
                customBytes += hk.length + hv.length;
                if (customBytes > 2048) break;
                headers.set(hk, hv);
                customCount++;
              }
            }
          }
          if (deps.botAuth?.privateKey) {
            try {
              const sigHdrs = await signOutboundBotHeaders({
                url: parsedUrl.toString(),
                method: reqMethod,
                privateKeyEncoded: deps.botAuth.privateKey,
                ...(deps.botAuth.directoryUrl ? { directoryUrl: deps.botAuth.directoryUrl } : {}),
              });
              for (const [sk, sv] of Object.entries(sigHdrs)) headers.set(sk, sv);
              if (!reportedBotAuthSigned) {
                reportedBotAuthSigned = true;
                deps.onBotAuthSigned?.();
                getActiveRequestTracer()?.setAttribute('bot_auth.signed', true);
              }
            } catch {
              // Non-fatal if optional bot signing key is invalid.
            }
          }

          try {
            resp = await fetchFn(parsedUrl.toString(), {
              method: reqMethod,
              headers,
              ...(reqBody !== undefined ? { body: reqBody } : {}),
              redirect: 'manual',
              signal: activeSignal,
            });
          } catch (fetchErr) {
            const errAtMs = Date.now();
            hostLastDone.set(host, errAtMs);
            if (policyMinIntervalMs > 0) recordProcessHostFetch(host, errAtMs);
            const rawFetchErrMsg = scrubResolverIpFromError(
              fetchErr instanceof Error ? fetchErr.message : String(fetchErr),
            );
            const retryWaitMs = Math.max(1_000, effectivePause);
            if (
              !transientRetried &&
              (reqMethod === 'GET' || reqMethod === 'HEAD') &&
              isRetryableTransientFetchError(fetchErr, rawFetchErrMsg) &&
              errAtMs + retryWaitMs + 500 <= budgetDeadlineAt
            ) {
              transientRetried = true;
              await sleepFn(retryWaitMs);
              const afterSleepMs = Date.now();
              hostLastDone.set(host, afterSleepMs);
              if (policyMinIntervalMs > 0) recordProcessHostFetch(host, afterSleepMs);
              continue;
            }
            throw fetchErr;
          }
          const doneAtMs = Date.now();
          hostLastDone.set(host, doneAtMs);
          if (policyMinIntervalMs > 0) recordProcessHostFetch(host, doneAtMs);
          cfMitigated = resp.headers.get('cf-mitigated') ?? undefined;

          if (resp.status === 429 && !cfMitigated && strike429 < 2) {
            strike429++;
            const hdrWaf = classifyWafAndChallenge({ status: 429, headers: resp.headers });
            if (!hdrWaf) {
              const now429 = Date.now();
              const exactRetryMs = parseExactRetryAfterMs(resp.headers.get('retry-after'), now429);
              const jitterMs = 250 + Math.floor(Math.random() * 501);
              const waitMs =
                exactRetryMs !== null && exactRetryMs > 0
                  ? exactRetryMs + jitterMs
                  : strike429 === 1
                    ? 4_000
                    : 10_000;
              if (now429 + waitMs + 1_500 < budgetDeadlineAt) {
                await resp.body?.cancel().catch(() => undefined);
                await sleepFn(waitMs);
                const afterSleepMs = Date.now();
                hostLastDone.set(host, afterSleepMs);
                if (policyMinIntervalMs > 0) recordProcessHostFetch(host, afterSleepMs);
                continue;
              }
            }
          }
          break;
        }

        const loc = resp.headers.get('location')?.trim();
        if (
          !cfMitigated &&
          loc &&
          (resp.status === 301 || resp.status === 302 || resp.status === 303 || resp.status === 307 || resp.status === 308)
        ) {
          await resp.body?.cancel().catch(() => undefined);
          let nextUrlObj: URL | null = null;
          try {
            nextUrlObj = new URL(loc, parsedUrl);
          } catch {
            nextUrlObj = null;
          }
          if (r.blockCrossOriginRedirects === true && nextUrlObj) {
            const nextHost = nextUrlObj.hostname.toLowerCase().replace(/\.+$/, '');
            if (nextHost !== host) {
              results.push({
                id: r.id,
                url: r.url,
                kind: r.kind,
                status: resp.status,
                outcome: 'error',
                problem: 'cross_origin_redirect_blocked',
                durationMs: Date.now() - reqStart,
              });
              finished = true;
              break;
            }
          }
          if (hop === MAX_REDIRECT_HOPS) {
            results.push({
              id: r.id,
              url: r.url,
              kind: r.kind,
              status: resp.status,
              outcome: 'error',
              problem: `more than ${MAX_REDIRECT_HOPS} redirects`,
              durationMs: Date.now() - reqStart,
            });
            finished = true;
            break;
          }
          curUrlStr = new URL(loc, parsedUrl).toString();
          continue;
        }

        const remainingBatchBytes = Math.max(0, MAX_OVERFLOW_BATCH_BYTES - aggregateBatchBytes);
        const reqMaxBytes =
          typeof r.maxBytes === 'number' && Number.isFinite(r.maxBytes) && r.maxBytes > 0
            ? Math.min(16 << 20, Math.max(1024, Math.floor(r.maxBytes)))
            : maxBytes;
        const perItemMaxBytes = Math.min(reqMaxBytes, remainingBatchBytes);
        const { bytes, truncated } = await readBoundedBytes(resp.body, perItemMaxBytes, activeSignal);
        aggregateBatchBytes += bytes.byteLength;

        const isPaymentRequired = resp.status === 402;
        const allowTruncated =
          Boolean(r.allowTruncatedStream) &&
          truncated &&
          resp.status >= 200 &&
          resp.status < 300;
        const decodedPreview =
          (!truncated || allowTruncated) && bytes.byteLength <= 98_304
            ? new TextDecoder('utf-8', { fatal: false }).decode(bytes)
            : '';
        if (resp.status === 403 && bytes.byteLength <= 512 && /^\s*forbidden redirect target:/i.test(decodedPreview)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'blocked',
            blockedReason: 'ssrf',
            problem: SSRF_BLOCKED_INFO.message,
            blocked: { ...SSRF_BLOCKED_INFO },
            durationMs: Date.now() - reqStart,
          });
          finished = true;
          break;
        }
        const respCt = (resp.headers.get('content-type') ?? '').trim();
        const wafMatch =
          !truncated && !isPaymentRequired
            ? classifyWafAndChallenge({ status: resp.status, headers: resp.headers, rawBody: decodedPreview })
            : null;
        const bodyBytesForWire =
          allowTruncated && !hasBinaryControlBytes(bytes) ? trimTrailingIncompleteUtf8(bytes) : bytes;
        const encodedBody =
          isPaymentRequired
            ? !truncated && bytes.byteLength <= 65_536
              ? encodeBodyForWire(bytes, respCt)
              : undefined
            : includeBody && (!truncated || allowTruncated)
              ? encodeBodyForWire(bodyBytesForWire, respCt)
              : undefined;
        const isNotModified = resp.status === 304 && Boolean(callerIfNoneMatch || callerIfModifiedSince);
        const isAutoKindSkip =
          r.kindAuto === true &&
          resp.status >= 200 &&
          resp.status < 300 &&
          Boolean(respCt) &&
          !AUTO_KIND_ACCEPTABLE_CT_RE.test(respCt);
        // HTTP 402 MUST ALWAYS surface as `payment_required` (status 402) even if an untrusted origin sent an oversized `> maxBytes` body (`x402_7.mjs`)!
        const outcome = isPaymentRequired
          ? 'payment_required'
          : truncated && !allowTruncated
            ? 'error'
            : wafMatch || cfMitigated
              ? 'challenge'
              : isAutoKindSkip
                ? 'skip'
                : (resp.status >= 200 && resp.status < 300) || isNotModified
                  ? 'ok'
                  : resp.status === 404
                    ? 'not_found'
                    : resp.status === 410
                      ? 'gone'
                      : resp.status === 429
                      ? 'rate_limited'
                      : resp.status === 403 || resp.status === 503
                        ? 'stop'
                        : 'error';
        const paymentHeaders: Record<string, string> = {};
        if (isPaymentRequired) {
          for (const hName of ['payment-required', 'x-payment-required', 'www-authenticate']) {
            const hv = resp.headers.get(hName);
            if (hv) paymentHeaders[hName] = hv;
          }
        }
        const safeHeaders = filterSafeResponseHeaders(resp.headers);
        const contentSha256 =
          outcome === 'ok' && !isNotModified && !truncated
            ? overflowBytesToHex(await crypto.subtle.digest('SHA-256', bytes as unknown as BufferSource))
            : undefined;
        results.push({
          id: r.id,
          url: r.url,
          ...(curUrlStr !== r.url ? { finalUrl: curUrlStr } : {}),
          kind: r.kind,
          ...(r.kindAuto === true ? { kindAuto: true } : {}),
          status: resp.status,
          outcome,
          ...(outcome === 'rate_limited' ? { rateLimited: true } : {}),
          ...(wafMatch ? { problem: wafMatch.summary, waf: wafMatch } : {}),
          ...(isPaymentRequired && !wafMatch ? { problem: 'HTTP 402 Payment Required' } : {}),
          ...(outcome === 'rate_limited' && !wafMatch ? { problem: 'HTTP 429 Too Many Requests' } : {}),
          ...(isAutoKindSkip ? { problem: `Unsupported binary content-type "${respCt}" for auto-detected fetch` } : {}),
          ...(Object.keys(paymentHeaders).length > 0 ? { paymentHeaders } : {}),
          ...(safeHeaders ? { headers: safeHeaders } : {}),
          bytes: bytes.byteLength,
          truncated,
          durationMs: Date.now() - reqStart,
          contentType: respCt || undefined,
          etag: resp.headers.get('etag') ?? undefined,
          lastModified: resp.headers.get('last-modified') ?? undefined,
          retryAfter: resp.headers.get('retry-after') ?? undefined,
          ...(cfMitigated ? { cfMitigated } : {}),
          ...(contentSha256 ? { contentSha256 } : {}),
          ...(encodedBody ? { body: encodedBody.body, bodyEncoding: encodedBody.bodyEncoding } : {}),
        });
        finished = true;
        break;
      } catch (e) {
        const errAtMs = Date.now();
        hostLastDone.set(host, errAtMs);
        if (policyMinIntervalMs > 0) recordProcessHostFetch(host, errAtMs);
        const rawErrMsg = scrubResolverIpFromError(e instanceof Error ? e.message : String(e));
        if (isDnsNotFoundError(undefined, rawErrMsg)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'dns_not_found',
            error: 'dns_not_found',
            retryable: false,
            message: DNS_NOT_FOUND_MESSAGE,
            problem: DNS_NOT_FOUND_MESSAGE,
            durationMs: Date.now() - reqStart,
          });
        } else if (isSsrfBlockedError(undefined, rawErrMsg)) {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'blocked',
            problem: SSRF_BLOCKED_INFO.message,
            blocked: { ...SSRF_BLOCKED_INFO },
            durationMs: Date.now() - reqStart,
          });
        } else {
          results.push({
            id: r.id,
            url: r.url,
            kind: r.kind,
            status: 0,
            outcome: 'error',
            problem: rawErrMsg,
            ...(transientRetried ? { transientRetried: true } : {}),
            durationMs: Date.now() - reqStart,
          });
        }
        finished = true;
        break;
      }
      } finally {
        releaseHostLock?.();
      }
    }

    if (!finished) {
      results.push({ id: r.id, url: r.url, kind: r.kind, status: 0, outcome: 'error', problem: 'redirect loop' });
    }
    if (reqTrace.length > 0 && results.length > reqStartIdx) {
      results[reqStartIdx] = { ...results[reqStartIdx]!, trace: reqTrace };
    }
  }

  const activePackSeq = getActiveAdapterPackSeq();
  if (activePackSeq > 0) {
    for (let i = 0; i < results.length; i++) {
      results[i] = {
        ...results[i]!,
        trace: appendAdapterPackTrace(results[i]!.trace, activePackSeq),
      };
    }
  }

  let batchTrace: Array<Record<string, unknown>> = [];
  for (const item of results) {
    if (Array.isArray(item.trace)) {
      for (const st of item.trace as Array<Record<string, unknown>>) {
        batchTrace.push(st);
      }
    }
  }
  if (activePackSeq > 0) {
    batchTrace = appendAdapterPackTrace(batchTrace, activePackSeq);
  }
  const activeTracer = getActiveRequestTracer();
  if (activeTracer) {
    activeTracer.setAttribute('edgefetch.pack_seq', activePackSeq);
  }
  const bypassedHosts = extractRobotsBypassHostsFromTrace(batchTrace);
  if (bypassedHosts.length > 0 && activeTracer) {
    activeTracer.setAttribute('edgefetch.robots.bypassed', true);
    activeTracer.setAttribute('edgefetch.robots.bypass_host', bypassedHosts.join(','));
  }

  return Response.json({
    packSeq: activePackSeq,
    results,
    summary: recomputeSummary(results),
    durationMs: Date.now() - started,
    ...(batchTrace.length > 0 ? { trace: batchTrace } : {}),
  });
}

/** A robots.txt that allows everything, for callers that take a plain `fetch`. */
export const allowAllRobots = (async () => new Response('User-agent: *\nAllow: /\n', { status: 200 })) as typeof fetch;

type HubFetch = (target: 'auto' | 'agent', body: string, ...rest: never[]) => Promise<{ status: number; via: string; bodyText: string }>;

/** Wraps a hub fetch stub so its node also answers robots.txt (allow all by default), as any node does even without a browser. */
export function withNodeRobots<T extends (...args: never[]) => Promise<{ status: number; via: string; bodyText: string }>>(
  stub: T,
  robots: Record<string, unknown> = { status: 200, outcome: 'ok', contentType: 'text/plain', body: 'User-agent: *\nAllow: /\n' },
): T {
  const wrapped: HubFetch = async (target, body, ...rest) => {
    const req = (JSON.parse(body) as { requests?: Array<{ id?: string; url?: string }> }).requests?.[0];
    if (req?.id === 'spa-robots') {
      const result = { id: req.id, url: req.url, ...robots };
      return { status: 200, via: 'agent:test-node', bodyText: JSON.stringify({ results: [result] }) };
    }
    return (stub as unknown as HubFetch)(target, body, ...rest);
  };
  return wrapped as unknown as T;
}
