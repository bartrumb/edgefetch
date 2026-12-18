/** Fetches the page through a node and reads its body. */

import { resolveAdapterPolicyForUrl } from '../adapter-policy';
import { hasExecutableScriptTag } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import {
  decodeBase64TextWireBody,
  isDnsNotFoundError,
  isSchemeDowngradeError,
  isSsrfBlockedError,
  resolveValidatedFinalUrl,
} from '../overflow';
import { extractRobotsBypassHostsFromTrace } from '../robots-bypass';
import { MAX_HTML_SCAN_CHARS } from '../safe-input';
import type { SpaFallbackProvider } from '../spa-fallback';
import { sliceToPolicyMaxFetchBytes } from '../twin-transport';
import { classifyWafAndChallenge, hasExternalOrWidgetIframeLinear, type WafClassification } from '../waf';
import { isTransientSocketOrTimeoutProblem, parsePolite5xxRetryDelayMs } from './fetch-errors';
import type { FetchPlan } from './fetch-plan';
import { isLikelyPdfUrl } from './pdf';
import type { ScrapeRequest } from './request';
import type { ExtractedDocument, HubFetchReply } from './types';

export function getItemTrace(it: Record<string, unknown> | undefined): Array<Record<string, unknown>> | undefined {
  return Array.isArray(it?.trace) && it.trace.length > 0 ? (it.trace as Array<Record<string, unknown>>) : undefined;
}

/** Records on the span which hosts were fetched under a robots.txt bypass. */
export function recordItemBypassOnSpan(request: ScrapeRequest, it: Record<string, unknown> | undefined): void {
  const { activeTracer } = request;
  const bypassHosts = extractRobotsBypassHostsFromTrace(it?.trace);
  if (bypassHosts.length > 0) {
    setActiveSpanAttribute('edgefetch.robots.bypassed', true, activeTracer ?? undefined);
    setActiveSpanAttribute('edgefetch.robots.bypass_host', bypassHosts.join(','), activeTracer ?? undefined);
  }
}

/** The fetched page. Later steps replace parts of it when a node or a browser reads the page again. */
export interface FetchedPage {
  fetchResUsed: HubFetchReply;
  /** The node's result for the page. */
  item: Record<string, unknown>;
  postFetchNow: number;
  isPdfResponse: boolean;
  /** Empty when the body is binary, or once a Go node has extracted the page. */
  rawBodyStr: string;
  effectiveBodyEncoding: unknown;
  finalUrl: string;
  /** What a Go node could not return for an over-budget page. */
  nodeOffloadWarnings: string[];
  /** The site itself answered with Markdown. */
  isOriginMarkdown: boolean;
  originMarkdownBody: string;
  originMdCapTruncated: boolean;
  /** Set when the raw body was encoded early because it is too large for the WASM formats. */
  precomputedRawBase64: string | undefined;
  renderedViaOut: 'browser' | 'browser-auto' | SpaFallbackProvider | undefined;
  isHtmlBody: boolean;
  /** Set by `extractPage`. */
  extracted: ExtractedDocument | undefined;
}

