/** The routes that a node answers: scrape, extract, interact, map and jobs. */
import { EXTRACT_REFUSAL, INTERACT_LIMIT, MAP_LIMIT, SCRAPE_LIMIT, takeExtractPlaces } from '../caller-limits';
import { scrapePage } from '../scrape';
import { callerRoute, refusal } from './caller-route';

export const handleScrape = callerRoute(
  { path: '/v1/scrape', methods: { POST: 'fetch' }, span: 'edgefetch.scrape', limit: SCRAPE_LIMIT },
  ({ payload, userId, principal, scopes }, c) => scrapePage(c, payload, userId, `scrape:${principal}`, scopes.includes('mcp:call')),
);

export const handleExtract = callerRoute(
  { path: '/v1/extract', methods: { POST: 'fetch' }, span: 'edgefetch.extract' },
  async ({ payload, userId, principal }, { askNode }) => {
    const release = takeExtractPlaces(userId, payload);
    if (!release) return refusal(429, 'user_quota_exceeded', EXTRACT_REFUSAL);
    try {
      return await askNode({ path: '/v1/extract', payload, userId, source: `extract:${principal}` });
    } finally {
      release();
    }
  },
);

export const handleInteract = callerRoute(
  { path: '/v1/interact', methods: { POST: 'fetch' }, span: 'edgefetch.interact', limit: INTERACT_LIMIT },
  ({ payload, userId, principal }, { askNode }) =>
    askNode({ path: '/v1/interact', payload, userId, source: `interact:${principal}`, principal }),
);

export const handleMap = callerRoute(
  { path: '/v1/map', methods: { POST: 'fetch' }, span: 'edgefetch.map', limit: MAP_LIMIT },
  ({ payload, userId, principal }, { askNode }) => askNode({ path: '/v1/map', payload, userId, source: `map:${principal}` }),
);

export const handleJobs = callerRoute(
  { path: '/v1/jobs', methods: { POST: 'fetch' }, span: 'edgefetch.jobs', limit: SCRAPE_LIMIT },
  ({ payload, userId, principal }, { askNode }) => askNode({ path: '/v1/jobs', payload, userId, source: `jobs:${principal}` }),
);
