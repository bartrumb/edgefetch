/** Replies for pages that could not be fetched, after the fallbacks that may still read them. */

import { sha256HexString } from '../storage';
import { buildBlockedInfo } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import {
  DNS_NOT_FOUND_MESSAGE,
  isDnsNotFoundError,
  isSsrfBlockedError,
  scrubResolverIpFromError,
  SSRF_BLOCKED_INFO,
} from '../overflow';
import { detectPromptInjection } from '../scrape-advanced';
import { isEligibleForExternalSpaFallback, robotsFetchViaNode, tryExternalSpaFallback } from '../spa-fallback';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { classifyWireErrorItemWaf } from '../twin-transport';
import {
  classifyWafAndChallenge,
  isEligibleForWaybackFallback,
  refineBlockedInfo,
  tryFetchWaybackSnapshot,
  type WafClassification,
} from '../waf';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape } from './cache';
import { buildRobotsAlternativeHint } from './fetch-errors';
import type { FetchPlan } from './fetch-plan';
import { extractHtmlDocument } from './html-document';
import { applyQueryFocus, finalizeScrapedMarkdown } from './markdown';
import { getItemTrace, type FetchedPage } from './page-fetch';
import { runPdfOcrFallback } from './pdf';
import type { ScrapeRequest } from './request';
import { formatExternalSpaResponse } from './spa-reply';
import { countTextWords, redactPiiText, sanitizeScrapedTextOut } from './text';
import type { HubFetchReply, ScrapeReply } from './types';

/** No node ran the fetch: tries the external SPA renderer, else passes the error on. */
export async function buildDispatchFailureReply(
  request: ScrapeRequest,
  fetchRes: HubFetchReply,
): Promise<ScrapeReply> {
  const {
    hostAdapterPolicy,
    spaFallbackMode,
    normalizedUrl,
    env,
    executeHubFetch,
    site,
    onlyMainContent,
    waitForMsOpt,
    waitSelectorOpt,
    payload,
    selfHost,
    activeTracer,
  } = request;
  await deleteOptionsScrapeCacheIfNoCache(request);
  let errJson: Record<string, unknown> = { ok: false, error: 'scrape_failed' };
  try {
    errJson = { ok: false, ...(JSON.parse(fetchRes.bodyText) as Record<string, unknown>) };
  } catch {
    // ignore
  }
  const strictRobotsBlocksSpa1 =
    hostAdapterPolicy.strictRobots === true &&
    (spaFallbackMode === 'auto' || fetchRes.status === 403 || Boolean(errJson.waf));
  if (
    !strictRobotsBlocksSpa1 &&
    isEligibleForExternalSpaFallback({
      mode: spaFallbackMode,
      status: fetchRes.status,
      errorCode: errJson.error,
      problem: typeof errJson.message === 'string' ? errJson.message : '',
    })
  ) {
    const spaOut = await tryExternalSpaFallback({
      url: normalizedUrl,
      env,
      mode: spaFallbackMode,
      robotsAlreadyVerified: false,
      robotsFetchFn: robotsFetchViaNode(executeHubFetch, site),
      onlyMainContent,
      waitForMs: waitForMsOpt,
      waitSelector: waitSelectorOpt,
      noCache: Boolean(payload.noCache),
      ...(selfHost ? { selfHost } : {}),
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    if (spaOut) {
      return await formatExternalSpaResponse(request, spaOut);
    }
  }
  return {
    status: fetchRes.status,
    via: fetchRes.via,
    body: errJson,
    ...(fetchRes.retryAfter ? { retryAfter: fetchRes.retryAfter } : {}),
  };
}

/** A PDF the node could not read goes to the OCR container. */
async function replyFromOcrRescue(request: ScrapeRequest, page: FetchedPage): Promise<ScrapeReply | null> {
  const {
    ocrMode,
    hasPdfOcr,
    normalizedUrl,
    maxPagesCap,
    redactPii,
    payload,
    target,
    site,
    source,
    selfHost,
    isPrivateScrape,
    userId,
    env,
    executeHubFetch,
    includeImages,
    checkPromptInjection,
    maxChars,
    stringFormats,
  } = request;
  if (ocrMode !== 'off' && hasPdfOcr && page.item.outcome === 'error' && page.isPdfResponse) {
    const rescued = await runPdfOcrFallback({
      url: normalizedUrl,
      ocrParam: 'auto',
      maxOcrPages: maxPagesCap,
      redactPii,
      headers: payload.headers,
      target,
      site,
      source,
      selfHost,
      isPrivate: isPrivateScrape,
      userId,
      ephemeral: Boolean(payload.ephemeral),
      env,
      executeHubFetch,
    });
    if (rescued.ok && rescued.markdown.trim().length > 0) {
      const fullRescuedMd = finalizeScrapedMarkdown(rescued.markdown, { isPdf: true, includeImages }).markdown;
      if (checkPromptInjection) {
        const piRescuedOcr = detectPromptInjection({ markdown: fullRescuedMd });
        if (piRescuedOcr.detected) {
          await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
          return {
            status: 403,
            via: rescued.via,
            body: {
              ok: false,
              ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
              url: normalizedUrl,
              finalUrl: rescued.finalUrl,
              error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
              message: `Prompt injection guard blocked page content (${piRescuedOcr.triggers.join(', ')})`,
              triggers: piRescuedOcr.triggers,
            },
          };
        }
      }
      const shaped = finalizeScrapedMarkdown(fullRescuedMd, { isPdf: false, includeImages, maxChars });
      let rescuedMdArtifactId: string | undefined;
      if (env.ARTIFACTS && fullRescuedMd && payload.ephemeral !== true && (shaped.truncated || isPrivateScrape)) {
        const mdSha = await sha256HexString(fullRescuedMd);
        await putDerivedMarkdownForScrape(request, mdSha, fullRescuedMd);
        if (shaped.truncated) rescuedMdArtifactId = `md:${mdSha}`;
      }
      return {
        status: 200,
        via: rescued.via,
        body: {
          ok: true,
          cached: false,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          url: normalizedUrl,
          finalUrl: rescued.finalUrl,
          status: rescued.status,
          via: rescued.via,
          ...(rescued.contentSha256 ? { contentSha256: rescued.contentSha256 } : {}),
          ...(rescued.artifactId ? { artifactId: rescued.artifactId } : {}),
          ...(rescuedMdArtifactId ? { markdownArtifactId: rescuedMdArtifactId } : {}),
          ...(stringFormats.has('markdown') ? { markdown: shaped.markdown } : {}),
          ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(shaped.markdown) } : {}),
          ...(shaped.truncated
            ? { truncated: true, totalChars: shaped.totalChars, nextOffset: shaped.nextOffset ?? shaped.markdown.length }
            : {}),
          pdfEngine: rescued.pdfEngine,
          ...(rescued.ocr ? { ocr: rescued.ocr } : {}),
          metadata: { contentType: 'application/pdf' },
        },
      };
    }
  }
  return null;
}

