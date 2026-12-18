/** Builds the page's Markdown and text from the best source, then sanitizes and shapes them. */

import { missingSchemaHeaderMarkdown } from '../extractors/schema-org';
import {
  extractJobPostingJsonLd,
  formatJobPostingHeaderMarkdown,
  isThinScriptedPage,
  type StructuredJobPosting,
} from '../jobs';
import { resolveValidatedFinalUrl } from '../overflow';
import { MAX_HTML_SCAN_CHARS } from '../safe-input';
import { splitPdfPagesAndMarkers } from '../scrape-advanced';
import { rankChunksInMemory } from '../search-index';
import { isEligibleForExternalSpaFallback, tryExternalSpaFallback } from '../spa-fallback';
import { classifyContentState, hasExternalOrWidgetIframeLinear } from '../waf';
import type { FetchPlan } from './fetch-plan';
import { extractHtmlDocument } from './html-document';
import {
  applyQueryFocus,
  computeMarkdownBudgetWithRecords,
  extractMarkdownLinksAndImages,
  finalizeScrapedMarkdown,
  sliceMarkdownWithOffsetAndMaxChars,
  type ShapedMarkdown,
} from './markdown';
import type { PageDocuments } from './page-documents';
import type { StructuredText } from './page-extract';
import type { FetchedPage } from './page-fetch';
import { runPdfOcrFallback, type PdfOcrContainerReply } from './pdf';
import type { ScrapeRequest } from './request';
import {
  boundToSanitizerBudget,
  countTextWords,
  decodeHtmlEntities,
  redactPiiText,
  redactPiiTextReportingCut,
  sanitizeScrapedTextOut,
} from './text';
import type { AdapterAttempts, ScrapedImage } from './types';

/** The page's Markdown and text, as the assembly, rescue and shaping steps change them. */
export interface PageOutput {
  markdown: string;
  text: string;
  via: string;
  pdfEngine: string | undefined;
  ocrReport: PdfOcrContainerReply['ocr'] | undefined;
  contentSource: 'origin-markdown' | 'meta-description' | 'ssr-hydration' | undefined;
  /** The schema.org JobPosting in the HTML. */
  htmlJobPosting: StructuredJobPosting | null;
  /** The whole sanitized document, before `query` and `maxChars`. */
  fullShaped: ShapedMarkdown;
  /** The Markdown that is stored, indexed and described: `fullShaped` after redaction. */
  rawCleanMarkdown: string;
  /** Redaction or the sanitizer budget cut `text`, so the reply must say it is truncated. */
  textBudgetCut: boolean;
  mdAssets: { links: string[]; images: ScrapedImage[]; title?: string; description?: string } | undefined;
  prelimTitle: string | undefined;
  focused: ReturnType<typeof applyQueryFocus>;
  /** The part of the document that fits the reply. */
  shaped: ShapedMarkdown;
  pdfPages: string[] | undefined;
  fullMarkedPdfMarkdown: string | undefined;
  rawBase64: string | undefined;
  /** Reply fields for `formats: ["json"]`. */
  jsonText: Record<string, unknown> | undefined;
  warnings: string[];
}

export function startPageOutput(page: FetchedPage): PageOutput {
  return {
    markdown: '',
    text: '',
    via: page.fetchResUsed.via,
    pdfEngine: undefined,
    ocrReport: undefined,
    contentSource: undefined,
    htmlJobPosting: null,
    fullShaped: { markdown: '' },
    rawCleanMarkdown: '',
    textBudgetCut: false,
    mdAssets: undefined,
    prelimTitle: undefined,
    focused: { markdown: '', chunks: [], queryFiltered: false },
    shaped: { markdown: '' },
    pdfPages: undefined,
    fullMarkedPdfMarkdown: undefined,
    rawBase64: undefined,
    jsonText: undefined,
    warnings: [],
  };
}

