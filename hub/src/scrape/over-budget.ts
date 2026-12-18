/** Pages too large for the Worker: extraction on a Go node, or the raw body as an artifact, and the isolate memory lease. */

import { resolveValidatedFinalUrl } from '../overflow';
import { detectPromptInjection } from '../scrape-advanced';
import {
  MAX_ARTIFACT_CONTENT_BYTES,
  SCRAPE_PIPELINE_VERSION,
  writeArtifactToR2,
  writePrivateArtifactToR2,
  type ArtifactRetention,
} from '../storage';
import { classifyContentState, classifyWafAndChallenge, type WafClassification } from '../waf';
import { acquireIsolateByteBudget, MAX_WASM_INPUT_BYTES, type IsolateBudgetLease } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache } from './cache';
import type { FetchPlan } from './fetch-plan';
import { finalizeScrapedMarkdown } from './markdown';
import { getItemTrace, recordItemBypassOnSpan, type FetchedPage } from './page-fetch';
import type { ScrapeRequest } from './request';
import {
  exactUtf8ByteLen,
  redactPiiText,
  sanitizeScrapedMetadataField,
  sanitizeScrapedTextOut,
  SCRAPE_UTF8_ENCODER,
} from './text';
import type { ScrapeReply } from './types';

export async function buildOverBudgetEdgeResponse(
  request: ScrapeRequest,
  plan: FetchPlan,
  rawForArtifact: string,
  curItem: Record<string, unknown>,
  viaUsed: string,
): Promise<ScrapeReply> {
  const {
    isPrivateScrape,
    env,
    payload,
    userId,
    normalizedUrl,
    selfHost,
    redactPii,
    includeImages,
    maxChars,
    stringFormats,
  } = request;
  const { retentionMode } = plan;
  await deleteOptionsScrapeCacheIfNoCache(request);
  let overArt = !isPrivateScrape
    ? (curItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined)
    : undefined;
  if (!overArt?.blobSha256 && env.ARTIFACTS && payload.ephemeral !== true && rawForArtifact.length > 0) {
    try {
      const rawBytes = SCRAPE_UTF8_ENCODER.encode(rawForArtifact);
      if (rawBytes.byteLength <= MAX_ARTIFACT_CONTENT_BYTES) {
        const effRet: ArtifactRetention = retentionMode === 'stored' ? 'stored' : 'transient';
        const stored = isPrivateScrape
          ? await writePrivateArtifactToR2({
              bucket: env.ARTIFACTS,
              userId,
              rawBytes,
              retention: effRet,
            })
          : await writeArtifactToR2({
              bucket: env.ARTIFACTS,
              rawBytes,
              retention: effRet,
            });
        overArt = {
          blobSha256: stored.blobSha256,
          contentSha256: stored.contentSha256,
        };
      }
    } catch {
      // Non-fatal if R2 artifact storage fails.
    }
  }
  const overFinalUrl = resolveValidatedFinalUrl(curItem.finalUrl, normalizedUrl, selfHost);
  const overItemTrace = getItemTrace(curItem);
  const overTitle =
    typeof curItem.title === 'string' && curItem.title.trim()
      ? sanitizeScrapedMetadataField(redactPii ? redactPiiText(curItem.title) : curItem.title, 512)
      : undefined;
  const overCt = typeof curItem.contentType === 'string' ? curItem.contentType : undefined;
  const isOverOriginMarkdown = Boolean(
    curItem.contentSource === 'origin-markdown' ||
      (rawForArtifact &&
        !/^(?:<!doctype\b|<html\b)/i.test(rawForArtifact.trimStart().slice(0, 64)) &&
        typeof overCt === 'string' &&
        /^text\/(?:x-)?markdown\s*(?:;|$)/i.test(overCt.trim())),
  );
  if (isOverOriginMarkdown && rawForArtifact.length > 0) {
    const cleanOverRaw = redactPii ? redactPiiText(rawForArtifact) : rawForArtifact;
    const cutSanitized = finalizeScrapedMarkdown(cleanOverRaw, {
      isPdf: false,
      includeImages,
      maxChars,
      baseUrl: overFinalUrl,
      preserveOriginMarkdown: true,
    });
    return {
      status: 200,
      via: viaUsed,
      body: {
        ok: true,
        cached: false,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        url: normalizedUrl,
        finalUrl: overFinalUrl,
        status: typeof curItem.status === 'number' ? curItem.status : 200,
        via: viaUsed,
        contentSource: 'origin-markdown' as const,
        contentState: 'active' as const,
        rendered: false,
        truncated: true,
        // Sanitized-output coordinates (never raw-body chars, which no page read can serve); the raw body that
        // never reached the sanitizer is reported as `sourceChars`.
        totalChars: cutSanitized.totalChars ?? cutSanitized.markdown.length,
        nextOffset: cutSanitized.nextOffset ?? cutSanitized.markdown.length,
        remainingChars:
          cutSanitized.remainingChars ??
          Math.max(0, (cutSanitized.totalChars ?? cutSanitized.markdown.length) - (cutSanitized.nextOffset ?? cutSanitized.markdown.length)),
        sourceTruncated: true,
        sourceChars: rawForArtifact.length,
        ...(overArt?.contentSha256 ? { contentSha256: overArt.contentSha256 } : {}),
        ...(overArt?.blobSha256 ? { artifactId: overArt.blobSha256 } : {}),
        ...(stringFormats.has('markdown') ? { markdown: cutSanitized.markdown } : {}),
        ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(cutSanitized.markdown) } : {}),
        ...(overItemTrace ? { trace: overItemTrace } : {}),
        metadata: {
          ...(overTitle ? { title: overTitle } : {}),
          ...(overCt ? { contentType: overCt } : {}),
        },
      },
    };
  }
  return {
    status: 200,
    via: viaUsed,
    body: {
      ok: true,
      cached: false,
      ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
      url: normalizedUrl,
      finalUrl: overFinalUrl,
      status: typeof curItem.status === 'number' ? curItem.status : 200,
      via: viaUsed,
      edgeBudgetExceeded: true,
      contentState: 'active' as const,
      rendered: false,
      ...(overArt?.contentSha256 ? { contentSha256: overArt.contentSha256 } : {}),
      ...(overArt?.blobSha256 ? { artifactId: overArt.blobSha256 } : {}),
      ...(stringFormats.has('markdown') ? { markdown: '' } : {}),
      ...(stringFormats.has('text') ? { text: '' } : {}),
      ...(overItemTrace ? { trace: overItemTrace } : {}),
      warnings: [
        overArt?.blobSha256
          ? 'Document too large for edge processing (> 4 MiB WASM input budget); raw artifact stored without truncated sanitization.'
          : 'Document too large for edge processing (> 4 MiB WASM input budget) and no copy was stored. fetch_url returns its raw text.',
      ],
      metadata: {
        ...(overTitle ? { title: overTitle } : {}),
        ...(overCt ? { contentType: overCt } : {}),
      },
    },
  };
}

