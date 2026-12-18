/**
 * Asks a node to answer a request. This hub authenticates and checks the caller; a connected node reads the pages and
 * builds the answer with its built-in Go hub (`internal/agent/relay.go`, `cmd/edgefetch/hub_relay.go`).
 *
 * The node acts for the caller this hub names, and sends back the pages to store. This hub decides who owns them.
 * What needs this hub's keys is asked here and sent along (node-official-api.ts); what needs its storage or language model
 * is added to the answer (node-page.ts).
 */
import type { HubEventInput } from './activity-log';
import { recordNodeFetches } from './node-fetch-log';
import { askOfficialApis, type KeyStores, type RefusedPage, withoutCallerKeys } from './node-official-api';
import { addHubPart, splitPayload } from './node-page';
import { buildRelayRequest, relayReplyError, relayReplyToResponse, type RelayCatalog, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { storeNodeScreenshots } from './node-screenshots';
import { getActiveRequestTracer } from './otel';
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

/** One request for a node, after its caller was authenticated. */
export interface NodeCall {
  path: '/v1/scrape' | '/v1/extract' | '/v1/map' | '/v1/interact' | '/v1/jobs' | '/v1/company' | '/v1/catalog' | '/v1/crawl';
  payload: object;
  userId: string | undefined;
  /** What the activity log calls the request. */
  source: string;
  /** The client the caller used, which a kept browser session belongs to. */
  principal?: string | undefined;
  /** Store nothing, log nothing, and use no key or language model of this hub. A caller's own keys still count. */
  keepNothing?: boolean;
  /** Reads what a company profile needs from this hub. Called only when a node is about to be asked. */
  company?: () => Promise<RelayRequestBody['company']>;
  crawl?: RelayRequestBody['crawl'];
}

export interface NodeAnswer {
  status: number;
  via: string;
  body: Record<string, unknown>;
  retryAfter?: string;
  /** The products a catalog run read. */
  catalog?: RelayCatalog;
}

/** Asks a node to answer a request. Without a free node the answer is a 503 (`no_agents`). */
export type AskNode = (call: NodeCall) => Promise<NodeAnswer>;

export interface NodeDeps {
  env: OptionalStorageBindings;
  /** The hub's shards in the order to try them. Each node is connected to one. */
  shardsFor: (url: unknown) => NodeRelayStub[];
  /** The sites whose robots.txt the owner lets a request ignore. */
  robotsBypassHosts: () => Promise<string[]>;
  /** This hub's own host, which no request may name. */
  selfHost?: string | undefined;
  /** Where a caller's own API keys are, for a page whose site has an official API. */
  keys?: KeyStores;
  recordEvents?: (events: HubEventInput[]) => Promise<void>;
  /** Lets the answer go out before its fetches are logged. */
  waitUntil?: ((work: Promise<unknown>) => void) | undefined;
}

/** The web search this hub can run for a node: "serper" when it has that provider, else "any". */
function searchForNode(env: object): RelayRequestBody['search'] {
  const keys = env as Record<string, unknown>;
  if (keys.SERPER_API_KEY) return 'serper';
  return keys.BRAVE_API_KEY || keys.TAVILY_API_KEY || keys.SEARXNG_URL || keys.SEARCH ? 'any' : undefined;
}

function refusal(status: number, error: string, message: string): NodeAnswer {
  return { status, via: 'hub', body: { ok: false, error, message } };
}

export function createAskNode(deps: NodeDeps): AskNode {
  const { selfHost } = deps;
  return async (call) => {
    const payload = call.payload as Record<string, unknown>;
    const { path } = call;
    const env = call.keepNothing ? {} : deps.env;
    const bucket = path === '/v1/crawl' ? undefined : env.ARTIFACTS; // a crawl stores its own pages
    const userId = sanitizeStorageUserId(call.userId);
    let isPrivate = isPrivateRequestPayload(payload, userId);
    if (asksForHubItself(payload, selfHost)) return refusal(400, 'invalid_url', `disallowed hostname: ${selfHost}`);
    if (findCallerCookieRejection(payload).rejected) return { status: 400, via: 'hub', body: buildSessionCookieRejectedBody(isPrivate) };

    const readsPages = path === '/v1/scrape' || path === '/v1/extract';
    const split = readsPages
      ? splitPayload(payload, { env, userId, isPrivate, selfHost })
      : { ok: true as const, forNode: payload, part: null };
    if (!split.ok) return refusal(split.status, split.error, 'Invalid or unauthorized collectionId');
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
      return refusal(400, 'invalid_session_id', 'malformed interact sessionId');
    }

    const refused: RefusedPage[] = [];
    let officialApis: RelayRequestBody['officialApis'];
    if (readsPages) {
      const urls = path === '/v1/extract' && Array.isArray(payload.urls) ? payload.urls.slice(0, MAX_EXTRACT_URLS) : [payload.url];
      const apis = await askOfficialApis(urls, payload, { env, userId, isPrivate, selfHost, keys: deps.keys ?? {} });
      isPrivate = apis.isPrivate;
      if (urls.length > 0 && apis.refused.length === urls.length) {
        const { status, body } = apis.refused[0]!;
        return { status, via: 'hub', body: { ...body, ...(isPrivate ? { visibility: 'private' } : {}) } };
      }
      refused.push(...apis.refused);
      if (refused.length > 0) forNode.urls = (payload.urls as unknown[]).filter((u) => !refused.some((r) => r.url === u));
      if (apis.answers.length > 0) officialApis = apis.answers;
      if (isPrivate) forNode.visibility = 'private';
    }

    const envelope = await buildRelayRequest(
      new Request(`https://node.invalid${path}`, {
        method: 'POST',
        headers: { accept: 'application/json', 'content-type': 'application/json', ...getActiveRequestTracer()?.getTraceHeaders() },
        body: JSON.stringify(forNode),
      }),
    );
    if (!envelope) return refusal(413, 'payload_too_large', 'The request is over 4 MiB.');
    envelope.userId = userId;
    if (path === '/v1/interact') envelope.principal = call.principal?.trim() || 'default';
    if (!bucket) envelope.keepNothing = true;
    if (part) envelope.wantPages = true;
    if (officialApis) envelope.officialApis = officialApis;
    const search = path === '/v1/jobs' || path === '/v1/company' ? searchForNode(env) : undefined;
    if (search) envelope.search = search;
    if (call.crawl) envelope.crawl = call.crawl;
    if (forNode.respectRobots === false || forNode.robots === false) envelope.robotsBypassHosts = await deps.robotsBypassHosts();
    if (call.company) envelope.company = await call.company();
    const options: RelayOptions = {
      needsBrowser: path === '/v1/interact' || asksForBrowser(payload),
      ...(search && isPrivate ? { privateSearches: true } : {}),
      ...(onlySite ? { site: onlySite } : {}),
    };

    let problem = '';
    for (const shard of deps.shardsFor(payload.url)) {
      const result = await shard.relayToNode(envelope, options).catch((err: unknown) => {
        problem = err instanceof Error ? err.message : String(err);
        return null;
      });
      if (!result || relayReplyError(result.reply) === 'relay_node_busy') continue;
      const { reply, siteId } = result;
      const res = relayReplyToResponse(reply);
      const parsed = (await res.json().catch(() => null)) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) continue;
      const body = parsed as Record<string, unknown>;
      if (bucket) {
        await storePages(bucket, userId, isPrivate, reply);
        if (payload.ephemeral !== true) {
          // What a browser session shows belongs to its caller.
          await storeNodeScreenshots(body, { bucket, userId, isPrivate: isPrivate || path === '/v1/interact' });
        }
      }
      if (part) await addHubPart({ part, payload, body, pages: reply.pages ?? [], env, userId, isPrivate });
      if (Array.isArray(reply.salaries)) await storeSalaryObservations(env.META, reply.salaries as SalaryObservation[]);
      if (refused.length > 0 && Array.isArray(body.failedResults)) {
        body.failedResults.push(...refused.map((r) => ({ url: r.url, status: r.status, error: r.body.error, message: r.body.message, retryable: false })));
      }
      if (path === '/v1/interact') {
        if (typeof body.sessionId === 'string' && (payload.keepSession || session)) body.sessionId = `${siteId}.${body.sessionId}`;
        else delete body.sessionId; // the node has closed it
      }
      const via = res.headers.get('x-crawler-via') ?? `agent:${siteId}`;
      if (!call.keepNothing && Array.isArray(reply.fetches)) {
        const logged = recordNodeFetches(
          { env, recordEvents: deps.recordEvents },
          { fetches: reply.fetches, via: `agent:${siteId}`, siteId, source: call.source, isPrivate },
        );
        if (deps.waitUntil) deps.waitUntil(logged);
        else await logged;
      }
      const retryAfter = res.headers.get('retry-after');
      return {
        status: res.status,
        via,
        body,
        ...(retryAfter ? { retryAfter } : {}),
        ...(reply.catalog ? { catalog: reply.catalog } : {}),
      };
    }
    if (problem) console.warn(JSON.stringify({ msg: 'edgefetch.relay_failed', path, error: problem }));
    if (session) return refusal(503, 'session_node_unavailable', 'The node that holds this browser session is busy or not connected.');
    const what = options.needsBrowser ? 'a browser' : 'room for this request';
    return {
      ...refusal(503, 'no_agents', onlySite ? `The node "${onlySite}" is busy or not connected.` : `No connected node has ${what} right now.`),
      retryAfter: '10',
    };
  };
}
