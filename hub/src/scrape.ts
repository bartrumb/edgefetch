/**
 * Entry point of the scrape pipeline (`POST /v1/scrape` and MCP `scrape`). `executeScrapeCall` lists the steps in order;
 * each step lives in `./scrape/`. Everything other modules use from the pipeline is re-exported here.
 */

import { missingSchemaHeaderMarkdown } from './extractors/schema-org';
import { detectSiteFrameworkLinear, type BrowserFrameworkGlobals } from './framework-detect';
import { sha256HexBytes, sha256HexString } from './ingest';
import {
  analyzeUrlRedirect,
  extractJobPostingJsonLd,
  filterJsonRecordsRaw,
  formatJobPostingHeaderMarkdown,
  isThinScriptedPage,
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
import { resolveValidatedFinalUrl } from './overflow';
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
import { selectRawBodyForContentState } from './twin-transport';
import { classifyContentState, hasExternalOrWidgetIframeLinear, type ContentState } from './waf';
import { isWasmInputBudgetExceededError, MAX_WASM_INPUT_BYTES } from './wasm-bridge';
import { parseWikipediaArticleUrl } from './wikipedia';
import { creditSourceUrl, findAlternateMarkdown } from './scrape/alternate-markdown';
import { replyFromJobBoard } from './scrape/ats';
import { distillCapturedJson, renderThinPage } from './scrape/browser-retry';
import {
  deleteOptionsScrapeCacheIfNoCache,
  loadPreviousMarkdown,
  writeOptionsScrapeCache,
  writePrivateCachedScrape,
} from './scrape/cache';
import { replyFromCache, replyFromNotModified } from './scrape/cached-reply';
import { readShopPage } from './scrape/commerce';
import { replyFromKnownCompanionMd } from './scrape/companion-md';
import { buildFetchPlan } from './scrape/fetch-plan';
import { replyFromGitHubBlob, replyFromGitHubCommit } from './scrape/github';
import {
  defaultFaviconForUrl,
  extractHtmlDocument,
  extractStructuredJsonFromPageWithDiagnostics,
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
import { startPageDocuments } from './scrape/page-documents';
import { extractPage, formatStructuredText } from './scrape/page-extract';
import {
  buildDispatchFailureReply,
  buildOkPageChallengeReply,
  buildPageFailureReply,
  classifyOkPageChallenge,
} from './scrape/page-failure';
import {
  detectOriginMarkdown,
  fetchPage,
  getItemTrace,
  noteRenderer,
  readItemHeaders,
  readPageBody,
} from './scrape/page-fetch';
import { replyIfUnsupportedBinary, replyWithLargeText, replyWithRawBytes } from './scrape/page-reply-early';
import {
  fetchCmsSource,
  fetchRecallSource,
  readJobPosting,
  readSchemaOrg,
  readSsrState,
  resolveCanonicalUrl,
} from './scrape/page-sources';
import { replyFromForcedOcr, runPdfOcrFallback, type PdfOcrContainerReply } from './scrape/pdf';
import {
  applyRecordsMaxCharsBudget,
  backfillProductFromRecord,
  capInlineChunksToBudget,
  capInlineRecordsToBudget,
  redactPiiDeep,
  resolveScrapeMaxChars,
  sanitizeRecordUrlsDeep,
} from './scrape/records';
import { parseScrapeRequest } from './scrape/request';
import { capActionScreenshots, storeScreenshotArtifactIfEnabled } from './scrape/screenshots';
import {
  boundToSanitizerBudget,
  countTextWords,
  decodeBase64ToBytes,
  decodeHtmlEntities,
  redactPiiText,
  redactPiiTextReportingCut,
  sanitizeScrapedMetadataField,
  sanitizeScrapedTextOut,
  sanitizeScrapedTimestampField,
} from './scrape/text';
import { extractPdfTitle } from './scrape/text-formats';
import { replyFromRegistryTwin } from './scrape/twin';
import type { AdapterAttempts, ExtractedDocument, ScrapeCallParams, ScrapedImage, ScrapeReply } from './scrape/types';
import { resolveWorkdayStub } from './scrape/workday-stub';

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
    spaFallbackMode,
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
    jsonFilterStr,
    retentionMode,
    collectionId,
    scopedUserCollectionId,
    rawBase64Explicit,
    effectiveRenderMode,
    fetchCall,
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
  noteRenderer(plan, page);

  detectOriginMarkdown(page);

  const okWafMatch = classifyOkPageChallenge(page);
  if (okWafMatch) {
    return await buildOkPageChallengeReply(request, page, okWafMatch);
  }

  const workdayReply = await resolveWorkdayStub(request, plan, page);
  if (workdayReply) return workdayReply;

  const rawBytesReply = await replyWithRawBytes(request, plan, page);
  if (rawBytesReply) return rawBytesReply;

  const binaryReply = await replyIfUnsupportedBinary(request, plan, page);
  if (binaryReply) return binaryReply;
  extractPage(request, page);

  const docs = startPageDocuments(page);

  await readShopPage(request, plan, page, docs);

  const detectOnlyReply = await readSchemaOrg(request, plan, page, docs);
  if (detectOnlyReply) return detectOnlyReply;

  await fetchCmsSource(request, plan, page, docs);

  await fetchRecallSource(request, plan, page, docs);

  readSsrState(request, plan, page, docs);

  resolveCanonicalUrl(page, docs);

  readJobPosting(request, plan, page, docs);

  await renderThinPage(request, plan, adapters, page, docs);

  distillCapturedJson(request, page, docs);

  await findAlternateMarkdown(request, plan, page, docs);

  const textFormats = formatStructuredText(request, plan, page, docs);
  const {
    structuredTextFormatted,
    feedFormatted,
    vcardFormatted,
    icsFormatted,
    jsonRecordsFormatted,
    jsonFormatted,
    csvFormatted,
    patchFormatted,
    sourceCodeFormatted,
  } = textFormats;

  creditSourceUrl(docs);

  // Surface the key facts (pay, workplace, location) of a schema.org `JobPosting` at the top.
  const htmlJobPosting: StructuredJobPosting | null =
    !docs.isAuthoritativeAdapter && !hasCustomContentScoping && page.isHtmlBody
      ? extractJobPostingJsonLd(page.rawBodyStr, page.finalUrl, page.extracted?.markdown ?? '')
      : null;

  let markdown = page.isOriginMarkdown
    ? page.originMarkdownBody
    : docs.alternateMarkdownBody ||
      docs.customShopifyDoc?.markdown ||
      docs.cmsTwinDoc?.markdown ||
      docs.cpscRecallDoc?.doc.markdown ||
      docs.ssrHydrated?.markdown ||
      (docs.hydratedFromUniversalSchema ? docs.universalSchemaDoc?.markdown : undefined) ||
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
  if (docs.cdpJsonDistilled?.markdown && countTextWords(markdown) < 80 && !docs.alternateMarkdownBody && !docs.customShopifyDoc) {
    markdown = [markdown.trim(), docs.cdpJsonDistilled.markdown].filter(Boolean).join('\n\n');
  } else if (
    docs.universalSchemaDoc?.headerMarkdown &&
    !docs.hydratedFromUniversalSchema &&
    !htmlJobPosting &&
    page.isHtmlBody &&
    !docs.alternateMarkdownBody &&
    !docs.customShopifyDoc &&
    !docs.cmsTwinDoc &&
    // A Go `schema-*` adapter already rendered these JSON-LD fields as its own card; prepending the universal header
    // again would duplicate Category / Operating System bullets.
    !page.extracted?.extractorId?.startsWith('schema-') &&
    // Page text that the core added below a short adapter card does not make the card itself any longer.
    countTextWords(markdown.split('\n\n## Page Text\n', 1)[0]!) < 60
  ) {
    const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(markdown.trim());
    const schemaHeader = missingSchemaHeaderMarkdown(docs.universalSchemaDoc.headerMarkdown, markdown);
    markdown = topHeadingMatch
      ? [topHeadingMatch[1], schemaHeader, topHeadingMatch[2]].filter(Boolean).join('\n\n')
      : [docs.universalSchemaDoc.title ? `# ${docs.universalSchemaDoc.title}` : '', schemaHeader, markdown.trim()]
          .filter(Boolean)
          .join('\n\n');
  }
  if (htmlJobPosting && page.isHtmlBody && !docs.alternateMarkdownBody && !docs.customShopifyDoc) {
    const jpHeader = formatJobPostingHeaderMarkdown(htmlJobPosting, markdown);
    if (jpHeader && !/\*\*Compensation\*\*:/.test(markdown.slice(0, 400))) {
      const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(markdown.trim());
      markdown = topHeadingMatch
        ? `${topHeadingMatch[1]}\n\n${jpHeader}\n\n${topHeadingMatch[2]}`
        : `# ${htmlJobPosting.title}\n\n${jpHeader}\n\n${markdown}`;
    }
  }
  let textOut = page.isOriginMarkdown
    ? page.originMarkdownBody
    : docs.alternateMarkdownBody ||
      docs.customShopifyDoc?.markdown ||
      docs.cmsTwinDoc?.markdown ||
      docs.cpscRecallDoc?.doc.markdown ||
      docs.ssrHydrated?.markdown ||
      (docs.hydratedFromUniversalSchema ? docs.universalSchemaDoc?.markdown : undefined) ||
      (docs.cdpJsonDistilled?.markdown && countTextWords(page.extracted?.text ?? '') < 80 ? markdown : undefined) ||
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
  let contentSourceOut: 'origin-markdown' | 'meta-description' | 'ssr-hydration' | undefined = page.isOriginMarkdown
    ? 'origin-markdown'
    : docs.ssrHydrated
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
    preserveOriginMarkdown: page.isOriginMarkdown,
  });
  if (page.isOriginMarkdown && fullShaped.frontmatterTitle && fullShaped.markdown && !/^#[ \t]+\S/m.test(fullShaped.markdown)) {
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
    !docs.isAuthoritativeAdapter &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !docs.ssrHydrated &&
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
    !docs.isAuthoritativeAdapter && page.isHtmlBody && !docs.customShopifyDoc && countTextWords(rawCleanMarkdown) < 50 && hasExternalOrWidgetIframeLinear(page.rawBodyStr).found;
  if (
    !docs.isAuthoritativeAdapter &&
    registryTwin?.id !== 'walmart' &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !docs.ssrHydrated &&
    !docs.ytWatchStaticMeta &&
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
    docs.customShopifyDoc?.records ??
    page.extracted?.records ??
    (docs.cmsTwinDoc?.records && docs.cmsTwinDoc.records.length > 0 ? docs.cmsTwinDoc.records : undefined) ??
    (docs.ssrHydrated?.records && docs.ssrHydrated.records.length > 0 ? docs.ssrHydrated.records : undefined) ??
    (docs.cdpJsonDistilled?.records && docs.cdpJsonDistilled.records.length > 0 ? docs.cdpJsonDistilled.records : undefined) ??
    (docs.universalSchemaDoc?.records && docs.universalSchemaDoc.records.length > 0 ? docs.universalSchemaDoc.records : undefined);
  const effectiveOutMaxCharsRaw =
    maxChars ?? (page.originMdCapTruncated && rawCleanMarkdown.length > MAX_HTML_SCAN_CHARS ? MAX_HTML_SCAN_CHARS : undefined);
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
        preserveOriginMarkdown: page.isOriginMarkdown,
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
  if (stringFormats.has('text') && !page.isOriginMarkdown && !docs.hydratedFromJobPostingJsonLd) {
    const boundedText = boundToSanitizerBudget(textOut);
    textOut = boundedText.text;
    textOutBudgetCut = textOutBudgetCut || boundedText.cut;
  }
  textOut = !stringFormats.has('text')
    ? markdown
    : sanitizeScrapedTextOut(page.isOriginMarkdown || docs.hydratedFromJobPostingJsonLd ? markdown : textOut);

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
      if (rawLlmsObj.usedCompanionMd === true && !docs.goCompanionMd) {
        llmsPayload = {
          ...rawLlmsObj,
          usedCompanionMd: Boolean(
            docs.alternateMarkdownBody &&
              typeof rawLlmsObj.companionMdUrl === 'string' &&
              docs.alternateMarkdownUrl === rawLlmsObj.companionMdUrl,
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
    page.isHtmlBody && (docs.cmsTwinDoc || docs.cpscRecallDoc || docs.ssrHydrated || docs.hydratedFromUniversalSchema) && stringFormats.has('links')
      ? [...extractMarkdownLinksAndImages(rawCleanMarkdown, page.finalUrl, false).links, ...(docs.cpscRecallDoc?.doc.links ?? [])]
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
    docs.customShopifyDoc?.title ||
    docs.cmsTwinDoc?.title ||
    docs.cpscRecallDoc?.doc.title ||
    docs.ssrHydrated?.title ||
    page.extracted?.title ||
    docs.universalSchemaDoc?.title ||
    structuredTextFormatted?.title ||
    fullShaped.frontmatterTitle ||
    mdAssets?.title ||
    (typeof page.item.title === 'string' && page.item.title ? decodeHtmlEntities(page.item.title) : undefined) ||
    (typeof (llmsPayload as { matchedEntry?: { title?: string } } | undefined)?.matchedEntry?.title === 'string'
      ? decodeHtmlEntities((llmsPayload as { matchedEntry: { title: string } }).matchedEntry.title)
      : undefined) ||
    (page.isPdfResponse ? extractPdfTitle(rawCleanMarkdown, page.finalUrl) : undefined);
  const rawResolvedDescription =
    docs.customShopifyDoc?.description ||
    docs.cmsTwinDoc?.description ||
    docs.cpscRecallDoc?.doc.description ||
    docs.ssrHydrated?.description ||
    page.extracted?.description ||
    docs.universalSchemaDoc?.description ||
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
    isOriginMarkdown: page.isOriginMarkdown,
    isAuthoritativeAdapter: docs.isAuthoritativeAdapter,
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
    (docs.cmsTwinDoc?.records && docs.cmsTwinDoc.records.length > 0 ? docs.cmsTwinDoc.records : undefined) ??
    (docs.ssrHydrated?.records && docs.ssrHydrated.records.length > 0 ? docs.ssrHydrated.records : undefined) ??
    (docs.cdpJsonDistilled?.records && docs.cdpJsonDistilled.records.length > 0 ? docs.cdpJsonDistilled.records : undefined) ??
    (docs.universalSchemaDoc?.records && docs.universalSchemaDoc.records.length > 0 ? docs.universalSchemaDoc.records : undefined);
  const universalStructuredOut =
    docs.cmsTwinDoc?.structured ??
    docs.ssrHydrated?.structured ??
    docs.cdpJsonDistilled?.structured ??
    docs.universalSchemaDoc?.structured;

  // Same precedence as the response's `records` output below: custom-domain Shopify / adapter records first, so
  // `product` and `json` schema fields such as `sku` can be filled from them.
  const recordsForJson = [docs.customShopifyDoc?.records, page.extracted?.records, nonEmptyUniversalRecords].find(
    (r): r is NonNullable<typeof r> => Array.isArray(r) && r.length > 0,
  );
  const recordsFromLiveTwin =
    recordsForJson !== undefined &&
    ((docs.customCommerceLiveTwin && recordsForJson === docs.customShopifyDoc?.records) ||
      (Boolean(docs.cmsTwinDoc?.records?.length) && recordsForJson === docs.cmsTwinDoc?.records));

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
    const serializedCommerceRecords = docs.customShopifyDoc?.records ? JSON.stringify(docs.customShopifyDoc.records) : '';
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
      docs.rawJsonLdStringsForPiCheck,
      docs.rawSchemaOrgPiStrings,
      docs.cmsTwinDoc?.rawDecodedStringsForPiCheck,
      docs.ssrHydrated?.rawDecodedStringsForPiCheck,
      docs.cdpJsonDistilled?.rawDecodedStringsForPiCheck,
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
      ...(page.isHtmlBody || page.isOriginMarkdown ? { rawHtml: page.rawBodyStr } : {}),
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
  const rawBase64Out = page.precomputedRawBase64 ?? (wantRawBase64Out ? encodeBodyToRawBase64(page.item) : undefined);

  let jsonExtractionModeOut: 'heuristic' | 'llm' | undefined;
  const scrapeWarnings: string[] = [...(page.extracted?.warnings ?? []), ...page.nodeOffloadWarnings];
  if (wantRawBase64Out && rawBase64Out === undefined && (page.item.bodyBase64Omitted === true || page.item.bodyOmitted === true)) {
    scrapeWarnings.push(
      'rawBase64 was requested but the body was too large to return inline (batch body budget); fetch the stored artifact instead.',
    );
  }
  if (docs.autoBrowserUnavailable && page.renderedViaOut === undefined && countTextWords(rawCleanMarkdown) < 50) {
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
      docs.alternateMarkdownBody ||
        ocrReportOut ||
        structuredTextFormatted ||
        contentSourceOut ||
        htmlJobPosting ||
        docs.customShopifyDoc ||
        docs.cmsTwinDoc ||
        docs.cpscRecallDoc ||
        docs.hydratedFromUniversalSchema ||
        docs.universalSchemaDoc?.headerMarkdown ||
        docs.cdpJsonDistilled?.markdown,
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
  const finalHeadersForDetect = readItemHeaders(page);
  const detectedStack = !page.isPdfResponse
    ? detectSiteFrameworkLinear({
        url: page.finalUrl,
        body: page.isOriginMarkdown || page.isHtmlBody ? page.rawBodyStr : '',
        ...(page.isOriginMarkdown ? { contentSource: 'origin-markdown' as const } : page.isHtmlBody ? { contentSource: 'html' as const } : {}),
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
    docs.customCommerceId ??
    docs.cmsTwinDoc?.extractorId ??
    docs.cpscRecallDoc?.extractorId ??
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
    docs.customShopifyDoc?.records ??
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
  const rawAdapterPagination = docs.customShopifyDoc?.pagination ?? page.extracted?.pagination;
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
    docs.customShopifyDoc?.total ??
    page.extracted?.total ??
    docs.cmsTwinDoc?.total ??
    docs.ssrHydrated?.total ??
    docs.cdpJsonDistilled?.total ??
    docs.universalSchemaDoc?.total;
  const adapterReturnedOut =
    docs.customShopifyDoc?.returned ??
    page.extracted?.returned ??
    docs.cmsTwinDoc?.returned ??
    docs.ssrHydrated?.returned ??
    docs.cdpJsonDistilled?.returned ??
    docs.universalSchemaDoc?.returned;
  const adapterTruncatedOut =
    docs.customShopifyDoc?.truncated ??
    page.extracted?.truncated ??
    docs.cmsTwinDoc?.truncated ??
    docs.ssrHydrated?.truncated ??
    docs.cdpJsonDistilled?.truncated;
  const adapterNextCursorOut =
    docs.customShopifyDoc?.nextCursor ??
    page.extracted?.nextCursor ??
    docs.cmsTwinDoc?.nextCursor ??
    docs.ssrHydrated?.nextCursor ??
    docs.cdpJsonDistilled?.nextCursor;
  const adapterRecordsBudgeted = applyRecordsMaxCharsBudget(
    adapterRecordsOut,
    maxChars,
    stringFormats.has('markdown') ? markdown.length : 0,
    adapterTotalOut,
    adapterReturnedOut,
    adapterTruncatedOut,
    stringFormats.has('records'),
  );
  const rawResolvedAuthor = docs.customShopifyDoc?.author ?? page.extracted?.author ?? docs.universalSchemaDoc?.author;
  const resolvedAuthor = sanitizeScrapedMetadataField(
    rawResolvedAuthor ? (redactPii ? redactPiiText(rawResolvedAuthor) : rawResolvedAuthor) : undefined,
    256,
  );
  const resolvedPublishedTime = sanitizeScrapedTimestampField(
    docs.customShopifyDoc?.publishedTime ??
      docs.cmsTwinDoc?.publishedTime ??
      docs.cpscRecallDoc?.doc.publishedTime ??
      page.extracted?.publishedTime ??
      htmlJobPosting?.datePosted ??
      docs.universalSchemaDoc?.publishedTime,
    128,
  );
  const resolvedModifiedTime = sanitizeScrapedTimestampField(
    docs.cmsTwinDoc?.modifiedTime ?? page.extracted?.modifiedTime ?? docs.universalSchemaDoc?.modifiedTime,
    128,
  );
  const rawResolvedSiteName = page.extracted?.siteName ?? htmlJobPosting?.hiringOrganization ?? docs.universalSchemaDoc?.siteName;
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
        canonicalUrl: docs.safeCanonicalUrl ?? page.extracted?.canonicalUrl ?? page.finalUrl,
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
      Boolean(docs.customShopifyDoc || docs.cmsTwinDoc || docs.cpscRecallDoc || docs.hydratedFromUniversalSchema || docs.alternateMarkdownBody))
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
    ...(docs.safeCanonicalUrl && docs.safeCanonicalUrl !== page.finalUrl ? { canonicalUrl: docs.safeCanonicalUrl } : {}),
    ...(docs.crossOriginCanonical ? { crossOriginCanonical: true } : {}),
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
      ...((docs.safeCanonicalUrl ?? page.extracted?.canonicalUrl) ? { canonicalUrl: docs.safeCanonicalUrl ?? page.extracted?.canonicalUrl } : {}),
      ...(docs.crossOriginCanonical ? { crossOriginCanonical: true } : {}),
      ...(docs.alternateMarkdownUrl ? { alternateMarkdownUrl: docs.alternateMarkdownUrl } : {}),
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
