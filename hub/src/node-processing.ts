/**
 * Node processing (docs/HUB-NODE-PROCESSING-PLAN.md): with `NODE_PROCESSING=on`, the hub authenticates and checks a
 * request as usual, then hands the processing to a connected node instead of doing it here. The node answers with its
 * built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`), so the extraction runs once, in Go.
 *
 * The node acts for the caller this hub names, and sends back the pages to store. This hub decides who owns them.
 * What needs this hub's keys is asked here and sent along (node-official-api.ts); what needs its storage or language model
 * is added to the answer (node-page.ts). While no node can take a request, it is processed here.
 *
 * The shared scrape, extract, map, interact, jobs, company and catalog functions ask a node themselves, so every route and tool
 * that reads a page goes the same way.
 */
import { askOfficialApis, type KeyStores, type RefusedPage, withoutCallerKeys } from './node-official-api';
import { addHubPart, splitPayload } from './node-page';
import { buildRelayRequest, relayReplyError, relayReplyToResponse, type RelayCatalog, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { getActiveRequestTracer, type RequestTracer, setActiveSpanAttribute } from './otel';
import { storeNodeScreenshots } from './scrape/screenshots';
import { type SalaryObservation, storeSalaryObservations } from './salaries';
import {
  buildSessionCookieRejectedBody,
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

const MAX_EXTRACT_URLS = 20;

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
 * The node that holds a kept browser session, and the ID the session has there: `<node>.<ID>`. The node signs its ID for
 * the caller and their client, so only they can use it.
 */
function sessionOf(payload: Record<string, unknown>): { site: string; id: string } | null {
  const m = typeof payload.sessionId === 'string' ? /^([a-z0-9][a-z0-9_-]{0,31})\.(efi_[0-9a-z.]+)$/i.exec(payload.sessionId.trim()) : null;
  return m ? { site: m[1]!.toLowerCase(), id: m[2]! } : null;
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
  /** The client the caller used, which a kept browser session belongs to. */
  principal?: string;
  /** The caller's own API keys, for a page whose site has an official API. */
  keys?: KeyStores;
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
    const { env: callEnv, selfHost, path } = call;
    if (!nodeProcessingEnabled(env) || asksForHubItself(payload, selfHost)) return null;
    const userId = sanitizeStorageUserId(call.userId);
    let isPrivate = isPrivateRequestPayload(payload, userId);
    if (findCallerCookieRejection(payload).rejected) return { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivate) };

    const readsPages = path === '/v1/scrape' || path === '/v1/extract';
    const split = readsPages
      ? splitPayload(payload, { env: callEnv, userId, isPrivate, selfHost })
      : { ok: true as const, forNode: payload, part: null };
    if (!split.ok) {
      return { status: split.status, via: 'hub', body: { ok: false, error: split.error, message: 'Invalid or unauthorized collectionId' } };
    }
    const { part } = split;

    // The hub picks the node and has tried the caller's connected servers, so the node need not know about either.
    const { site, auth: _auth, preferMcp: _prefer, useConnectedMcp: _connected, allowedMcpTools: _tools, ...rest } = split.forNode;
    const forNode = withoutCallerKeys(rest);
    let onlySite = typeof site === 'string' ? site.trim().toLowerCase() : '';
    const session = path === '/v1/interact' ? sessionOf(payload) : null;
    if (session) {
      onlySite = session.site;
      forNode.sessionId = session.id;
    } else if (path === '/v1/interact' && payload.sessionId) {
      return { status: 400, via: 'hub', body: { ok: false, error: 'invalid_session_id', message: 'malformed interact sessionId' } };
    }

    const refused: RefusedPage[] = [];
    let officialApis: RelayRequestBody['officialApis'];
    if (readsPages) {
      const urls = path === '/v1/extract' && Array.isArray(payload.urls) ? payload.urls.slice(0, MAX_EXTRACT_URLS) : [payload.url];
      const apis = await askOfficialApis(urls, payload, { env: callEnv, userId, isPrivate, selfHost, keys: call.keys ?? {} });
      isPrivate = apis.isPrivate;
      if (apis.refused.length === urls.length) {
        const { status, body } = apis.refused[0]!;
        return { status, via: 'hub', body: { ...body, ...(isPrivate ? { visibility: 'private' } : {}) } };
      }
      refused.push(...apis.refused);
      if (refused.length > 0) forNode.urls = (payload.urls as unknown[]).filter((u) => !refused.some((r) => r.url === u));
      if (apis.answers.length > 0) officialApis = apis.answers;
      if (isPrivate) forNode.visibility = 'private';
    }

    const tracer: RequestTracer | null = getActiveRequestTracer();
    const envelope = await buildRelayRequest(
      new Request(`https://node.invalid${path}`, {
        method: 'POST',
        headers: { accept: 'application/json', 'content-type': 'application/json', ...tracer?.getTraceHeaders() },
        body: JSON.stringify(forNode),
      }),
    );
    if (!envelope) return null; // over the relay's 4 MiB request cap
    envelope.userId = userId;
    if (call.principal) envelope.principal = call.principal;
    if (!callEnv.ARTIFACTS) envelope.keepNothing = true;
    if (part) envelope.wantPages = true;
    if (officialApis) envelope.officialApis = officialApis;
    if (call.search) envelope.search = call.search;
    if (forNode.respectRobots === false || forNode.robots === false) envelope.robotsBypassHosts = await robotsBypassHosts();
    if (call.company) envelope.company = await call.company();
    const options: RelayOptions = {
      needsBrowser: path === '/v1/interact' || asksForBrowser(payload),
      ...(call.search && isPrivate ? { privateSearches: true } : {}),
      ...(onlySite ? { site: onlySite } : {}),
    };
    for (const shard of shardsFor(payload.url)) {
      const result = await shard.relayToNode(envelope, options).catch(() => null);
      if (!result || relayReplyError(result.reply) === 'relay_node_busy') continue;
      const res = relayReplyToResponse(result.reply);
      const parsed = (await res.json().catch(() => null)) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) continue;
      const body = parsed as Record<string, unknown>;
      if (callEnv.ARTIFACTS) {
        await storePages(callEnv.ARTIFACTS, userId, isPrivate, result.reply);
        if (payload.ephemeral !== true) {
          // What a browser session shows belongs to its caller.
          await storeNodeScreenshots(body, { bucket: callEnv.ARTIFACTS, userId, isPrivate: isPrivate || path === '/v1/interact' });
        }
      }
      if (part) await addHubPart({ part, payload, body, pages: result.reply.pages ?? [], env: callEnv, userId, isPrivate });
      if (Array.isArray(result.reply.salaries)) await storeSalaryObservations(callEnv.META, result.reply.salaries as SalaryObservation[]);
      if (refused.length > 0 && Array.isArray(body.failedResults)) {
        body.failedResults.push(...refused.map((r) => ({ url: r.url, status: r.status, error: r.body.error, message: r.body.message, retryable: false })));
      }
      if (path === '/v1/interact') {
        if (typeof body.sessionId === 'string' && (payload.keepSession || session)) body.sessionId = `${result.siteId}.${body.sessionId}`;
        else delete body.sessionId; // the node has closed it
      }
      setActiveSpanAttribute('edgefetch.processing', 'node');
      const retryAfter = res.headers.get('retry-after');
      return {
        status: res.status,
        via: res.headers.get('x-crawler-via') ?? `agent:${result.siteId}`,
        body,
        ...(retryAfter ? { retryAfter } : {}),
        processing: 'node',
        ...(result.reply.catalog ? { catalog: result.reply.catalog } : {}),
      };
    }
    if (!session) return null;
    return {
      status: 503,
      via: 'hub',
      body: { ok: false, error: 'session_node_unavailable', message: 'The node that holds this browser session is busy or not connected.' },
    };
  };
}
