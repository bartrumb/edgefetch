/** Routes that only connected nodes call. Each checks the node token first, then that the job belongs to that node. */
import { bytesToBase64, TooLarge } from '../bytes';
import { type AuthorizeArtifactUploadResult, readAgentReplyBody } from '../agent-hub';
import type { AgentHubDO } from '../agent-hub-do';
import { MAX_RELAY_REPLY_BYTES, readGzipJson, type RelayReplyBody } from '../node-relay';
import { authorizeNodeRoute, type NodeRouteAuthResult, type NodeTokenStore } from '../node-tokens';
import { readBodyTextCapped } from '../safe-input';
import { handleAgentArtifactUpload } from '../artifact-upload';
import { callCoreWasm } from '../wasm-bridge';
import { executeSearchCall } from '../web-search';
import type { HubContext } from './context';

async function authorizeNode(c: HubContext, route: string): Promise<NodeRouteAuthResult> {
  const { env, hub, request, shardNames } = c;

  const nodeTokenStore = (): NodeTokenStore | undefined => (env.AGENT_HUB ? (hub() as unknown as NodeTokenStore) : undefined);
  const auth = await authorizeNodeRoute(request, env, nodeTokenStore(), shardNames);
  if (!auth.ok && auth.authLog) {
    console.warn(
      JSON.stringify({
        msg: 'edgefetch.agent_auth_rejected',
        route,
        reason: auth.reason ?? 'unknown_token',
        site: auth.siteHint || null,
        token: auth.tokenHint,
      }),
    );
  }
  return auth;
}

/** Refuses a request without reading its body. */
async function refuseNode(request: Request, status: number, error: string): Promise<Response> {
  await request.body?.cancel().catch(() => undefined);
  return Response.json({ error }, { status });
}

/** Which job a node answers, or what to answer when it may not. */
async function readNodeJob(c: HubContext, route: string): Promise<{ jobId: string; jobNonce: string; siteId: string } | Response> {
  const { request } = c;
  const auth = await authorizeNode(c, route);
  if (!auth.ok) return refuseNode(request, 401, 'unauthorized');
  if (!auth.validJobHeaders) return refuseNode(request, 400, 'bad_job_headers');
  return { jobId: auth.jobId, jobNonce: auth.jobNonce, siteId: auth.siteId };
}

type Shard = DurableObjectStub<AgentHubDO>;

/** The shard that waits for a job. */
async function findShard({ shardNames, hubShard }: HubContext, waits: (shard: Shard) => Promise<boolean>): Promise<Shard | null> {
  for (const name of shardNames) {
    const shard = hubShard(name);
    if (await waits(shard)) return shard;
  }
  return null;
}

/** The WebSocket on which a node receives its jobs. */
export async function handleNodeSocket(c: HubContext): Promise<Response | null> {
  const { url, request, shardNames, hubShard } = c;

  if (url.pathname === '/agent/ws') {
    const auth = await authorizeNode(c, '/agent/ws');
    if (!auth.ok) return Response.json({ error: 'unauthorized' }, { status: 401 });
    const headers = new Headers(request.headers);
    headers.set('x-verified-site', auth.siteId);
    if (auth.verifiedIp) headers.set('x-verified-ip', auth.verifiedIp);
    else headers.delete('x-verified-ip');
    const targetShard = auth.selectedShard || shardNames[0]!;
    return await hubShard(targetShard).fetch(new Request(request.url, { method: 'GET', headers }));
  }

  return null;
}

/** A large body, uploaded ahead of the reply that names it. */
export async function handleNodeArtifactUpload(c: HubContext): Promise<Response | null> {
  const { request, url, env, shardNames, hubShard } = c;

  if (request.method === 'PUT' && url.pathname.startsWith('/agent/artifacts/')) {
    const auth = await authorizeNode(c, '/agent/artifacts');
    if (!auth.ok) return refuseNode(request, 401, 'unauthorized');
    const blobSha256 = url.pathname.slice('/agent/artifacts/'.length).trim();
    return await handleAgentArtifactUpload({
      request,
      blobSha256,
      siteId: auth.siteId,
      bucket: env.ARTIFACTS,
      metaDb: env.META,
      authorizeJobUpload: async (p) => {
        let lastAuth: AuthorizeArtifactUploadResult | undefined;
        for (const sName of shardNames) {
          const res = await hubShard(sName).authorizeArtifactUpload(p);
          if (res.ok || shardNames.length === 1) return res;
          lastAuth = res;
        }
        return lastAuth!;
      },
    });
  }

  return null;
}

