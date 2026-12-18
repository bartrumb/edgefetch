/** The fields of a successful reply, cleaned for the caller. */

import type { PaginationInfo } from '../extractors/registry';
import { detectSiteFrameworkLinear, type BrowserFrameworkGlobals } from '../framework-detect';
import { analyzeUrlRedirect, type StructuredJobPosting } from '../jobs';
import { computeMarkdownChanges } from '../map-crawl';
import { setActiveSpanAttribute } from '../otel';
import { extractListRecords } from '../scrape-advanced';
import { parseWikipediaArticleUrl } from '../wikipedia';
import type { FetchPlan } from './fetch-plan';
import { defaultFaviconForUrl } from './html-document';
import type { PageDocuments } from './page-documents';
import { readItemHeaders, type FetchedPage } from './page-fetch';
import type { PageOutput } from './page-output';
import { applyRecordsMaxCharsBudget, redactPiiDeep, sanitizeRecordUrlsDeep } from './records';
import type { ScrapeRequest } from './request';
import { capActionScreenshots } from './screenshots';
import type { StructuredOutput } from './structured-output';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTimestampField } from './text';

interface ChangesAndActions {
  redirectAnalysis: ReturnType<typeof analyzeUrlRedirect>;
  actionOutputsObj: { pdfs?: string[] | undefined; javascriptReturns?: any[] | undefined; scrapes?: unknown[] | undefined; screenshots?: string[] | undefined } | undefined;
  computedChanges: { status: "new" | "same" | "changed"; addedCount: number; removedCount: number; diffPreview: string } | undefined;
}

function describeChangesAndActions(
  request: ScrapeRequest,
  page: FetchedPage,
  output: PageOutput,
  prevMarkdownForChanges: string | null,
): ChangesAndActions {
  const { normalizedUrl, stringFormats, inlineActions } = request;
  const redirectAnalysis = analyzeUrlRedirect(normalizedUrl, page.finalUrl);
  const computedChanges = stringFormats.has('changes')
    ? computeMarkdownChanges(prevMarkdownForChanges, output.rawCleanMarkdown)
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
  return { redirectAnalysis, actionOutputsObj, computedChanges };
}

interface SiteStack {
  extractorIdOut: string | undefined;
  hasDetectedOut: boolean;
  detectedWithAdapter: Record<string, unknown> | null;
  finalHeadersForDetect: Record<string, string | undefined> | undefined;
}

function detectSiteStack(request: ScrapeRequest, page: FetchedPage, docs: PageDocuments): SiteStack {
  const { detectOnlyJsonLdOnly, detectOnlyHit, activeTracer } = request;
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
  return { extractorIdOut, hasDetectedOut, detectedWithAdapter, finalHeadersForDetect };
}

/** Structured output with URLs sanitized, and redacted when asked. */
interface SafeFields {
  adapterRecordsBudgeted: { records: Record<string, unknown>[] | undefined; total?: number; returned?: number; truncated?: boolean };
  safeHtmlJobPosting: StructuredJobPosting | null;
  safeUniversalStructuredOut: Record<string, unknown> | undefined;
  adapterPaginationOut: PaginationInfo | undefined;
  adapterNextCursorOut: string | undefined;
  safeSummaryOut: string | undefined;
  safeProductOut: Record<string, unknown> | null;
  safeAttributesOut: { items: Array<{ selector: string; attribute: string; values: string[] }> } | undefined;
  safeStructuredJsonOut: Record<string, unknown> | undefined;
}

