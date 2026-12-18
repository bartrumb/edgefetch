/** The reply for a page an external SPA renderer (Crawl4AI or Firecrawl) had to read. */

import { analyzeUrlRedirect } from '../jobs';
import { resolveValidatedFinalUrl } from '../overflow';
import { detectPromptInjection } from '../scrape-advanced';
import type { SpaFallbackSuccess } from '../spa-fallback';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import { applyQueryFocus, finalizeScrapedMarkdown } from './markdown';
import type { ScrapeRequest } from './request';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import type { ScrapeReply } from './types';

export async function formatExternalSpaResponse(
  request: ScrapeRequest,
  spa: SpaFallbackSuccess,
): Promise<ScrapeReply> {
  const {
    normalizedUrl,
    selfHost,
    redactPii,
    includeImages,
    checkPromptInjection,
    isPrivateScrape,
    focusQuery,
    maxChars,
    stringFormats,
  } = request;
  const safeSpaFinalUrl = resolveValidatedFinalUrl(spa.finalUrl, normalizedUrl, selfHost);
  const cleanRaw = redactPii ? redactPiiText(spa.markdown) : spa.markdown;
  const spaFull = finalizeScrapedMarkdown(cleanRaw, {
    isPdf: false,
    includeImages,
    baseUrl: safeSpaFinalUrl,
  });
  if (checkPromptInjection) {
    const piSpa = detectPromptInjection({
      markdown: [spa.title ?? '', spa.description ?? '', spaFull.markdown, spa.markdown].filter(Boolean).join('\n\n'),
    });
    if (piSpa.detected) {
      await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
      return {
        status: 403,
        via: spa.via,
        body: {
          ok: false,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          url: normalizedUrl,
          finalUrl: safeSpaFinalUrl,
          error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
          message: `Prompt injection guard blocked page content (${piSpa.triggers.join(', ')})`,
          triggers: piSpa.triggers,
        },
      };
    }
  }
  const spaFocused = applyQueryFocus(focusQuery, spaFull.markdown);
  const spaShaped =
    spaFocused.queryFiltered || maxChars !== undefined
      ? finalizeScrapedMarkdown(spaFocused.markdown, { isPdf: false, includeImages, maxChars, baseUrl: safeSpaFinalUrl })
      : spaFull;
  const redir = analyzeUrlRedirect(normalizedUrl, safeSpaFinalUrl);
  return {
    status: 200,
    via: spa.via,
    body: {
      ok: true,
      cached: false,
      ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      url: normalizedUrl,
      finalUrl: safeSpaFinalUrl,
      ...(redir.redirected
        ? {
            redirected: true,
            ...(redir.redirectNote ? { redirectNote: redir.redirectNote } : {}),
            ...(redir.filtersMayBeLost ? { filtersMayBeLost: true } : {}),
          }
        : {}),
      status: spa.status,
      via: spa.via,
      renderedVia: spa.provider,
      contentState: 'active' as const,
      ...(stringFormats.has('markdown') ? { markdown: spaShaped.markdown } : {}),
      ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(spaShaped.markdown) } : {}),
      ...(stringFormats.has('links') && spa.links ? { links: spa.links } : {}),
      ...(spaFocused.queryFiltered ? { queryFiltered: true, chunks: spaFocused.chunks } : {}),
      ...(spaShaped.truncated
        ? {
            truncated: true,
            totalChars: spaShaped.totalChars,
            nextOffset: spaShaped.nextOffset ?? spaShaped.markdown.length,
            remainingChars: spaShaped.remainingChars ?? Math.max(0, (spaShaped.totalChars ?? 0) - (spaShaped.nextOffset ?? spaShaped.markdown.length)),
          }
        : {}),
      metadata: {
        ...(sanitizeScrapedMetadataField(spa.title, 512) ? { title: sanitizeScrapedMetadataField(spa.title, 512) } : {}),
        ...(sanitizeScrapedMetadataField(spa.description, 2_000)
          ? { description: sanitizeScrapedMetadataField(spa.description, 2_000) }
          : {}),
        wordCount: countTextWords(spaFull.markdown),
        contentType: 'text/html; charset=utf-8',
      },
    },
  };
}