export async function handleNodeRelayReply(c: HubContext): Promise<Response | null> {
  const { request, url } = c;

  if (request.method === 'POST' && url.pathname === '/agent/relay-reply') {
    // A node's answer to a relayed request. Only the node the job was sent to, with
    // the job's nonce, can complete it; the body is read only once a shard confirms it is waiting for it.
    const job = await readNodeJob(c, '/agent/relay-reply');
    if (job instanceof Response) return job;
    const { jobId, jobNonce, siteId } = job;
    const waiting = await findShard(c, (shard) => shard.hasPendingRelay(jobId, jobNonce, siteId));
    if (!waiting) return refuseNode(request, 404, 'unknown_job');
    let parsed: unknown;
    const failPendingRelay = async (status: number, errorCode: string): Promise<void> => {
      const bodyB64 = bytesToBase64(new TextEncoder().encode(JSON.stringify({ ok: false, error: errorCode })));
      await waiting
        .deliverRelayReply(jobId, jobNonce, siteId, {
          status,
          headers: { 'content-type': 'application/json' },
          bodyB64,
        })
        .catch(() => false);
    };
    try {
      parsed = await readGzipJson(request, MAX_RELAY_REPLY_BYTES);
    } catch (e) {
      const isTooLarge = e instanceof TooLarge;
      const errorCode = isTooLarge ? 'reply_too_large' : 'bad_reply';
      const callbackStatus = isTooLarge ? 413 : 400;
      await failPendingRelay(isTooLarge ? 413 : 502, errorCode);
      return Response.json({ error: errorCode }, { status: callbackStatus });
    }
    const reply = parsed as RelayReplyBody;
    const rawStatus = (parsed as { status?: unknown } | null)?.status;
    const { ok: validReply } = callCoreWasm<{ ok: boolean }>('node_relay_reply_check', {
      isObject: Boolean(parsed && typeof parsed === 'object' && !Array.isArray(parsed)),
      status: typeof rawStatus === 'number' ? rawStatus : null,
    });
    if (!validReply) {
      await failPendingRelay(502, 'bad_reply');
      return Response.json({ error: 'bad_reply' }, { status: 400 });
    }
    const delivered = await waiting.deliverRelayReply(jobId, jobNonce, siteId, reply);
    return Response.json({ ok: delivered }, { status: delivered ? 200 : 404 });
  }

  return null;
}

const MAX_RELAY_SEARCH_BYTES = 16 << 10;

/**
 * A web search that a node needs for the request it is answering. It runs here because the provider keys stay here, for
 * the caller of that request, whom this hub knows. It never fetches a site: that would wait for a node again.
 */
export async function handleNodeRelaySearch(c: HubContext): Promise<Response | null> {
  const { request, url, env, shardNames, hubShard } = c;

  if (request.method === 'POST' && url.pathname === '/agent/relay-search') {
    const job = await readNodeJob(c, '/agent/relay-search');
    if (job instanceof Response) return job;
    const { jobId, jobNonce, siteId } = job;
    let asker: { userId: string; isPrivate: boolean } | null = null;
    for (const sName of shardNames) {
      asker = await hubShard(sName).takeRelaySearch(jobId, jobNonce, siteId);
      if (asker) break;
    }
    if (!asker) return refuseNode(request, 404, 'unknown_job');
    const text = await readBodyTextCapped(request, MAX_RELAY_SEARCH_BYTES);
    const read = callCoreWasm<{ ok: boolean; payload?: Record<string, unknown> }>('relay_search_read', {
      raw: text.ok ? text.text : '',
      isPrivate: asker.isPrivate,
    });
    if (!read.ok || !read.payload) return Response.json({ error: 'bad_search' }, { status: 400 });
    const out = await executeSearchCall({
      payload: read.payload,
      env,
      source: `node-search:${siteId}`,
      userId: asker.userId,
      selfHost: url.hostname,
      // Relayed searches from a node never wait for another node round-trip.
      callerScopes: ['crawl:read'],
    });
    return Response.json(
      callCoreWasm<Record<string, unknown>>('relay_search_format', {
        status: out.status,
        body: out.body && typeof out.body === 'object' && !Array.isArray(out.body) ? out.body : {},
      }),
    );
  }

  return null;
}

/** The result of a fetch job. */
export async function handleNodeReply(c: HubContext): Promise<Response | null> {
  const { request, url } = c;

  if (request.method === 'POST' && url.pathname === '/agent/reply') {
    const job = await readNodeJob(c, '/agent/reply');
    if (job instanceof Response) return job;
    const { jobId, jobNonce, siteId } = job;
    const matchedShard = await findShard(c, (shard) => shard.verifyPendingJob(jobId, jobNonce, siteId));
    if (!matchedShard) return refuseNode(request, 404, 'unknown_job');
    const payload = await readAgentReplyBody(request);
    if (!payload.ok) {
      await matchedShard.failJob(jobId, jobNonce, siteId, payload.error, payload.error === 'too_large');
      return Response.json({ error: payload.error }, { status: payload.status });
    }
    const done = await matchedShard.completeJob(jobId, jobNonce, siteId, payload.text);
    return Response.json({ ok: done.ok }, { status: done.status });
  }

  return null;
}
