/** Records, product, attributes, JSON-schema fields and summary of a page. */

import {
  extractJsonWithOptionalLlm,
  resolveLlmConfig,
  summarizeMarkdownWithOptionalLlm,
  type LlmEnvBindings,
} from '../llm';
import {
  detectPromptInjection,
  encodeBodyToRawBase64,
  extractHtmlAttributesBySelectors,
  extractStructuredProduct,
} from '../scrape-advanced';
import type { OptionalStorageBindings } from '../storage';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { extractStructuredJsonFromPageWithDiagnostics } from './html-document';
import type { PageDescription } from './page-description';
import type { PageDocuments } from './page-documents';
import type { StructuredText } from './page-extract';
import type { FetchedPage } from './page-fetch';
import type { PageOutput } from './page-output';
import { backfillProductFromRecord } from './records';
import type { ScrapeRequest } from './request';
import { countTextWords } from './text';
import type { ExtractedDocument, ScrapedImage, ScrapeReply } from './types';

/** Records and fields read from the page besides its prose. */
export interface StructuredOutput {
  /** Records from the CMS, SSR, captured-JSON or schema.org source. */
  sourceRecords: Record<string, unknown>[] | undefined;
  sourceData: Record<string, unknown> | undefined;
  product: Record<string, unknown> | null;
  attributes: { items: Array<{ selector: string; attribute: string; values: string[] }> } | undefined;
  /** What the JSON-schema extraction reads; undefined when no schema was asked for. */
  docForJson: ExtractedDocument | undefined;
  json: Record<string, unknown> | undefined;
  unmatchedJsonFields: string[];
  summary: string | undefined;
  jsonExtractionMode: 'heuristic' | 'llm' | undefined;
}

export function startStructuredOutput(): StructuredOutput {
  return {
    sourceRecords: undefined,
    sourceData: undefined,
    product: null,
    attributes: undefined,
    docForJson: undefined,
    json: undefined,
    unmatchedJsonFields: [],
    summary: undefined,
    jsonExtractionMode: undefined,
  };
}

