/** The `fetch_url` and `fetch_batch` tools: what a node is asked for, and how its raw results read for a client. */
import type { FetchTarget } from './agent-hub';
import { SITE_ID_PATTERN } from './auth';
import { analyzeUrlRedirect, buildBlockedInfo } from './blocked';
import { buildDetectOnlyResponseBody, classifyDetectOnly } from './detect-only';
import {
  DNS_NOT_FOUND_MESSAGE,
  isDnsNotFoundError,
  isSchemeDowngradeError,
  isSsrfBlockedError,
  SCHEME_DOWNGRADE_BLOCKED_INFO,
  scrubResolverIpFromError,
  SSRF_BLOCKED_INFO,
} from './fetch-errors';
import { filterSafeResponseHeaders } from './framework-detect';
import {
  clampInlineChars,
  hubUnavailable,
  jsonReply,
  MAX_BODY_PREVIEW_CHARS,
  recordRobotsBypass,
  textReply,
  type McpExecuteFetchResult,
  type ToolCall,
  type ToolReply,
} from './mcp-call';
import { validatePublicHttpsTargetUrl } from './public-url';
import { buildSessionCookieRejectedBody, findCallerCookieRejection, sanitizeStorageUserId } from './storage';
import { classifyWafAndChallenge, refineBlockedInfo } from './waf';
import { checkAndRecordWikipediaArticleQuota, parseWikipediaArticleUrl } from './wikipedia';

/** The Accept values a `kind: "text"` or `kind: "page"` request may carry. */
export const TEXT_ACCEPTS = [
  'text/html',
  'text/markdown',
  'application/xml',
  'text/xml',
  'application/rss+xml',
  'application/atom+xml',
  'application/json',
  'text/calendar',
  'text/plain',
] as const;

/**
 * The Accept for a text request that named none, from the URL's file type. Both Go crawlers refuse a text request
 * without one (`bad_kind`), and the MCP tools used to send none.
 */
const RAW_TEXT_FILE_EXT_RE =
  /\.(txt|md|markdown|mdx|vcf|vcard|csv|tsv|yaml|yml|toml|patch|diff|py|rs|go|ts|tsx|js|jsx|mjs|cjs|rb|java|kt|swift|c|h|cpp|hpp|cs|php|sh|bash|zsh|ps1|sql|proto|graphql|gql|lua|zig|tf|hcl|nix|prisma|css|scss|ini|conf|env)$/;

export function defaultTextAccept(url: string): (typeof TEXT_ACCEPTS)[number] {
  let host = '';
  let pathname = '';
  try {
    const parsed = new URL(url);
    host = parsed.hostname.toLowerCase();
    pathname = parsed.pathname.toLowerCase();
  } catch {
    return 'text/html';
  }
  if (/\.(xml|xml\.gz)$/.test(pathname) || pathname.includes('sitemap')) return 'application/xml';
  if (/\.(rss)$/.test(pathname) || /\/(?:rss|feed|feeds)(?:\/|$)/.test(pathname)) return 'application/rss+xml';
  if (/\.(atom)$/.test(pathname) || /\/atom(?:\/|$)/.test(pathname)) return 'application/atom+xml';
  if (/\.(json|webmanifest|jsonl|ndjson|ipynb)$/.test(pathname) || /(?:^|\/)api(?:\/|$)/.test(pathname)) return 'application/json';
  if (/\.ics$/.test(pathname)) return 'text/calendar';
  if (
    RAW_TEXT_FILE_EXT_RE.test(pathname) ||
    /\/(?:dockerfile|makefile)$/.test(pathname) ||
    host === 'raw.githubusercontent.com' ||
    host === 'gist.githubusercontent.com' ||
    pathname.includes('/-/raw/')
  ) {
    return 'text/plain';
  }
  return 'text/html';
}

