/**
 * Zero-dependency TypeScript client SDK for EdgeFetch (`sdk/ts/edgefetch-client.ts`).
 * Runs unmodified in Cloudflare Workers, Node.js >= 20, Deno, Bun, and browsers using standard `fetch`.
 */

export type ScrapeFormat =
  | 'markdown'
  | 'text'
  | 'summary'
  | 'product'
  | 'rawBase64'
  | 'html'
  | 'rawHtml'
  | 'links'
  | 'images'
  | 'branding'
  | 'records'
  | 'llmsTxt'
  | 'screenshot'
  | 'changes'
  | 'changeTracking'
  | 'json'
  | { type: 'json'; prompt?: string; schema?: Record<string, unknown> }
  | { type: 'attributes'; selectors: Array<{ selector: string; attribute: string }> }
  | { type: 'screenshot'; fullPage?: boolean; quality?: number; viewport?: { width?: number; height?: number } }
  | { type: 'changeTracking'; modes?: Array<'git-diff' | 'json'>; tag?: string };

export interface EdgeFetchRequestOptions {
  /** Optional W3C `traceparent` header overriding the client default for this request (`''` suppresses header). */
  traceparent?: string;
  /** Optional AbortSignal for cancelling this request. */
  signal?: AbortSignal;
  /** Optional per-request timeout in milliseconds (defaults to client `timeoutMs`, or 45_000 ms). */
  timeoutMs?: number;
}

export interface EdgeFetchClientOptions {
  /** Single Hub URL (e.g. `https://edgefetch.example.com`). */
  baseUrl?: string;
  /** Ordered list of Hub URLs for active-standby HA failover (e.g. `[cloudflareHub, tailscaleGoHub]`). */
  baseUrls?: string[];
  token: string;
  /** Allow cleartext `http://` Hub URLs for non-loopback hosts (default `false`; `127.0.0.1` / `localhost` / `[::1]` are always allowed). */
  allowInsecureHttp?: boolean;
  fetchFn?: typeof fetch;
  /** Optional default W3C `traceparent` header forwarded on every request unless overridden per call. */
  traceparent?: string;
  /** Default request timeout in milliseconds (default `45_000`). */
  timeoutMs?: number;
}

export interface ScrapeParams {
  url?: string;
  urls?: string[];
  formats?: ScrapeFormat[];
  onlyMainContent?: boolean;
  includeTags?: string[];
  excludeTags?: string[];
  discoverLlmsTxt?: boolean;
  preferOriginMarkdown?: boolean;
  maxAgeMs?: number;
  noCache?: boolean;
  ephemeral?: boolean;
  maxChars?: number;
  ocr?: 'auto' | 'always' | 'off';
  renderMode?: 'off' | 'auto' | 'always' | 'browser';
  waitForMs?: number;
  waitSelector?: string;
  maxPages?: number;
  redactPii?: boolean;
  query?: string;
  jsonFilter?: string;
  collectionId?: string;
  visibility?: 'public' | 'private';
  waybackFallback?: boolean;
  spaFallback?: 'auto' | 'off' | 'crawl4ai' | 'firecrawl';
  blockTrackers?: boolean;
  allowPageKeyTwins?: boolean;
  apiKeys?: Record<string, string>;
  target?: 'auto' | 'agent';
  site?: string;
}

export interface ExtractParams {
  urls: string[];
  query?: string;
  jsonFilter?: string;
  renderMode?: 'off' | 'auto' | 'always' | 'browser';
  chunksPerSource?: number;
  includeRawContent?: boolean;
  maxAgeMs?: number;
  noCache?: boolean;
  ephemeral?: boolean;
  redactPii?: boolean;
  collectionId?: string;
  visibility?: 'public' | 'private';
  waybackFallback?: boolean;
  spaFallback?: 'auto' | 'off' | 'crawl4ai' | 'firecrawl';
  blockTrackers?: boolean;
  allowPageKeyTwins?: boolean;
  apiKeys?: Record<string, string>;
  target?: 'auto' | 'agent';
  site?: string;
}

export interface MapParams {
  url: string;
  search?: string;
  limit?: number;
  includeSubdomains?: boolean;
  includeOutsidePath?: boolean;
  ignoreSitemap?: boolean;
}

