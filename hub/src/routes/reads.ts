/** Read-only information about the hub: capabilities, extractors, host health and search spend. */
import { listAdapters } from '../adapters';
import { buildCapabilities } from '../capabilities';
import { queryHostGapRadar } from '../gap-radar';
import { readSearchSpend } from '../search-store';
import { HUB_VERSION } from '../update-check';
import { callerRoute, flagParam, numberParam, refusal } from './caller-route';

export const handleCapabilities = callerRoute(
  { path: '/v1/capabilities', methods: { GET: 'read' }, span: 'edgefetch.capabilities', sameForAll: true },
  async (_call, { env }) => ({ body: buildCapabilities(env, HUB_VERSION) }),
);

export const handleExtractors = callerRoute(
  { path: '/v1/extractors', methods: { GET: 'read' }, span: 'edgefetch.extractors', sameForAll: true },
  async (_call, { url }) => {
    const extractors = listAdapters(url.searchParams.get('category') ?? undefined);
    const categories: Record<string, number> = {};
    for (const { category } of extractors) categories[category] = (categories[category] ?? 0) + 1;
    return { body: { ok: true, total: extractors.length, categories, extractors } };
  },
);

/** Host health; members get an empty list. */
export const handleHosts = callerRoute(
  { path: '/v1/hosts', methods: { GET: 'read' }, span: 'edgefetch.hosts' },
  async ({ role }, { url, hub }) => ({
    body: { ok: true, hosts: role === 'owner' ? await hub().listHostHealth(numberParam(url, 'limit', 100, 1, 500)) : [] },
  }),
);

/** What the search providers cost; owners only. */
export const handleSearchSpend = callerRoute(
  { path: '/v1/search/spend', methods: { GET: 'read' }, span: 'edgefetch.search_spend' },
  async ({ role }, { url, env }) => {
    if (role !== 'owner') return refusal(403, 'owner_only');
    if (!env.META) return refusal(503, 'meta_not_bound');
    const days = numberParam(url, 'days', 30, 1, 400);
    return { body: { ok: true, days, spend: await readSearchSpend(env.META, days) } };
  },
);

/** Hosts that fail often and have no adapter; members get an empty list. */
export const handleHostGaps = callerRoute(
  { path: '/v1/hosts/gaps', methods: { GET: 'read' }, span: 'edgefetch.hosts_gaps' },
  async ({ role }, { url, env }) => {
    const days = numberParam(url, 'days', 7, 1, 90);
    if (role !== 'owner') {
      return { body: { ok: true, configured: Boolean(env.META), windowDays: days, sinceMs: Date.now() - days * 86_400_000, hosts: [] } };
    }
    const limit = numberParam(url, 'limit', 25, 1, 100);
    return { body: await queryHostGapRadar({ metaDb: env.META, days, limit, onlyUnadapted: flagParam(url, 'unadapted') }) };
  },
);