/** Infers the best crawl `kind` (`page` | `text` | `json`) from a URL path/host when caller omits `kind`. */
export function inferKindForUrl(url: string): 'page' | 'text' | 'json' {
  let host = '';
  let pathname = '';
  try {
    const parsed = new URL(url);
    host = parsed.hostname.toLowerCase();
    pathname = parsed.pathname.toLowerCase();
  } catch {
    return 'page';
  }
  if (
    /\.(xml|xml\.gz|rss|atom|ics)$/.test(pathname) ||
    RAW_TEXT_FILE_EXT_RE.test(pathname) ||
    /\/(?:dockerfile|makefile)$/.test(pathname) ||
    /\/(?:rss|feed|feeds|atom)(?:\/|$)/.test(pathname) ||
    pathname.includes('sitemap')
  ) {
    return 'text';
  }
  if (
    /\.(json|webmanifest|jsonl|ndjson|ipynb)$/.test(pathname) ||
    pathname.startsWith('/.well-known/') ||
    // A REST-shaped API path: `/api` as the FIRST segment (`/api/items`) or a versioned `/api/v<N>` anywhere. A bare
    // `/api/` deeper in the path is usually docs (`/docs/Web/API/fetch`, `/durable-objects/api/sqlite-storage-api/`):
    // guessing `json` there fails HTML with "not JSON" and, as an `error` on `kind: json`, stops that host's queue.
    (!/\.(?:html?|xhtml|php|asp|aspx)$/.test(pathname) && /^\/api(?:\/|$)|\/api\/v\d+(?:\/|$)/.test(pathname)) ||
    host === 'registry.npmjs.org' ||
    host === 'api.github.com' ||
    (host === 'pypi.org' && /\/json\/?$/.test(pathname))
  ) {
    return 'json';
  }
  if (
    host === 'raw.githubusercontent.com' ||
    host === 'gist.githubusercontent.com' ||
    pathname.includes('/-/raw/')
  ) {
    return 'text';
  }
  return 'page';
}

/** The Accept to send with one request, or an error for one the crawlers would refuse. */
export function textAcceptFor(kind: string, url: string, requested: unknown): { ok: true; accept?: string } | { ok: false; error: string } {
  if (kind === 'text') {
    if (requested === undefined || requested === null || requested === '') return { ok: true, accept: defaultTextAccept(url) };
    if (typeof requested === 'string' && (TEXT_ACCEPTS as readonly string[]).includes(requested)) return { ok: true, accept: requested };
    return { ok: false, error: `accept must be one of ${TEXT_ACCEPTS.join(', ')}` };
  }
  if (kind === 'page') {
    if (requested === undefined || requested === null || requested === '') return { ok: true };
    if (typeof requested === 'string' && (TEXT_ACCEPTS as readonly string[]).includes(requested)) return { ok: true, accept: requested };
    return { ok: false, error: `accept must be one of ${TEXT_ACCEPTS.join(', ')}` };
  }
  return { ok: true };
}

const MAX_BATCH_URLS = 25;
const DEFAULT_BATCH_PREVIEW_CHARS = 3 * 1024;
const MIN_PAUSE_MS = 2_000;
const DEFAULT_MAX_BYTES = 8 << 20;
const MAX_BYTES = 16 << 20;
const KINDS: readonly unknown[] = ['page', 'text', 'json', 'feed'];

type Item = Record<string, unknown>;

/** One address of a call: the request for the node, why the hub refuses the address, or what is wrong with the call. */
type Planned = { request: Item } | { refused: Item; status: number; url: string } | { invalid: string };

function planPage(call: ToolCall, rawUrl: unknown, kindArg: unknown, acceptArg: unknown): Planned {
  const check = validatePublicHttpsTargetUrl(rawUrl, call.deps.selfHost);
  if (!check.ok) {
    const why = { reason: check.reason, retryable: false, message: check.message };
    return {
      status: 0,
      url: typeof rawUrl === 'string' ? rawUrl : String(rawUrl ?? ''),
      refused: {
        ok: false,
        outcome: 'blocked',
        blockedReason: check.reason,
        error: check.reason,
        retryable: false,
        message: check.message,
        problem: check.message,
        blocked: why,
      },
    };
  }
  const url = check.normalized;
  const detectOnly = classifyDetectOnly(url);
  if (detectOnly && !detectOnly.allowJsonLdFallback) return { status: 422, url, refused: buildDetectOnlyResponseBody(detectOnly) };
  const given = KINDS.includes(kindArg) ? (kindArg as string) : undefined;
  const kind = given ?? inferKindForUrl(url);
  const accept = textAcceptFor(kind, url, acceptArg);
  if (!accept.ok) return { invalid: accept.error };
  const article = parseWikipediaArticleUrl(url);
  if (article) {
    const quota = checkAndRecordWikipediaArticleQuota({ callerKey: call.userId || call.principal, host: article.host });
    if (!quota.allowed) return { status: 429, url, refused: { ...quota.block } };
  }
  return { request: { url, kind, ...(given ? {} : { kindAuto: true }), ...(accept.accept ? { accept: accept.accept } : {}) } };
}

