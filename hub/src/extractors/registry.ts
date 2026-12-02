/**
 * Modular Site Adapter Registry (`SCRAPE_PIPELINE_VERSION = 21`).
 *
 *  - O(1) exact-domain lookup (`Map<hostname, SiteAdapter[]>`) + suffix/prefix wildcard matchers +
 *    universal multi-domain platform engines (Socrata, Shopify, ArcGIS, Discourse, Mastodon, MediaWiki, Jibe/RMK).
 *  - Enforces strict `https://` SSRF-safe twin URL validation before returning any `SiteExtractorTwin`.
 *  - Exposes `listRegisteredAdapters()` for `GET /v1/extractors` and automated fixture testing.
 */

import { runAdapterSyncInBulkhead } from '../adapter-sandbox';
import {
  enrichShopifyProductFromJson,
  enrichWooCommerceProductFromStoreApi,
  extractBigCommerceHtml,
  extractMagento2ProductHtml,
  extractSfccProductHtml,
  extractShopifyCurrencyFromHtml,
  extractShopware6ProductHtml,
  extractSquarespaceCommerceHtml,
  extractWooCommerceCatalogHtml,
  formatBigCommerceXmlSitemap,
  formatMagento2RenderInfoJson,
  formatSfccProductVariationJson,
  formatShopifyProductsFeedTwin,
  formatSquarespaceCommerceJson,
  formatWcStoreApiListTwin,
  isBigCommerceHtmlOrHeaders,
  isMagento2HtmlOrHeaders,
  isSfccDemandwareHtmlOrHeaders,
  isShopifyHtmlOrHeaders,
  isShopware6HtmlOrHeaders,
  isSquarespaceCommerceHtmlOrHeaders,
  isWooCommerceHtmlOrHeaders,
  normalizeShopifyProductRecord,
  normalizeWooCommerceProductRecord,
  resolveCustomDomainShopifyCollectionTwinUrl,
  resolveCustomDomainShopifyProductTwinUrl,
  resolveCustomDomainWooCommerceCatalogTwinUrl,
  resolveCustomDomainWooCommerceProductTwinUrl,
  resolveMagento2RenderInfoTwinUrl,
  resolveSfccProductVariationTwinUrl,
  resolveSquarespaceCommerceTwinUrl,
} from './commerce-engine';
import {
  buildAdapterFromValidatedManifest,
  DECLARATIVE_SITE_ADAPTERS,
  resolveBuiltInDeclarativeTwinFast,
  type DeclarativeAdapterManifest,
} from './declarative';
import type {
  AdapterCatalogEntry,
  AdapterCategory,
  CatalogRecord,
  CatalogSpec,
  CatalogVariantRecord,
  HtmlFragmentConverter,
  PaginationInfo,
  PostFetchSiteResult,
  SiteAdapter,
  SiteExtractorTwin,
  TwinFormattedDoc,
} from './types';
import { formatYamlFrontmatterCard, unescapeHrefUrl } from './utils';

export { defineAdapter } from './types';
export type {
  AdapterCatalogEntry,
  AdapterCategory,
  CatalogRecord,
  CatalogSpec,
  CatalogVariantRecord,
  HtmlFragmentConverter,
  PaginationInfo,
  PostFetchSiteResult,
  SiteAdapter,
  SiteExtractorTwin,
  TwinFormattedDoc,
};
export {
  enrichShopifyProductFromJson,
  enrichWooCommerceProductFromStoreApi,
  extractBigCommerceHtml,
  extractMagento2ProductHtml,
  extractSfccProductHtml,
  extractShopifyCurrencyFromHtml,
  extractShopware6ProductHtml,
  extractSquarespaceCommerceHtml,
  extractWooCommerceCatalogHtml,
  formatBigCommerceXmlSitemap,
  formatMagento2RenderInfoJson,
  formatSfccProductVariationJson,
  formatShopifyProductsFeedTwin,
  formatSquarespaceCommerceJson,
  formatWcStoreApiListTwin,
  formatYamlFrontmatterCard,
  isBigCommerceHtmlOrHeaders,
  isMagento2HtmlOrHeaders,
  isSfccDemandwareHtmlOrHeaders,
  isShopifyHtmlOrHeaders,
  isShopware6HtmlOrHeaders,
  isSquarespaceCommerceHtmlOrHeaders,
  isWooCommerceHtmlOrHeaders,
  normalizeShopifyProductRecord,
  normalizeWooCommerceProductRecord,
  resolveCustomDomainShopifyCollectionTwinUrl,
  resolveCustomDomainShopifyProductTwinUrl,
  resolveCustomDomainWooCommerceCatalogTwinUrl,
  resolveCustomDomainWooCommerceProductTwinUrl,
  resolveMagento2RenderInfoTwinUrl,
  resolveSfccProductVariationTwinUrl,
  resolveSquarespaceCommerceTwinUrl,
  unescapeHrefUrl,
};