async function replyFromSpaRenderer(
  request: ScrapeRequest,
  page: FetchedPage,
  problemText: string,
  errWaf: WafClassification | null,
): Promise<ScrapeReply | null> {
  const {
    hostAdapterPolicy,
    spaFallbackMode,
    detectOnlyJsonLdOnly,
    normalizedUrl,
    env,
    executeHubFetch,
    site,
    onlyMainContent,
    waitForMsOpt,
    waitSelectorOpt,
    payload,
    selfHost,
    activeTracer,
  } = request;
  // External SPA renderer (Crawl4AI / Firecrawl) after a local browser or transport failure; never after robots.txt, 403, 429
  // or a challenge.
  const strictRobotsBlocksSpa2 =
    hostAdapterPolicy.strictRobots === true &&
    (spaFallbackMode === 'auto' || page.item.status === 403 || page.item.outcome === 'challenge' || Boolean(errWaf));
  if (
    !strictRobotsBlocksSpa2 &&
    !detectOnlyJsonLdOnly &&
    isEligibleForExternalSpaFallback({
      mode: spaFallbackMode,
      outcome: page.item.outcome,
      status: page.item.status,
      problem: problemText,
      waf: errWaf,
    })
  ) {
    const spaOut = await tryExternalSpaFallback({
      url: normalizedUrl,
      env,
      mode: spaFallbackMode,
      robotsAlreadyVerified: false,
      robotsFetchFn: robotsFetchViaNode(executeHubFetch, site),
      onlyMainContent,
      waitForMs: waitForMsOpt,
      waitSelector: waitSelectorOpt,
      noCache: Boolean(payload.noCache),
      ...(selfHost ? { selfHost } : {}),
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    if (spaOut) {
      return await formatExternalSpaResponse(request, spaOut);
    }
  }
  return null;
}

async function replyFromWayback(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  problemText: string,
  errWaf: WafClassification | null,
): Promise<ScrapeReply | null> {
  const { waybackFallback, retentionMode } = plan;
  const {
    normalizedUrl,
    target,
    site,
    source,
    executeHubFetch,
    onlyMainContent,
    redactPii,
    includeImages,
    includeTags,
    excludeTags,
    checkPromptInjection,
    focusQuery,
    maxChars,
    isPrivateScrape,
    stringFormats,
  } = request;
  // Opt-in Internet Archive fallback for link rot: only on 5xx / DNS-dead failures, never on robots/403/429/challenges.
  if (
    waybackFallback &&
    isEligibleForWaybackFallback({
      outcome: page.item.outcome,
      status: page.item.status,
      problem: problemText,
      waf: errWaf,
    })
  ) {
    const wb = await tryFetchWaybackSnapshot({
      url: normalizedUrl,
      target,
      site,
      source,
      artifactRetention: retentionMode === 'off' ? 'off' : 'transient',
      executeHubFetch,
    });
    if (wb) {
      const wbDoc = extractHtmlDocument(wb.rawBody, {
        baseUrl: normalizedUrl,
        onlyMainContent,
        redactPii,
        includeImages,
        ...(includeTags.length > 0 ? { includeTags } : {}),
        ...(excludeTags.length > 0 ? { excludeTags } : {}),
      });
      const cleanWbMd = wbDoc.markdown.trim() || wb.rawBody.trim();
      const wbFull = finalizeScrapedMarkdown(redactPii ? redactPiiText(cleanWbMd) : cleanWbMd, {
        isPdf: false,
        includeImages,
        baseUrl: normalizedUrl,
      });
      if (checkPromptInjection) {
        const piWb = detectPromptInjection({
          markdown: [wbDoc.title ?? '', wbDoc.description ?? '', cleanWbMd].filter(Boolean).join('\n\n'),
          rawHtml: wb.rawBody,
        });
        if (piWb.detected) {
          await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
          return {
            status: 403,
            via: wb.via,
            body: {
              ok: false,
              url: normalizedUrl,
              finalUrl: normalizedUrl,
              error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
              message: `Prompt injection guard blocked page content (${piWb.triggers.join(', ')})`,
              triggers: piWb.triggers,
            },
          };
        }
      }
      const wbFocused = applyQueryFocus(focusQuery, wbFull.markdown);
      const wbShaped =
        wbFocused.queryFiltered || maxChars !== undefined
          ? finalizeScrapedMarkdown(wbFocused.markdown, { isPdf: false, includeImages, maxChars, baseUrl: normalizedUrl })
          : wbFull;
      return {
        status: 200,
        via: wb.via,
        body: {
          ok: true,
          cached: false,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          url: normalizedUrl,
          finalUrl: normalizedUrl,
          status: 200,
          via: wb.via,
          contentSource: 'wayback',
          waybackSnapshotUrl: wb.snapshotUrl,
          waybackTimestamp: wb.timestamp,
          ...(stringFormats.has('markdown') ? { markdown: wbShaped.markdown } : {}),
          ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(wbDoc.text || wbShaped.markdown) } : {}),
          ...(stringFormats.has('links') ? { links: wbDoc.links } : {}),
          ...(wbFocused.queryFiltered ? { queryFiltered: true, chunks: wbFocused.chunks } : {}),
          metadata: {
            ...(wbDoc.title ? { title: wbDoc.title } : {}),
            ...(wbDoc.description ? { description: wbDoc.description } : {}),
            wordCount: countTextWords(wbFull.markdown),
            contentType: wb.contentType,
          },
        },
      };
    }
  }
  return null;
}

