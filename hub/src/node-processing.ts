/**
 * Node processing (docs/HUB-NODE-PROCESSING-PLAN.md): with `NODE_PROCESSING=on`, the hub authenticates and checks a
 * request as usual, then hands the processing to a connected node instead of doing it here. The node answers with its
 * built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`), so the extraction runs once, in Go.
 *
 * The node acts for the caller this hub names, and sends back the pages to store. This hub decides who owns them.
 * What needs this hub's storage or keys is added to a scrape's answer here (node-page.ts). A request that needs more than
 * that from this hub, and every request while no node can take it, is processed here.
 *
 * The shared scrape, extract, map, interact, jobs, company and catalog functions ask a node themselves, so every route and tool
 * that reads a page goes the same way.
 */
import { hasExplicitCallerApiKeys } from './api-keys';
import { addHubPart, splitScrapePayload } from './node-page';
import { buildRelayRequest, relayReplyError, relayReplyToResponse, type RelayCatalog, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { getActiveRequestTracer, type RequestTracer, setActiveSpanAttribute } from './otel';
import { type SalaryObservation, storeSalaryObservations } from './salaries';
import {
  findCallerCookieRejection,
  isPrivateRequestPayload,
  type OptionalStorageBindings,
  sanitizeStorageUserId,
  storeMarkdown,
} from './storage';

export interface NodeRelayStub {
  relayToNode(envelope: RelayRequestBody, opts?: RelayOptions): Promise<{ siteId: string; reply: RelayReplyBody } | null>;
}

/** `NODE_PROCESSING=on` (also 1/true/yes) turns node processing on; anything else, or unset, keeps it off. */
export function nodeProcessingEnabled(env: { NODE_PROCESSING?: string }): boolean {
  const raw = (env.NODE_PROCESSING ?? '').trim().toLowerCase();
  return raw === 'on' || raw === '1' || raw === 'true' || raw === 'yes';
}

/** Payload fields that need the Cloudflare hub itself (its MCP vault or D1 collections). */
const HUB_ONLY_FIELDS = ['preferMcp', 'useConnectedMcp', 'allowedMcpTools', 'collectionId'] as const;

/** Scrape options and formats the Go hub does not have yet. Remove each one here when Go gains it. */
const NOT_IN_GO_YET = ['apiKeys', 'auth', 'llm'] as const;
const GO_FORMATS = new Set([
  'markdown', 'text', 'html', 'rawHtml', 'rawBase64', 'links', 'images', 'branding', 'records', 'attributes', 'product', 'json', 'summary',
  'screenshot', 'llmsTxt',
]);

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
  for (const f of HUB_ONLY_FIELDS) {
    if (payload[f] !== undefined && payload[f] !== false) return `hub_only_field:${f}`;
  }
  if (findCallerCookieRejection(payload).rejected) return 'caller_cookies'; // the hub refuses these
  if (hasExplicitCallerApiKeys(payload)) return 'caller_api_keys';
  return optionNotInGo(payload);
}

