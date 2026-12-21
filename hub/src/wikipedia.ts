/** How many Wikipedia articles a caller may read one by one. Decided in Go (internal/fetchtool). */
import { callCoreWasm } from './wasm-bridge';

/** Counts `url` against the caller's hourly limit if it is an article. Past the limit it returns what to answer instead of the page. */
export function takeWikipediaArticle(url: string, caller: string): Record<string, unknown> | null {
  return callCoreWasm<{ refusal: Record<string, unknown> | null }>('fetch_take_article', { url, caller, nowMs: Date.now() }).refusal;
}