export interface CrawlParams {
  url: string;
  limit?: number;
  maxDepth?: number;
  allowSubdomains?: boolean;
  includePaths?: string[];
  excludePaths?: string[];
  collectionId?: string;
  renderMode?: 'off' | 'auto' | 'always';
  webhook?: {
    url: string;
    secret?: string;
    events?: Array<'crawl.started' | 'crawl.page' | 'crawl.completed' | 'crawl.failed'>;
    metadata?: Record<string, unknown>;
  };
}

export interface SearchParams {
  query: string;
  searchType?: 'web' | 'images';
  topic?: 'general' | 'news' | 'images';
  sources?: Array<'web' | 'images' | 'news'>;
  cacheImages?: boolean;
  noCache?: boolean;
  visibility?: 'public' | 'private';
  max_results?: number;
  include_domains?: string[];
  exclude_domains?: string[];
  time_range?: 'day' | 'week' | 'month' | 'year';
  max_age_ms?: number;
  include_answer?: boolean;
  include_raw_content?: boolean;
  chunks_per_source?: number;
  collections?: string[];
}

export interface SearchImageFields {
  imageUrl?: string;
  thumbnailUrl?: string;
  imageWidth?: number;
  imageHeight?: number;
  imageFormat?: string;
  source?: string;
  photoSha256?: string;
  artifactId?: string;
  artifactUrl?: string;
  imageMimeType?: string;
  imageBytes?: number;
  photoCached?: boolean;
  photoR2Updated?: boolean;
}

export interface InteractAction {
  type:
    | 'click'
    | 'hover'
    | 'observe'
    | 'write'
    | 'fill'
    | 'type'
    | 'press'
    | 'wait'
    | 'scroll'
    | 'select'
    | 'navigate'
    | 'screenshot'
    | 'scrape'
    | 'executeJavascript'
    | 'pdf';
  selector?: string;
  value?: string;
  text?: string;
  code?: string;
  script?: string;
  key?: string;
  url?: string;
  waitMs?: number;
  direction?: 'up' | 'down' | 'top' | 'bottom';
  amount?: number;
  fullPage?: boolean;
  quality?: number;
}

export interface InteractParams {
  url?: string;
  sessionId?: string;
  keepSession?: boolean;
  closeSession?: boolean;
  includeScreenshots?: boolean;
  actions?: InteractAction[];
  /** `transcript` asks for the captions of a video page; there is no separate `transcript` flag. */
  formats?: Array<'markdown' | 'html' | 'rawHtml' | 'screenshot' | 'transcript'>;
  waitForMs?: number;
  waitSelector?: string;
  maxChars?: number;
  offset?: number;
  blockTrackers?: boolean;
  visibility?: 'public' | 'private';
  site?: string;
}

export interface EdgeFetchErrorOptions {
  retryAfter?: number | null;
  retryable?: boolean;
  details?: Record<string, unknown>;
}

export class EdgeFetchError extends Error {
  public readonly status: number;
  public readonly code: string;
  public readonly retryAfter: number | null;
  public readonly retryable: boolean;
  public readonly details?: Record<string, unknown>;

  constructor(status: number, code: string, message: string, options?: EdgeFetchErrorOptions) {
    super(message);
    this.name = 'EdgeFetchError';
    this.status = status;
    this.code = code;
    this.retryAfter = options?.retryAfter ?? null;
    this.retryable =
      options?.retryable ?? (status === 429 || status === 502 || status === 503 || status === 504);
    if (options?.details !== undefined) {
      this.details = options.details;
    }
  }
}

export class EdgeFetchRateLimitError extends EdgeFetchError {
  constructor(status: number, code: string, message: string, options?: EdgeFetchErrorOptions) {
    super(status, code, message, { ...options, retryable: options?.retryable ?? true });
    this.name = 'EdgeFetchRateLimitError';
  }
}

export class EdgeFetchAuthError extends EdgeFetchError {
  constructor(status: number, code: string, message: string, options?: EdgeFetchErrorOptions) {
    super(status, code, message, { ...options, retryable: options?.retryable ?? false });
    this.name = 'EdgeFetchAuthError';
  }
}

