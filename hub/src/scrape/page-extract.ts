/** Runs the hub's extractors over the fetched body. */

import { chunkJsonRecords } from '../jobs';
import type { FetchPlan } from './fetch-plan';
import { extractHtmlDocument, extractYouTubeWatchMetadataFromHtml } from './html-document';
import type { PageDocuments } from './page-documents';
import type { FetchedPage } from './page-fetch';
import { sanitizeNodeSuppliedUrls } from './records';
import type { ScrapeRequest } from './request';
import { countTextWords } from './text';
import {
  formatDelimitedTableToMarkdown,
  formatFeedXmlToMarkdown,
  formatGitPatchToMarkdown,
  formatIcalendarToMarkdown,
  formatSourceCodeUrlToMarkdown,
  formatVcardToMarkdown,
  tryParseJsonPayloadForScrape,
} from './text-formats';
import type { ExtractedDocument, ScrapedImage } from './types';

export function extractPage(request: ScrapeRequest, page: FetchedPage): void {
  const { onlyMainContent, redactPii, includeImages, includeTags, excludeTags } = request;
  // Links / favicon produced on a Go node are untrusted input to the Hub: run them through the same https-only,
  // public-host URL sanitizer the edge applies to extracted URLs before they reach `links` / `favicon` / `json`.
  if (page.item.extractedOnNode === true || page.fetchResUsed.via.startsWith('agent')) {
    page.item = sanitizeNodeSuppliedUrls(page.item, page.finalUrl);
  }
  page.isHtmlBody = Boolean(
    !page.isOriginMarkdown &&
      page.rawBodyStr &&
      !page.isPdfResponse &&
      ((typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('html')) ||
        /^\s*<!doctype\s+html|^\s*<html|<(head|body|main|article)\b/i.test(page.rawBodyStr)),
  );
  page.extracted =
    page.isHtmlBody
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
}

/** A YouTube watch page has its title and description in script data, not in the HTML. */
export function readYouTubeWatchPage(page: FetchedPage, docs: PageDocuments): void {
  try {
    docs.prelimUrlObj = new URL(page.finalUrl);
    docs.prelimHostLower = docs.prelimUrlObj.hostname.toLowerCase();
  } catch {
    docs.prelimUrlObj = null;
    docs.prelimHostLower = '';
  }
  docs.ytWatchStaticMeta =
    page.isHtmlBody &&
    !page.isPdfResponse &&
    (docs.prelimHostLower === 'youtube.com' || docs.prelimHostLower === 'www.youtube.com' || docs.prelimHostLower === 'm.youtube.com') &&
    docs.prelimUrlObj?.pathname === '/watch' &&
    page.rawBodyStr.includes('"videoDetails"')
      ? extractYouTubeWatchMetadataFromHtml(page.rawBodyStr)
      : null;
  if (
    docs.ytWatchStaticMeta &&
    docs.ytWatchStaticMeta.markdown.trim() &&
    (!page.extracted || !page.extracted.extractorId) &&
    countTextWords(page.extracted?.markdown ?? '') < countTextWords(docs.ytWatchStaticMeta.markdown)
  ) {
    page.extracted = {
      ...(page.extracted ?? { markdown: '', text: '', links: [], images: [], branding: { canonicalUrl: page.finalUrl } }),
      title: docs.ytWatchStaticMeta.title,
      ...(docs.ytWatchStaticMeta.author ? { author: docs.ytWatchStaticMeta.author } : {}),
      ...(docs.ytWatchStaticMeta.description ? { description: docs.ytWatchStaticMeta.description } : {}),
      markdown: docs.ytWatchStaticMeta.markdown,
      text: docs.ytWatchStaticMeta.markdown,
    };
  }
}

/** The body read as a feed, calendar, contact card, JSON, table, patch or source file. All null for HTML and PDF. */
export interface StructuredText {
  structuredTextFormatted: { title?: string; markdown: string } | null;
  feedFormatted: { title?: string; description?: string; markdown: string; links: string[] } | null;
  vcardFormatted: { title?: string; markdown: string } | null;
  icsFormatted: { title?: string; description?: string; markdown: string } | null;
  jsonRecordsFormatted: { title: string; totalRecords: number; matchedRecords: number; chunks: Array<{ ordinal: number; heading: string; text: string; recordId?: string }>; markdown: string } | null;
  jsonFormatted: { parsed: unknown; markdown: string; title?: string; description?: string; structuredKind?: "openapi" | "ipynb" } | null;
  csvFormatted: { title?: string; description?: string; markdown: string; rowCount: number; columnCount: number } | null;
  patchFormatted: { title?: string; description?: string; markdown: string } | null;
  sourceCodeFormatted: { title: string; description?: string; markdown: string } | null;
}

export function formatStructuredText(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): StructuredText {
  const { jsonFilterStr, htmlFragToMd } = plan;
  const vcardFormatted =
    !page.isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.alternateMarkdownBody &&
    ((typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('vcard')) ||
      /^BEGIN:VCARD\b/im.test(page.rawBodyStr.trim()))
      ? formatVcardToMarkdown(page.rawBodyStr)
      : null;
  const icsFormatted =
    !page.isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !docs.alternateMarkdownBody && !vcardFormatted
      ? formatIcalendarToMarkdown(page.rawBodyStr)
      : null;
  const feedFormatted =
    !page.isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !docs.alternateMarkdownBody && !vcardFormatted && !icsFormatted
      ? formatFeedXmlToMarkdown(page.rawBodyStr, page.finalUrl)
      : null;
  const jsonFormatted =
    !page.isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !docs.alternateMarkdownBody && !vcardFormatted && !icsFormatted && !feedFormatted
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
    !page.isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.alternateMarkdownBody &&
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
    !page.isOriginMarkdown && !page.isHtmlBody && !page.isPdfResponse && !docs.alternateMarkdownBody && !vcardFormatted && !icsFormatted && !feedFormatted && !jsonFormatted
      ? formatDelimitedTableToMarkdown(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;
  const patchFormatted =
    !page.isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.alternateMarkdownBody &&
    !vcardFormatted &&
    !icsFormatted &&
    !feedFormatted &&
    !jsonFormatted &&
    !csvFormatted
      ? formatGitPatchToMarkdown(page.rawBodyStr, page.item.contentType, page.finalUrl)
      : null;
  const sourceCodeFormatted =
    !page.isOriginMarkdown &&
    !page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.alternateMarkdownBody &&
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
  return {
    structuredTextFormatted,
    feedFormatted,
    vcardFormatted,
    icsFormatted,
    jsonRecordsFormatted,
    jsonFormatted,
    csvFormatted,
    patchFormatted,
    sourceCodeFormatted,
  };
}
