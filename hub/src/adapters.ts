/** What the hub asks about site adapters. The adapters themselves, and everything they do, are in Go (internal/extract). */
import { callCoreWasm } from './wasm-bridge';

export interface Adapter {
  id: string;
  name: string;
  category: string;
  description: string;
  modes: string[];
  domains: string[];
  exampleUrls: string[];
  authMode?: string;
  userAgentProfile?: string;
  minIntervalMs?: number;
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

/** Every adapter, or those of one category, with Go-computed totals and category counts. */
export function listAdaptersSummary(category = ''): {
  adapters: Adapter[];
  total: number;
  categories: Record<string, number>;
} {
  return callCoreWasm<{ adapters: Adapter[]; total: number; categories: Record<string, number> }>('list_adapters', { category });
}

/** The API to ask for a page, or null when its adapter needs no key. */
export function keyedApiForPage(url: string): KeyedApi | null {
  return callCoreWasm<{ api: KeyedApi | null }>('keyed_api_for_page', { url }).api;
}
