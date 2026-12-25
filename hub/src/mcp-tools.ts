/** Which part of the hub runs each MCP tool. Everything else about the tools is decided in Go (internal/mcpserver). */
import type { HubReply, McpServerDeps, ToolArgs, ToolExecutor, ToolOutcome } from './mcp-call';
import { fetchPages } from './mcp-fetch';

export interface ToolCall {
  name: string;
  args: ToolArgs;
  scopes: string[];
  principal: string;
  userId: string;
  deps: McpServerDeps;
}

interface Tool {
  /** The part of the hub that the tool needs. Without it, the tool is not listed. */
  uses: keyof McpServerDeps;
  run: (call: ToolCall) => Promise<ToolOutcome>;
}

/** The parts of the hub that take the arguments of a tool as they are. */
type ExecutorName = {
  [K in keyof McpServerDeps]-?: NonNullable<McpServerDeps[K]> extends ToolExecutor ? K : never;
}[keyof McpServerDeps];

const passedTo = (uses: ExecutorName): Tool => ({
  uses,
  run: ({ args, principal, userId, scopes, deps }) => deps[uses]!({ args, principal, userId, scopes }),
});

/** A storage reply as a hub reply. */
const stored = async <T extends { ok: boolean }>(reply: Promise<T>, body: (found: Extract<T, { ok: true }>) => object): Promise<HubReply> => {
  const out = await reply;
  if (out.ok) return { status: 200, body: body(out as Extract<T, { ok: true }>) as Record<string, unknown> };
  const failure = out as unknown as Record<string, unknown> & { status: number };
  return { status: failure.status, body: failure };
};

const TOOLS: Record<string, Tool> = {
  scrape: passedTo('executeScrape'),
  extract: passedTo('executeExtract'),
  map: passedTo('executeMap'),
  crawl: passedTo('executeCrawl'),
  interact: passedTo('executeInteract'),
  fetch_url: { uses: 'executeFetch', run: fetchPages },
  fetch_batch: { uses: 'executeFetch', run: fetchPages },
  search: {
    uses: 'executeSearch',
    run: ({ args, principal, userId, scopes, deps }) => deps.executeSearch!({ args, principal, userId, scopes }),
  },
  jobs: passedTo('executeJobs'),
  catalog: passedTo('executeCatalog'),
  agent: passedTo('executeAgent'),
  company: passedTo('executeCompany'),
  salaries: passedTo('executeSalaries'),
  query_mcp: passedTo('executeQueryMcp'),
  list_agents: {
    uses: 'listFleet',
    run: async ({ deps }) => {
      const t0 = Date.now();
      return { status: 200, body: { via: 'hub', ...(await deps.listFleet()), durationMs: Math.max(0, Date.now() - t0) } };
    },
  },
  read_artifact: {
    uses: 'readArtifact',
    run: ({ args, userId, deps }) =>
      stored(deps.readArtifact!({ ...(args as unknown as Parameters<NonNullable<McpServerDeps['readArtifact']>>[0]), userId }), (out) => out.page),
  },
  search_artifact: {
    uses: 'searchArtifact',
    run: ({ args, userId, deps }) => {
      const t0 = Date.now();
      return stored(deps.searchArtifact!({ ...(args as unknown as Parameters<NonNullable<McpServerDeps['searchArtifact']>>[0]), userId }), (out) => ({
        via: 'hub',
        durationMs: Math.max(0, Date.now() - t0),
        ...out.result,
      }));
    },
  },
  search_collection: {
    uses: 'searchCollection',
    run: ({ args, userId, deps }) => {
      const t0 = Date.now();
      return stored(deps.searchCollection!({ ...(args as unknown as Parameters<NonNullable<McpServerDeps['searchCollection']>>[0]), userId }), ({ hits }) => ({
        via: 'hub',
        durationMs: Math.max(0, Date.now() - t0),
        hits,
      }));
    },
  },
  find_extractors: {
    uses: 'findExtractors',
    run: async ({ args, deps }) => {
      const t0 = Date.now();
      const matches = deps.findExtractors!(args as { query: string });
      return { status: 200, body: { via: 'hub', durationMs: Math.max(0, Date.now() - t0), matches } };
    },
  },
  discover_mcps: { uses: 'discoverMcps', run: ({ args, deps }) => deps.discoverMcps!(args) },
};

/** The tools whose part of the hub is there. */
export const runnableTools = (deps: McpServerDeps): string[] => Object.keys(TOOLS).filter((name) => Boolean(deps[TOOLS[name]!.uses]));

export const runTool = (call: ToolCall): Promise<ToolOutcome> => TOOLS[call.name]!.run(call);
