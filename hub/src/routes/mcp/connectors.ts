/** MCP tools that reach other MCP servers. */
import type { McpServerDeps } from '../../mcp-call';
import { resolveOperatorUserAgent } from '../../keyed-fetch';
import { executeFederatedMcpQuery, type QueryMcpCallInput } from '../../mcp-federation';
import { discoverMcps } from '../../mcp-registry';
import type { RouteContext } from '../context';

export function discoverMcpsTool(c: RouteContext): NonNullable<McpServerDeps['discoverMcps']> {
  const { safePublicFetch, url, env } = c;

  return async ({ query, remoteOnly, limit }) => {
    const out = await discoverMcps({
      query,
      remoteOnly,
      limit,
      fetchFn: safePublicFetch,
      selfHost: url.hostname,
      ...(env.GLAMA_API_KEY ? { glamaApiKey: env.GLAMA_API_KEY } : {}),
    });
    return { status: out.status, body: out as unknown as Record<string, unknown> };
  };
}

export function queryMcpTool(c: RouteContext): NonNullable<McpServerDeps['executeQueryMcp']> {
  const { vaultStore, federationPolicyOpts, env, apiKeyVaultStore, safePublicFetch, url } = c;

  return ({ args, userId, scopes }) =>
    executeFederatedMcpQuery({
      userId,
      scopes,
      input: args as QueryMcpCallInput,
      vaultStore,
      ...federationPolicyOpts(),
      vaultMasterKey: env.VAULT_MASTER_KEY,
      apiKeyVaultStore,
      fetchFn: safePublicFetch,
      selfHost: url.hostname,
      ...(resolveOperatorUserAgent(env) ? { userAgent: resolveOperatorUserAgent(env) } : {}),
    });
}
