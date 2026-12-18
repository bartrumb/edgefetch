/**
 * EdgeFetch Contributor-Friendly Site Adapter SDK (`hub/src/extractors/types.ts`).
 *
 * Every built-in and community adapter lives in its own self-contained file under
 * `hub/src/extractors/providers/<category>/<slug>.ts` and exports `defineAdapter({ ... })`.
 *
 * Security & Ethics Invariant:
 *  - Adapters NEVER make raw `fetch()` calls. `resolveTwin()` returns a declarative `https://`
 *    `SiteExtractorTwin` descriptor that EdgeFetch executes through `executeHubFetch`, guaranteeing
 *    `robots.txt` checks, dial-time SSRF protection, per-host politeness, and OTLP tracing.
 *  - Zero paid B2B API keys: built-in adapters target public, keyless endpoints or structured HTML.
 */

export type AdapterCategory =
  | 'developer'
  | 'genai'
  | 'jobs'
  | 'finance'
  | 'public-records'
  | 'research-health'
  | 'commerce-social';

export type AdapterAuthMode = 'pub' | 'page-key' | 'key' | 'html' | 'detect-only';

export interface DeclarativeDetectOnlySpec {
  official_api?: string;
  recommended_mcp?: string;
  handoff_adapter?: string;
  allow_json_ld_fallback?: boolean;
  reason?: string;
  guidance?: string;
}

export interface PaginationInfo {
  page: number;
  returned: number;
  limit?: number;
  hasMore: boolean;
  nextUrl?: string;
}

export interface CatalogVariantRecord {
  variantId: string;
  sku: string | null;
  barcode?: string | null;
  title: string | null;
  options: string[];
  price: number | null;
  compareAt: number | null;
  currency: string | null;
  available: boolean | null;
  inventoryPolicy?: 'deny' | 'continue' | null;
  inventoryQuantity?: number | null;
  grams: number | null;
  image: string | null;
}

export interface CatalogRecord {
  platform: string;
  origin: string;
  productId: string;
  handle: string;
  url: string;
  title: string;
  vendor: string | null;
  productType: string | null;
  tags: string[];
  descriptionText?: string;
  publishedAt: string | null;
  updatedAt: string | null;
  images?: string[];
  options: Array<{ name: string; values: string[] }>;
  variants: CatalogVariantRecord[];
}

export interface CatalogSpec {
  platform: string;
  firstPage(origin: URL, opts?: { collection?: string }): string;
  nextPage(prev: {
    url: string;
    body: string;
    pageIndex: number;
    headers?: Record<string, string>;
  }): string | null;
  parsePage(
    body: string,
    origin: URL,
    opts?: { fields?: 'full' | 'lean'; headers?: Record<string, string> },
  ): { records: CatalogRecord[]; done: boolean };
  pauseMs: number;
  pageCap: number;
}

export interface TwinFormattedDoc {
  title: string;
  description?: string;
  author?: string;
  publishedTime?: string;
  markdown: string;
  links?: string[];
  records?: Array<Record<string, unknown>>;
  pagination?: PaginationInfo;
  total?: number;
  returned?: number;
  truncated?: boolean;
  nextCursor?: string;
}

export interface HtmlFragmentConverter {
  (htmlFragment: string, baseUrl?: string): {
    markdown: string;
    links: string[];
  };
}

export interface TwinCompanion {
  fetchUrl: string;
  intoField: string;
  accept: string;
  maxBytes: number;
}

export interface SiteExtractorTwin {
  id: string;
  fetchUrl: string;
  fallbackFetchUrl?: string;
  /** What the endpoint writes in a 404 answer when the entry does not exist (`twin_not_found_answer`). */
  notFoundText?: string;
  /** Text document Go splices into a twin body lacking `intoField` (`twin_needs_companion` / `merge_twin_companion`). */
  companion?: TwinCompanion;
  kind: 'json' | 'text';
  accept: string;
  method?: string;
  requestBody?: string;
  contentType?: string;
  headers?: Record<string, string>;
  maxBytes?: number;
  requiresPageKeyOptIn?: boolean;
  authMode?: AdapterAuthMode;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
  allowCrossOriginRedirects?: boolean;
  allowTruncatedStream?: boolean;
  /**
   * Formats a fetched twin body. `responseHeaders` are the node's reply headers for that body: Go reads what an
   * adapter may use from them (the currency a storefront priced the response in, `x-edgefetch-cart-currency`).
   */
  formatTwin: (
    rawBody: string,
    originalUrl: string,
    htmlToMd: HtmlFragmentConverter,
    responseHeaders?: Record<string, string>,
  ) => TwinFormattedDoc | null;
}

