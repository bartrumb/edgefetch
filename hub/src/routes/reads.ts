/** Read-only information about the hub: capabilities, extractors, host health and search spend. */
import { listAdaptersSummary } from '../adapters';
import { botSigningSeed, isValidBotPublicKey } from '../bot-auth';
import { queryHostGapRadar } from '../gap-radar';
import { askOnce, forgetAskOnceOpForTests } from '../oauth/rules';
import { readSearchSpend } from '../search-store';
import type { OptionalStorageBindings } from '../storage';
import { HUB_VERSION } from '../update-check';
import { callCoreWasm } from '../wasm-bridge';
import { callerRoute, refusal } from './caller-route';

interface HubCapabilities {
  version: string;
  capabilities: Record<
    | 'fetch' | 'scrape' | 'extract' | 'map' | 'crawl' | 'interact' | 'mcp' | 'oauth'
    | 'artifacts' | 'tracking' | 'ingestWorkflow' | 'search' | 'webSearch' | 'webBotAuth',
    boolean
  >;
  searchProviders: string[];
}

type CapabilityEnv = OptionalStorageBindings & {
  SERPER_API_KEY?: string;
  BRAVE_API_KEY?: string;
  TAVILY_API_KEY?: string;
  SEARXNG_URL?: string;
  CLOUDFLARE_ACCOUNT_ID?: string;
  CLOUDFLARE_WEBSEARCH_API_TOKEN?: string;
  CERAMIC_API_KEY?: string;
  BOT_SIGNING_PRIVATE_KEY?: string;
  BOT_SIGNING_PUBLIC_KEY?: string;
};

/** `/v1/capabilities`: derives what this hub can do from boolean binding/key presence flags in Go (`hubrules.BuildCapabilities`). */
export function buildCapabilities(env: CapabilityEnv, version: string): HubCapabilities {
  const present = (v: string | undefined): boolean => Boolean(v?.trim());
  return askOnce<HubCapabilities>('hub_capabilities', {
    version,
    hasMeta: Boolean(env.META),
    hasArtifacts: Boolean(env.ARTIFACTS),
    hasIngest: Boolean(env.INGEST),
    hasSearch: Boolean(env.SEARCH),
    hasAiWebsearch: typeof env.AI?.websearch === 'function',
    serper: present(env.SERPER_API_KEY),
    brave: present(env.BRAVE_API_KEY),
    tavily: present(env.TAVILY_API_KEY),
    searxng: present(env.SEARXNG_URL),
    cloudflareAccount: present(env.CLOUDFLARE_ACCOUNT_ID),
    cloudflareToken: present(env.CLOUDFLARE_WEBSEARCH_API_TOKEN),
    ceramic: present(env.CERAMIC_API_KEY),
    botPrivateKey: Boolean(botSigningSeed(env.BOT_SIGNING_PRIVATE_KEY)),
    botPublicKey: isValidBotPublicKey(env.BOT_SIGNING_PUBLIC_KEY),
  });
}

/** Test hook: forgets memoized `hub_capabilities` answers so cold-isolate tests re-invoke the engine. */
export function resetCapabilitiesCacheForTests(): void {
  forgetAskOnceOpForTests('hub_capabilities');
}

interface InfoQueryDecision {
  ok: boolean;
  status?: number;
  code?: string;
  empty?: boolean;
  limit?: number;
  days?: number;
}

export const handleCapabilities = callerRoute(
  { path: '/v1/capabilities', methods: { GET: 'read' }, span: 'edgefetch.capabilities', sameForAll: true },
  async (_call, { env }) => ({ body: buildCapabilities(env, HUB_VERSION) }),
);

export const handleExtractors = callerRoute(
  { path: '/v1/extractors', methods: { GET: 'read' }, span: 'edgefetch.extractors', sameForAll: true },
  async (_call, { url }) => {
    const { adapters: extractors, total, categories } = listAdaptersSummary(url.searchParams.get('category') ?? undefined);
    return { body: { ok: true, total, categories, extractors } };
  },
);

/** Host health; members get an empty list. */
export const handleHosts = callerRoute(
  { path: '/v1/hosts', methods: { GET: 'read' }, span: 'edgefetch.hosts' },
  async ({ role }, { url, hub }) => {
    const decision = callCoreWasm<InfoQueryDecision>('read_info_query', {
      route: 'hosts',
      role,
      limit: url.searchParams.get('limit') ?? undefined,
    });
    return { body: { ok: true, hosts: decision.empty ? [] : await hub().listHostHealth(decision.limit) } };
  },
);

/** What the search providers cost; owners only. */
export const handleSearchSpend = callerRoute(
  { path: '/v1/search/spend', methods: { GET: 'read' }, span: 'edgefetch.search_spend' },
  async ({ role }, { url, env }) => {
    const decision = callCoreWasm<InfoQueryDecision>('read_info_query', {
      route: 'search_spend',
      role,
      hasMeta: Boolean(env.META),
      days: url.searchParams.get('days') ?? undefined,
    });
    if (!decision.ok) return refusal(decision.status ?? 400, decision.code ?? 'bad_request');
    const days = decision.days!;
    return { body: { ok: true, days, spend: await readSearchSpend(env.META!, days) } };
  },
);

/** Hosts that fail often and have no adapter; members get an empty list. */
export const handleHostGaps = callerRoute(
  { path: '/v1/hosts/gaps', methods: { GET: 'read' }, span: 'edgefetch.hosts_gaps' },
  async ({ role }, { url, env }) => ({
    body: await queryHostGapRadar({
      metaDb: env.META,
      role,
      days: url.searchParams.get('days') ?? undefined,
      limit: url.searchParams.get('limit') ?? undefined,
      onlyUnadapted: url.searchParams.get('unadapted') ?? undefined,
    }),
  }),
);
