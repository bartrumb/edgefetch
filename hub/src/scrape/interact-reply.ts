/** The replies of an `interact` turn. */

import { sha256HexString } from '../storage';
import { analyzeUrlRedirect, buildBlockedInfo } from '../jobs';
import { setActiveSpanAttribute, type RequestTracer } from '../otel';
import {
  DNS_NOT_FOUND_MESSAGE,
  isDnsNotFoundError,
  isSsrfBlockedError,
  resolveValidatedFinalUrl,
  scrubResolverIpFromError,
  SSRF_BLOCKED_INFO,
  validatePublicHttpsTargetUrl,
} from '../overflow';
import { MAX_HTML_SCAN_CHARS, replacePairedHtmlElementsLinear } from '../safe-input';
import { isChallengeWireItem } from '../twin-transport';
import { refineBlockedInfo } from '../waf';
import { extractHtmlDocument, extractYouTubeTranscriptFromHtml } from './html-document';
import { signReturnedSession, type InteractRequest } from './interact-request';
import { sanitizeInlineHtmlInMarkdown, sliceMarkdownWithOffsetAndMaxChars } from './markdown';
import { capActionScreenshots, storeActionScreenshotArtifacts, storeScreenshotArtifactIfEnabled } from './screenshots';
import { cleanInlineHtml, decodeHtmlEntities, sanitizeScrapedMetadataField } from './text';
import type { ExtractedDocument, HubFetchReply, ScrapeReply } from './types';

const interactSessionSnapshotCache = new Map<string, { url: string; markdownSha: string; updatedAt: number }>();

function rememberInteractSessionSnapshot(key: string, url: string, markdownSha: string): void {
  const now = Date.now();
  for (const [k, v] of interactSessionSnapshotCache.entries()) {
    if (now - v.updatedAt > 30 * 60_000) interactSessionSnapshotCache.delete(k);
  }
  interactSessionSnapshotCache.delete(key);
  interactSessionSnapshotCache.set(key, { url, markdownSha, updatedAt: now });
  if (interactSessionSnapshotCache.size > 256) {
    const oldest = interactSessionSnapshotCache.keys().next().value;
    if (oldest !== undefined) interactSessionSnapshotCache.delete(oldest);
  }
}

function describeAction(
  a: Record<string, unknown>,
  index: number,
  status: 'ok' | 'error' | 'skipped',
  error?: string,
) {
  return ({
  index,
  type: String(a.type ?? ''),
  ...(typeof a.selector === 'string' ? { selector: a.selector } : {}),
  ...(typeof a.ref === 'number' ? { ref: a.ref } : {}),
  ...(typeof a.url === 'string' ? { url: a.url } : {}),
  status,
  ...(error ? { error } : {}),
});
}