export interface PostFetchSiteResult {
  extractorId: string;
  title?: string;
  description?: string;
  author?: string;
  publishedTime?: string;
  markdown: string;
  links?: string[];
  records?: Array<Record<string, unknown>>;
  pagination?: PaginationInfo;
  total?: number;
  returned?: number;
  truncated?: boolean;
  nextCursor?: string;
}

export interface TwinMatchContext {
  url: URL;
  urlStr: string;
  host: string;
  path: string;
  parts: string[];
  allowPageKeyTwins?: boolean;
}

export interface HtmlExtractContext {
  url: URL;
  baseUrl: string;
  host: string;
  path: string;
  parts: string[];
  rawHtml: string;
  currentMd: string;
  htmlToMd: HtmlFragmentConverter;
}

export interface SiteAdapter {
  /** Unique kebab-case identifier (e.g. `sec-edgar`, `socrata`, `npm-registry`). */
  id: string;
  /** Human-readable provider name shown in `GET /v1/extractors` and docs. */
  name: string;
  /** Functional category folder under `hub/src/extractors/providers/<category>/`. */
  category: AdapterCategory;
  /** Concise summary of what structured data or cleanup this adapter provides. */
  description: string;
  /**
   * Hostnames handled by this adapter:
   *  - Exact hostnames (`npmjs.com`, `www.npmjs.com`) are indexed in an O(1) `Map`.
   *  - Leading-wildcard suffixes (`*.stackexchange.com`, `*.myshopify.com`, `*.legistar.com`) match subdomains.
   *  - Prefix wildcards (`gitlab.*`) match host prefixes.
   */
  domains: string[];
  /**
   * Set `true` when the adapter detects a multi-domain platform engine on arbitrary custom domains
   * (e.g. Discourse `/t/<slug>/<id>`, Mastodon `/@user/<id>`, MediaWiki, Socrata, CKAN, ArcGIS, Shopify).
   */
  universalEngine?: boolean;
  /** One or more sample `https://` URLs used for documentation and automated self-tests. */
  exampleUrls: string[];
  /** Optional Wave 2 auth classification (`pub`, `page-key`, `key`, `html`, `detect-only`). */
  authMode?: AdapterAuthMode;
  /** True when the adapter requires explicit `allowPageKeyTwins` opt-in. */
  requiresPageKeyOptIn?: boolean;
  /** Optional allowlisted User-Agent profile identifier (`weather-gov`, `openstreetmap`, etc.). */
  userAgentProfile?: string;
  /** Optional per-host minimum pacing interval in milliseconds (e.g. `1000` for `openstreetmap`). */
  minIntervalMs?: number;
  /** Optional maximum cache TTL ceiling in milliseconds (e.g. `86400000` for `yelp-fusion`). */
  maxCacheTtlMs?: number;
  /** Optional per-host concurrency cap (e.g. `1` for strict hosts). */
  maxConcurrent?: number;
  /** True when `robots.txt` MUST NEVER be bypassed (ignores `ROBOTS_BYPASS_HOSTS` and `respectRobots: false`). */
  strictRobots?: boolean;
  /** Optional detect-only official-API / MCP guidance specification. */
  detectOnly?: DeclarativeDetectOnlySpec;
  /** Optional pre-fetch 1-hop upgrade to an official public JSON, Markdown, or patch endpoint. */
  resolveTwin?: (ctx: TwinMatchContext) => SiteExtractorTwin | null;
  /** Optional post-fetch HTML / DOM / Markdown extractor when live HTML was retrieved. */
  extractHtml?: (ctx: HtmlExtractContext) => PostFetchSiteResult | null;
  /** Optional route-level refinement for host-scoped `htmlRoutes` (e.g. `/changelog` only). */
  hasHtmlRouteForUrl?: (url: URL) => boolean;
  /** Optional polite full-store catalog pagination contract (`shopify`, `woocommerce`, etc.). */
  catalog?: CatalogSpec;
}

export interface AdapterCatalogEntry {
  id: string;
  name: string;
  category: AdapterCategory;
  description: string;
  modes: Array<'twin' | 'html' | 'ats' | 'catalog' | 'detect-only'>;
  domains: string[];
  universalEngine: boolean;
  exampleUrls: string[];
  authMode?: AdapterAuthMode;
  requiresPageKeyOptIn?: boolean;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
}
