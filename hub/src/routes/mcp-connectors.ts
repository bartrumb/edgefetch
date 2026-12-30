/** Federated MCP servers over REST: the catalog, registry search, shared servers and tool calls. */
import { listSharedServersFor } from '../access-policy';
import { officialVendorDirectory } from '../mcp-catalog';
import { resolveOperatorUserAgent } from '../keyed-fetch';
import { executeFederatedMcpQuery, type QueryMcpCallInput } from '../mcp-federation';
import { discoverMcps } from '../mcp-registry';
import { sanitizeConnectorStructuredValue } from '../mcp-sanitize';
import { callerRoute } from './caller-route';

export const handleMcpCatalog = callerRoute(
  { path: '/v1/mcp/catalog', methods: { GET: 'read' }, span: 'edgefetch.mcp_catalog', mcpToken: true },
  async () => {
    const catalog = officialVendorDirectory();
    return { body: { ok: true, count: catalog.length, catalog } };
  },
);

export const handleMcpRegistry = callerRoute(
  { path: '/v1/mcp/registry', methods: { GET: 'read' }, span: 'edgefetch.mcp_registry', mcpToken: true },
  async (_call, { url, env, safePublicFetch }) => {
    const q = url.searchParams.get('q');
    const query = url.searchParams.get('query');
    const remoteOnly = url.searchParams.get('remoteOnly');
    const limit = url.searchParams.get('limit');
    const out = await discoverMcps({
      ...(q !== null ? { q } : {}),
      ...(query !== null ? { query } : {}),
      ...(remoteOnly !== null ? { remoteOnly } : {}),
      ...(limit !== null ? { limit } : {}),
      fetchFn: safePublicFetch,
      selfHost: url.hostname,
      ...(env.GLAMA_API_KEY ? { glamaApiKey: env.GLAMA_API_KEY } : {}),
    });
    return { status: out.status, body: out };
  },
);

/** Members see only the name, slug and tools of servers shared with them: never URLs, auth summaries, or credentials. */
export const handleMcpShared = callerRoute(
  { path: '/v1/mcp/shared', methods: { GET: 'connector' }, span: 'edgefetch.mcp_shared', mcpToken: true },
  async ({ userId }, { accessPolicyStore, accessPolicyCacheKey, vaultStore }) => {
    const store = accessPolicyStore();
    const shared = store ? await listSharedServersFor(userId, { store, vaultStore, cacheKey: accessPolicyCacheKey }) : [];
    const { value: servers, sanitized, fullySanitized } = sanitizeConnectorStructuredValue(shared);
    return { body: { ok: true, userId, count: shared.length, sanitized, fullySanitized, servers }, isPrivate: true };
  },
);

export const handleMcpQuery = callerRoute(
  { path: '/v1/mcp/query', methods: { POST: 'connector' }, span: 'edgefetch.mcp_query', mcpToken: true, ignoresCookies: true },
  async ({ payload, userId, scopes }, c) => {
    const out = await executeFederatedMcpQuery({
      userId,
      input: payload as QueryMcpCallInput,
      scopes,
      vaultStore: c.vaultStore,
      ...c.federationPolicyOpts(),
      vaultMasterKey: c.env.VAULT_MASTER_KEY,
      apiKeyVaultStore: c.apiKeyVaultStore,
      fetchFn: c.safePublicFetch,
      selfHost: c.url.hostname,
      ...(resolveOperatorUserAgent(c.env) ? { userAgent: resolveOperatorUserAgent(c.env) } : {}),
    });
    return { ...out, isPrivate: true };
  },
);