export async function replyFromYouTubePage(
  request: InteractRequest,
  item: Record<string, unknown>,
): Promise<ScrapeReply | null> {
  const {
    normalizedUrl,
    actions,
    keepSession,
    closeSession,
    parsedSession,
    executeHubFetch,
    pinnedSite,
    source,
    interactRetention,
    interactShouldIngest,
    formats,
    interactOffset,
    interactMaxChars,
    privInteractField,
    hasInteractSlicePaging,
  } = request;
  const isYouTubeUrl =
    Boolean(normalizedUrl) &&
    (() => {
      try {
        const h = new URL(normalizedUrl).hostname.toLowerCase();
        return h === 'youtube.com' || h.endsWith('.youtube.com') || h === 'youtu.be';
      } catch {
        return false;
      }
    })();
  // YouTube blocks headless Chromium (`HeadlessChrome`) with HTTP 401/403 while permitting polite plain HTTP watch-page
  // fetches (`ytInitialPlayerResponse.videoDetails`), so stateless metadata/transcript probes degrade gracefully to HTTP scrape.
  // A bot challenge is final, so it is reported instead.
  if (isYouTubeUrl && !isChallengeWireItem(item) && actions.length === 0 && !keepSession && !closeSession && !parsedSession.agentSessionId) {
    const ytFallback = await executeHubFetch(
      'auto',
      JSON.stringify({
        maxSeconds: 30,
        options: { includeBody: true, respectRobots: true, discoverLlms: false },
        requests: [{ id: 'yt-watch-1', url: normalizedUrl, kind: 'scrape', formats: ['markdown'], onlyMainContent: true, discoverLlms: false }],
      }),
      pinnedSite,
      `${source}:youtube-fallback`,
      interactRetention,
      interactShouldIngest,
    );
    if (ytFallback.status === 200) {
      const ytParsed = JSON.parse(ytFallback.bodyText) as { results?: Array<Record<string, unknown>> };
      const ytItem = ytParsed.results?.[0];
      const ytRawHtml = typeof ytItem?.body === 'string' && ytItem.bodyEncoding !== 'base64' ? ytItem.body : '';
      if (ytItem?.outcome === 'ok' && ytRawHtml) {
        const ytDoc = extractHtmlDocument(ytRawHtml, { baseUrl: normalizedUrl, onlyMainContent: true });
        const ytTranscript = extractYouTubeTranscriptFromHtml(ytRawHtml);
        const requestedTranscript = formats.includes('transcript');
        const wantMarkdown = formats.includes('markdown');
        const ytPaged = sliceMarkdownWithOffsetAndMaxChars(ytDoc.markdown, interactOffset, interactMaxChars);
        return {
          status: 200,
          via: ytFallback.via,
          body: {
            ok: true,
            ...privInteractField,
            via: ytFallback.via,
            finalUrl: normalizedUrl,
            status: ytItem.status ?? 200,
            rendered: false,
            actions: [],
            ...(wantMarkdown || (requestedTranscript && !ytTranscript) ? { markdown: ytPaged.markdown } : {}),
            ...(hasInteractSlicePaging || ytPaged.truncated
              ? {
                  truncated: ytPaged.truncated,
                  offset: ytPaged.offset,
                  totalChars: ytPaged.totalChars,
                  nextOffset: ytPaged.nextOffset,
                  remainingChars: ytPaged.remainingChars,
                }
              : {}),
            ...(requestedTranscript ? { transcript: ytTranscript || null } : {}),
            ...(requestedTranscript && !ytTranscript
              ? {
                  formatWarnings: {
                    transcript:
                      'YouTube blocks headless Chromium (HTTP 401) and disallows /api/timedtext in robots.txt; returning extracted watch-page title, channel, duration, and description.',
                  },
                }
              : {}),
            metadata: { title: ytDoc.title },
          },
        };
      }
    }
  }
  return null;
}