/** Picks the best source for the Markdown and the text, and adds the facts the prose leaves out. */
export function assembleMarkdown(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
): void {
  const { hasCustomContentScoping, onlyMainContent, includeTags, excludeTags, redactPii, includeImages } = request;
  const {
    structuredTextFormatted,
    feedFormatted,
    vcardFormatted,
    icsFormatted,
    jsonRecordsFormatted,
    jsonFormatted,
    csvFormatted,
    patchFormatted,
    sourceCodeFormatted,
  } = textFormats;
  // Surface the key facts (pay, workplace, location) of a schema.org `JobPosting` at the top.
  output.htmlJobPosting =
    !docs.isAuthoritativeAdapter && !hasCustomContentScoping && page.isHtmlBody
      ? extractJobPostingJsonLd(page.rawBodyStr, page.finalUrl, page.extracted?.markdown ?? '')
      : null;

  output.markdown =
    page.isOriginMarkdown
    ? page.originMarkdownBody
    : docs.alternateMarkdownBody ||
      docs.customShopifyDoc?.markdown ||
      docs.cmsTwinDoc?.markdown ||
      docs.cpscRecallDoc?.doc.markdown ||
      docs.ssrHydrated?.markdown ||
      (docs.hydratedFromUniversalSchema ? docs.universalSchemaDoc?.markdown : undefined) ||
      structuredTextFormatted?.markdown ||
      (page.isHtmlBody ? page.extracted?.markdown : undefined) ||
      // Node-supplied Markdown for an HTML body comes from a legacy extractor that can leak script text and hidden
      // (display:none) content; when the hub's own HTML extraction is empty, never fall back to it for HTML bodies.
      (!page.isHtmlBody && typeof page.item.markdown === 'string' && page.item.markdown) ||
      page.extracted?.markdown ||
      (page.isHtmlBody ? '' : page.rawBodyStr);
  // A browser-rendered DOM whose content lives entirely in header/aside/footer (small app shells) yields no main
  // content. Rather than return nothing, re-extract that rendered DOM with the hub's own extractor without main-content
  // stripping (scripts and hidden subtrees are still removed). Static HTML keeps the meta-description fallback, since
  // its non-main content is usually just navigation.
  if (
    page.isHtmlBody &&
    !output.markdown.trim() &&
    (page.item.rendered === true || page.renderedViaOut !== undefined) &&
    onlyMainContent &&
    includeTags.length === 0 &&
    excludeTags.length === 0
  ) {
    const fullPage = extractHtmlDocument(page.rawBodyStr, { baseUrl: page.finalUrl, onlyMainContent: false, stripHiddenSubtrees: true, redactPii, includeImages });
    if (fullPage.markdown.trim()) output.markdown = fullPage.markdown;
  }
  if (docs.cdpJsonDistilled?.markdown && countTextWords(output.markdown) < 80 && !docs.alternateMarkdownBody && !docs.customShopifyDoc) {
    output.markdown = [output.markdown.trim(), docs.cdpJsonDistilled.markdown].filter(Boolean).join('\n\n');
  } else if (
    docs.universalSchemaDoc?.headerMarkdown &&
    !docs.hydratedFromUniversalSchema &&
    !output.htmlJobPosting &&
    page.isHtmlBody &&
    !docs.alternateMarkdownBody &&
    !docs.customShopifyDoc &&
    !docs.cmsTwinDoc &&
    // A Go `schema-*` adapter already rendered these JSON-LD fields as its own card; prepending the universal header
    // again would duplicate Category / Operating System bullets.
    !page.extracted?.extractorId?.startsWith('schema-') &&
    // Page text that the core added below a short adapter card does not make the card itself any longer.
    countTextWords(output.markdown.split('\n\n## Page Text\n', 1)[0]!) < 60
  ) {
    const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(output.markdown.trim());
    const schemaHeader = missingSchemaHeaderMarkdown(docs.universalSchemaDoc.headerMarkdown, output.markdown);
    output.markdown =
      topHeadingMatch
      ? [topHeadingMatch[1], schemaHeader, topHeadingMatch[2]].filter(Boolean).join('\n\n')
      : [docs.universalSchemaDoc.title ? `# ${docs.universalSchemaDoc.title}` : '', schemaHeader, output.markdown.trim()]
          .filter(Boolean)
          .join('\n\n');
  }
  if (output.htmlJobPosting && page.isHtmlBody && !docs.alternateMarkdownBody && !docs.customShopifyDoc) {
    const jpHeader = formatJobPostingHeaderMarkdown(output.htmlJobPosting, output.markdown);
    if (jpHeader && !/\*\*Compensation\*\*:/.test(output.markdown.slice(0, 400))) {
      const topHeadingMatch = /^(#\s+[^\n]+)\n+([\s\S]*)$/.exec(output.markdown.trim());
      output.markdown =
        topHeadingMatch
        ? `${topHeadingMatch[1]}\n\n${jpHeader}\n\n${topHeadingMatch[2]}`
        : `# ${output.htmlJobPosting.title}\n\n${jpHeader}\n\n${output.markdown}`;
    }
  }
  output.text =
    page.isOriginMarkdown
    ? page.originMarkdownBody
    : docs.alternateMarkdownBody ||
      docs.customShopifyDoc?.markdown ||
      docs.cmsTwinDoc?.markdown ||
      docs.cpscRecallDoc?.doc.markdown ||
      docs.ssrHydrated?.markdown ||
      (docs.hydratedFromUniversalSchema ? docs.universalSchemaDoc?.markdown : undefined) ||
      (docs.cdpJsonDistilled?.markdown && countTextWords(page.extracted?.text ?? '') < 80 ? output.markdown : undefined) ||
      feedFormatted?.markdown ||
      vcardFormatted?.markdown ||
      icsFormatted?.markdown ||
      jsonRecordsFormatted?.markdown ||
      (jsonFormatted || csvFormatted || patchFormatted || sourceCodeFormatted ? page.rawBodyStr : undefined) ||
      (page.isHtmlBody ? page.extracted?.text : undefined) ||
      (typeof page.item.text === 'string' && page.item.text) ||
      page.extracted?.text ||
      '';
  output.via = page.fetchResUsed.via;
  output.pdfEngine = typeof page.item.pdfEngine === 'string' ? page.item.pdfEngine : undefined;
  output.contentSource =
    page.isOriginMarkdown
    ? 'origin-markdown'
    : docs.ssrHydrated
      ? 'ssr-hydration'
      : undefined;
}

export async function ocrScannedPdf(request: ScrapeRequest, page: FetchedPage, output: PageOutput): Promise<void> {
  const {
    ocrMode,
    hasPdfOcr,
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
  } = request;
  // Automatic PDF OCR fallback when Poppler `pdftotext` returns empty / scanned-image output (<100 non-whitespace chars).
  if (ocrMode === 'auto' && hasPdfOcr && page.isPdfResponse && output.markdown.replace(/\s+/g, '').length < 100) {
    const autoOcr = await runPdfOcrFallback({
      url: page.finalUrl,
      ocrParam: 'auto',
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
    if (autoOcr.ok && autoOcr.markdown.replace(/\s+/g, '').length > output.markdown.replace(/\s+/g, '').length) {
      output.markdown = autoOcr.markdown;
      output.text = autoOcr.markdown;
      output.via = autoOcr.via;
      output.pdfEngine = autoOcr.pdfEngine;
      output.ocrReport = autoOcr.ocr;
    }
  }
}

export function sanitizeMarkdown(request: ScrapeRequest, page: FetchedPage, output: PageOutput): void {
  const { redactPii, includeImages } = request;
  const preSanitizeMarkdownChars = output.markdown.length;
  let preSanitizeRedactCut = false;
  if (redactPii) {
    const mdRedacted = redactPiiTextReportingCut(output.markdown);
    output.markdown = mdRedacted.text;
    preSanitizeRedactCut = mdRedacted.cut;
    const textRedacted = redactPiiTextReportingCut(output.text);
    output.text = textRedacted.text;
    output.textBudgetCut = textRedacted.cut;
  }
  output.fullShaped = finalizeScrapedMarkdown(output.markdown, {
    isPdf: page.isPdfResponse,
    includeImages,
    maxChars: undefined,
    baseUrl: page.finalUrl,
    preserveOriginMarkdown: page.isOriginMarkdown,
  });
  if (page.isOriginMarkdown && output.fullShaped.frontmatterTitle && output.fullShaped.markdown && !/^#[ \t]+\S/m.test(output.fullShaped.markdown)) {
    output.fullShaped = {
      ...output.fullShaped,
      markdown: `# ${output.fullShaped.frontmatterTitle}\n\n${output.fullShaped.markdown}`,
    };
  }
  const boundedCleanMd = boundToSanitizerBudget(redactPii ? redactPiiText(output.fullShaped.markdown) : output.fullShaped.markdown);
  output.rawCleanMarkdown = boundedCleanMd.text;
  if (boundedCleanMd.cut || preSanitizeRedactCut || output.fullShaped.truncated) {
    // Any cut so far (redaction input cut, sanitizer budget, post-redaction growth) is a truncation of the whole
    // document; totals are in sanitized-output chars, i.e. the stored Markdown artifact `read_artifact` pages over.
    output.fullShaped = {
      ...output.fullShaped,
      ...(boundedCleanMd.cut ? { markdown: output.rawCleanMarkdown } : {}),
      truncated: true,
      totalChars: output.rawCleanMarkdown.length,
      nextOffset: output.rawCleanMarkdown.length,
      remainingChars: 0,
      sourceTruncated: true,
      sourceChars: output.fullShaped.sourceChars ?? preSanitizeMarkdownChars,
    };
  }
  output.mdAssets = !page.isHtmlBody && !page.isPdfResponse ? extractMarkdownLinksAndImages(output.rawCleanMarkdown, page.finalUrl, includeImages) : undefined;
}

export function rescueFromMetaDescription(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
): void {
  const { hasCustomContentScoping, redactPii, includeImages } = request;
  // When extracted HTML Markdown has < 50 words and `<meta name="description">` / `og:description`
  // holds substantive text (>= 40 words and > 2x the extracted body), rescue `metadata.description` with `contentSource: "meta-description"`.
  const prelimDescription = page.extracted?.description || (typeof page.item.description === 'string' && page.item.description ? decodeHtmlEntities(page.item.description) : undefined);
  output.prelimTitle = page.extracted?.title || (typeof page.item.title === 'string' && page.item.title ? decodeHtmlEntities(page.item.title) : undefined);
  const bodyWordsBeforeRescue = countTextWords(output.rawCleanMarkdown);
  const metaDescWords = prelimDescription ? countTextWords(prelimDescription) : 0;
  if (
    !docs.isAuthoritativeAdapter &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !docs.ssrHydrated &&
    !page.extracted?.unhydratedCsrShell &&
    bodyWordsBeforeRescue < 50 &&
    prelimDescription &&
    metaDescWords >= 18 &&
    metaDescWords > bodyWordsBeforeRescue * 2
  ) {
    const cleanDesc = redactPii ? redactPiiText(prelimDescription) : prelimDescription;
    const cleanTitle = output.prelimTitle ? (redactPii ? redactPiiText(output.prelimTitle) : output.prelimTitle) : '';
    const rescuedMd = [cleanTitle ? `# ${cleanTitle}` : '', cleanDesc].filter(Boolean).join('\n\n');
    output.fullShaped = finalizeScrapedMarkdown(rescuedMd, {
      isPdf: false,
      includeImages,
      maxChars: undefined,
      baseUrl: page.finalUrl,
    });
    output.rawCleanMarkdown = output.fullShaped.markdown;
    output.text = cleanDesc;
    output.contentSource = 'meta-description';
  }
}

export async function rescueWithSpaRenderer(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
): Promise<void> {
  const { registryTwin } = adapters;
  const { effectiveRenderMode } = plan;
  const {
    now,
    hostAdapterPolicy,
    spaFallbackMode,
    env,
    onlyMainContent,
    waitForMsOpt,
    waitSelectorOpt,
    payload,
    selfHost,
    activeTracer,
    redactPii,
    includeImages,
  } = request;
  // External SPA renderer (Crawl4AI / Firecrawl) when a `200 OK` `<script>` or external-iframe SPA shell remained thin (`< 50` words)
  // even after SSR hydration + local browser attempt, provided there is no WAF challenge, login wall, soft-404, or closed posting.
  const isThinIframeShellAfterLocal =
    !docs.isAuthoritativeAdapter && page.isHtmlBody && !docs.customShopifyDoc && countTextWords(output.rawCleanMarkdown) < 50 && hasExternalOrWidgetIframeLinear(page.rawBodyStr).found;
  if (
    !docs.isAuthoritativeAdapter &&
    registryTwin?.id !== 'walmart' &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    !docs.customShopifyDoc &&
    !docs.ssrHydrated &&
    !docs.ytWatchStaticMeta &&
    page.extracted?.extractorId !== 'nfpa' &&
    effectiveRenderMode !== 'off' &&
    countTextWords(output.rawCleanMarkdown) < 50 &&
    (isThinScriptedPage(page.rawBodyStr, output.rawCleanMarkdown) || isThinIframeShellAfterLocal)
  ) {
    const preState = classifyContentState({
      status: typeof page.item.status === 'number' ? page.item.status : 200,
      title: output.prelimTitle,
      markdown: output.rawCleanMarkdown,
      rawHtml: page.rawBodyStr,
      rendered: Boolean(page.item.rendered === true || page.renderedViaOut !== undefined),
      nowMs: now,
    });
    const strictRobotsBlocksSpa3 =
      hostAdapterPolicy.strictRobots === true &&
      (spaFallbackMode === 'auto' || page.item.status === 403);
    if (
      !strictRobotsBlocksSpa3 &&
      isEligibleForExternalSpaFallback({
        mode: spaFallbackMode,
        outcome: 'ok',
        status: page.item.status ?? 200,
        waf: null,
        contentState: preState.state === 'empty_shell' ? 'active' : preState.state,
        isThinSpa200: true,
      })
    ) {
      const spaOut = await tryExternalSpaFallback({
        url: page.finalUrl,
        env,
        mode: spaFallbackMode,
        robotsAlreadyVerified: true,
        onlyMainContent,
        waitForMs: waitForMsOpt,
        waitSelector: waitSelectorOpt,
        noCache: Boolean(payload.noCache),
        ...(selfHost ? { selfHost } : {}),
        ...(activeTracer ? { tracer: activeTracer } : {}),
      });
      if (spaOut && countTextWords(spaOut.markdown) > countTextWords(output.rawCleanMarkdown)) {
        const safeSpaFinalUrl = resolveValidatedFinalUrl(spaOut.finalUrl, page.finalUrl, selfHost);
        const cleanSpaMd = redactPii ? redactPiiText(spaOut.markdown) : spaOut.markdown;
        output.fullShaped = finalizeScrapedMarkdown(cleanSpaMd, {
          isPdf: false,
          includeImages,
          maxChars: undefined,
          baseUrl: safeSpaFinalUrl,
        });
        output.rawCleanMarkdown = output.fullShaped.markdown;
        output.text = output.rawCleanMarkdown;
        page.finalUrl = safeSpaFinalUrl;
        output.via = spaOut.via;
        page.renderedViaOut = spaOut.provider;
        output.contentSource = undefined;
      }
    }
  }
}

/** Cuts the document down to `query` and `maxChars`. */
export function shapeForReply(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
): void {
  const { jsonRecordsFormatted } = textFormats;
  const { focusQuery, maxChars, stringFormats, includeImages } = request;
  // When `query` is combined with a JSON record array, rank the per-record chunks directly so fields never bleed across records.
  output.focused =
    jsonRecordsFormatted && focusQuery
      ? (() => {
          const ranked = rankChunksInMemory(jsonRecordsFormatted.chunks, focusQuery, 5);
          if (ranked.length === 0) return { markdown: output.rawCleanMarkdown, chunks: [], queryFiltered: false };
          return {
            markdown: [...ranked]
              .sort((a, b) => a.ordinal - b.ordinal)
              .map((c) => c.text)
              .join('\n\n---\n\n'),
            chunks: ranked,
            queryFiltered: true,
          };
        })()
      : applyQueryFocus(focusQuery, output.rawCleanMarkdown);
  const earlyRecordsForBudget =
    docs.customShopifyDoc?.records ??
    page.extracted?.records ??
    (docs.cmsTwinDoc?.records && docs.cmsTwinDoc.records.length > 0 ? docs.cmsTwinDoc.records : undefined) ??
    (docs.ssrHydrated?.records && docs.ssrHydrated.records.length > 0 ? docs.ssrHydrated.records : undefined) ??
    (docs.cdpJsonDistilled?.records && docs.cdpJsonDistilled.records.length > 0 ? docs.cdpJsonDistilled.records : undefined) ??
    (docs.universalSchemaDoc?.records && docs.universalSchemaDoc.records.length > 0 ? docs.universalSchemaDoc.records : undefined);
  const effectiveOutMaxCharsRaw =
    maxChars ?? (page.originMdCapTruncated && output.rawCleanMarkdown.length > MAX_HTML_SCAN_CHARS ? MAX_HTML_SCAN_CHARS : undefined);
  const effectiveOutMaxChars = computeMarkdownBudgetWithRecords(
    effectiveOutMaxCharsRaw,
    stringFormats,
    output.focused.queryFiltered ? output.focused.markdown.length : output.rawCleanMarkdown.length,
    earlyRecordsForBudget,
  );
  output.shaped =
    output.focused.queryFiltered
    ? finalizeScrapedMarkdown(output.focused.markdown, {
        isPdf: false,
        includeImages,
        maxChars: effectiveOutMaxChars,
        baseUrl: page.finalUrl,
        preserveOriginMarkdown: page.isOriginMarkdown,
      })
    : effectiveOutMaxChars !== undefined
      ? (() => {
          // Page the already-sanitized document directly (same fence-safe slicer `read_artifact` uses), so
          // `nextOffset` / `totalChars` are offsets into exactly the Markdown stored as the `md:` artifact.
          const slice = sliceMarkdownWithOffsetAndMaxChars(output.rawCleanMarkdown, 0, effectiveOutMaxChars);
          if (slice.truncated) {
            return {
              markdown: slice.markdown,
              truncated: true,
              totalChars: slice.totalChars,
              nextOffset: slice.nextOffset ?? slice.totalChars,
              remainingChars: slice.remainingChars,
              ...(output.fullShaped.sourceTruncated ? { sourceTruncated: true, sourceChars: output.fullShaped.sourceChars } : {}),
            };
          }
          return { ...output.fullShaped, markdown: slice.markdown };
        })()
      : output.fullShaped;
  output.markdown = output.shaped.markdown;
  if (stringFormats.has('text') && !page.isOriginMarkdown && !docs.hydratedFromJobPostingJsonLd) {
    const boundedText = boundToSanitizerBudget(output.text);
    output.text = boundedText.text;
    output.textBudgetCut = output.textBudgetCut || boundedText.cut;
  }
  output.text =
    !stringFormats.has('text')
    ? output.markdown
    : sanitizeScrapedTextOut(page.isOriginMarkdown || docs.hydratedFromJobPostingJsonLd ? output.markdown : output.text);
}

export function splitPdfPages(request: ScrapeRequest, page: FetchedPage, output: PageOutput): void {
  const { pdfParserOpts, includeImages, maxChars } = request;
  if (page.isPdfResponse && (pdfParserOpts.includePagesArray || pdfParserOpts.includePageMarkers)) {
    const rawPdfSource = typeof page.item.markdown === 'string' && page.item.markdown ? page.item.markdown : output.rawCleanMarkdown;
    const splitPdf = splitPdfPagesAndMarkers(rawPdfSource, pdfParserOpts.includePageMarkers);
    if (pdfParserOpts.includePagesArray) {
      output.pdfPages = splitPdf.pages;
    }
    if (pdfParserOpts.includePageMarkers && splitPdf.markedMarkdown) {
      const markedFull = finalizeScrapedMarkdown(splitPdf.markedMarkdown, {
        isPdf: true,
        includeImages,
        baseUrl: page.finalUrl,
        allowPdfPageMarkers: true,
      });
      output.fullMarkedPdfMarkdown = markedFull.markdown;
      output.markdown = finalizeScrapedMarkdown(splitPdf.markedMarkdown, {
        isPdf: true,
        includeImages,
        maxChars,
        baseUrl: page.finalUrl,
        allowPdfPageMarkers: true,
      }).markdown;
    }
  }
}
