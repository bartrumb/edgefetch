/** Reads a scrape request: target URL, formats, page options, limits, official API key and cache identity. */

import type { HubFetchExecutor } from '../map-crawl';
import {
  clampMaxAgeMsByPolicy,
  resolveAdapterPolicyById,
  resolveAdapterPolicyForUrl,
  type AdapterPolicy,
} from '../adapter-policy';
import {
  buildKeyRequiredResponse,
  computeCallerApiKeysScopeHash,
  hasExplicitCallerApiKeys,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiKey,
  type ApiKeyVaultStore,
  type ResolveOfficialApiKeyResult,
} from '../api-keys';
import { buildDetectOnlyErrorResponse, classifyDetectOnly, type DetectOnlyClassification } from '../detect-only';
import { hasHtmlSiteAdapterForHost, resolveSiteExtractorTwin } from '../extractors/registry';
import { checkUnboundedTwinEndpointGuard } from '../extractors/twin-companions';
import type { SiteExtractorTwin } from '../extractors/types';
import { sha256HexString } from '../storage';
import type { McpVaultStore } from '../mcp-vault';
import { setActiveSpanAttribute, type RequestTracer } from '../otel';
import { validatePublicHttpsTargetUrl } from '../overflow';
import { normalizeInlineBrowserActions, parsePdfParserOptions } from '../scrape-advanced';
import { normalizeSpaFallbackMode, type SpaFallbackMode } from '../spa-fallback';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasAnyCallerCookies,
  hasAnyCallerHeader,
  normalizeCallerHeadersRecord,
  normalizeVisibility,
  resolveAllowPageKeyTwins,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  type ArtifactVisibility,
  type OptionalStorageBindings,
} from '../storage';
import {
  DEFAULT_WIKIPEDIA_MAX_AGE_MS,
  parseWikipediaArticleUrl,
  waybackRawSnapshotUrl,
  type ParsedWikipediaArticle,
} from '../wikipedia';
import { hashCallerCookies } from './cache';
import { shouldAutoProbeOriginLlms } from './llms-txt';
import type { ScrapeCallParams, ScrapeRequestPayload, StepOutcome } from './types';

/** Who asks, and for which URL. */
interface ScrapeTarget {
  payload: ScrapeRequestPayload;
  env: OptionalStorageBindings;
  normalizedUrl: string;
  selfHost: string | undefined;
  parsedUrl: URL;
  now: number;
  parsedWikiArticle: ParsedWikipediaArticle | null;
  /** The host may be read only for its JSON-LD. */
  detectOnlyJsonLdOnly: boolean;
  userId: string;
  apiKeyVaultStore: ApiKeyVaultStore | undefined;
  mcpVaultStore: McpVaultStore | undefined;
  visibility: ArtifactVisibility;
  isPrivateScrape: boolean;
  hasCallerApiKeys: boolean;
  source: string;
  executeHubFetch: HubFetchExecutor;
  sleepFn: (ms: number) => Promise<void>;
  detectOnlyHit: DetectOnlyClassification | null;
}

