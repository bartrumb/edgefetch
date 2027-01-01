/** `/v1/ingest-tab`: the page open in a browser, sent in by the clipper. */
import { sha256Hex } from '../bytes';
import { takeIngestTabRateSlot } from '../caller-limits';
import { setActiveSpanAttribute } from '../otel';
import { D1FtsSearchIndex, splitPassages } from '../search-index';
import { renderStoredPage } from '../stored-pages';
import { SCRAPE_PIPELINE_VERSION } from '../storage';
import { callCoreWasm } from '../wasm-bridge';
import { callerRoute, refusal } from './caller-route';
import type { RouteContext } from './context';

function parseAllowedExtensionIds(raw?: string): Set<string> {
  const out = new Set<string>();
  for (const part of (raw ?? '').split(/[\s,]+/)) {
    const id = part.trim().toLowerCase();
    if (id) out.add(id);
  }
  return out;
}

function isAllowedIngestOrigin(origin: string, allowedExtensionIds?: string): boolean {
  let u: URL;
  try {
    u = new URL(origin);
  } catch {
    return false;
  }
  if (u.username || u.password || u.search || u.hash || (u.pathname && u.pathname !== '/')) return false;
  // Reject explicit trailing path like "chrome-extension://id/" or "http://127.0.0.1:8787/"
  if (origin.includes('?') || origin.includes('#') || origin.slice(`${u.protocol}//${u.host}`.length) !== '') return false;
  if (u.protocol === 'chrome-extension:' || u.protocol === 'moz-extension:') {
    if (!u.hostname || u.port) return false;
    const allowed = parseAllowedExtensionIds(allowedExtensionIds);
    return allowed.size === 0 || allowed.has(u.hostname.toLowerCase());
  }
  if (u.protocol === 'http:' || u.protocol === 'https:') {
    const host = u.hostname.toLowerCase();
    return host === '127.0.0.1' || host === 'localhost' || host === '::1' || host === '[::1]';
  }
  return false;
}

function ingestTabCors(request: Request, allowedExtensionIds?: string): Record<string, string> {
  const headers: Record<string, string> = {
    'access-control-allow-methods': 'POST, OPTIONS',
    'access-control-allow-headers': 'Authorization, Content-Type, X-API-Key, Traceparent, X-EdgeFetch-Clipper',
  };
  const origin = (request.headers.get('origin') ?? '').trim();
  if (!origin) {
    headers['access-control-allow-origin'] = '*';
    return headers;
  }
  headers.vary = 'Origin';
  if (isAllowedIngestOrigin(origin, allowedExtensionIds)) {
    headers['access-control-allow-origin'] = origin;
  }
  return headers;
}

interface TabRefusal {
  status: number;
  error: string;
  message: string;
}

interface TabPlan {
  ok: boolean;
  refusal?: TabRefusal;
  url: string;
  visibility: string;
  collection: { key: string; name: string };
  contentType: string;
  title: string;
  wholePage: boolean;
  pageIdInput: string;
}

interface TabFinished {
  ok: boolean;
  refusal?: TabRefusal;
  title: string;
  r2Key: string;
  documentId: string;
  pageId: string;
  body: Record<string, unknown>;
}

