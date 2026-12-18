/** Stores a scraped page: raw body, Markdown, options cache, search index and screenshot. */

import { sha256HexBytes, sha256HexString } from '../ingest';
import { D1FtsSearchIndex } from '../search-index';
import {
  isValidSha256Hex,
  primeSanitizedMarkdownCache,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  writeArtifactToR2,
  type OptionalStorageBindings,
} from '../storage';
import { deleteOptionsScrapeCacheIfNoCache, writeOptionsScrapeCache, writePrivateCachedScrape } from './cache';
import type { FetchPlan } from './fetch-plan';
import type { PageDescription } from './page-description';
import type { PageDocuments } from './page-documents';
import type { StructuredText } from './page-extract';
import type { FetchedPage } from './page-fetch';
import type { PageOutput } from './page-output';
import type { ReplyFields } from './reply-fields';
import type { ScrapeRequest } from './request';
import { storeScreenshotArtifactIfEnabled } from './screenshots';
import { decodeBase64ToBytes } from './text';

/** Where this scrape stored the page. */
export interface StoredArtifacts {
  writeNow: number;
  /** The raw body: the node's artifact, or the private copy. The ingest workflow owns the node's one, which gates
   * hub-side indexing and cache keys. */
  art: { blobSha256?: string; contentSha256?: string } | undefined;
  /** A JSON body the hub stored because the node did not. Kept apart from `art`: it has no ingest manifest behind it. */
  hubRawJsonArt: { blobSha256: string; contentSha256: string } | undefined;
  /** Set when the reply holds only part of the Markdown. */
  markdownArtifactId: string | undefined;
  screenshotArtifactMeta: { screenshotArtifactId: string; screenshotMimeType: "image/png"; screenshotBytes: number } | undefined;
}

async function storeRawJson(
  request: ScrapeRequest,
  page: FetchedPage,
  textFormats: StructuredText,
  stored: StoredArtifacts,
): Promise<void> {
  const { isPrivateScrape, env, payload } = request;
  const { jsonFormatted, jsonRecordsFormatted } = textFormats;
  // A JSON response keeps its raw body as its own artifact, so callers get both ids (raw `artifactId` and
  // `markdownArtifactId`).
  if (
    !isPrivateScrape &&
    !stored.art?.blobSha256 &&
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
      stored.hubRawJsonArt = { blobSha256: storedRaw.blobSha256, contentSha256: storedRaw.contentSha256 };
    } catch {
      // Non-fatal: the scrape still returns Markdown.
    }
  }
}

async function storePublicMarkdown(
  request: ScrapeRequest,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
  stored: StoredArtifacts,
  bucket: NonNullable<OptionalStorageBindings['ARTIFACTS']>,
): Promise<void> {
  const { structuredTextFormatted } = textFormats;
  const { userId } = request;
  const usesUpgradedBody = Boolean(
    docs.alternateMarkdownBody ||
      output.ocrReport ||
      structuredTextFormatted ||
      output.contentSource ||
      output.htmlJobPosting ||
      docs.customShopifyDoc ||
      docs.cmsTwinDoc ||
      docs.cpscRecallDoc ||
      docs.hydratedFromUniversalSchema ||
      docs.universalSchemaDoc?.headerMarkdown ||
      docs.cdpJsonDistilled?.markdown,
  );
  const computedCleanMdSha = await sha256HexString(output.rawCleanMarkdown);
  const mdContentSha =
    !usesUpgradedBody && stored.art?.contentSha256 && isValidSha256Hex(stored.art.contentSha256)
      ? stored.art.contentSha256
      : computedCleanMdSha;
  try {
    await primeSanitizedMarkdownCache(mdContentSha, output.rawCleanMarkdown, {
      userId,
      privateOnly: false,
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      rawSha256: computedCleanMdSha,
    });
    await bucket.put(r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', mdContentSha), output.rawCleanMarkdown, {
      httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
      customMetadata: { pipelineVersion: String(SCRAPE_PIPELINE_VERSION) },
    });
    stored.markdownArtifactId = `md:${mdContentSha}`;
  } catch {
    // Non-fatal if R2 derived cache write fails.
  }
}

