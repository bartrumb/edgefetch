/** `POST /v1/company` and `POST /v1/salaries`. */
import { SCRAPE_LIMIT } from '../caller-limits';
import { callerRoute } from './caller-route';
import { makeVerticalExecutors } from './vertical-executors';

export const handleCompany = callerRoute(
  { path: '/v1/company', methods: { POST: 'fetch' }, span: 'edgefetch.company', limit: SCRAPE_LIMIT },
  ({ payload, userId }, c) => makeVerticalExecutors(c, 'api:company', userId).company(payload),
);

export const handleSalaries = callerRoute(
  { path: '/v1/salaries', methods: { POST: 'fetch' }, span: 'edgefetch.salaries', limit: SCRAPE_LIMIT },
  ({ payload, userId }, c) => makeVerticalExecutors(c, 'api:salaries', userId).salaries(payload),
);
