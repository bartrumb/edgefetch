// Test support: not part of the Worker.
import {
  type CatalogRecord,
  type HtmlExtractContext,
  type PostFetchSiteResult,
  type HtmlFragmentConverter,
  type TwinFormattedDoc,
} from '../../../src/extractors/types';
import { callCoreWasm, callCoreWasmRaw } from '../../../src/wasm-bridge';

export function sanitizeCommerceField(raw: unknown, maxLen = 400): string {
  return typeof raw === 'string' ? (callCoreWasm<{ out: string }>('commerce_sanitize_field', { raw, maxLen }).out ?? '') : '';
}

export function sanitizeCommerceTimestamp(raw: unknown, maxLen = 96): string | null {
  return typeof raw === 'string' ? (callCoreWasm<{ out: string | null }>('commerce_sanitize_timestamp', { raw, maxLen }).out ?? null) : null;
}

export function normalizePublicCommerceImageUrl(raw: unknown): string | null {
  return typeof raw === 'string' ? (callCoreWasm<{ url: string | null }>('commerce_normalize_image_url', { raw }).url ?? null) : null;
}

export function normalizeShopifyProductRecord(
  rawProd: Record<string, unknown>,
  originStr: string,
  opts?: { currency?: string | null; fields?: 'full' | 'lean'; isAjaxJs?: boolean; ajaxVariantsById?: Map<string, Record<string, unknown>>; maxImages?: number; maxVariants?: number },
): CatalogRecord | null {
  const wireOpts = opts && {
    ...(opts.currency ? { currency: opts.currency } : {}),
    ...(opts.fields ? { fields: opts.fields } : {}),
    ...(opts.isAjaxJs !== undefined ? { isAjaxJs: opts.isAjaxJs } : {}),
    ...(opts.ajaxVariantsById ? { ajaxVariantsById: Object.fromEntries(opts.ajaxVariantsById) } : {}),
    ...(opts.maxImages !== undefined ? { maxImages: opts.maxImages } : {}),
    ...(opts.maxVariants !== undefined ? { maxVariants: opts.maxVariants } : {}),
  };
  return callCoreWasm<{ record: CatalogRecord | null }>('commerce_normalize_shopify_record', { rawProd, origin: String(originStr ?? ''), opts: wireOpts }).record ?? null;
}

export function extractShopifyProductHtml(ctx: HtmlExtractContext, extractorId = 'shopify'): PostFetchSiteResult | null {
  const loose = ctx as unknown as { html?: string; currentMarkdown?: string };
  const meta = {
    url: String(ctx.url),
    currentMarkdown: String(ctx.currentMd ?? loose.currentMarkdown ?? '').slice(0, 32_768),
    extractorId,
  };
  return callCoreWasmRaw<{ result: PostFetchSiteResult | null }>('commerce_extract_shopify_html', meta, String(ctx.rawHtml ?? loose.html ?? '')).result ?? null;
}

export function normalizeWooCommerceProductRecord(
  rawProd: Record<string, unknown>,
  originStr: string,
  opts?: { fields?: 'full' | 'lean'; maxImages?: number; maxVariants?: number },
): CatalogRecord | null {
  return callCoreWasm<{ record: CatalogRecord | null }>('commerce_normalize_woocommerce_record', { rawProd, origin: String(originStr ?? ''), opts }).record ?? null;
}

export function formatWcStoreApiProductTwin(rawBody: string, origUrl: string, _htmlToMd: HtmlFragmentConverter): TwinFormattedDoc | null {
  return callCoreWasmRaw<{ doc: TwinFormattedDoc | null }>('commerce_format_wc_product', { origUrl: String(origUrl ?? '') }, String(rawBody ?? '')).doc ?? null;
}

export function extractWooCommerceProductHtml(ctx: HtmlExtractContext, extractorId = 'woocommerce'): PostFetchSiteResult | null {
  const loose = ctx as unknown as { html?: string; currentMarkdown?: string };
  const meta = {
    url: String(ctx.url),
    currentMarkdown: String(ctx.currentMd ?? loose.currentMarkdown ?? '').slice(0, 32_768),
    extractorId,
  };
  return callCoreWasmRaw<{ result: PostFetchSiteResult | null }>('commerce_extract_woocommerce_html', meta, String(ctx.rawHtml ?? loose.html ?? '')).result ?? null;
}
