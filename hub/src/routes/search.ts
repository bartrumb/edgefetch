/** Web search, and full-text search in a saved collection. */
import { D1FtsSearchIndex } from '../search-index';
import { callCoreWasm } from '../wasm-bridge';
import { executeSearchCall } from '../web-search';
import { callerRoute, refusal } from './caller-route';

interface CollectionSearchReadResult {
  ok: boolean;
  plan: {
    collection: { key: string; name: string };
    query: string;
    limit: number;
    isPrivate: boolean;
  };
  refusal?: { status: number; error: string; message: string } | null;
}

export const handleSearch = callerRoute(
  { path: '/v1/search', methods: { POST: 'read' }, span: 'edgefetch.search' },
  async ({ payload, userId, principal, scopes }, { env, url, askNode, dispatchAcrossShards }) => {
    const out = await executeSearchCall({
      payload,
      env,
      source: `search:${principal}`,
      directSurface: true,
      callerScopes: scopes,
      userId,
      askNode,
      selfHost: url.hostname,
      ...(env.AGENT_HUB ? { dispatchFetch: (raw, trace, policy) => dispatchAcrossShards(raw, trace, undefined, policy) } : {}),
    });
    // `via` (the upstream search providers used) in the body too, matching the MCP search tool.
    return { ...out, body: { via: out.via, ...out.body } };
  },
);

export const handleCollectionSearch = callerRoute(
  { path: '/v1/collections/:id/search', methods: { GET: 'read', POST: 'read' }, span: 'edgefetch.collection_search', ignoresCookies: true },
  async (call, { url, env }) => {
    if (!env.SEARCH) return refusal(503, 'search_not_configured');
    const queryParams: Record<string, string> = {};
    for (const key of ['q', 'query', 'limit', 'visibility']) {
      const value = url.searchParams.get(key);
      if (value !== null) queryParams[key] = value;
    }
    const read = callCoreWasm<CollectionSearchReadResult>('collection_search_read', {
      id: call.id,
      userId: call.userId,
      method: call.method,
      callPrivate: call.isPrivate,
      queryParams,
      payload: call.payload,
    });
    if (!read.ok && read.refusal) {
      return { ...refusal(read.refusal.status, read.refusal.error, read.refusal.message), isPrivate: read.plan.isPrivate };
    }
    const {
      collection: { key: scopedId, name: collectionId },
      query,
      limit,
      isPrivate,
    } = read.plan;
    const hits = await new D1FtsSearchIndex(env.SEARCH).searchCollection({ collectionId: scopedId, query, limit });
    return { body: { ok: true, collectionId, query, hits: hits.map((hit) => ({ ...hit, collectionId })) }, isPrivate };
  },
);
