/** The reply for a page that was read. */

import { filterJsonRecordsRaw } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import { SCRAPE_PIPELINE_VERSION, writeArtifactToR2 } from '../storage';
import type { FetchPlan } from './fetch-plan';
import type { PageDescription } from './page-description';
import type { PageDocuments } from './page-documents';
import type { StructuredText } from './page-extract';
import { getItemTrace, type FetchedPage } from './page-fetch';
import type { PageOutput } from './page-output';
import type { StoredArtifacts } from './page-store';
import { redactPiiDeep, resolveScrapeMaxChars } from './records';
import type { ReplyFields } from './reply-fields';
import type { ScrapeRequest } from './request';
import type { StructuredOutput } from './structured-output';
import { redactPiiText } from './text';
import type { AdapterAttempts, ScrapeReply } from './types';

export async function attachJsonBody(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  textFormats: StructuredText,
  output: PageOutput,
  stored: StoredArtifacts,
): Promise<void> {
  const { stringFormats, redactPii, payload, env, userId, isPrivateScrape } = request;
  const { jsonFormatted, jsonRecordsFormatted } = textFormats;
  const { jsonFilterStr } = plan;
  // `formats: ["json"]` keeps a JSON response as JSON. Selection (incl. `jsonFilter`) is Go
  // `jobs.FilterJSONRecordsRaw`; here we only budget it and, when it is too big to inline, point at an artifact whose
  // raw `read_artifact` pages join back to the exact text.
  if (stringFormats.has('json')) {
    const ctIsJson = typeof page.item.contentType === 'string' && page.item.contentType.toLowerCase().includes('json');
    const rawJson =
      (ctIsJson || jsonFormatted || jsonRecordsFormatted) && page.rawBodyStr ? filterJsonRecordsRaw(page.rawBodyStr, jsonFilterStr) : null;
    if (rawJson && redactPii) rawJson.json = redactPiiText(rawJson.json);
    if (!rawJson) {
      output.warnings.push(
        'formats ["json"] applies to JSON responses only; this response is not JSON. Use { type: "json", schema } to extract JSON from a page.',
      );
    } else {
      if (jsonFilterStr && !rawJson.filterApplied) {
        output.warnings.push('jsonFilter applies to JSON record arrays only; returned the JSON body unfiltered.');
      }
      const jsonBudget = resolveScrapeMaxChars(payload);
      const counts = rawJson.totalRecords > 0 ? { recordCount: rawJson.matchedRecords, totalRecords: rawJson.totalRecords } : {};
      if (jsonBudget === undefined || rawJson.json.length <= jsonBudget) {
        output.jsonText = { jsonText: rawJson.json, ...counts };
      } else {
        let jsonArtifactId = !rawJson.filterApplied ? (stored.art?.blobSha256 ?? stored.hubRawJsonArt?.blobSha256) : undefined;
        if (!jsonArtifactId && env.ARTIFACTS && payload.ephemeral !== true) {
          try {
            jsonArtifactId = (
              await writeArtifactToR2({
                bucket: env.ARTIFACTS,
                rawBytes: new TextEncoder().encode(rawJson.json),
                retention: 'transient',
                userId,
                privateOnly: isPrivateScrape,
              })
            ).blobSha256;
          } catch {
            jsonArtifactId = undefined;
          }
        }
        output.jsonText = {
          jsonTruncated: true,
          jsonChars: rawJson.json.length,
          ...(jsonArtifactId ? { jsonArtifactId } : {}),
          ...counts,
        };
        output.warnings.push(
          jsonArtifactId
            ? `JSON (${rawJson.json.length} chars) is larger than maxChars; page it with read_artifact({ artifactId: jsonArtifactId, format: "raw" }) and join the pages.`
            : `JSON (${rawJson.json.length} chars) is larger than maxChars and could not be stored; raise maxChars or narrow jsonFilter.`,
        );
      }
    }
  }
}

