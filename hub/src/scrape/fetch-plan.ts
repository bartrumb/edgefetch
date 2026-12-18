/** Plans the page fetch: render mode, retention, revalidation and the fetch job itself. */

import { hasHtmlSiteAdapterForHost, resolveSiteExtractorTwin } from '../extractors/registry';
import type { FetchBoundedTwinFn } from '../extractors/twin-companions';
import { resolveAtsPreFetchSpec, type AtsPreFetchSpec } from '../jobs';
import { HTML_PAGE_ACCEPT, MARKDOWN_FOR_AGENTS_ACCEPT } from '../overflow';
import { resolveUserCollectionId } from '../search-index';
import {
  INLINE_HYDRATION_BUDGET_BYTES,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
  type ArtifactRetention,
} from '../storage';
import { isTrustedTwinRedirectUrl } from '../twin-transport';
import { MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import { checkAndRecordWikipediaArticleQuota } from '../wikipedia';
import {
  lookupOptionsScrapeCache,
  lookupRevalidationCandidate,
  type PrivateCachedScrapeRecord,
  type RevalidationCandidate,
} from './cache';
import { extractHtmlDocument } from './html-document';
import type { ScrapeRequest } from './request';
import type { StepOutcome } from './types';

/** How to fetch and what to keep. */
interface FetchMode {
  rawBase64Requested: boolean;
  renderMode: 'always' | 'auto' | 'off' | undefined;
  agentFormats: string[];
  jsonFilterStr: string;
  revalCandidate: RevalidationCandidate | null;
  retentionMode: ArtifactRetention | 'off' | undefined;
  collectionId: string | undefined;
  scopedUserCollectionId: string | undefined;
  waybackFallback: boolean;
  optRevalCandidate: PrivateCachedScrapeRecord | null;
  d1RevalCandidate: RevalidationCandidate | null;
  rawBase64Explicit: boolean;
  effectiveRenderMode: 'always' | 'auto' | 'off';
}

async function resolveFetchMode(request: ScrapeRequest): Promise<StepOutcome<FetchMode>> {
  const {
    stringFormats,
    pdfParserOpts,
    detectOnlyJsonLdOnly,
    payload,
    inlineActions,
    mobileEmulation,
    screenshotSpec,
    userId,
    visibility,
    isPrivateScrape,
    effectiveMaxCacheTtlMs,
    callerRespectRobots,
    env,
    blockTrackersOpt,
    parsedWikiArticle,
    source,
    now,
    normalizedUrl,
    allowPageKeyTwins,
    hasCallerHeaders,
    hasCallerCookies,
    needsLiveHtml,
    hasNonDefaultCacheOptionsWithoutRedact,
    isPageKeyTwinUrl,
    selfHost,
    canUseOptionsR2Cache,
    ocrMode,
    scrapeOptionsHash,
  } = request;
  const agentFormats = [...stringFormats].filter((f) =>
    ['markdown', 'text', 'html', 'rawHtml', 'rawBase64', 'links', 'images', 'branding', 'screenshot'].includes(f),
  );
  if (pdfParserOpts.skipPdfParsing && !agentFormats.includes('rawBase64')) {
    agentFormats.push('rawBase64');
  }
  if (agentFormats.length === 0) agentFormats.push('markdown');

  const rawRenderModeStr = detectOnlyJsonLdOnly
    ? 'off'
    : typeof payload.renderMode === 'string'
      ? payload.renderMode.trim().toLowerCase()
      : '';
  const renderMode: 'always' | 'auto' | 'off' | undefined = detectOnlyJsonLdOnly
    ? 'off'
    : inlineActions.length > 0 || mobileEmulation || Boolean(screenshotSpec)
      ? 'always'
      : rawRenderModeStr === 'always' || rawRenderModeStr === 'browser'
        ? 'always'
        : rawRenderModeStr === 'auto' || rawRenderModeStr === 'off'
          ? rawRenderModeStr
          : stringFormats.has('screenshot')
            ? 'always'
            : undefined;
  const effectiveRenderMode: 'always' | 'auto' | 'off' = renderMode ?? 'auto';
  const jsonFilterStr = typeof payload.jsonFilter === 'string' ? payload.jsonFilter.trim() : '';
  const waybackFallback = Boolean(payload.waybackFallback);
  let scopedUserCollectionId: string | undefined;
  if (typeof payload.collectionId === 'string' && payload.collectionId.trim()) {
    const resolvedColl = resolveUserCollectionId(payload.collectionId, userId, visibility);
    if (!resolvedColl.ok) {
      return {
        reply: {
          status: resolvedColl.status,
          via: 'hub',
          body: { ok: false, error: resolvedColl.error, message: 'Invalid or unauthorized collectionId' },
        },
      };
    }
    scopedUserCollectionId = resolvedColl.scopedId;
  }
  const collectionId = isPrivateScrape ? undefined : scopedUserCollectionId;
  const hasShortCacheTtlCap = Boolean(effectiveMaxCacheTtlMs && effectiveMaxCacheTtlMs <= 86_400_000);
  const retentionMode: ArtifactRetention | 'off' | undefined =
    payload.ephemeral === true || isPrivateScrape || !callerRespectRobots
      ? 'off'
      : env.ARTIFACTS && env.META && blockTrackersOpt !== false && !hasShortCacheTtlCap
        ? 'stored'
        : env.ARTIFACTS
          ? 'transient'
          : undefined;

  if (parsedWikiArticle) {
    const wikiQuota = checkAndRecordWikipediaArticleQuota({
      callerKey: userId || source,
      host: parsedWikiArticle.host,
      now,
    });
    if (!wikiQuota.allowed) {
      return {
        reply: {
          status: 429,
          via: 'policy',
          body: { ...wikiQuota.block },
        },
      };
    }
  }

  // Look up stored ETag / Last-Modified validators in META D1 (or the options-scoped R2 cache on a Wikipedia refresh) when a
  // verified derived document already exists.
  // The stored document is the generic derivation of the raw page, so a URL an explicit adapter claims (a host HTML
  // adapter or a registry/API twin) never takes this shortcut: a 304 there would serve generic Markdown with no
  // extractorId in place of the adapter's output. Such pages still use the regular `maxAgeMs` caches.
  const urlClaimedByAdapter =
    !detectOnlyJsonLdOnly &&
    (hasHtmlSiteAdapterForHost(normalizedUrl) || resolveSiteExtractorTwin(normalizedUrl, { allowPageKeyTwins }) !== null);
  const d1RevalCandidate =
    callerRespectRobots &&
    !urlClaimedByAdapter &&
    !isPrivateScrape &&
    !hasShortCacheTtlCap &&
    !hasCallerHeaders &&
    !hasCallerCookies &&
    !needsLiveHtml &&
    !hasNonDefaultCacheOptionsWithoutRedact &&
    !isPageKeyTwinUrl &&
    !Boolean(payload.noCache) &&
    renderMode !== 'always' &&
    !scopedUserCollectionId &&
    env.ARTIFACTS &&
    env.META
      ? await lookupRevalidationCandidate({
          bucket: env.ARTIFACTS,
          metaDb: env.META,
          url: normalizedUrl,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          allowPageKeyTwins,
          ...(selfHost ? { selfHost } : {}),
        })
      : null;
  const optRevalCandidate =
    callerRespectRobots &&
    !d1RevalCandidate &&
    parsedWikiArticle !== null &&
    canUseOptionsR2Cache &&
    !Boolean(payload.noCache) &&
    ocrMode !== 'always' &&
    renderMode !== 'always' &&
    !scopedUserCollectionId &&
    env.ARTIFACTS
      ? await lookupOptionsScrapeCache({
          bucket: env.ARTIFACTS,
          isPrivate: isPrivateScrape,
          userId,
          url: normalizedUrl,
          optionsHash: scrapeOptionsHash,
          maxAgeMs: 365 * 24 * 60 * 60_000,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          now,
        }).then((rec) => (rec && (rec.etag || rec.lastModified) ? rec : null))
      : null;
  const revalCandidate = d1RevalCandidate ?? optRevalCandidate;

  const rawBase64Explicit = stringFormats.has('rawBase64');
  const rawBase64Requested = rawBase64Explicit || pdfParserOpts.skipPdfParsing;
  return {
    rawBase64Requested,
    renderMode,
    agentFormats,
    jsonFilterStr,
    revalCandidate,
    retentionMode,
    collectionId,
    scopedUserCollectionId,
    waybackFallback,
    optRevalCandidate,
    d1RevalCandidate,
    rawBase64Explicit,
    effectiveRenderMode,
  };
}

/** The job a node runs for the page itself. */
function buildFetchCall(request: ScrapeRequest, mode: FetchMode) {
  const {
    timeoutMsOpt,
    callerRespectRobots,
    goDiscoverLlms,
    normalizedUrl,
    pdfParserOpts,
    callerExplicitAccept,
    preferOriginMarkdown,
    stringFormats,
    onlyMainContent,
    includeTags,
    excludeTags,
    needsLiveHtml,
    hasCustomContentScoping,
    redactPii,
    blockTrackersOpt,
    mobileEmulation,
    screenshotSpec,
    acceptLanguageOpt,
    waitForMsOpt,
    waitSelectorOpt,
    maxPagesCap,
    hostAdapterPolicy,
    mergedHeaders,
    inlineActions,
    env,
    isPrivateScrape,
    payload,
    userId,
    checkPromptInjection,
  } = request;
  const { rawBase64Requested, renderMode, agentFormats, jsonFilterStr, revalCandidate, retentionMode } = mode;
  const fetchCall = {
    maxSeconds: Math.max(30, Math.ceil(timeoutMsOpt / 1_000) + 15),
    options: {
      includeBody: true,
      respectRobots: callerRespectRobots,
      maxBytes: 16 * 1024 * 1024,
      maxInlineBodyBytes: rawBase64Requested ? INLINE_HYDRATION_BUDGET_BYTES : MAX_WASM_INPUT_BYTES,
      timeoutMs: timeoutMsOpt,
      discoverLlms: goDiscoverLlms,
    },
    requests: [
      {
        id: 'scrape-1',
        url: normalizedUrl,
        kind: pdfParserOpts.skipPdfParsing ? 'binary' : renderMode === 'always' ? 'render' : 'scrape',
        ...(!pdfParserOpts.skipPdfParsing
          ? {
              accept:
                callerExplicitAccept ??
                (!preferOriginMarkdown ||
                stringFormats.has('html') ||
                stringFormats.has('rawHtml') ||
                hasHtmlSiteAdapterForHost(normalizedUrl)
                  ? HTML_PAGE_ACCEPT
                  : MARKDOWN_FOR_AGENTS_ACCEPT),
            }
          : callerExplicitAccept
            ? { accept: callerExplicitAccept }
            : {}),
        formats: agentFormats,
        onlyMainContent,
        // A Go node that extracts an over-budget page itself (primary agent path or offload) applies these too and
        // confirms with `contentScopingApplied`; see `nodeResultSatisfiesRequest`.
        ...(includeTags.length > 0 ? { includeTags } : {}),
        ...(excludeTags.length > 0 ? { excludeTags } : {}),
        ...(jsonFilterStr ? { jsonFilter: jsonFilterStr } : {}),
        discoverLlms: goDiscoverLlms,
        preferLlmsMarkdown: !needsLiveHtml && !hasCustomContentScoping && renderMode !== 'always',
        redactPii,
        ...(revalCandidate?.etag ? { ifNoneMatch: revalCandidate.etag } : {}),
        ...(revalCandidate?.lastModified ? { ifModifiedSince: revalCandidate.lastModified } : {}),
        renderMode: renderMode === 'always' ? 'always' : 'off',
        ...(blockTrackersOpt !== undefined ? { blockTrackers: blockTrackersOpt } : {}),
        ...(mobileEmulation ? { mobile: true } : {}),
        ...(screenshotSpec?.fullPage ? { screenshotFullPage: true } : {}),
        ...(screenshotSpec?.quality ? { screenshotQuality: screenshotSpec.quality } : {}),
        ...(typeof screenshotSpec?.viewport?.width === 'number' ? { viewportWidth: Math.floor(screenshotSpec.viewport.width) } : {}),
        ...(typeof screenshotSpec?.viewport?.height === 'number' ? { viewportHeight: Math.floor(screenshotSpec.viewport.height) } : {}),
        ...(acceptLanguageOpt ? { acceptLanguage: acceptLanguageOpt } : {}),
        ...(waitForMsOpt !== undefined ? { waitForMs: waitForMsOpt } : {}),
        ...(waitSelectorOpt ? { waitSelector: waitSelectorOpt } : {}),
        ...(maxPagesCap ? { maxPages: maxPagesCap } : {}),
        ...(hostAdapterPolicy.userAgentProfile ? { userAgentProfile: hostAdapterPolicy.userAgentProfile } : {}),
        ...(hostAdapterPolicy.minIntervalMs ? { minIntervalMs: hostAdapterPolicy.minIntervalMs } : {}),
        ...(hostAdapterPolicy.maxFetchBytes && !rawBase64Requested ? { maxBytes: hostAdapterPolicy.maxFetchBytes } : {}),
        ...(hostAdapterPolicy.allowTruncatedStream && !rawBase64Requested ? { allowTruncatedStream: true } : {}),
        ...(Object.keys(mergedHeaders).length > 0 ? { headers: mergedHeaders } : {}),
        ...(inlineActions.length > 0 ? { interact: { actions: inlineActions } } : {}),
        // A text or data file over the byte cap is stored as an artifact set (see `largeTextResponse`). Not when the
        // caller asked for checks or bytes that only work on the whole body. A private scrape gets a private set.
        ...(env.ARTIFACTS &&
        (isPrivateScrape
          ? payload.ephemeral !== true && callerRespectRobots && sanitizeStorageUserId(userId) !== 'anonymous'
          : retentionMode && retentionMode !== 'off') &&
        renderMode !== 'always' &&
        inlineActions.length === 0 &&
        !rawBase64Requested &&
        !redactPii &&
        !checkPromptInjection &&
        !hostAdapterPolicy.allowTruncatedStream
          ? { storeLarge: true }
          : {}),
      },
    ],
  };
  return fetchCall;
}

function makeFragmentConverter(request: ScrapeRequest): FetchPlan['htmlFragToMd'] {
  const { includeImages } = request;
  const htmlFragToMd = (frag: string, fragBase?: string) => {
    const sub = extractHtmlDocument(frag, {
      baseUrl: fragBase,
      onlyMainContent: false,
      includeImages,
    });
    return { markdown: sub.markdown, links: sub.links };
  };
  return htmlFragToMd;
}

/** A fetcher for the extra API calls an adapter makes: bounded, robots-respecting, and null on any failure. */
function makeBoundedTwinFetcher(request: ScrapeRequest, mode: FetchMode): FetchBoundedTwinFn {
  const { executeHubFetch, target, site, source, selfHost } = request;
  const { retentionMode, collectionId } = mode;
  const fetchBoundedTwin: FetchBoundedTwinFn = async ({
    url: epUrl,
    tag,
    kind,
    accept,
    trustAdapterId,
    method,
    requestBody,
    contentType,
    headers,
    maxBytes,
  }) => {
    const epRes = await executeHubFetch(
      target,
      JSON.stringify({
        maxSeconds: 25,
        options: {
          includeBody: true,
          respectRobots: true,
          maxBytes: maxBytes && maxBytes > 0 ? Math.min(maxBytes, MAX_WASM_INPUT_BYTES) : MAX_WASM_INPUT_BYTES,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
        },
        requests: [
          {
            id: tag,
            url: epUrl,
            kind,
            accept,
            ...(trustAdapterId !== 'workday-job' && trustAdapterId !== 'workday-board'
              ? { blockCrossOriginRedirects: true }
              : {}),
            ...(method ? { method } : {}),
            ...(requestBody ? { requestBody } : {}),
            ...(contentType ? { contentType } : {}),
            ...(headers && Object.keys(headers).length > 0 ? { headers } : {}),
          },
        ],
      }),
      site,
      `${source}:${tag}`,
      retentionMode,
      true,
      collectionId,
    );
    if (epRes.status !== 200) return null;
    const epParsed = JSON.parse(epRes.bodyText) as { results?: Array<Record<string, unknown>> };
    const epItem = epParsed.results?.[0];
    if (!epItem || epItem.outcome !== 'ok' || !isTrustedTwinRedirectUrl(trustAdapterId, epUrl, epItem, selfHost)) {
      return null;
    }
    const epBody = typeof epItem.body === 'string' && epItem.bodyEncoding !== 'base64' ? epItem.body : '';
    if (!epBody.trim()) return null;
    return { item: epItem, body: epBody, via: epRes.via };
  };
  return fetchBoundedTwin;
}

function resolveAtsRoute(request: ScrapeRequest): Pick<FetchPlan, 'canUseAtsAdapter' | 'atsSpec'> {
  const {
    detectOnlyJsonLdOnly,
    hasCustomContentScoping,
    inlineActions,
    stringFormats,
    attributesSpec,
    jsonSchemaSpec,
    callerRespectRobots,
    normalizedUrl,
    payload,
  } = request;
  // Job boards (Ashby, Workday CXS, Greenhouse, Lever) are read from their official APIs first. This runs even when
  // `renderMode: "browser"` / `"always"` is passed so client-hydrated ATS boards always resolve cleanly via their official APIs.
  const canUseAtsAdapter =
    !detectOnlyJsonLdOnly &&
    !hasCustomContentScoping &&
    inlineActions.length === 0 &&
    !stringFormats.has('html') &&
    !stringFormats.has('rawHtml') &&
    !stringFormats.has('rawBase64') &&
    !stringFormats.has('screenshot') &&
    !stringFormats.has('branding') &&
    !attributesSpec &&
    !jsonSchemaSpec;
  const atsSpec =
    callerRespectRobots && canUseAtsAdapter
      ? resolveAtsPreFetchSpec(normalizedUrl, { liteBoard: payload.atsLiteBoard === true })
      : null;
  return { atsSpec, canUseAtsAdapter };
}

/** Everything decided before the first fetch. Read-only. */
export interface FetchPlan extends FetchMode {
  fetchCall: ReturnType<typeof buildFetchCall>;
  /** Converts an HTML fragment from an API answer to Markdown. */
  htmlFragToMd: (frag: string, fragBase?: string) => { markdown: string; links: string[] };
  fetchBoundedTwin: FetchBoundedTwinFn;
  canUseAtsAdapter: boolean;
  /** The job board's official API for this URL, if it has one. */
  atsSpec: AtsPreFetchSpec | null;
}

export async function buildFetchPlan(request: ScrapeRequest): Promise<StepOutcome<{ plan: FetchPlan }>> {
  const mode = await resolveFetchMode(request);
  if (mode.reply) return mode;
  const fetchCall = buildFetchCall(request, mode);
  const htmlFragToMd = makeFragmentConverter(request);
  const fetchBoundedTwin = makeBoundedTwinFetcher(request, mode);
  const { atsSpec, canUseAtsAdapter } = resolveAtsRoute(request);
  return { plan: { ...mode, fetchCall, htmlFragToMd, fetchBoundedTwin, canUseAtsAdapter, atsSpec } };
}
