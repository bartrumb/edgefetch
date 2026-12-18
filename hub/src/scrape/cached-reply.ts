/** Replies served without a page fetch: the stored copy of a page. */

import { sha256HexString } from '../ingest';
import { sanitizeUrlForSpan } from '../otel';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import {
  cleanMediaWikiMarkdownLinear,
  parseWikipediaArticleUrl,
  resolveWikipediaCanonicalFinalUrl,
} from '../wikipedia';
import {
  lookupCachedScrape,
  lookupOptionsScrapeCache,
  lookupPrivateCachedScrape,
  putDerivedMarkdownForScrape,
  type PrivateCachedScrapeRecord,
} from './cache';
import { defaultFaviconForUrl } from './html-document';
import { applyQueryFocus, finalizeScrapedMarkdown } from './markdown';
import { isLikelyPdfUrl } from './pdf';
import type { ScrapeRequest } from './request';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import { extractPdfTitle } from './text-formats';
import type { ScrapeReply } from './types';

/** Serves the options, private or public cache when `maxAgeMs` allows it. */
export async function replyFromCache(request: ScrapeRequest): Promise<ScrapeReply | null> {
  const {
    canUseOptionsR2Cache,
    ocrMode,
    maxAgeMs,
    env,
    isPrivateScrape,
    hasNonDefaultCacheOptions,
    parsedWikiArticle,
    userId,
    normalizedUrl,
    scrapeOptionsHash,
    now,
    hasCallerHeadersOrCookies,
    needsLiveHtml,
    hasNonDefaultCacheOptionsWithoutRedact,
    isPageKeyTwinUrl,
    allowPageKeyTwins,
    selfHost,
    activeTracer,
    redactPii,
    includeImages,
    pdfParserOpts,
    focusQuery,
    maxChars,
    payload,
    stringFormats,
  } = request;
  if (canUseOptionsR2Cache && ocrMode !== 'always' && maxAgeMs > 0 && env.ARTIFACTS && (isPrivateScrape || env.META || hasNonDefaultCacheOptions || parsedWikiArticle !== null)) {
    const cacheStartMs = Date.now();
    const optHit = await lookupOptionsScrapeCache({
      bucket: env.ARTIFACTS,
      isPrivate: isPrivateScrape,
      userId,
      url: normalizedUrl,
      optionsHash: scrapeOptionsHash,
      maxAgeMs,
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      ...(env.META ? { metaDb: env.META } : {}),
      now,
    });
    const hit: (PrivateCachedScrapeRecord | Awaited<ReturnType<typeof lookupCachedScrape>>) =
      optHit ??
      (!hasCallerHeadersOrCookies && !needsLiveHtml && !hasNonDefaultCacheOptionsWithoutRedact
        ? isPrivateScrape
          ? await lookupPrivateCachedScrape({
              bucket: env.ARTIFACTS,
              userId,
              url: normalizedUrl,
              maxAgeMs,
              pipelineVersion: SCRAPE_PIPELINE_VERSION,
              now,
            }).then((privHit) =>
              privHit && privHit.optionsHash === scrapeOptionsHash ? privHit : null,
            )
          : env.META && !hasNonDefaultCacheOptionsWithoutRedact && !isPageKeyTwinUrl
            ? await lookupCachedScrape({
                bucket: env.ARTIFACTS,
                metaDb: env.META,
                url: normalizedUrl,
                maxAgeMs,
                pipelineVersion: SCRAPE_PIPELINE_VERSION,
                now,
                allowPageKeyTwins,
                ...(selfHost ? { selfHost } : {}),
              })
            : null
        : null);
    if (hit) {
      const cacheVia = isPrivateScrape ? 'cache:private-r2' : 'cache:r2-d1';
      const richHitEarly = hit as Partial<PrivateCachedScrapeRecord>;
      if (activeTracer) {
        const cacheSpan = activeTracer.startSpan('cache:r2-d1', {
          kind: 1,
          startTimeMs: cacheStartMs,
          attributes: {
            'cache.hit': true,
            'cache.tier': isPrivateScrape ? 'private-r2' : 'r2-d1',
            'cache.revalidated': false,
            'url.full': sanitizeUrlForSpan(normalizedUrl),
            'http.response.status_code': hit.status,
            'edgefetch.pipeline_version': hit.pipelineVersion,
          },
        });
        cacheSpan.setStatus(true);
        cacheSpan.end();
        activeTracer.setAttribute('edgefetch.via', cacheVia);
        activeTracer.setAttribute('edgefetch.cached', true);
        if (Boolean(richHitEarly.rendered) && typeof richHitEarly.blockedTrackers === 'number') {
          activeTracer.setAttribute('browser.blocked_trackers', Math.max(0, Math.floor(richHitEarly.blockedTrackers)));
        }
      }
      const rawHitMd = parsedWikiArticle ? cleanMediaWikiMarkdownLinear(hit.markdown) : hit.markdown;
      const fullCached = finalizeScrapedMarkdown(redactPii ? redactPiiText(rawHitMd) : rawHitMd, {
        isPdf: isLikelyPdfUrl(normalizedUrl),
        includeImages,
        allowPdfPageMarkers: pdfParserOpts.includePageMarkers,
      }).markdown;
      const focused = applyQueryFocus(focusQuery, fullCached);
      const shaped = finalizeScrapedMarkdown(focused.markdown, {
        isPdf: false,
        includeImages,
        maxChars,
        allowPdfPageMarkers: pdfParserOpts.includePageMarkers,
      });
      let cachedMarkdownArtifactId: string | undefined;
      if (shaped.truncated && fullCached && payload.ephemeral !== true) {
        const cachedMdSha = await sha256HexString(fullCached);
        await putDerivedMarkdownForScrape(request, cachedMdSha, fullCached, hit.pipelineVersion);
        cachedMarkdownArtifactId = `md:${cachedMdSha}`;
      }
      const richHit = hit as Partial<PrivateCachedScrapeRecord>;
      const rawCachedTitle = hit.title || (isLikelyPdfUrl(normalizedUrl) ? extractPdfTitle(fullCached, normalizedUrl) : undefined);
      const cachedFinalUrl = parsedWikiArticle
        ? resolveWikipediaCanonicalFinalUrl({
            requestedUrl: normalizedUrl,
            storedFinalUrl: richHit.finalUrl,
            title: rawCachedTitle,
            markdown: fullCached,
          })
        : richHit.finalUrl || normalizedUrl;
      const cachedTitle = sanitizeScrapedMetadataField(
        rawCachedTitle ? (redactPii ? redactPiiText(rawCachedTitle) : rawCachedTitle) : undefined,
        512,
      );
      const cachedDesc = sanitizeScrapedMetadataField(
        richHit.description ? (redactPii ? redactPiiText(richHit.description) : richHit.description) : undefined,
        2_000,
      );
      const cachedWordCount = redactPii ? (fullCached ? countTextWords(fullCached) : 0) : (richHit.wordCount ?? (fullCached ? countTextWords(fullCached) : 0));
      const cachedFavicon = richHit.favicon ?? defaultFaviconForUrl(cachedFinalUrl);
      const cachedContentType =
        richHit.contentType ?? (isLikelyPdfUrl(normalizedUrl) ? 'application/pdf' : 'text/html; charset=utf-8');
      const cachedRendered = Boolean(richHit.rendered);
      const cachedWikiFinal = parseWikipediaArticleUrl(cachedFinalUrl) ?? parsedWikiArticle;
      const cachedExtractorId = richHit.extractorId ?? (cachedWikiFinal ? 'mediawiki' : undefined);
      const cachedDetected =
        richHit.detected ??
        (cachedWikiFinal ? { generators: ['MediaWiki'], adapter: 'mediawiki' } : undefined);
      const privBlobSha = 'blobSha256' in hit ? hit.blobSha256 : undefined;
      return {
        status: 200,
        via: cacheVia,
        body: {
          ok: true,
          cached: true,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          pipelineVersion: hit.pipelineVersion,
          documentId: hit.documentId,
          contentSha256: hit.contentSha256,
          ...(privBlobSha ? { artifactId: privBlobSha } : {}),
          url: normalizedUrl,
          finalUrl: cachedFinalUrl,
          ...(cachedTitle ? { title: cachedTitle } : {}),
          status: hit.status,
          via: cacheVia,
          ...(cachedExtractorId ? { extractorId: cachedExtractorId } : {}),
          ...(cachedDetected ? { detected: cachedDetected } : {}),
          contentState: richHit.contentState ?? 'active',
          rendered: cachedRendered,
          ...(richHit.renderedVia ? { renderedVia: richHit.renderedVia } : {}),
          ...(cachedWordCount > 0 ? { wordCount: cachedWordCount } : {}),
          ...(cachedFavicon ? { favicon: cachedFavicon } : {}),
          contentType: cachedContentType,
          ...(stringFormats.has('markdown') ? { markdown: shaped.markdown } : {}),
          ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(shaped.markdown) } : {}),
          ...(pdfParserOpts.includePagesArray && Array.isArray(richHit.pages)
            ? { pages: redactPii ? richHit.pages.map((pg) => redactPiiText(pg)) : richHit.pages }
            : {}),
          ...(stringFormats.has('links') && richHit.links ? { links: richHit.links } : {}),
          ...(stringFormats.has('images') && richHit.images ? { images: richHit.images } : {}),
          ...(focused.queryFiltered ? { queryFiltered: true, chunks: focused.chunks } : {}),
          ...(shaped.truncated
            ? {
                truncated: true,
                totalChars: shaped.totalChars,
                nextOffset: shaped.nextOffset ?? shaped.markdown.length,
                remainingChars: shaped.remainingChars ?? Math.max(0, (shaped.totalChars ?? 0) - (shaped.nextOffset ?? shaped.markdown.length)),
                ...(cachedMarkdownArtifactId ? { markdownArtifactId: cachedMarkdownArtifactId } : {}),
              }
            : {}),
          metadata: {
            ...(cachedTitle ? { title: cachedTitle } : {}),
            ...(cachedDesc ? { description: cachedDesc } : {}),
            ...(cachedWordCount > 0 ? { wordCount: cachedWordCount } : {}),
            ...(hit.language ? { language: hit.language } : {}),
            ...(cachedFavicon ? { favicon: cachedFavicon } : {}),
            canonicalUrl: richHit.canonicalUrl ?? cachedFinalUrl,
            contentType: cachedContentType,
            lastFetchedAt: hit.lastFetchedAt,
            ...(cachedRendered && typeof richHit.blockedTrackers === 'number'
              ? { blockedTrackers: richHit.blockedTrackers }
              : {}),
          },
        },
      };
    }
  }
  return null;
}
