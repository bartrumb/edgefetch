/** Job boards: reads a posting or board from its official API instead of the page. */

import type { ArtifactSetSummary } from '../artifact-set';
import { sha256HexString } from '../storage';
import { chunkJsonRecords, resolveAtsPreFetchSpec, type AtsFormattedDoc, type AtsPreFetchSpec } from '../jobs';
import { setActiveSpanAttribute } from '../otel';
import { detectPromptInjection } from '../scrape-advanced';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { isFinalTwinChallenge, isTrustedTwinRedirectUrl, readNodeSiteDoc } from '../twin-transport';
import { classifyWafAndChallenge } from '../waf';
import { callCoreWasm, MAX_WASM_INPUT_BYTES } from '../wasm-bridge';
import { deleteOptionsScrapeCacheIfNoCache, putDerivedMarkdownForScrape } from './cache';
import type { FetchPlan } from './fetch-plan';
import { applyQueryFocus, finalizeScrapedMarkdown } from './markdown';
import { applyRecordsMaxCharsBudget, redactPiiDeep, sanitizeRecordUrlsDeep } from './records';
import type { ScrapeRequest } from './request';
import { countTextWords, redactPiiText, sanitizeScrapedMetadataField, sanitizeScrapedTextOut } from './text';
import type { AdapterAttempts, HubFetchReply, ScrapeReply } from './types';

/** The job board API's answer so far. `body` is emptied once formatted, so a multi-MiB board can be reclaimed. */
interface AtsAnswer {
  via: string;
  item: Record<string, unknown> | undefined;
  body: string;
  fetchUrl: string;
}

/** A Greenhouse board too large to fetch whole is fetched again without the job descriptions. */
async function retryWithLiteBoard(
  request: ScrapeRequest,
  plan: FetchPlan,
  atsSpec: AtsPreFetchSpec,
  answer: AtsAnswer,
): Promise<void> {
  const { payload, normalizedUrl, executeHubFetch, target, site, source, selfHost } = request;
  const { retentionMode, collectionId } = plan;
  if (
    (atsSpec.id === 'greenhouse-board' || atsSpec.id === 'greenhouse-eu-board') &&
    payload.atsLiteBoard !== true &&
    answer.item?.outcome !== 'challenge' &&
    answer.item?.outcome !== 'robots_disallowed' &&
    answer.item?.outcome !== 'content_signal_disallowed' &&
    !answer.item?.waf &&
    !(typeof answer.item?.status === 'number' && answer.item.status >= 400 && answer.item.status < 500) &&
    (answer.item?.truncated === true || (answer.item?.outcome === 'error' && !answer.body.trim()))
  ) {
    const liteSpec = resolveAtsPreFetchSpec(normalizedUrl, { liteBoard: true });
    if (liteSpec && liteSpec.fetchUrl !== atsSpec.fetchUrl) {
      const liteRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 45,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: MAX_WASM_INPUT_BYTES,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          },
          requests: [
            {
              id: `ats-${liteSpec.id}-lite`,
              url: liteSpec.fetchUrl,
              method: liteSpec.method,
              kind: liteSpec.kind,
              accept: liteSpec.accept,
            },
          ],
        }),
        site,
        `${source}:ats:${liteSpec.id}:lite`,
        retentionMode,
        true,
        collectionId,
      );
      answer.via = liteRes.via;
      if (liteRes.status === 200) {
        let liteParsed: { results?: Array<Record<string, unknown>> } | null = JSON.parse(liteRes.bodyText) as {
          results?: Array<Record<string, unknown>>;
        };
        (liteRes as { bodyText: string }).bodyText = '';
        const liteItem = liteParsed.results?.[0];
        liteParsed = null;
        const liteBody = typeof liteItem?.body === 'string' && liteItem.bodyEncoding !== 'base64' ? liteItem.body : '';
        if (liteItem && 'body' in liteItem) {
          delete liteItem.body;
        }
        if (
          liteItem &&
          isTrustedTwinRedirectUrl(liteSpec.id, liteSpec.fetchUrl, liteItem, selfHost) &&
          (liteItem.outcome === 'ok' || (liteItem.truncated === true && liteItem.status === 200)) &&
          liteBody.trim().length > 0
        ) {
          answer.item = liteItem;
          answer.body = liteBody;
          answer.fetchUrl = liteSpec.fetchUrl;
        }
      }
    }
  }
}

