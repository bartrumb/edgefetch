/** Links, images, title and content state of a page. */

import { selectRawBodyForContentState } from '../twin-transport';
import { classifyContentState, type ContentState } from '../waf';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { FetchPlan } from './fetch-plan';
import { isTinyOrAvatarImageUrl } from './html-document';
import {
  isSameHttpsOriginAs,
  parseLlmsTxt,
  recordCompanionMdLinksFromLlmsPayload,
  recordOriginLlmsAbsent,
} from './llms-txt';
import { extractMarkdownLinksAndImages } from './markdown';
import type { PageDocuments } from './page-documents';
import type { StructuredText } from './page-extract';
import type { FetchedPage } from './page-fetch';
import type { PageOutput } from './page-output';
import type { ScrapeRequest } from './request';
import { decodeHtmlEntities, redactPiiText, sanitizeScrapedMetadataField } from './text';
import { extractPdfTitle } from './text-formats';
import type { ScrapedImage } from './types';

async function readLlmsPayload(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<unknown> {
  const { parsedUrl, now, stringFormats, executeHubFetch, target, site, source, env } = request;
  const { retentionMode } = plan;
  let llmsPayload: unknown = page.item.llms;
  if (llmsPayload && typeof llmsPayload === 'object') {
    const rawLlmsObj = llmsPayload as Record<string, unknown>;
    if (rawLlmsObj.found === false) {
      recordOriginLlmsAbsent(parsedUrl.origin, now);
    } else {
      const allowedLlmsOrigins = new Set<string>([parsedUrl.origin.toLowerCase()]);
      try {
        const fu = new URL(page.finalUrl);
        if (fu.protocol === 'https:' && (!fu.port || fu.port === '443')) {
          allowedLlmsOrigins.add(fu.origin.toLowerCase());
        }
      } catch {
        // ignore invalid finalUrl
      }
      recordCompanionMdLinksFromLlmsPayload(llmsPayload, allowedLlmsOrigins, now);
      if (rawLlmsObj.usedCompanionMd === true && !docs.goCompanionMd) {
        llmsPayload = {
          ...rawLlmsObj,
          usedCompanionMd: Boolean(
            docs.alternateMarkdownBody &&
              typeof rawLlmsObj.companionMdUrl === 'string' &&
              docs.alternateMarkdownUrl === rawLlmsObj.companionMdUrl,
          ),
        };
      }
    }
  }
  if (!llmsPayload && stringFormats.has('llmsTxt')) {
    try {
      const llmsOriginUrl = `${parsedUrl.origin}/llms.txt`;
      const llmsRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 20,
          options: { includeBody: true, respectRobots: true, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
          requests: [{ id: 'llms-1', url: llmsOriginUrl, kind: 'text', accept: 'text/plain' }],
        }),
        site,
        `${source}:llms`,
        retentionMode ?? (env.ARTIFACTS ? 'transient' : 'off'),
        true,
      );
      if (llmsRes.status === 200) {
        const llmsReply = JSON.parse(llmsRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const llmsItem = llmsReply.results?.[0];
        const llmsFinalSameOrigin =
          typeof llmsItem?.finalUrl !== 'string' ||
          !llmsItem.finalUrl.trim() ||
          isSameHttpsOriginAs(llmsItem.finalUrl, parsedUrl.origin.toLowerCase());
        if (llmsItem?.outcome === 'ok' && typeof llmsItem.body === 'string' && llmsFinalSameOrigin) {
          const parsedLlms = parseLlmsTxt(llmsItem.body, llmsOriginUrl);
          if (parsedLlms) {
            llmsPayload = {
              found: true,
              llmsTxtUrl: llmsOriginUrl,
              ...(parsedLlms.title ? { siteTitle: parsedLlms.title } : {}),
              ...(parsedLlms.summary ? { summary: parsedLlms.summary } : {}),
              ...(parsedLlms.fullTxtUrl ? { fullTxtUrl: parsedLlms.fullTxtUrl } : {}),
              relatedLinks: parsedLlms.links.slice(0, 25),
            };
          } else {
            recordOriginLlmsAbsent(parsedUrl.origin, now);
          }
        } else {
          recordOriginLlmsAbsent(parsedUrl.origin, now);
        }
      }
    } catch {
      // Best-effort /llms.txt discovery
    }
  }
  return llmsPayload;
}

export interface PageDescription {
  resolvedTitle: string | undefined;
  resolvedDescription: string | undefined;
  resolvedLinks: string[];
  resolvedImages: ScrapedImage[];
  /** Whether the page is real content, a login wall, a soft 404 or a closed posting. */
  contentStateCheck: { state: ContentState; reason?: string };
  llmsPayload: unknown;
}

