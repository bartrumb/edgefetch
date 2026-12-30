/** `/mcp`: authentication and the protocol are in `../../mcp`; this hands it the tools. */
import { findRelevantAdapters } from '../../agent-runner';
import { handleMcpRequest, isMcpRootRequest } from '../../mcp';
import { getActiveCallerAuthContext } from '../../oauth';
import { parseRedirectAllowlist } from '../../oauth/rules';
import { HUB_VERSION } from '../../update-check';
import { callCoreWasm } from '../../wasm-bridge';
import type { RouteContext } from '../context';
import { agentTool } from './agent';
import { discoverMcpsTool, queryMcpTool } from './connectors';
import { crawlTool } from './crawl';
import { catalogTool, companyTool, jobsTool, salariesTool, searchTool } from './lookups';
import { extractTool, fetchTool, interactTool, mapTool, scrapeTool } from './pages';
import { readArtifactTool, searchArtifactTool, searchCollectionTool } from './storage';

export async function handleMcp(c: RouteContext): Promise<Response | null> {
  const {
    url, request, accessPolicyStore, accessPolicyCacheKey, env, oauthStore, activity, trackedCtx,
    resolveEffectiveBypassAllowlist, getMergedPortalState,
  } = c;

  if (url.pathname === '/mcp' || url.pathname === '/mcp/' || isMcpRootRequest(request, url)) {
    return await handleMcpRequest(request, url, {
      ...(() => {
        const store = accessPolicyStore();
        return store ? { accessPolicy: store, accessPolicyCacheKey } : {};
      })(),
      serverName: 'edgefetch-hub',
      serverVersion: HUB_VERSION,
      ownerSecret: env.CALLER_TOKEN,
      ...(env.MCP_TOKEN ? { mcpToken: env.MCP_TOKEN } : {}),
      oauthStore,
      activity,
      selfHost: url.hostname,
      allowedOrigins: parseRedirectAllowlist(env.OAUTH_REDIRECT_ALLOWLIST),
      ...(trackedCtx?.waitUntil ? { scheduleBackground: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } : {}),
      getRobotsBypassAllowlist: resolveEffectiveBypassAllowlist,
      listFleet: async () => {
        const state = await getMergedPortalState(Date.now());
        return callCoreWasm<{
          connected: number;
          trackerListVersion?: string | null;
          agents: typeof state.agents;
          affinities: typeof state.affinities;
        }>('fleet_mcp_view', {
          role: getActiveCallerAuthContext()?.role ?? '',
          connected: state.connected,
          trackerListVersion: state.trackerListVersion,
          agents: state.agents,
          affinities: state.affinities,
        });
      },
      executeFetch: fetchTool(c),
      executeScrape: scrapeTool(c),
      executeExtract: extractTool(c),
      executeInteract: interactTool(c),
      executeMap: mapTool(c),
      executeCrawl: crawlTool(c),
      executeSearch: searchTool(c),
      executeJobs: jobsTool(c),
      findExtractors: ({ query, category, limit }) => {
        return findRelevantAdapters({ query, category, limit }) as unknown as Array<Record<string, unknown>>;
      },
      executeCompany: companyTool(c),
      executeSalaries: salariesTool(c),
      executeCatalog: catalogTool(c),
      executeAgent: agentTool(c),
      discoverMcps: discoverMcpsTool(c),
      executeQueryMcp: queryMcpTool(c),
      ...(env.SEARCH ? { searchCollection: searchCollectionTool(c) } : {}),
      ...(env.ARTIFACTS ? { readArtifact: readArtifactTool(c), searchArtifact: searchArtifactTool(c) } : {}),
    });
  }

  return null;
}