async function buildAtsReply(
  request: ScrapeRequest,
  plan: FetchPlan,
  atsSpec: AtsPreFetchSpec,
  atsNodeDoc: AtsFormattedDoc | null,
  atsItem: Record<string, unknown>,
  answer: AtsAnswer,
): Promise<ScrapeReply | null> {
  const { jsonFilterStr, htmlFragToMd } = plan;
  const {
    normalizedUrl,
    redactPii,
    includeImages,
    focusQuery,
    maxChars,
    isPrivateScrape,
    checkPromptInjection,
    stringFormats,
    env,
    payload,
    activeTracer,
  } = request;
  const filteredBoard =
    jsonFilterStr && atsSpec.id.endsWith('-board')
      ? chunkJsonRecords({
          rawBody: answer.body,
          contentType: 'application/json',
          url: normalizedUrl,
          jsonFilter: jsonFilterStr,
          htmlToMd: htmlFragToMd,
        })
      : null;
  const formatted = atsNodeDoc ?? atsSpec.format(answer.body, normalizedUrl, htmlFragToMd);
  answer.body = '';
  if (filteredBoard || (formatted && formatted.markdown.trim().length > 0)) {
    const rawAtsMd = filteredBoard ? filteredBoard.markdown : formatted!.markdown;
    const cleanAtsMd = redactPii ? redactPiiText(rawAtsMd) : rawAtsMd;
    const atsShapedFull = finalizeScrapedMarkdown(cleanAtsMd, {
      isPdf: false,
      includeImages,
      baseUrl: normalizedUrl,
    });
    const atsFocused = applyQueryFocus(focusQuery, atsShapedFull.markdown);
    const atsShaped =
      atsFocused.queryFiltered || maxChars !== undefined
        ? finalizeScrapedMarkdown(atsFocused.markdown, {
            isPdf: false,
            includeImages,
            maxChars,
            baseUrl: normalizedUrl,
          })
        : atsShapedFull;
    const atsSet = !isPrivateScrape ? (atsItem.artifactSet as ArtifactSetSummary | undefined) : undefined;
    const atsArt = !isPrivateScrape ? (atsItem.artifact as { blobSha256?: string; contentSha256?: string } | undefined) : undefined;
    const rawAtsTitle = filteredBoard ? filteredBoard.title : formatted!.title;
    const atsTitle = sanitizeScrapedMetadataField(
      rawAtsTitle ? (redactPii ? redactPiiText(rawAtsTitle) : rawAtsTitle) : undefined,
      512,
    );
    const atsDesc = sanitizeScrapedMetadataField(
      formatted?.description ? (redactPii ? redactPiiText(formatted.description) : formatted.description) : undefined,
      2_000,
    );
    const atsJobPostingOut = formatted?.jobPosting
      ? redactPii
        ? redactPiiDeep(sanitizeRecordUrlsDeep(formatted.jobPosting))
        : sanitizeRecordUrlsDeep(formatted.jobPosting)
      : undefined;
    const atsJobsOut =
      formatted?.jobs && !filteredBoard
        ? redactPii
          ? redactPiiDeep(sanitizeRecordUrlsDeep(formatted.jobs))
          : sanitizeRecordUrlsDeep(formatted.jobs)
        : undefined;
    const atsFilteredChunksOut = filteredBoard
      ? redactPii
        ? redactPiiDeep(filteredBoard.chunks)
        : filteredBoard.chunks
      : undefined;
    if (checkPromptInjection) {
      const piAts = detectPromptInjection({
        markdown: [
          atsTitle ?? '',
          atsDesc ?? '',
          atsShapedFull.markdown,
          atsJobPostingOut ? JSON.stringify(atsJobPostingOut) : '',
          atsJobsOut ? JSON.stringify(atsJobsOut) : '',
        ]
          .filter(Boolean)
          .join('\n\n'),
      });
      if (piAts.detected) {
        await deleteOptionsScrapeCacheIfNoCache(request, { force: true });
        return {
          status: 403,
          via: answer.via,
          body: {
            ok: false,
            ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
            url: normalizedUrl,
            finalUrl: normalizedUrl,
            error: 'SCRAPE_PROMPT_INJECTION_DETECTED',
            message: `Prompt injection guard blocked page content (${piAts.triggers.join(', ')})`,
            triggers: piAts.triggers,
          },
        };
      }
    }
    const atsJobsBudgeted =
      !filteredBoard && atsJobsOut !== undefined && maxChars !== undefined
        ? applyRecordsMaxCharsBudget(
            atsJobsOut,
            maxChars,
            stringFormats.has('markdown') ? atsShaped.markdown.length : 0,
            formatted?.total,
            formatted?.returned,
            formatted?.truncated,
            true,
          )
        : {
            records: atsJobsOut,
            total: formatted?.total,
            returned: formatted?.returned,
            truncated: formatted?.truncated,
          };
    let atsMdArtifactId: string | undefined;
    if (atsShaped.truncated && env.ARTIFACTS && atsShapedFull.markdown && payload.ephemeral !== true) {
      const mdSha = await sha256HexString(atsShapedFull.markdown);
      await putDerivedMarkdownForScrape(request, mdSha, atsShapedFull.markdown);
      atsMdArtifactId = `md:${mdSha}`;
    }
    setActiveSpanAttribute('edgefetch.adapter_id', atsSpec.id, activeTracer ?? undefined);
    await deleteOptionsScrapeCacheIfNoCache(request);
    return {
      status: 200,
      via: answer.via,
      body: {
        ok: true,
        cached: false,
        ...(isPrivateScrape ? { visibility: 'private' as const } : {}),
        pipelineVersion: SCRAPE_PIPELINE_VERSION,
        url: normalizedUrl,
        finalUrl: normalizedUrl,
        status: atsItem.status ?? 200,
        via: answer.via,
        extractorId: atsSpec.id,
        detected: { generators: [], adapter: atsSpec.id },
        rendered: false,
        contentState: 'active' as const,
        ...(atsArt?.contentSha256 ? { contentSha256: atsArt.contentSha256 } : {}),
        ...(atsArt?.blobSha256 ? { artifactId: atsArt.blobSha256 } : atsSet ? { artifactId: atsSet.id, artifactSet: atsSet } : {}),
        ...(atsMdArtifactId ? { markdownArtifactId: atsMdArtifactId } : {}),
        ...(atsJobPostingOut ? { jobPosting: atsJobPostingOut } : {}),
        ...(atsJobsBudgeted.records ? { jobs: atsJobsBudgeted.records } : {}),
        ...(atsJobsBudgeted.total !== undefined && !filteredBoard ? { total: atsJobsBudgeted.total } : {}),
        ...(atsJobsBudgeted.returned !== undefined && !filteredBoard ? { returned: atsJobsBudgeted.returned } : {}),
        ...(formatted?.nextCursor !== undefined && !filteredBoard ? { nextCursor: formatted.nextCursor } : {}),
        ...(filteredBoard && atsFilteredChunksOut
          ? {
              chunks: atsFilteredChunksOut,
              recordCount: filteredBoard.matchedRecords,
              totalRecords: filteredBoard.totalRecords,
            }
          : {}),
        ...(stringFormats.has('markdown') ? { markdown: atsShaped.markdown } : {}),
        ...(stringFormats.has('text') ? { text: sanitizeScrapedTextOut(atsShaped.markdown) } : {}),
        ...(stringFormats.has('links') && formatted?.links ? { links: formatted.links } : {}),
        ...(atsFocused.queryFiltered ? { queryFiltered: true, chunks: atsFocused.chunks } : {}),
        ...(atsShaped.truncated
          ? {
              truncated: true,
              totalChars: atsShaped.totalChars,
              nextOffset: atsShaped.nextOffset ?? atsShaped.markdown.length,
              remainingChars: atsShaped.remainingChars ?? Math.max(0, (atsShaped.totalChars ?? 0) - (atsShaped.nextOffset ?? atsShaped.markdown.length)),
            }
          : atsJobsBudgeted.truncated !== undefined && !filteredBoard
            ? { truncated: atsJobsBudgeted.truncated }
            : {}),
        metadata: {
          title: atsTitle,
          ...(atsDesc ? { description: atsDesc } : {}),
          ...(formatted?.publishedTime ? { publishedTime: formatted.publishedTime } : {}),
          wordCount: countTextWords(atsShapedFull.markdown),
          alternateMarkdownUrl: atsSpec.fetchUrl,
          contentType: atsItem.contentType ?? atsSpec.accept,
        },
      },
    };
  }
  return null;
}