interface WildcardRule {
  kind: 'suffix' | 'prefix' | 'infix';
  prefix?: string;
  suffix?: string;
  adapter: SiteAdapter;
}

class AdapterRegistryIndex {
  readonly all: SiteAdapter[] = [];
  readonly byExactHost = new Map<string, SiteAdapter[]>();
  readonly wildcards: WildcardRule[] = [];
  readonly universalEngines: SiteAdapter[] = [];

  constructor(adapters: readonly SiteAdapter[]) {
    for (const a of adapters) {
      this.register(a);
    }
  }

  register(adapter: SiteAdapter): void {
    this.all.push(adapter);
    for (const rawPattern of adapter.domains) {
      const pat = rawPattern.trim().toLowerCase();
      if (!pat) continue;
      if (pat.startsWith('*.') && !pat.slice(2).includes('*')) {
        this.wildcards.push({ kind: 'suffix', suffix: pat.slice(1), adapter }); // `.stackexchange.com`
      } else if (pat.endsWith('.*') && !pat.slice(0, -2).includes('*')) {
        this.wildcards.push({ kind: 'prefix', prefix: pat.slice(0, -1), adapter }); // `gitlab.`
      } else if (pat.includes('*')) {
        const [pre, suf] = pat.split('*', 2);
        this.wildcards.push({ kind: 'infix', prefix: pre ?? '', suffix: suf ?? '', adapter });
      } else {
        const bucket = this.byExactHost.get(pat);
        if (bucket) {
          if (!bucket.includes(adapter)) bucket.push(adapter);
        } else {
          this.byExactHost.set(pat, [adapter]);
        }
      }
    }
    if (adapter.universalEngine) {
      this.universalEngines.push(adapter);
    }
  }

  explicitCandidatesForHost(host: string): SiteAdapter[] {
    const seen = new Set<SiteAdapter>();
    const out: SiteAdapter[] = [];
    const push = (a: SiteAdapter) => {
      if (!seen.has(a)) {
        seen.add(a);
        out.push(a);
      }
    };

    const exact = this.byExactHost.get(host);
    if (exact) {
      for (const a of exact) push(a);
    }
    for (const w of this.wildcards) {
      if (w.kind === 'suffix' && w.suffix && host.endsWith(w.suffix) && host.length > w.suffix.length) {
        push(w.adapter);
      } else if (w.kind === 'prefix' && w.prefix && host.startsWith(w.prefix) && host.length > w.prefix.length) {
        push(w.adapter);
      } else if (w.kind === 'infix' && host.startsWith(w.prefix ?? '') && host.endsWith(w.suffix ?? '')) {
        push(w.adapter);
      }
    }
    return out;
  }

  candidatesForHost(host: string): SiteAdapter[] {
    const out = this.explicitCandidatesForHost(host);
    const seen = new Set<SiteAdapter>(out);
    for (const u of this.universalEngines) {
      if (!seen.has(u)) {
        seen.add(u);
        out.push(u);
      }
    }
    return out;
  }

  replaceAll(adapters: readonly SiteAdapter[]): void {
    this.all.length = 0;
    this.byExactHost.clear();
    this.wildcards.length = 0;
    this.universalEngines.length = 0;
    for (const a of adapters) {
      this.register(a);
    }
  }
}

const ALL_REGISTERED_ADAPTERS: SiteAdapter[] = [...DECLARATIVE_SITE_ADAPTERS];

const DEFAULT_INDEX = new AdapterRegistryIndex(ALL_REGISTERED_ADAPTERS);
const tempAdapters: SiteAdapter[] = [];

/** Looks up a registered declarative `SiteAdapter` by exact `id`, returning `undefined` if absent. */
export function findRegisteredAdapterById(id: string): SiteAdapter | undefined {
  return DEFAULT_INDEX.all.find((a) => a.id === id);
}