/** Checks the caller and the URL, and refuses targets no step may fetch. */
function resolveScrapeTarget(
  params: ScrapeCallParams,
  activeTracer: RequestTracer | null,
): StepOutcome<ScrapeTarget> {
  const {
    payload,
    env,
    executeHubFetch,
    source = 'scrape',
    selfHost,
    userId = 'owner',
    now = Date.now(),
    sleepFn = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms)),
    apiKeyVaultStore,
    mcpVaultStore,
  } = params;
  const hasCallerApiKeys = hasExplicitCallerApiKeys(payload, payload.headers);
  const visibility = normalizeVisibility(payload.visibility, payload.headers, {
    cookies: (payload as { cookies?: unknown }).cookies,
    preferMcp:
      (payload as { useConnectedMcp?: unknown }).useConnectedMcp === true ||
      (payload as { preferMcp?: unknown }).preferMcp === true,
    hasAuthContext: Boolean((payload as { auth?: unknown }).auth),
    hasApiKeys: hasCallerApiKeys,
    userId,
  });
  const isPrivateScrape = visibility === 'private' || sanitizeStorageUserId(userId) !== 'owner';
  const cookieRejection = findCallerCookieRejection(payload);
  if (cookieRejection.rejected) {
    return { reply: { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivateScrape) } };
  }
  const urlCheck = validatePublicHttpsTargetUrl(payload.url, selfHost);
  if (!urlCheck.ok) {
    return { reply: { status: 400, via: 'hub', body: { ok: false, error: 'invalid_url', message: urlCheck.message } } };
  }
  let parsedUrl = urlCheck.url;
  let normalizedUrl = urlCheck.normalized;
  const prelimWikiArticle = parseWikipediaArticleUrl(normalizedUrl);
  if (prelimWikiArticle && (/%20/i.test(parsedUrl.pathname) || /\s/.test(parsedUrl.pathname))) {
    normalizedUrl = prelimWikiArticle.canonicalUrl;
    parsedUrl = new URL(normalizedUrl);
  }
  const parsedWikiArticle = prelimWikiArticle ? parseWikipediaArticleUrl(normalizedUrl) : null;
  // Wayback replay links fetch the raw archived page (`id_`) instead of the script-heavy replay shell.
  if (parsedUrl.hostname.toLowerCase() === 'web.archive.org') {
    const waybackRaw = waybackRawSnapshotUrl(normalizedUrl);
    if (waybackRaw) {
      normalizedUrl = waybackRaw;
      parsedUrl = new URL(normalizedUrl);
    }
  }
  // Target hostname on the scrape span, so adapter coverage can be read per domain from traces (the URL itself is
  // only on sampled child fetch spans). Hostname only, and never for private scrapes.
  if (!isPrivateScrape) {
    setActiveSpanAttribute('edgefetch.target_host', parsedUrl.hostname.toLowerCase(), activeTracer ?? undefined);
  }
  const unboundedBlocked = checkUnboundedTwinEndpointGuard(parsedUrl, normalizedUrl);
  if (unboundedBlocked) {
    setActiveSpanAttribute('edgefetch.outcome', 'skip', activeTracer ?? undefined);
    return { reply: unboundedBlocked };
  }
  const detectOnlyHit = classifyDetectOnly(normalizedUrl);
  if (detectOnlyHit && !detectOnlyHit.allowJsonLdFallback) {
    setActiveSpanAttribute('edgefetch.adapter_id', detectOnlyHit.adapter, activeTracer ?? undefined);
    return { reply: buildDetectOnlyErrorResponse(detectOnlyHit, isPrivateScrape) };
  }
  const detectOnlyJsonLdOnly = Boolean(detectOnlyHit && detectOnlyHit.allowJsonLdFallback);
  return {
    payload,
    env,
    normalizedUrl,
    selfHost,
    parsedUrl,
    now,
    parsedWikiArticle,
    detectOnlyJsonLdOnly,
    userId,
    apiKeyVaultStore,
    mcpVaultStore,
    visibility,
    isPrivateScrape,
    hasCallerApiKeys,
    source,
    executeHubFetch,
    sleepFn,
    detectOnlyHit,
  };
}

interface RequestedFormats {
  stringFormats: Set<string>;
  inlineActions: Array<Record<string, unknown>>;
  screenshotSpec: { fullPage?: boolean; quality?: number; viewport?: { width?: number; height?: number } } | undefined;
  allowPageKeyTwins: boolean;
  hostAdapterPolicy: AdapterPolicy;
  jsonSchemaSpec: { prompt?: string; schema?: Record<string, unknown> } | undefined;
  attributesSpec: Array<{ selector: string; attribute: string }> | undefined;
  changeTrackingSpec: { modes?: string[]; tag?: string } | undefined;
}

