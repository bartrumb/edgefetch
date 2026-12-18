/** PDF helpers and the optional OCR container fallback. */

import { sha256HexString } from '../ingest';
import { computeMarkdownChanges } from '../map-crawl';
import { resolveValidatedFinalUrl } from '../overflow';
import { cutMarkdownToSanitizerBudget, detectPromptInjection } from '../scrape-advanced';
import {
  normalizeCallerHeadersRecord,
  r2ArtifactKey,
  readVerifiedArtifactFromR2,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  writePrivateArtifactToR2,
  type ArtifactRetention,
  type OptionalStorageBindings,
} from '../storage';
import { callCoreWasmRawString } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape } from './cache';
import { finalizeScrapedMarkdown } from './markdown';
import type { ScrapeRequest } from './request';
import { decodeBase64ToBytes, redactPiiText, sanitizeScrapedTextOut } from './text';
import type { ScrapeReply } from './types';

export function cleanPdfMarkdown(md: string): string {
  if (!md) return md;
  const { text: bounded } = cutMarkdownToSanitizerBudget(md);
  return callCoreWasmRawString('clean_pdf_markdown', null, bounded);
}

export interface PdfOcrContainerReply {
  ok?: boolean;
  sha256?: string;
  bytes?: number;
  pageCount?: number;
  totalChars?: number;
  markdown?: string;
  ocr?: {
    mode?: string;
    engine?: string | null;
    pagesAttempted?: number;
    pagesOcred?: number;
    pagesSkipped?: number;
    skippedReason?: string | null;
  };
  error?: string;
  message?: string;
}

export function hasPdfMagicHeader(bytes: Uint8Array): boolean {
  const limit = Math.min(bytes.byteLength, 1024);
  for (let i = 0; i <= limit - 5; i++) {
    if (
      bytes[i] === 0x25 && // %
      bytes[i + 1] === 0x50 && // P
      bytes[i + 2] === 0x44 && // D
      bytes[i + 3] === 0x46 && // F
      bytes[i + 4] === 0x2d // -
    ) {
      return true;
    }
  }
  return false;
}

export function isLikelyPdfUrl(urlStr: string): boolean {
  try {
    const u = new URL(urlStr);
    if (/\.pdf$/i.test(u.pathname)) return true;
    return /^(?:export\.)?arxiv\.org$/i.test(u.hostname) && /^\/pdf\/[A-Za-z0-9._/-]+$/.test(u.pathname);
  } catch {
    return false;
  }
}

export async function runPdfOcrFallback(params: {
  url: string;
  ocrParam: 'auto' | 'always';
  maxOcrPages: number;
  redactPii: boolean;
  headers?: unknown;
  target: 'auto' | 'agent';
  site?: string;
  source: string;
  selfHost?: string;
  isPrivate?: boolean;
  userId?: string;
  ephemeral?: boolean;
  env: OptionalStorageBindings;
  executeHubFetch: (
    target: 'auto' | 'agent',
    body: string,
    site?: string,
    source?: string,
    artifactRetention?: ArtifactRetention | 'off',
    hydrateInline?: boolean,
    collectionId?: string,
  ) => Promise<{ status: number; via: string; bodyText: string; retryAfter?: string }>;
}): Promise<
  | {
      ok: true;
      via: string;
      finalUrl: string;
      status: number;
      contentSha256?: string;
      artifactId?: string;
      markdown: string;
      pdfEngine: string;
      ocr?: PdfOcrContainerReply['ocr'];
    }
  | {
      ok: false;
      originFailure?: { status: number; via: string; body: Record<string, unknown>; retryAfter?: string };
      error: string;
    }