async function atsNotFoundReply(
  request: ScrapeRequest,
  atsSpec: AtsPreFetchSpec,
  atsItem: Record<string, unknown>,
  atsRes: HubFetchReply,
): Promise<ScrapeReply> {
  const { activeTracer, normalizedUrl } = request;
  const isSingleJobSpec = atsSpec.id.endsWith('-job');
  const upstreamStatus = Number(atsItem.status);
  const statusOut = upstreamStatus === 403 || upstreamStatus === 422 || upstreamStatus === 500 ? 404 : upstreamStatus;
  setActiveSpanAttribute('edgefetch.adapter_id', atsSpec.id, activeTracer ?? undefined);
  setActiveSpanAttribute('edgefetch.outcome', 'not_found', activeTracer ?? undefined);
  await deleteOptionsScrapeCacheIfNoCache(request);
  return {
    status: statusOut,
    via: atsRes.via,
    body: {
      ok: false,
      url: normalizedUrl,
      finalUrl: normalizedUrl,
      outcome: 'not_found',
      error: 'not_found',
      retryable: false,
      status: statusOut,
      ...(statusOut !== upstreamStatus ? { upstreamStatus } : {}),
      extractorId: atsSpec.id,
      ...(isSingleJobSpec
        ? {
            contentState: 'closed_posting' as const,
            contentStateReason: `ATS posting API returned HTTP ${upstreamStatus} (closed or unpublished)`,
          }
        : {}),
      problem: `HTTP ${upstreamStatus}`,
    },
  };
}