function parseRetryAfterSeconds(headerValue: string | null, json: Record<string, unknown>): number | null {
  if (headerValue) {
    const asNum = Number(headerValue);
    if (Number.isFinite(asNum) && asNum >= 0) {
      return Math.ceil(asNum);
    }
    const parsedDate = Date.parse(headerValue);
    if (Number.isFinite(parsedDate)) {
      return Math.max(0, Math.ceil((parsedDate - Date.now()) / 1000));
    }
  }
  const directCandidates = [json.retryAfter, json.retryAfterSec, json.retryAfterSeconds];
  for (const cand of directCandidates) {
    if (typeof cand === 'number' && Number.isFinite(cand) && cand >= 0) {
      return Math.ceil(cand);
    }
    if (typeof cand === 'string' && cand.trim() !== '') {
      const n = Number(cand);
      if (Number.isFinite(n) && n >= 0) return Math.ceil(n);
    }
  }
  if (typeof json.retryAfterMs === 'number' && Number.isFinite(json.retryAfterMs) && json.retryAfterMs >= 0) {
    return Math.ceil(json.retryAfterMs / 1000);
  }
  const blocked = json.blocked;
  if (blocked && typeof blocked === 'object' && !Array.isArray(blocked)) {
    const bSec = (blocked as Record<string, unknown>).retryAfterSeconds;
    if (typeof bSec === 'number' && Number.isFinite(bSec) && bSec >= 0) {
      return Math.ceil(bSec);
    }
  }
  return null;
}

const TRACEPARENT_RE = /^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$/i;
const ALL_ZERO_32 = '0'.repeat(32);
const ALL_ZERO_16 = '0'.repeat(16);

type HeaderLike = Headers | Record<string, unknown> | null | undefined;

function sanitizeTraceparentHeader(raw?: string): string | undefined {
  if (raw === undefined) return undefined;
  if (/[\r\n\0]/.test(raw)) {
    throw new Error('Invalid traceparent header: contains forbidden CR, LF, or NUL character');
  }
  const trimmed = raw.trim();
  return trimmed || undefined;
}

function readHeader(headers: HeaderLike, name: string): string | null {
  if (!headers || typeof headers !== 'object') return null;
  if (typeof (headers as Headers).get === 'function') {
    const val = (headers as Headers).get(name);
    const cleaned = typeof val === 'string' ? val.trim() : '';
    return cleaned || null;
  }
  const target = name.toLowerCase();
  for (const [key, val] of Object.entries(headers)) {
    if (key.toLowerCase() === target && typeof val === 'string') {
      const cleaned = val.trim();
      return cleaned || null;
    }
  }
  return null;
}

function extractTraceIdFromTraceparent(headerValue: string | null): string | null {
  if (!headerValue) return null;
  const match = TRACEPARENT_RE.exec(headerValue.trim());
  if (!match) return null;
  const traceId = match[1]!.toLowerCase();
  const spanId = match[2]!.toLowerCase();
  if (traceId === ALL_ZERO_32 || spanId === ALL_ZERO_16) return null;
  return traceId;
}

function isLoopbackHostname(hostname: string): boolean {
  const clean = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '');
  return clean === '127.0.0.1' || clean === 'localhost' || clean === '::1';
}

const DEFAULT_REQUEST_TIMEOUT_MS = 45_000;

function validateHubOrigin(raw: string, allowInsecureHttp: boolean): string {
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    throw new Error(`Invalid EdgeFetch Hub baseUrl "${raw}": expected https:// origin`);
  }
  const proto = parsed.protocol.toLowerCase();
  if (proto !== 'https:' && proto !== 'http:') {
    throw new Error(`Unsupported EdgeFetch Hub protocol "${parsed.protocol}" in "${raw}": expected https://`);
  }
  if (parsed.username || parsed.password) {
    throw new Error(`Invalid EdgeFetch Hub baseUrl "${raw}": embedded credentials are not allowed`);
  }
  if (parsed.search || parsed.hash || raw.includes('?') || raw.includes('#')) {
    throw new Error(`Invalid EdgeFetch Hub baseUrl "${raw}": query strings and fragments are not allowed`);
  }
  if (proto === 'http:' && !allowInsecureHttp && !isLoopbackHostname(parsed.hostname)) {
    throw new Error(
      `Refusing cleartext http:// Hub URL "${raw}" for non-loopback host "${parsed.hostname}" (use https:// or set allowInsecureHttp: true)`,
    );
  }
  return raw;
}