function planBatchEntry(call: ToolCall, entry: unknown): Planned {
  const { args, userId } = call;
  const options = entry && typeof entry === 'object' && !Array.isArray(entry) ? (entry as Item) : null;
  const url = options ? options.url : entry;
  if (options && findCallerCookieRejection(options).rejected) {
    const refused = buildSessionCookieRejectedBody(sanitizeStorageUserId(userId) !== 'owner');
    return { status: 400, url: typeof url === 'string' ? url : String(url ?? ''), refused };
  }
  return planPage(call, url, KINDS.includes(options?.kind) ? options!.kind : args.kind, options?.accept ?? args.accept);
}

/** How long to wait between pages of one site, and what to tell a caller who asked for less than the minimum. */
function pacing(args: Item): { pauseMs?: number; echo: Item } {
  if (typeof args.pauseMs !== 'number' || !Number.isFinite(args.pauseMs)) return { echo: {} };
  const pauseMs = Math.min(30_000, Math.max(0, Math.floor(args.pauseMs)));
  const effectivePauseMs = Math.max(MIN_PAUSE_MS, pauseMs);
  if (pauseMs === effectivePauseMs) return { pauseMs, echo: { effectivePauseMs } };
  const politenessFloorNote = `Requested pauseMs (${pauseMs}ms) was clamped to the per-host politeness floor (${effectivePauseMs}ms; edge nodes may also apply their configured site floor).`;
  return { pauseMs, echo: { effectivePauseMs, politenessFloorNote } };
}

function inlineCharsFor({ name, args }: ToolCall): number {
  const batch = name === 'fetch_batch';
  const asked = batch ? args.previewBytes : args.maxBytes;
  const requested = typeof asked === 'number' && Number.isFinite(asked) ? Math.max(256, Math.floor(asked)) : undefined;
  const fallback = batch ? DEFAULT_BATCH_PREVIEW_CHARS : MAX_BODY_PREVIEW_CHARS;
  return clampInlineChars(requested, fallback, MAX_BODY_PREVIEW_CHARS, args.allowLarge).chars;
}

/**
 * The options for the node. It is always asked for bodies, since it stores only what it returns: `includeBody: false`
 * leaves them out of the reply, and the artifact IDs stay. `maxBytes` goes along only to raise the node's own limit,
 * so that a small preview does not cut what is stored.
 */
function nodeOptions({ name, args }: ToolCall, pauseMs: number | undefined): Item {
  const maxBytes = typeof args.maxBytes === 'number' && Number.isFinite(args.maxBytes) ? Math.floor(args.maxBytes) : 0;
  return {
    includeBody: true,
    respectRobots: args.respectRobots !== false && args.robots !== false,
    ...(name === 'fetch_batch' ? { concurrency: 4 } : {}),
    ...(maxBytes > DEFAULT_MAX_BYTES ? { maxBytes: Math.min(MAX_BYTES, maxBytes) } : {}),
    ...(pauseMs !== undefined ? { pauseMs } : {}),
    ...(typeof args.pauseJitterMs === 'number'
      ? { pauseJitterMs: Math.min(15_000, Math.max(0, Math.floor(args.pauseJitterMs))) }
      : {}),
  };
}

const hasControlCharacters = (value: unknown) => typeof value === 'string' && /[\r\n\0]/.test(value);

