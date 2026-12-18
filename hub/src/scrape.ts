/**
 * Entry point of the scrape pipeline (`POST /v1/scrape` and MCP `scrape`). `executeScrapeCall` lists the steps in order;
 * each step lives in `./scrape/`. Everything other modules use from the pipeline is re-exported here.
 */

import { buildDetectOnlyErrorResponse, extractDetectOnlyJsonLdDoc } from './detect-only';
import { tryFetchCmsAutoTwin, type CmsAutoTwinResult } from './extractors/cms-twins';
import { distillCapturedJsonResponses, type HydratedFrameworkStateResult } from './extractors/framework-hydration';
import {
  enrichShopifyProductFromJson,
  enrichWooCommerceProductFromStoreApi,
  extractShopifyCurrencyFromHtml,
  extractWooCommerceCatalogHtml,
  formatMagento2RenderInfoJson,
  formatSfccProductVariationJson,
  formatShopifyProductsFeedTwin,
  formatSquarespaceCommerceJson,
  formatWcStoreApiListTwin,
  isMagento2HtmlOrHeaders,
  isSfccDemandwareHtmlOrHeaders,
  isShopifyHtmlOrHeaders,
  isSquarespaceCommerceHtmlOrHeaders,
  isWooCommerceHtmlOrHeaders,
  resolveCustomDomainShopifyCollectionTwinUrl,
  resolveCustomDomainShopifyProductTwinUrl,
  resolveCustomDomainWooCommerceCatalogTwinUrl,
  resolveCustomDomainWooCommerceProductTwinUrl,
  resolveMagento2RenderInfoTwinUrl,
  resolveSfccProductVariationTwinUrl,
  resolveSquarespaceCommerceTwinUrl,
  responseCurrency,
  type TwinFormattedDoc,
} from './extractors/registry';
import {
  extractUniversalSchemaOrg,
  inspectRawSchemaOrgJsonLdLinear,
  missingSchemaHeaderMarkdown,
  type UniversalSchemaOrgResult,
} from './extractors/schema-org';
import { enrichCpscRecallFromSaferProducts, resolveAndFetchPlatformCompanionTwin } from './extractors/twin-companions';
import {
  detectSiteFrameworkLinear,
  extractInertiaPagePropsLinear,
  type BrowserFrameworkGlobals,
} from './framework-detect';
import { sha256HexBytes, sha256HexString } from './ingest';
import {
  analyzeUrlRedirect,
  buildBlockedInfo,
  chunkJsonRecords,
  detectWorkdayRedirectStub,
  extractJobPostingJsonLd,
  filterJsonRecordsRaw,
  formatJobPostingHeaderMarkdown,
  hasExecutableScriptTag,
  inspectRawJobPostingJsonLdLinear,
  isThinScriptedPage,
  resolveAtsPreFetchSpec,
  type StructuredJobPosting,
} from './jobs';
import {
  extractJsonWithOptionalLlm,
  resolveLlmConfig,
  summarizeMarkdownWithOptionalLlm,
  type LlmEnvBindings,
} from './llm';
import { computeMarkdownChanges } from './map-crawl';
import { getActiveRequestTracer, setActiveSpanAttribute, type RequestTracer } from './otel';
import { resolveValidatedFinalUrl, validatePublicHttpsTargetUrl } from './overflow';
import { appendAdapterPackTrace, getActiveAdapterPackSeq, type PackEnvFlags } from './pack-verify';
import { MAX_HTML_SCAN_CHARS } from './safe-input';
import {
  detectPromptInjection,
  encodeBodyToRawBase64,
  extractHtmlAttributesBySelectors,
  extractListRecords,
  extractStructuredProduct,
  splitPdfPagesAndMarkers,
} from './scrape-advanced';
import { D1FtsSearchIndex, rankChunksInMemory } from './search-index';
import { isEligibleForExternalSpaFallback, tryExternalSpaFallback } from './spa-fallback';
import {
  isPrivateRequestPayload,
  isValidSha256Hex,
  primeSanitizedMarkdownCache,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  writeArtifactToR2,
  type OptionalStorageBindings,
} from './storage';
import { isTrustedTwinRedirectUrl, selectRawBodyForContentState, wireItemHeaders } from './twin-transport';
import {
  classifyContentState,
  classifyWafAndChallenge,
  hasExternalOrWidgetIframeLinear,
  recoverSsrHydrationContent,
  refineBlockedInfo,
  type ContentState,
  type WafClassification,
} from './waf';
import { isWasmInputBudgetExceededError, MAX_WASM_INPUT_BYTES } from './wasm-bridge';
import { isWikipediaHost, parseWikipediaArticleUrl } from './wikipedia';
import { replyFromJobBoard } from './scrape/ats';
import {
  deleteOptionsScrapeCacheIfNoCache,
  loadPreviousMarkdown,
  writeOptionsScrapeCache,
  writePrivateCachedScrape,
} from './scrape/cache';
import { replyFromCache, replyFromNotModified } from './scrape/cached-reply';
import { replyFromKnownCompanionMd } from './scrape/companion-md';
import { buildFetchPlan } from './scrape/fetch-plan';
import { replyFromGitHubBlob, replyFromGitHubCommit } from './scrape/github';
import {
  defaultFaviconForUrl,
  extractHtmlDocument,
  extractStructuredJsonFromPageWithDiagnostics,
  extractYouTubeWatchMetadataFromHtml,
  formatInertiaPagePropsToMarkdown,
  isTinyOrAvatarImageUrl,
} from './scrape/html-document';
import {
  isSameHttpsOriginAs,
  parseLlmsTxt,
  recordCompanionMdLinksFromLlmsPayload,
  recordOriginLlmsAbsent,
} from './scrape/llms-txt';
import {
  applyQueryFocus,
  computeMarkdownBudgetWithRecords,
  extractMarkdownLinksAndImages,
  finalizeScrapedMarkdown,
  sliceMarkdownWithOffsetAndMaxChars,
} from './scrape/markdown';
import {
  buildOverBudgetEdgeResponse,
  leaseIsolateMemory,
  offloadOverBudgetPage,
  readNodeOffloadRules,
  replyIfStillOverBudget,
  replyWhileIsolateBusy,
} from './scrape/over-budget';
import { buildDispatchFailureReply, buildPageFailureReply } from './scrape/page-failure';
import { fetchPage, getItemTrace, readPageBody, recordItemBypassOnSpan } from './scrape/page-fetch';
import { replyWithLargeText } from './scrape/page-reply-early';
import { replyFromForcedOcr, runPdfOcrFallback, type PdfOcrContainerReply } from './scrape/pdf';
import {
  applyRecordsMaxCharsBudget,
  backfillProductFromRecord,
  capInlineChunksToBudget,
  capInlineRecordsToBudget,
  redactPiiDeep,
  resolveScrapeMaxChars,
  sanitizeNodeSuppliedUrls,
  sanitizeRecordUrlsDeep,
} from './scrape/records';
import { parseScrapeRequest } from './scrape/request';
import { capActionScreenshots, storeScreenshotArtifactIfEnabled } from './scrape/screenshots';
import {
  boundToSanitizerBudget,
  countTextWords,
  decodeBase64ToBytes,
  decodeHtmlEntities,
  exactUtf8ByteLen,
  makeSafeCodeFence,
  redactPiiText,
  redactPiiTextReportingCut,
  sanitizeScrapedMetadataField,
  sanitizeScrapedTextOut,
  sanitizeScrapedTimestampField,
} from './scrape/text';
import {
  detectUnsupportedBinaryPayload,
  extractPdfTitle,
  formatDelimitedTableToMarkdown,
  formatFeedXmlToMarkdown,
  formatGitPatchToMarkdown,
  formatIcalendarToMarkdown,
  formatSourceCodeUrlToMarkdown,
  formatVcardToMarkdown,
  parseGitHubBlobRawTarget,
  tryParseJsonPayloadForScrape,
} from './scrape/text-formats';
import { replyFromRegistryTwin } from './scrape/twin';
import type { AdapterAttempts, ExtractedDocument, ScrapeCallParams, ScrapedImage, ScrapeReply } from './scrape/types';

export { recognizeAndHardenMarkdownFences, sanitizeMarkdownPageSlice, stripInvisibleSmugglingChars } from './scrape-advanced';
export { isSameApiEndpointOriginAndPath } from './api-keys';
export {
  decodeBase64ArchiveMagicPrefix,
  decodeBoundedGzipTsvFromBase64,
  fetchNostrRelayNip01Events,
  isTrustedTwinRedirectUrl,
  isTwinRedirectedToErrorPage,
} from './twin-transport';
export { SCRAPE_PIPELINE_VERSION } from './storage';
export {
  type BrandingProfile,
  type ExtractedDocument,
  type LlmsLinkItem,
  type ParsedLlmsTxt,
  type ScrapedImage,
  type ScrapeRequestPayload,
} from './scrape/types';
export {
  decodeHtmlEntities,
  decodeMarkdownEntities,
  encodeBytesToBase64,
  makeSafeCodeFence,
  redactPiiText,
  redactPiiTextReportingCut,
  sanitizeScrapedMetadataField,
  sanitizeScrapedTimestampField,
} from './scrape/text';
export {
  extractHtmlDocument,
  extractStructuredJsonFromPage,
  extractStructuredJsonFromPageWithDiagnostics,
  extractYouTubeTranscriptFromHtml,
  extractYouTubeWatchMetadataFromHtml,
  formatInertiaPagePropsToMarkdown,
} from './scrape/html-document';
export {
  lookupCompanionMdUrl,
  parseLlmsTxt,
  recordCompanionMdUrl,
  resetCompanionMdCacheForTests,
  resetOriginLlmsCacheForTests,
} from './scrape/llms-txt';
export { deriveMarkdownDocument, type DeriveDocumentResult } from './scrape/derive-document';
export {
  deleteOptionsScrapeCache,
  hashCallerCookies,
  lookupCachedScrape,
  lookupOptionsScrapeCache,
  lookupPrivateCachedScrape,
  lookupRevalidationCandidate,
  touchRevalidatedPage,
  writeOptionsScrapeCache,
  writePrivateCachedScrape,
  type PrivateCachedScrapeRecord,
} from './scrape/cache';
export {
  extractMarkdownLinksAndImages,
  finalizeScrapedMarkdown,
  parseMarkdownFrontmatter,
  sanitizeInlineHtmlInMarkdown,
  sliceMarkdownWithOffsetAndMaxChars,
} from './scrape/markdown';
export {
  backfillProductFromRecord,
  capInlineRecordsToBudget,
  redactPiiDeep,
  resolveScrapeMaxChars,
  sanitizeNodeSuppliedUrls,
  sanitizeRecordUrlsDeep,
} from './scrape/records';
export {
  detectUnsupportedBinaryPayload,
  extractPdfTitle,
  formatDelimitedTableToMarkdown,
  formatFeedXmlToMarkdown,
  formatGitPatchToMarkdown,
  formatIcalendarToMarkdown,
  formatJupyterNotebookToMarkdown,
  formatOpenApiSpecToMarkdown,
  formatSourceCodeUrlToMarkdown,
  formatVcardToMarkdown,
  sniffLargeStructuredJsonKind,
  tryParseJsonPayloadForScrape,
} from './scrape/text-formats';
export { cleanPdfMarkdown, hasPdfMagicHeader } from './scrape/pdf';
export { executeInteractCall, type InteractRequestPayload } from './scrape/interact';

