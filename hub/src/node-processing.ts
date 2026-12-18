/**
 * Node processing (docs/HUB-NODE-PROCESSING-PLAN.md): with `NODE_PROCESSING=on`, the hub authenticates and checks a
 * request as usual, then hands the processing to a connected node instead of doing it here. The node answers with its
 * built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`), so the extraction runs once, in Go.
 *
 * The node acts for the caller this hub names, and sends back the pages to store. This hub decides who owns them.
 * A request that needs something only this hub has, and every request while no node can take it, is processed here.
 */
import { buildRelayRequest, relayReplyToResponse, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { findCallerCookieRejection, isPrivateRequestPayload, sanitizeStorageUserId, storeMarkdown } from './storage';

export interface NodeRelayStub {
  relayToNode(envelope: RelayRequestBody, opts?: { needsBrowser?: boolean }): Promise<{ siteId: string; reply: RelayReplyBody } | null>;
}

interface NodeProcessingEnv {
  NODE_PROCESSING?: string;
  ARTIFACTS?: R2Bucket;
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
export function requestNeedsHub(payload: Record<string, unknown>): string | null {
  if (payload.respectRobots === false || payload.robots === false) return 'robots_bypass_policy';
  for (const f of HUB_ONLY_FIELDS) {
    if (payload[f] !== undefined && payload[f] !== false) return `hub_only_field:${f}`;
  }
  if (findCallerCookieRejection(payload).rejected) return 'caller_cookies'; // the hub refuses these
  return optionNotInGo(payload);
}

/** Whether only a node with a browser can answer. */
function asksForBrowser(payload: Record<string, unknown>): boolean {
  const mode = typeof payload.renderMode === 'string' ? payload.renderMode.trim().toLowerCase() : '';
  return mode === 'always' || mode === 'browser' || (Array.isArray(payload.actions) && payload.actions.length > 0);
}

/**
 * Why an interact call must stay on the hub, or null. A kept browser session lives on one node, and the hub signs its
 * ID, so only a call that starts and ends its own session can go to any node.
 */
export function interactNeedsHub(payload: Record<string, unknown>): string | null {
  if (payload.sessionId || payload.keepSession) return 'browser_session';
  const formats = Array.isArray(payload.formats) ? payload.formats.filter((f) => f !== 'transcript') : undefined;
  return requestNeedsHub({ ...payload, ...(formats ? { formats } : {}) });
}

/** Stores the pages a node sent back. One that cannot be stored is logged: only a later `read_artifact` needs it. */
async function storePages(env: NodeProcessingEnv, userId: string, privateOnly: boolean, reply: RelayReplyBody): Promise<void> {
  const bucket = env.ARTIFACTS;
  if (!bucket || !Array.isArray(reply.artifacts)) return;
  await Promise.all(
    reply.artifacts
      .filter((a) => typeof a?.markdown === 'string' && a.markdown.length > 0)
      .map((a) =>
        storeMarkdown({ bucket, userId, privateOnly: privateOnly || a.private === true, markdown: a.markdown }).catch((err: unknown) => {
          console.warn(JSON.stringify({ msg: 'edgefetch.node_page_not_stored', error: err instanceof Error ? err.message : String(err) }));
        }),
      ),
  );
}

/**
 * Answers an authenticated and checked API request on a node. Tries each hub shard in turn, since nodes connect to one
 * shard each. Returns null when the switch is off, the request needs the hub or no node took it; the caller then
 * processes it here.
 */
export async function answerOnNode(params: {
  env: NodeProcessingEnv;
  request: Request;
  url: URL;
  payload: Record<string, unknown>;
  callerUserId: string;
  shards: () => NodeRelayStub[];
  /** The route's own check; requestNeedsHub when left out. */
  needsHub?: (payload: Record<string, unknown>) => string | null;
}): Promise<Response | null> {
  const { env, request, url, payload, callerUserId, needsHub = requestNeedsHub } = params;
  if (!nodeProcessingEnabled(env) || needsHub(payload) !== null) return null;
  const headers = new Headers({ 'content-type': 'application/json' });
  for (const h of ['accept', 'traceparent', 'tracestate']) {
    const v = request.headers.get(h);
    if (v) headers.set(h, v);
  }
  const envelope = await buildRelayRequest(new Request(url.toString(), { method: 'POST', headers, body: JSON.stringify(payload) }));
  if (!envelope) return null; // over the relay's 4 MiB request cap
  const userId = sanitizeStorageUserId(callerUserId);
  const isPrivate = isPrivateRequestPayload(payload, callerUserId);
  const needsBrowser = url.pathname === '/v1/interact' || asksForBrowser(payload);
  for (const shard of params.shards()) {
    let result: Awaited<ReturnType<NodeRelayStub['relayToNode']>>;
    try {
      result = await shard.relayToNode({ ...envelope, userId }, { needsBrowser });
    } catch {
      continue;
    }
    if (!result) continue;
    await storePages(env, userId, isPrivate, result.reply);
    const res = relayReplyToResponse(result.reply);
    const out = new Headers(res.headers);
    out.delete('x-edgefetch-relay');
    out.set('x-edgefetch-processing', 'node');
    out.set('cache-control', isPrivate ? 'private, no-store' : 'no-store');
    if (!out.has('x-crawler-via')) out.set('x-crawler-via', `agent:${result.siteId}`);
    return new Response(res.body, { status: res.status, headers: out });
  }
  return null;
}