async function retryTransientFailure(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
): Promise<void> {
  const { fetchCall, retentionMode, collectionId } = plan;
  const { timeoutMsOpt, now, hostAdapterPolicy, params, sleepFn, executeHubFetch, target, site, source } = request;
  // One polite retry on a transient origin HTTP `502`/`503`/`504` or a transient read-only GET/HEAD socket error / timeout
  // (`outcome === 'error' && status === 0`); never on WAF challenges, robots/SSRF/DNS blocks, 4xx, or Retry-After > 2s.
  const itemStatusNum = Number(page.item.status ?? 0);
  const reqMethodUpper = String((fetchCall.requests[0] as { method?: string } | undefined)?.method ?? 'GET')
    .trim()
    .toUpperCase();
  const isReadOnlyGetOrHead = reqMethodUpper === 'GET' || reqMethodUpper === 'HEAD';
  const isTransient5xxCandidate =
    page.item.outcome !== 'ok' &&
    (itemStatusNum === 502 || itemStatusNum === 503 || itemStatusNum === 504) &&
    timeoutMsOpt > 1_000;
  const isTransientSocketCandidate =
    isReadOnlyGetOrHead &&
    page.item.outcome === 'error' &&
    itemStatusNum === 0 &&
    page.item.transientRetried !== true &&
    page.item.truncated !== true &&
    timeoutMsOpt >= 1_500;

  if (isTransient5xxCandidate || isTransientSocketCandidate) {
    const firstProb = String(page.item.problem ?? '');
    const firstRawBody = typeof page.item.body === 'string' && page.item.bodyEncoding !== 'base64' ? page.item.body : '';
    const firstWaf =
      (page.item.waf && typeof page.item.waf === 'object' ? (page.item.waf as WafClassification) : null) ??
      classifyWafAndChallenge({ status: itemStatusNum, rawBody: firstRawBody });
    const isRobotsOrPolicyBlock =
      page.item.outcome === 'challenge' ||
      page.item.outcome === 'robots_disallowed' ||
      page.item.outcome === 'content_signal_disallowed' ||
      page.item.outcome === 'skip' ||
      page.item.outcome === 'blocked' ||
      page.item.outcome === 'dns_not_found' ||
      page.item.outcome === 'not_tried' ||
      Boolean(firstWaf) ||
      /robots\.txt|content-signal/i.test(firstProb) ||
      isDnsNotFoundError(page.item.outcome, firstProb) ||
      isSsrfBlockedError(page.item.outcome, firstProb, page.item.blockedReason) ||
      isSchemeDowngradeError(page.item.outcome, firstProb, page.item.blockedReason);
    let retryDelayMs: number | null = null;
    if (!isRobotsOrPolicyBlock) {
      if (isTransient5xxCandidate) {
        const itemHdrs =
          page.item.headers && typeof page.item.headers === 'object' && !Array.isArray(page.item.headers)
            ? (page.item.headers as Record<string, string | undefined>)
            : undefined;
        const rawRetryAfterHdr =
          typeof page.item.retryAfter === 'string' && page.item.retryAfter.trim()
            ? page.item.retryAfter
            : (itemHdrs?.['retry-after'] ?? itemHdrs?.['Retry-After'] ?? page.fetchResUsed.retryAfter);
        retryDelayMs = parsePolite5xxRetryDelayMs(rawRetryAfterHdr, now);
      } else if (isTransientSocketCandidate && isTransientSocketOrTimeoutProblem(firstProb)) {
        const politeMs = Math.max(1_000, hostAdapterPolicy.minIntervalMs ?? 0);
        const checkNow = params.now ?? Date.now();
        const remainingBudgetMs = now + timeoutMsOpt - checkNow;
        if (politeMs + 500 <= remainingBudgetMs) {
          retryDelayMs = politeMs;
        }
      }
    }
    if (retryDelayMs !== null) {
      if (retryDelayMs > 0) {
        await sleepFn(retryDelayMs);
      }
      const retryRes = await executeHubFetch(
        target,
        JSON.stringify(fetchCall),
        site,
        isTransient5xxCandidate ? `${source}:retry-5xx` : `${source}:retry-transient`,
        retentionMode,
        true,
        collectionId,
      );
      if (retryRes.status === 200) {
        page.fetchResUsed = retryRes;
        const parsedReply = JSON.parse(page.fetchResUsed.bodyText) as { results?: Array<Record<string, unknown>> };
        page.item = parsedReply.results?.[0] ?? {};
      }
    }
  }
}

export async function fetchPage(request: ScrapeRequest, plan: FetchPlan, fetchRes: HubFetchReply): Promise<FetchedPage> {
  const { params, normalizedUrl, selfHost } = request;
  const parsedReply = JSON.parse(fetchRes.bodyText) as { results?: Array<Record<string, unknown>> };
  const page: FetchedPage = {
    fetchResUsed: fetchRes,
    item: parsedReply.results?.[0] ?? {},
    postFetchNow: 0,
    isPdfResponse: false,
    rawBodyStr: '',
    effectiveBodyEncoding: undefined,
    finalUrl: normalizedUrl,
    nodeOffloadWarnings: [],
    isOriginMarkdown: false,
    originMarkdownBody: '',
    originMdCapTruncated: false,
    precomputedRawBase64: undefined,
    renderedViaOut: undefined,
    isHtmlBody: false,
    extracted: undefined,
  };
  await retryTransientFailure(request, plan, page);
  page.postFetchNow = params.now ?? Date.now();
  recordItemBypassOnSpan(request, page.item);

  page.isPdfResponse =
    typeof page.item.pdfEngine === 'string' ||
    (typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('application/pdf')) ||
    isLikelyPdfUrl(resolveValidatedFinalUrl(page.item.finalUrl, normalizedUrl, selfHost));
  return page;
}

