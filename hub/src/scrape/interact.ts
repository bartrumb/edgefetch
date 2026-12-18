/** `POST /v1/interact` and MCP `interact`: one browser turn on a node, with caller-bound sessions. */

import { sha256HexString } from '../ingest';
import { analyzeUrlRedirect, buildBlockedInfo } from '../jobs';
import {
  getActiveRequestTracer,
  sanitizeUrlForSpan,
  setActiveSpanAttribute,
  type RequestTracer,
  type TraceContext,
} from '../otel';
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
import { normalizeInlineBrowserActions } from '../scrape-advanced';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  isPrivateRequestPayload,
  normalizeVisibility,
  sanitizeStorageUserId,
  type ArtifactRetention,
  type OptionalStorageBindings,
} from '../storage';
import { isChallengeWireItem } from '../twin-transport';
import { refineBlockedInfo } from '../waf';
import { extractHtmlDocument, extractYouTubeTranscriptFromHtml } from './html-document';
import { sanitizeInlineHtmlInMarkdown, sliceMarkdownWithOffsetAndMaxChars } from './markdown';
import { capActionScreenshots, storeActionScreenshotArtifacts, storeScreenshotArtifactIfEnabled } from './screenshots';
import { cleanInlineHtml, decodeHtmlEntities, sanitizeScrapedMetadataField } from './text';

export interface InteractRequestPayload {
  url?: unknown;
  sessionId?: unknown;
  keepSession?: unknown;
  closeSession?: unknown;
  includeScreenshots?: unknown;
  actions?: unknown;
  formats?: unknown;
  blockTrackers?: unknown;
  waitForMs?: unknown;
  waitSelector?: unknown;
  maxChars?: unknown;
  offset?: unknown;
  site?: unknown;
  visibility?: unknown;
}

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

function splitCompositeSessionId(raw: unknown): { siteId?: string; agentSessionId?: string; sigHex?: string; malformed?: boolean } {
  if (typeof raw !== 'string' || !raw.trim()) return {};
  const clean = raw.trim();
  const parts = clean.split('.');
  if (parts.length === 3) {
    const [sitePartRaw, sessPart, sigPart] = parts;
    const sitePart = sitePartRaw!.toLowerCase();
    if (
      /^[a-z0-9][a-z0-9_-]{0,31}$/.test(sitePart) &&
      /^[A-Za-z0-9_-]{4,80}$/.test(sessPart!) &&
      /^[0-9a-f]{24,64}$/i.test(sigPart!)
    ) {
      return { siteId: sitePart, agentSessionId: sessPart!, sigHex: sigPart!.toLowerCase() };
    }
    return { malformed: true };
  }
  if (parts.length === 2) {
    const [sitePartRaw, sessPart] = parts;
    const sitePart = sitePartRaw!.toLowerCase();
    if (/^[a-z0-9][a-z0-9_-]{0,31}$/.test(sitePart) && /^[A-Za-z0-9_-]{4,80}$/.test(sessPart!)) {
      return { siteId: sitePart, agentSessionId: sessPart! };
    }
    return { malformed: true };
  }
  if (/^[A-Za-z0-9_-]{4,80}$/.test(clean)) {
    return { agentSessionId: clean };
  }
  return { malformed: true };
}

function normalizeInteractPrincipal(principal?: string, source?: string): string {
  if (typeof principal === 'string' && principal.trim()) {
    return principal.trim();
  }
  const raw = (source ?? 'default').trim();
  const stripped = raw.replace(/^(?:mcp-interact|interact|mcp|compat|agent):/i, '').replace(/:interact$/i, '');
  return stripped || 'default';
}

const DEFAULT_INTERACT_HMAC_KEY_FALLBACK = 'edgefetch-default-interact-key';