/** The origin refused or failed: tries the fallbacks the request allows, else says what went wrong. */
export async function buildPageFailureReply(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
): Promise<ScrapeReply> {
  const { activeTracer, normalizedUrl, isPrivateScrape } = request;
  await deleteOptionsScrapeCacheIfNoCache(request);
  const ocrReply = await replyFromOcrRescue(request, page);
  if (ocrReply) return ocrReply;
  const problemText = String(page.item.problem ?? 'Origin scrape did not return HTTP 2xx');
  const isPaymentRequiredErr = page.item.status === 402 || page.item.outcome === 'payment_required';
  const { rawErrBody, errWaf } = classifyWireErrorItemWaf(page.item, { skipPaymentRequired: isPaymentRequiredErr });

  const spaReply = await replyFromSpaRenderer(request, page, problemText, errWaf);
  if (spaReply) return spaReply;

  const waybackReply = await replyFromWayback(request, plan, page, problemText, errWaf);
  if (waybackReply) return waybackReply;

  const scrubbedProblem = scrubResolverIpFromError(problemText);
  const errItemTrace = getItemTrace(page.item);
  if (!isPaymentRequiredErr && !errWaf && isDnsNotFoundError(page.item.outcome, scrubbedProblem)) {
    setActiveSpanAttribute('edgefetch.outcome', 'dns_not_found', activeTracer ?? undefined);
    return {
      status: 422,
      via: page.fetchResUsed.via,
      body: {
        ok: false,
        url: normalizedUrl,
        outcome: 'dns_not_found',
        error: 'dns_not_found',
        retryable: false,
        status: 422,
        message: DNS_NOT_FOUND_MESSAGE,
        problem: scrubbedProblem || DNS_NOT_FOUND_MESSAGE,
        ...(errItemTrace ? { trace: errItemTrace } : {}),
      },
    };
  }
  if (!isPaymentRequiredErr && !errWaf && isSsrfBlockedError(page.item.outcome, scrubbedProblem)) {
    setActiveSpanAttribute('edgefetch.outcome', 'blocked', activeTracer ?? undefined);
    return {
      status: 403,
      via: page.fetchResUsed.via,
      body: {
        ok: false,
        url: normalizedUrl,
        outcome: 'blocked',
        error: 'blocked',
        retryable: false,
        status: page.item.status ?? 403,
        message: SSRF_BLOCKED_INFO.message,
        blocked: { ...SSRF_BLOCKED_INFO },
        ...(errItemTrace ? { trace: errItemTrace } : {}),
      },
    };
  }

  const effectiveOutcome = isPaymentRequiredErr
    ? 'payment_required'
    : errWaf
      ? 'challenge'
      : page.item.status === 404 && (page.item.outcome === 'gone' || page.item.outcome === 'error')
        ? 'not_found'
        : (page.item.outcome ?? 'error');
  if (errWaf?.vendor) {
    setActiveSpanAttribute('edgefetch.waf.vendor', errWaf.vendor, activeTracer ?? undefined);
  }
  // Trace label only: a path the site's robots.txt excludes is a correct refusal, not a failure. The reply is unchanged.
  const isRobotsRefusal = effectiveOutcome === 'error' && /^robots\.txt disallowed/i.test(scrubbedProblem ?? '');
  setActiveSpanAttribute(
    'edgefetch.outcome',
    isRobotsRefusal ? 'robots_disallowed' : String(effectiveOutcome),
    activeTracer ?? undefined,
  );
  const effectiveProb = errWaf ? errWaf.summary : scrubbedProblem;
  const robotsHint =
    /robots\.txt disallowed/i.test(effectiveProb) && !/^robots_unreachable\b/i.test(effectiveProb)
      ? buildRobotsAlternativeHint(normalizedUrl)
      : undefined;
  const itemPaymentHeaders =
    page.item.paymentHeaders && typeof page.item.paymentHeaders === 'object' && !Array.isArray(page.item.paymentHeaders)
      ? (page.item.paymentHeaders as Record<string, string | undefined>)
      : undefined;
  const rawBlockedInfo = buildBlockedInfo(normalizedUrl, effectiveOutcome, effectiveProb, page.item.status, {
    headers: itemPaymentHeaders,
    rawBody: rawErrBody,
  });
  const itemHeadersObj =
    page.item.headers && typeof page.item.headers === 'object' && !Array.isArray(page.item.headers)
      ? (page.item.headers as Record<string, unknown>)
      : undefined;
  const itemHeaderRetryAfter =
    typeof itemHeadersObj?.['retry-after'] === 'string' && itemHeadersObj['retry-after'].trim()
      ? itemHeadersObj['retry-after'].trim()
      : typeof itemHeadersObj?.['Retry-After'] === 'string' && itemHeadersObj['Retry-After'].trim()
        ? itemHeadersObj['Retry-After'].trim()
        : undefined;
  const rawRetryAfter =
    typeof page.item.retryAfter === 'string' && page.item.retryAfter.trim()
      ? page.item.retryAfter.trim()
      : (itemHeaderRetryAfter ??
        (typeof page.fetchResUsed.retryAfter === 'string' && page.fetchResUsed.retryAfter.trim()
          ? page.fetchResUsed.retryAfter.trim()
          : undefined));
  const blockedInfo = refineBlockedInfo({
    url: normalizedUrl,
    outcome: effectiveOutcome,
    problem: effectiveProb,
    status: page.item.status,
    retryAfter: rawRetryAfter,
    baseBlocked: rawBlockedInfo,
  });
  const retryAfterOut =
    page.item.status === 429
      ? rawRetryAfter ??
        (typeof (blockedInfo as { retryAfterSeconds?: unknown } | undefined)?.retryAfterSeconds === 'number' &&
        Number.isFinite((blockedInfo as { retryAfterSeconds: number }).retryAfterSeconds)
          ? String(Math.max(0, Math.floor((blockedInfo as { retryAfterSeconds: number }).retryAfterSeconds)))
          : typeof (blockedInfo as { retryAfter?: unknown } | undefined)?.retryAfter === 'string' &&
              (blockedInfo as { retryAfter: string }).retryAfter.trim()
            ? (blockedInfo as { retryAfter: string }).retryAfter.trim()
            : undefined)
      : undefined;
  return {
    status: isPaymentRequiredErr
      ? 402
      : page.item.status === 429
        ? 429
        : effectiveOutcome === 'challenge'
          ? 403
          : effectiveOutcome === 'too_large'
            ? 413
            : 422,
    via: page.fetchResUsed.via,
    ...(retryAfterOut ? { retryAfter: retryAfterOut } : {}),
    body: {
      ok: false,
      ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      url: normalizedUrl,
      outcome: effectiveOutcome,
      status: page.item.status ?? (isPaymentRequiredErr ? 402 : 0),
      problem: effectiveProb,
      ...(effectiveOutcome === 'too_large' ? { retryable: false } : {}),
      ...(errWaf ? { waf: errWaf } : {}),
      ...(robotsHint ? { hint: robotsHint } : {}),
      ...(blockedInfo ? { blocked: blockedInfo } : {}),
      ...(errItemTrace ? { trace: errItemTrace } : {}),
    },
  };
}