/** Reads `formats[]` (names and option objects) and the inline browser actions. */
function readRequestedFormats(caller: ScrapeTarget): StepOutcome<RequestedFormats> {
  const { payload, env, normalizedUrl, selfHost } = caller;
  const allowPageKeyTwins = resolveAllowPageKeyTwins(payload, env);
  const hostAdapterPolicy = resolveAdapterPolicyForUrl(normalizedUrl);

  const rawFormats = Array.isArray(payload.formats) && payload.formats.length > 0 ? payload.formats : ['markdown'];
  const stringFormats = new Set<string>();
  let jsonSchemaSpec: { prompt?: string; schema?: Record<string, unknown> } | undefined;
  let attributesSpec: Array<{ selector: string; attribute: string }> | undefined;
  let screenshotSpec: { fullPage?: boolean; quality?: number; viewport?: { width?: number; height?: number } } | undefined;
  let changeTrackingSpec: { modes?: string[]; tag?: string } | undefined;

  for (const f of rawFormats) {
    if (typeof f === 'string') {
      if (f === 'changeTracking') {
        stringFormats.add('changes');
        changeTrackingSpec = {};
      } else {
        stringFormats.add(f);
      }
    } else if (f && typeof f === 'object' && !Array.isArray(f)) {
      const fObj = f as Record<string, unknown>;
      if (fObj.type === 'json') {
        jsonSchemaSpec = {
          ...(typeof fObj.prompt === 'string' && fObj.prompt.trim() ? { prompt: fObj.prompt.trim() } : {}),
          ...(fObj.schema && typeof fObj.schema === 'object' ? { schema: fObj.schema as Record<string, unknown> } : {}),
        };
      } else if (fObj.type === 'attributes' && Array.isArray(fObj.selectors)) {
        attributesSpec = fObj.selectors
          .filter((s): s is { selector: string; attribute: string } => Boolean(s && typeof s === 'object'))
          .slice(0, 25);
      } else if (fObj.type === 'screenshot') {
        stringFormats.add('screenshot');
        screenshotSpec = {
          ...(typeof fObj.fullPage === 'boolean' ? { fullPage: fObj.fullPage } : {}),
          ...(typeof fObj.quality === 'number' && Number.isFinite(fObj.quality)
            ? { quality: Math.min(100, Math.max(1, Math.floor(fObj.quality))) }
            : {}),
          ...(fObj.viewport && typeof fObj.viewport === 'object'
            ? { viewport: fObj.viewport as { width?: number; height?: number } }
            : {}),
        };
      } else if (fObj.type === 'changeTracking') {
        stringFormats.add('changes');
        changeTrackingSpec = {
          ...(Array.isArray(fObj.modes) ? { modes: fObj.modes.map(String) } : {}),
          ...(typeof fObj.tag === 'string' ? { tag: fObj.tag } : {}),
        };
      }
    }
  }
  if (stringFormats.size === 0 && !jsonSchemaSpec && !attributesSpec) {
    stringFormats.add('markdown');
  }

  const inlineActionsParsed = normalizeInlineBrowserActions(payload.actions, selfHost, 50);
  if (!inlineActionsParsed.ok) {
    return { reply: { status: 400, via: 'hub', body: { ok: false, error: 'invalid_action', message: inlineActionsParsed.message } } };
  }
  const inlineActions = inlineActionsParsed.actions;
  return {
    stringFormats,
    inlineActions,
    screenshotSpec,
    allowPageKeyTwins,
    hostAdapterPolicy,
    jsonSchemaSpec,
    attributesSpec,
    changeTrackingSpec,
  };
}

interface PageOptions {
  rawMaxAge: number;
  mobileEmulation: boolean;
  pdfParserOpts: ReturnType<typeof parsePdfParserOptions>;
  locationObj: Record<string, unknown> | null;
  locationLanguages: string[];
  onlyMainContent: boolean;
  hasCallerHeadersOrCookies: boolean;
  includeTags: string[];
  excludeTags: string[];
  waitForMsOpt: number | undefined;
  waitSelectorOpt: string | undefined;
  includeImages: boolean;
  redactPii: boolean;
  hasCallerCookies: boolean;
  callerCookiesRaw: unknown;
  checkPromptInjection: boolean;
  callerExplicitAccept: string | undefined;
  hasCallerHeaders: boolean;
  maxChars: number | undefined;
  goDiscoverLlms: boolean;
  acceptLanguageOpt: string | undefined;
  mergedHeaders: Record<string, string>;
  discoverLlmsTxt: boolean;
  spaFallbackMode: SpaFallbackMode;
}

