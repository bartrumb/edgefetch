/** Reads and checks an `interact` request, and signs the session ids it hands out. */

import type { HubFetchExecutor } from '../map-crawl';
import { sha256HexString } from '../storage';
import { sanitizeUrlForSpan, setActiveSpanAttribute, type RequestTracer, type TraceContext } from '../otel';
import { validatePublicHttpsTargetUrl } from '../overflow';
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
import type { HubFetchReply, StepOutcome } from './types';

export interface InteractCallParams {
  payload: InteractRequestPayload;
  env: OptionalStorageBindings;
  executeHubFetch: HubFetchExecutor;
  source?: string;
  selfHost?: string;
  principal?: string;
  userId?: string;
  sessionSigningSecret?: string;
  tracer?: RequestTracer | TraceContext;
}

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

export function normalizeInteractPrincipal(principal?: string, source?: string): string {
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

export interface InteractRequest {
  /** Empty when the call resumes a session without navigating. */
  normalizedUrl: string;
  payload: InteractRequestPayload;
  formats: string[];
  topWaitForMs: number | undefined;
  topWaitSelector: string | undefined;
  parsedSession: ReturnType<typeof splitCompositeSessionId>;
  keepSession: boolean;
  closeSession: boolean;
  includeScreenshots: boolean;
  /** The actions sent to the node: `actions` plus the trailing settle wait. */
  agentActions: Array<Record<string, unknown>>;
  executeHubFetch: HubFetchExecutor;
  /** The node that holds the tab. */
  pinnedSite: string | undefined;
  source: string;
  interactRetention: ArtifactRetention | 'off' | undefined;
  interactShouldIngest: boolean;
  privInteractField: { visibility?: 'private' };
  actions: Array<Record<string, unknown>>;
  interactOffset: number;
  interactMaxChars: number | undefined;
  hasInteractSlicePaging: boolean;
  selfHost: string | undefined;
  signingSecret: string;
  userId: string;
  effectivePrincipal: string;
  env: OptionalStorageBindings;
}

export async function parseInteractRequest(
  params: InteractCallParams,
  activeTracer: RequestTracer | null,
): Promise<StepOutcome<InteractRequest>> {
  const { payload, env, executeHubFetch, source = 'interact', selfHost, principal, userId = 'owner', sessionSigningSecret } = params;
  const isPrivateInteract =
    isPrivateRequestPayload(payload as Record<string, unknown>, userId) ||
    normalizeVisibility(payload.visibility) === 'private' ||
    sanitizeStorageUserId(userId) !== 'owner';
  if (findCallerCookieRejection(payload).rejected) {
    return { reply: { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivateInteract) } };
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
    return { reply: { status: 400, via: 'hub', body: { ok: false, ...privInteractField, error: 'invalid_session_id', message: 'malformed interact sessionId' } } };
  }
  if (parsedSession.agentSessionId) {
    if (!parsedSession.siteId || !parsedSession.sigHex) {
      return {
        reply: {
          status: 403,
          via: 'hub',
          body: { ok: false, ...privInteractField, error: 'session_principal_mismatch', message: 'interact sessionId is missing caller ownership signature' },
        },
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
        reply: {
          status: 403,
          via: 'hub',
          body: { ok: false, ...privInteractField, error: 'session_principal_mismatch', message: 'interact sessionId belongs to a different caller principal' },
        },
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
      return { reply: { status: 400, via: 'hub', body: { ok: false, ...privInteractField, error: 'invalid_url', message: urlCheck.message } } };
    }
    normalizedUrl = urlCheck.normalized;
  } else if (!parsedSession.agentSessionId) {
    return {
      reply: {
        status: 400,
        via: 'hub',
        body: { ok: false, ...privInteractField, error: 'missing_url_or_session', message: 'provide url (new session) or sessionId (resume/close session)' },
      },
    };
  }

  const parsedInteractActions = normalizeInlineBrowserActions(payload.actions, selfHost, 50);
  if (!parsedInteractActions.ok) {
    return {
      reply: {
        status: 400,
        via: 'hub',
        body: { ok: false, ...privInteractField, error: parsedInteractActions.message.includes('maximum') ? 'too_many_actions' : 'invalid_action', message: parsedInteractActions.message },
      },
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
  return {
    normalizedUrl,
    payload,
    formats,
    topWaitForMs,
    topWaitSelector,
    parsedSession,
    keepSession,
    closeSession,
    includeScreenshots,
    agentActions,
    executeHubFetch,
    pinnedSite,
    source,
    interactRetention,
    interactShouldIngest,
    privInteractField,
    actions,
    interactOffset,
    interactMaxChars,
    hasInteractSlicePaging,
    selfHost,
    signingSecret,
    userId,
    effectivePrincipal,
    env,
  };
}

export function buildInteractCall(request: InteractRequest) {
  const {
    normalizedUrl,
    payload,
    formats,
    topWaitForMs,
    topWaitSelector,
    parsedSession,
    keepSession,
    closeSession,
    includeScreenshots,
    agentActions,
  } = request;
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
  return call;
}

/** The node's session id, bound to the site that holds the tab and to the caller. */
export async function signReturnedSession(
  request: InteractRequest,
  activeTracer: RequestTracer | null,
  fetchRes: HubFetchReply,
  item: Record<string, unknown>,
): Promise<{ actualSite: string; returnedAgentSid: string | undefined; publicSessionId: string | undefined }> {
  const { pinnedSite, signingSecret, userId, effectivePrincipal } = request;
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
  return { actualSite, returnedAgentSid, publicSessionId };
}