export function extractStructuredFields(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
  about: PageDescription,
  structured: StructuredOutput,
): void {
  const { stringFormats, attributesSpec, jsonSchemaSpec } = request;
  const { resolvedTitle, resolvedDescription, resolvedLinks, resolvedImages } = about;
  const { jsonFormatted } = textFormats;
  structured.sourceRecords =
    (docs.cmsTwinDoc?.records && docs.cmsTwinDoc.records.length > 0 ? docs.cmsTwinDoc.records : undefined) ??
    (docs.ssrHydrated?.records && docs.ssrHydrated.records.length > 0 ? docs.ssrHydrated.records : undefined) ??
    (docs.cdpJsonDistilled?.records && docs.cdpJsonDistilled.records.length > 0 ? docs.cdpJsonDistilled.records : undefined) ??
    (docs.universalSchemaDoc?.records && docs.universalSchemaDoc.records.length > 0 ? docs.universalSchemaDoc.records : undefined);
  structured.sourceData =
    docs.cmsTwinDoc?.structured ??
    docs.ssrHydrated?.structured ??
    docs.cdpJsonDistilled?.structured ??
    docs.universalSchemaDoc?.structured;

  // Same precedence as the response's `records` (`cleanStructuredFields`): custom-domain Shopify / adapter records first, so
  // `product` and `json` schema fields such as `sku` can be filled from them.
  const recordsForJson = [docs.customShopifyDoc?.records, page.extracted?.records, structured.sourceRecords].find(
    (r): r is NonNullable<typeof r> => Array.isArray(r) && r.length > 0,
  );
  const recordsFromLiveTwin =
    recordsForJson !== undefined &&
    ((docs.customCommerceLiveTwin && recordsForJson === docs.customShopifyDoc?.records) ||
      (Boolean(docs.cmsTwinDoc?.records?.length) && recordsForJson === docs.cmsTwinDoc?.records));

  if (stringFormats.has('product')) {
    structured.product = extractStructuredProduct({
      rawBody: page.rawBodyStr,
      finalUrl: page.finalUrl,
      fallbackTitle: resolvedTitle,
      fallbackDescription: resolvedDescription,
    });
    if (recordsForJson?.[0]) {
      structured.product = backfillProductFromRecord(structured.product, recordsForJson[0], {
        finalUrl: page.finalUrl,
        fallbackTitle: resolvedTitle,
        fallbackDescription: resolvedDescription,
        preferRecordAvailability: recordsFromLiveTwin,
      });
    }
  }

  structured.attributes = attributesSpec && page.isHtmlBody ? extractHtmlAttributesBySelectors(page.rawBodyStr, attributesSpec) : undefined;
  structured.docForJson =
    jsonSchemaSpec
    ? {
        markdown: output.rawCleanMarkdown,
        text: output.text || output.rawCleanMarkdown,
        title: resolvedTitle,
        description: resolvedDescription,
        language: page.extracted?.language,
        canonicalUrl: page.extracted?.canonicalUrl ?? page.finalUrl,
        favicon: (typeof page.item.favicon === 'string' && page.item.favicon) || page.extracted?.favicon,
        ...(recordsForJson ? { records: recordsForJson } : {}),
        ...(recordsFromLiveTwin ? { preferRecordAvailability: true } : {}),
        links: resolvedLinks as string[],
        images: resolvedImages as ScrapedImage[],
        branding: page.extracted?.branding ?? {
          title: resolvedTitle,
          description: resolvedDescription,
          canonicalUrl: page.extracted?.canonicalUrl ?? page.finalUrl,
        },
      }
    : undefined;

  if (jsonSchemaSpec && structured.docForJson) {
    const heuristicDiag = extractStructuredJsonFromPageWithDiagnostics(page.rawBodyStr, structured.docForJson, jsonSchemaSpec.schema);
    structured.json = heuristicDiag.data;
    const pickedKeys = new Set<string>();
    if (jsonFormatted?.parsed && typeof jsonFormatted.parsed === 'object' && !Array.isArray(jsonFormatted.parsed)) {
      const srcObj = jsonFormatted.parsed as Record<string, unknown>;
      const props =
        jsonSchemaSpec.schema && typeof jsonSchemaSpec.schema.properties === 'object' && jsonSchemaSpec.schema.properties !== null
          ? Object.keys(jsonSchemaSpec.schema.properties as Record<string, unknown>)
          : Object.keys(srcObj);
      const directPicked: Record<string, unknown> = {};
      for (const k of props) {
        if (k in srcObj && srcObj[k] !== undefined) {
          directPicked[k] = srcObj[k];
          pickedKeys.add(k);
        }
      }
      structured.json = { ...structured.json, ...directPicked };
    }
    structured.unmatchedJsonFields = heuristicDiag.unmatchedFields.filter((f) => !pickedKeys.has(f));
  }
}

export async function replyIfPromptInjection(
  request: ScrapeRequest,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
  about: PageDescription,
  structured: StructuredOutput,
): Promise<ScrapeReply | null> {
  const { checkPromptInjection, normalizedUrl } = request;
  const { resolvedTitle, resolvedDescription } = about;
  if (checkPromptInjection) {
    const serializedJobPosting = output.htmlJobPosting ? JSON.stringify(output.htmlJobPosting) : '';
    const serializedCommerceRecords = docs.customShopifyDoc?.records ? JSON.stringify(docs.customShopifyDoc.records) : '';
    const serializedExtractedRecords = page.extracted?.records ? JSON.stringify(page.extracted.records) : '';
    const serializedUniversalRecords = structured.sourceRecords ? JSON.stringify(structured.sourceRecords) : '';
    const serializedUniversalStructured = structured.sourceData ? JSON.stringify(structured.sourceData) : '';
    const serializedProduct = structured.product ? JSON.stringify(structured.product) : '';
    const serializedAttributes = structured.attributes ? JSON.stringify(structured.attributes) : '';
    const serializedHeuristicJson = structured.json ? JSON.stringify(structured.json) : '';
    const mdForInjectionCheck = [
      resolvedTitle,
      resolvedDescription,
      output.rawCleanMarkdown,
      docs.rawJsonLdStringsForPiCheck,
      docs.rawSchemaOrgPiStrings,
      docs.cmsTwinDoc?.rawDecodedStringsForPiCheck,
      docs.ssrHydrated?.rawDecodedStringsForPiCheck,
      docs.cdpJsonDistilled?.rawDecodedStringsForPiCheck,
      serializedJobPosting,
      serializedCommerceRecords,
      serializedExtractedRecords,
      serializedUniversalRecords,
      serializedUniversalStructured,
      serializedProduct,
      serializedAttributes,
      serializedHeuristicJson,
    ]
      .filter(Boolean)
      .join('\n\n');
    const piCheck = detectPromptInjection({
      markdown: mdForInjectionCheck,
      ...(page.isHtmlBody || page.isOriginMarkdown ? { rawHtml: page.rawBodyStr } : {}),
    });
    if (piCheck.detected) {
      await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
      return {
        status: 403,
        via: output.via,
        body: {
          ok: false,
          url: normalizedUrl,
          finalUrl: page.finalUrl,
          error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
          message: `Prompt injection guard blocked page content (${piCheck.triggers.join(', ')})`,
          triggers: piCheck.triggers,
        },
      };
    }
  }
  return null;
}

