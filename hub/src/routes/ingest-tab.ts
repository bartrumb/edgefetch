/** `/v1/ingest-tab`: the page open in a browser, sent in by the clipper. */
import { sha256Hex } from '../bytes';
import { setActiveSpanAttribute } from '../otel';
import { D1FtsSearchIndex, resolveUserCollectionId } from '../search-index';
import { renderStoredPage } from '../stored-pages';
import { r2DerivedKey, r2PrivateDerivedKey, sanitizeStorageUserId, SCRAPE_PIPELINE_VERSION } from '../storage';
import { callerRoute, refusal } from './caller-route';
import type { RouteContext } from './context';

const CORS = {
  'access-control-allow-origin': '*',
  'access-control-allow-methods': 'POST, OPTIONS',
  'access-control-allow-headers': 'Authorization, Content-Type',
};

const text = (value: unknown) => (typeof value === 'string' ? value.trim() : '');

/** The address of the page without its fragment, or null when it is not a web page. */
function pageUrl(value: unknown): string | null {
  const url = URL.parse(text(value));
  if (!url || !['http:', 'https:'].includes(url.protocol)) return null;
  url.hash = '';
  return url.toString();
}

const ingest = callerRoute(
  { path: '/v1/ingest-tab', methods: { POST: 'fetch' }, span: 'edgefetch.ingest_tab', maxBodyBytes: 4 * 1024 * 1024, ignoresCookies: true, cors: CORS },
  async ({ payload, userId, isPrivate }, { env }) => {
    const url = pageUrl(payload.url);
    if (!url) return refusal(400, 'invalid_url', 'Valid http(s) tab url required');
    const visibility = isPrivate ? 'private' : 'public';
    const collection = resolveUserCollectionId(text(payload.collectionId) || 'browser-clips', userId, visibility);
    if (!collection.ok) return refusal(collection.status, collection.error, collection.message);
    setActiveSpanAttribute('url.full', url);
    setActiveSpanAttribute('edgefetch.collection_id', collection.displayId);

    const clipped = text(payload.markdown);
    const page = renderStoredPage(clipped || text(payload.html), {
      contentType: clipped ? 'text/markdown' : 'text/html',
      url,
      title: text(payload.title),
      wholePage: payload.onlyMainContent === false,
    });
    if (!page?.markdown) return refusal(400, 'empty_content', 'Clipped tab produced empty Markdown');
    const { markdown, description } = page;
    const title = page.title || url;
    const contentSha256 = await sha256Hex(markdown);

    const key = isPrivate
      ? r2PrivateDerivedKey(userId, SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256)
      : r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256);
    await env.ARTIFACTS?.put(key, markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } }).catch(() => undefined);

    let indexedChunks = 0;
    if (env.SEARCH) {
      const indexed = await new D1FtsSearchIndex(env.SEARCH).replacePageChunks({
        collectionId: collection.scopedId,
        documentId: `clip:${contentSha256.slice(0, 32)}`,
        pageId: (await sha256Hex(isPrivate ? `${sanitizeStorageUserId(userId)}:${url}` : url)).slice(0, 32),
        url,
        title,
        markdown,
        fetchedAt: Date.now(),
      });
      if (indexed.status === 'indexed') indexedChunks = indexed.chunkCount;
    }
    setActiveSpanAttribute('edgefetch.ingest_tab.indexed_chunks', indexedChunks);
    return {
      body: {
        ...{ ok: true, url, title, ...(description ? { description } : {}), collectionId: collection.displayId, visibility },
        ...{ indexedChunks, contentSha256, pipelineVersion: SCRAPE_PIPELINE_VERSION, markdown },
      },
    };
  },
);

export async function handleIngestTab(c: RouteContext): Promise<Response | null> {
  if (c.request.method === 'OPTIONS' && c.url.pathname === '/v1/ingest-tab') {
    return new Response(null, { status: 204, headers: { ...CORS, 'cache-control': 'no-store' } });
  }
  return ingest(c);
}