export async function buildInteractFailureReply(
  request: InteractRequest,
  activeTracer: RequestTracer | null,
  fetchRes: HubFetchReply,
  item: Record<string, unknown>,
): Promise<ScrapeReply> {
  const { privInteractField, normalizedUrl, actions, selfHost, formats } = request;
  const rawProb = String(item.problem ?? 'Browser interact step failed');
  const prob = scrubResolverIpFromError(rawProb);
  if (isDnsNotFoundError(item.outcome, prob)) {
    return {
      status: 422,
      via: fetchRes.via,
      body: {
        ok: false,
        ...privInteractField,
        ...(normalizedUrl ? { url: normalizedUrl } : {}),
        outcome: 'dns_not_found',
        error: 'dns_not_found',
        retryable: false,
        status: 422,
        message: DNS_NOT_FOUND_MESSAGE,
        problem: prob || DNS_NOT_FOUND_MESSAGE,
      },
    };
  }
  if (isSsrfBlockedError(item.outcome, prob)) {
    return {
      status: 403,
      via: fetchRes.via,
      body: {
        ok: false,
        ...privInteractField,
        ...(normalizedUrl ? { url: normalizedUrl } : {}),
        outcome: 'blocked',
        error: 'blocked',
        retryable: false,
        status: item.status ?? 403,
        message: SSRF_BLOCKED_INFO.message,
        blocked: { ...SSRF_BLOCKED_INFO },
      },
    };
  }
  const actFail = /interact action (\d+) \(([^)]+)\):\s*(.+)/i.exec(prob);
  const failedIdx = actFail ? Number(actFail[1]) : -1;
  const failedDetail = actFail?.[3]?.trim() ?? prob;
  const actionResults =
    failedIdx >= 0 && actions.length > 0
      ? actions.map((a, idx) =>
          idx < failedIdx
            ? describeAction(a, idx, 'ok')
            : idx === failedIdx
              ? describeAction(a, idx, 'error', failedDetail)
              : describeAction(a, idx, 'skipped'),
        )
      : undefined;

  // Return whatever the page had rendered before the failed action, plus structured `blocked` guidance.
  const partialHtml = typeof item.body === 'string' && item.bodyEncoding !== 'base64' ? item.body : '';
  const partialFinalUrl = resolveValidatedFinalUrl(item.finalUrl, normalizedUrl, selfHost);
  const partialDoc = partialHtml ? extractHtmlDocument(partialHtml, { baseUrl: partialFinalUrl || undefined, onlyMainContent: true }) : undefined;
  const partialTranscript = partialHtml ? extractYouTubeTranscriptFromHtml(partialHtml) : '';
  const partialMd = partialDoc?.markdown ? partialDoc.markdown.trim() : '';
  const { publicSessionId: errPublicSid } = await signReturnedSession(request, activeTracer, fetchRes, item);
  const blockedInfo = refineBlockedInfo({
    url: partialFinalUrl || normalizedUrl,
    outcome: item.outcome,
    problem: prob,
    status: item.status,
    retryAfter: typeof item.retryAfter === 'string' ? item.retryAfter : fetchRes.retryAfter,
    baseBlocked: buildBlockedInfo(partialFinalUrl || normalizedUrl, item.outcome, prob, item.status),
  });

  return {
    status: item.outcome === 'challenge' ? 403 : 422,
    via: fetchRes.via,
    body: {
      ok: false,
      ...privInteractField,
      outcome: item.outcome ?? 'error',
      status: item.status ?? 0,
      problem: prob,
      ...(partialFinalUrl ? { finalUrl: partialFinalUrl } : {}),
      ...(errPublicSid ? { sessionId: errPublicSid } : {}),
      ...(actionResults ? { actions: actionResults } : {}),
      ...(partialMd && formats.includes('markdown') ? { markdown: partialMd, partial: true } : {}),
      ...(partialTranscript && formats.includes('transcript') ? { transcript: partialTranscript, partial: true } : {}),
      ...(partialHtml && (formats.includes('html') || formats.includes('rawHtml')) ? { html: partialHtml } : {}),
      ...(partialDoc?.title || typeof item.blockedTrackers === 'number'
        ? {
            metadata: {
              ...(partialDoc?.title ? { title: partialDoc.title } : {}),
              ...(typeof item.blockedTrackers === 'number' ? { blockedTrackers: item.blockedTrackers } : {}),
            },
          }
        : {}),
      ...(blockedInfo ? { blocked: blockedInfo } : {}),
    },
  };
}

interface InteractPage {
  markdown: string;
  finalUrl: string;
  requestedTranscript: boolean;
  transcript: string;
  interactRedirect: { redirected: boolean };
  wantMarkdown: boolean;
  rawHtml: string;
  extracted: ExtractedDocument | undefined;
  fallbackTitle: string | undefined;
}