export function readPageBody(request: ScrapeRequest, plan: FetchPlan, page: FetchedPage): void {
  const { rawBase64Explicit } = plan;
  const { normalizedUrl, selfHost, hostAdapterPolicy } = request;
  const decodedBase64Text =
    !page.isPdfResponse && !rawBase64Explicit && page.item.bodyEncoding === 'base64'
      ? decodeBase64TextWireBody(page.item.body, page.item.contentType)
      : null;
  page.rawBodyStr =
    decodedBase64Text !== null
      ? decodedBase64Text
      : typeof page.item.body === 'string' && page.item.bodyEncoding !== 'base64'
        ? page.item.body
        : '';
  page.effectiveBodyEncoding = decodedBase64Text !== null ? 'utf-8' : page.item.bodyEncoding;
  page.finalUrl = resolveValidatedFinalUrl(page.item.finalUrl, normalizedUrl, selfHost);

  if (!page.isPdfResponse && !rawBase64Explicit && page.rawBodyStr.length > 1_048_576) {
    const finalPolicy = page.finalUrl === normalizedUrl ? hostAdapterPolicy : resolveAdapterPolicyForUrl(page.finalUrl);
    page.rawBodyStr = sliceToPolicyMaxFetchBytes(page.rawBodyStr, finalPolicy.maxFetchBytes);
  }
}

export function readItemHeaders(page: FetchedPage): Record<string, string | undefined> | undefined {
  return page.item.headers && typeof page.item.headers === 'object' && !Array.isArray(page.item.headers)
    ? (page.item.headers as Record<string, string | undefined>)
    : undefined;
}

export function detectOriginMarkdown(page: FetchedPage): void {
  const rawTrimmedHead = page.rawBodyStr ? page.rawBodyStr.trimStart().slice(0, 64) : '';
  const looksLikeHtmlDocument = /^(?:<!doctype\b|<html\b)/i.test(rawTrimmedHead);
  page.isOriginMarkdown = Boolean(
    page.item.contentSource === 'origin-markdown' ||
      (page.rawBodyStr &&
        !page.isPdfResponse &&
        !looksLikeHtmlDocument &&
        typeof page.item.contentType === 'string' &&
        /^text\/(?:x-)?markdown\s*(?:;|$)/i.test(page.item.contentType.trim())),
  );
  // Never slice `rawBodyStr` before sanitization. If an origin-markdown document is between
  // `MAX_HTML_SCAN_CHARS` (2 MiB) and `MAX_WASM_INPUT_BYTES` (4 MiB), sanitize the ENTIRE document first
  // and apply `MAX_HTML_SCAN_CHARS` afterwards via fence-safe `finalizeScrapedMarkdown` slicing.
  // When the over-budget body was extracted on a Go node, `rawBodyStr` is cleared and the node's (unsanitized,
  // in-budget) Markdown is the origin-markdown body; it must still flow through `sanitizeMarkdown`.
  page.originMarkdownBody = page.rawBodyStr || (page.isOriginMarkdown && page.item.extractedOnNode === true && typeof page.item.markdown === 'string' ? page.item.markdown : '');
  page.originMdCapTruncated = page.isOriginMarkdown && page.originMarkdownBody.length > MAX_HTML_SCAN_CHARS;
}

export function noteRenderer(plan: FetchPlan, page: FetchedPage): void {
  const { renderMode } = plan;
  page.renderedViaOut =
    renderMode === 'always'
      ? 'browser'
      : page.item.rendered === true && (!page.rawBodyStr || hasExecutableScriptTag(page.rawBodyStr) || hasExternalOrWidgetIframeLinear(page.rawBodyStr).found)
        ? 'browser-auto'
        : undefined;
}
