/** The `/.well-known` metadata documents (RFC 9728 and RFC 8414). */
import { oauthJson, type OAuthRequestContext } from './context';
import { askOnce } from './rules';

export function handleMetadata(c: OAuthRequestContext, document: 'resource' | 'server'): Response {
  const { request, cors, deps, origin } = c;
  if (request.method !== 'GET') return oauthJson({ error: 'method_not_allowed' }, 405, cors);
  const documents = askOnce<Record<string, unknown>>('oauth_metadata', { origin, name: deps.serviceName });
  return oauthJson(documents[document], 200, cors);
}