/** `fetch_url` and `fetch_batch`. */
export async function fetchPages(call: ToolCall): Promise<ToolReply> {
  const { name, args, principal, deps } = call;
  const batch = name === 'fetch_batch';

  const givenTarget = typeof args.target === 'string' ? args.target.trim().toLowerCase() : deps.defaultTarget;
  const target = (givenTarget === 'container' ? 'auto' : givenTarget) as FetchTarget;
  if (!deps.allowedTargets.includes(target)) {
    return textReply(`Unsupported target '${target}' (allowed: ${deps.allowedTargets.join(', ')})`, true);
  }
  const site = typeof args.site === 'string' ? args.site.trim().toLowerCase() : '';
  if (site && !SITE_ID_PATTERN.test(site)) return textReply(`Invalid site ID '${site}'`, true);
  if (hasControlCharacters(args.ifNoneMatch) || hasControlCharacters(args.ifModifiedSince)) {
    return textReply('Invalid control characters in conditional header.', true);
  }
  if (batch && (!Array.isArray(args.urls) || args.urls.length === 0 || args.urls.length > MAX_BATCH_URLS)) {
    return textReply(`urls must contain 1 to ${MAX_BATCH_URLS} HTTPS URLs`, true);
  }

  const requests: Item[] = [];
  const refused = new Map<string, Item>();
  const entries: unknown[] = batch ? (args.urls as unknown[]) : [args.url];
  for (const [i, entry] of entries.entries()) {
    const id = `mcp-${i + 1}`;
    const plan = batch ? planBatchEntry(call, entry) : planPage(call, entry, args.kind, args.accept);
    if ('invalid' in plan) return textReply(plan.invalid, true);
    if ('request' in plan) requests.push({ id, ...plan.request });
    else if (batch) refused.set(id, { id, url: plan.url, status: plan.status, ...plan.refused });
    else return jsonReply(plan.refused, true);
  }
  const { pauseMs, echo } = pacing(args);
  if (requests.length === 0) {
    const results = [...refused.values()];
    return jsonReply({
      via: 'policy',
      httpStatus: 200,
      ...echo,
      results,
      summary: { total: results.length, byOutcome: { blocked: results.length } },
    });
  }
  if (!batch) {
    if (args.ifNoneMatch && typeof args.ifNoneMatch === 'string') requests[0]!.ifNoneMatch = args.ifNoneMatch;
    if (args.ifModifiedSince && typeof args.ifModifiedSince === 'string') requests[0]!.ifModifiedSince = args.ifModifiedSince;
  }

  const includeBody = typeof args.includeBody === 'boolean' ? args.includeBody : !batch;
  let res: McpExecuteFetchResult;
  try {
    res = await deps.executeFetch({
      target,
      ...(site ? { site } : {}),
      body: JSON.stringify({ maxSeconds: 60, options: nodeOptions(call, pauseMs), requests }),
      principal,
      ...(includeBody ? {} : { hydrateInline: false }),
    });
  } catch (e) {
    return hubUnavailable(e);
  }
  return fetchReply(call, res, { refused, echo, includeBody });
}

function fetchReply(
  call: ToolCall,
  res: McpExecuteFetchResult,
  { refused, echo, includeBody }: { refused: Map<string, Item>; echo: Item; includeBody: boolean },
): ToolReply {
  const { name, args } = call;
  const inlineChars = inlineCharsFor(call);
  const timings = res.stageTimingsMs ? { stageTimingsMs: res.stageTimingsMs } : {};
  let reply: Item;
  try {
    reply = truncateResultBodies(JSON.parse(res.bodyText) as Item, inlineChars, !KINDS.includes(args.kind));
  } catch {
    return jsonReply({ via: res.via, httpStatus: res.status, ...timings, raw: res.bodyText.slice(0, inlineChars) }, res.status >= 400);
  }
  if (Array.isArray(reply.results)) {
    if (!includeBody) reply.results = reply.results.map((item) => (item && typeof item === 'object' ? stripInlineBodyFields(item) : item));
    if (refused.size > 0) addRefused(reply, refused);
  }
  recordRobotsBypass(reply.trace ?? (reply.results as Array<{ trace?: unknown[] } | null> | undefined)?.flatMap((item) => item?.trace ?? []));

  const results = reply.results;
  const only = name === 'fetch_url' && Array.isArray(results) && results.length === 1 ? (results[0] as Item | undefined) : undefined;
  const notFound = only?.outcome === 'dns_not_found';
  const blocked = only?.outcome === 'blocked';
  return jsonReply(
    {
      ...(notFound ? { ok: false, error: 'dns_not_found', retryable: false, message: DNS_NOT_FOUND_MESSAGE } : {}),
      ...(blocked && only.blocked ? { ok: false, outcome: 'blocked' } : {}),
      ...((blocked || only?.outcome === 'skip') && only.blocked ? { blocked: only.blocked } : {}),
      via: res.via,
      httpStatus: notFound ? 422 : res.status,
      ...echo,
      ...timings,
      ...reply,
    },
    res.status >= 400 || notFound || blocked,
  );
}

