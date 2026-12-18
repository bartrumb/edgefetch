/** GitHub blob and commit pages, read from the raw file or the patch. */

import { sha256HexString } from '../storage';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape } from './cache';
import type { FetchPlan } from './fetch-plan';
import { applyQueryFocus, finalizeScrapedMarkdown } from './markdown';
import type { ScrapeRequest } from './request';
import { makeSafeCodeFence, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import {
  formatGitPatchToMarkdown,
  formatJupyterNotebookToMarkdown,
  formatOpenApiSpecToMarkdown,
  parseGitHubBlobRawTarget,
  parseGitHubCommitPatchTarget,
} from './text-formats';
import type { ScrapeReply } from './types';

export async function replyFromGitHubBlob(request: ScrapeRequest, plan: FetchPlan): Promise<ScrapeReply | null> {
  const {
    needsLiveHtml,
    hasCustomContentScoping,
    normalizedUrl,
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
  // Single-hop GitHub `/blob/<ref>/<path>` raw upgrade: fetch `raw.githubusercontent.com` directly (~2 KB) instead of
  // downloading 350 KB `github.com` HTML first (and avoiding `github.com` `/*/blob/` non-default branch robots blocks).
  const directGhBlob = !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always' ? parseGitHubBlobRawTarget(normalizedUrl) : null;
  if (directGhBlob) {
    try {
      const ghDirectRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 30,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: MAX_WASM_INPUT_BYTES,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          },
          requests: [{ id: 'gh-raw-1', url: directGhBlob.rawUrl, kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:github-raw`,
        retentionMode,
        true,
        collectionId,
      );
      if (ghDirectRes.status === 200) {
        const ghParsed = JSON.parse(ghDirectRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const ghItem = ghParsed.results?.[0];
        const ghBody = typeof ghItem?.body === 'string' && ghItem.bodyEncoding !== 'base64' ? ghItem.body : '';
        if (
          ghItem &&
          isTrustedTwinRedirectUrl(undefined, directGhBlob.rawUrl, ghItem, selfHost) &&
          ghItem.outcome === 'ok' &&
          ghBody.trim().length > 0 &&
          !/^\s*<!doctype\s+html|^\s*<html/i.test(ghBody)
        ) {
          const cleanGhBody = redactPii ? redactPiiText(ghBody) : ghBody;
          let ghStructuredTitle: string | undefined;
          let ghStructuredDesc: string | undefined;
          let ghFullMd: string;
          if (directGhBlob.isMarkdown) {
            ghFullMd = cleanGhBody;
          } else if (/\.(?:ipynb|json)$/i.test(directGhBlob.filePath)) {
            let parsedGhJson: unknown = null;
            try {
              parsedGhJson = JSON.parse(cleanGhBody.replace(/^\ufeff/, ''));
            } catch {
              parsedGhJson = null;
            }
            const nbDoc = parsedGhJson
              ? formatJupyterNotebookToMarkdown(parsedGhJson, `${directGhBlob.repoSlug}/${directGhBlob.filePath}`)
              : null;
            const oaDoc = !nbDoc && parsedGhJson ? formatOpenApiSpecToMarkdown(parsedGhJson) : null;
            const richDoc = nbDoc ?? oaDoc;
            if (richDoc) {
              ghFullMd = richDoc.markdown;
              ghStructuredTitle = richDoc.title;
              ghStructuredDesc = richDoc.description;
            } else {
              ghFullMd = `# ${directGhBlob.repoSlug}/${directGhBlob.filePath}\n\n${makeSafeCodeFence(cleanGhBody, directGhBlob.fenceLang)}`;
            }
          } else {
            ghFullMd = `# ${directGhBlob.repoSlug}/${directGhBlob.filePath}\n\n${makeSafeCodeFence(cleanGhBody, directGhBlob.fenceLang)}`;
          }
          const ghShapedFull = finalizeScrapedMarkdown(ghFullMd, {
            isPdf: false,
            includeImages,
            baseUrl: directGhBlob.rawUrl,
          });
          const ghFocused = applyQueryFocus(focusQuery, ghShapedFull.markdown);
          const ghShaped =
            ghFocused.queryFiltered || maxChars !== undefined
              ? finalizeScrapedMarkdown(ghFocused.markdown, {
                  isPdf: false,
                  includeImages,
                  maxChars,
                  baseUrl: directGhBlob.rawUrl,
                })
              : ghShapedFull;
          const ghArt = !isPrivateScrape ? (ghItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
          let ghMdArtifactId: string | undefined;
          if (ghShaped.truncated && env.ARTIFACTS && ghShapedFull.markdown && payload.ephemeral !== true) {
            const mdSha = await sha256HexString(ghShapedFull.markdown);
            await putDerivedMarkdownForScrape(request, mdSha, ghShapedFull.markdown);
            ghMdArtifactId = `md:${mdSha}`;
          }
          await deleteOptionsScrapeCacheIfNoCache(request);
          return {
            status: 200,
            via: ghDirectRes.via,
            body: {
              ok: true,
              cached: false,
              ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
              pipelineVersion: SCRAPE_PIPELINE_VERSION,
              url: normalizedUrl,
              finalUrl: normalizedUrl,
              status: ghItem.status ?? 200,
              via: ghDirectRes.via,
              ...(ghArt?.contentSha256 ? { contentSha256: ghArt.contentSha256 } : {}),
              ...(ghArt?.blobSha256 ? { artifactId: ghArt.blobSha256 } : {}),
              ...(ghMdArtifactId ? { markdownArtifactId: ghMdArtifactId } : {}),
              ...(stringFormats.has('markdown') ? { markdown: ghShaped.markdown } : {}),
              ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(cleanGhBody) } : {}),
              ...(ghFocused.queryFiltered ? { queryFiltered: true, chunks: ghFocused.chunks } : {}),
              ...(ghShaped.truncated
                ? {
                    truncated: true,
                    totalChars: ghShaped.totalChars,
                    nextOffset: ghShaped.nextOffset ?? ghShaped.markdown.length,
                    remainingChars: ghShaped.remainingChars ?? Math.max(0, (ghShaped.totalChars ?? 0) - (ghShaped.nextOffset ?? ghShaped.markdown.length)),
                  }
                : {}),
              metadata: {
                title: sanitizeScrapedMetadataField(ghStructuredTitle ?? `${directGhBlob.repoSlug}/${directGhBlob.filePath}`, 512),
                ...(sanitizeScrapedMetadataField(ghStructuredDesc, 2_000)
                  ? { description: sanitizeScrapedMetadataField(ghStructuredDesc, 2_000) }
                  : {}),
                alternateMarkdownUrl: directGhBlob.rawUrl,
                contentType: ghItem.contentType ?? 'text/plain; charset=utf-8',
              },
            },
          };
        }
      }
    } catch {
      // Fall through to standard HTML fetch if direct raw fetch fails.
    }
  }
  return null;
}

