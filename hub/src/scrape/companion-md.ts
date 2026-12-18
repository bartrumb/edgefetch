/** Pages with a published `.md` twin. */

import { sha256HexString } from '../storage';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape } from './cache';
import type { FetchPlan } from './fetch-plan';
import { lookupCompanionMdUrl } from './llms-txt';
import { applyQueryFocus, extractMarkdownLinksAndImages, finalizeScrapedMarkdown } from './markdown';
import type { ScrapeRequest } from './request';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import type { ScrapeReply } from './types';

export async function replyFromKnownCompanionMd(
  request: ScrapeRequest,
  plan: FetchPlan,
): Promise<ScrapeReply | null> {
  const {
    callerRespectRobots,
    detectOnlyJsonLdOnly,
    discoverLlmsTxt,
    needsLiveHtml,
    hasCustomContentScoping,
    normalizedUrl,
    now,
    executeHubFetch,
    target,
    site,
    source,
    selfHost,
    redactPii,
    includeImages,
    focusQuery,
    maxChars,
    isPrivateScrape,
    env,
    payload,
    stringFormats,
  } = request;
  const { renderMode, retentionMode, collectionId } = plan;
  // Single-hop companion `.md` fast-path when `/llms.txt` (from an earlier `map` or `scrape`) already proved a `.md` twin exists.
  const cachedCompanionUrl =
    callerRespectRobots && !detectOnlyJsonLdOnly && discoverLlmsTxt && !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always'
      ? lookupCompanionMdUrl(normalizedUrl, now)
      : undefined;
  if (cachedCompanionUrl) {
    try {
      const compRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 25,
          options: { includeBody: true, respectRobots: true },
          requests: [
            {
              id: 'companion-md-1',
              url: cachedCompanionUrl,
              kind: 'text',
              accept: 'text/markdown',
            },
          ],
        }),
        site,
        `${source}:companion-md`,
        retentionMode,
        true,
        collectionId,
      );
      if (compRes.status === 200) {
        const compParsed = JSON.parse(compRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const compItem = compParsed.results?.[0];
        const compBody = typeof compItem?.body === 'string' && compItem.bodyEncoding !== 'base64' ? compItem.body : '';
        if (
          compItem?.outcome === 'ok' &&
          isTrustedTwinRedirectUrl(undefined, cachedCompanionUrl, compItem, selfHost) &&
          compBody.trim().length >= 32 &&
          !/^\s*<!doctype\s+html|^\s*<html/i.test(compBody)
        ) {
          const cleanCompRaw = redactPii ? redactPiiText(compBody) : compBody;
          const compShapedFull = finalizeScrapedMarkdown(cleanCompRaw, {
            isPdf: false,
            includeImages,
            baseUrl: normalizedUrl,
          });
          const compAssets = extractMarkdownLinksAndImages(compShapedFull.markdown, normalizedUrl, includeImages);
          const compFocused = applyQueryFocus(focusQuery, compShapedFull.markdown);
          const compShaped =
            compFocused.queryFiltered || maxChars !== undefined
              ? finalizeScrapedMarkdown(compFocused.markdown, {
                  isPdf: false,
                  includeImages,
                  maxChars,
                  baseUrl: normalizedUrl,
                })
              : compShapedFull;
          const compArt = !isPrivateScrape ? (compItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
          let compMdArtifactId: string | undefined;
          if (compShaped.truncated && env.ARTIFACTS && compShapedFull.markdown && payload.ephemeral !== true) {
            const mdSha = await sha256HexString(compShapedFull.markdown);
            await putDerivedMarkdownForScrape(request, mdSha, compShapedFull.markdown);
            compMdArtifactId = `md:${mdSha}`;
          }
          const compTitle = sanitizeScrapedMetadataField(compShapedFull.frontmatterTitle || compAssets.title, 512);
          const compDesc = sanitizeScrapedMetadataField(compShapedFull.frontmatterDescription || compAssets.description, 2_000);
          const compWords = countTextWords(compShapedFull.markdown);
          await deleteOptionsScrapeCacheIfNoCache(request);
          return {
            status: 200,
            via: compRes.via,
            body: {
              ok: true,
              cached: false,
              ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
              pipelineVersion: SCRAPE_PIPELINE_VERSION,
              url: normalizedUrl,
              finalUrl: normalizedUrl,
              status: compItem.status ?? 200,
              via: compRes.via,
              ...(compArt?.contentSha256 ? { contentSha256: compArt.contentSha256 } : {}),
              ...(compArt?.blobSha256 ? { artifactId: compArt.blobSha256 } : {}),
              ...(compMdArtifactId ? { markdownArtifactId: compMdArtifactId } : {}),
              ...(stringFormats.has('markdown') ? { markdown: compShaped.markdown } : {}),
              ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(compShaped.markdown) } : {}),
              ...(compFocused.queryFiltered ? { queryFiltered: true, chunks: compFocused.chunks } : {}),
              ...(compShaped.truncated
                ? {
                    truncated: true,
                    totalChars: compShaped.totalChars,
                    nextOffset: compShaped.nextOffset ?? compShaped.markdown.length,
                    remainingChars: compShaped.remainingChars ?? Math.max(0, (compShaped.totalChars ?? 0) - (compShaped.nextOffset ?? compShaped.markdown.length)),
                  }
                : {}),
              llms: {
                found: true,
                companionMdUrl: cachedCompanionUrl,
                usedCompanionMd: true,
              },
              metadata: {
                ...(compTitle ? { title: compTitle } : {}),
                ...(compDesc ? { description: compDesc } : {}),
                ...(compWords > 0 ? { wordCount: compWords } : {}),
                alternateMarkdownUrl: cachedCompanionUrl,
                contentType: compItem.contentType ?? 'text/markdown; charset=utf-8',
              },
            },
          };
        }
      }
    } catch {
      // Fall through to standard HTML scrape if direct companion .md fetch fails.
    }
  }
  return null;
}
