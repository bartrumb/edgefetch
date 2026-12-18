/** Workday pages that answer with a redirect stub instead of the job. */

import { analyzeUrlRedirect, detectWorkdayRedirectStub, resolveAtsPreFetchSpec, type AtsPreFetchSpec } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import { resolveValidatedFinalUrl } from '../overflow';
import { detectPromptInjection } from '../scrape-advanced';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { finalizeScrapedMarkdown } from './markdown';
import type { FetchedPage } from './page-fetch';
import { redactPiiDeep, sanitizeRecordUrlsDeep } from './records';
import type { ScrapeRequest } from './request';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import type { ScrapeReply } from './types';

async function replyFromStubApi(
  request: ScrapeRequest,
  plan: FetchPlan,
  wdStub: NonNullable<ReturnType<typeof detectWorkdayRedirectStub>>,
  stubAts: AtsPreFetchSpec,
): Promise<ScrapeReply | null> {
  const {
    executeHubFetch,
    target,
    site,
    source,
    selfHost,
    hasCustomContentScoping,
    activeTracer,
    normalizedUrl,
    redactPii,
    includeImages,
    maxChars,
    checkPromptInjection,
    isPrivateScrape,
    stringFormats,
  } = request;
  const { retentionMode, collectionId, htmlFragToMd } = plan;
  try {
    const stubRes = await executeHubFetch(
      target,
      JSON.stringify({
        maxSeconds: 45,
        // Bodies over the WASM budget are omitted by the fetcher (the stub rescue then falls back) instead of
        // being pulled whole into the isolate.
        options: { includeBody: true, respectRobots: true, maxBytes: 16_777_216, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
        requests: [
          {
            id: `ats-${stubAts.id}`,
            url: stubAts.fetchUrl,
            method: stubAts.method,
            ...(stubAts.requestBody ? { requestBody: stubAts.requestBody } : {}),
            ...(stubAts.contentType ? { contentType: stubAts.contentType } : {}),
            kind: stubAts.kind,
            accept: stubAts.accept,
          },
        ],
      }),
      site,
      `${source}:workday-stub:${stubAts.id}`,
      retentionMode,
      true,
      collectionId,
    );
    if (stubRes.status === 200) {
      const stubParsed = JSON.parse(stubRes.bodyText) as { results?: Array<Record<string, unknown>> };
      const stubItem = stubParsed.results?.[0];
      const stubBody = typeof stubItem?.body === 'string' && stubItem.bodyEncoding !== 'base64' ? stubItem.body : '';
      const stubFormatted =
        stubItem &&
        isTrustedTwinRedirectUrl(stubAts.id, stubAts.fetchUrl, stubItem, selfHost) &&
        (stubItem.outcome === 'ok' || (stubItem.truncated === true && stubItem.status === 200)) &&
        stubBody
          ? stubAts.format(stubBody, wdStub.redirectUrl, htmlFragToMd)
          : null;
      if (stubFormatted && stubFormatted.markdown.trim().length > 0 && !hasCustomContentScoping) {
        setActiveSpanAttribute('edgefetch.adapter_id', stubAts.id, activeTracer ?? undefined);
        const stubRedirect = analyzeUrlRedirect(normalizedUrl, wdStub.redirectUrl);
        const cleanStubMd = redactPii ? redactPiiText(stubFormatted.markdown) : stubFormatted.markdown;
        const stubShapedFull = finalizeScrapedMarkdown(cleanStubMd, { isPdf: false, includeImages, baseUrl: wdStub.redirectUrl });
        const stubShaped =
          maxChars !== undefined
            ? finalizeScrapedMarkdown(cleanStubMd, { isPdf: false, includeImages, maxChars, baseUrl: wdStub.redirectUrl })
            : stubShapedFull;
        const stubJobPostingOut = stubFormatted.jobPosting
          ? redactPii
            ? redactPiiDeep(sanitizeRecordUrlsDeep(stubFormatted.jobPosting))
            : sanitizeRecordUrlsDeep(stubFormatted.jobPosting)
          : undefined;
        const stubJobsOut = stubFormatted.jobs
          ? redactPii
            ? redactPiiDeep(sanitizeRecordUrlsDeep(stubFormatted.jobs))
            : sanitizeRecordUrlsDeep(stubFormatted.jobs)
          : undefined;
        const stubTitleOut = sanitizeScrapedMetadataField(
          stubFormatted.title ? (redactPii ? redactPiiText(stubFormatted.title) : stubFormatted.title) : undefined,
          512,
        );
        if (checkPromptInjection) {
          const piStub = detectPromptInjection({
            markdown: [
              stubTitleOut ?? '',
              stubShapedFull.markdown,
              stubJobPostingOut ? JSON.stringify(stubJobPostingOut) : '',
              stubJobsOut ? JSON.stringify(stubJobsOut) : '',
            ]
              .filter(Boolean)
              .join('\n\n'),
          });
          if (piStub.detected) {
            await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
            return {
              status: 403,
              via: stubRes.via,
              body: {
                ok: false,
                ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
                url: normalizedUrl,
                finalUrl: wdStub.redirectUrl,
                error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
                message: `Prompt injection guard blocked page content (${piStub.triggers.join(', ')})`,
                triggers: piStub.triggers,
              },
            };
          }
        }
        await deleteOptionsScrapeCacheIfNoCache(request);
        return {
          status: 200,
          via: stubRes.via,
          body: {
            ok: true,
            cached: false,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
            pipelineVersion: SCRAPE_PIPELINE_VERSION,
            url: normalizedUrl,
            finalUrl: wdStub.redirectUrl,
            ...(stubRedirect.redirected ? stubRedirect : {}),
            status: stubItem?.status ?? 200,
            via: stubRes.via,
            extractorId: stubAts.id,
            contentState: 'active' as const,
            ...(stubJobPostingOut ? { jobPosting: stubJobPostingOut } : {}),
            ...(stubJobsOut ? { jobs: stubJobsOut } : {}),
            ...(stubFormatted.total !== undefined ? { total: stubFormatted.total } : {}),
            ...(stubFormatted.returned !== undefined ? { returned: stubFormatted.returned } : {}),
            ...(stubFormatted.nextCursor !== undefined ? { nextCursor: stubFormatted.nextCursor } : {}),
            ...(stringFormats.has('markdown') ? { markdown: stubShaped.markdown } : {}),
            ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(stubShaped.markdown) } : {}),
            ...(stringFormats.has('links') && stubFormatted.links ? { links: stubFormatted.links } : {}),
            ...(stubShaped.truncated
              ? {
                  truncated: true,
                  totalChars: stubShaped.totalChars,
                  nextOffset: stubShaped.nextOffset ?? stubShaped.markdown.length,
                  remainingChars: stubShaped.remainingChars ?? Math.max(0, (stubShaped.totalChars ?? 0) - (stubShaped.nextOffset ?? stubShaped.markdown.length)),
                }
              : stubFormatted.truncated !== undefined
                ? { truncated: stubFormatted.truncated }
                : {}),
            metadata: {
              title: stubTitleOut,
              wordCount: countTextWords(stubShaped.markdown),
              alternateMarkdownUrl: stubAts.fetchUrl,
              contentType: 'application/json',
            },
          },
        };
      }
    }
  } catch {
    // Fall back to following the stub in a browser if CXS stub resolution fails.
  }
  return null;
}

