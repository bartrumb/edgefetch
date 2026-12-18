/** Shop pages: reads the product or collection from the platform's own JSON instead of the HTML. */

import {
  enrichShopifyProductFromJson,
  enrichWooCommerceProductFromStoreApi,
  extractShopifyCurrencyFromHtml,
  extractWooCommerceCatalogHtml,
  formatMagento2RenderInfoJson,
  formatSfccProductVariationJson,
  formatShopifyProductsFeedTwin,
  formatSquarespaceCommerceJson,
  formatWcStoreApiListTwin,
  isMagento2HtmlOrHeaders,
  isSfccDemandwareHtmlOrHeaders,
  isShopifyHtmlOrHeaders,
  isSquarespaceCommerceHtmlOrHeaders,
  isWooCommerceHtmlOrHeaders,
  resolveCustomDomainShopifyCollectionTwinUrl,
  resolveCustomDomainShopifyProductTwinUrl,
  resolveCustomDomainWooCommerceCatalogTwinUrl,
  resolveCustomDomainWooCommerceProductTwinUrl,
  resolveMagento2RenderInfoTwinUrl,
  resolveSfccProductVariationTwinUrl,
  resolveSquarespaceCommerceTwinUrl,
  responseCurrency,
} from '../extractors/registry';
import { resolveAndFetchPlatformCompanionTwin } from '../extractors/twin-companions';
import { isTrustedTwinRedirectUrl, wireItemHeaders } from '../twin-transport';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { FetchPlan } from './fetch-plan';
import type { PageDocuments } from './page-documents';
import { readItemHeaders, type FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';

async function fetchCommerceTwinBody(
  request: ScrapeRequest,
  plan: FetchPlan,
  epUrl: string,
  tag: string,
  trustAdapterId?: string,
  onReply?: (item: Record<string, unknown>) => void,
): Promise<string> {
  const { executeHubFetch, target, site, source, selfHost } = request;
  const { retentionMode, collectionId } = plan;
  const epRes = await executeHubFetch(
    target,
    JSON.stringify({
      maxSeconds: 25,
      options: {
        includeBody: true,
        respectRobots: true,
        maxBytes: MAX_WASM_INPUT_BYTES,
        maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
      },
      requests: [{ id: tag, url: epUrl, kind: 'json', accept: 'application/json' }],
    }),
    site,
    `${source}:${tag}`,
    retentionMode,
    true,
    collectionId,
  );
  if (epRes.status !== 200) return '';
  const epParsed = JSON.parse(epRes.bodyText) as { results?: Array<Record<string, unknown>> };
  const epItem = epParsed.results?.[0];
  if (!epItem || !isTrustedTwinRedirectUrl(trustAdapterId, epUrl, epItem, selfHost)) return '';
  if (epItem.outcome === 'ok') onReply?.(epItem);
  return epItem.outcome === 'ok' && typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64'
    ? epItem.body
    : '';
}

async function readShopifyPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { htmlFragToMd } = plan;
  const htmlCurrency = extractShopifyCurrencyFromHtml(page.rawBodyStr);
  // Price the twin in the currency its own response was served in (Shopify's cart_currency, reported by the node);
  // the page's currency is the fallback for a node that does not report it.
  let twinCurrency: string | null = null;
  const noteTwinCurrency = (reply: Record<string, unknown>) => {
    twinCurrency ??= responseCurrency(wireItemHeaders(reply));
  };
  const shopTwin = resolveCustomDomainShopifyProductTwinUrl(page.finalUrl);
  if (shopTwin) {
    try {
      const jsonBody = await fetchCommerceTwinBody(request, plan, shopTwin.jsonUrl, 'shopify-product-json', undefined, noteTwinCurrency);
      if (jsonBody.trim()) {
        let needsJsEnrich = true;
        try {
          const parsedJ = JSON.parse(jsonBody) as {
            product?: { variants?: Array<Record<string, unknown>> };
            variants?: Array<Record<string, unknown>>;
          };
          const firstVar = (parsedJ.product?.variants ?? parsedJ.variants)?.[0];
          if (firstVar && typeof firstVar.available === 'boolean') {
            needsJsEnrich = false;
          }
        } catch {
          needsJsEnrich = false;
        }
        const jsBody = needsJsEnrich
          ? await fetchCommerceTwinBody(request, plan, shopTwin.jsUrl, 'shopify-product-js', undefined).catch(() => '')
          : '';
        docs.customShopifyDoc = enrichShopifyProductFromJson({
          rawJson: jsonBody,
          productUrl: page.finalUrl,
          htmlToMd: htmlFragToMd,
          currency: twinCurrency ?? htmlCurrency,
          ...(jsBody.trim() ? { ajaxJsBody: jsBody } : {}),
        });
        if (docs.customShopifyDoc) {
          docs.customCommerceId = 'shopify';
          docs.customCommerceLiveTwin = true;
        }
      } else {
        const jsBody = await fetchCommerceTwinBody(request, plan, shopTwin.jsUrl, 'shopify-product-js', undefined, noteTwinCurrency).catch(() => '');
        if (jsBody.trim()) {
          docs.customShopifyDoc = enrichShopifyProductFromJson({
            rawJson: jsBody,
            productUrl: page.finalUrl,
            htmlToMd: htmlFragToMd,
            currency: twinCurrency ?? htmlCurrency,
            isAjaxJs: true,
          });
          if (docs.customShopifyDoc) {
            docs.customCommerceId = 'shopify';
            docs.customCommerceLiveTwin = true;
          }
        }
      }
    } catch {
      // Gracefully keep standard HTML / JSON-LD extraction if .json / .js endpoints fail.
    }
  } else {
    const shopColTwin = resolveCustomDomainShopifyCollectionTwinUrl(page.finalUrl);
    if (shopColTwin) {
      try {
        const jsonBody = await fetchCommerceTwinBody(request, plan, shopColTwin.jsonUrl, 'shopify-collection-json', undefined, noteTwinCurrency);
        if (jsonBody.trim()) {
          const formattedCol = formatShopifyProductsFeedTwin(jsonBody, page.finalUrl, {
            twinUrl: shopColTwin.jsonUrl,
            currency: twinCurrency ?? htmlCurrency,
          });
          if (formattedCol && Array.isArray(formattedCol.records) && formattedCol.records.length > 0) {
            docs.customShopifyDoc = formattedCol;
            docs.customCommerceId = 'shopify';
            docs.customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Fail open to standard HTML extraction on 404/robots/empty.
      }
    }
  }
}

async function readWooCommercePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { htmlFragToMd } = plan;
  const wooTwin = resolveCustomDomainWooCommerceProductTwinUrl(page.finalUrl);
  if (wooTwin) {
    try {
      const wcJsonBody = await fetchCommerceTwinBody(request, plan, wooTwin.storeApiUrl, 'woocommerce-product-json', undefined);
      if (wcJsonBody.trim()) {
        docs.customShopifyDoc = enrichWooCommerceProductFromStoreApi({
          rawJson: wcJsonBody,
          productUrl: page.finalUrl,
          slug: wooTwin.slug,
          htmlToMd: htmlFragToMd,
          ...(page.extracted?.markdown ? { fallbackBodyMd: page.extracted.markdown } : {}),
        });
        if (docs.customShopifyDoc) {
          docs.customCommerceId = 'woocommerce';
          docs.customCommerceLiveTwin = true;
        }
      }
    } catch {
      // Gracefully keep standard HTML extraction if WooCommerce Store API is disabled or unreachable.
    }
  } else {
    const wooCatTwin = resolveCustomDomainWooCommerceCatalogTwinUrl(page.finalUrl);
    if (wooCatTwin) {
      try {
        const wcListBody = await fetchCommerceTwinBody(request, plan, wooCatTwin.storeApiUrl, 'woocommerce-catalog-json', undefined);
        if (wcListBody.trim()) {
          const formattedList = formatWcStoreApiListTwin(wcListBody, page.finalUrl, wooCatTwin.storeApiUrl);
          if (formattedList && Array.isArray(formattedList.records) && formattedList.records.length > 0) {
            docs.customShopifyDoc = formattedList;
            docs.customCommerceId = 'woocommerce';
            docs.customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Fail open to HTML catalog fallback below.
      }
      if (!docs.customShopifyDoc && docs.prelimUrlObj) {
        const catHtmlRes = extractWooCommerceCatalogHtml(
          {
            url: docs.prelimUrlObj,
            baseUrl: page.finalUrl,
            host: docs.prelimHostLower,
            path: docs.prelimUrlObj.pathname,
            parts: docs.prelimUrlObj.pathname.split('/').filter(Boolean),
            rawHtml: page.rawBodyStr,
            currentMd: page.extracted?.markdown ?? '',
            htmlToMd: htmlFragToMd,
          },
          'woocommerce',
        );
        if (catHtmlRes && catHtmlRes.markdown.trim()) {
          docs.customShopifyDoc = {
            title: catHtmlRes.title ?? '',
            ...(catHtmlRes.description ? { description: catHtmlRes.description } : {}),
            markdown: catHtmlRes.markdown,
            ...(catHtmlRes.links ? { links: catHtmlRes.links } : {}),
            ...(catHtmlRes.records ? { records: catHtmlRes.records } : {}),
          };
          docs.customCommerceId = 'woocommerce';
        }
      }
    }
  }
}

async function readSquarespacePage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const sqTwinUrl = resolveSquarespaceCommerceTwinUrl(page.finalUrl);
  if (sqTwinUrl) {
    try {
      const sqJsonBody = await fetchCommerceTwinBody(request, plan, sqTwinUrl, 'squarespace-json', undefined);
      if (sqJsonBody.trim()) {
        const sqDoc = formatSquarespaceCommerceJson(sqJsonBody, page.finalUrl);
        if (sqDoc && sqDoc.markdown.trim()) {
          docs.customShopifyDoc = sqDoc;
          docs.customCommerceId = 'squarespace-commerce';
          docs.customCommerceLiveTwin = true;
        }
      }
    } catch {
      // Fail open cleanly to squarespace_html / SSR hydration.
    }
  }
}

async function readSfccPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const sfccTwin = resolveSfccProductVariationTwinUrl(page.finalUrl, page.rawBodyStr);
  if (sfccTwin) {
    try {
      const sfccJsonBody = await fetchCommerceTwinBody(request, plan, sfccTwin.variationUrl, 'sfcc-variation-json', undefined);
      if (sfccJsonBody.trim()) {
        const sfccDoc = formatSfccProductVariationJson(sfccJsonBody, page.finalUrl, page.rawBodyStr, page.extracted?.markdown ?? '');
        if (sfccDoc && sfccDoc.markdown.trim()) {
          docs.customShopifyDoc = sfccDoc;
          docs.customCommerceId = 'sfcc-demandware';
          docs.customCommerceLiveTwin = true;
        }
      }
    } catch {
      // Fail open cleanly to sfcc_html geometry/JSON-LD extraction.
    }
  }
}

async function readMagentoPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const firstRec = page.extracted?.records?.[0] as Record<string, unknown> | undefined;
  const firstVars = Array.isArray(firstRec?.variants) ? (firstRec.variants as Array<Record<string, unknown>>) : [];
  const hasRichInlineSwatches =
    page.extracted?.extractorId === 'shopware-magento' &&
    (firstVars.length > 1 || (firstVars.length === 1 && typeof firstVars[0]?.price === 'number'));
  if (!hasRichInlineSwatches) {
    const magTwinUrl = resolveMagento2RenderInfoTwinUrl(page.finalUrl, page.rawBodyStr);
    if (magTwinUrl) {
      try {
        const magJsonBody = await fetchCommerceTwinBody(request, plan, magTwinUrl, 'magento2-render-info', undefined);
        if (magJsonBody.trim()) {
          const magDoc = formatMagento2RenderInfoJson(magJsonBody, page.finalUrl, page.rawBodyStr);
          if (magDoc && magDoc.markdown.trim()) {
            docs.customShopifyDoc = magDoc;
            docs.customCommerceId = 'shopware-magento';
            docs.customCommerceLiveTwin = true;
          }
        }
      } catch {
        // Fail open cleanly to shopware_magento_html.
      }
    }
  }
}

