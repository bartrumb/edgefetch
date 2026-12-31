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
import { findOfficialApis, type KeyStores, type RefusedPage } from './node-official-api';
import { addHubPart, splitPayload } from './node-page';
import { relayEnvelope, relayReplyError, relayReplyToResponse, type RelayCatalog, type RelayOptions, type RelayReplyBody, type RelayRequestBody } from './node-relay';
import { storeNodeScreenshots } from './node-screenshots';
import { getActiveRequestTracer } from './otel';
import { type SalaryObservation, storeSalaryObservations } from './salaries';
import { type OptionalStorageBindings, sanitizeStorageUserId, storeMarkdown, storeRawRelayArtifact } from './storage';
import { callCoreWasm, WasmInputBudgetExceededError } from './wasm-bridge';

export interface NodeRelayStub {
  relayToNode(envelope: RelayRequestBody, opts?: RelayOptions): Promise<{ siteId: string; reply: RelayReplyBody } | null>;
}

/** Stores the artifacts a node sent back. One that cannot be stored is logged: only a later `read_artifact` needs it. */
async function storePages(bucket: R2Bucket, userId: string, privateOnly: boolean, reply: RelayReplyBody): Promise<void> {
  if (!Array.isArray(reply.artifacts)) return;
  await Promise.all(
    reply.artifacts.map((a) => {
      if (
        typeof a?.rawGzipB64 === 'string' &&
        a.rawGzipB64.length > 0 &&
        typeof a.blobSha256 === 'string' &&
        typeof a.contentSha256 === 'string' &&
        typeof a.contentBytes === 'number'
      ) {
        return storeRawRelayArtifact({
          bucket,
          userId,
          privateOnly: privateOnly || a.private === true,
          rawGzipB64: a.rawGzipB64,
          blobSha256: a.blobSha256,
          contentSha256: a.contentSha256,
          contentBytes: a.contentBytes,
        }).catch((err: unknown) => {
          console.warn(JSON.stringify({ msg: 'edgefetch.node_raw_artifact_not_stored', error: err instanceof Error ? err.message : String(err) }));
        });
      }
      if (typeof a?.markdown === 'string' && a.markdown.length > 0) {
        return storeMarkdown({ bucket, userId, privateOnly: privateOnly || a.private === true, markdown: a.markdown }).catch((err: unknown) => {
          console.warn(JSON.stringify({ msg: 'edgefetch.node_page_not_stored', error: err instanceof Error ? err.message : String(err) }));
        });
      }
      return Promise.resolve();
    }),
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
  const configured = Object.entries(env).filter(([, value]) => value).map(([name]) => name);
  return callCoreWasm<{ mode: 'serper' | 'any' | '' }>('node_search_mode', { configured }).mode || undefined;
}

const tooLarge = (): NodeAnswer => ({
  ...callCoreWasm<{ status: number; body: Record<string, unknown> }>('node_missing', { tooLarge: true }),
  via: 'hub',
});

/** What a node may say on this hub's trace about the answer it gave. */
const NODE_TRACE_ATTRIBUTES = [
  'edgefetch.adapter_id',
  'crawler.outcome',
  'edgefetch.jobs.mode',
  'edgefetch.jobs.boards_discovered',
  'edgefetch.jobs.jobs_returned',
];

/** Times one node's work in the trace, and lets the node's own spans hang below it. `optional`: no node may be able to. */
async function relayTraced(shard: NodeRelayStub, envelope: RelayRequestBody, options: RelayOptions, source: string | undefined, optional = false) {
  const tracer = getActiveRequestTracer();
  if (!tracer) return shard.relayToNode(envelope, options);
  return tracer.withSpan('edgefetch.dispatch', { kind: 2, attributes: { 'crawler.source': source ?? '', 'url.path': envelope.path } }, async (span, child) => {
    const { traceparent } = child.getTraceHeaders();
    const result = await shard.relayToNode({ ...envelope, headers: { ...envelope.headers, ...(traceparent ? { traceparent } : {}) } }, options);
    if (result) {
      span.setAttribute('crawler.via', `agent:${result.siteId}`);
      span.setAttribute('http.response.status_code', result.reply.status);
    } else if (optional) {
      span.discard();
    }
    span.setStatus(result !== null && result.reply.status < 500);
    return result;
  });
}

function traceAnswer(trace: RelayReplyBody['trace']): void {
  const tracer = getActiveRequestTracer();
  for (const name of NODE_TRACE_ATTRIBUTES) {
    const value = trace?.[name];
    if (typeof value === 'string' || typeof value === 'number') tracer?.setAttribute(name, value);
  }
}

export function createAskNode(deps: NodeDeps): AskNode {
  const { selfHost } = deps;
  return async (call) => {
    const payload = call.payload as Record<string, unknown>;
    const { path } = call;
    const env = call.keepNothing ? {} : deps.env;
    const bucket = path === '/v1/crawl' ? undefined : env.ARTIFACTS; // a crawl stores its own pages
    const userId = sanitizeStorageUserId(call.userId);
    let split: ReturnType<typeof splitPayload>;
    try {
      split = splitPayload(payload, { env, path, userId, selfHost, principal: call.principal, hasBucket: bucket !== undefined });
    } catch (err) {
      if (err instanceof WasmInputBudgetExceededError) return tooLarge();
      throw err;
    }
    const { plan, part } = split;
    if (plan.refusal) return { ...plan.refusal, via: 'hub' };
    const { forNode } = plan;
    let isPrivate = plan.private;

    const refused: RefusedPage[] = [];
    const pageUrls = plan.pageUrls ?? [];
    const apis = plan.readsPages ? await findOfficialApis(pageUrls, payload, { env, userId, isPrivate, selfHost, keys: deps.keys ?? {} }) : null;
    if (apis?.isPrivate) {
      isPrivate = true;
      forNode.visibility = 'private';
    }

    const ephemeral = payload.ephemeral === true || call.keepNothing === true;
    const envelope = relayEnvelope(path, forNode);
    if (!envelope) return tooLarge();
    envelope.userId = userId;
    if (plan.principal) envelope.principal = plan.principal;
    if (!bucket || ephemeral) envelope.keepNothing = true;
    if (part) envelope.wantPages = true;
    const search = plan.allowsSearch ? searchForNode(env) : undefined;
    if (search) envelope.search = search;
    if (call.crawl) envelope.crawl = call.crawl;
    if (plan.needsRobotsBypass) envelope.robotsBypassHosts = await deps.robotsBypassHosts();
    if (call.company) envelope.company = await call.company();
    if (plan.largeFilesMaxBytes) envelope.largeFiles = { maxBytes: plan.largeFilesMaxBytes };
    const largeFilesOf = plan.largeFilesMaxBytes && isPrivate ? userId : plan.largeFilesOf;
    const options: RelayOptions = {
      needsBrowser: plan.needsBrowser,
      ...(search && isPrivate ? { privateSearches: true } : {}),
      ...(plan.site ? { site: plan.site } : {}),
      ...(plan.stickyHost ? { stickyHost: plan.stickyHost } : {}),
      ...(largeFilesOf ? { largeFilesOf } : {}),
    };

    type NodeResult = { siteId: string; reply: RelayReplyBody };
    const logFetches = async ({ siteId, reply }: NodeResult): Promise<void> => {
      if (call.keepNothing || !Array.isArray(reply.fetches)) return;
      const logged = recordNodeFetches(
        { env, recordEvents: deps.recordEvents },
        {
          fetches: reply.fetches,
          via: `agent:${siteId}`,
          siteId,
          source: call.source,
          isPrivate: isPrivate || plan.privateFetches,
          ephemeral: payload.ephemeral === true || call.keepNothing,
        },
      );
      if (deps.waitUntil) deps.waitUntil(logged);
      else await logged;
    };
    /** The answer of a node with a browser, when `first` came from a node that lacked the one it needed. */
    const fromBrowserNode = async (first: NodeResult): Promise<NodeResult | null> => {
      if (!plan.browserIfProblem || !first.reply.fetches?.some((f) => f.problem === plan.browserIfProblem)) return null;
      for (const shard of deps.shardsFor(payload.url)) {
        const result = await relayTraced(shard, envelope, { ...options, needsBrowser: true }, call.source, true).catch(() => null);
        if (!result || relayReplyError(result.reply) === 'relay_node_busy') continue;
        const status = result.reply.status;
        if (status >= 500) continue;
        await logFetches(first);
        return result;
      }
      return null;
    };

    let problem = '';
    const relay = async (): Promise<NodeAnswer | 'not_cached' | null> => {
      for (const shard of deps.shardsFor(payload.url)) {
        const first = await relayTraced(shard, envelope, options, call.source).catch((err: unknown) => {
          problem = err instanceof Error ? err.message : String(err);
          return null;
        });
        if (!first || relayReplyError(first.reply) === 'relay_node_busy') continue;
        const result = (await fromBrowserNode(first)) ?? first;
        const { reply, siteId } = result;
        const res = relayReplyToResponse(reply);
        const parsed = (await res.json().catch(() => null)) as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) continue;
        const body = parsed as Record<string, unknown>;
        if (envelope.onlyCached && body.error === 'not_cached') return 'not_cached';
        traceAnswer(reply.trace);
        if (bucket && !ephemeral) {
          await storePages(bucket, userId, isPrivate, reply);
          // What a browser session shows belongs to its caller.
          await storeNodeScreenshots(body, { bucket, userId, isPrivate: isPrivate || plan.privateScreenshots });
        }
        if (part) await addHubPart({ part, payload, body, pages: reply.pages ?? [], env, userId, isPrivate });
        if (!ephemeral && !isPrivate && Array.isArray(reply.salaries)) {
          const valid = callCoreWasm<{ observations: SalaryObservation[] | null }>('salary_validate', {
            observations: reply.salaries,
          }).observations;
          if (valid && valid.length > 0) await storeSalaryObservations(env.META, valid);
        }
        const shaped = callCoreWasm<{
          via: string;
          setBodyVia?: string;
          rewriteResultsVia?: string;
          setSessionId?: string;
          deleteSession?: boolean;
          deleteActionResults?: boolean;
          setUrl?: string;
          deleteRecords?: boolean;
          setFallbackSearch?: boolean;
          setFallbackRan?: boolean;
          replaceUnverifiedLeads?: boolean;
          unverifiedLeads?: unknown[];
          leadsDropped?: number;
          leadsDroppedReasons?: Record<string, number>;
          appendedFailed?: unknown[];
        }>('node_shape_reply', {
          path,
          siteId,
          headerVia: res.headers.get('x-crawler-via') ?? '',
          bodyVia: typeof body.via === 'string' ? body.via : '',
          sessionId: typeof body.sessionId === 'string' ? body.sessionId : '',
          keepSession: Boolean(payload.keepSession || plan.keepsSession),
          hasFailedResults: Array.isArray(body.failedResults),
          hasActions: Array.isArray(body.actions),
          ...(path === '/v1/interact'
            ? {
                bodyUrl: typeof body.url === 'string' ? body.url : '',
                finalUrl: typeof body.finalUrl === 'string' ? body.finalUrl : '',
                reqUrl: typeof payload.url === 'string' ? payload.url : '',
                wantsRecords: Array.isArray(payload.formats) && payload.formats.includes('records'),
              }
            : {}),
          ...(path === '/v1/jobs'
            ? {
                fallbackSearch: payload.fallbackSearch === true,
                coverage: typeof body.coverage === 'string' ? body.coverage : '',
                ...(typeof payload.query === 'string' ? { query: payload.query } : {}),
                ...(typeof payload.company === 'string' ? { company: payload.company } : {}),
                ...(Array.isArray(payload.domains) ? { domains: payload.domains.filter((d): d is string => typeof d === 'string') } : {}),
                ...(Array.isArray(body.unverifiedLeads)
                  ? { unverifiedLeads: body.unverifiedLeads.filter((x) => typeof x === 'object' && x !== null && !Array.isArray(x)) }
                  : {}),
              }
            : {}),
          refused,
        });
        if (shaped.appendedFailed?.length && Array.isArray(body.failedResults)) {
          body.failedResults.push(...shaped.appendedFailed);
        } else if (shaped.appendedFailed?.length && path === '/v1/scrape' && Array.isArray(body.results)) {
          for (const f of shaped.appendedFailed as Record<string, unknown>[]) body.results.push({ ok: false, ...f });
          body.total = body.results.length;
          body.failed = (typeof body.failed === 'number' ? body.failed : 0) + shaped.appendedFailed.length;
        }
        if (shaped.setSessionId) body.sessionId = shaped.setSessionId;
        else if (shaped.deleteSession) delete body.sessionId;
        if (shaped.deleteActionResults) delete body.actionResults;
        if (shaped.setUrl) body.url = shaped.setUrl;
        if (shaped.deleteRecords) {
          delete body.records;
          if (typeof body.returned === 'number' && typeof body.total === 'number') {
            delete body.returned;
            delete body.total;
          }
        }
        if (shaped.setFallbackSearch && body.fallbackSearch === undefined) body.fallbackSearch = true;
        if (shaped.setFallbackRan && body.fallbackRan === undefined) body.fallbackRan = true;
        if (shaped.replaceUnverifiedLeads) {
          body.unverifiedLeads = shaped.unverifiedLeads ?? [];
          if (shaped.leadsDropped && shaped.leadsDropped > 0) {
            const prevDropped = typeof body.leadsDropped === 'number' ? body.leadsDropped : 0;
            body.leadsDropped = prevDropped + shaped.leadsDropped;
            const prevReasons =
              body.leadsDroppedReasons && typeof body.leadsDroppedReasons === 'object' && !Array.isArray(body.leadsDroppedReasons)
                ? { ...(body.leadsDroppedReasons as Record<string, number>) }
                : {};
            for (const [k, v] of Object.entries(shaped.leadsDroppedReasons ?? {})) {
              prevReasons[k] = (prevReasons[k] ?? 0) + v;
            }
            body.leadsDroppedReasons = prevReasons;
          }
        }
        const { via } = shaped;
        if (shaped.setBodyVia) body.via = shaped.setBodyVia;
        if (shaped.rewriteResultsVia && Array.isArray(body.results)) {
          for (const item of body.results) {
            if (item && typeof item === 'object' && !Array.isArray(item) && (item as Record<string, unknown>).via === 'local-hub') {
              (item as Record<string, unknown>).via = shaped.rewriteResultsVia;
            }
          }
        }
        await logFetches(result);
        const retryAfter = res.headers.get('retry-after');
        return {
          status: res.status,
          via,
          body,
          ...(retryAfter ? { retryAfter } : {}),
          ...(reply.catalog ? { catalog: reply.catalog } : {}),
        };
      }
      return null;
    };

    let answer: Awaited<ReturnType<typeof relay>> = 'not_cached';
    if (apis?.hasRequests && path === '/v1/scrape' && plan.takesCached) {
      envelope.onlyCached = true;
      answer = await relay();
      delete envelope.onlyCached;
    }
    if (answer === 'not_cached') {
      if (apis) {
        const asked = await apis.ask();
        if (asked.refused.length > 0) {
          const filtered = callCoreWasm<{
            shortCircuit: boolean;
            status?: number;
            body?: Record<string, unknown>;
            remainingUrls?: unknown[];
          }>('node_official_api_filter', {
            pageUrls,
            payloadUrls: Array.isArray(payload.urls) ? payload.urls : [],
            refused: asked.refused,
            isPrivate,
          });
          if (filtered.shortCircuit) {
            return { status: filtered.status!, via: 'hub', body: filtered.body! };
          }
          refused.push(...asked.refused);
          forNode.urls = filtered.remainingUrls ?? [];
          Object.assign(envelope, relayEnvelope(path, forNode));
        }
        if (asked.answers.length > 0) envelope.officialApis = asked.answers;
      }
      answer = await relay();
    }
    if (answer && answer !== 'not_cached') return answer;
    if (problem) console.warn(JSON.stringify({ msg: 'edgefetch.relay_failed', path, error: problem }));
    const { site, keepsSession, needsBrowser } = plan;
    const missing = callCoreWasm<{ status: number; body: Record<string, unknown>; retryAfter?: string }>('node_missing', {
      site,
      keepsSession,
      needsBrowser,
    });
    return { ...missing, via: 'hub' };
  };
}