export function readInteractPage(request: InteractRequest, item: Record<string, unknown>): InteractPage {
  const { normalizedUrl, selfHost, formats } = request;
  const rawHtml = typeof item.body === 'string' && item.bodyEncoding !== 'base64' ? item.body : '';
  const finalUrl = resolveValidatedFinalUrl(item.finalUrl, normalizedUrl, selfHost);
  const interactRedirect = normalizedUrl ? analyzeUrlRedirect(normalizedUrl, finalUrl) : { redirected: false };
  const wantMarkdown = formats.includes('markdown');
  const requestedTranscript = formats.includes('transcript');
  const extracted = rawHtml ? extractHtmlDocument(rawHtml, { baseUrl: finalUrl || undefined, onlyMainContent: true }) : undefined;
  const transcript = (requestedTranscript || wantMarkdown) && rawHtml ? extractYouTubeTranscriptFromHtml(rawHtml) : '';
  let markdown =
    extracted?.markdown ||
    (typeof item.markdown === 'string' && item.markdown ? sanitizeInlineHtmlInMarkdown(item.markdown, finalUrl || undefined).trim() : '');
  if (wantMarkdown && transcript && !/^#{2,3}\s*Transcript\b/im.test(markdown)) {
    const cleanTranscript = sanitizeInlineHtmlInMarkdown(transcript, finalUrl || undefined).trim();
    if (cleanTranscript) {
      markdown = markdown ? `${markdown}\n\n## Transcript\n\n${cleanTranscript}` : `## Transcript\n\n${cleanTranscript}`;
    }
  }
  const fallbackTitle =
    !extracted && rawHtml
      ? (() => {
          let t: string | undefined;
          replacePairedHtmlElementsLinear(
            rawHtml,
            ['title'],
            (_f, _tag, _a, inner) => {
              if (t === undefined) t = cleanInlineHtml(inner);
              return '';
            },
            { maxChars: MAX_HTML_SCAN_CHARS, maxInnerChars: 4_096 },
          );
          return t;
        })()
      : undefined;
  return {
    markdown,
    finalUrl,
    requestedTranscript,
    transcript,
    interactRedirect,
    wantMarkdown,
    rawHtml,
    extracted,
    fallbackTitle,
  };
}

export function describeActionResults(request: InteractRequest, item: Record<string, unknown>) {
  const { actions, selfHost } = request;
  const rawGoActionResults: Array<Record<string, unknown>> | undefined = Array.isArray(item.actionResults)
    ? (item.actionResults as Array<Record<string, unknown>>)
    : Array.isArray((item.interact as Record<string, unknown> | undefined)?.actionResults)
      ? ((item.interact as Record<string, unknown>).actionResults as Array<Record<string, unknown>>)
      : Array.isArray(item.actions)
        ? (item.actions as Array<Record<string, unknown>>)
        : undefined;

  const interactWarnings: string[] = [];
  const actionResults = actions.map((a, idx) => {
    const base = describeAction(a, idx, 'ok') as Record<string, unknown>;
    const goAct = rawGoActionResults?.[idx];
    if (goAct && typeof goAct === 'object') {
      if (typeof goAct.urlChanged === 'boolean') base.urlChanged = goAct.urlChanged;
      if (typeof goAct.domChanged === 'boolean') base.domChanged = goAct.domChanged;
      if (typeof goAct.beforeUrl === 'string' && goAct.beforeUrl.trim()) {
        const beforeCheck = validatePublicHttpsTargetUrl(goAct.beforeUrl, selfHost);
        if (beforeCheck.ok) base.beforeUrl = beforeCheck.normalized;
      }
      if (typeof goAct.afterUrl === 'string' && goAct.afterUrl.trim()) {
        const afterCheck = validatePublicHttpsTargetUrl(goAct.afterUrl, selfHost);
        if (afterCheck.ok) base.afterUrl = afterCheck.normalized;
      }
      if (typeof goAct.effect === 'string') base.effect = goAct.effect;
      if (goAct.dispatch === 'trusted' || goAct.dispatch === 'synthetic') base.dispatch = goAct.dispatch;
      if (typeof goAct.elements === 'string') base.elements = goAct.elements.slice(0, 64_000);
      if (typeof goAct.elementCount === 'number' && Number.isFinite(goAct.elementCount)) base.elementCount = Math.max(0, Math.floor(goAct.elementCount));
      if (typeof goAct.warning === 'string' && goAct.warning.trim()) interactWarnings.push(goAct.warning.trim());
    }
    const actType = String(a.type ?? '').toLowerCase();
    if ((actType === 'click' || actType === 'press') && base.urlChanged === false && base.domChanged === false) {
      base.effect = 'no_effect';
      const selDesc = typeof a.selector === 'string' ? ` on "${a.selector}"` : typeof a.key === 'string' ? ` ("${a.key}")` : '';
      interactWarnings.push(
        `Action ${idx} (${actType}${selDesc}) produced no URL or DOM change (no_effect). Verify the selector, element interactivity, or wait condition.`,
      );
    }
    return base;
  });
  return { interactWarnings, actionResults };
}

