/** Adapter twins: fetches the API or feed behind a page and builds the reply from it. */

import { resolveAdapterPolicyForUrl } from '../adapter-policy';
import {
  buildKeyRequiredResponse,
  isSameApiEndpointOriginAndPath,
  resolveOfficialApiKey,
  type ResolveOfficialApiKeyResult,
} from '../api-keys';
import { resolveSiteExtractorTwin, type TwinFormattedDoc } from '../extractors/registry';
import {
  enrichDockerHubTags,
  enrichZendeskArticleAttachments,
  fetchGovInfoSummaryFallback,
} from '../extractors/twin-companions';
import type { SiteExtractorTwin } from '../extractors/types';
import { setActiveSpanAttribute } from '../otel';
import {
  buildTwinHubRequestSpec,
  decodeWireItemBodyText,
  evaluateTwinResponseRedirect,
  executeKeyedTwinOfficialFetch,
  isFinalTwinChallenge,
  isTwinNotFoundAnswer,
  readNodeSiteDoc,
  runNostrNip11AndNip01AfterHubFetch,
  wireItemHeaders,
} from '../twin-transport';
import { callCoreWasm, MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import type { FetchPlan } from './fetch-plan';
import type { ScrapeRequest } from './request';
import { buildTwinReply, buildTwinSoft404Reply } from './twin-reply';
import type { AdapterAttempts, ScrapeReply, StepOutcome } from './types';

/** Hub dispatch statuses for a twin fetch that mean "try again", not "this endpoint has no data". */
const TRANSIENT_TWIN_DISPATCH_STATUSES: ReadonlySet<number> = new Set([429, 502, 503, 504]);

/** The adapter source's answer so far, as the fetch, fallback and companion steps fill it in. */
export interface TwinAnswer {
  via: string;
  item: Record<string, unknown> | undefined;
  body: string;
  formatted: TwinFormattedDoc | null;
  fetchUrl: string;
  accept: string;
  warnings: string[];
  /** The source answered for good (a bot challenge or not found), so no fallback is tried. */
  isFinal: boolean;
  /** The self-twin redirected to an untrusted host or an error path. */
  untrustedSoft404: boolean;
  /** HTTP status of the dispatch, 0 when nothing was dispatched to a node. */
  dispatchStatus: number;
}

/** The API key for a keyed adapter. `keyMissing` sends a public page without a key to the generic HTML path. */
async function resolveTwinApiKey(
  request: ScrapeRequest,
  registryTwin: SiteExtractorTwin,
  isKeyAuthTwin: boolean,
): Promise<StepOutcome<{ activeKeyRes: ResolveOfficialApiKeyResult | undefined; keyMissing: boolean }>> {
  const {
    officialApiKeyResult,
    env,
    userId,
    apiKeyVaultStore,
    mcpVaultStore,
    payload,
    isPrivateScrape,
    normalizedUrl,
    activeTracer,
  } = request;
  let keyMissing = false;
  let activeKeyRes: ResolveOfficialApiKeyResult | undefined =
    isKeyAuthTwin ? officialApiKeyResult : undefined;
  if (isKeyAuthTwin && !activeKeyRes) {
    const envRecord = env as unknown as Record<string, unknown>;
    const vaultMasterKey =
      typeof envRecord.API_KEY_VAULT_MASTER_KEY === 'string' && envRecord.API_KEY_VAULT_MASTER_KEY.trim()
        ? envRecord.API_KEY_VAULT_MASTER_KEY
        : typeof envRecord.VAULT_MASTER_KEY === 'string'
          ? envRecord.VAULT_MASTER_KEY
          : undefined;
    activeKeyRes = await resolveOfficialApiKey({
      provider: registryTwin.id,
      adapterId: registryTwin.id,
      targetUrl: registryTwin.fetchUrl,
      userId,
      vaultStore: apiKeyVaultStore,
      mcpVaultStore,
      vaultMasterKey,
      callerApiKeys: (payload as { apiKeys?: unknown }).apiKeys,
      callerHeaders: payload.headers,
      env: envRecord,
    });
  }
  if (isKeyAuthTwin && activeKeyRes && !activeKeyRes.ok) {
    if (activeKeyRes.outcome === 'vault_error') {
      return {
        reply: {
          status: activeKeyRes.status,
          via: 'hub',
          body: {
            ok: false,
            success: false,
            outcome: activeKeyRes.outcome,
            error: activeKeyRes.error,
            adapter: activeKeyRes.adapter,
            provider: activeKeyRes.provider,
            message: activeKeyRes.message,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
          },
        },
      };
    }
    if (isSameApiEndpointOriginAndPath(registryTwin.fetchUrl, normalizedUrl) || registryTwin.id === 'walmart') {
      setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
      return { reply: buildKeyRequiredResponse({
        adapter: registryTwin.id,
        provider: activeKeyRes.provider,
        envKeyName: activeKeyRes.envKeyName,
        vaultProvider: activeKeyRes.vaultProvider,
        message: activeKeyRes.message,
        isPrivate: isPrivateScrape,
      }) };
    }
    // Unconfigured key on a public HTML page URL (e.g. trailforks.com/trails/...): fall through cleanly to HTML extractor.
    keyMissing = true;
  }
  return { keyMissing, activeKeyRes };
}

/** An adapter that uses the page's own key first fetches the page, so the page's robots rules apply to it. */
async function isPageRefusedForKeyTwin(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  registryTwin: SiteExtractorTwin,
  isPageKeyTwin: boolean,
): Promise<boolean> {
  const { normalizedUrl, executeHubFetch, target, site, source } = request;
  const { fetchCall, retentionMode, collectionId } = plan;
  let pageRefused = false;
  if (isPageKeyTwin && registryTwin.fetchUrl !== normalizedUrl) {
    try {
      const pageRobotsCall = {
        ...fetchCall,
        requests: fetchCall.requests.map((r) => ({ ...r, kind: 'scrape', renderMode: 'off' })),
      };
      const pageRes = await executeHubFetch(
        target,
        JSON.stringify(pageRobotsCall),
        site,
        `${source}:page-key-robots`,
        retentionMode,
        true,
        collectionId,
      );
      adapters.reusedTwinFetchRes = pageRes;
      if (pageRes.status !== 200) {
        pageRefused = true;
      } else {
        const pageParsed = JSON.parse(pageRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const pageItem = pageParsed.results?.[0];
        if (!pageItem || pageItem.outcome !== 'ok') {
          pageRefused = true;
        }
      }
    } catch {
      pageRefused = true;
    }
  }
  return pageRefused;
}

async function fetchKeyedTwin(
  request: ScrapeRequest,
  plan: FetchPlan,
  registryTwin: SiteExtractorTwin,
  apiKey: string,
  answer: TwinAnswer,
): Promise<ScrapeReply | null> {
  const { normalizedUrl, payload, env, selfHost, now, activeTracer, isPrivateScrape } = request;
  const { htmlFragToMd } = plan;
  const keyOut = await executeKeyedTwinOfficialFetch({
    twin: registryTwin,
    requestedUrl: normalizedUrl,
    apiKey,
    callerApiKeys: (payload as { apiKeys?: unknown }).apiKeys,
    callerHeaders: payload.headers,
    env: env as unknown as Record<string, unknown>,
    fetchFn: env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH,
    selfHost,
    nowMs: now,
  });
  if (!keyOut.ok) {
    if (keyOut.isDirectEndpointError) {
      setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
      return {
        status: keyOut.status,
        via: 'hub:official-api',
        body: {
          ok: false,
          success: false,
          error: keyOut.error,
          adapter: registryTwin.id,
          message: keyOut.message,
          ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        },
      };
    }
  } else {
    answer.body = keyOut.body;
    answer.item = keyOut.item;
    if (answer.body.trim().length > 0) {
      answer.formatted = registryTwin.formatTwin(answer.body, normalizedUrl, htmlFragToMd, wireItemHeaders(answer.item));
    }
  }
  return null;
}

async function fetchNostrTwin(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  registryTwin: SiteExtractorTwin,
  answer: TwinAnswer,
): Promise<void> {
  const { parsedUrl, executeHubFetch, target, hostAdapterPolicy, site, source, normalizedUrl, selfHost, sleepFn, params } = request;
  const { retentionMode, collectionId } = plan;
  const nip11Url = `${parsedUrl.origin}/`;
  answer.fetchUrl = nip11Url;
  const twinPolicy = resolveAdapterPolicyForUrl(nip11Url);
  const twinMinIntervalMs = Math.max(registryTwin.minIntervalMs ?? 0, twinPolicy.minIntervalMs ?? 0);
  const twinRes = await executeHubFetch(
    target,
    JSON.stringify({
      maxSeconds: 45,
      options: {
        includeBody: true,
        respectRobots: true,
        maxBytes: registryTwin.maxBytes ?? MAX_WASM_INPUT_BYTES,
        maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
      },
      requests: [
        buildTwinHubRequestSpec({
          requestId: `twin-${registryTwin.id}`,
          twin: { ...registryTwin, fetchUrl: nip11Url },
          fallbackUaProfile: hostAdapterPolicy.userAgentProfile,
        }),
      ],
    }),
    site,
    `${source}:extractor:${registryTwin.id}`,
    retentionMode,
    true,
    collectionId,
  );
  answer.via = twinRes.via;
  answer.dispatchStatus = twinRes.status;
  if (twinRes.status === 200) {
    const twinParsed = JSON.parse(twinRes.bodyText) as { results?: Array<Record<string, unknown>> };
    answer.item = twinParsed.results?.[0];
    const nostrOut = await runNostrNip11AndNip01AfterHubFetch({
      normalizedUrl,
      nip11Url,
      nostrHost: parsedUrl.hostname.toLowerCase().replace(/\.+$/, ''),
      twinId: registryTwin.id,
      twinItem: answer.item,
      twinMinIntervalMs,
      selfHost,
      sleepFn,
      webSocketFactory: params.webSocketFactory,
    });
    if (nostrOut.trusted) {
      answer.formatted = nostrOut.formatted;
    } else if (answer.item && answer.item.outcome !== 'ok') {
      adapters.reusedTwinFetchRes = twinRes;
    }
  }
}

async function fetchTwinThroughNode(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
  registryTwin: SiteExtractorTwin,
  answer: TwinAnswer,
): Promise<ScrapeReply | null> {
  const {
    executeHubFetch,
    target,
    hostAdapterPolicy,
    normalizedUrl,
    allowPageKeyTwins,
    site,
    source,
    activeTracer,
    isPrivateScrape,
    selfHost,
  } = request;
  const { retentionMode, collectionId, htmlFragToMd } = plan;
  const twinRes = await executeHubFetch(
    target,
    JSON.stringify({
      maxSeconds: 45,
      options: {
        includeBody: true,
        respectRobots: true,
        maxBytes: registryTwin.maxBytes ?? MAX_WASM_INPUT_BYTES,
        maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
      },
      requests: [
        buildTwinHubRequestSpec({
          requestId: `twin-${registryTwin.id}`,
          twin: registryTwin,
          fallbackUaProfile: hostAdapterPolicy.userAgentProfile,
          // A companion fills a gap in the raw feed, so the node must not finish the document without it.
          ...(registryTwin.companion ? {} : { siteDoc: { pageUrl: normalizedUrl, allowPageKeyTwins } }),
        }),
      ],
    }),
    site,
    `${source}:extractor:${registryTwin.id}`,
    retentionMode,
    true,
    collectionId,
  );
  answer.via = twinRes.via;
  answer.dispatchStatus = twinRes.status;

  // A self-twin (the requested URL is the adapter's API endpoint) that fails at dispatch for a transient reason
  // (quota, no free node, gateway timeout) must not fall through to the generic HTML path: that re-fetches the
  // same endpoint and returns an unattributed raw JSON dump that looks like a success. Report it as retryable.
  if (
    twinRes.status !== 200 &&
    TRANSIENT_TWIN_DISPATCH_STATUSES.has(twinRes.status) &&
    isSameApiEndpointOriginAndPath(registryTwin.fetchUrl, normalizedUrl)
  ) {
    setActiveSpanAttribute('edgefetch.adapter_id', registryTwin.id, activeTracer ?? undefined);
    return {
      status: twinRes.status === 429 ? 429 : 503,
      via: twinRes.via,
      body: {
        ok: false,
        success: false,
        outcome: 'adapter_unavailable',
        error: 'adapter_unavailable',
        adapter: registryTwin.id,
        extractorId: registryTwin.id,
        retryable: true,
        upstreamStatus: twinRes.status,
        message: `The ${registryTwin.id} adapter could not fetch its API endpoint right now (HTTP ${twinRes.status}); retry shortly.`,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      },
    };
  }

  if (twinRes.status === 200) {
    const twinParsed = JSON.parse(twinRes.bodyText) as { results?: Array<Record<string, unknown>> };
    answer.item = twinParsed.results?.[0];
    answer.body = (await decodeWireItemBodyText(answer.item, registryTwin.id)).rawBodyStr;
    const redirectCheck = evaluateTwinResponseRedirect({
      twin: registryTwin,
      requestedUrl: normalizedUrl,
      item: answer.item,
      selfHost,
    });
    answer.untrustedSoft404 = redirectCheck.directUntrustedSoft404;
    const twinNodeDoc = readNodeSiteDoc<TwinFormattedDoc>(answer.item, registryTwin.id);
    if (answer.item) delete answer.item.siteDoc;
    if (twinNodeDoc && redirectCheck.trusted) {
      answer.formatted = twinNodeDoc;
    } else if (answer.item && answer.item.outcome === 'ok' && answer.body.trim().length > 0 && redirectCheck.trusted) {
      // A document just under the twin's maxBytes can still overflow the WASM input ceiling once wrapped in the
      // request (npm: zod's 4.18 MB packument). Treat that as no result, so fallbackFetchUrl gets its turn
      // instead of the whole adapter failing as twin_exception.
      try {
        answer.formatted = registryTwin.formatTwin(answer.body, normalizedUrl, htmlFragToMd, wireItemHeaders(answer.item));
      } catch {
        answer.formatted = null;
      }
    } else if (registryTwin.fetchUrl === normalizedUrl && answer.item && answer.item.outcome !== 'ok') {
      adapters.reusedTwinFetchRes = twinRes;
    }
    if (!twinNodeDoc && isFinalTwinChallenge(answer.item, registryTwin.fetchUrl, normalizedUrl, answer.body)) {
      answer.formatted = null;
      answer.isFinal = true;
      adapters.reusedTwinFetchRes = twinRes;
    } else if (!twinNodeDoc && isTwinNotFoundAnswer(answer.item, registryTwin, answer.body)) {
      // The item may have been rewritten (a 200 error document reported as the 404 it stands for).
      answer.formatted = null;
      answer.isFinal = true;
      adapters.reusedTwinFetchRes = { ...twinRes, bodyText: JSON.stringify(twinParsed) };
    }
  }
  return null;
}

/** Fills gaps in the source's answer: the fallback endpoint, a companion text, and the GovInfo summary. */
async function completeTwinAnswer(
  request: ScrapeRequest,
  plan: FetchPlan,
  registryTwin: SiteExtractorTwin,
  answer: TwinAnswer,
): Promise<void> {
  const { fetchBoundedTwin, htmlFragToMd } = plan;
  const { normalizedUrl } = request;
  if (
    registryTwin.fallbackFetchUrl &&
    !answer.isFinal &&
    (!answer.formatted || answer.formatted.markdown.trim().length === 0)
  ) {
    const fbUrl = registryTwin.fallbackFetchUrl;
    const fbReply = await fetchBoundedTwin({
      url: fbUrl,
      tag: `${registryTwin.id}-fallback`,
      kind: registryTwin.kind,
      accept: registryTwin.accept,
      trustAdapterId: registryTwin.id,
    }).catch(() => null);
    if (fbReply && fbReply.body.trim()) {
      const fbFmt = registryTwin.formatTwin(fbReply.body, normalizedUrl, htmlFragToMd, wireItemHeaders(fbReply.item));
      if (fbFmt && fbFmt.markdown.trim()) {
        answer.formatted = fbFmt;
        answer.item = fbReply.item;
        answer.body = fbReply.body;
        answer.fetchUrl = fbUrl;
        answer.via = fbReply.via;
      }
    }
  }

  // The served twin document may lack a field the adapter renders (npm: the README, empty in many packuments and
  // absent from per-version documents). Go decides whether it is missing and splices the manifest's companion
  // text in; any companion failure keeps the document as served.
  const companion = registryTwin.companion;
  const companionNeeded = (body: string, field: string): boolean => {
    try {
      return callCoreWasm<{ needed?: boolean }>('twin_needs_companion', { body, field }).needed === true;
    } catch {
      return false; // Too large for WASM: keep the document as served.
    }
  };
  if (
    companion &&
    answer.formatted &&
    answer.formatted.markdown.trim() &&
    answer.body.trim() &&
    companionNeeded(answer.body, companion.intoField)
  ) {
    const companionText = await fetchBoundedTwin({
      url: companion.fetchUrl,
      tag: `${registryTwin.id}-companion`,
      kind: 'text',
      accept: companion.accept,
      trustAdapterId: registryTwin.id,
      maxBytes: companion.maxBytes,
    })
      .then((r) => r?.body ?? '')
      .catch(() => '');
    if (companionText.trim()) {
      // Any failure here, including the merged body overflowing the WASM input ceiling, keeps the document as served.
      try {
        const merged = callCoreWasm<{ merged?: boolean; body?: string }>('merge_twin_companion', {
          body: answer.body,
          field: companion.intoField,
          companion: companionText,
        });
        const withCompanion =
          merged.merged && merged.body
            ? registryTwin.formatTwin(merged.body, normalizedUrl, htmlFragToMd, wireItemHeaders(answer.item))
            : null;
        if (withCompanion && withCompanion.markdown.trim()) {
          answer.formatted = withCompanion;
          answer.body = merged.body!;
        }
      } catch {
        /* keep the document as served */
      }
    }
  }

  const govPrimaryOversized = answer.item?.bodyOmitted === true || answer.item?.truncated === true;
  if (
    registryTwin.id === 'us-cfr-govinfo' &&
    !answer.isFinal &&
    !registryTwin.fetchUrl.includes('/wssearch/getContentDetail') &&
    (!answer.formatted || answer.formatted.markdown.trim().length === 0 || govPrimaryOversized)
  ) {
    const govFallback = await fetchGovInfoSummaryFallback({
      normalizedUrl,
      primaryBodyOmitted: govPrimaryOversized,
      fetchBoundedTwin,
      htmlToMd: htmlFragToMd,
    });
    if (govFallback) {
      answer.formatted = govFallback.formatted;
      answer.item = govFallback.twinItem;
      answer.body = govFallback.rawBody;
      answer.fetchUrl = govFallback.fetchUrl;
      answer.accept = govFallback.accept;
      answer.via = govFallback.via;
      answer.warnings.push(...govFallback.warnings);
    } else if (govPrimaryOversized && answer.formatted && answer.formatted.markdown.trim().length > 0) {
      answer.warnings.push(
        'govinfo.gov full HTML document exceeded the 4 MiB WASM input budget; returned truncated primary HTML.',
      );
    }
  }
}

/** Reads the page from the site adapter's API or feed. Null means the page itself is fetched, with the reason in `adapters`. */
export async function replyFromRegistryTwin(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
): Promise<ScrapeReply | null> {
  const {
    normalizedUrl,
    callerRespectRobots,
    detectOnlyJsonLdOnly,
    allowPageKeyTwins,
    needsDomForTwin,
    selfHost,
    activeTracer,
  } = request;
  const { atsSpec, renderMode, fetchBoundedTwin, htmlFragToMd } = plan;
  // Modular Site Extractor Registry 1-hop JSON / raw / patch twin upgrade (`npm`, `crates.io`, `huggingface.co`,
  // `gitlab.com`, `codeberg.org`, Discourse `/t/<slug>/<id>.json`, `lobste.rs`, Bluesky ATProto, Mastodon, `dev.to`, etc.).
  // Skip when `atsSpec` already queried the ATS API (or on Greenhouse `?error=true` closed-job redirects)
  // so non-existent boards and closed redirects never double-fetch the JSON endpoint.
  const isGreenhouseErrorRedirect = /\.greenhouse\.io\//i.test(normalizedUrl) && /[?&]error=true(?:&|#|$)/i.test(normalizedUrl);
  const registryTwinCandidate =
    callerRespectRobots && !detectOnlyJsonLdOnly && !atsSpec && !isGreenhouseErrorRedirect
      ? resolveSiteExtractorTwin(normalizedUrl, { allowPageKeyTwins })
      : null;
  adapters.registryTwin =
    registryTwinCandidate && ((!needsDomForTwin && renderMode !== 'always') || registryTwinCandidate.id === 'walmart')
      ? registryTwinCandidate
      : null;
  if (adapters.registryTwin) {
    const { registryTwin } = adapters;
    const isPageKeyTwin = Boolean(registryTwin.requiresPageKeyOptIn || registryTwin.authMode === 'page-key');
    const isKeyAuthTwin = registryTwin.authMode === 'key';
    const twinKey = await resolveTwinApiKey(request, registryTwin, isKeyAuthTwin);
    if (twinKey.reply) return twinKey.reply;
    const { keyMissing, activeKeyRes } = twinKey;
    const pageRefused = await isPageRefusedForKeyTwin(request, plan, adapters, registryTwin, isPageKeyTwin);
    if (!keyMissing && !pageRefused) {
      // Why the registry twin did not produce the result, recorded on the span when the scrape falls back to generic.
      let twinFallbackReason = '';
      try {
        const answer: TwinAnswer = {
          via: 'hub:official-api',
          item: undefined,
          body: '',
          formatted: null,
          fetchUrl: registryTwin.fetchUrl,
          accept: registryTwin.accept,
          warnings: [],
          isFinal: false,
          untrustedSoft404: false,
          dispatchStatus: 0,
        };

        if (isKeyAuthTwin && activeKeyRes?.ok) {
          const keyedReply = await fetchKeyedTwin(request, plan, registryTwin, activeKeyRes.apiKey, answer);
          if (keyedReply) return keyedReply;
        } else if (
          registryTwin.id === 'nostr-relays' &&
          callCoreWasm<{ enabled?: boolean }>('nostr_prepare_nip01', { url: normalizedUrl, ...(selfHost ? { selfHost } : {}) }).enabled
        ) {
          await fetchNostrTwin(request, plan, adapters, registryTwin, answer);
        } else {
          const dispatchReply = await fetchTwinThroughNode(request, plan, adapters, registryTwin, answer);
          if (dispatchReply) return dispatchReply;
        }

        await completeTwinAnswer(request, plan, registryTwin, answer);

        if (
          !answer.formatted &&
          !adapters.reusedTwinFetchRes &&
          isKeyAuthTwin &&
          activeKeyRes?.ok &&
          answer.item &&
          answer.item.outcome === 'ok' &&
          (isSameApiEndpointOriginAndPath(registryTwin.fetchUrl, normalizedUrl) || registryTwin.id === 'walmart')
        ) {
          adapters.reusedTwinFetchRes = {
            status: 200,
            via: answer.via,
            bodyText: JSON.stringify({ results: [{ id: `twin-${registryTwin.id}`, ...answer.item }] }),
          };
        }

        if (answer.formatted && answer.item && answer.formatted.markdown.trim().length > 0) {
          if (registryTwin.id === 'zendesk-hc') {
            answer.formatted = await enrichZendeskArticleAttachments({
              normalizedUrl,
              twinFetchUrl: answer.fetchUrl,
              formatted: answer.formatted,
              fetchBoundedTwin,
            });
          } else if (registryTwin.id === 'docker-hub' && !answer.fetchUrl.includes('/tags')) {
            answer.formatted = await enrichDockerHubTags({
              normalizedUrl,
              twinFetchUrl: answer.fetchUrl,
              formatted: answer.formatted,
              fetchBoundedTwin,
              htmlToMd: htmlFragToMd,
            });
          }
          return await buildTwinReply(request, plan, registryTwin, answer, answer.formatted, answer.item);
        }
        if (!answer.formatted && answer.item && answer.untrustedSoft404) {
          return await buildTwinSoft404Reply(request, registryTwin, answer, answer.item);
        }
        twinFallbackReason =
          answer.dispatchStatus !== 0 && answer.dispatchStatus !== 200
            ? `dispatch_http_${answer.dispatchStatus}`
            : !answer.item
              ? 'twin_no_result'
              : answer.item.outcome !== 'ok'
                ? `twin_${String(answer.item.outcome ?? 'error').replace(/[^a-z0-9_]/gi, '_').slice(0, 40)}`
                : 'twin_unformatted';
      } catch {
        // Fall through cleanly to standard HTML fetch when twin endpoint is absent or fails.
        twinFallbackReason = 'twin_exception';
      }
      if (twinFallbackReason) {
        setActiveSpanAttribute('edgefetch.adapter_fallback', `${registryTwin.id}:${twinFallbackReason}`, activeTracer ?? undefined);
        if (twinFallbackReason !== 'twin_unformatted' && twinFallbackReason !== 'twin_not_found') {
          adapters.registryTwinFailure = twinFallbackReason;
        }
      }
    }
  }
  return null;
}