> {
  const { url, ocrParam, maxOcrPages, redactPii, headers, target, site, source, selfHost, isPrivate, userId, ephemeral, env, executeHubFetch } = params;
  const hasService = Boolean(env.PDF_OCR);
  const ocrUrlBase = env.PDF_OCR_URL?.trim().replace(/\/+$/, '') ?? '';
  const ocrToken = env.PDF_OCR_TOKEN?.trim() ?? '';
  if (!hasService && (!ocrUrlBase || !ocrToken)) {
    return { ok: false, error: 'pdf_ocr_unconfigured' };
  }

  const normalizedHeaders = normalizeCallerHeadersRecord(headers);
  const rawFetchCall = {
    maxSeconds: 110,
    options: {
      includeBody: true,
      respectRobots: true,
      maxBytes: 16 * 1024 * 1024,
      timeoutMs: 95_000,
    },
    requests: [
      {
        id: 'pdf-ocr-1',
        url,
        kind: 'binary',
        accept: 'application/pdf,*/*;q=0.8',
        ...(Object.keys(normalizedHeaders).length > 0 ? { headers: normalizedHeaders } : {}),
      },
    ],
  };

  const privatePdf = Boolean(isPrivate) || Boolean(ephemeral) || (userId !== undefined && sanitizeStorageUserId(userId) !== 'owner');
  const retention: ArtifactRetention | 'off' = !privatePdf && env.ARTIFACTS ? 'transient' : 'off';
  const hydrateInline = privatePdf || !env.ARTIFACTS;
  const fetchRes = await executeHubFetch(
    target,
    JSON.stringify(rawFetchCall),
    site,
    `${source}:pdf-bytes`,
    retention,
    hydrateInline,
  );
  if (fetchRes.status !== 200) {
    let errJson: Record<string, unknown> = { ok: false, error: 'scrape_failed' };
    try {
      errJson = { ok: false, ...(JSON.parse(fetchRes.bodyText) as Record<string, unknown>) };
    } catch {
      // ignore
    }
    return {
      ok: false,
      originFailure: {
        status: fetchRes.status,
        via: fetchRes.via,
        body: errJson,
        ...(fetchRes.retryAfter ? { retryAfter: fetchRes.retryAfter } : {}),
      },
      error: `hub_fetch_${fetchRes.status}`,
    };
  }

  const parsed = JSON.parse(fetchRes.bodyText) as { results?: Array<Record<string, unknown>> };
  const item = parsed.results?.[0] ?? {};
  if (item.outcome !== 'ok') {
    return {
      ok: false,
      originFailure: {
        status: item.status === 429 ? 429 : item.outcome === 'too_large' ? 413 : 422,
        via: fetchRes.via,
        body: {
          ok: false,
          url,
          outcome: item.outcome ?? 'error',
          status: item.status ?? 0,
          problem: item.problem ?? 'Origin PDF download did not return HTTP 2xx',
        },
      },
      error: String(item.problem ?? 'origin_not_ok'),
    };
  }

  let pdfBytes: Uint8Array | null = null;
  const rawArt = item.artifact as { blobSha256?: string; contentSha256?: string; retention?: string } | undefined;
  const art = !privatePdf ? rawArt : undefined;
  if (!privatePdf && art?.blobSha256 && env.ARTIFACTS) {
    const loaded = await readVerifiedArtifactFromR2({
      bucket: env.ARTIFACTS,
      blobSha256: art.blobSha256,
      preferredRetention: art.retention === 'stored' ? 'stored' : 'transient',
      expectedContentSha256: art.contentSha256,
    });
    if (loaded.ok) {
      pdfBytes = loaded.bytes;
    }
  }
  if (!pdfBytes && typeof item.bodyBase64 === 'string' && item.bodyBase64.length > 0) {
    pdfBytes = decodeBase64ToBytes(item.bodyBase64);
  }
  if (!pdfBytes && typeof item.body === 'string' && item.body.length > 0) {
    pdfBytes = item.bodyEncoding === 'base64' ? decodeBase64ToBytes(item.body) : new TextEncoder().encode(item.body);
  }
  if (!pdfBytes && privatePdf && rawArt?.blobSha256 && env.ARTIFACTS) {
    const rawRet: ArtifactRetention = rawArt.retention === 'stored' ? 'stored' : 'transient';
    const loaded = await readVerifiedArtifactFromR2({
      bucket: env.ARTIFACTS,
      blobSha256: rawArt.blobSha256,
      preferredRetention: rawRet,
      expectedContentSha256: rawArt.contentSha256,
    });
    await env.ARTIFACTS.delete(r2ArtifactKey(rawRet, rawArt.blobSha256)).catch(() => {});
    if (loaded.ok) {
      pdfBytes = loaded.bytes;
    }
  }
  if (!pdfBytes || pdfBytes.byteLength === 0 || !hasPdfMagicHeader(pdfBytes)) {
    return { ok: false, error: 'not_a_pdf_payload' };
  }

  let privateBlobSha: string | undefined;
  let privateContentSha: string | undefined;
  if (Boolean(isPrivate) && !Boolean(ephemeral) && env.ARTIFACTS && userId) {
    try {
      const writtenPriv = await writePrivateArtifactToR2({
        bucket: env.ARTIFACTS,
        userId,
        rawBytes: pdfBytes,
        retention: 'stored',
      });
      privateBlobSha = writtenPriv.blobSha256;
      privateContentSha = writtenPriv.contentSha256;
    } catch {
      // non-fatal
    }
  }

  const qs = new URLSearchParams({
    ocr: ocrParam,
    maxOcrPages: String(Math.min(500, Math.max(1, maxOcrPages))),
    maxSeconds: '300',
  });
  const bodyPayload = pdfBytes.slice().buffer as ArrayBuffer;

  let ocrRes: Response;
  try {
    if (env.PDF_OCR) {
      ocrRes = await env.PDF_OCR.fetch(`http://pdf-ocr/ocr?${qs}`, {
        method: 'POST',
        headers: {
          'content-type': 'application/pdf',
          'content-length': String(pdfBytes.byteLength),
          'x-pdf-bytes': String(pdfBytes.byteLength),
        },
        body: bodyPayload,
        signal: AbortSignal.timeout(300_000),
      });
    } else {
      ocrRes = await fetch(`${ocrUrlBase}/ocr?${qs}`, {
        method: 'POST',
        headers: {
          authorization: `Bearer ${ocrToken}`,
          'content-type': 'application/pdf',
          'content-length': String(pdfBytes.byteLength),
          'x-pdf-bytes': String(pdfBytes.byteLength),
        },
        body: bodyPayload,
        signal: AbortSignal.timeout(300_000),
      });
    }
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : String(e) };
  }

  if (!ocrRes.ok) {
    const errText = await ocrRes.text().catch(() => '');
    return { ok: false, error: `pdf_ocr_http_${ocrRes.status}:${errText.slice(0, 200)}` };
  }

  const ocrJson = (await ocrRes.json().catch(() => ({}))) as PdfOcrContainerReply;
  const rawMd = typeof ocrJson.markdown === 'string' ? ocrJson.markdown : '';
  const finalMd = redactPii ? redactPiiText(rawMd) : rawMd;
  const pagesOcred = ocrJson.ocr?.pagesOcred ?? 0;

  return {
    ok: true,
    via: `${fetchRes.via}+pdf-ocr`,
    finalUrl: resolveValidatedFinalUrl(item.finalUrl, url, selfHost),
    status: typeof item.status === 'number' ? item.status : 200,
    contentSha256: privateContentSha ?? ocrJson.sha256 ?? art?.contentSha256,
    artifactId: privatePdf ? privateBlobSha : art?.blobSha256,
    markdown: finalMd,
    pdfEngine: pagesOcred > 0 ? 'pymupdf-tesseract-ocr' : 'pymupdf',
    ocr: ocrJson.ocr,
  };
}

