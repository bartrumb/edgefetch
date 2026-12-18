/** Replies that need no extraction in the Worker. */

import type { ArtifactSetSummary } from '../artifact-set';
import { resolveValidatedFinalUrl } from '../overflow';
import { sanitizeMarkdownPageSlice } from '../scrape-advanced';
import { MAX_ARTIFACT_PAGE_LIMIT, SCRAPE_PIPELINE_VERSION } from '../storage';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import { getItemTrace, type FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';
import { sanitizeScrapedTextOut } from './text';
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
