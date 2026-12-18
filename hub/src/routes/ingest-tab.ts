/** `/v1/ingest-tab`: the page open in a browser, sent in by the clipper. */
import { sha256Hex } from '../bytes';
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { sanitizeUrlForSpan, setActiveSpanAttribute } from '../otel';
import { readBodyTextCapped } from '../safe-input';
import { D1FtsSearchIndex, resolveUserCollectionId } from '../search-index';
import { renderStoredPage } from '../stored-pages';
import {
  isPrivateRequestPayload,
  normalizeVisibility,
  r2DerivedKey,
  r2PrivateDerivedKey,
  sanitizeStorageUserId,
  SCRAPE_PIPELINE_VERSION,
} from '../storage';
import type { RouteContext } from './context';

export async function handleIngestTab(c: RouteContext): Promise<Response | null> {
  const { url, request, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (url.pathname === '/v1/ingest-tab' && (request.method === 'OPTIONS' || request.method === 'POST')) {
    const corsHeaders: Record<string, string> = {
      'access-control-allow-origin': '*',
      'access-control-allow-methods': 'POST, OPTIONS',
      'access-control-allow-headers': 'Authorization, Content-Type',
      'cache-control': 'no-store',
    };
    if (request.method === 'OPTIONS') {
      return new Response(null, { status: 204, headers: corsHeaders });
    }
    return withRouteSpan('edgefetch.ingest_tab', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth, corsHeaders);
      const callerUserId = resolveCallerUserId(auth as { userId?: string; principal?: string });
      const isCallerPrivate = sanitizeStorageUserId(callerUserId) !== 'owner';
      const privCorsHeaders = {
        ...corsHeaders,
        'cache-control': isCallerPrivate ? 'private, no-store' : 'no-store',
      };
      if (!auth.scopes.includes('crawl:fetch')) {
        return Response.json(
          { error: 'insufficient_scope', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: privCorsHeaders },
        );
      }
      const cappedClip = await readBodyTextCapped(request, 4 * 1024 * 1024);
      if (!cappedClip.ok) {
        return Response.json(
          {
            error: cappedClip.error === 'too_large' ? 'payload_too_large' : 'bad_json',
            ...(isCallerPrivate ? { visibility: 'private' as const } : {}),
            ...(cappedClip.error === 'too_large' ? { message: 'Tab clip exceeds 4 MiB limit' } : {}),
          },
          { status: cappedClip.error === 'too_large' ? 413 : 400, headers: privCorsHeaders },
        );
      }
      let clipPayload: {
        url?: string;
        title?: string;
        html?: string;
        markdown?: string;
        collectionId?: string;
        onlyMainContent?: boolean;
        visibility?: unknown;
      };
      try {
        const parsed = JSON.parse(cappedClip.text);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          return Response.json(
            { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
            { status: 400, headers: privCorsHeaders },
          );
        }
        clipPayload = parsed as typeof clipPayload;
      } catch {
        return Response.json(
          { error: 'bad_json', ...(isCallerPrivate ? { visibility: 'private' as const } : {}) },
          { status: 400, headers: privCorsHeaders },
        );
      }
      const isPrivateClipReq = isPrivateRequestPayload(clipPayload, callerUserId);
      const clipRespHeaders = {
        ...corsHeaders,
        'cache-control': isPrivateClipReq ? 'private, no-store' : 'no-store',
      };
      const tabUrl = typeof clipPayload.url === 'string' ? clipPayload.url.trim() : '';
      let parsedTabUrl: URL;
      try {
        parsedTabUrl = new URL(tabUrl);
        if (parsedTabUrl.protocol !== 'https:' && parsedTabUrl.protocol !== 'http:') {
          throw new Error('scheme');
        }
      } catch {
        return Response.json(
          {
            error: 'invalid_url',
            message: 'Valid http(s) tab url required',
            ...(isPrivateClipReq ? { visibility: 'private' as const } : {}),
          },
          { status: 400, headers: clipRespHeaders },
        );
      }
      parsedTabUrl.hash = '';
      const cleanUrl = parsedTabUrl.toString();
      const clipVisibility =
        clipPayload.visibility === 'private' || isCallerPrivate
          ? 'private'
          : normalizeVisibility(clipPayload.visibility);
      const rawCollectionId =
        typeof clipPayload.collectionId === 'string' && clipPayload.collectionId.trim()
          ? clipPayload.collectionId.trim()
          : 'browser-clips';
      const resolvedClipCollection = resolveUserCollectionId(rawCollectionId, auth.userId, clipVisibility);
      if (!resolvedClipCollection.ok) {
        return Response.json(
          {
            error: resolvedClipCollection.error,
            message: resolvedClipCollection.message,
            ...(clipVisibility === 'private' ? { visibility: 'private' as const } : {}),
          },
          { status: resolvedClipCollection.status, headers: clipRespHeaders },
        );
      }
      const collectionId = resolvedClipCollection.displayId;
      setActiveSpanAttribute('url.full', sanitizeUrlForSpan(cleanUrl));
      setActiveSpanAttribute('edgefetch.collection_id', collectionId);

      const clippedMarkdown = typeof clipPayload.markdown === 'string' ? clipPayload.markdown.trim() : '';
      const page = renderStoredPage(clippedMarkdown || (typeof clipPayload.html === 'string' ? clipPayload.html : ''), {
        contentType: clippedMarkdown ? 'text/markdown' : 'text/html',
        url: cleanUrl,
        title: typeof clipPayload.title === 'string' ? clipPayload.title.trim() : '',
        wholePage: clipPayload.onlyMainContent === false,
      });
      const { markdown = '', title = '', description } = page ?? {};
      if (!markdown) {
        return Response.json(
          {
            error: 'empty_content',
            message: 'Clipped tab produced empty Markdown',
            ...(clipVisibility === 'private' ? { visibility: 'private' as const } : {}),
          },
          { status: 400, headers: clipRespHeaders },
        );
      }

      const contentSha256 = await sha256Hex(markdown);
      const pageIdSeed =
        clipVisibility === 'private' ? `${sanitizeStorageUserId(auth.userId)}:${cleanUrl}` : cleanUrl;
      const pageId = (await sha256Hex(pageIdSeed)).slice(0, 32);
      const documentId = `clip:${contentSha256.slice(0, 32)}`;
      const nowMs = Date.now();

      if (env.ARTIFACTS) {
        const mdKey =
          clipVisibility === 'private'
            ? r2PrivateDerivedKey(auth.userId, SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256)
            : r2DerivedKey(SCRAPE_PIPELINE_VERSION, 'markdown', contentSha256);
        await env.ARTIFACTS.put(mdKey, markdown, {
          httpMetadata: { contentType: 'text/markdown; charset=utf-8' },
        }).catch(() => undefined);
      }

      let indexedChunks = 0;
      if (env.SEARCH) {
        const idx = new D1FtsSearchIndex(env.SEARCH);
        const rep = await idx.replacePageChunks({
          collectionId: resolvedClipCollection.scopedId,
          documentId,
          pageId,
          url: cleanUrl,
          title: title || cleanUrl,
          markdown,
          fetchedAt: nowMs,
        });
        if (rep.status === 'indexed') indexedChunks = rep.chunkCount;
      }
      setActiveSpanAttribute('edgefetch.ingest_tab.indexed_chunks', indexedChunks);

      return Response.json(
        {
          ok: true,
          url: cleanUrl,
          title: title || cleanUrl,
          ...(description ? { description } : {}),
          collectionId,
          visibility: clipVisibility,
          indexedChunks,
          contentSha256,
          pipelineVersion: SCRAPE_PIPELINE_VERSION,
          markdown,
        },
        { status: 200, headers: clipRespHeaders },
      );
    });
  }

  return null;
}
