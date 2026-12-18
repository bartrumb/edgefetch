/** HTML to document extraction (Go WASM) and the helpers that read facts straight from page HTML. */

import { resolveAdapterPolicyForUrl } from '../adapter-policy';
import { setActiveSpanAttribute } from '../otel';
import { sliceToPolicyMaxFetchBytes } from '../twin-transport';
import { callCoreWasm, callCoreWasmRaw } from '../wasm-bridge';
import type { BrandingProfile, ExtractedDocument, ScrapedImage } from './types';

export function extractHtmlDocument(
  rawHtml: string,
  options:
    | {
        baseUrl?: string;
        onlyMainContent?: boolean;
        redactPii?: boolean;
        includeImages?: boolean;
        includeTags?: readonly string[];
        excludeTags?: readonly string[];
        /** Strip hidden subtrees even with `onlyMainContent: false` (Go `StripHiddenSubtrees`). */
        stripHiddenSubtrees?: boolean;
      }
    | string = {},
): ExtractedDocument {
  const optsObj =
    typeof options === 'string'
      ? { baseUrl: options }
      : typeof options === 'object' && options !== null
        ? options
        : {};
  const {
    baseUrl,
    onlyMainContent = true,
    redactPii = false,
    includeImages = true,
    includeTags,
    excludeTags,
    stripHiddenSubtrees = false,
  } = optsObj;

  let boundedRawHtml = String(rawHtml ?? '');
  if (baseUrl && boundedRawHtml.length > 1_048_576) {
    boundedRawHtml = sliceToPolicyMaxFetchBytes(boundedRawHtml, resolveAdapterPolicyForUrl(baseUrl).maxFetchBytes);
  }

  const rawDoc = callCoreWasmRaw<{
    doc: {
      title?: string;
      description?: string;
      author?: string;
      publishedTime?: string;
      modifiedTime?: string;
      siteName?: string;
      wordCount?: number;
      language?: string;
      canonicalUrl?: string;
      markdownAlternateUrl?: string;
      favicon?: string;
      extractorId?: string;
      records?: Array<Record<string, unknown>>;
      total?: number;
      returned?: number;
      truncated?: boolean;
      nextCursor?: string;
      inertiaHydrated?: boolean;
      unhydratedCsrShell?: boolean;
      authoritative?: boolean;
      skipOverlayEnrichment?: boolean;
      markdown?: string;
      text?: string;
      links?: string[];
      images?: ScrapedImage[];
      branding?: BrandingProfile;
    };
  }>(
    'extract_html_full',
    {
      ...(baseUrl ? { baseUrl } : {}),
      onlyMainContent: Boolean(onlyMainContent),
      includeImages: Boolean(includeImages),
      ...(includeTags && includeTags.length > 0 ? { includeTags: [...includeTags] } : {}),
      ...(excludeTags && excludeTags.length > 0 ? { excludeTags: [...excludeTags] } : {}),
      redactPii: Boolean(redactPii),
      ...(stripHiddenSubtrees ? { stripHiddenSubtrees: true } : {}),
    },
    boundedRawHtml,
  ).doc;

  if (rawDoc.extractorId) {
    setActiveSpanAttribute('edgefetch.adapter_id', rawDoc.extractorId);
  }

  return {
    ...(rawDoc.title ? { title: rawDoc.title } : {}),
    ...(rawDoc.description ? { description: rawDoc.description } : {}),
    ...(rawDoc.author ? { author: rawDoc.author } : {}),
    ...(rawDoc.publishedTime ? { publishedTime: rawDoc.publishedTime } : {}),
    ...(rawDoc.modifiedTime ? { modifiedTime: rawDoc.modifiedTime } : {}),
    ...(rawDoc.siteName ? { siteName: rawDoc.siteName } : {}),
    ...(rawDoc.wordCount && rawDoc.wordCount > 0 ? { wordCount: rawDoc.wordCount } : {}),
    ...(rawDoc.language ? { language: rawDoc.language } : {}),
    ...(rawDoc.canonicalUrl ? { canonicalUrl: rawDoc.canonicalUrl } : {}),
    ...(rawDoc.markdownAlternateUrl ? { markdownAlternateUrl: rawDoc.markdownAlternateUrl } : {}),
    ...(rawDoc.favicon ? { favicon: rawDoc.favicon } : {}),
    ...(rawDoc.extractorId ? { extractorId: rawDoc.extractorId } : {}),
    ...(rawDoc.records !== undefined ? { records: rawDoc.records } : {}),
    ...(rawDoc.total !== undefined ? { total: rawDoc.total } : {}),
    ...(rawDoc.returned !== undefined ? { returned: rawDoc.returned } : {}),
    ...(rawDoc.truncated ? { truncated: true } : {}),
    ...(rawDoc.nextCursor ? { nextCursor: rawDoc.nextCursor } : {}),
    ...(rawDoc.inertiaHydrated ? { inertiaHydrated: true } : {}),
    ...(rawDoc.unhydratedCsrShell ? { unhydratedCsrShell: true } : {}),
    ...(rawDoc.authoritative ? { authoritative: true } : {}),
    ...(rawDoc.skipOverlayEnrichment ? { skipOverlayEnrichment: true } : {}),
    markdown: rawDoc.markdown ?? '',
    text: rawDoc.text ?? '',
    links: rawDoc.links ?? [],
    images: rawDoc.images ?? [],
    branding: rawDoc.branding ?? {},
  };
}

