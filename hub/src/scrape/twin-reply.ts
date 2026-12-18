/** Builds the reply from an adapter source's document. */

import type { ArtifactSetSummary } from '../artifact-set';
import type { TwinFormattedDoc } from '../extractors/registry';
import { scrubTwinUrlSecrets } from '../extractors/twin-companions';
import type { SiteExtractorTwin } from '../extractors/types';
import { detectSiteFrameworkLinear } from '../framework-detect';
import { sha256HexString } from '../storage';
import { extractJobPostingJsonLd } from '../jobs';
import {
  extractJsonWithOptionalLlm,
  resolveLlmConfig,
  summarizeMarkdownWithOptionalLlm,
  type LlmEnvBindings,
} from '../llm';
import { setActiveSpanAttribute } from '../otel';
import { detectPromptInjection, encodeBodyToRawBase64, extractStructuredProduct } from '../scrape-advanced';
import { D1FtsSearchIndex } from '../search-index';
import { sanitizeStorageUserId, SCRAPE_PIPELINE_VERSION, type OptionalStorageBindings } from '../storage';
import { classifyContentState } from '../waf';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape, writeOptionsScrapeCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { extractStructuredJsonFromPageWithDiagnostics } from './html-document';
import {
  applyQueryFocus,
  computeMarkdownBudgetWithRecords,
  finalizeScrapedMarkdown,
  type ShapedMarkdown,
} from './markdown';
import {
  applyRecordsMaxCharsBudget,
  backfillProductFromRecord,
  redactPiiDeep,
  sanitizeRecordUrlsDeep,
} from './records';
import type { ScrapeRequest } from './request';
import {
  countTextWords,
  redactPiiText,
  sanitizeScrapedMetadataField,
  sanitizeScrapedTextOut,
  sanitizeScrapedTimestampField,
} from './text';
import type { TwinAnswer } from './twin';
import type { ExtractedDocument, ScrapeReply } from './types';

