/** Stored page bodies, paged or searched, and the pictures of search results. */
import { handleArtifactGetRequest, servePhoto } from '../artifact-read';
import { callerRoute } from './caller-route';

export const handleArtifactRead = callerRoute(
  { path: '/v1/artifacts/:id(/search)?', methods: { GET: 'read' }, span: 'edgefetch.artifacts', greedyId: true },
  async ({ id, userId }, { request, url, env }) => {
    const search = url.pathname.toLowerCase().endsWith('/search');
    if (!search && url.searchParams.get('format') === 'image') {
      return servePhoto({ request, sha256: id.toLowerCase(), bucket: env.ARTIFACTS, userId });
    }
    return handleArtifactGetRequest({
      request,
      url,
      blobSha256: id.toLowerCase(),
      bucket: env.ARTIFACTS,
      metaDb: env.META,
      userId,
      search,
    });
  },
);