/**
 * Whether a node-extracted item (primary agent path or offload) can be returned for this request: it must carry
 * non-empty in-budget markdown and, for tag-scoped requests, confirm the node applied the tags.
 */
function nodeResultSatisfiesRequest(offload: NodeOffloadRules, nodeItem: Record<string, unknown> | undefined): boolean {
  const { nodeOffloadBlockedByScoping } = offload;
  if (!nodeItem || nodeItem.outcome !== 'ok' || nodeItem.markdownOverBudget === true) return false;
  const md = typeof nodeItem.markdown === 'string' ? nodeItem.markdown : '';
  if (md.trim().length === 0 || exactUtf8ByteLen(md) > MAX_WASM_INPUT_BYTES) return false;
  return !nodeOffloadBlockedByScoping || nodeItem.contentScopingApplied === true;
}

/** What a Go node can and cannot do for this request. */
interface NodeOffloadRules {
  nodeOffloadBlockedByScoping: boolean;
  nodeOffloadMissingFormats: string[];
}

export function readNodeOffloadRules(request: ScrapeRequest): NodeOffloadRules {
  const { includeTags, excludeTags, stringFormats, attributesSpec, jsonSchemaSpec } = request;
  // The Go node's over-budget extractor produces sanitized markdown only: it does not receive or apply
  // `includeTags` / `excludeTags`, and it returns no raw body for html/rawHtml/product/attributes/json.
  // `jsonFilter` is sent with the offload request and applied on the node to JSON record arrays.
  // Tag-scoped requests: node markdown is only acceptable when the node confirms it applied the include/exclude tags
  // (`contentScopingApplied`); an older node ignores the fields, which would leak excluded content. For other
  // edge-only formats, accept the node markdown but say which formats are unavailable.
  const nodeOffloadBlockedByScoping = includeTags.length > 0 || excludeTags.length > 0;
  const nodeOffloadMissingFormats = [
    ...(['html', 'rawHtml', 'product'] as const).filter((f) => stringFormats.has(f)),
    ...(attributesSpec ? ['attributes'] : []),
    ...(jsonSchemaSpec ? ['json'] : []),
  ];
  return { nodeOffloadMissingFormats, nodeOffloadBlockedByScoping };
}