/** Warns when a click changed nothing, and remembers the page for the next turn of the session. */
export async function compareWithLastTurn(
  request: InteractRequest,
  item: Record<string, unknown>,
  result: InteractPage,
  interactWarnings: string[],
  actualSite: string,
  returnedAgentSid: string | undefined,
): Promise<void> {
  const { actions, parsedSession, normalizedUrl, closeSession } = request;
  const { markdown, finalUrl } = result;
  const hasClickOrPress = actions.some((a) => {
    const t = String(a.type ?? '').toLowerCase();
    return t === 'click' || t === 'press';
  });
  const currentMdSha = await sha256HexString(markdown);
  const resumedCacheKey = parsedSession.agentSessionId && parsedSession.siteId ? `${parsedSession.siteId}:${parsedSession.agentSessionId}` : undefined;
  const prevSnap = resumedCacheKey ? interactSessionSnapshotCache.get(resumedCacheKey) : undefined;

  if (hasClickOrPress && interactWarnings.length === 0) {
    const beforeHtml =
      typeof item.beforeBody === 'string'
        ? item.beforeBody
        : typeof item.initialBody === 'string'
          ? item.initialBody
          : undefined;
    const beforeMd =
      typeof item.beforeMarkdown === 'string'
        ? item.beforeMarkdown.trim()
        : typeof item.initialMarkdown === 'string'
          ? item.initialMarkdown.trim()
          : beforeHtml
            ? extractHtmlDocument(beforeHtml, { baseUrl: normalizedUrl || finalUrl || undefined, onlyMainContent: true }).markdown.trim()
            : undefined;
    const topNoDomChange = item.domChanged === false && item.urlChanged === false;
    const sameAsBeforeTurn =
      prevSnap !== undefined &&
      (!finalUrl || finalUrl === prevSnap.url) &&
      currentMdSha === prevSnap.markdownSha;
    const sameAsInitialInSingleTurn =
      beforeMd !== undefined &&
      (!normalizedUrl || finalUrl === normalizedUrl) &&
      beforeMd === markdown.trim();
    if (topNoDomChange || sameAsBeforeTurn || sameAsInitialInSingleTurn) {
      interactWarnings.push(
        'Click/press actions completed, but neither finalUrl nor extracted Markdown changed. The target element may be non-interactive, hidden, or require a longer waitForMs/waitSelector.',
      );
    }
  }

  if (returnedAgentSid && !closeSession) {
    rememberInteractSessionSnapshot(`${actualSite}:${returnedAgentSid}`, finalUrl || normalizedUrl, currentMdSha);
  } else if (resumedCacheKey && closeSession) {
    interactSessionSnapshotCache.delete(resumedCacheKey);
  }
}