async function followStubInBrowser(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  wdStub: NonNullable<ReturnType<typeof detectWorkdayRedirectStub>>,
): Promise<void> {
  const {
    executeHubFetch,
    blockTrackersOpt,
    acceptLanguageOpt,
    mergedHeaders,
    onlyMainContent,
    site,
    source,
    params,
    selfHost,
  } = request;
  const { agentFormats, retentionMode, collectionId } = plan;
  try {
    const wdBrowserRes = await executeHubFetch(
      'agent',
      JSON.stringify({
        maxSeconds: 45,
        options: {
          includeBody: true,
          respectRobots: true,
          maxBytes: 16 * 1024 * 1024,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          timeoutMs: 40_000,
        },
        requests: [
          {
            id: 'wd-stub-render-1',
            url: wdStub.redirectUrl,
            kind: 'render',
            renderMode: 'always',
            ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
            ...(acceptLanguageOpt ? { acceptLanguage: acceptLanguageOpt } : {}),
            ...(Object.keys(mergedHeaders).length > 0 ? { headers: mergedHeaders } : {}),
            formats: agentFormats,
            onlyMainContent,
            waitSelector: '[data-automation-id="jobTitle"], [data-automation-id="jobFoundText"]',
            waitForMs: 2_200,
          },
        ],
      }),
      site,
      `${source}:workday-stub-render`,
      retentionMode,
      true,
      collectionId,
    );
    if (wdBrowserRes.status === 200) {
      const wdBrowserParsed = JSON.parse(wdBrowserRes.bodyText) as { results?: Array<Record<string, unknown>> };
      const wdBrowserItem = wdBrowserParsed.results?.[0];
      const wdBrowserBody =
        typeof wdBrowserItem?.body === 'string' && wdBrowserItem.bodyEncoding !== 'base64' ? wdBrowserItem.body : '';
      if (wdBrowserItem?.outcome === 'ok' && wdBrowserBody) {
        page.fetchResUsed = wdBrowserRes;
        page.item = wdBrowserItem;
        page.postFetchNow = params.now ?? Date.now();
        page.rawBodyStr = wdBrowserBody;
        page.finalUrl = resolveValidatedFinalUrl(wdBrowserItem.finalUrl, wdStub.redirectUrl, selfHost);
        page.renderedViaOut = 'browser-auto';
      }
    }
  } catch {
    // Keep original payload if no browser agent is available.
  }
}

export async function resolveWorkdayStub(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
): Promise<ScrapeReply | null> {
  const { canUseAtsAdapter, effectiveRenderMode } = plan;
  // Workday can answer with a `{"widget":"redirect","url":"/Workday","externalSpa":true}` stub: use the CXS API, or follow it in
  // a browser.
  const wdStub = !page.isPdfResponse && page.rawBodyStr ? detectWorkdayRedirectStub(page.rawBodyStr, page.finalUrl) : null;
  if (wdStub) {
    const stubAts = canUseAtsAdapter ? resolveAtsPreFetchSpec(wdStub.redirectUrl) : null;
    if (stubAts) {
      const stubReply = await replyFromStubApi(request, plan, wdStub, stubAts);
      if (stubReply) return stubReply;
    }
    if (effectiveRenderMode !== 'off') {
      await followStubInBrowser(request, plan, page, wdStub);
    }
  }
  return null;
}