/** Reads the options that shape the page request and its content. */
function readPageOptions(caller: ScrapeTarget, formats: RequestedFormats): PageOptions {
  const { payload, normalizedUrl, parsedUrl, now, parsedWikiArticle } = caller;
  const { stringFormats } = formats;
  const pdfParserOpts = parsePdfParserOptions(payload.parsers);
  const mobileEmulation = Boolean(payload.mobile);
  const checkPromptInjection = Boolean(payload.checkPromptInjection);

  const locationObj =
    payload.location && typeof payload.location === 'object' && !Array.isArray(payload.location)
      ? (payload.location as Record<string, unknown>)
      : null;
  const locationLanguages = Array.isArray(locationObj?.languages)
    ? locationObj!.languages
        .filter((l): l is string => typeof l === 'string' && /^[A-Za-z]{2}(?:-[A-Za-z0-9]{2,8})?$/.test(l.trim()))
        .map((l) => l.trim())
    : [];
  const acceptLanguageOpt = locationLanguages.length > 0 ? locationLanguages.join(', ') : undefined;

  const normalizedCallerHeaders = normalizeCallerHeadersRecord(payload.headers);
  const hasCallerAcceptLanguage = Object.keys(normalizedCallerHeaders).some(
    (k) => k.toLowerCase() === 'accept-language',
  );
  const mergedHeaders: Record<string, string> = {
    ...(acceptLanguageOpt && !hasCallerAcceptLanguage ? { 'Accept-Language': acceptLanguageOpt } : {}),
    ...normalizedCallerHeaders,
  };
  let callerExplicitAccept: string | undefined;
  for (const [hk, hv] of Object.entries(mergedHeaders)) {
    if (hk.toLowerCase() === 'accept' && typeof hv === 'string' && hv.trim()) {
      callerExplicitAccept = hv.trim();
      break;
    }
  }
  if (!callerExplicitAccept && typeof (payload as Record<string, unknown>).accept === 'string') {
    const rawPayloadAccept = String((payload as Record<string, unknown>).accept).trim();
    if (rawPayloadAccept) callerExplicitAccept = rawPayloadAccept;
  }
  const hasCallerHeaders = hasAnyCallerHeader(payload.headers);
  const callerCookiesRaw = (payload as { cookies?: unknown }).cookies;
  const hasCallerCookies = hasAnyCallerCookies(callerCookiesRaw);
  const hasCallerHeadersOrCookies = hasCallerHeaders || hasCallerCookies;

  const onlyMainContent = typeof payload.onlyMainContent === 'boolean' ? payload.onlyMainContent : true;
  const includeImages = typeof payload.includeImages === 'boolean' ? payload.includeImages : true;
  const includeTags = Array.isArray(payload.includeTags)
    ? payload.includeTags.filter((s): s is string => typeof s === 'string' && s.trim().length > 0).slice(0, 25)
    : [];
  const excludeTags = Array.isArray(payload.excludeTags)
    ? payload.excludeTags.filter((s): s is string => typeof s === 'string' && s.trim().length > 0).slice(0, 25)
    : [];
  const maxChars =
    typeof payload.maxChars === 'number' && Number.isFinite(payload.maxChars)
      ? Math.min(500_000, Math.max(1, Math.floor(payload.maxChars)))
      : typeof payload.defaultMaxChars === 'number' && Number.isFinite(payload.defaultMaxChars)
        ? Math.min(500_000, Math.max(1, Math.floor(payload.defaultMaxChars)))
        : undefined;
  const explicitDiscoverLlms = typeof payload.discoverLlmsTxt === 'boolean' ? payload.discoverLlmsTxt : undefined;
  const discoverLlmsTxt = explicitDiscoverLlms ?? true;
  // A host with a site adapter already gets structured extraction, so the speculative probe (two extra origin GETs on
  // the node, unpaced unless the host declares a Crawl-delay) only adds work there. An explicit `discoverLlmsTxt: true`
  // or `llmsTxt` format still probes.
  const goDiscoverLlms =
    stringFormats.has('llmsTxt') ||
    (explicitDiscoverLlms !== false &&
      (explicitDiscoverLlms === true || !hasHtmlSiteAdapterForHost(normalizedUrl)) &&
      shouldAutoProbeOriginLlms(parsedUrl, now));
  const redactPii = Boolean(payload.redactPii);
  const spaFallbackMode = normalizeSpaFallbackMode(payload.spaFallback);
  const rawWaitFor =
    typeof payload.waitForMs === 'number' && Number.isFinite(payload.waitForMs)
      ? payload.waitForMs
      : typeof payload.waitFor === 'number' && Number.isFinite(payload.waitFor)
        ? payload.waitFor
        : undefined;
  const waitForMsOpt = rawWaitFor !== undefined ? Math.min(15_000, Math.max(0, Math.floor(rawWaitFor))) : undefined;
  const waitSelectorOpt =
    typeof payload.waitSelector === 'string' && payload.waitSelector.trim()
      ? payload.waitSelector.trim().slice(0, 200)
      : undefined;
  const rawMaxAge =
    typeof payload.maxAgeMs === 'number' && Number.isFinite(payload.maxAgeMs)
      ? payload.maxAgeMs
      : typeof payload.maxAge === 'number' && Number.isFinite(payload.maxAge)
        ? payload.maxAge
        : parsedWikiArticle
          ? DEFAULT_WIKIPEDIA_MAX_AGE_MS
          : 0;
  return {
    rawMaxAge,
    mobileEmulation,
    pdfParserOpts,
    locationObj,
    locationLanguages,
    onlyMainContent,
    hasCallerHeadersOrCookies,
    includeTags,
    excludeTags,
    waitForMsOpt,
    waitSelectorOpt,
    includeImages,
    redactPii,
    hasCallerCookies,
    callerCookiesRaw,
    checkPromptInjection,
    callerExplicitAccept,
    hasCallerHeaders,
    maxChars,
    goDiscoverLlms,
    acceptLanguageOpt,
    mergedHeaders,
    discoverLlmsTxt,
    spaFallbackMode,
  };
}