export async function replyFromGitHubCommit(request: ScrapeRequest, plan: FetchPlan): Promise<ScrapeReply | null> {
  const {
    needsLiveHtml,
    hasCustomContentScoping,
    normalizedUrl,
    executeHubFetch,
    target,
    site,
    source,
    selfHost,
    redactPii,
    focusQuery,
    maxChars,
    isPrivateScrape,
    env,
    payload,
    stringFormats,
  } = request;
  const { renderMode, retentionMode, collectionId } = plan;
  // Single-hop GitHub `/commit/<sha>` patch upgrade: fetch `<sha>.patch` (~5 KB, allowed by `github.com/robots.txt`)
  // instead of GitHub's heavy HTML diff view (which frequently times out or returns HTTP 503 on large commits).
  const directGhCommit = !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always' ? parseGitHubCommitPatchTarget(normalizedUrl) : null;
  if (directGhCommit) {
    try {
      const ghPatchRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 30,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: MAX_WASM_INPUT_BYTES,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          },
          requests: [{ id: 'gh-patch-1', url: directGhCommit.patchUrl, kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:github-patch`,
        retentionMode,
        true,
        collectionId,
      );
      if (ghPatchRes.status === 200) {
        const ghPatchParsed = JSON.parse(ghPatchRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const ghPatchItem = ghPatchParsed.results?.[0];
        const ghPatchBody =
          typeof ghPatchItem?.body === 'string' && ghPatchItem.bodyEncoding !== 'base64' ? ghPatchItem.body : '';
        if (
          ghPatchItem &&
          isTrustedTwinRedirectUrl(undefined, directGhCommit.patchUrl, ghPatchItem, selfHost) &&
          ghPatchItem.outcome === 'ok' &&
          ghPatchBody.trim().length > 0
        ) {
          const cleanPatchRaw = redactPii ? redactPiiText(ghPatchBody) : ghPatchBody;
          const patchDoc = formatGitPatchToMarkdown(cleanPatchRaw, 'text/x-patch', normalizedUrl);
          if (patchDoc) {
            const patchShapedFull = finalizeScrapedMarkdown(patchDoc.markdown, {
              isPdf: false,
              includeImages: false,
              baseUrl: normalizedUrl,
            });
            const patchFocused = applyQueryFocus(focusQuery, patchShapedFull.markdown);
            const patchShaped =
              patchFocused.queryFiltered || maxChars !== undefined
                ? finalizeScrapedMarkdown(patchFocused.markdown, {
                    isPdf: false,
                    includeImages: false,
                    maxChars,
                    baseUrl: normalizedUrl,
                  })
                : patchShapedFull;
            const ghPatchArt = !isPrivateScrape ? (ghPatchItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
            let patchMdArtifactId: string | undefined;
            if (patchShaped.truncated && env.ARTIFACTS && patchShapedFull.markdown && payload.ephemeral !== true) {
              const mdSha = await sha256HexString(patchShapedFull.markdown);
              await putDerivedMarkdownForScrape(request, mdSha, patchShapedFull.markdown);
              patchMdArtifactId = `md:${mdSha}`;
            }
            await deleteOptionsScrapeCacheIfNoCache(request);
            return {
              status: 200,
              via: ghPatchRes.via,
              body: {
                ok: true,
                cached: false,
                ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
                pipelineVersion: SCRAPE_PIPELINE_VERSION,
                url: normalizedUrl,
                finalUrl: normalizedUrl,
                status: ghPatchItem.status ?? 200,
                via: ghPatchRes.via,
                ...(ghPatchArt?.contentSha256 ? { contentSha256: ghPatchArt.contentSha256 } : {}),
                ...(ghPatchArt?.blobSha256 ? { artifactId: ghPatchArt.blobSha256 } : {}),
                ...(patchMdArtifactId ? { markdownArtifactId: patchMdArtifactId } : {}),
                ...(stringFormats.has('markdown') ? { markdown: patchShaped.markdown } : {}),
                ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(cleanPatchRaw) } : {}),
                ...(patchFocused.queryFiltered ? { queryFiltered: true, chunks: patchFocused.chunks } : {}),
                ...(patchShaped.truncated
                  ? {
                      truncated: true,
                      totalChars: patchShaped.totalChars,
                      nextOffset: patchShaped.nextOffset ?? patchShaped.markdown.length,
                      remainingChars: patchShaped.remainingChars ?? Math.max(0, (patchShaped.totalChars ?? 0) - (patchShaped.nextOffset ?? patchShaped.markdown.length)),
                    }
                  : {}),
                metadata: {
                  title: sanitizeScrapedMetadataField(patchDoc.title ?? `${directGhCommit.repoSlug}@${directGhCommit.sha.slice(0, 10)}`, 512),
                  ...(sanitizeScrapedMetadataField(patchDoc.description, 2_000)
                    ? { description: sanitizeScrapedMetadataField(patchDoc.description, 2_000) }
                    : {}),
                  alternateMarkdownUrl: directGhCommit.patchUrl,
                  contentType: ghPatchItem.contentType ?? 'text/x-patch; charset=utf-8',
                },
              },
            };
          }
        }
      }
    } catch {
      // Fall through to standard HTML fetch if `.patch` fetch fails.
    }
  }
  return null;
}