async function storePrivatePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  output: PageOutput,
  about: PageDescription,
  stored: StoredArtifacts,
): Promise<void> {
  const {
    env,
    payload,
    userId,
    normalizedUrl,
    scrapeOptionsHash,
    canUseOptionsR2Cache,
    needsLiveHtml,
    hasNonDefaultCacheOptionsWithoutRedact,
  } = request;
  const { resolvedTitle, contentStateCheck } = about;
  const { scopedUserCollectionId } = plan;
  if (env.ARTIFACTS && !Boolean(payload.noCache) && page.item.truncated !== true) {
    try {
      const rawBytesForPrivate =
        typeof page.item.bodyBase64 === 'string' && page.item.bodyBase64.length > 0
          ? decodeBase64ToBytes(page.item.bodyBase64)
          : typeof page.item.body === 'string' && page.item.bodyEncoding === 'base64' && page.item.body.length > 0
            ? decodeBase64ToBytes(page.item.body)
            : page.rawBodyStr
              ? new TextEncoder().encode(page.rawBodyStr)
              : new TextEncoder().encode(output.rawCleanMarkdown);
      const privStored = await writePrivateCachedScrape({
        bucket: env.ARTIFACTS,
        userId,
        url: normalizedUrl,
        markdown: output.rawCleanMarkdown,
        rawBytes: rawBytesForPrivate,
        ...(resolvedTitle ? { title: resolvedTitle } : {}),
        ...(page.extracted?.language ? { language: page.extracted.language } : {}),
        status: typeof page.item.status === 'number' ? page.item.status : 200,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        optionsHash: scrapeOptionsHash,
        writeUrlCache: canUseOptionsR2Cache && !needsLiveHtml && !hasNonDefaultCacheOptionsWithoutRedact,
        now: page.postFetchNow,
      });
      stored.art = {
        ...(privStored.blobSha256 ? { blobSha256: privStored.blobSha256 } : {}),
        contentSha256: privStored.contentSha256,
      };
      if (output.shaped.truncated) {
        stored.markdownArtifactId = `md:${privStored.markdownSha256}`;
      }
    } catch {
      // Non-fatal if private R2 write fails
    }
  } else if (env.ARTIFACTS && output.shaped.truncated) {
    try {
      const mdContentSha = await sha256HexString(output.rawCleanMarkdown);
      await primeSanitizedMarkdownCache(mdContentSha, output.rawCleanMarkdown, {
        userId,
        privateOnly: true,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
      });
      await env.ARTIFACTS.put(
        r2PrivateDerivedKey(userId, SCRAPE_PIPELINE_VERSION, 'markdown', mdContentSha),
        output.rawCleanMarkdown,
        {
          httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
          customMetadata: {
            pipelineVersion: String(SCRAPE_PIPELINE_VERSION),
            userId: sanitizeStorageUserId(userId),
            visibility: 'private',
          },
        },
      );
      stored.markdownArtifactId = `md:${mdContentSha}`;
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
      const privDocId = `pdoc_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${output.rawCleanMarkdown}`)).slice(0, 32)}`;
      await idx.replacePageChunks({
        collectionId: scopedUserCollectionId,
        documentId: privDocId,
        pageId: privPageId,
        url: normalizedUrl,
        title: resolvedTitle || normalizedUrl,
        markdown: output.rawCleanMarkdown,
        fetchedAt: stored.writeNow,
      });
    } catch {
      // Non-fatal if FTS5 indexing fails
    }
  }
}

export async function storePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
  about: PageDescription,
): Promise<StoredArtifacts> {
  const { params, isPrivateScrape, payload, env } = request;
  const stored: StoredArtifacts = {
    writeNow: params.now ?? Date.now(),
    art: !isPrivateScrape ? (page.item.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined,
    hubRawJsonArt: undefined,
    markdownArtifactId: undefined,
    screenshotArtifactMeta: undefined,
  };
  await storeRawJson(request, page, textFormats, stored);
  if (isPrivateScrape && payload.ephemeral !== true && output.rawCleanMarkdown) {
    await storePrivatePage(request, plan, page, output, about, stored);
  } else if (!isPrivateScrape && payload.ephemeral !== true && output.shaped.truncated && env.ARTIFACTS && output.rawCleanMarkdown) {
    await storePublicMarkdown(request, docs, textFormats, output, stored, env.ARTIFACTS);
  }
  return stored;
}

export async function cachePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
  about: PageDescription,
  stored: StoredArtifacts,
  fields: ReplyFields,
): Promise<void> {
  const {
    baseOptionsCacheEligible,
    payload,
    env,
    canUseOptionsR2Cache,
    scrapeOptionsHash,
    isPrivateScrape,
    userId,
    normalizedUrl,
    stringFormats,
  } = request;
  const { contentStateCheck, resolvedTitle, resolvedDescription, resolvedLinks, resolvedImages } = about;
  const {
    resolvedFavicon,
    resolvedContentType,
    resolvedWordCount,
    resolvedRendered,
    extractorIdOut,
    hasDetectedOut,
    detectedWithAdapter,
    finalHeadersForDetect,
  } = fields;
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
    output.rawCleanMarkdown
  ) {
    let rawBodyShaForCache: string | undefined =
      stored.art?.contentSha256 && isValidSha256Hex(stored.art.contentSha256)
        ? stored.art.contentSha256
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
    const contentShaForCache = rawBodyShaForCache ?? (await sha256HexString(output.rawCleanMarkdown));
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
        markdown: output.fullMarkedPdfMarkdown ?? output.rawCleanMarkdown,
        ...(output.pdfPages ? { pages: output.pdfPages } : {}),
        contentSha256: contentShaForCache,
        ...(rawBodyShaForCache ? { rawContentSha256: rawBodyShaForCache } : {}),
        ...(stored.art?.blobSha256 ? { blobSha256: stored.art.blobSha256 } : {}),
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
}

export async function indexPublicPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  docs: PageDocuments,
  output: PageOutput,
  about: PageDescription,
  stored: StoredArtifacts,
): Promise<void> {
  const { isPrivateScrape, env, payload, normalizedUrl } = request;
  const { collectionId } = plan;
  const { contentStateCheck, resolvedTitle } = about;
  if (
    !isPrivateScrape &&
    collectionId &&
    env.SEARCH &&
    payload.ephemeral !== true &&
    output.rawCleanMarkdown &&
    contentStateCheck.state !== 'soft_404' &&
    contentStateCheck.state !== 'login_wall' &&
    contentStateCheck.state !== 'temporarily_unavailable' &&
    (!stored.art?.blobSha256 ||
      Boolean(docs.customShopifyDoc || docs.cmsTwinDoc || docs.cpscRecallDoc || docs.hydratedFromUniversalSchema || docs.alternateMarkdownBody))
  ) {
    try {
      const idx = new D1FtsSearchIndex(env.SEARCH);
      const pubPageId = `pg_${(await sha256HexString(normalizedUrl)).slice(0, 32)}`;
      const pubDocId = `doc_${(await sha256HexString(output.rawCleanMarkdown)).slice(0, 32)}`;
      await idx.replacePageChunks({
        collectionId,
        documentId: pubDocId,
        pageId: pubPageId,
        url: normalizedUrl,
        title: resolvedTitle || normalizedUrl,
        markdown: output.rawCleanMarkdown,
        fetchedAt: stored.writeNow,
      });
    } catch {
      // Non-fatal if FTS5 indexing fails
    }
  }
}

export async function storeScreenshot(
  request: ScrapeRequest,
  page: FetchedPage,
  stored: StoredArtifacts,
): Promise<void> {
  const { env, payload, userId, isPrivateScrape } = request;
  stored.screenshotArtifactMeta =
    typeof page.item.screenshotBase64 === 'string' && page.item.screenshotBase64 && env.ARTIFACTS && payload.ephemeral !== true
      ? await storeScreenshotArtifactIfEnabled({
          screenshotBase64: page.item.screenshotBase64,
          bucket: env.ARTIFACTS,
          userId,
          privateOnly: isPrivateScrape,
        })
      : undefined;
}
