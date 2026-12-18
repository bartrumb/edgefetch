/**
 * Derives clean Markdown from a stored artifact.
 *
 * Security invariants:
 *  - Unverified artifacts are never reused or derived from (`isContentVerifiedInMetaD1` must be true).
 *  - Derived outputs are stored deterministically at `derived/<pipelineVersion>/markdown/<contentSha256>` in `ARTIFACTS` R2
 *    and tracked in `META` D1 `documents` with `(content_sha256, format, pipeline_version)` uniqueness.
 */

import { discoverPlatformCompanionTwin } from '../extractors/twin-companions';
import { isContentVerifiedInMetaD1 } from '../ingest';
import { sha256HexString } from '../storage';
import { capExtractedTitleLength, sanitizeExtractedTitle } from '../search-index';
import { isValidSha256Hex, r2DerivedKey, readVerifiedArtifactFromR2, SCRAPE_PIPELINE_VERSION } from '../storage';
import { extractHtmlDocument } from './html-document';
import { extractMarkdownLinksAndImages, parseMarkdownFrontmatter, sanitizeInlineHtmlInMarkdown } from './markdown';
import { cleanPdfMarkdown, hasPdfMagicHeader, isLikelyPdfUrl } from './pdf';
import { decodeMarkdownEntities } from './text';
import {
  detectUnsupportedBinaryPayload,
  extractPdfTitle,
  formatDelimitedTableToMarkdown,
  formatFeedXmlToMarkdown,
  formatGitPatchToMarkdown,
  formatIcalendarToMarkdown,
  formatSourceCodeUrlToMarkdown,
  formatVcardToMarkdown,
  tryParseJsonPayloadForScrape,
} from './text-formats';

export type DeriveDocumentResult =
  | {
      status: 'derived' | 'cached';
      documentId: string;
      contentSha256: string;
      pipelineVersion: number;
      r2Key: string;
      bytes: number;
      title?: string;
      language?: string;
      markdown?: string;
    }
  | {
      status: 'unverified' | 'expired' | 'unsupported';
      contentSha256: string;
    };

/**
 * Derives clean Markdown from a VERIFIED stored R2 artifact (`isContentVerifiedInMetaD1 === true`), writes the derived
 * Markdown to `derived/<pipelineVersion>/markdown/<contentSha256>` in `ARTIFACTS` R2, and upserts `META` D1 `documents`.
 */
