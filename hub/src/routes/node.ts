/** Routes that only connected nodes call. Each checks the node token first, then that the job belongs to that node. */
import { type AuthorizeArtifactUploadResult, readAgentReplyBody } from '../agent-hub';
import type { AgentHubDO } from '../agent-hub-do';
import { type AgentAuthResult, agentTokenHint, extractAgentCredentials } from '../auth';
import { MAX_RELAY_REPLY_BYTES, readGzipJson, type RelayReplyBody } from '../node-relay';
import { authorizeAgentRequest, type NodeTokenStore } from '../node-tokens';
import { handleAgentArtifactUpload } from '../storage';
import type { HubContext } from './context';

const JOB_ID_RE = /^[A-Za-z0-9_-]{1,64}$/;

async function authorizeNode(c: HubContext, route: string): Promise<AgentAuthResult> {
  const { env, hub, request } = c;

  const nodeTokenStore = (): NodeTokenStore | undefined => (env.AGENT_HUB ? (hub() as unknown as NodeTokenStore) : undefined);
  const agentAuthLogOn = /^(1|true|yes|on)$/i.test((env.EDGEFETCH_AGENT_AUTH_LOG ?? '').trim());
  const auth = await authorizeAgentRequest(request, env, nodeTokenStore());
  if (!auth.ok && agentAuthLogOn) {
    const { token, siteHint } = extractAgentCredentials(request);
    console.warn(
      JSON.stringify({
        msg: 'edgefetch.agent_auth_rejected',
        route,
        reason: auth.reason ?? 'unknown_token',
        site: siteHint || null,
        token: agentTokenHint(token),
      }),
    );
  }
  return auth;
}

/** The WebSocket on which a node receives its jobs. */
export async function handleNodeSocket(c: HubContext): Promise<Response | null> {
  const { url, request, shardNames, hubShard } = c;

  if (url.pathname === '/agent/ws') {
    const auth = await authorizeNode(c, '/agent/ws');
    if (!auth.ok) return Response.json({ error: 'unauthorized' }, { status: 401 });
    const headers = new Headers(request.headers);
    headers.set('x-verified-site', auth.siteId);
    const xffRaw = request.headers.get('x-forwarded-for');
    const rightmostXff = xffRaw
      ? xffRaw
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean)
          .pop()
      : undefined;
    const clientIp = request.headers.get('cf-connecting-ip') ?? rightmostXff;
    if (clientIp) headers.set('x-verified-ip', clientIp);
    const reqShard = (url.searchParams.get('shard') ?? '').trim();
    const targetShard = reqShard && shardNames.includes(reqShard) ? reqShard : shardNames[0]!;
    return await hubShard(targetShard).fetch(new Request(request.url, { method: 'GET', headers }));
  }

  return null;
}

/** A large body, uploaded ahead of the reply that names it. */
export async function handleNodeArtifactUpload(c: HubContext): Promise<Response | null> {
  const { request, url, env, shardNames, hubShard } = c;

  if (request.method === 'PUT' && url.pathname.startsWith('/agent/artifacts/')) {
    const auth = await authorizeNode(c, '/agent/artifacts');
    if (!auth.ok) {
      await request.body?.cancel().catch(() => undefined);
      return Response.json({ error: 'unauthorized' }, { status: 401 });
    }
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
  const { request, url, shardNames, hubShard } = c;

  if (request.method === 'POST' && url.pathname === '/agent/relay-reply') {
    // A node's answer to a node-processing request (NODE_PROCESSING=on). Only the node the job was sent to, with
    // the job's nonce, can complete it; the body is read only once a shard confirms it is waiting for it.
    const auth = await authorizeNode(c, '/agent/relay-reply');
    if (!auth.ok) {
      await request.body?.cancel().catch(() => undefined);
      return Response.json({ error: 'unauthorized' }, { status: 401 });
    }
    const jobId = (request.headers.get('x-job-id') ?? '').trim();
    const jobNonce = (request.headers.get('x-job-nonce') ?? '').trim();
    if (!JOB_ID_RE.test(jobId) || !JOB_ID_RE.test(jobNonce)) {
      await request.body?.cancel().catch(() => undefined);
      return Response.json({ error: 'bad_job_headers' }, { status: 400 });
    }
    let waiting: DurableObjectStub<AgentHubDO> | null = null;
    for (const sName of shardNames) {
      const cand = hubShard(sName);
      if (await cand.hasPendingRelay(jobId, jobNonce, auth.siteId)) {
        waiting = cand;
        break;
      }
    }
    if (!waiting) {
      await request.body?.cancel().catch(() => undefined);
      return Response.json({ error: 'unknown_job' }, { status: 404 });
    }
    let parsed: unknown;
    try {
      parsed = await readGzipJson(request, MAX_RELAY_REPLY_BYTES);
    } catch (e) {
      return Response.json({ error: e instanceof Error ? e.message : 'bad_reply' }, { status: 400 });
    }
    const reply = parsed as RelayReplyBody;
    if (!reply || typeof reply !== 'object' || typeof reply.status !== 'number') {
      return Response.json({ error: 'bad_reply' }, { status: 400 });
    }
    const delivered = await waiting.deliverRelayReply(jobId, jobNonce, auth.siteId, reply);
    return Response.json({ ok: delivered }, { status: delivered ? 200 : 404 });
  }

  return null;
}

/** The result of a fetch job. */
export async function handleNodeReply(c: HubContext): Promise<Response | null> {
  const { request, url, shardNames, hubShard } = c;

  if (request.method === 'POST' && url.pathname === '/agent/reply') {
    const auth = await authorizeNode(c, '/agent/reply');
    if (!auth.ok) return Response.json({ error: 'unauthorized' }, { status: 401 });
    const jobId = (request.headers.get('x-job-id') ?? '').trim();
    const jobNonce = (request.headers.get('x-job-nonce') ?? '').trim();
    if (!JOB_ID_RE.test(jobId) || !JOB_ID_RE.test(jobNonce)) return Response.json({ error: 'bad_job_headers' }, { status: 400 });
    let matchedShard: DurableObjectStub<AgentHubDO> | null = null;
    for (const sName of shardNames) {
      const cand = hubShard(sName);
      if (await cand.verifyPendingJob(jobId, jobNonce, auth.siteId)) {
        matchedShard = cand;
        break;
      }
    }
    if (!matchedShard) {
      return Response.json({ error: 'unknown_job' }, { status: 404 });
    }
    const payload = await readAgentReplyBody(request);
    if (!payload.ok) {
      await matchedShard.failJob(jobId, jobNonce, auth.siteId, payload.error, payload.error === 'too_large');
      return Response.json({ error: payload.error }, { status: payload.status });
    }
    const done = await matchedShard.completeJob(jobId, jobNonce, auth.siteId, payload.text);
    return Response.json({ ok: done.ok }, { status: done.status });
  }

  return null;
}