async function computeInteractSessionMacHex(
  secret: string,
  userId: string,
  principal: string,
  siteId: string,
  agentSessionId: string,
): Promise<string> {
  const enc = new TextEncoder();
  const effectiveSecret = secret.trim() || DEFAULT_INTERACT_HMAC_KEY_FALLBACK;
  const safeUser = sanitizeStorageUserId(userId);
  const derivedKeyBytes = await crypto.subtle.digest('SHA-256', enc.encode(effectiveSecret));
  const key = await crypto.subtle.importKey('raw', derivedKeyBytes, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const macBuf = await crypto.subtle.sign('HMAC', key, enc.encode(`ef-interact-v1|${safeUser}|${principal}|${siteId}|${agentSessionId}`));
  return Array.from(new Uint8Array(macBuf).subarray(0, 16), (b) => b.toString(16).padStart(2, '0')).join('');
}

function constantTimeHexEqual(a: string, b: string): boolean {
  if (a.length !== b.length || a.length === 0) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

/**
 * Executes `POST /v1/interact` + MCP `interact` (`firecrawl_interact` parity) against a `browser-v1` worker
 * node. Composite `<siteId>.<efsess_id>[.<hmac32>]` tokens ensure follow-up turns route back to the exact node holding
 * the tab AND prevent cross-caller session hijacking on multi-client OAuth Hubs.
 */
export async function executeInteractCall(params: {
  payload: InteractRequestPayload;
  env: OptionalStorageBindings;
  executeHubFetch: (
    target: 'auto' | 'agent',
    body: string,
    site?: string,
    source?: string,
    artifactRetention?: ArtifactRetention | 'off',
    hydrateInline?: boolean,
  ) => Promise<{ status: number; via: string; bodyText: string; retryAfter?: string }>;
  source?: string;
  selfHost?: string;
  principal?: string;
  userId?: string;
  sessionSigningSecret?: string;
  tracer?: RequestTracer | TraceContext;
}): Promise<{ status: number; via: string; body: Record<string, unknown> }> {
  const activeTracer = getActiveRequestTracer(params.tracer);
  const runInteract = async (): Promise<{ status: number; via: string; body: Record<string, unknown> }> => {
  const { payload, env, executeHubFetch, source = 'interact', selfHost, principal, userId = 'owner', sessionSigningSecret } = params;
  const isPrivateInteract =
    isPrivateRequestPayload(payload as Record<string, unknown>, userId) ||
    normalizeVisibility(payload.visibility) === 'private' ||
    sanitizeStorageUserId(userId) !== 'owner';
  if (findCallerCookieRejection(payload).rejected) {
    return { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivateInteract) };
  }
  const interactRetention: ArtifactRetention | 'off' | undefined = isPrivateInteract
    ? 'off'
    : env.ARTIFACTS
      ? 'transient'
      : undefined;
  const interactShouldIngest = !isPrivateInteract;
  const privInteractField = isPrivateInteract ? { visibility: 'private' as const } : {};
  const effectivePrincipal = normalizeInteractPrincipal(principal, source);
  const signingSecret =
    typeof sessionSigningSecret === 'string' && sessionSigningSecret.trim()
      ? sessionSigningSecret.trim()
      : DEFAULT_INTERACT_HMAC_KEY_FALLBACK;
  const parsedSession = splitCompositeSessionId(payload.sessionId);
  if (parsedSession.malformed) {
    return { status: 400, via: 'hub', body: { ok: false, ...privInteractField, error: 'invalid_session_id', message: 'malformed interact sessionId' } };
  }
  if (parsedSession.agentSessionId) {
    if (!parsedSession.siteId || !parsedSession.sigHex) {
      return {
        status: 403,
        via: 'hub',
        body: { ok: false, ...privInteractField, error: 'session_principal_mismatch', message: 'interact sessionId is missing caller ownership signature' },
      };
    }
    const expectedSig = await computeInteractSessionMacHex(
      signingSecret,
      userId,
      effectivePrincipal,
      parsedSession.siteId,
      parsedSession.agentSessionId,
    );
    if (!constantTimeHexEqual(parsedSession.sigHex, expectedSig)) {
      return {
        status: 403,
        via: 'hub',
        body: { ok: false, ...privInteractField, error: 'session_principal_mismatch', message: 'interact sessionId belongs to a different caller principal' },
      };
    }
    const resumedSessionHash = await sha256HexString(`${parsedSession.siteId.toLowerCase()}:${parsedSession.agentSessionId}`);
    setActiveSpanAttribute('edgefetch.interact.session_hash', resumedSessionHash, activeTracer ?? undefined);
  }
  const rawUrl = typeof payload.url === 'string' ? payload.url.trim() : '';

  let normalizedUrl = '';
  if (rawUrl) {
    const urlCheck = validatePublicHttpsTargetUrl(rawUrl, selfHost);
    if (!urlCheck.ok) {
      return { status: 400, via: 'hub', body: { ok: false, ...privInteractField, error: 'invalid_url', message: urlCheck.message } };
    }
    normalizedUrl = urlCheck.normalized;
  } else if (!parsedSession.agentSessionId) {
    return {
      status: 400,
      via: 'hub',
      body: { ok: false, ...privInteractField, error: 'missing_url_or_session', message: 'provide url (new session) or sessionId (resume/close session)' },
    };
  }

  const parsedInteractActions = normalizeInlineBrowserActions(payload.actions, selfHost, 50);
  if (!parsedInteractActions.ok) {
    return {
      status: 400,
      via: 'hub',
      body: { ok: false, ...privInteractField, error: parsedInteractActions.message.includes('maximum') ? 'too_many_actions' : 'invalid_action', message: parsedInteractActions.message },
    };
  }
  const actions: Array<Record<string, unknown>> = parsedInteractActions.actions;
  const agentActions: Array<Record<string, unknown>> = [...parsedInteractActions.actions];
  setActiveSpanAttribute('edgefetch.interact.action_count', actions.length, activeTracer ?? undefined);
  if (normalizedUrl) {
    setActiveSpanAttribute('url.full', sanitizeUrlForSpan(normalizedUrl), activeTracer ?? undefined);
  }

  const topWaitForMs =
    typeof payload.waitForMs === 'number' && Number.isFinite(payload.waitForMs)
      ? Math.min(15_000, Math.max(0, Math.floor(payload.waitForMs)))
      : undefined;
  const topWaitSelector =
    typeof payload.waitSelector === 'string' && payload.waitSelector.trim()
      ? payload.waitSelector.trim().slice(0, 200)
      : undefined;
  // Go's `Execute` only applies top-level `waitForMs`/`waitSelector` during initial `url` navigation before `actions`;
  // append a trailing settle wait when resuming a session (`!normalizedUrl`) or after running `actions`.
  if ((actions.length > 0 || !normalizedUrl) && (topWaitSelector || (topWaitForMs !== undefined && topWaitForMs > 0))) {
    agentActions.push({
      type: 'wait',
      ...(topWaitSelector ? { selector: topWaitSelector } : {}),
      waitMs: topWaitForMs ?? (topWaitSelector ? 5_000 : 900),
    });
  }

  const formats = Array.isArray(payload.formats)
    ? payload.formats.filter((f): f is string => typeof f === 'string')
    : ['markdown'];
  const interactMaxChars =
    typeof payload.maxChars === 'number' && Number.isFinite(payload.maxChars) && payload.maxChars > 0
      ? Math.min(500_000, Math.max(100, Math.floor(payload.maxChars)))
      : undefined;
  const interactOffset =
    typeof payload.offset === 'number' && Number.isFinite(payload.offset) && payload.offset >= 0
      ? Math.floor(payload.offset)
      : 0;
  const hasInteractSlicePaging = interactMaxChars !== undefined || interactOffset > 0;
  const keepSession = Boolean(payload.keepSession);
  const closeSession = Boolean(payload.closeSession);
  const includeScreenshots = Boolean(payload.includeScreenshots);
  const explicitSite = typeof payload.site === 'string' && payload.site.trim() ? payload.site.trim().toLowerCase() : undefined;
  const pinnedSite = parsedSession.siteId ?? explicitSite;

  const call = {
    maxSeconds: 60,
    options: {
      includeBody: true,
      respectRobots: true,
      maxBytes: 16 * 1024 * 1024,
      timeoutMs: 45_000,
    },
    requests: [
      {
        id: 'interact-1',
        url: normalizedUrl,
        kind: 'render',
        renderMode: 'always',
        ...(typeof payload.blockTrackers === 'boolean' ? { blockTrackers: payload.blockTrackers } : {}),
        formats: formats.length > 0 ? formats : ['markdown'],
        ...(topWaitForMs !== undefined ? { waitForMs: topWaitForMs } : {}),
        ...(topWaitSelector ? { waitSelector: topWaitSelector } : {}),
        interact: {
          ...(parsedSession.agentSessionId ? { sessionId: parsedSession.agentSessionId } : {}),
          keepSession,
          closeSession,
          ...(includeScreenshots ? { includeScreenshots: true } : {}),
          actions: agentActions,
        },
      },
    ],
  };

  const fetchRes = await executeHubFetch('agent', JSON.stringify(call), pinnedSite, source, interactRetention, interactShouldIngest);
  if (fetchRes.status !== 200) {
    let errJson: Record<string, unknown> = { ok: false, error: 'interact_failed' };
    try {
      errJson = { ok: false, ...(JSON.parse(fetchRes.bodyText) as Record<string, unknown>) };
    } catch {
      // ignore
    }
    return { status: fetchRes.status, via: fetchRes.via, body: { ...errJson, ...privInteractField } };
  }

  const parsed = JSON.parse(fetchRes.bodyText) as { results?: Array<Record<string, unknown>> };
  const item = parsed.results?.[0] ?? {};
  const describeAction = (a: Record<string, unknown>, index: number, status: 'ok' | 'error' | 'skipped', error?: string) => ({
    index,
    type: String(a.type ?? ''),
    ...(typeof a.selector === 'string' ? { selector: a.selector } : {}),
    ...(typeof a.ref === 'number' ? { ref: a.ref } : {}),
    ...(typeof a.url === 'string' ? { url: a.url } : {}),
    status,
    ...(error ? { error } : {}),
  });

  if (item.outcome !== 'ok') {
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
    const errSiteMatch = /^agent:(?:[a-z0-9_-]+\+)*([a-z0-9_-]+)/i.exec(fetchRes.via);
    const errActualSite = (errSiteMatch?.[1] ?? pinnedSite ?? 'default').toLowerCase();
    const errAgentSid = typeof item.sessionId === 'string' && item.sessionId ? item.sessionId : undefined;
    if (errAgentSid) {
      const errSessionHash = await sha256HexString(`${errActualSite}:${errAgentSid}`);
      setActiveSpanAttribute('edgefetch.interact.session_hash', errSessionHash, activeTracer ?? undefined);
    }
    const errSig = errAgentSid
      ? await computeInteractSessionMacHex(signingSecret, userId, effectivePrincipal, errActualSite, errAgentSid)
      : undefined;
    const errPublicSid = errAgentSid && errSig ? `${errActualSite}.${errAgentSid}.${errSig}` : errAgentSid;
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

  const siteMatch = /^agent:(?:[a-z0-9_-]+\+)*([a-z0-9_-]+)/i.exec(fetchRes.via);
  const actualSite = (siteMatch?.[1] ?? pinnedSite ?? 'default').toLowerCase();
  const returnedAgentSid = typeof item.sessionId === 'string' && item.sessionId ? item.sessionId : undefined;
  if (returnedAgentSid) {
    const okSessionHash = await sha256HexString(`${actualSite}:${returnedAgentSid}`);
    setActiveSpanAttribute('edgefetch.interact.session_hash', okSessionHash, activeTracer ?? undefined);
  }
  const sessionSig = returnedAgentSid
    ? await computeInteractSessionMacHex(signingSecret, userId, effectivePrincipal, actualSite, returnedAgentSid)
    : undefined;
  const publicSessionId = returnedAgentSid && sessionSig ? `${actualSite}.${returnedAgentSid}.${sessionSig}` : returnedAgentSid;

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
  };
  return activeTracer ? activeTracer.run(runInteract) : runInteract();
}
