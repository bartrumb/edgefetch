/** Web search, and full-text search in a saved collection. */
import { D1FtsSearchIndex, resolveUserCollectionId } from '../search-index';
import { executeSearchCall } from '../web-search';
import { callerRoute, refusal } from './caller-route';

export const handleSearch = callerRoute(
  { path: '/v1/search', methods: { POST: 'read' }, span: 'edgefetch.search' },
  async ({ payload, userId, principal, scopes }, { env, askNode }) => {
    const out = await executeSearchCall({
      payload,
      env,
      source: `search:${principal}`,
      defaultMode: 'rrf',
      userId,
      // crawl:read may search; only crawl:fetch may make the hub fetch caller-chosen sites (as /v1/map requires).
      askNode: scopes.includes('crawl:fetch') ? askNode : undefined,
    });
    // `via` (the upstream search providers used) in the body too, matching the MCP search tool.
    return { ...out, body: { via: out.via, ...out.body } };
  },
);

export const handleCollectionSearch = callerRoute(
  { path: '/v1/collections/:id/search', methods: { GET: 'read', POST: 'read' }, span: 'edgefetch.collection_search', ignoresCookies: true },
  async (call, { url, env }) => {
    if (!env.SEARCH) return refusal(503, 'search_not_configured');
    const asked = { ...Object.fromEntries(url.searchParams), ...call.payload } as Record<string, unknown>;
    const query = [asked.query, asked.q].find((q) => typeof q === 'string') ?? '';
    const limit = Number(asked.limit ?? 10);
    const isPrivate = call.isPrivate || String(asked.visibility ?? '').trim().toLowerCase() === 'private';
    const collection = resolveUserCollectionId(call.id, call.userId, isPrivate ? 'private' : 'public');
    if (!collection.ok) return { ...refusal(collection.status, collection.error, collection.message), isPrivate };
    const hits = await new D1FtsSearchIndex(env.SEARCH).searchCollection({
      collectionId: collection.scopedId,
      query: query as string,
      limit: Number.isFinite(limit) ? limit : 10,
    });
    const collectionId = collection.displayId;
    return { body: { ok: true, collectionId, query, hits: hits.map((hit) => ({ ...hit, collectionId })) }, isPrivate };
  },
);