export async function offloadOverBudgetPage(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  offload: NodeOffloadRules,
): Promise<void> {
  const { rawBase64Explicit, fetchCall, jsonFilterStr, retentionMode, collectionId } = plan;
  const { executeHubFetch, site, source, params, normalizedUrl, selfHost } = request;
  const { nodeOffloadMissingFormats } = offload;
  // Over-budget (> 4 MiB) raw bodies never enter Worker WASM and are never truncated before sanitization.
  // Offload to a connected Go node (`target: 'agent'`) when available, or store the raw artifact and return a clear warning.
  const rawBodyOverBudget =
    !page.isPdfResponse &&
    !rawBase64Explicit &&
    page.rawBodyStr.length > 0 &&
    exactUtf8ByteLen(page.rawBodyStr) > MAX_WASM_INPUT_BYTES;
  if (
    rawBodyOverBudget &&
    page.item.extractedOnNode !== true &&
    !page.fetchResUsed.via.startsWith('agent')
  ) {
    try {
      const offloadCall = {
        ...fetchCall,
        options: {
          ...fetchCall.options,
          maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
        },
        // The node applies `jsonFilter` itself (same Go record chunker as the edge's `chunkJsonRecords`).
        requests: jsonFilterStr ? fetchCall.requests.map((r) => ({ ...r, jsonFilter: jsonFilterStr })) : fetchCall.requests,
      };
      const nodeRes = await executeHubFetch(
        'agent',
        JSON.stringify(offloadCall),
        site,
        `${source}:offload-node`,
        retentionMode,
        false,
        collectionId,
      );
      if (nodeRes.status === 200) {
        const nodeParsed = JSON.parse(nodeRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const nodeItem = nodeParsed.results?.[0];
        // Accept the node result only when it actually produced in-budget markdown. An empty or over-budget node
        // result (e.g. an unformattable >4 MiB sitemap, or origin markdown the node also could not fit) would
        // otherwise discard the raw body and return an empty 200; keeping the raw body lets the edge fallback below
        // cut+sanitize origin markdown or flag `edgeBudgetExceeded` with a warning.
        if (nodeItem && nodeResultSatisfiesRequest(offload, nodeItem)) {
          page.rawBodyStr = '';
          page.fetchResUsed = nodeRes;
          page.item = nodeItem;
          recordItemBypassOnSpan(request, page.item);
          page.postFetchNow = params.now ?? Date.now();
          page.finalUrl = resolveValidatedFinalUrl(page.item.finalUrl, normalizedUrl, selfHost);
          if (nodeOffloadMissingFormats.length > 0) {
            page.nodeOffloadWarnings.push(
              `Document over the 4 MiB edge budget was extracted on a Go node; ${nodeOffloadMissingFormats.join(', ')} ` +
                'require edge processing of the raw page and are unavailable for this response.',
            );
          }
        }
      }
    } catch {
      // Fall through to clean over-budget warning + stored R2 artifact below when no Go node is reachable.
    }
  }
}

export async function replyIfStillOverBudget(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  offload: NodeOffloadRules,
  nodeMdStr: string,
): Promise<ScrapeReply | null> {
  const { nodeOffloadMissingFormats } = offload;
  const { rawBase64Explicit } = plan;
  // Primary agent path: the first fetch itself went to a Go node, which extracted the over-budget page natively and
  // omitted the raw body. Apply the same acceptance rules as the offload path above: an empty node result (e.g. an
  // unformattable sitemap) or tag-scoped markdown the node did not confirm scoping for must not be returned as a
  // normal success; return the flagged over-budget response instead. (`markdownOverBudget` is handled just below.)
  if (page.item.extractedOnNode === true && page.item.markdownOverBudget !== true && !nodeResultSatisfiesRequest(offload, page.item)) {
    const rawToStore = page.rawBodyStr;
    page.rawBodyStr = '';
    return buildOverBudgetEdgeResponse(request, plan, rawToStore, { ...page.item, markdown: '', text: '' }, page.fetchResUsed.via);
  }
  if (page.item.extractedOnNode === true && nodeOffloadMissingFormats.length > 0 && page.nodeOffloadWarnings.length === 0) {
    page.nodeOffloadWarnings.push(
      `Document over the 4 MiB edge budget was extracted on a Go node; ${nodeOffloadMissingFormats.join(', ')} ` +
        'require edge processing of the raw page and are unavailable for this response.',
    );
  }

  if (
    page.item.markdownOverBudget === true ||
    (!page.isPdfResponse &&
      !rawBase64Explicit &&
      ((page.item.bodyOmitted === true && page.item.extractedOnNode !== true) ||
        (page.rawBodyStr.length > 0 && exactUtf8ByteLen(page.rawBodyStr) > MAX_WASM_INPUT_BYTES) ||
        (nodeMdStr.length > 0 && exactUtf8ByteLen(nodeMdStr) > MAX_WASM_INPUT_BYTES)))
  ) {
    const rawToStore = page.rawBodyStr;
    page.rawBodyStr = '';
    return buildOverBudgetEdgeResponse(request, plan, rawToStore, page.item, page.fetchResUsed.via);
  }
  return null;
}

export async function leaseIsolateMemory(page: FetchedPage, nodeMdStr: string): Promise<IsolateBudgetLease | null> {
  // A per-isolate in-flight byte semaphore (`MAX_ISOLATE_IN_FLIGHT_BYTES` = 12 MiB) prevents concurrent
  // multi-MiB requests in the same 128 MiB Worker isolate from stacking in V8 + WASM linear memory.
  const estWorkBytes = Math.min(
    MAX_WASM_INPUT_BYTES,
    Math.max(65_536, page.rawBodyStr.length > 0 ? page.rawBodyStr.length : nodeMdStr.length),
  );
  const isolateLease = await acquireIsolateByteBudget(estWorkBytes, 200);
  return isolateLease;
}

/** No memory lease: a Go node may still extract a large page, else the caller is told to retry. */
export async function replyWhileIsolateBusy(
  request: ScrapeRequest,
  plan: FetchPlan,
  page: FetchedPage,
  offload: NodeOffloadRules,
): Promise<ScrapeReply> {
  const { nodeOffloadBlockedByScoping, nodeOffloadMissingFormats } = offload;
  const { jsonFilterStr, fetchCall, retentionMode, collectionId } = plan;
  const {
    executeHubFetch,
    site,
    source,
    normalizedUrl,
    selfHost,
    checkPromptInjection,
    redactPii,
    includeImages,
    maxChars,
    isPrivateScrape,
    stringFormats,
  } = request;
  await deleteOptionsScrapeCacheIfNoCache(request);
  // Same constraint as the over-budget offload: the node markdown ignores include/exclude tags and carries no raw
  // body, so requests that need those get the retryable 429 below instead of a silently different response.
  if (
    !nodeOffloadBlockedByScoping &&
    nodeOffloadMissingFormats.length === 0 &&
    // An in-budget body is not re-extracted by the node's over-budget path, so `jsonFilter` would not apply.
    !jsonFilterStr &&
    page.item.extractedOnNode !== true &&
    !page.fetchResUsed.via.startsWith('agent') &&
    page.rawBodyStr.length >= 1_048_576
  ) {
    try {
      const busyOffloadRes = await executeHubFetch(
        'agent',
        JSON.stringify({
          ...fetchCall,
          options: { ...fetchCall.options, maxInlineBodyBytes: MAX_WASM_INPUT_BYTES },
        }),
        site,
        `${source}:busy-offload`,
        retentionMode,
        false,
        collectionId,
      );
      if (busyOffloadRes.status === 200) {
        const busyParsed = JSON.parse(busyOffloadRes.bodyText) as { results?: Array<Record<string, unknown>> };
        const busyItem = busyParsed.results?.[0];
        if (busyItem?.outcome === 'ok' && typeof busyItem.markdown === 'string' && busyItem.markdown.length < 524_288) {
          const smallLease = await acquireIsolateByteBudget(Math.max(65_536, busyItem.markdown.length), 100);
          if (smallLease) {
            page.rawBodyStr = '';
            page.fetchResUsed = busyOffloadRes;
            page.item = busyItem;
            recordItemBypassOnSpan(request, page.item);
            const busyTrace = getItemTrace(busyItem);
            page.finalUrl = resolveValidatedFinalUrl(page.item.finalUrl, normalizedUrl, selfHost);
            try {
              // The busy shortcut must apply the same guards as the main pipeline before returning node
              // content: WAF/challenge interstitials, the prompt-injection gate, and content-state classification.
              const busyStatus = typeof busyItem.status === 'number' ? busyItem.status : 200;
              const busyRawTitle = typeof busyItem.title === 'string' ? busyItem.title : '';
              const busyWaf =
                (busyItem.waf && typeof busyItem.waf === 'object' ? (busyItem.waf as WafClassification) : null) ??
                classifyWafAndChallenge({ status: busyStatus, rawBody: busyItem.markdown });
              if (busyWaf) {
                return {
                  status: 403,
                  via: busyOffloadRes.via,
                  body: {
                    ok: false,
                    url: normalizedUrl,
                    finalUrl: page.finalUrl,
                    outcome: 'challenge',
                    status: busyStatus,
                    problem: busyWaf.summary,
                    waf: busyWaf,
                    ...(busyTrace ? { trace: busyTrace } : {}),
                  },
                };
              }
              if (checkPromptInjection) {
                const piBusy = detectPromptInjection({ markdown: `${busyRawTitle}\n${busyItem.markdown}` });
                if (piBusy.detected) {
                  await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
                  return {
                    status: 403,
                    via: busyOffloadRes.via,
                    body: {
                      ok: false,
                      url: normalizedUrl,
                      finalUrl: page.finalUrl,
                      error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
                      message: `Prompt injection guard blocked page content (${piBusy.triggers.join(', ')})`,
                      triggers: piBusy.triggers,
                      ...(busyTrace ? { trace: busyTrace } : {}),
                    },
                  };
                }
              }
              const busyContentState = classifyContentState({
                status: busyStatus,
                url: normalizedUrl,
                finalUrl: page.finalUrl,
                title: busyRawTitle,
                markdown: busyItem.markdown,
                rendered: false,
                nowMs: Date.now(),
              });
              const safeNodeMd = finalizeScrapedMarkdown(
                redactPii ? redactPiiText(busyItem.markdown) : busyItem.markdown,
                { isPdf: false, includeImages, maxChars, baseUrl: page.finalUrl },
              );
              const nodeTitle = sanitizeScrapedMetadataField(
                typeof busyItem.title === 'string' ? (redactPii ? redactPiiText(busyItem.title) : busyItem.title) : undefined,
                512,
              );
              const nodeArt = !isPrivateScrape
                ? (busyItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined)
                : undefined;
              return {
                status: 200,
                via: busyOffloadRes.via,
                body: {
                  ok: true,
                  cached: false,
                  ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
                  pipelineVersion: SCRAPE_PIPELINE_VERSION,
                  url: normalizedUrl,
                  finalUrl: page.finalUrl,
                  ...(nodeTitle ? { title: nodeTitle } : {}),
                  status: busyItem.status ?? 200,
                  via: busyOffloadRes.via,
                  extractedOnNode: true,
                  contentState: busyContentState.state,
                  ...(busyContentState.reason ? { contentStateReason: busyContentState.reason } : {}),
                  rendered: false,
                  ...(nodeArt?.contentSha256 ? { contentSha256: nodeArt.contentSha256 } : {}),
                  ...(nodeArt?.blobSha256 ? { artifactId: nodeArt.blobSha256 } : {}),
                  ...(stringFormats.has('markdown') ? { markdown: safeNodeMd.markdown } : {}),
                  ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(safeNodeMd.markdown) } : {}),
                  ...(busyTrace ? { trace: busyTrace } : {}),
                  metadata: {
                    ...(nodeTitle ? { title: nodeTitle } : {}),
                    ...(typeof busyItem.contentType === 'string' ? { contentType: busyItem.contentType } : {}),
                  },
                },
              };
            } finally {
              smallLease.release();
            }
          }
        }
      }
    } catch {
      // Fall through to HTTP 429 rejection below.
    }
  }
  page.rawBodyStr = '';
  return {
    status: 429,
    via: 'hub',
    retryAfter: '1',
    body: {
      ok: false,
      url: normalizedUrl,
      outcome: 'rate_limited',
      error: 'isolate_memory_busy',
      retryable: true,
      status: 429,
      message: 'Worker isolate memory budget busy with concurrent multi-MiB documents; retry shortly.',
    },
  };
}
