/** MCP tools that look something up: search, jobs, company, salaries and catalog. */
import { inPlaces, SCRAPE_LIMIT, takePlaces } from '../../caller-limits';
import { executeCatalogCall } from '../../catalog';
import type { McpServerDeps } from '../../mcp-call';
import { resolveCallerUserId } from '../../mcp-vault';
import { getActiveCallerAuthContext } from '../../oauth';
import type { OptionalStorageBindings } from '../../storage';
import { executeSearchCall, type SearchRequestPayload } from '../../web-search';
import type { RouteContext } from '../context';
import { makeVerticalExecutors } from '../vertical-executors';

export function searchTool(c: RouteContext): NonNullable<McpServerDeps['executeSearch']> {
  const { env, askNode } = c;

  return async ({ args, principal, userId, scopes }) => {
    const out = await executeSearchCall({
      payload: args as SearchRequestPayload,
      env,
      source: `mcp-search:${principal ?? 'client'}`,
      defaultMode: 'rrf',
      userId,
      // search is a crawl:read tool, but its site crawl and raw-content extraction fetch caller-chosen sites,
      // which every other route requires crawl:fetch for. Unknown scopes = no live fetch.
      askNode: Array.isArray(scopes) && scopes.includes('crawl:fetch') ? askNode : undefined,
    });
    return { status: out.status, body: { via: out.via, ...out.body } };
  };
}

export function jobsTool(c: RouteContext): NonNullable<McpServerDeps['executeJobs']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    return inPlaces(takePlaces(SCRAPE_LIMIT, effectiveUserId), SCRAPE_LIMIT.message, () =>
      askNode({ path: '/v1/jobs', payload: args, userId: effectiveUserId, source: `mcp-jobs:${principal ?? 'client'}` }),
    );
  };
}

export function companyTool(c: RouteContext): NonNullable<McpServerDeps['executeCompany']> {
  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    return makeVerticalExecutors(c, `mcp:${principal ?? 'client'}`, effectiveUserId).company(args);
  };
}

export function salariesTool(c: RouteContext): NonNullable<McpServerDeps['executeSalaries']> {
  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    return makeVerticalExecutors(c, `mcp:${principal ?? 'client'}`, effectiveUserId).salaries(args);
  };
}

export function catalogTool(c: RouteContext): NonNullable<McpServerDeps['executeCatalog']> {
  const { env, url, trackedCtx } = c;

  return async ({ args, principal }) => {
    const effectiveUserId = getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    return await executeCatalogCall({
      payload: args,
      env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      askNode: c.askNode,
      source: `mcp-catalog:${principal ?? 'client'}`,
      selfHost: url.hostname,
      principal: principal ?? 'mcp',
      userId: effectiveUserId,
      ...(trackedCtx?.waitUntil ? { ctx: { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } } : {}),
    });
  };
}
