/**
 * Node processing (docs/HUB-NODE-PROCESSING-PLAN.md, phase 1): with `NODE_PROCESSING=on`, the hub authenticates and
 * checks a request as usual, then hands the processing to a connected node instead of doing it here. The node answers
 * with its built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`), so the
 * extraction runs once, in Go, on the node.
 *
 * `/v1/scrape`, `/v1/extract` and `/v1/map` are handed over, when a node can answer the request completely on its own:
 * - owner-level callers (CALLER_TOKEN, named caller keys, the owner's OAuth): a node's built-in hub acts as the owner;
 * - no hub-only features (connected MCP servers, hub collections, private visibility, a node chosen by the caller).
 * Everything else, and every request while no node can take it, is processed on the hub exactly as before.
 */
import { buildRelayRequest, relayReplyToResponse, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { findCallerCookieRejection } from './storage';

export interface NodeRelayStub {
  relayToNode(envelope: RelayRequestBody): Promise<{ siteId: string; reply: RelayReplyBody } | null>;
}

/** `NODE_PROCESSING=on` (also 1/true/yes) turns node processing on; anything else, or unset, keeps it off. */
export function nodeProcessingEnabled(env: { NODE_PROCESSING?: string }): boolean {
  const raw = (env.NODE_PROCESSING ?? '').trim().toLowerCase();
  return raw === 'on' || raw === '1' || raw === 'true' || raw === 'yes';
}

/** Payload fields that need the Cloudflare hub itself (its MCP vault, D1 collections or choice of node). */
const HUB_ONLY_FIELDS = ['preferMcp', 'useConnectedMcp', 'allowedMcpTools', 'collectionId', 'site'] as const;

/** Scrape options and formats the Go hub does not have yet. Remove each one here when Go gains it. */
const NOT_IN_GO_YET = ['ocr', 'parsers', 'waybackFallback', 'apiKeys', 'atsLiteBoard', 'allowPageKeyTwins', 'auth'] as const;
const GO_FORMATS = new Set(['markdown', 'text', 'html', 'rawHtml', 'links', 'images', 'branding', 'records', 'attributes']);

/** The first option or format only the hub handles. A node would ignore it, and the caller would not know. */
function optionNotInGo(payload: Record<string, unknown>): string | null {
  for (const f of NOT_IN_GO_YET) {
    if (payload[f] !== undefined && payload[f] !== null) return `option:${f}`;
  }
  for (const f of Array.isArray(payload.formats) ? payload.formats : []) {
    const name = typeof f === 'string' ? f : (f as { type?: unknown } | null)?.type;
    if (typeof name !== 'string' || !GO_FORMATS.has(name)) return `format:${String(name)}`;
  }
  return null;
}

/** Why a request must stay on the hub, or null when a node can answer it on its own. */
export function requestNeedsHub(payload: Record<string, unknown>, callerUserId: string): string | null {
  if (callerUserId !== 'owner') return 'member_caller';
  if (payload.respectRobots === false || payload.robots === false) return 'robots_bypass_policy';
  for (const f of HUB_ONLY_FIELDS) {
    if (payload[f] !== undefined && payload[f] !== false) return `hub_only_field:${f}`;
  }
  if (payload.visibility === 'private') return 'private_visibility';
  if (findCallerCookieRejection(payload).rejected) return 'caller_cookies'; // the hub refuses these
  return optionNotInGo(payload);
}

/**
 * Sends the (already authenticated, already validated) request to a node. Tries each hub shard in turn, since nodes
 * connect to one shard each. Returns null when no node took it, so the caller processes on the hub.
 */
async function processOnNode(params: {
  shards: NodeRelayStub[];
  url: URL;
  method: string;
  headers: Headers;
  bodyText?: string;
}): Promise<Response | null> {
  const synthetic = new Request(params.url.toString(), {
    method: params.method,
    headers: params.headers,
    ...(params.bodyText !== undefined ? { body: params.bodyText } : {}),
  });
  const envelope = await buildRelayRequest(synthetic);
  if (!envelope) return null; // over the relay's 4 MiB request cap: the hub handles it
  for (const shard of params.shards) {
    let result: Awaited<ReturnType<NodeRelayStub['relayToNode']>>;
    try {
      result = await shard.relayToNode(envelope);
    } catch {
      continue;
    }
    if (!result) continue;
    const res = relayReplyToResponse(result.reply);
    const headers = new Headers(res.headers);
    headers.delete('x-edgefetch-relay');
    headers.set('x-edgefetch-processing', 'node');
    if (!headers.has('x-crawler-via')) {
      headers.set('x-crawler-via', `agent:${result.siteId}`);
    }
    return new Response(res.body, { status: res.status, headers });
  }
  return null;
}

/**
 * Answers an API request on a node. Returns null when the switch is off, the request needs the hub or no node took it,
 * and the caller then processes it here.
 */
export async function answerOnNode(params: {
  env: { NODE_PROCESSING?: string };
  request: Request;
  url: URL;
  payload: Record<string, unknown>;
  callerUserId: string;
  shards: () => NodeRelayStub[];
}): Promise<Response | null> {
  const { env, request, url, payload, callerUserId } = params;
  if (!nodeProcessingEnabled(env) || requestNeedsHub(payload, callerUserId) !== null) return null;
  const headers = new Headers({ 'content-type': 'application/json' });
  for (const h of ['accept', 'traceparent', 'tracestate']) {
    const v = request.headers.get(h);
    if (v) headers.set(h, v);
  }
  return processOnNode({ shards: params.shards(), url, method: 'POST', headers, bodyText: JSON.stringify(payload) });
}