export async function describePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
  textFormats: StructuredText,
  output: PageOutput,
): Promise<PageDescription> {
  const { stringFormats, includeImages, redactPii, normalizedUrl, now } = request;
  const { feedFormatted, structuredTextFormatted } = textFormats;
  const llmsPayload = await readLlmsPayload(request, plan, page, docs);

  const baseHtmlLinks = page.extracted?.links ?? (Array.isArray(page.item.links) ? page.item.links : []);
  const cmsOrHydratedLinks =
    page.isHtmlBody && (docs.cmsTwinDoc || docs.cpscRecallDoc || docs.ssrHydrated || docs.hydratedFromUniversalSchema) && stringFormats.has('links')
      ? [...extractMarkdownLinksAndImages(output.rawCleanMarkdown, page.finalUrl, false).links, ...(docs.cpscRecallDoc?.doc.links ?? [])]
      : [];
  const resolvedLinks = page.isHtmlBody
    ? cmsOrHydratedLinks.length > 0
      ? [...new Set([...(baseHtmlLinks as string[]), ...cmsOrHydratedLinks])]
      : baseHtmlLinks
    : feedFormatted && feedFormatted.links.length > 0
      ? feedFormatted.links
      : Array.isArray(page.item.links) && page.item.links.length > 0
        ? page.item.links
        : (output.mdAssets?.links ?? page.extracted?.links ?? []);
  const resolvedImages = !includeImages
    ? []
    : page.isHtmlBody
      ? (page.extracted?.images ?? [])
      : Array.isArray(page.item.images) && page.item.images.length > 0
        ? (page.item.images as ScrapedImage[]).filter((img) => !isTinyOrAvatarImageUrl(img.url ?? '', img.alt ?? ''))
        : (output.mdAssets?.images ?? page.extracted?.images ?? []);

  const rawResolvedTitle =
    docs.customShopifyDoc?.title ||
    docs.cmsTwinDoc?.title ||
    docs.cpscRecallDoc?.doc.title ||
    docs.ssrHydrated?.title ||
    page.extracted?.title ||
    docs.universalSchemaDoc?.title ||
    structuredTextFormatted?.title ||
    output.fullShaped.frontmatterTitle ||
    output.mdAssets?.title ||
    (typeof page.item.title === 'string' && page.item.title ? decodeHtmlEntities(page.item.title) : undefined) ||
    (typeof (llmsPayload as { matchedEntry?: { title?: string } } | undefined)?.matchedEntry?.title === 'string'
      ? decodeHtmlEntities((llmsPayload as { matchedEntry: { title: string } }).matchedEntry.title)
      : undefined) ||
    (page.isPdfResponse ? extractPdfTitle(output.rawCleanMarkdown, page.finalUrl) : undefined);
  const rawResolvedDescription =
    docs.customShopifyDoc?.description ||
    docs.cmsTwinDoc?.description ||
    docs.cpscRecallDoc?.doc.description ||
    docs.ssrHydrated?.description ||
    page.extracted?.description ||
    docs.universalSchemaDoc?.description ||
    (structuredTextFormatted as { description?: string } | null)?.description ||
    output.fullShaped.frontmatterDescription ||
    output.mdAssets?.description ||
    (typeof page.item.description === 'string' && page.item.description ? decodeHtmlEntities(page.item.description) : undefined);
  const resolvedTitle = sanitizeScrapedMetadataField(
    rawResolvedTitle ? (redactPii ? redactPiiText(rawResolvedTitle) : rawResolvedTitle) : undefined,
    512,
  );
  const resolvedDescription = sanitizeScrapedMetadataField(
    rawResolvedDescription
      ? redactPii
        ? redactPiiText(rawResolvedDescription)
        : rawResolvedDescription
      : undefined,
    2_000,
  );

  const itemStatusForState = typeof page.item.status === 'number' ? page.item.status : 200;
  const rawBodyForContentState = selectRawBodyForContentState({
    rawBodyStr: page.rawBodyStr,
    contentType: page.item.contentType,
    status: itemStatusForState,
    isHtml: page.isHtmlBody,
    isPdf: page.isPdfResponse,
    isOriginMarkdown: page.isOriginMarkdown,
    isAuthoritativeAdapter: docs.isAuthoritativeAdapter,
  });
  const contentStateCheck: { state: ContentState; reason?: string } = classifyContentState({
    status: itemStatusForState,
    url: normalizedUrl,
    finalUrl: page.finalUrl,
    title: resolvedTitle,
    markdown: output.rawCleanMarkdown,
    ...(rawBodyForContentState !== undefined ? { rawHtml: rawBodyForContentState } : {}),
    rendered: Boolean(page.item.rendered === true || page.renderedViaOut !== undefined),
    ...(output.htmlJobPosting?.validThrough ? { validThrough: output.htmlJobPosting.validThrough } : {}),
    nowMs: now,
  });
  return { resolvedTitle, resolvedDescription, resolvedLinks, resolvedImages, contentStateCheck, llmsPayload };
}