/** Writes the summary and the JSON-schema fields with an LLM when one is configured, else by rules. Also starts the warnings. */
export async function summarizeAndExtractJson(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  output: PageOutput,
  about: PageDescription,
  structured: StructuredOutput,
): Promise<void> {
  const { stringFormats, jsonSchemaSpec, env, payload, selfHost, activeTracer, pdfParserOpts } = request;
  const { resolvedTitle } = about;
  const { rawBase64Explicit } = plan;
  const llmResolved =
    stringFormats.has('summary') || Boolean(jsonSchemaSpec)
      ? resolveLlmConfig({
          env: env as OptionalStorageBindings & LlmEnvBindings,
          requestLlm: payload.llm,
          selfHost,
        })
      : { ok: true as const, config: null };
  const activeLlmConfig = llmResolved.ok ? llmResolved.config : null;

  if (stringFormats.has('summary')) {
    const sumRes = await summarizeMarkdownWithOptionalLlm({
      markdown: output.rawCleanMarkdown.slice(0, 32_768),
      title: resolvedTitle,
      llmConfig: activeLlmConfig,
      ...(activeTracer ? { tracer: activeTracer } : {}),
    });
    structured.summary = sumRes.summary;
  }

  const wantRawBase64Out = rawBase64Explicit || (page.isPdfResponse && pdfParserOpts.skipPdfParsing);
  output.rawBase64 = page.precomputedRawBase64 ?? (wantRawBase64Out ? encodeBodyToRawBase64(page.item) : undefined);

  output.warnings = [...(page.extracted?.warnings ?? []), ...page.nodeOffloadWarnings];
  if (wantRawBase64Out && output.rawBase64 === undefined && (page.item.bodyBase64Omitted === true || page.item.bodyOmitted === true)) {
    output.warnings.push(
      'rawBase64 was requested but the body was too large to return inline (batch body budget); fetch the stored artifact instead.',
    );
  }
  if (docs.autoBrowserUnavailable && page.renderedViaOut === undefined && countTextWords(output.rawCleanMarkdown) < 50) {
    output.warnings.push(
      'Page appears to require JavaScript rendering, but no connected worker advertises browser-v1. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration or run a Docker worker with --security-opt seccomp=./deploy/seccomp/chromium-sandbox.json.',
    );
  }
  if (jsonSchemaSpec && structured.docForJson) {
    if (activeLlmConfig && (jsonSchemaSpec.prompt || jsonSchemaSpec.schema)) {
      const llmExt = await extractJsonWithOptionalLlm({
        markdown: output.rawCleanMarkdown,
        title: resolvedTitle,
        url: page.finalUrl,
        prompt: jsonSchemaSpec.prompt,
        schema: jsonSchemaSpec.schema,
        heuristicFallback: structured.json ?? {},
        llmConfig: activeLlmConfig,
        ...(activeTracer ? { tracer: activeTracer } : {}),
      });
      structured.json = llmExt.data;
      structured.jsonExtractionMode = llmExt.viaLlm ? 'llm' : 'heuristic';
      if (!llmExt.viaLlm && structured.unmatchedJsonFields.length > 0) {
        output.warnings.push(
          `Keyless heuristic schema extraction could not match [${structured.unmatchedJsonFields.join(', ')}] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction.`,
        );
      }
    } else {
      structured.jsonExtractionMode = 'heuristic';
      if (structured.unmatchedJsonFields.length > 0) {
        output.warnings.push(
          `Keyless heuristic schema extraction could not match [${structured.unmatchedJsonFields.join(', ')}] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction.`,
        );
      }
    }
  }
}