export async function buildInteractReply(
  request: InteractRequest,
  activeTracer: RequestTracer | null,
  fetchRes: HubFetchReply,
  item: Record<string, unknown>,
  result: InteractPage,
  actionResults: Array<Record<string, unknown>>,
  interactWarnings: string[],
  publicSessionId: string | undefined,
): Promise<ScrapeReply> {
  const {
    requestedTranscript,
    transcript,
    markdown,
    finalUrl,
    interactRedirect,
    wantMarkdown,
    rawHtml,
    extracted,
    fallbackTitle,
  } = result;
  const {
    interactOffset,
    interactMaxChars,
    env,
    userId,
    includeScreenshots,
    privInteractField,
    closeSession,
    hasInteractSlicePaging,
    formats,
  } = request;
  const formatWarnings: Record<string, string> = {};
  if (requestedTranscript && !transcript) {
    formatWarnings.transcript = 'No timed caption/transcript segments found on page; returning extracted page Markdown.';
  }
  const pagedMd = sliceMarkdownWithOffsetAndMaxChars(markdown, interactOffset, interactMaxChars);
  const interactScreenshotArtifact =
    typeof item.screenshotBase64 === 'string' && item.screenshotBase64 && env.ARTIFACTS
      ? await storeScreenshotArtifactIfEnabled({
          screenshotBase64: item.screenshotBase64,
          bucket: env.ARTIFACTS,
          userId,
          privateOnly: true,
        })
      : undefined;
  const interactActionScreenshots = includeScreenshots ? capActionScreenshots(item.actionScreenshots) : [];
  const interactActionScreenshotArtifacts =
    interactActionScreenshots.length > 0 && env.ARTIFACTS
      ? await storeActionScreenshotArtifacts({ shots: interactActionScreenshots, bucket: env.ARTIFACTS, userId })
      : undefined;

  const interactBlockedTrackers =
    typeof item.blockedTrackers === 'number' && Number.isFinite(item.blockedTrackers)
      ? Math.max(0, Math.floor(item.blockedTrackers))
      : 0;
  if (activeTracer) {
    setActiveSpanAttribute('browser.blocked_trackers', interactBlockedTrackers, activeTracer);
  }

  return {
    status: 200,
    via: fetchRes.via,
    body: {
      ok: true,
      ...privInteractField,
      via: fetchRes.via,
      ...(finalUrl ? { finalUrl } : {}),
      ...(interactRedirect.redirected ? interactRedirect : {}),
      status: item.status ?? 200,
      rendered: true,
      ...(publicSessionId ? { sessionId: publicSessionId } : {}),
      ...(closeSession ? { closed: true } : {}),
      actions: actionResults,
      ...(interactWarnings.length > 0 ? { warnings: [...new Set(interactWarnings)] } : {}),
      ...(wantMarkdown || (requestedTranscript && !transcript) ? { markdown: pagedMd.markdown } : {}),
      ...(hasInteractSlicePaging || pagedMd.truncated
        ? {
            truncated: pagedMd.truncated,
            offset: pagedMd.offset,
            totalChars: pagedMd.totalChars,
            nextOffset: pagedMd.nextOffset,
            remainingChars: pagedMd.remainingChars,
          }
        : {}),
      ...(requestedTranscript ? { transcript: transcript || null } : transcript ? { transcript } : {}),
      ...(Object.keys(formatWarnings).length > 0 ? { formatWarnings } : {}),
      ...(formats.includes('html') || formats.includes('rawHtml') ? { html: rawHtml } : {}),
      ...(typeof item.screenshotBase64 === 'string' && item.screenshotBase64
        ? {
            screenshotBase64: item.screenshotBase64,
            ...(interactScreenshotArtifact ?? {}),
          }
        : {}),
      ...(interactActionScreenshots.length > 0 ? { actionScreenshots: interactActionScreenshots } : {}),
      ...(interactActionScreenshotArtifacts ? { actionScreenshotArtifacts: interactActionScreenshotArtifacts } : {}),
      metadata: {
        title: sanitizeScrapedMetadataField(
          extracted?.title || (typeof item.title === 'string' && item.title ? decodeHtmlEntities(item.title) : undefined) || fallbackTitle,
          512,
        ),
        blockedTrackers: interactBlockedTrackers,
      },
    },
  };
}