export async function deriveMarkdownDocument(params: {
  bucket: R2Bucket;
  metaDb: D1Database;
  blobSha256: string;
  contentSha256: string;
  contentType?: string;
  baseUrl?: string;
  pipelineVersion?: number;
  now?: number;
  alreadyVerified?: boolean;
  preloadedBytes?: Uint8Array;
  includeMarkdown?: boolean;
}): Promise<DeriveDocumentResult> {
  const {
    bucket,
    metaDb,
    blobSha256,
    contentSha256,
    contentType = 'text/html',
    baseUrl,
    pipelineVersion = SCRAPE_PIPELINE_VERSION,
    now = Date.now(),
    alreadyVerified = false,
    preloadedBytes,
    includeMarkdown = false,
  } = params;

  if (!isValidSha256Hex(contentSha256) || !isValidSha256Hex(blobSha256)) {
    return { status: 'unverified', contentSha256 };
  }

  // SECURITY GATE: Never derive or index unverified agent claims.
  if (!alreadyVerified) {
    const verified = await isContentVerifiedInMetaD1(metaDb, contentSha256);
    if (!verified) {
      return { status: 'unverified', contentSha256 };
    }
  }

  const ctLower = contentType.toLowerCase();
  if (
    ctLower &&
    !ctLower.startsWith('text/') &&
    !ctLower.includes('html') &&
    !ctLower.includes('markdown') &&
    !ctLower.includes('xml') &&
    !ctLower.includes('json') &&
    !(baseUrl && isLikelyPdfUrl(baseUrl))
  ) {
    return { status: 'unsupported', contentSha256 };
  }

  const r2Key = r2DerivedKey(pipelineVersion, 'markdown', contentSha256);
  const docId = `doc_${(await sha256HexString(`${contentSha256}:markdown:${pipelineVersion}`)).slice(0, 32)}`;

  const existingDoc = await metaDb
    .prepare(
      `SELECT id, r2_key, bytes, title, language
       FROM documents
       WHERE content_sha256 = ? AND format = 'markdown' AND pipeline_version = ?
       LIMIT 1`,
    )
    .bind(contentSha256, pipelineVersion)
    .first<{ id: string; r2_key: string; bytes: number; title: string | null; language: string | null }>();

  if (existingDoc) {
    if (includeMarkdown) {
      const cachedObj = await bucket.get(existingDoc.r2_key);
      if (cachedObj) {
        const cachedMd = await cachedObj.text();
        return {
          status: 'cached',
          documentId: existingDoc.id,
          contentSha256,
          pipelineVersion,
          r2Key: existingDoc.r2_key,
          bytes: existingDoc.bytes,
          ...(existingDoc.title ? { title: existingDoc.title } : {}),
          ...(existingDoc.language ? { language: existingDoc.language } : {}),
          markdown: cachedMd,
        };
      }
    } else {
      const existsInR2 =
        typeof (bucket as { list?: unknown }).list === 'function'
          ? await bucket
              .list({ prefix: existingDoc.r2_key, limit: 4 })
              .then((l) => l.objects.some((o) => o.key === existingDoc.r2_key))
              .catch(() => false)
          : (await bucket.head(existingDoc.r2_key)) !== null;
      if (existsInR2) {
        return {
          status: 'cached',
          documentId: existingDoc.id,
          contentSha256,
          pipelineVersion,
          r2Key: existingDoc.r2_key,
          bytes: existingDoc.bytes,
          ...(existingDoc.title ? { title: existingDoc.title } : {}),
          ...(existingDoc.language ? { language: existingDoc.language } : {}),
        };
      }
    }
  }

  let rawBytes: Uint8Array;
  if (preloadedBytes) {
    rawBytes = preloadedBytes;
  } else {
    const loaded = await readVerifiedArtifactFromR2({
      bucket,
      blobSha256,
      preferredRetention: 'stored',
      expectedContentSha256: contentSha256,
    });
    if (!loaded.ok) {
      return { status: 'expired', contentSha256 };
    }
    rawBytes = loaded.bytes;
  }
  if (hasPdfMagicHeader(rawBytes)) {
    return { status: 'unsupported', contentSha256 };
  }

  const rawText = new TextDecoder('utf-8', { fatal: false }).decode(rawBytes);
  if (detectUnsupportedBinaryPayload({ rawBody: rawText, contentType, url: baseUrl })) {
    return { status: 'unsupported', contentSha256 };
  }
  let markdown: string;
  let title: string | undefined;
  let language: string | undefined;

  let hasPageKeyCompanionMeta: '0' | '1' | undefined;
  const isHtmlDoc = ctLower.includes('html') || /^\s*<!doctype\s+html|^\s*<html/i.test(rawText);
  if (isHtmlDoc) {
    if (baseUrl) {
      const comp = discoverPlatformCompanionTwin({
        rawHtml: rawText.slice(0, 512 * 1024),
        pageUrl: baseUrl,
        allowPageKeyTwins: true,
      });
      hasPageKeyCompanionMeta = comp.matched && comp.requiresPageKeyOptIn ? '1' : '0';
    }
    const extracted = extractHtmlDocument(rawText, { baseUrl, onlyMainContent: true });
    markdown = extracted.markdown;
    title = extracted.title;
    language = extracted.language;
  } else if (ctLower.includes('vcard') || /^BEGIN:VCARD\b/im.test(rawText.trim())) {
    const vc = formatVcardToMarkdown(rawText);
    markdown = vc.markdown;
    title = vc.title;
  } else if (ctLower.includes('calendar') || /^BEGIN:VCALENDAR\b/im.test(rawText.trim())) {
    const ics = formatIcalendarToMarkdown(rawText);
    markdown = ics ? ics.markdown : rawText.trim();
    title = ics?.title;
  } else {
    const feedDoc = formatFeedXmlToMarkdown(rawText, baseUrl);
    const jsonDoc = !feedDoc ? tryParseJsonPayloadForScrape(rawText, contentType, baseUrl ?? '') : null;
    const csvDoc = !feedDoc && !jsonDoc ? formatDelimitedTableToMarkdown(rawText, contentType, baseUrl) : null;
    const patchDoc = !feedDoc && !jsonDoc && !csvDoc ? formatGitPatchToMarkdown(rawText, contentType, baseUrl) : null;
    const srcDoc = !feedDoc && !jsonDoc && !csvDoc && !patchDoc ? formatSourceCodeUrlToMarkdown(rawText, contentType, baseUrl) : null;
    if (feedDoc) {
      markdown = feedDoc.markdown;
      title = feedDoc.title;
    } else if (jsonDoc) {
      markdown = jsonDoc.markdown;
      title = jsonDoc.title;
    } else if (csvDoc) {
      markdown = csvDoc.markdown;
      title = csvDoc.title;
    } else if (patchDoc) {
      markdown = patchDoc.markdown;
      title = patchDoc.title;
    } else if (srcDoc) {
      markdown = srcDoc.markdown;
      title = srcDoc.title;
    } else {
      const isPdfDoc = Boolean(baseUrl && isLikelyPdfUrl(baseUrl));
      const fm = isPdfDoc ? { body: rawText.trim() } : parseMarkdownFrontmatter(rawText.trim());
      title = fm.title;
      let cleaned = sanitizeInlineHtmlInMarkdown(decodeMarkdownEntities(fm.body), baseUrl);
      if (isPdfDoc) {
        cleaned = cleanPdfMarkdown(cleaned);
      }
      markdown = cleaned.trim();
      if (!title && markdown) {
        title =
          isPdfDoc
          ? extractPdfTitle(markdown, baseUrl)
          : extractMarkdownLinksAndImages(markdown, baseUrl ?? 'https://example.com/', false).title;
      }
    }
  }
  if (!isHtmlDoc) {
    markdown = sanitizeInlineHtmlInMarkdown(markdown, baseUrl).trim();
  }
  if (title) {
    title = sanitizeExtractedTitle(title, baseUrl ?? 'https://example.com/', false);
  }

  const cappedMetaTitle = title ? capExtractedTitleLength(title, 200) : '';
  const mdBytes = new TextEncoder().encode(markdown);
  await bucket.put(r2Key, mdBytes, {
    httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
    customMetadata: {
      contentSha256,
      pipelineVersion: String(pipelineVersion),
      ...(cappedMetaTitle ? { title: cappedMetaTitle } : {}),
      ...(hasPageKeyCompanionMeta ? { hasPageKeyCompanion: hasPageKeyCompanionMeta } : {}),
    },
  });

  await metaDb
    .prepare(
      `INSERT INTO documents (id, content_sha256, format, pipeline_version, r2_key, title, language, bytes, created_at)
       VALUES (?, ?, 'markdown', ?, ?, ?, ?, ?, ?)
       ON CONFLICT(content_sha256, format, pipeline_version) DO UPDATE SET
         r2_key = excluded.r2_key,
         title = COALESCE(excluded.title, documents.title),
         language = COALESCE(excluded.language, documents.language),
         bytes = excluded.bytes`,
    )
    .bind(docId, contentSha256, pipelineVersion, r2Key, title ?? null, language ?? null, mdBytes.byteLength, now)
    .run();

  return {
    status: 'derived',
    documentId: docId,
    contentSha256,
    pipelineVersion,
    r2Key,
    bytes: mdBytes.byteLength,
    ...(title ? { title } : {}),
    ...(language ? { language } : {}),
    ...(includeMarkdown ? { markdown } : {}),
  };
}