/** The LLM or heuristic `summary` and `json` formats. */
async function summarizeTwinDocument(
  request: ScrapeRequest,
  answer: TwinAnswer,
  formatted: TwinFormattedDoc,
  twinShapedFull: ShapedMarkdown,
) {
  const { stringFormats, jsonSchemaSpec, env, payload, selfHost, activeTracer, normalizedUrl } = request;
  const { warnings: companionWarnings, body: twinBody } = answer;
  const twinLlmResolved =
    stringFormats.has('summary') || Boolean(jsonSchemaSpec)
      ? resolveLlmConfig({
          env: env as OptionalStorageBindings & LlmEnvBindings,
          requestLlm: payload.llm,
          selfHost,
        })
      : { ok: true as const, config: null };
  const twinLlmCfg = twinLlmResolved.ok ? twinLlmResolved.config : null;
  let twinSummaryOut: string | undefined;
  if (stringFormats.has('summary')) {
    const sumRes = await summarizeMarkdownWithOptionalLlm({
      markdown: twinShapedFull.markdown,
      title: formatted.title,
      llmConfig: twinLlmCfg,
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    twinSummaryOut = sumRes.summary;
  }
  let twinJsonOut: Record<string, unknown> | undefined;
  let twinJsonExtractionMode: 'heuristic' | 'llm' | undefined;
  const twinWarnings: string[] = [...companionWarnings];
  if (jsonSchemaSpec) {
    const twinDoc: ExtractedDocument = {
      markdown: twinShapedFull.markdown,
      text: twinShapedFull.markdown,
      title: formatted.title,
      description: formatted.description,
      canonicalUrl: normalizedUrl,
      ...(Array.isArray(formatted.records) ? { records: formatted.records } : {}),
      links: formatted.links ?? [],
      images: [],
      branding: { title: formatted.title, description: formatted.description, canonicalUrl: normalizedUrl },
    };
    const heuristicDiag = extractStructuredJsonFromPageWithDiagnostics(twinBody, twinDoc, jsonSchemaSpec.schema);
    if (twinLlmCfg && (jsonSchemaSpec.prompt || jsonSchemaSpec.schema)) {
      const llmJ = await extractJsonWithOptionalLlm({
        markdown: twinShapedFull.markdown,
        title: formatted.title,
        url: normalizedUrl,
        prompt: jsonSchemaSpec.prompt,
        schema: jsonSchemaSpec.schema,
        llmConfig: twinLlmCfg,
        heuristicFallback: heuristicDiag.data,
        ...(activeTracer ? { tracer: activeTracer } : {}),
      });
      twinJsonOut = llmJ.data;
      twinJsonExtractionMode = llmJ.viaLlm ? 'llm' : 'heuristic';
      if (!llmJ.viaLlm && heuristicDiag.warnings.length > 0) {
        twinWarnings.push(...heuristicDiag.warnings);
      }
    } else {
      twinJsonOut = heuristicDiag.data;
      twinJsonExtractionMode = 'heuristic';
      if (heuristicDiag.warnings.length > 0) {
        twinWarnings.push(...heuristicDiag.warnings);
      }
    }
  }
  return { twinSummaryOut, twinJsonOut, twinJsonExtractionMode, twinWarnings };
}

async function cacheTwinDocument(
  request: ScrapeRequest,
  answer: TwinAnswer,
  twinItem: Record<string, unknown>,
  twinContentState: ReturnType<typeof classifyContentState>,
  twinShapedFull: ShapedMarkdown,
  twinArt: { blobSha256?: string; contentSha256?: string } | undefined,
  twinTitleOut: string | undefined,
  twinDescOut: string | undefined,
  registryTwin: SiteExtractorTwin,
  twinDetectedWithAdapter: Record<string, unknown>,
): Promise<void> {
  const { canUseOptionsR2Cache, payload, env, scrapeOptionsHash, isPrivateScrape, userId, normalizedUrl, now } = request;
  const { body: twinBody, accept: activeAccept } = answer;
  if (
    canUseOptionsR2Cache &&
    payload.ephemeral !== true &&
    !Boolean(payload.noCache) &&
    twinItem.truncated !== true &&
    twinContentState.state !== 'temporarily_unavailable' &&
    env.ARTIFACTS &&
    twinShapedFull.markdown
  ) {
    const twinBodySha = await sha256HexString(twinBody || twinShapedFull.markdown);
    const twinDocId = `doc_${(await sha256HexString(`${twinBodySha}:${SCRAPE_PIPELINE_VERSION}:${scrapeOptionsHash}`)).slice(0, 32)}`;
    const twinResolvedCt =
      typeof twinItem.contentType === 'string' && twinItem.contentType ? twinItem.contentType : activeAccept;
    await writeOptionsScrapeCache({
      bucket: env.ARTIFACTS,
      isPrivate: isPrivateScrape,
      userId,
      optionsHash: scrapeOptionsHash,
      ...(!isPrivateScrape && env.META ? { metaDb: env.META } : {}),
      record: {
        url: normalizedUrl,
        finalUrl: normalizedUrl,
        markdown: twinShapedFull.markdown,
        contentSha256: twinBodySha,
        rawContentSha256: twinBodySha,
        ...(twinArt?.blobSha256 ? { blobSha256: twinArt.blobSha256 } : {}),
        documentId: twinDocId,
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        ...(twinTitleOut ? { title: twinTitleOut } : {}),
        ...(twinDescOut ? { description: twinDescOut } : {}),
        canonicalUrl: normalizedUrl,
        ...(twinResolvedCt ? { contentType: twinResolvedCt } : {}),
        wordCount: countTextWords(twinShapedFull.markdown),
        rendered: false,
        contentState: twinContentState.state,
        extractorId: registryTwin.id,
        detected: twinDetectedWithAdapter,
        status: typeof twinItem.status === 'number' ? twinItem.status : 200,
        lastFetchedAt: now,
      },
    }).catch(() => undefined);
  }
}

/** Adds the document to the caller's search collection. */
async function indexTwinDocument(
  request: ScrapeRequest,
  plan: FetchPlan,
  twinShapedFull: ShapedMarkdown,
  twinContentState: ReturnType<typeof classifyContentState>,
  twinTitleOut: string | undefined,
): Promise<void> {
  const { payload, env, isPrivateScrape, userId, normalizedUrl, now } = request;
  const { scopedUserCollectionId, collectionId } = plan;
  if (
    payload.ephemeral !== true &&
    env.SEARCH &&
    twinShapedFull.markdown &&
    twinContentState.state !== 'soft_404' &&
    twinContentState.state !== 'login_wall' &&
    twinContentState.state !== 'temporarily_unavailable'
  ) {
    if (isPrivateScrape && scopedUserCollectionId) {
      try {
        const idx = new D1FtsSearchIndex(env.SEARCH);
        const privPageId = `pg_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${normalizedUrl}`)).slice(0, 32)}`;
        const privDocId = `pdoc_${(await sha256HexString(`${sanitizeStorageUserId(userId)}:${twinShapedFull.markdown}`)).slice(0, 32)}`;
        await idx.replacePageChunks({
          collectionId: scopedUserCollectionId,
          documentId: privDocId,
          pageId: privPageId,
          url: normalizedUrl,
          title: twinTitleOut || normalizedUrl,
          markdown: twinShapedFull.markdown,
          fetchedAt: now,
        });
      } catch {
        // Non-fatal if FTS5 indexing fails
      }
    } else if (!isPrivateScrape && collectionId) {
      try {
        const idx = new D1FtsSearchIndex(env.SEARCH);
        const pubPageId = `pg_${(await sha256HexString(normalizedUrl)).slice(0, 32)}`;
        const pubDocId = `doc_${(await sha256HexString(twinShapedFull.markdown)).slice(0, 32)}`;
        await idx.replacePageChunks({
          collectionId,
          documentId: pubDocId,
          pageId: pubPageId,
          url: normalizedUrl,
          title: twinTitleOut || normalizedUrl,
          markdown: twinShapedFull.markdown,
          fetchedAt: now,
        });
      } catch {
        // Non-fatal if FTS5 indexing fails
      }
    }
  }
}

export async function buildTwinReply(
  request: ScrapeRequest,
  plan: FetchPlan,
  registryTwin: SiteExtractorTwin,
  answer: TwinAnswer,
  formatted: TwinFormattedDoc,
  twinItem: Record<string, unknown>,
): Promise<ScrapeReply> {
  const {
    activeTracer,
    redactPii,
    includeImages,
    normalizedUrl,
    focusQuery,
    maxChars,
    stringFormats,
    isPrivateScrape,
    env,
    payload,
    checkPromptInjection,
    now,
  } = request;
  const { body: twinBody, via: twinVia, fetchUrl: activeFetchUrl, accept: activeAccept } = answer;
  setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
  const rawMd = redactPii ? redactPiiText(formatted.markdown) : formatted.markdown;
  const twinShapedFull = finalizeScrapedMarkdown(rawMd, {
    isPdf: false,
    includeImages,
    baseUrl: normalizedUrl,
  });
  const twinFocused = applyQueryFocus(focusQuery, twinShapedFull.markdown);
  const twinMdMaxChars = computeMarkdownBudgetWithRecords(
    maxChars,
    stringFormats,
    twinFocused.queryFiltered ? twinFocused.markdown.length : twinShapedFull.markdown.length,
    formatted.records,
  );
  const twinShaped =
    twinFocused.queryFiltered || twinMdMaxChars !== undefined
      ? finalizeScrapedMarkdown(twinFocused.markdown, {
          isPdf: false,
          includeImages,
          maxChars: twinMdMaxChars,
          baseUrl: normalizedUrl,
        })
      : twinShapedFull;
  const twinSet = !isPrivateScrape ? (twinItem.artifactSet as ArtifactSetSummary | undefined) : undefined;
  const twinArt = !isPrivateScrape ? (twinItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
  let twinMdArtifactId: string | undefined;
  if (twinShaped.truncated && env.ARTIFACTS && twinShapedFull.markdown && payload.ephemeral !== true) {
    const mdSha = await sha256HexString(twinShapedFull.markdown);
    await putDerivedMarkdownForScrape(request, mdSha, twinShapedFull.markdown);
    twinMdArtifactId = `md:${mdSha}`;
  }
  const twinJobPosting =
    registryTwin.kind === 'text' && /JobPosting/i.test(twinBody)
      ? extractJobPostingJsonLd(twinBody, normalizedUrl, twinShapedFull.markdown)
      : null;
  if (checkPromptInjection) {
    const piTwin = detectPromptInjection({
      markdown: [formatted.title ?? '', twinShapedFull.markdown, twinJobPosting ? JSON.stringify(twinJobPosting) : '']
        .filter(Boolean)
        .join('\n'),
    });
    if (piTwin.detected) {
      await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
      return {
        status: 403,
        via: twinVia,
        body: {
          ok: false,
          success: false,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          code: 'SCRAPE_PROMPT_INJECTION_DETECTED',
          error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
          message: `Prompt injection guard triggered (${piTwin.triggers.join(', ')})`,
          triggers: piTwin.triggers,
          url: normalizedUrl,
        },
      };
    }
  }
  const { twinSummaryOut, twinJsonOut, twinJsonExtractionMode, twinWarnings } = await summarizeTwinDocument(request, answer, formatted, twinShapedFull);
  let twinProductOut = stringFormats.has('product')
    ? extractStructuredProduct({
        rawBody: twinBody,
        finalUrl: normalizedUrl,
        fallbackTitle: formatted.title,
        fallbackDescription: formatted.description,
      })
    : null;
  if (stringFormats.has('product') && formatted.records?.[0]) {
    twinProductOut = backfillProductFromRecord(twinProductOut, formatted.records[0], {
      finalUrl: normalizedUrl,
      fallbackTitle: formatted.title,
      fallbackDescription: formatted.description,
    });
  }
  const twinRawBase64Out = stringFormats.has('rawBase64') ? encodeBodyToRawBase64(twinItem) : undefined;
  const twinHeaders =
    twinItem.headers && typeof twinItem.headers === 'object' && !Array.isArray(twinItem.headers)
      ? (twinItem.headers as Record<string, string | undefined>)
      : undefined;
  const twinDetected = detectSiteFrameworkLinear({
    url: normalizedUrl,
    ...(twinHeaders ? { headers: twinHeaders } : {}),
  });
  const twinDetectedWithAdapter: Record<string, unknown> = {
    ...twinDetected,
    adapter: registryTwin.id,
  };
  const rawTwinRecordsOut =
    formatted.records !== undefined
      ? redactPii
        ? redactPiiDeep(sanitizeRecordUrlsDeep(formatted.records))
        : sanitizeRecordUrlsDeep(formatted.records)
      : undefined;
  const twinRecordsBudgeted = applyRecordsMaxCharsBudget(
    rawTwinRecordsOut,
    maxChars,
    stringFormats.has('markdown') ? twinShaped.markdown.length : 0,
    formatted.total,
    formatted.returned,
    formatted.truncated,
    stringFormats.has('records'),
  );
  const twinPaginationOut =
    formatted.pagination !== undefined
      ? redactPii
        ? redactPiiDeep(formatted.pagination)
        : formatted.pagination
      : undefined;
  const twinSafeSummary =
    twinSummaryOut !== undefined ? (redactPii ? redactPiiText(twinSummaryOut) : twinSummaryOut) : undefined;
  const twinSafeProduct = twinProductOut
    ? sanitizeRecordUrlsDeep(redactPii ? redactPiiDeep(twinProductOut) : twinProductOut)
    : null;
  const twinSafeJson = twinJsonOut
    ? sanitizeRecordUrlsDeep(redactPii ? redactPiiDeep(twinJsonOut) : twinJsonOut)
    : undefined;
  const twinTitleOut = sanitizeScrapedMetadataField(
    formatted.title ? (redactPii ? redactPiiText(formatted.title) : formatted.title) : undefined,
    512,
  );
  const twinDescOut = sanitizeScrapedMetadataField(
    formatted.description ? (redactPii ? redactPiiText(formatted.description) : formatted.description) : undefined,
    2_000,
  );
  const twinAuthorOut = sanitizeScrapedMetadataField(
    formatted.author ? (redactPii ? redactPiiText(formatted.author) : formatted.author) : undefined,
    256,
  );
  const twinSafeJobPosting = twinJobPosting
    ? redactPii
      ? redactPiiDeep(sanitizeRecordUrlsDeep(twinJobPosting))
      : sanitizeRecordUrlsDeep(twinJobPosting)
    : null;
  const twinFinalUrl =
    typeof twinItem.finalUrl === 'string' && twinItem.finalUrl.trim() ? twinItem.finalUrl.trim() : activeFetchUrl;
  // Adapter output goes through the same Go content-state classifier as normal scrapes, so an adapter that
  // formatted a soft-404 / login / closed-posting page is labelled accordingly instead of always `active`.
  const twinContentState = classifyContentState({
    status: typeof twinItem.status === 'number' ? twinItem.status : 200,
    url: normalizedUrl,
    finalUrl: twinFinalUrl,
    title: twinTitleOut,
    markdown: twinShapedFull.markdown,
    rawHtml: twinBody,
    rendered: false,
    ...(twinJobPosting?.validThrough ? { validThrough: twinJobPosting.validThrough } : {}),
    nowMs: now,
  });
  await deleteOptionsScrapeCacheIfNoCache(request);
  await cacheTwinDocument(
    request,
    answer,
    twinItem,
    twinContentState,
    twinShapedFull,
    twinArt,
    twinTitleOut,
    twinDescOut,
    registryTwin,
    twinDetectedWithAdapter,
  );
  await indexTwinDocument(request, plan, twinShapedFull, twinContentState, twinTitleOut);
  return {
    status: 200,
    via: twinVia,
    body: {
      ok: true,
      cached: false,
      ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      url: normalizedUrl,
      finalUrl: normalizedUrl,
      status: twinItem.status ?? 200,
      via: twinVia,
      extractorId: registryTwin.id,
      detected: twinDetectedWithAdapter,
      rendered: false,
      contentState: twinContentState.state,
      ...(twinContentState.reason ? { contentStateReason: twinContentState.reason } : {}),
      ...(twinArt?.contentSha256 ? { contentSha256: twinArt.contentSha256 } : {}),
      ...(twinArt?.blobSha256 ? { artifactId: twinArt.blobSha256 } : twinSet ? { artifactId: twinSet.id, artifactSet: twinSet } : {}),
      ...(twinMdArtifactId ? { markdownArtifactId: twinMdArtifactId } : {}),
      ...(twinSafeJobPosting ? { jobPosting: twinSafeJobPosting } : {}),
      ...(twinRecordsBudgeted.records !== undefined ? { records: twinRecordsBudgeted.records } : {}),
      ...(twinPaginationOut !== undefined ? { pagination: twinPaginationOut } : {}),
      ...(twinRecordsBudgeted.total !== undefined ? { total: twinRecordsBudgeted.total } : {}),
      ...(twinRecordsBudgeted.returned !== undefined ? { returned: twinRecordsBudgeted.returned } : {}),
      ...(formatted.nextCursor !== undefined ? { nextCursor: formatted.nextCursor } : {}),
      ...(stringFormats.has('markdown') ? { markdown: twinShaped.markdown } : {}),
      ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(twinShaped.markdown) } : {}),
      ...(twinSafeSummary !== undefined ? { summary: twinSafeSummary } : {}),
      ...(twinSafeProduct ? { product: twinSafeProduct } : {}),
      ...(twinRawBase64Out ? { rawBase64: twinRawBase64Out } : {}),
      ...(twinSafeJson ? { json: twinSafeJson } : {}),
      ...(twinJsonExtractionMode ? { jsonExtractionMode: twinJsonExtractionMode } : {}),
      ...(twinWarnings.length > 0 ? { warnings: twinWarnings } : {}),
      ...(stringFormats.has('links') && formatted.links ? { links: formatted.links } : {}),
      ...(twinFocused.queryFiltered ? { queryFiltered: true, chunks: twinFocused.chunks } : {}),
      ...(twinShaped.truncated
        ? {
            truncated: true,
            totalChars: twinShaped.totalChars,
            nextOffset: twinShaped.nextOffset ?? twinShaped.markdown.length,
            remainingChars: twinShaped.remainingChars ?? Math.max(0, (twinShaped.totalChars ?? 0) - (twinShaped.nextOffset ?? twinShaped.markdown.length)),
          }
        : twinRecordsBudgeted.truncated !== undefined
          ? { truncated: twinRecordsBudgeted.truncated }
          : {}),
      metadata: {
        title: twinTitleOut,
        ...(twinDescOut ? { description: twinDescOut } : {}),
        ...(twinAuthorOut ? { author: twinAuthorOut } : {}),
        ...(sanitizeScrapedTimestampField(formatted.publishedTime, 128)
          ? { publishedTime: sanitizeScrapedTimestampField(formatted.publishedTime, 128) }
          : {}),
        alternateMarkdownUrl: scrubTwinUrlSecrets(activeFetchUrl),
        contentType: twinItem.contentType ?? activeAccept,
      },
    },
  };
}

export async function buildTwinSoft404Reply(
  request: ScrapeRequest,
  registryTwin: SiteExtractorTwin,
  answer: TwinAnswer,
  twinItem: Record<string, unknown>,
): Promise<ScrapeReply> {
  const { activeTracer, isPrivateScrape, normalizedUrl } = request;
  await deleteOptionsScrapeCacheIfNoCache(request);
  setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
  return {
    status: 200,
    via: answer.via,
    body: {
      ok: true,
      cached: false,
      ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      url: normalizedUrl,
      finalUrl: normalizedUrl,
      status: typeof twinItem.status === 'number' ? twinItem.status : 200,
      via: answer.via,
      rendered: false,
      contentState: 'soft_404' as const,
      contentStateReason: 'Twin response redirected to an untrusted host or error path.',
      markdown: '',
      metadata: {
        contentType: twinItem.contentType ?? answer.accept,
      },
    },
  };
}
