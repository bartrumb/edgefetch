/** MCP tools that look something up: search, jobs, company, salaries and catalog. */
import { type CatalogCallPayload, executeCatalogCall } from '../../catalog';
import { executeJobsCall, type JobsToolPayload } from '../../jobs';
import type { McpServerDeps } from '../../mcp';
import { resolveCallerUserId } from '../../mcp-vault';
import { getActiveCallerAuthContext } from '../../oauth';
import { executeScrapeCall, type ScrapeRequestPayload } from '../../scrape';
import type { OptionalStorageBindings } from '../../storage';
import { executeSearchCall, type SearchRequestPayload } from '../../web-search';
import { makeCatalogHubFetch } from '../catalog-fetch';
import type { RouteContext } from '../context';
import { inFlightScrapesByUser, MAX_CONCURRENT_SCRAPES_PER_USER, tryAcquireUserConcurrencySlot } from '../quotas';
import { makeVerticalExecutors } from '../vertical-executors';

export function searchTool(c: RouteContext): NonNullable<McpServerDeps['executeSearch']> {
  const { env, executeHubFetch } = c;

  return async ({ args, principal, userId, scopes }) => {
    const out = await executeSearchCall({
      payload: args as SearchRequestPayload,
      env,
      executeHubFetch,
      source: `mcp-search:${principal ?? 'client'}`,
      defaultMode: 'rrf',
      userId,
      // search is a crawl:read tool, but its site crawl and raw-content extraction fetch caller-chosen sites,
      // which every other route requires crawl:fetch for. Unknown scopes = no live fetch.
      allowLiveFetch: Array.isArray(scopes) && scopes.includes('crawl:fetch'),
    });
    return { status: out.status, body: { via: out.via, ...out.body } };
  };
}

export function jobsTool(c: RouteContext): NonNullable<McpServerDeps['executeJobs']> {
  const { env, executeHubFetch, url, apiKeyVaultStore, vaultStore } = c;

  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    const effectiveTier = activeAuth?.role ?? (effectiveUserId === 'owner' ? 'owner' : 'member');
    const releaseScrapeSlot = tryAcquireUserConcurrencySlot(
      inFlightScrapesByUser,
      effectiveUserId,
      MAX_CONCURRENT_SCRAPES_PER_USER,
    );
    if (!releaseScrapeSlot) {
      return {
        status: 429,
        body: {
          ok: false,
          error: 'user_quota_exceeded',
          message: `Per-user concurrent scrape limit (${MAX_CONCURRENT_SCRAPES_PER_USER}) exceeded.`,
        },
      };
    }
    try {
      return await executeJobsCall({
        payload: args as JobsToolPayload,
        env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
        userId: effectiveUserId,
        authTier: effectiveTier,
        askNode: executeHubFetch.askNode,
        selfHost: url.hostname,
        executeSearch: async (sArgs) => {
          const sOut = await executeSearchCall({
            payload: sArgs as SearchRequestPayload,
            env,
            executeHubFetch,
            source: `mcp-jobs-search:${principal ?? 'client'}`,
            userId: effectiveUserId,
          });
          return { status: sOut.status, body: sOut.body };
        },
        executeScrape: async (scArgs) => {
          const scOut = await executeScrapeCall({
            payload: scArgs as ScrapeRequestPayload,
            env,
            executeHubFetch,
            selfHost: url.hostname,
            source: `mcp-jobs-scrape:${principal ?? 'client'}`,
            userId: effectiveUserId,
            ...(apiKeyVaultStore ? { apiKeyVaultStore } : {}),
            mcpVaultStore: vaultStore,
          });
          return { status: scOut.status, body: scOut.body };
        },
      });
    } finally {
      releaseScrapeSlot();
    }
  };
}

export function companyTool(c: RouteContext): NonNullable<McpServerDeps['executeCompany']> {
  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    const effectiveTier = activeAuth?.role ?? (effectiveUserId === 'owner' ? 'owner' : 'member');
    return makeVerticalExecutors(c, `mcp:${principal ?? 'client'}`, effectiveUserId, effectiveTier).company(args);
  };
}

export function salariesTool(c: RouteContext): NonNullable<McpServerDeps['executeSalaries']> {
  return async ({ args, principal, userId }) => {
    const activeAuth = getActiveCallerAuthContext();
    const effectiveUserId = userId ?? activeAuth?.userId ?? resolveCallerUserId({ principal });
    const effectiveTier = activeAuth?.role ?? (effectiveUserId === 'owner' ? 'owner' : 'member');
    return makeVerticalExecutors(c, `mcp:${principal ?? 'client'}`, effectiveUserId, effectiveTier).salaries(args);
  };
}

export function catalogTool(c: RouteContext): NonNullable<McpServerDeps['executeCatalog']> {
  const { env, url, getCachedDevTelemetrySetting, trackedCtx } = c;

  return async ({ args, principal }) => {
    const effectiveUserId = getActiveCallerAuthContext()?.userId ?? resolveCallerUserId({ principal });
    return await executeCatalogCall({
      payload: args as CatalogCallPayload,
      env: env as unknown as OptionalStorageBindings & Record<string, unknown>,
      executeHubFetch: makeCatalogHubFetch(c, `mcp-catalog:${principal ?? 'client'}`),
      askNode: c.executeHubFetch.askNode,
      selfHost: url.hostname,
      principal: principal ?? 'mcp',
      userId: effectiveUserId,
      devTelemetrySetting: getCachedDevTelemetrySetting,
      ...(trackedCtx?.waitUntil ? { ctx: { waitUntil: (p: Promise<unknown>) => trackedCtx.waitUntil(p) } } : {}),
    });
  };
}
