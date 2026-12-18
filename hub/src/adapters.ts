/** What the hub asks about site adapters. The adapters themselves, and everything they do, are in Go (internal/extract). */
import { callCoreWasm } from './wasm-bridge';

export interface Adapter {
  id: string;
  name: string;
  category: string;
  description: string;
  modes: string[];
  domains: string[];
  universalEngine?: boolean;
  exampleUrls: string[];
  authMode?: string;
  requiresPageKeyOptIn?: boolean;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
}

/** An official API that answers for a page and needs a key. */
export interface KeyedApi {
  id: string;
  fetchUrl: string;
  method?: string;
  requestBody?: string;
  contentType?: string;
  headers?: Record<string, string>;
  accept: string;
  maxBytes: number;
}

/** Every adapter, or those of one category. */
export function listAdapters(category = ''): Adapter[] {
  return callCoreWasm<{ adapters: Adapter[] }>('list_adapters', { category: category.trim().toLowerCase() }).adapters;
}

/** Every id an adapter can report for a page. */
export function adapterIds(): string[] {
  return callCoreWasm<{ ids: string[] }>('adapter_ids', {}).ids;
}

/** The API to ask for a page, or null when its adapter needs no key. */
export function keyedApiForPage(url: string): KeyedApi | null {
  return callCoreWasm<{ api: KeyedApi | null }>('keyed_api_for_page', { url }).api;
}
