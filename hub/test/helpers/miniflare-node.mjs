/** Connects a test node to a Worker that runs in Miniflare. */
import { Response as MfResponse } from 'miniflare';
import { connectTestNode } from './test-node.mjs';

/**
 * Wraps a Miniflare `outboundService`. `site` keeps answering what the Worker itself requests, and now also what the node
 * requests. The Worker reaches the node at https://test-node.invalid/ (test/helpers/workerd-node.ts).
 */
export function withTestNode(site, { userAgent, waits } = {}) {
  const askTestNode = connectTestNode({
    userAgent,
    waits,
    fetchSite: (url, init) => site(new Request(url, init)),
    search: () => ({ status: 503, results: [], failedProviders: 0 }),
  });
  return async (req) =>
    new URL(req.url).hostname === 'test-node.invalid'
      ? new MfResponse(await askTestNode(await req.json()), { headers: { 'content-type': 'application/json' } })
      : site(req);
}