export async function readShopPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  docs: PageDocuments,
): Promise<void> {
  const { detectOnlyJsonLdOnly, hasCustomContentScoping, needsDomForTwin, allowPageKeyTwins, selfHost } = request;
  const { effectiveRenderMode, fetchBoundedTwin } = plan;
  // Custom-Domain Commerce Enrichment (Shopify, WooCommerce, Squarespace, SFCC/Demandware, Magento 2):
  // when an HTML page matches platform structural markers, politely fetch bounded same-origin JSON/Store API
  // companions via `executeHubFetch` (respectRobots + MAX_WASM_INPUT_BYTES + strict redirect trust), failing open to HTML.
  const isPlainShopPage =
    !docs.isAuthoritativeAdapter &&
    !docs.skipOverlayEnrichment &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    docs.prelimHostLower !== '';
  if (
    isPlainShopPage &&
    !docs.prelimHostLower.endsWith('.myshopify.com') &&
    isShopifyHtmlOrHeaders(page.rawBodyStr, readItemHeaders(page))
  ) {
    await readShopifyPage(request, plan, page, docs);
  } else if (
    isPlainShopPage &&
    isWooCommerceHtmlOrHeaders(page.rawBodyStr, readItemHeaders(page))
  ) {
    await readWooCommercePage(request, plan, page, docs);
  } else if (
    isPlainShopPage &&
    isSquarespaceCommerceHtmlOrHeaders(page.rawBodyStr, readItemHeaders(page))
  ) {
    await readSquarespacePage(request, plan, page, docs);
  } else if (
    isPlainShopPage &&
    isSfccDemandwareHtmlOrHeaders(page.rawBodyStr, readItemHeaders(page))
  ) {
    await readSfccPage(request, plan, page, docs);
  } else if (
    isPlainShopPage &&
    isMagento2HtmlOrHeaders(page.rawBodyStr, readItemHeaders(page))
  ) {
    await readMagentoPage(request, plan, page, docs);
  } else if (
    !docs.isAuthoritativeAdapter &&
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    page.isHtmlBody &&
    !page.isPdfResponse &&
    docs.prelimHostLower &&
    effectiveRenderMode !== 'always' &&
    !needsDomForTwin
  ) {
    const platformComp = await resolveAndFetchPlatformCompanionTwin({
      finalUrl: page.finalUrl,
      rawHtml: page.rawBodyStr,
      allowPageKeyTwins,
      headers: readItemHeaders(page),
      selfHost,
      existingExtractorId: page.extracted?.extractorId,
      fetchBoundedTwin,
    });
    if (platformComp) {
      docs.customShopifyDoc = platformComp.doc;
      docs.customCommerceId = platformComp.extractorId;
      docs.customCommerceLiveTwin = true;
      docs.platformCompanionUrl = platformComp.twinUrl;
    }
  }
}