const ingest = callerRoute(
  { path: '/v1/ingest-tab', methods: { POST: 'fetch' }, span: 'edgefetch.ingest_tab', maxBodyBytes: 4 * 1024 * 1024, ignoresCookies: true },
  async ({ payload, userId, isPrivate }, { env }) => {
    const clipped = typeof payload.markdown === 'string' ? payload.markdown.trim() : '';
    const html = typeof payload.html === 'string' ? payload.html.trim() : '';
    const capStr = (v: unknown, max: number) => (typeof v === 'string' ? v.slice(0, max) : '');
    const plan = callCoreWasm<TabPlan>('ingest_tab_plan', {
      url: capStr(payload.url, 65_536),
      collectionId: capStr(payload.collectionId, 16_384),
      title: capStr(payload.title, 16_384),
      hasMarkdown: clipped.length > 0,
      onlyMainContent: typeof payload.onlyMainContent === 'boolean' ? payload.onlyMainContent : undefined,
      userId,
      isPrivate,
    });
    if (!plan.ok && plan.refusal) return refusal(plan.refusal.status, plan.refusal.error, plan.refusal.message);
    setActiveSpanAttribute('url.full', plan.url);
    setActiveSpanAttribute('edgefetch.collection_id', plan.collection.name);

    if (!takeIngestTabRateSlot(userId)) {
      return refusal(429, 'user_quota_exceeded', 'Too many tab ingests this minute; please retry shortly.');
    }
    const page = renderStoredPage(clipped || html, {
      contentType: plan.contentType,
      url: plan.url,
      title: plan.title,
      wholePage: plan.wholePage,
    });
    const markdown = page?.markdown ?? '';
    const searchIndex = env.SEARCH ? new D1FtsSearchIndex(env.SEARCH) : null;
    if (searchIndex && markdown) {
      const { passages } = splitPassages(markdown, page?.title ?? '');
      const addBytes = passages.reduce((sum, ch) => sum + ch.text.length, 0);
      if (!(await searchIndex.checkMemberQuota(plan.collection.key, passages.length, addBytes))) {
        return refusal(429, 'user_quota_exceeded', 'Member search storage quota reached.');
      }
    }
    const contentSha256 = markdown ? await sha256Hex(markdown) : '';
    const pageIdSha256 = markdown ? await sha256Hex(plan.pageIdInput) : '';
    const finished = callCoreWasm<TabFinished>('ingest_tab_finish', {
      url: plan.url,
      pageTitle: page?.title ?? '',
      description: page?.description ?? '',
      hasMarkdown: Boolean(markdown),
      contentSha256,
      pageIdSha256,
      collectionId: plan.collection.name,
      visibility: plan.visibility,
      userId,
      isPrivate,
      pipelineVersion: SCRAPE_PIPELINE_VERSION,
    });
    if (!finished.ok && finished.refusal) return refusal(finished.refusal.status, finished.refusal.error, finished.refusal.message);

    if (env.ARTIFACTS) {
      try {
        await env.ARTIFACTS.put(finished.r2Key, markdown, { httpMetadata: { contentType: 'text/markdown; charset=utf-8' } });
      } catch (err) {
        console.warn(JSON.stringify({ msg: 'edgefetch.ingest_tab_r2_failed', error: err instanceof Error ? err.message : String(err) }));
        return refusal(503, 'storage_unavailable', 'Failed to persist clipped tab content to artifact storage.');
      }
    }

    let indexedChunks = 0;
    const warnings: string[] = [];
    if (searchIndex) {
      const indexed = await searchIndex.replacePageChunks({
        collectionId: plan.collection.key,
        documentId: finished.documentId,
        pageId: finished.pageId,
        url: plan.url,
        title: finished.title,
        markdown,
        fetchedAt: Date.now(),
      });
      if (indexed.status === 'indexed') {
        indexedChunks = indexed.chunkCount;
        if (indexed.capacityWarning) {
          warnings.push('search_capacity_warning: collection search index is approaching capacity.');
        }
      } else if (indexed.status === 'capacity_reached') {
        console.warn(
          JSON.stringify({ msg: 'edgefetch.ingest_tab_capacity_reached', collectionId: plan.collection.key, error: indexed.error }),
        );
        warnings.push('search_capacity_reached: collection search index is full and this page was not indexed.');
      }
    }
    setActiveSpanAttribute('edgefetch.ingest_tab.indexed_chunks', indexedChunks);
    return { body: { ...finished.body, indexedChunks, ...(warnings.length > 0 ? { warnings } : {}), markdown } };
  },
);

export async function handleIngestTab(c: RouteContext): Promise<Response | null> {
  if (c.request.method === 'OPTIONS' && c.url.pathname === '/v1/ingest-tab') {
    const cors = ingestTabCors(c.request, c.env.EDGEFETCH_CLIPPER_EXTENSION_IDS);
    return new Response(null, { status: 204, headers: { ...cors, 'cache-control': 'no-store' } });
  }
  const res = await ingest(c);
  if (!res) return null;
  const cors = ingestTabCors(c.request, c.env.EDGEFETCH_CLIPPER_EXTENSION_IDS);
  const headers = new Headers(res.headers);
  for (const [k, v] of Object.entries(cors)) headers.set(k, v);
  return new Response(res.body, { status: res.status, statusText: res.statusText, headers });
}
