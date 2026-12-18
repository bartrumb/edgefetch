/** Stored page bodies, paged or searched. */
import { resolveCallerUserId } from '../mcp-vault';
import { mcpAuthFailureResponse } from '../oauth';
import { handleArtifactGetRequest } from '../artifact-read';
import { sanitizeStorageUserId } from '../storage';
import type { RouteContext } from './context';

export async function handleArtifactRead(c: RouteContext): Promise<Response | null> {
  const { request, url, withRouteSpan, authorizeMcpRequest, env, oauthStore } = c;

  if (request.method === 'GET' && url.pathname.startsWith('/v1/artifacts/')) {
    return withRouteSpan('edgefetch.artifacts', {}, async () => {
      const auth = await authorizeMcpRequest({
        request,
        origin: url.origin,
        ownerSecret: env.CALLER_TOKEN,
        store: oauthStore,
      });
      if (!auth.ok) return mcpAuthFailureResponse(auth);
      if (!auth.scopes.includes('crawl:read') && !auth.scopes.includes('crawl:fetch')) {
        const isPriv403 = sanitizeStorageUserId(resolveCallerUserId(auth as { userId?: string; principal?: string })) !== 'owner';
        return Response.json(
          { error: 'insufficient_scope', ...(isPriv403 ? { visibility: 'private' as const } : {}) },
          { status: 403, headers: { 'cache-control': isPriv403 ? 'private, no-store' : 'no-store' } },
        );
      }
      const artifactPath = url.pathname.slice('/v1/artifacts/'.length).trim().toLowerCase().replace(/^(md|set)%3a/, '$1:');
      const search = artifactPath.endsWith('/search');
      const blobSha256 = search ? artifactPath.slice(0, -'/search'.length) : artifactPath;
      return await handleArtifactGetRequest({
        request,
        url,
        blobSha256,
        bucket: env.ARTIFACTS,
        metaDb: env.META,
        userId: auth.userId,
        search,
      });
    });
  }

  return null;
}
