// Test support: not part of the Worker.
import { findRegisteredAdapterById, defaultIndex } from '../../../src/extractors/registry.ts';
import { type SiteAdapter } from '../../../src/extractors/types';

/** Looks up a registered declarative `SiteAdapter` by exact `id`. */
export function getRegisteredAdapterById(id: string): SiteAdapter {
  const found = findRegisteredAdapterById(id);
  if (!found) {
    throw new Error(`Missing required declarative site adapter "${id}"`);
  }
  return found;
}

/** Returns all registered `SiteAdapter` definitions that implement a `CatalogSpec` (`shopify`, `woocommerce`, etc.). */
export function listCatalogAdapters(): SiteAdapter[] {
  return defaultIndex().all.filter((a) => Boolean(a.catalog));
}