/** `artifactSet` of a scrape or fetch result: a download too large to return, stored in blocks. Pass `id` to `readArtifact` / `searchArtifact`. */
export interface ArtifactSet {
  /** `set:<sha256>` */
  id: string;
  contentType?: string;
  contentSha256: string;
  bytes: number;
  /** Length in UTF-16 code units, the offsets of the Cloudflare hub; the self-hosted hub counts bytes. */
  chars: number;
  lines: number;
  blocks: number;
  retention?: 'transient' | 'stored';
  visibility?: 'private';
}

export interface CatalogOptions {
  platform?: 'auto' | 'shopify' | 'woocommerce';
  collection?: string;
  country?: string;
  maxPages?: number;
  pauseMs?: number;
  sync?: boolean;
  visibility?: 'public' | 'private';
  [key: string]: unknown;
}

/** A catalog call names a shop by `url`, or an earlier run by `catalogId` to read more of its records. */
export type CatalogParams = CatalogOptions & ({ url: string; catalogId?: string } | { catalogId: string; url?: string });

export interface CatalogRecordsFilter {
  offset?: number;
  limit?: number;
  cursor?: string;
  vendor?: string | string[];
  productType?: string | string[];
  tag?: string | string[];
  availableOnly?: boolean;
  inStockOnly?: boolean;
  minPrice?: number;
  maxPrice?: number;
  query?: string;
  queryFields?: string | string[];
  fields?: string;
}

/** Pass exactly one of `text`, `pattern` (RE2) or `filter` (`jsonFilter` syntax). */
export interface SearchArtifactQuery {
  text?: string;
  pattern?: string;
  filter?: string;
  caseSensitive?: boolean;
  context?: number;
  limit?: number;
  cursor?: string;
  format?: 'raw' | 'markdown';
  retention?: 'transient' | 'stored';
}

export class EdgeFetchClient {
  private readonly baseUrls: string[];
  private readonly token: string;
  private readonly fetchFn: typeof fetch;
  private readonly defaultTraceparent: string | undefined;
  private readonly defaultTimeoutMs: number;
  public lastTraceId: string | null = null;
  public lastTraceparent: string | null = null;

  constructor(options: EdgeFetchClientOptions) {
    const urls = [
      ...(options.baseUrls ?? []),
      ...(options.baseUrl ? [options.baseUrl] : []),
    ]
      .map((u) => u.trim().replace(/\/+$/, ''))
      .filter(Boolean);
    if (urls.length === 0) {
      throw new Error('EdgeFetchClient requires baseUrl or non-empty baseUrls');
    }
    const allowInsecure = options.allowInsecureHttp === true;
    this.baseUrls = [...new Set(urls)].map((u) => validateHubOrigin(u, allowInsecure));
    this.token = options.token;
    this.fetchFn =
      options.fetchFn ??
      ((input: RequestInfo | URL, init?: RequestInit) => globalThis.fetch(input, init));
    this.defaultTraceparent = sanitizeTraceparentHeader(options.traceparent);
    this.defaultTimeoutMs =
      options.timeoutMs !== undefined && Number.isFinite(options.timeoutMs) && options.timeoutMs > 0
        ? options.timeoutMs
        : DEFAULT_REQUEST_TIMEOUT_MS;
  }

  private captureTraceHeaders(headers: HeaderLike): void {
    const rawTraceparent = readHeader(headers, 'traceparent');
    const rawTraceId = readHeader(headers, 'x-trace-id');
    this.lastTraceparent = rawTraceparent;
    this.lastTraceId = rawTraceId ?? extractTraceIdFromTraceparent(rawTraceparent);
  }