export function replyIfAdapterSourceFailed(
  request: ScrapeRequest,
  adapters: AdapterAttempts,
  page: FetchedPage,
  output: PageOutput,
  fields: ReplyFields,
): ScrapeReply | null {
  const { registryTwin, registryTwinFailure } = adapters;
  const { adapterRecordsBudgeted } = fields;
  const { activeTracer, isPrivateScrape } = request;
  // The adapter's source failed and the page fallback ran instead. An empty page must not look like a success (PubMed
  // answers HTTP 203 with an empty body while Europe PMC is slow); a page with content says where it came from.
  if (registryTwin && registryTwinFailure) {
    if (!output.markdown.trim() && adapterRecordsBudgeted.records === undefined) {
      setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
      return {
        status: 503,
        via: output.via,
        body: {
          ok: false,
          success: false,
          outcome: 'adapter_unavailable',
          error: 'adapter_unavailable',
          adapter: registryTwin.id,
          extractorId: registryTwin.id,
          retryable: true,
          upstreamStatus: page.item.status ?? 200,
          message: `The ${registryTwin.id} adapter could not read its source (${registryTwinFailure}) and the page itself had no content (HTTP ${page.item.status ?? 200}); retry shortly.`,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        },
      };
    }
    output.warnings.push(
      `The ${registryTwin.id} adapter could not read its source (${registryTwinFailure}); this result is the page itself.`,
    );
  }
  return null;
}