/** Whether only a node with a browser can answer. */
function asksForBrowser(payload: Record<string, unknown>): boolean {
  const mode = typeof payload.renderMode === 'string' ? payload.renderMode.trim().toLowerCase() : '';
  return (
    mode === 'always' ||
    mode === 'browser' ||
    payload.mobile === true ||
    (Array.isArray(payload.actions) && payload.actions.length > 0) ||
    (Array.isArray(payload.formats) && payload.formats.some((f) => (typeof f === 'string' ? f : (f as { type?: unknown } | null)?.type) === 'screenshot'))
  );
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

/** Whether a request names this hub's own address, which the hub refuses. A node would not know it. */
function asksForHubItself(payload: Record<string, unknown>, selfHost: string | undefined): boolean {
  if (!selfHost) return false;
  return [payload.url, ...(Array.isArray(payload.urls) ? payload.urls : [])].some(
    (u) => typeof u === 'string' && URL.canParse(u.trim()) && new URL(u.trim()).hostname === selfHost,
  );
}

/** Stores the pages a node sent back. One that cannot be stored is logged: only a later `read_artifact` needs it. */
async function storePages(bucket: R2Bucket, userId: string, privateOnly: boolean, reply: RelayReplyBody): Promise<void> {
  if (!Array.isArray(reply.artifacts)) return;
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

/** One call of a shared scrape, extract, map, interact, jobs, company or catalog function, after its caller was authenticated. */
export interface NodeCall {
  path: '/v1/scrape' | '/v1/extract' | '/v1/map' | '/v1/interact' | '/v1/jobs' | '/v1/company' | '/v1/catalog';
  payload: object;
  userId: string | undefined;
  selfHost: string | undefined;
  /** The storage and language model the call may use. Without a bucket no page is kept, and the answer names none. */
  env: OptionalStorageBindings;
  /** Set when this hub runs the web searches the call needs (`RelayRequestBody.search`). */
  search?: RelayRequestBody['search'];
  /** Reads what a company profile needs from this hub. Called only when a node is about to be asked. */
  company?: () => Promise<RelayRequestBody['company']>;
}

export interface NodeAnswer {
  status: number;
  via: string;
  body: Record<string, unknown>;
  retryAfter?: string;
  processing?: 'node';
  /** The products a catalog run read. */
  catalog?: RelayCatalog;
}

/** Asks a node to answer a call. Null means that the hub must process it. */
export type AskNode = (call: NodeCall) => Promise<NodeAnswer | null>;

/** Response header of an answer that a node processed. */
export function processingHeader(out: { processing?: 'node' }): Record<string, string> {
  return out.processing ? { 'x-edgefetch-processing': out.processing } : {};
}

/**
 * Builds the function that hands calls to nodes. It tries each hub shard in turn, since nodes connect to one shard
 * each, and answers null when the switch is off, the call needs the hub or no node is free.
 */
export function createAskNode(
  env: { NODE_PROCESSING?: string },
  shardsFor: (url: unknown) => NodeRelayStub[],
  /** The sites whose robots.txt the owner lets a request ignore. */
  robotsBypassHosts: () => Promise<string[]>,
): AskNode {
  return async (call) => {
    const payload = call.payload as Record<string, unknown>;
    const isInteract = call.path === '/v1/interact';
    if (!nodeProcessingEnabled(env) || asksForHubItself(payload, call.selfHost)) return null;
    const userId = sanitizeStorageUserId(call.userId);
    const isPrivate = isPrivateRequestPayload(payload, userId);
    const { env: callEnv, selfHost } = call;
    const split =
      call.path === '/v1/scrape'
        ? splitScrapePayload(payload, { env: callEnv, userId, isPrivate, selfHost })
        : { ok: true as const, forNode: payload, part: null };
    if (!split.ok) {
      return { status: split.status, via: 'hub', body: { ok: false, error: split.error, message: 'Invalid or unauthorized collectionId' } };
    }
    const { site, ...forNode } = split.forNode; // the hub picks the node, so the node need not know its name
    const { part } = split;
    const onlySite = typeof site === 'string' ? site.trim().toLowerCase() : '';
    if ((isInteract ? interactNeedsHub(forNode) : requestNeedsHub(forNode)) !== null) return null;
    const tracer: RequestTracer | null = getActiveRequestTracer();
    const envelope = await buildRelayRequest(
      new Request(`https://node.invalid${call.path}`, {
        method: 'POST',
        headers: { accept: 'application/json', 'content-type': 'application/json', ...tracer?.getTraceHeaders() },
        body: JSON.stringify(forNode),
      }),
    );
    if (!envelope) return null; // over the relay's 4 MiB request cap
    envelope.userId = userId;
    if (!callEnv.ARTIFACTS) envelope.keepNothing = true;
    if (part) envelope.wantPage = true;
    if (call.search) envelope.search = call.search;
    if (forNode.respectRobots === false || forNode.robots === false) envelope.robotsBypassHosts = await robotsBypassHosts();
    if (call.company) envelope.company = await call.company();
    for (const shard of shardsFor(payload.url)) {
      const result = await shard
        .relayToNode(envelope, { needsBrowser: isInteract || asksForBrowser(payload), ...(call.search && isPrivate ? { privateSearches: true } : {}), ...(onlySite ? { site: onlySite } : {}) })
        .catch(() => null);
      if (!result || relayReplyError(result.reply) === 'relay_node_busy') continue;
      const res = relayReplyToResponse(result.reply);
      const body = (await res.json().catch(() => null)) as unknown;
      if (!body || typeof body !== 'object' || Array.isArray(body)) continue;
      if (callEnv.ARTIFACTS) await storePages(callEnv.ARTIFACTS, userId, isPrivate, result.reply);
      if (part) {
        const page = result.reply.page;
        await addHubPart({ part, payload, body: body as Record<string, unknown>, page, env: callEnv, userId, isPrivate });
      }
      if (Array.isArray(result.reply.salaries)) await storeSalaryObservations(callEnv.META, result.reply.salaries as SalaryObservation[]);
      setActiveSpanAttribute('edgefetch.processing', 'node');
      const retryAfter = res.headers.get('retry-after');
      return {
        status: res.status,
        via: res.headers.get('x-crawler-via') ?? `agent:${result.siteId}`,
        body: body as Record<string, unknown>,
        ...(retryAfter ? { retryAfter } : {}),
        processing: 'node',
        ...(result.reply.catalog ? { catalog: result.reply.catalog } : {}),
      };
    }
    return null;
  };
}