  private buildAttemptSignal(requestOptions?: EdgeFetchRequestOptions): AbortSignal | undefined {
    const callerSignal = requestOptions?.signal;
    const explicitTimeoutMs = requestOptions?.timeoutMs;
    const canTimeout = typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function';
    if (callerSignal) {
      if (
        explicitTimeoutMs !== undefined &&
        Number.isFinite(explicitTimeoutMs) &&
        explicitTimeoutMs > 0 &&
        canTimeout &&
        typeof AbortSignal.any === 'function'
      ) {
        return AbortSignal.any([callerSignal, AbortSignal.timeout(explicitTimeoutMs)]);
      }
      return callerSignal;
    }
    const effectiveTimeoutMs =
      explicitTimeoutMs !== undefined && Number.isFinite(explicitTimeoutMs) && explicitTimeoutMs > 0
        ? explicitTimeoutMs
        : this.defaultTimeoutMs;
    return canTimeout ? AbortSignal.timeout(effectiveTimeoutMs) : undefined;
  }

  private async requestJson<T>(
    method: string,
    path: string,
    body?: unknown,
    requestOptions?: EdgeFetchRequestOptions,
  ): Promise<T> {
    let lastError: unknown;
    const serializedBody = body !== undefined ? JSON.stringify(body) : undefined;
    const traceparent =
      requestOptions?.traceparent !== undefined
        ? sanitizeTraceparentHeader(requestOptions.traceparent)
        : this.defaultTraceparent;

    for (let idx = 0; idx < this.baseUrls.length; idx++) {
      this.lastTraceId = null;
      this.lastTraceparent = null;
      const origin = this.baseUrls[idx]!;
      let res: Response;
      try {
        const fetchFn = this.fetchFn;
        const signal = this.buildAttemptSignal(requestOptions);
        res = await fetchFn(`${origin}${path}`, {
          method,
          headers: {
            authorization: `Bearer ${this.token}`,
            accept: 'application/json',
            ...(traceparent ? { traceparent } : {}),
            ...(serializedBody !== undefined ? { 'content-type': 'application/json' } : {}),
          },
          ...(serializedBody !== undefined ? { body: serializedBody } : {}),
          ...(signal ? { signal } : {}),
        });
      } catch (networkErr) {
        if (requestOptions?.signal?.aborted) {
          throw networkErr;
        }
        lastError = networkErr;
        continue;
      }

      this.captureTraceHeaders(res.headers as HeaderLike);
      if (!res.ok) {
        const rawJson: unknown = await res.json().catch(() => ({}));
        const json = rawJson !== null && typeof rawJson === 'object' && !Array.isArray(rawJson) ? (rawJson as Record<string, unknown>) : {};
        const code = typeof json.error === 'string' ? json.error : `http_${res.status}`;
        const message = typeof json.message === 'string' ? json.message : `EdgeFetch HTTP ${res.status}`;
        const retryAfter = parseRetryAfterSeconds(readHeader(res.headers as HeaderLike, 'retry-after'), json);
        const retryable = typeof json.retryable === 'boolean' ? json.retryable : undefined;
        const errOpts: EdgeFetchErrorOptions = {
          retryAfter,
          ...(retryable !== undefined ? { retryable } : {}),
          ...(Object.keys(json).length > 0 ? { details: json } : {}),
        };
        const efErr =
          res.status === 429
            ? new EdgeFetchRateLimitError(res.status, code, message, errOpts)
            : res.status === 401 || res.status === 403
              ? new EdgeFetchAuthError(res.status, code, message, errOpts)
              : new EdgeFetchError(res.status, code, message, errOpts);
        // Fail over to next standby controller on 502 / 503 / 504 gateway/hub unavailability.
        if (res.status === 502 || res.status === 503 || res.status === 504) {
          lastError = efErr;
          continue;
        }
        throw efErr;
      }
      if (res.status === 204) {
        return {} as T;
      }
      let rawJson: unknown;
      try {
        rawJson = await res.json();
      } catch (parseErr) {
        const detail = parseErr instanceof Error ? parseErr.message : String(parseErr);
        throw new EdgeFetchError(
          res.status,
          'invalid_json_response',
          `EdgeFetch HTTP ${res.status} returned non-JSON response: ${detail}`,
          { retryable: false },
        );
      }
      return rawJson as T;
    }

    throw lastError instanceof Error ? lastError : new Error('All EdgeFetch Hub endpoints failed');
  }