export function classifyOkPageChallenge(page: FetchedPage): WafClassification | null {
  // HTTP 200 WAF/CAPTCHA interstitials can arrive as HTML or as origin-markdown, so both are checked.
  const wafSourceStr = page.rawBodyStr || (typeof page.item.markdown === 'string' ? page.item.markdown : '');
  const okWafMatch =
    (page.item.waf && typeof page.item.waf === 'object' ? (page.item.waf as WafClassification) : null) ??
    (!page.isPdfResponse && wafSourceStr
      ? classifyWafAndChallenge({ status: typeof page.item.status === 'number' ? page.item.status : 200, rawBody: wafSourceStr })
      : null);
  return okWafMatch;
}

export async function buildOkPageChallengeReply(
  request: ScrapeRequest,
  page: FetchedPage,
  okWafMatch: WafClassification,
): Promise<ScrapeReply> {
  const { activeTracer, normalizedUrl } = request;
  await deleteOptionsScrapeCacheIfNoCache(request);
  setActiveSpanAttribute('edgefetch.waf.vendor', okWafMatch.vendor, activeTracer ?? undefined);
  setActiveSpanAttribute('edgefetch.outcome', 'challenge', activeTracer ?? undefined);
  const blockedInfo = refineBlockedInfo({
    url: page.finalUrl,
    outcome: 'challenge',
    problem: okWafMatch.summary,
    status: page.item.status,
    baseBlocked: buildBlockedInfo(page.finalUrl, 'challenge', okWafMatch.summary, page.item.status),
  });
  return {
    status: 403,
    via: page.fetchResUsed.via,
    body: {
      ok: false,
      url: normalizedUrl,
      finalUrl: page.finalUrl,
      outcome: 'challenge',
      status: page.item.status ?? 200,
      problem: okWafMatch.summary,
      waf: okWafMatch,
      ...(blockedInfo ? { blocked: blockedInfo } : {}),
    },
  };
}
