/** Agent runs: start, trace, status and cancel. */
import { MAX_CALL_UTF8_BYTES } from '../agent-hub';
import { cancelAgentRun, formatPublicAgentResponse, loadAgentRun, startOrExecuteAgentCall } from '../agent-runner';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { readBodyTextCapped, safeDecodeURIComponent } from '../safe-input';
import {
  buildSessionCookieRejectedBody,
  findCallerCookieRejection,
  hasInboundHttpCookieHeader,
  isPrivateRequestPayload,
  sanitizeStorageUserId,
} from '../storage';
import type { RouteContext } from './context';
import { wrapSseResponseWithFlush } from './telemetry';

export async function handleAgentStart(c: RouteContext): Promise<Response | null> {
  const {
    request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore, trackedCtx, flushTracerWithTelemetry,
    rootTracer, executeHubFetch, sessionSecret, vaultStore, apiKeyVaultStore, federationPolicyOpts, ctx,
  } = c;

  if (request.method === 'POST' && url.pathname === '/v1/agent') {
    return withRouteSpan('edgefetch.agent', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const callerHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      if (!auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: callerHdrs },
        );
      }
      const cappedAgent = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedAgent.ok) {
        return Response.json(
          {
            error: cappedAgent.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
          },
          { status: cappedAgent.error === 'too_large' ? 413 : 400, headers: callerHdrs },
        );
      }
      let payload: Record<string, unknown>;
      try {
        const parsed = JSON.parse(cappedAgent.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: callerHdrs },
          );
        }
        payload = parsed as Record<string, unknown>;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: callerHdrs },
        );
      }
      const isPrivateReq = isPrivateRequestPayload(payload, callerUserId);
      if (hasInboundHttpCookieHeader(request) || findCallerCookieRejection(payload).rejected) {
        return Response.json(buildSessionCookieRejectedBody(isPrivateReq), {
          status: 400,
          headers: { 'cache-control': isPrivateReq ? 'private, no-store' : 'no-store' },
        });
      }
      const wantSse = (request.headers.get('accept') ?? '').toLowerCase().includes('text/event-stream');
      const agentWaitUntil = trackedCtx?.waitUntil
        ? (p: Promise<unknown>) => trackedCtx.waitUntil(p)
        : (p: Promise<unknown>) => {
            void p
              .catch(() => undefined)
              .finally(() => flushTracerWithTelemetry(rootTracer).catch(() => false));
          };
      const out = await startOrExecuteAgentCall({
        payload,
        env,
        executeHubFetch,
        selfHost: url.hostname,
        principal: auth.principal,
        userId: callerUserId,
        sessionSigningSecret: sessionSecret,
        vaultStore,
        ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
        ...federationPolicyOpts(),
        wantSseStream: wantSse,
        waitUntil: agentWaitUntil,
      });
      if (out.kind === 'sse') {
        return wrapSseResponseWithFlush(out.response, () => {
          const p = flushTracerWithTelemetry(rootTracer);
          if (ctx?.waitUntil) ctx.waitUntil(p);
          return p;
        });
      }
      const isPrivOut = isPrivateReq || (out.body as { visibility?: string }).visibility === 'private';
      return Response.json(
        { ...out.body, ...(isPrivOut ? { visibility: 'private' as const } : {}) },
        {
          status: out.status,
          headers: {
            'cache-control': isPrivOut ? 'private, no-store' : 'no-store',
            ...(out.status === 429 ? { 'retry-after': '2' } : {}),
          },
        },
      );
    });
  }

  return null;
}

export async function handleAgentTrace(c: RouteContext): Promise<Response | null> {
  const { url, request, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  const agentTraceMatch = /^\/v1\/agent\/([^/]+)\/trace$/.exec(url.pathname);
  if (agentTraceMatch && request.method === 'GET') {
    return withRouteSpan('edgefetch.agent', { 'edgefetch.op': 'trace' }, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        const isPriv403 = sanitizeStorageUserId(resolveCallerUserId(auth as { userId?: string; principal?: string })) !== 'owner';
        return Response.json(
          { error: 'insufficient_scope', ...(isPriv403 ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: { 'cache-control': isPriv403 ? 'private, no-store' : 'no-store' } },
        );
      }
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const callerHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      const rawAgentId = safeDecodeURIComponent(agentTraceMatch[1] ?? '');
      if (rawAgentId === null) {
        return Response.json(
          {
            ok: false,
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            error: 'bad_request',
            message: 'Malformed URL path parameter',
          },
          { status: 400, headers: callerHdrs },
        );
      }
      const agentId = rawAgentId.trim();
      const rec = await loadAgentRun(agentId, env.META, callerUserId);
      if (!rec) {
        return Response.json(
          { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'agent_not_found' },
          { status: 404, headers: callerHdrs },
        );
      }
      const isPrivTrace = isCallerPrivate || rec.visibility === 'private';
      return Response.json(
        {
          ok: true,
          success: true,
          ...(isPrivTrace ? { visibility: 'private' as const } : {}),
          id: rec.id,
          threadId: rec.threadId,
          status: rec.status,
          count: rec.trace.length,
          spans: rec.trace,
          trace: rec.trace,
          events: rec.trace,
        },
        { status: 200, headers: { 'cache-control': isPrivTrace ? 'private, no-store' : 'no-store' } },
      );
    });
  }

  return null;
}

/** Status (GET) or cancel (DELETE). */
export async function handleAgentRun(c: RouteContext): Promise<Response | null> {
  const { url, withRouteSpan, authorizeMcpRequest, request, env, oauthStore } = c;

  const agentRouteMatch = /^\/v1\/agent\/([^/]+)$/.exec(url.pathname);
  if (agentRouteMatch) {
    return withRouteSpan('edgefetch.agent', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const callerHdrs = { 'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store' };
      const rawAgentId = safeDecodeURIComponent(agentRouteMatch[1] ?? '');
      if (rawAgentId === null) {
        return Response.json(
          {
            ok: false,
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            error: 'bad_request',
            message: 'Malformed URL path parameter',
          },
          { status: 400, headers: callerHdrs },
        );
      }
      const agentId = rawAgentId.trim();
      if (request.method === 'GET') {
        if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 403, headers: callerHdrs },
          );
        }
        const rec = await loadAgentRun(agentId, env.META, callerUserId);
        if (!rec) {
          return Response.json(
            { ok: false, ...(isCallerPrivate ? { visibility: 'private' as const } : {}), error: 'agent_not_found' },
            { status: 404, headers: callerHdrs },
          );
        }
        const isPrivGet = isCallerPrivate || rec.visibility === 'private';
        return Response.json(
          { ...formatPublicAgentResponse(rec, false), ...(isPrivGet ? { visibility: 'private' as const } : {}) },
          { status: 200, headers: { 'cache-control': isPrivGet ? 'private, no-store' : 'no-store' } },
        );
      }
      if (request.method === 'DELETE') {
        if (!auth.scopes.includes('crawl:fetch')) {
          return Response.json(
            { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 403, headers: callerHdrs },
          );
        }
        const cRes = await cancelAgentRun(agentId, env.META, callerUserId);
        const isPrivCancel = isCallerPrivate || cRes.visibility === 'private';
        return Response.json(
          { ok: cRes.ok, ...(isPrivCancel ? { visibility: 'private' as const } : {}), id: agentId, status: 'cancelled' },
          { status: cRes.status, headers: { 'cache-control': isPrivCancel ? 'private, no-store' : 'no-store' } },
        );
      }
      return Response.json(
        { error: 'not_found', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
        { status: 404, headers: callerHdrs },
      );
    });
  }

  return null;
}