  capabilities(requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', '/v1/capabilities', undefined, requestOptions);
  }

  hosts(limit = 100, requestOptions?: EdgeFetchRequestOptions): Promise<{ ok: boolean; hosts: Array<Record<string, unknown>> }> {
    const safeLimit = Number.isFinite(limit) ? Math.max(1, Math.min(500, Math.floor(limit))) : 100;
    return this.requestJson(
      'GET',
      `/v1/hosts?limit=${safeLimit}`,
      undefined,
      requestOptions,
    );
  }

  extractors(category?: string, requestOptions?: EdgeFetchRequestOptions): Promise<{
    ok: boolean;
    total: number;
    categories: Record<string, number>;
    extractors: Array<Record<string, unknown>>;
  }> {
    const qs = category ? `?category=${encodeURIComponent(category)}` : '';
    return this.requestJson('GET', `/v1/extractors${qs}`, undefined, requestOptions);
  }

  scrape(params: ScrapeParams, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/scrape', params, requestOptions);
  }

  extract(params: ExtractParams, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/extract', params, requestOptions);
  }

  map(params: MapParams, requestOptions?: EdgeFetchRequestOptions): Promise<{ ok: boolean; url: string; total: number; links: string[]; entries: unknown[] }> {
    return this.requestJson('POST', '/v1/map', params, requestOptions);
  }

  crawl(params: CrawlParams, requestOptions?: EdgeFetchRequestOptions): Promise<{ ok: boolean; id: string; status: string; collectionId?: string; url: string }> {
    return this.requestJson('POST', '/v1/crawl', params, requestOptions);
  }

  getCrawl(crawlId: string, offset = 0, limit = 25, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', `/v1/crawl/${encodeURIComponent(crawlId)}?offset=${offset}&limit=${limit}`, undefined, requestOptions);
  }

  cancelCrawl(crawlId: string, requestOptions?: EdgeFetchRequestOptions): Promise<{ ok: boolean; id: string; status: string }> {
    return this.requestJson('DELETE', `/v1/crawl/${encodeURIComponent(crawlId)}`, undefined, requestOptions);
  }

  search(
    params: SearchParams,
    requestOptions?: EdgeFetchRequestOptions,
  ): Promise<{
    ok: boolean;
    query: string;
    searchType?: 'web' | 'images';
    results: Array<Record<string, unknown> & SearchImageFields>;
    images?: Array<Record<string, unknown> & SearchImageFields>;
    web?: Array<Record<string, unknown>>;
    news?: Array<Record<string, unknown>>;
  }> {
    return this.requestJson('POST', '/v1/search', params, requestOptions);
  }

  jobs(params: {
    query?: string;
    company?: string;
    domains?: string[];
    remote?: boolean;
    locations?: string[];
    minBase?: number;
    postedWithinDays?: number;
    limit?: number;
    includeBuiltIn?: boolean;
    exclude?: Array<{ company?: string; title?: string; url?: string }>;
  }, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/jobs', params, requestOptions);
  }

  interact(params: InteractParams, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/interact', params, requestOptions);
  }

  batchScrape(params: { urls: string[]; sync?: boolean; [key: string]: unknown }, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/batch/scrape', params, requestOptions);
  }

  getBatchScrape(batchId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', `/v1/batch/scrape/${encodeURIComponent(batchId)}`, undefined, requestOptions);
  }

  cancelBatchScrape(batchId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('DELETE', `/v1/batch/scrape/${encodeURIComponent(batchId)}`, undefined, requestOptions);
  }

  previewCrawlParams(params: { url: string; prompt: string }, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/crawl/params-preview', params, requestOptions);
  }

