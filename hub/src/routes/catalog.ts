/** Shopify and WooCommerce catalogs: start, records and status. */
import { executeCatalogCall, getCatalogRecords, getCatalogStatus } from '../catalog';
import type { OptionalStorageBindings } from '../storage';
import { callerRoute, flagParam } from './caller-route';
import type { RouteContext } from './context';

const storageOf = (c: RouteContext) => c.env as unknown as OptionalStorageBindings & Record<string, unknown>;

export const handleCatalogStart = callerRoute(
  { path: '/v1/catalog', methods: { POST: 'fetch' }, span: 'edgefetch.catalog' },
  ({ payload, userId, principal }, c) =>
    executeCatalogCall({
      payload,
      env: storageOf(c),
      askNode: c.askNode,
      source: `catalog:${principal}`,
      selfHost: c.url.hostname,
      principal,
      userId,
      ...(c.trackedCtx ? { ctx: c.trackedCtx } : {}),
    }),
);

export const handleCatalogRecords = callerRoute(
  { path: '/v1/catalog/:id/records', methods: { GET: 'read' }, span: 'edgefetch.catalog', op: 'records' },
  ({ id, userId }, c) => {
    const query = c.url.searchParams;
    return getCatalogRecords({
      offset: query.get('offset') ?? 0,
      limit: query.get('limit') ?? undefined,
      vendor: query.getAll('vendor'),
      productType: query.getAll('productType'),
      availableOnly: flagParam(c.url, 'availableOnly'),
      query: query.get('query') ?? query.get('q') ?? undefined,
      fields: query.get('fields') ?? undefined,
      catalogId: id,
      userId,
      env: storageOf(c),
    });
  },
);

export const handleCatalogStatus = callerRoute(
  { path: '/v1/catalog/:id', methods: { GET: 'read' }, span: 'edgefetch.catalog', op: 'status' },
  ({ id, userId }, c) => getCatalogStatus({ catalogId: id, userId, env: storageOf(c) }),
);
