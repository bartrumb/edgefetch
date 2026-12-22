/**
 * An `askNode` for suites that call one hub function without the Worker. The real Go node does the work
 * (cmd/edgefetch/hub_test_node_test.go) and `replies` plays the internet for it.
 */
import { type AskNode, createAskNode, type NodeDeps } from '../../src/node-processing';
import type { RelayOptions, RelayReplyBody, RelayRequestBody } from '../../src/node-relay';
import { connectTestNode } from './test-node.mjs';
import { askBrowserSessionProtocolHarness, type BrowserSessionProtocolHarness, type TestBrowser } from './test-browser';

interface SiteReply {
  status?: number;
  finalUrl?: string;
  contentType?: string;
  etag?: string;
  lastModified?: string;
  retryAfter?: string;
  cfMitigated?: string;
  headers?: Record<string, string>;
  body?: string;
  bodyEncoding?: string;
  problem?: string;
}

/** Answers a batch of requests as a node does: `{ results: [...] }` in `bodyText`. */
// biome-ignore lint/suspicious/noExplicitAny: the suites' stubs each declare only the arguments they read
export type SiteReplies = (target: any, body: any, site?: any, tool?: any) => Promise<{ status?: number; bodyText?: string }>;

const ALLOW_ALL = 'User-agent: *\nAllow: /\n';

function asResponse(url: string, r: SiteReply): Response {
  if (r.finalUrl && r.finalUrl !== url) return new Response(null, { status: 302, headers: { location: r.finalUrl } });
  const headers = new Headers(r.headers);
  const named = { 'content-type': r.contentType, etag: r.etag, 'last-modified': r.lastModified, 'retry-after': r.retryAfter, 'cf-mitigated': r.cfMitigated };
  for (const [name, value] of Object.entries(named)) if (value) headers.set(name, value);
  const body = r.bodyEncoding === 'base64' ? new Uint8Array(Buffer.from(r.body ?? '', 'base64')) : (r.body ?? '');
  return new Response(r.status === 204 || r.status === 304 ? null : body, { status: r.status ?? 200, headers });
}

/** Plays the internet from a stub that answers batches of requests. */
export function siteFrom(replies: SiteReplies) {
  return async (url: string, init: { method: string; headers: Record<string, string>; body?: string }): Promise<Response> => {
    const isRobots = new URL(url).pathname === '/robots.txt';
    const request = { id: 'scrape', url, kind: 'scrape', method: init.method, headers: init.headers, ...(init.body ? { requestBody: init.body } : {}) };
    const out = await replies('auto', JSON.stringify({ requests: [request], options: { includeBody: true } }), undefined, 'scrape');
    let reply: SiteReply | undefined;
    try {
      reply = (JSON.parse(out.bodyText ?? '') as { results?: SiteReply[] }).results?.[0];
    } catch {
      // Not a list of results: the site could not be reached.
    }
    // A stub that answers every address with one page has no robots.txt of its own.
    if (isRobots && !/user-agent/i.test(reply?.body ?? '')) return new Response(ALLOW_ALL, { headers: { 'content-type': 'text/plain' } });
    if (!reply?.status) throw new Error(reply?.problem ?? `no reply from ${url}`);
    return asResponse(url, reply);
  };
}

type NodeOptions = Pick<NodeDeps, 'selfHost' | 'keys'> & {
  env?: object;
  browser?: TestBrowser;
  browserSessionProtocolHarness?: BrowserSessionProtocolHarness;
};
const nodes = new WeakMap<object, AskNode>();

/** One node for each `replies` function, so that its caches last for the whole test. */
export function nodeReading(
  replies: SiteReplies,
  { env = {}, selfHost, keys, browser, browserSessionProtocolHarness }: NodeOptions = {},
): AskNode {
  const known = nodes.get(replies);
  if (known) return known;
  const activeBrowserHarness = browserSessionProtocolHarness ?? browser;
  const sites = { fetchSite: siteFrom(replies), search: async () => ({ status: 503, results: [], failedProviders: 0 }) };
  const ask = connectTestNode(sites);
  const shard = {
    sites, // the connection lasts as long as this object
    relayToNode: async (relay: RelayRequestBody, opts: RelayOptions = {}) => {
      if (opts.needsBrowser && !activeBrowserHarness) return null;
      const reply = opts.needsBrowser
        ? await askBrowserSessionProtocolHarness(activeBrowserHarness!, relay)
        : (JSON.parse(await ask({ relay })) as RelayReplyBody);
      return { siteId: 'test-node', reply };
    },
  };
  const askNode = createAskNode({ env: env as never, selfHost, keys, shardsFor: () => [shard as never], robotsBypassHosts: async () => [] });
  nodes.set(replies, askNode);
  return askNode;
}