async function scrapeSteps(callParams: ScrapeCallParams, tracer: RequestTracer | null): Promise<ScrapeReply> {
  const parsed = await parseScrapeRequest(callParams, tracer);
  if (parsed.reply) return parsed.reply;
  const { request } = parsed;
  const {
    params,
    activeTracer,
    payload,
    env,
    normalizedUrl,
    selfHost,
    parsedUrl,
    now,
    detectOnlyJsonLdOnly,
    userId,
    isPrivateScrape,
    source,
    executeHubFetch,
    detectOnlyHit,
    stringFormats,
    inlineActions,
    allowPageKeyTwins,
    hostAdapterPolicy,
    jsonSchemaSpec,
    attributesSpec,
    changeTrackingSpec,
    pdfParserOpts,
    onlyMainContent,
    includeTags,
    excludeTags,
    waitForMsOpt,
    waitSelectorOpt,
    includeImages,
    redactPii,
    checkPromptInjection,
    maxChars,
    acceptLanguageOpt,
    mergedHeaders,
    discoverLlmsTxt,
    spaFallbackMode,
    blockTrackersOpt,
    ocrMode,
    maxPagesCap,
    focusQuery,
    hasPdfOcr,
    target,
    site,
    baseOptionsCacheEligible,
    scrapeOptionsHash,
    hasNonDefaultCacheOptionsWithoutRedact,
    canUseOptionsR2Cache,
    needsLiveHtml,
    hasCustomContentScoping,
    needsDomForTwin,
  } = request;

  const prevMarkdownForChanges = await loadPreviousMarkdown(request);

  const cachedReply = await replyFromCache(request);
  if (cachedReply) return cachedReply;

  const ocrReply = await replyFromForcedOcr(request, prevMarkdownForChanges);
  if (ocrReply) return ocrReply;

  const planned = await buildFetchPlan(request);
  if (planned.reply) return planned.reply;
  const { plan } = planned;
  const {
    renderMode,
    agentFormats,
    jsonFilterStr,
    retentionMode,
    collectionId,
    scopedUserCollectionId,
    rawBase64Explicit,
    effectiveRenderMode,
    fetchCall,
    htmlFragToMd,
    fetchBoundedTwin,
    canUseAtsAdapter,
    atsSpec,
  } = plan;
  const adapters: AdapterAttempts = { reusedTwinFetchRes: null, registryTwin: null, registryTwinFailure: '' };
  const jobBoardReply = await replyFromJobBoard(request, plan, adapters);
  if (jobBoardReply) return jobBoardReply;

  const blobReply = await replyFromGitHubBlob(request, plan);
  if (blobReply) return blobReply;

  const commitReply = await replyFromGitHubCommit(request, plan);
  if (commitReply) return commitReply;

  const twinReply = await replyFromRegistryTwin(request, plan, adapters);
  if (twinReply) return twinReply;

  const companionReply = await replyFromKnownCompanionMd(request, plan);
  if (companionReply) return companionReply;
  const { registryTwin, registryTwinFailure } = adapters;

  const fetchRes =
    adapters.reusedTwinFetchRes ?? (await executeHubFetch(target, JSON.stringify(fetchCall), site, source, retentionMode, true, collectionId));
  if (fetchRes.status !== 200) {
    return await buildDispatchFailureReply(request, fetchRes);
  }

  const page = await fetchPage(request, plan, fetchRes);

  if (page.item.outcome !== 'ok') {
    return await buildPageFailureReply(request, plan, page);
  }

  const largeTextReply = await replyWithLargeText(request, page);
  if (largeTextReply) return largeTextReply;

  const notModifiedReply = await replyFromNotModified(request, plan, page);
  if (notModifiedReply) return notModifiedReply;

  readPageBody(request, plan, page);

  const offload = readNodeOffloadRules(request);
  await offloadOverBudgetPage(request, plan, page, offload);

  const nodeMdStr = typeof page.item.markdown === 'string' ? page.item.markdown : '';

  const overBudgetReply = await replyIfStillOverBudget(request, plan, page, offload, nodeMdStr);
  if (overBudgetReply) return overBudgetReply;

  const isolateLease = await leaseIsolateMemory(page, nodeMdStr);
  if (!isolateLease) {
    return await replyWhileIsolateBusy(request, plan, page, offload);
  }

  try {
  page.renderedViaOut = renderMode === 'always'
      ? 'browser'
      : page.item.rendered === true && (!page.rawBodyStr || hasExecutableScriptTag(page.rawBodyStr) || hasExternalOrWidgetIframeLinear(page.rawBodyStr).found)
        ? 'browser-auto'
        : undefined;

  const rawTrimmedHead = page.rawBodyStr ? page.rawBodyStr.trimStart().slice(0, 64) : '';
  const looksLikeHtmlDocument = /^(?:<!doctype\b|<html\b)/i.test(rawTrimmedHead);
  const isOriginMarkdown = Boolean(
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
  // in-budget) Markdown is the origin-markdown body; it must still flow through the edge sanitizer below.
  const originMarkdownBody =
    page.rawBodyStr || (isOriginMarkdown && page.item.extractedOnNode === true && typeof page.item.markdown === 'string' ? page.item.markdown : '');
  const originMdCapTruncated = isOriginMarkdown && originMarkdownBody.length > MAX_HTML_SCAN_CHARS;

  // HTTP 200 WAF/CAPTCHA interstitials can arrive as HTML or as origin-markdown, so both are checked.
  const wafSourceStr = page.rawBodyStr || (typeof page.item.markdown === 'string' ? page.item.markdown : '');
  const okWafMatch =
    (page.item.waf && typeof page.item.waf === 'object' ? (page.item.waf as WafClassification) : null) ??
    (!page.isPdfResponse && wafSourceStr
      ? classifyWafAndChallenge({ status: typeof page.item.status === 'number' ? page.item.status : 200, rawBody: wafSourceStr })
      : null);
  if (okWafMatch) {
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

  // Workday can answer with a `{"widget":"redirect","url":"/Workday","externalSpa":true}` stub: use the CXS API, or follow it in
  // a browser.
  const wdStub = !page.isPdfResponse && page.rawBodyStr ? detectWorkdayRedirectStub(page.rawBodyStr, page.finalUrl) : null;
  if (wdStub) {
    const stubAts = canUseAtsAdapter ? resolveAtsPreFetchSpec(wdStub.redirectUrl) : null;
    if (stubAts) {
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
        // Fall back to browser follow below if CXS stub resolution fails.
      }
    }
    if (effectiveRenderMode !== 'off') {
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
  }

  const rawBodyOverWasmBudgetForRawBase64 =
    rawBase64Explicit && !page.isPdfResponse && page.rawBodyStr.length > 0 && exactUtf8ByteLen(page.rawBodyStr) > MAX_WASM_INPUT_BYTES;
  const rawBase64OnlyRequest =
    stringFormats.size === 1 && stringFormats.has('rawBase64') && !jsonSchemaSpec && !attributesSpec;
  const shouldSkipPdfEarlyReturn = page.isPdfResponse && pdfParserOpts.skipPdfParsing;
  if (shouldSkipPdfEarlyReturn || (rawBase64Explicit && rawBase64OnlyRequest && rawBodyOverWasmBudgetForRawBase64)) {
    if (!page.isPdfResponse && checkPromptInjection && page.rawBodyStr.length > 0) {
      const piRawCheck = detectPromptInjection({ markdown: '', rawHtml: page.rawBodyStr });
      if (piRawCheck.detected) {
        await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
        return {
          status: 403,
          via: page.fetchResUsed.via,
          body: {
            ok: false,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
            url: normalizedUrl,
            finalUrl: page.finalUrl,
            error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
            message: `Prompt injection guard blocked page content (${piRawCheck.triggers.join(', ')})`,
            triggers: piRawCheck.triggers,
          },
        };
      }
    }
    await deleteOptionsScrapeCacheIfNoCache(request);
    const rawB64 = encodeBodyToRawBase64(page.item);
    // `parsers: []` (and rawBase64-only >4 MiB responses) return early, so they need their own artifact reference and
    // omission warning: without them a body too large to return inline produced `ok: true` with neither `rawBase64`
    // nor any way to fetch the bytes.
    const skipArt = !isPrivateScrape
      ? (page.item.artifact as { blobSha256?: string; contentSha256?: string } | undefined)
      : undefined;
    const skipOmitted = rawB64 === undefined && (page.item.bodyBase64Omitted === true || page.item.bodyOmitted === true);
    return {
      status: 200,
      via: page.fetchResUsed.via,
      body: {
        ok: true,
        cached: false,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        url: normalizedUrl,
        finalUrl: page.finalUrl,
        status: page.item.status ?? 200,
        via: page.fetchResUsed.via,
        ...(rawB64 ? { rawBase64: rawB64 } : {}),
        ...(skipArt?.contentSha256 ? { contentSha256: skipArt.contentSha256 } : {}),
        ...(skipArt?.blobSha256 ? { artifactId: skipArt.blobSha256 } : {}),
        ...(skipOmitted
          ? {
              warnings: [
                'rawBase64 was requested but the body was too large to return inline (batch body budget); ' +
                  (skipArt?.blobSha256 ? 'fetch the stored artifact via artifactId instead.' : 'no stored artifact is available for this request.'),
              ],
            }
          : {}),
        metadata: {
          contentType: page.isPdfResponse ? 'application/pdf' : page.item.contentType,
        },
      },
    };
  }
  let precomputedRawBase64: string | undefined;
  if (rawBodyOverWasmBudgetForRawBase64) {
    if (checkPromptInjection && page.rawBodyStr.length > 0) {
      const piRawCheck = detectPromptInjection({ markdown: '', rawHtml: page.rawBodyStr });
      if (piRawCheck.detected) {
        await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
        return {
          status: 403,
          via: page.fetchResUsed.via,
          body: {
            ok: false,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
            url: normalizedUrl,
            finalUrl: page.finalUrl,
            error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
            message: `Prompt injection guard blocked page content (${piRawCheck.triggers.join(', ')})`,
            triggers: piRawCheck.triggers,
          },
        };
      }
    }
    precomputedRawBase64 = encodeBodyToRawBase64(page.item);
    page.rawBodyStr = '';
    page.nodeOffloadWarnings.push(
      'Document over the 4 MiB edge budget; edge WASM formats could not be processed and rawBase64 was returned directly.',
    );
  }

  if (!isOriginMarkdown && page.rawBodyStr && /^\s*(?:<!doctype\s+html|<html\b)/i.test(page.rawBodyStr)) {
    page.item.contentType = 'text/html; charset=utf-8';
  }
  const binaryScrapeProblem = rawBase64Explicit
    ? null
    : detectUnsupportedBinaryPayload({
        rawBody: page.rawBodyStr,
        contentType: page.item.contentType,
        url: page.finalUrl,
        bodyEncoding: page.effectiveBodyEncoding,
        isPdf: page.isPdfResponse,
      });
  if (binaryScrapeProblem) {
    await deleteOptionsScrapeCacheIfNoCache(request);
    return {
      status: 422,
      via: page.fetchResUsed.via,
      body: {
        ok: false,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        url: normalizedUrl,
        finalUrl: page.finalUrl,
        outcome: 'skip',
        status: page.item.status ?? 200,
        problem: binaryScrapeProblem,
      },
    };
  }
  // Links / favicon produced on a Go node are untrusted input to the Hub: run them through the same https-only,
  // public-host URL sanitizer the edge applies to extracted URLs before they reach `links` / `favicon` / `json`.
  if (page.item.extractedOnNode === true || page.fetchResUsed.via.startsWith('agent')) {
    page.item = sanitizeNodeSuppliedUrls(page.item, page.finalUrl);
  }
  page.isHtmlBody = Boolean(
    !isOriginMarkdown &&
      page.rawBodyStr &&
      !page.isPdfResponse &&
      ((typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('html')) ||
        /^\s*<!doctype\s+html|^\s*<html|<(head|body|main|article)\b/i.test(page.rawBodyStr)),
  );
  page.extracted = page.isHtmlBody
    ? extractHtmlDocument(page.rawBodyStr, {
        baseUrl: page.finalUrl,
        onlyMainContent,
        redactPii,
        includeImages,
        ...(includeTags && includeTags.length > 0 ? { includeTags } : {}),
        ...(excludeTags && excludeTags.length > 0 ? { excludeTags } : {}),
      })
    : page.item.extractedOnNode === true
      ? {
          markdown: typeof page.item.markdown === 'string' ? page.item.markdown : '',
          text: typeof page.item.text === 'string' ? page.item.text : typeof page.item.markdown === 'string' ? page.item.markdown : '',
          ...(typeof page.item.title === 'string' && page.item.title ? { title: page.item.title } : {}),
          ...(typeof page.item.description === 'string' && page.item.description ? { description: page.item.description } : {}),
          ...(typeof page.item.favicon === 'string' && page.item.favicon ? { favicon: page.item.favicon } : {}),
          ...(typeof page.item.extractorId === 'string' && page.item.extractorId ? { extractorId: page.item.extractorId } : {}),
          ...(Array.isArray(page.item.records) ? { records: page.item.records as Array<Record<string, unknown>> } : {}),
          links: Array.isArray(page.item.links) ? (page.item.links as string[]) : [],
          images: Array.isArray(page.item.images) ? (page.item.images as ScrapedImage[]) : [],
          branding:
            page.item.branding && typeof page.item.branding === 'object'
              ? (page.item.branding as ExtractedDocument['branding'])
              : { canonicalUrl: page.finalUrl },
        }
      : undefined;

  const readItemHeaders = (): Record<string, string | undefined> | undefined =>
    page.item.headers && typeof page.item.headers === 'object' && !Array.isArray(page.item.headers)
      ? (page.item.headers as Record<string, string | undefined>)
      : undefined;

  // Custom-Domain Commerce Enrichment (Shopify, WooCommerce, Squarespace, SFCC/Demandware, Magento 2):
  // when an HTML page matches platform structural markers, politely fetch bounded same-origin JSON/Store API
  // companions via `executeHubFetch` (respectRobots + MAX_WASM_INPUT_BYTES + strict redirect trust), failing open to HTML.
  let customShopifyDoc: TwinFormattedDoc | null = null;
  let customCommerceLiveTwin = false;
  let customCommerceId: string | null = null;
  let platformCompanionUrl: string | undefined;
  let prelimHostLower = '';
  let prelimUrlObj: URL | null = null;
  try {
    prelimUrlObj = new URL(page.finalUrl);
    prelimHostLower = prelimUrlObj.hostname.toLowerCase();
  } catch {
    prelimUrlObj = null;
    prelimHostLower = '';
  }
  const ytWatchStaticMeta =
    page.isHtmlBody &&
    !page.isPdfResponse &&
    (prelimHostLower === 'youtube.com' || prelimHostLower === 'www.youtube.com' || prelimHostLower === 'm.youtube.com') &&
    prelimUrlObj?.pathname === '/watch' &&
    page.rawBodyStr.includes('"videoDetails"')
      ? extractYouTubeWatchMetadataFromHtml(page.rawBodyStr)
      : null;
  if (
    ytWatchStaticMeta &&
    ytWatchStaticMeta.markdown.trim() &&
    (!page.extracted || !page.extracted.extractorId) &&
    countTextWords(page.extracted?.markdown ?? '') < countTextWords(ytWatchStaticMeta.markdown)
  ) {
    page.extracted = {
      ...(page.extracted ?? { markdown: '', text: '', links: [], images: [], branding: { canonicalUrl: page.finalUrl } }),
      title: ytWatchStaticMeta.title,
      ...(ytWatchStaticMeta.author ? { author: ytWatchStaticMeta.author } : {}),
      ...(ytWatchStaticMeta.description ? { description: ytWatchStaticMeta.description } : {}),
      markdown: ytWatchStaticMeta.markdown,
      text: ytWatchStaticMeta.markdown,
    };
  }
  const fetchCommerceTwinBody = async (
    epUrl: string,
    tag: string,
    trustAdapterId?: string,
    onReply?: (item: Record<string, unknown>) => void,
  ): Promise<string> => {
    const epRes = await executeHubFetch(
      target,
      JSON.stringify({
        maxSeconds: 25,
        options: {
          includeBody: true,
          respectRobots: true,
          maxBytes: MAX_WASM_INPUT_BYTES,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
        },
        requests: [{ id: tag, url: epUrl, kind: 'json', accept: 'application/json' }],
      }),
      site,
      `${source}:${tag}`,
      retentionMode,
      true,
      collectionId,
    );
    if (epRes.status !== 200) return '';
    const epParsed = JSON.parse(epRes.bodyText) as { results?: Array<Record<string, unknown>> };
    const epItem = epParsed.results?.[0];
    if (!epItem || !isTrustedTwinRedirectUrl(trustAdapterId, epUrl, epItem, selfHost)) return '';
    if (epItem.outcome === 'ok') onReply?.(epItem);
    return epItem.outcome === 'ok' && typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64'
      ? epItem.body
      : '';
  };

  const isAuthoritativeAdapter = Boolean(page.extracted?.authoritative);
  const skipOverlayEnrichment = Boolean(page.extracted?.skipOverlayEnrichment);

  if (
    !isAuthoritativeAdapter &&
    !skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    !prelimHostLower.endsWith('.myshopify.com') &&
    isShopifyHtmlOrHeaders(page.rawBodyStr, readItemHeaders())
  ) {
    const htmlCurrency = extractShopifyCurrencyFromHtml(page.rawBodyStr);
    // Price the twin in the currency its own response was served in (Shopify's cart_currency, reported by the node);
    // the page's currency is the fallback for a node that does not report it.
    let twinCurrency: string | null = null;
    const noteTwinCurrency = (reply: Record<string, unknown>) => {
      twinCurrency ??= responseCurrency(wireItemHeaders(reply));
    };
    const shopTwin = resolveCustomDomainShopifyProductTwinUrl(page.finalUrl);
    if (shopTwin) {
      try {
        const jsonBody = await fetchCommerceTwinBody(shopTwin.jsonUrl, 'shopify-product-json', undefined, noteTwinCurrency);
        if (jsonBody.trim()) {
          let needsJsEnrich = true;
          try {
            const parsedJ = JSON.parse(jsonBody) as {
              product?: { variants?: Array<Record<string, unknown>> };
              variants?: Array<Record<string, unknown>>;
            };
            const firstVar = (parsedJ.product?.variants ?? parsedJ.variants)?.[0];
            if (firstVar && typeof firstVar.available === 'boolean') {
              needsJsEnrich = false;
            }
          } catch {
            needsJsEnrich = false;
          }
          const jsBody = needsJsEnrich
            ? await fetchCommerceTwinBody(shopTwin.jsUrl, 'shopify-product-js', undefined).catch(() => '')
            : '';
          customShopifyDoc = enrichShopifyProductFromJson({
            rawJson: jsonBody,
            productUrl: page.finalUrl,
            htmlToMd: htmlFragToMd,
            currency: twinCurrency ?? htmlCurrency,
            ...(jsBody.trim() ? { ajaxJsBody: jsBody } : {}),
          });
          if (customShopifyDoc) {
            customCommerceId = 'shopify';
            customCommerceLiveTwin = true;
          }
        } else {
          const jsBody = await fetchCommerceTwinBody(shopTwin.jsUrl, 'shopify-product-js', undefined, noteTwinCurrency).catch(() => '');
          if (jsBody.trim()) {
            customShopifyDoc = enrichShopifyProductFromJson({
              rawJson: jsBody,
              productUrl: page.finalUrl,
              htmlToMd: htmlFragToMd,
              currency: twinCurrency ?? htmlCurrency,
              isAjaxJs: true,
            });
            if (customShopifyDoc) {
              customCommerceId = 'shopify';
              customCommerceLiveTwin = true;
            }
          }
        }
      } catch {
        // Gracefully keep standard HTML / JSON-LD extraction if .json / .js endpoints fail.
      }
    } else {
      const shopColTwin = resolveCustomDomainShopifyCollectionTwinUrl(page.finalUrl);
      if (shopColTwin) {
        try {
          const jsonBody = await fetchCommerceTwinBody(shopColTwin.jsonUrl, 'shopify-collection-json', undefined, noteTwinCurrency);
          if (jsonBody.trim()) {
            const formattedCol = formatShopifyProductsFeedTwin(jsonBody, page.finalUrl, {
              twinUrl: shopColTwin.jsonUrl,
              currency: twinCurrency ?? htmlCurrency,
            });
            if (formattedCol && Array.isArray(formattedCol.records) && formattedCol.records.length > 0) {
              customShopifyDoc = formattedCol;
              customCommerceId = 'shopify';
              customCommerceLiveTwin = true;
            }
          }
        } catch {
          // Fail open to standard HTML extraction on 404/robots/empty.
        }
      }
    }
  } else if (
    !isAuthoritativeAdapter &&
    !skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    isWooCommerceHtmlOrHeaders(page.rawBodyStr, readItemHeaders())
  ) {
    const wooTwin = resolveCustomDomainWooCommerceProductTwinUrl(page.finalUrl);
    if (wooTwin) {
      try {
        const wcJsonBody = await fetchCommerceTwinBody(wooTwin.storeApiUrl, 'woocommerce-product-json', undefined);
        if (wcJsonBody.trim()) {
          customShopifyDoc = enrichWooCommerceProductFromStoreApi({
            rawJson: wcJsonBody,
            productUrl: page.finalUrl,
            slug: wooTwin.slug,
            htmlToMd: htmlFragToMd,
            ...(page.extracted?.markdown ? { fallbackBodyMd: page.extracted.markdown } : {}),
          });
          if (customShopifyDoc) {
            customCommerceId = 'woocommerce';
            customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Gracefully keep standard HTML extraction if WooCommerce Store API is disabled or unreachable.
      }
    } else {
      const wooCatTwin = resolveCustomDomainWooCommerceCatalogTwinUrl(page.finalUrl);
      if (wooCatTwin) {
        try {
          const wcListBody = await fetchCommerceTwinBody(wooCatTwin.storeApiUrl, 'woocommerce-catalog-json', undefined);
          if (wcListBody.trim()) {
            const formattedList = formatWcStoreApiListTwin(wcListBody, page.finalUrl, wooCatTwin.storeApiUrl);
            if (formattedList && Array.isArray(formattedList.records) && formattedList.records.length > 0) {
              customShopifyDoc = formattedList;
              customCommerceId = 'woocommerce';
              customCommerceLiveTwin = true;
            }
          }
        } catch {
          // Fail open to HTML catalog fallback below.
        }
        if (!customShopifyDoc && prelimUrlObj) {
          const catHtmlRes = extractWooCommerceCatalogHtml(
            {
              url: prelimUrlObj,
              baseUrl: page.finalUrl,
              host: prelimHostLower,
              path: prelimUrlObj.pathname,
              parts: prelimUrlObj.pathname.split('/').filter(Boolean),
              rawHtml: page.rawBodyStr,
              currentMd: page.extracted?.markdown ?? '',
              htmlToMd: htmlFragToMd,
            },
            'woocommerce',
          );
          if (catHtmlRes && catHtmlRes.markdown.trim()) {
            customShopifyDoc = {
              title: catHtmlRes.title ?? '',
              ...(catHtmlRes.description ? { description: catHtmlRes.description } : {}),
              markdown: catHtmlRes.markdown,
              ...(catHtmlRes.links ? { links: catHtmlRes.links } : {}),
              ...(catHtmlRes.records ? { records: catHtmlRes.records } : {}),
            };
            customCommerceId = 'woocommerce';
          }
        }
      }
    }
  } else if (
    !isAuthoritativeAdapter &&
    !skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    isSquarespaceCommerceHtmlOrHeaders(page.rawBodyStr, readItemHeaders())
  ) {
    const sqTwinUrl = resolveSquarespaceCommerceTwinUrl(page.finalUrl);
    if (sqTwinUrl) {
      try {
        const sqJsonBody = await fetchCommerceTwinBody(sqTwinUrl, 'squarespace-json', undefined);
        if (sqJsonBody.trim()) {
          const sqDoc = formatSquarespaceCommerceJson(sqJsonBody, page.finalUrl);
          if (sqDoc && sqDoc.markdown.trim()) {
            customShopifyDoc = sqDoc;
            customCommerceId = 'squarespace-commerce';
            customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Fail open cleanly to squarespace_html / SSR hydration.
      }
    }
  } else if (
    !isAuthoritativeAdapter &&
    !skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    isSfccDemandwareHtmlOrHeaders(page.rawBodyStr, readItemHeaders())
  ) {
    const sfccTwin = resolveSfccProductVariationTwinUrl(page.finalUrl, page.rawBodyStr);
    if (sfccTwin) {
      try {
        const sfccJsonBody = await fetchCommerceTwinBody(sfccTwin.variationUrl, 'sfcc-variation-json', undefined);
        if (sfccJsonBody.trim()) {
          const sfccDoc = formatSfccProductVariationJson(sfccJsonBody, page.finalUrl, page.rawBodyStr, page.extracted?.markdown ?? '');
          if (sfccDoc && sfccDoc.markdown.trim()) {
            customShopifyDoc = sfccDoc;
            customCommerceId = 'sfcc-demandware';
            customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Fail open cleanly to sfcc_html geometry/JSON-LD extraction.
      }
    }
  } else if (
    !isAuthoritativeAdapter &&
    !skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    isMagento2HtmlOrHeaders(page.rawBodyStr, readItemHeaders())
  ) {
    const firstRec = page.extracted?.records?.[0] as Record<string, unknown> | undefined;
    const firstVars = Array.isArray(firstRec?.variants) ? (firstRec.variants as Array<Record<string, unknown>>) : [];
    const hasRichInlineSwatches =
      page.extracted?.extractorId === 'shopware-magento' &&
      (firstVars.length > 1 || (firstVars.length === 1 && typeof firstVars[0]?.price === 'number'));
    if (!hasRichInlineSwatches) {
      const magTwinUrl = resolveMagento2RenderInfoTwinUrl(page.finalUrl, page.rawBodyStr);
      if (magTwinUrl) {
        try {
          const magJsonBody = await fetchCommerceTwinBody(magTwinUrl, 'magento2-render-info', undefined);
          if (magJsonBody.trim()) {
            const magDoc = formatMagento2RenderInfoJson(magJsonBody, page.finalUrl, page.rawBodyStr);
            if (magDoc && magDoc.markdown.trim()) {
              customShopifyDoc = magDoc;
              customCommerceId = 'shopware-magento';
              customCommerceLiveTwin = true;
            }
          }
        } catch {
          // Fail open cleanly to shopware_magento_html.
        }
      }
    }
  } else if (
    !isAuthoritativeAdapter &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    prelimHostLower &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin
  ) {
    const platformComp = await resolveAndFetchPlatformCompanionTwin({
      finalUrl: page.finalUrl,
      rawHtml: page.rawBodyStr,
      allowPageKeyTwins,
      headers: readItemHeaders(),
      selfHost,
      existingExtractorId: page.extracted?.extractorId,
      fetchBoundedTwin,
    });
    if (platformComp) {
      customShopifyDoc = platformComp.doc;
      customCommerceId = platformComp.extractorId;
      customCommerceLiveTwin = true;
      platformCompanionUrl = platformComp.twinUrl;
    }
  }

  // Schema.org JSON-LD (`FAQPage`, `QAPage`, `DiscussionForumPosting`, `ItemList`, `Article`, `Event`, `SoftwareApplication`, `Dataset`)
  let universalSchemaDoc: UniversalSchemaOrgResult | null =
    !isAuthoritativeAdapter && !hasCustomContentScoping && page.isHtmlBody && !page.isPdfResponse && !customShopifyDoc
      ? extractUniversalSchemaOrg(page.rawBodyStr, page.finalUrl, htmlFragToMd)
      : null;
  if (detectOnlyJsonLdOnly && !universalSchemaDoc?.markdown && page.isHtmlBody && !page.isPdfResponse) {
    universalSchemaDoc = extractDetectOnlyJsonLdDoc(page.rawBodyStr, page.finalUrl);
  }
  if (detectOnlyJsonLdOnly && detectOnlyHit && !universalSchemaDoc?.markdown) {
    setActiveSpanAttribute('edgefetch.adapter_id', detectOnlyHit.adapter, activeTracer ?? undefined);
    await deleteOptionsScrapeCacheIfNoCache(request);
    return buildDetectOnlyErrorResponse(detectOnlyHit, isPrivateScrape);
  }
  let rawSchemaOrgPiStrings =
    checkPromptInjection && page.isHtmlBody && /ld(?:\+|&#x2b;|&#43;)json/i.test(page.rawBodyStr)
      ? inspectRawSchemaOrgJsonLdLinear(page.rawBodyStr)
      : '';
  const initialExtractedWords = countTextWords(page.extracted?.markdown ?? '');
  const hydratedFromUniversalSchema = Boolean(
    universalSchemaDoc?.markdown &&
      (detectOnlyJsonLdOnly ||
        (!page.extracted?.extractorId &&
          ((initialExtractedWords < 80 && countTextWords(universalSchemaDoc.markdown) >= Math.max(25, initialExtractedWords * 2)) ||
            (initialExtractedWords < 120 &&
              (universalSchemaDoc.schemaType === 'FAQPage' ||
                universalSchemaDoc.schemaType === 'QAPage' ||
                universalSchemaDoc.schemaType === 'DiscussionForumPosting' ||
                (universalSchemaDoc.records && universalSchemaDoc.records.length >= 2)))))),
  );

  // CMS twins (`wordpress-rest` `/wp-json/wp/v2/(posts|pages)/<id>` & `gatsby-page-data` `/page-data/.../page-data.json`)
  // upgrade thin CMS/SSG pages from the same HTTPS origin, respecting `robots.txt`.
  let cmsTwinDoc: CmsAutoTwinResult | null = null;
  if (
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !customShopifyDoc &&
    !page.extracted?.extractorId &&
    !hydratedFromUniversalSchema &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin &&
    initialExtractedWords < 120
  ) {
    cmsTwinDoc = await tryFetchCmsAutoTwin({
      rawHtml: page.rawBodyStr,
      finalUrl: page.finalUrl,
      currentWordCount: initialExtractedWords,
      selfHost,
      htmlToMd: htmlFragToMd,
      fetchSameOriginJson: async (epUrl, tag) => {
        const epRes = await executeHubFetch(
          target,
          JSON.stringify({
            maxSeconds: 25,
            options: { includeBody: true, respectRobots: true },
            requests: [{ id: tag, url: epUrl, kind: 'json', accept: 'application/json' }],
          }),
          site,
          `${source}:${tag}`,
          retentionMode,
          true,
          collectionId,
        );
        if (epRes.status !== 200) return '';
        const epParsed = JSON.parse(epRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const epItem = epParsed.results?.[0];
        if (!epItem || !isTrustedTwinRedirectUrl(undefined, epUrl, epItem, selfHost)) return '';
        return epItem.outcome === 'ok' && typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64'
          ? epItem.body
          : '';
      },
    });
  }

  let cpscRecallDoc: Awaited<ReturnType<typeof enrichCpscRecallFromSaferProducts>> = null;
  if (
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !customShopifyDoc &&
    !cmsTwinDoc &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin &&
    (page.extracted?.extractorId === 'cpsc-recalls' ||
      ((prelimHostLower === 'www.cpsc.gov' || prelimHostLower === 'cpsc.gov') && /^\/recalls\/\d{4}\//i.test(parsedUrl.pathname)))
  ) {
    cpscRecallDoc = await enrichCpscRecallFromSaferProducts({
      finalUrl: page.finalUrl,
      rawHtml: page.rawBodyStr,
      extractedMarkdown: page.extracted?.markdown,
      fetchBoundedTwin,
      htmlToMd: htmlFragToMd,
    });
  }

  // SSR hydration state (`__NEXT_DATA__`, linear RSC `__next_f.push`, Nuxt 3 `devalue`, Remix, Apollo, Angular `ng-state`, Wix, Squarespace, Substack, Inertia)
  // gives both prose and homogeneous `records[]` without paying headless Chromium latency.
  let ssrHydrated: HydratedFrameworkStateResult | null = null;
  // A site adapter that already emitted structured records (e.g. a commerce product from JSON-LD) is the
  // authoritative content: keyless SSR-hydration prose (site chrome, CSS, class strings) must not replace it.
  const adapterEmittedRecords = Boolean(page.extracted?.extractorId && page.extracted.records && page.extracted.records.length > 0);
  if (!isAuthoritativeAdapter && !detectOnlyJsonLdOnly && !hasCustomContentScoping && page.isHtmlBody && !page.isPdfResponse && !customShopifyDoc && !cmsTwinDoc && !hydratedFromUniversalSchema) {
    if (page.extracted?.inertiaHydrated && page.extracted.markdown.trim()) {
      ssrHydrated = {
        ...(page.extracted.title ? { title: page.extracted.title } : {}),
        ...(page.extracted.description ? { description: page.extracted.description } : {}),
        markdown: page.extracted.markdown,
        framework: 'inertia',
      };
    } else if (!adapterEmittedRecords && (initialExtractedWords < 80 || (!page.extracted?.records && initialExtractedWords < 120))) {
      const candidateHydration = recoverSsrHydrationContent(page.rawBodyStr, page.finalUrl, htmlFragToMd);
      if (
        candidateHydration &&
        ((initialExtractedWords < 80 && countTextWords(candidateHydration.markdown) > initialExtractedWords * 2) ||
          (candidateHydration.records && candidateHydration.records.length >= 3 && initialExtractedWords < 120))
      ) {
        ssrHydrated = candidateHydration;
      } else if (
        initialExtractedWords < 50 &&
        (page.rawBodyStr.includes('data-page="{&quot;component&quot;') || page.rawBodyStr.includes("data-page='{\"component\""))
      ) {
        const inertiaPage = extractInertiaPagePropsLinear(page.rawBodyStr);
        const inertiaDoc = inertiaPage ? formatInertiaPagePropsToMarkdown(inertiaPage, page.finalUrl, htmlFragToMd) : null;
        if (inertiaDoc && inertiaDoc.markdown.trim()) {
          ssrHydrated = {
            ...(inertiaDoc.title ? { title: inertiaDoc.title } : {}),
            ...(inertiaDoc.description ? { description: inertiaDoc.description } : {}),
            markdown: inertiaDoc.markdown,
            framework: 'inertia',
          };
        }
      }
    }
  }

  let safeCanonicalUrl: string | undefined;
  let crossOriginCanonical = false;
  if (page.extracted?.canonicalUrl) {
    const canonVal = validatePublicHttpsTargetUrl(page.extracted.canonicalUrl);
    if (canonVal.ok) {
      safeCanonicalUrl = canonVal.url.toString();
      try {
        const finalHostLower = new URL(page.finalUrl).hostname.toLowerCase();
        const finalHostNorm = finalHostLower.replace(/^www\./, '');
        const canonHostNorm = canonVal.url.hostname.toLowerCase().replace(/^www\./, '');
        if (canonHostNorm && finalHostNorm && canonHostNorm !== finalHostNorm) {
          crossOriginCanonical = true;
        } else if (isWikipediaHost(finalHostLower)) {
          // MediaWiki resolves internal `#REDIRECT [[Target]]` pages (e.g. `/wiki/HTTP2` -> `/wiki/HTTP/2`)
          // via HTTP 200 + `<link rel="canonical" href="https://<lang>.wikipedia.org/wiki/HTTP/2">`.
          const canonWiki = parseWikipediaArticleUrl(safeCanonicalUrl);
          if (canonWiki && canonWiki.host === finalHostLower) {
            page.finalUrl = canonWiki.canonicalUrl;
          }
        }
      } catch {
        // ignore
      }
    }
  }

  // Hydrate thin ATS / Workday SPA HTML shells directly from `<script type="application/ld+json">` `JobPosting`
  // when present (e.g. when Workday CXS `/wday/cxs/.../job/...` returned 403 on a locale/slug variant), avoiding a headless browser.
  let hydratedFromJobPostingJsonLd = false;
  const shouldInspectJobPostingJsonLd =
    page.isHtmlBody &&
    (checkPromptInjection ||
      (!isAuthoritativeAdapter && !hasCustomContentScoping && !customShopifyDoc && !ssrHydrated && countTextWords(page.extracted?.markdown ?? '') < 50)) &&
    /JobPosting/i.test(page.rawBodyStr);
  const rawJobLdInspection = shouldInspectJobPostingJsonLd
    ? inspectRawJobPostingJsonLdLinear(page.rawBodyStr)
    : { descriptionHtml: '', rawDecodedStringsForPiCheck: '' };
  let rawJsonLdStringsForPiCheck = checkPromptInjection ? rawJobLdInspection.rawDecodedStringsForPiCheck : '';
  if (
    !isAuthoritativeAdapter &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !customShopifyDoc &&
    !ssrHydrated &&
    countTextWords(page.extracted?.markdown ?? '') < 50 &&
    /JobPosting/i.test(page.rawBodyStr)
  ) {
    const preJp = extractJobPostingJsonLd(page.rawBodyStr, page.finalUrl, page.extracted?.markdown ?? '');
    if (preJp?.title) {
      const ldDescHtml = rawJobLdInspection.descriptionHtml;
      const ldBodyMd = ldDescHtml ? htmlFragToMd(ldDescHtml, page.finalUrl).markdown.trim() : '';
      if (page.extracted && countTextWords(ldBodyMd) >= 20) {
        const headerMd = formatJobPostingHeaderMarkdown(preJp);
        const fullLdMd = [`# ${preJp.title}`, ...(headerMd ? [headerMd] : []), ldBodyMd].filter(Boolean).join('\n\n');
        page.extracted = {
          ...page.extracted,
          title: page.extracted.title || preJp.title,
          markdown: fullLdMd,
          text: fullLdMd,
        };
        hydratedFromJobPostingJsonLd = true;
      }
    }
  }

  // Switch to a browser when a `<script>`-bearing or thin external/widget `<iframe>` (e.g. `#icims_content_iframe`) HTML page yields < 80 words.
  // Not for closed ATS job postings (e.g. Greenhouse `?error=true` redirects or Workday shells missing JobPosting JSON-LD).
  let autoBrowserUnavailable = false;
  const isDeadWorkdayJobShell =
    atsSpec?.id === 'workday-job' &&
    !hydratedFromJobPostingJsonLd &&
    countTextWords(page.extracted?.markdown ?? '') < 20 &&
    !/JobPosting/i.test(page.rawBodyStr);
  const hasThinExternalIframe =
    !isAuthoritativeAdapter && page.isHtmlBody && !customShopifyDoc && countTextWords(page.extracted?.markdown ?? '') < 50 && hasExternalOrWidgetIframeLinear(page.rawBodyStr).found;
  // A challenge page never reaches this point (the WAF gate above answers it), but content-state knows more transient pages
  // (maintenance, "try again later"); a browser cannot help with those or with a closed posting.
  if (
    !isAuthoritativeAdapter &&
    !detectOnlyJsonLdOnly &&
    registryTwin?.id !== 'walmart' &&
    page.isHtmlBody &&
    !customShopifyDoc &&
    !cmsTwinDoc &&
    !cpscRecallDoc &&
    !hydratedFromUniversalSchema &&
    !ssrHydrated &&
    !hydratedFromJobPostingJsonLd &&
    !ytWatchStaticMeta &&
    !page.extracted?.extractorId &&
    !isDeadWorkdayJobShell &&
    effectiveRenderMode === 'auto' &&
    page.item.rendered !== true &&
    (isThinScriptedPage(page.rawBodyStr, page.extracted?.markdown ?? '') || hasThinExternalIframe) &&
    !['closed_posting', 'temporarily_unavailable'].includes(
      classifyContentState({
        status: typeof page.item.status === 'number' ? page.item.status : 200,
        url: normalizedUrl,
        finalUrl: page.finalUrl,
        title: page.extracted?.title,
        markdown: page.extracted?.markdown ?? '',
        rawHtml: page.rawBodyStr,
        rendered: false,
        nowMs: now,
      }).state,
    )
  ) {
    try {
      const autoBrowserRes = await executeHubFetch(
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
              id: 'auto-render-1',
              url: page.finalUrl,
              kind: 'render',
              renderMode: 'always',
              ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
              ...(acceptLanguageOpt ? { acceptLanguage: acceptLanguageOpt } : {}),
              ...(Object.keys(mergedHeaders).length > 0 ? { headers: mergedHeaders } : {}),
              formats: agentFormats,
              onlyMainContent,
              redactPii,
              waitForMs:
                typeof payload.waitForMs === 'number' && Number.isFinite(payload.waitForMs)
                  ? Math.min(15_000, Math.max(0, Math.floor(payload.waitForMs)))
                  : 1_800,
              ...(typeof payload.waitSelector === 'string' && payload.waitSelector.trim()
                ? { waitSelector: payload.waitSelector.trim().slice(0, 200) }
                : {}),
            },
          ],
        }),
        site,
        `${source}:browser-auto`,
        retentionMode,
        true,
        collectionId,
      );
      const autoBrowserFetchNow = params.now ?? Date.now();
      if (autoBrowserRes.status === 200) {
        const autoParsed = JSON.parse(autoBrowserRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const autoItem = autoParsed.results?.[0];
        const autoHtml = typeof autoItem?.body === 'string' && autoItem.bodyEncoding !== 'base64' ? autoItem.body : '';
        if (autoItem?.outcome === 'ok' && autoHtml) {
          const autoFinalUrl = resolveValidatedFinalUrl(autoItem.finalUrl, page.finalUrl, selfHost);
          const autoExtracted = extractHtmlDocument(autoHtml, {
            baseUrl: autoFinalUrl,
            onlyMainContent,
            redactPii,
            includeImages,
            ...(includeTags.length > 0 ? { includeTags } : {}),
            ...(excludeTags.length > 0 ? { excludeTags } : {}),
          });
          const hasAutoCapturedJson = Array.isArray(autoItem.capturedJson) && autoItem.capturedJson.length > 0;
          if (countTextWords(autoExtracted.markdown) > countTextWords(page.extracted?.markdown ?? '') || hasAutoCapturedJson) {
            page.fetchResUsed = autoBrowserRes;
            page.item = sanitizeNodeSuppliedUrls({ ...autoItem, contentType: 'text/html; charset=utf-8' }, autoFinalUrl);
            recordItemBypassOnSpan(request, page.item);
            page.postFetchNow = autoBrowserFetchNow;
            page.rawBodyStr = autoHtml;
            page.finalUrl = autoFinalUrl;
            page.isHtmlBody = true;
            page.extracted = autoExtracted;
            page.renderedViaOut = 'browser-auto';
            if (!hasCustomContentScoping && !universalSchemaDoc && /ld(?:\+|&#x2b;|&#43;)json/i.test(autoHtml)) {
              universalSchemaDoc = extractUniversalSchemaOrg(autoHtml, autoFinalUrl, htmlFragToMd);
            }
            if (checkPromptInjection && /ld(?:\+|&#x2b;|&#43;)json/i.test(autoHtml)) {
              const autoSchemaPi = inspectRawSchemaOrgJsonLdLinear(autoHtml);
              if (autoSchemaPi) {
                rawSchemaOrgPiStrings = [rawSchemaOrgPiStrings, autoSchemaPi].filter(Boolean).join('\n');
              }
            }
            if (checkPromptInjection && /JobPosting/i.test(autoHtml)) {
              const autoJobPi = inspectRawJobPostingJsonLdLinear(autoHtml).rawDecodedStringsForPiCheck;
              if (autoJobPi) {
                rawJsonLdStringsForPiCheck = [rawJsonLdStringsForPiCheck, autoJobPi].filter(Boolean).join('\n');
              }
            }
          }
        }
      } else if (
        autoBrowserRes.status === 503 ||
        autoBrowserRes.bodyText.includes('browser_worker_required') ||
        autoBrowserRes.bodyText.includes('fat_agent_required')
      ) {
        autoBrowserUnavailable = true;
      }
    } catch {
      // Gracefully keep static HTML extraction when no `browser-v1` agent is connected.
    }
  }

  // Distill same-origin `200 OK` `application/json` XHR/Fetch payloads captured during browser rendering.
  const cdpJsonDistilled =
    !hasCustomContentScoping && Array.isArray(page.item.capturedJson) && page.item.capturedJson.length > 0
      ? distillCapturedJsonResponses(page.item.capturedJson, page.finalUrl)
      : null;

  let alternateMarkdownUrl: string | undefined;
  let alternateMarkdownBody: string | undefined;
  const itemLlmsMeta =
    page.item.llms && typeof page.item.llms === 'object'
      ? (page.item.llms as { usedCompanionMd?: unknown; companionMdUrl?: unknown })
      : undefined;
  const goCompanionMd =
    discoverLlmsTxt &&
    !needsLiveHtml &&
    !hasCustomContentScoping &&
    renderMode !== 'always' &&
    itemLlmsMeta?.usedCompanionMd === true &&
    typeof page.item.markdown === 'string' &&
    page.item.markdown.trim().length >= 32 &&
    !/^\s*<!doctype\s+html|^\s*<html/i.test(page.item.markdown)
      ? page.item.markdown.trim()
      : undefined;

  const ghBlobTarget =
    page.isHtmlBody && !goCompanionMd && !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always' ? parseGitHubBlobRawTarget(page.finalUrl) : null;
  if (goCompanionMd) {
    alternateMarkdownBody = redactPii ? redactPiiText(goCompanionMd) : goCompanionMd;
    if (typeof itemLlmsMeta?.companionMdUrl === 'string' && itemLlmsMeta.companionMdUrl) {
      alternateMarkdownUrl = itemLlmsMeta.companionMdUrl;
    } else if (page.extracted?.markdownAlternateUrl) {
      alternateMarkdownUrl = page.extracted.markdownAlternateUrl;
    }
  } else if (ghBlobTarget) {
    try {
      const ghRawRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 30,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: MAX_WASM_INPUT_BYTES,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          },
          requests: [{ id: 'gh-raw-1', url: ghBlobTarget.rawUrl, kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:github-raw`,
        retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
        true,
      );
      if (ghRawRes.status === 200) {
        const ghParsed = JSON.parse(ghRawRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const ghItem = ghParsed.results?.[0];
        const ghBody = typeof ghItem?.body === 'string' && ghItem.bodyEncoding !== 'base64' ? ghItem.body : '';
        if (
          ghItem &&
          isTrustedTwinRedirectUrl(undefined, ghBlobTarget.rawUrl, ghItem, selfHost) &&
          ghItem.outcome === 'ok' &&
          ghBody.trim().length > 0 &&
          !/^\s*<!doctype\s+html|^\s*<html/i.test(ghBody)
        ) {
          alternateMarkdownUrl = ghBlobTarget.rawUrl;
          const cleanGhBody = redactPii ? redactPiiText(ghBody) : ghBody;
          alternateMarkdownBody = ghBlobTarget.isMarkdown
            ? cleanGhBody
            : `# ${ghBlobTarget.repoSlug}/${ghBlobTarget.filePath}\n\n${makeSafeCodeFence(cleanGhBody, ghBlobTarget.fenceLang)}`;
        }
      }
    } catch {
      // Fall back to HTML extraction if raw.githubusercontent.com fetch fails.
    }
  } else if (page.isHtmlBody && discoverLlmsTxt && page.extracted?.markdownAlternateUrl && !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always') {
    try {
      const altUrl = new URL(page.extracted.markdownAlternateUrl);
      const baseHost = new URL(page.finalUrl).hostname.toLowerCase();
      if (altUrl.protocol === 'https:' && altUrl.hostname.toLowerCase() === baseHost) {
        const altRes = await executeHubFetch(
          target,
          JSON.stringify({
            maxSeconds: 30,
            options: { includeBody: true, respectRobots: true, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
            requests: [{ id: 'alt-md-1', url: altUrl.toString(), kind: 'text', accept: 'text/plain' }],
          }),
          site,
          `${source}:alt-md`,
          retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
          true,
        );
        if (altRes.status === 200) {
          const altParsed = JSON.parse(altRes.bodyText) as { results?: Array<Record<string, unknown>> };
          const altItem = altParsed.results?.[0];
          const altText = typeof altItem?.body === 'string' && altItem.bodyEncoding !== 'base64' ? altItem.body.trim() : '';
          if (
            altItem &&
            isTrustedTwinRedirectUrl(undefined, altUrl.toString(), altItem, selfHost) &&
            altItem.outcome === 'ok' &&
            altText.length >= 32 &&
            !/^\s*<!doctype\s+html|^\s*<html/i.test(altText)
          ) {
            alternateMarkdownUrl = altUrl.toString();
            alternateMarkdownBody = redactPii ? redactPiiText(altText) : altText;
          }
        }
      }
    } catch {
      // Fall back to extracted HTML Markdown if companion .md fetch fails.
    }
  }

  const vcardFormatted =
    !isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !alternateMarkdownBody &&
    ((typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('vcard')) ||
      /^BEGIN:VCARD\b/im.test(page.rawBodyStr.trim()))
      ? formatVcardToMarkdown(page.rawBodyStr)
      : null;
  const icsFormatted =
    !isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !alternateMarkdownBody && !vcardFormatted
      ? formatIcalendarToMarkdown(page.rawBodyStr)
      : null;
  const feedFormatted =
    !isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !alternateMarkdownBody && !vcardFormatted && !icsFormatted
      ? formatFeedXmlToMarkdown(page.rawBodyStr, page.finalUrl)
      : null;
  const jsonFormatted =
    !isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !alternateMarkdownBody && !vcardFormatted && !icsFormatted && !feedFormatted
      ? tryParseJsonPayloadForScrape(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;
  const isNotebookOrOpenApiJson = Boolean(
    jsonFormatted?.structuredKind ||
      (jsonFormatted?.parsed &&
        typeof jsonFormatted.parsed === 'object' &&
        !Array.isArray(jsonFormatted.parsed) &&
        ('openapi' in (jsonFormatted.parsed as Record<string, unknown>) ||
          'swagger' in (jsonFormatted.parsed as Record<string, unknown>) ||
          'nbformat' in (jsonFormatted.parsed as Record<string, unknown>))),
  );
  const jsonRecordsFormatted =
    !isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !alternateMarkdownBody &&
    !vcardFormatted &&
    !icsFormatted &&
    !feedFormatted &&
    !isNotebookOrOpenApiJson
      ? chunkJsonRecords({
          rawBody: page.rawBodyStr,
          contentType: page.item.contentType,
          url: page.finalUrl,
          ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
          htmlToMd: htmlFragToMd,
        })
      : null;
  const csvFormatted =
    !isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !alternateMarkdownBody && !vcardFormatted && !icsFormatted && !feedFormatted && !jsonFormatted
      ? formatDelimitedTableToMarkdown(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;
  const patchFormatted =
    !isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !alternateMarkdownBody &&
    !vcardFormatted &&
    !icsFormatted &&
    !feedFormatted &&
    !jsonFormatted &&
    !csvFormatted
      ? formatGitPatchToMarkdown(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;
  const sourceCodeFormatted =
    !isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !alternateMarkdownBody &&
    !vcardFormatted &&
    !icsFormatted &&
    !feedFormatted &&
    !jsonFormatted &&
    !csvFormatted &&
    !patchFormatted
      ? formatSourceCodeUrlToMarkdown(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;

  const structuredTextFormatted =
    vcardFormatted ||
    icsFormatted ||
    feedFormatted ||
    jsonRecordsFormatted ||
    jsonFormatted ||
    csvFormatted ||
    patchFormatted ||
    sourceCodeFormatted;

  if (platformCompanionUrl && !alternateMarkdownUrl) {
    alternateMarkdownUrl = platformCompanionUrl;
  } else if (cmsTwinDoc && !alternateMarkdownUrl) {
    alternateMarkdownUrl = cmsTwinDoc.twinUrl;
  } else if (cpscRecallDoc && !alternateMarkdownUrl) {
    alternateMarkdownUrl = cpscRecallDoc.twinUrl;
  }

  // Surface the key facts (pay, workplace, location) of a schema.org `JobPosting` at the top.
  const htmlJobPosting: StructuredJobPosting | null =
    !isAuthoritativeAdapter && !hasCustomContentScoping && page.isHtmlBody
      ? extractJobPostingJsonLd(page.rawBodyStr, page.finalUrl, page.extracted?.markdown ?? '')
      : null;

  let markdown = isOriginMarkdown
    ? originMarkdownBody
    : alternateMarkdownBody ||
      customShopifyDoc?.markdown ||
      cmsTwinDoc?.markdown ||
      cpscRecallDoc?.doc.markdown ||
      ssrHydrated?.markdown ||
      (hydratedFromUniversalSchema ? universalSchemaDoc?.markdown : undefined) ||
      structuredTextFormatted?.markdown ||
      (page.isHtmlBody ? page.extracted?.markdown : undefined) ||
      // Node-supplied Markdown for an HTML body comes from a legacy extractor that can leak script text and hidden
      // (display:none) content; when the hub's own HTML extraction is empty, never fall back to it for HTML bodies.
      (!page.isHtmlBody && typeof page.item.markdown === 'string' && page.item.markdown) ||
      page.extracted?.markdown ||
      (page.isHtmlBody ? '' : page.rawBodyStr);
  // A browser-rendered DOM whose content lives entirely in header/aside/footer (small app shells) yields no main
  // content. Rather than return nothing, re-extract that rendered DOM with the hub's own extractor without main-content
  // stripping (scripts and hidden subtrees are still removed). Static HTML keeps the meta-description fallback, since
  // its non-main content is usually just navigation.
  if (
    page.isHtmlBody &&
    !markdown.trim() &&
    (page.item.rendered === true || page.renderedViaOut !== undefined) &&
    onlyMainContent &&
    includeTags.length === 0 &&
    excludeTags.length === 0
  ) {
    const fullPage = extractHtmlDocument(page.rawBodyStr, { baseUrl: page.finalUrl, onlyMainContent: false, stripHiddenSubtrees: true, redactPii, includeImages });
    if (fullPage.markdown.trim()) markdown = fullPage.markdown;
  }
  if (cdpJsonDistilled?.markdown && countTextWords(markdown) < 80 && !alternateMarkdownBody && !customShopifyDoc) {
    markdown = [markdown.trim(), cdpJsonDistilled.markdown].filter(Boolean).join('\n\n');
  } else if (
    universalSchemaDoc?.headerMarkdown &&
    !hydratedFromUniversalSchema &&
    !htmlJobPosting &&
    page.isHtmlBody &&
    !alternateMarkdownBody &&
    !customShopifyDoc &&
    !cmsTwinDoc &&
    // A Go `schema-*` adapter already rendered these JSON-LD fields as its own card; prepending the universal header
    // again would duplicate Category / Operating System bullets.
    !page.extracted?.extractorId?.startsWith('schema-') &&
    // Page text that the core added below a short adapter card does not make the card itself any longer.
    countTextWords(markdown.split('\n\n## Page Text\n', 1)[0]!) < 60
  ) {
    const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(markdown.trim());
    const schemaHeader = missingSchemaHeaderMarkdown(universalSchemaDoc.headerMarkdown, markdown);
    markdown = topHeadingMatch
      ? [topHeadingMatch[1], schemaHeader, topHeadingMatch[2]].filter(Boolean).join('\n\n')
      : [universalSchemaDoc.title ? `# ${universalSchemaDoc.title}` : '', schemaHeader, markdown.trim()]
          .filter(Boolean)
          .join('\n\n');
  }
  if (htmlJobPosting && page.isHtmlBody && !alternateMarkdownBody && !customShopifyDoc) {
    const jpHeader = formatJobPostingHeaderMarkdown(htmlJobPosting, markdown);
    if (jpHeader && !/\*\*Compensation\*\*:/.test(markdown.slice(0, 400))) {
      const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(markdown.trim());
      markdown = topHeadingMatch
        ? `${topHeadingMatch[1]}\n\n${jpHeader}\n\n${topHeadingMatch[2]}`
        : `# ${htmlJobPosting.title}\n\n${jpHeader}\n\n${markdown}`;
    }
  }
  let textOut = isOriginMarkdown
    ? originMarkdownBody
    : alternateMarkdownBody ||
      customShopifyDoc?.markdown ||
      cmsTwinDoc?.markdown ||
      cpscRecallDoc?.doc.markdown ||
      ssrHydrated?.markdown ||
      (hydratedFromUniversalSchema ? universalSchemaDoc?.markdown : undefined) ||
      (cdpJsonDistilled?.markdown && countTextWords(page.extracted?.text ?? '') < 80 ? markdown : undefined) ||
      feedFormatted?.markdown ||
      vcardFormatted?.markdown ||
      icsFormatted?.markdown ||
      jsonRecordsFormatted?.markdown ||
      (jsonFormatted || csvFormatted || patchFormatted || sourceCodeFormatted ? page.rawBodyStr : undefined) ||
      (page.isHtmlBody ? page.extracted?.text : undefined) ||
      (typeof page.item.text === 'string' && page.item.text) ||
      page.extracted?.text ||
      '';
  let viaOut = page.fetchResUsed.via;
  let pdfEngineOut = typeof page.item.pdfEngine === 'string' ? page.item.pdfEngine : undefined;
  let ocrReportOut: PdfOcrContainerReply['ocr'] | undefined;
  let contentSourceOut: 'origin-markdown' | 'meta-description' | 'ssr-hydration' | undefined = isOriginMarkdown
    ? 'origin-markdown'
    : ssrHydrated
      ? 'ssr-hydration'
      : undefined;

  // Automatic PDF OCR fallback when Poppler `pdftotext` returns empty / scanned-image output (<100 non-whitespace chars).
  if (ocrMode === 'auto' && hasPdfOcr && page.isPdfResponse && markdown.replace(/\s+/g, '').length < 100) {
    const autoOcr = await runPdfOcrFallback({
      url: page.finalUrl,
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
    if (autoOcr.ok && autoOcr.markdown.replace(/\s+/g, '').length > markdown.replace(/\s+/g, '').length) {
      markdown = autoOcr.markdown;
      textOut = autoOcr.markdown;
      viaOut = autoOcr.via;
      pdfEngineOut = autoOcr.pdfEngine;
      ocrReportOut = autoOcr.ocr;
    }
  }

  const preSanitizeMarkdownChars = markdown.length;
  let preSanitizeRedactCut = false;
  // A `text` output cut to the sanitizer budget by a downstream WASM helper must surface as `truncated: true`.
  let textOutBudgetCut = false;
  if (redactPii) {
    const mdRedacted = redactPiiTextReportingCut(markdown);
    markdown = mdRedacted.text;
    preSanitizeRedactCut = mdRedacted.cut;
    const textRedacted = redactPiiTextReportingCut(textOut);
    textOut = textRedacted.text;
    textOutBudgetCut = textRedacted.cut;
  }
  let fullShaped = finalizeScrapedMarkdown(markdown, {
    isPdf: page.isPdfResponse,
    includeImages,
    maxChars: undefined,
    baseUrl: page.finalUrl,
    preserveOriginMarkdown: isOriginMarkdown,
  });
  if (isOriginMarkdown && fullShaped.frontmatterTitle && fullShaped.markdown && !/^#[ \t]+\S/m.test(fullShaped.markdown)) {
    fullShaped = {
      ...fullShaped,
      markdown: `# ${fullShaped.frontmatterTitle}\n\n${fullShaped.markdown}`,
    };
  }
  const boundedCleanMd = boundToSanitizerBudget(redactPii ? redactPiiText(fullShaped.markdown) : fullShaped.markdown);
  let rawCleanMarkdown = boundedCleanMd.text;
  if (boundedCleanMd.cut || preSanitizeRedactCut || fullShaped.truncated) {
    // Any cut so far (redaction input cut, sanitizer budget, post-redaction growth) is a truncation of the whole
    // document; totals are in sanitized-output chars, i.e. the stored Markdown artifact `read_artifact` pages over.
    fullShaped = {
      ...fullShaped,
      ...(boundedCleanMd.cut ? { markdown: rawCleanMarkdown } : {}),
      truncated: true,
      totalChars: rawCleanMarkdown.length,
      nextOffset: rawCleanMarkdown.length,
      remainingChars: 0,
      sourceTruncated: true,
      sourceChars: fullShaped.sourceChars ?? preSanitizeMarkdownChars,
    };
  }
  const mdAssets = !page.isHtmlBody && !page.isPdfResponse ? extractMarkdownLinksAndImages(rawCleanMarkdown, page.finalUrl, includeImages) : undefined;

  // When extracted HTML Markdown has < 50 words and `<meta name="description">` / `og:description`
  // holds substantive text (>= 40 words and > 2x the extracted body), rescue `metadata.description` with `contentSource: "meta-description"`.
  const prelimDescription = page.extracted?.description || (typeof page.item.description === 'string' && page.item.description ? decodeHtmlEntities(page.item.description) : undefined);
  const prelimTitle = page.extracted?.title || (typeof page.item.title === 'string' && page.item.title ? decodeHtmlEntities(page.item.title) : undefined);
  const bodyWordsBeforeRescue = countTextWords(rawCleanMarkdown);
  const metaDescWords = prelimDescription ? countTextWords(prelimDescription) : 0;
  if (
    !isAuthoritativeAdapter &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !customShopifyDoc &&
    !ssrHydrated &&
    !page.extracted?.unhydratedCsrShell &&
    bodyWordsBeforeRescue < 50 &&
    prelimDescription &&
    metaDescWords >= 18 &&
    metaDescWords > bodyWordsBeforeRescue * 2
  ) {
    const cleanDesc = redactPii ? redactPiiText(prelimDescription) : prelimDescription;
    const cleanTitle = prelimTitle ? (redactPii ? redactPiiText(prelimTitle) : prelimTitle) : '';
    const rescuedMd = [cleanTitle ? `# ${cleanTitle}` : '', cleanDesc].filter(Boolean).join('\n\n');
    fullShaped = finalizeScrapedMarkdown(rescuedMd, {
      isPdf: false,
      includeImages,
      maxChars: undefined,
      baseUrl: page.finalUrl,
    });
    rawCleanMarkdown = fullShaped.markdown;
    textOut = cleanDesc;
    contentSourceOut = 'meta-description';
  }

  // External SPA renderer (Crawl4AI / Firecrawl) when a `200 OK` `<script>` or external-iframe SPA shell remained thin (`< 50` words)
  // even after SSR hydration + local browser attempt, provided there is no WAF challenge, login wall, soft-404, or closed posting.
  const isThinIframeShellAfterLocal =
    !isAuthoritativeAdapter && page.isHtmlBody && !customShopifyDoc && countTextWords(rawCleanMarkdown) < 50 && hasExternalOrWidgetIframeLinear(page.rawBodyStr).found;
  if (
    !isAuthoritativeAdapter &&
    registryTwin?.id !== 'walmart' &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !customShopifyDoc &&
    !ssrHydrated &&
    !ytWatchStaticMeta &&
    page.extracted?.extractorId !== 'nfpa' &&
    effectiveRenderMode !== 'off' &&
    countTextWords(rawCleanMarkdown) < 50 &&
    (isThinScriptedPage(page.rawBodyStr, rawCleanMarkdown) || isThinIframeShellAfterLocal)
  ) {
    const preState = classifyContentState({
      status: typeof page.item.status === 'number' ? page.item.status : 200,
      title: prelimTitle,
      markdown: rawCleanMarkdown,
      rawHtml: page.rawBodyStr,
      rendered: Boolean(page.item.rendered === true || page.renderedViaOut !== undefined),
      nowMs: now,
    });
    const strictRobotsBlocksSpa3 =
      hostAdapterPolicy.strictRobots === true &&
      (spaFallbackMode === 'auto' || page.item.status === 403 || Boolean(okWafMatch));
    if (
      !strictRobotsBlocksSpa3 &&
      isEligibleForExternalSpaFallback({
        mode: spaFallbackMode,
        outcome: 'ok',
        status: page.item.status ?? 200,
        waf: okWafMatch,
        contentState: preState.state === 'empty_shell' ? 'active' : preState.state,
        isThinSpa200: true,
      })
    ) {
      const spaOut = await tryExternalSpaFallback({
        url: page.finalUrl,
        env,
        mode: spaFallbackMode,
        robotsAlreadyVerified: true,
        onlyMainContent,
        waitForMs: waitForMsOpt,
        waitSelector: waitSelectorOpt,
        noCache: Boolean(payload.noCache),
        ...(selfHost ? { selfHost } : {}),
        ...(activeTracer ? { tracer: activeTracer } : {}),
      });
      if (spaOut && countTextWords(spaOut.markdown) > countTextWords(rawCleanMarkdown)) {
        const safeSpaFinalUrl = resolveValidatedFinalUrl(spaOut.finalUrl, page.finalUrl, selfHost);
        const cleanSpaMd = redactPii ? redactPiiText(spaOut.markdown) : spaOut.markdown;
        fullShaped = finalizeScrapedMarkdown(cleanSpaMd, {
          isPdf: false,
          includeImages,
          maxChars: undefined,
          baseUrl: safeSpaFinalUrl,
        });
        rawCleanMarkdown = fullShaped.markdown;
        textOut = rawCleanMarkdown;
        page.finalUrl = safeSpaFinalUrl;
        viaOut = spaOut.via;
        page.renderedViaOut = spaOut.provider;
        contentSourceOut = undefined;
      }
    }
  }

  // When `query` is combined with a JSON record array, rank the per-record chunks directly so fields never bleed across records.
  const focused =
    jsonRecordsFormatted && focusQuery
      ? (() => {
          const ranked = rankChunksInMemory(jsonRecordsFormatted.chunks, focusQuery, 5);
          if (ranked.length === 0) return { markdown: rawCleanMarkdown, chunks: [], queryFiltered: false };
          return {
            markdown: [...ranked]
              .sort((a, b) => a.ordinal - b.ordinal)
              .map((c) => c.text)
              .join('\n\n---\n\n'),
            chunks: ranked,
            queryFiltered: true,
          };
        })()
      : applyQueryFocus(focusQuery, rawCleanMarkdown);
  const earlyRecordsForBudget =
    customShopifyDoc?.records ??
    page.extracted?.records ??
    (cmsTwinDoc?.records && cmsTwinDoc.records.length > 0 ? cmsTwinDoc.records : undefined) ??
    (ssrHydrated?.records && ssrHydrated.records.length > 0 ? ssrHydrated.records : undefined) ??
    (cdpJsonDistilled?.records && cdpJsonDistilled.records.length > 0 ? cdpJsonDistilled.records : undefined) ??
    (universalSchemaDoc?.records && universalSchemaDoc.records.length > 0 ? universalSchemaDoc.records : undefined);
  const effectiveOutMaxCharsRaw =
    maxChars ?? (originMdCapTruncated && rawCleanMarkdown.length > MAX_HTML_SCAN_CHARS ? MAX_HTML_SCAN_CHARS : undefined);
  const effectiveOutMaxChars = computeMarkdownBudgetWithRecords(
    effectiveOutMaxCharsRaw,
    stringFormats,
    focused.queryFiltered ? focused.markdown.length : rawCleanMarkdown.length,
    earlyRecordsForBudget,
  );
  const shaped: ReturnType<typeof finalizeScrapedMarkdown> = focused.queryFiltered
    ? finalizeScrapedMarkdown(focused.markdown, {
        isPdf: false,
        includeImages,
        maxChars: effectiveOutMaxChars,
        baseUrl: page.finalUrl,
        preserveOriginMarkdown: isOriginMarkdown,
      })
    : effectiveOutMaxChars !== undefined
      ? (() => {
          // Page the already-sanitized document directly (same fence-safe slicer `read_artifact` uses), so
          // `nextOffset` / `totalChars` are offsets into exactly the Markdown stored as the `md:` artifact.
          const page = sliceMarkdownWithOffsetAndMaxChars(rawCleanMarkdown, 0, effectiveOutMaxChars);
          if (page.truncated) {
            return {
              markdown: page.markdown,
              truncated: true,
              totalChars: page.totalChars,
              nextOffset: page.nextOffset ?? page.totalChars,
              remainingChars: page.remainingChars,
              ...(fullShaped.sourceTruncated ? { sourceTruncated: true, sourceChars: fullShaped.sourceChars } : {}),
            };
          }
          return { ...fullShaped, markdown: page.markdown };
        })()
      : fullShaped;
  markdown = shaped.markdown;
  if (stringFormats.has('text') && !isOriginMarkdown && !hydratedFromJobPostingJsonLd) {
    const boundedText = boundToSanitizerBudget(textOut);
    textOut = boundedText.text;
    textOutBudgetCut = textOutBudgetCut || boundedText.cut;
  }
  textOut = !stringFormats.has('text')
    ? markdown
    : sanitizeScrapedTextOut(isOriginMarkdown || hydratedFromJobPostingJsonLd ? markdown : textOut);

  let llmsPayload: unknown = page.item.llms;
  if (llmsPayload && typeof llmsPayload === 'object') {
    const rawLlmsObj = llmsPayload as Record<string, unknown>;
    if (rawLlmsObj.found === false) {
      recordOriginLlmsAbsent(parsedUrl.origin, now);
    } else {
      const allowedLlmsOrigins = new Set<string>([parsedUrl.origin.toLowerCase()]);
      try {
        const fu = new URL(page.finalUrl);
        if (fu.protocol === 'https:' && (!fu.port || fu.port === '443')) {
          allowedLlmsOrigins.add(fu.origin.toLowerCase());
        }
      } catch {
        // ignore invalid finalUrl
      }
      recordCompanionMdLinksFromLlmsPayload(llmsPayload, allowedLlmsOrigins, now);
      if (rawLlmsObj.usedCompanionMd === true && !goCompanionMd) {
        llmsPayload = {
          ...rawLlmsObj,
          usedCompanionMd: Boolean(
            alternateMarkdownBody &&
              typeof rawLlmsObj.companionMdUrl === 'string' &&
              alternateMarkdownUrl === rawLlmsObj.companionMdUrl,
          ),
        };
      }
    }
  }
  if (!llmsPayload && stringFormats.has('llmsTxt')) {
    try {
      const llmsOriginUrl = `${parsedUrl.origin}/llms.txt`;
      const llmsRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 20,
          options: { includeBody: true, respectRobots: true, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
          requests: [{ id: 'llms-1', url: llmsOriginUrl, kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:llms`,
        retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
        true,
      );
      if (llmsRes.status === 200) {
        const llmsReply = JSON.parse(llmsRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const llmsItem = llmsReply.results?.[0];
        const llmsFinalSameOrigin =
          typeof llmsItem?.finalUrl !== 'string' ||
          !llmsItem.finalUrl.trim() ||
          isSameHttpsOriginAs(llmsItem.finalUrl, parsedUrl.origin.toLowerCase());
        if (llmsItem?.outcome === 'ok' && typeof llmsItem.body === 'string' && llmsFinalSameOrigin) {
          const parsedLlms = parseLlmsTxt(llmsItem.body, llmsOriginUrl);
          if (parsedLlms) {
            llmsPayload = {
              found: true,
              llmsTxtUrl: llmsOriginUrl,
              ...(parsedLlms.title ? { siteTitle: parsedLlms.title } : {}),
              ...(parsedLlms.summary ? { summary: parsedLlms.summary } : {}),
              ...(parsedLlms.fullTxtUrl ? { fullTxtUrl: parsedLlms.fullTxtUrl } : {}),
              relatedLinks: parsedLlms.links.slice(0, 25),
            };
          } else {
            recordOriginLlmsAbsent(parsedUrl.origin, now);
          }
        } else {
          recordOriginLlmsAbsent(parsedUrl.origin, now);
        }
      }
    } catch {
      // Best-effort /llms.txt discovery
    }
  }

  const baseHtmlLinks = page.extracted?.links ?? (Array.isArray(page.item.links) ? page.item.links : []);
  const cmsOrHydratedLinks =
    page.isHtmlBody && (cmsTwinDoc || cpscRecallDoc || ssrHydrated || hydratedFromUniversalSchema) && stringFormats.has('links')
      ? [...extractMarkdownLinksAndImages(rawCleanMarkdown, page.finalUrl, false).links, ...(cpscRecallDoc?.doc.links ?? [])]
      : [];
  const resolvedLinks = page.isHtmlBody
    ? cmsOrHydratedLinks.length > 0
      ? [...new Set([...(baseHtmlLinks as string[]), ...cmsOrHydratedLinks])]
      : baseHtmlLinks
    : feedFormatted && feedFormatted.links.length > 0
      ? feedFormatted.links
      : Array.isArray(page.item.links) && page.item.links.length > 0
        ? page.item.links
        : (mdAssets?.links ?? page.extracted?.links ?? []);
  const resolvedImages = !includeImages
    ? []
    : page.isHtmlBody
      ? (page.extracted?.images ?? [])
      : Array.isArray(page.item.images) && page.item.images.length > 0
        ? (page.item.images as ScrapedImage[]).filter((img) => !isTinyOrAvatarImageUrl(img.url ?? '', img.alt ?? ''))
        : (mdAssets?.images ?? page.extracted?.images ?? []);

  const rawResolvedTitle =
    customShopifyDoc?.title ||
    cmsTwinDoc?.title ||
    cpscRecallDoc?.doc.title ||
    ssrHydrated?.title ||
    page.extracted?.title ||
    universalSchemaDoc?.title ||
    structuredTextFormatted?.title ||
    fullShaped.frontmatterTitle ||
    mdAssets?.title ||
    (typeof page.item.title === 'string' && page.item.title ? decodeHtmlEntities(page.item.title) : undefined) ||
    (typeof (llmsPayload as { matchedEntry?: { title?: string } } | undefined)?.matchedEntry?.title === 'string'
      ? decodeHtmlEntities((llmsPayload as { matchedEntry: { title: string } }).matchedEntry.title)
      : undefined) ||
    (page.isPdfResponse ? extractPdfTitle(rawCleanMarkdown, page.finalUrl) : undefined);
  const rawResolvedDescription =
    customShopifyDoc?.description ||
    cmsTwinDoc?.description ||
    cpscRecallDoc?.doc.description ||
    ssrHydrated?.description ||
    page.extracted?.description ||
    universalSchemaDoc?.description ||
    (structuredTextFormatted as { description?: string } | null)?.description ||
    fullShaped.frontmatterDescription ||
    mdAssets?.description ||
    (typeof page.item.description === 'string' && page.item.description ? decodeHtmlEntities(page.item.description) : undefined);
  const resolvedTitle = sanitizeScrapedMetadataField(
    rawResolvedTitle ? (redactPii ? redactPiiText(rawResolvedTitle) : rawResolvedTitle) : undefined,
    512,
  );
  const resolvedDescription = sanitizeScrapedMetadataField(
    rawResolvedDescription
      ? redactPii
        ? redactPiiText(rawResolvedDescription)
        : rawResolvedDescription
      : undefined,
    2_000,
  );

  const itemStatusForState = typeof page.item.status === 'number' ? page.item.status : 200;
  const rawBodyForContentState = selectRawBodyForContentState({
    rawBodyStr: page.rawBodyStr,
    contentType: page.item.contentType,
    status: itemStatusForState,
    isHtml: page.isHtmlBody,
    isPdf: page.isPdfResponse,
    isOriginMarkdown,
    isAuthoritativeAdapter,
  });
  const contentStateCheck: { state: ContentState; reason?: string } = classifyContentState({
    status: itemStatusForState,
    url: normalizedUrl,
    finalUrl: page.finalUrl,
    title: resolvedTitle,
    markdown: rawCleanMarkdown,
    ...(rawBodyForContentState !== undefined ? { rawHtml: rawBodyForContentState } : {}),
    rendered: Boolean(page.item.rendered === true || page.renderedViaOut !== undefined),
    ...(htmlJobPosting?.validThrough ? { validThrough: htmlJobPosting.validThrough } : {}),
    nowMs: now,
  });

  const nonEmptyUniversalRecords =
    (cmsTwinDoc?.records && cmsTwinDoc.records.length > 0 ? cmsTwinDoc.records : undefined) ??
    (ssrHydrated?.records && ssrHydrated.records.length > 0 ? ssrHydrated.records : undefined) ??
    (cdpJsonDistilled?.records && cdpJsonDistilled.records.length > 0 ? cdpJsonDistilled.records : undefined) ??
    (universalSchemaDoc?.records && universalSchemaDoc.records.length > 0 ? universalSchemaDoc.records : undefined);
  const universalStructuredOut =
    cmsTwinDoc?.structured ??
    ssrHydrated?.structured ??
    cdpJsonDistilled?.structured ??
    universalSchemaDoc?.structured;

  // Same precedence as the response's `records` output below: custom-domain Shopify / adapter records first, so
  // `product` and `json` schema fields such as `sku` can be filled from them.
  const recordsForJson = [customShopifyDoc?.records, page.extracted?.records, nonEmptyUniversalRecords].find(
    (r): r is NonNullable<typeof r> => Array.isArray(r) && r.length > 0,
  );
  const recordsFromLiveTwin =
    recordsForJson !== undefined &&
    ((customCommerceLiveTwin && recordsForJson === customShopifyDoc?.records) ||
      (Boolean(cmsTwinDoc?.records?.length) && recordsForJson === cmsTwinDoc?.records));

  let productOut: Record<string, unknown> | null = null;
  if (stringFormats.has('product')) {
    productOut = extractStructuredProduct({
      rawBody: page.rawBodyStr,
      finalUrl: page.finalUrl,
      fallbackTitle: resolvedTitle,
      fallbackDescription: resolvedDescription,
    });
    if (recordsForJson?.[0]) {
      productOut = backfillProductFromRecord(productOut, recordsForJson[0], {
        finalUrl: page.finalUrl,
        fallbackTitle: resolvedTitle,
        fallbackDescription: resolvedDescription,
        preferRecordAvailability: recordsFromLiveTwin,
      });
    }
  }

  const attributesOut =
    attributesSpec && page.isHtmlBody ? extractHtmlAttributesBySelectors(page.rawBodyStr, attributesSpec) : undefined;
  const docForJson: ExtractedDocument | undefined = jsonSchemaSpec
    ? {
        markdown: rawCleanMarkdown,
        text: textOut || rawCleanMarkdown,
        title: resolvedTitle,
        description: resolvedDescription,
        language: page.extracted?.language,
        canonicalUrl: page.extracted?.canonicalUrl ?? page.finalUrl,
        favicon: (typeof page.item.favicon === 'string' && page.item.favicon) || page.extracted?.favicon,
        ...(recordsForJson ? { records: recordsForJson } : {}),
        ...(recordsFromLiveTwin ? { preferRecordAvailability: true } : {}),
        links: resolvedLinks as string[],
        images: resolvedImages as ScrapedImage[],
        branding: page.extracted?.branding ?? {
          title: resolvedTitle,
          description: resolvedDescription,
          canonicalUrl: page.extracted?.canonicalUrl ?? page.finalUrl,
        },
      }
    : undefined;

  let structuredJsonOut: Record<string, unknown> | undefined;
  let remainingUnmatchedJsonFields: string[] = [];
  if (jsonSchemaSpec && docForJson) {
    const heuristicDiag = extractStructuredJsonFromPageWithDiagnostics(page.rawBodyStr, docForJson, jsonSchemaSpec.schema);
    structuredJsonOut = heuristicDiag.data;
    const pickedKeys = new Set<string>();
    if (jsonFormatted?.parsed && typeof jsonFormatted.parsed === 'object' && !Array.isArray(jsonFormatted.parsed)) {
      const srcObj = jsonFormatted.parsed as Record<string, unknown>;
      const props =
        jsonSchemaSpec.schema && typeof jsonSchemaSpec.schema.properties === 'object' && jsonSchemaSpec.schema.properties !== null
          ? Object.keys(jsonSchemaSpec.schema.properties as Record<string, unknown>)
          : Object.keys(srcObj);
      const directPicked: Record<string, unknown> = {};
      for (const k of props) {
        if (k in srcObj && srcObj[k] !== undefined) {
          directPicked[k] = srcObj[k];
          pickedKeys.add(k);
        }
      }
      structuredJsonOut = { ...structuredJsonOut, ...directPicked };
    }
    remainingUnmatchedJsonFields = heuristicDiag.unmatchedFields.filter((f) => !pickedKeys.has(f));
  }

  if (checkPromptInjection) {
    const serializedJobPosting = htmlJobPosting ? JSON.stringify(htmlJobPosting) : '';
    const serializedCommerceRecords = customShopifyDoc?.records ? JSON.stringify(customShopifyDoc.records) : '';
    const serializedExtractedRecords = page.extracted?.records ? JSON.stringify(page.extracted.records) : '';
    const serializedUniversalRecords = nonEmptyUniversalRecords ? JSON.stringify(nonEmptyUniversalRecords) : '';
    const serializedUniversalStructured = universalStructuredOut ? JSON.stringify(universalStructuredOut) : '';
    const serializedProduct = productOut ? JSON.stringify(productOut) : '';
    const serializedAttributes = attributesOut ? JSON.stringify(attributesOut) : '';
    const serializedHeuristicJson = structuredJsonOut ? JSON.stringify(structuredJsonOut) : '';
    const mdForInjectionCheck = [
      resolvedTitle,
      resolvedDescription,
      rawCleanMarkdown,
      rawJsonLdStringsForPiCheck,
      rawSchemaOrgPiStrings,
      cmsTwinDoc?.rawDecodedStringsForPiCheck,
      ssrHydrated?.rawDecodedStringsForPiCheck,
      cdpJsonDistilled?.rawDecodedStringsForPiCheck,
      serializedJobPosting,
      serializedCommerceRecords,
      serializedExtractedRecords,
      serializedUniversalRecords,
      serializedUniversalStructured,
      serializedProduct,
      serializedAttributes,
      serializedHeuristicJson,
    ]
      .filter(Boolean)
      .join('\n\n');
    const piCheck = detectPromptInjection({
      markdown: mdForInjectionCheck,
      ...(page.isHtmlBody || isOriginMarkdown ? { rawHtml: page.rawBodyStr } : {}),
    });
    if (piCheck.detected) {
      await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
      return {
        status: 403,
        via: viaOut,
        body: {
          ok: false,
          url: normalizedUrl,
          finalUrl: page.finalUrl,
          error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
          message: `Prompt injection guard blocked page content (${piCheck.triggers.join(', ')})`,
          triggers: piCheck.triggers,
        },
      };
    }
  }

  let pdfPagesArray: string[] | undefined;
  let fullMarkedPdfMarkdown: string | undefined;
  if (page.isPdfResponse && (pdfParserOpts.includePagesArray || pdfParserOpts.includePageMarkers)) {
    const rawPdfSource = typeof page.item.markdown === 'string' && page.item.markdown ? page.item.markdown : rawCleanMarkdown;
    const splitPdf = splitPdfPagesAndMarkers(rawPdfSource, pdfParserOpts.includePageMarkers);
    if (pdfParserOpts.includePagesArray) {
      pdfPagesArray = splitPdf.pages;
    }
    if (pdfParserOpts.includePageMarkers && splitPdf.markedMarkdown) {
      const markedFull = finalizeScrapedMarkdown(splitPdf.markedMarkdown, {
        isPdf: true,
        includeImages,
        baseUrl: page.finalUrl,
        allowPdfPageMarkers: true,
      });
      fullMarkedPdfMarkdown = markedFull.markdown;
      markdown = finalizeScrapedMarkdown(splitPdf.markedMarkdown, {
        isPdf: true,
        includeImages,
        maxChars,
        baseUrl: page.finalUrl,
        allowPdfPageMarkers: true,
      }).markdown;
    }
  }

  const llmResolved =
    stringFormats.has('summary') || Boolean(jsonSchemaSpec)
      ? resolveLlmConfig({
          env: env as OptionalStorageBindings & LlmEnvBindings,
          requestLlm: payload.llm,
          selfHost,
        })
      : { ok: true as const, config: null };
  const activeLlmConfig = llmResolved.ok ? llmResolved.config : null;

  let summaryOut: string | undefined;
  if (stringFormats.has('summary')) {
    const sumRes = await summarizeMarkdownWithOptionalLlm({
      markdown: rawCleanMarkdown.slice(0, 32_768),
      title: resolvedTitle,
      llmConfig: activeLlmConfig,
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    summaryOut = sumRes.summary;
  }

  const wantRawBase64Out = rawBase64Explicit || (page.isPdfResponse && pdfParserOpts.skipPdfParsing);
  const rawBase64Out = precomputedRawBase64 ?? (wantRawBase64Out ? encodeBodyToRawBase64(page.item) : undefined);

  let jsonExtractionModeOut: 'heuristic' | 'llm' | undefined;
  const scrapeWarnings: string[] = [...(page.extracted?.warnings ?? []), ...page.nodeOffloadWarnings];
  if (wantRawBase64Out && rawBase64Out === undefined && (page.item.bodyBase64Omitted === true || page.item.bodyOmitted === true)) {
    scrapeWarnings.push(
      'rawBase64 was requested but the body was too large to return inline (batch body budget); fetch the stored artifact instead.',
    );
  }
  if (autoBrowserUnavailable && page.renderedViaOut === undefined && countTextWords(rawCleanMarkdown) < 50) {
    scrapeWarnings.push(
      'Page appears to require JavaScript rendering, but no connected worker advertises browser-v1. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration or run a Docker worker with --security-opt seccomp=./deploy/seccomp/chromium-sandbox.json.',
    );
  }
  if (jsonSchemaSpec && docForJson) {
    if (activeLlmConfig && (jsonSchemaSpec.prompt || jsonSchemaSpec.schema)) {
      const llmExt = await extractJsonWithOptionalLlm({
        markdown: rawCleanMarkdown,
        title: resolvedTitle,
        url: page.finalUrl,
        prompt: jsonSchemaSpec.prompt,
        schema: jsonSchemaSpec.schema,
        heuristicFallback: structuredJsonOut ?? {},
        llmConfig: activeLlmConfig,
        ...(activeTracer ? { tracer: activeTracer } : {}),
      });
      structuredJsonOut = llmExt.data;
      jsonExtractionModeOut = llmExt.viaLlm ? 'llm' : 'heuristic';
      if (!llmExt.viaLlm && remainingUnmatchedJsonFields.length > 0) {
        scrapeWarnings.push(
          `Keyless heuristic schema extraction could not match [${remainingUnmatchedJsonFields.join(', ')}] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction.`,
        );
      }
    } else {
      jsonExtractionModeOut = 'heuristic';
      if (remainingUnmatchedJsonFields.length > 0) {
        scrapeWarnings.push(
          `Keyless heuristic schema extraction could not match [${remainingUnmatchedJsonFields.join(', ')}] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction.`,
        );
      }
    }
  }

  const writeNow = params.now ?? Date.now();
  let art = !isPrivateScrape ? (page.item.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
  let markdownArtifactId: string | undefined;
  // A JSON response keeps its raw body as its own artifact, so callers get both ids (raw `artifactId` and
  // `markdownArtifactId`). A node's R2 sink already stores one; a reply without one is stored here.
  // Kept apart from `art` on purpose: `art` means "the ingest workflow owns this body" (it gates hub-side FTS5
  // indexing and cache keys), and a hub-written raw blob has no ingest manifest behind it.
  let hubRawJsonArt: { blobSha256: string; contentSha256: string } | undefined;
  if (
    !isPrivateScrape &&
    !art?.blobSha256 &&
    env.ARTIFACTS &&
    payload.ephemeral !== true &&
    page.item.truncated !== true &&
    page.rawBodyStr &&
    (jsonFormatted || jsonRecordsFormatted)
  ) {
    try {
      const storedRaw = await writeArtifactToR2({
        bucket: env.ARTIFACTS,
        rawBytes: new TextEncoder().encode(page.rawBodyStr),
        retention: 'transient',
      });
      hubRawJsonArt = { blobSha256: storedRaw.blobSha256, contentSha256: storedRaw.contentSha256 };
    } catch {
      // Non-fatal: the scrape still returns Markdown.
    }
  }
  if (isPrivateScrape && payload.ephemeral !== true && rawCleanMarkdown) {
    if (env.ARTIFACTS && !Boolean(payload.noCache) && page.item.truncated !== true) {
      try {
        const rawBytesForPrivate =
          typeof page.item.bodyBase64 === 'string' && page.item.bodyBase64.length > 0
            ? decodeBase64ToBytes(page.item.bodyBase64)
            : typeof page.item.body === 'string' && page.item.bodyEncoding === 'base64' && page.item.body.length > 0
              ? decodeBase64ToBytes(page.item.body)
              : page.rawBodyStr
                ? new TextEncoder().encode(page.rawBodyStr)
                : new TextEncoder().encode(rawCleanMarkdown);
        const privStored = await writePrivateCachedScrape({
          bucket: env.ARTIFACTS,
          userId,
          url: normalizedUrl,
          markdown: rawCleanMarkdown,
          rawBytes: rawBytesForPrivate,
          ...(resolvedTitle ? { title: resolvedTitle } : {}),
          ...(page.extracted?.language ? { language: page.extracted.language } : {}),
          status: typeof page.item.status === 'number' ? page.item.status : 200,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          optionsHash: scrapeOptionsHash,
          writeUrlCache: canUseOptionsR2Cache && !needsLiveHtml && !hasNonDefaultCacheOptionsWithoutRedact,
          now: page.postFetchNow,
        });
        art = {
          ...(privStored.blobSha256 ? { blobSha256: privStored.blobSha256 } : {}),
          contentSha256: privStored.contentSha256,
        };
        if (shaped.truncated) {
          markdownArtifactId = `md:${privStored.markdownSha256}`;
        }
      } catch {
        // Non-fatal if private R2 write fails
      }
    } else if (env.ARTIFACTS && shaped.truncated) {
      try {
        const mdContentSha = await sha256HexString(rawCleanMarkdown);
        await primeSanitizedMarkdownCache(mdContentSha, rawCleanMarkdown, {
          userId,
          privateOnly: true,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
        });
        await env.ARTIFACTS.put(
          r2PrivateDerivedKey(userId, SCRAPE_PIPELINE_VERSION, 'markdown', mdContentSha),
          rawCleanMarkdown,
          {
            httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
            customMetadata: {
              pipelineVersion: String(SCRAPE_PIPELINE_VERSION),
              userId: sanitizeStorageUserId(userId),
              visibility: 'private',
            },
          },
        );
        markdownArtifactId = `md:${mdContentSha}`;
      } catch {
        // Non-fatal if private derived R2 write fails
      }
    }
    if (
      scopedUserCollectionId &&
      env.SEARCH &&
      contentStateCheck.state !== 'soft_404' &&
      contentStateCheck.state !== 'login_wall' &&
      contentStateCheck.state !== 'temporarily_unavailable'
    ) {
      try {
        const idx = new D1FtsSearchIndex(env.SEARCH);
        const privPageId = `pg_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${normalizedUrl}`)).slice(0, 32)}`;
        const privDocId = `pdoc_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${rawCleanMarkdown}`)).slice(0, 32)}`;
        await idx.replacePageChunks({
          collectionId: scopedUserCollectionId,
          documentId: privDocId,
          pageId: privPageId,
          url: normalizedUrl,
          title: resolvedTitle || normalizedUrl,
          markdown: rawCleanMarkdown,
          fetchedAt: writeNow,
        });
      } catch {
        // Non-fatal if FTS5 indexing fails
      }
    }
  } else if (!isPrivateScrape && payload.ephemeral !== true && shaped.truncated && env.ARTIFACTS && rawCleanMarkdown) {
    const usesUpgradedBody = Boolean(
      alternateMarkdownBody ||
        ocrReportOut ||
        structuredTextFormatted ||
        contentSourceOut ||
        htmlJobPosting ||
        customShopifyDoc ||
        cmsTwinDoc ||
        cpscRecallDoc ||
        hydratedFromUniversalSchema ||
        universalSchemaDoc?.headerMarkdown ||
        cdpJsonDistilled?.markdown,
    );
    const computedCleanMdSha = await sha256HexString(rawCleanMarkdown);
    const mdContentSha =
      !usesUpgradedBody && art?.contentSha256 && isValidSha256Hex(art.contentSha256)
        ? art.contentSha256
        : computedCleanMdSha;
    try {
      await primeSanitizedMarkdownCache(mdContentSha, rawCleanMarkdown, {
        userId,
        privateOnly: false,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        rawSha256: computedCleanMdSha,
      });
      await env.ARTIFACTS.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', mdContentSha), rawCleanMarkdown, {
        httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
        customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
      });
      markdownArtifactId = `md:${mdContentSha}`;
    } catch {
      // Non-fatal if R2 derived cache write fails.
    }
  }

  const redirectAnalysis = analyzeUrlRedirect(normalizedUrl, page.finalUrl);
  const computedChanges = stringFormats.has('changes')
    ? computeMarkdownChanges(prevMarkdownForChanges, rawCleanMarkdown)
    : undefined;

  const boundedInlineScreenshots = capActionScreenshots(page.item.actionScreenshots);
  const boundedActionScrapes = (() => {
    if (!Array.isArray(page.item.actionScrapes)) return undefined;
    const out: unknown[] = [];
    let totalBytes = 0;
    for (const entry of page.item.actionScrapes) {
      if (out.length >= 8) break;
      const serializedLen = typeof entry === 'string' ? entry.length : JSON.stringify(entry ?? '').length;
      if (serializedLen > 8 * 1024 * 1024 || totalBytes + serializedLen > 8 * 1024 * 1024) continue;
      out.push(entry);
      totalBytes += serializedLen;
    }
    return out;
  })();
  const actionOutputsObj =
    inlineActions.length > 0 ||
    boundedInlineScreenshots.length > 0 ||
    boundedActionScrapes !== undefined ||
    Array.isArray(page.item.javascriptReturns) ||
    typeof page.item.pdfBase64 === 'string'
      ? {
          ...(boundedInlineScreenshots.length > 0 ? { screenshots: boundedInlineScreenshots } : {}),
          ...(boundedActionScrapes !== undefined ? { scrapes: boundedActionScrapes } : {}),
          ...(Array.isArray(page.item.javascriptReturns) ? { javascriptReturns: page.item.javascriptReturns } : {}),
          ...(typeof page.item.pdfBase64 === 'string' && page.item.pdfBase64 ? { pdfs: [page.item.pdfBase64] } : {}),
        }
      : undefined;

  const itemGlobals =
    (page.item.frameworkGlobals ?? page.item.globals) &&
    typeof (page.item.frameworkGlobals ?? page.item.globals) === 'object' &&
    !Array.isArray(page.item.frameworkGlobals ?? page.item.globals)
      ? ((page.item.frameworkGlobals ?? page.item.globals) as BrowserFrameworkGlobals)
      : undefined;
  const finalHeadersForDetect = readItemHeaders();
  const detectedStack = !page.isPdfResponse
    ? detectSiteFrameworkLinear({
        url: page.finalUrl,
        body: isOriginMarkdown || page.isHtmlBody ? page.rawBodyStr : '',
        ...(isOriginMarkdown ? { contentSource: 'origin-markdown' as const } : page.isHtmlBody ? { contentSource: 'html' as const } : {}),
        ...(finalHeadersForDetect ? { headers: finalHeadersForDetect } : {}),
        ...(itemGlobals ? { globals: itemGlobals } : {}),
      })
    : null;
  const hasDetectedStack = Boolean(
    detectedStack &&
      (detectedStack.platform ||
        detectedStack.framework ||
        detectedStack.generators.length > 0 ||
        (detectedStack.contentFlags && detectedStack.contentFlags.length > 0)),
  );

  const parsedFinalWiki = parseWikipediaArticleUrl(page.finalUrl);
  const extractorIdOut =
    customCommerceId ??
    cmsTwinDoc?.extractorId ??
    cpscRecallDoc?.extractorId ??
    page.extracted?.extractorId ??
    (detectOnlyJsonLdOnly && detectOnlyHit ? detectOnlyHit.adapter : undefined) ??
    (parsedFinalWiki ? 'mediawiki' : undefined);
  const detectedWithAdapter: Record<string, unknown> | null = detectedStack
    ? {
        ...detectedStack,
        ...(extractorIdOut ? { adapter: extractorIdOut } : {}),
      }
    : extractorIdOut
      ? { generators: [], adapter: extractorIdOut }
      : null;
  const hasDetectedOut = Boolean(
    hasDetectedStack || Boolean(extractorIdOut),
  );
  if (extractorIdOut) {
    setActiveSpanAttribute('edgefetch.adapter_id', extractorIdOut, activeTracer ?? undefined);
  }
  const rawAdapterRecords =
    customShopifyDoc?.records ??
    page.extracted?.records ??
    nonEmptyUniversalRecords ??
    (stringFormats.has('records') && page.isHtmlBody && page.rawBodyStr ? extractListRecords(page.rawBodyStr, page.finalUrl) : undefined);
  const urlSafeAdapterRecords = rawAdapterRecords !== undefined ? sanitizeRecordUrlsDeep(rawAdapterRecords) : undefined;
  const adapterRecordsOut =
    urlSafeAdapterRecords !== undefined
      ? redactPii
        ? redactPiiDeep(urlSafeAdapterRecords)
        : urlSafeAdapterRecords
      : undefined;
  const rawAdapterPagination = customShopifyDoc?.pagination ?? page.extracted?.pagination;
  const adapterPaginationOut =
    rawAdapterPagination !== undefined ? (redactPii ? redactPiiDeep(rawAdapterPagination) : rawAdapterPagination) : undefined;
  const safeUniversalStructuredOut =
    universalStructuredOut !== undefined
      ? redactPii
        ? redactPiiDeep(sanitizeRecordUrlsDeep(universalStructuredOut))
        : sanitizeRecordUrlsDeep(universalStructuredOut)
      : undefined;
  const safeHtmlJobPosting = htmlJobPosting
    ? redactPii
      ? redactPiiDeep(sanitizeRecordUrlsDeep(htmlJobPosting))
      : sanitizeRecordUrlsDeep(htmlJobPosting)
    : null;
  const safeProductOut = productOut
    ? sanitizeRecordUrlsDeep(redactPii ? redactPiiDeep(productOut) : productOut)
    : null;
  const safeAttributesOut = attributesOut ? (redactPii ? redactPiiDeep(attributesOut) : attributesOut) : undefined;
  const safeStructuredJsonOut = structuredJsonOut
    ? redactPii
      ? redactPiiDeep(sanitizeRecordUrlsDeep(structuredJsonOut))
      : sanitizeRecordUrlsDeep(structuredJsonOut)
    : undefined;
  const safeSummaryOut = summaryOut !== undefined ? (redactPii ? redactPiiText(summaryOut) : summaryOut) : undefined;
  const adapterTotalOut =
    customShopifyDoc?.total ??
    page.extracted?.total ??
    cmsTwinDoc?.total ??
    ssrHydrated?.total ??
    cdpJsonDistilled?.total ??
    universalSchemaDoc?.total;
  const adapterReturnedOut =
    customShopifyDoc?.returned ??
    page.extracted?.returned ??
    cmsTwinDoc?.returned ??
    ssrHydrated?.returned ??
    cdpJsonDistilled?.returned ??
    universalSchemaDoc?.returned;
  const adapterTruncatedOut =
    customShopifyDoc?.truncated ??
    page.extracted?.truncated ??
    cmsTwinDoc?.truncated ??
    ssrHydrated?.truncated ??
    cdpJsonDistilled?.truncated;
  const adapterNextCursorOut =
    customShopifyDoc?.nextCursor ??
    page.extracted?.nextCursor ??
    cmsTwinDoc?.nextCursor ??
    ssrHydrated?.nextCursor ??
    cdpJsonDistilled?.nextCursor;
  const adapterRecordsBudgeted = applyRecordsMaxCharsBudget(
    adapterRecordsOut,
    maxChars,
    stringFormats.has('markdown') ? markdown.length : 0,
    adapterTotalOut,
    adapterReturnedOut,
    adapterTruncatedOut,
    stringFormats.has('records'),
  );
  const rawResolvedAuthor = customShopifyDoc?.author ?? page.extracted?.author ?? universalSchemaDoc?.author;
  const resolvedAuthor = sanitizeScrapedMetadataField(
    rawResolvedAuthor ? (redactPii ? redactPiiText(rawResolvedAuthor) : rawResolvedAuthor) : undefined,
    256,
  );
  const resolvedPublishedTime = sanitizeScrapedTimestampField(
    customShopifyDoc?.publishedTime ??
      cmsTwinDoc?.publishedTime ??
      cpscRecallDoc?.doc.publishedTime ??
      page.extracted?.publishedTime ??
      htmlJobPosting?.datePosted ??
      universalSchemaDoc?.publishedTime,
    128,
  );
  const resolvedModifiedTime = sanitizeScrapedTimestampField(
    cmsTwinDoc?.modifiedTime ?? page.extracted?.modifiedTime ?? universalSchemaDoc?.modifiedTime,
    128,
  );
  const rawResolvedSiteName = page.extracted?.siteName ?? htmlJobPosting?.hiringOrganization ?? universalSchemaDoc?.siteName;
  const resolvedSiteName = sanitizeScrapedMetadataField(
    rawResolvedSiteName ? (redactPii ? redactPiiText(rawResolvedSiteName) : rawResolvedSiteName) : undefined,
    256,
  );

  const resolvedFavicon = (typeof page.item.favicon === 'string' && page.item.favicon) || page.extracted?.favicon || defaultFaviconForUrl(page.finalUrl);
  const resolvedContentType = page.isPdfResponse ? 'application/pdf' : (typeof page.item.contentType === 'string' ? page.item.contentType : undefined);
  const resolvedWordCount = rawCleanMarkdown ? countTextWords(rawCleanMarkdown) : undefined;
  const resolvedRendered = Boolean(renderMode === 'always' || page.renderedViaOut !== undefined);

  if (baseOptionsCacheEligible && payload.ephemeral !== true && Boolean(payload.noCache) && env.ARTIFACTS) {
    await deleteOptionsScrapeCacheIfNoCache(request);
  } else if (
    canUseOptionsR2Cache &&
    payload.ephemeral !== true &&
    !Boolean(payload.noCache) &&
    page.item.truncated !== true &&
    // Transient "temporarily unavailable" pages (maintenance / "try again later") are never cached as content.
    contentStateCheck.state !== 'temporarily_unavailable' &&
    env.ARTIFACTS &&
    rawCleanMarkdown
  ) {
    let rawBodyShaForCache: string | undefined =
      art?.contentSha256 && isValidSha256Hex(art.contentSha256)
        ? art.contentSha256
        : typeof page.item.contentSha256 === 'string' && isValidSha256Hex(page.item.contentSha256)
          ? page.item.contentSha256
          : typeof page.rawBodyStr === 'string' && page.rawBodyStr.length > 0
            ? await sha256HexString(page.rawBodyStr)
            : undefined;
    if (!rawBodyShaForCache) {
      const b64 =
        typeof page.item.bodyBase64 === 'string' && page.item.bodyBase64.length > 0
          ? page.item.bodyBase64
          : typeof page.item.body === 'string' && page.item.bodyEncoding === 'base64' && page.item.body.length > 0
            ? page.item.body
            : '';
      if (b64) {
        try {
          rawBodyShaForCache = await sha256HexBytes(decodeBase64ToBytes(b64));
        } catch {
          rawBodyShaForCache = undefined;
        }
      }
    }
    const contentShaForCache = rawBodyShaForCache ?? (await sha256HexString(rawCleanMarkdown));
    const docIdForCache = `doc_${(await sha256HexString(`${contentShaForCache}:${SCRAPE_PIPELINE_VERSION}:${scrapeOptionsHash}`)).slice(0, 32)}`;
    await writeOptionsScrapeCache({
      bucket: env.ARTIFACTS,
      isPrivate: isPrivateScrape,
      userId,
      optionsHash: scrapeOptionsHash,
      ...(env.META ? { metaDb: env.META } : {}),
      record: {
        url: normalizedUrl,
        finalUrl: page.finalUrl,
        markdown: fullMarkedPdfMarkdown ?? rawCleanMarkdown,
        ...(pdfPagesArray ? { pages: pdfPagesArray } : {}),
        contentSha256: contentShaForCache,
        ...(rawBodyShaForCache ? { rawContentSha256: rawBodyShaForCache } : {}),
        ...(art?.blobSha256 ? { blobSha256: art.blobSha256 } : {}),
        documentId: docIdForCache,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        ...(resolvedTitle ? { title: resolvedTitle } : {}),
        ...(resolvedDescription ? { description: resolvedDescription } : {}),
        ...(page.extracted?.language ? { language: page.extracted.language } : {}),
        ...(resolvedFavicon ? { favicon: resolvedFavicon } : {}),
        canonicalUrl: safeCanonicalUrl ?? page.extracted?.canonicalUrl ?? page.finalUrl,
        ...(resolvedContentType ? { contentType: resolvedContentType } : {}),
        ...(resolvedWordCount !== undefined ? { wordCount: resolvedWordCount } : {}),
        rendered: resolvedRendered,
        ...(page.renderedViaOut ? { renderedVia: page.renderedViaOut } : {}),
        ...(resolvedRendered && typeof page.item.blockedTrackers === 'number'
          ? { blockedTrackers: page.item.blockedTrackers }
          : {}),
        contentState: contentStateCheck.state,
        ...(extractorIdOut ? { extractorId: extractorIdOut } : {}),
        ...(hasDetectedOut && detectedWithAdapter ? { detected: detectedWithAdapter } : {}),
        ...(finalHeadersForDetect?.etag ? { etag: finalHeadersForDetect.etag } : {}),
        ...(finalHeadersForDetect?.['last-modified'] ? { lastModified: finalHeadersForDetect['last-modified'] } : {}),
        ...(stringFormats.has('links') ? { links: resolvedLinks } : {}),
        ...(stringFormats.has('images') ? { images: resolvedImages } : {}),
        status: typeof page.item.status === 'number' ? page.item.status : 200,
        lastFetchedAt: page.postFetchNow,
      },
    }).catch(() => undefined);
  }

  if (
    !isPrivateScrape &&
    collectionId &&
    env.SEARCH &&
    payload.ephemeral !== true &&
    rawCleanMarkdown &&
    contentStateCheck.state !== 'soft_404' &&
    contentStateCheck.state !== 'login_wall' &&
    contentStateCheck.state !== 'temporarily_unavailable' &&
    (!art?.blobSha256 ||
      Boolean(customShopifyDoc || cmsTwinDoc || cpscRecallDoc || hydratedFromUniversalSchema || alternateMarkdownBody))
  ) {
    try {
      const idx = new D1FtsSearchIndex(env.SEARCH);
      const pubPageId = `pg_${(await sha256HexString(normalizedUrl)).slice(0, 32)}`;
      const pubDocId = `doc_${(await sha256HexString(rawCleanMarkdown)).slice(0, 32)}`;
      await idx.replacePageChunks({
        collectionId,
        documentId: pubDocId,
        pageId: pubPageId,
        url: normalizedUrl,
        title: resolvedTitle || normalizedUrl,
        markdown: rawCleanMarkdown,
        fetchedAt: writeNow,
      });
    } catch {
      // Non-fatal if FTS5 indexing fails
    }
  }

  const screenshotArtifactMeta =
    typeof page.item.screenshotBase64 === 'string' && page.item.screenshotBase64 && env.ARTIFACTS && payload.ephemeral !== true
      ? await storeScreenshotArtifactIfEnabled({
          screenshotBase64: page.item.screenshotBase64,
          bucket: env.ARTIFACTS,
          userId,
          privateOnly: isPrivateScrape,
        })
      : undefined;

  // `formats: ["json"]` keeps a JSON response as JSON. Selection (incl. `jsonFilter`) is Go
  // `jobs.FilterJSONRecordsRaw`; here we only budget it and, when it is too big to inline, point at an artifact whose
  // raw `read_artifact` pages join back to the exact text.
  let jsonTextOut: Record<string, unknown> | undefined;
  if (stringFormats.has('json')) {
    const ctIsJson = typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('json');
    const rawJson =
      (ctIsJson || jsonFormatted || jsonRecordsFormatted) && page.rawBodyStr ? filterJsonRecordsRaw(page.rawBodyStr, jsonFilterStr) : null;
    if (rawJson && redactPii) rawJson.json = redactPiiText(rawJson.json);
    if (!rawJson) {
      scrapeWarnings.push(
        'formats ["json"] applies to JSON responses only; this response is not JSON. Use { type: "json", schema } to extract JSON from a page.',
      );
    } else {
      if (jsonFilterStr && !rawJson.filterApplied) {
        scrapeWarnings.push('jsonFilter applies to JSON record arrays only; returned the JSON body unfiltered.');
      }
      const jsonBudget = resolveScrapeMaxChars(payload);
      const counts = rawJson.totalRecords > 0 ? { recordCount: rawJson.matchedRecords, totalRecords: rawJson.totalRecords } : {};
      if (jsonBudget === undefined || rawJson.json.length <= jsonBudget) {
        jsonTextOut = { jsonText: rawJson.json, ...counts };
      } else {
        let jsonArtifactId = !rawJson.filterApplied ? (art?.blobSha256 ?? hubRawJsonArt?.blobSha256) : undefined;
        if (!jsonArtifactId && env.ARTIFACTS && payload.ephemeral !== true) {
          try {
            jsonArtifactId = (
              await writeArtifactToR2({
                bucket: env.ARTIFACTS,
                rawBytes: new TextEncoder().encode(rawJson.json),
                retention: 'transient',
                userId,
                privateOnly: isPrivateScrape,
              })
            ).blobSha256;
          } catch {
            jsonArtifactId = undefined;
          }
        }
        jsonTextOut = {
          jsonTruncated: true,
          jsonChars: rawJson.json.length,
          ...(jsonArtifactId ? { jsonArtifactId } : {}),
          ...counts,
        };
        scrapeWarnings.push(
          jsonArtifactId
            ? `JSON (${rawJson.json.length} chars) is larger than maxChars; page it with read_artifact({ artifactId: jsonArtifactId, format: "raw" }) and join the pages.`
            : `JSON (${rawJson.json.length} chars) is larger than maxChars and could not be stored; raise maxChars or narrow jsonFilter.`,
        );
      }
    }
  }

  // The adapter's source failed and the page fallback ran instead. An empty page must not look like a success (PubMed
  // answers HTTP 203 with an empty body while Europe PMC is slow); a page with content says where it came from.
  if (registryTwin && registryTwinFailure) {
    if (!markdown.trim() && adapterRecordsBudgeted.records === undefined) {
      setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
      return {
        status: 503,
        via: viaOut,
        body: {
          ok: false,
          success: false,
          outcome: 'adapter_unavailable',
          error: 'adapter_unavailable',
          adapter: registryTwin.id,
          extractorId: registryTwin.id,
          retryable: true,
          upstreamStatus: page.item.status ?? 200,
          message: `The ${registryTwin.id} adapter could not read its source (${registryTwinFailure}) and the page itself had no content (HTTP ${page.item.status ?? 200}); retry shortly.`,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        },
      };
    }
    scrapeWarnings.push(
      `The ${registryTwin.id} adapter could not read its source (${registryTwinFailure}); this result is the page itself.`,
    );
  }

  const finalItemTrace = getItemTrace(page.item);
  const out: Record<string, unknown> = {
    ok: true,
    cached: false,
    ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
    pipelineVersion: SCRAPE_PIPELINE_VERSION,
    url: normalizedUrl,
    finalUrl: page.finalUrl,
    ...(resolvedTitle ? { title: resolvedTitle } : {}),
    ...(safeCanonicalUrl && safeCanonicalUrl !== page.finalUrl ? { canonicalUrl: safeCanonicalUrl } : {}),
    ...(crossOriginCanonical ? { crossOriginCanonical: true } : {}),
    ...(redirectAnalysis.redirected ? redirectAnalysis : {}),
    status: page.item.status ?? 200,
    via: viaOut,
    ...(finalItemTrace ? { trace: finalItemTrace } : {}),
    ...(page.item.extractedOnNode === true ? { extractedOnNode: true } : {}),
    ...(extractorIdOut ? { extractorId: extractorIdOut } : {}),
    ...(hasDetectedOut && detectedWithAdapter ? { detected: detectedWithAdapter } : {}),
    contentState: contentStateCheck.state,
    ...(contentStateCheck.reason ? { contentStateReason: contentStateCheck.reason } : {}),
    ...(contentSourceOut ? { contentSource: contentSourceOut } : {}),
    rendered: resolvedRendered,
    ...(page.renderedViaOut ? { renderedVia: page.renderedViaOut } : {}),
    ...(resolvedWordCount !== undefined ? { wordCount: resolvedWordCount } : {}),
    ...(resolvedFavicon ? { favicon: resolvedFavicon } : {}),
    ...(resolvedContentType ? { contentType: resolvedContentType } : {}),
    ...(scrapeWarnings.length > 0 ? { warnings: scrapeWarnings } : {}),
    ...(safeHtmlJobPosting ? { jobPosting: safeHtmlJobPosting } : {}),
    ...(safeUniversalStructuredOut ? { structured: safeUniversalStructuredOut } : {}),
    ...(adapterRecordsBudgeted.records !== undefined ? { records: adapterRecordsBudgeted.records } : {}),
    ...(adapterPaginationOut !== undefined ? { pagination: adapterPaginationOut } : {}),
    ...(adapterRecordsBudgeted.total !== undefined ? { total: adapterRecordsBudgeted.total } : {}),
    ...(adapterRecordsBudgeted.returned !== undefined ? { returned: adapterRecordsBudgeted.returned } : {}),
    ...(adapterRecordsBudgeted.truncated !== undefined ? { truncated: adapterRecordsBudgeted.truncated } : {}),
    ...(adapterNextCursorOut !== undefined ? { nextCursor: adapterNextCursorOut } : {}),
    ...((art ?? hubRawJsonArt)?.contentSha256 ? { contentSha256: (art ?? hubRawJsonArt)!.contentSha256 } : {}),
    ...((art ?? hubRawJsonArt)?.blobSha256 ? { artifactId: (art ?? hubRawJsonArt)!.blobSha256 } : {}),
    ...(markdownArtifactId ? { markdownArtifactId } : {}),
    ...(stringFormats.has('markdown') ? { markdown } : {}),
    ...(stringFormats.has('text') ? { text: textOut } : {}),
    ...(safeSummaryOut !== undefined ? { summary: safeSummaryOut } : {}),
    ...(safeProductOut ? { product: safeProductOut } : {}),
    ...(safeAttributesOut ? { attributes: safeAttributesOut } : {}),
    ...(rawBase64Out ? { rawBase64: rawBase64Out } : {}),
    ...(pdfPagesArray ? { pages: pdfPagesArray } : {}),
    ...(actionOutputsObj && Object.keys(actionOutputsObj).length > 0 ? { actions: actionOutputsObj } : {}),
    ...(jsonTextOut ?? {}),
    ...(focused.queryFiltered
      ? { queryFiltered: true, chunks: redactPii ? redactPiiDeep(focused.chunks) : focused.chunks }
      : jsonRecordsFormatted && !jsonTextOut
        ? {
            chunks: redactPii ? redactPiiDeep(jsonRecordsFormatted.chunks) : jsonRecordsFormatted.chunks,
            recordCount: jsonRecordsFormatted.matchedRecords,
            totalRecords: jsonRecordsFormatted.totalRecords,
          }
        : {}),
    ...(shaped.truncated || (textOutBudgetCut && stringFormats.has('text'))
      ? (() => {
          // One coordinate system: sanitized-output chars (what `read_artifact` serves for `markdownArtifactId`).
          // Raw input length (e.g. a 2-4 MiB origin-markdown body) is only reported as `sourceChars`.
          const effTotal = shaped.totalChars ?? markdown.length;
          const effNext = shaped.nextOffset ?? markdown.length;
          return {
            truncated: true,
            totalChars: effTotal,
            nextOffset: effNext,
            remainingChars: shaped.remainingChars ?? Math.max(0, effTotal - effNext),
            ...(shaped.sourceTruncated ? { sourceTruncated: true, sourceChars: shaped.sourceChars } : {}),
          };
        })()
      : adapterRecordsBudgeted.truncated === true
        ? { truncated: true }
        : {}),
    ...(stringFormats.has('rawHtml') || stringFormats.has('html') ? { rawHtml: page.rawBodyStr, html: page.rawBodyStr } : {}),
    ...(stringFormats.has('links') ? { links: resolvedLinks } : {}),
    ...(stringFormats.has('images') ? { images: resolvedImages } : {}),
    ...(stringFormats.has('branding')
      ? {
          branding: (() => {
            const base = {
              ...(page.extracted?.branding ?? {}),
              ...(page.item.branding && typeof page.item.branding === 'object' ? (page.item.branding as Record<string, unknown>) : {}),
            };
            if (Array.isArray(base.fonts)) {
              const cleanFonts = base.fonts
                .filter((f): f is string => typeof f === 'string')
                .map((f) => f.trim().replace(/^["']|["']$/g, ''))
                .filter(
                  (f) =>
                    f &&
                    !/^var\s*\(/i.test(f) &&
                    !/^(sans-serif|serif|monospace|cursive|fantasy|inherit|initial|unset|revert|system-ui|ui-sans-serif|ui-serif|ui-monospace|-apple-system|blinkmacsystemfont)$/i.test(
                      f,
                    ),
                );
              if (cleanFonts.length > 0) base.fonts = [...new Set(cleanFonts)];
              else delete base.fonts;
            }
            return base;
          })(),
        }
      : {}),
    ...(safeStructuredJsonOut ? { json: safeStructuredJsonOut } : {}),
    ...(jsonExtractionModeOut ? { jsonExtractionMode: jsonExtractionModeOut } : {}),
    ...(typeof page.item.screenshotBase64 === 'string' && page.item.screenshotBase64
      ? {
          screenshotBase64: page.item.screenshotBase64,
          screenshot: `data:image/png;base64,${page.item.screenshotBase64}`,
          ...(screenshotArtifactMeta ?? {}),
        }
      : {}),
    ...(pdfEngineOut ? { pdfEngine: pdfEngineOut } : {}),
    ...(ocrReportOut ? { ocr: ocrReportOut } : {}),
    ...(computedChanges
      ? {
          changes: computedChanges,
          ...(changeTrackingSpec
            ? {
                changeTracking: {
                  changeStatus: computedChanges.status,
                  ...(changeTrackingSpec.tag ? { tag: changeTrackingSpec.tag } : {}),
                  ...(computedChanges.diffPreview ? { diff: { text: computedChanges.diffPreview } } : {}),
                },
              }
            : {}),
        }
      : {}),
    ...(llmsPayload ? { llms: llmsPayload, ...(stringFormats.has('llmsTxt') ? { llmsTxt: llmsPayload } : {}) } : {}),
    metadata: {
      ...(resolvedTitle ? { title: resolvedTitle } : {}),
      ...(resolvedDescription ? { description: resolvedDescription } : {}),
      ...(resolvedAuthor ? { author: resolvedAuthor } : {}),
      ...(resolvedPublishedTime ? { publishedTime: resolvedPublishedTime } : {}),
      ...(resolvedModifiedTime ? { modifiedTime: resolvedModifiedTime } : {}),
      ...(resolvedSiteName ? { siteName: resolvedSiteName } : {}),
      ...(resolvedWordCount !== undefined ? { wordCount: resolvedWordCount } : {}),
      ...(page.extracted?.language ? { language: page.extracted.language } : {}),
      ...(resolvedFavicon ? { favicon: resolvedFavicon } : {}),
      ...((safeCanonicalUrl ?? page.extracted?.canonicalUrl) ? { canonicalUrl: safeCanonicalUrl ?? page.extracted?.canonicalUrl } : {}),
      ...(crossOriginCanonical ? { crossOriginCanonical: true } : {}),
      ...(alternateMarkdownUrl ? { alternateMarkdownUrl } : {}),
      ...(contentSourceOut ? { contentSource: contentSourceOut } : {}),
      ...(resolvedContentType ? { contentType: resolvedContentType } : {}),
      ...(resolvedRendered || typeof page.item.blockedTrackers === 'number'
        ? { blockedTrackers: typeof page.item.blockedTrackers === 'number' ? page.item.blockedTrackers : 0 }
        : {}),
    },
  };

  if ((resolvedRendered || typeof page.item.blockedTrackers === 'number') && activeTracer) {
    setActiveSpanAttribute(
      'browser.blocked_trackers',
      typeof page.item.blockedTrackers === 'number' && Number.isFinite(page.item.blockedTrackers)
        ? Math.max(0, Math.floor(page.item.blockedTrackers))
        : 0,
      activeTracer,
    );
  }

  return { status: 200, via: viaOut, body: out };
  } catch (wasmErr) {
    if (isWasmInputBudgetExceededError(wasmErr)) {
      const fallbackRaw = page.rawBodyStr;
      page.rawBodyStr = '';
      return buildOverBudgetEdgeResponse(request, plan, fallbackRaw, page.item, page.fetchResUsed.via);
    }
    throw wasmErr;
  } finally {
    isolateLease.release();
  }
}

export async function executeScrapeCall(params: ScrapeCallParams): Promise<ScrapeReply> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const runScrape = () => scrapeSteps(params, activeTracer);
  const rawScrapeResult = await (activeTracer ? activeTracer.run(runScrape) : runScrape());
  const activePackSeq = getActiveAdapterPackSeq(params.env as unknown as PackEnvFlags);
  setActiveSpanAttribute('edgefetch.pack_seq', activePackSeq, activeTracer ?? undefined);
  const recordsBudget = resolveScrapeMaxChars(params.payload);
  let budgetedBody = rawScrapeResult.body;
  if (recordsBudget !== undefined) {
    if (Array.isArray(budgetedBody.records) || Array.isArray(budgetedBody.jobs)) {
      budgetedBody = capInlineRecordsToBudget(budgetedBody, recordsBudget);
    }
    if (Array.isArray(budgetedBody.chunks)) budgetedBody = capInlineChunksToBudget(budgetedBody, recordsBudget);
  }
  const budgetedResult = budgetedBody === rawScrapeResult.body ? rawScrapeResult : { ...rawScrapeResult, body: budgetedBody };
  const resolvedPackSeq =
    typeof budgetedResult.body.packSeq === 'number' ? budgetedResult.body.packSeq : activePackSeq;
  const mergedTrace =
    resolvedPackSeq > 0 ? appendAdapterPackTrace(budgetedResult.body.trace, resolvedPackSeq) : budgetedResult.body.trace;
  const scrapeBody: Record<string, unknown> = {
    packSeq: resolvedPackSeq,
    ...budgetedResult.body,
    ...(Array.isArray(mergedTrace) && mergedTrace.length > 0 ? { trace: mergedTrace } : {}),
  };
  const scrapeResult = {
    ...budgetedResult,
    body: scrapeBody,
  };
  if (
    scrapeResult.body.visibility !== 'private' &&
    isPrivateRequestPayload(params.payload, params.userId ?? 'owner')
  ) {
    return { ...scrapeResult, body: { ...scrapeResult.body, visibility: 'private' as const } };
  }
  return scrapeResult;
}
