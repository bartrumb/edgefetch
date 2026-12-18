/** `company` and `salaries`, shared by the MCP tools and the REST routes. */
import { companyPlacesQuery, type CompanyToolPayload, executeCompanyCall, searchPlacesWithApiKey } from '../company';
import { executeJobsCall, type JobsToolPayload, searchForNode } from '../jobs';
import { executeFederatedMcpQuery } from '../mcp-federation';
import { getActiveCallerAuthContext } from '../oauth';
import { executeSalariesCall, type SalariesToolPayload } from '../salaries';
import { executeScrapeCall, type ScrapeRequestPayload } from '../scrape';
import type { OptionalStorageBindings } from '../storage';
import { executeSearchCall, type SearchRequestPayload } from '../web-search';
import type { RouteContext } from './context';

/** Slug of Google's official hosted Maps MCP preset (Go `mcpfed.GoogleMapsMCPSlug`). */
const GOOGLE_MAPS_MCP_SLUG = 'google-maps';

export function makeVerticalExecutors(c: RouteContext, sourceLabel: string, callerUserId: string, callerTier: string) {
  const { env, executeHubFetch, url, vaultStore, federationPolicyOpts, safePublicFetch } = c;

  const runJobs = (jobsArgs: Record<string, unknown>) =>
    executeJobsCall({
      payload: jobsArgs as JobsToolPayload,
      env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      userId: callerUserId,
      authTier: callerTier,
      askNode: executeHubFetch.askNode,
      selfHost: url.hostname,
      executeSearch: async (sArgs) => {
        const sOut = await executeSearchCall({
          payload: sArgs as SearchRequestPayload,
          env,
          executeHubFetch,
          source: `${sourceLabel}-jobs-search`,
          userId: callerUserId,
        });
        return { status: sOut.status, body: sOut.body };
      },
      executeScrape: async (scArgs) => {
        const scOut = await executeScrapeCall({
          payload: scArgs as ScrapeRequestPayload,
          env,
          executeHubFetch,
          selfHost: url.hostname,
          source: `${sourceLabel}-jobs-scrape`,
          userId: callerUserId,
        });
        return { status: scOut.status, body: scOut.body };
      },
    });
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
    company: async (args: Record<string, unknown>) => {
      const onNode = await executeHubFetch.askNode?.({
        path: '/v1/company',
        payload: args,
        userId: callerUserId,
        selfHost: url.hostname,
        env,
        ...searchForNode(env as unknown as Record<string, unknown>),
        company: async () => {
          const query = callMapsPlaces && args.includePlaces !== false ? companyPlacesQuery(args) : '';
          return {
            ...(callMapsPlaces ? { places: query ? ((await callMapsPlaces(query).catch(() => null)) ?? '') : '' } : {}),
            ...(secContact ? { secContact } : {}),
          };
        },
      });
      if (onNode) return onNode;
      return executeCompanyCall({
        payload: args as CompanyToolPayload,
        deps: {
          scrapePage: async (pageUrl) => {
            const scOut = await executeScrapeCall({
              payload: { url: pageUrl, formats: ['markdown', 'rawHtml'], renderMode: 'auto' } as ScrapeRequestPayload,
              env,
              executeHubFetch,
              selfHost: url.hostname,
              source: `${sourceLabel}-company-page`,
              userId: callerUserId,
            });
            return { status: scOut.status, body: scOut.body };
          },
          fetchFn: safePublicFetch,
          ...(secContact ? { secContact } : {}),
          runJobs: async ({ company, domains, limit }) =>
            runJobs({ company, ...(domains ? { domains } : {}), limit, includeBuiltIn: false }),
          ...(callMapsPlaces ? { callMapsPlaces } : {}),
        },
      });
    },
    salaries: (args: Record<string, unknown>) =>
      executeSalariesCall({
        payload: args as SalariesToolPayload,
        env: { ...(env.META ? { META: env.META } : {}) },
        runJobsSearch: async ({ query, locations, company }) =>
          runJobs({ query, ...(locations ? { locations } : {}), ...(company ? { company } : {}), limit: 50, includeBuiltIn: false }),
      }),
  };
}