function cleanStructuredFields(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
  structured: StructuredOutput,
): SafeFields {
  const { stringFormats, redactPii, maxChars } = request;
  const rawAdapterRecords =
    docs.customShopifyDoc?.records ??
    page.extracted?.records ??
    structured.sourceRecords ??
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
    structured.sourceData !== undefined
      ? redactPii
        ? redactPiiDeep(sanitizeRecordUrlsDeep(structured.sourceData))
        : sanitizeRecordUrlsDeep(structured.sourceData)
      : undefined;
  const safeHtmlJobPosting = output.htmlJobPosting
    ? redactPii
      ? redactPiiDeep(sanitizeRecordUrlsDeep(output.htmlJobPosting))
      : sanitizeRecordUrlsDeep(output.htmlJobPosting)
    : null;
  const safeProductOut = structured.product
    ? sanitizeRecordUrlsDeep(redactPii ? redactPiiDeep(structured.product) : structured.product)
    : null;
  const safeAttributesOut = structured.attributes ? (redactPii ? redactPiiDeep(structured.attributes) : structured.attributes) : undefined;
  const safeStructuredJsonOut = structured.json
    ? redactPii
      ? redactPiiDeep(sanitizeRecordUrlsDeep(structured.json))
      : sanitizeRecordUrlsDeep(structured.json)
    : undefined;
  const safeSummaryOut = structured.summary !== undefined ? (redactPii ? redactPiiText(structured.summary) : structured.summary) : undefined;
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
    stringFormats.has('markdown') ? output.markdown.length : 0,
    adapterTotalOut,
    adapterReturnedOut,
    adapterTruncatedOut,
    stringFormats.has('records'),
  );
  return {
    adapterRecordsBudgeted,
    safeHtmlJobPosting,
    safeUniversalStructuredOut,
    adapterPaginationOut,
    adapterNextCursorOut,
    safeSummaryOut,
    safeProductOut,
    safeAttributesOut,
    safeStructuredJsonOut,
  };
}

interface PageMetadata {
  resolvedFavicon: string | undefined;
  resolvedContentType: string | undefined;
  resolvedWordCount: number | undefined;
  resolvedRendered: boolean;
  resolvedAuthor: string | undefined;
  resolvedPublishedTime: string | undefined;
  resolvedModifiedTime: string | undefined;
  resolvedSiteName: string | undefined;
}

function resolveMetadata(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
): PageMetadata {
  const { redactPii } = request;
  const { renderMode } = plan;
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
      output.htmlJobPosting?.datePosted ??
      docs.universalSchemaDoc?.publishedTime,
    128,
  );
  const resolvedModifiedTime = sanitizeScrapedTimestampField(
    docs.cmsTwinDoc?.modifiedTime ?? page.extracted?.modifiedTime ?? docs.universalSchemaDoc?.modifiedTime,
    128,
  );
  const rawResolvedSiteName = page.extracted?.siteName ?? output.htmlJobPosting?.hiringOrganization ?? docs.universalSchemaDoc?.siteName;
  const resolvedSiteName = sanitizeScrapedMetadataField(
    rawResolvedSiteName ? (redactPii ? redactPiiText(rawResolvedSiteName) : rawResolvedSiteName) : undefined,
    256,
  );

  const resolvedFavicon = (typeof page.item.favicon === 'string' && page.item.favicon) || page.extracted?.favicon || defaultFaviconForUrl(page.finalUrl);
  const resolvedContentType = page.isPdfResponse ? 'application/pdf' : (typeof page.item.contentType === 'string' ? page.item.contentType : undefined);
  const resolvedWordCount = output.rawCleanMarkdown ? countTextWords(output.rawCleanMarkdown) : undefined;
  const resolvedRendered = Boolean(renderMode === 'always' || page.renderedViaOut !== undefined);
  return {
    resolvedFavicon,
    resolvedContentType,
    resolvedWordCount,
    resolvedRendered,
    resolvedAuthor,
    resolvedPublishedTime,
    resolvedModifiedTime,
    resolvedSiteName,
  };
}

export interface ReplyFields extends ChangesAndActions, SiteStack, SafeFields, PageMetadata {}

export function buildReplyFields(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
  structured: StructuredOutput,
  prevMarkdownForChanges: string | null,
): ReplyFields {
  return {
    ...describeChangesAndActions(request, page, output, prevMarkdownForChanges),
    ...detectSiteStack(request, page, docs),
    ...cleanStructuredFields(request, page, docs, output, structured),
    ...resolveMetadata(request, plan, page, docs, output),
  };
}