export function formatInertiaPagePropsToMarkdown(
  inertiaObj: Record<string, unknown>,
  baseUrl?: string,
  _htmlToMd?: (frag: string, base?: string) => { markdown: string; links: string[] },
): { title?: string; description?: string; markdown: string } | null {
  if (!inertiaObj || typeof inertiaObj !== 'object') return null;
  const doc = callCoreWasm<{ doc: { title?: string; description?: string; markdown: string } | null }>(
    'format_payload',
    { kind: 'inertia_props', props: inertiaObj, url: baseUrl ?? '' },
  ).doc;
  if (!doc || !doc.markdown) return null;
  return {
    ...(doc.title ? { title: doc.title } : {}),
    ...(doc.description ? { description: doc.description } : {}),
    markdown: doc.markdown,
  };
}

export function extractStructuredJsonFromPageWithDiagnostics(
  rawHtml: string,
  doc: ExtractedDocument,
  schema?: Record<string, unknown>,
): { data: Record<string, unknown>; unmatchedFields: string[]; warnings: string[] } {
  const normalizedDoc =
    typeof (doc as unknown) === 'string'
      ? { markdown: String(doc), text: String(doc), links: [], images: [], branding: {} }
      : doc && typeof doc === 'object'
        ? doc
        : { markdown: '', text: '', links: [], images: [], branding: {} };
  const res = callCoreWasm<{
    result: Record<string, unknown>;
    matchedFields?: string[];
    unfilledFields?: string[];
  }>('extract_structured_json', {
    rawHtml: String(rawHtml ?? ''),
    doc: normalizedDoc,
    ...(schema ? { schema } : {}),
  });
  const unmatchedFields = res.unfilledFields ?? [];
  const warnings: string[] = [];
  if (unmatchedFields.length > 0) {
    warnings.push(
      `Keyless heuristic schema extraction could not match [${unmatchedFields.join(', ')}] from page structure; use the 'agent' tool (BYO-LLM) or configure an LLM provider for semantic JSON-Schema extraction.`,
    );
  }
  return { data: res.result ?? {}, unmatchedFields, warnings };
}

export function extractStructuredJsonFromPage(
  rawHtml: string,
  doc: ExtractedDocument,
  schema?: Record<string, unknown>,
): Record<string, unknown> {
  return extractStructuredJsonFromPageWithDiagnostics(rawHtml, doc, schema).data;
}

export function defaultFaviconForUrl(urlStr: string): string | undefined {
  try {
    const u = new URL(urlStr);
    return `${u.origin}/favicon.ico`;
  } catch {
    return undefined;
  }
}

function isLazyPlaceholderImageUrl(urlStr: string): boolean {
  const trimmed = urlStr.trim();
  if (!trimmed || trimmed.startsWith('data:')) return true;
  return /(?:^|[/_-])placeholder(?:[-_]{1,2}[a-z0-9_-]+)?\.(?:png|gif|svg|webp|jpe?g|avif)(?:$|[?#])/i.test(trimmed);
}

export function isTinyOrAvatarImageUrl(urlStr: string, alt = ''): boolean {
  if (isLazyPlaceholderImageUrl(urlStr)) return true;
  if (/\b(avatar|gravatar|author[-_]?photo|author[-_]?image|1x1|pixel|spacer)\b/i.test(`${alt} ${urlStr}`)) {
    return true;
  }
  const dimMatches = [...urlStr.matchAll(/[?&](?:w|width|h|height)=(\d{1,4})\b/gi)];
  for (const m of dimMatches) {
    const dim = Number(m[1]);
    if (Number.isFinite(dim) && dim > 0 && dim <= 4) return true;
  }
  return false;
}

export function extractYouTubeWatchMetadataFromHtml(
  rawHtml: string,
): { title: string; author?: string; description?: string; markdown: string } | null {
  if (!rawHtml || !rawHtml.includes('"videoDetails"')) return null;
  const meta = callCoreWasm<{
    meta: { title?: string; author?: string; description?: string; markdown?: string } | null;
  }>('extract_youtube', { rawHtml, url: '', includeTranscript: false }).meta;
  if (!meta || !meta.title || !meta.markdown) return null;
  return {
    title: meta.title,
    ...(meta.author ? { author: meta.author } : {}),
    ...(meta.description ? { description: meta.description } : {}),
    markdown: meta.markdown,
  };
}

export function extractYouTubeTranscriptFromHtml(rawHtml: string): string {
  if (!rawHtml) return '';
  return callCoreWasm<{ transcript?: string }>('extract_youtube', {
    rawHtml,
    url: '',
    includeTranscript: true,
  }).transcript ?? '';
}