/** Looks up a registered declarative `SiteAdapter` by exact `id`. */
export function getRegisteredAdapterById(id: string): SiteAdapter {
  const found = findRegisteredAdapterById(id);
  if (!found) {
    throw new Error(`Missing required declarative site adapter "${id}"`);
  }
  return found;
}

export const shopifyAdapter: SiteAdapter = getRegisteredAdapterById('shopify');
export const woocommerceAdapter: SiteAdapter = getRegisteredAdapterById('woocommerce');
export const icimsAdapter: SiteAdapter = getRegisteredAdapterById('icims');

/** Go worker `classify.AcceptFor(KindText, ...)` strict MIME allowlist (`internal/classify/classify.go`). */
export const GO_KIND_TEXT_ACCEPT_ALLOWLIST = new Set([
  'text/html',
  'text/markdown',
  'text/x-markdown',
  'application/xml',
  'text/xml',
  'application/rss+xml',
  'application/atom+xml',
  'application/json',
  'text/calendar',
  'text/plain',
]);

function normalizeTwinAcceptForGo(kind: string, rawAccept: string): string {
  if (kind !== 'text') return rawAccept;
  const trimmed = rawAccept.trim().toLowerCase();
  if (GO_KIND_TEXT_ACCEPT_ALLOWLIST.has(trimmed)) return trimmed;
  const primary = trimmed.split(',')[0]?.split(';')[0]?.trim() ?? '';
  if (GO_KIND_TEXT_ACCEPT_ALLOWLIST.has(primary)) return primary;
  return 'text/plain';
}

/** Validates that a twin target URL is strictly `https://` with no embedded credentials, fragments, or loopback/rebinding hosts. */
function isSafePublicTwinUrl(fetchUrl: string): boolean {
  try {
    const u = new URL(fetchUrl);
    if (u.protocol !== 'https:' || u.username || u.password || u.hash) return false;
    if (u.port && u.port !== '443') return false;
    const rawHost = u.hostname.toLowerCase();
    const h = rawHost.endsWith('.') ? rawHost.slice(0, -1) : rawHost;
    if (
      !h ||
      !h.includes('.') ||
      h === 'localhost' ||
      h.endsWith('.localhost') ||
      h.endsWith('.local') ||
      h.endsWith('.internal') ||
      h.endsWith('.nip.io') ||
      h.endsWith('.sslip.io') ||
      h.endsWith('.xip.io') ||
      /^\d+\.\d+\.\d+\.\d+$/.test(h) ||
      h.includes(':')
    ) {
      return false;
    }
    const lastLabel = h.slice(h.lastIndexOf('.') + 1);
    if (!lastLabel || /^\d+$/.test(lastLabel)) return false;
    return true;
  } catch {
    return false;
  }
}

/**
 * Resolves a pre-fetch 1-hop JSON / raw / XML / patch twin endpoint when a URL matches a registered adapter.
 * Returns `null` when standard HTML fetching should proceed.
 */