/** Returns the job board API's answer, or null when the page has to be fetched. */
export async function replyFromJobBoard(
  request: ScrapeRequest,
  plan: FetchPlan,
  adapters: AdapterAttempts,
): Promise<ScrapeReply | null> {
  const { atsSpec, jsonFilterStr, retentionMode, collectionId } = plan;
  const { executeHubFetch, target, normalizedUrl, site, source, selfHost } = request;
  if (atsSpec) {
    try {
      const atsRes = await executeHubFetch(
        target,
        JSON.stringify({
          maxSeconds: 45,
          options: {
            includeBody: true,
            respectRobots: true,
            maxBytes: MAX_WASM_INPUT_BYTES,
            maxInlineBodyBytes: MAX_WASM_INPUT_BYTES,
          },
          requests: [
            {
              id: `ats-${atsSpec.id}`,
              url: atsSpec.fetchUrl,
              method: atsSpec.method,
              ...(atsSpec.requestBody ? { requestBody: atsSpec.requestBody } : {}),
              ...(atsSpec.contentType ? { contentType: atsSpec.contentType } : {}),
              kind: atsSpec.kind,
              accept: atsSpec.accept,
              // `jsonFilter` needs the raw records, which a node-built document does not carry.
              ...(jsonFilterStr ? {} : { siteDoc: { pageUrl: normalizedUrl, source: 'ats' } }),
            },
          ],
        }),
        site,
        `${source}:ats:${atsSpec.id}`,
        retentionMode,
        true,
        collectionId,
      );
      if (atsRes.status === 200) {
        let atsParsed: { results?: Array<Record<string, unknown>> } | null = JSON.parse(atsRes.bodyText) as {
          results?: Array<Record<string, unknown>>;
        };
        // Drop the multi-MiB raw hub JSON envelope immediately so V8 can reclaim it before WASM formatting.
        (atsRes as { bodyText: string }).bodyText = '';
        const atsItem = atsParsed.results?.[0];
        atsParsed = null;
        const answer: AtsAnswer = {
          via: atsRes.via,
          item: atsItem,
          body: typeof atsItem?.body === 'string' && atsItem.bodyEncoding !== 'base64' ? atsItem.body : '',
          fetchUrl: atsSpec.fetchUrl,
        };
        if (answer.item && 'body' in answer.item) {
          delete answer.item.body;
        }
        const atsNodeDoc = readNodeSiteDoc<AtsFormattedDoc>(answer.item, atsSpec.id);
        if (answer.item) delete answer.item.siteDoc;
        if (answer.item && !atsNodeDoc && isFinalTwinChallenge(answer.item, atsSpec.fetchUrl, normalizedUrl, answer.body)) {
          adapters.reusedTwinFetchRes = {
            status: 200,
            via: answer.via,
            bodyText: JSON.stringify({ results: [{ ...answer.item, body: answer.body, bodyEncoding: 'utf-8' }] }),
          };
        }
        await retryWithLiteBoard(request, plan, atsSpec, answer);
        if (
          answer.item &&
          !adapters.reusedTwinFetchRes &&
          isTrustedTwinRedirectUrl(atsSpec.id, answer.fetchUrl, answer.item, selfHost) &&
          (answer.item.outcome === 'ok' || (answer.item.truncated === true && answer.item.status === 200)) &&
          (answer.body.trim().length > 0 || atsNodeDoc)
        ) {
          const reply = await buildAtsReply(request, plan, atsSpec, atsNodeDoc, answer.item, answer);
          if (reply) return reply;
        } else if (
          answer.item &&
          answer.item.outcome !== 'challenge' &&
          answer.item.outcome !== 'robots_disallowed' &&
          answer.item.outcome !== 'content_signal_disallowed' &&
          !answer.item.waf &&
          isTrustedTwinRedirectUrl(atsSpec.id, atsSpec.fetchUrl, answer.item, selfHost) &&
          /^(?:greenhouse(?:-eu)?|ashby|lever(?:-eu)?|workable|gem|workday)-(?:board|job)$/.test(atsSpec.id) &&
          !classifyWafAndChallenge({
            status: typeof answer.item.status === 'number' ? answer.item.status : 0,
            rawBody: answer.body,
          }) &&
          (answer.item.status === 404 ||
            answer.item.status === 410 ||
            // Workday CXS definitive miss (unknown tenant/site 422, structured 500, closed-requisition 403) is decided
            // in Go (`jobs.IsWorkdayDefinitiveMiss`), which accepts only JSON envelopes (or an empty 422) that
            // classify.ClassifyWAF does not flag, so a WAF 403/422 HTML challenge never matches.
            callCoreWasm<{ ok: boolean }>('jobs_probe_policy', {
              kind: 'workday_definitive_miss',
              specId: atsSpec.id,
              status: typeof answer.item.status === 'number' ? answer.item.status : 0,
              contentType: typeof answer.item.contentType === 'string' ? answer.item.contentType : '',
              body: answer.body,
            }).ok)
        ) {
          // The hosted ATS API's 404/410 (or Workday CXS structured 403/422/500) is authoritative: return it instead of
          // fetching again through the twin, the HTML page and a headless browser.
          return await atsNotFoundReply(request, atsSpec, answer.item, atsRes);
        }
      }
    } catch {
      // Fall through cleanly if the ATS API endpoint fails or is unreachable.
    }
  }
  return null;
}