/** With OCR mode `always`, sends the PDF straight to the OCR container. */
export async function replyFromForcedOcr(
  request: ScrapeRequest,
  prevMarkdownForChanges: string | null,
): Promise<ScrapeReply | null> {
  const {
    ocrMode,
    hasPdfOcr,
    normalizedUrl,
    maxPagesCap,
    redactPii,
    payload,
    target,
    site,
    source,
    selfHost,
    isPrivateScrape,
    userId,
    env,
    executeHubFetch,
    includeImages,
    checkPromptInjection,
    maxChars,
    stringFormats,
  } = request;
  // Direct PDF OCR path when caller explicitly requests `ocr: "always"` (`kb-fetch --ocr` / MCP `scrape`).
  if (ocrMode === 'always' && hasPdfOcr) {
    const forcedOcr = await runPdfOcrFallback({
      url: normalizedUrl,
      ocrParam: 'always',
      maxOcrPages: maxPagesCap,
      redactPii,
      headers: payload.headers,
      target,
      site,
      source,
      selfHost,
      isPrivate: isPrivateScrape,
      userId,
      ephemeral: Boolean(payload.ephemeral),
      env,
      executeHubFetch,
    });
    if (forcedOcr.ok) {
      const fullOcrMd = finalizeScrapedMarkdown(forcedOcr.markdown, { isPdf: true, includeImages }).markdown;
      if (checkPromptInjection) {
        const piForcedOcr = detectPromptInjection({ markdown: fullOcrMd });
        if (piForcedOcr.detected) {
          await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
          return {
            status: 403,
            via: forcedOcr.via,
            body: {
              ok: false,
              ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
              url: normalizedUrl,
              finalUrl: forcedOcr.finalUrl,
              error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
              message: `Prompt injection guard blocked page content (${piForcedOcr.triggers.join(', ')})`,
              triggers: piForcedOcr.triggers,
            },
          };
        }
      }
      const shaped = finalizeScrapedMarkdown(fullOcrMd, { isPdf: false, includeImages, maxChars });
      let ocrMdArtifactId: string | undefined;
      if (env.ARTIFACTS && fullOcrMd && payload.ephemeral !== true && (shaped.truncated || isPrivateScrape)) {
        const mdSha = await sha256HexString(fullOcrMd);
        await putDerivedMarkdownForScrape(request, mdSha, fullOcrMd);
        if (shaped.truncated) ocrMdArtifactId = `md:${mdSha}`;
      }
      await deleteOptionsScrapeCacheIfNoCache(request);
      return {
        status: 200,
        via: forcedOcr.via,
        body: {
          ok: true,
          cached: false,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          url: normalizedUrl,
          finalUrl: forcedOcr.finalUrl,
          status: forcedOcr.status,
          via: forcedOcr.via,
          ...(forcedOcr.contentSha256 ? { contentSha256: forcedOcr.contentSha256 } : {}),
          ...(forcedOcr.artifactId ? { artifactId: forcedOcr.artifactId } : {}),
          ...(ocrMdArtifactId ? { markdownArtifactId: ocrMdArtifactId } : {}),
          ...(stringFormats.has('markdown') ? { markdown: shaped.markdown } : {}),
          ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(shaped.markdown) } : {}),
          ...(shaped.truncated
            ? {
                truncated: true,
                totalChars: shaped.totalChars,
                nextOffset: shaped.nextOffset ?? shaped.markdown.length,
                remainingChars: shaped.remainingChars ?? Math.max(0, (shaped.totalChars ?? 0) - (shaped.nextOffset ?? shaped.markdown.length)),
              }
            : {}),
          pdfEngine: forcedOcr.pdfEngine,
          ...(forcedOcr.ocr ? { ocr: forcedOcr.ocr } : {}),
          ...(stringFormats.has('changes') ? { changes: computeMarkdownChanges(prevMarkdownForChanges, fullOcrMd) } : {}),
          metadata: { contentType: 'application/pdf' },
        },
      };
    }
    if (forcedOcr.originFailure) {
      await deleteOptionsScrapeCacheIfNoCache(request);
      return forcedOcr.originFailure;
    }
  }
  return null;
}
