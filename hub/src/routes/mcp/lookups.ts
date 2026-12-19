/** MCP tools that look something up: search, jobs, company, salaries and catalog. */
import { inPlaces, SCRAPE_LIMIT, takePlaces } from '../../caller-limits';
import { executeCatalogCall } from '../../catalog';
import type { McpServerDeps } from '../../mcp-call';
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
      source: `mcp-search:${principal}`,
      defaultMode: 'rrf',
      userId,
      // search is a crawl:read tool, but its site crawl and raw-content extraction fetch caller-chosen sites,
      // which every other route requires crawl:fetch for.
      askNode: scopes.includes('crawl:fetch') ? askNode : undefined,
    });
    return { status: out.status, body: { via: out.via, ...out.body } };
  };
}

export function jobsTool(c: RouteContext): NonNullable<McpServerDeps['executeJobs']> {
  const { askNode } = c;

  return async ({ args, principal, userId }) => {
    return inPlaces(takePlaces(SCRAPE_LIMIT, userId), SCRAPE_LIMIT.message, () =>
      askNode({ path: '/v1/jobs', payload: args, userId, source: `mcp-jobs:${principal}` }),
    );
  };
}

export function companyTool(c: RouteContext): NonNullable<McpServerDeps['executeCompany']> {
  return async ({ args, principal, userId }) => {
    return makeVerticalExecutors(c, `mcp:${principal}`, userId).company(args);
  };
}

export function salariesTool(c: RouteContext): NonNullable<McpServerDeps['executeSalaries']> {
  return async ({ args, principal, userId }) => {
    return makeVerticalExecutors(c, `mcp:${principal}`, userId).salaries(args);
  };
}

export function catalogTool(c: RouteContext): NonNullable<McpServerDeps['executeCatalog']> {
  const { env, url, trackedCtx } = c;

  return async ({ args, principal, userId }) => {
    return await executeCatalogCall({
      payload: args,
      env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      askNode: c.askNode,
      source: `mcp-catalog:${principal}`,
      selfHost: url.hostname,
      principal,
      userId,
      ...(trackedCtx?.waitUntil ? { ctx: { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } } : {}),
    });
  };
}