/** Puts the addresses that the hub refused itself back in their place among the results of the node. */
function addRefused(reply: Item, refused: Map<string, Item>): void {
  const all = [...(reply.results as Item[]), ...refused.values()];
  const place = (item: Item) => Number(String(item.id).replace('mcp-', ''));
  reply.results = all.sort((a, b) => place(a) - place(b));
  const summary = (reply.summary ?? {}) as { byOutcome?: Record<string, number> };
  const byOutcome = { ...summary.byOutcome, blocked: (summary.byOutcome?.blocked ?? 0) + refused.size };
  reply.summary = { ...summary, total: all.length, byOutcome };
}

/** Removes inline body fields from a fetch result (for `includeBody: false`), keeping `artifactId` and metadata. */
export function stripInlineBodyFields(item: Record<string, unknown>): Record<string, unknown> {
  const copy = { ...item };
  for (const key of ['body', 'bodyEncoding', 'bodyOriginalChars', 'bodyPreviewTruncated', 'bodyBase64', 'rawBody']) {
    delete copy[key];
  }
  return copy;
}

export function truncateResultBodies(
  parsed: Record<string, unknown>,
  inlineMaxChars = MAX_BODY_PREVIEW_CHARS,
  autoInferredKind = false,
): Record<string, unknown> {
  if (!Array.isArray(parsed.results)) return parsed;
  const outcomeDeltas = new Map<string, number>();
  const recordOutcomeShift = (fromOutcome: unknown, toOutcome: string) => {
    const prev = typeof fromOutcome === 'string' && fromOutcome ? fromOutcome : 'error';
    if (prev === toOutcome) return;
    outcomeDeltas.set(prev, (outcomeDeltas.get(prev) ?? 0) - 1);
    outcomeDeltas.set(toOutcome, (outcomeDeltas.get(toOutcome) ?? 0) + 1);
  };
  const results = parsed.results.map((item) => {
    if (!item || typeof item !== 'object') return item;
    const copy = { ...(item as Record<string, unknown>) };
    const origOutcome = copy.outcome;
    if (typeof copy.problem === 'string') {
      copy.problem = scrubResolverIpFromError(copy.problem);
    }
    if (copy.headers !== undefined) {
      const safeHdrs =
        copy.headers && typeof copy.headers === 'object' && !Array.isArray(copy.headers)
          ? filterSafeResponseHeaders(copy.headers as Record<string, string | undefined>)
          : undefined;
      if (safeHdrs) {
        copy.headers = safeHdrs;
      } else {
        delete copy.headers;
      }
    }
    const art = copy.artifact as { blobSha256?: string; retention?: string } | undefined;
    if (art?.blobSha256) {
      copy.artifactId = art.blobSha256;
    }

    // Normalize HTTP 404 to `not_found` while keeping HTTP 410 as `gone`.
    if (copy.status === 404 && (copy.outcome === 'gone' || copy.outcome === 'error')) {
      copy.outcome = 'not_found';
    }

    // Finding #3: HTTP 2xx body size truncation is a truncated success (`outcome: "ok", truncated: true`), not an error.
    if (
      copy.truncated === true &&
      copy.outcome === 'error' &&
      typeof copy.status === 'number' &&
      copy.status >= 200 &&
      copy.status < 300
    ) {
      copy.outcome = 'ok';
      delete copy.problem;
    }

    // When caller omitted `kind` (`autoInferredKind === true` or `copy.kindAuto === true`) and an extensionless URL returned HTTP 2xx with a valid
    // JSON/XML/RSS/Atom/text/Markdown/vCard/CSV payload and body, promote `kind="page"`/`"json"`/`"text"` skip to `ok` instead of failing the caller.
    if (
      (autoInferredKind || copy.kindAuto === true) &&
      copy.outcome === 'skip' &&
      typeof copy.status === 'number' &&
      copy.status >= 200 &&
      copy.status < 300 &&
      ((typeof copy.body === 'string' && copy.body.length > 0) || Boolean(art?.blobSha256)) &&
      typeof copy.contentType === 'string' &&
      /^(?:text\/|application\/(?:[a-z0-9.+-]*\+)?(?:json|xml)|application\/(?:xhtml\+xml|rss\+xml|atom\+xml|yaml|x-yaml|csv|javascript|x-ndjson))(?:[;\s]|$)/i.test(
        copy.contentType.trim(),
      )
    ) {
      copy.outcome = 'ok';
      delete copy.problem;
    }

    // An auto-detected `kind: "page"` request that actually returned JSON (e.g. an extensionless ATS API such as
    // `/posting-api/job-board/<org>`) is reported as `kind: "json"`. Only the response label changes: the request was
    // fetched as a page on purpose, since guessing `json` up front would turn HTML on api.* hosts into `skip`.
    if (
      (autoInferredKind || copy.kindAuto === true) &&
      copy.kind === 'page' &&
      copy.outcome === 'ok' &&
      typeof copy.contentType === 'string' &&
      /^application\/(?:[a-z0-9.+-]*\+)?json(?:[;\s]|$)/i.test(copy.contentType.trim())
    ) {
      copy.kind = 'json';
    }

    // Finding #5: Always explain why a response was skipped (e.g. non-HTML content-type on `kind: "page"`).
    if (copy.outcome === 'skip' && (!copy.problem || String(copy.problem).trim() === '')) {
      if (typeof copy.status === 'number' && copy.status >= 200 && copy.status < 300) {
        copy.problem = `non-HTML content-type "${String(copy.contentType || 'unknown')}" skipped for kind="page" (omit kind to auto-detect, or set kind="text" / "json")`;
      } else {
        copy.problem = `HTTP ${String(copy.status ?? 0)} skipped`;
      }
    }

    // P9 & P10: Flag material URL redirects (`redirected`, `filtersMayBeLost`) and attach structured `blocked` hints!
    if (typeof copy.url === 'string' && typeof copy.finalUrl === 'string' && copy.finalUrl) {
      const redir = analyzeUrlRedirect(copy.url, copy.finalUrl);
      if (redir.redirected) {
        copy.redirected = true;
        if (redir.redirectNote) copy.redirectNote = redir.redirectNote;
        if (redir.filtersMayBeLost) copy.filtersMayBeLost = true;
      }
    }
    const isSyntheticRedir403 =
      copy.status === 403 &&
      typeof copy.body === 'string' &&
      copy.body.length <= 512 &&
      /^\s*forbidden redirect target:/i.test(copy.body);
    if (copy.outcome !== 'ok' && isDnsNotFoundError(copy.outcome, copy.problem)) {
      copy.outcome = 'dns_not_found';
      copy.error = 'dns_not_found';
      copy.retryable = false;
      copy.message = DNS_NOT_FOUND_MESSAGE;
      copy.problem = typeof copy.problem === 'string' && copy.problem ? copy.problem : DNS_NOT_FOUND_MESSAGE;
      delete copy.blocked;
      delete copy.body;
    } else if (copy.outcome !== 'ok' && isSchemeDowngradeError(copy.outcome, copy.problem, copy.blockedReason)) {
      copy.outcome = 'blocked';
      copy.blockedReason = 'scheme_downgrade';
      copy.blocked = { ...SCHEME_DOWNGRADE_BLOCKED_INFO };
      copy.problem = SCHEME_DOWNGRADE_BLOCKED_INFO.message;
      delete copy.body;
      delete copy.artifact;
      delete copy.artifactId;
    } else if (isSyntheticRedir403 || (copy.outcome !== 'ok' && isSsrfBlockedError(copy.outcome, copy.problem, copy.blockedReason))) {
      copy.outcome = 'blocked';
      copy.status = 0;
      copy.blockedReason = 'ssrf';
      copy.blocked = { ...SSRF_BLOCKED_INFO };
      copy.problem = SSRF_BLOCKED_INFO.message;
      delete copy.body;
      delete copy.artifact;
      delete copy.artifactId;
    } else if (copy.outcome !== 'ok' && typeof copy.url === 'string') {
      if (!copy.waf && typeof copy.status === 'number' && copy.status !== 402 && copy.outcome !== 'payment_required') {
        const inferredWaf = classifyWafAndChallenge({
          status: copy.status,
          ...(typeof copy.body === 'string' && (!copy.bodyEncoding || copy.bodyEncoding === 'utf-8') ? { rawBody: copy.body } : {}),
        });
        if (inferredWaf) copy.waf = inferredWaf;
      }
      if ((copy.status === 429 || copy.outcome === 'rate_limited') && copy.outcome !== 'challenge' && !copy.waf) {
        copy.rateLimited = true;
      }
      const baseBlocked = buildBlockedInfo(copy.url, copy.outcome, copy.problem, copy.status, {
        headers:
          copy.paymentHeaders && typeof copy.paymentHeaders === 'object' && !Array.isArray(copy.paymentHeaders)
            ? (copy.paymentHeaders as Record<string, string | undefined>)
            : undefined,
        rawBody: typeof copy.body === 'string' && (!copy.bodyEncoding || copy.bodyEncoding === 'utf-8') ? copy.body : undefined,
      }) as Record<string, unknown> | null;
      const blocked = refineBlockedInfo({
        url: copy.url,
        outcome: copy.outcome,
        problem: copy.problem,
        status: copy.status,
        retryAfter: copy.retryAfter,
        baseBlocked,
      });
      if (blocked) copy.blocked = blocked;
      if (typeof copy.body === 'string' && copy.body.includes('cf-footer-ip')) {
        copy.body = copy.body.replace(/(<span\b[^>]*\bid=["']?cf-footer-ip["']?[^>]*>)[^<]{1,80}(<\/span>)/gi, '$1[redacted]$2');
      }
    }
    if (typeof copy.outcome === 'string' && copy.outcome !== origOutcome) {
      recordOutcomeShift(origOutcome, copy.outcome);
    }

    const set = copy.artifactSet as { id?: string; chars?: number } | undefined;
    if (set?.id && copy.truncated === true) {
      // The body is the start of a large download the hub keeps as an artifact set; offsets count in the whole text.
      copy.artifactId = set.id;
      if (typeof copy.body === 'string') copy.body = copy.body.slice(0, inlineMaxChars);
      copy.offset = 0;
      copy.nextOffset = typeof copy.body === 'string' ? copy.body.length : 0;
      copy.hasMore = true;
      copy.bodyOriginalChars = set.chars;
      copy.bodyPreviewTruncated = true;
    } else if (typeof copy.body === 'string' && copy.body.length > inlineMaxChars) {
      const totalChars = copy.body.length;
      copy.body = copy.body.slice(0, inlineMaxChars);
      copy.truncated = true;
      copy.offset = 0;
      copy.nextOffset = inlineMaxChars;
      copy.hasMore = true;
      copy.bodyOriginalChars = totalChars;
      copy.bodyPreviewTruncated = true;
    } else if (copy.bodyOmitted === true && art?.blobSha256) {
      copy.offset = 0;
      copy.nextOffset = 0;
      copy.hasMore = true;
    }
    return copy;
  });

  if (outcomeDeltas.size > 0 && parsed.summary && typeof parsed.summary === 'object') {
    const sumCopy = { ...(parsed.summary as Record<string, unknown>) };
    if (sumCopy.byOutcome && typeof sumCopy.byOutcome === 'object') {
      const byOut = { ...(sumCopy.byOutcome as Record<string, number>) };
      for (const [outKey, delta] of outcomeDeltas.entries()) {
        if (delta === 0) continue;
        const nextVal = Math.max(0, (byOut[outKey] ?? 0) + delta);
        if (nextVal === 0) delete byOut[outKey];
        else byOut[outKey] = nextVal;
      }
      sumCopy.byOutcome = byOut;
    }
    return { ...parsed, summary: sumCopy, results };
  }

  return { ...parsed, results };
}
