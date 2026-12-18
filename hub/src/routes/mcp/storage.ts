/** MCP tools that read what the hub stored; offered only with the matching binding. */
import type { McpServerDeps } from '../../mcp-call';
import { D1FtsSearchIndex, resolveUserCollectionId } from '../../search-index';
import { readArtifactPage, searchArtifact } from '../../artifact-read';
import { sanitizeStorageUserId } from '../../storage';
import type { RouteContext } from '../context';

export function searchCollectionTool(c: RouteContext): NonNullable<McpServerDeps['searchCollection']> {
  const { env } = c;

  return async ({ collectionId, query, limit, userId, visibility }) => {
    const effectiveUser = userId ?? 'owner';
    const effectiveVis =
      visibility === 'private' || sanitizeStorageUserId(effectiveUser) !== 'owner' ? 'private' : 'public';
    const resolved = resolveUserCollectionId(collectionId, effectiveUser, effectiveVis);
    if (!resolved.ok) {
      return { ok: false as const, status: resolved.status, error: resolved.error };
    }
    const idx = new D1FtsSearchIndex(env.SEARCH!);
    const hits = await idx.searchCollection({ collectionId: resolved.scopedId, query, limit });
    return {
      ok: true as const,
      hits: hits.map((h) => ({ ...h, collectionId: resolved.displayId })) as unknown as Array<Record<string, unknown>>,
    };
  };
}

export function readArtifactTool(c: RouteContext): NonNullable<McpServerDeps['readArtifact']> {
  const { env } = c;

  return async ({ blobSha256, retention, format, offset, limit, userId, visibility }) => {
    const res = await readArtifactPage({
      bucket: env.ARTIFACTS!,
      ...(env.META ? { metaDb: env.META } : {}),
      blobSha256,
      ...(retention ? { retention } : {}),
      ...(format ? { format } : {}),
      ...(userId ? { userId } : {}),
      ...(visibility ? { visibility } : {}),
      offset,
      limit,
    });
    return res.ok
      ? { ok: true as const, page: res.page as unknown as Record<string, unknown> }
      : {
          ok: false as const,
          status: res.status,
          via: 'hub' as const,
          error: res.error,
          ...(res.message ? { message: res.message } : {}),
        };
  };
}

export function searchArtifactTool(c: RouteContext): NonNullable<McpServerDeps['searchArtifact']> {
  const { env } = c;

  return (params) =>
    searchArtifact({ bucket: env.ARTIFACTS!, ...(env.META ? { metaDb: env.META } : {}), ...params });
}
