/**
 * Node processing (docs/HUB-NODE-PROCESSING-PLAN.md, phase 1): with `NODE_PROCESSING=on`, the hub authenticates and
 * checks a request as usual, then hands the processing to a connected node instead of doing it here. The node answers
 * with the Go hub built into every node since v2.8.37 (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`), so the
 * extraction runs once, in Go, on the node.
 *
 * Phase 1 forwards only requests a node can answer completely on its own:
 * - owner-level callers (CALLER_TOKEN, named caller keys, the owner's OAuth): a node's built-in hub acts as the owner;
 * - no hub-only features (connected MCP servers, hub collections, private visibility).
 * Everything else, and every request while no node can take it, is processed on the hub exactly as before.
 */
import { buildRelayRequest, relayReplyToResponse, type RelayReplyBody, type RelayRequestBody } from './node-relay';

export interface NodeRelayStub {
  relayToNode(envelope: RelayRequestBody): Promise<{ siteId: string; reply: RelayReplyBody } | null>;
}

/** `NODE_PROCESSING=on` (also 1/true/yes) turns node processing on; anything else, or unset, keeps it off. */
export function nodeProcessingEnabled(env: { NODE_PROCESSING?: string }): boolean {
  const raw = (env.NODE_PROCESSING ?? '').trim().toLowerCase();
  return raw === 'on' || raw === '1' || raw === 'true' || raw === 'yes';
}

/** Payload fields that need the Cloudflare hub itself (its MCP vault, D1 collections or per-user storage). */
const HUB_ONLY_SCRAPE_FIELDS = ['preferMcp', 'useConnectedMcp', 'allowedMcpTools', 'collectionId'] as const;

/** Why a scrape must stay on the hub, or null when a node can answer it on its own. */
export function scrapeNeedsHub(payload: Record<string, unknown>, callerUserId: string): string | null {
  if (callerUserId !== 'owner') return 'member_caller';
  if (payload.respectRobots === false || payload.robots === false) return 'robots_bypass_policy';
  for (const f of HUB_ONLY_SCRAPE_FIELDS) {
    if (payload[f] !== undefined && payload[f] !== false) return `hub_only_field:${f}`;
  }
  if (payload.visibility === 'private') return 'private_visibility';
  return null;
}

/**
 * Sends the (already authenticated, already validated) request to a node. Tries each hub shard in turn, since nodes
 * connect to one shard each. Returns null when no node took it, so the caller processes on the hub.
 */
export async function processOnNode(params: {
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