interface ScrapeLimits {
  earlyRegistryTwin: SiteExtractorTwin | null;
  requestedRenderModeEarly: 'always' | 'auto' | 'off';
  rawRenderModeStrEarly: string;
  blockTrackersOpt: boolean | undefined;
  ocrMode: 'auto' | 'always' | 'off';
  maxPagesCap: number;
  preferOriginMarkdown: boolean;
  maxAgeMs: number;
  isPageKeyTwinUrl: boolean;
  focusQuery: string;
  hasPdfOcr: boolean;
  target: 'auto' | 'agent';
  site: string | undefined;
  effectiveMaxCacheTtlMs: number | undefined;
  timeoutMsOpt: number;
}

/** Reads cache age, timeouts, page caps, OCR mode and dispatch target, with the host adapter's policy applied. */
function readScrapeLimits(
  caller: ScrapeTarget,
  pageOptions: PageOptions,
  formats: RequestedFormats,
): ScrapeLimits {
  const { payload, detectOnlyJsonLdOnly, normalizedUrl, env } = caller;
  const { rawMaxAge, mobileEmulation, pdfParserOpts } = pageOptions;
  const { inlineActions, screenshotSpec, stringFormats, allowPageKeyTwins, hostAdapterPolicy } = formats;
  const rawMaxAgeMs = payload.noCache === true ? 0 : Math.max(0, Math.floor(rawMaxAge));
  const rawRenderModeStrEarly = detectOnlyJsonLdOnly
    ? 'off'
    : typeof payload.renderMode === 'string'
      ? payload.renderMode.trim().toLowerCase()
      : '';
  const requestedRenderModeEarly: 'always' | 'auto' | 'off' = detectOnlyJsonLdOnly
    ? 'off'
    : inlineActions.length > 0 || mobileEmulation || Boolean(screenshotSpec) || stringFormats.has('screenshot')
      ? 'always'
      : rawRenderModeStrEarly === 'always' || rawRenderModeStrEarly === 'browser'
        ? 'always'
        : rawRenderModeStrEarly === 'off'
          ? 'off'
          : 'auto';
  const earlyTwinCandidate = !detectOnlyJsonLdOnly
    ? resolveSiteExtractorTwin(normalizedUrl, { allowPageKeyTwins })
    : null;
  const isPageKeyTwinUrl = Boolean(
    earlyTwinCandidate && (earlyTwinCandidate.requiresPageKeyOptIn || earlyTwinCandidate.authMode === 'page-key'),
  );
  const earlyRegistryTwin =
    earlyTwinCandidate && (requestedRenderModeEarly !== 'always' || earlyTwinCandidate.id === 'walmart')
      ? earlyTwinCandidate
      : null;
  const maxAgeMs = clampMaxAgeMsByPolicy(rawMaxAgeMs, normalizedUrl, earlyRegistryTwin?.id);
  const earlyTwinPolicy = earlyRegistryTwin?.id ? resolveAdapterPolicyById(earlyRegistryTwin.id) : undefined;
  const effectiveMaxCacheTtlMs =
    hostAdapterPolicy.maxCacheTtlMs && earlyTwinPolicy?.maxCacheTtlMs
      ? Math.min(hostAdapterPolicy.maxCacheTtlMs, earlyTwinPolicy.maxCacheTtlMs)
      : (hostAdapterPolicy.maxCacheTtlMs ?? earlyTwinPolicy?.maxCacheTtlMs);
  const timeoutMsOpt =
    typeof payload.timeout === 'number' && Number.isFinite(payload.timeout)
      ? Math.min(120_000, Math.max(1_000, Math.floor(payload.timeout)))
      : 95_000;
  const maxPagesCap =
    pdfParserOpts.maxPagesOverride ??
    (typeof payload.maxPages === 'number' && Number.isFinite(payload.maxPages)
      ? Math.min(500, Math.max(1, Math.floor(payload.maxPages)))
      : 60);
  const ocrMode: 'auto' | 'always' | 'off' =
    pdfParserOpts.ocrModeOverride ??
    (payload.ocr === 'always' || payload.ocr === 'off' ? payload.ocr : 'auto');
  const hasPdfOcr = Boolean(env.PDF_OCR || (env.PDF_OCR_URL?.trim() && env.PDF_OCR_TOKEN?.trim()));
  const target: 'auto' | 'agent' =
    payload.target === 'agent' ? 'agent' : inlineActions.length > 0
        ? 'agent'
        : 'auto';
  const site = typeof payload.site === 'string' && payload.site.trim() ? payload.site.trim() : undefined;

  const focusQuery = typeof payload.query === 'string' ? payload.query.trim() : '';

  const preferOriginMarkdown = payload.preferOriginMarkdown !== false;
  const blockTrackersOpt = typeof payload.blockTrackers === 'boolean' ? payload.blockTrackers : undefined;
  return {
    earlyRegistryTwin,
    requestedRenderModeEarly,
    rawRenderModeStrEarly,
    blockTrackersOpt,
    ocrMode,
    maxPagesCap,
    preferOriginMarkdown,
    maxAgeMs,
    isPageKeyTwinUrl,
    focusQuery,
    hasPdfOcr,
    target,
    site,
    effectiveMaxCacheTtlMs,
    timeoutMsOpt,
  };
}