  agent(params: {
    prompt: string;
    urls?: string[];
    /** Ask `prompt` about this stored artifact only; the reply adds `citations`, `citationsDropped` and `artifactChars`. */
    artifactId?: string;
    strictConstrainToURLs?: boolean;
    schema?: Record<string, unknown>;
    effort?: 'low' | 'medium' | 'high';
    maxSteps?: number;
    maxPages?: number;
    maxCredits?: number;
    threadId?: string;
    zeroDataRetention?: boolean;
    async?: boolean;
    safe?: boolean;
    location?: { country?: string; languages?: string[] };
    llm?: { provider?: string; baseUrl?: string; model?: string; apiKey?: string };
  }, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/agent', params, requestOptions);
  }

  getAgent(agentId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', `/v1/agent/${encodeURIComponent(agentId)}`, undefined, requestOptions);
  }

  getAgentTrace(agentId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', `/v1/agent/${encodeURIComponent(agentId)}/trace`, undefined, requestOptions);
  }

  cancelAgent(agentId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('DELETE', `/v1/agent/${encodeURIComponent(agentId)}`, undefined, requestOptions);
  }

  readArtifact(
    blobSha256: string,
    offset = 0,
    limit = 65_536,
    format: 'raw' | 'markdown' = 'raw',
    requestOptions?: EdgeFetchRequestOptions,
  ): Promise<Record<string, unknown>> {
    const query = format === 'markdown' ? 'format=markdown' : 'content=raw&format=json';
    return this.requestJson(
      'GET',
      `/v1/artifacts/${encodeURIComponent(blobSha256)}?${query}&offset=${offset}&limit=${limit}`,
      undefined,
      requestOptions,
    );
  }

  searchArtifact(
    blobSha256: string,
    query: SearchArtifactQuery,
    requestOptions?: EdgeFetchRequestOptions,
  ): Promise<Record<string, unknown>> {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) {
      if (value !== undefined) params.set(key, String(value));
    }
    return this.requestJson(
      'GET',
      `/v1/artifacts/${encodeURIComponent(blobSha256)}/search?${params.toString()}`,
      undefined,
      requestOptions,
    );
  }

  catalog(params: CatalogParams, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('POST', '/v1/catalog', params, requestOptions);
  }

  getCatalog(catalogId: string, requestOptions?: EdgeFetchRequestOptions): Promise<Record<string, unknown>> {
    return this.requestJson('GET', `/v1/catalog/${encodeURIComponent(catalogId)}`, undefined, requestOptions);
  }

  getCatalogRecords(
    catalogId: string,
    filter?: CatalogRecordsFilter,
    requestOptions?: EdgeFetchRequestOptions,
  ): Promise<Record<string, unknown>> {
    const params = new URLSearchParams();
    const appendMulti = (key: string, val?: string | string[]) => {
      if (val === undefined) return;
      if (Array.isArray(val)) {
        for (const item of val) {
          if (item !== undefined && item !== '') params.append(key, item);
        }
      } else if (val !== '') {
        params.append(key, val);
      }
    };
    if (filter) {
      if (filter.offset !== undefined) params.set('offset', String(filter.offset));
      if (filter.limit !== undefined) params.set('limit', String(filter.limit));
      if (filter.cursor !== undefined && filter.cursor !== '') params.set('cursor', filter.cursor);
      appendMulti('vendor', filter.vendor);
      appendMulti('productType', filter.productType);
      appendMulti('tag', filter.tag);
      if (filter.availableOnly !== undefined) params.set('availableOnly', String(filter.availableOnly));
      if (filter.inStockOnly !== undefined) params.set('inStockOnly', String(filter.inStockOnly));
      if (filter.minPrice !== undefined && Number.isFinite(filter.minPrice)) params.set('minPrice', String(filter.minPrice));
      if (filter.maxPrice !== undefined && Number.isFinite(filter.maxPrice)) params.set('maxPrice', String(filter.maxPrice));
      if (filter.query !== undefined && filter.query !== '') params.set('query', filter.query);
      appendMulti('queryFields', filter.queryFields);
      if (filter.fields !== undefined && filter.fields !== '') params.set('fields', filter.fields);
    }
    const qs = params.toString();
    const suffix = qs ? `?${qs}` : '';
    return this.requestJson(
      'GET',
      `/v1/catalog/${encodeURIComponent(catalogId)}/records${suffix}`,
      undefined,
      requestOptions,
    );
  }
}
