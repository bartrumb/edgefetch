/** The `/.well-known` metadata documents. */
import { oauthJson, type OAuthRequestContext } from './context';
import { SUPPORTED_MCP_SCOPES } from './types';

/** RFC 9728 Protected Resource Metadata. */
export function handleProtectedResourceMetadata(c: OAuthRequestContext): Response {
  const { request, cors, deps, origin } = c;

  if (request.method !== 'GET') return oauthJson({ error: 'method_not_allowed' }, 405, cors);
  return oauthJson(
    {
      resource: `${origin}/mcp`,
      authorization_servers: [origin],
      bearer_methods_supported: ['header'],
      scopes_supported: [...SUPPORTED_MCP_SCOPES],
      resource_name: deps.serviceName,
    },
    200,
    cors,
  );
}

/** RFC 8414 Authorization Server Metadata. */
export function handleAuthorizationServerMetadata(c: OAuthRequestContext): Response {
  const { request, cors, origin } = c;

  if (request.method !== 'GET') return oauthJson({ error: 'method_not_allowed' }, 405, cors);
  return oauthJson(
    {
      issuer: origin,
      authorization_endpoint: `${origin}/oauth/authorize`,
      token_endpoint: `${origin}/oauth/token`,
      registration_endpoint: `${origin}/oauth/register`,
      revocation_endpoint: `${origin}/oauth/revoke`,
      response_types_supported: ['code'],
      response_modes_supported: ['query'],
      grant_types_supported: ['authorization_code', 'refresh_token'],
      token_endpoint_auth_methods_supported: ['none'],
      code_challenge_methods_supported: ['S256'],
      authorization_response_iss_parameter_supported: true,
      client_id_metadata_document_supported: true,
      scopes_supported: [...SUPPORTED_MCP_SCOPES],
    },
    200,
    cors,
  );
}