export function resolveSiteExtractorTwin(
  urlStr: string,
  opts?: { allowPageKeyTwins?: boolean },
): SiteExtractorTwin | null {
  if (!urlStr || urlStr !== urlStr.trim() || /[\s\\\u0000-\u001f\u007f]/.test(urlStr)) {
    return null;
  }
  let u: URL;
  try {
    u = new URL(urlStr);
  } catch {
    return null;
  }
  if (u.protocol !== 'https:' || u.username !== '' || u.password !== '') return null;
  if (u.port !== '' && u.port !== '443') return null;
  // Reject non-ASCII or percent-encoded/empty-label raw authority before WHATWG host normalization
  const authSlice = urlStr.slice(8, urlStr.indexOf('/', 8) >= 0 ? urlStr.indexOf('/', 8) : urlStr.length);
  const hostOnlyRaw = authSlice.split(/[?#]/)[0]!.replace(/:443$/, '');
  if (!hostOnlyRaw || /[^\x21-\x7e%]/.test(hostOnlyRaw) || hostOnlyRaw.includes('%') || hostOnlyRaw.includes('..')) {
    return null;
  }
  if (!isSafePublicTwinUrl(`https://${u.hostname}/`)) return null;
  const host = u.hostname.toLowerCase();
  const path = u.pathname;
  const parts = path.split('/').filter(Boolean);
  const ctx = { url: u, urlStr, host, path, parts, allowPageKeyTwins: opts?.allowPageKeyTwins !== false };

  const wrapResolvedTwin = (adapterId: string, twin: SiteExtractorTwin | null): SiteExtractorTwin | null => {
    if (!twin || !isSafePublicTwinUrl(twin.fetchUrl)) return null;
    const rawFormat = twin.formatTwin;
    return {
      ...twin,
      ...(twin.fallbackFetchUrl && isSafePublicTwinUrl(twin.fallbackFetchUrl)
        ? { fallbackFetchUrl: twin.fallbackFetchUrl }
        : { fallbackFetchUrl: undefined }),
      ...(twin.companion && isSafePublicTwinUrl(twin.companion.fetchUrl)
        ? { companion: twin.companion }
        : { companion: undefined }),
      accept: normalizeTwinAcceptForGo(twin.kind, twin.accept),
      formatTwin: (rawBody, originalUrl, htmlToMd) => {
        const fmtRes = runAdapterSyncInBulkhead(
          adapterId,
          (inp) => rawFormat(inp.rawBody, inp.originalUrl, inp.htmlToMd),
          { rawBody, originalUrl, htmlToMd },
        );
        // Fault-isolated bulkhead: if an upstream JSON schema changes or adapter throws (including network attempts),
        // return null so EdgeFetch automatically falls back to standard HTML / JSON-LD / SSR / CDP extraction!
        return fmtRes.ok ? fmtRes.value : null;
      },
    };
  };

  if (tempAdapters.length === 0) {
    const fastRes = runAdapterSyncInBulkhead(
      'declarative-registry',
      (inp) => resolveBuiltInDeclarativeTwinFast(inp.reqUrl, inp.allowPageKeyTwins),
      { reqUrl: u.toString(), allowPageKeyTwins: opts?.allowPageKeyTwins !== false },
    );
    if (!fastRes.ok || !fastRes.value) return null;
    return wrapResolvedTwin(fastRes.value.id, fastRes.value);
  }

  for (const adapter of DEFAULT_INDEX.candidatesForHost(host)) {
    if (!adapter.resolveTwin) continue;
    const twinRes = runAdapterSyncInBulkhead(adapter.id, (inp) => adapter.resolveTwin!(inp), ctx);
    if (!twinRes.ok) continue;
    const wrapped = wrapResolvedTwin(adapter.id, twinRes.value);
    if (wrapped) return wrapped;
  }
  return null;
}

/**
 * True when a site adapter that parses fetched HTML (`extractHtml`) is registered for `urlStr`'s host. The scrape then
 * asks for HTML instead of origin Markdown: sites that answer `Accept: text/markdown` (fccid.io, BigCommerce storefronts)
 * otherwise return Markdown that the DOM adapter cannot parse, so the adapter silently never runs.
 */
export function hasHtmlSiteAdapterForHost(urlStr: string): boolean {
  let parsedUrl: URL;
  try {
    parsedUrl = new URL(urlStr);
  } catch {
    return false;
  }
  const host = parsedUrl.hostname.toLowerCase();
  // Check adapters whose declared exact/wildcard domains match this host (including declared BigCommerce/platform domains)
  // without pulling in unmatched universal engines for arbitrary hosts.
  return DEFAULT_INDEX.explicitCandidatesForHost(host).some(
    (a) => typeof a.extractHtml === 'function' && (!a.hasHtmlRouteForUrl || a.hasHtmlRouteForUrl(parsedUrl)),
  );
}

// Post-fetch htmlRoute candidate selection lives only in Go (`extract.applyDeclarativeHTMLExtractorLazy`): production
// reaches it through WASM `extract_html_full` (`extractHtmlDocument`), fixtures through WASM `post_extract_html`
// (`hub/test/post-fetch-wasm.ts`). Never reintroduce a TypeScript candidate loop here.

/** Built-in dedicated ATS adapters implemented in `hub/src/jobs.ts` (`resolveAtsPreFetchSpec`). */
const BUILTIN_ATS_CORE_CATALOG: AdapterCatalogEntry[] = [
  {
    id: 'ashby',
    name: 'Ashby ATS Job Boards & Compensation API',
    category: 'jobs',
    description: 'Upgrades jobs.ashbyhq.com/<org> boards and postings to api.ashbyhq.com/posting-api/job-board/<org>?includeCompensation=true.',
    modes: ['ats'],
    domains: ['jobs.ashbyhq.com'],
    universalEngine: false,
    exampleUrls: ['https://jobs.ashbyhq.com/linear'],
  },
  {
    id: 'workday-cxs',
    name: 'Workday CXS Career Portals',
    category: 'jobs',
    description: 'Upgrades <tenant>.wd<N>.myworkdayjobs.com career boards and job postings to Workday /wday/cxs JSON endpoints.',
    modes: ['ats'],
    domains: ['*.myworkdayjobs.com', '*.myworkdaysite.com'],
    universalEngine: false,
    exampleUrls: ['https://cloudflare.wd1.myworkdayjobs.com/External'],
  },
  {
    id: 'greenhouse-job',
    name: 'Greenhouse Single-Job Postings (US & EU)',
    category: 'jobs',
    description: 'Upgrades Greenhouse job URLs to boards-api.[eu.]greenhouse.io/v1/boards/<org>/jobs/<id>?content=true with normalized pay_input_ranges.',
    modes: ['ats'],
    domains: ['boards.greenhouse.io', 'job-boards.greenhouse.io', 'eu-boards.greenhouse.io', 'job-boards.eu.greenhouse.io'],
    universalEngine: false,
    exampleUrls: ['https://job-boards.greenhouse.io/cloudflare/jobs/6123456'],
  },
  {
    id: 'lever-job',
    name: 'Lever Single-Job Postings (US & EU)',
    category: 'jobs',
    description: 'Upgrades jobs.[eu.]lever.co/<org>/<id> postings to api.[eu.]lever.co/v0/postings/<org>/<id> with salaryRange normalization.',
    modes: ['ats'],
    domains: ['jobs.lever.co', 'jobs.eu.lever.co'],
    universalEngine: false,
    exampleUrls: ['https://jobs.lever.co/mistral/01234567-89ab-cdef-0123-456789abcdef'],
  },
];

/** Returns all registered Site & ATS Adapters for `GET /v1/extractors`, CLI/SDK inspection, and test verification. */
export function listRegisteredAdapters(categoryFilter?: string): AdapterCatalogEntry[] {
  const fromModular: AdapterCatalogEntry[] = DEFAULT_INDEX.all.map((a) => {
    const modes: Array<'twin' | 'html' | 'ats' | 'catalog' | 'detect-only'> = [];
    if (a.resolveTwin) modes.push('twin');
    if (a.extractHtml) modes.push('html');
    if (a.catalog) modes.push('catalog');
    if (a.detectOnly) modes.push('detect-only');
    return {
      id: a.id,
      name: a.name,
      category: a.category,
      description: a.description,
      modes,
      domains: [...a.domains],
      universalEngine: Boolean(a.universalEngine),
      exampleUrls: [...a.exampleUrls],
      ...(a.authMode ? { authMode: a.authMode } : {}),
      ...(a.requiresPageKeyOptIn ? { requiresPageKeyOptIn: true } : {}),
      ...(a.userAgentProfile ? { userAgentProfile: a.userAgentProfile } : {}),
      ...(typeof a.minIntervalMs === 'number' && a.minIntervalMs > 0 ? { minIntervalMs: a.minIntervalMs } : {}),
      ...(typeof a.maxCacheTtlMs === 'number' && a.maxCacheTtlMs > 0 ? { maxCacheTtlMs: a.maxCacheTtlMs } : {}),
      ...(typeof a.maxConcurrent === 'number' && a.maxConcurrent > 0 ? { maxConcurrent: a.maxConcurrent } : {}),
      ...(a.strictRobots ? { strictRobots: true } : {}),
    };
  });

  const combined = [...fromModular, ...BUILTIN_ATS_CORE_CATALOG];
  if (!categoryFilter) return combined;
  const norm = categoryFilter.trim().toLowerCase();
  return combined.filter((c) => c.category === norm);
}

/** Exposes manifest-declared policy metadata for a specific host (exact/wildcard matches). */
export function findRegisteredAdapterPoliciesForHost(host: string): Array<{
  adapterId: string;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
}> {
  const h = host.trim().toLowerCase().replace(/\.+$/, '');
  if (!h) return [];
  const out: Array<{
    adapterId: string;
    userAgentProfile?: string;
    minIntervalMs?: number;
    maxCacheTtlMs?: number;
    maxConcurrent?: number;
    strictRobots?: boolean;
  }> = [];
  for (const a of DEFAULT_INDEX.candidatesForHost(h)) {
    if (a.universalEngine) continue;
    if (
      a.userAgentProfile ||
      (a.minIntervalMs && a.minIntervalMs > 0) ||
      (a.maxCacheTtlMs && a.maxCacheTtlMs > 0) ||
      (a.maxConcurrent && a.maxConcurrent > 0) ||
      a.strictRobots
    ) {
      out.push({
        adapterId: a.id,
        ...(a.userAgentProfile ? { userAgentProfile: a.userAgentProfile } : {}),
        ...(typeof a.minIntervalMs === 'number' && a.minIntervalMs > 0 ? { minIntervalMs: a.minIntervalMs } : {}),
        ...(typeof a.maxCacheTtlMs === 'number' && a.maxCacheTtlMs > 0 ? { maxCacheTtlMs: a.maxCacheTtlMs } : {}),
        ...(typeof a.maxConcurrent === 'number' && a.maxConcurrent > 0 ? { maxConcurrent: a.maxConcurrent } : {}),
        ...(a.strictRobots ? { strictRobots: true } : {}),
      });
    }
  }
  return out;
}

/** Exposes raw `SiteAdapter` objects for automated test validation. */
export function getRawRegisteredSiteAdapters(): readonly SiteAdapter[] {
  return DEFAULT_INDEX.all;
}

/** Registers a temporary `SiteAdapter` in the default index for tests and returns an unregister callback. */
export function registerTemporarySiteAdapterForTests(adapter: SiteAdapter): () => void {
  tempAdapters.push(adapter);
  DEFAULT_INDEX.register(adapter);
  return () => {
    const tempIdx = tempAdapters.indexOf(adapter);
    if (tempIdx >= 0) tempAdapters.splice(tempIdx, 1);
    const allIdx = DEFAULT_INDEX.all.indexOf(adapter);
    if (allIdx >= 0) DEFAULT_INDEX.all.splice(allIdx, 1);
    for (const [host, list] of DEFAULT_INDEX.byExactHost.entries()) {
      const filtered = list.filter((a) => a !== adapter);
      if (filtered.length === 0) DEFAULT_INDEX.byExactHost.delete(host);
      else if (filtered.length !== list.length) DEFAULT_INDEX.byExactHost.set(host, filtered);
    }
    for (let i = DEFAULT_INDEX.wildcards.length - 1; i >= 0; i--) {
      if (DEFAULT_INDEX.wildcards[i]!.adapter === adapter) {
        DEFAULT_INDEX.wildcards.splice(i, 1);
      }
    }
    for (let i = DEFAULT_INDEX.universalEngines.length - 1; i >= 0; i--) {
      if (DEFAULT_INDEX.universalEngines[i] === adapter) {
        DEFAULT_INDEX.universalEngines.splice(i, 1);
      }
    }
  };
}

/** Returns all registered `SiteAdapter` definitions that implement a `CatalogSpec` (`shopify`, `woocommerce`, etc.). */
export function listCatalogAdapters(): SiteAdapter[] {
  return DEFAULT_INDEX.all.filter((a) => Boolean(a.catalog));
}

/** Looks up a `CatalogSpec`-capable `SiteAdapter` by platform identifier (`shopify`, `woocommerce`). */
export function getCatalogAdapter(platform: string): SiteAdapter | null {
  const norm = platform.trim().toLowerCase();
  return DEFAULT_INDEX.all.find((a) => a.catalog && a.catalog.platform.toLowerCase() === norm) ?? null;
}

/**
 * Atomically replaces the active JS declarative adapter index from a verified pack's manifest list
 * (keeping any active test-only `tempAdapters` intact).
 */
export function swapRegisteredDeclarativeAdaptersFromPack(manifests: readonly DeclarativeAdapterManifest[]): void {
  const built = manifests.map((m) => buildAdapterFromValidatedManifest(m, true));
  DEFAULT_INDEX.replaceAll([...built, ...tempAdapters]);
}

/**
 * Reverts the active JS declarative adapter index to the embedded `compiled.json` baseline (`packSeq: 0`).
 */
export function resetRegisteredDeclarativeAdaptersToBaseline(): void {
  DEFAULT_INDEX.replaceAll([...ALL_REGISTERED_ADAPTERS, ...tempAdapters]);
}
