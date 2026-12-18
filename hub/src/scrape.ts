/**
 * Entry point of the scrape pipeline (`POST /v1/scrape` and MCP `scrape`). `executeScrapeCall` lists the steps in order;
 * each step lives in `./scrape/`. Everything other modules use from the pipeline is re-exported here.
 */

import { getActiveRequestTracer, setActiveSpanAttribute, type RequestTracer } from './otel';
import { appendAdapterPackTrace, getActiveAdapterPackSeq, type PackEnvFlags } from './pack-verify';
import { isPrivateRequestPayload } from './storage';
import { isWasmInputBudgetExceededError } from './wasm-bridge';
import { creditSourceUrl, findAlternateMarkdown } from './scrape/alternate-markdown';
import { replyFromJobBoard } from './scrape/ats';
import { distillCapturedJson, renderThinPage } from './scrape/browser-retry';
import { loadPreviousMarkdown } from './scrape/cache';
import { replyFromCache, replyFromNotModified } from './scrape/cached-reply';
import { readShopPage } from './scrape/commerce';
import { replyFromKnownCompanionMd } from './scrape/companion-md';
import { buildFetchPlan, type FetchPlan } from './scrape/fetch-plan';
import { replyFromGitHubBlob, replyFromGitHubCommit } from './scrape/github';
import {
  buildOverBudgetEdgeResponse,
  leaseIsolateMemory,
  offloadOverBudgetPage,
  readNodeOffloadRules,
  replyIfStillOverBudget,
  replyWhileIsolateBusy,
} from './scrape/over-budget';
import { describePage } from './scrape/page-description';
import { startPageDocuments } from './scrape/page-documents';
import { extractPage, formatStructuredText } from './scrape/page-extract';
import {
  buildDispatchFailureReply,
  buildOkPageChallengeReply,
  buildPageFailureReply,
  classifyOkPageChallenge,
} from './scrape/page-failure';
import { detectOriginMarkdown, fetchPage, noteRenderer, readPageBody, type FetchedPage } from './scrape/page-fetch';
import {
  assembleMarkdown,
  ocrScannedPdf,
  rescueFromMetaDescription,
  rescueWithSpaRenderer,
  sanitizeMarkdown,
  shapeForReply,
  splitPdfPages,
  startPageOutput,
} from './scrape/page-output';
import { replyIfUnsupportedBinary, replyWithLargeText, replyWithRawBytes } from './scrape/page-reply-early';
import {
  fetchCmsSource,
  fetchRecallSource,
  readJobPosting,
  readSchemaOrg,
  readSsrState,
  resolveCanonicalUrl,
} from './scrape/page-sources';
import { cachePage, indexPublicPage, storePage, storeScreenshot } from './scrape/page-store';
import { replyFromForcedOcr } from './scrape/pdf';
import { capInlineChunksToBudget, capInlineRecordsToBudget, resolveScrapeMaxChars } from './scrape/records';
import { attachJsonBody, buildScrapeReply, replyIfAdapterSourceFailed } from './scrape/reply-body';
import { buildReplyFields } from './scrape/reply-fields';
import { parseScrapeRequest, type ScrapeRequest } from './scrape/request';
import {
  extractStructuredFields,
  replyIfPromptInjection,
  startStructuredOutput,
  summarizeAndExtractJson,
} from './scrape/structured-output';
import { replyFromRegistryTwin } from './scrape/twin';
import type { AdapterAttempts, ScrapeCallParams, ScrapeReply } from './scrape/types';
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
export { executeInteractCall } from './scrape/interact';
export { type InteractRequestPayload } from './scrape/interact-request';

/** Runs one scrape. When no node answers the whole request, it goes through `scrapePage` and `finishReply`. */
export async function executeScrapeCall(params: ScrapeCallParams): Promise<ScrapeReply> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const onNode = await params.executeHubFetch.askNode?.({
    path: '/v1/scrape', payload: params.payload, userId: params.userId, selfHost: params.selfHost, env: params.env,
    keys: { apiKeys: params.apiKeyVaultStore, mcp: params.mcpVaultStore },
  });
  if (onNode) return onNode;
  const runScrape = () => scrapePage(params, activeTracer);
  const reply = await (activeTracer ? activeTracer.run(runScrape) : runScrape());
  return finishReply(params, activeTracer, reply);
}

/** Answers from a cache or a site API when one applies, else fetches the page and reads it. */
async function scrapePage(callParams: ScrapeCallParams, tracer: RequestTracer | null): Promise<ScrapeReply> {
  const parsed = await parseScrapeRequest(callParams, tracer);
  if (parsed.reply) return parsed.reply;
  const { request } = parsed;
  const { source, executeHubFetch, target, site } = request;

  const prevMarkdownForChanges = await loadPreviousMarkdown(request);

  const cachedReply = await replyFromCache(request);
  if (cachedReply) return cachedReply;

  const ocrReply = await replyFromForcedOcr(request, prevMarkdownForChanges);
  if (ocrReply) return ocrReply;

  const planned = await buildFetchPlan(request);
  if (planned.reply) return planned.reply;
  const { plan } = planned;
  const { retentionMode, collectionId, fetchCall } = plan;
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
  if (!isolateLease) return await replyWhileIsolateBusy(request, plan, page, offload);

  try {
    return await readFetchedPage(request, plan, adapters, page, prevMarkdownForChanges);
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

/** Extracts the fetched page, improves it from better sources, stores it and builds the reply. */
async function readFetchedPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  page: FetchedPage,
  prevMarkdownForChanges: string | null,
): Promise<ScrapeReply> {
  noteRenderer(plan, page);
  detectOriginMarkdown(page);

  const okWafMatch = classifyOkPageChallenge(page);
  if (okWafMatch) return await buildOkPageChallengeReply(request, page, okWafMatch);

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
  creditSourceUrl(docs);

  const output = startPageOutput(page);
  assembleMarkdown(request, page, docs, textFormats, output);
  await ocrScannedPdf(request, page, output);
  sanitizeMarkdown(request, page, output);
  rescueFromMetaDescription(request, page, docs, output);
  await rescueWithSpaRenderer(request, plan, adapters, page, docs, output);
  shapeForReply(request, plan, page, docs, textFormats, output);

  const about = await describePage(request, plan, page, docs, textFormats, output);
  const structured = startStructuredOutput();
  extractStructuredFields(request, page, docs, textFormats, output, about, structured);

  const injectionReply = await replyIfPromptInjection(request, page, docs, output, about, structured);
  if (injectionReply) return injectionReply;

  splitPdfPages(request, page, output);
  await summarizeAndExtractJson(request, plan, page, docs, output, about, structured);

  const stored = await storePage(request, plan, page, docs, textFormats, output, about);
  const fields = buildReplyFields(request, plan, page, docs, output, structured, prevMarkdownForChanges);
  await cachePage(request, plan, page, docs, output, about, stored, fields);
  await indexPublicPage(request, plan, docs, output, about, stored);
  await storeScreenshot(request, page, stored);
  await attachJsonBody(request, plan, page, textFormats, output, stored);

  const adapterFailureReply = replyIfAdapterSourceFailed(request, adapters, page, output, fields);
  if (adapterFailureReply) return adapterFailureReply;

  return buildScrapeReply(request, page, docs, textFormats, output, about, structured, stored, fields);
}

/** Caps inline records and chunks to the budget, adds the adapter pack version and marks private scrapes. */
function finishReply(params: ScrapeCallParams, activeTracer: RequestTracer | null, rawScrapeResult: ScrapeReply): ScrapeReply {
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