/** The official API key for this URL, if its adapter needs one. */
interface OfficialKeyScope {
  officialApiKeyResult: ResolveOfficialApiKeyResult | undefined;
  visibility: ArtifactVisibility;
  isPrivateScrape: boolean;
}

/** Resolves the adapter's official API key. A key from the caller or their vault makes the whole scrape private. */
async function resolveOfficialKeyScope(
  caller: ScrapeTarget,
  limits: ScrapeLimits,
  activeTracer: RequestTracer | null,
): Promise<StepOutcome<OfficialKeyScope>> {
  const { payload, env, normalizedUrl, userId, apiKeyVaultStore, mcpVaultStore } = caller;
  const { earlyRegistryTwin } = limits;
  let { visibility, isPrivateScrape } = caller;
  let officialApiKeyResult: ResolveOfficialApiKeyResult | undefined;
  if (earlyRegistryTwin?.authMode === 'key') {
    const envRecord = env as unknown as Record<string, unknown>;
    const vaultMasterKey =
      typeof envRecord.API_KEY_VAULT_MASTER_KEY === 'string' && envRecord.API_KEY_VAULT_MASTER_KEY.trim()
        ? envRecord.API_KEY_VAULT_MASTER_KEY
        : typeof envRecord.VAULT_MASTER_KEY === 'string'
          ? envRecord.VAULT_MASTER_KEY
          : undefined;
    officialApiKeyResult = await resolveOfficialApiKey({
      provider: earlyRegistryTwin.id,
      adapterId: earlyRegistryTwin.id,
      targetUrl: earlyRegistryTwin.fetchUrl,
      userId,
      vaultStore: apiKeyVaultStore,
      mcpVaultStore,
      vaultMasterKey,
      callerApiKeys: (payload as { apiKeys?: unknown }).apiKeys,
      callerHeaders: payload.headers,
      env: envRecord,
    });
    if (officialApiKeyResult.ok && officialApiKeyResult.requiresPrivateVisibility) {
      visibility = 'private';
      isPrivateScrape = true;
    } else if (!officialApiKeyResult.ok && officialApiKeyResult.outcome === 'vault_error') {
      return {
        reply: {
          status: officialApiKeyResult.status,
          via: 'hub',
          body: {
            ok: false,
            success: false,
            outcome: officialApiKeyResult.outcome,
            error: officialApiKeyResult.error,
            adapter: officialApiKeyResult.adapter,
            provider: officialApiKeyResult.provider,
            message: officialApiKeyResult.message,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          },
        },
      };
    } else if (
      !officialApiKeyResult.ok &&
      (isSameApiEndpointOriginAndPath(earlyRegistryTwin.fetchUrl, normalizedUrl) || earlyRegistryTwin.id === 'walmart')
    ) {
      setActiveSpanAttribute('edgefetch.adapter_id', earlyRegistryTwin.id, activeTracer ?? undefined);
      return { reply: buildKeyRequiredResponse({
        adapter: earlyRegistryTwin.id,
        provider: officialApiKeyResult.provider,
        envKeyName: officialApiKeyResult.envKeyName,
        vaultProvider: officialApiKeyResult.vaultProvider,
        message: officialApiKeyResult.message,
        isPrivate: isPrivateScrape,
      }) };
    }
  }
  return { officialApiKeyResult, visibility, isPrivateScrape };
}

interface CacheIdentity {
  baseOptionsCacheEligible: boolean;
  scrapeOptionsHash: string;
  needsLiveHtmlForHashedOptions: boolean;
  hasNonDefaultCacheOptionsWithoutRedact: boolean;
  callerRespectRobots: boolean;
  canUseOptionsR2Cache: boolean;
  hasNonDefaultCacheOptions: boolean;
  needsLiveHtml: boolean;
  hasCustomContentScoping: boolean;
  needsDomForTwin: boolean;
}

