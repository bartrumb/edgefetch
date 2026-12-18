/** `company` and `salaries`, shared by the MCP tools and the REST routes. */
import { companyPlacesQuery, searchPlacesWithApiKey } from '../google-places';
import { executeFederatedMcpQuery } from '../mcp-federation';
import { getActiveCallerAuthContext } from '../oauth';
import { executeSalariesCall, type SalariesToolPayload } from '../salaries';
import type { RouteContext } from './context';

/** Slug of Google's official hosted Maps MCP preset (Go `mcpfed.GoogleMapsMCPSlug`). */
const GOOGLE_MAPS_MCP_SLUG = 'google-maps';

export function makeVerticalExecutors(c: RouteContext, sourceLabel: string, callerUserId: string) {
  const { env, askNode, url, vaultStore, federationPolicyOpts, safePublicFetch } = c;

  const activeScopes = getActiveCallerAuthContext()?.scopes ?? [];
  // Google Maps enrichment calls the caller's own connected Maps MCP, so it needs the same `mcp:call` scope.
  const mayCallMcp = activeScopes.length === 0 || activeScopes.includes('mcp:call');
  const viaMapsMcp = mayCallMcp
    ? async (query: string): Promise<string | null> => {
        const listed = await executeFederatedMcpQuery({
          userId: callerUserId,
          input: { action: 'list_tools', server: GOOGLE_MAPS_MCP_SLUG },
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
        });
        if (listed.status !== 200) return null;
        const tools = Array.isArray(listed.body.tools) ? (listed.body.tools as Array<Record<string, unknown>>) : [];
        const tool = tools.find((t) => t.name === 'search_places');
        if (!tool) return null;
        const props = ((tool.inputSchema as { properties?: Record<string, { type?: string }> } | undefined)?.properties ?? {});
        const required = ((tool.inputSchema as { required?: string[] } | undefined)?.required ?? []).filter(
          (k) => props[k]?.type === 'string',
        );
        const argName =
          required[0] ??
          Object.keys(props).find((k) => /query|text/i.test(k) && props[k]?.type === 'string') ??
          'textQuery';
        const out = await executeFederatedMcpQuery({
          userId: callerUserId,
          input: { action: 'call_tool', server: GOOGLE_MAPS_MCP_SLUG, tool: 'search_places', arguments: { [argName]: query } },
          vaultStore,
          ...federationPolicyOpts(),
          vaultMasterKey: env.VAULT_MASTER_KEY,
          fetchFn: safePublicFetch,
          selfHost: url.hostname,
        });
        if (out.status !== 200) return null;
        const res = (out.body.result ?? out.body) as unknown;
        return JSON.stringify(res);
      }
    : undefined;
  // A connected Google Maps MCP wins; otherwise the hub's own GOOGLE_MAPS_API_KEY (admin-managed secret) calls
  // Places API (New) Text Search directly.
  const mapsApiKey = typeof env.GOOGLE_MAPS_API_KEY === 'string' ? env.GOOGLE_MAPS_API_KEY.trim() : '';
  const callMapsPlaces =
    viaMapsMcp || mapsApiKey
      ? async (query: string): Promise<string | null> => {
          const fromMcp = viaMapsMcp ? await viaMapsMcp(query).catch(() => null) : null;
          if (fromMcp) return fromMcp;
          return mapsApiKey ? searchPlacesWithApiKey({ apiKey: mapsApiKey, query, fetchFn: safePublicFetch }) : null;
        }
      : undefined;
  const secContact = typeof env.SEC_CONTACT === 'string' ? env.SEC_CONTACT.trim() : '';
  return {
    company: (args: Record<string, unknown>) =>
      askNode({
        path: '/v1/company',
        payload: args,
        userId: callerUserId,
        source: `${sourceLabel}-company`,
        company: async () => {
          const query = callMapsPlaces && args.includePlaces !== false ? companyPlacesQuery(args) : '';
          return {
            ...(callMapsPlaces ? { places: query ? ((await callMapsPlaces(query).catch(() => null)) ?? '') : '' } : {}),
            ...(secContact ? { secContact } : {}),
          };
        },
      }),
    salaries: (args: Record<string, unknown>) =>
      executeSalariesCall({
        payload: args as SalariesToolPayload,
        env: { ...(env.META ? { META: env.META } : {}) },
        runJobsSearch: ({ query, locations, company }) =>
          askNode({
            path: '/v1/jobs',
            payload: { query, ...(locations ? { locations } : {}), ...(company ? { company } : {}), limit: 50, includeBuiltIn: false },
            userId: callerUserId,
            source: `${sourceLabel}-salaries`,
          }),
      }),
  };
}
