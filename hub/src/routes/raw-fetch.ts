/** The raw owner routes: `/fetch`, `/fetch/batch` and the node list at `/agents`. */
import type { FetchTarget } from '../agent-hub';
import { MAX_CALL_UTF8_BYTES } from '../fetch-dispatch';
import { hasCookieHeader } from '../caller-input';
import { authorizeRawCallerRequest } from '../oauth';
import { readBodyTextCapped } from '../safe-input';
import type { ArtifactRetention } from '../storage';
import { callCoreWasmRaw } from '../wasm-bridge';
import type { RouteContext } from './context';

/** `fetchtool.RawCall` */
interface RawCall {
  target: FetchTarget;
  site?: string;
  body?: string;
  retention?: ArtifactRetention | 'off';
  hydrate: boolean;
}

/** `fetchtool.RawRefusal` */
interface RawRefusal {
  status: number;
  body: Record<string, unknown>;
  retryAfterSec?: number;
}

export async function handleRawFetch(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, env, oauthStore, executeHubFetch } = c;

  if (request.method === 'POST' && (url.pathname === '/fetch' || url.pathname === '/fetch/batch')) {
    return withRouteSpan('edgefetch.fetch', {}, async () => {
      // Security invariant: raw `/fetch` and `/fetch/batch` take only owner-level credentials: `CALLER_TOKEN`
      // (or `CALLER_TOKEN_PREVIOUS`) or a named caller key with the `fetch` scope. OAuth user tokens (`efa_*` /
      // `efu_*`) MUST use `/v1/*` or `/mcp` where per-user ownership, header stripping, and robots policy apply.
      const rawAuth = await authorizeRawCallerRequest({
        request,
        callerToken: env.CALLER_TOKEN,
        callerTokenPrevious: env.CALLER_TOKEN_PREVIOUS,
        store: oauthStore,
        scope: 'fetch',
      });
      if (!rawAuth.ok) {
        return Response.json({ error: rawAuth.error }, { status: rawAuth.status, headers: { 'cache-control': 'no-store' } });
      }
      const cappedFetch = await readBodyTextCapped(request, MAX_CALL_UTF8_BYTES);
      if (!cappedFetch.ok) {
        return Response.json(
          { error: cappedFetch.error === 'too_large' ? 'payload_too_large' : 'bad_json' },
          { status: cappedFetch.error === 'too_large' ? 413 : 400, headers: { 'cache-control': 'no-store' } },
        );
      }
      const query = url.searchParams;
      const { call, refusal } = callCoreWasmRaw<{ call: RawCall; refusal: RawRefusal | null }>(
        'raw_fetch_read',
        {
          batch: url.pathname === '/fetch/batch',
          target: query.get('target') ?? '',
          site: query.get('site') ?? '',
          artifacts: query.get('artifacts') ?? '',
          hydrate: query.get('hydrate') ?? '',
          hasCookie: hasCookieHeader(request),
          nowMs: Date.now(),
        },
        cappedFetch.text,
      );
      if (refusal) {
        const { status, body, retryAfterSec } = refusal;
        return Response.json(body, { status, headers: { 'cache-control': 'no-store', ...(retryAfterSec ? { 'retry-after': String(retryAfterSec) } : {}) } });
      }
      const out = await executeHubFetch(
        call.target,
        call.body ?? cappedFetch.text,
        call.site,
        'rest',
        call.retention,
        call.hydrate,
        undefined,
        undefined,
        true,
      );
      return new Response(out.bodyText, {
        status: out.status,
        headers: {
          'content-type': 'application/json',
          'x-crawler-via': out.via,
          'cache-control': 'no-store',
          ...(out.retryAfter ? { 'retry-after': out.retryAfter } : {}),
        },
      });
    });
  }

  return null;
}

export async function handleAgentList(c: RouteContext): Promise<Response | null> {
  const { request, url, env, oauthStore, withRouteSpan, mergeAgentsAcrossShards } = c;

  if (request.method === 'GET' && url.pathname === '/agents') {
    // Owner tokens, or a named caller key with the `admin-read` scope.
    const agentsAuth = await authorizeRawCallerRequest({
      request,
      callerToken: env.CALLER_TOKEN,
      callerTokenPrevious: env.CALLER_TOKEN_PREVIOUS,
      store: oauthStore,
      scope: 'admin-read',
    });
    if (!agentsAuth.ok) {
      return Response.json({ error: agentsAuth.error }, { status: agentsAuth.status, headers: { 'cache-control': 'no-store' } });
    }
    return withRouteSpan('edgefetch.agents', {}, async () => Response.json(await mergeAgentsAcrossShards()));
  }

  return null;
}