/** Hashes every option that changes the output, and decides which caches and shortcuts this scrape may use. */
async function buildCacheIdentity(
  caller: ScrapeTarget,
  formats: RequestedFormats,
  pageOptions: PageOptions,
  limits: ScrapeLimits,
  officialKey: OfficialKeyScope,
): Promise<CacheIdentity> {
  const { officialApiKeyResult } = officialKey;
  const { stringFormats, allowPageKeyTwins, inlineActions, jsonSchemaSpec, attributesSpec } = formats;
  const { payload, hasCallerApiKeys, parsedWikiArticle } = caller;
  const {
    locationObj,
    locationLanguages,
    onlyMainContent,
    mobileEmulation,
    hasCallerHeadersOrCookies,
    includeTags,
    excludeTags,
    waitForMsOpt,
    waitSelectorOpt,
    includeImages,
    pdfParserOpts,
    redactPii,
    hasCallerCookies,
    callerCookiesRaw,
    checkPromptInjection,
    callerExplicitAccept,
    hasCallerHeaders,
  } = pageOptions;
  const { requestedRenderModeEarly, rawRenderModeStrEarly, blockTrackersOpt, ocrMode, maxPagesCap, preferOriginMarkdown } = limits;
  const hasOfficialApiKeyScope = Boolean(officialApiKeyResult?.ok);
  const sortedFormatsForCache = [...stringFormats].sort();
  // `jsonFilter` changes the returned Markdown, so it is part of the cache identity. Trimmed like
  // `jsonFilterStr` below; a blank filter is no filter.
  const jsonFilterForCache = typeof payload.jsonFilter === 'string' ? payload.jsonFilter.trim() : '';
  const locationCacheKey = locationObj
    ? `${typeof locationObj.country === 'string' ? locationObj.country.trim().toUpperCase() : ''}|${locationLanguages.join(',')}`
    : '';
  const hasNonDefaultCacheOptionsWithoutRedact =
    !onlyMainContent ||
    requestedRenderModeEarly === 'always' ||
    (rawRenderModeStrEarly !== '' && rawRenderModeStrEarly !== 'auto') ||
    blockTrackersOpt === false ||
    Boolean(mobileEmulation) ||
    Boolean(locationCacheKey) ||
    hasCallerHeadersOrCookies ||
    hasCallerApiKeys ||
    hasOfficialApiKeyScope ||
    !allowPageKeyTwins ||
    includeTags.length > 0 ||
    excludeTags.length > 0 ||
    waitForMsOpt !== undefined ||
    Boolean(waitSelectorOpt) ||
    !includeImages ||
    Boolean(jsonFilterForCache) ||
    sortedFormatsForCache.join(',') !== 'markdown' ||
    ocrMode !== 'auto' ||
    pdfParserOpts.includePagesArray ||
    pdfParserOpts.includePageMarkers ||
    pdfParserOpts.ocrModeOverride !== undefined ||
    pdfParserOpts.maxPagesOverride !== undefined ||
    maxPagesCap !== 60;
  const hasNonDefaultCacheOptions = hasNonDefaultCacheOptionsWithoutRedact || Boolean(redactPii);
  const cookiesCacheHash = hasCallerCookies ? await hashCallerCookies(callerCookiesRaw) : undefined;
  const apiKeysScopeHash =
    officialApiKeyResult?.ok
      ? officialApiKeyResult.keyScope
      : hasCallerApiKeys
        ? await computeCallerApiKeysScopeHash(payload, payload.headers)
        : undefined;
  const scrapeOptionsHash = await sha256HexString(
    JSON.stringify({
      v: SCRAPE_PIPELINE_VERSION,
      onlyMainContent,
      renderMode: rawRenderModeStrEarly || requestedRenderModeEarly,
      ...(blockTrackersOpt === false ? { blockTrackers: false } : {}),
      mobile: Boolean(mobileEmulation),
      location: locationCacheKey,
      formats: sortedFormatsForCache,
      includeTags: [...includeTags],
      excludeTags: [...excludeTags],
      waitForMs: waitForMsOpt ?? 0,
      waitSelector: waitSelectorOpt ?? '',
      includeImages,
      preferOriginMarkdown,
      redactPii: Boolean(payload.redactPii),
      ...(parsedWikiArticle ? { mwClean: 2 } : {}),
      // Only present when set, so the hash of every request without `jsonFilter` / `cookies` / these options is unchanged.
      ...(jsonFilterForCache ? { jsonFilter: jsonFilterForCache } : {}),
      ...(cookiesCacheHash ? { cookies: cookiesCacheHash } : {}),
      ...(!allowPageKeyTwins ? { allowPageKeyTwins: false } : {}),
      ...(apiKeysScopeHash ? { keyScope: apiKeysScopeHash } : {}),
      ...(ocrMode !== 'auto' ? { ocrMode } : {}),
      ...(pdfParserOpts.includePagesArray ? { pdfPages: true } : {}),
      ...(pdfParserOpts.includePageMarkers ? { pdfPageMarkers: true } : {}),
      ...(pdfParserOpts.ocrModeOverride ? { pdfMode: pdfParserOpts.ocrModeOverride } : {}),
      ...(maxPagesCap !== 60 ? { maxPages: maxPagesCap } : {}),
    }),
  );

  // Serve from verified META D1 + ARTIFACTS R2 cache when maxAgeMs is satisfied and only markdown/metadata are requested.
  const needsLiveHtmlForHashedOptions =
    !preferOriginMarkdown ||
    stringFormats.has('html') ||
    stringFormats.has('rawHtml') ||
    stringFormats.has('rawBase64') ||
    stringFormats.has('product') ||
    stringFormats.has('links') ||
    stringFormats.has('images') ||
    stringFormats.has('branding') ||
    stringFormats.has('llmsTxt') ||
    stringFormats.has('changes') ||
    inlineActions.length > 0 ||
    includeTags.length > 0 ||
    excludeTags.length > 0;

  const needsLiveHtml =
    needsLiveHtmlForHashedOptions ||
    checkPromptInjection ||
    Boolean(callerExplicitAccept) ||
    pdfParserOpts.skipPdfParsing ||
    Boolean(jsonSchemaSpec) ||
    Boolean(attributesSpec);

  const callerRespectRobots =
    typeof payload.respectRobots === 'boolean'
      ? payload.respectRobots
      : typeof payload.robots === 'boolean'
        ? payload.robots
        : true;

  const baseOptionsCacheEligible =
    callerRespectRobots &&
    preferOriginMarkdown &&
    !hasCallerHeaders &&
    !stringFormats.has('html') &&
    !stringFormats.has('rawHtml') &&
    !stringFormats.has('rawBase64') &&
    !stringFormats.has('product') &&
    !stringFormats.has('branding') &&
    !stringFormats.has('screenshot') &&
    !stringFormats.has('llmsTxt') &&
    !stringFormats.has('changes') &&
    !stringFormats.has('summary') &&
    !stringFormats.has('records') &&
    !stringFormats.has('json') &&
    inlineActions.length === 0;

  const canUseOptionsR2Cache =
    baseOptionsCacheEligible &&
    !checkPromptInjection &&
    !callerExplicitAccept &&
    !pdfParserOpts.skipPdfParsing &&
    !jsonSchemaSpec &&
    !attributesSpec;

  const hasCustomContentScoping = !onlyMainContent || includeTags.length > 0 || excludeTags.length > 0;
  const needsDomForTwin =
    hasCustomContentScoping ||
    stringFormats.has('html') ||
    stringFormats.has('rawHtml') ||
    stringFormats.has('images') ||
    stringFormats.has('branding') ||
    stringFormats.has('screenshot') ||
    stringFormats.has('llmsTxt') ||
    stringFormats.has('changes') ||
    inlineActions.length > 0 ||
    pdfParserOpts.skipPdfParsing ||
    includeTags.length > 0 ||
    excludeTags.length > 0 ||
    Boolean(attributesSpec);
  return {
    baseOptionsCacheEligible,
    scrapeOptionsHash,
    needsLiveHtmlForHashedOptions,
    hasNonDefaultCacheOptionsWithoutRedact,
    callerRespectRobots,
    canUseOptionsR2Cache,
    hasNonDefaultCacheOptions,
    needsLiveHtml,
    hasCustomContentScoping,
    needsDomForTwin,
  };
}

/** The whole parsed request. Read-only: nothing after `parseScrapeRequest` changes it. */
export interface ScrapeRequest
  extends ScrapeTarget,
    RequestedFormats,
    PageOptions,
    ScrapeLimits,
    OfficialKeyScope,
    CacheIdentity {
  params: ScrapeCallParams;
  activeTracer: RequestTracer | null;
}

export async function parseScrapeRequest(
  params: ScrapeCallParams,
  activeTracer: RequestTracer | null,
): Promise<StepOutcome<{ request: ScrapeRequest }>> {
  const caller = resolveScrapeTarget(params, activeTracer);
  if (caller.reply) return caller;
  const formats = readRequestedFormats(caller);
  if (formats.reply) return formats;
  const pageOptions = readPageOptions(caller, formats);
  const limits = readScrapeLimits(caller, pageOptions, formats);
  const officialKey = await resolveOfficialKeyScope(caller, limits, activeTracer);
  if (officialKey.reply) return officialKey;
  const cacheIdentity = await buildCacheIdentity(caller, formats, pageOptions, limits, officialKey);
  return {
    request: { params, activeTracer, ...caller, ...formats, ...pageOptions, ...limits, ...officialKey, ...cacheIdentity },
  };
}
