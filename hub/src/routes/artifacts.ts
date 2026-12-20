/** Stored page bodies, paged or searched. */
import { handleArtifactGetRequest } from '../artifact-read';
import { callerRoute } from './caller-route';

export const handleArtifactRead = callerRoute(
  { path: '/v1/artifacts/:id(/search)?', methods: { GET: 'read' }, span: 'edgefetch.artifacts', greedyId: true },
  async ({ id, userId }, { request, url, env }) =>
    handleArtifactGetRequest({
      request,
      url,
      blobSha256: id.toLowerCase(),
      bucket: env.ARTIFACTS,
      metaDb: env.META,
      userId,
      search: url.pathname.toLowerCase().endsWith('/search'),
    }),
);
