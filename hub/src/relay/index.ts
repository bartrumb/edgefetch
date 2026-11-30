/**
 * EdgeFetch relay hub: a thin Cloudflare Worker that fits the Workers free plan.
 *
 * It holds no extraction engine (no WASM). It authenticates callers, keeps the outbound WebSocket connections of
 * your worker nodes in one Durable Object, and forwards each API request (`/v1/*`, `/mcp`, `/openapi.json`) to a
 * connected node, which answers it with the full Go hub running in-process (`internal/agent/relay.go`,
 * `cmd/edgefetch/hub_relay.go`). Every request is handled in Go on the node; this file only moves bytes.
 *
 * Requires at least one worker node (`edgefetch --mode=agent`, v2.8.37 or later). Callers authenticate with
 * `CALLER_TOKEN` (or `MCP_TOKEN`) as a Bearer token or `X-API-Key`; nodes with `AGENT_TOKEN` / `AGENT_TOKENS`.
 */
import { DurableObject } from 'cloudflare:workers';
import { authorizeAgent, isCallerAuthorized, SITE_ID_PATTERN } from '../auth';
import {
  buildRelayRequest,
  isRelayRoute,
  JOB_ID_RE,
  json,
  MAX_RELAY_REPLY_BYTES,
  readGzipJson,
  RELAY_TIMEOUT_MS,
  relayReplyToResponse,
  SITE_HEADER,
  type RelayEnv,
  type RelayReplyBody,
} from './relay';

interface PendingRelay {
  nonce: string;
  siteId: string;
  resolve: (reply: RelayReplyBody) => void;
}

export class RelayHubDO extends DurableObject<RelayEnv> {
  private readonly pending = new Map<string, PendingRelay>();
  private nextNode = 0;

  constructor(ctx: DurableObjectState, env: RelayEnv) {
    super(ctx, env);
    // Node keepalive pings are answered without waking the object or spending CPU.
    this.ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair('ping', 'pong'));
  }

  override async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);
    if (url.pathname === '/agent/ws') return this.acceptNode(request);
    if (url.pathname === '/agent/relay-reply') return this.deliverReply(request);
    if (url.pathname === '/healthz') return json(200, { ok: true, mode: 'relay', nodes: this.ctx.getWebSockets().length });
    return this.relay(request);
  }

  private acceptNode(request: Request): Response {
    const siteId = request.headers.get(SITE_HEADER) ?? '';
    if (!SITE_ID_PATTERN.test(siteId)) return json(400, { error: 'bad_site' });
    if ((request.headers.get('upgrade') ?? '').toLowerCase() !== 'websocket') return json(426, { error: 'websocket_required' });
    const pair = new WebSocketPair();
    this.ctx.acceptWebSocket(pair[1], [`site:${siteId}`]);
    pair[1].serializeAttachment({ siteId });
    return new Response(null, { status: 101, webSocket: pair[0] });
  }

  private async relay(request: Request): Promise<Response> {
    const sockets = this.ctx.getWebSockets();
    if (sockets.length === 0) {
      return json(503, {
        ok: false,
        error: 'no_nodes_connected',
        message: 'This relay hub answers requests through your worker nodes; connect one with `edgefetch --mode=agent`.',
      });
    }
    const envelope = await buildRelayRequest(request);
    if (!envelope) return json(413, { ok: false, error: 'relay_request_too_large' });
    const ws = sockets[this.nextNode++ % sockets.length]!;
    const siteId = (ws.deserializeAttachment() as { siteId?: string } | null)?.siteId ?? '';
    const jobId = `rly_${crypto.randomUUID().replace(/-/g, '')}`;
    const nonce = crypto.randomUUID().replace(/-/g, '');
    const reply = await new Promise<RelayReplyBody>((resolve) => {
      const timer = setTimeout(() => {
        this.pending.delete(jobId);
        resolve({ status: 504, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":false,"error":"relay_timeout"}') });
      }, RELAY_TIMEOUT_MS);
      this.pending.set(jobId, {
        nonce,
        siteId,
        resolve: (r) => {
          clearTimeout(timer);
          resolve(r);
        },
      });
      try {
        ws.send(JSON.stringify({ type: 'relay', jobId, jobNonce: nonce, relay: envelope }));
      } catch {
        this.pending.delete(jobId);
        clearTimeout(timer);
        resolve({ status: 502, headers: { 'content-type': 'application/json' }, bodyB64: btoa('{"ok":false,"error":"relay_node_unreachable"}') });
      }
    });
    return relayReplyToResponse(reply);
  }

  private async deliverReply(request: Request): Promise<Response> {
    const siteId = request.headers.get(SITE_HEADER) ?? '';
    const jobId = (request.headers.get('x-job-id') ?? '').trim();
    const nonce = (request.headers.get('x-job-nonce') ?? '').trim();
    if (!JOB_ID_RE.test(jobId) || !JOB_ID_RE.test(nonce)) return json(400, { error: 'bad_job_headers' });
    const job = this.pending.get(jobId);
    // The reply must come from the node the job was sent to, with the job's nonce.
    if (!job || job.nonce !== nonce || job.siteId !== siteId) {
      await request.body?.cancel().catch(() => undefined);
      return json(404, { error: 'unknown_job' });
    }
    let parsed: unknown;
    try {
      parsed = await readGzipJson(request, MAX_RELAY_REPLY_BYTES);
    } catch (e) {
      return json(400, { error: e instanceof Error ? e.message : 'bad_reply' });
    }
    const r = parsed as RelayReplyBody;
    if (!r || typeof r !== 'object' || typeof r.status !== 'number') return json(400, { error: 'bad_reply' });
    this.pending.delete(jobId);
    job.resolve(r);
    return json(200, { ok: true });
  }
}

export default {
  async fetch(request: Request, env: RelayEnv): Promise<Response> {
    const url = new URL(request.url);
    const hub = env.RELAY_HUB.get(env.RELAY_HUB.idFromName('global'));

    if (url.pathname === '/agent/ws' || url.pathname === '/agent/relay-reply') {
      const auth = authorizeAgent(request, env);
      if (!auth.ok) {
        await request.body?.cancel().catch(() => undefined);
        return json(401, { error: 'unauthorized' });
      }
      const headers = new Headers(request.headers);
      headers.delete('authorization');
      headers.set(SITE_HEADER, auth.siteId);
      return hub.fetch(new Request(request, { headers }));
    }
    if (url.pathname === '/healthz') return hub.fetch(request);
    if (isRelayRoute(url.pathname)) {
      if (!isCallerAuthorized(request, env.CALLER_TOKEN, env.MCP_TOKEN)) {
        await request.body?.cancel().catch(() => undefined);
        return json(401, { error: 'unauthorized' }, { 'www-authenticate': 'Bearer' });
      }
      const headers = new Headers(request.headers);
      headers.delete('authorization');
      headers.delete('x-api-key');
      headers.delete('cookie');
      return hub.fetch(new Request(request, { headers }));
    }
    return json(404, { error: 'not_found', relay: true });
  },
};
