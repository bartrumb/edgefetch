// Test support: not part of the Worker.
import { type CatalogVariantRecord, type CatalogRecord } from '../../src/extractors/registry';
import { callCoreWasm } from '../../src/wasm-bridge';

export function computeCatalogVariantHash(v: CatalogVariantRecord): string {
  return callCoreWasm<{ hash: string }>('catalog_variant_hash', { variant: v }).hash;
}

export function computeCatalogProductHash(rec: CatalogRecord): string {
  return callCoreWasm<{ hash: string }>('catalog_product_hash', { record: rec }).hash;
}

export function isSafeHttpsStoreUrl(urlStr: string, selfHost?: string): URL | null {
  if (typeof urlStr !== 'string' || !urlStr.trim()) return null;
  const res = callCoreWasm<{ ok: boolean; normalized?: string }>('catalog_validate_store_url', { url: urlStr, selfHost: selfHost ?? '' });
  if (!res.ok || !res.normalized) return null;
  try {
    return new URL(res.normalized);
  } catch {
    return null;
  }
}