function mergeBranding(page: FetchedPage): Record<string, unknown> {
  const base = {
    ...(page.extracted?.branding ?? {}),
    ...(page.item.branding && typeof page.item.branding === 'object' ? (page.item.branding as Record<string, unknown>) : {}),
  };
  if (Array.isArray(base.fonts)) {
    const cleanFonts = base.fonts
      .filter((f): f is string => typeof f === 'string')
      .map((f) => f.trim().replace(/^["']|["']$/g, ''))
      .filter(
        (f) =>
          f &&
          !/^var\s*\(/i.test(f) &&
          !/^(sans-serif|serif|monospace|cursive|fantasy|inherit|initial|unset|revert|system-ui|ui-sans-serif|ui-serif|ui-monospace|-apple-system|blinkmacsystemfont)$/i.test(
            f,
          ),
      );
    if (cleanFonts.length > 0) base.fonts = [...new Set(cleanFonts)];
    else delete base.fonts;
  }
  return base;
}

export function buildScrapeReply(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
  about: PageDescription,
  structured: StructuredOutput,
  stored: StoredArtifacts,
  fields: ReplyFields,
): ScrapeReply {
  const { isPrivateScrape, normalizedUrl, stringFormats, redactPii, changeTrackingSpec, activeTracer } = request;
  const { resolvedTitle, contentStateCheck, resolvedLinks, resolvedImages, llmsPayload, resolvedDescription } = about;
  const {
    redirectAnalysis,
    extractorIdOut,
    hasDetectedOut,
    detectedWithAdapter,
    resolvedRendered,
    resolvedWordCount,
    resolvedFavicon,
    resolvedContentType,
    safeHtmlJobPosting,
    safeUniversalStructuredOut,
    adapterRecordsBudgeted,
    adapterPaginationOut,
    adapterNextCursorOut,
    safeSummaryOut,
    safeProductOut,
    safeAttributesOut,
    actionOutputsObj,
    safeStructuredJsonOut,
    computedChanges,
    resolvedAuthor,
    resolvedPublishedTime,
    resolvedModifiedTime,
    resolvedSiteName,
  } = fields;
  const { jsonRecordsFormatted } = textFormats;
  const finalItemTrace = getItemTrace(page.item);
  const out: Record<string, unknown> = {
    ok: true,
    cached: false,
    ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
    pipelineVersion: SCRAPE_PIPELINE_VERSION,
    url: normalizedUrl,
    finalUrl: page.finalUrl,
    ...(resolvedTitle ? { title: resolvedTitle } : {}),
    ...(docs.safeCanonicalUrl && docs.safeCanonicalUrl !== page.finalUrl ? { canonicalUrl: docs.safeCanonicalUrl } : {}),
    ...(docs.crossOriginCanonical ? { crossOriginCanonical: true } : {}),
    ...(redirectAnalysis.redirected ? redirectAnalysis : {}),
    status: page.item.status ?? 200,
    via: output.via,
    ...(finalItemTrace ? { trace: finalItemTrace } : {}),
    ...(page.item.extractedOnNode === true ? { extractedOnNode: true } : {}),
    ...(extractorIdOut ? { extractorId: extractorIdOut } : {}),
    ...(hasDetectedOut && detectedWithAdapter ? { detected: detectedWithAdapter } : {}),
    contentState: contentStateCheck.state,
    ...(contentStateCheck.reason ? { contentStateReason: contentStateCheck.reason } : {}),
    ...(output.contentSource ? { contentSource: output.contentSource } : {}),
    rendered: resolvedRendered,
    ...(page.renderedViaOut ? { renderedVia: page.renderedViaOut } : {}),
    ...(resolvedWordCount !== undefined ? { wordCount: resolvedWordCount } : {}),
    ...(resolvedFavicon ? { favicon: resolvedFavicon } : {}),
    ...(resolvedContentType ? { contentType: resolvedContentType } : {}),
    ...(output.warnings.length > 0 ? { warnings: output.warnings } : {}),
    ...(safeHtmlJobPosting ? { jobPosting: safeHtmlJobPosting } : {}),
    ...(safeUniversalStructuredOut ? { structured: safeUniversalStructuredOut } : {}),
    ...(adapterRecordsBudgeted.records !== undefined ? { records: adapterRecordsBudgeted.records } : {}),
    ...(adapterPaginationOut !== undefined ? { pagination: adapterPaginationOut } : {}),
    ...(adapterRecordsBudgeted.total !== undefined ? { total: adapterRecordsBudgeted.total } : {}),
    ...(adapterRecordsBudgeted.returned !== undefined ? { returned: adapterRecordsBudgeted.returned } : {}),
    ...(adapterRecordsBudgeted.truncated !== undefined ? { truncated: adapterRecordsBudgeted.truncated } : {}),
    ...(adapterNextCursorOut !== undefined ? { nextCursor: adapterNextCursorOut } : {}),
    ...((stored.art ?? stored.hubRawJsonArt)?.contentSha256 ? { contentSha256: (stored.art ?? stored.hubRawJsonArt)!.contentSha256 } : {}),
    ...((stored.art ?? stored.hubRawJsonArt)?.blobSha256 ? { artifactId: (stored.art ?? stored.hubRawJsonArt)!.blobSha256 } : {}),
    ...(stored.markdownArtifactId ? { markdownArtifactId: stored.markdownArtifactId } : {}),
    ...(stringFormats.has('markdown') ? { markdown: output.markdown } : {}),
    ...(stringFormats.has('text') ? { text: output.text } : {}),
    ...(safeSummaryOut !== undefined ? { summary: safeSummaryOut } : {}),
    ...(safeProductOut ? { product: safeProductOut } : {}),
    ...(safeAttributesOut ? { attributes: safeAttributesOut } : {}),
    ...(output.rawBase64 ? { rawBase64: output.rawBase64 } : {}),
    ...(output.pdfPages ? { pages: output.pdfPages } : {}),
    ...(actionOutputsObj && Object.keys(actionOutputsObj).length > 0 ? { actions: actionOutputsObj } : {}),
    ...(output.jsonText ?? {}),
    ...(output.focused.queryFiltered
      ? { queryFiltered: true, chunks: redactPii ? redactPiiDeep(output.focused.chunks) : output.focused.chunks }
      : jsonRecordsFormatted && !output.jsonText
        ? {
            chunks: redactPii ? redactPiiDeep(jsonRecordsFormatted.chunks) : jsonRecordsFormatted.chunks,
            recordCount: jsonRecordsFormatted.matchedRecords,
            totalRecords: jsonRecordsFormatted.totalRecords,
          }
        : {}),
    ...(output.shaped.truncated || (output.textBudgetCut && stringFormats.has('text'))
      ? (() => {
          // One coordinate system: sanitized-output chars (what `read_artifact` serves for `markdownArtifactId`).
          // Raw input length (e.g. a 2-4 MiB origin-markdown body) is only reported as `sourceChars`.
          const effTotal = output.shaped.totalChars ?? output.markdown.length;
          const effNext = output.shaped.nextOffset ?? output.markdown.length;
          return {
            truncated: true,
            totalChars: effTotal,
            nextOffset: effNext,
            remainingChars: output.shaped.remainingChars ?? Math.max(0, effTotal - effNext),
            ...(output.shaped.sourceTruncated ? { sourceTruncated: true, sourceChars: output.shaped.sourceChars } : {}),
          };
        })()
      : adapterRecordsBudgeted.truncated === true
        ? { truncated: true }
        : {}),
    ...(stringFormats.has('rawHtml') || stringFormats.has('html') ? { rawHtml: page.rawBodyStr, html: page.rawBodyStr } : {}),
    ...(stringFormats.has('links') ? { links: resolvedLinks } : {}),
    ...(stringFormats.has('images') ? { images: resolvedImages } : {}),
    ...(stringFormats.has('branding')
      ? {
          branding: mergeBranding(page),
        }
      : {}),
    ...(safeStructuredJsonOut ? { json: safeStructuredJsonOut } : {}),
    ...(structured.jsonExtractionMode ? { jsonExtractionMode: structured.jsonExtractionMode } : {}),
    ...(typeof page.item.screenshotBase64 === 'string' && page.item.screenshotBase64
      ? {
          screenshotBase64: page.item.screenshotBase64,
          screenshot: `data:image/png;base64,${page.item.screenshotBase64}`,
          ...(stored.screenshotArtifactMeta ?? {}),
        }
      : {}),
    ...(output.pdfEngine ? { pdfEngine: output.pdfEngine } : {}),
    ...(output.ocrReport ? { ocr: output.ocrReport } : {}),
    ...(computedChanges
      ? {
          changes: computedChanges,
          ...(changeTrackingSpec
            ? {
                changeTracking: {
                  changeStatus: computedChanges.status,
                  ...(changeTrackingSpec.tag ? { tag: changeTrackingSpec.tag } : {}),
                  ...(computedChanges.diffPreview ? { diff: { text: computedChanges.diffPreview } } : {}),
                },
              }
            : {}),
        }
      : {}),
    ...(llmsPayload ? { llms: llmsPayload, ...(stringFormats.has('llmsTxt') ? { llmsTxt: llmsPayload } : {}) } : {}),
    metadata: {
      ...(resolvedTitle ? { title: resolvedTitle } : {}),
      ...(resolvedDescription ? { description: resolvedDescription } : {}),
      ...(resolvedAuthor ? { author: resolvedAuthor } : {}),
      ...(resolvedPublishedTime ? { publishedTime: resolvedPublishedTime } : {}),
      ...(resolvedModifiedTime ? { modifiedTime: resolvedModifiedTime } : {}),
      ...(resolvedSiteName ? { siteName: resolvedSiteName } : {}),
      ...(resolvedWordCount !== undefined ? { wordCount: resolvedWordCount } : {}),
      ...(page.extracted?.language ? { language: page.extracted.language } : {}),
      ...(resolvedFavicon ? { favicon: resolvedFavicon } : {}),
      ...((docs.safeCanonicalUrl ?? page.extracted?.canonicalUrl) ? { canonicalUrl: docs.safeCanonicalUrl ?? page.extracted?.canonicalUrl } : {}),
      ...(docs.crossOriginCanonical ? { crossOriginCanonical: true } : {}),
      ...(docs.alternateMarkdownUrl ? { alternateMarkdownUrl: docs.alternateMarkdownUrl } : {}),
      ...(output.contentSource ? { contentSource: output.contentSource } : {}),
      ...(resolvedContentType ? { contentType: resolvedContentType } : {}),
      ...(resolvedRendered || typeof page.item.blockedTrackers === 'number'
        ? { blockedTrackers: typeof page.item.blockedTrackers === 'number' ? page.item.blockedTrackers : 0 }
        : {}),
    },
  };

  if ((resolvedRendered || typeof page.item.blockedTrackers === 'number') && activeTracer) {
    setActiveSpanAttribute(
      'browser.blocked_trackers',
      typeof page.item.blockedTrackers === 'number' && Number.isFinite(page.item.blockedTrackers)
        ? Math.max(0, Math.floor(page.item.blockedTrackers))
        : 0,
      activeTracer,
    );
  }

  return { status: 200, via: output.via, body: out };
}
