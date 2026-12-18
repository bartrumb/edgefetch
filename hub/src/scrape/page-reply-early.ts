/** Replies that need no extraction in the Worker. */

import type { ArtifactSetSummary } from '../artifact-set';
import { resolveValidatedFinalUrl } from '../overflow';
import { detectPromptInjection, encodeBodyToRawBase64, sanitizeMarkdownPageSlice } from '../scrape-advanced';
import { MAX_ARTIFACT_PAGE_LIMIT, SCRAPE_PIPELINE_VERSION } from '../storage';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { getItemTrace, type FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';
import { exactUtf8ByteLen, sanitizeScrapedTextOut } from './text';
import { detectUnsupportedBinaryPayload } from './text-formats';
import type { ScrapeReply } from './types';

export async function replyWithLargeText(request: ScrapeRequest, page: FetchedPage): Promise<ScrapeReply | null> {
  const { maxChars, isPrivateScrape, normalizedUrl, selfHost, stringFormats } = request;
  // A text or data file over the byte cap: the node stored all of it, so the reply is its start plus the ID to read on.
  const largeText = page.item.artifactSet as ArtifactSetSummary | undefined;
  if (largeText && page.item.truncated === true && typeof page.item.body === 'string') {
    await deleteOptionsScrapeCacheIfNoCache(request);
    let nextOffset = Math.min(page.item.body.length, maxChars ?? MAX_ARTIFACT_PAGE_LIMIT);
    if (nextOffset > 1 && nextOffset < page.item.body.length && /[\ud800-\udbff]/.test(page.item.body[nextOffset - 1]!)) nextOffset--;
    const prefix = sanitizeMarkdownPageSlice('', 0, page.item.body.slice(0, nextOffset));
    const largeTextTrace = getItemTrace(page.item);
    return {
      status: 200,
      via: page.fetchResUsed.via,
      body: {
        ok: true,
        cached: false,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        url: normalizedUrl,
        finalUrl: resolveValidatedFinalUrl(page.item.finalUrl, normalizedUrl, selfHost),
        status: page.item.status ?? 200,
        via: page.fetchResUsed.via,
        rendered: false,
        contentState: 'active' as const,
        contentSha256: largeText.contentSha256,
        artifactId: largeText.id,
        artifactSet: largeText,
        ...(stringFormats.has('markdown') ? { markdown: prefix } : {}),
        ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(prefix) } : {}),
        truncated: true,
        totalChars: largeText.chars,
        nextOffset,
        remainingChars: Math.max(0, largeText.chars - nextOffset),
        warnings: [
          'This file is too large to return or convert whole; only its start is shown. Page the rest with read_artifact or find text and records with search_artifact, using artifactId. Other formats and filters were not applied.',
        ],
        metadata: { contentType: page.item.contentType },
        ...(largeTextTrace ? { trace: largeTextTrace } : {}),
      },
    };
  }
  return null;
}

/** Answers requests for raw bytes only, and unparsed PDFs, without extraction. */
export async function replyWithRawBytes(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
): Promise<ScrapeReply | null> {
  const { rawBase64Explicit } = plan;
  const {
    stringFormats,
    jsonSchemaSpec,
    attributesSpec,
    pdfParserOpts,
    checkPromptInjection,
    isPrivateScrape,
    normalizedUrl,
  } = request;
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
    page.precomputedRawBase64 = encodeBodyToRawBase64(page.item);
    page.rawBodyStr = '';
    page.nodeOffloadWarnings.push(
      'Document over the 4 MiB edge budget; edge WASM formats could not be processed and rawBase64 was returned directly.',
    );
  }
  return null;
}

export async function replyIfUnsupportedBinary(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
): Promise<ScrapeReply | null> {
  const { rawBase64Explicit } = plan;
  const { isPrivateScrape, normalizedUrl } = request;
  if (!page.isOriginMarkdown && page.rawBodyStr && /^\s*(?:<!doctype\s+html|<html\b)/i.test(page.rawBodyStr)) {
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
  return null;
}
